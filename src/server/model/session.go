package model

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
)

// The timestamp helpers below are thin aliases over src/common/dbtime, the
// project's single source of truth for SQL timestamp formatting, parsing and
// comparison. They stay package-local so the many existing callers in this
// package keep reading naturally, and so package model never has to import
// package scheduler (scheduler depends on server/service, which depends on this
// package). dbtime imports only the standard library, so no cycle is possible.

// sqlTimestampLayout is the canonical "YYYY-MM-DD HH:MM:SS" layout SQLite's
// CURRENT_TIMESTAMP emits and that PostgreSQL/MySQL accept as a literal.
const sqlTimestampLayout = dbtime.SQLTimestampLayout

// sqlTimestamp renders t as canonical UTC text for binding into a query.
func sqlTimestamp(t time.Time) string {
	return dbtime.FormatSQLTimestamp(t)
}

// parseStoredTimestamp converts a value scanned from a DATETIME column into a
// UTC time.Time, reporting false for NULL and for layouts the project never
// writes.
func parseStoredTimestamp(value interface{}) (time.Time, bool) {
	return dbtime.ParseStoredTimestamp(value)
}

// isTimestampAfter reports whether a value scanned from a DATETIME column is
// strictly later than threshold, failing closed (false) for NULL and for
// layouts the project never writes.
func isTimestampAfter(value interface{}, threshold time.Time) bool {
	return dbtime.IsAfter(value, threshold)
}

// deleteRowsWithTimestampBefore deletes every row of table whose
// timestampColumn holds an instant earlier than cutoff (or equal to it when
// includeEqual is true), comparing in Go so mixed on-disk layouts and mixed
// timezones all resolve to the same absolute instant.
func deleteRowsWithTimestampBefore(store *database.Store, table, idColumn, timestampColumn string, cutoff time.Time, includeEqual bool) (int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutBulk)
	defer cancel()
	return dbtime.DeleteRowsWithTimestampBefore(ctx, store, table, idColumn, timestampColumn, cutoff, includeEqual)
}

// Session represents a user session.
// ID holds the raw bearer token (what the browser cookie contains).
// The token is never stored in plaintext — only its SHA-256 hash is persisted.
type Session struct {
	ID         string                 `json:"id"`
	UserID     int                    `json:"user_id"`
	Data       map[string]interface{} `json:"data,omitempty"`
	ExpiresAt  time.Time              `json:"expires_at"`
	CreatedAt  time.Time              `json:"created_at"`
	LastUsedAt time.Time              `json:"last_used_at"`
	Source     string                 `json:"source"`
}

// SessionModel handles session database operations
type SessionModel struct {
	Store  *database.Store
	testDB *sql.DB
}

// ShouldUpdateLastUsed reports whether a stored activity timestamp is old
// enough to queue another database write. The in-memory writer flushes at
// 30-second intervals, so this one-minute threshold bounds writes per row.
func ShouldUpdateLastUsed(lastUsed *time.Time, now time.Time) bool {
	return lastUsed == nil || !now.Before(lastUsed.Add(time.Minute))
}

// getDB returns the users.db handle this model was constructed with. The only
// table SessionModel touches (user_sessions) is declared in
// database.UsersSchema, so the injected handle is the correct database for
// every query below.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global users handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (m *SessionModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}

	return database.GetUsersStore()
}

// GenerateSessionID creates a cryptographically secure random session token.
// Returns the raw 32-byte value encoded as base64url; caller stores the hash.
func GenerateSessionID() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.URLEncoding.EncodeToString(b), nil
}

// hashToken returns the lower-hex SHA-256 digest of rawToken.
// This is the value stored in user_sessions.token_hash per IDEA.md security spec.
func hashToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

// CreateSession creates a new session for a user and returns a Session whose ID is
// the raw bearer token (for placing in the HttpOnly cookie). Only the SHA-256
// hash of the token is written to the database.
func (m *SessionModel) CreateSession(userID interface{}, sessionTimeout int) (*Session, error) {
	return m.CreateSessionWithSource(userID, sessionTimeout, "local")
}

