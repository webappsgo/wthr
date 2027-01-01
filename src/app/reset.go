package app

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/util"
)

var errInstanceAlreadyRunning = errors.New("already running")

func runStartupReset(dirs *paths.AppDirectories, instanceLock *flock.Flock) (bool, error) {
	if dirs == nil {
		return false, nil
	}
	settings, err := config.ReadResetConnectionSettings()
	if err != nil {
		return false, fmt.Errorf("read reset connection settings: %w", err)
	}
	driver, _, err := config.ReadSetting("db.driver")
	if err != nil {
		return false, err
	}
	urlValue, _, err := config.ReadSetting("db.url")
	if err != nil {
		return false, err
	}
	remoteDatabase := isRemoteResetDatabase(resetSettingString(driver), resetSettingString(urlValue))
	serverPath := filepath.Join(paths.GetDatabaseDir(dirs), "server.db")
	_, statErr := os.Stat(serverPath)
	if statErr != nil && !os.IsNotExist(statErr) {
		return false, statErr
	}
	hasDataFiles, err := util.DataDirectoryHasFiles(dirs.Data)
	if err != nil {
		return false, err
	}
	nodeVersionValue, nodeExists, err := config.ReadSetting("server.spec_version")
	if err != nil {
		return false, err
	}
	nodeVersion := resetSettingString(nodeVersionValue)
	if !nodeExists && !remoteDatabase && statErr != nil && !hasDataFiles {
		return true, nil
	}
	databaseVersion := ""
	databaseExists := false
	if remoteDatabase {
		databaseVersion, databaseExists, err = database.ReadRemoteSpecVersion(resetSettingString(driver), resetSettingString(urlValue))
	} else {
		databaseVersion, databaseExists, err = readSQLiteSpecVersion(serverPath)
	}
	if err != nil {
		return false, err
	}
	if remoteDatabase && !nodeExists && !databaseExists && !hasDataFiles {
		return true, nil
	}
	cutoffReached := time.Now().UTC().Format("200601021504") >= AppResetCutoff
	required := requiredSpecVersion(time.Now())
	if !AppReset {
		required = AppResetCutoff
	}
	nodeStale := !nodeExists || nodeVersion < required
	databaseStale := !databaseExists || databaseVersion < required
	if !cutoffReached || !nodeStale && !databaseStale {
		return false, nil
	}
	if !AppReset {
		log.Printf("WARN: installation node version %s and database version %s are older than reset cutoff %s; app_reset is not set", resetVersionLabel(nodeVersion), resetVersionLabel(databaseVersion), AppResetCutoff)
		return false, nil
	}
	if instanceLock != nil {
		locked, err := instanceLock.TryLock()
		if err != nil {
			return false, fmt.Errorf("acquire exclusive instance lock for reset: %w", err)
		}
		if !locked {
			return false, errInstanceAlreadyRunning
		}
	}
	if remoteDatabase {
		if err := database.ResetRemoteApplicationDatabase(resetSettingString(driver), resetSettingString(urlValue)); err != nil {
			return false, fmt.Errorf("reset remote application database: %w", err)
		}
	} else if err := resetLocalDatabases(serverPath, filepath.Join(paths.GetDatabaseDir(dirs), "users.db")); err != nil {
		return false, fmt.Errorf("reset application databases: %w", err)
	}
	if nodeStale {
		if err := config.WriteResetConnectionSettings(dirs.Config, settings); err != nil {
			return false, err
		}
		for _, item := range []struct {
			path string
			keep []string
		}{
			{dirs.Config, []string{"server.yml", "secrets.yml", "instance.lock", "ssl", "tor", "i2p"}},
			{dirs.Data, []string{"tor", "i2p"}},
			{dirs.Database, nil},
			{dirs.Cache, nil},
			{dirs.Log, []string{"audit.log", "audit.log.anchor", "audit"}},
			{dirs.Backup, nil},
		} {
			if item.path == "" || !isOwnedResetPath(item.path, dirs.Config, dirs.Data) {
				continue
			}
			if err := clearResetDirectory(item.path, item.keep); err != nil {
				return false, err
			}
		}
		if err := config.FinishResetConnectionSettings(dirs.Config, settings); err != nil {
			return false, err
		}
	}
	if instanceLock != nil {
		if err := instanceLock.RLock(); err != nil {
			return false, fmt.Errorf("return to shared instance lock after reset: %w", err)
		}
	}
	log.Printf("WARN: application reset completed from node version %s and database version %s to required version %s; reconfigure the server", resetVersionLabel(nodeVersion), resetVersionLabel(databaseVersion), required)
	config.SetGlobalConfig(nil)
	return true, nil
}

