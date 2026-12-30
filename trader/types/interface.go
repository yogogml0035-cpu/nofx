package types

import (
	"context"
	"errors"
	"fmt"
	"nofx/logger"
	"time"
)

// ClosedPnLRecord represents a single closed position record from exchange
type ClosedPnLRecord struct {
	Symbol      string    // Trading pair (e.g., "BTCUSDT")
	Side        string    // "long" or "short"
	EntryPrice  float64   // Entry price
	ExitPrice   float64   // Exit/close price
	Quantity    float64   // Position size
	RealizedPnL float64   // Realized profit/loss
	Fee         float64   // Trading fee/commission
	Leverage    int       // Leverage used
	EntryTime   time.Time // Position open time
	ExitTime    time.Time // Position close time
	OrderID     string    // Close order ID
	CloseType   string    // "manual", "stop_loss", "take_profit", "liquidation", "unknown"
	ExchangeID  string    // Exchange-specific position ID
}

// TradeRecord represents a single trade/fill from exchange
// Used for reconstructing position history with unified algorithm
type TradeRecord struct {
	TradeID      string    // Unique trade ID from exchange
	Symbol       string    // Trading pair (e.g., "BTCUSDT")
	Side         string    // "BUY" or "SELL"
	PositionSide string    // "LONG", "SHORT", or "BOTH" (for one-way mode)
	OrderAction  string    // "open_long", "open_short", "close_long", "close_short" (from exchange Dir field)
	Price        float64   // Execution price
	Quantity     float64   // Executed quantity
	RealizedPnL  float64   // Realized PnL (non-zero for closing trades)
	Fee          float64   // Trading fee/commission
	Time         time.Time // Trade execution time
}

// Trader Unified trader interface
// Supports multiple trading platforms (Binance, Bybit, OKX, Gate, etc.)
type Trader interface {
	// GetBalance Get account balance
	GetBalance() (map[string]interface{}, error)

	// GetPositions Get all positions
	GetPositions() ([]map[string]interface{}, error)

	// OpenLong Open long position
	OpenLong(symbol string, quantity float64, leverage int) (map[string]interface{}, error)

	// OpenShort Open short position
	OpenShort(symbol string, quantity float64, leverage int) (map[string]interface{}, error)

	// CloseLong Close long position (quantity=0 means close all)
	CloseLong(symbol string, quantity float64) (map[string]interface{}, error)

	// CloseShort Close short position (quantity=0 means close all)
	CloseShort(symbol string, quantity float64) (map[string]interface{}, error)

	// SetLeverage Set leverage
	SetLeverage(symbol string, leverage int) error

	// SetMarginMode Set position mode (true=cross margin, false=isolated margin)
	SetMarginMode(symbol string, isCrossMargin bool) error

	// GetMarketPrice Get market price
	GetMarketPrice(symbol string) (float64, error)

	// SetStopLoss Set stop-loss order
	SetStopLoss(symbol string, positionSide string, quantity, stopPrice float64) error

	// SetTakeProfit Set take-profit order
	SetTakeProfit(symbol string, positionSide string, quantity, takeProfitPrice float64) error

	// CancelStopLossOrders Cancel only stop-loss orders (BUG fix: don't delete take-profit when adjusting stop-loss)
	CancelStopLossOrders(symbol string) error

	// CancelTakeProfitOrders Cancel only take-profit orders (BUG fix: don't delete stop-loss when adjusting take-profit)
	CancelTakeProfitOrders(symbol string) error

	// CancelAllOrders Cancel all pending orders for this symbol
	CancelAllOrders(symbol string) error

	// CancelStopOrders Cancel stop-loss/take-profit orders for this symbol (for adjusting stop-loss/take-profit positions)
	CancelStopOrders(symbol string) error

	// FormatQuantity Format quantity to correct precision
	FormatQuantity(symbol string, quantity float64) (string, error)

	// GetOrderStatus Get order status
	// Returns: status(FILLED/NEW/CANCELED), avgPrice, executedQty, commission
	GetOrderStatus(symbol string, orderID string) (map[string]interface{}, error)

	// GetClosedPnL Get closed position PnL records from exchange
	// startTime: start time for query (usually last sync time)
	// limit: max number of records to return
	// Returns accurate exit price, fees, and close reason for positions closed externally
	GetClosedPnL(startTime time.Time, limit int) ([]ClosedPnLRecord, error)

	// GetOpenOrders Get open/pending orders from exchange
	// Returns stop-loss, take-profit, and limit orders that haven't been filled
	GetOpenOrders(symbol string) ([]OpenOrder, error)
}

