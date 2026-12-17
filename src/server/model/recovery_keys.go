package model

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

// RecoveryKey represents a 2FA recovery key per AI.md requirements.
// Format: {8-hex-chars}-{4-hex-chars} e.g. a1b2c3d4-e5f6
type RecoveryKey struct {
	ID        int        `json:"id"`
	UserID    int        `json:"user_id"`
	KeyHash   string     `json:"-"` // SHA-256 hash — never exposed
	UsedAt    *time.Time `json:"used_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

// RecoveryKeyModel handles recovery key database operations.
type RecoveryKeyModel struct {
	Store  *database.Store
	testDB *sql.DB
}

// getDB returns the users.db handle this model was constructed with. The only
// table RecoveryKeyModel touches (recovery_keys) is declared in
// database.UsersSchema, so the injected handle is the correct database for
// every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global users handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *RecoveryKeyModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

// GenerateRecoveryKeys generates 10 one-time recovery keys for a user per AI.md requirements.
// Keys are formatted as {8-hex-chars}-{4-hex-chars} (e.g. a1b2c3d4-e5f6).
// Each key is SHA-256 hashed before storage; plain-text keys are returned once.
func (m *RecoveryKeyModel) GenerateRecoveryKeys(userID int) ([]string, error) {
	keys := make([]string, 10)
	hashes := make([]string, len(keys))

	for i := 0; i < 10; i++ {
		raw := make([]byte, 6) // 6 bytes = 12 hex chars
		if _, err := rand.Read(raw); err != nil {
			return nil, fmt.Errorf("failed to generate random key: %w", err)
		}
		h := hex.EncodeToString(raw) // 12 lowercase hex chars
		formatted := h[0:8] + "-" + h[8:12]
		keys[i] = formatted

		hashes[i] = HashAPIToken(formatted)
	}
	now := time.Now().UTC()
	setID, err := GenerateSessionID()
	if err != nil {
		return nil, fmt.Errorf("failed to generate recovery-key set ID: %w", err)
	}
	err = database.WithTransaction(context.Background(), m.getDB(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM recovery_keys WHERE user_type = 'user' AND user_id = ?`, userID); err != nil {
			return fmt.Errorf("failed to delete existing keys: %w", err)
		}
		for _, keyHash := range hashes {
			if _, err := tx.Exec(`INSERT INTO recovery_keys (user_type, user_id, set_id, key_hash, state, created_at) VALUES ('user', ?, ?, ?, 'active', ?)`, userID, setID, keyHash, now.Unix()); err != nil {
				return fmt.Errorf("failed to store recovery key: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return keys, nil
}

// VerifyAndUseRecoveryKey verifies a recovery key (case-insensitive) and marks it as used.
func (m *RecoveryKeyModel) VerifyAndUseRecoveryKey(userID int, key string) (bool, error) {
	// Normalize: lowercase, strip spaces
	key = strings.ToLower(strings.ReplaceAll(key, " ", ""))

	// Accept with or without dash — rebuild canonical form
	stripped := strings.ReplaceAll(key, "-", "")
	if len(stripped) == 12 {
		key = stripped[0:8] + "-" + stripped[8:12]
	}

	keyHash := HashAPIToken(key)

	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE recovery_keys
		SET used_at = ?
		WHERE id = (
			SELECT id FROM recovery_keys
			WHERE user_type = 'user' AND user_id = ? AND key_hash = ? AND state = 'active' AND used_at IS NULL
			LIMIT 1
		) AND state = 'active' AND used_at IS NULL
	`, time.Now().UTC().Unix(), userID, keyHash)
	if err != nil {
		return false, fmt.Errorf("failed to mark key as used: %w", err)
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

// GetUnusedKeysCount returns the count of unused recovery keys for a user.
func (m *RecoveryKeyModel) GetUnusedKeysCount(userID int) (int, error) {
	return m.GetUnusedKeysCountForOwner(OwnerTypeUser, userID)
}

func (m *RecoveryKeyModel) GetUnusedKeysCountForOwner(ownerType string, ownerID int) (int, error) {
	if ownerType != OwnerTypeUser && ownerType != OwnerTypeAdmin {
		return 0, fmt.Errorf("unsupported recovery-key owner type")
	}
	var count int
	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT COUNT(*) FROM recovery_keys
		WHERE user_type = ? AND user_id = ? AND state = 'active' AND used_at IS NULL
	`, ownerType, ownerID).Scan(&count)
	return count, err
}

// GetAllKeysForUser returns all recovery keys for a user.
func (m *RecoveryKeyModel) GetAllKeysForUser(userID int) ([]RecoveryKey, error) {
	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, user_id, key_hash, used_at, created_at
		FROM recovery_keys
		WHERE user_type = 'user' AND user_id = ?
		ORDER BY created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)

	var keys []RecoveryKey
	for rows.Next() {
		var key RecoveryKey
		var usedAt, createdAt sql.NullInt64
		if err := rows.Scan(&key.ID, &key.UserID, &key.KeyHash, &usedAt, &createdAt); err != nil {
			return nil, err
		}
		if usedAt.Valid {
			used := time.Unix(usedAt.Int64, 0).UTC()
			key.UsedAt = &used
		}
		if createdAt.Valid {
			key.CreatedAt = time.Unix(createdAt.Int64, 0).UTC()
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// DeleteAllForUser deletes all recovery keys for a user.
func (m *RecoveryKeyModel) DeleteAllForUser(userID int) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `DELETE FROM recovery_keys WHERE user_type = 'user' AND user_id = ?`, userID)
	return err
}
