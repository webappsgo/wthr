package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/secret"
	"github.com/webappsgo/wthr/src/util"
)

const (
	// encryptionKeyPreviousRow and encryptionKeyUntilRow hold the previous server.security.encryption_key,
	// AES-256-GCM wrapped under the new key, and the UTC time its grace period ends
	encryptionKeyPreviousRow = "encryption_key_previous"
	encryptionKeyUntilRow    = "encryption_key_previous_until"
	// EncryptionKeyGrace is how long a previous encryption key stays valid: 30 days
	EncryptionKeyGrace = 30 * 24 * time.Hour
	// rebaseBatchSize is how many rows one transaction re-encrypts
	rebaseBatchSize = 100
	// pgpArmorPrefix starts an ASCII-armored PGP message
	pgpArmorPrefix = "-----BEGIN PGP"
)

// ErrEncryptionRotationPending is returned when a second rotation is requested while rows are still
// readable only with the previous key.
var ErrEncryptionRotationPending = errors.New("rows are still encrypted under the previous key")

// ErrEncryptionKeyUnavailable is returned when no encryption key is configured.
var ErrEncryptionKeyUnavailable = errors.New("no encryption key is configured")

// EncryptionKeyRotator rotates server.security.encryption_key and re-encrypts the rows that
// depend on it: TOTP secrets (users.db), the AES-sealed security report bodies and
// contacts, and the unattended backup password (server.db).
type EncryptionKeyRotator struct {
	ServerDB *database.Store
	UsersDB  *database.Store
	Actor    string
	Reason   string
	Source   string
}

// newEncryptionKey returns a base64-encoded 32-byte key from crypto/rand.
func newEncryptionKey() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generating encryption key: %w", err)
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

// currentKey returns the configured key and the config that holds it.
func currentEncryptionKey() (string, *config.AppConfig, error) {
	cfg := config.GetGlobalConfig()
	if cfg == nil || cfg.Server.Security.EncryptionKey == "" {
		return "", nil, ErrEncryptionKeyUnavailable
	}
	return cfg.Server.Security.EncryptionKey, cfg, nil
}

// readRow returns one app_secrets value, or sql.ErrNoRows.
func (r *EncryptionKeyRotator) readRow(name string) (string, error) {
	var value string
	err := database.QueryRowContext(context.Background(), r.ServerDB, database.TimeoutSimpleSelect,
		`SELECT value FROM app_secrets WHERE name = ?`, name).Scan(&value)
	return value, err
}

// writeRow stores one app_secrets value.
func (r *EncryptionKeyRotator) writeRow(name, value string) error {
	_, err := database.ExecContext(context.Background(), r.ServerDB, database.TimeoutWrite,
		`INSERT INTO app_secrets (name, value, updated_at) VALUES (?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(name) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`, name, value)
	return err
}

// PreviousKey returns the previous encryption key while its grace period lasts, unwrapped with
// the current key, or "" when there is none.
func (r *EncryptionKeyRotator) PreviousKey() string {
	current, _, err := currentEncryptionKey()
	if err != nil {
		return ""
	}
	untilText, err := r.readRow(encryptionKeyUntilRow)
	if err != nil {
		return ""
	}
	if until, parseErr := time.Parse(time.RFC3339, untilText); parseErr != nil || !time.Now().Before(until) {
		return ""
	}
	wrapped, err := r.readRow(encryptionKeyPreviousRow)
	if err != nil {
		return ""
	}
	previous, err := util.DecryptAtRest(current, wrapped)
	if err != nil {
		return ""
	}
	return previous
}

// GraceUntil returns when the previous key stops being valid, if one is still valid.
func (r *EncryptionKeyRotator) GraceUntil() (time.Time, bool) {
	untilText, err := r.readRow(encryptionKeyUntilRow)
	if err != nil {
		return time.Time{}, false
	}
	until, err := time.Parse(time.RFC3339, untilText)
	if err != nil || !time.Now().Before(until) {
		return time.Time{}, false
	}
	return until, true
}