// Order text markers distinguish who opened a position on a shared exchange account (D40).
const (
	OrderTextAITrader = "t-nofx-ai"
	OrderTextManual   = "t-nofx-manual"
	OrderTextTrail    = "t-nofx-trail"
)

// ProtectedOpenRequest 随单保护开仓的请求：名义价值与保护触发价由调用方（交易路径）决定，
// 张数换算、取价与提交由适配器完成。
type ProtectedOpenRequest struct {
	Symbol      string
	NotionalUSD float64 // 开仓名义价值（USDT）
	Leverage    int
	// IsCrossMargin 全仓为 true、逐仓为 false（trader 界面的设置）；提交订单前与 Leverage 一并生效
	IsCrossMargin bool
	StopLoss      float64 // 止损触发价
	TakeProfit    float64 // 止盈触发价
	SlipRatio     float64 // 市价滑点上限（0.01 = 1%）；0 表示用交易所默认
	// OrderText 显式指定开仓归属备注（t-nofx-ai 或 t-nofx-manual）；空值默认为自动交易员 t-nofx-ai。
	// 手动开仓必须显式传 t-nofx-manual，禁止复用 t-nofx-ai（D40）。
	OrderText string
	// Principal 与 MaxLossPercent 用于提交前的亏损上限复核（D34）：按最坏成交价计算「到止损价的
	// 亏损 ≤ 本金 × MaxLossPercent%」，超过时等比收缩名义价值。任一为 0 表示不做这项复核。
	Principal      float64
	MaxLossPercent float64
	// PlannedContracts / PlannedQuantity是意图写入前由 PlanProtectedOpen 产出的最终下单
	// 张数与基础币数量。发送时适配器只在当前风控上限内沿用这份计划，确保意图的
	// requested_quantity 与成交回执同为标的币数量。
	PlannedContracts string
	PlannedQuantity  float64
}

// ProtectedOpenPlan 是执行意图写入前确定的随单保护开仓张数与基础币数量。
type ProtectedOpenPlan struct {
	Contracts string  // 交易所下单张数（不带符号）
	Quantity  float64 // 基础币数量（张数 × 每张基础币数量）
}

// ProtectedOpenResult 随单保护开仓的返回：下单张数与实际成交值用于记录与展示。
type ProtectedOpenResult struct {
	OrderID   string
	Contracts string  // 下单张数（十进制字符串）
	Notional  float64 // 张数 × 价格的实际名义价值（USDT）
	FillPrice float64
	Quantity  float64 // 币数量（张数 × 每张币数量，展示与记账用）
	// StopLoss / TakeProfit 对齐到合约价格步长后的实际触发价（交易所接受的值）
	StopLoss       float64
	TakeProfit     float64
	AdverseSlipBps float64 // 成交价相对下单参考价的不利滑点（bps；负值表示价格改善）
	ActualRiskUSD  float64 // 按实际成交价和实际张数计算的到止损最大亏损（USDT）
}

// FeeRateProvider 可选的实时费率查询能力（如 Gate GET /futures/usdt/fee，适配器侧带缓存），
// 让保证金计算、滑点与成本估算使用账户实际 VIP 费率而非硬编码估值。
type FeeRateProvider interface {
	GetContractFee(symbol string) (takerFee, makerFee float64, err error)
}

