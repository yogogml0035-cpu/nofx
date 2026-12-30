package trader

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/kernel"
	"nofx/market"
	"nofx/mcp"
	"nofx/store"
)

type protocolRecorder struct {
	mu    sync.Mutex
	paths []string
}

func (r *protocolRecorder) record(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.paths = append(r.paths, path)
}

func (r *protocolRecorder) hits() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.paths...)
}

// newProtocolUpstream answers both wire formats and records which protocol
// path each decision request actually hit.
func newProtocolUpstream(t *testing.T) (*httptest.Server, *protocolRecorder) {
	t.Helper()
	rec := &protocolRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r.URL.Path)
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

// useUpstream points the trader's current client at the test server. The
// production client keeps its SSRF-guarded transport, which cannot reach
// loopback.
func useUpstream(t *testing.T, at *AutoTrader, srv *httptest.Server) {
	t.Helper()
	embedder, ok := at.currentAIClient().(mcp.ClientEmbedder)
	require.True(t, ok, "the provider client must expose its base client")
	embedder.BaseClient().HTTPClient = srv.Client()
}

func protocolStrategyConfig() store.StrategyConfig {
	cfg := store.GetDefaultStrategyConfig("en")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"15m"}
	cfg.Indicators.Klines.PrimaryTimeframe = "15m"
	cfg.Indicators.Klines.PrimaryCount = 30
	return cfg
}

// protocolDecisionContext carries one closed 15m series so the decision
// harness renders a prompt without touching the network.
func protocolDecisionContext() *kernel.Context {
	base := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	klines := make([]market.KlineBar, 30)
	for i := range klines {
		price := 90000.0 + float64(i)*50
		klines[i] = market.KlineBar{
			Time:   base.Add(time.Duration(i) * 15 * time.Minute).UnixMilli(),
			Open:   price,
			High:   price + 100,
			Low:    price - 80,
			Close:  price + 40,
			Volume: 1_000_000 + float64(i)*1000,
		}
	}
	closedOpen := klines[len(klines)-2].Time
	fr := 0.0001
	return &kernel.Context{
		CurrentTime:    time.UnixMilli(closedOpen + 15*60*1000 + 5000).UTC().Format("2006-01-02 15:04:05 UTC"),
		CallCount:      10,
		RuntimeMinutes: 120,
		Account:        kernel.AccountInfo{Principal: 1000, TotalEquity: 1000, AvailableBalance: 1000},
		CandidateCoins: []kernel.CandidateCoin{{Symbol: "BTCUSDT", Sources: []string{"static"}}},
		MarketDataMap: map[string]*market.Data{
			"BTCUSDT": {
				Symbol:        "BTCUSDT",
				CurrentPrice:  91500,
				PriceChange1h: 0.8,
				PriceChange4h: 1.5,
				FundingRate:   &fr,
				OpenInterest:  &market.OIData{Latest: 500_000_000, Average: 480_000_000},
				TimeframeData: map[string]*market.TimeframeSeriesData{
					"15m": {
						Timeframe:         "15m",
						Klines:            klines,
						LastBarStatus:     "open",
						LastClosedBarTime: closedOpen,
					},
				},
			},
		},
	}
}

// The first decision cycle of a trader built from its AutoTraderConfig must
// speak the protocol the config carries, not the provider default.
func TestNewAutoTraderSpeaksTheConfiguredProtocol(t *testing.T) {
	cases := []struct {
		name     string
		protocol mcp.APIProtocol
		wantPath string
	}{
		{"responses", mcp.APIProtocolOpenAIResponses, "/responses"},
		{"chat completions", mcp.APIProtocolOpenAIChatCompletions, "/chat/completions"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := newProtocolUpstream(t)
			cfg := protocolStrategyConfig()
			at, err := NewAutoTrader(AutoTraderConfig{
				ID: "trader-protocol-" + strings.ToLower(tc.name), Name: "trader-protocol", AIModel: "openai",
				Exchange: "gate", GateAPIKey: "k", GateSecretKey: "s",
				CustomAPIKey: "sk-test", CustomAPIURL: srv.URL, CustomModelName: "gpt-test",
				APIProtocol: tc.protocol, ContextWindow: 128_000, MaxOutputTokens: 32_000,
				InitialBalance: 100, StrategyConfig: &cfg,
			}, nil, "user-1")
			require.NoError(t, err)
			require.Equal(t, tc.protocol, at.AIProtocol())
			at.harnessLoop = kernel.InProcessDecisionLoop()
			at.cycleNumber++ // one cycle per subtest, so the schedule key differs

			useUpstream(t, at, srv)
			_, err = requestFullDecision(at, protocolDecisionContext(), at.currentAIClient(), at.strategyEngine, "balanced")
			require.NoError(t, err)
			require.Equal(t, []string{tc.wantPath}, rec.hits())
		})
	}
}

