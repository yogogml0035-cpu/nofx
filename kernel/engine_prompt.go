package kernel

import (
	"fmt"
	"nofx/store"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// Prompt Building - System Prompt
// ============================================================================

// BuildSystemPrompt builds the System Prompt according to the strategy
// configuration. principal is the account principal that positions are sized
// from (D22: open notional = principal × position_percent), not the equity.
func (e *StrategyEngine) BuildSystemPrompt(principal float64, variant string) string {
	var sb strings.Builder
	riskControl := e.config.RiskControl
	promptSections := e.config.PromptSections
	lang := e.GetLanguage()
	zh := lang == LangChinese
	singleSymbol, primarySymbol := e.singleSymbolInfo()

	// 0. Data Dictionary & Schema (ensure AI understands all fields)
	sb.WriteString(GetSchemaPrompt(lang))
	sb.WriteString("\n\n")
	sb.WriteString("---\n\n")

	// 1. Role definition (editable; falls back to a generic intro in the
	//    correct language so we don't mix EN headings with ZH custom text).
	if promptSections.RoleDefinition != "" {
		sb.WriteString(promptSections.RoleDefinition)
		sb.WriteString("\n\n")
	} else if zh {
		sb.WriteString("# 你是一名专业的加密货币永续合约交易 AI\n\n")
		sb.WriteString("你的任务是基于提供的市场数据做出交易决策。\n\n")
	} else {
		sb.WriteString("# You are a professional crypto perpetual futures trading AI\n\n")
		sb.WriteString("Your task is to make trading decisions based on the provided market data.\n\n")
	}

	// 2. Trading mode variant
	writeModeVariant(&sb, variant, zh)

	// 3. Hard constraints (risk control).
	//
	// Open-position notional is principal × position_percent, computed and
	// enforced by the engine (D22/D23). ClampLimits guarantees a sane percent;
	// the guard below only covers hand-built configs that skipped normalization.
	positionPercent := riskControl.PositionPercent
	if positionPercent <= 0 {
		positionPercent = store.DefaultPositionPercent
	}

	writeHardConstraints(&sb, principal, riskControl, positionPercent, singleSymbol, primarySymbol, zh)

	// 4. Trading frequency (editable)
	if promptSections.TradingFrequency != "" {
		sb.WriteString(promptSections.TradingFrequency)
		sb.WriteString("\n\n")
	} else if zh {
		sb.WriteString("# ⏱️ 交易频率提醒\n\n")
		sb.WriteString("- 优秀交易员: 每日 2-4 单 ≈ 每小时 0.1-0.2 单\n")
		sb.WriteString("- 每小时 > 2 单 = 过度交易\n")
		sb.WriteString("- 单笔持仓时长 ≥ 30-60 分钟\n")
		sb.WriteString("如果你发现自己每个周期都在交易 → 入场标准过低; 如果不到 30 分钟就平仓 → 太冲动。\n\n")
	} else {
		sb.WriteString("# ⏱️ Trading Frequency Awareness\n\n")
		sb.WriteString("- Excellent traders: 2-4 trades/day ≈ 0.1-0.2 trades/hour\n")
		sb.WriteString("- >2 trades/hour = overtrading\n")
		sb.WriteString("- Single position hold time ≥ 30-60 minutes\n")
		sb.WriteString("If you find yourself trading every cycle → standards too low; if closing positions < 30 minutes → too impulsive.\n\n")
	}

	// 5. Entry standards (editable)
	if promptSections.EntryStandards != "" {
		sb.WriteString(promptSections.EntryStandards)
		if zh {
			sb.WriteString("\n\n你拥有以下指标数据:\n")
		} else {
			sb.WriteString("\n\nYou have the following indicator data:\n")
		}
		e.writeAvailableIndicators(&sb, zh)
		if zh {
			sb.WriteString(fmt.Sprintf("\n**置信度 ≥ %d** 才能开仓。\n\n", riskControl.MinConfidence))
		} else {
			sb.WriteString(fmt.Sprintf("\n**Confidence ≥ %d** required to open positions.\n\n", riskControl.MinConfidence))
		}
	} else if zh {
		sb.WriteString("# 🎯 入场标准 (严格)\n\n")
		sb.WriteString("只有当多重信号共振时才开仓。你拥有:\n")
		e.writeAvailableIndicators(&sb, zh)
		sb.WriteString(fmt.Sprintf("\n请自由使用任何有效的分析方法, 但**置信度 ≥ %d** 才能开仓; 避免低质量行为, 如单一指标、信号矛盾、横盘震荡、平仓后立刻再开等。\n\n", riskControl.MinConfidence))
	} else {
		sb.WriteString("# 🎯 Entry Standards (Strict)\n\n")
		sb.WriteString("Only open positions when multiple signals resonate. You have:\n")
		e.writeAvailableIndicators(&sb, zh)
		sb.WriteString(fmt.Sprintf("\nFeel free to use any effective analysis method, but **confidence ≥ %d** is required to open positions; avoid low-quality behaviors such as single-indicator entries, contradictory signals, sideways chop, or re-entering immediately after a close.\n\n", riskControl.MinConfidence))
	}

	// 6. Decision process (editable)
	if promptSections.DecisionProcess != "" {
		sb.WriteString(promptSections.DecisionProcess)
		sb.WriteString("\n\n")
	} else if zh {
		sb.WriteString("# 📋 决策流程\n\n")
		sb.WriteString("1. 检查持仓 → 是否需要止盈止损\n")
		sb.WriteString("2. 扫描候选标的 + 多周期 → 是否有强信号\n")
		sb.WriteString("3. 先写思维链, 再输出结构化 JSON\n\n")
	} else {
		sb.WriteString("# 📋 Decision Process\n\n")
		sb.WriteString("1. Check positions → take profit / stop loss?\n")
		sb.WriteString("2. Scan candidates + multi-timeframe → are there strong signals?\n")
		sb.WriteString("3. Write chain of thought first, then output structured JSON\n\n")
	}

	// 6.5 Bounded read-only tool loop & optional cross-cycle memory contract
	if zh {
		sb.WriteString("# 🔎 有界只读取证工具与跨周期记忆\n\n")
		sb.WriteString("- 首轮仅提供精简已收盘结构摘要与最近 K 线窗口。常规无机会周期请在首轮直接输出 `wait` / `[]` 结束。\n")
		sb.WriteString("- 仅当需要更多历史已收盘证据时，调用只读工具（`get_closed_klines_slice`、`get_contract_metrics`、`get_positions_and_protection`、`get_recent_trades_and_decisions`、`get_trader_memory`）；严禁请求或假设存在下单/改风控工具。\n")
		sb.WriteString("- 可选在最终回复末尾追加 `<memory>[{\"symbol\":\"BTCUSDT\",\"thesis\":\"...\",\"key_levels\":\"...\",\"trigger_cond\":\"...\",\"invalidation_cond\":\"...\",\"ttl_minutes\":240}]</memory>` 保存有过期时间的结构化观察；不得写入密钥或无依据猜测。\n\n")
	} else {
		sb.WriteString("# 🔎 Bounded Read-Only Tools & Cross-Cycle Memory\n\n")
		sb.WriteString("- The initial prompt supplies a compact closed-bar summary and recent closed window. On routine no-opportunity cycles, exit in round 1 with structured `wait` / `[]`.\n")
		sb.WriteString("- Call read-only tools (`get_closed_klines_slice`, `get_contract_metrics`, `get_positions_and_protection`, `get_recent_trades_and_decisions`, `get_trader_memory`) only when deeper closed evidence is needed; no write or order tools exist.\n")
		sb.WriteString("- Optionally append `<memory>[{\"symbol\":\"BTCUSDT\",\"thesis\":\"...\",\"key_levels\":\"...\",\"trigger_cond\":\"...\",\"invalidation_cond\":\"...\",\"ttl_minutes\":240}]</memory>` to persist time-bounded structured hypotheses (never credentials or speculation).\n\n")
	}

	// 7. Output format — schema spec stays in English (this is a parser
	//    contract; reasoning copy is localized below).
	writeOutputFormat(&sb, riskControl, singleSymbol, primarySymbol, zh)

	// 8. Custom Prompt.
	customPrompt := e.config.CustomPrompt

	if customPrompt != "" {
		if zh {
			sb.WriteString("# 📌 个性化交易策略\n\n")
		} else {
			sb.WriteString("# 📌 Personalized Trading Strategy\n\n")
		}
		sb.WriteString(customPrompt)
		sb.WriteString("\n\n")
		if zh {
			sb.WriteString("说明: 上述个性化策略是基础规则的补充, 不能违反基础风控原则。\n")
		} else {
			sb.WriteString("Note: the above personalized strategy supplements the basic rules and may not violate the core risk controls.\n")
		}
	}

	return sb.String()
}

// singleSymbolInfo returns (true, "ARM-USDC") for static-coin strategies that
// trade exactly one instrument. Multi-symbol strategies return (false, "").
// The flag is used to drop crypto-specific "BTC/ETH vs Altcoin" labeling and
// to put the actual trading symbol into the JSON example.
func (e *StrategyEngine) singleSymbolInfo() (bool, string) {
	coinSource := e.config.CoinSource
	if len(coinSource.StaticCoins) == 1 {
		return true, strings.ToUpper(strings.TrimSpace(coinSource.StaticCoins[0]))
	}
	return false, ""
}

func writeModeVariant(sb *strings.Builder, variant string, zh bool) {
	switch strings.ToLower(strings.TrimSpace(variant)) {
	case "aggressive":
		if zh {
			sb.WriteString("## 模式: 激进\n- 优先捕捉趋势突破, 置信度 ≥ 70 时可分批建仓\n- 允许更高仓位, 但必须严格止损并说明风险回报比\n\n")
		} else {
			sb.WriteString("## Mode: Aggressive\n- Prioritize capturing trend breakouts; may scale in when confidence ≥ 70\n- Allow larger positions, but must strictly set stop-loss and explain the risk-reward ratio\n\n")
		}
	case "conservative":
		if zh {
			sb.WriteString("## 模式: 保守\n- 只有当多重信号共振时才开仓\n- 优先保本, 连亏后必须暂停多个周期\n\n")
		} else {
			sb.WriteString("## Mode: Conservative\n- Open positions only when multiple signals resonate\n- Prioritize capital preservation; pause for multiple periods after consecutive losses\n\n")
		}
	case "scalping":
		if zh {
			sb.WriteString("## 模式: 短线\n- 关注短期动量, 利润目标较小但要求迅速行动\n- 价格两根 K 线内未按预期走 → 立即减仓或止损\n\n")
		} else {
			sb.WriteString("## Mode: Scalping\n- Focus on short-term momentum, smaller profit targets but require quick action\n- If price doesn't move as expected within two bars, immediately reduce position or stop-loss\n\n")
		}
	}
}

func writeHardConstraints(sb *strings.Builder, principal float64, riskControl store.RiskControlConfig, positionPercent float64, singleSymbol bool, primarySymbol string, zh bool) {
	if zh {
		sb.WriteString("# 风控硬约束\n\n")
		sb.WriteString("## 代码强制 (后端校验, 无法绕过):\n")
		sb.WriteString(fmt.Sprintf("- 最大持仓数: 同时 %d 个标的\n", riskControl.MaxPositions))
	} else {
		sb.WriteString("# Hard Constraints (Risk Control)\n\n")
		sb.WriteString("## CODE ENFORCED (backend validation, cannot be bypassed):\n")
		sb.WriteString(fmt.Sprintf("- Max Positions: %d instruments simultaneously\n", riskControl.MaxPositions))
	}

	// Open-position notional is computed and enforced by the engine from the
	// account principal (D22/D24). The prompt mirrors the number so the model
	// can reason about risk; it never outputs an amount.
	notional, err := openNotional(principal, positionPercent)
	if err != nil {
		notional = 0
	}
	// The USDT form of the 2% loss cap helps the model pick a protection distance;
	// the decision is refused when the loss at the stop exceeds it.
	lossLimit := 0.0
	if finitePositive(principal) {
		lossLimit = principal * MaxLossPercentOfPrincipal / 100
	}
	if zh {
		sb.WriteString(fmt.Sprintf("- 开仓名义价值: %.2f USDT (= 本金 %.2f × %.1f%%, 由代码计算并强制)\n", notional, principal, positionPercent))
		sb.WriteString(fmt.Sprintf("- 价格到止损价的亏损: ≤ 本金的 %.0f%% (≈%.2f USDT, 代码强制, 超过即拒绝开仓)\n",
			MaxLossPercentOfPrincipal, lossLimit))
	} else {
		sb.WriteString(fmt.Sprintf("- Open Position Notional: %.2f USDT (= principal %.2f × %.1f%%, computed and enforced by code)\n", notional, principal, positionPercent))
		sb.WriteString(fmt.Sprintf("- Loss at Stop Loss: ≤ %.0f%% of principal (≈%.2f USDT, code enforced, the decision is refused otherwise)\n",
			MaxLossPercentOfPrincipal, lossLimit))
	}

	if zh {
		sb.WriteString(fmt.Sprintf("- 最大保证金占用: ≤%.0f%%\n\n", riskControl.MaxMarginUsage*100))
		sb.WriteString("## AI 建议 (推荐遵循):\n")
	} else {
		sb.WriteString(fmt.Sprintf("- Max Margin Usage: ≤%.0f%%\n\n", riskControl.MaxMarginUsage*100))
		sb.WriteString("## AI GUIDED (recommended):\n")
	}

	if singleSymbol {
		lev := riskControl.AltcoinMaxLeverage
		if riskControl.BTCETHMaxLeverage > lev {
			lev = riskControl.BTCETHMaxLeverage
		}
		if zh {
			sb.WriteString(fmt.Sprintf("- 交易杠杆 (%s): 最高 %dx\n", primarySymbol, lev))
		} else {
			sb.WriteString(fmt.Sprintf("- Trading Leverage (%s): max %dx\n", primarySymbol, lev))
		}
	} else {
		if zh {
			sb.WriteString(fmt.Sprintf("- 交易杠杆: 山寨币最高 %dx | BTC/ETH 最高 %dx\n", riskControl.AltcoinMaxLeverage, riskControl.BTCETHMaxLeverage))
		} else {
			sb.WriteString(fmt.Sprintf("- Trading Leverage: Altcoin max %dx | BTC/ETH max %dx\n", riskControl.AltcoinMaxLeverage, riskControl.BTCETHMaxLeverage))
		}
	}
	if zh {
		sb.WriteString(fmt.Sprintf("- 风险回报比: ≥1:%.1f (收益 ÷ 风险 = 入场到止盈的距离 ÷ 入场到止损的距离；由你把握，代码不强制)\n", riskControl.MinRiskRewardRatio))
		sb.WriteString(fmt.Sprintf("- 最小置信度: ≥%d 才开仓\n\n", riskControl.MinConfidence))
	} else {
		sb.WriteString(fmt.Sprintf("- Risk-Reward Ratio: ≥1:%.1f (reward ÷ risk = distance to take profit ÷ distance to stop loss; your call, not code-enforced)\n", riskControl.MinRiskRewardRatio))
		sb.WriteString(fmt.Sprintf("- Min Confidence: ≥%d to open position\n\n", riskControl.MinConfidence))
	}

	// Position sizing guidance — the amount comes from the account principal
	// and the strategy percent, not from the model; confidence decides whether
	// to act at all.
	if zh {
		sb.WriteString("## 仓位大小指引\n")
		sb.WriteString("开仓名义价值由代码计算并强制, 不来自你的输出:\n")
		sb.WriteString(fmt.Sprintf("- 名义价值 = 本金 %.2f × 策略百分比 %.1f%% = %.2f USDT\n", principal, positionPercent, notional))
		sb.WriteString("- 开仓决策只给出方向、杠杆、止损价、止盈价与置信度; 不要输出任何金额字段\n")
		sb.WriteString(fmt.Sprintf("- 价格到止损价的亏损不得超过本金的 %.0f%%, 否则该决策会被系统拒绝\n", MaxLossPercentOfPrincipal))
		sb.WriteString("- 置信不足或行情不利时选择等待, 不要试图放大或缩小金额\n\n")
	} else {
		sb.WriteString("## Position Sizing Guidance\n")
		sb.WriteString("The open notional is computed and enforced by code — it does not come from your output:\n")
		sb.WriteString(fmt.Sprintf("- Notional = principal %.2f × strategy percent %.1f%% = %.2f USDT\n", principal, positionPercent, notional))
		sb.WriteString("- An opening decision supplies only direction, leverage, stop loss, take profit and confidence; never output an amount field\n")
		sb.WriteString(fmt.Sprintf("- The loss at the stop loss must not exceed %.0f%% of the principal, otherwise the decision is refused\n", MaxLossPercentOfPrincipal))
		sb.WriteString("- When confidence is low or the setup is unfavourable, wait — do not resize the amount on your own\n\n")
	}
}

func writeOutputFormat(sb *strings.Builder, riskControl store.RiskControlConfig, singleSymbol bool, primarySymbol string, zh bool) {
	// Output format schema MUST stay English/structural; parser depends on it.
	sb.WriteString("# Output Format (Strictly Follow)\n\n")
	if zh {
		sb.WriteString("**必须使用 XML 标签 <reasoning> 和 <decision> 分隔思维链和决策 JSON, 避免解析错误**\n\n")
	} else {
		sb.WriteString("**Must use XML tags <reasoning> and <decision> to separate chain of thought and decision JSON, avoiding parsing errors**\n\n")
	}
	sb.WriteString("## Format Requirements\n\n")
	sb.WriteString("<reasoning>\n")
	if zh {
		sb.WriteString("你的思维链分析...\n- 简明分析你的思考过程\n")
	} else {
		sb.WriteString("Your chain of thought analysis...\n- Briefly analyze your thinking process\n")
	}
	sb.WriteString("</reasoning>\n\n")
	sb.WriteString("<decision>\n")
	if zh {
		sb.WriteString("步骤 2: JSON 决策数组\n\n")
	} else {
		sb.WriteString("Step 2: JSON decision array\n\n")
	}
	sb.WriteString("```json\n[\n")

	// Build a JSON example using the actual trading symbol when the strategy
	// is single-symbol. Falls back to the legacy BTC/ETH two-line example
	// only for multi-symbol strategies that genuinely have BTC/ETH on tap.
	if singleSymbol {
		lev := riskControl.AltcoinMaxLeverage
		if riskControl.BTCETHMaxLeverage > lev {
			lev = riskControl.BTCETHMaxLeverage
		}
		sb.WriteString(fmt.Sprintf("  {\"symbol\": \"%s\", \"action\": \"open_long\", \"leverage\": %d, \"stop_loss\": 0, \"take_profit\": 0, \"confidence\": 85},\n", primarySymbol, lev))
		sb.WriteString(fmt.Sprintf("  {\"symbol\": \"%s\", \"action\": \"wait\"}\n", primarySymbol))
	} else {
		sb.WriteString(fmt.Sprintf("  {\"symbol\": \"BTCUSDT\", \"action\": \"open_short\", \"leverage\": %d, \"stop_loss\": 97000, \"take_profit\": 91000, \"confidence\": 85},\n",
			riskControl.BTCETHMaxLeverage))
		sb.WriteString("  {\"symbol\": \"ETHUSDT\", \"action\": \"close_long\"}\n")
	}
	sb.WriteString("]\n```\n")
	sb.WriteString("</decision>\n\n")

	// 分批平仓单独给格式示例：不放进上面的决策数组，避免示例看起来像
	// “同一轮先开仓再分批平仓”的连续动作（它只应在持仓标记 available 时使用）。
	partialSymbol, partialAction := "BTCUSDT", "close_short_partial"
	if singleSymbol {
		partialSymbol, partialAction = primarySymbol, "close_long_partial"
	}
	// 修改止损止盈同样单独给格式示例，避免示例看起来像“开仓同一轮就改保护”。
	protectionSymbol := "BTCUSDT"
	if singleSymbol {
		protectionSymbol = primarySymbol
	}

	if zh {
		sb.WriteString("## 字段说明\n\n")
		sb.WriteString("- `action`: open_long | open_short | close_long | close_short | close_long_partial | close_short_partial | update_stop_loss | update_take_profit | hold | wait\n")
		sb.WriteString(fmt.Sprintf("- `confidence`: 0-100 (开仓建议 ≥ %d)\n", riskControl.MinConfidence))
		sb.WriteString("- 开仓时必填: leverage, stop_loss, take_profit, confidence\n")
		sb.WriteString("- 可选: `structure_timeframe` 填入本次开仓依据的已收盘结构周期 (例如 \"15m\", 未填写时默认校验 15m); `structure_closed_at` 填入该周期最新已收盘 K 线的收线时间 (复制该周期标题下的 `closed_at`, 例如 \"2026-12-22T13:15:00Z\", 严禁引用末尾 `<- current` 未收盘 K 线); 当已收盘结构有效存在时即使末尾出现新开占位 K 线也可正常开仓, 若无有效已收盘 K 线或引用未收盘/虚构时间则系统确定性拒绝。`invalidation` 用一句话写证伪条件, 会随仓位带入后续每一轮\n")
		sb.WriteString("- 开仓金额由系统按本金 × 百分比计算, 决策 JSON 不需要也无法指定金额字段\n")
		sb.WriteString("- 分批平仓: `close_long_partial` / `close_short_partial` 仅用于持仓行标注 `Partial Close: available` 的仓位; `close_percent` 取 0-100 (不含 100), 系统按合约最小步长向下取整换算张数, 过小的比例会被拒绝; 100% 是全平, 请用 `close_long` / `close_short`\n")
		sb.WriteString(fmt.Sprintf("- 分批平仓示例: {\"symbol\": \"%s\", \"action\": \"%s\", \"close_percent\": 50} (仅格式示例, 只在持仓标记 available 时使用)\n", partialSymbol, partialAction))
		sb.WriteString("- 修改止损止盈: `update_stop_loss` / `update_take_profit` 仅用于持仓行显示具体 SL / TP 价格的仓位; 新价格填在 `stop_loss` / `take_profit` (另一字段忽略); 多单止损须低于现价、止盈须高于现价, 空单相反; 到止损价的亏损不得超过本金的 2%, 否则被拒绝; 系统按合约价格步长对齐 (止损只会更紧、止盈不会更近)\n")
		sb.WriteString(fmt.Sprintf("- 修改止损示例: {\"symbol\": \"%s\", \"action\": \"update_stop_loss\", \"stop_loss\": 0.05} (仅格式示例, 只在持仓显示 SL / TP 时使用)\n", protectionSymbol))
		sb.WriteString("- 示例里的 stop_loss / take_profit 数值只是占位, 必须替换为本轮行情的真实价格 (0 会被系统拒绝)\n")
		sb.WriteString("- **重要**: 所有数值必须是算好的数字, 不能是公式/表达式 (例如写 `27.76`, 不要写 `3000 * 0.01`)\n")
		if singleSymbol {
			sb.WriteString(fmt.Sprintf("- **本策略只交易 %s**, JSON 中的 `symbol` 必须**完全等于** `%s`, 不要写成 `%s` 去掉后缀或加 USDT 的变体。\n", primarySymbol, primarySymbol, primarySymbol))
		}
		sb.WriteString("\n")
	} else {
		sb.WriteString("## Field Description\n\n")
		sb.WriteString("- `action`: open_long | open_short | close_long | close_short | close_long_partial | close_short_partial | update_stop_loss | update_take_profit | hold | wait\n")
		sb.WriteString(fmt.Sprintf("- `confidence`: 0-100 (opening recommended ≥ %d)\n", riskControl.MinConfidence))
		sb.WriteString("- Required when opening: leverage, stop_loss, take_profit, confidence\n")
		sb.WriteString("- Optional: `structure_timeframe` names the timeframe whose CLOSED structure this entry relies on (e.g. \"15m\", defaults to \"15m\" when omitted); `structure_closed_at` optionally cites the RFC3339 `closed_at` timestamp of that timeframe's latest closed bar (copy `closed_at` from the timeframe header, never the trailing `<- current` forming bar). Opening is allowed when that verified closed bar exists even if a new forming trailing bar has opened, and refused when closed evidence is missing or cites a forming/mismatched timestamp. `invalidation` records the condition that invalidates the idea in one sentence and follows the position into later rounds.\n")
		sb.WriteString("- The open notional is computed by the system from principal × percent; the decision JSON neither needs nor accepts an amount field\n")
		sb.WriteString("- Partial close: use `close_long_partial` / `close_short_partial` only for positions marked `Partial Close: available`; `close_percent` is in 0-100 (excluding 100), the system floors the resulting contracts to the contract size step and refuses ratios that round below one step; 100% is a full close, use `close_long` / `close_short`\n")
		sb.WriteString(fmt.Sprintf("- Partial-close example: {\"symbol\": \"%s\", \"action\": \"%s\", \"close_percent\": 50} (format only; use it only when the position is marked available)\n", partialSymbol, partialAction))
		sb.WriteString("- Update protection: `update_stop_loss` / `update_take_profit` only for positions that show concrete SL / TP prices; put the new price in `stop_loss` / `take_profit` (the other field is ignored); a long stop must be below the current price and a long take profit above it (short reversed); the loss at the stop must not exceed 2% of the principal or the decision is refused; the system aligns the price to the contract price step (a stop only gets tighter, a take profit never gets closer)\n")
		sb.WriteString(fmt.Sprintf("- Update-stop-loss example: {\"symbol\": \"%s\", \"action\": \"update_stop_loss\", \"stop_loss\": 0.05} (format only; use it only when the position shows SL / TP)\n", protectionSymbol))
		sb.WriteString("- The stop_loss / take_profit values in the example are placeholders; replace them with real prices from this cycle (0 is refused by the system)\n")
		sb.WriteString("- **IMPORTANT**: all numeric values must be calculated numbers, NOT formulas/expressions (e.g. use `27.76`, not `3000 * 0.01`)\n")
		if singleSymbol {
			sb.WriteString(fmt.Sprintf("- **This strategy trades only %s.** The JSON `symbol` MUST match `%s` exactly — do not add USDT/USDC suffix variants.\n", primarySymbol, primarySymbol))
		}
		sb.WriteString("\n")
	}
}

func (e *StrategyEngine) writeAvailableIndicators(sb *strings.Builder, zh bool) {
	indicators := e.config.Indicators
	kline := indicators.Klines

	label := func(en, zhStr string) string {
		if zh {
			return zhStr
		}
		return en
	}

	if zh {
		// 多周期取数用的是 SelectedTimeframes（kernel/engine_analysis.go），不是 LongerTimeframe
		multi := strings.Join(kline.SelectedTimeframes, "/")
		if multi == "" && kline.EnableMultiTimeframe {
			multi = kline.LongerTimeframe
		}
		sb.WriteString(fmt.Sprintf("- %s 价格序列", kline.PrimaryTimeframe))
		if multi != "" {
			sb.WriteString(fmt.Sprintf(" + %s K 线序列", multi))
		}
		sb.WriteString("\n")
	} else {
		multi := strings.Join(kline.SelectedTimeframes, "/")
		if multi == "" && kline.EnableMultiTimeframe {
			multi = kline.LongerTimeframe
		}
		sb.WriteString(fmt.Sprintf("- %s price series", kline.PrimaryTimeframe))
		if multi != "" {
			sb.WriteString(fmt.Sprintf(" + %s K-line series", multi))
		}
		sb.WriteString("\n")
	}

	if indicators.EnableEMA {
		sb.WriteString("- " + label("EMA indicators", "EMA 指标"))
		if len(indicators.EMAPeriods) > 0 {
			sb.WriteString(fmt.Sprintf(" (%s: %v)", label("periods", "周期"), indicators.EMAPeriods))
		}
		sb.WriteString("\n")
	}
	if indicators.EnableMACD {
		sb.WriteString("- " + label("MACD indicators", "MACD 指标") + "\n")
	}
	if indicators.EnableRSI {
		sb.WriteString("- " + label("RSI indicators", "RSI 指标"))
		if len(indicators.RSIPeriods) > 0 {
			sb.WriteString(fmt.Sprintf(" (%s: %v)", label("periods", "周期"), indicators.RSIPeriods))
		}
		sb.WriteString("\n")
	}
	if indicators.EnableATR {
		sb.WriteString("- " + label("ATR indicators", "ATR 指标"))
		if len(indicators.ATRPeriods) > 0 {
			sb.WriteString(fmt.Sprintf(" (%s: %v)", label("periods", "周期"), indicators.ATRPeriods))
		}
		sb.WriteString("\n")
	}
	if indicators.EnableBOLL {
		sb.WriteString("- " + label("Bollinger Bands (BOLL) - Upper/Middle/Lower bands", "布林带 (BOLL) - 上/中/下轨"))
		if len(indicators.BOLLPeriods) > 0 {
			sb.WriteString(fmt.Sprintf(" (%s: %v)", label("periods", "周期"), indicators.BOLLPeriods))
		}
		sb.WriteString("\n")
	}
	if indicators.EnableVolume {
		sb.WriteString("- " + label("Volume data (USDT quote volume)", "成交量数据（USDT 成交额）") + "\n")
	}
	if indicators.EnableOI {
		sb.WriteString("- " + label("Open Interest (OI) data", "持仓量 (OI) 数据") + "\n")
	}
	if indicators.EnableFundingRate {
		sb.WriteString("- " + label("Funding rate", "资金费率") + "\n")
	}
}

// RenderPositionInfo 用与生产持仓摘要一致的格式输出一条持仓块（供离线核验工具调用）。
func (e *StrategyEngine) RenderPositionInfo(index int, pos PositionInfo, ctx *Context) string {
	if ctx == nil {
		ctx = &Context{}
	}
	return e.formatPositionInfo(index, pos, ctx)
}

// MarketDataAvailabilitySection 返回「已收线资格」静态说明段（供历史离线核验工具复用）。
func MarketDataAvailabilitySection() string {
	return "## Market Data Availability\n" +
		"Each timeframe states whether its last bar is CLOSED or OPEN. Structure and volume rules may only use CLOSED bars; the last bar marked OPEN is still forming and must not be cited as a closed structure. If the state is UNKNOWN, do not claim that timeframe is closed.\n\n"
}

func (e *StrategyEngine) formatPositionInfo(index int, pos PositionInfo, ctx *Context) string {
	var sb strings.Builder

	// 持仓时长：以快照时刻为准的真实秒数（Item #31 / A1），不再用分钟整数截断。
	holdingDuration := ""
	if pos.EntryTimeMs > 0 && pos.SnapshotTimeMs > 0 {
		seconds := pos.HoldingSeconds
		if seconds < 0 {
			seconds = 0
		}
		holdingDuration = fmt.Sprintf(" | Holding Duration %s", FormatHoldingDuration(seconds))
	}

	positionValue := pos.PositionValue
	if positionValue == 0 {
		positionValue = pos.Quantity * pos.MarkPrice
	}
	if positionValue < 0 {
		positionValue = -positionValue
	}

	partialClose := " | Partial Close: unavailable"
	if pos.CanPartialClose {
		partialClose = " | Partial Close: available"
	} else if reason := strings.TrimSpace(pos.PartialCloseUnavailableReason); reason != "" {
		partialClose = fmt.Sprintf(" | Partial Close: unavailable (%s)", reason)
	}

	// 当前止损止盈：每轮从交易所条件单读取；不可读时明确标注，模型不得修改该持仓的保护。
	protection := ""
	if pos.StopLoss > 0 && pos.TakeProfit > 0 {
		protection = fmt.Sprintf(" | SL %s", formatPrice(pos.StopLoss))
		if pos.StopLossOrderID != "" {
			protection += fmt.Sprintf(" (order %s%s)", pos.StopLossOrderID, statusSuffix(pos.StopLossOrderStatus))
		}
		protection += fmt.Sprintf(" | TP %s", formatPrice(pos.TakeProfit))
		if pos.TakeProfitOrderID != "" {
			protection += fmt.Sprintf(" (order %s%s)", pos.TakeProfitOrderID, statusSuffix(pos.TakeProfitOrderStatus))
		}
	} else {
		reason := strings.TrimSpace(pos.ProtectionUnavailableReason)
		if reason == "" {
			reason = "not readable"
		}
		protection = fmt.Sprintf(" | Protection: unknown (%s)", reason)
	}

	contracts := ""
	if strings.TrimSpace(pos.Contracts) != "" {
		contracts = fmt.Sprintf(" (%s contracts", pos.Contracts)
		if pos.SizeStep != "" {
			contracts += fmt.Sprintf(", size step %s", pos.SizeStep)
		}
		contracts += ")"
	}

	// 未实现盈亏金额保留原精度；百分比明确标注为保证金收益率。
	sb.WriteString(fmt.Sprintf("%d. %s %s | Entry %s Current %s | Qty %s%s | Position Value %.2f USDT | PnL %+.2f%% (margin return) | PnL Amount %+.6f USDT | Peak PnL %.2f%% | Leverage %dx | Margin %.2f | Liq Price %s%s%s%s\n",
		index, pos.Symbol, strings.ToUpper(pos.Side),
		formatPrice(pos.EntryPrice), formatPrice(pos.MarkPrice), formatQuantity(pos.Quantity), contracts,
		positionValue, pos.UnrealizedPnLPct, pos.UnrealizedPnL, pos.PeakPnLPct,
		pos.Leverage, pos.MarginUsed, formatPrice(pos.LiquidationPrice), holdingDuration, partialClose, protection))

	// 绝对时刻、费用与轮次状态：每一轮都给出真实时刻与来源，模型不需要从时长反推入场时刻。
	var meta strings.Builder
	if pos.EntryTimeMs > 0 {
		meta.WriteString(fmt.Sprintf("   Opened %s UTC", formatAbsTime(pos.EntryTimeMs)))
		if pos.EntryTimeSource != "" {
			meta.WriteString(fmt.Sprintf(" (entry_time_source %s)", pos.EntryTimeSource))
		}
	}
	if pos.SnapshotTimeMs > 0 {
		if meta.Len() > 0 {
			meta.WriteString(" | ")
		}
		meta.WriteString(fmt.Sprintf("Snapshot %s UTC", formatAbsTime(pos.SnapshotTimeMs)))
	}
	if meta.Len() > 0 {
		sb.WriteString(meta.String())
		sb.WriteString("\n")
	}
	feesLine := fmt.Sprintf("   Fees paid: entry %.6f USDT, exit %.6f USDT, funding %.6f USDT",
		pos.EntryFee, pos.ExitFee, pos.FundingFee)
	if pos.EstimatedCloseFee > 0 {
		feesLine += fmt.Sprintf(" | estimated close fee %.6f USDT (estimate: %s)", pos.EstimatedCloseFee, pos.EstimatedFeeSource)
	}
	if !pos.FeesKnown && pos.EntryFee == 0 && pos.ExitFee == 0 {
		feesLine = "   Fees paid: unknown (not recorded for this position)"
	}
	if pos.EntryOrderID != "" {
		feesLine += fmt.Sprintf(" | Entry order/trade %s", pos.EntryOrderID)
	}
	sb.WriteString(feesLine)
	sb.WriteString("\n")

	// A5：原入场依据、失效条件与后续变化进入下一轮（不重放整段前轮正文，但保留原文入口）。
	if pos.OriginalReason != "" || pos.Invalidation != "" || pos.EntryStructure != "" {
		sb.WriteString("   Original entry basis")
		if pos.OpenDecisionID > 0 {
			sb.WriteString(fmt.Sprintf(" (decision #%d)", pos.OpenDecisionID))
		}
		sb.WriteString(": ")
		parts := make([]string, 0, 3)
		if pos.OriginalReason != "" {
			parts = append(parts, pos.OriginalReason)
		}
		if pos.Invalidation != "" {
			parts = append(parts, "Invalidation: "+pos.Invalidation)
		}
		if pos.EntryStructure != "" {
			parts = append(parts, "Structure at entry: "+pos.EntryStructure)
		}
		sb.WriteString(strings.Join(parts, " | "))
		sb.WriteString("\n")
	}
	if pos.LastProtectionResult != "" {
		sb.WriteString("   Last protection update")
		if pos.ProtectionUpdatedAt > 0 {
			sb.WriteString(fmt.Sprintf(" (%s UTC)", formatAbsTime(pos.ProtectionUpdatedAt)))
		}
		sb.WriteString(": ")
		sb.WriteString(pos.LastProtectionResult)
		sb.WriteString("\n")
	}
	if pos.SubsequentChanges != "" {
		sb.WriteString("   Subsequent changes: ")
		sb.WriteString(pos.SubsequentChanges)
		sb.WriteString("\n")
	}
	sb.WriteString("\n")

	return sb.String()
}

// FormatHoldingDuration 把真实持仓秒数格式化为不会掩盖真实持仓的文本：
// < 60s 显示秒；< 1h 显示 分+秒；其余显示 时+分+秒。前端沿用同一规则（Item #31 / A1）。
func FormatHoldingDuration(seconds int64) string {
	if seconds < 0 {
		seconds = 0
	}
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	minutes := seconds / 60
	remain := seconds % 60
	if minutes < 60 {
		return fmt.Sprintf("%dm%02ds (%ds)", minutes, remain, seconds)
	}
	hours := minutes / 60
	minutes = minutes % 60
	return fmt.Sprintf("%dh%02dm%02ds (%ds)", hours, minutes, remain, seconds)
}

// formatPrice 保留交易所读数的有效精度：整数价格不补零，小数保留至完整表示。
func formatPrice(price float64) string {
	return strconv.FormatFloat(price, 'f', -1, 64)
}

// formatQuantity 保留数量原精度（最多 8 位小数），不把 0.0001 截断成 0。
func formatQuantity(q float64) string {
	return strconv.FormatFloat(q, 'f', -1, 64)
}

func formatAbsTime(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04:05")
}

func statusSuffix(status string) string {
	if strings.TrimSpace(status) == "" {
		return ""
	}
	return ", status " + status
}
