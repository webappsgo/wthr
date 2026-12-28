// Package models provides token management per AI.md requirements
package model

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

// Token represents an API token per AI.md requirements
type Token struct {
	ID           int64      `json:"id"`
	OwnerType    string     `json:"owner_type"` // 'admin', 'user', 'org'
	OwnerID      int64      `json:"owner_id"`
	Name         string     `json:"name"`
	IsLoginToken bool       `json:"is_login_token,omitempty"`
	TokenHash    string     `json:"-"`            // Never expose hash
	TokenPrefix  string     `json:"token_prefix"` // First 8 chars for display
	TokenLast4   string     `json:"-"`
	TokenMasked  string     `json:"token_masked"`
	Scope        string     `json:"scope"` // 'global', 'read-write', 'read'
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	LastUsedAt   *time.Time `json:"last_used_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`

	// Only populated on creation, never stored
	Token string `json:"token,omitempty"`
}

// TokenScope types per AI.md requirements
const (
	ScopeGlobal    = "global"     // All permissions owner has
	ScopeReadWrite = "read-write" // Read and write, no delete/admin
	ScopeRead      = "read"       // Read-only
)

const loginTokenStoragePrefix = "login:"

func isLoginTokenName(name string) bool {
	return name == "login" || strings.HasPrefix(name, loginTokenStoragePrefix)
}

// IsLoginTokenStorageName identifies API login-token rows without exposing the
// uniqueness suffix used only in the tokens table.
func IsLoginTokenStorageName(name string) bool {
	return isLoginTokenName(name)
}

// Owner types per AI.md requirements
const (
	OwnerTypeAdmin = "admin"
	OwnerTypeUser  = "user"
	OwnerTypeOrg   = "org"
)

// Token prefixes per AI.md requirements (NON-NEGOTIABLE)
const (
	PrefixAdmin    = "adm_"
	PrefixUser     = "usr_"
	PrefixOrg      = "org_"
	PrefixAdminAgt = "adm_agt_"
	PrefixUserAgt  = "usr_agt_"
	PrefixOrgAgt   = "org_agt_"
)

// Expiration options per AI.md requirements
var ExpirationOptions = map[string]time.Duration{
	"never":   0, // NULL in database
	"7days":   7 * 24 * time.Hour,
	"1month":  30 * 24 * time.Hour,
	"6months": 180 * 24 * time.Hour,
	"1year":   365 * 24 * time.Hour,
	// "custom" - user picks date from calendar
}

// GenerateTokenWithPrefix generates a token with proper prefix per AI.md requirements
// Format: {prefix}_{random_32_alphanumeric}
func GenerateTokenWithPrefix(prefix string) (string, error) {
	// Generate 32 alphanumeric characters (using hex for simplicity)
	bytes := make([]byte, 16) // 16 bytes = 32 hex chars
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("failed to generate random bytes: %w", err)
	}

	random := hex.EncodeToString(bytes)
	return prefix + random, nil
}

