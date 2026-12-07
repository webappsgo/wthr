package cluster

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestResumePendingJoinKeepsMaintenanceUntilNodeIdentityIsValid(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pendingPath := filepath.Join(configDir, joinPendingName)
	if err := os.WriteFile(pendingPath, []byte(`{"join_token_id":"join-row"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	originalConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(nil)
	t.Cleanup(func() { config.SetGlobalConfig(originalConfig) })
	setAutomatedJoinPending(true)
	t.Cleanup(func() { setAutomatedJoinPending(false) })

	if err := ResumePendingJoin(configDir); err != nil {
		t.Fatalf("ResumePendingJoin() error = %v", err)
	}
	if !pendingJoinMarkerExists(configDir) {
		t.Fatal("pending join marker was removed despite the missing node public URL")
	}
	if !AutomatedJoinPending() {
		t.Fatal("maintenance gate was released while enrollment remained pending")
	}
}
