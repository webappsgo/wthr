package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/secret"
	"github.com/webappsgo/wthr/src/util"
)

// pgpKeyLifetime is the validity of a generated project keypair (PART 11: 2 years).
const pgpKeyLifetime = 2 * 365 * 24 * time.Hour

// researcherKeyMaxBytes caps a researcher public key, pasted or fetched.
const researcherKeyMaxBytes = 16384

// ErrNoKeypair is returned when an operation needs the project keypair and none exists.
var ErrNoKeypair = errors.New("no project keypair")

// PGPKeyInfo is the keypair metadata shown in the admin panel and security.txt.
type PGPKeyInfo struct {
	Fingerprint         string
	CreatedAt           time.Time
	ExpiresAt           time.Time
	LastRotatedAt       *time.Time
	KeyserversPublished map[string]time.Time
	Revoked             bool
}

// PGPKeyManager owns the single project-level PGP keypair (PART 11 "GPG Keypair
// Management"). The public key lives in {config_dir}/security/pgp.pub.asc and the
// private key, encrypted under a key derived from installation_secret, in
// pgp.priv.asc.enc. Only metadata is stored in the database.
type PGPKeyManager struct {
	db            *database.Store
	dir           string
	publisher     keyserverPublisher
	syncMu        sync.Mutex
	syncedVersion int64
}

type keyserverPublisher func(context.Context, string, string) error

type keyserverPublishStateFile struct {
	Version      int                                               `json:"version"`
	Fingerprints map[string]map[string]keyserverPublishStateRecord `json:"fingerprints"`
}

type keyserverPublishStateRecord struct {
	PublishedAt *time.Time `json:"published_at,omitempty"`
	Attempts    int        `json:"attempt_count"`
	NextAttempt *time.Time `json:"next_attempt,omitempty"`
	Final       bool       `json:"final,omitempty"`
}

var keyserverPublishMu sync.Mutex
var pgpKeyOperationMu sync.Mutex

const maxKeyserverPublishAttempts = 8

var keyserverRetryDelays = []time.Duration{
	time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute,
	16 * time.Minute, 32 * time.Minute, 64 * time.Minute, 6 * time.Hour,
}

// NewPGPKeyManager creates a manager that keeps its files in dir.
func NewPGPKeyManager(db *database.Store, dir string) *PGPKeyManager {
	return &PGPKeyManager{db: db, dir: dir}
}

// WithPGPKeyOperation serializes report submission against PGP key rotation.
// Callers must hold this lock from body encryption through the report insert.
func WithPGPKeyOperation(manager *PGPKeyManager, fn func() error) error {
	if fn == nil {
		return errors.New("PGP key operation callback is nil")
	}
	pgpKeyOperationMu.Lock()
	defer pgpKeyOperationMu.Unlock()
	if manager != nil {
		if err := manager.recoverRotationLocked(); err != nil {
			return err
		}
	}
	return fn()
}

func (m *PGPKeyManager) publishState() (*keyserverPublishStateFile, error) {
	state := &keyserverPublishStateFile{Version: 1, Fingerprints: map[string]map[string]keyserverPublishStateRecord{}}
	data, err := os.ReadFile(filepath.Join(m.dir, "keyservers.state"))
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, state); err != nil {
		return nil, fmt.Errorf("decode keyserver publish state: %w", err)
	}
	if state.Fingerprints == nil {
		state.Fingerprints = map[string]map[string]keyserverPublishStateRecord{}
	}
	return state, nil
}

