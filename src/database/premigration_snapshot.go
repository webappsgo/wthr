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
	return prunePreMigrationSnapshots(backupDir, now.UTC().Add(-7*24*time.Hour))
}
