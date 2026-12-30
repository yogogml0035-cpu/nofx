package gate

// 随单保护开仓：USDT 名义价值换算张数、市价滑点上限、下单请求随单附带止盈止损、
// 成交后核对保护单存在。保护不变量（计划文档第 5 节）：NOFX 开出的仓位从存在那一刻起
// 就带有止损与止盈；核对缺失由调用方立即平仓并报错，本层只报错不动仓位。
// 触发规则与字段语义见 docs/research/gate/gate-price-order-docs.md。

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"nofx/logger"
	"nofx/trader/types"

	"github.com/antihax/optional"
	"github.com/gate/gateapi-go/v7"
)

// maxSlipRatio 市价滑点比率的上限：文档为滑点比率最大 50%
const maxSlipRatio = "0.5"

// validateSlipRatio 校验调用方给出的滑点比率：0 表示用交易所默认，(0, 0.5] 为自定义
func validateSlipRatio(ratio float64) (string, error) {
	if ratio == 0 {
		return "", nil
	}
	value, err := decimalFromFloat("slip ratio", ratio)
	if err != nil {
		return "", err
	}
	limit, err := parseDecimal("max slip ratio", maxSlipRatio)
	if err != nil {
		return "", err
	}
	if value.Sign() <= 0 || value.Cmp(limit) > 0 {
		return "", fmt.Errorf("slip ratio must be in (0, %s], got %v", maxSlipRatio, ratio)
	}
	return value.FloatString(6), nil
}

// negateDecimal 张数字符串取负（开空），保持原有小数位
func negateDecimal(contracts string) (string, error) {
	value, err := parseDecimal("contracts", contracts)
	if err != nil {
		return "", err
	}
	return formatDecimal(value.Neg(value), decimalScale(contracts))
}

// slipDisplay 滑点比率用于日志的展示；空字符串表示用交易所默认
func slipDisplay(slip string) string {
	if slip == "" {
		return "default"
	}
	return slip
}

type preparedProtectedOpen struct {
	symbol  string
	spec    ContractSpec
	price   float64
	slip    string
	slValue *big.Rat
	tpValue *big.Rat
	slText  string
	tpText  string
	quote   SizeQuote
	order   gateapi.FuturesOrder
}

