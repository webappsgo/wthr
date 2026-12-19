package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestOpenSQLiteCreatesSeparateWALHandles(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "store.db"), 7)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	if store.writeDB == store.readDB {
		t.Fatal("write and read handles must be distinct")
	}
	if got := store.writeDB.Stats().MaxOpenConnections; got != 1 {
		t.Errorf("write max open connections = %d, want 1", got)
	}
	if got := store.readDB.Stats().MaxOpenConnections; got != 7 {
		t.Errorf("read max open connections = %d, want 7", got)
	}
	var journalMode string
	if err := store.writeDB.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatalf("read journal mode: %v", err)
	}
	if journalMode != "wal" {
		t.Errorf("journal mode = %q, want wal", journalMode)
	}
	var queryOnly int
	if err := store.readDB.QueryRow("PRAGMA query_only").Scan(&queryOnly); err != nil {
		t.Fatalf("read query_only: %v", err)
	}
	if queryOnly != 1 {
		t.Errorf("read query_only = %d, want 1", queryOnly)
	}
}

func TestSQLiteStoreRoutesReadsAndWrites(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "store.db"), 4)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	if err := store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), "CREATE TABLE values_table (value INTEGER NOT NULL)")
		return err
	}); err != nil {
		t.Fatalf("create table through Store.Write: %v", err)
	}
	if _, err := store.ExecContext(context.Background(), "INSERT INTO values_table (value) VALUES (1)"); err != nil {
		t.Fatalf("insert through Store.ExecContext: %v", err)
	}
	reader, err := store.Read(context.Background())
	if err != nil {
		t.Fatalf("acquire reader: %v", err)
	}
	rows, err := reader.QueryContext(context.Background(), "SELECT value FROM values_table")
	if err != nil {
		_ = reader.Close()
		t.Fatalf("read through Store.Read: %v", err)
	}
	if !rows.Next() {
		t.Fatalf("read row: %v", rows.Err())
	}
	var value int
	if err := rows.Scan(&value); err != nil {
		t.Fatalf("scan value: %v", err)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("close rows: %v", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("close reader: %v", err)
	}
	if value != 1 {
		t.Errorf("stored value = %d, want 1", value)
	}
	reader, err = store.Read(context.Background())
	if err != nil {
		t.Fatalf("acquire second reader: %v", err)
	}
	defer func() { _ = reader.Close() }()
	if _, err := reader.QueryContext(context.Background(), "INSERT INTO values_table (value) VALUES (2)"); err == nil {
		t.Fatal("read handle accepted a write")
	}
}

func TestSQLiteStoreTreatsIntegrityCheckAsReadOnly(t *testing.T) {
	if !isSQLiteReadQuery("PRAGMA integrity_check") {
		t.Fatal("PRAGMA integrity_check is not routed through the query-only reader")
	}
}

func TestSQLiteConstraintFailureDoesNotEnterMaintenance(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "constraint.db"), 1)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), "CREATE TABLE unique_values (value TEXT UNIQUE NOT NULL)")
		return err
	}); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := store.ExecContext(context.Background(), "INSERT INTO unique_values (value) VALUES (?)", "duplicate"); err != nil {
		t.Fatalf("insert initial value: %v", err)
	}
	if _, err := store.ExecContext(context.Background(), "INSERT INTO unique_values (value) VALUES (?)", "duplicate"); err == nil {
		t.Fatal("duplicate insert succeeded")
	}
	if store.InMaintenance() {
		t.Fatal("ordinary unique constraint failure entered maintenance")
	}
}

func TestSQLiteProbeCanRecoverMaintenanceStores(t *testing.T) {
	server, err := OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		t.Fatalf("open server store: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })
	users, err := OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatalf("open users store: %v", err)
	}
	t.Cleanup(func() { _ = users.Close() })
	server.EnterMaintenance()
	users.EnterMaintenance()
	ddb := &DualDB{serverStore: server, usersStore: users}
	recovered, err := ddb.TryLocalRecovery(context.Background(), time.Second, 3)
	if err != nil {
		t.Fatalf("TryLocalRecovery: %v", err)
	}
	if !recovered {
		t.Fatal("healthy local stores were not recovered")
	}
	if server.InMaintenance() || users.InMaintenance() {
		t.Fatal("successful read/write probes left a store in maintenance")
	}
	if status := ddb.RecoveryStatus(); status.Attempts != 0 || status.Exhausted {
		t.Errorf("recovery status after success = %+v, want reset state", status)
	}
}

