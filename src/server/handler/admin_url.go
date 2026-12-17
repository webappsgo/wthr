package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

func GetURLDetectionSettingsAPI(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalError(w, r, "URL settings are unavailable")
		return
	}
	RespondData(w, r, serverroute.AdminURLDetectionResponse{
		Settings: urlDetectionSettingsView(cfg),
	})
}

func PatchURLDetectionSettingsAPI(w http.ResponseWriter, r *http.Request) {
	var patch serverroute.AdminURLDetectionPatchRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&patch); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "Invalid URL settings request")
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalError(w, r, "URL settings are unavailable")
		return
	}
	updated := *cfg
	changed := make([]string, 0, 6)
	settings := &updated.Server.URLDetection
	if patch.Server.URLDetection.Learning != nil {
		settings.Learning = *patch.Server.URLDetection.Learning
		changed = append(changed, "server.url_detection.learning")
	}
	if patch.Server.URLDetection.MinSamples != nil {
		if *patch.Server.URLDetection.MinSamples < 1 {
			ValidationFailed(w, r, "server.url_detection.min_samples must be greater than zero", map[string]interface{}{"field": "server.url_detection.min_samples"})
			return
		}
		settings.MinSamples = *patch.Server.URLDetection.MinSamples
		changed = append(changed, "server.url_detection.min_samples")
	}
	if patch.Server.URLDetection.SampleWindow != nil {
		window := strings.TrimSpace(*patch.Server.URLDetection.SampleWindow)
		duration, parseErr := time.ParseDuration(window)
		if parseErr != nil || duration <= 0 {
			ValidationFailed(w, r, "server.url_detection.sample_window must be a positive duration", map[string]interface{}{"field": "server.url_detection.sample_window"})
			return
		}
		settings.SampleWindow = duration.String()
		changed = append(changed, "server.url_detection.sample_window")
	}
	if patch.Server.URLDetection.LogChanges != nil {
		settings.LogChanges = *patch.Server.URLDetection.LogChanges
		changed = append(changed, "server.url_detection.log_changes")
	}
	if patch.Server.URLDetection.LiveReload != nil {
		settings.LiveReload = *patch.Server.URLDetection.LiveReload
		changed = append(changed, "server.url_detection.live_reload")
	}
	if patch.Server.PublicOrigin != nil {
		origin := strings.TrimSpace(*patch.Server.PublicOrigin)
		if origin != "" && !validPublicOrigin(origin) {
			ValidationFailed(w, r, "server.public_origin must be an absolute origin without path, query, fragment, or userinfo", map[string]interface{}{"field": "server.public_origin"})
			return
		}
		updated.Server.PublicOrigin = origin
		changed = append(changed, "server.public_origin")
	}
	if len(changed) == 0 {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "At least one URL setting is required")
		return
	}
	if err := config.SaveConfig(&updated); err != nil {
		InternalError(w, r, "URL settings could not be saved")
		return
	}
	config.SetGlobalConfig(&updated)
	if value, ok := r.Context().Value("auditLogger").(*service.AuditLogger); ok && value != nil {
		_ = value.LogSuccess("config.updated", "configuration", "admin", fmt.Sprint(AdminID(r)), util.TrustedGetClientIP(r), map[string]interface{}{"keys": changed})
	}
	RespondSuccessData(w, r, serverroute.AdminURLDetectionResponse{
		Message: "URL settings saved", Settings: urlDetectionSettingsView(&updated),
	})
}

func urlDetectionSettingsView(cfg *config.AppConfig) serverroute.AdminURLSettings {
	return serverroute.AdminURLSettings{Server: serverroute.AdminURLServerSettings{
		URLDetection: serverroute.AdminURLDetectionSettings{
			Learning: cfg.Server.URLDetection.Learning, MinSamples: cfg.Server.URLDetection.MinSamples,
			SampleWindow: cfg.Server.URLDetection.SampleWindow, LogChanges: cfg.Server.URLDetection.LogChanges,
			LiveReload: cfg.Server.URLDetection.LiveReload,
		},
		PublicOrigin: cfg.Server.PublicOrigin,
	}, DetectedDomains: util.DetectedURLDomains(), InferredWildcard: util.InferredURLWildcard()}
}

func validPublicOrigin(value string) bool {
	return config.IsValidPublicOrigin(value, config.GetGlobalConfig())
}
