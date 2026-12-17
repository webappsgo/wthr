package handler

import (
	"archive/tar"
	"compress/gzip"
	"context"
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
	"github.com/webappsgo/wthr/src/scheduler"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

type backupSetting struct {
	configKey    string
	defaultValue interface{}
}

var backupSettings = map[string]backupSetting{
	"backup.enabled":                  {"scheduler.backup_daily.enabled", true},
	"backup.hourly_enabled":           {"scheduler.backup_hourly.enabled", false},
	"backup.schedule":                 {"scheduler.backup_daily.schedule", "0 2 * * *"},
	"backup.retention.max_backups":    {"server.backup.retention.max_backups", 1},
	"backup.retention.keep_weekly":    {"server.backup.retention.keep_weekly", 0},
	"backup.retention.keep_monthly":   {"server.backup.retention.keep_monthly", 0},
	"backup.retention.keep_yearly":    {"server.backup.retention.keep_yearly", 0},
	"backup.retention.max_total_size": {"server.backup.retention.max_total_size", "10%"},
}

// GetBackupSettings returns backup settings without exposing the encryption secret.
func GetBackupSettings(w http.ResponseWriter, r *http.Request) {
	values := map[string]interface{}{}
	for name, setting := range backupSettings {
		value, found, err := config.ReadSetting(setting.configKey)
		if err != nil {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
			return
		}
		if !found {
			value = setting.defaultValue
		}
		values[name] = value
	}
	encryptionEnabled, secretErr := backupEncryptionPasswordConfigured()
	if secretErr != nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	values["backup.encryption.enabled"] = encryptionEnabled
	RespondNegotiatedData(w, r, http.StatusOK, map[string]interface{}{"ok": true, "data": route.BackupSettingsResponse{Settings: backupSettingsFromValues(values)}})
}

func backupEncryptionPasswordConfigured() (bool, error) {
	secretValue, err := config.ReadBackupEncryptionPassword()
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(secretValue) != "", nil
}

// BackupSettingsForPage returns the non-secret dotted settings for the admin form.
func BackupSettingsForPage() map[string]interface{} {
	values := make(map[string]interface{}, len(backupSettings)+1)
	var readError bool
	for name, setting := range backupSettings {
		value, found, err := config.ReadSetting(setting.configKey)
		if err != nil {
			readError = true
			continue
		}
		if !found {
			value = setting.defaultValue
		}
		values[name] = value
	}
	encryptionEnabled, secretErr := backupEncryptionPasswordConfigured()
	if secretErr != nil {
		readError = true
	} else {
		values["backup.encryption.enabled"] = encryptionEnabled
	}
	if readError {
		values["backup_settings_error"] = "Backup settings could not be read."
	}
	return values
}

func backupSettingsFromValues(values map[string]interface{}) route.BackupSettings {
	boolean := func(key string) bool {
		value, _ := values[key].(bool)
		return value
	}
	integer := func(key string) int {
		switch value := values[key].(type) {
		case int:
			return value
		case int64:
			return int(value)
		case json.Number:
			parsed, _ := value.Int64()
			return int(parsed)
		default:
			return 0
		}
	}
	stringValue := func(key string) string {
		value, _ := values[key].(string)
		return value
	}
	return route.BackupSettings{Backup: route.BackupSettingsValues{
		Enabled:       boolean("backup.enabled"),
		HourlyEnabled: boolean("backup.hourly_enabled"),
		Schedule:      stringValue("backup.schedule"),
		Retention: route.BackupRetentionSettings{
			MaxBackups:   integer("backup.retention.max_backups"),
			KeepWeekly:   integer("backup.retention.keep_weekly"),
			KeepMonthly:  integer("backup.retention.keep_monthly"),
			KeepYearly:   integer("backup.retention.keep_yearly"),
			MaxTotalSize: stringValue("backup.retention.max_total_size"),
		},
		Encryption: route.BackupEncryptionSettings{Enabled: boolean("backup.encryption.enabled")},
	}}
}

// PatchBackupSettings validates all supplied values before persisting any of them.
func PatchBackupSettings(w http.ResponseWriter, r *http.Request) {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var payload *route.BackupSettingsPatch
	if err := decoder.Decode(&payload); err != nil {
		BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
		return
	}
	if payload == nil {
		BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
		return
	}
	var extra interface{}
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
		return
	}
	flat, err := flattenBackupSettingsPatch(*payload)
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}
	for name, value := range flat {
		if name == "backup.encryption.enabled" {
			BadRequest(w, r, Translate(r, "errors.invalid_request"), map[string]interface{}{"field": "backup.encryption.enabled"})
			return
		}
		if _, ok := backupSettings[name]; !ok {
			BadRequest(w, r, Translate(r, "errors.invalid_request"))
			return
		}
		if err := validateBackupSetting(name, value); err != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": name})
			return
		}
	}
	keys := make([]string, 0, len(flat))
	for key := range flat {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	previous := make(map[string]interface{}, len(keys))
	for _, name := range keys {
		setting := backupSettings[name]
		value, found, err := config.ReadSetting(setting.configKey)
		if err != nil {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
			return
		}
		if !found {
			value = setting.defaultValue
		}
		previous[name] = value
	}
	for i, name := range keys {
		if err := config.WriteSetting(backupSettings[name].configKey, flat[name]); err != nil {
			for _, rollback := range keys[:i] {
				_ = config.WriteSetting(backupSettings[rollback].configKey, previous[rollback])
			}
			InternalErrorCause(w, r, "save backup settings", err)
			return
		}
	}
	if value, ok := reqctx.GetValue(r.Context(), "scheduler"); ok {
		if taskScheduler, ok := value.(*scheduler.Scheduler); ok && taskScheduler != nil {
			if cfg := config.GetGlobalConfig(); cfg != nil {
				taskScheduler.Configure(cfg.Server.Scheduler)
			}
		}
	}
	GetBackupSettings(w, r)
}

