package kernel

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"nofx/logger"
	"nofx/market"
	"nofx/security"
	"nofx/store"
	"nofx/trader/types"
	"strings"
	"time"
)

// ============================================================================
// Type Definitions
// ============================================================================

const (
	ProtectionStatusBothActive  = string(types.ProtectionStatusBothActive)
	ProtectionStatusSLOnly      = string(types.ProtectionStatusSLOnly)
	ProtectionStatusTPOnly      = string(types.ProtectionStatusTPOnly)
	ProtectionStatusMissing     = string(types.ProtectionStatusMissing)
	ProtectionStatusUnreadable  = string(types.ProtectionStatusUnreadable)
	ProtectionStatusNotCaptured = string(types.ProtectionStatusNotCaptured)
)

// PositionInfo position information
type PositionInfo struct {
	Symbol           string  `json:"symbol"`
	Side             string  `json:"side"` // "long" or "short"
	EntryPrice       float64 `json:"entry_price"`
	MarkPrice        float64 `json:"mark_price"`
	Quantity         float64 `json:"quantity"`
	Leverage         int     `json:"leverage"`
	UnrealizedPnL    float64 `json:"unrealized_pnl"`
	UnrealizedPnLPct float64 `json:"unrealized_pnl_pct"`
	PeakPnLPct       float64 `json:"peak_pnl_pct"` // Historical peak profit percentage
	LiquidationPrice float64 `json:"liquidation_price"`
	MarginUsed       float64 `json:"margin_used"`
	UpdateTime       int64   `json:"update_time"` // Position update timestamp (milliseconds)

	// ---- A1 状态与持仓（Item #31）----
	// EntryTimeMs 入场时间的真实绝对时刻（Unix ms UTC）；EntryTimeSource 说明来源：
	// db_position / entry_fill / first_observed。
	EntryTimeMs     int64  `json:"entry_time_ms"`
	EntryTimeSource string `json:"entry_time_source"`
	// SnapshotTimeMs 本轮快照时刻（Unix ms UTC），持仓时长以此为准，不用展示时刻的 time.Now()。
	SnapshotTimeMs int64 `json:"snapshot_time_ms"`
	// HoldingSeconds 持仓真实秒数 = 快照时刻 − 入场时间。
	HoldingSeconds int64 `json:"holding_seconds"`
	// Contracts / SizeStep 交易所张数与最小步长（有精确读数时）。
	Contracts string `json:"contracts,omitempty"`
	SizeStep  string `json:"size_step,omitempty"`
	// EntryOrderID / ExitOrderID 交易所订单/成交 ID。
	EntryOrderID string `json:"entry_order_id,omitempty"`
	// EntryFee / ExitFee / FundingFee 已付费用（原精度）；FeesKnown=false 表示费用不可得。
	EntryFee   float64 `json:"entry_fee"`
	ExitFee    float64 `json:"exit_fee"`
	FundingFee float64 `json:"funding_fee"`
	FeesKnown  bool    `json:"fees_known"`
	// EstimatedCloseFee / EstimatedFeeSource 尚未成交的平仓费估算（按 taker 费率与快照名义价值），
	// 明确标估算来源与时刻，实际成交后以真实 fills 结算（Item #31 / A2）。
	EstimatedCloseFee  float64 `json:"estimated_close_fee"`
	EstimatedFeeSource string  `json:"estimated_fee_source,omitempty"`
	// PositionValue 名义价值 = 数量 × mark price。
	PositionValue float64 `json:"position_value"`

	// CanPartialClose 该持仓能否分批平仓：交易所可精确读取张数与最小步长，且持仓
	// 张数严格大于一个最小步长。false 时模型不得发起 close_*_partial。
	CanPartialClose bool `json:"can_partial_close"`
	// PartialCloseUnavailableReason 不可分批的原因（仅 CanPartialClose=false 时非空）
	PartialCloseUnavailableReason string `json:"partial_close_unavailable_reason,omitempty"`
	// StopLoss / TakeProfit 当前生效的止损、止盈触发价（每轮从交易所未触发条件单读取，
	// 不落库）。0 表示不可读，此时模型不得修改该持仓的保护。
	StopLoss   float64 `json:"stop_loss"`
	TakeProfit float64 `json:"take_profit"`
	// StopLossOrderID / TakeProfitOrderID 当前生效保护的条件单 ID；Status 为交易所状态。
	StopLossOrderID       string `json:"stop_loss_order_id,omitempty"`
	TakeProfitOrderID     string `json:"take_profit_order_id,omitempty"`
	StopLossOrderStatus   string `json:"stop_loss_order_status,omitempty"`
	TakeProfitOrderStatus string `json:"take_profit_order_status,omitempty"`
	// ProtectionUnavailableReason 当前保护不可读或残缺的原因（非 both_active 时非空）
	ProtectionUnavailableReason string `json:"protection_unavailable_reason,omitempty"`
	// ProtectionStatus 统一有效保护快照状态枚举：both_active / sl_only / tp_only / missing / unreadable / not_captured。
	ProtectionStatus string `json:"protection_status"`
	// ProtectionCoverageValid 保护条件单是否覆盖完整持仓方向与数量。
	ProtectionCoverageValid bool `json:"protection_coverage_valid"`
	// TrailingStop* 当前生效的交易所原生服务端追踪止损（利润锁定附加层，不替代硬 SL/TP）。
	TrailingStopOrderID    string  `json:"trailing_stop_order_id,omitempty"`
	TrailingStopOffset     string  `json:"trailing_stop_offset,omitempty"`
	TrailingStopActivation float64 `json:"trailing_stop_activation,omitempty"`
	TrailingStopTrigger    float64 `json:"trailing_stop_trigger,omitempty"`
	TrailingStopPriceType  string  `json:"trailing_stop_price_type,omitempty"`

	// ---- A5 跨轮状态与依据（Item #31）----
	// OriginalReason 开仓当轮的原依据摘要；Invalidation 失效条件原文；
	// EntryStructure 开仓时依据的已收线结构（周期与最后一根已收线时间）。
	OriginalReason string `json:"original_reason,omitempty"`
	Invalidation   string `json:"invalidation,omitempty"`
	EntryStructure string `json:"entry_structure,omitempty"`
	// OpenDecisionID 开仓决策记录 ID（0 = 未知）。
	OpenDecisionID int64 `json:"open_decision_id,omitempty"`
	// LastProtectionResult 最近一次保护动作结果（含失败原因）；ProtectionUpdatedAt 其时间。
	LastProtectionResult string `json:"last_protection_result,omitempty"`
	ProtectionUpdatedAt  int64  `json:"protection_updated_at,omitempty"`
	// SubsequentChanges 开仓后的变化摘要（减仓比例、SL/TP 调整次数等）。
	SubsequentChanges string `json:"subsequent_changes,omitempty"`
}

