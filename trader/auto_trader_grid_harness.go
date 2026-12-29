package trader

import (
	"fmt"
	"strings"

	"nofx/kernel"
	"nofx/market"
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
		return at.resumeGrid()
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
		return at.adjustGrid(&kernel.Decision{Symbol: cfg.Symbol, Action: action, Reasoning: suggestion.Reasoning})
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
		return at.executeDirectionAdjustment(market.GridDirection(suggestion.Direction))
	default:
		return fmt.Errorf("unsupported grid suggestion action %q", suggestion.Action)
	}
}
