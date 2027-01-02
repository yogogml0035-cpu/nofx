package store

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func reworkT07StoreDialects() []string {
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		return []string{"sqlite", "postgres"}
	}
	return []string{"sqlite"}
}

func reworkT07StorePGBase(t *testing.T) DBConfig {
	t.Helper()
	port, err := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	require.NoError(t, err)
	return DBConfig{
		Type: DBTypePostgres, Host: os.Getenv("NOFX_TEST_PG_HOST"), Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
}

func reworkT07StoreNewIsolatedPG(t *testing.T) DBConfig {
	t.Helper()
	baseCfg := reworkT07StorePGBase(t)
	isoDB := baseCfg.DBName + "_t07rn_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	adminGDB, err := InitGormWithConfig(baseCfg)
	require.NoError(t, err)
	admin, err := NewFromGorm(adminGDB)
	require.NoError(t, err)
	require.NoError(t, admin.GormDB().Exec(`CREATE DATABASE "`+isoDB+`"`).Error)
	t.Cleanup(func() {
		_, _ = admin.GormDB().Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ? AND pid <> pg_backend_pid()`, isoDB).Rows()
		_ = admin.GormDB().Exec(`DROP DATABASE IF EXISTS "` + isoDB + `"`).Error
		_ = admin.Close()
	})
	cfg := baseCfg
	cfg.DBName = isoDB
	return cfg
}

func reworkT07StoreOpen(dialect string, sqlitePath string, pgCfg DBConfig) (*Store, error) {
	if dialect == "postgres" {
		return NewWithConfig(pgCfg)
	}
	return New(sqlitePath)
}

func TestT07ReworkBoundNonceLifecycle(t *testing.T) {
	for _, dialect := range reworkT07StoreDialects() {
		t.Run(dialect, func(t *testing.T) {
			sqlitePath := t.TempDir() + "/nonce-lifecycle.db"
			var pgCfg DBConfig
			if dialect == "postgres" {
				pgCfg = reworkT07StoreNewIsolatedPG(t)
			}
			st1, err := reworkT07StoreOpen(dialect, sqlitePath, pgCfg)
			require.NoError(t, err)
			closed1 := false
			t.Cleanup(func() {
				if !closed1 {
					_ = st1.Close()
				}
			})

			require.True(t, st1.GormDB().Migrator().HasColumn("telegram_configs", "bound_nonce"), "fresh DB must have telegram_configs.bound_nonce")
			require.NoError(t, st1.TelegramConfig().Save("123456:nonce-lifecycle-bot", ""))
			var nonNullNonce string
			require.NoError(t, st1.GormDB().Raw("SELECT bound_nonce FROM telegram_configs WHERE id = 1").Scan(&nonNullNonce).Error, "bound_nonce must be NOT NULL and scan into string on unbound row")
			assert.Equal(t, "", nonNullNonce)
			if dialect == "sqlite" {
				var cols []struct {
					Name    string
					Notnull int
				}
				require.NoError(t, st1.GormDB().Raw("PRAGMA table_info(telegram_configs)").Scan(&cols).Error)
				found := false
				for _, c := range cols {
					if c.Name == "bound_nonce" {
						found = true
						assert.Equal(t, 1, c.Notnull, "bound_nonce must be NOT NULL in SQLite")
					}
				}
				assert.True(t, found)
			} else {
				var nullable string
				require.NoError(t, st1.GormDB().Raw("SELECT is_nullable FROM information_schema.columns WHERE table_name = 'telegram_configs' AND column_name = 'bound_nonce'").Scan(&nullable).Error)
				assert.Equal(t, "NO", nullable, "bound_nonce must be NOT NULL in PostgreSQL")
			}

			const uid = "user-rework-nonce"
			T := time.Date(2026, 12, 31, 0, 0, 0, 123000000, time.UTC)
			st1.TelegramConfig().SetBindTokenNowFunc(func() time.Time { return T })
			defer st1.TelegramConfig().SetBindTokenNowFunc(nil)

			seen := map[string]bool{}
			var lastNonce string
			var firstBoundNano int64
			for i := 0; i < 5; i++ {
				require.NoError(t, st1.TelegramConfig().Unbind())
				cfgU, err := st1.TelegramConfig().Get()
				require.NoError(t, err)
				assert.Equal(t, "", cfgU.BoundNonce, "Unbind must clear bound_nonce to empty string")
				assert.Nil(t, cfgU.BoundSenderID)

				raw, _, err := st1.TelegramConfig().IssueBindToken(uid)
				require.NoError(t, err)
				require.NoError(t, st1.TelegramConfig().ConsumeBindToken(raw, uid, 1000, 1000, "alice"))
				cfgB, err := st1.TelegramConfig().Get()
				require.NoError(t, err)
				assert.NotEmpty(t, cfgB.BoundNonce, "ConsumeBindToken must set non-empty bound_nonce (round %d)", i)
				assert.Len(t, cfgB.BoundNonce, 32, "bound_nonce must be 16-byte lowercase hex (round %d)", i)
				assert.False(t, seen[cfgB.BoundNonce], "each bind must generate a fresh distinct nonce (round %d)", i)
				seen[cfgB.BoundNonce] = true
				lastNonce = cfgB.BoundNonce
				if i == 0 {
					firstBoundNano = cfgB.BoundAt.UTC().UnixNano()
				}
			}

			require.NoError(t, st1.TelegramConfig().Unbind())
			st1.TelegramConfig().SetBindTokenNowFunc(nil)
			require.NoError(t, st1.Close())
			closed1 = true

			// Reopen a brand-new Store on the SAME database with the SAME frozen clock T.
			st2, err := reworkT07StoreOpen(dialect, sqlitePath, pgCfg)
			require.NoError(t, err)
			t.Cleanup(func() { _ = st2.Close() })
			st2.TelegramConfig().SetBindTokenNowFunc(func() time.Time { return T })
			defer st2.TelegramConfig().SetBindTokenNowFunc(nil)

			raw2, _, err := st2.TelegramConfig().IssueBindToken(uid)
			require.NoError(t, err)
			require.NoError(t, st2.TelegramConfig().ConsumeBindToken(raw2, uid, 1000, 1000, "alice"))
			cfg2, err := st2.TelegramConfig().Get()
			require.NoError(t, err)
			require.Equal(t, firstBoundNano, cfg2.BoundAt.UTC().UnixNano(), "precondition: frozen clock across store reopen collides on bound_at")
			assert.NotEmpty(t, cfg2.BoundNonce)
			assert.NotEqual(t, lastNonce, cfg2.BoundNonce, "rebind after store reopen with identical bound_at must still get a different bound_nonce")
			seen[cfg2.BoundNonce] = true

			// BindUser must also rotate bound_nonce on every binding establishment.
			prev := cfg2.BoundNonce
			for i := 0; i < 3; i++ {
				require.NoError(t, st2.TelegramConfig().BindUser(1000, "@alice"))
				cfgBU, err := st2.TelegramConfig().Get()
				require.NoError(t, err)
				assert.NotEmpty(t, cfgBU.BoundNonce)
				assert.NotEqual(t, prev, cfgBU.BoundNonce, "BindUser must generate a fresh bound_nonce each call")
				assert.False(t, seen[cfgBU.BoundNonce], "BindUser nonce must not repeat any earlier nonce")
				seen[cfgBU.BoundNonce] = true
				prev = cfgBU.BoundNonce
			}

			// BackfillBoundSender establishes nonce atomically and never rotates it on already-bound calls.
			legacyBoundAt := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
			require.NoError(t, st2.GormDB().Model(&TelegramConfig{}).Where("id = 1").Updates(map[string]any{
				"chat_id": int64(7000), "bound_sender_id": nil, "bound_nonce": "", "bound_at": legacyBoundAt,
			}).Error)
			okBF, err := st2.TelegramConfig().BackfillBoundSender(7000, 7000)
			require.NoError(t, err)
			require.True(t, okBF)
			cfgBF, err := st2.TelegramConfig().Get()
			require.NoError(t, err)
			require.NotNil(t, cfgBF.BoundSenderID)
			assert.Equal(t, int64(7000), *cfgBF.BoundSenderID)
			assert.NotEmpty(t, cfgBF.BoundNonce, "BackfillBoundSender must set a non-empty bound_nonce atomically with bound_sender_id")
			assert.Equal(t, legacyBoundAt.UTC().UnixNano(), cfgBF.BoundAt.UTC().UnixNano(), "backfill must preserve bound_at")

			okBF2, err := st2.TelegramConfig().BackfillBoundSender(7000, 7000)
			require.NoError(t, err)
			require.True(t, okBF2)
			cfgBF2, err := st2.TelegramConfig().Get()
			require.NoError(t, err)
			assert.Equal(t, cfgBF.BoundNonce, cfgBF2.BoundNonce, "already-bound BackfillBoundSender must NOT rotate bound_nonce")
		})
	}
}
