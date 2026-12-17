package model

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
)

// UserActivationTTL is the fixed 24-hour lifetime for direct-create links.
const UserActivationTTL = 24 * time.Hour

// UserActivation stores metadata for one hash-only, single-use activation.
type UserActivation struct {
	ID        int64
	UserID    int64
	ExpiresAt time.Time
	UsedAt    *time.Time
}

// UserActivationModel manages direct-create activation tokens.
type UserActivationModel struct {
	Store *database.Store
}

// CreateActivation stores a hash-only one-time activation token for a user.
func (m *UserActivationModel) CreateActivation(userID int64) (string, error) {
	token, err := GenerateSecureToken(32)
	if err != nil {
		return "", fmt.Errorf("generate activation token: %w", err)
	}
	now := time.Now().UTC()
	_, err = database.ExecContext(context.Background(), m.Store, database.TimeoutWrite,
		`INSERT INTO user_activations (token_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		HashAPIToken(token), userID, dbtime.FormatSQLTimestamp(now), dbtime.FormatSQLTimestamp(now.Add(UserActivationTTL)))
	if err != nil {
		return "", fmt.Errorf("create activation token: %w", err)
	}
	return token, nil
}

// GetActivation resolves activation metadata by hashing the supplied token.
func (m *UserActivationModel) GetActivation(token string) (*UserActivation, error) {
	var activation UserActivation
	var storedExpiry, storedUsed interface{}
	if err := database.QueryRowContext(context.Background(), m.Store, database.TimeoutSimpleSelect,
		`SELECT id, user_id, expires_at, used_at FROM user_activations WHERE token_hash = ?`,
		HashAPIToken(token)).Scan(&activation.ID, &activation.UserID, &storedExpiry, &storedUsed); err != nil {
		return nil, fmt.Errorf("activation not found")
	}
	var ok bool
	if activation.ExpiresAt, ok = dbtime.ParseStoredTimestamp(storedExpiry); !ok {
		return nil, fmt.Errorf("activation is invalid")
	}
	if usedAt, ok := dbtime.ParseStoredTimestamp(storedUsed); ok {
		activation.UsedAt = &usedAt
	}
	return &activation, nil
}

// IsValid checks an activation token without consuming it.
func (m *UserActivationModel) IsValid(token string, now time.Time) bool {
	activation, err := m.GetActivation(token)
	return err == nil && activation.UsedAt == nil && activation.ExpiresAt.After(now)
}

// ConsumeAndSetPassword atomically consumes a valid activation and activates
// the account with the supplied password hash.
func (m *UserActivationModel) ConsumeAndSetPassword(token, password string, now time.Time) error {
	if err := ValidatePassword(password); err != nil {
		return err
	}
	return m.Store.Write(context.Background(), func(tx *sql.Tx) error {
		var activationID, userID int64
		var storedExpiry, storedUsed interface{}
		if err := tx.QueryRowContext(context.Background(),
			`SELECT id, user_id, expires_at, used_at FROM user_activations WHERE token_hash = ?`,
			HashAPIToken(token)).Scan(&activationID, &userID, &storedExpiry, &storedUsed); err != nil {
			return fmt.Errorf("activation is invalid")
		}
		if storedUsed != nil || !dbtime.IsAfter(storedExpiry, now.UTC()) {
			return fmt.Errorf("activation is invalid")
		}
		if err := ValidateNewPasswordTx(tx, "user", userID, password, ""); err != nil {
			return err
		}
		passwordHash, err := HashPassword(password)
		if err != nil {
			return fmt.Errorf("hash activated account password: %w", err)
		}
		result, err := tx.ExecContext(context.Background(),
			`UPDATE user_activations SET used_at = ? WHERE id = ? AND used_at IS NULL`,
			dbtime.FormatSQLTimestamp(now), activationID)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed != 1 {
			return fmt.Errorf("activation is invalid")
		}
		result, err = tx.ExecContext(context.Background(), `
			UPDATE users
			SET password_hash = ?, account_status = 'active', is_active = 1, email_verified = 1,
			    password_changed_at = ?, updated_at = ?
			WHERE id = ? AND account_status = 'pending_activation'
		`, passwordHash, dbtime.FormatSQLTimestamp(now), dbtime.FormatSQLTimestamp(now), userID)
		if err != nil {
			return err
		}
		changed, err = result.RowsAffected()
		if err != nil || changed != 1 {
			return fmt.Errorf("activation is invalid")
		}
		return RecordPasswordHistory(tx, "user", userID, passwordHash, now)
	})
}
