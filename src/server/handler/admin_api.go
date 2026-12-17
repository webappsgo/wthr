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
	"github.com/webappsgo/wthr/src/scheduler"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// BackupFile represents a backup file information
type BackupFile = serverroute.BackupFileData

// SaveWebSettings handles saving web configuration settings
func SaveWebSettings(w http.ResponseWriter, r *http.Request) {
	var settings map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
		BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
		return
	}

	// Get database from context
	if _, exists := reqctx.GetValue(r.Context(), "db"); !exists {
		InternalError(w, r, Translate(r, "errors.admin.database.connection_unavailable"))
		return
	}

	// Persist each value through the canonical configuration writer so it is
	// written to the file that currently supplies the setting.
	for key, value := range settings {
		if err := config.WriteSetting(key, value); err != nil {
			InternalErrorCause(w, r, "save web setting", err)
			return
		}
	}

	RespondSuccess(w, r, "Web settings saved successfully")
}

// SaveSecuritySettings handles saving security configuration
func SaveSecuritySettings(w http.ResponseWriter, r *http.Request) {
	var settings map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
		BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
		return
	}

	// Get database from context
	if _, exists := reqctx.GetValue(r.Context(), "db"); !exists {
		InternalError(w, r, Translate(r, "errors.admin.database.connection_unavailable"))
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
			InternalErrorCause(w, r, "save security setting", err)
			return
		}
	}

	RespondSuccess(w, r, "Security settings saved successfully")
}

