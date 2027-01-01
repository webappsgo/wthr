// Package backup implements backup and restore functionality per AI.md requirements
// (Backup & Restore Command).
package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	projectpaths "github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/privilege"
	"github.com/webappsgo/wthr/src/util"
	"golang.org/x/crypto/argon2"
	"gopkg.in/yaml.v3"
)

// manifestEntryName is the archive member holding the backup manifest
const manifestEntryName = "manifest.json"

// ErrComplianceEncryptionRequired reports that compliance mode blocks an
// unencrypted backup until an encryption password is supplied.
var ErrComplianceEncryptionRequired = errors.New("compliance mode requires an encryption password for backups")

// ResolveDir returns the directory that holds backup archives for a given data dir
// (AI.md requirements GetBackupDir): BACKUP_DIR, then the system backup directory when writable,
// then {data_dir}/backup in system mode or the user backup directory in user mode. Every
// reader and writer (admin API, scheduler retention sweep, CLI) resolves the directory
// through this one function, so a backup stays visible to all of them.
func ResolveDir(dataDir string) string {
	home, _ := os.UserHomeDir()

	return util.ResolveBackupDir(runtime.GOOS, util.IsSystemMode(), home, os.Getenv, util.IsDirWritable,
		privilege.InternalOrg, privilege.InternalName, dataDir)
}

// Manifest represents backup metadata per AI.md requirements (Backup Format)
type Manifest struct {
	Version          string         `json:"version"`
	CreatedAt        time.Time      `json:"created_at"`
	CreatedBy        string         `json:"created_by"`
	AppVersion       string         `json:"app_version"`
	SourceDriver     string         `json:"source_driver"`
	Contents         []string       `json:"contents"`
	Encrypted        bool           `json:"encrypted"`
	EncryptionMethod string         `json:"encryption_method,omitempty"`
	Type             string         `json:"type,omitempty"`
	SnapshotAt       time.Time      `json:"snapshot_at,omitempty"`
	BaseBackup       string         `json:"base_backup,omitempty"`
	BaseSHA256       string         `json:"base_sha256,omitempty"`
	Deleted          []string       `json:"deleted,omitempty"`
	Files            []ManifestFile `json:"files"`
	SHA256           string         `json:"sha256"`
}

// ManifestFile describes one archived file for canonical manifest checksums.
type ManifestFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	MTime  int64  `json:"mtime"`
	SHA256 string `json:"sha256"`
}

// Backup kind values recognized by BackupOptions.Kind, controlling which
// filename format Create auto-generates when OutputPath is empty, per AI.md
// PART 22's "Backup Files Created" table (lines 36453-36471):
//   - KindManual (default/""): {project_name}_backup_YYYY-MM-DD_HHMMSS.tar.gz[.enc],
//     one new file per call, counted under max_backups. Used by the CLI/API
//     "backup [filename]" command and any caller that doesn't set Kind.
//   - KindDailyFull: {project_name}_backup_YYYY-MM-DD.tar.gz[.enc], date-only
//     (no time), one per calendar day, counted under max_backups. Used by the
//     scheduled backup_daily task (02:00).
//   - KindDailyIncremental: {project_name}-daily.tar.gz[.enc], a single fixed
//     filename replaced in place every run - never counted by the retention
//     sweep's count-based tiers.
//   - KindHourlyIncremental: {project_name}-hourly.tar.gz[.enc], same
//     replaced-in-place behavior as KindDailyIncremental, on an hourly cadence.
const (
	KindManual            = ""
	KindDailyFull         = "daily_full"
	KindDailyIncremental  = "daily_incremental"
	KindHourlyIncremental = "hourly_incremental"
)

// BackupOptions configures backup creation per AI.md requirements
type BackupOptions struct {
	ConfigDir    string
	DataDir      string
	ServerDB     *database.Store
	UsersDB      *database.Store
	Snapshots    *SnapshotSet
	OutputPath   string
	Password     string
	IncludeSSL   bool
	IncludeData  bool
	CreatedBy    string
	AppVersion   string
	SourceDriver string
	// Kind selects the auto-generated filename format when OutputPath is
	// empty - see the Kind* constants above. Ignored when OutputPath is set
	// explicitly.
	Kind string
	// Retention controls the tiered pruning sweep per AI.md requirements
	// (Backup Retention). Nil uses DefaultRetention().
	Retention *RetentionConfig
	// BaseBackup is set by incremental backup callers; the name is recorded in
	// both the manifest and the cleartext encrypted header.
	BaseBackup     string
	SnapshotAt     time.Time
	DeferRetention bool
}

// SnapshotSet contains SQLite snapshots captured before archive file reads.
type SnapshotSet struct {
	Directory string
	Files     map[string]string
}

// Close removes this backup run's temporary database snapshots.
func (s *SnapshotSet) Close() error {
	if s == nil || s.Directory == "" {
		return nil
	}
	return os.RemoveAll(s.Directory)
}

// EnsureBackupDir applies the project directory permissions and verifies the
// exact backup destination is writable; backup writers never fall back elsewhere.
func EnsureBackupDir(directory string) error {
	if err := projectpaths.EnsureDir(directory, util.IsSystemMode()); err != nil {
		return fmt.Errorf("backup directory unavailable (%s): %w", backupDirectoryDetails(directory), err)
	}
	return nil
}

func backupDirectoryDetails(directory string) string {
	owner := "unknown"
	mode := "missing"
	if info, err := os.Stat(directory); err == nil {
		mode = fmt.Sprintf("%04o", info.Mode().Perm())
		value := reflect.ValueOf(info.Sys())
		if value.IsValid() && value.Kind() == reflect.Pointer && !value.IsNil() {
			uid := value.Elem().FieldByName("Uid")
			if uid.IsValid() && uid.CanUint() {
				ownerID := strconv.FormatUint(uid.Uint(), 10)
				if account, lookupErr := user.LookupId(ownerID); lookupErr == nil {
					owner = account.Username
				} else {
					owner = ownerID
				}
			}
		}
	}
	runningUser := "unknown"
	if account, err := user.Current(); err == nil {
		runningUser = account.Username
	}
	return fmt.Sprintf("path=%s owner=%s mode=%s running_user=%s", directory, owner, mode, runningUser)
}

// CreateSQLiteSnapshots captures the local server and user databases through
// their canonical SQLite write handles before backup files are collected.
func CreateSQLiteSnapshots(dataDir, backupDir string, serverDB, usersDB *database.Store) (*SnapshotSet, error) {
	set := &SnapshotSet{Files: map[string]string{}}
	if database.RemoteDatabaseConfigured() {
		return set, nil
	}
	if err := EnsureBackupDir(backupDir); err != nil {
		return nil, err
	}
	directory, err := os.MkdirTemp(backupDir, ".wthr-snapshot-*")
	if err != nil {
		return nil, fmt.Errorf("create SQLite snapshot staging directory: %w", err)
	}
	set.Directory = directory
	if serverDB == nil {
		serverDB = database.GetServerStore()
	}
	if usersDB == nil {
		usersDB = database.GetUsersStore()
	}
	for _, item := range []struct {
		name  string
		store *database.Store
	}{
		{name: "db/server.db", store: serverDB},
		{name: "db/users.db", store: usersDB},
	} {
		source := filepath.Join(dataDir, filepath.FromSlash(item.name))
		if _, err := os.Stat(source); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			_ = set.Close()
			return nil, fmt.Errorf("inspect %s for backup: %w", filepath.Base(source), err)
		}
		if item.store == nil || !item.store.IsSQLite() {
			_ = set.Close()
			return nil, fmt.Errorf("local SQLite store for %s is unavailable; refusing a live-file copy", filepath.Base(source))
		}
		destination := filepath.Join(directory, filepath.Base(source))
		if err := item.store.SnapshotSQLite(context.Background(), destination); err != nil {
			_ = set.Close()
			return nil, fmt.Errorf("snapshot %s: %w", filepath.Base(source), err)
		}
		set.Files[item.name] = destination
	}
	return set, nil
}