// AccountInfo account information
type AccountInfo struct {
	// Principal is the basis of open-position sizing: it excludes unrealized
	// P&L and includes realized P&L (plan §5). Fill it through
	// types.ReadAccountBalance; do not recompute it per call site.
	Principal        float64 `json:"principal"`
	TotalEquity      float64 `json:"total_equity"`      // Account equity = principal + unrealized P&L
	AvailableBalance float64 `json:"available_balance"` // Available balance
	UnrealizedPnL    float64 `json:"unrealized_pnl"`    // Unrealized profit/loss
	TotalPnL         float64 `json:"total_pnl"`         // Total profit/loss
	TotalPnLPct      float64 `json:"total_pnl_pct"`     // Total profit/loss percentage
	MarginUsed       float64 `json:"margin_used"`       // Used margin
	MarginUsedPct    float64 `json:"margin_used_pct"`   // Margin usage rate
	PositionCount    int     `json:"position_count"`    // Number of positions
}

// CandidateCoin candidate coin (from the static coin list)
type CandidateCoin struct {
	Symbol  string   `json:"symbol"`
	Sources []string `json:"sources"` // Source tags, currently always ["static"]
}

// TradingStats trading statistics (for AI input)
type TradingStats struct {
	TotalTrades    int     `json:"total_trades"`     // Total number of trades (closed)
	WinRate        float64 `json:"win_rate"`         // Win rate (%)
	ProfitFactor   float64 `json:"profit_factor"`    // Profit factor
	SharpeRatio    float64 `json:"sharpe_ratio"`     // Sharpe ratio
	TotalPnL       float64 `json:"total_pnl"`        // Total profit/loss
	AvgWin         float64 `json:"avg_win"`          // Average win
	AvgLoss        float64 `json:"avg_loss"`         // Average loss
	MaxDrawdownPct float64 `json:"max_drawdown_pct"` // Maximum drawdown (%)
	PnLBasis       string  `json:"pnl_basis"`        // net = 净额口径（Item #31 / A2）
}

