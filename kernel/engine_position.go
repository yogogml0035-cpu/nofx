package kernel

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"nofx/logger"
	"nofx/market"
	"nofx/store"
)

// ============================================================================
// Decision Validation & Position Sizing
// ============================================================================

// MaxLossPercentOfPrincipal 价格到止损价时的亏损上限（本金的百分比，D34）。
// 开仓与每次修改止损共用这一上限。
const MaxLossPercentOfPrincipal = 2.0

// DefaultStructureTimeframe 是现行短线策略判断结构所用的周期（15M，见业务合同 A6）。
// 模型未声明 structure_timeframe 时按该周期核验该周期最新已收盘 K 线有效存在。
const DefaultStructureTimeframe = "15m"

// DecisionSizing 一次决策的金额与价格输入。
// Principal/PositionPercent 决定开仓名义价值；Prices 用于校验止损止盈方向与亏损上限，
// 取模型在同一轮提示词里看到的现价；Positions 是本轮提示词里的持仓快照，
// 修改止损止盈时用它定位目标持仓、入场价与当前保护。
type DecisionSizing struct {
	Principal       float64
	PositionPercent float64
	BTCETHLeverage  int
	AltcoinLeverage int
	Prices          map[string]float64 // symbol → 当前价
	Positions       []PositionInfo     // 本轮持仓快照
	// ClosedStructures symbol → 周期（小写）→ 已收盘结构证据（market.ClosedBarEvidence）。
	// 开仓时校验目标周期存在有效已收盘 K 线及（如提供）匹配的收线时间戳。
	ClosedStructures map[string]map[string]market.ClosedBarEvidence
}

// normalizeClosedBarSymbol 与 MarketDataMap 的键一致（大写、去分隔符、补 USDT）。
func normalizeClosedBarSymbol(symbol string) string {
	return market.Normalize(symbol)
}

// validateDecision 校验一条 AI 决策。开仓的名义价值由代码按本金 × 百分比计算并写入
// Decision.NotionalUSD（D22/D24）；模型给出的任何金额字段都不参与。
// 校验包含随单保护的两项硬约束：止损止盈分居现价两侧（否则交易所条件单方向非法）、
// 价格到止损价的亏损不超过本金的 2%（D34）。修改止损止盈的动作只读取对应字段，
// 目标持仓必须存在且当前保护可读。
func validateDecision(d *Decision, sizing DecisionSizing) error {
	validActions := map[string]bool{
		"open_long":            true,
		"open_short":           true,
		"close_long":           true,
		"close_short":          true,
		"close_long_partial":   true,
		"close_short_partial":  true,
		"update_stop_loss":     true,
		"update_take_profit":   true,
		"set_trailing_stop":    true,
		"cancel_trailing_stop": true,
		"hold":                 true,
		"wait":                 true,
	}

	if !validActions[d.Action] {
		return fmt.Errorf("invalid action: %s", d.Action)
	}

	if d.Action == "close_long_partial" || d.Action == "close_short_partial" {
		if math.IsNaN(d.ClosePercent) || math.IsInf(d.ClosePercent, 0) {
			return fmt.Errorf("close_percent must be a finite number, got %v", d.ClosePercent)
		}
		if d.ClosePercent == 100 {
			return fmt.Errorf(
				"close_percent 100 is a full close; use %s instead",
				strings.TrimSuffix(d.Action, "_partial"))
		}
		if d.ClosePercent <= 0 || d.ClosePercent >= 100 {
			return fmt.Errorf("close_percent must be in (0, 100), got %v", d.ClosePercent)
		}
		return nil
	}

	if d.Action == "update_stop_loss" || d.Action == "update_take_profit" {
		return validateProtectionUpdate(d, sizing)
	}

	if d.Action == "set_trailing_stop" || d.Action == "cancel_trailing_stop" {
		return validateTrailingStop(d, sizing)
	}

	if d.Action != "open_long" && d.Action != "open_short" {
		return nil
	}

	if err := validateOpenStructureEvidence(d, sizing); err != nil {
		return err
	}

	// Asset tiering for the leverage limit:
	//   - BTC/ETH crypto perps use the BTC/ETH leverage tier.
	//   - Everything else uses the altcoin tier.
	maxLeverage := sizing.AltcoinLeverage
	// 符号变体（BTC/USDT、BTC-USDT、只写基础币种）与规范写法落到同一档，不能因此掉进山寨档
	switch positionBaseKey(d.Symbol) {
	case "BTC", "ETH":
		maxLeverage = sizing.BTCETHLeverage
	}

	if d.Leverage <= 0 {
		return fmt.Errorf("leverage must be greater than 0: %d", d.Leverage)
	}
	if d.Leverage > maxLeverage {
		logger.Infof("⚠️  [Leverage Fallback] %s leverage exceeded (%dx > %dx), auto-adjusting to limit %dx",
			d.Symbol, d.Leverage, maxLeverage, maxLeverage)
		d.Leverage = maxLeverage
	}

	notional, err := openNotional(sizing.Principal, sizing.PositionPercent)
	if err != nil {
		return err
	}

	if !finitePositive(d.StopLoss) || !finitePositive(d.TakeProfit) {
		return fmt.Errorf("stop loss and take profit must be greater than 0")
	}
	if d.Action == "open_long" {
		if d.StopLoss >= d.TakeProfit {
			return fmt.Errorf("for long positions, stop loss price must be less than take profit price")
		}
	} else {
		if d.StopLoss <= d.TakeProfit {
			return fmt.Errorf("for short positions, stop loss price must be greater than take profit price")
		}
	}

	// The attached protective orders are conditional orders on the exchange: a long
	// stop must sit below the market and its take profit above it (short reversed).
	// A wrong-side protection would be rejected by the exchange, leaving the
	// position unprotected — refuse it before anything is sent.
	price, ok := currentPrice(sizing.Prices, d.Symbol)
	if !ok {
		return fmt.Errorf("%s has no valid current price to validate stop loss and take profit", d.Symbol)
	}
	if d.Action == "open_long" {
		if d.StopLoss >= price {
			return fmt.Errorf("%s long stop loss %v must be below current price %v", d.Symbol, d.StopLoss, price)
		}
		if d.TakeProfit <= price {
			return fmt.Errorf("%s long take profit %v must be above current price %v", d.Symbol, d.TakeProfit, price)
		}
	} else {
		if d.StopLoss <= price {
			return fmt.Errorf("%s short stop loss %v must be above current price %v", d.Symbol, d.StopLoss, price)
		}
		if d.TakeProfit >= price {
			return fmt.Errorf("%s short take profit %v must be below current price %v", d.Symbol, d.TakeProfit, price)
		}
	}

	if err := ValidateStopLossLoss(notional, price, d.StopLoss, sizing.Principal); err != nil {
		return fmt.Errorf("%s refused to open: %w", d.Symbol, err)
	}

	d.NotionalUSD = notional
	return nil
}

