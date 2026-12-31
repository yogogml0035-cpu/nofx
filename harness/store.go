package harness

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"

	"nofx/mcp"
)

// Store is the Harness-owned SQLite store. It never opens the business DB.
type Store struct {
	db   *sql.DB
	path string
	now  func() time.Time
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
  connection_id TEXT NOT NULL DEFAULT '',
  upstream_accepts INTEGER NOT NULL DEFAULT 0,
  next_event_seq INTEGER NOT NULL DEFAULT 1,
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
CREATE TABLE IF NOT EXISTS steps (
  task_id TEXT NOT NULL,
  attempt INTEGER NOT NULL,
  step_no INTEGER NOT NULL,
  kind TEXT NOT NULL,
  state TEXT NOT NULL,
  request_digest TEXT NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0,
  marker_at TEXT,
  result_json TEXT,
  error_text TEXT NOT NULL DEFAULT '',
  not_accepted INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (task_id, attempt, step_no)
);
CREATE TABLE IF NOT EXISTS tool_calls (
  task_id TEXT NOT NULL,
  attempt INTEGER NOT NULL,
  call_id TEXT NOT NULL,
  name TEXT NOT NULL,
  args_json TEXT NOT NULL,
  state TEXT NOT NULL,
  result_json TEXT,
  error_text TEXT NOT NULL DEFAULT '',
  granted_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (task_id, attempt, call_id)
);
`

const (
	credentialDetectedMarker = "harness: credential-like content detected"
	DefaultEventMaxAge       = 24 * time.Hour
	DefaultEventMaxBytes     = 16 << 20
)

var ErrEventRetentionExceeded = errors.New("harness: event retention exceeded")

func credentialMarker(scan CredentialScan) json.RawMessage {
	return mustJSON(map[string]any{"credential_detected": true, "kinds": scan.Kinds})
}

func redactCredentialText(s string) (string, bool) {
	scan := ScanCredentials(s)
	if !scan.Detected {
		return s, false
	}
	return credentialDetectedMarker, true
}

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
	if err := ensureTaskColumns(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, path: path, now: time.Now}, nil
}

// Close releases the database handle.
func (s *Store) Close() error { return s.db.Close() }

// Path returns the SQLite file backing the store.
func (s *Store) Path() string { return s.path }

// ensureTaskColumns upgrades a Harness volume created before the trader role
// added the connection identity and the proven upstream accept count. Both
// columns have safe defaults, so an existing task keeps its old evidence.
func ensureTaskColumns(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(tasks)`)
	if err != nil {
		return fmt.Errorf("harness: inspect tasks schema: %w", err)
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return fmt.Errorf("harness: read tasks schema: %w", err)
		}
		have[name] = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("harness: read tasks schema: %w", err)
	}
	for _, col := range []struct {
		name string
		ddl  string
	}{
		{"connection_id", `ALTER TABLE tasks ADD COLUMN connection_id TEXT NOT NULL DEFAULT ''`},
		{"upstream_accepts", `ALTER TABLE tasks ADD COLUMN upstream_accepts INTEGER NOT NULL DEFAULT 0`},
		{"next_event_seq", `ALTER TABLE tasks ADD COLUMN next_event_seq INTEGER NOT NULL DEFAULT 1`},
	} {
		if have[col.name] {
			continue
		}
		if _, err := db.Exec(col.ddl); err != nil {
			return fmt.Errorf("harness: add tasks.%s: %w", col.name, err)
		}
	}
	return nil
}

func newConnectionID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "conn-unknown"
	}
	return "conn-" + hex.EncodeToString(b[:])
}

