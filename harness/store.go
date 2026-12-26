package harness

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// Store is the Harness-owned SQLite store. It never opens the business DB.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS tasks (
  task_id TEXT PRIMARY KEY,
  attempt INTEGER NOT NULL,
  digest TEXT NOT NULL,
  role TEXT NOT NULL,
  input_json TEXT NOT NULL,
  budget_json TEXT NOT NULL,
  deadline_at TEXT NOT NULL,
  status TEXT NOT NULL,
  cancel_requested INTEGER NOT NULL DEFAULT 0,
  cleared INTEGER NOT NULL DEFAULT 0,
  terminal_state TEXT,
  terminal_committed_at TEXT,
  rounds_used INTEGER NOT NULL DEFAULT 0,
  tools_used INTEGER NOT NULL DEFAULT 0,
  tokens_used INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS protocol_rejects (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  version TEXT NOT NULL,
  supported TEXT NOT NULL,
  task_id TEXT NOT NULL DEFAULT '',
  from_role TEXT NOT NULL,
  message_type TEXT NOT NULL,
  reason TEXT NOT NULL,
  payload_digest TEXT NOT NULL DEFAULT '',
  recoverable INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS events (
  task_id TEXT NOT NULL,
  attempt INTEGER NOT NULL,
  seq INTEGER NOT NULL,
  type TEXT NOT NULL,
  payload TEXT NOT NULL,
  delivered INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  PRIMARY KEY (task_id, attempt, seq)
);
CREATE INDEX IF NOT EXISTS idx_events_pending ON events(task_id, attempt, delivered, seq);
`

// OpenStore opens (and creates) the Harness SQLite database.
func OpenStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("harness: open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	for _, pragma := range []string{
		`PRAGMA foreign_keys = ON`,
		`PRAGMA journal_mode = WAL`,
		`PRAGMA synchronous = FULL`,
		`PRAGMA busy_timeout = 5000`,
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("harness: %s: %w", pragma, err)
		}
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("harness: apply schema: %w", err)
	}
	return &Store{db: db, now: time.Now}, nil
}

// Close releases the database handle.
func (s *Store) Close() error { return s.db.Close() }

// AcceptTask inserts a task. Duplicate detection is implemented in the next
// slice; for now the row is returned as accepted.
func (s *Store) AcceptTask(ctx context.Context, task Task) (Task, bool, error) {
	now := s.now().UTC()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	task.UpdatedAt = now
	budgetJSON, err := json.Marshal(task.Budget)
	if err != nil {
		return Task{}, false, err
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO tasks
		(task_id, attempt, digest, role, input_json, budget_json, deadline_at, status,
		 cancel_requested, cleared, terminal_state, terminal_committed_at,
		 rounds_used, tools_used, tokens_used, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		task.ID, task.Attempt, task.Digest, string(task.Role), string(task.Input), string(budgetJSON),
		task.Deadline.UTC().Format(time.RFC3339Nano), string(task.Status), boolInt(task.CancelRequested),
		boolInt(task.Cleared), nullableString(string(task.TerminalState)), nullableTime(task.TerminalCommitted),
		task.RoundsUsed, task.ToolsUsed, task.TokensUsed, task.CreatedAt.UTC().Format(time.RFC3339Nano),
		task.UpdatedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return Task{}, false, err
	}
	got, err := s.GetTask(ctx, task.ID)
	if err != nil {
		return Task{}, false, err
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return Task{}, false, err
	}
	if inserted == 1 {
		return got, false, nil
	}
	if got.Digest != task.Digest {
		return Task{}, false, ErrTaskConflict
	}
	return got, true, nil
}

// GetTask loads a task by ID.
func (s *Store) GetTask(ctx context.Context, taskID string) (Task, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT task_id, attempt, digest, role, input_json, budget_json, deadline_at, status,
		       cancel_requested, cleared, terminal_state, terminal_committed_at,
		       rounds_used, tools_used, tokens_used, created_at, updated_at
		FROM tasks WHERE task_id = ?`, taskID)
	var task Task
	var role, status, input, budget string
	var deadline, createdAt, updatedAt string
	var terminal sql.NullString
	var terminalAt sql.NullString
	var cancel, cleared int
	if err := row.Scan(&task.ID, &task.Attempt, &task.Digest, &role, &input, &budget, &deadline,
		&status, &cancel, &cleared, &terminal, &terminalAt, &task.RoundsUsed, &task.ToolsUsed,
		&task.TokensUsed, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Task{}, ErrTaskNotFound
		}
		return Task{}, err
	}
	task.Role = TaskRole(role)
	task.Status = TaskStatus(status)
	task.Input = json.RawMessage(input)
	if err := json.Unmarshal([]byte(budget), &task.Budget); err != nil {
		return Task{}, err
	}
	parsedDeadline, err := time.Parse(time.RFC3339Nano, deadline)
	if err != nil {
		return Task{}, err
	}
	task.Deadline = parsedDeadline
	parsedCreated, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return Task{}, err
	}
	task.CreatedAt = parsedCreated
	parsedUpdated, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return Task{}, err
	}
	task.UpdatedAt = parsedUpdated
	task.CancelRequested = cancel != 0
	task.Cleared = cleared != 0
	if terminal.Valid {
		task.TerminalState = TaskStatus(terminal.String)
	}
	if terminalAt.Valid {
		parsed, err := time.Parse(time.RFC3339Nano, terminalAt.String)
		if err != nil {
			return Task{}, err
		}
		task.TerminalCommitted = parsed
	}
	return task, nil
}

