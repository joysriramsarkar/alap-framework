// Package db exposes canonical NilLang real database pools through Alap.
// SQLite uses the canonical pure-Go SQLite driver; PostgreSQL uses canonical
// NilLang's pgx/stdlib integration. No second ORM or driver registry is created.
package db

import (
	"database/sql"

	nilalapdata "github.com/joysriramsarkar/nilLang/pkg/alap/data"
)

type Pool = nilalapdata.RealDBPool
type Tx = nilalapdata.RealTx
type DriverType = nilalapdata.DriverType

func OpenSQLite(dsn string) (*Pool, error)   { return nilalapdata.OpenSQLite(dsn) }
func OpenPostgres(dsn string) (*Pool, error) { return nilalapdata.OpenPostgres(dsn) }
func Ping(pool *Pool) error {
	if pool == nil {
		return sql.ErrConnDone
	}
	return pool.Ping()
}
func Close(pool *Pool) error {
	if pool == nil {
		return nil
	}
	return pool.Close()
}

// Transaction runs fn in a real atomic transaction. Panics are rolled back and
// returned as errors by canonical NilLang. Automatic rollback happens on error.
func Transaction(pool *Pool, fn func(tx *Tx) error) error {
	if pool == nil {
		return sql.ErrConnDone
	}
	return pool.Transaction(fn)
}
func TransactionWithRetry(pool *Pool, maxRetries int, fn func(tx *Tx) error) error {
	if pool == nil {
		return sql.ErrConnDone
	}
	return pool.TransactionWithRetry(fn, maxRetries)
}
