package middleware

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestPreferencesConsentGiven(t *testing.T) {
	consent := url.QueryEscape(`{"preferences":true}`)
	tests := []struct {
		name   string
		cookie string
		gpc    string
		want   bool
	}{
		{name: "accepted", cookie: consent, want: true},
		{name: "no consent", want: false},
		{name: "malformed", cookie: "invalid", want: false},
		{name: "GPC overrides consent", cookie: consent, gpc: "1", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.cookie != "" {
				r.AddCookie(&http.Cookie{Name: "cookie_consent", Value: tt.cookie})
			}
			if tt.gpc != "" {
				r.Header.Set("Sec-GPC", tt.gpc)
			}
			if got := PreferencesConsentGiven(r); got != tt.want {
				t.Errorf("PreferencesConsentGiven() = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestGlobalPrivacyControlExposesRequestFlag(t *testing.T) {
	handler := GlobalPrivacyControl(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !GPCOptOut(r) {
			t.Error("GPCOptOut() = false inside request with Sec-GPC: 1")
		}
		if _, err := r.Cookie("theme"); err == nil {
			t.Error("optional theme cookie remained available on a GPC request")
		}
		if _, err := r.Cookie("user_lat"); err == nil {
			t.Error("personal location cookie remained available on a GPC request")
		}
		if _, err := r.Cookie("weather_session"); err != nil {
			t.Error("required session cookie was removed on a GPC request")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/server/preferences", nil)
	req.Header.Set("Sec-GPC", "1")
	req.AddCookie(&http.Cookie{Name: "theme", Value: "light"})
	req.AddCookie(&http.Cookie{Name: "user_lat", Value: "51.5"})
	req.AddCookie(&http.Cookie{Name: "weather_session", Value: "session-id"})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNoContent)
	}
}

func TestGlobalPrivacyControlDoesNotMarkOrdinaryRequest(t *testing.T) {
	handler := GlobalPrivacyControl(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if GPCOptOut(r) {
			t.Error("GPCOptOut() = true without Sec-GPC: 1")
		}
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}