func TestStoreReadConnectionFailureEntersMaintenance(t *testing.T) {
	db := sql.OpenDB(failingConnectionConnector{})
	defer func() { _ = db.Close() }()
	store := &Store{readDB: db, sqlite: true}
	if _, err := store.Read(context.Background()); err == nil {
		t.Fatal("Read succeeded despite connection acquisition failure")
	}
	if !store.InMaintenance() {
		t.Fatal("connection acquisition failure did not enter maintenance")
	}
}

func TestMaintenanceRecoveryCannotClearNewerFailure(t *testing.T) {
	store := &Store{}
	store.EnterMaintenance()
	version, active := store.maintenanceSnapshot()
	if !active {
		t.Fatal("maintenance snapshot omitted active state")
	}
	store.EnterMaintenance()
	if store.exitMaintenanceIfUnchanged(version) {
		t.Fatal("recovery cleared maintenance after a newer failure")
	}
	if !store.InMaintenance() {
		t.Fatal("newer critical failure did not preserve maintenance state")
	}
}

func TestSQLiteWriteCallbackFailureRollsBackAndReleasesWriter(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "write-failure.db"), 1)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `CREATE TABLE writes (value TEXT NOT NULL)`)
		return err
	}); err != nil {
		t.Fatalf("create table: %v", err)
	}
	wantErr := fmt.Errorf("simulated callback failure")
	err = store.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO writes (value) VALUES ('rolled back')`); err != nil {
			return err
		}
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("failed write error = %v, want callback error", err)
	}
	if err := store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO writes (value) VALUES ('committed')`)
		return err
	}); err != nil {
		t.Fatalf("write after rollback: %v", err)
	}
	var count int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM writes`).Scan(&count); err != nil {
		t.Fatalf("count rows after rollback: %v", err)
	}
	if count != 1 {
		t.Fatalf("persisted rows = %d, want only the successful write", count)
	}
}

func TestSQLiteWriteCommitFailureReleasesWriter(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "commit-failure.db"), 1)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(context.Background(), `CREATE TABLE parents (id INTEGER PRIMARY KEY)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(context.Background(), `CREATE TABLE children (parent_id INTEGER REFERENCES parents(id) DEFERRABLE INITIALLY DEFERRED)`)
		return err
	}); err != nil {
		t.Fatalf("create deferred foreign key: %v", err)
	}
	err = store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO children (parent_id) VALUES (404)`)
		return err
	})
	if err == nil {
		t.Fatal("deferred foreign-key violation committed successfully")
	}
	if err := store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO parents (id) VALUES (404)`)
		return err
	}); err != nil {
		t.Fatalf("write after failed commit: %v", err)
	}
	var count int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM children`).Scan(&count); err != nil {
		t.Fatalf("count children after failed commit: %v", err)
	}
	if count != 0 {
		t.Fatalf("children after failed commit = %d, want 0", count)
	}
}

func TestOpenSQLiteFileURLAndAbsolutePathReachSameDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "path-equivalence.db")
	absoluteStore, err := OpenSQLite(path, 1)
	if err != nil {
		t.Fatalf("open absolute path: %v", err)
	}
	if err := absoluteStore.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `CREATE TABLE path_data (value TEXT NOT NULL)`)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(context.Background(), `INSERT INTO path_data (value) VALUES ('shared')`)
		return err
	}); err != nil {
		_ = absoluteStore.Close()
		t.Fatalf("seed absolute-path database: %v", err)
	}
	if err := absoluteStore.Close(); err != nil {
		t.Fatalf("close absolute-path store: %v", err)
	}
	fileURL := (&url.URL{Scheme: "file", Path: path}).String()
	urlStore, err := OpenSQLite(fileURL, 1)
	if err != nil {
		t.Fatalf("open file URL: %v", err)
	}
	defer func() { _ = urlStore.Close() }()
	var value string
	if err := urlStore.QueryRowContext(context.Background(), `SELECT value FROM path_data`).Scan(&value); err != nil {
		t.Fatalf("read through file URL: %v", err)
	}
	if value != "shared" {
		t.Fatalf("file URL database value = %q, want shared", value)
	}
}

type failingConnectionConnector struct{}

func (failingConnectionConnector) Connect(context.Context) (driver.Conn, error) {
	return nil, driver.ErrBadConn
}

func (failingConnectionConnector) Driver() driver.Driver { return failingConnectionDriver{} }

type failingConnectionDriver struct{}

func (failingConnectionDriver) Open(string) (driver.Conn, error) {
	return nil, driver.ErrBadConn
}

func TestSQLiteSnapshotUsesWriteHandleAndRejectsUnsafeTargets(t *testing.T) {
	sourcePath := filepath.Join(t.TempDir(), "source.db")
	store, err := OpenSQLite(sourcePath, 1)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), "CREATE TABLE snapshot_data (value TEXT NOT NULL)")
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(context.Background(), "INSERT INTO snapshot_data (value) VALUES (?)", "captured")
		return err
	}); err != nil {
		t.Fatalf("seed database: %v", err)
	}

	destination := filepath.Join(t.TempDir(), "snapshot.db")
	if err := store.SnapshotSQLite(context.Background(), destination); err != nil {
		t.Fatalf("SnapshotSQLite: %v", err)
	}
	snapshot, err := OpenSQLite(destination, 1)
	if err != nil {
		t.Fatalf("open snapshot: %v", err)
	}
	var value string
	if err := snapshot.QueryRowContext(context.Background(), "SELECT value FROM snapshot_data").Scan(&value); err != nil {
		_ = snapshot.Close()
		t.Fatalf("read snapshot: %v", err)
	}
	if value != "captured" {
		_ = snapshot.Close()
		t.Fatalf("snapshot value = %q, want captured", value)
	}
	if err := snapshot.Close(); err != nil {
		t.Fatalf("close snapshot: %v", err)
	}
	if err := store.SnapshotSQLite(context.Background(), sourcePath); err == nil {
		t.Fatal("SnapshotSQLite accepted its source file as the destination")
	}
	if err := store.SnapshotSQLite(context.Background(), destination); err == nil {
		t.Fatal("SnapshotSQLite overwrote an existing destination")
	}
}

func TestSQLiteStoreConcurrentReadersAndWriters(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "concurrent.db"), 25)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	if err := store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), "CREATE TABLE writes (id INTEGER PRIMARY KEY, value TEXT NOT NULL)")
		if err != nil {
			return err
		}
		for worker := 0; worker < 20; worker++ {
			if _, err := tx.ExecContext(context.Background(), "INSERT INTO writes (id, value) VALUES (?, ?)", worker+1, fmt.Sprintf("writer-%d", worker)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("create table: %v", err)
	}

	testEndsAt := time.Now().Add(10 * time.Second)
	errCh := make(chan error, 40)
	var workers sync.WaitGroup
	for worker := 0; worker < 20; worker++ {
		workers.Add(1)
		go func(worker int) {
			defer workers.Done()
			for time.Now().Before(testEndsAt) {
				opCtx, cancel := context.WithTimeout(context.Background(), TimeoutWrite)
				err := store.Write(opCtx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(opCtx, "UPDATE writes SET value=? WHERE id=?", fmt.Sprintf("writer-%d", worker), worker+1)
					return err
				})
				cancel()
				if err != nil {
					if time.Now().Before(testEndsAt) {
						errCh <- err
					}
					return
				}
			}
		}(worker)
	}
	for worker := 0; worker < 20; worker++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for time.Now().Before(testEndsAt) {
				opCtx, cancel := context.WithTimeout(context.Background(), TimeoutSimpleSelect)
				reader, err := store.Read(opCtx)
				if err != nil {
					cancel()
					if time.Now().Before(testEndsAt) {
						errCh <- err
					}
					return
				}
				rows, err := reader.QueryContext(opCtx, "SELECT COUNT(*) FROM writes")
				if err != nil {
					_ = reader.Close()
					cancel()
					if time.Now().Before(testEndsAt) {
						errCh <- err
					}
					return
				}
				if rows.Next() {
					var count int
					err = rows.Scan(&count)
					if err == nil && count != 20 {
						err = fmt.Errorf("reader observed %d rows, want 20", count)
					}
				} else if rows.Err() != nil {
					err = rows.Err()
				} else {
					err = fmt.Errorf("reader returned no count row")
				}
				if closeErr := rows.Close(); err == nil {
					err = closeErr
				}
				if closeErr := reader.Close(); err == nil {
					err = closeErr
				}
				cancel()
				if err != nil {
					if time.Now().Before(testEndsAt) {
						errCh <- err
					}
					return
				}
			}
		}()
	}
	workers.Wait()
	close(errCh)
	for err := range errCh {
		t.Errorf("concurrent SQLite operation: %v", err)
	}
}
