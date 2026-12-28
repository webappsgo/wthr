// Package models provides user models per AI.md requirements
package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	utils "github.com/webappsgo/wthr/src/util"
)

// User represents a user account (stored in users.db)
// Per AI.md requirements: Users MUST be in users.db, NOT server.db
// Per AI.md requirements: Multi-user support with full profile fields
type User struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name,omitempty"`
	// Account email - used for security & account recovery
	// Per AI.md requirements: Password reset, 2FA recovery, security alerts
	Email string `json:"email"`
	// Notification email - used for non-security communications
	// Per AI.md requirements: Newsletters, updates, marketing, general notifications
	NotificationEmail string `json:"notification_email,omitempty"`
	Phone             string `json:"phone,omitempty"`
	// Never serialize password hash
	PasswordHash  string `json:"-"`
	AccountStatus string `json:"account_status,omitempty"`
	EmailVerified bool   `json:"email_verified"`
	IsActive      bool   `json:"is_active"`
	IsBanned      bool   `json:"is_banned"`
	BanReason     string `json:"ban_reason,omitempty"`
	// user or admin
	Role   string `json:"role"`
	RoleID int64  `json:"-"`
	// Profile visibility: public or private
	// Per AI.md requirements: Private profiles hidden from search/listings/public pages
	Visibility       string `json:"visibility"`
	TwoFactorEnabled bool   `json:"two_factor_enabled"`
	// Never serialize 2FA secret
	TwoFactorSecret string `json:"-"`
	// Avatar settings per AI.md requirements
	// AvatarType: gravatar, upload
	AvatarType string `json:"avatar_type,omitempty"`
	// AvatarURL: upload path; empty for Gravatar
	AvatarURL string `json:"avatar_url,omitempty"`
	// Profile fields per AI.md requirements
	// Bio: Short biography (max 500 chars)
	Bio string `json:"bio,omitempty"`
	// Location: Location (free text)
	Location string `json:"location,omitempty"`
	// Website: Personal website URL
	Website string `json:"website,omitempty"`
	// Timezone: IANA timezone
	Timezone     string     `json:"timezone,omitempty"`
	DateFormat   string     `json:"date_format,omitempty"`
	TimeFormat   string     `json:"time_format,omitempty"`
	FontSize     string     `json:"font_size,omitempty"`
	ReduceMotion bool       `json:"reduce_motion,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	LastLoginAt  *time.Time `json:"last_login_at,omitempty"`
	LastLoginIP  string     `json:"last_login_ip,omitempty"`
}

// UserSession represents an active user session
// Per AI.md requirements: Session-based authentication for users
type UserSession struct {
	ID     int64 `json:"id"`
	UserID int64 `json:"user_id"`
	// Secure random token
	SessionID  string    `json:"session_id"`
	IPAddress  string    `json:"ip_address"`
	UserAgent  string    `json:"user_agent"`
	Source     string    `json:"source"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	LastUsedAt time.Time `json:"last_used_at"`
}

// UserPreferences stores user-specific settings
type UserPreferences struct {
	ID     int64 `json:"id"`
	UserID int64 `json:"user_id"`
	// light, dark, auto
	Theme        string `json:"theme"`
	FontSize     string `json:"font_size"`
	ReduceMotion bool   `json:"reduce_motion"`
	DateFormat   string `json:"date_format"`
	TimeFormat   string `json:"time_format"`
	// celsius, fahrenheit
	TemperatureUnit string `json:"temperature_unit"`
	// hPa, inHg, mmHg
	PressureUnit string `json:"pressure_unit"`
	// kmh, mph, ms, kts
	WindSpeedUnit string `json:"wind_speed_unit"`
	// mm, in
	PrecipitationUnit    string    `json:"precipitation_unit"`
	UseTorNetwork        *bool     `json:"use_tor_network"`
	NotificationsEnabled bool      `json:"notifications_enabled"`
	EmailNotifications   bool      `json:"email_notifications"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// UserEmailVerification represents an email verification token
type UserEmailVerification struct {
	ID        int64     `json:"id"`
	UserType  string    `json:"user_type"`
	UserID    int64     `json:"user_id"`
	Token     string    `json:"token"`
	Email     string    `json:"email"`
	Purpose   string    `json:"purpose"`
	CreatedAt time.Time `json:"created_at"`
	// Expiry follows user.registration.email_verify_ttl.
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
}

// UserPasswordReset represents a password reset token
type UserPasswordReset struct {
	ID        int64     `json:"id"`
	UserID    int64     `json:"user_id"`
	Token     string    `json:"token"`
	CreatedAt time.Time `json:"created_at"`
	// Expiry follows user.password_reset_ttl.
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
}

// UserActivityLog represents user activity logging
type UserActivityLog struct {
	ID     int64 `json:"id"`
	UserID int64 `json:"user_id"`
	// login, logout, password_change, etc.
	ActivityType string    `json:"activity_type"`
	IPAddress    string    `json:"ip_address"`
	UserAgent    string    `json:"user_agent"`
	Details      string    `json:"details,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// SessionExpired checks if a user session has expired
func (s *UserSession) SessionExpired() bool {
	return time.Now().After(s.ExpiresAt)
}

// IsExpired checks if an email verification token has expired
func (v *UserEmailVerification) IsExpired() bool {
	return time.Now().After(v.ExpiresAt)
}

// IsUsed checks if an email verification token has been used
func (v *UserEmailVerification) IsUsed() bool {
	return v.UsedAt != nil
}

// IsExpired checks if a password reset token has expired
func (r *UserPasswordReset) IsExpired() bool {
	return time.Now().After(r.ExpiresAt)
}

// IsUsed checks if a password reset token has been used
func (r *UserPasswordReset) IsUsed() bool {
	return r.UsedAt != nil
}

// UserModel handles user database operations
// Per AI.md requirements: All operations MUST use users.db
type UserModel struct {
	Store  *database.Store
	testDB *sql.DB
}

// getDB returns the users.db handle this model was constructed with. Every
// table UserModel touches (users, user_preferences) is declared in
// database.UsersSchema, so the injected handle is the correct database for
// every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global users handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *UserModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

func (m *UserModel) HasDuplicateExternalIdentity(source, externalID string) (bool, error) {
	if strings.TrimSpace(source) == "" || strings.TrimSpace(externalID) == "" {
		return false, nil
	}
	var count int
	if err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect,
		`SELECT COUNT(*) FROM users WHERE source=? AND external_id=?`, source, externalID).Scan(&count); err != nil {
		return false, fmt.Errorf("check external user identity uniqueness: %w", err)
	}
	return count > 1, nil
}

func (m *UserModel) HasDuplicateLDAPIdentity(provider, externalID string) (bool, error) {
	duplicate, err := m.HasDuplicateExternalIdentity("ldap:"+provider, externalID)
	if err != nil || duplicate {
		return duplicate, err
	}
	var count int
	if err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect,
		`SELECT COUNT(*) FROM user_ldap_mappings WHERE ldap_server=? AND ldap_uid=?`, provider, externalID).Scan(&count); err != nil {
		return false, fmt.Errorf("check LDAP user identity uniqueness: %w", err)
	}
	return count > 1, nil
}

