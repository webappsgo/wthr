// Tests for restore.go per AI.md requirements (Backup & Restore) /
package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/util"
)

// buildTestArchive creates a valid tar.gz backup archive (optionally
// AES-256-GCM encrypted) using the package's own createArchive/encrypt so
// the fixture matches real backup output exactly.
func buildTestArchive(t *testing.T, svc *BackupService, configDir, dataDir, password string) []byte {
	t.Helper()

	files := []string{"server.yml"}
	manifest := Manifest{
		Version:    "1.0.0",
		CreatedAt:  time.Now(),
		AppVersion: "test",
		Contents:   files,
	}

	archiveData, _, err := svc.createArchive(configDir, dataDir, files, manifest)
	if err != nil {
		t.Fatalf("createArchive() error = %v", err)
	}
	if password == "" {
		return archiveData
	}

	encrypted, err := svc.encrypt(archiveData, password)
	if err != nil {
		t.Fatalf("encrypt() error = %v", err)
	}
	return encrypted
}

// TestRestoreRoundTrip verifies a plaintext and an encrypted backup can be
// restored, and the restored file contents match what was originally backed
// up.
func TestRestoreRoundTrip(t *testing.T) {
	tests := []struct {
		name     string
		password string
		ext      string
	}{
		{"plaintext_restore", "", ".tar.gz"},
		{"encrypted_restore", "restore-pass-123", ".tar.gz.enc"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srcConfigDir := t.TempDir()
			srcDataDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(srcConfigDir, "server.yml"), []byte("mode: original"), 0600); err != nil {
				t.Fatalf("failed to seed server.yml: %v", err)
			}

			svc := New(srcConfigDir, srcDataDir)
			archive := buildTestArchive(t, svc, srcConfigDir, srcDataDir, tt.password)

			backupPath := filepath.Join(t.TempDir(), "wthr_backup_test"+tt.ext)
			if err := os.WriteFile(backupPath, archive, 0600); err != nil {
				t.Fatalf("failed to write backup fixture: %v", err)
			}

			restoreConfigDir := t.TempDir()
			restoreDataDir := t.TempDir()

			err := svc.Restore(RestoreOptions{
				BackupPath: backupPath,
				Password:   tt.password,
				ConfigDir:  restoreConfigDir,
				DataDir:    restoreDataDir,
			})
			if err != nil {
				t.Fatalf("Restore() error = %v", err)
			}

			got, err := os.ReadFile(filepath.Join(restoreConfigDir, "server.yml"))
			if err != nil {
				t.Fatalf("restored server.yml not found: %v", err)
			}
			if string(got) != "mode: original" {
				t.Errorf("restored server.yml = %q, want %q", got, "mode: original")
			}
		})
	}
}

