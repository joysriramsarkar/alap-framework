package orm

import (
	"context"
	"database/sql"
	"fmt"
)

// SQLDriver executes validated QueryBuilder queries against any registered
// database/sql driver. SQLite and PostgreSQL both accept numbered $n parameters
// emitted by QueryBuilder. Driver registration remains explicit in caller code.
type SQLDriver struct {
	DB      *sql.DB
	Dialect string
}

func NewSQLDriver(db *sql.DB, dialect ...string) *SQLDriver {
	selectedDialect := ""
	if len(dialect) > 0 {
		selectedDialect = dialect[0]
	}
	return &SQLDriver{DB: db, Dialect: selectedDialect}
}
func OpenSQLDriver(driverName, dsn, dialect string) (*SQLDriver, error) {
	db, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &SQLDriver{DB: db, Dialect: dialect}, nil
}

func (d *SQLDriver) Close() error {
	if d == nil || d.DB == nil {
		return nil
	}
	return d.DB.Close()
}
func (d *SQLDriver) Ping(ctx context.Context) error {
	if d == nil || d.DB == nil {
		return sql.ErrConnDone
	}
	return d.DB.PingContext(ctx)
}

func (d *SQLDriver) Query(query *QueryBuilder) ([]map[string]interface{}, error) {
	if query == nil {
		return nil, fmt.Errorf("orm: nil query")
	}
	if query.Err() != nil {
		return nil, query.Err()
	}
	sqlQuery, args := query.ToSQL()
	if sqlQuery == "" {
		return nil, query.Err()
	}
	return d.QueryRaw(context.Background(), sqlQuery, args...)
}
func (d *SQLDriver) QueryContext(ctx context.Context, query *QueryBuilder) ([]map[string]interface{}, error) {
	if query == nil {
		return nil, fmt.Errorf("orm: nil query")
	}
	if query.Err() != nil {
		return nil, query.Err()
	}
	sqlQuery, args := query.ToSQL()
	if sqlQuery == "" {
		return nil, query.Err()
	}
	return d.QueryRaw(ctx, sqlQuery, args...)
}
func (d *SQLDriver) First(query *QueryBuilder) (map[string]interface{}, bool, error) {
	if query != nil {
		query.Limit(1)
	}
	rows, err := d.Query(query)
	if err != nil || len(rows) == 0 {
		return nil, false, err
	}
	return rows[0], true, nil
}

func (d *SQLDriver) QueryRaw(ctx context.Context, query string, args ...interface{}) ([]map[string]interface{}, error) {
	if d == nil || d.DB == nil {
		return nil, sql.ErrConnDone
	}
	rows, err := d.DB.QueryContext(ctx, rebind(query, d.Dialect), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSQLRows(rows)
}
func (d *SQLDriver) Exec(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	if d == nil || d.DB == nil {
		return nil, sql.ErrConnDone
	}
	return d.DB.ExecContext(ctx, rebind(query, d.Dialect), args...)
}

func (d *SQLDriver) Transaction(ctx context.Context, fn func(tx *sql.Tx) error) (err error) {
	if d == nil || d.DB == nil {
		return sql.ErrConnDone
	}
	sqlTx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			_ = sqlTx.Rollback()
			panic(recovered)
		}
		if err != nil {
			_ = sqlTx.Rollback()
		}
	}()
	if err = fn(sqlTx); err != nil {
		return err
	}
	err = sqlTx.Commit()
	return err
}

func scanSQLRows(rows *sql.Rows) ([]map[string]interface{}, error) {
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := make([]map[string]interface{}, 0)
	for rows.Next() {
		raw := make([]interface{}, len(columns))
		pointers := make([]interface{}, len(columns))
		for i := range raw {
			pointers[i] = &raw[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		row := make(map[string]interface{}, len(columns))
		for i, column := range columns {
			value := raw[i]
			if bytes, ok := value.([]byte); ok {
				value = string(bytes)
			}
			row[column] = value
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func rebind(query, dialect string) string { _ = dialect; return query }
