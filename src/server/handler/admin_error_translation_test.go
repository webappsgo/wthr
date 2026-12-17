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

	"github.com/webappsgo/wthr/src/server/reqctx"
)

func TestAdminAPIErrorMessagesUseRequestLanguage(t *testing.T) {
	languages := []string{"en", "es", "fr", "de", "it", "ar", "ja", "zh"}
	for _, lang := range languages {
		t.Run(lang, func(t *testing.T) {
			t.Run("database connection", func(t *testing.T) {
				r := httptest.NewRequest(http.MethodPost, "/admin/settings/web?lang="+url.QueryEscape(lang), strings.NewReader(`{"branding.title":"Weather"}`))
				r = withAdminErrorLanguage(r, lang)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Accept", "application/json")
				w := httptest.NewRecorder()

				SaveWebSettings(w, r)

				assertLocalizedAPIError(t, r, w, http.StatusInternalServerError, "errors.admin.database.connection_unavailable")
			})

			t.Run("invalid user role", func(t *testing.T) {
				body := `{"username":"valid-user","email":"valid@example.test","role":"not-a-role"}`
				r := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/users?lang="+url.QueryEscape(lang), strings.NewReader(body))
				r = withAdminErrorLanguage(r, lang)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Accept", "application/json")
				w := httptest.NewRecorder()

				(&AdminHandler{}).CreateUser(w, r)

				assertLocalizedAPIError(t, r, w, http.StatusBadRequest, "errors.admin.users.invalid_role")
			})

			t.Run("missing backup archive", func(t *testing.T) {
				t.Setenv("DATA_DIR", t.TempDir())
				r := httptest.NewRequest(http.MethodDelete, "/api/v1/server/administration/backups/missing.tar.gz?lang="+url.QueryEscape(lang), nil)
				rctx := chi.NewRouteContext()
				rctx.URLParams.Add("filename", "missing.tar.gz")
				r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
				r = withAdminErrorLanguage(r, lang)
				r.Header.Set("Accept", "application/json")
				w := httptest.NewRecorder()

				DeleteBackup(w, r)

				assertLocalizedAPIError(t, r, w, http.StatusNotFound, "errors.admin.backup.archive_not_found")
			})

			t.Run("invalid backup name hides resolver details", func(t *testing.T) {
				r := httptest.NewRequest(http.MethodDelete, "/api/v1/server/administration/backups/private?lang="+url.QueryEscape(lang), nil)
				rctx := chi.NewRouteContext()
				rctx.URLParams.Add("filename", "../private")
				r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
				r = withAdminErrorLanguage(r, lang)
				r.Header.Set("Accept", "application/json")
				w := httptest.NewRecorder()

				DeleteBackup(w, r)

				assertLocalizedAPIError(t, r, w, http.StatusBadRequest, "errors.invalid_request")
				if strings.Contains(w.Body.String(), "invalid backup filename") || strings.Contains(w.Body.String(), "../private") {
					t.Errorf("response exposed backup resolver details: %s", w.Body.String())
				}
			})
		})
	}
}

func assertLocalizedAPIError(t *testing.T, r *http.Request, w *httptest.ResponseRecorder, status int, key string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status = %d, want %d; body=%s", w.Code, status, w.Body.String())
	}
	var response ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("unmarshal error response: %v", err)
	}
	if response.Message != Translate(r, key) {
		t.Errorf("message = %q, want localized key %q (%q)", response.Message, key, Translate(r, key))
	}
	if strings.HasPrefix(response.Message, "errors.") {
		t.Errorf("message returned translation key instead of translated value: %q", response.Message)
	}
}

func withAdminErrorLanguage(r *http.Request, lang string) *http.Request {
	return r.WithContext(reqctx.SetValue(r.Context(), "lang", lang))
}
