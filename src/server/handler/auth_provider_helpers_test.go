package handler

import (
	"context"
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/service"
)

func TestOIDCAPITransactionLifecycle(t *testing.T) {
	h := &OIDCAuthHandler{}
	id, err := generateOIDCAPIRequestID()
	if err != nil || len(id) != 64 {
		t.Fatalf("generateOIDCAPIRequestID() = %q, %v", id, err)
	}
	if err := h.storeOIDCAPIRequest(id, "provider", "state", "verifier", "nonce", time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("storeOIDCAPIRequest() error = %v", err)
	}
	if err := h.storeOIDCAPIRequest(id, "provider", "duplicate", "", "", time.Now().Add(time.Minute)); err == nil {
		t.Fatal("duplicate OIDC request ID was accepted")
	}
	request := h.oidcAPIRequestForState("state", "other-provider")
	if request != nil {
		t.Fatal("request was returned for a different provider")
	}
	request = h.oidcAPIRequestForState("state", "provider")
	if request != nil {
		t.Fatal("state was reusable after a provider mismatch")
	}
	if _, ok := h.completeOIDCAPIRequest(id, "session", false); ok {
		t.Fatal("consumed state was completed")
	}
	if err := h.storeOIDCAPIRequest("failed", "provider", "failed-state", "", "", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	h.failOIDCAPIRequest(h.oidcAPIRequestForState("failed-state", "provider"))
	if !h.apiRequests["failed"].failed {
		t.Fatal("failed request was not marked")
	}

	if err := h.storeOIDCAPIRequest("complete", "provider", "complete-state", "", "", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	code, ok := h.completeOIDCAPIRequest("complete", "session-token", true)
	if !ok || len(code) != 64 || h.apiRequests["complete"].sessionID != "session-token" || !h.apiRequests["complete"].twoFactor {
		t.Fatalf("completed OIDC API request = %q, ok=%t, request=%+v", code, ok, h.apiRequests["complete"])
	}
	if h.oidcAPIRequestForState("complete-state", "provider") != nil {
		t.Fatal("completed request state remained reusable")
	}
	if _, ok := h.completeOIDCAPIRequest("expired", "session", false); ok {
		t.Fatal("missing request was completed")
	}
}

func TestOIDCAndSAMLIdentityNormalization(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
	}{
		{"@Jane.Doe@example.test", "janedoe"},
		{"A very long User Name", "averylongusername"},
		{"x", "user"},
		{"---", "user"},
	} {
		if got := normalizeOIDCUsernameCandidate(test.input); got != test.want {
			t.Errorf("normalizeOIDCUsernameCandidate(%q) = %q, want %q", test.input, got, test.want)
		}
	}
	if got := normalizeSAMLUsername("  ", "Jane.Doe@example.test"); got != "janedoe" {
		t.Errorf("normalizeSAMLUsername() = %q", got)
	}
	if got := deriveUsernameFromClaims(&service.OIDCClaims{PreferredUsername: "Preferred"}, "provider"); got != "preferred" {
		t.Errorf("preferred username = %q", got)
	}
	if got := deriveUsernameFromClaims(&service.OIDCClaims{Email: "mail@example.test"}, "provider"); got != "mail" {
		t.Errorf("email username = %q", got)
	}
	if got := deriveUsernameFromClaims(&service.OIDCClaims{Name: "Display Name"}, "provider"); got != "displayname" {
		t.Errorf("name username = %q", got)
	}
	if got := deriveUsernameFromClaims(&service.OIDCClaims{}, "Example"); got != "example_user" {
		t.Errorf("fallback username = %q", got)
	}
	if got := sanitizeUsername("Jane.Doe+Admin@example.test"); got != "jane.doeadminexample.test" {
		t.Errorf("sanitizeUsername() = %q", got)
	}
	if got := sanitizeUsername("☃"); got != "user" {
		t.Errorf("sanitizeUsername(empty result) = %q", got)
	}
	if got := splitEmail("jane@example.test"); len(got) != 2 || got[0] != "jane" || got[1] != "example.test" {
		t.Errorf("splitEmail() = %v", got)
	}
	if got := splitEmail("invalid"); len(got) != 2 || got[0] != "invalid" || got[1] != "" {
		t.Errorf("splitEmail(invalid) = %v", got)
	}
}

func TestSAMLAPIHelpersAndRoleMapping(t *testing.T) {
	request := httptest.NewRequest("GET", "/", nil)
	request.RemoteAddr = "192.0.2.10:1234"
	request.Header.Set("User-Agent", "native-client")
	if first, second := samlAPIClientBinding(request), samlAPIClientBinding(request); first == "" || first != second {
		t.Fatalf("SAML client binding is unstable: %q / %q", first, second)
	}
	if got := parseSAMLAPITime("2026-12-06 12:00:00"); got.IsZero() {
		t.Fatal("valid stored SAML API time parsed as zero")
	}
	if !parseSAMLAPITime("not a timestamp").IsZero() {
		t.Fatal("invalid SAML API time parsed successfully")
	}
	if !samlGroupMatch([]string{"Team", "Admins"}, []string{"Admins"}) {
		t.Fatal("SAML group match failed")
	}
	if samlGroupMatch([]string{"Team"}, []string{"admins"}) {
		t.Fatal("unmatched SAML group was accepted")
	}
	if got := mappedSAMLRole([]string{"staff", "admins"}, map[string][]string{"moderator": {"staff"}, "admin": {"admins"}}); got != "admin" {
		t.Fatalf("mappedSAMLRole() = %q, want admin", got)
	}
	if got := mappedSAMLRole([]string{"users"}, nil); got != "user" {
		t.Fatalf("default SAML role = %q, want user", got)
	}
	if got := normalizeSAMLUsername("", "Name+tag@example.test"); got != "nametag" {
		t.Fatalf("SAML email fallback = %q", got)
	}
}

func TestSAMLAPISessionEncryptionRequiresConfiguredKey(t *testing.T) {
	previous := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	cfg := config.DefaultAppConfig()
	config.SetGlobalConfig(cfg)
	if _, err := encryptSAMLAPISessionToken("session"); err == nil {
		t.Fatal("SAML API session encryption succeeded without a key")
	}
	if _, err := decryptSAMLAPISessionToken("ciphertext"); err == nil {
		t.Fatal("SAML API session decryption succeeded without a key")
	}
	cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	config.SetGlobalConfig(cfg)
	sealed, err := encryptSAMLAPISessionToken("session-token")
	if err != nil {
		t.Fatal(err)
	}
	clear, err := decryptSAMLAPISessionToken(sealed)
	if err != nil || clear != "session-token" {
		t.Fatalf("decryptSAMLAPISessionToken() = %q, %v", clear, err)
	}
	if _, err := decryptSAMLAPISessionToken(strings.Repeat("!", 32)); err == nil {
		t.Fatal("invalid SAML API ciphertext was accepted")
	}
}

func TestOIDCAPIModeIsContextBound(t *testing.T) {
	request := httptest.NewRequest("GET", "/", nil)
	if isOIDCAPIMode(request) {
		t.Fatal("browser request was classified as API mode")
	}
	if !isOIDCAPIMode(request.WithContext(context.WithValue(request.Context(), oidcAPIModeKey{}, true))) {
		t.Fatal("API request mode was not read from context")
	}
}
