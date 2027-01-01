// Package backup - restore functionality per AI.md requirements (Restore)
package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/util"
	"gopkg.in/yaml.v3"
)

// RestoreOptions configures backup restoration per AI.md requirements
type RestoreOptions struct {
	BackupPath string
	Password   string
	ConfigDir  string
	DataDir    string
	ServerDB   *database.Store
	SameServer bool
	Force      bool
	Limits     RestoreLimits
}

// RestoreLimits bounds archive input and extraction work before any restore
// destination is modified.
type RestoreLimits struct {
	MaxArchiveSize  int64
	MaxExpandedSize int64
	MaxFiles        int
	MaxFileSize     int64
	MaxRatio        int64
	MaxPathLength   int
}

func defaultRestoreLimits() RestoreLimits {
	return RestoreLimits{MaxArchiveSize: 20 << 30, MaxExpandedSize: 50 << 30, MaxFiles: 1000000, MaxFileSize: 50 << 30, MaxPathLength: 4096}
}

func (l RestoreLimits) withDefaults() RestoreLimits {
	d := defaultRestoreLimits()
	if l.MaxArchiveSize <= 0 {
		l.MaxArchiveSize = d.MaxArchiveSize
	}
	if l.MaxExpandedSize <= 0 {
		l.MaxExpandedSize = d.MaxExpandedSize
	}
	if l.MaxFiles <= 0 {
		l.MaxFiles = d.MaxFiles
	}
	if l.MaxFileSize <= 0 {
		l.MaxFileSize = d.MaxFileSize
	}
	if l.MaxRatio <= 0 {
		l.MaxRatio = d.MaxRatio
	}
	if l.MaxPathLength <= 0 {
		l.MaxPathLength = d.MaxPathLength
	}
	return l
}

func maxExpandedByRatio(archiveSize, ratio int64) int64 {
	maxInt64 := int64(^uint64(0) >> 1)
	if archiveSize <= 0 || ratio <= 0 {
		return 0
	}
	if archiveSize > maxInt64/ratio {
		return maxInt64
	}
	return archiveSize * ratio
}

type archiveUsage struct {
	files    int
	expanded int64
	longest  int
}

func inspectArchiveUsage(data []byte, limits RestoreLimits) (archiveUsage, error) {
	var usage archiveUsage
	if int64(len(data)) > limits.MaxArchiveSize {
		return usage, fmt.Errorf("ERR_RESTORE_LIMIT: archive exceeds maximum size")
	}
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return usage, fmt.Errorf("invalid backup archive: %w", err)
	}
	defer func() { _ = reader.Close() }()
	tarReader := tar.NewReader(reader)
	maxRatio := int64(0)
	if limits.MaxRatio > 0 {
		maxRatio = maxExpandedByRatio(int64(len(data)), limits.MaxRatio)
	}
	for {
		header, nextErr := tarReader.Next()
		if nextErr == io.EOF {
			return usage, nil
		}
		if nextErr != nil {
			return usage, nextErr
		}
		usage.files++
		if len(header.Name) > usage.longest {
			usage.longest = len(header.Name)
		}
		if usage.files > limits.MaxFiles || usage.longest > limits.MaxPathLength || header.Size < 0 || header.Size > limits.MaxFileSize || header.Size > limits.MaxExpandedSize-usage.expanded || limits.MaxRatio > 0 && header.Size > maxRatio-usage.expanded {
			return usage, fmt.Errorf("ERR_RESTORE_LIMIT: archive exceeds configured extraction limits")
		}
		if header.Typeflag != tar.TypeDir && header.Typeflag != tar.TypeReg {
			return usage, fmt.Errorf("backup archive contains a special entry (%s)", header.Name)
		}
		if _, pathErr := safeExtractPath(os.TempDir(), header.Name); pathErr != nil {
			return usage, pathErr
		}
		usage.expanded += header.Size
	}
}

