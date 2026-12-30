package agent

import (
	"fmt"
	"regexp"
	"strings"

	"nofx/crypto"
	"nofx/mcp"
	"nofx/security"
	"nofx/store"
)

type ConfigValidationResult struct {
	Warnings []string
}

type ConfigValidator interface {
	Validate() error
}

var (
	openAIAPIKeyPattern    = regexp.MustCompile(`^sk-[A-Za-z0-9\-_]{4,}$`)
	genericAPIKeyPattern   = regexp.MustCompile(`^[A-Za-z0-9_\-]{8,}$`)
	hexCredentialPattern   = regexp.MustCompile(`^(0x)?[A-Fa-f0-9]{16,}$`)
	supportedModelProvider = map[string]struct{}{
		"openai": {}, "deepseek": {}, "claude": {}, "gemini": {}, "qwen": {}, "kimi": {}, "grok": {}, "minimax": {},
	}
)

const (
	manualTraderScanIntervalMin = 3
	manualTraderScanIntervalMax = 60
	manualTraderInitialBalance  = 100.0
	manualLighterAPIKeyIndexMin = 0
	manualLighterAPIKeyIndexMax = 255
)

type modelConfigValidator struct {
	provider        string
	enabled         bool
	apiKey          string
	customAPIURL    string
	customModelName string
	modelID         string
	apiProtocol     string
}

func (v modelConfigValidator) Validate() error {
	provider := strings.ToLower(strings.TrimSpace(v.provider))
	if provider == "" {
		return fmt.Errorf("provider is required")
	}
	if _, ok := supportedModelProvider[provider]; !ok {
		return fmt.Errorf("unsupported provider: %s", provider)
	}
	if trimmed := strings.TrimSpace(v.customAPIURL); trimmed != "" {
		if err := security.ValidateURL(strings.TrimSuffix(trimmed, "#")); err != nil {
			return fmt.Errorf("invalid custom_api_url: %w", err)
		}
	}
	if v.enabled {
		candidate := store.AIModel{
			Provider:        provider,
			Enabled:         true,
			APIKey:          crypto.EncryptedString(v.apiKey),
			CustomAPIURL:    v.customAPIURL,
			CustomModelName: v.customModelName,
			APIProtocol:     v.apiProtocol,
		}
		// A create form has no stored protocol yet; it gets the provider default
		// exactly like the row the store will create. An existing row must pass
		// its stored value so a legacy empty protocol fails closed here too.
		if candidate.APIProtocol == "" {
			candidate.APIProtocol = string(mcp.DefaultAPIProtocol(provider))
		}
		if !candidate.Usable() {
			return fmt.Errorf("cannot enable model config before a usable API key, URL, and model are configured")
		}
	}
	if provider == "openai" && strings.TrimSpace(v.apiKey) != "" && !openAIAPIKeyPattern.MatchString(strings.TrimSpace(v.apiKey)) {
		return fmt.Errorf("OpenAI API Key format looks invalid")
	}
	return nil
}

type exchangeConfigValidator struct {
	exchangeType            string
	enabled                 bool
	apiKey                  string
	secretKey               string
	passphrase              string
	asterUser               string
	asterSigner             string
	asterPrivateKey         string
	lighterWalletAddr       string
	lighterPrivateKey       string
	lighterAPIKeyPrivateKey string
}

func (v exchangeConfigValidator) Validate() error {
	exchangeType := strings.ToLower(strings.TrimSpace(v.exchangeType))
	if exchangeType == "" {
		return fmt.Errorf("exchange_type is required")
	}
	if trimmed := strings.TrimSpace(v.apiKey); trimmed != "" && !genericAPIKeyPattern.MatchString(trimmed) {
		return fmt.Errorf("API Key format looks invalid")
	}
	if trimmed := strings.TrimSpace(v.secretKey); trimmed != "" && !genericAPIKeyPattern.MatchString(trimmed) && !hexCredentialPattern.MatchString(trimmed) {
		return fmt.Errorf("Secret format looks invalid")
	}
	if v.enabled {
		missing := store.MissingRequiredExchangeCredentialFields(
			exchangeType,
			v.apiKey,
			v.secretKey,
			v.passphrase,
			v.asterUser,
			v.asterSigner,
			v.asterPrivateKey,
			v.lighterWalletAddr,
			v.lighterAPIKeyPrivateKey,
		)
		if len(missing) > 0 {
			return fmt.Errorf("cannot enable exchange config before required fields are complete: %s", strings.Join(missing, ", "))
		}
	}
	return nil
}

