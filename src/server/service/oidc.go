// Package service provides OIDC authentication per AI.md requirements.
package service

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	oidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	models "github.com/webappsgo/wthr/src/server/model"
)

// OIDCProviderConfig holds configuration for one OIDC provider.
type OIDCProviderConfig struct {
	Name                   string                 `json:"name"`
	DisplayName            string                 `json:"display_name"`
	Enabled                bool                   `json:"enabled"`
	Issuer                 string                 `json:"issuer_url"`
	ClientID               string                 `json:"client_id"`
	ClientSecret           string                 `json:"client_secret,omitempty"`
	RedirectURL            string                 `json:"redirect_url"`
	Scopes                 []string               `json:"scopes"`
	AutoRegister           bool                   `json:"auto_register"`
	AdminGroups            []string               `json:"admin_groups"`
	RoleMapping            map[string][]string    `json:"role_mapping"`
	GroupsClaim            string                 `json:"groups_claim"`
	UsernameClaim          string                 `json:"username_claim"`
	EmailClaim             string                 `json:"email_claim"`
	NameClaim              string                 `json:"name_claim"`
	ClaimsMapping          OIDCClaimsMapping      `json:"claims_mapping"`
	UsernameResolution     OIDCUsernameResolution `json:"username_resolution"`
	PKCE                   bool                   `json:"pkce"`
	UseState               bool                   `json:"use_state"`
	UseNonce               bool                   `json:"use_nonce"`
	DiscoveryCacheTTL      string                 `json:"discovery_cache_ttl"`
	ClockSkew              string                 `json:"clock_skew"`
	TokenRefreshInterval   string                 `json:"token_refresh_interval"`
	RPInitiatedLogout      *bool                  `json:"rp_initiated_logout"`
	BackchannelLogout      bool                   `json:"backchannel_logout"`
	RevokeSessionsOnDelete *bool                  `json:"revoke_sessions_on_delete"`
}

// OIDCClaimsMapping names the ID token claims used by the application.
type OIDCClaimsMapping struct {
	Username string `json:"username"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	Groups   string `json:"groups"`
}

// OIDCUsernameResolution controls first-login username collision behavior.
type OIDCUsernameResolution struct {
	Mode                    string `json:"mode"`
	AllowCustomOnFirstLogin *bool  `json:"allow_custom_on_first_login"`
}

// MapExternalRole resolves mapped group names using the PART34 precedence.
func MapExternalRole(groups []string, mapping map[string][]string) string {
	matched := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		matched[group] = struct{}{}
	}
	for _, role := range []string{"admin", "moderator", "user"} {
		for _, group := range mapping[role] {
			if _, ok := matched[group]; ok {
				return role
			}
		}
	}
	return "user"
}

// OIDCClaims holds the user claims extracted from an OIDC ID token.
type OIDCClaims struct {
	Sub               string
	SID               string
	IDToken           string
	RefreshToken      string
	Email             string
	EmailVerified     bool
	Name              string
	PreferredUsername string
	Groups            []string
	RawClaims         map[string]interface{}
}

// OIDCSessionState contains provider credentials and identifiers encrypted
// inside the corresponding local session record.
type OIDCSessionState struct {
	Provider     string    `json:"provider"`
	Subject      string    `json:"sub"`
	SID          string    `json:"sid,omitempty"`
	IDToken      string    `json:"id_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	RefreshedAt  time.Time `json:"refreshed_at"`
}

// OIDCBackchannelLogoutClaims contains the validated session identifiers from a logout token.
type OIDCBackchannelLogoutClaims struct {
	JTI string
	SID string
	Sub string
}

// OIDCService manages OIDC provider configuration and authentication flows.
type OIDCService struct {
	settings      *models.SettingsModel
	mu            sync.Mutex
	providerCache map[string]*oidc.Provider
	cacheExpiry   map[string]time.Time
	cacheTTL      map[string]time.Duration
}

