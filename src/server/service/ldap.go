// Package service provides LDAP authentication per AI.md requirements.
package service

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	ldap "github.com/go-ldap/ldap/v3"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	models "github.com/webappsgo/wthr/src/server/model"
)

// LDAPConfig holds LDAP connection settings read from the accounts.yml area file.
type LDAPConfig struct {
	Enabled            bool                   `json:"enabled"`
	AutoRegister       bool                   `json:"auto_register"`
	Name               string                 `json:"name"`
	DisplayName        string                 `json:"display_name"`
	Server             string                 `json:"server"`
	Port               int                    `json:"port"`
	TLSMode            string                 `json:"tls_mode"`
	BindDN             string                 `json:"bind_dn"`
	BindPass           string                 `json:"-"`
	BaseDN             string                 `json:"base_dn"`
	UserFilter         string                 `json:"user_filter"`
	UsernameAttribute  string                 `json:"username_attribute"`
	EmailAttribute     string                 `json:"email_attribute"`
	NameAttribute      string                 `json:"name_attribute"`
	GroupsAttribute    string                 `json:"groups_attribute"`
	UniqueIDAttribute  string                 `json:"unique_id_attribute"`
	AdminGroups        []string               `json:"admin_groups"`
	RoleMapping        map[string][]string    `json:"role_mapping"`
	UsernameResolution OIDCUsernameResolution `json:"username_resolution"`
	AttributeMapping   map[string]string      `json:"attribute_mapping,omitempty"`
}

// LDAPProviderTestResult contains only safe connection-test details.
type LDAPProviderTestResult struct {
	Groups []string
}

type LDAPIdentity struct {
	Email       string
	DisplayName string
	ExternalID  string
	DN          string
	Groups      []string
}

// LDAPService authenticates users against an LDAP directory.
type LDAPService struct {
	settings *models.SettingsModel
}

// TestProvider performs a bounded service bind and sample directory lookup.
func (s *LDAPService) TestProvider(ctx context.Context, cfg LDAPConfig) (LDAPProviderTestResult, error) {
	if cfg.Server == "" || cfg.Port < 1 || cfg.Port > 65535 || cfg.BaseDN == "" || cfg.BindDN == "" || cfg.BindPass == "" {
		return LDAPProviderTestResult{}, fmt.Errorf("LDAP provider configuration is incomplete")
	}
	conn, err := dialLDAPProvider(ctx, cfg)
	if err != nil {
		return LDAPProviderTestResult{}, err
	}
	defer func() { _ = conn.Close() }()
	if err := conn.Bind(cfg.BindDN, cfg.BindPass); err != nil {
		return LDAPProviderTestResult{}, fmt.Errorf("LDAP service bind failed: %w", err)
	}
	groupsAttribute := cfg.GroupsAttribute
	if groupsAttribute == "" {
		groupsAttribute = "memberOf"
	}
	request := ldap.NewSearchRequest(cfg.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 1, 10, false, "(objectClass=*)", []string{groupsAttribute}, nil)
	result, err := conn.Search(request)
	if err != nil {
		return LDAPProviderTestResult{}, fmt.Errorf("LDAP sample lookup failed: %w", err)
	}
	var groups []string
	if len(result.Entries) > 0 {
		groups = result.Entries[0].GetAttributeValues(groupsAttribute)
	}
	return LDAPProviderTestResult{Groups: groups}, nil
}

func dialLDAPProvider(ctx context.Context, cfg LDAPConfig) (*ldap.Conn, error) {
	mode := cfg.TLSMode
	if mode == "" {
		if cfg.Port == 636 {
			mode = "ldaps"
		} else {
			mode = "starttls"
		}
	}
	address := net.JoinHostPort(cfg.Server, fmt.Sprint(cfg.Port))
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	var conn *ldap.Conn
	var err error
	switch mode {
	case "ldaps":
		conn, err = ldap.DialURL("ldaps://"+address, ldap.DialWithTLSConfig(&tls.Config{ServerName: cfg.Server, MinVersion: tls.VersionTLS12}), ldap.DialWithDialer(dialer))
	case "starttls", "none":
		conn, err = ldap.DialURL("ldap://"+address, ldap.DialWithDialer(dialer))
	default:
		return nil, fmt.Errorf("unsupported LDAP TLS mode")
	}
	if err != nil {
		return nil, err
	}
	conn.SetTimeout(10 * time.Second)
	if mode == "starttls" {
		if err := conn.StartTLS(&tls.Config{ServerName: cfg.Server, MinVersion: tls.VersionTLS12}); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("LDAP StartTLS failed: %w", err)
		}
	}
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetTimeout(time.Until(deadline))
	}
	return conn, nil
}

// NewLDAPService creates an LDAP service backed by file-based settings.
func NewLDAPService() *LDAPService {
	return &LDAPService{settings: &models.SettingsModel{Store: database.GetServerStore()}}
}

