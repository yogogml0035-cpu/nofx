package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"nofx/canonical"
	"nofx/kernel"
	"nofx/logger"
	"nofx/manager"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	maxManualBTCETHLeverage = 20
	maxManualAltLeverage    = 20
	minScanIntervalMinutes  = 3
	maxScanIntervalMinutes  = 60
)

// AI trader management related structures
type CreateTraderRequest struct {
	Name       string `json:"name" binding:"required"`
	AIModelID  string `json:"ai_model_id" binding:"required"`
	ExchangeID string `json:"exchange_id" binding:"required"`
	StrategyID string `json:"strategy_id"` // Strategy ID (new version)
	// The initial balance is not a request field: it is recorded from the exchange account's
	// principal at creation and edited afterwards through the update endpoint
	ScanIntervalMinutes int   `json:"scan_interval_minutes"`
	IsCrossMargin       *bool `json:"is_cross_margin"` // Pointer type, nil means use default value true
	// The following fields are kept for backward compatibility, new version uses strategy config
	BTCETHLeverage       int    `json:"btc_eth_leverage"`
	AltcoinLeverage      int    `json:"altcoin_leverage"`
	TradingSymbols       string `json:"trading_symbols"`
	CustomPrompt         string `json:"custom_prompt"`
	OverrideBasePrompt   bool   `json:"override_base_prompt"`
	SystemPromptTemplate string `json:"system_prompt_template"` // System prompt template name
}

// UpdateTraderRequest Update trader request
type UpdateTraderRequest struct {
	Name                string  `json:"name" binding:"required"`
	AIModelID           string  `json:"ai_model_id" binding:"required"`
	ExchangeID          string  `json:"exchange_id" binding:"required"`
	StrategyID          string  `json:"strategy_id"` // Strategy ID (new version)
	InitialBalance      float64 `json:"initial_balance"`
	ScanIntervalMinutes int     `json:"scan_interval_minutes"`
	IsCrossMargin       *bool   `json:"is_cross_margin"`
	// The following fields are kept for backward compatibility, new version uses strategy config
	BTCETHLeverage       int    `json:"btc_eth_leverage"`
	AltcoinLeverage      int    `json:"altcoin_leverage"`
	TradingSymbols       string `json:"trading_symbols"`
	CustomPrompt         string `json:"custom_prompt"`
	OverrideBasePrompt   bool   `json:"override_base_prompt"`
	SystemPromptTemplate string `json:"system_prompt_template"`
}

func formatTraderCreationError(reason, nextStep string) string {
	if nextStep == "" {
		return fmt.Sprintf("这次未能创建机器人：%s。", reason)
	}
	return fmt.Sprintf("这次未能创建机器人：%s。%s。", reason, nextStep)
}

func traderCreationRequestError(reason string) string {
	return formatTraderCreationError(reason, "请检查你刚刚填写的内容后，再重新提交")
}

func validateTraderLeverageRange(btcEthLeverage, altcoinLeverage int) (string, string) {
	if btcEthLeverage < 0 || btcEthLeverage > maxManualBTCETHLeverage {
		return traderCreationRequestError("BTC/ETH 杠杆倍数需要在 1 到 20 倍之间"), "trader.create.invalid_btc_eth_leverage"
	}
	if altcoinLeverage < 0 || altcoinLeverage > maxManualAltLeverage {
		return traderCreationRequestError("山寨币杠杆倍数需要在 1 到 20 倍之间"), "trader.create.invalid_altcoin_leverage"
	}
	return "", ""
}

func isSupportedTraderSymbol(symbol string) bool {
	normalized := strings.ToUpper(strings.TrimSpace(symbol))
	if normalized == "" {
		return true
	}
	// 仅支持 crypto USDT 永续合约符号（BTCUSDT / BTC_USDT 均视为合法）
	return strings.HasSuffix(normalized, "USDT")
}

func exchangeDisplayName(exchange *store.Exchange) string {
	return exchange.DisplayName("所选交易所账户")
}

func missingExchangeFields(exchange *store.Exchange) []string {
	if exchange == nil {
		return nil
	}

	var missing []string
	switch exchange.ExchangeType {
	case "binance", "bybit", "gate", "indodax":
		if exchange.APIKey == "" {
			missing = append(missing, "API Key")
		}
		if exchange.SecretKey == "" {
			missing = append(missing, "Secret Key")
		}
	case "okx", "bitget", "kucoin":
		if exchange.APIKey == "" {
			missing = append(missing, "API Key")
		}
		if exchange.SecretKey == "" {
			missing = append(missing, "Secret Key")
		}
		if exchange.Passphrase == "" {
			missing = append(missing, "Passphrase")
		}
	case "aster":
		if strings.TrimSpace(exchange.AsterUser) == "" {
			missing = append(missing, "Aster User")
		}
		if strings.TrimSpace(exchange.AsterSigner) == "" {
			missing = append(missing, "Aster Signer")
		}
		if exchange.AsterPrivateKey == "" {
			missing = append(missing, "Aster Private Key")
		}
	case "lighter":
		if strings.TrimSpace(exchange.LighterWalletAddr) == "" {
			missing = append(missing, "钱包地址")
		}
		if exchange.LighterAPIKeyPrivateKey == "" {
			missing = append(missing, "API Key Private Key")
		}
	}

	return missing
}

func mapStringPairs(kv ...string) map[string]string {
	if len(kv) == 0 {
		return nil
	}

	params := make(map[string]string, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		params[kv[i]] = kv[i+1]
	}
	return params
}

func validateExchangeForTraderCreation(exchange *store.Exchange) (string, string, map[string]string) {
	if exchange == nil {
		return formatTraderCreationError("还没有找到你选择的交易所账户", "请前往「设置 > 交易所配置」先添加一个可用账户，再回来创建机器人"),
			"trader.create.exchange_not_found", nil
	}
	if !exchange.Enabled {
		return formatTraderCreationError(
			fmt.Sprintf("交易所账户「%s」目前处于未启用状态", exchangeDisplayName(exchange)),
			"请前往「设置 > 交易所配置」启用该账户后，再重新创建机器人",
		), "trader.create.exchange_disabled", mapStringPairs("exchange_name", exchangeDisplayName(exchange))
	}

	missing := missingExchangeFields(exchange)
	if len(missing) > 0 {
		return formatTraderCreationError(
				fmt.Sprintf("交易所账户「%s」的配置还不完整，缺少 %s", exchangeDisplayName(exchange), strings.Join(missing, "、")),
				"请前往「设置 > 交易所配置」补全该账户的必填信息后，再重新创建机器人",
			), "trader.create.exchange_missing_fields", mapStringPairs(
				"exchange_name", exchangeDisplayName(exchange),
				"missing_fields", strings.Join(missing, ", "),
			)
	}

	switch exchange.ExchangeType {
	case "binance", "bybit", "okx", "bitget", "gate", "kucoin", "aster", "lighter", "indodax":
		return "", "", nil
	default:
		return formatTraderCreationError(
				fmt.Sprintf("交易所账户「%s」使用了当前版本暂不支持的类型 %s", exchangeDisplayName(exchange), exchange.ExchangeType),
				"请改用当前版本支持的交易所账户后，再重新创建机器人",
			), "trader.create.exchange_unsupported", mapStringPairs(
				"exchange_name", exchangeDisplayName(exchange),
				"exchange_type", exchange.ExchangeType,
			)
	}
}

func classifyTraderSetupReason(reason string) (string, string) {
	trimmed := strings.TrimSpace(reason)
	if trimmed == "" {
		return "", ""
	}

	lower := strings.ToLower(trimmed)

	switch {
	case strings.Contains(lower, "failed to parse strategy config"),
		strings.Contains(lower, "failed to parse strategy configuration"):
		return "trader.reason.strategy_config_invalid", "当前策略配置内容已损坏，系统暂时无法解析"
	case strings.Contains(lower, "has no strategy configured"):
		return "trader.reason.strategy_missing", "当前机器人缺少有效的交易策略配置"
	case strings.Contains(lower, "failed to parse private key"),
		(strings.Contains(lower, "invalid hex character") && strings.Contains(lower, "private key")):
		return "trader.reason.private_key_invalid", "私钥格式不正确，系统无法识别"
	case strings.Contains(lower, "failed to initialize aster trader"):
		return "trader.reason.aster_init_failed", "Aster 账户初始化失败，请确认 Aster User、Signer 和私钥是否正确"
	case strings.Contains(lower, "failed to get meta information"):
		return "trader.reason.exchange_meta_unavailable", "系统暂时无法从交易所读取账户元信息"
	case strings.Contains(lower, "failed to initialize account"):
		return "trader.reason.exchange_account_init_failed", "交易所账户初始化失败，请确认钱包地址和 API Key 是否匹配"
	case strings.Contains(lower, "unsupported trading platform"):
		return "trader.reason.exchange_unsupported", "当前交易所类型暂不支持机器人初始化"
	case strings.Contains(lower, "timeout"), strings.Contains(lower, "no such host"), strings.Contains(lower, "connection refused"):
		return "trader.reason.exchange_service_unreachable", "系统暂时无法连接交易所服务"
	default:
		return "trader.reason.unknown", trimmed
	}
}

// classifyTraderSetupError 按错误本身归类加载失败的原因。带类型的错误优先：它们经得上层包装
// （manager 的「failed to create trader: …」、NewAutoTrader 的「[名称] …」），也不受 SanitizeError 的影响；
// 其余情况退回按脱敏后的文本匹配。
func classifyTraderSetupError(err error) (string, string) {
	if err == nil {
		return "", ""
	}
	switch {
	case errors.Is(err, types.ErrPrincipalNotPositive):
		return "trader.reason.exchange_principal_not_positive", "交易所账户的本金不为正：请先入金，或把初始余额改成大于 0 的值"
	case errors.Is(err, types.ErrBalanceUnreadable):
		return "trader.reason.exchange_balance_unavailable", "系统暂时无法从交易所读取账户余额"
	}
	return classifyTraderSetupReason(SanitizeError(err, ""))
}

func humanizeTraderSetupReason(reason string) string {
	_, message := classifyTraderSetupReason(reason)
	return message
}

func humanizeTraderSetupError(err error) string {
	_, message := classifyTraderSetupError(err)
	return message
}

func traderSetupReasonParams(err error, fallback string, kv ...string) map[string]string {
	params := mapStringPairs(kv...)
	reasonKey, reasonMessage := classifyTraderSetupError(err)
	if reasonMessage == "" && fallback != "" {
		reasonMessage = fallback
	}
	if reasonKey == "" {
		reasonKey = "trader.reason.unknown"
	}
	if reasonMessage != "" {
		if params == nil {
			params = map[string]string{}
		}
		params["reason"] = reasonMessage
	}
	if reasonKey != "" {
		if params == nil {
			params = map[string]string{}
		}
		params["reason_key"] = reasonKey
	}
	return params
}

func describeTraderLoadError(traderName string, err error) string {
	if err == nil {
		return formatTraderCreationError("机器人配置虽然保存了，但运行实例没有成功初始化", "请检查模型、策略和交易所配置是否完整，然后再试一次")
	}

	reason := humanizeTraderSetupError(err)
	if reason == "" {
		return formatTraderCreationError(
			fmt.Sprintf("机器人「%s」在初始化运行实例时没有成功启动", traderName),
			"请检查模型、策略和交易所配置是否完整，然后再试一次",
		)
	}

	return formatTraderCreationError(
		fmt.Sprintf("机器人「%s」在初始化运行实例时没有成功启动，原因是：%s", traderName, reason),
		"请检查模型、策略和交易所配置是否完整，然后再试一次",
	)
}

func describeTraderCreationWarning(traderName string, err error) string {
	if err == nil {
		return fmt.Sprintf("机器人「%s」已经保存，但当前还没有通过启动前校验。请先检查模型、策略和交易所配置，修正后再点击启动。", traderName)
	}

	reason := humanizeTraderSetupError(err)
	if reason == "" {
		return fmt.Sprintf("机器人「%s」已经保存，但当前暂时还不能启动。请先检查模型、策略和交易所配置，修正后再点击启动。", traderName)
	}

	return fmt.Sprintf("机器人「%s」已经保存，但当前暂时还不能启动，原因是：%s。请先检查模型、策略和交易所配置，修正后再点击启动。", traderName, reason)
}

func describeTraderStartError(traderName string, err error) string {
	if err == nil {
		return fmt.Sprintf("这次未能启动机器人：机器人「%s」暂时还不能启动。请检查模型、策略和交易所配置后，再重新点击启动。", traderName)
	}

	reason := humanizeTraderSetupError(err)
	if reason == "" {
		return fmt.Sprintf("这次未能启动机器人：机器人「%s」暂时还不能启动。请检查模型、策略和交易所配置后，再重新点击启动。", traderName)
	}

	return fmt.Sprintf("这次未能启动机器人：机器人「%s」暂时还不能启动，原因是：%s。请检查模型、策略和交易所配置后，再重新点击启动。", traderName, reason)
}

func formatTraderStartError(reason, nextStep string) string {
	if nextStep == "" {
		return fmt.Sprintf("这次未能启动机器人：%s。", reason)
	}
	return fmt.Sprintf("这次未能启动机器人：%s。%s。", reason, nextStep)
}

// formatTraderUpdateError keeps update failures unambiguous: the user asked to
// edit a trader, not to start one (B3-3).
func formatTraderUpdateError(reason, nextStep string) string {
	if nextStep == "" {
		return fmt.Sprintf("这次未能更新机器人：%s。", reason)
	}
	return fmt.Sprintf("这次未能更新机器人：%s。%s。", reason, nextStep)
}

// traderRuntimeState returns the persisted run-state contract of one trader:
// the desire, what the runtime is doing, why, the run batch and the strategy
// reference of that batch.
func traderRuntimeState(row *store.Trader) map[string]interface{} {
	if row == nil {
		return map[string]interface{}{
			"desired_state":        store.TraderDesiredStopped,
			"runtime_status":       store.TraderRuntimeStopped,
			"reason":               "",
			"run_id":               int64(0),
			"run_strategy_id":      "",
			"run_strategy_version": int64(0),
			"is_running":           false,
		}
	}
	return map[string]interface{}{
		"desired_state":        row.DesiredState,
		"runtime_status":       row.RuntimeStatus,
		"reason":               row.Reason,
		"run_id":               row.RunID,
		"run_strategy_id":      row.RunStrategyID,
		"run_strategy_version": row.RunStrategyVersion,
		"is_running":           row.Running(),
	}
}

// addTraderRuntimeState merges the state contract into a lifecycle response.
func addTraderRuntimeState(response gin.H, row *store.Trader) {
	for key, value := range traderRuntimeState(row) {
		response[key] = value
	}
}

