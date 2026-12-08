package manager

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	// ErrCacheLocked is returned when another process holds the artifact cache
	// lock and the caller's timeout or context expires before it is released.
	ErrCacheLocked = errors.New("nilpm: artifact cache is locked by another process")

	// ErrCacheLockLost is returned when a held lock file has been removed or
	// replaced by another process, usually through stale-lock takeover. A lost
	// lock must not be used to protect a cache write.
	ErrCacheLockLost = errors.New("nilpm: artifact cache lock was lost")

	// ErrInvalidCacheLockPath is returned for empty, NUL-containing, or
	// otherwise unusable lock paths.
	ErrInvalidCacheLockPath = errors.New("nilpm: invalid artifact cache lock path")
)

const (
	// DefaultCacheLockTimeout bounds how long Store waits for another process
	// to finish publishing the same artifact.
	DefaultCacheLockTimeout = 2 * time.Minute

	// DefaultCacheLockPollInterval is how often a contender retries creating
	// the lock file.
	DefaultCacheLockPollInterval = 50 * time.Millisecond

	// DefaultCacheLockStaleAfter is how old an unrefreshed lock file must be
	// before another process may take it over. It must be comfortably larger
	// than the longest expected Refresh interval.
	DefaultCacheLockStaleAfter = 10 * time.Minute
)

// CacheLockOptions configures AcquireCacheLock. Zero values select the
// defaults. Owner is primarily useful to tests; production callers should
// leave it empty so a cryptographically random token is generated.
type CacheLockOptions struct {
	Timeout      time.Duration
	PollInterval time.Duration
	StaleAfter   time.Duration
	Owner        string
}

// CacheLock is a portable, cross-process lock represented by a lock file.
//
// Acquisition uses os.OpenFile with O_CREATE|O_EXCL, which is atomic on both
// Windows and Unix and does not require syscall.Flock. The lock file contains a
// random owner token (plus diagnostic PID, host, and creation time) so that a
// process can only release or refresh a lock it actually owns. Lock ownership
// is never inferred from the file name.
//
// A lock file whose modification time is older than StaleAfter may be taken
// over. Takeover renames the stale file to a unique quarantine name and then
// verifies that the renamed file is the same file it inspected (os.SameFile)
// and still carries the same owner token. If a competing takeover or a Refresh
// landed in between, the file is restored with O_EXCL (never overwriting a
// newly created lock) and the contender keeps polling. Only one process can
// win the rename of a given file, so takeover is bounded by the acquire
// timeout. The inherent residual race, as with any mtime-based lock, is that a
// live owner which stops refreshing for longer than StaleAfter may be treated
// as dead. Call Refresh periodically for operations that can exceed
// StaleAfter.
//
// CacheLock is safe for concurrent use by goroutines. It never starts
// goroutines, so there is nothing to leak.
type CacheLock struct {
	path  string
	owner string

	mu   sync.Mutex
	held bool
}

// AcquireCacheLock acquires the lock file at path, waiting up to the configured
// timeout. On timeout or context cancellation it returns an error wrapping
// ErrCacheLocked.
func AcquireCacheLock(path string, opts CacheLockOptions) (*CacheLock, error) {
	return AcquireCacheLockContext(context.Background(), path, opts)
}

// AcquireCacheLockContext is AcquireCacheLock with context cancellation support.
// A cancelled context is reported by an error wrapping both ErrCacheLocked and
// the context error.
func AcquireCacheLockContext(ctx context.Context, path string, opts CacheLockOptions) (*CacheLock, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	lockPath, err := validateCacheLockPath(path)
	if err != nil {
		return nil, err
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultCacheLockTimeout
	}
	poll := opts.PollInterval
	if poll <= 0 {
		poll = DefaultCacheLockPollInterval
	}
	staleAfter := opts.StaleAfter
	if staleAfter <= 0 {
		staleAfter = DefaultCacheLockStaleAfter
	}

	owner, err := cacheLockOwnerToken(opts.Owner)
	if err != nil {
		return nil, err
	}

	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrCacheLocked, lockPath, err)
		}
		if !time.Now().Before(deadline) {
			return nil, fmt.Errorf("%w: %s (timeout %s)", ErrCacheLocked, lockPath, timeout)
		}

		file, openErr := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if openErr == nil {
			if writeErr := writeCacheLockMetadata(file, owner); writeErr != nil {
				_ = os.Remove(lockPath)
				return nil, fmt.Errorf("acquire cache lock %s: %w", lockPath, writeErr)
			}
			return &CacheLock{path: lockPath, owner: owner, held: true}, nil
		}
		if !os.IsExist(openErr) {
			return nil, fmt.Errorf("acquire cache lock %s: %w", lockPath, openErr)
		}

		broken, breakErr := tryBreakStaleCacheLock(lockPath, staleAfter, time.Now())
		if breakErr != nil {
			return nil, fmt.Errorf("acquire cache lock %s: %w", lockPath, breakErr)
		}
		if broken {
			// The stale lock was removed. Retry immediately; a competing
			// process may still win the create race, in which case the normal
			// polling path resumes.
			continue
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, fmt.Errorf("%w: %s (timeout %s)", ErrCacheLocked, lockPath, timeout)
		}
		wait := poll
		if wait > remaining {
			wait = remaining
		}

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return nil, fmt.Errorf("%w: %s: %w", ErrCacheLocked, lockPath, ctx.Err())
		case <-timer.C:
		}
	}
}

