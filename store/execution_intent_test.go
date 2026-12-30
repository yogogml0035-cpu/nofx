package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openTestIntentStore(t *testing.T) (*Store, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "intents.db")
	st, err := New(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st, dbPath
}

func sampleIntent(accountKey, actionID, symbol, side, action string, qty float64) *ExecutionIntent {
	return &ExecutionIntent{
		AccountKey:        accountKey,
		ActionID:          actionID,
		Cause:             IntentCauseAutoDecision,
		UserID:            "user-1",
		TraderID:          "trader-1",
		RunID:             10,
		Epoch:             2,
		StrategyVersion:   3,
		ModelRevision:     "m1@100",
		Symbol:            symbol,
		Side:              side,
		Action:            action,
		LifecycleID:       "lc-1",
		LifecycleRevision: 1,
		AuthorizationMode: IntentAuthAutonomous,
		RequestedQuantity: qty,
		RiskBounded:       true,
		ExpectedPosition:  symbol + "/" + side,
	}
}

// AC-01: the same (account_key, action_id) with identical content returns the
// original intent; different content is rejected. Equivalent symbol and side
// spellings are the same content.
func TestExecutionIntentUniqueKeyAndContentConflict(t *testing.T) {
	st, _ := openTestIntentStore(t)
	intents := st.ExecutionIntent()

	first := sampleIntent("acct-1", "act-1", "BTC_USDT", "long", "open_long", 0.1)
	stored, created, err := intents.Prepare(first)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, IntentStagePrepared, stored.Stage)
	assert.NotEmpty(t, stored.ID)

	same := sampleIntent("acct-1", "act-1", "BTCUSDT", "LONG", "open_long", 0.1)
	again, created, err := intents.Prepare(same)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, stored.ID, again.ID)

	changed := sampleIntent("acct-1", "act-1", "BTCUSDT", "LONG", "open_long", 0.2)
	_, _, err = intents.Prepare(changed)
	require.ErrorIs(t, err, ErrIntentConflict)

	otherAccount := sampleIntent("acct-2", "act-1", "BTCUSDT", "LONG", "open_long", 0.2)
	otherStored, created, err := intents.Prepare(otherAccount)
	require.NoError(t, err)
	assert.True(t, created)
	assert.NotEqual(t, stored.ID, otherStored.ID)
}

// AC-02: prepared -> dispatching succeeds exactly once. Invalidating prepared
// intents never touches a row that already reached dispatching.
func TestExecutionIntentCompareAndDispatchAndInvalidate(t *testing.T) {
	st, _ := openTestIntentStore(t)
	intents := st.ExecutionIntent()

	in := sampleIntent("acct-1", "act-cas", "BTCUSDT", "LONG", "open_long", 0.1)
	stored, _, err := intents.Prepare(in)
	require.NoError(t, err)

	dispatched, err := intents.CompareAndDispatch(stored.ID, 2, 1)
	require.NoError(t, err)
	assert.Equal(t, IntentStageDispatching, dispatched.Stage)
	assert.Equal(t, 1, dispatched.DispatchAttempts)

	_, err = intents.CompareAndDispatch(stored.ID, 2, 1)
	require.ErrorIs(t, err, ErrIntentNotPrepared)

	unsent := sampleIntent("acct-1", "act-unsent", "BTCUSDT", "LONG", "open_long", 0.1)
	unsentStored, _, err := intents.Prepare(unsent)
	require.NoError(t, err)

	count, err := intents.InvalidatePrepared("acct-1", "", "stop_requested")
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)

	reloadedUnsent, err := intents.Get(unsentStored.ID)
	require.NoError(t, err)
	assert.Equal(t, IntentStageCancelled, reloadedUnsent.Stage)
	assert.Equal(t, "stop_requested", reloadedUnsent.RejectionReason)

	reloadedDispatched, err := intents.Get(stored.ID)
	require.NoError(t, err)
	assert.Equal(t, IntentStageDispatching, reloadedDispatched.Stage)
}