// SweepUnverifiedBackups removes only known backup artifacts that fail full
// verification. Encrypted archives with another password remain untouched.
func SweepUnverifiedBackups(directory, password string) ([]string, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, fmt.Errorf("read backup directory %s: %w", directory, err)
	}
	service := New("", "")
	var removed []string
	for _, entry := range entries {
		if entry.IsDir() {
			if strings.HasPrefix(entry.Name(), ".wthr-snapshot-") {
				path := filepath.Join(directory, entry.Name())
				if err := os.RemoveAll(path); err != nil {
					return removed, fmt.Errorf("remove stale SQLite snapshot staging directory %s: %w", entry.Name(), err)
				}
				removed = append(removed, entry.Name())
			}
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		isPending := pendingDailyNamePattern.MatchString(name)
		isPartial := strings.HasPrefix(name, ".wthr-partial-") && (strings.HasSuffix(name, ".gz") || strings.HasSuffix(name, ".enc"))
		if !isPending && !isPartial {
			continue
		}
		path := filepath.Join(directory, name)
		if strings.HasSuffix(name, ".enc") {
			data, readErr := readBackupBounded(path, defaultRestoreLimits().MaxArchiveSize)
			if readErr != nil {
				if errors.Is(readErr, os.ErrNotExist) {
					continue
				}
				return removed, fmt.Errorf("inspect encrypted backup %s: %w", name, readErr)
			}
			_, headerErr := ParseEncryptedHeader(data)
			if headerErr != nil {
				if err := os.Remove(path); err != nil {
					return removed, fmt.Errorf("remove corrupt backup %s: %w", name, err)
				}
				removed = append(removed, name)
				continue
			}
			if password == "" || !BackupHeaderMatchesPassword(data, password) {
				continue
			}
		}
		if err := service.VerifyWithLimits(path, password, defaultRestoreLimits()); err != nil {
			if strings.HasSuffix(name, ".enc") && password == "" {
				continue
			}
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return removed, fmt.Errorf("remove unverified backup %s: %w", name, err)
			}
			removed = append(removed, name)
		}
	}
	return removed, nil
}

// BackupService handles backup operations per AI.md requirements
type BackupService struct {
	configDir string
	dataDir   string
}

// New creates a new BackupService
func New(configDir, dataDir string) *BackupService {
	return &BackupService{
		configDir: configDir,
		dataDir:   dataDir,
	}
}

