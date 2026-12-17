package handler

import (
	"net/http"
	"testing"

	"github.com/webappsgo/wthr/src/server/service"
)

func TestLDAPUsernamePolicyDefaultsAndExplicitRestriction(t *testing.T) {
	if !oidcAllowsLDAPCustomUsername(service.LDAPConfig{}) {
		t.Fatal("missing LDAP username policy must default to allowing custom usernames")
	}
	allow := false
	if oidcAllowsLDAPCustomUsername(service.LDAPConfig{UsernameResolution: service.OIDCUsernameResolution{AllowCustomOnFirstLogin: &allow}}) {
		t.Fatal("explicitly disabled custom usernames must remain disabled")
	}
}

// TestLDAPAuthHandlerLogin_MissingCredentials verifies a request missing the
// required username/password fields is rejected before any LDAP config is
// consulted.
func TestLDAPAuthHandlerLogin_MissingCredentials(t *testing.T) {
	serverDB := newTestServerDB(t)
	setGlobalTestDualDB(t, serverDB, serverDB)
	h := &LDAPAuthHandler{DB: storeForDB(serverDB), LDAPService: service.NewLDAPService()}

	c, w := newTestContextJSON(t, http.MethodPost, "/auth/ldap", map[string]string{"username": "alice"})

	h.Login(w, c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d: %s", w.Code, w.Body.String())
	}
}

// TestLDAPAuthHandlerLogin_MalformedBody verifies malformed JSON is rejected
// with a 400 rather than panicking.
func TestLDAPAuthHandlerLogin_MalformedBody(t *testing.T) {
	serverDB := newTestServerDB(t)
	setGlobalTestDualDB(t, serverDB, serverDB)
	h := &LDAPAuthHandler{DB: storeForDB(serverDB), LDAPService: service.NewLDAPService()}

	c, w := newTestContextJSON(t, http.MethodPost, "/auth/ldap", "not json")

	h.Login(w, c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d: %s", w.Code, w.Body.String())
	}
}

// TestLDAPAuthHandlerLogin_Disabled verifies that with LDAP disabled
// (the default with no server_config row), the handler returns 503 without
// attempting a network connection.
func TestLDAPAuthHandlerLogin_Disabled(t *testing.T) {
	serverDB := newTestServerDB(t)
	setGlobalTestDualDB(t, serverDB, serverDB)
	h := &LDAPAuthHandler{DB: storeForDB(serverDB), LDAPService: service.NewLDAPService()}

	c, w := newTestContextJSON(t, http.MethodPost, "/auth/ldap", LDAPLoginRequest{
		Username: "alice",
		Password: "secret",
	})

	h.Login(w, c)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status 503, got %d: %s", w.Code, w.Body.String())
	}
}
