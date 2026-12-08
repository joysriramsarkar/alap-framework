package manager

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseIntegrityFormats(t *testing.T) {
	data := []byte("the artifact bytes\n")
	sum := sha256.Sum256(data)
	base64Sum := base64.StdEncoding.EncodeToString(sum[:])
	hexSum := hex.EncodeToString(sum[:])

	cases := []string{
		"sha256-" + base64Sum,
		"sha256-" + hexSum,
		"sha256:" + hexSum,
		"sha256=" + hexSum,
		hexSum,
		"SHA256-" + base64Sum,
		"sha256-" + base64Sum + "?foo=bar",
		"sha256-" + base64Sum + " " + hexSum,
	}

	for _, input := range cases {
		t.Run(input, func(t *testing.T) {
			integ, err := ParseIntegrity(input)
			if err != nil {
				t.Fatalf("ParseIntegrity(%q): %v", input, err)
			}
			if !integ.HasSHA256() {
				t.Fatalf("ParseIntegrity(%q) produced no SHA-256 digest", input)
			}
			if err := integ.Verify(data); err != nil {
				t.Fatalf("Verify(%q): %v", input, err)
			}
		})
	}
}

func TestParseIntegrityInvalid(t *testing.T) {
	cases := []struct {
		input string
		want  error
	}{
		{"", ErrUnresolvedIntegrity},
		{"unresolved", ErrUnresolvedIntegrity},
		{"sha512-AAAA", ErrInvalidIntegrity},
		{"sha256", ErrInvalidIntegrity},
		{"sha256-!!!!", ErrInvalidIntegrity},
		{"sha256-AAAA", ErrInvalidIntegrity},
		{"deadbeef", ErrInvalidIntegrity},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			if _, err := ParseIntegrity(tc.input); !errors.Is(err, tc.want) {
				t.Fatalf("ParseIntegrity(%q) error = %v, want %v", tc.input, err, tc.want)
			}
		})
	}
}

func TestIntegrityMismatch(t *testing.T) {
	expected := SHA256Integrity([]byte("good"))
	if err := expected.Verify([]byte("evil")); !errors.Is(err, ErrIntegrityMismatch) {
		t.Fatalf("Verify mismatch error = %v, want ErrIntegrityMismatch", err)
	}
	if err := expected.Verify([]byte("good")); err != nil {
		t.Fatalf("Verify good bytes: %v", err)
	}
}

func TestIntegrityStringRoundTrip(t *testing.T) {
	data := []byte("round trip")
	rendered := SHA256Integrity(data).String()
	if !strings.HasPrefix(rendered, "sha256-") {
		t.Fatalf("canonical integrity = %q, want sha256- prefix", rendered)
	}
	parsed, err := ParseIntegrity(rendered)
	if err != nil {
		t.Fatalf("ParseIntegrity(%q): %v", rendered, err)
	}
	if parsed.String() != rendered {
		t.Fatalf("round trip = %q, want %q", parsed.String(), rendered)
	}
}

func TestIntegrityVerifyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact.bin")
	data := []byte("file contents")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SHA256Integrity(data).VerifyFile(path); err != nil {
		t.Fatalf("VerifyFile good: %v", err)
	}
	if err := SHA256Integrity([]byte("other")).VerifyFile(path); !errors.Is(err, ErrIntegrityMismatch) {
		t.Fatalf("VerifyFile mismatch = %v, want ErrIntegrityMismatch", err)
	}
	if err := SHA256Integrity(data).VerifyFile(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("VerifyFile missing file returned nil")
	}
}