func (t *GateTrader) prepareProtectedOpen(req types.ProtectedOpenRequest, side string) (preparedProtectedOpen, error) {
	if req.NotionalUSD <= 0 {
		return preparedProtectedOpen{}, fmt.Errorf("notional must be positive, got %v", req.NotionalUSD)
	}
	slip, err := validateSlipRatio(req.SlipRatio)
	if err != nil {
		return preparedProtectedOpen{}, err
	}

	symbol := t.convertSymbol(req.Symbol)
	spec, err := t.GetContractSpec(symbol)
	if err != nil {
		return preparedProtectedOpen{}, err
	}
	if err := spec.ValidateTradableForOpen(); err != nil {
		return preparedProtectedOpen{}, fmt.Errorf("refusing to open %s: %w", symbol, err)
	}

	// 开仓取价的唯一来源：Gate 最新价（D8），并在同一次 ticker 请求中顺带读取 BBO/标记价（零额外 HTTP）。
	quotePx, err := t.getMarketQuote(symbol)
	if err != nil {
		return preparedProtectedOpen{}, err
	}
	price := quotePx.Last

	quote, err := spec.SizeForNotional(price, req.NotionalUSD)
	if err != nil {
		return preparedProtectedOpen{}, err
	}
	if !quote.Orderable() {
		return preparedProtectedOpen{}, fmt.Errorf(
			"open skipped for %s: %s (notional %.4f USDT, price %v, size step %s)",
			symbol, quote.Skip, req.NotionalUSD, price, spec.SizeStep)
	}

	// 张数：多正空负；数量换算一律用不带符号的值
	signedSize, err := signedContracts(quote.Contracts, side)
	if err != nil {
		return preparedProtectedOpen{}, err
	}

	orderText := req.OrderText
	if orderText == "" {
		orderText = aiTraderOpenText
	}
	if orderText != aiTraderOpenText && orderText != manualOpenText {
		return preparedProtectedOpen{}, fmt.Errorf("invalid protected open order text %q: must be %q or %q", orderText, aiTraderOpenText, manualOpenText)
	}

	order := gateapi.FuturesOrder{
		Contract:             symbol,
		Size:                 signedSize,
		Price:                "0", // 市价
		Tif:                  "ioc",
		Text:                 orderText, // 仓位归属依据：同步只为 t-nofx-ai 建自动交易员持仓记录；t-nofx-manual 严格隔离（D40）
		MarketOrderSlipRatio: slip,
	}
	// 保护不变量：随开仓单一并提交止损止盈；两价合法且分居两侧，触发方向由交易所按委托方向推导。
	// 触发价先对齐到合约价格步长——不对齐时交易所接受 tpsl 字段却不创建条件单（F44），
	// 仓位会在没有保护的情况下开出。多单向上对齐（止损收紧、止盈远离），空单向下对齐。
	align := PriceAlignUp
	if side == "SHORT" {
		align = PriceAlignDown
	}
	slText, slValue, err := spec.AlignTriggerPrice(req.StopLoss, align)
	if err != nil {
		return preparedProtectedOpen{}, fmt.Errorf("invalid stop loss for %s: %w", symbol, err)
	}
	tpText, tpValue, err := spec.AlignTriggerPrice(req.TakeProfit, align)
	if err != nil {
		return preparedProtectedOpen{}, fmt.Errorf("invalid take profit for %s: %w", symbol, err)
	}
	if err := validateProtectionSides(side, price, slValue, tpValue); err != nil {
		return preparedProtectedOpen{}, fmt.Errorf("invalid protection for %s: %w", symbol, err)
	}
	// BBO executable-price side guard (zero extra HTTP): prevents market IOC opens across a wide spread
	// from filling already past their own attached SL or TP.
	if side == "LONG" && quotePx.LowestAsk > 0 && quotePx.LowestAsk != price {
		if err := validateProtectionSides(side, quotePx.LowestAsk, slValue, tpValue); err != nil {
			return preparedProtectedOpen{}, fmt.Errorf("invalid protection against live ask %v for %s: %w", quotePx.LowestAsk, symbol, err)
		}
	}
	if side == "SHORT" && quotePx.HighestBid > 0 && quotePx.HighestBid != price {
		if err := validateProtectionSides(side, quotePx.HighestBid, slValue, tpValue); err != nil {
			return preparedProtectedOpen{}, fmt.Errorf("invalid protection against live bid %v for %s: %w", quotePx.HighestBid, symbol, err)
		}
	}
	// Pre-execution microstructure toxicity guards (zero extra HTTP — reuses same ticker quote):
	// refuse market IOC opens into broken liquidity (>100 bps spread) or extreme mark/last dislocation (>2%).
	// Never applied to closes or emergency exits.
	if quotePx.HighestBid > 0 && quotePx.LowestAsk > quotePx.HighestBid {
		spreadBps := (quotePx.LowestAsk - quotePx.HighestBid) / quotePx.HighestBid * 10000
		if spreadBps > 100 {
			return preparedProtectedOpen{}, fmt.Errorf(
				"refusing to open %s: toxic bid-ask spread %.1f bps (bid=%v ask=%v, limit 100 bps)",
				symbol, spreadBps, quotePx.HighestBid, quotePx.LowestAsk)
		}
	}
	if quotePx.MarkPrice > 0 {
		dislocationPct := math.Abs(price-quotePx.MarkPrice) / quotePx.MarkPrice * 100
		if dislocationPct > 2.0 {
			return preparedProtectedOpen{}, fmt.Errorf(
				"refusing to open %s: extreme last-vs-mark dislocation %.2f%% (last=%v mark=%v, limit 2.0%%)",
				symbol, dislocationPct, price, quotePx.MarkPrice)
		}
	}
	// 校验放在任何有副作用的调用之前：无效保护直接拒绝开仓。
	if err := ApplyAttachedTPSL(&order, side, slText, tpText); err != nil {
		return preparedProtectedOpen{}, fmt.Errorf("invalid protection for %s: %w", symbol, err)
	}

	// Isolated-margin liquidation guard: ensure the stop loss triggers strictly BEFORE
	// estimated forced liquidation under worst-case fill price (when contract maintenance_rate is present).
	if req.Leverage >= 1 {
		if worstEntry, wErr := worstCaseEntryPrice(price, side, slip); wErr == nil {
			if !req.IsCrossMargin {
				if err := spec.ValidateIsolatedLiquidationSafety(side, worstEntry, slValue, req.Leverage); err != nil {
					return preparedProtectedOpen{}, fmt.Errorf("refusing to open %s: %w", symbol, err)
				}
			} else if liqErr := spec.ValidateIsolatedLiquidationSafety(side, worstEntry, slValue, req.Leverage); liqErr != nil {
				logger.Warnf("  [Gate] Cross-margin leverage warning for %s: %v", symbol, liqErr)
			}
		}
	}

	// 提交前按最坏成交价复核亏损上限（D34）：决策校验用的是取数时刻的 K 线收盘价，模型调用
	// 期间价格会漂移，IOC 市价单还可能成交在滑点上限上。超过上限时收缩到上限内最多能开的张数。
	if req.Principal > 0 && req.MaxLossPercent > 0 {
		resized, err := t.capNotionalForWorstCaseLoss(spec, req, side, price, slip, slValue, quote)
		if err != nil {
			return preparedProtectedOpen{}, fmt.Errorf("refusing to open %s: %w", symbol, err)
		}
		if resized.Contracts != quote.Contracts {
			// 名义价值被收缩：下单张数必须跟着重算（多正空负）
			quote = resized
			order.Size, err = signedContracts(quote.Contracts, side)
			if err != nil {
				return preparedProtectedOpen{}, err
			}
		}
	}

	if err := spec.ValidateLeverage(req.Leverage); err != nil {
		return preparedProtectedOpen{}, fmt.Errorf("refusing to open %s: %w", symbol, err)
	}
	return preparedProtectedOpen{
		symbol: symbol, spec: spec, price: price, slip: slip,
		slValue: slValue, tpValue: tpValue, slText: slText, tpText: tpText, quote: quote, order: order,
	}, nil
}

