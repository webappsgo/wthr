package model

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/util"
)

// AdminTOTPStatus contains public status only; it never includes the secret.
type AdminTOTPStatus struct {
	Enabled           bool `json:"enabled"`
	RecoveryKeysCount int  `json:"recovery_keys_count"`
}

// AdminTOTPStatusFor returns the current MFA status for an administrator.
func AdminTOTPStatusFor(db *database.Store, adminID int64) (AdminTOTPStatus, error) {
	var status AdminTOTPStatus
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		`SELECT CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type = 'admin' AND user_id = ? AND state = 'active') THEN 1 ELSE 0 END`, adminID).Scan(&status.Enabled)
	if err != nil || !status.Enabled {
		return status, err
	}
	err = database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		`SELECT COUNT(*) FROM recovery_keys WHERE user_type = 'admin' AND user_id = ? AND state = 'active' AND used_at IS NULL`, adminID).Scan(&status.RecoveryKeysCount)
	return status, err
}

// StorePendingAdminTOTPSecret encrypts and stores a setup secret without enabling MFA.
func StorePendingAdminTOTPSecret(db *database.Store, adminID int64, secret string) error {
	cfg := config.GetGlobalConfig()
	if cfg == nil || strings.TrimSpace(cfg.Server.Security.EncryptionKey) == "" {
		return fmt.Errorf("encryption key is not configured")
	}
	sealed, err := util.EncryptAtRest(cfg.Server.Security.EncryptionKey, secret)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	return database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE user_type='admin' AND user_id=? AND state='pending_ack'`, adminID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type='admin' AND user_id=?`, adminID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type = 'admin' AND user_id = ?`, adminID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type = 'admin' AND user_id = ? AND state = 'pending_ack'`, adminID); err != nil {
			return err
		}
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM totp_secrets WHERE user_type = 'admin' AND user_id = ?`, adminID).Scan(&state); err != nil && err != sql.ErrNoRows {
			return err
		}
		if state == "active" {
			return fmt.Errorf("TOTP is already enabled")
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM totp_secrets WHERE user_type = 'admin' AND user_id = ?`, adminID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO totp_secrets (user_type, user_id, secret, state, pending_expires_at) VALUES ('admin', ?, ?, 'pending_setup', ?)`,
			adminID, sealed, time.Now().Add(15*time.Minute).Unix())
		if err != nil {
			return err
		}
		return nil
	})
}

// PendingAdminTOTPSecret decrypts the staged setup secret for confirmation.
func PendingAdminTOTPSecret(db *database.Store, adminID int64) (string, error) {
	var sealed sql.NullString
	var expiresRaw interface{}
	if err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		`SELECT secret, pending_expires_at FROM totp_secrets WHERE user_type = 'admin' AND user_id = ? AND state = 'pending_setup'`, adminID).Scan(&sealed, &expiresRaw); err != nil {
		return "", err
	}
	expiresAt, parsed := parseStoredTimestamp(expiresRaw)
	if !sealed.Valid || sealed.String == "" || !parsed || !expiresAt.After(time.Now()) {
		if _, err := database.ExecContext(context.Background(), db, database.TimeoutWrite,
			`DELETE FROM totp_secrets WHERE user_type = 'admin' AND user_id = ? AND state = 'pending_setup'`, adminID); err != nil {
			return "", fmt.Errorf("clear expired TOTP setup: %w", err)
		}
		return "", sql.ErrNoRows
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return "", fmt.Errorf("encryption key is not configured")
	}
	return decryptAdminTOTPSecret(cfg.Server.Security.EncryptionKey, sealed.String)
}

// VerifyPendingAdminTOTP verifies the staged code and returns recovery keys and
// a one-time acknowledgement ID while leaving TOTP inactive.
func VerifyPendingAdminTOTP(db *database.Store, adminID int64, code string) ([]string, string, error) {
	secret, err := PendingAdminTOTPSecret(db, adminID)
	if err != nil {
		return nil, "", err
	}
	valid, err := util.VerifyTOTP(secret, strings.TrimSpace(code))
	if err != nil {
		return nil, "", err
	}
	if !valid {
		return nil, "", fmt.Errorf("invalid TOTP code")
	}
	keys, hashes, err := generateAdminRecoveryKeys()
	if err != nil {
		return nil, "", err
	}
	ackBytes := make([]byte, 32)
	if _, err := rand.Read(ackBytes); err != nil {
		return nil, "", fmt.Errorf("generate TOTP acknowledgement ID: %w", err)
	}
	ackID := hex.EncodeToString(ackBytes)
	ackHash := HashAPIToken(ackID)
	setID := hex.EncodeToString(ackBytes[:16])
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	err = database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		var pendingCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM recovery_acknowledgements WHERE user_type = 'admin' AND user_id = ? AND used_at IS NULL`, adminID).Scan(&pendingCount); err != nil {
			return err
		}
		if pendingCount != 0 {
			return fmt.Errorf("TOTP recovery acknowledgement is already pending")
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type = 'admin' AND user_id = ? AND state = 'pending_ack'`, adminID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type = 'admin' AND user_id = ?`, adminID); err != nil {
			return err
		}
		var credentialID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM totp_secrets WHERE user_type = 'admin' AND user_id = ? AND state = 'pending_setup'`, adminID).Scan(&credentialID); err != nil {
			return err
		}
		expires := time.Now().Add(15 * time.Minute).UTC().Unix()
		for _, hash := range hashes {
			if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_keys (user_type, user_id, set_id, key_hash, state, created_at) VALUES ('admin', ?, ?, ?, 'pending_ack', ?)`, adminID, setID, hash, expires); err != nil {
				return err
			}
		}
		result, err := tx.ExecContext(ctx, `UPDATE totp_secrets SET state = 'pending_ack', pending_expires_at = ? WHERE user_type = 'admin' AND user_id = ? AND state = 'pending_setup'`, expires, adminID)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			if err != nil {
				return err
			}
			return sql.ErrNoRows
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO recovery_acknowledgements (id_hash, user_type, user_id, credential_kind, credential_id, set_id, expires_at) VALUES (?, 'admin', ?, 'totp', ?, ?, ?)`, ackHash, adminID, fmt.Sprint(credentialID), setID, expires)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	return keys, ackID, nil
}

// AcknowledgeAdminTOTP activates the pending TOTP credential only after the
// one-time recovery-key acknowledgement is verified.
func AcknowledgeAdminTOTP(db *database.Store, adminID int64, acknowledgementID string) error {
	if adminID <= 0 || acknowledgementID == "" {
		return fmt.Errorf("invalid TOTP acknowledgement")
	}
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	ackHash := HashAPIToken(acknowledgementID)
	var credentialID, setID string
	var expiresAt int64
	if err := database.QueryRowContext(ctx, db, database.TimeoutSimpleSelect, `SELECT credential_id, set_id, expires_at FROM recovery_acknowledgements WHERE user_type = 'admin' AND user_id = ? AND credential_kind = 'totp' AND id_hash = ? AND used_at IS NULL`, adminID, ackHash).Scan(&credentialID, &setID, &expiresAt); err != nil {
		return err
	}
	if expiresAt <= time.Now().UTC().Unix() {
		return fmt.Errorf("TOTP acknowledgement expired")
	}
	return database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		var state string
		var credentialExpiry sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT state, pending_expires_at FROM totp_secrets WHERE id = ? AND user_type = 'admin' AND user_id = ?`, credentialID, adminID).Scan(&state, &credentialExpiry); err != nil {
			return err
		}
		if state != "pending_ack" || !credentialExpiry.Valid || credentialExpiry.Int64 != expiresAt || expiresAt <= time.Now().UTC().Unix() {
			return fmt.Errorf("TOTP acknowledgement expired")
		}
		var keyCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM recovery_keys WHERE user_type='admin' AND user_id=? AND set_id=? AND state='pending_ack'`, adminID, setID).Scan(&keyCount); err != nil {
			return err
		}
		if keyCount != 10 {
			return fmt.Errorf("pending recovery-key set is invalid")
		}
		result, err := tx.ExecContext(ctx, `UPDATE recovery_acknowledgements SET used_at = ? WHERE id_hash = ? AND user_type = 'admin' AND user_id = ? AND used_at IS NULL AND expires_at > ?`, time.Now().UTC().Unix(), ackHash, adminID, time.Now().UTC().Unix())
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			if err != nil {
				return err
			}
			return fmt.Errorf("invalid TOTP acknowledgement")
		}
		result, err = tx.ExecContext(ctx, `UPDATE totp_secrets SET state = 'active', pending_expires_at = NULL WHERE id = ? AND user_type = 'admin' AND user_id = ? AND state = 'pending_ack'`, credentialID, adminID)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			if err != nil {
				return err
			}
			return sql.ErrNoRows
		}
		if _, err := tx.ExecContext(ctx, `UPDATE recovery_keys SET state = 'active' WHERE user_type = 'admin' AND user_id = ? AND set_id = ? AND state = 'pending_ack'`, adminID, setID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type = 'admin' AND user_id = ? AND set_id <> ? AND state = 'active'`, adminID, setID)
		return err
	})
}

