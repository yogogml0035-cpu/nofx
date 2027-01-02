// Package store provides database driver abstraction
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "github.com/lib/pq"  // PostgreSQL driver
	_ "modernc.org/sqlite" // SQLite driver

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// DBType represents database type
type DBType string

const (
	DBTypeSQLite   DBType = "sqlite"
	DBTypePostgres DBType = "postgres"
)

// DBConfig database configuration
type DBConfig struct {
	Type     DBType // sqlite or postgres
	Path     string // SQLite file path (for sqlite)
	Host     string // PostgreSQL host (for postgres)
	Port     int    // PostgreSQL port (for postgres)
	User     string // PostgreSQL user (for postgres)
	Password string // PostgreSQL password (for postgres)
	DBName   string // PostgreSQL database name (for postgres)
	SSLMode  string // PostgreSQL SSL mode (for postgres)
}

// DBDriver database driver abstraction
type DBDriver struct {
	Type DBType
	db   *sql.DB
}

// NewDBDriver creates database driver from config
func NewDBDriver(cfg DBConfig) (*DBDriver, error) {
	var db *sql.DB
	var err error

	switch cfg.Type {
	case DBTypeSQLite:
		db, err = openSQLite(cfg.Path)
	case DBTypePostgres:
		db, err = openPostgres(cfg)
	default:
		return nil, fmt.Errorf("unsupported database type: %s", cfg.Type)
	}

	if err != nil {
		return nil, err
	}

	return &DBDriver{Type: cfg.Type, db: db}, nil
}

// NewDBDriverFromEnv creates database driver from environment variables
// DB_TYPE: sqlite (default) or postgres
// For SQLite: DB_PATH (default: data/data.db)
// For PostgreSQL: DB_HOST, DB_PORT, DB_USER, DB_PASSWORD, DB_NAME, DB_SSLMODE
func NewDBDriverFromEnv() (*DBDriver, error) {
	dbType := DBType(strings.ToLower(getEnv("DB_TYPE", "sqlite")))

	switch dbType {
	case DBTypeSQLite:
		path := getEnv("DB_PATH", "data/data.db")
		return NewDBDriver(DBConfig{Type: DBTypeSQLite, Path: path})

	case DBTypePostgres:
		port := 5432
		if p := os.Getenv("DB_PORT"); p != "" {
			fmt.Sscanf(p, "%d", &port)
		}
		return NewDBDriver(DBConfig{
			Type:     DBTypePostgres,
			Host:     getEnv("DB_HOST", "localhost"),
			Port:     port,
			User:     getEnv("DB_USER", "postgres"),
			Password: os.Getenv("DB_PASSWORD"),
			DBName:   getEnv("DB_NAME", "nofx"),
			SSLMode:  getEnv("DB_SSLMODE", "disable"),
		})

	default:
		return nil, fmt.Errorf("unsupported DB_TYPE: %s (use 'sqlite' or 'postgres')", dbType)
	}
}

// DB returns underlying database connection
func (d *DBDriver) DB() *sql.DB {
	return d.db
}

// Close closes database connection
func (d *DBDriver) Close() error {
	return d.db.Close()
}

// AutoIncrement returns auto-increment syntax for current database
func (d *DBDriver) AutoIncrement() string {
	switch d.Type {
	case DBTypePostgres:
		return "SERIAL"
	default:
		return "INTEGER PRIMARY KEY AUTOINCREMENT"
	}
}

// Placeholder returns placeholder for parameterized queries
// SQLite uses ?, PostgreSQL uses $1, $2, etc.
func (d *DBDriver) Placeholder(index int) string {
	switch d.Type {
	case DBTypePostgres:
		return fmt.Sprintf("$%d", index)
	default:
		return "?"
	}
}

// ConvertPlaceholders converts ? placeholders to database-specific format
func (d *DBDriver) ConvertPlaceholders(query string) string {
	if d.Type != DBTypePostgres {
		return query
	}

	// Convert ? to $1, $2, etc. for PostgreSQL
	result := query
	index := 1
	for strings.Contains(result, "?") {
		result = strings.Replace(result, "?", fmt.Sprintf("$%d", index), 1)
		index++
	}
	return result
}

// TableExists checks if a table exists
func (d *DBDriver) TableExists(tableName string) (bool, error) {
	var exists bool
	var query string

	switch d.Type {
	case DBTypePostgres:
		query = `SELECT EXISTS (
			SELECT FROM information_schema.tables
			WHERE table_schema = 'public' AND table_name = $1
		)`
	default:
		query = `SELECT EXISTS (
			SELECT 1 FROM sqlite_master
			WHERE type = 'table' AND name = ?
		)`
	}

	query = d.ConvertPlaceholders(query)
	err := d.db.QueryRow(query, tableName).Scan(&exists)
	return exists, err
}