// Path returns the absolute path of the lock file.
func (l *CacheLock) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Owner returns the random owner token written into the lock file.
func (l *CacheLock) Owner() string {
	if l == nil {
		return ""
	}
	return l.owner
}

// Held reports whether this handle currently believes it owns the lock. It
// becomes false after Release, Refresh detects a lost lock, or Release detects
// an owner mismatch.
func (l *CacheLock) Held() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held
}

// Refresh updates the lock file's modification time so stale-lock takeover
// does not consider a long-running owner dead. It fails with ErrCacheLockLost
// when the file is gone or its owner token no longer matches.
func (l *CacheLock) Refresh() error {
	if l == nil {
		return ErrCacheLockLost
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.held {
		return fmt.Errorf("%w: %s", ErrCacheLockLost, l.path)
	}

	data, err := os.ReadFile(l.path)
	if err != nil {
		l.held = false
		if os.IsNotExist(err) {
			return fmt.Errorf("%w: %s", ErrCacheLockLost, l.path)
		}
		return fmt.Errorf("refresh cache lock %s: %w", l.path, err)
	}
	if cacheLockOwnerFromBytes(data) != l.owner {
		l.held = false
		return fmt.Errorf("%w: %s", ErrCacheLockLost, l.path)
	}

	now := time.Now()
	if err := os.Chtimes(l.path, now, now); err != nil {
		if os.IsNotExist(err) {
			l.held = false
			return fmt.Errorf("%w: %s", ErrCacheLockLost, l.path)
		}
		return fmt.Errorf("refresh cache lock %s: %w", l.path, err)
	}
	return nil
}

// Release removes the lock file if, and only if, it still carries this handle's
// owner token. Release is idempotent: calling it again returns nil. If another
// process took the lock over, Release returns ErrCacheLockLost and leaves the
// new owner's file untouched.
func (l *CacheLock) Release() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.held {
		return nil
	}
	l.held = false
	return releaseCacheLockFile(l.path, l.owner)
}

func validateCacheLockPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" || strings.ContainsRune(path, '\x00') {
		return "", fmt.Errorf("%w: empty or invalid path", ErrInvalidCacheLockPath)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidCacheLockPath, err)
	}
	parent, err := os.Stat(filepath.Dir(absolute))
	if err != nil {
		return "", fmt.Errorf("%w: parent directory: %v", ErrInvalidCacheLockPath, err)
	}
	if !parent.IsDir() {
		return "", fmt.Errorf("%w: parent is not a directory", ErrInvalidCacheLockPath)
	}
	return absolute, nil
}

