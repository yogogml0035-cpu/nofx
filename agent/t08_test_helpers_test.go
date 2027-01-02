package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"nofx/store"
)

func t08AgentRandHex(n int) string {
	b := make([]byte, n)
	_, err := rand.Read(b)
	if err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func t08AgentPGConfig(dbName string) store.DBConfig {
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	if port <= 0 {
		port = 5448
	}
	return store.DBConfig{
		Type: store.DBTypePostgres, Host: os.Getenv("NOFX_TEST_PG_HOST"), Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: dbName, SSLMode: "disable",
	}
}

func t08AgentOpenIsolatedPGStore(t *testing.T, label string) *store.Store {
	t.Helper()
	require.NotEmpty(t, os.Getenv("NOFX_TEST_PG_HOST"))
	adminCfg := t08AgentPGConfig(os.Getenv("NOFX_TEST_PG_DB"))
	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable",
		adminCfg.Host, adminCfg.Port, adminCfg.User, adminCfg.Password, adminCfg.DBName)
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	name := "t08a_" + label + "_" + t08AgentRandHex(4)
	require.NoError(t, admin.Exec(`CREATE DATABASE "`+name+`"`).Error)
	st, err := store.NewWithConfig(t08AgentPGConfig(name))
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = st.Close()
		_ = admin.Exec(`DROP DATABASE IF EXISTS "` + name + `" WITH (FORCE)`).Error
		if sqlDB, derr := admin.DB(); derr == nil {
			_ = sqlDB.Close()
		}
	})
	return st
}

func t08AgentDualStores(t *testing.T, label string, fn func(t *testing.T, dialect string, st *store.Store)) {
	t.Helper()
	dialects := []string{"sqlite"}
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		dialects = append(dialects, "postgres")
	}
	for _, d := range dialects {
		t.Run(d, func(t *testing.T) {
			if d == "postgres" {
				fn(t, d, t08AgentOpenIsolatedPGStore(t, label))
				return
			}
			st, err := store.New(filepath.Join(t.TempDir(), "t08a.db"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			fn(t, d, st)
		})
	}
}

func t08AgentWebCtx(userID, channel string) context.Context {
	ctx := context.Background()
	ctx = WithStoreUserID(ctx, userID)
	ctx = WithSessionPolicy(ctx, SessionPolicy{Authenticated: true, CanExecuteTrade: true})
	if channel != "" {
		ctx = WithProposalChannel(ctx, channel)
	}
	return ctx
}

func t08AgentHTTPReq(userID, channel, method, path, body string) (*httptest.ResponseRecorder, *http.Request) {
	var rdr *strings.Reader
	if body == "" {
		rdr = strings.NewReader("")
	} else {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rdr).WithContext(t08AgentWebCtx(userID, channel))
	req.Header.Set("Content-Type", "application/json")
	return httptest.NewRecorder(), req
}

func t08AgentNewWebHandler(st *store.Store) (*Agent, *WebHandler) {
	ag := New(nil, st, nil, slog.Default())
	return ag, NewWebHandler(ag, slog.Default())
}

func t08WarningsText(ws []ProposalWarning, lang string) string {
	parts := make([]string, 0, len(ws))
	for _, w := range ws {
		parts = append(parts, RenderProposalWarning(w, lang))
	}
	return strings.Join(parts, "\n")
}

func t08HasDiffField(items []ProposalDiffItem, field string) bool {
	for _, it := range items {
		if it.Field == field {
			return true
		}
	}
	return false
}

func t08DiffValuesText(items []ProposalDiffItem) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, it.After)
	}
	return strings.Join(parts, "\n")
}
