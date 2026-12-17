package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

// TorAdminHandler handles Tor administration endpoints
type TorAdminHandler struct {
	torService      *service.TorService
	vanityGenerator *service.VanityGenerator
	keyManager      *service.TorKeyManager
	notifications   *service.NotificationService
}

func (h *TorAdminHandler) SetNotificationService(notifications *service.NotificationService) {
	h.notifications = notifications
}

// NewTorAdminHandler creates a new Tor admin handler
func NewTorAdminHandler(torService *service.TorService, dataDir string) *TorAdminHandler {
	return &TorAdminHandler{
		torService:      torService,
		vanityGenerator: service.NewVanityGenerator(filepath.Join(dataDir, "tor")),
		keyManager:      service.NewTorKeyManager(filepath.Join(dataDir, "tor")),
	}
}

func (h *TorAdminHandler) GetServiceStatus() map[string]interface{} {
	return h.torService.GetStatus()
}

func (h *TorAdminHandler) GetServiceHealth() map[string]interface{} {
	return h.torService.GetHealthStatus()
}

func (h *TorAdminHandler) RegenerateService(httpPort int) (string, error) {
	if err := h.torService.RegenerateAddress(httpPort); err != nil {
		return "", fmt.Errorf("failed to regenerate address: %w", err)
	}
	return h.torService.GetOnionAddress(), nil
}

func (h *TorAdminHandler) GetVanityGenerationStatus() *service.VanityGenerationStatus {
	return h.vanityGenerator.GetStatus()
}

func (h *TorAdminHandler) GetVanityCandidates() []string {
	return h.vanityGenerator.CandidateAddresses()
}

func (h *TorAdminHandler) StartVanityGeneration(prefix string) error {
	if err := h.vanityGenerator.StartVanityGeneration(prefix); err != nil {
		return fmt.Errorf("failed to start generation: %w", err)
	}
	go h.monitorVanityGeneration()
	return nil
}

func (h *TorAdminHandler) CancelVanityGeneration() error {
	if err := h.vanityGenerator.Cancel(); err != nil {
		return fmt.Errorf("failed to cancel: %w", err)
	}
	return nil
}

func (h *TorAdminHandler) ApplyVanityKeys(httpPort int) (string, error) {
	status := h.vanityGenerator.GetStatus()
	if status == nil || status.Address == "" {
		return "", fmt.Errorf("no vanity candidate is available")
	}
	if err := h.applyVanityCandidate(status.Address, httpPort); err != nil {
		return "", err
	}
	return h.torService.GetOnionAddress(), nil
}

// GetStatus returns Tor service status
// GET /{api_version}/admin/server/tor/status
func (h *TorAdminHandler) GetStatus(w http.ResponseWriter, r *http.Request) {
	status := adminTorStatus(h.torService.GetStatus())
	cfg := h.torService.Config()
	RespondSuccessData(w, r, route.AdminTorSettingsResponse{
		Status: status,
		Config: route.AdminTorConfig{Enabled: cfg.Enabled, UseNetwork: cfg.UseNetwork, AllowUserPreference: cfg.AllowUserPreference},
	})
}

func (h *TorAdminHandler) rejectTorUnavailable(w http.ResponseWriter, r *http.Request) bool {
	if h.torService != nil && h.torService.BinaryAvailable() {
		return false
	}
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("tor is unavailable"))
		return true
	}
	RespondError(w, r, http.StatusConflict, "TOR_UNAVAILABLE", Translate(r, "errors.invalid_request"))
	return true
}

func adminTorStatus(values map[string]interface{}) route.AdminTorStatus {
	status := route.AdminTorStatus{}
	status.State, _ = values["state"].(string)
	status.BinaryPath, _ = values["binary_path"].(string)
	status.BinaryVersion, _ = values["binary_version"].(string)
	status.OnionAddress, _ = values["onion_address"].(string)
	status.UptimeSeconds, _ = values["uptime_seconds"].(int64)
	status.CircuitsActive, _ = values["circuits_active"].(int)
	return status
}

