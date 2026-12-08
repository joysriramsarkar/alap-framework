package orm

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// SQLDriver executes validated QueryBuilder queries against any registered
// database/sql driver. The driver's Dialect controls placeholder rendering and
// rebinding: Postgres keeps numbered $n placeholders; SQLite, MySQL and
// MariaDB use positional ? placeholders. Driver registration remains explicit
// in caller code. An empty dialect defaults to Postgres.
type SQLDriver struct {
	DB      *sql.DB
	Dialect Dialect

	dialectErr error // set when a constructor was given an unknown dialect
}

// NewSQLDriver creates a driver for db. If dialect is omitted or empty,
// Postgres is used. An unknown dialect is retained as an error and reported by
// operations rather than being silently treated as Postgres.
func NewSQLDriver(db *sql.DB, dialect ...string) *SQLDriver {
	d := &SQLDriver{DB: db, Dialect: Postgres}
	if len(dialect) > 0 && strings.TrimSpace(dialect[0]) != "" {
		parsed, err := ParseDialect(dialect[0])
		if err != nil {
			d.Dialect = Dialect(dialect[0])
			d.dialectErr = err
		} else {
			d.Dialect = parsed
		}
	}
	return d
}

// NewSQLDriverWithDialect is the typed-dialect constructor. An empty dialect
// selects Postgres.
func NewSQLDriverWithDialect(db *sql.DB, dialect Dialect) (*SQLDriver, error) {
	normalized, err := dialect.normalize()
	if err != nil {
		return nil, err
	}
	return &SQLDriver{DB: db, Dialect: normalized}, nil
}

// OpenSQLDriver opens and pings a database using the requested dialect. An
// unknown dialect is rejected before any connection is opened.
func OpenSQLDriver(driverName, dsn, dialect string) (*SQLDriver, error) {
	normalized, err := ParseDialect(dialect)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &SQLDriver{DB: db, Dialect: normalized}, nil
}

