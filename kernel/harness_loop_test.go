package kernel

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/market"
	"nofx/mcp"
	"nofx/store"
)

type harnessFakeClient struct {
	steps    []func(req *mcp.Request) (*mcp.LLMResponse, error)
	idx      int
	requests []*mcp.Request
}

type staleUsageClient struct {
	*harnessFakeClient
	last     *mcp.LLMResponse
	attempts int
}

func (c *staleUsageClient) LastResponse() *mcp.LLMResponse { return c.last }
func (c *staleUsageClient) LastCallAttempts() int          { return c.attempts }
func (c *staleUsageClient) LastCallError() string          { return "" }

func (c *harnessFakeClient) SetAPIKey(string, string, string) {}
func (c *harnessFakeClient) SetTimeout(time.Duration)         {}
func (c *harnessFakeClient) CallWithMessages(string, string) (string, error) {
	return "", fmt.Errorf("unexpected CallWithMessages")
}
func (c *harnessFakeClient) CallWithRequest(*mcp.Request) (string, error) {
	return "", fmt.Errorf("unexpected CallWithRequest")
}
func (c *harnessFakeClient) CallWithRequestStream(*mcp.Request, func(string)) (string, error) {
	return "", fmt.Errorf("unexpected CallWithRequestStream")
}
func (c *harnessFakeClient) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	c.requests = append(c.requests, req)
	if c.idx >= len(c.steps) {
		return &mcp.LLMResponse{Content: "<decision>[]</decision>", FinishReason: "stop"}, nil
	}
	fn := c.steps[c.idx]
	c.idx++
	return fn(req)
}

func harnessTestFixture() (*Context, *StrategyEngine, string) {
	cfg := store.GetDefaultStrategyConfig("en")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"15m"}
	cfg.Indicators.Klines.PrimaryTimeframe = "15m"
	engine := NewStrategyEngine(&cfg)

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
	closedAtISO := time.UnixMilli(closedOpen + 15*60*1000).UTC().Format(time.RFC3339)
	fr := 0.0001
	ctx := &Context{
		CurrentTime:    time.UnixMilli(closedOpen + 15*60*1000 + 5000).UTC().Format("2006-01-02 15:04:05 UTC"),
		CallCount:      10,
		RuntimeMinutes: 120,
		Account:        AccountInfo{Principal: 1000, TotalEquity: 1000, AvailableBalance: 1000},
		CandidateCoins: []CandidateCoin{{Symbol: "BTCUSDT", Sources: []string{"static"}}},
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
	return ctx, engine, closedAtISO
}

func TestRunDecisionHarnessOneRoundWait(t *testing.T) {
	ctx, engine, _ := harnessTestFixture()
	client := &harnessFakeClient{
		steps: []func(*mcp.Request) (*mcp.LLMResponse, error){
			func(req *mcp.Request) (*mcp.LLMResponse, error) {
				// S2b: get_market_reference joins the closed read-only set.
				require.Len(t, req.Tools, 9, "closed read-only tool registry must expose 9 tools")
				return &mcp.LLMResponse{
					Content:      "<reasoning>Choppy range, no edge.</reasoning><decision>[]</decision>",
					FinishReason: "stop",
					Usage:        &mcp.UsageDetail{Present: true, PromptTokens: 1200, CompletionTokens: 80, TotalTokens: 1280},
				}, nil
			},
		},
	}

	got, err := RunDecisionHarness(ctx, client, engine, "balanced", DefaultHarnessBudget())
	require.NoError(t, err)
	require.NotNil(t, got)
	require.NotNil(t, got.HarnessSummary)
	assert.Equal(t, 1, got.HarnessSummary.Rounds)
	assert.Equal(t, 0, got.HarnessSummary.ToolCalls)
	assert.Equal(t, "wait", got.HarnessSummary.DecisionKind)
	assert.Equal(t, 1200, got.HarnessSummary.PromptTokens)
	assert.Equal(t, 80, got.HarnessSummary.CompletionTokens)
	assert.Equal(t, 1280, got.HarnessSummary.TotalTokens)
	assert.Empty(t, got.HarnessSummary.BudgetStopReason)
	assert.Empty(t, got.ToolTrace)
	assert.Empty(t, got.Decisions)
	assert.Equal(t, len(got.UserPrompt), got.HarnessSummary.CompactInputChars)
}