// OptimizeDatabase optimizes the database
func OptimizeDatabase(w http.ResponseWriter, r *http.Request) {
	db, exists := reqctx.GetValue(r.Context(), "db")
	if !exists {
		InternalError(w, r, Translate(r, "errors.admin.database.connection_unavailable"))
		return
	}

	store, ok := db.(*database.Store)
	if !ok || store == nil {
		InternalError(w, r, Translate(r, "errors.admin.database.connection_unavailable"))
		return
	}

	// Run ANALYZE to update statistics
	if _, err := database.ExecContext(context.Background(), store, database.TimeoutBulk, "ANALYZE"); err != nil {
		InternalErrorCause(w, r, "analyze database", err)
		return
	}

	RespondSuccessData(w, r, serverroute.AdminDatabaseOptimizeResponse{
		Message: "Database optimized successfully", Operation: "ANALYZE completed",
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
		InternalErrorCause(w, r, "clear cache", err)
		return
	}

	RespondSuccess(w, r, "Cache cleared successfully")
}

// VacuumDatabase performs database vacuum operation
func VacuumDatabase(w http.ResponseWriter, r *http.Request) {
	db, exists := reqctx.GetValue(r.Context(), "db")
	if !exists {
		InternalError(w, r, Translate(r, "errors.admin.database.connection_unavailable"))
		return
	}

	store, ok := db.(*database.Store)
	if !ok || store == nil {
		InternalError(w, r, Translate(r, "errors.admin.database.connection_unavailable"))
		return
	}
	if !store.IsSQLite() {
		RespondError(w, r, http.StatusConflict, "UNSUPPORTED_OPERATION", Translate(r, "errors.admin.database_vacuum_sqlite_only"))
		return
	}
	trigger, exists := reqctx.GetValue(r.Context(), "maintenance_scheduler")
	maintenanceScheduler, ok := trigger.(interface{ TriggerTask(string) error })
	if !exists || !ok || maintenanceScheduler == nil {
		RespondError(w, r, http.StatusServiceUnavailable, ErrServiceUnavail, Translate(r, "errors.admin.database_maintenance_unavailable"))
		return
	}
	if err := maintenanceScheduler.TriggerTask("database_vacuum"); err != nil {
		log.Printf("WARNING: Could not schedule database vacuum: %v", err)
		RespondError(w, r, http.StatusServiceUnavailable, ErrServiceUnavail, Translate(r, "errors.admin.database.maintenance_schedule_failed"))
		return
	}
	RespondNegotiatedData(w, r, http.StatusAccepted, APIResponse{
		OK: true, Data: serverroute.AdminDatabaseVacuumResponse{Status: "accepted", Task: "database_vacuum"},
	})
}

// backupArchiveSuffixes are the only two archive shapes src/backup produces
// (AI.md requirements): a gzipped tarball, or that same tarball encrypted with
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
// resolver (AI.md requirements GetBackupDir) the CLI, the scheduler retention sweep and the backup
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
// outside the backup directory (AI.md requirements path security).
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

	request := serverroute.BackupCreateRequest{}
	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil {
			renderBackupFormRefusal(w, r, http.StatusBadRequest)
			return
		}
		request.Password = r.PostFormValue("password")
		request.IncludeSSL = r.PostFormValue("include_ssl") == "true"
		request.IncludeData = r.PostFormValue("include_data") == "true"
	} else if r.Body != nil {
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil && !errors.Is(err, io.EOF) {
			BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
			return
		}
		var extra interface{}
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
			return
		}
	}
	passwordConfigured, err := backupEncryptionPasswordConfigured()
	if err != nil {
		if wantsFormSubmission(r) {
			renderBackupFormRefusal(w, r, http.StatusInternalServerError)
			return
		}
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	if passwordConfigured && strings.TrimSpace(request.Password) == "" {
		if wantsFormSubmission(r) {
			renderBackupFormRefusal(w, r, http.StatusUnprocessableEntity)
			return
		}
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.admin.backup.encryption_password_required"), map[string]interface{}{"field": "password"})
		return
	}

	// Manual admin-triggered backups honor the same tiered retention policy
	// (AI.md requirements) as the scheduled daily backup - falls back to
	// backup.DefaultRetention() if the settings model can't be resolved.
	retention := backup.DefaultRetention()
	if settings, err := adminSettingsModel(r); err == nil {
		retention = backupRetentionFromSettings(settings)
	}

	svc := backup.New(configDir, dataDir)
	backupPath, deleted, err := svc.CreateBackupArchive(backup.BackupOptions{
		ConfigDir:   configDir,
		DataDir:     dataDir,
		Password:    request.Password,
		IncludeSSL:  request.IncludeSSL,
		IncludeData: request.IncludeData,
		CreatedBy:   AdminUsername(r),
		AppVersion:  Version,
		Retention:   &retention,
	})
	if err != nil {
		if errors.Is(err, backup.ErrComplianceEncryptionRequired) {
			if wantsFormSubmission(r) {
				renderBackupFormRefusalWithKey(w, r, http.StatusConflict, "admin.backup.compliance_required")
				return
			}
			RespondError(w, r, http.StatusConflict, "COMPLIANCE_ENCRYPTION_REQUIRED", Translate(r, "admin.backup.compliance_required"))
			return
		}
		if wantsFormSubmission(r) {
			renderBackupFormRefusal(w, r, http.StatusInternalServerError)
			return
		}
		InternalErrorCause(w, r, "create backup archive", err)
		return
	}

	logBackupRetentionAudit(r, backupPath, deleted)

	info, err := os.Stat(backupPath)
	if err != nil {
		if wantsFormSubmission(r) {
			renderBackupFormRefusal(w, r, http.StatusInternalServerError)
			return
		}
		InternalErrorCause(w, r, "inspect created backup archive", err)
		return
	}

	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/backup"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}
	filename := filepath.Base(backupPath)
	RespondSuccessData(w, r, serverroute.BackupCreateResponse{
		Filename: filename, Size: info.Size(), Created: info.ModTime(),
		Encrypted: strings.HasSuffix(backupPath, ".enc"), Message: "Backup created successfully",
	})
}