// RecordProtocolReject persists a recoverable protocol rejection.
func (s *Store) RecordProtocolReject(ctx context.Context, r ProtocolReject) error {
	if r.CreatedAt.IsZero() {
		r.CreatedAt = s.now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO protocol_rejects
		(version, supported, task_id, from_role, message_type, reason, payload_digest, recoverable, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Version, r.Supported, r.TaskID, string(r.FromRole), string(r.MessageType), r.Reason,
		r.PayloadDigest, boolInt(r.Recoverable), r.CreatedAt.UTC().Format(time.RFC3339Nano))
	return err
}

// ListProtocolRejects returns protocol rejections oldest first.
func (s *Store) ListProtocolRejects(ctx context.Context) ([]ProtocolReject, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, version, supported, task_id, from_role, message_type, reason, payload_digest, recoverable, created_at
		FROM protocol_rejects ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProtocolReject
	for rows.Next() {
		var r ProtocolReject
		var fromRole, msgType, createdAt string
		var recoverable int
		if err := rows.Scan(&r.ID, &r.Version, &r.Supported, &r.TaskID, &fromRole, &msgType, &r.Reason,
			&r.PayloadDigest, &recoverable, &createdAt); err != nil {
			return nil, err
		}
		r.FromRole = ServiceRole(fromRole)
		r.MessageType = MessageType(msgType)
		r.Recoverable = recoverable != 0
		parsed, err := time.Parse(time.RFC3339Nano, createdAt)
		if err != nil {
			return nil, err
		}
		r.CreatedAt = parsed
		out = append(out, r)
	}
	return out, rows.Err()
}

// AppendEvent adds one pending event for a task attempt.
func (s *Store) AppendEvent(ctx context.Context, event Event) (Event, error) {
	if event.TaskID == "" {
		return Event{}, errors.New("harness: event task_id is required")
	}
	if event.Attempt <= 0 {
		return Event{}, errors.New("harness: event attempt must be positive")
	}
	if event.Type == "" {
		return Event{}, errors.New("harness: event type is required")
	}
	if len(event.Payload) == 0 {
		event.Payload = json.RawMessage(`{}`)
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = s.now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Event{}, err
	}
	defer tx.Rollback()
	if event.Seq <= 0 {
		if err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(MAX(seq), 0) + 1 FROM events WHERE task_id = ? AND attempt = ?`,
			event.TaskID, event.Attempt).Scan(&event.Seq); err != nil {
			return Event{}, err
		}
	}
	_, err = tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO events (task_id, attempt, seq, type, payload, delivered, created_at)
		VALUES (?, ?, ?, ?, ?, 0, ?)`,
		event.TaskID, event.Attempt, event.Seq, event.Type, string(event.Payload),
		event.CreatedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return Event{}, err
	}
	if err := tx.Commit(); err != nil {
		return Event{}, err
	}
	return event, nil
}

// PendingEvents returns undelivered events after the checkpoint.
func (s *Store) PendingEvents(ctx context.Context, taskID string, attempt int, afterSeq int64) ([]Event, error) {
	if taskID == "" {
		return nil, errors.New("harness: event task_id is required")
	}
	if attempt <= 0 {
		return nil, errors.New("harness: event attempt must be positive")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT task_id, attempt, seq, type, payload, delivered, created_at
		FROM events
		WHERE task_id = ? AND attempt = ? AND delivered = 0 AND seq > ?
		ORDER BY seq ASC`, taskID, attempt, afterSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var event Event
		var payload, createdAt string
		var delivered int
		if err := rows.Scan(&event.TaskID, &event.Attempt, &event.Seq, &event.Type, &payload,
			&delivered, &createdAt); err != nil {
			return nil, err
		}
		event.Payload = json.RawMessage(payload)
		event.Delivered = delivered != 0
		parsed, err := time.Parse(time.RFC3339Nano, createdAt)
		if err != nil {
			return nil, err
		}
		event.CreatedAt = parsed
		out = append(out, event)
	}
	return out, rows.Err()
}

// AckEvents marks events delivered.
func (s *Store) AckEvents(ctx context.Context, taskID string, attempt int, seqs []int64) (int64, error) {
	if taskID == "" {
		return 0, errors.New("harness: event task_id is required")
	}
	if attempt <= 0 {
		return 0, errors.New("harness: event attempt must be positive")
	}
	if len(seqs) == 0 {
		return 0, nil
	}
	placeholders := make([]string, len(seqs))
	args := make([]any, 0, len(seqs)+2)
	args = append(args, taskID, attempt)
	for i, seq := range seqs {
		placeholders[i] = "?"
		args = append(args, seq)
	}
	res, err := s.db.ExecContext(ctx, fmt.Sprintf(`
		UPDATE events SET delivered = 1
		WHERE task_id = ? AND attempt = ? AND delivered = 0 AND seq IN (%s)`,
		joinPlaceholders(placeholders)), args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func joinPlaceholders(parts []string) string {
	out := ""
	for i, part := range parts {
		if i > 0 {
			out += ","
		}
		out += part
	}
	return out
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}