// AcceptTask inserts a task. The same task ID and digest returns the stored
// task; a different digest is a conflict.
func (s *Store) AcceptTask(ctx context.Context, task Task) (Task, bool, error) {
	now := s.now().UTC()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	task.UpdatedAt = now
	if scan := ScanCredentials(string(task.Input)); scan.Detected {
		return Task{}, false, &CredentialDetectedError{Kinds: scan.Kinds}
	}
	if task.ConnectionID == "" {
		task.ConnectionID = newConnectionID()
	}
	budgetJSON, err := json.Marshal(task.Budget)
	if err != nil {
		return Task{}, false, err
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO tasks
		(task_id, attempt, digest, role, input_json, budget_json, deadline_at, status,
		 cancel_requested, cleared, terminal_state, terminal_committed_at,
		 rounds_used, tools_used, tokens_used, connection_id, upstream_accepts, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		task.ID, task.Attempt, task.Digest, string(task.Role), string(task.Input), string(budgetJSON),
		task.Deadline.UTC().Format(time.RFC3339Nano), string(task.Status), boolInt(task.CancelRequested),
		boolInt(task.Cleared), nullableString(string(task.TerminalState)), nullableTime(task.TerminalCommitted),
		task.RoundsUsed, task.ToolsUsed, task.TokensUsed, task.ConnectionID, task.UpstreamAccepts,
		task.CreatedAt.UTC().Format(time.RFC3339Nano),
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
		       rounds_used, tools_used, tokens_used, connection_id, upstream_accepts, created_at, updated_at
		FROM tasks WHERE task_id = ?`, taskID)
	var task Task
	var role, status, input, budget string
	var deadline, createdAt, updatedAt string
	var terminal sql.NullString
	var terminalAt sql.NullString
	var cancel, cleared int
	if err := row.Scan(&task.ID, &task.Attempt, &task.Digest, &role, &input, &budget, &deadline,
		&status, &cancel, &cleared, &terminal, &terminalAt, &task.RoundsUsed, &task.ToolsUsed,
		&task.TokensUsed, &task.ConnectionID, &task.UpstreamAccepts, &createdAt, &updatedAt); err != nil {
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
	if redacted, detected := redactCredentialText(r.Reason); detected {
		r.Reason = redacted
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
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Event{}, err
	}
	defer tx.Rollback()
	event, err = s.appendEventTx(ctx, tx, event)
	if err != nil {
		return Event{}, err
	}
	if err := tx.Commit(); err != nil {
		return Event{}, err
	}
	return event, nil
}

// appendEventTx validates one event and inserts it with the attempt's next
// sequence number inside the caller's transaction.
func (s *Store) appendEventTx(ctx context.Context, tx *sql.Tx, event Event) (Event, error) {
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
	if scan := scanCorrelationEnvelopeJSON(string(event.Payload)); scan.Detected {
		event.Payload = credentialMarker(scan)
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = s.now().UTC()
	}
	if err := enforceEventByteCapTx(ctx, tx, event.TaskID, event.Attempt, int64(len(event.Payload)), event.Type == EventTerminal); err != nil {
		return Event{}, err
	}
	if event.Seq <= 0 {
		var maxExisting int64
		if err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(MAX(seq), 0) FROM events WHERE task_id = ? AND attempt = ?`,
			event.TaskID, event.Attempt).Scan(&maxExisting); err != nil {
			return Event{}, err
		}
		var storedNext int64
		err := tx.QueryRowContext(ctx, `SELECT next_event_seq FROM tasks WHERE task_id = ?`, event.TaskID).Scan(&storedNext)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Event{}, err
		}
		next := maxExisting + 1
		if storedNext > next {
			next = storedNext
		}
		event.Seq = next
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE tasks SET next_event_seq = CASE WHEN next_event_seq <= ? THEN ? ELSE next_event_seq END
		WHERE task_id = ?`, event.Seq, event.Seq+1, event.TaskID); err != nil {
		return Event{}, err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO events (task_id, attempt, seq, type, payload, delivered, created_at)
		VALUES (?, ?, ?, ?, ?, 0, ?)`,
		event.TaskID, event.Attempt, event.Seq, event.Type, string(event.Payload),
		event.CreatedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return Event{}, err
	}
	return event, nil
}

