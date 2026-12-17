package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/cli"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/privilege"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

var updateRestartHandler func()

// SetUpdateRestartHandler installs the server's graceful self-restart signal.
func SetUpdateRestartHandler(handler func()) { updateRestartHandler = handler }

// UpdateSettings saves the release channel and scheduled update policy.
func UpdateSettings(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderUpdateSettings(w, r, http.StatusBadRequest, "admin.updates.settings_invalid")
		return
	}
	for key := range r.PostForm {
		switch key {
		case "csrf_token", "update.branch", "update.auto_install", "update.defer_days", "update.cli_min_version", "update.agent_min_version":
		default:
			renderUpdateSettings(w, r, http.StatusBadRequest, "admin.updates.settings_invalid")
			return
		}
	}
	for _, key := range []string{"update.branch", "update.defer_days", "update.auto_install", "update.cli_min_version", "update.agent_min_version"} {
		if key == "update.auto_install" {
			continue
		}
		if len(r.PostForm[key]) != 1 {
			renderUpdateSettings(w, r, http.StatusBadRequest, "admin.updates.settings_invalid")
			return
		}
	}
	autoValues := r.PostForm["update.auto_install"]
	if len(autoValues) == 2 && autoValues[0] == "false" && autoValues[1] == "true" {
		autoValues = autoValues[1:]
	}
	if len(autoValues) != 1 || (autoValues[0] != "true" && autoValues[0] != "false") {
		renderUpdateSettings(w, r, http.StatusUnprocessableEntity, "admin.updates.settings_invalid")
		return
	}
	autoInstall := autoValues[0]
	branch := strings.ToLower(strings.TrimSpace(r.FormValue("update.branch")))
	switch branch {
	case "stable", "beta", "devel":
	default:
		renderUpdateSettings(w, r, http.StatusUnprocessableEntity, "admin.updates.settings_invalid")
		return
	}
	deferDays, err := strconv.Atoi(r.FormValue("update.defer_days"))
	if err != nil || deferDays < 0 || deferDays > 365 {
		renderUpdateSettings(w, r, http.StatusUnprocessableEntity, "admin.updates.settings_invalid")
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalErrorCause(w, r, "save admin update settings", err)
		return
	}
	updated := *cfg
	cfg = &updated
	cfg.Server.Update.Branch = branch
	cfg.Server.Update.DeferDays = deferDays
	cfg.Server.Update.AutoInstall = autoInstall == "true"
	cfg.Server.Update.CLIMinVersion = strings.TrimSpace(r.FormValue("update.cli_min_version"))
	cfg.Server.Update.AgentMinVersion = strings.TrimSpace(r.FormValue("update.agent_min_version"))
	if cfg.Server.Update.CLIMinVersion != "" && !validChannelVersion(branch, cfg.Server.Update.CLIMinVersion) ||
		cfg.Server.Update.AgentMinVersion != "" && !validChannelVersion(branch, cfg.Server.Update.AgentMinVersion) {
		renderUpdateSettings(w, r, http.StatusUnprocessableEntity, "admin.updates.settings_invalid")
		return
	}
	if err := config.SaveConfig(cfg); err != nil {
		renderUpdateSettings(w, r, http.StatusInternalServerError, "admin.updates.settings_save_failed")
		return
	}
	config.SetGlobalConfig(cfg)
	SetFlash(w, r, "success", "admin.updates.saved")
	http.Redirect(w, r, adminPagePath(r, "/updates"), http.StatusSeeOther)
}

// ShowUpdateSettings renders update configuration and the current release.
func ShowUpdateSettings(w http.ResponseWriter, r *http.Request) {
	renderUpdateSettings(w, r, http.StatusOK, "")
}

