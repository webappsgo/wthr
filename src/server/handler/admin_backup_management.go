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
	"github.com/webappsgo/wthr/src/util"
)

type backupSetting struct {
	configKey    string
	defaultValue interface{}
}

var backupSettings = map[string]backupSetting{
	"backup.enabled":                  {"server.scheduler.tasks.backup_daily.enabled", true},
	"backup.hourly_enabled":           {"server.scheduler.tasks.backup_hourly.enabled", false},
	"backup.schedule":                 {"server.scheduler.tasks.backup_daily.schedule", "0 2 * * *"},
	"backup.retention.max_backups":    {"server.backup.retention.max_backups", 1},
	"backup.retention.keep_weekly":    {"server.backup.retention.keep_weekly", 0},
	"backup.retention.keep_monthly":   {"server.backup.retention.keep_monthly", 0},
	"backup.retention.keep_yearly":    {"server.backup.retention.keep_yearly", 0},
	"backup.retention.max_total_size": {"server.backup.retention.max_total_size", "10%"},
	"import.max_archive_size":         {"server.backup.import.max_archive_size", "1G"},
	"import.max_expanded_size":        {"server.backup.import.max_expanded_size", "4G"},
	"import.max_files":                {"server.backup.import.max_files", 10000},
	"import.max_file_size":            {"server.backup.import.max_file_size", "512M"},
	"import.max_ratio":                {"server.backup.import.max_ratio", 100},
}

// GetBackupSettings returns backup settings without exposing the encryption secret.
func GetBackupSettings(w http.ResponseWriter, r *http.Request) {
	values := map[string]interface{}{}
	for name, setting := range backupSettings {
		value, found, err := config.ReadSetting(setting.configKey)
		if err != nil {
			InternalError(w, r, "Failed to read backup settings")
			return
		}
		if !found {
			value = setting.defaultValue
		}
		values[name] = value
	}
	secretValue, secretExists, secretErr := config.ReadSecretValue("server.backup.encryption_password")
	if secretErr != nil {
		InternalError(w, r, "Failed to read backup encryption status")
		return
	}
	password, isString := secretValue.(string)
	values["backup.encryption.enabled"] = secretExists && isString && strings.TrimSpace(password) != ""
	RespondNegotiatedData(w, r, http.StatusOK, map[string]interface{}{"ok": true, "data": map[string]interface{}{"settings": nestBackupSettings(values)}})
}