// RestoreBackup restores from a backup file. The archive is either uploaded in
// the "backup" multipart field or named by the "filename" field, in which case
// it is taken from the backup directory.
func RestoreBackup(w http.ResponseWriter, r *http.Request) {
	configDir, dataDir := adminBackupRoots()
	request := serverroute.BackupRestoreRequest{}
	apiRequest := !wantsFormSubmission(r)
	if apiRequest {
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
			return
		}
		var extra interface{}
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
			return
		}
	} else {
		if err := r.ParseMultipartForm(32 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
			return
		}
		request.BackupFile = r.PostFormValue("backup_file")
		request.Password = r.PostFormValue("password")
		request.ScheduledBackupPassword = r.PostFormValue("scheduled_backup_password")
		request.Confirm = r.PostFormValue("confirm")
	}
	if request.Confirm != "RESTORE" {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.admin.backup.restore_confirmation_required"), map[string]interface{}{"field": "confirm"})
		return
	}
	password := request.Password

	backupPath := ""
	var err error
	if name := request.BackupFile; name != "" {
		resolved, err := resolveBackupFile(name)
		if err != nil {
			BadRequest(w, r, Translate(r, "errors.invalid_request"))
			return
		}
		if _, statErr := os.Stat(resolved); statErr != nil {
			NotFound(w, r, Translate(r, "errors.admin.backup.archive_not_found"))
			return
		}
		backupPath = resolved
	} else {
		file, header, err := r.FormFile("backup_file")
		if err != nil && !apiRequest {
			file, header, err = r.FormFile("backup")
		}
		if err != nil {
			BadRequest(w, r, Translate(r, "errors.invalid_request"))
			return
		}
		defer func() { _ = file.Close() }()

		if !isBackupArchiveName(filepath.Base(header.Filename)) {
			BadRequest(w, r, Translate(r, "errors.invalid_request"))
			return
		}

		// The upload is staged under the backup directory rather than the
		// system temp dir so a restore never crosses a filesystem boundary and
		// never leaves an archive outside the app's own tree.
		if err := os.MkdirAll(adminBackupDir(), 0o700); err != nil {
			InternalErrorCause(w, r, "access backups directory", err)
			return
		}
		suffix := ".tar.gz"
		if strings.HasSuffix(header.Filename, ".enc") {
			suffix = ".tar.gz.enc"
		}
		staged, err := os.CreateTemp(adminBackupDir(), "upload-*"+suffix)
		if err != nil {
			InternalErrorCause(w, r, "stage uploaded backup", err)
			return
		}
		stagedPath := staged.Name()
		// The staged copy is transient input to the restore, not a backup the
		// operator asked to keep, so it is removed on every exit path.
		defer func() { _ = os.Remove(stagedPath) }()
		settings, settingsErr := adminSettingsModel(r)
		if settingsErr != nil {
			_ = staged.Close()
			InternalErrorCause(w, r, "load backup settings", settingsErr)
			return
		}
		limit := backupSizeSetting(settings, "server.restore.max_archive_size", "20G", 20<<30)
		written, err := io.Copy(staged, io.LimitReader(file, limit+1))
		if err != nil {
			_ = staged.Close()
			InternalErrorCause(w, r, "store uploaded backup", err)
			return
		}
		if written > limit {
			_ = staged.Close()
			BadRequest(w, r, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "backup_file"})
			return
		}
		if err := staged.Close(); err != nil {
			InternalErrorCause(w, r, "store uploaded backup", err)
			return
		}
		backupPath = stagedPath
	}
	encryptedArchive := strings.HasSuffix(backupPath, ".enc")
	var sealedScheduledPassword string
	if encryptedArchive {
		if strings.TrimSpace(password) == "" {
			RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.admin.backup.encryption_password_required"), map[string]interface{}{"field": "password"})
			return
		}
		if strings.TrimSpace(request.ScheduledBackupPassword) == "" {
			RespondError(w, r, http.StatusBadRequest, "SCHEDULED_BACKUP_PASSWORD_REQUIRED", Translate(r, "errors.admin.backup.encryption_password_required"), map[string]interface{}{"field": "scheduled_backup_password"})
			return
		}
		cfg := config.GetGlobalConfig()
		if cfg == nil || cfg.Server.Security.EncryptionKey == "" {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
			return
		}
		sealedScheduledPassword, err = util.EncryptAtRest(cfg.Server.Security.EncryptionKey, request.ScheduledBackupPassword)
		if err != nil {
			InternalErrorCause(w, r, "prepare scheduled backup encryption", err)
			return
		}
	}

	svc := backup.New(configDir, dataDir)
	settings, settingsErr := adminSettingsModel(r)
	if settingsErr != nil {
		InternalErrorCause(w, r, "load backup settings", settingsErr)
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
		InternalErrorCause(w, r, "restore backup archive", err)
		return
	}
	if encryptedArchive {
		if err := config.WriteBackupEncryptionPassword(sealedScheduledPassword); err != nil {
			InternalErrorCause(w, r, "save scheduled backup encryption password", err)
			return
		}
		cfg := config.GetGlobalConfig()
		if cfg == nil {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
			return
		}
		cfg.Server.Maintenance.Backup.Encryption.Enabled = true
		if err := config.SaveConfig(cfg); err != nil {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
			return
		}
	}
	RespondSuccessData(w, r, serverroute.BackupRestoreResponse{
		Filename: filepath.Base(backupPath),
		Message:  "Backup restored successfully. Restart the server to load the restored configuration.",
	})
}

