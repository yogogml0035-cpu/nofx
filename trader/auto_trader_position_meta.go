package trader

import (
	"fmt"
	"math"
	"nofx/kernel"
	"nofx/store"
	"strconv"
	"strings"
	"time"
)

// estimatedTakerFeeRate 是 Gate 永续 taker 费率 0.05% 的估算值（调查 16 笔 fee 实测 ~0.05%/边）。
// 只用于“尚未成交的平仓费”估算展示，实际费用以真实 fills 为准（Item #31 / A2）。
const estimatedTakerFeeRate = 0.0005

// recentBasisRef 把最近已平仓交易的原依据入口格式化为可追溯文本。
func recentBasisRef(openDecisionID int64) string {
	if openDecisionID > 0 {
		return fmt.Sprintf("decision #%d", openDecisionID)
	}
	return "unavailable"
}

// resolvePositionEntryTime 按真实来源决定持仓入场时间（Item #31 / A1）：
//  1. 数据库仓位记录的 entry_time（同步层按真实成交时间写入）；
//  2. 该仓位最早一笔开仓成交的时间（仓位记录缺失/未落库时）；
//  3. 交易所持仓的 createdTime（适配器提供时）；
//  4. 首次观察时间——只有确实取不到时才用，并标注 first_observed，不冒充入场时间。
func (at *AutoTrader) resolvePositionEntryTime(dbPos *store.TraderPosition, exchangePos map[string]interface{}, posKey string) (int64, string) {
	if dbPos != nil && dbPos.EntryTime > 0 {
		// 来源标签必须沿用记录里的真实来源（迁移回填 db_position / entry_fill），
		// 不能把所有有 entry_time 的仓位一律标成 db_position（Item #31 / A1，H4）。
		source := strings.TrimSpace(dbPos.EntryTimeSource)
		if source == "" {
			source = "db_position"
		}
		return dbPos.EntryTime, source
	}
	if at.store != nil {
		symbol, _ := exchangePos["symbol"].(string)
		side, _ := exchangePos["side"].(string)
		nowMs := time.Now().UTC().UnixMilli()
		excludeID := int64(0)
		entryOrderID := ""
		if dbPos != nil {
			excludeID = dbPos.ID
			entryOrderID = dbPos.EntryOrderID
		}
		// 生命周期下界：本仓位之前最近一次已结束仓位的退出时刻，防止把上一笔
		// 仓位的开仓成交当成本仓位入场（position 8 取到 position 7 的成交）。
		lowerBound := at.store.Position().PositionLifecycleLowerBound(at.id, symbol, excludeID, nowMs)
		if earliest, err := at.store.Position().GetEarliestEntryFillTime(at.id, symbol, side, entryOrderID, lowerBound, nowMs); err == nil && earliest > 0 {
			return earliest, "entry_fill"
		}
	}
	if created, ok := exchangePos["createdTime"].(int64); ok && created > 0 {
		return created, "exchange"
	}
	if _, exists := at.positionFirstSeenTime[posKey]; !exists {
		at.positionFirstSeenTime[posKey] = time.Now().UnixMilli()
	}
	return at.positionFirstSeenTime[posKey], "first_observed"
}

// applyPositionMetadata 把仓位记录里的 A2/A3/A5 字段带进下一轮 prompt：
// 已付费用、入场依据、失效条件、开仓决策 ID、最近一次保护动作结果与后续变化。
func (at *AutoTrader) applyPositionMetadata(info *kernel.PositionInfo, dbPos *store.TraderPosition) {
	if dbPos == nil {
		return
	}
	info.EntryFee = dbPos.EntryFee
	info.ExitFee = dbPos.ExitFee
	info.FundingFee = dbPos.FundingFee
	info.FeesKnown = dbPos.FeeSource == "fills" || dbPos.EntryFee != 0 || dbPos.ExitFee != 0
	if dbPos.EntryOrderID != "" {
		info.EntryOrderID = dbPos.EntryOrderID
	}
	info.OriginalReason = dbPos.EntryReason
	info.Invalidation = dbPos.Invalidation
	info.EntryStructure = dbPos.EntryStructure
	info.OpenDecisionID = dbPos.OpenDecisionID
	if info.OriginalReason == "" && at.store != nil {
		// 开仓决策保存先于 OrderSync 落库时，仓位行可能还没被回填：从决策记录读原依据。
		if decisionID, reasoning, invalidation, ok := at.store.Decision().FindOpenDecisionContext(at.id, dbPos.Symbol, dbPos.EntryTime); ok {
			if info.OpenDecisionID == 0 {
				info.OpenDecisionID = decisionID
			}
			info.OriginalReason = reasoning
			if info.Invalidation == "" {
				info.Invalidation = invalidation
			}
		}
	}
	info.LastProtectionResult = dbPos.LastProtectionResult
	info.ProtectionUpdatedAt = dbPos.ProtectionUpdatedAt
	if dbPos.EntryQuantity > 0 && dbPos.Quantity < dbPos.EntryQuantity {
		reduced := dbPos.EntryQuantity - dbPos.Quantity
		pct := reduced / dbPos.EntryQuantity * 100
		info.SubsequentChanges = fmt.Sprintf("reduced %.2f%% (closed %.8f of %.8f, remaining %.8f)",
			pct, reduced, dbPos.EntryQuantity, dbPos.Quantity)
	}
}

