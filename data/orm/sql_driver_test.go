package orm

import (
	"context"
	"database/sql"
	"os"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

func TestSQLDriverPostgresIntegration(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set; live PostgreSQL verification pending")
	}
	driver, err := OpenSQLDriver("pgx", dsn, "postgres")
	if err != nil {
		t.Fatal(err)
	}
	defer driver.Close()
	ctx := context.Background()
	table := "alap_orm_integration_test"
	_, _ = driver.Exec(ctx, `DROP TABLE IF EXISTS `+table)
	if _, err := driver.Exec(ctx, `CREATE TABLE `+table+` (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	defer driver.Exec(ctx, `DROP TABLE IF EXISTS `+table)
	if _, err := driver.Exec(ctx, `INSERT INTO `+table+` (id, name) VALUES ($1, $2)`, 1, "NilLang"); err != nil {
		t.Fatal(err)
	}
	rows, err := driver.Query(Table(table).Where("name", "ILIKE", "nil%"))
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	errRollback := &ormRollback{}
	if err := driver.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+` (id, name) VALUES ($1, $2)`, 2, "rollback"); err != nil {
			return err
		}
		return errRollback
	}); err != errRollback {
		t.Fatalf("rollback err=%v", err)
	}
}

func TestSQLDriverSQLiteQueryBuilderAndRealRollback(t *testing.T) {
	driver, err := OpenSQLDriver("sqlite", ":memory:", "sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer driver.Close()
	ctx := context.Background()
	if _, err := driver.Exec(ctx, `CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL, age INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.Exec(ctx, `INSERT INTO users (name, age) VALUES ($1, $2)`, "NilLang", 4); err != nil {
		t.Fatal(err)
	}
	rows, err := driver.Query(Table("users").Select("id", "name", "age").Where("age", ">=", 4))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["name"] != "NilLang" {
		t.Fatalf("rows=%+v", rows)
	}
	first, ok, err := driver.First(Table("users").Where("name", "=", "NilLang"))
	if err != nil || !ok || first["name"] != "NilLang" {
		t.Fatalf("first=%+v ok=%v err=%v", first, ok, err)
	}

	errRollback := &ormRollback{}
	if err := driver.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (name, age) VALUES ($1, $2)`, "rollback", 1); err != nil {
			return err
		}
		return errRollback
	}); err != errRollback {
		t.Fatalf("rollback err=%v", err)
	}
	rolledBack, err := driver.Query(Table("users").Where("name", "=", "rollback"))
	if err != nil || len(rolledBack) != 0 {
		t.Fatalf("rolled back rows=%+v err=%v", rolledBack, err)
	}
}

type ormRollback struct{}

func (*ormRollback) Error() string { return "rollback" }
