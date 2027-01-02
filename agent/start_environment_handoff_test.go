package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/accountlock"
	"nofx/harness"
	"nofx/store"
	"nofx/trader/gate/gatefake"
)

const (
	handoffTestAPIKey   = "key-handoff-test-1"
	handoffTestExchange = "ex-handoff-test"
	handoffTestTrader   = "trader-handoff-test"
)

type startHandoffFixture struct {
	env        *proposalTestEnv
	volDir     string
	accountKey string
	taskSvc    *TaskService
	taskID     string
}

func newStartHandoffFixture(t *testing.T, bindKeyInDB bool) *startHandoffFixture {
	t.Helper()
	env := newProposalTestEnv(t)
	fake := gatefake.New()
	t.Cleanup(fake.Close)
	fake.SetAccount(handoffTestAPIKey, 880077)
	t.Setenv("GATE_API_BASE_PATH", fake.URL)

	u, err := url.Parse(fake.URL)
	require.NoError(t, err)
	accountKey := store.DeriveAccountKey("gate", u.Host, "880077")
	require.NotEmpty(t, accountKey)

	dbKey := ""
	if bindKeyInDB {
		dbKey = accountKey
	}
	require.NoError(t, env.store.GormDB().Create(&store.Exchange{
		ID: handoffTestExchange, UserID: "user-a", Name: "Gate Handoff", Type: "cex",
		ExchangeType: "gate", Enabled: true, APIKey: handoffTestAPIKey,
		SecretKey: "0123456789abcdef0123456789abcdef", AccountKey: dbKey,
	}).Error)
	require.NoError(t, env.store.Trader().Create(&store.Trader{
		ID: handoffTestTrader, UserID: "user-a", Name: "Handoff Stopped",
		AIModelID: "model-user-a", ExchangeID: handoffTestExchange, StrategyID: "strat-a1",
		InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
	}))

	volDir := filepath.Join(t.TempDir(), "exec")
	// Deliberately do not pre-register peer-b so precheck must not write deployments/peer-b.json.
	require.NoError(t, accountlock.InitVolume(volDir, "vol-test", "owner-a", "owner-c"))
	t.Setenv("NOFX_EXECUTION_VOLUME", volDir)
	t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")

	taskSvc := NewTaskService(env.agent, slog.Default())
	taskSvc.runner.Stop()
	res, err := taskSvc.Create(context.Background(), "user-a", CreateTaskRequest{
		RequestID: fmt.Sprintf("req-ho-%d", time.Now().UnixNano()), Message: "帮我启动交易员", Lang: "zh",
		ModelID: "model-user-a", SessionVersion: 0,
	})
	require.NoError(t, err)
	require.True(t, res.Created)
	_, err = taskSvc.Tasks().MarkRunning(context.Background(), res.Task.ID)
	require.NoError(t, err)

	return &startHandoffFixture{env: env, volDir: volDir, accountKey: accountKey, taskSvc: taskSvc, taskID: res.Task.ID}
}

func (f *startHandoffFixture) execStartTool(t *testing.T, callID string) map[string]any {
	t.Helper()
	toolRes, err := f.env.agent.ExecuteHarnessAssistantTool(context.Background(), harness.ToolRequest{
		TaskID: f.taskID, Attempt: 1, CallID: callID, Name: "manage_trader",
		Params: json.RawMessage(`{"action":"start","trader_id":"` + handoffTestTrader + `"}`),
	})
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(toolRes.Payload, &m), "payload: %s", string(toolRes.Payload))
	return m
}