// CommitTerminalEvents commits the terminal state and appends its events in
// one transaction, so a final event can never be observed without the
// terminal that authorizes it (or the reverse).
func (s *Store) CommitTerminalEvents(ctx context.Context, taskID string, attempt int, state TaskStatus, events []Event) (bool, error) {
	if !committableTerminal(state) {
		return false, errors.New("harness: terminal state must be terminal")
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `
		UPDATE tasks SET terminal_state = ?, terminal_committed_at = ?, status = ?, updated_at = ?
		WHERE task_id = ? AND attempt = ? AND terminal_state IS NULL`,
		string(state), now.Format(time.RFC3339Nano), string(state), now.Format(time.RFC3339Nano),
		taskID, attempt)
	if err != nil {
		return false, err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if rows != 1 {
		return false, nil
	}
	for _, event := range events {
		if _, err := s.appendEventTx(ctx, tx, event); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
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

// PruneAckedEvents deletes acknowledged events from the Harness reasoning
// volume. The backend owns the durable copy after the ack, so keeping the rows
// here would only grow the volume without adding a recovery path.
func (s *Store) PruneAckedEvents(ctx context.Context, taskID string, attempt int, throughSeq int64) (int64, error) {
	if taskID == "" {
		return 0, errors.New("harness: event task_id is required")
	}
	if attempt <= 0 {
		return 0, errors.New("harness: event attempt must be positive")
	}
	res, err := s.db.ExecContext(ctx, `
		DELETE FROM events
		WHERE task_id = ? AND attempt = ? AND delivered = 1 AND seq <= ?`,
		taskID, attempt, throughSeq)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func enforceEventByteCapTx(ctx context.Context, tx *sql.Tx, taskID string, attempt int, addBytes int64, allowDropNonTerminal bool) error {
	var total int64
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(LENGTH(payload)), 0) FROM events WHERE task_id = ? AND attempt = ?`,
		taskID, attempt).Scan(&total); err != nil {
		return err
	}
	if total+addBytes <= DefaultEventMaxBytes {
		return nil
	}
	need := total + addBytes - DefaultEventMaxBytes
	freed, err := pruneOldestEventsTx(ctx, tx, taskID, attempt, need, true)
	if err != nil {
		return err
	}
	need -= freed
	if need <= 0 {
		return nil
	}
	if !allowDropNonTerminal {
		return ErrEventRetentionExceeded
	}
	_, err = pruneOldestEventsTx(ctx, tx, taskID, attempt, need, false)
	return err
}

func pruneOldestEventsTx(ctx context.Context, tx *sql.Tx, taskID string, attempt int, need int64, deliveredOnly bool) (int64, error) {
	query := `SELECT seq, LENGTH(payload) FROM events WHERE task_id = ? AND attempt = ? AND type <> ?`
	if deliveredOnly {
		query += ` AND delivered = 1`
	}
	query += ` ORDER BY seq ASC`
	rows, err := tx.QueryContext(ctx, query, taskID, attempt, EventTerminal)
	if err != nil {
		return 0, err
	}
	type item struct {
		seq  int64
		size int64
	}
	var drop []int64
	var freed int64
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.seq, &it.size); err != nil {
			rows.Close()
			return freed, err
		}
		drop = append(drop, it.seq)
		freed += it.size
		if freed >= need {
			break
		}
	}
	rowsErr := rows.Err()
	rows.Close()
	if rowsErr != nil {
		return 0, rowsErr
	}
	for _, seq := range drop {
		if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE task_id = ? AND attempt = ? AND seq = ?`,
			taskID, attempt, seq); err != nil {
			return 0, err
		}
	}
	return freed, nil
}

// SweepEventRetention enforces the 24h age limit and 16 MiB per-task byte cap
// across Harness events.
func (s *Store) SweepEventRetention(ctx context.Context) (int64, error) {
	cutoff := s.now().UTC().Add(-DefaultEventMaxAge).Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `DELETE FROM events WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	pruned, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT task_id, attempt, SUM(LENGTH(payload)) AS total
		FROM events GROUP BY task_id, attempt HAVING total > ?`, DefaultEventMaxBytes)
	if err != nil {
		return pruned, err
	}
	type group struct {
		taskID  string
		attempt int
		total   int64
	}
	var over []group
	for rows.Next() {
		var g group
		if err := rows.Scan(&g.taskID, &g.attempt, &g.total); err != nil {
			rows.Close()
			return pruned, err
		}
		over = append(over, g)
	}
	rowsErr := rows.Err()
	rows.Close()
	if rowsErr != nil {
		return pruned, rowsErr
	}
	for _, g := range over {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return pruned, err
		}
		need := g.total - DefaultEventMaxBytes
		freed, err := pruneOldestEventsTx(ctx, tx, g.taskID, g.attempt, need, true)
		if err != nil {
			_ = tx.Rollback()
			return pruned, err
		}
		if err := tx.Commit(); err != nil {
			return pruned, err
		}
		if freed > 0 {
			pruned++
		}
	}
	return pruned, nil
}