// HashToken creates SHA-256 hash per AI.md requirements
func HashToken(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

// GetTokenPrefix returns first 8 chars for display per AI.md requirements
// Example: "adm_a1b2"
func GetTokenPrefix(token string) string {
	if len(token) < 8 {
		return token
	}
	return token[:8]
}

func GetTokenLast4(token string) string {
	if len(token) <= 4 {
		return token
	}
	return token[len(token)-4:]
}

func MaskToken(tokenPrefix, tokenLast4 string) string {
	typePrefix := PrefixUser
	switch {
	case strings.HasPrefix(tokenPrefix, PrefixAdminAgt):
		typePrefix = PrefixAdminAgt
	case strings.HasPrefix(tokenPrefix, PrefixUserAgt):
		typePrefix = PrefixUserAgt
	case strings.HasPrefix(tokenPrefix, PrefixOrgAgt):
		typePrefix = PrefixOrgAgt
	case strings.HasPrefix(tokenPrefix, PrefixAdmin):
		typePrefix = PrefixAdmin
	case strings.HasPrefix(tokenPrefix, PrefixOrg):
		typePrefix = PrefixOrg
	}
	return typePrefix + strings.Repeat("•", 28) + tokenLast4
}

// ValidateTokenFormat checks if token matches spec format
// Format: {prefix}_{32_alphanumeric} or {prefix}_agt_{32_alphanumeric}
func ValidateTokenFormat(token string) error {
	// Check for agent tokens first (compound prefix)
	if strings.HasPrefix(token, PrefixAdminAgt) {
		if len(token) != len(PrefixAdminAgt)+32 {
			return fmt.Errorf("invalid admin agent token format")
		}
		return nil
	}
	if strings.HasPrefix(token, PrefixUserAgt) {
		if len(token) != len(PrefixUserAgt)+32 {
			return fmt.Errorf("invalid user agent token format")
		}
		return nil
	}
	if strings.HasPrefix(token, PrefixOrgAgt) {
		if len(token) != len(PrefixOrgAgt)+32 {
			return fmt.Errorf("invalid org agent token format")
		}
		return nil
	}

	// Standard single-prefix tokens
	parts := strings.SplitN(token, "_", 2)
	if len(parts) != 2 {
		return fmt.Errorf("token must have format: {prefix}_{random}")
	}

	prefix := parts[0] + "_"
	random := parts[1]

	// Validate prefix
	switch prefix {
	case PrefixAdmin, PrefixUser, PrefixOrg:
		// Valid prefix
	default:
		return fmt.Errorf("unknown token prefix: %s", prefix)
	}

	// Validate random part is 32 chars
	if len(random) != 32 {
		return fmt.Errorf("token random part must be 32 characters")
	}

	return nil
}

// TokenModelV2 handles token database operations per AI.md requirements
type TokenModelV2 struct {
	Store  *database.Store
	testDB *sql.DB
}

// getDB returns the DB handle this model was constructed with. Fallback to
// database.GetUsersStore() when the injected handle is nil (unit tests, or
// construction before the global dual DB is wired).
func (m *TokenModelV2) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

// CreateToken creates a new token per AI.md requirements
func (m *TokenModelV2) CreateToken(ownerType string, ownerID int64, name, scope string, expiration time.Duration) (*Token, error) {
	// Validate owner type
	if ownerType != OwnerTypeAdmin && ownerType != OwnerTypeUser && ownerType != OwnerTypeOrg {
		return nil, fmt.Errorf("invalid owner type: %s", ownerType)
	}

	// Organizations are not adopted by this project (AI.md requirements), so only admin
	// and user tokens are stored
	if ownerType == OwnerTypeOrg {
		return nil, fmt.Errorf("owner type %s is not supported", ownerType)
	}

	// Validate scope
	if scope != ScopeGlobal && scope != ScopeReadWrite && scope != ScopeRead {
		return nil, fmt.Errorf("invalid scope: %s", scope)
	}

	fullToken, err := GenerateTokenWithPrefix(ownerTokenPrefix(ownerType))
	if err != nil {
		return nil, fmt.Errorf("failed to generate token: %w", err)
	}

	// Hash token for storage (NEVER store plaintext)
	tokenHash := HashToken(fullToken)
	tokenPrefix := GetTokenPrefix(fullToken)
	tokenLast4 := GetTokenLast4(fullToken)

	// Calculate expiration
	var expiresAt *time.Time
	if expiration > 0 {
		exp := time.Now().Add(expiration)
		expiresAt = &exp
	}

	// Insert into database
	storedName := name
	isLoginToken := name == "login"
	if isLoginToken {
		storedName = loginTokenStoragePrefix + tokenHash
	}
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		INSERT INTO tokens (owner_type, owner_id, name, token_hash, token_prefix, token_last4, scope, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, ownerType, ownerID, storedName, tokenHash, tokenPrefix, tokenLast4, scope, expiresAt, time.Now())

	if err != nil {
		return nil, fmt.Errorf("failed to insert token: %w", err)
	}

	id, err := result.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("failed to get token id: %w", err)
	}

	// Return token with full token value (only shown once)
	return &Token{
		ID:           id,
		OwnerType:    ownerType,
		OwnerID:      ownerID,
		Name:         name,
		IsLoginToken: isLoginToken,
		TokenHash:    tokenHash,
		TokenPrefix:  tokenPrefix,
		TokenLast4:   tokenLast4,
		TokenMasked:  MaskToken(tokenPrefix, tokenLast4),
		Scope:        scope,
		ExpiresAt:    expiresAt,
		CreatedAt:    time.Now(),
		Token:        fullToken, // Only returned on creation
	}, nil
}

