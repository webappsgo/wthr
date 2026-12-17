package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
)

func TestSecuritySettingsNestedRoundTripAndValidation(t *testing.T) {
	flat := map[string]interface{}{"limit.read.requests": 42, "web.hsts.max_age_seconds": int64(3600)}
	nested := nestSecuritySettings(flat)
	got := map[string]interface{}{}
	flattenSecuritySettings(nested, "", got)
	if got["limit.read.requests"] != 42 || got["web.hsts.max_age_seconds"] != int64(3600) {
		t.Fatalf("nested round trip = %#v", got)
	}
	if _, err := normalizeSecuritySetting("limit.write.window", json.Number("10"), securitySettingDefaults["limit.write.window"]); err != nil {
		t.Fatalf("valid rate limit window rejected: %v", err)
	}
	if _, err := normalizeSecuritySetting("limit.write.window", json.Number("0"), securitySettingDefaults["limit.write.window"]); err == nil {
		t.Fatal("zero rate limit window accepted")
	}
}

func TestSaveAdminSecuritySettingsFormRefusalRendersPage(t *testing.T) {
	setupAdminContentConfig(t)
	r := httptest.NewRequest(http.MethodPost, "/server/administration/security/settings", strings.NewReader("security.ip_block.first_duration=0"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	defer htmlRenderGuard(t)
	SaveAdminSecuritySettingsForm(w, r)
	if w.Code != http.StatusUnprocessableEntity || w.Header().Get("Location") != "" {
		t.Fatalf("refusal response=%d location=%q", w.Code, w.Header().Get("Location"))
	}
	if !strings.Contains(w.Body.String(), "alert-error") {
		t.Fatalf("refusal did not render inline error: %s", w.Body.String())
	}
}

func TestSecuritySettingsAPIReadUpdateAndRejectInvalidValues(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}

	getRequest, getResponse := newTestContext(http.MethodGet, "/api/v1/server/administration/security/settings")
	getRequest.Header.Set("Accept", "application/json")
	GetSecuritySettingsAPI(getResponse, getRequest)
	if getResponse.Code != http.StatusOK || !strings.Contains(getResponse.Body.String(), `"server": {`) || !strings.Contains(getResponse.Body.String(), `"admin_path": "administration"`) {
		t.Fatalf("read settings status=%d body=%s", getResponse.Code, getResponse.Body.String())
	}

	patchRequest, patchResponse := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/security/settings", map[string]interface{}{
		"server": map[string]interface{}{"admin_path": "ops"},
		"web": map[string]interface{}{
			"cors": "https://example.com", "hsts": map[string]interface{}{"enabled": false, "max_age_seconds": 7200},
		},
		"limit":    map[string]interface{}{"read": map[string]interface{}{"window": 30, "requests": 80}},
		"security": map[string]interface{}{"account_lockout": map[string]interface{}{"hard_lock_duration": 1800}},
	})
	patchRequest.Header.Set("Accept", "application/json")
	PatchSecuritySettingsAPI(patchResponse, patchRequest)
	if patchResponse.Code != http.StatusOK {
		t.Fatalf("patch settings status=%d body=%s", patchResponse.Code, patchResponse.Body.String())
	}
	var persisted = map[string]string{}
	for _, key := range []string{
		"server.admin_path", "web.cors", "security.account_lockout.hard_lock_duration", "limit.read.window",
		"limit.read.requests", "web.hsts.max_age_seconds",
	} {
		value, exists, err := config.ReadSetting(key)
		if err != nil || !exists {
			t.Fatalf("read persisted setting %q: value=%v exists=%t err=%v", key, value, exists, err)
		}
		persisted[key] = fmt.Sprint(value)
	}
	if persisted["server.admin_path"] != "ops" || persisted["web.cors"] != "https://example.com" || persisted["security.account_lockout.hard_lock_duration"] != "30m0s" || persisted["limit.read.window"] != "30" || persisted["limit.read.requests"] != "80" || persisted["web.hsts.max_age_seconds"] != "7200" {
		t.Fatalf("persisted settings = %#v", persisted)
	}
	for _, key := range []string{"web.headers.clear_site_data_on_logout", "web.headers.clear_site_data_execution_contexts"} {
		request := httptest.NewRequest(http.MethodPatch, "/api/v1/server/administration/security/settings", strings.NewReader(`{"web":{"headers":{"`+strings.TrimPrefix(key, "web.headers.")+`":false}}}`))
		request.Header.Set("Accept", "application/json")
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		PatchSecuritySettingsAPI(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("out-of-contract setting %q status=%d body=%s, want 400", key, response.Code, response.Body.String())
		}
	}

	for _, body := range []string{"{", `{"unknown":true}`, `{"server":{"admin_path":"bad/path"}}`, `{"web":{"cors":"https://example.com/path"}}`, `{"web":{"hsts":{"max_age_seconds":-1}}}`} {
		request := httptest.NewRequest(http.MethodPatch, "/api/v1/server/administration/security/settings", strings.NewReader(body))
		request.Header.Set("Accept", "application/json")
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		PatchSecuritySettingsAPI(response, request)
		if response.Code < http.StatusBadRequest || response.Code >= http.StatusInternalServerError {
			t.Errorf("invalid settings body %q status=%d body=%s", body, response.Code, response.Body.String())
		}
	}
}