// PlanProtectedOpen resolves the final contract and base-asset quantity before
// an execution intent is written. The returned plan is reused at send time,
// subject to the fresh risk cap.
func (t *GateTrader) PlanProtectedOpen(req types.ProtectedOpenRequest, side string) (types.ProtectedOpenPlan, error) {
	side = strings.ToUpper(strings.TrimSpace(side))
	if side != "LONG" && side != "SHORT" {
		return types.ProtectedOpenPlan{}, fmt.Errorf("invalid protected open side %q", side)
	}
	prepared, err := t.prepareProtectedOpen(req, side)
	if err != nil {
		return types.ProtectedOpenPlan{}, err
	}
	quantity, err := prepared.spec.QuantityFromContracts(prepared.quote.Contracts)
	if err != nil {
		return types.ProtectedOpenPlan{}, err
	}
	if quantity <= 0 {
		return types.ProtectedOpenPlan{}, fmt.Errorf("protected open plan for %s has non-positive base quantity", prepared.symbol)
	}
	return types.ProtectedOpenPlan{Contracts: prepared.quote.Contracts, Quantity: quantity}, nil
}

// openProtected 多空共用的随单保护开仓：side 为 "LONG"/"SHORT"
func (t *GateTrader) openProtected(req types.ProtectedOpenRequest, side string) (types.ProtectedOpenResult, error) {
	prepared, err := t.prepareProtectedOpen(req, side)
	if err != nil {
		return types.ProtectedOpenResult{}, err
	}
	symbol, spec, slip, quote, order := prepared.symbol, prepared.spec, prepared.slip, prepared.quote, prepared.order
	price, slValue, tpValue := prepared.price, prepared.slValue, prepared.tpValue
	slText, tpText := prepared.slText, prepared.tpText
	if req.PlannedContracts != "" {
		plannedQuantity, err := spec.QuantityFromContracts(req.PlannedContracts)
		if err != nil {
			return types.ProtectedOpenResult{}, fmt.Errorf("invalid planned contracts for %s: %w", symbol, err)
		}
		if plannedQuantity <= 0 {
			return types.ProtectedOpenResult{}, fmt.Errorf("planned contracts for %s have non-positive base quantity", symbol)
		}
		if req.PlannedQuantity > 0 && !sameProtectedOpenQuantity(plannedQuantity, req.PlannedQuantity) {
			return types.ProtectedOpenResult{}, fmt.Errorf(
				"planned contracts for %s changed base quantity %.12g -> %.12g", symbol, req.PlannedQuantity, plannedQuantity)
		}
		planned, err := parseDecimal("planned contracts", req.PlannedContracts)
		if err != nil {
			return types.ProtectedOpenResult{}, err
		}
		current, err := parseDecimal("current contracts", quote.Contracts)
		if err != nil {
			return types.ProtectedOpenResult{}, err
		}
		if planned.Cmp(current) > 0 {
			return types.ProtectedOpenResult{}, fmt.Errorf(
				"refusing to open %s: planned contracts %s exceed current risk-sized maximum %s",
				symbol, req.PlannedContracts, quote.Contracts)
		}
		quote.Contracts = req.PlannedContracts
		order.Size, err = signedContracts(req.PlannedContracts, side)
		if err != nil {
			return types.ProtectedOpenResult{}, err
		}
	}
	// 保证金模式与杠杆按 trader 的设置一并生效并读回，失败不开仓（D38）。
	// 不显式设置时首次建仓的合约会落到全仓最大杠杆（W2/W3 实测），设置没有生效就不能开仓。
	if err := t.ApplyMarginSettings(symbol, req.IsCrossMargin, req.Leverage); err != nil {
		return types.ProtectedOpenResult{}, fmt.Errorf("refusing to open %s: %w", symbol, err)
	}

	logger.Infof("  [Gate] OpenProtected: side=%s, contract=%s, size=%s, sl=%s, tp=%s, slip=%s",
		side, symbol, order.Size, slText, tpText, slipDisplay(slip))

	orderOpts := orderExpTimeOpts(15 * time.Second)
	result, _, err := t.client.FuturesApi.CreateFuturesOrder(t.ctx, "usdt", order, orderOpts)
	if err != nil {
		// 请求可能超时但订单已成交：清掉持仓缓存，调用方随后「读持仓→有仓位就平掉」的兜底必须读到最新值
		t.clearCache()
		return types.ProtectedOpenResult{}, fmt.Errorf("failed to open %s position with protection: %w", side, err)
	}
	t.clearCache()

	// action_mode 默认 FULL：返回值即终态（计划文档 F25），成交价必填可用
	fillPrice, err := strconv.ParseFloat(result.FillPrice, 64)
	if err != nil {
		return types.ProtectedOpenResult{}, fmt.Errorf(
			"order %d finished but fill price %q is not parseable: %w", result.Id, result.FillPrice, err)
	}
	if fillPrice <= 0 {
		return types.ProtectedOpenResult{}, fmt.Errorf(
			"order %d finished but fill price %q is not positive", result.Id, result.FillPrice)
	}

	// 实际成交张数 = 下单张数 − 未成交的 left：IOC 部分成交时按成交部分记账（计划张数会高估仓位）
	filledContracts, err := filledContractsOf(result, quote.Contracts)
	if err != nil {
		return types.ProtectedOpenResult{}, err
	}
	if filledContracts != quote.Contracts {
		logger.Warnf("  [Gate] Order %d partially filled: contracts=%s of %s (finish_as=%q, left=%s)",
			result.Id, filledContracts, quote.Contracts, result.FinishAs, result.Left)
	}

	// 实际名义价值 = 张数 × 每张币数量 × 成交价（与换算时的参考价可能不同）
	quantity, err := spec.QuantityFromContracts(filledContracts)
	if err != nil {
		return types.ProtectedOpenResult{}, err
	}
	unitValue, err := spec.unitValue(fillPrice)
	if err != nil {
		return types.ProtectedOpenResult{}, err
	}
	contractsValue, err := parseDecimal("contracts", filledContracts)
	if err != nil {
		return types.ProtectedOpenResult{}, err
	}
	notional := new(big.Rat).Mul(unitValue, contractsValue)

	res := types.ProtectedOpenResult{
		OrderID:    strconv.FormatInt(result.Id, 10),
		Contracts:  filledContracts,
		Notional:   ratFloat(notional),
		FillPrice:  fillPrice,
		Quantity:   quantity,
		StopLoss:   ratFloat(slValue),
		TakeProfit: ratFloat(tpValue),
	}
	adverseSlipBps := 0.0
	if price > 0 {
		if side == "LONG" {
			adverseSlipBps = (fillPrice - price) / price * 10000
		} else {
			adverseSlipBps = (price - fillPrice) / price * 10000
		}
	}
	actualRiskUSD := 0.0
	if fillRat, err := decimalFromFloat("fill price", fillPrice); err == nil {
		if riskRat, err := worstCaseLossAtStop(spec, side, filledContracts, fillRat, slValue); err == nil {
			actualRiskUSD = ratFloat(riskRat)
		}
	}
	res.AdverseSlipBps = math.Round(adverseSlipBps*100) / 100
	res.ActualRiskUSD = math.Round(actualRiskUSD*10000) / 10000
	logger.Infof("  [Gate] Opened %s position with attached TP/SL: orderId=%s, contracts=%s, refPrice=%.6f, fillPrice=%.6f (slip=%+.1fbps), sl=%s, tp=%s, riskAtStop=%.4f USDT",
		side, res.OrderID, res.Contracts, price, res.FillPrice, adverseSlipBps, slText, tpText, actualRiskUSD)
	return res, nil
}