func (f *startHandoffFixture) assertNoProposalSideEffects(t *testing.T, callID string) {
	t.Helper()
	var count int64
	require.NoError(t, f.env.store.GormDB().Model(&store.ActionProposal{}).
		Where("object_id = ?", handoffTestTrader).Count(&count).Error)
	assert.Zero(t, count, "blocked start must not persist any proposal row")

	events, err := f.taskSvc.Tasks().ListTaskEvents(context.Background(), "user-a", store.AgentTaskChannelWeb, f.taskID, 0, 100)
	require.NoError(t, err)
	for _, ev := range events {
		assert.NotEqual(t, StreamEventActionProposal, ev.Type, "blocked start must not emit action_proposal event (call %s)", callID)
	}

	row, err := f.env.store.Trader().GetByID(handoffTestTrader)
	require.NoError(t, err)
	assert.False(t, row.IsRunning)
	assert.NotEqual(t, store.TraderDesiredRunning, row.DesiredState)

	_, statErr := os.Stat(filepath.Join(f.volDir, accountlock.DeploymentsDir, "peer-b.json"))
	assert.True(t, os.IsNotExist(statErr), "read-only precheck must not create deployments/peer-b.json")
}

func TestExecuteHarnessAssistantToolStartEnvironmentHandoffPrecheck(t *testing.T) {
	t.Run("S2 non-owner build refused and model-visible payload names owner", func(t *testing.T) {
		f := newStartHandoffFixture(t, true)
		require.NoError(t, accountlock.RecordOwner(f.volDir, accountlock.Owner{
			AccountKey: f.accountKey, DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))

		m := f.execStartTool(t, "call-s2-1")
		assert.Equal(t, "ACCOUNT_HANDOFF_REQUIRED", m["code"], "tool payload: %v", m)
		assert.NotContains(t, m, "pending_confirmation")
		assert.NotEqual(t, "pending_confirmation", m["status"])
		msg, _ := m["error"].(string)
		assert.Contains(t, msg, "owner-a")
		assert.Contains(t, msg, "未启动")
		assert.Less(t, len([]rune(msg)), 240)
		f.assertNoProposalSideEffects(t, "call-s2-1")

		// Raw build-card tool result carries structured blocked/owner_deployment fields.
		raw, cards := callWriteTool(t, f.env.agent, "user-a", 101, "zh", "manage_trader",
			`{"action":"start","trader_id":"`+handoffTestTrader+`"}`)
		assert.Empty(t, cards)
		var rawMap map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &rawMap))
		assert.Equal(t, true, rawMap["blocked"], "raw tool result: %s", raw)
		assert.Equal(t, "owner-a", rawMap["owner_deployment"])
	})

	t.Run("S3 released handoff to owner-c refused with owner-c in error", func(t *testing.T) {
		f := newStartHandoffFixture(t, true)
		require.NoError(t, accountlock.RecordOwner(f.volDir, accountlock.Owner{
			AccountKey: f.accountKey, DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))
		require.NoError(t, accountlock.Handoff(f.volDir, f.accountKey, "owner-a", "owner-c", "ho-s3", "test"))

		m := f.execStartTool(t, "call-s3-1")
		assert.Equal(t, "ACCOUNT_HANDOFF_REQUIRED", m["code"], "tool payload: %v", m)
		msg, _ := m["error"].(string)
		assert.Contains(t, msg, "owner-c")
		assert.NotContains(t, msg, "owner-a")
		f.assertNoProposalSideEffects(t, "call-s3-1")
	})

	t.Run("S4 unavailable volume and empty deployment ID return lock unavailable code", func(t *testing.T) {
		f := newStartHandoffFixture(t, true)
		require.NoError(t, accountlock.RecordOwner(f.volDir, accountlock.Owner{
			AccountKey: f.accountKey, DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))
		t.Setenv("NOFX_EXECUTION_VOLUME", t.TempDir())
		m1 := f.execStartTool(t, "call-s4-1")
		assert.Equal(t, "ACCOUNT_LOCK_UNAVAILABLE", m1["code"], "tool payload: %v", m1)
		f.assertNoProposalSideEffects(t, "call-s4-1")

		t.Setenv("NOFX_EXECUTION_VOLUME", f.volDir)
		t.Setenv("NOFX_DEPLOYMENT_ID", "")
		m2 := f.execStartTool(t, "call-s4-2")
		assert.Equal(t, "ACCOUNT_LOCK_UNAVAILABLE", m2["code"], "tool payload: %v", m2)
		raw, cards := callWriteTool(t, f.env.agent, "user-a", 101, "zh", "manage_trader",
			`{"action":"start","trader_id":"`+handoffTestTrader+`"}`)
		assert.Empty(t, cards)
		var rawMap map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &rawMap))
		assert.Equal(t, "ACCOUNT_LOCK_UNAVAILABLE", rawMap["code"])
		_, hasOwner := rawMap["owner_deployment"]
		assert.False(t, hasOwner, "lock unavailable must not carry owner_deployment: %s", raw)
	})

	t.Run("S5 explicit handoff to peer-b allows normal card creation without starting", func(t *testing.T) {
		f := newStartHandoffFixture(t, true)
		require.NoError(t, accountlock.RecordOwner(f.volDir, accountlock.Owner{
			AccountKey: f.accountKey, DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))
		require.NoError(t, accountlock.Handoff(f.volDir, f.accountKey, "owner-a", "peer-b", "ho-s5", "test"))

		m := f.execStartTool(t, "call-s5-1")
		assert.Equal(t, "pending_confirmation", m["status"], "expected normal card after handoff, got: %v", m)

		events, err := f.taskSvc.Tasks().ListTaskEvents(context.Background(), "user-a", store.AgentTaskChannelWeb, f.taskID, 0, 100)
		require.NoError(t, err)
		proposalEvents := 0
		for _, ev := range events {
			if ev.Type == StreamEventActionProposal {
				proposalEvents++
			}
		}
		assert.Equal(t, 1, proposalEvents, "expected exactly one action_proposal event")

		row, err := f.env.store.Trader().GetByID(handoffTestTrader)
		require.NoError(t, err)
		assert.False(t, row.IsRunning, "card creation must not start trader before user confirms")

		var pendingCount int64
		require.NoError(t, f.env.store.GormDB().Model(&store.ActionProposal{}).
			Where("object_id = ? AND status = ?", handoffTestTrader, store.ProposalStatusPending).Count(&pendingCount).Error)
		assert.Equal(t, int64(1), pendingCount, "exactly one pending proposal row expected in DB")
	})
}