func checkCombinedArchiveLimits(limits RestoreLimits, archives ...[]byte) error {
	var combined archiveUsage
	for _, data := range archives {
		usage, err := inspectArchiveUsage(data, limits)
		if err != nil {
			return err
		}
		combined.files += usage.files
		combined.expanded += usage.expanded
		if usage.longest > combined.longest {
			combined.longest = usage.longest
		}
		if combined.files > limits.MaxFiles || combined.expanded > limits.MaxExpandedSize || combined.longest > limits.MaxPathLength {
			return fmt.Errorf("ERR_RESTORE_LIMIT: combined restore exceeds configured extraction limits")
		}
	}
	return nil
}

func copyRestoreTree(source, destination string) error {
	return filepath.Walk(source, func(sourcePath string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, sourcePath)
		if err != nil {
			return err
		}
		if relative == "." {
			return nil
		}
		target, err := safeExtractPath(destination, relative)
		if err != nil {
			return err
		}
		if err := rejectRestoreSymlinkPath(destination, target); err != nil {
			return err
		}
		if info.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("staged restore contains a special file")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if filepath.Base(target) == "secrets.yml" || filepath.Base(target) == "restored-server-key.pem" || strings.HasPrefix(filepath.ToSlash(relative), "db/") {
			mode = 0o600
		}
		input, err := os.Open(sourcePath)
		if err != nil {
			return err
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			_ = input.Close()
			return err
		}
		_, copyErr := io.Copy(output, input)
		inputCloseErr := input.Close()
		closeErr := output.Close()
		if copyErr != nil {
			return copyErr
		}
		if inputCloseErr != nil {
			return inputCloseErr
		}
		if closeErr != nil {
			return closeErr
		}
		return os.Chmod(target, mode)
	})
}

