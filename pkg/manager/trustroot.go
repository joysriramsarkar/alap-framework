package manager

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// DefaultTrustRootKeyValidity is the validity window assigned to a newly
	// introduced trust-root key.
	DefaultTrustRootKeyValidity = 365 * 24 * time.Hour

	// DefaultTrustRootOverlap is how long the outgoing key remains valid after
	// a rotation, so consumers can update their pinned store without a gap.
	DefaultTrustRootOverlap = 30 * 24 * time.Hour

	// DefaultMaxTrustRootSize bounds a trust-root document. Trust roots are
	// small key inventories, so one mebibyte is already generous.
	DefaultMaxTrustRootSize int64 = 1 << 20 // 1 MiB
)

var (
	// ErrInvalidTrustRoot is returned for malformed trust-root documents.
	ErrInvalidTrustRoot = errors.New("nilpm: invalid trust root")

	// ErrTrustRootTooLarge is returned when a trust root exceeds the size limit.
	ErrTrustRootTooLarge = errors.New("nilpm: trust root exceeds maximum size")

	// ErrTrustKeyUnusable is returned when a key exists but is expired, not yet
	// valid, or revoked. Such a key can never authorize a new rotation.
	ErrTrustKeyUnusable = errors.New("nilpm: trust root key is not usable")

	// ErrNoUsableTrustKey is returned when a trust root has no key that may be
	// used at the requested time.
	ErrNoUsableTrustKey = errors.New("nilpm: trust root has no usable key")

	// ErrTrustRootSigner is returned when a required signer is missing or its
	// signature is not valid.
	ErrTrustRootSigner = errors.New("nilpm: trust root signer not satisfied")

	// ErrNoRequiredTrustSigners is returned when verification is asked to
	// accept a trust root without naming at least one signer.
	ErrNoRequiredTrustSigners = errors.New("nilpm: no required trust root signers")
)

// TrustedKey is one Ed25519 public key in a trust root.
//
// PublicKey is standard base64 (padding is accepted, but CanonicalBytes always
// emits padded standard base64). ValidFrom/ValidUntil bound the interval in
// which the key may authorize new trust. ValidUntil is exclusive. Revoked keys
// remain in the document for audit history but are never usable.
type TrustedKey struct {
	ID         string    `json:"id"`
	PublicKey  string    `json:"publicKey"`
	ValidFrom  time.Time `json:"validFrom"`
	ValidUntil time.Time `json:"validUntil"`
	Revoked    bool      `json:"revoked,omitempty"`
}

// TrustRoot is a locally distributable set of trusted Ed25519 keys.
//
// Signatures are detached Ed25519 signatures in NilPM's existing
// "keyID:base64(signature)" wire format. They cover CanonicalBytes, which
// deliberately excludes the Signatures field so rotation documents can be
// signed by more than one key without recursion.
//
// A trust root is not fetched automatically and NilPM has no default public
// registry. A consumer must obtain the root, or a pinned fingerprint of a key,
// through an out-of-band channel they already trust.
type TrustRoot struct {
	FormatVersion int          `json:"formatVersion"`
	GeneratedAt   time.Time    `json:"generatedAt"`
	Keys          []TrustedKey `json:"keys"`
	Signatures    []string     `json:"signatures,omitempty"`
}

type canonicalTrustedKey struct {
	ID         string    `json:"id"`
	PublicKey  string    `json:"publicKey"`
	ValidFrom  time.Time `json:"validFrom"`
	ValidUntil time.Time `json:"validUntil"`
	Revoked    bool      `json:"revoked,omitempty"`
}

type canonicalTrustRoot struct {
	FormatVersion int                   `json:"formatVersion"`
	GeneratedAt   time.Time             `json:"generatedAt"`
	Keys          []canonicalTrustedKey `json:"keys"`
}

