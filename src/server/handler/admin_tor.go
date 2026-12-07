package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/common/display"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/service"
)

// TorAdminHandler handles Tor administration endpoints
type TorAdminHandler struct {
	torService      *service.TorService
	vanityGenerator *service.VanityGenerator
	keyManager      *service.TorKeyManager
}

// NewTorAdminHandler creates a new Tor admin handler
func NewTorAdminHandler(torService *service.TorService, dataDir string) *TorAdminHandler {
	return &TorAdminHandler{
		torService:      torService,
		vanityGenerator: service.NewVanityGenerator(),
		keyManager:      service.NewTorKeyManager(dataDir + "/tor"),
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
	publicKey, privateKey, err := h.vanityGenerator.GetKeys()
	if err != nil {
		return "", fmt.Errorf("no keys available: %w", err)
	}
	if err := h.keyManager.ImportKeys(publicKey, privateKey); err != nil {
		return "", fmt.Errorf("failed to import keys: %w", err)
	}
	if err := h.torService.RegenerateAddress(httpPort); err != nil {
		return "", fmt.Errorf("failed to restart Tor: %w", err)
	}
	return h.torService.GetOnionAddress(), nil
}

func (h *TorAdminHandler) ImportTorKeys(publicKey, privateKey []byte, httpPort int) (string, error) {
	if err := h.keyManager.ImportKeys(publicKey, privateKey); err != nil {
		return "", fmt.Errorf("failed to import keys: %w", err)
	}
	if err := h.torService.RegenerateAddress(httpPort); err != nil {
		return "", fmt.Errorf("failed to restart Tor: %w", err)
	}
	return h.torService.GetOnionAddress(), nil
}

func (h *TorAdminHandler) ExportTorKeys() ([]byte, []byte, error) {
	publicKey, privateKey, err := h.keyManager.ExportKeys()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to export keys: %w", err)
	}
	return publicKey, privateKey, nil
}

// GetStatus returns Tor service status
// GET /{api_version}/admin/server/tor/status
func (h *TorAdminHandler) GetStatus(w http.ResponseWriter, r *http.Request) {
	status := h.torService.GetStatus()
	cfg := h.torService.Config()
	RespondSuccess(w, r, "", map[string]interface{}{
		"status": status,
		"config": map[string]interface{}{
			"use_network":                   cfg.UseNetwork,
			"allow_user_preference":         cfg.AllowUserPreference,
			"max_circuits":                  cfg.MaxCircuits,
			"startup_timeout":               cfg.StartupTimeout,
			"circuit_timeout":               cfg.CircuitTimeout,
			"bootstrap_timeout":             cfg.BootstrapTimeout,
			"safe_logging":                  cfg.SafeLogging,
			"max_streams_per_circuit":       cfg.MaxStreamsPerCircuit,
			"close_circuit_on_stream_limit": cfg.CloseCircuitOnStreamLimit,
			"bandwidth_rate":                cfg.BandwidthRate,
			"bandwidth_burst":               cfg.BandwidthBurst,
			"max_monthly_bandwidth":         cfg.MaxMonthlyBandwidth,
			"num_intro_points":              cfg.NumIntroPoints,
			"virtual_port":                  cfg.VirtualPort,
		},
	})
}

// RestartAPI restarts the managed Tor process and returns its resulting state.
func (h *TorAdminHandler) RestartAPI(w http.ResponseWriter, r *http.Request) {
	if h.torService == nil {
		RespondError(w, r, http.StatusServiceUnavailable, ErrServiceUnavail, "Tor service is unavailable")
		return
	}
	if err := h.torService.Restart(); err != nil {
		RespondError(w, r, http.StatusBadGateway, ErrExternalService, "Tor could not be restarted")
		return
	}
	RespondSuccess(w, r, "Tor restarted", map[string]interface{}{"status": h.torService.GetStatus()})
}

