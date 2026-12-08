package crypto

import (
	"encoding/hex"
	"regexp"
	"strings"
	"testing"
)

var hexOnly = regexp.MustCompile(`^[0-9a-f]+$`)

func TestSha256KnownVectors(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"abc", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
		{"hello world", "b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9"},
	}
	for _, tc := range tests {
		if got := Sha256(tc.in); got != tc.want {
			t.Errorf("Sha256(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestMd5KnownVectors(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", "d41d8cd98f00b204e9800998ecf8427e"},
		{"abc", "900150983cd24fb0d6963f7d28e17f72"},
		{"hello world", "5eb63bbbe01eeed093cb22bb8f5acdc3"},
	}
	for _, tc := range tests {
		if got := Md5(tc.in); got != tc.want {
			t.Errorf("Md5(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestHashOutputShape(t *testing.T) {
	if got := Sha256("payload"); len(got) != 64 || !hexOnly.MatchString(got) {
		t.Errorf("Sha256 output = %q, want 64 lowercase hex chars", got)
	}
	if got := Md5("payload"); len(got) != 32 || !hexOnly.MatchString(got) {
		t.Errorf("Md5 output = %q, want 32 lowercase hex chars", got)
	}
}

func TestHashIsDeterministic(t *testing.T) {
	for i := 0; i < 5; i++ {
		if Sha256("same") != Sha256("same") {
			t.Fatal("Sha256 is not deterministic")
		}
		if Md5("same") != Md5("same") {
			t.Fatal("Md5 is not deterministic")
		}
	}
}

func TestBase64KnownVectors(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"hello", "aGVsbG8="},
		{"hello world", "aGVsbG8gd29ybGQ="},
		{"héllo", "aMOpbGxv"},
	}
	for _, tc := range tests {
		if got := Base64Encode(tc.in); got != tc.want {
			t.Errorf("Base64Encode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBase64RoundTrip(t *testing.T) {
	for _, in := range []string{"", "a", "hello world", "héllo", strings.Repeat("x", 1000)} {
		encoded := Base64Encode(in)
		decoded, err := Base64Decode(encoded)
		if err != nil {
			t.Fatalf("Base64Decode(%q) error = %v", encoded, err)
		}
		if decoded != in {
			t.Errorf("round trip = %q, want %q", decoded, in)
		}
	}
}

func TestBase64DecodeInvalid(t *testing.T) {
	for _, in := range []string{"!!!not-base64!!!", "aGVsbG8"} {
		if _, err := Base64Decode(in); err == nil {
			t.Errorf("Base64Decode(%q) succeeded, want error", in)
		}
	}
}

func TestUUIDShape(t *testing.T) {
	u := UUID()
	if len(u) != 36 {
		t.Fatalf("UUID length = %d (%q), want 36", len(u), u)
	}
	for _, i := range []int{8, 13, 18, 23} {
		if u[i] != '-' {
			t.Errorf("UUID %q missing hyphen at index %d", u, i)
		}
	}
	if u[14] != '4' {
		t.Errorf("UUID %q version nibble = %c, want 4", u, u[14])
	}
	if !strings.ContainsRune("89ab", rune(u[19])) {
		t.Errorf("UUID %q variant nibble = %c, want one of 8/9/a/b", u, u[19])
	}
	for i, r := range u {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		if !strings.ContainsRune("0123456789abcdef", r) {
			t.Errorf("UUID %q has non-hex char %q at index %d", u, r, i)
		}
	}
}

func TestUUIDUniqueness(t *testing.T) {
	const sample = 500
	seen := make(map[string]struct{}, sample)
	for i := 0; i < sample; i++ {
		u := UUID()
		if _, dup := seen[u]; dup {
			t.Fatalf("duplicate UUID generated: %q", u)
		}
		seen[u] = struct{}{}
	}
}

func TestRandomHexShape(t *testing.T) {
	if got := RandomHex(0); got != "" {
		t.Errorf("RandomHex(0) = %q, want empty", got)
	}
	for _, n := range []int{1, 8, 32} {
		got := RandomHex(n)
		if len(got) != 2*n {
			t.Errorf("RandomHex(%d) length = %d, want %d", n, len(got), 2*n)
		}
		if !hexOnly.MatchString(got) {
			t.Errorf("RandomHex(%d) = %q, want lowercase hex", n, got)
		}
	}
}

func TestRandomHexUniqueness(t *testing.T) {
	const sample = 200
	seen := make(map[string]struct{}, sample)
	for i := 0; i < sample; i++ {
		h := RandomHex(16)
		if _, err := hex.DecodeString(h); err != nil {
			t.Fatalf("RandomHex produced invalid hex %q: %v", h, err)
		}
		if _, dup := seen[h]; dup {
			t.Fatalf("duplicate RandomHex value generated: %q", h)
		}
		seen[h] = struct{}{}
	}
}