func sameProtectedOpenQuantity(a, b float64) bool {
	scale := math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
	return math.Abs(a-b) <= 1e-12*scale
}

// orderExpTimeOpts builds Gate's x-gate-exptime header (epoch ms) so orders stalled
// in transit are rejected by the matching engine instead of filling at a stale price.
func orderExpTimeOpts(ttl time.Duration) *gateapi.CreateFuturesOrderOpts {
	return &gateapi.CreateFuturesOrderOpts{
		XGateExptime: optional.NewString(strconv.FormatInt(time.Now().Add(ttl).UnixMilli(), 10)),
	}
}

// OpenLongProtected 实现随单保护开多
func (t *GateTrader) OpenLongProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	return t.openProtected(req, "LONG")
}

// OpenShortProtected 实现随单保护开空
func (t *GateTrader) OpenShortProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	return t.openProtected(req, "SHORT")
}

// VerifyOrderProtection 核对开仓委托的保护单存在（保护不变量，计划文档第 5 节）。
// 结论以该合约未触发条件单列表为准：同方向（由开仓委托张数符号推导，多正空负）的止损与止盈
// 各至少 1 条才算通过。开仓委托的 tpsl_* 字段只记日志——真实探针（2026-11-25，F44）确认
// 交易所接受 tpsl 字段但触发价未对齐价格步长时不会创建条件单，只读委托字段会误判为受保护。
// 列表查询最多重试 3 次（间隔 300ms）吸收条件单创建的延迟；该方向持仓已不存在（已被保护单
// 触发平掉）时视为无需保护。遗留的反向止损止盈对不能让新仓位被误判为受保护。
func (t *GateTrader) VerifyOrderProtection(symbol, orderID string) error {
	if orderID == "" {
		return errors.New("cannot verify protection without order id")
	}
	symbol = t.convertSymbol(symbol)

	// 委托方向：多正空负；查询失败时方向未知（空串），列表按同侧配对核对
	side := ""
	order, _, err := t.client.FuturesApi.GetFuturesOrder(t.ctx, "usdt", orderID)
	if err == nil {
		if order.TpslSlTriggerPrice != "" && order.TpslTpTriggerPrice != "" {
			logger.Infof("  [Gate] Order %s carries tpsl fields sl=%s tp=%s (corroboration only)",
				orderID, order.TpslSlTriggerPrice, order.TpslTpTriggerPrice)
		}
		if size, parseErr := parseDecimal("order size", order.Size); parseErr == nil && size.Sign() != 0 {
			side = "SHORT"
			if size.Sign() > 0 {
				side = "LONG"
			}
		}
	} else {
		// 已完结的委托在完结 10 分钟后不能按 ID 查询（计划文档 F25）；
		// 开仓后立即核对不受影响，查询失败不阻断条件单列表核对
		logger.Infof("  [Gate] Order %s lookup failed (%v), falling back to trigger order list", orderID, err)
	}

	// 成交后持仓读数可能有延迟：连续 3 次都读不到持仓才认定「仓位已不存在」（如已被保护单
	// 平掉）。读不到就通过会让核对空过，仓位在没有保护的情况下留着。
	positionSide, positionSizeText, positionExists := "", "", false
	for attempt := 1; attempt <= 3; attempt++ {
		positionSide, positionSizeText, positionExists = t.livePositionDetails(symbol)
		if positionExists {
			break
		}
		if attempt < 3 {
			time.Sleep(300 * time.Millisecond)
		}
	}
	if !positionExists {
		logger.Infof("  [Gate] %s position is already closed, nothing to protect (order %s)", symbol, orderID)
		return nil
	}
	if side == "" {
		// 委托查询失败（如完结超过 10 分钟）时用交易所持仓方向判定，避免反向遗留保护对误判
		side = positionSide
	}
	if side == "" {
		// 委托查询与持仓读取都失败时方向未知：不能把任意方向的条件单当成这笔开仓的保护
		// （同合约可能残留反向触发单）。按未验证处理，由调用方立即平仓。
		return fmt.Errorf("protection verification for %s is impossible: order history and position direction are both unavailable (order %s)", symbol, orderID)
	}

	var posQty float64
	var spec *ContractSpec
	if positionSizeText != "" {
		contractSpec, specErr := t.GetContractSpec(symbol)
		if specErr != nil {
			return fmt.Errorf("protection verification for %s failed to read contract spec: %w", symbol, specErr)
		}
		sizeRat, parseErr := parseDecimal("position size", positionSizeText)
		if parseErr != nil {
			return fmt.Errorf("protection verification for %s failed to parse position size %q: %w", symbol, positionSizeText, parseErr)
		}
		posQty = contractSpec.contractQuantity(new(big.Rat).Abs(sizeRat))
		spec = &contractSpec
	}

	var lastErr error
	verifyDelays := []time.Duration{200 * time.Millisecond, 300 * time.Millisecond, 500 * time.Millisecond}
	for attempt := 0; attempt <= len(verifyDelays); attempt++ {
		views, err := t.listProtectiveViews(symbol, side)
		if err != nil {
			lastErr = fmt.Errorf("protection verification for %s failed: %w", symbol, err)
		} else {
			if market, marketErr := t.GetMarketPrice(symbol); marketErr == nil {
				protection := evaluateEffectiveProtection(views, side, market, posQty, spec)
				if protection.Status == types.ProtectionStatusBothActive && protection.CoverageValid {
					logger.Infof("  [Gate] Protection verified via trigger orders: %s side=%s status=%s sl=%v tp=%v (qty=%.8g)",
						symbol, side, protection.Status, protection.StopLoss, protection.TakeProfit, posQty)
					return nil
				}
				lastErr = fmt.Errorf(
					"protection missing for %s (order %s, side %q, status %s): stop loss present=%v, take profit present=%v (%s); caller must close immediately",
					symbol, orderID, side, protection.Status, protection.StopLoss > 0, protection.TakeProfit > 0, protection.Reason)
			} else {
				lastErr = fmt.Errorf("protection verification for %s failed to read market price: %w", symbol, marketErr)
			}
		}
		if attempt < len(verifyDelays) {
			time.Sleep(verifyDelays[attempt])
		}
	}
	return lastErr
}