// TrailingStopRequest 原生服务端追踪止损请求（附加利润锁定层，绝不替代硬止损与硬止盈）。
type TrailingStopRequest struct {
	Symbol          string  // 交易对（如 BTCUSDT 或 BTC_USDT）
	Side            string  // 持仓方向 "long" / "short"
	CallbackPercent float64 // 回调比例百分点（[0.2, 10.0]，例如 0.8 -> "0.8%"）；与 PriceOffset 二选一
	PriceOffset     float64 // 绝对价格回调距离（>0）；仅当 CallbackPercent == 0 时生效
	ActivationPrice float64 // 激活触发价；0 表示立即开始追踪
	PriceType       string  // "mark"（默认，抗插针）、"last" 或 "index"
}

// TrailingStopResult 原生服务端追踪止损创建结果。
type TrailingStopResult struct {
	OrderID         string
	Contract        string
	Side            string // "long" | "short"
	Contracts       string // 平仓委托张数（绝对值字符串）
	CallbackText    string // 实际提交给交易所的 price_offset（如 "0.8%"）
	ActivationPrice float64
	PriceType       string
	ReplacedIDs     []string
}

// TrailingStopView 交易所当前生效的追踪止损视图。
type TrailingStopView struct {
	OrderID         string  `json:"order_id"`
	Symbol          string  `json:"symbol"`
	Side            string  `json:"side"` // "long" | "short"
	Amount          string  `json:"amount"`
	PriceOffset     string  `json:"price_offset"`
	ActivationPrice float64 `json:"activation_price,omitempty"`
	TriggerPrice    float64 `json:"trigger_price,omitempty"`
	ExtremumPrice   float64 `json:"extremum_price,omitempty"`
	PriceType       string  `json:"price_type,omitempty"`
	Status          string  `json:"status,omitempty"`
	Text            string  `json:"text,omitempty"`
}

// TrailingStopManager 原生服务端追踪止损管理能力（如 Gate /futures/usdt/autoorder/v1/trail/*）。
// 安全不变量：追踪止损仅作利润锁定附加层，创建前必须核验持仓已有有效硬止损，且绝不撤改硬 SL/TP。
type TrailingStopManager interface {
	SetTrailingStop(req TrailingStopRequest) (TrailingStopResult, error)
	CancelTrailingStop(symbol, side string) ([]string, error)
	ListTrailingStops(symbol string) ([]TrailingStopView, error)
}

// MarginSettingsApplier 按 trader 的设置一次性生效仓位的保证金模式与杠杆。
// 保证金模式与杠杆在交易所上是一次设置，分开设置时各缺一半信息（模式不知道杠杆、
// 杠杆不知道模式）。自动交易在开仓与启动网格前调用它，返回错误即不交易。
type MarginSettingsApplier interface {
	// ApplyMarginSettings 生效全仓（isCrossMargin 为 true）或逐仓与杠杆，并读回核对；
	// 交易所拒绝或读回与设置不一致时返回错误。
	ApplyMarginSettings(symbol string, isCrossMargin bool, leverage int) error
}

// ProtectedOpener 随开仓单一并提交止损止盈的开仓能力（保护不变量：仓位从存在那一刻起
// 就带有止损与止盈，成交后核对保护单存在，缺失即平仓）。实现该接口的适配器承载
// 取价与张数换算，并在提交订单前按请求里的保证金模式与杠杆生效仓位的设置；
// 自动交易的开仓路径要求适配器实现它，未实现的适配器不能开仓。
type ProtectedOpener interface {
	// OpenLongProtected 随单保护开多：换算张数并随单提交止损止盈。
	OpenLongProtected(req ProtectedOpenRequest) (ProtectedOpenResult, error)

	// OpenShortProtected 随单保护开空：换算张数并随单提交止损止盈。
	OpenShortProtected(req ProtectedOpenRequest) (ProtectedOpenResult, error)

	// VerifyOrderProtection 开仓成交后核对保护单存在；缺失返回错误（调用方立即平仓）。
	VerifyOrderProtection(symbol, orderID string) error
}

