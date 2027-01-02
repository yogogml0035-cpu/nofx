package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/store"
	"nofx/trader/gate/gatefake"
)

func createBusyTestTrader(t *testing.T, st *store.Store, id, uid, name, exchangeID string, running bool) {
	t.Helper()
	modelID, strategyID := "model-user-a", "strat-a1"
	if uid == "user-b" {
		modelID, strategyID = "model-user-b", "strat-b1"
	}
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: id, UserID: uid, Name: name,
		AIModelID: modelID, ExchangeID: exchangeID, StrategyID: strategyID,
		InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: running, IsCrossMargin: true,
	}))
}

func cardTextAndToolResult(c ActionProposal, raw string) string {
	return t08WarningsText(c.Warnings, "zh") + "\n" + raw
}

func TestProposeTraderStartAccountConflict(t *testing.T) {
	t.Run("same user live occupant adds visible mutual-exclusion warning", func(t *testing.T) {
		env := newProposalTestEnv(t)
		// Fixture: trader-a-running ("Alpha Running") is running on ex-user-a,
		// trader-a-stopped ("Alpha Stopped") shares ex-user-a and is stopped.
		raw, cards := callWriteTool(t, env.agent, "user-a", 101, "zh", "manage_trader",
			`{"action":"start","trader_id":"trader-a-stopped"}`)
		require.Len(t, cards, 1, "route A keeps card creation allowed for user choice")
		combined := cardTextAndToolResult(cards[0], raw)
		assert.Contains(t, combined, "Alpha Running", "card or tool result must name the live occupant")
		assert.Contains(t, combined, "同一账户")

		running, err := env.store.Trader().GetByID("trader-a-running")
		require.NoError(t, err)
		assert.True(t, running.ActiveDesire(), "occupant must never be stopped implicitly")
	})

	t.Run("same session pending start cards on same account warn about each other", func(t *testing.T) {
		for _, tc := range []struct {
			name           string
			sameExchangeID bool
		}{
			{name: "same exchange id", sameExchangeID: true},
			{name: "distinct exchange configs same account key", sameExchangeID: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				env := newProposalTestEnv(t)
				st := env.store
				require.NoError(t, st.GormDB().Create(&store.Exchange{
					ID: "ex-iso-p1", UserID: "user-a", Name: "Iso P1", Type: "cex", ExchangeType: "gate",
					Enabled: true, APIKey: "key-p1", SecretKey: "secret-p1", AccountKey: "acct-pair-1",
				}).Error)
				ex2 := "ex-iso-p1"
				if !tc.sameExchangeID {
					ex2 = "ex-iso-p2"
					require.NoError(t, st.GormDB().Create(&store.Exchange{
						ID: ex2, UserID: "user-a", Name: "Iso P2", Type: "cex", ExchangeType: "gate",
						Enabled: true, APIKey: "key-p2", SecretKey: "secret-p2", AccountKey: "acct-pair-1",
					}).Error)
				}
				createBusyTestTrader(t, st, "trader-iso-1", "user-a", "短线一号", "ex-iso-p1", false)
				createBusyTestTrader(t, st, "trader-iso-2", "user-a", "短线二号", ex2, false)

				raw1, cards1 := callWriteTool(t, env.agent, "user-a", 101, "zh", "manage_trader",
					`{"action":"start","trader_id":"trader-iso-1"}`)
				require.Len(t, cards1, 1, "first start card should be created, raw: %s", raw1)

				raw2, cards2 := callWriteTool(t, env.agent, "user-a", 101, "zh", "manage_trader",
					`{"action":"start","trader_id":"trader-iso-2"}`)
				require.Len(t, cards2, 1, "route A allows creating second card with explicit conflict warning")
				combined := cardTextAndToolResult(cards2[0], raw2)
				assert.Contains(t, combined, "短线一号", "second card must warn about the other pending start card")
				assert.Contains(t, combined, "同一账户")

				// A trader on an unrelated account has no mutual-exclusion warning.
				require.NoError(t, st.GormDB().Create(&store.Exchange{
					ID: "ex-iso-other", UserID: "user-a", Name: "Iso Other", Type: "cex", ExchangeType: "gate",
					Enabled: true, APIKey: "key-other", SecretKey: "secret-other", AccountKey: "acct-unrelated",
				}).Error)
				createBusyTestTrader(t, st, "trader-iso-3", "user-a", "独立账户短线", "ex-iso-other", false)
				raw3, cards3 := callWriteTool(t, env.agent, "user-a", 101, "zh", "manage_trader",
					`{"action":"start","trader_id":"trader-iso-3"}`)
				require.Len(t, cards3, 1, "independent account must still create card, raw: %s", raw3)
				assert.NotContains(t, t08WarningsText(cards3[0].Warnings, "zh"), "同一账户")
			})
		}
	})
}