// AC-07: the loop deadline includes preparation time. A cycle that spent 150
// seconds collecting data has only the remaining 30 seconds, not a fresh 180.
func TestRunDecisionHarnessDeadlineIsAnchoredAtPreparation(t *testing.T) {
	ctx, engine, _ := harnessTestFixture()
	started := time.Now().Add(-150 * time.Second)
	ctx.DecisionStartedAt = started
	var got harness.LoopConfig
	loop := DecisionLoop{
		Remote: true,
		Run: func(ctx context.Context, cfg harness.LoopConfig) (harness.LoopResult, error) {
			got = cfg
			return harness.LoopResult{FinalContent: "<decision>[]</decision>"}, nil
		},
	}
	gotDecision, err := RunDecisionHarnessWithLoop(ctx, &harnessFakeClient{}, engine, "balanced",
		DefaultHarnessBudget(), loop)
	require.NoError(t, err)
	require.NotNil(t, gotDecision)
	require.False(t, got.Deadline.IsZero(), "the loop must receive the absolute cycle deadline")
	assert.WithinDuration(t, started.Add(DefaultHarnessWallTimeout), got.Deadline, 2*time.Second)
	assert.Less(t, time.Until(got.Deadline), 35*time.Second,
		"preparation time must reduce the remaining model budget")
}

// AC-12: a remote Harness round reports its own durable usage. The local
// backend client is not the model caller and must not supply stale usage.
func TestRunDecisionHarnessUsesRemoteRoundUsage(t *testing.T) {
	ctx, engine, _ := harnessTestFixture()
	loop := DecisionLoop{
		Remote: true,
		Run: func(_ context.Context, cfg harness.LoopConfig) (harness.LoopResult, error) {
			require.NotNil(t, cfg.OnRound)
			cfg.OnRound(harness.RoundRecord{
				Round: 1, StartedAt: time.Now(),
				Resp: &mcp.LLMResponse{
					RequestID: "remote-1", FinishReason: "tool_calls",
					Usage: &mcp.UsageDetail{Present: true, PromptTokens: 100, CompletionTokens: 10, TotalTokens: 110},
				},
			})
			cfg.OnRound(harness.RoundRecord{
				Round: 2, StartedAt: time.Now(),
				Resp: &mcp.LLMResponse{
					RequestID: "remote-2", FinishReason: "stop",
					Usage: &mcp.UsageDetail{Present: true, PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120},
				},
			})
			return harness.LoopResult{
				FinalContent: "<decision>[]</decision>", LastRawContent: "<decision>[]</decision>",
				Tokens: 230, TaskID: "task-remote", ConnectionID: "conn-remote",
				CycleKey: "cycle-remote", UpstreamAccepts: 2, OfflineSeq: 9,
			}, nil
		},
	}
	local := &staleUsageClient{
		harnessFakeClient: &harnessFakeClient{},
		last: &mcp.LLMResponse{
			RequestID: "stale-local", Usage: &mcp.UsageDetail{Present: true, TotalTokens: 999},
		},
		attempts: 9,
	}
	got, err := RunDecisionHarnessWithLoop(ctx, local, engine, "balanced",
		DefaultHarnessBudget(), loop)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, 2, got.HarnessSummary.Rounds)
	assert.Equal(t, 200, got.HarnessSummary.PromptTokens)
	assert.Equal(t, 30, got.HarnessSummary.CompletionTokens)
	assert.Equal(t, 230, got.HarnessSummary.TotalTokens)
	assert.Equal(t, 2, got.ModelUsage.Attempts)
	assert.Equal(t, 230, got.ModelUsage.TotalTokens)
	assert.Equal(t, "remote-2", got.ModelUsage.RequestID)
	assert.Equal(t, 2, got.HarnessSummary.UpstreamAccepts)
	assert.Equal(t, int64(9), got.HarnessSummary.OfflineSeq)
}