// RestartAPI restarts the managed Tor process and returns its resulting state.
func (h *TorAdminHandler) RestartAPI(w http.ResponseWriter, r *http.Request) {
	if h.rejectTorUnavailable(w, r) {
		return
	}
	if err := h.torService.Restart(); err != nil {
		RespondError(w, r, http.StatusBadGateway, ErrExternalService, Translate(r, "errors.common.internal_error"))
		return
	}
	RespondSuccessData(w, r, route.AdminTorRestartResponse{Status: adminTorStatus(h.torService.GetStatus())})
}

func (h *TorAdminHandler) RestartForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
		return
	}
	if h.rejectTorUnavailable(w, r) {
		return
	}
	if err := h.torService.Restart(); err != nil {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", nil)
}

// GetHealth returns Tor service health status
// GET /{api_version}/admin/server/tor/health
func (h *TorAdminHandler) GetHealth(w http.ResponseWriter, r *http.Request) {
	health := h.torService.GetHealthStatus()
	RespondSuccessData(w, r, map[string]interface{}{"health": health})
}

func (h *TorAdminHandler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	patch, ok := decodeTorSettingsPatch(w, r)
	if !ok {
		return
	}
	if patch == (route.AdminTorSettingsPatch{}) {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.validation_failed"))
		return
	}
	next, ok := mergeTorSettingsPatch(w, r, patch)
	if !ok {
		return
	}
	if validationErrors := config.ValidateTorConfig(next); len(validationErrors) > 0 {
		fields := make([]string, 0, len(validationErrors))
		for _, validationError := range validationErrors {
			fields = append(fields, validationError.Field)
		}
		RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"fields": fields})
		return
	}
	if h.rejectTorUnavailable(w, r) {
		return
	}
	if errors := config.UpdateTorConfig(next); len(errors) > 0 {
		RespondErrorCause(w, r, http.StatusInternalServerError, ErrInternal, "save Tor settings", fmt.Errorf("validation rejected Tor settings: %v", errors))
		return
	}
	h.torService.SetConfig(next)
	status := adminTorStatus(h.torService.GetStatus())
	if h.torService.IsRunning() {
		if err := h.torService.Restart(); err != nil {
			RespondError(w, r, http.StatusBadGateway, ErrExternalService, Translate(r, "errors.common.internal_error"))
			return
		}
		status = adminTorStatus(h.torService.GetStatus())
	}
	RespondSuccessData(w, r, route.AdminTorSettingsUpdateResponse{Success: true, Status: status})
}

// UpdateSettingsForm adapts the no-JavaScript form to the JSON settings handler.
func (h *TorAdminHandler) UpdateSettingsForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
		return
	}
	toBool := func(name string) *bool {
		value := r.PostForm.Get(name) == "true"
		return &value
	}
	body, err := json.Marshal(route.AdminTorSettingsPatch{
		Enabled: toBool("enabled"), UseNetwork: toBool("use_network"),
		AllowUserPreference: toBool("allow_user_preference"),
	})
	if err != nil {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
		return
	}
	request := r.Clone(r.Context())
	request.Body = io.NopCloser(bytes.NewReader(body))
	request.ContentLength = int64(len(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	h.UpdateSettings(recorder, request)
	if recorder.Code < http.StatusOK || recorder.Code >= http.StatusMultipleChoices {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("tor settings could not be saved"))
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", nil)
}

func (h *TorAdminHandler) ValidateConfig(w http.ResponseWriter, r *http.Request) {
	patch, ok := decodeTorSettingsPatch(w, r)
	if !ok {
		return
	}
	next, ok := mergeTorSettingsPatch(w, r, patch)
	if !ok {
		return
	}
	validationErrors := config.ValidateTorConfig(next)
	issues := make([]route.TorValidationIssue, 0, len(validationErrors))
	for _, validationError := range validationErrors {
		issues = append(issues, route.TorValidationIssue{Field: validationError.Field, Message: validationError.Message})
	}
	RespondSuccessData(w, r, route.AdminTorValidationResponse{Valid: len(issues) == 0, Errors: issues})
}

func decodeTorSettingsPatch(w http.ResponseWriter, r *http.Request) (route.AdminTorSettingsPatch, bool) {
	var patch route.AdminTorSettingsPatch
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&patch); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.validation_failed"))
		return route.AdminTorSettingsPatch{}, false
	}
	return patch, true
}

