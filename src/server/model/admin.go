// Package models provides data models per TEMPLATE.md PART 22
package model

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/secret"
	"golang.org/x/crypto/argon2"
)

// Argon2id parameters per TEMPLATE.md PART 0
// CRITICAL: NEVER use bcrypt - MUST use Argon2id with these exact parameters
const (
	argon2Time = 3
	// 64 MB
	argon2Memory  = 64 * 1024
	argon2Threads = 4
	argon2KeyLen  = 32
	saltLength    = 16
)

// Admin represents a server administrator (stored in server.db)
// Per TEMPLATE.md PART 22: Admins MUST be in server.db, NOT users.db
// AI.md PART 11: API tokens stored as SHA-256 hash, never plaintext
type Admin struct {
	ID                        int64      `json:"id"`
	Username                  string     `json:"username"`
	Email                     string     `json:"email"`
	EmailVerified             bool       `json:"email_verified"`
	NotificationEmail         string     `json:"notification_email,omitempty"`
	NotificationEmailVerified bool       `json:"notification_email_verified"`
	PasswordHash              string     `json:"-"`
	APITokenPrefix            string     `json:"api_token_prefix,omitempty"`
	IsSuperAdmin              bool       `json:"is_super_admin"`
	IsActive                  bool       `json:"is_active"`
	CreatedAt                 time.Time  `json:"created_at"`
	UpdatedAt                 time.Time  `json:"updated_at"`
	LastLoginAt               *time.Time `json:"last_login_at,omitempty"`
	PersonalPGPPublicKey      string     `json:"personal_pgp_public_key,omitempty"`
	APITokenID                int64      `json:"-"`
	APITokenLastUsedAt        *time.Time `json:"-"`
}

