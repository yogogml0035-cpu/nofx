package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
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
	failedResultRaw, err := json.Marshal(map[string]any{
		"operation_id": "", "stage": "failed", "processed_at": now,
		"payload": map[string]any{"code": "ACCOUNT_BUSY", "occupant_owner_user_id": "user-a", "occupant_name_at_failure": "长线"},
	})
	require.NoError(t, err)
	require.NoError(t, st.ActionProposal().Create(ctx, &store.ActionProposal{
		ID: "prop_pair_short", UserID: "user-a", Channel: channel, SessionGeneration: gen,
		ObjectType: "trader", ObjectID: "trader-card-short", ActionKind: ProposalActionTraderStart,
		TargetName: "短线", Status: store.ProposalStatusFailed,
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
		assert.Contains(t, sysText, "长线", "failed card's verifiable occupancy fact must enter model context")
		assert.Contains(t, sysText, "同一账户")
		assert.NotContains(t, sysText, "请先停止")
		assert.Contains(t, sysText, "确认启动交易员「短线」")
		assert.Contains(t, sysText, "发生时点")
		assert.Contains(t, sysText, "不主动附带建议")
		assert.False(t, harness.ScanCredentials(sysText).Detected, "assembled system context must pass credential scan")
	}
	assert.Equal(t, int32(0), upstreamCalls.Load(), "prompt assembly and card context must make zero model HTTP calls")
}

func TestAssistantAcceptRequestRecentProposalHeaderHonorsS4WhyRules(t *testing.T) {
	env := newProposalTestEnv(t)
	st := env.store
	ag := env.agent
	ctx := context.Background()

	channel := store.AgentTaskChannelWeb
	gen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", channel)
	require.NoError(t, err)

	now := time.Now().UTC().UnixMilli()
	failedResultRaw, err := json.Marshal(map[string]any{
		"operation_id": "", "stage": "failed", "processed_at": now,
		"payload": map[string]any{"code": "ACCOUNT_BUSY", "occupant_owner_user_id": "user-a", "occupant_name_at_failure": "长线"},
	})
	require.NoError(t, err)
	confirmedResultRaw, err := json.Marshal(map[string]any{
		"operation_id": "op_long_s4", "stage": "running", "processed_at": now,
		"payload": map[string]any{"object_id": "trader-long-s4"},
	})
	require.NoError(t, err)

	require.NoError(t, st.ActionProposal().Create(ctx, &store.ActionProposal{
		ID: "prop_s4_long", UserID: "user-a", Channel: channel, SessionGeneration: gen,
		ObjectType: "trader", ObjectID: "trader-long-s4", ActionKind: ProposalActionTraderStart,
		TargetName: "长线", Status: store.ProposalStatusConfirmed,
		Result: string(confirmedResultRaw), ExpiresAt: now + 300000, CreatedAt: now - 5000, UpdatedAt: now - 5000,
	}))
	require.NoError(t, st.ActionProposal().Create(ctx, &store.ActionProposal{
		ID: "prop_s4_short", UserID: "user-a", Channel: channel, SessionGeneration: gen,
		ObjectType: "trader", ObjectID: "trader-short-s4", ActionKind: ProposalActionTraderStart,
		TargetName: "短线", Status: store.ProposalStatusFailed,
		Result: string(failedResultRaw), ExpiresAt: now + 300000, CreatedAt: now - 3000, UpdatedAt: now - 3000,
	}))

	for _, tc := range []struct {
		name     string
		lang     string
		question string
		ruleWant string
	}{
		{"zh why", "zh", "为什么启动失败", "默认不主动附带建议"},
		{"en why", "en", "why did startup fail", "without unsolicited suggestions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inputJSON, err := json.Marshal(agentTaskInput{
				Message: tc.question, Lang: tc.lang, ModelID: "model-user-a", ReasoningEffort: "max",
			})
			require.NoError(t, err)
			req, err := ag.BuildAssistantAcceptRequest(store.AgentTask{
				ID: "task-s4-" + tc.lang, UserID: "user-a", Channel: channel, SessionGeneration: gen,
				RequestDigest: "digest-s4-" + tc.lang, ModelID: "model-user-a", ReasoningEffort: "max",
				InputJSON: string(inputJSON), DeadlineAt: time.Now().Add(5 * time.Minute),
			})
			require.NoError(t, err)
			var input harness.AssistantTaskInput
			require.NoError(t, json.Unmarshal(req.Input, &input))

			var sys strings.Builder
			proposalBlock := ""
			for _, m := range input.Messages {
				if m.Role != "system" {
					continue
				}
				sys.WriteString(m.Content)
				sys.WriteByte('\n')
				if strings.Contains(m.Content, "本会话确认卡真实状态") ||
					strings.Contains(m.Content, "Recent action proposal results") {
					proposalBlock = m.Content
				}
			}
			require.NotEmpty(t, proposalBlock, "recent proposal block must be injected")
			sysText := sys.String()

			for _, target := range []string{proposalBlock, sysText} {
				lower := strings.ToLower(target)
				assert.NotContains(t, lower, "建议先停止占用方", "header must not instruct stopping the occupant on S4 why-questions")
				assert.NotContains(t, lower, "suggest stopping the occupant", "en header must not suggest stopping the occupant")
				assert.NotContains(t, lower, "suggest stopping", "header must not suggest stopping another trader")
				assert.NotContains(t, sysText, "建议先停止", "header must not advise stopping on why-questions")
			}

			if tc.lang == "en" {
				assert.Contains(t, sysText, "Confirm starting trader: 长线")
				assert.Contains(t, sysText, "Confirm starting trader: 短线")
			} else {
				assert.Contains(t, sysText, "确认启动交易员「长线」")
				assert.Contains(t, sysText, "确认启动交易员「短线」")
			}
			assert.Contains(t, sysText, "- [confirmed]")
			assert.Contains(t, sysText, "- [failed]")
			assert.Contains(t, sysText, "长线")
			if tc.lang == "en" {
				assert.Contains(t, sysText, "only one trader may run per account")
			} else {
				assert.Contains(t, sysText, "同一账户")
			}
			assert.NotContains(t, sysText, "请先停止")
			assert.Contains(t, sysText, tc.ruleWant)
			assert.False(t, harness.ScanCredentials(sysText).Detected, "system context must pass ScanCredentials")
			assert.False(t, harness.ScanCredentials(string(req.Input)).Detected, "full Accept input must pass ScanCredentials")
		})
	}
}

