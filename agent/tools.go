package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"nofx/kernel"
	"nofx/market"
	"nofx/mcp"
	"nofx/safe"
	"nofx/security"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/aster"
	"nofx/trader/binance"
	"nofx/trader/bitget"
	"nofx/trader/bybit"
	"nofx/trader/gate"
	"nofx/trader/indodax"
	"nofx/trader/kucoin"
	"nofx/trader/lighter"
	"nofx/trader/okx"
	"nofx/trader/types"
)

// cachedTools holds the static tool definitions (built once, reused per message).
var cachedTools = buildAgentTools()

var (
	traderInitialBalanceFetcher = defaultTraderInitialBalanceFetcher
)

// agentTools returns the tools available to the LLM for autonomous action.
func agentTools() []mcp.Tool { return cachedTools }

// plannerToolsForText returns the tools the LLM can call on this turn.
//
// Historically this filtered tools to a "domain" inferred from the user's
// text (asking about "market" hid trader tools, etc.). The intent was to
// keep prompts small for older models, but it made cross-domain reasoning
// structurally impossible — e.g. "BTC dropped, how much am I losing?" needs
// BOTH market AND position tools. Modern LLMs handle 22-tool surfaces fine,
// and the agent-feels-blind-and-useless symptom is worse than any prompt
// bloat. We now always expose the full toolset.
//
// `compactStrategy` still trims the giant strategy schema for non-mutation
// intents (it's a 117-line nested schema; only worth showing in full when
// the user is actually editing strategy config).
func plannerToolsForText(text string) []mcp.Tool {
	compactStrategy := !looksLikeStrategyMutationIntent(text)
	names := plannerToolNamesForDomain("__all__")
	return toolsByName(names, compactStrategy)
}

func plannerToolDomainForText(text string) string {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return "general"
	}
	if containsAny(lower, []string{"诊断", "排查", "为什么", "为啥", "失败", "报错", "异常", "停止", "没下单", "failed", "error", "diagnose", "debug", "logs", "stopped", "not trading"}) {
		return "diagnosis"
	}
	if hasExplicitManagementDomainCue(text, "exchange") || containsAny(lower, []string{"交易所", "exchange", "apikey", "secret", "passphrase", "wallet address", "api凭证"}) {
		return "exchange"
	}
	if hasExplicitManagementDomainCue(text, "model") || containsAny(lower, []string{"ai model", "模型", "provider", "api key", "custom_model", "custom api"}) {
		return "model"
	}
	if hasExplicitManagementDomainCue(text, "strategy") || containsAny(lower, []string{"策略", "strategy", "选币", "止盈", "止损", "杠杆", "风控", "risk control"}) {
		return "strategy"
	}
	if hasExplicitManagementDomainCue(text, "trader") || containsAny(lower, []string{"交易员", "trader", "启动", "停止交易员", "扫描间隔"}) {
		return "trader"
	}
	if containsAny(lower, []string{"余额", "资产", "仓位", "持仓", "订单", "成交", "交易历史", "balance", "position", "positions", "trade history", "account", "钱包", "wallet"}) {
		return "account"
	}
	if containsAny(lower, []string{"行情", "价格", "k线", "kline", "market", "price", "btc", "eth", "sol", "usdt", "股票", "stock"}) {
		return "market"
	}
	return "general"
}

func plannerToolNamesForDomain(domain string) []string {
	// Full toolset — exposed in every turn so the LLM can cross-domain reason.
	// The `__all__` sentinel is the canonical "give me everything" entry; older
	// domain switches are kept for callers that explicitly request a subset.
	all := []string{
		// Account / lifecycle state
		"get_preferences", "manage_preferences",
		"get_workspace_summary", "get_trader_protection_status", "get_trader_memory",
		"get_decisions", "get_backend_logs",
		"get_exchange_configs", "manage_exchange_config",
		"get_model_configs", "manage_model_config",
		"get_strategies", "manage_strategy",
		"manage_trader",
		"get_balance", "get_positions", "get_trade_history",
		"get_candidate_coins",
		"get_watchlist", "manage_watchlist",
		"manage_watchpoints",
		// Trade execution & simulation
		"analyze_trade_setup", "simulate_trade_plan", "execute_trade",
		// Market data, microstructure & intelligence
		"get_market_snapshot", "get_market_price", "get_kline", "get_order_book_and_flow", "get_market_intelligence", "search_stock",
	}
	switch domain {
	case "__all__", "":
		return all
	case "market":
		return []string{"analyze_trade_setup", "get_market_snapshot", "get_market_price", "get_kline", "get_order_book_and_flow", "get_market_intelligence", "simulate_trade_plan", "search_stock"}
	case "account":
		return []string{"get_workspace_summary", "get_trader_protection_status", "get_trader_memory", "get_balance", "get_positions", "get_trade_history", "get_exchange_configs", "manage_watchpoints"}
	case "trader":
		return []string{"get_workspace_summary", "get_trader_protection_status", "get_trader_memory", "get_model_configs", "get_exchange_configs", "get_strategies", "manage_trader", "manage_watchpoints"}
	case "model":
		return []string{"get_model_configs", "manage_model_config"}
	case "exchange":
		return []string{"get_exchange_configs", "manage_exchange_config"}
	case "strategy":
		return []string{"get_strategies", "manage_strategy"}
	case "diagnosis":
		return []string{"get_workspace_summary", "get_trader_protection_status", "get_trader_memory", "get_decisions", "get_backend_logs", "get_model_configs", "get_exchange_configs", "get_strategies", "manage_trader"}
	default:
		return all
	}
}

func toolsByName(names []string, compactStrategy bool) []mcp.Tool {
	if len(names) == 0 {
		return nil
	}
	byName := make(map[string]mcp.Tool, len(cachedTools))
	for _, tool := range cachedTools {
		byName[tool.Function.Name] = tool
	}
	out := make([]mcp.Tool, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		tool, ok := byName[name]
		if !ok {
			continue
		}
		if compactStrategy && name == "manage_strategy" {
			tool = compactManageStrategyTool(tool)
		}
		out = append(out, tool)
	}
	return out
}

func compactManageStrategyTool(tool mcp.Tool) mcp.Tool {
	tool.Function.Description = "List, query, delete, duplicate, create, or update strategy templates. Planning schema is compact; use action plus strategy_id/name/description/lang, and include config only when the user explicitly provides strategy config fields."
	tool.Function.Parameters = map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action":      map[string]any{"type": "string", "enum": []string{"list", "create", "update", "delete", "duplicate", "get_default_config"}},
			"strategy_id": map[string]any{"type": "string"},
			"name":        map[string]any{"type": "string"},
			"description": map[string]any{"type": "string"},
			"lang":        map[string]any{"type": "string", "enum": []string{"zh", "en"}},
			"config":      map[string]any{"type": "object", "description": "Strategy config patch. Use precise field paths/objects from the user request; omit when listing/querying/deleting/duplicating."},
		},
		"required": []string{"action"},
	}
	return tool
}

func looksLikeStrategyMutationIntent(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	return hasExplicitManagementDomainCue(text, "strategy") &&
		containsAny(lower, []string{"创建", "新建", "创一个", "创个", "建一个", "修改", "更新", "编辑", "调整", "配置", "create", "new", "update", "edit", "configure"})
}

func normalizedEntityName(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func sameEntityName(a, b string) bool {
	return normalizedEntityName(a) != "" && normalizedEntityName(a) == normalizedEntityName(b)
}

func (a *Agent) ensureUniqueModelName(storeUserID, name, excludeID string) error {
	models, err := a.store.AIModel().List(storeUserID)
	if err != nil {
		return err
	}
	for _, model := range models {
		if model == nil || strings.TrimSpace(model.ID) == strings.TrimSpace(excludeID) {
			continue
		}
		if sameEntityName(model.Name, name) {
			return fmt.Errorf("model name %q already exists", strings.TrimSpace(name))
		}
	}
	return nil
}

func (a *Agent) findModelByProvider(storeUserID, provider string) (*store.AIModel, error) {
	models, err := a.store.AIModel().List(storeUserID)
	if err != nil {
		return nil, err
	}
	normalizedProvider := strings.ToLower(strings.TrimSpace(provider))
	var matches []*store.AIModel
	for _, model := range models {
		if model == nil {
			continue
		}
		if strings.ToLower(strings.TrimSpace(model.Provider)) == normalizedProvider {
			matches = append(matches, model)
		}
	}
	switch len(matches) {
	case 0:
		return nil, nil
	case 1:
		return matches[0], nil
	default:
		ids := make([]string, 0, len(matches))
		for _, model := range matches {
			ids = append(ids, model.ID)
		}
		return nil, fmt.Errorf("provider %q matches multiple models (%s); specify model_id", provider, strings.Join(ids, ", "))
	}
}

func (a *Agent) ensureUniqueExchangeAccountName(storeUserID, accountName, excludeID string) error {
	exchanges, err := a.store.Exchange().List(storeUserID)
	if err != nil {
		return err
	}
	for _, exchange := range exchanges {
		if exchange == nil || strings.TrimSpace(exchange.ID) == strings.TrimSpace(excludeID) {
			continue
		}
		if sameEntityName(exchange.AccountName, accountName) {
			return fmt.Errorf("exchange account name %q already exists", strings.TrimSpace(accountName))
		}
	}
	return nil
}

func (a *Agent) ensureUniqueStrategyName(storeUserID, name, excludeID string) error {
	strategies, err := a.store.Strategy().List(storeUserID)
	if err != nil {
		return err
	}
	for _, strategy := range strategies {
		if strategy == nil || strings.TrimSpace(strategy.ID) == strings.TrimSpace(excludeID) {
			continue
		}
		if sameEntityName(strategy.Name, name) {
			return fmt.Errorf("strategy name %q already exists", strings.TrimSpace(name))
		}
	}
	return nil
}

func (a *Agent) ensureUniqueTraderName(storeUserID, name, excludeID string) error {
	traders, err := a.store.Trader().List(storeUserID)
	if err != nil {
		return err
	}
	for _, trader := range traders {
		if trader == nil || strings.TrimSpace(trader.ID) == strings.TrimSpace(excludeID) {
			continue
		}
		if sameEntityName(trader.Name, name) {
			return fmt.Errorf("trader name %q already exists", strings.TrimSpace(name))
		}
	}
	return nil
}

func stringArraySchema(description string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": description,
		"items":       map[string]any{"type": "string"},
	}
}

func intArraySchema(description string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": description,
		"items":       map[string]any{"type": "number"},
	}
}

func strategyConfigSchema() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Full or partial strategy config. Only include the fields you want to create or update.",
		"properties": map[string]any{
			"strategy_type": map[string]any{"type": "string", "enum": []string{"ai_trading", "grid_trading"}, "description": "Top-level discriminator. ai_trading must use ai_config only. grid_trading must use grid_config only."},
			"language":      map[string]any{"type": "string", "enum": []string{"zh", "en"}},
			"ai_config": map[string]any{
				"type":        "object",
				"description": "AI trading only. Do not include this for grid_trading.",
				"properties": map[string]any{
					"coin_source": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"static_coins":   stringArraySchema("Hand-picked Gate USDT perpetual symbols such as BTCUSDT or ETHUSDT. Manual page allows at most 10."),
							"excluded_coins": stringArraySchema("Coin symbols to exclude from the candidate list."),
						},
					},
					"market_context": map[string]any{
						"type":        "object",
						"description": "Optional market environment context injected into the AI decision prompt. All default to false (off).",
						"properties": map[string]any{
							"overview":       map[string]any{"type": "boolean", "description": "Inject market overview (total cap, volume, BTC price/dominance, altcoin season)."},
							"fear_greed":     map[string]any{"type": "boolean", "description": "Inject fear & greed index with server-derived 24h change."},
							"news_sentiment": map[string]any{"type": "boolean", "description": "Inject BTC news headlines and social sentiment score."},
						},
					},
					"indicators": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"klines": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"primary_timeframe":      map[string]any{"type": "string", "enum": []string{"10s", "1m", "5m", "15m", "30m", "1h", "4h", "8h", "1d", "7d", "1w", "30d"}},
									"primary_count":          map[string]any{"type": "number", "minimum": 10, "maximum": 2000, "description": "Manual page range 10-2000 (Gate candlesticks per-query ceiling)."},
									"longer_timeframe":       map[string]any{"type": "string"},
									"longer_count":           map[string]any{"type": "number"},
									"enable_multi_timeframe": map[string]any{"type": "boolean"},
									"selected_timeframes":    stringArraySchema("Selected analysis timeframes. Allowed values: 10s, 1m, 5m, 15m, 30m, 1h, 4h, 8h, 1d, 7d, 1w, 30d. Manual page allows at most 4."),
								},
							},
							"enable_raw_klines":   map[string]any{"type": "boolean"},
							"enable_ema":          map[string]any{"type": "boolean"},
							"enable_macd":         map[string]any{"type": "boolean"},
							"enable_rsi":          map[string]any{"type": "boolean"},
							"enable_atr":          map[string]any{"type": "boolean"},
							"enable_boll":         map[string]any{"type": "boolean"},
							"enable_volume":       map[string]any{"type": "boolean"},
							"enable_oi":           map[string]any{"type": "boolean"},
							"enable_funding_rate": map[string]any{"type": "boolean"},
							"ema_periods":         intArraySchema("EMA periods such as [20,50]."),
							"rsi_periods":         intArraySchema("RSI periods such as [7,14]."),
							"atr_periods":         intArraySchema("ATR periods such as [14]."),
							"boll_periods":        intArraySchema("BOLL periods such as [20]."),
						},
					},
					"custom_prompt": map[string]any{"type": "string"},
					"risk_control": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"btc_eth_max_leverage":  map[string]any{"type": "number", "minimum": 1, "maximum": 20},
							"altcoin_max_leverage":  map[string]any{"type": "number", "minimum": 1, "maximum": 20},
							"min_risk_reward_ratio": map[string]any{"type": "number", "minimum": 1, "maximum": 10, "description": "Manual page range 1-10, step 0.5."},
							"min_confidence":        map[string]any{"type": "number", "minimum": 50, "maximum": 100, "description": "Manual page range 50-100."},
						},
					},
					"prompt_sections": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"role_definition":   map[string]any{"type": "string"},
							"trading_frequency": map[string]any{"type": "string"},
							"entry_standards":   map[string]any{"type": "string"},
							"decision_process":  map[string]any{"type": "string"},
						},
					},
				},
			},
			"grid_config": map[string]any{
				"description": "Grid trading only. Do not include this for ai_trading.",
				"type":        "object",
				"properties": map[string]any{
					"symbol":                  map[string]any{"type": "string", "enum": []string{"BTCUSDT", "ETHUSDT", "SOLUSDT", "BNBUSDT", "XRPUSDT", "DOGEUSDT"}, "description": "Manual page dropdown options for grid trading symbols."},
					"grid_count":              map[string]any{"type": "number", "minimum": 5, "maximum": 50, "description": "Manual page range 5-50."},
					"total_investment":        map[string]any{"type": "number", "minimum": 100, "description": "User's actual capital/margin budget for the grid strategy, not leveraged notional exposure. Minimum 100 USDT."},
					"leverage":                map[string]any{"type": "number", "minimum": 1, "maximum": 5, "description": "Manual page range 1-5."},
					"upper_price":             map[string]any{"type": "number"},
					"lower_price":             map[string]any{"type": "number"},
					"use_atr_bounds":          map[string]any{"type": "boolean"},
					"atr_multiplier":          map[string]any{"type": "number", "minimum": 1, "maximum": 5, "description": "Manual page range 1-5, step 0.5."},
					"distribution":            map[string]any{"type": "string", "enum": []string{"uniform", "gaussian", "pyramid"}},
					"max_drawdown_pct":        map[string]any{"type": "number", "minimum": 5, "maximum": 50, "description": "Manual page range 5-50."},
					"stop_loss_pct":           map[string]any{"type": "number", "minimum": 1, "maximum": 20, "description": "Manual page range 1-20."},
					"daily_loss_limit_pct":    map[string]any{"type": "number", "minimum": 1, "maximum": 30, "description": "Manual page range 1-30."},
					"use_maker_only":          map[string]any{"type": "boolean"},
					"enable_direction_adjust": map[string]any{"type": "boolean"},
					"direction_bias_ratio":    map[string]any{"type": "number", "minimum": 0.55, "maximum": 0.9, "description": "Manual page range 0.55-0.90 (shown as 55%-90%)."},
				},
			},
		},
	}
}

func modelConfigFieldsSchema() map[string]any {
	return map[string]any{
		"model_id": map[string]any{
			"type":        "string",
			"description": "Existing model id for update/delete, or the desired id for create.",
		},
		"provider": map[string]any{
			"type":        "string",
			"description": "Provider slug such as openai, claude, gemini, deepseek, qwen, kimi, grok, or minimax.",
		},
		"name": map[string]any{
			"type":        "string",
			"description": "Display name for the model binding.",
		},
		"enabled": map[string]any{
			"type":        "boolean",
			"description": "Whether this model binding is enabled.",
		},
		"api_key": map[string]any{
			"type":        "string",
			"description": "Provider credential (API key). Sensitive and never returned in full.",
		},
		"custom_api_url": map[string]any{
			"type":        "string",
			"description": "Custom API base URL or endpoint override. Optional for standard providers.",
		},
		"custom_model_name": map[string]any{
			"type":        "string",
			"description": "Actual upstream model name to send to the provider. Optional when the provider has a default model.",
		},
		"reasoning_effort": map[string]any{
			"type":        "string",
			"enum":        []string{"low", "medium", "high", "xhigh", "max"},
			"description": "How long the model may think before answering. Higher levels consume more of the output-token budget.",
		},
		"context_window": map[string]any{
			"type":        "integer",
			"description": "Model context window in tokens (prompt + completion). New models default to 1000000; updates that omit it keep the stored value. Must be greater than 0 and at least max_output_tokens.",
		},
		"max_output_tokens": map[string]any{
			"type":        "integer",
			"description": "Per-request output cap in tokens, including hidden thinking. New models default to 65536; updates that omit it keep the stored value. Requests use the smaller of this and AI_MAX_TOKENS when set, and the effort floor is truncated by it. Must be greater than 0 and not exceed context_window.",
		},
	}
}

func exchangeConfigFieldsSchema() map[string]any {
	return map[string]any{
		"exchange_id": map[string]any{
			"type":        "string",
			"description": "Existing exchange account id. Required for update and delete.",
		},
		"exchange_type": map[string]any{
			"type":        "string",
			"description": "Exchange type such as binance, bybit, okx, bitget, gate, kucoin, aster, lighter, or indodax.",
		},
		"account_name": map[string]any{
			"type":        "string",
			"description": "User-visible account name like Main, Testnet, or Mom Account.",
		},
		"enabled": map[string]any{
			"type":        "boolean",
			"description": "Whether this exchange binding should be enabled.",
		},
		"api_key":                     map[string]any{"type": "string", "description": "API key for CEX-style exchanges."},
		"secret_key":                  map[string]any{"type": "string", "description": "Secret key for CEX-style exchanges."},
		"passphrase":                  map[string]any{"type": "string", "description": "Optional passphrase, required by exchanges like OKX, Bitget, and KuCoin."},
		"testnet":                     map[string]any{"type": "boolean", "description": "Whether to use the exchange testnet/sandbox."},
		"aster_user":                  map[string]any{"type": "string", "description": "Aster user address."},
		"aster_signer":                map[string]any{"type": "string", "description": "Aster signer address."},
		"aster_private_key":           map[string]any{"type": "string", "description": "Aster private key."},
		"lighter_wallet_addr":         map[string]any{"type": "string", "description": "LIGHTER wallet address."},
		"lighter_private_key":         map[string]any{"type": "string", "description": "LIGHTER private key."},
		"lighter_api_key_private_key": map[string]any{"type": "string", "description": "LIGHTER API key private key."},
		"lighter_api_key_index":       map[string]any{"type": "number", "description": "LIGHTER API key index."},
	}
}

func traderConfigFieldsSchema() map[string]any {
	return map[string]any{
		"trader_id": map[string]any{
			"type":        "string",
			"description": "Required for update, delete, start, and stop.",
		},
		"name":                  map[string]any{"type": "string", "description": "Trader display name. Required for create."},
		"ai_model_id":           map[string]any{"type": "string", "description": "Bound AI model id."},
		"exchange_id":           map[string]any{"type": "string", "description": "Bound exchange id."},
		"strategy_id":           map[string]any{"type": "string", "description": "Bound strategy id."},
		"scan_interval_minutes": map[string]any{"type": "number", "description": "Decision scan interval in minutes (3-60). Decisions run at this interval; when it matches a K-line period (5/15/30/60 minutes), a decision starts 5 seconds after that candle closes. The strategy primary timeframe is analysis input only and does not throttle the cadence. Grid cycles are capped at 5 minutes."},
		"is_cross_margin":       map[string]any{"type": "boolean", "description": "Whether cross margin is enabled."},
	}
}

