package trader

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/mcp"
	"nofx/store"
)

type bodyRecorder struct {
	mu     sync.Mutex
	bodies []string
}

func (r *bodyRecorder) last() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.bodies) == 0 {
		return ""
	}
	return r.bodies[len(r.bodies)-1]
}

// newBodyUpstream answers a decision call and records the request body.
func newBodyUpstream(t *testing.T) (*httptest.Server, *bodyRecorder) {
	t.Helper()
	rec := &bodyRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rec.mu.Lock()
		rec.bodies = append(rec.bodies, string(raw))
		rec.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/responses" {
			_, _ = w.Write([]byte(`{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"<decision>[]</decision>"}]}],"usage":{"input_tokens":100,"output_tokens":10,"total_tokens":110}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","choices":[{"message":{"role":"assistant","content":"<decision>[]</decision>"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}}`))
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func markerStrategy(t *testing.T, marker string) store.StrategyConfig {
	t.Helper()
	cfg := protocolStrategyConfig()
	cfg.PromptSections.RoleDefinition = "You trade " + marker + " only."
	return cfg
}

func newAdoptionStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "adoption.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func createMarkerStrategy(t *testing.T, st *store.Store, id, marker string) *store.Strategy {
	t.Helper()
	raw, err := json.Marshal(markerStrategy(t, marker))
	require.NoError(t, err)
	row := &store.Strategy{ID: id, UserID: "user-1", Name: id, Config: string(raw)}
	require.NoError(t, st.Strategy().Create(row))
	return row
}

func newAdoptedTrader(t *testing.T, st *store.Store, srv *httptest.Server, strategyID string, version int64, cfg *store.StrategyConfig) *AutoTrader {
	t.Helper()
	at, err := NewAutoTrader(AutoTraderConfig{
		ID: "trader-adopt", Name: "trader-adopt", AIModel: "openai",
		Exchange: "gate", GateAPIKey: "k", GateSecretKey: "s",
		CustomAPIKey: "sk-test", CustomAPIURL: srv.URL, CustomModelName: "gpt-test",
		APIProtocol: mcp.APIProtocolOpenAIChatCompletions, ContextWindow: 128_000, MaxOutputTokens: 32_000,
		InitialBalance: 100, StrategyConfig: cfg,
		StrategyRef:   store.RunStrategyRef{ID: strategyID, Version: version},
		ModelRevision: "model-1@1700000000",
	}, st, "user-1")
	require.NoError(t, err)
	useUpstream(t, at, srv)
	return at
}

// AC-01: the next real request after a save still carries the adopted config
// and version, proven on the recorded request body.
func TestRunningTraderSendsTheAdoptedConfigAfterSave(t *testing.T) {
	st := newAdoptionStore(t)
	createMarkerStrategy(t, st, "strategy-adopt", "BTCUSDT STRATEGY-V1")
	snapshot, err := st.Strategy().Adopt("user-1", "strategy-adopt")
	require.NoError(t, err)

	// The user saves ETH while the trader runs.
	row, err := st.Strategy().Get("user-1", "strategy-adopt")
	require.NoError(t, err)
	var latest store.StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(row.Config), &latest))
	latest.PromptSections.RoleDefinition = "You trade ETHUSDT STRATEGY-V2 only."
	raw, err := json.Marshal(latest)
	require.NoError(t, err)
	row.Config = string(raw)
	_, err = st.Strategy().SaveVersion(row, row.Version)
	require.NoError(t, err)

	// The running instance was built from the snapshot, exactly as the manager
	// loads it (store.RunSnapshot -> ParseConfig -> NewAutoTrader).
	var adopted store.StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(snapshot.Config), &adopted))
	srv, rec := newBodyUpstream(t)
	at := newAdoptedTrader(t, st, srv, "strategy-adopt", snapshot.Version, &adopted)

	candidates, err := at.GetCandidateCoins()
	require.NoError(t, err)
	require.Equal(t, []string{"BTCUSDT"}, []string{candidates[0].Symbol}, "the context is fed from the adopted config")
	at.harnessLoop = kernel.InProcessDecisionLoop()
	_, err = requestFullDecision(at, protocolDecisionContext(), at.currentAIClient(), at.strategyEngine, "balanced")
	require.NoError(t, err)
	body := rec.last()
	require.Contains(t, body, "BTCUSDT STRATEGY-V1")
	require.NotContains(t, body, "STRATEGY-V2", "the pending save must not reach the running request")
	require.Equal(t, int64(1), at.AdoptedStrategy().Version)
}

