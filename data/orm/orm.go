// Package orm provides a prototype SQL query builder.
//
// Safety model: table/column names and operators cannot be bound as SQL
// parameters, so they are validated against an identifier pattern / an
// operator allowlist before being interpolated. Values are always bound
// as parameters ($1, $2, ... for Postgres, ? for SQLite/MySQL), never
// interpolated. An invalid identifier or operator is not interpolated: it is
// recorded (see QueryBuilder.Err) and ToSQL then returns no SQL, so a rejected
// query cannot be executed by accident through this builder.
//
// Dialects: ToSQL is Postgres-compatible and preserves the historical
// unquoted output for already-validated simple identifiers. ToSQLDialect
// applies a dialect's placeholder style, operator translation and identifier
// quoting in full. WithDialect changes which dialect ToSQL uses.
//
// Transactions: DBPool/Tx are an in-memory prototype only. There is no
// real database connection, driver, atomicity, or rollback behind them;
// Transaction merely serialises the callback under the pool mutex and
// tracks commit/rollback state. Do not rely on it for real transactional
// guarantees.
package orm

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// identRe matches a (possibly qualified) SQL identifier: name or table.name.
var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)

// allowedOperators is the Where operator allowlist (compared upper-cased).
// Dialect-specific filtering/translation happens in Dialect.NormalizeOperator.
var allowedOperators = map[string]bool{
	"=": true, "!=": true, "<>": true,
	"<": true, "<=": true, ">": true, ">=": true,
	"LIKE": true, "ILIKE": true, "IN": true,
	"IS": true, "IS NOT": true,
}

func validIdent(s string) bool { return identRe.MatchString(s) }

type whereClause struct {
	column   string
	operator string // already normalised to upper case
	value    interface{}
}

type orderClause struct {
	column    string
	direction string // ASC or DESC
}

type QueryBuilder struct {
	table    string
	selected []string
	wheres   []whereClause
	groupBy  []string
	orderBy  []orderClause
	limit    int
	offset   int
	dialect  Dialect // zero means Postgres for ToSQL
	err      error   // first validation error, if any
}

func Table(name string) *QueryBuilder {
	q := &QueryBuilder{
		table:    name,
		selected: []string{"*"},
		wheres:   make([]whereClause, 0),
	}
	if !validIdent(name) {
		q.setErr(fmt.Errorf("orm: invalid table name %q", name))
	}
	return q
}

func (q *QueryBuilder) setErr(err error) {
	if q.err == nil {
		q.err = err
	}
}

func (q *QueryBuilder) Select(cols ...string) *QueryBuilder {
	if len(cols) == 0 {
		q.setErr(fmt.Errorf("orm: Select requires at least one column"))
		return q
	}
	for _, c := range cols {
		if c != "*" && !validIdent(c) {
			q.setErr(fmt.Errorf("orm: invalid column name %q", c))
			return q
		}
	}
	q.selected = append([]string(nil), cols...)
	return q
}

// Where adds a predicate. col must be a plain (optionally qualified)
// identifier and op must be on the allowlist; otherwise the predicate is
// dropped and the error is recorded in Err (and ToSQL returns no SQL).
// Dialect-specific operator translation is applied when SQL is rendered.
func (q *QueryBuilder) Where(col, op string, val interface{}) *QueryBuilder {
	opNorm := strings.ToUpper(strings.Join(strings.Fields(op), " "))
	if !validIdent(col) {
		q.setErr(fmt.Errorf("orm: invalid column name %q in Where", col))
		return q
	}
	if !allowedOperators[opNorm] {
		q.setErr(fmt.Errorf("orm: operator %q is not allowed in Where", op))
		return q
	}
	q.wheres = append(q.wheres, whereClause{column: col, operator: opNorm, value: val})
	return q
}

