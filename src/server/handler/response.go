package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"github.com/webappsgo/wthr/src/common/httputil"
	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"

	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/util"
)

// APIResponse represents a standardized action response per AI.md requirements
// Canonical shape: {"ok": true, "data": {"id": "...", "message": "..."}}
type APIResponse struct {
	// Always true for successful actions
	OK bool `json:"ok"`
	// Response payload; carries id/message and any extra fields
	Data interface{} `json:"data"`
}

// ErrorResponse represents a standardized error response per AI.md requirements
// Canonical shape: {"ok": false, "error": "CODE", "message": "...", "details": {}}
// The HTTP status code carries the status; it is never duplicated in the body.
type ErrorResponse struct {
	// Always false for errors
	OK bool `json:"ok"`
	// Machine-readable error code (UPPER_SNAKE_CASE, e.g. INVALID_INPUT, NOT_FOUND)
	Error string `json:"error"`
	// Human-readable, user-safe explanation
	Message string `json:"message"`
	// Additional error context (validation errors, field names)
	Details map[string]interface{} `json:"details,omitempty"`
}

// PaginatedResponse represents a paginated API response per AI.md requirements
type PaginatedResponse struct {
	OK         bool        `json:"ok"`
	Data       interface{} `json:"data"`
	Pagination Pagination  `json:"pagination"`
}

// Pagination contains pagination metadata per AI.md requirements
type Pagination struct {
	Page  int `json:"page"`
	Limit int `json:"limit"`
	Total int `json:"total"`
	Pages int `json:"pages"`
}

// Common error codes per AI.md requirements
const (
	// Client errors (4xx)
	ErrInvalidInput     = "INVALID_INPUT"
	ErrNotFound         = "NOT_FOUND"
	ErrUnauthorized     = "UNAUTHORIZED"
	ErrForbidden        = "FORBIDDEN"
	ErrConflict         = "CONFLICT"
	ErrValidationFailed = "VALIDATION_FAILED"
	ErrRateLimited      = "RATE_LIMITED"
	ErrBadRequest       = "BAD_REQUEST"
	ErrMethodNotAllowed = "METHOD_NOT_ALLOWED"

	// Server errors (5xx)
	ErrInternal        = "INTERNAL_ERROR"
	ErrServiceUnavail  = "SERVICE_UNAVAILABLE"
	ErrDatabaseError   = "DATABASE_ERROR"
	ErrExternalService = "EXTERNAL_SERVICE_ERROR"
)

// writeJSON writes v as a JSON response body with the given status code.
func writeJSON(w http.ResponseWriter, status int, v interface{}, language ...string) {
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	if status >= http.StatusOK && status < http.StatusMultipleChoices && !isSuccessEnvelope(v) {
		v = APIResponse{OK: true, Data: v}
	}
	writeJSONBody(w, status, v, responseLanguage(language))
}

// writeJSONRaw writes a JSON body without the standard API envelope for
// protocol-specific endpoints such as health checks.
func writeJSONRaw(w http.ResponseWriter, status int, v interface{}, language ...string) {
	writeJSONBody(w, status, v, responseLanguage(language))
}

func responseLanguage(languages []string) string {
	if len(languages) > 0 && languages[0] != "" {
		return languages[0]
	}
	return "en"
}

func writeJSONBody(w http.ResponseWriter, status int, v interface{}, language string) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		message := "errors.common.internal_error"
		if instance := i18n.GetGlobalI18n(); instance != nil {
			message = instance.T(language, message)
		}
		fallback, marshalErr := json.Marshal(ErrorResponse{OK: false, Error: ErrInternal, Message: message})
		if marshalErr != nil {
			fallback = []byte(`{"ok":false,"error":"INTERNAL_ERROR","message":"errors.common.internal_error"}`)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write(append(fallback, '\n'))
		return
	}
	data = append(data, '\n')
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// writeText writes a plain-text response body with the given status code.
func writeText(w http.ResponseWriter, status int, format string, args ...interface{}) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, format, args...)
}

// PublicTemplateData builds trusted template context for public and account
// pages, including the signed-in user's owner-scoped notification preview.
func PublicTemplateData(r *http.Request, data map[string]interface{}) map[string]interface{} {
	templateData := util.TemplateData(r, data)
	applyRequestTemplateFormatters(r, templateData)
	templateData["AdminSignedIn"] = AdminID(r) > 0
	if _, alreadyEnriched := templateData["user_notifications_available"]; !alreadyEnriched {
		addUserNotificationPreview(r, templateData)
	}
	return templateData
}