func TestLockedAccountListAndUnlockAPI(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	future := dbtime.FormatSQLTimestamp(time.Now().Add(time.Hour))
	past := dbtime.FormatSQLTimestamp(time.Now().Add(-time.Hour))
	if _, err := db.Exec(`INSERT INTO users (username, email, lockout_until) VALUES ('locked-user', 'locked@example.com', ?), ('expired-user', 'expired@example.com', ?)`, future, past); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO admins (username, email, password_hash, lockout_until) VALUES ('locked-admin', 'locked-admin@example.com', 'hash', ?)`, future); err != nil {
		t.Fatal(err)
	}

	request, response := newTestContext(http.MethodGet, "/api/v1/server/administration/security/locked-accounts")
	request.Header.Set("Accept", "application/json")
	ListLockedAccountsAPI(response, request)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "expired-user") || !strings.Contains(response.Body.String(), `"kind": "admin"`) {
		t.Fatalf("locked account list status=%d body=%s", response.Code, response.Body.String())
	}

	for _, params := range [][2]string{{"invalid", "1"}, {"user", "0"}, {"user", "not-an-id"}} {
		unlockRequest, unlockResponse := newTestContext(http.MethodPost, "/api/v1/server/administration/security/locked-accounts/"+params[0]+"/"+params[1]+"/unlock")
		unlockRequest = withSecurityRouteParams(unlockRequest, params[0], params[1])
		UnlockAccountAPI(unlockResponse, unlockRequest)
		if unlockResponse.Code != http.StatusBadRequest {
			t.Errorf("unlock %v status=%d body=%s", params, unlockResponse.Code, unlockResponse.Body.String())
		}
		if !strings.Contains(unlockResponse.Body.String(), `"message": "Validation failed"`) || strings.Contains(unlockResponse.Body.String(), "kind must") || strings.Contains(unlockResponse.Body.String(), "positive integer") {
			t.Errorf("unlock %v exposed untranslated validation details: %s", params, unlockResponse.Body.String())
		}
	}

	for _, item := range []struct{ kind, username string }{{"user", "locked-user"}, {"admin", "locked-admin"}} {
		var id int64
		table := map[string]string{"user": "users", "admin": "admins"}[item.kind]
		if err := db.QueryRow(`SELECT id FROM `+table+` WHERE username = ?`, item.username).Scan(&id); err != nil {
			t.Fatal(err)
		}
		unlockRequest, unlockResponse := newTestContext(http.MethodPost, "/api/v1/server/administration/security/locked-accounts/"+item.kind+"/unlock")
		unlockRequest = withSecurityRouteParams(unlockRequest, item.kind, strconv.FormatInt(id, 10))
		UnlockAccountAPI(unlockResponse, unlockRequest)
		if unlockResponse.Code != http.StatusOK {
			t.Fatalf("unlock %s status=%d body=%s", item.kind, unlockResponse.Code, unlockResponse.Body.String())
		}
		var lockedUntil sql.NullString
		if err := db.QueryRow(`SELECT lockout_until FROM `+table+` WHERE id = ?`, id).Scan(&lockedUntil); err != nil || lockedUntil.Valid {
			t.Fatalf("%s lockout after unlock=%v err=%v", item.kind, lockedUntil, err)
		}
	}
}

func withSecurityRouteParams(r *http.Request, kind, id string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("kind", kind)
	rctx.URLParams.Add("id", id)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}
