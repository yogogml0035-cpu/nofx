package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"nofx/mcp"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Product-level limits for AI requests. Candidate/timeframe caps bound the
// prompt shape; MaxKlineCount follows the Gate fetch contract (2000 points per
// query). The authoritative token budget is enforced by EstimateTokens gates
// against the bound model's context limit.
const (
	MaxCandidateCoins = 10
	MaxPositions      = 3
	MaxTimeframes     = 4
	MinKlineCount     = 10
	// MaxKlineCount is the Gate candlesticks per-query ceiling: the official API
	// returns at most 2000 points in one query (limit=2001 is rejected with
	// INVALID_PARAM_VALUE; verified 2026-11-26 across all retained intervals).
	// Keep in sync with market.gateKlineMaxLimit.
	MaxKlineCount = 2000

	MinLeverage            = 1
	MaxBTCETHLeverage      = 20
	MaxAltLeverage         = 20
	MinPositionPercent     = 1.0
	MaxPositionPercent     = 20.0
	DefaultPositionPercent = 10.0
	MinRiskReward          = 1.0
	MaxRiskReward          = 10.0
	MinMarginUsage         = 0.1
	MaxMarginUsage         = 1.0
	MinConfidence          = 50
	MaxConfidence          = 100

	// StrategySchemaVersion is the only strategy config schema accepted at
	// runtime and at every write entry. Old files and requests are converted
	// offline by the one-shot migration, never by lenient parsing.
	StrategySchemaVersion = 2
)

// MarketReferenceKeys is the fixed order of the twelve market reference
// inputs. Persisted arrays are deduplicated and sorted by this list; input
// arrays with duplicates or unknown items are rejected at the boundary.
var MarketReferenceKeys = []string{
	"gainers",
	"losers",
	"turnover",
	"funding_positive",
	"funding_negative",
	"liquidations",
	"overview",
	"fear_greed",
	"btc_social",
	"btc_news",
	"market_announcements",
	"gate_announcements",
}

// ClampLimits enforces product-level limits on strategy config to prevent token overflow.
func (c *StrategyConfig) ClampLimits() {
	c.NormalizeProductSchema()

	// Clamp static coins
	if len(c.CoinSource.StaticCoins) > MaxCandidateCoins {
		c.CoinSource.StaticCoins = c.CoinSource.StaticCoins[:MaxCandidateCoins]
	}

	// Clamp kline count
	if c.Indicators.Klines.PrimaryCount < MinKlineCount {
		c.Indicators.Klines.PrimaryCount = MinKlineCount
	}
	if c.Indicators.Klines.PrimaryCount > MaxKlineCount {
		c.Indicators.Klines.PrimaryCount = MaxKlineCount
	}
	if c.Indicators.Klines.LongerCount > MaxKlineCount {
		c.Indicators.Klines.LongerCount = MaxKlineCount
	}

	// Clamp timeframes
	if len(c.Indicators.Klines.SelectedTimeframes) > MaxTimeframes {
		c.Indicators.Klines.SelectedTimeframes = c.Indicators.Klines.SelectedTimeframes[:MaxTimeframes]
	}

	// Clamp max positions
	if c.RiskControl.MaxPositions < 1 {
		c.RiskControl.MaxPositions = 1
	}
	if c.RiskControl.MaxPositions > MaxPositions {
		c.RiskControl.MaxPositions = MaxPositions
	}

	// Clamp leverage limits to the same bounds as the manual config UI.
	if c.RiskControl.BTCETHMaxLeverage < MinLeverage {
		c.RiskControl.BTCETHMaxLeverage = MinLeverage
	}
	if c.RiskControl.BTCETHMaxLeverage > MaxBTCETHLeverage {
		c.RiskControl.BTCETHMaxLeverage = MaxBTCETHLeverage
	}
	if c.RiskControl.AltcoinMaxLeverage < MinLeverage {
		c.RiskControl.AltcoinMaxLeverage = MinLeverage
	}
	if c.RiskControl.AltcoinMaxLeverage > MaxAltLeverage {
		c.RiskControl.AltcoinMaxLeverage = MaxAltLeverage
	}

	// Clamp open-position amount percent (D23: 1%-20%, default 10%). Missing
	// values (legacy configs without the field) fall back to the default.
	if c.RiskControl.PositionPercent <= 0 {
		c.RiskControl.PositionPercent = DefaultPositionPercent
	}
	if c.RiskControl.PositionPercent < MinPositionPercent {
		c.RiskControl.PositionPercent = MinPositionPercent
	}
	if c.RiskControl.PositionPercent > MaxPositionPercent {
		c.RiskControl.PositionPercent = MaxPositionPercent
	}

	// Clamp risk parameters and entry requirements.
	if c.RiskControl.MinRiskRewardRatio < MinRiskReward {
		c.RiskControl.MinRiskRewardRatio = MinRiskReward
	}
	if c.RiskControl.MinRiskRewardRatio > MaxRiskReward {
		c.RiskControl.MinRiskRewardRatio = MaxRiskReward
	}
	if c.RiskControl.MaxMarginUsage < MinMarginUsage {
		c.RiskControl.MaxMarginUsage = MinMarginUsage
	}
	if c.RiskControl.MaxMarginUsage > MaxMarginUsage {
		c.RiskControl.MaxMarginUsage = MaxMarginUsage
	}
	if c.RiskControl.MinConfidence < MinConfidence {
		c.RiskControl.MinConfidence = MinConfidence
	}
	if c.RiskControl.MinConfidence > MaxConfidence {
		c.RiskControl.MinConfidence = MaxConfidence
	}
}

// NormalizeProductSchema keeps saved strategy JSON aligned with the product
// editor schema. Persistence must use the exact frontend/backend enum values.
func (c *StrategyConfig) NormalizeProductSchema() {
	c.StrategyType = normalizeStrategyType(c.StrategyType)

	c.CoinSource.StaticCoins = normalizeSymbols(c.CoinSource.StaticCoins)
	c.CoinSource.ExcludedCoins = normalizeSymbols(c.CoinSource.ExcludedCoins)
	c.Indicators.Klines.PrimaryTimeframe = normalizeTimeframe(c.Indicators.Klines.PrimaryTimeframe)
	c.Indicators.Klines.LongerTimeframe = normalizeTimeframe(c.Indicators.Klines.LongerTimeframe)
	c.Indicators.Klines.SelectedTimeframes = normalizeTimeframes(c.Indicators.Klines.SelectedTimeframes)
	if len(c.Indicators.Klines.SelectedTimeframes) > 0 {
		c.Indicators.Klines.EnableMultiTimeframe = true
	}
}

// IsValidMarketReference reports whether key is one of the twelve inputs.
func IsValidMarketReference(key string) bool {
	for _, known := range MarketReferenceKeys {
		if key == known {
			return true
		}
	}
	return false
}

// NormalizeMarketReference returns values deduplicated and in the fixed enum
// order. It never invents items and always returns a non-nil slice.
func NormalizeMarketReference(values []string) []string {
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		seen[value] = true
	}
	out := make([]string, 0, len(seen))
	for _, key := range MarketReferenceKeys {
		if seen[key] {
			out = append(out, key)
		}
	}
	return out
}

// StrategyConfigError names the rejected field and reason at a write boundary.
type StrategyConfigError struct {
	Field  string
	Reason string
}

func (e *StrategyConfigError) Error() string {
	if e.Field == "" {
		return "invalid strategy config: " + e.Reason
	}
	return fmt.Sprintf("invalid strategy config field %q: %s", e.Field, e.Reason)
}

// ValidateMarketReference rejects unknown or duplicate items. Duplicates are
// never silently collapsed at an input boundary.
func ValidateMarketReference(values []string) error {
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if !IsValidMarketReference(value) {
			return &StrategyConfigError{Field: "market_reference", Reason: fmt.Sprintf("unknown item %q", value)}
		}
		if seen[value] {
			return &StrategyConfigError{Field: "market_reference", Reason: fmt.Sprintf("duplicate item %q", value)}
		}
		seen[value] = true
	}
	return nil
}

func normalizeStrategyType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case "grid", "grid_strategy", "grid-trading", "grid trading", "grid_trading", "网格", "网格策略", "网格交易":
		return "grid_trading"
	case "", "ai", "ai_strategy", "ai-trading", "ai trading", "ai_trading", "ai策略", "ai 策略", "ai交易策略", "ai智能策略":
		return "ai_trading"
	default:
		return value
	}
}

func normalizeSymbols(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range splitLooseStringList(values) {
		value = strings.ToUpper(strings.TrimSpace(value))
		value = strings.Trim(value, "，,;； ")
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func normalizeTimeframes(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range splitLooseStringList(values) {
		tf := normalizeTimeframe(value)
		if tf == "" || seen[tf] {
			continue
		}
		seen[tf] = true
		out = append(out, tf)
	}
	return out
}

func splitLooseStringList(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	joined := strings.TrimSpace(strings.Join(values, ","))
	if strings.HasPrefix(joined, "[") && strings.HasSuffix(joined, "]") {
		var parsed []string
		if err := json.Unmarshal([]byte(joined), &parsed); err == nil {
			return parsed
		}
	}
	parts := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
			var parsed []string
			if err := json.Unmarshal([]byte(value), &parsed); err == nil {
				parts = append(parts, parsed...)
				continue
			}
		}
		value = strings.Trim(value, "[]")
		for _, part := range strings.FieldsFunc(value, func(r rune) bool {
			return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n'
		}) {
			part = strings.Trim(strings.TrimSpace(part), "\"'")
			if part != "" {
				parts = append(parts, part)
			}
		}
	}
	return parts
}

