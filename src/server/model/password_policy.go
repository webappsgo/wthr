package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
)

type passwordPolicyError struct {
	message string
}

func (e passwordPolicyError) Error() string { return e.message }

func passwordPolicyFailure(message string) error {
	return passwordPolicyError{message: message}
}

// IsPasswordPolicyError reports whether err is a policy or password-history
// rejection rather than a storage or hashing failure.
func IsPasswordPolicyError(err error) bool {
	var policyErr passwordPolicyError
	return errors.As(err, &policyErr)
}

// ValidatePassword enforces the current configured password policy.
func ValidatePassword(password string) error {
	if password != strings.TrimSpace(password) {
		return passwordPolicyFailure("password cannot start or end with whitespace")
	}
	policy := config.CurrentPasswordPolicy()
	if len([]rune(password)) < policy.MinLength {
		return passwordPolicyFailure(fmt.Sprintf("password must contain at least %d characters", policy.MinLength))
	}
	var upper, lower, number, special bool
	for _, char := range password {
		switch {
		case unicode.IsUpper(char):
			upper = true
		case unicode.IsLower(char):
			lower = true
		case unicode.IsNumber(char):
			number = true
		case !unicode.IsLetter(char) && !unicode.IsNumber(char):
			special = true
		}
	}
	if policy.RequireUppercase && !upper {
		return passwordPolicyFailure("password must contain an uppercase letter")
	}
	if policy.RequireLowercase && !lower {
		return passwordPolicyFailure("password must contain a lowercase letter")
	}
	if policy.RequireNumber && !number {
		return passwordPolicyFailure("password must contain a number")
	}
	if policy.RequireSpecial && !special {
		return passwordPolicyFailure("password must contain a special character")
	}
	return nil
}

// PasswordChangeRequired marks an account for a forced password change when
// its password has exceeded the effective maximum age.
func PasswordChangeRequired(store *database.Store, kind string, accountID int64, now time.Time) (bool, error) {
	if store == nil || accountID <= 0 || (kind != "admin" && kind != "user") {
		return false, errors.New("invalid password account")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	policy := config.CurrentPasswordPolicy()
	var required bool
	err := database.WithTransaction(context.Background(), store, func(tx *sql.Tx) error {
		table := "users"
		if kind == "admin" {
			table = "admins"
		}
		var changedAt interface{}
		if err := tx.QueryRow(`SELECT must_change_password, password_changed_at FROM `+table+` WHERE id = ?`, accountID).Scan(&required, &changedAt); err != nil {
			return fmt.Errorf("load password lifecycle: %w", err)
		}
		if required || policy.MaxAgeDays <= 0 {
			return nil
		}
		changed, ok := dbtime.ParseStoredTimestamp(changedAt)
		if ok && now.Before(changed.AddDate(0, 0, policy.MaxAgeDays)) {
			return nil
		}
		if _, err := tx.Exec(`UPDATE `+table+` SET must_change_password = 1 WHERE id = ?`, accountID); err != nil {
			return fmt.Errorf("require password change: %w", err)
		}
		required = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return required, nil
}

func validatePasswordHistoryTx(tx *sql.Tx, kind string, accountID int64, password string, historyCount int) error {
	rows, err := tx.Query(`SELECT hash FROM password_history WHERE account_kind = ? AND account_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`, kind, accountID, historyCount)
	if err != nil {
		return fmt.Errorf("read password history: %w", err)
	}
	var historyErr error
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			historyErr = fmt.Errorf("read password history: %w", err)
			break
		}
		matches, err := VerifyPassword(password, hash)
		if err != nil {
			historyErr = fmt.Errorf("verify password history: %w", err)
			break
		}
		if matches {
			historyErr = passwordPolicyFailure("Password was used recently")
			break
		}
	}
	if historyErr == nil {
		if err := rows.Err(); err != nil {
			historyErr = fmt.Errorf("read password history: %w", err)
		}
	}
	return errors.Join(historyErr, rows.Close())
}

// ValidateNewPasswordTx applies the configured policy and history check within
// the same account transaction that replaces the password.
func ValidateNewPasswordTx(tx *sql.Tx, kind string, accountID int64, password, currentHash string) error {
	if err := ValidatePassword(password); err != nil {
		return err
	}
	if kind != "admin" && kind != "user" {
		return errors.New("invalid password account kind")
	}
	if currentHash != "" {
		matches, err := VerifyPassword(password, currentHash)
		if err != nil {
			return fmt.Errorf("verify current password: %w", err)
		}
		if matches {
			return passwordPolicyFailure("Password was used recently")
		}
	}
	if accountID > 0 && config.CurrentPasswordPolicy().HistoryCount > 0 {
		return validatePasswordHistoryTx(tx, kind, accountID, password, config.CurrentPasswordPolicy().HistoryCount)
	}
	return nil
}

// RecordPasswordHistory appends a new hash and prunes old history rows in the
// same transaction as the account password write.
func RecordPasswordHistory(tx *sql.Tx, kind string, accountID int64, hash string, now time.Time) error {
	if tx == nil || (kind != "admin" && kind != "user") || accountID <= 0 || hash == "" {
		return errors.New("invalid password history record")
	}
	count := config.CurrentPasswordPolicy().HistoryCount
	if count == 0 {
		return nil
	}
	if _, err := tx.Exec(`INSERT INTO password_history (account_kind, account_id, hash, created_at) VALUES (?, ?, ?, ?)`, kind, accountID, hash, now.UTC().Unix()); err != nil {
		return fmt.Errorf("store password history: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM password_history WHERE account_kind = ? AND account_id = ? AND id NOT IN (SELECT id FROM password_history WHERE account_kind = ? AND account_id = ? ORDER BY created_at DESC, id DESC LIMIT ?)`, kind, accountID, kind, accountID, count); err != nil {
		return fmt.Errorf("prune password history: %w", err)
	}
	return nil
}
