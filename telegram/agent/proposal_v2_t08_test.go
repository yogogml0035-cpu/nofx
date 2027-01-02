package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/store"
)

func t08TGSeedCardRow(t *testing.T, st *store.Store, id, status, actionKind, targetName, resultJSON string) string {
	t.Helper()
	cfg, err := st.TelegramConfig().Get()
	require.NoError(t, err)
	require.NotNil(t, cfg)
	require.NotNil(t, cfg.BoundSenderID)
	payload := map[string]any{"trader_id": "tr-tg-target", "action": "close_long", "symbol": "BTCUSDT"}
	payloadRaw, err := json.Marshal(payload)
	require.NoError(t, err)
	env := proposalEnvelope{
		Binding: BindingSnapshot{
			UserID: "user-a", ChatID: 1001, BoundAtNano: cfg.BoundAt.UTC().UnixNano(),
			BoundSenderID: *cfg.BoundSenderID, BindNonce: cfg.BoundNonce,
		},
		Payload: payloadRaw, BotSelfID: testBotSelfID,
	}
	envRaw, err := json.Marshal(env)
	require.NoError(t, err)
	now := time.Now().UTC().UnixMilli()
	row := &store.ActionProposal{
		ID: id, UserID: "user-a", Channel: ChannelTelegram, SessionGeneration: 0,
		ObjectType: "trader", ObjectID: "tr-tg-target", ObjectVersion: 1, ActionKind: actionKind,
		ArgsJSON: string(envRaw), Diff: `[]`, Warnings: `[]`, Options: `[{"key":"confirm"}]`,
		ParameterDigest: store.ProposalParameterDigest(string(payloadRaw)),
		Risk:            "high", ExpiresAt: now + 300000, Status: status, Result: resultJSON, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, st.ActionProposal().Create(context.Background(), row))
	if st.GormDB().Migrator().HasColumn("action_proposals", "target_name") {
		require.NoError(t, st.GormDB().Exec("UPDATE action_proposals SET target_name = ? WHERE id = ?", targetName, id).Error)
	} else {
		require.NoError(t, st.GormDB().Exec("UPDATE action_proposals SET title = ? WHERE id = ?", targetName, id).Error)
	}
	_ = tgTestDeliverRow(st, id)
	return id
}

func TestT08TelegramV2FormatProposalCardStructured(t *testing.T) {
	v2JSON := `{
		"proposal_id":"prop_tg_v2_render",
		"action_kind":"trader.start",
		"target_name":"短线",
		"diff":[{"field":"is_running","before":"stopped","after":"running"}],
		"affected_traders":[{"trader_id":"tr-internal-uuid","trader_name":"短线","is_running":false}],
		"warnings":[{"code":"initial_balance_reset","params":{}}],
		"options":[{"key":"confirm","style":"primary"},{"key":"cancel","style":"secondary"}],
		"expires_at":"2026-12-31T08:15:00Z",
		"created_at":"2026-12-31T08:10:00Z",
		"status":"pending","channel":"telegram","session_generation":0,
		"object_type":"trader","object_id":"tr-internal-uuid","object_version":3,"risk":"high"
	}`
	var card nofxiagent.ActionProposal
	require.NoError(t, json.Unmarshal([]byte(v2JSON), &card))

	zhText := FormatProposalCard(card, "zh")
	enText := FormatProposalCard(card, "en")
	assert.Contains(t, zhText, "短线", "zh card must render target_name when title column absent")
	assert.Contains(t, enText, "短线")
	assert.NotContains(t, zhText, "trader.start", "raw action_kind enum must not be printed")
	assert.NotContains(t, enText, "trader.start")
	assert.NotContains(t, zhText, "风险等级：high", "raw risk enum must not be printed")
	assert.NotContains(t, enText, "Risk level: high")
	assert.Contains(t, zhText, "高")
	assert.Contains(t, enText, "High")
	assert.NotContains(t, zhText, "数据可靠性")
	assert.NotContains(t, enText, "Data reliability")
	assert.NotContains(t, zhText, "prop_tg_v2_render", "internal proposal ID must not be printed on card")
	assert.NotContains(t, enText, "prop_tg_v2_render")
	assert.Contains(t, zhText, "初始余额", "warning initial_balance_reset must render localized zh text, got: %s", zhText)
	assert.Contains(t, strings.ToLower(enText), "initial balance", "warning initial_balance_reset must render localized en text, got: %s", enText)
	assert.NotContains(t, zhText, "initial_balance_reset")
	assert.NotContains(t, enText, "initial_balance_reset")
	assert.NotContains(t, enText, "Impact scope", "single affected trader scope block should not repeat target on simple start card")
}

