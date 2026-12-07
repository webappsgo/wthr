package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestOpenLocalSQLiteMirrorCreatesPrivateJournal(t *testing.T) {
	dataDir := t.TempDir()
	mirror, err := OpenLocalSQLiteMirror(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mirror.Close(); err != nil {
			t.Errorf("close mirror: %v", err)
		}
	})

	status := mirror.Status(context.Background())
	if status.State != "maintenance" || status.Synced || status.Pending != 0 {
		t.Fatalf("unexpected initial mirror status: %+v", status)
	}
	if err := mirror.RequireTableSynced(context.Background(), "admin_sessions"); !errors.Is(err, ErrDatabaseMaintenance) {
		t.Fatalf("unsynced table guard = %v, want maintenance error", err)
	}
	if _, err := mirror.DB().Query(`SELECT * FROM admin_sessions`); !errors.Is(err, ErrDatabaseMaintenance) {
		t.Fatalf("unsynced server table query = %v, want maintenance error", err)
	}
	if _, err := mirror.UsersDB().Query(`SELECT * FROM users`); !errors.Is(err, ErrDatabaseMaintenance) {
		t.Fatalf("unsynced users table query = %v, want maintenance error", err)
	}
	info, err := os.Stat(filepath.Join(dataDir, "db", "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mirror file mode = %o, want 600", info.Mode().Perm())
	}
}

