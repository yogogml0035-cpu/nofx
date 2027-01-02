package agent

import (
	"context"
	"hash/fnv"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

const testBotSelfID int64 = 100001

func tgTestMsgID(proposalID string) int64 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(proposalID))
	return int64(700000 + (int64(h.Sum32()) % 100000))
}

func tgTestDeliverRow(st *store.Store, proposalID string) int64 {
	var row store.ActionProposal
	if err := st.GormDB().Where("id = ?", proposalID).First(&row).Error; err != nil {
		return tgTestMsgID(proposalID)
	}
	if row.TelegramMessageID != nil && *row.TelegramMessageID != 0 {
		return *row.TelegramMessageID
	}
	msgID := tgTestMsgID(proposalID)
	_ = st.GormDB().Model(&store.ActionProposal{}).
		Where("id = ? AND telegram_message_id IS NULL", proposalID).
		Update("telegram_message_id", msgID).Error
	var after store.ActionProposal
	if err := st.GormDB().Where("id = ?", proposalID).First(&after).Error; err == nil && after.TelegramMessageID != nil {
		return *after.TelegramMessageID
	}
	return msgID
}

func tgTestAuth(st *store.Store, chatID int64, proposalID string) TelegramCardAuth {
	msgID := tgTestDeliverRow(st, proposalID)
	senderID := chatID
	if cfg, err := st.TelegramConfig().Get(); err == nil && cfg != nil && cfg.BoundSenderID != nil {
		senderID = *cfg.BoundSenderID
	}
	return TelegramCardAuth{
		ChatID: chatID, ChatType: "private", SenderID: senderID,
		MsgSenderID: testBotSelfID, BotSelfID: testBotSelfID, MsgID: msgID, IsCallback: true,
	}
}

func openT07TelegramDualStore(t *testing.T, tag string, fn func(t *testing.T, st *store.Store)) {
	t.Helper()
	t.Run(tag+"/sqlite", func(t *testing.T) {
		st, err := store.New(t.TempDir() + "/t07-tg.db")
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		fn(t, st)
	})
	t.Run(tag+"/postgres", func(t *testing.T) {
		host := os.Getenv("NOFX_TEST_PG_HOST")
		if host == "" {
			t.Skip("NOFX_TEST_PG_HOST not set")
		}
		port := 5432
		if p, err := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT")); err == nil && p > 0 {
			port = p
		}
		baseCfg := store.DBConfig{
			Type: store.DBTypePostgres, Host: host, Port: port,
			User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
			DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
		}
		isoDB := baseCfg.DBName + "_t07tg_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
		adminGDB, err := store.InitGormWithConfig(baseCfg)
		require.NoError(t, err)
		admin, err := store.NewFromGorm(adminGDB)
		require.NoError(t, err)
		require.NoError(t, admin.GormDB().Exec(`CREATE DATABASE `+isoDB).Error)
		t.Cleanup(func() {
			_, _ = admin.GormDB().Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ? AND pid <> pg_backend_pid()`, isoDB).Rows()
			_ = admin.GormDB().Exec(`DROP DATABASE IF EXISTS ` + isoDB).Error
			_ = admin.Close()
		})
		cfg := baseCfg
		cfg.DBName = isoDB
		st, err := store.NewWithConfig(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		fn(t, st)
	})
}

func seedT07TelegramBound(t *testing.T, st *store.Store, userID string, chatID, senderID int64) time.Time {
	t.Helper()
	ctx := context.Background()
	_ = ctx
	require.NoError(t, st.GormDB().Where("id = ?", userID).FirstOrCreate(&store.User{
		ID: userID, Email: userID + "@example.com", PasswordHash: "x",
	}).Error)
	require.NoError(t, st.TelegramConfig().Save("bot-token-t07", ""))
	require.NoError(t, st.TelegramConfig().BindUser(chatID, "@bound_user"))
	require.NoError(t, st.GormDB().Model(&store.TelegramConfig{}).Where("id = 1").Updates(map[string]any{
		"chat_id": chatID, "bound_sender_id": senderID, "updated_at": time.Now().UTC(),
	}).Error)
	cfg, err := st.TelegramConfig().Get()
	require.NoError(t, err)
	require.NotNil(t, cfg.BoundSenderID)
	return cfg.BoundAt
}