// RecentOrder recently completed order (for AI input)
type RecentOrder struct {
	Symbol       string  `json:"symbol"`        // Trading pair
	Side         string  `json:"side"`          // long/short
	EntryPrice   float64 `json:"entry_price"`   // Entry price
	ExitPrice    float64 `json:"exit_price"`    // Exit price
	RealizedPnL  float64 `json:"realized_pnl"`  // Realized profit/loss
	PnLPct       float64 `json:"pnl_pct"`       // Profit/loss percentage
	EntryTime    string  `json:"entry_time"`    // Entry time
	ExitTime     string  `json:"exit_time"`     // Exit time
	HoldDuration string  `json:"hold_duration"` // Hold duration, e.g. "2h30m"

	// ---- A2/A3（Item #31）----
	GrossPnL       float64 `json:"gross_pnl"`        // 毛额（原精度）
	NetPnL         float64 `json:"net_pnl"`          // 净额 = 毛额 − 双边费 + 资金费
	EntryFee       float64 `json:"entry_fee"`        // 入场手续费
	ExitFee        float64 `json:"exit_fee"`         // 出场手续费
	FundingFee     float64 `json:"funding_fee"`      // 资金费净收入
	PnLPctBasis    string  `json:"pnl_pct_basis"`    // margin = 保证金收益率
	Leverage       int     `json:"leverage"`         // 真实成交杠杆
	ExitSource     string  `json:"exit_source"`      // model / exchange_stop / manual / unknown
	OpenDecisionID int64   `json:"open_decision_id"` // 开仓决策记录 ID（0 = 未知）
	// BasisRef 原依据入口：开仓决策 ID 可追溯时给出，否则标 unavailable（Item #31 / A5）。
	BasisRef    string `json:"basis_ref"`
	HoldSeconds int64  `json:"hold_seconds"` // 持仓真实秒数
}

// Context trading context (complete information passed to AI)
type Context struct {
	CurrentTime    string                             `json:"current_time"`
	RuntimeMinutes int                                `json:"runtime_minutes"`
	CallCount      int                                `json:"call_count"`
	Account        AccountInfo                        `json:"account"`
	Positions      []PositionInfo                     `json:"positions"`
	CandidateCoins []CandidateCoin                    `json:"candidate_coins"`
	PromptVariant  string                             `json:"prompt_variant,omitempty"`
	TradingStats   *TradingStats                      `json:"trading_stats,omitempty"`
	RecentOrders   []RecentOrder                      `json:"recent_orders,omitempty"`
	MarketDataMap  map[string]*market.Data            `json:"-"`
	MultiTFMarket  map[string]map[string]*market.Data `json:"-"`
	// MarketReference is the frozen per-round reference snapshot the trader
	// collected from the adopted run version; MarketReferenceSummary is the
	// budget-constrained section rendered from it for this request.
	MarketReference        *MarketReferenceSnapshot `json:"-"`
	MarketReferenceSummary *MarketReferenceSummary  `json:"-"`
	BTCETHLeverage         int                      `json:"-"`
	AltcoinLeverage        int                      `json:"-"`
	IsCrossMargin          bool                     `json:"is_cross_margin,omitempty"`
	Timeframes             []string                 `json:"-"`
	Memories               []CompactMemory          `json:"-"`
	RecentDecisions        []RecentDecisionSummary  `json:"-"`
	TriggerReason          string                   `json:"trigger_reason,omitempty"`
	// DecisionStartedAt anchors the cycle budget at preparation start. It is
	// deliberately not part of the model prompt.
	DecisionStartedAt time.Time `json:"-"`
}

