package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResetConnectionSettingsPreservesOnlyDatabaseValues(t *testing.T) {
	configDir := t.TempDir()
	settings := ResetConnectionSettings{
		FileValues: map[string]any{
			"db.driver": "postgres",
			"db.url":    "${DATABASE_URL}",
		},
		SecretValues: map[string]any{"password": "secret-value"},
	}
	if err := WriteResetConnectionSettings(configDir, settings); err != nil {
		t.Fatalf("WriteResetConnectionSettings() error = %v", err)
	}
	serverPath := filepath.Join(configDir, "server.yml")
	serverData, err := os.ReadFile(serverPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(serverData), "spec_version: \"0\"") || !strings.Contains(string(serverData), "${DATABASE_URL}") {
		t.Fatalf("reset server.yml lost its marker or connection reference: %s", serverData)
	}
	if err := FinishResetConnectionSettings(configDir, settings); err != nil {
		t.Fatalf("FinishResetConnectionSettings() error = %v", err)
	}
	serverData, err = os.ReadFile(serverPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(serverData), "spec_version") || !strings.Contains(string(serverData), "${DATABASE_URL}") {
		t.Fatalf("finished reset has wrong server.yml contents: %s", serverData)
	}
	secretsData, err := os.ReadFile(filepath.Join(configDir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(secretsData), "secret-value") || strings.Contains(string(secretsData), "backup:") {
		t.Fatalf("reset secrets.yml contains wrong values: %s", secretsData)
	}
}

func TestReadResetConnectionSettingsAllowsMissingServerYML(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)

	settings, err := ReadResetConnectionSettings()
	if err != nil {
		t.Fatalf("ReadResetConnectionSettings() with no server.yml error = %v", err)
	}
	if len(settings.FileValues) != 0 || len(settings.SecretValues) != 0 {
		t.Fatalf("missing server.yml produced reset settings: %#v", settings)
	}
}

func TestResetConnectionSettingsRejectsNonDatabaseValues(t *testing.T) {
	settings := ResetConnectionSettings{FileValues: map[string]any{"server.port": 80}}
	if err := WriteResetConnectionSettings(t.TempDir(), settings); err == nil {
		t.Fatal("WriteResetConnectionSettings() accepted a non-database key")
	}
}
