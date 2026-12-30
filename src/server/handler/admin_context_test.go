package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

func TestAdminTemplateDataIncludesDegradedMirrorBanner(t *testing.T) {
	mirror, err := database.OpenLocalSQLiteMirror(t.TempDir())
	if err != nil {
		t.Fatalf("open local mirror: %v", err)
	}
	previous := database.GetGlobalDualDB()
	database.SetGlobalDualDB(&database.DualDB{Mirror: mirror})
	t.Cleanup(func() {
		database.SetGlobalDualDB(previous)
		if err := mirror.Close(); err != nil {
			t.Errorf("close local mirror: %v", err)
		}
	})

	request := httptest.NewRequest("GET", "/server/administration", nil)
	request = request.WithContext(reqctx.SetValue(request.Context(), "lang", "en"))
	mirror.SetState("degraded", context.DeadlineExceeded)
	data := AdminTemplateData(request, map[string]interface{}{})
	message, ok := data["database_degraded_message"].(string)
	if !ok || message == "" || message != Translate(request, "admin.database.degraded_banner") {
		t.Fatalf("degraded banner message = %v, want the localized mirror warning", data["database_degraded_message"])
	}

	mirror.SetState("connected", nil)
	data = AdminTemplateData(request, map[string]interface{}{})
	if _, ok := data["database_degraded_message"]; ok {
		t.Fatal("healthy mirror continued to show the degraded database banner")
	}
}

func TestAdminTemplateDataMarksTrustedAdminSession(t *testing.T) {
	previous := database.GetGlobalDualDB()
	database.SetGlobalDualDB(nil)
	t.Cleanup(func() { database.SetGlobalDualDB(previous) })

	request := httptest.NewRequest("GET", "/server/administration", nil)
	request = request.WithContext(reqctx.SetValue(request.Context(), "admin_id", 12))
	data := AdminTemplateData(request, map[string]interface{}{"AdminSignedIn": false, "SignedInRegularUser": true})
	if data["AdminSignedIn"] != true || data["SignedInRegularUser"] != false {
		t.Fatalf("admin template flags = (%v, %v), want (true, false)", data["AdminSignedIn"], data["SignedInRegularUser"])
	}
	publicData := PublicTemplateData(request, map[string]interface{}{})
	if publicData["AdminSignedIn"] != true || publicData["SignedInRegularUser"] != false {
		t.Fatalf("public template flags for admin = (%v, %v), want (true, false)", publicData["AdminSignedIn"], publicData["SignedInRegularUser"])
	}
}

func TestAdminBreadcrumbDataUsesRouteSectionAndCanonicalPage(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/server/backoffice/network/i2p", nil)
	data := map[string]interface{}{"title": "I2P"}
	setAdminBreadcrumbData(request, data, "/server/backoffice", "operator")
	if data["admin_breadcrumb_visible"] != true || data["admin_breadcrumb_section"] != Translate(request, "admin.nav.network") || data["admin_breadcrumb_section_url"] != "/server/backoffice/network" || data["admin_breadcrumb_page"] != "I2P" {
		t.Fatalf("network breadcrumb data = %#v", data)
	}
}

func TestAdminBreadcrumbDataUsesSidebarGroupTranslations(t *testing.T) {
	tests := []struct {
		path string
		key  string
	}{
		{path: "/server/backoffice/notifications/channels", key: "admin.nav.server"},
		{path: "/server/backoffice/contact", key: "admin.nav.server"},
		{path: "/server/backoffice/pages/help", key: "admin.nav.help"},
		{path: "/server/backoffice/settings", key: "admin.nav.server"},
		{path: "/server/backoffice/network/i2p", key: "admin.nav.network"},
		{path: "/server/backoffice/users/invites", key: "admin.nav.users"},
		{path: "/server/backoffice/security/firewall", key: "admin.nav.security"},
	}
	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			data := map[string]interface{}{}
			setAdminBreadcrumbData(request, data, "/server/backoffice", "operator")
			if got, want := data["admin_breadcrumb_section"], Translate(request, test.key); got != want {
				t.Fatalf("breadcrumb section = %v, want %v", got, want)
			}
		})
	}
}

