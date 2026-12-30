package trader

import (
	"context"
	"encoding/json"
	"fmt"
	"nofx/harness"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/mcp"
	"nofx/store"
	"nofx/trader/types"
	"strings"
	"time"
)

// 测试缝：决策入口与决策记录的保存钩子（runCycle 的接线用例替换它们，不调用真实模型、不写库）
var (
	requestFullDecision = func(at *AutoTrader, ctx *kernel.Context, client mcp.AIClient, engine *kernel.StrategyEngine, variant string) (*kernel.FullDecision, error) {
		return kernel.RunDecisionHarnessWithLoop(ctx, client, engine, variant, kernel.DefaultHarnessBudget(), at.decisionLoop())
	}
	decisionSavedHook func(at *AutoTrader, record *store.DecisionRecord)
)

func (at *AutoTrader) runCycle() error {
	return at.runCycleWithReason("scheduled")
}

// revalidateHarnessDecision rejects a proposal that is late, belongs to
// another cycle or arrives after the trader stopped. It runs before any
// decision reaches execution; the send edge re-checks the account epoch and
// the lifecycle revision again.
func (at *AutoTrader) revalidateHarnessDecision(decision *kernel.FullDecision) string {
	if at == nil || decision == nil {
		return ""
	}
	summary := decision.HarnessSummary
	if summary == nil {
		return ""
	}
	if summary.CycleKey != "" {
		want := harness.TraderTaskID(at.id, at.RunBatchID(), at.cycleNumber+1)
		if summary.CycleKey != want {
			return fmt.Sprintf("proposal belongs to cycle %s, not %s", summary.CycleKey, want)
		}
	}
	if !summary.TaskDeadline.IsZero() {
		if !summary.TaskCompletedAt.IsZero() && summary.TaskCompletedAt.After(summary.TaskDeadline) {
			return "proposal completed after the cycle deadline"
		}
		if summary.TaskCompletedAt.IsZero() && time.Now().After(summary.TaskDeadline) {
			return "proposal arrived after the cycle deadline"
		}
	}
	at.isRunningMutex.RLock()
	running := at.isRunning
	at.isRunningMutex.RUnlock()
	if !running {
		return "trader is stopped"
	}
	return ""
}