func applyRequestTemplateFormatters(r *http.Request, data map[string]interface{}) {
	data["formatTimestamp"] = func(value interface{}, kind string) string {
		return util.FormatTimestampValue(r, value, kind)
	}
}

// RespondError sends a standardized error response per AI.md requirements
// Format: {"ok": false, "error": "ERROR_CODE", "message": Translate(r, "errors.server.human_readable_message"), "details": {}}
func RespondError(w http.ResponseWriter, r *http.Request, status int, code string, message string, details ...map[string]interface{}) {
	instance := i18n.GetGlobalI18n()
	if instance == nil || !instance.IsTranslationValue(Lang(r), message) {
		message = Translate(r, apiErrorMessageKey(code))
	}
	// AI.md requirements: Support .txt extension for text responses
	if shouldRespondText(r) {
		writeText(w, status, "ERROR: %s: %s\n", code, message)
		return
	}

	response := ErrorResponse{
		OK:      false,
		Error:   code,
		Message: message,
	}

	// Add details if provided
	if len(details) > 0 {
		response.Details = details[0]
	}

	writeJSON(w, status, response, Lang(r))
}

func writeTranslatedAPIError(w http.ResponseWriter, r *http.Request, status int, key string) {
	if key == "" {
		switch status {
		case http.StatusBadRequest:
			key = "errors.invalid_request"
		case http.StatusUnauthorized:
			key = "errors.auth.account_unavailable"
		case http.StatusForbidden:
			key = "errors.forbidden"
		case http.StatusNotFound:
			key = "error.not_found"
		case http.StatusConflict:
			key = "errors.invalid_request"
		default:
			key = "errors.common.internal_error"
		}
	}
	code := ErrInternal
	switch status {
	case http.StatusBadRequest:
		code = ErrBadRequest
	case http.StatusUnprocessableEntity:
		code = ErrValidationFailed
	case http.StatusUnauthorized:
		code = ErrUnauthorized
	case http.StatusForbidden:
		code = ErrForbidden
	case http.StatusNotFound:
		code = ErrNotFound
	case http.StatusConflict:
		code = ErrConflict
	case http.StatusServiceUnavailable:
		code = ErrServiceUnavail
	}
	RespondError(w, r, status, code, Translate(r, key))
}

func apiErrorMessageKey(code string) string {
	switch code {
	case ErrUnauthorized:
		return "errors.auth.account_unavailable"
	case ErrNotFound:
		return "error.not_found"
	case ErrServiceUnavail:
		return "errors.service_unavailable"
	case ErrInternal, ErrDatabaseError, ErrExternalService:
		return "errors.common.internal_error"
	case ErrInvalidInput, ErrValidationFailed:
		return "errors.validation_failed"
	default:
		return "errors.invalid_request"
	}
}

// RespondSuccess sends a standardized action success response per AI.md requirements
// Format: {"ok": true, "data": {"message": Translate(r, "errors.common.item_created")}}
func RespondSuccess(w http.ResponseWriter, r *http.Request, message string, data ...interface{}) {
	// AI.md requirements: Support .txt extension for text responses
	payload := map[string]interface{}{}
	if len(data) > 0 && data[0] != nil {
		values, ok := data[0].(map[string]interface{})
		if !ok {
			RespondSuccessData(w, r, data[0])
			return
		}
		for k, v := range values {
			payload[k] = v
		}
	}
	if message != "" {
		payload["message"] = message
	}

	if shouldRespondText(r) {
		writeTextData(w, r, http.StatusOK, payload)
		return
	}

	writeJSON(w, http.StatusOK, APIResponse{OK: true, Data: payload}, Lang(r))
}

// RespondSuccessData sends a typed success payload using the canonical API envelope.
func RespondSuccessData(w http.ResponseWriter, r *http.Request, data interface{}) {
	if shouldRespondText(r) {
		writeTextData(w, r, http.StatusOK, data)
		return
	}
	writeJSON(w, http.StatusOK, APIResponse{OK: true, Data: data}, Lang(r))
}

