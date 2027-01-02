package trader

import (
	"fmt"
	"math"
	"nofx/canonical"
	"nofx/kernel"
	"nofx/store"
	"nofx/trader/types"
	"strconv"
	"strings"
	"time"
)

// estimatedTakerFeeRate 是 Gate 永续 taker 费率 0.05% 的估算值（调查 16 笔 fee 实测 ~0.05%/边）。
// 只用于“尚未成交的平仓费”估算展示，实际费用以真实 fills 为准（Item #31 / A2）。
const estimatedTakerFeeRate = 0.0005

// positionProtectionSnapshot 是本进程最近一次从交易所实际回读到的有效保护快照（R5 / T2）。
// 页面只展示这份带采集时刻与过期阈值的只读快照，API 请求不再额外访问交易所。
type positionProtectionSnapshot struct {
	StopLoss                   float64
	TakeProfit                 float64
	StopLossOrderID            string
	TakeProfitOrderID          string
	StopLossStatus             string
	TakeProfitStatus           string
	Status                     types.ProtectionStatus
	CoverageValid              bool
	Reason                     string
	CapturedAtMs               int64
	StaleAfterMs               int64
	PositionQuantity           float64
	StopLossCoveredQuantity    float64
	TakeProfitCoveredQuantity  float64
	ObservedStopLossPrice      float64
	ObservedTakeProfitPrice    float64
	ObservedStopLossQuantity   float64
	ObservedTakeProfitQuantity float64
	Issues                     []types.ProtectionIssue
}

func (at *AutoTrader) setPositionFirstSeen(key string, ms int64) {
	at.positionFirstSeenMutex.Lock()
	if at.positionFirstSeenTime == nil {
		at.positionFirstSeenTime = make(map[string]int64)
	}
	at.positionFirstSeenTime[key] = ms
	at.positionFirstSeenMutex.Unlock()
}

func (at *AutoTrader) getPositionFirstSeen(key string) (int64, bool) {
	at.positionFirstSeenMutex.RLock()
	defer at.positionFirstSeenMutex.RUnlock()
	value, ok := at.positionFirstSeenTime[key]
	return value, ok
}

func (at *AutoTrader) setPositionProtectionSnapshot(key string, snap positionProtectionSnapshot) {
	at.protectionSnapshotMutex.Lock()
	if at.protectionSnapshots == nil {
		at.protectionSnapshots = make(map[string]positionProtectionSnapshot)
	}
	if prev, exists := at.protectionSnapshots[key]; exists && snap.CapturedAtMs > 0 && prev.CapturedAtMs > snap.CapturedAtMs {
		at.protectionSnapshotMutex.Unlock()
		return
	}
	at.protectionSnapshots[key] = snap
	at.protectionSnapshotMutex.Unlock()
}

func (s positionProtectionSnapshot) withProtection(p types.PositionProtection) positionProtectionSnapshot {
	s.PositionQuantity = p.PositionQuantity
	s.StopLossCoveredQuantity = p.StopLossCoveredQuantity
	s.TakeProfitCoveredQuantity = p.TakeProfitCoveredQuantity
	s.ObservedStopLossPrice = p.ObservedStopLossPrice
	s.ObservedTakeProfitPrice = p.ObservedTakeProfitPrice
	s.ObservedStopLossQuantity = p.ObservedStopLossQuantity
	s.ObservedTakeProfitQuantity = p.ObservedTakeProfitQuantity
	s.Issues = p.Issues
	return s
}

func (at *AutoTrader) positionProtectionSnapshot(key string) (positionProtectionSnapshot, bool) {
	at.protectionSnapshotMutex.RLock()
	defer at.protectionSnapshotMutex.RUnlock()
	snap, ok := at.protectionSnapshots[key]
	return snap, ok
}