func renderUpdateSettings(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, "configuration is unavailable")
		return
	}
	availableVersion := ""
	if store := database.GetUsersStore(); store != nil {
		if err := store.QueryRowContext(r.Context(), `SELECT message FROM admin_notifications WHERE title = ? ORDER BY created_at DESC LIMIT 1`, "Update available").Scan(&availableVersion); err != nil && err != sql.ErrNoRows {
			InternalErrorCause(w, r, "load update notification", err)
			return
		}
	}
	data := map[string]interface{}{
		"title":             Translate(r, "admin.pages.updates_admin"),
		"page":              "server-updates",
		"version":           Version,
		"update_branch":     cfg.Server.Update.Branch,
		"auto_install":      cfg.Server.Update.AutoInstall,
		"defer_days":        cfg.Server.Update.DeferDays,
		"cli_min_version":   cfg.Server.Update.CLIMinVersion,
		"agent_min_version": cfg.Server.Update.AgentMinVersion,
		"available_version": availableVersion,
		"csrf_token":        reqctx.GetString(r.Context(), "csrf_token"),
		"flash":             TakeFlash(w, r),
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_updates.tmpl", AdminTemplateData(r, data))
}

// GetUpdateSettings returns the update policy and running version.
func GetUpdateSettings(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, "configuration is unavailable")
		return
	}
	staged, pending, err := pendingUpdateState()
	if err != nil {
		InternalError(w, r, "update state could not be read")
		return
	}
	var stagedVersion *string
	if version, ok := staged.(string); ok {
		stagedVersion = &version
	}
	RespondData(w, r, serverroute.AdminUpdateSettingsResponse{
		Current: Version, Channel: cfg.Server.Update.Branch, Staged: stagedVersion,
		UpdatePending: pending,
		Settings: serverroute.AdminUpdateSettingsSection{Update: serverroute.AdminUpdateSettings{
			Branch: cfg.Server.Update.Branch, AutoInstall: cfg.Server.Update.AutoInstall,
			DeferDays: cfg.Server.Update.DeferDays, CLIMinVersion: cfg.Server.Update.CLIMinVersion,
			AgentMinVersion: cfg.Server.Update.AgentMinVersion,
		}},
	})
}

