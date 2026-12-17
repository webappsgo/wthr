package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
)

var setupSteps = []string{"account", "token", "config", "security", "services"}

// SetupModel stores durable first-run progress with the pending admin account.
type SetupModel struct {
	Store  *database.Store
	testDB *sql.DB
}

func (m *SetupModel) getDB() *database.Store {
	if m.Store != nil {
		return m.Store
	}
	if m.testDB != nil {
		return database.NewStore(m.testDB)
	}
	return database.GetUsersStore()
}

// SetupProgress is the durable status of the wizard's required steps.
type SetupProgress struct {
	Account  string `json:"account"`
	Token    string `json:"token"`
	Config   string `json:"config"`
	Security string `json:"security"`
	Services string `json:"services"`
}

// Progress returns every required setup step, defaulting absent records to pending.
func (m *SetupModel) Progress() (SetupProgress, error) {
	progress := SetupProgress{Account: "pending", Token: "pending", Config: "pending", Security: "pending", Services: "pending"}
	for _, step := range setupSteps {
		var status string
		err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect,
			`SELECT status FROM setup_progress WHERE step = ?`, step).Scan(&status)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return SetupProgress{}, err
		}
		if err == nil {
			switch step {
			case "account":
				progress.Account = status
			case "token":
				progress.Token = status
			case "config":
				progress.Config = status
			case "security":
				progress.Security = status
			case "services":
				progress.Services = status
			}
		}
	}
	return progress, nil
}

// SecurityTwoFactorEnabled reports the persisted setup choice without exposing
// any credential material.
func (m *SetupModel) SecurityTwoFactorEnabled() (bool, error) {
	var value string
	err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect,
		`SELECT value FROM setup_progress WHERE step = 'security'`).Scan(&value)
	if err != nil {
		return false, err
	}
	var choices struct {
		TwoFactor bool `json:"two_factor"`
	}
	if err := json.Unmarshal([]byte(value), &choices); err != nil {
		return false, err
	}
	return choices.TwoFactor, nil
}

// RequireStepOrder rejects a step until its prerequisites have been saved.
func (m *SetupModel) RequireStepOrder(step string) error {
	progress, err := m.Progress()
	if err != nil {
		return err
	}
	for _, candidate := range setupSteps {
		if candidate == step {
			return nil
		}
		if progress.status(candidate) != "done" {
			return fmt.Errorf("setup step %s is pending", candidate)
		}
	}
	return fmt.Errorf("unknown setup step %s", step)
}

func (p SetupProgress) status(step string) string {
	switch step {
	case "account":
		return p.Account
	case "token":
		return p.Token
	case "config":
		return p.Config
	case "security":
		return p.Security
	case "services":
		return p.Services
	default:
		return "pending"
	}
}

// MarkStepDone persists a completed step; repeatable configuration steps can
// update their stored values before final completion.
func (m *SetupModel) MarkStepDone(step string) error {
	if !validSetupStep(step) {
		return fmt.Errorf("unknown setup step %q", step)
	}
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite,
		`INSERT INTO setup_progress (step, status, value, updated_at) VALUES (?, 'done', '{}', ?)
		 ON CONFLICT(step) DO UPDATE SET status = 'done', updated_at = excluded.updated_at`,
		step, dbtime.FormatSQLTimestamp(time.Now().UTC()))
	return err
}

// SaveStepValue persists non-secret choices with the step status. Secret values
// must remain in their canonical configuration or credential stores.
func (m *SetupModel) SaveStepValue(step, value string) error {
	if !validSetupStep(step) {
		return fmt.Errorf("unknown setup step %q", step)
	}
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite,
		`INSERT INTO setup_progress (step, status, value, updated_at) VALUES (?, 'done', ?, ?)
		 ON CONFLICT(step) DO UPDATE SET status = 'done', value = excluded.value, updated_at = excluded.updated_at`,
		step, value, dbtime.FormatSQLTimestamp(time.Now().UTC()))
	return err
}

// SavePendingStepValue persists a step's choices while its required work is pending.
func (m *SetupModel) SavePendingStepValue(step, value string) error {
	if !validSetupStep(step) {
		return fmt.Errorf("unknown setup step %q", step)
	}
	_, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite,
		`INSERT INTO setup_progress (step, status, value, updated_at) VALUES (?, 'pending', ?, ?)
		 ON CONFLICT(step) DO UPDATE SET status = 'pending', value = excluded.value, updated_at = excluded.updated_at`,
		step, value, dbtime.FormatSQLTimestamp(time.Now().UTC()))
	return err
}

