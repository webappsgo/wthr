package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
)

// newAdminsJSONRequest builds a request/recorder pair with a JSON (or raw,
// for malformed-body cases) body, mirroring newTestContextJSON's exact
// body-encoding behavior: a string body is used as raw bytes verbatim (this
// is how the "not json" malformed-body test cases produce invalid JSON), a
// []byte body is used as-is, and anything else is json.Marshal'd.
func newAdminsJSONRequest(t *testing.T, method, target string, body interface{}) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	w := httptest.NewRecorder()

	var raw []byte
	switch v := body.(type) {
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
	}

	r := httptest.NewRequest(method, target, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	return r, w
}

func setAdminUsernameParam(r *http.Request, username string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("username", username)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

// withAdminID stores admin_id on r's context, mirroring the reqctx key set
// by the RequireAdminAuth middleware for authenticated admin requests.
func withAdminID(r *http.Request, id int) *http.Request {
	return r.WithContext(reqctx.SetValue(r.Context(), "admin_id", id))
}

// newAdminsTestHandler wires the global dual-DB (required since AdminModel
// and AdminInviteModel both read through database.GetServerDB() rather than
// an injected field) and returns a ready-to-use AdminsHandler plus the
// backing DB for direct assertions.
func newAdminsTestHandler(t *testing.T) (*AdminsHandler, *sql.DB) {
	t.Helper()
	serverDB := newTestServerDB(t)
	setGlobalTestDualDB(t, serverDB, serverDB)
	return NewAdminsHandler(), serverDB
}

// newAdminsTestAdmin creates a real admin row for tests that need one.
func newAdminsTestAdmin(t *testing.T, username, password string) *models.Admin {
	t.Helper()
	admin, err := (&models.AdminModel{}).CreateAdminAccount(username, username+"@example.com", password, false)
	if err != nil {
		t.Fatalf("failed to create test admin: %v", err)
	}
	return admin
}

func TestAdminCountAPIExposesOnlyAggregateCount(t *testing.T) {
	h, _ := newAdminsTestHandler(t)
	newAdminsTestAdmin(t, "count-only-admin", "password123")
	r := httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/admins/count", nil)
	w := httptest.NewRecorder()
	h.GetAdminCount(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var body struct {
		Count int `json:"count"`
	}
	decodeAdminAPIData(t, w.Body.Bytes(), &body)
	if body.Count != 1 {
		t.Fatalf("response = %s, want only ok and count=1", w.Body.String())
	}
}

func TestAdminManagementAPIUsesGenericUnknownAndForbiddenResponse(t *testing.T) {
	h, db := newAdminsTestHandler(t)
	actor := newAdminsTestAdmin(t, "managementactor", "password123")
	primary := newAdminsTestAdmin(t, "managementprimary", "password123")
	if _, err := db.Exec(`UPDATE admins SET is_super_admin = 1 WHERE id = ?`, primary.ID); err != nil {
		t.Fatalf("mark primary admin: %v", err)
	}
	h.SetManagementService(service.NewAdminManagementService(storeForDB(db), storeForDB(db), func(service.AuditEvent) error { return nil }))

	request := func(username string) (int, string) {
		r, w := newAdminsJSONRequest(t, http.MethodPost, "/api/v1/server/administration/admins/"+username+"/disable", map[string]string{
			"reason": "valid reason for this action",
		})
		r = setAdminUsernameParam(r, username)
		r = withAdminID(r, int(actor.ID))
		h.DisableAdminByUsername(w, r)
		return w.Code, w.Body.String()
	}
	unknownStatus, unknownBody := request("notarealadmin")
	primaryStatus, primaryBody := request(primary.Username)
	if unknownStatus != http.StatusNotFound || primaryStatus != http.StatusNotFound || unknownBody != primaryBody {
		t.Fatalf("unknown response=(%d, %q), forbidden response=(%d, %q); want identical generic 404", unknownStatus, unknownBody, primaryStatus, primaryBody)
	}
}

func TestAdminManagementEnableAPIReactivatesDisabledAdmin(t *testing.T) {
	h, db := newAdminsTestHandler(t)
	actor := newAdminsTestAdmin(t, "enableapi-actor", "password123")
	target := newAdminsTestAdmin(t, "enableapi-target", "password123")
	if _, err := db.Exec(`UPDATE admins SET is_active = 0 WHERE id = ?`, target.ID); err != nil {
		t.Fatal(err)
	}
	h.SetManagementService(service.NewAdminManagementService(storeForDB(db), storeForDB(db), func(service.AuditEvent) error { return nil }))
	r, w := newAdminsJSONRequest(t, http.MethodPost, "/api/v1/server/administration/admins/enableapi-target/enable", map[string]string{"reason": "access review is complete"})
	r = setAdminUsernameParam(r, target.Username)
	r = withAdminID(r, int(actor.ID))
	r = r.WithContext(reqctx.SetValue(r.Context(), adminUsernameKey, actor.Username))
	h.EnableAdminByUsername(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("enable status = %d: %s", w.Code, w.Body.String())
	}
	var active bool
	if err := db.QueryRow(`SELECT is_active FROM admins WHERE id = ?`, target.ID).Scan(&active); err != nil || !active {
		t.Fatalf("target is_active = %t, err=%v; want active", active, err)
	}
}

func TestAdminManagementDeleteAPIHasNoRequestBody(t *testing.T) {
	h, db := newAdminsTestHandler(t)
	actor := newAdminsTestAdmin(t, "deleteapi-actor", "password123")
	target := newAdminsTestAdmin(t, "deleteapi-target", "password123")
	h.SetManagementService(service.NewAdminManagementService(storeForDB(db), storeForDB(db), func(service.AuditEvent) error { return nil }))
	r := httptest.NewRequest(http.MethodDelete, "/api/v1/server/administration/admins/"+target.Username, nil)
	r = setAdminUsernameParam(r, target.Username)
	r = withAdminID(r, int(actor.ID))
	w := httptest.NewRecorder()
	h.DeleteAdminByUsername(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
}

func TestManageAdminFormDisablesKnownAdminWithCSRFAndRedirect(t *testing.T) {
	h, db := newAdminsTestHandler(t)
	actor := newAdminsTestAdmin(t, "manage-form-actor", "password123")
	target := newAdminsTestAdmin(t, "manage-form-target", "password123")
	h.SetManagementService(service.NewAdminManagementService(storeForDB(db), storeForDB(db), func(service.AuditEvent) error { return nil }))

	csrfResponse := httptest.NewRecorder()
	csrfRequest := httptest.NewRequest(http.MethodGet, "/server/administration/admins/manage", nil)
	middleware.CSRFProtection(middleware.DefaultCSRFConfig())(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(csrfResponse, csrfRequest)
	var csrfToken string
	for _, cookie := range csrfResponse.Result().Cookies() {
		if cookie.Name == middleware.DefaultCSRFConfig().CookieName {
			csrfToken = cookie.Value
			break
		}
	}
	if csrfToken == "" {
		t.Fatal("CSRF middleware did not issue a token")
	}
	form := url.Values{
		"csrf_token": {csrfToken},
		"username":   {target.Username},
		"action":     {"disable"},
		"reason":     {"access review requires temporary suspension"},
	}
	r := httptest.NewRequest(http.MethodPost, "/server/administration/admins/manage", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: middleware.DefaultCSRFConfig().CookieName, Value: csrfToken})
	r = withAdminID(r, int(actor.ID))
	w := httptest.NewRecorder()
	h.ManageAdminForm(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303: %s", w.Code, w.Body.String())
	}
	var active bool
	if err := db.QueryRow(`SELECT is_active FROM admins WHERE id = ?`, target.ID).Scan(&active); err != nil || active {
		t.Fatalf("target is_active = %v, err=%v; want disabled", active, err)
	}
}