// CreateUserAccount creates a new user account
// Per AI.md requirements: Uses Argon2id for password hashing
func (m *UserModel) CreateUserAccount(username, email, password string, role ...string) (*User, error) {
	if err := ValidatePassword(password); err != nil {
		return nil, err
	}
	// Use the configured default role when no role was supplied.
	userRole := ""
	if len(role) > 0 {
		userRole = role[0]
	}
	if userRole == "" {
		var err error
		userRole, err = ConfiguredDefaultRole()
		if err != nil {
			return nil, fmt.Errorf("resolve default user role: %w", err)
		}
	}
	userRole, err := NormalizeRoleName(userRole)
	if err != nil {
		return nil, fmt.Errorf("invalid user role: %w", err)
	}
	roleID, err := (&RoleModel{Store: m.getDB()}).IDByName(userRole)
	if err != nil {
		return nil, fmt.Errorf("resolve user role: %w", err)
	}

	// Hash password using Argon2id (AI.md requirements requirement)
	passwordHash, err := HashPassword(password)
	if err != nil {
		return nil, fmt.Errorf("failed to hash password: %w", err)
	}

	// created_at and updated_at are bound as canonical UTC text rather than left
	// to CURRENT_TIMESTAMP, which is UTC text on SQLite but a server-zone value on
	// PostgreSQL/MySQL. Binding the value keeps every writer of these columns in
	// the one layout parseStoredTimestamp understands.
	now := time.Now().UTC()

	var userID int64
	err = database.WithTransaction(context.Background(), m.getDB(), func(tx *sql.Tx) error {
		// Insert the account and its default preferences as one short transaction.
		result, err := tx.Exec(`
			INSERT INTO users (username, email, password_hash, password_changed_at, role, role_id, email_verified, is_active, is_banned, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 0, 1, 0, ?, ?)
		`, username, email, passwordHash, sqlTimestamp(now), userRole, roleID, sqlTimestamp(now), sqlTimestamp(now))
		if err != nil {
			return fmt.Errorf("failed to create user: %w", err)
		}
		userID, err = result.LastInsertId()
		if err != nil {
			return fmt.Errorf("failed to get user ID: %w", err)
		}
		if err := RecordPasswordHistory(tx, "user", userID, passwordHash, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`
			INSERT INTO user_preferences (user_id, theme, temperature_unit, pressure_unit, wind_speed_unit, precipitation_unit, notifications_enabled, email_notifications, created_at, updated_at)
			VALUES (?, 'auto', 'celsius', 'hPa', 'kmh', 'mm', 1, 1, ?, ?)
		`, userID, sqlTimestamp(now), sqlTimestamp(now)); err != nil {
			return fmt.Errorf("failed to create user preferences: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return m.GetByID(userID)
}

// CreatePendingActivationAccount creates a passwordless user that cannot log
// in until its one-shot activation token is consumed.
func (m *UserModel) CreatePendingActivationAccount(username, email, role string) (int64, string, error) {
	if role == "" {
		var err error
		role, err = ConfiguredDefaultRole()
		if err != nil {
			return 0, "", fmt.Errorf("resolve default activation role: %w", err)
		}
	}
	role, err := NormalizeRoleName(role)
	if err != nil {
		return 0, "", fmt.Errorf("invalid activation role: %w", err)
	}
	roleID, err := (&RoleModel{Store: m.getDB()}).IDByName(role)
	if err != nil {
		return 0, "", fmt.Errorf("resolve activation role: %w", err)
	}
	token, err := GenerateSecureToken(32)
	if err != nil {
		return 0, "", fmt.Errorf("failed to generate activation token: %w", err)
	}
	now := time.Now().UTC()
	var userID int64
	err = database.WithTransaction(context.Background(), m.getDB(), func(tx *sql.Tx) error {
		result, err := tx.Exec(`
			INSERT INTO users (username, email, password_hash, account_status, role, role_id, email_verified, is_active, is_banned, created_at, updated_at)
			VALUES (?, ?, NULL, 'pending_activation', ?, ?, 0, 0, 0, ?, ?)
		`, username, email, role, roleID, sqlTimestamp(now), sqlTimestamp(now))
		if err != nil {
			return fmt.Errorf("failed to create pending account: %w", err)
		}
		userID, err = result.LastInsertId()
		if err != nil {
			return fmt.Errorf("failed to get new user ID: %w", err)
		}
		_, err = tx.Exec(`
			INSERT INTO user_preferences (user_id, theme, temperature_unit, pressure_unit, wind_speed_unit, precipitation_unit, notifications_enabled, email_notifications, created_at, updated_at)
			VALUES (?, 'auto', 'celsius', 'hPa', 'kmh', 'mm', 1, 1, ?, ?)
		`, userID, sqlTimestamp(now), sqlTimestamp(now))
		if err != nil {
			return fmt.Errorf("failed to create user preferences: %w", err)
		}
		_, err = tx.Exec(`
			INSERT INTO user_activations (token_hash, user_id, created_at, expires_at)
			VALUES (?, ?, ?, ?)
		`, HashAPIToken(token), userID, dbtime.FormatSQLTimestamp(now), dbtime.FormatSQLTimestamp(now.Add(UserActivationTTL)))
		if err != nil {
			return fmt.Errorf("failed to create activation token: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, "", err
	}
	return userID, token, nil
}

// GetByID retrieves a user by ID
func (m *UserModel) GetByID(id int64) (*User, error) {
	var user User

	// created_at, updated_at and last_login_at are scanned as raw driver values
	// and resolved with parseStoredTimestamp instead of being scanned straight
	// into time.Time/sql.NullTime. users rows written by an older build
	// hold the local-zone time.Time.String() text, which database/sql cannot
	// convert - the whole SELECT failed with a scan error and the account looked
	// as if it did not exist.
	var storedCreatedAt interface{}
	var storedUpdatedAt interface{}
	var storedLastLoginAt interface{}
	var displayName sql.NullString
	var passwordHash sql.NullString
	var notificationEmail sql.NullString
	var phone sql.NullString
	var banReason sql.NullString
	var visibility sql.NullString
	var twoFactorSecret sql.NullString
	var avatarType sql.NullString
	var avatarURL sql.NullString
	var bio sql.NullString
	var location sql.NullString
	var website sql.NullString
	var timezone sql.NullString
	var lastLoginIP sql.NullString

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, username, display_name, notification_email, email, phone, password_hash,
		       account_status, email_verified, is_active, is_banned, ban_reason,
		       COALESCE((SELECT name FROM server_roles WHERE id = users.role_id), 'user'), role_id, visibility,
		       CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type = 'user' AND user_id = users.id AND state = 'active') THEN 1 ELSE 0 END,
		       (SELECT secret FROM totp_secrets WHERE user_type = 'user' AND user_id = users.id AND state = 'active'), avatar_type, avatar_url, bio,
		       location, website, timezone, created_at, updated_at,
		       last_login_at, last_login_ip,
	       COALESCE((SELECT date_format FROM user_preferences WHERE user_id = users.id), 'auto'),
	       COALESCE((SELECT time_format FROM user_preferences WHERE user_id = users.id), 'auto')
		FROM users
		WHERE id = ?
	`, id).Scan(
		&user.ID,
		&user.Username,
		&displayName,
		&notificationEmail,
		&user.Email,
		&phone,
		&passwordHash,
		&user.AccountStatus,
		&user.EmailVerified,
		&user.IsActive,
		&user.IsBanned,
		&banReason,
		&user.Role,
		&user.RoleID,
		&visibility,
		&user.TwoFactorEnabled,
		&twoFactorSecret,
		&avatarType,
		&avatarURL,
		&bio,
		&location,
		&website,
		&timezone,
		&storedCreatedAt,
		&storedUpdatedAt,
		&storedLastLoginAt,
		&lastLoginIP,
		&user.DateFormat,
		&user.TimeFormat,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("user not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get user: %w", err)
	}

	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		user.CreatedAt = parsed
	}
	user.PasswordHash = passwordHash.String
	if parsed, ok := parseStoredTimestamp(storedUpdatedAt); ok {
		user.UpdatedAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedLastLoginAt); ok {
		user.LastLoginAt = &parsed
	}
	if lastLoginIP.Valid {
		user.LastLoginIP = lastLoginIP.String
	}
	if banReason.Valid {
		user.BanReason = banReason.String
	}
	if displayName.Valid {
		user.DisplayName = displayName.String
	}
	if notificationEmail.Valid {
		user.NotificationEmail = notificationEmail.String
	}
	if phone.Valid {
		user.Phone = phone.String
	}
	if visibility.Valid {
		user.Visibility = visibility.String
	}
	if twoFactorSecret.Valid {
		user.TwoFactorSecret = twoFactorSecret.String
	}
	if avatarType.Valid {
		user.AvatarType = avatarType.String
	}
	if avatarURL.Valid {
		user.AvatarURL = avatarURL.String
	}
	if bio.Valid {
		user.Bio = bio.String
	}
	if location.Valid {
		user.Location = location.String
	}
	if website.Valid {
		user.Website = website.String
	}
	if timezone.Valid {
		user.Timezone = timezone.String
	}

	return &user, nil
}

// GetByUsername retrieves a user by username
func (m *UserModel) GetByUsername(username string) (*User, error) {
	var user User

	// See UserModel.GetByID for why the timestamp columns are scanned as raw
	// driver values instead of straight into time.Time/sql.NullTime.
	var storedCreatedAt interface{}
	var storedUpdatedAt interface{}
	var storedLastLoginAt interface{}
	var lastLoginIP, banReason, twoFactorSecret, passwordHash sql.NullString

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, username, email, password_hash, account_status,
		       COALESCE((SELECT name FROM server_roles WHERE id = users.role_id), 'user'), role_id,
		       email_verified, is_active, is_banned, ban_reason,
		       CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type = 'user' AND user_id = users.id AND state = 'active') THEN 1 ELSE 0 END,
		       (SELECT secret FROM totp_secrets WHERE user_type = 'user' AND user_id = users.id AND state = 'active'), created_at, updated_at, last_login_at, last_login_ip
		FROM users
		WHERE username = ?
	`, username).Scan(
		&user.ID,
		&user.Username,
		&user.Email,
		&passwordHash,
		&user.AccountStatus,
		&user.Role,
		&user.RoleID,
		&user.EmailVerified,
		&user.IsActive,
		&user.IsBanned,
		&banReason,
		&user.TwoFactorEnabled,
		&twoFactorSecret,
		&storedCreatedAt,
		&storedUpdatedAt,
		&storedLastLoginAt,
		&lastLoginIP,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("user not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get user: %w", err)
	}

	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		user.CreatedAt = parsed
	}
	user.PasswordHash = passwordHash.String
	if parsed, ok := parseStoredTimestamp(storedUpdatedAt); ok {
		user.UpdatedAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedLastLoginAt); ok {
		user.LastLoginAt = &parsed
	}
	if lastLoginIP.Valid {
		user.LastLoginIP = lastLoginIP.String
	}
	if banReason.Valid {
		user.BanReason = banReason.String
	}
	if twoFactorSecret.Valid {
		user.TwoFactorSecret = twoFactorSecret.String
	}

	return &user, nil
}

// GetByEmail retrieves a user by email
func (m *UserModel) GetByEmail(email string) (*User, error) {
	var user User

	// See UserModel.GetByID for why the timestamp columns are scanned as raw
	// driver values instead of straight into time.Time/sql.NullTime.
	var storedCreatedAt interface{}
	var storedUpdatedAt interface{}
	var storedLastLoginAt interface{}
	var lastLoginIP, banReason, twoFactorSecret, passwordHash sql.NullString

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, username, email, password_hash, account_status, email_verified, is_active, is_banned, ban_reason,
		       CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type = 'user' AND user_id = users.id AND state = 'active') THEN 1 ELSE 0 END,
		       (SELECT secret FROM totp_secrets WHERE user_type = 'user' AND user_id = users.id AND state = 'active'), created_at, updated_at, last_login_at, last_login_ip
		FROM users
		WHERE email = ?
	`, email).Scan(
		&user.ID,
		&user.Username,
		&user.Email,
		&passwordHash,
		&user.AccountStatus,
		&user.EmailVerified,
		&user.IsActive,
		&user.IsBanned,
		&banReason,
		&user.TwoFactorEnabled,
		&twoFactorSecret,
		&storedCreatedAt,
		&storedUpdatedAt,
		&storedLastLoginAt,
		&lastLoginIP,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("user not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get user: %w", err)
	}

	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		user.CreatedAt = parsed
	}
	user.PasswordHash = passwordHash.String
	if parsed, ok := parseStoredTimestamp(storedUpdatedAt); ok {
		user.UpdatedAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedLastLoginAt); ok {
		user.LastLoginAt = &parsed
	}
	if lastLoginIP.Valid {
		user.LastLoginIP = lastLoginIP.String
	}
	if banReason.Valid {
		user.BanReason = banReason.String
	}
	if twoFactorSecret.Valid {
		user.TwoFactorSecret = twoFactorSecret.String
	}

	return &user, nil
}

// ListUsers retrieves all users with pagination
func (m *UserModel) ListUsers(offset, limit int) ([]*User, error) {
	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutComplexSelect, `
		SELECT id, username, email, display_name, email_verified, is_active, is_banned, ban_reason,
		       CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type = 'user' AND user_id = users.id AND state = 'active') THEN 1 ELSE 0 END,
		       created_at, updated_at, last_login_at, last_login_ip
		FROM users
		ORDER BY created_at DESC
		LIMIT ? OFFSET ?
	`, limit, offset)

	if err != nil {
		return nil, fmt.Errorf("failed to list users: %w", err)
	}
	defer closeRows(rows)

	var users []*User
	for rows.Next() {
		var user User
		var lastLoginIP, banReason, displayName sql.NullString

		// See UserModel.GetByID for why the timestamp columns are scanned as raw
		// driver values. Here a single legacy row would have aborted the entire
		// user listing, not just its own entry.
		var storedCreatedAt interface{}
		var storedUpdatedAt interface{}
		var storedLastLoginAt interface{}

		err := rows.Scan(
			&user.ID,
			&user.Username,
			&user.Email,
			&displayName,
			&user.EmailVerified,
			&user.IsActive,
			&user.IsBanned,
			&banReason,
			&user.TwoFactorEnabled,
			&storedCreatedAt,
			&storedUpdatedAt,
			&storedLastLoginAt,
			&lastLoginIP,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan user: %w", err)
		}

		if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
			user.CreatedAt = parsed
		}
		if parsed, ok := parseStoredTimestamp(storedUpdatedAt); ok {
			user.UpdatedAt = parsed
		}
		if parsed, ok := parseStoredTimestamp(storedLastLoginAt); ok {
			user.LastLoginAt = &parsed
		}
		if lastLoginIP.Valid {
			user.LastLoginIP = lastLoginIP.String
		}
		if displayName.Valid {
			user.DisplayName = displayName.String
		}
		if banReason.Valid {
			user.BanReason = banReason.String
		}

		users = append(users, &user)
	}

	return users, nil
}

// CountUsers returns the total number of users
func (m *UserModel) CountUsers() (int, error) {
	var count int
	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM users`).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count users: %w", err)
	}
	return count, nil
}