// CanonicalBytes returns the deterministic bytes that trust-root signatures
// cover. Keys are sorted by ID, timestamps are normalized to UTC, and the
// Signatures field is excluded.
func (r *TrustRoot) CanonicalBytes() ([]byte, error) {
	if err := r.Validate(time.Time{}); err != nil {
		return nil, err
	}

	keys := append([]TrustedKey(nil), r.Keys...)
	sort.Slice(keys, func(i, j int) bool { return keys[i].ID < keys[j].ID })

	canonical := canonicalTrustRoot{
		FormatVersion: r.FormatVersion,
		GeneratedAt:   r.GeneratedAt.UTC(),
		Keys:          make([]canonicalTrustedKey, 0, len(keys)),
	}
	for _, key := range keys {
		publicKey := key.PublicKey
		if decoded, err := decodeBase64(strings.TrimSpace(key.PublicKey)); err == nil {
			publicKey = base64.StdEncoding.EncodeToString(decoded)
		}
		canonical.Keys = append(canonical.Keys, canonicalTrustedKey{
			ID:         key.ID,
			PublicKey:  publicKey,
			ValidFrom:  key.ValidFrom.UTC(),
			ValidUntil: key.ValidUntil.UTC(),
			Revoked:    key.Revoked,
		})
	}
	return json.Marshal(canonical)
}

// Validate checks the structural invariants of a trust root and, when now is
// non-zero, requires at least one key that is usable at that instant.
//
// The FormatVersion is defaulted to 1, matching the index format. Every key ID
// must be unique and syntactically valid, every public key must decode to a
// 32-byte Ed25519 key, every validity window must be non-empty, and at least
// one key must be non-revoked. Revoked keys remain in the document but never
// count as usable. A required signature is validated here for syntax and key
// membership; cryptographic verification is performed by VerifyTrustRoot.
func (r *TrustRoot) Validate(now time.Time) error {
	if r == nil {
		return fmt.Errorf("%w: nil trust root", ErrInvalidTrustRoot)
	}
	if r.FormatVersion == 0 {
		r.FormatVersion = 1
	}
	if r.FormatVersion != 1 {
		return fmt.Errorf("%w: unsupported formatVersion %d", ErrInvalidTrustRoot, r.FormatVersion)
	}
	if len(r.Keys) == 0 {
		return fmt.Errorf("%w: no keys", ErrInvalidTrustRoot)
	}

	seenKeys := make(map[string]struct{}, len(r.Keys))
	keysByID := make(map[string]TrustedKey, len(r.Keys))
	usable := 0
	for i, key := range r.Keys {
		prefix := fmt.Sprintf("key %d", i)
		if strings.TrimSpace(key.ID) == "" {
			return fmt.Errorf("%w: %s: empty key ID", ErrInvalidTrustRoot, prefix)
		}
		if err := ValidateKeyID(key.ID); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrInvalidTrustRoot, prefix, err)
		}
		prefix = fmt.Sprintf("key %q", key.ID)
		if _, duplicate := seenKeys[key.ID]; duplicate {
			return fmt.Errorf("%w: %s: duplicate key ID", ErrInvalidTrustRoot, prefix)
		}
		seenKeys[key.ID] = struct{}{}
		keysByID[key.ID] = key

		decoded, err := decodeBase64(strings.TrimSpace(key.PublicKey))
		if err != nil {
			return fmt.Errorf("%w: %s: public key base64: %v", ErrInvalidTrustRoot, prefix, err)
		}
		if len(decoded) != ed25519.PublicKeySize {
			return fmt.Errorf("%w: %s: public key has %d bytes, want %d",
				ErrInvalidTrustRoot, prefix, len(decoded), ed25519.PublicKeySize)
		}

		if key.ValidFrom.IsZero() || key.ValidUntil.IsZero() {
			return fmt.Errorf("%w: %s: validFrom and validUntil are required", ErrInvalidTrustRoot, prefix)
		}
		if !key.ValidFrom.Before(key.ValidUntil) {
			return fmt.Errorf("%w: %s: validFrom must be before validUntil", ErrInvalidTrustRoot, prefix)
		}

		if !key.Revoked && (now.IsZero() || keyUsableAt(key, now)) {
			usable++
		}
	}

	if usable == 0 {
		return fmt.Errorf("%w: no usable key at %s", ErrNoUsableTrustKey, formatTrustTime(now))
	}

	seenSignatures := make(map[string]struct{}, len(r.Signatures))
	for i, raw := range r.Signatures {
		signature, err := ParseDetachedSignature(raw)
		if err != nil {
			return fmt.Errorf("%w: signature %d: %v", ErrInvalidTrustRoot, i, err)
		}
		if _, ok := keysByID[signature.KeyID]; !ok {
			return fmt.Errorf("%w: signature %d references unknown key %q",
				ErrInvalidTrustRoot, i, signature.KeyID)
		}
		if _, duplicate := seenSignatures[signature.KeyID]; duplicate {
			return fmt.Errorf("%w: duplicate signature for key %q", ErrInvalidTrustRoot, signature.KeyID)
		}
		seenSignatures[signature.KeyID] = struct{}{}
	}
	return nil
}

