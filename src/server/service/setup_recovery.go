package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

var ErrSetupRecoveryOrder = errors.New("setup recovery is not pending")

type SetupRecoveryService struct {
	UsersDB  *database.Store
	ServerDB *database.Store
	Audit    *AuditLogger
}

func (s *SetupRecoveryService) RecoverPrimaryCredentials(ctx context.Context, configDir, password, clientIP string) (string, error) {
	if s == nil || s.UsersDB == nil || s.ServerDB == nil || s.Audit == nil {
		return "", errors.New("setup recovery dependencies are unavailable")
	}
	scope, err := util.SetupTokenRecoveryScope(configDir)
	if err != nil || scope != "credentials" {
		return "", ErrSetupRecoveryOrder
	}
	if err := model.ValidatePassword(password); err != nil {
		return "", err
	}
	profileToken, err := model.GenerateAPIToken()
	if err != nil {
		return "", fmt.Errorf("generate profile token: %w", err)
	}
	now := time.Now().UTC()
	adminID := int64(0)
	err = database.WithTransaction(ctx, s.UsersDB, func(tx *sql.Tx) error {
		var currentHash string
		if err := tx.QueryRowContext(ctx, `SELECT id, password_hash FROM admins WHERE is_super_admin = 1 AND is_active = 1 ORDER BY id LIMIT 1`).Scan(&adminID, &currentHash); err != nil {
			return fmt.Errorf("load primary administrator: %w", err)
		}
		matches, err := model.VerifyPassword(password, currentHash)
		if err != nil {
			return fmt.Errorf("verify current administrator password: %w", err)
		}
		if !matches {
			if err := model.ValidateNewPasswordTx(tx, "admin", adminID, password, currentHash); err != nil {
				return err
			}
			passwordHash, err := model.HashPassword(password)
			if err != nil {
				return fmt.Errorf("hash administrator password: %w", err)
			}
			result, err := tx.ExecContext(ctx, `UPDATE admins SET password_hash = ?, password_changed_at = ?, must_change_password = 0, updated_at = ? WHERE id = ? AND is_super_admin = 1 AND is_active = 1`, passwordHash, now, now, adminID)
			if err != nil {
				return fmt.Errorf("replace administrator password: %w", err)
			}
			changed, err := result.RowsAffected()
			if err != nil || changed != 1 {
				return errors.New("primary administrator is unavailable")
			}
			if err := model.RecordPasswordHistory(tx, "admin", adminID, passwordHash, now); err != nil {
				return fmt.Errorf("record administrator password history: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM tokens WHERE owner_type = 'admin' AND owner_id = ? AND name = 'profile'`, adminID); err != nil {
			return fmt.Errorf("revoke administrator profile tokens: %w", err)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO tokens (owner_type, owner_id, name, token_hash, token_prefix, token_last4, scope, created_at) VALUES ('admin', ?, 'profile', ?, ?, ?, 'global', ?)`, adminID, model.HashAPIToken(profileToken), model.GetAPITokenPrefix(profileToken), model.GetTokenLast4(profileToken), now)
		if err != nil {
			return fmt.Errorf("store replacement profile token: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if err := (&model.AdminSessionModel{Store: s.ServerDB}).DeleteAllSessionsForAdmin(adminID); err != nil {
		return "", fmt.Errorf("revoke primary administrator sessions: %w", err)
	}
	replacedRestore, err := util.SetupTokenReplacedRestore(configDir)
	if err != nil {
		return "", fmt.Errorf("read credentials recovery metadata: %w", err)
	}
	recoveryRef, err := util.SetupTokenRecoveryReference(configDir)
	if err != nil {
		return "", fmt.Errorf("read credentials recovery reference: %w", err)
	}
	details := map[string]interface{}{"recovery_ref": recoveryRef}
	if err := s.Audit.LogSuccess("admin.credentials_recovered", "authentication", "system", "primary_admin", clientIP, details); err != nil {
		return "", fmt.Errorf("record credential recovery audit event: %w", err)
	}
	if replacedRestore {
		if err := s.Audit.LogSuccess("admin.restore_verified", "authentication", "system", "primary_admin", clientIP, details); err != nil {
			return "", fmt.Errorf("record restore verification audit event: %w", err)
		}
	}
	if err := util.DeleteSetupToken(configDir); err != nil {
		return "", fmt.Errorf("remove credentials recovery marker: %w", err)
	}
	return profileToken, nil
}

func (s *SetupRecoveryService) ResetPrimaryMFA(ctx context.Context, clientIP string) error {
	if s == nil || s.UsersDB == nil || s.Audit == nil {
		return errors.New("setup recovery dependencies are unavailable")
	}
	var username string
	if err := database.QueryRowContext(ctx, s.UsersDB, database.TimeoutSimpleSelect,
		`SELECT username FROM admins WHERE is_super_admin=1 AND is_active=1 ORDER BY id LIMIT 1`).Scan(&username); err != nil {
		return fmt.Errorf("find primary administrator for MFA recovery: %w", err)
	}
	if _, err := model.ResetPrimaryAdminMFA(ctx, s.UsersDB); err != nil {
		return fmt.Errorf("reset primary administrator MFA: %w", err)
	}
	if err := s.Audit.LogSuccess("admin.mfa_recovered", "authentication", "system", "root", clientIP, map[string]interface{}{"username": username}); err != nil {
		return fmt.Errorf("record MFA recovery audit event: %w", err)
	}
	return nil
}
