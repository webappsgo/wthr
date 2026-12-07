package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/mail"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/ssl"
	"github.com/webappsgo/wthr/src/util"
)

const (
	sslLastAttemptRow = "ssl.last_attempt_at"
	sslLastErrorRow   = "ssl.last_error_code"
)

// GetSSLSettings returns configured TLS settings and safe active-certificate metadata.
func (h *SSLHandler) GetSSLSettings(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.admin.ssl.dns_save_failed"))
		return
	}
	letsencrypt := cfg.Server.SSL.LetsEncrypt
	var expiresAt interface{}
	source := "none"
	if cert, err := h.getCertificateInfo(); err == nil {
		expiresAt = cert.NotAfter.UTC().Format(time.RFC3339)
		source = sslCertificateSource(h, cfg, cert)
	}
	lastAttempt, lastError := readSSLAttempt(h.db)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"enabled": cfg.Server.SSL.Enabled,
		"letsencrypt": map[string]interface{}{
			"enabled": letsencrypt.Enabled, "email": letsencrypt.Email,
			"challenge": letsencrypt.Challenge, "dns_provider": letsencrypt.DNSProvider,
		},
		"domains":            letsencrypt.Domains,
		"certificate_source": source,
		"expires_at":         expiresAt,
		"last_attempt_at":    lastAttempt,
		"last_error_code":    lastError,
	})
}

// UpdateSSLSettings applies the writable SSL settings as one validated config update.
func (h *SSLHandler) UpdateSSLSettings(w http.ResponseWriter, r *http.Request) {
	isForm := wantsFormSubmission(r)
	body := make(map[string]json.RawMessage)
	if isForm {
		if err := r.ParseForm(); err != nil {
			RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.invalid_request"))
			return
		}
		body["enabled"], _ = json.Marshal(formBoolean(r.PostForm["enabled"]))
		le := map[string]interface{}{
			"enabled":      formBoolean(r.PostForm["letsencrypt.enabled"]),
			"email":        r.PostForm.Get("letsencrypt.email"),
			"challenge":    r.PostForm.Get("letsencrypt.challenge"),
			"dns_provider": r.PostForm.Get("letsencrypt.dns_provider"),
		}
		body["letsencrypt"], _ = json.Marshal(le)
		body["domains"], _ = json.Marshal(splitSSLFormDomains(r.PostForm.Get("domains")))
	} else if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		BadRequest(w, r, Translate(r, "errors.admin.admins.invalid_request_body"))
		return
	}
	for key := range body {
		if key != "enabled" && key != "letsencrypt" && key != "domains" {
			BadRequest(w, r, Translate(r, "errors.invalid_request"))
			return
		}
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.admin.ssl.dns_save_failed"))
		return
	}
	previous := cfg.Server.SSL
	next := previous
	decode := func(raw json.RawMessage, dst interface{}) bool {
		return json.Unmarshal(raw, dst) == nil
	}
	if raw, exists := body["enabled"]; exists && !decode(raw, &next.Enabled) {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}
	if raw, exists := body["domains"]; exists && !decode(raw, &next.LetsEncrypt.Domains) {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}
	if raw, exists := body["letsencrypt"]; exists {
		var fields map[string]json.RawMessage
		if !decode(raw, &fields) {
			BadRequest(w, r, Translate(r, "errors.invalid_request"))
			return
		}
		for key, value := range fields {
			switch key {
			case "enabled":
				if !decode(value, &next.LetsEncrypt.Enabled) {
					BadRequest(w, r, Translate(r, "errors.invalid_request"))
					return
				}
			case "email":
				if !decode(value, &next.LetsEncrypt.Email) {
					BadRequest(w, r, Translate(r, "errors.invalid_request"))
					return
				}
			case "challenge":
				if !decode(value, &next.LetsEncrypt.Challenge) {
					BadRequest(w, r, Translate(r, "errors.invalid_request"))
					return
				}
			case "dns_provider":
				if !decode(value, &next.LetsEncrypt.DNSProvider) {
					BadRequest(w, r, Translate(r, "errors.invalid_request"))
					return
				}
			default:
				BadRequest(w, r, Translate(r, "errors.invalid_request"))
				return
			}
		}
	}
	next.LetsEncrypt.Email = strings.TrimSpace(next.LetsEncrypt.Email)
	next.LetsEncrypt.Challenge = strings.TrimSpace(next.LetsEncrypt.Challenge)
	next.LetsEncrypt.DNSProvider = strings.TrimSpace(next.LetsEncrypt.DNSProvider)
	next.LetsEncrypt.Domains = normalizeSSLDomains(next.LetsEncrypt.Domains)
	if !isSSLChallengeType(next.LetsEncrypt.Challenge) || (next.LetsEncrypt.DNSProvider != "" && !service.IsDNSProviderName(next.LetsEncrypt.DNSProvider)) || !validSSLDomains(next.LetsEncrypt.Domains) || (next.LetsEncrypt.Email != "" && !validSSLEmail(next.LetsEncrypt.Email)) || (next.LetsEncrypt.Enabled && (next.LetsEncrypt.Email == "" || len(next.LetsEncrypt.Domains) == 0)) {
		RespondError(w, r, http.StatusUnprocessableEntity, ErrInvalidInput, Translate(r, "errors.admin.ssl.invalid_challenge_type"))
		return
	}
	cfg.Server.SSL = next
	if err := config.SaveConfig(cfg); err != nil {
		cfg.Server.SSL = previous
		InternalError(w, r, Translate(r, "errors.admin.ssl.dns_save_failed"))
		return
	}
	if next.LetsEncrypt.DNSProvider != previous.LetsEncrypt.DNSProvider {
		if err := service.ClearDNSValidated(h.db); err != nil {
			log.Printf("WARNING: DNS validation timestamp could not be cleared")
		}
	}
	if isForm {
		redirectAdminForm(w, r, adminPagePath(r, "/ssl"), "flash.settings_saved", "errors.admin.ssl.dns_save_failed", nil)
		return
	}
	status := http.StatusOK
	if next.Enabled != previous.Enabled {
		status = http.StatusAccepted
	}
	writeJSON(w, status, map[string]interface{}{"saved": true, "restart_required": status == http.StatusAccepted})
}