func (at *AutoTrader) runCycleWithReason(triggerReason string) error {
	at.cycleMu.Lock()
	at.cycleInFlight.Store(true)
	at.beginCycleEvidence()
	defer func() {
		at.cycleInFlight.Store(false)
		at.cycleMu.Unlock()
	}()

	at.statusMu.Lock()
	at.callCount++
	count := at.callCount
	at.statusMu.Unlock()

	logger.Info("\n" + strings.Repeat("=", 70) + "\n")
	logger.Infof("⏰ %s - AI decision cycle #%d", time.Now().Format("2006-01-02 15:04:05"), count)
	logger.Info(strings.Repeat("=", 70))

	// 0. Check if trader is stopped (early exit to prevent trades after Stop() is called)
	at.isRunningMutex.RLock()
	running := at.isRunning
	at.isRunningMutex.RUnlock()
	if !running {
		at.logInfof("⏹ Trader is stopped, aborting cycle #%d", count)
		at.noteRejectedDecisions(nil)
		return nil
	}

	// Create decision record
	record := &store.DecisionRecord{
		ExecutionLog: []string{},
		Success:      true,
	}
	at.setCycleOpenBlockReason("")

	// 1. Check if trading needs to be stopped
	if time.Now().Before(at.stopUntil) {
		remaining := at.stopUntil.Sub(time.Now())
		at.logWarnf("⏸ Risk control: Trading paused, remaining %.0f minutes", remaining.Minutes())
		record.Success = false
		record.ErrorMessage = fmt.Sprintf("Risk control paused, remaining %.0f minutes", remaining.Minutes())
		if err := at.saveDecision(record); err != nil {
			at.logWarnf("⚠ Failed to save decision record: %v", err)
		}
		at.noteRejectedDecisions(nil)
		return nil
	}

	// 2. Reset daily P&L (reset every day)
	at.statusMu.RLock()
	lastResetTime := at.lastResetTime
	at.statusMu.RUnlock()
	if time.Since(lastResetTime) > 24*time.Hour {
		at.statusMu.Lock()
		at.dailyPnL = 0
		at.lastResetTime = time.Now()
		at.statusMu.Unlock()
		logger.Info("📅 Daily P&L reset")
	}

	// 4. Collect trading context
	ctx, err := at.buildTradingContext()
	if err != nil {
		at.logErrorf("failed to build trading context: %v", err)
		record.Success = false
		record.ErrorMessage = fmt.Sprintf("Failed to build trading context: %v", err)
		if saveErr := at.saveDecision(record); saveErr != nil {
			at.logWarnf("⚠ Failed to save decision record: %v", saveErr)
		}
		at.noteRejectedDecisions(nil)
		return fmt.Errorf("failed to build trading context: %w", err)
	}
	if strings.TrimSpace(triggerReason) != "" {
		ctx.TriggerReason = triggerReason
	}
	// Before any model call the round's market reference is provably not sent;
	// the call site below replaces this with the status it proves.
	at.stampMarketReferenceAudit(record, ctx, nil, at.marketReferenceSelection(), nil)

	// Save equity snapshot independently (decoupled from AI decision, used for drawing profit curve)
	// NOTE: Must be called BEFORE candidate coins check to ensure equity is always recorded
	at.saveEquitySnapshot(ctx)

	// 保护不变量（每轮）：本 trader 的持仓在交易所上确认没有止损 → 立即平仓。
	// 只处理确定性的「读到了条件单列表且止损不在」；读不到保护时不据此平仓（见 enforceProtectionInvariant）。
	remaining, closed, failures := at.enforceProtectionInvariant(ctx.Positions)
	if closed > 0 {
		record.ExecutionLog = append(record.ExecutionLog, fmt.Sprintf(
			"PROTECTION LOST: %d position(s) had no stop loss on the exchange and were closed immediately", closed))
		ctx.Positions = remaining
		ctx.Account.PositionCount = len(remaining)
	}
	if len(failures) > 0 {
		// 平不掉或读不到保护的仓位仍留在 ctx.Positions 里交给模型；本轮禁止开仓，其余动作照常
		at.setCycleOpenBlockReason("a position's protection could not be confirmed or restored")
		for _, failure := range failures {
			at.logErrorf("🚨 %v", failure)
			record.ExecutionLog = append(record.ExecutionLog, "PROTECTION LOST: "+failure.Error())
		}
	}

	// 静态币池为空但仍有持仓时，把持仓合约补进本轮候选：模型仍需要拿到行情来管理仓位
	//（平仓、改保护），不能因为「没有可开仓的候选」整轮跳过。
	if len(ctx.CandidateCoins) == 0 && len(ctx.Positions) > 0 {
		seen := make(map[string]bool, len(ctx.Positions))
		for _, position := range ctx.Positions {
			key := positionSymbolKey(position.Symbol)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			ctx.CandidateCoins = append(ctx.CandidateCoins, kernel.CandidateCoin{
				Symbol:  position.Symbol,
				Sources: []string{"position"},
			})
		}
		at.logInfof("ℹ️ No static candidates; %d held position(s) added as candidates for position management", len(ctx.CandidateCoins))
	}

	// If no candidate coins available, log but do not error
	if len(ctx.CandidateCoins) == 0 {
		at.logInfof("ℹ️ No candidate coins available, skipping this cycle")
		record.Success = true // Not an error, just no candidate coins
		record.ExecutionLog = append(record.ExecutionLog, "No candidate coins available, cycle skipped")
		record.AccountState = store.AccountSnapshot{
			TotalBalance:          ctx.Account.TotalEquity,
			AvailableBalance:      ctx.Account.AvailableBalance,
			TotalUnrealizedProfit: ctx.Account.UnrealizedPnL,
			PositionCount:         ctx.Account.PositionCount,
			InitialBalance:        at.initialBalance,
		}
		if err := at.saveDecision(record); err != nil {
			at.logWarnf("⚠ Failed to save decision record: %v", err)
		}
		at.noteRejectedDecisions(nil)
		return nil
	}

	logger.Info(strings.Repeat("=", 70))
	for _, coin := range ctx.CandidateCoins {
		record.CandidateCoins = append(record.CandidateCoins, coin.Symbol)
	}

	at.logInfof("📊 Account equity: %.2f USDT | Available: %.2f USDT | Positions: %d",
		ctx.Account.TotalEquity, ctx.Account.AvailableBalance, ctx.Account.PositionCount)

	// 5. Use strategy engine to call AI for decision
	at.logInfof("🤖 Requesting AI analysis and decision... [Strategy Engine]")
	aiDecision, err := requestFullDecision(at, ctx, at.currentAIClient(), at.strategyEngine, "balanced")
	if aiDecision != nil && aiDecision.PromptInputTokens > 0 {
		at.RecordPromptBudget(aiDecision.PromptInputTokens, aiDecision.PromptOutputBudget)
	}
	// The round's market reference audit: the frozen summary with the request
	// status this call proves (AC-10/AC-11).
	at.stampMarketReferenceAudit(record, ctx, aiDecision, at.marketReferenceSelection(), err)

	if aiDecision != nil && aiDecision.SkippedReason != "" {
		at.logWarnf("⏭️ AI decision skipped: %s", aiDecision.SkippedReason)
		record.Success = true
		record.ExecutionLog = append(record.ExecutionLog, "AI call skipped: "+aiDecision.SkippedReason)
		if saveErr := at.saveDecision(record); saveErr != nil {
			at.logWarnf("⚠ Failed to save decision record: %v", saveErr)
		} else {
			at.ackHarnessSummary(record.HarnessSummary)
		}
		at.noteRejectedDecisions(nil)
		return nil
	}

	if aiDecision != nil {
		// 被校验丢弃的决策必须进决策记录（助手诊断的证据优先级：决策记录 > 日志）；
		// 没有被拒决策的轮次要把「连续被拒」计数归零，所以无条件调用
		for _, rejected := range aiDecision.Rejected {
			line := fmt.Sprintf("REJECTED decision #%d (%s %s): %s", rejected.Index, rejected.Action, rejected.Symbol, rejected.Reason)
			record.ExecutionLog = append(record.ExecutionLog, line)
			at.logWarnf("⚠️ %s", line)
		}
		at.noteRejectedDecisions(aiDecision.Rejected)
	}

	if aiDecision != nil && aiDecision.AIRequestDurationMs > 0 {
		record.AIRequestDurationMs = aiDecision.AIRequestDurationMs
		at.logInfof("⏱️ AI call duration: %.2f seconds", float64(record.AIRequestDurationMs)/1000)
		record.ExecutionLog = append(record.ExecutionLog,
			fmt.Sprintf("AI call duration: %d ms", record.AIRequestDurationMs))
	}

	if aiDecision != nil {
		record.SystemPrompt = aiDecision.SystemPrompt // Save system prompt
		record.InputPrompt = aiDecision.UserPrompt
		record.CoTTrace = aiDecision.CoTTrace
		record.RawResponse = aiDecision.RawResponse // Save raw AI response for debugging
		record.ToolTrace = aiDecision.ToolTrace
		if aiDecision.HarnessSummary != nil {
			summaryCopy := *aiDecision.HarnessSummary
			record.HarnessSummary = &summaryCopy
		}
		if len(aiDecision.Decisions) > 0 {
			decisionJSON, _ := json.MarshalIndent(aiDecision.Decisions, "", "  ")
			record.DecisionJSON = string(decisionJSON)
		}
	}

	if err != nil {
		at.statusMu.Lock()
		at.consecutiveAIFailures++
		failures := at.consecutiveAIFailures
		activated := false
		if failures >= 3 && !at.safeMode {
			at.safeMode = true
			at.safeModeReason = fmt.Sprintf("AI failed %d consecutive times: %v", failures, err)
			activated = true
		}
		at.statusMu.Unlock()
		record.Success = false
		record.ErrorMessage = fmt.Sprintf("Failed to get AI decision: %v", err)

		// Activate safe mode after 3 consecutive failures
		if activated {
			at.logErrorf("🛡️ SAFE MODE ACTIVATED — AI failed %d times in a row. No new positions will be opened. Existing positions are protected with current stop-loss settings.", failures)
			at.logErrorf("🛡️ Reason: %v", err)
			at.logErrorf("🛡️ Action: Will keep trying AI each cycle. Safe mode auto-deactivates when AI recovers.")
		}

		// Print system prompt and AI chain of thought (output even with errors for debugging)
		if aiDecision != nil {
			logger.Info("\n" + strings.Repeat("=", 70) + "\n")
			logger.Infof("📋 System prompt (error case)")
			logger.Info(strings.Repeat("=", 70))
			logger.Info(aiDecision.SystemPrompt)
			logger.Info(strings.Repeat("=", 70))

			if aiDecision.CoTTrace != "" {
				logger.Info("\n" + strings.Repeat("-", 70) + "\n")
				logger.Info("💭 AI chain of thought analysis (error case):")
				logger.Info(strings.Repeat("-", 70))
				logger.Info(aiDecision.CoTTrace)
				logger.Info(strings.Repeat("-", 70))
			}
		}

		if saveErr := at.saveDecision(record); saveErr != nil {
			at.logWarnf("⚠ Failed to save decision record: %v", saveErr)
		} else {
			at.ackHarnessSummary(record.HarnessSummary)
			at.persistModelUsage(record, aiDecision)
			at.recordAICharge(record.ID)
		}

		// In safe mode, don't return error — keep the loop running to retry next cycle
		at.noteRejectedDecisions(nil)
		if safeMode, _ := at.IsSafeMode(); safeMode {
			at.logWarnf("🛡️ Safe mode: skipping this cycle, will retry at the next scheduled scan")
			return nil
		}

		return fmt.Errorf("failed to get AI decision: %w", err)
	}

	// AI succeeded — reset failure counter and deactivate safe mode
	at.statusMu.Lock()
	previousFailures := at.consecutiveAIFailures
	wasSafeMode := at.safeMode
	at.consecutiveAIFailures = 0
	if wasSafeMode {
		at.safeMode = false
		at.safeModeReason = ""
	}
	at.statusMu.Unlock()
	if previousFailures > 0 {
		at.logInfof("✅ AI recovered after %d consecutive failures", previousFailures)
	}
	if wasSafeMode {
		at.logInfof("🛡️ SAFE MODE DEACTIVATED — AI is working again. Resuming normal trading.")
	}

	// AC-04/AC-09: a late or stale proposal is rejected before any write, and
	// a cycle without a valid proposal records the wait reason instead of paying
	// for another model call.
	if reason := at.revalidateHarnessDecision(aiDecision); reason != "" {
		at.logWarnf("🚫 Proposal rejected before execution: %s", reason)
		record.ExecutionLog = append(record.ExecutionLog, "LATE PROPOSAL REJECTED: "+reason)
		if record.HarnessSummary != nil {
			record.HarnessSummary.DecisionKind = "wait"
			record.HarnessSummary.BudgetStopReason = reason
		}
		aiDecision.Decisions = nil
	}
	if len(aiDecision.Decisions) == 0 {
		reason := "no valid proposal"
		if record.HarnessSummary != nil && record.HarnessSummary.BudgetStopReason != "" {
			reason = record.HarnessSummary.BudgetStopReason
		}
		record.ExecutionLog = append(record.ExecutionLog, "WAIT: "+reason)
	}

	// // 5. Print system prompt
	// logger.Infof("\n" + strings.Repeat("=", 70))
	// logger.Infof("📋 System prompt [template: %s]", at.systemPromptTemplate)
	// logger.Info(strings.Repeat("=", 70))
	// logger.Info(decision.SystemPrompt)
	// logger.Infof(strings.Repeat("=", 70) + "\n")

	// 6. Print AI chain of thought
	// logger.Infof("\n" + strings.Repeat("-", 70))
	// logger.Info("💭 AI chain of thought analysis:")
	// logger.Info(strings.Repeat("-", 70))
	// logger.Info(decision.CoTTrace)
	// logger.Infof(strings.Repeat("-", 70) + "\n")

	// 7. Print AI decisions
	// logger.Infof("📋 AI decision list (%d items):\n", len(kernel.Decisions))
	// for i, d := range kernel.Decisions {
	//     logger.Infof("  [%d] %s: %s - %s", i+1, d.Symbol, d.Action, d.Reasoning)
	//     if d.Action == "open_long" || d.Action == "open_short" {
	//        logger.Infof("      Leverage: %dx | Position: %.2f USDT | Stop loss: %.4f | Take profit: %.4f",
	//           d.Leverage, d.NotionalUSD, d.StopLoss, d.TakeProfit)
	//     }
	// }
	logger.Info()
	logger.Info(strings.Repeat("-", 70))
	// 8. Sort decisions: ensure close positions first, then open positions (prevent position stacking overflow)
	logger.Info(strings.Repeat("-", 70))

	// 8. Sort decisions: ensure close positions first, then open positions (prevent position stacking overflow)
	sortedDecisions := sortDecisionsByPriority(aiDecision.Decisions)
	sortedDecisions = at.filterDecisionsToStrategyUniverseWithLog(sortedDecisions, ctx, func(line string) {
		record.ExecutionLog = append(record.ExecutionLog, line)
	})

	logger.Info("🔄 Execution order (optimized): Close positions first → Open positions later")
	for i, d := range sortedDecisions {
		logger.Infof("  [%d] %s %s", i+1, d.Symbol, d.Action)
	}
	logger.Info()

	// Check if trader is stopped before executing any decisions (prevent trades after Stop())
	at.isRunningMutex.RLock()
	running = at.isRunning
	at.isRunningMutex.RUnlock()
	if !running {
		at.logInfof("⏹ Trader stopped before decision execution, aborting cycle #%d", count)
		return nil
	}

	// Safe mode: filter out open positions, only allow close/hold
	if safeMode, _ := at.IsSafeMode(); safeMode {
		filtered := make([]kernel.Decision, 0)
		for _, d := range sortedDecisions {
			if d.Action == "open_long" || d.Action == "open_short" {
				at.logWarnf("🛡️ Safe mode: BLOCKED %s %s (no new positions allowed)", d.Action, d.Symbol)
				record.ExecutionLog = append(record.ExecutionLog,
					fmt.Sprintf("🛡️ Safe mode blocked %s %s (no new positions allowed)", d.Action, d.Symbol))
				continue
			}
			filtered = append(filtered, d)
		}
		sortedDecisions = filtered
		if len(sortedDecisions) == 0 {
			at.logInfof("🛡️ Safe mode: all decisions were open positions, nothing to execute")
		}
	}

	// Execute decisions and record results
	for _, d := range sortedDecisions {
		// Check if trader is stopped before each decision (allow immediate stop during execution)
		at.isRunningMutex.RLock()
		running = at.isRunning
		at.isRunningMutex.RUnlock()
		if !running {
			at.logInfof("⏹ Trader stopped during decision execution, aborting remaining decisions")
			break
		}

		actionRecord := store.DecisionAction{
			Action:             d.Action,
			Symbol:             d.Symbol,
			Quantity:           0,
			Leverage:           d.Leverage,
			Price:              0,
			StopLoss:           d.StopLoss,
			TakeProfit:         d.TakeProfit,
			ClosePercent:       d.ClosePercent,
			Confidence:         d.Confidence,
			Reasoning:          d.Reasoning,
			Invalidation:       d.Invalidation,
			StructureTimeframe: d.StructureTimeframe,
			StructureClosedAt:  d.StructureClosedAt,
			Timestamp:          time.Now().UTC(),
			Success:            false,
		}

		if err := at.executeDecisionWithRecord(&d, &actionRecord); err != nil {
			at.logErrorf("❌ Failed to execute decision (%s %s): %v", d.Symbol, d.Action, err)
			actionRecord.Error = err.Error()
			record.ExecutionLog = append(record.ExecutionLog, fmt.Sprintf("❌ %s %s failed: %v", d.Symbol, d.Action, err))
		} else {
			actionRecord.Success = true
			record.ExecutionLog = append(record.ExecutionLog, fmt.Sprintf("✓ %s %s succeeded", d.Symbol, d.Action))
			// Brief delay after a real exchange action; wait/hold are no-ops.
			if !decisionHasNoInstrument(d.Action) {
				time.Sleep(1 * time.Second)
			}
		}

		record.Decisions = append(record.Decisions, actionRecord)
	}

	// 整轮 success 不得在任何动作失败（尤其保护动作）时仍为 true（Item #31 / A4）；
	// 逐条结果仍保留在 Decisions 里，页面按“部分动作完成”展示。
	failedActions := 0
	for _, action := range record.Decisions {
		if !action.Success {
			failedActions++
		}
	}
	if failedActions > 0 {
		record.Success = false
		record.ErrorMessage = fmt.Sprintf("%d of %d action(s) failed; see execution log", failedActions, len(record.Decisions))
	}
	if record.HarnessSummary != nil {
		switch {
		case failedActions > 0 && failedActions < len(record.Decisions):
			record.HarnessSummary.DecisionKind = "partial_failed"
		case failedActions > 0:
			record.HarnessSummary.DecisionKind = "failed"
		default:
			kind := "wait"
			for _, action := range record.Decisions {
				a := strings.ToLower(strings.TrimSpace(action.Action))
				if a != "" && a != "wait" && a != "hold" {
					kind = "acted"
					break
				}
			}
			record.HarnessSummary.DecisionKind = kind
		}
	}

	// 9. Save decision record
	if err := at.saveDecision(record); err != nil {
		at.logWarnf("⚠ Failed to save decision record: %v", err)
	} else {
		at.ackHarnessSummary(record.HarnessSummary)
		at.persistDecisionAttribution(record, ctx)
		at.persistModelUsage(record, aiDecision)
		at.recordAICharge(record.ID)
		at.persistMemoryUpdates(aiDecision, ctx)
	}

	return nil
}

