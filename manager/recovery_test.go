package manager

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/accountlock"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/gate"
	"nofx/trader/types"
)

func TestRecoverySequenceFixedOrderEnforced(t *testing.T) {
	seq := NewRecoverySequence()
	assert.ErrorIs(t, seq.Advance(store.RecoveryPhaseIdentityVerified), store.ErrRecoveryOrderViolation)
	for _, phase := range OrderedRecoveryPhases() {
		require.NoError(t, seq.Advance(phase))
	}
	assert.ErrorIs(t, seq.Advance(store.RecoveryPhaseReconciled), store.ErrRecoveryOrderViolation)
}

func TestRecoveryPersistsFixedOrderAndOriginalStrategySnapshot(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-a", 58000903, "gate")
	env.addTrader("trader-a", ex.ID, true)

	// Save a newer pending strategy version v2 WITHOUT adopting it.
	row, err := env.st.Strategy().Get(authorityUser, authorityStrategy)
	require.NoError(t, err)
	cfg, err := store.ParseStrategyConfigV2([]byte(row.Config))
	require.NoError(t, err)
	cfg.CoinSource.StaticCoins = []string{"ETHUSDT"}
	rawV2, err := json.Marshal(cfg)
	require.NoError(t, err)
	row.Description = "pending v2"
	row.Config = string(rawV2)
	require.NoError(t, env.st.Strategy().Update(row))

	tm := newStoppedOnCleanupManager(t)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	waitAuthorityRunning(t, tm, "trader-a")

	inst, err := tm.GetTrader("trader-a")
	require.NoError(t, err)
	assert.Equal(t, int64(1), inst.AdoptedStrategy().Version, "recovery must keep original running version v1, never pending v2")

	state, err := env.st.Recovery().GetState("trader-a")
	require.NoError(t, err)
	require.NotNil(t, state)
	assert.Equal(t, store.RecoveryPhaseReady, state.Phase)
	assert.Equal(t, 6, state.PhaseOrder)
	assert.Equal(t, int64(1), state.RunStrategyVersion)
}

func TestRecoveryIdentityUnverifiableAndChanged(t *testing.T) {
	t.Run("unverifiable identity restricts without granting authority or altering history", func(t *testing.T) {
		env := newAuthorityEnv(t)
		ex := env.addExchange("key-bad", 0, "gate") // not registered -> 401
		env.addTrader("trader-unv", ex.ID, true)
		require.NoError(t, env.st.Order().CreateOrder(&store.TraderOrder{
			TraderID: "trader-unv", ExchangeID: ex.ID, ExchangeType: "gate",
			ExchangeOrderID: "hist-ord-1", Symbol: "BTCUSDT", Side: "BUY", Type: "MARKET", Status: "FILLED", Quantity: 1,
		}))

		tm := newStoppedOnCleanupManager(t)
		require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
		assertNotRunning(t, tm, "trader-unv")

		state, err := env.st.Recovery().GetState("trader-unv")
		require.NoError(t, err)
		require.NotNil(t, state)
		assert.Equal(t, store.RecoveryPhaseRestricted, state.Phase)
		assert.Equal(t, ExecutionIdentityUnverified, state.Reason)

		var kept store.TraderOrder
		require.NoError(t, env.st.GormDB().Where("exchange_order_id = ?", "hist-ord-1").First(&kept).Error)
		assert.Equal(t, "trader-unv", kept.TraderID)
		assert.Equal(t, "FILLED", kept.Status)
		assert.Zero(t, env.fake.WriteCount("key-bad"))
	})

	t.Run("changed identity revokes old account and restricts as new account", func(t *testing.T) {
		env := newAuthorityEnv(t)
		ex := env.addExchange("key-chg", 58000901, "gate")
		oldKey := env.key("58000901")
		require.NoError(t, env.st.Exchange().SetAccountKey(authorityUser, ex.ID, oldKey, time.Now().UTC()))
		env.addTrader("trader-chg", ex.ID, true)
		_, err := env.st.AccountExecution().Grant(oldKey, authorityUser, "trader-chg", true, time.Now().UTC(), 0)
		require.NoError(t, err)
		require.NoError(t, env.st.Order().CreateOrder(&store.TraderOrder{
			TraderID: "trader-chg", ExchangeID: ex.ID, ExchangeType: "gate",
			ExchangeOrderID: "old-hist-1", Symbol: "BTCUSDT", Side: "BUY", Type: "MARKET", Status: "FILLED", Quantity: 1,
		}))

		// Credential now points to another real Gate account UID.
		env.fake.SetAccount("key-chg", 58000999)
		tm := newStoppedOnCleanupManager(t)
		require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
		assertNotRunning(t, tm, "trader-chg")

		oldExec, err := env.st.AccountExecution().Get(oldKey)
		require.NoError(t, err)
		assert.Equal(t, store.AccountExecutionRevoked, oldExec.Status)
		assert.Equal(t, "identity_changed", oldExec.RevokedReason)

		state, err := env.st.Recovery().GetState("trader-chg")
		require.NoError(t, err)
		require.NotNil(t, state)
		assert.Equal(t, store.RecoveryPhaseRestricted, state.Phase)
		assert.Equal(t, RestrictedAccountIdentityChanged, state.Reason)

		var kept store.TraderOrder
		require.NoError(t, env.st.GormDB().Where("exchange_order_id = ?", "old-hist-1").First(&kept).Error)
		assert.Equal(t, "FILLED", kept.Status)
	})
}