// Restore restores from a backup file per AI.md requirements (Restore Verification,
// Restore Behavior). Verification runs first and a failure aborts the restore
// before anything on disk is touched.
func (s *BackupService) Restore(opts RestoreOptions) error {
	limits := opts.Limits.withDefaults()
	// Set defaults
	if opts.ConfigDir == "" {
		opts.ConfigDir = s.configDir
	}
	if opts.DataDir == "" {
		opts.DataDir = s.dataDir
	}

	// Read once, then verify and restore these exact bytes to avoid a
	// verification-to-use race if the archive path changes during restore.
	data, err := readBackupBounded(opts.BackupPath, limits.MaxArchiveSize)
	if err != nil {
		return fmt.Errorf("failed to read backup: %w", err)
	}
	// Per AI.md requirements Restore Verification: "Only proceed with restore if ALL
	// verification checks pass." Verify covers format, decryption, checksum,
	// manifest parsing, and database integrity before the destination is touched.
	if err := s.verifyDataWithLimits(opts.BackupPath, opts.Password, data, limits); err != nil {
		return fmt.Errorf("backup verification failed, restore aborted: %w", err)
	}

	// Decrypt if encrypted per AI.md requirements (Encryption)
	if filepath.Ext(opts.BackupPath) == ".enc" {
		if opts.Password == "" {
			return fmt.Errorf("backup is encrypted, password required")
		}
		decrypted, err := s.decrypt(data, opts.Password)
		if err != nil {
			return fmt.Errorf("decryption failed: %w", err)
		}
		data = decrypted
	}

	// Extract manifest per AI.md requirements (Verification)
	manifest, err := s.extractManifest(data)
	if err != nil {
		return fmt.Errorf("failed to extract manifest: %w", err)
	}
	appSecrets, hasAppSecrets, err := extractAppSecrets(data)
	if err != nil {
		return fmt.Errorf("failed to read backed up application secrets: %w", err)
	}

	baseData := []byte(nil)
	if manifest.Type == "incremental" {
		basePath := filepath.Join(filepath.Dir(opts.BackupPath), manifest.BaseBackup)
		baseData, err = readBackupBounded(basePath, limits.MaxArchiveSize)
		if err != nil {
			return fmt.Errorf("read incremental base: %w", err)
		}
		if strings.HasSuffix(basePath, ".enc") {
			baseData, err = s.decrypt(baseData, opts.Password)
			if err != nil {
				return fmt.Errorf("decrypt incremental base: %w", err)
			}
		}
		if !hasAppSecrets {
			appSecrets, hasAppSecrets, err = extractAppSecrets(baseData)
			if err != nil {
				return fmt.Errorf("read application secrets from incremental base: %w", err)
			}
		}
		if err := checkCombinedArchiveLimits(limits, baseData, data); err != nil {
			return err
		}
	} else if err := checkCombinedArchiveLimits(limits, data); err != nil {
		return err
	}

	// Version check per AI.md requirements (Restore Behavior)
	// Warning shown but proceed with schema updates if needed
	fmt.Printf("Restoring backup created at %s (version %s)\n",
		manifest.CreatedAt.Format("2006-01-02 15:04:05"),
		manifest.AppVersion)

	// Operator tokens belong to the destination host, never to the backup.
	// Preserve the destination value before extracted secrets.yml replaces it.
	currentToken := ""
	if currentSecrets, readErr := os.ReadFile(filepath.Join(opts.ConfigDir, "secrets.yml")); readErr == nil {
		currentToken = serverToken(currentSecrets)
	}

	stagingRoot, err := verifyTempDir()
	if err != nil {
		return fmt.Errorf("create restore staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(stagingRoot) }()
	stagedConfig := filepath.Join(stagingRoot, "config")
	stagedData := filepath.Join(stagingRoot, "data")
	if err := os.MkdirAll(stagedConfig, 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(stagedData, 0700); err != nil {
		return err
	}
	if len(baseData) != 0 {
		if err := s.extractArchiveWithLimits(baseData, stagedConfig, stagedData, limits); err != nil {
			return fmt.Errorf("extract incremental base: %w", err)
		}
		if err := rewriteRestoredExternalTLS(baseData, stagedConfig); err != nil {
			return fmt.Errorf("restore base external TLS configuration: %w", err)
		}
	}
	if err := s.extractArchiveWithLimits(data, stagedConfig, stagedData, limits); err != nil {
		return fmt.Errorf("failed to extract backup: %w", err)
	}
	if err := rewriteRestoredExternalTLS(data, stagedConfig); err != nil {
		return fmt.Errorf("restore external TLS configuration: %w", err)
	}
	if manifest.Type == "incremental" {
		if err := applyDeletedFiles(manifest.Deleted, stagedConfig, stagedData); err != nil {
			return fmt.Errorf("apply incremental deletions: %w", err)
		}
	}
	stagedSecretsPath := filepath.Join(stagedConfig, "secrets.yml")
	secrets, err := os.ReadFile(stagedSecretsPath)
	if os.IsNotExist(err) {
		secrets = []byte("{}\n")
		err = nil
	}
	if err != nil {
		return fmt.Errorf("failed to read staged secrets: %w", err)
	}
	secrets, err = setServerToken(secrets, currentToken)
	if err != nil {
		return fmt.Errorf("failed to preserve destination operator token: %w", err)
	}
	if err := writeRestoredSecretsAtomic(stagedSecretsPath, secrets); err != nil {
		return fmt.Errorf("failed to prepare restored secrets: %w", err)
	}
	if manifest.Type == "incremental" {
		if err := validateDeletedFiles(manifest.Deleted, opts.ConfigDir, opts.DataDir); err != nil {
			return fmt.Errorf("validate incremental deletions: %w", err)
		}
	}
	if err := copyRestoreTree(stagedConfig, opts.ConfigDir); err != nil {
		return fmt.Errorf("apply restored configuration: %w", err)
	}
	if err := copyRestoreTree(stagedData, opts.DataDir); err != nil {
		return fmt.Errorf("apply restored data: %w", err)
	}
	if len(baseData) != 0 {
		if err := rewriteRestoredExternalTLS(baseData, opts.ConfigDir); err != nil {
			return fmt.Errorf("rewrite installed base TLS configuration: %w", err)
		}
	}
	if err := rewriteRestoredExternalTLS(data, opts.ConfigDir); err != nil {
		return fmt.Errorf("rewrite installed TLS configuration: %w", err)
	}
	if manifest.Type == "incremental" {
		if err := applyDeletedFiles(manifest.Deleted, opts.ConfigDir, opts.DataDir); err != nil {
			return fmt.Errorf("apply incremental deletions: %w", err)
		}
	}
	if manifest.SourceDriver == "sqlite" && database.RemoteDatabaseConfigured() {
		serverStore := opts.ServerDB
		if serverStore == nil {
			serverStore = database.GetServerStore()
		}
		if err := seedRemoteFromSQLite(serverStore, database.GetUsersStore(), opts.DataDir); err != nil {
			return fmt.Errorf("seed empty remote database from SQLite backup: %w", err)
		}
	}
	if hasAppSecrets {
		if err := restoreAppSecrets(opts.ServerDB, opts.ConfigDir, opts.DataDir, appSecrets); err != nil {
			return fmt.Errorf("failed to restore application secrets: %w", err)
		}
	}

	if opts.SameServer {
		fmt.Println("Restore completed on the same server.")
		return nil
	}
	// A new server requires primary-admin re-authentication. Reuse the first-run
	// mechanism so the displayed token authenticates against setup validation.
	setupToken, err := util.GenerateSetupToken()
	if err != nil {
		return fmt.Errorf("failed to generate setup token: %w", err)
	}
	if err := util.SaveRecoverySetupToken(opts.ConfigDir, setupToken, "restore"); err != nil {
		return fmt.Errorf("failed to save setup token: %w", err)
	}

	fmt.Println("\n" + strings.Repeat("=", 70))
	fmt.Println("Restore completed. Primary admin re-authentication required.")
	fmt.Println(strings.Repeat("=", 70))
	fmt.Println()
	fmt.Printf("A new setup token has been generated:\n\n")
	fmt.Printf("  Setup Token: %s\n\n", setupToken)
	fmt.Printf("Go to: https://{fqdn}:{port}/admin\n\n")
	fmt.Println("Enter the setup token to verify you are the server administrator.")
	fmt.Println("Your existing password and settings will be preserved.")
	fmt.Println(strings.Repeat("=", 70))

	return nil
}

func applyDeletedFiles(names []string, configDir, dataDir string) error {
	if err := validateDeletedFiles(names, configDir, dataDir); err != nil {
		return err
	}
	for _, name := range names {
		base := dataDir
		if name == "server.yml" || name == "secrets.yml" || strings.HasPrefix(name, "server.d/") || strings.HasPrefix(name, "server.d/") || strings.HasPrefix(name, "template/") || strings.HasPrefix(name, "theme/") || strings.HasPrefix(name, "ssl/") || strings.HasPrefix(name, "security/") {
			base = configDir
		}
		path, err := safeExtractPath(base, name)
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func validateDeletedFiles(names []string, configDir, dataDir string) error {
	for _, name := range names {
		if name == "" || filepath.IsAbs(name) || strings.ContainsRune(name, 0) || strings.Contains(name, "..") {
			return fmt.Errorf("incremental contains an invalid deleted path")
		}
		base := dataDir
		if name == "server.yml" || name == "secrets.yml" || strings.HasPrefix(name, "server.d/") || strings.HasPrefix(name, "server.d/") || strings.HasPrefix(name, "template/") || strings.HasPrefix(name, "theme/") || strings.HasPrefix(name, "ssl/") || strings.HasPrefix(name, "security/") {
			base = configDir
		}
		path, err := safeExtractPath(base, name)
		if err != nil {
			return err
		}
		if err := rejectRestoreSymlinkPath(base, path); err != nil {
			return err
		}
	}
	return nil
}

func extractAppSecrets(archiveData []byte) (secrets []appSecretBackupRow, found bool, retErr error) {
	gzReader, err := gzip.NewReader(bytes.NewReader(archiveData))
	if err != nil {
		return nil, false, err
	}
	defer func() {
		if closeErr := gzReader.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close backup gzip reader: %w", closeErr)
		}
	}()
	tarReader := tar.NewReader(gzReader)
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		if header.Name != "app_secrets.json" {
			continue
		}
		var secrets []appSecretBackupRow
		if err := json.NewDecoder(io.LimitReader(tarReader, header.Size+1)).Decode(&secrets); err != nil {
			return nil, false, err
		}
		if secrets == nil {
			return nil, false, fmt.Errorf("app_secrets.json must contain an array")
		}
		return secrets, true, nil
	}
}

func restoreAppSecrets(store *database.Store, configDir, dataDir string, secrets []appSecretBackupRow) error {
	closeStore := false
	if store == nil {
		store = database.GetServerStore()
	}
	if store == nil && database.RemoteDatabaseConfigured() {
		return writePendingAppSecrets(configDir, secrets)
	}
	if store == nil {
		if database.RemoteDatabaseConfigured() {
			return fmt.Errorf("remote database is configured but no live database connection is available")
		}
		path := filepath.Join(dataDir, "db", "server.db")
		if _, err := os.Stat(path); err == nil {
			var openErr error
			store, openErr = database.OpenSQLite(path, 1)
			if openErr != nil {
				return openErr
			}
			closeStore = true
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	if closeStore {
		defer func() { _ = store.Close() }()
	}
	if store == nil {
		return writePendingAppSecrets(configDir, secrets)
	}
	if database.RemoteDatabaseConfigured() {
		var existing int
		if err := database.QueryRowContext(context.Background(), store, database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM app_secrets").Scan(&existing); err != nil {
			return fmt.Errorf("check remote application secrets before restore: %w", err)
		}
		if existing > 0 {
			return nil
		}
	}
	return writeAppSecrets(store, secrets)
}

func writeAppSecrets(store *database.Store, secrets []appSecretBackupRow) error {
	if store == nil {
		return fmt.Errorf("server database is unavailable")
	}
	return store.Write(context.Background(), func(tx *sql.Tx) error {
		for _, secret := range secrets {
			if secret.Name == "" {
				return fmt.Errorf("app_secrets.json contains an empty secret name")
			}
			updatedAt := secret.UpdatedAt
			if updatedAt == nil {
				updatedAt = time.Now().UTC()
			}
			_, err := tx.Exec(`INSERT INTO app_secrets (name, value, version, updated_at) VALUES (?, ?, ?, ?)
				ON CONFLICT(name) DO UPDATE SET value = excluded.value, version = excluded.version, updated_at = excluded.updated_at`,
				secret.Name, secret.Value, secret.Version, updatedAt)
			if err != nil {
				return fmt.Errorf("restore app_secrets row %q: %w", secret.Name, err)
			}
		}
		return nil
	})
}

func writePendingAppSecrets(configDir string, secrets []appSecretBackupRow) error {
	if len(secrets) == 0 {
		return nil
	}
	data, err := json.Marshal(secrets)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return err
	}
	return writeRestoredSecretsAtomic(filepath.Join(configDir, ".app_secrets.restore.json"), data)
}

// ApplyPendingAppSecrets imports a backup's app_secrets snapshot after the
// server's configured database is initialized, then removes the private
// one-shot restore payload only after the transaction commits.
func ApplyPendingAppSecrets(configDir string, store *database.Store) error {
	if store == nil {
		return fmt.Errorf("server database is unavailable")
	}
	path := filepath.Join(configDir, ".app_secrets.restore.json")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var secrets []appSecretBackupRow
	if err := json.Unmarshal(data, &secrets); err != nil {
		return fmt.Errorf("decode pending app_secrets restore: %w", err)
	}
	if secrets == nil {
		return fmt.Errorf("pending app_secrets restore must contain an array")
	}
	if database.RemoteDatabaseConfigured() {
		var existing int
		if err := database.QueryRowContext(context.Background(), store, database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM app_secrets").Scan(&existing); err != nil {
			return fmt.Errorf("check remote application secrets before restore: %w", err)
		}
		if existing > 0 {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
			return nil
		}
	}
	if err := writeAppSecrets(store, secrets); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func readBackupBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("backup archive exceeds maximum size of %d bytes", limit)
	}
	return data, nil
}

// extractManifest reads manifest.json from archive
func (s *BackupService) extractManifest(archiveData []byte) (*Manifest, error) {
	// Create gzip reader
	gzReader, err := gzip.NewReader(bytes.NewReader(archiveData))
	if err != nil {
		return nil, fmt.Errorf("failed to create gzip reader: %w", err)
	}
	defer func() { _ = gzReader.Close() }()

	// Create tar reader
	tarReader := tar.NewReader(gzReader)

	// Find manifest.json
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}

		if header.Name == "manifest.json" {
			manifestData, err := io.ReadAll(tarReader)
			if err != nil {
				return nil, err
			}

			var manifest Manifest
			if err := json.Unmarshal(manifestData, &manifest); err != nil {
				return nil, err
			}

			return &manifest, nil
		}
	}

	return nil, fmt.Errorf("manifest.json not found in backup")
}

// extractArchive extracts all files from archive to destination directories
func (s *BackupService) extractArchive(archiveData []byte, configDir, dataDir string) error {
	return s.extractArchiveWithLimits(archiveData, configDir, dataDir, defaultRestoreLimits())
}

func (s *BackupService) extractArchiveWithLimits(archiveData []byte, configDir, dataDir string, limits RestoreLimits) error {
	limits = limits.withDefaults()
	if int64(len(archiveData)) > limits.MaxArchiveSize {
		return fmt.Errorf("backup archive exceeds maximum size")
	}
	// Create gzip reader
	gzReader, err := gzip.NewReader(bytes.NewReader(archiveData))
	if err != nil {
		return fmt.Errorf("failed to create gzip reader: %w", err)
	}
	defer func() { _ = gzReader.Close() }()

	// Create tar reader
	tarReader := tar.NewReader(gzReader)

	var expanded int64
	files := 0
	maxRatioBytes := int64(0)
	if limits.MaxRatio > 0 {
		maxRatioBytes = maxExpandedByRatio(int64(len(archiveData)), limits.MaxRatio)
	}
	// Extract each file
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		files++
		if files > limits.MaxFiles {
			return fmt.Errorf("backup archive exceeds maximum file count of %d", limits.MaxFiles)
		}
		if len(header.Name) > limits.MaxPathLength {
			return fmt.Errorf("backup archive path exceeds maximum length of %d", limits.MaxPathLength)
		}
		if header.Size < 0 || header.Size > limits.MaxFileSize {
			return fmt.Errorf("archive member %s exceeds maximum file size", header.Name)
		}
		if header.Size > limits.MaxExpandedSize-expanded || limits.MaxRatio > 0 && header.Size > maxRatioBytes-expanded {
			return fmt.Errorf("backup archive exceeds extraction limits")
		}
		expanded += header.Size

		// Reject symlinks and hard links: an archive member that resolves to a
		// link can redirect a later write outside the destination entirely.
		if header.Typeflag == tar.TypeSymlink || header.Typeflag == tar.TypeLink {
			return fmt.Errorf("backup archive contains a link entry (%s)", header.Name)
		}
		if header.Typeflag != tar.TypeDir && header.Typeflag != tar.TypeReg {
			return fmt.Errorf("backup archive contains a special entry (%s)", header.Name)
		}

		// Skip manifest.json (already extracted)
		if header.Name == "manifest.json" {
			continue
		}
		if header.Name == "app_secrets.json" {
			continue
		}

		// Determine destination path per AI.md requirements backup contents
		var destPath string
		var baseDir string
		mode := os.FileMode(0o644)
		if header.Name == "ssl-external/server-cert" {
			baseDir = configDir
			destPath = filepath.Join(configDir, "ssl", "restored-server-cert.pem")
		} else if header.Name == "ssl-external/server-key" {
			baseDir = configDir
			destPath = filepath.Join(configDir, "ssl", "restored-server-key.pem")
			mode = 0o600
		} else if strings.HasPrefix(header.Name, "ssl-external/") {
			return fmt.Errorf("unsupported external TLS archive member %q", header.Name)
		} else if header.Name == "server.yml" || header.Name == "secrets.yml" || strings.HasPrefix(header.Name, "server.d/") || strings.HasPrefix(header.Name, "server.d/") || strings.HasPrefix(header.Name, "template/") ||
			strings.HasPrefix(header.Name, "theme/") || strings.HasPrefix(header.Name, "ssl/") || strings.HasPrefix(header.Name, "security/") {
			baseDir = configDir
		} else {
			baseDir = dataDir
		}

		// Reject traversal. The prefix tests above run against the raw member
		// name, so "../../etc/template/x" matches "template/" only after
		// escaping — safeExtractPath is what actually confines the write.
		if destPath == "" {
			destPath, err = safeExtractPath(baseDir, header.Name)
			if err != nil {
				return err
			}
		}
		if err := rejectRestoreSymlinkPath(baseDir, destPath); err != nil {
			return err
		}

		// Create directory if needed
		if header.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(destPath, os.FileMode(header.Mode)); err != nil {
				return err
			}
			if err := rejectRestoreSymlinkPath(baseDir, destPath); err != nil {
				return err
			}
			continue
		}

		// Ensure parent directory exists
		if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
			return err
		}
		if err := rejectRestoreSymlinkPath(baseDir, destPath); err != nil {
			return err
		}

		// Extract file per AI.md requirements (Restore Behavior)
		// "Overwrites current config and database"
		if header.Name == "secrets.yml" {
			mode = 0o600
		}
		outFile, err := os.OpenFile(destPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			return err
		}

		_, copyErr := io.Copy(outFile, tarReader)
		closeErr := outFile.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return fmt.Errorf("failed to close restored file: %w", closeErr)
		}
		if err := os.Chmod(destPath, mode); err != nil {
			return err
		}
	}

	return nil
}

