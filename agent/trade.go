package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"nofx/canonical"
	"nofx/store"
	"nofx/trader/types"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	tradeAbsoluteMaxQuantity        = 1_000_000.0
	tradeLargeOrderNotionalUSDT     = 5_000.0
	tradeHardMaxOrderNotionalUSDT   = 100_000.0
	tradeLargeOrderEquityRatio      = 0.25
	tradeHardMaxOrderEquityRatio    = 1.00
	tradeLargeOrderConfirmCommandZH = "确认大额 %s"
	tradeLargeOrderConfirmCommandEN = "confirm large %s"
)

type tradeSelectedTrader interface {
	GetStrategyConfig() *store.StrategyConfig
	GetAccountInfo() (map[string]interface{}, error)
}

type tradeUnderlyingTrader interface {
	OpenLong(symbol string, quantity float64, leverage int) (map[string]interface{}, error)
	OpenShort(symbol string, quantity float64, leverage int) (map[string]interface{}, error)
	CloseLong(symbol string, quantity float64) (map[string]interface{}, error)
	CloseShort(symbol string, quantity float64) (map[string]interface{}, error)
	GetMarketPrice(symbol string) (float64, error)
}

// TradeAction represents a parsed trade intent from the LLM or user.
type TradeAction struct {
	ID                             string  `json:"id"`
	Action                         string  `json:"action"` // "open_long", "open_short", "close_long", "close_short", "close_long_partial", "close_short_partial", "update_stop_loss", "update_take_profit", "set_trailing_stop", "cancel_trailing_stop"
	Symbol                         string  `json:"symbol"` // e.g. "BTCUSDT"
	Quantity                       float64 `json:"quantity"`
	NotionalUSD                    float64 `json:"notional_usd,omitempty"`
	ClosePercent                   float64 `json:"close_percent,omitempty"`
	Leverage                       int     `json:"leverage"`
	IsCrossMargin                  *bool   `json:"is_cross_margin,omitempty"`
	SlipRatio                      float64 `json:"slip_ratio,omitempty"`
	StopLoss                       float64 `json:"stop_loss,omitempty"`
	TakeProfit                     float64 `json:"take_profit,omitempty"`
	TrailingOffsetPct              float64 `json:"trailing_offset_pct,omitempty"`
	TrailingActivationPrice        float64 `json:"trailing_activation_price,omitempty"`
	TrailingPriceType              string  `json:"trailing_price_type,omitempty"`
	TraderID                       string  `json:"trader_id"` // which trader to use
	PositionSide                   string  `json:"position_side,omitempty"`
	Status                         string  `json:"status"` // "pending", "confirmed", "executed", "failed", "expired"
	CreatedAt                      int64   `json:"created_at"`
	EstimatedPrice                 float64 `json:"estimated_price,omitempty"`
	EstimatedNotional              float64 `json:"estimated_notional,omitempty"`
	Contracts                      string  `json:"contracts,omitempty"`
	EstLiqPrice                    float64 `json:"est_liq_price,omitempty"`
	MaxLossAtStopUSD               float64 `json:"max_loss_at_stop_usd,omitempty"`
	RoundTripFeeUSD                float64 `json:"round_trip_fee_usd,omitempty"`
	NetRR                          float64 `json:"net_rr,omitempty"`
	RequiresLargeOrderConfirmation bool    `json:"requires_large_order_confirmation,omitempty"`
	Error                          string  `json:"error,omitempty"`
}

// pendingTrades stores pending trade confirmations.
type pendingTrades struct {
	mu     sync.RWMutex
	trades map[string]*TradeAction // id -> trade
}

func newPendingTrades() *pendingTrades {
	return &pendingTrades{trades: make(map[string]*TradeAction)}
}

func (p *pendingTrades) Add(t *TradeAction) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.trades[t.ID] = t
}

func (p *pendingTrades) Get(id string) *TradeAction {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.trades[id]
}

func (p *pendingTrades) Remove(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.trades, id)
}

// CleanExpired removes trades older than 5 minutes.
func (p *pendingTrades) CleanExpired() {
	p.mu.Lock()
	defer p.mu.Unlock()
	cutoff := time.Now().Add(-5 * time.Minute).Unix()
	for id, t := range p.trades {
		if t.CreatedAt < cutoff {
			delete(p.trades, id)
		}
	}
}

// parseTradeCommand parses natural language trade commands.
// Returns nil if the message is not a trade command.
func parseTradeCommand(text string) *TradeAction {
	upper := strings.ToUpper(strings.TrimSpace(text))

	// Pattern: "做多 BTC 0.01" / "做空 ETH 0.1" / "long BTC 0.01" / "short ETH 0.1"
	// Also: "平多 BTC" / "平空 ETH" / "close long BTC" / "close short ETH"

	var action, symbol string
	var quantity, stopLoss, takeProfit float64
	var leverage int

	words := strings.Fields(upper)
	if len(words) < 2 {
		return nil
	}

	switch words[0] {
	case "做多", "LONG", "BUY":
		action = "open_long"
	case "做空", "SHORT", "SELL":
		action = "open_short"
	case "平多":
		action = "close_long"
	case "平空":
		action = "close_short"
	case "CLOSE":
		if len(words) >= 3 {
			switch words[1] {
			case "LONG":
				action = "close_long"
				words = append(words[:1], words[2:]...) // remove "LONG"
			case "SHORT":
				action = "close_short"
				words = append(words[:1], words[2:]...) // remove "SHORT"
			}
		}
		if action == "" {
			return nil
		}
	default:
		return nil
	}

	// Parse symbol
	if len(words) < 2 {
		return nil
	}
	symbol = words[1]
	// Only append USDT for crypto symbols, not stock tickers
	if !isStockSymbol(symbol) && !strings.HasSuffix(symbol, "USDT") {
		symbol += "USDT"
	}

	// Parse quantity (optional)
	if len(words) >= 3 {
		fmt.Sscanf(words[2], "%f", &quantity)
	}

	for i := 3; i < len(words); i++ {
		tok := words[i]
		switch {
		case strings.HasPrefix(tok, "SL=") || strings.HasPrefix(tok, "止损="):
			val := tok[strings.IndexByte(tok, '=')+1:]
			fmt.Sscanf(val, "%f", &stopLoss)
		case tok == "SL" || tok == "止损":
			if i+1 < len(words) {
				i++
				fmt.Sscanf(words[i], "%f", &stopLoss)
			}
		case strings.HasPrefix(tok, "TP=") || strings.HasPrefix(tok, "止盈="):
			val := tok[strings.IndexByte(tok, '=')+1:]
			fmt.Sscanf(val, "%f", &takeProfit)
		case tok == "TP" || tok == "止盈":
			if i+1 < len(words) {
				i++
				fmt.Sscanf(words[i], "%f", &takeProfit)
			}
		case i == 3:
			lev := strings.TrimSuffix(strings.TrimPrefix(tok, "X"), "X")
			fmt.Sscanf(lev, "%d", &leverage)
		}
	}

	if action == "" || symbol == "" {
		return nil
	}

	return &TradeAction{
		ID:         fmt.Sprintf("trade_%d", time.Now().UnixNano()),
		Action:     action,
		Symbol:     symbol,
		Quantity:   quantity,
		Leverage:   leverage,
		StopLoss:   stopLoss,
		TakeProfit: takeProfit,
		Status:     "pending",
		CreatedAt:  time.Now().Unix(),
	}
}

