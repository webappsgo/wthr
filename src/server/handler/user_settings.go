// Package handler provides HTTP handlers
// User settings handler per AI.md requirements
package handler

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

// UserSettingsHandler handles user settings pages and API
type UserSettingsHandler struct {
	DB *database.Store
}

const userTokenViewCookie = "user_token_view"

func currentUserConfig() config.UsersConfig {
	if cfg := config.GetGlobalConfig(); cfg != nil {
		return cfg.Users
	}
	return config.DefaultAppConfig().Users
}

func currentSecurityTokenConfig() config.SecurityTokensConfig {
	if cfg := config.GetGlobalConfig(); cfg != nil {
		return cfg.Server.Security.Tokens
	}
	return config.DefaultAppConfig().Server.Security.Tokens
}

func currentUserTwoFactorAllowed() bool {
	allow := currentUserConfig().Auth.Allow2FA
	return allow == nil || *allow
}

var userTokenViewCache = struct {
	sync.Mutex
	values map[string]userTokenViewValue
}{values: make(map[string]userTokenViewValue)}

type userTokenViewValue struct {
	token     string
	expiresAt time.Time
}

// NewUserSettingsHandler creates a new UserSettingsHandler
func NewUserSettingsHandler(db *database.Store) *UserSettingsHandler {
	return &UserSettingsHandler{DB: db}
}

// ShowAccountSettings renders the account settings page
// Route: GET /users/settings
func (h *UserSettingsHandler) ShowAccountSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusFound)
		return
	}

	prefs, _ := h.getOrCreatePreferences(user.ID)

	NegotiateResponse(w, r, "page/user/settings.tmpl", map[string]interface{}{
		"title":            Translate(r, "user.settings.account_settings"),
		"page":             "settings",
		"settingsTab":      "account",
		"user":             user,
		"allowDisplayName": currentUserConfig().Profile.AllowDisplayName,
		"allowBio":         currentUserConfig().Profile.AllowBio,
		"tokensEnabled":    currentUserConfig().Tokens.Enabled,
		"preferences":      prefs,
		"flash":            TakeFlash(w, r),
	})
}

// ShowPrivacySettings renders the privacy settings page
// Route: GET /users/settings/privacy
func (h *UserSettingsHandler) ShowPrivacySettings(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusFound)
		return
	}

	prefs, err := h.getOrCreatePreferences(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_get_preferences"))
		return
	}
	extendedPrefs, err := h.getExtendedPreferences(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_get_preferences"))
		return
	}
	torPreference := "default"
	if prefs != nil && prefs.UseTorNetwork != nil {
		torPreference = strconv.FormatBool(*prefs.UseTorNetwork)
	}

	NegotiateResponse(w, r, "page/user/settings_privacy.tmpl", map[string]interface{}{
		"title":         Translate(r, "user.settings.privacy_settings"),
		"page":          "settings",
		"settingsTab":   "privacy",
		"user":          user,
		"preferences":   prefs,
		"showEmail":     extendedPrefs.ShowEmail,
		"torPreference": torPreference,
		"flash":         TakeFlash(w, r),
	})
}

// ShowNotificationSettings renders the notification settings page
// Route: GET /users/settings/notifications
func (h *UserSettingsHandler) ShowNotificationSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusFound)
		return
	}

	prefs, err := (&models.NotificationPreferencesModel{UserStore: h.DB}).GetUserEventPreferences(int(user.ID))
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}

	NegotiateResponse(w, r, "page/user/settings_notifications.tmpl", map[string]interface{}{
		"title":                    Translate(r, "user.settings.notification_settings"),
		"page":                     "settings",
		"settingsTab":              "notifications",
		"user":                     user,
		"notification_preferences": notificationPreferenceRows(r, prefs, false),
		"show_email_preferences":   notificationEmailAvailable(),
		"flash":                    TakeFlash(w, r),
	})
}

// ShowAppearanceSettings renders the appearance settings page
// Route: GET /users/settings/appearance
func (h *UserSettingsHandler) ShowAppearanceSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusFound)
		return
	}

	// Get user preferences
	prefs, _ := h.getOrCreatePreferences(user.ID)

	NegotiateResponse(w, r, "page/user/settings_appearance.tmpl", map[string]interface{}{
		"title":       Translate(r, "user.settings.appearance_settings"),
		"page":        "settings",
		"settingsTab": "appearance",
		"user":        user,
		"preferences": prefs,
		"flash":       TakeFlash(w, r),
	})
}

// ShowTokensSettings renders the API tokens management page
// Route: GET /users/settings/tokens
func (h *UserSettingsHandler) ShowTokensSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusFound)
		return
	}
	if !currentUserConfig().Tokens.Enabled {
		http.NotFound(w, r)
		return
	}

	// Get user's API tokens
	tokens, _ := h.getUserTokens(user.ID)
	var revealedToken string
	if cookie, err := r.Cookie(userTokenViewCookie); err == nil {
		tokenID := strings.TrimSpace(cookie.Value)
		cacheKey := fmt.Sprintf("%d:%s", user.ID, tokenID)
		revealedToken = takeUserTokenView(cacheKey)
		clearUserTokenViewCookie(w, r)
	}
	if revealedToken != "" {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
	}

	NegotiateResponse(w, r, "page/user/settings_tokens.tmpl", map[string]interface{}{
		"title":       Translate(r, "user.settings.api_tokens"),
		"page":        "settings",
		"settingsTab": "tokens",
		"user":        user,
		"tokens":      tokens,
		"token":       revealedToken,
		"flash":       TakeFlash(w, r),
	})
}

func clearUserTokenViewCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: userTokenViewCookie, Value: "", Path: "/users/tokens", MaxAge: -1, Secure: requestUsesHTTPS(r), HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func storeUserTokenForOneTimeView(w http.ResponseWriter, r *http.Request, userID int64, tokenID, token string) {
	userTokenViewCache.Lock()
	now := time.Now()
	for key, value := range userTokenViewCache.values {
		if now.After(value.expiresAt) {
			delete(userTokenViewCache.values, key)
		}
	}
	userTokenViewCache.values[fmt.Sprintf("%d:%s", userID, tokenID)] = userTokenViewValue{token: token, expiresAt: now.Add(5 * time.Minute)}
	userTokenViewCache.Unlock()
	http.SetCookie(w, &http.Cookie{Name: userTokenViewCookie, Value: tokenID, Path: "/users/tokens", MaxAge: 300, Secure: requestUsesHTTPS(r), HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func takeUserTokenView(cacheKey string) string {
	userTokenViewCache.Lock()
	defer userTokenViewCache.Unlock()
	value, found := userTokenViewCache.values[cacheKey]
	delete(userTokenViewCache.values, cacheKey)
	if !found || time.Now().After(value.expiresAt) {
		return ""
	}
	return value.token
}

// flashResult stores the outcome of a settings write as a one-shot flash and
// redirects back to the originating page, so the form works without JavaScript.
func flashResult(w http.ResponseWriter, r *http.Request, err error, target string) {
	if err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
	} else {
		SetFlash(w, r, "success", "flash.settings_saved")
	}

	http.Redirect(w, r, target, http.StatusSeeOther)
}

// PostAccountSettings saves the account settings form.
// Route: POST /users/settings
func (h *UserSettingsHandler) PostAccountSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusFound)
		return
	}

	timezone := strings.TrimSpace(r.FormValue("timezone"))
	settings := &AccountSettings{
		DisplayName: strings.TrimSpace(r.FormValue("display_name")),
		Bio:         strings.TrimSpace(r.FormValue("bio")),
		Location:    strings.TrimSpace(r.FormValue("location")),
		Website:     strings.TrimSpace(r.FormValue("website")),
		Timezone:    optionalString(timezone),
	}

	flashResult(w, r, h.updateAccountSettings(user.ID, settings), "/users/settings")
}

// PostPrivacySettings saves the privacy settings form.
// Route: POST /users/settings/privacy
func (h *UserSettingsHandler) PostPrivacySettings(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusFound)
		return
	}

	settings := &PrivacySettings{
		Visibility:       strings.TrimSpace(r.FormValue("visibility")),
		ShowEmail:        formChecked(r, "show_email"),
		ShowActivity:     formChecked(r, "showActivity"),
		Searchable:       formChecked(r, "searchable"),
		UseTorNetworkSet: true,
	}
	switch r.FormValue("use_tor_network") {
	case "true":
		value := true
		settings.UseTorNetwork = &value
	case "false":
		value := false
		settings.UseTorNetwork = &value
	}

	flashResult(w, r, h.updatePrivacySettings(user.ID, settings), "/users/settings/privacy")
}

// PostNotificationSettings saves the notification settings form.
// Route: POST /users/settings/notifications
func (h *UserSettingsHandler) PostNotificationSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusFound)
		return
	}

	if err := r.ParseForm(); err != nil {
		flashResult(w, r, err, "/users/settings/notifications")
		return
	}
	prefs := notificationPreferenceForm(r, false)
	err := (&models.NotificationPreferencesModel{UserStore: h.DB}).UpdateUserEventPreferences(int(user.ID), prefs)
	flashResult(w, r, err, "/users/settings/notifications")
}

// PostAppearanceSettings saves the appearance settings form.
// Route: POST /users/settings/appearance
func (h *UserSettingsHandler) PostAppearanceSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusFound)
		return
	}

	settings := &AppearanceSettings{
		Theme:        strings.TrimSpace(r.FormValue("theme")),
		FontSize:     strings.TrimSpace(r.FormValue("font_size")),
		DateFormat:   strings.TrimSpace(r.FormValue("date_format")),
		TimeFormat:   strings.TrimSpace(r.FormValue("time_format")),
		ReduceMotion: boolPointer(formChecked(r, "reduce_motion")),
	}

	err := h.updateAppearanceSettings(user.ID, settings)
	if err == nil {
		// Keep the guest-facing theme cookie aligned so the next render is correct without JS.
		server.SetThemeCookie(w, r, settings.Theme)
	}

	flashResult(w, r, err, "/users/settings/appearance")
}

// formChecked reports whether an HTML checkbox was submitted as checked.
// An unchecked box sends nothing at all, so absence means false.
func formChecked(r *http.Request, name string) bool {
	value := r.FormValue(name)
	if value == "" {
		return false
	}

	return config.IsTruthy(value) || value == "on"
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// UserSettingsResponse represents the full user settings response
// Per AI.md requirements: GET /api/v1/users/settings
type UserSettingsResponse struct {
	Account       AccountSettings      `json:"account"`
	Privacy       PrivacySettings      `json:"privacy"`
	Notifications NotificationSettings `json:"notifications"`
	Appearance    AppearanceSettings   `json:"appearance"`
}

// AccountSettings represents account-related settings
type AccountSettings = serverroute.AccountSettings

// PrivacySettings represents privacy-related settings
type PrivacySettings = serverroute.PrivacySettings

// NotificationSettings represents notification-related settings
type NotificationSettings struct {
	EmailSecurity bool   `json:"email_security"`
	EmailMentions bool   `json:"email_mentions"`
	EmailUpdates  bool   `json:"email_updates"`
	EmailDigest   string `json:"email_digest"`
	PushEnabled   bool   `json:"push_enabled"`
	PushMentions  bool   `json:"push_mentions"`
}

// AppearanceSettings represents appearance-related settings
type AppearanceSettings = serverroute.AppearanceSettings

func boolPointer(value bool) *bool {
	return &value
}

// GetSettings returns all user settings
// Route: GET /api/v1/users/settings
// @Summary Get user settings
// @Description Get the account settings for the current user.
// @Tags User
// @Security BearerAuth
// @Produce json
// @Success 200 {object} map[string]interface{} "User settings"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Router /api/v1/users/settings [get]
func (h *UserSettingsHandler) GetSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	response, err := h.loadSettings(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_get_preferences"))
		return
	}
	writeJSON(w, http.StatusOK, response.Account)
}

