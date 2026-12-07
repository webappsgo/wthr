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
)

type rateLimitConfigRequest struct {
	GlobalBurst          int `json:"global_burst"`
	StrictRequests       int `json:"strict_requests"`
	StrictWindow         int `json:"strict_window"`
	AuthFailuresRequests int `json:"auth_failures_requests"`
	AuthFailuresWindow   int `json:"auth_failures_window"`
	ReadRequests         int `json:"read_requests"`
	ReadWindow           int `json:"read_window"`
	WriteRequests        int `json:"write_requests"`
	WriteWindow          int `json:"write_window"`
	HealthRequests       int `json:"health_requests"`
	HealthWindow         int `json:"health_window"`
	LoginRequests        int `json:"login_requests"`
	LoginWindow          int `json:"login_window"`
	ResetRequests        int `json:"password_reset_requests"`
	ResetWindow          int `json:"password_reset_window"`
	RegisterRequests     int `json:"registration_requests"`
	RegisterWindow       int `json:"registration_window"`
}

func ShowAdminRateLimitPage(w http.ResponseWriter, r *http.Request) {
	current := config.GetGlobalConfig()
	if current == nil {
		var err error
		current, err = config.CurrentConfig()
		if err != nil {
			InternalError(w, r, "Configuration is unavailable")
			return
		}
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_ratelimit.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title":             Translate(r, "admin.ratelimit.title"),
		"page":              "ratelimit",
		"rate_limit_config": rateLimitConfigView(current.Server.RateLimit),
	}))
}

func GetRateLimitConfig(w http.ResponseWriter, r *http.Request) {
	current := config.GetGlobalConfig()
	if current == nil {
		var err error
		current, err = config.CurrentConfig()
		if err != nil {
			InternalError(w, r, "Configuration is unavailable")
			return
		}
	}
	RespondSuccess(w, r, "", map[string]interface{}{
		"rate_limit": rateLimitAPIView(current.Server.RateLimit),
	})
}

func rateLimitAPIView(c config.RateLimitConfig) map[string]interface{} {
	return map[string]interface{}{
		"global_burst": c.GlobalBurst,
		"strict":       rateLimitBucketView(c.Strict), "auth_failures": rateLimitBucketView(c.AuthFailures),
		"read": rateLimitBucketView(c.Read), "write": rateLimitBucketView(c.Write),
		"health": rateLimitBucketView(c.Health),
		"auth": map[string]interface{}{
			"login":          rateLimitBucketView(c.Auth.Login),
			"password_reset": rateLimitBucketView(c.Auth.PasswordReset),
			"registration":   rateLimitBucketView(c.Auth.Registration),
		},
	}
}

func rateLimitBucketView(bucket config.RateLimitBucket) map[string]interface{} {
	return map[string]interface{}{"requests": bucket.Requests, "window": bucket.Window}
}

func rateLimitConfigView(c config.RateLimitConfig) map[string]interface{} {
	return map[string]interface{}{
		"global_burst":    c.GlobalBurst,
		"strict_requests": c.Strict.Requests, "strict_window": c.Strict.Window,
		"auth_failures_requests": c.AuthFailures.Requests, "auth_failures_window": c.AuthFailures.Window,
		"read_requests": c.Read.Requests, "read_window": c.Read.Window,
		"write_requests": c.Write.Requests, "write_window": c.Write.Window,
		"health_requests": c.Health.Requests, "health_window": c.Health.Window,
		"login_requests": c.Auth.Login.Requests, "login_window": c.Auth.Login.Window,
		"password_reset_requests": c.Auth.PasswordReset.Requests, "password_reset_window": c.Auth.PasswordReset.Window,
		"registration_requests": c.Auth.Registration.Requests, "registration_window": c.Auth.Registration.Window,
	}
}

