package store

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func actionProposalPGConfig(t *testing.T) DBConfig {
	t.Helper()
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL action proposal test skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	return DBConfig{
		Type: DBTypePostgres, Host: host, Port: port, User: os.Getenv("NOFX_TEST_PG_USER"),
		Password: os.Getenv("NOFX_TEST_PG_PASSWORD"), DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
}

// resetProposalPGSession makes a case independent of earlier runs on the same disposable database (rows are created at generation 0).
func resetProposalPGSession(t *testing.T, st *Store) {
	t.Helper()
	require.NoError(t, st.GormDB().Exec("DELETE FROM agent_sessions WHERE user_id = ?", proposalTestUser).Error)
	require.NoError(t, st.GormDB().Exec("DELETE FROM agent_tasks WHERE user_id = ?", proposalTestUser).Error)
}

// AC-16 on PostgreSQL: the registered migration creates action_proposals on
// an existing database, the confirm transaction commits the config write and
// the processed state together, another connection reads the same result
// back, a repeated confirm returns the original operation id, and concurrent
// confirms execute the write exactly once under a real row lock.
func TestActionProposalMigrationAndConfirmPostgres(t *testing.T) {
	cfg := actionProposalPGConfig(t)
	first, err := NewWithConfig(cfg)
	require.NoError(t, err)
	require.NoError(t, first.GormDB().Exec("DELETE FROM schema_migrations WHERE id = ?", actionProposalMigrationID).Error)
	require.NoError(t, first.GormDB().Exec("DROP TABLE IF EXISTS action_proposals").Error)
	require.NoError(t, first.GormDB().Exec("DELETE FROM strategies WHERE id = ?", "strat-1").Error)
	require.NoError(t, first.Close())

	// A fresh process runs the migration and records its marker.
	second, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })
	resetProposalPGSession(t, second)
	require.True(t, second.GormDB().Migrator().HasTable(&ActionProposal{}), "missing action_proposals")
	var applied int64
	require.NoError(t, second.GormDB().Table("schema_migrations").
		Where("id = ?", actionProposalMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied)

	// Seed through a second connection so the row is visible to every
	// connection the pool hands out.
	seeder, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = seeder.Close() })
	seedProposalStrategy(t, seeder, "strat-1")

	now := time.Now().UTC()
	p := newTestProposal(t, second, "strategy.update", now)
	calls := 0
	var mu sync.Mutex
	exec := func(tx *gorm.DB, p *ActionProposal, option string) (ProposalResult, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		if err := tx.Model(&Strategy{}).Where("id = ? AND version = ?", p.ObjectID, p.ObjectVersion).
			Updates(map[string]any{"version": p.ObjectVersion + 1, "updated_at": now}).Error; err != nil {
			return ProposalResult{}, err
		}
		raw, _ := json.Marshal(map[string]any{"object_id": p.ObjectID})
		return ProposalResult{OperationID: "op_pg_confirm", Stage: "committed", RefreshScopes: []string{"strategies"}, Payload: map[string]any{"raw": string(raw)}}, nil
	}

	const workers = 6
	type outcome struct {
		proposal *ActionProposal
		already  bool
		err      error
	}
	results := make(chan outcome, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			row, already, err := second.ActionProposal().Confirm(context.Background(), proposalTestUser, p.ID, "confirm", now, nil, exec)
			results <- outcome{proposal: row, already: already, err: err}
		}()
	}
	wg.Wait()
	close(results)
	confirmed := 0
	for res := range results {
		require.NoError(t, res.err)
		require.NotNil(t, res.proposal)
		assert.Equal(t, ProposalStatusConfirmed, res.proposal.Status)
		if !res.already {
			confirmed++
		}
		result, err := res.proposal.DecodeResult()
		require.NoError(t, err)
		assert.Equal(t, "op_pg_confirm", result.OperationID, "every caller reads the original operation id")
	}
	assert.Equal(t, 1, confirmed, "exactly one confirm executed the write")
	assert.Equal(t, 1, calls, "the config write ran once")

	// A third connection reads the committed config and processed state.
	third, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = third.Close() })
	strategy, err := third.Strategy().Get(proposalTestUser, "strat-1")
	require.NoError(t, err)
	assert.Equal(t, int64(2), strategy.Version, "the strategy write committed exactly once")
	stored, err := third.ActionProposal().GetForUser(context.Background(), proposalTestUser, p.ID)
	require.NoError(t, err)
	assert.Equal(t, ProposalStatusConfirmed, stored.Status)
	result, err := stored.DecodeResult()
	require.NoError(t, err)
	assert.Equal(t, "op_pg_confirm", result.OperationID)
	assert.Equal(t, now.UnixMilli(), result.ProcessedAt)

	// A late confirm after the response was lost returns the original result
	// without touching the config again.
	late, already, err := third.ActionProposal().Confirm(context.Background(), proposalTestUser, p.ID, "confirm", now.Add(time.Second), nil, exec)
	require.NoError(t, err)
	assert.True(t, already)
	lateResult, err := late.DecodeResult()
	require.NoError(t, err)
	assert.Equal(t, result, lateResult)
	assert.Equal(t, 1, calls)
}

// AC-05/AC-15 on PostgreSQL: the session-generation fence and expiry are
// enforced by the same transaction under a real row lock.
func TestActionProposalExpiryAndSessionFencePostgres(t *testing.T) {
	cfg := actionProposalPGConfig(t)
	st, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	resetProposalPGSession(t, st)

	now := time.Now().UTC()
	expired := newTestProposal(t, st, "strategy.delete", now.Add(-time.Hour))
	_, _, err = st.ActionProposal().Confirm(context.Background(), proposalTestUser, expired.ID, "", now, nil, nil)
	require.ErrorIs(t, err, ErrProposalExpired)
	row, err := st.ActionProposal().GetForUser(context.Background(), proposalTestUser, expired.ID)
	require.NoError(t, err)
	assert.Equal(t, ProposalStatusExpired, row.Status)
	assert.Equal(t, now.Add(-time.Hour+5*time.Minute).UnixMilli(), row.ExpiresAt, "expiry is never rewritten")

	fenced := newTestProposal(t, st, "strategy.delete", now)
	_, err = st.AgentTask().ClearSession(context.Background(), proposalTestUser, AgentTaskChannelWeb, 0)
	require.NoError(t, err)
	_, _, err = st.ActionProposal().Confirm(context.Background(), proposalTestUser, fenced.ID, "", now, nil, nil)
	require.ErrorIs(t, err, ErrProposalStale)
	row, err = st.ActionProposal().GetForUser(context.Background(), proposalTestUser, fenced.ID)
	require.NoError(t, err)
	assert.Equal(t, ProposalStatusSuperseded, row.Status)
}
