// Package secret holds the project-level cryptographic secrets of AI.md requirements
// "Cryptographic Keys": installation_secret, cookie_signing_key and csrf_token_secret.
// They live in server.db (table app_secrets), are included in every backup and are
// never logged or returned in plaintext by any API; cluster enrollment carries
// the rows only inside the token-authenticated encrypted bootstrap payload.
package secret

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
)

// Names of the app_secrets rows.
const (
	InstallationSecret = "installation_secret"
	CookieSigningKey   = "cookie_signing_key"
	CSRFTokenSecret    = "csrf_token_secret"
)

const (
	// keyBytes is the length of every secret: 32 bytes (256 bits) of crypto/rand
	keyBytes = 32
	// previousSuffix and untilSuffix name the rows that keep the previous value and its expiry
	previousSuffix = "_previous"
	untilSuffix    = "_previous_until"
	// InstallationGrace and CookieGrace keep the previous value valid for 7 days (PART 11 "Rotation contract")
	InstallationGrace = 7 * 24 * time.Hour
	CookieGrace       = 7 * 24 * time.Hour
	// timestampLayout is the text form of created_at and rotated_at, the layout SQLite's own
	// CURRENT_TIMESTAMP produces, so every row parses the same way
	timestampLayout = "2006-01-02 15:04:05"
	// CookieMaxAge and CSRFMaxAge are the automatic rotation intervals: 90 and 180 days
	CookieMaxAge = 90 * 24 * time.Hour
	CSRFMaxAge   = 180 * 24 * time.Hour
)

// ErrRotationPending is returned when a second rotation is requested while rows that
// depend on the previous value have not all been re-encrypted yet.
var ErrRotationPending = errors.New("a previous value is still in use by unfinished rows")

// ErrUnknownSecret is returned for a name that is not a project-level secret.
var ErrUnknownSecret = errors.New("unknown secret")

// ErrRotationNoQuorum is returned when a cluster cannot reach a majority of
// the recently healthy nodes before rotating a shared secret.
var ErrRotationNoQuorum = errors.New("cluster secret rotation requires a healthy-node quorum")

// Store reads and rotates the secrets in app_secrets.
type Store struct {
	db          *database.Store
	now         func() time.Time
	mutex       sync.Mutex
	clusterMode func() bool
}

// RotationIntent contains the non-secret audit context that must survive an
// interrupted app-secret rotation.
type RotationIntent struct {
	Name      string `json:"name"`
	Actor     string `json:"actor"`
	Reason    string `json:"reason"`
	Source    string `json:"source"`
	StartedAt string `json:"started_at"`
	Event     string `json:"event"`
}

// RotationAuditHook writes a completed or recovered secret-rotation audit event.
type RotationAuditHook func(RotationIntent, bool) error

var rotationAuditHook RotationAuditHook

// SetRotationAuditHook configures the process audit sink for app-secret rotations.
func SetRotationAuditHook(hook RotationAuditHook) { rotationAuditHook = hook }

// NewStore returns a store over the server database.
func NewStore(db *database.Store) *Store {
	return &Store{db: db, now: time.Now}
}

var (
	defaultMutex sync.RWMutex
	defaultStore *Store
)

// SetDefault installs the process-wide store used by middleware that has no handle.
func SetDefault(store *Store) {
	defaultMutex.Lock()
	defaultStore = store
	defaultMutex.Unlock()
}

// Default returns the process-wide store, or nil before startup installed one.
func Default() *Store {
	defaultMutex.RLock()
	defer defaultMutex.RUnlock()
	return defaultStore
}

// isKnown reports whether name is a project-level secret handled by this store.
func isKnown(name string) bool {
	switch name {
	case InstallationSecret, CookieSigningKey, CSRFTokenSecret:
		return true
	}
	return false
}

// graceFor returns how long a previous value of name stays valid after rotation.
func graceFor(name string) time.Duration {
	switch name {
	case InstallationSecret:
		return InstallationGrace
	case CookieSigningKey:
		return CookieGrace
	}
	return 0
}

// generate returns 32 bytes from crypto/rand.
func generate() ([]byte, error) {
	value := make([]byte, keyBytes)
	if _, err := rand.Read(value); err != nil {
		return nil, fmt.Errorf("generating secret: %w", err)
	}
	return value, nil
}

// read returns the decoded value of one row, or sql.ErrNoRows.
func (s *Store) read(name string) ([]byte, error) {
	var encoded string
	err := database.QueryRowContext(context.Background(), s.db, database.TimeoutSimpleSelect,
		`SELECT value FROM app_secrets WHERE name = ?`, name).Scan(&encoded)
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(encoded)
}

