package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
)

type rateLimitConfigRequest struct {
	GlobalBurst                int `json:"global_burst"`
	StrictRequests             int `json:"strict_requests"`
	StrictWindow               int `json:"strict_window"`
	AuthFailuresRequests       int `json:"auth_failures_requests"`
	AuthFailuresWindow         int `json:"auth_failures_window"`
	AuthFailuresPrefixRequests int `json:"auth_failures_prefix_requests"`
	AuthFailuresGlobalRequests int `json:"auth_failures_global_requests"`
	ReadRequests               int `json:"read_requests"`
	ReadWindow                 int `json:"read_window"`
	WriteRequests              int `json:"write_requests"`
	WriteWindow                int `json:"write_window"`
	HealthRequests             int `json:"health_requests"`
	HealthWindow               int `json:"health_window"`
	FileUploadRequests         int `json:"file_upload_requests"`
	FileUploadWindow           int `json:"file_upload_window"`
}

func ShowAdminRateLimitPage(w http.ResponseWriter, r *http.Request) {
	current := config.GetGlobalConfig()
	if current == nil {
		var err error
		current, err = config.CurrentConfig()
		if err != nil {
			InternalErrorCause(w, r, "load rate limit configuration", err)
			return
		}
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_ratelimit.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title":             Translate(r, "admin.ratelimit.title"),
		"page":              "ratelimit",
		"rate_limit_config": rateLimitConfigView(current.Server.RateLimit),
	}))
}

// @Summary Read rate limit settings
// @Description Returns the current limits under data.settings.limit using the canonical limit.* configuration tree.
// @Tags Admin
// @Security BearerAuth
// @Success 200 {object} map[string]interface{} "Rate limit settings"
// @Failure 401 {object} map[string]interface{} "Authentication required"
// @Failure 500 {object} map[string]interface{} "Configuration unavailable"
// @Router /api/{api_version}/server/{admin_path}/security/ratelimit [get]
func GetRateLimitConfig(w http.ResponseWriter, r *http.Request) {
	current := config.GetGlobalConfig()
	if current == nil {
		var err error
		current, err = config.CurrentConfig()
		if err != nil {
			InternalErrorCause(w, r, "load rate limit configuration", err)
			return
		}
	}
	RespondSuccess(w, r, "", route.RateLimitSettingsResponse{Settings: rateLimitSettingsResponse(current.Server.RateLimit)})
}

func rateLimitSettingsResponse(c config.RateLimitConfig) struct {
	Limit route.AdminRateLimitSettings `json:"limit"`
} {
	return struct {
		Limit route.AdminRateLimitSettings `json:"limit"`
	}{Limit: route.AdminRateLimitSettings{
		GlobalBurst: c.GlobalBurst,
		Strict:      route.RateLimitSettings{Requests: c.Strict.Requests, Window: c.Strict.Window},
		AuthFailures: route.AuthFailuresRateLimitSettings{
			Requests: c.AuthFailures.Requests, Window: c.AuthFailures.Window,
			PrefixRequests: c.AuthFailures.PrefixRequests, GlobalRequests: c.AuthFailures.GlobalRequests,
		},
		FileUpload: route.RateLimitSettings{Requests: c.FileUpload.Requests, Window: c.FileUpload.Window},
		Read:       route.RateLimitSettings{Requests: c.Read.Requests, Window: c.Read.Window},
		Write:      route.RateLimitSettings{Requests: c.Write.Requests, Window: c.Write.Window},
		Health:     route.RateLimitSettings{Requests: c.Health.Requests, Window: c.Health.Window},
	}}
}

func rateLimitConfigView(c config.RateLimitConfig) map[string]interface{} {
	return map[string]interface{}{
		"limit.global_burst":                  c.GlobalBurst,
		"limit.strict.requests":               c.Strict.Requests,
		"limit.strict.window":                 c.Strict.Window,
		"limit.auth_failures.requests":        c.AuthFailures.Requests,
		"limit.auth_failures.window":          c.AuthFailures.Window,
		"limit.auth_failures.prefix_requests": c.AuthFailures.PrefixRequests,
		"limit.auth_failures.global_requests": c.AuthFailures.GlobalRequests,
		"limit.read.requests":                 c.Read.Requests,
		"limit.read.window":                   c.Read.Window,
		"limit.write.requests":                c.Write.Requests,
		"limit.write.window":                  c.Write.Window,
		"limit.health.requests":               c.Health.Requests,
		"limit.health.window":                 c.Health.Window,
		"limit.file_upload.requests":          c.FileUpload.Requests,
		"limit.file_upload.window":            c.FileUpload.Window,
	}
}

