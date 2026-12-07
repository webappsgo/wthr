package handler

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/service"
)

var blocklistIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type AdminBlocklistHandler struct {
	Manager *service.BlocklistManager
}

type blocklistSettingsPatch struct {
	Enabled       *bool   `json:"enabled"`
	AutoUpdate    *bool   `json:"auto_update"`
	Action        *string `json:"action"`
	RejectMessage *string `json:"reject_message"`
	LogBlocked    *bool   `json:"log_blocked"`
}

type blocklistSourceCreate struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	URL     string `json:"url"`
	Format  string `json:"format"`
	Enabled *bool  `json:"enabled"`
}

type blocklistSourcePatch struct {
	ID      *string `json:"id"`
	Type    *string `json:"type"`
	URL     *string `json:"url"`
	Format  *string `json:"format"`
	Enabled *bool   `json:"enabled"`
}

func (h *AdminBlocklistHandler) Get(w http.ResponseWriter, r *http.Request) {
	cfg := h.Manager.Config()
	sources := h.Manager.Sources()
	if !cfg.Enabled {
		sources = []service.BlocklistSourceState{}
	}
	totalRules := 0
	var latest *time.Time
	publicSources := make([]map[string]interface{}, 0, len(sources))
	for _, source := range sources {
		totalRules += source.RuleCount
		if source.LastUpdated != nil && (latest == nil || source.LastUpdated.After(*latest)) {
			copy := *source.LastUpdated
			latest = &copy
		}
		publicSources = append(publicSources, map[string]interface{}{
			"id": source.ID, "name": source.ID, "type": source.Type, "url": source.URL,
			"format": source.Format, "enabled": source.Enabled, "rule_count": source.RuleCount,
			"last_updated": source.LastUpdated, "last_error": source.LastError,
			"file_size": source.FileSize, "status": source.Status,
		})
	}
	RespondSuccess(w, r, "", map[string]interface{}{
		"enabled": cfg.Enabled, "auto_update": cfg.AutoUpdate, "action": cfg.Action,
		"reject_message": cfg.RejectMessage, "log_blocked": cfg.LogBlocked,
		"total_rules": totalRules, "blocked_today": h.Manager.BlockedToday(), "last_updated": latest,
		"sources": publicSources,
	})
}

func (h *AdminBlocklistHandler) PatchSettings(w http.ResponseWriter, r *http.Request) {
	var patch blocklistSettingsPatch
	if !decodeBlocklistJSON(w, r, &patch) {
		return
	}
	cfg, err := currentBlocklistConfig()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Blocklist configuration is unavailable")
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
			RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, "action must be reject or drop", map[string]interface{}{"field": "action"})
			return
		}
	}
	if patch.RejectMessage != nil {
		if len([]byte(*patch.RejectMessage)) > 512 || !utf8.ValidString(*patch.RejectMessage) {
			RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, "reject_message must be valid UTF-8 and at most 512 bytes", map[string]interface{}{"field": "reject_message"})
			return
		}
		cfg.RejectMessage = *patch.RejectMessage
	}
	if !h.saveConfig(w, r, cfg) {
		return
	}
	RespondSuccess(w, r, "Blocklist settings saved", map[string]interface{}{"enabled": cfg.Enabled, "auto_update": cfg.AutoUpdate, "action": cfg.Action, "reject_message": cfg.RejectMessage, "log_blocked": cfg.LogBlocked})
}

func (h *AdminBlocklistHandler) CreateSource(w http.ResponseWriter, r *http.Request) {
	var input blocklistSourceCreate
	if !decodeBlocklistJSON(w, r, &input) {
		return
	}
	cfg, err := currentBlocklistConfig()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Blocklist configuration is unavailable")
		return
	}
	input.ID = strings.TrimSpace(input.ID)
	input.Type = strings.TrimSpace(input.Type)
	input.URL = strings.TrimSpace(input.URL)
	if !blocklistIDPattern.MatchString(input.ID) || input.ID == "firehol_level1" {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, "id is invalid or reserved", map[string]interface{}{"field": "id"})
		return
	}
	if input.Type != "ip" && input.Type != "domain" {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, "type must be ip or domain", map[string]interface{}{"field": "type"})
		return
	}
	if input.Format == "" {
		input.Format = "auto"
	}
	if !validBlocklistFormat(input.Format, input.Type) {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, "format is not supported for this source type", map[string]interface{}{"field": "format"})
		return
	}
	if err := service.ValidateBlocklistURL(r.Context(), input.URL); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, "url must use HTTPS and resolve only to public addresses", map[string]interface{}{"field": "url"})
		return
	}
	if _, exists := findSourceConfig(cfg, input.ID); exists {
		RespondError(w, r, http.StatusConflict, ErrConflict, "source id already exists")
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
	RespondCreated(w, r, "Blocklist source added", input.ID, map[string]interface{}{"id": input.ID, "type": input.Type, "url": input.URL, "format": input.Format, "enabled": enabled})
}