// persistedTraderState reads the run-state contract after a lifecycle write. A
// failed read reports the state that write was meant to produce, so a start is
// never answered as stopped.
func (s *Server) persistedTraderState(traderID string, fallback *store.Trader) *store.Trader {
	row, err := s.store.Trader().GetByID(traderID)
	if err != nil || row == nil {
		logger.Infof("⚠️ Failed to read trader state after write: %v", err)
		return fallback
	}
	return row
}

// traderLivePromptContext loads the trader's DB positions/orders for the gate
// (A4-03) and its last observed runtime prompt size together with the config
// hash it was measured against (A5-02). On a DB read error it falls back to the
// conservative MaxPositions upper bound rather than silently assuming no
// positions.
func (s *Server) traderLivePromptContext(userID, traderID string) (*kernel.PromptLiveContext, int, string) {
	live := kernel.ConservativePromptLiveContext(store.MaxPositions)
	if s.store != nil {
		if loaded, err := kernel.LoadTraderLivePromptContext(s.store, traderID); err == nil {
			live = loaded
		} else {
			logger.Infof("⚠️ Failed to load live positions for trader %s; using conservative gate upper bound: %v", traderID, err)
		}
	}
	observed, observedHash := 0, ""
	if s.traderManager != nil {
		if instance, err := s.traderManager.GetTrader(traderID); err == nil {
			observed, observedHash = instance.LastPromptObservation()
		}
	}
	if observed <= 0 && s.store != nil {
		if row, err := s.store.Trader().GetByID(traderID); err == nil && row != nil {
			observed, observedHash = row.LastPromptInputTokens, row.LastPromptConfigHash
		}
	}
	return &live, observed, observedHash
}

// strategyTokenBlocker returns the shared start-gate reason. Kept as a small
// wrapper for existing callers/tests; REST and Agent both use
// kernel.CheckStrategyTokenGate so their decisions cannot drift.
func strategyTokenBlocker(fullCfg *store.TraderFullConfig) (string, bool) {
	result := kernel.CheckStrategyTokenGate(fullCfg)
	return result.Reason, result.Blocked
}

// writeTraderTokenGateError returns the shared, structured start gate
// rejection: user-facing reason plus the resolved model/window/estimate/budget.
func writeTraderTokenGateError(c *gin.Context, gate kernel.StrategyTokenGateResult, traderName string) {
	c.JSON(http.StatusBadRequest, gin.H{
		"error":        formatTraderStartError(gate.Reason, "请降低 K 线根数、币种数量或时间周期，或在模型配置中提高上下文窗口后再启动"),
		"error_key":    "trader.start.token_over_limit",
		"error_params": mapStringPairs("trader_name", traderName),
		"token_gate":   gate,
	})
}

// writeTraderUpdateTokenGateError is the update-specific variant: the same
// structured token_gate payload but an update error key/wording and an
// instruction that does not tell the user to press "start" (B3-3).
func writeTraderUpdateTokenGateError(c *gin.Context, gate kernel.StrategyTokenGateResult, traderName string) {
	c.JSON(http.StatusBadRequest, gin.H{
		"error":        formatTraderUpdateError(gate.Reason, "请降低 K 线根数、币种数量或时间周期，或在模型配置中提高上下文窗口后重试"),
		"error_key":    "trader.update.token_over_limit",
		"error_params": mapStringPairs("trader_name", traderName),
		"token_gate":   gate,
	})
}

// handleCreateTrader Create new AI trader
func (s *Server) handleCreateTrader(c *gin.Context) {
	userID := c.GetString("user_id")
	var req CreateTraderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		SafeBadRequestWithDetails(c, traderCreationRequestError("提交的信息不完整，或者格式不正确"), "trader.create.invalid_request", nil)
		return
	}

	// Validate leverage values against the same limits exposed by manual user config.
	if errMsg, errCode := validateTraderLeverageRange(req.BTCETHLeverage, req.AltcoinLeverage); errMsg != "" {
		SafeBadRequestWithDetails(c, errMsg, errCode, nil)
		return
	}

	// Validate trading symbol format. Only standard crypto USDT perpetual pairs are supported.
	if req.TradingSymbols != "" {
		symbols := strings.Split(req.TradingSymbols, ",")
		for _, symbol := range symbols {
			symbol = strings.TrimSpace(symbol)
			if !isSupportedTraderSymbol(symbol) {
				SafeBadRequestWithDetails(c, traderCreationRequestError(
					fmt.Sprintf("交易对 %s 的格式不正确，目前只支持 USDT 合约（如 BTCUSDT）", symbol),
				), "trader.create.invalid_symbol", mapStringPairs("symbol", symbol))
				return
			}
		}
	}

	model, err := s.store.AIModel().Get(userID, req.AIModelID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			SafeBadRequestWithDetails(c, formatTraderCreationError("还没有找到你选择的 AI 模型", "请前往「设置 > 模型配置」先添加并启用一个可用模型，再回来创建机器人"), "trader.create.model_not_found", nil)
			return
		}
		SafeError(c, http.StatusInternalServerError,
			formatTraderCreationError("暂时无法读取你的 AI 模型配置", "请稍后重试；如果问题持续，再检查本地服务是否正常"),
			err,
		)
		return
	}
	if !model.Enabled {
		SafeBadRequestWithDetails(c, formatTraderCreationError(
			fmt.Sprintf("AI 模型「%s」目前还没有启用", model.Name),
			"请前往「设置 > 模型配置」启用它后，再重新创建机器人",
		), "trader.create.model_disabled", mapStringPairs("model_name", model.Name))
		return
	}
	if model.APIKey == "" {
		SafeBadRequestWithDetails(c, formatTraderCreationError(
			fmt.Sprintf("AI 模型「%s」缺少 API Key 或支付凭证", model.Name),
			"请前往「设置 > 模型配置」补全模型凭证后，再重新创建机器人",
		), "trader.create.model_missing_credentials", mapStringPairs("model_name", model.Name))
		return
	}

	if req.StrategyID == "" {
		SafeBadRequestWithDetails(c, formatTraderCreationError("你还没有选择交易策略", "请先选择一个策略，再继续创建机器人"), "trader.create.strategy_required", nil)
		return
	}

	if req.StrategyID != "" {
		_, err = s.store.Strategy().Get(userID, req.StrategyID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				SafeBadRequestWithDetails(c, formatTraderCreationError("你选择的策略不存在，或者已经被删除了", "请重新选择一个可用策略后，再继续创建机器人"), "trader.create.strategy_not_found", nil)
				return
			}
			SafeError(c, http.StatusInternalServerError,
				formatTraderCreationError("暂时无法读取你选择的策略配置", "请稍后重试；如果问题持续，再检查本地服务是否正常"),
				err,
			)
			return
		}
	}

	// Generate trader ID (use short UUID prefix for readability)
	exchangeIDShort := req.ExchangeID
	if len(exchangeIDShort) > 8 {
		exchangeIDShort = exchangeIDShort[:8]
	}
	traderID := fmt.Sprintf("%s_%s_%s", exchangeIDShort, req.AIModelID, uuid.NewString())

	// Set default values
	isCrossMargin := true // Default to cross margin mode
	if req.IsCrossMargin != nil {
		isCrossMargin = *req.IsCrossMargin
	}

	// Set leverage default values
	btcEthLeverage := 10 // Default value
	altcoinLeverage := 5 // Default value
	if req.BTCETHLeverage > 0 {
		btcEthLeverage = req.BTCETHLeverage
	}
	if req.AltcoinLeverage > 0 {
		altcoinLeverage = req.AltcoinLeverage
	}

	// Set system prompt template default value
	systemPromptTemplate := "default"
	if req.SystemPromptTemplate != "" {
		systemPromptTemplate = req.SystemPromptTemplate
	}

	// Set scan interval default value
	scanIntervalMinutes := req.ScanIntervalMinutes
	if scanIntervalMinutes < minScanIntervalMinutes {
		scanIntervalMinutes = minScanIntervalMinutes // Manual range is 3-60 minutes
	}
	if scanIntervalMinutes > maxScanIntervalMinutes {
		scanIntervalMinutes = maxScanIntervalMinutes
	}

	// The initial balance is the account principal at creation. A failed reading does not block
	// creation: the trader is stored with 0 and the value is rebuilt from the principal on load
	initialBalance := 0.0
	exchanges, err := s.store.Exchange().List(userID)
	if err != nil {
		SafeError(c, http.StatusInternalServerError,
			formatTraderCreationError("暂时无法读取你的交易所配置", "请稍后重试；如果问题持续，再检查本地服务是否正常"),
			err,
		)
		return
	}

	// Find matching exchange configuration
	var exchangeCfg *store.Exchange
	for _, ex := range exchanges {
		if ex.ID == req.ExchangeID {
			exchangeCfg = ex
			break
		}
	}

	if exchangeMsg, exchangeErrorKey, exchangeErrorParams := validateExchangeForTraderCreation(exchangeCfg); exchangeMsg != "" {
		SafeBadRequestWithDetails(c, exchangeMsg, exchangeErrorKey, exchangeErrorParams)
		return
	}

	identityWarning := ""
	{
		tempTrader, createErr := buildExchangeProbeTrader(exchangeCfg, userID)
		if createErr != nil {
			SafeBadRequestWithDetails(c, formatTraderCreationError(
				fmt.Sprintf("交易所账户「%s」没有通过初始化校验，原因是：%s", exchangeDisplayName(exchangeCfg), humanizeTraderSetupReason(SanitizeError(createErr, "配置校验未通过"))),
				"请前往「设置 > 交易所配置」检查这个账户的密钥、地址和账户信息是否填写正确",
			), "trader.create.exchange_probe_failed", traderSetupReasonParams(createErr, "配置校验未通过",
				"exchange_name", exchangeDisplayName(exchangeCfg),
			))
			return
		} else if tempTrader != nil {
			principal, balanceErr := types.ReadInitialBalance(tempTrader)
			if balanceErr != nil {
				// 读不到账户读数，或账户本金不为正：创建照常进行，初始余额留 0，加载时以当前本金重建
				logger.Infof("⚠️ No valid initial balance for trader %s, it will be rebuilt from the account principal on load: %v",
					traderID, balanceErr)
			} else {
				initialBalance = principal
				logger.Infof("✓ Initial balance of trader %s recorded from the account principal: %.2f %s",
					traderID, principal, accountAssetForExchange(exchangeCfg.ExchangeType))
			}
			identityWarning = s.bindIdentity(c, exchangeCfg, tempTrader)
		}
	}

	// Create trader configuration (database entity)
	logger.Infof("🔧 DEBUG: Starting to create trader config, ID=%s, Name=%s, AIModel=%s, Exchange=%s, StrategyID=%s", traderID, req.Name, req.AIModelID, req.ExchangeID, req.StrategyID)
	traderRecord := &store.Trader{
		ID:                   traderID,
		UserID:               userID,
		Name:                 req.Name,
		AIModelID:            req.AIModelID,
		ExchangeID:           req.ExchangeID,
		StrategyID:           req.StrategyID, // Associated strategy ID (new version)
		InitialBalance:       initialBalance,
		BTCETHLeverage:       btcEthLeverage,
		AltcoinLeverage:      altcoinLeverage,
		TradingSymbols:       req.TradingSymbols,
		CustomPrompt:         req.CustomPrompt,
		OverrideBasePrompt:   req.OverrideBasePrompt,
		SystemPromptTemplate: systemPromptTemplate,
		IsCrossMargin:        isCrossMargin,
		ShowInCompetition:    true,
		ScanIntervalMinutes:  scanIntervalMinutes,
		DesiredState:         store.TraderDesiredStopped,
		RuntimeStatus:        store.TraderRuntimeStopped,
	}

	// Save to database
	logger.Infof("🔧 DEBUG: Preparing to call CreateTrader")
	err = s.store.Trader().Create(traderRecord)
	if err != nil {
		logger.Infof("❌ Failed to create trader: %v", err)
		publicMsg := SanitizeError(err, formatTraderCreationError("机器人配置没有保存成功", "请检查名称、模型、策略和交易所配置后，再试一次"))
		statusCode := http.StatusBadRequest
		if publicMsg == formatTraderCreationError("机器人配置没有保存成功", "请检查名称、模型、策略和交易所配置后，再试一次") {
			statusCode = http.StatusInternalServerError
		}
		SafeError(c, statusCode, publicMsg, err)
		return
	}
	logger.Infof("🔧 DEBUG: CreateTrader succeeded")

	// Immediately load new trader into TraderManager
	logger.Infof("🔧 DEBUG: Preparing to call LoadUserTraders")
	startupWarning := ""
	err = s.traderManager.LoadUserTradersFromStore(s.store, userID)
	if err != nil {
		logger.Infof("⚠️ Failed to load user traders into memory: %v", err)
		startupWarning = describeTraderCreationWarning(req.Name, err)
	}
	logger.Infof("🔧 DEBUG: LoadUserTraders completed")
	if identityWarning != "" {
		startupWarning = identityWarning
	}

	if startupWarning == "" {
		if loadErr := s.traderManager.GetLoadError(traderID); loadErr != nil {
			logger.Infof("⚠️ Trader %s failed to load after creation: %v", traderID, loadErr)
			startupWarning = describeTraderCreationWarning(req.Name, loadErr)
		}
	}

	if startupWarning == "" {
		if _, getErr := s.traderManager.GetTrader(traderID); getErr != nil {
			logger.Infof("⚠️ Trader %s not found in memory after creation: %v", traderID, getErr)
			startupWarning = describeTraderCreationWarning(req.Name, getErr)
		}
	}

	logger.Infof("✓ Trader created successfully: %s (model: %s, exchange: %s)", req.Name, req.AIModelID, req.ExchangeID)

	created := gin.H{
		"trader_id":       traderID,
		"trader_name":     req.Name,
		"ai_model":        req.AIModelID,
		"is_running":      false,
		"startup_warning": startupWarning,
	}
	addTraderRuntimeState(created, traderRecord)
	c.JSON(http.StatusCreated, created)
}