func UpdateRateLimitConfig(w http.ResponseWriter, r *http.Request) {
	current := config.GetGlobalConfig()
	if current == nil {
		var err error
		current, err = config.CurrentConfig()
		if err != nil {
			InternalError(w, r, "Configuration is unavailable")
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
				RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to update rate limit settings")
			}
			return
		}
	} else {
		var req rateLimitConfigRequest
		if err := decodeRateLimitConfigForm(r, &req); err != nil {
			BadRequest(w, r, "Invalid rate limit configuration")
			return
		}
		var err error
		next, err = applyRateLimitConfigRequest(req)
		if err != nil {
			BadRequest(w, r, err.Error())
			return
		}
	}
	updated := *current
	updated.Server.RateLimit = next
	if err := config.SaveConfig(&updated); err != nil {
		InternalError(w, r, "Failed to save rate limit configuration")
		return
	}
	config.SetGlobalConfig(&updated)
	if r.Method == http.MethodPost {
		settingsPath := adminPagePath(r, "/security/ratelimit")
		http.Redirect(w, r, settingsPath, http.StatusSeeOther)
		return
	}
	RespondSuccess(w, r, "Rate limit settings saved and applied.", map[string]interface{}{
		"requires_restart": false,
		"rate_limit":       rateLimitAPIView(next),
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
	allowedTop := map[string]bool{"global_burst": true, "strict": true, "auth_failures": true, "read": true, "write": true, "health": true, "auth": true}
	for key := range body {
		if !allowedTop[key] {
			return current, &rateLimitAPIError{http.StatusBadRequest, "UNKNOWN_FIELD", "Unknown rate limit field: " + key}
		}
	}
	if raw, ok := body["global_burst"]; ok {
		if err := decodeRateLimitNumber(raw, &updated.GlobalBurst); err != nil {
			return current, rateLimitValidationError("rate_limit.global_burst must be an integer")
		}
		if !validRateLimitCount(updated.GlobalBurst) {
			return current, rateLimitValidationError("rate_limit.global_burst must be between 1 and 1,000,000")
		}
	}
	buckets := map[string]*config.RateLimitBucket{
		"strict": &updated.Strict, "auth_failures": &updated.AuthFailures,
		"read": &updated.Read, "write": &updated.Write, "health": &updated.Health,
	}
	for name, target := range buckets {
		if raw, ok := body[name]; ok {
			if err := applyRateLimitBucket(raw, target, "rate_limit."+name); err != nil {
				return current, err
			}
		}
	}
	if raw, ok := body["auth"]; ok {
		var auth map[string]json.RawMessage
		if err := json.Unmarshal(raw, &auth); err != nil || auth == nil {
			return current, rateLimitValidationError("rate_limit.auth must be an object")
		}
		authBuckets := map[string]*config.RateLimitBucket{
			"login": &updated.Auth.Login, "password_reset": &updated.Auth.PasswordReset,
			"registration": &updated.Auth.Registration,
		}
		for name := range auth {
			if authBuckets[name] == nil {
				return current, &rateLimitAPIError{http.StatusBadRequest, "UNKNOWN_FIELD", "Unknown rate limit field: auth." + name}
			}
		}
		for name, target := range authBuckets {
			if value, ok := auth[name]; ok {
				if err := applyRateLimitBucket(value, target, "rate_limit.auth."+name); err != nil {
					return current, err
				}
			}
		}
	}
	return updated, nil
}

func applyRateLimitBucket(raw json.RawMessage, target *config.RateLimitBucket, path string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return rateLimitValidationError(path + " must be an object")
	}
	for key := range fields {
		if key != "requests" && key != "window" {
			return &rateLimitAPIError{http.StatusBadRequest, "UNKNOWN_FIELD", "Unknown rate limit field: " + path + "." + key}
		}
	}
	if raw, ok := fields["requests"]; ok {
		if err := decodeRateLimitNumber(raw, &target.Requests); err != nil || !validRateLimitCount(target.Requests) {
			return rateLimitValidationError(path + ".requests must be an integer between 1 and 1,000,000")
		}
	}
	if raw, ok := fields["window"]; ok {
		if err := decodeRateLimitNumber(raw, &target.Window); err != nil || target.Window < 1 || target.Window > 86400 {
			return rateLimitValidationError(path + ".window must be an integer between 1 and 86,400 seconds")
		}
	}
	return nil
}

func decodeRateLimitNumber(raw json.RawMessage, target *int) error {
	return json.Unmarshal(raw, target)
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
	intFields := map[string]*int{
		"global_burst":    &req.GlobalBurst,
		"strict_requests": &req.StrictRequests, "strict_window": &req.StrictWindow,
		"auth_failures_requests": &req.AuthFailuresRequests, "auth_failures_window": &req.AuthFailuresWindow,
		"read_requests": &req.ReadRequests, "read_window": &req.ReadWindow,
		"write_requests": &req.WriteRequests, "write_window": &req.WriteWindow,
		"health_requests": &req.HealthRequests, "health_window": &req.HealthWindow,
		"login_requests": &req.LoginRequests, "login_window": &req.LoginWindow,
		"password_reset_requests": &req.ResetRequests, "password_reset_window": &req.ResetWindow,
		"registration_requests": &req.RegisterRequests, "registration_window": &req.RegisterWindow,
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
	counts := []int{req.GlobalBurst, req.StrictRequests, req.AuthFailuresRequests, req.ReadRequests, req.WriteRequests, req.HealthRequests, req.LoginRequests, req.ResetRequests, req.RegisterRequests}
	for _, count := range counts {
		if !validRateLimitCount(count) {
			return config.RateLimitConfig{}, errors.New("rate limit counts must be between 1 and 1,000,000")
		}
	}
	for _, window := range []int{req.StrictWindow, req.AuthFailuresWindow, req.ReadWindow, req.WriteWindow, req.HealthWindow, req.LoginWindow, req.ResetWindow, req.RegisterWindow} {
		if window < 1 || window > 86400 {
			return config.RateLimitConfig{}, errors.New("rate limit windows must be between 1 and 86,400 seconds")
		}
	}
	return config.RateLimitConfig{
		GlobalBurst:  req.GlobalBurst,
		Strict:       config.RateLimitBucket{Requests: req.StrictRequests, Window: req.StrictWindow},
		AuthFailures: config.RateLimitBucket{Requests: req.AuthFailuresRequests, Window: req.AuthFailuresWindow},
		Read:         config.RateLimitBucket{Requests: req.ReadRequests, Window: req.ReadWindow},
		Write:        config.RateLimitBucket{Requests: req.WriteRequests, Window: req.WriteWindow},
		Health:       config.RateLimitBucket{Requests: req.HealthRequests, Window: req.HealthWindow},
		Auth: config.RateLimitAuthConfig{
			Login:         config.RateLimitBucket{Requests: req.LoginRequests, Window: req.LoginWindow},
			PasswordReset: config.RateLimitBucket{Requests: req.ResetRequests, Window: req.ResetWindow},
			Registration:  config.RateLimitBucket{Requests: req.RegisterRequests, Window: req.RegisterWindow},
		},
	}, nil
}