// CreateUserLoginToken commits a regular user's token and login state together.
func (m *TokenModelV2) CreateUserLoginToken(userID int64, ipAddress string, expiration time.Duration) (*Token, error) {
	if userID <= 0 || expiration <= 0 {
		return nil, fmt.Errorf("a positive user ID and token lifetime are required")
	}
	fullToken, err := GenerateTokenWithPrefix(PrefixUser)
	if err != nil {
		return nil, fmt.Errorf("failed to generate token: %w", err)
	}
	now := time.Now().UTC()
	expiresAt := now.Add(expiration)
	tokenHash := HashToken(fullToken)
	tokenPrefix := GetTokenPrefix(fullToken)
	tokenLast4 := GetTokenLast4(fullToken)
	var tokenID int64
	err = m.getDB().Write(context.Background(), func(tx *sql.Tx) error {
		result, err := tx.ExecContext(context.Background(), `
			INSERT INTO tokens (owner_type,owner_id,name,token_hash,token_prefix,token_last4,scope,expires_at,created_at)
			VALUES (?,?,?,?,?,?,?,?,?)
		`, OwnerTypeUser, userID, loginTokenStoragePrefix+tokenHash, tokenHash, tokenPrefix, tokenLast4, ScopeGlobal, sqlTimestamp(expiresAt), sqlTimestamp(now))
		if err != nil {
			return err
		}
		tokenID, err = result.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `UPDATE users SET last_login_at=?,last_login_ip=?,failed_attempts=0,locked_until=NULL,lockout_until=NULL WHERE id=?`, sqlTimestamp(now), ipAddress, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `DELETE FROM login_failures WHERE account_kind='user' AND account_id=?`, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `DELETE FROM account_locks WHERE account_kind='user' AND account_id=?`, userID); err != nil {
			return err
		}
		_, err = tx.ExecContext(context.Background(), `INSERT INTO user_activity(user_id,event_type,created_at,occurred_at,result) VALUES(?,?,?,?,?)`, userID, "login", now.Unix(), sqlTimestamp(now), "success")
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to commit user login: %w", err)
	}
	return &Token{ID: tokenID, OwnerType: OwnerTypeUser, OwnerID: userID, Name: "login", IsLoginToken: true, TokenHash: tokenHash, TokenPrefix: tokenPrefix, TokenLast4: tokenLast4, TokenMasked: MaskToken(tokenPrefix, tokenLast4), Scope: ScopeGlobal, ExpiresAt: &expiresAt, CreatedAt: now, Token: fullToken}, nil
}

