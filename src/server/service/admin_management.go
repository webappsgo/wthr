package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

var (
	ErrAdminManagementUnavailable = errors.New("no such admin or not allowed")
	ErrAdminManagementReason      = errors.New("reason must contain 10 to 500 characters")
	ErrAdminManagementConfirm     = errors.New("username confirmation does not match")
	ErrAdminManagementTransition  = errors.New("admin state transition is not allowed")
)

type AdminManagementAudit func(AuditEvent) error

type AdminManagementService struct {
	UsersStore  *database.Store
	ServerStore *database.Store
	Audit       AdminManagementAudit
}

type AdminManagementResult struct {
	Username              string `json:"username"`
	Status                string `json:"status"`
	Changed               bool   `json:"changed"`
	ActiveSessionsRevoked int64  `json:"active_sessions_revoked"`
}

func NewAdminManagementService(usersStore, serverStore *database.Store, audit AdminManagementAudit) *AdminManagementService {
	return &AdminManagementService{UsersStore: usersStore, ServerStore: serverStore, Audit: audit}
}

func (s *AdminManagementService) Disable(ctx context.Context, actorID int64, actorUsername, username, reason, ip, userAgent, requestID string) (AdminManagementResult, error) {
	return s.changeState(ctx, "disable", actorID, actorUsername, username, reason, ip, userAgent, requestID)
}

func (s *AdminManagementService) Enable(ctx context.Context, actorID int64, actorUsername, username, reason, ip, userAgent, requestID string) (AdminManagementResult, error) {
	return s.changeState(ctx, "enable", actorID, actorUsername, username, reason, ip, userAgent, requestID)
}

func (s *AdminManagementService) changeState(ctx context.Context, action string, actorID int64, actorUsername, username, reason, ip, userAgent, requestID string) (AdminManagementResult, error) {
	if err := validateAdminManagementReason(reason); err != nil {
		return AdminManagementResult{}, err
	}
	started := time.Now()
	target, err := s.target(ctx, actorID, username)
	if err != nil {
		if errors.Is(err, ErrAdminManagementUnavailable) {
			padAdminManagementAvailability(started)
		}
		return AdminManagementResult{}, err
	}
	if target.ID == actorID || action == "disable" && target.IsSuperAdmin {
		padAdminManagementAvailability(started)
		return AdminManagementResult{}, ErrAdminManagementUnavailable
	}

	result := AdminManagementResult{Username: target.Username, Status: "active"}
	if !target.IsActive {
		result.Status = "disabled"
	}
	if action == "disable" {
		if target.IsActive {
			changed, err := database.ExecContext(ctx, s.UsersStore, database.TimeoutWrite,
				`UPDATE admins SET is_active = 0, updated_at = ? WHERE id = ? AND is_active = 1 AND (SELECT COUNT(*) FROM admins WHERE is_active = 1) > 1`, dbtime.FormatSQLTimestamp(time.Now().UTC()), target.ID)
			if err != nil {
				return AdminManagementResult{}, fmt.Errorf("disable admin: %w", err)
			}
			changedRows, err := changed.RowsAffected()
			if err != nil {
				return AdminManagementResult{}, fmt.Errorf("read disabled admin result: %w", err)
			}
			if changedRows == 1 {
				result.Changed = true
			} else {
				var isActive bool
				if err := database.QueryRowContext(ctx, s.UsersStore, database.TimeoutSimpleSelect,
					`SELECT is_active FROM admins WHERE id = ?`, target.ID).Scan(&isActive); err != nil {
					return AdminManagementResult{}, ErrAdminManagementUnavailable
				}
				if isActive {
					return AdminManagementResult{}, ErrAdminManagementTransition
				}
			}
		}
		result.Status = "disabled"
		res, err := database.ExecContext(ctx, s.UsersStore, database.TimeoutWrite,
			`DELETE FROM tokens WHERE owner_type = 'admin' AND owner_id = ?`, target.ID)
		if err != nil {
			return AdminManagementResult{}, fmt.Errorf("revoke admin API tokens: %w", err)
		}
		if _, err = res.RowsAffected(); err != nil {
			return AdminManagementResult{}, fmt.Errorf("count revoked admin API tokens: %w", err)
		}
		result.ActiveSessionsRevoked, err = countAdminSessions(ctx, s.ServerStore, target.ID)
		if err != nil {
			return AdminManagementResult{}, err
		}
		if err := database.DeleteAdminSessions(ctx, s.ServerStore, target.ID); err != nil {
			return AdminManagementResult{}, fmt.Errorf("revoke admin sessions: %w", err)
		}
	} else {
		if !target.IsActive {
			if _, err := database.ExecContext(ctx, s.UsersStore, database.TimeoutWrite,
				`UPDATE admins SET is_active = 1, updated_at = ? WHERE id = ? AND is_active = 0`, dbtime.FormatSQLTimestamp(time.Now().UTC()), target.ID); err != nil {
				return AdminManagementResult{}, fmt.Errorf("enable admin: %w", err)
			}
			result.Changed = true
		}
		result.Status = "active"
	}
	event := "admin.disabled"
	if action == "enable" {
		event = "admin.enabled"
	}
	if err := s.audit(AuditEvent{
		RequestID: requestID, Event: event, Category: "admin", Severity: "info",
		Actor:   Actor{Type: "admin", ID: actorUsername, IP: ip, UserAgent: userAgent},
		Target:  &Target{Type: "admin", ID: target.Username},
		Details: adminManagementAuditDetails(action, target.Username, actorUsername, result.Changed),
		Reason:  strings.TrimSpace(reason), Result: "success",
	}); err != nil {
		return result, fmt.Errorf("write admin management audit event: %w", err)
	}
	return result, nil
}