// BeginStep persists the dispatch marker before the upstream call.
func (s *Store) BeginStep(ctx context.Context, step Step) (Step, StepStart, error) {
	if step.TaskID == "" {
		return Step{}, StepStartUnknown, errors.New("harness: step task_id is required")
	}
	if step.Attempt <= 0 || step.StepNo <= 0 {
		return Step{}, StepStartUnknown, errors.New("harness: step attempt and step_no must be positive")
	}
	if step.Kind == "" {
		step.Kind = StepNormal
	}
	now := s.now().UTC()
	step.State = StepDispatching
	step.MarkerAt = now
	step.Attempts = 1
	step.UpdatedAt = now
	res, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO steps
		(task_id, attempt, step_no, kind, state, request_digest, attempts, marker_at,
		 result_json, error_text, not_accepted, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		step.TaskID, step.Attempt, step.StepNo, string(step.Kind), string(step.State), step.RequestDigest,
		step.Attempts, step.MarkerAt.Format(time.RFC3339Nano), nil, "", false,
		step.UpdatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return Step{}, StepStartUnknown, err
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return Step{}, StepStartUnknown, err
	}
	if inserted == 1 {
		return step, StepStartNew, nil
	}
	existing, err := s.GetStep(ctx, step.TaskID, step.Attempt, step.StepNo)
	if err != nil {
		return Step{}, StepStartUnknown, err
	}
	if existing.RequestDigest != "" && step.RequestDigest != "" && existing.RequestDigest != step.RequestDigest {
		return existing, StepStartUnknown, ErrStepConflict
	}
	switch existing.State {
	case StepCompleted:
		return existing, StepStartReplay, nil
	case StepFailed:
		if !existing.NotAccepted {
			return existing, StepStartUnknown, nil
		}
		existing.State = StepDispatching
		existing.MarkerAt = now
		existing.Attempts++
		existing.NotAccepted = false
		existing.ErrorText = ""
		existing.UpdatedAt = now
		if err := s.UpdateStep(ctx, existing); err != nil {
			return Step{}, StepStartUnknown, err
		}
		return existing, StepStartRetry, nil
	default:
		return existing, StepStartUnknown, nil
	}
}