// UpsertSyntax returns the upsert syntax for current database
// SQLite: INSERT ... ON CONFLICT(...) DO UPDATE SET ...
// PostgreSQL: INSERT ... ON CONFLICT(...) DO UPDATE SET ...
// Both use the same syntax in modern versions
func (d *DBDriver) UpsertSyntax() string {
	return "ON CONFLICT"
}

// Migration is a one-shot schema or data migration. Backup runs outside the
// conversion transaction so the original rows survive a failed or interrupted
// conversion. Run executes inside a transaction and returns the number of rows
// it changed; the runner records that count with the completion marker.
type Migration struct {
	ID     string
	After  []string
	Backup func(db *gorm.DB) error
	Run    func(tx *gorm.DB) (int64, error)
}

var (
	migrationRegistryMu sync.Mutex
	migrationRegistry   []Migration
)

// RegisterMigration adds a migration to the one-shot runner. Later tickets only
// add a migration file that calls this from init; the runner itself is not
// modified.
func RegisterMigration(m Migration) {
	if m.ID == "" || m.Run == nil {
		panic("store: migration requires ID and Run")
	}
	migrationRegistryMu.Lock()
	defer migrationRegistryMu.Unlock()
	for _, existing := range migrationRegistry {
		if existing.ID == m.ID {
			panic("store: duplicate migration id " + m.ID)
		}
	}
	migrationRegistry = append(migrationRegistry, m)
}

