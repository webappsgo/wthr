package handler

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/service"
)

type trackingPageData struct {
	Type string
	ID   string
	URL  string
}

type trackingProviderOption struct {
	Value string
	Label string
}

func ShowAdminTrackingPage(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalErrorCause(w, r, "load tracking settings", err)
		return
	}
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	data := trackingPageData{Type: cfg.Server.Tracking.Type, ID: cfg.Server.Tracking.ID, URL: cfg.Server.Tracking.URL}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_tracking.tmpl", AdminTemplateData(r, map[string]interface{}{
		"Title": "admin.tracking.title", "Tracking": data, "flash": TakeFlash(w, r),
		"ProviderOptions": []trackingProviderOption{
			{Value: "google", Label: "admin.tracking.provider.google"},
			{Value: "matomo", Label: "admin.tracking.provider.matomo"},
			{Value: "piwik", Label: "admin.tracking.provider.piwik"},
			{Value: "owa", Label: "admin.tracking.provider.owa"},
			{Value: "fathom", Label: "admin.tracking.provider.fathom"},
			{Value: "plausible", Label: "admin.tracking.provider.plausible"},
			{Value: "umami", Label: "admin.tracking.provider.umami"},
			{Value: "simple", Label: "admin.tracking.provider.simple"},
			{Value: "cloudflare", Label: "admin.tracking.provider.cloudflare"},
		},
	}))
}

func SaveAdminTrackingForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		trackingFlashRedirect(w, r, "error", "flash.settings_save_failed")
		return
	}
	value := config.TrackingConfig{
		Type: strings.ToLower(strings.TrimSpace(r.PostForm.Get("type"))),
		ID:   strings.TrimSpace(r.PostForm.Get("site_id")),
		URL:  strings.TrimSpace(r.PostForm.Get("url")),
	}
	if value.Type == "none" {
		value = config.TrackingConfig{}
	}
	if value.Type == "simple" {
		value.ID, value.URL = "", ""
	}
	if value.Type == "google" || value.Type == "cloudflare" {
		value.URL = ""
	}
	if err := validateTrackingPageValue(value); err != nil {
		trackingFlashRedirect(w, r, "error", "flash.tracking_invalid")
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalErrorCause(w, r, "load tracking settings for update", err)
		return
	}
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	cfg.Server.Tracking = value
	if err := config.SaveConfig(cfg); err != nil {
		LogErrorCause(r, "save tracking settings", err)
		trackingFlashRedirect(w, r, "error", "flash.settings_save_failed")
		return
	}
	config.SetGlobalConfig(cfg)
	auditConfigUpdated(r, "server.tracking")
	trackingFlashRedirect(w, r, "success", "flash.settings_saved")
}

func TestAdminTrackingForm(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.CurrentConfig()
	if err != nil || cfg == nil {
		trackingFlashRedirect(w, r, "error", "flash.tracking_test_failed")
		return
	}
	tracker, ok := service.TrackerFor(cfg.Server.Tracking)
	if !ok || tracker.Tags == "" && tracker.Body == "" {
		trackingFlashRedirect(w, r, "error", "flash.tracking_test_unavailable")
		return
	}
	trackingFlashRedirect(w, r, "success", "flash.tracking_test_ready")
}

func trackingFlashRedirect(w http.ResponseWriter, r *http.Request, kind, key string) {
	SetFlash(w, r, kind, key)
	http.Redirect(w, r, adminPagePath(r, "/tracking"), http.StatusSeeOther)
}

func validateTrackingPageValue(value config.TrackingConfig) error {
	if value.Type == "" {
		if value.ID != "" || value.URL != "" {
			return fmt.Errorf("disabled tracking cannot retain provider values")
		}
		return nil
	}
	valid := false
	for _, kind := range config.ValidTrackingTypes {
		if value.Type == kind {
			valid = true
			break
		}
	}
	if !valid {
		return fmt.Errorf("unknown tracking provider")
	}
	if value.Type == "google" && !regexp.MustCompile(`^(UA-[0-9]+-[0-9]+|G-[A-Z0-9]+)$`).MatchString(value.ID) {
		return fmt.Errorf("invalid Google Analytics ID")
	}
	if value.Type == "matomo" || value.Type == "piwik" {
		if _, err := strconv.Atoi(value.ID); err != nil || value.URL == "" {
			return fmt.Errorf("matomo and piwik require an integer site ID and URL")
		}
	}
	if value.Type == "owa" || value.Type == "fathom" || value.Type == "cloudflare" || value.Type == "plausible" || value.Type == "umami" {
		if value.ID == "" {
			return fmt.Errorf("provider site ID is required")
		}
	}
	if value.Type == "umami" && !regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`).MatchString(value.ID) {
		return fmt.Errorf("umami site ID must be a UUID")
	}
	if value.Type == "plausible" && !strings.Contains(value.ID, ".") {
		return fmt.Errorf("plausible site ID must be a domain")
	}
	if value.Type == "matomo" || value.Type == "piwik" || value.Type == "owa" || value.Type == "umami" {
		if value.URL == "" {
			return fmt.Errorf("provider URL is required")
		}
	}
	if value.URL != "" {
		parsed, err := url.ParseRequestURI(value.URL)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" || parsed.User != nil {
			return fmt.Errorf("provider URL must be an HTTP or HTTPS URL without credentials")
		}
	}
	return nil
}
