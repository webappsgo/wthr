package handler

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

type SetupHandler struct {
	DB *database.Store
}

func setupAdminBasePath() string {
	if cfg, _ := config.CurrentConfig(); cfg != nil {
		return "/server/" + cfg.GetAdminPath()
	}
	return "/server/administration"
}

// ShowSetupTokenEntry shows the setup token entry form
// AI.md: First step of setup - user must enter setup token displayed in console
func (h *SetupHandler) ShowSetupTokenEntry(w http.ResponseWriter, r *http.Request) {
	middleware.RenderHTML(w, r, http.StatusOK, "page/setup_token.tmpl", PublicTemplateData(r, map[string]interface{}{
		"Title": Translate(r, "setup.server_setup_enter_setup_token")}))
}

// VerifySetupTokenAtAdmin validates the initial token POST at the setup URL
// and renders the first wizard step.
func (h *SetupHandler) VerifySetupTokenAtAdmin(w http.ResponseWriter, r *http.Request) {
	// Get admin path from config
	cfg, _ := config.CurrentConfig()
	adminPath := "/server/administration"
	if cfg != nil {
		adminPath = "/server/" + cfg.GetAdminPath()
	}

	title := "Weather"
	if cfg != nil && cfg.Server.Branding.Title != "" {
		title = cfg.Server.Branding.Title
	}

	setupToken := r.PostFormValue("setup_token")
	if setupToken == "" {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "admin/setup_token.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":      title + " - Setup",
			"admin_path": adminPath,
			"branding": map[string]interface{}{
				"Title": title,
			},
			"error": Translate(r, "errors.setup.setup_token_is_required")}))
		return
	}

	// Validate setup token against stored hash
	configDir := paths.GetConfigDir()
	valid, err := util.ValidateSetupToken(configDir, setupToken)
	if err != nil {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "admin/setup_token.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":      title + " - Setup",
			"admin_path": adminPath,
			"branding": map[string]interface{}{
				"Title": title,
			},
			"error": Translate(r, "errors.setup.setup_token_not_found_or_already_used")}))
		return
	}

	if !valid {
		middleware.RenderHTML(w, r, http.StatusUnauthorized, "admin/setup_token.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":      title + " - Setup",
			"admin_path": adminPath,
			"branding": map[string]interface{}{
				"Title": title,
			},
			"error": Translate(r, "errors.setup.invalid_setup_token")}))
		return
	}
	scope, scopeErr := util.SetupTokenRecoveryScope(configDir)
	if scopeErr != nil {
		InternalError(w, r, Translate(r, "errors.setup.database_error"))
		return
	}
	if scope == "restore" {
		if err := util.DeleteSetupToken(configDir); err != nil {
			InternalError(w, r, Translate(r, "errors.setup.database_error"))
			return
		}
		if logger := setupAuditLogger(r); logger != nil {
			_ = logger.LogSuccess("admin.restore_verified", "authentication", "system", "primary_admin", util.TrustedGetClientIP(r), nil)
		}
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if scope == "credentials" {
		h.renderCredentialsRecovery(w, r, http.StatusOK, "", "")
		return
	}

	// Render the first setup step in this response so its hidden field can carry
	// the validated token without server-side or URL persistence.
	h.ShowAdminSetup(w, r)
}

// VerifySetupToken validates the setup token (API endpoint)
// AI.md: Setup token stored as SHA-256 hash in {config_dir}/setup_token.txt
func (h *SetupHandler) VerifySetupToken(w http.ResponseWriter, r *http.Request) {
	var input struct {
		SetupToken string `json:"setup_token"`
	}

	authorization := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authorization) >= len("Bearer ") && strings.EqualFold(authorization[:len("Bearer ")], "Bearer ") {
		input.SetupToken = strings.TrimSpace(authorization[len("Bearer "):])
	}

	if input.SetupToken == "" {
		BadRequest(w, r, Translate(r, "errors.setup.setup_token_is_required"))
		return
	}

	// Validate setup token against stored hash
	configDir := paths.GetConfigDir()
	valid, err := util.ValidateSetupToken(configDir, input.SetupToken)
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.setup.setup_token_not_found_or_already_used"))
		return
	}

	if !valid {
		Unauthorized(w, r, Translate(r, "errors.setup.invalid_setup_token"))
		return
	}

	scope, scopeErr := util.SetupTokenRecoveryScope(configDir)
	if scopeErr != nil {
		InternalError(w, r, Translate(r, "errors.setup.database_error"))
		return
	}
	if scope == "restore" {
		if err := util.DeleteSetupToken(configDir); err != nil {
			InternalError(w, r, Translate(r, "errors.setup.database_error"))
			return
		}
		if logger := setupAuditLogger(r); logger != nil {
			_ = logger.LogSuccess("admin.restore_verified", "authentication", "system", "primary_admin", util.TrustedGetClientIP(r), nil)
		}
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, route.SetupVerifyResponse{OK: true, Data: route.SetupVerifyData{Valid: true, Scope: scope}})
}

