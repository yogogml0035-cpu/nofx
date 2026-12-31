package store

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var t07ExpectedMigrationIDs = []string{
	"action_proposal_v1",
	"agent_tasks_v1",
	"decision_market_reference_v1",
	"evidence_ledger_v1",
	"execution_intent_v1",
	"grid_execution_v1",
	"management_period_contribution_v1",
	"position_management_v1",
	"recovery_state_v1",
	"stop_persistence_v1",
	"strategy_run_snapshot_v1",
	"strategy_v2_market_reference",
	"strategy_version_v1",
	"trader_run_strategy_version_v1",
	"trader_runtime_state_v1",
	"workspace_query_v1",
}

func t07NewProposalRow(t *testing.T, st *Store, userID, channel, actionKind string, now time.Time) *ActionProposal {
	t.Helper()
	ctx := context.Background()
	gen, err := st.AgentTask().CurrentGeneration(ctx, userID, channel)
	require.NoError(t, err)
	p := &ActionProposal{
		UserID: userID, Channel: channel, SessionGeneration: gen,
		ObjectType: "trader", ObjectID: "trader-" + userID, ObjectVersion: 1,
		ActionKind: actionKind, ToolName: "draft_trader_action",
		ArgsJSON: `{"binding":{"user_id":"` + userID + `"}}`,
		Lang:     "zh", Title: "T07 card", Summary: "s", Diff: `[]`, Warnings: `[]`,
		Options:     `[{"key":"confirm","label":"确认"},{"key":"cancel","label":"取消"}]`,
		AffectedSet: `[]`, Risk: "low",
		ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
	}
	require.NoError(t, st.ActionProposal().Create(ctx, p))
	return p
}

func TestT07TelegramMessageIDConditionalCASAndLookup(t *testing.T) {
	openT07StoreDual(t, "t07-msgid-cas", func(t *testing.T, st *Store, _ DBConfig) {
		now := time.Now().UTC()
		p := t07NewProposalRow(t, st, "user-t07", "telegram", "trader.start", now)

		_, err := st.ActionProposal().GetByTelegramMessageID(context.Background(), "user-t07", 555001)
		require.ErrorIs(t, err, ErrProposalNotFound)

		ok, err := st.ActionProposal().SetTelegramMessageID(context.Background(), "user-t07", p.ID, 555001, now)
		require.NoError(t, err)
		require.True(t, ok, "first pending telegram_message_id write must succeed")

		got, err := st.ActionProposal().GetForUser(context.Background(), "user-t07", p.ID)
		require.NoError(t, err)
		require.NotNil(t, got.TelegramMessageID)
		assert.Equal(t, int64(555001), *got.TelegramMessageID)

		// Same message ID retry is idempotent; conflicting message ID or wrong user cannot overwrite.
		ok, err = st.ActionProposal().SetTelegramMessageID(context.Background(), "user-t07", p.ID, 555001, now)
		require.NoError(t, err)
		assert.True(t, ok, "same msgID retry is idempotent")
		ok, err = st.ActionProposal().SetTelegramMessageID(context.Background(), "user-t07", p.ID, 555002, now)
		require.NoError(t, err)
		assert.False(t, ok, "different msgID must not overwrite existing telegram_message_id")
		ok, err = st.ActionProposal().SetTelegramMessageID(context.Background(), "other-user", p.ID, 555003, now)
		require.NoError(t, err)
		assert.False(t, ok, "other user ID cannot update row")

		found, err := st.ActionProposal().GetByTelegramMessageID(context.Background(), "user-t07", 555001)
		require.NoError(t, err)
		assert.Equal(t, p.ID, found.ID)
		_, err = st.ActionProposal().GetByTelegramMessageID(context.Background(), "other-user", 555001)
		require.ErrorIs(t, err, ErrProposalNotFound, "lookup is scoped to owner user_id")
		_, err = st.ActionProposal().GetByTelegramMessageID(context.Background(), "user-t07", 555002)
		require.ErrorIs(t, err, ErrProposalNotFound)

		// Channel isolation on lookup even if a web row carried same numeric message ID.
		webRow := t07NewProposalRow(t, st, "user-t07", AgentTaskChannelWeb, "strategy.create", now)
		require.NoError(t, st.GormDB().Model(&ActionProposal{}).Where("id = ?", webRow.ID).
			Update("telegram_message_id", int64(555001)).Error)
		found, err = st.ActionProposal().GetByTelegramMessageID(context.Background(), "user-t07", 555001)
		require.NoError(t, err)
		assert.Equal(t, p.ID, found.ID, "lookup only returns telegram channel cards")

		// Non-pending rows cannot gain or change telegram_message_id.
		_, err = st.ActionProposal().Cancel(context.Background(), "user-t07", p.ID, now)
		require.NoError(t, err)
		ok, err = st.ActionProposal().SetTelegramMessageID(context.Background(), "user-t07", p.ID, 555009, now)
		require.NoError(t, err)
		assert.False(t, ok, "cancelled row rejects telegram_message_id CAS")
	})
}

