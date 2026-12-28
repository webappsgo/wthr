package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
)

// DeleteUserAccount removes a user and all dependent data in one transaction.
func DeleteUserAccount(ctx context.Context, store *Store, id int64) error {
	if store == nil || id <= 0 {
		return errors.New("a user database and positive user ID are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return WithTransaction(ctx, store, func(tx *sql.Tx) error {
		queries := []struct {
			query string
			args  []any
		}{
			{`DELETE FROM account_login_attempts WHERE account_kind = 'user' AND account_id = ?`, []any{id}},
			{`DELETE FROM login_failures WHERE account_kind = 'user' AND account_id = ?`, []any{id}},
			{`DELETE FROM account_locks WHERE account_kind = 'user' AND account_id = ?`, []any{id}},
			{`DELETE FROM user_activity WHERE user_id = ?`, []any{id}},
			{`DELETE FROM user_activity_daily WHERE user_id = ?`, []any{id}},
			{`DELETE FROM user_api_daily_counts WHERE user_id = ?`, []any{id}},
			{`UPDATE user_invites SET invited_by = NULL WHERE invited_by = ?`, []any{id}},
			{`UPDATE user_invites SET used_by = NULL WHERE used_by = ?`, []any{id}},
			{`UPDATE invites SET used_by = NULL WHERE kind = 'user' AND used_by = ?`, []any{id}},
			{`DELETE FROM user_saml_sessions WHERE session_id IN (SELECT id FROM user_sessions WHERE user_id = ?)`, []any{id}},
			{`DELETE FROM user_sessions WHERE user_id = ?`, []any{id}},
			{`DELETE FROM user_security_locations WHERE user_id = ?`, []any{id}},
			{`DELETE FROM user_weather_alert_history WHERE user_id = ? OR location_id IN (SELECT id FROM user_saved_locations WHERE user_id = ?)`, []any{id, id}},
			{`DELETE FROM user_weather_alerts WHERE location_id IN (SELECT id FROM user_saved_locations WHERE user_id = ?)`, []any{id}},
			{`DELETE FROM user_saved_locations WHERE user_id = ?`, []any{id}},
			{`DELETE FROM user_notifications WHERE user_id = ?`, []any{id}},
			{`DELETE FROM user_notification_preferences WHERE user_id = ?`, []any{id}},
			{`DELETE FROM user_notification_channel_preferences WHERE user_id = ?`, []any{id}},
			{`DELETE FROM notification_subscriptions WHERE user_id = ?`, []any{id}},
			{`DELETE FROM recovery_keys WHERE user_id = ?`, []any{id}},
			{`DELETE FROM user_preferences WHERE user_id = ?`, []any{id}},
			{`DELETE FROM user_oidc_mappings WHERE user_id = ?`, []any{id}},
			{`DELETE FROM user_ldap_mappings WHERE user_id = ?`, []any{id}},
			{`DELETE FROM user_saml_mappings WHERE user_id = ?`, []any{id}},
			{`DELETE FROM email_verifications WHERE user_type = 'user' AND user_id = ?`, []any{id}},
			{`DELETE FROM password_resets WHERE user_id = ?`, []any{id}},
			{`DELETE FROM user_activity_log WHERE user_id = ?`, []any{id}},
			{`DELETE FROM passkeys WHERE user_type = 'user' AND user_id = ?`, []any{id}},
			{`DELETE FROM webauthn_users WHERE user_type = 'user' AND user_id = ?`, []any{id}},
			{`DELETE FROM totp_secrets WHERE user_type = 'user' AND user_id = ?`, []any{id}},
			{`DELETE FROM tokens WHERE owner_type = 'user' AND owner_id = ?`, []any{id}},
			{`DELETE FROM users WHERE id = ?`, []any{id}},
		}
		for _, item := range queries {
			if _, err := tx.ExecContext(ctx, item.query, item.args...); err != nil {
				return fmt.Errorf("delete user dependency: %w", err)
			}
		}
		return nil
	})
}

