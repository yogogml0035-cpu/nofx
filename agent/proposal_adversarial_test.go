package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/harness"
	"nofx/store"
)

func TestFailedProposalIdempotentResultMasksStoredError(t *testing.T) {
	env := newProposalTestEnv(t)
	st := env.store
	ctx := context.Background()
	now := time.Now().UTC().UnixMilli()

	rawResult, err := json.Marshal(map[string]any{
		"operation_id": "op_legacy", "stage": "failed", "processed_at": now,
		"payload": map[string]any{
			"error": "action proposal execution failed: ACCOUNT_BUSY: account is busy: held by trader user-b-secret-trader-id",
		},
	})
	require.NoError(t, err)
	require.NoError(t, st.ActionProposal().Create(ctx, &store.ActionProposal{
		ID: "prop_legacy_failed_leak", UserID: "user-a", Channel: store.AgentTaskChannelWeb,
		ObjectType: "trader", ObjectID: "trader-x", ActionKind: ProposalActionTraderStart,
		TargetName: "短线", Status: store.ProposalStatusFailed,
		Result: string(rawResult), ExpiresAt: now + 300000, CreatedAt: now, UpdatedAt: now,
	}))

	res, err := env.agent.ConfirmProposal(ctx, "user-a", "prop_legacy_failed_leak", ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, ProposalStatusFailed, res.Status)
	encoded, _ := json.Marshal(res.Result)
	assert.NotContains(t, string(encoded), "user-b-secret-trader-id", "legacy raw internal trader ID must never be returned in result payload")
	assert.NotContains(t, string(encoded), "held by trader", "raw error chain must not leak in idempotent result")
	assert.Contains(t, fmt.Sprint(res.Result["error"]), "占用")
}

func TestRuntimeFailureErrorPrecedenceOverWrappedStale(t *testing.T) {
	rf := &proposalRuntimeFailure{
		Code: "PROPOSAL_EXECUTION_FAILED", HTTPStatus: 500,
		msg:   "友好运行失败原因",
		cause: fmt.Errorf("%w: run batch changed", ErrProposalStale),
	}
	assert.True(t, errors.Is(rf, store.ErrProposalExecution))
	assert.False(t, errors.Is(rf, ErrProposalStale), "terminal failed error must not match pre-check stale sentinel via cause")

	rec := httptest.NewRecorder()
	writeProposalError(rec, rf)
	assert.Equal(t, 500, rec.Code, "body: %s", rec.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "PROPOSAL_EXECUTION_FAILED", body["code"])
	assert.IsType(t, map[string]any{}, body["params"])
	assert.NotContains(t, body, "error")
	assert.Equal(t, "友好运行失败原因", rf.Error())
}

func TestStoreConfirmFailurePreservesRefreshScopes(t *testing.T) {
	env := newProposalTestEnv(t)
	st := env.store
	ctx := context.Background()
	now := time.Now().UTC()

	opts, _ := json.Marshal([]map[string]string{{"key": "confirm"}, {"key": "cancel"}})
	row := &store.ActionProposal{
		ID: "prop_db_fail_scopes", UserID: "user-a", Channel: store.AgentTaskChannelWeb,
		ObjectType: "strategy", ObjectID: "strat-a1", ActionKind: ProposalActionStrategyUpdate,
		TargetName: "动量策略", Options: string(opts), ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
	}
	require.NoError(t, st.ActionProposal().Create(ctx, row))

	_, _, err := st.ActionProposal().Confirm(ctx, "user-a", row.ID, "confirm", now,
		nil,
		func(tx *gorm.DB, p *store.ActionProposal, option string) (store.ProposalResult, error) {
			return store.ProposalResult{
				OperationID:   "op_keep_scope",
				RefreshScopes: []string{"strategies", "workspace_summary"},
			}, errors.New("simulated internal SQL failure")
		})
	require.Error(t, err)

	got, getErr := st.ActionProposal().GetForUser(ctx, "user-a", row.ID)
	require.NoError(t, getErr)
	assert.Equal(t, store.ProposalStatusFailed, got.Status)
	decoded, decErr := got.DecodeResult()
	require.NoError(t, decErr)
	assert.Equal(t, []string{"strategies", "workspace_summary"}, decoded.RefreshScopes)
	assert.Equal(t, "op_keep_scope", decoded.OperationID)
}

func TestSessionPropagatesProposalQueryError(t *testing.T) {
	env := newProposalTestEnv(t)
	// Avoid background runner so Session runs synchronously.
	ts := &TaskService{agent: env.agent, tasks: env.store.AgentTask(), log: slog.Default()}
	// Drop action_proposals table so agent_tasks ExpireOverdue succeeds while
	// proposal listing fails at SQL level.
	require.NoError(t, env.store.GormDB().Migrator().DropTable(&store.ActionProposal{}))

	_, err := ts.Session(context.Background(), "user-a")
	require.Error(t, err, "proposal query failure must surface as session error, not HTTP 200 empty lists")
}

func TestAssistantProposalContextRescansAfterTruncation(t *testing.T) {
	env := newProposalTestEnv(t)
	st := env.store
	ctx := context.Background()
	now := time.Now().UTC().UnixMilli()

	// Title is not pre-truncated. 65 consecutive hex chars do NOT match the
	// 64-hex regex before truncation, but slicing title to 120 runes leaves
	// exactly 64 'a's preceded by '-' and followed by " — " in the line.
	craftedTitle := strings.Repeat("g", 55) + "-" + strings.Repeat("a", 65)
	crafted := strings.Repeat("g", 175) + "-" + strings.Repeat("a", 65) + ".lock"
	rawResult, err := json.Marshal(map[string]any{
		"stage": "failed", "processed_at": now,
		"payload": map[string]any{"error": crafted, "error_user_safe": true},
	})
	require.NoError(t, err)
	require.NoError(t, st.ActionProposal().Create(ctx, &store.ActionProposal{
		ID: "prop_ctx_65hex", UserID: "user-a", Channel: store.AgentTaskChannelWeb,
		ObjectType: "trader", ObjectID: "trader-h", ActionKind: ProposalActionTraderStart,
		TargetName: craftedTitle, Status: store.ProposalStatusFailed,
		Result: string(rawResult), ExpiresAt: now + 300000, CreatedAt: now, UpdatedAt: now,
	}))

	req, err := env.agent.BuildAssistantAcceptRequest(store.AgentTask{
		ID: "task-hex-cut", UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: 0,
		RequestDigest: "digest-hex-cut", ModelID: "model-user-a",
		InputJSON:  `{"message":"为啥报错了","lang":"zh"}`,
		DeadlineAt: time.Now().Add(5 * time.Minute),
	})
	require.NoError(t, err)
	assert.False(t, harness.ScanCredentials(string(req.Input)).Detected,
		"final serialized Accept input must pass credential scan even after truncation cuts 65-hex to 64")
}