// positionCacheKey 是峰值盈亏与首次观察时间的进程内缓存键：沿用交易所持仓的原始符号
// 与小写方向（BTC_USDT_long），与历史写入保持一致；查询与比较才使用 canonical 归一化。
func positionCacheKey(symbol, side string) string {
	return strings.ToUpper(strings.TrimSpace(symbol)) + "_" + strings.ToLower(strings.TrimSpace(side))
}

// protectionSummaryField 读取保护结果摘要里的 key=value 字段（运行时写入的格式）。
func protectionSummaryField(summary, key string) string {
	for _, field := range strings.Fields(summary) {
		if strings.HasPrefix(field, key+"=") {
			return strings.TrimPrefix(field, key+"=")
		}
	}
	return ""
}

func protectionSummaryFloat(summary, key string) float64 {
	value, err := strconv.ParseFloat(protectionSummaryField(summary, key), 64)
	if err != nil {
		return 0
	}
	return value
}

func pricesEqual(a, b float64) bool {
	return math.Abs(a-b) <= 1e-9*math.Max(1, math.Abs(b))
}

// convergePendingProtection 把上一轮“状态待确认”的保护动作按本轮真实回读结算（Item #31 / A4，H8）：
//   - 本轮同侧有效保护已等于请求价 -> applied；
//   - 仍是旧有效价 -> rejected（旧保护保留）；
//   - 两者都不是（例如被交易所改成别的价） -> rejected 并记录实际有效价；
//   - 本轮保护不可读（读取失败） -> 保持 pending，等下一轮再结算。
//
// 结算结果写回仓位记录，并进入本轮 prompt 的「上次保护更新」。
func (at *AutoTrader) convergePendingProtection(info *kernel.PositionInfo, dbPos *store.TraderPosition) {
	if at.store == nil || info == nil || dbPos == nil {
		return
	}
	summary := dbPos.LastProtectionResult
	if protectionSummaryField(summary, "status") != "pending" {
		return
	}
	kind := protectionSummaryField(summary, "kind")
	requested := protectionSummaryFloat(summary, "requested_price")
	oldPrice := protectionSummaryFloat(summary, "old_effective")
	if requested <= 0 || (kind != "stop_loss" && kind != "take_profit") {
		return
	}
	effective := info.StopLoss
	effectiveID := info.StopLossOrderID
	if kind == "take_profit" {
		effective = info.TakeProfit
		effectiveID = info.TakeProfitOrderID
	}
	if effective <= 0 && !info.ProtectionConfirmed {
		// 读不到保护：不能凭猜测结算，保留 pending 并记录本轮查询时刻之外的原文。
		return
	}
	status := "rejected"
	errorText := fmt.Sprintf("requested price %v was not the effective %s on next-cycle re-read; effective=%v",
		requested, kind, effective)
	switch {
	case effective > 0 && pricesEqual(effective, requested):
		status = "applied"
		errorText = ""
	case oldPrice > 0 && pricesEqual(effective, oldPrice):
		errorText = fmt.Sprintf("requested price %v was not applied; old effective %v remains", requested, oldPrice)
	case effective <= 0:
		errorText = fmt.Sprintf("requested price %v was not applied; no open %s protection remains", requested, kind)
	}
	atMs := time.Now().UTC().UnixMilli()
	settled := fmt.Sprintf(
		"status=%s kind=%s requested_price=%v result=confirmed effective_id=%s old_effective=%v new_effective=%v confirm_source=next_cycle_readback at=%s",
		status, kind, requested, effectiveID, oldPrice, effective, time.UnixMilli(atMs).UTC().Format(time.RFC3339))
	if errorText != "" {
		settled += " error=" + errorText
	}
	settled += "; settled_from_pending"
	if err := at.store.Position().UpdatePositionProtectionResultByID(dbPos.ID, settled, atMs); err != nil {
		at.logWarnf("⚠️ Failed to settle pending protection result: %v", err)
	}
	info.LastProtectionResult = settled
	info.ProtectionUpdatedAt = atMs
}