func (m *PGPKeyManager) savePublishState(state *keyserverPublishStateFile) error {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(m.dir, ".keyservers.state.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(m.dir, "keyservers.state")); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (m *PGPKeyManager) pubPath() string  { return filepath.Join(m.dir, "pgp.pub.asc") }
func (m *PGPKeyManager) privPath() string { return filepath.Join(m.dir, "pgp.priv.asc.enc") }

// privateKeyKeyFor derives the base64 AES key that protects the private key at rest from
// one installation_secret value.
func privateKeyKeyFor(installationSecret []byte) string {
	sum := sha256.Sum256(append([]byte("wthr-pgp-private-key\x00"), installationSecret...))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// privateKeyKey derives the key from the current installation_secret.
func (m *PGPKeyManager) privateKeyKey() (string, error) {
	installationSecret, err := InstallationSecret(m.db)
	if err != nil {
		return "", err
	}
	return privateKeyKeyFor(installationSecret), nil
}

// decryptUnder opens sealed data with the key derived from one installation_secret value.
func decryptUnder(installationSecret []byte, sealed string) (string, error) {
	return util.DecryptAtRest(privateKeyKeyFor(installationSecret), sealed)
}

// installationSecretCandidates returns the current installation_secret first, then the
// previous one while its 7 day grace period lasts (PART 11 "Reads during grace").
func (m *PGPKeyManager) installationSecretCandidates() ([][]byte, error) {
	store := secret.Default()
	if store == nil {
		current, err := InstallationSecret(m.db)
		if err != nil {
			return nil, err
		}
		return [][]byte{current}, nil
	}
	return store.Candidates(secret.InstallationSecret)
}

// Rebase re-encrypts the active and retained private keys from the old
// installation_secret to the new one. It is safe to run again: a file that
// already opens under the new secret is left alone. Each file is replaced
// atomically through a temporary file.
func (m *PGPKeyManager) Rebase(oldSecret, newSecret []byte) error {
	for _, path := range []string{m.privPath(), m.oldPrivPath()} {
		if err := rebasePGPFile(path, oldSecret, newSecret); err != nil {
			return err
		}
	}
	if m.db != nil {
		publicExists, err := localPGPFileExists(m.pubPath())
		if err != nil {
			return err
		}
		privateExists, err := localPGPFileExists(m.privPath())
		if err != nil {
			return err
		}
		if publicExists != privateExists {
			return errors.New("local PGP keypair is incomplete after installation-secret rotation")
		}
		if !publicExists {
			return nil
		}
		if err := m.persistPGPFiles(nil, m.pubPath(), m.privPath()); err != nil {
			return fmt.Errorf("update shared PGP key after installation-secret rotation: %w", err)
		}
		m.syncedVersion = 0
	}
	return nil
}

func rebasePGPFile(path string, oldSecret, newSecret []byte) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := util.DecryptAtRest(privateKeyKeyFor(newSecret), string(data)); err == nil {
		return nil
	}
	armored, err := util.DecryptAtRest(privateKeyKeyFor(oldSecret), string(data))
	if err != nil {
		return fmt.Errorf("private key file %q opens under neither installation secret: %w", filepath.Base(path), err)
	}
	sealed, err := util.EncryptAtRest(privateKeyKeyFor(newSecret), armored)
	if err != nil {
		return err
	}
	temp := path + ".tmp"
	if err := writeSyncedFile(temp, []byte(sealed), 0o600); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

// pendingRebase reports 1 when the private key file opens only with the previous installation
// secret, so a second rotation is refused until it has been re-encrypted.
func (m *PGPKeyManager) pendingRebase() (int, error) {
	data, err := os.ReadFile(m.privPath())
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	current, err := InstallationSecret(m.db)
	if err != nil {
		return 0, err
	}
	if _, err := util.DecryptAtRest(privateKeyKeyFor(current), string(data)); err != nil {
		return 1, nil
	}
	return 0, nil
}

// Exists reports whether a usable (not revoked) keypair is present.
func (m *PGPKeyManager) Exists() bool {
	info, err := m.Info()
	if err != nil || info.Revoked {
		return false
	}
	_, statErr := os.Stat(m.pubPath())
	return statErr == nil
}

// Info returns the stored keypair metadata.
func (m *PGPKeyManager) Info() (*PGPKeyInfo, error) {
	var (
		info             PGPKeyInfo
		created, expires sql.NullTime
		rotated          sql.NullTime
		published        string
		revoked          int
	)
	err := database.QueryRowContext(context.Background(), m.db, database.TimeoutSimpleSelect, `SELECT fingerprint, created_at, expires_at, last_rotated_at, keyservers_published, revoked FROM security_keypair WHERE id = 1`).
		Scan(&info.Fingerprint, &created, &expires, &rotated, &published, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoKeypair
	}
	if err != nil {
		return nil, err
	}
	info.CreatedAt, info.ExpiresAt, info.Revoked = created.Time, expires.Time, revoked != 0
	if rotated.Valid {
		t := rotated.Time
		info.LastRotatedAt = &t
	}
	info.KeyserversPublished = map[string]time.Time{}
	_ = json.Unmarshal([]byte(published), &info.KeyserversPublished)
	return &info, nil
}

// Generate creates an Ed25519 + Curve25519 keypair or runs the safe rotation flow.
func (m *PGPKeyManager) Generate(appName, contactEmail string, rotate bool) (*PGPKeyInfo, error) {
	var info *PGPKeyInfo
	err := WithPGPKeyOperation(m, func() error {
		var err error
		if rotate {
			info, err = m.rotateLocked(appName, contactEmail)
		} else {
			info, err = m.generateLocked(appName, contactEmail)
		}
		return err
	})
	return info, err
}

func (m *PGPKeyManager) generateLocked(appName, contactEmail string) (info *PGPKeyInfo, retErr error) {
	if m.db == nil {
		return nil, errors.New("server database is unavailable")
	}
	if existing, err := m.Info(); err == nil && !existing.Revoked {
		return nil, errors.New("a PGP keypair already exists; rotate it instead")
	} else if err != nil && !errors.Is(err, ErrNoKeypair) {
		return nil, err
	}
	entity, err := newProjectPGPEntity(appName, contactEmail)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	fingerprint := strings.ToUpper(hex.EncodeToString(entity.PrimaryKey.Fingerprint))
	stagedPublic := m.pubPath() + ".generate"
	stagedPrivate := m.privPath() + ".generate"
	defer func() {
		for _, path := range []string{stagedPublic, stagedPrivate} {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				retErr = errors.Join(retErr, fmt.Errorf("remove staged PGP key file: %w", err))
			}
		}
	}()
	if err := m.saveToPaths(entity, stagedPublic, stagedPrivate); err != nil {
		return nil, err
	}
	if err := m.db.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO security_keypair (id, fingerprint, created_at, expires_at, last_rotated_at, keyservers_published, revoked)
			VALUES (1, ?, ?, ?, ?, '{}', 0)
			ON CONFLICT(id) DO UPDATE SET fingerprint = excluded.fingerprint, created_at = excluded.created_at,
			expires_at = excluded.expires_at, last_rotated_at = excluded.last_rotated_at, keyservers_published = '{}', revoked = 0`,
			fingerprint, now, now.Add(pgpKeyLifetime), nil); err != nil {
			return err
		}
		return m.persistPGPFiles(tx, stagedPublic, stagedPrivate)
	}); err != nil {
		return nil, fmt.Errorf("store cluster PGP keypair: %w", err)
	}
	if err := os.Rename(stagedPublic, m.pubPath()); err != nil {
		return nil, err
	}
	if err := os.Rename(stagedPrivate, m.privPath()); err != nil {
		return nil, err
	}
	if err := syncPGPDirectory(m.dir); err != nil {
		return nil, err
	}
	return m.Info()
}

func (m *PGPKeyManager) oldPrivPath() string { return filepath.Join(m.dir, "pgp.priv.old.asc.enc") }

func (m *PGPKeyManager) rotateLocked(appName, contactEmail string) (*PGPKeyInfo, error) {
	current, err := m.Info()
	if err != nil {
		return nil, err
	}
	if current.Revoked {
		return nil, errors.New("cannot rotate a revoked PGP keypair")
	}
	oldEntity, err := m.entityLocked()
	if err != nil {
		return nil, fmt.Errorf("load current PGP keypair: %w", err)
	}
	oldPub, err := m.publicKeyLocked()
	if err != nil {
		return nil, err
	}
	oldRing, err := openpgp.ReadArmoredKeyRing(strings.NewReader(oldPub))
	if err != nil || len(oldRing) == 0 {
		return nil, errors.New("read current PGP public key")
	}
	if strings.ToUpper(hex.EncodeToString(oldRing[0].PrimaryKey.Fingerprint)) != current.Fingerprint {
		return nil, errors.New("current PGP key files do not match stored fingerprint")
	}
	if err := m.prepareOldKeySlot(); err != nil {
		return nil, err
	}
	entity, err := newProjectPGPEntity(appName, contactEmail)
	if err != nil {
		return nil, err
	}
	for identity := range entity.Identities {
		if err := entity.SignIdentity(identity, oldEntity, nil); err != nil {
			return nil, fmt.Errorf("sign new PGP key with previous key: %w", err)
		}
	}
	if err := m.stageRotation(entity); err != nil {
		m.removeStagedRotation()
		return nil, err
	}
	now := time.Now().UTC()
	fingerprint := strings.ToUpper(hex.EncodeToString(entity.PrimaryKey.Fingerprint))
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutTransaction)
	defer cancel()
	err = m.db.Write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT tracking_id, body_enc FROM security_reports WHERE body_alg = 'pgp'`)
		if err != nil {
			return fmt.Errorf("read PGP-encrypted reports: %w", err)
		}
		type reportBody struct {
			trackingID string
			body       []byte
		}
		var reports []reportBody
		for rows.Next() {
			var item reportBody
			if err := rows.Scan(&item.trackingID, &item.body); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan PGP-encrypted report: %w", err)
			}
			reports = append(reports, item)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("iterate PGP-encrypted reports: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close PGP-encrypted report query: %w", err)
		}
		for _, report := range reports {
			plain, err := decryptPGPMessage(oldEntity, report.body)
			if err != nil {
				return fmt.Errorf("decrypt report %q during PGP rotation: %w", report.trackingID, err)
			}
			ciphertext, err := pgpEncrypt(openpgp.EntityList{entity}, plain)
			if err != nil {
				return fmt.Errorf("encrypt report %q during PGP rotation: %w", report.trackingID, err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE security_reports SET body_enc = ? WHERE tracking_id = ? AND body_alg = 'pgp'`, ciphertext, report.trackingID); err != nil {
				return fmt.Errorf("update report %q during PGP rotation: %w", report.trackingID, err)
			}
		}
		result, err := tx.ExecContext(ctx, `UPDATE security_keypair SET fingerprint = ?, created_at = ?, expires_at = ?, last_rotated_at = ?, keyservers_published = '{}', revoked = 0 WHERE id = 1`, fingerprint, now, now.Add(pgpKeyLifetime), now)
		if err != nil {
			return fmt.Errorf("write PGP rotation commit marker: %w", err)
		}
		updated, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if updated != 1 {
			return ErrNoKeypair
		}
		return m.persistPGPFiles(tx, m.pubPath()+".new", m.privPath()+".new")
	})
	if err != nil {
		m.removeStagedRotation()
		return nil, err
	}
	if err := m.promoteStagedRotation(); err != nil {
		return nil, fmt.Errorf("PGP rotation committed but staged files need recovery: %w", err)
	}
	return m.Info()
}

func newProjectPGPEntity(appName, contactEmail string) (*openpgp.Entity, error) {
	cfg := &packet.Config{Algorithm: packet.PubKeyAlgoEdDSA, KeyLifetimeSecs: uint32(pgpKeyLifetime.Seconds())}
	entity, err := openpgp.NewEntity(appName+" Security", "", contactEmail, cfg)
	if err != nil {
		return nil, fmt.Errorf("generate keypair: %w", err)
	}
	return entity, nil
}

func (m *PGPKeyManager) prepareOldKeySlot() error {
	info, err := os.Stat(m.oldPrivPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if time.Since(info.ModTime()) < 30*24*time.Hour {
		return errors.New("the previous PGP key is still inside its 30-day retention window")
	}
	return os.Remove(m.oldPrivPath())
}

func (m *PGPKeyManager) stageRotation(entity *openpgp.Entity) error {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	pub, priv, err := serializePGPEntity(entity)
	if err != nil {
		return err
	}
	key, err := m.privateKeyKey()
	if err != nil {
		return err
	}
	sealed, err := util.EncryptAtRest(key, string(priv))
	if err != nil {
		return err
	}
	oldPrivate, err := os.ReadFile(m.privPath())
	if err != nil {
		return fmt.Errorf("read previous encrypted PGP key: %w", err)
	}
	if err := writeSyncedFile(m.pubPath()+".new", pub, 0o644); err != nil {
		return fmt.Errorf("stage new PGP public key: %w", err)
	}
	if err := writeSyncedFile(m.privPath()+".new", []byte(sealed), 0o600); err != nil {
		return fmt.Errorf("stage new PGP private key: %w", err)
	}
	if err := writeSyncedFile(m.oldPrivPath()+".new", oldPrivate, 0o600); err != nil {
		return fmt.Errorf("stage previous PGP private key: %w", err)
	}
	return syncPGPDirectory(m.dir)
}

func serializePGPEntity(entity *openpgp.Entity) ([]byte, []byte, error) {
	var pub, priv bytes.Buffer
	pubW, err := armor.Encode(&pub, openpgp.PublicKeyType, nil)
	if err != nil {
		return nil, nil, err
	}
	if err := entity.Serialize(pubW); err != nil {
		return nil, nil, err
	}
	if err := pubW.Close(); err != nil {
		return nil, nil, err
	}
	privW, err := armor.Encode(&priv, openpgp.PrivateKeyType, nil)
	if err != nil {
		return nil, nil, err
	}
	if err := entity.SerializePrivate(privW, nil); err != nil {
		return nil, nil, err
	}
	if err := privW.Close(); err != nil {
		return nil, nil, err
	}
	return pub.Bytes(), priv.Bytes(), nil
}

func writeSyncedFile(path string, contents []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(contents); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func (m *PGPKeyManager) removeStagedRotation() {
	for _, path := range []string{m.pubPath() + ".new", m.privPath() + ".new", m.oldPrivPath() + ".new"} {
		_ = os.Remove(path)
	}
}

func (m *PGPKeyManager) promoteStagedRotation() error {
	if _, err := os.Stat(m.oldPrivPath() + ".new"); err == nil {
		if err := replaceFromStaged(m.oldPrivPath()+".new", m.oldPrivPath()); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, item := range []struct{ staged, active string }{
		{m.privPath() + ".new", m.privPath()},
		{m.pubPath() + ".new", m.pubPath()},
	} {
		if err := replaceFromStaged(item.staged, item.active); err != nil {
			return err
		}
	}
	m.removeStagedRotation()
	return nil
}

func replaceFromStaged(staged, active string) (retErr error) {
	input, err := os.Open(staged)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := input.Close(); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close staged PGP key file: %w", closeErr))
		}
	}()
	temp := active + ".tmp"
	mode := os.FileMode(0o600)
	if strings.HasSuffix(active, ".pub.asc") {
		mode = 0o644
	}
	output, err := os.OpenFile(temp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if err := output.Chmod(mode); err != nil {
		_ = output.Close()
		return err
	}
	if _, err := io.Copy(output, input); err != nil {
		_ = output.Close()
		return err
	}
	if err := output.Sync(); err != nil {
		_ = output.Close()
		return err
	}
	if err := output.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp, active); err != nil {
		return err
	}
	return syncPGPDirectory(filepath.Dir(active))
}

func syncPGPDirectory(path string) (retErr error) {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := dir.Close(); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close PGP directory: %w", closeErr))
		}
	}()
	return dir.Sync()
}

// RecoverRotation completes a committed file promotion or removes files from an
// uncommitted rotation. Call it during startup before accepting report submissions.
func (m *PGPKeyManager) RecoverRotation() error {
	return WithPGPKeyOperation(m, func() error { return m.syncClusterKeyFiles() })
}

func (m *PGPKeyManager) recoverRotationLocked() error {
	stagedPub, err := os.ReadFile(m.pubPath() + ".new")
	if errors.Is(err, os.ErrNotExist) {
		if _, privErr := os.Stat(m.privPath() + ".new"); errors.Is(privErr, os.ErrNotExist) {
			_ = os.Remove(m.oldPrivPath() + ".new")
			return nil
		}
		return errors.New("staged PGP private key is missing its public key")
	}
	if err != nil {
		return err
	}
	ring, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(stagedPub))
	if err != nil || len(ring) == 0 {
		return errors.New("staged PGP public key is invalid")
	}
	fingerprint := strings.ToUpper(hex.EncodeToString(ring[0].PrimaryKey.Fingerprint))
	info, err := m.Info()
	if errors.Is(err, ErrNoKeypair) {
		m.removeStagedRotation()
		return nil
	}
	if err != nil {
		return err
	}
	if info.Fingerprint != fingerprint {
		m.removeStagedRotation()
		return nil
	}
	if _, err := os.Stat(m.privPath() + ".new"); err != nil {
		return errors.New("committed PGP rotation is missing its staged private key")
	}
	return m.promoteStagedRotation()
}

// CleanupOldPrivateKey removes the previous encrypted private key after 30 days.
func (m *PGPKeyManager) CleanupOldPrivateKey(now time.Time) error {
	return WithPGPKeyOperation(m, func() error { return m.cleanupOldPrivateKeyLocked(now) })
}

func (m *PGPKeyManager) cleanupOldPrivateKeyLocked(now time.Time) error {
	info, err := os.Stat(m.oldPrivPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if now.Sub(info.ModTime()) < 30*24*time.Hour {
		return nil
	}
	return os.Remove(m.oldPrivPath())
}

func (m *PGPKeyManager) saveToPaths(entity *openpgp.Entity, publicPath, privatePath string) error {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	var pub, priv bytes.Buffer
	pubW, err := armor.Encode(&pub, openpgp.PublicKeyType, nil)
	if err != nil {
		return err
	}
	if err := entity.Serialize(pubW); err != nil {
		return err
	}
	if err := pubW.Close(); err != nil {
		return err
	}
	privW, err := armor.Encode(&priv, openpgp.PrivateKeyType, nil)
	if err != nil {
		return err
	}
	if err := entity.SerializePrivate(privW, nil); err != nil {
		return err
	}
	if err := privW.Close(); err != nil {
		return err
	}
	key, err := m.privateKeyKey()
	if err != nil {
		return err
	}
	sealed, err := util.EncryptAtRest(key, priv.String())
	if err != nil {
		return err
	}
	if err := writePGPFile(publicPath, pub.Bytes(), 0o644); err != nil {
		return err
	}
	return writePGPFile(privatePath, []byte(sealed), 0o600)
}

// persistPGPFiles stores the encrypted private key and public key as versioned shared
// app_secrets rows. The database is authoritative for every cluster replica.
func (m *PGPKeyManager) persistPGPFiles(tx *sql.Tx, publicPath, privatePath string) error {
	if m.db == nil {
		return errors.New("server database is unavailable")
	}
	publicKey, err := os.ReadFile(publicPath)
	if err != nil {
		return err
	}
	privateKey, err := os.ReadFile(privatePath)
	if err != nil {
		return err
	}
	write := func(tx *sql.Tx) error {
		for name, data := range map[string][]byte{"pgp_pub": publicKey, "pgp_priv_enc": privateKey} {
			encoded := base64.StdEncoding.EncodeToString(data)
			_, err := tx.Exec(`INSERT INTO app_secrets (name, value, version, updated_at) VALUES (?, ?, 1, CURRENT_TIMESTAMP)
				ON CONFLICT(name) DO UPDATE SET value = excluded.value, version = app_secrets.version + 1, updated_at = CURRENT_TIMESTAMP`, name, encoded)
			if err != nil {
				return fmt.Errorf("write %s: %w", name, err)
			}
		}
		return nil
	}
	if tx != nil {
		return write(tx)
	}
	return m.db.Write(context.Background(), write)
}

// SyncClusterKeyFiles refreshes this node's local copies from versioned shared rows.
func (m *PGPKeyManager) SyncClusterKeyFiles() error {
	return WithPGPKeyOperation(m, func() error { return m.syncClusterKeyFiles() })
}

func (m *PGPKeyManager) syncClusterKeyFiles() error {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	if m.db == nil {
		return nil
	}
	var publicValue, privateValue string
	var publicVersion, privateVersion int64
	publicMissing, privateMissing := true, true
	rows, err := database.QueryContext(context.Background(), m.db, database.TimeoutSimpleSelect,
		`SELECT name, value, version FROM app_secrets WHERE name IN ('pgp_pub', 'pgp_priv_enc')`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var name, value string
		var version int64
		if err := rows.Scan(&name, &value, &version); err != nil {
			_ = rows.Close()
			return err
		}
		switch name {
		case "pgp_pub":
			publicValue, publicVersion, publicMissing = value, version, false
		case "pgp_priv_enc":
			privateValue, privateVersion, privateMissing = value, version, false
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if publicMissing && privateMissing {
		publicExists, publicErr := localPGPFileExists(m.pubPath())
		privateExists, privateErr := localPGPFileExists(m.privPath())
		if publicErr != nil {
			return publicErr
		}
		if privateErr != nil {
			return privateErr
		}
		if publicExists || privateExists {
			return errors.New("local PGP key files exist but the shared cluster keypair is missing; refusing to use a node-local keypair")
		}
		return nil
	}
	if publicMissing || privateMissing {
		return errors.New("cluster PGP key rows are incomplete")
	}
	if publicVersion != privateVersion {
		return errors.New("cluster PGP key rows have mismatched versions")
	}
	if publicValue == "" && privateValue == "" {
		for _, path := range []string{m.pubPath(), m.privPath()} {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		m.syncedVersion = publicVersion
		return nil
	}
	if publicValue == "" || privateValue == "" {
		return errors.New("cluster PGP key rows contain an incomplete keypair")
	}
	if publicVersion == m.syncedVersion {
		return nil
	}
	publicKey, err := base64.StdEncoding.DecodeString(publicValue)
	if err != nil {
		return errors.New("cluster public PGP key is invalid")
	}
	privateKey, err := base64.StdEncoding.DecodeString(privateValue)
	if err != nil {
		return errors.New("cluster encrypted private PGP key is invalid")
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	if err := writePGPFile(m.pubPath(), publicKey, 0o644); err != nil {
		return err
	}
	if err := writePGPFile(m.privPath(), privateKey, 0o600); err != nil {
		return err
	}
	m.syncedVersion = publicVersion
	return nil
}

func localPGPFileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func writePGPFile(path string, data []byte, mode os.FileMode) (retErr error) {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".pgp-sync-*")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer func() {
		if err := os.Remove(temp); err != nil && !errors.Is(err, os.ErrNotExist) {
			retErr = errors.Join(retErr, fmt.Errorf("remove temporary PGP key file: %w", err))
		}
	}()
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp, path); err != nil {
		return err
	}
	return syncPGPDirectory(dir)
}

// PublicKey returns the ASCII-armored public key.
func (m *PGPKeyManager) PublicKey() (string, error) {
	var publicKey string
	err := WithPGPKeyOperation(m, func() error {
		var err error
		publicKey, err = m.publicKeyLocked()
		return err
	})
	return publicKey, err
}

func (m *PGPKeyManager) publicKeyLocked() (string, error) {
	if err := m.syncClusterKeyFiles(); err != nil {
		return "", err
	}
	data, err := os.ReadFile(m.pubPath())
	if err != nil {
		return "", ErrNoKeypair
	}
	return string(data), nil
}

// PrivateKey returns the decrypted ASCII-armored private key (sensitive operation). A file that
// fails under the current installation_secret is tried with the previous one during the grace
// period, and a success re-encrypts it under the current one.
func (m *PGPKeyManager) PrivateKey() (string, error) {
	var privateKey string
	err := WithPGPKeyOperation(m, func() error {
		var err error
		privateKey, err = m.privateKeyLocked()
		return err
	})
	return privateKey, err
}

func (m *PGPKeyManager) privateKeyLocked() (string, error) {
	if err := m.syncClusterKeyFiles(); err != nil {
		return "", err
	}
	data, err := os.ReadFile(m.privPath())
	if err != nil {
		return "", ErrNoKeypair
	}
	candidates, err := m.installationSecretCandidates()
	if err != nil {
		return "", err
	}
	var lastErr error
	for index, candidate := range candidates {
		armored, decryptErr := util.DecryptAtRest(privateKeyKeyFor(candidate), string(data))
		if decryptErr != nil {
			lastErr = decryptErr
			continue
		}
		if index > 0 {
			if err := m.Rebase(candidate, candidates[0]); err != nil {
				return "", fmt.Errorf("rebase PGP private key to current installation secret: %w", err)
			}
		}
		return armored, nil
	}
	return "", lastErr
}

func (m *PGPKeyManager) entityLocked() (*openpgp.Entity, error) {
	armored, err := m.privateKeyLocked()
	if err != nil {
		return nil, err
	}
	ring, err := openpgp.ReadArmoredKeyRing(strings.NewReader(armored))
	if err != nil || len(ring) == 0 {
		return nil, fmt.Errorf("read private key: %w", err)
	}
	return ring[0], nil
}

// ImportPrivate installs an existing armored private key. A mismatch with the expected
// identity is reported through the returned warning, never an error.
func (m *PGPKeyManager) ImportPrivate(armored, expectedIdentity string) (warning string, err error) {
	ring, err := openpgp.ReadArmoredKeyRing(strings.NewReader(armored))
	if err != nil || len(ring) == 0 || ring[0].PrivateKey == nil {
		return "", errors.New("not a private key")
	}
	entity := ring[0]
	matched := false
	for name := range entity.Identities {
		if strings.Contains(name, expectedIdentity) {
			matched = true
		}
	}
	if !matched {
		warning = "identity_mismatch"
	}
	now := time.Now().UTC()
	var expires any
	if life, ok := entityExpiry(entity); ok {
		expires = life
	}
	if m.db == nil {
		return "", errors.New("server database is unavailable")
	}
	err = WithPGPKeyOperation(m, func() (retErr error) {
		stagedPublic := m.pubPath() + ".import"
		stagedPrivate := m.privPath() + ".import"
		defer func() {
			for _, path := range []string{stagedPublic, stagedPrivate} {
				if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
					retErr = errors.Join(retErr, fmt.Errorf("remove staged PGP import file: %w", removeErr))
				}
			}
		}()
		if err := m.saveToPaths(entity, stagedPublic, stagedPrivate); err != nil {
			return err
		}
		fingerprint := strings.ToUpper(hex.EncodeToString(entity.PrimaryKey.Fingerprint))
		if err := m.db.Write(context.Background(), func(tx *sql.Tx) error {
			if _, err := tx.Exec(`INSERT INTO security_keypair (id, fingerprint, created_at, expires_at, keyservers_published, revoked)
				VALUES (1, ?, ?, ?, '{}', 0)
				ON CONFLICT(id) DO UPDATE SET fingerprint = excluded.fingerprint, created_at = excluded.created_at,
				expires_at = excluded.expires_at, keyservers_published = '{}', revoked = 0`, fingerprint, now, expires); err != nil {
				return err
			}
			return m.persistPGPFiles(tx, stagedPublic, stagedPrivate)
		}); err != nil {
			return err
		}
		if err := os.Rename(stagedPublic, m.pubPath()); err != nil {
			return err
		}
		if err := os.Rename(stagedPrivate, m.privPath()); err != nil {
			return err
		}
		return syncPGPDirectory(m.dir)
	})
	return warning, err
}

func entityExpiry(e *openpgp.Entity) (time.Time, bool) {
	for _, id := range e.Identities {
		if id.SelfSignature != nil && id.SelfSignature.KeyLifetimeSecs != nil {
			return e.PrimaryKey.CreationTime.Add(time.Duration(*id.SelfSignature.KeyLifetimeSecs) * time.Second), true
		}
	}
	return time.Time{}, false
}

// Delete removes both key files and marks the keypair revoked; the fingerprint stays for history.
func (m *PGPKeyManager) Delete() error {
	return WithPGPKeyOperation(m, func() error {
		if m.db == nil {
			return errors.New("server database is unavailable")
		}
		if err := m.db.Write(context.Background(), func(tx *sql.Tx) error {
			if _, err := tx.Exec(`UPDATE security_keypair SET revoked = 1 WHERE id = 1`); err != nil {
				return err
			}
			_, err := tx.Exec(`UPDATE app_secrets SET value = '', version = version + 1, updated_at = CURRENT_TIMESTAMP WHERE name IN ('pgp_pub', 'pgp_priv_enc')`)
			return err
		}); err != nil {
			return err
		}
		for _, path := range []string{m.pubPath(), m.privPath(), m.oldPrivPath()} {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		m.removeStagedRotation()
		if err := syncPGPDirectory(m.dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
}

// Encrypt encrypts plaintext to the project key and returns an ASCII-armored message.
func (m *PGPKeyManager) Encrypt(plaintext []byte) ([]byte, error) {
	var encrypted []byte
	err := WithPGPKeyOperation(m, func() error {
		var err error
		encrypted, err = m.encryptLocked(plaintext)
		return err
	})
	return encrypted, err
}

func (m *PGPKeyManager) encryptLocked(plaintext []byte) ([]byte, error) {
	armoredPub, err := m.publicKeyLocked()
	if err != nil {
		return nil, err
	}
	ring, err := openpgp.ReadArmoredKeyRing(strings.NewReader(armoredPub))
	if err != nil {
		return nil, err
	}
	return pgpEncrypt(ring, plaintext)
}

// Decrypt decrypts an ASCII-armored message addressed to the project key.
func (m *PGPKeyManager) Decrypt(message []byte) ([]byte, error) {
	var plaintext []byte
	err := WithPGPKeyOperation(m, func() error {
		var err error
		plaintext, err = m.decryptLocked(message)
		return err
	})
	return plaintext, err
}

func (m *PGPKeyManager) decryptLocked(message []byte) ([]byte, error) {
	entity, err := m.entityLocked()
	if err != nil {
		return nil, err
	}
	plain, currentErr := decryptPGPMessage(entity, message)
	if currentErr == nil {
		return plain, nil
	}
	previous, previousErr := m.previousEntity()
	if previousErr == nil {
		if plain, err := decryptPGPMessage(previous, message); err == nil {
			return plain, nil
		}
	}
	return nil, currentErr
}

func decryptPGPMessage(entity *openpgp.Entity, message []byte) ([]byte, error) {
	block, err := armor.Decode(bytes.NewReader(message))
	if err != nil {
		return nil, err
	}
	md, err := openpgp.ReadMessage(block.Body, openpgp.EntityList{entity}, nil, nil)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(md.UnverifiedBody, 1<<20))
}

func (m *PGPKeyManager) previousEntity() (*openpgp.Entity, error) {
	info, err := os.Stat(m.oldPrivPath())
	if err != nil {
		return nil, err
	}
	if time.Since(info.ModTime()) >= 30*24*time.Hour {
		return nil, errors.New("previous PGP key retention expired")
	}
	data, err := os.ReadFile(m.oldPrivPath())
	if err != nil {
		return nil, err
	}
	candidates, err := m.installationSecretCandidates()
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, candidate := range candidates {
		armored, decryptErr := util.DecryptAtRest(privateKeyKeyFor(candidate), string(data))
		if decryptErr != nil {
			lastErr = decryptErr
			continue
		}
		ring, parseErr := openpgp.ReadArmoredKeyRing(strings.NewReader(armored))
		if parseErr != nil || len(ring) == 0 {
			return nil, errors.New("read previous PGP private key")
		}
		return ring[0], nil
	}
	return nil, lastErr
}

func pgpEncrypt(recipients openpgp.EntityList, plaintext []byte) ([]byte, error) {
	var out bytes.Buffer
	armorW, err := armor.Encode(&out, "PGP MESSAGE", nil)
	if err != nil {
		return nil, err
	}
	w, err := openpgp.Encrypt(armorW, recipients, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(plaintext); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	if err := armorW.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// EncryptToArmoredKey encrypts plaintext to an armored public key (a researcher or admin key).
func EncryptToArmoredKey(armoredPub string, plaintext []byte) ([]byte, error) {
	ring, err := openpgp.ReadArmoredKeyRing(strings.NewReader(armoredPub))
	if err != nil || len(ring) == 0 {
		return nil, errors.New("invalid public key")
	}
	return pgpEncrypt(ring, plaintext)
}

// ValidatePublicKey checks that armored holds an encryption-capable public key and
// returns it re-armored (private material, if any was pasted by mistake, is dropped).
func ValidatePublicKey(armored string) (string, error) {
	if len(armored) > researcherKeyMaxBytes {
		return "", errors.New("key too large")
	}
	ring, err := openpgp.ReadArmoredKeyRing(strings.NewReader(armored))
	if err != nil || len(ring) == 0 {
		return "", errors.New("invalid public key")
	}
	if _, ok := ring[0].EncryptionKey(time.Now()); !ok {
		return "", errors.New("key cannot encrypt")
	}
	var out bytes.Buffer
	w, err := armor.Encode(&out, openpgp.PublicKeyType, nil)
	if err != nil {
		return "", err
	}
	if err := ring[0].Serialize(w); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	return out.String(), nil
}

// FetchResearcherKey resolves a researcher key given either a pasted armored block or an
// https URL, and returns the validated armored public key. URL fetches refuse private,
// loopback and link-local addresses, do not follow redirects and are size and time capped.
func FetchResearcherKey(ctx context.Context, input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", nil
	}
	if !strings.HasPrefix(input, "https://") {
		return ValidatePublicKey(input)
	}
	if len(input) > 2048 {
		return "", errors.New("url too long")
	}
	u, err := url.Parse(input)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", errors.New("invalid url")
	}
	body, err := safeHTTPSGet(ctx, u.String(), researcherKeyMaxBytes)
	if err != nil {
		return "", err
	}
	return ValidatePublicKey(string(body))
}

// blockedAddr reports whether ip must never be contacted on behalf of a visitor.
func blockedAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified()
}

// safeHTTPSGet performs a bounded GET whose connections are checked after DNS resolution.
func safeHTTPSGet(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	dialer := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil || blockedAddr(ip) {
				return errors.New("address not allowed")
			}
			return nil
		},
	}
	client := &http.Client{
		Timeout:       10 * time.Second,
		Transport:     &http.Transport{DialContext: dialer.DialContext, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
}

// PublishToKeyservers POSTs the public key to every keyserver and records which accepted it.
func (m *PGPKeyManager) PublishToKeyservers(ctx context.Context, keyservers []string) (map[string]error, error) {
	armoredPub, err := m.PublicKey()
	if err != nil {
		return nil, err
	}
	info, err := m.Info()
	if err != nil {
		return nil, err
	}
	results := map[string]error{}
	keyserverPublishMu.Lock()
	defer keyserverPublishMu.Unlock()
	state, err := m.publishState()
	if err != nil {
		return nil, err
	}
	if state.Fingerprints[info.Fingerprint] == nil {
		state.Fingerprints[info.Fingerprint] = map[string]keyserverPublishStateRecord{}
	}
	byServer := state.Fingerprints[info.Fingerprint]
	changed := false
	for _, ks := range keyservers {
		ks = strings.TrimRight(strings.TrimSpace(ks), "/")
		if ks == "" {
			continue
		}
		if rec, ok := byServer[ks]; ok && rec.PublishedAt != nil {
			continue
		}
		publisher := m.publisher
		if publisher == nil {
			publisher = publishKey
		}
		results[ks] = publisher(ctx, ks, armoredPub)
		rec := byServer[ks]
		rec.Attempts++
		if results[ks] == nil {
			now := time.Now().UTC()
			rec.PublishedAt = &now
			rec.NextAttempt = nil
			info.KeyserversPublished[ks] = now
		} else if retryableKeyserverError(results[ks]) && rec.Attempts < maxKeyserverPublishAttempts {
			delay := keyserverRetryDelays[rec.Attempts-1]
			next := time.Now().UTC().Add(delay)
			rec.NextAttempt = &next
		} else {
			rec.Final = true
		}
		byServer[ks] = rec
		changed = true
	}
	raw, _ := json.Marshal(info.KeyserversPublished)
	_, err = database.ExecContext(context.Background(), m.db, database.TimeoutWrite, `UPDATE security_keypair SET keyservers_published = ? WHERE id = 1`, string(raw))
	if err == nil && changed {
		err = m.savePublishState(state)
	}
	return results, err
}

// RetryKeyserverPublishes processes persisted publish attempts whose backoff elapsed.
func (m *PGPKeyManager) RetryKeyserverPublishes(ctx context.Context) error {
	info, err := m.Info()
	if err != nil {
		if errors.Is(err, ErrNoKeypair) {
			return nil
		}
		return err
	}
	armoredPub, err := m.PublicKey()
	if err != nil {
		return err
	}
	keyserverPublishMu.Lock()
	defer keyserverPublishMu.Unlock()
	state, err := m.publishState()
	if err != nil {
		return err
	}
	byServer := state.Fingerprints[info.Fingerprint]
	if len(byServer) == 0 {
		return nil
	}
	publisher := m.publisher
	if publisher == nil {
		publisher = publishKey
	}
	now := time.Now().UTC()
	for server, rec := range byServer {
		if rec.PublishedAt != nil || rec.Final || rec.NextAttempt == nil || rec.NextAttempt.After(now) {
			continue
		}
		err := publisher(ctx, server, armoredPub)
		rec.Attempts++
		if err == nil {
			rec.PublishedAt = &now
			rec.NextAttempt = nil
			info.KeyserversPublished[server] = now
		} else if retryableKeyserverError(err) && rec.Attempts < maxKeyserverPublishAttempts {
			delay := keyserverRetryDelays[rec.Attempts-1]
			next := now.Add(delay)
			rec.NextAttempt = &next
		} else {
			rec.Final = true
		}
		byServer[server] = rec
	}
	raw, err := json.Marshal(info.KeyserversPublished)
	if err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, m.db, database.TimeoutWrite, `UPDATE security_keypair SET keyservers_published = ? WHERE id = 1`, string(raw)); err != nil {
		return err
	}
	return m.savePublishState(state)
}

func retryableKeyserverError(err error) bool {
	var networkErr net.Error
	if errors.As(err, &networkErr) {
		return true
	}
	message := err.Error()
	var status int
	if _, scanErr := fmt.Sscanf(message, "status %d", &status); scanErr != nil {
		return true
	}
	return status == http.StatusTooManyRequests || status >= 500
}

func publishKey(ctx context.Context, keyserver, armoredPub string) error {
	hosts, valid := config.NormalizeKeyserverHosts([]string{keyserver})
	if !valid || len(hosts) != 1 {
		return errors.New("keyserver must be a valid bare host name")
	}
	keyserverURL := "https://" + hosts[0]
	var err error
	var req *http.Request
	if hosts[0] == "keys.openpgp.org" {
		body, _ := json.Marshal(map[string]string{"keytext": armoredPub})
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, keyserverURL+"/vks/v1/upload", bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
		}
	} else {
		form := url.Values{"keytext": {armoredPub}}
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, keyserverURL+"/pks/add", strings.NewReader(form.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}
