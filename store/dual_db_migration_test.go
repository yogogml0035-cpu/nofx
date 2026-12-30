package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"nofx/crypto"
	"nofx/logger"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type credFingerprint struct {
	table string
	id    string
	field string
	hash  string
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func captureCredFingerprints(t *testing.T, db *gorm.DB) []credFingerprint {
	t.Helper()
	var out []credFingerprint
	type exRow struct {
		ID                      string `gorm:"column:id"`
		APIKey                  string `gorm:"column:api_key"`
		SecretKey               string `gorm:"column:secret_key"`
		Passphrase              string `gorm:"column:passphrase"`
		AsterPrivateKey         string `gorm:"column:aster_private_key"`
		LighterPrivateKey       string `gorm:"column:lighter_private_key"`
		LighterAPIKeyPrivateKey string `gorm:"column:lighter_api_key_private_key"`
	}
	var exRows []exRow
	require.NoError(t, db.Raw(`SELECT id, api_key, secret_key, passphrase, aster_private_key, lighter_private_key, lighter_api_key_private_key FROM exchanges ORDER BY id ASC`).Scan(&exRows).Error)
	for _, r := range exRows {
		out = append(out,
			credFingerprint{"exchanges", r.ID, "api_key", sha256Hex(r.APIKey)},
			credFingerprint{"exchanges", r.ID, "secret_key", sha256Hex(r.SecretKey)},
			credFingerprint{"exchanges", r.ID, "passphrase", sha256Hex(r.Passphrase)},
			credFingerprint{"exchanges", r.ID, "aster_private_key", sha256Hex(r.AsterPrivateKey)},
			credFingerprint{"exchanges", r.ID, "lighter_private_key", sha256Hex(r.LighterPrivateKey)},
			credFingerprint{"exchanges", r.ID, "lighter_api_key_private_key", sha256Hex(r.LighterAPIKeyPrivateKey)},
		)
	}
	type modelRow struct {
		ID     string `gorm:"column:id"`
		APIKey string `gorm:"column:api_key"`
	}
	var mRows []modelRow
	require.NoError(t, db.Raw(`SELECT id, api_key FROM ai_models ORDER BY id ASC`).Scan(&mRows).Error)
	for _, r := range mRows {
		out = append(out, credFingerprint{"ai_models", r.ID, "api_key", sha256Hex(r.APIKey)})
	}
	return out
}

func seedLegacyDualDBFixture(t *testing.T, db *gorm.DB, secretPrefix string) (map[string]string, int64) {
	t.Helper()
	t.Setenv("DATA_ENCRYPTION_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	rsaPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	t.Setenv("RSA_PRIVATE_KEY", string(rsaPEM))
	svc, err := crypto.NewCryptoService()
	require.NoError(t, err)
	crypto.SetGlobalCryptoService(svc)
	t.Cleanup(func() { crypto.SetGlobalCryptoService(nil) })
	secrets := map[string]string{
		"gate_api_key":     secretPrefix + "-GATE-API-KEY-VAL",
		"gate_secret_key":  secretPrefix + "-GATE-SECRET-KEY-VAL",
		"okx_passphrase":   secretPrefix + "-OKX-PASSPHRASE-VAL",
		"aster_priv_key":   secretPrefix + "-ASTER-PRIV-VAL",
		"lighter_priv_key": secretPrefix + "-LIGHTER-PRIV-VAL",
		"lighter_api_key":  secretPrefix + "-LIGHTER-API-VAL",
		"model_api_key":    secretPrefix + "-MODEL-API-KEY-VAL",
	}

	// Clean any prior fixture rows on disposable PG runs.
	for _, stmt := range []string{
		`DELETE FROM trader_fill_legs WHERE exchange_id = 'ex-dual-32'`,
		`DELETE FROM trader_fills WHERE exchange_id = 'ex-dual-32'`,
		`DELETE FROM trader_orders WHERE exchange_id = 'ex-dual-32'`,
		`DELETE FROM trader_equity_snapshots WHERE trader_id IN ('tr-32-run','tr-32-stop','tr-32-conflict')`,
		`DELETE FROM decision_records WHERE trader_id IN ('tr-32-run','tr-32-stop','tr-32-conflict')`,
		`DELETE FROM recovery_conflicts WHERE user_id = 'u-dual-32'`,
		`DELETE FROM recovery_states WHERE user_id = 'u-dual-32'`,
		`DELETE FROM account_execution WHERE user_id = 'u-dual-32'`,
		`DELETE FROM execution_intents WHERE account_key = 'acct-dual-32'`,
		`DELETE FROM trader_contribution_snapshots WHERE account_key = 'acct-dual-32'`,
		`DELETE FROM action_proposals WHERE user_id = 'u-dual-32'`,
		`DELETE FROM traders WHERE user_id = 'u-dual-32'`,
		`DELETE FROM strategies WHERE user_id = 'u-dual-32'`,
		`DELETE FROM ai_models WHERE user_id = 'u-dual-32'`,
		`DELETE FROM exchanges WHERE user_id = 'u-dual-32'`,
		`DELETE FROM users WHERE id = 'u-dual-32'`,
		`DELETE FROM strategy_config_backup WHERE strategy_id IN ('st-32-ai','st-32-grid')`,
		`DELETE FROM schema_migrations`,
	} {
		_ = db.Exec(stmt).Error
	}

	require.NoError(t, db.Exec(`INSERT INTO users (id, email, password_hash) VALUES ('u-dual-32', 'dual32@example.test', 'hash-32')`).Error)
	require.NoError(t, db.Create(&Exchange{
		ID: "ex-dual-32", UserID: "u-dual-32", ExchangeType: "gate", AccountName: "acct-32",
		Name: "Gate 32", Type: "cex", Enabled: true, AccountKey: "acct-dual-32",
		APIKey:                  crypto.EncryptedString(secrets["gate_api_key"]),
		SecretKey:               crypto.EncryptedString(secrets["gate_secret_key"]),
		Passphrase:              crypto.EncryptedString(secrets["okx_passphrase"]),
		AsterPrivateKey:         crypto.EncryptedString(secrets["aster_priv_key"]),
		LighterPrivateKey:       crypto.EncryptedString(secrets["lighter_priv_key"]),
		LighterAPIKeyPrivateKey: crypto.EncryptedString(secrets["lighter_api_key"]),
	}).Error)
	require.NoError(t, db.Create(&AIModel{
		ID: "m-dual-32", UserID: "u-dual-32", Name: "Model 32", Provider: "openai",
		Enabled: true, APIKey: crypto.EncryptedString(secrets["model_api_key"]),
		CustomModelName: "gpt-4o", APIProtocol: "openai_chat_completions",
	}).Error)

	// Legacy v1 strategy configs (AI with market_context + Grid without schema_version).
	aiCfg := `{"strategy_type":"ai_trading","ai_config":{"coin_source":{"static_coins":["BTCUSDT"]},"market_context":{"overview":true,"fear_greed":false,"news_sentiment":true}}}`
	gridCfg := `{"strategy_type":"grid_trading","grid_config":{"symbol":"BTCUSDT","grid_count":6,"total_investment":100,"leverage":2}}`
	require.NoError(t, db.Exec(`INSERT INTO strategies (id, user_id, name, config, version, created_at, updated_at) VALUES
		('st-32-ai', 'u-dual-32', 'AI 32', ?, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
		('st-32-grid', 'u-dual-32', 'Grid 32', ?, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`,
		aiCfg, gridCfg).Error)

	// Ensure legacy is_running column exists and seed clean-running, clean-stopped, and conflict rows.
	legacy, err := hasLegacyRunningColumn(db)
	require.NoError(t, err)
	if !legacy {
		require.NoError(t, db.Exec(`ALTER TABLE traders ADD COLUMN is_running BOOLEAN NOT NULL DEFAULT false`).Error)
	}
	require.NoError(t, db.Exec(`INSERT INTO traders
		(id, user_id, name, ai_model_id, exchange_id, strategy_id, initial_balance,
		 desired_state, runtime_status, reason, run_strategy_version,
		 is_running, last_stopped_at, last_stop_reason, created_at, updated_at)
		VALUES
		('tr-32-run', 'u-dual-32', 'Runner32', 'm-dual-32', 'ex-dual-32', 'st-32-ai', 1000, '', '', '', 0, true, NULL, '', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
		('tr-32-stop', 'u-dual-32', 'Stopped32', 'm-dual-32', 'ex-dual-32', 'st-32-grid', 500, '', '', '', 0, false, CURRENT_TIMESTAMP, 'manual', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
		('tr-32-conflict', 'u-dual-32', 'Conflict32', 'm-dual-32', 'ex-dual-32', 'st-32-ai', 1000, '', '', '', 0, true, CURRENT_TIMESTAMP, 'manual', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`).Error)

	baseMs := int64(1767000000120)
	require.NoError(t, db.Create(&TraderOrder{
		TraderID: "tr-32-run", ExchangeID: "ex-dual-32", ExchangeType: "gate",
		ExchangeOrderID: "ord-32-1", Symbol: "BTCUSDT", Side: "SELL", Type: "MARKET",
		Quantity: 5, Price: 50000, Status: "FILLED", AccountKey: "acct-dual-32", CreatedAt: baseMs,
	}).Error)
	var ord TraderOrder
	require.NoError(t, db.Where("exchange_id = ? AND exchange_order_id = ?", "ex-dual-32", "ord-32-1").First(&ord).Error)
	require.NoError(t, db.Create(&TraderFill{
		TraderID: "tr-32-run", ExchangeID: "ex-dual-32", ExchangeType: "gate",
		OrderID: ord.ID, ExchangeOrderID: "ord-32-1", ExchangeTradeID: "trd-32-rev",
		Symbol: "BTCUSDT", Side: "SELL", Price: 50000, Quantity: 2, QuoteQuantity: 100000,
		Commission: 0.04, CommissionAsset: "USDT", RealizedPnL: 3, CreatedAt: baseMs, AccountKey: "acct-dual-32",
	}).Error)
	require.NoError(t, db.Create(&TraderFill{
		TraderID: "tr-32-run", ExchangeID: "ex-dual-32", ExchangeType: "gate",
		OrderID: ord.ID, ExchangeOrderID: "ord-32-1", ExchangeTradeID: "trd-32-rev-open",
		Symbol: "BTCUSDT", Side: "SELL", Price: 50000, Quantity: 3, QuoteQuantity: 150000,
		Commission: 0.06, CommissionAsset: "USDT", RealizedPnL: 0, CreatedAt: baseMs + 1, AccountKey: "acct-dual-32",
	}).Error)
	require.NoError(t, db.Create(&EquitySnapshot{
		TraderID: "tr-32-run", Timestamp: time.UnixMilli(baseMs).UTC(), TotalEquity: 1005,
	}).Error)
	require.NoError(t, db.Create(&DecisionRecordDB{
		TraderID: "tr-32-run", CycleNumber: 1, Timestamp: time.UnixMilli(baseMs).UTC(), Decisions: "[]",
	}).Error)
	return secrets, baseMs
}

func assertDualDBPostMigration(t *testing.T, observer *Store, credsBefore []credFingerprint, secrets map[string]string, logBuf *bytes.Buffer, baseMs int64) {
	t.Helper()
	// 1. All registered migrations recorded exactly once.
	missing, err := observer.MissingMigrations()
	require.NoError(t, err)
	assert.Empty(t, missing, "every registered migration must carry a completion marker")
	for _, id := range RegisteredMigrationIDs() {
		var count int64
		require.NoError(t, observer.GormDB().Table("schema_migrations").Where("id = ?", id).Count(&count).Error)
		assert.Equal(t, int64(1), count, "migration %s marker count must be 1", id)
	}

	// 2. Row counts and snapshots intact from independent connection.
	for table, wantMin := range map[string]int64{
		"strategies":              2,
		"strategy_config_backup":  2,
		"traders":                 3,
		"trader_orders":           1,
		"trader_fills":            2,
		"trader_equity_snapshots": 1,
		"decision_records":        1,
		"exchanges":               1,
		"ai_models":               1,
	} {
		var got int64
		require.NoError(t, observer.GormDB().Table(table).Count(&got).Error, "table %s", table)
		assert.GreaterOrEqual(t, got, wantMin, "table %s row count dropped", table)
	}

	// 3. Indexes present on both SQLite and PostgreSQL.
	expectedIndexes := []string{
		"idx_orders_exchange_unique",
		"idx_fills_exchange_unique",
		"idx_funding_flow_unique",
		"idx_fill_legs_trade",
		"idx_recalc_pending",
		"idx_recalc_pending_unique",
		"idx_orders_account",
		"idx_fills_account",
		"idx_fills_position",
	}
	for _, idx := range expectedIndexes {
		var count int64
		if observer.DBType() == DBTypePostgres {
			require.NoError(t, observer.GormDB().Raw(
				`SELECT COUNT(*) FROM pg_indexes WHERE schemaname = current_schema() AND indexname = ?`, idx).Scan(&count).Error)
		} else {
			require.NoError(t, observer.GormDB().Raw(
				`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, idx).Scan(&count).Error)
		}
		assert.Equal(t, int64(1), count, "missing index %s on %s", idx, observer.DBType())
	}

	// 4. Cross-references intact (fill -> order, trader -> strategy/exchange).
	var brokenFills int64
	require.NoError(t, observer.GormDB().Raw(`SELECT COUNT(*) FROM trader_fills f LEFT JOIN trader_orders o ON o.id = f.order_id WHERE f.exchange_id = 'ex-dual-32' AND o.id IS NULL`).Scan(&brokenFills).Error)
	assert.Zero(t, brokenFills)

	// 5. Strategy v2 conversion verified.
	var aiRow, gridRow Strategy
	require.NoError(t, observer.GormDB().Where("id = ?", "st-32-ai").First(&aiRow).Error)
	require.NoError(t, observer.GormDB().Where("id = ?", "st-32-grid").First(&gridRow).Error)
	aiParsed, err := ParseStrategyConfigV2([]byte(aiRow.Config))
	require.NoError(t, err)
	assert.Equal(t, []string{"overview", "btc_social", "btc_news", "gate_announcements"}, aiParsed.MarketReference)
	assert.Equal(t, int64(1), aiRow.Version)
	gridParsed, err := ParseStrategyConfigV2([]byte(gridRow.Config))
	require.NoError(t, err)
	assert.Empty(t, gridParsed.MarketReference)
	assert.Equal(t, int64(1), gridRow.Version)

	// 6. AC-05 conflict & AC-06 unproven version verified.
	readTrader := func(id string) Trader {
		var tr Trader
		require.NoError(t, observer.GormDB().Where("id = ?", id).First(&tr).Error)
		return tr
	}
	running := readTrader("tr-32-run")
	assert.Equal(t, TraderDesiredRunning, running.DesiredState)
	assert.Equal(t, TraderRuntimeRecovering, running.RuntimeStatus)
	assert.Zero(t, running.RunStrategyVersion, "legacy running trader has unproven version")

	stopped := readTrader("tr-32-stop")
	assert.Equal(t, TraderDesiredStopped, stopped.DesiredState)
	assert.Equal(t, TraderRuntimeStopped, stopped.RuntimeStatus)

	conflict := readTrader("tr-32-conflict")
	assert.Equal(t, TraderDesiredStopped, conflict.DesiredState, "conflict must never wake as running")
	assert.Equal(t, TraderRuntimeRestricted, conflict.RuntimeStatus)
	assert.Equal(t, TraderRuntimeStateMigrationReviewReason, conflict.Reason)

	var legacyFlagKept int64
	require.NoError(t, observer.GormDB().Raw(`SELECT COUNT(*) FROM traders WHERE id = 'tr-32-conflict' AND is_running = ?`, true).Scan(&legacyFlagKept).Error)
	assert.Equal(t, int64(1), legacyFlagKept, "raw legacy is_running flag preserved as evidence")

	conflicts, err := observer.Recovery().ListOpenConflictsByUser("u-dual-32")
	require.NoError(t, err)
	kinds := map[string]bool{}
	for _, c := range conflicts {
		kinds[c.ConflictKind] = true
		assert.True(t, c.AutonomousWritesPaused)
	}
	assert.True(t, kinds[RecoveryConflictVersionUnverified], "unproven running version must open version_unverified conflict")
	assert.True(t, kinds[RecoveryConflictLegacyFlag], "conflicting legacy flag must open legacy_flag_conflict conflict")

	// No account_execution row was granted by migration alone.
	var grants int64
	require.NoError(t, observer.GormDB().Table("account_execution").Where("user_id = ?", "u-dual-32").Count(&grants).Error)
	assert.Zero(t, grants)

	// 7. AC-07 legacy in-memory proposal absent and refused.
	_, propErr := observer.ActionProposal().GetForUser(context.Background(), "u-dual-32", "legacy-mem-proposal-32")
	assert.ErrorIs(t, propErr, ErrProposalNotFound)
	_, _, confirmErr := observer.ActionProposal().Confirm(context.Background(), "u-dual-32", "legacy-mem-proposal-32", "confirm", time.Now().UTC(), nil, nil)
	assert.ErrorIs(t, confirmErr, ErrProposalNotFound)

	// 8. AC-12 credential preservation + decryptability + zero plaintext secrets in logs.
	credsAfter := captureCredFingerprints(t, observer.GormDB())
	assert.Equal(t, credsBefore, credsAfter, "raw encrypted credentials must remain identical across migration")
	exRead, err := observer.Exchange().GetByID("u-dual-32", "ex-dual-32")
	require.NoError(t, err)
	require.NotNil(t, exRead)
	assert.Equal(t, secrets["gate_api_key"], string(exRead.APIKey))
	assert.Equal(t, secrets["gate_secret_key"], string(exRead.SecretKey))
	assert.Equal(t, secrets["okx_passphrase"], string(exRead.Passphrase))
	assert.Equal(t, secrets["aster_priv_key"], string(exRead.AsterPrivateKey))
	assert.Equal(t, secrets["lighter_priv_key"], string(exRead.LighterPrivateKey))
	assert.Equal(t, secrets["lighter_api_key"], string(exRead.LighterAPIKeyPrivateKey))
	modelRead, err := observer.AIModel().GetOwned("u-dual-32", "m-dual-32")
	require.NoError(t, err)
	require.NotNil(t, modelRead)
	assert.Equal(t, secrets["model_api_key"], string(modelRead.APIKey))
	logText := logBuf.String()
	for name, secret := range secrets {
		assert.NotContains(t, logText, secret, "migration log leaked secret %s", name)
	}

	// 9. AC-04 reconstruction (provable pair vs unprovable gaps).
	unproven, err := observer.EvidenceLedger().ReconstructLegacyReversals("ex-dual-32", "acct-dual-32", map[string]RawFill{})
	require.NoError(t, err)
	assert.Empty(t, unproven.Reconstructed)
	require.Len(t, unproven.Gaps, 1)
	assert.Equal(t, "missing_raw_trade", unproven.Gaps[0].Reason)

	rawTrades := map[string]RawFill{
		"trd-32-rev": {
			ExchangeID: "ex-dual-32", AccountKey: "acct-dual-32", Symbol: "BTCUSDT",
			ExchangeOrderID: "ord-32-1", ExchangeTradeID: "trd-32-rev", Side: "SELL",
			Price: 50000, RawPrice: "50000", RawQuantity: "5", RawFee: "-0.10", FeeSign: -1,
			ExecTimeNs: baseMs * int64(time.Millisecond),
		},
	}
	rebuilt, err := observer.EvidenceLedger().ReconstructLegacyReversals("ex-dual-32", "acct-dual-32", rawTrades)
	require.NoError(t, err)
	require.Len(t, rebuilt.Reconstructed, 1)
	assert.Equal(t, "close_long", rebuilt.Reconstructed[0].CloseAction)
	assert.Equal(t, "open_short", rebuilt.Reconstructed[0].OpenAction)

	baseFill, err := observer.Order().GetFillByExchangeTradeID("ex-dual-32", "trd-32-rev")
	require.NoError(t, err)
	require.NotNil(t, baseFill)
	assert.Equal(t, 2, baseFill.LegCount)
	legs, err := observer.EvidenceLedger().ListFillLegs(baseFill.ID)
	require.NoError(t, err)
	require.Len(t, legs, 2)
	assert.Equal(t, "-0.04", legs[0].RawFee)
	assert.Equal(t, "-0.06", legs[1].RawFee)
	openPreserved, err := observer.Order().GetFillByExchangeTradeID("ex-dual-32", "trd-32-rev-open")
	require.NoError(t, err)
	require.NotNil(t, openPreserved, "legacy -open row must stay preserved as raw evidence")

	// Rerun reconstruction: idempotent.
	rerun, err := observer.EvidenceLedger().ReconstructLegacyReversals("ex-dual-32", "acct-dual-32", rawTrades)
	require.NoError(t, err)
	assert.Empty(t, rerun.Reconstructed)
	assert.Equal(t, 1, rerun.AlreadyReconstructed)

	// 10. AC-01 rerun idempotency: post-migration stop is never overwritten.
	require.NoError(t, observer.Trader().MarkStopped("u-dual-32", "tr-32-run", TraderStopReasonManual))
	require.NoError(t, observer.RunMigrations())
	afterRerun := readTrader("tr-32-run")
	assert.Equal(t, TraderDesiredStopped, afterRerun.DesiredState)
	assert.Equal(t, TraderRuntimeStopped, afterRerun.RuntimeStatus)
}

func runLogCapture(t *testing.T, fn func()) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	origOut := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w
	origLogOut := logger.Log.Out
	logger.Log.SetOutput(w)
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, r)
		close(done)
	}()
	defer func() {
		_ = w.Close()
		os.Stdout = origOut
		logger.Log.SetOutput(origLogOut)
		<-done
		_ = r.Close()
	}()
	fn()
	return &buf
}

func TestDualDBMigrationChecklistSQLite(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy.db")
	st, err := New(dbPath)
	require.NoError(t, err)
	secrets, baseMs := seedLegacyDualDBFixture(t, st.GormDB(), "SQLITE32")
	credsBefore := captureCredFingerprints(t, st.GormDB())
	require.NoError(t, st.Close())

	// File-level backup before migration.
	backupPath := filepath.Join(dir, "legacy.backup.db")
	rawBackup, err := os.ReadFile(dbPath)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(backupPath, rawBackup, 0o600))

	var migrated *Store
	logBuf := runLogCapture(t, func() {
		migrated, err = New(dbPath)
		require.NoError(t, err)
	})
	t.Cleanup(func() { _ = migrated.Close() })

	// Second independent connection verifies the complete checklist.
	observer, err := New(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = observer.Close() })

	// Clean post-migration state (before ReconstructLegacyReversals writes trader_fill_legs)
	// must remain rollback-safe.
	safety, err := CheckRollbackSafety(observer.GormDB())
	require.NoError(t, err)
	assert.True(t, safety.SafeToRollback)
	assert.Equal(t, "rollback_to_backup", safety.Action)

	assertDualDBPostMigration(t, observer, credsBefore, secrets, logBuf, baseMs)

	// AC-11 forward-repair guard: once reconstructed fill legs or execution intents exist,
	// rollback and backup restore are forbidden.
	safety, err = CheckRollbackSafety(observer.GormDB())
	require.NoError(t, err)
	assert.False(t, safety.SafeToRollback)
	assert.Equal(t, "forward_repair_only", safety.Action)
	assert.Equal(t, int64(2), safety.NewWrites["trader_fill_legs"])

	_, _, err = observer.ExecutionIntent().Prepare(&ExecutionIntent{
		AccountKey: "acct-dual-32", ActionID: "act-32-new", Symbol: "BTCUSDT", Side: "LONG",
		Action: "open_long", Cause: "manual", AuthorizationMode: "manual",
	})
	require.NoError(t, err)
	safety, err = CheckRollbackSafety(observer.GormDB())
	require.NoError(t, err)
	assert.False(t, safety.SafeToRollback)
	assert.Equal(t, "forward_repair_only", safety.Action)
	assert.Equal(t, int64(2), safety.NewWrites["trader_fill_legs"])
	assert.Equal(t, int64(1), safety.NewWrites["execution_intents"])

	_, err = RestoreStrategyConfigBackup(observer.GormDB(), strategyV2MigrationID)
	require.ErrorIs(t, err, ErrForwardRepairRequired)
	var keptIntents int64
	require.NoError(t, observer.GormDB().Table("execution_intents").Where("action_id = ?", "act-32-new").Count(&keptIntents).Error)
	assert.Equal(t, int64(1), keptIntents, "forward-repair guard must preserve new writes")

	// Backup restore check on pre-write copy.
	restoredPath := filepath.Join(dir, "restored.db")
	require.NoError(t, os.WriteFile(restoredPath, rawBackup, 0o600))
	restored, err := New(restoredPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = restored.Close() })
	missing, err := restored.MissingMigrations()
	require.NoError(t, err)
	assert.Empty(t, missing)
}

func TestDualDBMigrationChecklistPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL dual-db checklist test skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	cfg := DBConfig{
		Type: DBTypePostgres, Host: host, Port: port, User: os.Getenv("NOFX_TEST_PG_USER"),
		Password: os.Getenv("NOFX_TEST_PG_PASSWORD"), DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
	// AC-01 backup & restore + AC-11 forward-repair guard on PG16 using an isolated DB.
	restoredDB := cfg.DBName + "_dual32"
	admin, err := NewWithConfig(cfg)
	require.NoError(t, err)
	require.NoError(t, admin.GormDB().Exec(`DROP DATABASE IF EXISTS `+restoredDB).Error)
	require.NoError(t, admin.GormDB().Exec(`CREATE DATABASE `+restoredDB).Error)
	t.Cleanup(func() {
		_, _ = admin.GormDB().Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ? AND pid <> pg_backend_pid()`, restoredDB).Rows()
		_ = admin.GormDB().Exec(`DROP DATABASE IF EXISTS ` + restoredDB).Error
		_ = admin.Close()
	})

	isoCfg := cfg
	isoCfg.DBName = restoredDB
	st, err := NewWithConfig(isoCfg)
	require.NoError(t, err)
	secrets, baseMs := seedLegacyDualDBFixture(t, st.GormDB(), "PG32")
	credsBefore := captureCredFingerprints(t, st.GormDB())
	require.NoError(t, st.Close())

	var migrated *Store
	logBuf := runLogCapture(t, func() {
		migrated, err = NewWithConfig(isoCfg)
		require.NoError(t, err)
	})
	t.Cleanup(func() { _ = migrated.Close() })

	// Second independent PostgreSQL connection verifies the complete checklist.
	observer, err := NewWithConfig(isoCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = observer.Close() })

	// AC-01 strategy backup/restore works on clean post-migration state before any new write
	// (including ReconstructLegacyReversals writing trader_fill_legs).
	safety, err := CheckRollbackSafety(observer.GormDB())
	require.NoError(t, err)
	assert.True(t, safety.SafeToRollback)
	assert.Equal(t, "rollback_to_backup", safety.Action)
	restoredCount, err := RestoreStrategyConfigBackup(observer.GormDB(), strategyV2MigrationID)
	require.NoError(t, err)
	assert.Equal(t, int64(2), restoredCount)
	require.NoError(t, observer.RunMigrations())

	assertDualDBPostMigration(t, observer, credsBefore, secrets, logBuf, baseMs)

	// AC-11 forward-repair guard: reconstructed fill legs and execution intents forbid rollback.
	safety, err = CheckRollbackSafety(observer.GormDB())
	require.NoError(t, err)
	assert.False(t, safety.SafeToRollback)
	assert.Equal(t, "forward_repair_only", safety.Action)
	assert.Equal(t, int64(2), safety.NewWrites["trader_fill_legs"])

	_, _, err = observer.ExecutionIntent().Prepare(&ExecutionIntent{
		AccountKey: "acct-dual-32", ActionID: "act-32-pg-new", Symbol: "BTCUSDT", Side: "LONG",
		Action: "open_long", Cause: "manual", AuthorizationMode: "manual",
	})
	require.NoError(t, err)
	safety, err = CheckRollbackSafety(observer.GormDB())
	require.NoError(t, err)
	assert.False(t, safety.SafeToRollback)
	assert.Equal(t, "forward_repair_only", safety.Action)
	assert.Equal(t, int64(2), safety.NewWrites["trader_fill_legs"])
	assert.Equal(t, int64(1), safety.NewWrites["execution_intents"])
	_, err = RestoreStrategyConfigBackup(observer.GormDB(), strategyV2MigrationID)
	require.ErrorIs(t, err, ErrForwardRepairRequired)
}

func TestLegacyReversalReconstructionGapsAndNoZeroFabrication(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "legacy-recon.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	baseMs := int64(1767000100000)

	seedPair := func(baseID, orderID, symbol, side string, price, qty1, qty2, fee1, fee2 float64, offsetMs int64, openPnL float64) {
		require.NoError(t, st.GormDB().Create(&TraderFill{
			TraderID: "t1", ExchangeID: "ex-r", ExchangeType: "gate", ExchangeOrderID: orderID,
			ExchangeTradeID: baseID, Symbol: symbol, Side: side, Price: price, Quantity: qty1,
			Commission: fee1, CommissionAsset: "USDT", RealizedPnL: 1, CreatedAt: baseMs,
		}).Error)
		require.NoError(t, st.GormDB().Create(&TraderFill{
			TraderID: "t1", ExchangeID: "ex-r", ExchangeType: "gate", ExchangeOrderID: orderID,
			ExchangeTradeID: baseID + "-open", Symbol: symbol, Side: side, Price: price, Quantity: qty2,
			Commission: fee2, CommissionAsset: "USDT", RealizedPnL: openPnL, CreatedAt: baseMs + offsetMs,
		}).Error)
	}

	seedPair("ok-buy", "o-1", "ETHUSDT", "BUY", 2000, 1.5, 2.5, 0.3, 0.5, 1, 0)
	seedPair("bad-qty", "o-2", "ETHUSDT", "SELL", 2000, 1, 2, 0.1, 0.2, 1, 0)
	seedPair("bad-fee", "o-3", "ETHUSDT", "SELL", 2000, 2, 3, 0.1, 0.2, 1, 0)
	seedPair("no-raw-fee", "o-4", "ETHUSDT", "SELL", 2000, 2, 3, 0, 0, 1, 0)
	seedPair("bad-offset", "o-5", "ETHUSDT", "SELL", 2000, 2, 3, 0.1, 0.2, 5, 0)
	require.NoError(t, st.GormDB().Create(&TraderFill{
		TraderID: "t1", ExchangeID: "ex-r", ExchangeType: "gate", ExchangeOrderID: "o-orphan",
		ExchangeTradeID: "orphan-open", Symbol: "ETHUSDT", Side: "BUY", Price: 2000, Quantity: 1,
		Commission: 0.1, CreatedAt: baseMs + 1,
	}).Error)

	raws := map[string]RawFill{
		"ok-buy": {
			ExchangeID: "ex-r", ExchangeOrderID: "o-1", ExchangeTradeID: "ok-buy", Symbol: "ETHUSDT", Side: "BUY",
			Price: 2000, RawPrice: "2000", RawQuantity: "4", RawFee: "-0.8", FeeSign: -1,
			ExecTimeNs: baseMs * int64(time.Millisecond),
		},
		"bad-qty": {
			ExchangeID: "ex-r", ExchangeOrderID: "o-2", ExchangeTradeID: "bad-qty", Symbol: "ETHUSDT", Side: "SELL",
			Price: 2000, RawPrice: "2000", RawQuantity: "4", RawFee: "-0.3", FeeSign: -1,
			ExecTimeNs: baseMs * int64(time.Millisecond),
		},
		"bad-fee": {
			ExchangeID: "ex-r", ExchangeOrderID: "o-3", ExchangeTradeID: "bad-fee", Symbol: "ETHUSDT", Side: "SELL",
			Price: 2000, RawPrice: "2000", RawQuantity: "5", RawFee: "-0.9", FeeSign: -1,
			ExecTimeNs: baseMs * int64(time.Millisecond),
		},
		"no-raw-fee": {
			ExchangeID: "ex-r", ExchangeOrderID: "o-4", ExchangeTradeID: "no-raw-fee", Symbol: "ETHUSDT", Side: "SELL",
			Price: 2000, RawPrice: "2000", RawQuantity: "5", RawFee: "", FeeSign: -1,
			ExecTimeNs: baseMs * int64(time.Millisecond),
		},
		"bad-offset": {
			ExchangeID: "ex-r", ExchangeOrderID: "o-5", ExchangeTradeID: "bad-offset", Symbol: "ETHUSDT", Side: "SELL",
			Price: 2000, RawPrice: "2000", RawQuantity: "5", RawFee: "-0.3", FeeSign: -1,
			ExecTimeNs: baseMs * int64(time.Millisecond),
		},
	}

	report, err := st.EvidenceLedger().ReconstructLegacyReversals("ex-r", "", raws)
	require.NoError(t, err)
	require.Len(t, report.Reconstructed, 1)
	assert.Equal(t, "ok-buy", report.Reconstructed[0].BaseTradeID)
	assert.Equal(t, "close_short", report.Reconstructed[0].CloseAction)
	assert.Equal(t, "open_long", report.Reconstructed[0].OpenAction)

	reasons := map[string]string{}
	for _, g := range report.Gaps {
		reasons[fmt.Sprintf("%s|%s", g.BaseTradeID, g.OpenTradeID)] = g.Reason
	}
	assert.Equal(t, "quantity_mismatch", reasons["bad-qty|bad-qty-open"])
	assert.Equal(t, "fee_mismatch", reasons["bad-fee|bad-fee-open"])
	assert.Equal(t, "incomplete_raw_trade", reasons["no-raw-fee|no-raw-fee-open"])
	assert.Equal(t, "time_offset_mismatch", reasons["bad-offset|bad-offset-open"])
	assert.Equal(t, "orphan_open_row", reasons["orphan|orphan-open"])
}

func TestCheckRollbackSafetyDetectsOmittedNewWriterTables(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		table  string
		insert func(t *testing.T, db *gorm.DB)
	}{
		{
			table: "trader_funding_entries",
			insert: func(t *testing.T, db *gorm.DB) {
				require.NoError(t, db.Create(&FundingEntry{
					ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", FlowID: "fl-1",
				}).Error)
			},
		},
		{
			table: "strategy_run_snapshots",
			insert: func(t *testing.T, db *gorm.DB) {
				require.NoError(t, db.Create(&StrategyRunSnapshot{
					StrategyID: "st-1", Version: 1, UserID: "u-1", Config: "{}", AdoptedAt: now,
				}).Error)
			},
		},
		{
			table: "protection_replacements",
			insert: func(t *testing.T, db *gorm.DB) {
				require.NoError(t, db.Create(&ProtectionReplacement{
					ID: "pr-1", IntentID: "int-1", Stage: "pending",
				}).Error)
			},
		},
		{
			table: "grid_execution_rounds",
			insert: func(t *testing.T, db *gorm.DB) {
				require.NoError(t, db.Create(&GridExecutionRound{
					RoundID: "rnd-1", AccountKey: "acct-1", TraderID: "tr-1", Status: "ok",
				}).Error)
			},
		},
		{
			table: "account_execution_audit",
			insert: func(t *testing.T, db *gorm.DB) {
				require.NoError(t, db.Create(&AccountExecutionAudit{
					AccountKey: "acct-1", Event: "grant", CreatedAt: now,
				}).Error)
			},
		},
		{
			table: "trader_fill_legs",
			insert: func(t *testing.T, db *gorm.DB) {
				require.NoError(t, db.Create(&TraderFillLeg{
					FillID: 1, ExchangeID: "ex-1", ExchangeTradeID: "trd-1", LegIndex: 0, Action: "close_long",
				}).Error)
			},
		},
		{
			table: "agent_task_events",
			insert: func(t *testing.T, db *gorm.DB) {
				require.NoError(t, db.Create(&AgentTaskEvent{
					TaskID: "task-1", Seq: 1, Attempt: 1, SourceSeq: 1, Type: "delta", Payload: "{}", SizeBytes: 2, CreatedAt: now,
				}).Error)
			},
		},
		{
			table: "grid_protection_checks",
			insert: func(t *testing.T, db *gorm.DB) {
				require.NoError(t, db.Create(&GridProtectionCheck{
					ActionID: "act-1", Symbol: "BTCUSDT", Side: "LONG", Status: "ok",
				}).Error)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.table, func(t *testing.T) {
			st, err := New(filepath.Join(t.TempDir(), "rollback-"+tc.table+".db"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })

			clean, err := CheckRollbackSafety(st.GormDB())
			require.NoError(t, err)
			require.True(t, clean.SafeToRollback, "fresh migrated store must start rollback-safe")

			tc.insert(t, st.GormDB())
			safety, err := CheckRollbackSafety(st.GormDB())
			require.NoError(t, err)
			assert.False(t, safety.SafeToRollback, "row in %s must forbid rollback", tc.table)
			assert.Equal(t, "forward_repair_only", safety.Action)
			assert.Equal(t, int64(1), safety.NewWrites[tc.table])
		})
	}
}

func TestOrderMigrationsPanicsOnUnknownDependency(t *testing.T) {
	noop := func(*gorm.DB) (int64, error) { return 0, nil }
	assert.PanicsWithValue(t, "store: migration m-child depends on unknown migration m-missing", func() {
		orderMigrations([]Migration{
			{ID: "m-child", After: []string{"m-missing"}, Run: noop},
		})
	})

	ordered := orderMigrations([]Migration{
		{ID: "m-child", After: []string{"m-parent"}, Run: noop},
		{ID: "m-parent", Run: noop},
	})
	require.Len(t, ordered, 2)
	assert.Equal(t, "m-parent", ordered[0].ID)
	assert.Equal(t, "m-child", ordered[1].ID)
}

func TestLegacyReversalReconstructionEdgeChecks(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "legacy-edges.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	baseMs := int64(1767000200000)

	seed := func(baseID, orderID, baseTrader, openTrader, baseAcct, openAcct, baseAsset, openAsset string) {
		require.NoError(t, st.GormDB().Create(&TraderFill{
			TraderID: baseTrader, ExchangeID: "ex-e", ExchangeType: "gate", AccountKey: baseAcct,
			ExchangeOrderID: orderID, ExchangeTradeID: baseID, Symbol: "ETHUSDT", Side: "BUY",
			Price: 2000, Quantity: 1.5, Commission: 0.3, CommissionAsset: baseAsset, RealizedPnL: 1, CreatedAt: baseMs,
		}).Error)
		require.NoError(t, st.GormDB().Create(&TraderFill{
			TraderID: openTrader, ExchangeID: "ex-e", ExchangeType: "gate", AccountKey: openAcct,
			ExchangeOrderID: orderID, ExchangeTradeID: baseID + "-open", Symbol: "ETHUSDT", Side: "BUY",
			Price: 2000, Quantity: 2.5, Commission: 0.5, CommissionAsset: openAsset, RealizedPnL: 0, CreatedAt: baseMs + 1,
		}).Error)
	}

	seed("neg-fee-pos-sign", "oe-1", "t1", "t1", "", "", "USDT", "USDT")
	seed("pos-fee-neg-sign", "oe-2", "t1", "t1", "", "", "USDT", "USDT")
	seed("db-asset-mismatch", "oe-3", "t1", "t1", "", "", "USDT", "BNB")
	seed("raw-asset-mismatch", "oe-4", "t1", "t1", "", "", "USDT", "USDT")
	seed("cross-trader", "oe-5", "t1", "t2", "", "", "USDT", "USDT")
	seed("cross-account", "oe-6", "t1", "t1", "acct-a", "acct-b", "USDT", "USDT")
	seed("raw-account-mismatch", "oe-7", "t1", "t1", "acct-a", "acct-a", "USDT", "USDT")
	seed("raw-exchange-mismatch", "oe-8", "t1", "t1", "", "", "USDT", "USDT")
	seed("rerun-mutate", "oe-9", "t1", "t1", "acct-r", "acct-r", "USDT", "USDT")

	mkRaw := func(id, orderID, acct, exID, rawFee, feeAsset string, feeSign int) RawFill {
		return RawFill{
			ExchangeID: exID, AccountKey: acct, ExchangeOrderID: orderID, ExchangeTradeID: id,
			Symbol: "ETHUSDT", Side: "BUY", Price: 2000, RawPrice: "2000", RawQuantity: "4",
			RawFee: rawFee, FeeSign: feeSign, FeeAsset: feeAsset, ExecTimeNs: baseMs * int64(time.Millisecond),
		}
	}

	raws := map[string]RawFill{
		"neg-fee-pos-sign":      mkRaw("neg-fee-pos-sign", "oe-1", "", "ex-e", "-0.8", "USDT", 1),
		"pos-fee-neg-sign":      mkRaw("pos-fee-neg-sign", "oe-2", "", "ex-e", "0.8", "USDT", -1),
		"db-asset-mismatch":     mkRaw("db-asset-mismatch", "oe-3", "", "ex-e", "-0.8", "USDT", -1),
		"raw-asset-mismatch":    mkRaw("raw-asset-mismatch", "oe-4", "", "ex-e", "-0.8", "BNB", -1),
		"cross-trader":          mkRaw("cross-trader", "oe-5", "", "ex-e", "-0.8", "USDT", -1),
		"cross-account":         mkRaw("cross-account", "oe-6", "acct-a", "ex-e", "-0.8", "USDT", -1),
		"raw-account-mismatch":  mkRaw("raw-account-mismatch", "oe-7", "acct-b", "ex-e", "-0.8", "USDT", -1),
		"raw-exchange-mismatch": mkRaw("raw-exchange-mismatch", "oe-8", "", "ex-other", "-0.8", "USDT", -1),
		"rerun-mutate":          mkRaw("rerun-mutate", "oe-9", "acct-r", "ex-e", "-0.8", "USDT", -1),
	}

	report, err := st.EvidenceLedger().ReconstructLegacyReversals("ex-e", "", raws)
	require.NoError(t, err)
	require.Len(t, report.Reconstructed, 1)
	assert.Equal(t, "rerun-mutate", report.Reconstructed[0].BaseTradeID)

	reasons := map[string]string{}
	for _, g := range report.Gaps {
		reasons[g.BaseTradeID] = g.Reason
	}
	assert.Equal(t, "fee_sign_mismatch", reasons["neg-fee-pos-sign"])
	assert.Equal(t, "fee_sign_mismatch", reasons["pos-fee-neg-sign"])
	assert.Equal(t, "commission_asset_mismatch", reasons["db-asset-mismatch"])
	assert.Equal(t, "commission_asset_mismatch", reasons["raw-asset-mismatch"])
	assert.Equal(t, "trader_mismatch", reasons["cross-trader"])
	assert.Equal(t, "account_mismatch", reasons["cross-account"])
	assert.Equal(t, "raw_account_mismatch", reasons["raw-account-mismatch"])
	assert.Equal(t, "raw_exchange_mismatch", reasons["raw-exchange-mismatch"])

	// Verify no legs were written for any rejected pair.
	for id := range reasons {
		fill, getErr := st.Order().GetFillByExchangeTradeID("ex-e", id)
		require.NoError(t, getErr)
		require.NotNil(t, fill)
		legs, legErr := st.EvidenceLedger().ListFillLegs(fill.ID)
		require.NoError(t, legErr)
		assert.Empty(t, legs, "rejected pair %s must not fabricate legs", id)
	}

	// Mutating raw fee sign on rerun must report existing_legs_conflict, not already=1.
	mutatedFee := map[string]RawFill{
		"rerun-mutate": mkRaw("rerun-mutate", "oe-9", "acct-r", "ex-e", "0.8", "USDT", 1),
	}
	rerunFee, err := st.EvidenceLedger().ReconstructLegacyReversals("ex-e", "acct-r", mutatedFee)
	require.NoError(t, err)
	assert.Zero(t, rerunFee.AlreadyReconstructed)
	require.Len(t, rerunFee.Gaps, 1)
	assert.Equal(t, "existing_legs_conflict", rerunFee.Gaps[0].Reason)

	// Mutating raw price on rerun (even within float tolerance via decimal drift) must also conflict.
	mutatedPrice := mkRaw("rerun-mutate", "oe-9", "acct-r", "ex-e", "-0.8", "USDT", -1)
	mutatedPrice.RawPrice = "2000.0000000000005"
	rerunPrice, err := st.EvidenceLedger().ReconstructLegacyReversals("ex-e", "acct-r", map[string]RawFill{
		"rerun-mutate": mutatedPrice,
	})
	require.NoError(t, err)
	assert.Zero(t, rerunPrice.AlreadyReconstructed)
	require.Len(t, rerunPrice.Gaps, 1)
	assert.Equal(t, "existing_legs_conflict", rerunPrice.Gaps[0].Reason)
}
