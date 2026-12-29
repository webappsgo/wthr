package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

// newTestRequest builds a bare request/recorder pair so header/query/path
// based negotiation logic behaves the same as it would in production.
func newTestRequest(method, target string) (*http.Request, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, target, nil)
	r.Header.Set("User-Agent", "Mozilla/5.0 Chrome/120")
	return r, w
}

func TestRespondValidationErrorLocalizesAndRedactsDetails(t *testing.T) {
	languages := []string{"en", "es", "fr", "de", "it", "ar", "ja", "zh"}
	for _, language := range languages {
		t.Run(language, func(t *testing.T) {
			r, w := newTestRequest(http.MethodPatch, "/api/v1/server/settings")
			r = r.WithContext(reqctx.SetValue(r.Context(), "lang", language))
			RespondValidationError(w, r, http.StatusBadRequest, ErrValidationFailed, config.ValidationError{
				Field:   "security.api_key",
				Message: "rejected value contains private-input",
			})

			var response ErrorResponse
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if w.Code != http.StatusBadRequest || response.OK || response.Error != ErrValidationFailed {
				t.Fatalf("response = %d %+v", w.Code, response)
			}
			if response.Message != Translate(r, "errors.validation_failed") {
				t.Errorf("message = %q, want localized validation message", response.Message)
			}
			if response.Details["field"] != "security.api_key" || response.Details["rule"] != "invalid" {
				t.Errorf("details = %#v, want safe field and rule", response.Details)
			}
			if strings.Contains(w.Body.String(), "private-input") || strings.Contains(w.Body.String(), "rejected value") {
				t.Errorf("response exposed raw validation message: %s", w.Body.String())
			}
		})
	}

	t.Run("internal failure omits validation details", func(t *testing.T) {
		r, w := newTestRequest(http.MethodPatch, "/api/v1/server/settings")
		RespondValidationError(w, r, http.StatusBadRequest, ErrValidationFailed, errors.New("database /private/config.db failed"))
		if strings.Contains(w.Body.String(), "/private/config.db") || strings.Contains(w.Body.String(), "database") {
			t.Fatalf("response exposed internal error: %s", w.Body.String())
		}
		var response ErrorResponse
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if response.Details != nil {
			t.Errorf("details = %#v, want omitted for untyped errors", response.Details)
		}
	})
}

func TestRespondWithErrorUsesCanonicalLocalizedAPIResponse(t *testing.T) {
	for _, language := range []string{"en", "es", "fr", "de", "it", "ar", "ja", "zh"} {
		t.Run(language, func(t *testing.T) {
			r, w := newTestRequest(http.MethodPost, "/api/v1/server/auth/login")
			r.Header.Set("Content-Type", "application/json")
			r = r.WithContext(reqctx.SetValue(r.Context(), "lang", language))
			respondWithError(w, r, http.StatusUnauthorized, "private database failure")

			var response ErrorResponse
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if w.Code != http.StatusUnauthorized || response.OK || response.Error != ErrUnauthorized {
				t.Fatalf("response = %d %+v", w.Code, response)
			}
			if response.Message != Translate(r, "errors.auth.account_unavailable") {
				t.Errorf("message = %q, want localized generic auth message", response.Message)
			}
			if strings.Contains(w.Body.String(), "private database failure") || response.Details != nil {
				t.Errorf("response exposed unsafe error details: %s", w.Body.String())
			}
		})
	}
}

func TestRespondErrorLocalizesJSONEncodingFailure(t *testing.T) {
	r, w := newTestRequest(http.MethodPost, "/api/v1/server/settings")
	r = r.WithContext(reqctx.SetValue(r.Context(), "lang", "es"))
	RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, Translate(r, "errors.validation_failed"), map[string]interface{}{
		"unmarshalable": make(chan int),
	})

	var response ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if w.Code != http.StatusInternalServerError || response.OK || response.Error != ErrInternal {
		t.Fatalf("response = %d %+v", w.Code, response)
	}
	if response.Message != Translate(r, "errors.common.internal_error") {
		t.Errorf("message = %q, want localized internal error", response.Message)
	}
}