// CreateBackupArchive creates a new backup per AI.md requirements (Backup & Restore)
// Follows complete backup workflow with verification and cleanup.
// The second return value lists backup filenames deleted by the tiered
// retention sweep (AI.md requirements's "backup.retention_cleanup" audit event) -
// callers with DB access log it, callers without (the CLI) may discard it.
func (s *BackupService) CreateBackupArchive(opts BackupOptions) (string, []string, error) {
	if cfg := config.GetGlobalConfig(); cfg != nil && cfg.Server.Compliance.Enabled() && opts.Password == "" {
		return "", nil, ErrComplianceEncryptionRequired
	}

	// Set defaults
	if opts.ConfigDir == "" {
		opts.ConfigDir = s.configDir
	}
	if opts.DataDir == "" {
		opts.DataDir = s.dataDir
	}
	if opts.SnapshotAt.IsZero() {
		opts.SnapshotAt = time.Now().UTC()
	}
	if strings.TrimSpace(opts.SourceDriver) == "" {
		var err error
		opts.SourceDriver, err = backupSourceDriver()
		if err != nil {
			return "", nil, err
		}
	}
	if opts.SourceDriver != "sqlite" {
		log.Printf("INFO: remote database %s is excluded from the backup; app_secrets is included", opts.SourceDriver)
	}
	if err := validateManifestSourceDriver(&Manifest{SourceDriver: opts.SourceDriver}); err != nil {
		return "", nil, err
	}
	var baseManifest *Manifest
	if opts.Kind == KindDailyIncremental || opts.Kind == KindHourlyIncremental {
		basePath, err := newestFullBackup(ResolveDir(opts.DataDir))
		if err != nil {
			return "", nil, err
		}
		if basePath == "" {
			return "", nil, nil
		}
		baseEncrypted := strings.HasSuffix(basePath, ".enc")
		if baseEncrypted != (opts.Password != "") {
			log.Printf("INFO: backup encryption state changed; skipping incremental based on %s", filepath.Base(basePath))
			return "", nil, nil
		}
		if baseEncrypted {
			data, readErr := readBackupBounded(basePath, defaultRestoreLimits().MaxArchiveSize)
			if readErr != nil {
				return "", nil, readErr
			}
			if _, headerErr := ParseEncryptedHeader(data); headerErr != nil {
				log.Printf("WARNING: corrupt backup encryption header; skipping incremental based on %s", filepath.Base(basePath))
				return "", nil, nil
			}
			if !BackupHeaderMatchesPassword(data, opts.Password) {
				log.Printf("INFO: backup encryption password changed; skipping incremental based on %s", filepath.Base(basePath))
				return "", nil, nil
			}
		}
		baseManifest, err = s.manifestFromBackup(basePath, opts.Password)
		if err != nil {
			return "", nil, fmt.Errorf("read incremental base %s: %w", filepath.Base(basePath), err)
		}
		opts.BaseBackup = filepath.Base(basePath)
	}
	if opts.OutputPath == "" {
		ext := ".tar.gz"
		if opts.Password != "" {
			ext = ".tar.gz.enc"
		}
		// The directory is "backups" (plural) because that is what
		// path.Paths.BackupDir resolves to, and every reader - the admin API,
		// the CLI list and the retention sweep - looks there. This used to
		// write to "backup" (singular), so a backup created here was invisible
		// to every one of those readers and the retention sweep never saw it.
		var filename string
		switch opts.Kind {
		case KindDailyFull:
			// Date-only per AI.md requirements's "Backup Files Created" table -
			// one full backup per calendar day, distinct from the
			// timestamped manual/CLI/API format.
			filename = fmt.Sprintf("wthr_backup_%s%s", opts.SnapshotAt.Format("2006-01-02"), ext)
		case KindDailyIncremental:
			// Fixed filename, replaced in place every run - AI.md requirements:
			// "always exactly 1 file".
			filename = "wthr-daily" + ext
		case KindHourlyIncremental:
			filename = "wthr-hourly" + ext
		default:
			// Manual/CLI/API backups per AI.md requirements (Backup Files Created):
			// wthr_backup_YYYY-MM-DD_HHMMSS.tar.gz[.enc]
			filename = fmt.Sprintf("wthr_backup_%s%s", opts.SnapshotAt.Format("2006-01-02_150405"), ext)
		}
		backupDir := ResolveDir(opts.DataDir)
		if opts.Kind == KindDailyFull {
			if _, err := os.Stat(filepath.Join(backupDir, filename)); err == nil {
				dayStart := time.Date(opts.SnapshotAt.UTC().Year(), opts.SnapshotAt.UTC().Month(), opts.SnapshotAt.UTC().Day(), 0, 0, 0, 0, time.UTC)
				found := false
				for offset := 0; offset < 86400; offset++ {
					candidateTime := dayStart.Add(time.Duration(offset) * time.Second)
					filename = fmt.Sprintf("wthr_backup_%s%s", candidateTime.Format("2006-01-02_150405"), ext)
					if _, err := os.Stat(filepath.Join(backupDir, filename)); errors.Is(err, os.ErrNotExist) {
						found = true
						break
					} else if err != nil {
						return "", nil, err
					}
				}
				if !found {
					return "", nil, fmt.Errorf("no unused full backup name remains for %s", opts.SnapshotAt.Format("2006-01-02"))
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return "", nil, err
			}
		}
		opts.OutputPath = filepath.Join(backupDir, filename)
	}

	backupDir := filepath.Dir(opts.OutputPath)
	if err := EnsureBackupDir(backupDir); err != nil {
		return "", nil, err
	}
	if opts.Kind != KindDailyIncremental && opts.Kind != KindHourlyIncremental {
		if _, err := os.Lstat(opts.OutputPath); err == nil {
			return "", nil, fmt.Errorf("backup destination already exists: %s", filepath.Base(opts.OutputPath))
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", nil, fmt.Errorf("inspect backup destination: %w", err)
		}
	}
	if opts.Snapshots == nil {
		cacheTempDir, tempErr := backupTempDir()
		if tempErr != nil {
			return "", nil, tempErr
		}
		snapshots, snapshotErr := CreateSQLiteSnapshots(opts.DataDir, cacheTempDir, opts.ServerDB, opts.UsersDB)
		if snapshotErr != nil {
			return "", nil, snapshotErr
		}
		opts.Snapshots = snapshots
		defer func() { _ = snapshots.Close() }()
	}

	// Collect files to backup per AI.md requirements (Backup Contents)
	files, err := s.collectFiles(opts)
	if err != nil {
		return "", nil, fmt.Errorf("failed to collect files: %w", err)
	}
	externalTLS, referencedTLS, err := collectTLSFiles(opts.ConfigDir)
	if err != nil {
		return "", nil, fmt.Errorf("collect referenced TLS files: %w", err)
	}
	files = appendUnique(files, referencedTLS...)
	archiveSources := make(map[string]string, len(externalTLS)+len(opts.Snapshots.Files))
	for name, source := range externalTLS {
		archiveSources[name] = source
	}
	for name, source := range opts.Snapshots.Files {
		archiveSources[name] = source
	}
	appSecretStore := opts.ServerDB
	if snapshotPath := opts.Snapshots.Files["db/server.db"]; snapshotPath != "" {
		appSecretStore, err = database.OpenSQLite(snapshotPath, 1)
		if err != nil {
			return "", nil, fmt.Errorf("open server database snapshot for application secrets: %w", err)
		}
		defer func() { _ = appSecretStore.Close() }()
	}
	appSecrets, err := readAppSecrets(appSecretStore, opts.DataDir)
	if err != nil {
		return "", nil, fmt.Errorf("failed to export application secrets: %w", err)
	}

	// Create manifest per AI.md requirements (Backup Format)
	manifest := Manifest{
		Version:      "1.0.0",
		CreatedAt:    opts.SnapshotAt,
		CreatedBy:    opts.CreatedBy,
		AppVersion:   opts.AppVersion,
		SourceDriver: opts.SourceDriver,
		Contents:     files,
		Encrypted:    opts.Password != "",
		Type:         "full",
		SnapshotAt:   opts.SnapshotAt,
	}
	if opts.Kind == KindDailyIncremental || opts.Kind == KindHourlyIncremental {
		manifest.Type = "incremental"
		manifest.BaseBackup = opts.BaseBackup
	}
	manifest.Files, manifest.SHA256, err = collectManifestFiles(opts.ConfigDir, opts.DataDir, files, appSecrets, archiveSources)
	if err != nil {
		return "", nil, fmt.Errorf("collect backup manifest files: %w", err)
	}
	if err := restoreDatabaseSourceMtimes(manifest.Files, opts.Snapshots, opts.DataDir); err != nil {
		return "", nil, fmt.Errorf("read SQLite source metadata: %w", err)
	}
	if baseManifest != nil {
		files = nil
		baseFiles := make(map[string]ManifestFile, len(baseManifest.Files))
		for _, item := range baseManifest.Files {
			baseFiles[item.Path] = item
		}
		currentFiles := make(map[string]ManifestFile, len(manifest.Files))
		for _, item := range manifest.Files {
			currentFiles[item.Path] = item
			if old, ok := baseFiles[item.Path]; !ok || old.Size != item.Size || old.MTime != item.MTime || old.SHA256 != item.SHA256 {
				files = append(files, filepath.FromSlash(item.Path))
			}
		}
		for name := range baseFiles {
			if _, ok := currentFiles[name]; !ok {
				manifest.Deleted = append(manifest.Deleted, name)
			}
		}
		manifest.Contents = append([]string(nil), files...)
		sort.Strings(manifest.Deleted)
		manifest.Files, manifest.SHA256, err = collectManifestFiles(opts.ConfigDir, opts.DataDir, files, appSecrets, archiveSources)
		if err != nil {
			return "", nil, fmt.Errorf("collect incremental manifest files: %w", err)
		}
		if err := restoreDatabaseSourceMtimes(manifest.Files, opts.Snapshots, opts.DataDir); err != nil {
			return "", nil, fmt.Errorf("read SQLite source metadata: %w", err)
		}
		manifest.BaseSHA256 = baseManifest.SHA256
		if manifest.BaseSHA256 == "" {
			return "", nil, fmt.Errorf("incremental base manifest has no sha256 checksum")
		}
	}
	if manifest.Encrypted {
		// Per AI.md requirements (Encryption)
		manifest.EncryptionMethod = "AES-256-GCM"
	}

	// Create tar.gz archive in memory per AI.md requirements (Backup Format)
	// "Unencrypted archive never touches disk"
	// createArchive embeds the content checksum in the archived manifest itself
	archiveData, _, err := s.createArchiveWithPayloads(opts.ConfigDir, opts.DataDir, files, manifest, appSecrets, archiveSources)
	if err != nil {
		return "", nil, fmt.Errorf("failed to create archive: %w", err)
	}

	// Encrypt if password provided per AI.md requirements (Encryption)
	var finalData []byte
	if opts.Password != "" {
		encrypted, err := s.encryptWithBase(archiveData, opts.Password, manifest.BaseBackup)
		if err != nil {
			return "", nil, fmt.Errorf("failed to encrypt backup: %w", err)
		}
		finalData = encrypted
	} else {
		finalData = archiveData
	}

	// Verify a same-directory partial file before publishing it at its final
	// name, so a crash cannot leave a truncated archive that looks complete.
	partial, err := os.CreateTemp(backupDir, ".wthr-partial-*"+filepath.Ext(opts.OutputPath))
	if err != nil {
		return "", nil, fmt.Errorf("create partial backup file: %w", err)
	}
	partialPath := partial.Name()
	if err := partial.Close(); err != nil {
		_ = os.Remove(partialPath)
		return "", nil, fmt.Errorf("close partial backup file: %w", err)
	}
	defer func() { _ = os.Remove(partialPath) }()
	if err := os.WriteFile(partialPath, finalData, 0600); err != nil {
		return "", nil, fmt.Errorf("failed to write backup file: %w", err)
	}

	// Verify backup per AI.md requirements (Verification)
	// "Every backup is verified immediately after creation"
	if err := s.Verify(partialPath, opts.Password); err != nil {
		return "", nil, fmt.Errorf("backup verification failed: %w", err)
	}
	if err := replaceBackupFile(partialPath, opts.OutputPath); err != nil {
		return "", nil, fmt.Errorf("publish verified backup file: %w", err)
	}

	// Apply tiered retention per AI.md requirements (Backup Retention)
	// "Only delete old backups if new backup passes ALL verification checks"
	retention := DefaultRetention()
	if opts.Retention != nil {
		retention = *opts.Retention
	}
	var deleted []string
	if opts.Kind != KindDailyIncremental && !opts.DeferRetention {
		totalBytes, _ := VolumeTotalBytes(backupDir)
		deleted, err = applyRetention(backupDir, retention, totalBytes)
	}
	if err != nil {
		// Log but don't fail - backup itself succeeded
		log.Printf("WARNING: failed to apply backup retention: %v", err)
	}

	return opts.OutputPath, deleted, nil
}

func restoreDatabaseSourceMtimes(files []ManifestFile, snapshots *SnapshotSet, dataDir string) error {
	if snapshots == nil {
		return nil
	}
	for index := range files {
		if _, exists := snapshots.Files[files[index].Path]; !exists {
			continue
		}
		source := filepath.Join(dataDir, filepath.FromSlash(files[index].Path))
		info, err := os.Stat(source)
		if err != nil {
			return err
		}
		files[index].MTime = info.ModTime().Unix()
	}
	return nil
}

// ApplyRetention applies the configured policy after a complete full-plus-incremental run.
func (s *BackupService) ApplyRetention(dataDir string, retention RetentionConfig) ([]string, error) {
	if dataDir == "" {
		dataDir = s.dataDir
	}
	directory := ResolveDir(dataDir)
	volumeBytes, _ := VolumeTotalBytes(directory)
	return applyRetention(directory, retention, volumeBytes)
}

// ActivateVerifiedBackup atomically replaces a scheduled backup slot with a
// previously verified archive in the same directory.
func ActivateVerifiedBackup(candidatePath, slotPath string) error {
	if filepath.Dir(candidatePath) != filepath.Dir(slotPath) {
		return fmt.Errorf("backup candidate and slot must share a directory")
	}
	return replaceBackupFile(candidatePath, slotPath)
}

// collectFiles identifies files to include in backup per AI.md requirements (Backup Contents)
func (s *BackupService) collectFiles(opts BackupOptions) ([]string, error) {
	var files []string

	// server.yml - Always included per AI.md requirements (Backup Contents)
	serverYML := filepath.Join(opts.ConfigDir, "server.yml")
	if _, err := os.Stat(serverYML); err != nil {
		return nil, fmt.Errorf("required server.yml is unavailable: %w", err)
	}
	files = append(files, "server.yml")

	// Secrets are required to restore credentials and encrypted backup settings.
	secretsYML := filepath.Join(opts.ConfigDir, "secrets.yml")
	if _, err := os.Stat(secretsYML); err == nil {
		files = append(files, "secrets.yml")
	}
	files = append(files, "app_secrets.json")

	// Local SQLite databases are added only when present; remote databases are
	// external systems and never enter a local archive.
	if !database.RemoteDatabaseConfigured() {
		for _, name := range []string{"db/server.db", "db/users.db"} {
			if _, err := os.Stat(filepath.Join(opts.DataDir, filepath.FromSlash(name))); err == nil {
				files = append(files, name)
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("inspect %s for backup: %w", filepath.Base(name), err)
			}
		}
	}

	// Drop-in config files - If exists per AI.md requirements (Backup Contents)
	dropinDir := filepath.Join(opts.ConfigDir, "server.d")
	if info, err := os.Stat(dropinDir); err == nil && info.IsDir() {
		files = append(files, "server.d/")
	}

	assetsDir := filepath.Join(opts.DataDir, "assets")
	if info, err := os.Stat(assetsDir); err == nil && info.IsDir() {
		files = append(files, "assets/")
	}

	// Security keypair files (PART 11 "Backup Integration"): without them the encrypted
	// security reports in the database cannot be decrypted after a restore
	securityDir := filepath.Join(opts.ConfigDir, "security")
	if info, err := os.Stat(securityDir); err == nil && info.IsDir() {
		files = append(files, "security/")
	}

	// Custom templates - If exists per AI.md requirements (Backup Contents)
	templatesDir := filepath.Join(opts.ConfigDir, "template")
	if _, err := os.Stat(templatesDir); err == nil {
		files = append(files, "template/")
	}

	// Custom themes - If exists per AI.md requirements Backup Contents
	themeDir := filepath.Join(opts.ConfigDir, "theme")
	if _, err := os.Stat(themeDir); err == nil {
		files = append(files, "theme/")
	}

	// SSL certificates - Optional per AI.md requirements (Backup Contents)
	if opts.IncludeSSL {
		sslDir := filepath.Join(opts.ConfigDir, "ssl")
		if _, err := os.Stat(sslDir); err == nil {
			files = append(files, "ssl/")
		}
	}

	// Data files - Optional per AI.md requirements (Backup Contents)
	if opts.IncludeData {
		files = append(files, "data/")
	}

	return files, nil
}

func backupSourceDriver() (string, error) {
	driverValue, _, err := config.ReadSetting("db.driver")
	if err != nil {
		return "", err
	}
	urlValue, _, err := config.ReadSetting("db.url")
	if err != nil {
		return "", err
	}
	driver := strings.ToLower(strings.TrimSpace(fmt.Sprint(driverValue)))
	connectionURL := strings.TrimSpace(fmt.Sprint(urlValue))
	if driver == "<nil>" {
		driver = ""
	}
	if connectionURL == "<nil>" {
		connectionURL = ""
	}
	if driver == "" && connectionURL != "" {
		parsed, err := database.ParseConnectionString(connectionURL)
		if err != nil {
			return "", fmt.Errorf("determine backup database driver: %w", err)
		}
		driver = parsed.Type
	}
	if driver == "" {
		driver = "sqlite"
	}
	switch driver {
	case "file", "sqlite":
		return "sqlite", nil
	case "postgresql", "pgsql":
		return "postgres", nil
	case "mariadb":
		return "mysql", nil
	case "sqlserver":
		return "mssql", nil
	case "turso":
		return "libsql", nil
	case "postgres", "mysql", "mssql", "libsql":
		return driver, nil
	default:
		return "", fmt.Errorf("unsupported backup database driver %q", driver)
	}
}

func validateManifestSourceDriver(manifest *Manifest) error {
	if manifest == nil || strings.TrimSpace(manifest.SourceDriver) == "" {
		return fmt.Errorf("manifest source_driver is missing; unsupported archive")
	}
	switch manifest.SourceDriver {
	case "sqlite", "postgres", "mysql", "mssql", "libsql":
		return nil
	default:
		return fmt.Errorf("manifest source_driver %q is unsupported", manifest.SourceDriver)
	}
}

func collectTLSFiles(configDir string) (map[string]string, []string, error) {
	configPath := filepath.Join(configDir, "server.yml")
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", configPath, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, nil, fmt.Errorf("parse %s: %w", configPath, err)
	}
	if len(doc.Content) == 0 {
		return nil, nil, fmt.Errorf("%s is empty", configPath)
	}
	root := doc.Content[0]
	sslDir, err := filepath.Abs(filepath.Join(configDir, "ssl"))
	if err != nil {
		return nil, nil, err
	}
	external := make(map[string]string)
	var referenced []string
	for _, key := range []string{"db.tls.ca", "db.tls.cert", "db.tls.key", "db.cache.tls.ca", "db.cache.tls.cert", "db.cache.tls.key", "log.syslog.tls_ca_file", "log.syslog.tls_client_cert_file", "log.syslog.tls_client_key_file"} {
		value := yamlStringAtPath(root, strings.Split(key, "."))
		if value == "" {
			continue
		}
		path := value
		if !filepath.IsAbs(path) {
			path = filepath.Join(sslDir, path)
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return nil, nil, err
		}
		resolvedSSLDir, err := filepath.EvalSymlinks(sslDir)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve TLS directory: %w", err)
		}
		resolvedPath, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve referenced TLS file for %s: %w", key, err)
		}
		resolvedRel, err := filepath.Rel(resolvedSSLDir, resolvedPath)
		if err != nil || resolvedRel == ".." || strings.HasPrefix(resolvedRel, ".."+string(filepath.Separator)) {
			return nil, nil, fmt.Errorf("%s must resolve inside %s", key, sslDir)
		}
		rel, err := filepath.Rel(sslDir, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, nil, fmt.Errorf("%s must resolve inside %s", key, sslDir)
		}
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			return nil, nil, fmt.Errorf("referenced TLS file %s for %s is unavailable", path, key)
		}
		referenced = append(referenced, filepath.ToSlash(filepath.Join("ssl", rel)))
		if key == "log.syslog.tls_client_key_file" {
			if err := os.Chmod(resolvedPath, 0600); err != nil {
				return nil, nil, fmt.Errorf("set syslog client key permissions: %w", err)
			}
		}
	}
	for _, item := range []struct {
		key     string
		archive string
	}{
		{"server.ssl.cert", "ssl-external/server-cert"},
		{"server.ssl.key", "ssl-external/server-key"},
	} {
		value := yamlStringAtPath(root, strings.Split(item.key, "."))
		if value == "" {
			continue
		}
		path, err := filepath.Abs(value)
		if err != nil {
			return nil, nil, err
		}
		rel, relErr := filepath.Rel(sslDir, path)
		insideByPath := relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
		resolvedPath, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, nil, fmt.Errorf("referenced TLS file %s for %s is unavailable: %w", path, item.key, err)
		}
		if info, err := os.Stat(resolvedPath); err != nil || !info.Mode().IsRegular() {
			return nil, nil, fmt.Errorf("referenced TLS file %s for %s is unavailable", path, item.key)
		}
		resolvedSSLDir, sslDirErr := filepath.EvalSymlinks(sslDir)
		insideByTarget := false
		if sslDirErr == nil {
			resolvedRel, err := filepath.Rel(resolvedSSLDir, resolvedPath)
			insideByTarget = err == nil && resolvedRel != ".." && !strings.HasPrefix(resolvedRel, ".."+string(filepath.Separator))
		}
		if insideByPath && insideByTarget {
			referenced = append(referenced, filepath.ToSlash(filepath.Join("ssl", rel)))
			continue
		}
		external[item.archive] = resolvedPath
		referenced = append(referenced, item.archive)
	}
	return external, appendUnique(nil, referenced...), nil
}