// handleUpdateTrader Update trader configuration
func (s *Server) handleUpdateTrader(c *gin.Context) {
	userID := c.GetString("user_id")
	traderID := c.Param("id")

	var req UpdateTraderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		SafeBadRequest(c, "Invalid request parameters")
		return
	}

	// Check if trader exists and belongs to current user
	traders, err := s.store.Trader().List(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get trader list"})
		return
	}

	var existingTrader *store.Trader
	for _, t := range traders {
		if t.ID == traderID {
			existingTrader = t
			break
		}
	}

	if existingTrader == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist"})
		return
	}

	if errMsg, errCode := validateTraderLeverageRange(req.BTCETHLeverage, req.AltcoinLeverage); errMsg != "" {
		SafeBadRequestWithDetails(c, errMsg, errCode, nil)
		return
	}

	// Set default values
	isCrossMargin := existingTrader.IsCrossMargin // Keep original value
	if req.IsCrossMargin != nil {
		isCrossMargin = *req.IsCrossMargin
	}

	// Set leverage default values
	btcEthLeverage := req.BTCETHLeverage
	altcoinLeverage := req.AltcoinLeverage
	if btcEthLeverage <= 0 {
		btcEthLeverage = existingTrader.BTCETHLeverage // Keep original value
	}
	if altcoinLeverage <= 0 {
		altcoinLeverage = existingTrader.AltcoinLeverage // Keep original value
	}

	// Set scan interval, allow updates
	scanIntervalMinutes := req.ScanIntervalMinutes
	logger.Infof("📊 Update trader scan_interval: req=%d, existing=%d", req.ScanIntervalMinutes, existingTrader.ScanIntervalMinutes)
	if scanIntervalMinutes <= 0 {
		scanIntervalMinutes = existingTrader.ScanIntervalMinutes // Keep original value
	} else if scanIntervalMinutes < minScanIntervalMinutes {
		scanIntervalMinutes = minScanIntervalMinutes
	} else if scanIntervalMinutes > maxScanIntervalMinutes {
		scanIntervalMinutes = maxScanIntervalMinutes
	}
	logger.Infof("📊 Final scan_interval_minutes: %d", scanIntervalMinutes)

	// Set system prompt template
	systemPromptTemplate := req.SystemPromptTemplate
	if systemPromptTemplate == "" {
		systemPromptTemplate = existingTrader.SystemPromptTemplate // Keep original value
	}

	// Handle strategy ID (if not provided, keep original value)
	strategyID := req.StrategyID
	if strategyID == "" {
		strategyID = existingTrader.StrategyID
	}

	// B3-6: legacy rows may store a provider slug in ai_model_id. Resolve it to
	// the exact model id for the gate and persist the exact id, so a
	// strategy-only edit is not rejected and the row heals on the next save.
	if resolved, resolveErr := s.store.AIModel().ResolveByIDOrProvider(userID, req.AIModelID); resolveErr == nil {
		if resolved != nil {
			req.AIModelID = resolved.ID
		}
	} else if strings.TrimSpace(req.AIModelID) != "" {
		SafeBadRequestWithDetails(c,
			formatTraderUpdateError(fmt.Sprintf("无法解析模型绑定「%s」：%v", req.AIModelID, resolveErr), "请选择模型列表中的精确模型后重试"),
			"trader.update.invalid_binding",
			mapStringPairs("trader_name", existingTrader.Name),
		)
		return
	}

	// A binding change must pass the same token gate as start before anything is
	// written. A blocked update keeps the old binding and the old running state.
	if req.AIModelID != existingTrader.AIModelID || strategyID != existingTrader.StrategyID {
		prospective, err := s.store.Trader().GetFullConfigWithBindings(userID, traderID, req.AIModelID, strategyID, req.ExchangeID)
		if err != nil {
			SafeBadRequestWithDetails(c,
				formatTraderUpdateError(fmt.Sprintf("无法读取新的模型/策略绑定：%v", err), "请检查模型、策略和交易所配置后重试"),
				"trader.update.invalid_binding",
				mapStringPairs("trader_name", existingTrader.Name),
			)
			return
		}
		if prospective.AIModel != nil && !prospective.AIModel.Enabled {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":        formatTraderUpdateError(fmt.Sprintf("AI 模型「%s」目前还没有启用", prospective.AIModel.Name), "请先启用该模型，或改绑已启用的模型"),
				"error_key":    "trader.update.model_disabled",
				"error_params": mapStringPairs("trader_name", existingTrader.Name, "model_name", prospective.AIModel.Name),
			})
			return
		}
		live, observed, observedHash := s.traderLivePromptContext(userID, traderID)
		if gate := kernel.CheckStrategyTokenGateWithContext(prospective, live, observed, observedHash); gate.Blocked {
			writeTraderUpdateTokenGateError(c, gate, existingTrader.Name)
			return
		}
	}

	exchangeChanged := req.ExchangeID != "" && req.ExchangeID != existingTrader.ExchangeID
	identityWarning := ""
	oldAccountKey := ""
	if exchangeChanged {
		// AC-13: the original autonomous run must be stopped and its
		// responsibilities settled before the account changes.
		if existingTrader.DesiredState == store.TraderDesiredRunning {
			c.JSON(http.StatusConflict, gin.H{
				"error":     "Stop the trader before rebinding it to another exchange account",
				"code":      "REBIND_REQUIRES_STOP",
				"error_key": "REBIND_REQUIRES_STOP",
			})
			return
		}
		targetEx, targetErr := s.store.Exchange().GetByID(userID, req.ExchangeID)
		if errors.Is(targetErr, gorm.ErrRecordNotFound) || (targetErr == nil && targetEx == nil) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Exchange does not exist or no access permission"})
			return
		}
		if targetErr != nil {
			SafeInternalError(c, "Read target exchange", targetErr)
			return
		}
		if oldEx, oldErr := s.store.Exchange().GetByID(userID, existingTrader.ExchangeID); oldErr == nil && oldEx != nil {
			oldAccountKey = oldEx.AccountKey
		} else if oldErr != nil && !errors.Is(oldErr, gorm.ErrRecordNotFound) {
			SafeInternalError(c, "Read current exchange", oldErr)
			return
		}
		report, reportErr := s.store.Trader().Responsibilities(traderID, s.stopPendingMarkCount(userID, traderID, oldAccountKey))
		if reportErr != nil {
			SafeInternalError(c, "Read trader responsibilities", reportErr)
			return
		}
		if report.Blocking() {
			c.JSON(http.StatusConflict, gin.H{
				"error":            "The trader still holds responsibilities on its current account; they cannot be preserved across a rebind",
				"code":             "RESPONSIBILITY_PENDING",
				"error_key":        "RESPONSIBILITY_PENDING",
				"blocking":         report.Reasons(),
				"responsibilities": report,
			})
			return
		}
		if adapter, buildErr := buildExchangeProbeTrader(targetEx, userID); buildErr == nil {
			identityWarning = s.bindIdentity(c, targetEx, adapter)
		}
	}
	if req.InitialBalance < 0 {
		SafeBadRequest(c, "initial_balance must be greater than 0")
		return
	}
	// An initial balance in the request only counts as given when it is a new value. A caller may
	// send the stored value back unchanged, and the initial balance recorded for the previous
	// exchange must not be carried over to the new one: it is reset and rebuilt from the new
	// account's principal on load.
	initialBalanceGiven := req.InitialBalance > 0 && req.InitialBalance != existingTrader.InitialBalance
	resetInitialBalance := exchangeChanged && !initialBalanceGiven

	initialBalance := existingTrader.InitialBalance
	if req.InitialBalance > 0 {
		initialBalance = req.InitialBalance
	}
	if resetInitialBalance {
		initialBalance = 0
	}

	// Update trader configuration
	traderRecord := &store.Trader{
		ID:                   traderID,
		UserID:               userID,
		Name:                 req.Name,
		AIModelID:            req.AIModelID,
		ExchangeID:           req.ExchangeID,
		StrategyID:           strategyID, // Associated strategy ID
		InitialBalance:       initialBalance,
		BTCETHLeverage:       btcEthLeverage,
		AltcoinLeverage:      altcoinLeverage,
		TradingSymbols:       req.TradingSymbols,
		CustomPrompt:         req.CustomPrompt,
		OverrideBasePrompt:   req.OverrideBasePrompt,
		SystemPromptTemplate: systemPromptTemplate,
		IsCrossMargin:        isCrossMargin,
		ShowInCompetition:    existingTrader.ShowInCompetition,
		ScanIntervalMinutes:  scanIntervalMinutes,
	}

	// Update database
	logger.Infof("🔄 Updating trader: ID=%s, Name=%s, AIModelID=%s, StrategyID=%s, ScanInterval=%d min",
		traderRecord.ID, traderRecord.Name, traderRecord.AIModelID, traderRecord.StrategyID, scanIntervalMinutes)
	if exchangeChanged {
		newEx, newErr := s.store.Exchange().GetByID(userID, req.ExchangeID)
		if errors.Is(newErr, gorm.ErrRecordNotFound) || (newErr == nil && newEx == nil) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Exchange does not exist or no access permission"})
			return
		}
		if newErr != nil {
			SafeInternalError(c, "Read target exchange", newErr)
			return
		}
		if resetInitialBalance {
			logger.Infof("🔄 Exchange changed for trader %s, resetting stale initial_balance to 0", traderID)
		}
		// AC-13/L7b: the account change and balance reset commit as one
		// boundary so the balance difference never counts as profit.
		err = s.store.Trader().UpdateWithSegment(traderRecord, &store.TraderAccountSegment{
			UserID: userID, TraderID: traderID,
			FromAccountKey: oldAccountKey, ToAccountKey: newEx.AccountKey,
			FromExchangeID: existingTrader.ExchangeID, ToExchangeID: req.ExchangeID,
			InitialBalanceReset: resetInitialBalance,
		})
	} else {
		err = s.store.Trader().Update(traderRecord)
	}
	if err != nil {
		if errors.Is(err, store.ErrTraderRunning) {
			c.JSON(http.StatusConflict, gin.H{
				"error":     "Stop the trader before rebinding it to another exchange account",
				"code":      "REBIND_REQUIRES_STOP",
				"error_key": "REBIND_REQUIRES_STOP",
			})
			return
		}
		SafeInternalError(c, "Failed to update trader", err)
		return
	}

	// Remove old trader from memory first (this also stops if running)
	s.traderManager.RemoveTrader(traderID)

	// Reload traders into memory with fresh config. The manager's auto-start
	// gate is the only restart authority: a trader whose new/current config is
	// blocked is persisted as stopped and must not be Run() from this handler
	// (A3-02). An explicit Run here would bypass the gate and leave memory
	// running while the DB says stopped.
	err = s.traderManager.LoadUserTradersFromStore(s.store, userID)
	if err != nil {
		logger.Infof("⚠️ Failed to reload user traders into memory: %v", err)
		if existingTrader.DesiredState == store.TraderDesiredRunning {
			_ = s.store.Trader().MarkStopped(userID, traderID, store.TraderStopReasonRuntimeError+": reload_failed: "+err.Error())
		}
	}

	// Report the real persisted state instead of a stale pre-update flag.
	updatedTrader, stateErr := s.store.Trader().GetByID(traderID)
	if stateErr != nil {
		logger.Infof("⚠️ Failed to read trader state after update: %v", stateErr)
	}
	stateRow := updatedTrader
	if stateRow == nil {
		stateRow = existingTrader
	}
	isRunning := stateRow.Running()
	// A restricted or recovering row wants to run but is not running; only a
	// trader that actually ran can be reported as blocked by this update. The
	// reason comes from the state row, so a stale last_stop_reason is not shown.
	stopReason := stateRow.Reason
	if stopReason == "" {
		stopReason = stateRow.LastStopReason
	}
	startBlocked := existingTrader.Running() && !isRunning

	logger.Infof("✓ Trader updated successfully: %s (model: %s, exchange: %s, strategy: %s)",
		req.Name, req.AIModelID, req.ExchangeID, strategyID)

	response := gin.H{
		"trader_id":   traderID,
		"trader_name": req.Name,
		"ai_model":    req.AIModelID,
		"is_running":  isRunning,
		"message":     "Trader updated successfully",
	}
	if startBlocked {
		response["start_blocked"] = true
		response["last_stop_reason"] = stopReason
		response["warning"] = kernel.TraderStartBlockedWarning(requestLanguage(c), stopReason)
	} else if identityWarning != "" {
		response["warning"] = identityWarning
	}
	addTraderRuntimeState(response, stateRow)
	c.JSON(http.StatusOK, response)
}

// handleDeleteTrader Delete trader
func (s *Server) handleDeleteTrader(c *gin.Context) {
	userID := c.GetString("user_id")
	traderID := c.Param("id")
	row, err := s.store.Trader().GetByID(traderID)
	if err != nil || row == nil || row.UserID != userID {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist or no access permission"})
		return
	}
	// AC-10/AC-11/AC-12: ownership and responsibilities are checked inside the
	// transaction before the trader row or any snapshot is removed.
	accountKey := ""
	if ex, exErr := s.store.Exchange().GetByID(userID, row.ExchangeID); exErr == nil && ex != nil {
		accountKey = ex.AccountKey
	}
	report, err := s.store.Trader().DeleteTx(userID, traderID, s.stopPendingMarkCount(userID, traderID, accountKey))
	if err != nil {
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist or no access permission"})
		case errors.Is(err, store.ErrResponsibilityPending):
			c.JSON(http.StatusConflict, gin.H{
				"error":            "The trader still holds responsibilities that deleting it would drop",
				"code":             "RESPONSIBILITY_PENDING",
				"error_key":        "RESPONSIBILITY_PENDING",
				"blocking":         report.Reasons(),
				"responsibilities": report,
			})
		default:
			SafeInternalError(c, "Failed to delete trader", err)
		}
		return
	}
	// Remove trader from memory only after the delete committed.
	s.traderManager.RemoveTrader(traderID)
	logger.Infof("✓ Trader deleted: %s", traderID)
	c.JSON(http.StatusOK, gin.H{"message": "Trader deleted", "trader_id": traderID})
}

// stopPendingMarkCount counts this user's stop-pending marks for one trader on
// the shared execution volume. An unreadable mark counts as one (fail closed).
func (s *Server) stopPendingMarkCount(userID, traderID, accountKey string) int64 {
	if accountKey == "" {
		return 0
	}
	marks, err := store.ListStopPending(accountKey)
	if err != nil {
		return 1
	}
	var count int64
	for _, mark := range marks {
		if mark.UserID == userID && mark.TraderID == traderID {
			count++
		}
	}
	return count
}