func TestMirrorJournalTriggersCaptureStandardTableWritesAtomically(t *testing.T) {
	mirror, err := OpenLocalSQLiteMirror(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mirror.Close(); err != nil {
			t.Errorf("close mirror: %v", err)
		}
	})

	if _, err := mirror.store.DB().Exec(`INSERT INTO cache_meta(table_name,synced_at) VALUES('admin_sessions',?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	const insert = `INSERT INTO admin_sessions(id,token_hash,admin_id,expires_at,data) VALUES(?,?,?,?,?)`
	if _, err := mirror.DB().Exec(insert, "session-1", "hash-1", 7, "2030-01-01T00:00:00Z", []byte{0, 1, 255}); err != nil {
		t.Fatal(err)
	}
	var operation, key, rowData, baseRow string
	if err := mirror.DB().QueryRow(`SELECT op,row_key,row_data,base_row FROM mirror_journal ORDER BY seq LIMIT 1`).Scan(&operation, &key, &rowData, &baseRow); err != nil {
		t.Fatal(err)
	}
	if operation != "insert" || baseRow != "null" {
		t.Fatalf("insert journal metadata = op:%q base:%q", operation, baseRow)
	}
	keys, err := decodeMirrorKey(key)
	if err != nil || keys["id"] != "session-1" {
		t.Fatalf("insert journal key = %v, %v", keys, err)
	}
	row, err := decodeMirrorRow(rowData)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(row["data"], []byte{0, 1, 255}) {
		t.Fatalf("journaled BLOB = %#v", row["data"])
	}

	if _, err := mirror.DB().Exec(`UPDATE admin_sessions SET data=? WHERE id=?`, []byte{4, 5}, "session-1"); err != nil {
		t.Fatal(err)
	}
	if err := mirror.DB().QueryRow(`SELECT op,base_row FROM mirror_journal ORDER BY seq DESC LIMIT 1`).Scan(&operation, &baseRow); err != nil {
		t.Fatal(err)
	}
	base, err := decodeMirrorBaseRow(baseRow)
	if err != nil || operation != "update" || !reflect.DeepEqual(base["data"], []byte{0, 1, 255}) {
		t.Fatalf("update journal metadata = op:%q base:%#v error:%v", operation, base, err)
	}

	beforeRollback := mirror.Status(context.Background()).Pending
	tx, err := mirror.DB().BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(insert, "session-rollback", "hash-2", 8, "2030-01-01T00:00:00Z", "discard"); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := mirror.Status(context.Background()).Pending; got != beforeRollback {
		t.Fatalf("rolled-back journal count = %d, want %d", got, beforeRollback)
	}
	if _, err := mirror.DB().Exec(`DELETE FROM admin_sessions WHERE id=?`, "session-1"); err != nil {
		t.Fatal(err)
	}
	if err := mirror.DB().QueryRow(`SELECT op FROM mirror_journal ORDER BY seq DESC LIMIT 1`).Scan(&operation); err != nil {
		t.Fatal(err)
	}
	if operation != "delete" {
		t.Fatalf("delete journal operation = %q", operation)
	}
}

func TestResolveLocalMirrorPath(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "weather-data")
	if got, want := resolveLocalMirrorPath(dataDir, "{data_dir}/db/custom-cache.db"), filepath.Join(dataDir, "db", "custom-cache.db"); got != want {
		t.Fatalf("resolveLocalMirrorPath() = %q, want %q", got, want)
	}
	custom := filepath.Join(t.TempDir(), "mirror", "custom.db")
	if got := resolveLocalMirrorPath(dataDir, custom); got != custom {
		t.Fatalf("absolute mirror path = %q, want %q", got, custom)
	}
}

func TestAppendDegradedWriteJournalsAtomically(t *testing.T) {
	mirror, err := OpenLocalSQLiteMirror(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mirror.Close(); err != nil {
			t.Errorf("close mirror: %v", err)
		}
	})
	if _, err := mirror.DB().Exec(`CREATE TABLE sample (id TEXT PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatal(err)
	}
	err = mirror.AppendDegradedWriteWithBaseRow(context.Background(), "sample", "a", "insert", "", nil, map[string]string{"id": "a", "value": "v"}, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO sample(id,value) VALUES('a','v')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := mirror.Status(context.Background()).Pending; got != 1 {
		t.Fatalf("pending journal entries = %d, want 1", got)
	}
	var baseRow string
	if err := mirror.DB().QueryRow(`SELECT base_row FROM mirror_journal WHERE row_key='a'`).Scan(&baseRow); err != nil {
		t.Fatal(err)
	}
	if baseRow != "null" {
		t.Fatalf("insert journal base_row = %q, want null", baseRow)
	}
	failed := errors.New("force transaction rollback")
	err = mirror.AppendDegradedWrite(context.Background(), "sample", "b", "insert", "", map[string]string{"id": "b"}, func(*sql.Tx) error { return failed })
	if !errors.Is(err, failed) {
		t.Fatalf("AppendDegradedWrite error = %v, want %v", err, failed)
	}
	if got := mirror.Status(context.Background()).Pending; got != 1 {
		t.Fatalf("pending journal entries after rollback = %d, want 1", got)
	}
}

func TestMirrorKeepsServerAndUsersReplicationTablesIndependent(t *testing.T) {
	mirror, err := OpenLocalSQLiteMirror(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mirror.Close() })
	if _, err := mirror.DB().Exec(`INSERT INTO cache_meta(table_name,synced_at) VALUES('replication_outbox','now'),('usr_replication_outbox','now')`); err != nil {
		t.Fatal(err)
	}
	if _, err := mirror.DB().Exec(`INSERT INTO replication_outbox(event_id,origin_node_id,table_name,operation,primary_key,occurred_at,payload) VALUES('server-event','node','server_nodes','insert','1','now','{}')`); err != nil {
		t.Fatalf("insert server replication event: %v", err)
	}
	if _, err := mirror.UsersDB().Exec(`INSERT INTO replication_outbox(event_id,origin_node_id,table_name,operation,primary_key,occurred_at,payload) VALUES('users-event','node','users','insert','1','now','{}')`); err != nil {
		t.Fatalf("insert users replication event: %v", err)
	}
	var serverEvent, usersEvent string
	if err := mirror.DB().QueryRow(`SELECT event_id FROM replication_outbox`).Scan(&serverEvent); err != nil {
		t.Fatal(err)
	}
	if err := mirror.UsersDB().QueryRow(`SELECT event_id FROM replication_outbox`).Scan(&usersEvent); err != nil {
		t.Fatal(err)
	}
	if serverEvent != "server-event" || usersEvent != "users-event" {
		t.Fatalf("replication events overlap: server=%q users=%q", serverEvent, usersEvent)
	}
}