func yamlStringAtPath(root *yaml.Node, parts []string) string {
	current := root
	for _, part := range parts {
		if current == nil || current.Kind != yaml.MappingNode {
			return ""
		}
		var next *yaml.Node
		for index := 0; index+1 < len(current.Content); index += 2 {
			if current.Content[index].Value == part {
				next = current.Content[index+1]
				break
			}
		}
		current = next
	}
	if current == nil || current.Kind != yaml.ScalarNode {
		return ""
	}
	return strings.TrimSpace(current.Value)
}

func appendUnique(destination []string, values ...string) []string {
	seen := make(map[string]struct{}, len(destination)+len(values))
	for _, value := range destination {
		seen[value] = struct{}{}
	}
	for _, value := range values {
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		destination = append(destination, value)
	}
	return destination
}

type appSecretBackupRow struct {
	Name      string `json:"name"`
	Value     string `json:"value"`
	Version   int64  `json:"version"`
	UpdatedAt any    `json:"updated_at"`
}

func readAppSecrets(store *database.Store, dataDir string) (secrets []appSecretBackupRow, retErr error) {
	closeStore := false
	if store == nil {
		store = database.GetServerStore()
	}
	if store == nil {
		if database.RemoteDatabaseConfigured() {
			return nil, errors.New("remote database is configured but no live database connection is available")
		}
		path := filepath.Join(dataDir, "db", "server.db")
		if _, err := os.Stat(path); err == nil {
			var openErr error
			store, openErr = database.OpenSQLite(path, 1)
			if openErr != nil {
				return nil, openErr
			}
			closeStore = true
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	if closeStore {
		defer func() { _ = store.Close() }()
	}
	if store == nil {
		return []appSecretBackupRow{}, nil
	}
	rows, err := store.QueryContext(context.Background(), `SELECT name, value, version, updated_at FROM app_secrets ORDER BY name, version`)
	if err != nil {
		return nil, fmt.Errorf("read app_secrets rows: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close app_secrets rows: %w", closeErr)
		}
	}()
	secrets = make([]appSecretBackupRow, 0)
	for rows.Next() {
		var row appSecretBackupRow
		if err := rows.Scan(&row.Name, &row.Value, &row.Version, &row.UpdatedAt); err != nil {
			return nil, err
		}
		secrets = append(secrets, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return secrets, nil
}

func addAppSecretsToArchive(tw *tar.Writer, hasher hash.Hash, secrets []appSecretBackupRow) error {
	if secrets == nil {
		secrets = []appSecretBackupRow{}
	}
	data, err := json.MarshalIndent(secrets, "", "  ")
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: "app_secrets.json", Size: int64(len(data)), Mode: 0o600, ModTime: time.Now()}); err != nil {
		return err
	}
	hashArchiveMember(hasher, "app_secrets.json")
	_, err = io.Copy(io.MultiWriter(tw, hasher), bytes.NewReader(data))
	return err
}

// createArchive creates tar.gz archive and returns data + checksum
// Per AI.md requirements (Backup Format)
func (s *BackupService) createArchive(configDir, dataDir string, files []string, manifest Manifest) ([]byte, string, error) {
	return s.createArchiveWithAppSecrets(configDir, dataDir, files, manifest, nil)
}

func (s *BackupService) createArchiveWithAppSecrets(configDir, dataDir string, files []string, manifest Manifest, appSecrets []appSecretBackupRow) ([]byte, string, error) {
	return s.createArchiveWithPayloads(configDir, dataDir, files, manifest, appSecrets, nil)
}

func (s *BackupService) createArchiveWithPayloads(configDir, dataDir string, files []string, manifest Manifest, appSecrets []appSecretBackupRow, externalTLS map[string]string) ([]byte, string, error) {
	if manifest.Type == "" {
		manifest.Type = "full"
	}
	if manifest.SourceDriver == "" {
		manifest.SourceDriver = "sqlite"
	}
	if manifest.SnapshotAt.IsZero() {
		manifest.SnapshotAt = manifest.CreatedAt.UTC()
	}
	if len(manifest.Files) == 0 && len(files) > 0 {
		manifestFiles, checksum, err := collectManifestFiles(configDir, dataDir, files, appSecrets, externalTLS)
		if err != nil {
			return nil, "", err
		}
		manifest.Files, manifest.SHA256 = manifestFiles, checksum
	}
	// Create in-memory buffer (unencrypted archive never touches disk per AI.md requirements (Backup Format))
	var buf []byte
	writer := &memoryWriter{data: buf}

	// Create gzip writer
	gzWriter := gzip.NewWriter(writer)

	// Create tar writer
	tarWriter := tar.NewWriter(gzWriter)

	// Hash every archived member as it is written so the manifest can carry a
	// checksum that Verify recomputes from the archive itself
	contentHasher := sha256.New()

	// Add each file/directory
	for _, file := range files {
		if file == "app_secrets.json" {
			if err := addAppSecretsToArchive(tarWriter, contentHasher, appSecrets); err != nil {
				return nil, "", fmt.Errorf("failed to add app_secrets.json: %w", err)
			}
			continue
		}
		if sourcePath, exists := externalTLS[file]; exists {
			if err := s.addToArchive(tarWriter, contentHasher, sourcePath, file); err != nil {
				return nil, "", fmt.Errorf("failed to add %s: %w", file, err)
			}
			continue
		}
		var sourcePath string
		if file == "server.yml" || file == "secrets.yml" || strings.HasPrefix(file, "server.d/") || strings.HasPrefix(file, "server.d/") || strings.HasPrefix(file, "template/") ||
			strings.HasPrefix(file, "theme/") || strings.HasPrefix(file, "ssl/") || strings.HasPrefix(file, "security/") {
			sourcePath = filepath.Join(configDir, file)
		} else {
			sourcePath = filepath.Join(dataDir, file)
		}

		// Skip if file doesn't exist
		if _, err := os.Stat(sourcePath); os.IsNotExist(err) {
			continue
		}

		if err := s.addToArchive(tarWriter, contentHasher, sourcePath, file); err != nil {
			return nil, "", fmt.Errorf("failed to add %s: %w", file, err)
		}
	}

	// The manifest is written last so it can carry the checksum of everything
	// that precedes it per AI.md requirements (Verification: checksum matches manifest)
	checksumStr := fmt.Sprintf("sha256:%s", hex.EncodeToString(contentHasher.Sum(nil)))
	manifestData, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, "", fmt.Errorf("failed to marshal manifest: %w", err)
	}

	if err := tarWriter.WriteHeader(&tar.Header{
		Name:    manifestEntryName,
		Size:    int64(len(manifestData)),
		Mode:    0600,
		ModTime: time.Now(),
	}); err != nil {
		return nil, "", err
	}
	if _, err := tarWriter.Write(manifestData); err != nil {
		return nil, "", err
	}

	// Close writers to flush
	if err := tarWriter.Close(); err != nil {
		return nil, "", err
	}
	if err := gzWriter.Close(); err != nil {
		return nil, "", err
	}

	return writer.data, checksumStr, nil
}