// VerifyAdminTOTP checks a TOTP code or consumes a one-time recovery key.
func VerifyAdminTOTP(db *database.Store, adminID int64, code string, useRecoveryKey bool) (bool, error) {
	if useRecoveryKey {
		return consumeAdminRecoveryKey(db, adminID, code)
	}
	var sealed sql.NullString
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		`SELECT secret FROM totp_secrets WHERE user_type = 'admin' AND user_id = ? AND state = 'active'`, adminID).Scan(&sealed)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil || !sealed.Valid {
		return false, err
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return false, fmt.Errorf("encryption key is not configured")
	}
	secret, err := decryptAdminTOTPSecret(cfg.Server.Security.EncryptionKey, sealed.String)
	if err != nil {
		return false, err
	}
	return util.VerifyTOTP(secret, code)
}

func decryptAdminTOTPSecret(currentKey, sealed string) (string, error) {
	secret, _, err := util.DecryptAtRestGrace(currentKey, sealed)
	if err != nil {
		log.Printf("SECURITY event=security.decrypt_failed resource=admin_totp_secret")
	}
	return secret, err
}

// DisableAdminTOTP removes the encrypted secret and invalidates every recovery key.
func DisableAdminTOTP(db *database.Store, adminID int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	return database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		var activePasskeys int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM passkeys WHERE user_type='admin' AND user_id=? AND state='active'`, adminID).Scan(&activePasskeys); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type = 'admin' AND user_id = ?`, adminID); err != nil {
			return err
		}
		if activePasskeys == 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type = 'admin' AND user_id = ?`, adminID); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM totp_secrets WHERE user_type = 'admin' AND user_id = ?`, adminID)
		return err
	})
}

