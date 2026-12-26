package mcp

import (
	"strings"
	"testing"
)

// The shared validator is the only place the provider/protocol matrix lives;
// store writes and the later api/agent slices both call it.
func TestValidateAPIProtocol(t *testing.T) {
	cases := []struct {
		name, provider string
		protocol       APIProtocol
		wantErr        string
	}{
		{"openai responses", ProviderOpenAI, APIProtocolOpenAIResponses, ""},
		{"openai chat", ProviderOpenAI, APIProtocolOpenAIChatCompletions, ""},
		{"claude messages", ProviderClaude, APIProtocolAnthropicMessages, ""},
		{"claude provider is case-insensitive", "Claude", APIProtocolAnthropicMessages, ""},
		{"other provider chat", ProviderDeepSeek, APIProtocolOpenAIChatCompletions, ""},
		{"empty is rejected", ProviderOpenAI, "", "api_protocol is required"},
		{"unknown is rejected", ProviderOpenAI, "openai_legacy", "unknown api_protocol"},
		{"claude cannot use responses", ProviderClaude, APIProtocolOpenAIResponses, string(APIProtocolAnthropicMessages)},
		{"claude cannot use chat", ProviderClaude, APIProtocolOpenAIChatCompletions, string(APIProtocolAnthropicMessages)},
		{"non-claude cannot use anthropic", ProviderOpenAI, APIProtocolAnthropicMessages, ProviderClaude},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateAPIProtocol(tc.provider, tc.protocol)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateAPIProtocol(%q, %q) = %v, want nil", tc.provider, tc.protocol, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateAPIProtocol(%q, %q) = %v, want error containing %q", tc.provider, tc.protocol, err, tc.wantErr)
			}
		})
	}
}

func TestDefaultAPIProtocol(t *testing.T) {
	cases := []struct {
		provider string
		want     APIProtocol
	}{
		{ProviderOpenAI, APIProtocolOpenAIResponses},
		{" OpenAI ", APIProtocolOpenAIResponses},
		{ProviderClaude, APIProtocolAnthropicMessages},
		{ProviderDeepSeek, APIProtocolOpenAIChatCompletions},
		{"", APIProtocolOpenAIChatCompletions},
	}
	for _, tc := range cases {
		if got := DefaultAPIProtocol(tc.provider); got != tc.want {
			t.Errorf("DefaultAPIProtocol(%q) = %q, want %q", tc.provider, got, tc.want)
		}
	}
}

func TestWithAPIProtocolOption(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Protocol != APIProtocolOpenAIChatCompletions {
		t.Fatalf("raw default protocol = %q, want %q", cfg.Protocol, APIProtocolOpenAIChatCompletions)
	}
	WithAPIProtocol(APIProtocolOpenAIResponses)(cfg)
	if cfg.Protocol != APIProtocolOpenAIResponses {
		t.Fatalf("protocol = %q, want %q", cfg.Protocol, APIProtocolOpenAIResponses)
	}
	// An explicit empty value stays empty so a model row without a persisted
	// protocol is never silently repaired with the raw default.
	WithAPIProtocol("")(cfg)
	if cfg.Protocol != "" {
		t.Fatalf("explicit empty protocol = %q, want it preserved", cfg.Protocol)
	}
}

func TestNewClientDefaultProtocol(t *testing.T) {
	raw := NewClient(WithProvider(ProviderOpenAI)).(*Client)
	if raw.Cfg.Protocol != APIProtocolOpenAIChatCompletions {
		t.Fatalf("NewClient without a protocol option = %q, want %q", raw.Cfg.Protocol, APIProtocolOpenAIChatCompletions)
	}
	explicit := NewClient(WithProvider(ProviderOpenAI), WithAPIProtocol(APIProtocolOpenAIResponses)).(*Client)
	if explicit.Cfg.Protocol != APIProtocolOpenAIResponses {
		t.Fatalf("NewClient with WithAPIProtocol = %q, want %q", explicit.Cfg.Protocol, APIProtocolOpenAIResponses)
	}
}
