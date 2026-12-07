package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oklog/ulid/v2"
	"github.com/webappsgo/wthr/src/backup"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// BackupFile represents a backup file information
type BackupFile struct {
	Filename string    `json:"filename"`
	Size     int64     `json:"size"`
	Created  time.Time `json:"created"`
}

// SaveWebSettings handles saving web configuration settings
func SaveWebSettings(w http.ResponseWriter, r *http.Request) {
	var settings map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
		BadRequest(w, r, "Invalid request data")
		return
	}

	// Get database from context
	if _, exists := reqctx.GetValue(r.Context(), "db"); !exists {
		InternalError(w, r, "Database connection not available")
		return
	}

	settingsModel := &model.SettingsModel{Store: database.GetServerStore()}

	// Save each setting to database
	for key, value := range settings {
		if err := config.WriteSetting(key, value); err != nil {
			InternalError(w, r, fmt.Sprintf("Failed to save setting %s: %v", key, err))
			return
		}
		if config.CanonicalConfigOwner(key) == "secrets.yml" {
			continue
		}
		var err error
		switch v := value.(type) {
		case string:
			err = settingsModel.SetString(key, v)
		case float64:
			err = settingsModel.SetInt(key, int(v))
		case bool:
			err = settingsModel.SetBool(key, v)
		default:
			err = settingsModel.SetJSON(key, v)
		}

		if err != nil {
			InternalError(w, r, fmt.Sprintf("Failed to save setting %s: %v", key, err))
			return
		}
	}

	RespondSuccess(w, r, "Web settings saved successfully")
}

// SaveSecuritySettings handles saving security configuration
func SaveSecuritySettings(w http.ResponseWriter, r *http.Request) {
	var settings map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
		BadRequest(w, r, "Invalid request data")
		return
	}

	// Get database from context
	if _, exists := reqctx.GetValue(r.Context(), "db"); !exists {
		InternalError(w, r, "Database connection not available")
		return
	}

	settingsModel := &model.SettingsModel{Store: database.GetServerStore()}

	// Save each setting to database
	for key, value := range settings {
		var err error
		switch v := value.(type) {
		case string:
			err = settingsModel.SetString(key, v)
		case float64:
			err = settingsModel.SetInt(key, int(v))
		case bool:
			err = settingsModel.SetBool(key, v)
		default:
			err = settingsModel.SetJSON(key, v)
		}

		if err != nil {
			InternalError(w, r, fmt.Sprintf("Failed to save setting %s: %v", key, err))
			return
		}
	}

	RespondSuccess(w, r, "Security settings saved successfully")
}

// TestDatabaseConnection tests the database connection
func TestDatabaseConnection(w http.ResponseWriter, r *http.Request) {
	db, exists := reqctx.GetValue(r.Context(), "db")
	if !exists {
		InternalError(w, r, "Database connection not available")
		return
	}

	start := time.Now()
	store, ok := db.(*database.Store)
	if !ok || store == nil {
		InternalError(w, r, "Database connection not available")
		return
	}
	if err := store.Probe(r.Context()); err != nil {
		InternalError(w, r, fmt.Sprintf("Database connection failed: %v", err))
		return
	}
	latency := time.Since(start)

	RespondSuccess(w, r, "Database connection successful", map[string]interface{}{
		"latency": latency.String(),
		"status":  "connected",
	})
}

// OptimizeDatabase optimizes the database
func OptimizeDatabase(w http.ResponseWriter, r *http.Request) {
	db, exists := reqctx.GetValue(r.Context(), "db")
	if !exists {
		InternalError(w, r, "Database connection not available")
		return
	}

	store, ok := db.(*database.Store)
	if !ok || store == nil {
		InternalError(w, r, "Database connection not available")
		return
	}

	// Run ANALYZE to update statistics
	if _, err := database.ExecContext(context.Background(), store, database.TimeoutBulk, "ANALYZE"); err != nil {
		InternalError(w, r, fmt.Sprintf("Failed to analyze database: %v", err))
		return
	}

	RespondSuccess(w, r, "Database optimized successfully", map[string]interface{}{
		"operation": "ANALYZE completed",
	})
}

