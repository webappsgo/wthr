package handler

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
)

func TestSaveBackupSettingsFormUsesPatchContract(t *testing.T) {
	t.Run("persists supported settings and redirects", func(t *testing.T) {
		_, request, response := adminAPIContextWithDB(t, http.MethodPost, "/server/administration/backup/settings", nil)
		form := url.Values{
			"backup.enabled":               {"false"},
			"backup.hourly_enabled":        {"on"},
			"backup.schedule":              {"0 3 * * *"},
			"backup.retention.max_backups": {"4"},
		}
		request.Body = io.NopCloser(strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		SaveBackupSettingsForm(response, request)
		assertAdminFormRedirect(t, response, "/server/administration/backup")

		for key, want := range map[string]string{
			"scheduler.backup_daily.enabled":      "false",
			"scheduler.backup_hourly.enabled":     "true",
			"scheduler.backup_daily.schedule":     "0 3 * * *",
			"server.backup.retention.max_backups": "4",
		} {
			got, exists, err := config.ReadSetting(key)
			if err != nil || !exists || fmt.Sprint(got) != want {
				t.Errorf("ReadSetting(%q) = (%#v, %t, %v), want (%#v, true, nil)", key, got, exists, err, want)
			}
		}
	})

	t.Run("re-renders invalid boolean without changing settings", func(t *testing.T) {
		previousRenderer := middleware.RenderHTML
		middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
			if name != "admin/admin_backup_enhanced.tmpl" || data["flash"] == nil {
				t.Errorf("refusal render template/data = %q / %#v", name, data)
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "Backup Management")
		}
		t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
		_, request, response := adminAPIContextWithDB(t, http.MethodPost, "/server/administration/backup/settings", nil)
		request.Body = io.NopCloser(strings.NewReader("backup.enabled=perhaps"))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		SaveBackupSettingsForm(response, request)
		if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "Backup Management") {
			t.Fatalf("invalid settings response = %d %s", response.Code, response.Body.String())
		}
		if _, exists, err := config.ReadSetting("scheduler.backup_daily.enabled"); err != nil || exists {
			t.Fatalf("invalid form changed the daily-backup setting: exists=%t err=%v", exists, err)
		}
	})
}

func TestBackupTestFormHandlesNoArchivesAndMissingArchive(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("BACKUP_DIR", filepath.Join(dataDir, "backup"))
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		if name != "admin/admin_backup_enhanced.tmpl" {
			t.Errorf("backup refusal template = %q", name)
		}
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	t.Run("no default archive", func(t *testing.T) {
		request := adminFormRequest("/server/administration/backup/test", url.Values{})
		response := httptest.NewRecorder()
		TestBackupForm(response, request)
		if response.Code != http.StatusNotFound {
			t.Fatalf("missing default archive status = %d, want 404", response.Code)
		}
	})

	t.Run("named archive is verified by the API handler", func(t *testing.T) {
		_, request, response := adminAPIContextWithDB(t, http.MethodPost, "/server/administration/backup/test", nil)
		form := url.Values{
			"backup_file": {"wthr_backup_2026-12-14.tar.gz"},
		}
		request.Body = io.NopCloser(strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		TestBackupForm(response, request)
		if response.Code != http.StatusNotFound {
			t.Fatalf("missing named archive status = %d, want 404", response.Code)
		}
	})
}

func TestDeleteBackupFormRequiresMatchingTypedID(t *testing.T) {
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("BACKUP_DIR", filepath.Join(dataDir, "backup"))
	request := adminFormRequest("/server/administration/backup/wthr_backup_2026-12-14.tar.gz/delete", url.Values{
		"confirm": {"different-name.tar.gz"},
	})
	request = withURLParam(request, "id", "wthr_backup_2026-12-14.tar.gz")
	response := httptest.NewRecorder()
	DeleteBackupForm(response, request)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("confirmation refusal status = %d, want 422", response.Code)
	}
}

func TestBackupSettingsForPageOmitsPasswordAndIncludesDerivedStatus(t *testing.T) {
	adminAPIContextWithDB(t, http.MethodGet, "/server/administration/backup", nil)
	settings := BackupSettingsForPage()
	if got, ok := settings["backup.encryption.enabled"].(bool); !ok || got {
		t.Fatalf("backup encryption status = %#v, want false when no password is set", settings["backup.encryption.enabled"])
	}
	if _, exists := settings["backup.encryption.password"]; exists {
		t.Fatal("backup page settings exposed the encryption password")
	}
	if settings["backup.retention.max_backups"] != 1 {
		t.Fatalf("default maximum backup count = %#v, want 1", settings["backup.retention.max_backups"])
	}
}