// GetHealth returns Tor service health status
// GET /{api_version}/admin/server/tor/health
func (h *TorAdminHandler) GetHealth(w http.ResponseWriter, r *http.Request) {
	health := h.torService.GetHealthStatus()

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"health": health,
	})
}

type torSettingsPatch struct {
	Binary                    *string `json:"binary"`
	Expose                    *bool   `json:"expose"`
	ContactEmail              *string `json:"contact_email"`
	UseNetwork                *bool   `json:"use_network"`
	AllowUserPreference       *bool   `json:"allow_user_preference"`
	MaxCircuits               *int    `json:"max_circuits"`
	StartupTimeout            *int    `json:"startup_timeout"`
	CircuitTimeout            *int    `json:"circuit_timeout"`
	BootstrapTimeout          *int    `json:"bootstrap_timeout"`
	SafeLogging               *bool   `json:"safe_logging"`
	MaxStreamsPerCircuit      *int    `json:"max_streams_per_circuit"`
	CloseCircuitOnStreamLimit *bool   `json:"close_circuit_on_stream_limit"`
	BandwidthRate             *string `json:"bandwidth_rate"`
	BandwidthBurst            *string `json:"bandwidth_burst"`
	MaxMonthlyBandwidth       *string `json:"max_monthly_bandwidth"`
	NumIntroPoints            *int    `json:"num_intro_points"`
	VirtualPort               *int    `json:"virtual_port"`
}

func (h *TorAdminHandler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	patch, ok := decodeTorSettingsPatch(w, r)
	if !ok {
		return
	}
	if patch == (torSettingsPatch{}) {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "at least one Tor setting is required")
		return
	}
	next, ok := mergeTorSettingsPatch(w, r, patch)
	if !ok {
		return
	}
	if validationErrors := config.ValidateTorConfig(next); len(validationErrors) > 0 {
		RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, "Tor settings are invalid", map[string]interface{}{"errors": validationErrors})
		return
	}
	if errors := config.UpdateTorConfig(next); len(errors) > 0 {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Tor settings could not be saved", map[string]interface{}{"errors": errors})
		return
	}
	h.torService.SetConfig(next)
	status := h.torService.GetStatus()
	if h.torService.IsRunning() {
		if err := h.torService.Restart(); err != nil {
			RespondError(w, r, http.StatusBadGateway, ErrExternalService, "Tor settings were saved but the process did not restart")
			return
		}
		status = h.torService.GetStatus()
	}
	RespondSuccess(w, r, "Configuration saved", map[string]interface{}{"success": true, "status": status})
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
	RespondSuccess(w, r, "", map[string]interface{}{"valid": len(validationErrors) == 0, "errors": validationErrors})
}

func decodeTorSettingsPatch(w http.ResponseWriter, r *http.Request) (torSettingsPatch, bool) {
	var patch torSettingsPatch
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&patch); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.common.invalid_request_body"))
		return torSettingsPatch{}, false
	}
	return patch, true
}

