// Package accountlock holds one exclusive cross-process lock per real account.
// The lock is a kernel flock on a stable file named after the account key, so
// it is released by the operating system when the holder dies and is honoured
// by every process that can reach the directory. There is no in-process
// fallback: a directory or file that cannot be locked refuses the caller.
package accountlock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

var (
	// ErrBusy reports an account lock held by another process.
	ErrBusy = errors.New("account lock is held by another process")
	// ErrDirUnavailable reports a lock directory that is missing, unwritable or
	// whose lock file cannot be exclusively locked.
	ErrDirUnavailable = errors.New("account lock directory is unavailable")
)

const defaultDir = "data/execution-locks"

// Lock is this process's hold on one account's lock file. A process keeps its
// first hold for the rest of its life; later acquirers in the same process
// share it.
type Lock struct {
	AccountKey string
	Path       string
	file       *os.File
}

var registry = struct {
	sync.Mutex
	held map[string]*Lock
}{held: make(map[string]*Lock)}

// Dir returns the account lock directory. An operator-configured directory
// (NOFX_EXECUTION_LOCK_DIR, typically a mounted volume) is reported as
// configured so the caller refuses to bootstrap it when the mount is missing;
// otherwise the default directory beside the SQLite database is used.
func Dir() (dir string, configured bool) {
	if dir = strings.TrimSpace(os.Getenv("NOFX_EXECUTION_LOCK_DIR")); dir != "" {
		return dir, true
	}
	return defaultDir, false
}

// Acquire takes the exclusive lock on accountKey under dir.
func Acquire(dir, accountKey string) (*Lock, error) {
	if dir == "" || accountKey == "" {
		return nil, fmt.Errorf("%w: lock directory %q and account key %q are required", ErrDirUnavailable, dir, accountKey)
	}
	path := filepath.Join(dir, accountKey+".lock")

	registry.Lock()
	defer registry.Unlock()
	if held, ok := registry.held[path]; ok {
		return held, nil
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%w: %s is not a directory: %v", ErrDirUnavailable, dir, err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot open %s: %v", ErrDirUnavailable, path, err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w: %s", ErrBusy, path)
		}
		return nil, fmt.Errorf("%w: cannot lock %s: %v", ErrDirUnavailable, path, err)
	}
	lock := &Lock{AccountKey: accountKey, Path: path, file: file}
	registry.held[path] = lock
	return lock, nil
}

// Release drops this process's hold. The production authority never calls it
// before the process exits; it exists for tests and for a future handover.
func (l *Lock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	registry.Lock()
	if registry.held[l.Path] == l {
		delete(registry.held, l.Path)
	}
	registry.Unlock()
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	err := l.file.Close()
	l.file = nil
	return err
}