func flattenBackupSettingsPatch(patch route.BackupSettingsPatch) (map[string]interface{}, error) {
	flat := make(map[string]interface{})
	if patch.Backup == nil {
		return flat, nil
	}
	values := patch.Backup
	if values.Enabled != nil {
		flat["backup.enabled"] = *values.Enabled
	}
	if values.HourlyEnabled != nil {
		flat["backup.hourly_enabled"] = *values.HourlyEnabled
	}
	if values.Schedule != nil {
		flat["backup.schedule"] = *values.Schedule
	}
	if values.Retention != nil {
		retention := values.Retention
		if retention.MaxBackups != nil {
			flat["backup.retention.max_backups"] = *retention.MaxBackups
		}
		if retention.KeepWeekly != nil {
			flat["backup.retention.keep_weekly"] = *retention.KeepWeekly
		}
		if retention.KeepMonthly != nil {
			flat["backup.retention.keep_monthly"] = *retention.KeepMonthly
		}
		if retention.KeepYearly != nil {
			flat["backup.retention.keep_yearly"] = *retention.KeepYearly
		}
		if retention.MaxTotalSize != nil {
			flat["backup.retention.max_total_size"] = *retention.MaxTotalSize
		}
		if retention.MaxBackups == nil && retention.KeepWeekly == nil && retention.KeepMonthly == nil && retention.KeepYearly == nil && retention.MaxTotalSize == nil {
			return nil, fmt.Errorf("empty settings object: backup.retention")
		}
	}
	if values.Encryption != nil {
		if values.Encryption.Enabled != nil {
			flat["backup.encryption.enabled"] = *values.Encryption.Enabled
		} else {
			return nil, fmt.Errorf("empty settings object: backup.encryption")
		}
	}
	if len(flat) == 0 {
		return nil, fmt.Errorf("empty settings object: backup")
	}
	return flat, nil
}