// ProtectedOpenPlanner 在下单前解析合约步长、当前价格与风控上限，给出可写入
// 执行意图的基础币数量。自动交易开仓要求适配器实现它，避免把 USDT 名义价值
// 写进按基础币数量对账的意图字段。
type ProtectedOpenPlanner interface {
	PlanProtectedOpen(req ProtectedOpenRequest, side string) (ProtectedOpenPlan, error)
}

// OrderSizeChecker 下单数量的前置校验：数量不足交易所合约的一个最小步长时返回错误。
// 助手手动下单在创建待确认订单前用它把关，免得用户确认之后才在下单时被挡下；
// 判断不了（例如合约信息暂时读不到）时不返回错误，最终仍由下单路径按最小步长换算并拒绝。
type OrderSizeChecker interface {
	CheckOrderSize(symbol string, quantity float64) error
}

// PartialCloseStatus 描述一个持仓能否分批平仓。Supported 为 true 当且仅当交易所可精确
// 读到持仓张数与最小步长，且持仓张数严格大于一个最小步长（至少两步）。只有一步的仓位
// 任何一个小于 100% 的比例都会向下取整为 0 步，无法分批。
type PartialCloseStatus struct {
	Supported bool   // 能否分批
	Reason    string // 不能分批的原因；Supported 为 false 时非空
	Contracts string // 当前持仓张数（不带符号）
	SizeStep  string // 最小步长（张）
}

// PartialCloseRequest 分批平仓请求：比例由模型给出，张数换算与下单由适配器完成。
// Percent 取 (0, 100)；100% 是全平，必须走全平动作，适配器拒绝。
type PartialCloseRequest struct {
	Symbol  string
	Side    string  // "long" / "short"
	Percent float64 // (0, 100)
}

// PartialCloseResult 分批平仓的成交结果。
type PartialCloseResult struct {
	OrderID   string
	Contracts string  // 本次平掉的张数（不带符号）
	Remaining string  // 平后的剩余张数
	FillPrice float64 // 成交价
	Quantity  float64 // 平掉的基础币数量（展示与记账）
	Notional  float64 // Quantity × FillPrice
}

// PartialCloser 精确分批平仓能力。实现该接口的适配器承载持仓读取、张数换算与
// reduce-only 市价单提交；自动交易的分批平仓路径要求适配器实现它，未实现的适配器
// 在发单前被拒绝（fail-closed，不回落全平）。
type PartialCloser interface {
	// PartialCloseStatus 报告该持仓能否分批；读取失败返回错误。
	PartialCloseStatus(symbol, side string) (PartialCloseStatus, error)

	// ClosePartial 按比例平掉部分持仓；比例换算后不足一个最小步长时报错。
	ClosePartial(req PartialCloseRequest) (PartialCloseResult, error)
}

// ProtectionKind 保护单类型：止损或止盈
type ProtectionKind string

const (
	ProtectionStopLoss   ProtectionKind = "stop_loss"
	ProtectionTakeProfit ProtectionKind = "take_profit"
)

// ProtectionStatus 有效保护快照状态枚举（前后端同源，不把“接口读取成功”误作保护有效）。
type ProtectionStatus string

const (
	ProtectionStatusBothActive  ProtectionStatus = "both_active"
	ProtectionStatusSLOnly      ProtectionStatus = "sl_only"
	ProtectionStatusTPOnly      ProtectionStatus = "tp_only"
	ProtectionStatusMissing     ProtectionStatus = "missing"
	ProtectionStatusUnreadable  ProtectionStatus = "unreadable"
	ProtectionStatusNotCaptured ProtectionStatus = "not_captured"
)

// DefaultProtectionStaleAfterMs 有效保护快照默认过期阈值（90s，对应 3×30s REST 权威对账周期）。
const DefaultProtectionStaleAfterMs int64 = 90_000