// ListBackups lists all available backup files
func ListBackups(w http.ResponseWriter, r *http.Request) {
	backups, err := readBackupFiles()
	if err != nil {
		InternalErrorCause(w, r, "read backups directory", err)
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
		InternalErrorCause(w, r, "read backups directory", err)
		return
	}

	var totalSize int64
	for _, item := range backups {
		totalSize += item.Size
	}

	stats := serverroute.BackupStatsResponse{
		Count: len(backups), TotalSize: totalSize, Directory: adminBackupDir(),
	}
	if len(backups) > 0 {
		created := backups[0].Created
		stats.LastBackup = &created
		stats.LastFilename = backups[0].Filename
	}
	if nextRun := nextScheduledBackup(); nextRun != "" {
		stats.NextBackup = nextRun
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
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}

	if _, err := os.Stat(backupPath); err != nil {
		NotFound(w, r, Translate(r, "errors.admin.backup.archive_not_found"))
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
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}

	if _, err := os.Stat(backupPath); err != nil {
		NotFound(w, r, Translate(r, "errors.admin.backup.archive_not_found"))
		return
	}

	if err := os.Remove(backupPath); err != nil {
		InternalErrorCause(w, r, "delete backup archive", err)
		return
	}

	RespondSuccessData(w, r, serverroute.BackupDeleteResponse{Message: "Backup deleted successfully"})
}

// backupRetentionFromSettings resolves the tiered retention config from the
// DB-backed settings keys per AI.md requirements. If the tiered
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

// backupLegacyRetentionDefault is AI.md requirements's max_backups default (1),
// used both as the tiered-key default and as the fallback default for the
// legacy day-count key when neither has ever been saved.
const backupLegacyRetentionDefault = 1

// GetBackupSchedule returns the stored automated-backup settings.
func GetBackupSchedule(w http.ResponseWriter, r *http.Request) {
	var values serverroute.BackupScheduleValues
	for _, item := range []struct {
		key          string
		target       interface{}
		defaultValue interface{}
	}{
		{"scheduler.backup_daily.enabled", &values.Enabled, true},
		{"scheduler.backup_hourly.enabled", &values.HourlyEnabled, false},
		{"scheduler.backup_daily.schedule", &values.Schedule, "0 2 * * *"},
	} {
		value, found, err := config.ReadSetting(item.key)
		if err != nil {
			InternalErrorCause(w, r, "load backup schedule settings", err)
			return
		}
		if !found {
			value = item.defaultValue
		}
		switch target := item.target.(type) {
		case *bool:
			if typed, ok := value.(bool); ok {
				*target = typed
			}
		case *string:
			if typed, ok := value.(string); ok {
				*target = typed
			}
		}
	}
	RespondData(w, r, serverroute.BackupScheduleResponse{Backup: values})
}

// SaveBackupSchedule persists the automated-backup settings the scheduler reads
// on its next run.
func SaveBackupSchedule(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var payload serverroute.BackupScheduleRequest
	if err := decoder.Decode(&payload); err != nil || payload.Backup == nil {
		BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
		return
	}
	var extra interface{}
	if err := decoder.Decode(&extra); err != io.EOF {
		BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
		return
	}
	values := payload.Backup
	updates := []struct {
		key     string
		value   interface{}
		present bool
	}{
		{"scheduler.backup_daily.enabled", values.Enabled, values.Enabled != nil},
		{"scheduler.backup_hourly.enabled", values.HourlyEnabled, values.HourlyEnabled != nil},
		{"scheduler.backup_daily.schedule", values.Schedule, values.Schedule != nil},
	}
	changed := false
	for _, update := range updates {
		if !update.present {
			continue
		}
		changed = true
		if update.key == "scheduler.backup_daily.schedule" {
			schedule, ok := update.value.(*string)
			if !ok || !scheduler.ValidSchedule(*schedule) || strings.HasPrefix(strings.TrimSpace(*schedule), "@") {
				RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "schedule"})
				return
			}
			update.value = *schedule
		} else {
			value, ok := update.value.(*bool)
			if !ok {
				BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
				return
			}
			update.value = *value
		}
		if err := config.WriteSetting(update.key, update.value); err != nil {
			InternalErrorCause(w, r, "save backup schedule settings", err)
			return
		}
	}
	if !changed {
		BadRequest(w, r, Translate(r, "errors.common.no_settings_to_update"))
		return
	}
	if value, ok := reqctx.GetValue(r.Context(), "scheduler"); ok {
		if taskScheduler, ok := value.(*scheduler.Scheduler); ok && taskScheduler != nil {
			if cfg := config.GetGlobalConfig(); cfg != nil {
				taskScheduler.Configure(cfg.Server.Scheduler)
			}
		}
	}
	GetBackupSchedule(w, r)
}

