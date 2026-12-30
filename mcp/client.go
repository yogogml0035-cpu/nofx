package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	ProviderCustom = "custom"

	MCPClientTemperature = 0.5
)

var (
	DefaultTimeout = 120 * time.Second

	MaxRetryTimes = 3

	retryableErrors = []string{
		"eof",
		"timeout",
		"client.timeout",
		"context deadline exceeded",
		"awaiting headers",
		"tls handshake timeout",
		"connection reset",
		"connection refused",
		"temporary failure",
		"no such host",
		"stream error",   // HTTP/2 stream error
		"internal_error", // Server internal error
		"status 429",     // Rate limit / upstream gateway throttling
		"rate_limit_error",
		"upstream_empty_output",
		"status 500", // Internal Server Error
		"status 502", // Bad Gateway
		"status 503", // Service Unavailable
		"status 504", // Gateway Timeout
		"status 520", // Cloudflare origin error
		"status 524", // Cloudflare timeout
	}

	// TokenUsageCallback is called after each AI request with token usage info
	TokenUsageCallback func(usage TokenUsage)
)

// TokenUsage represents token usage from AI API response
type TokenUsage struct {
	Provider         string // native provider name
	Model            string
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
}

// Channel returns the payment channel category for telemetry.
func (u TokenUsage) Channel() string {
	return "native"
}

// Client AI API configuration
type Client struct {
	Provider   string
	APIKey     string
	BaseURL    string
	Model      string
	UseFullURL bool // Whether to use full URL (without appending /chat/completions)
	MaxTokens  int  // Maximum tokens for AI response

	// ContextWindow and MaxOutputTokens are the resolved model capability from
	// the model configuration. 0 means "not supplied"; the budget gate falls
	// back to the global defaults in that case.
	ContextWindow   int
	MaxOutputTokens int

	HTTPClient *http.Client // Exported for sub-packages
	Log        Logger       // Exported for sub-packages
	Cfg        *Config      // Exported for sub-packages

	// Hooks are used to implement dynamic dispatch (polymorphism)
	// When provider.DeepSeekClient embeds Client, Hooks point to DeepSeekClient
	// This way methods called in Call() are automatically dispatched to the overridden version
	Hooks ClientHooks

	// lastResponse 是最近一次解析到的 provider 响应（usage/request ID/finish reason），
	// 供交易路径持久化用量（Item #31 / A8）。同一 client 由单条 trader 串行使用。
	lastResponseMu sync.Mutex
	lastResponse   *LLMResponse
	// lastAttempts / lastCallError 记录本次逻辑调用的实际尝试次数与最后错误（Item #31 / A8）。
	lastAttempts  int
	lastCallError string
	// lastAttemptRecords 记录本次逻辑调用每个 attempt 的独立留痕（A8：重试的每个 attempt
	// 分别持久化，而不是只保留最后一次结果 + 次数）。
	lastAttemptRecords []CallAttemptRecord
}

// CallAttemptRecord 是一次实际 HTTP attempt 的留痕（Item #31 / A8）。
type CallAttemptRecord struct {
	Attempt          int
	StartedAt        time.Time
	EndedAt          time.Time
	DurationMs       int64
	Result           string // success / error / timeout
	ErrorMessage     string
	RequestHash      string
	ResponseHash     string
	RequestID        string
	FinishReason     string
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	ReasoningTokens  int
	CachedTokens     int
	UsagePresent     bool
	UsageSource      string
	RawUsageSummary  string
}

// New creates default client (backward compatible)
//
// Deprecated: Recommend using NewClient(...opts) for better flexibility
func New() AIClient {
	return NewClient()
}

// NewClient creates client (supports options pattern)
//
// Usage examples:
//
//	// Basic usage (backward compatible)
//	client := mcp.NewClient()
//
//	// Custom logger
//	client := mcp.NewClient(mcp.WithLogger(customLogger))
//
//	// Custom timeout
//	client := mcp.NewClient(mcp.WithTimeout(60*time.Second))
//
//	// Combine multiple options
//	client := mcp.NewClient(
//	    mcp.WithDeepSeekConfig("sk-xxx"),
//	    mcp.WithLogger(customLogger),
//	    mcp.WithTimeout(60*time.Second),
//	)
func NewClient(opts ...ClientOption) AIClient {
	// 1. Create default config
	cfg := DefaultConfig()

	// 2. Apply user options
	for _, opt := range opts {
		opt(cfg)
	}

	// 3. Create client instance
	client := &Client{
		Provider:        cfg.Provider,
		APIKey:          cfg.APIKey,
		BaseURL:         cfg.BaseURL,
		Model:           cfg.Model,
		MaxTokens:       cfg.MaxTokens,
		ContextWindow:   cfg.ContextWindow,
		MaxOutputTokens: cfg.MaxOutputTokens,
		UseFullURL:      cfg.UseFullURL,
		HTTPClient:      cfg.HTTPClient,
		Log:             cfg.Logger,
		Cfg:             cfg,
	}

	// 4. Set default Provider (if not set)
	if client.Provider == "" {
		client.Provider = ProviderDeepSeek
		client.BaseURL = DefaultDeepSeekBaseURL
		client.Model = DefaultDeepSeekModel
	}

	// 5. Resolve the effective request output budget. Reasoning and answer share
	// max_tokens, so the effort floor raises the base budget — but only up to the
	// configured caps: AI_MAX_TOKENS / an explicit WithMaxTokens, and the model's
	// max_output_tokens. The floor never raises above a cap.
	effectiveOutput := EffectiveOutputTokenBudgetConfig(cfg, cfg.ReasoningEffort)
	cfg.MaxTokens = effectiveOutput
	client.MaxTokens = effectiveOutput

	// 6. Set hooks to point to self
	client.Hooks = client

	return client
}

// SetCustomAPI sets custom OpenAI-compatible API
func (client *Client) SetAPIKey(apiKey, apiURL, customModel string) {
	client.Provider = ProviderCustom
	client.APIKey = apiKey
	client.SetBaseURL(apiURL)
	client.Model = customModel
}

// SetBaseURL stores the endpoint and applies the shared "#" rule: a trailing
// "#" marks a complete URL, so BuildUrl returns it verbatim instead of
// appending the protocol path. Every provider's SetAPIKey goes through here.
func (client *Client) SetBaseURL(apiURL string) {
	client.BaseURL = strings.TrimSuffix(apiURL, "#")
	client.UseFullURL = strings.HasSuffix(apiURL, "#")
}

func (client *Client) SetTimeout(timeout time.Duration) {
	client.HTTPClient.Timeout = timeout
}

