package orm

import (
	"strings"
	"testing"
)

func dialectQuery() *QueryBuilder {
	return Table("users").
		Select("id", "email").
		Where("status", "=", "active").
		Where("age", ">=", 18).
		GroupBy("status").
		OrderBy("id", "DESC").
		Limit(10).
		Offset(5)
}

func TestDialectPlaceholderRendering(t *testing.T) {
	sqlText, args := dialectQuery().ToSQL()
	if !strings.Contains(sqlText, "status = $1") || !strings.Contains(sqlText, "age >= $2") {
		t.Fatalf("default Postgres SQL lost numbered placeholders: %s", sqlText)
	}
	if len(args) != 2 || args[0] != "active" || args[1] != 18 {
		t.Fatalf("unexpected args: %#v", args)
	}
	if strings.Contains(sqlText, `"users"`) {
		t.Fatalf("ToSQL should preserve legacy unquoted identifiers: %s", sqlText)
	}

	tests := []struct {
		name        string
		dialect     Dialect
		quote       string
		placeholder string
	}{
		{name: "postgres", dialect: Postgres, quote: `"`, placeholder: "$1"},
		{name: "sqlite", dialect: SQLite, quote: `"`, placeholder: "?"},
		{name: "mysql", dialect: MySQL, quote: "`", placeholder: "?"},
		{name: "mariadb", dialect: MariaDB, quote: "`", placeholder: "?"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rendered, renderedArgs := dialectQuery().ToSQLDialect(tc.dialect)
			if !strings.Contains(rendered, tc.placeholder) {
				t.Fatalf("expected placeholder %q in %s", tc.placeholder, rendered)
			}
			if !strings.Contains(rendered, tc.quote+"users"+tc.quote) || !strings.Contains(rendered, tc.quote+"status"+tc.quote) {
				t.Fatalf("expected %s-quoted identifiers in %s", tc.quote, rendered)
			}
			if !strings.Contains(rendered, "GROUP BY") || !strings.Contains(rendered, "ORDER BY") {
				t.Fatalf("missing GROUP BY/ORDER BY in %s", rendered)
			}
			if !strings.Contains(rendered, "LIMIT 10 OFFSET 5") {
				t.Fatalf("missing LIMIT/OFFSET in %s", rendered)
			}
			if len(renderedArgs) != 2 || renderedArgs[0] != "active" || renderedArgs[1] != 18 {
				t.Fatalf("unexpected rendered args: %#v", renderedArgs)
			}
		})
	}

	pg, _ := dialectQuery().ToSQLDialect(Postgres)
	if !strings.Contains(pg, "status\" = $1") || !strings.Contains(pg, "age\" >= $2") {
		t.Fatalf("expected two numbered placeholders in %s", pg)
	}
	mysql, _ := dialectQuery().ToSQLDialect(MySQL)
	if strings.Contains(mysql, "$1") || strings.Count(mysql, "?") != 2 {
		t.Fatalf("expected exactly two positional placeholders in %s", mysql)
	}
}

func TestWithDialectAffectsToSQL(t *testing.T) {
	q := dialectQuery().WithDialect(SQLite)
	if q.Err() != nil {
		t.Fatal(q.Err())
	}
	if q.Dialect() != SQLite {
		t.Fatalf("dialect = %q", q.Dialect())
	}
	sqlText, _ := q.ToSQL()
	if strings.Contains(sqlText, "$1") || strings.Count(sqlText, "?") != 2 {
		t.Fatalf("WithDialect(SQLite) should emit ? placeholders: %s", sqlText)
	}
	if !strings.Contains(sqlText, "users") || !strings.Contains(sqlText, "LIMIT 10 OFFSET 5") {
		t.Fatalf("unexpected SQL: %s", sqlText)
	}
}

func TestOffsetOnlyMySQLRequiresLimit(t *testing.T) {
	sqlText, _ := Table("users").Select("id").Offset(5).ToSQLDialect(MySQL)
	if !strings.Contains(sqlText, "LIMIT 18446744073709551615 OFFSET 5") {
		t.Fatalf("mysql offset-only SQL invalid: %s", sqlText)
	}
	sqlText, _ = Table("users").Select("id").Offset(5).ToSQLDialect(Postgres)
	if !strings.Contains(sqlText, " OFFSET 5") || strings.Contains(sqlText, "LIMIT") {
		t.Fatalf("postgres offset-only SQL invalid: %s", sqlText)
	}
}