// CompletePendingStep marks a step done while preserving its persisted choices.
func (m *SetupModel) CompletePendingStep(step string) error {
	if !validSetupStep(step) {
		return fmt.Errorf("unknown setup step %q", step)
	}
	result, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite,
		`UPDATE setup_progress SET status = 'done', updated_at = ? WHERE step = ? AND status = 'pending'`,
		dbtime.FormatSQLTimestamp(time.Now().UTC()), step)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("setup step %s is not pending", step)
	}
	return nil
}

// StorePendingAPIToken atomically rotates the primary setup token hash and its
// unacknowledged progress state.
func (m *SetupModel) StorePendingAPIToken(adminID int64, token string) error {
	if adminID <= 0 || token == "" {
		return errors.New("invalid pending setup API token")
	}
	db := m.getDB()
	return database.WithTransaction(context.Background(), db, func(tx *sql.Tx) error {
		var pending int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM admins WHERE id = ? AND is_super_admin = 1 AND is_active = 0`, adminID).Scan(&pending); err != nil {
			return err
		}
		if pending != 1 {
			return errors.New("pending primary administrator is unavailable")
		}
		now := dbtime.FormatSQLTimestamp(time.Now().UTC())
		if err := storeDefaultTokenInTx(tx, adminID, HashAPIToken(token), GetAPITokenPrefix(token), GetTokenLast4(token), now); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO setup_progress (step, status, value, updated_at)
			VALUES ('token', 'pending', '{"acknowledged":false}', ?)
			ON CONFLICT(step) DO UPDATE SET status = 'pending', value = excluded.value, updated_at = excluded.updated_at`, now)
		return err
	})
}

func validSetupStep(step string) bool {
	for _, candidate := range setupSteps {
		if candidate == step {
			return true
		}
	}
	return false
}

// AcknowledgeToken records that the one-time API token disclosure was received.
func (m *SetupModel) AcknowledgeToken() error {
	if err := m.RequireStepOrder("token"); err != nil {
		return err
	}
	return m.MarkStepDone("token")
}

// Complete atomically activates the pending primary admin and acknowledges the
// already disclosed API token. The setup token file is removed by the caller
// immediately after this commit; its presence remains the restart marker.
func (m *SetupModel) Complete() error {
	db := m.getDB()
	return database.WithTransaction(context.Background(), db, func(tx *sql.Tx) error {
		pending := make([]string, 0)
		for _, step := range setupSteps {
			var status string
			err := tx.QueryRow(`SELECT status FROM setup_progress WHERE step = ?`, step).Scan(&status)
			if errors.Is(err, sql.ErrNoRows) || err == nil && status != "done" {
				pending = append(pending, step)
			} else if err != nil {
				return err
			}
		}
		var tokenCount int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM tokens WHERE owner_type = 'admin' AND owner_id IN
			(SELECT id FROM admins WHERE is_super_admin = 1 AND is_active = 0) AND name = 'default' AND token_hash <> ''`).Scan(&tokenCount); err != nil {
			return err
		}
		if tokenCount != 1 && !containsString(pending, "token") {
			pending = append(pending, "token")
		}
		var securityValue string
		securityErr := tx.QueryRow(`SELECT value FROM setup_progress WHERE step = 'security'`).Scan(&securityValue)
		if errors.Is(securityErr, sql.ErrNoRows) {
			securityValue = "{}"
		} else if securityErr != nil {
			return securityErr
		}
		var security struct {
			TwoFactor bool `json:"two_factor"`
		}
		if err := json.Unmarshal([]byte(securityValue), &security); err != nil {
			return err
		}
		if security.TwoFactor {
			var activeTOTP int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM totp_secrets WHERE user_type = 'admin' AND user_id IN
				(SELECT id FROM admins WHERE is_super_admin = 1 AND is_active = 0) AND state = 'active'`).Scan(&activeTOTP); err != nil {
				return err
			}
			if activeTOTP != 1 && !containsString(pending, "security") {
				pending = append(pending, "security")
			}
		}
		if len(pending) > 0 {
			return fmt.Errorf("SETUP_STEP_ORDER: %s", strings.Join(pending, ", "))
		}
		result, err := tx.Exec(`UPDATE admins SET is_active = 1, updated_at = ? WHERE is_super_admin = 1 AND is_active = 0`, dbtime.FormatSQLTimestamp(time.Now().UTC()))
		if err != nil {
			return err
		}
		if count, countErr := result.RowsAffected(); countErr != nil || count != 1 {
			return errors.New("SETUP_STEP_ORDER: account")
		}
		return nil
	})
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