// AdminSession represents an active admin session
// Per TEMPLATE.md PART 22: Secure session management required
type AdminSession struct {
	ID         string    `json:"id"`
	AdminID    int64     `json:"admin_id"`
	SessionID  string    `json:"-"`
	IPAddress  string    `json:"ip_address"`
	UserAgent  string    `json:"user_agent"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	LastUsedAt time.Time `json:"last_used_at"`
	Source     string    `json:"source"`
}

// GenerateAdminSessionToken creates a high-entropy admin cookie token with
// the required adm: prefix.
func GenerateAdminSessionToken() (string, error) {
	rawToken, err := GenerateSessionID()
	if err != nil {
		return "", err
	}
	return "adm:" + rawToken, nil
}

// HashAdminSessionToken returns the SHA-256 digest stored for an admin session.
func HashAdminSessionToken(rawToken string) string {
	return HashToken(rawToken)
}

// AdminPreferences stores admin-specific settings
type AdminPreferences struct {
	ID      int64 `json:"id"`
	AdminID int64 `json:"admin_id"`
	// light, dark, auto
	Theme                string    `json:"theme"`
	Language             string    `json:"language"`
	Timezone             string    `json:"timezone"`
	NotificationsEnabled bool      `json:"notifications_enabled"`
	EmailNotifications   bool      `json:"email_notifications"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// AdminNotification represents a WebUI notification for an admin
type AdminNotification struct {
	ID      int64 `json:"id"`
	AdminID int64 `json:"admin_id"`
	// success, info, warning, error, security
	Type      string    `json:"type"`
	Title     string    `json:"title"`
	Message   string    `json:"message"`
	Link      string    `json:"link,omitempty"`
	Read      bool      `json:"read"`
	CreatedAt time.Time `json:"created_at"`
}

// AdminInvite represents an admin invitation
// TEMPLATE.md PART 22: 15-minute invite tokens REQUIRED
type AdminInvite struct {
	ID           int64     `json:"id"`
	Token        string    `json:"token"`
	InvitedEmail string    `json:"invited_email"`
	InvitedBy    int64     `json:"invited_by"`
	CreatedAt    time.Time `json:"created_at"`
	// MUST be 15 minutes from creation
	ExpiresAt time.Time  `json:"expires_at"`
	UsedBy    *int64     `json:"used_by,omitempty"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
}

// HashPassword hashes a password using Argon2id per TEMPLATE.md PART 0
// CRITICAL: NEVER use bcrypt - MUST use Argon2id with exact parameters
// Returns hash in PHC string format: $argon2id$v=19$m=65536,t=3,p=4$salt$hash
func HashPassword(password string) (string, error) {
	// Generate cryptographically secure random salt
	salt := make([]byte, saltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("failed to generate salt: %w", err)
	}

	// Generate Argon2id hash with TEMPLATE.md PART 0 parameters
	hash := argon2.IDKey([]byte(password), salt, argon2Time, argon2Memory, argon2Threads, argon2KeyLen)

	// Encode to PHC format for storage
	b64Salt := base64.RawStdEncoding.EncodeToString(salt)
	b64Hash := base64.RawStdEncoding.EncodeToString(hash)

	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argon2Memory, argon2Time, argon2Threads, b64Salt, b64Hash), nil
}

// VerifyPassword verifies a password against an Argon2id hash
// Uses constant-time comparison to prevent timing attacks
func VerifyPassword(password, hash string) (bool, error) {
	// Parse PHC format: $argon2id$v=19$m=65536,t=3,p=4$salt$hash
	parts := strings.Split(hash, "$")
	if len(parts) != 6 {
		return false, fmt.Errorf("invalid hash format: expected 6 parts, got %d", len(parts))
	}

	if parts[1] != "argon2id" {
		return false, fmt.Errorf("unsupported algorithm: %s (TEMPLATE.md requires argon2id)", parts[1])
	}

	// Parse parameters: m=memory,t=time,p=threads
	var memory, time uint32
	var threads uint8
	_, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &time, &threads)
	if err != nil {
		return false, fmt.Errorf("failed to parse parameters: %w", err)
	}

	// Decode base64 salt
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, fmt.Errorf("failed to decode salt: %w", err)
	}

	// Decode base64 hash
	expectedHash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, fmt.Errorf("failed to decode hash: %w", err)
	}

	// Generate hash from provided password with same parameters
	providedHash := argon2.IDKey([]byte(password), salt, time, memory, threads, uint32(len(expectedHash)))

	// Constant-time comparison to prevent timing attacks
	if subtle.ConstantTimeCompare(providedHash, expectedHash) == 1 {
		return true, nil
	}

	return false, nil
}

// GenerateSecureToken generates a cryptographically secure random token
func GenerateSecureToken(length int) (string, error) {
	bytes := make([]byte, length)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("failed to generate random token: %w", err)
	}
	return base64.URLEncoding.EncodeToString(bytes), nil
}

// GenerateAPIToken generates a new admin API token with adm_ prefix
// AI.md PART 11: Format is adm_{32_alphanumeric}
func GenerateAPIToken() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return "adm_" + hex.EncodeToString(bytes), nil
}

// HashAPIToken creates SHA-256 hash of API token per AI.md PART 11
func HashAPIToken(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

// GetAPITokenPrefix returns first 8 chars for display per AI.md PART 11
func GetAPITokenPrefix(token string) string {
	if len(token) < 8 {
		return token
	}
	return token[:8]
}

// GenerateInviteToken generates a new invite token
func GenerateInviteToken() (string, error) {
	return GenerateSecureToken(32)
}

// IsExpired checks if an invite has expired (15-minute window per TEMPLATE.md PART 22)
func (i *AdminInvite) IsExpired() bool {
	return time.Now().After(i.ExpiresAt)
}

// IsUsed checks if an invite has been used
func (i *AdminInvite) IsUsed() bool {
	return i.UsedAt != nil
}

// SessionExpired checks if a session has expired
func (s *AdminSession) SessionExpired() bool {
	return time.Now().After(s.ExpiresAt)
}

// AdminModel handles admin database operations
type AdminModel struct {
	Store  *database.Store
	testDB *sql.DB
}

// getDB returns the users.db handle this model was constructed with. Every
// table AdminModel touches (admins,
// admin_preferences) is declared in database.UsersSchema, so the
// injected handle is the correct database for every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global server handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *AdminModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

// GetAll returns all admins (with privacy: no passwords, minimal info)
// TEMPLATE.md PART 22: Admin privacy - can't see other admin details
func (m *AdminModel) GetAll() ([]Admin, error) {
	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, username, email, is_super_admin, is_active, created_at, updated_at, last_login_at
		FROM admins
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to query admins: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var admins []Admin
	for rows.Next() {
		var admin Admin
		// The three timestamp columns are scanned as raw driver values and
		// resolved with parseStoredTimestamp instead of being scanned into
		// time.Time/sql.NullTime directly. A row written by an older build holds
		// the local-zone time.Time.String() text, which database/sql cannot
		// convert to a time.Time - the whole listing failed with a scan error.
		var storedCreatedAt interface{}
		var storedUpdatedAt interface{}
		var storedLastLoginAt interface{}

		err := rows.Scan(
			&admin.ID,
			&admin.Username,
			&admin.Email,
			&admin.IsSuperAdmin,
			&admin.IsActive,
			&storedCreatedAt,
			&storedUpdatedAt,
			&storedLastLoginAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan admin: %w", err)
		}

		if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
			admin.CreatedAt = parsed
		}

		if parsed, ok := parseStoredTimestamp(storedUpdatedAt); ok {
			admin.UpdatedAt = parsed
		}

		if parsed, ok := parseStoredTimestamp(storedLastLoginAt); ok {
			admin.LastLoginAt = &parsed
		}

		admins = append(admins, admin)
	}

	return admins, nil
}

// GetByID returns a single admin by ID
func (m *AdminModel) GetByID(id int64) (*Admin, error) {
	var admin Admin
	var apiTokenPrefix sql.NullString
	// See AdminModel.GetAll for why the timestamps are scanned as raw driver
	// values and parsed in Go.
	var storedCreatedAt interface{}
	var storedUpdatedAt interface{}
	var storedLastLoginAt interface{}

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, username, email, email_verified, COALESCE(notification_email, ''), notification_email_verified, password_hash, (SELECT token_prefix FROM tokens WHERE owner_type = 'admin' AND owner_id = admins.id AND name = 'default'), is_super_admin, is_active, created_at, updated_at, last_login_at, COALESCE(personal_pgp_public_key, '')
		FROM admins
		WHERE id = ?
	`, id).Scan(
		&admin.ID,
		&admin.Username,
		&admin.Email,
		&admin.EmailVerified,
		&admin.NotificationEmail,
		&admin.NotificationEmailVerified,
		&admin.PasswordHash,
		&apiTokenPrefix,
		&admin.IsSuperAdmin,
		&admin.IsActive,
		&storedCreatedAt,
		&storedUpdatedAt,
		&storedLastLoginAt,
		&admin.PersonalPGPPublicKey,
	)

	if err != nil {
		return nil, fmt.Errorf("failed to get admin: %w", err)
	}

	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		admin.CreatedAt = parsed
	}

	if parsed, ok := parseStoredTimestamp(storedUpdatedAt); ok {
		admin.UpdatedAt = parsed
	}

	if parsed, ok := parseStoredTimestamp(storedLastLoginAt); ok {
		admin.LastLoginAt = &parsed
	}

	if apiTokenPrefix.Valid {
		admin.APITokenPrefix = apiTokenPrefix.String
	}

	return &admin, nil
}

