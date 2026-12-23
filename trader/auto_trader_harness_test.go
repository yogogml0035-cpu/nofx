package trader

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/mcp"
	"nofx/store"
)

func TestRunCycleSerializesConcurrentTriggers(t *testing.T) {
	stub := &ownershipStub{}
	at := newOwnershipTrader(stub)

	var inFlight int32
	var maxInFlight int32
	var calls int32

	prevDec, prevHook := requestFullDecision, decisionSavedHook
	requestFullDecision = func(_ *kernel.Context, _ mcp.AIClient, _ *kernel.StrategyEngine, _ string) (*kernel.FullDecision, error) {
		cur := atomic.AddInt32(&inFlight, 1)
		for {
			prev := atomic.LoadInt32(&maxInFlight)
			if cur <= prev || atomic.CompareAndSwapInt32(&maxInFlight, prev, cur) {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
		atomic.AddInt32(&calls, 1)
		atomic.AddInt32(&inFlight, -1)
		return &kernel.FullDecision{
			Decisions:      []kernel.Decision{},
			HarnessSummary: &store.HarnessRunSummary{Rounds: 1, DecisionKind: "wait"},
		}, nil
	}
	decisionSavedHook = func(*AutoTrader, *store.DecisionRecord) {}
	t.Cleanup(func() {
		requestFullDecision, decisionSavedHook = prevDec, prevHook
	})

	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); _ = at.runCycleWithReason("scheduled") }()
	go func() { defer wg.Done(); _ = at.runCycleWithReason("protection_anomaly") }()
	go func() { defer wg.Done(); _ = at.runCycleWithReason("position_changed") }()
	wg.Wait()

	assert.Equal(t, int32(3), calls)
	assert.Equal(t, int32(1), maxInFlight, "scheduled and high-priority cycles must serialize per trader")
}

func TestRunCyclePersistsToolTraceSummaryAndMemoriesAndInvalidatesOnClose(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "harness_test.db")
	st, err := store.New(dbPath)
	require.NoError(t, err)
	defer st.Close()

	stub := &ownershipStub{}
	at := newOwnershipTrader(stub)
	at.store = st

	prevDec := requestFullDecision
	requestFullDecision = func(_ *kernel.Context, _ mcp.AIClient, _ *kernel.StrategyEngine, _ string) (*kernel.FullDecision, error) {
		return &kernel.FullDecision{
			SystemPrompt: "sys",
			UserPrompt:   "usr",
			CoTTrace:     "checked metrics",
			RawResponse:  "<decision>[]</decision>",
			Decisions:    []kernel.Decision{{Symbol: "BTCUSDT", Action: "wait"}},
			ToolTrace: []store.ToolTraceEntry{{
				ToolCallID: "tc-1", Round: 1, ToolName: kernel.ToolGetContractMetrics,
				Arguments: `{"symbol":"BTCUSDT"}`, ResultSummary: `{"price":90000}`,
				DurationMs: 12, Timestamp: time.Now().UTC().Format(time.RFC3339),
			}},
			HarnessSummary: &store.HarnessRunSummary{
				Rounds: 2, ToolCalls: 1, PromptTokens: 1500, CompletionTokens: 120,
				TotalTokens: 1620, CompactInputChars: 900, DurationMs: 420,
			},
			MemoryUpdates: []kernel.MemoryUpdate{{
				Symbol: "BTCUSDT", Thesis: "watch breakout", KeyLevels: "90000", TTLMinutes: 120,
			}},
		}, nil
	}
	t.Cleanup(func() { requestFullDecision = prevDec })

	require.NoError(t, at.runCycleWithReason("protection_anomaly"))

	records, err := st.Decision().GetLatestRecords(at.id, 5)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Len(t, records[0].ToolTrace, 1)
	assert.Equal(t, kernel.ToolGetContractMetrics, records[0].ToolTrace[0].ToolName)
	require.NotNil(t, records[0].HarnessSummary)
	assert.Equal(t, 2, records[0].HarnessSummary.Rounds)
	assert.Equal(t, 1, records[0].HarnessSummary.ToolCalls)
	assert.Equal(t, "wait", records[0].HarnessSummary.DecisionKind)

	mems, err := st.TraderMemory().ListActive(at.id, time.Now().UTC().UnixMilli(), 10)
	require.NoError(t, err)
	require.Len(t, mems, 1)
	assert.Equal(t, "BTCUSDT", mems[0].Symbol)
	assert.Equal(t, "watch breakout", mems[0].Thesis)

	// Closing the position deterministically invalidates that symbol's active memory.
	at.ClearPeakPnLCache("BTC_USDT", "long")
	afterClose, err := st.TraderMemory().ListActive(at.id, time.Now().UTC().UnixMilli(), 10)
	require.NoError(t, err)
	assert.Empty(t, afterClose)
}