// handleStartTrader Start trader
func (s *Server) handleStartTrader(c *gin.Context) {
	userID := c.GetString("user_id")
	traderID := c.Param("id")

	// Verify trader belongs to current user
	fullCfg, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist or no access permission"})
		return
	}
	traderName := traderID
	if fullCfg != nil && fullCfg.Trader != nil && fullCfg.Trader.Name != "" {
		traderName = fullCfg.Trader.Name
	}
	// The exchange check has to fire before a flagged-running trader is
	// restored, not only when the load fails.
	if fullCfg != nil && fullCfg.Exchange != nil && !fullCfg.Exchange.Enabled {
		SafeBadRequestWithDetails(c, formatTraderStartError(
			fmt.Sprintf("机器人「%s」关联的交易所账户「%s」目前还没有启用", traderName, exchangeDisplayName(fullCfg.Exchange)),
			"请前往「设置 > 交易所配置」启用它后，再重新点击启动",
		), "trader.start.exchange_disabled", mapStringPairs("trader_name", traderName, "exchange_name", exchangeDisplayName(fullCfg.Exchange)))
		return
	}

	live, observed, observedHash := s.traderLivePromptContext(userID, traderID)
	tokenGate := kernel.CheckStrategyTokenGateWithContext(fullCfg, live, observed, observedHash)
	if tokenGate.Blocked {
		writeTraderTokenGateError(c, tokenGate, traderName)
		return
	}

	// A start confirmation carries the snapshot the user reviewed. It is a
	// separate path from the legacy empty-body start, which never takes over a
	// position.
	var confirm startConfirmRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&confirm); err != nil {
			SafeBadRequest(c, "Invalid request parameters")
			return
		}
	}
	if confirm.ContextID != "" || confirm.Cancel || len(confirm.Decisions) > 0 {
		s.handleStartConfirmation(c, userID, traderID, traderName, fullCfg, confirm)
		return
	}

	// Check if trader exists in memory and if it's running
	existingTrader, _ := s.traderManager.GetTrader(traderID)
	if existingTrader != nil {
		status := existingTrader.GetStatus()
		if isRunning, ok := status["is_running"].(bool); ok && isRunning {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Trader is already running"})
			return
		}
		// Trader exists but is stopped - remove from memory to reload fresh config
		logger.Infof("🔄 Removing stopped trader %s from memory to reload config...", traderID)
		s.traderManager.RemoveTrader(traderID)
	}

	// An explicit start adopts the last saved strategy version; the load pins
	// it as the batch's immutable snapshot before anything runs.
	logger.Infof("🔄 Loading trader %s from database on the last saved strategy version...", traderID)
	trader, loadErr := s.traderManager.AdoptUserTraderFromStore(s.store, userID, traderID)
	if loadErr != nil {
		logger.Infof("❌ Failed to load user traders: %v", loadErr)
		SafeErrorWithDetails(c, http.StatusInternalServerError, describeTraderStartError(traderName, loadErr), "trader.start.load_failed", traderSetupReasonParams(loadErr, "", "trader_name", traderName), loadErr)
		return
	}
	if trader == nil {
		if fullCfg != nil && fullCfg.Trader != nil {
			// Check strategy
			if fullCfg.Strategy == nil {
				SafeBadRequestWithDetails(c, describeTraderStartError(traderName, fmt.Errorf("trader has no strategy configured")), "trader.start.strategy_missing", mapStringPairs("trader_name", traderName))
				return
			}
			// Check AI model
			if fullCfg.AIModel == nil {
				SafeBadRequestWithDetails(c, formatTraderStartError("这个机器人关联的 AI 模型不存在", "请前往「设置 > 模型配置」检查后，再重新点击启动"), "trader.start.model_not_found", mapStringPairs("trader_name", traderName))
				return
			}
			if !fullCfg.AIModel.Enabled {
				SafeBadRequestWithDetails(c, formatTraderStartError(
					fmt.Sprintf("机器人「%s」关联的 AI 模型「%s」目前还没有启用", traderName, fullCfg.AIModel.Name),
					"请前往「设置 > 模型配置」启用它后，再重新点击启动",
				), "trader.start.model_disabled", mapStringPairs("trader_name", traderName, "model_name", fullCfg.AIModel.Name))
				return
			}
			// Check exchange
			if fullCfg.Exchange == nil {
				SafeBadRequestWithDetails(c, formatTraderStartError("这个机器人关联的交易所账户不存在", "请前往「设置 > 交易所配置」检查后，再重新点击启动"), "trader.start.exchange_not_found", mapStringPairs("trader_name", traderName))
				return
			}
			if !fullCfg.Exchange.Enabled {
				SafeBadRequestWithDetails(c, formatTraderStartError(
					fmt.Sprintf("机器人「%s」关联的交易所账户「%s」目前还没有启用", traderName, exchangeDisplayName(fullCfg.Exchange)),
					"请前往「设置 > 交易所配置」启用它后，再重新点击启动",
				), "trader.start.exchange_disabled", mapStringPairs("trader_name", traderName, "exchange_name", exchangeDisplayName(fullCfg.Exchange)))
				return
			}
		}
		// Check if there's a specific load error
		if loadErr := s.traderManager.GetLoadError(traderID); loadErr != nil {
			SafeBadRequestWithDetails(c, describeTraderStartError(traderName, loadErr), "trader.start.load_failed", traderSetupReasonParams(loadErr, "", "trader_name", traderName))
			return
		}
		SafeBadRequestWithDetails(c, describeTraderStartError(traderName, fmt.Errorf("trader %s is not loaded", traderID)), "trader.start.setup_invalid", mapStringPairs("trader_name", traderName))
		return
	}

	// The account's execution right is proven and taken before anything is
	// persisted or started: a busy, unprovable or position-holding account
	// leaves the trader stopped.
	authority, err := s.traderManager.AcquireExecutionIfFlat(c.Request.Context(), s.store, fullCfg.Trader, trader)
	if err != nil {
		s.writeExecutionError(c, traderName, err)
		return
	}

	// Persist the running state (and clear any previous stop reason, B3-4) on
	// the adopted version before launching the loop; if Run fails the goroutine
	// persists runtime_error instead of leaving a stale running batch (A3-06).
	if err := s.store.Trader().MarkStartedAdopted(userID, traderID, trader.AdoptedStrategy()); err != nil {
		// A start that never runs must not keep the account: hand the grant back.
		if revokeErr := s.traderManager.RevokeAuthority(authority, traderID, "start_persist_failed"); revokeErr != nil {
			logger.Infof("⚠️ Failed to revoke execution of trader %s: %v", traderID, revokeErr)
		}
		SafeInternalError(c, "Persist trader running status", err)
		return
	}
	if row, err := s.store.Trader().GetByID(traderID); err == nil && row != nil {
		trader.SetRunBatch(row.RunID)
	}
	s.startTrackedTrader(userID, traderID, trader, authority)

	logger.Infof("✓ Trader %s started", trader.GetName())
	response := gin.H{"message": "Trader started"}
	if len(tokenGate.Notices) > 0 {
		response["warnings"] = tokenGate.Notices
	}
	started := s.persistedTraderState(traderID, &store.Trader{
		DesiredState:  store.TraderDesiredRunning,
		RuntimeStatus: store.TraderRuntimeRunning,
		RunStrategyID: fullCfg.Trader.StrategyID,
	})
	addTraderRuntimeState(response, started)
	c.JSON(http.StatusOK, response)
}

var startedTradersRegistry = struct {
	sync.Mutex
	groups map[*Server]*sync.WaitGroup
}{groups: make(map[*Server]*sync.WaitGroup)}

func (s *Server) startTrackedTrader(userID, traderID string, tr *trader.AutoTrader, authority *store.ExecutionAuthority) {
	tr.PrepareStart()
	startedTradersRegistry.Lock()
	wg := startedTradersRegistry.groups[s]
	if wg == nil {
		wg = &sync.WaitGroup{}
		startedTradersRegistry.groups[s] = wg
	}
	wg.Add(1)
	startedTradersRegistry.Unlock()
	go func() {
		defer wg.Done()
		s.runStartedTrader(userID, traderID, tr, authority)
	}()
}

func waitStartedTraders(s *Server) {
	startedTradersRegistry.Lock()
	wg := startedTradersRegistry.groups[s]
	startedTradersRegistry.Unlock()
	if wg != nil {
		wg.Wait()
		startedTradersRegistry.Lock()
		if startedTradersRegistry.groups[s] == wg {
			delete(startedTradersRegistry.groups, s)
		}
		startedTradersRegistry.Unlock()
	}
}

// runStartedTrader executes a started trader and persists a stopped state if
// Run returns an error (for example a grid initialization failure). AI trading
// Run blocks until Stop and normally returns nil.
func (s *Server) runStartedTrader(userID, traderID string, trader *trader.AutoTrader, authority *store.ExecutionAuthority) {
	s.runStartedTraderFunc(userID, traderID, trader.GetName(), trader.Run)
	if err := s.traderManager.RevokeAuthority(authority, traderID, "run_exited"); err != nil {
		logger.Infof("⚠️ Failed to revoke execution of trader %s: %v", traderID, err)
	}
}

// runStartedTraderFunc is the testable core of runStartedTrader.
func (s *Server) runStartedTraderFunc(userID, traderID, traderName string, run func() error) {
	logger.Infof("▶️  Starting trader %s (%s)", traderID, traderName)
	if err := run(); err != nil {
		logger.Infof("❌ Trader %s runtime error: %v", traderName, err)
		if markErr := s.store.Trader().MarkStopped(userID, traderID, store.TraderStopReasonRuntimeError+": "+err.Error()); markErr != nil {
			logger.Infof("⚠️  Failed to persist runtime stop for trader %s: %v", traderID, markErr)
		}
	}
}

// ---------------------------------------------------------------------------
// Start context and per-position handover (ticket 10)
// ---------------------------------------------------------------------------

const (
	// startContextTTL is how long the reviewed start snapshot stays valid.
	startContextTTL = 60 * time.Second
	// handoverMarkMaxStalenessMs is the newest mark a handover may use.
	handoverMarkMaxStalenessMs = int64(30_000)
	// defaultNoTouchDuration is the timed no-touch a management request asks
	// for when it names no end.
	defaultNoTouchDuration = time.Hour
)

// Handover decisions a start confirmation may carry per lifecycle.
const (
	handoverTakeOver      = "take_over"
	handoverManualOnly    = "manual_only"
	handoverAddProtection = "add_protection"
	handoverClose         = "close"
	// handoverKeepRestriction is the implicit decision for a position whose
	// timed no-touch is still running: the reviewed restriction and its
	// deadline stand. It is never offered to a client, so only an explicit
	// choice can rewrite a restriction.
	handoverKeepRestriction = "keep_restriction"
)

type startContextProtection struct {
	Status                     string                  `json:"status"`
	StopLoss                   float64                 `json:"stop_loss"`
	TakeProfit                 float64                 `json:"take_profit"`
	CoverageValid              bool                    `json:"coverage_valid"`
	StopLossOrderID            string                  `json:"stop_loss_order_id,omitempty"`
	TakeProfitOrderID          string                  `json:"take_profit_order_id,omitempty"`
	Readable                   bool                    `json:"readable"`
	Reason                     string                  `json:"reason,omitempty"`
	PositionQuantity           float64                 `json:"position_quantity"`
	StopLossCoveredQuantity    float64                 `json:"stop_loss_covered_quantity"`
	TakeProfitCoveredQuantity  float64                 `json:"take_profit_covered_quantity"`
	ObservedStopLossPrice      float64                 `json:"observed_stop_loss_price"`
	ObservedTakeProfitPrice    float64                 `json:"observed_take_profit_price"`
	ObservedStopLossQuantity   float64                 `json:"observed_stop_loss_quantity"`
	ObservedTakeProfitQuantity float64                 `json:"observed_take_profit_quantity"`
	Issues                     []types.ProtectionIssue `json:"issues"`
}

type startContextOrder struct {
	OrderID           string  `json:"order_id"`
	Side              string  `json:"side"`
	Type              string  `json:"type"`
	Price             float64 `json:"price"`
	StopPrice         float64 `json:"stop_price"`
	Quantity          float64 `json:"quantity"`
	ReduceOnly        bool    `json:"reduce_only"`
	WorstCaseExposure float64 `json:"worst_case_exposure"`
}

type startContextPermissions struct {
	Visible bool `json:"visible"`
	Manage  bool `json:"manage"`
	AddRisk bool `json:"add_risk"`
}

type startContextRestriction struct {
	Type        string `json:"type"`
	Until       int64  `json:"until"`
	Active      bool   `json:"active"`
	RemainingMs int64  `json:"remaining_ms"`
}

type startContextHandover struct {
	Candidate bool     `json:"candidate"`
	Default   string   `json:"default"`
	Choices   []string `json:"choices"`
}

type startContextPosition struct {
	LifecycleID         string                  `json:"lifecycle_id"`
	Revision            int64                   `json:"revision"`
	Symbol              string                  `json:"symbol"`
	Contract            string                  `json:"contract"`
	Side                string                  `json:"side"`
	Quantity            float64                 `json:"quantity"`
	EntryPrice          float64                 `json:"entry_price"`
	MarkPrice           float64                 `json:"mark_price"`
	MarkTime            int64                   `json:"mark_time"`
	Origin              string                  `json:"origin"`
	PredecessorTraderID string                  `json:"predecessor_trader_id,omitempty"`
	Protection          startContextProtection  `json:"protection"`
	PendingOrders       []startContextOrder     `json:"pending_orders"`
	Permissions         startContextPermissions `json:"permissions"`
	Restriction         startContextRestriction `json:"restriction"`
	Handover            startContextHandover    `json:"handover"`
	ExposureKnown       bool                    `json:"exposure_known"`
	ConflictPending     bool                    `json:"conflict_pending"`
	WorstCaseExposure   float64                 `json:"worst_case_exposure"`

	accountKey string
	startAt    int64
}

type startContextRisk struct {
	ExposureKnown            bool               `json:"exposure_known"`
	AddRiskAllowed           bool               `json:"add_risk_allowed"`
	BlockedReason            string             `json:"blocked_reason,omitempty"`
	PositionNotional         float64            `json:"position_notional"`
	PendingWorstCaseNotional float64            `json:"pending_worst_case_notional"`
	TotalNotional            float64            `json:"total_notional"`
	BySymbol                 map[string]float64 `json:"by_symbol"`
}

type startContextSnapshot struct {
	ContextID       string
	RequestID       string
	UserID          string
	TraderID        string
	StrategyID      string
	StrategyVersion int64
	AccountKey      string
	CreatedAt       time.Time
	Positions       []startContextPosition
	Risk            startContextRisk
}

type startConfirmDecision struct {
	LifecycleID string  `json:"lifecycle_id"`
	Choice      string  `json:"choice"`
	StopLoss    float64 `json:"stop_loss"`
	TakeProfit  float64 `json:"take_profit"`
}

type startConfirmRequest struct {
	RequestID string                 `json:"request_id"`
	ContextID string                 `json:"context_id"`
	Cancel    bool                   `json:"cancel"`
	Decisions []startConfirmDecision `json:"decisions"`
}