// @Summary Update rate limit settings
// @Description Applies a partial YAML-shaped limit object; form fields use the same full dotted limit.* keys. The updated configuration is returned under data.settings.limit.
// @Tags Admin
// @Accept json
// @Param body body map[string]interface{} true "Partial rate limit configuration under limit; omitted fields remain unchanged"
// @Security BearerAuth
// @Success 200 {object} map[string]interface{} "Updated rate limit settings"
// @Failure 400 {object} map[string]interface{} "Invalid or unknown limit field"
// @Failure 401 {object} map[string]interface{} "Authentication required"
// @Failure 422 {object} map[string]interface{} "Invalid rate limit value"
// @Router /api/{api_version}/server/{admin_path}/security/ratelimit [patch]
func UpdateRateLimitConfig(w http.ResponseWriter, r *http.Request) {
	current := config.GetGlobalConfig()
	if current == nil {
		var err error
		current, err = config.CurrentConfig()
		if err != nil {
			InternalErrorCause(w, r, "load rate limit configuration", err)
			return
		}
	}
	var next config.RateLimitConfig
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var err error
		next, err = applyRateLimitAPIRequest(r, current.Server.RateLimit)
		if err != nil {
			var apiErr *rateLimitAPIError
			if errors.As(err, &apiErr) {
				RespondError(w, r, apiErr.status, apiErr.code, apiErr.message)
			} else {
				RespondErrorCause(w, r, http.StatusInternalServerError, ErrInternal, "update rate limit settings", err)
			}
			return
		}
	} else {
		var req rateLimitConfigRequest
		if err := decodeRateLimitConfigForm(r, &req); err != nil {
			BadRequest(w, r, Translate(r, "errors.invalid_request"))
			return
		}
		var err error
		next, err = applyRateLimitConfigRequest(req)
		if err != nil {
			RespondValidationError(w, r, http.StatusBadRequest, ErrValidationFailed, err)
			return
		}
	}
	updated := *current
	updated.Server.RateLimit = next
	if err := config.SaveConfig(&updated); err != nil {
		InternalErrorCause(w, r, "save rate limit configuration", err)
		return
	}
	config.SetGlobalConfig(&updated)
	if r.Method == http.MethodPost {
		settingsPath := adminPagePath(r, "/security/ratelimit")
		http.Redirect(w, r, settingsPath, http.StatusSeeOther)
		return
	}
	requiresRestart := false
	RespondSuccess(w, r, "Rate limit settings saved and applied.", route.RateLimitSettingsResponse{
		Settings: rateLimitSettingsResponse(next), RequiresRestart: &requiresRestart,
	})
}

type rateLimitAPIError struct {
	status  int
	code    string
	message string
}

func (e *rateLimitAPIError) Error() string { return e.message }