func buildAgentTools() []mcp.Tool {
	return []mcp.Tool{
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_preferences",
				Description: "Get all persistent user preferences that the agent should remember long-term.",
				Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "manage_preferences",
				Description: "Add, update, or delete a persistent user preference. Use this when the user asks to remember something long-term, change an existing long-term preference, or remove one.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"action": map[string]any{
							"type":        "string",
							"enum":        []string{"add", "update", "delete"},
							"description": "What to do with the persistent preference.",
						},
						"text": map[string]any{
							"type":        "string",
							"description": "The new preference text. Required for add and update.",
						},
						"match": map[string]any{
							"type":        "string",
							"description": "How to find the existing preference to update or delete. Can be an id or distinctive text like '每天8点'.",
						},
					},
					"required": []string{"action"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_backend_logs",
				Description: "Get recent backend log lines for a trader diagnosis. Prefer this when the user asks why a specific trader failed, stopped, or behaved unexpectedly. Returns recent matching log lines for the authenticated user's trader. You can identify the trader by name or id — name is preferred when the user provides it.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"trader_id":   map[string]any{"type": "string", "description": "Trader id to diagnose."},
						"trader_name": map[string]any{"type": "string", "description": "Trader name to diagnose. Used to look up the trader when id is not known."},
						"limit":       map[string]any{"type": "number", "description": "Maximum number of recent log lines to return. Default 30."},
						"errors_only": map[string]any{"type": "boolean", "description": "When true, only return error-like log lines. Default true."},
					},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_workspace_summary",
				Description: "Get a zero-REST multi-trader workspace summary for the current user, including owned traders' running state, bound strategies, latest equity/PnL snapshots, safe-mode state, protection alerts, open_blocked flags, and open positions with effective protection status.",
				Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_trader_protection_status",
				Description: "Inspect a trader's independent protection monitor health, safe-mode status, open_blocked state, and per-position effective protection snapshots without issuing live exchange REST calls. Defaults to the current workspace focus trader when trader_id and trader_name are omitted.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"trader_id":   map[string]any{"type": "string", "description": "Optional trader id. Defaults to the current workspace focus trader if omitted."},
						"trader_name": map[string]any{"type": "string", "description": "Optional trader name when trader_id is not provided."},
					},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_trader_memory",
				Description: "Read a trader's active cross-cycle trading memories and predictive watchpoints (thesis, key levels, trigger and invalidation conditions, watch zones, confirmation timeframe, and planned entry/SL/TP blueprint). Defaults to the current workspace focus trader when trader_id and trader_name are omitted.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"trader_id":   map[string]any{"type": "string", "description": "Optional trader id. Defaults to the current workspace focus trader if omitted."},
						"trader_name": map[string]any{"type": "string", "description": "Optional trader name when trader_id is not provided."},
						"symbol":      map[string]any{"type": "string", "description": "Optional symbol filter, e.g. BTC or BTCUSDT."},
						"limit":       map[string]any{"type": "number", "description": "Maximum number of active memories to return (1..50, default 20)."},
					},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_decisions",
				Description: "Get recent AI decision cycles, execution logs, gate/risk/execution failure reasons, harness telemetry, and cycle statistics for a trader. Defaults to the current workspace focus trader when trader_id and trader_name are omitted. Use this before concluding why a trader is not opening orders.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"trader_id":   map[string]any{"type": "string", "description": "Optional trader id. Defaults to the current workspace focus trader if omitted."},
						"trader_name": map[string]any{"type": "string", "description": "Optional trader name when trader_id is not provided."},
						"limit":       map[string]any{"type": "number", "description": "Maximum number of recent decision records to return (1..20, default 5)."},
					},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_exchange_configs",
				Description: "Get the user's current exchange account bindings. Returns safe metadata only and whether credentials are already stored.",
				Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "manage_exchange_config",
				Description: "Create, update, or delete an exchange account binding. Use this when the user asks to add/edit/remove an exchange account, API key, secret, passphrase, wallet address, or account name. Prefer passing exact field values instead of vague summaries. Sensitive fields are stored securely and are never returned in full.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"action": map[string]any{
							"type": "string",
							"enum": []string{"create", "update", "delete"},
						},
						"exchange_id":                 exchangeConfigFieldsSchema()["exchange_id"],
						"exchange_type":               exchangeConfigFieldsSchema()["exchange_type"],
						"account_name":                exchangeConfigFieldsSchema()["account_name"],
						"enabled":                     exchangeConfigFieldsSchema()["enabled"],
						"api_key":                     exchangeConfigFieldsSchema()["api_key"],
						"secret_key":                  exchangeConfigFieldsSchema()["secret_key"],
						"passphrase":                  exchangeConfigFieldsSchema()["passphrase"],
						"testnet":                     exchangeConfigFieldsSchema()["testnet"],
						"aster_user":                  exchangeConfigFieldsSchema()["aster_user"],
						"aster_signer":                exchangeConfigFieldsSchema()["aster_signer"],
						"aster_private_key":           exchangeConfigFieldsSchema()["aster_private_key"],
						"lighter_wallet_addr":         exchangeConfigFieldsSchema()["lighter_wallet_addr"],
						"lighter_private_key":         exchangeConfigFieldsSchema()["lighter_private_key"],
						"lighter_api_key_private_key": exchangeConfigFieldsSchema()["lighter_api_key_private_key"],
						"lighter_api_key_index":       exchangeConfigFieldsSchema()["lighter_api_key_index"],
					},
					"required": []string{"action"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_model_configs",
				Description: "Get the user's current AI model bindings. Returns safe metadata only and whether an API key is already stored.",
				Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "manage_model_config",
				Description: "Create, update, or delete an AI model binding. Use this when the user asks to add/edit/remove a model provider, API key, custom API URL, custom model name, context window, or max output tokens. Prefer passing exact field values instead of vague summaries. Sensitive fields are stored securely and are never returned in full. If a window/max-output/reasoning-effort change would overflow a running trader's rendered prompt, the call returns blocked=true with affected_traders; stop those traders first, or retry with force=true only after the user explicitly confirms that they will be stopped.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"action": map[string]any{
							"type": "string",
							"enum": []string{"create", "update", "delete"},
						},
						"model_id":          modelConfigFieldsSchema()["model_id"],
						"provider":          modelConfigFieldsSchema()["provider"],
						"name":              modelConfigFieldsSchema()["name"],
						"enabled":           modelConfigFieldsSchema()["enabled"],
						"api_key":           modelConfigFieldsSchema()["api_key"],
						"custom_api_url":    modelConfigFieldsSchema()["custom_api_url"],
						"custom_model_name": modelConfigFieldsSchema()["custom_model_name"],
						"reasoning_effort":  modelConfigFieldsSchema()["reasoning_effort"],
						"context_window":    modelConfigFieldsSchema()["context_window"],
						"max_output_tokens": modelConfigFieldsSchema()["max_output_tokens"],
						"force": map[string]any{
							"type":        "boolean",
							"description": "Set true ONLY after the user explicitly confirms stopping affected running traders. Use it when a previous model capability change was blocked with retry_with_force: affected traders are marked stopped (is_running=false, reason model_capability_reduced) before the model is updated; they must be started manually afterwards.",
						},
					},
					"required": []string{"action"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_strategies",
				Description: "Get the user's current strategy templates, including read-only system built-in templates (is_default = true) available to that user.",
				Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "manage_strategy",
				Description: "List, create, update, delete, duplicate strategies, or get the default strategy config template. Use this when the user asks to create or edit a strategy template. Prefer passing precise field-level config patches in `config` instead of vague natural-language summaries. IMPORTANT: create only requires `name` — every omitted config field is automatically filled from the default template, so do NOT interrogate the user field by field. Flow: build the config from what the user said, present a one-shot summary (including which values were defaulted), and once the user agrees, call create with confirmed=true.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"action": map[string]any{
							"type": "string",
							"enum": []string{"list", "create", "update", "delete", "duplicate", "get_default_config"},
						},
						"strategy_id": map[string]any{"type": "string"},
						"name":        map[string]any{"type": "string"},
						"description": map[string]any{"type": "string"},
						"lang":        map[string]any{"type": "string", "enum": []string{"zh", "en"}},
						"config":      strategyConfigSchema(),
					},
					"required": []string{"action"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "manage_trader",
				Description: "List, create, update, delete, start, or stop traders. Trader edits are limited to exchange/model/strategy bindings, scan interval, and margin mode so they match the manual trader panel. If the user wants to modify the internal config of a strategy, model, or exchange, use the corresponding management tool instead. When creating, resolve bindings yourself: call get_exchange_configs / get_model_configs / get_strategies to find matching IDs instead of asking the user for IDs; only ask when a required binding is missing or genuinely ambiguous, and ask for all missing items in one question.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"action": map[string]any{
							"type": "string",
							"enum": []string{"list", "create", "update", "delete", "start", "stop"},
						},
						"trader_id":             traderConfigFieldsSchema()["trader_id"],
						"name":                  traderConfigFieldsSchema()["name"],
						"ai_model_id":           traderConfigFieldsSchema()["ai_model_id"],
						"exchange_id":           traderConfigFieldsSchema()["exchange_id"],
						"strategy_id":           traderConfigFieldsSchema()["strategy_id"],
						"scan_interval_minutes": traderConfigFieldsSchema()["scan_interval_minutes"],
						"is_cross_margin":       traderConfigFieldsSchema()["is_cross_margin"],
					},
					"required": []string{"action"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "search_stock",
				Description: "Search for a stock by name, ticker symbol, or keyword. Searches across A-share (沪深), Hong Kong, and US markets. Returns a list of matching stocks with their codes. Use this when the user asks about a stock not in your known list, or when you need to find the exact code for a stock.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"keyword": map[string]any{
							"type":        "string",
							"description": "Search keyword: stock name (e.g. '宁德时代', '腾讯'), ticker (e.g. 'TSLA', 'AAPL'), or stock code (e.g. '300750')",
						},
					},
					"required": []string{"keyword"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "execute_trade",
				Description: "Create a pending manual trade or protection order (crypto or supported stock adapters) that requires user confirmation before execution. Supports open_long, open_short, close_long, close_short, close_long_partial, close_short_partial, update_stop_loss, update_take_profit, set_trailing_stop, and cancel_trailing_stop. Opening positions accepts quantity OR notional_usd (auto-converted via live Gate price), ALWAYS requires valid stop_loss and take_profit (attached protection with tag t-nofx-manual, isolated from auto-traders). Prefer analyze_trade_setup + simulate_trade_plan before opening. Large orders require '确认大额 trade_xxx' / 'confirm large trade_xxx'; pending trades expire after 5 minutes.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"action": map[string]any{
							"type":        "string",
							"enum":        []string{"open_long", "open_short", "close_long", "close_short", "close_long_partial", "close_short_partial", "update_stop_loss", "update_take_profit", "set_trailing_stop", "cancel_trailing_stop"},
							"description": "Trade, protection, or trailing-stop action.",
						},
						"symbol": map[string]any{
							"type":        "string",
							"description": "Trading symbol. For crypto: BTCUSDT, ETHUSDT. For US stocks: AAPL, TSLA, NVDA.",
						},
						"quantity": map[string]any{
							"type":        "number",
							"description": "Trade quantity in base coin. Required (> 0) for opens unless notional_usd is provided. Use 0 to close entire position for close_long/close_short.",
						},
						"notional_usd": map[string]any{
							"type":        "number",
							"description": "Optional order notional in USDT for open_long/open_short (auto-converted to quantity using live Gate price so you never need mental division).",
						},
						"close_percent": map[string]any{
							"type":        "number",
							"description": "Percentage (0 < close_percent < 100) to close for close_long_partial / close_short_partial.",
						},
						"leverage": map[string]any{
							"type":        "number",
							"description": "Leverage multiplier (e.g. 5, 10, 20). Required for crypto perpetual opens.",
						},
						"stop_loss": map[string]any{
							"type":        "number",
							"description": "Stop-loss trigger price. Required for open_long/open_short and update_stop_loss.",
						},
						"take_profit": map[string]any{
							"type":        "number",
							"description": "Take-profit trigger price. Required for open_long/open_short and update_take_profit.",
						},
						"trailing_offset_pct": map[string]any{
							"type":        "number",
							"description": "Callback percentage in [0.2, 10.0] for set_trailing_stop (e.g. 0.8 for 0.8%). Additive overlay; hard SL/TP stay active.",
						},
						"trailing_activation_price": map[string]any{
							"type":        "number",
							"description": "Optional activation trigger price for set_trailing_stop (0 = activate immediately).",
						},
						"trailing_price_type": map[string]any{
							"type":        "string",
							"enum":        []string{"mark", "last", "index"},
							"description": "Trigger price type for set_trailing_stop (default 'mark' to resist flash wicks).",
						},
						"is_cross_margin": map[string]any{
							"type":        "boolean",
							"description": "Optional margin mode override (true=cross, false=isolated). Defaults to the selected trader's configured mode.",
						},
						"slip_ratio": map[string]any{
							"type":        "number",
							"description": "Optional Gate market-order max slippage ratio (default 0.01 = 1%).",
						},
						"trader_id": map[string]any{
							"type":        "string",
							"description": "Optional target trader id when multiple traders are running.",
						},
					},
					"required": []string{"action", "symbol"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "analyze_trade_setup",
				Description: "One-call institutional multi-timeframe setup analysis for a Gate perpetual symbol: runs 5m/15m/1h/4h closed-bar quant structure (ConfluenceScore, SetupGrade A/B/C/NO_TRADE, ADX14, BOS/CHoCH, FVG, 20-bar liquidity sweep, whale-vs-retail divergence, relative strength vs BTC), L2 order book & CVD flow, cross-exchange index basis, contract/risk tiers, Gate MCP news/move attribution/macro calendar/official Gate notices/liquidation heatmap, and outputs a tick-aligned SL/TP, trailing callback, and watchpoint blueprint.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"symbol":       map[string]any{"type": "string", "description": "Crypto symbol, e.g. BTC, ETH, SOL, BTCUSDT."},
						"timeframes":   stringArraySchema("Optional timeframes (default ['5m','15m','1h','4h'], max 4)."),
						"notional_usd": map[string]any{"type": "number", "description": "Optional planned order notional in USDT for L2 slippage & risk-tier evaluation (default 100)."},
					},
					"required": []string{"symbol"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_order_book_and_flow",
				Description: "Inspect real-time Gate futures L2 order book depth/walls/slippage, aggressive buy/sell trade flow & CVD, recent 1h liquidations, funding history, premium index basis trend, cross-exchange index constituents lead-lag, and ADL risk state for a crypto symbol.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"symbol":       map[string]any{"type": "string", "description": "Crypto symbol, e.g. BTC, ETH, SOL, BTCUSDT."},
						"depth":        map[string]any{"type": "number", "description": "Order book levels per side (default 20, max 50)."},
						"notional_usd": map[string]any{"type": "number", "description": "Optional order notional in USDT to estimate L2 book slippage."},
					},
					"required": []string{"symbol"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "simulate_trade_plan",
				Description: "Dry-run a Gate perpetual trade plan (open_long, open_short, update_stop_loss, update_take_profit, or set_trailing_stop) before proposing or executing: computes exact Gate contracts, tick-aligned SL/TP, tiered risk-limit MMR/max leverage, live L2 slippage, 1% slippage loss, round-trip fees, net R:R, isolated liquidation vs SL safety, ADL/funding warnings, and large-order confirmation requirements.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"action":                    map[string]any{"type": "string", "enum": []string{"open_long", "open_short", "update_stop_loss", "update_take_profit", "set_trailing_stop"}, "description": "Optional action (defaults to open_<side>)."},
						"symbol":                    map[string]any{"type": "string", "description": "Crypto symbol, e.g. BTC, ETH, BTCUSDT."},
						"side":                      map[string]any{"type": "string", "enum": []string{"long", "short"}, "description": "Planned direction (for opens)."},
						"quantity":                  map[string]any{"type": "number", "description": "Optional coin quantity (alternative to notional_usd)."},
						"notional_usd":              map[string]any{"type": "number", "description": "Optional notional value in USDT (alternative to quantity)."},
						"leverage":                  map[string]any{"type": "number", "description": "Planned leverage multiplier (>= 1, for opens)."},
						"stop_loss":                 map[string]any{"type": "number", "description": "Planned stop-loss trigger price."},
						"take_profit":               map[string]any{"type": "number", "description": "Planned take-profit trigger price."},
						"trailing_offset_pct":       map[string]any{"type": "number", "description": "Callback % in [0.2, 10.0] when simulating set_trailing_stop."},
						"trailing_activation_price": map[string]any{"type": "number", "description": "Optional activation price for set_trailing_stop (0 = immediate)."},
						"trailing_price_type":       map[string]any{"type": "string", "enum": []string{"mark", "last", "index"}},
						"is_cross_margin":           map[string]any{"type": "boolean", "description": "Optional margin mode override."},
						"slip_ratio":                map[string]any{"type": "number", "description": "Optional slippage ratio (default 0.01)."},
						"trader_id":                 map[string]any{"type": "string", "description": "Optional trader id for account equity and leverage-cap checks."},
					},
					"required": []string{"symbol"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_market_intelligence",
				Description: "Get Gate MCP + official Gate REST market intelligence for a coin: time-sorted scored news, 4h hot social topics, 24h viral mention burst, 15m price-move attribution reports, official Gate delisting/maintenance/listing notices, US macro economic calendar (CPI/FOMC/NFP), BTC/ETH institutional ETF/CFTC flows, Gate reserve flows, multi-timeframe TA summary, compressed liquidation heatmap clusters near price, and optional macro market overview + fear/greed index.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"symbol":           map[string]any{"type": "string", "description": "Crypto symbol or coin name, e.g. BTC, ETH, SOL. Defaults to BTC."},
						"include_overview": map[string]any{"type": "boolean", "description": "When true, also include global market overview and fear & greed index."},
					},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "manage_watchpoints",
				Description: "List, arm/update, or invalidate predictive price watchpoints & trading blueprints in an AutoTrader's TraderMemory. Armed watchpoints are monitored by the zero-LLM-cost Gate WS/REST monitor to wake the AutoTrader when price hits a zone or confirms a closed-bar breakout, and auto-invalidate if invalidation levels breach.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"action":            map[string]any{"type": "string", "enum": []string{"list", "upsert", "invalidate"}, "description": "Operation to perform."},
						"trader_id":         map[string]any{"type": "string", "description": "Target trader id (optional if user has a single trader or listing all)."},
						"trader_name":       map[string]any{"type": "string", "description": "Target trader name."},
						"symbol":            map[string]any{"type": "string", "description": "Crypto symbol, e.g. BTCUSDT."},
						"thesis":            map[string]any{"type": "string", "description": "Concise setup thesis (required for upsert)."},
						"bias":              map[string]any{"type": "string", "enum": []string{"long", "short", "neutral"}},
						"setup_type":        map[string]any{"type": "string", "description": "Setup category such as breakout, pullback, sweep_reversal, range_fade."},
						"watch_above":       map[string]any{"type": "number", "description": "Upper breakout trigger price."},
						"watch_below":       map[string]any{"type": "number", "description": "Lower breakdown trigger price."},
						"watch_zone_low":    map[string]any{"type": "number", "description": "Pullback/retest entry zone low."},
						"watch_zone_high":   map[string]any{"type": "number", "description": "Pullback/retest entry zone high."},
						"confirm_timeframe": map[string]any{"type": "string", "enum": []string{"1m", "5m", "15m", "30m", "1h", "4h"}, "description": "Optional closed-bar timeframe required to confirm watch_above/watch_below breakouts."},
						"invalidate_above":  map[string]any{"type": "number", "description": "Auto-invalidate thesis at zero LLM cost if price rises to/above this level."},
						"invalidate_below":  map[string]any{"type": "number", "description": "Auto-invalidate thesis at zero LLM cost if price drops to/below this level."},
						"planned_entry":     map[string]any{"type": "number"},
						"planned_sl":        map[string]any{"type": "number"},
						"planned_tp":        map[string]any{"type": "number"},
						"planned_leverage":  map[string]any{"type": "number"},
						"ttl_minutes":       map[string]any{"type": "number", "description": "Time-to-live in minutes (default 120, max 1440)."},
					},
					"required": []string{"action"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_positions",
				Description: "Get all current open positions across all traders. Returns symbol, side, size, entry price, mark price, and unrealized PnL.",
				Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_balance",
				Description: "Get account balance and equity across all traders.",
				Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_market_price",
				Description: "Get the current market price for a crypto or stock symbol.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"symbol": map[string]any{
							"type":        "string",
							"description": "Trading symbol, e.g. BTCUSDT for crypto, AAPL for stocks",
						},
					},
					"required": []string{"symbol"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_market_snapshot",
				Description: "Get a real-time crypto market snapshot for analysis. Returns current price, 24h change, high/low, volume, funding rate, open interest, and recent K-line structure in one tool call. Prefer this when the user asks to analyze a coin, assess current行情, or wants a richer market read than a single price.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"symbol": map[string]any{
							"type":        "string",
							"description": "Crypto trading symbol, for example BTC, ETH, BTCUSDT, or ETHUSDT.",
						},
						"interval": map[string]any{
							"type":        "string",
							"enum":        []string{"10s", "1m", "5m", "15m", "30m", "1h", "4h", "8h", "1d", "7d", "1w", "30d"},
							"description": "Kline interval for the structure snapshot (Gate contract candles). Defaults to 15m. Volume is USDT turnover and open interest is USD.",
						},
						"limit": map[string]any{
							"type":        "number",
							"description": "Number of recent candles to fetch for the structure snapshot. Defaults to 20 and is capped at 100.",
						},
					},
					"required": []string{"symbol"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_kline",
				Description: "Get recent kline/candlestick data for a crypto symbol. Use this when the user asks for recent candles, K 线, recent price structure, or a short-term chart context.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"symbol": map[string]any{
							"type":        "string",
							"description": "Crypto trading symbol, for example BTC, ETH, BTCUSDT, or ETHUSDT.",
						},
						"interval": map[string]any{
							"type":        "string",
							"enum":        []string{"10s", "1m", "5m", "15m", "30m", "1h", "4h", "8h", "1d", "7d", "1w", "30d"},
							"description": "Kline interval (Gate contract candles). Defaults to 15m; volume is USDT turnover.",
						},
						"limit": map[string]any{
							"type":        "number",
							"description": "Number of recent candles to fetch. Defaults to 50 and is capped at 300.",
						},
					},
					"required": []string{"symbol"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_trade_history",
				Description: "Get recent closed trade history with PnL scoped to the current user's traders. Use when the user asks about past trades, performance, or trade results.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"trader_id": map[string]any{
							"type":        "string",
							"description": "Optional trader id to filter closed trade history.",
						},
						"trader_name": map[string]any{
							"type":        "string",
							"description": "Optional trader name to filter closed trade history.",
						},
						"limit": map[string]any{
							"type":        "number",
							"description": "Number of recent trades to return (1..50, default 10).",
						},
					},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_candidate_coins",
				Description: "Get the current candidate coin list for a trader or strategy: the hand-picked static symbols after exclusions.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"trader_id": map[string]any{
							"type":        "string",
							"description": "Optional trader id. Prefer this when asking about a running trader.",
						},
						"strategy_id": map[string]any{
							"type":        "string",
							"description": "Optional strategy id. Use this when asking about a strategy template directly.",
						},
					},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "get_watchlist",
				Description: "Get the current Sentinel watchlist of monitored crypto symbols. Use this when the user asks which coins are being watched or monitored right now.",
				Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        "manage_watchlist",
				Description: "Add or remove a monitored crypto symbol from the Sentinel watchlist at runtime. Use this when the user asks to watch, monitor, unwatch, or stop monitoring a coin.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"action": map[string]any{
							"type":        "string",
							"enum":        []string{"add", "remove"},
							"description": "Whether to add or remove the symbol from the watchlist.",
						},
						"symbol": map[string]any{
							"type":        "string",
							"description": "Crypto symbol to watch, such as BTC, ETH, SOL, BTCUSDT, or ETHUSDT.",
						},
					},
					"required": []string{"action", "symbol"},
				},
			},
		},
	}
}

