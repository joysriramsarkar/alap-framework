package manager

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	// SHA256Algorithm is the only artifact digest algorithm supported by
	// NilPM's dependency pipeline.
	SHA256Algorithm = "sha256"

	// UnresolvedIntegrity is written to lockfiles when no artifact has been
	// downloaded or hashed. It is never treated as a valid digest.
	UnresolvedIntegrity = "unresolved"
)

var (
	// ErrIntegrityMismatch is returned when downloaded bytes do not match the
	// expected integrity digest.
	ErrIntegrityMismatch = errors.New("nilpm: artifact integrity mismatch")

	// ErrUnresolvedIntegrity is returned when an operation requires a real
	// digest but the value is empty or the "unresolved" placeholder.
	ErrUnresolvedIntegrity = errors.New("nilpm: artifact integrity is unresolved")

	// ErrInvalidIntegrity is returned for malformed integrity strings.
	ErrInvalidIntegrity = errors.New("nilpm: invalid integrity string")

	// ErrUnsupportedIntegrityAlgorithm is returned for digests other than
	// SHA-256.
	ErrUnsupportedIntegrityAlgorithm = errors.New("nilpm: unsupported integrity algorithm")
)

// Digest is one algorithm/value pair in an integrity string.
type Digest struct {
	Algorithm string
	Value     []byte
}

// String renders the digest in Subresource Integrity (SRI) form, for example
// "sha256-<base64>".
func (d Digest) String() string {
	return d.Algorithm + "-" + base64.StdEncoding.EncodeToString(d.Value)
}

func (d Digest) matches(sum []byte) bool {
	return d.Algorithm == SHA256Algorithm &&
		len(d.Value) == len(sum) &&
		subtle.ConstantTimeCompare(d.Value, sum) == 1
}

// Integrity is a set of one or more SHA-256 digests. Multiple digests are
// accepted like SRI headers: any matching digest satisfies the value.
type Integrity struct {
	Digests []Digest
}

// IsZero reports whether the integrity value contains no digests.
func (i Integrity) IsZero() bool {
	return len(i.Digests) == 0
}

// HasSHA256 reports whether the value contains at least one usable SHA-256
// digest.
func (i Integrity) HasSHA256() bool {
	for _, d := range i.Digests {
		if d.Algorithm == SHA256Algorithm && len(d.Value) == sha256.Size {
			return true
		}
	}
	return false
}

// String renders the integrity as a space-separated SRI string. A zero value
// renders as the empty string.
func (i Integrity) String() string {
	parts := make([]string, 0, len(i.Digests))
	for _, d := range i.Digests {
		parts = append(parts, d.String())
	}
	return strings.Join(parts, " ")
}

// ParseIntegrity parses an SRI-style integrity string. Supported forms are:
//
//	sha256-<base64>   (standard SRI, with optional "?options" metadata)
//	sha256-<hex>      (64 hex characters)
//	sha256:<hex>      (64 hex characters)
//	<hex>             (bare 64-character SHA-256 hex digest)
//
// Multiple whitespace-separated digests are accepted. Only SHA-256 is
// supported; any other algorithm is rejected rather than silently ignored.
func ParseIntegrity(s string) (Integrity, error) {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, UnresolvedIntegrity) {
		return Integrity{}, fmt.Errorf("%w: %q", ErrUnresolvedIntegrity, s)
	}

	tokens := strings.Fields(s)
	if len(tokens) == 0 {
		return Integrity{}, fmt.Errorf("%w: empty value", ErrInvalidIntegrity)
	}

	integ := Integrity{Digests: make([]Digest, 0, len(tokens))}
	for _, token := range tokens {
		d, err := parseDigest(token)
		if err != nil {
			return Integrity{}, fmt.Errorf("%w: %w", ErrInvalidIntegrity, err)
		}
		integ.Digests = append(integ.Digests, d)
	}
	return integ, nil
}