// UpdateStep persists the step outcome.
func (s *Store) UpdateStep(ctx context.Context, step Step) error {
	var resultJSON any
	if step.Result != nil {
		data, err := json.Marshal(step.Result)
		if err != nil {
			return err
		}
		if scan := scanLLMResponse(step.Result); scan.Detected {
			resultJSON = string(credentialMarker(scan))
			step.Result = nil
			step.State = StepFailed
			step.ErrorText = credentialDetectedMarker
		} else {
			resultJSON = string(data)
		}
	}
	if redacted, detected := redactCredentialText(step.ErrorText); detected {
		step.ErrorText = redacted
		step.State = StepFailed
	}
	var marker any
	if !step.MarkerAt.IsZero() {
		marker = step.MarkerAt.UTC().Format(time.RFC3339Nano)
	}
	if step.UpdatedAt.IsZero() {
		step.UpdatedAt = s.now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var previousState string
	err = tx.QueryRowContext(ctx, `
		SELECT state FROM steps WHERE task_id = ? AND attempt = ? AND step_no = ?`,
		step.TaskID, step.Attempt, step.StepNo).Scan(&previousState)
	alreadyCompleted := err == nil && StepState(previousState) == StepCompleted
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO steps
		(task_id, attempt, step_no, kind, state, request_digest, attempts, marker_at,
		 result_json, error_text, not_accepted, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(task_id, attempt, step_no) DO UPDATE SET
		  kind = excluded.kind,
		  state = excluded.state,
		  request_digest = excluded.request_digest,
		  attempts = excluded.attempts,
		  marker_at = excluded.marker_at,
		  result_json = excluded.result_json,
		  error_text = excluded.error_text,
		  not_accepted = excluded.not_accepted,
		  updated_at = excluded.updated_at`,
		step.TaskID, step.Attempt, step.StepNo, string(step.Kind), string(step.State), step.RequestDigest,
		step.Attempts, marker, resultJSON, step.ErrorText, step.NotAccepted,
		step.UpdatedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	if step.State == StepCompleted && !alreadyCompleted {
		tokens := step.UsageTokens
		if tokens <= 0 && step.Result != nil {
			tokens = responseTokens(step.Result, nil)
		}
		rounds, tools, accepts := 1, 0, 1
		if step.Kind == StepTool {
			rounds, tools, accepts = 0, 1, 0
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE tasks SET
			  rounds_used = rounds_used + ?,
			  tools_used = tools_used + ?,
			  tokens_used = tokens_used + ?,
			  upstream_accepts = upstream_accepts + ?,
			  status = CASE WHEN terminal_state IS NULL THEN ? ELSE status END,
			  updated_at = ?
			WHERE task_id = ? AND attempt = ?`,
			rounds, tools, tokens, accepts, string(TaskRunning),
			step.UpdatedAt.UTC().Format(time.RFC3339Nano), step.TaskID, step.Attempt)
		if err != nil {
			return err
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if rows != 1 {
			return ErrTaskNotFound
		}
	}
	return tx.Commit()
}

// GetStep loads a step row.
func (s *Store) GetStep(ctx context.Context, taskID string, attempt, stepNo int) (Step, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT task_id, attempt, step_no, kind, state, request_digest, attempts, marker_at,
		       result_json, error_text, not_accepted, updated_at
		FROM steps WHERE task_id = ? AND attempt = ? AND step_no = ?`, taskID, attempt, stepNo)
	var step Step
	var kind, state string
	var marker, result, updatedAt sql.NullString
	var notAccepted int
	if err := row.Scan(&step.TaskID, &step.Attempt, &step.StepNo, &kind, &state, &step.RequestDigest,
		&step.Attempts, &marker, &result, &step.ErrorText, &notAccepted, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Step{}, ErrStepNotFound
		}
		return Step{}, err
	}
	step.Kind = StepKind(kind)
	step.State = StepState(state)
	step.NotAccepted = notAccepted != 0
	if marker.Valid {
		parsed, err := time.Parse(time.RFC3339Nano, marker.String)
		if err != nil {
			return Step{}, err
		}
		step.MarkerAt = parsed
	}
	if result.Valid && result.String != "" {
		var resp mcp.LLMResponse
		if err := json.Unmarshal([]byte(result.String), &resp); err != nil {
			return Step{}, err
		}
		step.Result = &resp
	}
	parsedUpdated, err := time.Parse(time.RFC3339Nano, updatedAt.String)
	if err != nil {
		return Step{}, err
	}
	step.UpdatedAt = parsedUpdated
	return step, nil
}

// UpdateTaskProgress persists consumed budget and the task status.
func (s *Store) UpdateTaskProgress(ctx context.Context, taskID string, attempt, rounds, tools, tokens int, status TaskStatus) error {
	if status == "" {
		status = TaskRunning
	}
	now := s.now().UTC()
	res, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET rounds_used = ?, tools_used = ?, tokens_used = ?, status = ?, updated_at = ?
		WHERE task_id = ? AND attempt = ? AND terminal_state IS NULL`,
		rounds, tools, tokens, string(status), now.Format(time.RFC3339Nano), taskID, attempt)
	if err != nil {
		return err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrTaskNotFound
	}
	return nil
}