// EffectiveProtectionSnapshots returns a copy of in-memory effective protection
// snapshots without issuing any exchange REST requests.
func (at *AutoTrader) EffectiveProtectionSnapshots() map[string]types.EffectiveProtectionSnapshot {
	if at == nil {
		return map[string]types.EffectiveProtectionSnapshot{}
	}
	at.protectionSnapshotMutex.RLock()
	defer at.protectionSnapshotMutex.RUnlock()

	out := make(map[string]types.EffectiveProtectionSnapshot, len(at.protectionSnapshots))
	for key, snap := range at.protectionSnapshots {
		rawSymbol := key
		rawSide := ""
		if idx := strings.LastIndex(key, "_"); idx > 0 && idx+1 < len(key) {
			rawSymbol = key[:idx]
			rawSide = key[idx+1:]
		}
		symbol := canonical.Symbol(rawSymbol)
		side := strings.ToLower(strings.TrimSpace(rawSide))
		mapKey := key
		if symbol != "" && side != "" {
			mapKey = symbol + "_" + side
		}
		if prev, exists := out[mapKey]; exists && prev.CapturedAtMs > snap.CapturedAtMs {
			continue
		}
		staleAfterMs := snap.StaleAfterMs
		if staleAfterMs <= 0 {
			staleAfterMs = types.DefaultProtectionStaleAfterMs
		}
		status := snap.Status
		if status == "" {
			status = types.ProtectionStatusNotCaptured
		}
		out[mapKey] = types.EffectiveProtectionSnapshot{
			Symbol:                     symbol,
			Side:                       side,
			StopLoss:                   snap.StopLoss,
			TakeProfit:                 snap.TakeProfit,
			StopLossOrderID:            snap.StopLossOrderID,
			TakeProfitOrderID:          snap.TakeProfitOrderID,
			StopLossStatus:             snap.StopLossStatus,
			TakeProfitStatus:           snap.TakeProfitStatus,
			Status:                     status,
			CoverageValid:              snap.CoverageValid,
			Reason:                     snap.Reason,
			CapturedAtMs:               snap.CapturedAtMs,
			StaleAfterMs:               staleAfterMs,
			PositionQuantity:           snap.PositionQuantity,
			StopLossCoveredQuantity:    snap.StopLossCoveredQuantity,
			TakeProfitCoveredQuantity:  snap.TakeProfitCoveredQuantity,
			ObservedStopLossPrice:      snap.ObservedStopLossPrice,
			ObservedTakeProfitPrice:    snap.ObservedTakeProfitPrice,
			ObservedStopLossQuantity:   snap.ObservedStopLossQuantity,
			ObservedTakeProfitQuantity: snap.ObservedTakeProfitQuantity,
			Issues:                     snap.Issues,
		}
	}
	return out
}