type startConfirmOutcome struct {
	TakenOver     []string `json:"taken_over"`
	ManualOnly    []string `json:"manual_only"`
	AddProtection []string `json:"add_protection"`
	Close         []string `json:"close"`
	Unattributed  []string `json:"unattributed"`
	Protections   []string `json:"protection_results"`
	CloseResults  []string `json:"close_results"`
}

type startConfirmResult struct {
	Status int
	Body   gin.H
	At     time.Time
}

var startContextCache = struct {
	sync.Mutex
	contexts map[string]*startContextSnapshot
	results  map[string]startConfirmResult
}{
	contexts: make(map[string]*startContextSnapshot),
	results:  make(map[string]startConfirmResult),
}

func putStartContext(snapshot *startContextSnapshot) {
	startContextCache.Lock()
	defer startContextCache.Unlock()
	for id, item := range startContextCache.contexts {
		if time.Since(item.CreatedAt) > 10*startContextTTL {
			delete(startContextCache.contexts, id)
		}
	}
	for id, item := range startContextCache.results {
		if time.Since(item.At) > 10*startContextTTL {
			delete(startContextCache.results, id)
		}
	}
	startContextCache.contexts[snapshot.ContextID] = snapshot
}

func getStartContext(contextID string) (*startContextSnapshot, bool) {
	startContextCache.Lock()
	defer startContextCache.Unlock()
	snapshot, ok := startContextCache.contexts[contextID]
	return snapshot, ok
}

func startConfirmResultKey(userID, traderID, requestID string) string {
	return userID + ":" + traderID + ":" + requestID
}

func getStartConfirmResult(userID, traderID, requestID string) (startConfirmResult, bool) {
	startContextCache.Lock()
	defer startContextCache.Unlock()
	result, ok := startContextCache.results[startConfirmResultKey(userID, traderID, requestID)]
	return result, ok
}

func putStartConfirmResult(userID, traderID, requestID string, result startConfirmResult) {
	startContextCache.Lock()
	defer startContextCache.Unlock()
	startContextCache.results[startConfirmResultKey(userID, traderID, requestID)] = result
}

// resetStartContextCache clears the in-memory start snapshots. Tests use it to
// keep contexts from leaking between cases.
func resetStartContextCache() {
	startContextCache.Lock()
	defer startContextCache.Unlock()
	startContextCache.contexts = make(map[string]*startContextSnapshot)
	startContextCache.results = make(map[string]startConfirmResult)
}

// handoverPositionRead is one exchange position with its protection and open
// orders, read for the start context or a confirmation.
type handoverPositionRead struct {
	Symbol        string
	Side          string
	Quantity      float64
	EntryPrice    float64
	MarkPrice     float64
	MarkTime      int64
	OpenTimeMs    int64
	Protection    types.PositionProtection
	ProtectionErr error
	Pending       []types.OpenOrder
	PendingErr    error
}

func (r handoverPositionRead) key() string {
	return store.PositionLifecycleKey(r.Symbol, r.Side)
}

func readHandoverPositions(adapter trader.Trader, nowMs int64) ([]handoverPositionRead, error) {
	positions, err := adapter.GetPositions()
	if err != nil {
		return nil, fmt.Errorf("positions unreadable: %w", err)
	}
	reads := make([]handoverPositionRead, 0, len(positions))
	for _, pos := range positions {
		symbol, _ := pos["symbol"].(string)
		side, _ := pos["side"].(string)
		quantity, _ := pos["positionAmt"].(float64)
		if quantity < 0 {
			quantity = -quantity
		}
		if quantity == 0 {
			continue
		}
		entryPrice, _ := pos["entryPrice"].(float64)
		markPrice, markTime := handoverMarkOf(pos, nowMs)
		read := handoverPositionRead{
			Symbol: symbol, Side: side, Quantity: quantity,
			EntryPrice: entryPrice, MarkPrice: markPrice, MarkTime: markTime,
			OpenTimeMs: posOpenTimeMsOf(pos),
		}
		if manager, ok := adapter.(types.ProtectiveOrderManager); ok {
			read.Protection, read.ProtectionErr = manager.PositionProtection(symbol, side)
		}
		pending, pendingErr := adapter.GetOpenOrders(symbol)
		// Trigger orders are the protection view, not pending risk: only
		// ordinary orders can add exposure.
		for _, order := range pending {
			if order.PositionSide != "" || order.Type == "STOP_MARKET" || order.Type == "TAKE_PROFIT_MARKET" {
				continue
			}
			read.Pending = append(read.Pending, order)
		}
		read.PendingErr = pendingErr
		reads = append(reads, read)
	}
	return reads, nil
}

// handoverMarkOf returns a position's mark and the time it was observed. An
// adapter that reports no mark time was read at nowMs.
func handoverMarkOf(pos map[string]interface{}, nowMs int64) (float64, int64) {
	markPrice, _ := pos["markPrice"].(float64)
	markTime := nowMs
	switch value := pos["markTime"].(type) {
	case int64:
		markTime = value
	case float64:
		markTime = int64(value)
	}
	return markPrice, markTime
}

func posOpenTimeMsOf(pos map[string]interface{}) int64 {
	var ms int64
	switch v := pos["openTime"].(type) {
	case int64:
		ms = v
	case float64:
		ms = int64(v)
	case int:
		ms = int64(v)
	}
	if ms > 0 {
		return ms
	}
	return 0
}

func recordEntryOf(record *store.TraderPosition) int64 {
	if record == nil {
		return 0
	}
	return record.EntryTime
}

func findOpenTraderPositionRecord(records []*store.TraderPosition, contract, side string) *store.TraderPosition {
	for _, candidate := range records {
		if candidate != nil && candidate.Status == store.PositionStatusOpen &&
			canonical.Symbol(candidate.Symbol) == contract && canonical.Side(candidate.Side) == side {
			return candidate
		}
	}
	return nil
}

// unobservedPositionStartAt seeds the same lifecycle start for pure start-context
// reads and close observation. The fallback stays within 1..10^12 ms so
// observePosition never clamps it to the current clock.
func unobservedPositionStartAt(recordEntryTimeMs, posOpenTimeMs int64, entryPrice float64) int64 {
	if posOpenTimeMs > 0 {
		return posOpenTimeMs
	}
	if recordEntryTimeMs > 0 {
		return recordEntryTimeMs
	}
	return 1 + int64(math.Float64bits(entryPrice)%1_000_000_000_000)
}

// readHandoverMark returns the mark of one open position as read now, for a
// handover that happens after the reviewed snapshot.
func readHandoverMark(adapter trader.Trader, position startContextPosition, nowMs int64) (float64, int64, float64, error) {
	positions, err := adapter.GetPositions()
	if err != nil {
		return 0, 0, 0, fmt.Errorf("positions unreadable: %w", err)
	}
	key := store.PositionLifecycleKey(position.Contract, position.Side)
	for _, pos := range positions {
		symbol, _ := pos["symbol"].(string)
		side, _ := pos["side"].(string)
		quantity, _ := pos["positionAmt"].(float64)
		if quantity != 0 && store.PositionLifecycleKey(symbol, side) == key {
			markPrice, markTime := handoverMarkOf(pos, nowMs)
			if quantity < 0 {
				quantity = -quantity
			}
			return markPrice, markTime, quantity, nil
		}
	}
	return 0, 0, 0, fmt.Errorf("position %s %s is no longer open", position.Side, position.Contract)
}

func indexHandoverReads(reads []handoverPositionRead) map[string]handoverPositionRead {
	index := make(map[string]handoverPositionRead, len(reads))
	for _, read := range reads {
		index[read.key()] = read
	}
	return index
}

// hasSufficientStop reports whether a position carries a verified stop that
// covers it. A take-profit alone is not protection.
func hasSufficientStop(read handoverPositionRead) bool {
	if read.ProtectionErr != nil {
		return false
	}
	return stopCoversPosition(read.Protection)
}

// stopCoversPosition reports whether the verified stop covers the whole
// position. A take-profit is optional; a stop that only covers part of the
// quantity is not sufficient.
func stopCoversPosition(protection types.PositionProtection) bool {
	if protection.StopLoss <= 0 {
		return false
	}
	return protection.CoverageValid ||
		protection.PositionQuantity <= 0 ||
		protection.StopLossCoveredQuantity+1e-9 >= protection.PositionQuantity
}

func orderWorstCaseExposure(order types.OpenOrder, markPrice float64) (float64, bool) {
	if order.PositionSide != "" || order.Type == "STOP_MARKET" || order.Type == "TAKE_PROFIT_MARKET" {
		return 0, true
	}
	price := order.Price
	if price <= 0 {
		price = markPrice
	}
	if price <= 0 || order.Quantity < 0 {
		return 0, false
	}
	return order.Quantity * price, true
}

func strategyAllowsNewRisk(config *store.StrategyConfig, contract string) bool {
	if config == nil {
		return false
	}
	coins := config.CoinSource.StaticCoins
	if len(coins) == 0 {
		return true
	}
	symbol := canonical.Symbol(contract)
	for _, coin := range coins {
		if canonical.Symbol(coin) == symbol {
			return true
		}
	}
	return false
}

func protectionView(read handoverPositionRead) startContextProtection {
	view := startContextProtection{Readable: read.ProtectionErr == nil, Issues: []types.ProtectionIssue{}}
	if read.ProtectionErr != nil {
		view.Status = string(types.ProtectionStatusUnreadable)
		view.Reason = read.ProtectionErr.Error()
		return view
	}
	protection := read.Protection
	view.StopLoss = protection.StopLoss
	view.TakeProfit = protection.TakeProfit
	view.CoverageValid = protection.CoverageValid
	view.StopLossOrderID = protection.StopLossOrderID
	view.TakeProfitOrderID = protection.TakeProfitOrderID
	view.Status = string(protection.Status)
	if view.Status == "" {
		view.Status = string(types.EvaluateProtectionStatus(protection.StopLoss > 0, protection.TakeProfit > 0))
	}
	if !protection.CoverageValid {
		view.Reason = protection.Reason
	}
	view.PositionQuantity = protection.PositionQuantity
	if view.PositionQuantity <= 0 {
		view.PositionQuantity = read.Quantity
	}
	view.StopLossCoveredQuantity = protection.StopLossCoveredQuantity
	view.TakeProfitCoveredQuantity = protection.TakeProfitCoveredQuantity
	view.ObservedStopLossPrice = protection.ObservedStopLossPrice
	view.ObservedTakeProfitPrice = protection.ObservedTakeProfitPrice
	view.ObservedStopLossQuantity = protection.ObservedStopLossQuantity
	view.ObservedTakeProfitQuantity = protection.ObservedTakeProfitQuantity
	view.Issues = []types.ProtectionIssue{}
	if protection.Issues != nil {
		view.Issues = append(view.Issues, protection.Issues...)
	}
	return view
}

// handleStartContext returns everything the user reviews before a start or a
// rotation on an account that already holds positions.
func (s *Server) handleStartContext(c *gin.Context) {
	userID := c.GetString("user_id")
	traderID := c.Param("id")

	fullCfg, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist or no access permission"})
		return
	}
	if fullCfg.Exchange == nil || !fullCfg.Exchange.Enabled {
		SafeBadRequestWithDetails(c, "the exchange account is not configured or not enabled",
			"trader.start.exchange_disabled", nil)
		return
	}
	if fullCfg.Strategy == nil {
		SafeBadRequestWithDetails(c, "the trader has no strategy configured",
			"trader.start.strategy_missing", nil)
		return
	}
	adapter, err := buildExchangeProbeTrader(fullCfg.Exchange, userID)
	if err != nil {
		SafeInternalError(c, "Connect to exchange", err)
		return
	}
	accountKey, err := s.traderManager.VerifyAndBindAccount(c.Request.Context(), s.store, fullCfg.Exchange, adapter)
	if err != nil {
		s.writeExecutionError(c, traderID, err)
		return
	}
	if c.Query("purpose") == "start" {
		if envErr := manager.CheckEnvironmentAssignment(accountKey); envErr != nil {
			traderName := traderID
			if fullCfg.Trader != nil && fullCfg.Trader.Name != "" {
				traderName = fullCfg.Trader.Name
			}
			s.writeExecutionError(c, traderName, envErr)
			return
		}
	}
	snapshot, err := s.buildStartContext(userID, traderID, fullCfg, adapter, accountKey, time.Now().UTC())
	if err != nil {
		SafeInternalError(c, "Read the account before start", err)
		return
	}
	putStartContext(snapshot)
	c.JSON(http.StatusOK, s.startContextResponse(snapshot, fullCfg.Trader))
}

func (s *Server) startContextResponse(snapshot *startContextSnapshot, row *store.Trader) gin.H {
	positions := make([]startContextPosition, len(snapshot.Positions))
	copy(positions, snapshot.Positions)
	out := gin.H{
		"trader_id":          snapshot.TraderID,
		"context_id":         snapshot.ContextID,
		"request_id":         snapshot.RequestID,
		"created_at":         snapshot.CreatedAt.UnixMilli(),
		"expires_at":         snapshot.CreatedAt.Add(startContextTTL).UnixMilli(),
		"valid_for_seconds":  int64(startContextTTL / time.Second),
		"strategy":           gin.H{"id": snapshot.StrategyID, "version": snapshot.StrategyVersion},
		"positions":          positions,
		"risk":               snapshot.Risk,
		"decisions_required": len(positions) > 0,
		"account": gin.H{
			"account_key":                 snapshot.AccountKey,
			"exposure_known":              snapshot.Risk.ExposureKnown,
			"position_notional":           snapshot.Risk.PositionNotional,
			"pending_worst_case_notional": snapshot.Risk.PendingWorstCaseNotional,
			"total_notional":              snapshot.Risk.TotalNotional,
			"by_symbol":                   snapshot.Risk.BySymbol,
		},
	}
	if row != nil {
		accountKey := snapshot.AccountKey
		positionCount := 0
		positionCountKnown := false
		if openPos, err := s.store.Position().GetOpenPositions(row.ID); err == nil {
			positionCount = len(openPos)
			positionCountKnown = true
		}
		isRunning := row.IsRunning
		if rt, ok := s.traderManager.LookupWorkspaceRuntime(row.ID); ok && rt != nil {
			if stMap := rt.GetStatus(); stMap != nil {
				if running, ok := stMap["is_running"].(bool); ok {
					isRunning = running
				}
			}
		}
		ps := manager.BuildTraderProtectionRuntime(s.store, s.traderManager, row, accountKey, positionCount, isRunning, time.Now().UTC().UnixMilli(), positionCountKnown)
		fields := ps.Fields()
		delete(fields, "safe_mode")
		delete(fields, "safe_mode_reason")
		for k, v := range fields {
			out[k] = v
		}
	}
	return out
}