// DeleteUserSession removes a session's SAML metadata before its parent row.
func DeleteUserSession(ctx context.Context, tx *sql.Tx, id int64) error {
	if tx == nil || id <= 0 {
		return errors.New("a transaction and positive user session ID are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_saml_sessions WHERE session_id = ?`, id); err != nil {
		return fmt.Errorf("delete user SAML session metadata: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_sessions WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete user session: %w", err)
	}
	return nil
}

// DeleteAdminRows removes an admin and dependent user-database rows in order.
func DeleteAdminRows(ctx context.Context, tx *sql.Tx, id int64) error {
	if tx == nil || id <= 0 {
		return errors.New("a transaction and positive admin ID are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	queries := []struct {
		query string
		args  []any
	}{
		{`DELETE FROM account_login_attempts WHERE account_kind = 'admin' AND account_id = ?`, []any{id}},
		{`UPDATE admin_invites SET used_by = NULL WHERE used_by = ?`, []any{id}},
		{`DELETE FROM admin_invites WHERE invited_by = ?`, []any{id}},
		{`UPDATE invites SET used_by = NULL WHERE kind = 'server_admin' AND used_by = ?`, []any{id}},
		{`UPDATE invites SET created_by = NULL WHERE created_by = ?`, []any{id}},
		{`DELETE FROM admin_saml_mappings WHERE admin_id = ?`, []any{id}},
		{`DELETE FROM admin_external_mappings WHERE admin_id = ?`, []any{id}},
		{`DELETE FROM recovery_acknowledgements WHERE user_type = 'admin' AND user_id = ?`, []any{id}},
		{`DELETE FROM totp_secrets WHERE user_type = 'admin' AND user_id = ?`, []any{id}},
		{`DELETE FROM recovery_keys WHERE user_type = 'admin' AND user_id = ?`, []any{id}},
		{`DELETE FROM admin_notifications WHERE admin_id = ?`, []any{id}},
		{`DELETE FROM admin_notification_preferences WHERE admin_id = ?`, []any{id}},
		{`DELETE FROM admin_preferences WHERE admin_id = ?`, []any{id}},
		{`DELETE FROM email_verifications WHERE user_type = 'admin' AND user_id = ?`, []any{id}},
		{`DELETE FROM passkeys WHERE user_type = 'admin' AND user_id = ?`, []any{id}},
		{`DELETE FROM webauthn_users WHERE user_type = 'admin' AND user_id = ?`, []any{id}},
		{`DELETE FROM tokens WHERE owner_type = 'admin' AND owner_id = ?`, []any{id}},
		{`DELETE FROM admins WHERE id = ?`, []any{id}},
	}
	for _, item := range queries {
		if _, err := tx.ExecContext(ctx, item.query, item.args...); err != nil {
			return fmt.Errorf("delete admin dependency: %w", err)
		}
	}
	return nil
}

// DeleteAdminSessions removes server-database sessions and their SAML metadata.
func DeleteAdminSessions(ctx context.Context, store *Store, id int64) error {
	if store == nil || id <= 0 {
		return errors.New("a server database and positive admin ID are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return WithTransaction(ctx, store, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM admin_saml_sessions WHERE session_id IN (SELECT id FROM admin_sessions WHERE admin_id = ?)`, id); err != nil {
			return fmt.Errorf("delete admin SAML session metadata: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM admin_sessions WHERE admin_id = ?`, id); err != nil {
			return fmt.Errorf("delete admin sessions: %w", err)
		}
		return nil
	})
}

// DeleteAdminSessionByTokenHash removes one admin session and its SAML metadata.
func DeleteAdminSessionByTokenHash(ctx context.Context, store *Store, tokenHash string) error {
	if store == nil || tokenHash == "" {
		return errors.New("a server database and token hash are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return WithTransaction(ctx, store, func(tx *sql.Tx) error {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT id FROM admin_sessions WHERE token_hash = ?`, tokenHash).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("find admin session: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM admin_saml_sessions WHERE session_id = ?`, id); err != nil {
			return fmt.Errorf("delete admin SAML session metadata: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM admin_sessions WHERE id = ?`, id); err != nil {
			return fmt.Errorf("delete admin session: %w", err)
		}
		return nil
	})
}

// DeleteAdminSessionByID removes one admin session and its SAML metadata.
func DeleteAdminSessionByID(ctx context.Context, store *Store, id string) error {
	if store == nil || id == "" {
		return errors.New("a server database and admin session ID are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return WithTransaction(ctx, store, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM admin_saml_sessions WHERE session_id = ?`, id); err != nil {
			return fmt.Errorf("delete admin SAML session metadata: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM admin_sessions WHERE id = ?`, id); err != nil {
			return fmt.Errorf("delete admin session: %w", err)
		}
		return nil
	})
}

// DeleteUserSessionByID removes one user session and its dependent SAML row.
func DeleteUserSessionByID(ctx context.Context, store *Store, id int64) error {
	if store == nil || id <= 0 {
		return errors.New("a user database and positive user session ID are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return WithTransaction(ctx, store, func(tx *sql.Tx) error {
		return DeleteUserSession(ctx, tx, id)
	})
}

// DeleteUserSessionsForSAML deletes matching session metadata before sessions.
func DeleteUserSessionsForSAML(ctx context.Context, store *Store, provider, nameID string, indexes []string) error {
	if store == nil || provider == "" || nameID == "" {
		return errors.New("a user database, provider, and SAML NameID are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return WithTransaction(ctx, store, func(tx *sql.Tx) error {
		query := `SELECT session_id FROM user_saml_sessions WHERE provider_name = ? AND name_id = ?`
		args := []any{provider, nameID}
		if len(indexes) > 0 {
			placeholders := strings.TrimRight(strings.Repeat("?,", len(indexes)), ",")
			query += ` AND session_index IN (` + placeholders + `)`
			for _, index := range indexes {
				args = append(args, index)
			}
		}
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("find user SAML sessions: %w", err)
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan user SAML session: %w", err)
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("iterate user SAML sessions: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close user SAML sessions: %w", err)
		}
		if len(ids) == 0 {
			return nil
		}
		placeholders := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
		deleteArgs := make([]any, len(ids))
		for i, id := range ids {
			deleteArgs[i] = id
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_saml_sessions WHERE session_id IN (`+placeholders+`)`, deleteArgs...); err != nil {
			return fmt.Errorf("delete user SAML session metadata: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_sessions WHERE id IN (`+placeholders+`)`, deleteArgs...); err != nil {
			return fmt.Errorf("delete user SAML sessions: %w", err)
		}
		return nil
	})
}

