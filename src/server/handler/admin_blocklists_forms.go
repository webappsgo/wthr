package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/route"
)

func (h *AdminBlocklistHandler) SaveSettingsForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.refuseBlocklistForm(w, r, http.StatusBadRequest)
		return
	}
	action := strings.TrimSpace(r.PostForm.Get("action"))
	patch := route.BlocklistSettingsPatch{
		Enabled:       formBool(r, "enabled"),
		AutoUpdate:    formBool(r, "auto_update"),
		Action:        &action,
		RejectMessage: stringPointer(r.PostForm.Get("reject_message")),
		LogBlocked:    formBool(r, "log_blocked"),
	}
	h.runSourceFormAction(w, r, patch, h.PatchSettings)
}

func (h *AdminBlocklistHandler) UpdateAllForm(w http.ResponseWriter, r *http.Request) {
	h.runSourceFormAction(w, r, route.BlocklistUpdateRequest{}, h.UpdateAll)
}

func (h *AdminBlocklistHandler) UpdateSourceForm(w http.ResponseWriter, r *http.Request) {
	h.runSourceFormAction(w, r, route.BlocklistUpdateRequest{}, h.UpdateSource)
}

func (h *AdminBlocklistHandler) CreateSourceForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.refuseBlocklistForm(w, r, http.StatusBadRequest)
		return
	}
	enabled := formEnabled(r, "enabled")
	request := route.BlocklistSourceCreateRequest{
		ID: strings.TrimSpace(r.PostForm.Get("id")), Type: strings.TrimSpace(r.PostForm.Get("type")),
		URL: strings.TrimSpace(r.PostForm.Get("url")), Format: strings.TrimSpace(r.PostForm.Get("format")), Enabled: &enabled,
	}
	h.runSourceFormAction(w, r, request, h.CreateSource)
}

func (h *AdminBlocklistHandler) PatchSourceForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.refuseBlocklistForm(w, r, http.StatusBadRequest)
		return
	}
	enabled := formEnabled(r, "enabled")
	typeName := strings.TrimSpace(r.PostForm.Get("type"))
	url := strings.TrimSpace(r.PostForm.Get("url"))
	format := strings.TrimSpace(r.PostForm.Get("format"))
	request := route.BlocklistSourcePatch{Type: &typeName, URL: &url, Format: &format, Enabled: &enabled}
	h.runSourceFormAction(w, r, request, h.PatchSource)
}

func (h *AdminBlocklistHandler) DeleteSourceForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || r.PostForm.Get("confirm") != chi.URLParam(r, "id") {
		h.refuseBlocklistForm(w, r, http.StatusUnprocessableEntity)
		return
	}
	h.runSourceFormAction(w, r, nil, h.DeleteSource)
}

func (h *AdminBlocklistHandler) runSourceFormAction(w http.ResponseWriter, r *http.Request, payload interface{}, action http.HandlerFunc) {
	var body []byte
	var err error
	if payload != nil {
		body, err = json.Marshal(payload)
		if err != nil {
			h.refuseBlocklistForm(w, r, http.StatusInternalServerError)
			return
		}
	}
	request := r.Clone(r.Context())
	request.Body = io.NopCloser(bytes.NewReader(body))
	request.ContentLength = int64(len(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	action(recorder, request)
	if recorder.Code < http.StatusOK || recorder.Code >= http.StatusMultipleChoices {
		h.refuseBlocklistForm(w, r, recorder.Code)
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/network/blocklists"), "flash.settings_saved", "flash.settings_save_failed", nil)
}

func formBool(r *http.Request, name string) *bool {
	value := formEnabled(r, name)
	return &value
}

func formEnabled(r *http.Request, name string) bool {
	for _, value := range r.PostForm[name] {
		if value == "1" || value == "on" || value == "true" {
			return true
		}
	}
	return false
}

func stringPointer(value string) *string { return &value }