type traderBindingValidator struct {
	store       *store.Store
	storeUserID string
	aiModelID   string
	exchangeID  string
	strategyID  string
}

func (v traderBindingValidator) Validate() error {
	if v.store == nil {
		return fmt.Errorf("store unavailable")
	}
	if strings.TrimSpace(v.aiModelID) == "" {
		return fmt.Errorf("ai_model_id is required")
	}
	if strings.TrimSpace(v.exchangeID) == "" {
		return fmt.Errorf("exchange_id is required")
	}
	model, err := v.store.AIModel().GetOwned(v.storeUserID, strings.TrimSpace(v.aiModelID))
	if err != nil {
		return fmt.Errorf("invalid ai_model_id: %w", err)
	}
	if !model.Enabled {
		return fmt.Errorf("ai model is disabled")
	}
	if !model.Usable() {
		return fmt.Errorf("ai model config is incomplete")
	}
	exchange, err := v.store.Exchange().GetByID(v.storeUserID, strings.TrimSpace(v.exchangeID))
	if err != nil {
		return fmt.Errorf("invalid exchange_id: %w", err)
	}
	if !exchange.Enabled {
		return fmt.Errorf("exchange is disabled")
	}
	if err := (exchangeConfigValidator{
		exchangeType:            exchange.ExchangeType,
		enabled:                 exchange.Enabled,
		apiKey:                  strings.TrimSpace(string(exchange.APIKey)),
		secretKey:               strings.TrimSpace(string(exchange.SecretKey)),
		passphrase:              strings.TrimSpace(string(exchange.Passphrase)),
		asterUser:               exchange.AsterUser,
		asterSigner:             exchange.AsterSigner,
		asterPrivateKey:         strings.TrimSpace(string(exchange.AsterPrivateKey)),
		lighterWalletAddr:       exchange.LighterWalletAddr,
		lighterPrivateKey:       strings.TrimSpace(string(exchange.LighterPrivateKey)),
		lighterAPIKeyPrivateKey: strings.TrimSpace(string(exchange.LighterAPIKeyPrivateKey)),
	}).Validate(); err != nil {
		return fmt.Errorf("exchange config is incomplete: %w", err)
	}
	if trimmed := strings.TrimSpace(v.strategyID); trimmed != "" {
		if _, err := v.store.Strategy().Get(v.storeUserID, trimmed); err != nil {
			return fmt.Errorf("invalid strategy_id: %w", err)
		}
	}
	return nil
}

func formatRiskControlRefusalPrompt(lang string, warnings []string, confirmLabel string) string {
	if len(warnings) == 0 {
		return ""
	}
	if lang == "zh" {
		lines := []string{
			"这些配置超出了手动面板允许的范围，本次不会按你给的原值直接保存：",
		}
		for _, warning := range warnings {
			lines = append(lines, "- "+warning)
		}
		lines = append(lines, fmt.Sprintf("如果接受当前安全范围，回复“%s”；也可以继续告诉我你想怎么改。", confirmLabel))
		return strings.Join(lines, "\n")
	}
	lines := []string{
		"Some values were outside the manual editor limits, so I did not save the original request as-is:",
	}
	for _, warning := range warnings {
		lines = append(lines, "- "+warning)
	}
	lines = append(lines, fmt.Sprintf("Reply %q to accept these safe values, or keep refining the draft.", confirmLabel))
	return strings.Join(lines, "\n")
}