// timestamp returns the current UTC time in the stored text layout.
func (s *Store) timestamp() string {
	return s.now().UTC().Format(timestampLayout)
}

// remove deletes one row.
func (s *Store) remove(name string) error {
	_, err := database.ExecContext(context.Background(), s.db, database.TimeoutWrite,
		`DELETE FROM app_secrets WHERE name = ?`, name)
	return err
}

// EnsureAll generates every missing secret on first start, before any user-visible
// operation. INSERT OR IGNORE keeps the first writer's value when two nodes race.
func (s *Store) EnsureAll() error {
	for _, name := range []string{InstallationSecret, CookieSigningKey, CSRFTokenSecret} {
		if _, err := s.Current(name); err == nil {
			continue
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		value, err := generate()
		if err != nil {
			return err
		}
		if _, err := database.ExecContext(context.Background(), s.db, database.TimeoutWrite,
			`INSERT OR IGNORE INTO app_secrets (name, value, version, updated_at) VALUES (?, ?, 1, ?)`,
			name, base64.StdEncoding.EncodeToString(value), s.timestamp()); err != nil {
			return err
		}
	}
	return nil
}

// Current returns the current value of a secret.
func (s *Store) Current(name string) ([]byte, error) {
	if !isKnown(name) {
		return nil, ErrUnknownSecret
	}
	return s.read(name)
}

// Version returns the monotonically increasing version for a generated secret.
func (s *Store) Version(name string) (int64, error) {
	if !isKnown(name) {
		return 0, ErrUnknownSecret
	}
	var version int64
	err := database.QueryRowContext(context.Background(), s.db, database.TimeoutSimpleSelect,
		`SELECT version FROM app_secrets WHERE name = ?`, name).Scan(&version)
	return version, err
}

// Candidates returns the current value first, then the previous value while its grace
// period has not passed: a value that fails under the current key is tried with the
// previous key (PART 11 "Reads during grace").
func (s *Store) Candidates(name string) ([][]byte, error) {
	current, err := s.Current(name)
	if err != nil {
		return nil, err
	}
	candidates := [][]byte{current}

	var untilText string
	err = database.QueryRowContext(context.Background(), s.db, database.TimeoutSimpleSelect,
		`SELECT value FROM app_secrets WHERE name = ?`, name+untilSuffix).Scan(&untilText)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return candidates, nil
		}
		return nil, err
	}
	until, err := time.Parse(time.RFC3339, untilText)
	if err != nil || !s.now().Before(until) {
		return candidates, nil
	}
	previous, err := s.read(name + previousSuffix)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return candidates, nil
		}
		return nil, err
	}
	return append(candidates, previous), nil
}

// RotateOptions steer one rotation.
type RotateOptions struct {
	// Pending counts the rows still readable only with the previous value; a second
	// rotation is refused while it is above zero. Nil means no dependent rows exist.
	Pending func() (int, error)
	// Rebase re-encrypts or re-bases every dependent row from the old value to the new
	// one, eagerly. It must be safe to run again: a row already done is skipped.
	Rebase func(oldValue, newValue []byte) error
	Actor  string
	Reason string
	Source string
	Event  string
}

