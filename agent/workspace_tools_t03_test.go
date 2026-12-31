package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/manager"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

func TestWorkspaceReadOnlyToolsProjectKeeperCoverageAndRuntimeT03(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())

	restHits := 0
	exchangeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		restHits++
		w.Header().Set("Content-Type", "application/json")
		p := strings.TrimPrefix(r.URL.Path, "/api/v4")
		switch {
		case strings.HasPrefix(p, "/futures/usdt/contracts/ETH_USDT"):
			_, _ = w.Write([]byte(`{"name":"ETH_USDT","type":"direct","quanto_multiplier":"0.01","order_price_round":"0.01","order_size_min":"0.1","order_size_max":"10000000","market_order_size_max":"100000","enable_decimal":true}`))
		case p == "/futures/usdt/positions":
			_, _ = w.Write([]byte(`[{"contract":"ETH_USDT","size":"-128.5","entry_price":"3000","mark_price":"50000","leverage":"5"}]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	t.Cleanup(exchangeSrv.Close)
	t.Setenv("GATE_API_BASE_PATH", exchangeSrv.URL)
	require.NoError(t, st.GormDB().Create(&store.AIModel{
		ID: "model-a1", UserID: "user-a", Name: "M", Provider: "deepseek", Enabled: true, APIKey: "sk-test",
	}).Error)
	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-a1", UserID: "user-a", Name: "Gate", Type: "cex", ExchangeType: "gate", Enabled: true,
		APIKey: "k-tools", SecretKey: "s-tools", AccountKey: "acct-tools-a1",
	}).Error)
	require.NoError(t, st.Trader().MarkStopped("user-a", "trader-a1", store.TraderStopReasonManual))
	nowMs := time.Now().UTC().UnixMilli()
	require.NoError(t, st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "trader-a1", ExchangeID: "ex-a1", ExchangeType: "gate",
		Symbol: "ETHUSDT", Side: "SHORT", Quantity: 1.285, EntryPrice: 3000, Leverage: 5,
		Status: store.PositionStatusOpen, EntryTime: nowMs, CreatedAt: nowMs,
	}))
	require.NoError(t, st.GormDB().Create(&store.ExecutionIntent{
		ID: "ei-tool-unknown", AccountKey: "acct-tools-a1", ActionID: "ei-tool-unknown", RequestDigest: "dg",
		UserID: "user-a", TraderID: "trader-a1", Stage: store.IntentStageUnknown,
	}).Error)
	tm := manager.NewTraderManager()
	t.Cleanup(tm.StopAll)
	tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) {
		return nil, errors.New("probe startup failed")
	})
	require.NoError(t, tm.LoadUserTradersFromStore(st, "user-a"))
	at, err := tm.GetTrader("trader-a1")
	require.NoError(t, err)
	tm.StartStopKeeperFor(at, st, "user-a", "trader-a1")

	partialSnap := types.EffectiveProtectionSnapshot{
		Symbol: "ETHUSDT", Side: "short",
		StopLoss: 51000, TakeProfit: 0,
		PositionQuantity:           1.285,
		StopLossCoveredQuantity:    1.285,
		TakeProfitCoveredQuantity:  0.64,
		ObservedStopLossPrice:      51000,
		ObservedTakeProfitPrice:    49000,
		ObservedStopLossQuantity:   1.285,
		ObservedTakeProfitQuantity: 0.64,
		Status:                     types.ProtectionStatusSLOnly,
		CoverageValid:              false,
		Reason:                     "take-profit quantity coverage 0.64 is below position 1.285",
		CapturedAtMs:               time.Now().UTC().UnixMilli(),
		StaleAfterMs:               90_000,
		Issues: []types.ProtectionIssue{
			{Code: "coverage_short", Params: map[string]string{"kind": "take_profit"}},
		},
	}
	lookupNowMs := time.Now().UTC().UnixMilli()
	tm.SetWorkspaceRuntimeLookup(func(traderID string) (manager.WorkspaceTraderRuntime, bool) {
		if traderID == "trader-a1" {
			return &stubAgentWorkspaceRuntime{
				isRunning: false,
				health: types.ProtectionMonitorHealth{
					State: "running", WSState: "connected", ReconcileIntervalMs: 20_000,
					LastReconcileAtMs: lookupNowMs, PositionSnapshotAtMs: lookupNowMs,
				},
				snapshots: map[string]types.EffectiveProtectionSnapshot{"ETHUSDT_short": partialSnap},
			}, true
		}
		return nil, false
	})
	a := New(tm, st, DefaultConfig(), slog.Default())
	restBeforeTools := restHits

	rawProt := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("c-p", "get_trader_protection_status", `{"trader_id":"trader-a1"}`))
	var prot map[string]any
	require.NoError(t, json.Unmarshal([]byte(rawProt), &prot), "raw=%s", rawProt)
	assert.Equal(t, "interrupted", prot["keeper_state"], "protection tool gets keeper_state from shared projection: %s", rawProt)
	assert.Positive(t, prot["instance_generation"])
	assert.Equal(t, float64(trader.StopKeeperSyncInterval/time.Millisecond), prot["check_interval"])
	assert.Equal(t, false, prot["quiet_stopped"])
	assert.Equal(t, true, prot["position_snapshot_known"])
	assert.Equal(t, float64(1), prot["pending_intents"])
	assert.Equal(t, "degraded", prot["protection_monitor_state"])
	assert.NotEmpty(t, prot["protection_alert_level"])
	assert.Contains(t, prot["alert_reasons"], map[string]any{"code": "pending_intents", "params": map[string]any{"count": "1"}})

	positions := prot["positions"].([]any)
	require.Len(t, positions, 1)
	pv := positions[0].(map[string]any)
	assert.InDelta(t, 0.64, pv["take_profit_covered_quantity"], 1e-9, "tool position TP covered qty")
	assert.InDelta(t, 1.285, pv["position_quantity"], 1e-9, "tool position_quantity")
	assert.InDelta(t, 49000.0, pv["observed_take_profit_price"], 1e-9, "tool observed partial TP price")
	pIssues := pv["issues"].([]any)
	require.Len(t, pIssues, 1)
	assert.Equal(t, "coverage_short", pIssues[0].(map[string]any)["code"])

	rawSum := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("c-s", "get_workspace_summary", `{}`))
	var sum manager.WorkspaceSummary
	require.NoError(t, json.Unmarshal([]byte(rawSum), &sum), "raw=%s", rawSum)
	require.NotEmpty(t, sum.Traders)
	assert.Equal(t, sum.Traders[0].KeeperState, prot["keeper_state"])
	assert.Equal(t, sum.Traders[0].PendingIntents, int64(prot["pending_intents"].(float64)))
	require.NotEmpty(t, sum.Positions)
	assert.InDelta(t, 0.64, sum.Positions[0].TakeProfitCoveredQuantity, 1e-9)
	assert.InDelta(t, 49000.0, sum.Positions[0].ObservedTakeProfitPrice, 1e-9)
	assert.Equal(t, restBeforeTools, restHits, "read-only summary/protection tools must make zero exchange REST calls")

	rawPos := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("c-pos", "get_positions", `{}`))
	var posPayload map[string]any
	require.NoError(t, json.Unmarshal([]byte(rawPos), &posPayload), "raw=%s", rawPos)
	posArr, ok := posPayload["positions"].([]any)
	require.True(t, ok, "get_positions payload: %s", rawPos)
	require.NotEmpty(t, posArr)
	gp := posArr[0].(map[string]any)
	assert.Contains(t, gp, "position_quantity")
	assert.Contains(t, gp, "stop_loss_covered_quantity")
	assert.Contains(t, gp, "take_profit_covered_quantity")
	assert.Contains(t, gp, "observed_take_profit_price")
	assert.Contains(t, gp, "issues")
}
