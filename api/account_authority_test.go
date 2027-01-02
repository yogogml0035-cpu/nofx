package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/config"
	"nofx/crypto"
	"nofx/manager"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/gate/gatefake"
)

type authorityAPIEnv struct {
	t    *testing.T
	s    *Server
	fake *gatefake.Server
	host string
}

const (
	authorityAPIUser   = "user-a"
	authorityOtherUser = "user-b"
)

func newAuthorityAPIEnv(t *testing.T) *authorityAPIEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	fake := gatefake.New()
	t.Cleanup(fake.Close)
	t.Setenv("GATE_API_BASE_PATH", fake.URL)
	t.Setenv("GATE_WS_URL", fake.WSURL)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())
	t.Setenv("NOFX_EXECUTION_VOLUME", "")
	t.Setenv("JWT_SECRET", "account-authority-test-secret-0123456789abcdef")
	_ = config.Get()
	st, err := store.New(filepath.Join(t.TempDir(), "authority-api.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	u, err := url.Parse(fake.URL)
	require.NoError(t, err)
	s := &Server{
		router:                    gin.New(),
		traderManager:             manager.NewTraderManager(),
		store:                     st,
		exchangeAccountStateCache: NewExchangeAccountStateCache(),
	}
	t.Cleanup(func() {
		s.traderManager.StopAll()
		waitStartedTraders(s)
	})
	s.traderManager.SetAdapterFactory(func(ex *store.Exchange, userID string) (trader.Trader, error) {
		return buildExchangeProbeTrader(ex, userID)
	})
	env := &authorityAPIEnv{t: t, s: s, fake: fake, host: u.Host}
	for _, userID := range []string{authorityAPIUser, authorityOtherUser} {
		modelID := "model-" + userID
		require.NoError(t, st.AIModel().Create(userID, modelID, "Model "+userID, "openai", true, "sk-test", ""))
		require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", modelID).
			UpdateColumns(map[string]any{"context_window": 1_000_000, "max_output_tokens": 65_536}).Error)
		cfg := store.GetDefaultStrategyConfig("zh")
		cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
		cfg.Indicators.Klines.PrimaryCount = 20
		raw, err := json.Marshal(cfg)
		require.NoError(t, err)
		require.NoError(t, st.Strategy().Create(&store.Strategy{
			ID: "strategy-" + userID, UserID: userID, Name: "authority", Config: string(raw),
		}))
	}
	return env
}

func (e *authorityAPIEnv) addExchange(userID, id, apiKey string, uid int64, exchangeType string) *store.Exchange {
	e.t.Helper()
	row := &store.Exchange{
		ID: id, UserID: userID, Name: "Gate " + id, AccountName: id, Type: "cex", ExchangeType: exchangeType,
		Enabled: true, APIKey: crypto.EncryptedString(apiKey), SecretKey: crypto.EncryptedString("secret-" + apiKey),
	}
	require.NoError(e.t, e.s.store.GormDB().Create(row).Error)
	if uid > 0 {
		e.fake.SetAccount(apiKey, uid)
	}
	return row
}

func (e *authorityAPIEnv) addTrader(userID, id, exchangeID, name string) {
	e.t.Helper()
	require.NoError(e.t, e.s.store.Trader().Create(&store.Trader{
		ID: id, UserID: userID, Name: name, AIModelID: "model-" + userID, ExchangeID: exchangeID,
		StrategyID: "strategy-" + userID, InitialBalance: 100, ScanIntervalMinutes: 3,
	}))
}

func (e *authorityAPIEnv) key(uid string) string {
	return store.DeriveAccountKey("gate", e.host, uid)
}

func callHandlerAs(t *testing.T, handler gin.HandlerFunc, userID, method, path, body string, params gin.Params) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Params = params
	c.Set("user_id", userID)
	handler(c)
	return w
}

func startTraderAs(t *testing.T, s *Server, userID, traderID string) *httptest.ResponseRecorder {
	t.Helper()
	return callHandlerAs(t, s.handleStartTrader, userID, http.MethodPost, "/api/traders/"+traderID+"/start", "",
		gin.Params{{Key: "id", Value: traderID}})
}