func TestRespondDataLocalizesJSONEncodingFailure(t *testing.T) {
	r, w := newTestRequest(http.MethodGet, "/api/v1/server/settings")
	r = r.WithContext(reqctx.SetValue(r.Context(), "lang", "es"))
	RespondData(w, r, map[string]interface{}{"unmarshalable": make(chan int)})

	var response ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if w.Code != http.StatusInternalServerError || response.OK || response.Error != ErrInternal {
		t.Fatalf("response = %d %+v", w.Code, response)
	}
	if response.Message != Translate(r, "errors.common.internal_error") {
		t.Errorf("message = %q, want localized internal error", response.Message)
	}
}

// TestRespondError covers the JSON envelope, status propagation, optional
// details merging, and the .txt/Accept:text/plain negotiation branch.
func TestRespondError(t *testing.T) {
	t.Run("JSON body matches ErrorResponse shape", func(t *testing.T) {
		r, w := newTestRequest(http.MethodGet, "/api/v1/thing")
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, Translate(r, "errors.validation_failed"))

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d", w.Code, http.StatusBadRequest)
		}
		var resp ErrorResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v; body=%s", err, w.Body.String())
		}
		if resp.OK || resp.Error != ErrInvalidInput || resp.Message != Translate(r, "errors.validation_failed") {
			t.Errorf("resp = %+v, want localized validation error", resp)
		}
		if resp.Details != nil {
			t.Errorf("Details = %v, want nil when not supplied", resp.Details)
		}
	})

	t.Run("details are attached when provided", func(t *testing.T) {
		r, w := newTestRequest(http.MethodGet, "/api/v1/thing")
		RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "email"})

		var resp ErrorResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Details == nil || resp.Details["field"] != "email" {
			t.Errorf("Details = %v, want map with field=email", resp.Details)
		}
	})

	t.Run(".txt extension forces plain text with code prefix", func(t *testing.T) {
		r, w := newTestRequest(http.MethodGet, "/api/v1/thing.txt")
		RespondError(w, r, http.StatusNotFound, ErrNotFound, Translate(r, "error.not_found"))

		ct := w.Header().Get("Content-Type")
		if !strings.Contains(ct, "text/plain") && ct != "" {
			t.Errorf("Content-Type = %q, want text/plain", ct)
		}
		body := w.Body.String()
		if !strings.Contains(body, ErrNotFound) || !strings.Contains(body, Translate(r, "error.not_found")) {
			t.Errorf("body = %q, want code %q and localized message", body, ErrNotFound)
		}
		// Must NOT be JSON in this branch.
		var js map[string]interface{}
		if json.Unmarshal(w.Body.Bytes(), &js) == nil {
			t.Errorf("body = %q parsed as JSON, want plain text for .txt requests", body)
		}
	})

	t.Run("Accept text/plain header forces plain text", func(t *testing.T) {
		r, w := newTestRequest(http.MethodGet, "/api/v1/thing")
		r.Header.Set("Accept", "text/plain")
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.common.internal_error"))

		if !strings.Contains(w.Body.String(), Translate(r, "errors.common.internal_error")) {
			t.Errorf("body = %q, want localized internal error", w.Body.String())
		}
	})

	t.Run("untranslated helper messages use the localized code fallback", func(t *testing.T) {
		for _, language := range []string{"en", "es", "fr", "de", "it", "ar", "ja", "zh"} {
			t.Run(language, func(t *testing.T) {
				r, w := newTestRequest(http.MethodPost, "/api/v1/server/settings")
				r = r.WithContext(reqctx.SetValue(r.Context(), "lang", language))
				RespondError(w, r, http.StatusInternalServerError, ErrInternal, "database /private/config.db failed")
				var response ErrorResponse
				if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
					t.Fatalf("decode response: %v", err)
				}
				if response.Message != Translate(r, "errors.common.internal_error") {
					t.Errorf("message = %q, want localized generic error", response.Message)
				}
				if strings.Contains(w.Body.String(), "/private/config.db") || response.Details != nil {
					t.Errorf("response exposed internal details: %s", w.Body.String())
				}
			})
		}
	})
}

