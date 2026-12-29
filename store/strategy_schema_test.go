package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestStrategyConfigMarshalSeparatesGridAndAIConfig(t *testing.T) {
	cfg := GetDefaultStrategyConfig("zh")
	cfg.StrategyType = "grid_trading"
	cfg.GridConfig = &GridStrategyConfig{
		Symbol:          "BTCUSDT",
		GridCount:       20,
		TotalInvestment: 200,
		Leverage:        2,
		UseATRBounds:    true,
		ATRMultiplier:   2,
		Distribution:    "uniform",
	}

	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal grid config: %v", err)
	}

	var asMap map[string]any
	if err := json.Unmarshal(raw, &asMap); err != nil {
		t.Fatalf("unmarshal grid config map: %v", err)
	}
	if asMap["strategy_type"] != "grid_trading" {
		t.Fatalf("expected grid strategy_type, got %v", asMap["strategy_type"])
	}
	if _, ok := asMap["grid_config"]; !ok {
		t.Fatalf("expected grid_config in grid strategy JSON: %s", string(raw))
	}
	for _, key := range []string{"ai_config", "coin_source", "indicators", "risk_control", "prompt_sections", "custom_prompt"} {
		if _, ok := asMap[key]; ok {
			t.Fatalf("did not expect %s in grid strategy JSON: %s", key, string(raw))
		}
	}
}

func TestStrategyV2MarshalEmitsSchemaVersionAndMarketReference(t *testing.T) {
	cfg := GetDefaultStrategyConfig("zh")
	cfg.MarketReference = []string{"btc_news", "overview", "btc_social"}

	raw, err := json.Marshal(cfg)
	require.NoError(t, err)

	var probe map[string]any
	require.NoError(t, json.Unmarshal(raw, &probe))
	require.Equal(t, float64(StrategySchemaVersion), probe["schema_version"])
	require.Equal(t, []any{"overview", "btc_social", "btc_news"}, probe["market_reference"])
	require.NotContains(t, probe, "market_context")
	require.NotContains(t, probe, "coin_source")
}