// IncrementUpstreamAccepts counts one model step the upstream provably
// accepted. A step whose acceptance is unknown never reaches this counter.
func (s *Store) IncrementUpstreamAccepts(ctx context.Context, taskID string, attempt int) error {
	now := s.now().UTC()
	res, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET upstream_accepts = upstream_accepts + 1, updated_at = ?
		WHERE task_id = ? AND attempt = ? AND terminal_state IS NULL`,
		now.Format(time.RFC3339Nano), taskID, attempt)
	if err != nil {
		return err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrTaskNotFound
	}
	return nil
}

// ListRunnableTasks returns every unfinished task of one role. Expired tasks
// are included so the runner can commit their explicit deadline terminal
// instead of losing them forever when the Harness resumes late.
func (s *Store) ListRunnableTasks(ctx context.Context, role TaskRole, limit int) ([]Task, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT task_id FROM tasks
		WHERE role = ? AND terminal_state IS NULL AND cancel_requested = 0 AND cleared = 0
		ORDER BY created_at ASC LIMIT ?`, string(role), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	tasks := make([]Task, 0, len(ids))
	for _, id := range ids {
		task, err := s.GetTask(ctx, id)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, nil
}

// BeginToolCall persists a tool grant before the backend call.
func (s *Store) BeginToolCall(ctx context.Context, call ToolCall) (ToolCall, bool, error) {
	if call.TaskID == "" || call.Attempt <= 0 || call.CallID == "" || call.Name == "" {
		return ToolCall{}, false, errors.New("harness: tool task_id, attempt, call_id and name are required")
	}
	if scan := ScanCredentials(call.Args); scan.Detected {
		return ToolCall{}, false, &CredentialDetectedError{Kinds: scan.Kinds}
	}
	now := s.now().UTC()
	call.State = ToolCallDispatching
	call.GrantedAt = now
	call.UpdatedAt = now
	res, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO tool_calls
		(task_id, attempt, call_id, name, args_json, state, result_json, error_text, granted_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, '', ?, ?)`,
		call.TaskID, call.Attempt, call.CallID, call.Name, call.Args, string(call.State), nil,
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
	if err != nil {
		return ToolCall{}, false, err
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return ToolCall{}, false, err
	}
	if inserted == 1 {
		return call, true, nil
	}
	existing, err := s.GetToolCall(ctx, call.TaskID, call.Attempt, call.CallID)
	return existing, false, err
}

// GetToolCall loads a tool grant by task, attempt and call ID.
func (s *Store) GetToolCall(ctx context.Context, taskID string, attempt int, callID string) (ToolCall, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT task_id, attempt, call_id, name, args_json, state, result_json, error_text, granted_at, updated_at
		FROM tool_calls WHERE task_id = ? AND attempt = ? AND call_id = ?`, taskID, attempt, callID)
	var call ToolCall
	var state, args string
	var result sql.NullString
	var grantedAt, updatedAt string
	if err := row.Scan(&call.TaskID, &call.Attempt, &call.CallID, &call.Name, &args, &state,
		&result, &call.Error, &grantedAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ToolCall{}, ErrToolCallNotFound
		}
		return ToolCall{}, err
	}
	call.Args = args
	call.State = ToolCallState(state)
	if result.Valid && result.String != "" {
		var toolResult ToolResult
		if err := json.Unmarshal([]byte(result.String), &toolResult); err != nil {
			return ToolCall{}, err
		}
		call.Result = &toolResult
	}
	parsedGranted, err := time.Parse(time.RFC3339Nano, grantedAt)
	if err != nil {
		return ToolCall{}, err
	}
	call.GrantedAt = parsedGranted
	parsedUpdated, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return ToolCall{}, err
	}
	call.UpdatedAt = parsedUpdated
	return call, nil
}