// handleToolCall processes a single tool call from the LLM and returns the result.
func (a *Agent) handleToolCall(ctx context.Context, storeUserID string, userID int64, lang string, tc mcp.ToolCall) string {
	switch tc.Function.Name {
	case "get_preferences":
		return a.toolGetPreferences(userID)
	case "manage_preferences":
		return a.toolManagePreferences(userID, tc.Function.Arguments)
	case "get_backend_logs":
		return a.toolGetBackendLogs(storeUserID, tc.Function.Arguments)
	case "get_workspace_summary":
		return a.toolGetWorkspaceSummary(ctx, storeUserID, tc.Function.Arguments)
	case "get_trader_protection_status":
		return a.toolGetTraderProtectionStatus(ctx, storeUserID, tc.Function.Arguments)
	case "get_trader_memory":
		return a.toolGetTraderMemory(ctx, storeUserID, tc.Function.Arguments)
	case "get_decisions":
		return a.toolGetDecisionsWithContext(ctx, storeUserID, tc.Function.Arguments)
	case "get_exchange_configs":
		return a.toolGetExchangeConfigs(storeUserID)
	case "manage_exchange_config":
		return a.toolManageExchangeConfig(storeUserID, tc.Function.Arguments)
	case "get_model_configs":
		return a.toolGetModelConfigs(storeUserID)
	case "manage_model_config":
		return a.toolManageModelConfig(storeUserID, tc.Function.Arguments)
	case "get_strategies":
		return a.toolGetStrategies(storeUserID)
	case "manage_strategy":
		if !hasApprovedProposalToken(ctx) {
			if gated, handled := a.maybeGateStrategyWriteTool(ctx, storeUserID, userID, lang, tc.Function.Arguments); handled {
				return gated
			}
		}
		return a.toolManageStrategy(storeUserID, tc.Function.Arguments)
	case "manage_trader":
		if !hasApprovedProposalToken(ctx) {
			if gated, handled := a.maybeGateTraderWriteTool(ctx, storeUserID, userID, lang, tc.Function.Arguments); handled {
				return gated
			}
		}
		return a.toolManageTrader(storeUserID, tc.Function.Arguments)
	case "search_stock":
		return a.toolSearchStock(tc.Function.Arguments)
	case "execute_trade":
		return a.toolExecuteTrade(ctx, storeUserID, userID, lang, tc.Function.Arguments)
	case "analyze_trade_setup":
		return a.toolAnalyzeTradeSetup(ctx, tc.Function.Arguments)
	case "get_order_book_and_flow":
		return a.toolGetOrderBookAndFlow(ctx, tc.Function.Arguments)
	case "simulate_trade_plan":
		return a.toolSimulateTradePlan(ctx, storeUserID, tc.Function.Arguments)
	case "get_market_intelligence":
		return a.toolGetMarketIntelligence(ctx, tc.Function.Arguments)
	case "manage_watchpoints":
		return a.toolManageWatchpoints(storeUserID, tc.Function.Arguments)
	case "get_positions":
		return a.toolGetPositions(storeUserID)
	case "get_balance":
		return a.toolGetBalance(storeUserID)
	case "get_market_price":
		return a.toolGetMarketPrice(tc.Function.Arguments)
	case "get_market_snapshot":
		return a.toolGetMarketSnapshot(tc.Function.Arguments)
	case "get_kline":
		return a.toolGetKline(tc.Function.Arguments)
	case "get_trade_history":
		return a.toolGetTradeHistory(ctx, storeUserID, tc.Function.Arguments)
	case "get_candidate_coins":
		return a.toolGetCandidateCoins(storeUserID, userID, tc.Function.Arguments)
	case "get_watchlist":
		return a.toolGetWatchlist(lang)
	case "manage_watchlist":
		return a.toolManageWatchlist(lang, tc.Function.Arguments)
	default:
		return fmt.Sprintf(`{"error": "unknown tool: %s"}`, tc.Function.Name)
	}
}

type safeExchangeToolConfig struct {
	ID                   string `json:"id"`
	ExchangeType         string `json:"exchange_type"`
	AccountName          string `json:"account_name"`
	Name                 string `json:"name"`
	Type                 string `json:"type"`
	Enabled              bool   `json:"enabled"`
	HasAPIKey            bool   `json:"has_api_key"`
	HasSecretKey         bool   `json:"has_secret_key"`
	HasPassphrase        bool   `json:"has_passphrase"`
	Testnet              bool   `json:"testnet"`
	HasAsterPrivateKey   bool   `json:"has_aster_private_key"`
	AsterUser            string `json:"aster_user,omitempty"`
	AsterSigner          string `json:"aster_signer,omitempty"`
	LighterWalletAddr    string `json:"lighter_wallet_addr,omitempty"`
	LighterAPIKeyIndex   int    `json:"lighter_api_key_index,omitempty"`
	HasLighterPrivateKey bool   `json:"has_lighter_private_key"`
	HasLighterAPIKey     bool   `json:"has_lighter_api_key_private_key"`
}

type safeModelToolConfig struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Provider        string `json:"provider"`
	Enabled         bool   `json:"enabled"`
	HasAPIKey       bool   `json:"has_api_key"`
	CustomAPIURL    string `json:"custom_api_url,omitempty"`
	CustomModelName string `json:"custom_model_name,omitempty"`
	ReasoningEffort string `json:"reasoning_effort"`
	ContextWindow   int    `json:"context_window"`
	MaxOutputTokens int    `json:"max_output_tokens"`
}

type safeTraderToolConfig struct {
	ID                  string  `json:"id"`
	Name                string  `json:"name"`
	AIModelID           string  `json:"ai_model_id"`
	ExchangeID          string  `json:"exchange_id"`
	StrategyID          string  `json:"strategy_id,omitempty"`
	InitialBalance      float64 `json:"initial_balance"`
	ScanIntervalMinutes int     `json:"scan_interval_minutes"`
	IsRunning           bool    `json:"is_running"`
	IsCrossMargin       bool    `json:"is_cross_margin"`
}

type safeStrategyToolConfig struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	IsDefault   bool           `json:"is_default"`
	Config      map[string]any `json:"config,omitempty"`
	HasConfig   bool           `json:"has_config"`
}

var sensitiveToolKeys = map[string]struct{}{
	"api_key":                     {},
	"secret_key":                  {},
	"passphrase":                  {},
	"private_key":                 {},
	"password_hash":               {},
	"lighter_api_key_private_key": {},
}

func stripSensitiveToolFields(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		cleaned := make(map[string]any, len(typed))
		for key, inner := range typed {
			if _, blocked := sensitiveToolKeys[strings.ToLower(strings.TrimSpace(key))]; blocked {
				continue
			}
			cleaned[key] = stripSensitiveToolFields(inner)
		}
		return cleaned
	case []any:
		out := make([]any, 0, len(typed))
		for _, inner := range typed {
			out = append(out, stripSensitiveToolFields(inner))
		}
		return out
	default:
		return value
	}
}

type manageTraderArgs struct {
	Action              string `json:"action"`
	TraderID            string `json:"trader_id"`
	Name                string `json:"name"`
	AIModelID           string `json:"ai_model_id"`
	ExchangeID          string `json:"exchange_id"`
	StrategyID          string `json:"strategy_id"`
	ScanIntervalMinutes *int   `json:"scan_interval_minutes"`
	IsCrossMargin       *bool  `json:"is_cross_margin"`
}

func safeExchangeForTool(ex *store.Exchange) safeExchangeToolConfig {
	return safeExchangeToolConfig{
		ID:                   ex.ID,
		ExchangeType:         ex.ExchangeType,
		AccountName:          ex.AccountName,
		Name:                 ex.Name,
		Type:                 ex.Type,
		Enabled:              ex.Enabled,
		HasAPIKey:            ex.APIKey != "",
		HasSecretKey:         ex.SecretKey != "",
		HasPassphrase:        ex.Passphrase != "",
		Testnet:              ex.Testnet,
		HasAsterPrivateKey:   ex.AsterPrivateKey != "",
		AsterUser:            ex.AsterUser,
		AsterSigner:          ex.AsterSigner,
		LighterWalletAddr:    ex.LighterWalletAddr,
		LighterAPIKeyIndex:   ex.LighterAPIKeyIndex,
		HasLighterPrivateKey: ex.LighterPrivateKey != "",
		HasLighterAPIKey:     ex.LighterAPIKeyPrivateKey != "",
	}
}

// defaultTraderInitialBalanceFetcher 读交易所账户的当前本金，作为新建 trader 的初始资金（计划文档第 5 节）。
// 读不到账户读数，或账户本金不为正，都返回错误（本金是盈亏统计的基准，必须大于 0）
func defaultTraderInitialBalanceFetcher(exchangeCfg *store.Exchange, userID string) (float64, error) {
	if exchangeCfg == nil {
		return 0, fmt.Errorf("exchange config not found")
	}
	probe, err := buildTraderExchangeProbe(exchangeCfg, userID)
	if err != nil {
		return 0, err
	}
	return types.ReadInitialBalance(probe)
}

// buildTraderExchangeProbe 按交易所配置构造探测用的适配器。是变量：单元测试里换成不连交易所的桩。
var buildTraderExchangeProbe = func(exchangeCfg *store.Exchange, userID string) (trader.Trader, error) {
	switch exchangeCfg.ExchangeType {
	case "binance":
		return binance.NewFuturesTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey), userID), nil
	case "bybit":
		return bybit.NewBybitTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey)), nil
	case "okx":
		return okx.NewOKXTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey), string(exchangeCfg.Passphrase)), nil
	case "bitget":
		return bitget.NewBitgetTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey), string(exchangeCfg.Passphrase)), nil
	case "gate":
		return gate.NewGateTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey)), nil
	case "kucoin":
		return kucoin.NewKuCoinTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey), string(exchangeCfg.Passphrase)), nil
	case "indodax":
		return indodax.NewIndodaxTrader(string(exchangeCfg.APIKey), string(exchangeCfg.SecretKey)), nil
	case "aster":
		return aster.NewAsterTrader(
			exchangeCfg.AsterUser,
			exchangeCfg.AsterSigner,
			string(exchangeCfg.AsterPrivateKey),
		)
	case "lighter":
		return lighter.NewLighterTraderV2(
			exchangeCfg.LighterWalletAddr,
			string(exchangeCfg.LighterAPIKeyPrivateKey),
			exchangeCfg.LighterAPIKeyIndex,
			false,
		)
	default:
		return nil, fmt.Errorf("unsupported exchange type: %s", exchangeCfg.ExchangeType)
	}
}

func safeModelForTool(model *store.AIModel) safeModelToolConfig {
	effort := model.ReasoningEffort
	if effort == "" {
		effort = store.DefaultReasoningEffort
	}
	capability := model.Capability()
	return safeModelToolConfig{
		ID:              model.ID,
		Name:            model.Name,
		Provider:        model.Provider,
		Enabled:         model.Enabled,
		HasAPIKey:       model.APIKey != "",
		CustomAPIURL:    model.CustomAPIURL,
		CustomModelName: model.CustomModelName,
		ReasoningEffort: effort,
		ContextWindow:   capability.ContextWindow,
		MaxOutputTokens: capability.MaxOutputTokens,
	}
}

func modelConfigUsable(provider, modelID, apiKey, customAPIURL, customModelName string) bool {
	if strings.TrimSpace(apiKey) == "" {
		return false
	}
	resolvedURL, resolvedModel := resolveModelRuntimeConfig(provider, customAPIURL, customModelName, modelID)
	return strings.TrimSpace(resolvedURL) != "" && strings.TrimSpace(resolvedModel) != ""
}

func safeTraderForTool(trader *store.Trader, isRunning bool) safeTraderToolConfig {
	return safeTraderToolConfig{
		ID:                  trader.ID,
		Name:                trader.Name,
		AIModelID:           trader.AIModelID,
		ExchangeID:          trader.ExchangeID,
		StrategyID:          trader.StrategyID,
		InitialBalance:      trader.InitialBalance,
		ScanIntervalMinutes: trader.ScanIntervalMinutes,
		IsRunning:           isRunning,
		IsCrossMargin:       trader.IsCrossMargin,
	}
}

func safeStrategyForTool(strategy *store.Strategy) safeStrategyToolConfig {
	out := safeStrategyToolConfig{
		ID:          strategy.ID,
		Name:        strategy.Name,
		Description: strategy.Description,
		IsDefault:   strategy.IsDefault,
		HasConfig:   strings.TrimSpace(strategy.Config) != "",
	}
	if out.HasConfig {
		// 与 API 同口径：经 StrategyConfig 再序列化。库里不认识的键（例如旧版本留下的字段）
		// 不会进入模型看到的配置
		var typed store.StrategyConfig
		if err := json.Unmarshal([]byte(strategy.Config), &typed); err == nil {
			if raw, err := json.Marshal(typed); err == nil {
				var cfg map[string]any
				if json.Unmarshal(raw, &cfg) == nil {
					out.Config = cfg
				}
			}
		}
	}
	return out
}

func (a *Agent) toolGetExchangeConfigs(storeUserID string) string {
	if a.store == nil {
		return `{"error":"store unavailable"}`
	}
	exchanges, err := a.store.Exchange().List(storeUserID)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to load exchange configs: %s"}`, err)
	}
	safe := make([]safeExchangeToolConfig, 0, len(exchanges))
	for _, ex := range exchanges {
		if !store.IsVisibleExchange(ex) {
			continue
		}
		safe = append(safe, safeExchangeForTool(ex))
	}
	result, _ := json.Marshal(map[string]any{
		"exchange_configs": safe,
		"count":            len(safe),
	})
	var payload any
	if err := json.Unmarshal(result, &payload); err == nil {
		result, _ = json.Marshal(stripSensitiveToolFields(payload))
	}
	return string(result)
}

func latestBackendLogFilePath() string {
	matches, err := filepath.Glob(filepath.Join("data", "nofx_*.log"))
	if err != nil || len(matches) == 0 {
		return ""
	}
	sort.Strings(matches)
	return matches[len(matches)-1]
}

func isBackendErrorLikeLogLine(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "[erro]") ||
		strings.Contains(lower, " panic") ||
		strings.Contains(lower, "🔥") ||
		strings.Contains(lower, "❌") ||
		strings.Contains(lower, " failed") ||
		strings.Contains(lower, " error") ||
		strings.Contains(lower, "invalid ")
}

func readBackendLogEntries(limit int, contains string, errorsOnly bool) (string, []string, error) {
	path := latestBackendLogFilePath()
	if path == "" {
		return "", nil, fmt.Errorf("backend log file not found")
	}
	file, err := os.Open(path)
	if err != nil {
		return path, nil, err
	}
	defer file.Close()

	filter := strings.ToLower(strings.TrimSpace(contains))
	matches := make([]string, 0, max(limit, 1))
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if errorsOnly && !isBackendErrorLikeLogLine(line) {
			continue
		}
		if filter != "" && !strings.Contains(strings.ToLower(line), filter) {
			continue
		}
		matches = append(matches, line)
	}
	if err := scanner.Err(); err != nil {
		return path, nil, err
	}
	if limit <= 0 {
		limit = 30
	}
	if len(matches) > limit {
		matches = matches[len(matches)-limit:]
	}
	return path, matches, nil
}

func filterBackendLogEntriesAny(entries []string, needles ...string) []string {
	if len(entries) == 0 {
		return nil
	}
	normalized := make([]string, 0, len(needles))
	for _, needle := range needles {
		needle = strings.ToLower(strings.TrimSpace(needle))
		if needle == "" {
			continue
		}
		normalized = append(normalized, needle)
	}
	if len(normalized) == 0 {
		return entries
	}
	filtered := make([]string, 0, len(entries))
	for _, entry := range entries {
		lower := strings.ToLower(entry)
		for _, needle := range normalized {
			if strings.Contains(lower, needle) {
				filtered = append(filtered, entry)
				break
			}
		}
	}
	return filtered
}

func (a *Agent) resolveTraderForTool(storeUserID, traderID, traderName string) (*store.Trader, error) {
	traderID = strings.TrimSpace(traderID)
	traderName = strings.TrimSpace(traderName)
	if traderID == "" && traderName == "" {
		return nil, fmt.Errorf("trader_id or trader_name is required")
	}
	if traderID != "" {
		traderCfg, err := a.store.Trader().GetByID(traderID)
		if err != nil {
			return nil, fmt.Errorf("failed to load trader: %w", err)
		}
		if traderCfg.UserID != storeUserID {
			return nil, fmt.Errorf("trader not found for current user")
		}
		return traderCfg, nil
	}
	traders, err := a.store.Trader().List(storeUserID)
	if err != nil {
		return nil, fmt.Errorf("failed to list traders: %w", err)
	}
	for _, traderCfg := range traders {
		if strings.EqualFold(strings.TrimSpace(traderCfg.Name), traderName) {
			return traderCfg, nil
		}
	}
	return nil, fmt.Errorf("trader %q not found", traderName)
}

func (a *Agent) toolGetBackendLogs(storeUserID, argsJSON string) string {
	var args struct {
		TraderID   string `json:"trader_id"`
		TraderName string `json:"trader_name"`
		Limit      int    `json:"limit"`
		ErrorsOnly *bool  `json:"errors_only"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
		}
	}
	if a.store == nil {
		return `{"error":"store unavailable"}`
	}
	errorsOnly := true
	if args.ErrorsOnly != nil {
		errorsOnly = *args.ErrorsOnly
	}
	traderCfg, err := a.resolveTraderForTool(storeUserID, args.TraderID, args.TraderName)
	if err != nil {
		return fmt.Sprintf(`{"error":"%s"}`, err)
	}
	path, entries, err := readBackendLogEntries(args.Limit, "", errorsOnly)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to read backend logs: %s"}`, err)
	}
	entries = filterBackendLogEntriesAny(entries, traderCfg.ID, traderCfg.Name)
	if args.Limit <= 0 {
		args.Limit = 30
	}
	if len(entries) > args.Limit {
		entries = entries[len(entries)-args.Limit:]
	}
	result, _ := json.Marshal(map[string]any{
		"trader_id":   traderCfg.ID,
		"trader_name": traderCfg.Name,
		"log_file":    path,
		"entries":     entries,
		"count":       len(entries),
		"errors_only": errorsOnly,
	})
	return string(result)
}

func (a *Agent) toolGetDecisions(storeUserID, argsJSON string) string {
	return a.toolGetDecisionsWithContext(context.Background(), storeUserID, argsJSON)
}