func TestT08TelegramV2FailedA9RepeatLanguageSwitchAndDeliveryCode(t *testing.T) {
	openT07TelegramDualStore(t, "t08-a9-lang", func(t *testing.T, st *store.Store) {
		seedT07TelegramBound(t, st, "user-a", 1001, 1001)
		llm := &mockLLM{}
		mgr := newT07TestManager(t, st, llm)
		tgAgent := t07AuthAgent(t, mgr)
		ctx := context.Background()
		mkBusyResult := func(ownerID string) string {
			res := store.ProposalResult{
				OperationID: "op_tg_busy_a9", Stage: "failed", Code: "ACCOUNT_BUSY", RefreshScopes: []string{"traders"},
				ProcessedAt: time.Now().UTC().UnixMilli(),
				Payload: map[string]any{
					"code":                   "ACCOUNT_BUSY",
					"occupant_owner_user_id": ownerID, "occupant_name_at_failure": "长线冻结名",
					"error": "旧的中文冻结错误文本含长线冻结名", "error_user_safe": true,
					"account_key": strings.Repeat("f", 64),
				},
			}
			raw, _ := json.Marshal(res)
			return string(raw)
		}
		pid := t08TGSeedCardRow(t, st, "prop_tg_a9_repeat", store.ProposalStatusFailed, nofxiagent.ProposalActionTraderStart, "短线", mkBusyResult("user-a"))
		auth := tgTestAuth(st, 1001, pid)
		outZh, errZh := tgAgent.ConfirmProposal(ctx, "user-a", 1001, pid, nofxiagent.ProposalOptionConfirm, "", "zh", auth)
		require.NoError(t, errZh, "failed repeat confirm in zh must be idempotent, got %v", errZh)
		require.NotNil(t, outZh)
		require.NotNil(t, outZh.Result)
		assert.True(t, outZh.Result.AlreadyProcessed)
		assert.Contains(t, outZh.DisplayText, "长线冻结名")
		assert.Contains(t, outZh.DisplayText, "账户")
		outEn, errEn := tgAgent.ConfirmProposal(ctx, "user-a", 1001, pid, nofxiagent.ProposalOptionConfirm, "", "en", auth)
		require.NoError(t, errEn, "failed repeat confirm in en must be idempotent, got %v", errEn)
		require.NotNil(t, outEn)
		assert.Contains(t, outEn.DisplayText, "长线冻结名", "frozen occupant name preserved across language switch")
		assert.True(t, strings.Contains(outEn.DisplayText, "occupied") || strings.Contains(outEn.DisplayText, "account"), "en repeat confirm DisplayText must be English, got: %s", outEn.DisplayText)
		assert.NotContains(t, outEn.DisplayText, "本次启动")
		assert.NotContains(t, outEn.DisplayText, "请先停止")
		resJSON, _ := json.Marshal(outEn.Result)
		assert.NotContains(t, string(resJSON), strings.Repeat("f", 64))
		resMap := map[string]any{}
		require.NoError(t, json.Unmarshal(resJSON, &resMap))
		assert.Equal(t, "ACCOUNT_BUSY", resMap["code"], "structured code must survive repeat result")
		assert.NotContains(t, resMap, "message")
		pidLoss := t08TGSeedCardRow(t, st, "prop_tg_a9_loss", store.ProposalStatusFailed, nofxiagent.ProposalActionTraderStart, "短线", mkBusyResult("user-b"))
		authLoss := tgTestAuth(st, 1001, pidLoss)
		outLoss, errLoss := tgAgent.ConfirmProposal(ctx, "user-a", 1001, pidLoss, nofxiagent.ProposalOptionConfirm, "", "zh", authLoss)
		require.NoError(t, errLoss)
		require.NotNil(t, outLoss)
		assert.NotContains(t, outLoss.DisplayText, "长线冻结名", "lost owner permission must render generic occupancy reason without frozen name")
		duRes, _ := json.Marshal(store.ProposalResult{
			OperationID: "op_du_tg", Stage: "failed", Code: "delivery_unconfirmed", ProcessedAt: time.Now().UnixMilli(),
			Payload: map[string]any{"code": "delivery_unconfirmed", "error": "卡片投递未确认，本次操作未生效，请重新发起。 / Card delivery was not confirmed and no action took effect. Please request a new card.", "error_user_safe": true},
		})
		pidDU := t08TGSeedCardRow(t, st, "prop_tg_du_v2", store.ProposalStatusFailed, nofxiagent.ProposalActionTraderStart, "短线", string(duRes))
		outDUZh, errDUZh := tgAgent.ConfirmProposal(ctx, "user-a", 1001, pidDU, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, pidDU))
		require.NoError(t, errDUZh)
		outDUEn, errDUEn := tgAgent.ConfirmProposal(ctx, "user-a", 1001, pidDU, nofxiagent.ProposalOptionConfirm, "", "en", tgTestAuth(st, 1001, pidDU))
		require.NoError(t, errDUEn)
		assert.Contains(t, outDUZh.DisplayText, "投递")
		assert.NotContains(t, outDUZh.DisplayText, " / Card delivery")
		assert.Contains(t, strings.ToLower(outDUEn.DisplayText), "delivery")
		assert.NotContains(t, outDUEn.DisplayText, "卡片投递未确认")
		assert.Zero(t, llm.calls, "all confirm paths above must make zero LLM calls")
	})
}

