package manager

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"testing"
)

func testSigningKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return publicKey, privateKey
}

func TestTrustStoreAddRemove(t *testing.T) {
	publicKey, _ := testSigningKey(t)
	store := NewTrustStore()
	if err := store.AddKey("alap-2026", publicKey); err != nil {
		t.Fatalf("AddKey: %v", err)
	}
	if !store.HasKey("alap-2026") {
		t.Error("HasKey returned false after AddKey")
	}
	if got := store.KeyIDs(); len(got) != 1 || got[0] != "alap-2026" {
		t.Errorf("KeyIDs = %v", got)
	}
	if err := store.AddKey("alap-2026", publicKey); !errors.Is(err, ErrDuplicateSigningKey) {
		t.Errorf("expected ErrDuplicateSigningKey, got %v", err)
	}
	if err := store.AddKey("short", []byte{1, 2, 3}); !errors.Is(err, ErrInvalidPublicKey) {
		t.Errorf("expected ErrInvalidPublicKey, got %v", err)
	}
	if err := store.AddKey("bad id", publicKey); err == nil {
		t.Error("expected invalid key ID rejection")
	}
	if !store.RemoveKey("alap-2026") {
		t.Error("RemoveKey returned false for an existing key")
	}
	if store.RemoveKey("alap-2026") {
		t.Error("RemoveKey returned true for a missing key")
	}
	if store.HasKey("alap-2026") {
		t.Error("key remained trusted after removal")
	}
}

func TestTrustStoreAddKeyBase64AndCopy(t *testing.T) {
	publicKey, privateKey := testSigningKey(t)

	store := NewTrustStore()
	if err := store.AddKeyBase64("b64", base64.StdEncoding.EncodeToString(publicKey)); err != nil {
		t.Fatalf("AddKeyBase64: %v", err)
	}

	// Mutating the original key slice must not affect the trust store.
	publicKey[0] ^= 0xff
	message := []byte("message")
	signature, err := SignData("b64", privateKey, message)
	if err != nil {
		t.Fatalf("SignData: %v", err)
	}
	if err := VerifySignedData(message, signature, store); err != nil {
		t.Errorf("verification failed after caller mutated its key: %v", err)
	}

	copyOfKey, ok := store.Key("b64")
	if !ok {
		t.Fatal("Key not found")
	}
	copyOfKey[0] ^= 0xff
	if err := VerifySignedData(message, signature, store); err != nil {
		t.Errorf("verification failed after caller mutated returned key: %v", err)
	}
}

func TestSignAndVerifyIndex(t *testing.T) {
	publicKey, privateKey := testSigningKey(t)
	store := NewTrustStore()
	if err := store.AddKey("index-key", publicKey); err != nil {
		t.Fatalf("AddKey: %v", err)
	}

	index := loadTestIndex(t)
	canonical, err := index.CanonicalBytes()
	if err != nil {
		t.Fatalf("CanonicalBytes: %v", err)
	}
	signature, err := SignIndex("index-key", privateKey, index)
	if err != nil {
		t.Fatalf("SignIndex: %v", err)
	}
	if err := VerifySignedIndex(canonical, signature, store); err != nil {
		t.Errorf("VerifySignedIndex: %v", err)
	}

	tampered := append([]byte(nil), canonical...)
	if len(tampered) == 0 {
		t.Fatal("unexpected empty canonical index")
	}
	tampered[0] ^= 0x01
	if err := VerifySignedIndex(tampered, signature, store); !errors.Is(err, ErrSignatureVerification) {
		t.Errorf("expected ErrSignatureVerification for tampered data, got %v", err)
	}

	parsed, err := ParseDetachedSignature(signature)
	if err != nil {
		t.Fatalf("ParseDetachedSignature: %v", err)
	}
	if parsed.KeyID != "index-key" || len(parsed.Signature) != ed25519.SignatureSize {
		t.Errorf("parsed signature mismatch: %#v", parsed)
	}
	if parsed.String() != signature {
		t.Errorf("signature wire format did not round trip")
	}
}

