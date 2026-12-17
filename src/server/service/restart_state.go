package service

import (
	"fmt"
	"reflect"
	"sort"
	"sync"

	"github.com/webappsgo/wthr/src/config"
)

// runtimeSettings holds the values the running process bound at startup. Per
// AI.md requirements these are the only settings a live config reload cannot apply,
// so a change to any of them marks the process as needing a restart.
type runtimeSettings struct {
	address    string
	port       string
	daemonize  bool
	pidFile    interface{}
	ssl        config.SSLConfig
	database   config.DatabaseConfig
	configDir  string
	dataDir    string
	cacheDir   string
	logDir     string
	backupDir  string
	auditFile  string
	auditGroup string
}

var (
	restartStateMu sync.RWMutex
	bootSettings   *runtimeSettings
	restartReasons []string
)

func settingsFromConfig(cfg *config.AppConfig) runtimeSettings {
	configDir := firstNonEmpty(cfg.Runtime.CLI.ConfigDir, runtimePath(cfg, "config"))
	dataDir := firstNonEmpty(cfg.Runtime.CLI.DataDir, runtimePath(cfg, "data"))
	cacheDir := firstNonEmpty(cfg.Runtime.CLI.CacheDir, runtimePath(cfg, "cache"))
	logDir := firstNonEmpty(cfg.Runtime.CLI.LogDir, runtimePath(cfg, "log"))
	backupDir := firstNonEmpty(cfg.Runtime.CLI.BackupDir, runtimePath(cfg, "backup"))
	return runtimeSettings{
		address:    cfg.Server.Address,
		port:       fmt.Sprint(cfg.Server.Port),
		daemonize:  cfg.Server.Daemonize,
		pidFile:    cfg.Server.PIDFile,
		ssl:        cfg.Server.SSL,
		database:   cfg.Server.Database,
		configDir:  configDir,
		dataDir:    dataDir,
		cacheDir:   cacheDir,
		logDir:     logDir,
		backupDir:  backupDir,
		auditFile:  cfg.Server.Logs.Audit.Filename,
		auditGroup: cfg.Server.Logs.Audit.Group,
	}
}

func runtimePath(cfg *config.AppConfig, name string) string {
	if cfg.Runtime.Paths == nil {
		return ""
	}
	switch name {
	case "config":
		return cfg.Runtime.Paths.Config
	case "data":
		return cfg.Runtime.Paths.Data
	case "cache":
		return cfg.Runtime.Paths.Cache
	case "log":
		return cfg.Runtime.Paths.Log
	case "backup":
		return cfg.Runtime.Paths.Backup
	default:
		return ""
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// RecordBootSettings captures the restart-required settings the process
// actually started with. Called once before the config watcher begins.
func RecordBootSettings(cfg *config.AppConfig) {
	if cfg == nil {
		return
	}
	settings := settingsFromConfig(cfg)

	restartStateMu.Lock()
	defer restartStateMu.Unlock()
	bootSettings = &settings
	restartReasons = nil
}

// EvaluateRestartRequired compares a newly loaded config against the settings
// the process booted with and records which restart-required settings drifted.
func EvaluateRestartRequired(cfg *config.AppConfig) {
	if cfg == nil {
		return
	}
	current := settingsFromConfig(cfg)

	restartStateMu.Lock()
	defer restartStateMu.Unlock()

	if bootSettings == nil {
		bootSettings = &current
		restartReasons = nil
		return
	}

	reasons := make(map[string]struct{})
	if current.address != bootSettings.address {
		reasons["server.address"] = struct{}{}
	}
	if current.port != bootSettings.port {
		reasons["server.port"] = struct{}{}
	}
	if current.daemonize != bootSettings.daemonize {
		reasons["server.daemonize"] = struct{}{}
	}
	if !reflect.DeepEqual(current.pidFile, bootSettings.pidFile) {
		reasons["server.pidfile"] = struct{}{}
	}
	if !reflect.DeepEqual(current.ssl, bootSettings.ssl) {
		reasons["server.ssl.*"] = struct{}{}
	}
	if !reflect.DeepEqual(current.database, bootSettings.database) {
		reasons["db.*"] = struct{}{}
	}
	if current.configDir != bootSettings.configDir {
		reasons["config.dir"] = struct{}{}
	}
	if current.dataDir != bootSettings.dataDir {
		reasons["data.dir"] = struct{}{}
	}
	if current.cacheDir != bootSettings.cacheDir {
		reasons["cache.dir"] = struct{}{}
	}
	if current.logDir != bootSettings.logDir {
		reasons["log.dir"] = struct{}{}
	}
	if current.backupDir != bootSettings.backupDir {
		reasons["backup.dir"] = struct{}{}
	}
	if current.auditFile != bootSettings.auditFile {
		reasons["log.audit.file"] = struct{}{}
	}
	if current.auditGroup != bootSettings.auditGroup {
		reasons["log.audit.group"] = struct{}{}
	}

	restartReasons = restartReasons[:0]
	for reason := range reasons {
		restartReasons = append(restartReasons, reason)
	}
	sort.Strings(restartReasons)
}

// GetRestartRequired reports whether a restart is pending and which settings
// caused it, for AI.md requirements pending_restart/restart_reason.
func GetRestartRequired() (bool, []string) {
	restartStateMu.RLock()
	defer restartStateMu.RUnlock()

	if len(restartReasons) == 0 {
		return false, nil
	}
	reasons := make([]string, len(restartReasons))
	copy(reasons, restartReasons)
	return true, reasons
}