func (s *Server) buildStartContext(userID, traderID string, fullCfg *store.TraderFullConfig, adapter trader.Trader, accountKey string, now time.Time) (*startContextSnapshot, error) {
	nowMs := now.UnixMilli()
	reads, err := readHandoverPositions(adapter, nowMs)
	if err != nil {
		return nil, err
	}
	records, err := s.store.Position().GetAllOpenPositions()
	if err != nil {
		return nil, fmt.Errorf("read open position records: %w", err)
	}
	lifecycles, err := s.store.PositionManagement().ListOpenByAccount(accountKey)
	if err != nil {
		return nil, fmt.Errorf("read open lifecycles: %w", err)
	}
	strategyConfig, err := store.ParseStrategyConfigV2([]byte(fullCfg.Strategy.Config))
	if err != nil {
		return nil, fmt.Errorf("parse strategy config: %w", err)
	}
	lifecycleByKey := make(map[string]store.PositionLifecycle, len(lifecycles))
	for _, lifecycle := range lifecycles {
		lifecycleByKey[store.PositionLifecycleKey(lifecycle.Contract, lifecycle.Side)] = lifecycle
	}

	snapshot := &startContextSnapshot{
		ContextID: uuid.NewString(), RequestID: uuid.NewString(),
		UserID: userID, TraderID: traderID,
		StrategyID: fullCfg.Strategy.ID, StrategyVersion: fullCfg.Strategy.Version,
		AccountKey: accountKey, CreatedAt: now,
		Risk: startContextRisk{ExposureKnown: true, AddRiskAllowed: true, BySymbol: map[string]float64{}},
	}
	for _, read := range reads {
		contract := canonical.Symbol(read.Symbol)
		side := canonical.Side(read.Side)
		key := store.PositionLifecycleKey(contract, side)
		lifecycle, hasLifecycle := lifecycleByKey[key]
		record := findOpenTraderPositionRecord(records, contract, side)

		position := startContextPosition{
			Symbol: read.Symbol, Contract: contract, Side: side,
			Quantity: read.Quantity, EntryPrice: read.EntryPrice,
			MarkPrice: read.MarkPrice, MarkTime: read.MarkTime,
			Protection:  protectionView(read),
			Permissions: startContextPermissions{Visible: true},
			accountKey:  accountKey,
		}
		switch {
		case record != nil && record.TraderID == traderID:
			position.Origin = store.LifecycleOriginSelf
		case record != nil:
			position.Origin = store.LifecycleOriginPredecessor
			position.PredecessorTraderID = record.TraderID
		case hasLifecycle && lifecycle.Origin != "" && lifecycle.Origin != store.LifecycleOriginUnknown:
			position.Origin = lifecycle.Origin
			position.PredecessorTraderID = lifecycle.ManagerTraderID
		default:
			position.Origin = store.LifecycleOriginExternal
		}
		if hasLifecycle {
			position.LifecycleID = lifecycle.ID
			position.Revision = lifecycle.Revision
			position.startAt = lifecycle.StartAt
			position.Restriction = startContextRestriction{
				Type: lifecycle.Restriction, Until: lifecycle.RestrictionUntil,
				Active:      restrictionActive(lifecycle.Restriction, lifecycle.RestrictionUntil, nowMs),
				RemainingMs: restrictionRemainingMs(lifecycle.Restriction, lifecycle.RestrictionUntil, nowMs),
			}
		} else {
			startAt := unobservedPositionStartAt(recordEntryOf(record), read.OpenTimeMs, read.EntryPrice)
			position.startAt = startAt
			position.LifecycleID = store.LifecycleID(accountKey, contract, side, startAt)
			position.Revision = 1
			position.Restriction = startContextRestriction{Type: store.LifecycleRestrictionNone}
		}

		position.PendingOrders = make([]startContextOrder, 0, len(read.Pending))
		position.ExposureKnown = read.MarkPrice > 0 && read.PendingErr == nil
		position.WorstCaseExposure = read.Quantity * read.MarkPrice
		for _, order := range read.Pending {
			view := startContextOrder{
				OrderID: order.OrderID, Side: order.Side, Type: order.Type,
				Price: order.Price, StopPrice: order.StopPrice, Quantity: order.Quantity,
				ReduceOnly: order.PositionSide != "" || order.Type == "STOP_MARKET" || order.Type == "TAKE_PROFIT_MARKET",
			}
			exposure, boundable := orderWorstCaseExposure(order, read.MarkPrice)
			view.WorstCaseExposure = exposure
			if !boundable {
				position.ExposureKnown = false
			}
			position.WorstCaseExposure += exposure
			position.PendingOrders = append(position.PendingOrders, view)
		}
		// Any ordinary pending order on this contract may fill and change the
		// position, so the contract is conflict-pending until it resolves. An
		// exposure that cannot be bounded makes the whole account's exposure
		// unknown, which forbids new risk everywhere.
		position.ConflictPending = len(position.PendingOrders) > 0

		position.Permissions.Manage = position.Restriction.Type == store.LifecycleRestrictionNone && hasSufficientStop(read)
		position.Permissions.AddRisk = strategyAllowsNewRisk(strategyConfig, contract)
		switch {
		case position.Restriction.Type == store.LifecycleRestrictionManualOnly ||
			(position.Restriction.Type == store.LifecycleRestrictionNoTouch && position.Restriction.Active):
			position.Handover = startContextHandover{Default: handoverManualOnly, Choices: []string{handoverManualOnly}}
		case !hasSufficientStop(read):
			position.Handover = startContextHandover{
				Candidate: true, Default: "",
				Choices: []string{handoverAddProtection, handoverClose, handoverManualOnly},
			}
		default:
			position.Handover = startContextHandover{
				Candidate: true, Default: handoverTakeOver,
				Choices: []string{handoverTakeOver, handoverManualOnly, handoverClose},
			}
		}
		snapshot.Positions = append(snapshot.Positions, position)

		notional := read.Quantity * read.MarkPrice
		snapshot.Risk.PositionNotional += notional
		snapshot.Risk.BySymbol[contract] += notional
		if !position.ExposureKnown {
			snapshot.Risk.ExposureKnown = false
		}
		for _, order := range position.PendingOrders {
			snapshot.Risk.PendingWorstCaseNotional += order.WorstCaseExposure
		}
	}
	snapshot.Risk.TotalNotional = snapshot.Risk.PositionNotional + snapshot.Risk.PendingWorstCaseNotional
	snapshot.Risk.AddRiskAllowed = snapshot.Risk.ExposureKnown
	if !snapshot.Risk.ExposureKnown {
		snapshot.Risk.BlockedReason = "account exposure is unknown"
	}
	return snapshot, nil
}

func restrictionActive(restriction string, until, nowMs int64) bool {
	switch restriction {
	case store.LifecycleRestrictionManualOnly:
		return true
	case store.LifecycleRestrictionNoTouch:
		return until <= 0 || nowMs < until
	default:
		return false
	}
}

func (s *Server) writeStateChanged(c *gin.Context, reason, contextID, message string) {
	if message == "" {
		message = "The account changed since the start context was reviewed; fetch it again"
	}
	c.JSON(http.StatusConflict, gin.H{
		"error": message, "code": "STATE_CHANGED", "error_key": "STATE_CHANGED",
		"reason": reason, "context_id": contextID,
	})
}

// handleStartConfirmation applies the reviewed start: one transaction writes
// the run intent, the account grant, the adopted snapshot, the takeover scope
// and the handover marks. Protection and close choices run after it commits.
func (s *Server) handleStartConfirmation(c *gin.Context, userID, traderID, traderName string, fullCfg *store.TraderFullConfig, req startConfirmRequest) {
	if strings.TrimSpace(req.RequestID) == "" || strings.TrimSpace(req.ContextID) == "" {
		SafeBadRequestWithDetails(c, "request_id and context_id are required",
			"trader.start.handover_context_required", nil)
		return
	}
	if result, ok := getStartConfirmResult(userID, traderID, req.RequestID); ok {
		c.JSON(result.Status, result.Body)
		return
	}
	snapshot, ok := getStartContext(req.ContextID)
	if !ok {
		s.writeStateChanged(c, "expired", req.ContextID, "The start context is no longer available; fetch it again")
		return
	}
	if snapshot.UserID != userID || snapshot.TraderID != traderID {
		s.writeStateChanged(c, "scope_changed", snapshot.ContextID, "The start context belongs to another trader")
		return
	}
	if time.Since(snapshot.CreatedAt) > startContextTTL {
		s.writeStateChanged(c, "expired", snapshot.ContextID, "The start context expired; fetch it again")
		return
	}
	if req.Cancel {
		body := gin.H{"cancelled": true, "context_id": snapshot.ContextID, "request_id": req.RequestID}
		putStartConfirmResult(userID, traderID, req.RequestID, startConfirmResult{Status: http.StatusOK, Body: body, At: time.Now()})
		c.JSON(http.StatusOK, body)
		return
	}

	adapter, err := buildExchangeProbeTrader(fullCfg.Exchange, userID)
	if err != nil {
		SafeInternalError(c, "Connect to exchange", err)
		return
	}
	now := time.Now().UTC()
	nowMs := now.UnixMilli()
	reads, err := readHandoverPositions(adapter, nowMs)
	if err != nil {
		SafeInternalError(c, "Read the account before start", err)
		return
	}
	if reason := s.compareContextPositions(snapshot, reads, nowMs); reason != "" {
		s.writeStateChanged(c, reason, snapshot.ContextID, "")
		return
	}
	strategy, err := s.store.Strategy().Get(userID, snapshot.StrategyID)
	if err != nil {
		SafeInternalError(c, "Read the strategy version", err)
		return
	}
	if strategy.Version != snapshot.StrategyVersion {
		s.writeStateChanged(c, "version_changed", snapshot.ContextID, "The strategy was saved again; fetch the start context again")
		return
	}
	choices, stops, err := resolveHandoverChoices(snapshot, req.Decisions)
	if err != nil {
		s.writeHandoverChoiceError(c, snapshot, err)
		return
	}

	trader, loadErr := s.traderManager.PrepareAdoptedTrader(s.store, userID, traderID)
	if loadErr != nil {
		SafeErrorWithDetails(c, http.StatusInternalServerError, describeTraderStartError(traderName, loadErr),
			"trader.start.load_failed", traderSetupReasonParams(loadErr, "", "trader_name", traderName), loadErr)
		return
	}
	if trader == nil {
		SafeBadRequestWithDetails(c, describeTraderStartError(traderName, fmt.Errorf("trader %s is not loaded", traderID)),
			"trader.start.setup_invalid", mapStringPairs("trader_name", traderName))
		return
	}

	readIndex := indexHandoverReads(reads)
	// Re-fetch any stale/missing takeover mark once before opening the handover
	// transaction, so network I/O never runs inside the database transaction.
	resolvedMarks := make(map[string]resolvedHandoverMark, len(snapshot.Positions))
	for _, position := range snapshot.Positions {
		if choices[position.LifecycleID] != handoverTakeOver {
			continue
		}
		key := store.PositionLifecycleKey(position.Contract, position.Side)
		read := readIndex[key]
		markPrice, markTime, qty, checkedAt, ok := resolveHandoverMark(adapter, position, read.MarkPrice, read.MarkTime, read.Quantity, time.Now().UTC().UnixMilli())
		resolvedMarks[position.LifecycleID] = resolvedHandoverMark{
			MarkPrice: markPrice, MarkTime: markTime, Quantity: qty, CheckedAt: checkedAt, OK: ok,
		}
	}
	outcome := &startConfirmOutcome{}
	var runID int64
	apply := func(tx *gorm.DB, accountKey string, openPositions int) error {
		// AC-03: the handover is keyed by the account the context was reviewed
		// on. A trader rebound in between must not carry the decisions over.
		if accountKey != snapshot.AccountKey {
			return errHandoverAccountChanged
		}
		if err := store.NewTraderStore(tx).MarkStartedAdopted(userID, traderID, trader.AdoptedStrategy()); err != nil {
			return err
		}
		row, err := store.NewTraderStore(tx).GetByID(traderID)
		if err != nil {
			return err
		}
		runID = row.RunID
		pm := store.NewPositionManagementStore(tx)
		for _, position := range snapshot.Positions {
			read := readIndex[store.PositionLifecycleKey(position.Contract, position.Side)]
			lifecycle, err := pm.ObservePositionTx(tx, accountKey, position.Symbol, position.Side,
				read.Quantity, read.EntryPrice, read.MarkPrice, read.MarkTime,
				position.Origin, position.startAt, nowMs)
			if err != nil {
				return err
			}
			// AC-15: the pending-order conflict and the exposure certainty seen
			// in the context are persisted with the lifecycle, so the runtime
			// add-risk gate reads the same scope the user reviewed.
			if err := tx.Model(&store.PositionLifecycle{}).Where("id = ?", lifecycle.ID).Updates(map[string]interface{}{
				"conflict_pending": position.ConflictPending,
				"exposure_known":   position.ExposureKnown,
				"updated_at":       nowMs,
			}).Error; err != nil {
				return err
			}
			switch choices[position.LifecycleID] {
			case handoverTakeOver:
				mark := resolvedMarks[position.LifecycleID]
				commitNow := time.Now().UTC().UnixMilli()
				if !mark.OK || !handoverMarkUsable(mark.MarkPrice, mark.MarkTime, commitNow) {
					if err := recordMissingHandoverPeriodTx(tx, pm, lifecycle, mark.Quantity, commitNow); err != nil {
						return err
					}
					outcome.Unattributed = append(outcome.Unattributed, lifecycle.ID)
					continue
				}
				if err := pm.OpenPeriodTx(tx, &store.PositionManagementPeriod{
					LifecycleID: lifecycle.ID, AccountKey: accountKey, TraderID: traderID, UserID: userID,
					StartedAt: nowMs, Origin: store.PeriodStartTakeover, Authorization: "manage",
					MarkPrice: mark.MarkPrice, MarkTime: mark.MarkTime, MarkQuantity: mark.Quantity,
					MarkSource: "exchange_positions",
				}); err != nil {
					return err
				}
				if err := tx.Model(&store.PositionLifecycle{}).Where("id = ?", lifecycle.ID).Updates(map[string]interface{}{
					"manager_trader_id": traderID, "can_manage": true,
					"can_add_risk": position.Permissions.AddRisk, "pending_choice": "", "updated_at": nowMs,
				}).Error; err != nil {
					return err
				}
				outcome.TakenOver = append(outcome.TakenOver, lifecycle.ID)
			case handoverManualOnly:
				if _, err := pm.SetRestrictionTx(tx, lifecycle.ID, store.LifecycleRestrictionManualOnly, 0, lifecycle.Revision); err != nil {
					return err
				}
				if err := pm.CloseOpenPeriodTx(tx, lifecycle.ID, "", nowMs, store.PeriodEndManualOnly); err != nil {
					return err
				}
				outcome.ManualOnly = append(outcome.ManualOnly, lifecycle.ID)
			case handoverKeepRestriction:
				// AC-12: the timed no-touch is left exactly as reviewed. The
				// rotation ends the predecessor's period without a handover.
				if err := pm.CloseOpenPeriodTx(tx, lifecycle.ID, "", nowMs, store.PeriodEndRotated); err != nil {
					return err
				}
				outcome.ManualOnly = append(outcome.ManualOnly, lifecycle.ID)
			case handoverAddProtection:
				if err := tx.Model(&store.PositionLifecycle{}).Where("id = ?", lifecycle.ID).Updates(map[string]interface{}{
					"pending_choice": handoverAddProtection, "updated_at": nowMs,
				}).Error; err != nil {
					return err
				}
				outcome.AddProtection = append(outcome.AddProtection, lifecycle.ID)
			case handoverClose:
				if err := tx.Model(&store.PositionLifecycle{}).Where("id = ?", lifecycle.ID).Updates(map[string]interface{}{
					"pending_choice": handoverClose, "updated_at": nowMs,
				}).Error; err != nil {
					return err
				}
				outcome.Close = append(outcome.Close, lifecycle.ID)
			}
		}
		return nil
	}

	authority, err := s.traderManager.StartHandover(c.Request.Context(), s.store, fullCfg.Trader, trader, apply)
	if err != nil {
		if errors.Is(err, errHandoverAccountChanged) {
			s.writeStateChanged(c, "account_changed", snapshot.ContextID,
				"The trader is bound to a different account than the reviewed start context; fetch it again")
			return
		}
		s.writeExecutionError(c, traderName, err)
		return
	}
	prevTrader, keeperDones := s.traderManager.InstallAdoptedTrader(traderID, trader)
	if prevTrader != nil && prevTrader != trader {
		prevTrader.Stop()
	}
	for _, done := range keeperDones {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			logger.Warnf("⚠️ Post-stop keeper for %s did not finish before handover start", traderID)
		}
	}
	trader.SetRunBatch(runID)
	if row, err := s.store.Exchange().GetByID(userID, fullCfg.Trader.ExchangeID); err == nil && row != nil {
		trader.SetAccountKey(row.AccountKey)
	}

	// Exchange writes happen after the transaction: they are authorized
	// actions against the reviewed positions, never part of the handover commit.
	pm := s.store.PositionManagement()
	for _, position := range snapshot.Positions {
		switch choices[position.LifecycleID] {
		case handoverAddProtection:
			s.applyPendingProtection(pm, fullCfg, position, stops[position.LifecycleID], outcome)
		case handoverClose:
			s.applyPendingClose(pm, adapter, position, readIndex, nowMs, outcome)
		}
	}
	s.startTrackedTrader(userID, traderID, trader, authority)

	started := s.persistedTraderState(traderID, &store.Trader{
		DesiredState:  store.TraderDesiredRunning,
		RuntimeStatus: store.TraderRuntimeRunning,
		RunStrategyID: fullCfg.Trader.StrategyID,
	})
	response := gin.H{
		"message": "Trader started", "trader_id": traderID, "context_id": snapshot.ContextID,
		"request_id": req.RequestID, "run_id": runID,
		"strategy": gin.H{"id": trader.AdoptedStrategy().ID, "version": trader.AdoptedStrategy().Version},
		"handover": outcome,
	}
	addTraderRuntimeState(response, started)
	putStartConfirmResult(userID, traderID, req.RequestID, startConfirmResult{Status: http.StatusOK, Body: response, At: time.Now()})
	c.JSON(http.StatusOK, response)
}

