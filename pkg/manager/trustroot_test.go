package manager

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func trustTestKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return publicKey, privateKey
}

func trustTestRoot(t *testing.T, id string, publicKey ed25519.PublicKey, from, until time.Time) *TrustRoot {
	t.Helper()
	return &TrustRoot{
		FormatVersion: 1,
		GeneratedAt:   from.UTC(),
		Keys: []TrustedKey{{
			ID:         id,
			PublicKey:  base64.StdEncoding.EncodeToString(publicKey),
			ValidFrom:  from.UTC(),
			ValidUntil: until.UTC(),
		}},
	}
}

func trustStoreWith(t *testing.T, id string, publicKey ed25519.PublicKey) *TrustStore {
	t.Helper()
	store := NewTrustStore()
	if err := store.AddKey(id, publicKey); err != nil {
		t.Fatalf("AddKey: %v", err)
	}
	return store
}

func TestTrustRootCanonicalBytesDeterministic(t *testing.T) {
	pubA, _ := trustTestKey(t)
	pubB, _ := trustTestKey(t)
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	until := from.Add(24 * time.Hour)

	first := &TrustRoot{
		FormatVersion: 1,
		GeneratedAt:   from,
		Keys: []TrustedKey{
			{ID: "b-key", PublicKey: base64.StdEncoding.EncodeToString(pubB), ValidFrom: from, ValidUntil: until},
			{ID: "a-key", PublicKey: base64.StdEncoding.EncodeToString(pubA), ValidFrom: from, ValidUntil: until},
		},
	}
	second := &TrustRoot{
		FormatVersion: 1,
		GeneratedAt:   from.In(time.FixedZone("elsewhere", 3600)),
		Keys: []TrustedKey{
			{ID: "a-key", PublicKey: base64.StdEncoding.EncodeToString(pubA), ValidFrom: from.In(time.FixedZone("x", -7200)), ValidUntil: until},
			{ID: "b-key", PublicKey: base64.StdEncoding.EncodeToString(pubB), ValidFrom: from, ValidUntil: until},
		},
	}

	firstBytes, err := first.CanonicalBytes()
	if err != nil {
		t.Fatalf("CanonicalBytes first: %v", err)
	}
	secondBytes, err := second.CanonicalBytes()
	if err != nil {
		t.Fatalf("CanonicalBytes second: %v", err)
	}
	if !bytes.Equal(firstBytes, secondBytes) {
		t.Fatalf("canonical bytes are not deterministic:\n%s\n%s", firstBytes, secondBytes)
	}
	if bytes.Contains(firstBytes, []byte("ignored")) || bytes.Contains(firstBytes, []byte(`"signatures"`)) {
		t.Fatalf("canonical bytes must exclude signatures: %s", firstBytes)
	}
	decoded := map[string]any{}
	if err := json.Unmarshal(firstBytes, &decoded); err != nil {
		t.Fatalf("canonical bytes are not JSON: %v", err)
	}
}