func applyRateLimitAPIRequest(r *http.Request, current config.RateLimitConfig) (config.RateLimitConfig, error) {
	var body map[string]json.RawMessage
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&body); err != nil {
		return current, &rateLimitAPIError{http.StatusBadRequest, "INVALID_JSON", "Request body must be valid JSON"}
	}
	if body == nil {
		return current, &rateLimitAPIError{http.StatusBadRequest, "INVALID_JSON", "Request body must be a JSON object"}
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		return current, &rateLimitAPIError{http.StatusBadRequest, "INVALID_JSON", "Request body must contain one JSON object"}
	}

	updated := current
	allowedTop := map[string]bool{"limit": true}
	for key := range body {
		if !allowedTop[key] {
			return current, &rateLimitAPIError{http.StatusBadRequest, "UNKNOWN_FIELD", "Unknown rate limit field: " + key}
		}
	}
	var limitFields map[string]json.RawMessage
	if raw, ok := body["limit"]; ok {
		if err := json.Unmarshal(raw, &limitFields); err != nil || limitFields == nil {
			return current, rateLimitValidationError("limit must be an object")
		}
	}
	if limitFields == nil {
		return current, &rateLimitAPIError{http.StatusBadRequest, "INVALID_JSON", "Request body must include the limit object"}
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return current, &rateLimitAPIError{http.StatusBadRequest, "INVALID_JSON", "Request body must be valid JSON"}
	}
	var patch route.RateLimitSettingsPatch
	if err := json.Unmarshal(encoded, &patch); err != nil {
		return current, rateLimitValidationError("rate limit values must be integers")
	}
	allowedLimit := map[string]bool{"global_burst": true, "strict": true, "auth_failures": true, "file_upload": true, "read": true, "write": true, "health": true}
	for key := range limitFields {
		if !allowedLimit[key] {
			return current, &rateLimitAPIError{http.StatusBadRequest, "UNKNOWN_FIELD", "Unknown rate limit field: limit." + key}
		}
	}
	for _, field := range []struct {
		name    string
		allowed map[string]bool
	}{{"strict", rateLimitBucketFields()}, {"file_upload", rateLimitBucketFields()}, {"read", rateLimitBucketFields()}, {"write", rateLimitBucketFields()}, {"health", rateLimitBucketFields()}, {"auth_failures", rateLimitAuthFailureFields()}} {
		raw, exists := limitFields[field.name]
		if !exists {
			continue
		}
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(raw, &nested); err != nil || nested == nil {
			return current, rateLimitValidationError("limit." + field.name + " must be an object")
		}
		for key := range nested {
			if !field.allowed[key] {
				return current, &rateLimitAPIError{http.StatusBadRequest, "UNKNOWN_FIELD", "Unknown rate limit field: limit." + field.name + "." + key}
			}
		}
	}
	if patch.Limit != nil && patch.Limit.GlobalBurst != nil {
		updated.GlobalBurst = *patch.Limit.GlobalBurst
		if !validRateLimitCount(updated.GlobalBurst) {
			return current, rateLimitValidationError("limit.global_burst must be between 1 and 1,000,000")
		}
	}
	if patch.Limit != nil {
		for _, item := range []struct {
			name   string
			patch  *route.RateLimitSettingsPatchBucket
			target *config.RateLimitBucket
		}{{"strict", patch.Limit.Strict, &updated.Strict}, {"file_upload", patch.Limit.FileUpload, &updated.FileUpload}, {"read", patch.Limit.Read, &updated.Read}, {"write", patch.Limit.Write, &updated.Write}, {"health", patch.Limit.Health, &updated.Health}} {
			if item.patch == nil {
				continue
			}
			if item.patch.Requests != nil {
				item.target.Requests = *item.patch.Requests
				if !validRateLimitCount(item.target.Requests) {
					return current, rateLimitValidationError("limit." + item.name + ".requests must be an integer between 1 and 1,000,000")
				}
			}
			if item.patch.Window != nil {
				item.target.Window = *item.patch.Window
				if item.target.Window < 1 || item.target.Window > 86400 {
					return current, rateLimitValidationError("limit." + item.name + ".window must be an integer between 1 and 86,400 seconds")
				}
			}
		}
		if auth := patch.Limit.AuthFailures; auth != nil {
			for _, item := range []struct {
				name   string
				value  *int
				target *int
			}{{"requests", auth.Requests, &updated.AuthFailures.Requests}, {"window", auth.Window, &updated.AuthFailures.Window}, {"prefix_requests", auth.PrefixRequests, &updated.AuthFailures.PrefixRequests}, {"global_requests", auth.GlobalRequests, &updated.AuthFailures.GlobalRequests}} {
				if item.value == nil {
					continue
				}
				*item.target = *item.value
				if item.name == "window" {
					if *item.target < 1 || *item.target > 86400 {
						return current, rateLimitValidationError("limit.auth_failures.window must be an integer between 1 and 86,400 seconds")
					}
				} else if !validRateLimitCount(*item.target) {
					return current, rateLimitValidationError("limit.auth_failures." + item.name + " must be an integer between 1 and 1,000,000")
				}
			}
		}
	}
	return updated, nil
}

func rateLimitBucketFields() map[string]bool {
	return map[string]bool{"requests": true, "window": true}
}

func rateLimitAuthFailureFields() map[string]bool {
	return map[string]bool{"requests": true, "window": true, "prefix_requests": true, "global_requests": true}
}

