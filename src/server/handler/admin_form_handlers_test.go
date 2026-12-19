package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
)

func adminFormRequest(target string, values url.Values) *http.Request {
	if values == nil {
		values = make(url.Values)
	}
	csrfResponse := httptest.NewRecorder()
	csrfRequest := httptest.NewRequest(http.MethodGet, target, nil)
	middleware.CSRFProtection(middleware.DefaultCSRFConfig())(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(csrfResponse, csrfRequest)
	for _, cookie := range csrfResponse.Result().Cookies() {
		if cookie.Name == middleware.DefaultCSRFConfig().CookieName {
			values.Set("csrf_token", cookie.Value)
			r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(values.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.AddCookie(cookie)
			return r
		}
	}
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(values.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func assertAdminFormRedirect(t *testing.T, w *httptest.ResponseRecorder, target string) {
	t.Helper()
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d; body=%s", w.Code, http.StatusSeeOther, w.Body.String())
	}
	if got := w.Header().Get("Location"); got != target {
		t.Fatalf("Location = %q, want %q", got, target)
	}
}

func assertAdminFormRefusal(t *testing.T, w *httptest.ResponseRecorder, status int, page string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status = %d, want %d; body=%s", w.Code, status, w.Body.String())
	}
	if got := w.Header().Get("Location"); got != "" {
		t.Fatalf("refusal unexpectedly redirected to %q", got)
	}
	if !strings.Contains(w.Body.String(), page) {
		t.Fatalf("refusal body does not render %s page: %s", page, w.Body.String())
	}
}

func TestSaveEmailFormValidatesAndPersists(t *testing.T) {
	newAdminTestHandler(t)
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, data["title"])
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	invalid := adminFormRequest("/server/administration/email", url.Values{"notify.email.smtp_port": {"70000"}, "notify.email.smtp_password": {"smtp-form-secret"}})
	w := httptest.NewRecorder()
	SaveEmailForm(w, invalid)
	assertAdminFormRefusal(t, w, http.StatusUnprocessableEntity, "Email Settings")
	if strings.Contains(w.Body.String(), "smtp-form-secret") {
		t.Fatal("email form refusal echoed submitted SMTP password")
	}

	valid := adminFormRequest("/server/administration/email", url.Values{
		"notify.email.smtp_host": {"mail.example"}, "notify.email.smtp_port": {"587"}, "notify.email.smtp_username": {"mailer"},
		"notify.email.smtp_tls": {"starttls"}, "notify.email.from_email": {"weather@example.test"}, "notify.email.from_name": {"Weather"}, "notify.email.smtp_password": {"smtp-form-secret"},
	})
	w = httptest.NewRecorder()
	SaveEmailForm(w, valid)
	assertAdminFormRedirect(t, w, "/server/administration/email")
	if got, ok, err := config.ReadSetting("notify.email.smtp_host"); err != nil || !ok || got != "mail.example" {
		t.Fatalf("notify.email.smtp_host = %v, %t, %v", got, ok, err)
	}
	if _, ok, err := config.ReadSetting("smtp.enabled"); err != nil || ok {
		t.Fatalf("unsupported smtp.enabled setting exists or read failed: %t, %v", ok, err)
	}
	if got, err := config.ReadSecret("notify.email.smtp_password"); err != nil || got != "smtp-form-secret" {
		t.Fatalf("SMTP secret was not persisted canonically: value present=%t, err=%v", got != "", err)
	}
	settings, err := config.ReadAllSettings()
	if err != nil {
		t.Fatalf("ReadAllSettings(): %v", err)
	}
	if _, ok := settings["notify.email.smtp_password"]; ok {
		t.Fatal("SMTP password leaked to regular config settings")
	}
}

func TestSaveDatabaseAndMetricsForms(t *testing.T) {
	newAdminTestHandler(t)
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, data["title"], " ", data["connection_test_notice"])
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	invalidDB := adminFormRequest("/server/administration/database", url.Values{"db.port": {"0"}})
	w := httptest.NewRecorder()
	SaveDatabaseForm(w, invalidDB)
	assertAdminFormRefusal(t, w, http.StatusUnprocessableEntity, "Database")

	validDB := adminFormRequest("/server/administration/database", url.Values{
		"driver": {"postgres"}, "host": {"db.example"}, "port": {"5432"}, "name": {"weather"},
		"username": {"wthr"}, "ssl_mode": {"require"}, "db.pool.max_open": {"10"},
	})
	w = httptest.NewRecorder()
	SaveDatabaseForm(w, validDB)
	assertAdminFormRedirect(t, w, "/server/administration/database")
	if got, ok, err := config.ReadSetting("db.host"); err != nil || !ok || got != "db.example" {
		t.Fatalf("db.host = %v, %t, %v", got, ok, err)
	}
	testConnection := adminFormRequest("/server/administration/database/test", url.Values{
		"driver": {"sqlite"}, "url": {""}, "host": {""}, "port": {"0"}, "name": {"wthr"}, "username": {""}, "ssl_mode": {""},
	})
	w = httptest.NewRecorder()
	TestDatabaseConfigForm(w, testConnection)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "connection_test_succeeded") && !strings.Contains(w.Body.String(), "verified") {
		t.Fatalf("database connection test response = %d %s", w.Code, w.Body.String())
	}
	poolUpdate := adminFormRequest("/server/administration/database", url.Values{"db.pool.max_open": {"12"}})
	w = httptest.NewRecorder()
	SaveDatabaseForm(w, poolUpdate)
	assertAdminFormRedirect(t, w, "/server/administration/database")
	if got, ok, err := config.ReadSetting("db.pool.max_open"); err != nil || !ok || got != 12 {
		t.Fatalf("db.pool.max_open = %v, %t, %v", got, ok, err)
	}

	previous := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	config.SetGlobalConfig(config.DefaultAppConfig())
	invalidMetrics := adminFormRequest("/server/administration/metrics", url.Values{"metrics.loki.max_entries": {"0"}})
	w = httptest.NewRecorder()
	SaveMetricsForm(w, invalidMetrics)
	assertAdminFormRefusal(t, w, http.StatusUnprocessableEntity, "Metrics")
	validMetrics := adminFormRequest("/server/administration/metrics", url.Values{"metrics.enabled": {"1"}, "metrics.loki.max_entries": {"1000"}, "metrics.loki.max_age": {"24h"}})
	w = httptest.NewRecorder()
	SaveMetricsForm(w, validMetrics)
	assertAdminFormRedirect(t, w, "/server/administration/metrics")
	if cfg := config.GetGlobalConfig(); !cfg.Server.Metrics.Enabled || cfg.Server.Metrics.Loki.MaxEntries != 1000 {
		t.Fatalf("metrics config was not updated: %#v", cfg.Server.Metrics)
	}
}