// ResetPrimaryAdminMFA removes every registered MFA factor and recovery proof
// for the active primary admin while leaving accounts, sessions, and tokens intact.
func ResetPrimaryAdminMFA(ctx context.Context, db *database.Store) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, database.TimeoutWrite)
	defer cancel()
	adminID := int64(0)
	err := database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT id FROM admins WHERE is_super_admin = 1 AND is_active = 1 ORDER BY id LIMIT 1`).Scan(&adminID); err != nil {
			return err
		}
		for _, query := range []string{
			`DELETE FROM recovery_acknowledgements WHERE user_type = 'admin' AND user_id = ?`,
			`DELETE FROM recovery_keys WHERE user_type = 'admin' AND user_id = ?`,
			`DELETE FROM passkeys WHERE user_type = 'admin' AND user_id = ?`,
			`DELETE FROM totp_secrets WHERE user_type = 'admin' AND user_id = ?`,
		} {
			if _, err := tx.ExecContext(ctx, query, adminID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return adminID, nil
}

// RegenerateAdminRecoveryKeys replaces all existing codes after caller verification.
func RegenerateAdminRecoveryKeys(db *database.Store, adminID int64) ([]string, error) {
	keys, hashes, err := generateAdminRecoveryKeys()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	err = database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		var enabled bool
		if err := tx.QueryRowContext(ctx, `SELECT CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type = 'admin' AND user_id = ? AND state = 'active') THEN 1 ELSE 0 END`, adminID).Scan(&enabled); err != nil || !enabled {
			if err != nil {
				return err
			}
			return sql.ErrNoRows
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type = 'admin' AND user_id = ?`, adminID); err != nil {
			return err
		}
		setID, err := GenerateSessionID()
		if err != nil {
			return err
		}
		for _, hash := range hashes {
			if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_keys (user_type, user_id, set_id, key_hash, state, created_at) VALUES ('admin', ?, ?, ?, 'active', ?)`, adminID, setID, hash, time.Now().UTC().Unix()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return keys, nil
}

func consumeAdminRecoveryKey(db *database.Store, adminID int64, code string) (bool, error) {
	code = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(code), " ", ""))
	plain := strings.ReplaceAll(code, "-", "")
	if len(plain) != 12 {
		return false, nil
	}
	code = plain[:8] + "-" + plain[8:]
	result, err := database.ExecContext(context.Background(), db, database.TimeoutWrite,
		`UPDATE recovery_keys SET used_at = ? WHERE user_type = 'admin' AND user_id = ? AND state = 'active' AND key_hash = ? AND used_at IS NULL`, time.Now().UTC().Unix(), adminID, HashAPIToken(code))
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func generateAdminRecoveryKeys() ([]string, []string, error) {
	keys, hashes := make([]string, 10), make([]string, 10)
	for i := range keys {
		raw := make([]byte, 6)
		if _, err := rand.Read(raw); err != nil {
			return nil, nil, err
		}
		hexKey := hex.EncodeToString(raw)
		keys[i] = hexKey[:8] + "-" + hexKey[8:]
		hashes[i] = HashAPIToken(keys[i])
	}
	return keys, hashes, nil
}
