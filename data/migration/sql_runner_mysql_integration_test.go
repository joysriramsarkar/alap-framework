//go:build mysql_integration

package migration

// Live MySQL/MariaDB integration tests for SQLRunner.
//
// Build/run:
//
//	GOWORK=off go test -tags mysql_integration ./data/migration -run '^TestSQLRunnerMySQL' -count=1 -v
//
// Required environment:
//
//	TEST_MYSQL_DSN  go-sql-driver/mysql DSN, e.g.
//	                alap:alap@tcp(127.0.0.1:3306)/alap?parseTime=true&multiStatements=true
//
// The tests are tagged so the default `go test ./...` run never needs a server,
// and they also skip when TEST_MYSQL_DSN is unset.
//
// DDL implicit-commit limitation (important, and not papered over here):
//
// MySQL and MariaDB implicitly commit the current transaction before and after
// most DDL statements (CREATE/ALTER/DROP/RENAME/TRUNCATE ...). database/sql
// cannot opt out of that, so SQLRunner.applyOne's "migration SQL + bookkeeping
// row in one transaction" guarantee only holds for DML. If a migration mixes
// DDL with later statements and a later statement fails, the DDL has already
// been committed even though Migrate returns an error and no schema_migrations
// row is written. rollbackOne has the same problem for DownSQL that drops or
// alters objects. Never collapse a DDL migration and its bookkeeping into a
// single all-or-nothing expectation on MySQL/MariaDB. The tests below therefore
// do not assert transactional rollback of DDL; TestSQLRunnerMySQLDDLImplicitCommit
// pins the actual observed behaviour when the server allows multi-statement
// execution.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

const mysqlIntegrationTimeout = 60 * time.Second

// openMySQLIntegrationDB opens and pings the DSN supplied by TEST_MYSQL_DSN.
func openMySQLIntegrationDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN is not set; live MySQL/MariaDB migration verification skipped")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open mysql: %v", err)
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	t.Cleanup(func() { _ = db.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), mysqlIntegrationTimeout)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping mysql: %v", err)
	}
	return db
}

// mysqlMigrationNames returns a unique migrations-table / lock-table pair so
// parallel runs against a shared database do not collide.
func mysqlMigrationNames(prefix string) (table, lockTable string) {
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	table = "alap_mig_" + prefix + "_" + suffix
	return table, table + "_lock"
}

func mysqlTableExists(t *testing.T, db *sql.DB, table string) bool {
	t.Helper()
	var count int
	err := db.QueryRow(
		`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?`,
		table,
	).Scan(&count)
	if err != nil {
		t.Fatalf("check table %q: %v", table, err)
	}
	return count > 0
}

func dropMySQLTables(t *testing.T, db *sql.DB, tables ...string) {
	t.Helper()
	for _, table := range tables {
		if _, err := db.Exec(`DROP TABLE IF EXISTS ` + table); err != nil {
			t.Errorf("drop table %q: %v", table, err)
		}
	}
}