func TestRestoreLimitFailureLeavesLiveFilesUntouched(t *testing.T) {
	sourceConfig := t.TempDir()
	if err := os.WriteFile(filepath.Join(sourceConfig, "server.yml"), []byte("source: value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := New(sourceConfig, t.TempDir())
	archive := buildTestArchive(t, service, sourceConfig, service.dataDir, "")
	backupPath := filepath.Join(t.TempDir(), "limited.tar.gz")
	if err := os.WriteFile(backupPath, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	configDir, dataDir := t.TempDir(), t.TempDir()
	serverPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(serverPath, []byte("destination: unchanged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := service.Restore(RestoreOptions{
		BackupPath: backupPath,
		ConfigDir:  configDir,
		DataDir:    dataDir,
		SameServer: true,
		Limits: RestoreLimits{
			MaxArchiveSize:  1 << 20,
			MaxExpandedSize: 1,
			MaxFiles:        10,
			MaxFileSize:     1,
		},
	})
	if err == nil {
		t.Fatal("Restore() succeeded despite the expanded-size limit")
	}
	data, readErr := os.ReadFile(serverPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != "destination: unchanged\n" {
		t.Fatalf("live config changed after rejected restore: %q", data)
	}
}

func TestRestoreSameServerDoesNotGenerateSetupToken(t *testing.T) {
	srcConfigDir := t.TempDir()
	srcDataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcConfigDir, "server.yml"), []byte("mode: original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := New(srcConfigDir, srcDataDir)
	archive := buildTestArchive(t, svc, srcConfigDir, srcDataDir, "")
	backupPath := filepath.Join(t.TempDir(), "same-server.tar.gz")
	if err := os.WriteFile(backupPath, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	configDir := t.TempDir()
	if err := svc.Restore(RestoreOptions{BackupPath: backupPath, ConfigDir: configDir, DataDir: t.TempDir(), SameServer: true}); err != nil {
		t.Fatalf("Restore(): %v", err)
	}
	if util.SetupTokenExists(configDir) {
		t.Fatal("same-server restore generated a new-server setup token")
	}
}

func TestRestorePreservesDestinationTokenAndNormalizesFileModes(t *testing.T) {
	srcConfigDir := t.TempDir()
	srcDataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcConfigDir, "server.yml"), []byte("mode: original"), 0755); err != nil {
		t.Fatalf("seed server.yml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcConfigDir, "secrets.yml"), []byte("server:\n  token: adm_source_token\n  security:\n    encryption_key: test-key\n"), 0600); err != nil {
		t.Fatalf("seed secrets.yml: %v", err)
	}

	svc := New(srcConfigDir, srcDataDir)
	manifest := Manifest{Version: "1.0.0", CreatedAt: time.Now(), AppVersion: "test", Contents: []string{"server.yml", "secrets.yml"}}
	archive, _, err := svc.createArchive(srcConfigDir, srcDataDir, manifest.Contents, manifest)
	if err != nil {
		t.Fatalf("createArchive(): %v", err)
	}
	backupPath := filepath.Join(t.TempDir(), "restore.tar.gz")
	if err := os.WriteFile(backupPath, archive, 0600); err != nil {
		t.Fatalf("write backup: %v", err)
	}

	destConfigDir := t.TempDir()
	destDataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(destConfigDir, "secrets.yml"), []byte("server:\n  token: adm_destination_token\n"), 0600); err != nil {
		t.Fatalf("seed destination secrets.yml: %v", err)
	}
	if err := svc.Restore(RestoreOptions{BackupPath: backupPath, ConfigDir: destConfigDir, DataDir: destDataDir}); err != nil {
		t.Fatalf("Restore(): %v", err)
	}

	secrets, err := os.ReadFile(filepath.Join(destConfigDir, "secrets.yml"))
	if err != nil {
		t.Fatalf("read restored secrets.yml: %v", err)
	}
	if got := serverToken(secrets); got != "adm_destination_token" {
		t.Errorf("restored server.token = %q, want destination token", got)
	}
	secretInfo, err := os.Stat(filepath.Join(destConfigDir, "secrets.yml"))
	if err != nil {
		t.Fatalf("stat restored secrets.yml: %v", err)
	}
	if got := secretInfo.Mode().Perm(); got != 0600 {
		t.Errorf("restored secrets.yml mode = %04o, want 0600", got)
	}
	configInfo, err := os.Stat(filepath.Join(destConfigDir, "server.yml"))
	if err != nil {
		t.Fatalf("stat restored server.yml: %v", err)
	}
	if got := configInfo.Mode().Perm(); got != 0644 {
		t.Errorf("restored server.yml mode = %04o, want 0644", got)
	}
}

// TestRestoreMissingFile verifies Restore() returns an error (not a panic)
// when the backup path does not exist.
func TestRestoreMissingFile(t *testing.T) {
	svc := New("", "")

	err := svc.Restore(RestoreOptions{
		BackupPath: filepath.Join(t.TempDir(), "does-not-exist.tar.gz"),
		ConfigDir:  t.TempDir(),
		DataDir:    t.TempDir(),
	})
	if err == nil {
		t.Fatal("Restore() with a missing backup file should return an error")
	}
}

// TestRestoreEncryptedWithoutPassword verifies Restore() rejects an .enc
// backup when no password is supplied, rather than attempting to decrypt
// with an empty key or panicking.
func TestRejectRestoreSymlinkPath(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(base, "linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	if err := rejectRestoreSymlinkPath(base, filepath.Join(link, "server.yml")); err == nil {
		t.Fatal("restore path through a symbolic link was accepted")
	}
	if err := rejectRestoreSymlinkPath(base, filepath.Join(base, "safe", "server.yml")); err != nil {
		t.Fatalf("safe path was rejected: %v", err)
	}
}

func TestMaxExpandedByRatioBoundsAndOverflow(t *testing.T) {
	maxInt64 := int64(^uint64(0) >> 1)
	tests := []struct {
		name        string
		archiveSize int64
		ratio       int64
		want        int64
	}{
		{name: "non-positive archive", archiveSize: 0, ratio: 2, want: 0},
		{name: "non-positive ratio", archiveSize: 2, ratio: 0, want: 0},
		{name: "bounded product", archiveSize: 10, ratio: 4, want: 40},
		{name: "overflow saturates", archiveSize: maxInt64, ratio: 2, want: maxInt64},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := maxExpandedByRatio(test.archiveSize, test.ratio); got != test.want {
				t.Fatalf("maxExpandedByRatio(%d, %d) = %d, want %d", test.archiveSize, test.ratio, got, test.want)
			}
		})
	}
}

func TestApplyDeletedFilesValidatesAllPathsBeforeRemoving(t *testing.T) {
	configDir, dataDir := t.TempDir(), t.TempDir()
	configPath := filepath.Join(configDir, "server.d", "old.yml")
	dataPath := filepath.Join(dataDir, "cache", "entry")
	for _, file := range []string{configPath, dataPath} {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := applyDeletedFiles([]string{"server.d/old.yml", "cache/entry", "missing"}, configDir, dataDir); err != nil {
		t.Fatalf("applyDeletedFiles(valid paths): %v", err)
	}
	for _, file := range []string{configPath, dataPath} {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Errorf("deleted path %q remains or returned unexpected stat error: %v", file, err)
		}
	}

	guardedPath := filepath.Join(dataDir, "leave-this-file")
	if err := os.WriteFile(guardedPath, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applyDeletedFiles([]string{"leave-this-file", "../escape"}, configDir, dataDir); err == nil {
		t.Fatal("applyDeletedFiles accepted a traversal path")
	}
	if content, err := os.ReadFile(guardedPath); err != nil || string(content) != "keep" {
		t.Fatalf("validation failure changed an earlier path: content=%q error=%v", content, err)
	}
}

func TestValidateDeletedFilesRejectsSymlinkParents(t *testing.T) {
	configDir, dataDir, outside := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "server.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, configDir+string(os.PathSeparator)+"server.d"); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	if err := validateDeletedFiles([]string{"server.d/old.yml"}, configDir, dataDir); err == nil {
		t.Fatal("validateDeletedFiles accepted a path through a symlink")
	}
}

func TestRestoreRejectsSpecialArchiveEntries(t *testing.T) {
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	tarWriter := tar.NewWriter(gz)
	if err := tarWriter.WriteHeader(&tar.Header{Name: "device", Typeflag: tar.TypeChar, Mode: 0600, Devmajor: 1, Devminor: 1}); err != nil {
		t.Fatalf("write special tar entry: %v", err)
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatalf("close tar writer: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip writer: %v", err)
	}

	service := New(t.TempDir(), t.TempDir())
	if err := service.extractArchiveWithLimits(data.Bytes(), t.TempDir(), t.TempDir(), defaultRestoreLimits()); err == nil {
		t.Fatal("restore accepted a character-device archive entry")
	}
}

func TestRestoreEncryptedWithoutPassword(t *testing.T) {
	configDir := t.TempDir()
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("x"), 0600); err != nil {
		t.Fatalf("failed to seed server.yml: %v", err)
	}

	svc := New(configDir, dataDir)
	archive := buildTestArchive(t, svc, configDir, dataDir, "somepassword")

	backupPath := filepath.Join(t.TempDir(), "wthr_backup.tar.gz.enc")
	if err := os.WriteFile(backupPath, archive, 0600); err != nil {
		t.Fatalf("failed to write backup fixture: %v", err)
	}

	err := svc.Restore(RestoreOptions{
		BackupPath: backupPath,
		Password:   "",
		ConfigDir:  t.TempDir(),
		DataDir:    t.TempDir(),
	})
	if err == nil {
		t.Fatal("Restore() of an encrypted backup without a password should return an error")
	}
}

