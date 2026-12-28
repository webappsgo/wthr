package handler

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
)

type securitySettingField struct {
	Key   string
	Label string
	Value string
	Min   int
	Max   int
}

func ShowAdminSecuritySettingsPage(w http.ResponseWriter, r *http.Request) {
	renderAdminSecuritySettingsPage(w, r, http.StatusOK, "")
}

func renderAdminSecuritySettingsPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	encoded, err := json.Marshal(securitySettings())
	if err != nil {
		InternalErrorCause(w, r, "encode security settings", err)
		return
	}
	var nested map[string]interface{}
	if err := json.Unmarshal(encoded, &nested); err != nil {
		InternalErrorCause(w, r, "decode security settings", err)
		return
	}
	flat := map[string]interface{}{}
	flattenSecuritySettings(nested, "", flat)
	values := make(map[string]string, len(flat))
	for key, value := range flat {
		values[key] = fmt.Sprint(value)
	}

	integerKeys := []string{
		"limit.read.requests", "limit.read.window", "limit.write.requests", "limit.write.window",
		"limit.health.requests", "limit.health.window", "limit.global_burst", "limit.strict.requests",
		"limit.strict.window", "limit.auth_failures.requests", "limit.auth_failures.prefix_requests",
		"limit.auth_failures.global_requests", "limit.auth_failures.window", "limit.file_upload.requests",
		"limit.file_upload.window", "web.hsts.max_age_seconds", "security.account_lockout.soft_lock_attempts",
		"security.account_lockout.soft_lock_duration", "security.account_lockout.soft_lock_window",
		"security.account_lockout.hard_lock_attempts", "security.account_lockout.hard_lock_duration",
		"security.account_lockout.hard_lock_window", "security.account_lockout.permanent_lock_attempts",
		"security.account_lockout.permanent_lock_window", "security.ip_block.first_duration", "security.ip_block.max_duration",
	}
	integerFields := make([]securitySettingField, 0, len(integerKeys))
	for _, key := range integerKeys {
		min, max := 1, 1000000
		if strings.HasPrefix(key, "limit.") && strings.HasSuffix(key, ".window") {
			max = 86400
		}
		if key == "limit.global_burst" || key == "web.hsts.max_age_seconds" {
			min = 0
		}
		if key == "web.hsts.max_age_seconds" {
			max = 63072000
		}
		integerFields = append(integerFields, securitySettingField{Key: key, Label: "admin.security.field." + strings.ReplaceAll(key, ".", "_"), Value: values[key], Min: min, Max: max})
	}
	textKeys := []string{
		"server.admin_path", "web.cors",
	}
	textFields := make([]securitySettingField, 0, len(textKeys))
	for _, key := range textKeys {
		textFields = append(textFields, securitySettingField{Key: key, Label: "admin.security.field." + strings.ReplaceAll(key, ".", "_"), Value: values[key]})
	}
	booleanKeys := []string{
		"web.csp.enabled", "web.hsts.enabled",
		"security.ip_block.enabled", "security.ip_block.escalation",
	}
	booleanFields := make([]securitySettingField, 0, len(booleanKeys))
	for _, key := range booleanKeys {
		booleanFields = append(booleanFields, securitySettingField{Key: key, Label: "admin.security.field." + strings.ReplaceAll(key, ".", "_"), Value: values[key]})
	}
	data := map[string]interface{}{
		"Title": "admin.security.settings_title", "IntegerFields": integerFields,
		"TextFields": textFields, "BooleanFields": booleanFields, "flash": TakeFlash(w, r),
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_security_settings.tmpl", AdminTemplateData(r, data))
}

func SaveAdminSecuritySettingsForm(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, key string) { renderAdminSecuritySettingsPage(w, r, status, key) }
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, "errors.invalid_request")
		return
	}
	allowed := map[string]bool{"csrf_token": true}
	for key := range securitySettingDefaults {
		allowed[key] = true
	}
	for key := range r.PostForm {
		if !allowed[key] {
			fail(http.StatusBadRequest, "errors.invalid_request")
			return
		}
	}
	updates := make(map[string]interface{}, len(securitySettingDefaults))
	for key, fallback := range securitySettingDefaults {
		values, ok := r.PostForm[key]
		if !ok || len(values) == 0 {
			continue
		}
		raw := strings.TrimSpace(values[len(values)-1])
		var value interface{}
		if _, isBool := fallback.(bool); isBool {
			parsed, err := config.ParseBool(raw, false)
			if err != nil {
				fail(http.StatusUnprocessableEntity, "errors.validation_failed")
				return
			}
			value = parsed
		} else if _, isInt := fallback.(int); isInt || strings.HasPrefix(key, "limit.") && strings.HasSuffix(key, ".window") {
			number, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				fail(http.StatusUnprocessableEntity, "errors.validation_failed")
				return
			}
			value = json.Number(strconv.FormatInt(number, 10))
		} else {
			value = raw
		}
		normalized, err := normalizeSecuritySetting(key, value, fallback)
		if err != nil {
			fail(http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
		updates[key] = normalized
	}
	for key, value := range updates {
		if err := config.WriteSetting(securityStorageKey(key), value); err != nil {
			fail(http.StatusInternalServerError, "flash.settings_save_failed")
			return
		}
	}
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, adminPagePath(r, "/security/settings"), http.StatusSeeOther)
}