// UsableKeyIDs returns the IDs of keys that are non-revoked and inside their
// validity window at now, sorted lexicographically. When now is zero the
// result is the set of structurally usable (non-revoked) keys.
func (r *TrustRoot) UsableKeyIDs(now time.Time) []string {
	if r == nil {
		return nil
	}
	ids := make([]string, 0, len(r.Keys))
	for _, key := range r.Keys {
		if key.Revoked {
			continue
		}
		if !now.IsZero() && !keyUsableAt(key, now) {
			continue
		}
		ids = append(ids, key.ID)
	}
	sort.Strings(ids)
	return ids
}

func keyUsableAt(key TrustedKey, now time.Time) bool {
	if key.Revoked {
		return false
	}
	return !now.Before(key.ValidFrom) && now.Before(key.ValidUntil)
}

func formatTrustTime(value time.Time) string {
	if value.IsZero() {
		return "structural check"
	}
	return value.UTC().Format(time.RFC3339)
}

// SignTrustRoot signs the canonical bytes of root with keyID.
//
// The key must already be present and non-revoked in root, and privateKey must
// correspond to the embedded public key. The returned value uses NilPM's
// existing detached signature wire format over an unmodified signature scheme.
func SignTrustRoot(keyID string, privateKey ed25519.PrivateKey, root *TrustRoot) (string, error) {
	if err := ValidateKeyID(keyID); err != nil {
		return "", err
	}
	if len(privateKey) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("%w: got %d bytes, want %d",
			ErrInvalidPrivateKey, len(privateKey), ed25519.PrivateKeySize)
	}
	if root == nil {
		return "", fmt.Errorf("%w: nil trust root", ErrInvalidTrustRoot)
	}

	var embedded TrustedKey
	found := false
	for _, key := range root.Keys {
		if key.ID == keyID {
			embedded = key
			found = true
			break
		}
	}
	if !found {
		return "", fmt.Errorf("%w: signer %q is not a key in the trust root", ErrTrustRootSigner, keyID)
	}
	if embedded.Revoked {
		return "", fmt.Errorf("%w: signer %q is revoked", ErrTrustKeyUnusable, keyID)
	}
	decoded, err := decodeBase64(strings.TrimSpace(embedded.PublicKey))
	if err != nil {
		return "", fmt.Errorf("%w: signer %q: public key: %v", ErrInvalidTrustRoot, keyID, err)
	}
	publicKey, ok := privateKey.Public().(ed25519.PublicKey)
	if !ok || !bytes.Equal(publicKey, decoded) {
		return "", fmt.Errorf("%w: signer %q does not match the embedded public key",
			ErrInvalidPrivateKey, keyID)
	}

	data, err := root.CanonicalBytes()
	if err != nil {
		return "", err
	}
	return SignData(keyID, privateKey, data)
}

// VerifyTrustRoot verifies that every required signer both appears in root and
// produced a valid detached signature over root.CanonicalBytes using a key
// pinned in trust.
//
// Expired, not-yet-valid, and revoked root keys never satisfy a required
// signer. Extra signatures are allowed, so a rotation document can be signed by
// both the outgoing and incoming key while a consumer requires only the new key
// (or only the old key, before it has imported the new one).
//
// trust must be supplied out-of-band; this function never derives trust from
// the document being verified.
func VerifyTrustRoot(root *TrustRoot, requiredSignerIDs []string, trust *TrustStore, now time.Time) error {
	if root == nil {
		return fmt.Errorf("%w: nil trust root", ErrInvalidTrustRoot)
	}
	if trust == nil {
		return ErrNilTrustStore
	}
	if len(requiredSignerIDs) == 0 {
		return ErrNoRequiredTrustSigners
	}
	if now.IsZero() {
		now = time.Now()
	}
	if err := root.Validate(now); err != nil {
		return err
	}

	canonical, err := root.CanonicalBytes()
	if err != nil {
		return err
	}

	keys := make(map[string]TrustedKey, len(root.Keys))
	for _, key := range root.Keys {
		keys[key.ID] = key
	}
	signatures := make(map[string]DetachedSignature, len(root.Signatures))
	for _, raw := range root.Signatures {
		signature, err := ParseDetachedSignature(raw)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidTrustRoot, err)
		}
		signatures[signature.KeyID] = signature
	}

	seen := make(map[string]struct{}, len(requiredSignerIDs))
	for _, id := range requiredSignerIDs {
		if err := ValidateKeyID(id); err != nil {
			return err
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}

		key, ok := keys[id]
		if !ok {
			return fmt.Errorf("%w: required signer %q is not in the trust root", ErrTrustRootSigner, id)
		}
		if !keyUsableAt(key, now) {
			return fmt.Errorf("%w: required signer %q: %w", ErrTrustRootSigner, id, ErrTrustKeyUnusable)
		}
		signature, ok := signatures[id]
		if !ok {
			return fmt.Errorf("%w: required signer %q has no signature", ErrTrustRootSigner, id)
		}
		if err := trust.VerifySignature(id, canonical, signature.Signature); err != nil {
			return fmt.Errorf("%w: required signer %q: %v", ErrTrustRootSigner, id, err)
		}
	}
	return nil
}