func TestT07FailPendingDeliveryCASAndNoGhostPending(t *testing.T) {
	openT07StoreDual(t, "t07-fail-delivery", func(t *testing.T, st *Store, _ DBConfig) {
		now := time.Now().UTC()
		ctx := context.Background()
		p1 := t07NewProposalRow(t, st, "user-t07", "telegram", "trader.start", now)
		p2 := t07NewProposalRow(t, st, "user-t07", "telegram", "trader.start", now)

		// Cancel p2 before delivery fails: FailPendingDelivery must never overwrite cancelled.
		_, err := st.ActionProposal().Cancel(ctx, "user-t07", p2.ID, now)
		require.NoError(t, err)
		ok, err := st.ActionProposal().FailPendingDelivery(ctx, "user-t07", p2.ID, now)
		require.NoError(t, err)
		assert.False(t, ok, "already-cancelled row is not rewritten by delivery failure")
		got2, err := st.ActionProposal().GetForUser(ctx, "user-t07", p2.ID)
		require.NoError(t, err)
		assert.Equal(t, ProposalStatusCancelled, got2.Status)

		ok, err = st.ActionProposal().FailPendingDelivery(ctx, "user-t07", p1.ID, now)
		require.NoError(t, err)
		assert.True(t, ok, "pending card transitions to failed on delivery failure")
		got1, err := st.ActionProposal().GetForUser(ctx, "user-t07", p1.ID)
		require.NoError(t, err)
		assert.Equal(t, ProposalStatusFailed, got1.Status)
		assert.False(t, strings.Contains(got1.Result, "timeout http://"), "result contains no raw transport error")
		res, err := got1.DecodeResult()
		require.NoError(t, err)
		assert.Equal(t, "failed", res.Stage)
		assert.Equal(t, "delivery_unconfirmed", res.Code)
		require.NotNil(t, res.Payload)
		assert.Equal(t, "delivery_unconfirmed", res.Payload["code"])
		assert.Equal(t, "delivery_unconfirmed", res.Payload["reason_code"])
		assert.Equal(t, true, res.Payload["error_user_safe"])
		errText, _ := res.Payload["error"].(string)
		assert.NotEmpty(t, errText)

		var rawMap map[string]any
		require.NoError(t, json.Unmarshal([]byte(got1.Result), &rawMap))
		assert.Equal(t, "delivery_unconfirmed", rawMap["code"])

		// Second call is a no-op CAS (already failed, not pending).
		ok, err = st.ActionProposal().FailPendingDelivery(ctx, "user-t07", p1.ID, now)
		require.NoError(t, err)
		assert.False(t, ok)

		// Zero pending rows remain for this session and generation, so no pending card or fake account mutex remains.
		pendings, err := st.ActionProposal().ListPending(ctx, "user-t07", "telegram", p1.SessionGeneration, 10)
		require.NoError(t, err)
		assert.Empty(t, pendings, "no ghost pending rows remain")
		byAction, err := st.ActionProposal().ListPendingByAction(ctx, "user-t07", "telegram", "trader.start", p1.SessionGeneration, "", 10)
		require.NoError(t, err)
		assert.Empty(t, byAction, "failed delivery card must not trigger fake same-account pending mutex warnings")
	})
}

func TestT07FreshSchemaColumnsAndMigrationIDs(t *testing.T) {
	openT07StoreDual(t, "t07-fresh-schema", func(t *testing.T, st *Store, _ DBConfig) {
		assert.True(t, st.GormDB().Migrator().HasColumn("telegram_configs", "bound_sender_id"), "fresh DB must have telegram_configs.bound_sender_id")
		assert.True(t, st.GormDB().Migrator().HasColumn("action_proposals", "telegram_message_id"), "fresh DB must have action_proposals.telegram_message_id")
		var ids []string
		require.NoError(t, st.GormDB().Table("schema_migrations").Order("id").Pluck("id", &ids).Error)
		assert.Equal(t, t07ExpectedMigrationIDs, ids, "schema_migrations ID set must equal pre-T07 16-ID baseline without temporary migration IDs")
	})
}
