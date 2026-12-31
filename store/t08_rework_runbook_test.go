package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func t08rbRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	require.NoError(t, err)
	for dir := wd; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
	}
	require.FailNow(t, "go.mod not found above working directory", "wd=%s", wd)
	return ""
}

func t08rbRunbookSection(t *testing.T, headingPrefix, nextHeadingPrefix string) string {
	t.Helper()
	root := t08rbRepoRoot(t)
	b, err := os.ReadFile(filepath.Join(root, "docs/guides/first-switch-runbook.zh-CN.md"))
	require.NoError(t, err)
	text := string(b)
	start := strings.Index(text, headingPrefix)
	require.GreaterOrEqual(t, start, 0, "runbook heading %q must exist", headingPrefix)
	rest := text[start+len(headingPrefix):]
	end := strings.Index(rest, nextHeadingPrefix)
	require.GreaterOrEqual(t, end, 0, "next heading %q must exist after %q", nextHeadingPrefix, headingPrefix)
	return text[start : start+len(headingPrefix)+end]
}

type t08rbProcResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

func t08rbBuildRunbookCLI(t *testing.T) (binPath, cliSrcPath, repoRoot string) {
	t.Helper()
	sec6 := t08rbRunbookSection(t, "## 6. ", "\n## 7. ")
	re := regexp.MustCompile("(?s)```go\\n(//go:build ignore.*?)\\n```")
	m := re.FindStringSubmatch(sec6)
	require.NotNil(t, m, "section 6 must contain a fenced go block starting with //go:build ignore")
	cliSrcPath = filepath.Join(t.TempDir(), "watermark_cli.go")
	require.NoError(t, os.WriteFile(cliSrcPath, []byte(m[1]+"\n"), 0o600))
	repoRoot = t08rbRepoRoot(t)
	binPath = filepath.Join(t.TempDir(), "watermark_cli")

	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", binPath, cliSrcPath)
	cmd.Dir = repoRoot
	cmd.Env = t08rbGoBuildEnv()
	var outBuf, errBuf strings.Builder
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	require.NoError(t, err, "extracted runbook go block must compile cleanly: stdout=%s stderr=%s", outBuf.String(), errBuf.String())
	return binPath, cliSrcPath, repoRoot
}

func t08rbGoBuildEnv() []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"TMPDIR=" + os.TempDir(),
		"CGO_ENABLED=1",
		"GOFLAGS=-p=1",
	}
	for _, k := range []string{"GOCACHE", "GOPATH", "GOMODCACHE", "GOPROXY", "CC", "CXX"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func t08rbRunCLI(t *testing.T, binPath string, env map[string]string, mode, file string) t08rbProcResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, mode, file)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"TMPDIR=" + os.TempDir(),
	}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var outBuf, errBuf strings.Builder
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	return t08rbProcResult{ExitCode: code, Stdout: outBuf.String(), Stderr: errBuf.String()}
}

type t08rbDBState struct {
	SchemaHash   string
	RowsHash     string
	HasTitle     bool
	PendingCount int64
	MigCount     int64
}

func t08rbNormalizeVal(v any) any {
	switch x := v.(type) {
	case []byte:
		return string(x)
	default:
		return x
	}
}

func t08rbQueryRowsJSON(t *testing.T, gdb *gorm.DB, query string, args ...any) ([]string, error) {
	t.Helper()
	rows, err := gdb.Raw(query, args...).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []string{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if serr := rows.Scan(ptrs...); serr != nil {
			return nil, serr
		}
		m := make(map[string]any, len(cols))
		for i, c := range cols {
			m[c] = t08rbNormalizeVal(vals[i])
		}
		b, merr := json.Marshal(m)
		if merr != nil {
			return nil, merr
		}
		out = append(out, string(b))
	}
	if rerr := rows.Err(); rerr != nil {
		return nil, rerr
	}
	sort.Strings(out)
	return out, nil
}

