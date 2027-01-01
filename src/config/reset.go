package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// ResetConnectionSettings holds only current database connection values needed
// to reconnect after an application reset.
type ResetConnectionSettings struct {
	FileValues   map[string]any
	SecretValues map[string]any
}

// ReadResetConnectionSettings reads current db.* values without changing files.
func ReadResetConnectionSettings() (ResetConnectionSettings, error) {
	all, err := ReadAllSettings()
	if errors.Is(err, os.ErrNotExist) {
		all = map[string]any{}
	} else if err != nil {
		return ResetConnectionSettings{}, err
	}
	fileValues := make(map[string]any)
	for key, value := range all {
		if strings.HasPrefix(key, "db.") {
			fileValues[key] = value
		}
	}
	secretValue, exists, err := ReadSecretValue("db")
	if err != nil {
		return ResetConnectionSettings{}, err
	}
	secretValues := map[string]any{}
	if exists {
		if values, ok := secretValue.(map[string]interface{}); ok {
			secretValues = values
		} else {
			return ResetConnectionSettings{}, fmt.Errorf("database secrets have an invalid shape")
		}
	}
	return ResetConnectionSettings{FileValues: fileValues, SecretValues: secretValues}, nil
}

// WriteResetConnectionSettings atomically rewrites secrets.yml and server.yml
// with only current connection values and the temporary reset marker.
func WriteResetConnectionSettings(configDir string, settings ResetConnectionSettings) error {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return fmt.Errorf("create configuration directory: %w", err)
	}
	secrets := map[string]any{}
	if len(settings.SecretValues) != 0 {
		secrets["db"] = settings.SecretValues
	}
	if err := writeResetYAML(filepath.Join(configDir, "secrets.yml"), secrets); err != nil {
		return err
	}
	server := map[string]any{"server": map[string]any{"spec_version": "0"}}
	keys := make([]string, 0, len(settings.FileValues))
	for key := range settings.FileValues {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !strings.HasPrefix(key, "db.") {
			return fmt.Errorf("refuse to preserve non-database setting %q during reset", key)
		}
		if err := setResetMapPath(server, strings.Split(key, "."), settings.FileValues[key]); err != nil {
			return err
		}
	}
	return writeResetYAML(filepath.Join(configDir, "server.yml"), server)
}

// FinishResetConnectionSettings removes the reset marker after all owned paths
// have been wiped, leaving only the preserved database connection settings.
func FinishResetConnectionSettings(configDir string, settings ResetConnectionSettings) error {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return fmt.Errorf("create configuration directory: %w", err)
	}
	server := map[string]any{}
	keys := make([]string, 0, len(settings.FileValues))
	for key := range settings.FileValues {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !strings.HasPrefix(key, "db.") {
			return fmt.Errorf("refuse to preserve non-database setting %q during reset", key)
		}
		if err := setResetMapPath(server, strings.Split(key, "."), settings.FileValues[key]); err != nil {
			return err
		}
	}
	return writeResetYAML(filepath.Join(configDir, "server.yml"), server)
}

func setResetMapPath(root map[string]any, parts []string, value any) error {
	if len(parts) == 0 {
		return fmt.Errorf("database setting path is empty")
	}
	current := root
	for _, part := range parts[:len(parts)-1] {
		child, ok := current[part]
		if !ok {
			next := map[string]any{}
			current[part] = next
			current = next
			continue
		}
		next, ok := child.(map[string]any)
		if !ok {
			return fmt.Errorf("database setting path conflicts at %q", part)
		}
		current = next
	}
	current[parts[len(parts)-1]] = value
	return nil
}

func writeResetYAML(path string, value any) error {
	data, err := yaml.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode reset configuration: %w", err)
	}
	if err := secureConfigDirectory(filepath.Dir(path)); err != nil {
		return fmt.Errorf("secure reset configuration directory: %w", err)
	}
	if err := writeConfigAtomic(path, data, 0o600); err != nil {
		return fmt.Errorf("write reset configuration: %w", err)
	}
	return nil
}