// GroupBy appends validated grouping columns. Invalid identifiers are rejected
// and make ToSQL return no SQL.
func (q *QueryBuilder) GroupBy(cols ...string) *QueryBuilder {
	if len(cols) == 0 {
		q.setErr(fmt.Errorf("orm: GroupBy requires at least one column"))
		return q
	}
	for _, col := range cols {
		if !validIdent(col) {
			q.setErr(fmt.Errorf("orm: invalid column name %q in GroupBy", col))
			return q
		}
	}
	q.groupBy = append(q.groupBy, cols...)
	return q
}

// OrderBy appends a validated ordering term. direction must be ASC or DESC
// (case-insensitive); anything else is rejected. The direction is never
// interpolated unchecked.
func (q *QueryBuilder) OrderBy(col, direction string) *QueryBuilder {
	if !validIdent(col) {
		q.setErr(fmt.Errorf("orm: invalid column name %q in OrderBy", col))
		return q
	}
	dir := strings.ToUpper(strings.Join(strings.Fields(direction), " "))
	if dir != "ASC" && dir != "DESC" {
		q.setErr(fmt.Errorf("orm: invalid order direction %q; want ASC or DESC", direction))
		return q
	}
	q.orderBy = append(q.orderBy, orderClause{column: col, direction: dir})
	return q
}

func (q *QueryBuilder) Limit(limit int) *QueryBuilder {
	if limit < 0 {
		q.setErr(fmt.Errorf("orm: negative LIMIT %d", limit))
		return q
	}
	q.limit = limit
	return q
}

func (q *QueryBuilder) Offset(offset int) *QueryBuilder {
	if offset < 0 {
		q.setErr(fmt.Errorf("orm: negative OFFSET %d", offset))
		return q
	}
	q.offset = offset
	return q
}

// WithDialect selects the dialect used by ToSQL and validates existing
// predicates against it. ToSQLDialect remains available for rendering the same
// builder for another dialect without mutating it.
func (q *QueryBuilder) WithDialect(dialect Dialect) *QueryBuilder {
	normalized, err := dialect.normalize()
	if err != nil {
		q.setErr(err)
		return q
	}
	q.dialect = normalized
	for _, where := range q.wheres {
		if _, err := normalized.NormalizeOperator(where.operator); err != nil {
			q.setErr(err)
			return q
		}
	}
	return q
}

// Dialect returns the dialect selected with WithDialect, or Postgres when none
// was selected.
func (q *QueryBuilder) Dialect() Dialect {
	if q.dialect == "" {
		return Postgres
	}
	return q.dialect
}

// Err returns the first validation error recorded while building, if any.
func (q *QueryBuilder) Err() error { return q.err }

// ToSQL renders the query using the builder's selected dialect (Postgres by
// default). It keeps the historical unquoted identifier output; use
// ToSQLDialect when full dialect quoting is wanted.
func (q *QueryBuilder) ToSQL() (string, []interface{}) {
	dialect := q.dialect
	if dialect == "" {
		dialect = Postgres
	}
	sql, args, err := q.build(dialect, false)
	if err != nil {
		return "", nil
	}
	return sql, args
}

// ToSQLDialect renders the query for dialect without mutating the builder.
// Identifiers are fully quoted for that dialect.
func (q *QueryBuilder) ToSQLDialect(dialect Dialect) (string, []interface{}) {
	sql, args, _ := q.ToSQLDialectErr(dialect)
	return sql, args
}

// ToSQLDialectErr is ToSQLDialect with an explicit error. It reports builder
// validation errors and unsupported dialects/operators.
func (q *QueryBuilder) ToSQLDialectErr(dialect Dialect) (string, []interface{}, error) {
	return q.build(dialect, true)
}