func TestBackendLogsToolPromptTargetResolutionContract(t *testing.T) {
	env := newProposalTestEnv(t)
	bullet := func(t *testing.T, prompt string) string {
		t.Helper()
		for _, line := range strings.Split(prompt, "\n") {
			if strings.Contains(line, "**get_backend_logs**") {
				return line
			}
		}
		require.FailNow(t, "system prompt missing get_backend_logs tool bullet")
		return ""
	}

	zhLine := bullet(t, env.agent.buildSystemPromptForStoreUser("zh", "user-a"))
	assert.Contains(t, zhLine, "trader_id")
	assert.Contains(t, zhLine, "焦点")
	assert.Regexp(t, `仅有一个(自有)?交易员`, zhLine)
	assert.Contains(t, zhLine, "多个交易员")
	assert.Contains(t, zhLine, "无法核实")
	assert.Regexp(t, `(绝不|从不|不按|禁止按).*trader_name`, zhLine)
	assert.NotContains(t, zhLine, "精确 trader_id 或已验证工作台焦点")

	enLine := strings.ToLower(bullet(t, env.agent.buildSystemPromptForStoreUser("en", "user-a")))
	assert.Contains(t, enLine, "trader_id")
	assert.Contains(t, enLine, "focus")
	assert.Contains(t, enLine, "single owned trader")
	assert.Contains(t, enLine, "multiple traders")
	assert.Contains(t, enLine, "unverifiable")
	assert.Contains(t, enLine, "never match by name")
	assert.NotContains(t, enLine, "focus only")
	assert.NotRegexp(t, `exact trader_id or verified workspace focus\)?\s*;`, enLine)

	for _, tc := range []struct {
		name     string
		line     string
		focusKey string
		singleRe string
	}{
		{"zh", zhLine, "焦点", `仅有一个(自有)?交易员`},
		{"en", enLine, "focus", `single owned trader`},
	} {
		idPos := strings.Index(tc.line, "trader_id")
		focusPos := strings.Index(tc.line, tc.focusKey)
		singleMatch := regexp.MustCompile(tc.singleRe).FindStringIndex(tc.line)
		require.GreaterOrEqual(t, idPos, 0, tc.name)
		require.Greater(t, focusPos, idPos, "%s bullet must put explicit trader_id before focus", tc.name)
		require.NotNil(t, singleMatch, tc.name)
		require.Greater(t, singleMatch[0], focusPos, "%s bullet must put single-trader fallback after focus", tc.name)
	}
}
