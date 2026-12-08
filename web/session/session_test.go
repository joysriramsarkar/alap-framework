package session

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"
)

var testBase = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func newTestStore(t *testing.T, cfg Config) (*Store, *time.Time) {
	t.Helper()
	now := testBase
	store := NewStore(cfg)
	store.now = func() time.Time { return now }
	return store, &now
}

func TestCreateGetSetDelete(t *testing.T) {
	store, _ := newTestStore(t, Config{TTL: time.Hour})
	id, err := store.Create()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if id == "" {
		t.Fatal("Create returned empty id")
	}

	snapshot, ok := store.Get(id)
	if !ok || snapshot == nil {
		t.Fatal("Get failed for a just-created session")
	}
	if snapshot.ID != id {
		t.Fatalf("snapshot ID=%q want=%q", snapshot.ID, id)
	}
	if snapshot.Values == nil {
		t.Fatal("snapshot Values is nil")
	}

	if err := store.Set(id, "user", "alice"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if err := store.Set(id, map[string]interface{}{"role": "admin", "count": 2}); err != nil {
		t.Fatalf("Set map form: %v", err)
	}
	if err := store.SetMany(id, map[string]interface{}{"active": true}); err != nil {
		t.Fatalf("SetMany: %v", err)
	}
	value, ok := store.GetValue(id, "user")
	if !ok || value != "alice" {
		t.Fatalf("GetValue user=%v ok=%v", value, ok)
	}

	snapshot, ok = store.Get(id)
	if !ok {
		t.Fatal("Get after Set failed")
	}
	if snapshot.Values["role"] != "admin" || snapshot.Values["count"] != 2 || snapshot.Values["active"] != true {
		t.Fatalf("unexpected values: %#v", snapshot.Values)
	}
	values, ok := store.Values(id)
	if !ok || values["user"] != "alice" {
		t.Fatalf("Values returned %#v ok=%v", values, ok)
	}
	if err := store.Set(id, 42); !errors.Is(err, ErrInvalidArguments) {
		t.Fatalf("unsupported Set args error=%v", err)
	}
	if err := store.Set(id); !errors.Is(err, ErrInvalidArguments) {
		t.Fatalf("empty Set args error=%v", err)
	}

	if !store.Delete(id) {
		t.Fatal("Delete reported missing session")
	}
	if _, ok := store.Get(id); ok {
		t.Fatal("session remained after Delete")
	}
	if store.Delete(id) {
		t.Fatal("second Delete reported success")
	}
}

func TestSnapshotDoesNotMutateStore(t *testing.T) {
	store, _ := newTestStore(t, Config{TTL: time.Hour})
	id, _ := store.Create()
	if err := store.Set(id, "a", 1); err != nil {
		t.Fatal(err)
	}
	snapshot, ok := store.Get(id)
	if !ok {
		t.Fatal("Get failed")
	}
	snapshot.Values["a"] = 99
	snapshot.Values["b"] = 2

	value, ok := store.GetValue(id, "a")
	if !ok || value != 1 {
		t.Fatalf("store mutated through snapshot: value=%v ok=%v", value, ok)
	}
	if _, ok := store.GetValue(id, "b"); ok {
		t.Fatal("new snapshot key leaked into store")
	}
}

func TestAbsoluteExpiry(t *testing.T) {
	store, now := newTestStore(t, Config{TTL: 10 * time.Minute})
	id, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}

	*now = testBase.Add(9 * time.Minute)
	if _, ok := store.Get(id); !ok {
		t.Fatal("session expired too early")
	}

	*now = testBase.Add(10 * time.Minute)
	if _, ok := store.Get(id); ok {
		t.Fatal("session did not expire at TTL boundary")
	}
	if store.Count() != 0 {
		t.Fatalf("expired session still counted: %d", store.Count())
	}
}