// livePositionDetails 返回该合约当前持仓的方向（"LONG"/"SHORT"）、原始张数字符串与是否存在持仓。
// 读取失败按“存在但方向未知”（"", "", true）处理，让调用方走列表核对而不是跳过保护检查。
func (t *GateTrader) livePositionDetails(symbol string) (string, string, bool) {
	positions, _, err := t.client.FuturesApi.ListPositions(t.ctx, "usdt", nil)
	if err != nil {
		return "", "", true
	}
	for _, pos := range positions {
		if pos.Contract != symbol {
			continue
		}
		size, err := parseDecimal("position size", pos.Size)
		if err != nil || size.Sign() == 0 {
			continue
		}
		if size.Sign() < 0 {
			return "SHORT", pos.Size, true
		}
		return "LONG", pos.Size, true
	}
	return "", "", false
}

// filledContractsOf 订单实际成交的张数（不带符号）= 下单张数 − 未成交的 left。零成交返回错误。
func filledContractsOf(order gateapi.FuturesOrder, contracts string) (string, error) {
	size, err := parseDecimal("contracts", contracts)
	if err != nil {
		return "", err
	}
	size.Abs(size)
	left := new(big.Rat)
	if order.Left != "" {
		if left, err = parseDecimal("order left", order.Left); err != nil {
			return "", err
		}
	}
	filled := new(big.Rat).Sub(size, left)
	if filled.Sign() <= 0 {
		return "", fmt.Errorf("order %d filled no contracts (finish_as=%q, left=%s)", order.Id, order.FinishAs, order.Left)
	}
	text, err := formatDecimal(filled, decimalScale(contracts))
	if err != nil {
		return "", err
	}
	return text, nil
}