func TestTrustRootValidateFailClosed(t *testing.T) {
	pub, _ := trustTestKey(t)
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	until := from.Add(24 * time.Hour)
	encoded := base64.StdEncoding.EncodeToString(pub)

	valid := trustTestRoot(t, "key-a", pub, from, until)
	if err := valid.Validate(time.Time{}); err != nil {
		t.Fatalf("valid root rejected: %v", err)
	}
	valid.FormatVersion = 0
	if err := valid.Validate(time.Time{}); err != nil {
		t.Fatalf("formatVersion 0 should default to 1: %v", err)
	}

	cases := []struct {
		name string
		root *TrustRoot
		now  time.Time
		want error
	}{
		{
			name: "nil",
			root: nil,
			want: ErrInvalidTrustRoot,
		},
		{
			name: "unsupported format",
			root: &TrustRoot{FormatVersion: 2, Keys: valid.Keys},
			want: ErrInvalidTrustRoot,
		},
		{
			name: "no keys",
			root: &TrustRoot{FormatVersion: 1},
			want: ErrInvalidTrustRoot,
		},
		{
			name: "duplicate id",
			root: &TrustRoot{FormatVersion: 1, Keys: []TrustedKey{
				{ID: "key-a", PublicKey: encoded, ValidFrom: from, ValidUntil: until},
				{ID: "key-a", PublicKey: encoded, ValidFrom: from, ValidUntil: until},
			}},
			want: ErrInvalidTrustRoot,
		},
		{
			name: "bad key id",
			root: &TrustRoot{FormatVersion: 1, Keys: []TrustedKey{
				{ID: "bad id", PublicKey: encoded, ValidFrom: from, ValidUntil: until},
			}},
			want: ErrInvalidTrustRoot,
		},
		{
			name: "bad base64",
			root: &TrustRoot{FormatVersion: 1, Keys: []TrustedKey{
				{ID: "key-a", PublicKey: "!!!", ValidFrom: from, ValidUntil: until},
			}},
			want: ErrInvalidTrustRoot,
		},
		{
			name: "short public key",
			root: &TrustRoot{FormatVersion: 1, Keys: []TrustedKey{
				{ID: "key-a", PublicKey: base64.StdEncoding.EncodeToString([]byte{1, 2, 3}), ValidFrom: from, ValidUntil: until},
			}},
			want: ErrInvalidTrustRoot,
		},
		{
			name: "missing window",
			root: &TrustRoot{FormatVersion: 1, Keys: []TrustedKey{
				{ID: "key-a", PublicKey: encoded, ValidUntil: until},
			}},
			want: ErrInvalidTrustRoot,
		},
		{
			name: "reversed window",
			root: &TrustRoot{FormatVersion: 1, Keys: []TrustedKey{
				{ID: "key-a", PublicKey: encoded, ValidFrom: until, ValidUntil: from},
			}},
			want: ErrInvalidTrustRoot,
		},
		{
			name: "only revoked",
			root: &TrustRoot{FormatVersion: 1, Keys: []TrustedKey{
				{ID: "key-a", PublicKey: encoded, ValidFrom: from, ValidUntil: until, Revoked: true},
			}},
			want: ErrNoUsableTrustKey,
		},
		{
			name: "expired at now",
			root: &TrustRoot{FormatVersion: 1, Keys: []TrustedKey{
				{ID: "key-a", PublicKey: encoded, ValidFrom: from, ValidUntil: from.Add(time.Hour)},
			}},
			now:  from.Add(2 * time.Hour),
			want: ErrNoUsableTrustKey,
		},
		{
			name: "not yet valid at now",
			root: &TrustRoot{FormatVersion: 1, Keys: []TrustedKey{
				{ID: "key-a", PublicKey: encoded, ValidFrom: from, ValidUntil: until},
			}},
			now:  from.Add(-time.Hour),
			want: ErrNoUsableTrustKey,
		},
		{
			name: "unknown signature key",
			root: &TrustRoot{FormatVersion: 1, Keys: valid.Keys, Signatures: []string{
				"missing:" + base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)),
			}},
			want: ErrInvalidTrustRoot,
		},
		{
			name: "duplicate signature",
			root: &TrustRoot{FormatVersion: 1, Keys: valid.Keys, Signatures: []string{
				"key-a:" + base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)),
				"key-a:" + base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)),
			}},
			want: ErrInvalidTrustRoot,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.root.Validate(tc.now)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Validate = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestSignAndVerifyTrustRoot(t *testing.T) {
	pub, priv := trustTestKey(t)
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	root := trustTestRoot(t, "root-key", pub, from, from.Add(24*time.Hour))

	signature, err := SignTrustRoot("root-key", priv, root)
	if err != nil {
		t.Fatalf("SignTrustRoot: %v", err)
	}
	root.Signatures = []string{signature}
	store := trustStoreWith(t, "root-key", pub)

	if err := VerifyTrustRoot(root, []string{"root-key"}, store, from.Add(time.Hour)); err != nil {
		t.Fatalf("VerifyTrustRoot: %v", err)
	}

	if err := VerifyTrustRoot(root, []string{"root-key"}, nil, from.Add(time.Hour)); !errors.Is(err, ErrNilTrustStore) {
		t.Fatalf("nil trust store error = %v, want ErrNilTrustStore", err)
	}
	if err := VerifyTrustRoot(root, nil, store, from.Add(time.Hour)); !errors.Is(err, ErrNoRequiredTrustSigners) {
		t.Fatalf("empty signer error = %v, want ErrNoRequiredTrustSigners", err)
	}
	if err := VerifyTrustRoot(root, []string{"other"}, store, from.Add(time.Hour)); !errors.Is(err, ErrTrustRootSigner) {
		t.Fatalf("unknown signer error = %v, want ErrTrustRootSigner", err)
	}
	if err := VerifyTrustRoot(root, []string{"root-key"}, NewTrustStore(), from.Add(time.Hour)); !errors.Is(err, ErrTrustRootSigner) {
		t.Fatalf("unpinned signer error = %v, want ErrTrustRootSigner", err)
	}
	if err := VerifyTrustRoot(root, []string{"root-key"}, store, from.Add(48*time.Hour)); !errors.Is(err, ErrNoUsableTrustKey) {
		t.Fatalf("expired root error = %v, want ErrNoUsableTrustKey", err)
	}

	// A different key under the same ID must not verify.
	wrongPublic, _ := trustTestKey(t)
	if err := VerifyTrustRoot(root, []string{"root-key"}, trustStoreWith(t, "root-key", wrongPublic), from.Add(time.Hour)); !errors.Is(err, ErrTrustRootSigner) {
		t.Fatalf("wrong pinned key error = %v, want ErrTrustRootSigner", err)
	}

	// Signing with a private key that does not match the embedded key fails.
	_, otherPrivate := trustTestKey(t)
	if _, err := SignTrustRoot("root-key", otherPrivate, root); !errors.Is(err, ErrInvalidPrivateKey) {
		t.Fatalf("mismatched private key error = %v, want ErrInvalidPrivateKey", err)
	}
}