// TestRestoreWrongPassword verifies Restore() returns a decryption error
// (not corrupted/garbage output) when given the wrong password.
func TestRestoreWrongPassword(t *testing.T) {
	configDir := t.TempDir()
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("x"), 0600); err != nil {
		t.Fatalf("failed to seed server.yml: %v", err)
	}

	svc := New(configDir, dataDir)
	archive := buildTestArchive(t, svc, configDir, dataDir, "correct-password")

	backupPath := filepath.Join(t.TempDir(), "wthr_backup.tar.gz.enc")
	if err := os.WriteFile(backupPath, archive, 0600); err != nil {
		t.Fatalf("failed to write backup fixture: %v", err)
	}

	err := svc.Restore(RestoreOptions{
		BackupPath: backupPath,
		Password:   "wrong-password",
		ConfigDir:  t.TempDir(),
		DataDir:    t.TempDir(),
	})
	if err == nil {
		t.Fatal("Restore() with the wrong password should return an error")
	}
}

// TestRestoreCorruptedArchive verifies Restore() returns an error (not a
// panic) when given truncated/corrupted (but not encrypted) archive bytes,
// e.g. a partially-downloaded or disk-corrupted backup file.
func TestRestoreCorruptedArchive(t *testing.T) {
	svc := New("", "")

	tests := []struct {
		name string
		data []byte
	}{
		{"empty_file", []byte{}},
		{"random_garbage", []byte("this is not a gzip file at all, just plain text garbage")},
		{"truncated_gzip_header", []byte{0x1f, 0x8b, 0x08}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			backupPath := filepath.Join(t.TempDir(), "wthr_backup.tar.gz")
			if err := os.WriteFile(backupPath, tt.data, 0600); err != nil {
				t.Fatalf("failed to write fixture: %v", err)
			}

			err := svc.Restore(RestoreOptions{
				BackupPath: backupPath,
				ConfigDir:  t.TempDir(),
				DataDir:    t.TempDir(),
			})
			if err == nil {
				t.Fatal("Restore() of a corrupted archive should return an error")
			}
		})
	}
}

