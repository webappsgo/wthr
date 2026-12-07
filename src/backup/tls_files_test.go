package backup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupIncludesReferencedTLSFilesAndRewritesExternalCertificatePaths(t *testing.T) {
	configDir := t.TempDir()
	dataDir := t.TempDir()
	sslDir := filepath.Join(configDir, "ssl")
	if err := os.MkdirAll(sslDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sslDir, "database-ca.pem"), []byte("database ca"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sslDir, "cache-client.pem"), []byte("cache client"), 0o600); err != nil {
		t.Fatal(err)
	}
	externalDir := t.TempDir()
	certPath := filepath.Join(externalDir, "server.crt")
	keyPath := filepath.Join(externalDir, "server.key")
	if err := os.WriteFile(certPath, []byte("server cert"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte("server key"), 0o600); err != nil {
		t.Fatal(err)
	}
	serverConfig := "server:\n  database:\n    ssl_ca: database-ca.pem\n  cache:\n    tls_cert: cache-client.pem\n  ssl:\n    cert: " + certPath + "\n    key: " + keyPath + "\n"
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte(serverConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	svc := New(configDir, dataDir)
	archivePath := filepath.Join(t.TempDir(), "tls-backup.tar.gz")
	if _, _, err := svc.CreateBackupArchive(BackupOptions{ConfigDir: configDir, DataDir: dataDir, OutputPath: archivePath}); err != nil {
		t.Fatalf("CreateBackupArchive(): %v", err)
	}
	restoredConfigDir := t.TempDir()
	if err := svc.Restore(RestoreOptions{BackupPath: archivePath, ConfigDir: restoredConfigDir, DataDir: t.TempDir(), SameServer: true}); err != nil {
		t.Fatalf("Restore(): %v", err)
	}
	for path, want := range map[string]string{
		filepath.Join(restoredConfigDir, "ssl", "database-ca.pem"):          "database ca",
		filepath.Join(restoredConfigDir, "ssl", "cache-client.pem"):         "cache client",
		filepath.Join(restoredConfigDir, "ssl", "restored-server-cert.pem"): "server cert",
		filepath.Join(restoredConfigDir, "ssl", "restored-server-key.pem"):  "server key",
	} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read restored TLS file %s: %v", path, err)
		}
		if string(got) != want {
			t.Errorf("restored TLS file %s = %q, want %q", path, got, want)
		}
	}
	if info, err := os.Stat(filepath.Join(restoredConfigDir, "ssl", "restored-server-key.pem")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("restored private key mode = %v, err=%v; want 0600", info, err)
	}
	rewritten, err := os.ReadFile(filepath.Join(restoredConfigDir, "server.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rewritten), filepath.Join(restoredConfigDir, "ssl", "restored-server-cert.pem")) || !strings.Contains(string(rewritten), filepath.Join(restoredConfigDir, "ssl", "restored-server-key.pem")) {
		t.Fatalf("restored server.yml did not point at restored TLS files: %s", rewritten)
	}
}

func TestBackupRejectsTLSPathSymlinkEscapingConfigDirectory(t *testing.T) {
	configDir := t.TempDir()
	sslDir := filepath.Join(configDir, "ssl")
	if err := os.MkdirAll(sslDir, 0o700); err != nil {
		t.Fatal(err)
	}
	externalFile := filepath.Join(t.TempDir(), "private.key")
	if err := os.WriteFile(externalFile, []byte("private key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(externalFile, filepath.Join(sslDir, "external.key")); err != nil {
		t.Skipf("create TLS symlink: %v", err)
	}
	config := "server:\n  database:\n    ssl_key: external.key\n"
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := collectTLSFiles(configDir); err == nil {
		t.Fatal("collectTLSFiles() accepted a TLS symlink escaping config_dir/ssl")
	}
}

func TestBackupRehomesServerTLSSymlinkEscapingSSLDirectory(t *testing.T) {
	configDir := t.TempDir()
	sslDir := filepath.Join(configDir, "ssl")
	if err := os.MkdirAll(sslDir, 0o700); err != nil {
		t.Fatal(err)
	}
	externalFile := filepath.Join(t.TempDir(), "server.key")
	if err := os.WriteFile(externalFile, []byte("server key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(externalFile, filepath.Join(sslDir, "server.key")); err != nil {
		t.Skipf("create server TLS symlink: %v", err)
	}
	config := "server:\n  ssl:\n    key: " + filepath.Join(sslDir, "server.key") + "\n"
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	external, referenced, err := collectTLSFiles(configDir)
	if err != nil {
		t.Fatalf("collectTLSFiles(): %v", err)
	}
	if got := external["ssl-external/server-key"]; got != externalFile {
		t.Errorf("external server key = %q, want resolved target %q", got, externalFile)
	}
	if !containsTLSReference(referenced, "ssl-external/server-key") || containsTLSReference(referenced, "ssl/server.key") {
		t.Errorf("TLS archive references = %#v, want only the external server key archive path", referenced)
	}
}

func containsTLSReference(references []string, wanted string) bool {
	for _, reference := range references {
		if reference == wanted {
			return true
		}
	}
	return false
}
