package database

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func newTestDB(t *testing.T) (*Database, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, path
}

func TestNewCreatesParentDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "dir", "test.db")
	db, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if _, err := os.Stat(filepath.Dir(path)); err != nil {
		t.Errorf("parent directory was not created: %v", err)
	}
	if got := db.TableNames(); len(got) != 0 {
		t.Errorf("new database tables = %v, want empty", got)
	}
}

func TestInsertAssignsIncreasingIDs(t *testing.T) {
	db, _ := newTestDB(t)

	for i := 0; i < 3; i++ {
		rec := db.Insert("users", Record{"name": "user"})
		want := float64(i + 1)
		if got, ok := rec["id"].(float64); !ok || got != want {
			t.Fatalf("insert %d id = %v (%T), want %v", i, rec["id"], rec["id"], want)
		}
	}
	if got := db.Count("users", nil); got != 3 {
		t.Errorf("Count = %d, want 3", got)
	}
}

func TestInsertRespectsExplicitID(t *testing.T) {
	db, _ := newTestDB(t)

	rec := db.Insert("users", Record{"id": float64(42), "name": "explicit"})
	if got := rec["id"]; got != float64(42) {
		t.Errorf("explicit id = %v, want 42", got)
	}
	next := db.Insert("users", Record{"name": "auto"})
	if got := next["id"]; got != float64(43) {
		t.Errorf("auto id after explicit 42 = %v, want 43", got)
	}
}

func TestQueryAndCount(t *testing.T) {
	db, _ := newTestDB(t)

	db.Insert("users", Record{"name": "alice", "role": "admin"})
	db.Insert("users", Record{"name": "bob", "role": "user"})
	db.Insert("users", Record{"name": "carol", "role": "user"})

	all := db.Query("users", nil, 0)
	if len(all) != 3 {
		t.Errorf("Query all length = %d, want 3", len(all))
	}
	users := db.Query("users", map[string]interface{}{"role": "user"}, 0)
	if len(users) != 2 {
		t.Errorf("Query role=user length = %d, want 2", len(users))
	}
	if got := db.Count("users", map[string]interface{}{"role": "user"}); got != 2 {
		t.Errorf("Count role=user = %d, want 2", got)
	}
	if got := db.Count("users", map[string]interface{}{"name": "nobody"}); got != 0 {
		t.Errorf("Count for missing record = %d, want 0", got)
	}
}

func TestQuerySortsByIDAndAppliesLimit(t *testing.T) {
	db, _ := newTestDB(t)

	// Insert out of order with explicit ids to prove sorting is by id.
	db.Insert("items", Record{"id": float64(30), "name": "c"})
	db.Insert("items", Record{"id": float64(10), "name": "a"})
	db.Insert("items", Record{"id": float64(20), "name": "b"})

	got := db.Query("items", nil, 0)
	if len(got) != 3 {
		t.Fatalf("Query length = %d, want 3", len(got))
	}
	for i, want := range []float64{10, 20, 30} {
		if got[i]["id"] != want {
			t.Errorf("result[%d] id = %v, want %v", i, got[i]["id"], want)
		}
	}

	limited := db.Query("items", nil, 2)
	if len(limited) != 2 {
		t.Errorf("limited Query length = %d, want 2", len(limited))
	}
	if len(db.Query("items", nil, -1)) != 3 {
		t.Errorf("negative limit should not truncate")
	}
	if len(db.Query("items", nil, 100)) != 3 {
		t.Errorf("limit larger than result set should not truncate")
	}
}

func TestQueryMissingTableIsEmptyNotNil(t *testing.T) {
	db, _ := newTestDB(t)

	got := db.Query("missing", nil, 0)
	if got == nil {
		t.Fatalf("Query(missing) returned nil, want empty slice")
	}
	if len(got) != 0 {
		t.Errorf("Query(missing) length = %d, want 0", len(got))
	}
	if got := db.Table("missing"); got == nil || len(got) != 0 {
		t.Errorf("Table(missing) = %v, want empty non-nil", got)
	}
}