func TestSQLRunnerMySQLMigrateStatusDown(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), mysqlIntegrationTimeout)
	defer cancel()

	db := openMySQLIntegrationDB(t)
	table, lockTable := mysqlMigrationNames("updown")
	users := table + "_users"
	accounts := table + "_accounts"
	t.Cleanup(func() {
		// MySQL implicitly commits DDL, so these drops are deliberately done
		// outside any transaction.
		dropMySQLTables(t, db, users, accounts, lockTable, table)
	})

	runner, err := NewSQLRunner(db, MySQL, table)
	if err != nil {
		t.Fatalf("new mysql runner: %v", err)
	}
	runner.Register(Migration{
		Version: 1,
		Name:    "users",
		UpSQL:   "CREATE TABLE " + users + " (id BIGINT PRIMARY KEY) ENGINE=InnoDB",
		DownSQL: "DROP TABLE " + users,
	})
	runner.Register(Migration{
		Version: 2,
		Name:    "accounts",
		UpSQL:   "CREATE TABLE " + accounts + " (id BIGINT PRIMARY KEY) ENGINE=InnoDB",
		DownSQL: "DROP TABLE " + accounts,
	})

	// Status on a database with no migrations table must report an empty
	// history rather than fail.
	before, err := runner.Status(ctx)
	if err != nil {
		t.Fatalf("status before: %v", err)
	}
	if len(before.Applied) != 0 || len(before.Pending) != 2 {
		t.Fatalf("unexpected status before migrate: %+v", before)
	}

	applied, err := runner.Migrate(ctx)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if fmt.Sprint(applied) != "[1 2]" {
		t.Fatalf("applied order = %v, want [1 2]", applied)
	}
	if !mysqlTableExists(t, db, users) || !mysqlTableExists(t, db, accounts) {
		t.Fatal("migrate did not create both application tables")
	}

	after, err := runner.Status(ctx)
	if err != nil {
		t.Fatalf("status after migrate: %v", err)
	}
	if len(after.Applied) != 2 || len(after.Pending) != 0 {
		t.Fatalf("unexpected status after migrate: %+v", after)
	}
	for i, want := range []int{1, 2} {
		if after.Applied[i].Version != want {
			t.Fatalf("applied[%d] = %d, want %d", i, after.Applied[i].Version, want)
		}
		if after.Applied[i].Checksum == "" {
			t.Fatalf("applied[%d] has empty checksum", i)
		}
	}

	// Migrate is idempotent.
	again, err := runner.Migrate(ctx)
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("second migrate applied %v, want none", again)
	}

	if err := runner.Down(ctx, 99); !errors.Is(err, ErrNotApplied) {
		t.Fatalf("Down(99) error = %v, want ErrNotApplied", err)
	}
	if err := runner.Down(ctx, 1); err != nil {
		t.Fatalf("Down(1): %v", err)
	}
	if mysqlTableExists(t, db, users) {
		t.Fatal("users table still exists after Down(1)")
	}
	if !mysqlTableExists(t, db, accounts) {
		t.Fatal("Down(1) removed the unrelated accounts table")
	}

	status, err := runner.Status(ctx)
	if err != nil {
		t.Fatalf("status after Down(1): %v", err)
	}
	if fmt.Sprint(versionList(status.Applied)) != "[2]" {
		t.Fatalf("applied after Down(1) = %v, want [2]", versionList(status.Applied))
	}

	if err := runner.DownTo(ctx, 0); err != nil {
		t.Fatalf("DownTo(0): %v", err)
	}
	if mysqlTableExists(t, db, accounts) {
		t.Fatal("accounts table still exists after DownTo(0)")
	}
	status, err = runner.Status(ctx)
	if err != nil {
		t.Fatalf("status after DownTo(0): %v", err)
	}
	if len(status.Applied) != 0 || len(status.Pending) != 2 {
		t.Fatalf("unexpected status after DownTo(0): %+v", status)
	}

	// The migrations table remains, but the history is empty.
	if err := runner.Down(ctx, 1); !errors.Is(err, ErrNotApplied) {
		t.Fatalf("Down on rolled-back version error = %v, want ErrNotApplied", err)
	}
}

func TestSQLRunnerMySQLChecksumDrift(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), mysqlIntegrationTimeout)
	defer cancel()

	db := openMySQLIntegrationDB(t)
	table, lockTable := mysqlMigrationNames("drift")
	users := table + "_users"
	t.Cleanup(func() {
		dropMySQLTables(t, db, users, lockTable, table)
	})

	runner, err := NewSQLRunner(db, MySQL, table)
	if err != nil {
		t.Fatalf("new mysql runner: %v", err)
	}
	runner.Register(Migration{
		Version: 1,
		Name:    "users",
		UpSQL:   "CREATE TABLE " + users + " (id BIGINT PRIMARY KEY) ENGINE=InnoDB",
	})
	if _, err := runner.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	drifted, err := NewSQLRunner(db, MySQL, table)
	if err != nil {
		t.Fatalf("new drifted runner: %v", err)
	}
	drifted.Register(Migration{
		Version: 1,
		Name:    "users",
		UpSQL:   "CREATE TABLE " + users + " (id BIGINT PRIMARY KEY, email VARCHAR(191)) ENGINE=InnoDB",
	})

	_, migrateErr := drifted.Migrate(ctx)
	if !errors.Is(migrateErr, ErrChecksumMismatch) {
		t.Fatalf("migrate error = %v, want ErrChecksumMismatch", migrateErr)
	}
	var check *ChecksumError
	if !errors.As(migrateErr, &check) {
		t.Fatalf("error %T does not wrap *ChecksumError", migrateErr)
	}
	if check.Version != 1 || check.Want == check.Got {
		t.Fatalf("unexpected ChecksumError: %+v", check)
	}

	status, err := drifted.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if len(status.Drift) != 1 || status.Drift[0].Version != 1 {
		t.Fatalf("drift = %+v, want version 1", status.Drift)
	}

	// Down must refuse to run against a drifted migration and must not touch
	// the application schema.
	if err := drifted.Down(ctx, 1); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("down error = %v, want ErrChecksumMismatch", err)
	}
	if !mysqlTableExists(t, db, users) {
		t.Fatal("drifted table was dropped despite checksum failure")
	}
}