func TestVerifySignedIndexWrongKey(t *testing.T) {
	firstPublic, firstPrivate := testSigningKey(t)
	secondPublic, _ := testSigningKey(t)

	signer := NewTrustStore()
	if err := signer.AddKey("shared-id", firstPublic); err != nil {
		t.Fatalf("AddKey: %v", err)
	}
	signature, err := SignData("shared-id", firstPrivate, []byte("payload"))
	if err != nil {
		t.Fatalf("SignData: %v", err)
	}

	wrong := NewTrustStore()
	if err := wrong.AddKey("shared-id", secondPublic); err != nil {
		t.Fatalf("AddKey: %v", err)
	}
	if err := VerifySignedIndex([]byte("payload"), signature, wrong); !errors.Is(err, ErrSignatureVerification) {
		t.Errorf("expected ErrSignatureVerification for wrong key, got %v", err)
	}
}

func TestVerifySignedIndexFailClosed(t *testing.T) {
	publicKey, privateKey := testSigningKey(t)
	store := NewTrustStore()
	if err := store.AddKey("good", publicKey); err != nil {
		t.Fatalf("AddKey: %v", err)
	}
	signature, err := SignData("good", privateKey, []byte("payload"))
	if err != nil {
		t.Fatalf("SignData: %v", err)
	}

	if err := VerifySignedIndex([]byte("payload"), signature, nil); !errors.Is(err, ErrNilTrustStore) {
		t.Errorf("expected ErrNilTrustStore, got %v", err)
	}

	unknown := NewTrustStore()
	if err := VerifySignedIndex([]byte("payload"), signature, unknown); !errors.Is(err, ErrUnknownSigningKey) {
		t.Errorf("expected ErrUnknownSigningKey, got %v", err)
	}

	malformed := []string{
		"",
		"missing-separator",
		"good:",
		":AAAA",
		"bad id:AAAA",
		"good:not base64!",
		"good:AAAA",
	}
	for _, value := range malformed {
		if err := VerifySignedIndex([]byte("payload"), value, store); !errors.Is(err, ErrInvalidSignature) {
			t.Errorf("VerifySignedIndex(%q): expected ErrInvalidSignature, got %v", value, err)
		}
	}

	if _, err := SignData("bad id", privateKey, []byte("payload")); err == nil {
		t.Error("expected invalid key ID rejection when signing")
	}
	if _, err := SignData("good", ed25519.PrivateKey([]byte{1, 2, 3}), []byte("payload")); !errors.Is(err, ErrInvalidPrivateKey) {
		t.Error("expected ErrInvalidPrivateKey")
	}
}

func TestSignAndVerifyArtifactIntegrity(t *testing.T) {
	publicKey, privateKey := testSigningKey(t)
	store := NewTrustStore()
	if err := store.AddKey("artifact-key", publicKey); err != nil {
		t.Fatalf("AddKey: %v", err)
	}

	integrity := SHA256Integrity([]byte("artifact bytes"))
	signature, err := SignIntegrity("artifact-key", privateKey, integrity)
	if err != nil {
		t.Fatalf("SignIntegrity: %v", err)
	}
	if err := VerifySignedIntegrity(integrity, signature, store); err != nil {
		t.Errorf("VerifySignedIntegrity: %v", err)
	}

	other := SHA256Integrity([]byte("different bytes"))
	if err := VerifySignedIntegrity(other, signature, store); !errors.Is(err, ErrSignatureVerification) {
		t.Errorf("expected ErrSignatureVerification, got %v", err)
	}
	if _, err := SignIntegrity("artifact-key", privateKey, Integrity{}); !errors.Is(err, ErrUnresolvedIntegrity) {
		t.Errorf("expected ErrUnresolvedIntegrity, got %v", err)
	}
	if err := VerifySignedIntegrity(Integrity{}, signature, store); !errors.Is(err, ErrUnresolvedIntegrity) {
		t.Errorf("expected ErrUnresolvedIntegrity, got %v", err)
	}
}
