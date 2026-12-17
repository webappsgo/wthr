package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
)

// ShowBackupAdminPage renders the backup page for GETs and refused form posts.
func ShowBackupAdminPage(w http.ResponseWriter, r *http.Request) {
	renderBackupAdminPage(w, r, http.StatusOK, TakeFlash(w, r))
}

func renderBackupAdminPage(w http.ResponseWriter, r *http.Request, status int, flash *Flash) {
	backupPassword, passwordErr := config.ReadBackupEncryptionPassword()
	backupSettings := BackupSettingsForPage()
	cfg := config.GetGlobalConfig()
	complianceMode := cfg != nil && cfg.Server.Compliance.Enabled()
	if passwordErr != nil {
		status = http.StatusInternalServerError
		backupSettings["backup_settings_error"] = true
	}
	middleware.RenderHTML(w, r, status, "admin/admin_backup_enhanced.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title":                        "Backup Management - Admin",
		"page":                         "backup",
		"breadcrumb":                   "Backup",
		"flash":                        flash,
		"backup_encryption_configured": backupPassword != "",
		"backup_encryption_required":   complianceMode && backupPassword == "",
		"backup_files":                 BackupFilesForPage(),
		"settings":                     backupSettings,
		"backup_settings_error":        backupSettings["backup_settings_error"],
		"restore_in_progress":          status == http.StatusAccepted,
	}))
}

func renderBackupFormRefusal(w http.ResponseWriter, r *http.Request, status int) {
	key := "errors.invalid_request"
	switch status {
	case http.StatusForbidden:
		key = "errors.forbidden"
	case http.StatusUnprocessableEntity:
		key = "errors.validation_failed"
	case http.StatusConflict:
		key = "errors.invalid_request"
	case http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusBadGateway:
		key = "errors.common.internal_error"
	}
	renderBackupFormRefusalWithKey(w, r, status, key)
}

func renderBackupFormRefusalWithKey(w http.ResponseWriter, r *http.Request, status int, key string) {
	renderBackupAdminPage(w, r, status, &Flash{Kind: "error", Key: key})
}

// SaveBackupSettingsForm applies the same validated settings contract as PATCH.
func SaveBackupSettingsForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderBackupFormRefusal(w, r, http.StatusBadRequest)
		return
	}
	backupValues := &route.BackupSettingsPatchValues{}
	if value, err := backupFormBool(r, "backup.enabled"); err != nil {
		renderBackupFormRefusal(w, r, http.StatusUnprocessableEntity)
		return
	} else {
		backupValues.Enabled = value
	}
	if value, err := backupFormBool(r, "backup.hourly_enabled"); err != nil {
		renderBackupFormRefusal(w, r, http.StatusUnprocessableEntity)
		return
	} else {
		backupValues.HourlyEnabled = value
	}
	if values, exists := r.PostForm["backup.schedule"]; exists {
		value := strings.TrimSpace(lastFormValue(values))
		backupValues.Schedule = &value
	}
	retention := &route.BackupRetentionSettingsPatch{}
	for key, destination := range map[string]**int{
		"backup.retention.max_backups":  &retention.MaxBackups,
		"backup.retention.keep_weekly":  &retention.KeepWeekly,
		"backup.retention.keep_monthly": &retention.KeepMonthly,
		"backup.retention.keep_yearly":  &retention.KeepYearly,
	} {
		if values, exists := r.PostForm[key]; exists {
			parsed, err := strconv.Atoi(strings.TrimSpace(lastFormValue(values)))
			if err != nil {
				renderBackupFormRefusal(w, r, http.StatusUnprocessableEntity)
				return
			}
			value := parsed
			*destination = &value
		}
	}
	if values, exists := r.PostForm["backup.retention.max_total_size"]; exists {
		value := strings.TrimSpace(lastFormValue(values))
		retention.MaxTotalSize = &value
	}
	if retention.MaxBackups != nil || retention.KeepWeekly != nil || retention.KeepMonthly != nil || retention.KeepYearly != nil || retention.MaxTotalSize != nil {
		backupValues.Retention = retention
	}
	patch := route.BackupSettingsPatch{Backup: backupValues}
	body, err := json.Marshal(patch)
	if err != nil {
		renderBackupFormRefusal(w, r, http.StatusInternalServerError)
		return
	}
	request := r.Clone(r.Context())
	request.Method = http.MethodPatch
	request.Body = io.NopCloser(bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	result := httptest.NewRecorder()
	PatchBackupSettings(result, request)
	if result.Code < 200 || result.Code >= 300 {
		renderBackupFormRefusal(w, r, result.Code)
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/backup"), "flash.settings_saved", "flash.settings_save_failed", nil)
}

func backupFormBool(r *http.Request, key string) (*bool, error) {
	values, exists := r.PostForm[key]
	if !exists || len(values) == 0 {
		return nil, nil
	}
	value := strings.TrimSpace(lastFormValue(values))
	switch strings.ToLower(value) {
	case "1", "true", "on", "yes":
		parsed := true
		return &parsed, nil
	case "0", "false", "off", "no", "":
		parsed := false
		return &parsed, nil
	default:
		return nil, errors.New("invalid backup setting")
	}
}

func lastFormValue(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[len(values)-1]
}

// RestoreBackupForm adapts the existing bounded restore handler to PRG browser responses.
func RestoreBackupForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(32 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		renderBackupFormRefusal(w, r, http.StatusBadRequest)
		return
	}
	ctx := reqctx.SetValue(r.Context(), "db", database.GetServerStore())
	r = r.WithContext(ctx)
	result := httptest.NewRecorder()
	RestoreBackup(result, r)
	if result.Code < 200 || result.Code >= 300 {
		renderBackupFormRefusal(w, r, result.Code)
		return
	}
	renderBackupAdminPage(w, r, http.StatusAccepted, &Flash{Kind: "info", Key: "admin.backup.msg_restoring"})
}

// TestBackupForm adapts the verification API handler to a no-JavaScript form.
func TestBackupForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderBackupFormRefusal(w, r, http.StatusBadRequest)
		return
	}
	body, err := json.Marshal(route.BackupTestRequest{
		BackupFile: strings.TrimSpace(r.PostFormValue("backup_file")),
		Password:   r.PostFormValue("password"),
	})
	if err != nil {
		renderBackupFormRefusal(w, r, http.StatusInternalServerError)
		return
	}
	request := r.Clone(r.Context())
	request.Method = http.MethodPost
	request.Body = io.NopCloser(bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	result := httptest.NewRecorder()
	TestBackup(result, request)
	if result.Code < 200 || result.Code >= 300 {
		renderBackupFormRefusal(w, r, result.Code)
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/backup"), "flash.settings_saved", "flash.settings_save_failed", nil)
}

// DeleteBackupForm requires the typed archive name before calling the API handler.
func DeleteBackupForm(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "id")
	if r.PostFormValue("confirm") != name {
		renderBackupFormRefusal(w, r, http.StatusUnprocessableEntity)
		return
	}
	request := r.Clone(r.Context())
	request.Method = http.MethodDelete
	result := httptest.NewRecorder()
	DeleteBackupByID(result, request)
	if result.Code < 200 || result.Code >= 300 {
		var response ErrorResponse
		if json.Unmarshal(result.Body.Bytes(), &response) == nil && response.Error == "BACKUP_BASE_IN_USE" {
			renderBackupFormRefusalWithKey(w, r, result.Code, "errors.admin.backup.backup_required_by_incrementals")
			return
		}
		renderBackupFormRefusal(w, r, result.Code)
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/backup"), "flash.settings_saved", "flash.settings_save_failed", nil)
}