// UpdateUserProfile updates a user's information
// updated_at is bound as canonical UTC text on both branches so the value does
// not depend on what CURRENT_TIMESTAMP means to the backend in use.
func (m *UserModel) UpdateUserProfile(id int64, username, email string, role ...string) error {
	// If role is provided, update it too
	if len(role) > 0 && role[0] != "" {
		roleName, err := NormalizeRoleName(role[0])
		if err != nil {
			return fmt.Errorf("invalid user role: %w", err)
		}
		roleID, err := (&RoleModel{Store: m.getDB()}).IDByName(roleName)
		if err != nil {
			return fmt.Errorf("resolve user role: %w", err)
		}
		_, err = database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
			UPDATE users
			SET username = ?, email = ?, role = ?, role_id = ?, updated_at = ?
			WHERE id = ?
		`, username, email, roleName, roleID, sqlTimestamp(time.Now()), id)

		if err != nil {
			return fmt.Errorf("failed to update user: %w", err)
		}
	} else {
		_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
			UPDATE users
			SET username = ?, email = ?, updated_at = ?
			WHERE id = ?
		`, username, email, sqlTimestamp(time.Now()), id)

		if err != nil {
			return fmt.Errorf("failed to update user: %w", err)
		}
	}

	return nil
}

// UpdatePassword updates a user's password using Argon2id
// Per AI.md requirements: MUST use Argon2id for password hashing
func (m *UserModel) UpdatePassword(id int64, newPassword string) error {
	if id <= 0 {
		return errors.New("invalid user ID")
	}
	now := time.Now().UTC()
	return database.WithTransaction(context.Background(), m.getDB(), func(tx *sql.Tx) error {
		var currentHash sql.NullString
		if err := tx.QueryRow(`SELECT password_hash FROM users WHERE id = ?`, id).Scan(&currentHash); err != nil {
			return fmt.Errorf("load user password: %w", err)
		}
		oldHash := ""
		if currentHash.Valid {
			oldHash = currentHash.String
		}
		if err := ValidateNewPasswordTx(tx, "user", id, newPassword, oldHash); err != nil {
			return err
		}
		passwordHash, err := HashPassword(newPassword)
		if err != nil {
			return fmt.Errorf("failed to hash password: %w", err)
		}
		result, err := tx.Exec(`UPDATE users SET password_hash = ?, password_changed_at = ?, must_change_password = 0, updated_at = ? WHERE id = ?`, passwordHash, sqlTimestamp(now), sqlTimestamp(now), id)
		if err != nil {
			return fmt.Errorf("failed to update password: %w", err)
		}
		changed, err := result.RowsAffected()
		if err != nil || changed != 1 {
			return errors.New("user account not found")
		}
		return RecordPasswordHistory(tx, "user", id, passwordHash, now)
	})
}

// UpdateLastLogin updates the last login timestamp and IP.
// last_login_at is bound as canonical UTC text; its placeholder is first in the
// SET list, so the timestamp is the first value in the argument list.
func (m *UserModel) UpdateLastLogin(id int64, ipAddress string) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE users
		SET last_login_at = ?, last_login_ip = ?
		WHERE id = ?
	`, sqlTimestamp(time.Now()), ipAddress, id)

	if err != nil {
		return fmt.Errorf("failed to update last login: %w", err)
	}

	return nil
}

// VerifyEmail marks a user's email as verified
func (m *UserModel) VerifyEmail(id int64) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE users
		SET email_verified = 1, updated_at = ?
		WHERE id = ?
	`, sqlTimestamp(time.Now()), id)

	if err != nil {
		return fmt.Errorf("failed to verify email: %w", err)
	}

	return nil
}

// SetActive sets the user's active status
func (m *UserModel) SetActive(id int64, isActive bool) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE users
		SET is_active = ?, updated_at = ?
		WHERE id = ?
	`, isActive, sqlTimestamp(time.Now()), id)

	if err != nil {
		return fmt.Errorf("failed to set active status: %w", err)
	}

	return nil
}

// BanUser bans a user with a reason
func (m *UserModel) BanUser(id int64, reason string) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE users
		SET is_banned = 1, ban_reason = ?, updated_at = ?
		WHERE id = ?
	`, reason, sqlTimestamp(time.Now()), id)

	if err != nil {
		return fmt.Errorf("failed to ban user: %w", err)
	}

	return nil
}

// UnbanUser unbans a user
func (m *UserModel) UnbanUser(id int64) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE users
		SET is_banned = 0, ban_reason = NULL, updated_at = ?
		WHERE id = ?
	`, sqlTimestamp(time.Now()), id)

	if err != nil {
		return fmt.Errorf("failed to unban user: %w", err)
	}

	return nil
}

// DeleteUserAccount deletes a user account
func (m *UserModel) DeleteUserAccount(id int64) error {
	if err := database.DeleteUserAccount(context.Background(), m.getDB(), int64(id)); err != nil {
		return fmt.Errorf("failed to delete user: %w", err)
	}
	return nil
}

// VerifyCredentials verifies username/password and returns user if valid
// Per AI.md requirements: Uses Argon2id for password verification
func (m *UserModel) VerifyCredentials(username, password string) (*User, error) {
	// Get user by username or email
	user, err := m.GetByUsername(username)
	if err != nil {
		// Try email
		user, err = m.GetByEmail(username)
		if err != nil {
			VerifyDummyPassword(password)
			return nil, fmt.Errorf("invalid credentials")
		}
	}
	if user.AccountStatus == "pending_activation" || user.PasswordHash == "" {
		VerifyDummyPassword(password)
		return nil, fmt.Errorf("invalid credentials")
	}

	// Verify password with Argon2id
	valid, err := VerifyPassword(password, user.PasswordHash)
	if err != nil {
		return nil, fmt.Errorf("failed to verify password: %w", err)
	}

	if !valid {
		return nil, fmt.Errorf("invalid credentials")
	}

	// Check if account is active
	if !user.IsActive {
		return nil, fmt.Errorf("account is disabled")
	}

	// Check if account is banned
	if user.IsBanned {
		return nil, fmt.Errorf("account is banned: %s", user.BanReason)
	}

	return user, nil
}

// Enable2FA enables two-factor authentication for a user. The TOTP secret is
// encrypted at rest with AES-256-GCM under server.security.encryption_key
// per AI.md requirements ("Data protection matrix") before it is persisted.
func (m *UserModel) Enable2FA(id int64, secret string) error {
	encryptedSecret, err := encryptTwoFactorSecret(secret)
	if err != nil {
		return fmt.Errorf("failed to encrypt 2FA secret: %w", err)
	}

	err = database.WithTransaction(context.Background(), m.getDB(), func(tx *sql.Tx) error {
		var state string
		lookupErr := tx.QueryRow(`SELECT state FROM totp_secrets WHERE user_type = 'user' AND user_id = ?`, id).Scan(&state)
		if lookupErr != nil && lookupErr != sql.ErrNoRows {
			return lookupErr
		}
		if lookupErr == sql.ErrNoRows {
			if _, err := tx.Exec(`INSERT INTO totp_secrets (user_type, user_id, secret, state) VALUES ('user', ?, ?, 'active')`, id, encryptedSecret); err != nil {
				return err
			}
		} else if _, err := tx.Exec(`UPDATE totp_secrets SET secret = ?, state = 'active', pending_expires_at = NULL WHERE user_type = 'user' AND user_id = ?`, encryptedSecret, id); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE users SET updated_at = ? WHERE id = ?`, sqlTimestamp(time.Now()), id)
		return err
	})

	if err != nil {
		return fmt.Errorf("failed to enable 2FA: %w", err)
	}

	return nil
}