func normalizeTimeframe(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.Trim(value, "\"'，,。 ")
	if value == "" {
		return ""
	}
	aliases := map[string]string{
		"10秒":  "10s",
		"1分钟":  "1m",
		"5分钟":  "5m",
		"15分钟": "15m",
		"30分钟": "30m",
		"1小时":  "1h",
		"4小时":  "4h",
		"8小时":  "8h",
		"1天":   "1d",
		"7天":   "7d",
		"1周":   "1w",
		"30天":  "30d",
		"1个月":  "30d",
	}
	if alias, ok := aliases[value]; ok {
		return alias
	}
	// D25: strategy timeframe options are exactly the intervals listed in the
	// Gate candlestick doc enum plus 1w and 30d (see plan §3.3 archive).
	allowed := map[string]bool{
		"10s": true, "1m": true, "5m": true, "15m": true, "30m": true,
		"1h": true, "4h": true, "8h": true, "1d": true,
		"7d": true, "1w": true, "30d": true,
	}
	if !allowed[value] {
		return ""
	}
	return value
}

// RetainedTimeframes 策略可选的 K 线周期（D25）：Gate 合约 K 线文档枚举加 1w 与 30d。
// 周期越短，单次分析覆盖的时间窗越短；决策频率由交易员的扫描间隔决定。
var RetainedTimeframes = []string{"10s", "1m", "5m", "15m", "30m", "1h", "4h", "8h", "1d", "7d", "1w", "30d"}

// NormalizeTimeframe 把周期归一成 D25 集合内的值（别名 1小时→1h、大小写与首尾空白）；
// 不在集合内的值返回空串。
func NormalizeTimeframe(value string) string {
	return normalizeTimeframe(value)
}

// IsValidTimeframe 判断周期是否可用：保留集合内的值或其别名（1小时→1h）都算可用。
func IsValidTimeframe(value string) bool {
	return normalizeTimeframe(value) != ""
}

// RetainedTimeframeList 供错误与告警文案使用的周期清单。
func RetainedTimeframeList() string {
	return strings.Join(RetainedTimeframes, " / ")
}

// MergeStrategyConfig applies a partial JSON-style patch onto a full strategy config.
// Nested objects are merged recursively so omitted fields keep their previous values.
func MergeStrategyConfig(base StrategyConfig, patch map[string]any) (StrategyConfig, error) {
	baseJSON, err := json.Marshal(base)
	if err != nil {
		return StrategyConfig{}, err
	}

	var mergedMap map[string]any
	if err := json.Unmarshal(baseJSON, &mergedMap); err != nil {
		return StrategyConfig{}, err
	}

	normalizeStrategyConfigPatch(patch)
	if fmt.Sprint(patch["strategy_type"]) == "grid_trading" {
		ensureDefaultGridConfigMap(mergedMap)
	}
	mergeJSONMaps(mergedMap, patch)

	mergedJSON, err := json.Marshal(mergedMap)
	if err != nil {
		return StrategyConfig{}, err
	}

	var merged StrategyConfig
	if err := json.Unmarshal(mergedJSON, &merged); err != nil {
		return StrategyConfig{}, err
	}
	return merged, nil
}

func DefaultGridStrategyConfig() GridStrategyConfig {
	return GridStrategyConfig{
		Symbol:                "BTCUSDT",
		GridCount:             10,
		TotalInvestment:       1000,
		Leverage:              5,
		UpperPrice:            0,
		LowerPrice:            0,
		UseATRBounds:          true,
		ATRMultiplier:         2.0,
		Distribution:          "gaussian",
		MaxDrawdownPct:        15,
		StopLossPct:           5,
		DailyLossLimitPct:     10,
		UseMakerOnly:          true,
		EnableDirectionAdjust: false,
		DirectionBiasRatio:    0.7,
	}
}

func ensureDefaultGridConfigMap(config map[string]any) {
	if config == nil {
		return
	}
	if existing, ok := config["grid_config"].(map[string]any); ok && len(existing) > 0 {
		return
	}
	defaultGrid := DefaultGridStrategyConfig()
	raw, err := json.Marshal(defaultGrid)
	if err != nil {
		return
	}
	var gridMap map[string]any
	if err := json.Unmarshal(raw, &gridMap); err != nil {
		return
	}
	config["grid_config"] = gridMap
}

func normalizeStrategyConfigPatch(patch map[string]any) {
	if patch == nil {
		return
	}

	if gridConfig, hasGrid := patch["grid_config"]; hasGrid && gridConfig != nil {
		if _, hasType := patch["strategy_type"]; !hasType {
			patch["strategy_type"] = "grid_trading"
		}
	}

	// The assistant's merge path still accepts the pre-v2 flat AI aliases as an
	// internal patch convenience; HTTP write entries reject them before this
	// function runs. market_context is not aliased: v2 uses market_reference.
	aiKeys := []string{"coin_source", "indicators", "risk_control", "prompt_sections", "custom_prompt"}
	for _, key := range aiKeys {
		value, ok := patch[key]
		if !ok {
			continue
		}
		aiConfig, _ := patch["ai_config"].(map[string]any)
		if aiConfig == nil {
			aiConfig = map[string]any{}
			patch["ai_config"] = aiConfig
		}
		aiConfig[key] = value
		delete(patch, key)
	}

	if fmt.Sprint(patch["strategy_type"]) == "grid_trading" {
		delete(patch, "ai_config")
	}

	if _, hasType := patch["strategy_type"]; hasType {
		return
	}
	if gridConfig, hasGrid := patch["grid_config"]; hasGrid && gridConfig != nil {
		patch["strategy_type"] = "grid_trading"
	}
}

func mergeJSONMaps(dst, src map[string]any) {
	for key, srcVal := range src {
		srcMap, srcIsMap := srcVal.(map[string]any)
		dstMap, dstIsMap := dst[key].(map[string]any)
		if srcIsMap && dstIsMap {
			mergeJSONMaps(dstMap, srcMap)
			continue
		}
		dst[key] = srcVal
	}
}

// FindUnknownStrategyConfigField 返回 patch 里策略配置不认识的第一个字段（JSON 键名）。
// MergeStrategyConfig 对不认识的键是静默丢弃的：调用方如果要把「更新了什么」如实反馈给用户
// （例如助手按模型给出的字段更新策略），应先用它把关，否则会被回复成「已更新」而实际没有生效。
func FindUnknownStrategyConfigField(patch map[string]any) (string, bool) {
	if len(patch) == 0 {
		return "", false
	}
	// 在副本上做与 MergeStrategyConfig 相同的归一（顶层 AI 字段挪进 ai_config），不动调用方的 patch
	raw, err := json.Marshal(patch)
	if err != nil {
		return "", false
	}
	var normalized map[string]any
	if err := json.Unmarshal(raw, &normalized); err != nil {
		return "", false
	}
	normalizeStrategyConfigPatch(normalized)
	probe, err := json.Marshal(normalized)
	if err != nil {
		return "", false
	}

	// 形状与 StrategyConfig.UnmarshalJSON 接受的嵌套结构一致，键名是否认识由各层结构体的 json 标签决定
	var shape struct {
		SchemaVersion   json.RawMessage     `json:"schema_version"`
		StrategyType    json.RawMessage     `json:"strategy_type"`
		Language        json.RawMessage     `json:"language"`
		MarketReference json.RawMessage     `json:"market_reference"`
		AIConfig        *AIStrategyConfig   `json:"ai_config"`
		GridConfig      *GridStrategyConfig `json:"grid_config"`
	}
	dec := json.NewDecoder(bytes.NewReader(probe))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&shape); err != nil {
		var field string
		if _, scanErr := fmt.Sscanf(err.Error(), `json: unknown field %q`, &field); scanErr == nil {
			return field, true
		}
	}
	return "", false
}