func (q *QueryBuilder) build(dialect Dialect, quote bool) (string, []interface{}, error) {
	normalized, err := dialect.normalize()
	if err != nil {
		return "", nil, err
	}
	if q.err != nil {
		return "", nil, q.err
	}
	if len(q.selected) == 0 {
		return "", nil, fmt.Errorf("orm: no columns selected")
	}

	ident := func(value string) (string, error) {
		if !validIdent(value) {
			// Defence in depth: every caller validates first, but never let
			// an unchecked identifier reach the output.
			return "", fmt.Errorf("orm: invalid identifier %q", value)
		}
		if !quote {
			return value, nil
		}
		return normalized.QuoteIdentifier(value)
	}

	table, err := ident(q.table)
	if err != nil {
		return "", nil, err
	}

	selected := make([]string, 0, len(q.selected))
	for _, column := range q.selected {
		if column == "*" {
			selected = append(selected, "*")
			continue
		}
		quotedColumn, err := ident(column)
		if err != nil {
			return "", nil, err
		}
		selected = append(selected, quotedColumn)
	}

	args := make([]interface{}, 0, len(q.wheres))
	wheres := make([]string, 0, len(q.wheres))
	for _, where := range q.wheres {
		operator, err := normalized.NormalizeOperator(where.operator)
		if err != nil {
			return "", nil, err
		}
		column, err := ident(where.column)
		if err != nil {
			return "", nil, err
		}
		placeholder := normalized.Placeholder(len(args) + 1)
		wheres = append(wheres, fmt.Sprintf("%s %s %s", column, operator, placeholder))
		args = append(args, where.value)
	}

	sqlText := fmt.Sprintf("SELECT %s FROM %s", strings.Join(selected, ", "), table)
	if len(wheres) > 0 {
		sqlText += " WHERE " + strings.Join(wheres, " AND ")
	}
	if len(q.groupBy) > 0 {
		grouped := make([]string, 0, len(q.groupBy))
		for _, column := range q.groupBy {
			quotedColumn, err := ident(column)
			if err != nil {
				return "", nil, err
			}
			grouped = append(grouped, quotedColumn)
		}
		sqlText += " GROUP BY " + strings.Join(grouped, ", ")
	}
	if len(q.orderBy) > 0 {
		ordered := make([]string, 0, len(q.orderBy))
		for _, order := range q.orderBy {
			if order.direction != "ASC" && order.direction != "DESC" {
				return "", nil, fmt.Errorf("orm: invalid order direction %q", order.direction)
			}
			column, err := ident(order.column)
			if err != nil {
				return "", nil, err
			}
			ordered = append(ordered, column+" "+order.direction)
		}
		sqlText += " ORDER BY " + strings.Join(ordered, ", ")
	}
	if q.limit > 0 {
		sqlText += fmt.Sprintf(" LIMIT %d", q.limit)
	}
	if q.offset > 0 {
		// MySQL requires LIMIT before OFFSET; use the documented maximum
		// BIGINT UNSIGNED limit to express "no limit" when only OFFSET is set.
		if (normalized == MySQL || normalized == MariaDB) && q.limit == 0 {
			sqlText += " LIMIT 18446744073709551615"
		}
		sqlText += fmt.Sprintf(" OFFSET %d", q.offset)
	}
	return sqlText, args, nil
}

// Tx tracks the outcome of a prototype DBPool.Transaction. It holds no
// database connection and buffers no operations: Commit/Rollback only
// record state, they do not make any real work atomic or undo it.
type Tx struct {
	committed  bool
	rolledBack bool
}

func (tx *Tx) Commit() error {
	tx.committed = true
	return nil
}

// Rollback marks the transaction rolled back (state only; see package doc).
func (tx *Tx) Rollback() error {
	tx.rolledBack = true
	return nil
}

func (tx *Tx) Committed() bool  { return tx.committed }
func (tx *Tx) RolledBack() bool { return tx.rolledBack }

// DBPool is a prototype transaction boundary: it serialises Transaction
// callbacks with a mutex. It is not a connection pool.
type DBPool struct {
	mu sync.Mutex
}

func NewDBPool() *DBPool {
	return &DBPool{}
}

// Transaction runs fn while holding the pool lock. If fn returns an
// error, the Tx is marked rolled back and the error is returned;
// otherwise the Tx is committed (unless fn already committed it).
func (p *DBPool) Transaction(fn func(tx *Tx) error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	tx := &Tx{}
	if err := fn(tx); err != nil {
		tx.rolledBack = true
		return err
	}
	if !tx.committed {
		return tx.Commit()
	}
	return nil
}