// twoFactorEncryptionKey returns the configured server.security.encryption_key,
// nil-safe per the codebase convention (config.DefaultEmailAddress,
// (*AppConfig).GetAdminPath) since config.GetGlobalConfig() can return nil
// before any config has been loaded (e.g. test harnesses that never call
// config.SetGlobalConfig). In production LoadConfig always generates and
// persists this key on first run, so an empty result here only ever happens
// in a test fixture, never at real runtime.
func twoFactorEncryptionKey() string {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return ""
	}
	return cfg.Server.Security.EncryptionKey
}

// encryptTwoFactorSecret encrypts a plaintext TOTP secret with the
// project-wide server.security.encryption_key. If no valid key is
// configured (only possible outside production, see twoFactorEncryptionKey),
// the secret is stored as-is rather than failing 2FA setup outright.
func encryptTwoFactorSecret(secret string) (string, error) {
	key := twoFactorEncryptionKey()
	if key == "" {
		return "", fmt.Errorf("server.security.encryption_key is required to enable 2FA")
	}
	return utils.EncryptAtRest(key, secret)
}

// DecryptTwoFactorSecret returns the plaintext TOTP secret for a stored
// totp_secrets.secret value. It transparently handles the
// one-time migration from legacy plaintext secrets (stored before AI.md
// PART 11 at-rest encryption was implemented): if the stored value does not
// decrypt as AES-256-GCM ciphertext, it is treated as legacy plaintext and
// returned as-is so existing 2FA users are not locked out. Callers that
// re-persist the secret afterward (e.g. on next successful verify) should
// prefer Enable2FA so the value gets encrypted going forward.
func DecryptTwoFactorSecret(stored string) (string, error) {
	if stored == "" {
		return "", nil
	}

	key := twoFactorEncryptionKey()
	if key != "" && utils.IsEncryptedAtRestGrace(key, stored) {
		plain, _, err := utils.DecryptAtRestGrace(key, stored)
		return plain, err
	}

	// Legacy plaintext secret from before at-rest encryption existed.
	return stored, nil
}

// Disable2FA disables two-factor authentication for a user
func (m *UserModel) Disable2FA(id int64) error {
	err := database.WithTransaction(context.Background(), m.getDB(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM totp_secrets WHERE user_type = 'user' AND user_id = ?`, id); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE users SET updated_at = ? WHERE id = ?`, sqlTimestamp(time.Now()), id)
		return err
	})

	if err != nil {
		return fmt.Errorf("failed to disable 2FA: %w", err)
	}

	return nil
}

// GetAll returns all users (alias for ListUsers with no pagination)
func (m *UserModel) GetAll() ([]*User, error) {
	return m.ListUsers(0, 10000)
}

// Count returns total number of users (alias for CountUsers)
func (m *UserModel) Count() (int, error) {
	return m.CountUsers()
}

// CountByRole returns count of users by role
func (m *UserModel) CountByRole(role string) (int, error) {
	query := `SELECT COUNT(*) FROM users u JOIN server_roles r ON r.id = u.role_id WHERE r.name = ?`
	var count int
	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, query, role).Scan(&count)
	return count, err
}

// GetByIdentifier resolves an all-digit value as a user ID, a value containing
// @ as an email, and every other value as a username.
func (m *UserModel) GetByIdentifier(identifier string) (*User, error) {
	if identifier != "" {
		isUserID := true
		for _, char := range identifier {
			if char < '0' || char > '9' {
				isUserID = false
				break
			}
		}
		if isUserID {
			id, err := strconv.ParseInt(identifier, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid user id: %w", err)
			}
			return m.GetByID(id)
		}
	}
	if strings.Contains(identifier, "@") {
		return m.GetByEmail(identifier)
	}
	return m.GetByUsername(identifier)
}

// CheckPassword verifies a user's password
func (m *UserModel) CheckPassword(user *User, password string) bool {
	valid, err := VerifyPassword(password, user.PasswordHash)
	return err == nil && valid
}

// UpdateProfile updates current-user profile information.
func (m *UserModel) UpdateProfile(id int64, displayName, phone string) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE users
		SET display_name = ?, phone = ?, updated_at = ?
		WHERE id = ?
	`, displayName, phone, sqlTimestamp(time.Now()), id)

	if err != nil {
		return fmt.Errorf("failed to update profile: %w", err)
	}

	return nil
}

// EnableTwoFactor is an alias for Enable2FA
func (m *UserModel) EnableTwoFactor(id int64, secret string) error {
	return m.Enable2FA(id, secret)
}

// DisableTwoFactor is an alias for Disable2FA
func (m *UserModel) DisableTwoFactor(id int64) error {
	return m.Disable2FA(id)
}

// hashUserToken returns the lower-hex SHA-256 digest of rawToken.
// Mirrors the identical helper in session.go — both models share the same
// user_sessions table and must hash tokens identically.
func hashUserToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

// UserSessionModel handles user session operations
// Per AI.md requirements: Session-based authentication required
type UserSessionModel struct {
	Store  *database.Store
	testDB *sql.DB
}

// getDB returns the users.db handle this model was constructed with. The only
// table UserSessionModel touches (user_sessions) is declared in
// database.UsersSchema, so the injected handle is the correct database for
// every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global users handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *UserSessionModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

// CreateSession creates a new user session
func (m *UserSessionModel) CreateSession(userID int64, ipAddress, userAgent string, duration time.Duration) (*UserSession, error) {
	return m.CreateSessionWithSource(userID, ipAddress, userAgent, duration, "local")
}

// CreateSessionWithSource creates a session tied to its authentication provider.
func (m *UserSessionModel) CreateSessionWithSource(userID int64, ipAddress, userAgent string, duration time.Duration, source string) (*UserSession, error) {
	sessionID, err := GenerateSessionID()
	if err != nil {
		return nil, fmt.Errorf("failed to generate session ID: %w", err)
	}

	now := time.Now()
	expiresAt := now.Add(duration)

	// Bind all three timestamps through sqlTimestamp, the single canonical UTC
	// "YYYY-MM-DD HH:MM:SS" layout this package writes (matching SQLite's
	// CURRENT_TIMESTAMP output, and identical on every other backend). Binding a
	// raw time.Time would store the local-zone time.Time.String() form, and
	// leaving CURRENT_TIMESTAMP in place would store a server-zone value on
	// PostgreSQL/MySQL; either compares wrongly against rows written by
	// SessionModel.
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		INSERT INTO user_sessions (user_id, token_hash, ip_address, user_agent, created_at, expires_at, last_used_at, source)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, userID, hashUserToken(sessionID), ipAddress, userAgent, sqlTimestamp(now), sqlTimestamp(expiresAt), sqlTimestamp(now), source)

	if err != nil {
		return nil, fmt.Errorf("failed to create session: %w", err)
	}

	id, err := result.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("failed to get session ID: %w", err)
	}

	return &UserSession{
		ID:         id,
		UserID:     userID,
		SessionID:  sessionID,
		IPAddress:  ipAddress,
		UserAgent:  userAgent,
		Source:     source,
		CreatedAt:  now,
		ExpiresAt:  expiresAt,
		LastUsedAt: now,
	}, nil
}

// GetSession retrieves a session by the raw bearer token from the cookie.
// SessionID in the returned struct holds the SHA-256 hash (not the raw token).
func (m *UserSessionModel) GetSession(rawToken string) (*UserSession, error) {
	var session UserSession

	// The three timestamp columns are scanned as raw driver values and resolved
	// with parseStoredTimestamp instead of being scanned straight into time.Time.
	// user_sessions has several writers, and a row an older build wrote holds the
	// local-zone time.Time.String() text, which database/sql cannot convert to a
	// time.Time - the whole lookup failed with a scan error instead of returning
	// the session.
	var storedCreatedAt interface{}
	var storedExpiresAt interface{}
	var storedLastUsedAt interface{}

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, user_id, token_hash, ip_address, user_agent, created_at, expires_at, last_used_at, source
		FROM user_sessions
		WHERE token_hash = ?
	`, hashUserToken(rawToken)).Scan(
		&session.ID,
		&session.UserID,
		&session.SessionID,
		&session.IPAddress,
		&session.UserAgent,
		&storedCreatedAt,
		&storedExpiresAt,
		&storedLastUsedAt,
		&session.Source,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("session not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get session: %w", err)
	}

	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		session.CreatedAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedExpiresAt); ok {
		session.ExpiresAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedLastUsedAt); ok {
		session.LastUsedAt = parsed
	}

	return &session, nil
}

