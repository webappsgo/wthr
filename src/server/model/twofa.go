package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/util"
)

var (
	ErrModeratedUserMFANotEnabled = errors.New("user has no active TOTP or recovery keys")
	ErrPendingMFASetupNotFound    = errors.New("pending multi-factor setup not found")
	ErrPendingMFASetupExpired     = errors.New("pending multi-factor setup expired")
	ErrPendingMFAAcknowledge      = errors.New("invalid or expired multi-factor acknowledgement")
	ErrPendingMFASetupVerified    = errors.New("pending multi-factor setup was already verified")
)

const userPendingTOTPSetupTTL = 15 * time.Minute

// DisableUserTwoFactor disables an active TOTP credential and removes its recovery keys atomically.
func DisableUserTwoFactor(db *database.Store, userID int64) error {
	return database.WithTransaction(context.Background(), db, func(tx *sql.Tx) error {
		return disableUserTwoFactorTx(tx, userID)
	})
}

// DisableModeratedUserMFA removes a user's TOTP and recovery credentials and
// revokes all of that user's sessions in one transaction, preserving passkeys.
func DisableModeratedUserMFA(ctx context.Context, db *database.Store, userID int64) (int, error) {
	if db == nil || userID <= 0 {
		return 0, errors.New("users database and valid user id are required")
	}
	passkeyCount := 0
	err := database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		var totpCount, recoveryCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM totp_secrets WHERE user_type='user' AND user_id=? AND state='active'`, userID).Scan(&totpCount); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM recovery_keys WHERE user_type='user' AND user_id=? AND state='active' AND used_at IS NULL`, userID).Scan(&recoveryCount); err != nil {
			return err
		}
		if totpCount == 0 && recoveryCount == 0 {
			return ErrModeratedUserMFANotEnabled
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM totp_secrets WHERE user_type='user' AND user_id=?`, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type='user' AND user_id=?`, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET updated_at=? WHERE id=?`, sqlTimestamp(time.Now()), userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_saml_sessions WHERE session_id IN (SELECT id FROM user_sessions WHERE user_id=?)`, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id=?`, userID); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM passkeys WHERE user_type='user' AND user_id=? AND state='active'`, userID).Scan(&passkeyCount)
	})
	if err != nil {
		return 0, err
	}
	return passkeyCount, nil
}

// DisableUserTwoFactorWithRecoveryKey consumes one recovery key and disables TOTP atomically.
func DisableUserTwoFactorWithRecoveryKey(db *database.Store, userID int64, key string) error {
	key = strings.ToLower(strings.ReplaceAll(key, " ", ""))
	stripped := strings.ReplaceAll(key, "-", "")
	if len(stripped) == 12 {
		key = stripped[:8] + "-" + stripped[8:]
	}
	keyHash := HashAPIToken(key)
	return database.WithTransaction(context.Background(), db, func(tx *sql.Tx) error {
		var keyID int64
		if err := tx.QueryRow(`SELECT id FROM recovery_keys WHERE user_type = 'user' AND user_id = ? AND key_hash = ? AND state = 'active' AND used_at IS NULL`, userID, keyHash).Scan(&keyID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errors.New("invalid verification code")
			}
			return err
		}
		result, err := tx.Exec(`UPDATE recovery_keys SET used_at = ? WHERE id = ? AND user_type = 'user' AND user_id = ? AND state = 'active' AND used_at IS NULL`, time.Now().UTC().Unix(), keyID, userID)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected != 1 {
			return errors.New("invalid verification code")
		}
		return disableUserTwoFactorTx(tx, userID)
	})
}

