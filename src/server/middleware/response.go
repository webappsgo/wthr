// Package middleware - canonical API error response writer per AI.md requirements
package middleware

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/webappsgo/wthr/src/util"
)

// bearerChallenge builds the RFC 6750 WWW-Authenticate value AI.md requirements
// requires on 401 and on token scope failures. invalid_token is only named
// for a token that was presented and rejected (invalid, expired, revoked).
func bearerChallenge(code string) string {
	base := fmt.Sprintf(`Bearer realm=%q`, util.ProjectName)
	switch code {
	case "TOKEN_INVALID", "TOKEN_EXPIRED", "TOKEN_REVOKED":
		return base + `, error="invalid_token"`
	case "FORBIDDEN":
		return base + `, error="insufficient_scope"`
	}
	return base
}

// BearerChallenge returns the RFC 6750 WWW-Authenticate value for a 401 or 403
// error code, for handlers that write their own error responses.
func BearerChallenge(code string) string {
	return bearerChallenge(code)
}

// writeAPIError writes the canonical error body from AI.md requirements:
// {"ok":false,"error":"CODE","message":"..."}. The HTTP status carries the
// status, so it is never duplicated in the body, and operational metadata
// belongs in headers (Retry-After) rather than ad-hoc top-level fields.
func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	writeAPIErrorDetails(w, status, code, message, nil)
}

func writeAPIErrorDetails(w http.ResponseWriter, status int, code, message string, details map[string]any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", bearerChallenge(code))
	}
	w.WriteHeader(status)
	body := map[string]any{
		"ok":      false,
		"error":   code,
		"message": message,
	}
	if len(details) > 0 {
		body["details"] = details
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return
	}
	data, err := sanitizePublicJSON(encoded, false)
	if err != nil {
		return
	}
	_, _ = w.Write(data)
}
