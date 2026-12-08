# Alap Framework — Data Layer

Alap provides four data facilities:

| Package | Purpose |
|---------|---------|
| `data/orm` | Prototype SQL query builder; in-memory prototype transaction boundary (no real DB driver in this package). |
| `data/db` | Canonical NilLang real `database/sql` pools: pure-Go SQLite + pgx/PostgreSQL, real transactions, retry. |
| `data/migration` | Versioned, ordered schema migrations. |
| `stdlib/database` | A lightweight in-process JSON-backed database. |

---

## Query builder (`data/orm`)

`Table(name)` starts a fluent builder. Values are parameterised (never string
interpolated). Table/column names and operators cannot be parameters, so
they are validated before interpolation: columns must match an identifier
pattern (`name` or `table.name`) and operators must be on an allowlist
(`=`, `!=`, `<>`, `<`, `<=`, `>`, `>=`, `LIKE`, `ILIKE`, `IN`, `IS`,
`IS NOT`). A rejected name/operator is dropped and recorded in
`QueryBuilder.Err()`; `ToSQL()` then returns no SQL, so a rejected query
cannot be executed by accident through this builder.

```go
sql, params := orm.Table("orders").
    Select("id", "customer_id", "total", "status").
    Where("status", "=", "completed").
    Where("total", ">=", 500).
    Limit(20).
    ToSQL()
```

Generated shape:

```sql
SELECT id, customer_id, total, status FROM orders WHERE status = $1 AND total >= $2 LIMIT 20
```

| Method | Description |
|--------|-------------|
| `Table(name)` | Begin a query against a table. |
| `Select(cols...)` | Projection (defaults to `*`). |
| `Where(col, op, val)` | Add a predicate; `col`/`op` are validated (see above). |
| `GroupBy(cols...)` | Grouping columns; identifiers are validated. |
| `OrderBy(col, direction)` | `ASC`/`DESC` allowlist; identifiers are validated. |
| `Limit(n)` / `Offset(n)` | Row cap and offset; negative values are rejected. |
| `ToSQL()` | Historical Postgres-compatible `(sql, params)`; `("", nil)` if validation failed. |
| `ToSQLDialect(d)` | Dialect-aware SQL with safe identifier quoting. |
| `ToSQLDialectErr(d)` | Dialect-aware SQL plus validation/quoting error. |
| `Err()` | First validation error recorded while building, if any. |

> `Where` stores the operator and value; check `Err()` first. `ToSQL()` keeps
> the historical unquoted, `$n` form for compatibility. Use
> `ToSQLDialect`/`ToSQLDialectErr` for actual execution.

### Dialects

```go
q := orm.Table("orders").Select("id", "total").
    Where("status", "ILIKE", "comp%").
    OrderBy("total", "DESC").Limit(20).Offset(40)

sql, args, err := q.ToSQLDialectErr(orm.SQLite)
```

| Dialect | Placeholder | Identifier quote | `ILIKE` | `RETURNING` |
|---|---|---|---|---|
| `orm.Postgres` | `$1, $2, ...` | `"name"` | preserved | supported |
| `orm.SQLite` | `?` | `"name"` | translated to `LIKE` | supported |
| `orm.MySQL` / `orm.MariaDB` | `?` | `` `name` `` | translated to `LIKE` | conservatively rejected |

`ParseDialect` rejects unknown names rather than silently defaulting. Identifier
validation still runs before quoting. `ILIKE` → `LIKE` translation depends on
the database collation; it is not a guarantee of case-insensitive matching on
binary/case-sensitive collations.

### Real driver execution

```go
driver, err := orm.OpenSQLDriver("sqlite", "app.db", "sqlite")
// or: orm.OpenSQLDriver("pgx", dsn, "postgres")
if err != nil { return err }
defer driver.Close()

rows, err := driver.Query(orm.Table("orders").Where("status", "=", "paid"))
```

`SQLDriver` rebinds `$n` placeholders for SQLite/MySQL/MariaDB while keeping
Postgres `$n`. It validates and quotes through the selected dialect. Raw SQL
passed to `QueryRaw`/`Exec` is rebound; the rebinder is literal/comment-aware and
duplicates arguments for repeated placeholders. `Transaction` still hands the
callback a raw `*sql.Tx`, so SQL executed directly inside it is not rebound by
the driver.

---

## Transactions (`data/orm`)

```go
pool := orm.NewDBPool()
err := pool.Transaction(func(tx *orm.Tx) error {
    // perform work via tx
    return tx.Commit()
})
```

`DBPool.Transaction` serialises the callback under the pool mutex and marks
the `Tx` committed, or rolled back if the callback returns an error. This is
an **in-memory prototype only**: there is no database connection behind it,
so it provides no real atomicity, isolation, or rollback of actual work. Do
not rely on it for transactional guarantees.

---

## Real SQLite / PostgreSQL (`data/db`)

Canonical NilLang `RealDBPool` is re-exported as `db.Pool`; `RealTx` as
`db.Tx`. `db.OpenSQLite` uses canonical NilLang pure-Go SQLite; `db.OpenPostgres`
uses canonical pgx/stdlib. PostgreSQL DSN example:
`postgres://user:pass@host:5432/dbname?sslmode=disable`.