// GetByEmail returns a single admin by email
func (m *AdminModel) GetByEmail(email string) (*Admin, error) {
	var admin Admin
	var apiTokenPrefix sql.NullString
	// See AdminModel.GetAll for why the timestamps are scanned as raw driver
	// values and parsed in Go.
	var storedCreatedAt interface{}
	var storedUpdatedAt interface{}
	var storedLastLoginAt interface{}

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, username, email, password_hash, (SELECT token_prefix FROM tokens WHERE owner_type = 'admin' AND owner_id = admins.id AND name = 'default'), is_super_admin, is_active, created_at, updated_at, last_login_at
		FROM admins
		WHERE email = ?
	`, email).Scan(
		&admin.ID,
		&admin.Username,
		&admin.Email,
		&admin.PasswordHash,
		&apiTokenPrefix,
		&admin.IsSuperAdmin,
		&admin.IsActive,
		&storedCreatedAt,
		&storedUpdatedAt,
		&storedLastLoginAt,
	)

	if err != nil {
		return nil, fmt.Errorf("failed to get admin by email: %w", err)
	}

	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		admin.CreatedAt = parsed
	}

	if parsed, ok := parseStoredTimestamp(storedUpdatedAt); ok {
		admin.UpdatedAt = parsed
	}

	if parsed, ok := parseStoredTimestamp(storedLastLoginAt); ok {
		admin.LastLoginAt = &parsed
	}

	if apiTokenPrefix.Valid {
		admin.APITokenPrefix = apiTokenPrefix.String
	}

	return &admin, nil
}

// GetByAPIToken retrieves an admin by API token using SHA-256 hash lookup
// AI.md PART 11: Query by hash, never store or query plaintext
func (m *AdminModel) GetByAPIToken(token string) (*Admin, error) {
	// Hash the provided token to look up
	tokenHash := HashAPIToken(token)

	var admin Admin
	var apiTokenPrefix sql.NullString
	// See AdminModel.GetAll for why the timestamps are scanned as raw driver
	// values and parsed in Go.
	var storedCreatedAt interface{}
	var storedUpdatedAt interface{}
	var storedLastLoginAt interface{}
	var storedTokenLastUsedAt interface{}

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT admins.id, admins.username, admins.email, admins.password_hash, tokens.token_prefix, tokens.id, tokens.last_used_at, admins.is_super_admin, admins.is_active,
		       admins.created_at, admins.updated_at, admins.last_login_at
		FROM tokens
		INNER JOIN admins ON admins.id = tokens.owner_id
		WHERE tokens.owner_type = 'admin' AND tokens.token_hash = ? AND admins.is_active = 1
		  AND (tokens.expires_at IS NULL OR tokens.expires_at > ?)
	`, tokenHash, sqlTimestamp(time.Now())).Scan(
		&admin.ID,
		&admin.Username,
		&admin.Email,
		&admin.PasswordHash,
		&apiTokenPrefix,
		&admin.APITokenID,
		&storedTokenLastUsedAt,
		&admin.IsSuperAdmin,
		&admin.IsActive,
		&storedCreatedAt,
		&storedUpdatedAt,
		&storedLastLoginAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("admin not found or inactive")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get admin by API token: %w", err)
	}

	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		admin.CreatedAt = parsed
	}

	if parsed, ok := parseStoredTimestamp(storedUpdatedAt); ok {
		admin.UpdatedAt = parsed
	}

	if parsed, ok := parseStoredTimestamp(storedLastLoginAt); ok {
		admin.LastLoginAt = &parsed
	}
	if parsed, ok := parseStoredTimestamp(storedTokenLastUsedAt); ok {
		admin.APITokenLastUsedAt = &parsed
	}

	if apiTokenPrefix.Valid {
		admin.APITokenPrefix = apiTokenPrefix.String
	}

	return &admin, nil
}

// QueueAPITokenLastUsed coalesces an authenticated admin-token activity write
// until the database hot-counter flusher runs.
func (m *AdminModel) QueueAPITokenLastUsed(tokenID int64) error {
	db := m.getDB()
	query := `UPDATE tokens SET last_used_at = ? WHERE id = ?`
	if !db.IsSQLite() {
		_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, query, sqlTimestamp(time.Now()), tokenID)
		return err
	}
	return database.QueueHotCounterUpdate(db, fmt.Sprintf("token:%d", tokenID), query, sqlTimestamp(time.Now()), tokenID)
}

