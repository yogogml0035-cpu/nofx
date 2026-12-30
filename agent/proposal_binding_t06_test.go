package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/mcp"
	"nofx/store"
)

func generationPtr(v int64) *int64 { return &v }

func t06ProposalCard(actionKind string) ActionProposal {
	return ActionProposal{
		ActionKind: actionKind, Title: "t06 binding", Summary: "t06 binding",
		Options: defaultConfirmCancelOptions("zh", "primary"),
	}
}

func TestT06ProposalMetaExplicitSessionGeneration(t *testing.T) {
	env := newProposalTestEnv(t)
	a := env.agent
	ctx := context.Background()
	uid := "user-a"

	countRows := func() int64 {
		var n int64
		require.NoError(t, env.store.GormDB().Model(&store.ActionProposal{}).Where("user_id = ?", uid).Count(&n).Error)
		return n
	}

	before := countRows()
	_, err := a.ensureProposals().Create(ctx, uid, proposalMeta{
		SessionGeneration: nil, ObjectType: "strategy", ObjectID: "strat-a1", ArgsJSON: `{}`, Lang: "zh",
	}, t06ProposalCard(ProposalActionStrategyUpdate))
	require.Error(t, err, "proposalMeta with nil SessionGeneration must be rejected")
	assert.Equal(t, before, countRows(), "nil SessionGeneration must insert zero rows")

	_, err = env.store.AgentTask().ClearSession(ctx, uid, store.AgentTaskChannelWeb, 0)
	require.NoError(t, err)

	_, err = a.ensureProposals().Create(ctx, uid, proposalMeta{
		SessionGeneration: generationPtr(0), ObjectType: "strategy", ObjectID: "strat-a1", ArgsJSON: `{}`, Lang: "zh",
	}, t06ProposalCard(ProposalActionStrategyUpdate))
	assert.Error(t, err, "explicit generation 0 on a generation-1 session must be rejected, not rebound to gen 1")
	assert.Equal(t, before, countRows(), "rejected late gen-0 create must write zero rows")

	okCard, err := a.ensureProposals().Create(ctx, uid, proposalMeta{
		SessionGeneration: generationPtr(1), ObjectType: "strategy", ObjectID: "strat-a1", ArgsJSON: `{}`, Lang: "zh",
	}, t06ProposalCard(ProposalActionStrategyUpdate))
	require.NoError(t, err)
	assert.Equal(t, int64(1), okCard.SessionGeneration)
	assert.Equal(t, before+1, countRows())

	_, pendingGen0 := a.ensureProposals().LatestPendingForUser(ctx, uid, store.AgentTaskChannelWeb, 0)
	assert.False(t, pendingGen0, "LatestPendingForUser(0) must query generation 0 literally, not current generation 1")
	_, pendingGen1 := a.ensureProposals().LatestPendingForUser(ctx, uid, store.AgentTaskChannelWeb, 1)
	assert.True(t, pendingGen1)
}