// worstCaseEntryPrice 最坏成交价：最新价 × (1 + 滑点比率)（多单）或最新价 × (1 − 滑点比率)（空单）。
// 滑点比率留空表示用交易所默认（数值未知），按最新价复核。
func worstCaseEntryPrice(price float64, side, slip string) (*big.Rat, error) {
	entry, err := decimalFromFloat("market price", price)
	if err != nil {
		return nil, err
	}
	if slip == "" {
		return entry, nil
	}
	ratio, err := parseDecimal("slip ratio", slip)
	if err != nil {
		return nil, err
	}
	one := big.NewRat(1, 1)
	if side == "SHORT" {
		return new(big.Rat).Mul(entry, new(big.Rat).Sub(one, ratio)), nil
	}
	return new(big.Rat).Mul(entry, new(big.Rat).Add(one, ratio)), nil
}

// worstCaseLossAtStop 按给定入场价计算到止损价的亏损（USDT）：
// 亏损 = |张数| × quanto_multiplier × |入场价 − 止损价|；止损在盈利一侧时为 0。
func worstCaseLossAtStop(spec ContractSpec, side, contracts string, entry, stop *big.Rat) (*big.Rat, error) {
	size, err := parseDecimal("contracts", contracts)
	if err != nil {
		return nil, err
	}
	size.Abs(size)
	quantity := new(big.Rat).Mul(size, spec.multiplier)
	var distance *big.Rat
	if side == "LONG" {
		if stop.Cmp(entry) >= 0 {
			return new(big.Rat), nil
		}
		distance = new(big.Rat).Sub(entry, stop)
	} else {
		if stop.Cmp(entry) <= 0 {
			return new(big.Rat), nil
		}
		distance = new(big.Rat).Sub(stop, entry)
	}
	return new(big.Rat).Mul(quantity, distance), nil
}

