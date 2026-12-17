package model

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/util"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
)

type UserPasskey struct {
	ID              string     `json:"id"`
	StoredID        string     `json:"-"`
	PendingAck      bool       `json:"pending_ack,omitempty"`
	UserID          int64      `json:"-"`
	CredentialID    string     `json:"-"`
	PublicKey       string     `json:"-"`
	AAGUID          string     `json:"-"`
	SignCount       uint32     `json:"-"`
	Name            string     `json:"name"`
	TransportJSON   string     `json:"-"`
	AttestationType string     `json:"-"`
	BackupEligible  bool       `json:"-"`
	BackupState     bool       `json:"-"`
	RPID            string     `json:"-"`
	CredentialJSON  string     `json:"-"`
	CreatedAt       time.Time  `json:"created_at"`
	LastUsedAt      *time.Time `json:"last_used_at,omitempty"`
}

func DefaultPasskeyRPID() (string, error) {
	resolved, ok := util.BuildStartupURL("")
	if !ok {
		return "", errors.New("startup URL is unresolved")
	}
	parsed, err := url.Parse(resolved)
	if err != nil || parsed.Hostname() == "" || net.ParseIP(parsed.Hostname()) != nil {
		return "", errors.New("startup URL does not have a valid passkey hostname")
	}
	return parsed.Hostname(), nil
}

// EnsureWebAuthnUserHandle returns the stable per-account handle for one RP.
func EnsureWebAuthnUserHandle(db *database.Store, userType string, userID int64, rpID string) ([]byte, error) {
	if db == nil || (userType != "admin" && userType != "user") || userID <= 0 || strings.TrimSpace(rpID) == "" {
		return nil, errors.New("invalid WebAuthn account scope")
	}
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	var stored string
	err := database.QueryRowContext(ctx, db, database.TimeoutSimpleSelect,
		`SELECT user_handle FROM webauthn_users WHERE user_type=? AND user_id=? AND rp_id=?`, userType, userID, rpID).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		stored = base64.RawURLEncoding.EncodeToString(raw)
		_, err = database.ExecContext(ctx, db, database.TimeoutWrite,
			`INSERT INTO webauthn_users (user_type,user_id,rp_id,user_handle) VALUES (?,?,?,?)`, userType, userID, rpID, stored)
		if err != nil {
			if lookupErr := database.QueryRowContext(ctx, db, database.TimeoutSimpleSelect,
				`SELECT user_handle FROM webauthn_users WHERE user_type=? AND user_id=? AND rp_id=?`, userType, userID, rpID).Scan(&stored); lookupErr != nil {
				return nil, fmt.Errorf("create WebAuthn user handle: %w", err)
			}
		}
	} else if err != nil {
		return nil, fmt.Errorf("load WebAuthn user handle: %w", err)
	}
	handle, err := base64.RawURLEncoding.DecodeString(stored)
	if err != nil || len(handle) != 32 {
		return nil, errors.New("stored WebAuthn user handle is invalid")
	}
	return handle, nil
}

func ensureWebAuthnUserHandleTx(ctx context.Context, tx *sql.Tx, userType string, userID int64, rpID string) ([]byte, error) {
	var stored string
	err := tx.QueryRowContext(ctx, `SELECT user_handle FROM webauthn_users WHERE user_type=? AND user_id=? AND rp_id=?`, userType, userID, rpID).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		stored = base64.RawURLEncoding.EncodeToString(raw)
		if _, err := tx.ExecContext(ctx, `INSERT INTO webauthn_users (user_type,user_id,rp_id,user_handle) VALUES (?,?,?,?)`, userType, userID, rpID, stored); err != nil {
			if lookupErr := tx.QueryRowContext(ctx, `SELECT user_handle FROM webauthn_users WHERE user_type=? AND user_id=? AND rp_id=?`, userType, userID, rpID).Scan(&stored); lookupErr != nil {
				return nil, err
			}
		}
	} else if err != nil {
		return nil, err
	}
	handle, err := base64.RawURLEncoding.DecodeString(stored)
	if err != nil || len(handle) != 32 {
		return nil, errors.New("stored WebAuthn user handle is invalid")
	}
	return handle, nil
}

