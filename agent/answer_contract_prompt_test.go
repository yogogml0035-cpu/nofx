package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/store"
)

func TestWebSystemPromptImplementsAnswerContractWithoutLegacySuggestions(t *testing.T) {
	env := newProposalTestEnv(t)
	zh := env.agent.buildSystemPromptForStoreUser("zh", "user-a")
	for _, want := range []string{
		"用户问原因",
		"不主动附带建议",
		"条件化",
		"发生时点",
		"当前无法核实",
		"不猜占用",
		"已确认不等于已成交",
		"待确认",
		"内部字段名",
		"英文",
		"上游原始错误",
		"密钥",
		"不强制截成一句",
	} {
		assert.Contains(t, zh, want, "zh system prompt missing S4-S6 rule %q", want)
	}
	for _, legacy := range []string{
		"**先直接答, 再可选追加一条相关提醒**",
		"**遇到工具错误**: 用一句人话说出原因, 然后给一个最可能的修复建议",
		"能一句话说清就不要写一段",
	} {
		assert.NotContains(t, zh, legacy, "zh prompt still carries contradictory legacy instruction")
	}

	en := strings.ToLower(env.agent.buildSystemPromptForStoreUser("en", "user-a"))
	for _, want := range []string{
		"asks why",
		"without unsolicited suggestions",
		"conditional options",
		"point in time",
		"cannot be verified",
		"do not guess",
		"confirmed card does not prove",
		"internal field names",
		"enum codes",
		"raw upstream",
		"secrets",
	} {
		assert.Contains(t, en, want, "en system prompt missing S4-S6 rule %q", want)
	}
	for _, legacy := range []string{
		"**Answer directly first, then optionally one relevant follow-up**",
		"then propose the single most likely fix",
		"One sentence beats a paragraph",
	} {
		assert.NotContains(t, en, legacy, "en prompt still carries contradictory legacy instruction")
	}
}

func TestAssistantAcceptRequestPairedWhyAndHowAssembly(t *testing.T) {
	env := newProposalTestEnv(t)
	st := env.store
	ag := env.agent
	ctx := context.Background()

	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"must never be called during prompt assembly"}}`)
	}))
	defer upstream.Close()

	channel := store.AgentTaskChannelWeb
	gen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", channel)
	require.NoError(t, err)
	now := time.Now().UTC().UnixMilli()
	occupancyReason := "这个交易所账户当时由「长线」自主运行，同一账户同时只能有一名交易员运行。"
	failedResultRaw, err := json.Marshal(map[string]any{
		"operation_id": "", "stage": "failed", "processed_at": now,
		"payload": map[string]any{"error": occupancyReason, "error_user_safe": true, "error_code": "ACCOUNT_BUSY"},
	})
	require.NoError(t, err)
	require.NoError(t, st.ActionProposal().Create(ctx, &store.ActionProposal{
		ID: "prop_pair_short", UserID: "user-a", Channel: channel, SessionGeneration: gen,
		ObjectType: "trader", ObjectID: "trader-card-short", ActionKind: ProposalActionTraderStart,
		Title: "确认启动交易员「短线」", Status: store.ProposalStatusFailed,
		Result: string(failedResultRaw), ExpiresAt: now + 300000, CreatedAt: now - 3000, UpdatedAt: now - 3000,
	}))

	models, err := st.AIModel().List("user-a")
	require.NoError(t, err)
	require.NotEmpty(t, models)
	modelID := models[0].ID
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", modelID).
		Updates(map[string]any{"custom_api_url": upstream.URL, "reasoning_effort": "max"}).Error)

	for _, question := range []string{"为什么启动失败", "怎么办"} {
		inputJSON, err := json.Marshal(agentTaskInput{
			Message: question, Lang: "zh", ModelID: modelID, ReasoningEffort: "max",
		})
		require.NoError(t, err)
		task := store.AgentTask{
			ID: "task-pair-" + question, UserID: "user-a", Channel: channel, SessionGeneration: gen,
			RequestDigest: "digest-" + question, ModelID: modelID, ReasoningEffort: "max",
			InputJSON: string(inputJSON), DeadlineAt: time.Now().Add(5 * time.Minute),
		}
		req, err := ag.BuildAssistantAcceptRequest(task)
		require.NoError(t, err)
		var input harness.AssistantTaskInput
		require.NoError(t, json.Unmarshal(req.Input, &input))

		require.NotEmpty(t, input.Messages)
		last := input.Messages[len(input.Messages)-1]
		assert.Equal(t, "user", last.Role)
		assert.Equal(t, question, last.Content, "user question must be passed verbatim without canned suggestions")
		assert.Equal(t, modelID, input.ModelID)
		assert.Equal(t, "max", input.ReasoningEffort)

		var sys strings.Builder
		for _, m := range input.Messages {
			if m.Role == "system" {
				sys.WriteString(m.Content)
				sys.WriteString("\n")
			}
		}
		sysText := sys.String()
		assert.Contains(t, sysText, occupancyReason, "failed card's verifiable business reason must enter model context")
		assert.Contains(t, sysText, "确认启动交易员「短线」")
		assert.Contains(t, sysText, "发生时点")
		assert.Contains(t, sysText, "不主动附带建议")
		assert.False(t, harness.ScanCredentials(sysText).Detected, "assembled system context must pass credential scan")
	}
	assert.Equal(t, int32(0), upstreamCalls.Load(), "prompt assembly and card context must make zero model HTTP calls")
}
