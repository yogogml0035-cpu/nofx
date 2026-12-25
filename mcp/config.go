package mcp

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"nofx/logger"
	"nofx/security"
)

// APIProtocol is the wire protocol a model speaks. It is persisted per model
// row (store.AIModel.APIProtocol) and dispatched by the client; it is never
// inferred from the provider name at runtime.
type APIProtocol string

const (
	APIProtocolOpenAIResponses       APIProtocol = "openai_responses"
	APIProtocolOpenAIChatCompletions APIProtocol = "openai_chat_completions"
	APIProtocolAnthropicMessages     APIProtocol = "anthropic_messages"
)

// ValidateAPIProtocol is the single provider/protocol matrix shared by store
// writes and the api/agent layers. Empty and unknown values are rejected;
// anthropic_messages is exclusive to claude and claude accepts nothing else.
func ValidateAPIProtocol(provider string, p APIProtocol) error {
	isClaude := strings.EqualFold(strings.TrimSpace(provider), ProviderClaude)
	switch p {
	case "":
		return fmt.Errorf("api_protocol is required")
	case APIProtocolAnthropicMessages:
		if !isClaude {
			return fmt.Errorf("api_protocol %q is only valid for provider %q, not %q", p, ProviderClaude, provider)
		}
	case APIProtocolOpenAIResponses, APIProtocolOpenAIChatCompletions:
		if isClaude {
			return fmt.Errorf("provider %q only supports api_protocol %q, not %q", ProviderClaude, APIProtocolAnthropicMessages, p)
		}
	default:
		return fmt.Errorf("unknown api_protocol %q: expected %s, %s or %s", p,
			APIProtocolOpenAIResponses, APIProtocolOpenAIChatCompletions, APIProtocolAnthropicMessages)
	}
	return nil
}

// DefaultAPIProtocol resolves the protocol a row gets when none was supplied:
// openai -> openai_responses, claude -> anthropic_messages, every other
// provider -> openai_chat_completions. Creates and the one-shot migration
// backfill both use it; runtime reads never do.
func DefaultAPIProtocol(provider string) APIProtocol {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case ProviderOpenAI:
		return APIProtocolOpenAIResponses
	case ProviderClaude:
		return APIProtocolAnthropicMessages
	default:
		return APIProtocolOpenAIChatCompletions
	}
}

// Config client configuration (centralized management of all configurations)
type Config struct {
	// Provider configuration
	Provider string
	APIKey   string
	BaseURL  string
	Model    string
	// Protocol is the wire protocol for this client. Raw clients default to
	// chat completions; model-backed clients carry the persisted row value.
	Protocol APIProtocol

	// Behavior configuration
	MaxTokens int
	// MaxTokensRequested is the pre-cap budget requested by AI_MAX_TOKENS or
	// WithMaxTokens. MaxTokens is the effective value after model/env/explicit
	// caps; this field lets budget diagnostics show how much was requested.
	MaxTokensRequested int
	// MaxTokensIsCap marks MaxTokens as an upper bound (AI_MAX_TOKENS was set,
	// or WithMaxTokens was used). When false, MaxTokens is only the base budget
	// and the reasoning-effort floor may raise it, still clamped by the model's
	// MaxOutputTokens.
	MaxTokensIsCap  bool
	MaxContext      int // Model's max context window in tokens (0 = no limit)
	ContextWindow   int // Configured model context window used by the budget gate (0 = unknown)
	MaxOutputTokens int // Configured model completion ceiling used by the budget gate (0 = unknown)
	Temperature     float64
	UseFullURL      bool
	ReasoningEffort string // Canonical effort: low/medium/high/xhigh/max ("" = provider default)

	// Retry configuration
	MaxRetries      int
	RetryWaitBase   time.Duration
	RetryableErrors []string

	// Timeout configuration
	Timeout time.Duration

	// Dependency injection
	Logger     Logger
	HTTPClient *http.Client
}

// DefaultConfig returns default configuration
func DefaultConfig() *Config {
	maxTokens, maxTokensFromEnv := getEnvIntWithPresence("AI_MAX_TOKENS", 8000)
	return &Config{
		// Thinking models spend part of this budget on reasoning before emitting
		// the answer, so a 2000-token cap can leave Content empty with
		// finish_reason=length. 8000 is the value every deployment compose file
		// already uses; keep the code default in sync so a stack that does not
		// inject AI_MAX_TOKENS still has room for reasoning + decision.
		MaxTokens:          maxTokens,
		MaxTokensRequested: maxTokens,
		MaxTokensIsCap:     maxTokensFromEnv,
		Temperature:        MCPClientTemperature,
		Protocol:           APIProtocolOpenAIChatCompletions,
		MaxRetries:         MaxRetryTimes,
		RetryWaitBase:      2 * time.Second,
		Timeout:            DefaultTimeout,
		RetryableErrors:    retryableErrors,

		// Default dependencies (use global logger)
		Logger:     logger.NewMCPLogger(),
		HTTPClient: security.SafeHTTPClient(DefaultTimeout),
	}
}

// getEnvInt reads integer from environment variable, returns default value if failed
func getEnvInt(key string, defaultValue int) int {
	value, _ := getEnvIntWithPresence(key, defaultValue)
	return value
}

// getEnvIntWithPresence also reports whether a positive value was supplied. A
// configured AI_MAX_TOKENS is an upper bound, not just a base budget.
func getEnvIntWithPresence(key string, defaultValue int) (int, bool) {
	if val := os.Getenv(key); val != "" {
		if parsed, err := strconv.Atoi(val); err == nil && parsed > 0 {
			return parsed, true
		}
	}
	return defaultValue, false
}

// getEnvString reads string from environment variable, returns default value if empty
func getEnvString(key string, defaultValue string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultValue
}