func TestStrategyV2UnmarshalRejectsLegacyShape(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"flat ai fields", `{"schema_version":2,"coin_source":{"static_coins":["BTCUSDT"]}}`, "legacy strategy config field"},
		{"old market context", `{"schema_version":2,"market_reference":[],"ai_config":{"market_context":{"overview":true}}}`, "legacy strategy config field"},
		{"version 1", `{"schema_version":1,"market_reference":[]}`, "unsupported strategy schema_version 1"},
		{"missing version", `{"market_reference":[]}`, "missing schema_version"},
		{"unknown item", `{"schema_version":2,"market_reference":["btc"]}`, "unknown item"},
		{"duplicate item", `{"schema_version":2,"market_reference":["overview","overview"]}`, "duplicate item"},
		{"null reference", `{"schema_version":2,"market_reference":null}`, "must not be null"},
		{"null config", `null`, "must be a JSON object"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var cfg StrategyConfig
			err := json.Unmarshal([]byte(tc.raw), &cfg)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestParseStrategyConfigV2AcceptsCanonicalAndRejectsInvalid(t *testing.T) {
	valid := `{"schema_version":2,"strategy_type":"ai_trading","market_reference":["gate_announcements","overview","btc_news","btc_social"],"ai_config":{"coin_source":{"static_coins":["BTCUSDT"]}}}`
	cfg, err := ParseStrategyConfigV2([]byte(valid))
	require.NoError(t, err)
	require.Equal(t, StrategySchemaVersion, cfg.SchemaVersion)
	require.Equal(t, []string{"overview", "btc_social", "btc_news", "gate_announcements"}, cfg.MarketReference)

	invalid := map[string]string{
		"empty object":      `{}`,
		"null":              `null`,
		"version 1":         `{"schema_version":1,"market_reference":[]}`,
		"unknown enum":      `{"schema_version":2,"market_reference":["moon"]}`,
		"duplicate enum":    `{"schema_version":2,"market_reference":["overview","overview"]}`,
		"null enum":         `{"schema_version":2,"market_reference":null}`,
		"unknown top level": `{"schema_version":2,"market_reference":[],"whatever":1}`,
		"legacy field":      `{"schema_version":2,"market_reference":[],"risk_control":{}}`,
		"nested unknown":    `{"schema_version":2,"market_reference":[],"ai_config":{"risk_control":{"min_position_size":20}}}`,
	}
	for name, raw := range invalid {
		t.Run(name, func(t *testing.T) {
			_, err := ParseStrategyConfigV2([]byte(raw))
			require.Error(t, err)
			var configErr *StrategyConfigError
			require.True(t, errors.As(err, &configErr))
		})
	}
}

func TestMarketReferenceCanonicalOrder(t *testing.T) {
	got := NormalizeMarketReference([]string{"gate_announcements", "overview", "btc_news", "btc_social", "overview"})
	require.Equal(t, []string{"overview", "btc_social", "btc_news", "gate_announcements"}, got)
	require.NotNil(t, NormalizeMarketReference(nil))
	require.Empty(t, NormalizeMarketReference(nil))
}

func TestEstimateTokensMarketReferenceIncluded(t *testing.T) {
	base := GetDefaultStrategyConfig("en")
	without := base.EstimateTokens()

	withReference := base
	withReference.MarketReference = []string{"overview"}
	with := withReference.EstimateTokens()

	if with.Total <= without.Total {
		t.Fatalf("market reference must add tokens: with=%d without=%d", with.Total, without.Total)
	}
}

func newSQLiteStrategyStore(t *testing.T) *Store {
	t.Helper()
	gdb, err := InitGorm(filepath.Join(t.TempDir(), "strategy-v2.db"))
	require.NoError(t, err)
	st, err := NewFromGorm(gdb)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().initTables())
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func seedStrategy(t *testing.T, st *Store, id, userID, config string) {
	t.Helper()
	require.NoError(t, st.GormDB().Create(&Strategy{ID: id, UserID: userID, Name: id, Config: config}).Error)
}

func rawStrategyConfig(t *testing.T, st *Store, id string) string {
	t.Helper()
	var row Strategy
	require.NoError(t, st.GormDB().Where("id = ?", id).First(&row).Error)
	return row.Config
}

func parseStoredConfig(t *testing.T, st *Store, id string) *StrategyConfig {
	t.Helper()
	cfg, err := ParseStrategyConfigV2([]byte(rawStrategyConfig(t, st, id)))
	require.NoError(t, err)
	return cfg
}

func requireMigrationMarkerCount(t *testing.T, st *Store, want int64) {
	t.Helper()
	var count int64
	require.NoError(t, st.GormDB().Table("schema_migrations").Where("id = ?", strategyV2MigrationID).Count(&count).Error)
	require.Equal(t, want, count)
}

func oldAIConfig(overview, fearGreed, newsSentiment bool) string {
	return fmt.Sprintf(
		`{"strategy_type":"ai_trading","language":"zh","ai_config":{"coin_source":{"static_coins":["BTCUSDT"]},"risk_control":{"max_positions":3},"market_context":{"overview":%t,"fear_greed":%t,"news_sentiment":%t}}}`,
		overview, fearGreed, newsSentiment,
	)
}

func TestStrategyV2MigrationEightCombinations(t *testing.T) {
	st := newSQLiteStrategyStore(t)
	cases := []struct {
		name             string
		overview         bool
		fearGreed        bool
		newsSentiment    bool
		want             []string
	}{
		{"all off", false, false, false, []string{}},
		{"overview", true, false, false, []string{"overview"}},
		{"fear greed", false, true, false, []string{"fear_greed"}},
		{"news sentiment", false, false, true, []string{"btc_social", "btc_news", "gate_announcements"}},
		{"overview and fear", true, true, false, []string{"overview", "fear_greed"}},
		{"overview and news", true, false, true, []string{"overview", "btc_social", "btc_news", "gate_announcements"}},
		{"fear and news", false, true, true, []string{"fear_greed", "btc_social", "btc_news", "gate_announcements"}},
		{"all on", true, true, true, []string{"overview", "fear_greed", "btc_social", "btc_news", "gate_announcements"}},
	}
	for i, tc := range cases {
		seedStrategy(t, st, fmt.Sprintf("combo-%d", i), "user-a", oldAIConfig(tc.overview, tc.fearGreed, tc.newsSentiment))
	}
	seedStrategy(t, st, "combo-missing", "user-a", `{"strategy_type":"ai_trading","ai_config":{"coin_source":{"static_coins":["BTCUSDT"]}}}`)

	require.NoError(t, st.RunMigrations())

	for i, tc := range cases {
		cfg := parseStoredConfig(t, st, fmt.Sprintf("combo-%d", i))
		require.Equal(t, tc.want, cfg.MarketReference, tc.name)
		require.Equal(t, StrategySchemaVersion, cfg.SchemaVersion, tc.name)
	}
	missing := parseStoredConfig(t, st, "combo-missing")
	require.Empty(t, missing.MarketReference)
	require.Equal(t, StrategySchemaVersion, missing.SchemaVersion)

	first := make(map[string]string, len(cases)+1)
	for i := range cases {
		id := fmt.Sprintf("combo-%d", i)
		first[id] = rawStrategyConfig(t, st, id)
	}
	first["combo-missing"] = rawStrategyConfig(t, st, "combo-missing")
	require.NoError(t, st.RunMigrations())
	for id, config := range first {
		require.Equal(t, config, rawStrategyConfig(t, st, id), "rerun changed %s", id)
	}
}

func TestStrategyV2MigrationGridEmptyAndRerun(t *testing.T) {
	st := newSQLiteStrategyStore(t)
	seedStrategy(t, st, "grid-1", "user-a", `{"strategy_type":"grid_trading","grid_config":{"symbol":"BTCUSDT","grid_count":10}}`)

	require.NoError(t, st.RunMigrations())
	first := rawStrategyConfig(t, st, "grid-1")
	cfg := parseStoredConfig(t, st, "grid-1")
	require.Empty(t, cfg.MarketReference)
	require.Equal(t, StrategySchemaVersion, cfg.SchemaVersion)
	require.NotNil(t, cfg.GridConfig)
	require.Equal(t, "BTCUSDT", cfg.GridConfig.Symbol)

	require.NoError(t, st.RunMigrations())
	require.Equal(t, first, rawStrategyConfig(t, st, "grid-1"))
	requireMigrationMarkerCount(t, st, 1)

	var rows int64
	require.NoError(t, st.GormDB().Raw("SELECT rows_affected FROM schema_migrations WHERE id = ?", strategyV2MigrationID).Scan(&rows).Error)
	require.Equal(t, int64(1), rows)
	var backups int64
	require.NoError(t, st.GormDB().Table("strategy_config_backup").Where("migration_id = ?", strategyV2MigrationID).Count(&backups).Error)
	require.Equal(t, int64(1), backups)
}

func TestStrategyV2MigrationBadRowRollsBack(t *testing.T) {
	st := newSQLiteStrategyStore(t)
	good := oldAIConfig(true, false, false)
	bad := `{"strategy_type":"ai_trading","ai_config":{"market_context":{"overview":"yes"}}}`
	seedStrategy(t, st, "good-1", "user-a", good)
	seedStrategy(t, st, "bad-1", "user-b", bad)

	err := st.RunMigrations()
	require.Error(t, err)
	require.Contains(t, err.Error(), "strategy bad-1")
	require.Contains(t, err.Error(), "user user-b")
	require.Equal(t, good, rawStrategyConfig(t, st, "good-1"))
	require.Equal(t, bad, rawStrategyConfig(t, st, "bad-1"))
	requireMigrationMarkerCount(t, st, 0)

	require.NoError(t, st.GormDB().Model(&Strategy{}).Where("id = ?", "bad-1").UpdateColumn("config", oldAIConfig(false, true, false)).Error)
	require.NoError(t, st.RunMigrations())
	require.Equal(t, []string{"overview"}, parseStoredConfig(t, st, "good-1").MarketReference)
	require.Equal(t, []string{"fear_greed"}, parseStoredConfig(t, st, "bad-1").MarketReference)
}

func TestMigrationRunnerRollsBackFailedTransaction(t *testing.T) {
	st := newSQLiteStrategyStore(t)
	require.NoError(t, st.RunMigrations())
	original := `{"schema_version":2,"market_reference":[],"ai_config":{}}`
	seedStrategy(t, st, "tx-1", "user-a", original)

	err := applyMigration(st.GormDB(), Migration{
		ID: "test_interrupt",
		Run: func(tx *gorm.DB) (int64, error) {
			if err := tx.Exec("UPDATE strategies SET config = ? WHERE id = ?", "converted", "tx-1").Error; err != nil {
				return 0, err
			}
			return 1, errors.New("interrupted")
		},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "interrupted")
	require.Equal(t, original, rawStrategyConfig(t, st, "tx-1"))
	var markers int64
	require.NoError(t, st.GormDB().Table("schema_migrations").Where("id = ?", "test_interrupt").Count(&markers).Error)
	require.Zero(t, markers)
}

func TestStrategyV2MigrationBackupRestore(t *testing.T) {
	st := newSQLiteStrategyStore(t)
	original := oldAIConfig(true, true, true)
	seedStrategy(t, st, "restore-1", "user-a", original)

	require.NoError(t, st.RunMigrations())
	require.Equal(t, []string{"overview", "fear_greed", "btc_social", "btc_news", "gate_announcements"}, parseStoredConfig(t, st, "restore-1").MarketReference)

	restored, err := RestoreStrategyConfigBackup(st.GormDB(), strategyV2MigrationID)
	require.NoError(t, err)
	require.Equal(t, int64(1), restored)
	require.Equal(t, original, rawStrategyConfig(t, st, "restore-1"))
	requireMigrationMarkerCount(t, st, 0)

	require.NoError(t, st.RunMigrations())
	require.Equal(t, []string{"overview", "fear_greed", "btc_social", "btc_news", "gate_announcements"}, parseStoredConfig(t, st, "restore-1").MarketReference)
}

func TestStrategyV2MigrationLeavesRuntimeFieldsUntouched(t *testing.T) {
	st := newSQLiteStrategyStore(t)
	require.NoError(t, st.Equity().initTables())
	require.NoError(t, st.Trader().initTables())
	original := oldAIConfig(false, false, true)
	seedStrategy(t, st, "runtime-1", "user-a", original)
	require.NoError(t, st.GormDB().Create(&Trader{ID: "trader-1", UserID: "user-a", Name: "t", StrategyID: "runtime-1", IsRunning: true}).Error)
	require.NoError(t, st.GormDB().Create(&EquitySnapshot{TraderID: "trader-1", Timestamp: time.Now().UTC(), TotalEquity: 100}).Error)

	var strategyBefore Strategy
	require.NoError(t, st.GormDB().Where("id = ?", "runtime-1").First(&strategyBefore).Error)
	var traderBefore Trader
	require.NoError(t, st.GormDB().Where("id = ?", "trader-1").First(&traderBefore).Error)

	require.NoError(t, st.RunMigrations())

	var strategyAfter Strategy
	require.NoError(t, st.GormDB().Where("id = ?", "runtime-1").First(&strategyAfter).Error)
	require.Equal(t, strategyBefore.UpdatedAt.UTC(), strategyAfter.UpdatedAt.UTC())
	var traderAfter Trader
	require.NoError(t, st.GormDB().Where("id = ?", "trader-1").First(&traderAfter).Error)
	require.Equal(t, traderBefore.IsRunning, traderAfter.IsRunning)
	require.Equal(t, traderBefore.StrategyID, traderAfter.StrategyID)
	var snapshots int64
	require.NoError(t, st.GormDB().Table("trader_equity_snapshots").Count(&snapshots).Error)
	require.Equal(t, int64(1), snapshots)
	require.Equal(t, []string{"btc_social", "btc_news", "gate_announcements"}, parseStoredConfig(t, st, "runtime-1").MarketReference)
}

func postgresTestConfig() (DBConfig, bool) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		return DBConfig{}, false
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	return DBConfig{
		Type:     DBTypePostgres,
		Host:     host,
		Port:     port,
		User:     os.Getenv("NOFX_TEST_PG_USER"),
		Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName:   os.Getenv("NOFX_TEST_PG_DB"),
		SSLMode:  "disable",
	}, true
}

func openPostgresStrategyStore(t *testing.T) *Store {
	t.Helper()
	cfg, ok := postgresTestConfig()
	if !ok {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL migration test skipped")
	}
	gdb, err := InitGormWithConfig(cfg)
	require.NoError(t, err)
	st, err := NewFromGorm(gdb)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func resetPostgresStrategyStore(t *testing.T) *Store {
	t.Helper()
	st := openPostgresStrategyStore(t)
	for _, statement := range []string{
		"DROP TABLE IF EXISTS schema_migrations",
		"DROP TABLE IF EXISTS strategy_config_backup",
		"DROP TABLE IF EXISTS strategies",
	} {
		require.NoError(t, st.GormDB().Exec(statement).Error)
	}
	require.NoError(t, st.Strategy().initTables())
	t.Cleanup(func() {
		_, _ = st.GormDB().Exec("DROP TABLE IF EXISTS schema_migrations").Rows()
		_, _ = st.GormDB().Exec("DROP TABLE IF EXISTS strategy_config_backup").Rows()
		_, _ = st.GormDB().Exec("DROP TABLE IF EXISTS strategies").Rows()
	})
	return st
}

func TestStrategyV2MigrationPostgres(t *testing.T) {
	baseCfg, ok := postgresTestConfig()
	if !ok {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL migration test skipped")
	}
	isoDB := baseCfg.DBName + "_stratv2"
	adminGDB, err := InitGormWithConfig(baseCfg)
	require.NoError(t, err)
	admin, err := NewFromGorm(adminGDB)
	require.NoError(t, err)
	require.NoError(t, admin.GormDB().Exec(`DROP DATABASE IF EXISTS `+isoDB).Error)
	require.NoError(t, admin.GormDB().Exec(`CREATE DATABASE `+isoDB).Error)
	t.Cleanup(func() {
		_, _ = admin.GormDB().Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ? AND pid <> pg_backend_pid()`, isoDB).Rows()
		_ = admin.GormDB().Exec(`DROP DATABASE IF EXISTS ` + isoDB).Error
		_ = admin.Close()
	})
	t.Setenv("NOFX_TEST_PG_DB", isoDB)

	t.Run("old to new with second connection verification", func(t *testing.T) {
		st := resetPostgresStrategyStore(t)
		require.NoError(t, st.Trader().initTables())
		require.NoError(t, st.Equity().initTables())
		original := oldAIConfig(true, true, true)
		seedStrategy(t, st, "pg-1", "user-a", original)
		seedStrategy(t, st, "pg-grid", "user-b", `{"strategy_type":"grid_trading","grid_config":{"symbol":"ETHUSDT","grid_count":5}}`)
		traderID := fmt.Sprintf("pg-trader-%d", time.Now().UnixNano())
		require.NoError(t, st.GormDB().Create(&Trader{ID: traderID, UserID: "user-a", Name: "t", StrategyID: "pg-1", IsRunning: true}).Error)
		require.NoError(t, st.GormDB().Create(&EquitySnapshot{TraderID: traderID, Timestamp: time.Now().UTC(), TotalEquity: 250}).Error)

		require.NoError(t, st.RunMigrations())

		other := openPostgresStrategyStore(t)
		var count int64
		require.NoError(t, other.GormDB().Table("strategies").Count(&count).Error)
		require.Equal(t, int64(2), count)
		require.Equal(t, []string{"overview", "fear_greed", "btc_social", "btc_news", "gate_announcements"}, parseStoredConfig(t, other, "pg-1").MarketReference)
		grid := parseStoredConfig(t, other, "pg-grid")
		require.Empty(t, grid.MarketReference)
		var gridRow Strategy
		require.NoError(t, other.GormDB().Where("id = ?", "pg-grid").First(&gridRow).Error)
		require.Equal(t, "user-b", gridRow.UserID)
		var trader Trader
		require.NoError(t, other.GormDB().Where("id = ?", traderID).First(&trader).Error)
		require.True(t, trader.IsRunning)
		require.Equal(t, "pg-1", trader.StrategyID)
		var snapshots int64
		require.NoError(t, other.GormDB().Table("trader_equity_snapshots").Where("trader_id = ?", traderID).Count(&snapshots).Error)
		require.Equal(t, int64(1), snapshots)
		var indexes []string
		require.NoError(t, other.GormDB().Raw("SELECT indexname FROM pg_indexes WHERE tablename = 'strategies'").Scan(&indexes).Error)
		require.Contains(t, indexes, "strategies_pkey")
	})

	t.Run("rerun is idempotent", func(t *testing.T) {
		st := resetPostgresStrategyStore(t)
		seedStrategy(t, st, "pg-rerun", "user-a", oldAIConfig(false, false, true))
		require.NoError(t, st.RunMigrations())
		first := rawStrategyConfig(t, st, "pg-rerun")
		require.NoError(t, st.RunMigrations())
		require.Equal(t, first, rawStrategyConfig(t, st, "pg-rerun"))
		requireMigrationMarkerCount(t, st, 1)
	})

	t.Run("bad row rolls back", func(t *testing.T) {
		st := resetPostgresStrategyStore(t)
		good := oldAIConfig(true, false, false)
		bad := `{"strategy_type":"ai_trading","ai_config":{"market_context":{"news_sentiment":1}}}`
		seedStrategy(t, st, "pg-good", "user-a", good)
		seedStrategy(t, st, "pg-bad", "user-b", bad)
		err := st.RunMigrations()
		require.Error(t, err)
		require.Contains(t, err.Error(), "strategy pg-bad")
		require.Equal(t, good, rawStrategyConfig(t, st, "pg-good"))
		require.Equal(t, bad, rawStrategyConfig(t, st, "pg-bad"))
		requireMigrationMarkerCount(t, st, 0)
	})

	t.Run("transaction interruption leaves no partial write", func(t *testing.T) {
		st := resetPostgresStrategyStore(t)
		require.NoError(t, st.RunMigrations())
		original := oldAIConfig(true, false, false)
		seedStrategy(t, st, "pg-interrupt", "user-a", original)
		started := make(chan struct{})
		release := make(chan struct{})
		errCh := make(chan error, 1)
		go func() {
			errCh <- applyMigration(st.GormDB(), Migration{
				ID: "pg_interrupt_test",
				Run: func(tx *gorm.DB) (int64, error) {
					if err := tx.Exec("UPDATE strategies SET config = ? WHERE id = ?", "converted", "pg-interrupt").Error; err != nil {
						return 0, err
					}
					close(started)
					<-release
					return 1, errors.New("interrupted")
				},
			})
		}()
		<-started
		other := openPostgresStrategyStore(t)
		var config string
		require.NoError(t, other.GormDB().Raw("SELECT config FROM strategies WHERE id = ?", "pg-interrupt").Scan(&config).Error)
		require.Equal(t, original, config)
		var markers int64
		require.NoError(t, other.GormDB().Table("schema_migrations").Where("id = ?", "pg_interrupt_test").Count(&markers).Error)
		require.Zero(t, markers)
		close(release)
		require.Error(t, <-errCh)
		require.Equal(t, original, rawStrategyConfig(t, st, "pg-interrupt"))
	})

	t.Run("backup restore", func(t *testing.T) {
		st := resetPostgresStrategyStore(t)
		original := oldAIConfig(true, false, true)
		seedStrategy(t, st, "pg-restore", "user-a", original)
		require.NoError(t, st.RunMigrations())
		restored, err := RestoreStrategyConfigBackup(st.GormDB(), strategyV2MigrationID)
		require.NoError(t, err)
		require.Equal(t, int64(1), restored)
		require.Equal(t, original, rawStrategyConfig(t, st, "pg-restore"))
		requireMigrationMarkerCount(t, st, 0)
		require.NoError(t, st.RunMigrations())
		require.Equal(t, []string{"overview", "btc_social", "btc_news", "gate_announcements"}, parseStoredConfig(t, st, "pg-restore").MarketReference)
	})
}
