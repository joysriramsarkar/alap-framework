//go:build mysql_integration

package orm

import (
	"context"
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

// TestSQLDriverMySQLIntegration exercises the real SQLDriver against a live
// MySQL/MariaDB server. It is compiled only with `-tags mysql_integration` so
// the default `go test ./...` run does not require a database or the MySQL
// driver, and it skips when TEST_MYSQL_DSN is unset.
//
// Required environment:
//
//	TEST_MYSQL_DSN    go-sql-driver/mysql DSN, e.g.
//	                  alap:alap@tcp(127.0.0.1:3306)/alap?parseTime=true
//	TEST_MYSQL_DRIVER optional database/sql driver name (default "mysql")
//	TEST_MYSQL_DIALECT optional ORM dialect name (default "mysql")
func TestSQLDriverMySQLIntegration(t *testing.T) {
	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN not set; live MySQL/MariaDB verification skipped")
	}
	driverName := os.Getenv("TEST_MYSQL_DRIVER")
	if driverName == "" {
		driverName = "mysql"
	}
	dialectName := os.Getenv("TEST_MYSQL_DIALECT")
	if dialectName == "" {
		dialectName = "mysql"
	}

	// OpenSQLDriver also pings, covering connect/ping.
	driver, err := OpenSQLDriver(driverName, dsn, dialectName)
	if err != nil {
		t.Fatalf("open %s driver: %v", driverName, err)
	}
	defer driver.Close()

	ctx := context.Background()
	if err := driver.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}

	table := "alap_orm_mysql_integration_test"
	_, _ = driver.Exec(ctx, `DROP TABLE IF EXISTS `+table)
	if _, err := driver.Exec(ctx, `CREATE TABLE `+table+` (id INT PRIMARY KEY, name VARCHAR(191) NOT NULL)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	defer func() {
		_, _ = driver.Exec(ctx, `DROP TABLE IF EXISTS `+table)
	}()

	// Insert through the driver so $n placeholders are rebound to ? for MySQL.
	if _, err := driver.Exec(ctx, `INSERT INTO `+table+` (id, name) VALUES ($1, $2)`, 1, "NilLang"); err != nil {
		t.Fatalf("insert via $n rebind: %v", err)
	}

	// ILIKE must be translated to LIKE for MySQL/MariaDB.
	rows, err := driver.Query(Table(table).Select("id", "name").Where("name", "ILIKE", "Nil%"))
	if err != nil {
		t.Fatalf("select with ILIKE translation: %v", err)
	}
	if len(rows) != 1 || rows[0]["name"] != "NilLang" {
		t.Fatalf("ILIKE select rows=%+v err=%v", rows, err)
	}

	// Transaction commit: the inserted row must survive.
	if err := driver.Transaction(ctx, func(tx *sql.Tx) error {
		// database/sql exposes the raw transaction; use the driver's native
		// placeholder here. $n rebinding is covered by driver.Exec above.
		_, err := tx.ExecContext(ctx, `INSERT INTO `+table+` (id, name) VALUES (?, ?)`, 2, "committed")
		return err
	}); err != nil {
		t.Fatalf("commit transaction: %v", err)
	}
	committed, err := driver.Query(Table(table).Where("name", "=", "committed"))
	if err != nil {
		t.Fatalf("query committed row: %v", err)
	}
	if len(committed) != 1 {
		t.Fatalf("committed row missing: %+v", committed)
	}

	// Transaction rollback: the row must not be visible afterwards.
	errRollback := &mysqlRollback{}
	if err := driver.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+` (id, name) VALUES (?, ?)`, 3, "rolledback"); err != nil {
			return err
		}
		return errRollback
	}); err != errRollback {
		t.Fatalf("rollback transaction err = %v, want %v", err, errRollback)
	}
	rolledBack, err := driver.Query(Table(table).Where("name", "=", "rolledback"))
	if err != nil {
		t.Fatalf("query rolled-back row: %v", err)
	}
	if len(rolledBack) != 0 {
		t.Fatalf("rolled-back row is still visible: %+v", rolledBack)
	}

	// MySQL/MariaDB do not support RETURNING for these statements.
	if driver.SupportsReturning() {
		t.Fatalf("dialect %s unexpectedly reports RETURNING support", driver.Dialect)
	}
	if _, err := driver.ReturningClause("id"); err == nil {
		t.Fatal("ReturningClause should reject RETURNING for MySQL/MariaDB")
	}
}

type mysqlRollback struct{}

func (*mysqlRollback) Error() string { return "rollback" }
