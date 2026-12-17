package config

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

var errUnsafePrivateConfig = errors.New("private configuration path cannot be secured")

// DropinDirName is the optional drop-in directory next to server.yml
// (AI.md requirements, "Drop-in Config Directory").
const (
	DropinDirName       = "server.d"
	LegacyDropinDirName = "yaml.d"
)

// DropinOverride records a setting that a drop-in file overrode: the dotted key
// and the file that won, so the startup log can name it.
type DropinOverride struct {
	Key  string
	File string
}

// LayerReport describes how the last configuration load was assembled from
// server.yml and the server.d drop-ins.
type LayerReport struct {
	// Files are the loaded drop-ins in merge order, as "server.d/{name}".
	Files []string
	// Overrides lists keys set by more than one layer; the last file wins.
	Overrides []DropinOverride
	// Sources maps every dotted key set by a drop-in to the winning file.
	Sources     map[string]string
	SourceLines map[string]int
	// Warnings are drop-ins that were skipped (unreadable, unsafe permissions).
	Warnings []string
}

var (
	layerReportMu sync.RWMutex
	layerReport   LayerReport
)

// GetLayerReport returns a copy of the report from the most recent load.
func GetLayerReport() LayerReport {
	layerReportMu.RLock()
	defer layerReportMu.RUnlock()
	out := LayerReport{
		Files:       append([]string(nil), layerReport.Files...),
		Overrides:   append([]DropinOverride(nil), layerReport.Overrides...),
		Warnings:    append([]string(nil), layerReport.Warnings...),
		Sources:     make(map[string]string, len(layerReport.Sources)),
		SourceLines: make(map[string]int, len(layerReport.SourceLines)),
	}
	for k, v := range layerReport.Sources {
		out.Sources[k] = v
	}
	for k, v := range layerReport.SourceLines {
		out.SourceLines[k] = v
	}
	return out
}

func setLayerReport(r LayerReport) {
	layerReportMu.Lock()
	layerReport = r
	layerReportMu.Unlock()
}

// DropinSource returns the drop-in file that owns the dotted setting key, or an
// empty string when no drop-in sets it. A key also counts as owned when a
// drop-in sets one of its parents or children as a whole value.
func DropinSource(key string) string {
	layerReportMu.RLock()
	defer layerReportMu.RUnlock()
	if file, ok := layerReport.Sources[key]; ok {
		return file
	}
	for owned, file := range layerReport.Sources {
		if strings.HasPrefix(key, owned+".") || strings.HasPrefix(owned, key+".") {
			return file
		}
	}
	return ""
}

func ConfigSourceLine(key string) (string, int) {
	layerReportMu.RLock()
	defer layerReportMu.RUnlock()
	for owned, file := range layerReport.Sources {
		if key == owned || strings.HasPrefix(key, owned+".") || strings.HasPrefix(owned, key+".") {
			return file, layerReport.SourceLines[owned]
		}
	}
	for owned, line := range layerReport.SourceLines {
		if key == owned || strings.HasPrefix(key, owned+".") || strings.HasPrefix(owned, key+".") {
			return "server.yml", line
		}
	}
	return "server.yml", 0
}

// DropinDir returns the server.d directory that belongs to configPath.
func DropinDir(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), DropinDirName)
}

// prepareDropinDir adopts the previous yaml.d layout once. When the config
// directory is read-only, it keeps reading that directory without modifying it.
func prepareDropinDir(configPath string) (string, []string) {
	current := DropinDir(configPath)
	legacy := filepath.Join(filepath.Dir(configPath), LegacyDropinDirName)
	currentInfo, currentErr := os.Lstat(current)
	legacyInfo, legacyErr := os.Lstat(legacy)
	currentExists := currentErr == nil
	legacyExists := legacyErr == nil
	if currentErr != nil && !os.IsNotExist(currentErr) {
		return current, []string{fmt.Sprintf("%s: cannot inspect drop-in directory: %v", DropinDirName, currentErr)}
	}
	if legacyErr != nil && !os.IsNotExist(legacyErr) {
		return current, []string{fmt.Sprintf("%s: cannot inspect legacy drop-in directory: %v", LegacyDropinDirName, legacyErr)}
	}
	if currentExists {
		if legacyExists {
			return current, []string{fmt.Sprintf("%s is present; ignoring legacy %s", DropinDirName, LegacyDropinDirName)}
		}
		return current, nil
	}
	if !legacyExists {
		return current, nil
	}
	if err := os.Rename(legacy, current); err == nil {
		if currentInfo == nil && legacyInfo != nil && legacyInfo.IsDir() && legacyInfo.Mode()&os.ModeSymlink == 0 {
			if err := os.Chmod(current, 0o700); err != nil {
				return current, []string{fmt.Sprintf("%s: migrated from %s but could not set mode 0700: %v", DropinDirName, LegacyDropinDirName, err)}
			}
		}
		return current, nil
	} else {
		return legacy, []string{fmt.Sprintf("using legacy %s as %s because it could not be renamed: %v", LegacyDropinDirName, DropinDirName, err)}
	}
}

