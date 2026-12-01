package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Item #31 / A8：每次调用的 usage 原字段与来源落库；ai_charges 明确固定估价来源。
func TestAIUsageRecordRoundTrip(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "usage.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	start := time.Date(2026, 11, 28, 16, 55, 5, 0, time.UTC)
	row := &AIUsageRecord{
		TraderID: "trader-1", DecisionID: 176, CycleNumber: 171, Attempt: 2,
		Model: "DeepSeek-V4.1-Flash-1017", Provider: "deepseek",
		GatewayURL: "https://bmc-llm-relay.bluemediagroup.cn",
		RequestID:  "req-abc", FinishReason: "stop",
		PromptTokens: 140358, CompletionTokens: 703, TotalTokens: 141061,
		ReasoningTokens: 0, CachedTokens: 1024, UsagePresent: true, UsageSource: "provider",
		RawUsageSummary: `{"prompt_tokens":140358,"completion_tokens":703,"total_tokens":141061}`,
		RequestHash: "sha256-request", ResponseHash: "sha256-response",
		StartedAt: start, EndedAt: start.Add(76862 * time.Millisecond), DurationMs: 76862,
		Result: "success",
	}
	require.NoError(t, st.AIUsage().Save(row))
	require.NotZero(t, row.ID)

	records, err := st.AIUsage().List("trader-1", 10)
	require.NoError(t, err)
	require.Len(t, records, 1)
	got := records[0]
	assert.Equal(t, int64(176), got.DecisionID)
	assert.Equal(t, 2, got.Attempt)
	assert.Equal(t, 140358, got.PromptTokens)
	assert.Equal(t, 703, got.CompletionTokens)
	assert.Equal(t, 1024, got.CachedTokens)
	assert.True(t, got.UsagePresent)
	assert.Equal(t, "provider", got.UsageSource)
	assert.Equal(t, "success", got.Result)
	assert.Equal(t, int64(76862), got.DurationMs)

	// 缺 usage 的历史/失败调用：present=false, source=unavailable
	missing := &AIUsageRecord{TraderID: "trader-1", DecisionID: 177, Attempt: 3, UsageSource: "unavailable", Result: "timeout", ErrorMessage: "context deadline exceeded"}
	require.NoError(t, st.AIUsage().Save(missing))
	records, err = st.AIUsage().List("trader-1", 10)
	require.NoError(t, err)
	found := false
	for _, r := range records {
		if r.DecisionID == 177 {
			found = true
			assert.False(t, r.UsagePresent)
			assert.Equal(t, "unavailable", r.UsageSource)
			assert.Equal(t, "timeout", r.Result)
		}
	}
	assert.True(t, found, "failed call record must be stored separately")
}

// ai_charges 是固定估价（source=estimate，附计价规则），不与交易净额混算。
func TestAIChargeMarksEstimateSource(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "charge.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.AICharge().Record("trader-1", "deepseek", "deepseek", 176))
	charges, total, err := st.AICharge().GetCharges("trader-1", "all")
	require.NoError(t, err)
	require.Len(t, charges, 1)
	assert.Equal(t, "estimate", charges[0].Source)
	assert.NotEmpty(t, charges[0].PricingRule)
	assert.Equal(t, int64(176), charges[0].DecisionID)
	assert.InDelta(t, 0.003, total, 1e-12, "历史固定估价 0.003 USD/条口径不变")
}