func (a *Agent) toolGetDecisionsWithContext(ctx context.Context, storeUserID, argsJSON string) string {
	if err := ctx.Err(); err != nil {
		return marshalToolError("tool cancelled: " + err.Error())
	}
	var args struct {
		TraderID   string `json:"trader_id"`
		TraderName string `json:"trader_name"`
		Limit      *int   `json:"limit"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return marshalToolError(fmt.Sprintf("invalid arguments: %s", err))
		}
	}
	if a.store == nil {
		return marshalToolError("store unavailable")
	}
	limit := 5
	if args.Limit != nil {
		if *args.Limit < 1 || *args.Limit > 20 {
			return marshalToolError("limit must be between 1 and 20")
		}
		limit = *args.Limit
	}
	traderCfg, err := a.resolveDiagnosticTrader(ctx, storeUserID, args.TraderID, args.TraderName)
	if err != nil {
		return marshalToolError(err.Error())
	}
	records, err := a.store.Decision().GetLatestRecords(traderCfg.ID, limit)
	if err != nil {
		return marshalToolError(fmt.Sprintf("failed to get decision records: %s", err))
	}
	items := make([]map[string]any, 0, len(records))
	for _, record := range records {
		item := map[string]any{
			"id":                     record.ID,
			"cycle_number":           record.CycleNumber,
			"timestamp":              record.Timestamp,
			"success":                record.Success,
			"error_message":          record.ErrorMessage,
			"ai_request_duration_ms": record.AIRequestDurationMs,
			"candidate_coins":        record.CandidateCoins,
			"execution_log":          record.ExecutionLog,
			"decisions":              record.Decisions,
			"decision_json":          record.DecisionJSON,
		}
		var failureReasons []string
		seenFailure := make(map[string]bool)
		addFailure := func(reason string) {
			reason = strings.TrimSpace(reason)
			if reason == "" || seenFailure[reason] {
				return
			}
			seenFailure[reason] = true
			failureReasons = append(failureReasons, reason)
		}
		addFailure(record.ErrorMessage)
		for _, d := range record.Decisions {
			if strings.TrimSpace(d.Error) != "" {
				prefix := strings.TrimSpace(strings.Join([]string{d.Symbol, d.Action}, " "))
				if prefix != "" {
					addFailure(prefix + ": " + strings.TrimSpace(d.Error))
				} else {
					addFailure(d.Error)
				}
			}
		}
		if len(failureReasons) > 0 {
			item["failure_reasons"] = failureReasons
		}
		if record.HarnessSummary != nil {
			item["harness_summary"] = record.HarnessSummary
		}
		if len(record.ToolTrace) > 0 {
			traceSummary := make([]map[string]any, 0, len(record.ToolTrace))
			for _, tt := range record.ToolTrace {
				entry := map[string]any{
					"round":       tt.Round,
					"tool":        tt.ToolName,
					"duration_ms": tt.DurationMs,
				}
				if tt.Error != "" {
					entry["error"] = tt.Error
				}
				if tt.Truncated {
					entry["truncated"] = true
				}
				traceSummary = append(traceSummary, entry)
			}
			item["tool_trace"] = traceSummary
		}
		items = append(items, item)
	}
	payload := map[string]any{
		"trader_id":   traderCfg.ID,
		"trader_name": traderCfg.Name,
		"count":       len(items),
		"records":     items,
	}
	if stats, err := a.store.Decision().GetStatistics(traderCfg.ID); err == nil && stats != nil {
		payload["statistics"] = stats
	}
	result, _ := json.Marshal(payload)
	return string(result)
}

func (a *Agent) toolManageExchangeConfig(storeUserID, argsJSON string) string {
	if a.store == nil {
		return `{"error":"store unavailable"}`
	}
	var args struct {
		Action                  string `json:"action"`
		ExchangeID              string `json:"exchange_id"`
		ExchangeType            string `json:"exchange_type"`
		AccountName             string `json:"account_name"`
		Enabled                 *bool  `json:"enabled"`
		APIKey                  string `json:"api_key"`
		SecretKey               string `json:"secret_key"`
		Passphrase              string `json:"passphrase"`
		Testnet                 *bool  `json:"testnet"`
		AsterUser               string `json:"aster_user"`
		AsterSigner             string `json:"aster_signer"`
		AsterPrivateKey         string `json:"aster_private_key"`
		LighterWalletAddr       string `json:"lighter_wallet_addr"`
		LighterPrivateKey       string `json:"lighter_private_key"`
		LighterAPIKeyPrivateKey string `json:"lighter_api_key_private_key"`
		LighterAPIKeyIndex      *int   `json:"lighter_api_key_index"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
	}
	action := strings.TrimSpace(args.Action)
	switch action {
	case "create":
		missing := missingRequiredActionSlots("exchange_management", "create", map[string]string{
			"exchange_type": strings.TrimSpace(args.ExchangeType),
			"account_name":  strings.TrimSpace(args.AccountName),
		})
		if len(missing) > 0 {
			return fmt.Sprintf(`{"error":"missing required fields for create: %s"}`, strings.Join(missing, ", "))
		}
		exchangeType := strings.TrimSpace(args.ExchangeType)
		if exchangeType == "" {
			return `{"error":"exchange_type is required for create"}`
		}
		enabled := true
		testnet := false
		if args.Testnet != nil {
			testnet = *args.Testnet
		}
		lighterIndex := 0
		if args.LighterAPIKeyIndex != nil {
			lighterIndex = *args.LighterAPIKeyIndex
		}
		if err := (exchangeConfigValidator{
			exchangeType:            exchangeType,
			enabled:                 enabled,
			apiKey:                  strings.TrimSpace(args.APIKey),
			secretKey:               strings.TrimSpace(args.SecretKey),
			passphrase:              strings.TrimSpace(args.Passphrase),
			asterUser:               strings.TrimSpace(args.AsterUser),
			asterSigner:             strings.TrimSpace(args.AsterSigner),
			asterPrivateKey:         strings.TrimSpace(args.AsterPrivateKey),
			lighterWalletAddr:       strings.TrimSpace(args.LighterWalletAddr),
			lighterPrivateKey:       strings.TrimSpace(args.LighterPrivateKey),
			lighterAPIKeyPrivateKey: strings.TrimSpace(args.LighterAPIKeyPrivateKey),
		}).Validate(); err != nil {
			return fmt.Sprintf(`{"error":"%s"}`, err)
		}
		if err := a.ensureUniqueExchangeAccountName(storeUserID, strings.TrimSpace(args.AccountName), ""); err != nil {
			return fmt.Sprintf(`{"error":"%s"}`, err)
		}
		id, err := a.store.Exchange().Create(
			storeUserID,
			exchangeType,
			strings.TrimSpace(args.AccountName),
			enabled,
			strings.TrimSpace(args.APIKey),
			strings.TrimSpace(args.SecretKey),
			strings.TrimSpace(args.Passphrase),
			testnet,
			strings.TrimSpace(args.AsterUser),
			strings.TrimSpace(args.AsterSigner),
			strings.TrimSpace(args.AsterPrivateKey),
			strings.TrimSpace(args.LighterWalletAddr),
			strings.TrimSpace(args.LighterPrivateKey),
			strings.TrimSpace(args.LighterAPIKeyPrivateKey),
			lighterIndex,
		)
		if err != nil {
			return fmt.Sprintf(`{"error":"failed to create exchange config: %s"}`, err)
		}
		created, err := a.store.Exchange().GetByID(storeUserID, id)
		if err != nil {
			return fmt.Sprintf(`{"error":"exchange created but failed to reload: %s"}`, err)
		}
		result, _ := json.Marshal(map[string]any{
			"status":   "ok",
			"action":   "create",
			"exchange": safeExchangeForTool(created),
		})
		var payload any
		if err := json.Unmarshal(result, &payload); err == nil {
			result, _ = json.Marshal(stripSensitiveToolFields(payload))
		}
		return string(result)
	case "query":
		if strings.TrimSpace(args.ExchangeID) == "" {
			return `{"error":"exchange_id is required for query"}`
		}
		existing, err := a.store.Exchange().GetByID(storeUserID, strings.TrimSpace(args.ExchangeID))
		if err != nil {
			return fmt.Sprintf(`{"error":"failed to load exchange config: %s"}`, err)
		}
		result, _ := json.Marshal(map[string]any{
			"status":   "ok",
			"action":   "query",
			"exchange": safeExchangeForTool(existing),
		})
		var payload any
		if err := json.Unmarshal(result, &payload); err == nil {
			result, _ = json.Marshal(stripSensitiveToolFields(payload))
		}
		return string(result)
	case "update":
		if strings.TrimSpace(args.ExchangeID) == "" {
			return `{"error":"exchange_id is required for update"}`
		}
		existing, err := a.store.Exchange().GetByID(storeUserID, strings.TrimSpace(args.ExchangeID))
		if err != nil {
			return fmt.Sprintf(`{"error":"failed to load exchange config: %s"}`, err)
		}
		enabled := true
		testnet := existing.Testnet
		if args.Testnet != nil {
			testnet = *args.Testnet
		}
		lighterIndex := existing.LighterAPIKeyIndex
		if args.LighterAPIKeyIndex != nil {
			lighterIndex = *args.LighterAPIKeyIndex
		}
		asterUser := existing.AsterUser
		if strings.TrimSpace(args.AsterUser) != "" {
			asterUser = strings.TrimSpace(args.AsterUser)
		}
		asterSigner := existing.AsterSigner
		if strings.TrimSpace(args.AsterSigner) != "" {
			asterSigner = strings.TrimSpace(args.AsterSigner)
		}
		lighterWallet := existing.LighterWalletAddr
		if strings.TrimSpace(args.LighterWalletAddr) != "" {
			lighterWallet = strings.TrimSpace(args.LighterWalletAddr)
		}
		effectiveAPIKey := strings.TrimSpace(string(existing.APIKey))
		if trimmed := strings.TrimSpace(args.APIKey); trimmed != "" {
			effectiveAPIKey = trimmed
		}
		effectiveSecretKey := strings.TrimSpace(string(existing.SecretKey))
		if trimmed := strings.TrimSpace(args.SecretKey); trimmed != "" {
			effectiveSecretKey = trimmed
		}
		effectivePassphrase := strings.TrimSpace(string(existing.Passphrase))
		if trimmed := strings.TrimSpace(args.Passphrase); trimmed != "" {
			effectivePassphrase = trimmed
		}
		effectiveAsterPrivateKey := strings.TrimSpace(string(existing.AsterPrivateKey))
		if trimmed := strings.TrimSpace(args.AsterPrivateKey); trimmed != "" {
			effectiveAsterPrivateKey = trimmed
		}
		effectiveLighterPrivateKey := strings.TrimSpace(string(existing.LighterPrivateKey))
		if trimmed := strings.TrimSpace(args.LighterPrivateKey); trimmed != "" {
			effectiveLighterPrivateKey = trimmed
		}
		effectiveLighterAPIKeyPrivateKey := strings.TrimSpace(string(existing.LighterAPIKeyPrivateKey))
		if trimmed := strings.TrimSpace(args.LighterAPIKeyPrivateKey); trimmed != "" {
			effectiveLighterAPIKeyPrivateKey = trimmed
		}
		validator := exchangeConfigValidator{
			exchangeType:            existing.ExchangeType,
			enabled:                 true,
			apiKey:                  effectiveAPIKey,
			secretKey:               effectiveSecretKey,
			passphrase:              effectivePassphrase,
			asterUser:               asterUser,
			asterSigner:             asterSigner,
			asterPrivateKey:         effectiveAsterPrivateKey,
			lighterWalletAddr:       lighterWallet,
			lighterPrivateKey:       effectiveLighterPrivateKey,
			lighterAPIKeyPrivateKey: effectiveLighterAPIKeyPrivateKey,
		}
		if err := validator.Validate(); err != nil {
			return fmt.Sprintf(`{"error":"%s"}`, err)
		}
		if err := a.store.Exchange().Update(
			storeUserID,
			existing.ID,
			enabled,
			strings.TrimSpace(args.APIKey),
			strings.TrimSpace(args.SecretKey),
			strings.TrimSpace(args.Passphrase),
			testnet,
			asterUser,
			asterSigner,
			strings.TrimSpace(args.AsterPrivateKey),
			lighterWallet,
			strings.TrimSpace(args.LighterPrivateKey),
			strings.TrimSpace(args.LighterAPIKeyPrivateKey),
			lighterIndex,
		); err != nil {
			return fmt.Sprintf(`{"error":"failed to update exchange config: %s"}`, err)
		}
		if trimmed := strings.TrimSpace(args.AccountName); trimmed != "" && trimmed != existing.AccountName {
			if err := a.ensureUniqueExchangeAccountName(storeUserID, trimmed, existing.ID); err != nil {
				return fmt.Sprintf(`{"error":"%s"}`, err)
			}
			if err := a.store.Exchange().UpdateAccountName(storeUserID, existing.ID, trimmed); err != nil {
				return fmt.Sprintf(`{"error":"exchange updated but failed to rename account: %s"}`, err)
			}
		}
		updated, err := a.store.Exchange().GetByID(storeUserID, existing.ID)
		if err != nil {
			return fmt.Sprintf(`{"error":"exchange updated but failed to reload: %s"}`, err)
		}
		result, _ := json.Marshal(map[string]any{
			"status":   "ok",
			"action":   "update",
			"exchange": safeExchangeForTool(updated),
		})
		var payload any
		if err := json.Unmarshal(result, &payload); err == nil {
			result, _ = json.Marshal(stripSensitiveToolFields(payload))
		}
		return string(result)
	case "delete":
		if strings.TrimSpace(args.ExchangeID) == "" {
			return `{"error":"exchange_id is required for delete"}`
		}
		if err := a.store.Exchange().Delete(storeUserID, strings.TrimSpace(args.ExchangeID)); err != nil {
			return fmt.Sprintf(`{"error":"failed to delete exchange config: %s"}`, err)
		}
		result, _ := json.Marshal(map[string]any{
			"status":      "ok",
			"action":      "delete",
			"exchange_id": strings.TrimSpace(args.ExchangeID),
		})
		return string(result)
	default:
		return `{"error":"invalid action"}`
	}
}

// boundModelsForStrategy returns the models of traders actually bound to the
// strategy. Create/update responses must not warn about enabled-but-unbound
// models, matching the REST save warnings.
func (a *Agent) boundModelsForStrategy(storeUserID, strategyID string) (models []*store.AIModel, allDisabled bool) {
	if a.store == nil || strings.TrimSpace(strategyID) == "" {
		return nil, false
	}
	bound, err := a.store.StrategyBoundModels(storeUserID, strategyID)
	if err != nil {
		a.log().Warn("failed to load strategy-bound models for warnings", "strategy_id", strategyID, "error", err)
		return nil, false
	}
	return bound.Enabled, bound.Total > 0 && len(bound.Enabled) == 0
}

func (a *Agent) toolGetModelConfigs(storeUserID string) string {
	if a.store == nil {
		return `{"error":"store unavailable"}`
	}
	models, err := a.store.AIModel().List(storeUserID)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to load model configs: %s"}`, err)
	}
	safe := make([]safeModelToolConfig, 0, len(models))
	for _, model := range models {
		if !store.IsVisibleAIModel(model) {
			continue
		}
		safe = append(safe, safeModelForTool(model))
	}
	result, _ := json.Marshal(map[string]any{
		"model_configs": safe,
		"count":         len(safe),
	})
	var payload any
	if err := json.Unmarshal(result, &payload); err == nil {
		result, _ = json.Marshal(stripSensitiveToolFields(payload))
	}
	return string(result)
}

// agentLanguage normalizes the configured agent language for model-capability
// messages; the Agent supports zh/en/id.
func (a *Agent) agentLanguage() string {
	if a == nil || a.config == nil {
		return "zh"
	}
	switch strings.ToLower(strings.TrimSpace(a.config.Language)) {
	case "en":
		return "en"
	case "id":
		return "id"
	default:
		return "zh"
	}
}

// checkModelCapabilityBeforeWrite is the single A3-01 guard for Agent model
// writes (update and create-upsert). It returns the affected list when force
// stopped them, or a ready-to-return JSON error string when blocked/failed.
func (a *Agent) checkModelCapabilityBeforeWrite(storeUserID string, oldModel, updatedModel *store.AIModel, force bool) ([]kernel.ModelCapabilityImpact, string) {
	if a == nil || a.store == nil || oldModel == nil || updatedModel == nil {
		return nil, ""
	}
	oldEffort := oldModel.ReasoningEffort
	if oldEffort == "" {
		oldEffort = store.DefaultReasoningEffort
	}
	newEffort := updatedModel.ReasoningEffort
	if newEffort == "" {
		newEffort = store.DefaultReasoningEffort
	}
	if oldModel.Capability().ContextWindow == updatedModel.Capability().ContextWindow &&
		oldModel.Capability().MaxOutputTokens == updatedModel.Capability().MaxOutputTokens &&
		oldEffort == newEffort {
		return nil, ""
	}
	impacts, checkErr := kernel.CheckModelCapabilityChange(a.store, storeUserID, oldModel, updatedModel, func(traderID string) (int, string) {
		if a.traderManager == nil {
			return 0, ""
		}
		if instance, err := a.traderManager.GetTrader(traderID); err == nil {
			return instance.LastPromptObservation()
		}
		return 0, ""
	})
	if checkErr != nil {
		payload, _ := json.Marshal(map[string]any{
			"error":     "failed to check running traders: " + checkErr.Error(),
			"error_key": "model.update.capability_check_failed",
		})
		return nil, string(payload)
	}
	if len(impacts) == 0 {
		return nil, ""
	}
	lang := a.agentLanguage()
	if !force {
		payload, _ := json.Marshal(map[string]any{
			"blocked":                true,
			"error":                  kernel.ModelCapabilityImpactMessage(lang, updatedModel.Name, impacts),
			"error_key":              "model.update.token_over_limit",
			"code":                   "MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS",
			"model_id":               updatedModel.ID,
			"model_name":             updatedModel.Name,
			"affected_traders":       impacts,
			"retry_with_force":       true,
			"force_schema_available": true,
			"force_requires_user_ok": true,
		})
		return nil, string(payload)
	}
	stopped := make(map[string]bool, len(impacts))
	for _, impact := range impacts {
		if stopped[impact.TraderID] {
			continue
		}
		if markErr := a.store.Trader().MarkStopped(storeUserID, impact.TraderID, store.TraderStopReasonModelCapabilityReduced); markErr != nil {
			payload, _ := json.Marshal(map[string]any{
				"error":            fmt.Sprintf("failed to stop affected trader %s: %s", impact.TraderID, markErr),
				"error_key":        "model.update.stop_failed",
				"affected_traders": impacts,
				"stopped_traders":  len(stopped),
			})
			return nil, string(payload)
		}
		if a.traderManager != nil {
			a.traderManager.DetachTrader(impact.TraderID)
		}
		stopped[impact.TraderID] = true
	}
	return impacts, ""
}

// modelWriteFailedAfterStoppingJson makes the safety-side outcome explicit when
// a forced model write fails after the affected traders were stopped (A4-05).
func (a *Agent) modelWriteFailedAfterStoppingJson(action string, affected []kernel.ModelCapabilityImpact, writeErr error) string {
	lang := a.agentLanguage()
	var warning string
	switch lang {
	case "en":
		warning = fmt.Sprintf("The model write failed. %d affected running trader(s) were already stopped (is_running=false) and must be started manually.", len(affected))
	case "id":
		warning = fmt.Sprintf("Penulisan model gagal. %d trader yang berjalan sudah dihentikan (is_running=false) dan harus dijalankan ulang secara manual.", len(affected))
	default:
		warning = fmt.Sprintf("模型写入失败；%d 个受影响的运行中机器人已被停止（is_running=false），需要手动启动。", len(affected))
	}
	payload, _ := json.Marshal(map[string]any{
		"error":            fmt.Sprintf("failed to %s model config after stopping traders: %s", action, writeErr),
		"error_key":        "model.write_failed_after_stopping_traders",
		"code":             "MODEL_WRITE_FAILED_AFTER_STOPPING_TRADERS",
		"stopped_traders":  len(affected),
		"affected_traders": affected,
		"warning":          warning,
	})
	return string(payload)
}

// scheduleModelReload runs the full trader load + hot reload off the tool call
// path so a force response does not block on exchange timeouts (B4 P3-2).
func (a *Agent) scheduleModelReload(storeUserID string, modelIDs []string) {
	if a == nil || a.store == nil || a.traderManager == nil {
		return
	}
	a.modelReloadWg.Add(1)
	go func() {
		defer a.modelReloadWg.Done()
		a.modelReloadMu.Lock()
		defer a.modelReloadMu.Unlock()
		if err := a.traderManager.LoadUserTradersFromStore(a.store, storeUserID); err != nil {
			a.logger.Warn("async trader load after forced model update failed", "error", err)
		}
		if err := a.traderManager.ReloadTradersUsingModels(a.store, storeUserID, modelIDs); err != nil {
			a.logger.Warn("async trader hot reload after forced model update failed", "error", err)
		}
	}()
}

