package trader

import (
	"context"
	"fmt"
	"strings"
	"time"

	"nofx/logger"
	"nofx/mcp"
	"nofx/store"
	"nofx/trader/types"
)

// RecoveryPositionReader is the fresh-read position seam consumed by E18 recovery.
type RecoveryPositionReader interface {
	ClearPositionsCache()
	GetPositions() ([]map[string]interface{}, error)
}

// RecoveryProtectionReader reads live effective protection for one position.
type RecoveryProtectionReader interface {
	PositionProtection(symbol, side string) (types.PositionProtection, error)
}

// ProtectionReplacementOutcome records what recovery observed for one unfinished
// protection replacement (AC-07 / E18).
type ProtectionReplacementOutcome struct {
	ReplacementID string `json:"replacement_id"`
	Symbol        string `json:"symbol"`
	Side          string `json:"side"`
	Action        string `json:"action"` // confirmed | emergency_handled | position_mismatch | unhandled_missing
	Source        string `json:"source,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// MissingProtectionHandler is invoked only when the original position is proven
// still open and lacks its required protective order after an interrupted replacement.
type MissingProtectionHandler func(ctx context.Context, repl store.ProtectionReplacement, livePos map[string]interface{}) error

// ReconcileProtectionReplacements reads back every unfinished protection
// replacement for one account against live positions and live trigger orders
// (AC-07 / E18). It never places duplicate protection orders and never blind-closes
// a different same-symbol position whose lifecycle or entry price does not match.
func ReconcileProtectionReplacements(
	ctx context.Context,
	st *store.Store,
	accountKey string,
	posReader RecoveryPositionReader,
	protReader RecoveryProtectionReader,
	onMissing MissingProtectionHandler,
) ([]ProtectionReplacementOutcome, error) {
	if st == nil || strings.TrimSpace(accountKey) == "" {
		return nil, nil
	}
	unfinished, err := st.ProtectionReplacement().ListUnfinishedProtectionReplacements(accountKey)
	if err != nil {
		return nil, fmt.Errorf("list unfinished protection replacements: %w", err)
	}
	if len(unfinished) == 0 {
		return nil, nil
	}
	if posReader == nil || protReader == nil {
		return nil, fmt.Errorf("recovery readers are required to reconcile %d unfinished protection replacement(s)", len(unfinished))
	}

	posReader.ClearPositionsCache()
	positions, err := posReader.GetPositions()
	if err != nil {
		return nil, fmt.Errorf("read live positions for protection replacement recovery: %w", err)
	}
	outcomes := make([]ProtectionReplacementOutcome, 0, len(unfinished))
	for _, repl := range unfinished {
		if repl.Stage == store.ProtectionStageFailed {
			continue
		}
		livePos := findLivePosition(positions, repl.Symbol, repl.Side)
		if livePos == nil {
			_ = st.ProtectionReplacement().UpdateProtectionReplacementStage(repl.ID, store.ProtectionStageConfirmed, store.ProtectionReplacementUpdate{
				ConfirmSource: "recovery_position_gone",
			})
			outcomes = append(outcomes, ProtectionReplacementOutcome{
				ReplacementID: repl.ID, Symbol: repl.Symbol, Side: repl.Side,
				Action: "confirmed", Source: "recovery_position_gone",
			})
			continue
		}

		// Guard against blind-closing a newly opened same-symbol position after
		// the original lifecycle already ended or its entry price changed.
		if repl.LifecycleID != "" {
			lc, lcErr := st.PositionManagement().GetLifecycle(repl.LifecycleID)
			if lcErr != nil {
				return outcomes, fmt.Errorf("load lifecycle %s for replacement %s: %w", repl.LifecycleID, repl.ID, lcErr)
			}
			liveEntry, _ := livePos["entryPrice"].(float64)
			if lc != nil && (lc.EndAt > 0 || (lc.EntryPrice > 0 && liveEntry > 0 && !entryPricesMatch(lc.EntryPrice, liveEntry))) {
				reason := fmt.Sprintf("position_mismatch_new_position_untouched: lifecycle=%s ended=%v entry=%.10g live=%.10g",
					lc.ID, lc.EndAt > 0, lc.EntryPrice, liveEntry)
				_ = st.ProtectionReplacement().UpdateProtectionReplacementStage(repl.ID, store.ProtectionStageFailed, store.ProtectionReplacementUpdate{
					FailureReason: reason,
				})
				logger.Warnf("⚠️ [recovery] %s %s %s: %s", repl.ID, repl.Symbol, repl.Side, reason)
				outcomes = append(outcomes, ProtectionReplacementOutcome{
					ReplacementID: repl.ID, Symbol: repl.Symbol, Side: repl.Side,
					Action: "position_mismatch", Reason: reason,
				})
				continue
			}
		}

		snapshot, protErr := protReader.PositionProtection(repl.Symbol, repl.Side)
		if protErr != nil {
			return outcomes, fmt.Errorf("read live protection for %s %s (%s): %w", repl.Symbol, repl.Side, repl.ID, protErr)
		}

		effectiveID, covered := replacementCoverageOrder(repl, snapshot)
		if covered {
			source := "recovery_old_active"
			if repl.NewOrderID != "" && effectiveID == repl.NewOrderID {
				source = "recovery_new_active"
			}
			_ = st.ProtectionReplacement().UpdateProtectionReplacementStage(repl.ID, store.ProtectionStageConfirmed, store.ProtectionReplacementUpdate{
				EffectiveOrderID: effectiveID,
				ConfirmSource:    source,
			})
			outcomes = append(outcomes, ProtectionReplacementOutcome{
				ReplacementID: repl.ID, Symbol: repl.Symbol, Side: repl.Side,
				Action: "confirmed", Source: source,
			})
			continue
		}

		if onMissing != nil {
			if err := onMissing(ctx, repl, livePos); err != nil {
				_ = st.ProtectionReplacement().UpdateProtectionReplacementStage(repl.ID, store.ProtectionStageFailed, store.ProtectionReplacementUpdate{
					FailureReason: "missing_protection_emergency_failed: " + err.Error(),
				})
				return outcomes, err
			}
			_ = st.ProtectionReplacement().UpdateProtectionReplacementStage(repl.ID, store.ProtectionStageConfirmed, store.ProtectionReplacementUpdate{
				ConfirmSource: "recovery_emergency_handled",
			})
			outcomes = append(outcomes, ProtectionReplacementOutcome{
				ReplacementID: repl.ID, Symbol: repl.Symbol, Side: repl.Side,
				Action: "emergency_handled", Source: "recovery_emergency_handled",
			})
			continue
		}
		outcomes = append(outcomes, ProtectionReplacementOutcome{
			ReplacementID: repl.ID, Symbol: repl.Symbol, Side: repl.Side,
			Action: "unhandled_missing", Reason: "missing protective order requires authorized emergency handling",
		})
	}
	return outcomes, nil
}

func findLivePosition(positions []map[string]interface{}, symbol, side string) map[string]interface{} {
	target := ownPositionKey(symbol, side)
	for _, pos := range positions {
		sym, _ := pos["symbol"].(string)
		s, _ := pos["side"].(string)
		qty, _ := pos["positionAmt"].(float64)
		if qty == 0 {
			continue
		}
		if ownPositionKey(sym, s) == target {
			return pos
		}
	}
	return nil
}

func replacementCoverageOrder(repl store.ProtectionReplacement, snap types.PositionProtection) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(repl.Kind)) {
	case "take_profit":
		if snap.TakeProfit > 0 {
			return snap.TakeProfitOrderID, true
		}
		return "", false
	default:
		if snap.StopLoss > 0 {
			return snap.StopLossOrderID, true
		}
		return "", false
	}
}

// RunRecoveryReconcileProtectionFirst ensures necessary protection verification
// finishes strictly before any history/fill/funding pagination starts (AC-09).
// Slow pagination runs asynchronously so it never blocks recovery protection checks.
func RunRecoveryReconcileProtectionFirst(
	ctx context.Context,
	verifyProtection func(context.Context) error,
	syncHistory func(context.Context) error,
) error {
	if verifyProtection != nil {
		if err := verifyProtection(ctx); err != nil {
			return err
		}
	}
	if syncHistory != nil {
		go func() {
			if err := syncHistory(ctx); err != nil {
				logger.Warnf("⚠️ [recovery] deferred history pagination returned error: %v", err)
			}
		}()
	}
	return nil
}

// RecoveryCatchUpCycles returns the number of missed decision cycles recovery
// should burst-replay. Recovery never catches up missed cycles (AC-13).
func RecoveryCatchUpCycles(lastDecisionAt, now time.Time, interval time.Duration) int {
	_, _, _ = lastDecisionAt, now, interval
	return 0
}

// revalidateModelCredential verifies the trader's bound AI model is still enabled,
// holds a non-empty API key, and matches the task's captured revision (AC-14).
// When the trader has no store or model ID (isolated unit stubs), it falls back
// to the in-memory client without caching across revisions.
func revalidateModelCredential(at *AutoTrader, expectedRevision string) (mcp.AIClient, *store.AIModel, error) {
	if at == nil {
		return nil, nil, fmt.Errorf("model authorization revoked: trader unavailable")
	}
	if at.store != nil && strings.TrimSpace(at.config.AIModelID) != "" {
		model, err := at.store.AIModel().GetOwned(at.userID, at.config.AIModelID)
		if err != nil {
			return nil, nil, fmt.Errorf("model authorization revoked: %w", err)
		}
		if model == nil || !model.Enabled {
			return nil, nil, fmt.Errorf("model authorization revoked: model %s is disabled", at.config.AIModelID)
		}
		if strings.TrimSpace(string(model.APIKey)) == "" {
			return nil, nil, fmt.Errorf("model authorization revoked: api key missing for model %s", at.config.AIModelID)
		}
		if expectedRevision != "" && ModelRevisionOf(model) != expectedRevision {
			return nil, nil, fmt.Errorf("model authorization changed: task revision %s no longer matches %s", expectedRevision, ModelRevisionOf(model))
		}
		return nil, model, nil
	}
	return at.currentAIClient(), nil, nil
}
