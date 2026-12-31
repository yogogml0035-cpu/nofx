package store

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func t08RandHex(n int) string {
	b := make([]byte, n)
	_, err := rand.Read(b)
	if err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func t08PGEnvConfig(dbName string) DBConfig {
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	if port <= 0 {
		port = 5448
	}
	return DBConfig{
		Type: DBTypePostgres, Host: os.Getenv("NOFX_TEST_PG_HOST"), Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: dbName, SSLMode: "disable",
	}
}

func t08OpenIsolatedPostgresStore(t *testing.T, label string) *Store {
	t.Helper()
	require.NotEmpty(t, os.Getenv("NOFX_TEST_PG_HOST"), "PG host required for isolated PG store")
	baseName := t08PGEnvConfig("postgres").DBName
	adminCfg := t08PGEnvConfig(baseName)
	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable",
		adminCfg.Host, adminCfg.Port, adminCfg.User, adminCfg.Password, adminCfg.DBName)
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	name := "t08_" + label + "_" + t08RandHex(4)
	require.NoError(t, admin.Exec(`CREATE DATABASE "`+name+`"`).Error)
	cfg := t08PGEnvConfig(name)
	st, err := NewWithConfig(cfg)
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

func t08OpenDualStores(t *testing.T, label string, fn func(t *testing.T, dialect string, st *Store)) {
	t.Helper()
	dialects := []string{"sqlite"}
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		dialects = append(dialects, "postgres")
	}
	for _, d := range dialects {
		t.Run(d, func(t *testing.T) {
			if d == "postgres" {
				st := t08OpenIsolatedPostgresStore(t, label)
				fn(t, d, st)
				return
			}
			st, err := New(filepath.Join(t.TempDir(), "t08.db"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			fn(t, d, st)
		})
	}
}