func (at *AutoTrader) persistMemoryUpdates(aiDecision *kernel.FullDecision, ctx *kernel.Context) {
	if at.store == nil || aiDecision == nil || len(aiDecision.MemoryUpdates) == 0 {
		return
	}
	nowMs := time.Now().UTC().UnixMilli()
	for _, m := range aiDecision.MemoryUpdates {
		if m.Status == store.MemoryStatusInvalidated {
			if m.Symbol == "" {
				continue
			}
			if _, err := at.store.TraderMemory().InvalidateSymbol(at.id, m.Symbol, store.MemoryStatusInvalidated, nowMs); err != nil {
				at.logWarnf("⚠️ Failed to invalidate trader memory (%s): %v", m.Symbol, err)
			}
			continue
		}
		expiresMs := int64(0)
		if m.TTLMinutes > 0 {
			expiresMs = nowMs + int64(m.TTLMinutes)*60*1000
		}
		mem := &store.TraderMemory{
			TraderID:         at.id,
			Symbol:           m.Symbol,
			Thesis:           m.Thesis,
			KeyLevels:        m.KeyLevels,
			TriggerCond:      m.TriggerCond,
			InvalidationCond: m.InvalidationCond,
			Bias:             m.Bias,
			SetupType:        m.SetupType,
			WatchAbove:       m.WatchAbove,
			WatchBelow:       m.WatchBelow,
			WatchZoneLow:     m.WatchZoneLow,
			WatchZoneHigh:    m.WatchZoneHigh,
			ConfirmTimeframe: m.ConfirmTimeframe,
			InvalidateAbove:  m.InvalidateAbove,
			InvalidateBelow:  m.InvalidateBelow,
			PlannedEntry:     m.PlannedEntry,
			PlannedSL:        m.PlannedSL,
			PlannedTP:        m.PlannedTP,
			PlannedLeverage:  m.PlannedLeverage,
			Status:           store.MemoryStatusActive,
			ExpiresAtMs:      expiresMs,
			CreatedAtMs:      nowMs,
			UpdatedAtMs:      nowMs,
		}
		// Never arm predictive entry watchpoints on a symbol this trader already holds (including one opened this cycle).
		if m.Symbol != "" && (at.isOwnPosition(m.Symbol, "long") || at.isOwnPosition(m.Symbol, "short")) {
			mem.WatchAbove = 0
			mem.WatchBelow = 0
			mem.WatchZoneLow = 0
			mem.WatchZoneHigh = 0
			mem.ConfirmTimeframe = ""
			mem.InvalidateAbove = 0
			mem.InvalidateBelow = 0
		}
		// Prune any individual watchpoint bound that is already satisfied at the snapshot price
		// (e.g. a watch_zone wrapping the current chop range), while preserving ConfirmTimeframe
		// breakout bounds (which wait for closed-bar confirmation rather than live tick) and
		// keeping genuinely future breakout/breakdown bounds armed with zero artificial delay.
		if (mem.HasWatchpoint() || mem.HasInvalidation()) && ctx != nil && m.Symbol != "" {
			normSym := normalizeUniverseSymbol(m.Symbol)
			for sym, data := range ctx.MarketDataMap {
				if data != nil && data.CurrentPrice > 0 && normalizeUniverseSymbol(sym) == normSym {
					p := data.CurrentPrice
					if mem.WatchZoneLow > 0 && mem.WatchZoneHigh > 0 {
						enclosesCorridor := mem.WatchAbove > 0 && mem.WatchBelow > 0 &&
							mem.WatchZoneLow <= mem.WatchBelow && mem.WatchZoneHigh >= mem.WatchAbove
						if enclosesCorridor || (p >= mem.WatchZoneLow && p <= mem.WatchZoneHigh) {
							at.logInfof("🎯 Pruned self-enclosing watch_zone [%.6g, %.6g] for %s (current price %.6g)",
								mem.WatchZoneLow, mem.WatchZoneHigh, normSym, p)
							mem.WatchZoneLow = 0
							mem.WatchZoneHigh = 0
						}
					}
					if mem.ConfirmTimeframe == "" {
						if mem.WatchAbove > 0 && p >= mem.WatchAbove {
							at.logInfof("🎯 Pruned already-satisfied watch_above %.6g for %s (current price %.6g)", mem.WatchAbove, normSym, p)
							mem.WatchAbove = 0
						}
						if mem.WatchBelow > 0 && p <= mem.WatchBelow {
							at.logInfof("🎯 Pruned already-satisfied watch_below %.6g for %s (current price %.6g)", mem.WatchBelow, normSym, p)
							mem.WatchBelow = 0
						}
					}
					if mem.InvalidateAbove > 0 && p >= mem.InvalidateAbove {
						at.logInfof("🎯 Pruned already-breached invalidate_above %.6g for %s (current price %.6g)", mem.InvalidateAbove, normSym, p)
						mem.InvalidateAbove = 0
					}
					if mem.InvalidateBelow > 0 && p <= mem.InvalidateBelow {
						at.logInfof("🎯 Pruned already-breached invalidate_below %.6g for %s (current price %.6g)", mem.InvalidateBelow, normSym, p)
						mem.InvalidateBelow = 0
					}
					break
				}
			}
		}
		if err := at.store.TraderMemory().Upsert(mem); err != nil {
			at.logWarnf("⚠️ Failed to persist trader memory update (%s): %v", m.Symbol, err)
		}
	}
}