// EffectiveProtectionSnapshot 进程内最近一次回读到的单仓位有效保护快照（零交易所 REST）。
type EffectiveProtectionSnapshot struct {
	Symbol                     string            `json:"symbol"`
	Side                       string            `json:"side"`
	StopLoss                   float64           `json:"stop_loss"`
	TakeProfit                 float64           `json:"take_profit"`
	StopLossOrderID            string            `json:"stop_loss_order_id,omitempty"`
	TakeProfitOrderID          string            `json:"take_profit_order_id,omitempty"`
	StopLossStatus             string            `json:"stop_loss_status,omitempty"`
	TakeProfitStatus           string            `json:"take_profit_status,omitempty"`
	Status                     ProtectionStatus  `json:"status"`
	CoverageValid              bool              `json:"coverage_valid"`
	Reason                     string            `json:"reason,omitempty"`
	CapturedAtMs               int64             `json:"captured_at_ms"`
	StaleAfterMs               int64             `json:"stale_after_ms"`
	PositionQuantity           float64           `json:"position_quantity"`
	StopLossCoveredQuantity    float64           `json:"stop_loss_covered_quantity"`
	TakeProfitCoveredQuantity  float64           `json:"take_profit_covered_quantity"`
	ObservedStopLossPrice      float64           `json:"observed_stop_loss_price"`
	ObservedTakeProfitPrice    float64           `json:"observed_take_profit_price"`
	ObservedStopLossQuantity   float64           `json:"observed_stop_loss_quantity"`
	ObservedTakeProfitQuantity float64           `json:"observed_take_profit_quantity"`
	Issues                     []ProtectionIssue `json:"issues"`
}

// EvaluateProtectionStatus 由有效止损/止盈是否存在推导统一保护状态。
func EvaluateProtectionStatus(hasSL, hasTP bool) ProtectionStatus {
	switch {
	case hasSL && hasTP:
		return ProtectionStatusBothActive
	case hasSL:
		return ProtectionStatusSLOnly
	case hasTP:
		return ProtectionStatusTPOnly
	default:
		return ProtectionStatusMissing
	}
}

// PositionProtection 当前持仓的止损止盈读取结果。来源是交易所上该合约未触发的条件单：
// 核验同方向、有效触发价（位于现价正确一侧）及持仓数量覆盖。同类多条并存时取距现价最近
// （最先触发）的一条作为有效值，计数给出实际条数。
// Status 区分 both_active / sl_only / tp_only / missing / unreadable / not_captured。
// Known 为 true 当且仅当双边有效（both_active），避免改单在残缺保护上误执行。
type PositionProtection struct {
	StopLoss         float64 // 有效止损触发价；0 = 无或失效
	TakeProfit       float64 // 有效止盈触发价；0 = 无或失效
	StopLossOrders   int     // 同侧止损条件单条数
	TakeProfitOrders int     // 同侧止盈条件单条数
	// StopLossOrderID / TakeProfitOrderID 当前有效保护的条件单 ID（距现价最近的一笔），
	// StopLossOrderStatus / TakeProfitOrderStatus 为交易所返回的状态（Item #31 / A4）。
	StopLossOrderID       string
	TakeProfitOrderID     string
	StopLossOrderStatus   string
	TakeProfitOrderStatus string
	// Status 统一有效保护快照状态枚举。
	Status ProtectionStatus
	// CoverageValid 当前有效保护单是否覆盖完整持仓数量与方向。
	CoverageValid              bool
	PositionQuantity           float64           `json:"position_quantity"`
	StopLossCoveredQuantity    float64           `json:"stop_loss_covered_quantity"`
	TakeProfitCoveredQuantity  float64           `json:"take_profit_covered_quantity"`
	ObservedStopLossPrice      float64           `json:"observed_stop_loss_price"`
	ObservedTakeProfitPrice    float64           `json:"observed_take_profit_price"`
	ObservedStopLossQuantity   float64           `json:"observed_stop_loss_quantity"`
	ObservedTakeProfitQuantity float64           `json:"observed_take_profit_quantity"`
	Issues                     []ProtectionIssue `json:"issues"`
	Known                      bool              // 双边保护均有效（Status == both_active）
	Reason                     string            // 非 both_active 时的原因（英文，给日志与提示词）
}

