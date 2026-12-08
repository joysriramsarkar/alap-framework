package onuron

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestAdapterPackageGeneratedProject(t *testing.T) {
	root := t.TempDir()
	publicKey, privateKey, _ := ed25519.GenerateKey(rand.Reader)
	output := filepath.Join(root, "app.nilax")
	adapter := New()
	adapter.AppName = "Test"
	if err := adapter.PackageGeneratedProject(filepath.Join(root, "project"), output, privateKey, []byte("NABC")); err != nil {
		t.Fatal(err)
	}
	if err := VerifyNilax(output, publicKey); err != nil {
		t.Fatal(err)
	}
}

func TestSignedNilaxPackageRoundTripAndTamperDetection(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "onuron")
	_ = os.MkdirAll(filepath.Join(source, "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(source, "app.alapmanifest"), []byte("[NilAx]\nName=Test\n"), 0o644)
	_ = os.WriteFile(filepath.Join(source, "bin", "main.nabc"), []byte("NABC"), 0o644)
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(root, "app.nilax")
	if err := PackageNilax(source, output, privateKey); err != nil {
		t.Fatal(err)
	}
	if err := VerifyNilax(output, publicKey); err != nil {
		t.Fatal(err)
	}
	wrongPublic, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := VerifyNilax(output, wrongPublic); err == nil {
		t.Fatal("wrong key accepted")
	}
}