func TestAdminBreadcrumbDataUsesPlainAdminUsername(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/server/backoffice/operator/notifications", nil)
	data := map[string]interface{}{"title": "Notifications"}
	setAdminBreadcrumbData(request, data, "/server/backoffice", "operator")
	if data["admin_breadcrumb_visible"] != true || data["admin_breadcrumb_section"] != "operator" || data["admin_breadcrumb_section_url"] != nil || data["admin_breadcrumb_page"] != "Notifications" {
		t.Fatalf("admin account breadcrumb data = %#v", data)
	}
}

func TestAdminIdentityContext(t *testing.T) {
	tests := []struct {
		name string
		key  string
		val  interface{}
		want int64
	}{
		{name: "int id", key: "admin_id", val: 17, want: 17},
		{name: "int64 id", key: "admin_id", val: int64(18), want: 18},
		{name: "admin record fallback", key: "admin_id", val: "invalid", want: 19},
		{name: "unexpected id type", key: "admin_id", val: "20"},
		{name: "nil admin", key: "admin", val: (*model.Admin)(nil)},
		{name: "missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			if tt.key != "" {
				r = r.WithContext(reqctx.SetValue(r.Context(), tt.key, tt.val))
			}
			if tt.name == "admin record fallback" {
				r = r.WithContext(reqctx.SetValue(r.Context(), "admin", &model.Admin{ID: tt.want}))
			}
			if got := AdminID(r); got != tt.want {
				t.Fatalf("AdminID() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestAdminUsernameContextPrecedenceAndFallback(t *testing.T) {
	tests := []struct {
		name   string
		values map[string]interface{}
		want   string
	}{
		{name: "username key", values: map[string]interface{}{adminUsernameKey: "direct", "admin": &model.Admin{Username: "record"}}, want: "direct"},
		{name: "admin record", values: map[string]interface{}{"admin": &model.Admin{Username: "record"}}, want: "record"},
		{name: "empty username key falls through", values: map[string]interface{}{adminUsernameKey: "", "admin": &model.Admin{Username: "record"}}, want: "record"},
		{name: "no database", values: map[string]interface{}{"admin_id": 21}},
		{name: "unsupported id type", values: map[string]interface{}{"admin_id": uint(1)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			ctx := r.Context()
			for key, value := range tt.values {
				ctx = reqctx.SetValue(ctx, key, value)
			}
			r = r.WithContext(ctx)
			if got := AdminUsername(r); got != tt.want {
				t.Fatalf("AdminUsername() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAdminSelfMatches(t *testing.T) {
	for _, tt := range []struct {
		name, requested, current string
		want                     bool
	}{
		{name: "same", requested: "owner", current: "owner", want: true},
		{name: "different", requested: "other", current: "owner"},
		{name: "missing route value", current: "owner"},
		{name: "missing identity", requested: "owner"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			ctx := context.Background()
			if tt.current != "" {
				ctx = reqctx.SetValue(ctx, adminUsernameKey, tt.current)
			}
			rctx := chi.NewRouteContext()
			if tt.requested != "" {
				rctx.URLParams.Add("admin_username", tt.requested)
			}
			ctx = context.WithValue(ctx, chi.RouteCtxKey, rctx)
			r = r.WithContext(ctx)
			if got := adminSelfMatches(r); got != tt.want {
				t.Fatalf("adminSelfMatches() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestProjectOnlineAdminUsernamesIncludesOnlyLoggedInAdmins(t *testing.T) {
	admins := []adminOnlineIdentity{
		{id: 1, username: "online-z"},
		{id: 2, username: "offline"},
		{id: 3, username: "online-a"},
		{id: 4, username: ""},
	}
	activeSessions := map[int64]struct{}{
		1: {},
		3: {},
		4: {},
	}

	got := projectOnlineAdminUsernames(admins, activeSessions)
	want := []string{"online-a", "online-z"}
	if len(got) != len(want) {
		t.Fatalf("projectOnlineAdminUsernames() = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("projectOnlineAdminUsernames() = %v, want %v", got, want)
		}
	}
}