func TestTrustRootRotationOverlapAndDualSignatures(t *testing.T) {
	oldPublic, oldPrivate := trustTestKey(t)
	newPublic, newPrivate := trustTestKey(t)
	now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	current := trustTestRoot(t, "old-key", oldPublic, now.Add(-24*time.Hour), now.Add(365*24*time.Hour))

	rotated, err := RotateTrustRootWithWindow(current, "old-key", oldPrivate, "new-key", newPrivate,
		now, 7*24*time.Hour, 90*24*time.Hour)
	if err != nil {
		t.Fatalf("RotateTrustRootWithWindow: %v", err)
	}
	if len(rotated.Keys) != 2 {
		t.Fatalf("rotated keys = %d, want 2", len(rotated.Keys))
	}
	if len(rotated.Signatures) != 2 {
		t.Fatalf("rotated signatures = %d, want 2", len(rotated.Signatures))
	}

	oldKey := findTrustKey(rotated, "old-key")
	newKey := findTrustKey(rotated, "new-key")
	if !oldKey.ValidUntil.Equal(now.Add(7 * 24 * time.Hour)) {
		t.Errorf("old key valid until %s, want overlap end %s", oldKey.ValidUntil, now.Add(7*24*time.Hour))
	}
	if !newKey.ValidFrom.Equal(now) || !newKey.ValidUntil.Equal(now.Add(90*24*time.Hour)) {
		t.Errorf("new key window = %s..%s", newKey.ValidFrom, newKey.ValidUntil)
	}
	if got := rotated.UsableKeyIDs(now.Add(24 * time.Hour)); len(got) != 2 {
		t.Errorf("usable during overlap = %v, want both keys", got)
	}
	if got := rotated.UsableKeyIDs(now.Add(8 * 24 * time.Hour)); len(got) != 1 || got[0] != "new-key" {
		t.Errorf("usable after overlap = %v, want new-key", got)
	}

	both := NewTrustStore()
	if err := both.AddKey("old-key", oldPublic); err != nil {
		t.Fatal(err)
	}
	if err := both.AddKey("new-key", newPublic); err != nil {
		t.Fatal(err)
	}
	if err := VerifyTrustRoot(rotated, []string{"old-key", "new-key"}, both, now.Add(time.Hour)); err != nil {
		t.Fatalf("dual-signed rotation: %v", err)
	}

	// After the overlap only the new key can authorize new trust, even though
	// the old signature is still present.
	if err := VerifyTrustRoot(rotated, []string{"new-key"}, both, now.Add(8*24*time.Hour)); err != nil {
		t.Fatalf("new-key verification after overlap: %v", err)
	}
	if err := VerifyTrustRoot(rotated, []string{"old-key"}, both, now.Add(8*24*time.Hour)); !errors.Is(err, ErrTrustRootSigner) {
		t.Fatalf("expired old signer error = %v, want ErrTrustRootSigner", err)
	}

	// The pre-rotation pinned store can still verify the rotation explicitly
	// with the old key.
	oldOnly := trustStoreWith(t, "old-key", oldPublic)
	if err := VerifyTrustRoot(rotated, []string{"old-key"}, oldOnly, now.Add(time.Hour)); err != nil {
		t.Fatalf("old-only pinned verification: %v", err)
	}

	store, err := TrustStoreFromRoot(rotated, now.Add(24*time.Hour))
	if err != nil {
		t.Fatalf("TrustStoreFromRoot: %v", err)
	}
	if got := store.KeyIDs(); len(got) != 2 {
		t.Errorf("store IDs during overlap = %v, want both", got)
	}
	storeAfter, err := TrustStoreFromRoot(rotated, now.Add(8*24*time.Hour))
	if err != nil {
		t.Fatalf("TrustStoreFromRoot after overlap: %v", err)
	}
	if got := storeAfter.KeyIDs(); len(got) != 1 || got[0] != "new-key" {
		t.Errorf("store IDs after overlap = %v, want new-key", got)
	}
}