// prunePositionState 清理已平仓仓位的进程内状态（首见时间与保护快照），只在循环的
// currentPositionKeys 快照上执行，避免 API 读到的首见/保护状态串到下一次生命周期。
func (at *AutoTrader) prunePositionState(currentPositionKeys map[string]bool) {
	splitCacheKey := func(key string) (string, string, bool) {
		idx := strings.LastIndex(key, "_")
		if idx <= 0 || idx+1 >= len(key) {
			return "", "", false
		}
		return key[:idx], key[idx+1:], true
	}
	normalizedOpen := make(map[string]bool, len(currentPositionKeys))
	openSymbols := make(map[string]bool, len(currentPositionKeys))
	for key, ok := range currentPositionKeys {
		if !ok {
			continue
		}
		if sym, side, valid := splitCacheKey(key); valid {
			normalizedOpen[ownPositionKey(sym, side)] = true
			openSymbols[positionSymbolKey(sym)] = true
		}
	}
	isKeyOpen := func(key string) bool {
		if currentPositionKeys[key] {
			return true
		}
		if sym, side, valid := splitCacheKey(key); valid {
			return normalizedOpen[ownPositionKey(sym, side)]
		}
		return false
	}

	closedSymbols := make([]string, 0)
	seenClosed := make(map[string]bool)
	recordClosed := func(key string) {
		sym, _, valid := splitCacheKey(key)
		if !valid {
			return
		}
		normSym := positionSymbolKey(sym)
		if openSymbols[normSym] || seenClosed[normSym] {
			return
		}
		seenClosed[normSym] = true
		closedSymbols = append(closedSymbols, sym)
	}
	at.positionFirstSeenMutex.Lock()
	for key := range at.positionFirstSeenTime {
		if !isKeyOpen(key) {
			delete(at.positionFirstSeenTime, key)
			recordClosed(key)
		}
	}
	at.positionFirstSeenMutex.Unlock()
	at.protectionSnapshotMutex.Lock()
	for key := range at.protectionSnapshots {
		if !isKeyOpen(key) {
			delete(at.protectionSnapshots, key)
			recordClosed(key)
		}
	}
	at.protectionSnapshotMutex.Unlock()

	if at.store != nil && len(closedSymbols) > 0 {
		nowMs := time.Now().UTC().UnixMilli()
		for _, sym := range closedSymbols {
			if _, err := at.store.TraderMemory().InvalidateSymbol(at.id, sym, store.MemoryStatusClosed, nowMs); err != nil {
				at.logWarnf("⚠️ Failed to invalidate trader memory for externally closed %s: %v", sym, err)
			}
		}
	}
}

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
		firstObserved, _ := at.getPositionFirstSeen(posKey)
		if dbPos != nil {
			excludeID = dbPos.ID
			entryOrderID = dbPos.EntryOrderID
		}
		// 生命周期下界：本仓位之前最近一次已结束仓位的退出时刻，防止把上一笔
		// 仓位的开仓成交当成本仓位入场（position 8 取到 position 7 的成交）。
		// 锚点必须是本仓位自己的生命周期起点（已平仓记录用自身 exit_time，活动
		// 记录用 created_at/首见时刻），不能传 now：历史/回放仓位在其后再有其它
		// 生命周期结束时，now 会排除本仓位自己的成交并返回 0（Item #31 / C2.1，R1）。
		anchorMs := positionLifecycleAnchorMs(dbPos, firstObserved, nowMs)
		lowerBound := at.store.Position().PositionLifecycleLowerBound(at.id, symbol, excludeID, anchorMs)
		// 上界同样限制在当前生命周期内：已平仓记录用自身 exit_time，禁止把之后
		// 生命周期（position 9–14）的开仓成交当作本仓位入场。
		upperMs := nowMs
		if dbPos != nil && dbPos.ExitTime > 0 {
			upperMs = dbPos.ExitTime
		}
		if earliest, err := at.store.Position().GetEarliestEntryFillTime(at.id, symbol, side, entryOrderID, lowerBound, upperMs); err == nil && earliest > 0 {
			return earliest, "entry_fill"
		}
	}
	if created, ok := exchangePos["createdTime"].(int64); ok && created > 0 {
		return created, "exchange"
	}
	if _, exists := at.getPositionFirstSeen(posKey); !exists {
		at.setPositionFirstSeen(posKey, time.Now().UnixMilli())
	}
	firstSeen, _ := at.getPositionFirstSeen(posKey)
	return firstSeen, "first_observed"
}

// positionLifecycleAnchorMs 返回当前仓位的生命周期锚点（Unix ms），用于计算上一生命周期
// 的退出下界（Item #31 / C2.1，R1）：
//   - 已平仓记录（exit_time > 0）：自身 exit_time。同一 symbol 的生命周期不重叠，其它
//     生命周期中退出 <= 本仓位退出的一定在本仓位之前；不能用 created_at（历史导入记录
//     的创建时刻可能晚于后续生命周期）。
//   - 活动记录：created_at（记录创建/最后同步时刻，晚于本仓位开仓且早于下一生命周期）。
//   - 无 DB 记录：本进程首次观察时刻；仍没有则 now（活动仓位的上一生命周期必然已结束）。
//
// 只有确实不知道本仓位任何时间锚点时才返回 0，交给调用方按无下界处理。
func positionLifecycleAnchorMs(dbPos *store.TraderPosition, firstObservedMs, nowMs int64) int64 {
	if dbPos != nil {
		if dbPos.ExitTime > 0 {
			return dbPos.ExitTime
		}
		if dbPos.CreatedAt > 0 {
			return dbPos.CreatedAt
		}
	}
	if firstObservedMs > 0 {
		return firstObservedMs
	}
	if nowMs > 0 {
		return nowMs
	}
	return time.Now().UTC().UnixMilli()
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
	if info.ProtectionStatus == "" ||
		info.ProtectionStatus == string(types.ProtectionStatusUnreadable) ||
		info.ProtectionStatus == string(types.ProtectionStatusNotCaptured) {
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