func pendingUpdateState() (interface{}, bool, error) {
	staged := interface{}(nil)
	stageDir := filepath.Join(paths.GetDataDir(), "update")
	stagePath := filepath.Join(stageDir, "wthr.new")
	if info, stageErr := os.Lstat(stagePath); stageErr == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return nil, false, fmt.Errorf("staged update is not a regular file")
		}
		versionInfo, versionErr := os.Lstat(filepath.Join(stageDir, "wthr.new.version"))
		if versionErr != nil || !versionInfo.Mode().IsRegular() || versionInfo.Size() > 256 {
			return nil, false, fmt.Errorf("staged update version is unavailable")
		}
		versionFile, readErr := os.Open(filepath.Join(stageDir, "wthr.new.version"))
		if readErr != nil {
			return nil, false, readErr
		}
		versionBytes, readErr := io.ReadAll(io.LimitReader(versionFile, 257))
		_ = versionFile.Close()
		if readErr != nil {
			return nil, false, readErr
		}
		if len(versionBytes) > 256 {
			return nil, false, fmt.Errorf("staged update version is too large")
		}
		version := strings.TrimSpace(string(versionBytes))
		if version == "" {
			return nil, false, fmt.Errorf("staged update version is empty")
		}
		staged = version
	} else if !os.IsNotExist(stageErr) {
		return nil, false, stageErr
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, false, err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return nil, false, err
	}
	path := executable + ".update-pending.json"
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return staged, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16*1024 {
		return nil, false, fmt.Errorf("invalid pending update record")
	}
	pendingFile, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	data, err := io.ReadAll(io.LimitReader(pendingFile, 16*1024+1))
	_ = pendingFile.Close()
	if err != nil {
		return nil, false, err
	}
	if len(data) > 16*1024 {
		return nil, false, fmt.Errorf("pending update record is too large")
	}
	var state struct {
		AttemptedVersion string `json:"attempted_version"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, false, err
	}
	if strings.TrimSpace(state.AttemptedVersion) == "" {
		return nil, false, fmt.Errorf("pending update version is empty")
	}
	return state.AttemptedVersion, true, nil
}

// PatchUpdateSettings updates only declared update policy fields.
func PatchUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req serverroute.AdminUpdateSettingsPatchRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		BadRequest(w, r, "invalid update settings")
		return
	}
	patch := req.Update
	if patch.Branch == nil && patch.AutoInstall == nil && patch.DeferDays == nil && patch.CLIMinVersion == nil && patch.AgentMinVersion == nil {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "update settings are required")
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalError(w, r, "configuration is unavailable")
		return
	}
	updatedConfig := *cfg
	cfg = &updatedConfig
	branch := cfg.Server.Update.Branch
	if patch.Branch != nil {
		branch = strings.ToLower(strings.TrimSpace(*patch.Branch))
		if branch != "stable" && branch != "beta" && branch != "devel" {
			updateValidationError(w, r, "branch")
			return
		}
		cfg.Server.Update.Branch = branch
	}
	if patch.AutoInstall != nil {
		cfg.Server.Update.AutoInstall = *patch.AutoInstall
	}
	if patch.DeferDays != nil {
		if *patch.DeferDays < 0 || *patch.DeferDays > 365 {
			updateValidationError(w, r, "defer_days")
			return
		}
		cfg.Server.Update.DeferDays = *patch.DeferDays
	}
	if patch.CLIMinVersion != nil {
		value := strings.TrimSpace(*patch.CLIMinVersion)
		if value != "" && !validChannelVersion(branch, value) {
			updateValidationError(w, r, "cli_min_version")
			return
		}
		cfg.Server.Update.CLIMinVersion = value
	}
	if patch.AgentMinVersion != nil {
		value := strings.TrimSpace(*patch.AgentMinVersion)
		if value != "" && !validChannelVersion(branch, value) {
			updateValidationError(w, r, "agent_min_version")
			return
		}
		cfg.Server.Update.AgentMinVersion = value
	}
	if err := config.SaveConfig(cfg); err != nil {
		InternalError(w, r, "update settings could not be saved")
		return
	}
	config.SetGlobalConfig(cfg)
	auditConfigUpdated(r, "server.update")
	RespondData(w, r, serverroute.AdminUpdateSettingsPatchResponse{Settings: serverroute.AdminUpdateSettingsSection{Update: serverroute.AdminUpdateSettings{
		Branch: cfg.Server.Update.Branch, AutoInstall: cfg.Server.Update.AutoInstall,
		DeferDays: cfg.Server.Update.DeferDays, CLIMinVersion: cfg.Server.Update.CLIMinVersion,
		AgentMinVersion: cfg.Server.Update.AgentMinVersion,
	}}})
}

func validChannelVersion(branch, version string) bool {
	switch branch {
	case "stable":
		return regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`).MatchString(version)
	case "beta", "devel":
		if !regexp.MustCompile(`^[0-9]{14}-beta$`).MatchString(version) {
			return false
		}
		_, err := time.Parse("20060102150405-beta", version)
		return err == nil
	default:
		return false
	}
}

func updateValidationError(w http.ResponseWriter, r *http.Request, key string) {
	ValidationFailed(w, r, "invalid update setting", map[string]interface{}{"field": "update." + key})
}

// CheckUpdateSettings checks the selected release channel without applying it.
func CheckUpdateSettings(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, "configuration is unavailable")
		return
	}
	release, err := cli.ScheduledRelease(cfg.Server.Update.Branch, Version, 0, time.Now().UTC())
	if err != nil {
		RespondError(w, r, http.StatusBadGateway, "UPDATE_CHECK_FAILED", "could not check for updates")
		return
	}
	latest := Version
	available := release != nil
	if available {
		latest = release.TagName
	}
	if err := PersistUpdateCheck(database.GetServerStore(), cfg.Server.Update.Branch, Version, latest, available, time.Now().UTC()); err != nil {
		InternalError(w, r, "update result could not be saved")
		return
	}
	RespondData(w, r, serverroute.AdminUpdateCheckResponse{Current: Version, Latest: latest, Channel: cfg.Server.Update.Branch, UpdateAvailable: available})
}

// PersistUpdateCheck records only a successful release query for local status reporting.
func PersistUpdateCheck(store *database.Store, channel, current, latest string, available bool, checked time.Time) error {
	if store == nil {
		return fmt.Errorf("server database is unavailable")
	}
	_, err := store.ExecContext(context.Background(), `INSERT INTO update_check_state (id, channel, current_version, latest_version, update_available, checked_at) VALUES ('server', ?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET channel=excluded.channel, current_version=excluded.current_version, latest_version=excluded.latest_version, update_available=excluded.update_available, checked_at=excluded.checked_at`, channel, current, latest, available, checked.UTC().Unix())
	return err
}