// AC-03 store half: a stale lifecycle revision cannot make the conditional
// commit even if the caller skipped its own check.
func TestExecutionIntentStaleRevisionCannotDispatch(t *testing.T) {
	st, _ := openTestIntentStore(t)
	intents := st.ExecutionIntent()

	in := sampleIntent("acct-1", "act-stale", "BTCUSDT", "LONG", "close_long", 0.1)
	stored, _, err := intents.Prepare(in)
	require.NoError(t, err)

	_, err = intents.CompareAndDispatch(stored.ID, 2, 2)
	require.ErrorIs(t, err, ErrIntentStaleAuthority)
	row, err := intents.Get(stored.ID)
	require.NoError(t, err)
	assert.Equal(t, IntentStagePrepared, row.Stage)
	assert.Zero(t, row.DispatchAttempts)
}

// AC-02 (stop half): revoking the account grant cancels every prepared intent
// of that account, so a stopped trader's old decision can never be committed.
func TestExecutionIntentRevokedAuthorityInvalidatesPrepared(t *testing.T) {
	st, _ := openTestIntentStore(t)
	intents := st.ExecutionIntent()

	grant, err := st.AccountExecution().Grant("acct-stop-1", "user-1", "trader-1", false, time.Now(), 0)
	require.NoError(t, err)
	in := sampleIntent("acct-stop-1", "act-stop-1", "BTCUSDT", "LONG", "open_long", 0.1)
	in.Epoch = grant.Epoch
	prepared, _, err := intents.Prepare(in)
	require.NoError(t, err)

	require.NoError(t, st.AccountExecution().Revoke("acct-stop-1", "trader-1", grant.Epoch, "stop_requested"))

	row, err := intents.Get(prepared.ID)
	require.NoError(t, err)
	assert.Equal(t, IntentStageCancelled, row.Stage)
	assert.Contains(t, row.RejectionReason, "stop_requested")
	_, err = intents.CompareAndDispatch(prepared.ID, grant.Epoch, 1)
	require.ErrorIs(t, err, ErrIntentNotPrepared)
}

// AC-05: a late fill is receipted against the intent that produced its
// exchange order; an unknown order id finds nothing.
func TestExecutionIntentGetByExchangeOrderID(t *testing.T) {
	st, _ := openTestIntentStore(t)
	intents := st.ExecutionIntent()

	in := sampleIntent("acct-receipt", "act-receipt", "BTCUSDT", "LONG", "open_long", 0.1)
	stored, _, err := intents.Prepare(in)
	require.NoError(t, err)
	_, err = intents.CompareAndDispatch(stored.ID, 2, 1)
	require.NoError(t, err)
	require.NoError(t, intents.MarkSent(stored.ID, "ord-9001"))

	found, err := intents.GetByExchangeOrderID("acct-receipt", "trader-1", "ord-9001")
	require.NoError(t, err)
	require.NotNil(t, found)
	assert.Equal(t, stored.ID, found.ID)

	missing, err := intents.GetByExchangeOrderID("acct-receipt", "trader-1", "ord-none")
	require.NoError(t, err)
	assert.Nil(t, missing)
	otherAccount, err := intents.GetByExchangeOrderID("acct-other", "trader-1", "ord-9001")
	require.NoError(t, err)
	assert.Nil(t, otherAccount, "an order id is scoped to the account that sent it")
	blankAccount, err := intents.GetByExchangeOrderID("", "trader-1", "ord-9001")
	require.NoError(t, err)
	assert.Nil(t, blankAccount, "a receipt without a proven account cannot match")
	wrongTrader, err := intents.GetByExchangeOrderID("acct-receipt", "trader-2", "ord-9001")
	require.NoError(t, err)
	assert.Nil(t, wrongTrader, "an order id is scoped to the trader that sent it")
}