// InstallGraceReads makes every at-rest read fall back to the previous key during the grace period.
func (r *EncryptionKeyRotator) InstallGraceReads() {
	util.SetPreviousEncryptionKeyProvider(r.PreviousKey)
}

// openUnder reports whether sealed opens with key.
func openUnder(key, sealed string) bool {
	_, err := util.DecryptAtRest(key, sealed)
	return err == nil
}

// twoFactorRow is one user-owned TOTP secret.
type twoFactorRow struct {
	id     int64
	secret string
}

// adminTOTPRow is one encrypted Server Admin TOTP secret.
type adminTOTPRow struct {
	id     int64
	secret string
}

// loadTwoFactorRows reads every stored two-factor secret.
func (r *EncryptionKeyRotator) loadTwoFactorRows() ([]twoFactorRow, error) {
	if r.UsersDB == nil {
		return nil, nil
	}
	rows, err := database.QueryContext(context.Background(), r.UsersDB, database.TimeoutBulk,
		`SELECT id, secret FROM totp_secrets WHERE user_type = 'user' AND secret IS NOT NULL AND secret != ''`)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close two-factor secret rows during key rotation: %v", err)
		}
	}()

	var found []twoFactorRow
	for rows.Next() {
		var row twoFactorRow
		if err := rows.Scan(&row.id, &row.secret); err != nil {
			return nil, err
		}
		found = append(found, row)
	}
	return found, rows.Err()
}

// loadAdminTOTPSecretRows reads encrypted TOTP secrets for Server Admins.
func (r *EncryptionKeyRotator) loadAdminTOTPSecretRows() ([]adminTOTPRow, error) {
	if r.UsersDB == nil {
		return nil, nil
	}
	rows, err := database.QueryContext(context.Background(), r.UsersDB, database.TimeoutBulk,
		`SELECT id, secret FROM totp_secrets WHERE user_type = 'admin' AND secret IS NOT NULL AND secret != ''`)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close admin TOTP secret rows during key rotation: %v", err)
		}
	}()

	var found []adminTOTPRow
	for rows.Next() {
		var row adminTOTPRow
		if err := rows.Scan(&row.id, &row.secret); err != nil {
			return nil, err
		}
		found = append(found, row)
	}
	return found, rows.Err()
}

// reportRow is the AES-sealed part of one security report.
type reportRow struct {
	trackingID string
	body       []byte
	bodyAlg    string
	contact    []byte
}

func (r *EncryptionKeyRotator) loadBackupPassword() (string, error) {
	return config.ReadBackupEncryptionPassword()
}

// loadReportRows reads every report that has an AES-sealed body or contact.
func (r *EncryptionKeyRotator) loadReportRows() ([]reportRow, error) {
	rows, err := database.QueryContext(context.Background(), r.ServerDB, database.TimeoutBulk,
		`SELECT tracking_id, body_enc, body_alg, contact_enc FROM security_reports`)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close security report rows during key rotation: %v", err)
		}
	}()

	var found []reportRow
	for rows.Next() {
		var row reportRow
		if err := rows.Scan(&row.trackingID, &row.body, &row.bodyAlg, &row.contact); err != nil {
			return nil, err
		}
		found = append(found, row)
	}
	return found, rows.Err()
}

// aesSealedContact reports whether a contact blob is AES-sealed rather than PGP.
func aesSealedContact(contact []byte) bool {
	return len(contact) > 0 && !strings.HasPrefix(string(contact), pgpArmorPrefix)
}