// Ordinary opens ALWAYS require valid SL/TP and go through ProtectedOpener with
// OrderTextManual ("t-nofx-manual") so they are strictly isolated from auto-traders (D40).
func (a *Agent) executeTrade(ctx context.Context, trade *TradeAction, largeConfirm bool) error {
	if a.traderManager == nil {
		return fmt.Errorf("no trader manager available")
	}

	wantStock, selectedTrader, underlyingTrader, err := a.resolveTradeExecutionContext(trade)
	if err != nil {
		return err
	}
	return executeValidatedTrade(trade, wantStock, selectedTrader, underlyingTrader, largeConfirm)
}

func findOpenPositionForSymbol(underlyingTrader tradeUnderlyingTrader, symbol string) (string, bool, error) {
	reader, ok := underlyingTrader.(interface {
		GetPositions() ([]map[string]interface{}, error)
	})
	if !ok {
		return "", false, nil
	}
	positions, err := reader.GetPositions()
	if err != nil {
		return "", false, err
	}
	target := canonical.Symbol(symbol)
	for _, pos := range positions {
		sym, _ := pos["symbol"].(string)
		amt := mapFirstNonZeroFloat(pos, "positionAmt", "quantity", "size")
		if amt != 0 && canonical.Symbol(sym) == target {
			side, _ := pos["side"].(string)
			return side, true, nil
		}
	}
	return "", false, nil
}

func resolveSelectedMarginMode(trade *TradeAction, selectedTrader tradeSelectedTrader) bool {
	if trade != nil && trade.IsCrossMargin != nil {
		return *trade.IsCrossMargin
	}
	if statusReader, ok := selectedTrader.(interface {
		GetStatus() map[string]interface{}
	}); ok {
		if st := statusReader.GetStatus(); st != nil {
			if cross, ok := st["is_cross_margin"].(bool); ok {
				return cross
			}
		}
	}
	return false
}

func selectedTraderExchange(selectedTrader tradeSelectedTrader) string {
	if exReader, ok := selectedTrader.(interface{ GetExchange() string }); ok {
		return strings.ToLower(strings.TrimSpace(exReader.GetExchange()))
	}
	return ""
}

