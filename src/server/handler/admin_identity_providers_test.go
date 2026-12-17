package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/route"
)

func identityProviderRequest(method, target, provider, body string) *http.Request {
	r := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	r.Header.Set("Content-Type", "application/json")
	if provider != "" {
		ctx := chi.NewRouteContext()
		ctx.URLParams.Add("provider", provider)
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, ctx))
	}
	return r
}

func TestOIDCProviderAPICreatesRedactsAndUpdates(t *testing.T) {
	newAdminTestHandler(t)
	h := &AdminAuthSettingsHandler{ConfigPath: newAuthSettingsTestConfigFile(t)}
	body := `{"name":"example","display_name":"Example","client_id":"client","client_secret":"private","issuer_url":"https://idp.example.test","redirect_url":"https://app.example.test/callback"}`
	w := httptest.NewRecorder()
	h.CreateOIDCProviderAPI(w, identityProviderRequest(http.MethodPost, "/providers", "", body))
	if w.Code != http.StatusCreated || bytes.Contains(w.Body.Bytes(), []byte("private")) {
		t.Fatalf("create response = %d %s", w.Code, w.Body.String())
	}
	if bytes.Contains(w.Body.Bytes(), []byte("client_secret")) {
		t.Fatalf("create response included a client secret field: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ListOIDCProvidersAPI(w, identityProviderRequest(http.MethodGet, "/providers", "", ""))
	var oidcList struct {
		Data route.OIDCProvidersResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &oidcList); err != nil || len(oidcList.Data.Providers) != 1 || bytes.Contains(w.Body.Bytes(), []byte("client_secret")) {
		t.Fatalf("list response = %d %s, err=%v", w.Code, w.Body.String(), err)
	}
	w = httptest.NewRecorder()
	h.GetOIDCProviderAPI(w, identityProviderRequest(http.MethodGet, "/providers/example", "example", ""))
	if w.Code != http.StatusOK || bytes.Contains(w.Body.Bytes(), []byte("private")) {
		t.Fatalf("get response = %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.UpdateOIDCProviderAPI(w, identityProviderRequest(http.MethodPatch, "/providers/example", "example", `{"client_id":"updated","issuer_url":"https://idp.example.test","redirect_url":"https://app.example.test/callback"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("update response = %d %s", w.Code, w.Body.String())
	}
	secret, err := config.ReadSecret("server.auth.oidc.providers.example.client_secret")
	if err != nil || secret != "private" {
		t.Fatalf("preserved client secret = %q, err=%v", secret, err)
	}
	w = httptest.NewRecorder()
	h.DeleteOIDCProviderAPI(w, identityProviderRequest(http.MethodDelete, "/providers/example", "example", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("delete response = %d %s", w.Code, w.Body.String())
	}
}

func TestLDAPProviderAPICreatesRedactsAndValidatesTransport(t *testing.T) {
	newAdminTestHandler(t)
	h := &AdminAuthSettingsHandler{ConfigPath: newAuthSettingsTestConfigFile(t)}
	body := `{"name":"directory","display_name":"Directory","enabled":true,"server":"localhost","port":389,"tls_mode":"none","bind_dn":"cn=admin,dc=example,dc=test","bind_password":"private","base_dn":"dc=example,dc=test"}`
	w := httptest.NewRecorder()
	h.CreateLDAPProviderAPI(w, identityProviderRequest(http.MethodPost, "/providers", "", body))
	if w.Code != http.StatusCreated || bytes.Contains(w.Body.Bytes(), []byte("private")) {
		t.Fatalf("create response = %d %s", w.Code, w.Body.String())
	}
	if bytes.Contains(w.Body.Bytes(), []byte("bind_password")) {
		t.Fatalf("create response included a bind password field: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ListLDAPProvidersAPI(w, identityProviderRequest(http.MethodGet, "/providers", "", ""))
	var ldapList struct {
		Data route.LDAPProvidersResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ldapList); err != nil || len(ldapList.Data.Providers) != 1 || bytes.Contains(w.Body.Bytes(), []byte("bind_password")) {
		t.Fatalf("list response = %d %s, err=%v", w.Code, w.Body.String(), err)
	}
	w = httptest.NewRecorder()
	h.GetLDAPProviderAPI(w, identityProviderRequest(http.MethodGet, "/providers/directory", "directory", ""))
	if w.Code != http.StatusOK || bytes.Contains(w.Body.Bytes(), []byte("private")) {
		t.Fatalf("get response = %d %s", w.Code, w.Body.String())
	}
	secret, err := config.ReadSecret("server.auth.ldap.providers.directory.bind_password")
	if err != nil || secret != "private" {
		t.Fatalf("preserved bind password = %q, err=%v", secret, err)
	}
	w = httptest.NewRecorder()
	h.CreateLDAPProviderAPI(w, identityProviderRequest(http.MethodPost, "/providers", "", `{"name":"remote","server":"directory.example.test","port":389,"tls_mode":"none","bind_dn":"cn=admin","bind_password":"private","base_dn":"dc=example"}`))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("plaintext remote provider status = %d body=%s", w.Code, w.Body.String())
	}
}