func TestIdleTimeout(t *testing.T) {
	store, now := newTestStore(t, Config{TTL: time.Hour, IdleTimeout: 10 * time.Second})
	id, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}

	// Access before the idle deadline keeps the session alive and resets it.
	*now = testBase.Add(5 * time.Second)
	if _, ok := store.Get(id); !ok {
		t.Fatal("session expired before idle timeout")
	}

	*now = testBase.Add(16 * time.Second)
	if _, ok := store.Get(id); ok {
		t.Fatal("session did not expire after idle timeout")
	}
}

func TestIdleTimeoutDisabled(t *testing.T) {
	store, now := newTestStore(t, Config{TTL: time.Hour})
	id, _ := store.Create()
	*now = testBase.Add(50 * time.Minute)
	if _, ok := store.Get(id); !ok {
		t.Fatal("session expired although idle timeout is disabled")
	}
}

func TestSetOnExpiredSession(t *testing.T) {
	store, now := newTestStore(t, Config{TTL: time.Minute})
	id, _ := store.Create()
	*now = testBase.Add(2 * time.Minute)

	if err := store.Set(id, "k", "v"); !errors.Is(err, ErrExpired) {
		t.Fatalf("Set error=%v want ErrExpired", err)
	}
	if _, ok := store.Get(id); ok {
		t.Fatal("expired session still retrievable")
	}
	if store.Delete(id) {
		t.Fatal("Delete of expired session reported a live deletion")
	}
}

func TestRotate(t *testing.T) {
	store, now := newTestStore(t, Config{TTL: time.Hour})
	oldID, _ := store.Create()
	if err := store.Set(oldID, "user", "alice"); err != nil {
		t.Fatal(err)
	}
	original, _ := store.Get(oldID)

	*now = testBase.Add(time.Minute)
	newID, err := store.Rotate(oldID)
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if newID == oldID {
		t.Fatal("Rotate returned the same id")
	}
	if !validID(newID) {
		t.Fatalf("Rotate returned an invalid id %q", newID)
	}
	if _, ok := store.Get(oldID); ok {
		t.Fatal("old id still valid after Rotate")
	}
	rotated, ok := store.Get(newID)
	if !ok {
		t.Fatal("new id not valid after Rotate")
	}
	if rotated.Values["user"] != "alice" {
		t.Fatalf("session data lost on Rotate: %#v", rotated.Values)
	}
	if !rotated.ExpiresAt.Equal(original.ExpiresAt) {
		t.Fatalf("absolute expiry changed on Rotate: %v -> %v", original.ExpiresAt, rotated.ExpiresAt)
	}
	if !rotated.CreatedAt.Equal(original.CreatedAt) {
		t.Fatalf("creation time changed on Rotate")
	}
	if !rotated.LastSeen.Equal(*now) {
		t.Fatalf("idle timer not reset on Rotate: %v", rotated.LastSeen)
	}
	if store.Count() != 1 {
		t.Fatalf("Rotate changed session count: %d", store.Count())
	}
}

func TestRotateErrors(t *testing.T) {
	store, now := newTestStore(t, Config{TTL: time.Minute})
	if _, err := store.Rotate(""); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("Rotate empty error=%v", err)
	}
	if _, err := store.Rotate("short"); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("Rotate short error=%v", err)
	}

	id, _ := store.Create()
	*now = testBase.Add(2 * time.Minute)
	if _, err := store.Rotate(id); !errors.Is(err, ErrExpired) {
		t.Fatalf("Rotate expired error=%v want ErrExpired", err)
	}
	if _, err := store.Rotate(id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Rotate missing error=%v want ErrNotFound", err)
	}
}