// Config reads LDAP settings from accounts.yml and bind credentials from secrets.yml.
func (s *LDAPService) Config() LDAPConfig {
	bindPass, _ := config.ReadSecret("server.auth.ldap.bind_password")
	return LDAPConfig{
		Enabled:    s.settings.GetBool("server.auth.ldap.enabled", false),
		Server:     s.settings.GetString("server.auth.ldap.server", ""),
		Port:       s.settings.GetInt("server.auth.ldap.port", 389),
		BindDN:     s.settings.GetString("server.auth.ldap.bind_dn", ""),
		BindPass:   bindPass,
		BaseDN:     s.settings.GetString("server.auth.ldap.base_dn", ""),
		UserFilter: s.settings.GetString("server.auth.ldap.user_filter", "(uid=%s)"),
	}
}

// Enabled reports whether LDAP authentication is globally enabled.
func (s *LDAPService) Enabled() bool {
	return s.settings.GetBool("server.auth.ldap.enabled", false)
}

// ProviderConfigs reads the named LDAP provider list and its separately stored secrets.
func (s *LDAPService) ProviderConfigs() []LDAPConfig {
	raw := s.settings.GetString("server.auth.ldap.providers", "")
	var providers []LDAPConfig
	if raw == "" || json.Unmarshal([]byte(raw), &providers) != nil {
		return nil
	}
	var stored []map[string]json.RawMessage
	_ = json.Unmarshal([]byte(raw), &stored)
	validProviders := make([]LDAPConfig, 0, len(providers))
	for i, provider := range providers {
		if i >= len(stored) || stored[i]["enabled"] == nil {
			provider.Enabled = true
		}
		if provider.UsernameResolution.Mode == "" {
			provider.UsernameResolution.Mode = "prompt_on_first_login"
		}
		if provider.UsernameResolution.AllowCustomOnFirstLogin == nil {
			allow := true
			provider.UsernameResolution.AllowCustomOnFirstLogin = &allow
		}
		if provider.RoleMapping == nil {
			provider.RoleMapping = map[string][]string{}
		}
		if !validLDAPProviderName(provider.Name) {
			continue
		}
		secret, _ := config.ReadSecret("server.auth.ldap.providers." + provider.Name + ".bind_password")
		provider.BindPass = secret
		if provider.Port == 0 {
			if provider.TLSMode == "ldaps" {
				provider.Port = 636
			} else {
				provider.Port = 389
			}
		}
		if provider.UserFilter == "" {
			provider.UserFilter = "(uid=%s)"
		}
		if provider.UniqueIDAttribute == "" {
			provider.UniqueIDAttribute = "entryUUID"
		}
		validProviders = append(validProviders, provider)
	}
	return validProviders
}

// ProviderConfig returns one named LDAP provider.
func (s *LDAPService) ProviderConfig(name string) (LDAPConfig, error) {
	for _, provider := range s.ProviderConfigs() {
		if provider.Name == name {
			return provider, nil
		}
	}
	return LDAPConfig{}, fmt.Errorf("LDAP provider %q not found", name)
}

func validLDAPProviderName(name string) bool {
	if len(name) == 0 || len(name) > 48 || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for _, char := range name {
		if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '-' && char != '_' {
			return false
		}
	}
	return true
}

// Authenticate verifies the username and password against the LDAP directory.
// Returns the user's email and display name on success.
func (s *LDAPService) Authenticate(username, password string) (email, displayName string, err error) {
	email, displayName, _, err = s.authenticate(username, password, s.Config())
	return email, displayName, err
}

// AuthenticateProvider verifies credentials against one named LDAP provider.
func (s *LDAPService) AuthenticateProvider(name, username, password string) (email, displayName string, err error) {
	email, displayName, _, err = s.AuthenticateProviderIdentity(name, username, password)
	return email, displayName, err
}

// AuthenticateProviderIdentity returns the configured stable unique-ID attribute.
func (s *LDAPService) AuthenticateProviderIdentity(name, username, password string) (email, displayName, externalID string, err error) {
	cfg, err := s.ProviderConfig(name)
	if err != nil {
		return "", "", "", err
	}
	return s.authenticate(username, password, cfg)
}