func TestProposeTraderStartOwnerLabelPreservation(t *testing.T) {
	t.Run("non-ASCII owner deployment name preserved verbatim in owner_deployment and message", func(t *testing.T) {
		f := newStartHandoffFixture(t, true)
		require.NoError(t, accountlock.RecordOwner(f.volDir, accountlock.Owner{
			AccountKey: f.accountKey, DeploymentID: "主环境-上海", State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))
		raw, cards := callWriteTool(t, f.env.agent, "user-a", 101, "zh", "manage_trader",
			`{"action":"start","trader_id":"`+handoffTestTrader+`"}`)
		assert.Empty(t, cards)
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &m))
		assert.Equal(t, "主环境-上海", m["owner_deployment"], "raw: %s", raw)
		msg, _ := m["error"].(string)
		assert.Contains(t, msg, "主环境-上海")
		assert.Contains(t, msg, "明确说明归属环境名称")
		assert.False(t, harness.ScanToolResultJSON(raw).Detected, "raw result must pass credential scanner: %s", raw)
	})

	t.Run("long owner deployment field keeps full value while message stays under 240 runes", func(t *testing.T) {
		f := newStartHandoffFixture(t, true)
		longOwner := strings.Repeat("z", 80)
		require.NoError(t, accountlock.RecordOwner(f.volDir, accountlock.Owner{
			AccountKey: f.accountKey, DeploymentID: longOwner, State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))
		raw, cards := callWriteTool(t, f.env.agent, "user-a", 101, "zh", "manage_trader",
			`{"action":"start","trader_id":"`+handoffTestTrader+`"}`)
		assert.Empty(t, cards)
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &m))
		assert.Equal(t, longOwner, m["owner_deployment"], "owner_deployment field must carry full exact value")
		msg, _ := m["error"].(string)
		assert.Less(t, len([]rune(msg)), 240)
	})

	t.Run("credential-shaped owner deployment ids fall back safely without tripping scanner", func(t *testing.T) {
		for _, owner := range []string{
			strings.Repeat("a", 64),
			"sk-" + "ABCDEFGHIJ1234567890",
		} {
			f := newStartHandoffFixture(t, true)
			require.NoError(t, accountlock.RecordOwner(f.volDir, accountlock.Owner{
				AccountKey: f.accountKey, DeploymentID: owner, State: accountlock.OwnerAssigned,
				GrantedAt: time.Now().UTC().Format(time.RFC3339),
			}))
			raw, cards := callWriteTool(t, f.env.agent, "user-a", 101, "zh", "manage_trader",
				`{"action":"start","trader_id":"`+handoffTestTrader+`"}`)
			assert.Empty(t, cards)
			assert.False(t, harness.ScanToolResultJSON(raw).Detected, "credential-shaped owner must not trip scanner: %s", raw)
			var m map[string]any
			require.NoError(t, json.Unmarshal([]byte(raw), &m))
			assert.Equal(t, true, m["blocked"])
			assert.Equal(t, "ACCOUNT_HANDOFF_REQUIRED", m["code"])
			msg, _ := m["error"].(string)
			assert.Contains(t, msg, "未启动")
			assert.NotContains(t, msg, "tool request rejected")
			_, hasOwner := m["owner_deployment"]
			assert.False(t, hasOwner, "fallback must omit credential-shaped owner_deployment: %s", raw)
		}
	})

	t.Run("oversized owner deployment label is bounded under agentic tool byte budget", func(t *testing.T) {
		f := newStartHandoffFixture(t, true)
		hugeOwner := strings.Repeat("z", 20000)
		require.NoError(t, accountlock.RecordOwner(f.volDir, accountlock.Owner{
			AccountKey: f.accountKey, DeploymentID: hugeOwner, State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))
		raw, cards := callWriteTool(t, f.env.agent, "user-a", 101, "zh", "manage_trader",
			`{"action":"start","trader_id":"`+handoffTestTrader+`"}`)
		assert.Empty(t, cards)
		assert.Less(t, len(raw), 12288, "raw result must stay under agenticMaxToolBytes")
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &m))
		assert.Equal(t, "ACCOUNT_HANDOFF_REQUIRED", m["code"])
		assert.Equal(t, true, m["blocked"])
		msg, _ := m["error"].(string)
		assert.Contains(t, msg, "未启动")
		field, ok := m["owner_deployment"].(string)
		require.True(t, ok, "non-credential oversized label should keep a bounded owner_deployment: %s", raw)
		assert.Len(t, []rune(field), 128)
	})
}

