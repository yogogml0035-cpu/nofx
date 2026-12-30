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

// Dir returns the account lock directory. A configured shared execution volume
// (NOFX_EXECUTION_VOLUME) wins over the legacy NOFX_EXECUTION_LOCK_DIR; both are
// reported as configured so the caller refuses to bootstrap a missing mount.
func Dir() (dir string, configured bool) {
	if dir = strings.TrimSpace(os.Getenv("NOFX_EXECUTION_VOLUME")); dir != "" {
		return dir, true
	}
	if dir = strings.TrimSpace(os.Getenv("NOFX_EXECUTION_LOCK_DIR")); dir != "" {
		return dir, true
	}
	return defaultDir, false
}

// SharedVolume reports the configured controlled execution volume, if any. A
// deployment that shares real accounts with another stack sets it so every
// grant is checked against the volume marker and its ownership records.
func SharedVolume() (dir string, ok bool) {
	dir = strings.TrimSpace(os.Getenv("NOFX_EXECUTION_VOLUME"))
	return dir, dir != ""
}

// Acquire takes the exclusive lock on accountKey under dir.
func Acquire(dir, accountKey string) (*Lock, error) {
	lock, _, err := AcquireExclusive(dir, accountKey)
	return lock, err
}

// AcquireExclusive takes the exclusive lock on accountKey under dir and
// reports whether this call created the process hold. False means another
// holder in the same process already had it, so a refused caller must not
// release it.
func AcquireExclusive(dir, accountKey string) (*Lock, bool, error) {
	if dir == "" || accountKey == "" {
		return nil, false, fmt.Errorf("%w: lock directory %q and account key %q are required", ErrDirUnavailable, dir, accountKey)
	}
	path := filepath.Join(dir, accountKey+".lock")

	registry.Lock()
	defer registry.Unlock()
	if held, ok := registry.held[path]; ok {
		return held, false, nil
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil, false, fmt.Errorf("%w: %s is not a directory: %v", ErrDirUnavailable, dir, err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("%w: cannot open %s: %v", ErrDirUnavailable, path, err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, fmt.Errorf("%w: %s", ErrBusy, path)
		}
		return nil, false, fmt.Errorf("%w: cannot lock %s: %v", ErrDirUnavailable, path, err)
	}
	lock := &Lock{AccountKey: accountKey, Path: path, file: file}
	registry.held[path] = lock
	return lock, true, nil
}

// Release drops this process's hold. The production authority never calls it
// before the process exits; it exists for tests and for a future handover.
func (l *Lock) Release() error {
	if l == nil {
		return nil
	}
	registry.Lock()
	if l.file == nil {
		registry.Unlock()
		return nil
	}
	if registry.held[l.Path] == l {
		delete(registry.held, l.Path)
	}
	file := l.file
	l.file = nil
	registry.Unlock()
	_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	return file.Close()
}