func TestWriteTranslatedAPIErrorUsesCanonicalEnvelope(t *testing.T) {
	r, w := newTestRequest(http.MethodPost, "/api/v1/users/security/passkeys")
	r = r.WithContext(reqctx.SetValue(r.Context(), "lang", "es"))
	writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.not_authenticated")

	var response ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if w.Code != http.StatusUnauthorized || response.OK || response.Error != ErrUnauthorized {
		t.Fatalf("response = %d %+v", w.Code, response)
	}
	if response.Message != Translate(r, "errors.passkey.not_authenticated") {
		t.Errorf("message = %q, want localized passkey message", response.Message)
	}
}

// TestRespondSuccess covers the {"ok":true,...} envelope and the optional
// data-merging behavior, plus the text-negotiation branch.
func TestRespondSuccess(t *testing.T) {
	t.Run("basic success envelope", func(t *testing.T) {
		r, w := newTestRequest(http.MethodPost, "/api/v1/thing")
		RespondSuccess(w, r, "did the thing")

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		var resp APIResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		data, ok := resp.Data.(map[string]interface{})
		if !resp.OK || !ok || data["message"] != "did the thing" {
			t.Errorf("resp = %+v, want OK=true Data.message=%q", resp, "did the thing")
		}
	})

	t.Run("optional data is merged", func(t *testing.T) {
		r, w := newTestRequest(http.MethodPost, "/api/v1/thing")
		RespondSuccess(w, r, "done", map[string]interface{}{"count": float64(3)})

		var resp APIResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		data, ok := resp.Data.(map[string]interface{})
		if !ok || data["count"] != float64(3) || data["message"] != "done" {
			t.Errorf("Data = %v, want map with count=3 message=done", resp.Data)
		}
	})

	t.Run("typed data keeps its contract shape", func(t *testing.T) {
		r, w := newTestRequest(http.MethodPost, "/api/v1/thing")
		RespondSuccess(w, r, "ignored for typed data", struct {
			Count int `json:"count"`
		}{Count: 3})

		var resp APIResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		data, ok := resp.Data.(map[string]interface{})
		if !resp.OK || !ok || data["count"] != float64(3) || data["message"] != nil {
			t.Errorf("Data = %v, want typed count only", resp.Data)
		}
	})

	t.Run(".txt extension responds with plain message", func(t *testing.T) {
		r, w := newTestRequest(http.MethodPost, "/api/v1/thing.txt")
		RespondSuccess(w, r, "saved")
		if strings.TrimSpace(w.Body.String()) != "OK: saved" {
			t.Errorf("body = %q, want %q", w.Body.String(), "OK: saved")
		}
	})
}

// TestRespondCreated covers the 201 envelope including the ID field, which
// distinguishes it from RespondSuccess.
func TestRespondCreated(t *testing.T) {
	r, w := newTestRequest(http.MethodPost, "/api/v1/thing")
	RespondCreated(w, r, "created", "item_123", map[string]interface{}{"name": "x"})

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", w.Code)
	}
	var resp APIResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	data, ok := resp.Data.(map[string]interface{})
	if !ok || data["id"] != "item_123" || !resp.OK || data["message"] != "created" || data["name"] != "x" {
		t.Errorf("resp = %+v, want Data.id=item_123 OK=true Data.message=created Data.name=x", resp)
	}
}