func executeValidatedTrade(
	trade *TradeAction,
	wantStock bool,
	selectedTrader tradeSelectedTrader,
	underlyingTrader tradeUnderlyingTrader,
	largeConfirm bool,
) error {
	if err := validateTradeAction(trade, wantStock, selectedTrader, underlyingTrader); err != nil {
		return err
	}
	if trade.RequiresLargeOrderConfirmation && !largeConfirm {
		return fmt.Errorf("manual order value %.2f USDT now requires large-order confirmation (%s)", trade.EstimatedNotional, fmt.Sprintf(tradeLargeOrderConfirmCommandEN, trade.ID))
	}

	switch trade.Action {
	case "open_long", "open_short":
		opener, ok := underlyingTrader.(types.ProtectedOpener)
		if !ok {
			return fmt.Errorf("manual open rejected: exchange adapter does not support attached stop-loss/take-profit protection")
		}
		price := trade.EstimatedPrice
		if price <= 0 {
			var err error
			price, err = underlyingTrader.GetMarketPrice(trade.Symbol)
			if err != nil || price <= 0 {
				return fmt.Errorf("failed to fetch market price for %s: %w", trade.Symbol, err)
			}
		}
		slipRatio := trade.SlipRatio
		if slipRatio <= 0 && !wantStock {
			slipRatio = 0.01
		}
		req := types.ProtectedOpenRequest{
			Symbol:        trade.Symbol,
			NotionalUSD:   trade.Quantity * price,
			Leverage:      trade.Leverage,
			IsCrossMargin: resolveSelectedMarginMode(trade, selectedTrader),
			StopLoss:      trade.StopLoss,
			TakeProfit:    trade.TakeProfit,
			SlipRatio:     slipRatio,
			OrderText:     types.OrderTextManual,
		}
		var res types.ProtectedOpenResult
		var err error
		if trade.Action == "open_long" {
			res, err = opener.OpenLongProtected(req)
		} else {
			res, err = opener.OpenShortProtected(req)
		}
		if err != nil {
			if side, exists, readErr := findOpenPositionForSymbol(underlyingTrader, trade.Symbol); readErr == nil && exists {
				// A8c: a same-side position that appears after a failed open is
				// not proof it came from this request. Nothing is closed or
				// amended; the request stays pending verification and the
				// protection snapshot is reported for a separate check.
				protection := "unknown"
				if reader, ok := underlyingTrader.(interface {
					PositionProtection(string, string) (types.PositionProtection, error)
				}); ok {
					if snapshot, snapErr := reader.PositionProtection(trade.Symbol, side); snapErr == nil {
						protection = string(snapshot.Status)
					}
				}
				return fmt.Errorf("manual protected open failed (%v); a %s position exists on %s but was not proven to come from this request, so nothing was closed (protection=%s, pending verification)",
					err, side, trade.Symbol, protection)
			}
			return err
		}
		if verifyErr := opener.VerifyOrderProtection(trade.Symbol, res.OrderID); verifyErr != nil {
			var closeErr error
			if trade.Action == "open_long" {
				_, closeErr = underlyingTrader.CloseLong(trade.Symbol, 0)
			} else {
				_, closeErr = underlyingTrader.CloseShort(trade.Symbol, 0)
			}
			if closeErr != nil {
				return fmt.Errorf("manual protected open failed verification (%v) and emergency close FAILED: %w", verifyErr, closeErr)
			}
			return fmt.Errorf("manual protected open failed verification; position was closed immediately: %w", verifyErr)
		}
		if res.StopLoss > 0 {
			trade.StopLoss = res.StopLoss
		}
		if res.TakeProfit > 0 {
			trade.TakeProfit = res.TakeProfit
		}
		if res.Contracts != "" {
			trade.Contracts = res.Contracts
		}
		return nil
	case "close_long":
		_, err := underlyingTrader.CloseLong(trade.Symbol, trade.Quantity)
		return err
	case "close_short":
		_, err := underlyingTrader.CloseShort(trade.Symbol, trade.Quantity)
		return err
	case "close_long_partial", "close_short_partial":
		closer, ok := underlyingTrader.(types.PartialCloser)
		if !ok {
			return fmt.Errorf("partial close rejected: exchange adapter does not support partial close")
		}
		side := "long"
		if trade.Action == "close_short_partial" {
			side = "short"
		}
		res, err := closer.ClosePartial(types.PartialCloseRequest{
			Symbol:  trade.Symbol,
			Side:    side,
			Percent: trade.ClosePercent,
		})
		if err != nil {
			return err
		}
		if res.Quantity > 0 {
			trade.Quantity = res.Quantity
		}
		if res.Contracts != "" {
			trade.Contracts = res.Contracts
		}
		return nil
	case "update_stop_loss", "update_take_profit":
		mgr, ok := underlyingTrader.(types.ProtectiveOrderManager)
		if !ok {
			return fmt.Errorf("protection update rejected: exchange adapter does not support protective order management")
		}
		side := strings.ToLower(strings.TrimSpace(trade.PositionSide))
		if side == "" {
			foundSide, exists, err := findOpenPositionForSymbol(underlyingTrader, trade.Symbol)
			if err != nil {
				return fmt.Errorf("failed to inspect open position for %s: %w", trade.Symbol, err)
			}
			if !exists {
				return fmt.Errorf("no open position found for %s", trade.Symbol)
			}
			side = strings.ToLower(strings.TrimSpace(foundSide))
		}
		kind := types.ProtectionStopLoss
		targetPrice := trade.StopLoss
		if trade.Action == "update_take_profit" {
			kind = types.ProtectionTakeProfit
			targetPrice = trade.TakeProfit
		}
		res, err := mgr.UpdateProtection(types.ProtectionUpdateRequest{
			Symbol: trade.Symbol,
			Side:   side,
			Kind:   kind,
			Price:  targetPrice,
		})
		if err != nil {
			if errors.Is(err, types.ErrPositionUnprotected) {
				var closeErr error
				if side == "short" {
					_, closeErr = underlyingTrader.CloseShort(trade.Symbol, 0)
				} else {
					_, closeErr = underlyingTrader.CloseLong(trade.Symbol, 0)
				}
				if closeErr != nil {
					return fmt.Errorf("protection update left position unprotected (%v) and emergency close FAILED: %w", err, closeErr)
				}
				return fmt.Errorf("protection update left position unprotected (%v); position was closed immediately", err)
			}
			return err
		}
		if res.NewPrice > 0 {
			if kind == types.ProtectionStopLoss {
				trade.StopLoss = res.NewPrice
			} else {
				trade.TakeProfit = res.NewPrice
			}
		}
		return nil
	case "set_trailing_stop":
		tm, ok := underlyingTrader.(types.TrailingStopManager)
		if !ok {
			return fmt.Errorf("trailing stop rejected: exchange adapter does not support native trailing stops")
		}
		side := strings.ToLower(strings.TrimSpace(trade.PositionSide))
		if side == "" {
			foundSide, exists, err := findOpenPositionForSymbol(underlyingTrader, trade.Symbol)
			if err != nil {
				return fmt.Errorf("failed to inspect open position for %s: %w", trade.Symbol, err)
			}
			if !exists {
				return fmt.Errorf("no open position found for %s", trade.Symbol)
			}
			side = strings.ToLower(strings.TrimSpace(foundSide))
		}
		res, err := tm.SetTrailingStop(types.TrailingStopRequest{
			Symbol:          trade.Symbol,
			Side:            side,
			CallbackPercent: trade.TrailingOffsetPct,
			ActivationPrice: trade.TrailingActivationPrice,
			PriceType:       trade.TrailingPriceType,
		})
		if err != nil {
			return err
		}
		if res.ActivationPrice > 0 {
			trade.TrailingActivationPrice = res.ActivationPrice
		}
		if res.Contracts != "" {
			trade.Contracts = res.Contracts
		}
		return nil
	case "cancel_trailing_stop":
		tm, ok := underlyingTrader.(types.TrailingStopManager)
		if !ok {
			return fmt.Errorf("cancel trailing stop rejected: exchange adapter does not support native trailing stops")
		}
		side := strings.ToLower(strings.TrimSpace(trade.PositionSide))
		if side == "" {
			if foundSide, exists, err := findOpenPositionForSymbol(underlyingTrader, trade.Symbol); err == nil && exists {
				side = strings.ToLower(strings.TrimSpace(foundSide))
			}
		}
		_, err := tm.CancelTrailingStop(trade.Symbol, side)
		return err
	default:
		return fmt.Errorf("unknown action: %s", trade.Action)
	}
}