func t08rbSnapshotDB(t *testing.T, gdb *gorm.DB) t08rbDBState {
	t.Helper()
	isPG := gdb.Dialector.Name() == "postgres"
	var schemaQ string
	if isPG {
		schemaQ = `SELECT table_name, column_name, data_type, is_nullable, COALESCE(column_default, '') AS column_default FROM information_schema.columns WHERE table_schema = current_schema() ORDER BY table_name, ordinal_position`
	} else {
		schemaQ = `SELECT type, name, tbl_name, COALESCE(sql, '') AS sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`
	}
	schemaRows, err := t08rbQueryRowsJSON(t, gdb, schemaQ)
	require.NoError(t, err)
	schemaSum := sha256.Sum256([]byte(strings.Join(schemaRows, "\n")))

	var tableQ string
	if isPG {
		tableQ = `SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE' ORDER BY table_name`
	} else {
		tableQ = `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`
	}
	tRows, err := t08rbQueryRowsJSON(t, gdb, tableQ)
	require.NoError(t, err)
	tables := []string{}
	for _, tr := range tRows {
		m := map[string]any{}
		require.NoError(t, json.Unmarshal([]byte(tr), &m))
		for _, v := range m {
			tables = append(tables, fmt.Sprint(v))
		}
	}
	sort.Strings(tables)
	allTableLines := []string{}
	for _, tbl := range tables {
		rowJSONs, rerr := t08rbQueryRowsJSON(t, gdb, `SELECT * FROM "`+strings.ReplaceAll(tbl, `"`, `""`)+`"`)
		require.NoError(t, rerr, "snapshot table %s rows", tbl)
		allTableLines = append(allTableLines, fmt.Sprintf("TABLE %s rows=%d hash=%x", tbl, len(rowJSONs), sha256.Sum256([]byte(strings.Join(rowJSONs, "\n")))))
	}
	rowsSum := sha256.Sum256([]byte(strings.Join(allTableLines, "\n")))

	titleCnt := int64(0)
	if isPG {
		require.NoError(t, gdb.Raw(`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'action_proposals' AND column_name = 'title'`).Scan(&titleCnt).Error)
	} else {
		require.NoError(t, gdb.Raw(`SELECT COUNT(*) FROM pragma_table_info('action_proposals') WHERE name = 'title'`).Scan(&titleCnt).Error)
	}
	var pendCount, migCount int64
	require.NoError(t, gdb.Raw(`SELECT COUNT(*) FROM action_proposals WHERE status = 'pending'`).Scan(&pendCount).Error)
	require.NoError(t, gdb.Raw(`SELECT COUNT(*) FROM schema_migrations`).Scan(&migCount).Error)
	return t08rbDBState{
		SchemaHash:   hex.EncodeToString(schemaSum[:]),
		RowsHash:     hex.EncodeToString(rowsSum[:]),
		HasTitle:     titleCnt > 0,
		PendingCount: pendCount,
		MigCount:     migCount,
	}
}

func t08rbOpenSQLiteRaw(t *testing.T, path string) *gorm.DB {
	t.Helper()
	gdb, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	return gdb
}

func t08rbCloseGDB(t *testing.T, gdb *gorm.DB) {
	t.Helper()
	if gdb == nil {
		return
	}
	if sqlDB, err := gdb.DB(); err == nil {
		_ = sqlDB.Close()
	}
}