// ProtectionCoverageTolerance 是保护数量足额覆盖的相对容差（与 evaluateEffectiveProtection 同一口径）。
const ProtectionCoverageTolerance = 1 - 1e-6

// KindCoversFullPosition 报告指定保护类型的有效触发价存在且已覆盖全仓数量。
func (p PositionProtection) KindCoversFullPosition(kind ProtectionKind) bool {
	if p.PositionQuantity <= 0 {
		return false
	}
	switch kind {
	case ProtectionStopLoss:
		return p.StopLoss > 0 && p.StopLossCoveredQuantity >= p.PositionQuantity*ProtectionCoverageTolerance
	case ProtectionTakeProfit:
		return p.TakeProfit > 0 && p.TakeProfitCoveredQuantity >= p.PositionQuantity*ProtectionCoverageTolerance
	default:
		return false
	}
}

// ProtectionIssue 是供界面本地化的结构化业务问题码与参数（如 code=coverage_short、params.kind=take_profit）。
type ProtectionIssue struct {
	Code   string            `json:"code"`
	Params map[string]string `json:"params"`
}

// ProtectionUpdateRequest 修改止损或止盈的请求。新价格由模型给出，适配器负责对齐价格步长、
// 挂新单、核对、撤销旧单；Principal 与 MaxLossPercent 用于执行时的亏损上限复核（止损）。
type ProtectionUpdateRequest struct {
	Symbol         string
	Side           string         // "long" / "short"
	Kind           ProtectionKind // 止损或止盈
	Price          float64        // 新的触发价（未对齐）
	Principal      float64        // 本金（D4 口径）
	MaxLossPercent float64        // 止损时的亏损上限（百分点）；止盈忽略

	// Protection replacement persistence (ticket 15). The adapter records the
	// cancel-old -> place-new stages against this id; an empty ReplacementID
	// disables persistence. The lifecycle revision is the one the caller
	// prepared the action against.
	ReplacementID     string
	IntentID          string
	AccountKey        string
	TraderID          string
	LifecycleID       string
	LifecycleRevision int64
}

// ProtectionUpdateResult 改单结果：请求/网关返回/实际生效三层身份（Item #31 / A4）。
type ProtectionUpdateResult struct {
	// RequestedOrderID 请求中指定的原始保护单 ID（amend 时=原单；新建时为空）。
	RequestedOrderID string
	// GatewayOrderID 交易所响应返回的订单 ID（可能为空或与原单相同）。
	GatewayOrderID string
	// EffectiveOrderID 回读确认实际生效的订单 ID。
	EffectiveOrderID string
	// OrderID 兼容字段：实际生效 ID（等价于 EffectiveOrderID）。
	OrderID          string
	Kind             ProtectionKind
	OldPrice         float64  // 更新前生效的触发价；0 = 原先没有该类型的保护单
	NewPrice         float64  // 对齐后的实际触发价
	ReplacedOrderIDs []string // 被撤销的旧保护单 ID
	// ConfirmSource 成功确认来源（order_detail / trigger_list / position / none）。
	ConfirmSource string
	// Status applied（已生效）/ unchanged（目标与现有效一致）/ 空=失败。
	Status string
	// NoChange 目标价与已确认有效价相同，未改单。
	NoChange bool
	// ProtectionImpact 说明保护调整方式（如 cancel_all_partial_and_replace_full）。
	ProtectionImpact string
}

// ProtectiveOrderManager 止损止盈管理能力：每轮读取持仓当前的止损止盈，按需撤旧建新。
// 自动交易的修改动作要求适配器实现它，未实现的适配器在发请求前被拒绝（fail-closed）。
type ProtectiveOrderManager interface {
	// PositionProtection 读取该持仓当前的止损止盈；读取失败返回错误。
	PositionProtection(symbol, side string) (PositionProtection, error)

	// UpdateProtection 把止盈或止损改到新价格：先挂新单并核对，再撤销旧单并核对；
	// 失败时恢复原保护，不留下无保护的持仓。
	UpdateProtection(req ProtectionUpdateRequest) (ProtectionUpdateResult, error)
}

