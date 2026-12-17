package model

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

var ErrPartialSessionInvalid = errors.New("partial session is invalid or expired")

type PartialSession struct {
	ID        int64
	OwnerType string
	OwnerID   int64
	Source    string
	CreatedAt time.Time
	ExpiresAt time.Time
	Token     string
}

type PartialSessionModel struct {
	Store *database.Store
}

func (m *PartialSessionModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	return database.GetUsersStore()
}

func (m *PartialSessionModel) Create(ownerType string, ownerID int64, ttl time.Duration, source string) (*PartialSession, error) {
	if (ownerType != OwnerTypeAdmin && ownerType != OwnerTypeUser) || ownerID <= 0 || ttl < time.Minute || ttl > 15*time.Minute {
		return nil, fmt.Errorf("invalid partial session properties")
	}
	if source == "" {
		source = "local"
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("generate partial session token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(secret)
	now := time.Now().UTC()
	expiresAt := now.Add(ttl)
	if _, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite,
		`DELETE FROM partial_sessions WHERE expires_at <= ?`, sqlTimestamp(now)); err != nil {
		return nil, fmt.Errorf("remove expired partial sessions: %w", err)
	}
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, `
		INSERT INTO partial_sessions (token_hash, owner_type, owner_id, source, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, HashToken(token), ownerType, ownerID, source, sqlTimestamp(now), sqlTimestamp(expiresAt))
	if err != nil {
		return nil, fmt.Errorf("store partial session: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("read partial session id: %w", err)
	}
	return &PartialSession{ID: id, OwnerType: ownerType, OwnerID: ownerID, Source: source, CreatedAt: now, ExpiresAt: expiresAt, Token: token}, nil
}

func (m *PartialSessionModel) Get(token string) (*PartialSession, error) {
	return m.lookup(token, false)
}

func (m *PartialSessionModel) Consume(token string) (*PartialSession, error) {
	return m.lookup(token, true)
}

func (m *PartialSessionModel) lookup(token string, consume bool) (*PartialSession, error) {
	if token == "" {
		return nil, ErrPartialSessionInvalid
	}
	var session PartialSession
	var createdAt, expiresAt any
	query := func(tx *sql.Tx) error {
		if err := tx.QueryRow(`
			SELECT id, owner_type, owner_id, source, created_at, expires_at
			FROM partial_sessions WHERE token_hash = ?
		`, HashToken(token)).Scan(&session.ID, &session.OwnerType, &session.OwnerID, &session.Source, &createdAt, &expiresAt); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrPartialSessionInvalid
			}
			return err
		}
		created, createdOK := parseStoredTimestamp(createdAt)
		expires, expiresOK := parseStoredTimestamp(expiresAt)
		if !createdOK || !expiresOK || !expires.After(time.Now().UTC()) {
			return ErrPartialSessionInvalid
		}
		session.CreatedAt = created
		session.ExpiresAt = expires
		if consume {
			result, err := tx.Exec(`DELETE FROM partial_sessions WHERE id = ? AND token_hash = ?`, session.ID, HashToken(token))
			if err != nil {
				return err
			}
			count, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if count != 1 {
				return ErrPartialSessionInvalid
			}
		}
		return nil
	}
	if consume {
		ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutWrite)
		defer cancel()
		if err := database.WithTransaction(ctx, m.getDB(), query); err != nil {
			if errors.Is(err, ErrPartialSessionInvalid) {
				return nil, err
			}
			return nil, fmt.Errorf("consume partial session: %w", err)
		}
	} else {
		if err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, `
			SELECT id, owner_type, owner_id, source, created_at, expires_at
			FROM partial_sessions WHERE token_hash = ?
		`, HashToken(token)).Scan(&session.ID, &session.OwnerType, &session.OwnerID, &session.Source, &createdAt, &expiresAt); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrPartialSessionInvalid
			}
			return nil, err
		}
		var createdOK, expiresOK bool
		session.CreatedAt, createdOK = parseStoredTimestamp(createdAt)
		session.ExpiresAt, expiresOK = parseStoredTimestamp(expiresAt)
		if !createdOK || !expiresOK || !session.ExpiresAt.After(time.Now().UTC()) {
			return nil, ErrPartialSessionInvalid
		}
	}
	return &session, nil
}