func normalizeUniverseSymbol(symbol string) string {
	return market.Normalize(strings.TrimSpace(symbol))
}

// universeBaseKey returns the bare base ticker used for fuzzy candidate
// matching. The AI sometimes echoes a candidate as "BTC/USDT", "BTC-USDT",
// or even just "BTC" instead of the canonical "BTCUSDT" we supplied in the
// prompt. All of those resolve to the same instrument, so we accept any of
// them when the base matches an allowed candidate's base. The rule lives in
// market.BaseSymbol so validation, execution and position lookup agree.
func universeBaseKey(symbol string) string {
	return market.BaseSymbol(symbol)
}

// universeQuoteKey identifies an explicit quote currency on the model's symbol.
func universeQuoteKey(symbol string) string {
	return market.QuoteCurrency(symbol)
}

func isOpenDecision(action string) bool {
	a := strings.ToLower(strings.TrimSpace(action))
	return a == "open_long" || a == "open_short"
}

// decisionHasNoInstrument reports actions that operate on the whole portfolio
// rather than a concrete trading pair. wait/hold legitimately carry an empty
// symbol or the "ALL" sentinel and must never enter symbol normalization.
func decisionHasNoInstrument(action string) bool {
	a := strings.ToLower(strings.TrimSpace(action))
	return a == "wait" || a == "hold"
}