func TestSafeDatabaseURLRedactsCredentials(t *testing.T) {
	inputURL := (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword("app", "secret"),
		Host:     "db.example.test:5432",
		Path:     "/weather",
		RawQuery: url.Values{"password": {"query-secret"}}.Encode(),
	}).String()
	wantURL := "postgres://app:" + "********" + "@db.example.test:5432/weather?password=" + "********"
	libSQLInput := (&url.URL{
		Scheme:   "libsql",
		Host:     "db.example.test",
		RawQuery: url.Values{"authToken": {"secret"}, "unused": {"value"}}.Encode(),
	}).String()
	libSQLWant := (&url.URL{Scheme: "libsql", Host: "db.example.test"}).String()
	nativeInput := strings.Join([]string{"host=db.example.test", "port=5432", "password=" + "secret", "sslmode=require"}, " ")
	nativeWant := strings.Join([]string{"host=db.example.test", "port=5432", "password=" + "********", "sslmode=require"}, " ")
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "URL userinfo and query", input: inputURL, want: wantURL},
		{name: "libSQL token query is omitted", input: libSQLInput, want: libSQLWant},
		{name: "native password", input: nativeInput, want: nativeWant},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := SafeDatabaseURL(test.input); got != test.want {
				t.Fatalf("SafeDatabaseURL() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestAdminEmailDatabaseAndBackupFormsValidate(t *testing.T) {
	newAdminTestHandler(t)
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, data["title"], " ", data["connection_test_notice"])
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	badRecipient := adminFormRequest("/server/administration/email/test", url.Values{"recipient": {"not an address"}})
	w := httptest.NewRecorder()
	TestSMTPEmailForm(w, badRecipient)
	assertAdminFormRefusal(t, w, http.StatusUnprocessableEntity, "Email Settings")

	badDatabase := adminFormRequest("/server/administration/database/test", url.Values{"driver": {"postgres"}, "port": {"5432"}})
	w = httptest.NewRecorder()
	TestDatabaseConfigForm(w, badDatabase)
	assertAdminFormRefusal(t, w, http.StatusUnprocessableEntity, "Database")
	validSQLite := adminFormRequest("/server/administration/database/test", url.Values{"driver": {"sqlite"}, "url": {""}, "host": {""}, "port": {"0"}, "name": {"wthr"}, "username": {""}, "ssl_mode": {""}})
	w = httptest.NewRecorder()
	TestDatabaseConfigForm(w, validSQLite)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "connection_test_succeeded") && !strings.Contains(w.Body.String(), "verified") {
		t.Fatalf("database connection test response = %d %s", w.Code, w.Body.String())
	}
	unknownDatabaseKey := adminFormRequest("/server/administration/database", url.Values{"db.driver": {"postgres"}, "database.timeout": {"30"}})
	w = httptest.NewRecorder()
	SaveDatabaseForm(w, unknownDatabaseKey)
	assertAdminFormRefusal(t, w, http.StatusUnprocessableEntity, "Database")
	supersededTestOperation := adminFormRequest("/server/administration/database/action", url.Values{"operation": {"test"}})
	w = httptest.NewRecorder()
	DatabaseActionForm(w, supersededTestOperation)
	assertAdminFormRefusal(t, w, http.StatusUnprocessableEntity, "Database")
	unknownActionField := adminFormRequest("/server/administration/database/action", url.Values{"operation": {"optimize"}, "unexpected": {"value"}})
	w = httptest.NewRecorder()
	DatabaseActionForm(w, unknownActionField)
	assertAdminFormRefusal(t, w, http.StatusUnprocessableEntity, "Database")

	invalidRestore := httptest.NewRequest(http.MethodPost, "/server/administration/backup/restore", strings.NewReader("broken multipart"))
	invalidRestore.Header.Set("Content-Type", "multipart/form-data; boundary=broken")
	w = httptest.NewRecorder()
	RestoreBackupForm(w, invalidRestore)
	assertAdminFormRefusal(t, w, http.StatusBadRequest, "Backup Management")
}