func waitAPIRunning(t *testing.T, s *Server, traderID string) {
	t.Helper()
	require.Eventually(t, func() bool {
		instance, err := s.traderManager.GetTrader(traderID)
		if err != nil {
			return false
		}
		running, _ := instance.GetStatus()["is_running"].(bool)
		return running
	}, 5*time.Second, 10*time.Millisecond, "trader %s must run", traderID)
}

func executionRows(t *testing.T, s *Server) []store.AccountExecution {
	t.Helper()
	var rows []store.AccountExecution
	require.NoError(t, s.store.GormDB().Find(&rows).Error)
	return rows
}

func underlying(t *testing.T, s *Server, traderID string) interface {
	CancelProtectiveOrder(orderID string) error
	OpenLong(symbol string, quantity float64, leverage int) (map[string]interface{}, error)
} {
	t.Helper()
	instance, err := s.traderManager.GetTrader(traderID)
	require.NoError(t, err)
	return instance.GetUnderlyingTrader().(interface {
		CancelProtectiveOrder(orderID string) error
		OpenLong(symbol string, quantity float64, leverage int) (map[string]interface{}, error)
	})
}

// AC-01: two differently named Gate configurations of one funding account get
// the same account key, and each keeps its own reference and trader.
func TestCreateTraderBindsSharedAccountIdentity(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	primary := env.addExchange(authorityAPIUser, "primary-account", "key-a", 58000903, "gate")
	backup := env.addExchange(authorityAPIUser, "backup-account", "key-b", 58000903, "gate")
	for i, ex := range []*store.Exchange{primary, backup} {
		body := fmt.Sprintf(`{"name":"trader-%d","ai_model_id":"model-%s","exchange_id":"%s","strategy_id":"strategy-%s"}`,
			i, authorityAPIUser, ex.ID, authorityAPIUser)
		w := callHandlerAs(t, env.s.handleCreateTrader, authorityAPIUser, http.MethodPost, "/api/traders", body, nil)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		var created struct {
			StartupWarning string `json:"startup_warning"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
		assert.Empty(t, created.StartupWarning, "a proven identity raises no warning")
	}
	rowA, err := env.s.store.Exchange().GetByID(authorityAPIUser, primary.ID)
	require.NoError(t, err)
	rowB, err := env.s.store.Exchange().GetByID(authorityAPIUser, backup.ID)
	require.NoError(t, err)
	assert.Equal(t, env.key("58000903"), rowA.AccountKey)
	assert.Equal(t, rowA.AccountKey, rowB.AccountKey)
	assert.Equal(t, "primary-account", rowA.ID)
	assert.Equal(t, "backup-account", rowB.ID, "each configuration keeps its own reference")
	traders, err := env.s.store.Trader().List(authorityAPIUser)
	require.NoError(t, err)
	require.Len(t, traders, 2)
	names := []string{traders[0].Name, traders[1].Name}
	assert.ElementsMatch(t, []string{"trader-0", "trader-1"}, names)
}

// AC-03: a failed or conflicting identity proof never grants execution and
// nothing reaches the exchange; an adapter without a proof is refused explicitly.
func TestStartTraderRefusesUnverifiedIdentity(t *testing.T) {
	t.Run("signed identity read fails", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
		env.addTrader(authorityAPIUser, "trader-a", ex.ID, "A")
		env.fake.FailIdentity("key-a", 500)

		w := startTraderAs(t, env.s, authorityAPIUser, "trader-a")
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "trader.start.account_identity_unverified")
		instance, err := env.s.traderManager.GetTrader("trader-a")
		require.NoError(t, err)
		assert.False(t, instance.GetStatus()["is_running"].(bool))
		assert.Empty(t, executionRows(t, env.s), "no account_execution row without a proof")
		assert.Zero(t, env.fake.WriteCount("key-a"))
		row, err := env.s.store.Trader().GetByID("trader-a")
		require.NoError(t, err)
		assert.False(t, row.IsRunning)
	})
	t.Run("position user disagrees with the account", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
		env.addTrader(authorityAPIUser, "trader-a", ex.ID, "A")
		env.fake.SetPositionsUser("key-a", 58000904)

		w := startTraderAs(t, env.s, authorityAPIUser, "trader-a")
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "trader.start.account_identity_unverified")
		assert.Empty(t, executionRows(t, env.s))
		assert.Zero(t, env.fake.WriteCount("key-a"))
	})
	t.Run("adapter cannot prove identity", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		ex := env.addExchange(authorityAPIUser, "exchange-binance", "key-b", 0, "binance")
		env.addTrader(authorityAPIUser, "trader-b", ex.ID, "B")

		w := startTraderAs(t, env.s, authorityAPIUser, "trader-b")
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "trader.start.account_identity_unsupported")
		assert.Empty(t, executionRows(t, env.s))
	})
}

// AC-02: two verified sub-accounts are different accounts and may both run.
func TestStartTraderRunsIndependentSubAccounts(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	exA := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
	exB := env.addExchange(authorityAPIUser, "exchange-b", "key-b", 58000904, "gate")
	env.addTrader(authorityAPIUser, "trader-a", exA.ID, "A")
	env.addTrader(authorityAPIUser, "trader-b", exB.ID, "B")

	w := startTraderAs(t, env.s, authorityAPIUser, "trader-a")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	waitAPIRunning(t, env.s, "trader-a")
	w = startTraderAs(t, env.s, authorityAPIUser, "trader-b")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	waitAPIRunning(t, env.s, "trader-b")

	rowA, err := env.s.store.Exchange().GetByID(authorityAPIUser, exA.ID)
	require.NoError(t, err)
	rowB, err := env.s.store.Exchange().GetByID(authorityAPIUser, exB.ID)
	require.NoError(t, err)
	assert.NotEqual(t, rowA.AccountKey, rowB.AccountKey)
	rows := executionRows(t, env.s)
	require.Len(t, rows, 2, "each sub-account has its own execution row")
	for _, row := range rows {
		assert.Equal(t, store.AccountExecutionGranted, row.Status)
		assert.Equal(t, int64(1), row.Epoch)
	}
}

// AC-05: the second trader of the same user is refused with the current
// occupant, and the runner keeps both its grant and its state.
func TestStartTraderAccountBusyListsOccupantForSameUser(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
	other := env.addExchange(authorityAPIUser, "exchange-a2", "key-a2", 58000903, "gate")
	env.addTrader(authorityAPIUser, "trader-a", ex.ID, "短线")
	env.addTrader(authorityAPIUser, "trader-b", other.ID, "长线")

	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-a").Code)
	waitAPIRunning(t, env.s, "trader-a")
	before, err := env.s.store.AccountExecution().Get(env.key("58000903"))
	require.NoError(t, err)
	require.NotNil(t, before)

	w := startTraderAs(t, env.s, authorityAPIUser, "trader-b")
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	var body struct {
		Error    string `json:"error"`
		Code     string `json:"code"`
		ErrorKey string `json:"error_key"`
		Occupant struct {
			TraderID   string `json:"trader_id"`
			TraderName string `json:"trader_name"`
		} `json:"occupant"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "ACCOUNT_BUSY", body.Code)
	assert.Equal(t, "ACCOUNT_BUSY", body.ErrorKey)
	assert.Equal(t, "trader-a", body.Occupant.TraderID)
	assert.Equal(t, "短线", body.Occupant.TraderName)
	assert.Contains(t, body.Error, "短线")

	after, err := env.s.store.AccountExecution().Get(env.key("58000903"))
	require.NoError(t, err)
	assert.Equal(t, *before, *after, "the runner's grant is untouched")
	instanceA, err := env.s.traderManager.GetTrader("trader-a")
	require.NoError(t, err)
	assert.True(t, instanceA.GetStatus()["is_running"].(bool), "the runner keeps running")
	instanceB, err := env.s.traderManager.GetTrader("trader-b")
	require.NoError(t, err)
	assert.False(t, instanceB.GetStatus()["is_running"].(bool))
	assert.Zero(t, env.fake.WriteCount("key-a2"))
}

// AC-06: when another user holds the account, the response says only that the
// account is in use: no user, trader, credential or position of that user.
func TestStartTraderAccountBusyIsOpaqueAcrossUsers(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	exA := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
	exB := env.addExchange(authorityOtherUser, "exchange-b", "key-b", 58000903, "gate")
	env.addTrader(authorityAPIUser, "trader-secret-a", exA.ID, "Hidden Runner")
	env.addTrader(authorityOtherUser, "trader-b", exB.ID, "B")

	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-secret-a").Code)
	waitAPIRunning(t, env.s, "trader-secret-a")

	w := startTraderAs(t, env.s, authorityOtherUser, "trader-b")
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "ACCOUNT_BUSY")
	assert.Contains(t, w.Body.String(), accountBusyMessage("zh", ""), "the response only says the account is in use")
	for _, secret := range []string{"Hidden Runner", "trader-secret-a", authorityAPIUser, "key-a", "secret-key-a", "occupant", "exchange-a"} {
		assert.NotContains(t, w.Body.String(), secret)
	}
	instanceB, err := env.s.traderManager.GetTrader("trader-b")
	require.NoError(t, err)
	assert.False(t, instanceB.GetStatus()["is_running"].(bool))
}