// UpdateSettingsRequest represents a partial settings update
type UpdateSettingsRequest = serverroute.UpdateSettingsRequest

// UpdateSettings updates user settings (partial update)
// Route: PATCH /api/v1/users/settings
// @Summary Update user settings
// @Description Partially update the account settings for the current user.
// @Tags User
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body AccountSettings true "Account settings fields to update"
// @Success 200 {object} AccountSettings "Updated account settings"
// @Failure 400 {object} map[string]interface{} "Validation error"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Router /api/v1/users/settings [patch]
func (h *UserSettingsHandler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	fields, ok := decodeSettingsPatch(w, r, "display_name", "bio", "location", "website", "timezone")
	if !ok {
		return
	}
	current, err := h.loadSettings(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_get_preferences"))
		return
	}
	updated := current.Account
	for key, raw := range fields {
		var decodeErr error
		switch key {
		case "display_name":
			decodeErr = json.Unmarshal(raw, &updated.DisplayName)
		case "bio":
			decodeErr = json.Unmarshal(raw, &updated.Bio)
		case "location":
			decodeErr = json.Unmarshal(raw, &updated.Location)
		case "website":
			decodeErr = json.Unmarshal(raw, &updated.Website)
		case "timezone":
			decodeErr = json.Unmarshal(raw, &updated.Timezone)
		}
		if decodeErr != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
			return
		}
	}
	if err := h.updateAccountSettings(user.ID, &updated); err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// LoadUserSettings loads the live user settings payload used by /api/v1/users/settings.
func LoadUserSettings(db *database.Store, userID int64) (*UserSettingsResponse, error) {
	return NewUserSettingsHandler(db).loadSettings(userID)
}

// ApplyUserSettingsUpdate applies the same section-based settings update used by PATCH /api/v1/users/settings.
func ApplyUserSettingsUpdate(db *database.Store, userID int64, req *UpdateSettingsRequest) error {
	return NewUserSettingsHandler(db).updateAccountSettings(userID, req)
}

func (h *UserSettingsHandler) loadSettings(userID int64) (*UserSettingsResponse, error) {
	user := &models.User{}
	var displayName, bio, location, website, timezone sql.NullString
	err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `
		SELECT id, email, username, display_name, bio, location, website, timezone,
		       COALESCE((SELECT name FROM server_roles WHERE id = users.role_id), 'user'), visibility,
		       is_active, email_verified, created_at, updated_at
		FROM users
		WHERE id = ?
	`, userID).Scan(
		&user.ID, &user.Email, &user.Username, &displayName, &bio, &location,
		&website, &timezone, &user.Role, &user.Visibility,
		&user.IsActive, &user.EmailVerified, &user.CreatedAt, &user.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	user.DisplayName = displayName.String
	user.Bio = bio.String
	user.Location = location.String
	user.Website = website.String
	user.Timezone = timezone.String

	prefs, err := h.getOrCreatePreferences(userID)
	if err != nil {
		return nil, err
	}

	extPrefs, err := h.getExtendedPreferences(userID)
	if err != nil {
		return nil, err
	}

	return &UserSettingsResponse{
		Account: AccountSettings{
			DisplayName: user.DisplayName,
			Bio:         user.Bio,
			Location:    user.Location,
			Website:     user.Website,
			Timezone:    optionalString(user.Timezone),
		},
		Privacy: PrivacySettings{
			Visibility:    user.Visibility,
			ShowEmail:     extPrefs.ShowEmail,
			ShowActivity:  extPrefs.ShowActivity,
			Searchable:    extPrefs.Searchable,
			UseTorNetwork: prefs.UseTorNetwork,
		},
		Notifications: NotificationSettings{
			EmailSecurity: true,
			EmailMentions: prefs.EmailNotifications,
			EmailUpdates:  extPrefs.EmailUpdates,
			EmailDigest:   extPrefs.EmailDigest,
			PushEnabled:   prefs.NotificationsEnabled,
			PushMentions:  extPrefs.PushMentions,
		},
		Appearance: AppearanceSettings{
			Theme:        prefs.Theme,
			FontSize:     extPrefs.FontSize,
			DateFormat:   extPrefs.DateFormat,
			TimeFormat:   extPrefs.TimeFormat,
			ReduceMotion: boolPointer(extPrefs.ReduceMotion),
		},
	}, nil
}

// ExtendedPreferences stores additional preference fields not in base UserPreferences
type ExtendedPreferences struct {
	DateFormat   string
	TimeFormat   string
	ShowEmail    bool
	ShowActivity bool
	Searchable   bool
	EmailUpdates bool
	EmailDigest  string
	PushMentions bool
	FontSize     string
	ReduceMotion bool
}