// RespondCreated sends a standardized response for resource creation per AI.md requirements
// Format: {"ok": true, "data": {"id": "item_123", "message": Translate(r, "errors.common.item_created")}}
func RespondCreated(w http.ResponseWriter, r *http.Request, message string, id string, data ...interface{}) {
	// AI.md requirements: Support .txt extension for text responses
	payload := map[string]interface{}{}
	if len(data) > 0 && data[0] != nil {
		values, ok := data[0].(map[string]interface{})
		if !ok {
			RespondCreatedData(w, r, data[0])
			return
		}
		for k, v := range values {
			payload[k] = v
		}
	}
	if id != "" {
		payload["id"] = id
	}
	if message != "" {
		payload["message"] = message
	}

	if shouldRespondText(r) {
		writeTextData(w, r, http.StatusCreated, payload)
		return
	}

	writeJSON(w, http.StatusCreated, APIResponse{OK: true, Data: payload}, Lang(r))
}

// RespondCreatedData sends a typed resource-creation payload.
func RespondCreatedData(w http.ResponseWriter, r *http.Request, data interface{}) {
	if shouldRespondText(r) {
		writeTextData(w, r, http.StatusCreated, data)
		return
	}
	writeJSON(w, http.StatusCreated, APIResponse{OK: true, Data: data}, Lang(r))
}

// RespondData sends a data response in the canonical success envelope.
func RespondData(w http.ResponseWriter, r *http.Request, data interface{}) {
	if shouldRespondText(r) {
		writeTextData(w, r, http.StatusOK, data)
		return
	}

	writeJSON(w, http.StatusOK, APIResponse{OK: true, Data: data}, Lang(r))
}

// RespondNegotiatedData writes negotiated text or JSON, wrapping non-exempt
// JSON success payloads in the canonical API envelope.
func RespondNegotiatedData(w http.ResponseWriter, r *http.Request, status int, data interface{}) {
	if shouldRespondText(r) {
		writeTextData(w, r, status, data)
		return
	}

	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	if status >= http.StatusOK && status < http.StatusMultipleChoices && !isSuccessEnvelope(data) {
		data = APIResponse{OK: true, Data: data}
	}
	writeJSON(w, status, data, Lang(r))
}

