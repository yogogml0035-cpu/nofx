package agent

import (
	"context"
	"fmt"
	"math"
	"nofx/canonical"
	"nofx/store"
	"nofx/trader/types"
	"strings"
	"time"
)

const (
	tradeAbsoluteMaxQuantity      = 1_000_000.0
	tradeLargeOrderNotionalUSDT   = 5_000.0
	tradeHardMaxOrderNotionalUSDT = 100_000.0
	tradeLargeOrderEquityRatio    = 0.25
	tradeHardMaxOrderEquityRatio  = 1.00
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