// ClearCache clears the application cache
func ClearCache(w http.ResponseWriter, r *http.Request) {
	// Get cache manager from context
	cacheInterface, exists := reqctx.GetValue(r.Context(), "cache")
	if !exists {
		RespondSuccess(w, r, "Cache not configured (running without cache)")
		return
	}

	cache, ok := cacheInterface.(*service.CacheManager)
	if !ok || !cache.IsEnabled() {
		RespondSuccess(w, r, "Cache not enabled")
		return
	}

	// Flush all cache entries
	if err := cache.Flush(); err != nil {
		InternalError(w, r, fmt.Sprintf("Failed to clear cache: %v", err))
		return
	}

	RespondSuccess(w, r, "Cache cleared successfully")
}

// VacuumDatabase performs database vacuum operation
func VacuumDatabase(w http.ResponseWriter, r *http.Request) {
	db, exists := reqctx.GetValue(r.Context(), "db")
	if !exists {
		InternalError(w, r, "Database connection not available")
		return
	}

	store, ok := db.(*database.Store)
	if !ok || store == nil {
		InternalError(w, r, "Database connection not available")
		return
	}
	if !store.IsSQLite() {
		RespondError(w, r, http.StatusNotImplemented, ErrNotImplemented, "VACUUM is supported only for local SQLite databases")
		return
	}
	trigger, exists := reqctx.GetValue(r.Context(), "maintenance_scheduler")
	maintenanceScheduler, ok := trigger.(interface{ TriggerTask(string) error })
	if !exists || !ok || maintenanceScheduler == nil {
		RespondError(w, r, http.StatusNotImplemented, ErrNotImplemented, "database maintenance is unavailable")
		return
	}
	if err := maintenanceScheduler.TriggerTask("database_vacuum"); err != nil {
		log.Printf("WARNING: Could not schedule database vacuum: %v", err)
		RespondError(w, r, http.StatusServiceUnavailable, ErrServiceUnavail, "database maintenance could not be scheduled")
		return
	}
	RespondNegotiatedData(w, r, http.StatusAccepted, map[string]interface{}{
		"ok":   true,
		"data": map[string]interface{}{"status": "accepted", "task": "database_vacuum"},
	})
}

// backupArchiveSuffixes are the only two archive shapes src/backup produces
// (AI.md PART 22): a gzipped tarball, or that same tarball encrypted with
// AES-256-GCM. Both list and download/delete key off this one predicate so a
// file that appears in the list is always addressable by the other endpoints.
var backupArchiveSuffixes = []string{".tar.gz", ".tar.gz.enc"}

// isBackupArchiveName reports whether a directory entry is a backup archive.
func isBackupArchiveName(name string) bool {
	for _, suffix := range backupArchiveSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// adminBackupDir resolves the directory backups live in through backup.ResolveDir, the one
// resolver (AI.md PART 8 GetBackupDir) the CLI, the scheduler retention sweep and the backup
// writer also use, so a backup is visible to all of them. A DATA_DIR override points the
// handlers at exactly the tree src/backup writes to.
func adminBackupDir() string {
	_, dataDir := adminBackupRoots()

	return backup.ResolveDir(dataDir)
}

// adminBackupRoots returns the config and data directories a backup is taken
// from, resolved with the same env-first precedence as adminBackupDir.
func adminBackupRoots() (string, string) {
	configDir := os.Getenv("CONFIG_DIR")
	if configDir == "" {
		configDir = paths.GetConfigDir()
	}
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = paths.GetDataDir()
	}
	return configDir, dataDir
}

// resolveBackupFile validates a client-supplied backup name and returns its
// absolute path. Only a bare file name is accepted: a name carrying any
// directory separator, a "." or ".." segment, or a null byte is rejected
// before it ever reaches the filesystem, so no request can address a file
// outside the backup directory (AI.md PART 5 path security).
func resolveBackupFile(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("backup filename is required")
	}
	if strings.ContainsRune(name, 0) || name != filepath.Base(name) || name == "." || name == ".." {
		return "", fmt.Errorf("invalid backup filename")
	}
	if !isBackupArchiveName(name) {
		return "", fmt.Errorf("invalid backup filename")
	}
	return filepath.Join(adminBackupDir(), name), nil
}

