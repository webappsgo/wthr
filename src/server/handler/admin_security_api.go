package handler

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
)

func ListLockedAccountsAPI(w http.ResponseWriter, r *http.Request) {
	db := database.GetUsersStore()
	if db == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	rows, err := database.QueryContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT kind,id,locked_until FROM (
		SELECT 'user' AS kind,id,COALESCE(locked_until,lockout_until) AS locked_until FROM users WHERE COALESCE(locked_until,lockout_until) IS NOT NULL
		UNION ALL SELECT 'admin' AS kind,id,COALESCE(locked_until,lockout_until) FROM admins WHERE COALESCE(locked_until,lockout_until) IS NOT NULL
		UNION ALL SELECT account_kind,account_id,'permanent' FROM account_locks
	) ORDER BY locked_until`)
	if err != nil {
		InternalErrorCause(w, r, "list locked accounts", err)
		return
	}
	defer func() { _ = rows.Close() }()
	items := make([]route.LockedAccount, 0)
	now := time.Now().UTC()
	for rows.Next() {
		var kind string
		var id int64
		var until sql.NullString
		if err := rows.Scan(&kind, &id, &until); err != nil {
			InternalErrorCause(w, r, "process admin security request", err)
			return
		}
		if until.String == "permanent" {
			items = append(items, route.LockedAccount{Kind: kind, ID: id, LockedUntil: "permanent"})
			continue
		}
		parsed, ok := dbtime.ParseStoredTimestamp(until.String)
		if ok && parsed.After(now) {
			items = append(items, route.LockedAccount{Kind: kind, ID: id, LockedUntil: parsed.UTC().Format(time.RFC3339)})
		}
	}
	if err := rows.Err(); err != nil {
		InternalErrorCause(w, r, "process admin security request", err)
		return
	}
	RespondData(w, r, items)
}
func UnlockAccountAPI(w http.ResponseWriter, r *http.Request) {
	kind := chi.URLParam(r, "kind")
	if kind != "user" && kind != "admin" {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "kind", "rule": "supported_value"})
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "id", "rule": "positive_integer"})
		return
	}
	table := "users"
	if kind == "admin" {
		table = "admins"
	}
	var exists bool
	err = database.QueryRowContext(r.Context(), database.GetUsersStore(), database.TimeoutSimpleSelect, `SELECT EXISTS(SELECT 1 FROM `+table+` WHERE id=?)`, id).Scan(&exists)
	if err != nil {
		InternalErrorCause(w, r, "process admin security request", err)
		return
	}
	if !exists {
		RespondError(w, r, http.StatusNotFound, ErrNotFound, Translate(r, "errors.not_found"))
		return
	}
	if err := model.ClearAccountLoginFailures(database.GetUsersStore(), kind, id, time.Now()); err != nil {
		InternalErrorCause(w, r, "unlock account", err)
		return
	}
	logSecurityAudit(r, "security.account_unlocked", strconv.FormatInt(id, 10), "kind="+kind)
	RespondSuccessData(w, r, route.AccountUnlockResponse{Message: "Account unlocked"})
}

var securitySettingDefaults = map[string]interface{}{
	"server.admin_path":   "administration",
	"limit.read.requests": 120, "limit.read.window": 60,
	"limit.write.requests": 10, "limit.write.window": 60,
	"limit.health.requests": 120, "limit.health.window": 60,
	"limit.strict.requests": 10, "limit.strict.window": 900,
	"limit.auth_failures.requests": 5, "limit.auth_failures.prefix_requests": 20,
	"limit.auth_failures.global_requests": 1000, "limit.auth_failures.window": 900,
	"limit.file_upload.requests": 10, "limit.file_upload.window": 3600,
	"limit.global_burst": 240,
	"web.cors":           "*", "web.csp.enabled": true, "web.hsts.enabled": true, "web.hsts.max_age_seconds": 63072000,
	"security.account_lockout.soft_lock_attempts": 5, "security.account_lockout.soft_lock_duration": "15m",
	"security.account_lockout.soft_lock_window": "15m", "security.account_lockout.hard_lock_attempts": 10,
	"security.account_lockout.hard_lock_duration": "1h", "security.account_lockout.hard_lock_window": "1h",
	"security.account_lockout.permanent_lock_attempts": 15, "security.account_lockout.permanent_lock_window": "24h",
	"security.ip_block.enabled": true, "security.ip_block.escalation": true,
	"security.ip_block.first_duration": "1h", "security.ip_block.max_duration": "168h",
}

func securitySettings() route.SecuritySettings {
	settings := make(map[string]interface{}, len(securitySettingDefaults))
	for key, fallback := range securitySettingDefaults {
		value, exists, err := config.ReadSetting(securityStorageKey(key))
		if err != nil || !exists {
			value = fallback
		}
		settings[key] = securitySettingAPIValue(key, value, fallback)
	}
	encoded, err := json.Marshal(nestSecuritySettings(settings))
	if err != nil {
		return route.SecuritySettings{}
	}
	var result route.SecuritySettings
	if err := json.Unmarshal(encoded, &result); err != nil {
		return route.SecuritySettings{}
	}
	return result
}

func securitySettingAPIValue(key string, value, fallback interface{}) interface{} {
	if strings.HasPrefix(key, "limit.") && strings.HasSuffix(key, ".window") {
		return value
	}
	if _, isString := fallback.(string); isString && (strings.HasSuffix(key, "_duration") || strings.HasSuffix(key, "_window")) {
		if duration, ok := value.(string); ok {
			if parsed, err := time.ParseDuration(duration); err == nil {
				return int64(parsed / time.Second)
			}
		}
		if duration, ok := fallback.(string); ok {
			if parsed, err := time.ParseDuration(duration); err == nil {
				return int64(parsed / time.Second)
			}
		}
	}
	return value
}

func nestSecuritySettings(flat map[string]interface{}) map[string]interface{} {
	root := map[string]interface{}{}
	for key, value := range flat {
		parts := strings.Split(key, ".")
		node := root
		for _, part := range parts[:len(parts)-1] {
			child, ok := node[part].(map[string]interface{})
			if !ok {
				child = map[string]interface{}{}
				node[part] = child
			}
			node = child
		}
		node[parts[len(parts)-1]] = value
	}
	return root
}

func flattenSecuritySettings(value map[string]interface{}, prefix string, out map[string]interface{}) {
	for key, item := range value {
		full := key
		if prefix != "" {
			full = prefix + "." + key
		}
		if child, ok := item.(map[string]interface{}); ok {
			flattenSecuritySettings(child, full, out)
		} else {
			out[full] = item
		}
	}
}

func GetSecuritySettingsAPI(w http.ResponseWriter, r *http.Request) {
	RespondData(w, r, route.SecuritySettingsResponse{Settings: securitySettings()})
}

func PatchSecuritySettingsAPI(w http.ResponseWriter, r *http.Request) {
	var body route.SecuritySettingsPatch
	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_JSON", "invalid security settings")
		return
	}
	if !json.Valid(payload) {
		RespondError(w, r, http.StatusBadRequest, "INVALID_JSON", "invalid security settings")
		return
	}
	var nested map[string]interface{}
	valueDecoder := json.NewDecoder(bytes.NewReader(payload))
	valueDecoder.UseNumber()
	if err := valueDecoder.Decode(&nested); err != nil || nested == nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_JSON", "invalid security settings")
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		if strings.Contains(err.Error(), "unknown field") {
			RespondError(w, r, http.StatusBadRequest, "UNKNOWN_KEY", "unknown security setting")
		} else {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "security setting has an invalid value")
		}
		return
	}
	flat := map[string]interface{}{}
	flattenSecuritySettings(nested, "", flat)
	for key, raw := range flat {
		fallback, allowed := securitySettingDefaults[key]
		if !allowed {
			RespondError(w, r, http.StatusBadRequest, "UNKNOWN_KEY", "unknown security setting")
			return
		}
		value, err := normalizeSecuritySetting(key, raw, fallback)
		if err != nil {
			RespondValidationError(w, r, http.StatusUnprocessableEntity, ErrInvalidInput, err)
			return
		}
		if err := config.WriteSetting(securityStorageKey(key), value); err != nil {
			InternalErrorCause(w, r, "process admin security request", err)
			return
		}
	}
	GetSecuritySettingsAPI(w, r)
}

func securityStorageKey(key string) string {
	return key
}

func normalizeSecuritySetting(key string, raw, fallback interface{}) (interface{}, error) {
	if strings.HasPrefix(key, "limit.") && strings.HasSuffix(key, ".window") {
		n, ok := raw.(json.Number)
		if !ok {
			return nil, fmt.Errorf("window must be an integer number of seconds")
		}
		seconds, err := n.Int64()
		if err != nil || seconds < 1 || seconds > 86400 {
			return nil, fmt.Errorf("window must be between 1 and 86400 seconds")
		}
		return int(seconds), nil
	}
	if strings.HasSuffix(key, "_duration") || strings.HasSuffix(key, "_window") {
		n, ok := raw.(json.Number)
		if !ok {
			return nil, fmt.Errorf("duration must be an integer number of seconds")
		}
		seconds, err := n.Int64()
		if err != nil || seconds < 1 || seconds > 31536000 {
			return nil, fmt.Errorf("duration must be between 1 and 31536000 seconds")
		}
		return (time.Duration(seconds) * time.Second).String(), nil
	}
	switch fallback.(type) {
	case bool:
		value, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("value must be boolean")
		}
		return value, nil
	case int:
		n, ok := raw.(json.Number)
		if !ok {
			return nil, fmt.Errorf("value must be an integer")
		}
		value, err := n.Int64()
		min, max := int64(1), int64(1000000)
		if strings.HasPrefix(key, "limit.") && strings.HasSuffix(key, ".window") {
			min, max = 1, 86400
		}
		if key == "web.hsts.max_age_seconds" {
			min, max = 0, 63072000
		}
		if err != nil || value < min || value > max {
			return nil, fmt.Errorf("integer is outside the allowed range")
		}
		return int(value), nil
	case string:
		value, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("value must be a string")
		}
		value = strings.TrimSpace(value)
		if key == "server.admin_path" && !config.IsValidAdminPath(value) {
			return nil, fmt.Errorf("admin_path must be a 1 to 64 character path segment")
		}
		if key == "web.cors" {
			if len(value) > 4096 || strings.ContainsAny(value, "\r\n") {
				return nil, fmt.Errorf("web.cors value is invalid")
			}
			if value != "" && value != "*" {
				for _, origin := range strings.Split(value, ",") {
					parsed, err := url.Parse(strings.TrimSpace(origin))
					if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
						return nil, fmt.Errorf("web.cors must contain only origins")
					}
				}
			}
		}
		if fallback != "" && value == "" && key != "web.cors" {
			return nil, fmt.Errorf("value must not be empty")
		}
		return value, nil
	default:
		return nil, fmt.Errorf("unsupported setting type")
	}
}