// Rotate replaces a secret following the PART 11 "Rotation contract": (1) write the
// previous-value rows, (2) generate and persist the new value, (3) rebase every dependent
// row eagerly. The previous value is stored before the new one is used, so a crash or a
// failed step loses nothing.
func (s *Store) Rotate(name string, options RotateOptions) error {
	if !isKnown(name) {
		return ErrUnknownSecret
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()

	newValue, err := generate()
	if err != nil {
		return err
	}
	var oldValue []byte
	err = s.db.Write(context.Background(), func(tx *sql.Tx) error {
		clusterMode := s.isClusterMode()
		releaseLock, err := acquireRotationLock(context.Background(), tx, s.db, name, clusterMode)
		if err != nil {
			return err
		}
		return rotationLockScope(releaseLock, func() error {
			if err := verifyRotationQuorum(context.Background(), tx, s.db, name, clusterMode); err != nil {
				return err
			}
			var encoded string
			var version int64
			if err := tx.QueryRowContext(context.Background(), `SELECT value, version FROM app_secrets WHERE name = ?`, name).Scan(&encoded, &version); err != nil {
				return err
			}
			oldValue, err = base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return fmt.Errorf("decode current %s: %w", name, err)
			}
			var previousValue string
			previousErr := tx.QueryRowContext(context.Background(), `SELECT value FROM app_secrets WHERE name = ?`, name+previousSuffix).Scan(&previousValue)
			if previousErr == nil && options.Pending != nil {
				pending, pendingErr := options.Pending()
				if pendingErr != nil {
					return pendingErr
				}
				if pending > 0 {
					return ErrRotationPending
				}
			} else if previousErr != nil && !errors.Is(previousErr, sql.ErrNoRows) {
				return previousErr
			}
			if grace := graceFor(name); grace > 0 {
				if err := writeSecretTx(context.Background(), tx, name+previousSuffix, oldValue, version, s.timestamp()); err != nil {
					return err
				}
				if err := writeSecretTextTx(context.Background(), tx, name+untilSuffix, s.now().UTC().Add(grace).Format(time.RFC3339), s.timestamp()); err != nil {
					return err
				}
			}
			if name != CSRFTokenSecret {
				intent := RotationIntent{Name: name, Actor: options.Actor, Reason: options.Reason, Source: options.Source, StartedAt: s.now().UTC().Format(time.RFC3339), Event: options.Event}
				if intent.Actor == "" {
					intent.Actor = "local"
				}
				if intent.Reason == "" {
					intent.Reason = "secret rotation"
				}
				if intent.Source == "" {
					intent.Source = "local"
				}
				encodedIntent, marshalErr := json.Marshal(intent)
				if marshalErr != nil {
					return marshalErr
				}
				if err := writeSecretTextTx(context.Background(), tx, name+"_rotation_audit", string(encodedIntent), s.timestamp()); err != nil {
					return err
				}
			}
			_, err = tx.ExecContext(context.Background(), `UPDATE app_secrets SET value = ?, version = ?, updated_at = ? WHERE name = ?`,
				base64.StdEncoding.EncodeToString(newValue), version+1, s.timestamp(), name)
			return err
		})
	})
	if err != nil {
		return err
	}
	if options.Rebase != nil {
		if err := options.Rebase(oldValue, newValue); err != nil {
			return fmt.Errorf("rebasing rows after rotating %s: %w", name, err)
		}
	}
	if err := s.finishRotationAudit(name, options.Event, false); err != nil {
		return err
	}
	return nil
}