func TestT06HarnessToolCallbackBindsExplicitTaskAndGeneration(t *testing.T) {
	env := newProposalTestEnv(t)
	a := env.agent
	ctx := context.Background()
	tasks := env.store.AgentTask()

	_, created, err := tasks.CreateTask(ctx, store.CreateAgentTaskRequest{
		ID: "task-bind-web-1", UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-bind-1", RequestDigest: "digest-bind-1", Role: store.AgentTaskRoleAssistant,
		ModelID: "model-user-a", InputJSON: `{"message":"创建一个策略","lang":"zh","model_id":"model-user-a"}`,
		Deadline: time.Now().Add(store.AgentTaskTimeout).UTC(),
	})
	require.NoError(t, err)
	require.True(t, created)
	_, err = tasks.MarkRunning(ctx, "task-bind-web-1")
	require.NoError(t, err)

	res, err := a.ExecuteHarnessAssistantTool(ctx, harness.ToolRequest{
		TaskID: "task-bind-web-1", Attempt: 1, CallID: "call-bind-1",
		Name:   "manage_strategy",
		Params: json.RawMessage(`{"action":"create","name":"Harness Bound Strategy"}`),
	})
	require.NoError(t, err)
	t.Logf("tool payload: %s", string(res.Payload))
	assert.Contains(t, string(res.Payload), `"proposal_id"`, "tool must draft a pending card: %s", string(res.Payload))

	var rows []store.ActionProposal
	require.NoError(t, env.store.GormDB().Where("user_id = ? AND action_kind = ?", "user-a", ProposalActionStrategyCreate).Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.Equal(t, "task-bind-web-1", rows[0].TaskID, "proposal must persist the callback's explicit task_id")
	assert.Equal(t, int64(0), rows[0].SessionGeneration, "proposal must persist the callback's explicit session generation 0")
	assert.Contains(t, string(res.Payload), `"task_id":"task-bind-web-1"`)
}

func TestT06MidFlightCallbackBoundToGen0RejectedAfterClear(t *testing.T) {
	env := newProposalTestEnv(t)
	a := env.agent
	ctx := context.Background()
	tasks := env.store.AgentTask()

	_, _, err := tasks.CreateTask(ctx, store.CreateAgentTaskRequest{
		ID: "task-midflight-0", UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-midflight", RequestDigest: "digest-midflight", Role: store.AgentTaskRoleAssistant,
		ModelID: "model-user-a", InputJSON: `{"message":"创建策略","lang":"zh","model_id":"model-user-a"}`,
		Deadline: time.Now().Add(store.AgentTaskTimeout).UTC(),
	})
	require.NoError(t, err)

	var before int64
	require.NoError(t, env.store.GormDB().Model(&store.ActionProposal{}).Where("user_id = ?", "user-a").Count(&before).Error)

	callCtx := WithProposalTaskBinding(ctx, "task-midflight-0", 0)
	callCtx = WithProposalChannel(callCtx, store.AgentTaskChannelWeb)
	callCtx = WithSessionPolicy(callCtx, SessionPolicy{Authenticated: true, CanExecuteTrade: true})

	_, err = tasks.ClearSession(ctx, "user-a", store.AgentTaskChannelWeb, 0)
	require.NoError(t, err)

	raw := a.handleToolCall(callCtx, "user-a", SessionUserIDFromKey("user-a"), "zh",
		mcp.ToolCall{ID: "call-late-0", Function: mcp.ToolCallFunction{
			Name: "manage_strategy", Arguments: `{"action":"create","name":"Late Ghost Strategy T06"}`,
		}})
	t.Logf("late callback tool result: %s", raw)
	assert.Contains(t, raw, `"error"`, "late gen-0 callback must fail instead of producing a pending card: %s", raw)
	assert.NotContains(t, raw, `"status":"pending_confirmation"`)

	var after int64
	require.NoError(t, env.store.GormDB().Model(&store.ActionProposal{}).Where("user_id = ?", "user-a").Count(&after).Error)
	assert.Equal(t, before, after, "late gen-0 tool callback must leave zero proposal rows in DB")
}

// Simulates a proposal transitioning pending -> failed between ConfirmProposal's
// outer pre-read and the store lock: the lock-internal switch must return
// idempotent failed (already=true) rather than ErrProposalAlreadyResolved.
func TestT06LockInternalFailedTransitionReturnsIdempotentResult(t *testing.T) {
	env := newProposalTestEnv(t)
	a := env.agent
	ctx := context.Background()
	card := t06CreateCloseProposalForBinding(t, a)

	origHook := proposalBeforeConfirmTxHook
	t.Cleanup(func() { proposalBeforeConfirmTxHook = origHook })
	fired := false
	proposalBeforeConfirmTxHook = func() {
		if fired {
			return
		}
		fired = true
		require.NoError(t, env.store.GormDB().Model(&store.ActionProposal{}).
			Where("id = ? AND status = ?", card.ProposalID, store.ProposalStatusPending).
			Update("status", store.ProposalStatusFailed).Error)
	}
	res, err := a.ConfirmProposal(ctx, "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err, "lock-internal failed transition must be idempotent, got %v", err)
	require.NotNil(t, res)
	assert.Equal(t, ProposalStatusFailed, res.Status)
	assert.True(t, res.AlreadyProcessed)
	assert.True(t, fired)
}

func t06CreateCloseProposalForBinding(t *testing.T, a *Agent) ActionProposal {
	t.Helper()
	gen, err := a.store.AgentTask().CurrentGeneration(context.Background(), "user-a", store.AgentTaskChannelWeb)
	require.NoError(t, err)
	card, err := a.ensureProposals().Create(context.Background(), "user-a", proposalMeta{
		SessionGeneration: generationPtr(gen), ObjectType: "trade", ArgsJSON: `{"action":"open_long"}`, Lang: "zh",
	}, t06ProposalCard(ProposalActionTradeExecute))
	require.NoError(t, err)
	return card
}
