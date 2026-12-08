package soak

import (
	"testing"
	"time"

	"github.com/joysriramsarkar/alap-framework/web/session"
)

func TestSoakSessionStoreLifecycle(t *testing.T) {
	store := session.NewStore(session.Config{TTL: time.Hour, MaxSessions: -1})

	id, err := store.Create()
	if err != nil {
		t.Fatalf("Create error = %v", err)
	}
	if _, ok := store.Get(id); !ok {
		t.Fatal("newly created session was not found")
	}
	if err := store.Set(id, "counter", 1); err != nil {
		t.Fatalf("Set error = %v", err)
	}
	if value, ok := store.GetValue(id, "counter"); !ok || value != 1 {
		t.Fatalf("GetValue = (%v, %v), want (1, true)", value, ok)
	}
	if !store.Delete(id) {
		t.Fatal("Delete reported a missing live session")
	}
	if _, ok := store.Get(id); ok {
		t.Fatal("deleted session was still readable")
	}
	if got := store.Count(); got != 0 {
		t.Fatalf("count = %d, want 0", got)
	}
}

// TestSoakSessionStoreEvictionAtCapacity asserts the hard cap invariant without
// depending on clock ordering: after many creates the store never exceeds
// MaxSessions and the newest session is always readable.
func TestSoakSessionStoreEvictionAtCapacity(t *testing.T) {
	const maxSessions = 8
	store := session.NewStore(session.Config{TTL: time.Hour, MaxSessions: maxSessions})

	var newest string
	for i := 0; i < maxSessions*4; i++ {
		id, err := store.Create()
		if err != nil {
			t.Fatalf("Create %d error = %v", i, err)
		}
		newest = id
		if got := store.Count(); got > maxSessions {
			t.Fatalf("create %d: count = %d, exceeds MaxSessions %d", i, got, maxSessions)
		}
	}
	if got := store.Count(); got != maxSessions {
		t.Fatalf("final count = %d, want %d", got, maxSessions)
	}
	if _, ok := store.Get(newest); !ok {
		t.Fatal("newest session was evicted instead of an older one")
	}
}

// BenchmarkSessionLifecycle measures the full create -> get -> set -> get ->
// delete cycle on an unbounded store so eviction does not distort the numbers.
func BenchmarkSessionLifecycle(b *testing.B) {
	store := session.NewStore(session.Config{TTL: time.Hour, MaxSessions: -1})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id, err := store.Create()
		if err != nil {
			b.Fatalf("Create error = %v", err)
		}
		if _, ok := store.Get(id); !ok {
			b.Fatal("created session missing")
		}
		if err := store.Set(id, "counter", i); err != nil {
			b.Fatalf("Set error = %v", err)
		}
		if _, ok := store.GetValue(id, "counter"); !ok {
			b.Fatal("stored value missing")
		}
		if !store.Delete(id) {
			b.Fatal("Delete reported a missing live session")
		}
	}
	b.StopTimer()
}

// BenchmarkSessionCreateEviction measures Create once the store is at its
// MaxSessions cap. Each call performs the lazy expiry sweep and the LRU scan in
// addition to generating a fresh 256-bit identifier.
func BenchmarkSessionCreateEviction(b *testing.B) {
	const maxSessions = 256
	store := session.NewStore(session.Config{TTL: time.Hour, MaxSessions: maxSessions})
	for i := 0; i < maxSessions; i++ {
		if _, err := store.Create(); err != nil {
			b.Fatalf("prefill Create %d error = %v", i, err)
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := store.Create(); err != nil {
			b.Fatalf("Create error = %v", err)
		}
	}
	b.StopTimer()

	if got := store.Count(); got != maxSessions {
		b.Fatalf("count after eviction = %d, want %d", got, maxSessions)
	}
}