func TestCleanupCountAndDestroyAll(t *testing.T) {
	store, now := newTestStore(t, Config{TTL: time.Minute})
	for i := 0; i < 3; i++ {
		if _, err := store.Create(); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Second)
	}
	if got := store.Count(); got != 3 {
		t.Fatalf("Count=%d want=3", got)
	}

	*now = testBase.Add(5 * time.Minute)
	if got := store.Cleanup(); got != 3 {
		t.Fatalf("Cleanup removed %d want=3", got)
	}
	if got := store.Count(); got != 0 {
		t.Fatalf("Count after cleanup=%d", got)
	}

	id, _ := store.Create()
	if _, ok := store.Get(id); !ok {
		t.Fatal("Get after cleanup failed")
	}
	store.DestroyAll()
	if store.Count() != 0 {
		t.Fatal("DestroyAll left sessions behind")
	}
}

func TestMaxSessionsEvictsLeastRecentlyUsed(t *testing.T) {
	store, now := newTestStore(t, Config{TTL: time.Hour, MaxSessions: 2})
	first, _ := store.Create()
	*now = testBase.Add(time.Second)
	second, _ := store.Create()
	*now = testBase.Add(2 * time.Second)
	third, _ := store.Create()

	if got := store.Count(); got != 2 {
		t.Fatalf("Count=%d want=2", got)
	}
	if _, ok := store.Get(first); ok {
		t.Fatal("least recently used session was not evicted")
	}
	if _, ok := store.Get(second); !ok {
		t.Fatal("second session was evicted")
	}
	if _, ok := store.Get(third); !ok {
		t.Fatal("third session was evicted")
	}
}

func TestCookieDefaultsAndOverrides(t *testing.T) {
	store := NewStore(Config{})
	id, _ := store.Create()
	cookie := store.Cookie(id)
	if cookie == nil {
		t.Fatal("Cookie returned nil")
	}
	if cookie.Name != DefaultCookieName {
		t.Fatalf("Name=%q want=%q", cookie.Name, DefaultCookieName)
	}
	if cookie.Value != id {
		t.Fatalf("Value=%q want=%q", cookie.Value, id)
	}
	if cookie.Path != "/" {
		t.Fatalf("Path=%q want=/", cookie.Path)
	}
	if !cookie.HttpOnly {
		t.Fatal("HttpOnly must default to true")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("SameSite=%v want Lax", cookie.SameSite)
	}
	if cookie.Secure {
		t.Fatal("Secure should default to false")
	}
	if cookie.MaxAge != int(defaultTTL/time.Second) {
		t.Fatalf("MaxAge=%d want=%d", cookie.MaxAge, int(defaultTTL/time.Second))
	}

	custom := NewStore(Config{
		CookieName: "sid",
		Path:       "/app",
		Domain:     "example.com",
		Secure:     true,
		SameSite:   http.SameSiteStrictMode,
		MaxAge:     2 * time.Hour,
	})
	got := custom.Cookie(id)
	if got.Name != "sid" || got.Path != "/app" || got.Domain != "example.com" {
		t.Fatalf("cookie scope mismatch: %#v", got)
	}
	if !got.Secure || !got.HttpOnly || got.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie security attributes mismatch: %#v", got)
	}
	if got.MaxAge != 7200 {
		t.Fatalf("MaxAge=%d want=7200", got.MaxAge)
	}

	negative := NewStore(Config{MaxAge: -time.Second})
	if got := negative.Cookie(id); got.MaxAge != 0 {
		t.Fatalf("negative MaxAge should omit Max-Age, got %d", got.MaxAge)
	}
	if store.Cookie("") != nil {
		t.Fatal("Cookie(\"\") must be nil")
	}
}

