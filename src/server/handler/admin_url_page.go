package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
)

func (h *AdminWebHandler) ShowURLDetection(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalError(w, r, "URL settings are unavailable")
		return
	}
	view := urlDetectionSettingsView(cfg)
	domains, _ := view["detected_domains"].([]string)
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_url.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title":             Translate(r, "admin.url.title"),
		"page":              "url",
		"settings":          cfg.Server.URLDetection,
		"public_origin":     cfg.Server.PublicOrigin,
		"detected_domains":  domains,
		"inferred_wildcard": view["inferred_wildcard"],
		"flash":             TakeFlash(w, r),
	}))
}

func (h *AdminWebHandler) SaveURLDetectionForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
		return
	}
	minimum, err := strconv.Atoi(r.FormValue("min_samples"))
	if err != nil {
		minimum = 0
	}
	minimumJSON, err := json.Marshal(minimum)
	if err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
		return
	}
	payload := map[string]interface{}{"server": map[string]interface{}{
		"url_detection": map[string]interface{}{
			"learning":      r.FormValue("learning") == "true",
			"min_samples":   json.RawMessage(minimumJSON),
			"sample_window": r.FormValue("sample_window"),
			"log_changes":   r.FormValue("log_changes") == "true",
			"live_reload":   r.FormValue("live_reload") == "true",
		},
		"public_origin": r.FormValue("public_origin"),
	}}
	encoded, err := json.Marshal(payload)
	if err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
		return
	}
	request := r.Clone(r.Context())
	request.Body = http.NoBody
	request.Body = io.NopCloser(bytes.NewReader(encoded))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	PatchURLDetectionSettingsAPI(recorder, request)
	if recorder.Code < 200 || recorder.Code >= 300 {
		SetFlash(w, r, "error", "flash.settings_save_failed")
	} else {
		SetFlash(w, r, "success", "flash.settings_saved")
	}
	http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
}
