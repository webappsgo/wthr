package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
)

var updateRestartHandler func()

// SetUpdateRestartHandler installs the server's graceful self-restart signal.
func SetUpdateRestartHandler(handler func()) { updateRestartHandler = handler }

// UpdateSettings saves the release channel and scheduled update policy.
func UpdateSettings(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		BadRequest(w, r, "invalid update settings")
		return
	}
	branch := strings.ToLower(strings.TrimSpace(r.FormValue("branch")))
	switch branch {
	case "stable", "beta", "devel":
	default:
		BadRequest(w, r, "branch must be stable, beta, or devel")
		return
	}
	deferDays, err := strconv.Atoi(r.FormValue("defer_days"))
	if err != nil || deferDays < 0 || deferDays > 365 {
		BadRequest(w, r, "defer days must be between 0 and 365")
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalError(w, r, err.Error())
		return
	}
	cfg.Server.Update.Branch = branch
	cfg.Server.Update.DeferDays = deferDays
	cfg.Server.Update.AutoInstall = r.FormValue("auto_install") == "true"
	if err := config.SaveConfig(cfg); err != nil {
		InternalError(w, r, err.Error())
		return
	}
	config.SetGlobalConfig(cfg)
	http.Redirect(w, r, "/server/"+cfg.GetAdminPath()+"/updates?saved=1", http.StatusSeeOther)
}

// ShowUpdateSettings renders update configuration and the current release.
func ShowUpdateSettings(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, "configuration is unavailable")
		return
	}
	availableVersion := ""
	if store := database.GetUsersStore(); store != nil {
		_ = store.QueryRowContext(r.Context(), `SELECT message FROM admin_notifications WHERE title = ? ORDER BY created_at DESC LIMIT 1`, "Update available").Scan(&availableVersion)
	}
	data := map[string]interface{}{
		"title":             "Updates - Admin",
		"page":              "server-updates",
		"version":           Version,
		"update_branch":     cfg.Server.Update.Branch,
		"auto_install":      cfg.Server.Update.AutoInstall,
		"defer_days":        cfg.Server.Update.DeferDays,
		"saved":             r.URL.Query().Get("saved") == "1",
		"available_version": availableVersion,
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_updates.tmpl", AdminTemplateData(r, data))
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
	RespondData(w, r, map[string]interface{}{
		"current": Version, "channel": cfg.Server.Update.Branch, "staged": staged,
		"update_pending": pending,
		"settings": map[string]interface{}{"update": map[string]interface{}{
			"branch": cfg.Server.Update.Branch, "auto_install": cfg.Server.Update.AutoInstall,
			"defer_days": cfg.Server.Update.DeferDays, "cli_min_version": cfg.Server.Update.CLIMinVersion,
			"agent_min_version": cfg.Server.Update.AgentMinVersion,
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
	var req struct {
		Update map[string]json.RawMessage `json:"update"`
	}
	if !DecodeAndValidate(w, r, &req) {
		return
	}
	if len(req.Update) == 0 {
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
	if raw, ok := req.Update["branch"]; ok {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			updateValidationError(w, r, "branch")
			return
		}
		branch = strings.ToLower(strings.TrimSpace(value))
		if branch != "stable" && branch != "beta" && branch != "devel" {
			updateValidationError(w, r, "branch")
			return
		}
		cfg.Server.Update.Branch = branch
	}
	for key, raw := range req.Update {
		switch key {
		case "branch":
			continue
		case "auto_install":
			var value bool
			if json.Unmarshal(raw, &value) != nil {
				updateValidationError(w, r, key)
				return
			}
			cfg.Server.Update.AutoInstall = value
		case "defer_days":
			var value int
			if json.Unmarshal(raw, &value) != nil || value < 0 || value > 365 {
				updateValidationError(w, r, key)
				return
			}
			cfg.Server.Update.DeferDays = value
		case "cli_min_version":
			var value string
			if json.Unmarshal(raw, &value) != nil {
				updateValidationError(w, r, key)
				return
			}
			value = strings.TrimSpace(value)
			if value != "" && !validChannelVersion(branch, value) {
				updateValidationError(w, r, key)
				return
			}
			cfg.Server.Update.CLIMinVersion = value
		case "agent_min_version":
			var value string
			if json.Unmarshal(raw, &value) != nil {
				updateValidationError(w, r, key)
				return
			}
			value = strings.TrimSpace(value)
			if value != "" && !validChannelVersion(branch, value) {
				updateValidationError(w, r, key)
				return
			}
			cfg.Server.Update.AgentMinVersion = value
		default:
			RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "unknown update setting: "+key)
			return
		}
	}
	if err := config.SaveConfig(cfg); err != nil {
		InternalError(w, r, "update settings could not be saved")
		return
	}
	config.SetGlobalConfig(cfg)
	auditConfigUpdated(r, "server.update")
	GetUpdateSettings(w, r)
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
	RespondData(w, r, map[string]interface{}{"current": Version, "latest": latest, "channel": cfg.Server.Update.Branch, "update_available": available})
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
		RespondSuccess(w, r, "update staged", map[string]interface{}{"version": release.TagName})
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
	RespondSuccess(w, r, "update applied", map[string]interface{}{"version": release.TagName})
}

// DismissUpdateSettings stores the dismissed release on the authenticated admin.
func DismissUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version string `json:"version"`
	}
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
	_ = store.QueryRowContext(r.Context(), `SELECT preferences FROM admin_preferences WHERE admin_id = ?`, adminID).Scan(&prefs)
	values := map[string]interface{}{}
	_ = json.Unmarshal([]byte(prefs), &values)
	values["update_dismissed_version"] = strings.TrimSpace(req.Version)
	encoded, _ := json.Marshal(values)
	if _, err := store.ExecContext(r.Context(), `INSERT INTO admin_preferences (admin_id, preferences, updated_at) VALUES (?, ?, strftime('%s','now')) ON CONFLICT(admin_id) DO UPDATE SET preferences = excluded.preferences, updated_at = excluded.updated_at`, adminID, string(encoded)); err != nil {
		InternalError(w, r, "dismissed update could not be saved")
		return
	}
	RespondSuccess(w, r, "update dismissed", map[string]interface{}{"version": req.Version})
}