func mergeTorSettingsPatch(w http.ResponseWriter, r *http.Request, patch torSettingsPatch) (config.TorConfig, bool) {
	current := config.GetGlobalConfig()
	if current == nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Tor configuration is unavailable")
		return config.TorConfig{}, false
	}
	next := current.Server.Tor
	if patch.Binary != nil {
		next.Binary = strings.TrimSpace(*patch.Binary)
	}
	if patch.Expose != nil {
		next.Expose = *patch.Expose
	}
	if patch.ContactEmail != nil {
		next.ContactEmail = strings.TrimSpace(*patch.ContactEmail)
	}
	if patch.UseNetwork != nil {
		next.UseNetwork = *patch.UseNetwork
	}
	if patch.AllowUserPreference != nil {
		next.AllowUserPreference = *patch.AllowUserPreference
	}
	if patch.MaxCircuits != nil {
		next.MaxCircuits = *patch.MaxCircuits
	}
	if patch.StartupTimeout != nil {
		next.StartupTimeout = *patch.StartupTimeout
	}
	if patch.CircuitTimeout != nil {
		next.CircuitTimeout = *patch.CircuitTimeout
	}
	if patch.BootstrapTimeout != nil {
		next.BootstrapTimeout = *patch.BootstrapTimeout
	}
	if patch.SafeLogging != nil {
		next.SafeLogging = *patch.SafeLogging
	}
	if patch.MaxStreamsPerCircuit != nil {
		next.MaxStreamsPerCircuit = *patch.MaxStreamsPerCircuit
	}
	if patch.CloseCircuitOnStreamLimit != nil {
		next.CloseCircuitOnStreamLimit = *patch.CloseCircuitOnStreamLimit
	}
	if patch.BandwidthRate != nil {
		next.BandwidthRate = strings.TrimSpace(*patch.BandwidthRate)
	}
	if patch.BandwidthBurst != nil {
		next.BandwidthBurst = strings.TrimSpace(*patch.BandwidthBurst)
	}
	if patch.MaxMonthlyBandwidth != nil {
		next.MaxMonthlyBandwidth = strings.TrimSpace(*patch.MaxMonthlyBandwidth)
	}
	if patch.NumIntroPoints != nil {
		next.NumIntroPoints = *patch.NumIntroPoints
	}
	if patch.VirtualPort != nil {
		next.VirtualPort = *patch.VirtualPort
	}
	return next, true
}

// Regenerate regenerates the .onion address
// POST /{api_version}/admin/server/tor/regenerate
func (h *TorAdminHandler) Regenerate(w http.ResponseWriter, r *http.Request) {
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
		RespondError(w, r, http.StatusInternalServerError, "REGENERATE_FAILED", Translate(r, "errors.tor.regenerate_failed"))
		return
	}

	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"message": Translate(r, "success.tor.address_regenerated"),
		"address": h.torService.GetOnionAddress(),
	})
}

// GenerateVanity starts vanity address generation
// POST /{api_version}/admin/server/tor/vanity/generate
func (h *TorAdminHandler) GenerateVanity(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Prefix string `json:"prefix"`
	}
	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		req.Prefix = strings.TrimSpace(r.PostForm.Get("prefix"))
	} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.tor.invalid_prefix"))
		return
	}

	// binding:"required" equivalent
	if req.Prefix == "" {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("prefix is required"))
			return
		}
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.tor.invalid_prefix"))
		return
	}

	if err := h.vanityGenerator.StartVanityGeneration(req.Prefix); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		log.Printf("tor admin: generation_failed: %v", err)
		RespondError(w, r, http.StatusBadRequest, "GENERATION_FAILED", Translate(r, "errors.tor.generation_failed"))
		return
	}

	// Start monitoring for completion in background
	go h.monitorVanityGeneration()
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"message": fmt.Sprintf("Started generating vanity address with prefix: %s", req.Prefix),
		"status":  h.vanityGenerator.GetStatus(),
	})
}

// monitorVanityGeneration watches for completion and sends notification
func (h *TorAdminHandler) monitorVanityGeneration() {
	notifyCh := h.vanityGenerator.GetNotificationChannel()
	address := <-notifyCh

	// Notification sent via notification service
	fmt.Printf("%s Vanity address generated: %s\n", display.Emoji("🎉", "*"), address)
}

// GetVanityStatus returns vanity generation status
// GET /{api_version}/admin/server/tor/vanity/status
func (h *TorAdminHandler) GetVanityStatus(w http.ResponseWriter, r *http.Request) {
	status := h.vanityGenerator.GetStatus()

	if status == nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"running": false,
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"running":        status.Running,
		"prefix":         status.Prefix,
		"start_time":     status.StartTime,
		"attempts":       status.Attempts,
		"estimated_time": status.EstimatedTime,
		"address":        status.Address,
	})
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
		RespondError(w, r, http.StatusBadRequest, "CANCEL_FAILED", Translate(r, "errors.tor.cancel_failed"))
		return
	}
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"message": Translate(r, "success.tor.vanity_cancelled"),
	})
}

