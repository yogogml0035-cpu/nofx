package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nofx/accountlock"
)

// StopPendingMark is the stop-pending marker of one account. It lives on the
// shared execution volume at stop-pending/<account_key>/<operation_id>.json so a
// restart (or the other stack sharing the account) sees an unconfirmed stop
// before it trusts an old running flag.
type StopPendingMark struct {
	OperationID string `json:"operation_id"`
	TraderID    string `json:"trader_id"`
	UserID      string `json:"user_id"`
	AccountKey  string `json:"account_key"`
	RunID       int64  `json:"run_id"`
	CreatedAt   int64  `json:"created_at"`
}

// StopPendingDir is the shared execution volume (or the legacy lock directory
// when no volume is configured); the mark lives beside the account locks.
func StopPendingDir() string {
	dir, _ := accountlock.Dir()
	return dir
}

func validateStopPendingSegment(label, value string) error {
	if value == "" || strings.TrimSpace(value) != value {
		return fmt.Errorf("invalid %s %q", label, value)
	}
	if value == "." || value == ".." || strings.ContainsAny(value, `/\`+"\x00") || !filepath.IsLocal(value) || filepath.Base(value) != value {
		return fmt.Errorf("invalid %s %q", label, value)
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("invalid %s %q", label, value)
		}
	}
	return nil
}

// ValidateStopPendingOperationID validates a stop operation id before it is
// used as a stop-pending mark filename.
func ValidateStopPendingOperationID(operationID string) error {
	return validateStopPendingSegment("operation id", operationID)
}

func ensureWithinDir(base, target string) error {
	rel, err := filepath.Rel(base, target)
	if err != nil || filepath.IsAbs(rel) || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("stop-pending path %q escapes %q", target, base)
	}
	return nil
}

func rejectSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat stop-pending path: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("stop-pending path %q must not be a symlink", path)
	}
	return nil
}

func stopPendingAccountDir(accountKey string) (string, error) {
	if err := validateStopPendingSegment("account key", accountKey); err != nil {
		return "", err
	}
	root := filepath.Join(StopPendingDir(), "stop-pending")
	if err := rejectSymlink(root); err != nil {
		return "", err
	}
	dir := filepath.Join(root, accountKey)
	if err := ensureWithinDir(root, dir); err != nil {
		return "", err
	}
	if err := rejectSymlink(dir); err != nil {
		return "", err
	}
	return dir, nil
}

func stopPendingMarkPath(accountKey, operationID string) (string, string, error) {
	if err := ValidateStopPendingOperationID(operationID); err != nil {
		return "", "", err
	}
	dir, err := stopPendingAccountDir(accountKey)
	if err != nil {
		return "", "", err
	}
	path := filepath.Join(dir, operationID+".json")
	if err := ensureWithinDir(dir, path); err != nil {
		return "", "", err
	}
	if err := rejectSymlink(path); err != nil {
		return "", "", err
	}
	return dir, path, nil
}

// WriteStopPending atomically records one stop-pending mark and returns its
// path. The directory is created on demand; a failure leaves no partial file.
func WriteStopPending(mark StopPendingMark) (string, error) {
	dir, path, err := stopPendingMarkPath(mark.AccountKey, mark.OperationID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create stop-pending directory: %w", err)
	}
	if mark.CreatedAt == 0 {
		mark.CreatedAt = time.Now().UTC().UnixMilli()
	}
	payload, err := json.Marshal(mark)
	if err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	if err := rejectSymlink(tmp); err != nil {
		return "", err
	}
	if err := os.WriteFile(tmp, payload, 0o644); err != nil {
		return "", fmt.Errorf("write stop-pending mark: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("commit stop-pending mark: %w", err)
	}
	return path, nil
}

// ListStopPending reads every mark of one account. A mark that cannot be parsed
// fails closed: an unreadable stop marker must never be treated as absent.
func ListStopPending(accountKey string) ([]StopPendingMark, error) {
	dir, err := stopPendingAccountDir(accountKey)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read stop-pending directory: %w", err)
	}
	marks := make([]StopPendingMark, 0, len(entries))
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("stop-pending mark %s must not be a symlink", entry.Name())
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		entryPath := filepath.Join(dir, entry.Name())
		if err := ensureWithinDir(dir, entryPath); err != nil {
			return nil, err
		}
		if err := rejectSymlink(entryPath); err != nil {
			return nil, err
		}
		payload, err := os.ReadFile(entryPath)
		if err != nil {
			return nil, fmt.Errorf("read stop-pending mark %s: %w", entry.Name(), err)
		}
		var mark StopPendingMark
		if err := json.Unmarshal(payload, &mark); err != nil {
			return nil, fmt.Errorf("stop-pending mark %s is unreadable: %w", entry.Name(), err)
		}
		if mark.AccountKey != accountKey || mark.OperationID != strings.TrimSuffix(entry.Name(), ".json") {
			return nil, fmt.Errorf("stop-pending mark %s does not match its location", entry.Name())
		}
		marks = append(marks, mark)
	}
	return marks, nil
}

// StopPendingMarks lists the stop-pending marks of one account on the shared
// execution volume. It is the store-side view the restore path checks.
func (s *Store) StopPendingMarks(accountKey string) ([]StopPendingMark, error) {
	return ListStopPending(accountKey)
}

// ClearStopPending removes one mark. Clearing a mark that is already gone is a
// no-op, so a crash between the commit and the clear heals on the next stop.
func ClearStopPending(accountKey, operationID string) error {
	_, path, err := stopPendingMarkPath(accountKey, operationID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("clear stop-pending mark: %w", err)
	}
	return nil
}
