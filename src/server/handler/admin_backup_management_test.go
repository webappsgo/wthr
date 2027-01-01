package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/backup"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/route"
)

func TestValidateBackupCount(t *testing.T) {
	tests := []struct {
		name  string
		value interface{}
		min   int
		max   int
		valid bool
	}{
		{name: "within range", value: json.Number("4"), min: 1, max: 10, valid: true},
		{name: "below range", value: json.Number("0"), min: 1, max: 10},
		{name: "above range", value: json.Number("11"), min: 1, max: 10},
		{name: "non numeric", value: "4", min: 1, max: 10},
		{name: "fractional", value: json.Number("4.5"), min: 1, max: 10},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateBackupCount(test.value, "count", test.min, test.max)
			if test.valid && err != nil {
				t.Fatalf("validateBackupCount() error = %v", err)
			}
			if !test.valid && err == nil {
				t.Fatal("validateBackupCount() accepted an invalid count")
			}
		})
	}
}

func TestBackupSettingsPatchPartialAndReadOnly(t *testing.T) {
	_, request, recorder := adminAPIContextWithDB(t, http.MethodPatch, "/admin/backup/settings", map[string]interface{}{
		"backup": map[string]interface{}{"enabled": false, "retention": map[string]interface{}{"max_backups": 4}},
	})
	PatchBackupSettings(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("PATCH status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		OK   bool `json:"ok"`
		Data struct {
			Settings map[string]interface{} `json:"settings"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !response.OK || response.Data.Settings["backup"] == nil {
		t.Fatalf("unexpected settings response: %s", recorder.Body.String())
	}
	_, request, recorder = adminAPIContextWithDB(t, http.MethodPatch, "/admin/backup/settings", map[string]interface{}{
		"backup": map[string]interface{}{"encryption": map[string]interface{}{"enabled": true}},
	})
	PatchBackupSettings(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("read-only setting status = %d, want 400", recorder.Code)
	}
}

func TestBackupSettingsPatchRejectsInvalidBeforeWriting(t *testing.T) {
	_, request, recorder := adminAPIContextWithDB(t, http.MethodPatch, "/admin/backup/settings", map[string]interface{}{
		"backup": map[string]interface{}{"retention": map[string]interface{}{"max_backups": 0}},
	})
	PatchBackupSettings(recorder, request)
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid setting status = %d, want 422", recorder.Code)
	}
	value, exists, err := config.ReadSetting("server.backup.retention.max_backups")
	if err != nil || exists && value != 1 {
		t.Fatalf("invalid PATCH changed setting: value=%v exists=%t err=%v", value, exists, err)
	}
}

func TestBackupSettingsResponseUsesTypedNonSecretFields(t *testing.T) {
	response := route.BackupSettingsResponse{Settings: backupSettingsFromValues(map[string]interface{}{
		"backup.enabled": true, "backup.hourly_enabled": false, "backup.schedule": "0 2 * * *",
		"backup.retention.max_backups": 3, "backup.retention.keep_weekly": 2,
		"backup.retention.keep_monthly": 1, "backup.retention.keep_yearly": 1,
		"backup.retention.max_total_size": "10%", "backup.encryption.enabled": true,
		"backup.encryption.password": "must-not-be-returned",
	})}
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "must-not-be-returned") || strings.Contains(string(encoded), "password\"") {
		t.Fatalf("typed backup settings exposed a password: %s", encoded)
	}
	settings := decoded["settings"].(map[string]interface{})
	backupValues := settings["backup"].(map[string]interface{})
	if backupValues["schedule"] != "0 2 * * *" || backupValues["enabled"] != true {
		t.Fatalf("typed settings lost configured values: %s", encoded)
	}
}

func TestBackupFormBoolUsesSubmittedCheckboxValue(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/backup/settings", strings.NewReader("backup.enabled=0&backup.enabled=on"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := request.ParseForm(); err != nil {
		t.Fatal(err)
	}
	value, err := backupFormBool(request, "backup.enabled")
	if err != nil || value == nil || !*value {
		t.Fatalf("checkbox value = %v, error=%v; want true", value, err)
	}
}

func TestDeleteBackupByIDProtectsIncrementalBase(t *testing.T) {
	configDir, dataDir := t.TempDir(), t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("BACKUP_DIR", filepath.Join(dataDir, "backup"))
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := backup.New(configDir, dataDir)
	snapshot := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	base, _, err := service.CreateBackupArchive(backup.BackupOptions{ConfigDir: configDir, DataDir: dataDir, Kind: backup.KindDailyFull, SnapshotAt: snapshot})
	if err != nil {
		t.Fatal(err)
	}
	incremental, _, err := service.CreateBackupArchive(backup.BackupOptions{ConfigDir: configDir, DataDir: dataDir, Kind: backup.KindDailyIncremental, SnapshotAt: snapshot.Add(24 * time.Hour)})
	if err != nil || incremental == "" {
		t.Fatalf("create incremental: path=%q err=%v", incremental, err)
	}
	request, recorder := newTestRequestPlain(http.MethodDelete, "/admin/backup/"+filepath.Base(base))
	request = withURLParam(request, "id", filepath.Base(base))
	DeleteBackupByID(recorder, request)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("delete status = %d, want 409: %s", recorder.Code, recorder.Body.String())
	}
	if _, err := os.Stat(base); err != nil {
		t.Fatalf("protected base was removed: %v", err)
	}
}

func TestBackupDetailsAndVerificationHandlers(t *testing.T) {
	configDir, dataDir := t.TempDir(), t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("BACKUP_DIR", filepath.Join(dataDir, "backup"))
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := backup.New(configDir, dataDir)
	archivePath, _, err := service.CreateBackupArchive(backup.BackupOptions{
		ConfigDir: configDir, DataDir: dataDir, Kind: backup.KindDailyFull, SnapshotAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("create backup: %v", err)
	}
	name := filepath.Base(archivePath)

	detailRequest, detailResponse := newTestRequestPlain(http.MethodGet, "/api/v1/server/administration/backups/"+name)
	detailRequest.Header.Set("Accept", "application/json")
	detailRequest = withURLParam(detailRequest, "id", name)
	GetBackupDetails(detailResponse, detailRequest)
	if detailResponse.Code != http.StatusOK || !strings.Contains(detailResponse.Body.String(), name) {
		t.Fatalf("backup details status=%d body=%s", detailResponse.Code, detailResponse.Body.String())
	}

	_, verifyRequest, verifyResponse := adminAPIContextWithDB(t, http.MethodPost, "/api/v1/server/administration/backups/test", map[string]string{"backup_file": name})
	t.Setenv("CONFIG_DIR", configDir)
	verifyRequest.Header.Set("Accept", "application/json")
	TestBackup(verifyResponse, verifyRequest)
	if verifyResponse.Code != http.StatusOK || !strings.Contains(verifyResponse.Body.String(), `"ok": true`) {
		t.Fatalf("verify backup status=%d body=%s", verifyResponse.Code, verifyResponse.Body.String())
	}

	_, verifyDefaultRequest, verifyDefaultResponse := adminAPIContextWithDB(t, http.MethodPost, "/api/v1/server/administration/backups/test", nil)
	t.Setenv("CONFIG_DIR", configDir)
	verifyDefaultRequest.Header.Set("Accept", "application/json")
	TestBackup(verifyDefaultResponse, verifyDefaultRequest)
	if verifyDefaultResponse.Code != http.StatusOK {
		t.Fatalf("verify default backup set status=%d body=%s", verifyDefaultResponse.Code, verifyDefaultResponse.Body.String())
	}
}