// AC-07: a malformed remote result gets one repair continuation through the
// same Harness boundary, using the remaining cycle token and wall budget.
func TestRunDecisionHarnessRemoteRepairCountsAgainstCycleBudget(t *testing.T) {
	ctx, engine, _ := harnessTestFixture()
	var repairConfig harness.LoopConfig
	malformed := "<decision>[{\"symbol\":\"BTCUSDT\"</decision>"
	loop := DecisionLoop{
		Remote: true,
		Run: func(_ context.Context, cfg harness.LoopConfig) (harness.LoopResult, error) {
			cfg.OnRound(harness.RoundRecord{
				Round: 1,
				Resp: &mcp.LLMResponse{
					RequestID: "main", FinishReason: "stop",
					Usage: &mcp.UsageDetail{Present: true, PromptTokens: 15000, CompletionTokens: 5000, TotalTokens: 20000},
				},
			})
			return harness.LoopResult{
				FinalContent: malformed, LastRawContent: malformed,
				Tokens: 20000, TaskID: "main-task", ConnectionID: "main-conn", CycleKey: "main-task",
				UpstreamAccepts: 1, OfflineSeq: 5, TaskDeadline: cfg.Deadline,
			}, nil
		},
		Repair: func(_ context.Context, cfg harness.LoopConfig) (harness.LoopResult, error) {
			repairConfig = cfg
			cfg.OnRound(harness.RoundRecord{
				Round: 1,
				Resp: &mcp.LLMResponse{
					Content: "<decision>[]</decision>", RequestID: "repair", FinishReason: "stop",
					Usage: &mcp.UsageDetail{Present: true, PromptTokens: 4000, CompletionTokens: 1000, TotalTokens: 5000},
				},
			})
			return harness.LoopResult{
				FinalContent: "<decision>[]</decision>", LastRawContent: "<decision>[]</decision>",
				Tokens: 5000, TaskID: "main-task:repair:1", ConnectionID: "repair-conn",
				CycleKey: "main-task", UpstreamAccepts: 1, OfflineSeq: 4, TaskDeadline: cfg.Deadline,
			}, nil
		},
	}
	got, err := RunDecisionHarnessWithLoop(ctx, &harnessFakeClient{}, engine, "balanced",
		DefaultHarnessBudget(), loop)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, 1, repairConfig.Budget.MaxRounds)
	assert.Equal(t, DefaultHarnessMaxTotalTokens-20000, repairConfig.Budget.MaxTotalTokens)
	assert.False(t, repairConfig.Deadline.IsZero())
	assert.Equal(t, 2, got.HarnessSummary.Rounds)
	assert.Equal(t, 25000, got.HarnessSummary.TotalTokens)
	assert.Equal(t, 2, got.HarnessSummary.UpstreamAccepts)
	assert.Equal(t, int64(5), got.HarnessSummary.OfflineSeq)
	assert.Equal(t, "main-task:repair:1", got.HarnessSummary.RepairTaskID)
	assert.Equal(t, "repair-conn", got.HarnessSummary.RepairConnectionID)
	assert.Equal(t, int64(4), got.HarnessSummary.RepairOfflineSeq)
	assert.Equal(t, "wait", got.HarnessSummary.DecisionKind)
}