// ApplyVanity applies the generated vanity keys
// POST /{api_version}/admin/server/tor/vanity/apply
func (h *TorAdminHandler) ApplyVanity(w http.ResponseWriter, r *http.Request) {
	// Get generated keys
	publicKey, privateKey, err := h.vanityGenerator.GetKeys()
	if err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		log.Printf("tor admin: no_keys: %v", err)
		RespondError(w, r, http.StatusBadRequest, "NO_KEYS", Translate(r, "errors.tor.no_keys"))
		return
	}

	// Import keys
	if err := h.keyManager.ImportKeys(publicKey, privateKey); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		log.Printf("tor admin: import_failed: %v", err)
		RespondError(w, r, http.StatusInternalServerError, "IMPORT_FAILED", Translate(r, "errors.tor.import_failed"))
		return
	}

	// Restart Tor with new keys
	httpPort := 8080
	if err := h.torService.RegenerateAddress(httpPort); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		log.Printf("tor admin: restart_failed: %v", err)
		RespondError(w, r, http.StatusInternalServerError, "RESTART_FAILED", Translate(r, "errors.tor.restart_failed"))
		return
	}
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"message": Translate(r, "success.tor.vanity_applied"),
		"address": h.torService.GetOnionAddress(),
	})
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
		RespondError(w, r, http.StatusBadRequest, "NO_FILE", Translate(r, "errors.tor.no_key_file"))
		return
	}
	defer func() { _ = file.Close() }()

	// Save uploaded file temporarily
	tempRoot, err := os.MkdirTemp(os.TempDir(), "webappsgo-wthr-tor-")
	if err != nil {
		log.Printf("tor admin: save_failed: %v", err)
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		RespondError(w, r, http.StatusInternalServerError, "SAVE_FAILED", Translate(r, "errors.tor.save_failed"))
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
		RespondError(w, r, http.StatusInternalServerError, "SAVE_FAILED", Translate(r, "errors.tor.save_failed"))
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
		RespondError(w, r, http.StatusInternalServerError, "SAVE_FAILED", Translate(r, "errors.tor.save_failed"))
		return
	}

	// Import from file
	if err := h.keyManager.ImportFromFile(tempPath); err != nil {
		log.Printf("tor admin: import_failed: %v", err)
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		RespondError(w, r, http.StatusBadRequest, "IMPORT_FAILED", Translate(r, "errors.tor.import_failed"))
		return
	}

	// Restart Tor with new keys
	httpPort := 8080
	if err := h.torService.RegenerateAddress(httpPort); err != nil {
		log.Printf("tor admin: restart_failed: %v", err)
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		RespondError(w, r, http.StatusInternalServerError, "RESTART_FAILED", Translate(r, "errors.tor.restart_failed"))
		return
	}

	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/network/tor"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"message": Translate(r, "success.tor.keys_imported"),
		"address": h.torService.GetOnionAddress(),
	})
}

// ExportKeys exports current Tor keys
// GET /{api_version}/admin/server/tor/keys/export
func (h *TorAdminHandler) ExportKeys(w http.ResponseWriter, r *http.Request) {
	publicKey, privateKey, err := h.keyManager.ExportKeys()
	if err != nil {
		log.Printf("tor admin: export_failed: %v", err)
		RespondError(w, r, http.StatusInternalServerError, "EXPORT_FAILED", Translate(r, "errors.tor.export_failed"))
		return
	}

	// Return private key file for download
	w.Header().Set("Content-Disposition", "attachment; filename=hs_ed25519_secret_key")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(privateKey)))

	// Write key in Tor format (32-byte header + 32-byte key)
	header := []byte("== ed25519v1-secret: type0 ==")
	padding := make([]byte, 32-len(header))
	for _, part := range [][]byte{header, padding, privateKey} {
		if _, err := w.Write(part); err != nil {
			log.Printf("tor admin: export_write_failed: %v", err)
			return
		}
	}

	// Public key can be derived from private
	_ = publicKey
}