```go
pool, err := db.OpenSQLite("app.db")   // or db.OpenPostgres(dsn); ":memory:" for SQLite testing
if err != nil { return err }
defer db.Close(pool)

if _, err := pool.Exec(`CREATE TABLE IF NOT EXISTS users (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`); err != nil { return err }
if err := db.Transaction(pool, func(tx *db.Tx) error {
    _, err := tx.Exec(`INSERT INTO users (name) VALUES ($1)`, "NilLang")
    return err
}); err != nil { return err }

var name string
if err := pool.QueryRow(`SELECT name FROM users WHERE id = $1`, 1).Scan(&name); err != nil { return err }
```

`Ping`, `Close`, `Transaction`, `TransactionWithRetry`, `DriverType`,
`Query`, `QueryRow`, `Exec`, `BeginTx`, `RealGet`, `RealInsert`, `RealUpdate`
(where provided by canonical NilLang), and pool configuration on SQLite are
available through the embedded canonical API. Real atomicity, isolation,
connection pooling, parameter binding, rollback on error/panic are supplied by
`database/sql` + the driver. SQLite test coverage includes insertion,
transaction commit, transaction rollback; PostgreSQL requires a live server and
credentials for integration testing. `data/orm` query construction remains
independent; check driver-specific SQL (`ILIKE`, placeholders, `RETURNING`)
before sharing generated queries across drivers.

---

## Migrations (`data/migration`)

There are two layers:

1. The original in-memory `Runner` (ordered versions only; no database).
2. `SQLRunner`, a real `database/sql` runner with transactional bookkeeping.

```go
runner, err := migration.NewSQLRunner(db, migration.SQLite)
if err != nil { return err }
if err := runner.Register(migration.Migration{
    Version: 1,
    Name:    "create_users",
    UpSQL:   `CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`,
    DownSQL: `DROP TABLE users`,
}); err != nil { return err }

applied, err := runner.Migrate(ctx)
```

`SQLRunner` provides:

- migrations table (`schema_migrations` by default) with version, name,
  SHA-256 checksum, applied timestamp;
- version ordering, duplicate/registration validation, checksum-drift detection;
- one transaction per migration + bookkeeping row (rollback on failure);
- PostgreSQL advisory lock; SQLite/MySQL portable lock table with lease;
- `Migrate`, `Down`, `DownTo`, `Status`, `Validate`.

Migration SQL is one statement per migration for pgx extended protocol
compatibility. MySQL DDL implicitly commits, so DDL + bookkeeping is not truly
atomic there; the version is not recorded on failure, but partial DDL may remain.
PostgreSQL live execution is gated by `TEST_POSTGRES_DSN`; SQLite is tested
locally and concurrently. The legacy `NewRunner`/`Up` API remains available for
in-memory tests but provides no durability or locking.

---

## Embedded database (`stdlib/database`)

`stdlib/database` is a file-backed, in-process database useful for examples,
tests, and small tools. It stores tables as records and persists to a JSON file.

```go
db, err := database.New("pos.db")
if err != nil { /* ... */ }
defer db.Close()

db.CreateTable("orders")
db.Insert("orders", database.Record{"id": 1, "total": 99})

rows := db.Query("orders", map[string]interface{}{"total": 99}, 10)
count := db.Count("orders", nil)

db.Update("orders", map[string]interface{}{"id": 1}, database.Record{"total": 120})
db.Delete("orders", map[string]interface{}{"id": 1})

names := db.TableNames()
```

| Method | Description |
|--------|-------------|
| `New(path)` | Open/create a database file. |
| `CreateTable(name)` | Create a table. |
| `Insert(table, rec)` | Insert a record. |
| `Update(table, where, updates)` | Update matching records; returns count. |
| `Delete(table, where)` | Delete matching records; returns count. |
| `Query(table, where, limit)` | Select matching records. |
| `Count(table, where)` | Count matching records. |
| `GetRecord(table, where)` | Fetch one record. |
| `TableNames()` / `Table(name)` | Introspect tables. |
| `Close()` | Persist and close. |

---

## Files (`stdlib/fs`)

```go
_ = fs.WriteTextFile("notes.txt", "hello")
content, _ := fs.ReadTextFile("notes.txt")
_ = fs.AppendTextFile("notes.txt", "\nmore")
exists := fs.Exists("notes.txt")
entries, _ := fs.ReadDir(".")
```

Available: `ReadTextFile`, `WriteTextFile`, `AppendTextFile`, `Exists`,
`Remove`, `RemoveAll`, `Mkdir`, `ReadDir`.

---

## HTTP client (`stdlib/net`)

```go
body, _ := net.Get("https://example.com")
_ = net.Post(url, "application/json", `{"ok":true}`)
resp, _ := net.Fetch("GET", url, map[string]string{"Accept": "application/json"}, "")
// resp has Body / status fields
```

---

## Status

The `data/orm` query builder plus `SQLDriver` are tested against real SQLite
locally; PostgreSQL and MySQL/MariaDB live tests are separate CI workflows
(`postgres.yml`, `mysql.yml`). `data/db` uses canonical NilLang SQLite/PostgreSQL
pools and transactions. `data/migration.SQLRunner` adds transactional
bookkeeping, checksum drift detection and concurrency locks; MySQL DDL atomicity
is limited by the server. The embedded `stdlib/database` and the legacy
in-memory `Runner` remain lightweight prototypes. Full schema introspection,
an exhaustive semver-style database migration planner, and production capacity
validation are still pending. See [`ROADMAP.md`](./ROADMAP.md).