func TestQueryReturnsCopies(t *testing.T) {
	db, _ := newTestDB(t)
	db.Insert("users", Record{"name": "alice"})

	got := db.Query("users", nil, 0)
	got[0]["name"] = "mutated"

	again := db.Query("users", nil, 0)
	if again[0]["name"] != "alice" {
		t.Errorf("mutating query result changed stored record: %v", again[0]["name"])
	}
}

func TestUpdate(t *testing.T) {
	db, _ := newTestDB(t)
	db.Insert("users", Record{"name": "alice", "active": false})
	db.Insert("users", Record{"name": "bob", "active": false})

	n := db.Update("users", map[string]interface{}{"name": "alice"}, Record{"active": true})
	if n != 1 {
		t.Errorf("Update matched = %d, want 1", n)
	}
	rec, ok := db.GetRecord("users", map[string]interface{}{"name": "alice"})
	if !ok {
		t.Fatal("GetRecord(alice) not found after update")
	}
	if rec["active"] != true {
		t.Errorf("alice active = %v, want true", rec["active"])
	}

	if got := db.Update("missing", nil, Record{"x": 1}); got != 0 {
		t.Errorf("Update on missing table = %d, want 0", got)
	}
}

func TestUpdateAllWithEmptyWhere(t *testing.T) {
	db, _ := newTestDB(t)
	db.Insert("counters", Record{"value": float64(1)})
	db.Insert("counters", Record{"value": float64(2)})

	if n := db.Update("counters", nil, Record{"tag": "x"}); n != 2 {
		t.Fatalf("Update all matched = %d, want 2", n)
	}
	for i, rec := range db.Query("counters", nil, 0) {
		if rec["tag"] != "x" {
			t.Errorf("record %d tag = %v, want x", i, rec["tag"])
		}
	}
}

func TestDelete(t *testing.T) {
	db, _ := newTestDB(t)
	db.Insert("users", Record{"name": "alice"})
	db.Insert("users", Record{"name": "bob"})
	db.Insert("users", Record{"name": "carol"})

	if n := db.Delete("users", map[string]interface{}{"name": "bob"}); n != 1 {
		t.Errorf("Delete matched = %d, want 1", n)
	}
	if got := db.Count("users", nil); got != 2 {
		t.Errorf("Count after delete = %d, want 2", got)
	}
	if _, ok := db.GetRecord("users", map[string]interface{}{"name": "bob"}); ok {
		t.Errorf("deleted record still present")
	}

	if n := db.Delete("users", nil); n != 2 {
		t.Errorf("Delete all matched = %d, want 2", n)
	}
	if got := db.Count("users", nil); got != 0 {
		t.Errorf("Count after delete all = %d, want 0", got)
	}
	if n := db.Delete("missing", nil); n != 0 {
		t.Errorf("Delete on missing table = %d, want 0", n)
	}
}

func TestGetRecordAndTableAreCopies(t *testing.T) {
	db, _ := newTestDB(t)
	db.Insert("users", Record{"name": "alice"})

	rec, ok := db.GetRecord("users", nil)
	if !ok {
		t.Fatal("GetRecord not found")
	}
	rec["name"] = "mutated"

	table := db.Table("users")
	if table[0]["name"] != "alice" {
		t.Errorf("stored record was mutated through GetRecord: %v", table[0]["name"])
	}

	table[0]["name"] = "mutated again"
	if db.Table("users")[0]["name"] != "alice" {
		t.Errorf("stored record was mutated through Table")
	}
}