// UpdateSessionLastUsed refreshes the last-used timestamp for a session.
// rawToken is the bearer token from the cookie.
func (m *UserSessionModel) UpdateSessionLastUsed(rawToken string) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE user_sessions
		SET last_used_at = ?
		WHERE token_hash = ?
	`, sqlTimestamp(time.Now()), hashUserToken(rawToken))

	if err != nil {
		return fmt.Errorf("failed to update session: %w", err)
	}

	return nil
}

// DeleteSession removes a session by its raw bearer token (logout).
func (m *UserSessionModel) DeleteSession(rawToken string) error {
	if err := database.DeleteUserSessionByTokenHash(context.Background(), m.getDB(), hashUserToken(rawToken)); err != nil {
		return fmt.Errorf("failed to delete session: %w", err)
	}

	return nil
}

// DeleteSessionByRowID removes a session by its integer row ID.
// Used by the session-revocation endpoint where the client supplies the row ID.
func (m *UserSessionModel) DeleteSessionByRowID(rowID int64) error {
	if err := database.WithTransaction(context.Background(), m.getDB(), func(tx *sql.Tx) error {
		return database.DeleteUserSession(context.Background(), tx, rowID)
	}); err != nil {
		return fmt.Errorf("failed to delete session: %w", err)
	}
	return nil
}

// GetRowIDByToken returns the integer row ID for the session whose
// token_hash matches hashUserToken(rawToken). Returns 0 if not found.
// The expiry test runs in Go, not in SQL. "expires_at > ?" is a raw
// lexicographic TEXT comparison, and this column can hold either the canonical
// UTC text this package writes or the local-zone time.Time.String() form an
// older build bound directly; comparing those two layouts against each other
// resolved a still-live session as expired, or an expired one as live.
// parseStoredTimestamp fails closed, so a value this project cannot interpret
// yields no row ID rather than a usable session.
func (m *UserSessionModel) GetRowIDByToken(rawToken string) (int64, error) {
	var rowID int64
	var storedExpiresAt interface{}
	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect,
		"SELECT id, expires_at FROM user_sessions WHERE token_hash = ?",
		hashUserToken(rawToken),
	).Scan(&rowID, &storedExpiresAt)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}

	if !isTimestampAfter(storedExpiresAt, time.Now().UTC()) {
		return 0, nil
	}

	return rowID, nil
}

// DeleteAllSessionsForUser deletes all sessions for a user (logout all)
func (m *UserSessionModel) DeleteAllSessionsForUser(userID int64) error {
	if err := database.DeleteUserSessionsByUserID(context.Background(), m.getDB(), userID); err != nil {
		return fmt.Errorf("failed to delete user sessions: %w", err)
	}

	return nil
}

// DeleteExpiredSessions deletes all expired sessions (cleanup)
// The expiry test runs in Go against a UTC cutoff rather than through SQLite's
// datetime(): user_sessions.expires_at has more than one producer, datetime()
// does not exist on PostgreSQL/MySQL, and a row stored in an unrecognised
// layout must never be deleted early.
func (m *UserSessionModel) DeleteExpiredSessions() error {
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutBulk)
	defer cancel()
	_, err := database.DeleteExpiredUserSessions(ctx, m.getDB(), time.Now().UTC())
	if err != nil {
		return fmt.Errorf("failed to delete expired sessions: %w", err)
	}

	return nil
}

// GetActiveSessions returns all active (non-expired) sessions for a user.
// SessionID in each returned UserSession is the stored token_hash (SHA-256),
// NOT the raw bearer token. Callers can use it for "is this my current
// session?" comparisons by hashing the current raw token.
func (m *UserSessionModel) GetActiveSessions(userID int64) ([]UserSession, error) {
	// Both the expiry filter and the recency ordering are done in Go rather than
	// in SQL. "expires_at > ?" and "ORDER BY last_used_at DESC" are raw
	// lexicographic TEXT operations, and these columns can hold either the
	// canonical UTC text this package writes or the local-zone
	// time.Time.String() form an older build bound directly - so an expired
	// session could be listed as active, a live one hidden, and the list ordered
	// by wall-clock text instead of by real instant. Rows whose expires_at is
	// NULL or unparseable fail closed and are omitted.
	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutComplexSelect, `
		SELECT id, user_id, token_hash, ip_address, user_agent, created_at, expires_at, last_used_at
		FROM user_sessions
		WHERE user_id = ?
	`, userID)

	if err != nil {
		return nil, fmt.Errorf("failed to query sessions: %w", err)
	}
	defer closeRows(rows)

	now := time.Now().UTC()

	var sessions []UserSession
	for rows.Next() {
		var session UserSession
		var storedIPAddress sql.NullString
		var storedUserAgent sql.NullString
		var storedCreatedAt interface{}
		var storedExpiresAt interface{}
		var storedLastUsedAt interface{}
		err := rows.Scan(
			&session.ID,
			&session.UserID,
			&session.SessionID,
			&storedIPAddress,
			&storedUserAgent,
			&storedCreatedAt,
			&storedExpiresAt,
			&storedLastUsedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan session: %w", err)
		}
		if storedIPAddress.Valid {
			session.IPAddress = storedIPAddress.String
		}
		if storedUserAgent.Valid {
			session.UserAgent = storedUserAgent.String
		}

		expiresAt, ok := parseStoredTimestamp(storedExpiresAt)
		if !ok || !now.Before(expiresAt) {
			continue
		}
		session.ExpiresAt = expiresAt

		if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
			session.CreatedAt = parsed
		}
		if parsed, ok := parseStoredTimestamp(storedLastUsedAt); ok {
			session.LastUsedAt = parsed
		}

		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read sessions: %w", err)
	}

	// Most recently used first, compared as absolute instants.
	sort.SliceStable(sessions, func(i, j int) bool {
		return sessions[i].LastUsedAt.After(sessions[j].LastUsedAt)
	})

	return sessions, nil
}

// UserEmailVerificationModel handles email verification operations
type UserEmailVerificationModel struct {
	Store  *database.Store
	testDB *sql.DB
}

// getDB returns the users.db handle this model was constructed with. The only
// table UserEmailVerificationModel touches (email_verifications) is
// declared in database.UsersSchema, so the injected handle is the correct
// database for every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global users handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *UserEmailVerificationModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

// CreateVerification creates a new email verification token.
func (m *UserEmailVerificationModel) CreateVerification(userID int64, email string) (*UserEmailVerification, error) {
	return m.CreateVerificationForPurpose(userID, email, "account")
}

// CreateVerificationForPurpose creates a hash-only token for a pending address.
func (m *UserEmailVerificationModel) CreateVerificationForPurpose(userID int64, email, purpose string) (*UserEmailVerification, error) {
	return m.CreateVerificationForOwner("user", userID, email, purpose)
}

// CreateVerificationForOwner creates a single-use verification token for an
// account or notification address owned by an admin or regular user.
func (m *UserEmailVerificationModel) CreateVerificationForOwner(userType string, userID int64, email, purpose string) (*UserEmailVerification, error) {
	if userType != "admin" && userType != "user" {
		return nil, fmt.Errorf("unsupported email verification owner")
	}
	if purpose != "account" && purpose != "notification" {
		return nil, fmt.Errorf("unsupported email verification purpose")
	}
	token, err := GenerateSecureToken(32)
	if err != nil {
		return nil, fmt.Errorf("failed to generate token: %w", err)
	}

	now := time.Now().UTC()
	expiresAt := now.Add(config.EmailVerificationTTL())
	tokenHash := HashAPIToken(token)
	var id int64
	if err := m.getDB().Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(context.Background(), `
			DELETE FROM email_verifications
			WHERE user_type = ? AND user_id = ? AND purpose = ?
			  AND verified_at IS NULL AND used_at IS NULL
		`, userType, userID, purpose); err != nil {
			return err
		}
		result, err := tx.ExecContext(context.Background(), `
			INSERT INTO email_verifications
				(token_hash, user_type, user_id, email, purpose, created_at, expires_at, token)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, tokenHash, userType, userID, email, purpose, dbtime.FormatSQLTimestamp(now), dbtime.FormatSQLTimestamp(expiresAt), tokenHash)
		if err != nil {
			return err
		}
		id, err = result.LastInsertId()
		return err
	}); err != nil {
		return nil, fmt.Errorf("failed to create verification: %w", err)
	}

	return &UserEmailVerification{
		ID:        id,
		UserType:  userType,
		UserID:    userID,
		Token:     token,
		Email:     email,
		Purpose:   purpose,
		CreatedAt: now,
		ExpiresAt: expiresAt,
	}, nil
}