// A start whose running-state persist fails after the grant hands the account
// back: the grant is revoked with an audit reason, so the next trader on the
// account is not told the failed one occupies it.
func TestStartTraderRevokesGrantWhenRunningStatePersistFails(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
	other := env.addExchange(authorityAPIUser, "exchange-a2", "key-a2", 58000903, "gate")
	env.addTrader(authorityAPIUser, "trader-a", ex.ID, "A")
	env.addTrader(authorityAPIUser, "trader-b", other.ID, "B")

	db := env.s.store.GormDB()
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:fail_mark_started", func(tx *gorm.DB) {
		if updates, ok := tx.Statement.Dest.(map[string]interface{}); ok && updates["desired_state"] == store.TraderDesiredRunning {
			_ = tx.AddError(errors.New("disk full"))
		}
	}))
	w := startTraderAs(t, env.s, authorityAPIUser, "trader-a")
	require.NoError(t, db.Callback().Update().Remove("test:fail_mark_started"))
	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())

	key := env.key("58000903")
	row, err := env.s.store.AccountExecution().Get(key)
	require.NoError(t, err)
	require.NotNil(t, row, "the grant was taken before the persist failed")
	assert.Equal(t, store.AccountExecutionRevoked, row.Status, "the grant does not outlive the failed start")
	assert.Equal(t, "start_persist_failed", row.RevokedReason)
	events, err := env.s.store.AccountExecution().ListAudit(key)
	require.NoError(t, err)
	var revoked *store.AccountExecutionAudit
	for i := range events {
		if events[i].Event == store.AccountAuditRevoked {
			revoked = &events[i]
		}
	}
	if assert.NotNil(t, revoked, "the revoke is audited") {
		assert.Equal(t, "trader-a", revoked.TraderID)
		assert.Equal(t, int64(1), revoked.Epoch)
		assert.Equal(t, "start_persist_failed", revoked.Reason)
	}

	// The failed trader is no phantom occupant: the next trader on the account starts.
	w = startTraderAs(t, env.s, authorityAPIUser, "trader-b")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	waitAPIRunning(t, env.s, "trader-b")
	row, err = env.s.store.AccountExecution().Get(key)
	require.NoError(t, err)
	assert.Equal(t, "trader-b", row.TraderID)
	assert.Equal(t, int64(2), row.Epoch)
	instanceA, err := env.s.traderManager.GetTrader("trader-a")
	require.NoError(t, err)
	assert.False(t, instanceA.GetStatus()["is_running"].(bool), "the failed trader never ran")
}