func validateBackupSetting(name string, value interface{}) error {
	invalid := fmt.Errorf("invalid value for %s", name)
	switch name {
	case "backup.enabled", "backup.hourly_enabled":
		if _, ok := value.(bool); !ok {
			return invalid
		}
	case "backup.schedule":
		schedule, ok := value.(string)
		if !ok || !scheduler.ValidSchedule(schedule) || strings.HasPrefix(strings.TrimSpace(schedule), "@") {
			return fmt.Errorf("schedule must be a five-field cron expression")
		}
	case "backup.retention.max_backups":
		n, ok := backupSettingInt(value)
		if !ok || n < 1 || n > 365 {
			return fmt.Errorf("max_backups must be between 1 and 365")
		}
	case "backup.retention.keep_weekly":
		return validateBackupCount(value, name, 0, 52)
	case "backup.retention.keep_monthly":
		return validateBackupCount(value, name, 0, 12)
	case "backup.retention.keep_yearly":
		return validateBackupCount(value, name, 0, 10)
	case "import.max_files":
		return validateBackupCount(value, name, 1, 1000000)
	case "import.max_ratio":
		return validateBackupCount(value, name, 1, 10000)
	case "backup.retention.max_total_size":
		size, ok := value.(string)
		falsey := map[string]bool{"0": true, "none": true, "false": true, "no": true, "disable": true, "disabled": true, "off": true}
		if !ok || strings.TrimSpace(size) == "" {
			return fmt.Errorf("max_total_size must be a percent or absolute size")
		}
		if !falsey[strings.ToLower(strings.TrimSpace(size))] {
			if !ok {
				return fmt.Errorf("max_total_size must be a percent or absolute size")
			}
			if _, err := backup.ParseMaxTotalSizeBytes(size, 0); err != nil {
				return fmt.Errorf("max_total_size must be a percent or absolute size")
			}
		}
	case "import.max_archive_size", "import.max_expanded_size", "import.max_file_size":
		size, ok := value.(string)
		if !ok {
			return invalid
		}
		if bytes, err := backup.ParseMaxTotalSizeBytes(size, 0); err != nil || bytes <= 0 {
			return fmt.Errorf("%s must be a positive size", name)
		}
	default:
		return fmt.Errorf("unknown backup setting: %s", name)
	}
	return nil
}

func validateBackupCount(value interface{}, name string, min, max int) error {
	n, ok := backupSettingInt(value)
	if !ok || n < min || n > max {
		return fmt.Errorf("%s must be between %d and %d", name, min, max)
	}
	return nil
}

func backupSizeSetting(settings interface{ GetString(string, string) string }, key, fallback string, fallbackBytes int64) int64 {
	volumeBytes, _ := backup.VolumeTotalBytes(adminBackupDir())
	if volumeBytes <= 0 {
		volumeBytes = fallbackBytes
	}
	value, err := backup.ParseMaxTotalSizeBytes(settings.GetString(key, fallback), volumeBytes)
	if err != nil || value <= 0 {
		return fallbackBytes
	}
	return value
}

func backupSettingInt(value interface{}) (int, bool) {
	if parsed, ok := value.(int); ok {
		return parsed, true
	}
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	parsed, err := number.Int64()
	if err != nil || int64(int(parsed)) != parsed {
		return 0, false
	}
	return int(parsed), true
}

// GetBackupDetails returns safe metadata for an archive identified by filename.
func GetBackupDetails(w http.ResponseWriter, r *http.Request) {
	path, err := resolveBackupFile(backupRequestID(r))
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		NotFound(w, r, Translate(r, "errors.admin.backup.archive_not_found"))
		return
	}
	if err != nil {
		InternalErrorCause(w, r, "inspect backup archive", err)
		return
	}
	RespondNegotiatedData(w, r, http.StatusOK, map[string]interface{}{"ok": true, "data": route.BackupDetailsResponse{Backup: route.BackupDetails{
		ID: filepath.Base(path), Filename: filepath.Base(path), Size: info.Size(),
		Created: info.ModTime(), Encrypted: strings.HasSuffix(path, ".enc"),
	}}})
}

