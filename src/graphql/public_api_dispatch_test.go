package graphql

import "testing"

func TestPublicAPIError(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantCode   string
		wantStatus int
		wantError  string
	}{
		{"preserves explicit fields", 422, `{"error":"BAD_LOCATION","message":"unknown location"}`, "BAD_LOCATION", 422, "unknown location"},
		{"status fallback and default message", 401, `{}`, "UNAUTHORIZED", 401, "Unauthorized"},
		{"server error fallback", 503, `{"message":"try later"}`, "INTERNAL_ERROR", 503, "try later"},
		{"client error fallback", 409, `{"error":"","message":""}`, "REQUEST_FAILED", 409, "Conflict"},
		{"invalid JSON", 502, `not json`, "", 0, "public API request failed with HTTP 502"},
		{"empty body", 404, ``, "", 0, "public API request failed with HTTP 404"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := publicAPIError(tt.status, []byte(tt.body))
			if err == nil {
				t.Fatal("publicAPIError() returned nil")
			}
			if tt.wantCode == "" {
				if got := err.Error(); got != tt.wantError {
					t.Fatalf("error = %q, want %q", got, tt.wantError)
				}
				return
			}
			failure, ok := err.(*RESTFailure)
			if !ok {
				t.Fatalf("error type = %T, want *RESTFailure", err)
			}
			if failure.Code != tt.wantCode || failure.Status != tt.wantStatus || failure.Error() != tt.wantError {
				t.Errorf("failure = {Code:%q Status:%d Error:%q}, want {Code:%q Status:%d Error:%q}", failure.Code, failure.Status, failure.Error(), tt.wantCode, tt.wantStatus, tt.wantError)
			}
		})
	}
}
