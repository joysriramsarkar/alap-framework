package migration

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Dialect identifies the SQL flavour used by a SQLRunner.
type Dialect string

const (
	Postgres Dialect = "postgres"
	SQLite   Dialect = "sqlite"
	MySQL    Dialect = "mysql"
)

// Aliases with explicit Dialect prefixes are provided for callers that prefer
// namespaced constants.
const (
	DialectPostgres = Postgres
	DialectSQLite   = SQLite
	DialectMySQL    = MySQL
)

// ParseDialect normalises a dialect name. Common driver aliases are accepted;
// unknown names are rejected rather than silently falling back to a dialect
// whose locking or placeholder semantics could be wrong.
func ParseDialect(name string) (Dialect, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "postgres", "postgresql", "pg", "pgx":
		return Postgres, nil
	case "sqlite", "sqlite3":
		return SQLite, nil
	case "mysql", "mariadb", "maria":
		return MySQL, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnsupportedDriver, name)
	}
}

// Sentinel errors. They are wrapped with context so callers can use errors.Is.
var (
	ErrDuplicateVersion  = errors.New("migration: duplicate version")
	ErrInvalidVersion    = errors.New("migration: invalid version")
	ErrMissingName       = errors.New("migration: missing name")
	ErrMissingUpSQL      = errors.New("migration: missing up SQL")
	ErrUnsafeIdentifier  = errors.New("migration: unsafe identifier")
	ErrChecksumMismatch  = errors.New("migration: checksum mismatch")
	ErrNotApplied        = errors.New("migration: version not applied")
	ErrNotRegistered     = errors.New("migration: version not registered")
	ErrNoDownSQL         = errors.New("migration: no down SQL")
	ErrLockTimeout       = errors.New("migration: lock timeout")
	ErrLockLost          = errors.New("migration: migration lock lost")
	ErrNilDB             = errors.New("migration: nil database")
	ErrUnsupportedDriver = errors.New("migration: unsupported dialect")
)

// ChecksumError reports a stored checksum that no longer matches the
// registered UpSQL for an already-applied version.
type ChecksumError struct {
	Version int
	Name    string
	Want    string
	Got     string
}

func (e *ChecksumError) Error() string {
	return fmt.Sprintf("migration: checksum drift for version %d (%s): stored %s, registered %s",
		e.Version, e.Name, e.Want, e.Got)
}

// Unwrap allows errors.Is(err, ErrChecksumMismatch).
func (e *ChecksumError) Unwrap() error { return ErrChecksumMismatch }

// Drift describes one applied migration whose checksum differs from the
// currently registered UpSQL.
type Drift struct {
	Version          int
	Name             string
	RecordedChecksum string
	ComputedChecksum string
}

// MigrationStatus describes a registered migration and its applied state.
type MigrationStatus struct {
	Version   int
	Name      string
	Checksum  string
	AppliedAt time.Time
}

// Status is the result of SQLRunner.Status.
type Status struct {
	Applied []MigrationStatus
	Pending []MigrationStatus
	Drift   []Drift
}

// SQLRunner executes migrations against a *sql.DB. Registration is done with
// Register exactly like the in-memory Runner; Migrate applies pending
// migrations in version order inside individual transactions.
//
// Concurrent callers are serialised by the database:
//   - PostgreSQL uses a session-scoped advisory lock.
//   - SQLite and MySQL use a portable lease-based lock table.
type SQLRunner struct {
	db      *sql.DB
	dialect Dialect
	table   string

	migrations []Migration
	mu         sync.Mutex

	// LockTimeout bounds how long Migrate/Down wait for the database lock.
	// Zero selects the default (30s).
	LockTimeout time.Duration
	// LockLease is how long a row in the portable lock table is considered
	// held. It is renewed before every migration. Zero selects 2 minutes.
	LockLease time.Duration
	// LockRetryInterval is the delay between lock acquisition attempts.
	// Zero selects 25ms.
	LockRetryInterval time.Duration
}

var identifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidateIdentifier reports whether name is a safe, unquoted SQL identifier.
// Only a single identifier is accepted; schema-qualified names (with a dot)
// are deliberately rejected.
func ValidateIdentifier(name string) error {
	if name == "" {
		return fmt.Errorf("%w: empty identifier", ErrUnsafeIdentifier)
	}
	if len(name) > 63 {
		return fmt.Errorf("%w: identifier %q is longer than 63 bytes", ErrUnsafeIdentifier, name)
	}
	if !identifierPattern.MatchString(name) {
		return fmt.Errorf("%w: %q", ErrUnsafeIdentifier, name)
	}
	return nil
}

// NewSQLRunner creates a SQL-backed migration runner. table is optional and
// defaults to "schema_migrations"; it must be a safe single SQL identifier.
func NewSQLRunner(db *sql.DB, dialect Dialect, table ...string) (*SQLRunner, error) {
	if db == nil {
		return nil, ErrNilDB
	}
	normalized, err := ParseDialect(string(dialect))
	if err != nil {
		return nil, err
	}
	name := "schema_migrations"
	if len(table) > 0 {
		name = strings.TrimSpace(table[0])
	}
	if err := ValidateIdentifier(name); err != nil {
		return nil, err
	}
	if normalized != Postgres {
		// The portable lock table is derived from the migrations table name,
		// so keep the suffixed identifier within the common 63-byte limit.
		if err := ValidateIdentifier(name + "_lock"); err != nil {
			return nil, err
		}
	}
	return &SQLRunner{
		db:                db,
		dialect:           normalized,
		table:             name,
		migrations:        make([]Migration, 0),
		LockTimeout:       30 * time.Second,
		LockLease:         2 * time.Minute,
		LockRetryInterval: 25 * time.Millisecond,
	}, nil
}

// DB returns the backing database handle.
func (r *SQLRunner) DB() *sql.DB { return r.db }

// Dialect returns the normalised dialect.
func (r *SQLRunner) Dialect() Dialect { return r.dialect }

// Table returns the validated migrations table name.
func (r *SQLRunner) Table() string { return r.table }

// Register appends a migration. It deliberately does not validate so that the
// chaining style of Runner.Register keeps working; call Validate or Migrate to
// surface duplicates and other registration errors.
func (r *SQLRunner) Register(m Migration) *SQLRunner {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.migrations = append(r.migrations, m)
	return r
}

// Validate checks the registered migrations: positive versions, non-empty
// names and UpSQL, and no duplicate versions.
func (r *SQLRunner) Validate() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, err := r.sortedMigrationsLocked()
	return err
}

func (r *SQLRunner) sortedMigrationsLocked() ([]Migration, error) {
	seen := make(map[int]string, len(r.migrations))
	migrations := make([]Migration, len(r.migrations))
	copy(migrations, r.migrations)
	for _, m := range migrations {
		if m.Version <= 0 {
			return nil, fmt.Errorf("%w: version %d must be positive", ErrInvalidVersion, m.Version)
		}
		if strings.TrimSpace(m.Name) == "" {
			return nil, fmt.Errorf("%w: version %d", ErrMissingName, m.Version)
		}
		if strings.TrimSpace(m.UpSQL) == "" {
			return nil, fmt.Errorf("%w: version %d (%s)", ErrMissingUpSQL, m.Version, m.Name)
		}
		if prev, ok := seen[m.Version]; ok {
			return nil, fmt.Errorf("%w: %d is registered as %q and %q", ErrDuplicateVersion, m.Version, prev, m.Name)
		}
		seen[m.Version] = m.Name
	}
	sort.Slice(migrations, func(i, j int) bool { return migrations[i].Version < migrations[j].Version })
	return migrations, nil
}