// GetCount returns the total number of admins
// TEMPLATE.md Part 31: Admins can see count but not details of others
func (m *AdminModel) GetCount() (int, error) {
	var count int
	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT COUNT(*) FROM admins
	`).Scan(&count)

	if err != nil {
		return 0, fmt.Errorf("failed to count admins: %w", err)
	}

	return count, nil
}

// CreateAdminAccount creates a new admin account with Argon2id password hashing
// Per TEMPLATE.md PART 22: Admin accounts stored in server.db
// AI.md PART 11: API tokens stored as SHA-256 hash, never plaintext
func (m *AdminModel) CreateAdminAccount(username, email, password string, isSuperAdmin bool) (*Admin, error) {
	// Hash password using Argon2id (TEMPLATE.md PART 0 requirement)
	passwordHash, err := HashPassword(password)
	if err != nil {
		return nil, fmt.Errorf("failed to hash password: %w", err)
	}

	// Generate API token
	apiToken, err := GenerateAPIToken()
	if err != nil {
		return nil, fmt.Errorf("failed to generate API token: %w", err)
	}

	// Insert admin into users.db.
	//
	// created_at/updated_at are bound as canonical UTC text rather than left to
	// CURRENT_TIMESTAMP: that keyword yields SQLite's UTC text but a session
	// timestamp with the server's zone on PostgreSQL/MySQL, so the same column
	// would hold a different layout per backend. Binding through sqlTimestamp
	// gives every writer and reader the one layout parseStoredTimestamp expects.
	now := time.Now()
	var id int64
	tokenHash := HashAPIToken(apiToken)
	tokenPrefix := GetAPITokenPrefix(apiToken)
	tokenLast4 := GetTokenLast4(apiToken)
	err = database.WithTransaction(context.Background(), m.getDB(), func(tx *sql.Tx) error {
		result, err := tx.Exec(`
			INSERT INTO admins (username, email, password_hash, is_super_admin, is_active, created_at, updated_at)
			VALUES (?, ?, ?, ?, 1, ?, ?)
		`, username, email, passwordHash, isSuperAdmin, sqlTimestamp(now), sqlTimestamp(now))
		if err != nil {
			return fmt.Errorf("failed to create admin: %w", err)
		}
		id, err = result.LastInsertId()
		if err != nil {
			return fmt.Errorf("failed to get admin ID: %w", err)
		}
		// Create default preferences in the same transaction as the admin row.
		// admin_preferences stores preferences as one JSON blob.
		defaultPrefs, err := json.Marshal(AdminPreferences{
			AdminID:              id,
			Theme:                "dark",
			Language:             "en",
			Timezone:             "UTC",
			NotificationsEnabled: true,
			EmailNotifications:   true,
		})
		if err != nil {
			return fmt.Errorf("failed to encode default admin preferences: %w", err)
		}
		if err := storeDefaultTokenInTx(tx, id, tokenHash, tokenPrefix, tokenLast4, sqlTimestamp(now)); err != nil {
			return err
		}
		if _, err := tx.Exec(`
			INSERT INTO admin_preferences
				(admin_id, theme, font_size, reduce_motion, date_format, time_format,
				 notifications, preferences, created_at, updated_at)
			VALUES (?, 'dark', 'medium', 0, 'YYYY-MM-DD', '24h', '{}', ?, ?, ?)
		`, id, string(defaultPrefs), sqlTimestamp(now), sqlTimestamp(now)); err != nil {
			return fmt.Errorf("failed to create admin preferences: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return m.GetByID(id)
}

// UpdateAdminAccount updates an admin's information
func (m *AdminModel) UpdateAdminAccount(id int64, username, email string, opts ...interface{}) error {
	// Support both Update(id, username, email) and Update(id, username, email, isSuperAdmin, isActive)
	if len(opts) >= 2 {
		// Full update with flags
		isSuperAdmin, ok1 := opts[0].(bool)
		isActive, ok2 := opts[1].(bool)
		if !ok1 || !ok2 {
			return fmt.Errorf("admin update flags must be booleans")
		}
		// updated_at is bound as canonical UTC text; see AdminModel.Create for why
		// CURRENT_TIMESTAMP is not portable across the supported drivers.
		_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
			UPDATE admins
			SET username = ?, email = ?, is_super_admin = ?, is_active = ?, updated_at = ?
			WHERE id = ?
		`, username, email, isSuperAdmin, isActive, sqlTimestamp(time.Now()), id)

		if err != nil {
			return fmt.Errorf("failed to update admin: %w", err)
		}
	} else {
		// Simple update (username and email only)
		_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
			UPDATE admins
			SET username = ?, email = ?, updated_at = ?
			WHERE id = ?
		`, username, email, sqlTimestamp(time.Now()), id)

		if err != nil {
			return fmt.Errorf("failed to update admin: %w", err)
		}
	}

	return nil
}

// UpdatePassword updates an admin's password using Argon2id
// Per TEMPLATE.md PART 0: MUST use Argon2id for password hashing
func (m *AdminModel) UpdatePassword(id int64, newPassword string) error {
	// Hash with Argon2id (TEMPLATE.md PART 0 requirement)
	passwordHash, err := HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("failed to hash password: %w", err)
	}

	_, err = database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE admins
		SET password_hash = ?, updated_at = ?
		WHERE id = ?
	`, passwordHash, sqlTimestamp(time.Now()), id)

	if err != nil {
		return fmt.Errorf("failed to update password: %w", err)
	}

	// AI.md PART 11: csrf_token_secret is rotated on every admin password change, so a CSRF
	// token issued before the change stops verifying
	if store := secret.Default(); store != nil {
		if rotateErr := store.Rotate(secret.CSRFTokenSecret, secret.RotateOptions{}); rotateErr != nil {
			log.Printf("WARNING: rotating csrf_token_secret after an admin password change failed: %v", rotateErr)
		}
	}

	return nil
}

// adminDefaultTokenName is the name of the API token every admin has
const adminDefaultTokenName = "default"
const adminProfileTokenName = "profile"

// storeDefaultToken writes (or replaces) the admin's "default" API token in the
// unified tokens table. Only the SHA-256 hash and the display prefix are stored.
func (m *AdminModel) storeDefaultToken(adminID int64, apiToken string) error {
	tokenHash := HashAPIToken(apiToken)
	tokenPrefix := GetAPITokenPrefix(apiToken)
	tokenLast4 := GetTokenLast4(apiToken)
	now := sqlTimestamp(time.Now())
	return database.WithTransaction(context.Background(), m.getDB(), func(tx *sql.Tx) error {
		return storeDefaultTokenInTx(tx, adminID, tokenHash, tokenPrefix, tokenLast4, now)
	})
}