// CreateUserLoginSession commits a regular user's session and login state together.
func (m *SessionModel) CreateUserLoginSession(userID int64, sessionTimeout int, source, ipAddress string) (*Session, error) {
	return m.CreateUserLoginSessionWithMetadata(userID, sessionTimeout, source, ipAddress, "")
}

func (m *SessionModel) CreateUserLoginSessionWithMetadata(userID int64, sessionTimeout int, source, ipAddress, userAgent string) (*Session, error) {
	if userID <= 0 || sessionTimeout <= 0 {
		return nil, fmt.Errorf("a positive user ID and session lifetime are required")
	}
	rawToken, err := GenerateSessionID()
	if err != nil {
		return nil, fmt.Errorf("failed to generate session ID: %w", err)
	}
	if source == "" {
		source = "local"
	}
	now := time.Now().UTC()
	expiresAt := now.Add(time.Duration(sessionTimeout) * time.Second)
	err = m.getDB().Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO user_sessions(user_id,token_hash,ip_address,user_agent,expires_at,created_at,last_used_at,source) VALUES(?,?,?,?,?,?,?,?)`, userID, hashToken(rawToken), ipAddress, userAgent, sqlTimestamp(expiresAt), sqlTimestamp(now), sqlTimestamp(now), source); err != nil {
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
		_, err := tx.ExecContext(context.Background(), `INSERT INTO user_activity(user_id,event_type,created_at,occurred_at,result) VALUES(?,?,?,?,?)`, userID, "login", now.Unix(), sqlTimestamp(now), "success")
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to commit user login session: %w", err)
	}
	return &Session{ID: rawToken, UserID: int(userID), ExpiresAt: expiresAt, CreatedAt: now, Source: source}, nil
}

func (m *SessionModel) CreateSessionWithSource(userID interface{}, sessionTimeout int, source string) (*Session, error) {
	var uid int64
	switch v := userID.(type) {
	case int:
		uid = int64(v)
	case int64:
		uid = v
	default:
		return nil, fmt.Errorf("invalid userID type")
	}

	rawToken, err := GenerateSessionID()
	if err != nil {
		return nil, fmt.Errorf("failed to generate session ID: %w", err)
	}

	expiresAt := time.Now().Add(time.Duration(sessionTimeout) * time.Second)
	now := time.Now()

	// expires_at and created_at are bound as canonical UTC text, the same layout
	// UserSessionModel.CreateSession and CURRENT_TIMESTAMP write into this table.
	// Binding a raw time.Time would store the local-zone time.Time.String() form,
	// which compares wrongly against every other writer's rows.
	if source == "" {
		source = "local"
	}
	_, err = database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		INSERT INTO user_sessions (token_hash, user_id, expires_at, created_at, source)
		VALUES (?, ?, ?, ?, ?)
	`, hashToken(rawToken), uid, sqlTimestamp(expiresAt), sqlTimestamp(now), source)

	if err != nil {
		return nil, fmt.Errorf("failed to create session: %w", err)
	}

	return &Session{
		ID:        rawToken,
		UserID:    int(uid),
		ExpiresAt: expiresAt,
		CreatedAt: now,
	}, nil
}

