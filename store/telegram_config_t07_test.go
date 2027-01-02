package store

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func t07PGBaseConfig(t *testing.T) DBConfig {
	t.Helper()
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set")
	}
	port := 5432
	if p, err := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT")); err == nil && p > 0 {
		port = p
	}
	return DBConfig{
		Type: DBTypePostgres, Host: host, Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
}

func openT07StoreDual(t *testing.T, tag string, fn func(t *testing.T, st *Store, dbCfg DBConfig)) {
	t.Helper()
	t.Run(tag+"/sqlite", func(t *testing.T) {
		sqliteCfg := DBConfig{Type: DBTypeSQLite, Path: t.TempDir() + "/t07.db"}
		st, err := New(sqliteCfg.Path)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		fn(t, st, sqliteCfg)
	})
	t.Run(tag+"/postgres", func(t *testing.T) {
		baseCfg := t07PGBaseConfig(t)
		isoDB := baseCfg.DBName + "_t07s_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
		adminGDB, err := InitGormWithConfig(baseCfg)
		require.NoError(t, err)
		admin, err := NewFromGorm(adminGDB)
		require.NoError(t, err)
		require.NoError(t, admin.GormDB().Exec(`CREATE DATABASE `+isoDB).Error)
		t.Cleanup(func() {
			_, _ = admin.GormDB().Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ? AND pid <> pg_backend_pid()`, isoDB).Rows()
			_ = admin.GormDB().Exec(`DROP DATABASE IF EXISTS ` + isoDB).Error
			_ = admin.Close()
		})
		pgCfg := baseCfg
		pgCfg.DBName = isoDB
		st, err := NewWithConfig(pgCfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		fn(t, st, pgCfg)
	})
}

func t07SeedLegacyChatOnly(t *testing.T, st *Store, chatID int64) time.Time {
	t.Helper()
	require.NoError(t, st.TelegramConfig().Save("bot-token-t07", ""))
	require.NoError(t, st.TelegramConfig().BindUser(chatID, "@legacy"))
	boundAt := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	require.NoError(t, st.GormDB().Model(&TelegramConfig{}).Where("id = 1").Updates(map[string]any{
		"chat_id": chatID, "bound_sender_id": nil, "bound_at": boundAt,
	}).Error)
	return boundAt
}

func TestT07UnbindClearsAllBindingFieldsAndInvalidatesTokens(t *testing.T) {
	openT07StoreDual(t, "t07-unbind", func(t *testing.T, st *Store, dbCfg DBConfig) {
		require.NoError(t, st.TelegramConfig().Save("123456:bot-token-A", ""))
		require.NoError(t, st.TelegramConfig().BindUser(1001, "@alice"))
		sender := int64(1001)
		require.NoError(t, st.GormDB().Model(&TelegramConfig{}).Where("id = 1").Updates(map[string]any{
			"chat_id": int64(1001), "username": "@alice", "bound_sender_id": sender, "bound_at": time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC),
		}).Error)
		tokOutstanding, _, err := st.TelegramConfig().IssueBindToken("user-a")
		require.NoError(t, err)

		require.NoError(t, st.TelegramConfig().Unbind())
		cfg, err := st.TelegramConfig().Get()
		require.NoError(t, err, "Get after Unbind must scan cleanly")
		assert.Equal(t, int64(0), cfg.ChatID)
		assert.Equal(t, "", cfg.Username)
		assert.Nil(t, cfg.BoundSenderID, "Unbind must clear bound_sender_id to NULL")
		assert.True(t, cfg.BoundAt.IsZero(), "Unbind must clear bound_at so IsZero is true")

		err = st.TelegramConfig().ConsumeBindToken(tokOutstanding, "user-a", 9999, 9999, "stranger")
		assert.Error(t, err, "token issued before Unbind must be invalid after Unbind")
		cfgAfter, err := st.TelegramConfig().Get()
		require.NoError(t, err)
		assert.Equal(t, int64(0), cfgAfter.ChatID, "stale token after Unbind must not bind stranger")
	})
}

func TestT07BindTokenTTLHashSingleUseAndEpoch(t *testing.T) {
	openT07StoreDual(t, "t07-token-ttl", func(t *testing.T, st *Store, dbCfg DBConfig) {
		require.NoError(t, st.TelegramConfig().Save("123456:bot-token-A", ""))
		var clockMu sync.Mutex
		now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
		st.TelegramConfig().SetBindTokenNowFunc(func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		})
		t.Cleanup(func() { st.TelegramConfig().SetBindTokenNowFunc(nil) })
		advance := func(d time.Duration) {
			clockMu.Lock()
			now = now.Add(d)
			clockMu.Unlock()
		}

		raw, expiresAt, err := st.TelegramConfig().IssueBindToken("user-a")
		require.NoError(t, err)
		assert.Len(t, raw, 64, "raw token is 32 random bytes hex")
		assert.Equal(t, now.Add(BindTokenTTL).UTC(), expiresAt.UTC())

		internal, ok := st.TelegramConfig().(*telegramConfigStore)
		require.True(t, ok)
		internal.mu.RLock()
		for key := range internal.bindTokens {
			assert.NotEqual(t, raw, key, "raw token must never be a map key")
			assert.Len(t, key, 64)
		}
		internal.mu.RUnlock()

		advance(BindTokenTTL - 2*time.Second)
		require.NoError(t, st.TelegramConfig().ConsumeBindToken(raw, "user-a", 1001, 1001, "alice"), "token valid inside TTL")
		cfg, err := st.TelegramConfig().Get()
		require.NoError(t, err)
		assert.Equal(t, int64(1001), cfg.ChatID)
		require.NotNil(t, cfg.BoundSenderID)
		assert.Equal(t, int64(1001), *cfg.BoundSenderID)
		boundAt1 := cfg.BoundAt

		// Same token cannot be replayed (even in same chat; binding timestamp must not be rewritten).
		err = st.TelegramConfig().ConsumeBindToken(raw, "user-a", 1001, 1001, "alice")
		require.ErrorIs(t, err, ErrBindTokenInvalid)
		cfg2, err := st.TelegramConfig().Get()
		require.NoError(t, err)
		assert.Equal(t, boundAt1.UTC(), cfg2.BoundAt.UTC(), "replayed token must not rewrite bound_at")

		// Expired token refused and leaves binding untouched.
		rawExp, _, err := st.TelegramConfig().IssueBindToken("user-a")
		require.NoError(t, err)
		advance(BindTokenTTL + time.Second)
		err = st.TelegramConfig().ConsumeBindToken(rawExp, "user-a", 1001, 1001, "alice")
		require.ErrorIs(t, err, ErrBindTokenExpired)

		// Concurrent single-use consumption: exactly one winner.
		require.NoError(t, st.TelegramConfig().Unbind())
		rawRace, _, err := st.TelegramConfig().IssueBindToken("user-a")
		require.NoError(t, err)
		var wins atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if st.TelegramConfig().ConsumeBindToken(rawRace, "user-a", 1001, 1001, "alice") == nil {
					wins.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()
		assert.Equal(t, int32(1), wins.Load(), "single-use token must have exactly one concurrent winner")

		// Bot token change invalidates outstanding tokens; model-only change does not.
		rawBotChange, _, err := st.TelegramConfig().IssueBindToken("user-a")
		require.NoError(t, err)
		require.NoError(t, st.TelegramConfig().Save("123456:bot-token-B", ""))
		require.ErrorIs(t, st.TelegramConfig().ConsumeBindToken(rawBotChange, "user-a", 1001, 1001, "alice"), ErrBindTokenInvalid)

		require.NoError(t, st.TelegramConfig().Unbind())
		rawModelSame, _, err := st.TelegramConfig().IssueBindToken("user-a")
		require.NoError(t, err)
		require.NoError(t, st.TelegramConfig().Save("123456:bot-token-B", "model-x"))
		require.NoError(t, st.TelegramConfig().ConsumeBindToken(rawModelSame, "user-a", 1001, 1001, "alice"), "same bot token + model change keeps token valid")
	})
}

func TestT07BindTokenAntiHijackAndCrossUserBinding(t *testing.T) {
	openT07StoreDual(t, "t07-token-hijack", func(t *testing.T, st *Store, dbCfg DBConfig) {
		require.NoError(t, st.TelegramConfig().Save("123456:bot-token-A", ""))
		tok1, _, err := st.TelegramConfig().IssueBindToken("user-a")
		require.NoError(t, err)
		require.NoError(t, st.TelegramConfig().ConsumeBindToken(tok1, "user-a", 1001, 1001, "alice"))

		// Token issued by user-a while bot is bound to chat 1001 cannot be used by stranger in chat 2002.
		tokOwner, _, err := st.TelegramConfig().IssueBindToken("user-a")
		require.NoError(t, err)
		require.ErrorIs(t, st.TelegramConfig().ConsumeBindToken(tokOwner, "user-a", 2002, 2002, "mallory"), ErrTelegramOtherChatBound)
		cfg, err := st.TelegramConfig().Get()
		require.NoError(t, err)
		assert.Equal(t, int64(1001), cfg.ChatID)
		assert.Equal(t, int64(1001), *cfg.BoundSenderID)
		// Refused hijack consumes token so it cannot be replayed later.
		require.ErrorIs(t, st.TelegramConfig().ConsumeBindToken(tokOwner, "user-a", 1001, 1001, "alice"), ErrBindTokenInvalid)

		// Token issued by another Web account user-b cannot bind bot operated by user-a.
		tokOtherUser, _, err := st.TelegramConfig().IssueBindToken("user-b")
		require.NoError(t, err)
		require.NoError(t, st.TelegramConfig().Unbind())
		require.Error(t, st.TelegramConfig().ConsumeBindToken(tokOtherUser, "user-a", 3003, 3003, "other"))
		cfg2, err := st.TelegramConfig().Get()
		require.NoError(t, err)
		assert.Equal(t, int64(0), cfg2.ChatID)
	})
}

func TestT07LegacyBackfillExactPredicate(t *testing.T) {
	openT07StoreDual(t, "t07-backfill", func(t *testing.T, st *Store, dbCfg DBConfig) {
		origBoundAt := t07SeedLegacyChatOnly(t, st, 1001)

		ok, err := st.TelegramConfig().BackfillBoundSender(1001, 2002)
		require.NoError(t, err)
		assert.False(t, ok, "senderID != chatID must not backfill")
		ok, err = st.TelegramConfig().BackfillBoundSender(-100123, -100123)
		require.NoError(t, err)
		assert.False(t, ok, "negative group chat ID must not backfill")
		ok, err = st.TelegramConfig().BackfillBoundSender(2002, 2002)
		require.NoError(t, err)
		assert.False(t, ok, "different chat ID must not backfill")

		cfg, err := st.TelegramConfig().Get()
		require.NoError(t, err)
		assert.Nil(t, cfg.BoundSenderID)

		ok, err = st.TelegramConfig().BackfillBoundSender(1001, 1001)
		require.NoError(t, err)
		assert.True(t, ok, "exact legacy private predicate backfills bound_sender_id")
		cfg, err = st.TelegramConfig().Get()
		require.NoError(t, err)
		require.NotNil(t, cfg.BoundSenderID)
		assert.Equal(t, int64(1001), *cfg.BoundSenderID)
		assert.Equal(t, origBoundAt.UTC(), cfg.BoundAt.UTC(), "backfill preserves original bound_at snapshot")

		// Once bound_sender_id is set, backfill cannot overwrite it to another sender.
		ok, err = st.TelegramConfig().BackfillBoundSender(1001, 9999)
		require.NoError(t, err)
		assert.False(t, ok)
		cfg, err = st.TelegramConfig().Get()
		require.NoError(t, err)
		assert.Equal(t, int64(1001), *cfg.BoundSenderID)
	})
}

func TestT07SetLanguageTargetedUpdateNeverClobbersBinding(t *testing.T) {
	openT07StoreDual(t, "t07-setlang-race", func(t *testing.T, st *Store, dbCfg DBConfig) {
		t07SeedLegacyChatOnly(t, st, 1001)
		// Bind sender 1001 first so row has non-null bound_sender_id to protect.
		sender := int64(1001)
		require.NoError(t, st.GormDB().Model(&TelegramConfig{}).Where("id = 1").Updates(map[string]any{"bound_sender_id": sender}).Error)

		gdb2, err := InitGormWithConfig(dbCfg)
		require.NoError(t, err)
		sqlDB2, err := gdb2.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlDB2.Close() })

		// Deterministically commit an unrelated column change right before SetLanguage's UPDATE
		// executes (after its pre-write state is captured). A targeted language-only UPDATE must
		// preserve the concurrent column write; a whole-row .Save would overwrite it.
		var armed atomic.Bool
		armed.Store(true)
		callbackName := "t07_test_pause_setlang_select"
		require.NoError(t, st.GormDB().Callback().Update().Before("gorm:update").Register(callbackName, func(db *gorm.DB) {
			if !armed.CompareAndSwap(true, false) {
				return
			}
			if db.Statement.Table == "telegram_configs" {
				_ = gdb2.Exec("UPDATE telegram_configs SET username = ? WHERE id = 1", "@updated_from_web").Error
			}
		}))
		defer st.GormDB().Callback().Update().Remove(callbackName)
		require.NoError(t, st.TelegramConfig().SetLanguage("zh"))

		cfg, err := st.TelegramConfig().Get()
		require.NoError(t, err)
		assert.Equal(t, "zh", cfg.Language)
		assert.Equal(t, "@updated_from_web", cfg.Username, "SetLanguage must not overwrite columns changed concurrently after its initial read")
		assert.Equal(t, int64(1001), cfg.ChatID)
	})
}

func TestT07UnbindRebindBoundAtStrictlyAdvancesWithoutSleep(t *testing.T) {
	openT07StoreDual(t, "t07-boundat-mono", func(t *testing.T, st *Store, dbCfg DBConfig) {
		t07SeedLegacyChatOnly(t, st, 1001)
		for i := 0; i < 20; i++ {
			before, err := st.TelegramConfig().Get()
			require.NoError(t, err)
			prevMs := before.BoundAt.UTC().UnixMilli()
			require.NoError(t, st.TelegramConfig().Unbind())
			require.NoError(t, st.TelegramConfig().BindUser(1001, "@alice"))
			after, err := st.TelegramConfig().Get()
			require.NoError(t, err)
			assert.Greater(t, after.BoundAt.UTC().UnixMilli(), prevMs, "iteration %d: rebind bound_at must strictly advance even in same tick", i)
		}
	})
}

func TestT07ConsumeTokenBeforeBotTokenSaveCreatesBindingRow(t *testing.T) {
	openT07StoreDual(t, "t07-token-before-save", func(t *testing.T, st *Store, _ DBConfig) {
		// Fresh table has zero rows and BotToken not configured yet.
		raw, _, err := st.TelegramConfig().IssueBindToken("user-a")
		require.NoError(t, err)
		require.NoError(t, st.TelegramConfig().ConsumeBindToken(raw, "user-a", 4242, 4242, "alice"))
		cfg, err := st.TelegramConfig().Get()
		require.NoError(t, err)
		assert.Equal(t, int64(4242), cfg.ChatID)
		require.NotNil(t, cfg.BoundSenderID)
		assert.Equal(t, int64(4242), *cfg.BoundSenderID)
		assert.Equal(t, "", cfg.BotToken, "ConsumeBindToken must not clobber unset or later bot token fields unexpectedly")
	})
}