func validRateLimitCount(value int) bool { return value >= 1 && value <= 1_000_000 }

func rateLimitValidationError(message string) error {
	return &rateLimitAPIError{http.StatusUnprocessableEntity, "VALIDATION_FAILED", message}
}

func decodeRateLimitConfigForm(r *http.Request, req *rateLimitConfigRequest) error {
	if err := r.ParseForm(); err != nil {
		return err
	}
	form := r.Form
	allowedFields := map[string]bool{
		"csrf_token":            true,
		"limit.global_burst":    true,
		"limit.strict.requests": true, "limit.strict.window": true,
		"limit.auth_failures.requests": true, "limit.auth_failures.window": true,
		"limit.auth_failures.prefix_requests": true, "limit.auth_failures.global_requests": true,
		"limit.read.requests": true, "limit.read.window": true,
		"limit.write.requests": true, "limit.write.window": true,
		"limit.health.requests": true, "limit.health.window": true,
		"limit.file_upload.requests": true, "limit.file_upload.window": true,
	}
	for key := range form {
		if !allowedFields[key] {
			return errors.New("unknown rate limit form field: " + key)
		}
	}
	intFields := map[string]*int{
		"limit.global_burst":    &req.GlobalBurst,
		"limit.strict.requests": &req.StrictRequests, "limit.strict.window": &req.StrictWindow,
		"limit.auth_failures.requests": &req.AuthFailuresRequests, "limit.auth_failures.window": &req.AuthFailuresWindow,
		"limit.auth_failures.prefix_requests": &req.AuthFailuresPrefixRequests,
		"limit.auth_failures.global_requests": &req.AuthFailuresGlobalRequests,
		"limit.read.requests":                 &req.ReadRequests, "limit.read.window": &req.ReadWindow,
		"limit.write.requests": &req.WriteRequests, "limit.write.window": &req.WriteWindow,
		"limit.health.requests": &req.HealthRequests, "limit.health.window": &req.HealthWindow,
		"limit.file_upload.requests": &req.FileUploadRequests, "limit.file_upload.window": &req.FileUploadWindow,
	}
	for name, target := range intFields {
		value, err := strconv.Atoi(form.Get(name))
		if err != nil {
			return err
		}
		*target = value
	}
	if form.Has("enabled") {
		return errors.New("rate limiting cannot be disabled")
	}
	return nil
}

func applyRateLimitConfigRequest(req rateLimitConfigRequest) (config.RateLimitConfig, error) {
	counts := []int{req.GlobalBurst, req.StrictRequests, req.AuthFailuresRequests, req.AuthFailuresPrefixRequests, req.AuthFailuresGlobalRequests, req.ReadRequests, req.WriteRequests, req.HealthRequests, req.FileUploadRequests}
	for _, count := range counts {
		if !validRateLimitCount(count) {
			return config.RateLimitConfig{}, errors.New("rate limit counts must be between 1 and 1,000,000")
		}
	}
	for _, window := range []int{req.StrictWindow, req.AuthFailuresWindow, req.ReadWindow, req.WriteWindow, req.HealthWindow, req.FileUploadWindow} {
		if window < 1 || window > 86400 {
			return config.RateLimitConfig{}, errors.New("rate limit windows must be between 1 and 86,400 seconds")
		}
	}
	return config.RateLimitConfig{
		GlobalBurst: req.GlobalBurst,
		Strict:      config.RateLimitBucket{Requests: req.StrictRequests, Window: req.StrictWindow},
		AuthFailures: config.AuthFailuresConfig{
			RateLimitBucket: config.RateLimitBucket{Requests: req.AuthFailuresRequests, Window: req.AuthFailuresWindow},
			PrefixRequests:  req.AuthFailuresPrefixRequests, GlobalRequests: req.AuthFailuresGlobalRequests,
		},
		Read:       config.RateLimitBucket{Requests: req.ReadRequests, Window: req.ReadWindow},
		Write:      config.RateLimitBucket{Requests: req.WriteRequests, Window: req.WriteWindow},
		Health:     config.RateLimitBucket{Requests: req.HealthRequests, Window: req.HealthWindow},
		FileUpload: config.RateLimitBucket{Requests: req.FileUploadRequests, Window: req.FileUploadWindow},
	}, nil
}