func TestRotateTrustRootRejections(t *testing.T) {
	oldPublic, oldPrivate := trustTestKey(t)
	newPublic, newPrivate := trustTestKey(t)
	otherPublic, otherPrivate := trustTestKey(t)
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	current := trustTestRoot(t, "old-key", oldPublic, now.Add(-time.Hour), now.Add(time.Hour))

	if _, err := RotateTrustRootWithWindow(current, "old-key", oldPrivate, "old-key", newPrivate, now, time.Hour, time.Hour); !errors.Is(err, ErrDuplicateSigningKey) {
		t.Fatalf("duplicate ID error = %v, want ErrDuplicateSigningKey", err)
	}
	if _, err := RotateTrustRootWithWindow(current, "missing", oldPrivate, "new-key", newPrivate, now, time.Hour, time.Hour); !errors.Is(err, ErrTrustRootSigner) {
		t.Fatalf("missing old key error = %v, want ErrTrustRootSigner", err)
	}
	if _, err := RotateTrustRootWithWindow(current, "old-key", otherPrivate, "new-key", newPrivate, now, time.Hour, time.Hour); !errors.Is(err, ErrInvalidPrivateKey) {
		t.Fatalf("wrong old key error = %v, want ErrInvalidPrivateKey", err)
	}
	if _, err := RotateTrustRootWithWindow(current, "old-key", oldPrivate, "new-key", oldPrivate, now, time.Hour, time.Hour); !errors.Is(err, ErrInvalidTrustRoot) {
		t.Fatalf("same key material error = %v, want ErrInvalidTrustRoot", err)
	}
	if _, err := RotateTrustRootWithWindow(current, "old-key", oldPrivate, "new-key", newPrivate, now, 0, time.Hour); !errors.Is(err, ErrInvalidTrustRoot) {
		t.Fatalf("zero overlap error = %v, want ErrInvalidTrustRoot", err)
	}
	if _, err := RotateTrustRootWithWindow(current, "old-key", oldPrivate, "new-key", newPrivate, now, time.Hour, 0); !errors.Is(err, ErrInvalidTrustRoot) {
		t.Fatalf("zero validity error = %v, want ErrInvalidTrustRoot", err)
	}
	if _, err := RotateTrustRootWithWindow(current, "old-key", oldPrivate, "new-key", newPrivate, now.Add(2*time.Hour), time.Hour, time.Hour); !errors.Is(err, ErrTrustKeyUnusable) {
		t.Fatalf("expired old key error = %v, want ErrTrustKeyUnusable", err)
	}

	revoked := trustTestRoot(t, "old-key", oldPublic, now.Add(-time.Hour), now.Add(time.Hour))
	revoked.Keys[0].Revoked = true
	revoked.Keys = append(revoked.Keys, TrustedKey{
		ID:         "other",
		PublicKey:  base64.StdEncoding.EncodeToString(otherPublic),
		ValidFrom:  now.Add(-time.Hour),
		ValidUntil: now.Add(time.Hour),
	})
	if _, err := RotateTrustRootWithWindow(revoked, "old-key", oldPrivate, "new-key", newPrivate, now, time.Hour, time.Hour); !errors.Is(err, ErrTrustKeyUnusable) {
		t.Fatalf("revoked old key error = %v, want ErrTrustKeyUnusable", err)
	}

	// A private key with an existing public key under another ID is refused.
	twoKey := trustTestRoot(t, "old-key", oldPublic, now.Add(-time.Hour), now.Add(time.Hour))
	twoKey.Keys = append(twoKey.Keys, TrustedKey{
		ID:         "existing",
		PublicKey:  base64.StdEncoding.EncodeToString(newPublic),
		ValidFrom:  now.Add(-time.Hour),
		ValidUntil: now.Add(time.Hour),
	})
	if _, err := RotateTrustRootWithWindow(twoKey, "old-key", oldPrivate, "new-key", newPrivate, now, time.Hour, time.Hour); !errors.Is(err, ErrInvalidTrustRoot) {
		t.Fatalf("duplicate key material error = %v, want ErrInvalidTrustRoot", err)
	}
}

