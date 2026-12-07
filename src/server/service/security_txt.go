package service

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
	paths "github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/server/model"
)

// SecurityTxtService handles security.txt generation per RFC 9116
type SecurityTxtService struct {
	settingsModel *model.SettingsModel
	keyDir        string
}

// NewSecurityTxtService creates a new security.txt service
func NewSecurityTxtService(settingsModel *model.SettingsModel) *SecurityTxtService {
	return &SecurityTxtService{
		settingsModel: settingsModel,
		keyDir:        filepath.Join(paths.GetConfigDir(), "security"),
	}
}

// Generate creates a security.txt file following RFC 9116
func (s *SecurityTxtService) Generate(baseURL string) string {
	var lines []string
	cfg := config.GetGlobalConfig()

	// Contact (required): the repo's private vulnerability reporting URL, then the instance
	// security-report form with the current security_id, last the mailto address (PART 11)
	reportURL := ""
	if cfg != nil {
		reportURL = strings.TrimSpace(cfg.Web.Security.ReportURL)
	}
	if reportURL != "" {
		lines = append(lines, fmt.Sprintf("Contact: %s", reportURL))
	}
	if s.settingsModel.Store != nil && (cfg == nil || cfg.Server.Pages.Contact.Enabled) {
		if id, err := CurrentSecurityID(s.settingsModel.Store); err == nil {
			lines = append(lines, fmt.Sprintf("Contact: %s/server/contact?security_id=%s", baseURL, id))
		}
	}
	contact := ""
	if cfg != nil {
		contact = strings.TrimSpace(cfg.Server.Contact.Security.Email)
	}
	for _, c := range strings.Split(contact, ",") {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if !strings.HasPrefix(c, "mailto:") && !strings.HasPrefix(c, "http") && strings.Contains(c, "@") {
			c = "mailto:" + c
		}
		lines = append(lines, fmt.Sprintf("Contact: %s", c))
	}

	// Expires (required) - Auto-renew 1 year from now
	expiresStr := ""
	if cfg != nil {
		expiresStr = strings.TrimSpace(cfg.Web.Security.Expires)
	}
	var expires time.Time
	if expiresStr != "" {
		expires, _ = time.Parse(time.RFC3339, expiresStr)
	}
	if expires.IsZero() || expires.Before(time.Now()) {
		expires = time.Now().AddDate(1, 0, 0)
	}
	lines = append(lines, fmt.Sprintf("Expires: %s", expires.Format(time.RFC3339)))

	if cfg != nil && !strings.Contains(baseURL, ".onion") && !strings.Contains(baseURL, ".i2p") {
		languages := append([]string{cfg.Server.I18n.DefaultLanguage}, cfg.Server.I18n.AvailableLanguages...)
		languages = uniqueLanguages(languages)
		if len(languages) > 1 {
			lines = append(lines, "Preferred-Languages: "+strings.Join(languages, ", "))
		}
	}

	// Encryption is present only while the project keypair exists.
	if s.settingsModel.Store != nil && NewPGPKeyManager(s.settingsModel.Store, s.keyDir).Exists() {
		lines = append(lines, fmt.Sprintf("Encryption: %s/.well-known/pgp-key.asc", baseURL))
	}
	lines = append(lines, fmt.Sprintf("Policy: %s/server/security/policy", baseURL))

	// Build the final security.txt content
	var content strings.Builder

	// Add comment header
	content.WriteString("# Security Contact Information\n")
	fmt.Fprintf(&content, "# Generated: %s\n", time.Now().Format(time.RFC3339))
	content.WriteString("# This file follows RFC 9116\n")
	content.WriteString("# https://www.rfc-editor.org/rfc/rfc9116.html\n\n")

	// Add all fields
	for _, line := range lines {
		content.WriteString(line + "\n")
	}

	return content.String()
}

func uniqueLanguages(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}

// GetConfig returns current security.txt configuration
func (s *SecurityTxtService) GetConfig() map[string]interface{} {
	return map[string]interface{}{
		"contact":    s.settingsModel.GetString("security.contact", ""),
		"expires":    s.settingsModel.GetString("security.expires", ""),
		"languages":  s.settingsModel.GetString("security.languages", "en"),
		"canonical":  s.settingsModel.GetString("security.canonical", ""),
		"report_url": s.settingsModel.GetString("web.security.report_url", ""),
		"keyservers": s.settingsModel.GetString("web.security.keyservers", ""),
		"hiring":     s.settingsModel.GetString("security.hiring", ""),
	}
}

// UpdateConfig updates security.txt configuration
func (s *SecurityTxtService) UpdateConfig(config map[string]string) error {
	for key, value := range config {
		settingKey := "security." + key
		if err := s.settingsModel.SetString(settingKey, value); err != nil {
			return err
		}
	}
	return nil
}

// CheckExpiry checks if security.txt needs renewal
func (s *SecurityTxtService) CheckExpiry() (bool, time.Duration) {
	expiresStr := s.settingsModel.GetString("security.expires", "")
	if expiresStr == "" {
		// Needs renewal
		return true, 0
	}

	expires, err := time.Parse(time.RFC3339, expiresStr)
	if err != nil {
		return true, 0
	}

	// If expired or expiring within 30 days, needs renewal
	until := time.Until(expires)
	needsRenewal := until < 30*24*time.Hour

	return needsRenewal, until
}

// AutoRenew automatically renews the expiry date
func (s *SecurityTxtService) AutoRenew() error {
	// 1 year from now
	expires := time.Now().AddDate(1, 0, 0)
	return s.settingsModel.SetString("security.expires", expires.Format(time.RFC3339))
}