func formBoolean(values []string) bool {
	for _, value := range values {
		if value == "true" || value == "on" {
			return true
		}
	}
	return false
}

func validSSLEmail(value string) bool {
	address, err := mail.ParseAddress(value)
	return err == nil && address.Address == value
}

func normalizeSSLDomains(domains []string) []string {
	seen := make(map[string]bool, len(domains))
	result := make([]string, 0, len(domains))
	for _, domain := range domains {
		domain = strings.ToLower(strings.TrimSpace(domain))
		if domain != "" && !seen[domain] {
			seen[domain] = true
			result = append(result, domain)
		}
	}
	sort.Strings(result)
	return result
}

func validSSLDomains(domains []string) bool {
	for _, domain := range domains {
		domain = strings.TrimPrefix(domain, "*.")
		if !util.IsValidHost(domain, false, "") {
			return false
		}
	}
	return true
}

func sslCertificateSource(h *SSLHandler, cfg *config.AppConfig, cert *CertificateInfo) string {
	if cfg == nil {
		return "none"
	}
	certPath := strings.TrimSpace(cfg.Server.SSL.Cert)
	if certPath != "" {
		clean := filepath.Clean(certPath)
		if strings.HasPrefix(clean, "/etc/letsencrypt/") || clean == "/etc/letsencrypt" {
			return "system"
		}
		return "user"
	}
	for _, domain := range cert.DNSNames {
		if location, _ := ssl.FindCertificate(h.certsDir, domain, time.Now()); location != nil {
			return string(location.Owner)
		}
	}
	return "none"
}