// CreateBackup creates a backup of the database and configuration
func CreateBackup(w http.ResponseWriter, r *http.Request) {
	configDir, dataDir := adminBackupRoots()

	// The admin panel exposes the same optional contents the CLI does: an
	// encryption password (PART 22 makes it mandatory only under compliance
	// mode) and the two optional payloads.
	password := r.PostFormValue("password")
	includeSSL := r.PostFormValue("include_ssl") == "true"
	includeData := r.PostFormValue("include_data") == "true"

	// Manual admin-triggered backups honor the same tiered retention policy
	// (AI.md PART 22) as the scheduled daily backup - falls back to
	// backup.DefaultRetention() if the settings model can't be resolved.
	retention := backup.DefaultRetention()
	if settings, err := adminSettingsModel(r); err == nil {
		retention = backupRetentionFromSettings(settings)
	}

	svc := backup.New(configDir, dataDir)
	backupPath, deleted, err := svc.CreateBackupArchive(backup.BackupOptions{
		ConfigDir:   configDir,
		DataDir:     dataDir,
		Password:    password,
		IncludeSSL:  includeSSL,
		IncludeData: includeData,
		CreatedBy:   AdminUsername(r),
		AppVersion:  Version,
		Retention:   &retention,
	})
	if err != nil {
		if errors.Is(err, backup.ErrComplianceEncryptionRequired) {
			if wantsFormSubmission(r) {
				SetFlash(w, r, "error", "admin.backup.compliance_required")
				http.Redirect(w, r, adminPagePath(r, "/backup"), http.StatusSeeOther)
				return
			}
			RespondError(w, r, http.StatusConflict, "COMPLIANCE_ENCRYPTION_REQUIRED", Translate(r, "admin.backup.compliance_required"))
			return
		}
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/backup"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		InternalError(w, r, "Failed to create backup: "+err.Error())
		return
	}

	logBackupRetentionAudit(r, backupPath, deleted)

	info, err := os.Stat(backupPath)
	if err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/backup"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		InternalError(w, r, "Backup created but could not stat file: "+err.Error())
		return
	}

	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/backup"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}
	RespondSuccess(w, r, "Backup created successfully", map[string]interface{}{
		"filename":  filepath.Base(backupPath),
		"size":      info.Size(),
		"created":   info.ModTime(),
		"encrypted": strings.HasSuffix(backupPath, ".enc"),
	})
}

// RestoreBackup restores from a backup file. The archive is either uploaded in
// the "backup" multipart field or named by the "filename" field, in which case
// it is taken from the backup directory.
func RestoreBackup(w http.ResponseWriter, r *http.Request) {
	configDir, dataDir := adminBackupRoots()
	password := r.PostFormValue("password")

	backupPath := ""
	if name := r.PostFormValue("filename"); name != "" {
		resolved, err := resolveBackupFile(name)
		if err != nil {
			BadRequest(w, r, err.Error())
			return
		}
		if _, statErr := os.Stat(resolved); statErr != nil {
			NotFound(w, r, "Backup file not found")
			return
		}
		backupPath = resolved
	} else {
		file, header, err := r.FormFile("backup")
		if err != nil {
			BadRequest(w, r, "No backup file provided")
			return
		}
		defer func() { _ = file.Close() }()

		if !isBackupArchiveName(filepath.Base(header.Filename)) {
			BadRequest(w, r, "Uploaded file is not a backup archive")
			return
		}

		// The upload is staged under the backup directory rather than the
		// system temp dir so a restore never crosses a filesystem boundary and
		// never leaves an archive outside the app's own tree.
		if err := os.MkdirAll(adminBackupDir(), 0o700); err != nil {
			InternalError(w, r, "Failed to access backups directory")
			return
		}
		suffix := ".tar.gz"
		if strings.HasSuffix(header.Filename, ".enc") {
			suffix = ".tar.gz.enc"
		}
		staged, err := os.CreateTemp(adminBackupDir(), "upload-*"+suffix)
		if err != nil {
			InternalError(w, r, "Failed to stage uploaded backup")
			return
		}
		stagedPath := staged.Name()
		// The staged copy is transient input to the restore, not a backup the
		// operator asked to keep, so it is removed on every exit path.
		defer func() { _ = os.Remove(stagedPath) }()
		settings, settingsErr := adminSettingsModel(r)
		if settingsErr != nil {
			_ = staged.Close()
			InternalError(w, r, settingsErr.Error())
			return
		}
		limit := backupSizeSetting(settings, "server.restore.max_archive_size", "20G", 20<<30)
		written, err := io.Copy(staged, io.LimitReader(file, limit+1))
		if err != nil {
			_ = staged.Close()
			InternalError(w, r, "Failed to store uploaded backup")
			return
		}
		if written > limit {
			_ = staged.Close()
			BadRequest(w, r, "Uploaded backup exceeds the configured archive size limit")
			return
		}
		if err := staged.Close(); err != nil {
			InternalError(w, r, "Failed to store uploaded backup")
			return
		}
		backupPath = stagedPath
	}

	svc := backup.New(configDir, dataDir)
	settings, settingsErr := adminSettingsModel(r)
	if settingsErr != nil {
		InternalError(w, r, settingsErr.Error())
		return
	}
	archiveLimit := backupSizeSetting(settings, "server.restore.max_archive_size", "20G", 20<<30)
	expandedLimit := backupSizeSetting(settings, "server.restore.max_expanded_size", "50G", 50<<30)
	if err := svc.Restore(backup.RestoreOptions{
		BackupPath: backupPath,
		Password:   password,
		ConfigDir:  configDir,
		DataDir:    dataDir,
		Force:      true,
		SameServer: true,
		Limits: backup.RestoreLimits{
			MaxArchiveSize: archiveLimit, MaxExpandedSize: expandedLimit,
			MaxFiles:      settings.GetInt("server.restore.max_files", 1000000),
			MaxPathLength: settings.GetInt("server.restore.max_path_length", 4096),
			MaxFileSize:   expandedLimit,
		},
	}); err != nil {
		InternalError(w, r, "Failed to restore backup: "+err.Error())
		return
	}

	RespondSuccess(w, r, "Backup restored successfully. Restart the server to load the restored configuration.", map[string]interface{}{
		"filename": filepath.Base(backupPath),
	})
}

