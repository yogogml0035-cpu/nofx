package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/manager"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/gate/gatefake"
)

func TestFinalizeExecutingSucceedsWithCancelledContext(t *testing.T) {
	fake := gatefake.New()
	t.Cleanup(fake.Close)
	fake.SetAccount("0123456789abcdef0123456789abcdef", 58000904)

	target, err := url.Parse(fake.URL)
	require.NoError(t, err)
	rp := httputil.NewSingleHostReverseProxy(target)

	var (
		mu         sync.Mutex
		cancelFn   context.CancelFunc
		cancelOnce bool
	)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fn := cancelFn
		shouldCancel := fn != nil && !cancelOnce
		if shouldCancel {
			cancelOnce = true
		}
		mu.Unlock()
		if shouldCancel {
			fn()
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)

	t.Setenv("GATE_API_BASE_PATH", proxy.URL)
	t.Setenv("GATE_WS_URL", fake.WSURL)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())

	st, err := store.New(filepath.Join(t.TempDir(), "n5-cancel.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tm := manager.NewTraderManager()
	t.Cleanup(tm.StopAll)

	require.NoError(t, st.AIModel().Create("user-a", "model-user-a", "Model A", "deepseek", true, "sk-test-a", ""))
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "model-user-a").
		UpdateColumns(map[string]any{"context_window": 1_000_000, "max_output_tokens": 65_536}).Error)
	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-user-a", UserID: "user-a", Name: "Gate A", Type: "cex",
		ExchangeType: "gate", Enabled: true,
		APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
	}).Error)

	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m"}
	cfg.Indicators.Klines.PrimaryTimeframe = "5m"
	cfg.Indicators.Klines.PrimaryCount = 10
	cfgJSON, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-a1", UserID: "user-a", Name: "S", Config: string(cfgJSON),
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-a-stopped", UserID: "user-a", Name: "Stopped",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-a1",
		InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
	}))
	a := New(tm, st, DefaultConfig(), slog.Default())
	require.NoError(t, tm.LoadUserTradersFromStore(st, "user-a"))

	p := oneProposal(t, &proposalTestEnv{agent: a, store: st, tm: tm}, "manage_trader", `{"action":"start","trader_id":"trader-a-stopped"}`)
	ctx, cancel := context.WithCancel(context.Background())
	mu.Lock()
	cancelFn = cancel
	mu.Unlock()

	_, execErr := a.ConfirmProposal(ctx, "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.Error(t, execErr)

	row, getErr := st.ActionProposal().GetForUser(context.Background(), "user-a", p.ProposalID)
	require.NoError(t, getErr)
	assert.NotEqual(t, store.ProposalStatusExecuting, row.Status, "cancelled request context must not leave proposal stuck in executing")
	assert.Equal(t, store.ProposalStatusFailed, row.Status)
}

type countingKeeperStub struct {
	trader.Trader
	calls atomic.Int64
}

func (s *countingKeeperStub) GetPositions() ([]map[string]interface{}, error) {
	return nil, nil
}
func (s *countingKeeperStub) ClearPositionsCache() {}
func (s *countingKeeperStub) SyncOrdersFromGate(string, string, string, *store.Store) error {
	s.calls.Add(1)
	return nil
}

func TestStartTraderRuntimePreservesKeeperOnHandoverRequired(t *testing.T) {
	fake := gatefake.New()
	t.Cleanup(fake.Close)
	fake.SetAccount("0123456789abcdef0123456789abcdef", 58000905)
	fake.SetPositions("0123456789abcdef0123456789abcdef", []gatefake.Position{
		{Contract: "BTC_USDT", Size: "1", EntryPrice: "50000", MarkPrice: "50100", Leverage: "10", User: 58000905},
	})

	t.Setenv("GATE_API_BASE_PATH", fake.URL)
	t.Setenv("GATE_WS_URL", fake.WSURL)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())

	prevInterval := trader.StopKeeperSyncInterval
	trader.StopKeeperSyncInterval = 15 * time.Millisecond
	t.Cleanup(func() { trader.StopKeeperSyncInterval = prevInterval })

	st, err := store.New(filepath.Join(t.TempDir(), "low2-keeper.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tm := manager.NewTraderManager()
	t.Cleanup(tm.StopAll)
	stub := &countingKeeperStub{}
	tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) { return stub, nil })

	require.NoError(t, st.AIModel().Create("user-a", "model-user-a", "Model A", "deepseek", true, "sk-test-a", ""))
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "model-user-a").
		UpdateColumns(map[string]any{"context_window": 1_000_000, "max_output_tokens": 65_536}).Error)
	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-user-a", UserID: "user-a", Name: "Gate A", Type: "cex",
		ExchangeType: "gate", Enabled: true,
		APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
	}).Error)

	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m"}
	cfg.Indicators.Klines.PrimaryTimeframe = "5m"
	cfg.Indicators.Klines.PrimaryCount = 10
	cfgJSON, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-a1", UserID: "user-a", Name: "S", Config: string(cfgJSON),
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-a-stopped", UserID: "user-a", Name: "Stopped",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-a1",
		InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
	}))
	a := New(tm, st, DefaultConfig(), slog.Default())
	require.NoError(t, tm.LoadUserTradersFromStore(st, "user-a"))

	beforeInst, err := tm.GetTrader("trader-a-stopped")
	require.NoError(t, err)
	tm.StartStopKeeper(st, "user-a", "trader-a-stopped")
	require.Eventually(t, func() bool { return stub.calls.Load() > 0 }, time.Second, 10*time.Millisecond)

	_, errPayload := a.startTraderRuntime(context.Background(), "user-a", "trader-a-stopped")
	require.NotEmpty(t, errPayload)
	assert.Contains(t, errPayload, manager.ExecutionHandoverRequired)

	afterInst, err := tm.GetTrader("trader-a-stopped")
	require.NoError(t, err)
	assert.Same(t, beforeInst, afterInst, "HANDOVER_REQUIRED must not replace the registered stopped instance")

	beforeCount := stub.calls.Load()
	require.Eventually(t, func() bool { return stub.calls.Load() > beforeCount }, time.Second, 10*time.Millisecond,
		"HANDOVER_REQUIRED must not tear down the stopped trader's protection keeper")
}