// UpdateToolCall persists the tool grant outcome.
func (s *Store) UpdateToolCall(ctx context.Context, call ToolCall) error {
	var resultJSON any
	if call.Result != nil {
		data, err := json.Marshal(call.Result)
		if err != nil {
			return err
		}
		// Same content policy as ExecuteTool's scanToolResult: scan Payload/Error, not correlation CallID.
		if scan := scanToolResult(*call.Result); scan.Detected {
			resultJSON = string(credentialMarker(scan))
			call.Result = nil
			call.State = ToolCallUnknown
			call.Error = credentialDetectedMarker
		} else {
			resultJSON = string(data)
		}
	}
	if redacted, detected := redactCredentialText(call.Error); detected {
		call.Error = redacted
		call.State = ToolCallUnknown
	}
	if call.UpdatedAt.IsZero() {
		call.UpdatedAt = s.now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO tool_calls
		(task_id, attempt, call_id, name, args_json, state, result_json, error_text, granted_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(task_id, attempt, call_id) DO UPDATE SET
		  name = excluded.name,
		  args_json = excluded.args_json,
		  state = excluded.state,
		  result_json = excluded.result_json,
		  error_text = excluded.error_text,
		  granted_at = excluded.granted_at,
		  updated_at = excluded.updated_at`,
		call.TaskID, call.Attempt, call.CallID, call.Name, call.Args, string(call.State),
		resultJSON, call.Error, call.GrantedAt.UTC().Format(time.RFC3339Nano),
		call.UpdatedAt.UTC().Format(time.RFC3339Nano))
	return err
}

// RequestCancel marks a task cancelled before any further action.
func (s *Store) RequestCancel(ctx context.Context, taskID string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET cancel_requested = 1, updated_at = ?
		WHERE task_id = ? AND terminal_state IS NULL AND cancel_requested = 0 AND cleared = 0`,
		s.now().UTC().Format(time.RFC3339Nano), taskID)
	if err != nil {
		return false, err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return rows == 1, nil
}

// RequestClear marks a task cleared before any further action.
func (s *Store) RequestClear(ctx context.Context, taskID string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET cleared = 1, status = ?, updated_at = ?
		WHERE task_id = ? AND terminal_state IS NULL AND cleared = 0`,
		string(TaskCleared), s.now().UTC().Format(time.RFC3339Nano), taskID)
	if err != nil {
		return false, err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return rows == 1, nil
}

// CommitTerminal commits a terminal state exactly once.
func (s *Store) CommitTerminal(ctx context.Context, taskID string, attempt int, state TaskStatus) (bool, error) {
	if !committableTerminal(state) {
		return false, errors.New("harness: terminal state must be terminal")
	}
	now := s.now().UTC()
	res, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET terminal_state = ?, terminal_committed_at = ?, status = ?, updated_at = ?
		WHERE task_id = ? AND attempt = ? AND terminal_state IS NULL`,
		string(state), now.Format(time.RFC3339Nano), string(state), now.Format(time.RFC3339Nano),
		taskID, attempt)
	if err != nil {
		return false, err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return rows == 1, nil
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