// NewOIDCService creates an OIDC service backed by the canonical accounts.yml
// area file and secrets.yml credentials.
func NewOIDCService() *OIDCService {
	return &OIDCService{
		settings:      &models.SettingsModel{Store: database.GetServerStore()},
		providerCache: make(map[string]*oidc.Provider),
		cacheExpiry:   make(map[string]time.Time),
		cacheTTL:      make(map[string]time.Duration),
	}
}

// Enabled returns true if OIDC authentication is enabled.
func (s *OIDCService) Enabled() bool {
	return s.settings.GetBool("server.auth.oidc.enabled", false)
}

// BackchannelLogoutEnabled reports whether any configured provider exposes the receiver.
func (s *OIDCService) BackchannelLogoutEnabled() bool {
	if !s.Enabled() {
		return false
	}
	for _, provider := range s.GetProviderConfigs() {
		if provider.Enabled && provider.BackchannelLogout {
			return true
		}
	}
	return false
}

// GetProviderConfigs reads all configured OIDC providers from file-backed settings.
func (s *OIDCService) GetProviderConfigs() []OIDCProviderConfig {
	raw := s.settings.GetString("server.auth.oidc.providers", "")
	if raw == "" {
		return nil
	}
	var providers []OIDCProviderConfig
	if err := json.Unmarshal([]byte(raw), &providers); err != nil {
		return nil
	}
	var stored []map[string]json.RawMessage
	_ = json.Unmarshal([]byte(raw), &stored)
	configured := make([]OIDCProviderConfig, 0, len(providers))
	for i, provider := range providers {
		if i >= len(stored) || stored[i]["enabled"] == nil {
			provider.Enabled = true
		}
		provider.PKCE, provider.UseState, provider.UseNonce = true, true, true
		provider.DiscoveryCacheTTL = configuredDuration(provider.DiscoveryCacheTTL, time.Hour, false)
		provider.ClockSkew = configuredDuration(provider.ClockSkew, 2*time.Minute, true)
		provider.TokenRefreshInterval = configuredDuration(provider.TokenRefreshInterval, 15*time.Minute, true)
		if provider.RPInitiatedLogout == nil {
			enabled := true
			provider.RPInitiatedLogout = &enabled
		}
		if provider.RevokeSessionsOnDelete == nil {
			enabled := true
			provider.RevokeSessionsOnDelete = &enabled
		}
		if provider.UsernameResolution.Mode == "" {
			provider.UsernameResolution.Mode = "prompt_on_first_login"
		}
		if provider.UsernameResolution.AllowCustomOnFirstLogin == nil {
			allow := true
			provider.UsernameResolution.AllowCustomOnFirstLogin = &allow
		}
		if !validOIDCSecretProviderName(provider.Name) {
			continue
		}
		secret, err := config.ReadSecret("server.auth.oidc.providers." + provider.Name + ".client_secret")
		if err != nil || secret == "" {
			continue
		}
		provider.ClientSecret = secret
		configured = append(configured, provider)
	}
	return configured
}

func validOIDCSecretProviderName(name string) bool {
	if len(name) < 1 || len(name) > 48 || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for _, char := range name {
		switch {
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9', char == '-', char == '_':
		default:
			return false
		}
	}
	return true
}

func configuredDuration(value string, fallback time.Duration, allowZero bool) string {
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed < 0 || (!allowZero && parsed == 0) {
		return fallback.String()
	}
	return parsed.String()
}

// GetProviderConfig returns the config for a single named provider.
func (s *OIDCService) GetProviderConfig(name string) (*OIDCProviderConfig, error) {
	for _, p := range s.GetProviderConfigs() {
		if p.Name == name {
			cfg := p
			return &cfg, nil
		}
	}
	return nil, fmt.Errorf("OIDC provider %q not found", name)
}

