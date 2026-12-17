// Package cli - maintenance command with backup/restore integration
// Per AI.md requirements (Backup Command, Restore Command)
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/webappsgo/wthr/src/backup"
	"github.com/webappsgo/wthr/src/common/display"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
	"golang.org/x/term"
)

// backupEncryptionConfigured reports whether a backup encryption password was set
// during setup per AI.md requirements (Encryption Setup). The password itself is never
// stored, so only the enabled flag is consulted.
func backupEncryptionConfigured() bool {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return false
	}
	return cfg.Server.Maintenance.Backup.Encryption.Enabled
}

// MaintenanceBackupCommand handles backup creation per AI.md requirements (Backup Command)
func MaintenanceBackupCommand(args []string) error {
	// Parse flags
	var backupFile string
	var password string
	var includeSSL bool
	var includeData bool

	// Parse args for flags
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--password":
			if i+1 < len(args) {
				password = args[i+1]
				i++
			}
		case "--include-ssl":
			includeSSL = true
		case "--include-data":
			includeData = true
		default:
			if backupFile == "" && !strings.HasPrefix(args[i], "--") {
				backupFile = args[i]
			}
		}
	}
	if cfg := config.GetGlobalConfig(); password == "" && cfg != nil && cfg.Server.Compliance.Enabled() && !backupEncryptionConfigured() {
		return errors.New(T("cli.maintenance_backup.compliance_password_required"))
	}

	// Get paths per AI.md requirements
	p := paths.GetDefaultPaths("wthr")
	if p == nil {
		return fmt.Errorf("failed to get default paths")
	}

	// Override with environment variables if set
	if configDir := os.Getenv("CONFIG_DIR"); configDir != "" {
		p.ConfigDir = configDir
	}
	if dataDir := os.Getenv("DATA_DIR"); dataDir != "" {
		p.DataDir = dataDir
	}
	closeDatabase, err := initializeMaintenanceDatabase(p.DataDir)
	if err != nil {
		return fmt.Errorf("connect to the configured database for backup: %w", err)
	}
	defer closeDatabase()

	// Create backup service
	svc := backup.New(p.ConfigDir, p.DataDir)

	// Per AI.md requirements (CLI Backup with Encryption): the password prompt appears
	// only when an encryption password was set during setup. With encryption
	// unconfigured the backup is created unencrypted without prompting.
	if password == "" && backupEncryptionConfigured() {
		fmt.Print(T("cli.maintenance_backup.password_prompt"))
		passwordBytes, err := term.ReadPassword(int(syscall.Stdin))
		fmt.Println()
		if err != nil {
			return fmt.Errorf("failed to read password: %w", err)
		}
		password = string(passwordBytes)
	}

	fmt.Printf(T("cli.maintenance_backup.creating")+"\n", display.Emoji("🔄", "->"))
	fmt.Println()

	// Create backup per AI.md requirements (Backup Command)
	opts := backup.BackupOptions{
		ConfigDir:   p.ConfigDir,
		DataDir:     p.DataDir,
		OutputPath:  backupFile,
		Password:    password,
		IncludeSSL:  includeSSL,
		IncludeData: includeData,
		CreatedBy:   "cli",
		AppVersion:  Version,
	}

	backupPath, _, err := svc.CreateBackupArchive(opts)
	if err != nil {
		if errors.Is(err, backup.ErrComplianceEncryptionRequired) {
			return errors.New(T("cli.maintenance_backup.compliance_password_required"))
		}
		return fmt.Errorf("backup failed: %w", err)
	}

	fmt.Println()
	fmt.Printf(T("cli.maintenance_backup.completed")+"\n", display.Emoji("✅", "[OK]"))
	fmt.Printf(T("cli.maintenance_backup.file")+"\n", display.Emoji("📦", "*"), backupPath)

	// Show file size
	if info, err := os.Stat(backupPath); err == nil {
		size := float64(info.Size()) / 1024 / 1024
		fmt.Printf(T("cli.maintenance_backup.size")+"\n", display.Emoji("📊", "*"), size)
	}

	if password != "" {
		fmt.Printf(T("cli.maintenance_backup.encrypted")+"\n", display.Emoji("🔒", "*"))
		fmt.Println()
		fmt.Printf(T("cli.maintenance_backup.save_password_warning")+"\n", display.Emoji("⚠️", "WARNING:"))
		fmt.Println(T("cli.maintenance_backup.save_password_detail"))
	}

	return nil
}