// DeleteAdminSessionsForSAML deletes matching metadata before admin sessions.
func DeleteAdminSessionsForSAML(ctx context.Context, store *Store, provider, nameID string, indexes []string) error {
	if store == nil || provider == "" || nameID == "" {
		return errors.New("a server database, provider, and SAML NameID are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return WithTransaction(ctx, store, func(tx *sql.Tx) error {
		query := `SELECT session_id FROM admin_saml_sessions WHERE provider_name = ? AND name_id = ?`
		args := []any{provider, nameID}
		if len(indexes) > 0 {
			query += ` AND session_index IN (` + strings.TrimRight(strings.Repeat("?,", len(indexes)), ",") + `)`
			for _, index := range indexes {
				args = append(args, index)
			}
		}
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("find admin SAML sessions: %w", err)
		}
		var ids []any
		for rows.Next() {
			var id any
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan admin SAML session: %w", err)
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("iterate admin SAML sessions: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close admin SAML sessions: %w", err)
		}
		if len(ids) == 0 {
			return nil
		}
		placeholders := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
		args = make([]any, len(ids))
		copy(args, ids)
		if _, err := tx.ExecContext(ctx, `DELETE FROM admin_saml_sessions WHERE session_id IN (`+placeholders+`)`, args...); err != nil {
			return fmt.Errorf("delete admin SAML session metadata: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM admin_sessions WHERE id IN (`+placeholders+`)`, args...); err != nil {
			return fmt.Errorf("delete admin SAML sessions: %w", err)
		}
		return nil
	})
}

// DeleteUserSessionsBySAMLExternalID removes sessions for one identity mapping.
func DeleteUserSessionsBySAMLExternalID(ctx context.Context, store *Store, provider, externalID string) error {
	if store == nil || provider == "" || externalID == "" {
		return errors.New("a user database, provider, and external ID are required")
	}
	return deleteSessionsBySAMLExternalID(ctx, store, "user_saml_sessions", "user_sessions", provider, externalID)
}

// DeleteAdminSessionsBySAMLExternalID removes sessions for one identity mapping.
func DeleteAdminSessionsBySAMLExternalID(ctx context.Context, store *Store, provider, externalID string) error {
	if store == nil || provider == "" || externalID == "" {
		return errors.New("a server database, provider, and external ID are required")
	}
	return deleteSessionsBySAMLExternalID(ctx, store, "admin_saml_sessions", "admin_sessions", provider, externalID)
}