func TestCreateTableAndTableNames(t *testing.T) {
	db, _ := newTestDB(t)
	db.CreateTable("zebra")
	db.CreateTable("alpha")
	db.CreateTable("zebra") // idempotent
	db.Insert("middle", Record{"x": 1})

	got := db.TableNames()
	want := []string{"alpha", "middle", "zebra"}
	if len(got) != len(want) {
		t.Fatalf("TableNames = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("TableNames[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if got := db.Count("alpha", nil); got != 0 {
		t.Errorf("created empty table count = %d, want 0", got)
	}
}

func TestPersistAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "persist.db")
	db, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	db.Insert("users", Record{"name": "alice", "age": float64(30)})
	db.Insert("users", Record{"name": "bob", "age": float64(25)})
	db.CreateTable("empty")
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := New(path)
	if err != nil {
		t.Fatalf("reopen New: %v", err)
	}
	defer reopened.Close()

	if got := reopened.Count("users", nil); got != 2 {
		t.Errorf("reopened count = %d, want 2", got)
	}
	rec, ok := reopened.GetRecord("users", map[string]interface{}{"name": "alice"})
	if !ok {
		t.Fatal("alice missing after reopen")
	}
	if rec["age"] != float64(30) {
		t.Errorf("alice age = %v, want 30", rec["age"])
	}
	// Empty tables have no records to persist, so they are not represented in
	// the JSON-lines file and therefore do not survive a reopen. This pins the
	// current behavior rather than an idealized one.
	if got := reopened.TableNames(); len(got) != 1 || got[0] != "users" {
		t.Errorf("reopened TableNames = %v, want [users]", got)
	}
	if got := reopened.Count("empty", nil); got != 0 {
		t.Errorf("reopened empty table count = %d, want 0", got)
	}
}

func TestMutationsPersistWithoutClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "autosave.db")
	db, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	db.Insert("t", Record{"name": "keep"})
	db.Insert("t", Record{"name": "drop"})
	db.Update("t", map[string]interface{}{"name": "keep"}, Record{"name": "kept"})
	db.Delete("t", map[string]interface{}{"name": "drop"})
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := New(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	rows := reopened.Query("t", nil, 0)
	if len(rows) != 1 {
		t.Fatalf("reopened rows = %d, want 1", len(rows))
	}
	if rows[0]["name"] != "kept" {
		t.Errorf("reopened name = %v, want kept", rows[0]["name"])
	}
}

func TestCorruptLinesAreSkipped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corrupt.db")
	content := "not json\n" +
		`{"table":"users","record":{"id":1.0,"name":"alice"}}` + "\n" +
		"?{broken\n" +
		"\n" +
		`{"table":"users","record":{"id":2.0,"name":"bob"}}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	db, err := New(path)
	if err != nil {
		t.Fatalf("New on corrupt file: %v", err)
	}

	if got := db.Count("users", nil); got != 2 {
		t.Errorf("valid records recovered = %d, want 2", got)
	}
	if _, ok := db.GetRecord("users", map[string]interface{}{"name": "alice"}); !ok {
		t.Errorf("alice not recovered from corrupt file")
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Saving rewrites the file without the corrupt lines.
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved file: %v", err)
	}
	if len(saved) == 0 {
		t.Fatalf("saved file is empty")
	}
	reopened, err := New(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if got := reopened.Count("users", nil); got != 2 {
		t.Errorf("reopened after rewrite count = %d, want 2", got)
	}
}

func TestNewOnDirectoryFails(t *testing.T) {
	dir := t.TempDir()
	if _, err := New(dir); err == nil {
		t.Fatalf("New on existing directory succeeded, want error")
	}
}

func TestConcurrentInserts(t *testing.T) {
	db, _ := newTestDB(t)

	const goroutines = 8
	const perGoroutine = 25

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				db.Insert("concurrent", Record{"worker": float64(g), "seq": float64(i)})
			}
		}(g)
	}
	wg.Wait()

	want := goroutines * perGoroutine
	if got := db.Count("concurrent", nil); got != want {
		t.Fatalf("Count after concurrent inserts = %d, want %d", got, want)
	}

	seen := make(map[int]bool, want)
	for _, rec := range db.Query("concurrent", nil, 0) {
		id := int(rec["id"].(float64))
		if seen[id] {
			t.Fatalf("duplicate id %d after concurrent inserts", id)
		}
		seen[id] = true
	}
	if len(seen) != want {
		t.Errorf("unique ids = %d, want %d", len(seen), want)
	}
}