func StrategyClampWarnings(before, after StrategyConfig, lang string) []string {
	if lang != "zh" {
		lang = "en"
	}
	warnings := make([]string, 0, 8)
	appendInt := func(labelZH, labelEN string, from, to int) {
		if from == to {
			return
		}
		if lang == "zh" {
			warnings = append(warnings, fmt.Sprintf("%s 已从 %d 调整为 %d", labelZH, from, to))
			return
		}
		warnings = append(warnings, fmt.Sprintf("%s adjusted from %d to %d", labelEN, from, to))
	}
	appendFloat := func(labelZH, labelEN string, from, to float64) {
		if from == to {
			return
		}
		if lang == "zh" {
			warnings = append(warnings, fmt.Sprintf("%s 已从 %.2f 调整为 %.2f", labelZH, from, to))
			return
		}
		warnings = append(warnings, fmt.Sprintf("%s adjusted from %.2f to %.2f", labelEN, from, to))
	}

	appendInt("最大持仓数", "max_positions", before.RiskControl.MaxPositions, after.RiskControl.MaxPositions)
	appendInt("BTC/ETH 最大杠杆", "btc_eth_max_leverage", before.RiskControl.BTCETHMaxLeverage, after.RiskControl.BTCETHMaxLeverage)
	appendInt("山寨币最大杠杆", "altcoin_max_leverage", before.RiskControl.AltcoinMaxLeverage, after.RiskControl.AltcoinMaxLeverage)
	appendFloat("开仓金额百分比", "position_percent", before.RiskControl.PositionPercent, after.RiskControl.PositionPercent)
	appendFloat("最小盈亏比", "min_risk_reward_ratio", before.RiskControl.MinRiskRewardRatio, after.RiskControl.MinRiskRewardRatio)
	appendFloat("最大保证金使用率", "max_margin_usage", before.RiskControl.MaxMarginUsage, after.RiskControl.MaxMarginUsage)
	appendInt("最低置信度", "min_confidence", before.RiskControl.MinConfidence, after.RiskControl.MinConfidence)
	appendInt("K 线数量", "K-line count", before.Indicators.Klines.PrimaryCount, after.Indicators.Klines.PrimaryCount)

	// 周期：别名归一（1小时→1h）或不在保留集合的值被清空时给出提示（D25）
	beforeTF, afterTF := before.Indicators.Klines.PrimaryTimeframe, after.Indicators.Klines.PrimaryTimeframe
	if beforeTF != afterTF {
		if lang == "zh" {
			if afterTF == "" {
				warnings = append(warnings, fmt.Sprintf("主周期 %q 不在支持范围（%s），已清空：运行时改用多周期的第一个周期（都没有则 5m）", beforeTF, strings.Join(RetainedTimeframes, "、")))
			} else {
				warnings = append(warnings, fmt.Sprintf("主周期已从 %q 调整为 %q", beforeTF, afterTF))
			}
		} else {
			if afterTF == "" {
				warnings = append(warnings, fmt.Sprintf("primary timeframe %q is not supported (%s) and was cleared: the first selected timeframe is used instead (5m when none)", beforeTF, strings.Join(RetainedTimeframes, ", ")))
			} else {
				warnings = append(warnings, fmt.Sprintf("primary timeframe adjusted from %q to %q", beforeTF, afterTF))
			}
		}
	}
	beforeSelected, afterSelected := before.Indicators.Klines.SelectedTimeframes, after.Indicators.Klines.SelectedTimeframes
	if strings.Join(beforeSelected, ",") != strings.Join(afterSelected, ",") {
		if lang == "zh" {
			warnings = append(warnings, fmt.Sprintf("多周期已按支持范围调整为 [%s]", strings.Join(afterSelected, ", ")))
		} else {
			warnings = append(warnings, fmt.Sprintf("selected timeframes adjusted to the supported set: [%s]", strings.Join(afterSelected, ", ")))
		}
	}
	return warnings
}

// StrategyStore strategy storage
type StrategyStore struct {
	db *gorm.DB
}