func resetSettingString(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func readSQLiteSpecVersion(path string) (string, bool, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return "", false, nil
	} else if err != nil {
		return "", false, err
	}
	db, err := sql.Open("sqlite", path+"?mode=ro")
	if err != nil {
		return "", false, err
	}
	defer db.Close()
	var exists int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'server_state'").Scan(&exists); err != nil {
		return "", false, err
	}
	if exists == 0 {
		return "", false, nil
	}
	var version string
	err = db.QueryRow("SELECT value FROM server_state WHERE id = ?", "server.spec_version").Scan(&version)
	if err == sql.ErrNoRows {
		return "", true, nil
	}
	return version, true, err
}

func resetLocalDatabases(paths ...string) error {
	for _, path := range paths {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		db, err := sql.Open("sqlite", path)
		if err != nil {
			return err
		}
		if _, err := db.Exec("PRAGMA foreign_keys = OFF"); err != nil {
			_ = db.Close()
			return err
		}
		rows, err := db.Query("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'")
		if err != nil {
			_ = db.Close()
			return err
		}
		var tables []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				_ = rows.Close()
				_ = db.Close()
				return err
			}
			tables = append(tables, name)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			_ = db.Close()
			return err
		}
		_ = rows.Close()
		sort.SliceStable(tables, func(i, j int) bool {
			if tables[i] == "server_state" {
				return false
			}
			if tables[j] == "server_state" {
				return true
			}
			return tables[i] < tables[j]
		})
		for _, table := range tables {
			if _, err := db.Exec("DROP TABLE IF EXISTS \"" + strings.ReplaceAll(table, "\"", "\"\"") + "\""); err != nil {
				_ = db.Close()
				return err
			}
		}
		if err := db.Close(); err != nil {
			return err
		}
	}
	return nil
}

func clearResetDirectory(root string, keep []string) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	kept := make(map[string]struct{}, len(keep))
	for _, name := range keep {
		kept[name] = struct{}{}
	}
	for _, entry := range entries {
		if _, ok := kept[entry.Name()]; ok {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func isOwnedResetPath(path string, roots ...string) bool {
	clean := filepath.Clean(path)
	for _, root := range roots {
		if root == "" {
			continue
		}
		base := filepath.Clean(root)
		if clean == base || strings.HasPrefix(clean, base+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

func isRemoteResetDatabase(driver, connectionURL string) bool {
	driver = strings.ToLower(strings.TrimSpace(driver))
	connectionURL = strings.ToLower(strings.TrimSpace(connectionURL))
	return driver != "" && driver != "file" && driver != "sqlite" || strings.HasPrefix(connectionURL, "postgres://") || strings.HasPrefix(connectionURL, "postgresql://") || strings.HasPrefix(connectionURL, "mysql://") || strings.HasPrefix(connectionURL, "mariadb://") || strings.HasPrefix(connectionURL, "sqlserver://") || strings.HasPrefix(connectionURL, "mssql://") || strings.HasPrefix(connectionURL, "libsql://") || strings.HasPrefix(connectionURL, "turso://")
}

func resetVersionLabel(version string) string {
	if version == "" {
		return "missing"
	}
	return version
}