func TestInvalidIDsRejected(t *testing.T) {
	store, _ := newTestStore(t, Config{TTL: time.Hour})
	for _, id := range []string{"", "short", "not-base64-!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!"} {
		if _, ok := store.Get(id); ok {
			t.Errorf("Get(%q) succeeded", id)
		}
		if err := store.Set(id, "k", "v"); !errors.Is(err, ErrInvalidID) {
			t.Errorf("Set(%q) error=%v", id, err)
		}
		if err := store.SetMany(id, map[string]interface{}{"k": "v"}); !errors.Is(err, ErrInvalidID) {
			t.Errorf("SetMany(%q) error=%v", id, err)
		}
		if _, ok := store.GetValue(id, "k"); ok {
			t.Errorf("GetValue(%q) succeeded", id)
		}
		if store.Delete(id) {
			t.Errorf("Delete(%q) succeeded", id)
		}
		if _, err := store.Rotate(id); !errors.Is(err, ErrInvalidID) {
			t.Errorf("Rotate(%q) error=%v", id, err)
		}
	}

	id, _ := store.Create()
	if err := store.Set(id, "", "v"); !errors.Is(err, ErrEmptyKey) {
		t.Fatalf("empty key error=%v want ErrEmptyKey", err)
	}
	if err := store.Set("does-not-exist", "k", "v"); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("unknown id error=%v want ErrInvalidID (shape validation)", err)
	}
}

func TestSessionIDEntropyAndUniqueness(t *testing.T) {
	store, _ := newTestStore(t, Config{TTL: time.Hour, MaxSessions: -1})
	seen := make(map[string]bool, 500)
	for i := 0; i < 500; i++ {
		id, err := store.Create()
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if len(id) != 43 {
			t.Fatalf("id length=%d want=43", len(id))
		}
		raw, err := base64.RawURLEncoding.DecodeString(id)
		if err != nil || len(raw) != 32 {
			t.Fatalf("id %q does not encode 32 bytes: %v len=%d", id, err, len(raw))
		}
		if seen[id] {
			t.Fatalf("duplicate session id generated: %s", id)
		}
		seen[id] = true
	}
}

func TestIDsEqual(t *testing.T) {
	store, _ := newTestStore(t, Config{})
	id, _ := store.Create()
	if !IDsEqual(id, id) {
		t.Fatal("IDsEqual should match identical ids")
	}
	if IDsEqual(id, id+"x") {
		t.Fatal("IDsEqual matched different ids")
	}
	if IDsEqual("", "") {
		t.Fatal("IDsEqual matched empty ids")
	}
}

func TestStoresAreIndependent(t *testing.T) {
	first := NewStore(Config{TTL: time.Hour})
	second := NewStore(Config{TTL: time.Hour})
	id, _ := first.Create()
	if _, ok := second.Get(id); ok {
		t.Fatal("session leaked between stores")
	}
}

func TestConcurrentAccess(t *testing.T) {
	store := NewStore(Config{TTL: time.Hour, IdleTimeout: time.Minute, MaxSessions: 1000})
	id, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	const workers = 32
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				key := fmt.Sprintf("w%d-%d", worker, j)
				_ = store.Set(id, key, j)
				_, _ = store.GetValue(id, key)
				_, _ = store.Get(id)
				_ = store.Count()
			}
		}(i)
	}

	// Concurrent creates exercise eviction only when the cap is reached; this
	// store has room, but the map still needs safe writes.
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			newID, err := store.Create()
			if err != nil {
				t.Errorf("Create: %v", err)
				return
			}
			_, _ = store.Rotate(newID)
		}()
	}

	wg.Wait()

	if got := store.Count(); got <= 0 || got > 1000 {
		t.Fatalf("Count=%d out of expected range", got)
	}
}

func TestConcurrentRotateSameSession(t *testing.T) {
	store := NewStore(Config{TTL: time.Hour})
	id, _ := store.Create()
	if err := store.Set(id, "user", "alice"); err != nil {
		t.Fatal(err)
	}

	const workers = 16
	results := make(chan string, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			newID, err := store.Rotate(id)
			if err == nil {
				results <- newID
			}
		}()
	}
	wg.Wait()
	close(results)

	count := 0
	for newID := range results {
		count++
		if _, ok := store.Get(newID); !ok {
			t.Fatalf("rotated session %q missing", newID)
		}
	}
	if count != 1 {
		t.Fatalf("successful rotations=%d want=1", count)
	}
}