// TestRespondData covers the canonical JSON success envelope and text output,
// including nil payloads.
func TestRespondData(t *testing.T) {
	t.Run("returns the canonical JSON envelope", func(t *testing.T) {
		r, w := newTestRequest(http.MethodGet, "/api/v1/thing")
		RespondData(w, r, map[string]interface{}{"a": float64(1)})

		var got APIResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		data, ok := got.Data.(map[string]interface{})
		if !got.OK || !ok || data["a"] != float64(1) {
			t.Errorf("got = %+v, want ok=true and data.a=1", got)
		}
	})

	t.Run("nil payload is present in the envelope", func(t *testing.T) {
		r, w := newTestRequest(http.MethodGet, "/api/v1/thing")
		RespondData(w, r, nil)
		var got map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got["ok"] != true || got["data"] != nil {
			t.Errorf("body = %q, want ok=true and data=null", w.Body.String())
		}
	})
}

func TestRespondNegotiatedDataUsesSuccessEnvelope(t *testing.T) {
	t.Run("wraps JSON payload", func(t *testing.T) {
		r, w := newTestRequest(http.MethodGet, "/api/v1/thing")
		RespondNegotiatedData(w, r, http.StatusAccepted, map[string]string{"state": "ready"})
		var got map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		data, ok := got["data"].(map[string]interface{})
		if got["ok"] != true || !ok || data["state"] != "ready" {
			t.Errorf("body = %s, want canonical success envelope", w.Body.String())
		}
	})

	t.Run("preserves text and no content responses", func(t *testing.T) {
		r, w := newTestRequest(http.MethodGet, "/api/v1/thing.txt")
		RespondNegotiatedData(w, r, http.StatusOK, "ready")
		if w.Body.String() != "ready\n" {
			t.Errorf("text body = %q, want serialized text with trailing newline", w.Body.String())
		}
		r, w = newTestRequest(http.MethodGet, "/api/v1/thing")
		RespondNegotiatedData(w, r, http.StatusNoContent, map[string]string{"state": "ready"})
		if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
			t.Errorf("204 response = %d %q, want empty body", w.Code, w.Body.String())
		}
		for _, path := range []string{"/api/v1/thing", "/api/v1/thing.txt"} {
			r, w = newTestRequest(http.MethodGet, path)
			r.Header.Set("Accept", "text/plain")
			RespondNegotiatedData(w, r, http.StatusNoContent, map[string]string{"state": "ready"})
			if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
				t.Errorf("204 text response for %s = %d %q, want empty body", path, w.Code, w.Body.String())
			}
		}
	})
}

func TestWriteJSONEnvelopesDirectSuccessResponses(t *testing.T) {
	_, w := newTestRequest(http.MethodGet, "/api/v1/thing")
	writeJSON(w, http.StatusOK, map[string]string{"state": "ready"})
	var got map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	data, ok := got["data"].(map[string]interface{})
	if got["ok"] != true || !ok || data["state"] != "ready" {
		t.Errorf("body = %s, want canonical success envelope", w.Body.String())
	}
}

// TestRespondPaginated covers the page-count math, including the boundary
// where total is an exact multiple of limit vs. not, and zero-result sets.
func TestRespondPaginated(t *testing.T) {
	tests := []struct {
		name      string
		page      int
		limit     int
		total     int
		wantPages int
	}{
		{"exact multiple", 1, 10, 20, 2},
		{"remainder rounds up", 1, 10, 21, 3},
		{"zero total", 1, 10, 0, 0},
		{"single item", 1, 10, 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, w := newTestRequest(http.MethodGet, "/api/v1/things")
			RespondPaginated(w, r, []int{}, tt.page, tt.limit, tt.total)

			var resp PaginatedResponse
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if resp.Pagination.Pages != tt.wantPages {
				t.Errorf("Pages = %d, want %d", resp.Pagination.Pages, tt.wantPages)
			}
			if resp.Pagination.Total != tt.total || resp.Pagination.Page != tt.page || resp.Pagination.Limit != tt.limit {
				t.Errorf("Pagination = %+v, want Page=%d Limit=%d Total=%d", resp.Pagination, tt.page, tt.limit, tt.total)
			}
		})
	}

	t.Run("limit of zero uses the default", func(t *testing.T) {
		r, w := newTestRequest(http.MethodGet, "/api/v1/things")
		RespondPaginated(w, r, []int{}, 1, 0, 5)
		var response PaginatedResponse
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.Pagination.Limit != 250 || response.Pagination.Pages != 1 {
			t.Fatalf("pagination = %+v, want default limit 250 and one page", response.Pagination)
		}
	})
}