// AC-05 & AC-14: a lost receipt reconciles exactly once; bounded BTC pending
// does not block independent ETH; unbounded exposure blocks the whole account.
func TestExecutionIntentReconcileOnceAndScopedConflict(t *testing.T) {
	st, _ := openTestIntentStore(t)
	intents := st.ExecutionIntent()

	btc := sampleIntent("acct-1", "act-btc", "BTCUSDT", "LONG", "open_long", 0.1)
	btcStored, _, err := intents.Prepare(btc)
	require.NoError(t, err)
	_, err = intents.CompareAndDispatch(btcStored.ID, 2, 1)
	require.NoError(t, err)
	require.NoError(t, intents.MarkPendingVerification(btcStored.ID, "ord-btc-1", "timeout"))

	blocked, reason, err := intents.HasPendingConflict("acct-1", "BTCUSDT")
	require.NoError(t, err)
	assert.True(t, blocked)
	assert.Contains(t, reason, "BTCUSDT")

	blocked, _, err = intents.HasPendingConflict("acct-1", "ETHUSDT")
	require.NoError(t, err)
	assert.False(t, blocked, "bounded BTC pending intent must not block independent ETH")

	applied, err := intents.ReconcileFillOnce(btcStored.ID, "ord-btc-1", "trd-btc-1", 0.1, 60000, 3.0, "USDT", false)
	require.NoError(t, err)
	assert.True(t, applied)

	appliedAgain, err := intents.ReconcileFillOnce(btcStored.ID, "ord-btc-1", "trd-btc-1", 0.1, 60000, 3.0, "USDT", false)
	require.NoError(t, err)
	assert.False(t, appliedAgain)

	got, err := intents.Get(btcStored.ID)
	require.NoError(t, err)
	assert.Equal(t, IntentStageConfirmed, got.Stage)
	assert.True(t, got.ReceiptReconciled)
	assert.Equal(t, "trd-btc-1", got.FillTradeID)
	assert.InDelta(t, 3.0, got.Fee, 1e-9)

	// Unbounded pending exposure blocks the whole account.
	sol := sampleIntent("acct-1", "act-sol", "SOLUSDT", "LONG", "open_long", 1)
	sol.RiskBounded = false
	solStored, _, err := intents.Prepare(sol)
	require.NoError(t, err)
	_, err = intents.CompareAndDispatch(solStored.ID, 2, 1)
	require.NoError(t, err)
	require.NoError(t, intents.MarkPendingVerification(solStored.ID, "", "timeout"))
	blocked, _, err = intents.HasPendingConflict("acct-1", "ETHUSDT")
	require.NoError(t, err)
	assert.True(t, blocked, "unbounded pending exposure must block every symbol on the account")
}

// AC-11 & AC-15 (SQLite): replacement stages persist and a second connection
// reads the unfinished stage back.
func TestProtectionReplacementPersistenceAndSecondConnection(t *testing.T) {
	st, dbPath := openTestIntentStore(t)
	replacements := st.ProtectionReplacement()

	repl, err := replacements.CreateOrGetProtectionReplacement(&ProtectionReplacement{
		ID:                "pr-1",
		IntentID:          "intent-pr-1",
		AccountKey:        "acct-1",
		TraderID:          "trader-1",
		LifecycleID:       "lc-1",
		LifecycleRevision: 2,
		Symbol:            "BTCUSDT",
		Side:              "LONG",
		Kind:              "stop_loss",
		OldOrderIDsJSON:   `["1001"]`,
		OldPrice:          58000,
		TargetPrice:       59000,
	})
	require.NoError(t, err)
	assert.Equal(t, ProtectionStagePlanned, repl.Stage)

	require.NoError(t, replacements.UpdateProtectionReplacementStage("pr-1", ProtectionStageOldCancelled, ProtectionReplacementUpdate{
		CancelledOrderIDsJSON: `["1001"]`,
	}))

	second, err := New(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })

	unfinished, err := second.ProtectionReplacement().ListUnfinishedProtectionReplacements("acct-1")
	require.NoError(t, err)
	require.Len(t, unfinished, 1)
	assert.Equal(t, "pr-1", unfinished[0].ID)
	assert.Equal(t, ProtectionStageOldCancelled, unfinished[0].Stage)
	assert.Equal(t, `["1001"]`, unfinished[0].CancelledOrderIDsJSON)
	assert.Equal(t, 59000.0, unfinished[0].TargetPrice)

	require.NoError(t, second.ProtectionReplacement().UpdateProtectionReplacementStage("pr-1", ProtectionStageConfirmed, ProtectionReplacementUpdate{
		NewOrderID:       "1002",
		EffectiveOrderID: "1002",
		ConfirmSource:    "trigger_list+position",
	}))
	unfinished, err = second.ProtectionReplacement().ListUnfinishedProtectionReplacements("acct-1")
	require.NoError(t, err)
	assert.Empty(t, unfinished)
}