// ListBackups lists all available backup files
func ListBackups(w http.ResponseWriter, r *http.Request) {
	backups, err := readBackupFiles()
	if err != nil {
		InternalError(w, r, "Failed to read backups directory")
		return
	}

	RespondData(w, r, backups)
}

// readBackupFiles returns every backup archive in the backup directory, newest
// first. A missing directory is an empty list, not an error - no backup has
// been taken yet.
func readBackupFiles() ([]BackupFile, error) {
	entries, err := os.ReadDir(adminBackupDir())
	if err != nil {
		if os.IsNotExist(err) {
			return []BackupFile{}, nil
		}
		return nil, err
	}

	backups := []BackupFile{}
	for _, entry := range entries {
		if entry.IsDir() || !isBackupArchiveName(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		backups = append(backups, BackupFile{
			Filename: entry.Name(),
			Size:     info.Size(),
			Created:  info.ModTime(),
		})
	}

	sort.Slice(backups, func(i, j int) bool {
		return backups[i].Created.After(backups[j].Created)
	})
	return backups, nil
}

// BackupFilesForPage supplies the server-rendered backup history table.
func BackupFilesForPage() []BackupFile {
	files, err := readBackupFiles()
	if err != nil {
		return []BackupFile{}
	}
	return files
}

// BackupStats reports the backup counters the admin backup page shows: how many
// archives exist, how much disk they use, when the newest one was taken and
// when the scheduler will take the next one.
func BackupStats(w http.ResponseWriter, r *http.Request) {
	backups, err := readBackupFiles()
	if err != nil {
		InternalError(w, r, "Failed to read backups directory")
		return
	}

	var totalSize int64
	for _, item := range backups {
		totalSize += item.Size
	}

	stats := map[string]interface{}{
		"count":      len(backups),
		"total_size": totalSize,
		"directory":  adminBackupDir(),
	}
	if len(backups) > 0 {
		stats["last_backup"] = backups[0].Created
		stats["last_filename"] = backups[0].Filename
	}
	if nextRun := nextScheduledBackup(); nextRun != "" {
		stats["next_backup"] = nextRun
	}

	RespondData(w, r, stats)
}

// nextScheduledBackup returns the stored next_run of the soonest enabled backup
// task. The scheduler owns that column, so an unreachable database or an
// unregistered task simply yields no value rather than an error - the counter
// is informational.
func nextScheduledBackup() string {
	db := database.GetServerStore()
	if db == nil {
		return ""
	}
	var nextRun sql.NullInt64
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		"SELECT next_run FROM scheduler_tasks WHERE id LIKE 'backup%' AND enabled = 1 AND next_run IS NOT NULL ORDER BY next_run ASC LIMIT 1").Scan(&nextRun)
	if err != nil || !nextRun.Valid {
		return ""
	}
	return time.Unix(nextRun.Int64, 0).UTC().Format(time.RFC3339)
}