func TestConfirmTraderStartAfterOwnershipReassignedUsesDomainFailedTerminal(t *testing.T) {
	t.Run("card built while assigned to self then owner changes to owner-a", func(t *testing.T) {
		f := newStartHandoffFixture(t, true)
		require.NoError(t, accountlock.RecordOwner(f.volDir, accountlock.Owner{
			AccountKey: f.accountKey, DeploymentID: "peer-b", State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))

		raw, cards := callWriteTool(t, f.env.agent, "user-a", 101, "zh", "manage_trader",
			`{"action":"start","trader_id":"`+handoffTestTrader+`"}`)
		require.Len(t, cards, 1, "card should be created while assigned to self, raw: %s", raw)
		cardID := cards[0].ProposalID

		require.NoError(t, accountlock.RecordOwner(f.volDir, accountlock.Owner{
			AccountKey: f.accountKey, DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))
		assertConfirmFailsWithHandoffTerminal(t, f.env, cardID)
	})

	t.Run("card built with empty AccountKey then backfilled and owned by owner-a", func(t *testing.T) {
		f := newStartHandoffFixture(t, false)
		raw, cards := callWriteTool(t, f.env.agent, "user-a", 101, "zh", "manage_trader",
			`{"action":"start","trader_id":"`+handoffTestTrader+`"}`)
		require.Len(t, cards, 1, "card with unbound AccountKey should build on baseline, raw: %s", raw)
		cardID := cards[0].ProposalID

		// Simulate SWR read-only start-context backfilling AccountKey in DB.
		require.NoError(t, f.env.store.Exchange().SetAccountKey("user-a", handoffTestExchange, f.accountKey, time.Now().UTC()))
		require.NoError(t, accountlock.RecordOwner(f.volDir, accountlock.Owner{
			AccountKey: f.accountKey, DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
			GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))
		assertConfirmFailsWithHandoffTerminal(t, f.env, cardID)
	})
}

func TestTraderStartEnvironmentBlockMessageBudget(t *testing.T) {
	volDir := t.TempDir()
	require.NoError(t, accountlock.InitVolume(volDir, "vol-budget"))
	t.Setenv("NOFX_EXECUTION_VOLUME", volDir)
	longOwner := strings.Repeat("z", 100)
	require.NoError(t, accountlock.RecordOwner(volDir, accountlock.Owner{
		AccountKey: "acct-budget", DeploymentID: longOwner, State: accountlock.OwnerAssigned,
	}))
	t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")

	for _, lang := range []string{"zh", "en"} {
		raw := traderStartEnvironmentBlock("acct-budget", lang)
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &m))
		msg, _ := m["error"].(string)
		assert.Less(t, len([]rune(msg)), 240, "lang=%s error must fit Harness 240-rune budget: %s", lang, msg)
		assert.False(t, harness.ScanToolResultJSON(raw).Detected, "lang=%s raw must pass credential scanner: %s", lang, raw)
		if lang == "en" {
			assert.Contains(t, msg, "Tell the user this environment name")
		}
	}

	// Lock-unavailable branch also stays within budget and passes credential scan.
	t.Setenv("NOFX_EXECUTION_VOLUME", t.TempDir())
	lockRaw := traderStartEnvironmentBlock("acct-budget", "en")
	assert.False(t, harness.ScanToolResultJSON(lockRaw).Detected)
	var lockMap map[string]any
	require.NoError(t, json.Unmarshal([]byte(lockRaw), &lockMap))
	assert.Equal(t, "ACCOUNT_LOCK_UNAVAILABLE", lockMap["code"])
	assert.Less(t, len([]rune(lockMap["error"].(string))), 240)
}

func assertConfirmFailsWithHandoffTerminal(t *testing.T, env *proposalTestEnv, cardID string) {
	t.Helper()
	_, confirmErr := env.agent.ConfirmProposal(context.Background(), "user-a", cardID, ProposalOptionConfirm, "", "zh")
	require.Error(t, confirmErr)

	rec := httptest.NewRecorder()
	writeProposalError(rec, confirmErr)
	assert.Equal(t, http.StatusConflict, rec.Code, "must be domain 409, not 400 validation error, body: %s", rec.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "ACCOUNT_HANDOFF_REQUIRED", body["code"])
	cardBody, ok := body["proposal"].(map[string]any)
	require.True(t, ok, "response must attach failed proposal: %s", rec.Body.String())
	assert.Equal(t, "failed", cardBody["status"])

	row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", cardID)
	require.NoError(t, err)
	assert.Equal(t, store.ProposalStatusFailed, row.Status)
	decoded, err := row.DecodeResult()
	require.NoError(t, err)
	require.NotNil(t, decoded)
	assert.NotEmpty(t, decoded.RefreshScopes)

	traderRow, err := env.store.Trader().GetByID(handoffTestTrader)
	require.NoError(t, err)
	assert.False(t, traderRow.IsRunning)
	assert.NotEqual(t, store.TraderDesiredRunning, traderRow.DesiredState)

	beforeRetry, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", cardID)
	require.NoError(t, err)
	res2, retryErr := env.agent.ConfirmProposal(context.Background(), "user-a", cardID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, retryErr)
	require.NotNil(t, res2)
	assert.True(t, res2.AlreadyProcessed)
	assert.Equal(t, ProposalStatusFailed, res2.Status)
	afterRetry, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", cardID)
	require.NoError(t, err)
	assert.Equal(t, beforeRetry.Result, afterRetry.Result, "idempotent retry must not rewrite frozen result")
}
