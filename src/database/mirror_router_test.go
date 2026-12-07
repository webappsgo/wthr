package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestMirrorRouterKeepsRemoteWritesAndMirrorInSync(t *testing.T) {
	routed, remote, mirror := newMirrorRouterTestDB(t)
	ctx := context.Background()
	if _, err := routed.ExecContext(ctx, `UPDATE admin_sessions SET data=? WHERE id=?`, "remote-update", "session-1"); err != nil {
		t.Fatal(err)
	}
	for name, db := range map[string]*sql.DB{"remote": remote.DB(), "mirror": mirror.DB()} {
		var value string
		if err := db.QueryRowContext(ctx, `SELECT data FROM admin_sessions WHERE id=?`, "session-1").Scan(&value); err != nil {
			t.Fatalf("read %s session: %v", name, err)
		}
		if value != "remote-update" {
			t.Errorf("%s session data = %q", name, value)
		}
	}
	if pending := mirror.Status(ctx).Pending; pending != 0 {
		t.Fatalf("healthy write created %d journal entries", pending)
	}

	tx, err := routed.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE admin_sessions SET data=? WHERE id=?`, "transaction-update", "session-1"); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if pending := mirror.Status(ctx).Pending; pending != 0 {
		t.Fatalf("healthy transaction created %d journal entries", pending)
	}
}

func TestMirrorRouterServesAndJournalsWritesWhenDegraded(t *testing.T) {
	routed, remote, mirror := newMirrorRouterTestDB(t)
	mirror.SetState("degraded", errors.New("test outage"))
	ctx := context.Background()
	if _, err := routed.ExecContext(ctx, `UPDATE admin_sessions SET data=? WHERE id=?`, "offline-update", "session-1"); err != nil {
		t.Fatal(err)
	}
	var mirroredValue string
	if err := routed.QueryRowContext(ctx, `SELECT data FROM admin_sessions WHERE id=?`, "session-1").Scan(&mirroredValue); err != nil {
		t.Fatal(err)
	}
	if mirroredValue != "offline-update" {
		t.Fatalf("degraded read returned %q", mirroredValue)
	}
	var remoteValue string
	if err := remote.DB().QueryRowContext(ctx, `SELECT data FROM admin_sessions WHERE id=?`, "session-1").Scan(&remoteValue); err != nil {
		t.Fatal(err)
	}
	if remoteValue != "initial" {
		t.Fatalf("remote changed while degraded: %q", remoteValue)
	}
	if pending := mirror.Status(ctx).Pending; pending != 1 {
		t.Fatalf("degraded write created %d journal entries, want 1", pending)
	}
	tx, err := routed.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE admin_sessions SET data=? WHERE id=?`, "offline-transaction", "session-1"); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if pending := mirror.Status(ctx).Pending; pending != 2 {
		t.Fatalf("degraded transaction journal count = %d, want 2", pending)
	}
}

func TestMirrorRouterRejectsWritesDuringFullSync(t *testing.T) {
	routed, _, mirror := newMirrorRouterTestDB(t)
	mirror.SetState("degraded", errors.New("test outage"))
	mirror.syncing.Store(true)
	if _, err := routed.Exec(`UPDATE admin_sessions SET data=? WHERE id=?`, "blocked", "session-1"); !errors.Is(err, ErrDatabaseMaintenance) {
		t.Fatalf("write during full sync error = %v, want maintenance", err)
	}
	if _, err := routed.Begin(); !errors.Is(err, ErrDatabaseMaintenance) {
		t.Fatalf("transaction during full sync error = %v, want maintenance", err)
	}
	if pending := mirror.Status(context.Background()).Pending; pending != 0 {
		t.Fatalf("full-sync rejection created %d journal entries", pending)
	}
}