// RecoverPrimaryCredentials applies the credentials recovery contract to both
// the browser form and the setup-token API.
func (h *SetupHandler) RecoverPrimaryCredentials(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequestToken(w, r) {
		return
	}
	scope, err := util.SetupTokenRecoveryScope(paths.GetConfigDir())
	if err != nil || scope != "credentials" {
		RespondError(w, r, http.StatusConflict, "SETUP_STEP_ORDER", Translate(r, "errors.invalid_request"))
		return
	}
	apiRequest := strings.HasPrefix(r.URL.Path, "/api/")
	var password, confirm string
	if apiRequest {
		var input route.SetupRecoveryRequest
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			BadRequest(w, r, "Invalid recovery request")
			return
		}
		password = input.Password
	} else {
		password = r.PostFormValue("password")
		confirm = r.PostFormValue("confirm_password")
	}
	if !apiRequest && password != confirm {
		h.renderCredentialsRecovery(w, r, http.StatusBadRequest, "Passwords do not match", "")
		return
	}
	logger := setupAuditLogger(r)
	createdLogger := false
	if logger == nil {
		logger, err = service.NewAuditLogger(paths.GetLogDir())
		if err != nil {
			InternalError(w, r, Translate(r, "errors.setup.database_error"))
			return
		}
		createdLogger = true
	}
	if createdLogger {
		defer func() {
			if err := logger.Close(); err != nil {
				log.Printf("ERROR: close setup recovery audit logger: %v", err)
			}
		}()
	}
	recovery := &service.SetupRecoveryService{UsersDB: database.GetUsersStore(), ServerDB: database.GetServerStore(), Audit: logger}
	profileToken, err := recovery.RecoverPrimaryCredentials(r.Context(), paths.GetConfigDir(), password, util.TrustedGetClientIP(r))
	if err != nil {
		if errors.Is(err, service.ErrSetupRecoveryOrder) {
			RespondError(w, r, http.StatusConflict, "SETUP_STEP_ORDER", Translate(r, "errors.invalid_request"))
			return
		}
		if model.IsPasswordPolicyError(err) {
			if apiRequest {
				ValidationFailed(w, r, "Password does not meet the configured policy", map[string]interface{}{"field": "password"})
			} else {
				h.renderCredentialsRecovery(w, r, http.StatusBadRequest, "Password does not meet the configured policy", "")
			}
			return
		}
		InternalError(w, r, Translate(r, "errors.setup.database_error"))
		return
	}
	if apiRequest {
		writeJSON(w, http.StatusOK, route.SetupRecoveryResponse{OK: true, Data: route.SetupRecoveryData{Token: profileToken}})
		return
	}
	h.renderCredentialsRecovery(w, r, http.StatusOK, "", profileToken)
}

func setupAuditLogger(r *http.Request) *service.AuditLogger {
	value, _ := reqctx.GetValue(r.Context(), "auditLogger")
	logger, _ := value.(*service.AuditLogger)
	return logger
}

func (h *SetupHandler) renderCredentialsRecovery(w http.ResponseWriter, r *http.Request, status int, errorMessage, profileToken string) {
	adminPath := setupAdminBasePath()
	middleware.RenderHTML(w, r, status, "page/setup_recovery.tmpl", PublicTemplateData(r, map[string]interface{}{
		"Title":        "Administrator credential recovery",
		"SetupToken":   setupRequestToken(r),
		"AdminPath":    adminPath,
		"Error":        errorMessage,
		"ProfileToken": profileToken,
	}))
}

func validateSetupRequestToken(r *http.Request) error {
	token := setupRequestToken(r)
	if token == "" {
		return fmt.Errorf("setup token is required")
	}
	valid, err := util.ValidateSetupToken(paths.GetConfigDir(), token)
	if err != nil || !valid {
		return fmt.Errorf("invalid or expired setup token")
	}
	return nil
}

func setupRequestToken(r *http.Request) string {
	authorization := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authorization) >= len("Bearer ") && strings.EqualFold(authorization[:len("Bearer ")], "Bearer ") {
		return strings.TrimSpace(authorization[len("Bearer "):])
	}
	if r.ParseForm() == nil {
		return strings.TrimSpace(r.FormValue("setup_token"))
	}
	return ""
}

func requireSetupRequestToken(w http.ResponseWriter, r *http.Request) bool {
	authorization := strings.TrimSpace(r.Header.Get("Authorization"))
	hasBearer := len(authorization) >= len("Bearer ") && strings.EqualFold(authorization[:len("Bearer ")], "Bearer ")
	if !hasBearer {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			Unauthorized(w, r, Translate(r, "errors.setup.invalid_setup_token"))
			return false
		}
		if r.ParseForm() != nil || !middleware.ValidateCSRFRequest(r) {
			Forbidden(w, r, Translate(r, "errors.csrf.csrf_validation_failed"))
			return false
		}
	}
	if err := validateSetupRequestToken(r); err != nil {
		Unauthorized(w, r, Translate(r, "errors.setup.invalid_setup_token"))
		return false
	}
	return true
}

// ShowAdminSetup shows the admin creation form
// AI.md: Setup wizard step - create Primary Admin
func (h *SetupHandler) ShowAdminSetup(w http.ResponseWriter, r *http.Request) {
	cfg, _ := config.CurrentConfig()
	title := "Weather"
	if cfg != nil && cfg.Server.Branding.Title != "" {
		title = cfg.Server.Branding.Title
	}

	middleware.RenderHTML(w, r, http.StatusOK, "page/setup_admin.tmpl", PublicTemplateData(r, map[string]interface{}{
		"Title":      Translate(r, "setup.create_administrator") + " - " + title,
		"SetupToken": setupRequestToken(r),
	}))
}