func TestT08TelegramV2CloseIncompleteDisplayAndAllowlist(t *testing.T) {
	openT07TelegramDualStore(t, "t08-ci", func(t *testing.T, st *store.Store) {
		seedT07TelegramBound(t, st, "user-a", 1001, 1001)
		llm := &mockLLM{}
		mgr := newT07TestManager(t, st, llm)
		tgAgent := t07AuthAgent(t, mgr)
		ctx := context.Background()
		rawResult, _ := json.Marshal(store.ProposalResult{
			OperationID: "op_close_inc_1", Stage: "close_incomplete", RefreshScopes: []string{"positions"},
			ProcessedAt: time.Now().UnixMilli(),
			Payload: map[string]any{
				"symbol": "BTCUSDT", "action": "close_long",
				"requested_quantity": 1.5, "remaining_quantity": 0.25,
				"remaining":   map[string]any{"remaining_quantity": 0.25, "read_error": "RAW_READ_ERR_LEAK"},
				"account_key": strings.Repeat("9", 64),
				"error":       "RAW_DISPATCH_ERR_CLOSE_INCOMPLETE_LEAK",
			},
		})
		pid := t08TGSeedCardRow(t, st, "prop_tg_close_inc", store.ProposalStatusConfirmed, nofxiagent.ProposalActionTradeExecute, "BTCUSDT", string(rawResult))
		out, err := tgAgent.ConfirmProposal(ctx, "user-a", 1001, pid, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, pid))
		require.NoError(t, err)
		require.NotNil(t, out)
		assert.Contains(t, out.DisplayText, "0.25", "close_incomplete DisplayText must state remaining quantity 0.25, got: %s", out.DisplayText)
		rawOut, _ := json.Marshal(out.Result)
		s := string(rawOut)
		for _, marker := range []string{strings.Repeat("9", 64), "RAW_DISPATCH_ERR_CLOSE_INCOMPLETE_LEAK", "RAW_READ_ERR_LEAK", "account_key", "read_error"} {
			assert.NotContains(t, s, marker, "close_incomplete result leaked raw marker %s: %s", marker, s)
		}
		assert.Contains(t, s, "0.25", "safe remaining quantity must be preserved in result")
	})
}