// Decision AI trading decision
type Decision struct {
	Symbol string `json:"symbol"`
	// Standard: "open_long", "open_short", "close_long", "close_short",
	// "close_long_partial", "close_short_partial", "update_stop_loss",
	// "update_take_profit", "set_trailing_stop", "cancel_trailing_stop", "hold", "wait"
	Action string `json:"action"`
	// Grid actions: "place_buy_limit", "place_sell_limit", "cancel_order", "cancel_all_orders", "pause_grid", "resume_grid", "adjust_grid"

	// ClosePercent is the partial-close ratio (0 < pct < 100), read only for
	// close_long_partial / close_short_partial. 100% is a full close and must use
	// close_long / close_short.
	ClosePercent float64 `json:"close_percent,omitempty"`

	// Native server-side trailing stop parameters (read only for set_trailing_stop).
	// Strictly an additive profit-locking layer alongside verified hard SL/TP.
	TrailingOffsetPct       float64 `json:"trailing_offset_pct,omitempty"`
	TrailingActivationPrice float64 `json:"trailing_activation_price,omitempty"`
	TrailingPriceType       string  `json:"trailing_price_type,omitempty"` // "mark" (default) | "last" | "index"

	// Opening position parameters. The notional is computed by the engine from
	// principal × position_percent (D22/D24); the model supplies only direction,
	// leverage, protection prices and confidence.
	// StopLoss / TakeProfit also carry the new trigger price for
	// update_stop_loss / update_take_profit (only the matching field is read).
	Leverage   int     `json:"leverage,omitempty"`
	StopLoss   float64 `json:"stop_loss,omitempty"`
	TakeProfit float64 `json:"take_profit,omitempty"`
	// NotionalUSD is the code-computed open notional (USDT), filled by
	// validateDecision and read by the trading path. json:"-" keeps a
	// model-supplied amount from ever reaching execution.
	NotionalUSD float64 `json:"-"`

	// StructureTimeframe 开仓所依据的已收线结构周期（例如 "15m"）。可选：缺省按策略默认
	// 结构周期（15m）核验该周期最新已收盘 K 线有效存在。
	StructureTimeframe string `json:"structure_timeframe,omitempty"`
	// StructureClosedAt 开仓所依据的已收盘 K 线收线时间（如 "2026-12-22T13:15:00Z"）。
	// 可选：提供时必须匹配目标周期最新已收盘 K 线的收线时间。
	StructureClosedAt string `json:"structure_closed_at,omitempty"`
	// Invalidation 证伪条件原文（开仓时持久化，进入后续每一轮；Item #31 / A5）。
	Invalidation string `json:"invalidation,omitempty"`

	// Grid trading parameters
	Price      float64 `json:"price,omitempty"`       // Limit order price (for grid)
	Quantity   float64 `json:"quantity,omitempty"`    // Order quantity (for grid)
	LevelIndex int     `json:"level_index,omitempty"` // Grid level index
	OrderID    string  `json:"order_id,omitempty"`    // Order ID (for cancel)

	// Common parameters
	Confidence int    `json:"confidence,omitempty"` // Confidence level (0-100)
	Reasoning  string `json:"reasoning"`
}