func rewriteRestoredExternalTLS(archiveData []byte, configDir string) error {
	certPresent, err := archiveHasMember(archiveData, "ssl-external/server-cert")
	if err != nil {
		return err
	}
	keyPresent, err := archiveHasMember(archiveData, "ssl-external/server-key")
	if err != nil {
		return err
	}
	if !certPresent && !keyPresent {
		return nil
	}
	configPath := filepath.Join(configDir, "server.yml")
	data, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("restored server.yml has no mapping root")
	}
	if certPresent {
		if err := setYAMLStringPath(doc.Content[0], []string{"server", "ssl", "cert"}, filepath.Join(configDir, "ssl", "restored-server-cert.pem")); err != nil {
			return err
		}
	}
	if keyPresent {
		if err := setYAMLStringPath(doc.Content[0], []string{"server", "ssl", "key"}, filepath.Join(configDir, "ssl", "restored-server-key.pem")); err != nil {
			return err
		}
	}
	encoded, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	return writeRestoredSecretsAtomic(configPath, encoded)
}

func archiveHasMember(archiveData []byte, name string) (found bool, retErr error) {
	gzReader, err := gzip.NewReader(bytes.NewReader(archiveData))
	if err != nil {
		return false, err
	}
	defer func() {
		if closeErr := gzReader.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close backup gzip reader: %w", closeErr)
		}
	}()
	tarReader := tar.NewReader(gzReader)
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if header.Name == name {
			return true, nil
		}
	}
}