// getOrCreatePreferences gets or creates user preferences
func (h *UserSettingsHandler) getOrCreatePreferences(userID int64) (*models.UserPreferences, error) {
	prefs := &models.UserPreferences{}

	err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `
		SELECT user_id, theme, temperature_unit, pressure_unit,
		       date_format, time_format, font_size, reduce_motion, wind_speed_unit, precipitation_unit, use_tor_network, notifications_enabled, email_notifications,
		       created_at, updated_at
		FROM user_preferences WHERE user_id = ?
	`, userID).Scan(
		&prefs.UserID, &prefs.Theme, &prefs.TemperatureUnit, &prefs.PressureUnit,
		&prefs.DateFormat, &prefs.TimeFormat, &prefs.FontSize, &prefs.ReduceMotion, &prefs.WindSpeedUnit, &prefs.PrecipitationUnit,
		&prefs.UseTorNetwork, &prefs.NotificationsEnabled, &prefs.EmailNotifications, &prefs.CreatedAt, &prefs.UpdatedAt,
	)
	prefs.ID = userID

	if err == sql.ErrNoRows {
		// Create default preferences
		prefs = &models.UserPreferences{
			UserID:               userID,
			Theme:                "dark",
			DateFormat:           "auto",
			TimeFormat:           "auto",
			FontSize:             "medium",
			ReduceMotion:         false,
			TemperatureUnit:      "celsius",
			PressureUnit:         "hPa",
			WindSpeedUnit:        "kmh",
			PrecipitationUnit:    "mm",
			NotificationsEnabled: true,
			EmailNotifications:   true,
			CreatedAt:            time.Now(),
			UpdatedAt:            time.Now(),
		}

		// created_at/updated_at are bound as canonical UTC text. Binding a raw
		// time.Time makes the SQLite driver serialize it as time.Time.String()
		// in the host's LOCAL zone, which no reader can compare against a UTC
		// instant without guessing the writer's offset.
		_, err = database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
			INSERT INTO user_preferences (user_id, theme, date_format, time_format, font_size, reduce_motion, temperature_unit,
			                              pressure_unit, wind_speed_unit, precipitation_unit,
			                              notifications_enabled, email_notifications, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, prefs.UserID, prefs.Theme, prefs.DateFormat, prefs.TimeFormat, prefs.FontSize, prefs.ReduceMotion, prefs.TemperatureUnit,
			prefs.PressureUnit, prefs.WindSpeedUnit, prefs.PrecipitationUnit,
			prefs.NotificationsEnabled, prefs.EmailNotifications,
			dbtime.FormatSQLTimestamp(prefs.CreatedAt), dbtime.FormatSQLTimestamp(prefs.UpdatedAt))

		if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}

	return prefs, nil
}

// getExtendedPreferences gets extended preferences with defaults
func (h *UserSettingsHandler) getExtendedPreferences(userID int64) (*ExtendedPreferences, error) {
	prefs, err := h.getOrCreatePreferences(userID)
	if err != nil {
		return nil, err
	}
	var showEmail bool
	if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
		`SELECT show_email FROM user_preferences WHERE user_id = ?`, userID).Scan(&showEmail); err != nil {
		return nil, err
	}
	return &ExtendedPreferences{
		ShowEmail:    showEmail,
		ShowActivity: true,
		Searchable:   true,
		EmailUpdates: false,
		EmailDigest:  "weekly",
		PushMentions: true,
		FontSize:     prefs.FontSize,
		ReduceMotion: prefs.ReduceMotion,
		DateFormat:   prefs.DateFormat,
		TimeFormat:   prefs.TimeFormat,
	}, nil
}

// updateAccountSettings updates account settings in users table
func (h *UserSettingsHandler) updateAccountSettings(userID int64, settings *AccountSettings) error {
	// Validate bio length (max 500 chars per AI.md requirements)
	if len(settings.Bio) > 500 {
		return fmt.Errorf("bio must be 500 characters or fewer")
	}
	timezone := ""
	if settings.Timezone != nil {
		timezone = strings.TrimSpace(*settings.Timezone)
	}
	if timezone != "" && !strings.EqualFold(timezone, "auto") {
		if _, err := time.LoadLocation(timezone); err != nil {
			return fmt.Errorf("timezone must be an IANA timezone or empty for auto-detect")
		}
	} else {
		timezone = ""
	}

	if settings.Website != "" {
		website, err := url.ParseRequestURI(settings.Website)
		if err != nil || website.Scheme != "https" || website.Host == "" {
			return fmt.Errorf("website must be an https URL or empty")
		}
	}

	// updated_at is bound as canonical UTC text rather than as a raw time.Time,
	// which the SQLite driver would serialize in the host's LOCAL zone.
	_, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		UPDATE users
		SET display_name = CASE WHEN ? THEN ? ELSE display_name END,
		    bio = CASE WHEN ? THEN ? ELSE bio END,
		    location = ?, website = ?, timezone = ?, updated_at = ?
		WHERE id = ?
	`, currentUserConfig().Profile.AllowDisplayName, settings.DisplayName,
		currentUserConfig().Profile.AllowBio, settings.Bio, settings.Location, settings.Website,
		timezone, dbtime.FormatSQLTimestamp(time.Now()), userID)

	return err
}

// updatePrivacySettings updates privacy settings
func (h *UserSettingsHandler) updatePrivacySettings(userID int64, settings *PrivacySettings) error {
	if settings.Visibility != "public" && settings.Visibility != "private" {
		return fmt.Errorf("visibility must be public or private")
	}
	// Update visibility in users table.
	// updated_at is bound as canonical UTC text rather than as a raw time.Time,
	// which the SQLite driver would serialize in the host's LOCAL zone.
	_, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		UPDATE users
		SET visibility = ?, updated_at = ?
		WHERE id = ?
	`, settings.Visibility, dbtime.FormatSQLTimestamp(time.Now()), userID)
	if err != nil || !settings.UseTorNetworkSet {
		if err != nil {
			return err
		}
	}
	if _, err := h.getOrCreatePreferences(userID); err != nil {
		return err
	}
	_, err = database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		UPDATE user_preferences
		SET show_email = ?, use_tor_network = CASE WHEN ? THEN ? ELSE use_tor_network END, updated_at = ?
		WHERE user_id = ?
	`, settings.ShowEmail, settings.UseTorNetworkSet, settings.UseTorNetwork, dbtime.FormatSQLTimestamp(time.Now()), userID)
	return err
}

// updateAppearanceSettings updates appearance settings
func (h *UserSettingsHandler) updateAppearanceSettings(userID int64, settings *AppearanceSettings) error {
	current, err := h.getOrCreatePreferences(userID)
	if err != nil {
		return err
	}
	if settings.Theme == "" {
		settings.Theme = current.Theme
	}
	if settings.FontSize == "" {
		settings.FontSize = current.FontSize
	}
	if settings.DateFormat == "" {
		settings.DateFormat = current.DateFormat
	}
	if settings.TimeFormat == "" {
		settings.TimeFormat = current.TimeFormat
	}
	if settings.ReduceMotion == nil {
		settings.ReduceMotion = boolPointer(current.ReduceMotion)
	}
	// Validate theme
	validThemes := map[string]bool{"dark": true, "light": true, "auto": true}
	if !validThemes[settings.Theme] {
		return fmt.Errorf("theme must be one of: dark, light, auto")
	}
	validDateFormats := map[string]bool{"auto": true, "YYYY-MM-DD": true, "MM/DD/YYYY": true, "DD/MM/YYYY": true}
	if !validDateFormats[settings.DateFormat] {
		return fmt.Errorf("date_format must be one of: YYYY-MM-DD, MM/DD/YYYY, DD/MM/YYYY")
	}
	if settings.TimeFormat != "auto" && settings.TimeFormat != "12h" && settings.TimeFormat != "24h" {
		return fmt.Errorf("time_format must be one of: auto, 12h, 24h")
	}
	validFontSizes := map[string]bool{"small": true, "medium": true, "large": true}
	if !validFontSizes[settings.FontSize] {
		return fmt.Errorf("font_size must be one of: small, medium, large")
	}

	// updated_at is bound as canonical UTC text rather than as a raw time.Time,
	// which the SQLite driver would serialize in the host's LOCAL zone.
	_, err = database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		UPDATE user_preferences
		SET theme = ?, font_size = ?, reduce_motion = ?, date_format = ?, time_format = ?, updated_at = ?
		WHERE user_id = ?
	`, settings.Theme, settings.FontSize, *settings.ReduceMotion, settings.DateFormat, settings.TimeFormat, dbtime.FormatSQLTimestamp(time.Now()), userID)

	return err
}