func (s *LDAPService) AuthenticateProviderDetails(name, username, password string) (LDAPIdentity, error) {
	email, displayName, externalID, err := s.AuthenticateProviderIdentity(name, username, password)
	if err != nil {
		return LDAPIdentity{}, err
	}
	cfg, err := s.ProviderConfig(name)
	if err != nil {
		return LDAPIdentity{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := dialLDAPProvider(ctx, cfg)
	if err != nil {
		return LDAPIdentity{}, fmt.Errorf("failed to connect to LDAP server: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.Bind(cfg.BindDN, cfg.BindPass); err != nil {
		return LDAPIdentity{}, fmt.Errorf("LDAP service bind failed: %w", err)
	}
	filter := strings.ReplaceAll(cfg.UserFilter, "{username}", ldap.EscapeFilter(username))
	if strings.Contains(filter, "%s") {
		filter = fmt.Sprintf(filter, ldap.EscapeFilter(username))
	}
	if filter == "" {
		filter = "(uid=" + ldap.EscapeFilter(username) + ")"
	}
	uniqueIDAttribute := cfg.UniqueIDAttribute
	if uniqueIDAttribute == "" {
		uniqueIDAttribute = "entryUUID"
	}
	groupsAttribute := cfg.GroupsAttribute
	if groupsAttribute == "" {
		groupsAttribute = "memberOf"
	}
	request := ldap.NewSearchRequest(cfg.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 2, 10, false, filter, []string{uniqueIDAttribute, groupsAttribute}, nil)
	result, err := conn.Search(request)
	if err != nil {
		return LDAPIdentity{}, fmt.Errorf("LDAP identity lookup failed: %w", err)
	}
	for _, entry := range result.Entries {
		if entry.GetAttributeValue(uniqueIDAttribute) == externalID {
			return LDAPIdentity{Email: email, DisplayName: displayName, ExternalID: externalID, DN: entry.DN, Groups: entry.GetAttributeValues(groupsAttribute)}, nil
		}
	}
	return LDAPIdentity{}, fmt.Errorf("LDAP identity changed during lookup")
}

func (s *LDAPService) authenticate(username, password string, cfg LDAPConfig) (email, displayName, externalID string, err error) {
	if !cfg.Enabled {
		return "", "", "", fmt.Errorf("LDAP authentication is not enabled")
	}
	if cfg.Server == "" || cfg.BaseDN == "" {
		return "", "", "", fmt.Errorf("LDAP is not fully configured")
	}
	if username == "" || password == "" {
		return "", "", "", fmt.Errorf("username and password are required")
	}

	if cfg.TLSMode == "none" && cfg.Server != "localhost" && cfg.Server != "127.0.0.1" && cfg.Server != "::1" {
		return "", "", "", fmt.Errorf("plaintext LDAP is allowed only for localhost testing")
	}
	if cfg.TLSMode == "" {
		if cfg.Port == 636 {
			cfg.TLSMode = "ldaps"
		} else {
			cfg.TLSMode = "starttls"
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := dialLDAPProvider(ctx, cfg)
	if err != nil {
		return "", "", "", fmt.Errorf("failed to connect to LDAP server: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if cfg.BindDN != "" {
		if bindErr := conn.Bind(cfg.BindDN, cfg.BindPass); bindErr != nil {
			return "", "", "", fmt.Errorf("LDAP service bind failed: %w", bindErr)
		}
	}

	filter := strings.ReplaceAll(cfg.UserFilter, "{username}", ldap.EscapeFilter(username))
	if strings.Contains(filter, "%s") {
		filter = fmt.Sprintf(filter, ldap.EscapeFilter(username))
	}
	if filter == "" {
		filter = "(uid=" + ldap.EscapeFilter(username) + ")"
	}
	uniqueIDAttribute := cfg.UniqueIDAttribute
	if uniqueIDAttribute == "" {
		uniqueIDAttribute = "entryUUID"
	}
	emailAttribute := cfg.EmailAttribute
	if emailAttribute == "" {
		emailAttribute = "mail"
	}
	displayNameAttribute := cfg.NameAttribute
	if displayNameAttribute == "" {
		displayNameAttribute = "cn"
	}
	searchReq := ldap.NewSearchRequest(
		cfg.BaseDN,
		ldap.ScopeWholeSubtree,
		ldap.NeverDerefAliases,
		1,
		10,
		false,
		filter,
		[]string{"dn", emailAttribute, displayNameAttribute, "displayName", "sn", "givenName", uniqueIDAttribute},
		nil,
	)

	result, err := conn.Search(searchReq)
	if err != nil {
		return "", "", "", fmt.Errorf("LDAP search failed: %w", err)
	}
	if len(result.Entries) == 0 {
		return "", "", "", fmt.Errorf("invalid credentials")
	}

	userDN := result.Entries[0].DN
	if err = conn.Bind(userDN, password); err != nil {
		if ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
			return "", "", "", fmt.Errorf("invalid credentials")
		}
		return "", "", "", fmt.Errorf("invalid credentials")
	}

	entry := result.Entries[0]
	externalID = entry.GetAttributeValue(uniqueIDAttribute)
	if cfg.Name != "" && externalID == "" {
		return "", "", "", fmt.Errorf("LDAP provider is missing its configured unique ID attribute")
	}
	email = entry.GetAttributeValue(emailAttribute)
	displayName = entry.GetAttributeValue(displayNameAttribute)
	if displayName == "" {
		cn := entry.GetAttributeValue("cn")
		given := entry.GetAttributeValue("givenName")
		sn := entry.GetAttributeValue("sn")
		switch {
		case cn != "":
			displayName = cn
		case given != "" || sn != "":
			displayName = strings.TrimSpace(given + " " + sn)
		default:
			displayName = username
		}
	}

	return email, displayName, externalID, nil
}
