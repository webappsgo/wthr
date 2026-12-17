package model

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

// APIToken represents an API token
// AI.md requirements: Never store plaintext tokens
type APIToken struct {
	ID           int            `json:"id"`
	UserID       int            `json:"user_id"`
	TokenPrefix  string         `json:"token_prefix"`
	TokenLast4   string         `json:"-"`
	TokenMasked  string         `json:"token_masked"`
	Name         string         `json:"name"`
	IsLoginToken bool           `json:"is_login_token,omitempty"`
	CreatedAt    time.Time      `json:"created_at"`
	LastUsedAt   *time.Time     `json:"last_used_at,omitempty"`
	ExpiresAt    sql.NullTime   `json:"expires_at,omitempty"`
	LastUsedIP   sql.NullString `json:"last_used_ip,omitempty"`
	// Token only populated on creation, never stored
	Token string `json:"token,omitempty"`
}

// TokenModel handles API token database operations
// AI.md requirements: Tokens stored as SHA-256 hash, never plaintext
type TokenModel struct {
	Store  *database.Store
	testDB *sql.DB
}

// getDB returns the users.db handle this model was constructed with. The only
// table TokenModel touches (tokens) is declared in database.UsersSchema,
// so the injected handle is the correct database for every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global users handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *TokenModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

// GenerateToken creates a cryptographically secure random token with usr_ prefix
// AI.md requirements: Format is usr_{32_alphanumeric}
func GenerateToken() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return "usr_" + hex.EncodeToString(bytes), nil
}

// HashUserToken creates SHA-256 hash per AI.md requirements (user tokens)
// Note: Uses HashToken from token_v2.go for consistency
func HashUserToken(token string) string {
	return HashToken(token)
}

// GetUserTokenPrefix returns first 8 chars for display per AI.md requirements
// Note: Uses GetTokenPrefix from token_v2.go for consistency
func GetUserTokenPrefix(token string) string {
	return GetTokenPrefix(token)
}

// CreateAPIToken creates a new API token for a user
// AI.md requirements: Store SHA-256 hash, return full token only once
func (m *TokenModel) CreateAPIToken(userID int, name string) (*APIToken, error) {
	token, err := GenerateToken()
	if err != nil {
		return nil, fmt.Errorf("failed to generate token: %w", err)
	}

	// Hash token for storage (NEVER store plaintext)
	tokenHash := HashUserToken(token)
	tokenPrefix := GetUserTokenPrefix(token)
	tokenLast4 := GetTokenLast4(token)

	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		INSERT INTO tokens (owner_type, owner_id, token_hash, token_prefix, token_last4, name, created_at)
		VALUES ('user', ?, ?, ?, ?, ?, ?)
	`, userID, tokenHash, tokenPrefix, tokenLast4, name, time.Now())

	if err != nil {
		return nil, fmt.Errorf("failed to create token: %w", err)
	}

	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}

	return &APIToken{
		ID:          int(id),
		UserID:      userID,
		TokenPrefix: tokenPrefix,
		TokenLast4:  tokenLast4,
		TokenMasked: MaskToken(tokenPrefix, tokenLast4),
		Name:        name,
		CreatedAt:   time.Now(),
		Token:       token,
	}, nil
}

// GetByToken retrieves a token by its value using SHA-256 hash lookup
// AI.md requirements: Query by hash, never store or query plaintext
func (m *TokenModel) GetByToken(token string) (*APIToken, error) {
	// Hash the provided token to look up
	tokenHash := HashUserToken(token)

	apiToken := &APIToken{}
	var lastUsed sql.NullTime
	var expiresAt sql.NullTime

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, owner_id, token_prefix, token_last4, name, created_at, last_used_at, expires_at
		FROM tokens WHERE owner_type = 'user' AND token_hash = ?
	`, tokenHash).Scan(&apiToken.ID, &apiToken.UserID, &apiToken.TokenPrefix, &apiToken.TokenLast4, &apiToken.Name,
		&apiToken.CreatedAt, &lastUsed, &expiresAt)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("token not found")
	}
	if err != nil {
		return nil, err
	}

	// An expired token must never authenticate a request. Rows with a NULL
	// expires_at never expire, per the AI.md requirements token schema.
	if expiresAt.Valid {
		apiToken.ExpiresAt = expiresAt
		if !time.Now().Before(expiresAt.Time) {
			return nil, fmt.Errorf("token expired")
		}
	}

	if lastUsed.Valid {
		apiToken.LastUsedAt = &lastUsed.Time
	}
	apiToken.TokenMasked = MaskToken(apiToken.TokenPrefix, apiToken.TokenLast4)

	return apiToken, nil
}

// GetByUserID retrieves all tokens for a user
func (m *TokenModel) GetByUserID(userID int) ([]*APIToken, error) {
	rows, err := database.QueryContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT id, owner_id, token_prefix, token_last4, name, created_at, last_used_at
		FROM tokens WHERE owner_type = 'user' AND owner_id = ?
		ORDER BY created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)

	var tokens []*APIToken
	for rows.Next() {
		token := &APIToken{}
		var lastUsed sql.NullTime
		err := rows.Scan(&token.ID, &token.UserID, &token.TokenPrefix, &token.TokenLast4, &token.Name, &token.CreatedAt, &lastUsed)
		if err != nil {
			return nil, err
		}
		if lastUsed.Valid {
			token.LastUsedAt = &lastUsed.Time
		}
		token.IsLoginToken = IsLoginTokenStorageName(token.Name)
		if token.IsLoginToken {
			token.Name = "login"
		}
		token.TokenMasked = MaskToken(token.TokenPrefix, token.TokenLast4)
		tokens = append(tokens, token)
	}

	return tokens, nil
}

// UpdateLastUsed updates the last_used_at timestamp
func (m *TokenModel) UpdateLastUsed(tokenID int) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE tokens SET last_used_at = ?
		WHERE id = ?
	`, time.Now(), tokenID)
	return err
}

// QueueLastUsed coalesces an authenticated token activity write until the
// database hot-counter flusher runs.
func (m *TokenModel) QueueLastUsed(tokenID int) error {
	db := m.getDB()
	query := `UPDATE tokens SET last_used_at = ? WHERE id = ?`
	if !db.IsSQLite() {
		_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, query, sqlTimestamp(time.Now()), tokenID)
		return err
	}
	return database.QueueHotCounterUpdate(db, fmt.Sprintf("token:%d", tokenID), query, sqlTimestamp(time.Now()), tokenID)
}

// DeleteAPIToken deletes a token
func (m *TokenModel) DeleteAPIToken(id int) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, "DELETE FROM tokens WHERE id = ? AND owner_type = 'user'", id)
	return err
}

// DeleteByUserID deletes all tokens for a user
func (m *TokenModel) DeleteByUserID(userID int) error {
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, "DELETE FROM tokens WHERE owner_type = 'user' AND owner_id = ?", userID)
	return err
}