// EnsurePasskeyPublicID returns the opaque UUID for a stored passkey ID. New
// canonical UUID primary keys are their own public IDs. Older installations
// keep their original key type and receive a stable additive mapping.
func EnsurePasskeyPublicID(db *database.Store, storedID string) (string, error) {
	storedID = strings.TrimSpace(storedID)
	if storedID == "" {
		return "", errors.New("stored passkey ID is empty")
	}
	if parsed, err := uuid.Parse(storedID); err == nil && parsed.String() == strings.ToLower(storedID) {
		return parsed.String(), nil
	}
	var publicID string
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		`SELECT public_id FROM passkey_public_ids WHERE passkey_id = ?`, storedID).Scan(&publicID)
	if err == nil {
		return publicID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	publicID = uuid.NewString()
	if _, err := database.ExecContext(context.Background(), db, database.TimeoutWrite,
		`INSERT INTO passkey_public_ids (passkey_id, public_id) VALUES (?, ?)`, storedID, publicID); err != nil {
		// A concurrent list may have installed the same mapping first.
		if lookupErr := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
			`SELECT public_id FROM passkey_public_ids WHERE passkey_id = ?`, storedID).Scan(&publicID); lookupErr == nil {
			return publicID, nil
		}
		return "", fmt.Errorf("store passkey public ID mapping: %w", err)
	}
	return publicID, nil
}

// LookupPasskeyStoredID resolves an opaque passkey UUID without accepting a
// credential ID or exposing the database's legacy key shape.
func LookupPasskeyStoredID(db *database.Store, publicID string) (string, error) {
	parsed, err := uuid.Parse(strings.TrimSpace(publicID))
	if err != nil || parsed.String() != strings.ToLower(strings.TrimSpace(publicID)) {
		return "", sql.ErrNoRows
	}
	var storedID string
	err = database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		`SELECT passkey_id FROM passkey_public_ids WHERE public_id = ?`, parsed.String()).Scan(&storedID)
	if err == nil {
		return storedID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	// In a fresh database the primary key itself is the public UUID.
	err = database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		`SELECT id FROM passkeys WHERE id = ?`, parsed.String()).Scan(&storedID)
	if err != nil {
		return "", err
	}
	return storedID, nil
}

// PasskeyIDColumnIsInteger reports whether this database preserves an older
// integer passkeys.id primary key. New/text-key databases insert UUID IDs.
func PasskeyIDColumnIsInteger(db *database.Store) (bool, error) {
	if db == nil || db.DB() == nil {
		return false, errors.New("passkey database is unavailable")
	}
	dialect := strings.ToLower(strings.TrimSpace(db.Dialect()))
	if dialect == "" || dialect == "sqlite" {
		rows, err := db.DB().Query(`PRAGMA table_info(passkeys)`)
		if err != nil {
			return false, err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var sequence int
			var name, dataType string
			var notNull, primaryKey int
			var defaultValue interface{}
			if err := rows.Scan(&sequence, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
				return false, err
			}
			if strings.EqualFold(name, "id") {
				typeName := strings.ToLower(dataType)
				return strings.Contains(typeName, "int") || typeName == "serial" || typeName == "bigserial", nil
			}
		}
		if err := rows.Err(); err != nil {
			return false, err
		}
		return false, errors.New("passkeys.id column is missing")
	}
	table := database.RemoteDatabaseTablePrefix(db.DB()) + "passkeys"
	query := `SELECT data_type FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = 'id'`
	switch dialect {
	case "mysql", "mariadb":
		query = `SELECT data_type FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = 'id'`
	case "mssql":
		query = `SELECT data_type FROM INFORMATION_SCHEMA.COLUMNS WHERE table_name = ? AND column_name = 'id'`
	}
	var dataType string
	if err := db.DB().QueryRow(query, table).Scan(&dataType); err != nil {
		return false, err
	}
	typeName := strings.ToLower(dataType)
	return strings.Contains(typeName, "int") || typeName == "serial" || typeName == "bigserial", nil
}