func checksumOf(sqlText string) string {
	// Normalising CRLF makes checksums stable across editors/platforms while
	// still detecting any meaningful SQL change.
	normalized := strings.ReplaceAll(sqlText, "\r\n", "\n")
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

func (r *SQLRunner) placeholder(n int) string {
	if r.dialect == Postgres {
		return fmt.Sprintf("$%d", n)
	}
	return "?"
}

func (r *SQLRunner) createMigrationsTableSQL() string {
	switch r.dialect {
	case MySQL:
		return fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
	version BIGINT PRIMARY KEY,
	name VARCHAR(255) NOT NULL,
	checksum CHAR(64) NOT NULL,
	applied_at BIGINT NOT NULL
)`, r.table)
	default:
		return fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
	version BIGINT PRIMARY KEY,
	name TEXT NOT NULL,
	checksum TEXT NOT NULL,
	applied_at BIGINT NOT NULL
)`, r.table)
	}
}

func (r *SQLRunner) lockTable() string { return r.table + "_lock" }

func (r *SQLRunner) createLockTableSQL() string {
	switch r.dialect {
	case MySQL:
		return fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
	lock_name VARCHAR(191) PRIMARY KEY,
	owner VARCHAR(64) NOT NULL,
	expires_at BIGINT NOT NULL
)`, r.lockTable())
	default:
		return fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
	lock_name TEXT PRIMARY KEY,
	owner TEXT NOT NULL,
	expires_at BIGINT NOT NULL
)`, r.lockTable())
	}
}

func newOwner() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// withLock opens a dedicated connection, acquires the dialect's lock, runs fn
// and releases the lock. The dedicated connection is required for PostgreSQL
// advisory locks, which are session-scoped.
func (r *SQLRunner) withLock(ctx context.Context, fn func(*sql.Conn, string) error) error {
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migration: open connection: %w", err)
	}
	defer conn.Close()

	owner, err := newOwner()
	if err != nil {
		return fmt.Errorf("migration: generate lock owner: %w", err)
	}

	if r.dialect == Postgres {
		key := advisoryKey(r.table)
		if err := r.acquireAdvisoryLock(ctx, conn, key); err != nil {
			return err
		}
		defer func() {
			unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = conn.ExecContext(unlockCtx, `SELECT pg_advisory_unlock($1)`, key)
		}()
		if err := r.ensureMigrationsTable(ctx, conn); err != nil {
			return err
		}
		return fn(conn, owner)
	}

	if err := r.ensureLockTable(ctx, conn); err != nil {
		return err
	}
	if err := r.acquirePortableLock(ctx, conn, owner); err != nil {
		return err
	}
	defer r.releasePortableLock(conn, owner)
	if err := r.ensureMigrationsTable(ctx, conn); err != nil {
		return err
	}
	return fn(conn, owner)
}

func advisoryKey(table string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("alap:migration:" + table))
	return int64(h.Sum64())
}

func (r *SQLRunner) acquireAdvisoryLock(ctx context.Context, conn *sql.Conn, key int64) error {
	timeout := r.LockTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	retry := r.LockRetryInterval
	if retry <= 0 {
		retry = 25 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	for {
		var acquired bool
		if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&acquired); err != nil {
			return fmt.Errorf("migration: acquire advisory lock: %w", err)
		}
		if acquired {
			return nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%w: after %s", ErrLockTimeout, timeout)
		}
		timer := time.NewTimer(retry)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (r *SQLRunner) ensureMigrationsTable(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, r.createMigrationsTableSQL()); err != nil {
		return fmt.Errorf("migration: create migrations table %s: %w", r.table, err)
	}
	return nil
}

func (r *SQLRunner) ensureLockTable(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, r.createLockTableSQL()); err != nil {
		return fmt.Errorf("migration: create lock table %s: %w", r.lockTable(), err)
	}
	return nil
}