func TestRunDecisionHarnessMultiStepReadOnlyToolLoopAndMemory(t *testing.T) {
	ctx, engine, closedAtISO := harnessTestFixture()
	client := &harnessFakeClient{
		steps: []func(*mcp.Request) (*mcp.LLMResponse, error){
			func(_ *mcp.Request) (*mcp.LLMResponse, error) {
				return &mcp.LLMResponse{
					ReasoningContent: "Need deeper closed bars and funding.",
					ToolCalls: []mcp.ToolCall{
						{
							ID:   "tc-1",
							Type: "function",
							Function: mcp.ToolCallFunction{
								Name:      ToolGetClosedKlinesSlice,
								Arguments: `{"symbol":"BTCUSDT","timeframe":"15m","offset":0,"limit":15}`,
							},
						},
						{
							ID:   "tc-2",
							Type: "function",
							Function: mcp.ToolCallFunction{
								Name:      ToolGetContractMetrics,
								Arguments: `{"symbol":"BTCUSDT"}`,
							},
						},
					},
					FinishReason: "tool_calls",
					Usage:        &mcp.UsageDetail{Present: true, PromptTokens: 1500, CompletionTokens: 100, TotalTokens: 1600},
				}, nil
			},
			func(req *mcp.Request) (*mcp.LLMResponse, error) {
				require.GreaterOrEqual(t, len(req.Messages), 5, "assistant tool_calls + two tool results must be appended")
				assert.Equal(t, "Need deeper closed bars and funding.", req.Messages[2].ReasoningContent)
				assert.Equal(t, "tool", req.Messages[3].Role)
				assert.Equal(t, "tc-1", req.Messages[3].ToolCallID)
				assert.Equal(t, "tool", req.Messages[4].Role)
				assert.Equal(t, "tc-2", req.Messages[4].ToolCallID)
				reply := fmt.Sprintf(`<reasoning>15 closed bars confirm trend continuation.</reasoning>
<decision>[{"symbol":"BTCUSDT","action":"open_long","leverage":5,"stop_loss":90000,"take_profit":95000,"confidence":82,"structure_timeframe":"15m","structure_closed_at":"%s"}]</decision>
<memory>[{"symbol":"BTCUSDT","thesis":"15m breakout above 91k","key_levels":"90000-95000","trigger_cond":"hold 91200","invalidation_cond":"close below 90000","ttl_minutes":180}]</memory>`, closedAtISO)
				return &mcp.LLMResponse{
					Content:      reply,
					FinishReason: "stop",
					Usage:        &mcp.UsageDetail{Present: true, PromptTokens: 2100, CompletionTokens: 220, TotalTokens: 2320},
				}, nil
			},
		},
	}

	got, err := RunDecisionHarness(ctx, client, engine, "balanced", DefaultHarnessBudget())
	require.NoError(t, err)
	require.Len(t, got.ToolTrace, 2)
	assert.Equal(t, ToolGetClosedKlinesSlice, got.ToolTrace[0].ToolName)
	assert.Equal(t, ToolGetContractMetrics, got.ToolTrace[1].ToolName)
	assert.Empty(t, got.ToolTrace[0].Error)
	assert.Empty(t, got.ToolTrace[1].Error)
	require.Len(t, got.Decisions, 1)
	assert.Equal(t, "open_long", got.Decisions[0].Action)
	assert.Equal(t, "acted", got.HarnessSummary.DecisionKind)
	assert.Equal(t, 2, got.HarnessSummary.Rounds)
	assert.Equal(t, 2, got.HarnessSummary.ToolCalls)
	assert.Equal(t, 3600, got.HarnessSummary.PromptTokens)
	assert.Equal(t, 320, got.HarnessSummary.CompletionTokens)
	assert.Equal(t, 3920, got.HarnessSummary.TotalTokens)
	require.Len(t, got.MemoryUpdates, 1)
	assert.Equal(t, "BTCUSDT", got.MemoryUpdates[0].Symbol)
	assert.Equal(t, 180, got.MemoryUpdates[0].TTLMinutes)
}

func TestRunDecisionHarnessBlocksWriteAndUnregisteredTools(t *testing.T) {
	ctx, engine, _ := harnessTestFixture()
	client := &harnessFakeClient{
		steps: []func(*mcp.Request) (*mcp.LLMResponse, error){
			func(_ *mcp.Request) (*mcp.LLMResponse, error) {
				return &mcp.LLMResponse{
					ToolCalls: []mcp.ToolCall{{
						ID:   "bad-1",
						Type: "function",
						Function: mcp.ToolCallFunction{
							Name:      "execute_trade",
							Arguments: `{"symbol":"BTCUSDT","side":"buy"}`,
						},
					}},
					FinishReason: "tool_calls",
				}, nil
			},
			func(req *mcp.Request) (*mcp.LLMResponse, error) {
				assert.Contains(t, req.Messages[len(req.Messages)-1].Content, "tool_not_allowed")
				return &mcp.LLMResponse{Content: "<decision>[]</decision>", FinishReason: "stop"}, nil
			},
		},
	}

	got, err := RunDecisionHarness(ctx, client, engine, "balanced", DefaultHarnessBudget())
	require.NoError(t, err)
	require.Len(t, got.ToolTrace, 1)
	assert.Contains(t, got.ToolTrace[0].Error, "not in the closed read-only tool set")
	assert.Empty(t, got.Decisions)
}