func (a *Agent) resolveTradeExecutionContext(trade *TradeAction) (bool, tradeSelectedTrader, tradeUnderlyingTrader, error) {
	if a.traderManager == nil {
		return false, nil, nil, fmt.Errorf("no trader manager available")
	}
	traders := a.traderManager.GetAllTraders()
	if len(traders) == 0 {
		return false, nil, nil, fmt.Errorf("no traders configured")
	}

	wantStock := a.resolveStockSymbol(trade.Symbol)
	if !wantStock && !strings.HasSuffix(strings.ToUpper(trade.Symbol), "USDT") {
		trade.Symbol += "USDT"
	}

	// Honor explicit TraderID when supplied.
	if tid := strings.TrimSpace(trade.TraderID); tid != "" {
		t, ok := traders[tid]
		if !ok || t == nil {
			return wantStock, nil, nil, fmt.Errorf("trader %q not found", tid)
		}
		s := t.GetStatus()
		if running, _ := s["is_running"].(bool); !running {
			return wantStock, nil, nil, fmt.Errorf("trader %q is not running", tid)
		}
		ut := t.GetUnderlyingTrader()
		if ut == nil {
			return wantStock, nil, nil, fmt.Errorf("trader %q has no underlying exchange adapter", tid)
		}
		isAlpaca := t.GetExchange() == "alpaca"
		if wantStock && !isAlpaca {
			return wantStock, nil, nil, fmt.Errorf("trader %q is not a stock trader (Alpaca)", tid)
		}
		if !wantStock && isAlpaca {
			return wantStock, nil, nil, fmt.Errorf("trader %q is a stock trader and cannot execute crypto %s", tid, trade.Symbol)
		}
		return wantStock, t, ut, nil
	}

	// Deterministic selection sorted by trader ID instead of random Go map order.
	ids := make([]string, 0, len(traders))
	for id := range traders {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		t := traders[id]
		s := t.GetStatus()
		running, _ := s["is_running"].(bool)
		if !running {
			continue
		}
		ut := t.GetUnderlyingTrader()
		if ut == nil {
			continue
		}
		exchange := t.GetExchange()
		isAlpaca := exchange == "alpaca"
		if wantStock && !isAlpaca {
			continue
		}
		if !wantStock && isAlpaca {
			continue
		}
		trade.TraderID = id
		return wantStock, t, ut, nil
	}

	if wantStock {
		return true, nil, nil, fmt.Errorf("no running stock trader (Alpaca) found — configure one to trade stocks")
	}
	return false, nil, nil, fmt.Errorf("no running trader supports trade execution")
}

