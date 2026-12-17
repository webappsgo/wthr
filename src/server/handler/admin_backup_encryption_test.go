package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

func TestSaveBackupEncryptionPasswordRejectsMismatch(t *testing.T) {
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	r := httptest.NewRequest(http.MethodPost, "/server/administration/backup/password", strings.NewReader("password=one&confirm_password=two"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	SaveBackupEncryptionPassword(w, r)
	if w.Code != http.StatusUnprocessableEntity || w.Header().Get("Location") != "" {
		t.Fatalf("mismatched password response = %d location %q", w.Code, w.Header().Get("Location"))
	}
}

func TestBackupCurrentPasswordValidChecksTheAuthenticatedAdmin(t *testing.T) {
	h, _, _ := newAdminTestHandler(t)
	admin, err := (&model.AdminModel{Store: h.DB}).CreateAdminAccount("backup-admin", "backup@example.test", "correct-password", true)
	if err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	r := httptest.NewRequest(http.MethodPost, "/server/administration/backup", nil)
	r = r.WithContext(reqctx.SetValue(r.Context(), "admin_id", int(admin.ID)))
	if backupCurrentPasswordValid(r, "") || backupCurrentPasswordValid(r, "wrong-password") || !backupCurrentPasswordValid(r, "correct-password") {
		t.Fatal("backupCurrentPasswordValid returned an unexpected result for the authenticated admin")
	}
	if backupCurrentPasswordValid(httptest.NewRequest(http.MethodPost, "/", nil), "correct-password") {
		t.Fatal("backupCurrentPasswordValid accepted a request without an authenticated admin")
	}
}

func TestRemoveBackupEncryptionPasswordRejectsComplianceMode(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	admin, err := (&model.AdminModel{Store: storeForDB(usersDB)}).CreateAdminAccount("backup-compliance-admin", "backup-compliance@example.test", "correct-password", true)
	if err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Compliance.HIPAA = true
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	r := httptest.NewRequest(http.MethodPost, "/server/administration/backup/password/remove", strings.NewReader("current_password=correct-password"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r = r.WithContext(reqctx.SetValue(r.Context(), "admin_id", int(admin.ID)))
	w := httptest.NewRecorder()
	RemoveBackupEncryptionPassword(w, r)
	if w.Code != http.StatusConflict {
		t.Fatalf("RemoveBackupEncryptionPassword() = %d, want 409", w.Code)
	}
}