func (d *SQLDriver) effectiveDialect() (Dialect, error) {
	if d == nil {
		return "", sql.ErrConnDone
	}
	if d.dialectErr != nil {
		return "", d.dialectErr
	}
	return d.Dialect.normalize()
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

// SupportsReturning reports whether the driver's dialect supports RETURNING.
func (d *SQLDriver) SupportsReturning() bool {
	dialect, err := d.effectiveDialect()
	return err == nil && dialect.SupportsReturning()
}

// ReturningClause returns a validated, dialect-quoted RETURNING clause or an
// error when the dialect does not support RETURNING.
func (d *SQLDriver) ReturningClause(columns ...string) (string, error) {
	dialect, err := d.effectiveDialect()
	if err != nil {
		return "", err
	}
	return dialect.ReturningClause(columns...)
}

func (d *SQLDriver) Query(query *QueryBuilder) ([]map[string]interface{}, error) {
	return d.QueryContext(context.Background(), query)
}

func (d *SQLDriver) QueryContext(ctx context.Context, query *QueryBuilder) ([]map[string]interface{}, error) {
	if d == nil || d.DB == nil {
		return nil, sql.ErrConnDone
	}
	if query == nil {
		return nil, fmt.Errorf("orm: nil query")
	}
	if query.Err() != nil {
		return nil, query.Err()
	}
	dialect, err := d.effectiveDialect()
	if err != nil {
		return nil, err
	}
	sqlQuery, args, err := query.ToSQLDialectErr(dialect)
	if err != nil {
		return nil, err
	}
	if sqlQuery == "" {
		return nil, fmt.Errorf("orm: empty query")
	}
	return d.queryRawWithDialect(ctx, dialect, sqlQuery, args...)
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

// QueryRaw rebinds numbered placeholders for the driver's dialect and executes
// the query. It is suitable for raw SQL that uses the same $n convention as
// QueryBuilder; SQLite/MySQL receive ? placeholders.
func (d *SQLDriver) QueryRaw(ctx context.Context, query string, args ...interface{}) ([]map[string]interface{}, error) {
	if d == nil || d.DB == nil {
		return nil, sql.ErrConnDone
	}
	dialect, err := d.effectiveDialect()
	if err != nil {
		return nil, err
	}
	return d.queryRawWithDialect(ctx, dialect, query, args...)
}

func (d *SQLDriver) queryRawWithDialect(ctx context.Context, dialect Dialect, query string, args ...interface{}) ([]map[string]interface{}, error) {
	if d == nil || d.DB == nil {
		return nil, sql.ErrConnDone
	}
	boundQuery, boundArgs, err := rebindQuery(query, args, dialect)
	if err != nil {
		return nil, err
	}
	rows, err := d.DB.QueryContext(ctx, boundQuery, boundArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSQLRows(rows)
}

// Exec rebinds numbered placeholders for the driver's dialect before execution.
func (d *SQLDriver) Exec(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	if d == nil || d.DB == nil {
		return nil, sql.ErrConnDone
	}
	dialect, err := d.effectiveDialect()
	if err != nil {
		return nil, err
	}
	boundQuery, boundArgs, err := rebindQuery(query, args, dialect)
	if err != nil {
		return nil, err
	}
	return d.DB.ExecContext(ctx, boundQuery, boundArgs...)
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

// rebind rewrites numbered placeholders for dialects that use ?. It is
// conservative: quoted strings, quoted identifiers and comments are copied
// untouched. Postgres (and unknown dialects) are returned unchanged.
func rebind(query string, dialect Dialect) string {
	rewritten, _, err := rewriteNumberedPlaceholders(query, dialect)
	if err != nil {
		return query
	}
	return rewritten
}

// rebindQuery is rebind plus argument reordering. Reordering matters when a
// raw query refers to the same numbered placeholder more than once: the
// positional driver needs the argument duplicated in occurrence order.
func rebindQuery(query string, args []interface{}, dialect Dialect) (string, []interface{}, error) {
	rewritten, order, err := rewriteNumberedPlaceholders(query, dialect)
	if err != nil {
		return "", nil, err
	}
	if len(order) == 0 {
		return rewritten, args, nil
	}
	maxIndex := 0
	for _, index := range order {
		if index < 0 || index >= len(args) {
			return "", nil, fmt.Errorf("orm: no argument for placeholder $%d", index+1)
		}
		if index+1 > maxIndex {
			maxIndex = index + 1
		}
	}
	if maxIndex != len(args) {
		return "", nil, fmt.Errorf("orm: %d arguments supplied for %d numbered placeholders", len(args), maxIndex)
	}
	rebound := make([]interface{}, len(order))
	for i, index := range order {
		rebound[i] = args[index]
	}
	return rewritten, rebound, nil
}

func rewriteNumberedPlaceholders(query string, dialect Dialect) (string, []int, error) {
	normalized, err := dialect.normalize()
	if err != nil {
		return "", nil, err
	}
	if normalized == Postgres {
		return query, nil, nil
	}
	backslashEscapes := normalized == MySQL || normalized == MariaDB

	var out strings.Builder
	out.Grow(len(query))
	order := make([]int, 0, 4)
	for i := 0; i < len(query); {
		switch query[i] {
		case '\'', '"', '`':
			end := skipQuoted(query, i, query[i], backslashEscapes)
			out.WriteString(query[i:end])
			i = end
		case '-':
			if i+1 < len(query) && query[i+1] == '-' {
				end := skipLineComment(query, i)
				out.WriteString(query[i:end])
				i = end
				continue
			}
			out.WriteByte(query[i])
			i++
		case '/':
			if i+1 < len(query) && query[i+1] == '*' {
				end := skipBlockComment(query, i)
				out.WriteString(query[i:end])
				i = end
				continue
			}
			out.WriteByte(query[i])
			i++
		case '$':
			number, end, ok := scanNumberedPlaceholder(query, i)
			if !ok {
				out.WriteByte(query[i])
				i++
				continue
			}
			order = append(order, number-1)
			out.WriteByte('?')
			i = end
		default:
			out.WriteByte(query[i])
			i++
		}
	}
	return out.String(), order, nil
}

func scanNumberedPlaceholder(query string, start int) (int, int, bool) {
	if start+1 >= len(query) || query[start] != '$' || query[start+1] < '0' || query[start+1] > '9' {
		return 0, start, false
	}
	end := start + 1
	for end < len(query) && query[end] >= '0' && query[end] <= '9' {
		end++
	}
	number, err := strconv.Atoi(query[start+1 : end])
	if err != nil || number < 1 {
		return 0, start, false
	}
	return number, end, true
}

func skipQuoted(value string, start int, quote byte, backslashEscapes bool) int {
	for i := start + 1; i < len(value); {
		if backslashEscapes && value[i] == '\\' && i+1 < len(value) {
			i += 2
			continue
		}
		if value[i] == quote {
			if i+1 < len(value) && value[i+1] == quote {
				i += 2
				continue
			}
			return i + 1
		}
		i++
	}
	return len(value)
}

func skipLineComment(value string, start int) int {
	for i := start + 2; i < len(value); i++ {
		if value[i] == '\n' {
			return i + 1
		}
	}
	return len(value)
}

func skipBlockComment(value string, start int) int {
	for i := start + 2; i+1 < len(value); i++ {
		if value[i] == '*' && value[i+1] == '/' {
			return i + 2
		}
	}
	return len(value)
}