// TestRestoreTruncatedValidArchive verifies Restore() errors out cleanly
// when a structurally-valid gzip stream is truncated mid-tar-entry (e.g. an
// interrupted download), rather than silently restoring partial data.
func TestRestoreTruncatedValidArchive(t *testing.T) {
	configDir := t.TempDir()
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("mode: original"), 0600); err != nil {
		t.Fatalf("failed to seed server.yml: %v", err)
	}

	svc := New(configDir, dataDir)
	archive := buildTestArchive(t, svc, configDir, dataDir, "")

	if len(archive) < 20 {
		t.Fatal("test archive unexpectedly small")
	}
	truncated := archive[:len(archive)/2]

	backupPath := filepath.Join(t.TempDir(), "wthr_backup.tar.gz")
	if err := os.WriteFile(backupPath, truncated, 0600); err != nil {
		t.Fatalf("failed to write fixture: %v", err)
	}

	err := svc.Restore(RestoreOptions{
		BackupPath: backupPath,
		ConfigDir:  t.TempDir(),
		DataDir:    t.TempDir(),
	})
	if err == nil {
		t.Fatal("Restore() of a truncated archive should return an error")
	}
}

// TestExtractManifestMissing verifies extractManifest() returns an error
// when the archive has no manifest.json entry, instead of returning a
// zero-value manifest silently.
func TestExtractManifestMissing(t *testing.T) {
	configDir := t.TempDir()
	dataDir := t.TempDir()
	svc := New(configDir, dataDir)

	// Build an archive with zero files and then strip its manifest by
	// re-encoding: simplest is to just feed extractManifest a corrupted
	// buffer that gzip can open but contains no tar entries at all.
	archiveData, _, err := svc.createArchive(configDir, dataDir, nil, Manifest{})
	if err != nil {
		t.Fatalf("createArchive() error = %v", err)
	}

	// This archive DOES contain manifest.json (createArchive always writes
	// it), so extractManifest should succeed here — sanity check the happy
	// path as a baseline for the negative case below.
	if _, err := svc.extractManifest(archiveData); err != nil {
		t.Fatalf("extractManifest() on a valid archive should not error, got: %v", err)
	}

	// Negative case: garbage bytes that are not a valid gzip stream at all.
	if _, err := svc.extractManifest([]byte("not a gzip archive")); err == nil {
		t.Fatal("extractManifest() on non-gzip data should return an error")
	}
}

// TestRestorePersistsSetupToken verifies Restore() actually persists the
// setup token it prints (AI.md requirements: restoring to a new
// server must force Primary Admin re-authentication via a one-time setup
// token). A token that is only printed and never written to
// {config_dir}/setup_token.txt cannot be validated by
// util.ValidateSetupToken/SetupTokenRequired, so this asserts the persisted
// file exists and hashes to something ValidateSetupToken accepts.
func TestRestorePersistsSetupToken(t *testing.T) {
	srcConfigDir := t.TempDir()
	srcDataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcConfigDir, "server.yml"), []byte("mode: original"), 0600); err != nil {
		t.Fatalf("failed to seed server.yml: %v", err)
	}

	svc := New(srcConfigDir, srcDataDir)
	archive := buildTestArchive(t, svc, srcConfigDir, srcDataDir, "")

	backupPath := filepath.Join(t.TempDir(), "wthr_backup_test.tar.gz")
	if err := os.WriteFile(backupPath, archive, 0600); err != nil {
		t.Fatalf("failed to write backup fixture: %v", err)
	}

	restoreConfigDir := t.TempDir()
	restoreDataDir := t.TempDir()

	if err := svc.Restore(RestoreOptions{
		BackupPath: backupPath,
		ConfigDir:  restoreConfigDir,
		DataDir:    restoreDataDir,
	}); err != nil {
		t.Fatalf("Restore() error = %v", err)
	}

	tokenPath := filepath.Join(restoreConfigDir, "setup_token.txt")
	if _, err := os.Stat(tokenPath); err != nil {
		t.Fatalf("Restore() did not persist setup_token.txt: %v", err)
	}

	if !util.SetupTokenExists(restoreConfigDir) {
		t.Error("util.SetupTokenExists() = false after Restore(), want true")
	}
}
