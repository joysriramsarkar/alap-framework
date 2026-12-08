package db

import "testing"

func TestCanonicalNilLangSQLiteRealTransaction(t *testing.T) {
	pool, err := OpenSQLite(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer Close(pool)
	if _, err := pool.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := Transaction(pool, func(tx *Tx) error {
		if _, err := tx.Exec(`INSERT INTO users (name) VALUES ($1)`, "NilLang"); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := pool.QueryRow(`SELECT name FROM users WHERE id = 1`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "NilLang" {
		t.Fatalf("name=%q", name)
	}

	before := name
	if err := Transaction(pool, func(tx *Tx) error {
		if _, err := tx.Exec(`UPDATE users SET name = $1 WHERE id = 1`, "rolled back"); err != nil {
			return err
		}
		return errRollback
	}); err == nil {
		t.Fatal("rollback transaction returned nil")
	}
	if err := pool.QueryRow(`SELECT name FROM users WHERE id = 1`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != before {
		t.Fatalf("transaction was not rolled back: %q", name)
	}
}

var errRollback = &rollbackError{}

type rollbackError struct{}

func (*rollbackError) Error() string { return "rollback" }