func TestRunDecisionHarnessEnforcesAllFourHardBudgets(t *testing.T) {
	t.Run("max_rounds", func(t *testing.T) {
		ctx, engine, _ := harnessTestFixture()
		client := &harnessFakeClient{
			steps: []func(*mcp.Request) (*mcp.LLMResponse, error){
				func(_ *mcp.Request) (*mcp.LLMResponse, error) {
					return &mcp.LLMResponse{ToolCalls: []mcp.ToolCall{{ID: "r1", Type: "function", Function: mcp.ToolCallFunction{Name: ToolGetContractMetrics, Arguments: `{"symbol":"BTCUSDT"}`}}}}, nil
				},
				func(_ *mcp.Request) (*mcp.LLMResponse, error) {
					return &mcp.LLMResponse{ToolCalls: []mcp.ToolCall{{ID: "r2", Type: "function", Function: mcp.ToolCallFunction{Name: ToolGetContractMetrics, Arguments: `{"symbol":"BTCUSDT"}`}}}}, nil
				},
			},
		}
		got, err := RunDecisionHarness(ctx, client, engine, "balanced", HarnessBudget{MaxRounds: 2, MaxToolCalls: 6, MaxTotalTokens: 32000, WallTimeout: 5 * time.Second})
		require.NoError(t, err)
		assert.Equal(t, "max_rounds", got.HarnessSummary.BudgetStopReason)
		require.Len(t, got.Decisions, 1)
		assert.Equal(t, "wait", got.Decisions[0].Action)
		assert.Equal(t, 2, got.HarnessSummary.Rounds)
	})

	t.Run("max_tool_calls", func(t *testing.T) {
		ctx, engine, _ := harnessTestFixture()
		client := &harnessFakeClient{
			steps: []func(*mcp.Request) (*mcp.LLMResponse, error){
				func(_ *mcp.Request) (*mcp.LLMResponse, error) {
					return &mcp.LLMResponse{ToolCalls: []mcp.ToolCall{
						{ID: "t1", Type: "function", Function: mcp.ToolCallFunction{Name: ToolGetContractMetrics, Arguments: `{"symbol":"BTCUSDT"}`}},
						{ID: "t2", Type: "function", Function: mcp.ToolCallFunction{Name: ToolGetContractMetrics, Arguments: `{"symbol":"BTCUSDT"}`}},
					}}, nil
				},
			},
		}
		got, err := RunDecisionHarness(ctx, client, engine, "balanced", HarnessBudget{MaxRounds: 4, MaxToolCalls: 1, MaxTotalTokens: 32000, WallTimeout: 5 * time.Second})
		require.NoError(t, err)
		assert.Equal(t, "max_tool_calls", got.HarnessSummary.BudgetStopReason)
		assert.Equal(t, 1, got.HarnessSummary.ToolCalls)
		require.Len(t, got.ToolTrace, 2)
		assert.Equal(t, "budget_exceeded:max_tool_calls", got.ToolTrace[1].Error)
		assert.Equal(t, "wait", got.Decisions[0].Action)
	})

	t.Run("max_total_tokens", func(t *testing.T) {
		ctx, engine, _ := harnessTestFixture()
		client := &harnessFakeClient{
			steps: []func(*mcp.Request) (*mcp.LLMResponse, error){
				func(_ *mcp.Request) (*mcp.LLMResponse, error) {
					return &mcp.LLMResponse{
						ToolCalls: []mcp.ToolCall{{ID: "k1", Type: "function", Function: mcp.ToolCallFunction{Name: ToolGetContractMetrics, Arguments: `{"symbol":"BTCUSDT"}`}}},
						Usage:     &mcp.UsageDetail{Present: true, PromptTokens: 500, CompletionTokens: 100, TotalTokens: 600},
					}, nil
				},
				func(_ *mcp.Request) (*mcp.LLMResponse, error) {
					t.Fatal("second round must not run after max_total_tokens hit")
					return nil, nil
				},
			},
		}
		got, err := RunDecisionHarness(ctx, client, engine, "balanced", HarnessBudget{MaxRounds: 4, MaxToolCalls: 6, MaxTotalTokens: 500, WallTimeout: 5 * time.Second})
		require.NoError(t, err)
		assert.Equal(t, "max_total_tokens", got.HarnessSummary.BudgetStopReason)
		assert.Equal(t, 1, got.HarnessSummary.Rounds)
		assert.Equal(t, "wait", got.Decisions[0].Action)
	})

	t.Run("wall_timeout", func(t *testing.T) {
		ctx, engine, _ := harnessTestFixture()
		client := &harnessFakeClient{
			steps: []func(*mcp.Request) (*mcp.LLMResponse, error){
				func(req *mcp.Request) (*mcp.LLMResponse, error) {
					<-req.Ctx.Done()
					return nil, req.Ctx.Err()
				},
			},
		}
		got, err := RunDecisionHarness(ctx, client, engine, "balanced", HarnessBudget{MaxRounds: 4, MaxToolCalls: 6, MaxTotalTokens: 32000, WallTimeout: 30 * time.Millisecond})
		require.Error(t, err, "wall_timeout during an AI call must return an error so Safe Mode tracks hung providers")
		require.NotNil(t, got)
		assert.Equal(t, "wall_timeout", got.HarnessSummary.BudgetStopReason)
		assert.Equal(t, "failed", got.HarnessSummary.DecisionKind)
		assert.Equal(t, "wait", got.Decisions[0].Action)
	})
}

