package api

// Item #31 / C2.1 R5：/api/ai-usage 必须返回页面消费的 usage/attempts/charges 与来源标签，
// 未记录（usage_present=false / source=unavailable）不得伪装成真实用量或账单。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestHandleGetAIUsageReturnsUsageAttemptsAndChargeSource(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "ai-usage-api.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	started := time.Now().UTC()
	require.NoError(t, st.AIUsage().Save(&store.AIUsageRecord{
		TraderID: "trader-1", DecisionID: 176, CycleNumber: 171, CallID: "call-1",
		Model: "deepseek-v4.1-flash", Provider: "deepseek", RequestID: "chatcmpl-1",
		PromptTokens: 140000, CompletionTokens: 1287, TotalTokens: 141287,
		UsagePresent: true, UsageSource: "provider",
		StartedAt: started, EndedAt: started.Add(900 * time.Millisecond), DurationMs: 900, Result: "success",
	}))
	require.NoError(t, st.AIUsage().SaveAttempts([]store.AIUsageAttempt{{
		CallID: "call-1", TraderID: "trader-1", DecisionID: 176, CycleNumber: 171, Attempt: 1,
		Model: "deepseek-v4.1-flash", Provider: "deepseek", TotalTokens: 141287,
		UsagePresent: true, UsageSource: "provider", Result: "success",
		StartedAt: started, EndedAt: started.Add(900 * time.Millisecond), DurationMs: 900,
	}}))
	require.NoError(t, st.AICharge().Record("trader-1", "deepseek-v4.1-flash", "deepseek", 176))

	s := &Server{store: st}
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/ai-usage?trader_id=trader-1&limit=50&period=all", nil)
	s.handleGetAIUsage(c)

	require.Equal(t, http.StatusOK, w.Code)
	var body struct {
		TraderID      string                 `json:"trader_id"`
		UsageRecords  []store.AIUsageRecord  `json:"usage_records"`
		UsageAttempts []store.AIUsageAttempt `json:"usage_attempts"`
		Charges       []store.AICharge       `json:"charges"`
		ChargesTotal  float64                `json:"charges_total_usd"`
		ChargesSource string                 `json:"charges_source"`
		Currency      string                 `json:"currency"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "trader-1", body.TraderID)
	require.Len(t, body.UsageRecords, 1)
	assert.True(t, body.UsageRecords[0].UsagePresent, "provider 返回的 usage 必须保留")
	assert.Equal(t, "provider", body.UsageRecords[0].UsageSource)
	require.Len(t, body.UsageAttempts, 1)
	assert.Equal(t, 1, body.UsageAttempts[0].Attempt)
	require.Len(t, body.Charges, 1)
	assert.Equal(t, "estimate", body.Charges[0].Source, "没有账单时费用来源保持 estimate，不冒充真实账单")
	assert.Contains(t, body.Charges[0].PricingRule, "not provider billing")
	assert.Equal(t, "estimate", body.ChargesSource)
	assert.Equal(t, "USD", body.Currency)
}