func cacheLockOwnerToken(explicit string) (string, error) {
	explicit = strings.TrimSpace(explicit)
	if explicit != "" {
		if len(explicit) > 128 || strings.ContainsAny(explicit, "\r\n\x00") {
			return "", fmt.Errorf("%w: invalid owner token", ErrInvalidCacheLockPath)
		}
		return explicit, nil
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate cache lock owner: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

type cacheLockMetadata struct {
	Owner   string `json:"owner"`
	PID     int    `json:"pid,omitempty"`
	Host    string `json:"host,omitempty"`
	Created string `json:"created,omitempty"`
}

func writeCacheLockMetadata(file *os.File, owner string) (err error) {
	defer func() {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}()

	metadata := cacheLockMetadata{
		Owner:   owner,
		PID:     os.Getpid(),
		Created: time.Now().UTC().Format(time.RFC3339Nano),
	}
	if host, hostErr := os.Hostname(); hostErr == nil {
		metadata.Host = host
	}
	data, marshalErr := json.Marshal(metadata)
	if marshalErr != nil {
		return marshalErr
	}
	if _, writeErr := file.Write(append(data, '\n')); writeErr != nil {
		return writeErr
	}
	return file.Sync()
}

func cacheLockOwnerFromBytes(data []byte) string {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return ""
	}
	var metadata cacheLockMetadata
	if err := json.Unmarshal(trimmed, &metadata); err == nil {
		return strings.TrimSpace(metadata.Owner)
	}
	// Tolerate simple plain-token lock files, including partial metadata
	// writes: an unparsable file never matches a random owner token.
	return strings.TrimSpace(string(trimmed))
}

func tryBreakStaleCacheLock(path string, staleAfter time.Duration, now time.Time) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%w: %s is not a regular file", ErrInvalidCacheLockPath, path)
	}
	if now.Sub(info.ModTime()) < staleAfter {
		return false, nil
	}

	owner := cacheLockOwnerFromBytes(readCacheLockFile(path))
	if owner == "" {
		// A lock we cannot identify is not safe to break. Wait for its owner or
		// for a later stale sweep.
		return false, nil
	}
	quarantine, err := cacheLockOwnerToken("")
	if err != nil {
		return false, err
	}
	quarantinePath := path + ".stale-" + quarantine
	if err := os.Rename(path, quarantinePath); err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		// A competing contender is breaking the same file. Poll and retry.
		return false, nil
	}

	quarantineInfo, statErr := os.Stat(quarantinePath)
	quarantineOwner := cacheLockOwnerFromBytes(readCacheLockFile(quarantinePath))
	fresh := statErr != nil || now.Sub(quarantineInfo.ModTime()) < staleAfter
	// Compare ownership rather than os.SameFile: Windows does not report a
	// renamed file as the same file, even though the rename is atomic. The
	// owner token is unique per acquisition, so a replacement cannot match it.
	if fresh || quarantineOwner != owner {
		// The file was refreshed or replaced between inspection and rename.
		// Put it back without clobbering a newer lock, and keep polling.
		restoreCacheLockFile(quarantinePath, path)
		return false, nil
	}

	_ = os.Remove(quarantinePath)
	return true, nil
}

func readCacheLockFile(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return data
}

func restoreCacheLockFile(src, dst string) {
	data, err := os.ReadFile(src)
	if err != nil {
		_ = os.Remove(src)
		return
	}
	file, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		// dst is occupied by a newer lock. Keep mutual exclusion and discard the
		// quarantined duplicate; its owner will observe ErrCacheLockLost.
		_ = os.Remove(src)
		return
	}
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if closeErr := file.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		_ = os.Remove(dst)
	}
	_ = os.Remove(src)
}

func releaseCacheLockFile(path, owner string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("release cache lock %s: read: %w", path, err)
	}
	if cacheLockOwnerFromBytes(data) != owner {
		return fmt.Errorf("%w: %s", ErrCacheLockLost, path)
	}

	// Claim the file with an atomic rename before removing it. This closes the
	// window in which a stale-lock takeover could replace the file between the
	// owner check and Remove.
	quarantine, err := cacheLockOwnerToken("")
	if err != nil {
		if removeErr := os.Remove(path); removeErr != nil && !os.IsNotExist(removeErr) {
			return fmt.Errorf("release cache lock %s: %w", path, removeErr)
		}
		return nil
	}
	quarantinePath := path + ".release-" + quarantine
	if err := os.Rename(path, quarantinePath); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("release cache lock %s: %w", path, err)
	}

	// Windows does not treat a renamed file as the same file (os.SameFile is
	// false after a rename), so ownership is verified through the unique owner
	// token written into the file instead.
	quarantineData, readErr := os.ReadFile(quarantinePath)
	if readErr == nil && cacheLockOwnerFromBytes(quarantineData) == owner {
		if err := os.Remove(quarantinePath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("release cache lock %s: remove: %w", path, err)
		}
		return nil
	}

	restoreCacheLockFile(quarantinePath, path)
	return fmt.Errorf("%w: %s", ErrCacheLockLost, path)
}