func collectManifestFiles(configDir, dataDir string, files []string, secrets []appSecretBackupRow, externalTLS map[string]string) ([]ManifestFile, string, error) {
	entries := map[string]ManifestFile{}
	for _, name := range files {
		if name == "app_secrets.json" {
			if secrets == nil {
				secrets = []appSecretBackupRow{}
			}
			data, err := json.MarshalIndent(secrets, "", "  ")
			if err != nil {
				return nil, "", err
			}
			entries[name] = manifestFileFromBytes(name, data, time.Unix(0, 0))
			continue
		}
		source, ok := externalTLS[name]
		if !ok {
			if name == "server.yml" || name == "secrets.yml" || strings.HasPrefix(name, "server.d/") || strings.HasPrefix(name, "server.d/") || strings.HasPrefix(name, "template/") || strings.HasPrefix(name, "theme/") || strings.HasPrefix(name, "ssl/") || strings.HasPrefix(name, "security/") {
				source = filepath.Join(configDir, name)
			} else {
				source = filepath.Join(dataDir, name)
			}
		}
		info, err := os.Stat(source)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		if info.IsDir() {
			err = filepath.Walk(source, func(path string, item os.FileInfo, walkErr error) error {
				if walkErr != nil || item.IsDir() {
					return walkErr
				}
				rel, relErr := filepath.Rel(source, path)
				if relErr != nil {
					return relErr
				}
				archiveName := filepath.ToSlash(filepath.Join(name, rel))
				data, readErr := os.ReadFile(path)
				if readErr != nil {
					return readErr
				}
				entries[archiveName] = manifestFileFromBytes(archiveName, data, item.ModTime())
				return nil
			})
			if err != nil {
				return nil, "", err
			}
			continue
		}
		data, err := os.ReadFile(source)
		if err != nil {
			return nil, "", err
		}
		if name == "secrets.yml" {
			data, err = setServerToken(data, "")
			if err != nil {
				return nil, "", err
			}
		}
		entries[filepath.ToSlash(name)] = manifestFileFromBytes(filepath.ToSlash(name), data, info.ModTime())
	}
	result := make([]ManifestFile, 0, len(entries))
	for _, item := range entries {
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Path < result[j].Path })
	var canonical strings.Builder
	for _, item := range result {
		fmt.Fprintf(&canonical, "%s  %s\n", item.SHA256, item.Path)
	}
	checksum := sha256.Sum256([]byte(canonical.String()))
	return result, hex.EncodeToString(checksum[:]), nil
}

func manifestFileFromBytes(name string, data []byte, modified time.Time) ManifestFile {
	digest := sha256.Sum256(data)
	return ManifestFile{Path: name, Size: int64(len(data)), MTime: modified.Unix(), SHA256: hex.EncodeToString(digest[:])}
}

