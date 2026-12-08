package migration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

func sqliteDSN(path string) string {
	return "file:" + path + "?_pragma=busy_timeout(15000)"
}

func openSQLite(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "migration.db")
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Ping(); err != nil {
		t.Fatalf("ping sqlite: %v", err)
	}
	// Switch the file to WAL once, during setup rather than on every pooled
	// connection. Applying journal_mode on connection open can race with
	// another writer and surface SQLITE_BUSY before the runner starts.
	if _, err := db.Exec(`PRAGMA journal_mode = WAL`); err != nil {
		t.Fatalf("enable WAL: %v", err)
	}
	return db
}

func newSQLiteRunner(t *testing.T, db *sql.DB) *SQLRunner {
	t.Helper()
	runner, err := NewSQLRunner(db, SQLite)
	if err != nil {
		t.Fatalf("new sql runner: %v", err)
	}
	return runner
}

func tableExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&count); err != nil {
		t.Fatalf("check table %q: %v", name, err)
	}
	return count > 0
}

func TestSQLRunnerUpOrderingAndStatus(t *testing.T) {
	ctx := context.Background()
	db := openSQLite(t)
	runner := newSQLiteRunner(t, db)
	runner.Register(Migration{Version: 3, Name: "three", UpSQL: "CREATE TABLE t3 (id INTEGER)"})
	runner.Register(Migration{Version: 1, Name: "one", UpSQL: "CREATE TABLE t1 (id INTEGER)"})
	runner.Register(Migration{Version: 2, Name: "two", UpSQL: "CREATE TABLE t2 (id INTEGER)"})

	before, err := runner.Status(ctx)
	if err != nil {
		t.Fatalf("status before: %v", err)
	}
	if len(before.Pending) != 3 || len(before.Applied) != 0 {
		t.Fatalf("unexpected status before: %+v", before)
	}

	applied, err := runner.Migrate(ctx)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if fmt.Sprint(applied) != "[1 2 3]" {
		t.Fatalf("applied order = %v, want [1 2 3]", applied)
	}

	after, err := runner.Status(ctx)
	if err != nil {
		t.Fatalf("status after: %v", err)
	}
	if len(after.Applied) != 3 || len(after.Pending) != 0 {
		t.Fatalf("unexpected status after: %+v", after)
	}
	for i, want := range []int{1, 2, 3} {
		if after.Applied[i].Version != want {
			t.Fatalf("applied[%d] = %d, want %d", i, after.Applied[i].Version, want)
		}
	}
	for _, name := range []string{"t1", "t2", "t3"} {
		if !tableExists(t, db, name) {
			t.Fatalf("table %q was not created", name)
		}
	}

	again, err := runner.Migrate(ctx)
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("second migrate applied %v, want none", again)
	}
}

