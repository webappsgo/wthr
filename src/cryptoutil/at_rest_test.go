package cryptoutil

import (
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func TestEncryptAtRestRoundTripAndRandomNonce(t *testing.T) {
	keyBytes := make([]byte, 32)
	if _, err := rand.Read(keyBytes); err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	first, err := EncryptAtRest(key, "sensitive value")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	second, err := EncryptAtRest(key, "sensitive value")
	if err != nil {
		t.Fatalf("encrypt second value: %v", err)
	}
	if first == second {
		t.Fatal("encryption reused a nonce")
	}
	got, err := DecryptAtRest(key, first)
	if err != nil || got != "sensitive value" {
		t.Fatalf("decrypt = %q, %v", got, err)
	}
}

func TestAtRestRejectsInvalidKeysAndCiphertext(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	for _, invalidKey := range []string{"!", base64.StdEncoding.EncodeToString(make([]byte, 31))} {
		if _, err := EncryptAtRest(invalidKey, "value"); err != ErrKeyInvalid {
			t.Errorf("EncryptAtRest invalid key error = %v, want ErrKeyInvalid", err)
		}
		if _, err := DecryptAtRest(invalidKey, "AA=="); err != ErrKeyInvalid {
			t.Errorf("DecryptAtRest invalid key error = %v, want ErrKeyInvalid", err)
		}
	}
	if _, err := DecryptAtRest(key, "!"); err == nil {
		t.Fatal("DecryptAtRest accepted malformed base64")
	}
	if _, err := DecryptAtRest(key, base64.StdEncoding.EncodeToString([]byte{1, 2})); err == nil || err.Error() != "ciphertext too short" {
		t.Fatalf("DecryptAtRest short ciphertext error = %v", err)
	}
	sealed, err := EncryptAtRest(key, "value")
	if err != nil {
		t.Fatal(err)
	}
	sealedBytes, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		t.Fatal(err)
	}
	sealedBytes[len(sealedBytes)-1] ^= 1
	if _, err := DecryptAtRest(key, base64.StdEncoding.EncodeToString(sealedBytes)); err == nil {
		t.Fatal("DecryptAtRest accepted modified ciphertext")
	}
}
