package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const proposalTestUser = "user-proposal"

func newProposalStore(t *testing.T) *Store {
	t.Helper()
	st, err := New(filepath.Join(t.TempDir(), "action-proposal.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func seedProposalStrategy(t *testing.T, st *Store, id string) *Strategy {
	t.Helper()
	cfg := GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.RiskControl.BTCETHMaxLeverage = 5
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	row := &Strategy{ID: id, UserID: proposalTestUser, Name: id, Config: string(raw)}
	require.NoError(t, st.Strategy().Create(row))
	return row
}

func newTestProposal(t *testing.T, st *Store, actionKind string, now time.Time) *ActionProposal {
	t.Helper()
	p := &ActionProposal{
		UserID: proposalTestUser, Channel: AgentTaskChannelWeb,
		ActionKind: actionKind, ObjectType: "strategy", ObjectID: "strat-1", ObjectVersion: 1,
		ToolName: "manage_strategy", ArgsJSON: `{"action":"update","strategy_id":"strat-1"}`,
		Lang: "zh", Title: "确认修改策略", Summary: "修改杠杆",
		Diff:        `[{"field":"risk_control.btc_eth_max_leverage","label":"BTC/ETH 最大杠杆","before":"5","after":"12"}]`,
		Options:     `[{"key":"confirm","label":"确认"},{"key":"cancel","label":"取消"}]`,
		AffectedSet: `[]`, ParameterDigest: "digest-1", Risk: "medium",
		DataReliability: "本地配置", ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
	}
	require.NoError(t, st.ActionProposal().Create(context.Background(), p))
	return p
}

// AC-01/AC-16: a fresh process creates the proposal table through the
// registered migration and records the completion marker once.
func TestActionProposalMigrationCreatesTable(t *testing.T) {
	st := newProposalStore(t)
	assert.True(t, st.GormDB().Migrator().HasTable(&ActionProposal{}), "missing action_proposals")
	var applied int64
	require.NoError(t, st.GormDB().Table("schema_migrations").
		Where("id = ?", actionProposalMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied)
	require.NoError(t, st.RunMigrations())
	require.NoError(t, st.GormDB().Table("schema_migrations").
		Where("id = ?", actionProposalMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied, "the migration does not run twice")
}

// AC-01/AC-08: the row carries user, channel, session generation, object
// version, affected set, parameter digest, risk, diff, options and expiry. The
// config write and the processed state commit in ONE transaction, and a
// repeated confirm returns the original result without executing again.
func TestActionProposalConfirmCommitsConfigAndProcessedStateOnce(t *testing.T) {
	st := newProposalStore(t)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	seedProposalStrategy(t, st, "strat-1")
	p := newTestProposal(t, st, "strategy.update", now)
	assert.NotEmpty(t, p.ID)
	assert.Equal(t, ProposalStatusPending, p.Status)
	assert.Equal(t, int64(1), p.ObjectVersion)
	assert.Equal(t, "digest-1", p.ParameterDigest)

	base, err := st.Strategy().Get(proposalTestUser, "strat-1")
	require.NoError(t, err)
	baseCfg, err := base.ParseConfig()
	require.NoError(t, err)
	baseCfg.RiskControl.BTCETHMaxLeverage = 12
	newConfig, err := json.Marshal(baseCfg)
	require.NoError(t, err)

	var calls atomic.Int32
	exec := func(tx *gorm.DB, p *ActionProposal, option string) (ProposalResult, error) {
		calls.Add(1)
		require.Equal(t, "confirm", option)
		res := tx.Model(&Strategy{}).
			Where("id = ? AND user_id = ? AND version = ?", "strat-1", proposalTestUser, int64(1)).
			Updates(map[string]any{"version": 2, "config": string(newConfig)})
		require.NoError(t, res.Error)
		require.Equal(t, int64(1), res.RowsAffected)
		return ProposalResult{OperationID: "op-1", Stage: "committed", RefreshScopes: []string{"strategies"}, ProcessedAt: now.UnixMilli()}, nil
	}

	got, already, err := st.ActionProposal().Confirm(context.Background(), proposalTestUser, p.ID, "confirm", now, nil, exec)
	require.NoError(t, err)
	assert.False(t, already)
	assert.Equal(t, ProposalStatusConfirmed, got.Status)
	result, err := got.DecodeResult()
	require.NoError(t, err)
	assert.Equal(t, "op-1", result.OperationID)
	assert.Equal(t, "committed", result.Stage)
	assert.Equal(t, []string{"strategies"}, result.RefreshScopes)

	updated, err := st.Strategy().Get(proposalTestUser, "strat-1")
	require.NoError(t, err)
	assert.Equal(t, int64(2), updated.Version)
	cfg, err := updated.ParseConfig()
	require.NoError(t, err)
	assert.Equal(t, 12, cfg.RiskControl.BTCETHMaxLeverage)

	got, already, err = st.ActionProposal().Confirm(context.Background(), proposalTestUser, p.ID, "confirm", now, nil, exec)
	require.NoError(t, err)
	assert.True(t, already, "a repeated confirm reports that it was already processed")
	assert.Equal(t, ProposalStatusConfirmed, got.Status)
	result, err = got.DecodeResult()
	require.NoError(t, err)
	assert.Equal(t, "op-1", result.OperationID, "the original operation id is returned")
	assert.Equal(t, int32(1), calls.Load(), "the config write executed exactly once")
}

// AC-04: proposal says 5 -> 12 while the web page already saved 7. The old
// confirm is refused, the row keeps 7 and the proposal becomes superseded.
func TestActionProposalRejectsStaleObjectVersion(t *testing.T) {
	st := newProposalStore(t)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	seedProposalStrategy(t, st, "strat-1")
	p := newTestProposal(t, st, "strategy.update", now)

	saved, err := st.Strategy().Get(proposalTestUser, "strat-1")
	require.NoError(t, err)
	savedCfg, err := saved.ParseConfig()
	require.NoError(t, err)
	savedCfg.RiskControl.BTCETHMaxLeverage = 7
	savedConfig, err := json.Marshal(savedCfg)
	require.NoError(t, err)
	saved.Config = string(savedConfig)
	_, err = st.Strategy().SaveVersion(saved, saved.Version)
	require.NoError(t, err)

	var calls atomic.Int32
	_, _, err = st.ActionProposal().Confirm(context.Background(), proposalTestUser, p.ID, "confirm", now,
		func(tx *gorm.DB, p *ActionProposal) error {
			var current Strategy
			if err := tx.Where("id = ? AND user_id = ?", p.ObjectID, p.UserID).First(&current).Error; err != nil {
				return err
			}
			if current.Version != p.ObjectVersion {
				return ErrProposalStale
			}
			return nil
		},
		func(tx *gorm.DB, p *ActionProposal, option string) (ProposalResult, error) {
			calls.Add(1)
			return ProposalResult{OperationID: "op-should-not-run", Stage: "committed"}, nil
		})
	require.ErrorIs(t, err, ErrProposalStale)
	assert.Equal(t, int32(0), calls.Load(), "no write and no trade")

	kept, err := st.Strategy().Get(proposalTestUser, "strat-1")
	require.NoError(t, err)
	cfg, err := kept.ParseConfig()
	require.NoError(t, err)
	assert.Equal(t, 7, cfg.RiskControl.BTCETHMaxLeverage, "the newer saved value is not overwritten")
	stored, err := st.ActionProposal().GetForUser(context.Background(), proposalTestUser, p.ID)
	require.NoError(t, err)
	assert.Equal(t, ProposalStatusSuperseded, stored.Status)
}

// AC-08: when the executor fails after touching the config, the savepoint
// rollback leaves the object untouched, the row ends as failed with the error
// recorded, and a retry reports the resolved row instead of writing again.
func TestActionProposalExecutorFailureRollsBackConfigWrite(t *testing.T) {
	st := newProposalStore(t)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	seedProposalStrategy(t, st, "strat-1")
	p := newTestProposal(t, st, "strategy.update", now)

	var calls atomic.Int32
	exec := func(tx *gorm.DB, p *ActionProposal, option string) (ProposalResult, error) {
		calls.Add(1)
		if err := tx.Model(&Strategy{}).Where("id = ?", "strat-1").
			Updates(map[string]any{"version": 2, "config": "{}"}).Error; err != nil {
			return ProposalResult{}, err
		}
		return ProposalResult{}, errors.New("injected executor failure after the config write")
	}

	got, already, err := st.ActionProposal().Confirm(context.Background(), proposalTestUser, p.ID, "confirm", now, nil, exec)
	require.ErrorIs(t, err, ErrProposalExecution)
	assert.False(t, already)
	require.NotNil(t, got)
	assert.Equal(t, ProposalStatusFailed, got.Status)
	result, err := got.DecodeResult()
	require.NoError(t, err)
	assert.Equal(t, "failed", result.Stage)
	assert.Contains(t, result.Payload["error"], "injected executor failure")

	untouched, err := st.Strategy().Get(proposalTestUser, "strat-1")
	require.NoError(t, err)
	assert.Equal(t, int64(1), untouched.Version, "the failed executor's config write must roll back")
	cfg, err := untouched.ParseConfig()
	require.NoError(t, err)
	assert.Equal(t, 5, cfg.RiskControl.BTCETHMaxLeverage, "the stored config must be untouched")

	again, alreadyAgain, err := st.ActionProposal().Confirm(context.Background(), proposalTestUser, p.ID, "confirm", now, nil, exec)
	require.NoError(t, err, "failed is an idempotent terminal state under AC-03")
	assert.True(t, alreadyAgain)
	require.NotNil(t, again)
	assert.Equal(t, ProposalStatusFailed, again.Status)
	assert.Equal(t, int32(1), calls.Load(), "a failed row is terminal; the executor does not run again")
}

// AC-05/AC-06: an expired proposal returns 410 semantics and is never
// executed; another user's proposal is invisible (404 semantics).
func TestActionProposalExpiryAndVisibility(t *testing.T) {
	st := newProposalStore(t)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	p := newTestProposal(t, st, "strategy.delete", now)

	var calls atomic.Int32
	_, _, err := st.ActionProposal().Confirm(context.Background(), proposalTestUser, p.ID, "confirm", now.Add(6*time.Minute), nil,
		func(tx *gorm.DB, p *ActionProposal, option string) (ProposalResult, error) {
			calls.Add(1)
			return ProposalResult{}, nil
		})
	require.ErrorIs(t, err, ErrProposalExpired)
	assert.Equal(t, int32(0), calls.Load())
	stored, err := st.ActionProposal().GetForUser(context.Background(), proposalTestUser, p.ID)
	require.NoError(t, err)
	assert.Equal(t, ProposalStatusExpired, stored.Status)

	_, err = st.ActionProposal().GetForUser(context.Background(), "someone-else", p.ID)
	assert.ErrorIs(t, err, ErrProposalNotFound)
	_, _, err = st.ActionProposal().Confirm(context.Background(), "someone-else", p.ID, "confirm", now, nil, nil)
	assert.ErrorIs(t, err, ErrProposalNotFound)
}

// AC-02: confirm and cancel race; exactly one result wins and the executor
// runs at most once.
func TestActionProposalCancelConfirmRaceHasOneResult(t *testing.T) {
	st := newProposalStore(t)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	seedProposalStrategy(t, st, "strat-1")
	p := newTestProposal(t, st, "strategy.update", now)

	var calls atomic.Int32
	const workers = 8
	var wg sync.WaitGroup
	type outcome struct {
		win bool
		err error
	}
	outcomes := make(chan outcome, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				_, already, err := st.ActionProposal().Confirm(context.Background(), proposalTestUser, p.ID, "confirm", now, nil,
					func(tx *gorm.DB, p *ActionProposal, option string) (ProposalResult, error) {
						calls.Add(1)
						return ProposalResult{OperationID: "op-race", Stage: "committed"}, nil
					})
				outcomes <- outcome{win: err == nil && !already, err: err}
				return
			}
			_, err := st.ActionProposal().Cancel(context.Background(), proposalTestUser, p.ID, now)
			outcomes <- outcome{win: err == nil, err: err}
		}(i)
	}
	wg.Wait()
	close(outcomes)

	var confirms, others int
	for out := range outcomes {
		if out.win {
			confirms++
			continue
		}
		err := out.err
		switch {
		case err == nil || err == ErrProposalAlreadyResolved:
			others++
		default:
			t.Fatalf("unexpected race error: %v", err)
		}
	}
	assert.Equal(t, 1, confirms, "exactly one side wins the arbitration")
	assert.Equal(t, workers-1, others, "every loser reports the already-resolved row")
	assert.LessOrEqual(t, calls.Load(), int32(1), "the executor runs at most once")

	stored, err := st.ActionProposal().GetForUser(context.Background(), proposalTestUser, p.ID)
	require.NoError(t, err)
	assert.Contains(t, []string{ProposalStatusConfirmed, ProposalStatusCancelled}, stored.Status)
}

// AC-15: clearing the session advances the generation; a late confirm is
// refused with 409 semantics and executes nothing.
func TestActionProposalSessionGenerationFence(t *testing.T) {
	st := newProposalStore(t)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	seedProposalStrategy(t, st, "strat-1")
	p := newTestProposal(t, st, "strategy.update", now)

	_, err := st.AgentTask().ClearSession(context.Background(), proposalTestUser, AgentTaskChannelWeb, 0)
	require.NoError(t, err)

	var calls atomic.Int32
	_, _, err = st.ActionProposal().Confirm(context.Background(), proposalTestUser, p.ID, "confirm", now, nil,
		func(tx *gorm.DB, p *ActionProposal, option string) (ProposalResult, error) {
			calls.Add(1)
			return ProposalResult{}, nil
		})
	require.ErrorIs(t, err, ErrProposalStale)
	assert.Equal(t, int32(0), calls.Load())
	stored, err := st.ActionProposal().GetForUser(context.Background(), proposalTestUser, p.ID)
	require.NoError(t, err)
	assert.Equal(t, ProposalStatusSuperseded, stored.Status)

	marked, err := st.ActionProposal().InvalidateSession(context.Background(), proposalTestUser, AgentTaskChannelWeb, 1, now)
	require.NoError(t, err)
	assert.Equal(t, int64(0), marked, "the row is already superseded")
}

// AC-05: a changed affected set (another trader was bound after the card was
// shown) is refused and re-displayed, not silently applied.
func TestActionProposalRejectsChangedAffectedSet(t *testing.T) {
	st := newProposalStore(t)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	seedProposalStrategy(t, st, "strat-1")
	p := newTestProposal(t, st, "strategy.update", now)
	// Fixture setup: set the card's stored affected set before confirm runs.
	require.NoError(t, st.GormDB().Model(&ActionProposal{}).Where("id = ?", p.ID).
		Update("affected_set", `[{"trader_id":"trader-a","trader_name":"A","is_running":false}]`).Error)

	_, _, err := st.ActionProposal().Confirm(context.Background(), proposalTestUser, p.ID, "confirm", now,
		func(tx *gorm.DB, p *ActionProposal) error {
			if p.AffectedSet != `[{"trader_id":"trader-a","trader_name":"A","is_running":false},{"trader_id":"trader-b","trader_name":"B","is_running":false}]` {
				return ErrProposalStale
			}
			return nil
		}, nil)
	require.ErrorIs(t, err, ErrProposalStale)
}

// AC-02: the option must be one the card showed. An unknown option is a 400
// semantic validation error and never reaches the executor.
func TestActionProposalRejectsInvalidOption(t *testing.T) {
	st := newProposalStore(t)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	seedProposalStrategy(t, st, "strat-1")
	p := newTestProposal(t, st, "strategy.update", now)

	_, _, err := st.ActionProposal().Confirm(context.Background(), proposalTestUser, p.ID, "yolo", now, nil,
		func(tx *gorm.DB, p *ActionProposal, option string) (ProposalResult, error) {
			t.Fatal("executor must not run for an invalid option")
			return ProposalResult{}, nil
		})
	require.ErrorIs(t, err, ErrProposalInvalidOption)
}

func TestActionProposalExecutingGuardsAndClaimFinalize(t *testing.T) {
	st := newProposalStore(t)
	now := time.Now().UTC()
	p := newTestProposal(t, st, "trader.stop", now)

	claimed, opt, already, err := st.ActionProposal().ClaimExecuting(
		context.Background(), proposalTestUser, p.ID, "confirm", now, nil,
	)
	require.NoError(t, err)
	assert.False(t, already)
	assert.Equal(t, "confirm", opt)
	assert.Equal(t, ProposalStatusExecuting, claimed.Status)

	// Cancel, Confirm, and a second ClaimExecuting must all fail closed with ErrProposalAlreadyResolved.
	_, err = st.ActionProposal().Cancel(context.Background(), proposalTestUser, p.ID, now)
	require.ErrorIs(t, err, ErrProposalAlreadyResolved)

	_, _, err = st.ActionProposal().Confirm(context.Background(), proposalTestUser, p.ID, "confirm", now, nil, nil)
	require.ErrorIs(t, err, ErrProposalAlreadyResolved)

	_, _, _, err = st.ActionProposal().ClaimExecuting(context.Background(), proposalTestUser, p.ID, "confirm", now, nil)
	require.ErrorIs(t, err, ErrProposalAlreadyResolved)

	// FinalizeExecuting moves executing -> confirmed once; a second finalize is rejected.
	finalRow, err := st.ActionProposal().FinalizeExecuting(
		context.Background(), proposalTestUser, p.ID, now, ProposalResult{Stage: "succeeded"}, nil,
	)
	require.NoError(t, err)
	assert.Equal(t, ProposalStatusConfirmed, finalRow.Status)

	_, err = st.ActionProposal().FinalizeExecuting(
		context.Background(), proposalTestUser, p.ID, now, ProposalResult{Stage: "succeeded"}, nil,
	)
	require.ErrorIs(t, err, ErrProposalAlreadyResolved)

	// A validation error that is NOT ErrProposalStale must not supersede the row.
	p2 := newTestProposal(t, st, "trader.start", now)
	sentinel := errors.New("model disabled")
	_, _, _, err = st.ActionProposal().ClaimExecuting(
		context.Background(), proposalTestUser, p2.ID, "confirm", now,
		func(_ *gorm.DB, _ *ActionProposal) error { return sentinel },
	)
	require.ErrorIs(t, err, sentinel)
	still, err := st.ActionProposal().GetForUser(context.Background(), proposalTestUser, p2.ID)
	require.NoError(t, err)
	assert.Equal(t, ProposalStatusPending, still.Status)

	// An execution failure moves executing -> failed and never reverts to pending.
	_, _, _, err = st.ActionProposal().ClaimExecuting(context.Background(), proposalTestUser, p2.ID, "confirm", now, nil)
	require.NoError(t, err)
	failedRow, err := st.ActionProposal().FinalizeExecuting(
		context.Background(), proposalTestUser, p2.ID, now, ProposalResult{}, errors.New("boom"),
	)
	require.NoError(t, err)
	assert.Equal(t, ProposalStatusFailed, failedRow.Status)
}
