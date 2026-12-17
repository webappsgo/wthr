package secret

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	_ "modernc.org/sqlite"
)

func newTestStore(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	if config.GetGlobalConfig() == nil {
		config.SetGlobalConfig(config.DefaultAppConfig())
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
	}
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	if _, err := db.DB().Exec(`CREATE TABLE app_secrets (
		name TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		version INTEGER NOT NULL DEFAULT 1,
		updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`CREATE TABLE cluster_nodes (node_id TEXT PRIMARY KEY, is_healthy INTEGER NOT NULL DEFAULT 1)`,
		`CREATE TABLE server_nodes (node_id TEXT PRIMARY KEY, status TEXT, last_heartbeat DATETIME)`,
		`CREATE TABLE cluster_locks (lock_name VARCHAR(128) PRIMARY KEY, locked_at DATETIME NOT NULL)`,
	} {
		if _, err := db.DB().Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	clock := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	store := NewStore(db)
	store.now = func() time.Time { return clock }
	return store, &clock
}

func TestSecretVersionIncrementsOnRotation(t *testing.T) {
	store, _ := newTestStore(t)
	if err := store.EnsureAll(); err != nil {
		t.Fatal(err)
	}
	version, err := store.Version(InstallationSecret)
	if err != nil || version != 1 {
		t.Fatalf("initial version = %d, %v; want 1", version, err)
	}
	if err := store.Rotate(InstallationSecret, RotateOptions{}); err != nil {
		t.Fatal(err)
	}
	version, err = store.Version(InstallationSecret)
	if err != nil || version != 2 {
		t.Fatalf("rotated version = %d, %v; want 2", version, err)
	}
}

func TestCookieRotationIsDueOnlyAfterGraceAndKeepsRotationIntent(t *testing.T) {
	store, clock := newTestStore(t)
	if err := store.EnsureAll(); err != nil {
		t.Fatal(err)
	}
	if rotated, err := store.RotateCookieIfDue(); err != nil || rotated {
		t.Fatalf("fresh cookie key rotation = %v, %v; want false, nil", rotated, err)
	}
	old := clock.Add(-CookieMaxAge)
	if _, err := store.db.ExecContext(context.Background(), `UPDATE app_secrets SET updated_at = ? WHERE name = ?`, old.Format(timestampLayout), CookieSigningKey); err != nil {
		t.Fatal(err)
	}
	var audited RotationIntent
	var recovered bool
	SetRotationAuditHook(func(intent RotationIntent, wasRecovered bool) error {
		audited, recovered = intent, wasRecovered
		return nil
	})
	t.Cleanup(func() { SetRotationAuditHook(nil) })
	rotated, err := store.RotateCookieIfDue()
	if err != nil || !rotated {
		t.Fatalf("due cookie rotation = %v, %v; want true, nil", rotated, err)
	}
	if audited.Actor != "scheduler" || audited.Reason != "scheduled 90-day rotation" || audited.Source != "local" || audited.Event != "security.cookie_signing_key_rotated" || recovered {
		t.Fatalf("rotation audit = %#v, recovered=%v", audited, recovered)
	}
	if _, err := store.read(CookieSigningKey + "_rotation_audit"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("completed rotation intent remains: %v", err)
	}
}

func TestRotationAuditIntentRecoversWithRecoveredMarker(t *testing.T) {
	store, _ := newTestStore(t)
	if err := store.EnsureAll(); err != nil {
		t.Fatal(err)
	}
	intent := RotationIntent{Name: CookieSigningKey, Actor: "scheduler", Reason: "scheduled 90-day rotation", Source: "local", Event: "security.cookie_signing_key_rotated", StartedAt: time.Now().UTC().Format(time.RFC3339)}
	encoded, err := json.Marshal(intent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(context.Background(), `INSERT INTO app_secrets (name, value, version, updated_at) VALUES (?, ?, 1, ?)`, CookieSigningKey+"_rotation_audit", string(encoded), store.timestamp()); err != nil {
		t.Fatal(err)
	}
	var got RotationIntent
	var recovered bool
	SetRotationAuditHook(func(value RotationIntent, wasRecovered bool) error { got, recovered = value, wasRecovered; return nil })
	t.Cleanup(func() { SetRotationAuditHook(nil) })
	if err := store.RecoverRotationAudits(); err != nil {
		t.Fatal(err)
	}
	if got != intent || !recovered {
		t.Fatalf("recovered audit = %#v, recovered=%v", got, recovered)
	}
}

func TestClusterSecretRotationRequiresHealthyMajority(t *testing.T) {
	store, _ := newTestStore(t)
	store.clusterMode = func() bool { return true }
	if err := store.EnsureAll(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(context.Background(), `INSERT INTO cluster_nodes (node_id) VALUES ('node-a')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(context.Background(), `INSERT INTO server_nodes (node_id, status, last_heartbeat) VALUES ('node-a', 'healthy', ?)`, time.Now().UTC().Format(timestampLayout)); err != nil {
		t.Fatal(err)
	}
	if err := store.Rotate(InstallationSecret, RotateOptions{}); err != nil {
		t.Fatalf("single-node cluster rotation: %v", err)
	}
	if _, err := store.db.ExecContext(context.Background(), `UPDATE cluster_nodes SET is_healthy = 0 WHERE node_id = 'node-a'`); err != nil {
		t.Fatal(err)
	}
	if err := store.Rotate(InstallationSecret, RotateOptions{}); !errors.Is(err, ErrRotationNoQuorum) {
		t.Fatalf("rotation with a stale derived node error = %v, want ErrRotationNoQuorum", err)
	}
	if _, err := store.db.ExecContext(context.Background(), `UPDATE cluster_nodes SET is_healthy = 1 WHERE node_id = 'node-a'`); err != nil {
		t.Fatal(err)
	}

	if _, err := store.db.ExecContext(context.Background(), `INSERT INTO cluster_nodes (node_id) VALUES ('node-b')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(context.Background(), `INSERT INTO server_nodes (node_id, status, last_heartbeat) VALUES ('node-b', 'offline', ?)`, time.Now().UTC().Add(-5*time.Minute).Format(timestampLayout)); err != nil {
		t.Fatal(err)
	}
	if err := store.Rotate(CookieSigningKey, RotateOptions{}); !errors.Is(err, ErrRotationNoQuorum) {
		t.Fatalf("rotation without a majority error = %v, want ErrRotationNoQuorum", err)
	}
	version, err := store.Version(CookieSigningKey)
	if err != nil || version != 1 {
		t.Fatalf("cookie key version after rejected rotation = %d, %v; want 1", version, err)
	}
}

func TestWithRotationLockHoldsLockDuringOperation(t *testing.T) {
	store, _ := newTestStore(t)
	store.clusterMode = func() bool { return true }
	previousConfig := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	if _, err := store.db.ExecContext(context.Background(), `INSERT INTO cluster_nodes (node_id) VALUES ('node-a')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(context.Background(), `INSERT INTO server_nodes (node_id, status, last_heartbeat) VALUES ('node-a', 'healthy', ?)`, time.Now().UTC().Format(timestampLayout)); err != nil {
		t.Fatal(err)
	}
	called := false
	err := store.WithRotationLock("server.security.encryption_key", func(tx *sql.Tx) error {
		called = true
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM cluster_locks WHERE lock_name = ?`, "rotate:server.security.encryption_key").Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			t.Fatalf("rotation lock rows during callback = %d, want 1", count)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("with rotation lock: %v", err)
	}
	if !called {
		t.Fatal("rotation callback was not called")
	}
}

func TestWithRotationLockRequiresQuorumBeforeCallback(t *testing.T) {
	store, _ := newTestStore(t)
	store.clusterMode = func() bool { return true }
	previousConfig := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	if _, err := store.db.ExecContext(context.Background(), `INSERT INTO cluster_nodes (node_id) VALUES ('node-a'), ('node-b'), ('node-c')`); err != nil {
		t.Fatal(err)
	}
	called := false
	err := store.WithRotationLock("server.security.encryption_key", func(*sql.Tx) error {
		called = true
		return nil
	})
	if !errors.Is(err, ErrRotationNoQuorum) {
		t.Fatalf("rotation lock error = %v, want ErrRotationNoQuorum", err)
	}
	if called {
		t.Fatal("rotation callback ran without a healthy-node majority")
	}
}

func TestEnsureAllGeneratesEverySecretOnce(t *testing.T) {
	store, _ := newTestStore(t)
	if err := store.EnsureAll(); err != nil {
		t.Fatal(err)
	}

	first := map[string][]byte{}
	for _, name := range []string{InstallationSecret, CookieSigningKey, CSRFTokenSecret} {
		value, err := store.Current(name)
		if err != nil || len(value) != 32 {
			t.Fatalf("%s: %v, %d bytes", name, err, len(value))
		}
		first[name] = value
	}
	if bytes.Equal(first[InstallationSecret], first[CookieSigningKey]) {
		t.Error("each secret must be independent")
	}

	if err := store.EnsureAll(); err != nil {
		t.Fatal(err)
	}
	for name, value := range first {
		again, _ := store.Current(name)
		if !bytes.Equal(value, again) {
			t.Errorf("%s changed on the second start", name)
		}
	}
}

func TestCurrentRejectsUnknownNames(t *testing.T) {
	store, _ := newTestStore(t)
	if _, err := store.Current("something_else"); !errors.Is(err, ErrUnknownSecret) {
		t.Errorf("err = %v", err)
	}
	if err := store.Rotate("something_else", RotateOptions{}); !errors.Is(err, ErrUnknownSecret) {
		t.Errorf("err = %v", err)
	}
}

func TestRotateKeepsThePreviousValueDuringGrace(t *testing.T) {
	store, clock := newTestStore(t)
	if err := store.EnsureAll(); err != nil {
		t.Fatal(err)
	}
	before, _ := store.Current(CookieSigningKey)

	var rebasedFrom, rebasedTo []byte
	err := store.Rotate(CookieSigningKey, RotateOptions{Rebase: func(oldValue, newValue []byte) error {
		rebasedFrom, rebasedTo = oldValue, newValue
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	after, _ := store.Current(CookieSigningKey)
	if bytes.Equal(before, after) {
		t.Fatal("rotation must change the value")
	}
	if !bytes.Equal(rebasedFrom, before) || !bytes.Equal(rebasedTo, after) {
		t.Error("the rebase callback must receive the old and the new value")
	}

	candidates, err := store.Candidates(CookieSigningKey)
	if err != nil || len(candidates) != 2 || !bytes.Equal(candidates[0], after) || !bytes.Equal(candidates[1], before) {
		t.Fatalf("during grace the previous value must follow the current one, got %d, %v", len(candidates), err)
	}

	*clock = clock.Add(7*24*time.Hour + time.Minute)
	candidates, _ = store.Candidates(CookieSigningKey)
	if len(candidates) != 1 {
		t.Errorf("after grace only the current value is valid, got %d", len(candidates))
	}
}

func TestCSRFSecretRotationKeepsNoPreviousValue(t *testing.T) {
	store, _ := newTestStore(t)
	_ = store.EnsureAll()
	if err := store.Rotate(CSRFTokenSecret, RotateOptions{}); err != nil {
		t.Fatal(err)
	}
	candidates, _ := store.Candidates(CSRFTokenSecret)
	if len(candidates) != 1 {
		t.Errorf("csrf_token_secret has no grace period, got %d candidates", len(candidates))
	}
}

func TestRotateRefusesWhileRowsStillNeedThePreviousValue(t *testing.T) {
	store, _ := newTestStore(t)
	_ = store.EnsureAll()
	if err := store.Rotate(InstallationSecret, RotateOptions{}); err != nil {
		t.Fatal(err)
	}

	err := store.Rotate(InstallationSecret, RotateOptions{Pending: func() (int, error) { return 3, nil }})
	if !errors.Is(err, ErrRotationPending) {
		t.Errorf("err = %v, want ErrRotationPending", err)
	}
	if err := store.Rotate(InstallationSecret, RotateOptions{Pending: func() (int, error) { return 0, nil }}); err != nil {
		t.Errorf("a rotation with nothing pending must succeed: %v", err)
	}
}

func TestRotateReportsAFailedRebaseButKeepsThePreviousValue(t *testing.T) {
	store, _ := newTestStore(t)
	_ = store.EnsureAll()
	before, _ := store.Current(InstallationSecret)

	err := store.Rotate(InstallationSecret, RotateOptions{Rebase: func(_, _ []byte) error { return errors.New("disk full") }})
	if err == nil {
		t.Fatal("a failed rebase must be reported")
	}
	candidates, _ := store.Candidates(InstallationSecret)
	if len(candidates) != 2 || !bytes.Equal(candidates[1], before) {
		t.Error("the previous value must survive a failed rebase so nothing is lost")
	}
}

func TestRetireExpiredDeletesOnlyExpiredPreviousValues(t *testing.T) {
	store, clock := newTestStore(t)
	_ = store.EnsureAll()
	_ = store.Rotate(InstallationSecret, RotateOptions{})

	retired, err := store.RetireExpired()
	if err != nil || len(retired) != 0 {
		t.Fatalf("a value inside its grace period must stay, got %v, %v", retired, err)
	}

	*clock = clock.Add(8 * 24 * time.Hour)
	retired, err = store.RetireExpired()
	if err != nil || len(retired) != 1 || retired[0] != InstallationSecret {
		t.Fatalf("an expired previous value must be retired, got %v, %v", retired, err)
	}
	candidates, _ := store.Candidates(InstallationSecret)
	if len(candidates) != 1 {
		t.Errorf("only the current value remains, got %d", len(candidates))
	}
}

func TestMaintainRotatesByAge(t *testing.T) {
	store, clock := newTestStore(t)
	_ = store.EnsureAll()

	rotated, err := store.Maintain()
	if err != nil || len(rotated) != 0 {
		t.Fatalf("nothing is due on day zero, got %v, %v", rotated, err)
	}

	*clock = clock.Add(91 * 24 * time.Hour)
	rotated, err = store.Maintain()
	if err != nil || len(rotated) != 0 {
		t.Fatalf("cookie key is maintained by its scheduled task, got %v, %v", rotated, err)
	}
	rotatedCookie, err := store.RotateCookieIfDue()
	if err != nil || !rotatedCookie {
		t.Fatalf("cookie_signing_key is due after 90 days, rotated=%v, err=%v", rotatedCookie, err)
	}

	*clock = clock.Add(100 * 24 * time.Hour)
	rotated, err = store.Maintain()
	if err != nil || len(rotated) != 1 || rotated[0] != CSRFTokenSecret {
		t.Fatalf("csrf_token_secret is due after 180 days, got %v, %v", rotated, err)
	}
}

func TestDefaultStore(t *testing.T) {
	SetDefault(nil)
	if Default() != nil {
		t.Error("no store is installed yet")
	}
	store, _ := newTestStore(t)
	SetDefault(store)
	t.Cleanup(func() { SetDefault(nil) })
	if Default() != store {
		t.Error("the installed store must be returned")
	}
}