// PendingRows counts the rows that open only with the previous key.
func (r *EncryptionKeyRotator) PendingRows() (int, error) {
	current, _, err := currentEncryptionKey()
	if err != nil {
		return 0, err
	}
	previous := r.PreviousKey()
	if previous == "" {
		return 0, nil
	}

	pending := 0
	twoFactor, err := r.loadTwoFactorRows()
	if err != nil {
		return 0, err
	}
	for _, row := range twoFactor {
		if !openUnder(current, row.secret) && openUnder(previous, row.secret) {
			pending++
		}
	}
	adminTOTP, err := r.loadAdminTOTPSecretRows()
	if err != nil {
		return 0, err
	}
	for _, row := range adminTOTP {
		if !openUnder(current, row.secret) && openUnder(previous, row.secret) {
			pending++
		}
	}
	reports, err := r.loadReportRows()
	if err != nil {
		return 0, err
	}
	for _, row := range reports {
		if row.bodyAlg == "aes-256-gcm" && !openUnder(current, string(row.body)) && openUnder(previous, string(row.body)) {
			pending++
		}
		if aesSealedContact(row.contact) && !openUnder(current, string(row.contact)) && openUnder(previous, string(row.contact)) {
			pending++
		}
	}
	backupPassword, err := r.loadBackupPassword()
	if err != nil {
		return 0, err
	}
	if backupPassword != "" && !openUnder(current, backupPassword) && openUnder(previous, backupPassword) {
		pending++
	}
	if cfg := config.GetGlobalConfig(); cfg != nil {
		for _, stored := range cfg.Server.SSL.LetsEncrypt.DNSCredentials {
			body, sealed := strings.CutPrefix(stored, util.DNSCredentialPrefix)
			if sealed && !openUnder(current, body) && openUnder(previous, body) {
				pending++
			}
		}
	}
	clusterSecrets, err := r.loadClusterSecretRows(nil)
	if err != nil {
		return 0, err
	}
	for _, row := range clusterSecrets {
		body, ok := strings.CutPrefix(row.value, "enc:v1:")
		if ok && !openUnder(current, body) && openUnder(previous, body) {
			pending++
		}
	}
	return pending, nil
}

// reencrypt returns sealed re-encrypted from oldKey to newKey, and changed=false when it already
// opens under newKey or opens under neither (a legacy plaintext value is left for its own migration).
func reencrypt(oldKey, newKey, sealed string) (result string, changed bool, err error) {
	if openUnder(newKey, sealed) {
		return sealed, false, nil
	}
	plaintext, decryptErr := util.DecryptAtRest(oldKey, sealed)
	if decryptErr != nil {
		return sealed, false, nil
	}
	result, err = util.EncryptAtRest(newKey, plaintext)
	return result, err == nil, err
}

// Rebase re-encrypts, eagerly and in batches, every dependent row from oldKey to newKey. A row
// already readable under newKey is skipped, so a re-run finishes unfinished work.
func (r *EncryptionKeyRotator) Rebase(oldKey, newKey string) error {
	return r.rebase(oldKey, newKey, nil)
}

func (r *EncryptionKeyRotator) rebase(oldKey, newKey string, serverTx *sql.Tx) error {
	twoFactor, err := r.loadTwoFactorRows()
	if err != nil {
		return err
	}
	for start := 0; start < len(twoFactor); start += rebaseBatchSize {
		end := min(start+rebaseBatchSize, len(twoFactor))
		if err := r.rebaseTwoFactorBatch(twoFactor[start:end], oldKey, newKey); err != nil {
			return err
		}
	}
	adminTOTP, err := r.loadAdminTOTPSecretRows()
	if err != nil {
		return err
	}
	for start := 0; start < len(adminTOTP); start += rebaseBatchSize {
		end := min(start+rebaseBatchSize, len(adminTOTP))
		if err := r.rebaseAdminTOTPBatch(adminTOTP[start:end], oldKey, newKey); err != nil {
			return err
		}
	}

	reports, err := r.loadReportRows()
	if err != nil {
		return err
	}
	for start := 0; start < len(reports); start += rebaseBatchSize {
		end := min(start+rebaseBatchSize, len(reports))
		if err := r.rebaseReportBatch(reports[start:end], oldKey, newKey, serverTx); err != nil {
			return err
		}
	}
	if err := rebaseDNSCredentials(oldKey, newKey); err != nil {
		return err
	}
	if err := r.rebaseBackupPassword(oldKey, newKey); err != nil {
		return err
	}
	return r.rebaseClusterSecretsTx(oldKey, newKey, serverTx)
}