func deleteSessionsBySAMLExternalID(ctx context.Context, store *Store, metadataTable, sessionTable, provider, externalID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return WithTransaction(ctx, store, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT session_id FROM `+metadataTable+` WHERE provider_name = ? AND external_id = ?`, provider, externalID)
		if err != nil {
			return fmt.Errorf("find SAML sessions: %w", err)
		}
		var ids []any
		for rows.Next() {
			var id any
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan SAML session: %w", err)
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("iterate SAML sessions: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close SAML sessions: %w", err)
		}
		if len(ids) == 0 {
			return nil
		}
		placeholders := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
		args := make([]any, len(ids))
		copy(args, ids)
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+metadataTable+` WHERE session_id IN (`+placeholders+`)`, args...); err != nil {
			return fmt.Errorf("delete SAML session metadata: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+sessionTable+` WHERE id IN (`+placeholders+`)`, args...); err != nil {
			return fmt.Errorf("delete SAML sessions: %w", err)
		}
		return nil
	})
}

// DeleteUserSessionByTokenHash removes one session and its dependent metadata.
func DeleteUserSessionByTokenHash(ctx context.Context, store *Store, tokenHash string) error {
	if store == nil || tokenHash == "" {
		return errors.New("a user database and token hash are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return WithTransaction(ctx, store, func(tx *sql.Tx) error {
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM user_sessions WHERE token_hash = ?`, tokenHash).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("find user session by token hash: %w", err)
		}
		return DeleteUserSession(ctx, tx, id)
	})
}

// DeleteUserSessionsByUserID removes all sessions and their dependent metadata.
func DeleteUserSessionsByUserID(ctx context.Context, store *Store, userID int64) error {
	if store == nil || userID <= 0 {
		return errors.New("a user database and positive user ID are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return WithTransaction(ctx, store, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_saml_sessions WHERE session_id IN (SELECT id FROM user_sessions WHERE user_id = ?)`, userID); err != nil {
			return fmt.Errorf("delete user SAML session metadata: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id = ?`, userID); err != nil {
			return fmt.Errorf("delete user sessions: %w", err)
		}
		return nil
	})
}

// DeleteSavedLocation removes weather history and alerts before a location.
func DeleteSavedLocation(ctx context.Context, store *Store, id int64) error {
	if store == nil || id <= 0 {
		return errors.New("a user database and positive saved location ID are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return WithTransaction(ctx, store, func(tx *sql.Tx) error {
		for _, query := range []string{
			`DELETE FROM user_weather_alert_history WHERE location_id = ?`,
			`DELETE FROM user_weather_alerts WHERE location_id = ?`,
			`DELETE FROM user_saved_locations WHERE id = ?`,
		} {
			if _, err := tx.ExecContext(ctx, query, id); err != nil {
				return fmt.Errorf("delete saved location dependency: %w", err)
			}
		}
		return nil
	})
}

// DeleteExpiredUserSessions removes expired user sessions after their SAML rows.
func DeleteExpiredUserSessions(ctx context.Context, store *Store, cutoff time.Time) (int64, error) {
	return deleteExpiredSessions(ctx, store, "user_sessions", "user_saml_sessions", cutoff)
}

// DeleteExpiredAdminSessions removes expired admin sessions after their SAML rows.
func DeleteExpiredAdminSessions(ctx context.Context, store *Store, cutoff time.Time) (int64, error) {
	return deleteExpiredSessions(ctx, store, "admin_sessions", "admin_saml_sessions", cutoff)
}

func deleteExpiredSessions(ctx context.Context, store *Store, sessionTable, metadataTable string, cutoff time.Time) (int64, error) {
	if store == nil {
		return 0, errors.New("a session database is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var deleted int64
	err := WithTransaction(ctx, store, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, expires_at FROM `+sessionTable)
		if err != nil {
			return fmt.Errorf("read session expiry: %w", err)
		}
		var ids []any
		for rows.Next() {
			var id, expiresAt any
			if err := rows.Scan(&id, &expiresAt); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan session expiry: %w", err)
			}
			expires, ok := dbtime.ParseStoredTimestamp(expiresAt)
			if ok && expires.Before(cutoff) {
				ids = append(ids, dbtime.NormalizeScannedRowID(id))
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("iterate session expiry: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close session expiry rows: %w", err)
		}
		if len(ids) == 0 {
			return nil
		}
		placeholders := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+metadataTable+` WHERE session_id IN (`+placeholders+`)`, ids...); err != nil {
			return fmt.Errorf("delete expired session metadata: %w", err)
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM `+sessionTable+` WHERE id IN (`+placeholders+`)`, ids...)
		if err != nil {
			return fmt.Errorf("delete expired sessions: %w", err)
		}
		deleted, err = result.RowsAffected()
		return err
	})
	return deleted, err
}
