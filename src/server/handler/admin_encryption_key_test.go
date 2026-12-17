package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
)

func TestEncryptionKeyPageAndAPIExposeStateWithoutKeyMaterial(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(&config.AppConfig{})
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })

	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	var renderedData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		renderedTemplate = name
		renderedData = data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	page := httptest.NewRecorder()
	NewAdminEncryptionKeyHandler().ShowEncryptionPage(page, httptest.NewRequest(http.MethodGet, "/server/admin/security/encryption", nil))
	if page.Code != http.StatusOK || renderedTemplate != "admin/admin_security_encryption.tmpl" {
		t.Fatalf("page response = %d %q", page.Code, renderedTemplate)
	}
	keyState, ok := renderedData["Key"].(route.EncryptionKeyState)
	if !ok || keyState.Configured || keyState.GraceDaysTotal == 0 {
		t.Fatalf("page encryption state = %#v", renderedData["Key"])
	}

	cfg := &config.AppConfig{}
	cfg.Server.Security.EncryptionKey = strings.Repeat("k", 44)
	cfg.Server.Security.EncryptionKeyVersion = 7
	config.SetGlobalConfig(cfg)
	api := httptest.NewRecorder()
	apiRequest := httptest.NewRequest(http.MethodGet, "/api/v1/server/admin/security/encryption", nil)
	apiRequest.Header.Set("Accept", "application/json")
	NewAdminEncryptionKeyHandler().GetEncryptionKey(api, apiRequest)
	if api.Code != http.StatusOK || strings.Contains(api.Body.String(), cfg.Server.Security.EncryptionKey) {
		t.Fatalf("API response exposes key material or failed: status=%d body=%s", api.Code, api.Body.String())
	}
	var response struct {
		OK   bool `json:"ok"`
		Data struct {
			Configured bool `json:"configured"`
			Version    int  `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(api.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode API response: %v", err)
	}
	if !response.OK || !response.Data.Configured || response.Data.Version != 7 {
		t.Fatalf("API key state = %#v, want configured key version 7", response.Data)
	}
}

func TestRotateSecretUsesTheNamedSensitiveOperation(t *testing.T) {
	for _, test := range []struct {
		name string
		back string
	}{
		{name: "installation_secret", back: "/server/administration/security/keypair"},
		{name: "encryption_key", back: "/server/administration/security/encryption"},
	} {
		t.Run(test.name, func(t *testing.T) {
			called := ""
			handler := &AdminEncryptionKeyHandler{
				verifyPassword: func(_ *http.Request, password string) bool { return password == "valid-password" },
				rotateSecret: func(name string) error {
					called = name
					return nil
				},
			}
			form := url.Values{
				"password": {"valid-password"},
				"confirm":  {"ROTATE"},
				"reason":   {"scheduled key rotation"},
			}
			req := httptest.NewRequest(http.MethodPost, "/server/administration/security/secrets/"+test.name+"/rotate", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			routeContext := chi.NewRouteContext()
			routeContext.URLParams.Add("name", test.name)
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeContext))
			response := httptest.NewRecorder()

			handler.RotateSecret(response, req)

			if called != test.name {
				t.Fatalf("rotated secret = %q, want %q", called, test.name)
			}
			if response.Code != http.StatusSeeOther || response.Header().Get("Location") != test.back {
				t.Fatalf("response = %d %q, want redirect to %q", response.Code, response.Header().Get("Location"), test.back)
			}
		})
	}
}

func TestRotateSecretRejectsInvalidConfirmationBeforeRotation(t *testing.T) {
	called := false
	handler := &AdminEncryptionKeyHandler{
		verifyPassword: func(*http.Request, string) bool { return true },
		rotateSecret: func(string) error {
			called = true
			return nil
		},
	}
	form := url.Values{"password": {"valid-password"}, "confirm": {"wrong"}, "reason": {"scheduled key rotation"}}
	req := httptest.NewRequest(http.MethodPost, "/server/administration/security/secrets/encryption_key/rotate", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	routeContext := chi.NewRouteContext()
	routeContext.URLParams.Add("name", "encryption_key")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeContext))
	response := httptest.NewRecorder()

	handler.RotateSecret(response, req)

	if called {
		t.Fatal("rotation ran after an invalid typed confirmation")
	}
	if response.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusSeeOther)
	}
}