type clusterSecretCipherRow struct{ key, value string }

func (r *EncryptionKeyRotator) loadClusterSecretRows(tx *sql.Tx) ([]clusterSecretCipherRow, error) {
	var rows *sql.Rows
	var err error
	if tx != nil {
		rows, err = tx.Query(`SELECT key, value_enc FROM srv_secrets`)
	} else {
		rows, err = database.QueryContext(context.Background(), r.ServerDB, database.TimeoutSimpleSelect, `SELECT key, value_enc FROM srv_secrets`)
	}
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such table") || strings.Contains(strings.ToLower(err.Error()), "does not exist") {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []clusterSecretCipherRow
	for rows.Next() {
		var row clusterSecretCipherRow
		if err := rows.Scan(&row.key, &row.value); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func (r *EncryptionKeyRotator) rebaseClusterSecrets(oldKey, newKey string) error {
	return r.rebaseClusterSecretsTx(oldKey, newKey, nil)
}

func (r *EncryptionKeyRotator) rebaseClusterSecretsTx(oldKey, newKey string, tx *sql.Tx) error {
	rows, err := r.loadClusterSecretRows(tx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.key == "security.encryption_key_rotation" {
			continue
		}
		body, ok := strings.CutPrefix(row.value, "enc:v1:")
		if !ok {
			return fmt.Errorf("cluster secret %q has unsupported ciphertext format", row.key)
		}
		sealed, changed, err := reencrypt(oldKey, newKey, body)
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		query := `UPDATE srv_secrets SET value_enc = ?, version = version + 1, updated_at = CURRENT_TIMESTAMP WHERE key = ? AND value_enc = ?`
		if tx != nil {
			if _, err := tx.Exec(query, "enc:v1:"+sealed, row.key, row.value); err != nil {
				return err
			}
		} else if _, err := database.ExecContext(context.Background(), r.ServerDB, database.TimeoutWrite, query, "enc:v1:"+sealed, row.key, row.value); err != nil {
			return err
		}
	}
	return nil
}

// rebaseAdminTOTPBatch re-encrypts one batch of admin TOTP secrets atomically.
// Unlike legacy user 2FA data, an admin TOTP value must be an authenticated
// ciphertext; an unreadable value aborts rotation and emits the required
// security.decrypt_failed event instead of silently leaving it behind.
func (r *EncryptionKeyRotator) rebaseAdminTOTPBatch(batch []adminTOTPRow, oldKey, newKey string) error {
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
	defer cancel()
	return r.UsersDB.Write(ctx, func(tx *sql.Tx) error {
		for _, row := range batch {
			if openUnder(newKey, row.secret) {
				continue
			}
			plaintext, err := util.DecryptAtRest(oldKey, row.secret)
			if err != nil {
				log.Printf("SECURITY event=security.decrypt_failed resource=admin_totp_secret")
				return fmt.Errorf("decrypting an admin TOTP secret during key rotation: %w", err)
			}
			sealed, err := util.EncryptAtRest(newKey, plaintext)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE totp_secrets SET secret = ? WHERE id = ? AND user_type = 'admin'`, sealed, row.id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *EncryptionKeyRotator) rebaseBackupPassword(oldKey, newKey string) error {
	sealed, err := r.loadBackupPassword()
	if err != nil || sealed == "" {
		return err
	}
	updated, changed, err := reencrypt(oldKey, newKey, sealed)
	if err != nil || !changed {
		return err
	}
	if err := config.WriteBackupEncryptionPassword(updated); err != nil {
		return err
	}
	return nil
}

// rebaseDNSCredentials re-encrypts the dns-01 credentials in secrets.yml (AI.md requirements "Key
// rotation") and rewrites the file atomically when any value changed.
func rebaseDNSCredentials(oldKey, newKey string) error {
	cfg := config.GetGlobalConfig()
	if cfg == nil || len(cfg.Server.SSL.LetsEncrypt.DNSCredentials) == 0 {
		return nil
	}
	changed, err := util.RebaseDNSCredentials(oldKey, newKey, cfg.Server.SSL.LetsEncrypt.DNSCredentials)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	values := make(map[string]string, len(cfg.Server.SSL.LetsEncrypt.DNSCredentials))
	for name, value := range cfg.Server.SSL.LetsEncrypt.DNSCredentials {
		values["server.ssl.letsencrypt.dns_credentials."+name] = value
	}
	return config.WriteSecretValues(values)
}

// rebaseTwoFactorBatch re-encrypts one batch of two-factor secrets in one transaction.
func (r *EncryptionKeyRotator) rebaseTwoFactorBatch(batch []twoFactorRow, oldKey, newKey string) error {
	return r.UsersDB.Write(context.Background(), func(tx *sql.Tx) error {
		for _, row := range batch {
			sealed, changed, err := reencrypt(oldKey, newKey, row.secret)
			if err != nil {
				return err
			}
			if !changed {
				continue
			}
			if _, err := tx.Exec(`UPDATE totp_secrets SET secret = ? WHERE id = ? AND user_type = 'user'`, sealed, row.id); err != nil {
				return err
			}
		}
		return nil
	})
}

// rebaseReportBatch re-encrypts one batch of report bodies and contacts in one transaction.
func (r *EncryptionKeyRotator) rebaseReportBatch(batch []reportRow, oldKey, newKey string, serverTx *sql.Tx) error {
	if serverTx != nil {
		for _, row := range batch {
			if row.bodyAlg == "aes-256-gcm" {
				sealed, changed, err := reencrypt(oldKey, newKey, string(row.body))
				if err != nil {
					return err
				}
				if changed {
					if _, err := serverTx.Exec(`UPDATE security_reports SET body_enc = ? WHERE tracking_id = ?`, []byte(sealed), row.trackingID); err != nil {
						return err
					}
				}
			}
			if aesSealedContact(row.contact) {
				sealed, changed, err := reencrypt(oldKey, newKey, string(row.contact))
				if err != nil {
					return err
				}
				if changed {
					if _, err := serverTx.Exec(`UPDATE security_reports SET contact_enc = ? WHERE tracking_id = ?`, []byte(sealed), row.trackingID); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	return r.ServerDB.Write(context.Background(), func(tx *sql.Tx) error {
		for _, row := range batch {
			if row.bodyAlg == "aes-256-gcm" {
				sealed, changed, err := reencrypt(oldKey, newKey, string(row.body))
				if err != nil {
					return err
				}
				if changed {
					if _, err := tx.Exec(`UPDATE security_reports SET body_enc = ? WHERE tracking_id = ?`, []byte(sealed), row.trackingID); err != nil {
						return err
					}
				}
			}
			if aesSealedContact(row.contact) {
				sealed, changed, err := reencrypt(oldKey, newKey, string(row.contact))
				if err != nil {
					return err
				}
				if changed {
					if _, err := tx.Exec(`UPDATE security_reports SET contact_enc = ? WHERE tracking_id = ?`, []byte(sealed), row.trackingID); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

// Rotate replaces server.security.encryption_key following the PART 11 "Rotation contract":
// (1) write the previous-value rows (the old key wrapped under the new key), (2) persist the new key
// and its incremented version in server.yml atomically, (3) re-encrypt every dependent row eagerly.
// The previous key is stored before the new one is used, so a crash or a failed step loses nothing.
// A second rotation is refused while any row is still readable only with the previous key.
func (r *EncryptionKeyRotator) Rotate() error {
	if r.ServerDB == nil {
		return errors.New("server database is unavailable")
	}
	store := secret.NewStore(r.ServerDB)
	var oldKey, newKey string
	if err := store.WithRotationLock("server.security.encryption_key", func(tx *sql.Tx) error {
		currentKey, cfg, err := currentEncryptionKey()
		if err != nil {
			return err
		}
		var previousValue string
		readErr := tx.QueryRow(`SELECT value FROM app_secrets WHERE name = ?`, encryptionKeyPreviousRow).Scan(&previousValue)
		if readErr == nil {
			pending, err := r.PendingRows()
			if err != nil {
				return err
			}
			if pending > 0 {
				return ErrEncryptionRotationPending
			}
		} else if !errors.Is(readErr, sql.ErrNoRows) {
			return readErr
		}

		newKey, err = newEncryptionKey()
		if err != nil {
			return err
		}
		oldKey = currentKey
		if err := config.StageEncryptionKeyRotation(newKey, cfg.Server.Security.EncryptionKeyVersion+1); err != nil {
			return fmt.Errorf("stage new encryption key: %w", err)
		}
		wrapped, err := util.EncryptAtRest(newKey, oldKey)
		if err != nil {
			return err
		}
		if err := writeEncryptionRotationRow(tx, encryptionKeyPreviousRow, wrapped); err != nil {
			return err
		}
		if err := writeEncryptionRotationRow(tx, encryptionKeyUntilRow, time.Now().UTC().Add(EncryptionKeyGrace).Format(time.RFC3339)); err != nil {
			return err
		}
		intent := secret.RotationIntent{Name: "encryption_key", Actor: r.Actor, Reason: r.Reason, Source: r.Source, StartedAt: time.Now().UTC().Format(time.RFC3339), Event: "security.encryption_key_rotated"}
		if intent.Actor == "" {
			intent.Actor = "local"
		}
		if intent.Reason == "" {
			intent.Reason = "encryption key rotation"
		}
		if intent.Source == "" {
			intent.Source = "local"
		}
		intentValue, err := json.Marshal(intent)
		if err != nil {
			return err
		}
		if err := writeEncryptionRotationRow(tx, "encryption_key_rotation_audit", string(intentValue)); err != nil {
			return err
		}
		if r.ServerDB.IsClusterPrimary() {
			nodeID := strings.TrimSpace(cfg.Server.Cluster.NodeID)
			if nodeID == "" {
				nodeID = "local"
			}
			if err := writeClusterEncryptionKeyRotationTx(tx, oldKey, newKey, cfg.Server.Security.EncryptionKeyVersion+1, nodeID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := config.PromoteStagedEncryptionKeyRotation(); err != nil {
		return fmt.Errorf("promote staged encryption key: %w", err)
	}
	updatedConfig, err := config.LoadConfig()
	if err != nil {
		return fmt.Errorf("reload promoted encryption key: %w", err)
	}
	config.SetGlobalConfig(updatedConfig)
	if err := r.rebase(oldKey, newKey, nil); err != nil {
		return fmt.Errorf("rebase encrypted values: %w", err)
	}
	return store.CompleteRotationAudit("encryption_key", "security.encryption_key_rotated")
}

func writeClusterEncryptionKeyRotationTx(tx *sql.Tx, oldKey, newKey string, version int, nodeID string) error {
	sealedNext, err := util.EncryptAtRest(oldKey, newKey)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO srv_secrets (key,value_enc,version,updated_at,updated_by) VALUES (?,?,?,CURRENT_TIMESTAMP,?) ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, version=excluded.version, updated_at=CURRENT_TIMESTAMP, updated_by=excluded.updated_by`, "security.encryption_key_rotation", "enc:v1:"+sealedNext, version, nodeID)
	if err != nil {
		return fmt.Errorf("publish staged encryption key to cluster: %w", err)
	}
	return nil
}

func writeEncryptionRotationRow(tx *sql.Tx, name, value string) error {
	_, err := tx.Exec(`INSERT INTO app_secrets (name, value, updated_at) VALUES (?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(name) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`, name, value)
	return err
}

// FinishUnfinishedRebase completes a re-encryption that a crash interrupted: at start, while a
// previous key exists, every row readable only with it is re-encrypted under the current key.
func (r *EncryptionKeyRotator) FinishUnfinishedRebase() error {
	current, _, err := currentEncryptionKey()
	if err != nil {
		return nil
	}
	staged, _, stagedErr := config.ReadStagedEncryptionKeyRotation()
	if stagedErr != nil && !errors.Is(stagedErr, os.ErrNotExist) {
		return fmt.Errorf("read staged encryption key: %w", stagedErr)
	}
	if stagedErr == nil {
		if staged == current {
			if err := config.PromoteStagedEncryptionKeyRotation(); err != nil {
				return err
			}
		} else {
			wrapped, err := util.EncryptAtRest(staged, current)
			if err != nil {
				return err
			}
			store := secret.NewStore(r.ServerDB)
			if err := store.WithRotationLock("server.security.encryption_key", func(tx *sql.Tx) error {
				var existing string
				err := tx.QueryRow(`SELECT value FROM app_secrets WHERE name = ?`, encryptionKeyPreviousRow).Scan(&existing)
				if err == nil {
					return nil
				}
				if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				intent := secret.RotationIntent{Name: "encryption_key", Actor: "local", Reason: "recovered staged encryption key rotation", Source: "local", StartedAt: time.Now().UTC().Format(time.RFC3339), Event: "security.encryption_key_rotated"}
				intentData, err := json.Marshal(intent)
				if err != nil {
					return err
				}
				if err := writeEncryptionRotationRow(tx, encryptionKeyPreviousRow, wrapped); err != nil {
					return err
				}
				if err := writeEncryptionRotationRow(tx, encryptionKeyUntilRow, time.Now().UTC().Add(EncryptionKeyGrace).Format(time.RFC3339)); err != nil {
					return err
				}
				if err := writeEncryptionRotationRow(tx, "encryption_key_rotation_audit", string(intentData)); err != nil {
					return err
				}
				return nil
			}); err != nil {
				return err
			}
			if err := config.PromoteStagedEncryptionKeyRotation(); err != nil {
				return err
			}
			updatedConfig, err := config.LoadConfig()
			if err != nil {
				return fmt.Errorf("reload recovered encryption key: %w", err)
			}
			config.SetGlobalConfig(updatedConfig)
		}
		current = staged
	}
	previous := r.PreviousKey()
	if previous == "" {
		return nil
	}
	if err := r.Rebase(previous, current); err != nil {
		return err
	}
	return secret.NewStore(r.ServerDB).CompleteRotationAudit("encryption_key", "security.encryption_key_rotated", true)
}

// RetireExpired deletes the previous-key rows once their grace period has passed. A row that
// still needs the retired key then fails closed (the caller logs security.decrypt_failed).
func (r *EncryptionKeyRotator) RetireExpired() (bool, error) {
	untilText, err := r.readRow(encryptionKeyUntilRow)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if until, parseErr := time.Parse(time.RFC3339, untilText); parseErr == nil && time.Now().Before(until) {
		return false, nil
	}
	for _, name := range []string{encryptionKeyPreviousRow, encryptionKeyUntilRow} {
		if _, err := database.ExecContext(context.Background(), r.ServerDB, database.TimeoutWrite,
			`DELETE FROM app_secrets WHERE name = ?`, name); err != nil {
			return false, err
		}
	}
	return true, nil
}
