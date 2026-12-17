package handler

import (
	"net/http"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

// SaveBackupEncryptionPassword stores a password for unattended scheduled backups.
func SaveBackupEncryptionPassword(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderBackupFormRefusal(w, r, http.StatusBadRequest)
		return
	}
	password := r.PostForm.Get("password")
	if password == "" || password != r.PostForm.Get("confirm_password") {
		renderBackupFormRefusal(w, r, http.StatusUnprocessableEntity)
		return
	}
	if !backupCurrentPasswordValid(r, r.PostForm.Get("current_password")) {
		renderBackupFormRefusal(w, r, http.StatusForbidden)
		return
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil || cfg.Server.Security.EncryptionKey == "" {
		renderBackupFormRefusal(w, r, http.StatusInternalServerError)
		return
	}
	sealed, err := util.EncryptAtRest(cfg.Server.Security.EncryptionKey, password)
	if err == nil {
		err = config.WriteBackupEncryptionPassword(sealed)
	}
	if err == nil {
		cfg.Server.Maintenance.Backup.Encryption.Enabled = true
		err = config.SaveConfig(cfg)
	}
	if err != nil {
		renderBackupFormRefusal(w, r, http.StatusInternalServerError)
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/backup"), "flash.settings_saved", "flash.settings_save_failed", nil)
}

// RemoveBackupEncryptionPassword removes the scheduled encryption secret only
// after reauthenticating the current admin and checking compliance mode.
func RemoveBackupEncryptionPassword(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderBackupFormRefusal(w, r, http.StatusBadRequest)
		return
	}
	if !backupCurrentPasswordValid(r, r.PostForm.Get("current_password")) {
		renderBackupFormRefusal(w, r, http.StatusForbidden)
		return
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		renderBackupFormRefusal(w, r, http.StatusInternalServerError)
		return
	}
	if cfg.Server.Compliance.Enabled() {
		renderBackupFormRefusalWithKey(w, r, http.StatusConflict, "admin.backup.compliance_required")
		return
	}
	if err := config.DeleteBackupEncryptionPassword(); err != nil {
		renderBackupFormRefusal(w, r, http.StatusInternalServerError)
		return
	}
	cfg.Server.Maintenance.Backup.Encryption.Enabled = false
	if err := config.SaveConfig(cfg); err != nil {
		renderBackupFormRefusal(w, r, http.StatusInternalServerError)
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/backup"), "flash.settings_saved", "flash.settings_save_failed", nil)
}

func backupCurrentPasswordValid(r *http.Request, password string) bool {
	if strings.TrimSpace(password) == "" {
		return false
	}
	adminID := AdminID(r)
	if adminID <= 0 {
		return false
	}
	admin, err := (&model.AdminModel{Store: database.GetUsersStore()}).GetByID(adminID)
	if err != nil || admin == nil {
		return false
	}
	valid, err := model.VerifyPassword(password, admin.PasswordHash)
	return err == nil && valid
}