// addToArchive adds file or directory to tar archive recursively, feeding every
// member path and byte into hasher so the manifest checksum covers the content
func (s *BackupService) addToArchive(tw *tar.Writer, hasher hash.Hash, sourcePath, archivePath string) error {
	info, err := os.Stat(sourcePath)
	if err != nil {
		return err
	}

	if info.IsDir() {
		return filepath.Walk(sourcePath, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}

			relPath, err := filepath.Rel(sourcePath, path)
			if err != nil {
				return err
			}
			tarPath := filepath.Join(archivePath, relPath)

			if info.IsDir() {
				hashArchiveMember(hasher, tarPath+"/")
				return tw.WriteHeader(&tar.Header{
					Name:     tarPath + "/",
					Mode:     int64(info.Mode()),
					ModTime:  info.ModTime(),
					Typeflag: tar.TypeDir,
				})
			}

			header := &tar.Header{
				Name:    tarPath,
				Size:    info.Size(),
				Mode:    int64(info.Mode()),
				ModTime: info.ModTime(),
			}

			if err := tw.WriteHeader(header); err != nil {
				return err
			}

			file, err := os.Open(path)
			if err != nil {
				return err
			}
			hashArchiveMember(hasher, tarPath)
			_, copyErr := io.Copy(io.MultiWriter(tw, hasher), file)
			closeErr := file.Close()
			if copyErr != nil {
				return copyErr
			}
			return closeErr
		})
	}

	// The operator token is host-specific and must never leave this host in a backup.
	if archivePath == "secrets.yml" {
		data, readErr := os.ReadFile(sourcePath)
		if readErr != nil {
			return readErr
		}
		data, readErr = setServerToken(data, "")
		if readErr != nil {
			return fmt.Errorf("blank server.token in backup copy: %w", readErr)
		}
		header := &tar.Header{Name: archivePath, Size: int64(len(data)), Mode: int64(info.Mode()), ModTime: info.ModTime()}
		if err := tw.WriteHeader(header); err != nil {
			return err
		}
		hashArchiveMember(hasher, archivePath)
		_, err = io.Copy(io.MultiWriter(tw, hasher), bytes.NewReader(data))
		return err
	}

	// Single file
	file, err := os.Open(sourcePath)
	if err != nil {
		return err
	}
	header := &tar.Header{
		Name:    archivePath,
		Size:    info.Size(),
		Mode:    int64(info.Mode()),
		ModTime: info.ModTime(),
	}

	if err := tw.WriteHeader(header); err != nil {
		_ = file.Close()
		return err
	}

	hashArchiveMember(hasher, archivePath)
	_, copyErr := io.Copy(io.MultiWriter(tw, hasher), file)
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func setServerToken(data []byte, token string) ([]byte, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if len(root.Content) == 0 {
		return nil, fmt.Errorf("empty secrets document")
	}
	document := root.Content[0]
	if document.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("secrets document is not a mapping")
	}
	for i := 0; i+1 < len(document.Content); i += 2 {
		if document.Content[i].Value != "server" || document.Content[i+1].Kind != yaml.MappingNode {
			continue
		}
		server := document.Content[i+1]
		for j := 0; j+1 < len(server.Content); j += 2 {
			if server.Content[j].Value == "token" {
				server.Content[j+1].Value = token
				server.Content[j+1].Tag = "!!str"
				var out bytes.Buffer
				encoder := yaml.NewEncoder(&out)
				encoder.SetIndent(2)
				if err := encoder.Encode(&root); err != nil {
					return nil, err
				}
				if err := encoder.Close(); err != nil {
					return nil, err
				}
				return out.Bytes(), nil
			}
		}
		server.Content = append(server.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "token"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: token},
		)
		var out bytes.Buffer
		encoder := yaml.NewEncoder(&out)
		encoder.SetIndent(2)
		if err := encoder.Encode(&root); err != nil {
			return nil, err
		}
		if err := encoder.Close(); err != nil {
			return nil, err
		}
		return out.Bytes(), nil
	}
	document.Content = append(document.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "server"},
		&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "token"},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: token},
		}},
	)
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(&root); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func serverToken(data []byte) string {
	var root map[string]map[string]any
	if yaml.Unmarshal(data, &root) != nil {
		return ""
	}
	if server := root["server"]; server != nil {
		token, _ := server["token"].(string)
		return token
	}
	return ""
}

// hashArchiveMember mixes a member path into the running content hash so a
// renamed or reordered entry changes the manifest checksum
func hashArchiveMember(hasher hash.Hash, name string) {
	_, _ = io.WriteString(hasher, name+"\n")
}

// memoryWriter implements io.Writer for in-memory buffer
type memoryWriter struct {
	data []byte
}

func (w *memoryWriter) Write(p []byte) (n int, err error) {
	w.data = append(w.data, p...)
	return len(p), nil
}

// encrypt encrypts data with AES-256-GCM per AI.md requirements (Encryption)
func (s *BackupService) encrypt(data []byte, password string) ([]byte, error) {
	return s.encryptWithBase(data, password, "")
}

func (s *BackupService) encryptWithBase(data []byte, password, baseBackup string) ([]byte, error) {
	if len(baseBackup) > 255 || !utf8.ValidString(baseBackup) || baseBackup == "." || baseBackup == ".." || strings.ContainsAny(baseBackup, `/\\`) || strings.ContainsRune(baseBackup, 0) {
		return nil, fmt.Errorf("invalid incremental base backup name")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	const memory, iterations, parallelism = uint32(65536), uint32(3), uint32(4)
	key := argon2.IDKey([]byte(password), salt, iterations, memory, uint8(parallelism), 32)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("key-id"))
	keyID := hex.EncodeToString(mac.Sum(nil)[:4])
	header := make([]byte, 55+len(baseBackup))
	copy(header[:5], "BKUP1")
	copy(header[5:21], salt)
	binary.BigEndian.PutUint32(header[21:25], memory)
	binary.BigEndian.PutUint32(header[25:29], iterations)
	binary.BigEndian.PutUint32(header[29:33], parallelism)
	copy(header[33:45], make([]byte, 12))
	if _, err := rand.Read(header[33:45]); err != nil {
		return nil, err
	}
	copy(header[45:53], keyID)
	binary.BigEndian.PutUint16(header[53:55], uint16(len(baseBackup)))
	copy(header[55:], baseBackup)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	ciphertext := gcm.Seal(nil, header[33:45], data, header)
	result := make([]byte, 0, len(header)+len(ciphertext))
	result = append(result, header...)
	result = append(result, ciphertext...)

	return result, nil
}

// Verify verifies backup integrity per AI.md requirements (Verification)
func (s *BackupService) Verify(backupPath, password string) error {
	return s.VerifyWithLimits(backupPath, password, defaultRestoreLimits())
}

// VerifyWithLimits verifies a backup under the same configured bounds used by restore.
func (s *BackupService) VerifyWithLimits(backupPath, password string, limits RestoreLimits) error {
	return s.verifyWithLimits(backupPath, password, limits.withDefaults())
}

func (s *BackupService) verifyWithLimits(backupPath, password string, limits RestoreLimits) error {
	// File exists check per AI.md requirements (Verification)
	info, err := os.Stat(backupPath)
	if err != nil {
		return fmt.Errorf("backup file does not exist: %w", err)
	}

	// Size > 0 check per AI.md requirements (Verification)
	if info.Size() == 0 {
		return fmt.Errorf("backup file is empty")
	}
	if info.Size() > limits.MaxArchiveSize {
		return fmt.Errorf("backup archive exceeds maximum size of %d bytes", limits.MaxArchiveSize)
	}

	// Read file
	data, err := readBackupBounded(backupPath, limits.MaxArchiveSize)
	if err != nil {
		return fmt.Errorf("failed to read backup: %w", err)
	}
	return s.verifyDataWithLimits(backupPath, password, data, limits)
}