func disableUserTwoFactorTx(tx *sql.Tx, userID int64) error {
	result, err := tx.Exec(`DELETE FROM totp_secrets WHERE user_type = 'user' AND user_id = ? AND state = 'active'`, userID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return errors.New("two-factor authentication is not enabled")
	}
	if _, err := tx.Exec(`UPDATE users SET updated_at = ? WHERE id = ?`, sqlTimestamp(time.Now()), userID); err != nil {
		return err
	}
	var activePasskeys int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM passkeys WHERE user_type = 'user' AND user_id = ? AND state = 'active'`, userID).Scan(&activePasskeys); err != nil {
		return err
	}
	if activePasskeys > 0 {
		return nil
	}
	_, err = tx.Exec(`DELETE FROM recovery_keys WHERE user_type = 'user' AND user_id = ?`, userID)
	return err
}

// BeginUserTOTPSetup stores the encrypted pending secret and invalidates any
// unfinished passkey ceremony or pending passkey credential for this user.
func BeginUserTOTPSetup(db *database.Store, userID int64, secret string) error {
	encryptedSecret, err := encryptTwoFactorSecret(secret)
	if err != nil {
		return fmt.Errorf("encrypt pending TOTP secret: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	integerID, err := PasskeyIDColumnIsInteger(db)
	if err != nil {
		return err
	}
	return database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		var state string
		lookupErr := tx.QueryRowContext(ctx, `SELECT state FROM totp_secrets WHERE user_type = 'user' AND user_id = ?`, userID).Scan(&state)
		if lookupErr != nil && lookupErr != sql.ErrNoRows {
			return lookupErr
		}
		if state == "active" {
			return errors.New("two-factor authentication is already enabled")
		}
		if err := cancelPendingUserPasskeyTx(ctx, tx, userID, integerID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type = 'user' AND user_id = ? AND state = 'pending_ack'`, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type = 'user' AND user_id = ? AND credential_kind = 'totp'`, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM totp_secrets WHERE user_type = 'user' AND user_id = ? AND state <> 'active'`, userID); err != nil {
			return err
		}
		now := time.Now().UTC()
		if _, err := tx.ExecContext(ctx, `INSERT INTO totp_secrets (user_type, user_id, secret, state, pending_expires_at) VALUES ('user', ?, ?, 'pending_setup', ?)`, userID, encryptedSecret, now.Add(userPendingTOTPSetupTTL).Unix()); err != nil {
			return err
		}
		return nil
	})
}