// listDropinFiles returns the usable drop-in files in byte-wise filename order.
// Only *.yml and *.yaml regular files qualify; hidden files, backups, other
// extensions and subdirectories are ignored. A symlink is followed only when
// its target stays inside the directory, and file permissions are repaired
// to 0600 before the file is accepted.
func listDropinFiles(dir string) (files, warnings []string) {
	files, warnings, _ = listDropinFilesStrictness(dir, false)
	return files, warnings
}

func listDropinFilesStrictness(dir string, strict bool) (files, warnings []string, resultErr error) {
	if runtime.GOOS != "windows" {
		warning, err := enforceConfigPrivateMode(dir, 0o700, strict)
		if err != nil {
			return nil, warnings, err
		}
		if warning != "" {
			warnings = append(warnings, warning)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, nil
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, []string{fmt.Sprintf("%s: %v", DropinDirName, err)}, nil
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)

	for _, name := range names {
		if strings.HasPrefix(name, ".") || strings.HasSuffix(name, "~") ||
			strings.HasSuffix(name, ".bak") || strings.HasSuffix(name, ".orig") {
			continue
		}
		if ext := filepath.Ext(name); ext != ".yml" && ext != ".yaml" {
			continue
		}

		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(path)
			if err != nil || !pathInside(realDir, target) {
				warnings = append(warnings, fmt.Sprintf("%s/%s: symlink target is outside %s and was ignored", DropinDirName, name, DropinDirName))
				continue
			}
			info, err = os.Stat(target)
			if err != nil {
				continue
			}
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			if err := os.Chmod(path, 0o600); err != nil {
				if info.Mode().Perm() == 0o600 {
					log.Printf("WARNING: private configuration file %s already has mode 0600 but its mode could not be changed: %v", path, err)
				} else if strict {
					return nil, warnings, fmt.Errorf("%w: %s is not private and cannot be changed to mode 0600: %v", errUnsafePrivateConfig, path, err)
				} else {
					warnings = append(warnings, fmt.Sprintf("%s/%s: refused, could not set mode 0600: %v", DropinDirName, name, err))
					continue
				}
			}
			info, err = os.Stat(path)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
				if strict {
					return nil, warnings, fmt.Errorf("%w: %s is not mode 0600", errUnsafePrivateConfig, path)
				}
				warnings = append(warnings, fmt.Sprintf("%s/%s: refused, could not verify mode 0600", DropinDirName, name))
				continue
			}
		}
		files = append(files, path)
	}
	return files, warnings, nil
}

func enforcePrivateConfigFile(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	warning, err := enforceConfigPrivateMode(path, 0o600, true)
	if warning != "" {
		log.Printf("WARNING: private configuration file %s", warning)
	}
	return err
}

func enforceConfigPrivateMode(path string, expected os.FileMode, strict bool) (string, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode().Perm() == expected {
		if err := os.Chmod(path, expected); err != nil {
			return fmt.Sprintf("%s already has mode %04o but its mode could not be changed: %v", path, expected, err), nil
		}
		return "", nil
	}
	if err := os.Chmod(path, expected); err != nil {
		if info.Mode().Perm() == expected {
			return fmt.Sprintf("%s already has mode %04o but could not be changed: %v", path, expected, err), nil
		}
		if strict {
			return "", fmt.Errorf("%w: %s is mode %04o and cannot be changed to %04o: %v", errUnsafePrivateConfig, path, info.Mode().Perm(), expected, err)
		}
		return fmt.Sprintf("%s is not private and could not be changed to mode %04o: %v", path, expected, err), nil
	}
	info, err = os.Stat(path)
	if err != nil || info.Mode().Perm() != expected {
		if strict {
			return "", fmt.Errorf("%w: %s is not mode %04o after permission repair", errUnsafePrivateConfig, path, expected)
		}
		return fmt.Sprintf("%s could not be verified at mode %04o", path, expected), nil
	}
	return "", nil
}

