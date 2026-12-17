package util

import (
	"sync/atomic"

	"github.com/webappsgo/wthr/src/cryptoutil"
)

// ErrEncryptionKeyInvalid is returned when the configured
// server.security.encryption_key does not decode to a 32-byte AES-256 key.
var ErrEncryptionKeyInvalid = cryptoutil.ErrKeyInvalid

// EncryptAtRest encrypts plaintext with AES-256-GCM using the project-wide
// server.security.encryption_key (base64-encoded 32-byte key) per AI.md
// PART 11 ("Cryptographic Keys" -> "Server Encryption Key"). Used for all
// at-rest sensitive server data: 2FA/TOTP secrets, security report bodies,
// and any future at-rest encrypted data. The returned string is
// base64-encoded (nonce || ciphertext || tag).
func EncryptAtRest(base64Key, plaintext string) (string, error) {
	return cryptoutil.EncryptAtRest(base64Key, plaintext)
}

// DecryptAtRest reverses EncryptAtRest using the same
// server.security.encryption_key.
func DecryptAtRest(base64Key, encoded string) (string, error) {
	return cryptoutil.DecryptAtRest(base64Key, encoded)
}

// IsEncryptedAtRest reports whether a stored value looks like output from
// EncryptAtRest (base64, decodes to at least a GCM nonce + tag) rather than
// legacy plaintext. Used by the one-time migration path to tell already
// re-encrypted secrets apart from pre-existing plaintext ones without a
// separate format-version marker column.
func IsEncryptedAtRest(base64Key, value string) bool {
	if value == "" {
		return false
	}
	_, err := DecryptAtRest(base64Key, value)
	return err == nil
}

// previousKeyProvider returns the previous server.security.encryption_key while its 30 day grace
// period lasts, or "" when there is none (AI.md requirements "Rotation contract").
var previousKeyProvider atomic.Pointer[func() string]

// SetPreviousEncryptionKeyProvider installs the function that supplies the previous key.
func SetPreviousEncryptionKeyProvider(provider func() string) {
	if provider == nil {
		previousKeyProvider.Store(nil)
		return
	}
	previousKeyProvider.Store(&provider)
}

// DecryptAtRestGrace decrypts with the current key and, when that fails, with the previous key
// during the grace period. usedPrevious is true when only the previous key worked, which tells
// the caller the row still needs re-encrypting under the current key.
func DecryptAtRestGrace(currentKey, encoded string) (plaintext string, usedPrevious bool, err error) {
	plaintext, err = DecryptAtRest(currentKey, encoded)
	if err == nil {
		return plaintext, false, nil
	}
	provider := previousKeyProvider.Load()
	if provider == nil {
		return "", false, err
	}
	previous := (*provider)()
	if previous == "" || previous == currentKey {
		return "", false, err
	}
	if fallback, fallbackErr := DecryptAtRest(previous, encoded); fallbackErr == nil {
		return fallback, true, nil
	}
	return "", false, err
}

// IsEncryptedAtRestGrace reports whether a value opens under the current key or the previous one.
func IsEncryptedAtRestGrace(currentKey, value string) bool {
	if value == "" {
		return false
	}
	_, _, err := DecryptAtRestGrace(currentKey, value)
	return err == nil
}