func mergeTorSettingsPatch(w http.ResponseWriter, r *http.Request, patch route.AdminTorSettingsPatch) (config.TorConfig, bool) {
	current := config.GetGlobalConfig()
	if current == nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.common.internal_error"))
		return config.TorConfig{}, false
	}
	next := current.Server.Tor
	if patch.Enabled != nil {
		next.Enabled = *patch.Enabled
	}
	if patch.UseNetwork != nil {
		next.UseNetwork = *patch.UseNetwork
	}
	if patch.AllowUserPreference != nil {
		next.AllowUserPreference = *patch.AllowUserPreference
	}
	return next, true
}

// Regenerate regenerates the .onion address
// POST /{api_version}/admin/server/tor/regenerate
func (h *TorAdminHandler) Regenerate(w http.ResponseWriter, r *http.Request) {
	if h.rejectTorUnavailable(w, r) {
		return
	}
	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil || r.PostForm.Get("confirm_regenerate") != "yes" {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("address regeneration requires confirmation"))
			return
		}
	}
	// Should be retrieved from actual server config
	httpPort := 8080

	if err := h.torService.RegenerateAddress(httpPort); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		log.Printf("tor admin: regenerate_failed: %v", err)
		RespondError(w, r, http.StatusInternalServerError, "REGENERATE_FAILED", Translate(r, "errors.common.internal_error"))
		return
	}

	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}
	RespondSuccessData(w, r, route.AdminTorAddressResponse{Message: Translate(r, "success.tor.address_regenerated"), Address: h.torService.GetOnionAddress()})
}

// GenerateVanity starts vanity address generation
// POST /{api_version}/admin/server/tor/vanity/generate
func (h *TorAdminHandler) GenerateVanity(w http.ResponseWriter, r *http.Request) {
	if h.torService == nil || !h.torService.BinaryAvailable() {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("tor is unavailable"))
			return
		}
		RespondError(w, r, http.StatusConflict, "TOR_UNAVAILABLE", Translate(r, "errors.invalid_request"))
		return
	}
	var req route.TorVanityRequest
	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		req.Prefix = strings.TrimSpace(r.PostForm.Get("prefix"))
		if rawWorkers := strings.TrimSpace(r.PostForm.Get("workers")); rawWorkers != "" {
			workers, err := strconv.Atoi(rawWorkers)
			if err != nil {
				redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
				return
			}
			req.Workers = &workers
		}
	} else {
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.validation_failed"))
			return
		}
		var trailing interface{}
		if err := decoder.Decode(&trailing); err != io.EOF {
			RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.validation_failed"))
			return
		}
	}

	// binding:"required" equivalent
	if req.Prefix == "" {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("prefix is required"))
			return
		}
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", Translate(r, "errors.validation_failed"))
		return
	}

	workers := 0
	if req.Workers != nil {
		workers = *req.Workers
		if workers < 1 {
			if wantsFormSubmission(r) {
				redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("workers must be at least 1"))
				return
			}
			RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", Translate(r, "errors.validation_failed"))
			return
		}
	}
	if err := h.vanityGenerator.StartVanityGenerationWorkers(req.Prefix, workers); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		if strings.Contains(err.Error(), "already in progress") {
			RespondError(w, r, http.StatusConflict, ErrConflict, Translate(r, "errors.common.try_again"))
			return
		}
		log.Printf("tor admin: generation_failed: %v", err)
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", Translate(r, "errors.validation_failed"))
		return
	}

	// Start monitoring for completion in background
	go h.monitorVanityGeneration()
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}

	RespondSuccessData(w, r, vanityStatus(h.vanityGenerator.GetStatus()))
}