// decisionManagesPosition reports actions that operate on an already-open
// position. Their canonical symbol must come from the position snapshot.
func decisionManagesPosition(action string) bool {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "close_long", "close_short", "close_long_partial", "close_short_partial",
		"update_stop_loss", "update_take_profit", "set_trailing_stop", "cancel_trailing_stop":
		return true
	}
	return false
}

// quoteCompatible reports whether a base-level candidate/position is allowed
// to absorb a model symbol that named a quote explicitly. "BTC" may resolve to
// BTCUSDT, but "BTC/USDC" must not be silently rewritten to a USDT pair.
func quoteCompatible(rawQuote, canonical string) bool {
	return rawQuote == "" || universeQuoteKey(canonical) == rawQuote
}

// canonicalUniverseSymbol resolves a decision symbol against the candidate and
// position universes. It always returns the canonical symbol for the matched
// instrument, so model variants ("BTC-USDT", "DOGE", "DOGE/USDT") never reach
// the exchange adapters unchanged. Opens prefer candidates; close/protection
// actions prefer the position snapshot.
func canonicalUniverseSymbol(action, exactKey, baseKey, quote string, allowed, allowedBases, positions, positionBases map[string]string) (string, bool) {
	if decisionManagesPosition(action) {
		if canonical, ok := positions[exactKey]; ok {
			return canonical, true
		}
		if baseKey != "" {
			if canonical, ok := positionBases[baseKey]; ok && quoteCompatible(quote, canonical) {
				return canonical, true
			}
		}
	}
	if canonical, ok := allowed[exactKey]; ok {
		return canonical, true
	}
	if baseKey != "" {
		if canonical, ok := allowedBases[baseKey]; ok && quoteCompatible(quote, canonical) {
			return canonical, true
		}
	}
	if canonical, ok := positions[exactKey]; ok {
		return canonical, true
	}
	if baseKey != "" {
		if canonical, ok := positionBases[baseKey]; ok && quoteCompatible(quote, canonical) {
			return canonical, true
		}
	}
	return "", false
}

func (at *AutoTrader) dropDecision(d kernel.Decision, reason string, onDrop func(string)) {
	if isOpenDecision(d.Action) {
		at.logWarnf("🚫 Blocked AI %s for %s: %s", d.Action, d.Symbol, reason)
		if onDrop != nil {
			onDrop(fmt.Sprintf("🚫 Blocked %s %s: %s", d.Action, d.Symbol, reason))
		}
		return
	}
	at.logWarnf("🚫 Dropped AI decision for %s: %s", d.Symbol, reason)
	if onDrop != nil {
		onDrop(fmt.Sprintf("🚫 Dropped %s %s: %s", d.Symbol, d.Action, reason))
	}
}

func (at *AutoTrader) filterDecisionsToStrategyUniverse(decisions []kernel.Decision, ctx *kernel.Context) []kernel.Decision {
	return at.filterDecisionsToStrategyUniverseWithLog(decisions, ctx, nil)
}

// filterDecisionsToStrategyUniverseWithLog 同 filterDecisionsToStrategyUniverse，丢弃的决策另外通过
// onDrop 回调（调用方用来写进决策记录）。
func (at *AutoTrader) filterDecisionsToStrategyUniverseWithLog(decisions []kernel.Decision, ctx *kernel.Context, onDrop func(string)) []kernel.Decision {
	if ctx == nil || len(decisions) == 0 {
		return decisions
	}

	allowed := make(map[string]string, len(ctx.CandidateCoins))
	allowedBases := make(map[string]string, len(ctx.CandidateCoins))
	for _, coin := range ctx.CandidateCoins {
		allowed[normalizeUniverseSymbol(coin.Symbol)] = coin.Symbol
		if base := universeBaseKey(coin.Symbol); base != "" {
			if _, exists := allowedBases[base]; !exists {
				allowedBases[base] = coin.Symbol
			}
		}
	}

	positions := make(map[string]string, len(ctx.Positions))
	positionBases := make(map[string]string, len(ctx.Positions))
	for _, pos := range ctx.Positions {
		positions[normalizeUniverseSymbol(pos.Symbol)] = pos.Symbol
		if base := universeBaseKey(pos.Symbol); base != "" {
			if _, exists := positionBases[base]; !exists {
				positionBases[base] = pos.Symbol
			}
		}
	}

	filtered := make([]kernel.Decision, 0, len(decisions))
	for _, d := range decisions {
		// wait/hold are portfolio-level no-ops: skip universe checks entirely.
		// Running their "ALL" sentinel through market.Normalize used to produce
		// "ALLUSDT" and drop the safety decision as an out-of-universe coin.
		if decisionHasNoInstrument(d.Action) {
			filtered = append(filtered, d)
			continue
		}

		rawSymbol := strings.TrimSpace(d.Symbol)
		if rawSymbol == "" {
			at.dropDecision(d, "missing symbol", onDrop)
			continue
		}

		canonical, ok := canonicalUniverseSymbol(
			d.Action,
			normalizeUniverseSymbol(rawSymbol),
			universeBaseKey(rawSymbol),
			universeQuoteKey(rawSymbol),
			allowed, allowedBases, positions, positionBases,
		)
		if !ok {
			at.dropDecision(d, "symbol is outside strategy candidate universe", onDrop)
			continue
		}

		d.Symbol = canonical
		filtered = append(filtered, d)
	}
	return filtered
}

