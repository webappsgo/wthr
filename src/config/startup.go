package config

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// StartupSettings contains only the server settings that must be known before
// binding listeners or dropping privileges. Secrets and unrelated settings are
// not decoded into this structure.
type StartupSettings struct {
	Port      string
	Address   string
	Daemonize bool
	PIDFile   interface{}
}

type AuditStartupSettings struct {
	Filename string
	Group    string
}

var auditFilenamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// LoadStartupSettings reads the early listener settings from server.yml and
// server.d using the same ordering and merge rules as the full configuration
// loader. Invalid layers are skipped here and reported by the full load later.
func LoadStartupSettings(configDir string) StartupSettings {
	configPath := filepath.Join(configDir, "server.yml")
	merged, _, err := loadLayers(configPath, false)
	if err != nil {
		return StartupSettings{}
	}
	var early struct {
		Server struct {
			Port      interface{} `yaml:"port"`
			Address   *string     `yaml:"address"`
			Daemonize bool        `yaml:"daemonize"`
			PIDFile   interface{} `yaml:"pid"`
		} `yaml:"server"`
	}
	if err := merged.Decode(&early); err != nil {
		return StartupSettings{}
	}
	port := ""
	switch value := early.Server.Port.(type) {
	case int:
		port = strconv.Itoa(value)
	case int64:
		port = strconv.FormatInt(value, 10)
	case string:
		port = strings.TrimSpace(value)
	}
	address := ""
	if early.Server.Address != nil {
		address = strings.TrimSpace(*early.Server.Address)
		if !validServerAddress(address) {
			address = "[::]"
		}
	}
	return StartupSettings{Port: port, Address: address, Daemonize: early.Server.Daemonize, PIDFile: early.Server.PIDFile}
}

// LoadAuditStartupSettings reads only the audit filename and group before the
// service drops privileges; all other log configuration stays in the full load.
func LoadAuditStartupSettings(configDir string) AuditStartupSettings {
	settings := AuditStartupSettings{Filename: "audit.log"}
	merged, _, err := loadLayers(filepath.Join(configDir, "server.yml"), false)
	if err != nil {
		return settings
	}
	var early struct {
		Log struct {
			Audit struct {
				File     interface{} `yaml:"file"`
				Filename interface{} `yaml:"filename"`
				Group    interface{} `yaml:"group"`
			} `yaml:"audit"`
		} `yaml:"log"`
	}
	if err := merged.Decode(&early); err != nil {
		return settings
	}
	if value, ok := early.Log.Audit.File.(string); ok {
		settings.Filename = strings.TrimSpace(value)
	} else if value, ok := early.Log.Audit.Filename.(string); ok {
		settings.Filename = strings.TrimSpace(value)
	}
	if !auditFilenamePattern.MatchString(settings.Filename) {
		settings.Filename = "audit.log"
	}
	if value, ok := early.Log.Audit.Group.(string); ok {
		settings.Group = strings.TrimSpace(value)
	}
	return settings
}