// RecoverRotationAudits emits retained rotation intents as recovered events,
// then removes each intent only after the audit sink accepts it.
func (s *Store) RecoverRotationAudits() error {
	rows, err := database.QueryContext(context.Background(), s.db, database.TimeoutSimpleSelect, `SELECT name, value FROM app_secrets`)
	if err != nil {
		return err
	}
	type pendingIntent struct{ name, value string }
	var pending []pendingIntent
	for rows.Next() {
		var rowName, raw string
		if err := rows.Scan(&rowName, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		if strings.HasSuffix(rowName, "_rotation_audit") {
			pending = append(pending, pendingIntent{rowName, raw})
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, row := range pending {
		var intent RotationIntent
		if err := json.Unmarshal([]byte(row.value), &intent); err != nil {
			return fmt.Errorf("decode rotation audit intent %s: %w", row.name, err)
		}
		if err := s.finishRotationAudit(intent.Name, "", true); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) finishRotationAudit(name, event string, recovered bool) error {
	if rotationAuditHook != nil {
		var raw string
		if err := database.QueryRowContext(context.Background(), s.db, database.TimeoutSimpleSelect, `SELECT value FROM app_secrets WHERE name = ?`, name+"_rotation_audit").Scan(&raw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		var intent RotationIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return err
		}
		if event != "" {
			intent.Event = event
		}
		if err := rotationAuditHook(intent, recovered); err != nil {
			return err
		}
	}
	return s.remove(name + "_rotation_audit")
}

// CompleteRotationAudit emits the durable intent for a non-app-secret key
// rotation after its key-specific rebase protocol has completed.
func (s *Store) CompleteRotationAudit(name, event string, recovered ...bool) error {
	wasRecovered := len(recovered) > 0 && recovered[0]
	return s.finishRotationAudit(name, event, wasRecovered)
}

// WithRotationLock runs operation while holding the cluster-wide rotation lock and
// after the healthy-node quorum check. The transaction stays open for the entire
// callback, so callers must perform writes to this database through tx.
func (s *Store) WithRotationLock(name string, operation func(*sql.Tx) error) error {
	if s == nil || s.db == nil {
		return errors.New("secret store database is unavailable")
	}
	if operation == nil {
		return errors.New("secret rotation operation is required")
	}
	return s.db.Write(context.Background(), func(tx *sql.Tx) error {
		clusterMode := s.isClusterMode()
		releaseLock, err := acquireRotationLock(context.Background(), tx, s.db, name, clusterMode)
		if err != nil {
			if errors.Is(err, ErrRotationNoQuorum) {
				return failRotationQuorum(name, 0, 0)
			}
			return err
		}
		return rotationLockScope(releaseLock, func() error {
			if err := verifyRotationQuorum(context.Background(), tx, s.db, name, clusterMode); err != nil {
				return err
			}
			return operation(tx)
		})
	})
}

func rotationLockScope(release func() error, operation func() error) (err error) {
	defer func() {
		if release != nil {
			err = errors.Join(err, release())
		}
	}()
	return operation()
}

func writeSecretTx(ctx context.Context, tx *sql.Tx, name string, value []byte, version int64, now string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO app_secrets (name, value, version, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET value = excluded.value, version = excluded.version, updated_at = excluded.updated_at`,
		name, base64.StdEncoding.EncodeToString(value), version, now)
	return err
}

func writeSecretTextTx(ctx context.Context, tx *sql.Tx, name, value, now string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO app_secrets (name, value, version, updated_at) VALUES (?, ?, 1, ?)
		ON CONFLICT(name) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, name, value, now)
	return err
}

func (s *Store) isClusterMode() bool {
	if s.clusterMode != nil {
		return s.clusterMode()
	}
	return s.db != nil && s.db.IsClusterPrimary()
}

func acquireRotationLock(ctx context.Context, tx *sql.Tx, db *database.Store, name string, clusterMode bool) (func() error, error) {
	if !clusterMode {
		return nil, nil
	}
	lockName := "rotate:" + name
	switch db.Dialect() {
	case "sqlite":
		if _, err := tx.ExecContext(ctx, `INSERT INTO cluster_locks (lock_name, locked_at) VALUES (?, ?) ON CONFLICT(lock_name) DO NOTHING`, lockName, dbtime.FormatSQLTimestamp(time.Now())); err != nil {
			return nil, err
		}
		_, err := tx.ExecContext(ctx, `UPDATE cluster_locks SET locked_at = ? WHERE lock_name = ?`, dbtime.FormatSQLTimestamp(time.Now()), lockName)
		return nil, err
	case "postgres", "postgresql", "pgsql", "pgx":
		key := advisoryLockKey(lockName)
		var locked bool
		if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(?)`, key).Scan(&locked); err != nil {
			return nil, err
		}
		if !locked {
			return nil, ErrRotationNoQuorum
		}
		return nil, nil
	case "mysql", "mariadb":
		var acquired sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT GET_LOCK(?, 0)`, lockName).Scan(&acquired); err != nil {
			return nil, err
		}
		if !acquired.Valid || acquired.Int64 != 1 {
			return nil, ErrRotationNoQuorum
		}
		return func() error {
			var released sql.NullInt64
			if err := tx.QueryRowContext(ctx, `SELECT RELEASE_LOCK(?)`, lockName).Scan(&released); err != nil {
				return err
			}
			if !released.Valid || released.Int64 != 1 {
				return errors.New("release cluster secret rotation lock")
			}
			return nil
		}, nil
	case "mssql", "sqlserver":
		key := advisoryLockKey(lockName)
		var result int
		if err := tx.QueryRowContext(ctx, `DECLARE @result INT; EXEC @result = sp_getapplock @Resource = ?, @LockMode = 'Exclusive', @LockOwner = 'Transaction', @LockTimeout = 0; SELECT @result`, fmt.Sprintf("wthr:%d", key)).Scan(&result); err != nil {
			return nil, err
		}
		if result < 0 {
			return nil, ErrRotationNoQuorum
		}
		return nil, nil
	default:
		return nil, fmt.Errorf("cluster secret rotation locks are unsupported for database dialect %q", db.Dialect())
	}
}

func advisoryLockKey(name string) int64 {
	digest := sha256.Sum256([]byte(name))
	return int64(binary.BigEndian.Uint64(digest[:8]))
}

func verifyRotationQuorum(ctx context.Context, tx *sql.Tx, db *database.Store, name string, clusterMode bool) error {
	if !clusterMode {
		return nil
	}
	var clusterRows int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM cluster_nodes`).Scan(&clusterRows); err != nil {
		return fmt.Errorf("check cluster membership before secret rotation: %w", err)
	}
	if clusterRows == 0 {
		return failRotationQuorum(name, 0, 0)
	}
	rows, err := tx.QueryContext(ctx, `SELECT s.status, s.last_heartbeat, c.is_healthy FROM server_nodes s INNER JOIN cluster_nodes c ON c.node_id = s.node_id`)
	if err != nil {
		return fmt.Errorf("read cluster health before secret rotation: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var healthy int
	cutoff := time.Now().UTC().Add(-90 * time.Second)
	for rows.Next() {
		var status string
		var heartbeat interface{}
		var isHealthy bool
		if err := rows.Scan(&status, &heartbeat, &isHealthy); err != nil {
			return err
		}
		last, ok := dbtime.ParseStoredTimestamp(heartbeat)
		if isHealthy && ok && !last.Before(cutoff) && (status == "healthy" || status == "online") {
			healthy++
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if clusterRows == 0 || healthy < clusterRows/2+1 {
		return failRotationQuorum(name, healthy, clusterRows)
	}
	return nil
}

func failRotationQuorum(name string, healthy, total int) error {
	log.Printf("SECURITY: cluster.rotation_aborted_no_quorum secret=%s healthy_nodes=%d total_nodes=%d", name, healthy, total)
	return ErrRotationNoQuorum
}

// RetireExpired deletes every previous value whose grace period has passed (PART 11
// "Retirement"). It returns the names that were retired.
func (s *Store) RetireExpired() ([]string, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	var retired []string
	for _, name := range []string{InstallationSecret, CookieSigningKey} {
		var untilText string
		err := database.QueryRowContext(context.Background(), s.db, database.TimeoutSimpleSelect,
			`SELECT value FROM app_secrets WHERE name = ?`, name+untilSuffix).Scan(&untilText)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return retired, err
		}
		if until, parseErr := time.Parse(time.RFC3339, untilText); parseErr == nil && s.now().Before(until) {
			continue
		}
		if err := s.remove(name + previousSuffix); err != nil {
			return retired, err
		}
		if err := s.remove(name + untilSuffix); err != nil {
			return retired, err
		}
		retired = append(retired, name)
	}
	return retired, nil
}

// parseTimestamp reads a stored time in either layout the SQLite driver returns: the
// CURRENT_TIMESTAMP text, or RFC 3339 for a DATETIME column.
func parseTimestamp(text string) (time.Time, error) {
	if parsed, err := time.Parse(timestampLayout, text); err == nil {
		return parsed, nil
	}
	return time.Parse(time.RFC3339, text)
}

// Age returns how long ago a secret was created or last rotated.
func (s *Store) Age(name string) (time.Duration, error) {
	if !isKnown(name) {
		return 0, ErrUnknownSecret
	}
	var updated string
	err := database.QueryRowContext(context.Background(), s.db, database.TimeoutSimpleSelect,
		`SELECT updated_at FROM app_secrets WHERE name = ?`, name).Scan(&updated)
	if err != nil {
		return 0, err
	}
	since, err := parseTimestamp(updated)
	if err != nil {
		return 0, fmt.Errorf("reading updated_at of %s: %w", name, err)
	}
	return s.now().Sub(since), nil
}

// Maintain retires expired previous values and rotates csrf_token_secret after
// its 180-day automatic interval. Cookie rotation has its own daily task.
func (s *Store) Maintain() (rotated []string, err error) {
	if _, err := s.RetireExpired(); err != nil {
		return nil, err
	}
	for name, maxAge := range map[string]time.Duration{CSRFTokenSecret: CSRFMaxAge} {
		age, ageErr := s.Age(name)
		if ageErr != nil {
			return rotated, ageErr
		}
		if age < maxAge {
			continue
		}
		if err := s.Rotate(name, RotateOptions{}); err != nil {
			return rotated, err
		}
		rotated = append(rotated, name)
	}
	return rotated, nil
}

// RotateCookieIfDue rotates the shared cookie key only after its scheduled age
// and only when no previous key is still in its overlap period.
func (s *Store) RotateCookieIfDue() (bool, error) {
	age, err := s.Age(CookieSigningKey)
	if err != nil {
		return false, err
	}
	if age < CookieMaxAge {
		return false, nil
	}
	if _, err := s.read(CookieSigningKey + previousSuffix); err == nil {
		return false, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if err := s.Rotate(CookieSigningKey, RotateOptions{
		Actor: "scheduler", Reason: "scheduled 90-day rotation", Source: "local",
		Event: "security.cookie_signing_key_rotated",
	}); err != nil {
		return false, err
	}
	return true, nil
}