// monitorVanityGeneration watches for completion and sends notification
func (h *TorAdminHandler) monitorVanityGeneration() {
	notifyCh := h.vanityGenerator.GetNotificationChannel()
	address := <-notifyCh
	if h.notifications == nil || h.notifications.UserDB == nil {
		log.Printf("INFO: Vanity address generated: %s", address)
		return
	}
	admins, err := (&model.AdminModel{Store: h.notifications.UserDB}).GetAll()
	if err != nil {
		log.Printf("WARNING: failed to load administrators for vanity notification: %v", err)
		return
	}
	adminPath := ""
	if cfg := config.GetGlobalConfig(); cfg != nil {
		adminPath = cfg.GetAdminPath()
	}
	for _, admin := range admins {
		if !admin.IsActive {
			continue
		}
		action := &model.NotificationAction{Label: "Apply vanity address", URL: "/server/" + adminPath + "/network/tor"}
		if _, err := h.notifications.SendAdminNotification(int(admin.ID), model.NotificationTypeSuccess, model.NotificationDisplayCenter, "Vanity address ready", address, action); err != nil {
			log.Printf("WARNING: failed to send vanity notification to admin %d: %v", admin.ID, err)
		}
	}
}

// GetVanityStatus returns vanity generation status
// GET /{api_version}/admin/server/tor/vanity/status
func (h *TorAdminHandler) GetVanityStatus(w http.ResponseWriter, r *http.Request) {
	status := h.vanityGenerator.GetStatus()
	if status == nil {
		RespondSuccessData(w, r, route.TorVanityStatus{State: "idle", Candidates: h.vanityGenerator.CandidateAddresses()})
		return
	}
	RespondSuccessData(w, r, vanityStatus(status))
}

func vanityStatus(status *service.VanityGenerationStatus) route.TorVanityStatus {
	if status == nil {
		return route.TorVanityStatus{State: "idle", Candidates: []string{}}
	}
	return route.TorVanityStatus{
		State: status.State, Prefix: status.Prefix, Workers: status.Workers,
		Attempts: status.Attempts, Rate: status.Rate,
		ElapsedSeconds: status.ElapsedSeconds, Candidates: status.Candidates,
	}
}

// CancelVanity cancels vanity generation
// POST /{api_version}/admin/server/tor/vanity/cancel
func (h *TorAdminHandler) CancelVanity(w http.ResponseWriter, r *http.Request) {
	if err := h.vanityGenerator.Cancel(); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		log.Printf("tor admin: cancel_failed: %v", err)
		RespondError(w, r, http.StatusBadRequest, "CANCEL_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}

	RespondSuccessData(w, r, route.TorVanityActionResponse{Message: Translate(r, "success.tor.vanity_cancelled")})
}

// ApplyVanity applies the generated vanity keys
// POST /{api_version}/admin/server/tor/vanity/apply
func (h *TorAdminHandler) ApplyVanity(w http.ResponseWriter, r *http.Request) {
	var req route.TorVanityApplyRequest
	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		req.Address = strings.TrimSpace(r.PostForm.Get("address"))
	} else {
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil && err != io.EOF {
			RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.validation_failed"))
			return
		}
		var trailing interface{}
		if err := decoder.Decode(&trailing); err != io.EOF {
			RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.validation_failed"))
			return
		}
	}
	if req.Address == "" {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("address is required"))
			return
		}
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", Translate(r, "errors.validation_failed"))
		return
	}
	if h.torService == nil || !h.torService.BinaryAvailable() {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("tor is unavailable"))
			return
		}
		RespondError(w, r, http.StatusConflict, "TOR_UNAVAILABLE", Translate(r, "errors.invalid_request"))
		return
	}
	candidateDir := h.vanityGenerator.CandidateDirectory(req.Address)
	if candidateDir == "" {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("address is invalid"))
			return
		}
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", Translate(r, "errors.validation_failed"))
		return
	}
	if err := h.keyManager.ValidateCandidateDir(candidateDir, req.Address); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		RespondError(w, r, http.StatusNotFound, ErrNotFound, Translate(r, "errors.not_found"))
		return
	}
	if err := h.applyVanityCandidate(req.Address, 8080); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		log.Printf("tor admin: candidate_apply_failed: %v", err)
		RespondError(w, r, http.StatusInternalServerError, "APPLY_FAILED", Translate(r, "errors.common.internal_error"))
		return
	}
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}

	RespondSuccessData(w, r, route.TorVanityActionResponse{Message: Translate(r, "success.tor.vanity_applied"), Address: h.torService.GetOnionAddress()})
}