// PatchBackupSettings validates all supplied values before persisting any of them.
func PatchBackupSettings(w http.ResponseWriter, r *http.Request) {
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	var payload map[string]interface{}
	if err := decoder.Decode(&payload); err != nil || payload == nil {
		BadRequest(w, r, "Invalid request data")
		return
	}
	flat := make(map[string]interface{})
	if err := flattenBackupSettings(payload, "", flat); err != nil {
		BadRequest(w, r, err.Error())
		return
	}
	for name, value := range flat {
		if name == "backup.encryption.enabled" {
			BadRequest(w, r, "backup.encryption.enabled is read-only")
			return
		}
		if _, ok := backupSettings[name]; !ok {
			BadRequest(w, r, "Unknown backup setting: "+name)
			return
		}
		if err := validateBackupSetting(name, value); err != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, err.Error())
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
			InternalError(w, r, "Failed to read backup settings")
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
			InternalError(w, r, "Failed to save backup settings")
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

func flattenBackupSettings(values map[string]interface{}, prefix string, result map[string]interface{}) error {
	for key, value := range values {
		name := key
		if prefix != "" {
			name = prefix + "." + key
		}
		if nested, ok := value.(map[string]interface{}); ok {
			if len(nested) == 0 {
				return fmt.Errorf("empty settings object: %s", name)
			}
			if err := flattenBackupSettings(nested, name, result); err != nil {
				return err
			}
			continue
		}
		result[name] = value
	}
	return nil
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

func nestBackupSettings(values map[string]interface{}) map[string]interface{} {
	result := map[string]interface{}{"backup": map[string]interface{}{}, "import": map[string]interface{}{}}
	for key, value := range values {
		parts := strings.Split(key, ".")
		current := result
		for _, part := range parts[:len(parts)-1] {
			child, ok := current[part].(map[string]interface{})
			if !ok {
				child = map[string]interface{}{}
				current[part] = child
			}
			current = child
		}
		current[parts[len(parts)-1]] = value
	}
	return result
}

// GetBackupDetails returns safe metadata for an archive identified by filename.
func GetBackupDetails(w http.ResponseWriter, r *http.Request) {
	path, err := resolveBackupFile(backupRequestID(r))
	if err != nil {
		BadRequest(w, r, err.Error())
		return
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		NotFound(w, r, "Backup file not found")
		return
	}
	if err != nil {
		InternalError(w, r, "Failed to inspect backup")
		return
	}
	RespondNegotiatedData(w, r, http.StatusOK, map[string]interface{}{"ok": true, "data": map[string]interface{}{"backup": map[string]interface{}{
		"id": filepath.Base(path), "filename": filepath.Base(path), "size": info.Size(),
		"created": info.ModTime(), "encrypted": strings.HasSuffix(path, ".enc"),
	}}})
}

// TestBackup verifies the selected archive(s) without restoring into live data.
func TestBackup(w http.ResponseWriter, r *http.Request) {
	var request struct {
		BackupFile string `json:"backup_file"`
		Password   string `json:"password"`
	}
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&request); err != nil && !errors.Is(err, io.EOF) {
		BadRequest(w, r, "Invalid request data")
		return
	}
	var extra interface{}
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		BadRequest(w, r, "Invalid request data")
		return
	}
	files := []string{}
	if request.BackupFile != "" {
		path, err := resolveBackupFile(request.BackupFile)
		if err != nil {
			BadRequest(w, r, err.Error())
			return
		}
		files = append(files, path)
	} else {
		files = defaultBackupTestSet()
	}
	if len(files) == 0 {
		NotFound(w, r, "No backup archives are available to test")
		return
	}
	configDir, dataDir := adminBackupRoots()
	service := backup.New(configDir, dataDir)
	settings, err := adminSettingsModel(r)
	if err != nil {
		InternalError(w, r, "Backup settings are unavailable")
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
	results := make([]map[string]interface{}, 0, len(files))
	passed := true
	for _, path := range files {
		err := service.VerifyWithLimits(path, request.Password, limits)
		item := map[string]interface{}{"backup_file": filepath.Base(path), "ok": err == nil}
		if err != nil {
			item["error"] = "Backup verification failed"
			passed = false
			writeBackupAudit(r, "backup.verification_failed", filepath.Base(path), []byte(`{"check":"archive_integrity"}`), "failure")
		}
		results = append(results, item)
	}
	status := http.StatusOK
	if !passed {
		status = http.StatusUnprocessableEntity
	}
	RespondNegotiatedData(w, r, status, map[string]interface{}{"ok": passed, "data": map[string]interface{}{"results": results}})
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
		BadRequest(w, r, err.Error())
		return
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		NotFound(w, r, "Backup file not found")
		return
	} else if err != nil {
		InternalError(w, r, "Failed to inspect backup")
		return
	}
	dependents, err := backupDependents(name)
	if err != nil {
		InternalError(w, r, "Failed to inspect backup dependencies")
		return
	}
	if len(dependents) > 0 {
		logBackupDeleteRejected(r, name, dependents)
		RespondError(w, r, http.StatusConflict, "BACKUP_BASE_IN_USE", "Backup is required by retained incrementals")
		return
	}
	if err := os.Remove(path); err != nil {
		InternalError(w, r, "Failed to delete backup")
		return
	}
	logBackupDeleted(r, name)
	RespondSuccess(w, r, "Backup deleted successfully")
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