func TestTrustRootFileRoundTripAndLimits(t *testing.T) {
	pub, priv := trustTestKey(t)
	now := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	root := trustTestRoot(t, "file-key", pub, now, now.Add(24*time.Hour))
	signature, err := SignTrustRoot("file-key", priv, root)
	if err != nil {
		t.Fatalf("SignTrustRoot: %v", err)
	}
	root.Signatures = []string{signature}

	dir := t.TempDir()
	path := filepath.Join(dir, "trust.json")
	if err := WriteTrustRootFile(path, root); err != nil {
		t.Fatalf("WriteTrustRootFile: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("%s is not a regular file", path)
	}

	loaded, err := LoadTrustRootFile(path)
	if err != nil {
		t.Fatalf("LoadTrustRootFile: %v", err)
	}
	if loaded.FormatVersion != 1 || len(loaded.Keys) != 1 || len(loaded.Signatures) != 1 {
		t.Fatalf("round-tripped root = %#v", loaded)
	}
	originalCanonical, _ := root.CanonicalBytes()
	loadedCanonical, _ := loaded.CanonicalBytes()
	if !bytes.Equal(originalCanonical, loadedCanonical) {
		t.Fatalf("canonical bytes changed across file round trip")
	}

	store := trustStoreWith(t, "file-key", pub)
	if err := VerifyTrustRootFile(path, []string{"file-key"}, store, now.Add(time.Hour)); err != nil {
		t.Fatalf("VerifyTrustRootFile: %v", err)
	}

	// Trailing JSON and malformed documents fail closed.
	trailing := filepath.Join(dir, "trailing.json")
	if err := os.WriteFile(trailing, append(append([]byte(nil), mustReadFile(t, path)...), []byte("\n{}\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTrustRootFile(trailing); !errors.Is(err, ErrInvalidTrustRoot) {
		t.Fatalf("trailing JSON error = %v, want ErrInvalidTrustRoot", err)
	}

	tooLarge := filepath.Join(dir, "large.json")
	if err := os.WriteFile(tooLarge, bytes.Repeat([]byte("x"), int(DefaultMaxTrustRootSize)+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTrustRootFile(tooLarge); !errors.Is(err, ErrTrustRootTooLarge) {
		t.Fatalf("oversized root error = %v, want ErrTrustRootTooLarge", err)
	}
	if _, err := LoadTrustRootFile(dir); err == nil {
		t.Fatal("directory trust root must fail")
	}
	if _, err := LoadTrustRootFile(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing trust root must fail")
	}

	if err := WriteTrustRootFile("", root); !errors.Is(err, ErrInvalidTrustRoot) {
		t.Fatalf("empty write path error = %v, want ErrInvalidTrustRoot", err)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestTrustStoreFromRootFiltersExpiredAndRevoked(t *testing.T) {
	firstPublic, firstPrivate := trustTestKey(t)
	secondPublic, _ := trustTestKey(t)
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)

	root := trustTestRoot(t, "first", firstPublic, now.Add(-time.Hour), now.Add(time.Hour))
	root.Keys = append(root.Keys, TrustedKey{
		ID:         "expired",
		PublicKey:  base64.StdEncoding.EncodeToString(secondPublic),
		ValidFrom:  now.Add(-2 * time.Hour),
		ValidUntil: now.Add(-time.Hour),
	})
	revokedPublic, _ := trustTestKey(t)
	root.Keys = append(root.Keys, TrustedKey{
		ID:         "revoked",
		PublicKey:  base64.StdEncoding.EncodeToString(revokedPublic),
		ValidFrom:  now.Add(-time.Hour),
		ValidUntil: now.Add(time.Hour),
		Revoked:    true,
	})
	signature, err := SignTrustRoot("first", firstPrivate, root)
	if err != nil {
		t.Fatalf("SignTrustRoot: %v", err)
	}
	root.Signatures = []string{signature}

	store, err := TrustStoreFromRoot(root, now)
	if err != nil {
		t.Fatalf("TrustStoreFromRoot: %v", err)
	}
	if got := store.KeyIDs(); len(got) != 1 || got[0] != "first" {
		t.Fatalf("store IDs = %v, want [first]", got)
	}
	if store.HasKey("expired") || store.HasKey("revoked") {
		t.Fatal("expired or revoked key leaked into the trust store")
	}

	if _, err := TrustStoreFromRoot(root, now.Add(2*time.Hour)); !errors.Is(err, ErrNoUsableTrustKey) {
		t.Fatalf("no-usable-key error = %v, want ErrNoUsableTrustKey", err)
	}
	if _, err := TrustStoreFromRoot(nil, now); !errors.Is(err, ErrInvalidTrustRoot) {
		t.Fatalf("nil root error = %v, want ErrInvalidTrustRoot", err)
	}
}

func TestRotateTrustRootDefaultWindow(t *testing.T) {
	oldPublic, oldPrivate := trustTestKey(t)
	_, newPrivate := trustTestKey(t)
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	current := trustTestRoot(t, "old", oldPublic, now.Add(-time.Hour), now.Add(365*24*time.Hour))

	rotated, err := RotateTrustRoot(current, "old", oldPrivate, "new", newPrivate, now)
	if err != nil {
		t.Fatalf("RotateTrustRoot: %v", err)
	}
	oldKey := findTrustKey(rotated, "old")
	if !oldKey.ValidUntil.Equal(now.Add(DefaultTrustRootOverlap)) {
		t.Errorf("default overlap end = %s", oldKey.ValidUntil)
	}
	newKey := findTrustKey(rotated, "new")
	if !newKey.ValidUntil.Equal(now.Add(DefaultTrustRootKeyValidity)) {
		t.Errorf("default validity end = %s", newKey.ValidUntil)
	}
}

func TestTrustRootSignaturesAreSortedAndStable(t *testing.T) {
	firstPublic, firstPrivate := trustTestKey(t)
	secondPublic, secondPrivate := trustTestKey(t)
	now := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	root := trustTestRoot(t, "a-key", firstPublic, now, now.Add(time.Hour))
	root.Keys = append(root.Keys, TrustedKey{
		ID:         "z-key",
		PublicKey:  base64.StdEncoding.EncodeToString(secondPublic),
		ValidFrom:  now,
		ValidUntil: now.Add(time.Hour),
	})
	first, err := SignTrustRoot("z-key", secondPrivate, root)
	if err != nil {
		t.Fatal(err)
	}
	second, err := SignTrustRoot("a-key", firstPrivate, root)
	if err != nil {
		t.Fatal(err)
	}
	root.Signatures = []string{first, second}
	normalized := normalizeTrustRoot(root)
	if len(normalized.Signatures) != 2 {
		t.Fatalf("signatures = %v", normalized.Signatures)
	}
	firstParsed, _ := ParseDetachedSignature(normalized.Signatures[0])
	secondParsed, _ := ParseDetachedSignature(normalized.Signatures[1])
	if !(firstParsed.KeyID == "a-key" && secondParsed.KeyID == "z-key") {
		t.Fatalf("signatures not sorted by key ID: %v", normalized.Signatures)
	}
	if !strings.Contains(string(mustJSON(t, normalized)), `"signatures"`) {
		t.Fatal("file representation should include signatures")
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