func setYAMLStringPath(root *yaml.Node, parts []string, value string) error {
	if root == nil || root.Kind != yaml.MappingNode || len(parts) == 0 {
		return fmt.Errorf("invalid YAML config path")
	}
	current := root
	for _, part := range parts[:len(parts)-1] {
		var next *yaml.Node
		for index := 0; index+1 < len(current.Content); index += 2 {
			if current.Content[index].Value == part {
				next = current.Content[index+1]
				break
			}
		}
		if next == nil {
			next = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			current.Content = append(current.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: part}, next)
		}
		if next.Kind != yaml.MappingNode {
			return fmt.Errorf("YAML config path crosses a non-mapping node")
		}
		current = next
	}
	last := parts[len(parts)-1]
	for index := 0; index+1 < len(current.Content); index += 2 {
		if current.Content[index].Value == last {
			current.Content[index+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
			return nil
		}
	}
	current.Content = append(current.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: last}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
	return nil
}

func writeRestoredSecretsAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".secrets-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func rejectRestoreSymlinkPath(baseDir, targetPath string) error {
	base, err := filepath.Abs(baseDir)
	if err != nil {
		return err
	}
	target, err := filepath.Abs(targetPath)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(base, target)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("restore path escapes its destination directory")
	}
	current := base
	paths := append([]string{current}, strings.Split(relative, string(filepath.Separator))...)
	for _, path := range paths {
		if path != current {
			current = filepath.Join(current, path)
		}
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("inspect restore path %s: %w", current, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("restore path contains a symbolic link: %s", current)
		}
	}
	return nil
}
