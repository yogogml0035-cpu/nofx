package trader

import (
	"fmt"
	"strings"

	"nofx/kernel"
	"nofx/market"
	"nofx/store"
)

// applyGridSuggestion is the sole bridge from model suggestions to program
// actions. It never interprets model prices or quantities and never clears
// program-owned risk state.
func (at *AutoTrader) applyGridSuggestion(suggestion kernel.GridSuggestion) error {
	if at == nil || at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		return fmt.Errorf("grid configuration is unavailable")
	}
	cfg := at.config.StrategyConfig.GridConfig
	if positionSymbolKey(suggestion.Symbol) != positionSymbolKey(cfg.Symbol) {
		return fmt.Errorf("grid suggestion symbol %q is outside configured symbol %s", suggestion.Symbol, cfg.Symbol)
	}
	action := strings.ToLower(strings.TrimSpace(suggestion.Action))
	if action == "hold" {
		action = kernel.GridActionWait
	}
	switch action {
	case kernel.GridActionWait:
		return nil
	case kernel.GridActionPause:
		return at.pauseGrid(suggestion.Reasoning)
	case kernel.GridActionResume:
		if at.gridState != nil {
			at.gridState.mu.RLock()
			riskPaused := at.gridState.RiskPaused
			riskReason := at.gridState.RiskPauseReason
			protectionBlocked := at.gridState.ProtectionBlocked
			protectionReason := at.gridState.ProtectionReason
			at.gridState.mu.RUnlock()
			if riskPaused {
				return fmt.Errorf("grid risk pause cannot be cleared by a model suggestion: %s", riskReason)
			}
			if protectionBlocked {
				return fmt.Errorf("grid protection gap blocks resume: %s", protectionReason)
			}
		}
		if err := at.resumeGrid(); err != nil {
			return err
		}
		return at.runProgramGridCellPlan()
	case kernel.GridActionAdjust:
		if at.gridState != nil {
			at.gridState.mu.RLock()
			riskPaused := at.gridState.RiskPaused
			riskReason := at.gridState.RiskPauseReason
			protectionBlocked := at.gridState.ProtectionBlocked
			protectionReason := at.gridState.ProtectionReason
			at.gridState.mu.RUnlock()
			if riskPaused {
				return fmt.Errorf("grid risk pause blocks adjustment: %s", riskReason)
			}
			if protectionBlocked {
				return fmt.Errorf("grid protection gap blocks adjustment: %s", protectionReason)
			}
		}
		if err := at.adjustGrid(&kernel.Decision{Symbol: cfg.Symbol, Action: action, Reasoning: suggestion.Reasoning}); err != nil {
			return err
		}
		return at.runProgramGridCellPlan()
	case kernel.GridActionAdjustDirection:
		if at.gridState != nil {
			at.gridState.mu.RLock()
			riskPaused := at.gridState.RiskPaused
			riskReason := at.gridState.RiskPauseReason
			protectionBlocked := at.gridState.ProtectionBlocked
			protectionReason := at.gridState.ProtectionReason
			at.gridState.mu.RUnlock()
			if riskPaused {
				return fmt.Errorf("grid risk pause blocks direction adjustment: %s", riskReason)
			}
			if protectionBlocked {
				return fmt.Errorf("grid protection gap blocks direction adjustment: %s", protectionReason)
			}
		}
		if !cfg.EnableDirectionAdjust {
			return fmt.Errorf("grid direction adjustment is disabled by configuration")
		}
		if err := at.executeDirectionAdjustment(market.GridDirection(suggestion.Direction)); err != nil {
			return err
		}
		return at.runProgramGridCellPlan()
	default:
		return fmt.Errorf("unsupported grid suggestion action %q", suggestion.Action)
	}
}

// runProgramGridCellPlan turns the configured cell state into per-cell
// decisions. The model is absent from every value that can become an order.
func (at *AutoTrader) runProgramGridCellPlan() error {
	decisions, err := at.programGridCellDecisions()
	if err != nil {
		return err
	}
	round := at.executeGridDecisions(decisions)
	if round.Status != store.GridRoundSucceeded {
		return fmt.Errorf("%s", roundReason(round))
	}
	return nil
}

func (at *AutoTrader) programGridCellDecisions() ([]kernel.Decision, error) {
	if at == nil || at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		return nil, fmt.Errorf("grid configuration is unavailable")
	}
	cfg := at.config.StrategyConfig.GridConfig
	if at.gridState == nil {
		return nil, fmt.Errorf("grid state is unavailable")
	}
	at.gridState.mu.RLock()
	defer at.gridState.mu.RUnlock()
	if at.gridState.RiskPaused {
		return nil, fmt.Errorf("grid risk pause blocks new cell orders: %s", at.gridState.RiskPauseReason)
	}
	if at.gridState.ProtectionBlocked {
		return nil, fmt.Errorf("%w: %s", errGridProtectionGap, at.gridState.ProtectionReason)
	}
	if at.gridState.IsPaused {
		return nil, fmt.Errorf("grid is paused; no cell orders are planned")
	}
	decisions := make([]kernel.Decision, 0, len(at.gridState.Levels))
	for _, level := range at.gridState.Levels {
		if level.State != "empty" {
			continue
		}
		side := strings.ToLower(strings.TrimSpace(level.Side))
		if side != "buy" && side != "sell" {
			return nil, fmt.Errorf("grid level %d has invalid side %q", level.Index, level.Side)
		}
		action := "place_buy_limit"
		if side == "sell" {
			action = "place_sell_limit"
		}
		// Price and quantity remain zero on purpose; ticket 23 recomputes them
		// from the configured level and contract precision.
		decisions = append(decisions, kernel.Decision{
			Symbol: cfg.Symbol, Action: action, LevelIndex: level.Index,
		})
	}
	return decisions, nil
}