// GetByID retrieves a session by the raw bearer token from the cookie.
// The token is hashed before the DB lookup; ID in the returned Session holds
// the raw token so callers can use it for subsequent Delete/UpdateData calls.
func (m *SessionModel) GetByID(rawToken string) (*Session, error) {
	session := &Session{}
	var dataJSON sql.NullString

	// expires_at and created_at are scanned as raw driver values and resolved
	// with parseStoredTimestamp rather than scanned straight into time.Time.
	// user_sessions has several writers, and a row an older build wrote holds the
	// local-zone time.Time.String() text; database/sql cannot convert that to a
	// time.Time, so the lookup failed with a scan error instead of returning the
	// session.
	var storedExpiresAt interface{}
	var storedCreatedAt interface{}
	var storedLastUsedAt interface{}

	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
		SELECT token_hash, user_id, data, expires_at, created_at, last_used_at, source
		FROM user_sessions WHERE token_hash = ?
	`, hashToken(rawToken)).Scan(&session.ID, &session.UserID, &dataJSON, &storedExpiresAt, &storedCreatedAt, &storedLastUsedAt, &session.Source)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("session not found")
	}
	if err != nil {
		return nil, err
	}

	// Return the raw token as the session ID so callers can use it in cookies
	// and follow-up model calls without re-hashing.
	session.ID = rawToken

	if parsed, ok := parseStoredTimestamp(storedCreatedAt); ok {
		session.CreatedAt = parsed
	}
	if parsed, ok := parseStoredTimestamp(storedLastUsedAt); ok {
		session.LastUsedAt = parsed
	} else {
		session.LastUsedAt = session.CreatedAt
	}

	// Check if session is expired. An expires_at this project cannot parse fails
	// closed - the session is treated as expired and removed rather than granted
	// unlimited life.
	expiresAt, ok := parseStoredTimestamp(storedExpiresAt)
	if !ok || !time.Now().UTC().Before(expiresAt) {
		if delErr := m.DeleteSession(rawToken); delErr != nil {
			return nil, fmt.Errorf("session expired, cleanup failed: %w", delErr)
		}
		return nil, fmt.Errorf("session expired")
	}

	session.ExpiresAt = expiresAt

	// Parse optional session data.
	if dataJSON.Valid && dataJSON.String != "" {
		if err := json.Unmarshal([]byte(dataJSON.String), &session.Data); err != nil {
			return nil, fmt.Errorf("failed to parse session data: %w", err)
		}
	}

	return session, nil
}

// Touch records activity without extending the absolute session lifetime.
func (m *SessionModel) Touch(rawToken string) error {
	db := m.getDB()
	hash := hashToken(rawToken)
	query := `UPDATE user_sessions SET last_used_at = ? WHERE token_hash = ?`
	if !db.IsSQLite() {
		_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, query, sqlTimestamp(time.Now()), hash)
		return err
	}
	return database.QueueHotCounterUpdate(db, "user_session:"+hash, query, sqlTimestamp(time.Now()), hash)
}

// UpdateData stores arbitrary key-value data on the session (used for 2FA
// pending state). rawToken is the bearer token from the cookie.
func (m *SessionModel) UpdateData(rawToken string, data map[string]interface{}) error {
	dataJSON, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("failed to marshal session data: %w", err)
	}

	_, err = database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE user_sessions SET data = ?
		WHERE token_hash = ?
	`, string(dataJSON), hashToken(rawToken))
	return err
}

// UpdateOIDCIdentity stores validated identity claims used for back-channel logout.
func (m *SessionModel) UpdateOIDCIdentity(rawToken, sid, sub string) error {
	var storedSID any
	if sid != "" {
		storedSID = sid
	}
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite,
		`UPDATE user_sessions SET idp_sid = ?, idp_sub = ? WHERE token_hash = ? AND source LIKE 'oidc:%'`,
		storedSID, sub, hashToken(rawToken))
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated != 1 {
		return fmt.Errorf("OIDC user session identity was not stored")
	}
	return nil
}

// Extend pushes the session expiry forward by sessionTimeout seconds.
func (m *SessionModel) Extend(rawToken string, sessionTimeout int) error {
	expiresAt := time.Now().Add(time.Duration(sessionTimeout) * time.Second)

	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		UPDATE user_sessions SET expires_at = ?
		WHERE token_hash = ?
	`, sqlTimestamp(expiresAt), hashToken(rawToken))
	return err
}

// DeleteSession removes a single session by its raw bearer token.
func (m *SessionModel) DeleteSession(rawToken string) error {
	return database.DeleteUserSessionByTokenHash(context.Background(), m.getDB(), hashToken(rawToken))
}

// DeleteByUserID removes all sessions belonging to a user.
func (m *SessionModel) DeleteByUserID(userID int) error {
	return database.DeleteUserSessionsByUserID(context.Background(), m.getDB(), int64(userID))
}

// CleanupExpired removes sessions that have passed their expiry time.
// user_sessions.expires_at has more than one producer, so the expiry test runs
// in Go against a UTC cutoff instead of as an SQL text comparison - comparing
// mixed layouts lexicographically deleted sessions that had not expired. Rows
// whose expires_at is NULL or unparseable are left alone.
func (m *SessionModel) CleanupExpired() error {
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutBulk)
	defer cancel()
	_, err := database.DeleteExpiredUserSessions(ctx, m.getDB(), time.Now().UTC())
	return err
}