// TestShouldRespondText exercises the two independent triggers (.txt
// extension, Accept header) and confirms neither false-positives on a
// normal JSON request.
func TestShouldRespondText(t *testing.T) {
	tests := []struct {
		name   string
		target string
		accept string
		want   bool
	}{
		{"plain json request", "/api/v1/weather", "application/json", false},
		{"txt extension", "/api/v1/weather.txt", "", true},
		{"accept text/plain", "/api/v1/weather", "text/plain", true},
		{"accept text/plain with charset", "/api/v1/weather", "text/plain; charset=utf-8", true},
		{"no accept header at all", "/api/v1/weather", "", false},
		{"unrelated extension", "/api/v1/weather.json", "", false},
		{"json beats plain", "/api/v1/weather", "application/json, text/plain", false},
		{"q zero plain is ignored", "/api/v1/weather", "text/plain;q=0", false},
		{"application jsonp is not json", "/api/v1/weather", "application/jsonp", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := newTestRequest(http.MethodGet, tt.target)
			r.Header.Set("User-Agent", "Mozilla/5.0 Chrome/120")
			if tt.accept != "" {
				r.Header.Set("Accept", tt.accept)
			}
			if got := shouldRespondText(r); got != tt.want {
				t.Errorf("shouldRespondText(%s, Accept=%q) = %v, want %v", tt.target, tt.accept, got, tt.want)
			}
		})
	}
	textBrowser := httptest.NewRequest(http.MethodGet, "/api/v1/weather", nil)
	textBrowser.Header.Set("User-Agent", "Lynx/2.9")
	textBrowser.Header.Set("Accept", "text/html")
	if !shouldRespondText(textBrowser) {
		t.Error("text browser API request = JSON, want plain text when Accept is not an API explicit choice")
	}
}

// TestHasTextExtension_SurvivesURLNormalize verifies the .txt signal still
// reaches the handler after URLNormalizeMiddleware strips the suffix for
// routing, and that a non-.txt request stays false even when the recorded
// signal is explicitly absent.
func TestHasTextExtension_SurvivesURLNormalize(t *testing.T) {
	r, _ := newTestRequest(http.MethodGet, "/api/v1/weather")
	r = r.WithContext(reqctx.SetValue(r.Context(), middleware.TextRequestKey, true))

	if got := hasTextExtension(r); !got {
		t.Error("hasTextExtension = false, want true for a recorded .txt request")
	}

	plain, _ := newTestRequest(http.MethodGet, "/api/v1/weather")
	if got := hasTextExtension(plain); got {
		t.Error("hasTextExtension = true, want false for a plain request")
	}
}