func validateTradeAction(
	trade *TradeAction,
	wantStock bool,
	selectedTrader tradeSelectedTrader,
	underlyingTrader tradeUnderlyingTrader,
) error {
	if trade == nil {
		return fmt.Errorf("trade is required")
	}
	if math.IsNaN(trade.Quantity) || math.IsInf(trade.Quantity, 0) {
		return fmt.Errorf("quantity must be a finite number")
	}
	if !strings.HasPrefix(trade.Action, "open_") {
		switch trade.Action {
		case "close_long_partial", "close_short_partial":
			if math.IsNaN(trade.ClosePercent) || math.IsInf(trade.ClosePercent, 0) || trade.ClosePercent <= 0 || trade.ClosePercent >= 100 {
				return fmt.Errorf("close_percent must be strictly between 0 and 100 (got %.4g); use close_long/close_short for full close", trade.ClosePercent)
			}
			closer, ok := underlyingTrader.(types.PartialCloser)
			if !ok {
				return fmt.Errorf("partial close rejected: exchange adapter does not support partial close")
			}
			side := "long"
			if trade.Action == "close_short_partial" {
				side = "short"
			}
			st, err := closer.PartialCloseStatus(trade.Symbol, side)
			if err != nil {
				return fmt.Errorf("failed to inspect partial close eligibility for %s %s: %w", trade.Symbol, side, err)
			}
			if !st.Supported {
				return fmt.Errorf("partial close unavailable for %s %s: %s", trade.Symbol, side, st.Reason)
			}
			trade.PositionSide = side
		case "update_stop_loss", "update_take_profit":
			mgr, ok := underlyingTrader.(types.ProtectiveOrderManager)
			if !ok {
				return fmt.Errorf("protection update rejected: exchange adapter does not support protective order management")
			}
			targetPrice := trade.StopLoss
			if trade.Action == "update_take_profit" {
				targetPrice = trade.TakeProfit
			}
			if math.IsNaN(targetPrice) || math.IsInf(targetPrice, 0) || targetPrice <= 0 {
				return fmt.Errorf("%s requires a positive target price", trade.Action)
			}
			side, exists, err := findOpenPositionForSymbol(underlyingTrader, trade.Symbol)
			if err != nil {
				return fmt.Errorf("failed to check open position for %s: %w", trade.Symbol, err)
			}
			if !exists {
				return fmt.Errorf("no open position found for %s", trade.Symbol)
			}
			side = strings.ToLower(strings.TrimSpace(side))
			trade.PositionSide = side
			price, err := underlyingTrader.GetMarketPrice(trade.Symbol)
			if err != nil || price <= 0 {
				return fmt.Errorf("failed to fetch market price for %s: %w", trade.Symbol, err)
			}
			trade.EstimatedPrice = price
			if trade.Action == "update_stop_loss" {
				if side == "short" && targetPrice <= price {
					return fmt.Errorf("short stop_loss %.8g must be above current price %.8g", targetPrice, price)
				}
				if side != "short" && targetPrice >= price {
					return fmt.Errorf("long stop_loss %.8g must be below current price %.8g", targetPrice, price)
				}
			} else {
				if side == "short" && targetPrice >= price {
					return fmt.Errorf("short take_profit %.8g must be below current price %.8g", targetPrice, price)
				}
				if side != "short" && targetPrice <= price {
					return fmt.Errorf("long take_profit %.8g must be above current price %.8g", targetPrice, price)
				}
			}
			prot, err := mgr.PositionProtection(trade.Symbol, side)
			if err != nil {
				return fmt.Errorf("failed to read current protection for %s %s: %w", trade.Symbol, side, err)
			}
			allowSLOnlyRestore := trade.Action == "update_take_profit" && prot.Status == types.ProtectionStatusSLOnly && prot.StopLoss > 0
			if !prot.Known && !allowSLOnlyRestore {
				return fmt.Errorf("current protection for %s %s is %s (%s); refusing blind protection update", trade.Symbol, side, prot.Status, prot.Reason)
			}
			// Pre-validate monotonic tightening before asking the user to confirm (matching Gate adapter):
			// SL may only move tighter; TP may only stay or move further (unless healing missing TP).
			if trade.Action == "update_stop_loss" && prot.StopLoss > 0 {
				tol := 1e-9 * math.Max(1, math.Abs(prot.StopLoss))
				if side != "short" && targetPrice < prot.StopLoss-tol {
					return fmt.Errorf("long stop_loss %.8g would loosen current stop %.8g (long stop may only move up)", targetPrice, prot.StopLoss)
				}
				if side == "short" && targetPrice > prot.StopLoss+tol {
					return fmt.Errorf("short stop_loss %.8g would loosen current stop %.8g (short stop may only move down)", targetPrice, prot.StopLoss)
				}
			}
			if trade.Action == "update_take_profit" && prot.TakeProfit > 0 {
				tol := 1e-9 * math.Max(1, math.Abs(prot.TakeProfit))
				if side != "short" && targetPrice < prot.TakeProfit-tol {
					return fmt.Errorf("long take_profit %.8g would move closer than current %.8g (long take profit may only stay or move up)", targetPrice, prot.TakeProfit)
				}
				if side == "short" && targetPrice > prot.TakeProfit+tol {
					return fmt.Errorf("short take_profit %.8g would move closer than current %.8g (short take profit may only stay or move down)", targetPrice, prot.TakeProfit)
				}
			}
		case "set_trailing_stop":
			if _, ok := underlyingTrader.(types.TrailingStopManager); !ok {
				return fmt.Errorf("trailing stop rejected: exchange adapter does not support native trailing stops")
			}
			if math.IsNaN(trade.TrailingOffsetPct) || math.IsInf(trade.TrailingOffsetPct, 0) ||
				trade.TrailingOffsetPct < 0.2 || trade.TrailingOffsetPct > 10.0 {
				return fmt.Errorf("trailing_offset_pct must be in [0.2, 10.0], got %v", trade.TrailingOffsetPct)
			}
			if math.IsNaN(trade.TrailingActivationPrice) || math.IsInf(trade.TrailingActivationPrice, 0) || trade.TrailingActivationPrice < 0 {
				return fmt.Errorf("trailing_activation_price must be 0 or a positive number, got %v", trade.TrailingActivationPrice)
			}
			switch strings.ToLower(strings.TrimSpace(trade.TrailingPriceType)) {
			case "", "mark", "last", "index":
			default:
				return fmt.Errorf("invalid trailing_price_type %q: must be mark, last, or index", trade.TrailingPriceType)
			}
			side, exists, err := findOpenPositionForSymbol(underlyingTrader, trade.Symbol)
			if err != nil {
				return fmt.Errorf("failed to check open position for %s: %w", trade.Symbol, err)
			}
			if !exists {
				return fmt.Errorf("no open position found for %s", trade.Symbol)
			}
			side = strings.ToLower(strings.TrimSpace(side))
			trade.PositionSide = side
			// Safety invariant: hard SL MUST be verified active before arming a trailing stop overlay.
			if mgr, ok := underlyingTrader.(types.ProtectiveOrderManager); ok {
				prot, err := mgr.PositionProtection(trade.Symbol, side)
				if err != nil {
					return fmt.Errorf("failed to verify hard stop loss before setting trailing stop on %s %s: %w", trade.Symbol, side, err)
				}
				if prot.StopLoss <= 0 {
					return fmt.Errorf("cannot arm trailing stop on %s %s without verified active hard stop loss (status=%s)", trade.Symbol, side, prot.Status)
				}
				if trade.TrailingActivationPrice > 0 {
					if side != "short" && trade.TrailingActivationPrice <= prot.StopLoss {
						return fmt.Errorf("long trailing_activation_price %.8g must be above active hard stop loss %.8g", trade.TrailingActivationPrice, prot.StopLoss)
					}
					if side == "short" && trade.TrailingActivationPrice >= prot.StopLoss {
						return fmt.Errorf("short trailing_activation_price %.8g must be below active hard stop loss %.8g", trade.TrailingActivationPrice, prot.StopLoss)
					}
				}
			}
		case "cancel_trailing_stop":
			if _, ok := underlyingTrader.(types.TrailingStopManager); !ok {
				return fmt.Errorf("cancel trailing stop rejected: exchange adapter does not support native trailing stops")
			}
			side, exists, err := findOpenPositionForSymbol(underlyingTrader, trade.Symbol)
			if err != nil {
				return fmt.Errorf("failed to check open position for %s: %w", trade.Symbol, err)
			}
			if !exists {
				return fmt.Errorf("no open position found for %s", trade.Symbol)
			}
			trade.PositionSide = strings.ToLower(strings.TrimSpace(side))
		}
		return nil
	}
	if trade.Quantity <= 0 && trade.NotionalUSD > 0 {
		if math.IsNaN(trade.NotionalUSD) || math.IsInf(trade.NotionalUSD, 0) {
			return fmt.Errorf("notional_usd must be a finite number")
		}
		px, err := underlyingTrader.GetMarketPrice(trade.Symbol)
		if err != nil || px <= 0 {
			return fmt.Errorf("failed to resolve live price to convert notional_usd for %s: %w", trade.Symbol, err)
		}
		trade.Quantity = trade.NotionalUSD / px
	}
	if trade.Quantity <= 0 {
		return fmt.Errorf("quantity must be > 0")
	}
	if trade.Quantity > tradeAbsoluteMaxQuantity {
		return fmt.Errorf("quantity %.4f exceeds hard sanity cap %.0f", trade.Quantity, tradeAbsoluteMaxQuantity)
	}

	price, err := underlyingTrader.GetMarketPrice(trade.Symbol)
	if err != nil {
		return fmt.Errorf("failed to fetch market price for %s: %w", trade.Symbol, err)
	}
	if price <= 0 {
		return fmt.Errorf("invalid market price for %s", trade.Symbol)
	}
	positionValue := trade.Quantity * price
	trade.EstimatedPrice = price
	trade.EstimatedNotional = positionValue

	if positionValue > tradeHardMaxOrderNotionalUSDT {
		return fmt.Errorf("position value %.2f exceeds hard safety cap %.2f USDT", positionValue, tradeHardMaxOrderNotionalUSDT)
	}

	var equity float64
	if selectedTrader != nil {
		accountInfo, err := selectedTrader.GetAccountInfo()
		if err != nil {
			return fmt.Errorf("failed to load trader account info: %w", err)
		}
		equity = toFloat(accountInfo["total_equity"])
		if equity <= 0 {
			equity = toFloat(accountInfo["totalEquity"])
		}
		if equity <= 0 {
			return fmt.Errorf("invalid trader equity for risk validation")
		}
		if positionValue > equity*tradeHardMaxOrderEquityRatio {
			return fmt.Errorf(
				"position value %.2f USDT exceeds hard safety cap %.2f USDT (equity %.2f x %.2f)",
				positionValue,
				equity*tradeHardMaxOrderEquityRatio,
				equity,
				tradeHardMaxOrderEquityRatio,
			)
		}
		if positionValue >= equity*tradeLargeOrderEquityRatio {
			trade.RequiresLargeOrderConfirmation = true
		}
	}
	if positionValue >= tradeLargeOrderNotionalUSDT {
		trade.RequiresLargeOrderConfirmation = true
	}

	if math.IsNaN(trade.StopLoss) || math.IsInf(trade.StopLoss, 0) || trade.StopLoss <= 0 {
		return fmt.Errorf("stop_loss is required and must be positive for %s", trade.Action)
	}
	if math.IsNaN(trade.TakeProfit) || math.IsInf(trade.TakeProfit, 0) || trade.TakeProfit <= 0 {
		return fmt.Errorf("take_profit is required and must be positive for %s", trade.Action)
	}
	if trade.Action == "open_long" {
		if trade.StopLoss >= price {
			return fmt.Errorf("open_long stop_loss %.8g must be below current price %.8g", trade.StopLoss, price)
		}
		if trade.TakeProfit <= price {
			return fmt.Errorf("open_long take_profit %.8g must be above current price %.8g", trade.TakeProfit, price)
		}
	} else {
		if trade.StopLoss <= price {
			return fmt.Errorf("open_short stop_loss %.8g must be above current price %.8g", trade.StopLoss, price)
		}
		if trade.TakeProfit >= price {
			return fmt.Errorf("open_short take_profit %.8g must be below current price %.8g", trade.TakeProfit, price)
		}
	}
	if _, ok := underlyingTrader.(types.ProtectedOpener); !ok {
		return fmt.Errorf("manual open rejected: exchange adapter does not support attached stop-loss/take-profit protection")
	}
	if side, exists, posErr := findOpenPositionForSymbol(underlyingTrader, trade.Symbol); posErr != nil {
		return fmt.Errorf("manual open rejected: failed to check existing positions for %s: %w", trade.Symbol, posErr)
	} else if exists {
		return fmt.Errorf("manual open rejected: %s already has an open %s position (refusing to net or mutate margin mode with an existing position)", trade.Symbol, side)
	}

	if wantStock {
		if trade.Leverage < 0 {
			return fmt.Errorf("leverage must be >= 0")
		}
		return nil
	}

	cfg := store.GetDefaultStrategyConfig("zh")
	if selectedTrader != nil && selectedTrader.GetStrategyConfig() != nil {
		cfg = *selectedTrader.GetStrategyConfig()
	}
	riskControl := cfg.RiskControl

	maxLeverage := riskControl.AltcoinMaxLeverage
	if isMajorTradeSymbol(trade.Symbol) {
		maxLeverage = riskControl.BTCETHMaxLeverage
	}
	if maxLeverage <= 0 {
		maxLeverage = 5
	}
	if trade.Leverage <= 0 {
		return fmt.Errorf("leverage must be > 0")
	}
	if trade.Leverage > maxLeverage {
		return fmt.Errorf("leverage exceeds configured limit (%dx > %dx)", trade.Leverage, maxLeverage)
	}

	// 下单量的下限只有交易所合约的最小张数：适配器能判断时在创建待确认订单前就把关，
	// 而不是等用户确认之后才在下单时被挡下
	if checker, ok := underlyingTrader.(types.OrderSizeChecker); ok {
		if err := checker.CheckOrderSize(trade.Symbol, trade.Quantity); err != nil {
			return err
		}
	}

	// Gate-specific pre-trade risk & execution preview (fail-soft if metadata unavailable;
	// only invoked for real Gate traders so offline unit tests stay hermetic).
	if selectedTraderExchange(selectedTrader) == "gate" {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		detail, err := assistantGetContractDetail(ctx, trade.Symbol)
		cancel()
		if err == nil && detail != nil {
			if detail.InDelisting || (detail.Status != "" && detail.Status != "trading") {
				return fmt.Errorf("Gate contract %s is not tradable (status=%q in_delisting=%v)", detail.Contract, detail.Status, detail.InDelisting)
			}
			if detail.LeverageMin > 0 && float64(trade.Leverage) < detail.LeverageMin {
				return fmt.Errorf("leverage %dx is below Gate contract minimum %.0fx", trade.Leverage, detail.LeverageMin)
			}
			if detail.LeverageMax > 0 && float64(trade.Leverage) > detail.LeverageMax {
				return fmt.Errorf("leverage %dx exceeds Gate contract maximum %.0fx", trade.Leverage, detail.LeverageMax)
			}
			takerFee := detail.TakerFeeRate
			if takerFee <= 0 {
				takerFee = 0.0005
			}
			if detail.QuantoMultiplier > 0 && detail.OrderSizeMin > 0 {
				if cStr, cNotional, cErr := computeGateContractsExact(detail.QuantoMultiplier, detail.OrderSizeMin, price, positionValue); cErr == nil {
					trade.Contracts = cStr
					positionValue = cNotional
					trade.EstimatedNotional = cNotional
				}
			}
			isCross := resolveSelectedMarginMode(trade, selectedTrader)
			slipRatio := trade.SlipRatio
			if slipRatio <= 0 {
				slipRatio = 0.01
			}
			worstEntry := price * (1 + slipRatio)
			if trade.Action == "open_short" {
				worstEntry = price * (1 - slipRatio)
			}
			if detail.MaintenanceRate > 0 && trade.Leverage > 0 {
				buf := 1.0/float64(trade.Leverage) - detail.MaintenanceRate - takerFee
				if buf > 0 {
					var estLiq float64
					if trade.Action == "open_long" {
						estLiq = worstEntry * (1 - buf)
						if estLiq > 0 && !isCross && trade.StopLoss <= estLiq {
							return fmt.Errorf("isolated %dx stop_loss %.8g is at/below estimated liquidation price %.8g; tighten stop_loss or lower leverage", trade.Leverage, trade.StopLoss, estLiq)
						}
					} else {
						estLiq = worstEntry * (1 + buf)
						if !isCross && trade.StopLoss >= estLiq {
							return fmt.Errorf("isolated %dx stop_loss %.8g is at/above estimated liquidation price %.8g; tighten stop_loss or lower leverage", trade.Leverage, trade.StopLoss, estLiq)
						}
					}
					trade.EstLiqPrice = roundAgentFloat(estLiq, 6)
				}
			}
			rtFee := positionValue * takerFee * 2
			riskDist := math.Abs(price - trade.StopLoss)
			rewardDist := math.Abs(trade.TakeProfit - price)
			lossUSD := positionValue * (riskDist / price)
			rewardUSD := positionValue * (rewardDist / price)
			trade.MaxLossAtStopUSD = roundAgentFloat(lossUSD, 4)
			trade.RoundTripFeeUSD = roundAgentFloat(rtFee, 4)
			if lossUSD+rtFee > 0 {
				trade.NetRR = roundAgentFloat((rewardUSD-rtFee)/(lossUSD+rtFee), 2)
			}
		}
	}

	return nil
}