// VerifyBackchannelLogout validates an OIDC Back-Channel Logout token.
func (s *OIDCService) VerifyBackchannelLogout(ctx context.Context, name, rawToken string) (*OIDCBackchannelLogoutClaims, error) {
	cfg, err := s.GetProviderConfig(name)
	if err != nil || !cfg.Enabled || !cfg.BackchannelLogout {
		return nil, fmt.Errorf("OIDC back-channel logout is disabled")
	}
	provider, err := s.getOIDCProvider(ctx, cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("load OIDC provider metadata: %w", err)
	}
	clockSkew := 2 * time.Minute
	if cfg.ClockSkew != "" {
		clockSkew, err = time.ParseDuration(cfg.ClockSkew)
		if err != nil || clockSkew < 0 {
			return nil, fmt.Errorf("invalid OIDC clock skew")
		}
	}
	verifier := provider.Verifier(&oidc.Config{
		ClientID:        cfg.ClientID,
		SkipExpiryCheck: true,
		Now:             func() time.Time { return time.Now() },
	})
	idToken, err := verifier.Verify(ctx, rawToken)
	if err != nil {
		return nil, fmt.Errorf("logout token verification failed: %w", err)
	}
	var claims map[string]interface{}
	if err := idToken.Claims(&claims); err != nil {
		return nil, fmt.Errorf("decode logout token claims: %w", err)
	}
	now := time.Now()
	issuedAt, ok := claims["iat"].(float64)
	if !ok || time.Unix(int64(issuedAt), 0).After(now.Add(clockSkew)) || time.Unix(int64(issuedAt), 0).Before(now.Add(-clockSkew)) {
		return nil, fmt.Errorf("logout token issued-at is outside the configured clock skew")
	}
	if rawExpiry, exists := claims["exp"]; exists {
		expiry, ok := rawExpiry.(float64)
		if !ok || time.Unix(int64(expiry), 0).Before(now) {
			return nil, fmt.Errorf("logout token is expired")
		}
	}
	if _, exists := claims["nonce"]; exists {
		return nil, fmt.Errorf("logout token must not contain nonce")
	}
	events, ok := claims["events"].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("logout token is missing the logout event")
	}
	if _, ok := events["http://schemas.openid.net/event/backchannel-logout"]; !ok {
		return nil, fmt.Errorf("logout token is missing the logout event")
	}
	jti, _ := claims["jti"].(string)
	sid, _ := claims["sid"].(string)
	sub := idToken.Subject
	if jti == "" || (sid == "" && sub == "") {
		return nil, fmt.Errorf("logout token is missing required identifiers")
	}
	return &OIDCBackchannelLogoutClaims{JTI: jti, SID: sid, Sub: sub}, nil
}

// TestProvider validates live discovery for a configured OIDC issuer.
func (s *OIDCService) TestProvider(ctx context.Context, name string) (*OIDCProviderConfig, error) {
	cfg, err := s.GetProviderConfig(name)
	if err != nil {
		return nil, err
	}
	if cfg.Issuer == "" || cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, fmt.Errorf("OIDC provider configuration is incomplete")
	}
	if _, err := s.getOIDCProvider(ctx, cfg.Issuer); err != nil {
		return nil, err
	}
	return cfg, nil
}

// getOIDCProvider returns (and caches) discovery metadata and its JWKS client
// for the configured discovery-cache lifetime.
func (s *OIDCService) getOIDCProvider(ctx context.Context, issuer string) (*oidc.Provider, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ttl := time.Hour
	if s.settings != nil {
		for _, cfg := range s.GetProviderConfigs() {
			if cfg.Issuer != issuer || cfg.DiscoveryCacheTTL == "" {
				continue
			}
			if parsed, parseErr := time.ParseDuration(cfg.DiscoveryCacheTTL); parseErr == nil && parsed > 0 {
				ttl = parsed
			}
			break
		}
	}
	if s.cacheTTL == nil {
		s.cacheTTL = make(map[string]time.Duration)
	}
	if p, ok := s.providerCache[issuer]; ok {
		if s.cacheTTL[issuer] == ttl && time.Now().Before(s.cacheExpiry[issuer]) {
			return p, nil
		}
	}
	p, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize OIDC provider for %q: %w", issuer, err)
	}
	s.providerCache[issuer] = p
	s.cacheExpiry[issuer] = time.Now().Add(ttl)
	s.cacheTTL[issuer] = ttl
	return p, nil
}