// RotateTrustRoot adds newID to current, shortens oldID to a default overlap
// window, and signs the new document with both keys.
//
// The outgoing key must exist, be usable at now, and match oldKey. The incoming
// ID must be new (duplicate IDs and identical key material are rejected) and
// gets DefaultTrustRootKeyValidity. Use RotateTrustRootWithWindow to choose a
// different overlap or validity period.
func RotateTrustRoot(
	current *TrustRoot,
	oldID string,
	oldKey ed25519.PrivateKey,
	newID string,
	newKey ed25519.PrivateKey,
	now time.Time,
) (*TrustRoot, error) {
	return RotateTrustRootWithWindow(current, oldID, oldKey, newID, newKey, now,
		DefaultTrustRootOverlap, DefaultTrustRootKeyValidity)
}

// RotateTrustRootWithWindow is RotateTrustRoot with explicit overlap and
// incoming-key validity durations. Both durations must be positive. The old key
// is not extended: if its existing expiry is sooner than now+overlap, that
// earlier expiry is kept.
func RotateTrustRootWithWindow(
	current *TrustRoot,
	oldID string,
	oldKey ed25519.PrivateKey,
	newID string,
	newKey ed25519.PrivateKey,
	now time.Time,
	overlap time.Duration,
	validity time.Duration,
) (*TrustRoot, error) {
	if current == nil {
		return nil, fmt.Errorf("%w: nil trust root", ErrInvalidTrustRoot)
	}
	if now.IsZero() {
		now = time.Now()
	}
	now = now.UTC()
	if overlap <= 0 {
		return nil, fmt.Errorf("%w: overlap must be positive", ErrInvalidTrustRoot)
	}
	if validity <= 0 {
		return nil, fmt.Errorf("%w: validity must be positive", ErrInvalidTrustRoot)
	}
	if err := current.Validate(time.Time{}); err != nil {
		return nil, err
	}
	if err := ValidateKeyID(oldID); err != nil {
		return nil, err
	}
	if err := ValidateKeyID(newID); err != nil {
		return nil, err
	}
	if len(oldKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: old key: got %d bytes, want %d",
			ErrInvalidPrivateKey, len(oldKey), ed25519.PrivateKeySize)
	}
	if len(newKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: new key: got %d bytes, want %d",
			ErrInvalidPrivateKey, len(newKey), ed25519.PrivateKeySize)
	}

	oldIndex := -1
	for i, key := range current.Keys {
		if key.ID == oldID {
			oldIndex = i
			break
		}
	}
	if oldIndex < 0 {
		return nil, fmt.Errorf("%w: old signer %q is not in the trust root", ErrTrustRootSigner, oldID)
	}
	oldPublic, err := decodeBase64(strings.TrimSpace(current.Keys[oldIndex].PublicKey))
	if err != nil {
		return nil, fmt.Errorf("%w: old signer %q: public key: %v", ErrInvalidTrustRoot, oldID, err)
	}
	if current.Keys[oldIndex].Revoked {
		return nil, fmt.Errorf("%w: old signer %q is revoked", ErrTrustKeyUnusable, oldID)
	}
	if !keyUsableAt(current.Keys[oldIndex], now) {
		return nil, fmt.Errorf("%w: old signer %q is expired or not yet valid", ErrTrustKeyUnusable, oldID)
	}
	oldPrivatePublic, ok := oldKey.Public().(ed25519.PublicKey)
	if !ok || !bytes.Equal(oldPrivatePublic, oldPublic) {
		return nil, fmt.Errorf("%w: old key does not match key %q", ErrInvalidPrivateKey, oldID)
	}

	newPublic, ok := newKey.Public().(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("%w: new key has no public component", ErrInvalidPrivateKey)
	}
	for _, key := range current.Keys {
		if key.ID == newID {
			return nil, fmt.Errorf("%w: new signer %q already exists", ErrDuplicateSigningKey, newID)
		}
		existing, decodeErr := decodeBase64(strings.TrimSpace(key.PublicKey))
		if decodeErr == nil && bytes.Equal(existing, newPublic) {
			return nil, fmt.Errorf("%w: new key material already belongs to %q", ErrInvalidTrustRoot, key.ID)
		}
	}
	if bytes.Equal(oldPublic, newPublic) {
		return nil, fmt.Errorf("%w: old and new key are identical", ErrInvalidTrustRoot)
	}

	overlapEnd := now.Add(overlap)
	oldUntil := current.Keys[oldIndex].ValidUntil
	if oldUntil.After(overlapEnd) {
		oldUntil = overlapEnd
	}
	if !oldUntil.After(now) {
		return nil, fmt.Errorf("%w: old signer %q has no remaining overlap", ErrTrustKeyUnusable, oldID)
	}

	next := &TrustRoot{
		FormatVersion: current.FormatVersion,
		GeneratedAt:   now,
		Keys:          make([]TrustedKey, 0, len(current.Keys)+1),
	}
	for _, key := range current.Keys {
		copied := key
		if copied.ID == oldID {
			copied.ValidUntil = oldUntil
		}
		next.Keys = append(next.Keys, copied)
	}
	next.Keys = append(next.Keys, TrustedKey{
		ID:         newID,
		PublicKey:  base64.StdEncoding.EncodeToString(newPublic),
		ValidFrom:  now,
		ValidUntil: now.Add(validity),
		Revoked:    false,
	})

	oldSignature, err := SignTrustRoot(oldID, oldKey, next)
	if err != nil {
		return nil, fmt.Errorf("sign rotation with old key: %w", err)
	}
	newSignature, err := SignTrustRoot(newID, newKey, next)
	if err != nil {
		return nil, fmt.Errorf("sign rotation with new key: %w", err)
	}
	next.Signatures = []string{oldSignature, newSignature}
	sortTrustRootSignatures(next)
	if err := next.Validate(now); err != nil {
		return nil, err
	}
	return next, nil
}

