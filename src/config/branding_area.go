package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"gopkg.in/yaml.v3"
)

// MigrateBrandingArea is retained for source compatibility. Configuration
// settings stay in their supplying file; the only automatic migration is the
// credential migration handled by migrateConfigAreas.
func MigrateBrandingArea(configPath string) error {
	_ = configPath
	return nil
}

// SaveBrandingArea writes changed branding settings to their current sources.
func SaveBrandingArea(cfg *AppConfig) error {
	if cfg == nil {
		return fmt.Errorf("save branding config: nil config")
	}
	return SaveConfig(cfg)
}

// ValidateBrandingConfig normalizes branding values according to AI.md requirements
// and PART 16 before a setup or admin write.
func ValidateBrandingConfig(cfg *AppConfig) {
	if cfg == nil {
		return
	}
	validateServerBranding(cfg)
	validateServerSEO(cfg)
}

func mappingValue(node *yaml.Node, key string) (*yaml.Node, bool) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, false
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1], true
		}
	}
	return nil, false
}

func appendMapping(node, key, value *yaml.Node) {
	node.Content = append(node.Content, key, value)
}

func removeMappingKey(node *yaml.Node, key string) {
	if node == nil || node.Kind != yaml.MappingNode {
		return
	}
	kept := node.Content[:0]
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			continue
		}
		kept = append(kept, node.Content[i], node.Content[i+1])
	}
	node.Content = kept
}

func newMappingNode() *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
}

func scalarNode(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

func writeConfigAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	defer func() {
		if err := os.Remove(tempPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "Warning: remove temporary config file %s: %v\n", tempPath, err)
		}
	}()
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	written, err := file.Write(data)
	if err != nil {
		_ = file.Close()
		return err
	}
	if written != len(data) {
		_ = file.Close()
		return fmt.Errorf("short write: wrote %d of %d bytes", written, len(data))
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		return err
	}
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := directory.Sync(); err != nil {
			_ = directory.Close()
			return err
		}
	}
	return directory.Close()
}