func parseDigest(token string) (Digest, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return Digest{}, fmt.Errorf("empty digest")
	}

	lower := strings.ToLower(token)
	switch {
	case strings.HasPrefix(lower, SHA256Algorithm+"-"):
		return parseSHA256Value(token[len(SHA256Algorithm)+1:])
	case strings.HasPrefix(lower, SHA256Algorithm+":"):
		return parseSHA256Value(token[len(SHA256Algorithm)+1:])
	case strings.HasPrefix(lower, SHA256Algorithm+"="):
		return parseSHA256Value(token[len(SHA256Algorithm)+1:])
	}

	// A bare 64-character hexadecimal SHA-256 digest.
	if len(token) == hex.EncodedLen(sha256.Size) {
		if sum, err := hex.DecodeString(token); err == nil && len(sum) == sha256.Size {
			return Digest{Algorithm: SHA256Algorithm, Value: sum}, nil
		}
	}

	if idx := strings.IndexAny(token, "-:="); idx > 0 {
		return Digest{}, fmt.Errorf("%w: %s", ErrUnsupportedIntegrityAlgorithm, token[:idx])
	}
	return Digest{}, fmt.Errorf("unrecognized digest %q", token)
}

func parseSHA256Value(value string) (Digest, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return Digest{}, fmt.Errorf("empty sha256 digest")
	}

	// SRI allows options after a question mark (for example
	// "sha256-...?foo=bar"). NilPM has no options, but they do not change the
	// digest value.
	if idx := strings.IndexByte(value, '?'); idx >= 0 {
		value = value[:idx]
	}
	if value == "" {
		return Digest{}, fmt.Errorf("empty sha256 digest")
	}

	if len(value) == hex.EncodedLen(sha256.Size) {
		if sum, err := hex.DecodeString(value); err == nil && len(sum) == sha256.Size {
			return Digest{Algorithm: SHA256Algorithm, Value: sum}, nil
		}
	}

	sum, err := decodeBase64(value)
	if err != nil {
		return Digest{}, fmt.Errorf("decode sha256 digest: %w", err)
	}
	if len(sum) != sha256.Size {
		return Digest{}, fmt.Errorf("sha256 digest is %d bytes, want %d", len(sum), sha256.Size)
	}
	return Digest{Algorithm: SHA256Algorithm, Value: sum}, nil
}

func decodeBase64(value string) ([]byte, error) {
	encodings := [...]*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	}
	var lastErr error
	for _, enc := range encodings {
		if decoded, err := enc.DecodeString(value); err == nil {
			return decoded, nil
		} else {
			lastErr = err
		}
	}
	return nil, lastErr
}

// IntegrityFromHash builds an Integrity from a raw SHA-256 digest.
func IntegrityFromHash(sum []byte) Integrity {
	value := make([]byte, len(sum))
	copy(value, sum)
	return Integrity{Digests: []Digest{{Algorithm: SHA256Algorithm, Value: value}}}
}

// SHA256Integrity hashes data and returns its SRI-style integrity value.
func SHA256Integrity(data []byte) Integrity {
	sum := sha256.Sum256(data)
	return IntegrityFromHash(sum[:])
}

// SumSHA256 hashes r while reading it and returns the digest and byte count.
func SumSHA256(r io.Reader) (Integrity, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, r)
	if err != nil {
		return Integrity{}, n, err
	}
	return IntegrityFromHash(h.Sum(nil)), n, nil
}

// Verify checks data against the integrity value.
func (i Integrity) Verify(data []byte) error {
	sum := sha256.Sum256(data)
	return i.VerifyHash(sum[:])
}

// VerifyHash checks a raw SHA-256 digest against the integrity value. Any
// matching digest satisfies the value.
func (i Integrity) VerifyHash(sum []byte) error {
	if i.IsZero() {
		return fmt.Errorf("%w: no digest", ErrUnresolvedIntegrity)
	}
	if len(sum) != sha256.Size {
		return fmt.Errorf("%w: got %d-byte hash, want %d", ErrInvalidIntegrity, len(sum), sha256.Size)
	}
	for _, d := range i.Digests {
		if d.matches(sum) {
			return nil
		}
	}
	return fmt.Errorf("%w: sha256-%s does not match %s",
		ErrIntegrityMismatch,
		base64.StdEncoding.EncodeToString(sum),
		hex.EncodeToString(sum))
}

// VerifyReader hashes r while reading it and checks the result.
func (i Integrity) VerifyReader(r io.Reader) (int64, error) {
	got, n, err := SumSHA256(r)
	if err != nil {
		return n, err
	}
	if err := i.VerifyHash(got.Digests[0].Value); err != nil {
		return n, err
	}
	return n, nil
}

// VerifyFile hashes the file at path and checks it against the integrity value.
func (i Integrity) VerifyFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := i.VerifyReader(f); err != nil {
		return err
	}
	return nil
}