// FullDecision AI's complete decision (including chain of thought)
type FullDecision struct {
	SystemPrompt        string     `json:"system_prompt"`
	UserPrompt          string     `json:"user_prompt"`
	CoTTrace            string     `json:"cot_trace"`
	Decisions           []Decision `json:"decisions"`
	RawResponse         string     `json:"raw_response"`
	Timestamp           time.Time  `json:"timestamp"`
	AIRequestDurationMs int64      `json:"ai_request_duration_ms,omitempty"`
	// Rejected lists decisions the validator dropped in this round (per-decision
	// rejection): the remaining Decisions are valid and still execute.
	Rejected []RejectedDecision `json:"rejected_decisions,omitempty"`
	// SkippedReason is set when the engine returned without calling the model
	// (for example no market data and no positions to manage).
	SkippedReason string `json:"skipped_reason,omitempty"`
	// ModelUsage 本次逻辑调用（聚合全部轮次）的 provider 用量与请求留痕（Item #31 / A8）；
	// nil 表示没有发起模型调用。
	ModelUsage *ModelUsage `json:"model_usage,omitempty"`
	// ToolTrace records bounded read-only tool calls executed during this decision cycle.
	ToolTrace []store.ToolTraceEntry `json:"tool_trace,omitempty"`
	// HarnessSummary aggregates multi-round bounded decision loop telemetry.
	HarnessSummary *store.HarnessRunSummary `json:"harness_summary,omitempty"`
	// MemoryUpdates holds optional validated cross-cycle thesis updates emitted by the model.
	MemoryUpdates []MemoryUpdate `json:"memory_updates,omitempty"`
	// PromptBudget 是本次渲染 prompt 与输出预算的实际运行时判定结果。
	// 即使预算检查失败也会返回，供 trader 记录最近一次真实输入规模，
	// 模型能力缩窗检查（A3-01）用它覆盖持仓/订单等配置级估算看不到的部分。
	PromptInputTokens   int `json:"prompt_input_tokens,omitempty"`
	PromptOutputBudget  int `json:"prompt_output_budget,omitempty"`
	PromptContextWindow int `json:"prompt_context_window,omitempty"`
	// MarketReference is the frozen audit copy of the market reference section
	// this request carried (AC-11), including when the prompt gate rejected the
	// request before it was sent (AC-10).
	MarketReference *store.MarketReferenceAudit `json:"market_reference,omitempty"`
}

// ModelUsage 一次实际模型调用的用量与请求留痕（Item #31 / A8）。
// UsagePresent=false 时 provider 没有返回 usage：保留 unavailable，不填 0 冒充真实。
type ModelUsage struct {
	// CallID 逻辑调用标识：usage 汇总行与每个 attempt 行用同一 ID 关联（A8）。
	CallID           string
	RequestID        string
	Provider         string
	Model            string
	GatewayURL       string
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	ReasoningTokens  int
	CachedTokens     int
	UsagePresent     bool
	UsageSource      string // provider / unavailable
	RawUsageSummary  string
	FinishReason     string
	Attempts         int
	AttemptDetails   []ModelAttempt
	StartedAt        time.Time
	EndedAt          time.Time
	DurationMs       int64
	ErrorMessage     string
}

// ModelAttempt 一次实际 HTTP attempt 的用量与结果（Item #31 / A8）。
type ModelAttempt struct {
	Attempt          int
	StartedAt        time.Time
	EndedAt          time.Time
	DurationMs       int64
	Result           string // success / error / timeout
	ErrorMessage     string
	RequestHash      string
	ResponseHash     string
	RequestID        string
	FinishReason     string
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	ReasoningTokens  int
	CachedTokens     int
	UsagePresent     bool
	UsageSource      string
	RawUsageSummary  string
}

// RejectedDecision records why one model decision was dropped without failing the round.
type RejectedDecision struct {
	Index  int    `json:"index"`
	Symbol string `json:"symbol"`
	Action string `json:"action"`
	Reason string `json:"reason"`
}

// ============================================================================
// StrategyEngine - Core Strategy Execution Engine
// ============================================================================

// StrategyEngine strategy execution engine
type StrategyEngine struct {
	config *store.StrategyConfig
}

// NewStrategyEngine creates strategy execution engine.
func NewStrategyEngine(config *store.StrategyConfig) *StrategyEngine {
	return &StrategyEngine{
		config: config,
	}
}