func TestT08ReworkRunbookCaptureVerifyNeverMigrateOrWrite(t *testing.T) {
	binPath, cliSrcPath, repoRoot := t08rbBuildRunbookCLI(t)

	t.Run("sqlite", func(t *testing.T) {
		makeV1DB := func(name string) string {
			path := filepath.Join(t.TempDir(), name)
			st, err := New(path)
			require.NoError(t, err)
			t08migBuildV1Fixture(t, "sqlite", st, false)
			require.NoError(t, st.GormDB().Exec(`PRAGMA wal_checkpoint(TRUNCATE)`).Error)
			require.NoError(t, st.Close())
			return path
		}
		sqliteEnv := func(path string) map[string]string {
			return map[string]string{"WATERMARK_SQLITE_PATH": path}
		}

		dbA := makeV1DB("capture_v1.db")
		rawA := t08rbOpenSQLiteRaw(t, dbA)
		beforeA := t08rbSnapshotDB(t, rawA)
		t08rbCloseGDB(t, rawA)
		require.True(t, beforeA.HasTitle)
		require.Equal(t, int64(16), beforeA.MigCount, "pre-upgrade fixture must have 16 migration markers")
		require.Greater(t, beforeA.PendingCount, int64(0))

		baseAJSON := filepath.Join(t.TempDir(), "runbook-base-a.json")
		capRes := t08rbRunCLI(t, binPath, sqliteEnv(dbA), "capture", baseAJSON)
		t.Logf("literal capture on pre-upgrade SQLite: exit=%d stdout=%q stderr=%q", capRes.ExitCode, capRes.Stdout, capRes.Stderr)
		assert.Equal(t, 0, capRes.ExitCode, "capture must exit 0")

		rawA2 := t08rbOpenSQLiteRaw(t, dbA)
		afterCapA := t08rbSnapshotDB(t, rawA2)
		t.Logf("capture effect: has_title before=%v after=%v; pending before=%d after=%d; mig_rows before=%d after=%d; schema_same=%v rows_same=%v",
			beforeA.HasTitle, afterCapA.HasTitle, beforeA.PendingCount, afterCapA.PendingCount, beforeA.MigCount, afterCapA.MigCount,
			beforeA.SchemaHash == afterCapA.SchemaHash, beforeA.RowsHash == afterCapA.RowsHash)
		assert.Equal(t, beforeA.HasTitle, afterCapA.HasTitle, "runbook capture must NOT migrate pre-upgrade DB: has_title changed from %v to %v", beforeA.HasTitle, afterCapA.HasTitle)
		assert.Equal(t, beforeA.PendingCount, afterCapA.PendingCount, "capture must not supersede pending rows")
		assert.Equal(t, beforeA.MigCount, afterCapA.MigCount, "capture must not add schema_migrations rows")
		assert.Equal(t, beforeA.SchemaHash, afterCapA.SchemaHash, "capture must not change DB schema hash")
		assert.Equal(t, beforeA.RowsHash, afterCapA.RowsHash, "capture must not change any table row content hash")
		t08rbCloseGDB(t, rawA2)

		dbB := makeV1DB("verify_pre_v1.db")
		rawB := t08rbOpenSQLiteRaw(t, dbB)
		wmB, err := CaptureUpgradeWatermark(rawB)
		require.NoError(t, err)
		wmBBytes, err := json.Marshal(wmB)
		require.NoError(t, err)
		baseBJSON := filepath.Join(t.TempDir(), "raw-base-b.json")
		require.NoError(t, os.WriteFile(baseBJSON, wmBBytes, 0o600))
		beforeVB := t08rbSnapshotDB(t, rawB)
		t08rbCloseGDB(t, rawB)

		verPre := t08rbRunCLI(t, binPath, sqliteEnv(dbB), "verify", baseBJSON)
		rawB2 := t08rbOpenSQLiteRaw(t, dbB)
		afterVB := t08rbSnapshotDB(t, rawB2)
		t.Logf("literal verify on untouched pre-upgrade SQLite: exit=%d has_title before=%v after=%v schema_same=%v rows_same=%v",
			verPre.ExitCode, beforeVB.HasTitle, afterVB.HasTitle, beforeVB.SchemaHash == afterVB.SchemaHash, beforeVB.RowsHash == afterVB.RowsHash)
		assert.Equal(t, 0, verPre.ExitCode)
		assert.True(t, afterVB.HasTitle, "runbook verify must NOT migrate pre-upgrade DB: has_title changed from %v to %v", beforeVB.HasTitle, afterVB.HasTitle)
		assert.Equal(t, beforeVB.SchemaHash, afterVB.SchemaHash, "verify must leave pre-upgrade schema hash unchanged")
		assert.Equal(t, beforeVB.RowsHash, afterVB.RowsHash, "verify must leave pre-upgrade row hash unchanged")
		t08rbCloseGDB(t, rawB2)
		if afterCapA.SchemaHash != beforeA.SchemaHash || afterCapA.RowsHash != beforeA.RowsHash || afterCapA.HasTitle != beforeA.HasTitle {
			t.FailNow()
		}

		stMig, err := New(dbA)
		require.NoError(t, err)
		missing, mErr := stMig.MissingMigrations()
		require.NoError(t, mErr)
		require.Empty(t, missing)
		require.NoError(t, stMig.GormDB().Exec(`PRAGMA wal_checkpoint(TRUNCATE)`).Error)
		require.NoError(t, stMig.Close())

		rawM1 := t08rbOpenSQLiteRaw(t, dbA)
		beforeMigVer := t08rbSnapshotDB(t, rawM1)
		t08rbCloseGDB(t, rawM1)
		require.False(t, beforeMigVer.HasTitle)
		require.Equal(t, int64(17), beforeMigVer.MigCount)

		verMig := t08rbRunCLI(t, binPath, sqliteEnv(dbA), "verify", baseAJSON)
		rawM2 := t08rbOpenSQLiteRaw(t, dbA)
		afterMigVer := t08rbSnapshotDB(t, rawM2)
		t.Logf("literal verify after real migration on SQLite: exit=%d stdout=%s", verMig.ExitCode, verMig.Stdout)
		assert.Equal(t, 0, verMig.ExitCode, "clean pre-capture -> migrate -> verify must exit 0: stdout=%s stderr=%s", verMig.Stdout, verMig.Stderr)
		assert.Contains(t, verMig.Stdout, `"safe_to_rollback":true`)
		assert.Equal(t, beforeMigVer.SchemaHash, afterMigVer.SchemaHash)
		assert.Equal(t, beforeMigVer.RowsHash, afterMigVer.RowsHash)

		require.NoError(t, rawM2.Exec(`UPDATE execution_intents SET stage='sent', exchange_order_id='RB-CLI-ORD-1', filled_quantity=1 WHERE id='op_t08mig_exec_prep'`).Error)
		verMut := t08rbRunCLI(t, binPath, sqliteEnv(dbA), "verify", baseAJSON)
		t.Logf("verify after intent stage advance on SQLite: exit=%d stdout=%s", verMut.ExitCode, verMut.Stdout)
		assert.Equal(t, 2, verMut.ExitCode, "binary verify must exit 2 when SafeToRollback=false: stdout=%s stderr=%s", verMut.Stdout, verMut.Stderr)
		assert.Contains(t, verMut.Stdout, `"safe_to_rollback":false`)
		assert.Contains(t, verMut.Stdout, `"action":"forward_repair_only"`)
		t08rbCloseGDB(t, rawM2)

		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "go", "run", cliSrcPath, "verify", baseAJSON)
		cmd.Dir = repoRoot
		cmd.Env = append(t08rbGoBuildEnv(), "WATERMARK_SQLITE_PATH="+dbA)
		goRunOut, goRunErr := cmd.CombinedOutput()
		t.Logf("literal go run verify negative case: err=%v output=%s", goRunErr, string(goRunOut))
		assert.Error(t, goRunErr, "go run verify must exit non-zero when SafeToRollback=false")

		runbookText, _ := os.ReadFile(filepath.Join(repoRoot, "docs/guides/first-switch-runbook.zh-CN.md"))
		assert.Contains(t, string(runbookText), "exit status 2", "runbook must document go run wrapper exit code semantics")
	})

	if strings.TrimSpace(os.Getenv("NOFX_TEST_PG_HOST")) != "" {
		t.Run("postgres", func(t *testing.T) {
			st, pgCfg := t08migOpenPGIsolated(t, "rwrbcli")
			t.Cleanup(func() { _ = st.Close() })
			t08migBuildV1Fixture(t, "postgres", st, false)
			pgEnv := map[string]string{
				"NOFX_TEST_PG_HOST":     pgCfg.Host,
				"NOFX_TEST_PG_PORT":     strconv.Itoa(pgCfg.Port),
				"NOFX_TEST_PG_USER":     pgCfg.User,
				"NOFX_TEST_PG_PASSWORD": pgCfg.Password,
				"NOFX_TEST_PG_DB":       pgCfg.DBName,
			}
			beforeA := t08rbSnapshotDB(t, st.GormDB())
			require.True(t, beforeA.HasTitle)
			require.Equal(t, int64(16), beforeA.MigCount)

			baseJSON := filepath.Join(t.TempDir(), "pg-base.json")
			capRes := t08rbRunCLI(t, binPath, pgEnv, "capture", baseJSON)
			afterCap := t08rbSnapshotDB(t, st.GormDB())
			t.Logf("PG literal capture: exit=%d has_title before=%v after=%v schema_same=%v rows_same=%v",
				capRes.ExitCode, beforeA.HasTitle, afterCap.HasTitle, beforeA.SchemaHash == afterCap.SchemaHash, beforeA.RowsHash == afterCap.RowsHash)
			assert.Equal(t, 0, capRes.ExitCode, "PG capture exit: stderr=%s", capRes.Stderr)
			assert.Equal(t, beforeA.HasTitle, afterCap.HasTitle, "PG capture must not migrate pre-upgrade DB: has_title %v -> %v", beforeA.HasTitle, afterCap.HasTitle)
			assert.Equal(t, beforeA.SchemaHash, afterCap.SchemaHash)
			assert.Equal(t, beforeA.RowsHash, afterCap.RowsHash)
			assert.Equal(t, beforeA.MigCount, afterCap.MigCount)
			if afterCap.SchemaHash != beforeA.SchemaHash || afterCap.RowsHash != beforeA.RowsHash {
				t.FailNow()
			}

			verPre := t08rbRunCLI(t, binPath, pgEnv, "verify", baseJSON)
			afterVerPre := t08rbSnapshotDB(t, st.GormDB())
			assert.Equal(t, 0, verPre.ExitCode)
			assert.True(t, afterVerPre.HasTitle, "PG verify on pre-upgrade DB must not drop title column: has_title %v -> %v", beforeA.HasTitle, afterVerPre.HasTitle)
			assert.Equal(t, beforeA.SchemaHash, afterVerPre.SchemaHash)
			assert.Equal(t, beforeA.RowsHash, afterVerPre.RowsHash)

			require.NoError(t, st.RunMigrations())
			beforeMigVer := t08rbSnapshotDB(t, st.GormDB())
			verMig := t08rbRunCLI(t, binPath, pgEnv, "verify", baseJSON)
			afterMigVer := t08rbSnapshotDB(t, st.GormDB())
			t.Logf("PG literal verify after real migration: exit=%d stdout=%s", verMig.ExitCode, verMig.Stdout)
			assert.Equal(t, 0, verMig.ExitCode, "PG clean migration verify must exit 0: %s %s", verMig.Stdout, verMig.Stderr)
			assert.Contains(t, verMig.Stdout, `"safe_to_rollback":true`)
			assert.Equal(t, beforeMigVer.SchemaHash, afterMigVer.SchemaHash)
			assert.Equal(t, beforeMigVer.RowsHash, afterMigVer.RowsHash)

			require.NoError(t, st.GormDB().Exec(`UPDATE execution_intents SET stage='sent', exchange_order_id='RB-PG-ORD-1' WHERE id='op_t08mig_exec_prep'`).Error)
			verMut := t08rbRunCLI(t, binPath, pgEnv, "verify", baseJSON)
			assert.Equal(t, 2, verMut.ExitCode, "PG verify must exit 2 on new execution advance: %s", verMut.Stdout)
			assert.Contains(t, verMut.Stdout, `"safe_to_rollback":false`)
		})
	}
}

