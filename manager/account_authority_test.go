package manager

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/crypto"
	"nofx/store"
	"nofx/trader/gate"
	"nofx/trader/gate/gatefake"
)

const (
	authorityUser     = "user-a"
	authorityModel    = "model-a"
	authorityStrategy = "strategy-a"
)

type authorityEnv struct {
	t         *testing.T
	st        *store.Store
	fake      *gatefake.Server
	host      string
	exchanges int
}

func newAuthorityEnv(t *testing.T) *authorityEnv {
	t.Helper()
	fake := gatefake.New()
	t.Cleanup(fake.Close)
	t.Setenv("GATE_API_BASE_PATH", fake.URL)
	t.Setenv("GATE_WS_URL", fake.WSURL)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())
	st, err := store.New(filepath.Join(t.TempDir(), "authority.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	modelFake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_test","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"{\"decision\":[]}"}]}]}`))
	}))
	t.Cleanup(modelFake.Close)
	require.NoError(t, st.AIModel().Create(authorityUser, authorityModel, "Model A", "openai", true, "sk-test", modelFake.URL+"/v1"))
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", authorityModel).
		UpdateColumns(map[string]any{"context_window": 1_000_000, "max_output_tokens": 65_536}).Error)
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.Indicators.Klines.PrimaryCount = 20
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: authorityStrategy, UserID: authorityUser, Name: "authority", Config: string(raw),
	}))
	u, err := url.Parse(fake.URL)
	require.NoError(t, err)
	return &authorityEnv{t: t, st: st, fake: fake, host: u.Host}
}

func (e *authorityEnv) addExchange(apiKey string, uid int64, exchangeType string) *store.Exchange {
	e.t.Helper()
	e.exchanges++
	id := "exchange-" + apiKey
	row := &store.Exchange{
		ID: id, UserID: authorityUser, Name: "Gate " + apiKey, Type: "cex", ExchangeType: exchangeType,
		Enabled: true, APIKey: crypto.EncryptedString(apiKey), SecretKey: crypto.EncryptedString("secret-" + apiKey),
	}
	require.NoError(e.t, e.st.GormDB().Create(row).Error)
	if uid > 0 {
		e.fake.SetAccount(apiKey, uid)
	}
	return row
}

func (e *authorityEnv) addTrader(id, exchangeID string, running bool) {
	e.t.Helper()
	require.NoError(e.t, e.st.Trader().Create(&store.Trader{
		ID: id, UserID: authorityUser, Name: id, AIModelID: authorityModel, ExchangeID: exchangeID,
		StrategyID: authorityStrategy, InitialBalance: 100, ScanIntervalMinutes: 3, IsRunning: running,
	}))
	if running {
		// A runner adopted its strategy version at its explicit start (08);
		// a restore continues that snapshot, so the fixture opens the batch
		// the same way.
		snapshot, err := e.st.Strategy().Adopt(authorityUser, authorityStrategy)
		require.NoError(e.t, err)
		require.NoError(e.t, e.st.Trader().MarkStartedAdopted(authorityUser, id,
			store.RunStrategyRef{ID: authorityStrategy, Version: snapshot.Version}))
	}
}

func (e *authorityEnv) key(uid string) string {
	return store.DeriveAccountKey("gate", e.host, uid)
}

func waitAuthorityRunning(t *testing.T, tm *TraderManager, traderID string) {
	t.Helper()
	require.Eventually(t, func() bool {
		instance, err := tm.GetTrader(traderID)
		if err != nil {
			return false
		}
		running, _ := instance.GetStatus()["is_running"].(bool)
		return running
	}, 5*time.Second, 10*time.Millisecond, "trader %s must run", traderID)
}

func assertNotRunning(t *testing.T, tm *TraderManager, traderID string) {
	t.Helper()
	instance, err := tm.GetTrader(traderID)
	require.NoError(t, err, "the trader is still loaded")
	running, _ := instance.GetStatus()["is_running"].(bool)
	assert.False(t, running)
}

// AC-01: two differently named credential configurations of one funding
// account share the account key and each keeps its own reference.
func TestVerifyAndBindAccountSharesKeyAcrossConfigurations(t *testing.T) {
	env := newAuthorityEnv(t)
	tm := newStoppedOnCleanupManager(t)
	primary := env.addExchange("key-a", 58000903, "gate")
	backup := env.addExchange("key-b", 58000903, "gate")
	backup.AccountName = "Backup"

	keyA, err := tm.VerifyAndBindAccount(context.Background(), env.st, primary, gate.NewGateTrader("key-a", "secret-key-a"))
	require.NoError(t, err)
	keyB, err := tm.VerifyAndBindAccount(context.Background(), env.st, backup, gate.NewGateTrader("key-b", "secret-key-b"))
	require.NoError(t, err)

	assert.Equal(t, env.key("58000903"), keyA)
	assert.Equal(t, keyA, keyB, "the same funding account yields the same key")
	for _, id := range []string{primary.ID, backup.ID} {
		row, err := env.st.Exchange().GetByID(authorityUser, id)
		require.NoError(t, err)
		assert.Equal(t, keyA, row.AccountKey)
		require.NotNil(t, row.AccountKeyVerifiedAt)
	}
	assert.Equal(t, "exchange-key-a", primary.ID)
	assert.Equal(t, "exchange-key-b", backup.ID, "each configuration keeps its own reference")
}

// AC-11: a credential that now funds another account is treated as an account
// change: the old eligibility is revoked and the trade history is not rewritten.
func TestBindAccountKeyChangeRevokesOldEligibility(t *testing.T) {
	env := newAuthorityEnv(t)
	tm := newStoppedOnCleanupManager(t)
	ex := env.addExchange("key-a", 58000903, "gate")
	env.addTrader("trader-a", ex.ID, true)

	oldKey := env.key("58000903")
	bound, err := tm.VerifyAndBindAccount(context.Background(), env.st, ex, gate.NewGateTrader("key-a", "secret-key-a"))
	require.NoError(t, err)
	require.Equal(t, oldKey, bound)
	first, err := env.st.AccountExecution().Grant(oldKey, authorityUser, "trader-a", false, time.Now(), 0)
	require.NoError(t, err)
	authority := env.st.AccountExecution().Authority(first)
	tm.setAuthority("trader-a", authority)
	order := &store.TraderOrder{
		TraderID: "trader-a", ExchangeID: ex.ID, ExchangeType: "gate", ExchangeOrderID: "order-1",
		Symbol: "BTCUSDT", Side: "BUY", Type: "MARKET", Status: "FILLED", Quantity: 1,
	}
	require.NoError(t, env.st.Order().CreateOrder(order))

	env.fake.SetAccount("key-a", 58000904)
	newKey, err := tm.VerifyAndBindAccount(context.Background(), env.st, ex, gate.NewGateTrader("key-a", "secret-key-a"))
	require.NoError(t, err)
	assert.Equal(t, env.key("58000904"), newKey)
	assert.NotEqual(t, oldKey, newKey)

	row, err := env.st.Exchange().GetByID(authorityUser, ex.ID)
	require.NoError(t, err)
	assert.Equal(t, newKey, row.AccountKey)
	old, err := env.st.AccountExecution().Get(oldKey)
	require.NoError(t, err)
	assert.Equal(t, store.AccountExecutionRevoked, old.Status)
	assert.Equal(t, "identity_changed", old.RevokedReason)
	assert.False(t, authority.Valid(), "the running instance of the old account lost its grant")
	require.ErrorIs(t, authority.AuthorizeWrite("POST /api/v4/futures/usdt/orders"), store.ErrExecutionStale)

	events, err := env.st.AccountExecution().ListAudit(oldKey)
	require.NoError(t, err)
	var changed bool
	for _, e := range events {
		if e.Event == store.AccountAuditIdentityChanged {
			changed = true
		}
	}
	assert.True(t, changed, "the identity change leaves an audit trail")

	var kept store.TraderOrder
	require.NoError(t, env.st.GormDB().Where("exchange_order_id = ?", "order-1").First(&kept).Error)
	assert.Equal(t, order.TraderID, kept.TraderID, "history keeps the trader it was recorded under")
	assert.Equal(t, "FILLED", kept.Status)
}

// A trader flagged running only runs again under a fresh epoch; a later
// restart in the same account takes the next epoch and retires the old grant.
func TestRestoreGrantsAFreshEpochBeforeRunning(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-a", 58000903, "gate")
	env.addTrader("trader-a", ex.ID, true)
	key := env.key("58000903")

	tm := newStoppedOnCleanupManager(t)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	waitAuthorityRunning(t, tm, "trader-a")
	first, err := env.st.AccountExecution().Get(key)
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, store.AccountExecutionGranted, first.Status)
	assert.Equal(t, "trader-a", first.TraderID)
	assert.Equal(t, int64(1), first.Epoch)
	require.NotNil(t, first.StateCheckedAt, "the account state was checked before the grant")
	assert.Zero(t, env.fake.WriteCount("key-a"), "restoring writes nothing to the exchange")

	// A restart in the same process: the previous holder is gone, the next epoch is granted.
	restarted := newStoppedOnCleanupManager(t)
	require.NoError(t, restarted.LoadUserTradersFromStore(env.st, authorityUser))
	waitAuthorityRunning(t, restarted, "trader-a")
	second, err := env.st.AccountExecution().Get(key)
	require.NoError(t, err)
	assert.Equal(t, int64(2), second.Epoch)
	tm.mu.RLock()
	oldAuthority := tm.authorities["trader-a"]
	tm.mu.RUnlock()
	require.ErrorIs(t, oldAuthority.AuthorizeWrite("POST /api/v4/futures/usdt/orders"), store.ErrExecutionStale,
		"the previous instance cannot write after the restart")
}

// AC-08: several traders flagged running on one account restrict the account;
// nobody is started and new risk stays paused until the user resolves it.
func TestRestoreWithSeveralRunnersRestrictsTheAccount(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-a", 58000903, "gate")
	env.addTrader("trader-a", ex.ID, true)
	env.addTrader("trader-b", ex.ID, true)
	key := env.key("58000903")

	tm := newStoppedOnCleanupManager(t)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	assertNotRunning(t, tm, "trader-a")
	assertNotRunning(t, tm, "trader-b")
	row, err := env.st.AccountExecution().Get(key)
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, store.AccountExecutionRestricted, row.Status)
	assert.Equal(t, RestrictedMultipleDesiredRunning, row.RestrictedReason)
	assert.Empty(t, row.TraderID, "nobody is picked")
	assert.Zero(t, row.Epoch, "a restriction grants no epoch")
	assert.Zero(t, env.fake.WriteCount("key-a"))

	// The user resolves it: only trader-a stays flagged, and the next load runs it.
	require.NoError(t, env.st.Trader().UpdateStatus(authorityUser, "trader-b", false))
	resolved := newStoppedOnCleanupManager(t)
	require.NoError(t, resolved.LoadUserTradersFromStore(env.st, authorityUser))
	waitAuthorityRunning(t, resolved, "trader-a")
	assertNotRunning(t, resolved, "trader-b")
	row, err = env.st.AccountExecution().Get(key)
	require.NoError(t, err)
	assert.Equal(t, store.AccountExecutionGranted, row.Status)
	assert.Equal(t, "trader-a", row.TraderID)
	assert.Equal(t, int64(1), row.Epoch)
}

// AC-03 at restore: an identity that cannot be proven is never granted; an
// adapter without an identity capability is persisted stopped with the reason.
func TestRestoreRefusesUnprovenIdentity(t *testing.T) {
	t.Run("signed identity read fails", func(t *testing.T) {
		env := newAuthorityEnv(t)
		ex := env.addExchange("key-a", 58000903, "gate")
		env.addTrader("trader-a", ex.ID, true)
		env.fake.FailIdentity("key-a", 500)

		tm := newStoppedOnCleanupManager(t)
		require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
		assertNotRunning(t, tm, "trader-a")
		row, err := env.st.Trader().GetByID("trader-a")
		require.NoError(t, err)
		// Ticket 05: the intent lives in desired_state; the runtime is recovering
		// (C3d) and nothing claims the batch is running.
		assert.Equal(t, store.TraderDesiredRunning, row.DesiredState, "the user's intent is kept")
		assert.Equal(t, store.TraderRuntimeRecovering, row.RuntimeStatus)
		assert.False(t, row.Running(), "nothing claims it runs")
		ungranted, err := env.st.AccountExecution().Get(env.key("58000903"))
		require.NoError(t, err)
		assert.Nil(t, ungranted)
		assert.Zero(t, env.fake.WriteCount("key-a"))
	})
	t.Run("adapter cannot prove identity", func(t *testing.T) {
		env := newAuthorityEnv(t)
		ex := env.addExchange("key-binance", 0, "binance")
		env.addTrader("trader-b", ex.ID, true)

		tm := newStoppedOnCleanupManager(t)
		require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
		assertNotRunning(t, tm, "trader-b")
		row, err := env.st.Trader().GetByID("trader-b")
		require.NoError(t, err)
		assert.False(t, row.IsRunning)
		assert.Contains(t, row.LastStopReason, store.TraderStopReasonAccountIdentityUnsupported)
	})
}

// A2a at restore: a live runner keeps the account; a flagged trader that is
// loaded later stays stopped and the refusal is audited.
func TestRestoreDoesNotDisplaceALiveRunner(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-a", 58000903, "gate")
	env.addTrader("trader-a", ex.ID, true)
	key := env.key("58000903")

	tm := newStoppedOnCleanupManager(t)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	waitAuthorityRunning(t, tm, "trader-a")
	tm.mu.RLock()
	live := tm.authorities["trader-a"]
	tm.mu.RUnlock()
	require.NotNil(t, live)

	env.addTrader("trader-b", ex.ID, true)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	assertNotRunning(t, tm, "trader-b")
	row, err := env.st.AccountExecution().Get(key)
	require.NoError(t, err)
	assert.Equal(t, "trader-a", row.TraderID, "the live runner keeps the account")
	assert.Equal(t, int64(1), row.Epoch, "its eligibility is unchanged")
	assert.True(t, live.Valid())

	events, err := env.st.AccountExecution().ListAudit(key)
	require.NoError(t, err)
	var refused bool
	for _, e := range events {
		if e.Event == store.AccountAuditStartRejected && e.TraderID == "trader-b" {
			refused = true
		}
	}
	assert.True(t, refused)
}

// AC-12: a configured lock directory that is missing refuses the start and
// leaves no grant behind; nothing falls back to a process-local lock.
func TestAcquireExecutionRefusesWhenLockDirectoryIsUnavailable(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-a", 58000903, "gate")
	env.addTrader("trader-a", ex.ID, false)
	tm := newStoppedOnCleanupManager(t)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", filepath.Join(t.TempDir(), "not-mounted"))
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	instance, err := tm.GetTrader("trader-a")
	require.NoError(t, err)

	_, err = tm.AcquireExecution(context.Background(), env.st, mustTrader(t, env, "trader-a"), instance)
	var execErr *ExecutionError
	require.ErrorAs(t, err, &execErr)
	assert.Equal(t, ExecutionLockUnavailable, execErr.Code)
	row, err := env.st.Exchange().GetByID(authorityUser, ex.ID)
	require.NoError(t, err)
	assert.NotEmpty(t, row.AccountKey, "the identity was still proven and bound")
	granted, err := env.st.AccountExecution().Get(row.AccountKey)
	require.NoError(t, err)
	assert.Nil(t, granted, "no grant exists without the lock")
	assert.Zero(t, env.fake.WriteCount("key-a"))
}

// Removing a trader from memory retires its grant, so a later rebind or delete
// cannot leave the account busy until the process restarts.
func TestRemoveTraderRevokesTheAccountGrant(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-a", 58000903, "gate")
	env.addTrader("trader-a", ex.ID, false)
	tm := newStoppedOnCleanupManager(t)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	instance, err := tm.GetTrader("trader-a")
	require.NoError(t, err)

	authority, err := tm.AcquireExecution(context.Background(), env.st, mustTrader(t, env, "trader-a"), instance)
	require.NoError(t, err)
	key := env.key("58000903")
	row, err := env.st.AccountExecution().Get(key)
	require.NoError(t, err)
	require.Equal(t, store.AccountExecutionGranted, row.Status)

	tm.RemoveTrader("trader-a")

	row, err = env.st.AccountExecution().Get(key)
	require.NoError(t, err)
	assert.Equal(t, store.AccountExecutionRevoked, row.Status)
	assert.Equal(t, "trader_removed", row.RevokedReason)
	assert.False(t, authority.Valid())
}

func mustTrader(t *testing.T, env *authorityEnv, id string) *store.Trader {
	t.Helper()
	row, err := env.st.Trader().GetByID(id)
	require.NoError(t, err)
	return row
}
