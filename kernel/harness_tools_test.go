package kernel

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/market"
	"nofx/mcp"
)

func TestReadOnlyToolRegistryGuardsAndQueries(t *testing.T) {
	funding := 0.0002
	ctx := &Context{
		MarketDataMap: map[string]*market.Data{
			"BTCUSDT": {
				Symbol:        "BTCUSDT",
				CurrentPrice:  45000,
				FundingRate:   &funding,
				OpenInterest:  &market.OIData{Latest: 2_000_000},
				TimeframeData: map[string]*market.TimeframeSeriesData{"15m": syntheticSeries("15m", 15*time.Minute, 40, 45000)},
			},
		},
		Positions: []PositionInfo{
			{Symbol: "BTCUSDT", Side: "long", StopLoss: 44000, TakeProfit: 47000, ProtectionStatus: ProtectionStatusBothActive, ProtectionCoverageValid: true},
		},
		RecentOrders: []RecentOrder{
			{Symbol: "BTCUSDT", Side: "LONG", EntryPrice: 44000, ExitPrice: 45250, NetPnL: 12.5, ExitTime: "12-22 10:00 UTC"},
		},
	}

	reg := NewReadOnlyToolRegistry(ReadOnlyToolDeps{
		Context:         ctx,
		Memories:        []CompactMemory{{Symbol: "BTCUSDT", Thesis: "Breakout watch", ExpiresAt: "2026-12-23T12:00:00Z"}},
		RecentDecisions: []RecentDecisionSummary{{CycleNumber: 12, Timestamp: "2026-12-22T12:00:00Z", Success: true, Summary: "wait"}},
		MaxResultBytes:  4096,
	})
	truncReg := NewReadOnlyToolRegistry(ReadOnlyToolDeps{
		Context:        ctx,
		MaxResultBytes: 400,
	})

	// 1. Valid closed klines slice (small limit -> untruncated).
	raw, trace := reg.Execute(context.Background(), 1, mcp.ToolCall{
		ID:       "tc1",
		Type:     "function",
		Function: mcp.ToolCallFunction{Name: ToolGetClosedKlinesSlice, Arguments: `{"symbol":"BTCUSDT","timeframe":"15m","offset":0,"limit":3}`},
	})
	assert.Empty(t, trace.Error)
	assert.Contains(t, raw, `"returned_count":3`)
	assert.Contains(t, raw, `"total_closed":40`)

	// 2. Out-of-bounds limit rejected.
	raw, trace = reg.Execute(context.Background(), 1, mcp.ToolCall{
		ID:       "tc2",
		Type:     "function",
		Function: mcp.ToolCallFunction{Name: ToolGetClosedKlinesSlice, Arguments: `{"symbol":"BTCUSDT","timeframe":"15m","limit":200}`},
	})
	require.NotEmpty(t, trace.Error)
	assert.Contains(t, raw, "invalid_args")

	// 3. Large slice triggers byte truncation cap.
	raw, trace = truncReg.Execute(context.Background(), 1, mcp.ToolCall{
		ID:       "tc3",
		Type:     "function",
		Function: mcp.ToolCallFunction{Name: ToolGetClosedKlinesSlice, Arguments: `{"symbol":"BTCUSDT","timeframe":"15m","limit":40}`},
	})
	assert.True(t, trace.Truncated)
	assert.Contains(t, raw, `"truncated":true`)

	// 4. Write-intent and unregistered tools are hard-blocked.
	for _, forbidden := range []string{"open_long", "open_short", "close_long", "place_order", "cancel_order", "update_stop_loss", "execute_trade"} {
		raw, trace = reg.Execute(context.Background(), 1, mcp.ToolCall{
			ID:       "bad-" + forbidden,
			Type:     "function",
			Function: mcp.ToolCallFunction{Name: forbidden, Arguments: `{}`},
		})
		require.NotEmpty(t, trace.Error)
		assert.Contains(t, raw, "tool_not_allowed")
	}

	// 5. Remaining read-only tools work cleanly.
	raw, trace = reg.Execute(context.Background(), 1, mcp.ToolCall{ID: "tc4", Function: mcp.ToolCallFunction{Name: ToolGetContractMetrics, Arguments: `{"symbol":"BTCUSDT"}`}})
	assert.Empty(t, trace.Error)
	assert.Contains(t, raw, `"funding_rate":0.0002`)

	raw, trace = reg.Execute(context.Background(), 1, mcp.ToolCall{ID: "tc5", Function: mcp.ToolCallFunction{Name: ToolGetPositionsAndProtection, Arguments: `{}`}})
	assert.Empty(t, trace.Error)
	assert.Contains(t, raw, `"protection_status":"both_active"`)

	raw, trace = reg.Execute(context.Background(), 1, mcp.ToolCall{ID: "tc6", Function: mcp.ToolCallFunction{Name: ToolGetRecentTradesAndDecision, Arguments: `{"limit":5}`}})
	assert.Empty(t, trace.Error)
	assert.Contains(t, raw, `"cycle_number":12`)

	raw, trace = reg.Execute(context.Background(), 1, mcp.ToolCall{ID: "tc7", Function: mcp.ToolCallFunction{Name: ToolGetTraderMemory, Arguments: `{"symbol":"BTCUSDT"}`}})
	assert.Empty(t, trace.Error)
	assert.Contains(t, raw, "Breakout watch")

	// 6. Expired context enforces timeout.
	expiredCtx, cancel := context.WithCancel(context.Background())
	cancel()
	raw, trace = reg.Execute(expiredCtx, 1, mcp.ToolCall{ID: "tc8", Function: mcp.ToolCallFunction{Name: ToolGetTraderMemory, Arguments: `{}`}})
	require.NotEmpty(t, trace.Error)
	assert.Contains(t, raw, "tool_timeout")
}
