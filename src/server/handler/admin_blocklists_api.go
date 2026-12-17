package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

var blocklistIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type AdminBlocklistHandler struct {
	Manager *service.BlocklistManager
}

type blocklistSettingsPatch = route.BlocklistSettingsPatch

func (h *AdminBlocklistHandler) Get(w http.ResponseWriter, r *http.Request) {
	cfg := h.Manager.Config()
	sources := h.Manager.Sources()
	if !cfg.Enabled {
		sources = []service.BlocklistSourceState{}
	}
	totalRules := 0
	var latest *time.Time
	publicSources := make([]route.BlocklistSource, 0, len(sources))
	for _, source := range sources {
		totalRules += source.RuleCount
		if source.LastUpdated != nil && (latest == nil || source.LastUpdated.After(*latest)) {
			copy := *source.LastUpdated
			latest = &copy
		}
		publicSources = append(publicSources, route.BlocklistSource{
			ID: source.ID, Type: source.Type, URL: source.URL, Format: source.Format,
			Enabled: source.Enabled, RuleCount: source.RuleCount, LastUpdated: source.LastUpdated,
			LastError: source.LastError, FileSize: source.FileSize,
		})
	}
	RespondSuccessData(w, r, route.BlocklistResponse{Enabled: cfg.Enabled, AutoUpdate: cfg.AutoUpdate, Action: cfg.Action,
		RejectMessage: cfg.RejectMessage, LogBlocked: cfg.LogBlocked, TotalRules: totalRules,
		BlockedToday: h.Manager.BlockedToday(), LastUpdated: latest, Sources: publicSources})
}

func (h *AdminBlocklistHandler) PatchSettings(w http.ResponseWriter, r *http.Request) {
	var patch route.BlocklistSettingsPatch
	if !decodeBlocklistJSON(w, r, &patch) {
		return
	}
	cfg, err := currentBlocklistConfig()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.internal_error"))
		return
	}
	if patch.Enabled != nil {
		cfg.Enabled = *patch.Enabled
	}
	if patch.AutoUpdate != nil {
		cfg.AutoUpdate = *patch.AutoUpdate
	}
	if patch.LogBlocked != nil {
		cfg.LogBlocked = *patch.LogBlocked
	}
	if patch.Action != nil {
		cfg.Action = strings.TrimSpace(*patch.Action)
		if cfg.Action != "reject" && cfg.Action != "drop" {
			RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "action"})
			return
		}
	}
	if patch.RejectMessage != nil {
		if len([]byte(*patch.RejectMessage)) > 512 || !utf8.ValidString(*patch.RejectMessage) {
			RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "reject_message"})
			return
		}
		cfg.RejectMessage = *patch.RejectMessage
	}
	if !h.saveConfig(w, r, cfg) {
		return
	}
	RespondSuccessData(w, r, route.BlocklistSettingsResponse{Enabled: cfg.Enabled,
		AutoUpdate: cfg.AutoUpdate, Action: cfg.Action, RejectMessage: cfg.RejectMessage, LogBlocked: cfg.LogBlocked})
}

func (h *AdminBlocklistHandler) CreateSource(w http.ResponseWriter, r *http.Request) {
	var input route.BlocklistSourceCreateRequest
	if !decodeBlocklistJSON(w, r, &input) {
		return
	}
	cfg, err := currentBlocklistConfig()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.internal_error"))
		return
	}
	input.ID = strings.TrimSpace(input.ID)
	input.Type = strings.TrimSpace(input.Type)
	input.URL = strings.TrimSpace(input.URL)
	if !blocklistIDPattern.MatchString(input.ID) || input.ID == "firehol_level1" {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "id"})
		return
	}
	if input.Type != "ip" && input.Type != "domain" {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "type"})
		return
	}
	if input.Format == "" {
		input.Format = "auto"
	}
	if !validBlocklistFormat(input.Format, input.Type) {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "format"})
		return
	}
	if err := service.ValidateBlocklistURL(r.Context(), input.URL); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "url"})
		return
	}
	if _, exists := findSourceConfig(cfg, input.ID); exists {
		RespondError(w, r, http.StatusConflict, ErrConflict, Translate(r, "errors.admin.blocklists.source_exists"))
		return
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	cfg.ExtraSources = append(cfg.ExtraSources, config.BlocklistSourceConfig{ID: input.ID, Type: input.Type, URL: input.URL, Format: input.Format, Enabled: enabled})
	if !h.saveConfig(w, r, cfg) {
		return
	}
	RespondCreatedData(w, r, route.BlocklistSource{ID: input.ID, Type: input.Type, URL: input.URL, Format: input.Format, Enabled: enabled})
}