// ProtectionMonitorEvent 私有 WebSocket 推送触发的轻量复核事件；REST 仍是唯一权威。
type ProtectionMonitorEvent struct {
	Symbol    string
	Side      string
	Channel   string
	Event     string
	RawTimeMs int64
}

// ProtectionEventSubscriber 可选的私有事件流能力（如 Gate gatews），用于秒级唤醒保护复核。
// 实现方在 ctx 取消时必须退出并释放连接；连接失败时调用 onState("disconnected") 并返回错误。
type ProtectionEventSubscriber interface {
	SubscribeProtectionEvents(ctx context.Context, onEvent func(ProtectionMonitorEvent), onState func(state string)) error
}

// ProtectionMonitorHealth 独立保护监控的实时健康状态（暴露至 /api/status）。
type ProtectionMonitorHealth struct {
	State                 string            `json:"state"`    // running | degraded | stopped | unsupported
	WSState               string            `json:"ws_state"` // connected | reconnecting | disconnected | disabled
	ReconcileIntervalMs   int64             `json:"reconcile_interval_ms"`
	LastReconcileAtMs     int64             `json:"last_reconcile_at_ms"`
	LastReconcileError    string            `json:"last_reconcile_error,omitempty"`
	LastEventAtMs         int64             `json:"last_event_at_ms,omitempty"`
	ConsecutiveReadErrors int               `json:"consecutive_read_errors"`
	PositionSnapshotAtMs  int64             `json:"position_snapshot_at_ms,omitempty"`
	OpenBlocked           bool              `json:"open_blocked"`
	OpenBlockReason       string            `json:"open_block_reason,omitempty"`
	AlertLevel            string            `json:"alert_level,omitempty"` // "" | warning | critical
	AlertMessage          string            `json:"alert_message,omitempty"`
	AlertReasons          []ProtectionIssue `json:"alert_reasons,omitempty"`
}

// ErrPositionNotFound 要平的持仓在交易所上已经不存在（例如刚被止损单平掉）。调用方据此把
// 「平仓失败」识别为「已解决」，而不是当成紧急平仓失败。
var ErrPositionNotFound = errors.New("position not found")

// ErrCloseIncomplete 平仓单没有把持仓平掉。适配器不自行重发；执行层必须先回读
// 真实仓位，再以独立意图重新校验授权后决定是否补单。
var ErrCloseIncomplete = errors.New("close order did not remove the position")

// ErrPositionUnprotected 改单或恢复过程中保护单已无法确认存在：调用方必须立即平仓
// （保护不变量：持仓从存在那一刻起必须带有止损与止盈）。
var ErrPositionUnprotected = errors.New("position is not protected")

// OpenOrder represents a pending order on the exchange
type OpenOrder struct {
	OrderID      string  `json:"order_id"`
	Symbol       string  `json:"symbol"`
	Side         string  `json:"side"`          // BUY/SELL
	PositionSide string  `json:"position_side"` // LONG/SHORT
	Type         string  `json:"type"`          // LIMIT/STOP_MARKET/TAKE_PROFIT_MARKET
	Price        float64 `json:"price"`         // Order price (for limit orders)
	StopPrice    float64 `json:"stop_price"`    // Trigger price (for stop orders)
	Quantity     float64 `json:"quantity"`
	Status       string  `json:"status"` // NEW
}

// LimitOrderRequest represents a limit order request for grid trading
type LimitOrderRequest struct {
	Symbol       string  `json:"symbol"`
	Side         string  `json:"side"`          // BUY/SELL
	PositionSide string  `json:"position_side"` // LONG/SHORT (for hedge mode)
	Price        float64 `json:"price"`         // Limit price
	Quantity     float64 `json:"quantity"`
	Leverage     int     `json:"leverage"`
	PostOnly     bool    `json:"post_only"`   // Maker only order
	ReduceOnly   bool    `json:"reduce_only"` // Reduce position only
	ClientID     string  `json:"client_id"`   // Client order ID for tracking
}