// openNotional 开仓名义价值 = 本金 × position_percent（D22/D24）。
// 两个入参先按浮点的最短十进制表示转成精确有理数再相乘，避免 `principal ×
// percent / 100` 的二进制噪声（F33：10000 × 1.13 不能变成 112.99999999999999，
// 否则按张数取整时会少一格）。结果转回 float64 后由适配器按最短十进制表示解析。
func openNotional(principal, percent float64) (float64, error) {
	if !finitePositive(principal) {
		return 0, fmt.Errorf("account principal must be a positive number to size an open position, got %v", principal)
	}
	if !finitePositive(percent) {
		return 0, fmt.Errorf("position percent must be a positive number, got %v", percent)
	}
	if percent < store.MinPositionPercent || percent > store.MaxPositionPercent {
		return 0, fmt.Errorf("position percent %v is outside the allowed %v%%-%v%% range",
			percent, store.MinPositionPercent, store.MaxPositionPercent)
	}

	principalValue, err := decimalValue("account principal", principal)
	if err != nil {
		return 0, err
	}
	percentValue, err := decimalValue("position percent", percent)
	if err != nil {
		return 0, err
	}

	notional := new(big.Rat).Mul(principalValue, percentValue)
	notional.Quo(notional, big.NewRat(100, 1))
	value, _ := notional.Float64()
	if !finitePositive(value) {
		return 0, fmt.Errorf("open notional is not a positive number: %v", value)
	}
	return value, nil
}

// decimalValue 把 float64 按其最短十进制表示转成精确有理数（与适配器解析入参的方式一致）
func decimalValue(name string, v float64) (*big.Rat, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, fmt.Errorf("%s is not a finite number: %v", name, v)
	}
	value, ok := new(big.Rat).SetString(strconv.FormatFloat(v, 'f', -1, 64))
	if !ok {
		return nil, fmt.Errorf("%s %v is not a parseable decimal", name, v)
	}
	return value, nil
}

// LossAtStop 价格到止损价时的亏损（USDT）：名义价值 × |入场价 − 止损价| ÷ 入场价。
// 入场价不是正数时返回 +Inf，交由调用方拒绝。
func LossAtStop(notional, entry, stop float64) float64 {
	if !finitePositive(entry) {
		return math.Inf(1)
	}
	return notional * math.Abs(entry-stop) / entry
}

