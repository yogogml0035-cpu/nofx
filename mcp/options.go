package mcp

import (
	"net/http"
	"time"
)

// ClientOption client option function (Functional Options pattern)
type ClientOption func(*Config)

// ============================================================
// Dependency Injection Options
// ============================================================

// WithLogger sets custom logger
//
// Usage example:
//
//	client := mcp.NewClient(mcp.WithLogger(customLogger))
func WithLogger(logger Logger) ClientOption {
	return func(c *Config) {
		c.Logger = logger
	}
}

// WithHTTPClient sets custom HTTP client.
//
// WARNING: The default client uses security.SafeHTTPClient() with SSRF protection
// (blocks private IPs, cloud metadata, validates redirects). Overriding it bypasses
// these protections. Only use in tests or with a client providing equivalent safeguards.
//
// Usage example:
//
//	httpClient := &http.Client{Timeout: 60 * time.Second}
//	client := mcp.NewClient(mcp.WithHTTPClient(httpClient))
func WithHTTPClient(client *http.Client) ClientOption {
	return func(c *Config) {
		c.HTTPClient = client
	}
}

// ============================================================
// Timeout and Retry Options
// ============================================================

// WithTimeout sets request timeout duration
//
// Usage example:
//
//	client := mcp.NewClient(mcp.WithTimeout(60 * time.Second))
func WithTimeout(timeout time.Duration) ClientOption {
	return func(c *Config) {
		c.Timeout = timeout
		c.HTTPClient.Timeout = timeout
	}
}

// WithMaxRetries sets maximum retry count
//
// Usage example:
//
//	client := mcp.NewClient(mcp.WithMaxRetries(5))
func WithMaxRetries(maxRetries int) ClientOption {
	return func(c *Config) {
		c.MaxRetries = maxRetries
	}
}

// WithRetryWaitBase sets base retry wait duration
//
// Usage example:
//
//	client := mcp.NewClient(mcp.WithRetryWaitBase(3 * time.Second))
func WithRetryWaitBase(waitTime time.Duration) ClientOption {
	return func(c *Config) {
		c.RetryWaitBase = waitTime
	}
}

// ============================================================
// AI Parameter Options
// ============================================================

// WithMaxTokens sets maximum token count
//
// Usage example:
//
//	client := mcp.NewClient(mcp.WithMaxTokens(4000))
func WithMaxTokens(maxTokens int) ClientOption {
	return func(c *Config) {
		if maxTokens > 0 {
			c.MaxTokens = maxTokens
			c.MaxTokensRequested = maxTokens
			c.MaxTokensIsCap = true
		}
	}
}

// WithReasoningEffort sets the provider's native reasoning effort. The five
// canonical levels are low/medium/high/xhigh/max; each provider receives the
// closest value it documents (Anthropic gets a thinking-token budget instead of
// a reasoning_effort field). An empty or unknown value leaves the provider
// default untouched.
func WithReasoningEffort(effort string) ClientOption {
	return func(c *Config) {
		c.ReasoningEffort = NormalizeReasoningEffort(effort)
	}
}

// WithMaxContext sets the model's max context window in tokens.
// When set (> 0), the client will automatically truncate oldest non-system
// messages if the estimated token count exceeds this limit.
//
// Usage example:
//
//	client := mcp.NewClient(mcp.WithMaxContext(1000000)) // 1M model window
func WithMaxContext(maxContext int) ClientOption {
	return func(c *Config) {
		c.MaxContext = maxContext
	}
}

// WithContextWindow records the resolved context window of the configured
// model. kernel.CheckPromptBudget reads this value so the runtime gate and the
// start precheck use the same number. A zero value leaves the field unset; the
// gate then falls back to the global default.
func WithContextWindow(contextWindow int) ClientOption {
	return func(c *Config) {
		c.ContextWindow = contextWindow
	}
}

// WithMaxOutputTokens records the resolved completion ceiling of the configured
// model. A zero value leaves the field unset; the gate then falls back to the
// global default.
func WithMaxOutputTokens(maxOutputTokens int) ClientOption {
	return func(c *Config) {
		c.MaxOutputTokens = maxOutputTokens
	}
}

// WithTemperature sets temperature parameter
//
// Usage example:
//
//	client := mcp.NewClient(mcp.WithTemperature(0.7))
func WithTemperature(temperature float64) ClientOption {
	return func(c *Config) {
		c.Temperature = temperature
	}
}

// ============================================================
// Provider Configuration Options
// ============================================================

// WithAPIKey sets API Key
func WithAPIKey(apiKey string) ClientOption {
	return func(c *Config) {
		c.APIKey = apiKey
	}
}

// WithBaseURL sets base URL
func WithBaseURL(baseURL string) ClientOption {
	return func(c *Config) {
		c.BaseURL = baseURL
	}
}

// WithModel sets model name
func WithModel(model string) ClientOption {
	return func(c *Config) {
		c.Model = model
	}
}

// WithProvider sets provider
func WithProvider(provider string) ClientOption {
	return func(c *Config) {
		c.Provider = provider
	}
}

// WithAPIProtocol sets the wire protocol the client speaks. An empty value is
// kept as-is so a stored model row without a protocol fails closed instead of
// being repaired with the raw default.
func WithAPIProtocol(p APIProtocol) ClientOption {
	return func(c *Config) {
		c.Protocol = p
	}
}

// WithUseFullURL sets whether to use full URL
func WithUseFullURL(useFullURL bool) ClientOption {
	return func(c *Config) {
		c.UseFullURL = useFullURL
	}
}

// ============================================================
// Combined Options (Convenience Methods)
// ============================================================

// WithDeepSeekConfig sets DeepSeek configuration
//
// Usage example:
//
//	client := mcp.NewClient(mcp.WithDeepSeekConfig("sk-xxx"))
func WithDeepSeekConfig(apiKey string) ClientOption {
	return func(c *Config) {
		c.Provider = ProviderDeepSeek
		c.APIKey = apiKey
		c.BaseURL = DefaultDeepSeekBaseURL
		c.Model = DefaultDeepSeekModel
	}
}

// WithQwenConfig sets Qwen configuration
//
// Usage example:
//
//	client := mcp.NewClient(mcp.WithQwenConfig("sk-xxx"))
func WithQwenConfig(apiKey string) ClientOption {
	return func(c *Config) {
		c.Provider = ProviderQwen
		c.APIKey = apiKey
		c.BaseURL = DefaultQwenBaseURL
		c.Model = DefaultQwenModel
	}
}

// WithMiniMaxConfig sets MiniMax configuration
//
// Usage example:
//
//	client := mcp.NewClient(mcp.WithMiniMaxConfig("sk-xxx"))
func WithMiniMaxConfig(apiKey string) ClientOption {
	return func(c *Config) {
		c.Provider = ProviderMiniMax
		c.APIKey = apiKey
		c.BaseURL = DefaultMiniMaxBaseURL
		c.Model = DefaultMiniMaxModel
	}
}