func (m *TokenModelV2) CreateAdminLoginToken(adminID int64, ipAddress string, expiration time.Duration) (*Token, error) {
	if adminID <= 0 || expiration <= 0 {
		return nil, fmt.Errorf("a positive admin ID and token lifetime are required")
	}
	fullToken, err := GenerateTokenWithPrefix(PrefixAdmin)
	if err != nil {
		return nil, fmt.Errorf("failed to generate token: %w", err)
	}
	now := time.Now().UTC()
	expiresAt := now.Add(expiration)
	tokenHash := HashToken(fullToken)
	tokenPrefix := GetTokenPrefix(fullToken)
	tokenLast4 := GetTokenLast4(fullToken)
	var tokenID int64
	err = m.getDB().Write(context.Background(), func(tx *sql.Tx) error {
		result, err := tx.ExecContext(context.Background(), `
			INSERT INTO tokens (owner_type,owner_id,name,token_hash,token_prefix,token_last4,scope,expires_at,created_at)
			VALUES (?,?,?,?,?,?,?,?,?)
		`, OwnerTypeAdmin, adminID, loginTokenStoragePrefix+tokenHash, tokenHash, tokenPrefix, tokenLast4, ScopeGlobal, sqlTimestamp(expiresAt), sqlTimestamp(now))
		if err != nil {
			return err
		}
		tokenID, err = result.LastInsertId()
		if err != nil {
			return err
		}
		result, err = tx.ExecContext(context.Background(), `UPDATE admins SET last_login_at=?,failed_attempts=0,locked_until=NULL,lockout_until=NULL WHERE id=?`, sqlTimestamp(now), adminID)
		if err != nil {
			return err
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if rows != 1 {
			return fmt.Errorf("admin account no longer exists")
		}
		if _, err := tx.ExecContext(context.Background(), `DELETE FROM login_failures WHERE account_kind='admin' AND account_id=?`, adminID); err != nil {
			return err
		}
		_, err = tx.ExecContext(context.Background(), `DELETE FROM account_locks WHERE account_kind='admin' AND account_id=?`, adminID)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to commit admin login: %w", err)
	}
	return &Token{ID: tokenID, OwnerType: OwnerTypeAdmin, OwnerID: adminID, Name: "login", IsLoginToken: true, TokenHash: tokenHash, TokenPrefix: tokenPrefix, TokenLast4: tokenLast4, TokenMasked: MaskToken(tokenPrefix, tokenLast4), Scope: ScopeGlobal, ExpiresAt: &expiresAt, CreatedAt: now, Token: fullToken}, nil
}

// ValidateToken validates a token and returns token info per AI.md requirements
func (m *TokenModelV2) ValidateToken(token string) (*Token, error) {
	// Validate format
	if err := ValidateTokenFormat(token); err != nil {
		return nil, err
	}

	// Hash token to look up in database
	tokenHash := HashToken(token)

	// Look up token
	var t Token
	var expiresAt sql.NullTime
	var lastUsedAt sql.NullTime

	var name sql.NullString
	var scopes sql.NullString

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, owner_type, owner_id, name, token_hash, token_prefix, token_last4, scope, expires_at, last_used_at, created_at
		FROM tokens
		WHERE token_hash = ?
	`, tokenHash).Scan(
		&t.ID, &t.OwnerType, &t.OwnerID, &name, &t.TokenHash, &t.TokenPrefix, &t.TokenLast4,
		&scopes, &expiresAt, &lastUsedAt, &t.CreatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("invalid token")
	}
	if err != nil {
		return nil, fmt.Errorf("database error: %w", err)
	}

	t.IsLoginToken = isLoginTokenName(name.String)
	t.Name = name.String
	if t.IsLoginToken {
		t.Name = "login"
	}
	t.Scope = scopes.String
	t.TokenMasked = MaskToken(t.TokenPrefix, t.TokenLast4)

	// Check expiration
	if expiresAt.Valid {
		t.ExpiresAt = &expiresAt.Time
		if time.Now().After(*t.ExpiresAt) {
			return nil, fmt.Errorf("token expired")
		}
	}

	if lastUsedAt.Valid {
		t.LastUsedAt = &lastUsedAt.Time
	}

	return &t, nil
}

// UpdateLastUsed updates the last_used_at timestamp
func (m *TokenModelV2) UpdateLastUsed(tokenID int64) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE tokens SET last_used_at = ?
		WHERE id = ?
	`, time.Now(), tokenID)
	return err
}

// QueueLastUsed coalesces an authenticated token activity write until the
// database hot-counter flusher runs.
func (m *TokenModelV2) QueueLastUsed(tokenID int64) error {
	db := m.getDB()
	query := `UPDATE tokens SET last_used_at = ? WHERE id = ?`
	if !db.IsSQLite() {
		_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, query, sqlTimestamp(time.Now()), tokenID)
		return err
	}
	return database.QueueHotCounterUpdate(db, fmt.Sprintf("token:%d", tokenID), query, sqlTimestamp(time.Now()), tokenID)
}

// ListTokens lists all tokens for an owner per AI.md requirements
func (m *TokenModelV2) ListTokens(ownerType string, ownerID int64) ([]*Token, error) {
	if ownerType != OwnerTypeUser && ownerType != OwnerTypeAdmin {
		return nil, fmt.Errorf("owner type %s is not supported", ownerType)
	}

	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, owner_id, name, token_prefix, token_last4, scope, expires_at, last_used_at, created_at
		FROM tokens
		WHERE owner_type = ? AND owner_id = ?
		ORDER BY created_at DESC
	`, ownerType, ownerID)

	if err != nil {
		return nil, err
	}
	defer closeRows(rows)

	var tokens []*Token
	for rows.Next() {
		var t Token
		var expiresAt sql.NullTime
		var lastUsedAt sql.NullTime
		var name sql.NullString
		var scopes sql.NullString

		err := rows.Scan(
			&t.ID, &t.OwnerID, &name, &t.TokenPrefix, &t.TokenLast4,
			&scopes, &expiresAt, &lastUsedAt, &t.CreatedAt,
		)
		if err != nil {
			return nil, err
		}

		t.OwnerType = ownerType
		t.IsLoginToken = isLoginTokenName(name.String)
		t.Name = name.String
		if t.IsLoginToken {
			t.Name = "login"
		}
		t.Scope = scopes.String
		t.TokenMasked = MaskToken(t.TokenPrefix, t.TokenLast4)

		if expiresAt.Valid {
			t.ExpiresAt = &expiresAt.Time
		}
		if lastUsedAt.Valid {
			t.LastUsedAt = &lastUsedAt.Time
		}

		tokens = append(tokens, &t)
	}

	return tokens, nil
}

// DeleteToken deletes a token per AI.md requirements
func (m *TokenModelV2) DeleteToken(id int64, ownerType string, ownerID int64) error {
	if ownerType != OwnerTypeUser && ownerType != OwnerTypeAdmin {
		return fmt.Errorf("owner type %s is not supported", ownerType)
	}

	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		DELETE FROM tokens
		WHERE id = ? AND owner_type = ? AND owner_id = ?
	`, id, ownerType, ownerID)

	if err != nil {
		return err
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}

	if rows == 0 {
		return fmt.Errorf("token not found or access denied")
	}

	return nil
}

