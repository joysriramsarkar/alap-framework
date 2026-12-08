package orm

import (
	"fmt"
	"strconv"
	"strings"
)

// Dialect identifies the SQL dialect used to render a query. The zero value
// is treated as Postgres by the driver and builder entry points, so existing
// code that does not choose a dialect keeps its previous behaviour.
type Dialect string

const (
	Postgres Dialect = "postgres"
	SQLite   Dialect = "sqlite"
	MySQL    Dialect = "mysql"
	MariaDB  Dialect = "mariadb"
)

// Aliases with explicit Dialect prefixes are provided for callers that prefer
// namespaced constants.
const (
	DialectPostgres = Postgres
	DialectSQLite   = SQLite
	DialectMySQL    = MySQL
	DialectMariaDB  = MariaDB
)

// ParseDialect normalises a dialect name. An empty name selects Postgres.
// Common driver aliases are accepted; unknown names are rejected rather than
// silently falling back to a dialect that could emit the wrong placeholders.
func ParseDialect(name string) (Dialect, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "postgres", "postgresql", "pg", "pgx":
		return Postgres, nil
	case "sqlite", "sqlite3":
		return SQLite, nil
	case "mysql":
		return MySQL, nil
	case "mariadb", "maria":
		return MariaDB, nil
	default:
		return "", fmt.Errorf("orm: unsupported dialect %q", name)
	}
}

func (d Dialect) normalize() (Dialect, error) {
	return ParseDialect(string(d))
}

// String returns the canonical dialect name. Unknown values are returned
// unchanged so they remain visible in errors and logs.
func (d Dialect) String() string {
	normalized, err := d.normalize()
	if err != nil {
		return string(d)
	}
	return string(normalized)
}

// Placeholder returns the bind placeholder for the n-th argument (1-based).
// Postgres uses $1, $2, ...; SQLite, MySQL and MariaDB use ?.
func (d Dialect) Placeholder(n int) string {
	normalized, err := d.normalize()
	if err != nil || normalized != Postgres {
		return "?"
	}
	return "$" + strconv.Itoa(n)
}

// SupportsReturning reports whether the dialect supports a RETURNING clause
// for the SQL statements this package can build. Postgres and modern SQLite
// support RETURNING. MySQL does not. MariaDB has partial RETURNING support
// (only some statement forms), so it is conservatively treated as unsupported.
func (d Dialect) SupportsReturning() bool {
	normalized, err := d.normalize()
	if err != nil {
		return false
	}
	return normalized == Postgres || normalized == SQLite
}

// QuoteIdentifier validates a possibly qualified identifier and quotes each
// part using the dialect's quoting rules. Validation deliberately happens
// before quoting: quoting is not a substitute for rejecting injection input.
func (d Dialect) QuoteIdentifier(identifier string) (string, error) {
	normalized, err := d.normalize()
	if err != nil {
		return "", err
	}
	if !validIdent(identifier) {
		return "", fmt.Errorf("orm: invalid identifier %q", identifier)
	}
	parts := strings.Split(identifier, ".")
	for i, part := range parts {
		switch normalized {
		case MySQL, MariaDB:
			parts[i] = "`" + strings.ReplaceAll(part, "`", "``") + "`"
		default:
			parts[i] = `"` + strings.ReplaceAll(part, `"`, `""`) + `"`
		}
	}
	return strings.Join(parts, "."), nil
}

// NormalizeOperator checks an operator against the package allowlist and
// applies the dialect's translation rules. ILIKE is valid Postgres syntax;
// SQLite and MySQL do not have it, so it is translated to LIKE. LIKE's case
// sensitivity then follows the database collation/PRAGMA settings. Unknown
// operators are rejected.
func (d Dialect) NormalizeOperator(op string) (string, error) {
	normalized, err := d.normalize()
	if err != nil {
		return "", err
	}
	opNorm := strings.ToUpper(strings.Join(strings.Fields(op), " "))
	if !allowedOperators[opNorm] {
		return "", fmt.Errorf("orm: operator %q is not allowed in Where", op)
	}
	if normalized != Postgres && opNorm == "ILIKE" {
		return "LIKE", nil
	}
	return opNorm, nil
}

// ReturningClause validates columns and returns a safe RETURNING clause, or an
// error when the dialect does not support it. Callers should use this instead
// of appending RETURNING themselves.
func (d Dialect) ReturningClause(columns ...string) (string, error) {
	normalized, err := d.normalize()
	if err != nil {
		return "", err
	}
	if !normalized.SupportsReturning() {
		return "", fmt.Errorf("orm: RETURNING is not supported by dialect %s", normalized)
	}
	if len(columns) == 0 {
		return "", fmt.Errorf("orm: RETURNING requires at least one column")
	}
	quoted := make([]string, 0, len(columns))
	for _, column := range columns {
		if column == "*" {
			quoted = append(quoted, "*")
			continue
		}
		if !validIdent(column) {
			return "", fmt.Errorf("orm: invalid column name %q in RETURNING", column)
		}
		quotedColumn, err := normalized.QuoteIdentifier(column)
		if err != nil {
			return "", err
		}
		quoted = append(quoted, quotedColumn)
	}
	return " RETURNING " + strings.Join(quoted, ", "), nil
}