// DownloadBackup downloads a specific backup file
func DownloadBackup(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "id")
	if name == "" {
		name = chi.URLParam(r, "filename")
	}
	backupPath, err := resolveBackupFile(name)
	if err != nil {
		if strings.ContainsRune(name, filepath.Separator) || strings.Contains(name, "..") {
			if detectErr := service.RecordFileAccessAnomaly(r.Context(), database.GetUsersStore(), database.GetServerStore(), util.TrustedGetClientIP(r)); detectErr != nil {
				log.Printf("WARNING: backup file access detection failed")
			}
		}
		BadRequest(w, r, err.Error())
		return
	}

	if _, err := os.Stat(backupPath); err != nil {
		NotFound(w, r, "Backup file not found")
		return
	}

	w.Header().Set("Content-Description", "File Transfer")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filepath.Base(backupPath)+"\"")
	w.Header().Set("Content-Type", "application/gzip")
	http.ServeFile(w, r, backupPath)
}

// DeleteBackup deletes a backup file
func DeleteBackup(w http.ResponseWriter, r *http.Request) {
	backupPath, err := resolveBackupFile(chi.URLParam(r, "filename"))
	if err != nil {
		BadRequest(w, r, err.Error())
		return
	}

	if _, err := os.Stat(backupPath); err != nil {
		NotFound(w, r, "Backup file not found")
		return
	}

	if err := os.Remove(backupPath); err != nil {
		InternalError(w, r, "Failed to delete backup: "+err.Error())
		return
	}

	RespondSuccess(w, r, "Backup deleted successfully")
}

// backupRetentionFromSettings resolves the tiered retention config from the
// DB-backed settings keys per AI.md PART 22. If the tiered
// `backup.retention.max_backups` key was never saved, it migrates the legacy
// day-count `backup.retention` key (its closest analogue, since the
// scheduler only ever creates one full backup per day) into max_backups
// rather than silently discarding an operator's prior choice.
func backupRetentionFromSettings(settings *model.SettingsModel) backup.RetentionConfig {
	maxBackups := backupLegacyRetentionDefault
	if _, err := settings.GetSetting("server.backup.retention.max_backups"); err == nil {
		maxBackups = settings.GetInt("server.backup.retention.max_backups", backupLegacyRetentionDefault)
	} else if _, err := settings.GetSetting("backup.retention.max_backups"); err == nil {
		maxBackups = settings.GetInt("backup.retention.max_backups", backupLegacyRetentionDefault)
	} else if _, err := settings.GetSetting("backup.retention"); err == nil {
		maxBackups = settings.GetInt("backup.retention", backupLegacyRetentionDefault)
	}

	return backup.RetentionConfig{
		MaxBackups:   maxBackups,
		KeepWeekly:   settings.GetInt("server.backup.retention.keep_weekly", settings.GetInt("backup.retention.keep_weekly", 0)),
		KeepMonthly:  settings.GetInt("server.backup.retention.keep_monthly", settings.GetInt("backup.retention.keep_monthly", 0)),
		KeepYearly:   settings.GetInt("server.backup.retention.keep_yearly", settings.GetInt("backup.retention.keep_yearly", 0)),
		MaxTotalSize: settings.GetString("server.backup.retention.max_total_size", settings.GetString("backup.retention.max_total_size", "10%")),
	}
}

// backupLegacyRetentionDefault is AI.md PART 22's max_backups default (1),
// used both as the tiered-key default and as the fallback default for the
// legacy day-count key when neither has ever been saved.
const backupLegacyRetentionDefault = 1