func (h *AdminBlocklistHandler) PatchSource(w http.ResponseWriter, r *http.Request) {
	var patch route.BlocklistSourcePatch
	if !decodeBlocklistJSON(w, r, &patch) {
		return
	}
	id := chi.URLParam(r, "id")
	if patch.ID != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "id"})
		return
	}
	cfg, err := currentBlocklistConfig()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.internal_error"))
		return
	}
	index := sourceConfigIndex(cfg, id)
	if id == "firehol_level1" {
		RespondError(w, r, http.StatusForbidden, ErrForbidden, Translate(r, "errors.forbidden"))
		return
	}
	if index < 0 {
		RespondError(w, r, http.StatusNotFound, ErrNotFound, Translate(r, "errors.admin.blocklists.source_not_found"))
		return
	}
	source := cfg.ExtraSources[index]
	if patch.Type != nil {
		source.Type = strings.TrimSpace(*patch.Type)
	}
	if patch.URL != nil {
		source.URL = strings.TrimSpace(*patch.URL)
	}
	if patch.Format != nil {
		source.Format = strings.TrimSpace(*patch.Format)
	}
	if patch.Enabled != nil {
		source.Enabled = *patch.Enabled
	}
	if source.Type != "ip" && source.Type != "domain" {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "type"})
		return
	}
	if !validBlocklistFormat(source.Format, source.Type) {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "format"})
		return
	}
	if err := service.ValidateBlocklistURL(r.Context(), source.URL); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "url"})
		return
	}
	if patch.Type != nil || patch.Format != nil {
		if err := h.Manager.ValidateExisting(source); err != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "format"})
			return
		}
	}
	cfg.ExtraSources[index] = source
	if !h.saveConfig(w, r, cfg) {
		return
	}
	RespondSuccessData(w, r, route.BlocklistSource{ID: source.ID, Type: source.Type, URL: source.URL, Format: source.Format, Enabled: source.Enabled})
}

func (h *AdminBlocklistHandler) DeleteSource(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "firehol_level1" {
		RespondError(w, r, http.StatusForbidden, ErrForbidden, Translate(r, "errors.forbidden"))
		return
	}
	cfg, err := currentBlocklistConfig()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.internal_error"))
		return
	}
	index := sourceConfigIndex(cfg, id)
	if index < 0 {
		RespondError(w, r, http.StatusNotFound, ErrNotFound, Translate(r, "errors.admin.blocklists.source_not_found"))
		return
	}
	cfg.ExtraSources = append(cfg.ExtraSources[:index], cfg.ExtraSources[index+1:]...)
	if !h.saveConfig(w, r, cfg) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *AdminBlocklistHandler) UpdateAll(w http.ResponseWriter, r *http.Request) {
	var input route.BlocklistUpdateRequest
	if !decodeBlocklistJSON(w, r, &input) {
		return
	}
	results := h.Manager.UpdateAll(r.Context(), input.Force)
	response := route.BlocklistUpdateResponse{Started: true, Results: make([]route.BlocklistUpdateResult, 0, len(results))}
	for _, result := range results {
		response.Results = append(response.Results, routeBlocklistUpdateResult(r, result))
	}
	RespondSuccessData(w, r, response)
}

func (h *AdminBlocklistHandler) UpdateSource(w http.ResponseWriter, r *http.Request) {
	var input route.BlocklistUpdateRequest
	if !decodeBlocklistJSON(w, r, &input) {
		return
	}
	id := chi.URLParam(r, "id")
	if id == "" {
		id = chi.URLParam(r, "name")
	}
	result := h.Manager.Update(r.Context(), id, input.Force)
	if result.ErrorCode == "not_found" {
		RespondError(w, r, http.StatusNotFound, ErrNotFound, Translate(r, "errors.admin.blocklists.source_not_found"))
		return
	}
	RespondSuccessData(w, r, routeBlocklistUpdateResult(r, result))
}