func TestProposeTraderStartCrossUserOccupantIsOpaque(t *testing.T) {
	env := newProposalTestEnv(t)
	st := env.store
	ctx := context.Background()

	fake := gatefake.New()
	t.Cleanup(fake.Close)
	fake.SetAccount("key-user-b-real", 770001)
	fake.SetAccount("key-user-a-real", 770001)
	oldBase := os.Getenv("GATE_API_BASE_PATH")
	t.Setenv("GATE_API_BASE_PATH", fake.URL)

	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-b-shared-acct", UserID: "user-b", Name: "B Shared Gate", Type: "cex", ExchangeType: "gate",
		Enabled: true, APIKey: "key-user-b-real", SecretKey: "0123456789abcdef0123456789abcdef",
	}).Error)
	createBusyTestTrader(t, st, "trader-b-hidden-holder", "user-b", "B私密交易员名称", "ex-b-shared-acct", false)
	fullB, err := st.Trader().GetFullConfig("user-b", "trader-b-hidden-holder")
	require.NoError(t, err)
	atB, err := env.tm.PrepareAdoptedTrader(st, "user-b", "trader-b-hidden-holder")
	require.NoError(t, err)
	authority, err := env.tm.AcquireExecutionIfFlat(ctx, st, fullB.Trader, atB)
	require.NoError(t, err, "user-b holder should acquire its own account authority")
	require.NotNil(t, authority)
	t.Cleanup(func() {
		_ = env.tm.RevokeAuthority(authority, "trader-b-hidden-holder", "test cleanup")
	})

	exB, err := st.Exchange().GetByID("user-b", "ex-b-shared-acct")
	require.NoError(t, err)
	require.NotEmpty(t, exB.AccountKey)

	t.Setenv("GATE_API_BASE_PATH", oldBase)
	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-a-same-acct", UserID: "user-a", Name: "A Same Account Config", Type: "cex", ExchangeType: "gate",
		Enabled: true, APIKey: "key-user-a-real", SecretKey: "0123456789abcdef0123456789abcdef",
		AccountKey: exB.AccountKey,
	}).Error)
	createBusyTestTrader(t, st, "trader-a-wants-account", "user-a", "A目标交易员", "ex-a-same-acct", false)

	raw, cards := callWriteTool(t, env.agent, "user-a", 101, "zh", "manage_trader",
		`{"action":"start","trader_id":"trader-a-wants-account"}`)
	require.Len(t, cards, 1)
	combined := t08WarningsText(cards[0].Warnings, "zh")
	assert.Contains(t, combined, "占用", "card must carry occupied-account warning")
	assert.NotContains(t, combined, "B私密交易员名称", "cross-user occupant name must never leak")
	assert.NotContains(t, combined, "trader-b-hidden-holder", "cross-user occupant trader ID must never leak")
	assert.False(t, harness.ScanCredentials(combined).Detected)
	assert.False(t, harness.ScanToolResultJSON(raw).Detected)
}

