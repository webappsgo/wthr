package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSetupAPIFormStep(t *testing.T) {
	t.Run("converts the defined JSON fields and returns the next page", func(t *testing.T) {
		step := SetupAPIFormStep(func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseForm(); err != nil {
				t.Fatalf("parse adapted form: %v", err)
			}
			if got := r.FormValue("app_name"); got != "Forecast" {
				t.Fatalf("app_name = %q, want Forecast", got)
			}
			http.Redirect(w, r, "/server/administration/setup/security", http.StatusFound)
		}, "/server/administration/setup/config", "/server/administration/setup/security", "app_name")
		req := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/setup/config", strings.NewReader(`{"app_name":"Forecast"}`))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		step(res, req)

		if res.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", res.Code, res.Body.String())
		}
		var body struct {
			OK   bool   `json:"ok"`
			Next string `json:"next"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if !body.OK || body.Next != "/server/administration/setup/security" {
			t.Fatalf("response = %#v, want successful next-step response", body)
		}
	})

	t.Run("rejects fields outside the step contract", func(t *testing.T) {
		step := SetupAPIFormStep(func(http.ResponseWriter, *http.Request) {
			t.Fatal("step handler ran for an unknown field")
		}, "/server/administration/setup/config", "app_name")
		req := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/setup/config", strings.NewReader(`{"app_name":"Forecast","unexpected":true}`))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		step(res, req)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", res.Code, res.Body.String())
		}
	})

	t.Run("preserves the recovery-key acknowledgement flag", func(t *testing.T) {
		step := SetupAPIFormStep(func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseForm(); err != nil {
				t.Fatalf("parse adapted form: %v", err)
			}
			if got := r.FormValue("acknowledged"); got != "true" {
				t.Fatalf("acknowledged = %q, want true", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"totp_enabled":true}`))
		}, "/server/administration/setup/totp/recovery-keys/ack", "/server/administration/setup/services", "acknowledgement_id", "acknowledged")
		req := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/setup/totp/recovery-keys/ack", strings.NewReader(`{"acknowledgement_id":"opaque-id","acknowledged":true}`))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		step(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", res.Code, res.Body.String())
		}
	})
}

func TestSetupAPIAccountDefersOneTimeToken(t *testing.T) {
	target := func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "setup_api_token", Value: "adm_once", HttpOnly: true})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"api_token":"adm_once","username":"steward"}`))
	}
	handler := SetupAPIAccount(target, "/server/administration/setup/token")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/setup/account", strings.NewReader(`{"username":"steward","email":"steward@example.com","password":"secret","confirm_password":"secret"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	handler(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", res.Code, res.Body.String())
	}
	if strings.Contains(res.Body.String(), "adm_once") {
		t.Fatalf("account response exposed the one-time API token: %s", res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "/setup/token") {
		t.Fatalf("account response omitted token-step URL: %s", res.Body.String())
	}
	if len(res.Result().Cookies()) != 1 || res.Result().Cookies()[0].Name != "setup_api_token" {
		t.Fatalf("account response did not preserve one-time token delivery cookie: %v", res.Result().Cookies())
	}
}

func TestSetupAPITokenRevealsAndClearsCookie(t *testing.T) {
	handler := SetupAPIToken(func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "setup_api_token", Value: "", MaxAge: -1, HttpOnly: true})
	}, "/server/administration/setup/security")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/setup/token", nil)
	req.AddCookie(&http.Cookie{Name: "setup_api_token", Value: "adm_once"})
	res := httptest.NewRecorder()
	handler(res, req)

	var body struct {
		OK    bool   `json:"ok"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	if res.Code != http.StatusOK || !body.OK || body.Token != "adm_once" {
		t.Fatalf("token response = %d %s", res.Code, res.Body.String())
	}
	if len(res.Result().Cookies()) != 1 || res.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatalf("token response did not clear delivery cookie: %v", res.Result().Cookies())
	}
}