func TestRecoveryStoppedTraderWithOpenPositionRestoresKeeperOnly(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-stop", 58000905, "gate")
	env.addTrader("trader-stop", ex.ID, false)
	require.NoError(t, env.st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "trader-stop", ExchangeID: ex.ID, ExchangeType: "gate",
		Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.1, EntryPrice: 50000, Leverage: 3,
		EntryTime: time.Now().UTC().UnixMilli(),
	}))

	tm := newStoppedOnCleanupManager(t)
	var probeCalls int
	tm.SetAdapterFactory(func(ex *store.Exchange, userID string) (trader.Trader, error) {
		probeCalls++
		return gate.NewGateTrader(string(ex.APIKey), string(ex.SecretKey)), nil
	})
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	assertNotRunning(t, tm, "trader-stop")
	assert.Equal(t, 1, probeCalls, "stopped trader with open position must start post-stop protection keeper")

	state, err := env.st.Recovery().GetState("trader-stop")
	require.NoError(t, err)
	require.NotNil(t, state)
	assert.Equal(t, store.RecoveryPhaseStoppedOnly, state.Phase)
}

func TestRecoveryUserStopWinsMidRecovery(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-mid", 58000906, "gate")
	env.addTrader("trader-mid", ex.ID, true)

	tm := newStoppedOnCleanupManager(t)
	stopped := false
	tm.SetRecoveryReconcileHook(func(traderID string) {
		if traderID == "trader-mid" && !stopped {
			stopped = true
			_, stopErr := tm.StopTrader(env.st, authorityUser, "trader-mid", StopRequest{
				OperationID: "mid-stop-op", Reason: store.TraderStopReasonManual,
			})
			require.NoError(t, stopErr)
		}
	})

	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	assert.True(t, stopped)
	assertNotRunning(t, tm, "trader-mid")

	row, err := env.st.Trader().GetByID("trader-mid")
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredStopped, row.DesiredState)
	assert.Equal(t, store.TraderRuntimeStopped, row.RuntimeStatus)

	state, err := env.st.Recovery().GetState("trader-mid")
	require.NoError(t, err)
	require.NotNil(t, state)
	assert.Equal(t, store.RecoveryPhaseStoppedOnly, state.Phase)
	assert.Zero(t, env.fake.WriteCount("key-mid"))
}