// TestBackup verifies the selected archive(s) without restoring into live data.
func TestBackup(w http.ResponseWriter, r *http.Request) {
	var request route.BackupTestRequest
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
	files := []string{}
	if request.BackupFile != "" {
		path, err := resolveBackupFile(request.BackupFile)
		if err != nil {
			BadRequest(w, r, Translate(r, "errors.invalid_request"))
			return
		}
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			NotFound(w, r, Translate(r, "errors.not_found"))
			return
		} else if err != nil {
			InternalErrorCause(w, r, "inspect backup archive", err)
			return
		}
		files = append(files, path)
	} else {
		files = defaultBackupTestSet()
	}
	if len(files) == 0 {
		NotFound(w, r, Translate(r, "errors.admin.backup.no_archives_to_test"))
		return
	}
	configDir, dataDir := adminBackupRoots()
	service := backup.New(configDir, dataDir)
	settings, err := adminSettingsModel(r)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	archiveLimit := backupSizeSetting(settings, "server.restore.max_archive_size", "20G", 20<<30)
	expandedLimit := backupSizeSetting(settings, "server.restore.max_expanded_size", "50G", 50<<30)
	limits := backup.RestoreLimits{
		MaxArchiveSize: archiveLimit, MaxExpandedSize: expandedLimit,
		MaxFiles:      settings.GetInt("server.restore.max_files", 1000000),
		MaxPathLength: settings.GetInt("server.restore.max_path_length", 4096),
		MaxFileSize:   expandedLimit,
	}
	results := make([]route.BackupTestResult, 0, len(files))
	passed := true
	for _, path := range files {
		err := service.VerifyWithLimits(path, request.Password, limits)
		item := route.BackupTestResult{BackupFile: filepath.Base(path), OK: err == nil}
		if err != nil {
			item.Error = Translate(r, "errors.validation_failed")
			passed = false
			writeBackupAudit(r, "backup.verification_failed", filepath.Base(path), []byte(`{"check":"archive_integrity"}`), "failure")
		}
		results = append(results, item)
	}
	status := http.StatusOK
	if !passed {
		status = http.StatusUnprocessableEntity
	}
	RespondNegotiatedData(w, r, status, map[string]interface{}{"ok": passed, "data": route.BackupTestResponse{Results: results}})
}

func defaultBackupTestSet() []string {
	files, err := readBackupFiles()
	if err != nil {
		return nil
	}
	fulls := make([]BackupFile, 0, len(files))
	for _, file := range files {
		if strings.HasPrefix(file.Filename, "wthr_backup_") {
			fulls = append(fulls, file)
		}
	}
	if len(fulls) == 0 {
		return nil
	}
	sort.Slice(fulls, func(i, j int) bool {
		leftName := strings.TrimPrefix(fulls[i].Filename, "wthr_backup_")
		rightName := strings.TrimPrefix(fulls[j].Filename, "wthr_backup_")
		if len(leftName) >= 10 && len(rightName) >= 10 {
			leftDate, leftErr := time.Parse("2006-01-02", leftName[:10])
			rightDate, rightErr := time.Parse("2006-01-02", rightName[:10])
			if leftErr == nil && rightErr == nil && !leftDate.Equal(rightDate) {
				return leftDate.After(rightDate)
			}
		}
		return fulls[i].Created.After(fulls[j].Created)
	})
	selected := map[string]bool{fulls[0].Filename: true}
	for _, file := range files {
		if strings.Contains(file.Filename, "-daily.") || strings.Contains(file.Filename, "-hourly.") {
			selected[file.Filename] = true
		}
	}
	result := make([]string, 0, len(selected))
	for name := range selected {
		path, err := resolveBackupFile(name)
		if err == nil {
			result = append(result, path)
		}
	}
	sort.Strings(result)
	return result
}

func backupRequestID(r *http.Request) string {
	if id := chi.URLParam(r, "id"); id != "" {
		return id
	}
	return chi.URLParam(r, "filename")
}

