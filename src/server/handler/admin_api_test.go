package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

// adminAPIContextWithDB wires a request carrying a real *sql.DB stashed in
// the "db" request-context key, mirroring how the production router injects
// it (see src/main.go db middleware).
func adminAPIContextWithDB(t *testing.T, method, target string, body interface{}) (*sql.DB, *http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	db := newTestServerDB(t)
	// SettingsModel and several admin_api.go helpers read through the
	// package-level database.GetServerDB() accessor rather than the
	// struct's injected DB field, so the global dual-DB must be wired for
	// these tests to hit the same in-memory database the context carries.
	setGlobalTestDualDB(t, db, db)
	var r *http.Request
	var w *httptest.ResponseRecorder
	if body != nil {
		r, w = newTestRequestJSON(t, method, target, body)
	} else {
		r, w = newTestRequestPlain(method, target)
	}
	r = r.WithContext(reqctx.SetValue(r.Context(), "db", storeForDB(db)))
	return db, r, w
}

// newTestRequestJSON builds a request with a JSON-encoded body.
func newTestRequestJSON(t *testing.T, method, target string, body interface{}) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	var reader *strings.Reader
	if s, ok := body.(string); ok {
		reader = strings.NewReader(s)
	} else {
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = strings.NewReader(string(payload))
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, target, reader)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	return r, w
}

// newTestRequestPlain builds a request with no body.
func newTestRequestPlain(method, target string) (*http.Request, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, target, nil)
	r.Header.Set("Accept", "application/json")
	return r, w
}

