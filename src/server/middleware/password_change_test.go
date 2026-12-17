package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBlockForcedPasswordChange(t *testing.T) {
	tests := []struct {
		name         string
		path         string
		method       string
		accept       string
		wantBlocked  bool
		wantStatus   int
		wantLocation string
	}{
		{name: "forced form allowed", path: forcedPasswordChangePath, method: http.MethodGet, accept: "text/html", wantStatus: http.StatusOK},
		{name: "forced form submission allowed", path: forcedPasswordChangePath, method: http.MethodPost, accept: "text/html", wantStatus: http.StatusOK},
		{name: "logout allowed", path: "/server/auth/logout", method: http.MethodPost, accept: "application/json", wantStatus: http.StatusOK},
		{name: "browser request redirected", path: "/server/settings", method: http.MethodGet, accept: "text/html", wantBlocked: true, wantStatus: http.StatusSeeOther, wantLocation: forcedPasswordChangePath},
		{name: "API request forbidden", path: "/api/v1/users", method: http.MethodGet, accept: "application/json", wantBlocked: true, wantStatus: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(tt.method, tt.path, nil)
			request.Header.Set("Accept", tt.accept)
			response := httptest.NewRecorder()
			blocked := BlockForcedPasswordChange(response, request)
			if blocked != tt.wantBlocked {
				t.Fatalf("blocked = %v, want %v", blocked, tt.wantBlocked)
			}
			if !blocked {
				response.WriteHeader(http.StatusOK)
			}
			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", response.Code, tt.wantStatus, response.Body.String())
			}
			if tt.wantLocation != "" && response.Header().Get("Location") != tt.wantLocation {
				t.Fatalf("Location = %q, want %q", response.Header().Get("Location"), tt.wantLocation)
			}
		})
	}
}