func storeDefaultTokenInTx(tx *sql.Tx, adminID int64, tokenHash, tokenPrefix, tokenLast4, now string) error {
	result, err := tx.Exec(`
		UPDATE tokens
		SET token_hash = ?, token_prefix = ?, token_last4 = ?, last_used_at = NULL, created_at = ?
		WHERE owner_type = 'admin' AND owner_id = ? AND name = ?
	`, tokenHash, tokenPrefix, tokenLast4, now, adminID, adminDefaultTokenName)
	if err != nil {
		return fmt.Errorf("failed to update API token: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected > 0 {
		return nil
	}
	_, err = tx.Exec(`
		INSERT INTO tokens (owner_type, owner_id, name, token_hash, token_prefix, token_last4, scope, created_at)
		VALUES ('admin', ?, ?, ?, ?, ?, 'global', ?)
	`, adminID, adminDefaultTokenName, tokenHash, tokenPrefix, tokenLast4, now)
	if err != nil {
		return fmt.Errorf("failed to store API token: %w", err)
	}
	return nil
}

// StoreDefaultAPIToken stores apiToken as the admin's default API token, for
// callers that generate the token themselves (the setup wizard).
func (m *AdminModel) StoreDefaultAPIToken(adminID int64, apiToken string) error {
	return m.storeDefaultToken(adminID, apiToken)
}

// RegenerateAPIToken generates a new API token for an admin
// AI.md PART 11: Store SHA-256 hash, return full token only once
func (m *AdminModel) RegenerateAPIToken(id int64) (string, error) {
	apiToken, err := GenerateAPIToken()
	if err != nil {
		return "", fmt.Errorf("failed to generate API token: %w", err)
	}

	if err := m.storeDefaultToken(id, apiToken); err != nil {
		return "", err
	}

	return apiToken, nil
}

// CreateOrRotateProfileAPIToken creates or rotates the dedicated profile token
// while preserving its scope and expiration. Other admin tokens are untouched.
func (m *AdminModel) CreateOrRotateProfileAPIToken(adminID int64) (string, int64, bool, error) {
	token, err := GenerateAPIToken()
	if err != nil {
		return "", 0, false, fmt.Errorf("failed to generate API token: %w", err)
	}
	var tokenID int64
	created := false
	err = database.WithTransaction(context.Background(), m.getDB(), func(tx *sql.Tx) error {
		selectErr := tx.QueryRow(`SELECT id FROM tokens WHERE owner_type = 'admin' AND owner_id = ? AND name = ?`, adminID, adminProfileTokenName).Scan(&tokenID)
		now := sqlTimestamp(time.Now())
		if selectErr == sql.ErrNoRows {
			created = true
			result, insertErr := tx.Exec(`INSERT INTO tokens (owner_type, owner_id, name, token_hash, token_prefix, token_last4, scope, created_at) VALUES ('admin', ?, ?, ?, ?, ?, 'global', ?)`, adminID, adminProfileTokenName, HashAPIToken(token), GetAPITokenPrefix(token), GetTokenLast4(token), now)
			if insertErr != nil {
				return fmt.Errorf("failed to create profile API token: %w", insertErr)
			}
			tokenID, insertErr = result.LastInsertId()
			return insertErr
		}
		if selectErr != nil {
			return fmt.Errorf("failed to find profile API token: %w", selectErr)
		}
		_, updateErr := tx.Exec(`UPDATE tokens SET token_hash = ?, token_prefix = ?, token_last4 = ?, last_used_at = NULL, created_at = ? WHERE id = ? AND owner_type = 'admin' AND owner_id = ?`, HashAPIToken(token), GetAPITokenPrefix(token), GetTokenLast4(token), now, tokenID, adminID)
		if updateErr != nil {
			return fmt.Errorf("failed to rotate profile API token: %w", updateErr)
		}
		return nil
	})
	if err != nil {
		return "", 0, false, err
	}
	return token, tokenID, created, nil
}

// RevokeAPIToken removes the admin's default API token.
func (m *AdminModel) RevokeAPIToken(id int64) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		DELETE FROM tokens WHERE owner_type = 'admin' AND owner_id = ? AND name = ?
	`, id, adminDefaultTokenName)
	if err != nil {
		return fmt.Errorf("failed to revoke API token: %w", err)
	}

	return nil
}

// DeleteAdminAccount removes an admin account
// Per TEMPLATE.md PART 22: Cannot delete the last super admin
func (m *AdminModel) DeleteAdminAccount(id int64) error {
	usersStore := m.getDB()
	err := database.WithTransaction(context.Background(), usersStore, func(tx *sql.Tx) error {
		var adminIsSuper bool
		if err := tx.QueryRow(`SELECT is_super_admin FROM admins WHERE id = ?`, id).Scan(&adminIsSuper); err != nil {
			return err
		}
		var otherSuperAdmins int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM admins WHERE is_super_admin = 1 AND is_active = 1 AND id != ?`, id).Scan(&otherSuperAdmins); err != nil {
			return fmt.Errorf("failed to check super admin count: %w", err)
		}
		if adminIsSuper && otherSuperAdmins == 0 {
			return fmt.Errorf("cannot delete the last super admin account")
		}
		return database.DeleteAdminRows(context.Background(), tx, id)
	})
	if err != nil {
		return err
	}

	// admin_sessions lives in server.db, outside any foreign key from admins
	if err = database.DeleteAdminSessions(context.Background(), database.ServerStoreOr(m.getDB()), id); err != nil {
		return fmt.Errorf("failed to delete admin sessions: %w", err)
	}

	return nil
}

