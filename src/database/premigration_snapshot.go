package database

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var sqliteIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func createPreMigrationSnapshot(db *sql.DB, table, backupDir string, now time.Time) error {
	if db == nil || !sqliteIdentifier.MatchString(table) {
		return errors.New("invalid database or table")
	}
	var source string
	rows, err := db.Query(`PRAGMA database_list`)
	if err != nil {
		return fmt.Errorf("inspect database path: %w", err)
	}
	for rows.Next() {
		var sequence int
		var name, path string
		if err := rows.Scan(&sequence, &name, &path); err != nil {
			_ = rows.Close()
			return fmt.Errorf("read database path: %w", err)
		}
		if name == "main" {
			source = path
			break
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("finish database path query: %w", err)
	}
	if source == "" {
		return nil
	}
	writeDB := db
	if store, ok := sqliteStoresByDB.Load(db); ok {
		writeDB = store.(*Store).writeDB
	}
	if backupDir == "" {
		return errors.New("backup directory is unavailable")
	}
	directory := filepath.Join(backupDir, "premigration")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create snapshot directory: %w", err)
	}
	if err := os.Chmod(directory, 0o700); err != nil {
		return fmt.Errorf("secure snapshot directory: %w", err)
	}
	if info, err := os.Lstat(directory); err != nil {
		return fmt.Errorf("inspect snapshot directory: %w", err)
	} else if !info.IsDir() {
		return errors.New("snapshot path is not a directory")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	filename := filepath.Base(source) + "." + now.UTC().Format("20060102T150405.000000000Z") + ".db"
	destination := filepath.Join(directory, filename)
	if _, err := writeDB.Exec(`VACUUM INTO ?`, destination); err != nil {
		return fmt.Errorf("VACUUM INTO: %w", err)
	}
	if err := os.Chmod(destination, 0o600); err != nil {
		_ = os.Remove(destination)
		return fmt.Errorf("secure snapshot file: %w", err)
	}
	copyDB, err := sql.Open("sqlite", destination)
	if err != nil {
		_ = os.Remove(destination)
		return fmt.Errorf("open snapshot for verification: %w", err)
	}
	defer func() { _ = copyDB.Close() }()
	var integrity string
	if err := copyDB.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		_ = os.Remove(destination)
		return fmt.Errorf("snapshot integrity check: %v", errors.Join(err, errors.New(integrity)))
	}
	var sourceCount, copyCount int64
	if err := db.QueryRow(`SELECT COUNT(*) FROM "` + table + `"`).Scan(&sourceCount); err != nil {
		_ = os.Remove(destination)
		return fmt.Errorf("count source rows: %w", err)
	}
	if err := copyDB.QueryRow(`SELECT COUNT(*) FROM "` + table + `"`).Scan(&copyCount); err != nil {
		_ = os.Remove(destination)
		return fmt.Errorf("count snapshot rows: %w", err)
	}
	if sourceCount != copyCount {
		_ = os.Remove(destination)
		return fmt.Errorf("snapshot row count mismatch: source=%d snapshot=%d", sourceCount, copyCount)
	}
	return nil
}

func createLibSQLPreMigrationSnapshot(db *sql.DB, table string, now time.Time) error {
	if db == nil || !sqliteIdentifier.MatchString(table) {
		return errors.New("invalid libSQL database or table")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	snapshot := table + "_premigration_" + now.UTC().Format("20060102T150405Z")
	quotedTable := `"` + table + `"`
	quotedSnapshot := `"` + snapshot + `"`
	if _, err := db.Exec(`CREATE TABLE ` + quotedSnapshot + ` AS SELECT * FROM ` + quotedTable); err != nil {
		return fmt.Errorf("create libSQL snapshot %q: %w", snapshot, err)
	}
	removeSnapshot := func() {
		_, _ = db.Exec(`DROP TABLE ` + quotedSnapshot)
	}
	var sourceCount, snapshotCount int64
	if err := db.QueryRow(`SELECT COUNT(*) FROM ` + quotedTable).Scan(&sourceCount); err != nil {
		removeSnapshot()
		return fmt.Errorf("count source rows for libSQL snapshot %q: %w", snapshot, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM ` + quotedSnapshot).Scan(&snapshotCount); err != nil {
		removeSnapshot()
		return fmt.Errorf("count rows in libSQL snapshot %q: %w", snapshot, err)
	}
	if sourceCount != snapshotCount {
		removeSnapshot()
		return fmt.Errorf("libSQL snapshot %q row count mismatch: source=%d snapshot=%d", snapshot, sourceCount, snapshotCount)
	}
	return nil
}

func libSQLNullablePasswordHashNeedsRebuild(db *sql.DB, table string) (bool, error) {
	if db == nil || !sqliteIdentifier.MatchString(table) {
		return false, errors.New("invalid libSQL database or table")
	}
	rows, err := db.Query(`PRAGMA table_info("` + table + `")`)
	if err != nil {
		return false, fmt.Errorf("inspect libSQL table %q: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			return false, fmt.Errorf("scan libSQL table %q: %w", table, err)
		}
		if name == "password_hash" {
			return notNull != 0, rows.Err()
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("read libSQL table %q: %w", table, err)
	}
	return false, nil
}

func pruneLibSQLPreMigrationSnapshots(db *sql.DB, cutoff time.Time) error {
	if db == nil {
		return nil
	}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		return fmt.Errorf("list libSQL pre-migration snapshots: %w", err)
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return fmt.Errorf("read libSQL table name: %w", err)
		}
		names = append(names, name)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("finish libSQL table listing: %w", err)
	}
	pattern := regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)_premigration_(\d{8}T\d{6}Z)$`)
	for _, name := range names {
		match := pattern.FindStringSubmatch(name)
		if len(match) != 3 {
			continue
		}
		created, err := time.Parse("20060102T150405Z", match[2])
		if err != nil || !created.Before(cutoff.UTC()) {
			continue
		}
		if _, err := db.Exec(`DROP TABLE "` + name + `"`); err != nil {
			return fmt.Errorf("remove expired libSQL snapshot %q: %w", name, err)
		}
	}
	return nil
}

func prunePreMigrationSnapshots(backupDir string, cutoff time.Time) error {
	if backupDir == "" {
		return nil
	}
	directory := filepath.Join(backupDir, "premigration")
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read pre-migration snapshot directory: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".db") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("inspect pre-migration snapshot %q: %w", entry.Name(), err)
		}
		if info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
			if err := os.Remove(filepath.Join(directory, entry.Name())); err != nil {
				return fmt.Errorf("remove expired pre-migration snapshot %q: %w", entry.Name(), err)
			}
		}
	}
	return nil
}

// PrunePreMigrationSnapshots removes local rebuild snapshots older than seven days.
func PrunePreMigrationSnapshots(backupDir string, now time.Time) error {
	cutoff := now.UTC().Add(-7 * 24 * time.Hour)
	if err := prunePreMigrationSnapshots(backupDir, cutoff); err != nil {
		return err
	}
	for _, store := range []*Store{GetServerStore(), GetUsersStore()} {
		if store == nil || !IsRemoteDatabase(store.DB()) || RemoteDatabaseDialect(store.DB()) != "libsql" {
			continue
		}
		if err := pruneLibSQLPreMigrationSnapshots(store.DB(), cutoff); err != nil {
			return err
		}
	}
	return nil
}