// persistDecisionAttribution 在决策记录保存后把本轮动作绑定到真实仓位生命周期（Item #31 / A5）：
//   - 开仓成功：写入决策 ID、原依据（模型 reasoning 或本轮思维链摘要）、失效条件与结构快照；
//   - 平仓成功：写入平仓决策 ID 与退出来源 model。
//
// 历史快照不改写，后续变化通过新的动作记录累加。
func (at *AutoTrader) persistDecisionAttribution(record *store.DecisionRecord, ctx *kernel.Context) {
	if at.store == nil || record == nil || record.ID == 0 {
		return
	}
	reasonFallback := cotExcerpt(record.CoTTrace)
	for _, action := range record.Decisions {
		if !action.Success {
			continue
		}
		switch {
		case strings.HasPrefix(action.Action, "open_"):
			reason := strings.TrimSpace(action.Reasoning)
			if reason == "" {
				reason = reasonFallback
			}
			invalidation := strings.TrimSpace(action.Invalidation)
			if invalidation == "" && action.StopLoss > 0 {
				invalidation = fmt.Sprintf("price reaches the protective stop at %s", strconv.FormatFloat(action.StopLoss, 'f', -1, 64))
			}
			structure := structureSnapshot(ctx, action.Symbol)
			if err := at.store.Position().UpdateOpenPositionEntryContext(
				at.id, action.Symbol, decisionSide(action.Action), record.ID, reason, invalidation, structure); err != nil {
				at.logWarnf("⚠️ Failed to persist entry context for %s: %v", action.Symbol, err)
			}
			if action.Leverage > 0 {
				if err := at.store.Position().UpdateOpenPositionLeverage(
					at.id, action.Symbol, decisionSide(action.Action), action.Leverage); err != nil {
					at.logWarnf("⚠️ Failed to persist leverage for %s: %v", action.Symbol, err)
				}
			}
		case action.Action == "close_long" || action.Action == "close_short":
			side := "long"
			if action.Action == "close_short" {
				side = "short"
			}
			if err := at.store.Position().UpdateOpenPositionCloseDecision(
				at.id, action.Symbol, side, record.ID, "model"); err != nil {
				at.logWarnf("⚠️ Failed to persist close decision for %s: %v", action.Symbol, err)
			}
		}
	}
}

// cotExcerpt 截取思维链摘要作为原依据的回退（原文仍保存在决策记录里可追溯）。
func cotExcerpt(cot string) string {
	cot = strings.TrimSpace(cot)
	if cot == "" {
		return ""
	}
	const maxRunes = 600
	runes := []rune(cot)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return cot
}

// structureSnapshot 记录开仓时刻每个周期最后一根已收线 K 线的时间与状态（Item #31 / A5/A6）。
// 只使用当时快照（ctx.MarketDataMap），不做事后 K 线。
func structureSnapshot(ctx *kernel.Context, symbol string) string {
	if ctx == nil {
		return ""
	}
	data := ctx.MarketDataMap[symbol]
	if data == nil {
		for key, value := range ctx.MarketDataMap {
			if positionSymbolKey(key) == positionSymbolKey(symbol) {
				data = value
				break
			}
		}
	}
	if data == nil {
		return ""
	}
	order := []string{"10s", "1m", "5m", "15m", "30m", "1h", "4h", "8h", "1d", "7d", "1w", "30d"}
	parts := make([]string, 0, len(data.TimeframeData))
	for _, tf := range order {
		series, ok := data.TimeframeData[tf]
		if !ok || series == nil {
			continue
		}
		state := series.LastBarStatus
		if state == "" {
			state = "unknown"
		}
		part := fmt.Sprintf("%s %s", strings.ToUpper(tf), state)
		if series.LastClosedBarTime > 0 {
			part += fmt.Sprintf(" (last closed %s UTC)", time.UnixMilli(series.LastClosedBarTime).UTC().Format("2006-01-02 15:04"))
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}