func ShowAdminAllowlistPage(w http.ResponseWriter, r *http.Request) {
	renderAdminAllowlistPage(w, r, http.StatusOK, "")
}

func renderAdminAllowlistPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	data := map[string]interface{}{
		"Title": "admin.allowlist.title", "Entries": currentAllowlistViews(), "flash": TakeFlash(w, r),
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_allowlist.tmpl", AdminTemplateData(r, data))
}

func loadLockedAccounts(r *http.Request) ([]route.LockedAccount, error) {
	db := database.GetUsersStore()
	if db == nil {
		return nil, fmt.Errorf("users database is unavailable")
	}
	rows, err := database.QueryContext(r.Context(), db, database.TimeoutSimpleSelect,
		`SELECT kind,id,locked_until FROM (
		 SELECT 'user' AS kind,id,COALESCE(locked_until,lockout_until) AS locked_until FROM users WHERE COALESCE(locked_until,lockout_until) IS NOT NULL
		 UNION ALL SELECT 'admin' AS kind,id,COALESCE(locked_until,lockout_until) FROM admins WHERE COALESCE(locked_until,lockout_until) IS NOT NULL
		 UNION ALL SELECT account_kind,account_id,'permanent' FROM account_locks
		) ORDER BY locked_until`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	items := make([]route.LockedAccount, 0)
	now := time.Now().UTC()
	for rows.Next() {
		var item route.LockedAccount
		var until sql.NullString
		if err := rows.Scan(&item.Kind, &item.ID, &until); err != nil {
			return nil, err
		}
		if until.String == "permanent" {
			item.LockedUntil = "permanent"
			items = append(items, item)
			continue
		}
		parsed, ok := dbtime.ParseStoredTimestamp(until.String)
		if ok && parsed.After(now) {
			item.LockedUntil = parsed.UTC().Format(time.RFC3339)
			items = append(items, item)
		}
	}
	return items, rows.Err()
}

func ShowLockedAccountsPage(w http.ResponseWriter, r *http.Request) {
	items, err := loadLockedAccounts(r)
	if err != nil {
		InternalErrorCause(w, r, "load locked accounts page", err)
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_locked_accounts.tmpl", AdminTemplateData(r, map[string]interface{}{
		"Title": "admin.locked_accounts.title", "Accounts": items, "flash": TakeFlash(w, r),
	}))
}

func UnlockAccountForm(w http.ResponseWriter, r *http.Request) {
	kind := chi.URLParam(r, "kind")
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if kind != "user" && kind != "admin" || err != nil || id <= 0 {
		SetFlash(w, r, "error", "flash.account_unlock_failed")
		http.Redirect(w, r, adminPagePath(r, "/security/locked-accounts"), http.StatusSeeOther)
		return
	}
	var exists bool
	err = database.QueryRowContext(r.Context(), database.GetUsersStore(), database.TimeoutSimpleSelect, `SELECT EXISTS(SELECT 1 FROM `+map[bool]string{true: "admins", false: "users"}[kind == "admin"]+` WHERE id=?)`, id).Scan(&exists)
	if err == nil && !exists {
		err = fmt.Errorf("locked account not found")
	}
	if err == nil {
		err = model.ClearAccountLoginFailures(database.GetUsersStore(), kind, id, time.Now())
	}
	if err != nil {
		SetFlash(w, r, "error", "flash.account_unlock_failed")
	} else {
		logSecurityAudit(r, "security.account_unlocked", strconv.FormatInt(id, 10), "kind="+kind)
		SetFlash(w, r, "success", "flash.account_unlocked")
	}
	http.Redirect(w, r, adminPagePath(r, "/security/locked-accounts"), http.StatusSeeOther)
}