func TestRecoveryMultiFlagConflictExplicitResolution(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-cf", 58000907, "gate")
	key := env.key("58000907")
	env.addTrader("trader-c1", ex.ID, true)
	env.addTrader("trader-c2", ex.ID, true)

	tm := newStoppedOnCleanupManager(t)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	assertNotRunning(t, tm, "trader-c1")
	assertNotRunning(t, tm, "trader-c2")
	assert.Zero(t, env.fake.WriteCount("key-cf"))

	conflicts, err := env.st.Recovery().ListOpenConflictsByUser(authorityUser)
	require.NoError(t, err)
	require.Len(t, conflicts, 1)
	assert.Equal(t, store.RecoveryConflictMultipleDesiredRunning, conflicts[0].ConflictKind)
	assert.Equal(t, []string{"trader-c1", "trader-c2"}, conflicts[0].CandidateTraderIDs)

	keepC1 := "trader-c1"
	// Cross-user resolution fails without changing state.
	_, err = tm.ResolveRecoveryConflict(env.st, "other-user", RecoveryResolveRequest{
		AccountKey: key, KeepTraderID: &keepC1, StopTraderIDs: []string{"trader-c2"}, RequestID: "req-x",
	})
	require.ErrorIs(t, err, ErrRecoveryConflictNotFound)

	// Missing extra candidate fails validation without changing state.
	_, err = tm.ResolveRecoveryConflict(env.st, authorityUser, RecoveryResolveRequest{
		AccountKey: key, KeepTraderID: &keepC1, StopTraderIDs: []string{}, RequestID: "req-bad",
	})
	require.Error(t, err)

	// Explicit keep trader-c1 + stop trader-c2 resolves conflict and recovers trader-c1.
	res, err := tm.ResolveRecoveryConflict(env.st, authorityUser, RecoveryResolveRequest{
		AccountKey: key, KeepTraderID: &keepC1, StopTraderIDs: []string{"trader-c2"}, RequestID: "req-keep-1",
	})
	require.NoError(t, err)
	require.NotNil(t, res.KeptTraderID)
	assert.Equal(t, "trader-c1", *res.KeptTraderID)
	assert.Equal(t, []string{"trader-c2"}, res.StoppedTraderIDs)
	waitAuthorityRunning(t, tm, "trader-c1")
	assertNotRunning(t, tm, "trader-c2")

	// Idempotent replay with same request_id returns same result.
	replayed, err := tm.ResolveRecoveryConflict(env.st, authorityUser, RecoveryResolveRequest{
		AccountKey: key, KeepTraderID: &keepC1, StopTraderIDs: []string{"trader-c2"}, RequestID: "req-keep-1",
	})
	require.NoError(t, err)
	assert.Equal(t, res.Status, replayed.Status)
	require.NotNil(t, replayed.KeptTraderID)
	assert.Equal(t, "trader-c1", *replayed.KeptTraderID)
}

func TestWorkspaceSummaryExposesRecoveryFieldsAndMonitorStates(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-ws", 58000908, "gate")
	env.addTrader("ws-stopped", ex.ID, false)
	env.addTrader("ws-open-unknown", ex.ID, false)
	require.NoError(t, env.st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "ws-open-unknown", ExchangeID: ex.ID, ExchangeType: "gate",
		Symbol: "ETHUSDT", Side: "LONG", Quantity: 1, EntryPrice: 3000, Leverage: 2,
		EntryTime: time.Now().UTC().UnixMilli(),
	}))
	_, err := env.st.Recovery().AdvancePhase("ws-open-unknown", authorityUser, env.key("58000908"), 1, store.RecoveryPhaseRestricted, store.RecoveryStatePatch{
		DesiredState:  store.TraderDesiredStopped,
		RuntimeStatus: store.TraderRuntimeRestricted,
		Reason:        "state_check_failed",
		Impact:        "ws-open-unknown:new_risk",
	})
	require.NoError(t, err)

	tm := NewTraderManager()
	summary, err := BuildWorkspaceSummary(env.st, tm, authorityUser)
	require.NoError(t, err)
	byID := map[string]WorkspaceTraderSummary{}
	for _, tr := range summary.Traders {
		byID[tr.TraderID] = tr
	}
	assert.Equal(t, store.TraderDesiredStopped, byID["ws-stopped"].DesiredState)
	assert.Equal(t, store.TraderRuntimeStopped, byID["ws-stopped"].RuntimeStatus)
	assert.Equal(t, "unknown", byID["ws-stopped"].ProtectionMonitorState, "P1/AC-02: no live position read means snapshot unknown, not silent unmonitored")
	assert.False(t, byID["ws-stopped"].QuietStopped)

	assert.Equal(t, "unknown", byID["ws-open-unknown"].ProtectionMonitorState)
	assert.Equal(t, "ws-open-unknown:new_risk", byID["ws-open-unknown"].RestrictedImpact)
	_ = context.Background()
}