// CancelPendingUserTOTP removes the user's incomplete TOTP setup, if any.
func CancelPendingUserTOTP(db *database.Store, userID int64) error {
	return database.WithTransaction(context.Background(), db, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM recovery_keys WHERE user_type = 'user' AND user_id = ? AND state = 'pending_ack'`, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM recovery_acknowledgements WHERE user_type = 'user' AND user_id = ? AND credential_kind = 'totp'`, userID); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM totp_secrets WHERE user_type = 'user' AND user_id = ? AND state <> 'active'`, userID)
		return err
	})
}

// CancelPendingUserPasskey removes an unacknowledged passkey credential while
// preserving active credentials and any recovery keys they already use.
func CancelPendingUserPasskey(db *database.Store, userID int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	integerID, err := PasskeyIDColumnIsInteger(db)
	if err != nil {
		return err
	}
	return database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		return cancelPendingUserPasskeyTx(ctx, tx, userID, integerID)
	})
}

func cancelPendingUserPasskeyTx(ctx context.Context, tx *sql.Tx, userID int64, integerID bool) error {
	var storedID, setID string
	err := tx.QueryRowContext(ctx, `SELECT credential_id, set_id FROM recovery_acknowledgements WHERE user_type = 'user' AND user_id = ? AND credential_kind = 'passkey' AND used_at IS NULL ORDER BY expires_at DESC LIMIT 1`, userID).Scan(&storedID, &setID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	idValue, err := storedPasskeyIDValue(integerID, storedID)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE id = ? AND user_type = 'user' AND user_id = ?`, idValue, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM passkey_public_ids WHERE passkey_id = ?`, storedID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type = 'user' AND user_id = ? AND set_id = ? AND state = 'pending_ack'`, userID, setID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type = 'user' AND user_id = ? AND credential_kind = 'passkey'`, userID)
	return err
}

// VerifyPendingUserTOTP checks the pending setup code, then returns new
// recovery keys and a single-use acknowledgement ID without enabling TOTP.
func VerifyPendingUserTOTP(db *database.Store, userID int64, code string) ([]string, string, error) {
	keys, hashes, err := generateUserRecoveryKeys()
	if err != nil {
		return nil, "", err
	}
	acknowledgementID, err := GenerateSessionID()
	if err != nil {
		return nil, "", err
	}
	setID, err := GenerateSessionID()
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	expired := false
	err = database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		var secretCipher string
		var state string
		var expiresAt interface{}
		if err := tx.QueryRowContext(ctx, `SELECT secret, state, pending_expires_at FROM totp_secrets WHERE user_type = 'user' AND user_id = ?`, userID).Scan(&secretCipher, &state, &expiresAt); err != nil {
			return err
		}
		parsedExpiry, ok := parseStoredTimestamp(expiresAt)
		if !ok || !parsedExpiry.After(time.Now().UTC()) {
			if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type = 'user' AND user_id = ? AND credential_kind = 'totp'`, userID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM totp_secrets WHERE user_type = 'user' AND user_id = ? AND state <> 'active'`, userID); err != nil {
				return err
			}
			expired = true
			return nil
		}
		if state != "pending_setup" {
			return ErrPendingMFASetupVerified
		}
		secret, err := DecryptTwoFactorSecret(secretCipher)
		if err != nil {
			return err
		}
		valid, err := util.VerifyTOTP(secret, code)
		if err != nil || !valid {
			return errors.New("invalid verification code")
		}
		expires := time.Now().UTC().Add(userPendingTOTPSetupTTL)
		result, err := tx.ExecContext(ctx, `UPDATE totp_secrets SET state = 'pending_ack', pending_expires_at = ? WHERE user_type = 'user' AND user_id = ? AND state = 'pending_setup'`, expires.Unix(), userID)
		if err != nil {
			return err
		}
		rowsAffected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if rowsAffected != 1 {
			return ErrPendingMFASetupNotFound
		}
		var credentialID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM totp_secrets WHERE user_type = 'user' AND user_id = ? AND state = 'pending_ack'`, userID).Scan(&credentialID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type = 'user' AND user_id = ? AND state = 'pending_ack'`, userID); err != nil {
			return err
		}
		for _, hash := range hashes {
			if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_keys (user_type, user_id, set_id, key_hash, state, created_at) VALUES ('user', ?, ?, ?, 'pending_ack', ?)`, userID, setID, hash, expires.Unix()); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_acknowledgements (id_hash, user_type, user_id, credential_kind, credential_id, set_id, expires_at) VALUES (?, 'user', ?, 'totp', ?, ?, ?)`, HashAPIToken(acknowledgementID), userID, fmt.Sprint(credentialID), setID, expires.Unix()); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if expired {
		return nil, "", ErrPendingMFASetupExpired
	}
	return keys, acknowledgementID, nil
}

// AcknowledgePendingUserMFA activates exactly the pending TOTP or passkey
// credential bound to the supplied one-time acknowledgement.
func AcknowledgePendingUserMFA(db *database.Store, userID int64, acknowledgementID string) error {
	var kind, credentialID, setID string
	var expiresAt int64
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		`SELECT credential_kind, credential_id, set_id, expires_at FROM recovery_acknowledgements WHERE user_type = 'user' AND user_id = ? AND id_hash = ? AND used_at IS NULL`, userID, HashAPIToken(acknowledgementID)).Scan(&kind, &credentialID, &setID, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrPendingMFAAcknowledge
	}
	if err != nil {
		return err
	}
	if expiresAt <= time.Now().UTC().Unix() {
		return ErrPendingMFAAcknowledge
	}
	if kind != "totp" {
		return (&UserPasskeyModel{Store: db}).AcknowledgePendingPasskey(userID, acknowledgementID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	return database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		return acknowledgePendingUserTOTP(tx, ctx, userID, credentialID, setID, HashAPIToken(acknowledgementID), expiresAt)
	})
}

func acknowledgePendingUserTOTP(tx *sql.Tx, ctx context.Context, userID int64, credentialID, setID, ackHash string, expiresAt int64) error {
	var secretCipher string
	var state string
	var pendingExpiry sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT secret, state, pending_expires_at FROM totp_secrets WHERE id = ? AND user_type = 'user' AND user_id = ?`, credentialID, userID).Scan(&secretCipher, &state, &pendingExpiry); err != nil {
		return err
	}
	if state != "pending_ack" || !pendingExpiry.Valid || pendingExpiry.Int64 <= time.Now().UTC().Unix() || pendingExpiry.Int64 != expiresAt {
		return ErrPendingMFAAcknowledge
	}
	var keyCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM recovery_keys WHERE user_type='user' AND user_id=? AND set_id=? AND state='pending_ack'`, userID, setID).Scan(&keyCount); err != nil {
		return err
	}
	if keyCount != 10 {
		return errors.New("pending recovery-key set is invalid")
	}
	if _, err := DecryptTwoFactorSecret(secretCipher); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE recovery_acknowledgements SET used_at = ? WHERE id_hash = ? AND used_at IS NULL AND expires_at > ?`, time.Now().UTC().Unix(), ackHash, time.Now().UTC().Unix())
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		if err != nil {
			return err
		}
		return ErrPendingMFAAcknowledge
	}
	result, err = tx.ExecContext(ctx, `UPDATE totp_secrets SET state = 'active', pending_expires_at = NULL WHERE id = ? AND user_type = 'user' AND user_id = ? AND state = 'pending_ack'`, credentialID, userID)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		if err != nil {
			return err
		}
		return ErrPendingMFAAcknowledge
	}
	if _, err := tx.ExecContext(ctx, `UPDATE recovery_keys SET state = 'active' WHERE user_type = 'user' AND user_id = ? AND set_id = ? AND state = 'pending_ack'`, userID, setID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type = 'user' AND user_id = ? AND set_id <> ? AND state = 'active'`, userID, setID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE users SET updated_at = ? WHERE id = ?`, sqlTimestamp(time.Now()), userID)
	return err
}