func TestSQLRunnerAtomicFailureRollback(t *testing.T) {
	ctx := context.Background()
	db := openSQLite(t)
	runner := newSQLiteRunner(t, db)
	runner.Register(Migration{Version: 1, Name: "good", UpSQL: "CREATE TABLE good (id INTEGER)"})
	runner.Register(Migration{
		Version: 2,
		Name:    "broken",
		// The first statement succeeds, the second fails. Both must be rolled
		// back together with the bookkeeping row.
		UpSQL: "CREATE TABLE broken (id INTEGER); INSERT INTO table_that_does_not_exist (id) VALUES (1)",
	})

	_, err := runner.Migrate(ctx)
	if err == nil {
		t.Fatal("migrate succeeded, want failure")
	}
	if !tableExists(t, db, "good") {
		t.Fatal("migration 1 should remain applied")
	}
	if tableExists(t, db, "broken") {
		t.Fatal("failed migration was not rolled back")
	}

	var recorded int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 2`).Scan(&recorded); err != nil {
		t.Fatalf("count recorded: %v", err)
	}
	if recorded != 0 {
		t.Fatalf("failed migration recorded %d rows, want 0", recorded)
	}

	status, err := runner.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if len(status.Applied) != 1 || status.Applied[0].Version != 1 {
		t.Fatalf("applied = %+v, want only version 1", status.Applied)
	}
	if len(status.Pending) != 1 || status.Pending[0].Version != 2 {
		t.Fatalf("pending = %+v, want only version 2", status.Pending)
	}
}

func TestSQLRunnerChecksumDrift(t *testing.T) {
	ctx := context.Background()
	db := openSQLite(t)
	runner := newSQLiteRunner(t, db)
	runner.Register(Migration{Version: 1, Name: "users", UpSQL: "CREATE TABLE users (id INTEGER)"})
	if _, err := runner.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	drifted := newSQLiteRunner(t, db)
	drifted.Register(Migration{Version: 1, Name: "users", UpSQL: "CREATE TABLE users (id INTEGER, email TEXT)"})

	_, err := drifted.Migrate(ctx)
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("migrate error = %v, want ErrChecksumMismatch", err)
	}
	var check *ChecksumError
	if !errors.As(err, &check) {
		t.Fatalf("error %T does not wrap *ChecksumError", err)
	}
	if check.Version != 1 {
		t.Fatalf("checksum error version = %d, want 1", check.Version)
	}

	status, err := drifted.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if len(status.Drift) != 1 || status.Drift[0].Version != 1 {
		t.Fatalf("drift = %+v, want version 1", status.Drift)
	}

	// Down must also refuse to run against a drifted migration.
	if err := drifted.Down(ctx, 1); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("down error = %v, want ErrChecksumMismatch", err)
	}
	if !tableExists(t, db, "users") {
		t.Fatal("drifted table was dropped despite checksum failure")
	}
}

func TestSQLRunnerDuplicateVersionRejected(t *testing.T) {
	ctx := context.Background()
	db := openSQLite(t)
	runner := newSQLiteRunner(t, db)
	runner.Register(Migration{Version: 1, Name: "first", UpSQL: "CREATE TABLE first (id INTEGER)"})
	runner.Register(Migration{Version: 1, Name: "second", UpSQL: "CREATE TABLE second (id INTEGER)"})

	if err := runner.Validate(); !errors.Is(err, ErrDuplicateVersion) {
		t.Fatalf("validate error = %v, want ErrDuplicateVersion", err)
	}
	if _, err := runner.Migrate(ctx); !errors.Is(err, ErrDuplicateVersion) {
		t.Fatalf("migrate error = %v, want ErrDuplicateVersion", err)
	}
	if tableExists(t, db, "first") || tableExists(t, db, "second") {
		t.Fatal("duplicate registration applied a migration")
	}
}

func TestSQLRunnerDownAndDownTo(t *testing.T) {
	ctx := context.Background()
	db := openSQLite(t)
	runner := newSQLiteRunner(t, db)
	for i := 1; i <= 3; i++ {
		runner.Register(Migration{
			Version: i,
			Name:    fmt.Sprintf("t%d", i),
			UpSQL:   fmt.Sprintf("CREATE TABLE t%d (id INTEGER)", i),
			DownSQL: fmt.Sprintf("DROP TABLE t%d", i),
		})
	}
	if _, err := runner.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if err := runner.Down(ctx, 99); !errors.Is(err, ErrNotApplied) {
		t.Fatalf("down missing version error = %v, want ErrNotApplied", err)
	}

	if err := runner.Down(ctx, 2); err != nil {
		t.Fatalf("down 2: %v", err)
	}
	if tableExists(t, db, "t2") {
		t.Fatal("t2 still exists after Down(2)")
	}
	if !tableExists(t, db, "t1") || !tableExists(t, db, "t3") {
		t.Fatal("Down(2) removed an unrelated migration")
	}
	status, err := runner.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if fmt.Sprint(versionList(status.Applied)) != "[1 3]" {
		t.Fatalf("applied = %v, want [1 3]", versionList(status.Applied))
	}

	if err := runner.DownTo(ctx, 0); err != nil {
		t.Fatalf("down to 0: %v", err)
	}
	for i := 1; i <= 3; i++ {
		if tableExists(t, db, fmt.Sprintf("t%d", i)) {
			t.Fatalf("t%d still exists after DownTo(0)", i)
		}
	}
	status, err = runner.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if len(status.Applied) != 0 || len(status.Pending) != 3 {
		t.Fatalf("unexpected status after DownTo(0): %+v", status)
	}

	if err := runner.Down(ctx, 1); !errors.Is(err, ErrNotApplied) {
		t.Fatalf("down already-rolled-back error = %v, want ErrNotApplied", err)
	}
}

func TestSQLRunnerDownRequiresDownSQL(t *testing.T) {
	ctx := context.Background()
	db := openSQLite(t)
	runner := newSQLiteRunner(t, db)
	runner.Register(Migration{Version: 1, Name: "no-down", UpSQL: "CREATE TABLE no_down (id INTEGER)"})
	if _, err := runner.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := runner.Down(ctx, 1); !errors.Is(err, ErrNoDownSQL) {
		t.Fatalf("down error = %v, want ErrNoDownSQL", err)
	}
	if !tableExists(t, db, "no_down") {
		t.Fatal("table dropped despite missing DownSQL")
	}
}

func TestSQLRunnerDownAtomicFailureRollback(t *testing.T) {
	ctx := context.Background()
	db := openSQLite(t)
	runner := newSQLiteRunner(t, db)
	runner.Register(Migration{
		Version: 1,
		Name:    "users",
		UpSQL:   "CREATE TABLE users_down (id INTEGER)",
		// The drop succeeds but the following statement fails; the transaction
		// must restore the table and keep the applied record.
		DownSQL: "DROP TABLE users_down; INSERT INTO missing_table (id) VALUES (1)",
	})
	if _, err := runner.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if err := runner.Down(ctx, 1); err == nil {
		t.Fatal("down succeeded, want failure")
	}
	if !tableExists(t, db, "users_down") {
		t.Fatal("failed DownSQL was not rolled back")
	}
	var recorded int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 1`).Scan(&recorded); err != nil {
		t.Fatalf("count recorded: %v", err)
	}
	if recorded != 1 {
		t.Fatalf("failed rollback removed the record (count %d)", recorded)
	}
}

