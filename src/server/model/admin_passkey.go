package model

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
)

// AdminPasskey is the server-admin counterpart to UserPasskey. The on-disk
// shape is identical so the same WebAuthn ceremony helpers can be reused;
// only the storage location (server.db vs users.db) differs because admins
// live in server.db per AI.md PART 22.
type AdminPasskey struct {
	ID              string     `json:"id"`
	StoredID        string     `json:"-"`
	PendingAck      bool       `json:"-"`
	AdminID         int64      `json:"admin_id"`
	CredentialID    string     `json:"credential_id"`
	PublicKey       string     `json:"public_key"`
	AAGUID          string     `json:"aaguid,omitempty"`
	SignCount       uint32     `json:"sign_count"`
	Name            string     `json:"name"`
	TransportJSON   string     `json:"-"`
	AttestationType string     `json:"attestation_type,omitempty"`
	BackupEligible  bool       `json:"backup_eligible"`
	BackupState     bool       `json:"backup_state"`
	CreatedAt       time.Time  `json:"created_at"`
	LastUsedAt      *time.Time `json:"last_used_at,omitempty"`
}

type AdminPasskeyModel struct {
	Store  *database.Store
	testDB *sql.DB
}

var ErrInvalidAdminPasskeyName = errors.New("invalid admin passkey name")

// getDB returns the users.db handle this model was constructed with. The only
// table AdminPasskeyModel touches (passkeys) is declared in
// database.UsersSchema, so the injected handle is the correct database for
// every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global server handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *AdminPasskeyModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

func (m *AdminPasskeyModel) scanPasskey(rowScanner interface {
	Scan(dest ...interface{}) error
}) (*AdminPasskey, error) {
	// created_at and last_used_at are scanned as raw driver values and resolved
	// with parseStoredTimestamp rather than scanned into time.Time/sql.NullTime.
	// A row written before this project standardised on canonical UTC text holds
	// the local-zone time.Time.String() form, which database/sql cannot convert
	// to a time.Time - every passkey listing failed with a scan error.
	var (
		passkey         AdminPasskey
		storedCreatedAt interface{}
		storedLastUsed  interface{}
		transportRaw    sql.NullString
		signCount       int64
	)

	var storedID string
	if err := rowScanner.Scan(
		&storedID,
		&passkey.AdminID,
		&passkey.CredentialID,
		&passkey.PublicKey,
		&passkey.AAGUID,
		&signCount,
		&passkey.Name,
		&transportRaw,
		&passkey.AttestationType,
		&passkey.BackupEligible,
		&passkey.BackupState,
		&storedCreatedAt,
		&storedLastUsed,
	); err != nil {
		return nil, err
	}
	passkey.StoredID = storedID

	if transportRaw.Valid {
		passkey.TransportJSON = transportRaw.String
	}
	passkey.SignCount = uint32(signCount)
	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		passkey.CreatedAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedLastUsed); ok {
		passkey.LastUsedAt = &parsed
	}

	return &passkey, nil
}

func (m *AdminPasskeyModel) ListByAdminID(adminID int64) (passkeys []*AdminPasskey, retErr error) {
	if err := m.expirePendingAdminPasskeys(adminID); err != nil {
		return nil, err
	}
	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, user_id, credential_id, public_key, COALESCE(aaguid, ''), sign_count, name,
		       COALESCE(transport, '[]'), COALESCE(attestation_type, ''), backup_eligible, backup_state,
		       created_at, last_used_at
		FROM passkeys
		WHERE user_type = 'admin' AND user_id = ?
		ORDER BY created_at ASC, id ASC
	`, adminID)
	if err != nil {
		return nil, fmt.Errorf("failed to query admin passkeys: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()

	passkeys = make([]*AdminPasskey, 0)
	for rows.Next() {
		passkey, err := m.scanPasskey(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan admin passkey: %w", err)
		}
		if err := m.ensureAdminPasskeyMetadata(passkey); err != nil {
			return nil, fmt.Errorf("failed to load admin passkey metadata: %w", err)
		}
		passkeys = append(passkeys, passkey)
	}

	return passkeys, nil
}

func (m *AdminPasskeyModel) expirePendingAdminPasskeys(adminID int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	return database.WithTransaction(ctx, m.getDB(), func(tx *sql.Tx) error {
		now := time.Now().UTC().Unix()
		if _, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE user_type='admin' AND user_id=? AND state='pending_ack' AND id IN (SELECT credential_id FROM recovery_acknowledgements WHERE user_type='admin' AND user_id=? AND credential_kind='passkey' AND used_at IS NULL AND expires_at<=?)`, adminID, adminID, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type='admin' AND user_id=? AND state='pending_ack' AND created_at<=?`, adminID, now-int64((15*time.Minute).Seconds())); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type='admin' AND user_id=? AND used_at IS NULL AND expires_at<=?`, adminID, now)
		return err
	})
}