// A replacement stage never moves backwards, so recovery can trust the last
// durable stage.
func TestProtectionReplacementStageCannotRegress(t *testing.T) {
	st, _ := openTestIntentStore(t)
	replacements := st.ProtectionReplacement()
	_, err := replacements.CreateOrGetProtectionReplacement(&ProtectionReplacement{
		ID: "pr-regress", IntentID: "intent-regress", AccountKey: "acct-1",
		Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss", Stage: ProtectionStageOldCancelled,
	})
	require.NoError(t, err)
	err = replacements.UpdateProtectionReplacementStage("pr-regress", ProtectionStagePlanned, ProtectionReplacementUpdate{})
	require.ErrorIs(t, err, ErrProtectionStageRegression)
}

func TestListUnfinishedExcludesTerminalFailedReplacements(t *testing.T) {
	st, _ := openTestIntentStore(t)
	replacements := st.ProtectionReplacement()
	for _, item := range []struct {
		id    string
		stage string
	}{
		{"pr-planned", ProtectionStagePlanned},
		{"pr-cancelled", ProtectionStageOldCancelled},
		{"pr-new", ProtectionStageNewPlaced},
		{"pr-confirmed", ProtectionStageConfirmed},
		{"pr-failed", ProtectionStageFailed},
	} {
		_, err := replacements.CreateOrGetProtectionReplacement(&ProtectionReplacement{
			ID: item.id, IntentID: "intent-" + item.id, AccountKey: "acct-h3",
			Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss", Stage: item.stage,
		})
		require.NoError(t, err)
	}
	unfinished, err := replacements.ListUnfinishedProtectionReplacements("acct-h3")
	require.NoError(t, err)
	ids := make([]string, 0, len(unfinished))
	for _, row := range unfinished {
		ids = append(ids, row.ID)
	}
	assert.ElementsMatch(t, []string{"pr-planned", "pr-cancelled", "pr-new"}, ids)
}

func TestListUnfinishedKeepsPostCancelAndUnprotectedFailures(t *testing.T) {
	st, _ := openTestIntentStore(t)
	replacements := st.ProtectionReplacement()
	rows := []*ProtectionReplacement{
		{
			ID: "pr-fail-pre", IntentID: "int-fail-pre", AccountKey: "acct-n1",
			Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss",
			Stage: ProtectionStageFailed, FailureReason: "cancel failed before old cancelled",
		},
		{
			ID: "pr-fail-mismatch", IntentID: "int-fail-mismatch", AccountKey: "acct-n1",
			Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss",
			Stage: ProtectionStageFailed, CancelledOrderIDsJSON: `["old-1"]`,
			FailureReason: "position_mismatch_new_position_untouched: lifecycle=lc-1",
		},
		{
			ID: "pr-fail-resolved", IntentID: "int-fail-resolved", AccountKey: "acct-n1",
			Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss",
			Stage: ProtectionStageFailed, CancelledOrderIDsJSON: `["old-2"]`,
			ConfirmSource: "operator_resolved", FailureReason: "resolved after manual stop restore",
		},
		{
			ID: "pr-fail-post-cancel", IntentID: "int-fail-post-cancel", AccountKey: "acct-n1",
			Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss",
			Stage: ProtectionStageFailed, CancelledOrderIDsJSON: `["old-3"]`,
			FailureReason: "place new failed: exchange timeout",
		},
		{
			ID: "pr-fail-unprotected", IntentID: "int-fail-unprotected", AccountKey: "acct-n1",
			Symbol: "ETHUSDT", Side: "SHORT", Kind: "stop_loss",
			Stage: ProtectionStageFailed,
			FailureReason: "restore stop loss protection failed (position is not protected)",
		},
		{
			ID: "pr-fail-emergency", IntentID: "int-fail-emergency", AccountKey: "acct-n1",
			Symbol: "SOLUSDT", Side: "LONG", Kind: "stop_loss",
			Stage: ProtectionStageFailed,
			FailureReason: "missing_protection_emergency_failed: close rejected",
		},
	}
	for _, r := range rows {
		_, err := replacements.CreateOrGetProtectionReplacement(r)
		require.NoError(t, err)
	}
	unfinished, err := replacements.ListUnfinishedProtectionReplacements("acct-n1")
	require.NoError(t, err)
	ids := make([]string, 0, len(unfinished))
	for _, row := range unfinished {
		ids = append(ids, row.ID)
	}
	assert.ElementsMatch(t, []string{"pr-fail-post-cancel", "pr-fail-unprotected", "pr-fail-emergency"}, ids)
}