func TestSQLRunnerMySQLConcurrentMigrate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), mysqlIntegrationTimeout)
	defer cancel()

	// Two independent *sql.DB handles simulate two processes sharing one
	// database. MySQL takes the portable lease-based lock path.
	dbA := openMySQLIntegrationDB(t)
	dbB := openMySQLIntegrationDB(t)

	table, lockTable := mysqlMigrationNames("concurrent")
	tables := []string{table + "_c1", table + "_c2", table + "_c3"}
	t.Cleanup(func() {
		for _, name := range tables {
			dropMySQLTables(t, dbA, name)
		}
		dropMySQLTables(t, dbA, lockTable, table)
	})

	register := func(r *SQLRunner) {
		for i := 1; i <= 3; i++ {
			r.Register(Migration{
				Version: i,
				Name:    fmt.Sprintf("c%d", i),
				UpSQL:   fmt.Sprintf("CREATE TABLE %s_c%d (id BIGINT PRIMARY KEY) ENGINE=InnoDB", table, i),
				DownSQL: fmt.Sprintf("DROP TABLE %s_c%d", table, i),
			})
		}
	}

	runnerA, err := NewSQLRunner(dbA, MySQL, table)
	if err != nil {
		t.Fatalf("new runner A: %v", err)
	}
	runnerB, err := NewSQLRunner(dbB, MySQL, table)
	if err != nil {
		t.Fatalf("new runner B: %v", err)
	}
	register(runnerA)
	register(runnerB)

	// Pre-create the bookkeeping and lock tables through the normal runner
	// path so the concurrent section does not also race on
	// CREATE TABLE IF NOT EXISTS, which MySQL can reject with a duplicate-table
	// error under concurrency.
	warmup, err := NewSQLRunner(dbA, MySQL, table)
	if err != nil {
		t.Fatalf("new warmup runner: %v", err)
	}
	if _, err := warmup.Migrate(ctx); err != nil {
		t.Fatalf("warmup migrate: %v", err)
	}

	type result struct {
		applied []int
		err     error
	}
	start := make(chan struct{})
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
	for res := range results {
		if res.err != nil {
			t.Fatalf("concurrent migrate: %v", res.err)
		}
		for _, version := range res.applied {
			if seen[version] {
				t.Fatalf("version %d was applied by both runners", version)
			}
			seen[version] = true
		}
	}
	if len(seen) != 3 {
		t.Fatalf("applied versions = %v, want 1,2,3 exactly once", seen)
	}

	status, err := runnerA.Status(ctx)
	if err != nil {
		t.Fatalf("status after concurrent migrate: %v", err)
	}
	if len(status.Applied) != 3 || len(status.Pending) != 0 {
		t.Fatalf("unexpected status after concurrent migrate: %+v", status)
	}
	for i := 1; i <= 3; i++ {
		if !mysqlTableExists(t, dbA, fmt.Sprintf("%s_c%d", table, i)) {
			t.Fatalf("table c%d missing after concurrent migrate", i)
		}
	}
}

func TestSQLRunnerMySQLMigrateLockTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), mysqlIntegrationTimeout)
	defer cancel()

	dbA := openMySQLIntegrationDB(t)
	dbB := openMySQLIntegrationDB(t)
	table, lockTable := mysqlMigrationNames("locktimeout")
	t.Cleanup(func() {
		dropMySQLTables(t, dbA, lockTable, table)
	})

	// Warm the tables first so the lock-row poll below cannot be confused by
	// table creation.
	warmup, err := NewSQLRunner(dbA, MySQL, table)
	if err != nil {
		t.Fatalf("new warmup runner: %v", err)
	}
	if _, err := warmup.Migrate(ctx); err != nil {
		t.Fatalf("warmup migrate: %v", err)
	}

	holder, err := NewSQLRunner(dbA, MySQL, table)
	if err != nil {
		t.Fatalf("new holder runner: %v", err)
	}
	holder.LockTimeout = 10 * time.Second
	holder.Register(Migration{
		Version: 1,
		Name:    "slow",
		// DO SLEEP is a statement without a result set and holds the lease
		// long enough for the second runner to observe the lock.
		UpSQL:   "DO SLEEP(2)",
		DownSQL: "DO SLEEP(0)",
	})

	done := make(chan error, 1)
	go func() {
		_, err := holder.Migrate(ctx)
		done <- err
	}()

	// Wait until the holder has committed its lock row.
	lockDeadline := time.Now().Add(10 * time.Second)
	for {
		var count int
		err := dbB.QueryRow(
			`SELECT COUNT(*) FROM `+lockTable+` WHERE lock_name = ?`, table,
		).Scan(&count)
		if err == nil && count > 0 {
			break
		}
		if time.Now().After(lockDeadline) {
			t.Fatalf("holder never published a lock row: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	waiter, err := NewSQLRunner(dbB, MySQL, table)
	if err != nil {
		t.Fatalf("new waiter runner: %v", err)
	}
	waiter.LockTimeout = 150 * time.Millisecond
	waiter.LockRetryInterval = 10 * time.Millisecond
	waiter.Register(Migration{
		Version: 1,
		Name:    "slow",
		UpSQL:   "DO SLEEP(2)",
		DownSQL: "DO SLEEP(0)",
	})

	started := time.Now()
	if _, err := waiter.Migrate(ctx); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("second Migrate error = %v, want ErrLockTimeout", err)
	}
	if elapsed := time.Since(started); elapsed < waiter.LockTimeout {
		t.Fatalf("lock timeout returned after %s, before the %s wait", elapsed, waiter.LockTimeout)
	}

	if err := <-done; err != nil {
		t.Fatalf("holder migrate: %v", err)
	}
}

// TestSQLRunnerMySQLDDLImplicitCommit documents the one guarantee SQLRunner
// cannot provide on MySQL/MariaDB: DDL is implicitly committed, so a failed
// multi-statement migration still leaves earlier DDL behind.
//
// It only runs when the DSN enables multiStatements (as the CI workflow does),
// because go-sql-driver rejects multi-statement Exec calls otherwise. If the
// server does one day roll the DDL back, this test fails loudly so the honest
// limitation comment can be revisited.
func TestSQLRunnerMySQLDDLImplicitCommit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), mysqlIntegrationTimeout)
	defer cancel()

	db := openMySQLIntegrationDB(t)

	if _, err := db.ExecContext(ctx, `SELECT 1; SELECT 2`); err != nil {
		t.Skipf("DSN does not enable multiStatements; cannot exercise multi-statement migration: %v", err)
	}

	table, lockTable := mysqlMigrationNames("ddl")
	created := table + "_created"
	missing := table + "_missing"
	t.Cleanup(func() {
		dropMySQLTables(t, db, created, lockTable, table)
	})

	runner, err := NewSQLRunner(db, MySQL, table)
	if err != nil {
		t.Fatalf("new mysql runner: %v", err)
	}
	runner.Register(Migration{
		Version: 1,
		Name:    "ddl_then_failure",
		// The CREATE TABLE commits implicitly in MySQL, then the INSERT fails.
		UpSQL: "CREATE TABLE " + created + " (id BIGINT PRIMARY KEY) ENGINE=InnoDB; " +
			"INSERT INTO " + missing + " (id) VALUES (1)",
	})

	if _, err := runner.Migrate(ctx); err == nil {
		t.Fatal("migrate succeeded, want the second statement to fail")
	}

	// This is the limitation, asserted explicitly: the DDL survives even though
	// the migration was not recorded and Migrate returned an error.
	if !mysqlTableExists(t, db, created) {
		t.Fatal("created table was rolled back; MySQL DDL implicit-commit note is now stale")
	}
	var recorded int
	if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table + ` WHERE version = 1`).Scan(&recorded); err != nil {
		t.Fatalf("count recorded migration: %v", err)
	}
	if recorded != 0 {
		t.Fatalf("failed migration recorded %d rows, want 0", recorded)
	}

	status, err := runner.Status(ctx)
	if err != nil {
		t.Fatalf("status after failed migrate: %v", err)
	}
	if len(status.Applied) != 0 || len(status.Pending) != 1 {
		t.Fatalf("unexpected status after failed migrate: %+v", status)
	}
}