func (s *AdminManagementService) Delete(ctx context.Context, actorID int64, actorUsername, username, confirm, ip, userAgent, requestID string) error {
	started := time.Now()
	username = strings.TrimSpace(username)
	if confirm != username {
		return ErrAdminManagementConfirm
	}
	target, err := s.target(ctx, actorID, username)
	if err != nil || target.ID == actorID || target.IsSuperAdmin {
		padAdminManagementAvailability(started)
		return ErrAdminManagementUnavailable
	}
	if err := (&model.AdminModel{Store: s.UsersStore}).DeleteAdminAccount(target.ID); err != nil {
		padAdminManagementAvailability(started)
		return ErrAdminManagementUnavailable
	}
	return s.audit(AuditEvent{
		RequestID: requestID, Event: "admin.deleted", Category: "admin", Severity: "info",
		Actor:   Actor{Type: "admin", ID: actorUsername, IP: ip, UserAgent: userAgent},
		Target:  &Target{Type: "admin", ID: target.Username},
		Details: map[string]interface{}{"username": target.Username, "deleted_by": actorUsername}, Result: "success",
	})
}

type adminManagementTarget struct {
	ID           int64
	Username     string
	IsSuperAdmin bool
	IsActive     bool
}

func (s *AdminManagementService) target(ctx context.Context, actorID int64, username string) (adminManagementTarget, error) {
	var target adminManagementTarget
	if actorID <= 0 || s.UsersStore == nil || strings.TrimSpace(username) == "" {
		return target, ErrAdminManagementUnavailable
	}
	username = strings.TrimSpace(username)
	if err := util.ValidateAdminUsername(username); err != nil {
		return target, ErrAdminManagementUnavailable
	}
	err := database.QueryRowContext(ctx, s.UsersStore, database.TimeoutSimpleSelect,
		`SELECT id, username, is_super_admin, is_active FROM admins WHERE username = ?`, username).Scan(&target.ID, &target.Username, &target.IsSuperAdmin, &target.IsActive)
	if errors.Is(err, sql.ErrNoRows) {
		return target, ErrAdminManagementUnavailable
	}
	if err != nil {
		return target, fmt.Errorf("lookup admin management target: %w", err)
	}
	return target, nil
}

func adminManagementAuditDetails(action, username, actorUsername string, changed bool) map[string]interface{} {
	details := map[string]interface{}{"username": username, "changed": changed}
	if action == "disable" {
		details["disabled_by"] = actorUsername
	} else {
		details["enabled_by"] = actorUsername
	}
	return details
}

func (s *AdminManagementService) audit(event AuditEvent) error {
	if s.Audit == nil {
		return errors.New("admin management audit logger unavailable")
	}
	return s.Audit(event)
}

func validateAdminManagementReason(reason string) error {
	reason = strings.TrimSpace(reason)
	length := utf8.RuneCountInString(reason)
	if length < 10 || length > 500 {
		return ErrAdminManagementReason
	}
	return nil
}

func padAdminManagementAvailability(started time.Time) {
	const minimumResponseTime = 100 * time.Millisecond
	if remaining := minimumResponseTime - time.Since(started); remaining > 0 {
		time.Sleep(remaining)
	}
}

func countAdminSessions(ctx context.Context, store *database.Store, adminID int64) (int64, error) {
	if store == nil {
		return 0, errors.New("server database unavailable")
	}
	rows, err := database.QueryContext(ctx, store, database.TimeoutBulk,
		`SELECT expires_at FROM admin_sessions WHERE admin_id = ?`, adminID)
	if err != nil {
		return 0, fmt.Errorf("count admin sessions: %w", err)
	}
	now := time.Now().UTC()
	var count int64
	for rows.Next() {
		var storedExpiry interface{}
		if err := rows.Scan(&storedExpiry); err != nil {
			return 0, errors.Join(fmt.Errorf("read admin session expiry: %w", err), rows.Close())
		}
		if expires, ok := dbtime.ParseStoredTimestamp(storedExpiry); ok && expires.After(now) {
			count++
		}
	}
	if err := rows.Err(); err != nil {
		return 0, errors.Join(fmt.Errorf("read admin session expiries: %w", err), rows.Close())
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("close admin session expiries: %w", err)
	}
	return count, nil
}