// GetVerification retrieves a verification by token
func (m *UserEmailVerificationModel) GetVerification(token string) (*UserEmailVerification, error) {
	var verification UserEmailVerification
	// See UserModel.GetByID for why the timestamp columns are scanned as raw
	// driver values instead of straight into time.Time/sql.NullTime.
	var storedCreatedAt interface{}
	var storedExpiresAt interface{}
	var storedUsedAt interface{}

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, user_type, user_id, token_hash, email, purpose, created_at, expires_at, COALESCE(verified_at, used_at)
		FROM email_verifications
		WHERE token_hash = ? OR (token_hash IS NULL AND token = ?)
	`, HashAPIToken(token), HashAPIToken(token)).Scan(
		&verification.ID,
		&verification.UserType,
		&verification.UserID,
		&verification.Token,
		&verification.Email,
		&verification.Purpose,
		&storedCreatedAt,
		&storedExpiresAt,
		&storedUsedAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("verification not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get verification: %w", err)
	}

	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		verification.CreatedAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedExpiresAt); ok {
		verification.ExpiresAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedUsedAt); ok {
		verification.UsedAt = &parsed
	}

	return &verification, nil
}

// MarkVerificationUsed marks a verification as used
func (m *UserEmailVerificationModel) MarkVerificationUsed(token string) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE email_verifications
		SET verified_at = ?, used_at = ?
		WHERE token_hash = ? OR (token_hash IS NULL AND token = ?)
	`, sqlTimestamp(time.Now()), sqlTimestamp(time.Now()), HashAPIToken(token), HashAPIToken(token))

	if err != nil {
		return fmt.Errorf("failed to mark verification as used: %w", err)
	}

	return nil
}

// DeleteExpiredVerifications deletes expired and used verifications (cleanup)
// Used rows are removed by a plain SQL predicate; the expiry test runs in Go
// against a UTC cutoff so mixed layouts and SQLite-only datetime() are both out
// of the picture.
func (m *UserEmailVerificationModel) DeleteExpiredVerifications() error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutBulk, `
		DELETE FROM email_verifications
		WHERE verified_at IS NOT NULL OR used_at IS NOT NULL
	`)

	if err != nil {
		return fmt.Errorf("failed to delete expired verifications: %w", err)
	}

	if _, err := deleteRowsWithTimestampBefore(m.getDB(), "email_verifications", "id", "expires_at", time.Now().UTC(), false); err != nil {
		return fmt.Errorf("failed to delete expired verifications: %w", err)
	}

	return nil
}

// UserPasswordResetModel handles password reset operations
type UserPasswordResetModel struct {
	Store  *database.Store
	testDB *sql.DB
}

// getDB returns the users.db handle this model was constructed with. The only
// table UserPasswordResetModel touches (password_resets) is declared in
// database.UsersSchema, so the injected handle is the correct database for
// every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global users handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *UserPasswordResetModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

// CreateReset creates a new password reset token.
func (m *UserPasswordResetModel) CreateReset(userID int64) (*UserPasswordReset, error) {
	// Generate secure token
	token, err := GenerateSecureToken(32)
	if err != nil {
		return nil, fmt.Errorf("failed to generate token: %w", err)
	}

	// Expiry follows user.password_reset_ttl.
	createdAt := time.Now()
	expiresAt := createdAt.Add(config.PasswordResetTTL())

	tokenHash := HashAPIToken(token)

	// See CreateSession for why expires_at must be bound as SQLite's own
	// canonical text format rather than a raw time.Time.
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		INSERT INTO password_resets (user_id, token, created_at, expires_at)
		VALUES (?, ?, ?, ?)
	`, userID, tokenHash, sqlTimestamp(createdAt), sqlTimestamp(expiresAt))

	if err != nil {
		return nil, fmt.Errorf("failed to create reset: %w", err)
	}

	id, err := result.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("failed to get reset ID: %w", err)
	}

	return &UserPasswordReset{
		ID:        id,
		UserID:    userID,
		Token:     token,
		CreatedAt: time.Now(),
		ExpiresAt: expiresAt,
	}, nil
}

// GetReset retrieves a reset by token
func (m *UserPasswordResetModel) GetReset(token string) (*UserPasswordReset, error) {
	var reset UserPasswordReset

	// See UserModel.GetByID for why the timestamp columns are scanned as raw
	// driver values instead of straight into time.Time/sql.NullTime.
	var storedCreatedAt interface{}
	var storedExpiresAt interface{}
	var storedUsedAt interface{}

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, user_id, token, created_at, expires_at, used_at
		FROM password_resets
		WHERE token = ?
	`, HashAPIToken(token)).Scan(
		&reset.ID,
		&reset.UserID,
		&reset.Token,
		&storedCreatedAt,
		&storedExpiresAt,
		&storedUsedAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("reset not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get reset: %w", err)
	}

	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		reset.CreatedAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedExpiresAt); ok {
		reset.ExpiresAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedUsedAt); ok {
		reset.UsedAt = &parsed
	}

	return &reset, nil
}