// A protocol-only ReloadAIModel must swap the running client so the next
// decision cycle uses the new wire protocol.
func TestReloadAIModelSwitchesTheWireProtocol(t *testing.T) {
	srv, rec := newProtocolUpstream(t)
	cfg := protocolStrategyConfig()
	at := &AutoTrader{
		id:              "reload-protocol",
		name:            "reload-protocol",
		aiModel:         "openai",
		effectiveAPIKey: "sk-test",
		mcpClient: mcp.NewClient(
			mcp.WithProvider(mcp.ProviderOpenAI),
			mcp.WithAPIKey("sk-test"),
			mcp.WithBaseURL(srv.URL),
			mcp.WithModel("gpt-test"),
			mcp.WithAPIProtocol(mcp.APIProtocolOpenAIChatCompletions),
		),
		strategyEngine: kernel.NewStrategyEngine(&cfg),
	}
	at.harnessLoop = kernel.InProcessDecisionLoop()
	useUpstream(t, at, srv)
	_, err := requestFullDecision(at, protocolDecisionContext(), at.currentAIClient(), at.strategyEngine, "balanced")
	require.NoError(t, err)
	require.Equal(t, []string{"/chat/completions"}, rec.hits())

	model := &store.AIModel{
		ID: "m", Name: "M", Provider: "openai", APIKey: "sk-test",
		CustomAPIURL: srv.URL, CustomModelName: "gpt-test",
		APIProtocol:   string(mcp.APIProtocolOpenAIResponses),
		ContextWindow: 128_000, MaxOutputTokens: 32_000, ReasoningEffort: "low",
	}
	require.NoError(t, at.ReloadAIModel(model))
	require.Equal(t, mcp.APIProtocolOpenAIResponses, at.AIProtocol())
	at.harnessLoop = kernel.InProcessDecisionLoop()

	useUpstream(t, at, srv)
	_, err = requestFullDecision(at, protocolDecisionContext(), at.currentAIClient(), at.strategyEngine, "balanced")
	require.NoError(t, err)
	require.Equal(t, []string{"/chat/completions", "/responses"}, rec.hits())
}

// AC-06: the normal trader's model client makes one transport attempt. A lost
// response after the upstream accepted is left to the Harness step marker,
// which never redoes an accepted paid step.
func TestNormalTraderModelClientPinsOneTransportAttempt(t *testing.T) {
	srv, _ := newProtocolUpstream(t)
	cfg := protocolStrategyConfig()
	at, err := NewAutoTrader(AutoTraderConfig{
		ID: "trader-retry", Name: "trader-retry", AIModel: "openai",
		Exchange: "gate", GateAPIKey: "k", GateSecretKey: "s",
		CustomAPIKey: "sk-test", CustomAPIURL: srv.URL, CustomModelName: "gpt-test",
		APIProtocol: mcp.APIProtocolOpenAIChatCompletions, ContextWindow: 128_000, MaxOutputTokens: 32_000,
		InitialBalance: 100, StrategyConfig: &cfg,
	}, nil, "user-1")
	require.NoError(t, err)
	embedder, ok := at.currentAIClient().(mcp.ClientEmbedder)
	require.True(t, ok)
	assert.Equal(t, 1, embedder.BaseClient().Cfg.MaxRetries)
}

func TestHarnessModelCallerPinsOneTransportAttempt(t *testing.T) {
	caller, err := harness.NewMCPModelCaller(harness.Credential{
		Provider: "openai", Model: "gpt-test", BaseURL: "http://127.0.0.1:1",
		APIKey: "sk-test", Protocol: mcp.APIProtocolOpenAIChatCompletions,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, caller.Client.Cfg.MaxRetries)
}

func lostAcceptedResponseServer(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		conn, _, err := hijacker.Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
}

// AC-06: although mcp.MaxRetryTimes remains the global default 3 for other
// callers, a normal trader client makes exactly one transport attempt per
// request, including after a reload. A lost response is left for the Harness
// step marker rather than re-paid by the API transport.
func TestNormalTraderClientDoesNotRetryLostAcceptedResponse(t *testing.T) {
	var hits atomic.Int32
	srv := lostAcceptedResponseServer(t, &hits)
	defer srv.Close()
	cfg := protocolStrategyConfig()
	at, err := NewAutoTrader(AutoTraderConfig{
		ID: "trader-no-retry", Name: "trader-no-retry", AIModel: "openai",
		Exchange: "gate", GateAPIKey: "k", GateSecretKey: "s",
		CustomAPIKey: "sk-test", CustomAPIURL: srv.URL, CustomModelName: "gpt-test",
		APIProtocol: mcp.APIProtocolOpenAIChatCompletions, ContextWindow: 128_000, MaxOutputTokens: 32_000,
		InitialBalance: 100, StrategyConfig: &cfg,
	}, nil, "user-1")
	require.NoError(t, err)
	useUpstream(t, at, srv)

	_, err = at.currentAIClient().CallWithRequestFull(&mcp.Request{
		Messages: []mcp.Message{mcp.NewUserMessage("analyze")},
	})
	require.Error(t, err)
	assert.Equal(t, int32(1), hits.Load(), "the initial normal client must make one transport attempt")

	require.NoError(t, at.ReloadAIModel(&store.AIModel{
		ID: "reload-no-retry", Name: "reload", Provider: "openai", APIKey: "sk-test",
		CustomAPIURL: srv.URL, CustomModelName: "gpt-test",
		APIProtocol:   string(mcp.APIProtocolOpenAIChatCompletions),
		ContextWindow: 128_000, MaxOutputTokens: 32_000, ReasoningEffort: "low",
	}))
	useUpstream(t, at, srv)
	_, err = at.currentAIClient().CallWithRequestFull(&mcp.Request{
		Messages: []mcp.Message{mcp.NewUserMessage("analyze after reload")},
	})
	require.Error(t, err)
	assert.Equal(t, int32(2), hits.Load(), "a reloaded normal client must also make one attempt")
}