// AC-10: model, token and strategy checks stay independent of the identity proof.
func TestStartTraderKeepsModelAndTokenGates(t *testing.T) {
	t.Run("model disabled", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
		env.addTrader(authorityAPIUser, "trader-a", ex.ID, "A")
		require.NoError(t, env.s.store.AIModel().Update(authorityAPIUser, "model-"+authorityAPIUser, false, "sk-test", "", "gpt", "low"))

		w := startTraderAs(t, env.s, authorityAPIUser, "trader-a")
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "trader.start.model_disabled")
		assert.Empty(t, executionRows(t, env.s))
		assert.Zero(t, env.fake.WriteCount("key-a"))
	})
	t.Run("exchange disabled", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
		env.addTrader(authorityAPIUser, "trader-a", ex.ID, "A")
		require.NoError(t, env.s.store.GormDB().Model(&store.Exchange{}).
			Where("id = ?", ex.ID).Update("enabled", false).Error)

		w := startTraderAs(t, env.s, authorityAPIUser, "trader-a")
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "trader.start.exchange_disabled")
		assert.Empty(t, executionRows(t, env.s))
		assert.Zero(t, env.fake.WriteCount("key-a"))
	})
	t.Run("token over limit", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
		env.addTrader(authorityAPIUser, "trader-a", ex.ID, "A")
		cfg := store.GetDefaultStrategyConfig("zh")
		cfg.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT", "SOLUSDT", "DOGEUSDT", "XRPUSDT", "BNBUSDT", "ADAUSDT", "AVAXUSDT"}
		cfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "15m", "1h", "4h"}
		cfg.Indicators.Klines.PrimaryCount = 1500
		raw, err := json.Marshal(cfg)
		require.NoError(t, err)
		require.NoError(t, env.s.store.GormDB().Create(&store.Strategy{
			ID: "strategy-huge", UserID: authorityAPIUser, Name: "huge", Config: string(raw),
		}).Error)
		require.NoError(t, env.s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "model-"+authorityAPIUser).
			UpdateColumns(map[string]any{"context_window": 14_000, "max_output_tokens": 12_000}).Error)
		row, err := env.s.store.Trader().GetByID("trader-a")
		require.NoError(t, err)
		row.StrategyID = "strategy-huge"
		require.NoError(t, env.s.store.Trader().Update(row))

		w := startTraderAs(t, env.s, authorityAPIUser, "trader-a")
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "trader.start.token_over_limit")
		assert.Empty(t, executionRows(t, env.s))
		assert.Zero(t, env.fake.WriteCount("key-a"))
	})
	t.Run("strategy missing", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
		env.addTrader(authorityAPIUser, "trader-a", ex.ID, "A")
		row, err := env.s.store.Trader().GetByID("trader-a")
		require.NoError(t, err)
		row.StrategyID = "strategy-missing"
		require.NoError(t, env.s.store.Trader().Update(row))

		w := startTraderAs(t, env.s, authorityAPIUser, "trader-a")
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "trader.start.")
		assert.Empty(t, executionRows(t, env.s))
		assert.Zero(t, env.fake.WriteCount("key-a"))
	})
}