func (r *SQLRunner) acquirePortableLock(ctx context.Context, conn *sql.Conn, owner string) error {
	timeout := r.LockTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	lease := r.LockLease
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	retry := r.LockRetryInterval
	if retry <= 0 {
		retry = 25 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		acquired, err := r.tryAcquirePortableLock(ctx, conn, owner, lease)
		if err == nil && acquired {
			return nil
		}
		if err != nil {
			lastErr = err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if !time.Now().Before(deadline) {
			if lastErr != nil {
				return fmt.Errorf("%w: after %s: %v", ErrLockTimeout, timeout, lastErr)
			}
			return fmt.Errorf("%w: after %s", ErrLockTimeout, timeout)
		}
		timer := time.NewTimer(retry)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (r *SQLRunner) tryAcquirePortableLock(ctx context.Context, conn *sql.Conn, owner string, lease time.Duration) (bool, error) {
	now := time.Now().UnixNano()
	expires := time.Now().Add(lease).UnixNano()
	if r.dialect == MySQL {
		query := fmt.Sprintf(`INSERT INTO %s (lock_name, owner, expires_at) VALUES (?, ?, ?)
ON DUPLICATE KEY UPDATE
	owner = IF(expires_at < ?, ?, owner),
	expires_at = IF(expires_at < ?, ?, expires_at)`, r.lockTable())
		if _, err := conn.ExecContext(ctx, query, r.table, owner, expires, now, owner, now, expires); err != nil {
			return false, err
		}
		var current string
		if err := conn.QueryRowContext(ctx,
			fmt.Sprintf(`SELECT owner FROM %s WHERE lock_name = ?`, r.lockTable()), r.table).Scan(&current); err != nil {
			return false, err
		}
		return current == owner, nil
	}

	query := fmt.Sprintf(`INSERT INTO %s (lock_name, owner, expires_at) VALUES (?, ?, ?)
ON CONFLICT(lock_name) DO UPDATE SET
	owner = excluded.owner,
	expires_at = excluded.expires_at
WHERE %s.expires_at < ? OR %s.owner = ?`, r.lockTable(), r.lockTable(), r.lockTable())
	res, err := conn.ExecContext(ctx, query, r.table, owner, expires, now, owner)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (r *SQLRunner) releasePortableLock(conn *sql.Conn, owner string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = conn.ExecContext(ctx,
		fmt.Sprintf(`DELETE FROM %s WHERE lock_name = ? AND owner = ?`, r.lockTable()),
		r.table, owner)
}

func (r *SQLRunner) renewPortableLock(ctx context.Context, conn *sql.Conn, owner string) error {
	if r.dialect == Postgres {
		return nil
	}
	lease := r.LockLease
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	res, err := conn.ExecContext(ctx,
		fmt.Sprintf(`UPDATE %s SET expires_at = ? WHERE lock_name = ? AND owner = ?`, r.lockTable()),
		time.Now().Add(lease).UnixNano(), r.table, owner)
	if err != nil {
		return fmt.Errorf("migration: renew lock: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("migration: renew lock: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("%w: lease was taken over", ErrLockLost)
	}
	return nil
}

// appliedRow is one row from the migrations table.
type appliedRow struct {
	Version   int
	Name      string
	Checksum  string
	AppliedAt time.Time
}

func (r *SQLRunner) readApplied(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (map[int]appliedRow, error) {
	rows, err := q.QueryContext(ctx,
		fmt.Sprintf(`SELECT version, name, checksum, applied_at FROM %s ORDER BY version`, r.table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	applied := make(map[int]appliedRow)
	for rows.Next() {
		var row appliedRow
		var appliedAt int64
		if err := rows.Scan(&row.Version, &row.Name, &row.Checksum, &appliedAt); err != nil {
			return nil, fmt.Errorf("migration: scan applied row: %w", err)
		}
		row.AppliedAt = time.Unix(0, appliedAt).UTC()
		applied[row.Version] = row
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("migration: read applied rows: %w", err)
	}
	return applied, nil
}

func (r *SQLRunner) registeredByVersion(migrations []Migration) map[int]Migration {
	byVersion := make(map[int]Migration, len(migrations))
	for _, m := range migrations {
		byVersion[m.Version] = m
	}
	return byVersion
}

func (r *SQLRunner) checkDrift(migrations []Migration, applied map[int]appliedRow) error {
	for _, m := range migrations {
		row, ok := applied[m.Version]
		if !ok {
			continue
		}
		if want := checksumOf(m.UpSQL); row.Checksum != want {
			return &ChecksumError{Version: m.Version, Name: m.Name, Want: row.Checksum, Got: want}
		}
	}
	return nil
}

// Migrate creates the migrations table, validates registrations and applies
// every pending migration in ascending version order. Each migration and its
// bookkeeping row are committed in a single transaction. A failing migration
// is rolled back and never recorded.
func (r *SQLRunner) Migrate(ctx context.Context) ([]int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	migrations, err := r.sortedMigrationsLocked()
	if err != nil {
		return nil, err
	}

	appliedVersions := make([]int, 0, len(migrations))
	err = r.withLock(ctx, func(conn *sql.Conn, owner string) error {
		applied, err := r.readApplied(ctx, conn)
		if err != nil {
			return fmt.Errorf("migration: read applied migrations: %w", err)
		}
		if err := r.checkDrift(migrations, applied); err != nil {
			return err
		}

		for _, m := range migrations {
			if _, ok := applied[m.Version]; ok {
				continue
			}
			if err := r.renewPortableLock(ctx, conn, owner); err != nil {
				return err
			}
			if err := r.applyOne(ctx, conn, m); err != nil {
				return err
			}
			appliedVersions = append(appliedVersions, m.Version)
		}
		return nil
	})
	if err != nil {
		return appliedVersions, err
	}
	return appliedVersions, nil
}

func (r *SQLRunner) applyOne(ctx context.Context, conn *sql.Conn, m Migration) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migration: begin version %d: %w", m.Version, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, m.UpSQL); err != nil {
		return fmt.Errorf("migration: apply version %d (%s): %w", m.Version, m.Name, err)
	}
	insert := fmt.Sprintf(`INSERT INTO %s (version, name, checksum, applied_at) VALUES (%s, %s, %s, %s)`,
		r.table,
		r.placeholder(1), r.placeholder(2), r.placeholder(3), r.placeholder(4))
	if _, err := tx.ExecContext(ctx, insert, m.Version, m.Name, checksumOf(m.UpSQL), time.Now().UnixNano()); err != nil {
		return fmt.Errorf("migration: record version %d (%s): %w", m.Version, m.Name, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migration: commit version %d (%s): %w", m.Version, m.Name, err)
	}
	return nil
}

// Down rolls back a single applied version. It validates the stored checksum
// first and runs the DownSQL plus the bookkeeping delete in one transaction.
func (r *SQLRunner) Down(ctx context.Context, version int) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	migrations, err := r.sortedMigrationsLocked()
	if err != nil {
		return err
	}

	return r.withLock(ctx, func(conn *sql.Conn, owner string) error {
		applied, err := r.readApplied(ctx, conn)
		if err != nil {
			return fmt.Errorf("migration: read applied migrations: %w", err)
		}
		if _, ok := applied[version]; !ok {
			return fmt.Errorf("%w: %d", ErrNotApplied, version)
		}
		byVersion := r.registeredByVersion(migrations)
		m, ok := byVersion[version]
		if !ok {
			return fmt.Errorf("%w: %d", ErrNotRegistered, version)
		}
		if err := r.validateDownChecksum(m, applied[version]); err != nil {
			return err
		}
		if err := r.renewPortableLock(ctx, conn, owner); err != nil {
			return err
		}
		return r.rollbackOne(ctx, conn, m)
	})
}

// DownTo rolls back every applied migration with a version greater than
// target, highest version first. DownTo(ctx, 0) rolls everything back. All
// checksums are validated before any migration is reverted. Each migration is
// reverted in its own transaction.
func (r *SQLRunner) DownTo(ctx context.Context, version int) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	migrations, err := r.sortedMigrationsLocked()
	if err != nil {
		return err
	}

	return r.withLock(ctx, func(conn *sql.Conn, owner string) error {
		applied, err := r.readApplied(ctx, conn)
		if err != nil {
			return fmt.Errorf("migration: read applied migrations: %w", err)
		}
		byVersion := r.registeredByVersion(migrations)

		toRollback := make([]Migration, 0)
		for v, row := range applied {
			if v <= version {
				continue
			}
			m, ok := byVersion[v]
			if !ok {
				return fmt.Errorf("%w: applied version %d (%s)", ErrNotRegistered, v, row.Name)
			}
			if err := r.validateDownChecksum(m, row); err != nil {
				return err
			}
			toRollback = append(toRollback, m)
		}
		sort.Slice(toRollback, func(i, j int) bool { return toRollback[i].Version > toRollback[j].Version })

		for _, m := range toRollback {
			if err := r.renewPortableLock(ctx, conn, owner); err != nil {
				return err
			}
			if err := r.rollbackOne(ctx, conn, m); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *SQLRunner) validateDownChecksum(m Migration, row appliedRow) error {
	if want := checksumOf(m.UpSQL); row.Checksum != want {
		return &ChecksumError{Version: m.Version, Name: m.Name, Want: row.Checksum, Got: want}
	}
	if strings.TrimSpace(m.DownSQL) == "" {
		return fmt.Errorf("%w: version %d (%s)", ErrNoDownSQL, m.Version, m.Name)
	}
	return nil
}

func (r *SQLRunner) rollbackOne(ctx context.Context, conn *sql.Conn, m Migration) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migration: begin rollback version %d: %w", m.Version, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, m.DownSQL); err != nil {
		return fmt.Errorf("migration: rollback version %d (%s): %w", m.Version, m.Name, err)
	}
	res, err := tx.ExecContext(ctx,
		fmt.Sprintf(`DELETE FROM %s WHERE version = %s`, r.table, r.placeholder(1)), m.Version)
	if err != nil {
		return fmt.Errorf("migration: delete record version %d (%s): %w", m.Version, m.Name, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("migration: delete record version %d (%s): %w", m.Version, m.Name, err)
	}
	if n != 1 {
		return fmt.Errorf("%w: %d", ErrNotApplied, m.Version)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migration: commit rollback version %d (%s): %w", m.Version, m.Name, err)
	}
	return nil
}

// Status reports applied, pending and drifted migrations without modifying the
// database. A missing migrations table is treated as an empty history.
func (r *SQLRunner) Status(ctx context.Context) (*Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	migrations, err := r.sortedMigrationsLocked()
	if err != nil {
		return nil, err
	}
	applied, err := r.readApplied(ctx, r.db)
	if err != nil {
		if isMissingTableError(err) {
			applied = map[int]appliedRow{}
		} else {
			return nil, fmt.Errorf("migration: read applied migrations: %w", err)
		}
	}

	status := &Status{
		Applied: make([]MigrationStatus, 0, len(applied)),
		Pending: make([]MigrationStatus, 0, len(migrations)),
		Drift:   make([]Drift, 0),
	}
	byVersion := r.registeredByVersion(migrations)
	for version, row := range applied {
		status.Applied = append(status.Applied, MigrationStatus{
			Version:   version,
			Name:      row.Name,
			Checksum:  row.Checksum,
			AppliedAt: row.AppliedAt,
		})
		m, ok := byVersion[version]
		if ok {
			if want := checksumOf(m.UpSQL); row.Checksum != want {
				status.Drift = append(status.Drift, Drift{
					Version:          version,
					Name:             m.Name,
					RecordedChecksum: row.Checksum,
					ComputedChecksum: want,
				})
			}
		}
	}
	sort.Slice(status.Applied, func(i, j int) bool { return status.Applied[i].Version < status.Applied[j].Version })
	sort.Slice(status.Drift, func(i, j int) bool { return status.Drift[i].Version < status.Drift[j].Version })

	for _, m := range migrations {
		if _, ok := applied[m.Version]; !ok {
			status.Pending = append(status.Pending, MigrationStatus{
				Version:  m.Version,
				Name:     m.Name,
				Checksum: checksumOf(m.UpSQL),
			})
		}
	}
	return status, nil
}

func isMissingTableError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") ||
		strings.Contains(msg, "42p01") ||
		strings.Contains(msg, "1146") ||
		(strings.Contains(msg, "does not exist") && strings.Contains(msg, "relation")) ||
		strings.Contains(msg, "doesn't exist")
}
