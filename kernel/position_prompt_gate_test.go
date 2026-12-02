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

// A4-03: the gate must include one full market block per position, matching the
// runtime prompt builder. 352K + 3 positions (BTC/ETH/BTC) renders ~551K:
// 1M fits, 400K/420K must be blocked.
func TestPositionBlocksCloseThreePositionGateGap(t *testing.T) {
	cfg := buildCalibrationConfig("zh", 2, 3, 1457, false)
	noPos := EstimateStrategyPromptTokens(&cfg)
	three := testLiveContext(t, []string{"COIN00USDT", "COIN01USDT", "COIN00USDT"}, 0)
	withThree := EstimateStrategyPromptTokensWithContext(&cfg, three)
	if !withThree.Rendered {
		t.Fatal("rendered estimate missing")
	}
	t.Logf("no positions=%d, 3 positions=%d (delta=%d)", noPos.InputTokens, withThree.InputTokens, withThree.InputTokens-noPos.InputTokens)
	if withThree.InputTokens <= noPos.InputTokens+150_000 {
		t.Fatalf("3 positions must add at least one full market block: noPos=%d withThree=%d", noPos.InputTokens, withThree.InputTokens)
	}
	if withThree.InputTokens+10_000 <= 420_000 || withThree.InputTokens+10_000 > 1_000_000 {
		t.Fatalf("3-position rendered estimate %d must fit 1M but not 420K", withThree.InputTokens)
	}
	if gate := testGateForPrompt(t, cfg, 400_000, three); !gate.Blocked || gate.PositionCount != 3 {
		t.Fatalf("400K/3 positions must be blocked with position_count=3: %+v", gate)
	}
	if gate := testGateForPrompt(t, cfg, 420_000, three); !gate.Blocked {
		t.Fatalf("420K/3 positions must be blocked")
	}
	if gate := testGateForPrompt(t, cfg, 1_000_000, three); gate.Blocked {
		t.Fatalf("1M/3 positions must be allowed: %+v", gate)
	}
	if gate := testGateForPrompt(t, cfg, 400_000, nil); gate.Blocked {
		t.Fatalf("400K/no positions must be allowed: %+v", gate)
	}
}

// A4-03: one extra position symbol adds its own market block: ~550K blocks
// 400K/420K while 1M still fits.
func TestExtraPositionSymbolBlocks400K(t *testing.T) {
	cfg := buildCalibrationConfig("zh", 2, 3, 1457, false)
	oneExtra := testLiveContext(t, []string{"COIN02USDT"}, 0)
	estimate := EstimateStrategyPromptTokensWithContext(&cfg, oneExtra)
	t.Logf("1 extra position symbol=%d", estimate.InputTokens)
	if estimate.InputTokens+10_000 <= 420_000 {
		t.Fatalf("extra position block must exceed 420K: %d", estimate.InputTokens)
	}
	if gate := testGateForPrompt(t, cfg, 400_000, oneExtra); !gate.Blocked {
		t.Fatalf("400K/extra position must be blocked: %+v", gate)
	}
	if gate := testGateForPrompt(t, cfg, 1_000_000, oneExtra); gate.Blocked {
		t.Fatalf("1M/extra position must be allowed: %+v", gate)
	}
}

// A4-03: 10 positions on the two candidate symbols + 50 orders exceed 1M.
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
	if estimate.InputTokens+10_000 <= 1_000_000 {
		t.Fatalf("10 positions + 50 orders must exceed 1M: %d", estimate.InputTokens)
	}
	if gate := testGateForPrompt(t, cfg, 1_000_000, live); !gate.Blocked || gate.PositionCount != 10 || gate.RecentOrderCount != 50 {
		t.Fatalf("1M/10 positions must be blocked: %+v", gate)
	}
}

// A4-03: no positions must keep the documented 400K/420K/1M behavior.
func TestNoPositionsKeepsA303Windows(t *testing.T) {
	cfg := buildCalibrationConfig("zh", 2, 3, 1457, false)
	for _, window := range []int{400_000, 420_000, 1_000_000} {
		if gate := testGateForPrompt(t, cfg, window, nil); gate.Blocked {
			t.Fatalf("no-position gate must allow %d: %+v", window, gate)
		}
	}
	if gate := testGateForPrompt(t, cfg, 370_000, nil); !gate.Blocked {
		t.Fatalf("no-position 370K must still be blocked")
	}
}