// LossAtStopCapError 是本金止损亏损上限拒绝错误：消息只含固定模板与数值参数，可安全展示。
type LossAtStopCapError struct {
	Loss       float64
	CapPercent float64
	CapUSDT    float64
	Notional   float64
	Entry      float64
	Stop       float64
}

func (e *LossAtStopCapError) Error() string {
	return fmt.Sprintf(
		"loss at stop %.4f USDT exceeds %.0f%% of principal (%.4f USDT): notional %.4f USDT, entry %.6f, stop %.6f",
		e.Loss, e.CapPercent, e.CapUSDT, e.Notional, e.Entry, e.Stop)
}

func (e *LossAtStopCapError) UserSafeMessage() string { return e.Error() }

// ValidateStopLossLoss 校验价格到止损价时的亏损不超过本金的 2%（D34）。
// 开仓时入场价还不可知，用当前价（模型看到的现价）作为最接近的估计。
// 等于上限允许；比较带极小相对容差，只吸收浮点噪声。
func ValidateStopLossLoss(notional, entry, stop, principal float64) error {
	if !finitePositive(notional) {
		return fmt.Errorf("notional must be a positive number, got %v", notional)
	}
	if !finitePositive(entry) {
		return fmt.Errorf("entry price must be a positive number, got %v", entry)
	}
	if !finitePositive(stop) {
		return fmt.Errorf("stop loss price must be a positive number, got %v", stop)
	}
	if !finitePositive(principal) {
		return fmt.Errorf("account principal must be a positive number, got %v", principal)
	}

	loss := LossAtStop(notional, entry, stop)
	limit := principal * MaxLossPercentOfPrincipal / 100
	if loss > limit*(1+1e-12) {
		return &LossAtStopCapError{
			Loss: loss, CapPercent: MaxLossPercentOfPrincipal, CapUSDT: limit,
			Notional: notional, Entry: entry, Stop: stop,
		}
	}
	return nil
}

