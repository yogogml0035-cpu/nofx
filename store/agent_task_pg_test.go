package store

import (
	"context"
	"errors"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// AC-13: the task/event migration, concurrent create and the seq unique
// constraint run on an isolated PostgreSQL database. Skipped unless the
// harness points NOFX_TEST_PG_* at a disposable database.
func TestAgentTaskMigrationAndConcurrencyPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL agent task test skipped")
	}
	cfg := DBConfig{
		Type: DBTypePostgres, Host: host, Port: 15443, User: os.Getenv("NOFX_TEST_PG_USER"),
		Password: os.Getenv("NOFX_TEST_PG_PASSWORD"), DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
	if port, err := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT")); err == nil && port > 0 {
		cfg.Port = port
	}
	st, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tasks := st.AgentTask()
	ctx := context.Background()

	// A second connection reads the same rows back.
	st2, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st2.Close() })

	requestID := "pg-create-" + NewAgentTaskID()
	req := CreateAgentTaskRequest{
		ID: "pg-task-" + NewAgentTaskID(), UserID: "pg-user", Channel: AgentTaskChannelWeb,
		SessionGeneration: 0, RequestID: requestID, RequestDigest: "pg-digest",
		Role: AgentTaskRoleAssistant, ModelID: "pg-model", InputJSON: `{}`,
		Deadline: time.Now().Add(AgentTaskTimeout).UTC(),
	}
	var wg sync.WaitGroup
	var createdCount int64
	var mu sync.Mutex
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, created, err := tasks.CreateTask(ctx, req)
			if err != nil {
				t.Errorf("postgres concurrent create: %v", err)
				return
			}
			if created {
				mu.Lock()
				createdCount++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, int64(1), createdCount, "exactly one concurrent create may win")

	_, err = tasks.MarkRunning(ctx, req.ID)
	require.NoError(t, err)
	for source := 1; source <= 8; source++ {
		queued := false
		for attempt := 0; attempt < 50 && !queued; attempt++ {
			_, _, err := tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
				TaskID: req.ID, Attempt: 1, SourceSeq: int64(source), Type: AgentTaskEventTypeDelta,
				Payload: `{"text":"x"}`,
			})
			if err == nil {
				queued = true
				break
			}
			if !errors.Is(err, ErrAgentTaskSeqConflict) {
				t.Fatalf("postgres append source %d: %v", source, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
		require.True(t, queued, "postgres append source %d did not commit", source)
	}
	events, err := tasks.ListTaskEvents(ctx, "pg-user", AgentTaskChannelWeb, req.ID, 0, 100)
	require.NoError(t, err)
	require.Len(t, events, 8)
	seen := map[int64]bool{}
	for _, event := range events {
		assert.False(t, seen[event.Seq], "postgres assigned seq %d twice", event.Seq)
		seen[event.Seq] = true
	}
	assert.Len(t, seen, 8)

	// The unique constraints reject a duplicate seq and a duplicate source_seq.
	dup := AgentTaskEvent{
		TaskID: req.ID, Seq: 1, Attempt: 1, SourceSeq: 100, Type: AgentTaskEventTypeDelta,
		Payload: `{}`, SizeBytes: 2, CreatedAt: time.Now().UTC(),
	}
	require.Error(t, st.GormDB().Create(&dup).Error, "duplicate seq must violate the primary key")
	dupSource := AgentTaskEvent{
		TaskID: req.ID, Seq: 100, Attempt: 1, SourceSeq: 1, Type: AgentTaskEventTypeDelta,
		Payload: `{}`, SizeBytes: 2, CreatedAt: time.Now().UTC(),
	}
	require.Error(t, st.GormDB().Create(&dupSource).Error, "duplicate source_seq must violate the unique key")

	// Second connection read-back.
	rereadTask, err := st2.AgentTask().GetTask(ctx, req.ID)
	require.NoError(t, err)
	assert.Equal(t, requestID, rereadTask.RequestID)
	assert.Equal(t, int64(8), rereadTask.LastSeq)
	rereadEvents, err := st2.AgentTask().ListTaskEvents(ctx, "pg-user", AgentTaskChannelWeb, req.ID, 0, 100)
	require.NoError(t, err)
	assert.Len(t, rereadEvents, 8)

	t.Logf("Postgres agent task case hit: create_winners=1 events=%d second_connection_events=%d",
		len(events), len(rereadEvents))
}