// errHandoverAccountChanged refuses a handover whose verified account is not
// the one the start context was reviewed on.
var errHandoverAccountChanged = errors.New("start context was reviewed on another account")

// compareContextPositions reports the first drift between the reviewed
// snapshot and a fresh read: the positions, the protection the choices relied
// on, the pending orders and the restrictions. Any drift refuses the old
// confirmation.
func (s *Server) compareContextPositions(snapshot *startContextSnapshot, reads []handoverPositionRead, nowMs int64) string {
	fresh := indexHandoverReads(reads)
	if len(fresh) != len(snapshot.Positions) {
		return "positions_changed"
	}
	for _, position := range snapshot.Positions {
		read, ok := fresh[store.PositionLifecycleKey(position.Contract, position.Side)]
		if !ok {
			return "positions_changed"
		}
		if !handoverQuantityMatches(position.Quantity, read.Quantity) ||
			!handoverEntryMatches(position.EntryPrice, read.EntryPrice) {
			return "positions_changed"
		}
		if protectionStateChanged(position.Protection, protectionView(read)) {
			return "protection_changed"
		}
		if read.PendingErr != nil || pendingOrdersChanged(position.PendingOrders, read.Pending) {
			return "pending_orders_changed"
		}
		lifecycle, err := s.store.PositionManagement().OpenLifecycleByKey(snapshot.AccountKey, position.Contract, position.Side)
		if err != nil {
			return "restriction_changed"
		}
		currentType, currentActive := store.LifecycleRestrictionNone, false
		if lifecycle != nil {
			currentType = lifecycle.Restriction
			currentActive = lifecycle.RestrictionActive(nowMs)
		}
		if currentType != position.Restriction.Type || currentActive != position.Restriction.Active {
			return "restriction_changed"
		}
	}
	return ""
}

// protectionStateChanged compares the protection the user reviewed with a
// fresh read. Order ids are left out: a stop re-placed at the same price is
// the same protection for the decision.
func protectionStateChanged(reviewed, fresh startContextProtection) bool {
	a, b := reviewed, fresh
	a.StopLossOrderID, a.TakeProfitOrderID, a.Reason = "", "", ""
	b.StopLossOrderID, b.TakeProfitOrderID, b.Reason = "", "", ""
	return !reflect.DeepEqual(a, b)
}

// pendingOrdersChanged compares the ordinary pending orders of one contract
// by id. A failed read cannot prove the set is unchanged.
func pendingOrdersChanged(reviewed []startContextOrder, fresh []types.OpenOrder) bool {
	if len(reviewed) != len(fresh) {
		return true
	}
	seen := make(map[string]bool, len(reviewed))
	for _, order := range reviewed {
		seen[order.OrderID] = true
	}
	for _, order := range fresh {
		if !seen[order.OrderID] {
			return true
		}
	}
	return false
}

func handoverQuantityMatches(a, b float64) bool {
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff <= 1e-9
}

func handoverEntryMatches(a, b float64) bool {
	if a <= 0 || b <= 0 {
		return false
	}
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff <= b*0.005
}

type handoverChoiceError struct {
	Reason  string
	Message string
}

func (e *handoverChoiceError) Error() string { return e.Message }

// resolveHandoverChoices validates every decision against the reviewed
// snapshot and fills the default for positions the request left out.
func resolveHandoverChoices(snapshot *startContextSnapshot, decisions []startConfirmDecision) (map[string]string, map[string]float64, error) {
	choices := make(map[string]string, len(snapshot.Positions))
	stops := make(map[string]float64, len(snapshot.Positions))
	for _, position := range snapshot.Positions {
		switch {
		case position.Restriction.Type == store.LifecycleRestrictionNoTouch && position.Restriction.Active:
			// AC-12: a running no-touch outlives the rotation. Only an
			// explicit decision below may turn it into manual-only.
			choices[position.LifecycleID] = handoverKeepRestriction
		case position.Handover.Default != "":
			choices[position.LifecycleID] = position.Handover.Default
		}
	}
	for _, decision := range decisions {
		position, ok := findContextPosition(snapshot, decision.LifecycleID)
		if !ok {
			return nil, nil, &handoverChoiceError{Reason: "scope_changed", Message: "A decision names a position that is not in the start context"}
		}
		allowed := false
		for _, choice := range position.Handover.Choices {
			if choice == decision.Choice {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, nil, &handoverChoiceError{Reason: "scope_changed",
				Message: fmt.Sprintf("Choice %q is not available for %s %s", decision.Choice, position.Side, position.Contract)}
		}
		if decision.Choice == handoverAddProtection && decision.StopLoss <= 0 {
			return nil, nil, &handoverChoiceError{Reason: "protection_price_required",
				Message: "add_protection needs a positive stop_loss price"}
		}
		choices[position.LifecycleID] = decision.Choice
		stops[position.LifecycleID] = decision.StopLoss
	}
	return choices, stops, nil
}

type resolvedHandoverMark struct {
	MarkPrice float64
	MarkTime  int64
	Quantity  float64
	CheckedAt int64
	OK        bool
}

// resolveHandoverMark re-fetches the mark once when the initial read is stale
// or missing, keeping the confirmed 30-second bound.
func resolveHandoverMark(adapter trader.Trader, position startContextPosition, markPrice float64, markTime int64, quantity float64, nowMs int64) (float64, int64, float64, int64, bool) {
	if handoverMarkUsable(markPrice, markTime, nowMs) {
		return markPrice, markTime, quantity, nowMs, true
	}
	retryMs := time.Now().UTC().UnixMilli()
	freshPrice, freshTime, freshQty, err := readHandoverMark(adapter, position, retryMs)
	if err == nil && handoverMarkUsable(freshPrice, freshTime, retryMs) {
		return freshPrice, freshTime, freshQty, retryMs, true
	}
	if freshQty <= 0 {
		freshQty = quantity
	}
	return 0, 0, freshQty, retryMs, false
}

// recordMissingHandoverPeriodTx closes any predecessor's open management
// period and opens an unattributed missing-mark boundary period so subsequent
// PnL is never credited to the predecessor.
func recordMissingHandoverPeriodTx(tx *gorm.DB, pm *store.PositionManagementStore, lifecycle *store.PositionLifecycle, quantity float64, nowMs int64) error {
	var open store.PositionManagementPeriod
	err := tx.Where("lifecycle_id = ? AND ended_at = 0", lifecycle.ID).Order("started_at DESC").First(&open).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	periodStart := nowMs
	if periodStart <= lifecycle.StartAt {
		periodStart = lifecycle.StartAt + 1
	}
	if periodStart <= open.StartedAt {
		periodStart = open.StartedAt + 1
	}
	if err := pm.CloseOpenPeriodTx(tx, lifecycle.ID, "", periodStart, store.PeriodEndRotated); err != nil {
		return err
	}
	if err := pm.OpenPeriodTx(tx, &store.PositionManagementPeriod{
		LifecycleID: lifecycle.ID, AccountKey: lifecycle.AccountKey,
		TraderID: "", UserID: "", StartedAt: periodStart,
		Origin: store.PeriodStartTakeover, Authorization: "unattributed",
		MarkPrice: 0, MarkTime: 0, MarkQuantity: quantity,
		MarkSource: "missing_handover_mark",
	}); err != nil {
		return err
	}
	return tx.Model(&store.PositionLifecycle{}).Where("id = ?", lifecycle.ID).Updates(map[string]interface{}{
		"manager_trader_id": "", "can_manage": false, "pending_choice": "", "updated_at": periodStart,
	}).Error
}

// handoverMarkUsable reports whether a mark may anchor a handover: it must
// exist, not be in the future, and be no older than the confirmed staleness
// bound. A missing or stale mark leaves the position unattributed; a segment
// is never fabricated.
func handoverMarkUsable(markPrice float64, markTime, nowMs int64) bool {
	return markPrice > 0 && markTime > 0 && markTime <= nowMs && nowMs-markTime <= handoverMarkMaxStalenessMs
}

func findContextPosition(snapshot *startContextSnapshot, lifecycleID string) (startContextPosition, bool) {
	for _, position := range snapshot.Positions {
		if position.LifecycleID == lifecycleID {
			return position, true
		}
	}
	return startContextPosition{}, false
}

func (s *Server) writeHandoverChoiceError(c *gin.Context, snapshot *startContextSnapshot, err error) {
	var choiceErr *handoverChoiceError
	if errors.As(err, &choiceErr) && choiceErr.Reason != "scope_changed" {
		SafeBadRequestWithDetails(c, choiceErr.Message, "trader.start."+choiceErr.Reason, nil)
		return
	}
	s.writeStateChanged(c, "scope_changed", snapshot.ContextID, "")
	if err != nil {
		logger.Infof("[API Error] trader start handover: %v", err)
	}
}

// applyPendingProtection places the requested stop and hands the position over
// only when a read-back proves the stop covers it. A failure leaves the
// lifecycle pending and does not change who manages it.
func (s *Server) applyPendingProtection(pm *store.PositionManagementStore, fullCfg *store.TraderFullConfig, position startContextPosition, stopLoss float64, outcome *startConfirmOutcome) {
	adapter, err := buildExchangeProbeTrader(fullCfg.Exchange, fullCfg.Trader.UserID)
	if err != nil {
		outcome.Protections = append(outcome.Protections, position.LifecycleID+": "+err.Error())
		return
	}
	manager, ok := adapter.(types.ProtectiveOrderManager)
	if !ok {
		outcome.Protections = append(outcome.Protections, position.LifecycleID+": adapter cannot manage protection")
		return
	}
	account, err := types.ReadAccountBalance(adapter)
	if err != nil {
		outcome.Protections = append(outcome.Protections, position.LifecycleID+": "+err.Error())
		return
	}
	_, err = manager.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: position.Symbol, Side: position.Side, Kind: types.ProtectionStopLoss,
		Price: stopLoss, Principal: account.Principal, MaxLossPercent: kernel.MaxLossPercentOfPrincipal,
	})
	if err != nil {
		outcome.Protections = append(outcome.Protections, position.LifecycleID+": "+err.Error())
		return
	}
	protection, err := manager.PositionProtection(position.Symbol, position.Side)
	if err != nil {
		outcome.Protections = append(outcome.Protections, position.LifecycleID+": read-back failed: "+err.Error())
		return
	}
	if !stopCoversPosition(protection) {
		outcome.Protections = append(outcome.Protections, position.LifecycleID+
			fmt.Sprintf(": read-back did not prove coverage (status %s)", protection.Status))
		return
	}
	lifecycle, err := pm.OpenLifecycleByKey(position.accountKey, position.Symbol, position.Side)
	if err != nil || lifecycle == nil {
		outcome.Protections = append(outcome.Protections, position.LifecycleID+": lifecycle is no longer open")
		return
	}
	// AC-02: the mark that anchors the period is read now, after the read-back
	// proved coverage. The reviewed snapshot's mark may be too old, and a mark
	// that is missing or stale leaves the position unattributed, never at 0.
	handoverMs := time.Now().UTC().UnixMilli()
	markPrice, markTime, quantity, err := readHandoverMark(adapter, position, handoverMs)
	markOK := err == nil && handoverMarkUsable(markPrice, markTime, handoverMs)
	if !markOK {
		retryMs := time.Now().UTC().UnixMilli()
		var retryErr error
		markPrice, markTime, quantity, retryErr = readHandoverMark(adapter, position, retryMs)
		handoverMs = retryMs
		if retryErr == nil && handoverMarkUsable(markPrice, markTime, retryMs) {
			markOK = true
		} else if retryErr != nil {
			err = retryErr
		}
	}
	if !markOK {
		if txErr := s.store.GormDB().Transaction(func(tx *gorm.DB) error {
			return recordMissingHandoverPeriodTx(tx, store.NewPositionManagementStore(tx), lifecycle, quantity, handoverMs)
		}); txErr != nil {
			outcome.Protections = append(outcome.Protections, position.LifecycleID+": "+txErr.Error())
			return
		}
		outcome.Unattributed = append(outcome.Unattributed, lifecycle.ID)
		reason := "no mark younger than 30 seconds"
		if err != nil {
			reason = err.Error()
		}
		outcome.Protections = append(outcome.Protections, lifecycle.ID+": covered; left unattributed: "+reason)
		return
	}
	if err := pm.OpenPeriod(&store.PositionManagementPeriod{
		LifecycleID: lifecycle.ID, AccountKey: lifecycle.AccountKey, TraderID: fullCfg.Trader.ID,
		UserID: fullCfg.Trader.UserID, StartedAt: handoverMs, Origin: store.PeriodStartTakeover, Authorization: "manage",
		MarkPrice: markPrice, MarkTime: markTime, MarkQuantity: quantity,
		MarkSource: "exchange_positions",
	}); err != nil {
		outcome.Protections = append(outcome.Protections, position.LifecycleID+": "+err.Error())
		return
	}
	if err := s.store.GormDB().Model(&store.PositionLifecycle{}).Where("id = ?", lifecycle.ID).Updates(map[string]interface{}{
		"manager_trader_id": fullCfg.Trader.ID, "can_manage": true,
		"can_add_risk": position.Permissions.AddRisk, "updated_at": handoverMs,
	}).Error; err != nil {
		outcome.Protections = append(outcome.Protections, position.LifecycleID+": "+err.Error())
		return
	}
	_ = pm.SetPendingChoice(lifecycle.ID, "")
	outcome.TakenOver = append(outcome.TakenOver, lifecycle.ID)
	outcome.Protections = append(outcome.Protections, position.LifecycleID+": covered")
}