// UpdateLastLogin updates the last login timestamp
func (m *AdminModel) UpdateLastLogin(id int64) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE admins
		SET last_login_at = ?
		WHERE id = ?
	`, sqlTimestamp(time.Now()), id)

	if err != nil {
		return fmt.Errorf("failed to update last login: %w", err)
	}

	return nil
}

// VerifyCredentials verifies username/password and returns admin if valid
// Per TEMPLATE.md PART 0: Uses Argon2id for password verification
func (m *AdminModel) VerifyCredentials(username, password string) (*Admin, error) {
	// Get admin by username (could also be email)
	admin, err := m.GetByEmail(username)
	if err != nil {
		// Try username field
		var apiTokenPrefix sql.NullString
		// See AdminModel.GetAll for why the timestamps are scanned as raw driver
		// values and parsed in Go. Here it is a login-path concern: a legacy
		// local-zone timestamp made the scan fail, and the admin could not log in
		// by username at all.
		var storedCreatedAt interface{}
		var storedUpdatedAt interface{}
		var storedLastLoginAt interface{}
		admin = &Admin{}
		err = database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
			SELECT id, username, email, password_hash, (SELECT token_prefix FROM tokens WHERE owner_type = 'admin' AND owner_id = admins.id AND name = 'default'), is_super_admin, is_active, created_at, updated_at, last_login_at
			FROM admins
			WHERE username = ? AND is_active = 1
		`, username).Scan(&admin.ID, &admin.Username, &admin.Email, &admin.PasswordHash,
			&apiTokenPrefix, &admin.IsSuperAdmin, &admin.IsActive, &storedCreatedAt,
			&storedUpdatedAt, &storedLastLoginAt)
		if apiTokenPrefix.Valid {
			admin.APITokenPrefix = apiTokenPrefix.String
		}
		if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
			admin.CreatedAt = parsed
		}
		if parsed, ok := parseStoredTimestamp(storedUpdatedAt); ok {
			admin.UpdatedAt = parsed
		}
		if parsed, ok := parseStoredTimestamp(storedLastLoginAt); ok {
			admin.LastLoginAt = &parsed
		}
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("invalid credentials")
		}
		if err != nil {
			return nil, fmt.Errorf("failed to get admin: %w", err)
		}
	}

	// Verify password with Argon2id
	valid, err := VerifyPassword(password, admin.PasswordHash)
	if err != nil {
		return nil, fmt.Errorf("failed to verify password: %w", err)
	}

	if !valid {
		return nil, fmt.Errorf("invalid credentials")
	}

	// Check if account is active
	if !admin.IsActive {
		return nil, fmt.Errorf("account is disabled")
	}

	return admin, nil
}

// AdminInviteModel handles admin invite operations
type AdminInviteModel struct {
	Store  *database.Store
	testDB *sql.DB
}

// getDB returns the users.db handle this model was constructed with. The only
// table AdminInviteModel touches (admin_invites) is declared in
// database.UsersSchema, so the injected handle is the correct database for
// every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global server handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *AdminInviteModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

// CreateInvite creates a new admin invite token.
func (m *AdminInviteModel) CreateInvite(email string, invitedBy int64, expiresIn time.Duration) (*AdminInvite, error) {
	// Generate secure invite token
	token, err := GenerateInviteToken()
	if err != nil {
		return nil, fmt.Errorf("failed to generate invite token: %w", err)
	}

	if expiresIn <= 0 {
		return nil, fmt.Errorf("invite expiration must be greater than zero")
	}

	expiresAt := time.Now().Add(expiresIn)

	tokenHash := HashAPIToken(token)

	// Bind expires_at as canonical UTC text (the same layout CURRENT_TIMESTAMP
	// emits). Binding a raw time.Time makes the SQLite driver serialize it as
	// time.Time.String() in the host's LOCAL zone, which no reader can compare
	// against a UTC instant without guessing the writer's offset.
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		INSERT INTO admin_invites (token, invited_email, invited_by, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?)
	`, tokenHash, email, invitedBy, sqlTimestamp(time.Now()), sqlTimestamp(expiresAt))

	if err != nil {
		return nil, fmt.Errorf("failed to create invite: %w", err)
	}

	id, err := result.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("failed to get invite ID: %w", err)
	}

	return &AdminInvite{
		ID:           id,
		Token:        token,
		InvitedEmail: email,
		InvitedBy:    invitedBy,
		CreatedAt:    time.Now(),
		ExpiresAt:    expiresAt,
	}, nil
}

// GetInvite retrieves an invite by token
func (m *AdminInviteModel) GetInvite(token string) (*AdminInvite, error) {
	var invite AdminInvite
	var usedBy sql.NullInt64

	// created_at, expires_at and used_at are scanned as raw driver values and
	// parsed with parseStoredTimestamp rather than scanned straight into a
	// time.Time: rows written before timestamps were normalized still hold the
	// driver's local-zone time.Time.String() layout, which a direct scan
	// rejects outright.
	var storedCreatedAt, storedExpiresAt, storedUsedAt interface{}

	// admin_invites has no "id" column (PK is token); use the
	// implicit SQLite rowid, matching the value CreateInvite already
	// returns via LastInsertId().
	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT rowid, token, invited_email, invited_by, created_at, expires_at, used_by, used_at
		FROM admin_invites
		WHERE token = ?
	`, HashAPIToken(token)).Scan(
		&invite.ID,
		&invite.Token,
		&invite.InvitedEmail,
		&invite.InvitedBy,
		&storedCreatedAt,
		&storedExpiresAt,
		&usedBy,
		&storedUsedAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("invite not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get invite: %w", err)
	}

	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		invite.CreatedAt = parsed
	}

	if parsed, ok := parseStoredTimestamp(storedExpiresAt); ok {
		invite.ExpiresAt = parsed
	}

	if usedBy.Valid {
		invite.UsedBy = &usedBy.Int64
	}

	if parsed, ok := parseStoredTimestamp(storedUsedAt); ok {
		invite.UsedAt = &parsed
	}

	return &invite, nil
}