func readSSLAttempt(db *database.Store) (interface{}, interface{}) {
	if db == nil {
		return nil, nil
	}
	var attempted, lastError string
	if err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		"SELECT value FROM app_secrets WHERE name = ?", sslLastAttemptRow).Scan(&attempted); err != nil {
		return nil, nil
	}
	if err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		"SELECT value FROM app_secrets WHERE name = ?", sslLastErrorRow).Scan(&lastError); err != nil || lastError == "" {
		return attempted, nil
	}
	return attempted, lastError
}

func (h *SSLHandler) recordSSLAttempt(err error) {
	if h.db == nil {
		return
	}
	lastError := ""
	if err != nil {
		lastError = "CERTIFICATE_REQUEST_FAILED"
	}
	_, _ = database.ExecContext(context.Background(), h.db, database.TimeoutWrite,
		`INSERT INTO app_secrets (name, value, updated_at) VALUES (?, ?, CURRENT_TIMESTAMP) ON CONFLICT(name) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`,
		sslLastAttemptRow, time.Now().UTC().Format(time.RFC3339))
	if lastError == "" {
		_, _ = database.ExecContext(context.Background(), h.db, database.TimeoutWrite,
			`DELETE FROM app_secrets WHERE name = ?`, sslLastErrorRow)
	} else {
		_, _ = database.ExecContext(context.Background(), h.db, database.TimeoutWrite,
			`INSERT INTO app_secrets (name, value, updated_at) VALUES (?, ?, CURRENT_TIMESTAMP) ON CONFLICT(name) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`,
			sslLastErrorRow, lastError)
	}
}

var dnsCredentialNamePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

type dnsCredentialVariable struct {
	Name string `json:"name"`
	Set  bool   `json:"set"`
}

type dnsCredentialRequest struct {
	Credentials     map[string]json.RawMessage `json:"credentials"`
	Clear           bool                       `json:"clear"`
	CurrentPassword string                     `json:"current_password"`
}

// dnsCredentialVariables lists configured names and known common-provider names, never values.
func dnsCredentialVariables(provider string, stored map[string]string) []dnsCredentialVariable {
	names := make(map[string]bool, len(stored))
	for name := range stored {
		names[name] = true
	}
	known := map[string][]string{
		"cloudflare":   {"CF_DNS_API_TOKEN", "CF_API_EMAIL", "CF_API_KEY"},
		"route53":      {"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_REGION"},
		"digitalocean": {"DO_AUTH_TOKEN"},
		"godaddy":      {"GODADDY_API_KEY", "GODADDY_API_SECRET"},
		"namecheap":    {"NAMECHEAP_API_USER", "NAMECHEAP_API_KEY"},
		"rfc2136":      {"DNSUPDATE_NAMESERVER", "DNSUPDATE_TSIG_KEY", "DNSUPDATE_TSIG_SECRET", "DNSUPDATE_TSIG_ALGORITHM"},
		"dnsupdate":    {"DNSUPDATE_NAMESERVER", "DNSUPDATE_TSIG_KEY", "DNSUPDATE_TSIG_SECRET", "DNSUPDATE_TSIG_ALGORITHM"},
	}
	for _, name := range known[provider] {
		names[name] = false
	}
	ordered := make([]string, 0, len(names))
	for name := range names {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	variables := make([]dnsCredentialVariable, 0, len(ordered))
	for _, name := range ordered {
		_, set := stored[name]
		variables = append(variables, dnsCredentialVariable{Name: name, Set: set})
	}
	return variables
}

func currentDNSCredentials(cfg *config.AppConfig) (map[string]string, error) {
	if cfg == nil {
		return nil, errors.New("configuration unavailable")
	}
	return util.OpenDNSCredentials(cfg.Server.Security.EncryptionKey, cfg.Server.SSL.LetsEncrypt.DNSCredentials)
}

// DNSCredentialVariableNames returns configured variable names for the password-only form.
func DNSCredentialVariableNames() []string {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return nil
	}
	credentials, err := currentDNSCredentials(cfg)
	if err != nil {
		return nil
	}
	variables := dnsCredentialVariables(cfg.Server.SSL.LetsEncrypt.DNSProvider, credentials)
	names := make([]string, 0, len(variables))
	for _, variable := range variables {
		names = append(names, variable.Name)
	}
	return names
}