func (s *BackupService) verifyDataWithLimits(backupPath, password string, data []byte, limits RestoreLimits) error {
	if len(data) == 0 {
		return fmt.Errorf("backup file is empty")
	}
	if int64(len(data)) > limits.MaxArchiveSize {
		return fmt.Errorf("backup archive exceeds maximum size of %d bytes", limits.MaxArchiveSize)
	}
	var encryptedBaseBackup string
	// Decrypt test if encrypted per AI.md requirements (Verification: decrypt test).
	// Encryption is keyed off the .enc extension alone: a password supplied for
	// a plaintext archive must not turn into a bogus decrypt failure.
	if filepath.Ext(backupPath) == ".enc" {
		if password == "" {
			return fmt.Errorf("backup is encrypted but no password provided")
		}

		header, headerErr := ParseEncryptedHeader(data)
		if headerErr != nil {
			return fmt.Errorf("invalid encrypted backup header: %w", headerErr)
		}
		encryptedBaseBackup = header.BaseBackup
		plaintext, decErr := s.decrypt(data, password)
		if decErr != nil {
			return fmt.Errorf("decryption failed (wrong password?): %w", decErr)
		}
		data = plaintext
	}

	// Extract every member to a temp dir, recompute the content checksum and
	// parse the manifest per AI.md requirements (Verification)
	extractDir, err := verifyTempDir()
	if err != nil {
		return fmt.Errorf("failed to create verification directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(extractDir) }()

	manifest, _, err := extractArchiveWithLimits(data, extractDir, limits)
	if err != nil {
		return err
	}

	if manifest == nil {
		return fmt.Errorf("backup manifest is missing")
	}
	if err := validateManifestSourceDriver(manifest); err != nil {
		return err
	}
	if manifest.Type == "incremental" {
		if filepath.Ext(backupPath) == ".enc" && encryptedBaseBackup != manifest.BaseBackup {
			return fmt.Errorf("incremental encrypted header does not match its manifest")
		}
		if err := s.verifyIncrementalBase(backupPath, password, manifest, limits); err != nil {
			return err
		}
	}

	if err := verifyManifestFiles(extractDir, manifest); err != nil {
		return err
	}
	if manifest.Type == "incremental" {
		if err := overlayIncrementalBase(extractDir, backupPath, password, manifest, limits); err != nil {
			return err
		}
	}
	if err := verifyBackupPGP(extractDir); err != nil {
		return fmt.Errorf("PGP keypair verification failed: %w", err)
	}

	// Database integrity per AI.md requirements (Verification: database integrity)
	return verifyDatabases(extractDir)
}

func overlayIncrementalBase(root, incrementalPath, password string, manifest *Manifest, limits RestoreLimits) error {
	basePath := filepath.Join(filepath.Dir(incrementalPath), manifest.BaseBackup)
	data, err := readBackupBounded(basePath, limits.MaxArchiveSize)
	if err != nil {
		return fmt.Errorf("read incremental base: %w", err)
	}
	if strings.HasSuffix(basePath, ".enc") {
		data, err = New("", "").decrypt(data, password)
		if err != nil {
			return fmt.Errorf("decrypt incremental base: %w", err)
		}
	}
	baseRoot, err := verifyTempDir()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(baseRoot) }()
	if _, _, err := extractArchiveWithLimits(data, baseRoot, limits); err != nil {
		return fmt.Errorf("extract incremental base for verification: %w", err)
	}
	if err := filepath.Walk(baseRoot, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() {
			return walkErr
		}
		rel, err := filepath.Rel(baseRoot, path)
		if err != nil || rel == manifestEntryName {
			return err
		}
		destination, err := safeExtractPath(root, rel)
		if err != nil {
			return err
		}
		if _, err := os.Stat(destination); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(destination, content, 0o600)
	}); err != nil {
		return fmt.Errorf("overlay incremental base: %w", err)
	}
	for _, name := range manifest.Deleted {
		path, err := safeExtractPath(root, name)
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func verifyManifestFiles(root string, manifest *Manifest) error {
	if manifest.Files == nil {
		return fmt.Errorf("manifest file list is missing")
	}
	expected := make(map[string]ManifestFile, len(manifest.Files))
	var canonical strings.Builder
	previousPath := ""
	for _, item := range manifest.Files {
		if item.Path == "" || !utf8.ValidString(item.Path) || filepath.IsAbs(item.Path) || strings.ContainsAny(item.Path, `\`) || strings.Contains(item.Path, "..") {
			return fmt.Errorf("manifest contains an invalid file path")
		}
		canonicalPath := filepath.ToSlash(item.Path)
		if len(expected) > 0 && canonicalPath <= previousPath {
			return fmt.Errorf("manifest file paths are not sorted")
		}
		if _, duplicate := expected[canonicalPath]; duplicate {
			return fmt.Errorf("manifest contains a duplicate file path")
		}
		expected[canonicalPath] = item
		previousPath = canonicalPath
	}
	for _, item := range manifest.Files {
		fmt.Fprintf(&canonical, "%s  %s\n", item.SHA256, filepath.ToSlash(item.Path))
	}
	digest := sha256.Sum256([]byte(canonical.String()))
	if manifest.SHA256 == "" || !hmac.Equal([]byte(hex.EncodeToString(digest[:])), []byte(manifest.SHA256)) {
		return fmt.Errorf("manifest sha256 checksum mismatch")
	}
	seen := make(map[string]bool, len(expected))
	err := filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == manifestEntryName {
			return nil
		}
		item, ok := expected[rel]
		if !ok {
			return fmt.Errorf("archive contains unlisted file %s", rel)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(data)
		if item.Size != int64(len(data)) || !hmac.Equal([]byte(hex.EncodeToString(digest[:])), []byte(item.SHA256)) {
			return fmt.Errorf("manifest file checksum mismatch: %s", rel)
		}
		seen[rel] = true
		return nil
	})
	if err != nil {
		return err
	}
	if len(seen) != len(expected) {
		return fmt.Errorf("manifest is missing archived files")
	}
	return nil
}

func verifyBackupPGP(root string) error {
	securityDir := filepath.Join(root, "security")
	publicPath := filepath.Join(securityDir, "pgp.pub.asc")
	privatePath := filepath.Join(securityDir, "pgp.priv.asc.enc")
	public, publicErr := os.ReadFile(publicPath)
	private, privateErr := os.ReadFile(privatePath)
	if errors.Is(publicErr, os.ErrNotExist) && errors.Is(privateErr, os.ErrNotExist) {
		return nil
	}
	if publicErr != nil || privateErr != nil {
		return fmt.Errorf("public and encrypted private key must both be present")
	}
	secretRows, err := readArchivedAppSecrets(filepath.Join(root, "app_secrets.json"))
	if err != nil {
		return err
	}
	var installationSecret string
	for _, row := range secretRows {
		if row.Name == "installation_secret" {
			installationSecret = row.Value
			break
		}
	}
	if installationSecret == "" {
		return fmt.Errorf("installation_secret is missing from backup")
	}
	derived := sha256.Sum256(append([]byte("wthr-pgp-private-key\x00"), []byte(installationSecret)...))
	armoredPrivate, err := util.DecryptAtRest(base64.StdEncoding.EncodeToString(derived[:]), string(private))
	if err != nil {
		return fmt.Errorf("decrypt encrypted private key")
	}
	publicRing, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(public))
	if err != nil || len(publicRing) != 1 {
		return fmt.Errorf("read public key")
	}
	privateRing, err := openpgp.ReadArmoredKeyRing(strings.NewReader(armoredPrivate))
	if err != nil || len(privateRing) != 1 || privateRing[0].PrivateKey == nil {
		return fmt.Errorf("read decrypted private key")
	}
	if !hmac.Equal(publicRing[0].PrimaryKey.Fingerprint, privateRing[0].PrimaryKey.Fingerprint) {
		return fmt.Errorf("public and private key fingerprints do not match")
	}
	return nil
}

func readArchivedAppSecrets(path string) ([]appSecretBackupRow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read backed up application secrets")
	}
	var rows []appSecretBackupRow
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, fmt.Errorf("parse backed up application secrets")
	}
	return rows, nil
}

// verifyTempDir creates the org/project scoped temp directory used to test
// extract a backup, never a bare /tmp path
func verifyTempDir() (string, error) {
	root, err := backupTempDir()
	if err != nil {
		return "", err
	}
	return os.MkdirTemp(root, "wthr-verify-")
}

func backupTempDir() (string, error) {
	cacheDir := projectpaths.GetCacheDir()
	if strings.TrimSpace(cacheDir) == "" {
		dirs, err := projectpaths.GetAppDirectories()
		if err != nil {
			return "", fmt.Errorf("resolve backup cache directory: %w", err)
		}
		cacheDir = dirs.Cache
	}
	tempDir := filepath.Join(cacheDir, "tmp")
	if err := os.MkdirAll(tempDir, 0o700); err != nil {
		return "", fmt.Errorf("create backup temporary directory: %w", err)
	}
	if err := os.Chmod(tempDir, 0o700); err != nil {
		return "", fmt.Errorf("secure backup temporary directory: %w", err)
	}
	return tempDir, nil
}

func extractArchiveWithLimits(data []byte, destDir string, limits RestoreLimits) (*Manifest, string, error) {
	limits = limits.withDefaults()
	if int64(len(data)) > limits.MaxArchiveSize {
		return nil, "", fmt.Errorf("backup archive exceeds maximum size")
	}
	gzReader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("backup is not a valid gzip archive: %w", err)
	}
	defer func() { _ = gzReader.Close() }()

	tarReader := tar.NewReader(gzReader)
	contentHasher := sha256.New()

	var manifest *Manifest
	var expanded int64
	files := 0
	maxRatioBytes := int64(0)
	if limits.MaxRatio > 0 {
		maxRatioBytes = maxExpandedByRatio(int64(len(data)), limits.MaxRatio)
	}
	for {
		header, readErr := tarReader.Next()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, "", fmt.Errorf("backup archive is corrupt: %w", readErr)
		}
		files++
		if files > limits.MaxFiles {
			return nil, "", fmt.Errorf("backup archive exceeds maximum file count of %d", limits.MaxFiles)
		}
		if header.Size < 0 || header.Size > limits.MaxFileSize {
			return nil, "", fmt.Errorf("archive member %s exceeds maximum file size", header.Name)
		}
		if len(header.Name) > limits.MaxPathLength {
			return nil, "", fmt.Errorf("backup archive path exceeds maximum length of %d", limits.MaxPathLength)
		}
		if header.Size > limits.MaxExpandedSize-expanded || limits.MaxRatio > 0 && header.Size > maxRatioBytes-expanded {
			return nil, "", fmt.Errorf("backup archive exceeds extraction limits")
		}
		expanded += header.Size

		// Reject traversal and special members before touching the filesystem
		target, pathErr := safeExtractPath(destDir, header.Name)
		if pathErr != nil {
			return nil, "", pathErr
		}

		switch header.Typeflag {
		case tar.TypeDir:
			if header.Name != manifestEntryName {
				hashArchiveMember(contentHasher, header.Name)
			}
			if mkErr := os.MkdirAll(target, 0700); mkErr != nil {
				return nil, "", mkErr
			}
		case tar.TypeReg:
			if mkErr := os.MkdirAll(filepath.Dir(target), 0700); mkErr != nil {
				return nil, "", mkErr
			}

			out, createErr := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
			if createErr != nil {
				return nil, "", createErr
			}

			var writer io.Writer = out
			if header.Name != manifestEntryName {
				hashArchiveMember(contentHasher, header.Name)
				writer = io.MultiWriter(out, contentHasher)
			}

			if _, copyErr := io.Copy(writer, tarReader); copyErr != nil {
				_ = out.Close()
				return nil, "", fmt.Errorf("failed to extract %s: %w", header.Name, copyErr)
			}
			if closeErr := out.Close(); closeErr != nil {
				return nil, "", fmt.Errorf("failed to close extracted file %s: %w", header.Name, closeErr)
			}

			if header.Name == manifestEntryName {
				manifestData, readManifestErr := os.ReadFile(target)
				if readManifestErr != nil {
					return nil, "", readManifestErr
				}

				parsed := &Manifest{}
				if jsonErr := json.Unmarshal(manifestData, parsed); jsonErr != nil {
					return nil, "", fmt.Errorf("manifest is not readable: %w", jsonErr)
				}
				manifest = parsed
			}
		default:
			return nil, "", fmt.Errorf("backup contains an unsupported entry type for %s", header.Name)
		}
	}

	return manifest, fmt.Sprintf("sha256:%s", hex.EncodeToString(contentHasher.Sum(nil))), nil
}

// safeExtractPath resolves an archive member against destDir and rejects any
// path that would escape it
func safeExtractPath(destDir, name string) (string, error) {
	if strings.Contains(name, "\x00") {
		return "", fmt.Errorf("backup contains an invalid entry name")
	}

	cleaned := filepath.Clean(filepath.Join(destDir, name))
	if cleaned != destDir && !strings.HasPrefix(cleaned, destDir+string(os.PathSeparator)) {
		return "", fmt.Errorf("backup entry %s escapes the extraction directory", name)
	}

	return cleaned, nil
}

// verifyDatabases runs a SQLite integrity check over every extracted database
// so a corrupt db can never be counted as a good backup
func verifyDatabases(root string) error {
	return filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || filepath.Ext(path) != ".db" {
			return nil
		}

		store, openErr := database.OpenSQLite(path, 1)
		if openErr != nil {
			return fmt.Errorf("failed to open %s: %w", filepath.Base(path), openErr)
		}

		var result string
		if queryErr := store.QueryRowContext(context.Background(), "PRAGMA integrity_check").Scan(&result); queryErr != nil {
			return errors.Join(fmt.Errorf("integrity check failed for %s: %w", filepath.Base(path), queryErr), store.Close())
		}
		if result != "ok" {
			return errors.Join(fmt.Errorf("integrity check failed for %s: %s", filepath.Base(path), result), store.Close())
		}
		if closeErr := store.Close(); closeErr != nil {
			return fmt.Errorf("failed to close %s: %w", filepath.Base(path), closeErr)
		}

		return nil
	})
}

// decrypt decrypts AES-256-GCM encrypted data
func (s *BackupService) decrypt(data []byte, password string) ([]byte, error) {
	header, err := ParseEncryptedHeader(data)
	if err != nil {
		return nil, err
	}
	key := argon2.IDKey([]byte(password), header.Salt, header.Iterations, header.MemoryKiB, uint8(header.Parallelism), 32)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("key-id"))
	if !hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil)[:4])), []byte(header.KeyID)) {
		return nil, fmt.Errorf("backup key identifier mismatch")
	}

	// Create cipher
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	// Decrypt
	plaintext, err := gcm.Open(nil, header.Nonce, data[header.HeaderSize:], data[:header.HeaderSize])
	if err != nil {
		return nil, fmt.Errorf("decryption failed: %w", err)
	}

	return plaintext, nil
}

// EncryptedHeader is the authenticated metadata visible without a password.
type EncryptedHeader struct {
	Salt        []byte
	Nonce       []byte
	MemoryKiB   uint32
	Iterations  uint32
	Parallelism uint32
	KeyID       string
	BaseBackup  string
	HeaderSize  int
}

// ParseEncryptedHeader validates resource parameters before any Argon2id work.
func ParseEncryptedHeader(data []byte) (EncryptedHeader, error) {
	if len(data) < 55 || string(data[:5]) != "BKUP1" {
		return EncryptedHeader{}, fmt.Errorf("invalid encrypted backup header")
	}
	header := EncryptedHeader{
		Salt:        append([]byte(nil), data[5:21]...),
		MemoryKiB:   binary.BigEndian.Uint32(data[21:25]),
		Iterations:  binary.BigEndian.Uint32(data[25:29]),
		Parallelism: binary.BigEndian.Uint32(data[29:33]),
		Nonce:       append([]byte(nil), data[33:45]...),
		KeyID:       string(data[45:53]),
	}
	nameLength := int(binary.BigEndian.Uint16(data[53:55]))
	if nameLength > 255 || len(data) < 55+nameLength+16 {
		return EncryptedHeader{}, fmt.Errorf("invalid encrypted backup header length")
	}
	header.BaseBackup = string(data[55 : 55+nameLength])
	if !utf8.ValidString(header.BaseBackup) || header.BaseBackup == "." || header.BaseBackup == ".." || strings.ContainsAny(header.BaseBackup, `/\\`) || strings.ContainsRune(header.BaseBackup, 0) {
		return EncryptedHeader{}, fmt.Errorf("invalid encrypted backup base name")
	}
	for _, character := range header.KeyID {
		if character < '0' || character > '9' && character < 'a' || character > 'f' {
			return EncryptedHeader{}, fmt.Errorf("invalid encrypted backup key identifier")
		}
	}
	if header.MemoryKiB < 8192 || header.MemoryKiB > 1048576 || header.Iterations < 1 || header.Iterations > 10 || header.Parallelism < 1 || header.Parallelism > 16 || header.MemoryKiB < 8*header.Parallelism {
		return EncryptedHeader{}, fmt.Errorf("encrypted backup KDF parameters exceed allowed bounds")
	}
	header.HeaderSize = 55 + nameLength
	return header, nil
}

// BackupHeaderMatchesPassword checks the archive-local key identifier without
// decrypting the archive payload.
func BackupHeaderMatchesPassword(data []byte, password string) bool {
	header, err := ParseEncryptedHeader(data)
	if err != nil {
		return false
	}
	key := argon2.IDKey([]byte(password), header.Salt, header.Iterations, header.MemoryKiB, uint8(header.Parallelism), 32)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("key-id"))
	return hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil)[:4])), []byte(header.KeyID))
}

func newestFullBackup(directory string) (string, error) {
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var backups []retainedBackup
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "wthr_backup_") || !strings.HasSuffix(name, ".tar.gz") && !strings.HasSuffix(name, ".tar.gz.enc") {
			continue
		}
		match := backupNamePattern.FindStringSubmatch(name)
		if match == nil {
			continue
		}
		date, parseErr := time.Parse("2006-01-02", match[1]+"-"+match[2]+"-"+match[3])
		info, statErr := entry.Info()
		if parseErr != nil || statErr != nil {
			continue
		}
		backups = append(backups, retainedBackup{path: filepath.Join(directory, name), name: name, date: date, size: info.Size()})
	}
	if len(backups) == 0 {
		return "", nil
	}
	sort.Slice(backups, func(i, j int) bool {
		if backups[i].date.Equal(backups[j].date) {
			left, _ := os.Stat(backups[i].path)
			right, _ := os.Stat(backups[j].path)
			return left.ModTime().After(right.ModTime())
		}
		return backups[i].date.After(backups[j].date)
	})
	return backups[0].path, nil
}

func (s *BackupService) manifestFromBackup(path, password string) (*Manifest, error) {
	limits := defaultRestoreLimits()
	if err := s.VerifyWithLimits(path, password, limits); err != nil {
		return nil, err
	}
	data, err := readBackupBounded(path, limits.MaxArchiveSize)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(path, ".enc") {
		data, err = s.decrypt(data, password)
		if err != nil {
			return nil, err
		}
	}
	return s.extractManifest(data)
}

func (s *BackupService) verifyIncrementalBase(path, password string, manifest *Manifest, limits RestoreLimits) error {
	if manifest.BaseBackup == "" || filepath.Base(manifest.BaseBackup) != manifest.BaseBackup || strings.ContainsAny(manifest.BaseBackup, `/\\`) {
		return fmt.Errorf("incremental backup has an invalid base_backup")
	}
	basePath := filepath.Join(filepath.Dir(path), manifest.BaseBackup)
	baseData, err := readBackupBounded(basePath, limits.MaxArchiveSize)
	if err != nil {
		return fmt.Errorf("incremental base is missing or corrupt: %w", err)
	}
	baseArchive := baseData
	if strings.HasSuffix(basePath, ".enc") {
		baseData, err = s.decrypt(baseData, password)
		if err != nil {
			return fmt.Errorf("incremental base is missing or corrupt: %w", err)
		}
	}
	base, err := s.extractManifest(baseData)
	if err != nil {
		return fmt.Errorf("incremental base is missing or corrupt: %w", err)
	}
	if err := validateManifestSourceDriver(base); err != nil || base.SourceDriver != manifest.SourceDriver {
		return fmt.Errorf("incremental base database driver does not match the archive")
	}
	if base.Type == "incremental" || base.Type != "full" || base.SHA256 == "" || !hmac.Equal([]byte(base.SHA256), []byte(manifest.BaseSHA256)) {
		return fmt.Errorf("incremental base checksum mismatch")
	}
	if err := s.verifyDataWithLimits(basePath, password, baseArchive, limits); err != nil {
		return fmt.Errorf("incremental base is missing or corrupt: %w", err)
	}
	return nil
}