func (h *TorAdminHandler) applyVanityCandidate(address string, httpPort int) error {
	if h.torService == nil || !h.torService.BinaryAvailable() {
		return fmt.Errorf("tor is unavailable")
	}
	candidateDir := h.vanityGenerator.CandidateDirectory(address)
	if err := h.keyManager.ValidateCandidateDir(candidateDir, address); err != nil {
		return fmt.Errorf("candidate is unavailable: %w", err)
	}
	if err := h.torService.StopTorService(); err != nil {
		return fmt.Errorf("failed to stop Tor: %w", err)
	}
	if err := h.keyManager.DeleteSiteIdentity(); err != nil {
		return fmt.Errorf("failed to delete the previous Tor identity: %w", err)
	}
	if err := h.keyManager.ImportCandidateDir(candidateDir, address); err != nil {
		return fmt.Errorf("failed to move candidate into place: %w", err)
	}
	if err := h.torService.StartTorService(httpPort); err != nil {
		return fmt.Errorf("failed to restart Tor: %w", err)
	}
	if actual := strings.TrimSpace(h.torService.GetOnionAddress()); actual != address {
		return fmt.Errorf("tor published hostname %q; expected %q", actual, address)
	}
	if err := h.vanityGenerator.DeleteCandidate(address); err != nil {
		return fmt.Errorf("tor started with selected address but candidate cleanup failed: %w", err)
	}
	return nil
}

// ImportKeys imports external Tor keys
// POST /{api_version}/admin/server/tor/keys/import
func (h *TorAdminHandler) ImportKeys(w http.ResponseWriter, r *http.Request) {
	file, _, err := r.FormFile("key_file")
	if err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		RespondError(w, r, http.StatusBadRequest, "NO_FILE", Translate(r, "errors.validation_failed"))
		return
	}
	defer func() { _ = file.Close() }()
	if h.torService == nil || !h.torService.BinaryAvailable() {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("tor is unavailable"))
			return
		}
		RespondError(w, r, http.StatusConflict, "TOR_UNAVAILABLE", Translate(r, "errors.invalid_request"))
		return
	}

	// Save uploaded file temporarily
	tempRoot, err := paths.CreateTempRunDir()
	if err != nil {
		log.Printf("tor admin: save_failed: %v", err)
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		RespondError(w, r, http.StatusInternalServerError, "SAVE_FAILED", Translate(r, "errors.common.internal_error"))
		return
	}
	defer func() {
		if err := os.Remove(tempRoot); err != nil && !os.IsNotExist(err) {
			log.Printf("WARNING: tor admin: failed to remove temporary key directory: %v", err)
		}
	}()
	dest, err := os.CreateTemp(tempRoot, "tor-key-upload-*")
	if err != nil {
		log.Printf("tor admin: save_failed: %v", err)
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		RespondError(w, r, http.StatusInternalServerError, "SAVE_FAILED", Translate(r, "errors.common.internal_error"))
		return
	}
	tempPath := dest.Name()
	defer func() {
		if err := os.Remove(tempPath); err != nil && !os.IsNotExist(err) {
			log.Printf("WARNING: tor admin: failed to remove temporary key file: %v", err)
		}
	}()
	_, copyErr := io.Copy(dest, file)
	closeErr := dest.Close()
	err = errors.Join(copyErr, closeErr)
	if err != nil {
		log.Printf("tor admin: save_failed: %v", err)
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		RespondError(w, r, http.StatusInternalServerError, "SAVE_FAILED", Translate(r, "errors.common.internal_error"))
		return
	}

	address, err := h.keyManager.ImportFileToCandidate(tempPath)
	if err != nil {
		log.Printf("tor admin: import_failed: %v", err)
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		RespondError(w, r, http.StatusBadRequest, "IMPORT_FAILED", Translate(r, "errors.validation_failed"))
		return
	}

	if err := h.applyVanityCandidate(address, 8080); err != nil {
		log.Printf("tor admin: restart_failed: %v", err)
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		RespondError(w, r, http.StatusInternalServerError, "RESTART_FAILED", Translate(r, "errors.common.internal_error"))
		return
	}

	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}
	RespondSuccessData(w, r, route.TorVanityActionResponse{Message: Translate(r, "success.tor.keys_imported"), Address: address})
}