func findTrustKey(root *TrustRoot, id string) TrustedKey {
	if root == nil {
		return TrustedKey{}
	}
	for _, key := range root.Keys {
		if key.ID == id {
			return key
		}
	}
	return TrustedKey{}
}

// TrustStoreFromRoot builds a TrustStore containing only keys that are
// non-revoked and usable at now. It preserves TrustStore's fail-closed lookup
// and duplicate-ID semantics.
func TrustStoreFromRoot(root *TrustRoot, now time.Time) (*TrustStore, error) {
	if root == nil {
		return nil, fmt.Errorf("%w: nil trust root", ErrInvalidTrustRoot)
	}
	if now.IsZero() {
		now = time.Now()
	}
	if err := root.Validate(now); err != nil {
		return nil, err
	}

	store := NewTrustStore()
	for _, key := range root.Keys {
		if !keyUsableAt(key, now) {
			continue
		}
		if err := store.AddKeyBase64(key.ID, key.PublicKey); err != nil {
			return nil, err
		}
	}
	if len(store.KeyIDs()) == 0 {
		return nil, fmt.Errorf("%w: no usable key at %s", ErrNoUsableTrustKey, formatTrustTime(now))
	}
	return store, nil
}

// LoadTrustRootBytes parses and structurally validates a trust-root document
// from memory. It enforces the same 1 MiB limit and trailing-JSON rejection as
// LoadTrustRootFile. It does not establish authenticity; the caller must verify
// signatures against a pinned trust store or a separately pinned fingerprint.
func LoadTrustRootBytes(data []byte) (*TrustRoot, error) {
	if int64(len(data)) > DefaultMaxTrustRootSize {
		return nil, fmt.Errorf("%w: document exceeds %d bytes", ErrTrustRootTooLarge, DefaultMaxTrustRootSize)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	var root TrustRoot
	if err := decoder.Decode(&root); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidTrustRoot, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("%w: trailing JSON value", ErrInvalidTrustRoot)
		}
		return nil, fmt.Errorf("%w: trailing data: %v", ErrInvalidTrustRoot, err)
	}
	if err := root.Validate(time.Time{}); err != nil {
		return nil, err
	}
	return &root, nil
}