// AC-04: a model-protocol reload swaps only the model part; the strategy
// version and the next request body keep the adopted config.
func TestModelReloadKeepsTheStrategyVersion(t *testing.T) {
	st := newAdoptionStore(t)
	createMarkerStrategy(t, st, "strategy-reload", "BTCUSDT STRATEGY-V1")
	snapshot, err := st.Strategy().Adopt("user-1", "strategy-reload")
	require.NoError(t, err)
	var adopted store.StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(snapshot.Config), &adopted))
	srv, rec := newBodyUpstream(t)
	at := newAdoptedTrader(t, st, srv, "strategy-reload", snapshot.Version, &adopted)
	before := at.ModelRevision()

	model := &store.AIModel{
		ID: "model-2", Name: "M2", Provider: "openai", APIKey: "sk-test",
		CustomAPIURL: srv.URL, CustomModelName: "gpt-test",
		APIProtocol: string(mcp.APIProtocolOpenAIResponses), ContextWindow: 128_000, MaxOutputTokens: 32_000,
	}
	require.NoError(t, at.ReloadAIModel(model))
	require.NotEqual(t, before, at.ModelRevision(), "the model revision follows the reload")
	require.Equal(t, store.RunStrategyRef{ID: "strategy-reload", Version: 1}, at.AdoptedStrategy())

	at.cycleNumber++ // the next cycle is a new schedule registration
	at.harnessLoop = kernel.InProcessDecisionLoop()
	useUpstream(t, at, srv)
	_, err = requestFullDecision(at, protocolDecisionContext(), at.currentAIClient(), at.strategyEngine, "balanced")
	require.NoError(t, err)
	require.Contains(t, rec.last(), "BTCUSDT STRATEGY-V1", "the request after the reload keeps the adopted strategy")
	require.Equal(t, mcp.APIProtocolOpenAIResponses, at.AIProtocol(), "only the model protocol changed")
}

// AC-13: every saved decision carries the batch, the adopted version and the
// model revision it was rendered with.
func TestSavedDecisionCarriesRunEvidence(t *testing.T) {
	st := newAdoptionStore(t)
	srv, _ := newBodyUpstream(t)
	cfg := markerStrategy(t, "BTCUSDT")
	at := newAdoptedTrader(t, st, srv, "strategy-ev", 2, &cfg)
	at.SetRunBatch(7)
	require.NoError(t, at.saveDecision(&store.DecisionRecord{ExecutionLog: []string{}}))

	records, err := st.Decision().GetLatestRecords("trader-adopt", 1)
	require.NoError(t, err)
	require.Equal(t, int64(7), records[0].RunID)
	require.Equal(t, "strategy-ev", records[0].StrategyID)
	require.Equal(t, int64(2), records[0].StrategyVersion)
	require.Equal(t, "model-1@1700000000", records[0].ModelRevision)
}

// AC-14: a new run batch reads only its own reasoning; the previous batch's
// records stay in the database as history.
func TestNewRunBatchIsolatesRecentDecisions(t *testing.T) {
	st := newAdoptionStore(t)
	for _, rec := range []struct {
		run  int64
		note string
	}{
		{1, "OLDUSDT"}, {1, "OLDUSDT"}, {2, "NEWUSDT"},
	} {
		require.NoError(t, st.Decision().LogDecision(&store.DecisionRecord{
			TraderID: "test-trader", CycleNumber: int(rec.run), RunID: rec.run,
			Decisions: []store.DecisionAction{{Action: "wait", Symbol: rec.note, Success: true}},
		}))
	}
	stub := &ownershipStub{}
	at := newOwnershipTrader(stub)
	at.store = st
	at.userID = "user-1"
	at.SetRunBatch(2)

	ctx, err := at.buildTradingContext()
	require.NoError(t, err)
	require.Len(t, ctx.RecentDecisions, 1, "only the current batch's reasoning is replayed")
	require.Equal(t, "wait NEWUSDT", ctx.RecentDecisions[0].Summary)

	// History is kept: a reader of the whole trader still sees all three.
	all, err := st.Decision().GetLatestRecords("test-trader", 10)
	require.NoError(t, err)
	require.Len(t, all, 3)
}

func TestModelRevisionOfAReloadedModel(t *testing.T) {
	at := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	base := &store.AIModel{ID: "m", UpdatedAt: at, APIKey: "sk-1", CustomAPIURL: "https://a.example/v1", Enabled: true}
	baseRev := ModelRevisionOf(base)
	require.Equal(t, baseRev, ModelRevisionOf(&store.AIModel{ID: "m", UpdatedAt: at, APIKey: "sk-1", CustomAPIURL: "https://a.example/v1", Enabled: true}))

	sameSec := &store.AIModel{ID: "m", UpdatedAt: at.Add(500 * time.Millisecond), APIKey: "sk-1", CustomAPIURL: "https://a.example/v1", Enabled: true}
	require.NotEqual(t, baseRev, ModelRevisionOf(sameSec), "same-second nanosecond update must change revision")

	rotatedKey := &store.AIModel{ID: "m", UpdatedAt: at, APIKey: "sk-2", CustomAPIURL: "https://a.example/v1", Enabled: true}
	require.NotEqual(t, baseRev, ModelRevisionOf(rotatedKey), "in-place API key change must change revision")

	changedURL := &store.AIModel{ID: "m", UpdatedAt: at, APIKey: "sk-1", CustomAPIURL: "https://b.example/v1", Enabled: true}
	require.NotEqual(t, baseRev, ModelRevisionOf(changedURL), "in-place endpoint change must change revision")

	disabled := &store.AIModel{ID: "m", UpdatedAt: at, APIKey: "sk-1", CustomAPIURL: "https://a.example/v1", Enabled: false}
	require.NotEqual(t, baseRev, ModelRevisionOf(disabled), "in-place enabled toggle must change revision")

	require.Equal(t, "m", ModelRevisionOf(&store.AIModel{ID: "m"}), "a zero timestamp with empty auth fields yields the bare model id")
	require.Empty(t, ModelRevisionOf(nil), "no model yields no revision")
}
