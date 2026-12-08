package manager

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
)

var (
	// ErrUnknownSigningKey is returned when a signature references a key ID that
	// is not present in the trust store.
	ErrUnknownSigningKey = errors.New("nilpm: unknown signing key")

	// ErrInvalidSignature is returned for malformed detached signatures.
	ErrInvalidSignature = errors.New("nilpm: invalid detached signature")

	// ErrSignatureVerification is returned when a well-formed signature does
	// not verify against the supplied bytes.
	ErrSignatureVerification = errors.New("nilpm: signature verification failed")

	// ErrInvalidPublicKey is returned for malformed Ed25519 public keys.
	ErrInvalidPublicKey = errors.New("nilpm: invalid ed25519 public key")

	// ErrInvalidPrivateKey is returned for malformed Ed25519 private keys.
	ErrInvalidPrivateKey = errors.New("nilpm: invalid ed25519 private key")

	// ErrDuplicateSigningKey is returned when a key ID is added twice. Silently
	// replacing trust roots is avoided; callers must RemoveKey first.
	ErrDuplicateSigningKey = errors.New("nilpm: duplicate signing key ID")

	// ErrNilTrustStore is returned when verification has no trust store.
	ErrNilTrustStore = errors.New("nilpm: nil trust store")
)

// keyIDPattern keeps key IDs single-line and prevents ambiguity with the
// "keyID:base64" detached-signature separator.
var keyIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@+-]{0,127}$`)

// ValidateKeyID checks that id is a usable signing key identifier.
func ValidateKeyID(id string) error {
	if !keyIDPattern.MatchString(id) {
		return fmt.Errorf("%w: %q", ErrInvalidSignature, id)
	}
	return nil
}

// TrustStore is a concurrency-safe collection of named Ed25519 public keys.
// Lookups fail closed: an unknown key ID is never treated as trusted.
type TrustStore struct {
	mu   sync.RWMutex
	keys map[string]ed25519.PublicKey
}

// NewTrustStore returns an empty trust store.
func NewTrustStore() *TrustStore {
	return &TrustStore{keys: make(map[string]ed25519.PublicKey)}
}

// AddKey adds a public key under id. The key is copied. Duplicate key IDs are
// rejected so trust roots are never silently replaced.
func (t *TrustStore) AddKey(id string, key ed25519.PublicKey) error {
	if t == nil {
		return ErrNilTrustStore
	}
	if err := ValidateKeyID(id); err != nil {
		return err
	}
	if len(key) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: key %q has %d bytes, want %d",
			ErrInvalidPublicKey, id, len(key), ed25519.PublicKeySize)
	}
	copied := make(ed25519.PublicKey, len(key))
	copy(copied, key)

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.keys == nil {
		t.keys = make(map[string]ed25519.PublicKey)
	}
	if _, exists := t.keys[id]; exists {
		return fmt.Errorf("%w: %s", ErrDuplicateSigningKey, id)
	}
	t.keys[id] = copied
	return nil
}

// AddKeyBase64 adds a standard- or raw-base64 encoded public key under id.
func (t *TrustStore) AddKeyBase64(id, encoded string) error {
	keyBytes, err := decodeBase64(strings.TrimSpace(encoded))
	if err != nil {
		return fmt.Errorf("%w: key %q: %v", ErrInvalidPublicKey, id, err)
	}
	return t.AddKey(id, ed25519.PublicKey(keyBytes))
}

// RemoveKey removes id and reports whether it was present.
func (t *TrustStore) RemoveKey(id string) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.keys[id]; !exists {
		return false
	}
	delete(t.keys, id)
	return true
}

// HasKey reports whether id is trusted.
func (t *TrustStore) HasKey(id string) bool {
	_, ok := t.Key(id)
	return ok
}

// Key returns a copy of the public key registered under id.
func (t *TrustStore) Key(id string) (ed25519.PublicKey, bool) {
	if t == nil {
		return nil, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	key, ok := t.keys[id]
	if !ok {
		return nil, false
	}
	copied := make(ed25519.PublicKey, len(key))
	copy(copied, key)
	return copied, true
}

// KeyIDs returns trusted key IDs in sorted order.
func (t *TrustStore) KeyIDs() []string {
	if t == nil {
		return nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	ids := make([]string, 0, len(t.keys))
	for id := range t.keys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// VerifySignature verifies a raw detached signature over data using the key
// registered under id.
func (t *TrustStore) VerifySignature(id string, data, signature []byte) error {
	key, ok := t.Key(id)
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownSigningKey, id)
	}
	if len(signature) != ed25519.SignatureSize {
		return fmt.Errorf("%w: got %d signature bytes, want %d",
			ErrInvalidSignature, len(signature), ed25519.SignatureSize)
	}
	if !ed25519.Verify(key, data, signature) {
		return fmt.Errorf("%w: key %s", ErrSignatureVerification, id)
	}
	return nil
}

// DetachedSignature is an Ed25519 signature plus the ID of the trusted key.
// Its wire format is "keyID:base64(signature)".
type DetachedSignature struct {
	KeyID     string
	Signature []byte
}

// String renders the signature in NilPM's detached-signature wire format.
func (d DetachedSignature) String() string {
	return d.KeyID + ":" + base64.StdEncoding.EncodeToString(d.Signature)
}

// ParseDetachedSignature parses "keyID:base64(signature)". Malformed key IDs,
// base64, and signature lengths fail closed.
func ParseDetachedSignature(value string) (DetachedSignature, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return DetachedSignature{}, fmt.Errorf("%w: empty", ErrInvalidSignature)
	}
	idx := strings.IndexByte(value, ':')
	if idx <= 0 {
		return DetachedSignature{}, fmt.Errorf("%w: missing key ID separator", ErrInvalidSignature)
	}
	if idx == len(value)-1 {
		return DetachedSignature{}, fmt.Errorf("%w: missing signature bytes", ErrInvalidSignature)
	}

	keyID := value[:idx]
	if err := ValidateKeyID(keyID); err != nil {
		return DetachedSignature{}, err
	}
	decoded, err := decodeBase64(value[idx+1:])
	if err != nil {
		return DetachedSignature{}, fmt.Errorf("%w: signature base64: %v", ErrInvalidSignature, err)
	}
	if len(decoded) != ed25519.SignatureSize {
		return DetachedSignature{}, fmt.Errorf("%w: got %d signature bytes, want %d",
			ErrInvalidSignature, len(decoded), ed25519.SignatureSize)
	}
	return DetachedSignature{KeyID: keyID, Signature: decoded}, nil
}

// SignData signs data with an Ed25519 private key and returns
// "keyID:base64(signature)".
func SignData(keyID string, privateKey ed25519.PrivateKey, data []byte) (string, error) {
	if err := ValidateKeyID(keyID); err != nil {
		return "", err
	}
	if len(privateKey) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("%w: got %d bytes, want %d",
			ErrInvalidPrivateKey, len(privateKey), ed25519.PrivateKeySize)
	}
	signature := ed25519.Sign(privateKey, data)
	return DetachedSignature{KeyID: keyID, Signature: signature}.String(), nil
}

// VerifySignedData verifies a detached signature over data. It fails closed on
// a nil trust store, unknown key ID, malformed signature, or bad signature.
func VerifySignedData(data []byte, signature string, trustStore *TrustStore) error {
	if trustStore == nil {
		return ErrNilTrustStore
	}
	detached, err := ParseDetachedSignature(signature)
	if err != nil {
		return err
	}
	return trustStore.VerifySignature(detached.KeyID, data, detached.Signature)
}

// SignIndex canonically serializes index and signs the resulting bytes.
func SignIndex(keyID string, privateKey ed25519.PrivateKey, index *Index) (string, error) {
	data, err := index.CanonicalBytes()
	if err != nil {
		return "", err
	}
	return SignData(keyID, privateKey, data)
}

// VerifySignedIndex verifies a detached signature over canonical index bytes.
// Callers that fetch raw index bytes should pass those exact bytes; callers
// that construct an Index locally can use CanonicalBytes (or SignIndex).
func VerifySignedIndex(data []byte, signature string, trustStore *TrustStore) error {
	return VerifySignedData(data, signature, trustStore)
}

// SignIntegrity signs the canonical SRI text of an artifact integrity value.
// This binds a detached signature to a downloaded artifact without requiring
// the artifact bytes to be re-read.
func SignIntegrity(keyID string, privateKey ed25519.PrivateKey, integrity Integrity) (string, error) {
	if integrity.IsZero() {
		return "", fmt.Errorf("%w: no digest", ErrUnresolvedIntegrity)
	}
	return SignData(keyID, privateKey, []byte(integrity.String()))
}

// VerifySignedIntegrity verifies a detached signature over an artifact
// integrity value.
func VerifySignedIntegrity(integrity Integrity, signature string, trustStore *TrustStore) error {
	if integrity.IsZero() {
		return fmt.Errorf("%w: no digest", ErrUnresolvedIntegrity)
	}
	return VerifySignedData([]byte(integrity.String()), signature, trustStore)
}