// MarkResetUsed marks a reset as used
func (m *UserPasswordResetModel) MarkResetUsed(token string) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE password_resets
		SET used_at = ?
		WHERE token = ?
	`, sqlTimestamp(time.Now()), HashAPIToken(token))

	if err != nil {
		return fmt.Errorf("failed to mark reset as used: %w", err)
	}

	return nil
}

// DeleteExpiredResets deletes expired and used resets (cleanup)
// Used rows are removed by a plain SQL predicate; the expiry test runs in Go
// against a UTC cutoff so mixed layouts and SQLite-only datetime() are both out
// of the picture.
func (m *UserPasswordResetModel) DeleteExpiredResets() error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutBulk, `
		DELETE FROM password_resets
		WHERE used_at IS NOT NULL
	`)

	if err != nil {
		return fmt.Errorf("failed to delete expired resets: %w", err)
	}

	if _, err := deleteRowsWithTimestampBefore(m.getDB(), "password_resets", "id", "expires_at", time.Now().UTC(), false); err != nil {
		return fmt.Errorf("failed to delete expired resets: %w", err)
	}

	return nil
}

// UserActivityLogModel handles activity logging
type UserActivityLogModel struct {
	Store  *database.Store
	testDB *sql.DB
}

// getDB returns the users.db handle this model was constructed with. The only
// table UserActivityLogModel touches (user_activity_log) is declared in
// database.UsersSchema, so the injected handle is the correct database for
// every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global users handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *UserActivityLogModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

// LogActivity logs a user activity
// user_activity_log's text column is named "description" (see
// src/database/users_schema.go); there is no "details" column.
func (m *UserActivityLogModel) LogActivity(userID int64, activityType, ipAddress, userAgent, details string) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		INSERT INTO user_activity_log (user_id, activity_type, ip_address, user_agent, description, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, userID, activityType, ipAddress, userAgent, details, sqlTimestamp(time.Now()))

	if err != nil {
		return fmt.Errorf("failed to log activity: %w", err)
	}

	return nil
}

// GetActivities retrieves activities for a user with pagination
func (m *UserActivityLogModel) GetActivities(userID int64, offset, limit int) ([]UserActivityLog, error) {
	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutComplexSelect, `
		SELECT id, user_id, activity_type, ip_address, user_agent, description, created_at
		FROM user_activity_log
		WHERE user_id = ?
		ORDER BY created_at DESC
		LIMIT ? OFFSET ?
	`, userID, limit, offset)

	if err != nil {
		return nil, fmt.Errorf("failed to query activities: %w", err)
	}
	defer closeRows(rows)

	var activities []UserActivityLog
	for rows.Next() {
		var activity UserActivityLog
		var details sql.NullString

		// See UserModel.GetByID for why created_at is scanned as a raw driver
		// value; here one legacy row would have aborted the whole activity list.
		var storedCreatedAt interface{}

		err := rows.Scan(
			&activity.ID,
			&activity.UserID,
			&activity.ActivityType,
			&activity.IPAddress,
			&activity.UserAgent,
			&details,
			&storedCreatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan activity: %w", err)
		}

		if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
			activity.CreatedAt = parsed
		}

		if details.Valid {
			activity.Details = details.String
		}

		activities = append(activities, activity)
	}

	return activities, nil
}

// DeleteOldActivities deletes activities older than specified duration
// The retention cutoff is computed in Go and compared in Go: SQLite's
// datetime() modifiers do not exist on PostgreSQL/MySQL, and a row stored in an
// unrecognised layout must never be deleted early.
func (m *UserActivityLogModel) DeleteOldActivities(days int) error {
	cutoff := time.Now().UTC().AddDate(0, 0, -days)

	_, err := deleteRowsWithTimestampBefore(m.getDB(), "user_activity_log", "id", "created_at", cutoff, false)
	if err != nil {
		return fmt.Errorf("failed to delete old activities: %w", err)
	}

	return nil
}

// UserInvite represents a user registration invite per AI.md requirements
type UserInvite struct {
	ID        int64      `json:"id"`
	Token     string     `json:"-"`
	Kind      string     `json:"kind"`
	Username  string     `json:"username"`
	Email     string     `json:"email"`
	Role      string     `json:"role"`
	CreatedBy int64      `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	MaxUses   int        `json:"max_uses"`
	UseCount  int        `json:"use_count"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

// CompleteInvite atomically consumes a one-use invitation and creates its
// account. The returned verification token is populated only when verification
// is required; callers deliver it after the transaction commits.
func (m *UserInviteModel) CompleteInvite(token, email, password string, requireVerification bool) (*User, *UserEmailVerification, error) {
	token = strings.TrimSpace(token)
	email = utils.NormalizeEmail(email)
	if token == "" {
		return nil, nil, fmt.Errorf("invalid invite")
	}
	if err := utils.ValidateEmailWithBlocklist(email); err != nil {
		return nil, nil, err
	}
	if err := ValidatePassword(password); err != nil {
		return nil, nil, err
	}
	if err := m.ensureInviteSchema(); err != nil {
		return nil, nil, err
	}
	invite, err := m.GetByToken(token)
	if err != nil || invite == nil || invite.Username == "" || invite.ExpiresAt.IsZero() || !time.Now().Before(invite.ExpiresAt) || invite.UsedAt != nil || invite.RevokedAt != nil || invite.UseCount >= invite.MaxUses {
		return nil, nil, fmt.Errorf("invalid invite")
	}
	username := utils.NormalizeUsername(invite.Username)
	if err := utils.ValidateUsername(username); err != nil {
		return nil, nil, err
	}
	passwordHash, err := HashPassword(password)
	if err != nil {
		return nil, nil, fmt.Errorf("hash account password: %w", err)
	}
	role, err := NormalizeRoleName(invite.Role)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid invited role: %w", err)
	}
	roleID, err := (&RoleModel{Store: m.getDB()}).IDByName(role)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve invited role: %w", err)
	}
	var verification *UserEmailVerification
	if requireVerification {
		rawToken, tokenErr := GenerateSecureToken(32)
		if tokenErr != nil {
			return nil, nil, fmt.Errorf("generate email verification token: %w", tokenErr)
		}
		now := time.Now().UTC()
		verification = &UserEmailVerification{UserType: "user", Token: rawToken, Email: email, Purpose: "account", CreatedAt: now, ExpiresAt: now.Add(config.EmailVerificationTTL())}
	}

	var userID int64
	now := time.Now().UTC()
	err = database.WithTransaction(context.Background(), m.getDB(), func(tx *sql.Tx) error {
		var storedExpiry interface{}
		var usedAt sql.NullString
		var revokedAt sql.NullString
		var uses, maxUses int
		if err := tx.QueryRow(`SELECT expires_at, used_at, use_count, max_uses, revoked_at FROM invites WHERE kind = 'user' AND code_hash = ?`, HashAPIToken(token)).Scan(&storedExpiry, &usedAt, &uses, &maxUses, &revokedAt); err != nil {
			if err == sql.ErrNoRows {
				return fmt.Errorf("invalid invite")
			}
			return fmt.Errorf("load invite for completion: %w", err)
		}
		expires, ok := parseStoredTimestamp(storedExpiry)
		if !ok || !now.Before(expires) || usedAt.Valid || revokedAt.Valid || maxUses <= 0 || uses >= maxUses {
			return fmt.Errorf("invalid invite")
		}
		result, err := tx.Exec(`INSERT INTO users (username, email, password_hash, password_changed_at, account_status, role, role_id, email_verified, is_active, is_banned, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, 0, ?, ?)`,
			username, email, passwordHash, dbtime.FormatSQLTimestamp(now), map[bool]string{true: "pending_verification", false: "active"}[requireVerification], role, roleID, !requireVerification, dbtime.FormatSQLTimestamp(now), dbtime.FormatSQLTimestamp(now))
		if err != nil {
			return fmt.Errorf("create invited account: %w", err)
		}
		userID, err = result.LastInsertId()
		if err != nil {
			return fmt.Errorf("get invited account id: %w", err)
		}
		if err := RecordPasswordHistory(tx, "user", userID, passwordHash, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO user_preferences (user_id, theme, temperature_unit, pressure_unit, wind_speed_unit, precipitation_unit, notifications_enabled, email_notifications, created_at, updated_at) VALUES (?, 'auto', 'celsius', 'hPa', 'kmh', 'mm', 1, 1, ?, ?)`, userID, dbtime.FormatSQLTimestamp(now), dbtime.FormatSQLTimestamp(now)); err != nil {
			return fmt.Errorf("create invited account preferences: %w", err)
		}
		updated, err := tx.Exec(`UPDATE invites SET used_by = ?, used_at = ?, use_count = use_count + 1, status = CASE WHEN max_uses > 0 AND use_count + 1 >= max_uses THEN 'used' ELSE status END WHERE kind = 'user' AND code_hash = ? AND used_at IS NULL AND revoked_at IS NULL AND use_count < max_uses`, userID, dbtime.FormatSQLTimestamp(now), HashAPIToken(token))
		if err != nil {
			return fmt.Errorf("consume invite: %w", err)
		}
		rows, err := updated.RowsAffected()
		if err != nil || rows != 1 {
			return fmt.Errorf("invalid invite")
		}
		if verification != nil {
			verification.UserID = userID
			verification.ID = 0
			_, err = tx.Exec(`INSERT INTO email_verifications (token_hash, user_type, user_id, email, purpose, created_at, expires_at, token) VALUES (?, 'user', ?, ?, 'account', ?, ?, ?)`, HashAPIToken(verification.Token), userID, email, dbtime.FormatSQLTimestamp(verification.CreatedAt), dbtime.FormatSQLTimestamp(verification.ExpiresAt), HashAPIToken(verification.Token))
			if err != nil {
				return fmt.Errorf("create email verification: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	user, err := (&UserModel{Store: m.getDB()}).GetByID(userID)
	if err != nil {
		return nil, nil, fmt.Errorf("load invited account: %w", err)
	}
	return user, verification, nil
}

// UserInviteModel handles user invite operations per AI.md requirements
type UserInviteModel struct {
	Store  *database.Store
	testDB *sql.DB
}

// getDB returns the users.db handle this model was constructed with. The
// shared invites table is created by database.UsersSchema, so the injected handle is the correct database for
// every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global users handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *UserInviteModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

func (m *UserInviteModel) ensureInviteSchema() error {
	store := m.getDB()
	return database.WithTransaction(context.Background(), store, func(tx *sql.Tx) error {
		hasUsername, err := database.ColumnExistsTx(tx, store, "user_invites", "username")
		if err != nil {
			return fmt.Errorf("failed to inspect user_invites.username schema: %w", err)
		}
		hasRole, err := database.ColumnExistsTx(tx, store, "user_invites", "role")
		if err != nil {
			return fmt.Errorf("failed to inspect user_invites.role schema: %w", err)
		}
		if !hasUsername {
			if _, err := tx.Exec(`ALTER TABLE user_invites ADD COLUMN username TEXT`); err != nil {
				return fmt.Errorf("failed to add user_invites.username: %w", err)
			}
		}
		if !hasRole {
			if _, err := tx.Exec(`ALTER TABLE user_invites ADD COLUMN role TEXT NOT NULL DEFAULT 'user'`); err != nil {
				return fmt.Errorf("failed to add user_invites.role: %w", err)
			}
		}
		hasRevokedAt, err := database.ColumnExistsTx(tx, store, "user_invites", "revoked_at")
		if err != nil {
			return fmt.Errorf("failed to inspect user_invites.revoked_at schema: %w", err)
		}
		if !hasRevokedAt {
			if _, err := tx.Exec(`ALTER TABLE user_invites ADD COLUMN revoked_at DATETIME`); err != nil {
				return fmt.Errorf("failed to add user_invites.revoked_at: %w", err)
			}
		}
		return nil
	})
}

// CreateInvite creates a new user invite
func (m *UserInviteModel) CreateInvite(username, email, role string, expiresInDays int) (*UserInvite, error) {
	if expiresInDays <= 0 {
		return nil, fmt.Errorf("invite expiration must be greater than zero")
	}
	return m.CreateInviteUntil(username, role, time.Now().UTC().Add(time.Duration(expiresInDays)*24*time.Hour))
}

// CreateInviteUntil creates a username-bound, single-use invite expiring at
// the supplied absolute time. The legacy email argument is intentionally not
// stored or used; the invitee supplies their own account email at acceptance.
func (m *UserInviteModel) CreateInviteUntil(username, role string, expiresAt time.Time) (*UserInvite, error) {
	return m.createInviteUntil(username, role, expiresAt, 0)
}

// CreateAdminInviteUntil creates an administrator-owned, username-bound,
// single-use invite in the shared invite history table.
func (m *UserInviteModel) CreateAdminInviteUntil(username, role string, expiresAt time.Time, adminID int64) (*UserInvite, error) {
	if adminID <= 0 {
		return nil, fmt.Errorf("invalid invite creator")
	}
	return m.createInviteUntil(username, role, expiresAt, adminID)
}

func (m *UserInviteModel) createInviteUntil(username, role string, expiresAt time.Time, adminID int64) (*UserInvite, error) {
	if err := m.ensureInviteSchema(); err != nil {
		return nil, err
	}

	// Generate random token
	token, err := GenerateSecureToken(32)
	if err != nil {
		return nil, fmt.Errorf("failed to generate token: %w", err)
	}

	username = utils.NormalizeUsername(username)
	if err := utils.ValidateUsername(username); err != nil {
		return nil, err
	}
	if !expiresAt.After(time.Now()) {
		return nil, fmt.Errorf("invite expiration must be in the future")
	}

	if role == "" {
		role = "user"
	}
	role, err = NormalizeRoleName(role)
	if err != nil {
		return nil, fmt.Errorf("invalid invite role: %w", err)
	}
	if _, err := (&RoleModel{Store: m.getDB()}).IDByName(role); err != nil {
		return nil, fmt.Errorf("unknown invite role: %w", err)
	}

	expiresAt = expiresAt.UTC()

	tokenHash := HashAPIToken(token)

	// See UserSessionModel.CreateSession for why expires_at must be bound
	// as SQLite's own canonical text format rather than a raw time.Time.
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		INSERT INTO invites (kind, code_hash, username, role, max_uses, use_count, status, expires_at, created_by, created_at)
		VALUES ('user', ?, ?, ?, 1, 0, 'active', ?, NULLIF(?, 0), ?)
	`, tokenHash, username, role, sqlTimestamp(expiresAt), adminID, sqlTimestamp(time.Now().UTC()))

	if err != nil {
		return nil, fmt.Errorf("failed to create invite: %w", err)
	}

	id, err := result.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("failed to get invite id: %w", err)
	}

	return &UserInvite{
		ID:        id,
		Token:     token,
		Kind:      "user",
		Username:  username,
		Email:     "",
		Role:      role,
		CreatedBy: adminID,
		CreatedAt: time.Now(),
		ExpiresAt: expiresAt,
		MaxUses:   1,
		UseCount:  0,
	}, nil
}

// GetByToken retrieves invite by token
func (m *UserInviteModel) GetByToken(token string) (*UserInvite, error) {
	if err := m.ensureInviteSchema(); err != nil {
		return nil, err
	}

	var invite UserInvite
	var createdBy sql.NullInt64

	// See UserModel.GetByID for why the timestamp columns are scanned as raw
	// driver values instead of straight into time.Time/sql.NullTime.
	var storedCreatedAt interface{}
	var storedExpiresAt interface{}
	var storedUsedAt interface{}
	var storedRevokedAt interface{}

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, code_hash, COALESCE(username, ''), '', COALESCE(role, 'user'), COALESCE(created_by, 0), created_at, expires_at, max_uses, use_count, used_at, revoked_at
		FROM invites
		WHERE kind = 'user' AND code_hash = ?
	`, HashAPIToken(token)).Scan(
		&invite.ID,
		&invite.Token,
		&invite.Username,
		&invite.Email,
		&invite.Role,
		&createdBy,
		&storedCreatedAt,
		&storedExpiresAt,
		&invite.MaxUses,
		&invite.UseCount,
		&storedUsedAt,
		&storedRevokedAt,
	)

	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get invite: %w", err)
	}
	invite.Kind = "user"

	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		invite.CreatedAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedExpiresAt); ok {
		invite.ExpiresAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedUsedAt); ok {
		invite.UsedAt = &parsed
	}
	if parsed, ok := parseStoredTimestamp(storedRevokedAt); ok {
		invite.RevokedAt = &parsed
	}
	if createdBy.Valid {
		invite.CreatedBy = createdBy.Int64
	}

	return &invite, nil
}