// GetDNSCredentials returns configured variable names and their set state only.
func (h *SSLHandler) GetDNSCredentials(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.admin.ssl.dns_save_failed"))
		return
	}
	credentials, err := currentDNSCredentials(cfg)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.ssl.dns_save_failed"))
		return
	}
	var validatedAt interface{}
	if validated, ok := service.DNSValidatedAt(h.db); ok {
		validatedAt = validated.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"provider":     cfg.Server.SSL.LetsEncrypt.DNSProvider,
		"variables":    dnsCredentialVariables(cfg.Server.SSL.LetsEncrypt.DNSProvider, credentials),
		"validated_at": validatedAt,
	})
}

func decodeDNSCredentialRequest(w http.ResponseWriter, r *http.Request, form bool) (dnsCredentialRequest, bool) {
	var request dnsCredentialRequest
	if form {
		if err := r.ParseForm(); err != nil {
			RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.invalid_request"))
			return request, false
		}
		request.CurrentPassword = r.PostForm.Get("current_password")
		request.Clear = r.PostForm.Get("clear") == "on"
		request.Credentials = make(map[string]json.RawMessage)
		for name, values := range r.PostForm {
			if !strings.HasPrefix(name, "credential[") || !strings.HasSuffix(name, "]") || len(values) == 0 {
				continue
			}
			key := strings.TrimSuffix(strings.TrimPrefix(name, "credential["), "]")
			if strings.TrimSpace(values[0]) == "" {
				continue
			}
			encoded, _ := json.Marshal(values[0])
			request.Credentials[key] = encoded
		}
		return request, true
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		BadRequest(w, r, Translate(r, "errors.admin.admins.invalid_request_body"))
		return request, false
	}
	return request, true
}