// adminSettingsModel resolves the settings model from the request-scoped
// database handle the admin API middleware installs.
// logBackupRetentionAudit records AI.md requirements's "backup.retention_cleanup"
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

// SaveDatabaseSettings saves a replacement database configuration for the next start.
func SaveDatabaseSettings(w http.ResponseWriter, r *http.Request) {
	var request serverroute.AdminDatabaseSettingsRequest
	if err := decodeDatabaseSettingsRequest(w, r, &request); err != nil {
		return
	}
	normalizedURL, normalizedToken, err := normalizeLibSQLDatabaseURL(request.Driver, request.URL, request.Token)
	if err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "url"})
		return
	}
	request.URL, request.Token = normalizedURL, normalizedToken
	if field := validateDatabaseSettings(request); field != "" {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": field})
		return
	}
	if _, ok := reqctx.GetValue(r.Context(), "db"); !ok {
		InternalError(w, r, Translate(r, "errors.admin.database.connection_unavailable"))
		return
	}
	values := map[string]interface{}{
		"db.driver": request.Driver,
		"db.host":   strings.TrimSpace(request.Host), "db.port": request.Port,
		"db.name": strings.TrimSpace(request.Name), "db.username": strings.TrimSpace(request.Username),
		"db.sslmode": request.SSLMode,
	}
	if err := writeDatabaseURLSetting(request.URL); err != nil {
		InternalErrorCause(w, r, "save database URL", err)
		return
	}
	for key, value := range values {
		if err := config.WriteSetting(key, value); err != nil {
			InternalErrorCause(w, r, "save database setting", err)
			return
		}
	}
	if err := writeDatabaseSecret("db.password", request.Password); err != nil {
		InternalErrorCause(w, r, "save database password", err)
		return
	}
	if err := writeDatabaseSecret("db.token", request.Token); err != nil {
		InternalErrorCause(w, r, "save database token", err)
		return
	}
	if audit, exists := reqctx.GetValue(r.Context(), "auditLogger"); exists {
		if logger, ok := audit.(*service.AuditLogger); ok && logger != nil {
			keys := []string{"db.driver", "db.url", "db.host", "db.port", "db.name", "db.username", "db.sslmode"}
			if secretNeedsWrite(request.Password) {
				keys = append(keys, "db.password")
			}
			if secretNeedsWrite(request.Token) {
				keys = append(keys, "db.token")
			}
			_ = logger.LogSuccess("config.updated", "configuration", "admin", fmt.Sprint(AdminID(r)), util.TrustedGetClientIP(r), map[string]interface{}{"keys": keys})
		}
	}
	RespondSuccessData(w, r, serverroute.AdminDatabaseSettingsResponse{Saved: true, RestartRequired: true, Driver: request.Driver})
}