func TestSQLRunnerConcurrentMigrate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Two independent *sql.DB handles simulate two processes sharing one
	// database. The portable lock table must serialise them.
	path := filepath.Join(t.TempDir(), "concurrent.db")
	setup, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatalf("open setup sqlite: %v", err)
	}
	if _, err := setup.Exec(`PRAGMA journal_mode = WAL`); err != nil {
		_ = setup.Close()
		t.Fatalf("enable WAL: %v", err)
	}
	_ = setup.Close()

	open := func() *sql.DB {
		db, err := sql.Open("sqlite", sqliteDSN(path))
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		db.SetMaxOpenConns(8)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	dbA, dbB := open(), open()

	register := func(r *SQLRunner) {
		for i := 1; i <= 3; i++ {
			r.Register(Migration{
				Version: i,
				Name:    fmt.Sprintf("c%d", i),
				UpSQL:   fmt.Sprintf("CREATE TABLE c%d (id INTEGER)", i),
				DownSQL: fmt.Sprintf("DROP TABLE c%d", i),
			})
		}
	}
	runnerA, err := NewSQLRunner(dbA, SQLite)
	if err != nil {
		t.Fatal(err)
	}
	runnerB, err := NewSQLRunner(dbB, SQLite)
	if err != nil {
		t.Fatal(err)
	}
	register(runnerA)
	register(runnerB)

	start := make(chan struct{})
	type result struct {
		applied []int
		err     error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, runner := range []*SQLRunner{runnerA, runnerB} {
		wg.Add(1)
		go func(r *SQLRunner) {
			defer wg.Done()
			<-start
			applied, err := r.Migrate(ctx)
			results <- result{applied: applied, err: err}
		}(runner)
	}
	close(start)
	wg.Wait()
	close(results)

	seen := make(map[int]bool)
	total := 0
	for res := range results {
		if res.err != nil {
			t.Fatalf("concurrent migrate: %v", res.err)
		}
		for _, version := range res.applied {
			if seen[version] {
				t.Fatalf("version %d was applied by both runners", version)
			}
			seen[version] = true
			total++
		}
	}
	if total != 3 {
		t.Fatalf("total applied versions = %d, want 3 (results: %v)", total, seen)
	}

	status, err := runnerA.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if len(status.Applied) != 3 || len(status.Pending) != 0 {
		t.Fatalf("unexpected status after concurrent migrate: %+v", status)
	}
	for i := 1; i <= 3; i++ {
		if !tableExists(t, dbA, fmt.Sprintf("c%d", i)) {
			t.Fatalf("table c%d missing after concurrent migrate", i)
		}
	}
}

func TestSQLRunnerUnsafeTableName(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, name := range []string{
		"",
		"1abc",
		"schema.migrations",
		"migrations; DROP TABLE users",
		`migrations"`,
		"migrations --",
		"migrations\nDROP TABLE x",
		strings.Repeat("a", 64),
	} {
		t.Run(fmt.Sprintf("%q", name), func(t *testing.T) {
			if _, err := NewSQLRunner(db, SQLite, name); !errors.Is(err, ErrUnsafeIdentifier) {
				t.Fatalf("NewSQLRunner(table=%q) error = %v, want ErrUnsafeIdentifier", name, err)
			}
		})
	}

	if _, err := NewSQLRunner(db, SQLite, "valid_migrations_1"); err != nil {
		t.Fatalf("valid table name rejected: %v", err)
	}
}

func TestSQLRunnerValidateRegistration(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	cases := []struct {
		name string
		m    Migration
		want error
	}{
		{"zero version", Migration{Version: 0, Name: "x", UpSQL: "SELECT 1"}, ErrInvalidVersion},
		{"negative version", Migration{Version: -1, Name: "x", UpSQL: "SELECT 1"}, ErrInvalidVersion},
		{"missing name", Migration{Version: 1, Name: "  ", UpSQL: "SELECT 1"}, ErrMissingName},
		{"missing up sql", Migration{Version: 1, Name: "x", UpSQL: " "}, ErrMissingUpSQL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRunner(t, db)
			r.Register(tc.m)
			if err := r.Validate(); !errors.Is(err, tc.want) {
				t.Fatalf("Validate() error = %v, want %v", err, tc.want)
			}
		})
	}
}