// pathInside reports whether target is dir itself or lies beneath it.
func pathInside(dir, target string) bool {
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// rootMapping returns the top-level mapping of a parsed YAML document, or nil
// when the document is empty.
func rootMapping(doc *yaml.Node) (*yaml.Node, error) {
	if doc == nil || doc.Kind == 0 {
		return nil, nil
	}
	root := doc
	if doc.Kind == yaml.DocumentNode {
		if len(doc.Content) == 0 {
			return nil, nil
		}
		root = doc.Content[0]
	}
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		return nil, nil
	}
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("line %d: the top level must be a mapping", root.Line)
	}
	return root, nil
}

// parseLayer parses one config file. A duplicate key anywhere in the file, a
// syntax error or a value of the wrong type is an error that names the file.
func parseLayer(label string, data []byte) (*yaml.Node, error) {
	var probe interface{}
	if err := yaml.Unmarshal(data, &probe); err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	var typed AppConfig
	if err := yaml.Unmarshal(data, &typed); err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	root, err := rootMapping(&doc)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	migrateLegacyServerSections(root)
	migrateLegacyDNSProviderAliases(root)
	pruneNullValues(root)
	return root, nil
}

// pruneNullValues removes null mapping entries so they leave lower layers
// unchanged instead of decoding as zero values.
func pruneNullValues(node *yaml.Node) {
	if node == nil || node.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(node.Content); {
		value := node.Content[i+1]
		if value.Kind == yaml.ScalarNode && value.Tag == "!!null" {
			node.Content = append(node.Content[:i], node.Content[i+2:]...)
			continue
		}
		if value.Kind == yaml.MappingNode {
			originalCount := len(value.Content)
			pruneNullValues(value)
			if originalCount > 0 && len(value.Content) == 0 {
				node.Content = append(node.Content[:i], node.Content[i+2:]...)
				continue
			}
		}
		i += 2
	}
}

// leafPaths calls visit for every leaf under node. A scalar and a sequence are
// leaves; mappings are walked.
func leafPaths(node *yaml.Node, prefix string, visit func(path string, value *yaml.Node)) {
	if node == nil || node.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i].Value
		value := node.Content[i+1]
		path := key
		if prefix != "" {
			path = prefix + "." + key
		}
		if value.Kind == yaml.MappingNode {
			leafPaths(value, path, visit)
			continue
		}
		visit(path, value)
	}
}

// mergeLayer merges src into dst: maps merge key by key and recursively, while
// a scalar or a list in src replaces the earlier value whole.
func mergeLayer(dst, src *yaml.Node, prefix, label string) error {
	for i := 0; i+1 < len(src.Content); i += 2 {
		keyNode := src.Content[i]
		value := src.Content[i+1]
		path := keyNode.Value
		if prefix != "" {
			path = prefix + "." + keyNode.Value
		}
		index := -1
		for j := 0; j+1 < len(dst.Content); j += 2 {
			if dst.Content[j].Value == keyNode.Value {
				index = j
				break
			}
		}

		if index >= 0 && value.Kind == yaml.MappingNode && dst.Content[index+1].Kind == yaml.MappingNode {
			if err := mergeLayer(dst.Content[index+1], value, path, label); err != nil {
				return err
			}
			continue
		}
		if index >= 0 {
			dst.Content[index+1] = value
			continue
		}
		dst.Content = append(dst.Content, keyNode, value)
	}
	return nil
}