func isSuccessEnvelope(data interface{}) bool {
	encoded, err := json.Marshal(data)
	if err != nil {
		return false
	}
	var envelope struct {
		OK   *bool           `json:"ok"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		return false
	}
	return envelope.OK != nil && *envelope.OK && envelope.Data != nil
}

// RespondPaginated sends a paginated response per AI.md requirements
// Format: {"data": [...], "pagination": {"page": 1, "limit": 250, "total": 1000, "pages": 4}}
func RespondPaginated(w http.ResponseWriter, r *http.Request, data interface{}, page, limit, total int) {
	if limit <= 0 {
		limit = 250
	}
	pages := total / limit
	if total%limit != 0 {
		pages++
	}

	// AI.md requirements: Support .txt extension for text responses
	if shouldRespondText(r) {
		writeTextData(w, r, http.StatusOK, data)
		return
	}

	response := PaginatedResponse{
		OK:   true,
		Data: data,
		Pagination: Pagination{
			Page:  page,
			Limit: limit,
			Total: total,
			Pages: pages,
		},
	}

	writeJSON(w, http.StatusOK, response, Lang(r))
}

// shouldRespondText checks if the request wants a text response per AI.md requirements.
// Order: .txt extension, then an explicit Accept: application/json (which always
// wins), then on frontend routes an explicit text/html, then Accept: text/plain,
// and finally, on /api/ routes only, a non-interactive HTTP tool that sent no
// explicit Accept preference.
func shouldRespondText(r *http.Request) bool {
	if hasTextExtension(r) {
		return true
	}
	accept := r.Header.Get("Accept")
	if acceptsExplicit(accept, "application/json") {
		return false
	}
	isAPI := strings.HasPrefix(r.URL.Path, "/api/")
	if !isAPI && acceptsExplicit(accept, "text/html") {
		return false
	}
	if acceptsExplicit(accept, "text/plain") {
		return true
	}
	return isAPI && (isHTTPTool(r) || isTextBrowser(r)) && !isOurCLIClient(r)
}

// hasTextExtension reports whether the route was requested with the .txt
// extension, the highest-priority signal in the AI.md requirements API chain.
// URLNormalizeMiddleware strips that suffix before the handler runs, so the
// recorded signal in the request context is authoritative when present; the
// path is only consulted for requests that never passed through middleware.
func hasTextExtension(r *http.Request) bool {
	if requested, ok := reqctx.GetValue(r.Context(), middleware.TextRequestKey); ok {
		return requested.(bool)
	}
	return filepath.Ext(r.URL.Path) == ".txt"
}

// acceptsPlainText reports whether the client asked for text/plain via Accept.
func acceptsPlainText(r *http.Request) bool {
	return acceptsExplicit(r.Header.Get("Accept"), "text/plain")
}

// acceptsExplicit matches one exact Accept media type with a positive quality.
func acceptsExplicit(accept, mediaType string) bool {
	for _, part := range strings.Split(accept, ",") {
		matchedType, params, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil || !strings.EqualFold(matchedType, mediaType) {
			continue
		}
		if quality, ok := params["q"]; ok {
			value, err := strconv.ParseFloat(quality, 64)
			if err != nil || value <= 0 || value > 1 {
				continue
			}
		}
		return true
	}
	return false
}

// isOurCLIClient reports whether the request came from this project's own CLI,
// which per AI.md requirements always receives JSON and renders it itself.
func isOurCLIClient(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("User-Agent"), "wthr-cli/")
}

// isTextBrowser reports whether the request came from a text-mode browser,
// which per AI.md requirements receives regular no-JS HTML.
func isTextBrowser(r *http.Request) bool {
	return httputil.IsTextBrowser(r)
}

// isHTTPTool reports whether the request came from a recognized non-interactive
// HTTP tool, which AI.md sends formatted text rather than HTML.
func isHTTPTool(r *http.Request) bool {
	return httputil.IsHTTPTool(r)
}

// WantsJSON checks if the request wants JSON response per AI.md requirements
// Content negotiation: Accept: application/json returns JSON, otherwise HTML
func WantsJSON(r *http.Request) bool {
	accept := r.Header.Get("Accept")

	// Explicit JSON request
	if acceptsExplicit(accept, "application/json") {
		return true
	}

	// Check query parameter ?format=json
	if r.URL.Query().Get("format") == "json" {
		return true
	}

	// This project's own CLI receives JSON and renders it itself
	if isOurCLIClient(r) {
		return true
	}

	// API routes default to JSON once .txt, Accept: text/plain and
	// non-interactive clients have been ruled out by shouldRespondText
	if strings.HasPrefix(r.URL.Path, "/api/") && !isHTTPTool(r) && !isTextBrowser(r) {
		return true
	}

	// Frontend routes never hand JSON to curl/wget/httpie — AI.md requirements
	// gives non-interactive HTTP tools formatted plain text instead
	return false
}

// NegotiateResponse returns JSON or HTML based on Accept header
// AI.md requirements: Content negotiation for all routes
func NegotiateResponse(w http.ResponseWriter, r *http.Request, htmlTemplate string, data map[string]interface{}) {
	if shouldRespondText(r) {
		RespondNegotiatedData(w, r, http.StatusOK, data)
		return
	}
	if WantsJSON(r) {
		RespondData(w, r, data)
		return
	}
	// AI.md requirements: API routes are always JSON, never HTML — no template
	// is ever registered for an /api/ path, so a non-interactive client
	// (isHTTPTool) hitting an /api/ route must still get JSON here, not
	// fall through to the HTML renderer below.
	if strings.HasPrefix(r.URL.Path, "/api/") {
		RespondNegotiatedData(w, r, http.StatusOK, data)
		return
	}
	// Templates including the shared public shell need the chrome and user preview.
	enriched := PublicTemplateData(r, data)
	middleware.RenderHTML(w, r, http.StatusOK, htmlTemplate, enriched)
}

// NegotiateErrorResponse returns JSON or HTML error based on Accept header
func NegotiateErrorResponse(w http.ResponseWriter, r *http.Request, status int, htmlTemplate string, errCode string, message string, data map[string]interface{}) {
	if shouldRespondText(r) {
		RespondError(w, r, status, errCode, message)
		return
	}
	if WantsJSON(r) {
		RespondError(w, r, status, errCode, message)
		return
	}
	// AI.md requirements: API routes are always JSON, never HTML — no template
	// is ever registered for an /api/ path, so a non-interactive client
	// (isHTTPTool) hitting an /api/ route must still get JSON here, not
	// fall through to the HTML renderer below.
	if strings.HasPrefix(r.URL.Path, "/api/") {
		RespondError(w, r, status, errCode, message)
		return
	}
	// Enrich first so the error page keeps the shared chrome keys, then layer the
	// error fields on top of the enriched copy instead of mutating the caller's map.
	enriched := PublicTemplateData(r, data)
	enriched["Error"] = message
	enriched["ErrorCode"] = errCode
	middleware.RenderHTML(w, r, status, htmlTemplate, enriched)
}

// Helper functions for common error scenarios

// BadRequest returns a 400 Bad Request error
func BadRequest(w http.ResponseWriter, r *http.Request, message string, details ...map[string]interface{}) {
	RespondError(w, r, http.StatusBadRequest, ErrBadRequest, message, details...)
}

// InvalidInput returns a 400 Invalid Input error
func InvalidInput(w http.ResponseWriter, r *http.Request, message string, details ...map[string]interface{}) {
	RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, message, details...)
}

// NotFound returns a 404 Not Found error
func NotFound(w http.ResponseWriter, r *http.Request, message string) {
	RespondError(w, r, http.StatusNotFound, ErrNotFound, message)
}

// Unauthorized returns a 401 Unauthorized error
func Unauthorized(w http.ResponseWriter, r *http.Request, message string) {
	RespondError(w, r, http.StatusUnauthorized, ErrUnauthorized, message)
}

// Forbidden returns a 403 Forbidden error
func Forbidden(w http.ResponseWriter, r *http.Request, message string) {
	RespondError(w, r, http.StatusForbidden, ErrForbidden, message)
}

// Conflict returns a 409 Conflict error
func Conflict(w http.ResponseWriter, r *http.Request, message string, details ...map[string]interface{}) {
	RespondError(w, r, http.StatusConflict, ErrConflict, message, details...)
}

// InternalError returns a 500 Internal Server Error
func InternalError(w http.ResponseWriter, r *http.Request, message string) {
	RespondError(w, r, http.StatusInternalServerError, ErrInternal, message)
}

// InternalErrorCause logs an operation and request identifier without exposing
// the underlying error, which may contain credentials or infrastructure details.
func InternalErrorCause(w http.ResponseWriter, r *http.Request, operation string, err error) {
	LogErrorCause(r, operation, err)
	InternalError(w, r, Translate(r, "errors.common.internal_error"))
}

// RespondErrorCause logs a failed operation and sends only a safe generic
// message while preserving the caller's status and machine-readable code.
func RespondErrorCause(w http.ResponseWriter, r *http.Request, status int, code, operation string, err error) {
	LogErrorCause(r, operation, err)
	RespondError(w, r, status, code, Translate(r, "errors.common.internal_error"))
}

// LogErrorCause records request context without emitting an error that may
// contain credentials, private addresses, or filesystem paths.
func LogErrorCause(r *http.Request, operation string, err error) {
	if err == nil {
		operation += " (cause unavailable)"
	}
	util.LogError("request_id=%s method=%s path=%s operation=%s failed", middleware.GetRequestID(r.Context()), r.Method, middleware.RedactOneShotTokenPath(r.URL.Path), operation)
}

// ValidationFailed returns a 400 Bad Request error (AI.md requirements:
// VALIDATION_FAILED maps to 400, not 422).
func ValidationFailed(w http.ResponseWriter, r *http.Request, message string, details map[string]interface{}) {
	RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, message, details)
}

// RespondValidationError exposes only a safe field name and generic rule code
// from configuration validation errors, never the validator's raw message.
func RespondValidationError(w http.ResponseWriter, r *http.Request, status int, code string, err error) {
	var details map[string]interface{}
	var validation config.ValidationError
	if errors.As(err, &validation) && validValidationField(validation.Field) {
		details = map[string]interface{}{"field": validation.Field, "rule": "invalid"}
	}
	RespondError(w, r, status, code, Translate(r, "errors.validation_failed"), details)
}

func validValidationField(field string) bool {
	if field == "" || len(field) > 80 {
		return false
	}
	for _, char := range field {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == '.' || char == '_' || char == '-' {
			continue
		}
		return false
	}
	return true
}

// RateLimited returns a 429 Rate Limited error
func RateLimited(w http.ResponseWriter, r *http.Request, message string) {
	RespondError(w, r, http.StatusTooManyRequests, ErrRateLimited, message)
}