// withURLParam attaches a chi URL param to the request context, mirroring
// how chi's router populates it for the real handler.
func withURLParam(r *http.Request, key, value string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(key, value)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

func TestSaveWebSettings(t *testing.T) {
	t.Run("saves mixed-type settings", func(t *testing.T) {
		_, r, w := adminAPIContextWithDB(t, http.MethodPost, "/admin/settings/web", map[string]interface{}{
			"branding.title":             "My Weather",
			"server.port":                float64(8080),
			"web.csp.enabled":            true,
			"geoip.content_restrictions": map[string]interface{}{"US": []string{"earthquake:us123"}},
		})
		SaveWebSettings(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("invalid JSON returns 400", func(t *testing.T) {
		r, w := newTestRequestJSON(t, http.MethodPost, "/admin/settings/web", "{bad")
		SaveWebSettings(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("missing db context returns 500", func(t *testing.T) {
		r, w := newTestRequestJSON(t, http.MethodPost, "/admin/settings/web", map[string]interface{}{"a": "b"})
		SaveWebSettings(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("config persistence error returns 500", func(t *testing.T) {
		_, r, w := adminAPIContextWithDB(t, http.MethodPost, "/admin/settings/web", map[string]interface{}{"web.cors": "https://example.test"})
		badConfigDir := t.TempDir()
		if err := os.Mkdir(filepath.Join(badConfigDir, "server.yml"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CONFIG_DIR", badConfigDir)
		SaveWebSettings(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestSaveSecuritySettings(t *testing.T) {
	t.Run("saves settings", func(t *testing.T) {
		_, r, w := adminAPIContextWithDB(t, http.MethodPost, "/admin/settings/security", map[string]interface{}{
			"security.mfa.enabled": true,
		})
		SaveSecuritySettings(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("invalid JSON returns 400", func(t *testing.T) {
		r, w := newTestRequestJSON(t, http.MethodPost, "/admin/settings/security", "{bad")
		SaveSecuritySettings(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("missing db context returns 500", func(t *testing.T) {
		r, w := newTestRequestJSON(t, http.MethodPost, "/admin/settings/security", map[string]interface{}{"a": "b"})
		SaveSecuritySettings(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestOptimizeDatabase(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		_, r, w := adminAPIContextWithDB(t, http.MethodPost, "/admin/db/optimize", nil)
		OptimizeDatabase(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("missing db context returns 500", func(t *testing.T) {
		r, w := newTestRequestPlain(http.MethodPost, "/admin/db/optimize")
		OptimizeDatabase(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("closed db returns 500", func(t *testing.T) {
		db, r, w := adminAPIContextWithDB(t, http.MethodPost, "/admin/db/optimize", nil)
		if err := db.Close(); err != nil {
			t.Fatalf("close test database: %v", err)
		}
		OptimizeDatabase(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestVacuumDatabase(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		_, r, w := adminAPIContextWithDB(t, http.MethodPost, "/admin/db/vacuum", nil)
		store := newVacuumTestStore(t)
		r = r.WithContext(reqctx.SetValue(r.Context(), "db", store))
		trigger := &recordingMaintenanceScheduler{}
		r = r.WithContext(reqctx.SetValue(r.Context(), "maintenance_scheduler", trigger))
		VacuumDatabase(w, r)
		if w.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want 202; body=%s", w.Code, w.Body.String())
		}
		if trigger.task != "database_vacuum" {
			t.Fatalf("triggered task = %q, want database_vacuum", trigger.task)
		}
	})

	t.Run("missing db context returns 500", func(t *testing.T) {
		r, w := newTestRequestPlain(http.MethodPost, "/admin/db/vacuum")
		VacuumDatabase(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("missing scheduler returns unavailable", func(t *testing.T) {
		_, r, w := adminAPIContextWithDB(t, http.MethodPost, "/admin/db/vacuum", nil)
		r = r.WithContext(reqctx.SetValue(r.Context(), "db", newVacuumTestStore(t)))
		VacuumDatabase(w, r)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503; body=%s", w.Code, w.Body.String())
		}
	})

}

func newVacuumTestStore(t *testing.T) *database.Store {
	t.Helper()
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "vacuum.db"), 1)
	if err != nil {
		t.Fatalf("open SQLite test store: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close SQLite test store: %v", err)
		}
	})
	if _, err := store.ExecContext(context.Background(), database.ServerSchema); err != nil {
		t.Fatalf("apply server schema: %v", err)
	}
	return store
}

type recordingMaintenanceScheduler struct{ task string }

func (s *recordingMaintenanceScheduler) TriggerTask(task string) error {
	s.task = task
	return nil
}

func TestClearCache(t *testing.T) {
	t.Run("no cache in context still succeeds", func(t *testing.T) {
		r, w := newTestRequestPlain(http.MethodPost, "/admin/cache/clear")
		ClearCache(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("wrong type in context still succeeds (not enabled)", func(t *testing.T) {
		r, w := newTestRequestPlain(http.MethodPost, "/admin/cache/clear")
		r = r.WithContext(reqctx.SetValue(r.Context(), "cache", "not-a-cache-manager"))
		ClearCache(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("non SQLite store returns unsupported", func(t *testing.T) {
		db, r, w := adminAPIContextWithDB(t, http.MethodPost, "/admin/db/vacuum", nil)
		r = r.WithContext(reqctx.SetValue(r.Context(), "db", storeForDB(db)))
		r = r.WithContext(reqctx.SetValue(r.Context(), "maintenance_scheduler", &recordingMaintenanceScheduler{}))
		VacuumDatabase(w, r)
		if w.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409; body=%s", w.Code, w.Body.String())
		}
	})
}

// newBackupFormContext builds a request carrying a form-encoded body, the
// shape the admin backup page posts to CreateBackup and RestoreBackup.
func newBackupFormContext(method, target string, fields url.Values) (*http.Request, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, target, strings.NewReader(fields.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r, w
}

// writeTestBackup creates a backup directory entry under dataDir/backup and
// returns its absolute path.
func setBackupTestDataDir(t *testing.T, dataDir string) {
	t.Helper()
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("BACKUP_DIR", filepath.Join(dataDir, "backup"))
}

func writeTestBackup(t *testing.T, dataDir, name string) string {
	t.Helper()
	setBackupTestDataDir(t, dataDir)
	backupDir := filepath.Join(dataDir, "backup")
	if err := os.MkdirAll(backupDir, 0700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	target := filepath.Join(backupDir, name)
	if err := os.WriteFile(target, []byte("x"), 0600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return target
}

func TestCreateBackup(t *testing.T) {
	t.Run("success with empty dirs", func(t *testing.T) {
		previousRenderer := middleware.RenderHTML
		middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
			w.WriteHeader(status)
		}
		t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
		configDir := t.TempDir()
		dataDir := t.TempDir()
		if err := config.GenerateDefaultServerYML(configDir, "8080"); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CONFIG_DIR", configDir)
		setBackupTestDataDir(t, dataDir)
		db := newTestServerDB(t)
		setGlobalTestDualDB(t, db, db)

		r, w := newBackupFormContext(http.MethodPost, "/admin/backup", url.Values{})
		CreateBackup(w, r)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestRestoreBackup(t *testing.T) {
	t.Run("no file and no filename returns 400", func(t *testing.T) {
		r, w := newBackupFormContext(http.MethodPost, "/admin/backup/restore", url.Values{})
		RestoreBackup(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("filename outside the backup directory returns 400", func(t *testing.T) {
		setBackupTestDataDir(t, t.TempDir())

		r, w := newBackupFormContext(http.MethodPost, "/admin/backup/restore", url.Values{
			"backup_file": {"../../etc/passwd.tar.gz"},
			"confirm":     {"RESTORE"},
		})
		RestoreBackup(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("unknown filename returns 404", func(t *testing.T) {
		t.Setenv("CONFIG_DIR", t.TempDir())
		setBackupTestDataDir(t, t.TempDir())

		r, w := newBackupFormContext(http.MethodPost, "/admin/backup/restore", url.Values{
			"backup_file": {"missing.tar.gz"},
			"confirm":     {"RESTORE"},
		})
		RestoreBackup(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestListBackups(t *testing.T) {
	t.Run("missing dir returns empty list", func(t *testing.T) {
		setBackupTestDataDir(t, t.TempDir())

		r, w := newTestRequestPlain(http.MethodGet, "/admin/backup")
		ListBackups(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var backups []BackupFile
		decodeAdminAPIData(t, w.Body.Bytes(), &backups)
		if len(backups) != 0 {
			t.Fatalf("expected no backups, got %+v", backups)
		}
	})

	t.Run("lists archives including encrypted ones", func(t *testing.T) {
		dataDir := t.TempDir()
		setBackupTestDataDir(t, dataDir)
		writeTestBackup(t, dataDir, "one.tar.gz")
		writeTestBackup(t, dataDir, "two.tar.gz.enc")
		writeTestBackup(t, dataDir, "ignore.txt")

		r, w := newTestRequestPlain(http.MethodGet, "/admin/backup")
		ListBackups(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var backups []BackupFile
		decodeAdminAPIData(t, w.Body.Bytes(), &backups)
		if len(backups) != 2 {
			t.Fatalf("expected 2 archives, got %+v", backups)
		}
		listed := map[string]bool{}
		for _, item := range backups {
			listed[item.Filename] = true
		}
		if !listed["one.tar.gz"] || !listed["two.tar.gz.enc"] {
			t.Fatalf("unexpected backups: %+v", backups)
		}
	})
}

func TestBackupStats(t *testing.T) {
	t.Run("counts archives and their total size", func(t *testing.T) {
		dataDir := t.TempDir()
		setBackupTestDataDir(t, dataDir)
		writeTestBackup(t, dataDir, "one.tar.gz")
		writeTestBackup(t, dataDir, "two.tar.gz.enc")

		r, w := newTestRequestPlain(http.MethodGet, "/admin/backup/stats")
		BackupStats(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var stats struct {
			Count     int    `json:"count"`
			TotalSize int64  `json:"total_size"`
			Directory string `json:"directory"`
		}
		decodeAdminAPIData(t, w.Body.Bytes(), &stats)
		if stats.Count != 2 || stats.TotalSize != 2 {
			t.Fatalf("unexpected stats: %+v", stats)
		}
		if stats.Directory != filepath.Join(dataDir, "backup") {
			t.Fatalf("directory = %q, want the data-dir backups path", stats.Directory)
		}
	})
}

func TestDownloadBackup(t *testing.T) {
	t.Run("not found returns 404", func(t *testing.T) {
		setBackupTestDataDir(t, t.TempDir())

		r, w := newTestRequestPlain(http.MethodGet, "/admin/backup/missing.tar.gz/download")
		r = withURLParam(r, "filename", "missing.tar.gz")
		DownloadBackup(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("traversal rejected", func(t *testing.T) {
		setBackupTestDataDir(t, t.TempDir())

		r, w := newTestRequestPlain(http.MethodGet, "/admin/backup/traverse/download")
		r = withURLParam(r, "filename", "../../etc/passwd.tar.gz")
		DownloadBackup(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("non-archive name rejected", func(t *testing.T) {
		dataDir := t.TempDir()
		setBackupTestDataDir(t, dataDir)
		writeTestBackup(t, dataDir, "server.yml")

		r, w := newTestRequestPlain(http.MethodGet, "/admin/backup/server.yml/download")
		r = withURLParam(r, "filename", "server.yml")
		DownloadBackup(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("existing file downloads", func(t *testing.T) {
		dataDir := t.TempDir()
		setBackupTestDataDir(t, dataDir)
		writeTestBackup(t, dataDir, "one.tar.gz")

		r, w := newTestRequestPlain(http.MethodGet, "/admin/backup/one.tar.gz/download")
		r = withURLParam(r, "filename", "one.tar.gz")
		DownloadBackup(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestDeleteBackup(t *testing.T) {
	t.Run("not found returns 404", func(t *testing.T) {
		setBackupTestDataDir(t, t.TempDir())

		r, w := newTestRequestPlain(http.MethodDelete, "/admin/backup/missing.tar.gz")
		r = withURLParam(r, "filename", "missing.tar.gz")
		DeleteBackup(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("traversal rejected", func(t *testing.T) {
		setBackupTestDataDir(t, t.TempDir())

		r, w := newTestRequestPlain(http.MethodDelete, "/admin/backup/traverse")
		r = withURLParam(r, "filename", "../../etc/passwd.tar.gz")
		DeleteBackup(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("existing file deletes", func(t *testing.T) {
		dataDir := t.TempDir()
		setBackupTestDataDir(t, dataDir)
		target := writeTestBackup(t, dataDir, "one.tar.gz")

		r, w := newTestRequestPlain(http.MethodDelete, "/admin/backup/one.tar.gz")
		r = withURLParam(r, "filename", "one.tar.gz")
		DeleteBackup(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatalf("expected file removed, stat err = %v", err)
		}
	})
}

func TestBackupSchedule(t *testing.T) {
	t.Run("returns defaults when nothing is stored", func(t *testing.T) {
		_, r, w := adminAPIContextWithDB(t, http.MethodGet, "/admin/backup/schedule", nil)
		GetBackupSchedule(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var schedule struct {
			Backup struct {
				Enabled       bool   `json:"enabled"`
				HourlyEnabled bool   `json:"hourly_enabled"`
				Schedule      string `json:"schedule"`
			} `json:"backup"`
		}
		decodeAdminAPIData(t, w.Body.Bytes(), &schedule)
		if schedule.Backup.Schedule == "" {
			t.Fatalf("unexpected scheduler settings response: %+v", schedule)
		}
	})

	t.Run("rejects a non-five-field schedule", func(t *testing.T) {
		_, r, w := adminAPIContextWithDB(t, http.MethodPost, "/admin/backup/schedule", map[string]interface{}{
			"backup": map[string]interface{}{"schedule": "@hourly"},
		})
		SaveBackupSchedule(w, r)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("rejects superseded flat fields", func(t *testing.T) {
		_, r, w := adminAPIContextWithDB(t, http.MethodPost, "/admin/backup/schedule", map[string]interface{}{
			"interval": 0,
		})
		SaveBackupSchedule(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestSaveDatabaseSettings(t *testing.T) {
	valid := map[string]interface{}{"driver": "sqlite", "url": "", "host": "", "port": 0, "name": "wthr", "user": "wthr", "tls_mode": ""}

	t.Run("invalid JSON returns 400", func(t *testing.T) {
		r, w := newTestRequestJSON(t, http.MethodPut, "/admin/settings/database", "{bad")
		SaveDatabaseSettings(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("missing database context returns 500", func(t *testing.T) {
		r, w := newTestRequestJSON(t, http.MethodPut, "/admin/settings/database", valid)
		SaveDatabaseSettings(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("rejects unsupported driver", func(t *testing.T) {
		payload := map[string]interface{}{"driver": "oracle"}
		_, r, w := adminAPIContextWithDB(t, http.MethodPut, "/admin/settings/database", payload)
		SaveDatabaseSettings(w, r)
		var envelope struct {
			Details map[string]interface{} `json:"details"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusUnprocessableEntity || envelope.Details["field"] != "driver" {
			t.Fatalf("response = %d %s, want driver validation error", w.Code, w.Body.String())
		}
	})

	t.Run("supports each declared driver", func(t *testing.T) {
		for _, driver := range []string{"sqlite", "libsql", "postgres", "mysql", "mssql"} {
			t.Run(driver, func(t *testing.T) {
				payload := map[string]interface{}{"driver": driver, "url": "", "host": "db.example.test", "port": 5432, "name": "wthr", "user": "wthr", "tls_mode": "require"}
				if driver == "sqlite" {
					payload["host"] = ""
					payload["port"] = 0
					payload["tls_mode"] = ""
				}
				if driver == "libsql" {
					payload["url"] = "libsql://db.example.test"
				}
				_, r, w := adminAPIContextWithDB(t, http.MethodPut, "/admin/settings/database", payload)
				SaveDatabaseSettings(w, r)
				if w.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
				}
			})
		}
	})

	t.Run("saves flat settings and redacts secrets", func(t *testing.T) {
		payload := map[string]interface{}{"driver": "libsql", "url": "libsql://db.example.test", "token": "token-secret-value", "host": "", "port": 0, "name": "", "user": "", "password": "password-secret-value", "tls_mode": ""}
		_, r, w := adminAPIContextWithDB(t, http.MethodPut, "/admin/settings/database", payload)
		SaveDatabaseSettings(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		for _, secret := range []string{"token-secret-value", "password-secret-value"} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatalf("response leaked secret %q: %s", secret, w.Body.String())
			}
		}
		var envelope struct {
			Data serverroute.AdminDatabaseSettingsResponse `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if !envelope.Data.Saved || !envelope.Data.RestartRequired || envelope.Data.Driver != "libsql" {
			t.Fatalf("response does not match save contract: %s", w.Body.String())
		}
		if got, err := config.ReadSecret("db.password"); err != nil || got != "password-secret-value" {
			t.Fatalf("stored password = %q, err = %v", got, err)
		}
		if got, err := config.ReadSecret("db.token"); err != nil || got != "token-secret-value" {
			t.Fatalf("stored token = %q, err = %v", got, err)
		}
	})

	t.Run("empty secret values preserve saved credentials", func(t *testing.T) {
		_, r, w := adminAPIContextWithDB(t, http.MethodPut, "/admin/settings/database", map[string]interface{}{"driver": "sqlite", "url": "", "host": "", "port": 0, "name": "wthr", "user": "wthr", "password": "", "token": "", "tls_mode": ""})
		if err := config.WriteSecret("db.password", "keep-password"); err != nil {
			t.Fatal(err)
		}
		if err := config.WriteSecret("db.token", "keep-token"); err != nil {
			t.Fatal(err)
		}
		SaveDatabaseSettings(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		for key, want := range map[string]string{"db.password": "keep-password", "db.token": "keep-token"} {
			if got, err := config.ReadSecret(key); err != nil || got != want {
				t.Fatalf("%s = %q, err = %v", key, got, err)
			}
		}
	})

	t.Run("null clears saved credentials", func(t *testing.T) {
		if err := config.WriteSecret("db.password", "clear-password"); err != nil {
			t.Fatal(err)
		}
		if err := config.WriteSecret("db.token", "clear-token"); err != nil {
			t.Fatal(err)
		}
		payload := `{"driver":"sqlite","url":"","host":"","port":0,"name":"wthr","user":"wthr","password":null,"token":null,"tls_mode":""}`
		_, r, w := adminAPIContextWithDB(t, http.MethodPut, "/admin/settings/database", payload)
		SaveDatabaseSettings(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		for _, key := range []string{"db.password", "db.token"} {
			if got, err := config.ReadSecret(key); err != nil || got != "" {
				t.Fatalf("%s remained configured: %q, err = %v", key, got, err)
			}
		}
	})

	t.Run("rejects unknown fields", func(t *testing.T) {
		_, r, w := adminAPIContextWithDB(t, http.MethodPut, "/admin/settings/database", map[string]interface{}{"driver": "sqlite", "unexpected": true})
		SaveDatabaseSettings(w, r)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestTestDatabaseSettings(t *testing.T) {
	t.Run("validates the active SQLite connection without saving", func(t *testing.T) {
		payload := map[string]interface{}{"driver": "sqlite", "url": "", "host": "", "port": 0, "name": "wthr", "user": "", "tls_mode": ""}
		_, r, w := adminAPIContextWithDB(t, http.MethodPost, "/admin/settings/database/test", payload)
		TestDatabaseSettings(w, r)
		var envelope struct {
			Data serverroute.AdminDatabaseConnectionTestResponse `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusOK || !envelope.Data.OK {
			t.Fatalf("response = %d %s", w.Code, w.Body.String())
		}
	})

	t.Run("validation errors are generic and do not expose credentials", func(t *testing.T) {
		payload := map[string]interface{}{"driver": "postgres", "url": "", "host": "", "port": 0, "name": "", "user": "wthr", "password": "do-not-return", "tls_mode": "require"}
		_, r, w := adminAPIContextWithDB(t, http.MethodPost, "/admin/settings/database/test", payload)
		TestDatabaseSettings(w, r)
		if w.Code != http.StatusUnprocessableEntity || strings.Contains(w.Body.String(), "do-not-return") {
			t.Fatalf("response = %d %s", w.Code, w.Body.String())
		}
	})
}