// MaintenanceRestoreCommand handles backup restoration per AI.md requirements (Restore Command)
func MaintenanceRestoreCommand(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("restore requires a backup file path")
	}

	backupFile := args[0]
	var password string

	// Parse additional flags
	for i := 1; i < len(args); i++ {
		if args[i] == "--password" && i+1 < len(args) {
			password = args[i+1]
			i++
		}
	}

	// Check if backup file exists
	if _, err := os.Stat(backupFile); os.IsNotExist(err) {
		return fmt.Errorf("backup file not found: %s", backupFile)
	}

	// Check if encrypted (has .enc extension)
	if filepath.Ext(backupFile) == ".enc" && password == "" {
		// Prompt for password per AI.md requirements (Restore Verification: decrypt test)
		fmt.Print(T("cli.maintenance_backup.restore_password_prompt"))
		passwordBytes, err := term.ReadPassword(int(syscall.Stdin))
		fmt.Println()
		if err != nil {
			return fmt.Errorf("failed to read password: %w", err)
		}
		password = string(passwordBytes)
	}

	// Get paths per AI.md requirements
	p := paths.GetDefaultPaths("wthr")
	if p == nil {
		return fmt.Errorf("failed to get default paths")
	}

	// Override with environment variables
	if configDir := os.Getenv("CONFIG_DIR"); configDir != "" {
		p.ConfigDir = configDir
	}
	if dataDir := os.Getenv("DATA_DIR"); dataDir != "" {
		p.DataDir = dataDir
	}
	closeDatabase, err := initializeMaintenanceDatabase(p.DataDir)
	if err != nil {
		return fmt.Errorf("connect to the configured database for restore: %w", err)
	}
	defer closeDatabase()

	// Confirm restore operation
	fmt.Printf(T("cli.maintenance_backup.restore_warning")+"\n", display.Emoji("⚠️", "[!]"))
	fmt.Print(T("cli.maintenance_backup.restore_confirm_prompt"))
	reader := bufio.NewReader(os.Stdin)
	response, err := reader.ReadString('\n')
	if err != nil {
		return fmt.Errorf("failed to read confirmation: %w", err)
	}
	response = strings.TrimSpace(strings.ToLower(response))
	if response != "yes" {
		fmt.Println(T("cli.maintenance_backup.restore_cancelled"))
		return nil
	}

	fmt.Println()
	fmt.Printf(T("cli.maintenance_backup.restoring")+"\n", display.Emoji("🔄", "->"))
	fmt.Println()

	// Create backup service
	svc := backup.New(p.ConfigDir, p.DataDir)

	// Restore backup per AI.md requirements (Restore)
	opts := backup.RestoreOptions{
		BackupPath: backupFile,
		Password:   password,
		ConfigDir:  p.ConfigDir,
		DataDir:    p.DataDir,
		Force:      false,
		SameServer: maintenanceRestoreSameServer(p.DataDir),
	}

	if err := svc.Restore(opts); err != nil {
		return fmt.Errorf("restore failed: %w", err)
	}

	fmt.Println()
	fmt.Printf(T("cli.maintenance_backup.restore_completed")+"\n", display.Emoji("✅", "[OK]"))
	fmt.Println()
	fmt.Println(T("cli.maintenance_backup.restart_hint"))
	fmt.Println(T("cli.maintenance_backup.restart_systemctl"))
	fmt.Println(T("cli.maintenance_backup.restart_or"))
	fmt.Println(T("cli.maintenance_backup.restart_wthr_service"))

	return nil
}

func maintenanceRestoreSameServer(dataDir string) bool {
	for _, name := range []string{"server.db", "users.db"} {
		if _, err := os.Stat(filepath.Join(dataDir, "db", name)); err == nil {
			return true
		}
	}
	if store := database.GetUsersStore(); store != nil {
		var admins int
		if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM admins`).Scan(&admins); err == nil && admins > 0 {
			return true
		}
	}
	return false
}

func initializeMaintenanceDatabase(dataDir string) (func(), error) {
	if database.GetGlobalDualDB() != nil {
		return func() {}, nil
	}
	previousConfig := config.GetGlobalConfig()
	cfg, err := config.CurrentConfig()
	if err != nil {
		return nil, err
	}
	config.SetGlobalConfig(cfg)
	if !database.RemoteDatabaseConfigured() {
		return func() { config.SetGlobalConfig(previousConfig) }, nil
	}
	ddb, err := database.InitDualDB(dataDir)
	if err != nil {
		config.SetGlobalConfig(previousConfig)
		return nil, err
	}
	database.SetGlobalDualDB(ddb)
	return func() {
		database.SetGlobalDualDB(nil)
		_ = ddb.Close()
		config.SetGlobalConfig(previousConfig)
	}, nil
}
