package store

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestConcurrentCapabilityUpdatesPostgres runs the same read-modify-write race
// against a real PostgreSQL instance. It is skipped unless the test harness
// points NOFX_TEST_PG_* at a disposable database:
//
//	NOFX_TEST_PG_HOST=127.0.0.1 NOFX_TEST_PG_PORT=15433 \
//	NOFX_TEST_PG_USER=postgres NOFX_TEST_PG_PASSWORD=... \
//	NOFX_TEST_PG_DB=item52_test go test ./store -run Postgres
func TestConcurrentCapabilityUpdatesPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL concurrency test skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	if port == 0 {
		// Same disposable instance as TestTraderSchemaAddsPromptBudgetColumnsPostgres.
		port = 15437
	}
	st, err := NewWithConfig(DBConfig{
		Type:     DBTypePostgres,
		Host:     host,
		Port:     port,
		User:     os.Getenv("NOFX_TEST_PG_USER"),
		Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName:   os.Getenv("NOFX_TEST_PG_DB"),
		SSLMode:  "disable",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.AIModel().UpdateWithName("default", "default_deepseek", "DeepSeek", true, "sk-test", "", "m", "low"))
	contextWindow := 1_000_000
	maxOutput := 65_536
	require.NoError(t, st.AIModel().UpdateWithNameAndCapability(
		"default", "default_deepseek", "", true, "", "", "", "",
		ModelCapabilityUpdate{ContextWindow: &contextWindow, MaxOutputTokens: &maxOutput},
	))

	const rounds = 80
	var wg sync.WaitGroup
	start := make(chan struct{})
	var expectedRejections int32
	var failures int32
	for i := 0; i < rounds; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			var update ModelCapabilityUpdate
			if i%2 == 0 {
				ctx := 1_000_000
				max := 900_000
				update = ModelCapabilityUpdate{ContextWindow: &ctx, MaxOutputTokens: &max}
			} else {
				ctx := 100_000
				update = ModelCapabilityUpdate{ContextWindow: &ctx}
			}
			err := st.AIModel().UpdateWithNameAndCapability(
				"default", "default_deepseek", "", true, "", "", "", "", update,
			)
			if err != nil {
				if errors.Is(err, ErrModelCapabilityConflict) || strings.Contains(err.Error(), "must not exceed") {
					atomic.AddInt32(&expectedRejections, 1)
				} else {
					atomic.AddInt32(&failures, 1)
					t.Logf("unexpected postgres update error: %v", err)
				}
			}
		}(i)
	}
	close(start)
	wg.Wait()

	stored, err := st.AIModel().Get("default", "default_deepseek")
	require.NoError(t, err)
	require.Greater(t, stored.ContextWindow, 0)
	require.Greater(t, stored.MaxOutputTokens, 0)
	require.LessOrEqual(t, stored.MaxOutputTokens, stored.ContextWindow,
		"postgres concurrent partial updates must not persist max_output > context (%d/%d)",
		stored.MaxOutputTokens, stored.ContextWindow)
	if failures != 0 {
		t.Fatalf("unexpected postgres failures: %d", failures)
	}
	t.Logf("postgres concurrency rounds=%d expected_rejections=%d final=%d/%d",
		rounds, expectedRejections, stored.ContextWindow, stored.MaxOutputTokens)
}