// UserToken represents a user API token for display
type UserToken struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	IsLoginToken bool       `json:"is_login_token,omitempty"`
	TokenPrefix  string     `json:"token_prefix"`
	TokenMasked  string     `json:"token_masked"`
	Scopes       string     `json:"scopes"`
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	LastUsedAt   *time.Time `json:"last_used_at,omitempty"`
}

func userTokenResponse(token UserToken) serverroute.UserTokenResponse {
	return serverroute.UserTokenResponse{
		ID: token.ID, Name: token.Name, TokenPrefix: token.TokenPrefix,
		IsLoginToken: token.IsLoginToken,
		TokenMasked:  token.TokenMasked, Scopes: token.Scopes, CreatedAt: token.CreatedAt,
		ExpiresAt: token.ExpiresAt, LastUsedAt: token.LastUsedAt,
	}
}

// getUserTokens gets all API tokens for a user
func (h *UserSettingsHandler) getUserTokens(userID int64) ([]UserToken, error) {
	rows, err := database.QueryContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `
		SELECT id, name, token_prefix, token_last4, scope, created_at, expires_at, last_used_at
		FROM tokens WHERE owner_type = 'user' AND owner_id = ?
		ORDER BY created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close user token rows: %v", err)
		}
	}()

	var tokens []UserToken
	for rows.Next() {
		var t UserToken
		var name, scopes sql.NullString
		var tokenLast4 string
		// The three timestamps are scanned untyped and parsed in Go. Legacy rows
		// written before timestamps were canonicalized hold a Go
		// time.Time.String() layout the driver cannot scan into time.Time /
		// sql.NullTime, and the scan error below skips the row entirely — which
		// silently hid those tokens from the user's own token list.
		var createdAtRaw, expiresAtRaw, lastUsedAtRaw interface{}

		err := rows.Scan(&t.ID, &name, &t.TokenPrefix, &tokenLast4, &scopes, &createdAtRaw, &expiresAtRaw, &lastUsedAtRaw)
		if err != nil {
			continue
		}

		t.IsLoginToken = models.IsLoginTokenStorageName(name.String)
		t.Name = name.String
		if t.IsLoginToken {
			t.Name = "login"
		}
		t.TokenMasked = models.MaskToken(t.TokenPrefix, tokenLast4)
		t.Scopes = scopes.String
		if parsed, ok := dbtime.ParseStoredTimestamp(createdAtRaw); ok {
			t.CreatedAt = parsed
		}
		if parsed, ok := dbtime.ParseStoredTimestamp(expiresAtRaw); ok {
			expires := parsed
			t.ExpiresAt = &expires
		}
		if parsed, ok := dbtime.ParseStoredTimestamp(lastUsedAtRaw); ok {
			lastUsed := parsed
			t.LastUsedAt = &lastUsed
		}

		tokens = append(tokens, t)
	}

	return tokens, nil
}

// CreateTokenRequest represents a request to create a new API token
type CreateTokenRequest = serverroute.CreateTokenRequest

// CreateToken creates a new API token for the user
// Route: POST /api/v1/users/tokens
// @Summary Create API token
// @Description Create a named API token for programmatic access.
// @Tags User
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body CreateTokenRequest true "Token name"
// @Success 200 {object} map[string]interface{} "Token created — plaintext token returned once"
// @Failure 400 {object} map[string]interface{} "Validation error or token limit reached"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Router /api/v1/users/tokens [post]
func (h *UserSettingsHandler) CreateToken(w http.ResponseWriter, r *http.Request) {
	formSubmit := strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/x-www-form-urlencoded")
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		if formSubmit {
			http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
			return
		}
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	if !currentUserConfig().Tokens.Enabled {
		if formSubmit {
			http.Redirect(w, r, "/users/settings", http.StatusSeeOther)
		} else {
			RespondError(w, r, http.StatusForbidden, "TOKENS_DISABLED", Translate(r, "errors.validation_failed"))
		}
		return
	}

	var req CreateTokenRequest
	if formSubmit {
		if err := r.ParseForm(); err != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
		req.Name = strings.TrimSpace(r.PostForm.Get("name"))
		req.Scope = strings.TrimSpace(r.PostForm.Get("scope"))
		req.ExpiresIn = strings.TrimSpace(r.PostForm.Get("expires_in"))
		req.ExpiresAt = strings.TrimSpace(r.PostForm.Get("expires_at"))
		if req.Name == "" {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
	} else if !DecodeAndValidate(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if models.IsLoginTokenStorageName(req.Name) {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
		BadRequest(w, r, Translate(r, "errors.admin.admins.invalid_request_body"))
		return
	}
	if req.Scope == "" {
		req.Scope = models.ScopeGlobal
	}
	if req.Scope != models.ScopeGlobal && req.Scope != models.ScopeReadWrite && req.Scope != models.ScopeRead {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
		BadRequest(w, r, Translate(r, "errors.admin.admins.invalid_request_body"))
		return
	}
	expiresAtTime, expiryErr := resolveUserTokenExpiry(req, formSubmit, time.Now())
	if expiryErr != nil {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
		} else {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		}
		return
	}

	// Enforce the configured user token limit.
	maxTokens := currentUserConfig().Tokens.MaxPerUser
	if maxTokens <= 0 {
		maxTokens = 5
	}
	var count int
	if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM tokens WHERE owner_type = 'user' AND owner_id = ? AND name != 'login' AND name NOT LIKE 'login:%'", user.ID).Scan(&count); err != nil {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	if count >= maxTokens {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
		BadRequest(w, r, Translate(r, "errors.user.settings.maximum_5_tokens_per_user"))
		return
	}

	// Token names are unique per owner (AI.md requirements UNIQUE(owner_type, owner_id, name))
	var sameName int
	if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM tokens WHERE owner_type = 'user' AND owner_id = ? AND name = ?", user.ID, req.Name).Scan(&sameName); err != nil {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	if sameName > 0 {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
		Conflict(w, r, Translate(r, "errors.user.settings.token_name_exists"))
		return
	}

	// Generate token with usr_ prefix per AI.md requirements
	token, err := models.GenerateTokenWithPrefix(models.PrefixUser)
	if err != nil {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_generate_token"))
		return
	}
	tokenHash := models.HashToken(token)
	tokenPrefix := models.GetTokenPrefix(token)
	tokenLast4 := models.GetTokenLast4(token)

	// expires_at stays NULL for never-expiring tokens; otherwise it is bound as
	// canonical UTC text so every reader parses one layout.
	var expiresAt interface{}
	if expiresAtTime != nil {
		expiresAt = dbtime.FormatSQLTimestamp(*expiresAtTime)
	}

	// created_at is bound as canonical UTC text. Binding a raw time.Time makes
	// the SQLite driver serialize it as time.Time.String() in the host's LOCAL
	// zone, which no reader can compare against a UTC instant without guessing
	// the writer's offset.
	_, dbErr := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		INSERT INTO tokens (owner_type, owner_id, token_hash, token_prefix, token_last4, name, scope, created_at, expires_at)
		VALUES ('user', ?, ?, ?, ?, ?, ?, ?, ?)
	`, user.ID, tokenHash, tokenPrefix, tokenLast4, req.Name, req.Scope, dbtime.FormatSQLTimestamp(time.Now()), expiresAt)

	if dbErr != nil {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_create_token"))
		return
	}

	// Return the full token (only shown once)
	if formSubmit {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		tokens, _ := h.getUserTokens(user.ID)
		NegotiateResponse(w, r, "page/user/settings_tokens.tmpl", map[string]interface{}{
			"title": Translate(r, "user.settings.api_tokens"), "page": "settings",
			"settingsTab": "tokens", "user": user, "tokens": tokens,
			"token": token, "flash": TakeFlash(w, r),
		})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	writeJSON(w, http.StatusOK, serverroute.TokenCreatedResponse{Token: token, Message: Translate(r, "success.user.settings.token_created_this_token_will_only_be_shown_once")})
}