type t08rbSQLBlock struct {
	Dialect string
	SQL     string
}

func t08rbSection5SQLBlocks(t *testing.T) []t08rbSQLBlock {
	t.Helper()
	sec5 := t08rbRunbookSection(t, "## 5. ", "\n## 6. ")
	shRe := regexp.MustCompile("(?s)```(?:sh|bash|shell)\\n(.*?)\\n```")
	require.Empty(t, shRe.FindAllStringSubmatch(sec5, -1), "all executable checks in section 5 must be pure SQL fenced blocks so they run verbatim on both DBs")
	sqlRe := regexp.MustCompile("(?s)```sql\\n(.*?)\n[ \t]*```")
	matches := sqlRe.FindAllStringSubmatch(sec5, -1)
	blocks := []t08rbSQLBlock{}
	for _, m := range matches {
		body := strings.TrimSpace(m[1])
		lines := strings.Split(body, "\n")
		dialect := ""
		switch {
		case strings.Contains(lines[0], "dialect: both"):
			dialect = "both"
		case strings.Contains(lines[0], "dialect: sqlite"):
			dialect = "sqlite"
		case strings.Contains(lines[0], "dialect: postgres"):
			dialect = "postgres"
		}
		require.NotEmpty(t, dialect, "each section 5 sql block must start with a dialect comment (both|sqlite|postgres)")
		q := strings.TrimSpace(body)
		q = strings.TrimSuffix(q, ";")
		q = strings.TrimSpace(q)
		require.False(t, strings.Contains(q, ";"), "each section 5 sql block must be a single query so tests and CLI clients execute identical SQL")
		blocks = append(blocks, t08rbSQLBlock{Dialect: dialect, SQL: q})
	}
	return blocks
}