// capNotionalForWorstCaseLoss 让「到止损价的亏损 ≤ 本金 × MaxLossPercent%」在最坏成交价下仍成立。
// 超过时不再按比例缩放名义价值：亏损与张数成正比，直接按「上限 ÷ 一个最小步长的最坏亏损」
// 算出上限内最多能开几个步长，按这个张数下单（按比例缩放取整后可能仍是原来的张数，把本可以
// 少开一两张的单误拒）。一个步长都开不了时返回错误——止损太远，这个仓位开不了。
func (t *GateTrader) capNotionalForWorstCaseLoss(spec ContractSpec, req types.ProtectedOpenRequest, side string,
	price float64, slip string, stop *big.Rat, quote SizeQuote) (SizeQuote, error) {
	entry, err := worstCaseEntryPrice(price, side, slip)
	if err != nil {
		return quote, err
	}
	loss, err := worstCaseLossAtStop(spec, side, quote.Contracts, entry, stop)
	if err != nil {
		return quote, err
	}
	principal, err := decimalFromFloat("account principal", req.Principal)
	if err != nil {
		return quote, err
	}
	percent, err := decimalFromFloat("max loss percent", req.MaxLossPercent)
	if err != nil {
		return quote, err
	}
	limit := new(big.Rat).Mul(principal, new(big.Rat).Quo(percent, big.NewRat(100, 1)))
	if loss.Cmp(limit) <= 0 {
		return quote, nil
	}

	stepContracts, err := spec.contracts(big.NewInt(1))
	if err != nil {
		return quote, err
	}
	lossPerStep, err := worstCaseLossAtStop(spec, side, stepContracts, entry, stop)
	if err != nil {
		return quote, err
	}
	if lossPerStep.Sign() <= 0 {
		return quote, fmt.Errorf("loss at stop %.6f USDT exceeds the %.6f USDT cap but one size step has no loss at stop",
			ratFloat(loss), ratFloat(limit))
	}
	steps := floorDiv(limit, lossPerStep)
	if steps.Sign() <= 0 {
		return quote, fmt.Errorf(
			"stop loss %v is too far for the %.2f%% principal loss cap: one size step would lose %.6f USDT at stop, above the %.6f USDT cap (notional %.4f USDT)",
			ratFloat(stop), req.MaxLossPercent, ratFloat(lossPerStep), ratFloat(limit), req.NotionalUSD)
	}
	unitValue, err := spec.unitValue(price)
	if err != nil {
		return quote, err
	}
	adjustedQuote, err := spec.sizeForSteps(unitValue, steps)
	if err != nil {
		return quote, err
	}
	if !adjustedQuote.Orderable() {
		return quote, fmt.Errorf("capped size is not orderable for %s: %s", req.Symbol, adjustedQuote.Skip)
	}
	// 步数由精确有理数算出，亏损必然在上限内；仍超过说明换算有误，宁可拒绝
	recheck, err := worstCaseLossAtStop(spec, side, adjustedQuote.Contracts, entry, stop)
	if err != nil {
		return quote, err
	}
	if recheck.Cmp(limit) > 0 {
		return quote, fmt.Errorf("loss at stop %.6f USDT exceeds the %.6f USDT cap after capping to %s contracts",
			ratFloat(recheck), ratFloat(limit), adjustedQuote.Contracts)
	}
	logger.Infof("  [Gate] Notional reduced %.4f -> %.4f USDT (%s contracts): worst-case loss at stop %.6f exceeded the %.2f%% cap %.6f USDT (price %v, slip %s)",
		req.NotionalUSD, adjustedQuote.Notional, adjustedQuote.Contracts, ratFloat(loss), req.MaxLossPercent, ratFloat(limit), price, slipDisplay(slip))
	return adjustedQuote, nil
}

// signedContracts 张数的带符号写法：多头为正、空头为负
func signedContracts(contracts, side string) (string, error) {
	if side == "SHORT" {
		return negateDecimal(contracts)
	}
	return contracts, nil
}