func (a *Agent) toolManageModelConfig(storeUserID, argsJSON string) string {
	if a.store == nil {
		return `{"error":"store unavailable"}`
	}
	var args struct {
		Action          string `json:"action"`
		ModelID         string `json:"model_id"`
		Provider        string `json:"provider"`
		Name            string `json:"name"`
		Enabled         *bool  `json:"enabled"`
		APIKey          string `json:"api_key"`
		CustomAPIURL    string `json:"custom_api_url"`
		CustomModelName string `json:"custom_model_name"`
		ReasoningEffort string `json:"reasoning_effort"`
		ContextWindow   *int   `json:"context_window"`
		MaxOutputTokens *int   `json:"max_output_tokens"`
		// Force stops affected running traders (model_capability_reduced) before
		// applying a capability change that would otherwise overflow them (A3-01).
		Force bool `json:"force"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
	}
	if trimmed := strings.TrimSpace(args.CustomAPIURL); trimmed != "" {
		if err := security.ValidateURL(strings.TrimSuffix(trimmed, "#")); err != nil {
			return fmt.Sprintf(`{"error":"invalid custom_api_url: %s"}`, err)
		}
	}
	action := strings.TrimSpace(args.Action)
	switch action {
	case "create":
		missing := missingRequiredActionSlots("model_management", "create", map[string]string{
			"provider": strings.TrimSpace(args.Provider),
		})
		if len(missing) > 0 {
			return fmt.Sprintf(`{"error":"missing required fields for create: %s"}`, strings.Join(missing, ", "))
		}
		provider := strings.TrimSpace(args.Provider)
		if provider == "" {
			return `{"error":"provider is required for create"}`
		}
		if strings.TrimSpace(args.APIKey) == "" {
			return `{"error":"api_key is required for create"}`
		}
		modelID := strings.TrimSpace(args.ModelID)
		if modelID == "" {
			modelID = provider
		}
		// A5-01: resolve the row this create would actually write BEFORE the
		// capability gate. The store updates an exact id match first, then a
		// legacy provider==id match; the Agent-level upsert-by-provider fallback
		// is last. A resolved row from another provider is a conflict and must
		// be rejected rather than silently rewritten.
		target, err := a.store.AIModel().ResolveUpdateTarget(storeUserID, modelID)
		if err != nil {
			return fmt.Sprintf(`{"error":"failed to inspect existing model configs: %s"}`, err)
		}
		if target == nil {
			target, err = a.findModelByProvider(storeUserID, provider)
			if err != nil {
				return fmt.Sprintf(`{"error":"failed to inspect existing model configs: %s"}`, err)
			}
		}
		if target != nil {
			if !strings.EqualFold(strings.TrimSpace(target.Provider), provider) {
				payload, _ := json.Marshal(map[string]any{
					"error":              fmt.Sprintf("model_id %q belongs to provider %q, not %q; use action=update for that model or choose a different model_id", modelID, target.Provider, provider),
					"error_key":          "model.create.provider_mismatch",
					"code":               "MODEL_PROVIDER_MISMATCH",
					"model_id":           target.ID,
					"existing_provider":  target.Provider,
					"requested_provider": provider,
				})
				return string(payload)
			}
			modelID = target.ID
		}
		// Match the manual settings page: newly created model configs should be
		// enabled unless the caller explicitly asks to keep them disabled.
		enabled := true
		if args.Enabled != nil {
			enabled = *args.Enabled
		}
		name := strings.TrimSpace(args.Name)
		if name == "" {
			name = defaultModelConfigName(provider)
		}
		customModelName := strings.TrimSpace(args.CustomModelName)
		if customModelName == "" && modelProviderSupportsCustomModel(provider) {
			customModelName = defaultModelNameForProvider(provider)
		}
		customAPIURL := strings.TrimSpace(args.CustomAPIURL)
		if !modelProviderSupportsCustomAPIURL(provider) {
			customAPIURL = ""
		}
		// A5-04: omitting reasoning_effort on an existing row keeps the stored
		// value; only a genuinely new row gets the default level.
		reasoningEffort := store.DefaultReasoningEffort
		if trimmed := strings.TrimSpace(args.ReasoningEffort); trimmed != "" {
			normalized, ok := store.NormalizeReasoningEffort(trimmed)
			if !ok {
				return `{"error":"invalid reasoning_effort: expected low, medium, high, xhigh or max"}`
			}
			reasoningEffort = normalized
		} else if target != nil && strings.TrimSpace(target.ReasoningEffort) != "" {
			reasoningEffort = target.ReasoningEffort
		}
		if err := (modelConfigValidator{
			provider:        provider,
			enabled:         enabled,
			apiKey:          strings.TrimSpace(args.APIKey),
			customAPIURL:    customAPIURL,
			customModelName: customModelName,
			modelID:         modelID,
		}).Validate(); err != nil {
			return fmt.Sprintf(`{"error":"%s"}`, err)
		}
		excludeID := ""
		if target != nil {
			excludeID = target.ID
		}
		capabilityUpdate := store.ModelCapabilityUpdate{
			ContextWindow:   args.ContextWindow,
			MaxOutputTokens: args.MaxOutputTokens,
		}
		if args.ContextWindow != nil || args.MaxOutputTokens != nil {
			effectiveContext := store.DefaultContextWindow
			effectiveMaxOutput := store.DefaultMaxOutputTokens
			if target != nil {
				if target.ContextWindow > 0 {
					effectiveContext = target.ContextWindow
				}
				if target.MaxOutputTokens > 0 {
					effectiveMaxOutput = target.MaxOutputTokens
				}
			}
			if args.ContextWindow != nil {
				effectiveContext = *args.ContextWindow
			}
			if args.MaxOutputTokens != nil {
				effectiveMaxOutput = *args.MaxOutputTokens
			}
			if err := store.ValidateModelCapability(effectiveContext, effectiveMaxOutput); err != nil {
				return fmt.Sprintf(`{"error":"invalid model capability: %s"}`, err)
			}
		}
		// Validate the target name before the force path can stop any running
		// trader; a duplicate name must fail without side effects (A4-05 safety
		// side: never stop traders for a request that cannot be written).
		if err := a.ensureUniqueModelName(storeUserID, name, excludeID); err != nil {
			return fmt.Sprintf(`{"error":"%s"}`, err)
		}
		// A4-01: create with an existing provider is an upsert. The capability
		// shrink gate must run here exactly like the update branch, and it must
		// use the same target row the store will write (A5-01). N5: run it even
		// when this upsert would disable the row, matching the update branch.
		var capabilityAffected []kernel.ModelCapabilityImpact
		if target != nil {
			updated := *target
			if args.ContextWindow != nil {
				updated.ContextWindow = *args.ContextWindow
			}
			if args.MaxOutputTokens != nil {
				updated.MaxOutputTokens = *args.MaxOutputTokens
			}
			updated.ReasoningEffort = reasoningEffort
			affected, blockedJSON := a.checkModelCapabilityBeforeWrite(storeUserID, target, &updated, args.Force)
			if blockedJSON != "" {
				return blockedJSON
			}
			capabilityAffected = affected
		}
		// A5-03: new rows use the explicit provider; existing rows are resolved
		// by the store from the same id the gate just validated.
		targetID, writeErr := a.store.AIModel().UpsertWithProvider(
			storeUserID,
			modelID,
			provider,
			name,
			enabled,
			strings.TrimSpace(args.APIKey),
			customAPIURL,
			customModelName,
			reasoningEffort,
			capabilityUpdate,
		)
		if writeErr != nil {
			if len(capabilityAffected) > 0 {
				return a.modelWriteFailedAfterStoppingJson("create", capabilityAffected, writeErr)
			}
			return fmt.Sprintf(`{"error":"failed to create model config: %s"}`, writeErr)
		}
		if a.traderManager != nil && target != nil {
			if len(capabilityAffected) > 0 {
				a.scheduleModelReload(storeUserID, []string{targetID})
			} else {
				_ = a.traderManager.ReloadTradersUsingModels(a.store, storeUserID, []string{targetID})
			}
		}
		model, err := a.store.AIModel().Get(storeUserID, targetID)
		if err != nil {
			return fmt.Sprintf(`{"error":"model created but failed to reload: %s"}`, err)
		}
		result, _ := json.Marshal(map[string]any{
			"status": "ok",
			"action": "create",
			"model":  safeModelForTool(model),
		})
		var payload any
		if err := json.Unmarshal(result, &payload); err == nil {
			if len(capabilityAffected) > 0 {
				if m, ok := payload.(map[string]any); ok {
					m["forced"] = true
					m["affected_traders"] = capabilityAffected
					m["stopped_traders"] = len(capabilityAffected)
					m["reload_pending"] = true
					m["reload_mode"] = "async_full_load"
					m["warning"] = kernel.ForcedStopSuccessMessage(a.agentLanguage(), len(capabilityAffected))
				}
			}
			result, _ = json.Marshal(stripSensitiveToolFields(payload))
		}
		return string(result)
	case "update":
		modelID := strings.TrimSpace(args.ModelID)
		if modelID == "" {
			return `{"error":"model_id is required for update"}`
		}
		existing, err := a.store.AIModel().Get(storeUserID, modelID)
		if err != nil {
			return fmt.Sprintf(`{"error":"failed to load model config: %s"}`, err)
		}
		enabled := existing.Enabled
		if args.Enabled != nil {
			enabled = *args.Enabled
		}
		customAPIURL := existing.CustomAPIURL
		if strings.TrimSpace(args.CustomAPIURL) != "" {
			customAPIURL = strings.TrimSpace(args.CustomAPIURL)
		}
		customModelName := existing.CustomModelName
		if strings.TrimSpace(args.CustomModelName) != "" {
			customModelName = strings.TrimSpace(args.CustomModelName)
		}
		reasoningEffort := existing.ReasoningEffort
		if reasoningEffort == "" {
			reasoningEffort = store.DefaultReasoningEffort
		}
		if strings.TrimSpace(args.ReasoningEffort) != "" {
			normalized, ok := store.NormalizeReasoningEffort(args.ReasoningEffort)
			if !ok {
				return `{"error":"invalid reasoning_effort: expected low, medium, high, xhigh or max"}`
			}
			reasoningEffort = normalized
		}
		apiKey := strings.TrimSpace(args.APIKey)
		effectiveAPIKey := string(existing.APIKey)
		if apiKey != "" {
			effectiveAPIKey = apiKey
		}
		if err := (modelConfigValidator{
			provider:        existing.Provider,
			enabled:         enabled,
			apiKey:          effectiveAPIKey,
			customAPIURL:    customAPIURL,
			customModelName: customModelName,
			modelID:         existing.ID,
		}).Validate(); err != nil {
			return fmt.Sprintf(`{"error":"%s"}`, err)
		}
		if trimmed := strings.TrimSpace(args.Name); trimmed != "" && !sameEntityName(trimmed, existing.Name) {
			if err := a.ensureUniqueModelName(storeUserID, trimmed, existing.ID); err != nil {
				return fmt.Sprintf(`{"error":"%s"}`, err)
			}
		}
		capabilityUpdate := store.ModelCapabilityUpdate{
			ContextWindow:   args.ContextWindow,
			MaxOutputTokens: args.MaxOutputTokens,
		}
		if args.ContextWindow != nil || args.MaxOutputTokens != nil {
			effectiveContext := existing.ContextWindow
			effectiveMaxOutput := existing.MaxOutputTokens
			if effectiveContext <= 0 {
				effectiveContext = store.DefaultContextWindow
			}
			if effectiveMaxOutput <= 0 {
				effectiveMaxOutput = store.DefaultMaxOutputTokens
			}
			if args.ContextWindow != nil {
				effectiveContext = *args.ContextWindow
			}
			if args.MaxOutputTokens != nil {
				effectiveMaxOutput = *args.MaxOutputTokens
			}
			if err := store.ValidateModelCapability(effectiveContext, effectiveMaxOutput); err != nil {
				return fmt.Sprintf(`{"error":"invalid model capability: %s"}`, err)
			}
		}
		// A3-01 / N5: check running traders bound to this model before applying a
		// capability/effort change that would overflow their rendered prompt. The
		// gate must run for disabled models too: a disable plus shrink in one
		// write must not skip the check just because the resulting model is
		// disabled (the normal disable path stops the bound traders, but the
		// stopped state is written after this check, and a failed reload must not
		// leave an over-budget trader running silently).
		var capabilityAffected []kernel.ModelCapabilityImpact
		updatedModel := *existing
		if args.ContextWindow != nil {
			updatedModel.ContextWindow = *args.ContextWindow
		}
		if args.MaxOutputTokens != nil {
			updatedModel.MaxOutputTokens = *args.MaxOutputTokens
		}
		updatedModel.ReasoningEffort = reasoningEffort
		affected, blockedJSON := a.checkModelCapabilityBeforeWrite(storeUserID, existing, &updatedModel, args.Force)
		if blockedJSON != "" {
			return blockedJSON
		}
		capabilityAffected = affected
		if err := a.store.AIModel().UpdateWithNameAndCapability(
			storeUserID,
			existing.ID,
			strings.TrimSpace(args.Name),
			enabled,
			apiKey,
			customAPIURL,
			customModelName,
			reasoningEffort,
			capabilityUpdate,
		); err != nil {
			if len(capabilityAffected) > 0 {
				return a.modelWriteFailedAfterStoppingJson("update", capabilityAffected, err)
			}
			return fmt.Sprintf(`{"error":"failed to update model config: %s"}`, err)
		}
		var reloadWarning string
		reloadPending := false
		if a.traderManager != nil {
			if len(capabilityAffected) > 0 {
				a.scheduleModelReload(storeUserID, []string{existing.ID})
				reloadPending = true
			} else if reloadErr := a.traderManager.ReloadTradersUsingModels(a.store, storeUserID, []string{existing.ID}); reloadErr != nil {
				a.log().Warn("failed to reload traders after model update", "model_id", existing.ID, "error", reloadErr)
				reloadWarning = "model config saved but running traders could not be reloaded; restart affected traders to apply the new budget"
			}
		}
		updated, err := a.store.AIModel().Get(storeUserID, existing.ID)
		if err != nil {
			return fmt.Sprintf(`{"error":"model updated but failed to reload: %s"}`, err)
		}
		modelPayload := map[string]any{
			"status": "ok",
			"action": "update",
			"model":  safeModelForTool(updated),
		}
		if reloadWarning != "" {
			modelPayload["warning"] = reloadWarning
		}
		if len(capabilityAffected) > 0 {
			modelPayload["forced"] = true
			modelPayload["affected_traders"] = capabilityAffected
			modelPayload["stopped_traders"] = len(capabilityAffected)
			modelPayload["reload_pending"] = reloadPending
			modelPayload["reload_mode"] = "async_full_load"
			if reloadWarning == "" {
				modelPayload["warning"] = kernel.ForcedStopSuccessMessage(a.agentLanguage(), len(capabilityAffected))
			}
		}
		result, _ := json.Marshal(modelPayload)
		var payload any
		if err := json.Unmarshal(result, &payload); err == nil {
			result, _ = json.Marshal(stripSensitiveToolFields(payload))
		}
		return string(result)
	case "delete":
		modelID := strings.TrimSpace(args.ModelID)
		if modelID == "" {
			return `{"error":"model_id is required for delete"}`
		}
		if err := a.store.AIModel().Delete(storeUserID, modelID); err != nil {
			return fmt.Sprintf(`{"error":"failed to delete model config: %s"}`, err)
		}
		if a.traderManager != nil {
			if reloadErr := a.traderManager.ReloadTradersUsingModels(a.store, storeUserID, []string{modelID}); reloadErr != nil {
				a.log().Warn("failed to reload traders after model delete", "model_id", modelID, "error", reloadErr)
			}
		}
		result, _ := json.Marshal(map[string]any{
			"status":   "ok",
			"action":   "delete",
			"model_id": modelID,
		})
		return string(result)
	default:
		return `{"error":"invalid action"}`
	}
}

func (a *Agent) toolGetStrategies(storeUserID string) string {
	if a.store == nil {
		return `{"error":"store unavailable"}`
	}
	strategies, err := a.store.Strategy().List(storeUserID)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to load strategies: %s"}`, err)
	}
	safeStrategies := make([]safeStrategyToolConfig, 0, len(strategies))
	for _, strategy := range strategies {
		if !store.IsVisibleStrategy(strategy) {
			continue
		}
		safeStrategies = append(safeStrategies, safeStrategyForTool(strategy))
	}
	result, _ := json.Marshal(map[string]any{
		"strategies": safeStrategies,
		"count":      len(safeStrategies),
	})
	return string(result)
}

func (a *Agent) toolManageStrategy(storeUserID, argsJSON string) string {
	if a.store == nil {
		return `{"error":"store unavailable"}`
	}
	var args struct {
		Action       string         `json:"action"`
		StrategyID   string         `json:"strategy_id"`
		Name         string         `json:"name"`
		Description  string         `json:"description"`
		Lang         string         `json:"lang"`
		AllowClamped bool           `json:"allow_clamped_update"`
		Confirmed    bool           `json:"confirmed"`
		Config       map[string]any `json:"config"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
	}

	switch strings.TrimSpace(args.Action) {
	case "list":
		return a.toolGetStrategies(storeUserID)
	case "get_default_config":
		lang := strings.TrimSpace(args.Lang)
		if lang != "zh" {
			lang = "en"
		}
		cfg := store.GetDefaultStrategyConfig(lang)
		payload, _ := json.Marshal(map[string]any{
			"status": "ok",
			"action": "get_default_config",
			"config": cfg,
		})
		return string(payload)
	case "create":
		name := strings.TrimSpace(args.Name)
		if name == "" {
			return `{"error":"name is required for create"}`
		}
		if !args.Confirmed {
			return `{"error":"strategy create requires explicit chat confirmation before execution. Present the strategy config summary to the user and ask them to reply 确认创建; do not claim the strategy was created.","requires_confirmation":true}`
		}
		if lockedField, ok := strategyConfigContainsLockedField(args.Config); ok {
			return fmt.Sprintf(`{"error":"%s"}`, strategyLockedFieldError("zh", lockedField))
		}
		if errPayload := strategyConfigUnknownFieldError(args.Config); errPayload != "" {
			return errPayload
		}
		if err := a.ensureUniqueStrategyName(storeUserID, name, ""); err != nil {
			return fmt.Sprintf(`{"error":"%s"}`, err)
		}
		defaultConfig := store.GetDefaultStrategyConfig(strings.TrimSpace(args.Lang))
		var cfg any = defaultConfig
		var warnings []string
		if len(args.Config) > 0 {
			merged, err := store.MergeStrategyConfig(defaultConfig, args.Config)
			if err != nil {
				return fmt.Sprintf(`{"error":"invalid strategy config: %s"}`, err)
			}
			before := merged
			merged.ClampLimits()
			warnings = store.StrategyClampWarnings(before, merged, merged.Language)
			if len(warnings) > 0 && !args.AllowClamped {
				return fmt.Sprintf(`{"error":"%s"}`, formatRiskControlRefusalPrompt(merged.Language, warnings, "确认应用"))
			}
			// Creating a strategy template has no bound traders, so there is no
			// model window to block or warn on yet.
			cfg = merged
		}
		configJSON, err := json.Marshal(cfg)
		if err != nil {
			return fmt.Sprintf(`{"error":"failed to serialize strategy config: %s"}`, err)
		}
		record := &store.Strategy{
			ID:          fmt.Sprintf("strategy_%d", time.Now().UnixNano()),
			UserID:      storeUserID,
			Name:        name,
			Description: strings.TrimSpace(args.Description),
			IsDefault:   false,
			Config:      string(configJSON),
		}
		if err := a.store.Strategy().Create(record); err != nil {
			return fmt.Sprintf(`{"error":"failed to create strategy: %s"}`, err)
		}
		payload, _ := json.Marshal(map[string]any{
			"status":   "ok",
			"action":   "create",
			"strategy": safeStrategyForTool(record),
			"warnings": warnings,
		})
		return string(payload)
	case "update":
		strategyID := strings.TrimSpace(args.StrategyID)
		if strategyID == "" {
			return `{"error":"strategy_id is required for update"}`
		}
		if lockedField, ok := strategyConfigContainsLockedField(args.Config); ok {
			return fmt.Sprintf(`{"error":"%s"}`, strategyLockedFieldError("zh", lockedField))
		}
		if errPayload := strategyConfigUnknownFieldError(args.Config); errPayload != "" {
			return errPayload
		}
		existing, err := a.store.Strategy().Get(storeUserID, strategyID)
		if err != nil {
			return fmt.Sprintf(`{"error":"failed to load strategy: %s"}`, err)
		}
		if existing.IsDefault {
			return `{"error":"cannot modify system default strategy"}`
		}
		name := existing.Name
		if trimmed := strings.TrimSpace(args.Name); trimmed != "" {
			name = trimmed
		}
		if !sameEntityName(name, existing.Name) {
			if err := a.ensureUniqueStrategyName(storeUserID, name, existing.ID); err != nil {
				return fmt.Sprintf(`{"error":"%s"}`, err)
			}
		}
		description := existing.Description
		if trimmed := strings.TrimSpace(args.Description); trimmed != "" {
			description = trimmed
		}
		configJSON := existing.Config
		var warnings []string
		if len(args.Config) > 0 {
			var existingConfig store.StrategyConfig
			if strings.TrimSpace(existing.Config) != "" {
				if err := json.Unmarshal([]byte(existing.Config), &existingConfig); err != nil {
					return fmt.Sprintf(`{"error":"failed to load existing strategy config: %s"}`, err)
				}
			}
			merged, err := store.MergeStrategyConfig(existingConfig, args.Config)
			if err != nil {
				return fmt.Sprintf(`{"error":"invalid strategy config: %s"}`, err)
			}
			before := merged
			merged.ClampLimits()
			warnings = store.StrategyClampWarnings(before, merged, merged.Language)
			if len(warnings) > 0 && !args.AllowClamped {
				return fmt.Sprintf(`{"error":"%s"}`, formatRiskControlRefusalPrompt(merged.Language, warnings, "确认应用"))
			}
			boundModels, allDisabled := a.boundModelsForStrategy(storeUserID, existing.ID)
			basis := a.livePromptBasisForStrategy(storeUserID, existing.ID, &merged)
			estimate := merged.EstimateTokens()
			estimate = estimate.ApplyPromptBasis(basis.Global, basis.Observed, basis.Rendered, basis.UpperBound)
			estimate = estimate.WithModelLimitsBasis(boundModels, func(model *store.AIModel) int {
				if model == nil {
					return basis.Global
				}
				if value := basis.ByModel[model.ID]; value > 0 {
					return value
				}
				if basis.NoLive > 0 {
					return basis.NoLive
				}
				return basis.Global
			})
			if allDisabled {
				estimate.Notices = append(estimate.Notices, store.AllBoundModelsDisabledNotice(merged.Language))
				warnings = append(warnings, estimate.Notices...)
			}
			if estimate.ExceedsAllModelLimits() {
				payload, _ := json.Marshal(map[string]any{
					"error":          estimate.StrategyTokenRejectionMessage(merged.Language),
					"code":           "STRATEGY_TOKEN_OVER_LIMIT",
					"token_estimate": estimate,
				})
				return string(payload)
			}
			warnings = append(warnings, estimate.StrategyTokenWarnings(merged.Language)...)
			normalized, err := json.Marshal(merged)
			if err != nil {
				return fmt.Sprintf(`{"error":"failed to serialize strategy config: %s"}`, err)
			}
			configJSON = string(normalized)
		}
		record := &store.Strategy{
			ID:          existing.ID,
			UserID:      storeUserID,
			Name:        name,
			Description: description,
			Config:      configJSON,
		}
		if err := a.store.Strategy().Update(record); err != nil {
			return fmt.Sprintf(`{"error":"failed to update strategy: %s"}`, err)
		}
		updated, err := a.store.Strategy().Get(storeUserID, existing.ID)
		if err != nil {
			return fmt.Sprintf(`{"error":"strategy updated but failed to reload: %s"}`, err)
		}
		payload, _ := json.Marshal(map[string]any{
			"status":   "ok",
			"action":   "update",
			"strategy": safeStrategyForTool(updated),
			"warnings": warnings,
		})
		return string(payload)
	case "delete":
		strategyID := strings.TrimSpace(args.StrategyID)
		if strategyID == "" {
			return `{"error":"strategy_id is required for delete"}`
		}
		if err := a.store.Strategy().Delete(storeUserID, strategyID); err != nil {
			return fmt.Sprintf(`{"error":"failed to delete strategy: %s"}`, err)
		}
		payload, _ := json.Marshal(map[string]any{
			"status":      "ok",
			"action":      "delete",
			"strategy_id": strategyID,
		})
		return string(payload)
	case "duplicate":
		sourceID := strings.TrimSpace(args.StrategyID)
		name := strings.TrimSpace(args.Name)
		if sourceID == "" {
			return `{"error":"strategy_id is required for duplicate"}`
		}
		if name == "" {
			return `{"error":"name is required for duplicate"}`
		}
		if err := a.ensureUniqueStrategyName(storeUserID, name, ""); err != nil {
			return fmt.Sprintf(`{"error":"%s"}`, err)
		}
		newID := fmt.Sprintf("strategy_%d", time.Now().UnixNano())
		if err := a.store.Strategy().Duplicate(storeUserID, sourceID, newID, name); err != nil {
			return fmt.Sprintf(`{"error":"failed to duplicate strategy: %s"}`, err)
		}
		created, err := a.store.Strategy().Get(storeUserID, newID)
		if err != nil {
			return fmt.Sprintf(`{"error":"strategy duplicated but failed to reload: %s"}`, err)
		}
		payload, _ := json.Marshal(map[string]any{
			"status":   "ok",
			"action":   "duplicate",
			"strategy": safeStrategyForTool(created),
		})
		return string(payload)
	default:
		return `{"error":"invalid action"}`
	}
}

func (a *Agent) toolManageTrader(storeUserID, argsJSON string) string {
	if a.store == nil {
		return `{"error":"store unavailable"}`
	}
	var args manageTraderArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
	}

	switch strings.TrimSpace(args.Action) {
	case "list":
		return a.toolListTraders(storeUserID)
	case "create":
		return a.toolCreateTrader(storeUserID, args)
	case "update":
		return a.toolUpdateTrader(storeUserID, args)
	case "delete":
		return a.toolDeleteTrader(storeUserID, strings.TrimSpace(args.TraderID))
	case "start":
		return a.toolStartTrader(storeUserID, strings.TrimSpace(args.TraderID))
	case "stop":
		return a.toolStopTrader(storeUserID, strings.TrimSpace(args.TraderID))
	default:
		return `{"error":"invalid action"}`
	}
}

func (a *Agent) toolListTraders(storeUserID string) string {
	traders, err := a.store.Trader().List(storeUserID)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to list traders: %s"}`, err)
	}
	if len(traders) == 0 && a != nil && a.store != nil {
		if all, listErr := a.store.Trader().ListAll(); listErr == nil && len(all) > 0 {
			counts := make(map[string]int)
			for _, trader := range all {
				uid := strings.TrimSpace(trader.UserID)
				if uid == "" {
					uid = "default"
				}
				counts[uid]++
			}
			a.log().Warn("toolListTraders returned empty for current store user while traders exist under other user scopes",
				"store_user_id", storeUserID,
				"known_user_scopes", counts,
			)
		}
	}
	safeTraders := make([]safeTraderToolConfig, 0, len(traders))
	for _, traderCfg := range traders {
		if !store.IsVisibleTrader(traderCfg) {
			continue
		}
		isRunning := traderCfg.IsRunning
		if a.traderManager != nil {
			if memTrader, err := a.traderManager.GetTrader(traderCfg.ID); err == nil {
				if running, ok := memTrader.GetStatus()["is_running"].(bool); ok {
					isRunning = running
				}
			}
		}
		safeTraders = append(safeTraders, safeTraderForTool(traderCfg, isRunning))
	}
	result, _ := json.Marshal(map[string]any{
		"traders": safeTraders,
		"count":   len(safeTraders),
	})
	return string(result)
}