func TestConfirmTraderStartAccountBusyReturnsFailedCard(t *testing.T) {
	env := newProposalTestEnv(t)
	st := env.store
	ctx := context.Background()

	fake := gatefake.New()
	t.Cleanup(fake.Close)
	fake.SetAccount("key-card-isolated", 880088)
	t.Setenv("GATE_API_BASE_PATH", fake.URL)

	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-card-busy-shared", UserID: "user-a", Name: "Shared Busy Gate", Type: "cex", ExchangeType: "gate",
		Enabled: true, APIKey: "key-card-isolated", SecretKey: "0123456789abcdef0123456789abcdef",
	}).Error)
	createBusyTestTrader(t, st, "trader-card-target", "user-a", "短线目标", "ex-card-busy-shared", false)

	// Create the pending card before any occupant runs on this account.
	p := oneProposal(t, env, "manage_trader", `{"action":"start","trader_id":"trader-card-target"}`)
	require.Equal(t, ProposalStatusPending, p.Status)

	// Simulate the user starting the occupant directly from the workspace.
	createBusyTestTrader(t, st, "trader-card-occupant", "user-a", "长线占用方", "ex-card-busy-shared", true)
	adoptAgentTrader(t, st, "trader-card-occupant")
	require.NoError(t, env.tm.LoadUserTradersFromStore(st, "user-a"))
	waitAgentTraderRunning(t, env.agent, "trader-card-occupant")

	res, confirmErr := env.agent.ConfirmProposal(ctx, "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.Error(t, confirmErr, "occupied account confirm must return an error, got res=%+v", res)
	assert.Nil(t, res)

	row, err := st.ActionProposal().GetForUser(ctx, "user-a", p.ProposalID)
	require.NoError(t, err)
	assert.Equal(t, store.ProposalStatusFailed, row.Status, "DB must persist terminal failed")
	decoded, err := row.DecodeResult()
	require.NoError(t, err)
	assert.NotEmpty(t, decoded.RefreshScopes, "failed runtime proposal must preserve refresh scopes")
	errText, _ := decoded.Payload["error"].(string)
	assert.Contains(t, errText, "长线占用方")
	assert.NotContains(t, errText, "trader-card-occupant", "stored failure reason should use names, not raw internal trader IDs")
	assert.NotContains(t, errText, "action proposal execution failed")

	rec := httptest.NewRecorder()
	writeProposalError(rec, confirmErr)
	assert.Equal(t, http.StatusConflict, rec.Code, "ACCOUNT_BUSY must map to HTTP 409, body: %s", rec.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "ACCOUNT_BUSY", body["code"])
	assert.NotContains(t, body, "error")
	bodyParams, ok := body["params"].(map[string]any)
	require.True(t, ok)
	msg := RenderProposalCodeText("ACCOUNT_BUSY", bodyParams, "zh")
	assert.Contains(t, msg, "长线占用方")
	assert.NotContains(t, msg, "trader-card-occupant", "HTTP error must name occupant, not raw trader ID")
	cardBody, ok := body["proposal"].(map[string]any)
	require.True(t, ok, "error response must include the updated proposal card, body: %s", rec.Body.String())
	assert.Equal(t, "failed", cardBody["status"])
	assert.Equal(t, p.ProposalID, cardBody["proposal_id"])
	assert.NotContains(t, cardBody, "error_message")
	cparams, ok := cardBody["params"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "长线占用方", cparams["occupant_name"])

	// Retrying a failed proposal is idempotent: returns original failure result without side effects.
	res2, retryErr := env.agent.ConfirmProposal(ctx, "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, retryErr)
	require.NotNil(t, res2)
	assert.Equal(t, ProposalStatusFailed, res2.Status)
	assert.True(t, res2.AlreadyProcessed)
	assert.Contains(t, FormatProposalResultText(*res2, "zh"), "长线占用方")

	targetRow, err := st.Trader().GetByID("trader-card-target")
	require.NoError(t, err)
	assert.False(t, targetRow.ActiveDesire(), "refused target trader must remain stopped")
	occRow, err := st.Trader().GetByID("trader-card-occupant")
	require.NoError(t, err)
	assert.True(t, occRow.ActiveDesire(), "occupant must remain running")
}

func TestConfirmTraderStartNonBusyRuntimeFailureReturnsFailedCard(t *testing.T) {
	env := newProposalTestEnv(t)
	st := env.store
	ctx := context.Background()

	fake := gatefake.New()
	t.Cleanup(fake.Close)
	fake.SetAccount("key-handover-flat", 880099)
	fake.FailIdentity("key-handover-flat", 403)
	t.Setenv("GATE_API_BASE_PATH", fake.URL)

	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-handover-only", UserID: "user-a", Name: "Handover Gate", Type: "cex", ExchangeType: "gate",
		Enabled: true, APIKey: "key-handover-flat", SecretKey: "0123456789abcdef0123456789abcdef",
	}).Error)
	createBusyTestTrader(t, st, "trader-handover-target", "user-a", "持仓交接目标", "ex-handover-only", false)

	p := oneProposal(t, env, "manage_trader", `{"action":"start","trader_id":"trader-handover-target"}`)
	_, confirmErr := env.agent.ConfirmProposal(ctx, "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.Error(t, confirmErr)

	rec := httptest.NewRecorder()
	writeProposalError(rec, confirmErr)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "identity unverified is a domain 400, body: %s", rec.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "ACCOUNT_IDENTITY_UNVERIFIED", body["code"])
	cardBody, ok := body["proposal"].(map[string]any)
	require.True(t, ok, "non-busy runtime failure must still attach failed proposal: %s", rec.Body.String())
	assert.Equal(t, "failed", cardBody["status"])

	row, err := st.ActionProposal().GetForUser(ctx, "user-a", p.ProposalID)
	require.NoError(t, err)
	assert.Equal(t, store.ProposalStatusFailed, row.Status)
	decoded, err := row.DecodeResult()
	require.NoError(t, err)
	assert.NotEmpty(t, decoded.RefreshScopes)
}