func newTestRunner(t *testing.T, db *sql.DB) *SQLRunner {
	t.Helper()
	r, err := NewSQLRunner(db, SQLite)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func versionList(status []MigrationStatus) []int {
	out := make([]int, len(status))
	for i, s := range status {
		out[i] = s.Version
	}
	return out
}

// TestSQLRunnerPostgres is opt-in because it needs a live PostgreSQL server.
// Run with TEST_POSTGRES_DSN="postgres://user:pass@host/db?sslmode=disable".
func TestSQLRunnerPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping postgres: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	table := "alap_migrations_" + suffix
	usersTable := "alap_pg_users_" + suffix
	runner, err := NewSQLRunner(db, Postgres, table)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DROP TABLE IF EXISTS ` + usersTable)
		_, _ = db.Exec(`DROP TABLE IF EXISTS ` + table)
	})
	runner.Register(Migration{
		Version: 1,
		Name:    "users",
		UpSQL:   "CREATE TABLE " + usersTable + " (id BIGINT PRIMARY KEY)",
		DownSQL: "DROP TABLE " + usersTable,
	})
	if _, err := runner.Migrate(ctx); err != nil {
		t.Fatalf("migrate postgres: %v", err)
	}
	status, err := runner.Status(ctx)
	if err != nil {
		t.Fatalf("status postgres: %v", err)
	}
	if len(status.Applied) != 1 || len(status.Pending) != 0 {
		t.Fatalf("unexpected postgres status: %+v", status)
	}
	if err := runner.DownTo(ctx, 0); err != nil {
		t.Fatalf("down postgres: %v", err)
	}
}