func isBTCETHSymbol(symbol string) bool {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	return strings.HasPrefix(symbol, "BTC") || strings.HasPrefix(symbol, "ETH")
}

// isMajorTradeSymbol marks BTC/ETH crypto perps as the higher leverage tier
// for the chat-execute path.
func isMajorTradeSymbol(symbol string) bool {
	return isBTCETHSymbol(symbol)
}

// manualProtectedTradeNotice 手动随单保护开仓说明：必须附带止损止盈，下单备注为 t-nofx-manual，
// 保留用户指定数量与大额确认机制，且不会被自动交易员接管或平仓（D40）。
func manualProtectedTradeNotice(trade *TradeAction, lang string) string {
	if lang == "zh" {
		return fmt.Sprintf(
			"\n🛡️ 手动保护开仓（备注 `%s`）：随单附带止损 %.8g / 止盈 %.8g 并成交后核验；"+
				"保留你指定的数量与大额确认机制（不套用自动 2%% 缩量），且不会被自动交易员接管或平仓。\n",
			types.OrderTextManual, trade.StopLoss, trade.TakeProfit)
	}
	return fmt.Sprintf(
		"\n🛡️ Protected manual open (order tag `%s`): attached SL %.8g / TP %.8g verified after fill; "+
			"your chosen quantity and large-order confirmation are preserved (no auto 2%% resizing), "+
			"and auto-traders will not take over or close this position.\n",
		types.OrderTextManual, trade.StopLoss, trade.TakeProfit)
}