// TestDatabaseSettings tests a submitted database connection without saving it.
func TestDatabaseSettings(w http.ResponseWriter, r *http.Request) {
	var request serverroute.AdminDatabaseConnectionTestRequest
	if err := decodeDatabaseSettingsRequest(w, r, &request); err != nil {
		return
	}
	normalizedURL, normalizedToken, err := normalizeLibSQLDatabaseURL(request.Driver, request.URL, request.Token)
	if err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "url"})
		return
	}
	request.URL, request.Token = normalizedURL, normalizedToken
	settings := serverroute.AdminDatabaseSettingsRequest(request)
	if field := validateDatabaseSettings(settings); field != "" {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": field})
		return
	}
	password, _, err := resolveDatabaseSecret("db.password", request.Password)
	if err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "password"})
		return
	}
	token, _, err := resolveDatabaseSecret("db.token", request.Token)
	if err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "token"})
		return
	}
	if request.Driver == "sqlite" && strings.TrimSpace(request.URL) == "" {
		store := database.GetServerStore()
		if store == nil {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), nil)
			return
		}
		if err := store.Probe(r.Context()); err != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), nil)
			return
		}
		RespondSuccessData(w, r, serverroute.AdminDatabaseConnectionTestResponse{OK: true})
		return
	}
	port := request.Port
	remote, err := database.OpenConfiguredServerWithToken(request.Driver, strings.TrimSpace(request.URL), strings.TrimSpace(request.Host), port, strings.TrimSpace(request.Name), strings.TrimSpace(request.Username), password, token, request.SSLMode)
	if err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := remote.PingContext(ctx); err != nil {
		_ = remote.Close()
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), nil)
		return
	}
	if err := remote.Close(); err != nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	RespondSuccessData(w, r, serverroute.AdminDatabaseConnectionTestResponse{OK: true})
}

func decodeDatabaseSettingsRequest(w http.ResponseWriter, r *http.Request, target interface{}) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		var typeError *json.UnmarshalTypeError
		var syntaxError *json.SyntaxError
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			RespondError(w, r, http.StatusRequestEntityTooLarge, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), nil)
			return err
		}
		if errors.As(err, &typeError) {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": typeError.Field})
			return err
		}
		if strings.Contains(err.Error(), "json: unknown field ") {
			field := strings.Trim(strings.TrimPrefix(err.Error(), "json: unknown field "), "\"")
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": field})
			return err
		}
		if !errors.As(err, &syntaxError) && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), nil)
			return err
		}
		BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
		return err
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
		return fmt.Errorf("trailing JSON")
	}
	return nil
}

func validateDatabaseSettings(request serverroute.AdminDatabaseSettingsRequest) string {
	switch request.Driver {
	case "sqlite", "libsql", "postgres", "mysql", "mssql":
	default:
		return "driver"
	}
	if request.Port < 0 || request.Port > 65535 {
		return "port"
	}
	if request.SSLMode != "" && request.SSLMode != "disable" && request.SSLMode != "prefer" && request.SSLMode != "require" && request.SSLMode != "verify-ca" && request.SSLMode != "verify-full" {
		return "ssl_mode"
	}
	if strings.TrimSpace(request.URL) != "" {
		if request.Driver == "sqlite" {
			if _, err := database.ResolveSQLiteDatabaseURL(request.URL); err != nil {
				return "url"
			}
		} else {
			parsed, err := database.ParseConnectionString(request.URL)
			if err != nil || parsed.Type != request.Driver {
				return "url"
			}
		}
	}
	if request.Driver == "libsql" {
		if strings.TrimSpace(request.URL) == "" {
			return "url"
		}
	} else if request.Driver != "sqlite" && strings.TrimSpace(request.URL) == "" && (strings.TrimSpace(request.Host) == "" || strings.TrimSpace(request.Name) == "") {
		return "host"
	}
	return ""
}

func writeDatabaseSecret(key string, raw json.RawMessage) error {
	value, present, err := parseDatabaseSecret(raw)
	if err != nil || !present {
		return err
	}
	if value == nil {
		return config.DeleteSecret(key)
	}
	if *value == "" {
		return nil
	}
	return config.WriteSecret(key, *value)
}

func secretNeedsWrite(raw json.RawMessage) bool {
	value, present, err := parseDatabaseSecret(raw)
	return err == nil && present && (value == nil || *value != "")
}

func resolveDatabaseSecret(key string, raw json.RawMessage) (string, bool, error) {
	value, present, err := parseDatabaseSecret(raw)
	if err != nil {
		return "", false, err
	}
	if present {
		if value == nil {
			return "", true, nil
		}
		if *value != "" {
			return *value, true, nil
		}
	}
	stored, err := config.ReadSecret(key)
	return stored, false, err
}

func parseDatabaseSecret(raw json.RawMessage) (*string, bool, error) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	if string(raw) == "null" {
		return nil, true, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, false, err
	}
	return &value, true, nil
}
