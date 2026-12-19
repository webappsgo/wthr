package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
)

type ExternalAdminTransitionResult struct {
	AdminFound     bool
	AdminWasActive bool
	AdminID        int64
	AdminUsername  string
	UserID         int64
}

func DemoteExternalAdmin(ctx context.Context, usersStore, serverStore *database.Store, source, externalID, provider, ip, userAgent string) (ExternalAdminTransitionResult, error) {
	var result ExternalAdminTransitionResult
	if usersStore == nil || serverStore == nil || source == "" || externalID == "" || provider == "" {
		return result, fmt.Errorf("external admin transition is unavailable")
	}
	err := database.QueryRowContext(ctx, usersStore, database.TimeoutSimpleSelect,
		`SELECT id,username,is_active FROM admins WHERE source=? AND external_id=?`, source, externalID).
		Scan(&result.AdminID, &result.AdminUsername, &result.AdminWasActive)
	if err == sql.ErrNoRows {
		return result, nil
	}
	if err != nil {
		return result, fmt.Errorf("find external administrator: %w", err)
	}
	result.AdminFound = true
	if result.AdminWasActive {
		if err := appendExternalAdminAudit(ctx, serverStore, "admin.demoted", result.AdminUsername, provider, ip, userAgent); err != nil {
			return result, err
		}
	}
	now := dbtime.FormatSQLTimestamp(time.Now().UTC())
	if err := usersStore.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE admins SET is_active=0,groups_json='[]',updated_at=? WHERE id=?`, now, result.AdminID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM tokens WHERE owner_type='admin' AND owner_id=?`, result.AdminID); err != nil {
			return err
		}
		var matchingUsers int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE source=? AND external_id=?`, source, externalID).Scan(&matchingUsers); err != nil {
			return err
		}
		if matchingUsers == 1 {
			if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE source=? AND external_id=?`, source, externalID).Scan(&result.UserID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return result, fmt.Errorf("demote external administrator: %w", err)
	}
	if err := database.DeleteAdminSessions(ctx, serverStore, result.AdminID); err != nil {
		return result, fmt.Errorf("revoke demoted administrator sessions: %w", err)
	}
	return result, nil
}

func EnableExternalAdmin(ctx context.Context, usersStore, serverStore *database.Store, adminID int64, source, externalID, provider, ip, userAgent string, groups []string) error {
	if usersStore == nil || serverStore == nil || adminID <= 0 || source == "" || externalID == "" || provider == "" {
		return fmt.Errorf("external admin transition is unavailable")
	}
	var username string
	var active bool
	var storedSource, storedExternalID string
	if err := database.QueryRowContext(ctx, usersStore, database.TimeoutSimpleSelect,
		`SELECT username,is_active,source,external_id FROM admins WHERE id=?`, adminID).
		Scan(&username, &active, &storedSource, &storedExternalID); err != nil {
		return fmt.Errorf("find external administrator: %w", err)
	}
	if storedSource != source || storedExternalID != externalID {
		return fmt.Errorf("external administrator identity does not match")
	}
	if active {
		return nil
	}
	if err := appendExternalAdminAudit(ctx, serverStore, "admin.enabled", username, provider, ip, userAgent); err != nil {
		return err
	}
	groupsJSON, err := json.Marshal(groups)
	if err != nil {
		return fmt.Errorf("encode external administrator groups: %w", err)
	}
	now := dbtime.FormatSQLTimestamp(time.Now().UTC())
	if err := usersStore.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE admins SET is_active=1,groups_json=?,last_sync_at=?,updated_at=? WHERE id=? AND is_active=0 AND source=? AND external_id=?`, string(groupsJSON), now, now, adminID, source, externalID)
		return err
	}); err != nil {
		return fmt.Errorf("enable external administrator: %w", err)
	}
	return nil
}

func appendExternalAdminAudit(ctx context.Context, serverStore *database.Store, event, username, provider, ip, userAgent string) error {
	details, err := json.Marshal(map[string]string{"username": username, "provider": provider})
	if err != nil {
		return fmt.Errorf("encode external admin audit details: %w", err)
	}
	_, err = database.ExecContext(ctx, serverStore, database.TimeoutWrite, `
		INSERT INTO audit_log (ulid,timestamp,actor_type,actor_id,action,resource_type,resource_id,details,ip_address,user_agent,source,status)
		VALUES (?,?, 'system', ?, ?, 'admin', ?, ?, ?, ?, 'external', 'success')
	`, ulid.Make().String(), dbtime.FormatSQLTimestamp(time.Now().UTC()), provider, event, username, string(details), ip, userAgent)
	if err != nil {
		return fmt.Errorf("append external admin audit event: %w", err)
	}
	return nil
}