// MarkInviteUsed marks an invite as used
func (m *AdminInviteModel) MarkInviteUsed(token string, usedBy int64) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE admin_invites
		SET used_by = ?, used_at = ?
		WHERE token = ?
	`, usedBy, sqlTimestamp(time.Now()), HashAPIToken(token))

	if err != nil {
		return fmt.Errorf("failed to mark invite as used: %w", err)
	}

	return nil
}

// DeleteExpiredInvites removes expired and used invites (cleanup)
// Per TEMPLATE.md PART 22: Clean up expired invites regularly
func (m *AdminInviteModel) DeleteExpiredInvites() error {
	// Used invites carry no timestamp comparison, so they can go in one
	// statement.
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutBulk, `
		DELETE FROM admin_invites WHERE used_at IS NOT NULL
	`)

	if err != nil {
		return fmt.Errorf("failed to delete used invites: %w", err)
	}

	// Expiry is decided in Go against a UTC cutoff rather than by SQLite's
	// datetime('now'): expires_at may still hold a local-zone value written by
	// an older build, and datetime() returns NULL for that layout, so the SQL
	// comparison silently never matched those rows.
	if _, err := deleteRowsWithTimestampBefore(m.getDB(), "admin_invites", "rowid", "expires_at", time.Now().UTC(), false); err != nil {
		return fmt.Errorf("failed to delete expired invites: %w", err)
	}

	return nil
}

// GetPendingInvites returns all pending (unused, not expired) invites
func (m *AdminInviteModel) GetPendingInvites() (invites []AdminInvite, retErr error) {
	// admin_invites has no "id" column (PK is token); use the
	// implicit SQLite rowid, matching GetInvite.
	// The unexpired test is applied in Go, not as SQL, for the reason described
	// in DeleteExpiredInvites: datetime(expires_at) evaluates to NULL for a
	// local-zone value and compares in the wrong direction for any value whose
	// text ordering disagrees with its true instant.
	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT rowid, token, invited_email, invited_by, created_at, expires_at
		FROM admin_invites
		WHERE used_at IS NULL AND expires_at IS NOT NULL
		ORDER BY created_at DESC
	`)

	if err != nil {
		return nil, fmt.Errorf("failed to query pending invites: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()

	now := time.Now().UTC()

	for rows.Next() {
		var invite AdminInvite
		var storedCreatedAt, storedExpiresAt interface{}
		err := rows.Scan(
			&invite.ID,
			&invite.Token,
			&invite.InvitedEmail,
			&invite.InvitedBy,
			&storedCreatedAt,
			&storedExpiresAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan invite: %w", err)
		}

		expiresAt, ok := parseStoredTimestamp(storedExpiresAt)
		if !ok || !expiresAt.After(now) {
			continue
		}
		invite.ExpiresAt = expiresAt

		if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
			invite.CreatedAt = parsed
		}

		invites = append(invites, invite)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate pending invites: %w", err)
	}

	return invites, nil
}

// AdminSessionModel handles admin session operations
// Per TEMPLATE.md PART 22: Secure session management required
type AdminSessionModel struct {
	Store  *database.Store
	testDB *sql.DB
}

// getDB returns the server.db handle this model was constructed with. The only
// table AdminSessionModel touches (admin_sessions) is declared in
// database.ServerSchema, so the injected handle is the correct database for
// every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global server handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *AdminSessionModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetServerStore()
}

// CreateSession creates a new admin session
func (m *AdminSessionModel) CreateSession(adminID int64, ipAddress, userAgent string, duration time.Duration) (*AdminSession, error) {
	return m.CreateSessionWithSource(adminID, ipAddress, userAgent, duration, "local")
}

// CreateSessionWithSource creates an admin session tied to its identity provider.
func (m *AdminSessionModel) CreateSessionWithSource(adminID int64, ipAddress, userAgent string, duration time.Duration, source string) (*AdminSession, error) {
	sessionToken, err := GenerateAdminSessionToken()
	if err != nil {
		return nil, fmt.Errorf("failed to generate admin session token: %w", err)
	}

	sessionRowID := uuid.NewString()
	now := time.Now()
	expiresAt := now.Add(duration)

	// See AdminInviteModel.CreateInvite for why expires_at must be bound
	// as SQLite's own canonical text format rather than a raw time.Time.
	_, err = database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		INSERT INTO admin_sessions (id, token_hash, admin_id, ip_address, user_agent, created_at, expires_at, last_used_at, source)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, sessionRowID, HashAdminSessionToken(sessionToken), adminID, ipAddress, userAgent, sqlTimestamp(now), sqlTimestamp(expiresAt), sqlTimestamp(now), source)

	if err != nil {
		return nil, fmt.Errorf("failed to create session: %w", err)
	}

	return &AdminSession{
		ID:         sessionRowID,
		AdminID:    adminID,
		SessionID:  sessionToken,
		IPAddress:  ipAddress,
		UserAgent:  userAgent,
		Source:     source,
		CreatedAt:  now,
		ExpiresAt:  expiresAt,
		LastUsedAt: now,
	}, nil
}