func t08rbExecSQLBlock(t *testing.T, gdb *gorm.DB, b t08rbSQLBlock) []map[string]any {
	t.Helper()
	rows, err := gdb.Raw(b.SQL).Rows()
	require.NoError(t, err, "section 5 SQL must execute without syntax/column errors: %s", b.SQL)
	defer rows.Close()
	cols, err := rows.Columns()
	require.NoError(t, err)
	out := []map[string]any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		require.NoError(t, rows.Scan(ptrs...))
		m := make(map[string]any, len(cols))
		for i, c := range cols {
			m[c] = t08rbNormalizeVal(vals[i])
		}
		out = append(out, m)
	}
	require.NoError(t, rows.Err())
	return out
}

func TestT08ReworkRunbookSection5SQLChecksVerbatim(t *testing.T) {
	blocks := t08rbSection5SQLBlocks(t)
	require.GreaterOrEqual(t, len(blocks), 3, "section 5 must include concrete executable SQL checks for SQLite and PostgreSQL")

	applicable := func(dialect string) []t08rbSQLBlock {
		out := []t08rbSQLBlock{}
		for _, b := range blocks {
			if b.Dialect == "both" || b.Dialect == dialect {
				out = append(out, b)
			}
		}
		return out
	}

	stSQL, err := New(filepath.Join(t.TempDir(), "s5.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = stSQL.Close() })
	t08migBuildV1Fixture(t, "sqlite", stSQL, false)
	require.NoError(t, stSQL.RunMigrations())
	for i, b := range applicable("sqlite") {
		rows := t08rbExecSQLBlock(t, stSQL.GormDB(), b)
		t.Logf("SQLite section5 block #%d (%s) violation rows=%v", i, b.Dialect, rows)
		assert.Len(t, rows, 0, "section 5 SQL block on healthy migrated SQLite must return 0 rows: %+v\nSQL: %s", rows, b.SQL)
	}

	errRB := errors.New("rollback_negative_control")
	for _, neg := range []struct {
		name string
		mut  string
	}{
		{"drop_action_proposals_telegram_message_id", `ALTER TABLE action_proposals DROP COLUMN telegram_message_id`},
		{"readd_forbidden_title_on_action_proposals", `ALTER TABLE action_proposals ADD COLUMN title TEXT DEFAULT ''`},
		{"add_wrong_telegram_message_id_on_telegram_configs", `ALTER TABLE telegram_configs ADD COLUMN telegram_message_id INTEGER`},
		{"empty_bound_nonce_on_bound_row", `UPDATE telegram_configs SET bound_nonce = '' WHERE id = 1`},
	} {
		t.Run("sqlite_negative/"+neg.name, func(t *testing.T) {
			txErr := stSQL.GormDB().Transaction(func(tx *gorm.DB) error {
				require.NoError(t, tx.Exec(neg.mut).Error)
				foundViolation := false
				for _, b := range applicable("sqlite") {
					rows, err := t08rbQueryRowsJSON(t, tx, b.SQL)
					if err == nil && len(rows) > 0 {
						foundViolation = true
					}
				}
				assert.True(t, foundViolation, "runbook section 5 SQL must catch injected fault %s", neg.name)
				return errRB
			})
			require.True(t, errors.Is(txErr, errRB))
		})
	}

	if strings.TrimSpace(os.Getenv("NOFX_TEST_PG_HOST")) != "" {
		t.Run("postgres_section5", func(t *testing.T) {
			stPG, _ := t08migOpenPGIsolated(t, "rws5")
			t.Cleanup(func() { _ = stPG.Close() })
			t08migBuildV1Fixture(t, "postgres", stPG, false)
			require.NoError(t, stPG.RunMigrations())
			for i, b := range applicable("postgres") {
				rows := t08rbExecSQLBlock(t, stPG.GormDB(), b)
				t.Logf("PG section5 block #%d (%s) violation rows=%v", i, b.Dialect, rows)
				assert.Len(t, rows, 0, "section 5 SQL block on healthy migrated PG must return 0 rows: %+v\nSQL: %s", rows, b.SQL)
			}
			txErr := stPG.GormDB().Transaction(func(tx *gorm.DB) error {
				require.NoError(t, tx.Exec(`ALTER TABLE action_proposals DROP COLUMN telegram_message_id`).Error)
				foundViolation := false
				for _, b := range applicable("postgres") {
					rows, err := t08rbQueryRowsJSON(t, tx, b.SQL)
					if err == nil && len(rows) > 0 {
						foundViolation = true
					}
				}
				assert.True(t, foundViolation, "PG section 5 SQL must catch dropped action_proposals.telegram_message_id")
				return errRB
			})
			require.True(t, errors.Is(txErr, errRB))
		})
	}
}