func TestRunDecisionHarnessModelErrorConvergesSafe(t *testing.T) {
	ctx, engine, _ := harnessTestFixture()
	client := &harnessFakeClient{
		steps: []func(*mcp.Request) (*mcp.LLMResponse, error){
			func(_ *mcp.Request) (*mcp.LLMResponse, error) {
				return nil, fmt.Errorf("upstream 500")
			},
		},
	}
	got, err := RunDecisionHarness(ctx, client, engine, "balanced", DefaultHarnessBudget())
	require.Error(t, err)
	require.NotNil(t, got)
	assert.True(t, strings.Contains(err.Error(), "upstream 500"))
	assert.Equal(t, "model_error", got.HarnessSummary.BudgetStopReason)
	assert.Equal(t, "failed", got.HarnessSummary.DecisionKind)
	require.Len(t, got.Decisions, 1)
	assert.Equal(t, "wait", got.Decisions[0].Action)
}

func TestRunDecisionHarnessClassifiesUpstreamTimeoutAndBudgetAlignment(t *testing.T) {
	assert.GreaterOrEqual(t, DefaultHarnessWallTimeout, mcp.DefaultTimeout,
		"Harness wall timeout must not be shorter than default single HTTP timeout")

	ctx, engine, _ := harnessTestFixture()
	client := &harnessFakeClient{
		steps: []func(*mcp.Request) (*mcp.LLMResponse, error){
			func(_ *mcp.Request) (*mcp.LLMResponse, error) {
				return nil, fmt.Errorf(`still failed after 3 retries: failed to send request: Post "https://example.com/v1/chat/completions": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`)
			},
		},
	}
	got, err := RunDecisionHarness(ctx, client, engine, "balanced", DefaultHarnessBudget())
	require.Error(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "upstream_timeout", got.HarnessSummary.BudgetStopReason)
	assert.Equal(t, "failed", got.HarnessSummary.DecisionKind)
	assert.Contains(t, err.Error(), "upstream_timeout")
	assert.Contains(t, err.Error(), "attempt(s)")
	assert.Equal(t, "wait", got.Decisions[0].Action)
}