// oauth2Config builds an oauth2.Config for the given provider.
func (s *OIDCService) oauth2Config(cfg *OIDCProviderConfig, oidcProvider *oidc.Provider, redirectURL string) *oauth2.Config {
	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{oidc.ScopeOpenID, "profile", "email"}
	}
	return &oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		RedirectURL:  redirectURL,
		Endpoint:     oidcProvider.Endpoint(),
		Scopes:       scopes,
	}
}

// GenerateState returns a cryptographically random hex state string.
func GenerateState() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// GenerateCodeVerifier returns a PKCE code_verifier (43–128 chars, Base64URL).
func GenerateCodeVerifier() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// CodeChallenge computes the PKCE S256 code_challenge from a verifier.
func CodeChallenge(verifier string) string {
	h := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// AuthURL builds the provider's authorization URL.
// state and codeVerifier must be stored (e.g., in signed cookies) by the caller.
func (s *OIDCService) AuthURL(ctx context.Context, providerName, redirectURL, state, codeVerifier, nonce string) (string, error) {
	if state == "" || codeVerifier == "" || nonce == "" {
		return "", fmt.Errorf("OIDC state, nonce, and PKCE verifier are required")
	}
	cfg, err := s.GetProviderConfig(providerName)
	if err != nil {
		return "", err
	}
	oidcProvider, err := s.getOIDCProvider(ctx, cfg.Issuer)
	if err != nil {
		return "", err
	}
	o2cfg := s.oauth2Config(cfg, oidcProvider, redirectURL)
	challenge := CodeChallenge(codeVerifier)
	return o2cfg.AuthCodeURL(
		state,
		oauth2.S256ChallengeOption(challenge),
		oauth2.SetAuthURLParam("nonce", nonce),
	), nil
}

// RPLogoutURL returns the provider's end-session URL when discovery advertises
// one. The caller ends the local session before redirecting to this URL.
func (s *OIDCService) RPLogoutURL(ctx context.Context, providerName, idToken, postLogoutRedirectURL string) (string, bool, error) {
	cfg, err := s.GetProviderConfig(providerName)
	if err != nil {
		return "", false, err
	}
	provider, err := s.getOIDCProvider(ctx, cfg.Issuer)
	if err != nil {
		return "", false, err
	}
	var discovery struct {
		EndSessionEndpoint string `json:"end_session_endpoint"`
	}
	if err := provider.Claims(&discovery); err != nil {
		return "", false, err
	}
	if discovery.EndSessionEndpoint == "" {
		return "", false, nil
	}
	endpoint, err := url.Parse(discovery.EndSessionEndpoint)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" {
		return "", false, fmt.Errorf("provider advertised an invalid end-session endpoint")
	}
	query := endpoint.Query()
	query.Set("id_token_hint", idToken)
	query.Set("post_logout_redirect_uri", postLogoutRedirectURL)
	endpoint.RawQuery = query.Encode()
	return endpoint.String(), true, nil
}

// RefreshTokens exchanges a refresh token and returns the rotated token set.
func (s *OIDCService) RefreshTokens(ctx context.Context, providerName, refreshToken string) (*oauth2.Token, error) {
	cfg, err := s.GetProviderConfig(providerName)
	if err != nil {
		return nil, err
	}
	provider, err := s.getOIDCProvider(ctx, cfg.Issuer)
	if err != nil {
		return nil, err
	}
	token := &oauth2.Token{RefreshToken: refreshToken}
	return s.oauth2Config(cfg, provider, cfg.RedirectURL).TokenSource(ctx, token).Token()
}