func resolveUserTokenExpiry(req CreateTokenRequest, formSubmit bool, now time.Time) (*time.Time, error) {
	preset := strings.TrimSpace(req.ExpiresIn)
	if preset == "" {
		preset = "default"
	}
	var expires time.Time
	switch preset {
	case "never":
		if strings.TrimSpace(req.ExpiresAt) != "" {
			return nil, fmt.Errorf("expires_at is only valid with custom expiry")
		}
		return nil, nil
	case "default":
		days := currentUserConfig().Tokens.ExpirationDays
		if days <= 0 {
			return nil, nil
		}
		expires = now.AddDate(0, 0, days)
	case "7d":
		expires = now.AddDate(0, 0, 7)
	case "1m":
		expires = now.AddDate(0, 1, 0)
	case "6m":
		expires = now.AddDate(0, 6, 0)
	case "1y":
		expires = now.AddDate(1, 0, 0)
	case "custom":
		value := strings.TrimSpace(req.ExpiresAt)
		var err error
		if formSubmit {
			parsed, parseErr := time.Parse("2006-01-02", value)
			if parseErr == nil {
				expires = time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 23, 59, 59, 0, time.UTC)
			} else {
				err = parseErr
			}
		} else {
			expires, err = time.Parse(time.RFC3339, value)
			if err == nil && (expires.Location() != time.UTC || !strings.HasSuffix(value, "Z")) {
				err = fmt.Errorf("expires_at must be UTC")
			}
		}
		if err != nil {
			return nil, fmt.Errorf("invalid custom expiry: %w", err)
		}
	default:
		return nil, fmt.Errorf("unsupported expiry preset")
	}
	if !expires.After(now) {
		return nil, fmt.Errorf("token expiry must be in the future")
	}
	if raw := strings.TrimSpace(currentSecurityTokenConfig().MaxExpiry); raw != "" {
		maximum, err := config.ParseDuration(raw)
		if err != nil || maximum <= 0 || expires.After(now.Add(maximum)) {
			return nil, fmt.Errorf("token expiry exceeds maximum lifetime")
		}
	}
	return &expires, nil
}