func TestILIKEIsTranslatedOrRejectedPerDialect(t *testing.T) {
	postgres, _ := Table("users").Where("name", "ilike", "nil%").ToSQLDialect(Postgres)
	if !strings.Contains(postgres, "ILIKE") {
		t.Fatalf("Postgres should keep ILIKE: %s", postgres)
	}

	for _, dialect := range []Dialect{SQLite, MySQL, MariaDB} {
		t.Run(dialect.String(), func(t *testing.T) {
			rendered, _ := Table("users").Where("name", "ILIKE", "nil%").ToSQLDialect(dialect)
			if strings.Contains(strings.ToUpper(rendered), "ILIKE") {
				t.Fatalf("dialect %s must not emit unsupported ILIKE: %s", dialect, rendered)
			}
			if !strings.Contains(rendered, " LIKE ") {
				t.Fatalf("dialect %s should translate ILIKE to LIKE: %s", dialect, rendered)
			}

			q := Table("users").Where("name", "ILIKE", "nil%").WithDialect(dialect)
			if q.Err() != nil {
				t.Fatalf("translated ILIKE should not be an error for %s: %v", dialect, q.Err())
			}
		})
	}

	for _, dialect := range []Dialect{Postgres, SQLite, MySQL, MariaDB} {
		q := Table("users").Where("name", "REGEXP", "nil.*")
		if q.Err() == nil {
			t.Fatalf("non-allowlisted operator accepted for %s", dialect)
		}
		if sqlText, _ := q.ToSQL(); sqlText != "" {
			t.Fatalf("rejected operator produced SQL for %s: %s", dialect, sqlText)
		}
	}
}

func TestIdentifierQuotingAndInjection(t *testing.T) {
	tests := []struct {
		dialect Dialect
		input   string
		want    string
	}{
		{Postgres, "users", `"users"`},
		{Postgres, "users.id", `"users"."id"`},
		{SQLite, "User", `"User"`},
		{MySQL, "users", "`users`"},
		{MySQL, "users.id", "`users`.`id`"},
	}
	for _, tc := range tests {
		got, err := tc.dialect.QuoteIdentifier(tc.input)
		if err != nil {
			t.Fatalf("%s QuoteIdentifier(%q): %v", tc.dialect, tc.input, err)
		}
		if got != tc.want {
			t.Errorf("%s QuoteIdentifier(%q) = %q, want %q", tc.dialect, tc.input, got, tc.want)
		}
	}

	for _, dialect := range []Dialect{Postgres, SQLite, MySQL, MariaDB} {
		for _, invalid := range []string{"users; DROP TABLE users", `users"`, "users.id;--", "", "1users"} {
			if got, err := dialect.QuoteIdentifier(invalid); err == nil || got != "" {
				t.Errorf("%s accepted invalid identifier %q (got %q, err=%v)", dialect, invalid, got, err)
			}
		}
	}

	rendered, _ := Table("User").Select("Order").Where("Mixed.Col", "=", 1).ToSQLDialect(MySQL)
	if !strings.Contains(rendered, "`User`") || !strings.Contains(rendered, "`Order`") || !strings.Contains(rendered, "`Mixed`.`Col`") {
		t.Fatalf("builder did not quote identifiers: %s", rendered)
	}
}

func TestOrderByOffsetGroupByValidation(t *testing.T) {
	sqlText, _ := Table("users").
		Select("status").
		GroupBy("status", "country").
		OrderBy("status", "asc").
		OrderBy("created_at", "DESC").
		Limit(5).
		Offset(2).
		ToSQL()
	want := "SELECT status FROM users GROUP BY status, country ORDER BY status ASC, created_at DESC LIMIT 5 OFFSET 2"
	if sqlText != want {
		t.Fatalf("SQL = %q, want %q", sqlText, want)
	}

	rejected := []*QueryBuilder{
		Table("users").GroupBy("id; DROP TABLE users"),
		Table("users").GroupBy(),
		Table("users").OrderBy("id; DROP TABLE users", "ASC"),
		Table("users").OrderBy("id", "ASC; DROP TABLE users"),
		Table("users").OrderBy("id", ""),
		Table("users").OrderBy("id", "SIDEWAYS"),
		Table("users").Offset(-1),
		Table("users").Limit(-1),
		Table("users").Select(),
	}
	for i, q := range rejected {
		if q.Err() == nil {
			t.Errorf("case %d: expected validation error", i)
			continue
		}
		if sqlText, args := q.ToSQL(); sqlText != "" || args != nil {
			t.Errorf("case %d: rejected query produced SQL %q args %#v", i, sqlText, args)
		}
	}
}