func (a *Agent) validateTraderReferences(storeUserID, aiModelID, exchangeID, strategyID string) error {
	return (traderBindingValidator{
		store:       a.store,
		storeUserID: storeUserID,
		aiModelID:   aiModelID,
		exchangeID:  exchangeID,
		strategyID:  strategyID,
	}).Validate()
}

func (a *Agent) toolCreateTrader(storeUserID string, args manageTraderArgs) string {
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return `{"error":"name is required for create"}`
	}
	if err := a.ensureUniqueTraderName(storeUserID, name, ""); err != nil {
		return fmt.Sprintf(`{"error":"%s"}`, err)
	}
	if err := a.validateTraderReferences(storeUserID, args.AIModelID, args.ExchangeID, args.StrategyID); err != nil {
		return fmt.Sprintf(`{"error":"%s"}`, err)
	}
	exchangeCfg, err := a.store.Exchange().GetByID(storeUserID, strings.TrimSpace(args.ExchangeID))
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to load exchange config: %s"}`, err)
	}
	scanInterval := manualTraderScanIntervalMin
	if args.ScanIntervalMinutes != nil && *args.ScanIntervalMinutes > 0 {
		scanInterval = *args.ScanIntervalMinutes
		if scanInterval < manualTraderScanIntervalMin {
			scanInterval = manualTraderScanIntervalMin
		}
		if scanInterval > manualTraderScanIntervalMax {
			scanInterval = manualTraderScanIntervalMax
		}
	}
	initialBalance, err := traderInitialBalanceFetcher(exchangeCfg, storeUserID)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to auto-read trader initial balance from exchange: %s"}`, err)
	}
	isCrossMargin := true
	if args.IsCrossMargin != nil {
		isCrossMargin = *args.IsCrossMargin
	}
	btcEthLeverage := 10
	altcoinLeverage := 5
	overrideBasePrompt := false
	systemPromptTemplate := "default"
	exchangeIDShort := strings.TrimSpace(args.ExchangeID)
	if len(exchangeIDShort) > 8 {
		exchangeIDShort = exchangeIDShort[:8]
	}
	traderID := fmt.Sprintf("%s_%s_%d", exchangeIDShort, strings.TrimSpace(args.AIModelID), time.Now().Unix())
	record := &store.Trader{
		ID:                   traderID,
		UserID:               storeUserID,
		Name:                 name,
		AIModelID:            strings.TrimSpace(args.AIModelID),
		ExchangeID:           strings.TrimSpace(args.ExchangeID),
		StrategyID:           strings.TrimSpace(args.StrategyID),
		InitialBalance:       initialBalance,
		ScanIntervalMinutes:  scanInterval,
		IsRunning:            false,
		IsCrossMargin:        isCrossMargin,
		ShowInCompetition:    true,
		BTCETHLeverage:       btcEthLeverage,
		AltcoinLeverage:      altcoinLeverage,
		TradingSymbols:       "",
		CustomPrompt:         "",
		OverrideBasePrompt:   overrideBasePrompt,
		SystemPromptTemplate: systemPromptTemplate,
	}
	if err := a.store.Trader().Create(record); err != nil {
		return fmt.Sprintf(`{"error":"failed to create trader: %s"}`, err)
	}
	if a.traderManager != nil {
		_ = a.traderManager.LoadUserTradersFromStore(a.store, storeUserID)
	}
	result, _ := json.Marshal(map[string]any{
		"status": "ok",
		"action": "create",
		"trader": safeTraderForTool(record, false),
	})
	return string(result)
}

func (a *Agent) toolUpdateTrader(storeUserID string, args manageTraderArgs) string {
	traderID := strings.TrimSpace(args.TraderID)
	if traderID == "" {
		return `{"error":"trader_id is required for update"}`
	}
	traders, err := a.store.Trader().List(storeUserID)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to load traders: %s"}`, err)
	}
	var existing *store.Trader
	for _, item := range traders {
		if item.ID == traderID {
			existing = item
			break
		}
	}
	if existing == nil {
		return `{"error":"trader not found"}`
	}
	if trimmed := strings.TrimSpace(args.Name); trimmed != "" && !sameEntityName(trimmed, existing.Name) {
		return `{"error":"trader rename is not supported here; only bindings, scan interval, and margin mode can be edited"}`
	}
	aiModelID := existing.AIModelID
	if trimmed := strings.TrimSpace(args.AIModelID); trimmed != "" {
		aiModelID = trimmed
	}
	exchangeID := existing.ExchangeID
	if trimmed := strings.TrimSpace(args.ExchangeID); trimmed != "" {
		exchangeID = trimmed
	}
	strategyID := existing.StrategyID
	if trimmed := strings.TrimSpace(args.StrategyID); trimmed != "" {
		strategyID = trimmed
	}
	// B3-6: resolve a legacy provider-slug binding to the exact model id so a
	// strategy-only edit is not rejected and the row heals on save.
	if resolved, err := a.store.AIModel().ResolveByIDOrProvider(storeUserID, aiModelID); err == nil && resolved != nil {
		aiModelID = resolved.ID
	}
	if err := a.validateTraderReferences(storeUserID, aiModelID, exchangeID, strategyID); err != nil {
		return fmt.Sprintf(`{"error":"%s"}`, err)
	}
	// A binding change must pass the same token gate as start before the update
	// is applied. Blocked updates preserve the old binding and running state.
	if aiModelID != existing.AIModelID || strategyID != existing.StrategyID {
		prospective, err := a.store.Trader().GetFullConfigWithBindings(storeUserID, traderID, aiModelID, strategyID, exchangeID)
		if err != nil {
			payload, _ := json.Marshal(map[string]any{
				"error":     "failed to resolve the new trader binding: " + err.Error(),
				"action":    "update",
				"error_key": "trader.update.invalid_binding",
			})
			return string(payload)
		}
		if prospective.AIModel == nil || !prospective.AIModel.Enabled {
			modelName := ""
			if prospective.AIModel != nil {
				modelName = prospective.AIModel.Name
			}
			payload, _ := json.Marshal(map[string]any{
				"error":      "trader update blocked: the bound AI model is disabled",
				"blocked":    true,
				"action":     "update",
				"error_key":  "trader.update.model_disabled",
				"model_name": modelName,
			})
			return string(payload)
		}
		live, observed, observedHash := a.traderLivePromptContext(storeUserID, traderID)
		gate := kernel.CheckStrategyTokenGateWithContext(prospective, live, observed, observedHash)
		if gate.Blocked {
			payload, _ := json.Marshal(map[string]any{
				"error":      "trader update blocked by the token gate: " + gate.Reason,
				"blocked":    true,
				"action":     "update",
				"error_key":  "trader.update.token_over_limit",
				"reason":     gate.Reason,
				"token_gate": gate,
			})
			return string(payload)
		}
	}
	record := &store.Trader{
		ID:                   existing.ID,
		UserID:               storeUserID,
		Name:                 existing.Name,
		AIModelID:            aiModelID,
		ExchangeID:           exchangeID,
		StrategyID:           strategyID,
		InitialBalance:       existing.InitialBalance,
		ScanIntervalMinutes:  existing.ScanIntervalMinutes,
		IsRunning:            existing.IsRunning,
		IsCrossMargin:        existing.IsCrossMargin,
		ShowInCompetition:    existing.ShowInCompetition,
		BTCETHLeverage:       existing.BTCETHLeverage,
		AltcoinLeverage:      existing.AltcoinLeverage,
		TradingSymbols:       existing.TradingSymbols,
		CustomPrompt:         existing.CustomPrompt,
		OverrideBasePrompt:   existing.OverrideBasePrompt,
		SystemPromptTemplate: existing.SystemPromptTemplate,
	}
	if args.ScanIntervalMinutes != nil && *args.ScanIntervalMinutes > 0 {
		record.ScanIntervalMinutes = *args.ScanIntervalMinutes
		if record.ScanIntervalMinutes < manualTraderScanIntervalMin {
			record.ScanIntervalMinutes = manualTraderScanIntervalMin
		}
		if record.ScanIntervalMinutes > manualTraderScanIntervalMax {
			record.ScanIntervalMinutes = manualTraderScanIntervalMax
		}
	}
	if args.IsCrossMargin != nil {
		record.IsCrossMargin = *args.IsCrossMargin
	}
	if err := a.store.Trader().Update(record); err != nil {
		return fmt.Sprintf(`{"error":"failed to update trader: %s"}`, err)
	}
	exchangeRebound := exchangeID != existing.ExchangeID
	if exchangeRebound {
		// 换绑交易所：旧初始余额属于原来那个账户。与页面编辑一致，重置后在加载时以新账户的本金重建
		record.InitialBalance = 0
		if err := a.store.Trader().UpdateInitialBalance(storeUserID, record.ID, 0); err != nil {
			return fmt.Sprintf(`{"error":"failed to reset the trader initial balance after rebinding the exchange: %s"}`, err)
		}
	}
	wasRunning := existing.IsRunning
	if a.traderManager != nil {
		a.traderManager.RemoveTrader(record.ID)
		if loadErr := a.traderManager.LoadUserTradersFromStore(a.store, storeUserID); loadErr != nil && wasRunning {
			a.log().Warn("failed to reload trader after update", "trader_id", record.ID, "error", loadErr)
			_ = a.store.Trader().MarkStopped(storeUserID, record.ID, store.TraderStopReasonRuntimeError+": reload_failed")
		}
	}
	// Report the persisted state, not the pre-update flag: the manager's
	// auto-start gate may have stopped the trader while loading (A3-02).
	persisted := record
	if latest, err := a.store.Trader().GetByID(record.ID); err == nil && latest != nil {
		persisted = latest
	}
	payload := map[string]any{
		"status": "ok",
		"action": "update",
		"trader": safeTraderForTool(persisted, persisted.IsRunning),
		// 换绑交易所时初始余额被重置：技能层据此告诉用户
		"initial_balance_reset": exchangeRebound,
	}
	if wasRunning && !persisted.IsRunning {
		payload["start_blocked"] = true
		payload["last_stop_reason"] = persisted.LastStopReason
		payload["warning"] = fmt.Sprintf("机器人配置已更新，但当前配置未通过启动门禁，已持久化为停止状态：%s", persisted.LastStopReason)
	}
	result, _ := json.Marshal(payload)
	return string(result)
}

func (a *Agent) toolDeleteTrader(storeUserID, traderID string) string {
	if traderID == "" {
		return `{"error":"trader_id is required for delete"}`
	}
	if a.traderManager != nil {
		if trader, err := a.traderManager.GetTrader(traderID); err == nil {
			if running, ok := trader.GetStatus()["is_running"].(bool); ok && running {
				return `{"error":"trader is running; stop it before deleting"}`
			}
		}
	}
	if record, err := a.store.Trader().GetFullConfig(storeUserID, traderID); err == nil && record != nil && record.Trader != nil && record.Trader.IsRunning {
		return `{"error":"trader is running; stop it before deleting"}`
	}
	if traders, err := a.store.Trader().List(storeUserID); err == nil {
		for _, trader := range traders {
			if trader != nil && trader.ID == traderID && trader.IsRunning {
				return `{"error":"trader is running; stop it before deleting"}`
			}
		}
	}
	if err := a.store.Trader().Delete(storeUserID, traderID); err != nil {
		return fmt.Sprintf(`{"error":"failed to delete trader: %s"}`, err)
	}
	if a.traderManager != nil {
		a.traderManager.RemoveTrader(traderID)
	}
	result, _ := json.Marshal(map[string]any{
		"status":    "ok",
		"action":    "delete",
		"trader_id": traderID,
	})
	return string(result)
}

// runStartedTrader runs a started trader and persists runtime_error if Run
// returns an error (for example a grid initialization failure), so a failed
// manual start never leaves is_running=true behind (A3-06).
func (a *Agent) runStartedTrader(storeUserID, traderID string, run func() error) {
	if err := run(); err != nil {
		a.logger.Error("agent tool trader runtime error", "trader_id", traderID, "error", err)
		if markErr := a.store.Trader().MarkStopped(storeUserID, traderID, store.TraderStopReasonRuntimeError+": "+err.Error()); markErr != nil {
			a.logger.Error("failed to persist runtime stop", "trader_id", traderID, "error", markErr)
		}
	}
}

// livePromptTotalForStrategy is the Agent counterpart of the REST save gate: it
// takes the worst production-rendered prompt across bound traders, including
// each trader's DB positions/orders, and falls back to the conservative
// MaxPositions upper bound when no live context is available (A4-03).
type agentPromptBasis struct {
	Global   int
	ByModel  map[string]int
	NoLive   int
	Rendered bool
	// Observed is the runtime observation that raised Global above the rendered
	// estimate (0 when the global basis is purely rendered). A5-15.
	Observed int
	// UpperBound marks the no-bound-trader conservative MaxPositions estimate.
	UpperBound bool
}

// livePromptBasisForStrategy is the Agent counterpart of the REST save gate: it
// computes the global worst prompt plus the worst prompt for the traders bound
// to each model id (A4-03). A position-heavy trader must not block a model
// whose own trader has no positions.
func (a *Agent) livePromptBasisForStrategy(storeUserID, strategyID string, cfg *store.StrategyConfig) agentPromptBasis {
	if a == nil || a.store == nil || cfg == nil || !kernel.IsAITradingStrategy(cfg) {
		return agentPromptBasis{}
	}
	normalized := *cfg
	normalized.ClampLimits()
	noLiveEstimate := kernel.EstimateStrategyPromptTokens(&normalized)
	noLive := noLiveEstimate.InputTokens
	conservative := func() agentPromptBasis {
		live := kernel.ConservativePromptLiveContext(store.MaxPositions)
		estimate := kernel.EstimateStrategyPromptTokensWithContext(&normalized, &live)
		return agentPromptBasis{Global: estimate.InputTokens, NoLive: noLive, Rendered: estimate.Rendered, UpperBound: true}
	}
	if strings.TrimSpace(storeUserID) == "" || strings.TrimSpace(strategyID) == "" {
		return conservative()
	}
	traders, err := a.store.Trader().ListByStrategyID(storeUserID, strategyID)
	if err != nil || len(traders) == 0 {
		if err != nil {
			a.logger.Warn("failed to list bound traders for prompt estimate; using conservative upper bound", "error", err)
		}
		return conservative()
	}
	basis := agentPromptBasis{ByModel: make(map[string]int), NoLive: noLive, Rendered: noLiveEstimate.Rendered}
	for _, trader := range traders {
		if trader == nil {
			continue
		}
		var boundModel *store.AIModel
		modelID := strings.TrimSpace(trader.AIModelID)
		if model, resolveErr := a.store.AIModel().ResolveByIDOrProvider(storeUserID, modelID); resolveErr == nil && model != nil {
			modelID = model.ID
			boundModel = model
		}
		live, loadErr := kernel.LoadTraderLivePromptContext(a.store, trader.ID)
		if loadErr != nil {
			a.logger.Warn("failed to load live positions for prompt estimate; using conservative upper bound",
				"trader_id", trader.ID, "error", loadErr)
			live = kernel.ConservativePromptLiveContext(store.MaxPositions)
		}
		estimate := kernel.EstimateStrategyPromptTokensWithContext(&normalized, &live)
		total := estimate.InputTokens
		observed, observedHash := 0, ""
		if a.traderManager != nil {
			if instance, getErr := a.traderManager.GetTrader(trader.ID); getErr == nil {
				observed, observedHash = instance.LastPromptObservation()
			}
		}
		if observed <= 0 {
			// A4-03: persisted last real prompt as a lower bound before reload.
			observed, observedHash = trader.LastPromptInputTokens, trader.LastPromptConfigHash
		}
		// A5-02: only an observation measured against this exact configuration
		// is a valid lower bound; a strategy/binding change invalidates it.
		observed = kernel.ObservedPromptInputForConfig(&normalized, boundModel, observed, observedHash)
		if observed > total {
			total = observed
		}
		if estimate.Rendered {
			basis.Rendered = true
		}
		if total > basis.Global {
			basis.Global = total
			if observed > estimate.InputTokens {
				basis.Observed = observed
			} else {
				basis.Observed = 0
			}
		}
		if modelID != "" && total > basis.ByModel[modelID] {
			basis.ByModel[modelID] = total
		}
	}
	if basis.Global == 0 {
		return conservative()
	}
	return basis
}

// traderLivePromptContext loads the trader's DB positions/orders for the gate
// (A4-03) plus the last observed runtime prompt size and the config hash it was
// measured against (A5-02). A DB error falls back to the conservative
// MaxPositions upper bound instead of assuming no positions.
func (a *Agent) traderLivePromptContext(storeUserID, traderID string) (*kernel.PromptLiveContext, int, string) {
	live := kernel.ConservativePromptLiveContext(store.MaxPositions)
	if a.store != nil {
		if loaded, err := kernel.LoadTraderLivePromptContext(a.store, traderID); err == nil {
			live = loaded
		} else {
			a.logger.Warn("failed to load live positions for trader gate; using conservative upper bound",
				"trader_id", traderID, "error", err)
		}
	}
	observed, observedHash := 0, ""
	if a.traderManager != nil {
		if instance, err := a.traderManager.GetTrader(traderID); err == nil {
			observed, observedHash = instance.LastPromptObservation()
		}
	}
	if observed <= 0 && a.store != nil {
		if row, err := a.store.Trader().GetByID(traderID); err == nil && row != nil {
			observed, observedHash = row.LastPromptInputTokens, row.LastPromptConfigHash
		}
	}
	return &live, observed, observedHash
}