// loadLayers reads server.yml (when configPath names one) and every drop-in and
// merges them into one mapping in precedence order. It returns the merged
// mapping and the report of what was loaded. With strict set, any invalid file
// is an error; otherwise an invalid drop-in is skipped with a warning and an
// invalid server.yml is an error the caller turns into the defaults.
func loadLayers(configPath string, strict bool) (*yaml.Node, LayerReport, error) {
	report := LayerReport{Sources: map[string]string{}, SourceLines: map[string]int{}}
	setBy := map[string]string{}
	legacyAliasConflict := false
	legacyRateLimits := make(map[string]*yaml.Node)

	merged := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}

	if configPath != "" {
		if err := enforcePrivateConfigFile(configPath); err != nil {
			return nil, report, err
		}
		data, err := os.ReadFile(configPath)
		if err != nil {
			return nil, report, err
		}
		legacyAliasConflict = recordLegacyAliasConflicts(data, legacyRateLimits)
		root, err := parseLayer(configPath, data)
		if err != nil {
			return nil, report, err
		}
		if root != nil {
			merged = root
			leafPaths(root, "", func(path string, value *yaml.Node) {
				setBy[path] = "server.yml"
				report.SourceLines[path] = value.Line
			})
		}
	}

	if configPath == "" {
		setLegacyConfigAliasConflict(false)
		return merged, report, nil
	}

	dropinDir, layoutWarnings := prepareDropinDir(configPath)
	report.Warnings = append(report.Warnings, layoutWarnings...)
	files, warnings, err := listDropinFilesStrictness(dropinDir, strict)
	if err != nil {
		return nil, report, err
	}
	report.Warnings = append(report.Warnings, warnings...)

	for _, path := range files {
		label := DropinDirName + "/" + filepath.Base(path)
		data, err := os.ReadFile(path)
		if err != nil {
			if strict {
				return nil, report, fmt.Errorf("%s: %w", label, err)
			}
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s: %v", label, err))
			continue
		}
		legacyAliasConflict = recordLegacyAliasConflicts(data, legacyRateLimits)
		root, err := parseLayer(label, data)
		if err != nil {
			if strict {
				return nil, report, err
			}
			report.Warnings = append(report.Warnings, err.Error()+" (file skipped)")
			continue
		}

		report.Files = append(report.Files, label)
		if root == nil {
			continue
		}
		if err := mergeLayer(merged, root, "", label); err != nil {
			if strict {
				return nil, report, err
			}
			report.Warnings = append(report.Warnings, err.Error()+" (file skipped)")
			continue
		}
		leafPaths(root, "", func(p string, value *yaml.Node) {
			if _, seen := setBy[p]; seen {
				report.Overrides = append(report.Overrides, DropinOverride{Key: p, File: label})
			}
			setBy[p] = label
			report.Sources[p] = label
			report.SourceLines[p] = value.Line
		})
	}
	server, hasServer := mappingValue(merged, "server")
	setLegacyConfigAliasConflict(legacyAliasConflict || len(conflictingLegacyAliases(merged, server, hasServer)) > 0)
	return merged, report, nil
}

func recordLegacyAliasConflicts(data []byte, previous map[string]*yaml.Node) bool {
	var document yaml.Node
	if yaml.Unmarshal(data, &document) != nil {
		return false
	}
	root, err := rootMapping(&document)
	if err != nil || root == nil {
		return false
	}
	server, hasServer := mappingValue(root, "server")
	conflict := len(conflictingLegacyAliases(root, server, hasServer)) > 0
	canonical, hasCanonical := mappingValue(root, "limit")
	if hasCanonical && canonical.Kind == yaml.MappingNode {
		leaves := make(map[string]*yaml.Node)
		collectLimitLeaves(canonical, "", leaves)
		for path, value := range leaves {
			previous["canonical."+path] = cloneYAMLNode(value)
		}
	}
	if hasServer && server != nil && server.Kind == yaml.MappingNode {
		for _, alias := range []string{"rate_limit", "limits"} {
			section, exists := mappingValue(server, alias)
			if !exists {
				continue
			}
			leaves := make(map[string]*yaml.Node)
			collectLimitLeaves(section, "", leaves)
			for path, value := range leaves {
				if isRemovedLegacyLimitKey(strings.Split(path, ".")) {
					continue
				}
				if _, canonicalExists := nodeAtPath(root, append([]string{"limit"}, strings.Split(path, ".")...)), hasCanonical; canonicalExists {
					continue
				}
				previous[alias+"."+path] = cloneYAMLNode(value)
			}
		}
	}
	for key, value := range previous {
		alias, path, found := strings.Cut(key, ".")
		if !found || (alias != "rate_limit" && alias != "limits") || previous["canonical."+path] != nil {
			continue
		}
		other := "limits"
		if alias == other {
			other = "rate_limit"
		}
		if opposite := previous[other+"."+path]; opposite != nil && !yamlConfigValuesEqual(value, opposite) {
			conflict = true
		}
	}
	return conflict
}

// applyLayers decodes the merged mapping over cfg, so values missing from every
// file keep their built-in defaults.
func applyLayers(cfg *AppConfig, merged *yaml.Node) error {
	if merged == nil || len(merged.Content) == 0 {
		return nil
	}
	return merged.Decode(cfg)
}