func TestRecoveryRestrictedActionMatrixAndNoLegacyDeployGates(t *testing.T) {
	actions := RestrictedActionsFor(RestrictedMultipleDesiredRunning)
	assert.Contains(t, actions, "open_long")
	assert.Contains(t, actions, "autonomous_decision")
	assert.NotContains(t, actions, "reduce_risk")
	assert.NotContains(t, actions, "alert")

	unknownActions := RestrictedActionsFor(RestrictedPendingVerificationUnbounded)
	assert.Contains(t, unknownActions, "open_long")
	assert.NotContains(t, unknownActions, "reduce_risk")
	assert.NotContains(t, unknownActions, "alert")

	// AC-12: verify recovery code does not reference deleted check_running gate.
	data, err := os.ReadFile("recovery.go")
	require.NoError(t, err)
	assert.False(t, strings.Contains(string(data), "check_running"))
	_ = types.ProtectionMonitorHealth{}
}

func TestVerifyModelAuthorizedLegacySlugStrict(t *testing.T) {
	env := newAuthorityEnv(t)
	require.NoError(t, env.st.AIModel().Create(authorityUser, "a_deepseek", "DeepSeek A", "deepseek", true, "sk-ds-1", "https://example.invalid/v1"))
	require.NoError(t, env.st.AIModel().Create(authorityUser, "b_deepseek", "DeepSeek B", "deepseek", true, "sk-ds-2", "https://example.invalid/v1"))
	require.NoError(t, env.st.AIModel().Create("default", "def_deepseek", "Default DS", "deepseek", true, "sk-def", "https://example.invalid/v1"))

	modelA, err := env.st.AIModel().GetOwned(authorityUser, "a_deepseek")
	require.NoError(t, err)
	revA := trader.ModelRevisionOf(modelA)
	row := &store.Trader{ID: "tr-legacy", UserID: authorityUser, AIModelID: "deepseek"}

	// Valid legacy slug bound to the user's own resolved model row passes.
	reason, err := verifyModelAuthorized(env.st, row, "a_deepseek", revA)
	require.NoError(t, err)
	assert.Empty(t, reason)

	// Another user's ("default") model cannot satisfy ownership.
	reason, err = verifyModelAuthorized(env.st, row, "def_deepseek", "")
	require.Error(t, err)
	assert.Equal(t, store.TraderStopReasonModelMissing, reason)

	// Mismatched provider or deleted bound model refuses without falling back to b_deepseek.
	require.NoError(t, env.st.GormDB().Model(&store.AIModel{}).Where("id = ?", "a_deepseek").
		Update("updated_at", time.Now().UTC().Add(2*time.Second)).Error)
	reason, err = verifyModelAuthorized(env.st, row, "a_deepseek", revA)
	require.Error(t, err)
	assert.Equal(t, RestrictedModelAuthorizationChanged, reason)

	require.NoError(t, env.st.GormDB().Model(&store.AIModel{}).Where("id = ?", "a_deepseek").
		Update("enabled", false).Error)
	reason, err = verifyModelAuthorized(env.st, row, "a_deepseek", revA)
	require.Error(t, err)
	assert.Equal(t, store.TraderStopReasonModelDisabled, reason)

	require.NoError(t, env.st.GormDB().Where("id = ?", "a_deepseek").Delete(&store.AIModel{}).Error)
	reason, err = verifyModelAuthorized(env.st, row, "a_deepseek", revA)
	require.Error(t, err)
	assert.Equal(t, store.TraderStopReasonModelMissing, reason)
}