func routeBlocklistUpdateResult(r *http.Request, result service.BlocklistUpdateResult) route.BlocklistUpdateResult {
	message := result.Message
	if result.Status == "error" {
		message = Translate(r, "errors.admin.blocklists.update_failed")
		if result.ErrorCode == "too_large" {
			message = Translate(r, "errors.admin.blocklists.download_too_large")
		}
	}
	return route.BlocklistUpdateResult{ID: result.ID, Status: result.Status, ErrorCode: result.ErrorCode, Message: message}
}

func (h *AdminBlocklistHandler) Stats(w http.ResponseWriter, r *http.Request) {
	states := h.Manager.Sources()
	active, total, varUpdated := 0, 0, (*time.Time)(nil)
	for _, state := range states {
		if state.Enabled || state.ID == "firehol_level1" {
			active++
		}
		total += state.RuleCount
		if state.LastUpdated != nil && (varUpdated == nil || state.LastUpdated.After(*varUpdated)) {
			t := *state.LastUpdated
			varUpdated = &t
		}
	}
	RespondSuccessData(w, r, route.BlocklistStatsResponse{Enabled: h.Manager.Config().Enabled, TotalSources: len(states), ActiveSources: active, TotalRules: total, LastUpdated: varUpdated, BlockedToday: h.Manager.BlockedToday()})
}

func (h *AdminBlocklistHandler) CheckIP(w http.ResponseWriter, r *http.Request) {
	result, err := h.Manager.CheckIP(chi.URLParam(r, "ip"))
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, Translate(r, "errors.validation_failed"))
		return
	}
	RespondSuccessData(w, r, route.BlocklistCheckResponse{IP: result.IP, Blocked: result.Blocked, MatchedLists: result.MatchedLists, MatchedRange: result.MatchedRange})
}

func (h *AdminBlocklistHandler) saveConfig(w http.ResponseWriter, r *http.Request, blocklists config.BlocklistConfig) bool {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.internal_error"))
		return false
	}
	updated := *cfg
	updated.Server.Security.Blocklists = blocklists
	if err := config.SaveConfig(&updated); err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.internal_error"))
		return false
	}
	config.SetGlobalConfig(&updated)
	h.Manager.SetConfig(blocklists)
	return true
}

func currentBlocklistConfig() (config.BlocklistConfig, error) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return config.BlocklistConfig{}, fmt.Errorf("configuration unavailable")
	}
	return cfg.Server.Security.Blocklists, nil
}

func decodeBlocklistJSON(w http.ResponseWriter, r *http.Request, dst interface{}) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil && err != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			RespondError(w, r, http.StatusRequestEntityTooLarge, ErrBadRequest, Translate(r, "errors.invalid_request_body"))
			return false
		}
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.invalid_request_body"))
		return false
	}
	if err := decoder.Decode(new(interface{})); err != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			RespondError(w, r, http.StatusRequestEntityTooLarge, ErrBadRequest, Translate(r, "errors.invalid_request_body"))
			return false
		}
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.invalid_request_body"))
		return false
	}
	return true
}

func validBlocklistFormat(format, sourceType string) bool {
	if format == "" {
		format = "auto"
	}
	if format != "auto" && format != "plain" && format != "cidr" && format != "hosts" {
		return false
	}
	return sourceType == "ip" || format == "auto" || format == "plain"
}

func findSourceConfig(cfg config.BlocklistConfig, id string) (config.BlocklistSourceConfig, bool) {
	for _, source := range cfg.ExtraSources {
		if source.ID == id {
			return source, true
		}
	}
	return config.BlocklistSourceConfig{}, false
}

func sourceConfigIndex(cfg config.BlocklistConfig, id string) int {
	for index, source := range cfg.ExtraSources {
		if source.ID == id {
			return index
		}
	}
	return -1
}