// GetBackupSchedule returns the stored automated-backup settings.
func GetBackupSchedule(w http.ResponseWriter, r *http.Request) {
	settings, err := adminSettingsModel(r)
	if err != nil {
		InternalError(w, r, err.Error())
		return
	}

	retention := backupRetentionFromSettings(settings)
	RespondData(w, r, map[string]interface{}{
		"enabled":  settings.GetBool("backup.enabled", true),
		"interval": settings.GetInt("backup.interval", 6),
		"retention": map[string]interface{}{
			"max_backups":    retention.MaxBackups,
			"keep_weekly":    retention.KeepWeekly,
			"keep_monthly":   retention.KeepMonthly,
			"keep_yearly":    retention.KeepYearly,
			"max_total_size": retention.MaxTotalSize,
		},
		"restore": map[string]interface{}{
			"max_archive_size":  settings.GetString("restore.max_archive_size", "1G"),
			"max_expanded_size": settings.GetString("restore.max_expanded_size", "4G"),
			"max_files":         settings.GetInt("restore.max_files", 10000),
			"max_file_size":     settings.GetString("restore.max_file_size", "512M"),
			"max_ratio":         settings.GetInt("restore.max_ratio", 100),
		},
	})
}

// SaveBackupSchedule persists the automated-backup settings the scheduler reads
// on its next run.
func SaveBackupSchedule(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Enabled                *bool   `json:"enabled" form:"enabled"`
		Interval               *int    `json:"interval" form:"interval"`
		MaxBackups             *int    `json:"max_backups" form:"max_backups"`
		KeepWeekly             *int    `json:"keep_weekly" form:"keep_weekly"`
		KeepMonthly            *int    `json:"keep_monthly" form:"keep_monthly"`
		KeepYearly             *int    `json:"keep_yearly" form:"keep_yearly"`
		MaxTotalSize           *string `json:"max_total_size" form:"max_total_size"`
		RestoreMaxArchiveSize  *string `json:"restore_max_archive_size"`
		RestoreMaxExpandedSize *string `json:"restore_max_expanded_size"`
		RestoreMaxFiles        *int    `json:"restore_max_files"`
		RestoreMaxFileSize     *string `json:"restore_max_file_size"`
		RestoreMaxRatio        *int    `json:"restore_max_ratio"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		BadRequest(w, r, "Invalid request data")
		return
	}

	settings, err := adminSettingsModel(r)
	if err != nil {
		InternalError(w, r, err.Error())
		return
	}

	if payload.Enabled != nil {
		if err := settings.SetBool("backup.enabled", *payload.Enabled); err != nil {
			InternalError(w, r, "Failed to save backup settings: "+err.Error())
			return
		}
	}
	// An interval of zero hours would make the scheduler run continuously, so
	// it is rejected rather than stored.
	if payload.Interval != nil {
		if *payload.Interval < 1 || *payload.Interval > 168 {
			BadRequest(w, r, "Backup interval must be between 1 and 168 hours")
			return
		}
		if err := settings.SetInt("backup.interval", *payload.Interval); err != nil {
			InternalError(w, r, "Failed to save backup settings: "+err.Error())
			return
		}
	}

	// Tiered retention per AI.md PART 22: invalid values are rejected at the
	// API boundary (fail the save with a clear message) rather than silently
	// substituted - substitution-on-invalid is reserved for values loaded
	// from a config file at startup, where refusing to start is worse than a
	// corrected default.
	if payload.MaxBackups != nil {
		if *payload.MaxBackups < 1 {
			BadRequest(w, r, "max_backups must be at least 1")
			return
		}
		if err := settings.SetInt("backup.retention.max_backups", *payload.MaxBackups); err != nil {
			InternalError(w, r, "Failed to save backup settings: "+err.Error())
			return
		}
	}
	if payload.KeepWeekly != nil {
		if *payload.KeepWeekly < 0 {
			BadRequest(w, r, "keep_weekly must be 0 or greater")
			return
		}
		if err := settings.SetInt("backup.retention.keep_weekly", *payload.KeepWeekly); err != nil {
			InternalError(w, r, "Failed to save backup settings: "+err.Error())
			return
		}
	}
	if payload.KeepMonthly != nil {
		if *payload.KeepMonthly < 0 {
			BadRequest(w, r, "keep_monthly must be 0 or greater")
			return
		}
		if err := settings.SetInt("backup.retention.keep_monthly", *payload.KeepMonthly); err != nil {
			InternalError(w, r, "Failed to save backup settings: "+err.Error())
			return
		}
	}
	if payload.KeepYearly != nil {
		if *payload.KeepYearly < 0 {
			BadRequest(w, r, "keep_yearly must be 0 or greater")
			return
		}
		if err := settings.SetInt("backup.retention.keep_yearly", *payload.KeepYearly); err != nil {
			InternalError(w, r, "Failed to save backup settings: "+err.Error())
			return
		}
	}
	if payload.MaxTotalSize != nil {
		if _, err := backup.ParseMaxTotalSizeBytes(*payload.MaxTotalSize, 0); err != nil && strings.TrimSpace(*payload.MaxTotalSize) != "" {
			BadRequest(w, r, "max_total_size must be a percent (\"10%\") or an absolute size (\"50G\")")
			return
		}
		if err := settings.SetString("backup.retention.max_total_size", *payload.MaxTotalSize); err != nil {
			InternalError(w, r, "Failed to save backup settings: "+err.Error())
			return
		}
	}
	for _, size := range []struct {
		key, name string
		value     *string
	}{
		{"restore.max_archive_size", "restore_max_archive_size", payload.RestoreMaxArchiveSize},
		{"restore.max_expanded_size", "restore_max_expanded_size", payload.RestoreMaxExpandedSize},
		{"restore.max_file_size", "restore_max_file_size", payload.RestoreMaxFileSize},
	} {
		if size.value == nil {
			continue
		}
		bytes, parseErr := backup.ParseMaxTotalSizeBytes(*size.value, 0)
		if parseErr != nil || bytes <= 0 {
			BadRequest(w, r, size.name+" must be a positive size such as 1G or 512M")
			return
		}
		if err := settings.SetString(size.key, *size.value); err != nil {
			InternalError(w, r, "Failed to save restore settings: "+err.Error())
			return
		}
	}
	if payload.RestoreMaxFiles != nil {
		if *payload.RestoreMaxFiles < 1 || *payload.RestoreMaxFiles > 1000000 {
			BadRequest(w, r, "restore_max_files must be between 1 and 1000000")
			return
		}
		if err := settings.SetInt("restore.max_files", *payload.RestoreMaxFiles); err != nil {
			InternalError(w, r, "Failed to save restore settings: "+err.Error())
			return
		}
	}
	if payload.RestoreMaxRatio != nil {
		if *payload.RestoreMaxRatio < 1 || *payload.RestoreMaxRatio > 10000 {
			BadRequest(w, r, "restore_max_ratio must be between 1 and 10000")
			return
		}
		if err := settings.SetInt("restore.max_ratio", *payload.RestoreMaxRatio); err != nil {
			InternalError(w, r, "Failed to save restore settings: "+err.Error())
			return
		}
	}

	RespondSuccess(w, r, "Backup settings saved successfully")
}

// adminSettingsModel resolves the settings model from the request-scoped
// database handle the admin API middleware installs.
// logBackupRetentionAudit records AI.md PART 22's "backup.retention_cleanup"
// audit event (lines 17009, 36318: "Old backups deleted" / "Deleted files,
// reason, remaining count") after an admin-triggered backup's tiered
// retention sweep removes at least one file. A no-op sweep writes nothing.
// Mirrors logAdminPasskeyAudit's pattern (admin_passkey.go): a best-effort
// write that never fails the request that already succeeded.
func logBackupRetentionAudit(r *http.Request, backupPath string, deleted []string) {
	if len(deleted) == 0 {
		return
	}
	dbHandle, exists := reqctx.GetValue(r.Context(), "db")
	if !exists {
		return
	}
	db, ok := dbHandle.(*database.Store)
	if !ok || db == nil {
		return
	}

	remaining, err := backup.CountBackups(filepath.Dir(backupPath))
	if err != nil {
		remaining = 0
	}

	details, err := json.Marshal(map[string]interface{}{
		"deleted_files":   deleted,
		"reason":          "tiered retention policy",
		"remaining_count": remaining,
	})
	if err != nil {
		return
	}

	_, err = database.ExecContext(context.Background(), db, database.TimeoutWrite, `
		INSERT INTO audit_log
			(ulid, timestamp, actor_type, actor_id, action, resource_type, resource_id, details, ip_address, user_agent, status)
		VALUES (?, ?, 'admin', ?, 'backup.retention_cleanup', 'backup', ?, ?, ?, ?, 'success')
	`,
		ulid.Make().String(),
		dbtime.FormatSQLTimestamp(time.Now()),
		AdminUsername(r),
		filepath.Base(backupPath),
		string(details),
		util.TrustedGetClientIP(r),
		r.UserAgent(),
	)
	if err != nil {
		// Non-fatal: the backup itself already completed. The audit trail
		// still must not lose the failure silently, so record it with context.
		log.Printf("audit log write failed: action=backup_created file=%s error=%v", filepath.Base(backupPath), err)
	}
}

func adminSettingsModel(r *http.Request) (*model.SettingsModel, error) {
	db, exists := reqctx.GetValue(r.Context(), "db")
	if !exists {
		return nil, fmt.Errorf("database connection not available")
	}
	handle, ok := db.(*database.Store)
	if !ok || handle == nil {
		return nil, fmt.Errorf("database connection not available")
	}
	return &model.SettingsModel{Store: handle}, nil
}

// SaveDatabaseSettings handles saving database configuration
func SaveDatabaseSettings(w http.ResponseWriter, r *http.Request) {
	var settings map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
		BadRequest(w, r, "Invalid request data")
		return
	}

	// Get database from context
	if _, exists := reqctx.GetValue(r.Context(), "db"); !exists {
		InternalError(w, r, "Database connection not available")
		return
	}

	db, exists := reqctx.GetValue(r.Context(), "db")
	if !exists {
		InternalError(w, r, "Database connection not available")
		return
	}
	store, ok := db.(*database.Store)
	if !ok || store == nil {
		InternalError(w, r, "Database connection not available")
		return
	}
	settingsModel := &model.SettingsModel{Store: store}

	// Validate driver value
	if driver, ok := settings["database.driver"].(string); ok {
		validDrivers := []string{"file", "sqlite", "postgres", "mysql", "mariadb", "mssql", "mongodb"}
		isValid := false
		for _, valid := range validDrivers {
			if driver == valid {
				isValid = true
				break
			}
		}
		if !isValid {
			BadRequest(w, r, "Invalid database driver")
			return
		}

		// Validate port if provided
		if port, ok := settings["database.port"]; ok {
			var portNum int
			switch v := port.(type) {
			case float64:
				portNum = int(v)
			case string:
				if _, err := fmt.Sscanf(v, "%d", &portNum); err != nil {
					BadRequest(w, r, "Port must be a number")
					return
				}
			}
			if portNum < 1 || portNum > 65535 {
				BadRequest(w, r, "Port must be between 1 and 65535")
				return
			}
		}

		// For remote databases, validate required fields
		if driver != "file" && driver != "sqlite" {
			requiredFields := []string{"database.host", "database.port", "database.name"}
			for _, field := range requiredFields {
				if val, ok := settings[field]; !ok || val == "" {
					BadRequest(w, r, fmt.Sprintf("Field %s is required for remote databases", field))
					return
				}
			}
		}
	}

	// Save each setting to database
	for key, value := range settings {
		var err error
		switch v := value.(type) {
		case string:
			err = settingsModel.SetString(key, v)
		case float64:
			err = settingsModel.SetInt(key, int(v))
		case bool:
			err = settingsModel.SetBool(key, v)
		default:
			err = settingsModel.SetJSON(key, v)
		}

		if err != nil {
			InternalError(w, r, fmt.Sprintf("Failed to save setting %s: %v", key, err))
			return
		}
	}

	RespondSuccess(w, r, "Database settings saved successfully. Restart the server for changes to take effect.")
}

// TestDatabaseConfigConnection tests a database configuration without saving it
func TestDatabaseConfigConnection(w http.ResponseWriter, r *http.Request) {
	var config struct {
		Driver   string `json:"driver"`
		Host     string `json:"host"`
		Port     int    `json:"port"`
		Name     string `json:"name"`
		Username string `json:"username"`
		Password string `json:"password"`
		SSLMode  string `json:"sslmode"`
	}

	if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
		BadRequest(w, r, "Invalid request data")
		return
	}

	// For file and sqlite, just return success
	if config.Driver == "file" || config.Driver == "sqlite" {
		RespondSuccess(w, r, "Local database configuration is valid", map[string]interface{}{
			"status": "valid",
		})
		return
	}

	if config.Host == "" {
		BadRequest(w, r, "Host is required for remote databases")
		return
	}

	if config.Port < 1 || config.Port > 65535 {
		BadRequest(w, r, "Port must be between 1 and 65535")
		return
	}

	if config.Name == "" {
		BadRequest(w, r, "Database name is required")
		return
	}

	RespondSuccess(w, r, "Database configuration validated successfully", map[string]interface{}{
		"status": "validated",
	})
}
