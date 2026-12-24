package kernel

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"nofx/store"
)

func testLiveContext(t *testing.T, symbols []string, orders int) *PromptLiveContext {
	t.Helper()
	now := time.Now().UTC().UnixMilli()
	live := &PromptLiveContext{}
	for i, symbol := range symbols {
		live.Positions = append(live.Positions, PositionInfo{
			Symbol:                      symbol,
			Side:                        "LONG",
			EntryPrice:                  65000 + float64(i)*10,
			MarkPrice:                   65000 + float64(i)*10,
			Quantity:                    0.05,
			Leverage:                    5,
			MarginUsed:                  650,
			EntryTimeMs:                 now - 3_600_000,
			EntryTimeSource:             "db_position",
			SnapshotTimeMs:              now,
			HoldingSeconds:              3600,
			PositionValue:               3250,
			FeesKnown:                   true,
			CanPartialClose:             false,
			ProtectionUnavailableReason: "test: live protection not queried",
			OriginalReason:              "breakout continuation",
		})
	}
	for i := 0; i < orders; i++ {
		live.RecentOrders = append(live.RecentOrders, RecentOrder{
			Symbol:       "BTCUSDT",
			Side:         "long",
			EntryPrice:   64000,
			ExitPrice:    64500,
			RealizedPnL:  12.5,
			GrossPnL:     13.1,
			NetPnL:       12.5,
			EntryFee:     0.3,
			ExitFee:      0.3,
			PnLPct:       1.25,
			PnLPctBasis:  "margin",
			EntryTime:    "12-01 10:00 UTC",
			ExitTime:     "12-01 12:00 UTC",
			HoldDuration: "2h0m0s (7200s)",
			HoldSeconds:  7200,
			ExitSource:   "model",
			BasisRef:     "decision #1",
		})
	}
	return live
}

func testGateForPrompt(t *testing.T, cfg store.StrategyConfig, window int, live *PromptLiveContext) StrategyTokenGateResult {
	t.Helper()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return CheckStrategyTokenGateWithContext(&store.TraderFullConfig{
		Strategy: &store.Strategy{Config: string(raw)},
		AIModel: &store.AIModel{
			Name: fmt.Sprintf("Window %d", window), Provider: "deepseek", Enabled: true,
			ContextWindow: window, MaxOutputTokens: 65_536, ReasoningEffort: "low",
		},
	}, live, 0, "")
}

// A4-03: the gate must include live position summaries and any extra position
// symbol's compact market block, matching the runtime compact renderer.
func TestPositionBlocksCloseThreePositionGateGap(t *testing.T) {
	cfg := buildCalibrationConfig("zh", 2, 3, 1457, false)
	noPos := EstimateStrategyPromptTokens(&cfg)
	three := testLiveContext(t, []string{"COIN00USDT", "COIN01USDT", "COIN00USDT"}, 0)
	withThree := EstimateStrategyPromptTokensWithContext(&cfg, three)
	if !withThree.Rendered {
		t.Fatal("rendered estimate missing")
	}
	t.Logf("no positions=%d, 3 positions=%d (delta=%d)", noPos.InputTokens, withThree.InputTokens, withThree.InputTokens-noPos.InputTokens)
	if withThree.InputTokens <= noPos.InputTokens {
		t.Fatalf("3 positions must increase compact prompt tokens: noPos=%d withThree=%d", noPos.InputTokens, withThree.InputTokens)
	}
	tightWindow := withThree.InputTokens + 10_000 - 1
	if gate := testGateForPrompt(t, cfg, tightWindow, three); !gate.Blocked || gate.PositionCount != 3 {
		t.Fatalf("tight window %d with 3 positions must be blocked with position_count=3: %+v", tightWindow, gate)
	}
	if gate := testGateForPrompt(t, cfg, tightWindow+1, three); gate.Blocked {
		t.Fatalf("window %d equal to required must pass: %+v", tightWindow+1, gate)
	}
	if gate := testGateForPrompt(t, cfg, noPos.InputTokens+10_000, nil); gate.Blocked {
		t.Fatalf("no-position exact required window must pass: %+v", gate)
	}
}

// A4-03: one extra position symbol adds its own compact market summary block.
func TestExtraPositionSymbolBlocks400K(t *testing.T) {
	cfg := buildCalibrationConfig("zh", 2, 3, 1457, false)
	noPos := EstimateStrategyPromptTokens(&cfg)
	oneExtra := testLiveContext(t, []string{"COIN02USDT"}, 0)
	estimate := EstimateStrategyPromptTokensWithContext(&cfg, oneExtra)
	t.Logf("noPos=%d 1 extra position symbol=%d", noPos.InputTokens, estimate.InputTokens)
	if estimate.InputTokens <= noPos.InputTokens {
		t.Fatalf("extra position symbol must increase compact prompt tokens: noPos=%d extra=%d", noPos.InputTokens, estimate.InputTokens)
	}
	tightWindow := noPos.InputTokens + 10_000
	if gate := testGateForPrompt(t, cfg, tightWindow, oneExtra); !gate.Blocked {
		t.Fatalf("no-position window %d must block extra position symbol: %+v", tightWindow, gate)
	}
	if gate := testGateForPrompt(t, cfg, estimate.InputTokens+10_000, oneExtra); gate.Blocked {
		t.Fatalf("exact window for extra position symbol must pass: %+v", gate)
	}
}

// A4-03: 10 positions + 50 orders add compact summary rows and block tight windows while fitting 128K.
func TestTenPositionsAndFiftyOrdersBlockOneMillion(t *testing.T) {
	cfg := buildCalibrationConfig("zh", 2, 3, 1457, false)
	symbols := make([]string, 0, 10)
	for i := 0; i < 10; i++ {
		if i%2 == 0 {
			symbols = append(symbols, "COIN00USDT")
		} else {
			symbols = append(symbols, "COIN01USDT")
		}
	}
	live := testLiveContext(t, symbols, 50)
	estimate := EstimateStrategyPromptTokensWithContext(&cfg, live)
	t.Logf("10 positions + 50 orders=%d", estimate.InputTokens)
	if estimate.InputTokens+10_000 >= 128_000 {
		t.Fatalf("compact projection with 10 positions + 50 orders must fit 128K: %d", estimate.InputTokens)
	}
	tightWindow := estimate.InputTokens + 10_000 - 1
	if gate := testGateForPrompt(t, cfg, tightWindow, live); !gate.Blocked || gate.PositionCount != 10 || gate.RecentOrderCount != 50 {
		t.Fatalf("tight window must block 10 positions + 50 orders: %+v", gate)
	}
	if gate := testGateForPrompt(t, cfg, 128_000, live); gate.Blocked {
		t.Fatalf("128K must allow compact 10 positions + 50 orders: %+v", gate)
	}
}

// A4-03: no positions fits 128K/400K/420K/1M under compact Harness projection,
// and blocks one token below rendered + output_budget.
func TestNoPositionsKeepsA303Windows(t *testing.T) {
	cfg := buildCalibrationConfig("zh", 2, 3, 1457, false)
	noPos := EstimateStrategyPromptTokens(&cfg)
	for _, window := range []int{128_000, 400_000, 420_000, 1_000_000} {
		if gate := testGateForPrompt(t, cfg, window, nil); gate.Blocked {
			t.Fatalf("no-position compact gate must allow %d: %+v", window, gate)
		}
	}
	if gate := testGateForPrompt(t, cfg, noPos.InputTokens+10_000-1, nil); !gate.Blocked {
		t.Fatalf("window one token below rendered+output must be blocked")
	}
}