// DeleteTokenByValue revokes a one-time login token without exposing its ID in
// the public login response.
func (m *TokenModelV2) DeleteTokenByValue(value, ownerType string, ownerID int64) error {
	if ownerType != OwnerTypeUser && ownerType != OwnerTypeAdmin {
		return fmt.Errorf("owner type %s is not supported", ownerType)
	}
	if strings.TrimSpace(value) == "" || ownerID <= 0 {
		return fmt.Errorf("invalid token owner or value")
	}
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		DELETE FROM tokens WHERE token_hash = ? AND owner_type = ? AND owner_id = ?
	`, HashToken(value), ownerType, ownerID)
	if err != nil {
		return fmt.Errorf("delete login token: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check deleted login token: %w", err)
	}
	if rows == 0 {
		return fmt.Errorf("token not found or access denied")
	}
	return nil
}

// RotateToken generates a new token value while keeping settings per AI.md requirements
func (m *TokenModelV2) RotateToken(id int64, ownerType string, ownerID int64) (*Token, error) {
	if ownerType != OwnerTypeUser && ownerType != OwnerTypeAdmin {
		return nil, fmt.Errorf("owner type %s is not supported", ownerType)
	}

	var existing Token
	var expiresAt sql.NullTime
	var name sql.NullString
	var scopes sql.NullString
	fullToken, err := GenerateTokenWithPrefix(ownerTokenPrefix(ownerType))
	if err != nil {
		return nil, fmt.Errorf("failed to generate token: %w", err)
	}

	tokenHash := HashToken(fullToken)
	tokenPrefix := GetTokenPrefix(fullToken)
	tokenLast4 := GetTokenLast4(fullToken)

	err = database.WithTransaction(context.Background(), m.getDB(), func(tx *sql.Tx) error {
		if err := tx.QueryRow(`
			SELECT id, owner_id, name, scope, expires_at, created_at
			FROM tokens
			WHERE id = ? AND owner_type = ? AND owner_id = ?
		`, id, ownerType, ownerID).Scan(
			&existing.ID, &existing.OwnerID, &name, &scopes, &expiresAt, &existing.CreatedAt,
		); err != nil {
			if err == sql.ErrNoRows {
				return fmt.Errorf("token not found")
			}
			return err
		}
		result, err := tx.Exec(`
			UPDATE tokens
			SET token_hash = ?, token_prefix = ?, token_last4 = ?, last_used_at = NULL
			WHERE id = ? AND owner_type = ? AND owner_id = ?
		`, tokenHash, tokenPrefix, tokenLast4, id, ownerType, ownerID)
		if err != nil {
			return fmt.Errorf("failed to update token: %w", err)
		}
		if affected, err := result.RowsAffected(); err != nil {
			return err
		} else if affected != 1 {
			return fmt.Errorf("token not found")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	existing.OwnerType = ownerType
	existing.IsLoginToken = isLoginTokenName(name.String)
	existing.Name = name.String
	if existing.IsLoginToken {
		existing.Name = "login"
	}
	existing.Scope = scopes.String

	// Return updated token with full token value
	existing.TokenHash = tokenHash
	existing.TokenPrefix = tokenPrefix
	existing.TokenLast4 = tokenLast4
	existing.TokenMasked = MaskToken(tokenPrefix, tokenLast4)
	existing.Token = fullToken
	existing.LastUsedAt = nil

	if expiresAt.Valid {
		existing.ExpiresAt = &expiresAt.Time
	}

	return &existing, nil
}

// ownerTokenPrefix returns the token prefix for an owner type (AI.md requirements):
// adm_ for admins, usr_ for users.
func ownerTokenPrefix(ownerType string) string {
	if ownerType == OwnerTypeAdmin {
		return PrefixAdmin
	}
	return PrefixUser
}