// ApplyUpdateSettings stages and applies the newest eligible release.
func ApplyUpdateSettings(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, "configuration is unavailable")
		return
	}
	_, pending, stateErr := pendingUpdateState()
	if stateErr != nil {
		InternalError(w, r, "update state could not be read")
		return
	}
	if pending {
		RespondError(w, r, http.StatusConflict, "UPDATE_PENDING", "a previous update is still awaiting readiness")
		return
	}
	release, err := cli.ScheduledRelease(cfg.Server.Update.Branch, Version, 0, time.Now().UTC())
	if err != nil {
		RespondError(w, r, http.StatusBadGateway, "UPDATE_CHECK_FAILED", "could not check for updates")
		return
	}
	if release == nil {
		RespondError(w, r, http.StatusConflict, "NO_UPDATE_AVAILABLE", "no update is available")
		return
	}
	if !privilege.StartedAsRoot() {
		if !cli.UserInstallAllowed() {
			RespondError(w, r, http.StatusConflict, "NOT_ELEVATED", "run `sudo wthr --update yes` from an elevated prompt or ask an administrator to update the system installation")
			return
		}
	}
	if privilege.StartedAsRoot() {
		if err := cli.StageReleaseUpdate(release, filepath.Join(paths.GetDataDir(), "update")); err != nil {
			RespondError(w, r, http.StatusBadGateway, "UPDATE_STAGE_FAILED", "the release could not be staged")
			return
		}
		RespondSuccessData(w, r, serverroute.AdminUpdateActionResponse{Message: "update staged", Version: release.TagName})
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		if updateRestartHandler != nil {
			updateRestartHandler()
		}
		return
	}
	if err := cli.PerformReleaseUpdate(release); err != nil {
		RespondError(w, r, http.StatusInternalServerError, "UPDATE_APPLY_FAILED", "the release could not be applied")
		return
	}
	RespondSuccessData(w, r, serverroute.AdminUpdateActionResponse{Message: "update applied", Version: release.TagName})
}

// DismissUpdateSettings stores the dismissed release on the authenticated admin.
func DismissUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req serverroute.AdminUpdateDismissRequest
	if !DecodeAndValidate(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Version) == "" {
		updateValidationError(w, r, "version")
		return
	}
	adminID := AdminID(r)
	store := database.GetUsersStore()
	if adminID <= 0 || store == nil {
		RespondError(w, r, http.StatusUnauthorized, ErrUnauthorized, "admin authentication required")
		return
	}
	var prefs string
	if err := store.QueryRowContext(r.Context(), `SELECT preferences FROM admin_preferences WHERE admin_id = ?`, adminID).Scan(&prefs); err != nil && err != sql.ErrNoRows {
		InternalErrorCause(w, r, "load admin update preferences", err)
		return
	}
	values := map[string]interface{}{}
	if prefs != "" {
		if err := json.Unmarshal([]byte(prefs), &values); err != nil {
			InternalErrorCause(w, r, "decode admin update preferences", err)
			return
		}
	}
	values["update_dismissed_version"] = strings.TrimSpace(req.Version)
	encoded, err := json.Marshal(values)
	if err != nil {
		InternalErrorCause(w, r, "encode admin update preferences", err)
		return
	}
	if _, err := store.ExecContext(r.Context(), `INSERT INTO admin_preferences (admin_id, preferences, updated_at) VALUES (?, ?, strftime('%s','now')) ON CONFLICT(admin_id) DO UPDATE SET preferences = excluded.preferences, updated_at = excluded.updated_at`, adminID, string(encoded)); err != nil {
		InternalError(w, r, "dismissed update could not be saved")
		return
	}
	RespondSuccessData(w, r, serverroute.AdminUpdateActionResponse{Message: "update dismissed", Version: req.Version})
}