// GetSession retrieves a session by its raw cookie token. Only its hash is
// used for lookup; ID is the UUID row identifier and SessionID is not exposed.
func (m *AdminSessionModel) GetSession(rawToken string) (*AdminSession, error) {
	var session AdminSession

	// created_at and expires_at are parsed with parseStoredTimestamp instead of
	// scanned directly into a time.Time so that a row written by an older build
	// in the driver's local-zone layout still resolves to the correct absolute
	// instant rather than failing the scan.
	var storedCreatedAt, storedExpiresAt, storedLastUsedAt interface{}

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, admin_id, ip_address, user_agent, created_at, expires_at, last_used_at, source
		FROM admin_sessions
		WHERE token_hash = ?
	`, HashAdminSessionToken(rawToken)).Scan(
		&session.ID,
		&session.AdminID,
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
	} else {
		session.LastUsedAt = session.CreatedAt
	}

	return &session, nil
}

// UpdateSessionLastUsed refreshes the session activity timestamp.
func (m *AdminSessionModel) UpdateSessionLastUsed(sessionID string) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite,
		`UPDATE admin_sessions SET last_used_at = ? WHERE token_hash = ?`, sqlTimestamp(time.Now()), HashAdminSessionToken(sessionID))
	return err
}

// QueueSessionLastUsed coalesces an authenticated admin-session activity write
// until the database hot-counter flusher runs.
func (m *AdminSessionModel) QueueSessionLastUsed(sessionID string) error {
	db := m.getDB()
	hash := HashAdminSessionToken(sessionID)
	query := `UPDATE admin_sessions SET last_used_at = ? WHERE token_hash = ?`
	if !db.IsSQLite() {
		_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, query, sqlTimestamp(time.Now()), hash)
		return err
	}
	return database.QueueHotCounterUpdate(db, "admin_session:"+hash, query, sqlTimestamp(time.Now()), hash)
}

// DeleteSession deletes a session (logout)
func (m *AdminSessionModel) DeleteSession(rawToken string) error {
	if err := database.DeleteAdminSessionByTokenHash(context.Background(), m.getDB(), HashAdminSessionToken(rawToken)); err != nil {
		return fmt.Errorf("failed to delete session: %w", err)
	}

	return nil
}

// DeleteAllSessionsForAdmin deletes all sessions for an admin (logout all)
func (m *AdminSessionModel) DeleteAllSessionsForAdmin(adminID int64) error {
	if err := database.DeleteAdminSessions(context.Background(), m.getDB(), adminID); err != nil {
		return fmt.Errorf("failed to delete admin sessions: %w", err)
	}

	return nil
}

// DeleteExpiredSessions deletes all expired sessions (cleanup)
func (m *AdminSessionModel) DeleteExpiredSessions() error {
	// Expiry is decided in Go against a UTC cutoff. The SQL comparison this
	// replaces logged admins out early or late by the host's UTC offset
	// whenever expires_at held a local-zone value, and matched nothing at all
	// for layouts SQLite's datetime() cannot parse.
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutBulk)
	defer cancel()
	if _, err := database.DeleteExpiredAdminSessions(ctx, m.getDB(), time.Now().UTC()); err != nil {
		return fmt.Errorf("failed to delete expired sessions: %w", err)
	}

	return nil
}

// GetActiveSessions returns all active sessions for an admin
func (m *AdminSessionModel) GetActiveSessions(adminID int64) (sessions []AdminSession, retErr error) {
	// "Still active" is decided in Go for the reason described in
	// DeleteExpiredSessions - the SQL comparison could not be trusted across
	// timezones or across the two on-disk layouts this column can hold.
	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, admin_id, ip_address, user_agent, created_at, expires_at, last_used_at
		FROM admin_sessions
		WHERE admin_id = ? AND expires_at IS NOT NULL
		ORDER BY created_at DESC
	`, adminID)

	if err != nil {
		return nil, fmt.Errorf("failed to query sessions: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()

	now := time.Now().UTC()

	for rows.Next() {
		var session AdminSession
		var storedCreatedAt, storedExpiresAt, storedLastUsedAt interface{}
		err := rows.Scan(
			&session.ID,
			&session.AdminID,
			&session.IPAddress,
			&session.UserAgent,
			&storedCreatedAt,
			&storedExpiresAt,
			&storedLastUsedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan session: %w", err)
		}

		expiresAt, ok := parseStoredTimestamp(storedExpiresAt)
		if !ok || !expiresAt.After(now) {
			continue
		}
		session.ExpiresAt = expiresAt

		if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
			session.CreatedAt = parsed
		}

		if parsed, ok := parseStoredTimestamp(storedLastUsedAt); ok {
			session.LastUsedAt = parsed
		} else {
			session.LastUsedAt = session.CreatedAt
		}
		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate sessions: %w", err)
	}

	return sessions, nil
}

var ErrCurrentAdminSession = errors.New("cannot revoke the current admin session")

func (m *AdminSessionModel) RevokeOwnedSession(adminID int64, sessionID, currentSessionID string) error {
	if sessionID == "" {
		return sql.ErrNoRows
	}
	if sessionID == currentSessionID {
		return ErrCurrentAdminSession
	}
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite,
		`DELETE FROM admin_sessions WHERE id = ? AND admin_id = ?`, sessionID, adminID)
	if err != nil {
		return fmt.Errorf("revoke admin session: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect revoked admin session: %w", err)
	}
	if rows == 0 {
		return sql.ErrNoRows
	}
	return nil
}

type AdminSessionActivity struct {
	AdminID    int
	CreatedAt  interface{}
	LastUsedAt interface{}
	ExpiresAt  interface{}
}

// LookupActiveAdminSession returns the admin id and raw stored expiry of the
// session whose token hash is tokenHash, provided the owning admin account is
// active. admin_sessions lives in server.db and admins in users.db (AI.md PART
// 12), so the two are read with separate queries instead of a join. The expiry
// is returned as the raw driver value so the caller judges it with dbtime.
func LookupActiveAdminSession(sessionStore, accountsStore *database.Store, tokenHash string) (int, interface{}, error) {
	activity, err := LookupAdminSessionActivity(sessionStore, accountsStore, tokenHash)
	return activity.AdminID, activity.ExpiresAt, err
}

// LookupAdminSessionActivity returns timestamps needed to enforce absolute and idle expiry.
func LookupAdminSessionActivity(sessionStore, accountsStore *database.Store, tokenHash string) (AdminSessionActivity, error) {
	var activity AdminSessionActivity
	err := database.QueryRowContext(context.Background(), sessionStore, database.TimeoutSimpleSelect, `
		SELECT admin_id, created_at, last_used_at, expires_at
		FROM admin_sessions
		WHERE token_hash = ?
	`, tokenHash).Scan(&activity.AdminID, &activity.CreatedAt, &activity.LastUsedAt, &activity.ExpiresAt)
	if err != nil {
		return AdminSessionActivity{}, err
	}

	var activeCount int
	err = database.QueryRowContext(context.Background(), accountsStore, database.TimeoutSimpleSelect, `
		SELECT COUNT(*) FROM admins WHERE id = ? AND is_active = 1
	`, activity.AdminID).Scan(&activeCount)
	if err != nil {
		return AdminSessionActivity{}, err
	}
	if activeCount == 0 {
		return AdminSessionActivity{}, sql.ErrNoRows
	}

	return activity, nil
}