// RotateToken replaces a user's token value in place and reveals it once.
// Route: POST /users/tokens/{token_id}/rotate and POST /api/v1/users/tokens/{token_id}/rotate
func (h *UserSettingsHandler) RotateToken(w http.ResponseWriter, r *http.Request) {
	formSubmit := strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/x-www-form-urlencoded")
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		if formSubmit {
			http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
			return
		}
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	if formSubmit {
		if err := r.ParseForm(); err != nil || len(r.PostForm) > 1 || (len(r.PostForm) == 1 && r.PostForm.Get("csrf_token") == "") {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
	}
	tokenID := chi.URLParam(r, "token_id")
	numericID, idErr := strconv.ParseInt(tokenID, 10, 64)
	if idErr != nil || numericID <= 0 {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
		} else {
			NotFound(w, r, Translate(r, "errors.user.settings.token_not_found"))
		}
		return
	}
	token, err := models.GenerateTokenWithPrefix(models.PrefixUser)
	if err != nil {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
		} else {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
		}
		return
	}
	result, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		UPDATE tokens SET token_hash = ?, token_prefix = ?, token_last4 = ?
		WHERE id = ? AND owner_type = 'user' AND owner_id = ?
	`, models.HashToken(token), models.GetTokenPrefix(token), models.GetTokenLast4(token), numericID, user.ID)
	if err != nil {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
		} else {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
		}
		return
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
		} else {
			NotFound(w, r, Translate(r, "errors.user.settings.token_not_found"))
		}
		return
	}
	logSecurityAudit(r, "token.rotated", strconv.FormatInt(numericID, 10), "")
	if formSubmit {
		storeUserTokenForOneTimeView(w, r, user.ID, tokenID, token)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	rotated := serverroute.TokenRotatedResponse{OK: true}
	rotated.Data.ID, rotated.Data.Token = tokenID, token
	writeJSON(w, http.StatusOK, rotated)
}

// GetTokenDetails returns metadata for one token owned by the caller.
// @Summary Get API token details
// @Description Get metadata for one API token belonging to the authenticated user.
// @Tags User
// @Security BearerAuth
// @Produce json
// @Param token_id path int true "Token ID"
// @Success 200 {object} UserToken "Token metadata"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Failure 404 {object} map[string]interface{} "Token not found"
// @Router /api/v1/users/tokens/{token_id} [get]
func (h *UserSettingsHandler) GetTokenDetails(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	tokenID, err := strconv.ParseInt(strings.TrimSpace(chi.URLParam(r, "token_id")), 10, 64)
	if err != nil || tokenID <= 0 {
		NotFound(w, r, Translate(r, "errors.user.settings.token_not_found"))
		return
	}
	tokens, err := h.getUserTokens(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_get_tokens"))
		return
	}
	for _, token := range tokens {
		if token.ID == tokenID {
			writeJSON(w, http.StatusOK, userTokenResponse(token))
			return
		}
	}
	NotFound(w, r, Translate(r, "errors.user.settings.token_not_found"))
}

// RevokeToken revokes an API token.
// Route: DELETE /api/v1/users/tokens/{token_id}
// @Summary Revoke API token
// @Description Permanently revoke a user API token.
// @Tags User
// @Security BearerAuth
// @Produce json
// @Param token_id path int true "Token ID"
// @Success 200 {object} map[string]interface{} "Token revoked"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Failure 404 {object} map[string]interface{} "Token not found"
// @Router /api/v1/users/tokens/{token_id} [delete]
func (h *UserSettingsHandler) RevokeToken(w http.ResponseWriter, r *http.Request) {
	formSubmit := strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/x-www-form-urlencoded")
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		if formSubmit {
			http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
			return
		}
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	if formSubmit {
		if err := r.ParseForm(); err != nil || len(r.PostForm) > 1 || (len(r.PostForm) == 1 && r.PostForm.Get("csrf_token") == "") {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
	}

	tokenID := chi.URLParam(r, "token_id")

	result, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		DELETE FROM tokens WHERE id = ? AND owner_type = 'user' AND owner_id = ?
	`, tokenID, user.ID)

	if err != nil {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_revoke_token"))
		return
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		if formSubmit {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
			return
		}
		NotFound(w, r, Translate(r, "errors.user.settings.token_not_found"))
		return
	}
	if formSubmit {
		clearSiteDataOnTokenRevocation(w)
		SetFlash(w, r, "success", "flash.settings_saved")
		http.Redirect(w, r, "/users/tokens", http.StatusSeeOther)
		return
	}

	clearSiteDataOnTokenRevocation(w)
	writeJSON(w, http.StatusOK, serverroute.TokenRevokedResponse{Message: Translate(r, "success.user.settings.token_revoked")})
}

// ListTokens returns all tokens for the current user
// Route: GET /api/v1/users/tokens
// @Summary List API tokens
// @Description List all API tokens for the current user.
// @Tags User
// @Security BearerAuth
// @Produce json
// @Success 200 {object} map[string]interface{} "Token list"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Router /api/v1/users/tokens [get]
func (h *UserSettingsHandler) ListTokens(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	tokens, err := h.getUserTokens(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_get_tokens"))
		return
	}

	responses := make(serverroute.UserTokenListResponse, 0, len(tokens))
	for _, token := range tokens {
		responses = append(responses, userTokenResponse(token))
	}
	writeJSON(w, http.StatusOK, responses)
}

// ListSessions returns the authenticated user's active sessions.
// Route: GET /api/v1/users/security/sessions
func (h *UserSettingsHandler) ListSessions(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	sessionModel := &models.UserSessionModel{Store: h.DB}
	sessions, err := sessionModel.GetActiveSessions(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_list_sessions"))
		return
	}

	// Determine the hash of the current request's session so we can mark it.
	// The middleware stores the Session struct under SessionContextKey ("session").
	// Session.ID is the raw bearer token; we hash it to compare against stored hashes.
	var currentTokenHash string
	if sessionVal, ok := reqctx.GetValue(r.Context(), middleware.SessionContextKey); ok {
		if sess, ok := sessionVal.(*models.Session); ok && sess != nil {
			h := sha256.Sum256([]byte(sess.ID))
			currentTokenHash = hex.EncodeToString(h[:])
		}
	}

	items := make([]serverroute.UserSessionItem, 0, len(sessions))
	for _, s := range sessions {
		item := serverroute.UserSessionItem{
			ID:         s.ID,
			IPAddress:  s.IPAddress,
			UserAgent:  s.UserAgent,
			CreatedAt:  s.CreatedAt,
			ExpiresAt:  s.ExpiresAt,
			LastUsedAt: s.LastUsedAt,
		}
		// s.SessionID holds the stored token_hash; compare with the hash of the current token.
		if currentTokenHash != "" {
			item.IsCurrent = s.SessionID == currentTokenHash
		}
		items = append(items, item)
	}

	writeJSON(w, http.StatusOK, serverroute.UserSessionsResponse{Sessions: items})
}