func TestDialectParseAndReturningGate(t *testing.T) {
	parseCases := map[string]Dialect{
		"":           Postgres,
		"postgres":   Postgres,
		"postgresql": Postgres,
		"pgx":        Postgres,
		"sqlite":     SQLite,
		"sqlite3":    SQLite,
		"mysql":      MySQL,
		"mariadb":    MariaDB,
	}
	for name, want := range parseCases {
		got, err := ParseDialect(name)
		if err != nil || got != want {
			t.Errorf("ParseDialect(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := ParseDialect("oracle"); err == nil {
		t.Fatal("expected unsupported dialect error")
	}

	returning := map[Dialect]bool{
		Postgres: true,
		SQLite:   true,
		MySQL:    false,
		MariaDB:  false,
	}
	for dialect, want := range returning {
		if got := dialect.SupportsReturning(); got != want {
			t.Errorf("%s.SupportsReturning() = %v, want %v", dialect, got, want)
		}
	}
	clause, err := Postgres.ReturningClause("id", "email")
	if err != nil || clause != ` RETURNING "id", "email"` {
		t.Fatalf("Postgres ReturningClause = %q, %v", clause, err)
	}
	if _, err := MySQL.ReturningClause("id"); err == nil {
		t.Fatal("MySQL must reject RETURNING")
	}
	if _, err := Postgres.ReturningClause("id; DROP TABLE users"); err == nil {
		t.Fatal("ReturningClause must reject invalid identifiers")
	}

	defaultDriver := NewSQLDriver(nil)
	if defaultDriver.Dialect != Postgres || !defaultDriver.SupportsReturning() {
		t.Fatalf("default driver dialect = %q, returning=%v", defaultDriver.Dialect, defaultDriver.SupportsReturning())
	}
	if _, err := defaultDriver.Query(Table("users")); err == nil {
		t.Fatal("querying with a nil *sql.DB must return an error, not panic")
	}
	typedDriver, err := NewSQLDriverWithDialect(nil, SQLite)
	if err != nil || typedDriver.Dialect != SQLite {
		t.Fatalf("NewSQLDriverWithDialect = %+v, %v", typedDriver, err)
	}
	if _, err := NewSQLDriverWithDialect(nil, "oracle"); err == nil {
		t.Fatal("NewSQLDriverWithDialect must reject an unsupported dialect")
	}
	mysqlDriver := NewSQLDriver(nil, "mysql")
	if mysqlDriver.Dialect != MySQL || mysqlDriver.SupportsReturning() {
		t.Fatalf("mysql driver dialect = %q, returning=%v", mysqlDriver.Dialect, mysqlDriver.SupportsReturning())
	}
	if _, err := OpenSQLDriver("sqlite", ":memory:", "oracle"); err == nil {
		t.Fatal("OpenSQLDriver must reject an unsupported dialect before opening")
	}
}

func TestRebindPlaceholdersForDialect(t *testing.T) {
	number := `SELECT * FROM t WHERE a = $1 AND b = $2`
	if got := rebind(number, Postgres); got != number {
		t.Fatalf("Postgres rebind changed SQL: %q", got)
	}
	for _, dialect := range []Dialect{SQLite, MySQL, MariaDB} {
		want := `SELECT * FROM t WHERE a = ? AND b = ?`
		if got := rebind(number, dialect); got != want {
			t.Errorf("%s rebind = %q, want %q", dialect, got, want)
		}
	}

	quoted := "SELECT '$1' AS s, \"$2\" AS d, `$3` AS b FROM t WHERE a = $1 -- $2\n AND b = $3 /* $4 */"
	got := rebind(quoted, SQLite)
	if strings.Count(got, "?") != 2 {
		t.Fatalf("placeholders inside literals/comments were rewritten: %q", got)
	}
	for _, literal := range []string{"'$1'", `"$2"`, "`$3`", "-- $2", "/* $4 */"} {
		if !strings.Contains(got, literal) {
			t.Errorf("literal %q was modified: %q", literal, got)
		}
	}

	reboundSQL, reboundArgs, err := rebindQuery(`SELECT * FROM t WHERE (a = $1 OR b = $1) AND c = $2`, []interface{}{"x", "y"}, SQLite)
	if err != nil {
		t.Fatal(err)
	}
	if reboundSQL != `SELECT * FROM t WHERE (a = ? OR b = ?) AND c = ?` {
		t.Fatalf("rebound SQL = %q", reboundSQL)
	}
	if len(reboundArgs) != 3 || reboundArgs[0] != "x" || reboundArgs[1] != "x" || reboundArgs[2] != "y" {
		t.Fatalf("rebound args = %#v", reboundArgs)
	}
	if _, _, err := rebindQuery(`SELECT $2`, []interface{}{"only-one"}, SQLite); err == nil {
		t.Fatal("expected missing-argument error")
	}
}