// LoadTrustRootFile reads and structurally validates a trust root. It never
// fetches a trust root from the network. Use VerifyTrustRootFile when
// cryptographic verification against a pinned trust store is required.
func LoadTrustRootFile(path string) (*TrustRoot, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("%w: empty trust root path", ErrInvalidTrustRoot)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read trust root %s: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("read trust root %s: is a directory", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("read trust root %s: not a regular file", path)
	}
	if info.Size() > DefaultMaxTrustRootSize {
		return nil, fmt.Errorf("%w: %s is %d bytes (limit %d)",
			ErrTrustRootTooLarge, path, info.Size(), DefaultMaxTrustRootSize)
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read trust root %s: %w", path, err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, DefaultMaxTrustRootSize+1))
	if err != nil {
		return nil, fmt.Errorf("read trust root %s: %w", path, err)
	}
	if int64(len(data)) > DefaultMaxTrustRootSize {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes",
			ErrTrustRootTooLarge, path, DefaultMaxTrustRootSize)
	}
	return LoadTrustRootBytes(data)
}

// WriteTrustRootFile writes root atomically to path. The file is validated
// before any bytes are replaced. Parent directories are not created implicitly.
func WriteTrustRootFile(path string, root *TrustRoot) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("%w: empty trust root path", ErrInvalidTrustRoot)
	}
	if root == nil {
		return fmt.Errorf("%w: nil trust root", ErrInvalidTrustRoot)
	}
	if err := root.Validate(time.Time{}); err != nil {
		return err
	}

	normalized := normalizeTrustRoot(root)
	data, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: marshal: %v", ErrInvalidTrustRoot, err)
	}
	data = append(data, '\n')
	if int64(len(data)) > DefaultMaxTrustRootSize {
		return fmt.Errorf("%w: %d bytes (limit %d)",
			ErrTrustRootTooLarge, len(data), DefaultMaxTrustRootSize)
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".nilpm-trust-*")
	if err != nil {
		return fmt.Errorf("write trust root %s: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write trust root %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("write trust root %s: %w", path, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return fmt.Errorf("write trust root %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("write trust root %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("write trust root %s: %w", path, err)
	}
	return nil
}

// VerifyTrustRootFile loads path and verifies it against trust. It never
// fetches anything from the network.
func VerifyTrustRootFile(path string, requiredSignerIDs []string, trust *TrustStore, now time.Time) error {
	root, err := LoadTrustRootFile(path)
	if err != nil {
		return err
	}
	return VerifyTrustRoot(root, requiredSignerIDs, trust, now)
}

func normalizeTrustRoot(root *TrustRoot) *TrustRoot {
	copied := &TrustRoot{
		FormatVersion: root.FormatVersion,
		GeneratedAt:   root.GeneratedAt.UTC(),
		Keys:          make([]TrustedKey, 0, len(root.Keys)),
		Signatures:    append([]string(nil), root.Signatures...),
	}
	for _, key := range root.Keys {
		if decoded, err := decodeBase64(strings.TrimSpace(key.PublicKey)); err == nil {
			key.PublicKey = base64.StdEncoding.EncodeToString(decoded)
		}
		key.ValidFrom = key.ValidFrom.UTC()
		key.ValidUntil = key.ValidUntil.UTC()
		copied.Keys = append(copied.Keys, key)
	}
	sort.Slice(copied.Keys, func(i, j int) bool { return copied.Keys[i].ID < copied.Keys[j].ID })
	sortTrustRootSignatures(copied)
	return copied
}

func sortTrustRootSignatures(root *TrustRoot) {
	sort.SliceStable(root.Signatures, func(i, j int) bool {
		left, leftErr := ParseDetachedSignature(root.Signatures[i])
		right, rightErr := ParseDetachedSignature(root.Signatures[j])
		if leftErr != nil || rightErr != nil {
			return root.Signatures[i] < root.Signatures[j]
		}
		if left.KeyID != right.KeyID {
			return left.KeyID < right.KeyID
		}
		return root.Signatures[i] < root.Signatures[j]
	})
}