// ErrRequestNotSent marks a failure that happened before any byte of the
// request reached the transport: a missing key, a request that could not be
// built, or a connection that was never established. A request that was
// written and then cut or timed out does not carry it, so its receipt stays
// unknown (AC-10).
var ErrRequestNotSent = errors.New("mcp: request was not sent")

// NotSent wraps a pre-send failure so callers can tell it from a request that
// was written without a receipt. The wrapped message is unchanged.
func NotSent(err error) error {
	if err == nil {
		return nil
	}
	return &notSentError{err: err}
}

type notSentError struct{ err error }

func (e *notSentError) Error() string        { return e.err.Error() }
func (e *notSentError) Unwrap() error        { return e.err }
func (e *notSentError) Is(target error) bool { return target == ErrRequestNotSent }

// maybeStripNotSent clears ErrRequestNotSent once any earlier attempt in the
// same logical call may have been written, so a later pre-send failure cannot
// misclassify the whole call as not_sent.
func maybeStripNotSent(err error, allAttemptsNotSent bool) error {
	if err == nil || allAttemptsNotSent || !errors.Is(err, ErrRequestNotSent) {
		return err
	}
	return errors.New(err.Error())
}

// isDialFailure reports whether err comes from the dial phase, where no
// request byte can have been written.
func isDialFailure(err error) bool {
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr != nil && opErr.Op == "dial" {
		return true
	}
	// shortcut: the SSRF dial guard in security.SafeHTTPClient returns an
	// untyped error, so only its dial-stage message prefixes are matched here
	// (excluding "redirect blocked", which runs after the request was written);
	// upgrade to a typed error when that package can change.
	var urlErr *url.Error
	if !errors.As(err, &urlErr) || urlErr == nil || urlErr.Err == nil {
		return false
	}
	msg := urlErr.Err.Error()
	return strings.HasPrefix(msg, "SSRF protection: failed to resolve host ") ||
		strings.HasPrefix(msg, "SSRF protection: blocked connection to private IP ")
}

// CallWithMessages template method - fixed retry flow (cannot be overridden)
func (client *Client) CallWithMessages(systemPrompt, userPrompt string) (string, error) {
	if client.APIKey == "" {
		return "", NotSent(fmt.Errorf("AI API key not set, please call SetAPIKey first"))
	}

	client.resetCallTrace()
	requestHash := hashText(systemPrompt + "\n" + userPrompt)

	// Fixed retry flow
	var lastErr error
	allAttemptsNotSent := true
	maxRetries := client.Cfg.MaxRetries

	for attempt := 1; attempt <= maxRetries; attempt++ {
		if attempt > 1 {
			client.Log.Warnf("⚠️  AI API call failed, retrying (%d/%d)...", attempt, maxRetries)
		}

		// Call the fixed single-call flow
		var result string
		err := client.runAttempt(attempt, requestHash, func() error {
			var callErr error
			result, callErr = client.Hooks.Call(systemPrompt, userPrompt)
			return callErr
		})
		if err == nil {
			if attempt > 1 {
				client.Log.Infof("✓ AI API retry succeeded")
			}
			client.setCallOutcome(attempt, "")
			return result, nil
		}

		lastErr = err
		if !errors.Is(err, ErrRequestNotSent) {
			allAttemptsNotSent = false
		}
		// Check if error is retryable via hooks (supports custom retry strategy)
		if !client.Hooks.IsRetryableError(err) {
			err = maybeStripNotSent(err, allAttemptsNotSent)
			client.setCallOutcome(attempt, err.Error())
			return "", err
		}

		// Wait before retry
		if attempt < maxRetries {
			waitTime := client.Cfg.RetryWaitBase * time.Duration(attempt)
			client.Log.Infof("⏳ Waiting %v before retry...", waitTime)
			if err := sleepWithContext(context.Background(), waitTime); err != nil {
				client.setCallOutcome(attempt, err.Error())
				return "", err
			}
		}
	}

	finalErr := fmt.Errorf("still failed after %d retries: %w", maxRetries, maybeStripNotSent(lastErr, allAttemptsNotSent))
	client.setCallOutcome(maxRetries, finalErr.Error())
	return "", finalErr
}

// resetCallTrace 清空上一次逻辑调用的 attempt 留痕与响应，保证每一次逻辑调用独立。
func (client *Client) resetCallTrace() {
	client.lastResponseMu.Lock()
	client.lastAttemptRecords = nil
	client.lastResponse = nil
	client.lastAttempts = 0
	client.lastCallError = ""
	client.lastResponseMu.Unlock()
}

// runAttempt 执行一次 HTTP attempt 并记录开始/结束、结果、错误、请求/响应 hash 与 usage。
func (client *Client) runAttempt(attempt int, requestHash string, call func() error) error {
	started := time.Now().UTC()
	err := call()
	ended := time.Now().UTC()

	record := CallAttemptRecord{
		Attempt:     attempt,
		StartedAt:   started,
		EndedAt:     ended,
		DurationMs:  ended.Sub(started).Milliseconds(),
		RequestHash: requestHash,
		Result:      "success",
		UsageSource: "unavailable",
	}
	if err != nil {
		record.Result = "error"
		record.ErrorMessage = err.Error()
		if strings.Contains(strings.ToLower(err.Error()), "timeout") || strings.Contains(strings.ToLower(err.Error()), "deadline") {
			record.Result = "timeout"
		}
	}

	client.lastResponseMu.Lock()
	if err == nil && client.lastResponse != nil {
		resp := client.lastResponse
		record.RequestID = resp.RequestID
		record.FinishReason = resp.FinishReason
		if resp.Content != "" {
			record.ResponseHash = hashText(resp.Content)
		} else if len(resp.ToolCalls) > 0 {
			if encoded, mErr := json.Marshal(resp.ToolCalls); mErr == nil {
				record.ResponseHash = hashText(string(encoded))
			}
		}
		if resp.Usage != nil {
			record.PromptTokens = resp.Usage.PromptTokens
			record.CompletionTokens = resp.Usage.CompletionTokens
			record.TotalTokens = resp.Usage.TotalTokens
			record.ReasoningTokens = resp.Usage.ReasoningTokens
			record.CachedTokens = resp.Usage.CachedTokens
			record.UsagePresent = resp.Usage.Present
			record.RawUsageSummary = resp.Usage.RawSummary
			record.UsageSource = "unavailable"
			if resp.Usage.Present {
				record.UsageSource = "provider"
			}
		}
	}
	client.lastAttemptRecords = append(client.lastAttemptRecords, record)
	client.lastResponseMu.Unlock()
	return err
}