func TestSnapshotSyncsBothReplicationFamiliesAndMetadata(t *testing.T) {
	dir := t.TempDir()
	remote, err := OpenSQLite(filepath.Join(dir, "remote.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = remote.Close() }()
	for _, schema := range []struct{ ddl, prefix string }{{ServerSchema, "srv_"}, {UsersSchema, "usr_"}} {
		if _, err := remote.DB().Exec(rewriteRemoteQueryForPrefix(schema.ddl, "sqlite", schema.prefix)); err != nil {
			t.Fatalf("create remote %s schema: %v", schema.prefix, err)
		}
	}
	mirror, err := OpenLocalSQLiteMirror(filepath.Join(dir, "mirror"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mirror.Close() })
	if err := mirror.Snapshot(context.Background(), remote.DB(), remote.DB()); err != nil {
		t.Fatalf("initial mirror snapshot: %v", err)
	}
	for _, table := range []string{"replication_outbox", "usr_replication_outbox"} {
		if !mirror.TableSynced(context.Background(), table) {
			t.Errorf("table %s has no committed sync metadata", table)
		}
	}
	if status := mirror.Status(context.Background()); !status.Synced {
		t.Fatalf("status after complete snapshot = %+v, want synced", status)
	}
	if status := mirror.Status(context.Background()); status.Pending != 0 {
		t.Fatalf("snapshot generated %d degraded-write journal entries", status.Pending)
	}
}

func TestMirrorRecoveryReplaysJournalThenReturnsConnected(t *testing.T) {
	dir := t.TempDir()
	remote, err := OpenSQLite(filepath.Join(dir, "remote.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = remote.Close() }()
	for _, schema := range []struct{ ddl, prefix string }{{ServerSchema, "srv_"}, {UsersSchema, "usr_"}} {
		if _, err := remote.DB().Exec(rewriteRemoteQueryForPrefix(schema.ddl, "sqlite", schema.prefix)); err != nil {
			t.Fatalf("create remote %s schema: %v", schema.prefix, err)
		}
	}
	mirror, err := OpenLocalSQLiteMirror(filepath.Join(dir, "mirror"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mirror.Close() })
	if err := mirror.Snapshot(context.Background(), remote.DB(), remote.DB()); err != nil {
		t.Fatalf("initial mirror snapshot: %v", err)
	}
	if _, err := mirror.DB().Exec(`INSERT INTO admin_sessions(id,token_hash,admin_id,expires_at) VALUES(?,?,?,?)`, "offline-session", "hash", 4, "2030-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if got := mirror.Status(context.Background()).Pending; got != 1 {
		t.Fatalf("degraded journal count = %d, want 1", got)
	}
	mirror.SetState("degraded", errors.New("test outage"))
	if err := mirror.Recover(context.Background(), remote.DB(), remote.DB()); err != nil {
		t.Fatalf("recover mirror: %v", err)
	}
	var tokenHash string
	if err := remote.DB().QueryRow(`SELECT token_hash FROM srv_admin_sessions WHERE id=?`, "offline-session").Scan(&tokenHash); err != nil {
		t.Fatal(err)
	}
	if tokenHash != "hash" {
		t.Fatalf("replayed session token hash = %q", tokenHash)
	}
	if status := mirror.Status(context.Background()); status.State != "connected" || status.Pending != 0 || !status.Synced {
		t.Fatalf("mirror status after recovery = %+v", status)
	}
}

func TestMirrorRejectsWritesDuringFullRecoverySync(t *testing.T) {
	mirror, err := OpenLocalSQLiteMirror(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mirror.Close() })
	if _, err := mirror.store.DB().Exec(`INSERT INTO cache_meta(table_name,synced_at) VALUES('admin_sessions',?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	mirror.syncing.Store(true)
	defer mirror.syncing.Store(false)
	_, err = mirror.DB().Exec(`INSERT INTO admin_sessions(id,token_hash,admin_id,expires_at) VALUES('id','hash',1,'2030-01-01T00:00:00Z')`)
	if !errors.Is(err, ErrDatabaseMaintenance) {
		t.Fatalf("write during recovery sync = %v, want maintenance", err)
	}
}

func TestMirrorReplayAppliesMatchingRowsAndKeepsRemoteConflicts(t *testing.T) {
	dir := t.TempDir()
	remote, err := OpenSQLite(filepath.Join(dir, "remote.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = remote.Close() }()
	if _, err := remote.DB().Exec(`CREATE TABLE srv_admin_sessions (id TEXT PRIMARY KEY, value TEXT, updated_at TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.DB().Exec(`INSERT INTO srv_admin_sessions VALUES('apply','old','v1'),('conflict','remote','v2'),('committed','local','v3')`); err != nil {
		t.Fatal(err)
	}
	mirror, err := OpenLocalSQLiteMirror(filepath.Join(dir, "mirror"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mirror.Close() })
	insert := func(seq int, key, baseAt string, row map[string]string) {
		t.Helper()
		keyJSON, _ := json.Marshal(map[string]string{"id": key})
		rowJSON, _ := json.Marshal(row)
		baseJSON, _ := json.Marshal(map[string]string{"id": key, "value": "old", "updated_at": baseAt})
		if _, err := mirror.store.DB().Exec(`INSERT INTO mirror_journal(seq,table_name,row_key,op,row_data,base_updated_at,base_row,written_at) VALUES(?,?,?,?,?,?,?,?)`, seq, "admin_sessions", string(keyJSON), "update", string(rowJSON), baseAt, string(baseJSON), time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
	}
	insert(1, "apply", "v1", map[string]string{"id": "apply", "value": "local", "updated_at": "v3"})
	insert(2, "conflict", "v1", map[string]string{"id": "conflict", "value": "secret-local", "updated_at": "v3"})
	insert(3, "committed", "v1", map[string]string{"id": "committed", "value": "local", "updated_at": "v3"})
	if err := mirror.ReplayJournal(context.Background(), remote.DB(), remote.DB()); err != nil {
		t.Fatalf("replay journal: %v", err)
	}
	var value string
	if err := remote.DB().QueryRow(`SELECT value FROM srv_admin_sessions WHERE id='apply'`).Scan(&value); err != nil || value != "local" {
		t.Fatalf("applied row value = %q, err = %v", value, err)
	}
	if err := remote.DB().QueryRow(`SELECT value FROM srv_admin_sessions WHERE id='conflict'`).Scan(&value); err != nil || value != "remote" {
		t.Fatalf("conflicting remote value = %q, err = %v", value, err)
	}
	var conflictCount int
	if err := mirror.store.DB().QueryRow(`SELECT COUNT(*) FROM mirror_conflicts`).Scan(&conflictCount); err != nil || conflictCount != 1 {
		t.Fatalf("conflict count = %d, err = %v", conflictCount, err)
	}
	var pending int
	if err := mirror.store.DB().QueryRow(`SELECT COUNT(*) FROM mirror_journal`).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("pending entries = %d, err = %v", pending, err)
	}
	var localAt, remoteAt string
	if err := mirror.store.DB().QueryRow(`SELECT local_updated_at,remote_updated_at FROM mirror_conflicts WHERE seq=2`).Scan(&localAt, &remoteAt); err != nil {
		t.Fatal(err)
	}
	if localAt != "v3" || remoteAt != "v2" {
		t.Fatalf("conflict timestamps = %q/%q", localAt, remoteAt)
	}
	var metadata string
	if err := mirror.store.DB().QueryRow(`SELECT local_updated_at || remote_updated_at FROM mirror_conflicts WHERE seq=2`).Scan(&metadata); err != nil || metadata == "secret-local" {
		t.Fatalf("conflict metadata contains row contents: %q, err=%v", metadata, err)
	}
}

func TestMirrorFreshnessAndDirtyStateClearOnlyAfterTableSync(t *testing.T) {
	dir := t.TempDir()
	remote, err := OpenSQLite(filepath.Join(dir, "remote.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = remote.Close() }()
	if _, err := remote.DB().Exec(`CREATE TABLE sample (id TEXT PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.DB().Exec(`INSERT INTO sample VALUES('a','fresh')`); err != nil {
		t.Fatal(err)
	}
	mirror, err := OpenLocalSQLiteMirror(filepath.Join(dir, "mirror"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mirror.Close() })
	if _, err := mirror.store.DB().Exec(`CREATE TABLE sample (id TEXT PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatal(err)
	}
	if err := snapshotMirrorTable(context.Background(), mirror.store.DB(), remote.DB(), "sample", "sample"); err != nil {
		t.Fatal(err)
	}
	if !mirror.TableFresh(context.Background(), "sample", time.Hour) {
		t.Fatal("newly synced mirror table is not fresh")
	}
	if err := mirror.MarkDirty(context.Background(), "sample", `{"id":"a"}`); err != nil {
		t.Fatal(err)
	}
	if !mirror.IsDirty(context.Background(), "sample") || mirror.TableFresh(context.Background(), "sample", time.Hour) {
		t.Fatal("dirty mirror table was treated as fresh")
	}
	if err := snapshotMirrorTable(context.Background(), mirror.store.DB(), remote.DB(), "sample", "sample"); err != nil {
		t.Fatal(err)
	}
	if mirror.IsDirty(context.Background(), "sample") || !mirror.TableFresh(context.Background(), "sample", time.Hour) {
		t.Fatal("successful table sync did not clear dirty state")
	}
}

func TestMirrorReconcileAppliesChangedRowsAndRemovesRemoteDeletes(t *testing.T) {
	dir := t.TempDir()
	remote, err := OpenSQLite(filepath.Join(dir, "remote.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = remote.Close() }()
	mirror, err := OpenLocalSQLiteMirror(filepath.Join(dir, "mirror"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mirror.Close() })
	const schema = `CREATE TABLE sample (id TEXT PRIMARY KEY, updated_at INTEGER NOT NULL, value TEXT)`
	for name, db := range map[string]*sql.DB{"remote": remote.DB(), "mirror": mirror.store.DB()} {
		if _, err := db.Exec(schema); err != nil {
			t.Fatalf("create %s sample table: %v", name, err)
		}
	}
	if _, err := remote.DB().Exec(`INSERT INTO sample VALUES('one',1,'old'),('deleted',1,'old')`); err != nil {
		t.Fatal(err)
	}
	if err := snapshotMirrorTable(context.Background(), mirror.store.DB(), remote.DB(), "sample", "sample"); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.DB().Exec(`UPDATE sample SET updated_at=2,value='new' WHERE id='one'`); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.DB().Exec(`INSERT INTO sample VALUES('two',2,'added')`); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.DB().Exec(`DELETE FROM sample WHERE id='deleted'`); err != nil {
		t.Fatal(err)
	}
	if err := reconcileMirrorTable(context.Background(), mirror.store.DB(), remote.DB(), "sample", "sample"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := mirror.store.DB().QueryRow(`SELECT COUNT(*) FROM sample`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("reconciled row count = %d, want 2", count)
	}
	var value string
	if err := mirror.store.DB().QueryRow(`SELECT value FROM sample WHERE id='one'`).Scan(&value); err != nil || value != "new" {
		t.Fatalf("reconciled update = %q, err=%v", value, err)
	}
	if err := mirror.store.DB().QueryRow(`SELECT value FROM sample WHERE id='two'`).Scan(&value); err != nil || value != "added" {
		t.Fatalf("reconciled insert = %q, err=%v", value, err)
	}
	if pending := mirror.Status(context.Background()).Pending; pending != 0 {
		t.Fatalf("healthy reconciliation created %d journal entries", pending)
	}
}

func TestMirrorUnversionedConflictUsesFullBaseRowComparison(t *testing.T) {
	entry := mirrorJournalEntry{op: "update", baseUpdatedAt: ""}
	base := map[string]any{"id": "1", "value": "before"}
	if !mirrorReplayMatches(entry, true, map[string]any{"id": "1", "value": "before"}, base) {
		t.Fatal("unchanged unversioned row was considered conflicting")
	}
	if mirrorReplayMatches(entry, true, map[string]any{"id": "1", "value": "other"}, base) {
		t.Fatal("changed unversioned row was not considered conflicting")
	}
}