func TestMirrorRouterSwitchesAfterRemoteConnectionFailure(t *testing.T) {
	_, _, mirror := newMirrorRouterTestDB(t)
	remote := sql.OpenDB(unavailableMirrorTestConnector{})
	defer func() { _ = remote.Close() }()
	routed := sql.OpenDB(mirrorRoutingConnector{remote: remote, mirror: mirror, maxAge: time.Hour})
	defer func() { _ = routed.Close() }()
	if _, err := routed.Exec(`UPDATE admin_sessions SET data=? WHERE id=?`, "retried-locally", "session-1"); err != nil {
		t.Fatal(err)
	}
	if got := mirror.State(); got != "degraded" {
		t.Fatalf("mirror state after remote connection error = %q", got)
	}
	if pending := mirror.Status(context.Background()).Pending; pending != 1 {
		t.Fatalf("failed remote write created %d local journal entries", pending)
	}
	var value string
	if err := routed.QueryRow(`SELECT data FROM admin_sessions WHERE id=?`, "session-1").Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != "retried-locally" {
		t.Fatalf("retried local write value = %q", value)
	}
}

func newMirrorRouterTestDB(t *testing.T) (*sql.DB, *Store, *LocalSQLiteMirror) {
	t.Helper()
	dir := t.TempDir()
	remote, err := OpenSQLite(filepath.Join(dir, "remote.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := remote.Close(); err != nil {
			t.Errorf("close remote test database: %v", err)
		}
	})
	if _, err := remote.DB().Exec(ServerSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.DB().Exec(`INSERT INTO admin_sessions(id,token_hash,admin_id,expires_at,data) VALUES(?,?,?,?,?)`, "session-1", "hash", 1, "2030-01-01T00:00:00Z", "initial"); err != nil {
		t.Fatal(err)
	}
	mirror, err := OpenLocalSQLiteMirror(filepath.Join(dir, "mirror"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mirror.Close(); err != nil {
			t.Errorf("close test mirror: %v", err)
		}
	})
	if err := snapshotMirrorTable(context.Background(), mirror.store.DB(), remote.DB(), "admin_sessions", "admin_sessions"); err != nil {
		t.Fatal(err)
	}
	for _, table := range standardMirrorTables(nil, nil) {
		name := table.name
		if table.users {
			name = "usr_" + name
		}
		if _, err := mirror.store.DB().Exec(`INSERT INTO cache_meta(table_name,synced_at) VALUES(?,?) ON CONFLICT(table_name) DO UPDATE SET synced_at=excluded.synced_at`, name, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
	}
	mirror.SetState("connected", nil)
	routed := sql.OpenDB(mirrorRoutingConnector{remote: remote.DB(), mirror: mirror, maxAge: time.Hour})
	routed.SetMaxOpenConns(4)
	t.Cleanup(func() {
		if err := routed.Close(); err != nil {
			t.Errorf("close routed database: %v", err)
		}
	})
	return routed, remote, mirror
}

type unavailableMirrorTestConnector struct{}

func (unavailableMirrorTestConnector) Connect(context.Context) (driver.Conn, error) {
	return unavailableMirrorTestConn{}, nil
}
func (unavailableMirrorTestConnector) Driver() driver.Driver { return unavailableMirrorTestDriver{} }

type unavailableMirrorTestDriver struct{}

func (unavailableMirrorTestDriver) Open(string) (driver.Conn, error) {
	return unavailableMirrorTestConn{}, nil
}

type unavailableMirrorTestConn struct{}

func (unavailableMirrorTestConn) Prepare(string) (driver.Stmt, error) {
	return nil, driver.ErrSkip
}
func (unavailableMirrorTestConn) Close() error              { return nil }
func (unavailableMirrorTestConn) Begin() (driver.Tx, error) { return nil, driver.ErrBadConn }
func (unavailableMirrorTestConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return nil, driver.ErrBadConn
}
func (unavailableMirrorTestConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return nil, driver.ErrBadConn
}
func (unavailableMirrorTestConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return nil, driver.ErrBadConn
}

var _ driver.Connector = unavailableMirrorTestConnector{}
var _ driver.ConnBeginTx = unavailableMirrorTestConn{}
var _ driver.ExecerContext = unavailableMirrorTestConn{}
var _ driver.QueryerContext = unavailableMirrorTestConn{}