// A3b: stopping revokes the grant before the loop is signalled, so the old
// instance's late place and cancel never reach the exchange.
func TestStopTraderRevokesExecutionAuthority(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
	env.addTrader(authorityAPIUser, "trader-a", ex.ID, "A")
	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-a").Code)
	waitAPIRunning(t, env.s, "trader-a")
	adapter := underlying(t, env.s, "trader-a")
	require.NoError(t, adapter.CancelProtectiveOrder("123"))
	writesBeforeStop := env.fake.WriteCount("key-a")
	require.Equal(t, 1, writesBeforeStop, "the live grant lets a cancel through")

	w := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost, "/api/traders/trader-a/stop", "",
		gin.Params{{Key: "id", Value: "trader-a"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	row, err := env.s.store.AccountExecution().Get(env.key("58000903"))
	require.NoError(t, err)
	assert.Equal(t, store.AccountExecutionRevoked, row.Status)
	assert.Equal(t, store.TraderStopReasonManual, row.RevokedReason)
	require.ErrorIs(t, adapter.CancelProtectiveOrder("124"), store.ErrExecutionStale)
	_, err = adapter.OpenLong("BTCUSDT", 0.001, 5)
	require.ErrorIs(t, err, store.ErrExecutionStale)
	assert.Equal(t, writesBeforeStop, env.fake.WriteCount("key-a"), "a stopped instance writes nothing")

	var rejected int
	events, err := env.s.store.AccountExecution().ListAudit(env.key("58000903"))
	require.NoError(t, err)
	for _, e := range events {
		if e.Event == store.AccountAuditWriteRejected {
			rejected++
		}
	}
	assert.Equal(t, 2, rejected, "the late place and cancel are audited")
}

// AC-11 through the exchange endpoint: a key revision that funds another
// account revokes the old eligibility, keeps history, and the trader comes
// back only under the new account.
func TestExchangeCredentialRevisionMovesTraderToTheNewAccount(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "exchange-a", "key-old", 58000903, "gate")
	env.addTrader(authorityAPIUser, "trader-a", ex.ID, "A")
	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-a").Code)
	waitAPIRunning(t, env.s, "trader-a")
	oldAdapter := underlying(t, env.s, "trader-a")
	oldKey := env.key("58000903")
	order := &store.TraderOrder{
		TraderID: "trader-a", ExchangeID: ex.ID, ExchangeType: "gate", ExchangeOrderID: "order-old",
		Symbol: "BTCUSDT", Side: "BUY", Type: "MARKET", Status: "FILLED", Quantity: 1,
	}
	require.NoError(t, env.s.store.Order().CreateOrder(order))

	env.fake.SetAccount("key-new", 58000904)
	body := `{"exchanges":{"exchange-a":{"api_key":"key-new","secret_key":"secret-key-new"}}}`
	w := callHandlerAs(t, env.s.handleUpdateExchangeConfigs, authorityAPIUser, http.MethodPut, "/api/exchanges", body, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	row, err := env.s.store.Exchange().GetByID(authorityAPIUser, ex.ID)
	require.NoError(t, err)
	assert.Equal(t, env.key("58000904"), row.AccountKey, "the configuration now references the new account")
	old, err := env.s.store.AccountExecution().Get(oldKey)
	require.NoError(t, err)
	assert.Equal(t, store.AccountExecutionRevoked, old.Status)
	assert.Equal(t, "identity_changed", old.RevokedReason)
	require.ErrorIs(t, oldAdapter.CancelProtectiveOrder("123"), store.ErrExecutionStale, "the old account's instance is retired")

	waitAPIRunning(t, env.s, "trader-a")
	fresh, err := env.s.store.AccountExecution().Get(env.key("58000904"))
	require.NoError(t, err)
	assert.Equal(t, store.AccountExecutionGranted, fresh.Status)
	assert.Equal(t, "trader-a", fresh.TraderID)
	assert.Equal(t, int64(1), fresh.Epoch, "the new account starts its own epoch sequence")

	var kept store.TraderOrder
	require.NoError(t, env.s.store.GormDB().Where("exchange_order_id = ?", "order-old").First(&kept).Error)
	assert.Equal(t, "trader-a", kept.TraderID, "history is not rewritten")
	assert.Equal(t, ex.ID, kept.ExchangeID)
}

// AC-12: a missing lock directory refuses the start with an alert-worthy
// response and leaves no grant; repeating never falls back to a local lock.
func TestStartTraderRefusesWhenLockDirectoryUnavailable(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
	env.addTrader(authorityAPIUser, "trader-a", ex.ID, "A")
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", filepath.Join(t.TempDir(), "not-mounted"))

	for attempt := 0; attempt < 2; attempt++ {
		w := startTraderAs(t, env.s, authorityAPIUser, "trader-a")
		require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "ACCOUNT_LOCK_UNAVAILABLE")
		assert.Empty(t, executionRows(t, env.s), "attempt %d left no grant", attempt)
		instance, err := env.s.traderManager.GetTrader("trader-a")
		require.NoError(t, err)
		assert.False(t, instance.GetStatus()["is_running"].(bool))
	}
	assert.Zero(t, env.fake.WriteCount("key-a"))
	row, err := env.s.store.Exchange().GetByID(authorityAPIUser, ex.ID)
	require.NoError(t, err)
	assert.NotEmpty(t, row.AccountKey, "the identity was proven before the lock was needed")
}

func TestAccountBusyMessageNamesTheOccupantOnlyWhenAllowed(t *testing.T) {
	assert.Contains(t, accountBusyMessage("zh", "短线"), "短线")
	assert.Contains(t, accountBusyMessage("en", "Short"), "Short")
	for _, lang := range []string{"zh", "en"} {
		assert.NotContains(t, accountBusyMessage(lang, ""), "「")
		assert.NotContains(t, accountBusyMessage(lang, ""), "%")
	}
	assert.NotEqual(t, accountBusyMessage("zh", "短线"), accountBusyMessage("en", "短线"))
}