// LimitOrderResult represents the result of placing a limit order
type LimitOrderResult struct {
	OrderID      string  `json:"order_id"`
	ClientID     string  `json:"client_id"`
	Symbol       string  `json:"symbol"`
	Side         string  `json:"side"`
	PositionSide string  `json:"position_side"`
	Price        float64 `json:"price"`
	Quantity     float64 `json:"quantity"`
	Status       string  `json:"status"` // NEW, PARTIALLY_FILLED, FILLED, CANCELED
}

// GridTrader extends Trader interface with limit order support for grid trading
// Exchanges that support grid trading should implement this interface
type GridTrader interface {
	Trader

	// PlaceLimitOrder places a limit order at specified price
	// Returns order ID and status
	PlaceLimitOrder(req *LimitOrderRequest) (*LimitOrderResult, error)

	// CancelOrder cancels a specific order by ID
	CancelOrder(symbol, orderID string) error

	// GetOrderBook gets current order book (for price validation)
	// Returns best bid/ask prices
	GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error)
}

// GridTraderAdapter wraps a basic Trader to provide GridTrader interface
// Uses stop orders as a fallback when limit orders aren't directly available
type GridTraderAdapter struct {
	Trader
}

// NewGridTraderAdapter creates an adapter for basic Trader
func NewGridTraderAdapter(t Trader) *GridTraderAdapter {
	return &GridTraderAdapter{Trader: t}
}

// PlaceLimitOrder implements limit order using available methods
// For exchanges without native limit order support, this uses conditional orders
func (a *GridTraderAdapter) PlaceLimitOrder(req *LimitOrderRequest) (*LimitOrderResult, error) {
	// CRITICAL FIX: Set leverage before placing order
	if req.Leverage > 0 {
		if err := a.Trader.SetLeverage(req.Symbol, req.Leverage); err != nil {
			logger.Warnf("[Grid] Failed to set leverage %dx: %v", req.Leverage, err)
			// Continue anyway - some exchanges don't require explicit leverage setting
		}
	}

	// Use SetStopLoss/SetTakeProfit as conditional limit orders
	// For buy orders below current price, use stop-loss mechanism
	// For sell orders above current price, use take-profit mechanism
	var err error
	if req.Side == "BUY" {
		err = a.Trader.SetStopLoss(req.Symbol, "SHORT", req.Quantity, req.Price)
	} else {
		err = a.Trader.SetTakeProfit(req.Symbol, "LONG", req.Quantity, req.Price)
	}
	if err != nil {
		return nil, err
	}
	return &LimitOrderResult{
		OrderID:      req.ClientID,
		ClientID:     req.ClientID,
		Symbol:       req.Symbol,
		Side:         req.Side,
		PositionSide: req.PositionSide,
		Price:        req.Price,
		Quantity:     req.Quantity,
		Status:       "NEW",
	}, nil
}

// CancelOrder cancels a specific order
func (a *GridTraderAdapter) CancelOrder(symbol, orderID string) error {
	// Try to use CancelOrder if trader supports it directly
	if canceler, ok := a.Trader.(interface {
		CancelOrder(symbol, orderID string) error
	}); ok {
		return canceler.CancelOrder(symbol, orderID)
	}

	// For traders that only support CancelAllOrders, log a warning
	// This is a limitation - we cannot cancel individual orders
	logger.Warnf("[Grid] Trader does not support individual order cancellation, "+
		"cannot cancel order %s. Consider using exchange-specific GridTrader implementation.", orderID)

	// Return error instead of canceling all orders
	return fmt.Errorf("individual order cancellation not supported for this exchange")
}

// GetOrderBook returns empty order book (not supported in basic Trader)
func (a *GridTraderAdapter) GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error) {
	// Not supported, return empty
	return nil, nil, nil
}