// formatTradeConfirmation creates a confirmation message for a pending trade.
func formatTradeConfirmation(trade *TradeAction, lang string) string {
	actionNames := map[string]string{
		"open_long":            "做多 (Long)",
		"open_short":           "做空 (Short)",
		"close_long":           "平多 (Close Long)",
		"close_short":          "平空 (Close Short)",
		"close_long_partial":   "分批平多 (Partial Close Long)",
		"close_short_partial":  "分批平空 (Partial Close Short)",
		"update_stop_loss":     "调整止损 (Update Stop Loss)",
		"update_take_profit":   "调整止盈 (Update Take Profit)",
		"set_trailing_stop":    "设置原生追踪止损 (Set Trailing Stop)",
		"cancel_trailing_stop": "取消追踪止损 (Cancel Trailing Stop)",
	}

	symbol := trade.Symbol
	if strings.HasSuffix(symbol, "USDT") {
		symbol = strings.TrimSuffix(symbol, "USDT")
	}
	actionName := actionNames[trade.Action]
	if actionName == "" {
		actionName = trade.Action
	}

	if lang == "zh" {
		msg := fmt.Sprintf("⚠️ **交易确认**\n\n"+
			"操作: %s\n"+
			"品种: %s\n", actionName, symbol)
		if trade.Quantity > 0 {
			msg += fmt.Sprintf("数量: %.4f\n", trade.Quantity)
		}
		if trade.ClosePercent > 0 {
			msg += fmt.Sprintf("分批平仓比例: %.1f%%\n", trade.ClosePercent)
		}
		if trade.Leverage > 0 {
			msg += fmt.Sprintf("杠杆: %dx\n", trade.Leverage)
		}
		if trade.Contracts != "" {
			msg += fmt.Sprintf("合约张数: %s\n", trade.Contracts)
		}
		if trade.EstimatedNotional > 0 {
			msg += fmt.Sprintf("估算仓位价值: %.2f USDT\n", trade.EstimatedNotional)
		}
		if trade.Action == "update_stop_loss" && trade.StopLoss > 0 {
			msg += fmt.Sprintf("目标止损价: %.8g\n", trade.StopLoss)
		}
		if trade.Action == "update_take_profit" && trade.TakeProfit > 0 {
			msg += fmt.Sprintf("目标止盈价: %.8g\n", trade.TakeProfit)
		}
		if trade.Action == "set_trailing_stop" {
			act := "立即激活"
			if trade.TrailingActivationPrice > 0 {
				act = fmt.Sprintf("%.8g", trade.TrailingActivationPrice)
			}
			pt := trade.TrailingPriceType
			if pt == "" {
				pt = "mark"
			}
			msg += fmt.Sprintf("追踪回调: %.2f%% | 激活价: %s | 触发价类型: %s（保留原有硬止损/止盈）\n", trade.TrailingOffsetPct, act, pt)
		}
		if trade.MaxLossAtStopUSD > 0 {
			msg += fmt.Sprintf("止损最大亏损: %.2f USDT | 估算往返手续费: %.2f USDT | 净盈亏比: %.2fR\n",
				trade.MaxLossAtStopUSD, trade.RoundTripFeeUSD, trade.NetRR)
		}
		if trade.EstLiqPrice > 0 {
			msg += fmt.Sprintf("估算强平参考价: %.8g\n", trade.EstLiqPrice)
		}
		if strings.HasPrefix(trade.Action, "open_") {
			msg += manualProtectedTradeNotice(trade, lang)
		}
		if trade.RequiresLargeOrderConfirmation {
			msg += fmt.Sprintf("\n⚠️ 该订单已触发大额风控，请发送 `"+tradeLargeOrderConfirmCommandZH+"` 执行交易，或忽略取消。", trade.ID)
			return msg
		}
		msg += fmt.Sprintf("\n发送 `确认 %s` 执行交易，或忽略取消。", trade.ID)
		return msg
	}

	msg := fmt.Sprintf("⚠️ **Trade Confirmation**\n\n"+
		"Action: %s\n"+
		"Symbol: %s\n", actionName, symbol)
	if trade.Quantity > 0 {
		msg += fmt.Sprintf("Quantity: %.4f\n", trade.Quantity)
	}
	if trade.ClosePercent > 0 {
		msg += fmt.Sprintf("Close percent: %.1f%%\n", trade.ClosePercent)
	}
	if trade.Leverage > 0 {
		msg += fmt.Sprintf("Leverage: %dx\n", trade.Leverage)
	}
	if trade.Contracts != "" {
		msg += fmt.Sprintf("Contracts: %s\n", trade.Contracts)
	}
	if trade.EstimatedNotional > 0 {
		msg += fmt.Sprintf("Estimated notional: %.2f USDT\n", trade.EstimatedNotional)
	}
	if trade.Action == "update_stop_loss" && trade.StopLoss > 0 {
		msg += fmt.Sprintf("Target stop-loss: %.8g\n", trade.StopLoss)
	}
	if trade.Action == "update_take_profit" && trade.TakeProfit > 0 {
		msg += fmt.Sprintf("Target take-profit: %.8g\n", trade.TakeProfit)
	}
	if trade.Action == "set_trailing_stop" {
		act := "immediate"
		if trade.TrailingActivationPrice > 0 {
			act = fmt.Sprintf("%.8g", trade.TrailingActivationPrice)
		}
		pt := trade.TrailingPriceType
		if pt == "" {
			pt = "mark"
		}
		msg += fmt.Sprintf("Trailing callback: %.2f%% | Activation: %s | Price type: %s (hard SL/TP preserved)\n", trade.TrailingOffsetPct, act, pt)
	}
	if trade.MaxLossAtStopUSD > 0 {
		msg += fmt.Sprintf("Max loss at stop: %.2f USDT | Est round-trip fee: %.2f USDT | Net R:R: %.2fR\n",
			trade.MaxLossAtStopUSD, trade.RoundTripFeeUSD, trade.NetRR)
	}
	if trade.EstLiqPrice > 0 {
		msg += fmt.Sprintf("Est liquidation ref: %.8g\n", trade.EstLiqPrice)
	}
	if strings.HasPrefix(trade.Action, "open_") {
		msg += manualProtectedTradeNotice(trade, lang)
	}
	if trade.RequiresLargeOrderConfirmation {
		msg += fmt.Sprintf("\n⚠️ This order triggered high-risk protection. Send `"+tradeLargeOrderConfirmCommandEN+"` to execute, or ignore to cancel.", trade.ID)
		return msg
	}
	msg += fmt.Sprintf("\nSend `confirm %s` to execute, or ignore to cancel.", trade.ID)
	return msg
}