// setupError renders error for form submissions or returns JSON for API
func (h *SetupHandler) setupError(w http.ResponseWriter, r *http.Request, status int, errorMsg string) {
	// Check Accept header to determine response type
	accept := r.Header.Get("Accept")
	if strings.Contains(accept, "application/json") {
		RespondError(w, r, status, "VALIDATION_FAILED", errorMsg)
		return
	}

	// HTML form submission - re-render form with error
	cfg, _ := config.CurrentConfig()
	title := "Weather"
	if cfg != nil && cfg.Server.Branding.Title != "" {
		title = cfg.Server.Branding.Title
	}

	middleware.RenderHTML(w, r, status, "page/setup_admin.tmpl", PublicTemplateData(r, map[string]interface{}{
		"Title":      Translate(r, "setup.create_administrator") + " - " + title,
		"error":      errorMsg,
		"SetupToken": setupRequestToken(r),
	}))
}

// CreateAdmin creates the Primary Admin account
// AI.md: Setup creates Primary Admin, requires setup token verification
// AI.md requirements: Works without JavaScript - form POST returns redirect
func (h *SetupHandler) CreateAdmin(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequestToken(w, r) {
		return
	}
	setupModel := &model.SetupModel{Store: database.GetUsersStore()}
	if err := setupModel.RequireStepOrder("account"); err != nil {
		RespondError(w, r, http.StatusConflict, "SETUP_STEP_ORDER", Translate(r, "errors.invalid_request"))
		return
	}
	progress, progressErr := setupModel.Progress()
	if progressErr != nil {
		InternalError(w, r, Translate(r, "errors.setup.database_error"))
		return
	}
	if progress.Account == "done" {
		RespondError(w, r, http.StatusConflict, "SETUP_STEP_ORDER", Translate(r, "errors.invalid_request"))
		return
	}

	var input struct {
		Username        string `json:"username"`
		Email           string `json:"email"`
		Password        string `json:"password"`
		ConfirmPassword string `json:"confirm_password"`
	}

	// Accept both JSON and form data
	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			h.setupError(w, r, http.StatusBadRequest, Translate(r, "errors.setup.invalid_form_data"))
			return
		}
	} else {
		if err := r.ParseForm(); err != nil {
			h.setupError(w, r, http.StatusBadRequest, Translate(r, "errors.setup.invalid_form_data"))
			return
		}
		input.Username = r.FormValue("username")
		input.Email = r.FormValue("email")
		input.Password = r.FormValue("password")
		input.ConfirmPassword = r.FormValue("confirm_password")
	}

	// Validate email
	email := strings.TrimSpace(input.Email)
	if email == "" {
		h.setupError(w, r, http.StatusBadRequest, Translate(r, "errors.setup.email_is_required"))
		return
	}
	// Basic email validation
	if !strings.Contains(email, "@") || !strings.Contains(email, ".") {
		h.setupError(w, r, http.StatusBadRequest, Translate(r, "errors.setup.invalid_email_format"))
		return
	}

	// Set default username if empty
	username := strings.TrimSpace(input.Username)
	if username == "" {
		username = "steward"
	}

	// Normalize username
	username = strings.ToLower(username)

	// AI.md requirements: syntax and length rules, never an admin section name
	if err := util.ValidateAdminUsername(username); err != nil {
		h.setupError(w, r, http.StatusBadRequest, Translate(r, "errors.setup.invalid_username"))
		return
	}

	var password string
	var generatedPassword string
	var err error

	if input.Password == "" && input.ConfirmPassword == "" {
		// Generate random password (32 characters, alphanumeric + special)
		for attempt := 0; attempt < 16; attempt++ {
			generatedPassword, err = generateRandomPassword(32)
			if err != nil || model.ValidatePassword(generatedPassword) == nil {
				break
			}
		}
		if err != nil || model.ValidatePassword(generatedPassword) != nil {
			h.setupError(w, r, http.StatusInternalServerError, Translate(r, "errors.setup.failed_to_generate_secure_password"))
			return
		}
		password = generatedPassword
	} else {
		// Use custom password - must be confirmed
		if input.Password == "" {
			h.setupError(w, r, http.StatusBadRequest, Translate(r, "errors.setup.password_is_required"))
			return
		}
		if model.ValidatePassword(input.Password) != nil {
			h.setupError(w, r, http.StatusBadRequest, Translate(r, "errors.common.password_policy_invalid"))
			return
		}
		if input.Password != input.ConfirmPassword {
			h.setupError(w, r, http.StatusBadRequest, Translate(r, "errors.setup.passwords_do_not_match"))
			return
		}
		password = input.Password
	}

	// Check if admin username already exists in admins
	var count int
	err = database.QueryRowContext(context.Background(), database.GetUsersStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM admins WHERE username = ?", username).Scan(&count)
	if err != nil {
		h.setupError(w, r, http.StatusInternalServerError, Translate(r, "errors.setup.database_error"))
		return
	}

	if count > 0 {
		h.setupError(w, r, http.StatusConflict, Translate(r, "errors.setup.username_already_exists"))
		return
	}

	// Hash password using Argon2id (AI.md requirements requirement)
	hashedPassword, err := util.HashPassword(password)
	if err != nil {
		h.setupError(w, r, http.StatusInternalServerError, Translate(r, "errors.setup.failed_to_hash_password"))
		return
	}

	// Create administrator account in admins (NOT users).
	// created_at/updated_at are bound as canonical UTC text rather than produced
	// by SQL's CURRENT_TIMESTAMP, which yields a different type and zone on
	// PostgreSQL, MySQL and SQL Server than it does on SQLite.
	now := time.Now().UTC()
	createdAt := dbtime.FormatSQLTimestamp(now)
	emailVerified := !requiresEmailVerification()
	var adminID int64
	err = database.WithTransaction(context.Background(), database.GetUsersStore(), func(tx *sql.Tx) error {
		result, err := tx.Exec(`
			INSERT INTO admins (username, email, email_verified, password_hash, password_changed_at, is_super_admin, is_active, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 1, 0, ?, ?)
		`, username, email, emailVerified, hashedPassword, createdAt, createdAt, createdAt)
		if err != nil {
			return err
		}
		adminID, err = result.LastInsertId()
		if err != nil {
			return err
		}
		if err := model.RecordPasswordHistory(tx, "admin", adminID, hashedPassword, now); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO setup_progress (step, status, updated_at) VALUES ('account', 'done', ?)
			ON CONFLICT(step) DO UPDATE SET status = 'done', updated_at = excluded.updated_at`, createdAt)
		return err
	})
	if err != nil {
		h.setupError(w, r, http.StatusInternalServerError, Translate(r, "errors.setup.failed_to_create_administrator"))
		return
	}

	// Check Accept header to determine response type
	accept := r.Header.Get("Accept")
	if strings.Contains(accept, "application/json") {
		writeJSON(w, http.StatusOK, route.SetupAccountResponse{OK: true, Data: route.SetupAccountData{
			Next: setupAdminBasePath() + "/setup/token", Username: username, GeneratedPassword: generatedPassword,
		}})
		return
	}
	apiToken, err := generateAndStoreSetupAPIToken(r.Context())
	if err != nil {
		h.setupError(w, r, http.StatusInternalServerError, Translate(r, "errors.setup.failed_to_generate_api_token"))
		return
	}
	h.renderAPITokenStep(w, r, apiToken, generatedPassword, username)
}

// generateRandomPassword generates a cryptographically secure random password
func generateRandomPassword(length int) (string, error) {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#-_$"
	password := make([]byte, length)
	charsetLen := big.NewInt(int64(len(charset)))

	for i := range password {
		n, err := rand.Int(rand.Reader, charsetLen)
		if err != nil {
			return "", fmt.Errorf("failed to generate secure random password: %w", err)
		}
		password[i] = charset[n.Int64()]
	}
	return string(password), nil
}

// generateAPIToken generates a cryptographically secure API token with admin prefix
// AI.md: API tokens use prefix: adm_ for admin
func generateAPIToken() (string, error) {
	// Generate 32 random bytes (256 bits)
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("failed to generate API token: %w", err)
	}
	// Encode as base64url without padding, prefix with adm_
	return "adm_" + base64.RawURLEncoding.EncodeToString(bytes), nil
}

// ShowAPIToken shows the API token page (Step 2)
// AI.md: Setup wizard Step 2 - API Token auto-generated, user MUST copy
func (h *SetupHandler) ShowAPIToken(w http.ResponseWriter, r *http.Request) {
	h.renderAPITokenStep(w, r, "", "", "")
}

func (h *SetupHandler) renderAPITokenStep(w http.ResponseWriter, r *http.Request, apiToken, generatedPassword, username string) {
	cfg, _ := config.CurrentConfig()
	title := "Weather"
	if cfg != nil && cfg.Server.Branding.Title != "" {
		title = cfg.Server.Branding.Title
	}

	defaultAppName, defaultMode := title, "production"
	defaultDomain := ""
	if cfg != nil {
		defaultMode = cfg.Server.Mode
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/setup_api_token.tmpl", PublicTemplateData(r, map[string]interface{}{
		"Title":             Translate(r, "setup.api_token") + " - " + title,
		"APIToken":          apiToken,
		"GeneratedPassword": generatedPassword,
		"Username":          username,
		"DefaultAppName":    defaultAppName,
		"DefaultDomain":     defaultDomain,
		"DefaultMode":       defaultMode,
		"DefaultTimezone":   time.Local.String(),
		"SetupToken":        setupRequestToken(r),
	}))
}

// ProcessAPIToken handles acknowledgment of API token (Step 2 → Step 3)
func (h *SetupHandler) ProcessAPIToken(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequestToken(w, r) {
		return
	}
	setupModel := &model.SetupModel{Store: database.GetUsersStore()}
	if err := setupModel.RequireStepOrder("token"); err != nil {
		RespondError(w, r, http.StatusConflict, "SETUP_STEP_ORDER", Translate(r, "errors.invalid_request"))
		return
	}
	progress, err := setupModel.Progress()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.setup.database_error"))
		return
	}
	if progress.Token == "done" {
		RespondError(w, r, http.StatusConflict, "SETUP_STEP_ORDER", Translate(r, "errors.invalid_request"))
		return
	}
	apiToken, err := generateAndStoreSetupAPIToken(r.Context())
	if err != nil {
		InternalError(w, r, Translate(r, "errors.setup.database_error"))
		return
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/json") {
		if err := setupModel.AcknowledgeToken(); err != nil {
			InternalError(w, r, Translate(r, "errors.setup.database_error"))
			return
		}
		writeJSON(w, http.StatusOK, route.SetupTokenResponse{OK: true, Data: route.SetupTokenData{Token: apiToken, Acknowledged: true}})
		return
	}
	h.renderAPITokenStep(w, r, apiToken, "", "")
}

func generateAndStoreSetupAPIToken(ctx context.Context) (string, error) {
	apiToken, err := generateAPIToken()
	if err != nil {
		return "", err
	}
	var adminID int64
	if err := database.QueryRowContext(ctx, database.GetUsersStore(), database.TimeoutSimpleSelect,
		`SELECT id FROM admins WHERE is_super_admin = 1 AND is_active = 0 ORDER BY id LIMIT 1`).Scan(&adminID); err != nil {
		return "", fmt.Errorf("find pending primary admin: %w", err)
	}
	if err := (&model.SetupModel{Store: database.GetUsersStore()}).StorePendingAPIToken(adminID, apiToken); err != nil {
		return "", fmt.Errorf("store pending setup API token and state: %w", err)
	}
	return apiToken, nil
}

// ShowServerConfig shows the server configuration page (Step 3)
// AI.md: Setup wizard Step 3 - Server Configuration
func (h *SetupHandler) ShowServerConfig(w http.ResponseWriter, r *http.Request) {
	cfg, _ := config.CurrentConfig()
	title := "Weather"
	defaultDomain := ""
	defaultMode := "production"
	defaultTimezone := time.Local.String()

	if cfg != nil {
		if cfg.Server.Branding.Title != "" {
			title = cfg.Server.Branding.Title
		}
		defaultMode = cfg.Server.Mode
	}

	middleware.RenderHTML(w, r, http.StatusOK, "page/setup_server_config.tmpl", PublicTemplateData(r, map[string]interface{}{
		"Title":           Translate(r, "setup.server_configuration") + " - " + title,
		"DefaultAppName":  title,
		"DefaultDomain":   defaultDomain,
		"DefaultMode":     defaultMode,
		"DefaultTimezone": defaultTimezone,
		"SetupToken":      setupRequestToken(r),
	}))
}

// ProcessServerConfig handles server configuration submission (Step 3 → Step 4)
func (h *SetupHandler) ProcessServerConfig(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequestToken(w, r) {
		return
	}
	setupModel := &model.SetupModel{Store: database.GetUsersStore()}
	apiRequest := strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ")
	if !apiRequest && !config.IsTruthy(r.FormValue("token_ack")) {
		apiToken, err := generateAndStoreSetupAPIToken(r.Context())
		if err != nil {
			InternalError(w, r, Translate(r, "errors.setup.failed_to_generate_api_token"))
			return
		}
		h.renderAPITokenStep(w, r, apiToken, "", "")
		return
	}
	if err := setupModel.RequireStepOrder("config"); err != nil {
		RespondError(w, r, http.StatusConflict, "SETUP_STEP_ORDER", Translate(r, "errors.validation_failed"))
		return
	}
	if !apiRequest {
		if err := setupModel.MarkStepDone("token"); err != nil {
			InternalError(w, r, Translate(r, "errors.setup.database_error"))
			return
		}
	}
	if err := r.ParseForm(); err != nil {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/setup_server_config.tmpl", PublicTemplateData(r, map[string]interface{}{
			"Title": Translate(r, "setup.server_configuration"), "error": Translate(r, "errors.setup.invalid_form_data"), "SetupToken": setupRequestToken(r)}))
		return
	}

	input := struct {
		AppName string
		Domain  string
		Mode    string
	}{
		AppName: r.FormValue("app_name"),
		Domain:  r.FormValue("domain"),
		Mode:    r.FormValue("mode"),
	}
	// Save settings to the canonical YAML configuration files.
	settings := map[string]string{
		"server.branding.title": input.AppName,
		"server.domain":         input.Domain,
		"mode":                  input.Mode,
	}

	for key, value := range settings {
		if value != "" {
			if err := (&model.SettingsModel{}).SetString(key, value); err != nil {
				log.Printf("ERROR: ProcessServerConfig: failed to save setting %s: %v", key, err)
				h.setupError(w, r, http.StatusInternalServerError, Translate(r, "errors.common.internal_error"))
				return
			}
		}
	}
	if err := setupModel.MarkStepDone("config"); err != nil {
		h.setupError(w, r, http.StatusInternalServerError, Translate(r, "errors.setup.database_error"))
		return
	}

	// Render the next step directly so the hidden setup token remains available.
	h.ShowSecurity(w, r)
}

// ShowSecurity shows the security settings page (Step 4)
// AI.md: Setup wizard Step 4 - Security Settings
func (h *SetupHandler) ShowSecurity(w http.ResponseWriter, r *http.Request) {
	cfg, _ := config.CurrentConfig()
	backupPasswordRequired := cfg != nil && cfg.Server.Compliance.Enabled()
	title := "Weather"
	if cfg != nil && cfg.Server.Branding.Title != "" {
		title = cfg.Server.Branding.Title
	}

	data := map[string]interface{}{
		"Title":                    Translate(r, "setup.security_settings") + " - " + title,
		"backup_password_required": backupPasswordRequired,
		"SetupToken":               setupRequestToken(r),
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/setup_security.tmpl", PublicTemplateData(r, data))
}

// ProcessSecurity handles security settings submission (Step 4 → Step 5)
func (h *SetupHandler) ProcessSecurity(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequestToken(w, r) {
		return
	}
	setupModel := &model.SetupModel{Store: database.GetUsersStore()}
	if err := setupModel.RequireStepOrder("security"); err != nil {
		RespondError(w, r, http.StatusConflict, "SETUP_STEP_ORDER", Translate(r, "errors.validation_failed"))
		return
	}
	cfg := config.GetGlobalConfig()
	backupPasswordRequired := cfg != nil && cfg.Server.Compliance.Enabled()
	if err := r.ParseForm(); err != nil {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/setup_security.tmpl", PublicTemplateData(r, map[string]interface{}{
			"Title": Translate(r, "setup.security_settings"), "error": Translate(r, "errors.setup.invalid_form_data"), "backup_password_required": backupPasswordRequired, "SetupToken": setupRequestToken(r)}))
		return
	}

	input := struct {
		BackupPassword        string
		BackupPasswordConfirm string
		TwoFactor             bool
	}{
		BackupPassword:        r.FormValue("backup_password"),
		BackupPasswordConfirm: r.FormValue("confirm_password"),
		TwoFactor:             config.IsTruthy(r.FormValue("two_factor")),
	}
	setupData := map[string]interface{}{
		"Title":                    Translate(r, "setup.security_settings"),
		"backup_password_required": backupPasswordRequired,
		"SetupToken":               setupRequestToken(r),
	}
	renderError := func(status int, key string) {
		if strings.Contains(r.Header.Get("Accept"), "application/json") {
			RespondError(w, r, status, "VALIDATION_FAILED", Translate(r, key))
			return
		}
		setupData["error"] = Translate(r, key)
		middleware.RenderHTML(w, r, status, "page/setup_security.tmpl", PublicTemplateData(r, setupData))
	}

	// Validate backup password match
	if input.BackupPassword != "" && input.BackupPassword != input.BackupPasswordConfirm {
		renderError(http.StatusBadRequest, "errors.setup.backup_passwords_do_not_match")
		return
	}
	if input.BackupPassword == "" && backupPasswordRequired {
		if _, err := config.ReadBackupEncryptionPassword(); err != nil {
			renderError(http.StatusBadRequest, "errors.setup.compliance_backup_password_required")
			return
		}
	}

	// Save backup encryption password if provided
	if input.BackupPassword != "" {
		cfg := config.GetGlobalConfig()
		if cfg == nil || cfg.Server.Security.EncryptionKey == "" {
			renderError(http.StatusInternalServerError, "errors.setup.database_error")
			return
		}
		sealedPassword, err := util.EncryptAtRest(cfg.Server.Security.EncryptionKey, input.BackupPassword)
		if err != nil {
			renderError(http.StatusInternalServerError, "errors.setup.database_error")
			return
		}
		if err := config.WriteBackupEncryptionPassword(sealedPassword); err != nil {
			renderError(http.StatusInternalServerError, "errors.setup.database_error")
			return
		}
		if err := (&model.SettingsModel{}).DeleteSetting("backup.encryption_password"); err != nil {
			renderError(http.StatusInternalServerError, "errors.setup.database_error")
			return
		}
		cfg.Server.Maintenance.Backup.Encryption.Enabled = true
		if err := config.SaveConfig(cfg); err != nil {
			renderError(http.StatusInternalServerError, "errors.setup.database_error")
			return
		}
	}
	securityValue := fmt.Sprintf(`{"two_factor":%t,"backup_password_configured":%t}`, input.TwoFactor, input.BackupPassword != "")
	var saveSecurityErr error
	if input.TwoFactor {
		saveSecurityErr = setupModel.SavePendingStepValue("security", securityValue)
	} else {
		saveSecurityErr = setupModel.SaveStepValue("security", securityValue)
	}
	if saveSecurityErr != nil {
		renderError(http.StatusInternalServerError, "errors.setup.database_error")
		return
	}

	if !input.TwoFactor {
		h.ShowServices(w, r)
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		writeJSON(w, http.StatusOK, route.SetupSecurityResponse{OK: true, Data: route.SetupSecurityData{TwoFactorRequired: true, Next: setupAdminBasePath() + "/setup/totp/setup"}})
		return
	}
	setupData["TOTPStage"] = "start"
	middleware.RenderHTML(w, r, http.StatusOK, "page/setup_security.tmpl", PublicTemplateData(r, setupData))
}

func (h *SetupHandler) setupAdminForTOTP(w http.ResponseWriter, r *http.Request) (*model.Admin, bool) {
	setupModel := &model.SetupModel{Store: database.GetUsersStore()}
	if err := setupModel.RequireStepOrder("security"); err != nil {
		RespondError(w, r, http.StatusConflict, "SETUP_STEP_ORDER", Translate(r, "errors.validation_failed"))
		return nil, false
	}
	chosen, err := setupModel.SecurityTwoFactorEnabled()
	if err != nil || !chosen {
		RespondError(w, r, http.StatusConflict, "SETUP_STEP_ORDER", Translate(r, "errors.invalid_request"))
		return nil, false
	}
	var adminID int64
	if err := database.QueryRowContext(r.Context(), database.GetUsersStore(), database.TimeoutSimpleSelect,
		`SELECT id FROM admins WHERE is_super_admin = 1 ORDER BY id ASC LIMIT 1`).Scan(&adminID); err != nil {
		RespondError(w, r, http.StatusInternalServerError, "DATABASE_ERROR", Translate(r, "errors.common.internal_error"))
		return nil, false
	}
	admin, err := (&model.AdminModel{Store: database.GetUsersStore()}).GetByID(adminID)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "DATABASE_ERROR", Translate(r, "errors.common.internal_error"))
		return nil, false
	}
	return admin, true
}

func setupTOTPJSON(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/json")
}

func setupTOTPTemplateData(r *http.Request, values map[string]interface{}) map[string]interface{} {
	values["SetupToken"] = setupRequestToken(r)
	values["Title"] = Translate(r, "setup.security_settings")
	if cfg := config.GetGlobalConfig(); cfg != nil {
		values["backup_password_required"] = cfg.Server.Compliance.Enabled()
	}
	return PublicTemplateData(r, values)
}

// SetupTOTP starts setup-scoped enrollment without requiring a current password.
func (h *SetupHandler) SetupTOTP(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequestToken(w, r) {
		return
	}
	admin, ok := h.setupAdminForTOTP(w, r)
	if !ok {
		return
	}
	status, err := model.AdminTOTPStatusFor(database.GetUsersStore(), admin.ID)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "DATABASE_ERROR", Translate(r, "errors.common.internal_error"))
		return
	}
	if status.Enabled {
		RespondError(w, r, http.StatusConflict, "TOTP_ALREADY_ENABLED", Translate(r, "errors.invalid_request"))
		return
	}
	secret, qrCode, err := util.GenerateTOTPSecret(admin.Username, "Weather Admin")
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "TOTP_SETUP_FAILED", Translate(r, "errors.common.internal_error"))
		return
	}
	if err := model.StorePendingAdminTOTPSecret(database.GetUsersStore(), admin.ID, secret); err != nil {
		RespondError(w, r, http.StatusInternalServerError, "TOTP_SETUP_FAILED", Translate(r, "errors.common.internal_error"))
		return
	}
	logAdminTOTPEvent(r, admin.ID, "admin.totp_setup_started")
	if setupTOTPJSON(r) {
		writeJSON(w, http.StatusOK, route.SetupTOTPSetupResponse{OK: true, Data: route.SetupTOTPSetupData{Secret: secret, QRCode: qrCode, ManualURL: util.GenerateOTPAuthURL(admin.Username, secret, "Weather Admin")}})
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/setup_security.tmpl", setupTOTPTemplateData(r, map[string]interface{}{
		"TOTPStage": "verify", "TOTPSecret": secret, "TOTPQRCode": qrCode,
		"TOTPManualURL": util.GenerateOTPAuthURL(admin.Username, secret, "Weather Admin"),
	}))
}

// VerifyTOTP verifies a setup-scoped pending TOTP and reveals recovery keys once.
func (h *SetupHandler) VerifyTOTP(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequestToken(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", Translate(r, "errors.validation_failed"))
		return
	}
	admin, ok := h.setupAdminForTOTP(w, r)
	if !ok {
		return
	}
	code := strings.TrimSpace(r.FormValue("code"))
	keys, acknowledgementID, err := model.VerifyPendingAdminTOTP(database.GetUsersStore(), admin.ID, code)
	if err != nil {
		RespondError(w, r, http.StatusUnauthorized, "INVALID_TOTP_CODE", Translate(r, "errors.validation_failed"))
		return
	}
	logAdminTOTPEvent(r, admin.ID, "admin.totp_verified_pending_ack")
	if setupTOTPJSON(r) {
		writeJSON(w, http.StatusOK, route.SetupTOTPVerifyResponse{OK: true, Data: route.SetupTOTPVerifyData{RecoveryKeys: keys, AcknowledgementID: acknowledgementID}})
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/setup_security.tmpl", setupTOTPTemplateData(r, map[string]interface{}{
		"TOTPStage": "ack", "RecoveryKeys": keys, "AcknowledgementID": acknowledgementID,
	}))
}

// AcknowledgeTOTPRecoveryKeys activates setup-scoped TOTP after explicit acknowledgement.
func (h *SetupHandler) AcknowledgeTOTPRecoveryKeys(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequestToken(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", Translate(r, "errors.validation_failed"))
		return
	}
	acknowledged := setupTOTPJSON(r) || config.IsTruthy(r.FormValue("acknowledged"))
	acknowledgementID := strings.TrimSpace(r.FormValue("acknowledgement_id"))
	if !acknowledged || acknowledgementID == "" {
		RespondError(w, r, http.StatusBadRequest, "RECOVERY_ACK_REQUIRED", Translate(r, "errors.validation_failed"))
		return
	}
	admin, ok := h.setupAdminForTOTP(w, r)
	if !ok {
		return
	}
	if err := model.AcknowledgeAdminTOTP(database.GetUsersStore(), admin.ID, acknowledgementID); err != nil {
		RespondError(w, r, http.StatusConflict, "TOTP_SETUP_MISSING", Translate(r, "errors.invalid_request"))
		return
	}
	if err := (&model.SetupModel{Store: database.GetUsersStore()}).CompletePendingStep("security"); err != nil {
		RespondError(w, r, http.StatusInternalServerError, "DATABASE_ERROR", Translate(r, "errors.common.internal_error"))
		return
	}
	logAdminTOTPEvent(r, admin.ID, "admin.totp_enabled")
	if setupTOTPJSON(r) {
		writeJSON(w, http.StatusOK, route.SetupTOTPRecoveryAckResponse{OK: true, Data: route.SetupTOTPRecoveryAckData{Enabled: true}})
		return
	}
	h.ShowServices(w, r)
}

// ShowServices shows the optional services page (Step 5)
// AI.md: Setup wizard Step 5 - Optional Services
func (h *SetupHandler) ShowServices(w http.ResponseWriter, r *http.Request) {
	cfg, _ := config.CurrentConfig()
	title := "Weather"
	if cfg != nil && cfg.Server.Branding.Title != "" {
		title = cfg.Server.Branding.Title
	}

	var enableSSL, letsEncryptEnabled bool
	var defaultDomain, adminEmail string
	if cfg != nil {
		enableSSL = cfg.Server.SSL.Enabled
		letsEncryptEnabled = cfg.Server.SSL.LetsEncrypt.Enabled
		if len(cfg.Server.SSL.LetsEncrypt.Domains) > 0 {
			defaultDomain = cfg.Server.SSL.LetsEncrypt.Domains[0]
		}
		adminEmail = cfg.Server.SSL.LetsEncrypt.Email
		if adminEmail == "" {
			adminEmail = cfg.Server.Contact.Admin.Email
		}
	}

	middleware.RenderHTML(w, r, http.StatusOK, "page/setup_services.tmpl", PublicTemplateData(r, map[string]interface{}{
		"Title":              Translate(r, "setup.optional_services") + " - " + title,
		"EnableSSL":          enableSSL,
		"LetsEncryptEnabled": letsEncryptEnabled,
		"DefaultDomain":      defaultDomain,
		"AdminEmail":         adminEmail,
		"SetupToken":         setupRequestToken(r),
	}))
}

// ProcessServices handles optional services submission (Step 5 → Step 6)
func (h *SetupHandler) ProcessServices(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequestToken(w, r) {
		return
	}
	setupModel := &model.SetupModel{Store: database.GetUsersStore()}
	if err := setupModel.RequireStepOrder("services"); err != nil {
		RespondError(w, r, http.StatusConflict, "SETUP_STEP_ORDER", Translate(r, "errors.validation_failed"))
		return
	}
	if err := r.ParseForm(); err != nil {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/setup_services.tmpl", PublicTemplateData(r, map[string]interface{}{
			"Title": Translate(r, "setup.optional_services"), "error": Translate(r, "errors.setup.invalid_form_data"), "SetupToken": setupRequestToken(r)}))
		return
	}

	input := struct {
		EnableSSL         bool
		EnableLetsEncrypt bool
		SSLDomain         string
		SSLEmail          string
	}{
		EnableSSL:         config.IsTruthy(r.FormValue("enable_ssl")),
		EnableLetsEncrypt: config.IsTruthy(r.FormValue("enable_letsencrypt")),
		SSLDomain:         strings.TrimSpace(r.FormValue("ssl_domain")),
		SSLEmail:          strings.TrimSpace(r.FormValue("ssl_email")),
	}
	settings := &model.SettingsModel{}
	if err := settings.SetBool("ssl.enabled", input.EnableSSL); err != nil {
		h.setupError(w, r, http.StatusInternalServerError, Translate(r, "errors.common.internal_error"))
		return
	}
	if err := settings.SetBool("ssl.letsencrypt.enabled", input.EnableLetsEncrypt); err != nil {
		h.setupError(w, r, http.StatusInternalServerError, Translate(r, "errors.common.internal_error"))
		return
	}
	if input.SSLDomain != "" {
		if err := settings.SetJSON("ssl.letsencrypt.domains", []string{input.SSLDomain}); err != nil {
			h.setupError(w, r, http.StatusInternalServerError, Translate(r, "errors.common.internal_error"))
			return
		}
	}
	if input.SSLEmail != "" {
		if err := settings.SetString("ssl.letsencrypt.email", input.SSLEmail); err != nil {
			h.setupError(w, r, http.StatusInternalServerError, Translate(r, "errors.common.internal_error"))
			return
		}
	}
	if err := setupModel.MarkStepDone("services"); err != nil {
		h.setupError(w, r, http.StatusInternalServerError, Translate(r, "errors.setup.database_error"))
		return
	}

	adminPath := "/server/administration"
	if cfg, _ := config.CurrentConfig(); cfg != nil {
		adminPath = "/server/" + cfg.GetAdminPath()
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/setup_complete.tmpl", PublicTemplateData(r, map[string]interface{}{
		"Title":      Translate(r, "setup.setup_complete"),
		"AdminPath":  adminPath,
		"SetupToken": setupRequestToken(r),
	}))
}

// CompleteSetup shows the setup completion page
// AI.md: Setup is complete when Primary Admin is created
func (h *SetupHandler) CompleteSetup(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequestToken(w, r) {
		return
	}
	setupModel := &model.SetupModel{Store: database.GetUsersStore()}
	if err := setupModel.Complete(); err != nil {
		RespondError(w, r, http.StatusConflict, "SETUP_STEP_ORDER", Translate(r, "errors.validation_failed"))
		return
	}
	if err := util.DeleteSetupToken(paths.GetConfigDir()); err != nil {
		log.Printf("ERROR: CompleteSetup: failed to delete setup token: %v", err)
		h.setupError(w, r, http.StatusInternalServerError, Translate(r, "errors.common.internal_error"))
		return
	}

	if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/json") {
		writeJSON(w, http.StatusOK, route.SetupCompleteResponse{OK: true, Data: route.SetupCompleteData{Complete: true, Redirect: "/server/auth/login"}})
		return
	}
	http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
}

// GetSetupStatus returns the current setup status as a healthz endpoint
func (h *SetupHandler) GetSetupStatus(w http.ResponseWriter, r *http.Request) {
	progress, err := (&model.SetupModel{Store: database.GetUsersStore()}).Progress()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "DATABASE_ERROR", Translate(r, "errors.common.internal_error"))
		return
	}
	writeJSON(w, http.StatusOK, route.SetupStatusResponse{OK: true, Data: route.SetupStatusData{Steps: route.SetupSteps{
		Account: progress.Account, Token: progress.Token, Config: progress.Config, Security: progress.Security, Services: progress.Services,
	}}})
}