func TestBuildWorkspaceRecoveryIgnoresTerminalFailedReplacement(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-h3-rec", 58000971, "gate")
	key := env.key("58000971")
	require.NoError(t, env.st.Exchange().SetAccountKey(authorityUser, ex.ID, key, time.Now()))
	env.addTrader("trader-h3-rec", ex.ID, false)
	_, err := env.st.ProtectionReplacement().CreateOrGetProtectionReplacement(&store.ProtectionReplacement{
		ID: "pr-term-failed", IntentID: "int-term-failed", AccountKey: key, TraderID: "trader-h3-rec",
		Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss", Stage: store.ProtectionStageFailed,
		FailureReason: "position_mismatch",
	})
	require.NoError(t, err)

	tm := newStoppedOnCleanupManager(t)
	resp, err := BuildWorkspaceRecovery(env.st, tm, authorityUser)
	require.NoError(t, err)
	assert.Equal(t, "ready", resp.Status, "terminal failed replacement must not permanently poison recovery")
	assert.Zero(t, resp.FailedCount)
	assert.Zero(t, resp.PendingCount)

	row, err := env.st.Trader().GetByID("trader-h3-rec")
	require.NoError(t, err)
	tm.ensureStoppedKeeperIfNeeded(env.st, row)
	rs, err := env.st.Recovery().GetState("trader-h3-rec")
	require.NoError(t, err)
	assert.Nil(t, rs, "terminal failed replacement must not trigger stopped protection keeper forever")
}

func TestRestoreOneSetsAccountKeyAndRollsBackOnRecordOwnerFailure(t *testing.T) {
	t.Run("restoreOne sets AccountKey", func(t *testing.T) {
		env := newAuthorityEnv(t)
		ex := env.addExchange("key-b1-res", 58000972, "gate")
		key := env.key("58000972")
		env.addTrader("trader-b1-res", ex.ID, true)
		tm := newStoppedOnCleanupManager(t)
		require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
		waitAuthorityRunning(t, tm, "trader-b1-res")
		at, err := tm.GetTrader("trader-b1-res")
		require.NoError(t, err)
		assert.Equal(t, key, at.AccountKey(), "restoreOne must populate AutoTrader.accountKey")
	})

	t.Run("restoreOne rolls back MarkStarted when recordOwner fails", func(t *testing.T) {
		env := newAuthorityEnv(t)
		volDir := t.TempDir()
		require.NoError(t, accountlock.InitVolume(volDir, "vol-h7", "main"))
		t.Setenv("NOFX_EXECUTION_VOLUME", volDir)
		t.Setenv("NOFX_DEPLOYMENT_ID", "main")
		ex := env.addExchange("key-h7-res", 58000973, "gate")
		key := env.key("58000973")
		env.addTrader("trader-h7-res", ex.ID, true)

		// Fail recordOwner inside the transaction (after checkEnvironmentOwner passed).
		prevHook := beforeRecordOwner
		beforeRecordOwner = func(string) error { return errors.New("injected recordOwner failure") }
		t.Cleanup(func() { beforeRecordOwner = prevHook })

		tm := newStoppedOnCleanupManager(t)
		require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
		assertNotRunning(t, tm, "trader-h7-res")
		grant, err := env.st.AccountExecution().Get(key)
		require.NoError(t, err)
		if grant != nil {
			assert.NotEqual(t, store.AccountExecutionGranted, grant.Status, "failed recordOwner must leave no active grant")
		}
		row, err := env.st.Trader().GetByID("trader-h7-res")
		require.NoError(t, err)
		assert.NotEqual(t, store.TraderRuntimeRunning, row.RuntimeStatus, "failed recordOwner must not leave runtime_status=running")
	})
}