// SaveDNSCredentials replaces or clears selected write-only DNS provider credentials.
func (h *SSLHandler) SaveDNSCredentials(w http.ResponseWriter, r *http.Request) {
	isForm := wantsFormSubmission(r)
	request, ok := decodeDNSCredentialRequest(w, r, isForm)
	if !ok {
		return
	}
	adminID, ok := confirmAdminPassword(w, r, request.CurrentPassword)
	if !ok {
		return
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil || cfg.Server.Security.EncryptionKey == "" {
		InternalError(w, r, Translate(r, "errors.admin.ssl.dns_encryption_unavailable"))
		return
	}
	current := cfg.Server.SSL.LetsEncrypt
	if current.DNSProvider == "" || !service.IsDNSProviderName(current.DNSProvider) {
		RespondError(w, r, http.StatusUnprocessableEntity, ErrBadRequest, Translate(r, "errors.admin.ssl.dns_provider_unsupported"))
		return
	}
	credentials, err := currentDNSCredentials(cfg)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.ssl.dns_save_failed"))
		return
	}
	previousCredentials := make(map[string]string, len(credentials))
	for name, value := range credentials {
		previousCredentials[name] = value
	}
	if request.Clear {
		credentials = make(map[string]string)
	} else {
		for name, raw := range request.Credentials {
			if !dnsCredentialNamePattern.MatchString(name) {
				RespondError(w, r, http.StatusUnprocessableEntity, ErrBadRequest, Translate(r, "errors.admin.ssl.dns_credential_name_invalid"))
				return
			}
			if string(raw) == "null" {
				delete(credentials, name)
				continue
			}
			var value string
			if err := json.Unmarshal(raw, &value); err != nil || utf8.RuneCountInString(value) > 4096 {
				RespondError(w, r, http.StatusUnprocessableEntity, ErrBadRequest, Translate(r, "errors.admin.ssl.dns_credential_name_invalid"))
				return
			}
			credentials[name] = value
		}
	}
	changedNames := make([]string, 0)
	for name, value := range credentials {
		if currentValue, exists := previousCredentials[name]; !exists || currentValue != value {
			changedNames = append(changedNames, name)
		}
	}
	for name := range cfg.Server.SSL.LetsEncrypt.DNSCredentials {
		if _, exists := credentials[name]; !exists {
			changedNames = append(changedNames, name)
		}
	}
	sort.Strings(changedNames)

	warnings := []string{}
	if _, providerErr := service.NewDNSProvider(current.DNSProvider, credentials); providerErr != nil {
		var dnsErr *service.DNSProviderError
		if errors.As(providerErr, &dnsErr) {
			warnings = append(warnings, dnsErr.Variables...)
			sort.Strings(warnings)
		}
	}
	sealed := make(map[string]string, len(credentials))
	for name, value := range credentials {
		if prior, exists := current.DNSCredentials[name]; exists {
			opened, openErr := util.OpenDNSCredentials(cfg.Server.Security.EncryptionKey, map[string]string{name: prior})
			if openErr == nil && opened[name] == value {
				sealed[name] = prior
				continue
			}
		}
		stored, sealErr := util.SealDNSCredential(cfg.Server.Security.EncryptionKey, value)
		if sealErr != nil {
			InternalError(w, r, Translate(r, "errors.admin.ssl.dns_save_failed"))
			return
		}
		sealed[name] = stored
	}
	cfg.Server.SSL.LetsEncrypt.DNSCredentials = sealed
	if err := config.SaveConfig(cfg); err != nil {
		cfg.Server.SSL.LetsEncrypt = current
		log.Printf("ERROR: DNS credential settings could not be saved")
		InternalError(w, r, Translate(r, "errors.admin.ssl.dns_save_failed"))
		return
	}
	if len(changedNames) > 0 {
		if err := service.ClearDNSValidated(h.db); err != nil {
			log.Printf("WARNING: DNS validation timestamp could not be cleared")
		}
	}
	if auditLogger, exists := reqctx.GetValue(r.Context(), "auditLogger"); exists {
		if logger, isLogger := auditLogger.(*service.AuditLogger); isLogger {
			_ = logger.LogSuccess("config.updated", "configuration", "admin", strconv.FormatInt(adminID, 10), util.TrustedGetClientIP(r), map[string]interface{}{
				"resource": "ssl.dns_credentials", "variables": changedNames,
			})
		}
	}
	if isForm {
		redirectAdminForm(w, r, adminPagePath(r, "/ssl"), "success.admin.ssl.dns_saved", "errors.admin.ssl.dns_save_failed", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"saved": true, "variables": dnsCredentialVariables(current.DNSProvider, credentials), "warnings": warnings,
	})
}

// applyDNSSolver gives a dns-01 request the lego provider built from stored credentials.
func (h *SSLHandler) applyDNSSolver(challengeType string) error {
	if challengeType != "dns-01" || h.leService == nil {
		return nil
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return nil
	}
	solver, err := service.ConfiguredDNSSolver(cfg.Server.SSL.LetsEncrypt, cfg.Server.Security.EncryptionKey)
	if err != nil {
		log.Printf("ERROR: DNS provider credentials could not construct the solver")
		return err
	}
	h.leService.SetDNSSolver(solver)
	return nil
}

// recordDNSValidated stores the validation time after a dns-01 issuance through a provider.
func (h *SSLHandler) recordDNSValidated(challengeType string) {
	if challengeType != "dns-01" {
		return
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil || cfg.Server.SSL.LetsEncrypt.DNSProvider == "" {
		return
	}
	if err := service.MarkDNSValidated(h.db); err != nil {
		log.Printf("WARNING: dns_validated_at was not recorded")
	}
}