// backupDependents reports incrementals whose BKUP1 header names target as their base.
func backupDependents(target string) ([]string, error) {
	entries, err := os.ReadDir(adminBackupDir())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var dependents []string
	for _, entry := range entries {
		if entry.IsDir() || !isBackupArchiveName(entry.Name()) || entry.Name() == target || (!strings.Contains(entry.Name(), "-daily.") && !strings.Contains(entry.Name(), "-hourly.")) {
			continue
		}
		base, err := backupBaseName(filepath.Join(adminBackupDir(), entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("inspect backup dependency metadata: %w", err)
		}
		if base == target {
			dependents = append(dependents, entry.Name())
		}
	}
	sort.Strings(dependents)
	return dependents, nil
}

func backupBaseName(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	if strings.HasSuffix(path, ".enc") {
		data, err := io.ReadAll(io.LimitReader(file, 310))
		if err != nil {
			return "", err
		}
		header, err := backup.ParseEncryptedHeader(data)
		if err != nil {
			return "", err
		}
		return header.BaseBackup, nil
	}
	reader, err := gzip.NewReader(file)
	if err != nil {
		return "", err
	}
	defer func() { _ = reader.Close() }()
	tarReader := tar.NewReader(reader)
	for {
		header, nextErr := tarReader.Next()
		if errors.Is(nextErr, io.EOF) {
			return "", fmt.Errorf("incremental archive has no manifest")
		}
		if nextErr != nil {
			return "", nextErr
		}
		if header.Name == "manifest.json" {
			var manifest struct {
				BaseBackup string `json:"base_backup"`
			}
			if err := json.NewDecoder(io.LimitReader(tarReader, 1<<20)).Decode(&manifest); err != nil {
				return "", err
			}
			return manifest.BaseBackup, nil
		}
	}
}

// DeleteBackupByID checks retained incremental dependencies before removal.
func DeleteBackupByID(w http.ResponseWriter, r *http.Request) {
	name := backupRequestID(r)
	path, err := resolveBackupFile(name)
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		NotFound(w, r, Translate(r, "errors.admin.backup.archive_not_found"))
		return
	} else if err != nil {
		InternalErrorCause(w, r, "inspect backup archive", err)
		return
	}
	dependents, err := backupDependents(name)
	if err != nil {
		InternalErrorCause(w, r, "inspect backup dependencies", err)
		return
	}
	if len(dependents) > 0 {
		logBackupDeleteRejected(r, name, dependents)
		RespondError(w, r, http.StatusConflict, "BACKUP_BASE_IN_USE", Translate(r, "errors.admin.backup.backup_required_by_incrementals"), map[string]interface{}{
			"backup_id": name, "dependent_incremental_ids": dependents,
		})
		return
	}
	if err := os.Remove(path); err != nil {
		InternalErrorCause(w, r, "delete backup archive", err)
		return
	}
	logBackupDeleted(r, name)
	RespondSuccessData(w, r, route.BackupDeleteResponse{Message: "Backup deleted successfully"})
}

func logBackupDeleteRejected(r *http.Request, name string, dependents []string) {
	details, _ := json.Marshal(map[string]interface{}{"backup_id": name, "dependent_incremental_ids": dependents, "reason": "retained incremental depends on base"})
	writeBackupAudit(r, "backup.delete_rejected", name, details, "rejected")
}

func logBackupDeleted(r *http.Request, name string) {
	details, _ := json.Marshal(map[string]interface{}{"filename": name})
	writeBackupAudit(r, "backup.deleted", name, details, "success")
}

func writeBackupAudit(r *http.Request, action, name string, details []byte, status string) {
	dbValue, exists := reqctx.GetValue(r.Context(), "db")
	if !exists {
		return
	}
	db, ok := dbValue.(*database.Store)
	if !ok || db == nil {
		return
	}
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `
		INSERT INTO audit_log
			(ulid, timestamp, actor_type, actor_id, action, resource_type, resource_id, details, ip_address, user_agent, status)
		VALUES (?, ?, 'admin', ?, ?, 'backup', ?, ?, ?, ?, ?)
	`, ulid.Make().String(), dbtime.FormatSQLTimestamp(time.Now()), AdminUsername(r), action, name,
		string(details), util.TrustedGetClientIP(r), r.UserAgent(), status)
	if err != nil {
		log.Printf("audit log write failed: action=%s file=%s error=%v", action, filepath.Base(name), err)
	}
}
