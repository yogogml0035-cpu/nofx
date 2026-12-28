package store

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sampleAudit(text string, at time.Time) *MarketReferenceAudit {
	sum := sha256.Sum256([]byte(text))
	return &MarketReferenceAudit{
		Selection:       []string{"gainers", "btc_news"},
		StrategyVersion: 7,
		CollectedAt:     at,
		SummaryHash:     hex.EncodeToString(sum[:]),
		SummaryText:     text,
		Items: map[string]MarketReferenceItemState{
			"gainers":  {Status: "ok", Source: "gate.futures.tickers", AsOf: &at, Ranks: map[string]int{"ETHUSDT": 14}, Trim: "captions"},
			"btc_news": {Status: "stale", Source: "gate.mcp.news", AsOf: &at},
		},
		Trimmed:       []string{"gainers"},
		TrimNotes:     []string{"gainers: secondary captions dropped"},
		Tokens:        321,
		RequestStatus: MarketRequestSent,
		Receipt:       "ok",
	}
}

// AC-16 (SQLite): a legacy table without the audit column is upgraded by the
// registered migration, the marker is recorded once, and the audit round-trips.
func TestDecisionMarketReferenceMigrationSQLite(t *testing.T) {
	path := t.TempDir() + "/decision_ref.db"
	st, err := New(path)
	require.NoError(t, err)
	require.True(t, st.GormDB().Migrator().HasColumn(&DecisionRecordDB{}, "MarketReferenceJSON"))
	var applied int64
	require.NoError(t, st.GormDB().Table("schema_migrations").Where("id = ?", decisionMarketReferenceMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied)
	// Rewind to the legacy shape: the column is gone and the marker is absent.
	require.NoError(t, st.GormDB().Exec("DELETE FROM schema_migrations WHERE id = ?", decisionMarketReferenceMigrationID).Error)
	require.NoError(t, st.GormDB().Exec("ALTER TABLE decision_records DROP COLUMN market_reference_json").Error)
	require.NoError(t, st.Close())

	// A fresh process runs the migration and records its marker.
	second, err := New(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })
	require.True(t, second.GormDB().Migrator().HasColumn(&DecisionRecordDB{}, "MarketReferenceJSON"))
	require.NoError(t, second.GormDB().Table("schema_migrations").Where("id = ?", decisionMarketReferenceMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied)

	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	audit := sampleAudit("## Market Reference\n- Gainers: #14 ETHUSDT +1.20% [candidate]\n", at)
	require.NoError(t, second.Decision().LogDecision(&DecisionRecord{TraderID: "t-11", CycleNumber: 1, RunID: 3, StrategyID: "s-1", StrategyVersion: 7, MarketReference: audit}))

	// A second connection reads the same audit back.
	third, err := New(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = third.Close() })
	records, err := third.Decision().GetLatestRecords("t-11", 5)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.NotNil(t, records[0].MarketReference)
	assert.Equal(t, audit, records[0].MarketReference)
	assert.Equal(t, int64(7), records[0].MarketReference.StrategyVersion)
	assert.Equal(t, int64(3), records[0].RunID)

	// The same migration does not run twice.
	require.NoError(t, third.RunMigrations())
	require.NoError(t, third.GormDB().Table("schema_migrations").Where("id = ?", decisionMarketReferenceMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied)
}

// AC-12: an old decision's audit is returned as written. A later live summary
// never rewrites it, and the record never claims the model adopted anything.
func TestDecisionMarketReferenceHistoryIsFrozen(t *testing.T) {
	st, err := New(t.TempDir() + "/decision_ref.db")
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	historical := sampleAudit("## Market Reference\n- Gainers: #1 SOLUSDT +12.30%\n", at)
	historical.RequestStatus = MarketRequestReceiptUnknown
	require.NoError(t, st.Decision().LogDecision(&DecisionRecord{TraderID: "t-12", CycleNumber: 1, MarketReference: historical}))

	// "Live" data now says something else; reading the old record ignores it.
	live := sampleAudit("## Market Reference\n- Gainers: #1 ETHUSDT +99.00%\n", at.Add(time.Hour))
	require.NoError(t, st.Decision().LogDecision(&DecisionRecord{TraderID: "t-12", CycleNumber: 2, MarketReference: live}))
	records, err := st.Decision().GetLatestRecords("t-12", 5)
	require.NoError(t, err)
	require.Len(t, records, 2)
	assert.Equal(t, historical, records[0].MarketReference)
	assert.Equal(t, live, records[1].MarketReference)
	assert.Equal(t, MarketRequestReceiptUnknown, records[0].MarketReference.RequestStatus)
	assert.Equal(t, MarketRequestSent, records[1].MarketReference.RequestStatus)
	assert.NotContains(t, records[0].MarketReference.SummaryText, "ETHUSDT +99.00%")
}

// A record without an audit keeps the column empty and reads back nil.
func TestDecisionWithoutMarketReferenceAudit(t *testing.T) {
	st, err := New(t.TempDir() + "/decision_ref.db")
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Decision().LogDecision(&DecisionRecord{TraderID: "t-13", CycleNumber: 1}))
	records, err := st.Decision().GetLatestRecords("t-13", 5)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Nil(t, records[0].MarketReference)
}

// AC-16 (PostgreSQL): the same migration on an isolated database, with the
// audit read back through a second connection. Skipped unless NOFX_TEST_PG_*
// points at a disposable database.
func TestDecisionMarketReferenceMigrationPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL migration test skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	cfg := DBConfig{
		Type: DBTypePostgres, Host: host, Port: port, User: os.Getenv("NOFX_TEST_PG_USER"),
		Password: os.Getenv("NOFX_TEST_PG_PASSWORD"), DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
	st, err := NewWithConfig(cfg)
	require.NoError(t, err)
	// Disposable database hygiene: an earlier run's rows must not count as
	// this run's read-back.
	require.NoError(t, st.GormDB().Exec("DELETE FROM decision_records WHERE trader_id = ?", "pg-decision-ref").Error)
	require.NoError(t, st.GormDB().Exec("DELETE FROM schema_migrations WHERE id = ?", decisionMarketReferenceMigrationID).Error)
	require.NoError(t, st.GormDB().Exec("ALTER TABLE decision_records DROP COLUMN IF EXISTS market_reference_json").Error)
	require.NoError(t, st.Close())

	// A fresh process runs the migration and records its marker.
	second, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })
	require.True(t, second.GormDB().Migrator().HasColumn(&DecisionRecordDB{}, "MarketReferenceJSON"))
	var applied int64
	require.NoError(t, second.GormDB().Table("schema_migrations").Where("id = ?", decisionMarketReferenceMigrationID).Count(&applied).Error)
	require.Equal(t, int64(1), applied)

	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	traderID := "pg-decision-ref"
	audit := sampleAudit("## Market Reference\n- Gainers: #14 ETHUSDT +1.20% [candidate]\n", at)
	require.NoError(t, second.Decision().LogDecision(&DecisionRecord{TraderID: traderID, CycleNumber: 1, RunID: 5, StrategyID: "s-pg", StrategyVersion: 7, MarketReference: audit}))

	// A second connection reads the same audit back.
	third, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = third.Close() })
	records, err := third.Decision().GetLatestRecords(traderID, 5)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.NotNil(t, records[0].MarketReference)
	assert.Equal(t, audit, records[0].MarketReference)

	// The same migration does not run twice on the same database.
	require.NoError(t, third.RunMigrations())
	require.NoError(t, third.GormDB().Table("schema_migrations").Where("id = ?", decisionMarketReferenceMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied)
}