func (a *Agent) toolStartTrader(storeUserID, traderID string) string {
	if traderID == "" {
		return `{"error":"trader_id is required for start"}`
	}
	if a.traderManager == nil {
		return `{"error":"trader manager unavailable"}`
	}
	fullCfg, err := a.store.Trader().GetFullConfig(storeUserID, traderID)
	if err != nil {
		return fmt.Sprintf(`{"error":"trader not found or inaccessible: %s"}`, err)
	}
	if fullCfg.AIModel == nil || !fullCfg.AIModel.Enabled {
		modelName := ""
		if fullCfg.AIModel != nil {
			modelName = fullCfg.AIModel.Name
		}
		result, _ := json.Marshal(map[string]any{
			"error":      "trader start blocked: the bound AI model is disabled",
			"blocked":    true,
			"error_key":  "trader.start.model_disabled",
			"model_name": modelName,
		})
		return string(result)
	}
	// REST and Agent share the same start gate. A blocked start must not remove,
	// load, run, or mark the trader as running.
	live, observed, observedHash := a.traderLivePromptContext(storeUserID, traderID)
	gate := kernel.CheckStrategyTokenGateWithContext(fullCfg, live, observed, observedHash)
	if gate.Blocked {
		result, _ := json.Marshal(map[string]any{
			"error":                 "trader start blocked by the token gate: " + gate.Reason,
			"blocked":               true,
			"reason":                gate.Reason,
			"error_key":             "trader.start.token_over_limit",
			"model_id":              gate.ModelID,
			"model_name":            gate.ModelName,
			"context_window":        gate.ContextWindow,
			"max_output_tokens":     gate.MaxOutputTokens,
			"desired_output_budget": gate.DesiredOutputBudget,
			"output_budget":         gate.OutputBudget,
			"output_capped":         gate.OutputCapped,
			"estimate_total":        gate.EstimateTotal,
		})
		return string(result)
	}
	if existing, err := a.traderManager.GetTrader(traderID); err == nil {
		if running, ok := existing.GetStatus()["is_running"].(bool); ok && running {
			return `{"error":"trader is already running"}`
		}
		a.traderManager.RemoveTrader(traderID)
	}
	if err := a.traderManager.LoadUserTradersFromStore(a.store, storeUserID); err != nil {
		return fmt.Sprintf(`{"error":"failed to load trader config: %s"}`, err)
	}
	trader, err := a.traderManager.GetTrader(traderID)
	if err != nil {
		if loadErr := a.traderManager.GetLoadError(traderID); loadErr != nil {
			return fmt.Sprintf(`{"error":"failed to load trader: %s"}`, loadErr)
		}
		return fmt.Sprintf(`{"error":"failed to get trader: %s"}`, err)
	}
	// Persist the running state (and clear any previous stop reason, B3-4) before
	// the goroutine can fail; on failure the goroutine persists runtime_error
	// instead of leaving a stale is_running=true (A3-06).
	if err := a.store.Trader().MarkStarted(storeUserID, traderID); err != nil {
		return fmt.Sprintf(`{"error":"failed to persist running state: %s"}`, err)
	}
	safe.GoNamed("agent-trader-start-"+traderID, func() {
		a.runStartedTrader(storeUserID, traderID, trader.Run)
	})
	payload := map[string]any{
		"status":    "ok",
		"action":    "start",
		"trader_id": traderID,
		"message":   "Trader started",
	}
	if len(gate.Notices) > 0 {
		payload["warnings"] = gate.Notices
	}
	result, _ := json.Marshal(payload)
	return string(result)
}

func (a *Agent) toolStopTrader(storeUserID, traderID string) string {
	if traderID == "" {
		return `{"error":"trader_id is required for stop"}`
	}
	if a.traderManager == nil {
		return `{"error":"trader manager unavailable"}`
	}
	if _, err := a.store.Trader().GetFullConfig(storeUserID, traderID); err != nil {
		return fmt.Sprintf(`{"error":"trader not found or inaccessible: %s"}`, err)
	}
	trader, err := a.traderManager.GetTrader(traderID)
	if err != nil {
		return fmt.Sprintf(`{"error":"trader not loaded: %s"}`, err)
	}
	if running, ok := trader.GetStatus()["is_running"].(bool); ok && !running {
		return `{"error":"trader is already stopped"}`
	}
	trader.Stop()
	if err := a.store.Trader().MarkStopped(storeUserID, traderID, store.TraderStopReasonAgent); err != nil {
		a.log().Warn("failed to persist stopped state", "trader_id", traderID, "error", err)
	}
	result, _ := json.Marshal(map[string]any{
		"status":    "ok",
		"action":    "stop",
		"trader_id": traderID,
		"message":   "Trader stopped",
		"warning":   kernel.InFlightOrderStopWarning(a.agentLanguage()),
	})
	return string(result)
}

func (a *Agent) toolGetPreferences(userID int64) string {
	prefs := a.getPersistentPreferences(userID)
	result, _ := json.Marshal(map[string]any{
		"preferences": prefs,
		"count":       len(prefs),
	})
	return string(result)
}

func (a *Agent) toolManagePreferences(userID int64, argsJSON string) string {
	var args struct {
		Action string `json:"action"`
		Text   string `json:"text"`
		Match  string `json:"match"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error": "invalid arguments: %s"}`, err)
	}

	switch args.Action {
	case "add":
		prefs, created, err := a.addPersistentPreference(userID, args.Text)
		if err != nil {
			return fmt.Sprintf(`{"error": "%s"}`, err)
		}
		result, _ := json.Marshal(map[string]any{
			"status":      "ok",
			"action":      "add",
			"preference":  created,
			"preferences": prefs,
		})
		return string(result)
	case "update":
		prefs, updated, err := a.updatePersistentPreference(userID, args.Match, args.Text)
		if err != nil {
			return fmt.Sprintf(`{"error": "%s"}`, err)
		}
		result, _ := json.Marshal(map[string]any{
			"status":      "ok",
			"action":      "update",
			"preference":  updated,
			"preferences": prefs,
		})
		return string(result)
	case "delete":
		prefs, removed, err := a.deletePersistentPreference(userID, args.Match)
		if err != nil {
			return fmt.Sprintf(`{"error": "%s"}`, err)
		}
		result, _ := json.Marshal(map[string]any{
			"status":      "ok",
			"action":      "delete",
			"preference":  removed,
			"preferences": prefs,
		})
		return string(result)
	default:
		return `{"error": "invalid action"}`
	}
}

func (a *Agent) toolSearchStock(argsJSON string) string {
	var args struct {
		Keyword string `json:"keyword"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error": "invalid arguments: %s"}`, err)
	}

	if args.Keyword == "" {
		return `{"error": "keyword is required"}`
	}

	results, err := searchStock(args.Keyword)
	if err != nil {
		return fmt.Sprintf(`{"error": "search failed: %s"}`, err)
	}

	if len(results) == 0 {
		return fmt.Sprintf(`{"results": [], "message": "no stocks found for '%s'"}`, args.Keyword)
	}

	// Limit to top 10 results
	if len(results) > 10 {
		results = results[:10]
	}

	// Also fetch real-time quotes for the top results (up to 3)
	type enrichedResult struct {
		Name   string      `json:"name"`
		Code   string      `json:"code"`
		Market string      `json:"market"`
		Quote  *StockQuote `json:"quote,omitempty"`
	}

	var enriched []enrichedResult
	for i, r := range results {
		er := enrichedResult{Name: r.Name, Code: r.Code, Market: r.Market}
		if i < 3 {
			q, qErr := fetchStockQuote(r.Code)
			if qErr == nil && q.Price > 0 {
				er.Quote = q
			}
		}
		enriched = append(enriched, er)
	}

	result, _ := json.Marshal(map[string]any{
		"keyword": args.Keyword,
		"count":   len(enriched),
		"results": enriched,
	})
	return string(result)
}

func (a *Agent) toolExecuteTrade(ctx context.Context, storeUserID string, userID int64, lang, argsJSON string) string {
	policy := sessionPolicyFromContext(ctx)
	if !policy.Authenticated {
		return `{"error": "trade execution requires an authenticated session"}`
	}
	if !policy.CanExecuteTrade || a == nil || a.config == nil || !a.config.AllowTradeExecution {
		return `{"error": "trade execution is blocked by server policy for this session"}`
	}

	var args struct {
		Action                  string  `json:"action"`
		Symbol                  string  `json:"symbol"`
		Quantity                float64 `json:"quantity"`
		NotionalUSD             float64 `json:"notional_usd"`
		ClosePercent            float64 `json:"close_percent"`
		Leverage                int     `json:"leverage"`
		IsCrossMargin           *bool   `json:"is_cross_margin"`
		SlipRatio               float64 `json:"slip_ratio"`
		StopLoss                float64 `json:"stop_loss"`
		TakeProfit              float64 `json:"take_profit"`
		TrailingOffsetPct       float64 `json:"trailing_offset_pct"`
		TrailingActivationPrice float64 `json:"trailing_activation_price"`
		TrailingPriceType       string  `json:"trailing_price_type"`
		TraderID                string  `json:"trader_id"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error": "invalid arguments: %s"}`, err)
	}

	// Verify trader ownership when trader_id is explicitly provided.
	if tid := strings.TrimSpace(args.TraderID); tid != "" && a.store != nil && strings.TrimSpace(storeUserID) != "" {
		if _, err := a.resolveTraderForTool(storeUserID, tid, ""); err != nil {
			return fmt.Sprintf(`{"error": %q}`, err.Error())
		}
	}

	// Normalize symbol. Gate-first routing: a base symbol that is a listed Gate USDT
	// perpetual is crypto even when the letter heuristic would call it a stock ticker.
	sym := strings.ToUpper(args.Symbol)
	if !a.resolveStockSymbol(sym) && !strings.HasSuffix(sym, "USDT") {
		sym += "USDT"
	}

	// Validate action
	validActions := map[string]bool{
		"open_long": true, "open_short": true,
		"close_long": true, "close_short": true,
		"close_long_partial": true, "close_short_partial": true,
		"update_stop_loss": true, "update_take_profit": true,
		"set_trailing_stop": true, "cancel_trailing_stop": true,
	}
	if !validActions[args.Action] {
		return fmt.Sprintf(`{"error": "invalid action: %s"}`, args.Action)
	}

	// For open actions, require either quantity > 0 or notional_usd > 0.
	if (args.Action == "open_long" || args.Action == "open_short") && args.Quantity <= 0 && args.NotionalUSD <= 0 {
		return `{"error": "quantity or notional_usd must be > 0 for opening positions"}`
	}

	// For stock symbols, check market hours and warn if closed
	var marketWarning string
	if isStockSymbol(sym) && a.traderManager != nil {
		for _, t := range a.traderManager.GetAllTraders() {
			if t.GetExchange() == "alpaca" {
				ut := t.GetUnderlyingTrader()
				if ut == nil {
					continue
				}
				type marketChecker interface {
					IsMarketOpen() (bool, string, error)
				}
				if mc, ok := ut.(marketChecker); ok {
					isOpen, status, err := mc.IsMarketOpen()
					if err == nil && !isOpen {
						marketWarning = fmt.Sprintf("⚠️ US market is currently %s. Order will be queued for next market open.", status)
					}
				}
				break
			}
		}
	}

	// Create pending trade — requires user confirmation
	trade := &TradeAction{
		ID:                      fmt.Sprintf("trade_%d", time.Now().UnixNano()),
		Action:                  args.Action,
		Symbol:                  sym,
		Quantity:                args.Quantity,
		NotionalUSD:             args.NotionalUSD,
		ClosePercent:            args.ClosePercent,
		Leverage:                args.Leverage,
		IsCrossMargin:           args.IsCrossMargin,
		SlipRatio:               args.SlipRatio,
		StopLoss:                args.StopLoss,
		TakeProfit:              args.TakeProfit,
		TrailingOffsetPct:       args.TrailingOffsetPct,
		TrailingActivationPrice: args.TrailingActivationPrice,
		TrailingPriceType:       args.TrailingPriceType,
		TraderID:                strings.TrimSpace(args.TraderID),
		Status:                  "pending_confirmation",
		CreatedAt:               time.Now().Unix(),
	}
	wantStock, selectedTrader, underlyingTrader, err := a.resolveTradeExecutionContext(trade)
	if err != nil {
		return fmt.Sprintf(`{"error": %q}`, err.Error())
	}
	if err := validateTradeAction(trade, wantStock, selectedTrader, underlyingTrader); err != nil {
		return fmt.Sprintf(`{"error": %q}`, err.Error())
	}

	a.pending.Add(trade)
	a.pending.CleanExpired()

	confirmMessage := fmt.Sprintf("Trade created. User must confirm with: 确认 %s (or: confirm %s)", trade.ID, trade.ID)
	if trade.RequiresLargeOrderConfirmation {
		confirmMessage = fmt.Sprintf("Trade created but flagged as high-risk. User must confirm with: 确认大额 %s (or: confirm large %s)", trade.ID, trade.ID)
	}

	// Return confirmation info to LLM so it can present it to the user
	resultMap := map[string]any{
		"status":                            "pending_confirmation",
		"trade_id":                          trade.ID,
		"trader_id":                         trade.TraderID,
		"action":                            trade.Action,
		"symbol":                            trade.Symbol,
		"quantity":                          trade.Quantity,
		"leverage":                          trade.Leverage,
		"stop_loss":                         trade.StopLoss,
		"take_profit":                       trade.TakeProfit,
		"order_tag":                         types.OrderTextManual,
		"estimated_price":                   trade.EstimatedPrice,
		"estimated_notional":                trade.EstimatedNotional,
		"requires_large_order_confirmation": trade.RequiresLargeOrderConfirmation,
		"message":                           confirmMessage,
		"expires":                           "5 minutes",
	}
	if trade.ClosePercent > 0 {
		resultMap["close_percent"] = trade.ClosePercent
	}
	if trade.TrailingOffsetPct > 0 {
		resultMap["trailing_offset_pct"] = trade.TrailingOffsetPct
		resultMap["trailing_activation_price"] = trade.TrailingActivationPrice
		if trade.TrailingPriceType != "" {
			resultMap["trailing_price_type"] = trade.TrailingPriceType
		} else {
			resultMap["trailing_price_type"] = "mark"
		}
	}
	if trade.Contracts != "" {
		resultMap["contracts"] = trade.Contracts
	}
	if trade.EstLiqPrice > 0 {
		resultMap["est_liq_price"] = trade.EstLiqPrice
	}
	if trade.MaxLossAtStopUSD > 0 {
		resultMap["max_loss_at_stop_usd"] = trade.MaxLossAtStopUSD
		resultMap["round_trip_fee_usd"] = trade.RoundTripFeeUSD
		resultMap["net_rr"] = trade.NetRR
	}
	if marketWarning != "" {
		resultMap["market_warning"] = marketWarning
	}
	result, _ := json.Marshal(resultMap)
	return string(result)
}

func (a *Agent) toolGetPositions(storeUserID string) string {
	if a.traderManager == nil {
		return `{"error": "no trader manager configured"}`
	}
	if a.store == nil {
		return `{"error": "store unavailable"}`
	}
	traderConfigs, err := a.store.Trader().List(storeUserID)
	if err != nil {
		return fmt.Sprintf(`{"error": "failed to list traders: %s"}`, err)
	}

	var positions []map[string]any
	for _, traderCfg := range traderConfigs {
		if strings.TrimSpace(traderCfg.ID) == "" {
			continue
		}
		t, err := a.traderManager.GetTrader(traderCfg.ID)
		if err != nil {
			continue
		}
		pos, err := t.GetPositions()
		if err != nil {
			continue
		}
		for _, p := range pos {
			pf := extractPositionFields(p)
			if pf.Quantity == 0 {
				continue
			}
			tid := traderCfg.ID
			if len(tid) > 8 {
				tid = tid[:8]
			}
			item := map[string]any{
				"trader":                    tid,
				"trader_id":                 traderCfg.ID,
				"trader_name":               t.GetName(),
				"exchange":                  t.GetExchange(),
				"symbol":                    pf.Symbol,
				"side":                      pf.Side,
				"size":                      pf.Quantity,
				"quantity":                  pf.Quantity,
				"entry_price":               pf.EntryPrice,
				"mark_price":                pf.MarkPrice,
				"unrealized_pnl":            pf.UnrealizedPnL,
				"unrealized_pnl_pct":        pf.UnrealizedPnLPct,
				"leverage":                  pf.Leverage,
				"liquidation_price":         pf.LiquidationPrice,
				"margin_used":               pf.MarginUsed,
				"holding_seconds":           pf.HoldingSeconds,
				"stop_loss":                 pf.StopLoss,
				"take_profit":               pf.TakeProfit,
				"protection_status":         pf.ProtectionStatus,
				"protection_coverage_valid": pf.ProtectionCoverageValid,
			}
			if pf.StopOrderID != "" {
				item["stop_order_id"] = pf.StopOrderID
			}
			if pf.TakeOrderID != "" {
				item["take_order_id"] = pf.TakeOrderID
			}
			if pf.ProtectionReason != "" {
				item["protection_reason"] = pf.ProtectionReason
			}
			if pf.LastProtectionResult != "" {
				item["last_protection_result"] = pf.LastProtectionResult
			}
			if pf.TrailingStopOrderID != "" {
				item["trailing_stop_order_id"] = pf.TrailingStopOrderID
				item["trailing_stop_offset"] = pf.TrailingStopOffset
				item["trailing_stop_activation"] = pf.TrailingStopActivation
				item["trailing_stop_trigger"] = pf.TrailingStopTrigger
				item["trailing_stop_price_type"] = pf.TrailingStopPriceType
			}
			if pf.EntryPrice > 0 && pf.MarkPrice > 0 {
				isShort := strings.EqualFold(pf.Side, "short")
				be := pf.EntryPrice * 1.001
				if isShort {
					be = pf.EntryPrice * 0.999
				}
				item["breakeven"] = roundAgentFloat(be, 6)
				if pf.StopLoss > 0 {
					riskDist := math.Abs(pf.EntryPrice - pf.StopLoss)
					if riskDist > 0 {
						pnlDist := pf.MarkPrice - pf.EntryPrice
						if isShort {
							pnlDist = pf.EntryPrice - pf.MarkPrice
						}
						item["r_multiple"] = roundAgentFloat(pnlDist/riskDist, 2)
					}
					item["dist_sl_pct"] = roundAgentFloat(math.Abs(pf.MarkPrice-pf.StopLoss)/pf.MarkPrice*100, 2)
				}
				if pf.TakeProfit > 0 {
					item["dist_tp_pct"] = roundAgentFloat(math.Abs(pf.TakeProfit-pf.MarkPrice)/pf.MarkPrice*100, 2)
				}
				if pf.LiquidationPrice > 0 {
					item["dist_liq_pct"] = roundAgentFloat(math.Abs(pf.MarkPrice-pf.LiquidationPrice)/pf.MarkPrice*100, 2)
				}
			}
			positions = append(positions, item)
		}
	}

	if len(positions) == 0 {
		return `{"positions": [], "message": "no open positions"}`
	}

	result, _ := json.Marshal(map[string]any{"positions": positions})
	return string(result)
}

func (a *Agent) toolGetBalance(storeUserID string) string {
	if a.traderManager == nil {
		return `{"error": "no trader manager configured"}`
	}
	if a.store == nil {
		return `{"error": "store unavailable"}`
	}
	traderConfigs, err := a.store.Trader().List(storeUserID)
	if err != nil {
		return fmt.Sprintf(`{"error": "failed to list traders: %s"}`, err)
	}

	var balances []map[string]any
	for _, traderCfg := range traderConfigs {
		if strings.TrimSpace(traderCfg.ID) == "" {
			continue
		}
		t, err := a.traderManager.GetTrader(traderCfg.ID)
		if err != nil {
			continue
		}
		info, err := t.GetAccountInfo()
		if err != nil {
			continue
		}
		tid := traderCfg.ID
		if len(tid) > 8 {
			tid = tid[:8]
		}
		marginUsed := mapFirstPositiveFloat(info, "margin_used", "used_margin")
		balances = append(balances, map[string]any{
			"trader":            tid,
			"trader_id":         traderCfg.ID,
			"name":              t.GetName(),
			"exchange":          t.GetExchange(),
			"principal":         toFloat(info["wallet_balance"]),
			"total_equity":      toFloat(info["total_equity"]),
			"available":         toFloat(info["available_balance"]),
			"unrealized_profit": toFloat(info["unrealized_profit"]),
			"used_margin":       marginUsed,
			"margin_used":       marginUsed,
			"margin_used_pct":   toFloat(info["margin_used_pct"]),
			"position_count":    int(toFloat(info["position_count"])),
			"daily_pnl":         toFloat(info["daily_pnl"]),
		})
	}

	result, _ := json.Marshal(map[string]any{"balances": balances})
	return string(result)
}

func (a *Agent) toolGetMarketPrice(argsJSON string) string {
	var args struct {
		Symbol string `json:"symbol"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error": "invalid arguments: %s"}`, err)
	}

	sym := strings.ToUpper(strings.TrimSpace(args.Symbol))
	if sym == "" {
		return `{"error": "symbol is required"}`
	}
	wantStock := a.resolveStockSymbol(sym)
	if !wantStock {
		sym = assistantCryptoSymbol(sym)
	}

	if a.traderManager != nil {
		for _, t := range a.traderManager.GetAllTraders() {
			underlying := t.GetUnderlyingTrader()
			if underlying == nil {
				continue
			}
			// Route to correct exchange type (stock vs crypto)
			isAlpaca := t.GetExchange() == "alpaca"
			if wantStock && !isAlpaca {
				continue
			}
			if !wantStock && isAlpaca {
				continue
			}
			price, err := underlying.GetMarketPrice(sym)
			if err == nil && price > 0 {
				priceResult := map[string]any{
					"symbol": sym,
					"price":  price,
				}
				// For stocks, include market status
				if wantStock && isAlpaca {
					type marketChecker interface {
						IsMarketOpen() (bool, string, error)
					}
					if mc, ok := underlying.(marketChecker); ok {
						isOpen, status, mErr := mc.IsMarketOpen()
						if mErr == nil {
							priceResult["market_open"] = isOpen
							priceResult["market_status"] = status
						}
					}
				}
				result, _ := json.Marshal(priceResult)
				return string(result)
			}
		}
	}

	// Fallback to public Gate futures ticker for crypto symbols even when no trader is running.
	if !wantStock {
		if ticker, err := assistantGetTicker(sym); err == nil && ticker.Last > 0 {
			priceResult := map[string]any{
				"symbol":         sym,
				"price":          ticker.Last,
				"change_24h_pct": ticker.ChangePercent24h,
				"source":         "gate_public",
			}
			if ticker.MarkPrice > 0 {
				priceResult["mark_price"] = ticker.MarkPrice
			}
			if ticker.HighestBid > 0 {
				priceResult["bid"] = ticker.HighestBid
			}
			if ticker.LowestAsk > 0 {
				priceResult["ask"] = ticker.LowestAsk
			}
			result, _ := json.Marshal(priceResult)
			return string(result)
		}
	}

	if a.traderManager == nil && wantStock {
		return `{"error": "no trader manager configured"}`
	}
	return fmt.Sprintf(`{"error": "could not get price for %s"}`, sym)
}