// LastCallAttemptRecords 返回本次逻辑调用每个 attempt 的留痕副本。
func (client *Client) LastCallAttemptRecords() []CallAttemptRecord {
	client.lastResponseMu.Lock()
	defer client.lastResponseMu.Unlock()
	out := make([]CallAttemptRecord, len(client.lastAttemptRecords))
	copy(out, client.lastAttemptRecords)
	return out
}

func hashText(text string) string {
	if text == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// LastCallAttempts returns how many HTTP attempts the most recent logical call made.
func (client *Client) LastCallAttempts() int {
	client.lastResponseMu.Lock()
	defer client.lastResponseMu.Unlock()
	return client.lastAttempts
}

// LastCallError returns the final error of the most recent logical call (empty on success).
func (client *Client) LastCallError() string {
	client.lastResponseMu.Lock()
	defer client.lastResponseMu.Unlock()
	return client.lastCallError
}

func (client *Client) setCallOutcome(attempts int, errText string) {
	client.lastResponseMu.Lock()
	client.lastAttempts = attempts
	client.lastCallError = errText
	client.lastResponseMu.Unlock()
}

// StoreLastResponse records a parsed provider response for durable usage persistence.
// Providers with their own parser (Claude) call this too.
func (client *Client) StoreLastResponse(r *LLMResponse) { client.setLastResponse(r) }

func (client *Client) SetAuthHeader(reqHeader http.Header) {
	reqHeader.Set("Authorization", fmt.Sprintf("Bearer %s", client.APIKey))
}

func (client *Client) BuildMCPRequestBody(systemPrompt, userPrompt string) map[string]any {
	// Build messages array
	messages := []map[string]string{}

	// If system prompt exists, add system message
	if systemPrompt != "" {
		messages = append(messages, map[string]string{
			"role":    "system",
			"content": systemPrompt,
		})
	}
	// Add user message
	messages = append(messages, map[string]string{
		"role":    "user",
		"content": userPrompt,
	})

	// Guard: truncate messages if they would exceed the model's context window
	if client.Cfg.MaxContext > 0 {
		truncated, removed := truncateMessages(messages, client.Cfg.MaxContext, client.MaxTokens)
		if removed > 0 {
			client.Log.Warnf("⚠️  [%s] Context guard: truncated %d oldest messages to fit within %d token limit",
				client.String(), removed, client.Cfg.MaxContext)
			messages = truncated
		}
	}

	if client.Cfg.Protocol == APIProtocolOpenAIResponses {
		return client.responsesBodyFromSimpleMessages(messages)
	}

	// Build request body
	requestBody := map[string]interface{}{
		"model":    client.Model,
		"messages": messages,
	}
	// OpenAI reasoning 系列（gpt-5/gpt-6/o 系）只支持默认 temperature，非默认值直接 400，
	// 该 provider 不发送 temperature 字段，使用服务端默认值
	if client.Provider != ProviderOpenAI {
		requestBody["temperature"] = client.Cfg.Temperature // Use configured temperature
	}
	// OpenAI newer models use max_completion_tokens instead of max_tokens
	if client.Provider == ProviderOpenAI {
		requestBody["max_completion_tokens"] = client.MaxTokens
	} else {
		requestBody["max_tokens"] = client.MaxTokens
	}
	client.applyReasoningEffort(requestBody)
	return requestBody
}

// MarshalRequestBody can be used to marshal the request body and can be overridden
func (client *Client) MarshalRequestBody(requestBody map[string]any) ([]byte, error) {
	jsonData, err := json.Marshal(requestBody)
	if err != nil {
		return nil, fmt.Errorf("failed to serialize request: %w", err)
	}
	return jsonData, nil
}

func (client *Client) ParseMCPResponse(body []byte) (string, error) {
	r, err := client.ParseMCPResponseFull(body)
	if err != nil {
		return "", err
	}
	return r.Content, nil
}

// ValidateLLMResponse rejects replies that carry no usable content. A non-empty
// reply is left alone even when finish_reason is "length": the model may have
// emitted a complete decision before hitting the cap, and only the consumer
// knows whether the payload is complete.
func ValidateLLMResponse(r *LLMResponse) error {
	if r == nil {
		return fmt.Errorf("AI returned no response")
	}
	if strings.TrimSpace(r.Content) != "" || len(r.ToolCalls) > 0 {
		return nil
	}
	// OpenAI-compatible gateways report "length"; Anthropic reports "max_tokens";
	// the Responses API reports "max_output_tokens".
	if strings.EqualFold(r.FinishReason, "length") ||
		strings.EqualFold(r.FinishReason, "max_tokens") ||
		strings.EqualFold(r.FinishReason, "max_output_tokens") {
		return fmt.Errorf("AI response truncated before any content (finish_reason=%s); increase the output token budget",
			r.FinishReason)
	}
	return fmt.Errorf("AI returned empty content (finish_reason=%s)", r.FinishReason)
}

// ParseMCPResponseFull parses the response body with the configured protocol
// and returns both the text content and any tool calls. An undeclared protocol
// fails closed instead of being parsed as chat completions.
func (client *Client) ParseMCPResponseFull(body []byte) (*LLMResponse, error) {
	switch client.Cfg.Protocol {
	case APIProtocolOpenAIResponses:
		return client.parseResponsesResponse(body)
	case APIProtocolOpenAIChatCompletions:
		return client.parseChatCompletionsResponse(body)
	case APIProtocolAnthropicMessages:
		return nil, fmt.Errorf("api_protocol %q requires the Anthropic client", APIProtocolAnthropicMessages)
	case "":
		return nil, fmt.Errorf("api_protocol is empty: the model must declare openai_responses, openai_chat_completions or anthropic_messages")
	default:
		return nil, fmt.Errorf("unknown api_protocol %q", client.Cfg.Protocol)
	}
}

// parseChatCompletionsResponse parses the OpenAI chat-completions envelope.
func (client *Client) parseChatCompletionsResponse(body []byte) (*LLMResponse, error) {
	var result struct {
		ID      string `json:"id"`
		Choices []struct {
			Message struct {
				Content          string     `json:"content"`
				ReasoningContent string     `json:"reasoning_content"`
				ToolCalls        []ToolCall `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens      int `json:"prompt_tokens"`
			CompletionTokens  int `json:"completion_tokens"`
			TotalTokens       int `json:"total_tokens"`
			CompletionDetails struct {
				ReasoningTokens int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
			PromptDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	if len(result.Choices) == 0 {
		return nil, fmt.Errorf("API returned empty response")
	}

	// usage 只有 provider 实际返回时才标记 Present：缺失时保留“未记录”，不填 0 冒充真实。
	usage := &UsageDetail{
		Provider:         client.Provider,
		Model:            client.Model,
		PromptTokens:     result.Usage.PromptTokens,
		CompletionTokens: result.Usage.CompletionTokens,
		TotalTokens:      result.Usage.TotalTokens,
		ReasoningTokens:  result.Usage.CompletionDetails.ReasoningTokens,
		CachedTokens:     result.Usage.PromptDetails.CachedTokens,
		Present:          result.Usage.TotalTokens > 0 || result.Usage.PromptTokens > 0 || result.Usage.CompletionTokens > 0,
	}
	if usage.Present {
		raw, _ := json.Marshal(result.Usage)
		usage.RawSummary = string(raw)
	}

	// Report token usage if callback is set
	if TokenUsageCallback != nil && result.Usage.TotalTokens > 0 {
		TokenUsageCallback(TokenUsage{
			Provider:         client.Provider,
			Model:            client.Model,
			PromptTokens:     result.Usage.PromptTokens,
			CompletionTokens: result.Usage.CompletionTokens,
			TotalTokens:      result.Usage.TotalTokens,
		})
	}

	msg := result.Choices[0].Message
	response := &LLMResponse{
		Content:          msg.Content,
		ReasoningContent: msg.ReasoningContent,
		ToolCalls:        msg.ToolCalls,
		FinishReason:     result.Choices[0].FinishReason,
		RequestID:        result.ID,
		Usage:            usage,
	}
	if err := ValidateLLMResponse(response); err != nil {
		client.setLastResponse(nil)
		return nil, err
	}
	client.setLastResponse(response)
	return response, nil
}

func (client *Client) BuildUrl() string {
	if client.UseFullURL {
		return client.BaseURL
	}
	if client.Cfg.Protocol == APIProtocolOpenAIResponses {
		return client.BaseURL + "/responses"
	}
	return fmt.Sprintf("%s/chat/completions", client.BaseURL)
}

// requireProtocol fails closed when the model row did not declare a wire
// protocol. The provider name is never used to guess one: an empty or unknown
// value is a configuration error, not a chat-completions default.
func (client *Client) requireProtocol() error {
	switch client.Cfg.Protocol {
	case APIProtocolOpenAIResponses, APIProtocolOpenAIChatCompletions:
		return nil
	case APIProtocolAnthropicMessages:
		// Only the Anthropic client speaks this protocol; the OpenAI-compatible
		// base client must not silently fall back to chat completions.
		if client.Hooks == client {
			return fmt.Errorf("api_protocol %q requires the Anthropic client, not the OpenAI-compatible base client",
				APIProtocolAnthropicMessages)
		}
		return nil
	case "":
		return fmt.Errorf("api_protocol is empty: the model must declare openai_responses, openai_chat_completions or anthropic_messages")
	default:
		return fmt.Errorf("unknown api_protocol %q", client.Cfg.Protocol)
	}
}

// validateWireRequest rejects request shapes the configured protocol cannot
// serialize. It runs before any HTTP attempt so a bad conversation never
// reaches the wire.
func (client *Client) validateWireRequest(req *Request) error {
	if client.Cfg.Protocol == APIProtocolOpenAIResponses {
		return validateResponsesRequest(req)
	}
	return nil
}

// requestOutputBudget is the per-request output cap: a Request may lower the
// client's effective budget, never raise it.
func (client *Client) requestOutputBudget(req *Request) int {
	maxOut := client.MaxTokens
	if req.MaxTokens != nil && *req.MaxTokens > 0 && *req.MaxTokens < maxOut {
		maxOut = *req.MaxTokens
	}
	return maxOut
}

func (client *Client) BuildRequest(url string, jsonData []byte) (*http.Request, error) {
	// Create HTTP request
	req, err := http.NewRequest("POST", url, bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, fmt.Errorf("fail to build request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	// Set auth header via hooks (supports overriding)
	client.Hooks.SetAuthHeader(req.Header)

	return req, nil
}

func contextFromRequest(req *Request) context.Context {
	if req != nil && req.Ctx != nil {
		return req.Ctx
	}
	return context.Background()
}

func (client *Client) buildHTTPRequestWithContext(ctx context.Context, url string, jsonData []byte) (*http.Request, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	httpReq, err := client.Hooks.BuildRequest(url, jsonData)
	if err != nil {
		return nil, err
	}
	return httpReq.WithContext(ctx), nil
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Call single AI API call (fixed flow, cannot be overridden)
func (client *Client) Call(systemPrompt, userPrompt string) (string, error) {
	if err := client.requireProtocol(); err != nil {
		return "", NotSent(err)
	}

	// Print current AI configuration
	client.Log.Infof("📡 [%s] Request AI Server: BaseURL: %s", client.String(), client.BaseURL)
	client.Log.Debugf("[%s] UseFullURL: %v", client.String(), client.UseFullURL)
	if len(client.APIKey) > 8 {
		client.Log.Debugf("[%s]   API Key: %s...%s", client.String(), client.APIKey[:4], client.APIKey[len(client.APIKey)-4:])
	}

	// Step 1: Build request body (via hooks for dynamic dispatch)
	requestBody := client.Hooks.BuildMCPRequestBody(systemPrompt, userPrompt)

	// Step 2: Serialize request body (via hooks for dynamic dispatch)
	jsonData, err := client.Hooks.MarshalRequestBody(requestBody)
	if err != nil {
		return "", NotSent(err)
	}

	// Step 3: Build URL (via hooks for dynamic dispatch)
	url := client.Hooks.BuildUrl()
	client.Log.Infof("📡 [MCP %s] Request URL: %s", client.String(), url)

	// Step 4: Create HTTP request (fixed logic)
	req, err := client.Hooks.BuildRequest(url, jsonData)
	if err != nil {
		return "", NotSent(fmt.Errorf("failed to create request: %w", err))
	}

	// Step 5: Send HTTP request (fixed logic)
	resp, err := client.HTTPClient.Do(req)
	if err != nil {
		return "", sendFailure("failed to send request", err)
	}
	defer resp.Body.Close()

	// Step 6: Read response body (fixed logic)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("failed to read response: %w", err)
	}

	// Step 7: Check HTTP status code (fixed logic)
	if resp.StatusCode != http.StatusOK {
		return "", NewUpstreamHTTPError(resp.StatusCode, resp.Header, body)
	}

	// Step 8: Parse response (via hooks for dynamic dispatch)
	result, err := client.Hooks.ParseMCPResponseFull(body)
	if err != nil {
		return "", fmt.Errorf("fail to parse AI server response: %w", err)
	}
	client.fillRequestID(result, resp.Header)
	client.setLastResponse(result)

	return result.Content, nil
}

func (client *Client) String() string {
	return fmt.Sprintf("[Provider: %s, Model: %s]",
		client.Provider, client.Model)
}

// BaseClient returns the underlying *Client (satisfies ClientEmbedder interface).
func (c *Client) BaseClient() *Client { return c }

// LastResponse returns the most recent parsed provider response (usage/request ID/finish reason)
// for the current logical call; nil when no response was parsed (failure before parse).
func (client *Client) LastResponse() *LLMResponse {
	client.lastResponseMu.Lock()
	defer client.lastResponseMu.Unlock()
	return client.lastResponse
}

func (client *Client) setLastResponse(r *LLMResponse) {
	client.lastResponseMu.Lock()
	client.lastResponse = r
	client.lastResponseMu.Unlock()
}

// fillRequestID falls back to the gateway's x-request-id header when the
// provider body carries no id. It does not record the response; the caller
// decides whether this call owns the client's last response.
func (client *Client) fillRequestID(result *LLMResponse, header http.Header) {
	if result == nil || result.RequestID != "" {
		return
	}
	result.RequestID = header.Get("x-request-id")
}

// WireOutputBudget returns the max_tokens value this client actually sends on the wire.
// The base OpenAI-compatible client sends MaxTokens as-is; providers that raise the cap
// (Claude extended thinking) override this so prompt budgets cover the real value.
func (c *Client) WireOutputBudget() int { return c.MaxTokens }

// IsRetryableError determines if error is retryable (network errors, timeouts, etc.)
func (client *Client) IsRetryableError(err error) bool {
	if err == nil {
		return false
	}
	errStr := strings.ToLower(err.Error())
	var upstreamErr *UpstreamError
	if errors.As(err, &upstreamErr) {
		return upstreamErr.StatusCode == http.StatusTooManyRequests || upstreamErr.StatusCode >= 500
	}
	var transportErr *TransportError
	if errors.As(err, &transportErr) && transportErr.err != nil {
		errStr = strings.ToLower(transportErr.err.Error())
	}
	for _, retryable := range client.Cfg.RetryableErrors {
		if retryable != "" && strings.Contains(errStr, strings.ToLower(retryable)) {
			return true
		}
	}
	return false
}

// ============================================================
// Builder Pattern API (Advanced Features)
// ============================================================

// CallWithRequest calls AI API using Request object (supports advanced features).
//
// 与 CallWithMessages、CallWithRequestFull 一样，每个实际 HTTP attempt 都经 runAttempt 记录到
// lastAttemptRecords（A8 / C2.1 R4 / T5）。
func (client *Client) CallWithRequest(req *Request) (string, error) {
	req = client.prepareRequestForContext(req)
	if client.APIKey == "" {
		return "", NotSent(fmt.Errorf("AI API key not set, please call SetAPIKey first"))
	}
	if err := client.requireProtocol(); err != nil {
		return "", NotSent(err)
	}
	if err := client.validateWireRequest(req); err != nil {
		return "", NotSent(err)
	}

	// If Model is not set in Request, use Client's Model
	if req.Model == "" {
		req.Model = client.Model
	}

	client.resetCallTrace()
	requestHash := client.requestHash(req)

	// Fixed retry flow
	var lastErr error
	allAttemptsNotSent := true
	maxRetries := client.Cfg.MaxRetries

	for attempt := 1; attempt <= maxRetries; attempt++ {
		if attempt > 1 {
			client.Log.Warnf("⚠️  AI API call failed, retrying (%d/%d)...", attempt, maxRetries)
		}

		// Call single request
		var result string
		err := client.runAttempt(attempt, requestHash, func() error {
			var callErr error
			result, callErr = client.callWithRequest(req)
			return callErr
		})
		if err == nil {
			if attempt > 1 {
				client.Log.Infof("✓ AI API retry succeeded")
			}
			client.setCallOutcome(attempt, "")
			return result, nil
		}

		lastErr = err
		if !errors.Is(err, ErrRequestNotSent) {
			allAttemptsNotSent = false
		}
		reqCtx := contextFromRequest(req)
		if ctxErr := reqCtx.Err(); ctxErr != nil {
			client.setCallOutcome(attempt, ctxErr.Error())
			return "", ctxErr
		}
		// Check if error is retryable
		if !client.Hooks.IsRetryableError(err) {
			err = maybeStripNotSent(err, allAttemptsNotSent)
			client.setCallOutcome(attempt, err.Error())
			return "", err
		}

		// Wait before retry
		if attempt < maxRetries {
			waitTime := client.Cfg.RetryWaitBase * time.Duration(attempt)
			client.Log.Infof("⏳ Waiting %v before retry...", waitTime)
			if err := sleepWithContext(reqCtx, waitTime); err != nil {
				client.setCallOutcome(attempt, err.Error())
				return "", err
			}
		}
	}

	finalErr := fmt.Errorf("still failed after %d retries: %w", maxRetries, maybeStripNotSent(lastErr, allAttemptsNotSent))
	client.setCallOutcome(maxRetries, finalErr.Error())
	return "", finalErr
}

// requestHash 是 CallWithRequest 的请求内容 hash（与 CallWithMessages 的 system+user hash
// 同口径：同一逻辑调用的所有 attempt 共享，重试之间不变）。
func (client *Client) requestHash(req *Request) string {
	if req == nil {
		return ""
	}
	body := client.Hooks.BuildRequestBodyFromRequest(req)
	if data, err := client.Hooks.MarshalRequestBody(body); err == nil {
		return hashText(string(data))
	}
	return hashText(fmt.Sprintf("model=%s messages=%v", req.Model, req.Messages))
}

// prepareRequestForContext returns a request whose messages fit the configured
// context window. The input request is not mutated; a shallow clone carries the
// truncated message slice.
func (client *Client) prepareRequestForContext(req *Request) *Request {
	if req == nil || client.Cfg.MaxContext <= 0 {
		return req
	}
	maxOut := client.MaxTokens
	if req.MaxTokens != nil && *req.MaxTokens > 0 && *req.MaxTokens < maxOut {
		maxOut = *req.MaxTokens
	}
	truncated, removed := truncateRequestMessages(req.Messages, client.Cfg.MaxContext, maxOut)
	if removed == 0 {
		return req
	}
	client.Log.Warnf("⚠️  [%s] Context guard: truncated %d oldest messages to fit within %d token limit",
		client.String(), removed, client.Cfg.MaxContext)
	clone := *req
	clone.Messages = truncated
	return &clone
}

// CallWithRequestFull calls the AI API and returns both text content and tool calls,
// recording every real HTTP attempt via runAttempt (same audit contract as CallWithRequest).
func (client *Client) CallWithRequestFull(req *Request) (*LLMResponse, error) {
	req = client.prepareRequestForContext(req)
	if client.APIKey == "" {
		return nil, NotSent(fmt.Errorf("AI API key not set, please call SetAPIKey first"))
	}
	if err := client.requireProtocol(); err != nil {
		return nil, NotSent(err)
	}
	if err := client.validateWireRequest(req); err != nil {
		return nil, NotSent(err)
	}
	if req.Model == "" {
		req.Model = client.Model
	}

	client.resetCallTrace()
	requestHash := client.requestHash(req)

	var lastErr error
	allAttemptsNotSent := true
	maxRetries := client.Cfg.MaxRetries
	for attempt := 1; attempt <= maxRetries; attempt++ {
		if attempt > 1 {
			client.Log.Warnf("⚠️  AI API call failed, retrying (%d/%d)...", attempt, maxRetries)
		}
		var result *LLMResponse
		err := client.runAttempt(attempt, requestHash, func() error {
			var callErr error
			result, callErr = client.callWithRequestFull(req)
			return callErr
		})
		if err == nil {
			if attempt > 1 {
				client.Log.Infof("✓ AI API retry succeeded")
			}
			client.setCallOutcome(attempt, "")
			return result, nil
		}
		lastErr = err
		if !errors.Is(err, ErrRequestNotSent) {
			allAttemptsNotSent = false
		}
		reqCtx := contextFromRequest(req)
		if ctxErr := reqCtx.Err(); ctxErr != nil {
			client.setCallOutcome(attempt, ctxErr.Error())
			return nil, ctxErr
		}
		if !client.Hooks.IsRetryableError(err) {
			err = maybeStripNotSent(err, allAttemptsNotSent)
			client.setCallOutcome(attempt, err.Error())
			return nil, err
		}
		if attempt < maxRetries {
			waitTime := client.Cfg.RetryWaitBase * time.Duration(attempt)
			if err := sleepWithContext(reqCtx, waitTime); err != nil {
				client.setCallOutcome(attempt, err.Error())
				return nil, err
			}
		}
	}
	finalErr := fmt.Errorf("still failed after %d retries: %w", maxRetries, maybeStripNotSent(lastErr, allAttemptsNotSent))
	client.setCallOutcome(maxRetries, finalErr.Error())
	return nil, finalErr
}

// callWithRequestFull single call that returns LLMResponse (content + tool calls).
func (client *Client) callWithRequestFull(req *Request) (*LLMResponse, error) {
	client.Log.Infof("📡 [%s] Request AI Server (full): BaseURL: %s", client.String(), client.BaseURL)

	requestBody := client.Hooks.BuildRequestBodyFromRequest(req)
	jsonData, err := client.Hooks.MarshalRequestBody(requestBody)
	if err != nil {
		return nil, NotSent(err)
	}

	url := client.Hooks.BuildUrl()
	httpReq, err := client.buildHTTPRequestWithContext(contextFromRequest(req), url, jsonData)
	if err != nil {
		return nil, NotSent(fmt.Errorf("failed to create request: %w", err))
	}

	resp, err := client.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, sendFailure("failed to send request", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, NewUpstreamHTTPError(resp.StatusCode, resp.Header, body)
	}

	result, err := client.Hooks.ParseMCPResponseFull(body)
	if err != nil {
		return nil, err
	}
	client.fillRequestID(result, resp.Header)
	client.setLastResponse(result)
	return result, nil
}

// callWithRequest single AI API call (using Request object)
func (client *Client) callWithRequest(req *Request) (string, error) {
	// Print current AI configuration
	client.Log.Infof("📡 [%s] Request AI Server with Builder: BaseURL: %s", client.String(), client.BaseURL)
	client.Log.Debugf("[%s] Messages count: %d", client.String(), len(req.Messages))

	requestBody := client.Hooks.BuildRequestBodyFromRequest(req)

	jsonData, err := client.Hooks.MarshalRequestBody(requestBody)
	if err != nil {
		return "", NotSent(err)
	}

	url := client.Hooks.BuildUrl()
	client.Log.Infof("📡 [MCP %s] Request URL: %s", client.String(), url)

	httpReq, err := client.buildHTTPRequestWithContext(contextFromRequest(req), url, jsonData)
	if err != nil {
		return "", NotSent(fmt.Errorf("failed to create request: %w", err))
	}

	resp, err := client.HTTPClient.Do(httpReq)
	if err != nil {
		return "", sendFailure("failed to send request", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", NewUpstreamHTTPError(resp.StatusCode, resp.Header, body)
	}

	result, err := client.Hooks.ParseMCPResponseFull(body)
	if err != nil {
		return "", fmt.Errorf("fail to parse AI server response: %w", err)
	}
	client.fillRequestID(result, resp.Header)
	client.setLastResponse(result)

	return result.Content, nil
}

// BuildRequestBodyFromRequest builds request body from Request object
func (client *Client) BuildRequestBodyFromRequest(req *Request) map[string]any {
	if client.Cfg.Protocol == APIProtocolOpenAIResponses {
		body, err := client.responsesRequestBody(req)
		if err != nil {
			// The public call paths validate before building, so this is only
			// reachable by a direct caller; never emit a malformed wire body.
			return map[string]any{}
		}
		return body
	}

	// Convert Message to API format — must use map[string]any to support
	// tool-call messages (tool_calls, tool_call_id fields).
	messages := make([]map[string]any, 0, len(req.Messages))
	for _, msg := range req.Messages {
		m := map[string]any{"role": msg.Role}
		if len(msg.ToolCalls) > 0 {
			// Assistant message that contains tool invocations.
			// content must be null/omitted for OpenAI compatibility.
			m["tool_calls"] = msg.ToolCalls
		} else if msg.ToolCallID != "" {
			// Tool result message (role="tool").
			m["tool_call_id"] = msg.ToolCallID
			m["content"] = msg.Content
		} else {
			m["content"] = msg.Content
		}
		// DeepSeek thinking models require reasoning_content to be echoed back
		// in multi-turn conversations when present in assistant messages.
		if msg.ReasoningContent != "" {
			m["reasoning_content"] = msg.ReasoningContent
		}
		messages = append(messages, m)
	}

	// Context truncation happens in prepareRequestForContext before the body is
	// built, so tool_call/tool_result groups stay paired for every provider.
	maxOut := client.requestOutputBudget(req)

	// Build basic request body
	requestBody := map[string]interface{}{
		"model":    req.Model,
		"messages": messages,
	}

	// Add optional parameters (only add non-nil parameters)
	// OpenAI reasoning 系列只支持默认 temperature，非默认值直接 400，
	// 该 provider 不发送 temperature 字段，使用服务端默认值
	if client.Provider != ProviderOpenAI {
		if req.Temperature != nil {
			requestBody["temperature"] = *req.Temperature
		} else {
			// If not set in Request, use Client's configuration
			requestBody["temperature"] = client.Cfg.Temperature
		}
	}

	// OpenAI newer models use max_completion_tokens instead of max_tokens
	tokenKey := "max_tokens"
	if client.Provider == ProviderOpenAI {
		tokenKey = "max_completion_tokens"
	}
	requestBody[tokenKey] = maxOut
	client.applyReasoningEffort(requestBody)

	if req.TopP != nil {
		requestBody["top_p"] = *req.TopP
	}

	if req.FrequencyPenalty != nil {
		requestBody["frequency_penalty"] = *req.FrequencyPenalty
	}

	if req.PresencePenalty != nil {
		requestBody["presence_penalty"] = *req.PresencePenalty
	}

	if len(req.Stop) > 0 {
		requestBody["stop"] = req.Stop
	}

	if len(req.Tools) > 0 {
		requestBody["tools"] = req.Tools
		if req.ToolChoice != "" {
			requestBody["tool_choice"] = req.ToolChoice
		}
	}

	if req.Stream {
		requestBody["stream"] = true
	}

	return requestBody
}

// CallWithRequestStream streams the LLM response via SSE (Server-Sent Events).
// onChunk is called with the full accumulated text so far after each received chunk.
// Returns the complete final text when the stream ends.
//
// Idle timeout: if no chunk arrives for 60 seconds the stream is cancelled automatically.
// This prevents the scanner from blocking indefinitely on a hung or stalled connection.
//
// CallWithRequestStream has no production caller; it exists for protocol-level
// verification. Callers that need the full UsageDetail use CallWithRequestStreamFull.
func (client *Client) CallWithRequestStream(req *Request, onChunk func(string)) (string, error) {
	resp, err := client.streamWithRequest(req, onChunk, nil)
	if err != nil {
		return "", err
	}
	client.reportStreamUsage(resp)
	return resp.Content, nil
}

// CallWithRequestStreamFull streams like CallWithRequestStream and also records
// the final response (usage, request ID, finish reason) via setLastResponse, so
// callers that persist the audit trail get the same UsageDetail as the
// non-streaming paths.
func (client *Client) CallWithRequestStreamFull(ctx context.Context, req *Request, onChunk func(string)) (*LLMResponse, error) {
	return client.callWithRequestStream(ctx, req, onChunk, nil)
}

// CallWithRequestStreamEvents streams like CallWithRequestStreamFull and also
// emits every raw protocol delta to onEvent in wire order. onChunk keeps the
// cumulative-text contract unchanged; the observer is fed from the same parser
// and sees fragments the cumulative callback never contains. Use this at the
// Harness boundary; existing callers keep CallWithRequestStreamFull.
func (client *Client) CallWithRequestStreamEvents(ctx context.Context, req *Request, onChunk func(string), onEvent StreamObserver) (*LLMResponse, error) {
	return client.callWithRequestStream(ctx, req, onChunk, onEvent)
}

func (client *Client) callWithRequestStream(ctx context.Context, req *Request, onChunk func(string), onEvent StreamObserver) (*LLMResponse, error) {
	if ctx != nil {
		clone := *req
		clone.Ctx = ctx
		req = &clone
	}
	resp, err := client.streamWithRequest(req, onChunk, onEvent)
	if err != nil {
		return nil, err
	}
	if err := ValidateLLMResponse(resp); err != nil {
		return nil, err
	}
	client.setLastResponse(resp)
	client.reportStreamUsage(resp)
	return resp, nil
}

func (client *Client) streamWithRequest(req *Request, onChunk func(string), onEvent StreamObserver) (*LLMResponse, error) {
	client.resetCallTrace()
	req = client.prepareRequestForContext(req)
	if client.APIKey == "" {
		return nil, NotSent(fmt.Errorf("AI API key not set"))
	}
	if err := client.requireProtocol(); err != nil {
		return nil, NotSent(err)
	}
	if err := client.validateWireRequest(req); err != nil {
		return nil, NotSent(err)
	}
	if req.Model == "" {
		req.Model = client.Model
	}
	req.Stream = true

	requestBody := client.Hooks.BuildRequestBodyFromRequest(req)
	jsonData, err := client.Hooks.MarshalRequestBody(requestBody)
	if err != nil {
		return nil, NotSent(err)
	}

	url := client.Hooks.BuildUrl()
	httpReq, err := client.buildHTTPRequestWithContext(contextFromRequest(req), url, jsonData)
	if err != nil {
		return nil, NotSent(err)
	}

	// Idle-timeout watchdog: cancel the request if no SSE line arrives for 60 seconds.
	// This breaks the scanner out of an indefinitely blocking Read on a hung connection.
	const idleTimeout = 60 * time.Second
	ctx, cancel := context.WithCancel(contextFromRequest(req))
	defer cancel()
	resetCh := make(chan struct{}, 1)
	go func() {
		t := time.NewTimer(idleTimeout)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				cancel() // idle timeout: kill the connection
				return
			case <-resetCh:
				// received a line — reset the idle timer
				if !t.Stop() {
					select {
					case <-t.C:
					default:
					}
				}
				t.Reset(idleTimeout)
			}
		}
	}()

	httpReq = httpReq.WithContext(ctx)
	resp, err := client.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, sendFailure("streaming request failed", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		uerr := NewUpstreamHTTPError(resp.StatusCode, resp.Header, body)
		client.setCallOutcome(1, uerr.Error())
		return nil, uerr
	}

	idleReset := func() {
		select {
		case resetCh <- struct{}{}:
		default:
		}
	}
	if client.Cfg.Protocol == APIProtocolOpenAIResponses {
		result, err := client.parseResponsesSSE(resp.Body, onChunk, idleReset, onEvent)
		if err != nil {
			client.setCallOutcome(1, err.Error())
			return nil, err
		}
		client.fillRequestID(result, resp.Header)
		client.setCallOutcome(1, "")
		return result, nil
	}
	if client.Cfg.Protocol == APIProtocolAnthropicMessages {
		result, err := client.parseAnthropicMessagesSSE(resp.Body, onChunk, idleReset, onEvent)
		if err != nil {
			client.setCallOutcome(1, err.Error())
			return nil, err
		}
		client.fillRequestID(result, resp.Header)
		client.setCallOutcome(1, "")
		return result, nil
	}

	result, err := client.parseChatCompletionsSSE(resp.Body, onChunk, idleReset, onEvent)
	if err != nil {
		client.setCallOutcome(1, err.Error())
		return nil, err
	}
	client.fillRequestID(result, resp.Header)
	client.setCallOutcome(1, "")
	return result, nil
}

// parseChatCompletionsSSE keeps the existing chat-completions stream shape and
// wraps it in the shared response model for the Full variant.
func (client *Client) parseChatCompletionsSSE(body io.Reader, onChunk func(string), onLine func(), onEvent StreamObserver) (*LLMResponse, error) {
	stream, err := parseChatCompletionsStream(body, onChunk, onLine, onEvent)
	if err != nil {
		return nil, err
	}
	result := &LLMResponse{
		Content: stream.content, ToolCalls: stream.toolCalls,
		FinishReason: stream.finish, StreamTerminal: stream.terminal,
	}
	if stream.usage != nil {
		result.Usage = &UsageDetail{
			Provider:         client.Provider,
			Model:            client.Model,
			PromptTokens:     stream.usage.PromptTokens,
			CompletionTokens: stream.usage.CompletionTokens,
			TotalTokens:      stream.usage.TotalTokens,
			Present:          stream.usage.TotalTokens > 0,
		}
	}
	return result, nil
}

func (client *Client) reportStreamUsage(resp *LLMResponse) {
	if resp == nil || resp.Usage == nil {
		return
	}
	ReportStreamUsage(&TokenUsage{
		PromptTokens:     resp.Usage.PromptTokens,
		CompletionTokens: resp.Usage.CompletionTokens,
		TotalTokens:      resp.Usage.TotalTokens,
	}, client.Provider, client.Model)
}

// chatStreamResult is the chat-completions stream folded into the shared
// response fields. terminal is false when the body ended without [DONE] or a
// finish_reason, so an assembler can refuse to execute half a reply.
type chatStreamResult struct {
	content   string
	toolCalls []ToolCall
	usage     *TokenUsage
	finish    string
	terminal  bool
}

// chatToolCall is one tool call being assembled by its delta index.
type chatToolCall struct {
	id   string
	name string
	args strings.Builder
}

// ParseSSEStream reads an SSE response body, accumulates text deltas,
// and calls onChunk with the full accumulated text after each chunk.
// If onLine is non-nil, it is called after each raw SSE line is scanned
// (useful for resetting idle-timeout watchdogs).
// Returns the complete accumulated text and any parsed token usage (nil if absent).
func ParseSSEStream(body io.Reader, onChunk func(string), onLine func()) (string, *TokenUsage, error) {
	stream, err := parseChatCompletionsStream(body, onChunk, onLine, nil)
	return stream.content, stream.usage, err
}

// parseChatCompletionsStream is the single chat-completions stream parser. It
// feeds both the cumulative callback and the raw observer from the same wire
// bytes; the observer receives the deltas, the callback the accumulated text.
func parseChatCompletionsStream(body io.Reader, onChunk func(string), onLine func(), onEvent StreamObserver) (chatStreamResult, error) {
	var accumulated strings.Builder
	var result chatStreamResult
	calls := map[int]*chatToolCall{}
	var order []*chatToolCall

	callFor := func(index int) *chatToolCall {
		if call, ok := calls[index]; ok {
			return call
		}
		call := &chatToolCall{}
		calls[index] = call
		order = append(order, call)
		return call
	}

	scanner := bufio.NewScanner(body)
	// A single SSE event can carry a full response payload; the default 64KB
	// token limit would fail with "token too long" on large completions.
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)

	for scanner.Scan() {
		if onLine != nil {
			onLine()
		}

		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			result.terminal = true
			break
		}

		var chunk struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    *int `json:"index"`
						ID       string
						Type     string
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
				TotalTokens      int `json:"total_tokens"`
			} `json:"usage,omitempty"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue // skip malformed chunks
		}

		if chunk.Usage != nil && chunk.Usage.TotalTokens > 0 {
			result.usage = &TokenUsage{
				PromptTokens:     chunk.Usage.PromptTokens,
				CompletionTokens: chunk.Usage.CompletionTokens,
				TotalTokens:      chunk.Usage.TotalTokens,
			}
		}

		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			// Only a finished reply or the output-budget cut is a terminal the
			// caller may record. A content filter or any other stop is not a
			// reply, as a non-truncation incomplete status is not one for the
			// Responses API.
			switch strings.ToLower(*choice.FinishReason) {
			case "stop", "tool_calls", "function_call", "length":
			default:
				return result, fmt.Errorf("Chat Completions stream terminal is not a reply (finish_reason=%s)", *choice.FinishReason)
			}
			result.finish = *choice.FinishReason
			result.terminal = true
		}

		for i, deltaCall := range choice.Delta.ToolCalls {
			index := i
			if deltaCall.Index != nil {
				index = *deltaCall.Index
			}
			call := callFor(index)
			if deltaCall.ID != "" {
				call.id = deltaCall.ID
			}
			if deltaCall.Function.Name != "" {
				call.name = deltaCall.Function.Name
			}
			call.args.WriteString(deltaCall.Function.Arguments)
			if onEvent != nil && (deltaCall.Function.Arguments != "" || deltaCall.ID != "" || deltaCall.Function.Name != "") {
				onEvent(StreamEvent{
					Type: StreamToolCallDelta, CallID: call.id, Name: call.name,
					Arguments: deltaCall.Function.Arguments,
				})
			}
		}

		delta := choice.Delta.Content
		if delta == "" {
			continue
		}

		if onEvent != nil {
			onEvent(StreamEvent{Type: StreamTextDelta, Text: delta})
		}
		accumulated.WriteString(delta)
		if onChunk != nil {
			onChunk(accumulated.String())
		}
	}

	if err := scanner.Err(); err != nil {
		result.content = accumulated.String()
		return result, fmt.Errorf("stream interrupted: %w", err)
	}

	result.content = accumulated.String()
	for _, call := range order {
		arguments := call.args.String()
		if strings.TrimSpace(arguments) == "" {
			// Same normalisation as the Responses parser: a lax gateway sends
			// "" for a no-argument call and the executor needs a JSON object.
			arguments = "{}"
		}
		result.toolCalls = append(result.toolCalls, ToolCall{
			ID: call.id, Type: "function",
			Function: ToolCallFunction{Name: call.name, Arguments: arguments},
		})
	}
	return result, nil
}

// ReportStreamUsage fires TokenUsageCallback with the given usage, provider, and model.
// No-op if usage is nil or callback is unset.
func ReportStreamUsage(usage *TokenUsage, provider, model string) {
	if usage == nil || TokenUsageCallback == nil || usage.TotalTokens <= 0 {
		return
	}
	TokenUsageCallback(TokenUsage{
		Provider:         provider,
		Model:            model,
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		TotalTokens:      usage.TotalTokens,
	})
}