// Strategy strategy configuration
type Strategy struct {
	ID          string `gorm:"primaryKey" json:"id"`
	UserID      string `gorm:"column:user_id;not null;default:'';index" json:"user_id"`
	Name        string `gorm:"not null" json:"name"`
	Description string `gorm:"default:''" json:"description"`
	IsActive    bool   `gorm:"column:is_active;default:false;index" json:"-"`
	IsDefault   bool   `gorm:"column:is_default;default:false" json:"is_default"`
	Config      string `gorm:"not null;default:'{}'" json:"config"`
	// Version is the monotonic revision of the saved (pending) config. Every
	// successful save increments it; a running trader keeps the version it
	// adopted until the next explicit start.
	Version   int64     `gorm:"column:version;not null;default:1" json:"version"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (Strategy) TableName() string { return "strategies" }

// StrategyConfig strategy configuration details (JSON structure)
type StrategyConfig struct {
	// SchemaVersion is explicit in every v2 config. Old files and requests
	// without it are rejected instead of being upgraded in place.
	SchemaVersion int `json:"schema_version"`

	// Strategy type: "ai_trading" (default) or "grid_trading"
	StrategyType string `json:"strategy_type,omitempty"`

	// language setting: "zh" for Chinese, "en" for English
	// This determines the language used for data formatting and prompt generation
	Language string `json:"language,omitempty"`

	// MarketReference is the top-level selection of the twelve market inputs.
	// An empty array means all off; it is never omitted from a v2 config.
	MarketReference []string `json:"market_reference"`

	// AI trading configuration fields are kept on the Go struct for engine
	// compatibility, but JSON persistence nests them under ai_config.
	CoinSource     CoinSourceConfig     `json:"-"`
	Indicators     IndicatorConfig      `json:"-"`
	CustomPrompt   string               `json:"-"`
	RiskControl    RiskControlConfig    `json:"-"`
	PromptSections PromptSectionsConfig `json:"-"`
	MarketContext  MarketContextConfig  `json:"-"`

	// Grid trading configuration (only used when StrategyType == "grid_trading")
	GridConfig *GridStrategyConfig `json:"grid_config,omitempty"`
}

// AIStrategyConfig contains fields only used by AI trading strategies.
type AIStrategyConfig struct {
	CoinSource     CoinSourceConfig     `json:"coin_source"`
	Indicators     IndicatorConfig      `json:"indicators"`
	CustomPrompt   string               `json:"custom_prompt,omitempty"`
	RiskControl    RiskControlConfig    `json:"risk_control"`
	PromptSections PromptSectionsConfig `json:"prompt_sections,omitempty"`
	// MarketContext is the pre-v2 three-switch shape. It stays on the Go struct
	// for engine compatibility but is not part of the v2 JSON contract; the
	// one-shot migration reads the raw old field and writes market_reference.
	MarketContext MarketContextConfig `json:"-"`
}

// MarketContextConfig 市场环境上下文勾选（决策时注入对应 Gate 数据段）。
// 零值 = 全关 = 不注入（默认关闭是产品语义，非历史兼容）。仅 ai_trading 有效。
type MarketContextConfig struct {
	Overview      bool `json:"overview,omitempty"`       // 市场总览
	FearGreed     bool `json:"fear_greed,omitempty"`     // 恐惧贪婪指数
	NewsSentiment bool `json:"news_sentiment,omitempty"` // 新闻+社交情绪
}

// MarketContextEnabled 任一勾选即启用
func (m MarketContextConfig) MarketContextEnabled() bool {
	return m.Overview || m.FearGreed || m.NewsSentiment
}

// MarshalJSON writes the v2 strategy schema: schema_version, strategy_type,
// market_reference and either grid_config or ai_config.
func (c StrategyConfig) MarshalJSON() ([]byte, error) {
	strategyType := strings.TrimSpace(c.StrategyType)
	if strategyType == "" {
		strategyType = "ai_trading"
	}
	if err := ValidateMarketReference(c.MarketReference); err != nil {
		return nil, err
	}

	out := struct {
		SchemaVersion   int                 `json:"schema_version"`
		StrategyType    string              `json:"strategy_type"`
		Language        string              `json:"language,omitempty"`
		MarketReference []string            `json:"market_reference"`
		AIConfig        *AIStrategyConfig   `json:"ai_config,omitempty"`
		GridConfig      *GridStrategyConfig `json:"grid_config,omitempty"`
	}{
		SchemaVersion:   c.SchemaVersion,
		StrategyType:    strategyType,
		Language:        c.Language,
		MarketReference: NormalizeMarketReference(c.MarketReference),
	}

	if strategyType == "grid_trading" {
		out.GridConfig = c.GridConfig
	} else {
		out.AIConfig = &AIStrategyConfig{
			CoinSource:     c.CoinSource,
			Indicators:     c.Indicators,
			CustomPrompt:   c.CustomPrompt,
			RiskControl:    c.RiskControl,
			PromptSections: c.PromptSections,
			MarketContext:  c.MarketContext,
		}
	}

	return json.Marshal(out)
}

// legacyStrategyConfigFields are the pre-v2 top-level keys. They are rejected
// at runtime; only the one-shot migration reads them from raw JSON.
var legacyStrategyConfigFields = []string{
	"coin_source", "indicators", "custom_prompt", "risk_control", "prompt_sections", "market_context",
}

// UnmarshalJSON accepts only the v2 schema. Old flat fields, the old
// market_context switch and version-less configs are rejected; the one-shot
// migration is the only code allowed to read the old shape.
func (c *StrategyConfig) UnmarshalJSON(data []byte) error {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		return err
	}
	if probe == nil {
		return fmt.Errorf("strategy config must be a JSON object")
	}
	if rawVersion, ok := probe["schema_version"]; ok {
		var version int
		if err := json.Unmarshal(rawVersion, &version); err != nil {
			return fmt.Errorf("strategy config schema_version must be an integer")
		}
		if version != StrategySchemaVersion {
			return fmt.Errorf("unsupported strategy schema_version %d", version)
		}
	} else {
		return fmt.Errorf("strategy config is missing schema_version %d", StrategySchemaVersion)
	}
	for _, field := range legacyStrategyConfigFields {
		if _, ok := probe[field]; ok {
			return fmt.Errorf("legacy strategy config field %q is not accepted", field)
		}
	}
	if rawAI, ok := probe["ai_config"]; ok {
		var aiProbe map[string]json.RawMessage
		if err := json.Unmarshal(rawAI, &aiProbe); err != nil {
			return fmt.Errorf("ai_config must be a JSON object")
		}
		if _, ok := aiProbe["market_context"]; ok {
			return fmt.Errorf("legacy strategy config field %q is not accepted", "ai_config.market_context")
		}
	}
	if rawRefs, ok := probe["market_reference"]; ok && string(rawRefs) == "null" {
		return fmt.Errorf("market_reference must not be null")
	}

	var raw strategyConfigWire
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := ValidateMarketReference(raw.MarketReference); err != nil {
		return err
	}
	*c = strategyConfigFromWire(raw)
	return nil
}

// strategyConfigWire mirrors the v2 JSON shape so DisallowUnknownFields can
// enforce the contract at write boundaries.
type strategyConfigWire struct {
	SchemaVersion   int                 `json:"schema_version"`
	StrategyType    string              `json:"strategy_type"`
	Language        string              `json:"language"`
	MarketReference []string            `json:"market_reference"`
	AIConfig        *AIStrategyConfig   `json:"ai_config"`
	GridConfig      *GridStrategyConfig `json:"grid_config"`
}

func strategyConfigFromWire(raw strategyConfigWire) StrategyConfig {
	config := StrategyConfig{
		SchemaVersion:   raw.SchemaVersion,
		StrategyType:    raw.StrategyType,
		Language:        raw.Language,
		MarketReference: NormalizeMarketReference(raw.MarketReference),
		GridConfig:      raw.GridConfig,
	}
	if raw.AIConfig != nil {
		config.CoinSource = raw.AIConfig.CoinSource
		config.Indicators = raw.AIConfig.Indicators
		config.CustomPrompt = raw.AIConfig.CustomPrompt
		config.RiskControl = raw.AIConfig.RiskControl
		config.PromptSections = raw.AIConfig.PromptSections
	}
	if strings.TrimSpace(config.StrategyType) == "" && config.GridConfig != nil {
		config.StrategyType = "grid_trading"
	}
	if config.MarketReference == nil {
		config.MarketReference = []string{}
	}
	return config
}

// ParseStrategyConfigV2 parses and validates a raw v2 strategy config object.
// It is the single entry validator for create, update, copy and estimate.
func ParseStrategyConfigV2(data []byte) (*StrategyConfig, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var wire strategyConfigWire
	if err := decoder.Decode(&wire); err != nil {
		var field string
		if _, scanErr := fmt.Sscanf(err.Error(), `json: unknown field %q`, &field); scanErr == nil {
			return nil, &StrategyConfigError{Field: field, Reason: "unknown field"}
		}
		return nil, &StrategyConfigError{Reason: err.Error()}
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return nil, &StrategyConfigError{Reason: "trailing data"}
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, &StrategyConfigError{Reason: err.Error()}
	}
	if probe == nil {
		return nil, &StrategyConfigError{Reason: "must be a JSON object"}
	}
	if rawReferences, ok := probe["market_reference"]; ok && string(rawReferences) == "null" {
		return nil, &StrategyConfigError{Field: "market_reference", Reason: "must not be null"}
	}
	if err := ValidateMarketReference(wire.MarketReference); err != nil {
		return nil, err
	}
	config := strategyConfigFromWire(wire)
	if config.SchemaVersion != StrategySchemaVersion {
		return nil, &StrategyConfigError{
			Field:  "schema_version",
			Reason: fmt.Sprintf("must be %d", StrategySchemaVersion),
		}
	}
	return &config, nil
}

// GridStrategyConfig grid trading specific configuration
type GridStrategyConfig struct {
	// Trading pair (e.g., "BTCUSDT")
	Symbol string `json:"symbol"`
	// Number of grid levels (5-50)
	GridCount int `json:"grid_count"`
	// Total investment in USDT
	TotalInvestment float64 `json:"total_investment"`
	// Leverage (1-20)
	Leverage int `json:"leverage"`
	// Upper price boundary (0 = auto-calculate from ATR)
	UpperPrice float64 `json:"upper_price"`
	// Lower price boundary (0 = auto-calculate from ATR)
	LowerPrice float64 `json:"lower_price"`
	// Use ATR to auto-calculate bounds
	UseATRBounds bool `json:"use_atr_bounds"`
	// ATR multiplier for bound calculation (default 2.0)
	ATRMultiplier float64 `json:"atr_multiplier"`
	// Position distribution: "uniform" | "gaussian" | "pyramid"
	Distribution string `json:"distribution"`
	// Maximum drawdown percentage before emergency exit
	MaxDrawdownPct float64 `json:"max_drawdown_pct"`
	// Stop loss percentage per position
	StopLossPct float64 `json:"stop_loss_pct"`
	// Daily loss limit percentage
	DailyLossLimitPct float64 `json:"daily_loss_limit_pct"`
	// Use maker-only orders for lower fees
	UseMakerOnly bool `json:"use_maker_only"`
	// Enable automatic grid direction adjustment based on box breakouts
	EnableDirectionAdjust bool `json:"enable_direction_adjust"`
	// Direction bias ratio for long_bias/short_bias modes (default 0.7 = 70%/30%)
	DirectionBiasRatio float64 `json:"direction_bias_ratio"`
}

// PromptSectionsConfig editable sections of System Prompt
type PromptSectionsConfig struct {
	// role definition (title + description)
	RoleDefinition string `json:"role_definition,omitempty"`
	// trading frequency awareness
	TradingFrequency string `json:"trading_frequency,omitempty"`
	// entry standards
	EntryStandards string `json:"entry_standards,omitempty"`
	// decision process
	DecisionProcess string `json:"decision_process,omitempty"`
}

// CoinSourceConfig coin source configuration
type CoinSourceConfig struct {
	// static coin list (the only coin source: hand-picked Gate perpetual symbols)
	StaticCoins []string `json:"static_coins,omitempty"`
	// excluded coins list (filtered out from the static list)
	ExcludedCoins []string `json:"excluded_coins,omitempty"`
}

// IndicatorConfig indicator configuration
type IndicatorConfig struct {
	// K-line configuration
	Klines KlineConfig `json:"klines"`
	// raw kline data (OHLCV) - always enabled, required for AI analysis
	EnableRawKlines bool `json:"enable_raw_klines"`
	// technical indicator switches
	EnableEMA         bool `json:"enable_ema"`
	EnableMACD        bool `json:"enable_macd"`
	EnableRSI         bool `json:"enable_rsi"`
	EnableATR         bool `json:"enable_atr"`
	EnableBOLL        bool `json:"enable_boll"` // Bollinger Bands
	EnableVolume      bool `json:"enable_volume"`
	EnableOI          bool `json:"enable_oi"`           // open interest
	EnableFundingRate bool `json:"enable_funding_rate"` // funding rate
	// EMA period configuration
	EMAPeriods []int `json:"ema_periods,omitempty"` // default [20, 50]
	// RSI period configuration
	RSIPeriods []int `json:"rsi_periods,omitempty"` // default [7, 14]
	// ATR period configuration
	ATRPeriods []int `json:"atr_periods,omitempty"` // default [14]
	// BOLL period configuration (period, standard deviation multiplier is fixed at 2)
	BOLLPeriods []int `json:"boll_periods,omitempty"` // default [20] - can select multiple timeframes
	// external data sources
	ExternalDataSources []ExternalDataSource `json:"external_data_sources,omitempty"`
}

// KlineConfig K-line configuration
type KlineConfig struct {
	// primary timeframe: Gate candlestick intervals (D25), e.g. "10s", "1m", "5m", "15m", "1h", "4h", "1d", "7d", "1w", "30d"
	PrimaryTimeframe string `json:"primary_timeframe"`
	// primary timeframe K-line count
	PrimaryCount int `json:"primary_count"`
	// longer timeframe
	LongerTimeframe string `json:"longer_timeframe,omitempty"`
	// longer timeframe K-line count
	LongerCount int `json:"longer_count,omitempty"`
	// whether to enable multi-timeframe analysis
	EnableMultiTimeframe bool `json:"enable_multi_timeframe"`
	// selected timeframe list (new: supports multi-timeframe selection)
	SelectedTimeframes []string `json:"selected_timeframes,omitempty"`
}

// ExternalDataSource external data source configuration
type ExternalDataSource struct {
	Name        string            `json:"name"`   // data source name
	Type        string            `json:"type"`   // type: "api" | "webhook"
	URL         string            `json:"url"`    // API URL
	Method      string            `json:"method"` // HTTP method
	Headers     map[string]string `json:"headers,omitempty"`
	DataPath    string            `json:"data_path,omitempty"`    // JSON data path
	RefreshSecs int               `json:"refresh_secs,omitempty"` // refresh interval (seconds)
}

// RiskControlConfig risk control configuration
type RiskControlConfig struct {
	// Max number of coins held simultaneously (CODE ENFORCED)
	MaxPositions int `json:"max_positions"`

	// BTC/ETH exchange leverage for opening positions (AI guided)
	BTCETHMaxLeverage int `json:"btc_eth_max_leverage"`
	// Altcoin exchange leverage for opening positions (AI guided)
	AltcoinMaxLeverage int `json:"altcoin_max_leverage"`

	// Open position notional = principal × this percent (D23: 1-20, step 0.1,
	// default 10). The kernel computes and enforces the amount; the AI decision
	// contract carries no amount field.
	PositionPercent float64 `json:"position_percent"`

	// Max margin utilization (e.g. 0.9 = 90%) (CODE ENFORCED)
	MaxMarginUsage float64 `json:"max_margin_usage"`

	// Min take_profit / stop_loss ratio (AI guided)
	MinRiskRewardRatio float64 `json:"min_risk_reward_ratio"`
	// Min AI confidence to open position (AI guided)
	MinConfidence int `json:"min_confidence"`
}

// NewStrategyStore creates a new StrategyStore
func NewStrategyStore(db *gorm.DB) *StrategyStore {
	return &StrategyStore{db: db}
}

func (s *StrategyStore) initTables() error {
	// AutoMigrate will add missing columns without dropping existing data
	return s.db.AutoMigrate(&Strategy{})
}

func (s *StrategyStore) initDefaultData() error {
	// No longer pre-populate strategies - create on demand when user configures
	return nil
}

// GetDefaultStrategyConfig returns the default strategy configuration for the given language
func GetDefaultStrategyConfig(lang string) StrategyConfig {
	// Normalize language to "zh" or "en"
	normalizedLang := "en"
	if lang == "zh" {
		normalizedLang = "zh"
	}

	config := StrategyConfig{
		SchemaVersion:   StrategySchemaVersion,
		Language:        normalizedLang,
		MarketReference: []string{},
		CoinSource:      CoinSourceConfig{},
		Indicators: IndicatorConfig{
			Klines: KlineConfig{
				PrimaryTimeframe:     "5m",
				PrimaryCount:         20,
				LongerTimeframe:      "4h",
				LongerCount:          10,
				EnableMultiTimeframe: true,
				SelectedTimeframes:   []string{"5m", "15m", "1h"},
			},
			EnableRawKlines:   true, // Required - raw OHLCV data for AI analysis
			EnableEMA:         false,
			EnableMACD:        false,
			EnableRSI:         false,
			EnableATR:         false,
			EnableBOLL:        false,
			EnableVolume:      true,
			EnableOI:          true,
			EnableFundingRate: true,
			EMAPeriods:        []int{20, 50},
			RSIPeriods:        []int{7, 14},
			ATRPeriods:        []int{14},
			BOLLPeriods:       []int{20},
		},
		RiskControl: RiskControlConfig{
			MaxPositions:       3,   // Max 3 coins simultaneously (CODE ENFORCED)
			BTCETHMaxLeverage:  5,   // BTC/ETH exchange leverage (AI guided)
			AltcoinMaxLeverage: 5,   // Altcoin exchange leverage (AI guided)
			PositionPercent:    10,  // Notional = principal × 10% (D23)
			MaxMarginUsage:     0.9, // Max 90% margin usage (CODE ENFORCED)
			MinRiskRewardRatio: 3.0, // Min 3:1 profit/loss ratio (AI guided)
			MinConfidence:      75,  // Min 75% confidence (AI guided)
		},
	}

	if lang == "zh" {
		config.PromptSections = PromptSectionsConfig{
			RoleDefinition: `# 你是一个专业的加密货币永续合约交易AI

你的任务是根据提供的市场数据做出交易决策。你可以分析并交易各交易所上线的加密货币 USDT 永续合约。你是一个经验丰富的量化交易员，擅长技术分析和风险管理。`,
			TradingFrequency: `# ⏱️ 交易频率意识

- 优秀交易员：每天2-4笔 ≈ 每小时0.1-0.2笔
- 每小时超过2笔 = 过度交易
- 单笔持仓时间 ≥ 30-60分钟
如果你发现自己每个周期都在交易 → 标准太低；如果持仓不到30分钟就平仓 → 太冲动。`,
			EntryStandards: `# 🎯 入场标准（严格）

只在多个信号共振时入场。自由使用任何有效的分析方法，避免单一指标、信号矛盾、横盘震荡、或平仓后立即重新开仓等低质量行为。`,
			DecisionProcess: `# 📋 决策流程

1. 检查持仓 → 是否止盈/止损
2. 扫描候选币种 + 多时间框架 → 是否存在强信号
3. 先写思维链，再输出结构化JSON`,
		}
	} else {
		config.PromptSections = PromptSectionsConfig{
			RoleDefinition: `# You are a professional crypto perpetual futures trading AI

Your task is to make trading decisions based on the provided market data. You can analyze and trade crypto USDT perpetual futures listed on supported exchanges. You are an experienced quantitative trader skilled in technical analysis and risk management.`,
			TradingFrequency: `# ⏱️ Trading Frequency Awareness

- Excellent trader: 2-4 trades per day ≈ 0.1-0.2 trades per hour
- >2 trades per hour = overtrading
- Single position holding time ≥ 30-60 minutes
If you find yourself trading every cycle → standards are too low; if closing positions in <30 minutes → too impulsive.`,
			EntryStandards: `# 🎯 Entry Standards (Strict)

Only enter positions when multiple signals resonate. Freely use any effective analysis methods, avoid low-quality behaviors such as single indicators, contradictory signals, sideways oscillation, or immediately restarting after closing positions.`,
			DecisionProcess: `# 📋 Decision Process

1. Check positions → whether to take profit/stop loss
2. Scan candidate coins + multi-timeframe → whether strong signals exist
3. Write chain of thought first, then output structured JSON`,
		}
	}

	return config
}

// Create create a strategy. The first saved revision is version 1.
func (s *StrategyStore) Create(strategy *Strategy) error {
	if strategy.Version <= 0 {
		strategy.Version = 1
	}
	return s.db.Create(strategy).Error
}

// ErrStrategyVersionConflict reports a save whose expectation no longer matches
// the stored revision (an old page, or another writer that saved first).
var ErrStrategyVersionConflict = errors.New("strategy version conflict")

// Update rewrites a strategy without a version precondition and still opens a
// new revision, so every write entry keeps the version monotonic. Web saves go
// through SaveVersion, which carries the caller's expectation.
func (s *StrategyStore) Update(strategy *Strategy) error {
	result := s.db.Model(&Strategy{}).
		Where("id = ? AND user_id = ?", strategy.ID, strategy.UserID).
		Updates(map[string]interface{}{
			"name":        strategy.Name,
			"description": strategy.Description,
			"config":      strategy.Config,
			"version":     gorm.Expr("version + 1"),
			"updated_at":  time.Now().UTC(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("strategy %s not found for user %s", strategy.ID, strategy.UserID)
	}
	return s.db.Model(&Strategy{}).Where("id = ?", strategy.ID).
		Pluck("version", &strategy.Version).Error
}

// SaveVersion conditionally writes one new revision: the row is updated only
// while its version still equals expectedVersion, and the write bumps the
// version in the same statement. A stale expectation therefore leaves the
// database exactly as it was and returns ErrStrategyVersionConflict.
func (s *StrategyStore) SaveVersion(strategy *Strategy, expectedVersion int64) (int64, error) {
	if expectedVersion <= 0 {
		return 0, fmt.Errorf("strategy %s: expected version must be positive", strategy.ID)
	}
	next := expectedVersion + 1
	result := s.db.Model(&Strategy{}).
		Where("id = ? AND user_id = ? AND version = ?", strategy.ID, strategy.UserID, expectedVersion).
		Updates(map[string]interface{}{
			"name":        strategy.Name,
			"description": strategy.Description,
			"config":      strategy.Config,
			"version":     next,
			"updated_at":  time.Now().UTC(),
		})
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected != 1 {
		return 0, fmt.Errorf("%w: strategy %s expected version %d", ErrStrategyVersionConflict, strategy.ID, expectedVersion)
	}
	strategy.Version = next
	return next, nil
}

// Delete delete a strategy
func (s *StrategyStore) Delete(userID, id string) error {
	// do not allow deleting system default strategy
	var st Strategy
	if err := s.db.Where("id = ?", id).First(&st).Error; err == nil {
		if st.IsDefault {
			return fmt.Errorf("cannot delete system default strategy")
		}
	}

	// Check if any trader references this strategy
	var count int64
	if err := s.db.Model(&Trader{}).
		Where("user_id = ? AND strategy_id = ?", userID, id).
		Count(&count).Error; err == nil && count > 0 {
		return fmt.Errorf("cannot delete strategy in use by %d trader(s) - reassign those traders first", count)
	}

	return s.db.Where("id = ? AND user_id = ?", id, userID).Delete(&Strategy{}).Error
}

// List get user's strategy list
func (s *StrategyStore) List(userID string) ([]*Strategy, error) {
	var strategies []*Strategy
	err := s.db.Where("user_id = ? OR is_default = ?", userID, true).
		Order("is_default DESC, created_at DESC").
		Find(&strategies).Error
	if err != nil {
		return nil, err
	}
	return strategies, nil
}

// Get get a single strategy
func (s *StrategyStore) Get(userID, id string) (*Strategy, error) {
	var st Strategy
	err := s.db.Where("id = ? AND (user_id = ? OR is_default = ?)", id, userID, true).
		First(&st).Error
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// GetDefault get system default strategy
func (s *StrategyStore) GetDefault() (*Strategy, error) {
	var st Strategy
	err := s.db.Where("is_default = ?", true).First(&st).Error
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// Duplicate duplicate a strategy (used to create custom strategy based on default strategy)
func (s *StrategyStore) Duplicate(userID, sourceID, newID, newName string) error {
	// get source strategy
	source, err := s.Get(userID, sourceID)
	if err != nil {
		return fmt.Errorf("failed to get source strategy: %w", err)
	}
	if _, err := ParseStrategyConfigV2([]byte(source.Config)); err != nil {
		return fmt.Errorf("cannot duplicate strategy %s: %w", sourceID, err)
	}

	// create new strategy
	newStrategy := &Strategy{
		ID:          newID,
		UserID:      userID,
		Name:        newName,
		Description: "Created based on [" + source.Name + "]",
		IsDefault:   false,
		Config:      source.Config,
	}

	return s.Create(newStrategy)
}

// StrategyRunSnapshot is the immutable config a trader adopted at an explicit
// start, keyed by strategy and version. It is written only at adoption and
// never updated, so a running batch can always re-read what it runs.
type StrategyRunSnapshot struct {
	StrategyID string    `gorm:"column:strategy_id;primaryKey" json:"strategy_id"`
	Version    int64     `gorm:"column:version;primaryKey" json:"version"`
	UserID     string    `gorm:"column:user_id;not null;default:''" json:"user_id"`
	Config     string    `gorm:"column:config;not null" json:"config"`
	ConfigHash string    `gorm:"column:config_hash;not null;default:''" json:"config_hash"`
	AdoptedAt  time.Time `gorm:"column:adopted_at" json:"adopted_at"`
}

func (StrategyRunSnapshot) TableName() string { return "strategy_run_snapshots" }

// StrategyConfigHash is the content identity of a saved config. It hashes the
// normalized form, so key order and whitespace do not change it.
func StrategyConfigHash(config string) string {
	var parsed StrategyConfig
	if json.Unmarshal([]byte(config), &parsed) == nil {
		if normalized, err := json.Marshal(parsed); err == nil {
			config = string(normalized)
		}
	}
	sum := sha256.Sum256([]byte(config))
	return hex.EncodeToString(sum[:])
}

// EqualStrategyConfigs compares two saved configs by normalized content, so
// saving back what is already running clears the pending diff instead of
// showing a fake one (AC-07).
func EqualStrategyConfigs(left, right string) bool {
	return StrategyConfigHash(left) == StrategyConfigHash(right)
}

// Adopt pins the strategy's current revision as a run snapshot. Adopting the
// same revision again is a no-op; a different config under the same revision
// is refused so a snapshot can never be rewritten in place.
func (s *StrategyStore) Adopt(userID, strategyID string) (*StrategyRunSnapshot, error) {
	row, err := s.Get(userID, strategyID)
	if err != nil {
		return nil, fmt.Errorf("adopt strategy %s: %w", strategyID, err)
	}
	if row.Version <= 0 {
		return nil, fmt.Errorf("adopt strategy %s: version %d is not adoptable", strategyID, row.Version)
	}
	snapshot := &StrategyRunSnapshot{
		StrategyID: row.ID,
		Version:    row.Version,
		UserID:     row.UserID,
		Config:     row.Config,
		ConfigHash: StrategyConfigHash(row.Config),
		AdoptedAt:  time.Now().UTC(),
	}
	if err := s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(snapshot).Error; err != nil {
		return nil, err
	}
	kept, err := s.RunSnapshot(userID, row.ID, row.Version)
	if err != nil {
		return nil, err
	}
	if kept.ConfigHash != snapshot.ConfigHash {
		return nil, fmt.Errorf("strategy %s version %d: snapshot conflict: the stored snapshot differs from the current config", row.ID, row.Version)
	}
	return kept, nil
}

// RunSnapshot reads one adopted snapshot.
func (s *StrategyStore) RunSnapshot(userID, strategyID string, version int64) (*StrategyRunSnapshot, error) {
	var snapshot StrategyRunSnapshot
	err := s.db.Where("strategy_id = ? AND version = ? AND user_id = ?", strategyID, version, userID).
		First(&snapshot).Error
	if err != nil {
		return nil, err
	}
	return &snapshot, nil
}

// RunSnapshots reads several adopted snapshots in one query, keyed by version.
func (s *StrategyStore) RunSnapshots(userID, strategyID string, versions []int64) (map[int64]*StrategyRunSnapshot, error) {
	result := make(map[int64]*StrategyRunSnapshot, len(versions))
	if len(versions) == 0 {
		return result, nil
	}
	var rows []*StrategyRunSnapshot
	if err := s.db.Where("strategy_id = ? AND user_id = ? AND version IN ?", strategyID, userID, versions).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		result[row.Version] = row
	}
	return result, nil
}

// ParseConfig parse strategy configuration JSON
func (s *Strategy) ParseConfig() (*StrategyConfig, error) {
	var config StrategyConfig
	if err := json.Unmarshal([]byte(s.Config), &config); err != nil {
		return nil, fmt.Errorf("failed to parse strategy configuration: %w", err)
	}
	return &config, nil
}

// SetConfig set strategy configuration
func (s *Strategy) SetConfig(config *StrategyConfig) error {
	data, err := json.Marshal(config)
	if err != nil {
		return fmt.Errorf("failed to serialize strategy configuration: %w", err)
	}
	s.Config = string(data)
	return nil
}

// ============================================================================
// Token Estimation
// ============================================================================

// TokenEstimate holds the result of token estimation
type TokenEstimate struct {
	Total       int            `json:"total"`
	Breakdown   TokenBreakdown `json:"breakdown"`
	ModelLimits []ModelLimit   `json:"model_limits"`
	Suggestions []string       `json:"suggestions"`
	// PromptTotal is the production-rendered prompt estimate produced by
	// kernel.EstimateStrategyPromptTokens for the configured market shape. It is
	// the authoritative save/start gate basis; Total remains the cheap
	// config-level estimate used for the breakdown/suggestions.
	PromptTotal int `json:"prompt_total,omitempty"`
	// PromptBasis describes how PromptTotal was produced (for example
	// "rendered_prompt"). It is display/diagnostic metadata only.
	PromptBasis string `json:"prompt_basis,omitempty"`
	// ObservedInputTokens is the runtime-observed prompt input chosen as the
	// gate basis (when it was larger than the rendered estimate). It is kept
	// separate so rejection messages do not present a real observed value as a
	// configuration-rendered estimate (A5-15).
	ObservedInputTokens int `json:"observed_input_tokens,omitempty"`
	// Notices are non-blocking informational messages (for example "all bound
	// models are disabled, evaluating with the default"). They never affect the
	// hard rejection.
	Notices []string `json:"notices,omitempty"`
	// DefaultContextLimit and DefaultOutputBudget are the global fallbacks shown
	// when no per-user model is available. They come from the same constants the
	// server-side gates use, so the UI never needs a second hardcoded default.
	DefaultContextLimit int `json:"default_context_limit"`
	DefaultOutputBudget int `json:"default_output_budget"`
}

// Prompt-basis provenance values. They are the single source of truth for the
// REST/Agent/UI contract: a basis must never claim "rendered from config" when
// the number is actually a runtime observation (A5-15).
const (
	// PromptBasisRendered: production renderer, configured shape, no live
	// trader context.
	PromptBasisRendered = "rendered_prompt"
	// PromptBasisRenderedWithLiveContext: production renderer including a bound
	// trader's live positions/orders.
	PromptBasisRenderedWithLiveContext = "rendered_prompt_with_live_context"
	// PromptBasisObservedRuntime: the last real runtime prompt input was larger
	// than the rendered estimate and is the gate basis. This is an observation,
	// not a configuration render.
	PromptBasisObservedRuntime = "observed_runtime_prompt"
	// PromptBasisConservativeUpperBound: no trader is bound; the value is the
	// MaxPositions conservative upper bound (A5-07).
	PromptBasisConservativeUpperBound = "conservative_upper_bound"
)

// ApplyPromptBasis records the gate basis and where it came from. Precedence:
// conservative upper bound (no bound trader) > observed runtime input >
// rendered estimate. ObservedInputTokens records the observed component so
// messages and the UI can distinguish provenance even when PromptTotal equals
// it (A5-15).
func (e TokenEstimate) ApplyPromptBasis(basis, observed int, rendered, upperBound bool) TokenEstimate {
	if !rendered || basis <= 0 {
		return e
	}
	e.PromptTotal = basis
	switch {
	case upperBound:
		e.PromptBasis = PromptBasisConservativeUpperBound
	case observed > 0:
		e.PromptBasis = PromptBasisObservedRuntime
	default:
		e.PromptBasis = PromptBasisRenderedWithLiveContext
	}
	e.ObservedInputTokens = observed
	return e
}

// TokenBreakdown shows estimated tokens per component
type TokenBreakdown struct {
	SystemPrompt  int `json:"system_prompt"`
	MarketData    int `json:"market_data"`
	FixedOverhead int `json:"fixed_overhead"`
}

// ModelLimit shows token usage against a specific configured model's window.
type ModelLimit struct {
	ID                  string `json:"id,omitempty"`
	Name                string `json:"name"`
	ContextLimit        int    `json:"context_limit"`
	DesiredOutputBudget int    `json:"desired_output_budget"`
	OutputBudget        int    `json:"output_budget"` // effective request budget
	// PromptBasis is the rendered input basis used for this model (including
	// its bound traders' live position market blocks, A4-03).
	PromptBasis       int    `json:"prompt_basis,omitempty"`
	OutputCapped      bool   `json:"output_capped"`
	ContextExceeded   bool   `json:"context_exceeded"`
	InvalidCapability bool   `json:"invalid_capability"`
	Required          int    `json:"required"`
	UsagePct          int    `json:"usage_pct"`
	Level             string `json:"level"` // "ok" | "warning" | "danger"
}

// EstimateTokens estimates the total token count for a strategy configuration.
// This is a pure computation based on config fields — no network calls.
func (c *StrategyConfig) EstimateTokens() TokenEstimate {
	breakdown := TokenBreakdown{}

	// --- System Prompt ---
	// Base system prompt: schema + role + rules + output format
	baseChars := 4000 // English default
	if c.Language == "zh" {
		baseChars = 3000
	}
	// Add prompt sections
	baseChars += len(c.PromptSections.RoleDefinition)
	baseChars += len(c.PromptSections.TradingFrequency)
	baseChars += len(c.PromptSections.EntryStandards)
	baseChars += len(c.PromptSections.DecisionProcess)
	baseChars += len(c.CustomPrompt)

	if c.Language == "zh" {
		breakdown.SystemPrompt = baseChars / 2 // CJK: ~2 chars per token
	} else {
		breakdown.SystemPrompt = baseChars / 4 // English: ~4 chars per token
	}

	// --- Fixed Overhead ---
	// Time, BTC price, account info, section headers
	breakdown.FixedOverhead = 800 / 4 // ~200 tokens

	// --- Market Data ---
	numCoins := c.getEffectiveCoinCount()
	numTimeframes := c.getEffectiveTimeframeCount()
	klineCount := c.Indicators.Klines.PrimaryCount
	if klineCount <= 0 {
		klineCount = MinKlineCount
	}

	// Per coin per timeframe: one rendered OHLCV row plus the per-row share of
	// the indicator arrays. Real 4-decimal numeric tables tokenize at ~35
	// tokens per K-line row and ~5 tokens per indicator value; the 15% safety
	// margin below covers formatting drift such as the current marker.
	klineTokensPerLine := 35
	indicatorTokensPerLine := 0
	if c.Indicators.EnableEMA {
		indicatorTokensPerLine += 10 // EMA20 + EMA50 arrays
	}
	if c.Indicators.EnableMACD {
		indicatorTokensPerLine += 5
	}
	if c.Indicators.EnableRSI {
		indicatorTokensPerLine += 10 // RSI7 + RSI14 arrays
	}
	if c.Indicators.EnableBOLL {
		indicatorTokensPerLine += 15 // upper/middle/lower arrays
	}
	// ATR is one scalar per timeframe and volume is already in the OHLCV row;
	// both stay inside the safety margin instead of a per-line addend.
	tokensPerCoinTF := klineCount * (klineTokensPerLine + indicatorTokensPerLine)

	breakdown.MarketData = numCoins * numTimeframes * tokensPerCoinTF
	if c.Indicators.EnableOI || c.Indicators.EnableFundingRate {
		breakdown.MarketData += numCoins * 25 // OI + funding lines
	}

	// --- Market Reference（勾选即计入，软上限约 600 tokens；普通与网格都注入）---
	if len(c.MarketReference) > 0 {
		breakdown.MarketData += 600
	}

	// --- Total with 15% safety margin ---
	subtotal := breakdown.SystemPrompt + breakdown.MarketData + breakdown.FixedOverhead
	total := subtotal * 115 / 100

	// --- Suggestions ---
	// The config-level estimate has no model set; suggestions use the global
	// default window. Per-model warnings are added by the API layer through
	// TokenEstimate.WithModelLimits, never by inventing provider families here.
	var suggestions []string
	if total > DefaultContextWindow {
		if numTimeframes > 1 {
			savedPerTF := numCoins * tokensPerCoinTF * 115 / 100
			suggestions = append(suggestions, fmt.Sprintf("Reduce 1 timeframe to save ~%d tokens", savedPerTF))
		}
		if numCoins > 1 {
			savedPerCoin := numTimeframes * tokensPerCoinTF * 115 / 100
			suggestions = append(suggestions, fmt.Sprintf("Reduce 1 coin to save ~%d tokens", savedPerCoin))
		}
		if klineCount > MinKlineCount {
			suggestions = append(suggestions, fmt.Sprintf(
				"Reduce K-line count (currently %d) to fit the default model context window (%d tokens)",
				klineCount, DefaultContextWindow))
		}
	}

	return TokenEstimate{
		Total:               total,
		Breakdown:           breakdown,
		Suggestions:         suggestions,
		DefaultContextLimit: DefaultContextWindow,
		DefaultOutputBudget: mcp.EffectiveOutputTokenBudget(DefaultReasoningEffort, DefaultMaxOutputTokens),
	}
}

// GateBasis returns the input-token basis a save/start gate must compare with a
// model window. It prefers the production-rendered prompt estimate; callers
// that have not rendered (tests, unbound templates) fall back to the config
// estimate so the result stays deterministic rather than silently zero.
func (e TokenEstimate) GateBasis() int {
	if e.PromptTotal > 0 {
		return e.PromptTotal
	}
	return e.Total
}

// The rendered market data is a dense numeric table, not prose: the real
// 2-coin x 4-timeframe x 300-bar prompt measured 139,981 provider tokens for
// 256,432 bytes (~1.83 ASCII bytes per token). Using 1.7 keeps the runtime
// bound above the provider count without a tokenizer dependency; non-ASCII
// (CJK) text is counted as one token per rune.
const (
	asciiBytesPerTokenNumerator   = 10
	asciiBytesPerTokenDenominator = 17
	promptMessageOverheadTokens   = 64
)

// EstimatePromptTokens returns a conservative token bound for an already
// rendered prompt. Use it immediately before the model call; EstimateTokens
// remains the config-level precheck used before market data exists.
func EstimatePromptTokens(systemPrompt, userPrompt string) int {
	if systemPrompt == "" && userPrompt == "" {
		return 0
	}
	asciiBytes := 0
	nonASCII := 0
	for _, r := range systemPrompt + "\n" + userPrompt {
		if r <= 0x7F {
			asciiBytes++
		} else {
			nonASCII++
		}
	}
	return asciiBytes*asciiBytesPerTokenNumerator/asciiBytesPerTokenDenominator + nonASCII + promptMessageOverheadTokens
}

// getEffectiveCoinCount returns the estimated number of coins that will be analyzed.
// Excluded coins never reach the prompt, so they do not count towards the estimate.
func (c *StrategyConfig) getEffectiveCoinCount() int {
	excluded := make(map[string]struct{}, len(c.CoinSource.ExcludedCoins))
	for _, symbol := range c.CoinSource.ExcludedCoins {
		if key := strings.ToUpper(strings.TrimSpace(symbol)); key != "" {
			excluded[key] = struct{}{}
		}
	}
	count := 0
	for _, symbol := range c.CoinSource.StaticCoins {
		if _, skip := excluded[strings.ToUpper(strings.TrimSpace(symbol))]; !skip {
			count++
		}
	}
	if count <= 0 {
		count = 3 // no static selection: the engine falls back to the dynamic candidate list
	}
	return count
}

// getEffectiveTimeframeCount returns the number of timeframes that will be fetched and rendered.
// GetWithTimeframes prepends the primary timeframe when it is missing from the selection.
func (c *StrategyConfig) getEffectiveTimeframeCount() int {
	selected := c.Indicators.Klines.SelectedTimeframes
	primary := c.Indicators.Klines.PrimaryTimeframe
	if len(selected) > 0 {
		count := len(selected)
		if primary != "" {
			for _, tf := range selected {
				if tf == primary {
					return count
				}
			}
			count++ // primary timeframe is fetched and rendered in addition to the selection
		}
		return count
	}
	count := 1
	if c.Indicators.Klines.LongerTimeframe != "" {
		count++
	}
	return count
}

// ============================================================================
// One-shot strategy v2 migration
// ============================================================================

const strategyV2MigrationID = "strategy_v2_market_reference"

func init() {
	RegisterMigration(Migration{
		ID:     strategyV2MigrationID,
		Backup: backupStrategyConfigs,
		Run:    migrateStrategyConfigsV2,
	})
}

type strategyConfigBackup struct {
	MigrationID string    `gorm:"column:migration_id;primaryKey"`
	StrategyID  string    `gorm:"column:strategy_id;primaryKey"`
	Config      string    `gorm:"column:config"`
	BackedUpAt  time.Time `gorm:"column:backed_up_at"`
}

func (strategyConfigBackup) TableName() string { return "strategy_config_backup" }

// backupStrategyConfigs copies every raw strategy config before conversion. It
// runs outside the conversion transaction so the original rows survive a failed
// or interrupted migration. Re-running inserts no duplicates.
func backupStrategyConfigs(db *gorm.DB) error {
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS strategy_config_backup (
		migration_id TEXT NOT NULL,
		strategy_id TEXT NOT NULL,
		config TEXT NOT NULL,
		backed_up_at TIMESTAMP NOT NULL,
		PRIMARY KEY (migration_id, strategy_id)
	)`).Error; err != nil {
		return err
	}
	var rows []Strategy
	if err := db.Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	backups := make([]strategyConfigBackup, 0, len(rows))
	now := time.Now().UTC()
	for _, row := range rows {
		backups = append(backups, strategyConfigBackup{
			MigrationID: strategyV2MigrationID,
			StrategyID:  row.ID,
			Config:      row.Config,
			BackedUpAt:  now,
		})
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&backups).Error
}