func TestBuildAssistantAcceptRequestIncludesRecentProposalOutcomes(t *testing.T) {
	env := newProposalTestEnv(t)
	st := env.store
	ag := env.agent
	ctx := context.Background()

	channel := store.AgentTaskChannelWeb
	gen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", channel)
	require.NoError(t, err)

	now := time.Now().UTC().UnixMilli()
	confirmedResult := `{"operation_id":"op_long","stage":"running","processed_at":` + jsonInt(now) + `,"payload":{"object_id":"trader-a-running"}}`
	failedResultRaw, err := json.Marshal(map[string]any{
		"operation_id": "", "stage": "failed", "processed_at": now,
		"payload": map[string]any{"code": "ACCOUNT_BUSY", "occupant_owner_user_id": "user-a", "occupant_name_at_failure": "Alpha Running"},
	})
	require.NoError(t, err)

	require.NoError(t, st.ActionProposal().Create(ctx, &store.ActionProposal{
		ID: "prop_ctx_long", UserID: "user-a", Channel: channel, SessionGeneration: gen,
		ObjectType: "trader", ObjectID: "trader-a-running", ActionKind: ProposalActionTraderStart,
		TargetName: "Alpha Running", Status: store.ProposalStatusConfirmed,
		Result: confirmedResult, ExpiresAt: now + 300000, CreatedAt: now - 4000, UpdatedAt: now - 4000,
	}))
	require.NoError(t, st.ActionProposal().Create(ctx, &store.ActionProposal{
		ID: "prop_ctx_short", UserID: "user-a", Channel: channel, SessionGeneration: gen,
		ObjectType: "trader", ObjectID: "trader-card-x", ActionKind: ProposalActionTraderStart,
		TargetName: "短线", Status: store.ProposalStatusFailed,
		Result: string(failedResultRaw), ExpiresAt: now + 300000, CreatedAt: now - 3000, UpdatedAt: now - 3000,
	}))
	// Cross-user and cross-channel rows in the same generation must never leak.
	require.NoError(t, st.ActionProposal().Create(ctx, &store.ActionProposal{
		ID: "prop_ctx_other_user", UserID: "user-b", Channel: channel, SessionGeneration: gen,
		ObjectType: "trader", ObjectID: "other", ActionKind: ProposalActionTraderStart,
		TargetName: "其他用户私密卡片", Status: store.ProposalStatusFailed,
		Result: string(failedResultRaw), ExpiresAt: now + 300000, CreatedAt: now - 2000, UpdatedAt: now - 2000,
	}))
	require.NoError(t, st.ActionProposal().Create(ctx, &store.ActionProposal{
		ID: "prop_ctx_other_chan", UserID: "user-a", Channel: "telegram", SessionGeneration: gen,
		ObjectType: "trader", ObjectID: "other", ActionKind: ProposalActionTraderStart,
		TargetName: "电报渠道神秘卡片", Status: store.ProposalStatusFailed,
		Result: string(failedResultRaw), ExpiresAt: now + 300000, CreatedAt: now - 1000, UpdatedAt: now - 1000,
	}))
	// Oversized title and 64-hex secret-shaped error text must be bounded and redacted.
	hex64 := strings.Repeat("abcdef0123456789", 4)
	hexResultRaw, _ := json.Marshal(map[string]any{
		"payload": map[string]any{"error": "锁冲突: /tmp/" + hex64 + ".lock"},
	})
	longTitle := strings.Repeat("超长标题", 80) // 320 runes
	require.NoError(t, st.ActionProposal().Create(ctx, &store.ActionProposal{
		ID: "prop_ctx_long_dirty", UserID: "user-a", Channel: channel, SessionGeneration: gen,
		ObjectType: "trader", ObjectID: "other", ActionKind: ProposalActionTraderStart,
		TargetName: longTitle, Status: store.ProposalStatusFailed,
		Result: string(hexResultRaw), ExpiresAt: now + 300000, CreatedAt: now, UpdatedAt: now,
	}))

	task := store.AgentTask{
		ID: "task-ctx-ask", UserID: "user-a", Channel: channel, SessionGeneration: gen,
		RequestDigest: "digest-ctx-ask", ModelID: "model-user-a",
		InputJSON:  `{"message":"为啥报错了","lang":"zh"}`,
		DeadlineAt: time.Now().Add(5 * time.Minute),
	}
	req, err := ag.BuildAssistantAcceptRequest(task)
	require.NoError(t, err)
	var input harness.AssistantTaskInput
	require.NoError(t, json.Unmarshal(req.Input, &input))

	var systemText strings.Builder
	for _, m := range input.Messages {
		if m.Role == "system" {
			systemText.WriteString(m.Content)
			systemText.WriteString("\n")
		}
	}
	got := systemText.String()
	assert.Contains(t, got, "确认启动交易员「短线」")
	assert.Contains(t, got, "Alpha Running")
	assert.Contains(t, got, "同一账户")
	assert.NotContains(t, got, "请先停止")
	assert.Contains(t, got, "确认启动交易员「Alpha Running」")
	assert.Contains(t, got, "failed")
	assert.Contains(t, got, "confirmed")
	assert.NotContains(t, got, "其他用户私密卡片", "another user's proposals must never enter context")
	assert.NotContains(t, got, "电报渠道神秘卡片", "another channel's proposals must not enter web context")
	assert.NotContains(t, got, hex64, "64-hex secret-shaped strings must be redacted before Accept scan")
	assert.NotContains(t, got, longTitle, "title length must be bounded")
	assert.False(t, harness.ScanCredentials(got).Detected, "full system context must pass Accept credential scan")

	// Real session clear advances generation: old generation proposals disappear.
	_, err = st.AgentTask().ClearSession(ctx, "user-a", channel, gen)
	require.NoError(t, err)
	newGen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", channel)
	require.NoError(t, err)
	require.Greater(t, newGen, gen)
	require.NoError(t, st.ActionProposal().Create(ctx, &store.ActionProposal{
		ID: "prop_ctx_new_gen", UserID: "user-a", Channel: channel, SessionGeneration: newGen,
		ObjectType: "trader", ObjectID: "new-trader", ActionKind: ProposalActionTraderStart,
		TargetName: "新会话代干净卡片", Status: store.ProposalStatusConfirmed,
		Result: confirmedResult, ExpiresAt: now + 300000, CreatedAt: now + 1000, UpdatedAt: now + 1000,
	}))

	taskAfter := task
	taskAfter.ID = "task-ctx-ask-after-clear"
	taskAfter.SessionGeneration = newGen
	taskAfter.RequestDigest = "digest-ctx-after-clear"
	reqAfter, err := ag.BuildAssistantAcceptRequest(taskAfter)
	require.NoError(t, err)
	var inputAfter harness.AssistantTaskInput
	require.NoError(t, json.Unmarshal(reqAfter.Input, &inputAfter))
	var afterText strings.Builder
	for _, m := range inputAfter.Messages {
		if m.Role == "system" {
			afterText.WriteString(m.Content)
			afterText.WriteString("\n")
		}
	}
	assert.Contains(t, afterText.String(), "新会话代干净卡片")
	assert.NotContains(t, afterText.String(), "确认启动交易员「短线」", "old generation proposals must not reappear after clear")
	assert.NotContains(t, afterText.String(), "确认启动交易员「Alpha Running」")
}

func jsonInt(v int64) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