// applyPendingClose submits the reviewed close, verifies the fill and keeps the
// original lifecycle readable. An unfilled or rejected close leaves it open.
func (s *Server) applyPendingClose(pm *store.PositionManagementStore, adapter trader.Trader, position startContextPosition, reads map[string]handoverPositionRead, nowMs int64, outcome *startConfirmOutcome) {
	read, ok := reads[store.PositionLifecycleKey(position.Contract, position.Side)]
	if !ok || !handoverQuantityMatches(position.Quantity, read.Quantity) || !handoverEntryMatches(position.EntryPrice, read.EntryPrice) {
		outcome.CloseResults = append(outcome.CloseResults, position.LifecycleID+": state_changed")
		return
	}
	var result map[string]interface{}
	var err error
	if position.Side == "SHORT" {
		result, err = adapter.CloseShort(position.Symbol, 0)
	} else {
		result, err = adapter.CloseLong(position.Symbol, 0)
	}
	if err != nil {
		outcome.CloseResults = append(outcome.CloseResults, position.LifecycleID+": close_failed: "+err.Error())
		return
	}
	orderID := fmt.Sprintf("%v", result["orderId"])
	if !confirmHandoverCloseFill(adapter, position.Symbol, orderID) {
		outcome.CloseResults = append(outcome.CloseResults, position.LifecycleID+": close_pending")
		return
	}
	lifecycle, err := pm.OpenLifecycleByKey(position.accountKey, position.Symbol, position.Side)
	if err != nil {
		outcome.CloseResults = append(outcome.CloseResults, position.LifecycleID+": "+err.Error())
		return
	}
	if lifecycle != nil {
		if err := pm.CloseLifecycle(lifecycle.ID, nowMs, "confirmed_close"); err != nil {
			outcome.CloseResults = append(outcome.CloseResults, position.LifecycleID+": "+err.Error())
			return
		}
	}
	outcome.CloseResults = append(outcome.CloseResults, position.LifecycleID+": closed")
}

func confirmHandoverCloseFill(adapter trader.Trader, symbol, orderID string) bool {
	if orderID == "" || orderID == "0" {
		return false
	}
	for attempt := 0; attempt < 5; attempt++ {
		status, err := adapter.GetOrderStatus(symbol, orderID)
		if err == nil {
			if state, _ := status["status"].(string); state == "FILLED" {
				return true
			} else if state == "CANCELED" || state == "CLOSED" {
				return false
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

// stopTraderRequest is the optional stop body. request_id is the operation id
// (omitted: one is generated), run_id is the batch the caller reviewed
// (omitted: the current batch), cancel aborts a pending confirmation without
// changing anything.
type stopTraderRequest struct {
	RequestID string `json:"request_id"`
	RunID     int64  `json:"run_id"`
	Cancel    bool   `json:"cancel"`
}

func decodeCancelItems(raw string) []map[string]interface{} {
	items := make([]map[string]interface{}, 0)
	if strings.TrimSpace(raw) == "" {
		return items
	}
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return []map[string]interface{}{}
	}
	return items
}

func stopOperationResponse(op *store.StopOperation) gin.H {
	if op == nil {
		return gin.H{}
	}
	return gin.H{
		"operation_id":      op.ID,
		"trader_id":         op.TraderID,
		"status":            op.Status,
		"reason":            op.Reason,
		"run_id":            op.RunID,
		"intent_written":    op.IntentWritten,
		"authority_revoked": op.AuthorityRevoked,
		"mark_written":      op.MarkWritten,
		"cancel_items":      decodeCancelItems(op.CancelItems),
		"created_at":        op.CreatedAt,
		"updated_at":        op.UpdatedAt,
	}
}

// handleStopContext returns the shared pre-stop explanation (A4b/A4c, AC-04):
// in-flight orders may still fill, the already authorized emergency close may
// still fire, positions and protection stay, and cancelling changes nothing.
// Non-grid traders return grid_cancel_scope=null; grid traders return their
// typed active-grid cancel scope. Read-only.
func (s *Server) handleStopContext(c *gin.Context) {
	userID := c.GetString("user_id")
	traderID := c.Param("id")
	row, err := s.store.Trader().GetByID(traderID)
	if err != nil || row == nil || row.UserID != userID {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist or no access permission"})
		return
	}
	var ex *store.Exchange
	accountKey := ""
	if loadedEx, exErr := s.store.Exchange().GetByID(userID, row.ExchangeID); exErr == nil && loadedEx != nil {
		ex = loadedEx
		accountKey = loadedEx.AccountKey
	} else if exErr != nil && !errors.Is(exErr, gorm.ErrRecordNotFound) {
		SafeInternalError(c, "Read trader exchange", exErr)
		return
	}
	var strat *store.Strategy
	if row.StrategyID != "" {
		if loadedStrat, sErr := s.store.Strategy().Get(userID, row.StrategyID); sErr == nil {
			strat = loadedStrat
		} else if !errors.Is(sErr, gorm.ErrRecordNotFound) {
			SafeInternalError(c, "Read trader strategy", sErr)
			return
		}
	}
	report, err := s.store.Trader().Responsibilities(traderID, s.stopPendingMarkCount(userID, traderID, accountKey))
	if err != nil {
		SafeInternalError(c, "Read trader responsibilities", err)
		return
	}
	emergency := make([]gin.H, 0, 1)
	if report.OpenLifecycles > 0 || report.OpenPositions > 0 {
		emergency = append(emergency, gin.H{
			"kind": "emergency_close_on_lost_stop", "authorized": true,
			"description": "If an own position loses its verified stop loss, the protection monitor may close that position.",
		})
	}
	var gridScope *store.GridStopScope
	fullCfg := &store.TraderFullConfig{Trader: row, Exchange: ex, Strategy: strat}
	if at, getErr := s.traderManager.GetTrader(traderID); getErr == nil && at != nil && at.IsGridStrategy() {
		scope := at.GridStopScope()
		if scope.GridID == "" {
			fb := store.BuildGridStopScope(s.store, fullCfg)
			fb.CapabilityReasons = append([]string(nil), scope.CapabilityReasons...)
			scope = fb
		}
		gridScope = &scope
	} else if store.IsGridStrategy(strat) {
		scope := store.BuildGridStopScope(s.store, fullCfg)
		gridScope = &scope
	}
	response := gin.H{
		"trader_id": traderID, "operation_id": uuid.NewString(),
		"in_flight_may_fill": true, "in_flight_warning": kernel.InFlightOrderStopWarning(requestLanguage(c)),
		"emergency_actions":      emergency,
		"positions_retained":     true,
		"protection_retained":    true,
		"grid_cancel_scope":      gridScope,
		"cancel_changes_nothing": true,
	}
	addTraderRuntimeState(response, row)
	c.JSON(http.StatusOK, response)
}

// handleGetStopOperation returns one operation's stored result; a repeated
// query reads the same row (AC-05).
func (s *Server) handleGetStopOperation(c *gin.Context) {
	userID := c.GetString("user_id")
	traderID := c.Param("id")
	opID := c.Param("operation")
	row, err := s.store.Trader().GetByID(traderID)
	if err != nil || row == nil || row.UserID != userID {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist or no access permission"})
		return
	}
	op, err := s.store.StopOperation().Get(opID)
	if err != nil || op == nil || op.UserID != userID || op.TraderID != traderID {
		c.JSON(http.StatusNotFound, gin.H{"error": "Stop operation does not exist"})
		return
	}
	c.JSON(http.StatusOK, stopOperationResponse(op))
}

// handleStopTrader is the deterministic stop contract. It never waits on a
// model, the exchange or a protection read, and it places no close order.
// A succeeded response only claims the two facts the commit wrote: the stop
// intent and the epoch revoke.
func (s *Server) handleStopTrader(c *gin.Context) {
	userID := c.GetString("user_id")
	traderID := c.Param("id")
	row, err := s.store.Trader().GetByID(traderID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist or no access permission"})
			return
		}
		// Do not freeze in memory without verifying ownership first.
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error":             "Database unavailable; cannot verify ownership or confirm stop.",
			"code":              "STOP_UNCONFIRMED",
			"error_key":         "STOP_UNCONFIRMED",
			"intent_written":    false,
			"authority_revoked": false,
		})
		return
	}
	if row == nil || row.UserID != userID {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist or no access permission"})
		return
	}

	var req stopTraderRequest
	if c.Request.Body != nil {
		if bindErr := c.ShouldBindJSON(&req); bindErr != nil && !errors.Is(bindErr, io.EOF) {
			SafeBadRequest(c, "Invalid request parameters")
			return
		}
	}
	if opID := strings.TrimSpace(req.RequestID); opID != "" {
		if err := store.ValidateStopPendingOperationID(opID); err != nil {
			SafeBadRequest(c, "Invalid request_id")
			return
		}
	}
	lang := requestLanguage(c)
	if req.Cancel {
		// A4c/AC-04: cancelling stops nothing and requests no cancel.
		c.JSON(http.StatusOK, gin.H{
			"cancelled": true, "changed": false, "trader_id": traderID,
			"message": "Stop cancelled; the runtime state and cancel requests are unchanged",
		})
		return
	}
	reason := store.TraderStopReasonManual
	op, stopErr := s.traderManager.StopTrader(s.store, userID, traderID, manager.StopRequest{
		OperationID: req.RequestID, ExpectedRunID: req.RunID, Reason: reason,
	})
	switch {
	case errors.Is(stopErr, manager.ErrStopTraderNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist or no access permission"})
		return
	case errors.Is(stopErr, manager.ErrStopOperationMismatch):
		c.JSON(http.StatusConflict, gin.H{
			"error": "This operation id belongs to another stop request", "code": "STOP_OPERATION_CONFLICT",
			"error_key": "STOP_OPERATION_CONFLICT",
		})
		return
	case errors.Is(stopErr, store.ErrStaleRunBatch):
		body := gin.H{}
		if op != nil {
			body = stopOperationResponse(op)
		}
		body["error"] = "The stop names an older run batch; the current batch keeps running"
		body["code"], body["error_key"] = "STOP_BATCH_CHANGED", "STOP_BATCH_CHANGED"
		c.JSON(http.StatusConflict, body)
		return
	case errors.Is(stopErr, manager.ErrStopDBUnconfirmed):
		status, code := "pending", "STOP_UNCONFIRMED"
		message := "The stop intent was not confirmed in the database; this instance can no longer open risk. Retry the same request to confirm it."
		if op != nil && op.Status == store.StopOperationSevere {
			status, code = "severe", "STOP_SEVERE"
			message = "Neither the stop-pending mark nor the database could record the stop; the stop did not take effect and this instance can no longer open risk."
		}
		body := stopOperationResponse(op)
		body["status"] = status
		body["error"], body["code"], body["error_key"] = message, code, code
		if op != nil && op.ID != "" {
			body["operation_id"] = op.ID
		}
		body["intent_written"], body["authority_revoked"] = false, false
		body["warning"] = kernel.InFlightOrderStopWarning(lang)
		c.JSON(http.StatusServiceUnavailable, body)
		return
	case stopErr != nil:
		SafeInternalError(c, "Stop trader", stopErr)
		return
	}

	stopped := s.persistedTraderState(traderID, &store.Trader{
		DesiredState:  store.TraderDesiredStopped,
		RuntimeStatus: store.TraderRuntimeStopped,
		Reason:        reason,
	})
	response := stopOperationResponse(op)
	response["message"] = "Trader stopped"
	response["warning"] = kernel.InFlightOrderStopWarning(lang)
	if op.Reason == store.StopReasonAlreadyStopped {
		response["message"] = "Trader already stopped"
		response["already_stopped"] = true
	}
	addTraderRuntimeState(response, stopped)
	logger.Infof("⏹  Trader %s stopped (operation %s, intent=%v revoked=%v)", traderID, op.ID, op.IntentWritten, op.AuthorityRevoked)
	c.JSON(http.StatusOK, response)
}