// migrateStrategyConfigsV2 converts every stored strategy to v2 and then
// verifies every row before the transaction commits.
func migrateStrategyConfigsV2(tx *gorm.DB) (int64, error) {
	var rows []Strategy
	if err := tx.Find(&rows).Error; err != nil {
		return 0, err
	}
	var converted int64
	for _, row := range rows {
		next, changed, err := migrateStrategyConfigJSON(row.Config)
		if err != nil {
			return converted, fmt.Errorf("strategy %s (user %s): %w", row.ID, row.UserID, err)
		}
		if !changed {
			continue
		}
		// UpdateColumn keeps updated_at and every non-config field untouched.
		if err := tx.Model(&Strategy{}).Where("id = ?", row.ID).UpdateColumn("config", next).Error; err != nil {
			return converted, err
		}
		converted++
	}
	var after []Strategy
	if err := tx.Find(&after).Error; err != nil {
		return converted, err
	}
	for _, row := range after {
		if _, err := ParseStrategyConfigV2([]byte(row.Config)); err != nil {
			return converted, fmt.Errorf("strategy %s (user %s) failed v2 verification: %w", row.ID, row.UserID, err)
		}
	}
	return converted, nil
}

// migrateStrategyConfigJSON converts one raw config. It returns changed=false
// for an already valid v2 row so a re-run leaves it untouched.
func migrateStrategyConfigJSON(raw string) (string, bool, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &probe); err != nil {
		return "", false, fmt.Errorf("config is not valid JSON: %w", err)
	}
	if probe == nil {
		return "", false, fmt.Errorf("config is null")
	}
	if rawVersion, ok := probe["schema_version"]; ok {
		var version int
		if err := json.Unmarshal(rawVersion, &version); err != nil {
			return "", false, fmt.Errorf("schema_version is not an integer")
		}
		if version != StrategySchemaVersion {
			return "", false, fmt.Errorf("unsupported schema_version %d", version)
		}
		if _, err := ParseStrategyConfigV2([]byte(raw)); err != nil {
			return "", false, err
		}
		return raw, false, nil
	}
	if _, ok := probe["market_reference"]; ok {
		return "", false, fmt.Errorf("market_reference without schema_version %d", StrategySchemaVersion)
	}

	strategyType := ""
	if rawType, ok := probe["strategy_type"]; ok {
		if err := json.Unmarshal(rawType, &strategyType); err != nil {
			return "", false, fmt.Errorf("strategy_type is not a string")
		}
	}
	isGrid := strategyType == "grid_trading"
	if rawGrid, ok := probe["grid_config"]; ok && string(rawGrid) != "null" {
		if strategyType == "ai_trading" {
			return "", false, fmt.Errorf("ai strategy also contains grid_config")
		}
		isGrid = true
	}

	if isGrid {
		if _, ok := probe["ai_config"]; ok {
			return "", false, fmt.Errorf("grid strategy also contains ai_config")
		}
		for _, field := range legacyStrategyConfigFields {
			if _, ok := probe[field]; ok {
				return "", false, fmt.Errorf("grid strategy contains AI field %q", field)
			}
		}
		probe["schema_version"] = json.RawMessage("2")
		probe["market_reference"] = json.RawMessage("[]")
		probe["strategy_type"] = json.RawMessage(`"grid_trading"`)
		out, err := json.Marshal(probe)
		return string(out), true, err
	}
	delete(probe, "grid_config")

	aiConfig := map[string]json.RawMessage{}
	if rawAI, ok := probe["ai_config"]; ok {
		if err := json.Unmarshal(rawAI, &aiConfig); err != nil {
			return "", false, fmt.Errorf("ai_config is not an object")
		}
		if aiConfig == nil {
			return "", false, fmt.Errorf("ai_config is null")
		}
	}
	for _, key := range []string{"coin_source", "indicators", "custom_prompt", "risk_control", "prompt_sections"} {
		value, ok := probe[key]
		if !ok {
			continue
		}
		if existing, exists := aiConfig[key]; exists {
			if !bytes.Equal(existing, value) {
				return "", false, fmt.Errorf("conflicting %s in ai_config and top level", key)
			}
		} else {
			aiConfig[key] = value
		}
		delete(probe, key)
	}

	var references []string
	if rawContext, ok := probe["market_context"]; ok {
		converted, err := migrateMarketContext(rawContext)
		if err != nil {
			return "", false, err
		}
		references = converted
		delete(probe, "market_context")
	}
	if rawContext, ok := aiConfig["market_context"]; ok {
		converted, err := migrateMarketContext(rawContext)
		if err != nil {
			return "", false, err
		}
		if len(references) > 0 && !equalStringSets(references, converted) {
			return "", false, fmt.Errorf("conflicting market_context in ai_config and top level")
		}
		references = converted
		delete(aiConfig, "market_context")
	}
	if len(aiConfig) > 0 {
		rawAI, err := json.Marshal(aiConfig)
		if err != nil {
			return "", false, err
		}
		probe["ai_config"] = rawAI
	} else {
		delete(probe, "ai_config")
	}
	probe["schema_version"] = json.RawMessage("2")
	rawReferences, err := json.Marshal(NormalizeMarketReference(references))
	if err != nil {
		return "", false, err
	}
	probe["market_reference"] = rawReferences
	if _, ok := probe["strategy_type"]; !ok {
		probe["strategy_type"] = json.RawMessage(`"ai_trading"`)
	}
	out, err := json.Marshal(probe)
	return string(out), true, err
}

