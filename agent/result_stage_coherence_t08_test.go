package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestT08ConfirmedRowResultStageConvergesWithLiveIntentNoRedispatch(t *testing.T) {
	t08rcDualRun(t, "stagecoh", func(t *testing.T, dialect string, st *store.Store, ag *Agent) {
		ctx := context.Background()
		gen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", store.AgentTaskChannelWeb)
		require.NoError(t, err)
		pid := "prop_stage_coh_" + dialect
		opID := manualOperationID(pid)
		origExp := time.Now().Add(6 * time.Minute).UnixMilli()

		resJSON, err := json.Marshal(map[string]any{
			"operation_id": opID, "stage": "pending_verification", "processed_at": time.Now().UnixMilli(),
			"payload": map[string]any{"symbol": "ETHUSDT"},
		})
		require.NoError(t, err)
		require.NoError(t, st.GormDB().Create(&store.ActionProposal{
			ID: pid, UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: gen,
			ObjectType: "trade", ObjectID: "ex-stage", ActionKind: ProposalActionTradeExecute,
			ArgsJSON: `{"symbol":"ETHUSDT"}`, Options: `[{"key":"confirm"}]`, Diff: `[]`, Warnings: `[]`, AffectedSet: `[]`,
			Status: store.ProposalStatusConfirmed, Result: string(resJSON), ExpiresAt: origExp,
			CreatedAt: time.Now().UnixMilli(), UpdatedAt: time.Now().UnixMilli(),
		}).Error)

		spec := manualTradeSpec{
			Version: manualTradeSpecVersion, ExchangeID: "ex-stage", AccountKey: "acct-stage-coh-" + dialect,
			Action: "close_long", Symbol: "ETHUSDT", PositionSide: "long", Quantity: 1, EstimatedNotional: 100,
		}
		intent := manualExecutionIntent(&store.ActionProposal{ID: pid, UserID: "user-a"}, spec)
		intent.AccountKey = spec.AccountKey
		_, _, err = st.ExecutionIntent().Prepare(intent)
		require.NoError(t, err)
		require.NoError(t, st.GormDB().Model(&store.ExecutionIntent{}).Where("id = ?", intent.ID).Updates(map[string]any{
			"stage": store.IntentStageUnknown, "exchange_order_id": "ord-after-verify-1",
		}).Error)

		// Initially unknown intent -> live stage pending_verification.
		cardBefore, ok := ag.ensureProposals().Get(ctx, "user-a", pid)
		require.True(t, ok)
		assert.Equal(t, "pending_verification", t08rcStageOfCard(cardBefore))

		// Order later verified/filled -> intent MarkSent; stored action_proposals.result.stage must converge without re-dispatch.
		require.NoError(t, st.ExecutionIntent().MarkSent(intent.ID, "ord-after-verify-1"))
		cardAfter, ok := ag.ensureProposals().Get(ctx, "user-a", pid)
		require.True(t, ok)
		assert.Equal(t, "sent", t08rcStageOfCard(cardAfter), "read model stage converges to live sent (%s)", dialect)
		assert.Equal(t, string(store.ProposalStatusConfirmed), string(cardAfter.Status))

		var storedResult string
		var storedStatus string
		var storedExp int64
		require.NoError(t, st.GormDB().Raw(`SELECT COALESCE(result, ''), status, expires_at FROM action_proposals WHERE id = ?`, pid).Row().Scan(&storedResult, &storedStatus, &storedExp))
		rm := map[string]any{}
		require.NoError(t, json.Unmarshal([]byte(storedResult), &rm))
		assert.Equal(t, "sent", rm["stage"], "stored DB action_proposals.result.stage must converge with read model (T06 handoff item 2)")
		assert.Equal(t, store.ProposalStatusConfirmed, storedStatus)
		assert.Equal(t, origExp, storedExp, "expires_at unchanged by stage convergence")
		assert.Equal(t, opID, rm["operation_id"], "operation_id preserved")

		gotIntent, err := st.ExecutionIntent().Get(intent.ID)
		require.NoError(t, err)
		assert.Equal(t, "ord-after-verify-1", gotIntent.ExchangeOrderID, "exchange order id untouched by read convergence")
	})
}

func t08rcStageOfCard(card ActionProposal) string {
	raw, err := json.Marshal(card)
	if err != nil {
		return ""
	}
	m := map[string]any{}
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	r, _ := m["result"].(map[string]any)
	s, _ := r["stage"].(string)
	return s
}