// TestWantsJSON exercises each independent trigger (Accept header, ?format=json,
// /api/ prefix, this project's own CLI) and the precedence between them,
// including the AI.md requirements rule that non-interactive HTTP tools receive
// plain text rather than JSON.
func TestWantsJSON(t *testing.T) {
	tests := []struct {
		name      string
		target    string
		accept    string
		userAgent string
		want      bool
	}{
		{"explicit accept json", "/dashboard", "application/json", "", true},
		{"q zero json is not explicit", "/dashboard", "application/json;q=0", "", false},
		{"format query param", "/dashboard?format=json", "", "", true},
		{"api prefix defaults to json", "/api/v1/weather", "", "Mozilla/5.0", true},
		{"our cli always json", "/dashboard", "", "wthr-cli/1.0", true},
		{"curl gets text not json", "/dashboard", "", "curl/8.0", false},
		{"wget gets text not json", "/dashboard", "", "Wget/1.21", false},
		{"httpie gets text not json", "/dashboard", "", "HTTPie/3.2", false},
		{"curl on api route gets text", "/api/v1/weather", "", "curl/8.0", false},
		{"curl explicitly wants html", "/dashboard", "text/html", "curl/8.0", false},
		{"plain browser request", "/dashboard", "text/html", "Mozilla/5.0", false},
		{"text browser gets API text by default", "/api/v1/weather", "text/html", "Lynx/2.9", false},
		{"no headers at all", "/dashboard", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := newTestRequest(http.MethodGet, tt.target)
			if tt.accept != "" {
				r.Header.Set("Accept", tt.accept)
			}
			if tt.userAgent != "" {
				r.Header.Set("User-Agent", tt.userAgent)
			}
			if got := WantsJSON(r); got != tt.want {
				t.Errorf("WantsJSON(target=%s, Accept=%q, UA=%q) = %v, want %v", tt.target, tt.accept, tt.userAgent, got, tt.want)
			}
		})
	}
}

// TestNegotiateResponse covers the three-way branch (text/JSON/HTML).
func TestNegotiateResponse(t *testing.T) {
	t.Run("text branch", func(t *testing.T) {
		r, w := newTestRequest(http.MethodGet, "/page.txt")
		NegotiateResponse(w, r, "page.tmpl", map[string]interface{}{"X": 1})
		if !strings.Contains(w.Body.String(), "X: 1") {
			t.Errorf("body = %q, want a key: value line for X", w.Body.String())
		}
	})

	t.Run("json branch", func(t *testing.T) {
		r, w := newTestRequest(http.MethodGet, "/api/v1/page")
		NegotiateResponse(w, r, "page.tmpl", map[string]interface{}{"X": 1})
		var got map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v; body=%s", err, w.Body.String())
		}
		data, ok := got["data"].(map[string]interface{})
		if got["ok"] != true || !ok || data["X"] != float64(1) {
			t.Errorf("got = %v, want X=1 in success envelope data", got)
		}
	})

	t.Run("html branch renders registered template", func(t *testing.T) {
		previousRenderer := middleware.RenderHTML
		var rendered map[string]interface{}
		middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
			rendered = data
			w.WriteHeader(status)
		}
		t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
		r, w := newTestRequest(http.MethodGet, "/dashboard")
		r.Header.Set("Accept", "text/html")
		NegotiateResponse(w, r, "page.tmpl", map[string]interface{}{"X": 1})
		if w.Code != http.StatusOK || rendered["X"] != 1 {
			t.Fatalf("HTML response status=%d data=%#v", w.Code, rendered)
		}
		if _, exists := rendered["user_notifications_available"]; exists {
			t.Error("guest HTML context received regular-user notification data")
		}
	})
}

// TestNegotiateErrorResponse mirrors TestNegotiateResponse but for the error
// path, and additionally verifies the HTML branch injects Error/ErrorCode
// into the template data (including when the caller passes nil data).
func TestNegotiateErrorResponse(t *testing.T) {
	t.Run("text branch delegates to RespondError", func(t *testing.T) {
		r, w := newTestRequest(http.MethodGet, "/page.txt")
		NegotiateErrorResponse(w, r, http.StatusBadRequest, "page.tmpl", ErrInvalidInput, Translate(r, "errors.validation_failed"), nil)
		if !strings.Contains(w.Body.String(), Translate(r, "errors.validation_failed")) {
			t.Errorf("body = %q, want localized validation message", w.Body.String())
		}
	})

	t.Run("json branch delegates to RespondError", func(t *testing.T) {
		r, w := newTestRequest(http.MethodGet, "/api/v1/page")
		NegotiateErrorResponse(w, r, http.StatusNotFound, "page.tmpl", ErrNotFound, Translate(r, "error.not_found"), nil)
		var resp ErrorResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Error != ErrNotFound || resp.Message != Translate(r, "error.not_found") {
			t.Errorf("resp = %+v, want localized not-found message", resp)
		}
	})

	t.Run("html branch with nil data does not panic and injects error fields", func(t *testing.T) {
		previousRenderer := middleware.RenderHTML
		var rendered map[string]interface{}
		middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
			rendered = data
			w.WriteHeader(status)
		}
		t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
		r, w := newTestRequest(http.MethodGet, "/dashboard")
		r.Header.Set("Accept", "text/html")
		NegotiateErrorResponse(w, r, http.StatusBadRequest, "page.tmpl", ErrInvalidInput, "bad", nil)
		if w.Code != http.StatusBadRequest || rendered["Error"] != "bad" || rendered["ErrorCode"] != ErrInvalidInput {
			t.Fatalf("HTML response status=%d data=%#v", w.Code, rendered)
		}
	})
}