func (h *AdminBlocklistHandler) PatchSource(w http.ResponseWriter, r *http.Request) {
	var patch blocklistSourcePatch
	if !decodeBlocklistJSON(w, r, &patch) {
		return
	}
	id := chi.URLParam(r, "id")
	if patch.ID != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, "source id is immutable", map[string]interface{}{"field": "id"})
		return
	}
	cfg, err := currentBlocklistConfig()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Blocklist configuration is unavailable")
		return
	}
	index := sourceConfigIndex(cfg, id)
	if id == "firehol_level1" {
		RespondError(w, r, http.StatusForbidden, ErrForbidden, "built-in source cannot be changed")
		return
	}
	if index < 0 {
		RespondError(w, r, http.StatusNotFound, ErrNotFound, "Blocklist source was not found")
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
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, "type must be ip or domain", map[string]interface{}{"field": "type"})
		return
	}
	if !validBlocklistFormat(source.Format, source.Type) {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, "format is not supported for this source type", map[string]interface{}{"field": "format"})
		return
	}
	if err := service.ValidateBlocklistURL(r.Context(), source.URL); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, "url must use HTTPS and resolve only to public addresses", map[string]interface{}{"field": "url"})
		return
	}
	if patch.Type != nil || patch.Format != nil {
		if err := h.Manager.ValidateExisting(source); err != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, "existing source data is incompatible with the requested type or format", map[string]interface{}{"field": "format"})
			return
		}
	}
	cfg.ExtraSources[index] = source
	if !h.saveConfig(w, r, cfg) {
		return
	}
	RespondSuccess(w, r, "Blocklist source updated", map[string]interface{}{"id": source.ID, "type": source.Type, "url": source.URL, "format": source.Format, "enabled": source.Enabled})
}

func (h *AdminBlocklistHandler) DeleteSource(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "firehol_level1" {
		RespondError(w, r, http.StatusForbidden, ErrForbidden, "built-in source cannot be removed")
		return
	}
	cfg, err := currentBlocklistConfig()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Blocklist configuration is unavailable")
		return
	}
	index := sourceConfigIndex(cfg, id)
	if index < 0 {
		RespondError(w, r, http.StatusNotFound, ErrNotFound, "Blocklist source was not found")
		return
	}
	cfg.ExtraSources = append(cfg.ExtraSources[:index], cfg.ExtraSources[index+1:]...)
	if !h.saveConfig(w, r, cfg) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *AdminBlocklistHandler) UpdateAll(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Force bool `json:"force"`
	}
	if !decodeBlocklistJSON(w, r, &input) {
		return
	}
	RespondSuccess(w, r, "Blocklist update completed", map[string]interface{}{"started": true, "results": h.Manager.UpdateAll(r.Context(), input.Force)})
}

func (h *AdminBlocklistHandler) UpdateSource(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Force bool `json:"force"`
	}
	if !decodeBlocklistJSON(w, r, &input) {
		return
	}
	id := chi.URLParam(r, "id")
	if id == "" {
		id = chi.URLParam(r, "name")
	}
	result := h.Manager.Update(r.Context(), id, input.Force)
	if result.ErrorCode == "not_found" {
		RespondError(w, r, http.StatusNotFound, ErrNotFound, result.Message)
		return
	}
	RespondSuccess(w, r, "Blocklist source update completed", map[string]interface{}{"started": true, "result": result})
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
	RespondSuccess(w, r, "", map[string]interface{}{"enabled": h.Manager.Config().Enabled, "total_sources": len(states), "active_sources": active, "total_rules": total, "last_updated": varUpdated, "blocked_today": h.Manager.BlockedToday()})
}

func (h *AdminBlocklistHandler) CheckIP(w http.ResponseWriter, r *http.Request) {
	result, err := h.Manager.CheckIP(chi.URLParam(r, "ip"))
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrValidationFailed, err.Error())
		return
	}
	RespondSuccess(w, r, "", map[string]interface{}{"ip": result.IP, "blocked": result.Blocked, "matched_lists": result.MatchedLists, "matched_range": result.MatchedRange})
}

func (h *AdminBlocklistHandler) saveConfig(w http.ResponseWriter, r *http.Request, blocklists config.BlocklistConfig) bool {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Blocklist configuration is unavailable")
		return false
	}
	updated := *cfg
	updated.Server.Security.Blocklists = blocklists
	if err := config.SaveConfig(&updated); err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Failed to save blocklist configuration")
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
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil && err != io.EOF {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "Invalid blocklist request")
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