// RestartServerAPI requests a graceful restart only when a supervisor can
// restart the process after it exits.
func RestartServerAPI(w http.ResponseWriter, r *http.Request) {
	var input serverroute.AdminServerRestartRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "Invalid restart request")
		return
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "Invalid restart request")
		return
	}
	if input.Confirm != "RESTART" {
		RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, "confirm must be RESTART", map[string]interface{}{"field": "confirm"})
		return
	}
	if err := canRequestServerRestart(); err != nil {
		RespondError(w, r, http.StatusConflict, "NO_SUPERVISOR", "No service supervisor can restart this process")
		return
	}
	if updateRestartHandler == nil {
		RespondError(w, r, http.StatusServiceUnavailable, ErrServiceUnavail, "Server restart is unavailable")
		return
	}
	logSecurityAudit(r, "server.restart_requested", "server", "")
	RespondNegotiatedData(w, r, http.StatusAccepted, APIResponse{OK: true, Data: serverroute.AdminServerRestartResponse{Restarting: true}})
	updateRestartHandler()
}

// RestartServerForm is the session-authenticated, CSRF-protected twin of the
// restart API action.
func RestartServerForm(w http.ResponseWriter, r *http.Request) {
	page := adminPagePath(r, "/updates")
	if err := r.ParseForm(); err != nil {
		renderUpdateSettings(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if r.PostForm.Get("confirm") != "RESTART" {
		renderUpdateSettings(w, r, http.StatusUnprocessableEntity, "admin.updates.restart_failed")
		return
	}
	if err := canRequestServerRestart(); err != nil || updateRestartHandler == nil {
		renderUpdateSettings(w, r, http.StatusServiceUnavailable, "admin.updates.restart_unavailable")
		return
	}
	logSecurityAudit(r, "server.restart_requested", "server", "")
	SetFlash(w, r, "success", "admin.updates.restart_requested")
	http.Redirect(w, r, page, http.StatusSeeOther)
	updateRestartHandler()
}

func canRequestServerRestart() error {
	if util.DetectServiceManager() == "manual" {
		return fmt.Errorf("no service supervisor is available")
	}
	return nil
}

// DismissUpdateForm adapts the session-authenticated form to the API service
// while preserving the API handler's validation and per-admin storage.
func DismissUpdateForm(w http.ResponseWriter, r *http.Request) {
	page := adminPagePath(r, "/updates")
	if err := r.ParseForm(); err != nil {
		renderUpdateSettings(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	body, err := json.Marshal(serverroute.AdminUpdateDismissRequest{Version: strings.TrimSpace(r.PostForm.Get("version"))})
	if err != nil {
		renderUpdateSettings(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	request := r.Clone(r.Context())
	request.Body = io.NopCloser(bytes.NewReader(body))
	request.ContentLength = int64(len(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	DismissUpdateSettings(recorder, request)
	if recorder.Code < http.StatusOK || recorder.Code >= http.StatusMultipleChoices {
		renderUpdateSettings(w, r, recorder.Code, "admin.updates.dismiss_failed")
		return
	}
	redirectAdminForm(w, r, page, "admin.updates.update_dismissed", "admin.updates.dismiss_failed", nil)
}

// ApplyUpdateForm requires the typed confirmation before applying a release.
func ApplyUpdateForm(w http.ResponseWriter, r *http.Request) {
	page := adminPagePath(r, "/updates")
	if err := r.ParseForm(); err != nil || r.PostForm.Get("confirm") != "UPDATE" {
		renderUpdateSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
		return
	}
	recorder := httptest.NewRecorder()
	ApplyUpdateSettings(recorder, r.Clone(r.Context()))
	if recorder.Code < http.StatusOK || recorder.Code >= http.StatusMultipleChoices {
		renderUpdateSettings(w, r, recorder.Code, "flash.settings_save_failed")
		return
	}
	redirectAdminForm(w, r, page, "flash.settings_saved", "flash.settings_save_failed", nil)
}

// CheckUpdateForm checks the configured release channel and returns to the page.
func CheckUpdateForm(w http.ResponseWriter, r *http.Request) {
	page := adminPagePath(r, "/updates")
	recorder := httptest.NewRecorder()
	CheckUpdateSettings(recorder, r.Clone(r.Context()))
	if recorder.Code < http.StatusOK || recorder.Code >= http.StatusMultipleChoices {
		renderUpdateSettings(w, r, recorder.Code, "flash.settings_save_failed")
		return
	}
	redirectAdminForm(w, r, page, "flash.settings_saved", "flash.settings_save_failed", nil)
}