func finitePositive(v float64) bool {
	return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

// positionMatchKey 把交易对归一成比较键。具体规则只在 market.MatchKey 维护一份：
// 大写、去掉 "-SWAP" 后缀与 "_"、"-"、"/" 分隔符。Gate 原生格式（"DOGE_USDT"）、
// 模型写法（"DOGEUSDT"、"DOGE/USDT"）和 OKX 衍生品写法都落到同一个键。
func positionMatchKey(symbol string) string {
	return market.MatchKey(symbol)
}

// positionBaseKey 去掉比较键末尾的计价币后缀（USDT/USDC/USD），用于模型只写基础币种的变体
func positionBaseKey(symbol string) string {
	return market.BaseSymbol(symbol)
}

// positionForSymbol 在本轮持仓快照里定位决策标的的持仓；符号变体（大小写、"DOGE/USDT"、
// 去掉计价后缀）都归一到比较键，避免一个变体就让整批决策被拒。
func positionForSymbol(positions []PositionInfo, symbol string) (PositionInfo, bool) {
	key := positionMatchKey(symbol)
	if key == "" {
		return PositionInfo{}, false
	}
	for _, pos := range positions {
		if positionMatchKey(pos.Symbol) == key {
			return pos, true
		}
	}
	base := positionBaseKey(symbol)
	for _, pos := range positions {
		if positionBaseKey(pos.Symbol) == base {
			return pos, true
		}
	}
	return PositionInfo{}, false
}

// LossAtPositionStop 现有持仓在止损价的亏损（USDT）：持仓数量 × 入场价到止损价的距离。
// 止损位于盈利一侧（多单止损不低于入场价、空单止损不高于入场价）时亏损为 0——
// 移动止损锁定利润不占用本金的亏损额度。入场价不是正数时返回 +Inf，交由调用方拒绝。
func LossAtPositionStop(pos PositionInfo, stop float64) float64 {
	if !finitePositive(pos.EntryPrice) || !finitePositive(stop) || !finitePositive(math.Abs(pos.Quantity)) {
		return math.Inf(1)
	}
	short := strings.EqualFold(pos.Side, "short")
	var distance float64
	if short {
		if stop <= pos.EntryPrice {
			return 0
		}
		distance = stop - pos.EntryPrice
	} else {
		if stop >= pos.EntryPrice {
			return 0
		}
		distance = pos.EntryPrice - stop
	}
	return math.Abs(pos.Quantity) * distance
}

// ValidatePositionStopLossLoss 校验把现有持仓的止损移到 stop 时的亏损不超过本金的 2%（D34）。
// 与开仓时不同，入场价与数量来自交易所的持仓读数，不再用现价估算。
func ValidatePositionStopLossLoss(pos PositionInfo, stop, principal float64) error {
	if !finitePositive(principal) {
		return fmt.Errorf("account principal must be a positive number, got %v", principal)
	}
	loss := LossAtPositionStop(pos, stop)
	limit := principal * MaxLossPercentOfPrincipal / 100
	if loss > limit*(1+1e-12) {
		return &LossAtStopCapError{
			Loss: loss, CapPercent: MaxLossPercentOfPrincipal, CapUSDT: limit,
			Notional: math.Abs(pos.Quantity) * pos.EntryPrice, Entry: pos.EntryPrice, Stop: stop,
		}
	}
	return nil
}

// validateProtectionUpdate 校验修改止损/止盈的决策：
// 目标持仓必须存在且当前保护可读；新价格必须是有限正数、位于现价正确一侧；
// 移动止损时按持仓入场价与数量复核 2% 亏损上限（D34）。
func validateProtectionUpdate(d *Decision, sizing DecisionSizing) error {
	pos, ok := positionForSymbol(sizing.Positions, d.Symbol)
	if !ok {
		return fmt.Errorf("%s has no open position; cannot %s", d.Symbol, d.Action)
	}
	// Allow update_take_profit specifically when protection is confirmed sl_only
	// (SL active & covering position, only TP missing) so the model can heal back to both_active.
	allowSLOnlyTPRestore := d.Action == "update_take_profit" &&
		pos.ProtectionStatus == ProtectionStatusSLOnly &&
		finitePositive(pos.StopLoss)
	if !allowSLOnlyTPRestore && (!finitePositive(pos.StopLoss) || !finitePositive(pos.TakeProfit)) {
		reason := strings.TrimSpace(pos.ProtectionUnavailableReason)
		if reason == "" {
			reason = "stop loss or take profit is not readable"
		}
		return fmt.Errorf("protection for %s is not readable (%s); refusing to modify", d.Symbol, reason)
	}

	newPrice := d.TakeProfit
	field := "take_profit"
	if d.Action == "update_stop_loss" {
		newPrice, field = d.StopLoss, "stop_loss"
	}
	if !finitePositive(newPrice) {
		return fmt.Errorf("%s must be greater than 0 for %s", field, d.Action)
	}

	market, ok := currentPrice(sizing.Prices, d.Symbol)
	if !ok {
		return fmt.Errorf("%s has no valid current price to validate the new protection", d.Symbol)
	}
	short := strings.EqualFold(pos.Side, "short")
	switch d.Action {
	case "update_stop_loss":
		if short && newPrice <= market {
			return fmt.Errorf("%s short stop loss %v must be above current price %v", d.Symbol, newPrice, market)
		}
		if !short && newPrice >= market {
			return fmt.Errorf("%s long stop loss %v must be below current price %v", d.Symbol, newPrice, market)
		}
		return ValidatePositionStopLossLoss(pos, newPrice, sizing.Principal)
	case "update_take_profit":
		if short && newPrice >= market {
			return fmt.Errorf("%s short take profit %v must be below current price %v", d.Symbol, newPrice, market)
		}
		if !short && newPrice <= market {
			return fmt.Errorf("%s long take profit %v must be above current price %v", d.Symbol, newPrice, market)
		}
	}
	return nil
}

// validateTrailingStop 校验原生服务端追踪止损决策：目标持仓必须存在；
// set_trailing_stop 要求持仓已具备有效硬止损（安全不变量：追踪止损绝不替代硬止损），
// 回调比例在 [0.2, 10.0]%，激活价（若提供）位于硬止损的盈利一侧。
func validateTrailingStop(d *Decision, sizing DecisionSizing) error {
	pos, ok := positionForSymbol(sizing.Positions, d.Symbol)
	if !ok {
		return fmt.Errorf("%s has no open position; cannot %s", d.Symbol, d.Action)
	}
	if d.Action == "cancel_trailing_stop" {
		return nil
	}
	if !finitePositive(pos.StopLoss) {
		return fmt.Errorf("cannot arm trailing stop on %s without verified active hard stop loss", d.Symbol)
	}
	if math.IsNaN(d.TrailingOffsetPct) || math.IsInf(d.TrailingOffsetPct, 0) ||
		d.TrailingOffsetPct < 0.2 || d.TrailingOffsetPct > 10.0 {
		return fmt.Errorf("trailing_offset_pct must be in [0.2, 10.0], got %v", d.TrailingOffsetPct)
	}
	switch strings.ToLower(strings.TrimSpace(d.TrailingPriceType)) {
	case "", "mark", "last", "index":
	default:
		return fmt.Errorf("invalid trailing_price_type %q: must be mark, last, or index", d.TrailingPriceType)
	}
	if d.TrailingActivationPrice != 0 {
		if !finitePositive(d.TrailingActivationPrice) {
			return fmt.Errorf("trailing_activation_price must be positive or 0, got %v", d.TrailingActivationPrice)
		}
		short := strings.EqualFold(pos.Side, "short")
		if !short && d.TrailingActivationPrice <= pos.StopLoss {
			return fmt.Errorf("%s long trailing_activation_price %v must be above active hard stop loss %v", d.Symbol, d.TrailingActivationPrice, pos.StopLoss)
		}
		if short && d.TrailingActivationPrice >= pos.StopLoss {
			return fmt.Errorf("%s short trailing_activation_price %v must be below active hard stop loss %v", d.Symbol, d.TrailingActivationPrice, pos.StopLoss)
		}
	}
	return nil
}

// currentPrice 在 Prices 中找到决策标的的现价。模型偶尔把候选写成 "BTC"、
// "BTC-USDT"、"BTC/USDT" 或小写；交易路径的 filterDecisionsToStrategyUniverse
// 会把它们重写成候选里的规范符号后执行。校验用同一口径取价，否则一个变体就会让
// 整批决策（包括平仓）被拒。
func currentPrice(prices map[string]float64, symbol string) (float64, bool) {
	if price, ok := prices[symbol]; ok && finitePositive(price) {
		return price, true
	}
	key := market.MatchKey(symbol)
	if key != "" {
		for name, price := range prices {
			if market.MatchKey(name) == key && finitePositive(price) {
				return price, true
			}
		}
	}
	base := market.BaseSymbol(symbol)
	if base == "" {
		return 0, false
	}
	for name, price := range prices {
		if market.BaseSymbol(name) == base && finitePositive(price) {
			return price, true
		}
	}
	return 0, false
}

func validateOpenStructureEvidence(d *Decision, sizing DecisionSizing) error {
	tf := strings.ToLower(strings.TrimSpace(d.StructureTimeframe))
	if tf == "" {
		tf = DefaultStructureTimeframe
	}
	evidence, ok := sizing.ClosedStructures[normalizeClosedBarSymbol(d.Symbol)][tf]
	if !ok || evidence.Status != market.ClosedBarStatusClosed || evidence.CloseTimeMs <= 0 {
		state := string(evidence.Status)
		if !ok || state == "" {
			state = "unavailable"
		}
		return fmt.Errorf(
			"unclosed_structure:%s: %s has no verifiable closed bar for timeframe %s in this snapshot (status=%s); waiting for a confirmed closed structure",
			tf, d.Symbol, tf, state)
	}

	rawClosedAt := strings.TrimSpace(d.StructureClosedAt)
	if rawClosedAt == "" {
		return nil
	}

	citedMs, err := parseStructureTimestamp(rawClosedAt)
	if err != nil {
		return fmt.Errorf(
			"unclosed_structure:%s: %s invalid structure_closed_at %q (%v); must cite verified closed bar close time %s",
			tf, d.Symbol, rawClosedAt, err, time.UnixMilli(evidence.CloseTimeMs).UTC().Format(time.RFC3339))
	}
	wantISO := time.UnixMilli(evidence.CloseTimeMs).UTC().Format(time.RFC3339)
	citedISO := time.UnixMilli(citedMs).UTC().Format(time.RFC3339)
	if citedMs > evidence.CloseTimeMs {
		return fmt.Errorf(
			"unclosed_structure:%s: %s structure_closed_at %s references an unclosed/forming bar after latest closed bar close time %s",
			tf, d.Symbol, citedISO, wantISO)
	}
	if citedMs != evidence.CloseTimeMs {
		return fmt.Errorf(
			"unclosed_structure:%s: %s structure_closed_at %s does not match latest closed bar close time %s",
			tf, d.Symbol, citedISO, wantISO)
	}
	return nil
}

func parseStructureTimestamp(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("empty timestamp")
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		if n < 1_000_000_000_000 {
			return n * 1000, nil
		}
		return n, nil
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05 UTC",
		"2006-01-02 15:04 UTC",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
	} {
		if parsed, err := time.Parse(layout, s); err == nil {
			return parsed.UTC().UnixMilli(), nil
		}
	}
	return 0, fmt.Errorf("unrecognized timestamp %q", raw)
}