func (a *Agent) toolGetMarketSnapshot(argsJSON string) string {
	var args struct {
		Symbol   string `json:"symbol"`
		Interval string `json:"interval"`
		Limit    int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
	}

	raw := strings.ToUpper(strings.TrimSpace(args.Symbol))
	if raw == "" {
		return `{"error":"symbol is required"}`
	}
	symbol := assistantCryptoSymbol(raw)

	interval := strings.TrimSpace(strings.ToLower(args.Interval))
	if interval == "" {
		interval = "15m"
	}
	if !validKlineInterval(interval) {
		return fmt.Sprintf(`{"error":"invalid interval %q"}`, interval)
	}

	limit := args.Limit
	switch {
	case limit <= 0:
		limit = 20
	case limit > 100:
		limit = 100
	}

	var (
		ticker     market.GateTicker
		tickerErr  error
		metrics    market.GateContractMetrics
		metricsErr error
		klines     []market.Kline
		klinesErr  error
		wg         sync.WaitGroup
	)
	if isStockSymbol(raw) {
		// Validate Gate listing via ticker first so non-crypto tickers fail fast without extra requests.
		ticker, tickerErr = assistantGetTicker(symbol)
		if tickerErr != nil {
			return `{"error":"get_market_snapshot currently supports crypto symbols only"}`
		}
		wg.Add(2)
		go func() {
			defer wg.Done()
			metrics, metricsErr = assistantGetMetrics(symbol)
		}()
		go func() {
			defer wg.Done()
			klines, klinesErr = assistantGetKlines(symbol, interval, limit)
		}()
		wg.Wait()
	} else {
		wg.Add(3)
		go func() {
			defer wg.Done()
			ticker, tickerErr = assistantGetTicker(symbol)
		}()
		go func() {
			defer wg.Done()
			metrics, metricsErr = assistantGetMetrics(symbol)
		}()
		go func() {
			defer wg.Done()
			klines, klinesErr = assistantGetKlines(symbol, interval, limit)
		}()
		wg.Wait()
	}

	if tickerErr != nil {
		if isStockSymbol(raw) {
			return `{"error":"get_market_snapshot currently supports crypto symbols only"}`
		}
		return fmt.Sprintf(`{"error":"failed to fetch 24h ticker for %s: %s"}`, symbol, tickerErr)
	}
	if metricsErr != nil {
		if isStockSymbol(raw) {
			return `{"error":"get_market_snapshot currently supports crypto symbols only"}`
		}
		return fmt.Sprintf(`{"error":"failed to fetch perp metrics for %s: %s"}`, symbol, metricsErr)
	}
	if klinesErr != nil {
		if isStockSymbol(raw) {
			return `{"error":"get_market_snapshot currently supports crypto symbols only"}`
		}
		return fmt.Sprintf(`{"error":"failed to fetch kline for %s: %s"}`, symbol, klinesErr)
	}
	if len(klines) == 0 {
		return fmt.Sprintf(`{"error":"empty kline response for %s"}`, symbol)
	}
	return buildMarketSnapshot(symbol, interval, ticker, metrics, klines)
}

func strategyLockedFieldError(lang, field string) string {
	switch strings.TrimSpace(field) {
	case "max_positions":
		if lang == "zh" {
			return "最大持仓数是 System enforced 字段，策略编辑页不提供普通输入控件，Agent 不能修改。"
		}
		return "Max positions is System enforced in the strategy editor and cannot be changed by the agent."
	case "max_margin_usage":
		if lang == "zh" {
			return "最大保证金使用率是 System enforced 字段，策略编辑页不提供普通输入控件，Agent 不能修改。"
		}
		return "Max margin usage is System enforced in the strategy editor and cannot be changed by the agent."
	default:
		if lang == "zh" {
			return "这个字段是系统固定项，Agent 不能修改。"
		}
		return "This field is system enforced and cannot be changed by the agent."
	}
}

func strategyConfigContainsLockedField(config map[string]any) (string, bool) {
	if len(config) == 0 {
		return "", false
	}
	if risk, ok := config["risk_control"].(map[string]any); ok {
		for _, field := range []string{"max_positions", "max_margin_usage"} {
			if _, ok := risk[field]; ok {
				return field, true
			}
		}
	}
	if aiConfig, ok := config["ai_config"].(map[string]any); ok {
		if risk, ok := aiConfig["risk_control"].(map[string]any); ok {
			for _, field := range []string{"max_positions", "max_margin_usage"} {
				if _, ok := risk[field]; ok {
					return field, true
				}
			}
		}
	}
	return "", false
}

// strategyConfigUnknownFieldError 模型给出的策略配置里有策略不认识的字段时返回错误。
// MergeStrategyConfig 对不认识的键静默丢弃，不拦就会回复「已更新」而实际什么都没改。
func strategyConfigUnknownFieldError(config map[string]any) string {
	field, ok := store.FindUnknownStrategyConfigField(config)
	if !ok {
		return ""
	}
	payload, _ := json.Marshal(map[string]string{"error": unsupportedStrategyFieldPrefix + field})
	return string(payload)
}

// validKlineInterval 只接受 D25 保留周期（与 market.GetGateKlines 一致）。
func validKlineInterval(interval string) bool {
	switch strings.TrimSpace(strings.ToLower(interval)) {
	case "10s", "1m", "5m", "15m", "30m", "1h", "4h", "8h", "1d", "7d", "1w", "30d":
		return true
	default:
		return false
	}
}

func (a *Agent) toolGetKline(argsJSON string) string {
	var args struct {
		Symbol   string `json:"symbol"`
		Interval string `json:"interval"`
		Limit    int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error": "invalid arguments: %s"}`, err)
	}

	raw := strings.ToUpper(strings.TrimSpace(args.Symbol))
	if raw == "" {
		return `{"error": "symbol is required"}`
	}
	symbol := assistantCryptoSymbol(raw)

	interval := strings.TrimSpace(strings.ToLower(args.Interval))
	if interval == "" {
		interval = "15m"
	}
	if !validKlineInterval(interval) {
		return fmt.Sprintf(`{"error":"invalid interval %q"}`, interval)
	}

	limit := args.Limit
	switch {
	case limit <= 0:
		limit = 50
	case limit > 300:
		limit = 300
	}

	klines, err := assistantGetKlines(symbol, interval, limit)
	if err != nil {
		if isStockSymbol(raw) {
			return `{"error":"get_kline currently supports crypto symbols only"}`
		}
		return fmt.Sprintf(`{"error":"failed to fetch kline for %s: %s"}`, symbol, err)
	}

	candles := make([]map[string]any, 0, len(klines))
	for _, k := range klines {
		candles = append(candles, map[string]any{
			"open_time":  k.OpenTime,
			"open":       k.Open,
			"high":       k.High,
			"low":        k.Low,
			"close":      k.Close,
			"volume":     k.Volume, // USDT 成交额
			"close_time": k.CloseTime,
		})
	}

	out, _ := json.Marshal(map[string]any{
		"symbol":      symbol,
		"interval":    interval,
		"limit":       len(candles),
		"volume_unit": "USDT",
		"klines":      candles,
	})
	return string(out)
}

func (a *Agent) toolGetTradeHistory(ctx context.Context, storeUserID, argsJSON string) string {
	if err := ctx.Err(); err != nil {
		return marshalToolError("tool cancelled: " + err.Error())
	}
	if a.store == nil {
		return marshalToolError("store not available")
	}

	var args struct {
		TraderID   string `json:"trader_id"`
		TraderName string `json:"trader_name"`
		Limit      *int   `json:"limit"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return marshalToolError(fmt.Sprintf("invalid arguments: %s", err))
		}
	}
	limit := 10
	if args.Limit != nil {
		if *args.Limit < 1 || *args.Limit > 50 {
			return marshalToolError("limit must be between 1 and 50")
		}
		limit = *args.Limit
	}

	uid := normalizeWorkspaceStoreUserID(storeUserID)
	var targetTraders []*store.Trader
	if strings.TrimSpace(args.TraderID) != "" || strings.TrimSpace(args.TraderName) != "" {
		tc, err := a.resolveTraderForTool(uid, args.TraderID, args.TraderName)
		if err != nil {
			return marshalToolError(err.Error())
		}
		targetTraders = []*store.Trader{tc}
	} else {
		list, err := a.store.Trader().List(uid)
		if err != nil {
			return marshalToolError(fmt.Sprintf("failed to list traders: %s", err))
		}
		targetTraders = list
	}

	type closedTradeEntry struct {
		exitTimeMs int64
		pnl        float64
		row        map[string]any
	}
	var entries []closedTradeEntry

	for _, traderCfg := range targetTraders {
		if traderCfg == nil || strings.TrimSpace(traderCfg.ID) == "" {
			continue
		}
		positions, err := a.store.Position().GetClosedPositions(traderCfg.ID, limit)
		if err != nil {
			continue
		}
		tid := traderCfg.ID
		if len(tid) > 8 {
			tid = tid[:8]
		}
		for _, pos := range positions {
			if pos == nil {
				continue
			}
			entryTime := ""
			if pos.EntryTime > 0 {
				entryTime = time.Unix(pos.EntryTime/1000, 0).Format("2006-01-02 15:04")
			}
			exitTime := ""
			if pos.ExitTime > 0 {
				exitTime = time.Unix(pos.ExitTime/1000, 0).Format("2006-01-02 15:04")
			}

			entries = append(entries, closedTradeEntry{
				exitTimeMs: pos.ExitTime,
				pnl:        pos.RealizedPnL,
				row: map[string]any{
					"trader":      traderCfg.Name,
					"trader_id":   tid,
					"symbol":      pos.Symbol,
					"side":        pos.Side,
					"entry_price": pos.EntryPrice,
					"exit_price":  pos.ExitPrice,
					"quantity":    pos.Quantity,
					"leverage":    pos.Leverage,
					"pnl":         pos.RealizedPnL,
					"entry_time":  entryTime,
					"exit_time":   exitTime,
				},
			})
		}
	}

	if len(entries) == 0 {
		return `{"trades": [], "message": "no closed trades found"}`
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].exitTimeMs > entries[j].exitTimeMs
	})
	if len(entries) > limit {
		entries = entries[:limit]
	}

	trades := make([]map[string]any, 0, len(entries))
	var totalPnL float64
	var wins, losses int
	for _, e := range entries {
		trades = append(trades, e.row)
		totalPnL += e.pnl
		if e.pnl >= 0 {
			wins++
		} else {
			losses++
		}
	}

	winRate := 0.0
	total := wins + losses
	if total > 0 {
		winRate = float64(wins) / float64(total) * 100
	}

	result, _ := json.Marshal(map[string]any{
		"trades": trades,
		"summary": map[string]any{
			"total_trades": total,
			"wins":         wins,
			"losses":       losses,
			"win_rate":     fmt.Sprintf("%.1f%%", winRate),
			"total_pnl":    totalPnL,
		},
	})
	return string(result)
}

func (a *Agent) toolGetCandidateCoins(storeUserID string, userID int64, argsJSON string) string {
	if a.store == nil {
		return `{"error":"store unavailable"}`
	}

	var args struct {
		TraderID   string `json:"trader_id"`
		StrategyID string `json:"strategy_id"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
		}
	}

	traderID := strings.TrimSpace(args.TraderID)
	strategyID := strings.TrimSpace(args.StrategyID)
	state := a.getExecutionState(userID)
	if traderID == "" && state.CurrentReferences != nil && state.CurrentReferences.Trader != nil {
		traderID = strings.TrimSpace(state.CurrentReferences.Trader.ID)
	}
	if strategyID == "" && state.CurrentReferences != nil && state.CurrentReferences.Strategy != nil {
		strategyID = strings.TrimSpace(state.CurrentReferences.Strategy.ID)
	}

	if traderID != "" {
		return a.toolGetCandidateCoinsForTrader(storeUserID, traderID)
	}
	if strategyID != "" {
		return a.toolGetCandidateCoinsForStrategy(storeUserID, strategyID)
	}
	return `{"error":"trader_id or strategy_id is required"}`
}

func (a *Agent) toolGetCandidateCoinsForTrader(storeUserID, traderID string) string {
	if a.traderManager == nil {
		return `{"error":"no trader manager configured"}`
	}
	record, err := a.store.Trader().GetFullConfig(storeUserID, traderID)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to load trader: %s"}`, err)
	}
	memTrader, err := a.traderManager.GetTrader(traderID)
	if err != nil {
		return fmt.Sprintf(`{"error":"trader is not loaded in memory: %s"}`, err)
	}

	coins, coinErr := memTrader.GetCandidateCoins()
	cfg := memTrader.GetStrategyConfig()
	status := memTrader.GetStatus()
	isRunning, _ := status["is_running"].(bool)
	payload := map[string]any{
		"trader":            safeTraderForTool(record.Trader, isRunning),
		"coin_source":       candidateCoinSourceSummary(cfg),
		"candidate_count":   len(coins),
		"candidate_symbols": candidateCoinSymbols(coins),
		"candidates":        candidateCoinDetails(coins),
	}
	if coinErr != nil {
		payload["error"] = coinErr.Error()
	}
	result, _ := json.Marshal(payload)
	return string(result)
}

func (a *Agent) toolGetCandidateCoinsForStrategy(storeUserID, strategyID string) string {
	record, err := a.store.Strategy().Get(storeUserID, strategyID)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to load strategy: %s"}`, err)
	}
	cfg, err := record.ParseConfig()
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to parse strategy config: %s"}`, err)
	}

	engine := kernel.NewStrategyEngine(cfg)
	coins, coinErr := engine.GetCandidateCoins()
	payload := map[string]any{
		"strategy":          safeStrategyForTool(record),
		"coin_source":       candidateCoinSourceSummary(cfg),
		"candidate_count":   len(coins),
		"candidate_symbols": candidateCoinSymbols(coins),
		"candidates":        candidateCoinDetails(coins),
	}
	if coinErr != nil {
		payload["error"] = coinErr.Error()
	}
	result, _ := json.Marshal(payload)
	return string(result)
}

func candidateCoinSourceSummary(cfg *store.StrategyConfig) map[string]any {
	if cfg == nil {
		return nil
	}
	return map[string]any{
		"static_coins":   cfg.CoinSource.StaticCoins,
		"excluded_coins": cfg.CoinSource.ExcludedCoins,
	}
}

func candidateCoinSymbols(coins []kernel.CandidateCoin) []string {
	out := make([]string, 0, len(coins))
	for _, coin := range coins {
		out = append(out, coin.Symbol)
	}
	return out
}

func candidateCoinDetails(coins []kernel.CandidateCoin) []map[string]any {
	out := make([]map[string]any, 0, len(coins))
	for _, coin := range coins {
		out = append(out, map[string]any{
			"symbol":  coin.Symbol,
			"sources": coin.Sources,
		})
	}
	return out
}

func normalizeWatchSymbol(raw string) string {
	symbol := strings.ToUpper(strings.TrimSpace(raw))
	symbol = strings.ReplaceAll(symbol, " ", "")
	if symbol == "" {
		return ""
	}
	hasQuoteSuffix := strings.HasSuffix(symbol, "USDT") || strings.HasSuffix(symbol, "BUSD") || strings.HasSuffix(symbol, "USDC")
	if !hasQuoteSuffix && isStockSymbol(symbol) == false {
		return symbol + "USDT"
	}
	return symbol
}

func (a *Agent) toolGetWatchlist(lang string) string {
	if a.sentinel == nil {
		return fmt.Sprintf(`{"error":"%s"}`, a.msg(lang, "sentinel_off"))
	}
	symbols := a.sentinel.Symbols()
	payload := map[string]any{
		"enabled": true,
		"count":   len(symbols),
		"symbols": symbols,
		"text":    a.sentinel.FormatWatchlist(lang),
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

func (a *Agent) toolManageWatchlist(lang, argsJSON string) string {
	if a.sentinel == nil {
		return fmt.Sprintf(`{"error":"%s"}`, a.msg(lang, "sentinel_off"))
	}

	var args struct {
		Action string `json:"action"`
		Symbol string `json:"symbol"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
	}

	action := strings.ToLower(strings.TrimSpace(args.Action))
	symbol := normalizeWatchSymbol(args.Symbol)
	if symbol == "" {
		return `{"error":"symbol is required"}`
	}

	switch action {
	case "add":
		a.sentinel.AddSymbol(symbol)
	case "remove":
		a.sentinel.RemoveSymbol(symbol)
	default:
		return `{"error":"unsupported action"}`
	}

	symbols := a.sentinel.Symbols()
	if a.config != nil {
		a.config.WatchSymbols = symbols
	}

	message := ""
	if lang == "zh" {
		if action == "add" {
			message = fmt.Sprintf("已把 %s 加入监控。", symbol)
		} else {
			message = fmt.Sprintf("已把 %s 移出监控。", symbol)
		}
	} else {
		if action == "add" {
			message = fmt.Sprintf("Added %s to the watchlist.", symbol)
		} else {
			message = fmt.Sprintf("Removed %s from the watchlist.", symbol)
		}
	}

	payload := map[string]any{
		"ok":      true,
		"action":  action,
		"symbol":  symbol,
		"count":   len(symbols),
		"symbols": symbols,
		"message": message,
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

// knownCryptoSymbols is a set of well-known cryptocurrency base symbols.
// Without this, isStockSymbol("BTC") would incorrectly return true because
// "BTC" is 3 uppercase letters and the suffix check only catches "BTCUSDT"-style pairs.
var knownCryptoSymbols = map[string]bool{
	"BTC": true, "ETH": true, "SOL": true, "BNB": true, "XRP": true,
	"DOGE": true, "ADA": true, "AVAX": true, "DOT": true, "LINK": true,
	"PEPE": true, "SHIB": true, "ARB": true, "OP": true, "SUI": true,
	"APT": true, "SEI": true, "TIA": true, "JUP": true, "WIF": true,
	"NEAR": true, "ATOM": true, "FTM": true, "MATIC": true, "INJ": true,
	"RENDER": true, "FET": true, "TAO": true, "WLD": true, "USDT": true,
	"USDC": true, "BUSD": true, "DAI": true, "UNI": true, "AAVE": true,
	"LDO": true, "MKR": true, "CRV": true, "PENDLE": true, "ENA": true,
	"ONDO": true, "TRUMP": true, "TON": true, "TRX": true, "LTC": true,
	"BCH": true, "ETC": true, "FIL": true, "ICP": true, "HBAR": true,
	"VET": true, "ALGO": true, "SAND": true, "MANA": true, "AXS": true,
	"GMT": true, "APE": true, "GALA": true, "IMX": true, "BLUR": true,
	"STRK": true, "ZK": true, "W": true, "IO": true, "ZRO": true,
	"BONK": true, "FLOKI": true, "ORDI": true, "STX": true, "RUNE": true,
}

// resolveStockSymbol decides whether a symbol must be routed to a stock (Alpaca) trader.
// Gate-first: when a crypto trader is configured and the base symbol is a listed Gate USDT
// perpetual, it is crypto even if the base symbol is missing from knownCryptoSymbols
// (HYPE, ZEC, GT, ...). The letter heuristic only applies when no Gate contract matches,
// so stock-only setups never call Gate.
func (a *Agent) resolveStockSymbol(sym string) bool {
	sym = strings.ToUpper(strings.TrimSpace(sym))
	if strings.HasSuffix(sym, "USDT") || !isStockSymbol(sym) {
		return false
	}
	return !a.gateContractExists(sym)
}

// gateContractExists reports whether base (BTC, ZEC, BTC_USDT, ...) names a listed Gate
// USDT perpetual. It is consulted only when at least one non-Alpaca trader exists, and it
// reuses the assistant ticker seam (one cached list request, not a per-symbol lookup).
func (a *Agent) gateContractExists(base string) bool {
	hasCryptoTrader := false
	for _, exchange := range configuredTraderExchanges(a) {
		if exchange != "alpaca" {
			hasCryptoTrader = true
			break
		}
	}
	if !hasCryptoTrader {
		return false
	}
	tickers, err := assistantListTickers()
	if err != nil {
		return false
	}
	return gateContractInList(base, tickers)
}

// configuredTraderExchanges 返回已配置 trader 的交易所类型（没有 trader manager 时为空）。
// 包级变量是测试缝：TraderManager 没有导出的登记接口，接线用例直接注入交易所列表。
var configuredTraderExchanges = func(a *Agent) []string {
	if a == nil || a.traderManager == nil {
		return nil
	}
	exchanges := make([]string, 0)
	for _, t := range a.traderManager.GetAllTraders() {
		exchanges = append(exchanges, t.GetExchange())
	}
	return exchanges
}

// gateContractInList reports whether base names a Gate USDT perpetual present in tickers.
func gateContractInList(base string, tickers []market.GateTicker) bool {
	symbol := assistantCryptoSymbol(base)
	for _, ticker := range tickers {
		if ticker.Symbol == symbol {
			return true
		}
	}
	return false
}

// isStockSymbol heuristically determines if a symbol is a stock ticker (not crypto).
// Stock tickers are 1-5 uppercase letters without numeric suffixes like "USDT".
// Known crypto base symbols (BTC, ETH, SOL etc.) are excluded.
func isStockSymbol(sym string) bool {
	sym = strings.ToUpper(sym)

	// Check known crypto base symbols first (critical: "BTC", "ETH" etc. are NOT stocks)
	if knownCryptoSymbols[sym] {
		return false
	}

	// If it already has a crypto quote suffix, it's crypto
	cryptoSuffixes := []string{"USDT", "BUSD", "USDC", "BTC", "ETH", "BNB"}
	for _, suffix := range cryptoSuffixes {
		if strings.HasSuffix(sym, suffix) && len(sym) > len(suffix) {
			return false
		}
	}
	// Pure uppercase letters, 1-5 chars = likely a stock ticker
	if len(sym) >= 1 && len(sym) <= 5 {
		allLetters := true
		for _, c := range sym {
			if c < 'A' || c > 'Z' {
				allLetters = false
				break
			}
		}
		if allLetters {
			return true
		}
	}
	return false
}