// handleTradeConfirmation processes a trade confirmation message.
func (a *Agent) handleTradeConfirmation(ctx context.Context, userID int64, text, lang string) (string, bool) {
	if _, isProposal := parseProposalTextIntent(text); isProposal {
		return "", false
	}

	upper := strings.ToUpper(strings.TrimSpace(text))

	var tradeID string
	largeConfirm := false
	if strings.HasPrefix(upper, "确认大额 ") || strings.HasPrefix(upper, "CONFIRM LARGE ") {
		largeConfirm = true
		parts := strings.Fields(text)
		if len(parts) >= 2 {
			tradeID = parts[len(parts)-1]
		}
	} else if strings.HasPrefix(upper, "确认 ") || strings.HasPrefix(upper, "CONFIRM ") {
		parts := strings.Fields(text)
		if len(parts) >= 2 {
			tradeID = parts[1]
		}
	}

	if tradeID == "" {
		return "", false
	}

	if a.pending == nil {
		return "", false
	}

	trade := a.pending.Get(tradeID)
	if trade == nil {
		if lang == "zh" {
			return "❌ 交易已过期或不存在。", true
		}
		return "❌ Trade expired or not found.", true
	}
	if trade.RequiresLargeOrderConfirmation && !largeConfirm {
		if lang == "zh" {
			return fmt.Sprintf("⚠️ 这是一笔大额订单，请发送 `"+tradeLargeOrderConfirmCommandZH+"` 继续执行。", trade.ID), true
		}
		return fmt.Sprintf("⚠️ This is a high-risk order. Send `"+tradeLargeOrderConfirmCommandEN+"` to continue.", trade.ID), true
	}

	a.pending.Remove(tradeID)
	trade.Status = "confirmed"

	a.logger.Info("executing trade",
		slog.String("id", trade.ID),
		slog.String("action", trade.Action),
		slog.String("symbol", trade.Symbol),
		slog.Float64("quantity", trade.Quantity),
	)

	err := a.executeTrade(ctx, trade, largeConfirm)
	if err != nil {
		trade.Status = "failed"
		trade.Error = err.Error()
		if lang == "zh" {
			return fmt.Sprintf("❌ 交易执行失败: %s", err.Error()), true
		}
		return fmt.Sprintf("❌ Trade execution failed: %s", err.Error()), true
	}

	trade.Status = "executed"
	symbol := trade.Symbol
	if strings.HasSuffix(symbol, "USDT") {
		symbol = strings.TrimSuffix(symbol, "USDT")
	}
	actionEmoji := "📈"
	if strings.Contains(trade.Action, "short") {
		actionEmoji = "📉"
	}
	if strings.Contains(trade.Action, "close") {
		actionEmoji = "✅"
	}

	qtyStr := ""
	if trade.Quantity > 0 {
		qtyStr = fmt.Sprintf(" %.4f", trade.Quantity)
	}

	if lang == "zh" {
		return fmt.Sprintf("%s 交易已执行！\n%s %s%s", actionEmoji, trade.Action, symbol, qtyStr), true
	}
	return fmt.Sprintf("%s Trade executed!\n%s %s%s", actionEmoji, trade.Action, symbol, qtyStr), true
}

// marshals trade action to JSON for embedding in responses
func marshalTradeAction(trade *TradeAction) string {
	b, _ := json.Marshal(trade)
	return string(b)
}