// GetRiskControlConfig gets risk control configuration
func (e *StrategyEngine) GetRiskControlConfig() store.RiskControlConfig {
	return e.config.RiskControl
}

// GetLanguage returns the language from config or falls back to auto-detection
func (e *StrategyEngine) GetLanguage() Language {
	switch e.config.Language {
	case "zh":
		return LangChinese
	case "en":
		return LangEnglish
	default:
		// Fall back to auto-detection from prompt content for backward compatibility
		return detectLanguage(e.config.PromptSections.RoleDefinition)
	}
}

// GetConfig gets complete strategy configuration
func (e *StrategyEngine) GetConfig() *store.StrategyConfig {
	return e.config
}

// ============================================================================
// Candidate Coins
// ============================================================================

// GetCandidateCoins gets candidate coins from the strategy's static coin list
func (e *StrategyEngine) GetCandidateCoins() ([]CandidateCoin, error) {
	var candidates []CandidateCoin

	for _, symbol := range e.config.CoinSource.StaticCoins {
		symbol = market.Normalize(symbol)
		candidates = append(candidates, CandidateCoin{
			Symbol:  symbol,
			Sources: []string{"static"},
		})
	}

	return e.filterExcludedCoins(candidates), nil
}

// filterExcludedCoins removes excluded coins from the candidates list
func (e *StrategyEngine) filterExcludedCoins(candidates []CandidateCoin) []CandidateCoin {
	if len(e.config.CoinSource.ExcludedCoins) == 0 {
		return candidates
	}

	// Build excluded set for O(1) lookup
	excluded := make(map[string]bool)
	for _, coin := range e.config.CoinSource.ExcludedCoins {
		normalized := market.Normalize(coin)
		excluded[normalized] = true
	}

	// Filter out excluded coins
	filtered := make([]CandidateCoin, 0, len(candidates))
	for _, c := range candidates {
		if !excluded[c.Symbol] {
			filtered = append(filtered, c)
		} else {
			logger.Infof("🚫 Excluded coin: %s", c.Symbol)
		}
	}

	return filtered
}

// ============================================================================
// External Data
// ============================================================================

// FetchExternalData fetches external data sources
func (e *StrategyEngine) FetchExternalData() (map[string]interface{}, error) {
	externalData := make(map[string]interface{})

	for _, source := range e.config.Indicators.ExternalDataSources {
		data, err := e.fetchSingleExternalSource(source)
		if err != nil {
			logger.Infof("⚠️  Failed to fetch external data source [%s]: %v", source.Name, err)
			continue
		}
		externalData[source.Name] = data
	}

	return externalData, nil
}

func (e *StrategyEngine) fetchSingleExternalSource(source store.ExternalDataSource) (interface{}, error) {
	// SSRF Protection: Validate URL before making request
	if err := security.ValidateURL(source.URL); err != nil {
		return nil, fmt.Errorf("external source URL validation failed: %w", err)
	}

	timeout := time.Duration(source.RefreshSecs) * time.Second
	if timeout == 0 {
		timeout = 30 * time.Second
	}

	// Use SSRF-safe HTTP client
	client := security.SafeHTTPClient(timeout)

	req, err := http.NewRequest(source.Method, source.URL, nil)
	if err != nil {
		return nil, err
	}

	for k, v := range source.Headers {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var result interface{}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}

	if source.DataPath != "" {
		result = extractJSONPath(result, source.DataPath)
	}

	return result, nil
}

func extractJSONPath(data interface{}, path string) interface{} {
	parts := strings.Split(path, ".")
	current := data

	for _, part := range parts {
		if m, ok := current.(map[string]interface{}); ok {
			current = m[part]
		} else {
			return nil
		}
	}

	return current
}

// ============================================================================
// Helper Functions
// ============================================================================

// detectLanguage detects language from text content
// Returns LangChinese if text contains Chinese characters, otherwise LangEnglish
func detectLanguage(text string) Language {
	for _, r := range text {
		if r >= 0x4E00 && r <= 0x9FFF {
			return LangChinese
		}
	}
	return LangEnglish
}