// RevokeSession deletes a specific session by its integer row ID.
// Route: DELETE /api/v1/users/security/sessions/{session_id}
// The `:id` is the integer primary key from the session list, NOT the raw token.
func (h *UserSettingsHandler) RevokeSession(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	rowIDStr := chi.URLParam(r, "session_id")
	if rowIDStr == "" {
		BadRequest(w, r, Translate(r, "errors.user.settings.session_id_required"))
		return
	}
	rowID, err := strconv.ParseInt(rowIDStr, 10, 64)
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.user.settings.invalid_session_id"))
		return
	}

	// Verify the session belongs to the current user before deleting.
	// expires_at is compared in Go rather than in SQL: the sqlite driver
	// writes time.Time parameters using Go's default time.Time.String()
	// format (e.g. "2026-07-21 05:23:45.484833776 -0400 -0400"), which
	// SQLite's datetime()/julianday() functions cannot parse (they return
	// NULL), making any SQL-side "datetime(expires_at) > datetime('now')"
	// comparison silently match nothing. Parsing the stored text in Go
	// avoids depending on SQLite's date parser understanding that format.
	var ownerID int64
	var expiresAtRaw string
	err = database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
		`SELECT user_id, expires_at FROM user_sessions WHERE id = ?`,
		rowID,
	).Scan(&ownerID, &expiresAtRaw)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.user.settings.session_not_found"))
		return
	}
	if !dbtime.IsAfter(expiresAtRaw, time.Now()) {
		NotFound(w, r, Translate(r, "errors.user.settings.session_not_found"))
		return
	}
	if ownerID != user.ID {
		Forbidden(w, r, Translate(r, "errors.user.settings.session_does_not_belong_to_you"))
		return
	}

	sessionModel := &models.UserSessionModel{Store: h.DB}
	if err := sessionModel.DeleteSessionByRowID(rowID); err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_revoke_session"))
		return
	}
	clearSiteDataOnLogout(w)

	writeJSON(w, http.StatusOK, serverroute.MessageResponse{Message: Translate(r, "success.user.settings.session_revoked")})
}

// ShowSessionsPage renders the signed-in user's active sessions.
func (h *UserSettingsHandler) ShowSessionsPage(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusFound)
		return
	}
	sessions, err := (&models.UserSessionModel{Store: h.DB}).GetActiveSessions(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_list_sessions"))
		return
	}
	var currentTokenHash string
	if session, exists := middleware.GetCurrentSession(r); exists && session != nil {
		hash := sha256.Sum256([]byte(session.ID))
		currentTokenHash = hex.EncodeToString(hash[:])
	}
	type sessionPageItem struct {
		ID         int64
		IPAddress  string
		UserAgent  string
		CreatedAt  time.Time
		LastUsedAt time.Time
		IsCurrent  bool
	}
	items := make([]sessionPageItem, 0, len(sessions))
	for _, session := range sessions {
		items = append(items, sessionPageItem{
			ID:         session.ID,
			IPAddress:  session.IPAddress,
			UserAgent:  session.UserAgent,
			CreatedAt:  session.CreatedAt,
			LastUsedAt: session.LastUsedAt,
			IsCurrent:  currentTokenHash != "" && session.SessionID == currentTokenHash,
		})
	}
	NegotiateResponse(w, r, "page/user/security_sessions.tmpl", map[string]interface{}{
		"title":    Translate(r, "admin.user_detail.sessions_heading"),
		"page":     "security-sessions",
		"user":     user,
		"sessions": items,
		"flash":    TakeFlash(w, r),
	})
}

// RevokeSessionForm handles the CSRF-protected no-JavaScript session revoke form.
func (h *UserSettingsHandler) RevokeSessionForm(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	rowID, err := strconv.ParseInt(chi.URLParam(r, "session_id"), 10, 64)
	if err != nil || rowID < 1 {
		SetFlash(w, r, "error", "errors.user.settings.session_not_found")
		http.Redirect(w, r, "/users/security/sessions", http.StatusSeeOther)
		return
	}
	var ownerID int64
	var expiresAtRaw string
	var tokenHash string
	err = database.QueryRowContext(r.Context(), h.DB, database.TimeoutSimpleSelect,
		`SELECT user_id, expires_at, token_hash FROM user_sessions WHERE id = ?`, rowID).
		Scan(&ownerID, &expiresAtRaw, &tokenHash)
	if err != nil || !dbtime.IsAfter(expiresAtRaw, time.Now()) || ownerID != user.ID {
		SetFlash(w, r, "error", "errors.user.settings.session_not_found")
		http.Redirect(w, r, "/users/security/sessions", http.StatusSeeOther)
		return
	}
	current := false
	if session, exists := middleware.GetCurrentSession(r); exists && session != nil {
		hash := sha256.Sum256([]byte(session.ID))
		current = tokenHash == hex.EncodeToString(hash[:])
	}
	if err := (&models.UserSessionModel{Store: h.DB}).DeleteSessionByRowID(rowID); err != nil {
		SetFlash(w, r, "error", "errors.user.settings.failed_to_revoke_session")
		http.Redirect(w, r, "/users/security/sessions", http.StatusSeeOther)
		return
	}
	clearSiteDataOnLogout(w)
	if current {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.SetCookie(w, middleware.ClearSessionCookie(r, middleware.SessionAccountUser))
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	SetFlash(w, r, "success", "success.user.settings.session_revoked")
	http.Redirect(w, r, "/users/security/sessions", http.StatusSeeOther)
}
