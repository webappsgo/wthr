package handler

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
)

func TestAdminSecurityAndAllowlistPagesRender(t *testing.T) {
	setupAdminContentConfig(t)
	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, _ map[string]interface{}) {
		renderedTemplate = name
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	for _, test := range []struct {
		name     string
		handler  http.HandlerFunc
		template string
	}{
		{"security settings", ShowAdminSecuritySettingsPage, "admin/admin_security_settings.tmpl"},
		{"allowlist", ShowAdminAllowlistPage, "admin/admin_allowlist.tmpl"},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			test.handler(response, httptest.NewRequest(http.MethodGet, "/server/administration/security", nil))
			if response.Code != http.StatusOK || renderedTemplate != test.template {
				t.Fatalf("render = %d %q, want 200 %q", response.Code, renderedTemplate, test.template)
			}
		})
	}
}

func TestSaveAdminSecuritySettingsFormValidatesAndPersists(t *testing.T) {
	setupAdminContentConfig(t)
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	request := httptestFormRequest(http.MethodPost, "/server/administration/security/settings", url.Values{"limit.read.requests": {"80"}, "web.hsts.enabled": {"false"}})
	response := httptest.NewRecorder()
	SaveAdminSecuritySettingsForm(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/server/administration/security/settings" {
		t.Fatalf("save response = %d location=%q", response.Code, response.Header().Get("Location"))
	}
	if got := config.GetGlobalConfig().Server.RateLimit.Read.Requests; got != 80 {
		t.Fatalf("read request limit = %d, want 80", got)
	}

	invalid := httptestFormRequest(http.MethodPost, "/server/administration/security/settings", url.Values{"unexpected": {"value"}})
	response = httptest.NewRecorder()
	SaveAdminSecuritySettingsForm(response, invalid)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", response.Code)
	}
}

func TestLockedAccountsPageAndUnlockForm(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	until := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	result, err := db.ExecContext(context.Background(), `INSERT INTO users (username,email,password_hash,lockout_until) VALUES (?,?,?,?)`, "locked-user", "locked@example.test", "hash", until)
	if err != nil {
		t.Fatal(err)
	}
	userID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	previousRenderer := middleware.RenderHTML
	var accountCount int
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		if name != "admin/admin_locked_accounts.tmpl" {
			t.Errorf("template = %q", name)
		}
		if accounts, ok := data["Accounts"].([]route.LockedAccount); ok {
			accountCount = len(accounts)
		}
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	response := httptest.NewRecorder()
	ShowLockedAccountsPage(response, httptest.NewRequest(http.MethodGet, "/server/administration/security/locked-accounts", nil))
	if response.Code != http.StatusOK || accountCount != 1 {
		t.Fatalf("locked accounts response = %d, count=%d", response.Code, accountCount)
	}

	idText := strconv.FormatInt(userID, 10)
	request := httptest.NewRequest(http.MethodPost, "/server/administration/security/locked-accounts/user/"+idText+"/unlock", nil)
	routeContext := chi.NewRouteContext()
	routeContext.URLParams.Add("kind", "user")
	routeContext.URLParams.Add("id", idText)
	request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, routeContext))
	response = httptest.NewRecorder()
	UnlockAccountForm(response, request)
	if response.Code != http.StatusSeeOther || !strings.HasSuffix(response.Header().Get("Location"), "/security/locked-accounts") {
		t.Fatalf("unlock response = %d location=%q", response.Code, response.Header().Get("Location"))
	}
	var stored sql.NullString
	if err := db.QueryRow(`SELECT lockout_until FROM users WHERE id = ?`, userID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored.Valid {
		t.Fatalf("lockout_until after unlock = %q", stored.String)
	}
}