// buildTradingContext builds trading context
func (at *AutoTrader) buildTradingContext() (*kernel.Context, error) {
	// 本轮快照时刻只取一次：持仓时长、绝对时间与 CurrentTime 必须来自同一时刻（Item #31 / A1）。
	snapshotMs := time.Now().UTC().UnixMilli()
	// 1. Get account information
	account, err := types.ReadAccountBalance(at.trader)
	if err != nil {
		return nil, err
	}
	totalEquity := account.Equity
	totalUnrealizedProfit := account.UnrealizedPnL
	availableBalance := account.Available
	// The engine sizes open positions from the principal (D22: principal ×
	// position_percent), not from the equity.
	principal := account.Principal

	// 2. Get position information
	positions, err := at.trader.GetPositions()
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}

	// 对账：交易所读取成功时清掉已经不存在（或已被别人的仓位取代）的 OPEN 记录（F63）
	at.reconcileOpenPositionRecords(positions)
	// 生命周期镜像：本次读到的非零仓位开/刷新生命周期，消失的仓位结束生命周期。
	at.observePositionLifecycles(positions)

	var positionInfos []kernel.PositionInfo
	totalMarginUsed := 0.0

	// Current position key set (for cleaning up closed position records)
	currentPositionKeys := make(map[string]bool)
	// 交易所里仍存在的仓位（归一化键），用于清理本进程的自开仓位登记
	openPositionKeys := make(map[string]bool)

	for _, pos := range positions {
		symbol := pos["symbol"].(string)
		side := pos["side"].(string)
		entryPrice := pos["entryPrice"].(float64)
		markPrice := pos["markPrice"].(float64)
		quantity := pos["positionAmt"].(float64)
		if quantity < 0 {
			quantity = -quantity // Short position quantity is negative, convert to positive
		}

		// Skip closed positions (quantity = 0), prevent "ghost positions" from being passed to AI
		if quantity == 0 {
			continue
		}
		openPositionKeys[ownPositionKey(symbol, side)] = true

		// 只把本 trader 开出的仓位交给模型（计划文档 D40）：不是本 trader 开出的持仓对模型
		// 不可见、不管理、不平仓。归属判定见 isOwnPosition（网格品种 / DB 的 OPEN 记录 / 本进程刚开出）。
		own := at.isOwnPosition(symbol, side)
		if !own && at.canAutoAdoptManualPosition(symbol, side) {
			// AC-11: a manual position inside the authorized add-risk scope is
			// recorded as taken over once its protection is verified, and is
			// judged from the next cycle. A first no-stop position is never
			// adopted here: it stays manual until the user chooses.
			if manager, ok := at.trader.(types.ProtectiveOrderManager); ok {
				if protection, err := manager.PositionProtection(symbol, side); err == nil && protection.StopLoss > 0 {
					if err := at.adoptManualPosition(symbol, side, pos, protection); err != nil {
						at.logWarnf("⚠️ Manual position adoption skipped for %s %s: %v", side, symbol, err)
					} else {
						own = true
					}
				}
			}
		}
		if !own {
			logger.Infof("🙈 [%s] Ignoring %s %s position not opened by this trader (D40)", at.name, side, symbol)
			continue
		}

		unrealizedPnl := pos["unRealizedProfit"].(float64)
		liquidationPrice := pos["liquidationPrice"].(float64)

		// Calculate margin used (estimated)
		leverage := 10 // Default value, should actually be fetched from position info
		if lev, ok := pos["leverage"].(float64); ok {
			leverage = int(lev)
		}
		marginUsed := (quantity * markPrice) / float64(leverage)
		totalMarginUsed += marginUsed

		// Calculate P&L percentage (based on margin, considering leverage)
		pnlPct := calculatePnLPercentage(unrealizedPnl, marginUsed)

		// 入场时间：数据库仓位记录 → 该仓位最早开仓成交 → 交易所 createdTime → 首次观察。
		// 标的/方向经 store 的 canonical 入口归一化后再查询（Item #31 / A1）。
		posKey := positionCacheKey(symbol, side)
		currentPositionKeys[posKey] = true

		var dbPos *store.TraderPosition
		if at.store != nil {
			if found, err := at.store.Position().GetOpenPositionBySymbol(at.id, symbol, side); err == nil && found != nil {
				dbPos = found
			}
		}
		entryTimeMs, entryTimeSource := at.resolvePositionEntryTime(dbPos, pos, posKey)

		// Get peak profit rate for this position
		at.peakPnLCacheMutex.RLock()
		peakPnlPct := at.peakPnLCache[posKey]
		at.peakPnLCacheMutex.RUnlock()

		canPartialClose := false
		partialCloseReason := "adapter does not support partial close"
		contracts := ""
		sizeStep := ""
		if closer, ok := at.trader.(types.PartialCloser); ok {
			status, err := closer.PartialCloseStatus(symbol, side)
			if err != nil {
				at.logWarnf("⚠️ Partial-close status unavailable for %s %s: %v", symbol, side, err)
				partialCloseReason = "status unavailable: " + err.Error()
			} else {
				canPartialClose = status.Supported
				partialCloseReason = status.Reason
				contracts = status.Contracts
				sizeStep = status.SizeStep
			}
		}

		// 当前止损止盈：每轮从交易所的未触发条件单读取（F9：不落库）；读不到时明确标注，
		// 模型不得修改该持仓的保护（旧单无法枚举时不能保证被替换）。
		var stopLoss, takeProfit float64
		var stopOrderID, takeOrderID, stopStatus, takeStatus string
		protectionReason := "adapter does not support protective order management"
		protectionStatus := types.ProtectionStatusNotCaptured
		protectionCoverageValid := false
		protSnapshot := types.PositionProtection{}
		if manager, ok := at.trader.(types.ProtectiveOrderManager); ok {
			protectionReason = ""
			protection, err := manager.PositionProtection(symbol, side)
			if err != nil {
				at.logWarnf("⚠️ Protection status unavailable for %s %s: %v", symbol, side, err)
				protectionStatus = types.ProtectionStatusUnreadable
				protectionReason = "status unavailable: " + err.Error()
			} else {
				stopLoss, takeProfit = protection.StopLoss, protection.TakeProfit
				stopOrderID, takeOrderID = protection.StopLossOrderID, protection.TakeProfitOrderID
				stopStatus, takeStatus = protection.StopLossOrderStatus, protection.TakeProfitOrderStatus
				protectionStatus = protection.Status
				if protectionStatus == "" {
					protectionStatus = types.EvaluateProtectionStatus(stopLoss > 0, takeProfit > 0)
				}
				protectionCoverageValid = protection.CoverageValid
				protSnapshot = protection
				if protectionStatus != types.ProtectionStatusBothActive {
					protectionReason = protection.Reason
				}
			}
		}
		at.setPositionProtectionSnapshot(posKey, positionProtectionSnapshot{
			StopLoss:          stopLoss,
			TakeProfit:        takeProfit,
			StopLossOrderID:   stopOrderID,
			TakeProfitOrderID: takeOrderID,
			StopLossStatus:    stopStatus,
			TakeProfitStatus:  takeStatus,
			Status:            protectionStatus,
			CoverageValid:     protectionCoverageValid,
			Reason:            protectionReason,
			CapturedAtMs:      snapshotMs,
			StaleAfterMs:      types.DefaultProtectionStaleAfterMs,
		}.withProtection(protSnapshot))

		holdingSeconds := int64(0)
		if entryTimeMs > 0 {
			holdingSeconds = (snapshotMs - entryTimeMs) / 1000
			if holdingSeconds < 0 {
				holdingSeconds = 0
			}
		}

		feeRate := at.effectiveTakerFeeRate(symbol)
		estimatedCloseFee := quantity * markPrice * feeRate
		var trailID, trailOffset, trailPriceType string
		var trailActivation, trailTrigger float64
		if tm, ok := at.trader.(types.TrailingStopManager); ok {
			if trails, err := tm.ListTrailingStops(symbol); err == nil {
				for _, tr := range trails {
					if strings.EqualFold(tr.Side, side) {
						trailID = tr.OrderID
						trailOffset = tr.PriceOffset
						trailActivation = tr.ActivationPrice
						trailTrigger = tr.TriggerPrice
						trailPriceType = tr.PriceType
						break
					}
				}
			}
		}
		info := kernel.PositionInfo{
			Symbol:                        symbol,
			Side:                          side,
			EntryPrice:                    entryPrice,
			MarkPrice:                     markPrice,
			Quantity:                      quantity,
			Leverage:                      leverage,
			UnrealizedPnL:                 unrealizedPnl,
			UnrealizedPnLPct:              pnlPct,
			PeakPnLPct:                    peakPnlPct,
			LiquidationPrice:              liquidationPrice,
			MarginUsed:                    marginUsed,
			UpdateTime:                    entryTimeMs,
			EntryTimeMs:                   entryTimeMs,
			EntryTimeSource:               entryTimeSource,
			SnapshotTimeMs:                snapshotMs,
			HoldingSeconds:                holdingSeconds,
			Contracts:                     contracts,
			SizeStep:                      sizeStep,
			PositionValue:                 quantity * markPrice,
			EstimatedCloseFee:             estimatedCloseFee,
			EstimatedFeeSource:            fmt.Sprintf("taker %.3f%% at snapshot", feeRate*100),
			CanPartialClose:               canPartialClose,
			PartialCloseUnavailableReason: partialCloseReason,
			StopLoss:                      stopLoss,
			TakeProfit:                    takeProfit,
			StopLossOrderID:               stopOrderID,
			TakeProfitOrderID:             takeOrderID,
			StopLossOrderStatus:           stopStatus,
			TakeProfitOrderStatus:         takeStatus,
			TrailingStopOrderID:           trailID,
			TrailingStopOffset:            trailOffset,
			TrailingStopActivation:        trailActivation,
			TrailingStopTrigger:           trailTrigger,
			TrailingStopPriceType:         trailPriceType,
			ProtectionUnavailableReason:   protectionReason,
			ProtectionStatus:              string(protectionStatus),
			ProtectionCoverageValid:       protectionCoverageValid,
		}
		at.applyPositionMetadata(&info, dbPos)
		at.convergePendingProtection(&info, dbPos)
		positionInfos = append(positionInfos, info)
	}

	// Clean up closed position records（首见时间与保护快照一并清理）
	at.prunePositionState(currentPositionKeys)
	at.forgetClosedSelfOpened(func(key string) bool { return openPositionKeys[key] })
	// 已平掉的仓位不再带上一笔的峰值：同一个合约同向再开仓时带着旧峰值，可能被回撤监控提前平掉
	at.peakPnLCacheMutex.Lock()
	for key := range at.peakPnLCache {
		if !currentPositionKeys[key] {
			delete(at.peakPnLCache, key)
		}
	}
	at.peakPnLCacheMutex.Unlock()

	// 3. Use strategy engine to get candidate coins (must have strategy engine)
	var candidateCoins []kernel.CandidateCoin
	if at.strategyEngine == nil {
		at.logWarnf("⚠️ No strategy engine configured, skipping candidate coins")
	} else {
		coins, err := at.strategyEngine.GetCandidateCoins()
		if err != nil {
			// Log warning but don't fail - equity snapshot should still be saved
			at.logWarnf("⚠️ Failed to get candidate coins: %v (will use empty list)", err)
		} else {
			candidateCoins = coins
			logger.Infof("📋 [%s] Strategy engine fetched candidate coins: %d", at.name, len(candidateCoins))
		}
	}

	// 4. Calculate total P&L
	totalPnL := totalEquity - at.initialBalance
	totalPnLPct := 0.0
	if at.initialBalance > 0 {
		totalPnLPct = (totalPnL / at.initialBalance) * 100
	}

	marginUsedPct := 0.0
	if totalEquity > 0 {
		marginUsedPct = (totalMarginUsed / totalEquity) * 100
	}

	// 5. Get leverage from strategy config
	strategyConfig := at.strategyEngine.GetConfig()
	btcEthLeverage := strategyConfig.RiskControl.BTCETHMaxLeverage
	altcoinLeverage := strategyConfig.RiskControl.AltcoinMaxLeverage
	logger.Infof("📋 [%s] Strategy leverage config: BTC/ETH=%dx, Altcoin=%dx", at.name, btcEthLeverage, altcoinLeverage)

	// 6. Build context
	at.statusMu.RLock()
	startTime := at.startTime
	callCount := at.callCount
	at.statusMu.RUnlock()
	ctx := &kernel.Context{
		CurrentTime:       time.UnixMilli(snapshotMs).UTC().Format("2006-01-02 15:04:05 UTC"),
		DecisionStartedAt: time.UnixMilli(snapshotMs).UTC(),
		RuntimeMinutes:    int(time.Since(startTime).Minutes()),
		CallCount:         callCount,
		BTCETHLeverage:    btcEthLeverage,
		AltcoinLeverage:   altcoinLeverage,
		IsCrossMargin:     at.config.IsCrossMargin,
		Account: kernel.AccountInfo{
			Principal:        principal,
			TotalEquity:      totalEquity,
			AvailableBalance: availableBalance,
			UnrealizedPnL:    totalUnrealizedProfit,
			TotalPnL:         totalPnL,
			TotalPnLPct:      totalPnLPct,
			MarginUsed:       totalMarginUsed,
			MarginUsedPct:    marginUsedPct,
			PositionCount:    len(positionInfos),
		},
		Positions:      positionInfos,
		CandidateCoins: candidateCoins,
	}
	if started, _, _ := at.cycleEvidence(); !started.IsZero() {
		ctx.DecisionStartedAt = started
	}

	// 6.5 Market reference snapshot: the adopted run version's selection, frozen
	// once per round for the prompt, the read-only tool and the audit (S2/S3).
	if selection := strategyConfig.MarketReference; len(selection) > 0 {
		envCtx, envCancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer envCancel()
		ctx.MarketReference = at.collectMarketReferenceSnapshot(envCtx, selection)
	}

	// 7. Add recent closed trades (if store is available)
	if at.store != nil {
		// Get recent 10 closed trades for AI context
		recentTrades, err := at.store.Position().GetRecentTrades(at.id, 10)
		if err != nil {
			at.logWarnf("⚠️ Failed to get recent trades: %v", err)
		} else {
			logger.Infof("📊 [%s] Found %d recent closed trades for AI context", at.name, len(recentTrades))
			for _, trade := range recentTrades {
				// Convert Unix timestamps to formatted strings for AI readability
				entryTimeStr := ""
				if trade.EntryTime > 0 {
					entryTimeStr = time.Unix(trade.EntryTime, 0).UTC().Format("01-02 15:04 UTC")
				}
				exitTimeStr := ""
				if trade.ExitTime > 0 {
					exitTimeStr = time.Unix(trade.ExitTime, 0).UTC().Format("01-02 15:04 UTC")
				}

				ctx.RecentOrders = append(ctx.RecentOrders, kernel.RecentOrder{
					Symbol:         trade.Symbol,
					Side:           trade.Side,
					EntryPrice:     trade.EntryPrice,
					ExitPrice:      trade.ExitPrice,
					RealizedPnL:    trade.NetPnL,
					GrossPnL:       trade.GrossPnL,
					NetPnL:         trade.NetPnL,
					EntryFee:       trade.EntryFee,
					ExitFee:        trade.ExitFee,
					FundingFee:     trade.FundingFee,
					PnLPct:         trade.PnLPct,
					PnLPctBasis:    trade.PnLPctBasis,
					EntryTime:      entryTimeStr,
					ExitTime:       exitTimeStr,
					HoldDuration:   trade.HoldDuration,
					HoldSeconds:    trade.HoldSeconds,
					ExitSource:     trade.ExitSource,
					OpenDecisionID: trade.OpenDecisionID,
					BasisRef:       recentBasisRef(trade.OpenDecisionID),
				})
			}
		}
		// Get trading statistics for AI context
		stats, err := at.store.Position().GetFullStats(at.id)
		if err != nil {
			at.logWarnf("⚠️ Failed to get trading stats: %v", err)
		} else if stats == nil {
			at.logWarnf("⚠️ GetFullStats returned nil")
		} else if stats.TotalTrades == 0 {
			logger.Infof("📊 [%s] GetFullStats returned 0 trades (no closed trades yet)", at.name)
		} else {
			ctx.TradingStats = &kernel.TradingStats{
				TotalTrades:    stats.TotalTrades,
				WinRate:        stats.WinRate,
				ProfitFactor:   stats.ProfitFactor,
				SharpeRatio:    stats.SharpeRatio,
				TotalPnL:       stats.TotalPnL,
				AvgWin:         stats.AvgWin,
				AvgLoss:        stats.AvgLoss,
				MaxDrawdownPct: stats.MaxDrawdownPct,
				PnLBasis:       stats.PnLBasis,
			}
			logger.Infof("📈 [%s] Trading stats: %d trades, %.1f%% win rate, PF=%.2f, Sharpe=%.2f, DD=%.1f%%",
				at.name, stats.TotalTrades, stats.WinRate, stats.ProfitFactor, stats.SharpeRatio, stats.MaxDrawdownPct)
		}
		if activeMems, err := at.store.TraderMemory().ListActive(at.id, snapshotMs, 20); err != nil {
			at.logWarnf("⚠️ Failed to load active trader memories: %v", err)
		} else {
			for _, m := range activeMems {
				expiresStr := ""
				if m.ExpiresAtMs > 0 {
					expiresStr = time.UnixMilli(m.ExpiresAtMs).UTC().Format(time.RFC3339)
				}
				ctx.Memories = append(ctx.Memories, kernel.CompactMemory{
					Symbol:           m.Symbol,
					Thesis:           m.Thesis,
					KeyLevels:        m.KeyLevels,
					TriggerCond:      m.TriggerCond,
					InvalidationCond: m.InvalidationCond,
					Bias:             m.Bias,
					SetupType:        m.SetupType,
					WatchAbove:       m.WatchAbove,
					WatchBelow:       m.WatchBelow,
					WatchZoneLow:     m.WatchZoneLow,
					WatchZoneHigh:    m.WatchZoneHigh,
					ConfirmTimeframe: m.ConfirmTimeframe,
					InvalidateAbove:  m.InvalidateAbove,
					InvalidateBelow:  m.InvalidateBelow,
					PlannedEntry:     m.PlannedEntry,
					PlannedSL:        m.PlannedSL,
					PlannedTP:        m.PlannedTP,
					PlannedLeverage:  m.PlannedLeverage,
					TriggerCount:     m.TriggerCount,
					ExpiresAt:        expiresStr,
				})
			}
		}
		// A new run batch replays only its own reasoning (AC-14).
		latestRecs, err := at.store.Decision().GetLatestRecordsForRun(at.id, at.RunBatchID(), 10)
		if err != nil {
			at.logWarnf("⚠️ Failed to load recent decision summaries: %v", err)
		} else {
			for i := len(latestRecs) - 1; i >= 0; i-- {
				rec := latestRecs[i]
				summaryText := buildRecentDecisionDigest(rec)
				ctx.RecentDecisions = append(ctx.RecentDecisions, kernel.RecentDecisionSummary{
					CycleNumber: rec.CycleNumber,
					Timestamp:   rec.Timestamp.UTC().Format(time.RFC3339),
					Success:     rec.Success,
					Summary:     summaryText,
				})
			}
		}
	} else {
		at.logWarnf("⚠️ Store is nil, cannot get recent trades")
	}

	return ctx, nil
}