// GetByID retrieves invite by numeric identifier.
func (m *UserInviteModel) GetByID(id int64) (*UserInvite, error) {
	if err := m.ensureInviteSchema(); err != nil {
		return nil, err
	}

	var invite UserInvite
	var createdBy sql.NullInt64

	// See UserModel.GetByID for why the timestamp columns are scanned as raw
	// driver values instead of straight into time.Time/sql.NullTime.
	var storedCreatedAt interface{}
	var storedExpiresAt interface{}
	var storedUsedAt interface{}
	var storedRevokedAt interface{}

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, code_hash, COALESCE(username, ''), '', COALESCE(role, 'user'), COALESCE(created_by, 0), created_at, expires_at, max_uses, use_count, used_at, revoked_at
		FROM invites
		WHERE id = ? AND kind = 'user'
	`, id).Scan(
		&invite.ID,
		&invite.Token,
		&invite.Username,
		&invite.Email,
		&invite.Role,
		&createdBy,
		&storedCreatedAt,
		&storedExpiresAt,
		&invite.MaxUses,
		&invite.UseCount,
		&storedUsedAt,
		&storedRevokedAt,
	)

	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get invite: %w", err)
	}
	invite.Kind = "user"

	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		invite.CreatedAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedExpiresAt); ok {
		invite.ExpiresAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedUsedAt); ok {
		invite.UsedAt = &parsed
	}
	if parsed, ok := parseStoredTimestamp(storedRevokedAt); ok {
		invite.RevokedAt = &parsed
	}
	if createdBy.Valid {
		invite.CreatedBy = createdBy.Int64
	}

	return &invite, nil
}

// VerifyInvite checks whether an invite token is still usable.
func (m *UserInviteModel) VerifyInvite(token string) (*UserInvite, error) {
	invite, err := m.GetByToken(token)
	if err != nil {
		return nil, err
	}
	if invite == nil {
		return nil, fmt.Errorf("invalid invite token")
	}
	if time.Now().After(invite.ExpiresAt) {
		return nil, fmt.Errorf("invite token has expired")
	}
	if invite.RevokedAt != nil {
		return nil, fmt.Errorf("invalid invite token")
	}
	if invite.UsedAt != nil {
		return nil, fmt.Errorf("invite token has already been used")
	}
	if invite.MaxUses != 1 || invite.UseCount >= 1 {
		return nil, fmt.Errorf("invite token has already been used")
	}

	return invite, nil
}

// MarkUsed marks invite as used.
func (m *UserInviteModel) MarkUsed(token string, usedBy int64) error {
	if err := m.ensureInviteSchema(); err != nil {
		return err
	}

	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE invites
		SET used_by = ?, used_at = ?, use_count = use_count + 1, status = 'used'
		WHERE kind = 'user' AND code_hash = ? AND used_at IS NULL AND revoked_at IS NULL AND use_count < 1 AND max_uses = 1
	`, usedBy, sqlTimestamp(time.Now()), HashAPIToken(token))

	if err != nil {
		return fmt.Errorf("failed to mark invite used: %w", err)
	}
	if rows, err := result.RowsAffected(); err != nil || rows != 1 {
		return fmt.Errorf("invite is no longer available")
	}

	return nil
}

// DeleteExpiredInvites marks expired rows while retaining invite history.
func (m *UserInviteModel) DeleteExpiredInvites() error {
	if err := m.ensureInviteSchema(); err != nil {
		return err
	}
	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect,
		`SELECT id, expires_at FROM invites WHERE kind = 'user' AND status = 'active'`)
	if err != nil {
		return fmt.Errorf("failed to query invite expirations: %w", err)
	}
	var expiredIDs []int64
	now := time.Now().UTC()
	for rows.Next() {
		var id int64
		var storedExpiry interface{}
		if err := rows.Scan(&id, &storedExpiry); err != nil {
			closeRows(rows)
			return fmt.Errorf("failed to scan invite expiry: %w", err)
		}
		if expiresAt, ok := parseStoredTimestamp(storedExpiry); ok && !expiresAt.After(now) {
			expiredIDs = append(expiredIDs, id)
		}
	}
	if err := rows.Err(); err != nil {
		closeRows(rows)
		return fmt.Errorf("failed to read invite expirations: %w", err)
	}
	closeRows(rows)
	for _, id := range expiredIDs {
		if _, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite,
			`UPDATE invites SET status = 'expired' WHERE id = ? AND kind = 'user' AND status = 'active'`, id); err != nil {
			return fmt.Errorf("failed to mark invite expired: %w", err)
		}
	}
	return nil
}

// ListInvites returns all invites ordered by creation time.
func (m *UserInviteModel) ListInvites() ([]UserInvite, error) {
	if err := m.ensureInviteSchema(); err != nil {
		return nil, err
	}
	if err := m.DeleteExpiredInvites(); err != nil {
		return nil, err
	}

	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutComplexSelect, `
		SELECT id, COALESCE(username, ''), '', COALESCE(role, 'user'), COALESCE(created_by, 0), created_at, expires_at, max_uses, use_count, used_at, revoked_at
		FROM invites WHERE kind = 'user'
		ORDER BY created_at DESC
	`)

	if err != nil {
		return nil, fmt.Errorf("failed to query invites: %w", err)
	}
	defer closeRows(rows)

	var invites []UserInvite
	for rows.Next() {
		var invite UserInvite
		var createdBy sql.NullInt64

		// The timestamp columns are scanned as raw driver values and resolved with
		// parseStoredTimestamp. Rows an older build wrote hold the local-zone
		// time.Time.String() text, which database/sql cannot convert to a time.Time,
		// so a single legacy row failed the whole listing with a scan error.
		var storedCreatedAt interface{}
		var storedExpiresAt interface{}
		var storedUsedAt interface{}
		var storedRevokedAt interface{}

		err := rows.Scan(
			&invite.ID,
			&invite.Username,
			&invite.Email,
			&invite.Role,
			&createdBy,
			&storedCreatedAt,
			&storedExpiresAt,
			&invite.MaxUses,
			&invite.UseCount,
			&storedUsedAt,
			&storedRevokedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan invite: %w", err)
		}
		invite.Kind = "user"

		if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
			invite.CreatedAt = parsed
		}
		if parsed, ok := parseStoredTimestamp(storedExpiresAt); ok {
			invite.ExpiresAt = parsed
		}
		if parsed, ok := parseStoredTimestamp(storedUsedAt); ok {
			invite.UsedAt = &parsed
		}
		if parsed, ok := parseStoredTimestamp(storedRevokedAt); ok {
			invite.RevokedAt = &parsed
		}
		if createdBy.Valid {
			invite.CreatedBy = createdBy.Int64
		}

		invites = append(invites, invite)
	}

	return invites, nil
}

// GetPendingInvites returns all pending (unused, non-expired) invites.
func (m *UserInviteModel) GetPendingInvites() ([]UserInvite, error) {
	invites, err := m.ListInvites()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	pending := make([]UserInvite, 0, len(invites))
	for _, invite := range invites {
		if invite.UsedAt == nil && invite.RevokedAt == nil && invite.ExpiresAt.After(now) && (invite.MaxUses == 0 || invite.UseCount < invite.MaxUses) {
			pending = append(pending, invite)
		}
	}

	return pending, nil
}

// RevokeInvite disables an invite while preserving its audit row.
func (m *UserInviteModel) RevokeInvite(id int64) error {
	if err := m.ensureInviteSchema(); err != nil {
		return err
	}

	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `UPDATE invites SET revoked_at = ?, status = 'revoked' WHERE id = ? AND kind = 'user' AND revoked_at IS NULL AND used_at IS NULL`, sqlTimestamp(time.Now().UTC()), id)
	if err != nil {
		return fmt.Errorf("failed to revoke invite: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to count revoked invites: %w", err)
	}
	if rows == 0 {
		return sql.ErrNoRows
	}
	return nil
}