// ErrPasskeyAcknowledgementExpired indicates that pending passkey enrollment
// was discarded because recovery-key storage was not acknowledged in time.
var ErrPasskeyAcknowledgementExpired = errors.New("passkey recovery acknowledgement expired")

const userPasskeyPendingTTL = 15 * time.Minute

func (m *UserPasskeyModel) expirePendingPasskeys(userID int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	integerID, err := PasskeyIDColumnIsInteger(m.getDB())
	if err != nil {
		return err
	}
	return database.WithTransaction(ctx, m.getDB(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT credential_id, set_id FROM recovery_acknowledgements WHERE user_type = 'user' AND user_id = ? AND credential_kind = 'passkey' AND used_at IS NULL AND expires_at <= ?`, userID, time.Now().UTC().Unix())
		if err != nil {
			return err
		}
		type expiredPasskey struct{ id, setID string }
		var storedIDs []expiredPasskey
		for rows.Next() {
			var value expiredPasskey
			if err := rows.Scan(&value.id, &value.setID); err != nil {
				_ = rows.Close()
				return err
			}
			storedIDs = append(storedIDs, value)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, value := range storedIDs {
			idValue, err := storedPasskeyIDValue(integerID, value.id)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE id = ? AND user_type = 'user' AND user_id = ?`, idValue, userID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM passkey_public_ids WHERE passkey_id = ?`, value.id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type = 'user' AND user_id = ? AND set_id = ? AND state = 'pending_ack'`, userID, value.setID); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type = 'user' AND user_id = ? AND credential_kind = 'passkey' AND used_at IS NULL AND expires_at <= ?`, userID, time.Now().UTC().Unix())
		return err
	})
}

func generateUserRecoveryKeys() ([]string, []string, error) {
	keys := make([]string, 10)
	hashes := make([]string, len(keys))
	for index := range keys {
		raw := make([]byte, 6)
		if _, err := rand.Read(raw); err != nil {
			return nil, nil, fmt.Errorf("generate recovery key: %w", err)
		}
		encoded := hex.EncodeToString(raw)
		keys[index] = encoded[:8] + "-" + encoded[8:]
		hashes[index] = HashAPIToken(keys[index])
	}
	return keys, hashes, nil
}

// AcknowledgePendingPasskey activates the passkey bound to acknowledgementID
// and installs its recovery-key hashes atomically.
func (m *UserPasskeyModel) AcknowledgePendingPasskey(userID int64, acknowledgementID string) error {
	if strings.TrimSpace(acknowledgementID) == "" {
		return errors.New("recovery acknowledgement is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	integerID, err := PasskeyIDColumnIsInteger(m.getDB())
	if err != nil {
		return err
	}
	var storedID, setID string
	var expiresAt int64
	if err := database.QueryRowContext(ctx, m.getDB(), database.TimeoutSimpleSelect, `SELECT credential_id, set_id, expires_at FROM recovery_acknowledgements WHERE user_type = 'user' AND user_id = ? AND credential_kind = 'passkey' AND id_hash = ? AND used_at IS NULL`, userID, HashAPIToken(acknowledgementID)).Scan(&storedID, &setID, &expiresAt); err != nil {
		return err
	}
	if expiresAt <= time.Now().UTC().Unix() {
		idValue, err := storedPasskeyIDValue(integerID, storedID)
		if err != nil {
			return err
		}
		if err := database.WithTransaction(ctx, m.getDB(), func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE id=? AND user_type='user' AND user_id=? AND state='pending_ack'`, idValue, userID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM passkey_public_ids WHERE passkey_id=?`, storedID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type='user' AND user_id=? AND set_id=? AND state='pending_ack'`, userID, setID); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE id_hash=? AND used_at IS NULL`, HashAPIToken(acknowledgementID))
			return err
		}); err != nil {
			return err
		}
		return ErrPasskeyAcknowledgementExpired
	}
	idValue, err := storedPasskeyIDValue(integerID, storedID)
	if err != nil {
		return err
	}
	err = database.WithTransaction(ctx, m.getDB(), func(tx *sql.Tx) error {
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM passkeys WHERE id = ? AND user_type = 'user' AND user_id = ?`, idValue, userID).Scan(&state); err != nil {
			return err
		}
		if state != "pending_ack" {
			return errors.New("pending passkey was not found")
		}
		var keyCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM recovery_keys WHERE user_type='user' AND user_id=? AND set_id=? AND state='pending_ack'`, userID, setID).Scan(&keyCount); err != nil {
			return err
		}
		if keyCount != 10 {
			return errors.New("pending recovery-key set is invalid")
		}
		result, err := tx.ExecContext(ctx, `UPDATE recovery_acknowledgements SET used_at = ? WHERE user_type = 'user' AND user_id = ? AND credential_kind = 'passkey' AND id_hash = ? AND used_at IS NULL AND expires_at > ?`, time.Now().UTC().Unix(), userID, HashAPIToken(acknowledgementID), time.Now().UTC().Unix())
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			if err != nil {
				return err
			}
			return ErrPasskeyAcknowledgementExpired
		}
		result, err = tx.ExecContext(ctx, `UPDATE passkeys SET state = 'active', pending_expires_at = NULL WHERE id = ? AND user_type = 'user' AND user_id = ? AND state = 'pending_ack'`, idValue, userID)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			if err != nil {
				return err
			}
			return errors.New("pending passkey was not found")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE recovery_keys SET state = 'active' WHERE user_type = 'user' AND user_id = ? AND set_id = ? AND state = 'pending_ack'`, userID, setID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type = 'user' AND user_id = ? AND set_id <> ? AND state = 'active'`, userID, setID)
		return err
	})
	return err
}

// PasskeyStoredIDValue converts a stored key to the argument type expected by
// the installed primary-key column while leaving the public contract opaque.
func PasskeyStoredIDValue(db *database.Store, storedID string) (interface{}, error) {
	integerID, err := PasskeyIDColumnIsInteger(db)
	if err != nil {
		return nil, err
	}
	if !integerID {
		return storedID, nil
	}
	value, err := strconv.ParseInt(storedID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("legacy passkey ID is not an integer: %w", err)
	}
	return value, nil
}

type UserPasskeyModel struct {
	Store  *database.Store
	testDB *sql.DB
}

// getDB returns the users.db handle this model was constructed with. The only
// table UserPasskeyModel touches (passkeys) is declared in
// database.UsersSchema, so the injected handle is the correct database for
// every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global users handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *UserPasskeyModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

func encodePasskeyBytes(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodePasskeyBytes(value string) ([]byte, error) {
	if value == "" {
		return nil, nil
	}

	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("failed to decode stored passkey bytes: %w", err)
	}

	return decoded, nil
}

func marshalPasskeyTransport(transports []protocol.AuthenticatorTransport) (string, error) {
	if len(transports) == 0 {
		return "[]", nil
	}

	encoded := make([]string, 0, len(transports))
	for _, transport := range transports {
		encoded = append(encoded, string(transport))
	}

	payload, err := json.Marshal(encoded)
	if err != nil {
		return "", fmt.Errorf("failed to encode passkey transports: %w", err)
	}

	return string(payload), nil
}

func unmarshalPasskeyTransport(raw string) ([]protocol.AuthenticatorTransport, error) {
	if raw == "" {
		return nil, nil
	}

	var encoded []string
	if err := json.Unmarshal([]byte(raw), &encoded); err != nil {
		return nil, fmt.Errorf("failed to decode passkey transports: %w", err)
	}

	transports := make([]protocol.AuthenticatorTransport, 0, len(encoded))
	for _, transport := range encoded {
		if transport == "" {
			continue
		}
		transports = append(transports, protocol.AuthenticatorTransport(transport))
	}

	return transports, nil
}

func (m *UserPasskeyModel) scanPasskey(rowScanner interface {
	Scan(dest ...interface{}) error
}) (*UserPasskey, error) {
	var (
		passkey         UserPasskey
		storedID        interface{}
		storedCreatedAt interface{}
		storedLastUsed  interface{}
		state           string
		signCount       int64
	)

	if err := rowScanner.Scan(
		&storedID,
		&passkey.UserID,
		&passkey.CredentialID,
		&passkey.PublicKey,
		&passkey.AAGUID,
		&signCount,
		&passkey.Name,
		&passkey.TransportJSON,
		&passkey.RPID,
		&passkey.CredentialJSON,
		&state,
		&storedCreatedAt,
		&storedLastUsed,
	); err != nil {
		return nil, err
	}
	passkey.StoredID = fmt.Sprint(storedID)
	publicID, err := EnsurePasskeyPublicID(m.getDB(), passkey.StoredID)
	if err != nil {
		return nil, fmt.Errorf("resolve passkey public ID: %w", err)
	}
	passkey.ID = publicID
	passkey.PendingAck = state == "pending_ack"
	passkey.SignCount = uint32(signCount)
	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		passkey.CreatedAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedLastUsed); ok {
		passkey.LastUsedAt = &parsed
	}

	return &passkey, nil
}

func (m *UserPasskeyModel) ListByUserID(userID int64) ([]*UserPasskey, error) {
	if err := m.expirePendingPasskeys(userID); err != nil {
		return nil, fmt.Errorf("expire pending passkeys: %w", err)
	}
	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, user_id, credential_id, public_key, COALESCE(aaguid, ''), sign_count, name,
		       COALESCE(transports, '[]'), rp_id, credential_json, state, created_at, last_used
		FROM passkeys
		WHERE user_type = 'user' AND user_id = ?
		ORDER BY created_at ASC, id ASC
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to query passkeys: %w", err)
	}
	defer closeRows(rows)

	passkeys := make([]*UserPasskey, 0)
	for rows.Next() {
		passkey, err := m.scanPasskey(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan passkey: %w", err)
		}
		passkeys = append(passkeys, passkey)
	}

	return passkeys, nil
}

func (m *UserPasskeyModel) CountByUserID(userID int64) (int, error) {
	var count int
	if err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM passkeys WHERE user_type = 'user' AND user_id = ?`, userID).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count passkeys: %w", err)
	}

	return count, nil
}