// sortDecisionsByPriority sorts decisions: close positions first, then open positions, finally hold/wait
// This avoids position stacking overflow when changing positions
func sortDecisionsByPriority(decisions []kernel.Decision) []kernel.Decision {
	if len(decisions) <= 1 {
		return decisions
	}

	// Define priority
	getActionPriority := func(action string) int {
		switch action {
		case "close_long", "close_short", "close_long_partial", "close_short_partial":
			return 1 // Highest priority: close positions first
		case "update_stop_loss", "update_take_profit", "set_trailing_stop", "cancel_trailing_stop":
			return 2 // Adjust protection / trailing overlay on existing positions before opening new ones
		case "open_long", "open_short":
			return 3 // Open positions after closes and protection updates
		case "hold", "wait":
			return 4 // Lowest priority: wait
		default:
			return 999 // Unknown actions at the end
		}
	}

	// Copy decision list
	sorted := make([]kernel.Decision, len(decisions))
	copy(sorted, decisions)

	// Sort by priority
	for i := 0; i < len(sorted)-1; i++ {
		for j := i + 1; j < len(sorted); j++ {
			if getActionPriority(sorted[i].Action) > getActionPriority(sorted[j].Action) {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}

	return sorted
}

func buildRecentDecisionDigest(rec *store.DecisionRecord) string {
	if rec == nil {
		return ""
	}
	if strings.TrimSpace(rec.ErrorMessage) != "" {
		return "error: " + strings.TrimSpace(rec.ErrorMessage)
	}
	if len(rec.Decisions) > 0 {
		parts := make([]string, 0, len(rec.Decisions))
		for _, act := range rec.Decisions {
			item := strings.TrimSpace(act.Action)
			if sym := strings.TrimSpace(act.Symbol); sym != "" && sym != "ALL" {
				item += " " + sym
			}
			if act.Confidence > 0 {
				item += fmt.Sprintf("(conf=%d)", act.Confidence)
			}
			if !act.Success && act.Error != "" {
				item += "[failed]"
			}
			parts = append(parts, item)
		}
		return strings.Join(parts, ", ")
	}
	for _, line := range rec.ExecutionLog {
		if strings.HasPrefix(line, "REJECTED decision") {
			return line
		}
	}
	if rec.HarnessSummary != nil && strings.TrimSpace(rec.HarnessSummary.DecisionKind) != "" {
		return rec.HarnessSummary.DecisionKind
	}
	return "wait"
}