// SealOIDCSessionState encrypts provider tokens using the high-entropy local
// session token as the key, so a database-only disclosure does not reveal them.
func SealOIDCSessionState(sessionToken string, state OIDCSessionState) (string, error) {
	if sessionToken == "" {
		return "", fmt.Errorf("OIDC session token is required")
	}
	plain, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	key := sha256.Sum256([]byte(sessionToken))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, plain, []byte("wthr:oidc-session:v1"))
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

// OpenOIDCSessionState decrypts OIDC session state bound to the local token.
func OpenOIDCSessionState(sessionToken, sealed string) (*OIDCSessionState, error) {
	if sessionToken == "" || sealed == "" {
		return nil, fmt.Errorf("OIDC session state is unavailable")
	}
	data, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil {
		return nil, err
	}
	key := sha256.Sum256([]byte(sessionToken))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(data) < aead.NonceSize() {
		return nil, fmt.Errorf("OIDC session state is invalid")
	}
	plain, err := aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], []byte("wthr:oidc-session:v1"))
	if err != nil {
		return nil, err
	}
	var state OIDCSessionState
	if err := json.Unmarshal(plain, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

// RefreshSessionState refreshes a provider token only after its configured
// cadence. A refresh error is returned so callers can invalidate the session.
func (s *OIDCService) RefreshSessionState(ctx context.Context, sessionToken, provider, sealed string) (string, bool, error) {
	state, err := OpenOIDCSessionState(sessionToken, sealed)
	if err != nil {
		return "", false, err
	}
	if state.Provider != provider || state.RefreshToken == "" {
		return sealed, false, nil
	}
	cfg, err := s.GetProviderConfig(provider)
	if err != nil || !cfg.Enabled {
		if err == nil {
			err = fmt.Errorf("OIDC provider is disabled")
		}
		return "", false, err
	}
	cadence := cfg.TokenRefreshCadence()
	if cadence == 0 || time.Now().UTC().Before(state.RefreshedAt.Add(cadence)) {
		return sealed, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	refreshed, err := s.RefreshTokens(ctx, provider, state.RefreshToken)
	if err != nil {
		return "", false, err
	}
	if refreshed.RefreshToken != "" {
		state.RefreshToken = refreshed.RefreshToken
	}
	state.RefreshedAt = time.Now().UTC()
	updated, err := SealOIDCSessionState(sessionToken, *state)
	return updated, true, err
}

// RPInitiatedLogoutEnabled reports the configured RP-initiated logout policy.
func (cfg *OIDCProviderConfig) RPInitiatedLogoutEnabled() bool {
	return cfg == nil || cfg.RPInitiatedLogout == nil || *cfg.RPInitiatedLogout
}

// TokenRefreshCadence returns the configured refresh interval or the required
// fifteen-minute default when it is absent or invalid.
func (cfg *OIDCProviderConfig) TokenRefreshCadence() time.Duration {
	if cfg != nil && cfg.TokenRefreshInterval != "" {
		if interval, err := time.ParseDuration(cfg.TokenRefreshInterval); err == nil && interval >= 0 {
			return interval
		}
	}
	return 15 * time.Minute
}

// ExchangeAndVerify exchanges the authorization code for tokens, verifies the ID token,
// and returns the extracted claims.
func (s *OIDCService) ExchangeAndVerify(ctx context.Context, providerName, redirectURL, code, codeVerifier, nonce string) (*OIDCClaims, error) {
	cfg, err := s.GetProviderConfig(providerName)
	if err != nil {
		return nil, err
	}
	oidcProvider, err := s.getOIDCProvider(ctx, cfg.Issuer)
	if err != nil {
		return nil, err
	}
	o2cfg := s.oauth2Config(cfg, oidcProvider, redirectURL)

	ctx2, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	token, err := o2cfg.Exchange(ctx2, code, oauth2.VerifierOption(codeVerifier))
	if err != nil {
		return nil, fmt.Errorf("code exchange failed: %w", err)
	}

	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok {
		return nil, fmt.Errorf("no id_token in response")
	}

	clockSkew := 2 * time.Minute
	if cfg.ClockSkew != "" {
		parsed, parseErr := time.ParseDuration(cfg.ClockSkew)
		if parseErr != nil || parsed < 0 {
			return nil, fmt.Errorf("invalid OIDC clock skew")
		}
		clockSkew = parsed
	}
	verifier := oidcProvider.Verifier(&oidc.Config{
		ClientID: cfg.ClientID,
		Now:      func() time.Time { return time.Now().Add(-clockSkew) },
	})
	idToken, err := verifier.Verify(ctx2, rawIDToken)
	if err != nil {
		return nil, fmt.Errorf("id_token verification failed: %w", err)
	}
	if nonce == "" || idToken.Nonce != nonce {
		return nil, fmt.Errorf("id_token nonce mismatch")
	}
	now := time.Now()
	if idToken.IssuedAt.After(now.Add(clockSkew)) || idToken.Expiry.Before(now.Add(-clockSkew)) {
		return nil, fmt.Errorf("id_token is outside the configured clock skew")
	}

	var raw map[string]interface{}
	if err := idToken.Claims(&raw); err != nil {
		return nil, fmt.Errorf("failed to extract claims: %w", err)
	}
	if rawNotBefore, exists := raw["nbf"]; exists {
		seconds, ok := rawNotBefore.(float64)
		if !ok {
			return nil, fmt.Errorf("failed to extract id_token nbf")
		}
		notBefore := time.Unix(int64(seconds), 0)
		if notBefore.After(now.Add(clockSkew)) {
			return nil, fmt.Errorf("id_token is not yet valid")
		}
	}

	claims := &OIDCClaims{
		Sub:          idToken.Subject,
		IDToken:      rawIDToken,
		RefreshToken: token.RefreshToken,
		RawClaims:    raw,
	}
	if sid, ok := raw["sid"].(string); ok {
		claims.SID = sid
	}

	usernameClaim := cfg.ClaimsMapping.Username
	if usernameClaim == "" {
		usernameClaim = cfg.UsernameClaim
	}
	if usernameClaim == "" {
		usernameClaim = "preferred_username"
	}
	emailClaim := cfg.ClaimsMapping.Email
	if emailClaim == "" {
		emailClaim = cfg.EmailClaim
	}
	if emailClaim == "" {
		emailClaim = "email"
	}
	nameClaim := cfg.ClaimsMapping.Name
	if nameClaim == "" {
		nameClaim = cfg.NameClaim
	}
	if nameClaim == "" {
		nameClaim = "name"
	}
	groupsClaim := cfg.ClaimsMapping.Groups
	if groupsClaim == "" {
		groupsClaim = cfg.GroupsClaim
	}
	if groupsClaim == "" {
		groupsClaim = "groups"
	}

	if v, ok := raw[emailClaim].(string); ok {
		claims.Email = v
	}
	if v, ok := raw["email_verified"].(bool); ok {
		claims.EmailVerified = v
	}
	if v, ok := raw[nameClaim].(string); ok {
		claims.Name = v
	}
	if v, ok := raw[usernameClaim].(string); ok {
		claims.PreferredUsername = v
	}
	if v, ok := raw[groupsClaim]; ok {
		switch g := v.(type) {
		case []interface{}:
			for _, item := range g {
				if s, ok := item.(string); ok {
					claims.Groups = append(claims.Groups, s)
				}
			}
		case []string:
			claims.Groups = g
		}
	}

	return claims, nil
}

// IsAdminGroup returns true if any of the user's groups match an admin group in the provider config.
func (s *OIDCService) IsAdminGroup(cfg *OIDCProviderConfig, userGroups []string) bool {
	for _, adminGroup := range cfg.AdminGroups {
		for _, userGroup := range userGroups {
			if strings.EqualFold(adminGroup, userGroup) {
				return true
			}
		}
	}
	return false
}