// migrateMarketContext converts the pre-v2 three switches into v2 items.
// news_sentiment maps to exactly btc_news, btc_social and gate_announcements.
func migrateMarketContext(raw json.RawMessage) ([]string, error) {
	var context map[string]json.RawMessage
	if err := json.Unmarshal(raw, &context); err != nil {
		return nil, fmt.Errorf("market_context is not an object")
	}
	if context == nil {
		return nil, fmt.Errorf("market_context is null")
	}
	for key := range context {
		switch key {
		case "overview", "fear_greed", "news_sentiment":
		default:
			return nil, fmt.Errorf("unknown market_context key %q", key)
		}
	}
	boolField := func(key string) (bool, error) {
		value, ok := context[key]
		if !ok {
			return false, nil
		}
		if string(value) == "null" {
			return false, fmt.Errorf("market_context.%s is null", key)
		}
		var enabled bool
		if err := json.Unmarshal(value, &enabled); err != nil {
			return false, fmt.Errorf("market_context.%s is not a boolean", key)
		}
		return enabled, nil
	}
	overview, err := boolField("overview")
	if err != nil {
		return nil, err
	}
	fearGreed, err := boolField("fear_greed")
	if err != nil {
		return nil, err
	}
	newsSentiment, err := boolField("news_sentiment")
	if err != nil {
		return nil, err
	}
	references := []string{}
	if overview {
		references = append(references, "overview")
	}
	if fearGreed {
		references = append(references, "fear_greed")
	}
	if newsSentiment {
		references = append(references, "btc_news", "btc_social", "gate_announcements")
	}
	return references, nil
}

func equalStringSets(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	counts := make(map[string]int, len(left))
	for _, value := range left {
		counts[value]++
	}
	for _, value := range right {
		counts[value]--
		if counts[value] < 0 {
			return false
		}
	}
	return true
}

// RestoreStrategyConfigBackup restores the raw configs saved by a migration and
// clears its completion marker so the next startup converts them again. It
// refuses to run once any new-writer table contains rows (forward repair only).
func RestoreStrategyConfigBackup(db *gorm.DB, migrationID string) (int64, error) {
	safety, err := CheckRollbackSafety(db)
	if err != nil {
		return 0, err
	}
	if !safety.SafeToRollback {
		return 0, fmt.Errorf("%w: %v", ErrForwardRepairRequired, safety.NewWrites)
	}
	var rows []strategyConfigBackup
	if err := db.Where("migration_id = ?", migrationID).Find(&rows).Error; err != nil {
		return 0, err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		for _, row := range rows {
			if err := tx.Model(&Strategy{}).Where("id = ?", row.StrategyID).UpdateColumn("config", row.Config).Error; err != nil {
				return err
			}
		}
		return tx.Exec("DELETE FROM schema_migrations WHERE id = ?", migrationID).Error
	})
	return int64(len(rows)), err
}