func ClearPendingAdminPasskey(db *database.Store, adminID int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	return database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE user_type='admin' AND user_id=? AND state='pending_ack'`, adminID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type='admin' AND user_id=?`, adminID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type='admin' AND user_id=? AND state='pending_ack'`, adminID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM totp_secrets WHERE user_type='admin' AND user_id=? AND state <> 'active'`, adminID)
		return err
	})
}

func (m *AdminPasskeyModel) ensureAdminPasskeyMetadata(passkey *AdminPasskey) error {
	var passkeyState string
	publicID, err := EnsurePasskeyPublicID(m.getDB(), passkey.StoredID)
	if err != nil {
		return err
	}
	passkey.ID = publicID
	err = database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect,
		`SELECT state FROM passkeys WHERE id = ? AND user_type = 'admin'`, passkey.StoredID).Scan(&passkeyState)
	if err == nil {
		passkey.PendingAck = passkeyState == "pending_ack"
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

func (m *AdminPasskeyModel) CountByAdminID(adminID int64) (int, error) {
	var count int
	if err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM passkeys p WHERE p.user_type = 'admin' AND p.user_id = ? AND p.state='active'`, adminID).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count admin passkeys: %w", err)
	}

	return count, nil
}

func (m *AdminPasskeyModel) HasPasskeys(adminID int64) (bool, error) {
	count, err := m.CountByAdminID(adminID)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func (m *AdminPasskeyModel) ListCredentialsByAdminID(adminID int64) ([]webauthn.Credential, error) {
	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT p.id, p.user_id, p.credential_id, p.public_key, COALESCE(p.aaguid, ''), p.sign_count, p.name,
		       COALESCE(p.transport, '[]'), COALESCE(p.attestation_type, ''), p.backup_eligible, p.backup_state,
	       p.created_at, p.last_used_at
	FROM passkeys p
	WHERE p.user_type = 'admin' AND p.user_id = ? AND p.state = 'active'
	ORDER BY p.created_at ASC, p.id ASC`, adminID)
	if err != nil {
		return nil, fmt.Errorf("failed to query active admin passkeys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	passkeys := make([]*AdminPasskey, 0)
	for rows.Next() {
		passkey, err := m.scanPasskey(rows)
		if err != nil {
			return nil, err
		}
		if err := m.ensureAdminPasskeyMetadata(passkey); err != nil {
			return nil, err
		}
		passkeys = append(passkeys, passkey)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	credentials := make([]webauthn.Credential, 0, len(passkeys))
	for _, passkey := range passkeys {
		credentialID, err := decodePasskeyBytes(passkey.CredentialID)
		if err != nil {
			return nil, err
		}
		publicKey, err := decodePasskeyBytes(passkey.PublicKey)
		if err != nil {
			return nil, err
		}
		aaguid, err := decodePasskeyBytes(passkey.AAGUID)
		if err != nil {
			return nil, err
		}
		transports, err := unmarshalPasskeyTransport(passkey.TransportJSON)
		if err != nil {
			return nil, err
		}

		credentials = append(credentials, webauthn.Credential{
			ID:              credentialID,
			PublicKey:       publicKey,
			AttestationType: passkey.AttestationType,
			Transport:       transports,
			Flags: webauthn.CredentialFlags{
				BackupEligible: passkey.BackupEligible,
				BackupState:    passkey.BackupState,
			},
			Authenticator: webauthn.Authenticator{
				AAGUID:    aaguid,
				SignCount: passkey.SignCount,
			},
		})
	}

	return credentials, nil
}

func (m *AdminPasskeyModel) CreateAdminPasskey(adminID int64, name string, credential *webauthn.Credential) (*AdminPasskey, error) {
	transportJSON, err := marshalPasskeyTransport(credential.Transport)
	if err != nil {
		return nil, err
	}

	// created_at is bound as canonical UTC text rather than left to
	// CURRENT_TIMESTAMP, which is SQLite UTC text on one backend and a
	// server-zone timestamp on another. The bind parameter sits in the position
	// CURRENT_TIMESTAMP occupied, so it is the last value in the argument list.
	legacyID, err := PasskeyIDColumnIsInteger(m.getDB())
	if err != nil {
		return nil, err
	}
	storedID := uuid.NewString()
	insertSQL := `
		INSERT INTO passkeys (
			id, user_type, user_id, credential_id, public_key, aaguid, sign_count, name, transport,
			attestation_type, backup_eligible, backup_state, created_at, last_used_at
		)
		VALUES (?, 'admin', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)`
	args := []interface{}{storedID, adminID, encodePasskeyBytes(credential.ID), encodePasskeyBytes(credential.PublicKey), encodePasskeyBytes(credential.Authenticator.AAGUID), credential.Authenticator.SignCount, name, transportJSON, credential.AttestationType, credential.Flags.BackupEligible, credential.Flags.BackupState, sqlTimestamp(time.Now())}
	if legacyID {
		insertSQL = `INSERT INTO passkeys (user_type,user_id,credential_id,public_key,aaguid,sign_count,name,transport,attestation_type,backup_eligible,backup_state,created_at,last_used_at) VALUES ('admin',?,?,?,?,?,?,?,?,?,?,?,NULL)`
		args = []interface{}{adminID, encodePasskeyBytes(credential.ID), encodePasskeyBytes(credential.PublicKey), encodePasskeyBytes(credential.Authenticator.AAGUID), credential.Authenticator.SignCount, name, transportJSON, credential.AttestationType, credential.Flags.BackupEligible, credential.Flags.BackupState, sqlTimestamp(time.Now())}
	}
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, insertSQL,
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to store admin passkey: %w", err)
	}

	if legacyID {
		id, err := result.LastInsertId()
		if err != nil {
			return nil, fmt.Errorf("failed to load admin passkey id: %w", err)
		}
		storedID = fmt.Sprint(id)
	}

	row := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, user_id, credential_id, public_key, COALESCE(aaguid, ''), sign_count, name,
		       COALESCE(transport, '[]'), COALESCE(attestation_type, ''), backup_eligible, backup_state,
		       created_at, last_used_at
		FROM passkeys
		WHERE id = ?
	`, storedID)

	passkey, err := m.scanPasskey(row)
	if err != nil {
		return nil, fmt.Errorf("failed to reload admin passkey: %w", err)
	}
	if err := m.ensureAdminPasskeyMetadata(passkey); err != nil {
		return nil, err
	}

	return passkey, nil
}

func (m *AdminPasskeyModel) UpdateCredential(adminID int64, credential *webauthn.Credential) error {
	transportJSON, err := marshalPasskeyTransport(credential.Transport)
	if err != nil {
		return err
	}

	// last_used_at becomes a bound parameter in the position CURRENT_TIMESTAMP
	// held, so its value is passed second - immediately after sign_count and
	// before transport - to keep the argument order matching the SET list.
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE passkeys
		SET sign_count = ?, last_used_at = ?, transport = ?, attestation_type = ?,
		    backup_eligible = ?, backup_state = ?, aaguid = ?
		WHERE user_type = 'admin' AND user_id = ? AND credential_id = ?
	`,
		credential.Authenticator.SignCount,
		sqlTimestamp(time.Now()),
		transportJSON,
		credential.AttestationType,
		credential.Flags.BackupEligible,
		credential.Flags.BackupState,
		encodePasskeyBytes(credential.Authenticator.AAGUID),
		adminID,
		encodePasskeyBytes(credential.ID),
	)
	if err != nil {
		return fmt.Errorf("failed to update admin passkey: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to inspect admin passkey update: %w", err)
	}
	if rowsAffected == 0 {
		return fmt.Errorf("passkey not found")
	}

	return nil
}

func (m *AdminPasskeyModel) DeleteByID(adminID int64, publicID string) error {
	storedID, err := LookupPasskeyStoredID(m.getDB(), publicID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	return database.WithTransaction(ctx, m.getDB(), func(tx *sql.Tx) error {
		var pending bool
		if err := tx.QueryRowContext(ctx, `SELECT state='pending_ack' FROM passkeys WHERE id=? AND user_type='admin' AND user_id=?`, storedID, adminID).Scan(&pending); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE id=? AND user_type='admin' AND user_id=?`, storedID, adminID)
		if err != nil {
			return fmt.Errorf("failed to delete admin passkey: %w", err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("passkey not found")
		}
		if pending {
			if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type='admin' AND user_id=? AND credential_kind='passkey' AND credential_id=?`, adminID, storedID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type='admin' AND user_id=? AND state='pending_ack'`, adminID); err != nil {
				return err
			}
		}
		return nil
	})
}

func (m *AdminPasskeyModel) FindByPublicID(adminID int64, publicID string) (*AdminPasskey, error) {
	storedID, err := LookupPasskeyStoredID(m.getDB(), publicID)
	if err != nil {
		return nil, err
	}
	row := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT p.id, p.user_id, p.credential_id, p.public_key, COALESCE(p.aaguid, ''), p.sign_count, p.name,
		       COALESCE(p.transport, '[]'), COALESCE(p.attestation_type, ''), p.backup_eligible, p.backup_state,
	       p.created_at, p.last_used_at
	FROM passkeys p
	WHERE p.user_type = 'admin' AND p.user_id = ? AND p.id = ?`, adminID, storedID)
	passkey, err := m.scanPasskey(row)
	if err != nil {
		return nil, err
	}
	passkey.ID = publicID
	passkey.StoredID = storedID
	return passkey, nil
}

func (m *AdminPasskeyModel) RenameByPublicID(adminID int64, publicID, name string) (*AdminPasskey, error) {
	name = strings.TrimSpace(name)
	runes := []rune(name)
	if len(runes) == 0 || len(runes) > 64 {
		return nil, ErrInvalidAdminPasskeyName
	}
	for _, r := range runes {
		if r < 0x20 || r == 0x7f {
			return nil, ErrInvalidAdminPasskeyName
		}
	}
	storedID, err := LookupPasskeyStoredID(m.getDB(), publicID)
	if err != nil {
		return nil, sql.ErrNoRows
	}
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite,
		`UPDATE passkeys SET name = ? WHERE id = ? AND user_type = 'admin' AND user_id = ?`, name, storedID, adminID)
	if err != nil {
		return nil, err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		if err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	return m.FindByPublicID(adminID, publicID)
}

func PrepareAdminPasskeyAcknowledgement(db *database.Store, adminID int64, passkeyID string) ([]string, string, error) {
	keys, hashes, err := generateAdminRecoveryKeys()
	if err != nil {
		return nil, "", err
	}
	ack := make([]byte, 32)
	if _, err := rand.Read(ack); err != nil {
		return nil, "", err
	}
	ackID := hex.EncodeToString(ack)
	setID := hex.EncodeToString(ack[:16])
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	err = database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE user_type='admin' AND user_id=? AND state='pending_ack' AND id<>?`, adminID, passkeyID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type = 'admin' AND user_id = ?`, adminID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM totp_secrets WHERE user_type='admin' AND user_id=? AND state <> 'active'`, adminID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type='admin' AND user_id=? AND state='pending_ack'`, adminID); err != nil {
			return err
		}
		expires := time.Now().Add(15 * time.Minute).UTC().Unix()
		for _, hash := range hashes {
			if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_keys (user_type, user_id, set_id, key_hash, state, created_at) VALUES ('admin', ?, ?, ?, 'pending_ack', ?)`, adminID, setID, hash, expires); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE passkeys SET state='pending_ack', pending_expires_at=? WHERE id=? AND user_type='admin' AND user_id=?`, expires, passkeyID, adminID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO recovery_acknowledgements (id_hash, user_type, user_id, credential_kind, credential_id, set_id, expires_at) VALUES (?, 'admin', ?, 'passkey', ?, ?, ?)`, HashAPIToken(ackID), adminID, passkeyID, setID, expires)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	return keys, ackID, nil
}

func AcknowledgeAdminPasskey(db *database.Store, adminID int64, acknowledgementID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	ackHash := HashAPIToken(acknowledgementID)
	var passkeyID, setID string
	var expires int64
	if err := database.QueryRowContext(ctx, db, database.TimeoutSimpleSelect, `SELECT credential_id, set_id, expires_at FROM recovery_acknowledgements WHERE user_type='admin' AND user_id=? AND credential_kind='passkey' AND id_hash=? AND used_at IS NULL`, adminID, ackHash).Scan(&passkeyID, &setID, &expires); err != nil {
		return err
	}
	if expires <= time.Now().UTC().Unix() {
		err := database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE id=? AND user_type='admin' AND user_id=? AND state='pending_ack'`, passkeyID, adminID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM passkey_public_ids WHERE passkey_id=?`, passkeyID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type='admin' AND user_id=? AND set_id=? AND state='pending_ack'`, adminID, setID); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE id_hash=? AND used_at IS NULL`, ackHash)
			return err
		})
		if err != nil {
			return err
		}
		return fmt.Errorf("acknowledgement expired")
	}
	return database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		var state string
		var pendingExpiry sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT state, pending_expires_at FROM passkeys WHERE id=? AND user_type='admin' AND user_id=?`, passkeyID, adminID).Scan(&state, &pendingExpiry); err != nil {
			return err
		}
		if state != "pending_ack" || !pendingExpiry.Valid || pendingExpiry.Int64 != expires || expires <= time.Now().UTC().Unix() {
			return fmt.Errorf("acknowledgement expired")
		}
		var keyCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM recovery_keys WHERE user_type='admin' AND user_id=? AND set_id=? AND state='pending_ack'`, adminID, setID).Scan(&keyCount); err != nil {
			return err
		}
		if keyCount != 10 {
			return fmt.Errorf("pending recovery-key set is invalid")
		}
		result, err := tx.ExecContext(ctx, `UPDATE recovery_acknowledgements SET used_at=? WHERE id_hash=? AND user_type='admin' AND user_id=? AND used_at IS NULL AND expires_at>?`, time.Now().UTC().Unix(), ackHash, adminID, time.Now().UTC().Unix())
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			if err != nil {
				return err
			}
			return fmt.Errorf("invalid acknowledgement")
		}
		result, err = tx.ExecContext(ctx, `UPDATE passkeys SET state='active', pending_expires_at=NULL WHERE id=? AND user_type='admin' AND user_id=? AND state='pending_ack'`, passkeyID, adminID)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			if err != nil {
				return err
			}
			return sql.ErrNoRows
		}
		if _, err := tx.ExecContext(ctx, `UPDATE recovery_keys SET state='active' WHERE user_type='admin' AND user_id=? AND set_id=? AND state='pending_ack'`, adminID, setID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type='admin' AND user_id=? AND set_id<>? AND state='active'`, adminID, setID)
		return err
	})
}

// AdminPasskeyUserHandlePrefix is prepended to the admin ID to form the
// WebAuthn user handle for admin passkeys, mirroring the `usr:` prefix used
// for regular users so the two sides cannot be confused at verify time.
const AdminPasskeyUserHandlePrefix = "adm:"