func (m *UserPasskeyModel) HasPasskeys(userID int64) (bool, error) {
	passkeys, err := m.ListByUserID(userID)
	if err != nil {
		return false, err
	}
	for _, passkey := range passkeys {
		if !passkey.PendingAck {
			return true, nil
		}
	}
	return false, nil
}

func (m *UserPasskeyModel) ListCredentialsByUserID(userID int64) ([]webauthn.Credential, error) {
	rpID, err := DefaultPasskeyRPID()
	if err != nil {
		return nil, err
	}
	return m.ListCredentialsByUserIDForRPID(userID, rpID)
}

func (m *UserPasskeyModel) ListCredentialsByUserIDForRPID(userID int64, rpID string) ([]webauthn.Credential, error) {
	if strings.TrimSpace(rpID) == "" {
		return nil, errors.New("passkey RP ID is required")
	}
	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT credential_json FROM passkeys
		WHERE user_type='user' AND user_id=? AND rp_id=? AND state='active'
		ORDER BY created_at ASC, id ASC
	`, userID, rpID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	credentials := make([]webauthn.Credential, 0)
	for rows.Next() {
		var serialized string
		if err := rows.Scan(&serialized); err != nil {
			return nil, err
		}
		var credential webauthn.Credential
		if err := json.Unmarshal([]byte(serialized), &credential); err != nil || len(credential.ID) == 0 || len(credential.PublicKey) == 0 {
			return nil, errors.New("stored passkey credential is invalid")
		}
		credentials = append(credentials, credential)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return credentials, nil
}

func (m *UserPasskeyModel) CreateUserPasskey(userID int64, name string, credential *webauthn.Credential) (*UserPasskey, error) {
	rpID, err := DefaultPasskeyRPID()
	if err != nil {
		return nil, err
	}
	return m.CreateUserPasskeyForRPID(userID, name, rpID, credential)
}

func (m *UserPasskeyModel) CreateUserPasskeyForRPID(userID int64, name, rpID string, credential *webauthn.Credential) (*UserPasskey, error) {
	transportJSON, err := marshalPasskeyTransport(credential.Transport)
	if err != nil {
		return nil, err
	}
	if _, err := EnsureWebAuthnUserHandle(m.getDB(), "user", userID, rpID); err != nil {
		return nil, err
	}
	integerID, err := PasskeyIDColumnIsInteger(m.getDB())
	if err != nil {
		return nil, err
	}
	storedID, err := insertUserPasskey(context.Background(), m.getDB().DB(), userID, name, rpID, credential, transportJSON, integerID)
	if err != nil {
		return nil, fmt.Errorf("failed to store passkey: %w", err)
	}
	return m.loadByStoredID(storedID)
}

type passkeyExecer interface {
	ExecContext(context.Context, string, ...interface{}) (sql.Result, error)
}

func insertUserPasskey(ctx context.Context, execer passkeyExecer, userID int64, name, rpID string, credential *webauthn.Credential, transportJSON string, integerID bool) (string, error) {
	credentialJSON, err := json.Marshal(credential)
	if err != nil {
		return "", fmt.Errorf("serialize WebAuthn credential: %w", err)
	}
	args := []interface{}{
		userID,
		encodePasskeyBytes(credential.ID),
		name,
		encodePasskeyBytes(credential.PublicKey),
		credential.Authenticator.SignCount,
		transportJSON,
		encodePasskeyBytes(credential.Authenticator.AAGUID),
		rpID,
		string(credentialJSON),
	}
	query := `INSERT INTO passkeys (
		user_type, user_id, credential_id, name, public_key, sign_count, transports, aaguid, rp_id, credential_json
	) VALUES ('user', ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	if !integerID {
		storedID := uuid.NewString()
		query = `INSERT INTO passkeys (
			id, user_type, user_id, credential_id, name, public_key, sign_count, transports, aaguid, rp_id, credential_json
		) VALUES (?, 'user', ?, ?, ?, ?, ?, ?, ?, ?, ?)`
		args = append([]interface{}{storedID}, args...)
		if _, err := execer.ExecContext(ctx, query, args...); err != nil {
			return "", err
		}
		return storedID, nil
	}
	result, err := execer.ExecContext(ctx, query, args...)
	if err != nil {
		return "", err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(id, 10), nil
}

func (m *UserPasskeyModel) loadByStoredID(storedID string) (*UserPasskey, error) {
	idValue, err := PasskeyStoredIDValue(m.getDB(), storedID)
	if err != nil {
		return nil, err
	}
	row := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, user_id, credential_id, public_key, COALESCE(aaguid, ''), sign_count, name,
		       COALESCE(transports, '[]'), rp_id, credential_json, state, created_at, last_used
		FROM passkeys
		WHERE id = ? AND user_type = 'user'
	`, idValue)
	passkey, err := m.scanPasskey(row)
	if err != nil {
		return nil, fmt.Errorf("failed to reload passkey: %w", err)
	}
	return passkey, nil
}

// CreatePendingUserPasskey stores a credential, its recovery-key hashes and
// the one-time acknowledgement in one transaction. The credential is excluded
// from login until AcknowledgePendingPasskey consumes that acknowledgement.
func (m *UserPasskeyModel) CreatePendingUserPasskey(userID int64, name string, credential *webauthn.Credential) (*UserPasskey, []string, string, error) {
	rpID, err := DefaultPasskeyRPID()
	if err != nil {
		return nil, nil, "", err
	}
	return m.CreatePendingUserPasskeyForRPID(userID, name, rpID, credential)
}

func (m *UserPasskeyModel) CreatePendingUserPasskeyForRPID(userID int64, name, rpID string, credential *webauthn.Credential) (*UserPasskey, []string, string, error) {
	if strings.TrimSpace(rpID) == "" {
		return nil, nil, "", errors.New("passkey RP ID is required")
	}
	transportJSON, err := marshalPasskeyTransport(credential.Transport)
	if err != nil {
		return nil, nil, "", err
	}
	keys, hashes, err := generateUserRecoveryKeys()
	if err != nil {
		return nil, nil, "", err
	}
	acknowledgementID, err := GenerateSessionID()
	if err != nil {
		return nil, nil, "", err
	}
	setID, err := GenerateSessionID()
	if err != nil {
		return nil, nil, "", err
	}
	integerID, err := PasskeyIDColumnIsInteger(m.getDB())
	if err != nil {
		return nil, nil, "", err
	}
	var storedID string
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	err = database.WithTransaction(ctx, m.getDB(), func(tx *sql.Tx) error {
		if _, err := ensureWebAuthnUserHandleTx(ctx, tx, "user", userID, rpID); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT credential_id FROM recovery_acknowledgements WHERE user_type = 'user' AND user_id = ? AND credential_kind = 'passkey' AND used_at IS NULL`, userID)
		if err != nil {
			return err
		}
		var previousIDs []string
		for rows.Next() {
			var previousID string
			if err := rows.Scan(&previousID); err != nil {
				_ = rows.Close()
				return err
			}
			previousIDs = append(previousIDs, previousID)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, previousID := range previousIDs {
			idValue, err := storedPasskeyIDValue(integerID, previousID)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE id = ? AND user_type = 'user' AND user_id = ?`, idValue, userID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM passkey_public_ids WHERE passkey_id = ?`, previousID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type = 'user' AND user_id = ?`, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_keys WHERE user_type = 'user' AND user_id = ? AND state = 'pending_ack'`, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM totp_secrets WHERE user_type = 'user' AND user_id = ? AND state <> 'active'`, userID); err != nil {
			return err
		}
		storedID, err = insertUserPasskey(ctx, tx, userID, name, rpID, credential, transportJSON, integerID)
		if err != nil {
			return err
		}
		if _, parseErr := uuid.Parse(storedID); parseErr != nil {
			publicID := uuid.NewString()
			if _, err := tx.ExecContext(ctx, `INSERT INTO passkey_public_ids (passkey_id, public_id) VALUES (?, ?)`, storedID, publicID); err != nil {
				return err
			}
		}
		expires := time.Now().UTC().Add(userPasskeyPendingTTL).Unix()
		if _, err := tx.ExecContext(ctx, `UPDATE passkeys SET state = 'pending_ack', pending_expires_at = ? WHERE id = ? AND user_type = 'user' AND user_id = ?`, expires, storedID, userID); err != nil {
			return err
		}
		for _, hash := range hashes {
			if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_keys (user_type, user_id, set_id, key_hash, state, created_at) VALUES ('user', ?, ?, ?, 'pending_ack', ?)`, userID, setID, hash, expires); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO recovery_acknowledgements (id_hash, user_type, user_id, credential_kind, credential_id, set_id, expires_at) VALUES (?, 'user', ?, 'passkey', ?, ?, ?)`, HashAPIToken(acknowledgementID), userID, storedID, setID, expires)
		return err
	})
	if err != nil {
		return nil, nil, "", err
	}
	passkey, err := m.loadByStoredID(storedID)
	if err != nil {
		return nil, nil, "", err
	}
	return passkey, keys, acknowledgementID, nil
}

func storedPasskeyIDValue(integerID bool, storedID string) (interface{}, error) {
	if !integerID {
		return storedID, nil
	}
	id, err := strconv.ParseInt(storedID, 10, 64)
	if err != nil {
		return nil, err
	}
	return id, nil
}

func (m *UserPasskeyModel) UpdateCredential(userID int64, credential *webauthn.Credential) error {
	rpID, err := DefaultPasskeyRPID()
	if err != nil {
		return err
	}
	return m.UpdateCredentialForRPID(userID, rpID, credential)
}

func (m *UserPasskeyModel) UpdateCredentialForRPID(userID int64, rpID string, credential *webauthn.Credential) error {
	transportJSON, err := marshalPasskeyTransport(credential.Transport)
	if err != nil {
		return err
	}
	credentialJSON, err := json.Marshal(credential)
	if err != nil {
		return err
	}
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE passkeys
		SET sign_count = ?, last_used = ?, transports = ?, aaguid = ?, credential_json = ?
		WHERE user_type = 'user' AND user_id = ? AND rp_id = ? AND credential_id = ? AND state='active'
	`,
		credential.Authenticator.SignCount,
		time.Now().UTC().Unix(),
		transportJSON,
		encodePasskeyBytes(credential.Authenticator.AAGUID),
		string(credentialJSON),
		userID,
		rpID,
		encodePasskeyBytes(credential.ID),
	)
	if err != nil {
		return fmt.Errorf("failed to update passkey: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to inspect passkey update: %w", err)
	}
	if rowsAffected == 0 {
		return fmt.Errorf("passkey not found")
	}

	return nil
}

func FindPasskeyCredentialOwner(db *database.Store, rpID string, rawID []byte) (string, int64, error) {
	if len(rawID) == 0 || strings.TrimSpace(rpID) == "" {
		return "", 0, sql.ErrNoRows
	}
	var ownerType string
	var ownerID int64
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		`SELECT user_type,user_id FROM passkeys WHERE credential_id=? AND rp_id=? AND state='active'`, encodePasskeyBytes(rawID), rpID).Scan(&ownerType, &ownerID)
	if err != nil {
		return "", 0, err
	}
	if (ownerType != "user" && ownerType != "admin") || ownerID <= 0 {
		return "", 0, sql.ErrNoRows
	}
	return ownerType, ownerID, nil
}

func (m *UserPasskeyModel) DeleteByID(userID int64, publicID string) error {
	storedID, err := LookupPasskeyStoredID(m.getDB(), publicID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("passkey not found")
		}
		return fmt.Errorf("resolve passkey ID: %w", err)
	}
	idValue, err := PasskeyStoredIDValue(m.getDB(), storedID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	return database.WithTransaction(ctx, m.getDB(), func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE id = ? AND user_type = 'user' AND user_id = ?`, idValue, userID)
		if err != nil {
			return fmt.Errorf("failed to delete passkey: %w", err)
		}
		rowsAffected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("failed to inspect passkey delete: %w", err)
		}
		if rowsAffected == 0 {
			return errors.New("passkey not found")
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM passkey_public_ids WHERE passkey_id = ?`, storedID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_acknowledgements WHERE user_type = 'user' AND user_id = ? AND credential_kind = 'passkey' AND credential_id = ?`, userID, storedID); err != nil {
			return err
		}
		return nil
	})
}
