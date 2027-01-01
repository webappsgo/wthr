package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsStorageUsesCurrentSourceFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	configPath := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(configPath, []byte("server:\n  address: '[::]'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := WriteSetting("log.level", "debug"); err != nil {
		t.Fatalf("WriteSetting() error = %v", err)
	}
	serverInfo, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("stat default owner file: %v", err)
	}
	if serverInfo.Mode().Perm() != 0o600 {
		t.Fatalf("server.yml mode = %04o, want 0600", serverInfo.Mode().Perm())
	}
	value, exists, err := ReadSetting("log.level")
	if err != nil || !exists || value != "debug" {
		t.Fatalf("ReadSetting() = (%v, %t, %v), want (debug, true, nil)", value, exists, err)
	}

	if err := WriteSetting("server.token", "operator-secret"); err != nil {
		t.Fatalf("WriteSetting(secret) error = %v", err)
	}
	secret, exists, err := ReadSetting("server.token")
	if err != nil || !exists || secret != "operator-secret" {
		t.Fatalf("ReadSetting(secret) = (%v, %t, %v), want (operator-secret, true, nil)", secret, exists, err)
	}
	all, err := ReadAllSettings()
	if err != nil {
		t.Fatalf("ReadAllSettings() error = %v", err)
	}
	if _, exists := all["server.token"]; exists {
		t.Fatal("ReadAllSettings() exposed a secret")
	}
	if err := WriteSetting("notify.email.smtp_password", "smtp-secret"); err != nil {
		t.Fatalf("WriteSetting(SMTP password) error = %v", err)
	}
	smtpPassword, exists, err := ReadSetting("notify.email.smtp_password")
	if err != nil || !exists || smtpPassword != "smtp-secret" {
		t.Fatalf("ReadSetting(SMTP password) = (%v, %t, %v)", smtpPassword, exists, err)
	}
	secretFile, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(secretFile), "notify:") || !strings.Contains(string(secretFile), "smtp-secret") {
		t.Fatal("SMTP password did not use its canonical secrets.yml path")
	}
	if err := WriteSetting("db.cache.url", "redis://operator:cache-secret@cache.example"); err != nil {
		t.Fatalf("WriteSetting(credential URL) error = %v", err)
	}
	serverFile, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	secretFile, err = os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(serverFile), "cache-secret") || !strings.Contains(string(secretFile), "cache-secret") {
		t.Fatal("credential-bearing cache URL was not kept in secrets.yml")
	}

	if err := DeleteSetting("log.level"); err != nil {
		t.Fatalf("DeleteSetting() error = %v", err)
	}
	if _, exists, err := ReadSetting("log.level"); err != nil || exists {
		t.Fatalf("ReadSetting() after delete = (%t, %v), want (false, nil)", exists, err)
	}
}

func TestDefaultSettingValueReturnsKnownDefaultAndRejectsUnknownKeys(t *testing.T) {
	value, err := DefaultSettingValue("web.ui.theme")
	if err != nil || value != "dark" {
		t.Fatalf("DefaultSettingValue(web.ui.theme) = (%v, %v), want (dark, nil)", value, err)
	}
	if _, err := DefaultSettingValue("project.custom_setting"); err == nil {
		t.Fatal("DefaultSettingValue(project.custom_setting) succeeded without a declared default")
	}
}

func TestSchedulerTaskSettingUsesCanonicalDirectKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	configPath := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(configPath, []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteSetting("scheduler.backup_daily.enabled", false); err != nil {
		t.Fatalf("WriteSetting() error = %v", err)
	}
	value, exists, err := ReadSetting("scheduler.backup_daily.enabled")
	if err != nil || !exists || value != false {
		t.Fatalf("ReadSetting() = (%#v, %t, %v), want (false, true, nil)", value, exists, err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Contains(text, "tasks:") || !strings.Contains(text, "backup_daily:") {
		t.Fatalf("scheduler setting was not written in canonical shape:\n%s", text)
	}
}