// RunMigrations applies every registered migration that has no completion
// marker. Each migration runs in its own transaction; a failure rolls back that
// migration and leaves the marker absent so a later run can retry.
func (s *Store) RunMigrations() error {
	if s == nil || s.gdb == nil {
		return fmt.Errorf("store: database is not initialized")
	}
	if err := s.gdb.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		id TEXT PRIMARY KEY,
		rows_affected BIGINT NOT NULL DEFAULT 0,
		applied_at TIMESTAMP NOT NULL
	)`).Error; err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	migrationRegistryMu.Lock()
	queued := orderMigrations(migrationRegistry)
	migrationRegistryMu.Unlock()

	for _, migration := range queued {
		applied, err := migrationApplied(s.gdb, migration.ID)
		if err != nil {
			return err
		}
		if applied {
			continue
		}
		if err := applyMigration(s.gdb, migration); err != nil {
			return err
		}
	}
	return nil
}

// orderMigrations sorts registered migrations so dependencies declared in After
// run first while preserving registration order among unconstrained entries.
func orderMigrations(registered []Migration) []Migration {
	byID := make(map[string]Migration, len(registered))
	for _, m := range registered {
		byID[m.ID] = m
	}
	visited := make(map[string]int, len(registered))
	out := make([]Migration, 0, len(registered))
	var visit func(m Migration)
	visit = func(m Migration) {
		switch visited[m.ID] {
		case 2:
			return
		case 1:
			panic("store: migration dependency cycle at " + m.ID)
		}
		visited[m.ID] = 1
		for _, depID := range m.After {
			dep, ok := byID[depID]
			if !ok {
				panic(fmt.Sprintf("store: migration %s depends on unknown migration %s", m.ID, depID))
			}
			visit(dep)
		}
		visited[m.ID] = 2
		out = append(out, m)
	}
	for _, m := range registered {
		visit(m)
	}
	return out
}

func migrationApplied(db *gorm.DB, id string) (bool, error) {
	var count int64
	if err := db.Table("schema_migrations").Where("id = ?", id).Count(&count).Error; err != nil {
		return false, fmt.Errorf("check migration %s: %w", id, err)
	}
	return count > 0, nil
}

// RegisteredMigrationIDs returns every migration ID registered in this build.
func RegisteredMigrationIDs() []string {
	migrationRegistryMu.Lock()
	defer migrationRegistryMu.Unlock()
	ids := make([]string, 0, len(migrationRegistry))
	for _, m := range migrationRegistry {
		ids = append(ids, m.ID)
	}
	return ids
}

// MissingMigrations reports registered migrations that have no completion marker
// in schema_migrations. Callers gate writer startup and recovery on an empty slice.
func (s *Store) MissingMigrations() ([]string, error) {
	if s == nil || s.gdb == nil {
		return nil, fmt.Errorf("store: database is not initialized")
	}
	expected := RegisteredMigrationIDs()
	if !s.gdb.Migrator().HasTable("schema_migrations") {
		return expected, nil
	}
	var applied []string
	if err := s.gdb.Table("schema_migrations").Pluck("id", &applied).Error; err != nil {
		return nil, fmt.Errorf("list schema_migrations: %w", err)
	}
	seen := make(map[string]struct{}, len(applied))
	for _, id := range applied {
		seen[id] = struct{}{}
	}
	var missing []string
	for _, id := range expected {
		if _, ok := seen[id]; !ok {
			missing = append(missing, id)
		}
	}
	return missing, nil
}

// ErrForwardRepairRequired blocks destructive rollback or downgrade once new
// execution, accounting, proposal, or recovery rows have been written.
var ErrForwardRepairRequired = errors.New("new writes exist; database overwrite and downgrade are forbidden, use forward repair")

var newWriterTables = []string{
	"account_execution",
	"account_execution_audit",
	"execution_intents",
	"execution_intent_fills",
	"protection_replacements",
	"trader_contribution_snapshots",
	"trader_contribution_boundary_marks",
	"action_proposals",
	"agent_sessions",
	"agent_tasks",
	"agent_task_events",
	"stop_operations",
	"trader_account_segments",
	"position_lifecycles",
	"position_management_periods",
	"strategy_run_snapshots",
	"trader_fill_legs",
	"trader_fill_sync_cursors",
	"trader_funding_entries",
	"trader_funding_cursors",
	"trader_recalc_cursors",
	"trader_fill_conflicts",
	"grid_execution_actions",
	"grid_action_audits",
	"grid_protection_checks",
	"grid_execution_rounds",
}

// RollbackSafetyReport reports whether restoring a pre-upgrade backup is still safe.
type RollbackSafetyReport struct {
	SafeToRollback bool             `json:"safe_to_rollback"`
	Action         string           `json:"action"`
	NewWrites      map[string]int64 `json:"new_writes"`
}

// CheckRollbackSafety inspects new-writer tables to prevent overwriting a
// database or downgrading to a legacy executor after new writes exist.
func CheckRollbackSafety(db *gorm.DB) (RollbackSafetyReport, error) {
	report := RollbackSafetyReport{
		SafeToRollback: true,
		Action:         "rollback_to_backup",
		NewWrites:      map[string]int64{},
	}
	if db == nil {
		return report, fmt.Errorf("store: database is nil")
	}
	for _, table := range newWriterTables {
		if !db.Migrator().HasTable(table) {
			continue
		}
		var count int64
		if err := db.Table(table).Count(&count).Error; err != nil {
			return report, fmt.Errorf("count %s: %w", table, err)
		}
		if count > 0 {
			report.NewWrites[table] = count
			report.SafeToRollback = false
		}
	}
	if !report.SafeToRollback {
		report.Action = "forward_repair_only"
	}
	return report, nil
}

var migrationInProcessMu sync.Mutex

func sqliteLockFilePath(db *gorm.DB) string {
	dsn := sqliteRawDSN(db)
	if q := strings.IndexByte(dsn, '?'); q >= 0 {
		dsn = dsn[:q]
	}
	dsn = strings.TrimPrefix(dsn, "file:")
	if dsn == "" || dsn == ":memory:" {
		return ""
	}
	return dsn + ".migration.lock"
}

func sqliteRawDSN(db *gorm.DB) string {
	switch d := db.Dialector.(type) {
	case sqlite.Dialector:
		return d.DSN
	case *sqlite.Dialector:
		return d.DSN
	}
	return ""
}

// sqliteMigrationTxDB opens a dedicated single-connection SQLite handle with
// BEGIN IMMEDIATE (_txlock=immediate) ONLY for this migration transaction. Normal
// InitGorm pools keep deferred BEGIN so unrelated callback/concurrency tests are
// unaffected. In-memory databases share the existing handle under process mutex.
func sqliteMigrationTxDB(db *gorm.DB) (*gorm.DB, func(), error) {
	dsn := sqliteRawDSN(db)
	if dsn == "" || dsn == ":memory:" || strings.Contains(dsn, "mode=memory") {
		return db, func() {}, nil
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	cfg := &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}
	if db.Config != nil && db.Config.NowFunc != nil {
		cfg.NowFunc = db.Config.NowFunc
	}
	migDB, err := gorm.Open(sqlite.Open(dsn+sep+"_txlock=immediate&_busy_timeout=30000&_foreign_keys=on"), cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("open migration sqlite handle: %w", err)
	}
	sqlDB, err := migDB.DB()
	if err != nil {
		return nil, nil, err
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	migDB.Exec(`PRAGMA foreign_keys = ON`)
	migDB.Exec(`PRAGMA busy_timeout = 30000`)
	return migDB, func() { _ = sqlDB.Close() }, nil
}

func migrationAdvisoryLockKey(id string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("nofx-migration-lock:" + id))
	return int64(h.Sum64())
}

func applyMigration(db *gorm.DB, migration Migration) error {
	if migration.Backup != nil {
		if err := migration.Backup(db); err != nil {
			return fmt.Errorf("migration %s backup failed: %w", migration.ID, err)
		}
	}
	// Serialize in-process callers first, then cross-process lock (SQLite flock /
	// PG advisory xact lock), then re-check marker INSIDE the transaction before
	// running any migration body work.
	migrationInProcessMu.Lock()
	defer migrationInProcessMu.Unlock()

	var lockFile *os.File
	if db.Dialector.Name() == "sqlite" {
		if lockPath := sqliteLockFilePath(db); lockPath != "" {
			f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
			if err != nil {
				return fmt.Errorf("migration %s open lock file: %w", migration.ID, err)
			}
			if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
				_ = f.Close()
				return fmt.Errorf("migration %s flock: %w", migration.ID, err)
			}
			lockFile = f
		}
	}
	if lockFile != nil {
		defer func() {
			_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
			_ = lockFile.Close()
		}()
	}

	txDB, closeTxDB, err := sqliteMigrationTxDB(db)
	if err != nil {
		return err
	}
	defer closeTxDB()

	return txDB.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			// pg_advisory_xact_lock returns void: execute via Exec, never Scan into string.
			if err := tx.Exec(`SELECT pg_advisory_xact_lock(?)`, migrationAdvisoryLockKey(migration.ID)).Error; err != nil {
				return fmt.Errorf("migration %s advisory lock: %w", migration.ID, err)
			}
		}
		applied, err := migrationApplied(tx, migration.ID)
		if err != nil {
			return fmt.Errorf("migration %s in-tx applied check: %w", migration.ID, err)
		}
		if applied {
			return nil
		}
		rows, err := migration.Run(tx)
		if err != nil {
			return fmt.Errorf("migration %s failed: %w", migration.ID, err)
		}
		if err := tx.Exec(
			`INSERT INTO schema_migrations (id, rows_affected, applied_at) VALUES (?, ?, ?)`,
			migration.ID, rows, time.Now().UTC(),
		).Error; err != nil {
			return fmt.Errorf("record migration %s: %w", migration.ID, err)
		}
		return nil
	})
}

// openSQLite opens SQLite database
func openSQLite(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("failed to open SQLite database: %w", err)
	}

	// SQLite configuration
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	// Enable foreign key constraints
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to enable foreign keys: %w", err)
	}

	// Use DELETE mode for Docker compatibility
	if _, err := db.Exec("PRAGMA journal_mode=DELETE"); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to set journal_mode: %w", err)
	}

	// Set synchronous=FULL
	if _, err := db.Exec("PRAGMA synchronous=FULL"); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to set synchronous: %w", err)
	}

	// Set busy_timeout
	if _, err := db.Exec("PRAGMA busy_timeout = 5000"); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to set busy_timeout: %w", err)
	}

	return db, nil
}

// openPostgres opens PostgreSQL database
func openPostgres(cfg DBConfig) (*sql.DB, error) {
	connStr := fmt.Sprintf(
		"host=%s port=%d user=%s password=%s dbname=%s sslmode=%s",
		cfg.Host, cfg.Port, cfg.User, cfg.Password, cfg.DBName, cfg.SSLMode,
	)

	db, err := sql.Open("postgres", connStr)
	if err != nil {
		return nil, fmt.Errorf("failed to open PostgreSQL database: %w", err)
	}

	// PostgreSQL configuration
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(5)

	// Test connection
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to connect to PostgreSQL: %w", err)
	}

	return db, nil
}

// getEnv gets environment variable with default value
func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// convertQuery converts ? placeholders to $1, $2 for PostgreSQL
// and handles other database-specific syntax differences
func convertQuery(query string, dbType DBType) string {
	if dbType != DBTypePostgres {
		return query
	}
	result := query

	// Convert ? to $1, $2, etc. for PostgreSQL
	index := 1
	for strings.Contains(result, "?") {
		result = strings.Replace(result, "?", fmt.Sprintf("$%d", index), 1)
		index++
	}

	// Convert datetime('now') to CURRENT_TIMESTAMP
	result = strings.ReplaceAll(result, "datetime('now')", "CURRENT_TIMESTAMP")

	// Remove datetime() wrapper for ORDER BY (PostgreSQL timestamps sort correctly)
	// This handles patterns like "ORDER BY datetime(column) DESC"
	result = strings.ReplaceAll(result, "datetime(updated_at)", "updated_at")
	result = strings.ReplaceAll(result, "datetime(created_at)", "created_at")

	return result
}

// boolDefault returns database-appropriate boolean default for COALESCE
// Use in queries like: COALESCE(column, %s)
func boolDefault(dbType DBType, value bool) string {
	if dbType == DBTypePostgres {
		if value {
			return "TRUE"
		}
		return "FALSE"
	}
	if value {
		return "1"
	}
	return "0"
}