// TestErrorHelperWrappers table-drives every thin wrapper (BadRequest,
// InvalidInput, NotFound, ...) to confirm each produces the documented
// status code and error code - these are what handlers actually call, so a
// wiring mistake here (e.g. Forbidden returning 401 instead of 403) would
// silently break every caller.
func TestErrorHelperWrappers(t *testing.T) {
	tests := []struct {
		name       string
		call       func(w http.ResponseWriter, r *http.Request)
		wantStatus int
		wantCode   string
	}{
		{"BadRequest", func(w http.ResponseWriter, r *http.Request) { BadRequest(w, r, "m") }, http.StatusBadRequest, ErrBadRequest},
		{"InvalidInput", func(w http.ResponseWriter, r *http.Request) { InvalidInput(w, r, "m") }, http.StatusBadRequest, ErrInvalidInput},
		{"NotFound", func(w http.ResponseWriter, r *http.Request) { NotFound(w, r, "m") }, http.StatusNotFound, ErrNotFound},
		{"Unauthorized", func(w http.ResponseWriter, r *http.Request) { Unauthorized(w, r, "m") }, http.StatusUnauthorized, ErrUnauthorized},
		{"Forbidden", func(w http.ResponseWriter, r *http.Request) { Forbidden(w, r, "m") }, http.StatusForbidden, ErrForbidden},
		{"Conflict", func(w http.ResponseWriter, r *http.Request) { Conflict(w, r, "m") }, http.StatusConflict, ErrConflict},
		{"InternalError", func(w http.ResponseWriter, r *http.Request) { InternalError(w, r, "m") }, http.StatusInternalServerError, ErrInternal},
		{"ValidationFailed", func(w http.ResponseWriter, r *http.Request) { ValidationFailed(w, r, "m", nil) }, http.StatusBadRequest, ErrValidationFailed},
		{"RateLimited", func(w http.ResponseWriter, r *http.Request) { RateLimited(w, r, "m") }, http.StatusTooManyRequests, ErrRateLimited},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, w := newTestRequest(http.MethodGet, "/api/v1/thing")
			tt.call(w, r)

			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
			var resp ErrorResponse
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if resp.Error != tt.wantCode {
				t.Errorf("Error = %q, want %q", resp.Error, tt.wantCode)
			}
		})
	}
}

func TestInternalErrorCauseHidesUnderlyingError(t *testing.T) {
	r, w := newTestRequest(http.MethodGet, "/api/v1/test")
	cause := errors.New("database password=hidden internal.db:5432")

	InternalErrorCause(w, r, "load test data", cause)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusInternalServerError)
	}
	var response ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if response.Error != ErrInternal {
		t.Errorf("error = %q, want %q", response.Error, ErrInternal)
	}
	if strings.Contains(response.Message, "hidden") || strings.Contains(response.Message, "internal.db") {
		t.Errorf("response exposed internal error details: %q", response.Message)
	}
	if response.Details != nil {
		t.Errorf("internal error response exposed details: %#v", response.Details)
	}
}
