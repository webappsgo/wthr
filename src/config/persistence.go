package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/webappsgo/wthr/src/cryptoutil"
	"github.com/webappsgo/wthr/src/dnsprovider"
)

var nodeConfigPrefixes = []string{
	"server.port", "server.address", "server.fqdn", "server.mode", "server.api_version", "server.baseurl",
	"server.pid", "server.daemonize", "server.public_origin", "debug", "db", "cache", "ssl", "proxy",
	"cluster.node_id", "cluster.display_name", "cluster.public_url", "cluster.id",
	"server.cluster.node_id", "server.cluster.display_name", "server.cluster.public_url",
	"server.cluster.id",
}

const canonicalServerConfigHeader = "# Base configuration. Files in server.d/ override it, credentials are in secrets.yml; see docs/configuration.md.\n\n"

var errUnsafeSecretMigration = errors.New("could not safely migrate credentials")

// IsNodeLocalConfigKey reports whether a setting belongs to this node rather
// than to the cluster-wide configuration database.
func IsNodeLocalConfigKey(key string) bool {
	for _, prefix := range nodeConfigPrefixes {
		if key == prefix || strings.HasPrefix(key, prefix+".") {
			return true
		}
	}
	return false
}

// ReadLegacyClusterID reads the old file-backed cluster identity so startup
// can move it into the primary database before removing the obsolete setting.
func ReadLegacyClusterID() (string, bool, error) {
	configPath := resolveConfigPath()
	merged, _, err := loadLayers(configPath, false)
	if err != nil {
		return "", false, err
	}
	for _, path := range [][]string{{"cluster", "id"}, {"server", "cluster", "id"}} {
		node := nodeAtPath(merged, path)
		if node == nil {
			continue
		}
		var value string
		if err := node.Decode(&value); err != nil {
			return "", false, fmt.Errorf("decode legacy cluster identity: %w", err)
		}
		return strings.TrimSpace(value), true, nil
	}
	return "", false, nil
}

// DeleteLegacyClusterID removes the retired file-backed cluster identity keys.
func DeleteLegacyClusterID() error {
	for _, key := range []string{"cluster.id", "server.cluster.id"} {
		if err := DeleteSetting(key); err != nil {
			return fmt.Errorf("remove legacy cluster identity %s: %w", key, err)
		}
	}
	return nil
}

// CanonicalConfigOwner returns the current file supplying a setting, or the
// default write target when no drop-in supplies it.
func CanonicalConfigOwner(key string) string {
	if isSecretConfigKey(key, "") {
		return "secrets.yml"
	}
	if source := DropinSource(key); source != "" {
		return source
	}
	return "server.yml"
}

func saveConfigFiles(configPath string, configData []byte) error {
	var configDoc yaml.Node
	if err := yaml.Unmarshal(configData, &configDoc); err != nil {
		return fmt.Errorf("parse marshaled config: %w", err)
	}
	configRoot, err := rootMapping(&configDoc)
	if err != nil {
		return err
	}
	if configRoot == nil {
		configRoot = newMappingNode()
	}

	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	if err := secureConfigDirectory(filepath.Dir(configPath)); err != nil {
		return fmt.Errorf("secure config directory: %w", err)
	}
	if _, report, err := loadLayers(configPath, false); err == nil {
		setLayerReport(report)
	}
	var writeErr error
	walkConfigValues(configRoot, "", func(key string, value *yaml.Node) {
		if writeErr != nil {
			return
		}
		var decoded any
		if err := value.Decode(&decoded); err != nil {
			writeErr = fmt.Errorf("decode config setting %s: %w", key, err)
			return
		}
		if isSecretConfigKey(key, value.Value) && decoded == "" {
			writeErr = deleteSettingAt(configPath, key, false)
			return
		}
		writeErr = writeSettingAtWithoutRefresh(configPath, key, decoded, false)
	})
	if writeErr != nil {
		return fmt.Errorf("write config setting: %w", writeErr)
	}
	return nil
}

func walkConfigValues(node *yaml.Node, prefix string, visit func(string, *yaml.Node)) {
	if node == nil {
		return
	}
	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i].Value
			if prefix != "" {
				key = prefix + "." + key
			}
			walkConfigValues(node.Content[i+1], key, visit)
		}
	case yaml.SequenceNode:
		scalarValues := true
		for _, child := range node.Content {
			if child.Kind != yaml.ScalarNode {
				scalarValues = false
				break
			}
		}
		if scalarValues && !isSecretConfigKey(prefix, "") {
			visit(prefix, node)
			return
		}
		for index, child := range node.Content {
			walkConfigValues(child, fmt.Sprintf("%s.%d", prefix, index), visit)
		}
	default:
		visit(prefix, node)
	}
}

func migrateConfigAreas(configPath string) error {
	setLegacyConfigMigrationDegraded(false)
	if SecretsFileUnreadable() {
		return nil
	}
	if err := migrateContactWebhookSecretKeys(); err != nil {
		return err
	}
	if err := migrateLegacyConfigLayout(configPath); err != nil {
		return err
	}
	if err := migrateServerFileSecrets(configPath); err != nil {
		return err
	}
	return migrateDropinSecrets(configPath)
}

func migrateLegacyConfigLayout(configPath string) error {
	dropinDir, _ := prepareDropinDir(configPath)
	paths := []string{configPath}
	files, _ := listDropinFiles(dropinDir)
	paths = append(paths, files...)
	for _, path := range paths {
		if err := migrateLegacyConfigFile(path); err != nil {
			return err
		}
	}
	return nil
}

func migrateLegacyConfigFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config file for key migration: %w", err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil
	}
	root, err := rootMapping(&doc)
	if err != nil || root == nil {
		return err
	}
	server, hasServer := mappingValue(root, "server")
	conflicts := conflictingLegacyAliases(root, server, hasServer)
	if conflicts["rate_limit"] {
		fmt.Fprintf(os.Stderr, "Warning: conflicting legacy rate_limit and limits sections in %s were preserved; set canonical limit values to resolve the conflict\n", filepath.Base(path))
	}
	if conflicts["dns01.provider"] {
		fmt.Fprintf(os.Stderr, "Warning: conflicting legacy DNS provider aliases in %s were preserved; set ssl.letsencrypt.dns_provider to resolve the conflict\n", filepath.Base(path))
	}
	changed := migrateLegacyServerSections(root)
	changed = migrateLegacyDNSProviderAliases(root) || changed
	dnsChanged, dnsInvalid := migrateLegacyDNSCredentialCiphertext(root)
	changed = dnsChanged || changed
	if dnsInvalid {
		setLegacyConfigMigrationDegraded(true)
		fmt.Fprintf(os.Stderr, "Error: legacy DNS credentials in %s could not be migrated; encrypted values were preserved\n", filepath.Base(path))
	}
	if !changed && len(conflicts) == 0 && !dnsInvalid {
		return nil
	}
	backupPath := path + ".bak"
	if err := writeConfigAtomic(backupPath, data, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not migrate legacy config keys in %s because its backup cannot be written; legacy values remain active: %v\n", filepath.Base(path), err)
		return nil
	}
	if !changed {
		return nil
	}
	encoded, err := marshalYAMLNode(&doc)
	if err != nil {
		return fmt.Errorf("encode migrated config file %s: %w", filepath.Base(path), err)
	}
	if err := writeConfigAtomic(path, encoded, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not rewrite legacy config keys in %s; legacy values remain active: %v\n", filepath.Base(path), err)
	}
	return nil
}

func migrateLegacyDNSCredentialCiphertext(root *yaml.Node) (bool, bool) {
	legacyPaths := [][]string{
		{"ssl", "dns01", "credentials_encrypted"},
		{"ssl", "letsencrypt", "credentials_encrypted"},
	}
	var legacy []*yaml.Node
	for _, path := range legacyPaths {
		if value := nodeAtPath(root, path); value != nil {
			legacy = append(legacy, value)
		}
	}
	if len(legacy) == 0 {
		return false, false
	}
	invalid := func() (bool, bool) { return false, true }
	provider := nodeAtPath(root, []string{"ssl", "letsencrypt", "dns_provider"})
	if provider == nil {
		provider = nodeAtPath(root, []string{"ssl", "letsencrypt", "provider"})
	}
	if provider == nil {
		provider = nodeAtPath(root, []string{"ssl", "dns01", "provider"})
	}
	if provider == nil || !validDNSProviderID(provider.Value) {
		return invalid()
	}
	keyNode := nodeAtPath(root, []string{"security", "encryption_key"})
	key := ""
	if keyNode != nil && keyNode.Kind == yaml.ScalarNode {
		key = keyNode.Value
	}
	if key == "" {
		var err error
		key, err = ReadSecret("server.security.encryption_key")
		if err == nil && key == "" {
			key, err = ReadSecret("security.encryption_key")
		}
		if err != nil {
			return invalid()
		}
	}
	credentials := make(map[string]string)
	for _, value := range legacy {
		if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
			return invalid()
		}
		body, ok := strings.CutPrefix(value.Value, "enc:v1:")
		if !ok {
			return invalid()
		}
		plaintext, err := cryptoutil.DecryptAtRest(key, body)
		if err != nil {
			return invalid()
		}
		var decoded map[string]string
		decoder := json.NewDecoder(bytes.NewBufferString(plaintext))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&decoded); err != nil || decoded == nil {
			return invalid()
		}
		if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
			return invalid()
		}
		for name, credential := range decoded {
			if !validDNSCredentialName(name) || credential == "" {
				return invalid()
			}
			if _, duplicate := credentials[name]; duplicate {
				return invalid()
			}
			credentials[name] = credential
		}
	}
	if len(credentials) == 0 {
		return invalid()
	}
	for name, credential := range credentials {
		for _, secretPath := range []string{
			"ssl.letsencrypt.dns_credentials." + name,
			"server.ssl.letsencrypt.dns_credentials." + name,
		} {
			stored, exists, err := ReadSecretValue(secretPath)
			if err != nil {
				return invalid()
			}
			if exists {
				sealed, ok := stored.(string)
				body, encrypted := strings.CutPrefix(sealed, "enc:v1:")
				plaintext, decryptErr := cryptoutil.DecryptAtRest(key, body)
				if !ok || !encrypted || decryptErr != nil || plaintext != credential {
					return invalid()
				}
			}
		}
		path := []string{"ssl", "letsencrypt", "dns_credentials", name}
		if existing := nodeAtPath(root, path); existing != nil {
			if existing.Kind != yaml.ScalarNode || existing.Value != credential {
				return invalid()
			}
			return invalid()
		}
		sealed, err := cryptoutil.EncryptAtRest(key, credential)
		if err != nil {
			return invalid()
		}
		credentials[name] = "enc:v1:" + sealed
	}
	values := make([]secretConfigValue, 0, len(credentials))
	for name, value := range credentials {
		values = append(values, secretConfigValue{
			key:   "ssl.letsencrypt.dns_credentials." + name,
			value: &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value},
		})
	}
	if err := persistSecretConfigValues(values); err != nil {
		return invalid()
	}
	for _, path := range legacyPaths {
		removeNodePath(root, path)
	}
	return true, false
}

func validDNSProviderID(value string) bool {
	return dnsprovider.IsName(value)
}

func validDNSCredentialName(value string) bool {
	if value == "" {
		return false
	}
	for index, char := range value {
		if index == 0 && (char != '_' && (char < 'A' || char > 'Z')) {
			return false
		}
		if char < 'A' || char > 'Z' {
			if char < '0' || char > '9' {
				if char != '_' {
					return false
				}
			}
		}
	}
	return true
}

func migrateServerFileSecrets(configPath string) error {
	data, err := os.ReadFile(configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read server config for credential migration: %w", err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parse server config for credential migration: %w", err)
	}
	root, err := rootMapping(&doc)
	if err != nil || root == nil {
		return err
	}
	var paths []string
	candidates := make(map[string]secretConfigValue)
	walkConfigLeaves(root, "", func(key string, value *yaml.Node) {
		if isSecretConfigKey(key, value.Value) {
			paths = append(paths, key)
			canonicalKey := canonicalCredentialKey(key)
			current, exists := candidates[canonicalKey]
			if !exists || key == canonicalKey && current.sourceKey != canonicalKey {
				candidates[canonicalKey] = secretConfigValue{key: canonicalKey, sourceKey: key, value: cloneYAMLNode(value)}
			}
		}
	})
	if len(paths) == 0 {
		return nil
	}
	if err := secureConfigDirectory(filepath.Dir(configPath)); err != nil {
		return fmt.Errorf("%w: secure config directory before credential migration: %v", errUnsafeSecretMigration, err)
	}
	secretRoot, err := readSecretsFile()
	if err != nil {
		return fmt.Errorf("%w: read existing secrets: %v", errUnsafeSecretMigration, err)
	}
	secretValues := make([]secretConfigValue, 0, len(candidates))
	backupRoot := cloneYAMLNode(root)
	for _, candidate := range candidates {
		if !secretPathExists(secretRoot, strings.Split(candidate.key, ".")) {
			secretValues = append(secretValues, candidate)
		}
	}
	for _, key := range paths {
		removeNodePath(backupRoot, strings.Split(key, "."))
	}
	backupData, err := marshalYAMLNode(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{backupRoot}})
	if err != nil {
		return fmt.Errorf("%w: encode redacted server config backup: %v", errUnsafeSecretMigration, err)
	}
	if err := writeConfigAtomic(configPath+".bak", backupData, 0o600); err != nil {
		return fmt.Errorf("%w: back up server config before credential migration: %v", errUnsafeSecretMigration, err)
	}
	if err := persistSecretConfigValues(secretValues); err != nil {
		return fmt.Errorf("%w: write secrets file: %v", errUnsafeSecretMigration, err)
	}
	for _, key := range paths {
		removeNodePath(root, strings.Split(key, "."))
	}
	encoded, err := marshalYAMLNode(&doc)
	if err != nil {
		return fmt.Errorf("%w: encode server config after credential migration: %v", errUnsafeSecretMigration, err)
	}
	if err := writeConfigAtomic(configPath, encoded, 0o600); err != nil {
		return fmt.Errorf("%w: remove credentials from server config: %v", errUnsafeSecretMigration, err)
	}
	return nil
}

// migrateDropinSecrets moves credentials from loaded operator drop-ins to
// secrets.yml. Existing secrets.yml values win, and among drop-ins the last
// file in configured merge order wins. Secret storage is written before any
// source drop-in is rewritten, making an interrupted migration retry-safe.
func migrateDropinSecrets(configPath string) error {
	dropinDir, layoutWarnings := prepareDropinDir(configPath)
	files, warnings := listDropinFiles(dropinDir)
	warnings = append(layoutWarnings, warnings...)
	for _, warning := range warnings {
		if strings.Contains(warning, ": refused,") {
			return fmt.Errorf("%w: %s", errUnsafeSecretMigration, warning)
		}
	}
	type sourceFile struct {
		path string
		root *yaml.Node
	}
	sources := make([]sourceFile, 0, len(files))
	type secretWinner struct {
		fileIndex int
		canonical bool
		value     *yaml.Node
	}
	winners := make(map[string]secretWinner)
	for fileIndex, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("%w: read %s: %v", errUnsafeSecretMigration, filepath.Base(path), err)
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(data, &doc); err != nil {
			// The normal loader ignores malformed files. Report that migration
			// could not inspect this source without printing potentially secret
			// parser context or changing the operator's recovery file.
			fmt.Fprintf(os.Stderr, "Warning: could not inspect malformed %s/%s during credential migration; the normal config loader will ignore it\n", filepath.Base(dropinDir), filepath.Base(path))
			continue
		}
		root, err := rootMapping(&doc)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not inspect %s/%s during credential migration: top-level YAML value must be a mapping\n", DropinDirName, filepath.Base(path))
			continue
		}
		if root == nil {
			continue
		}
		sources = append(sources, sourceFile{path: path, root: cloneYAMLNode(root)})
		walkConfigLeaves(root, "", func(key string, value *yaml.Node) {
			if isSecretConfigKey(key, value.Value) {
				canonicalKey := canonicalCredentialKey(key)
				winner, exists := winners[canonicalKey]
				isCanonical := key == canonicalKey
				if !exists || fileIndex > winner.fileIndex || fileIndex == winner.fileIndex && isCanonical && !winner.canonical {
					winners[canonicalKey] = secretWinner{fileIndex: fileIndex, canonical: isCanonical, value: cloneYAMLNode(value)}
				}
			}
		})
	}
	if len(winners) == 0 {
		return nil
	}
	secretRoot, err := readSecretsFile()
	if err != nil {
		return fmt.Errorf("%w: read existing secrets: %v", errUnsafeSecretMigration, err)
	}
	secretValues := make([]secretConfigValue, 0, len(winners))
	for key, winner := range winners {
		if !secretPathExists(secretRoot, strings.Split(key, ".")) {
			secretValues = append(secretValues, secretConfigValue{key: key, value: winner.value})
		}
	}
	if err := persistSecretConfigValues(secretValues); err != nil {
		return fmt.Errorf("%w: write secrets file: %v", errUnsafeSecretMigration, err)
	}
	changed := make([]sourceFile, 0)
	for _, source := range sources {
		var keys []string
		walkConfigLeaves(source.root, "", func(key string, value *yaml.Node) {
			if isSecretConfigKey(key, value.Value) {
				keys = append(keys, key)
			}
		})
		if len(keys) == 0 {
			continue
		}
		for _, key := range keys {
			removeNodePath(source.root, strings.Split(key, "."))
		}
		changed = append(changed, source)
	}
	for _, source := range changed {
		encoded, err := marshalYAMLNode(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{source.root}})
		if err != nil {
			return fmt.Errorf("%w: encode %s: %v", errUnsafeSecretMigration, filepath.Base(source.path), err)
		}
		if err := writeConfigAtomic(source.path, encoded, 0o600); err != nil {
			return fmt.Errorf("%w: remove credentials from %s: %v", errUnsafeSecretMigration, filepath.Base(source.path), err)
		}
	}
	return nil
}

func secureConfigDirectory(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	return nil
}

func secretPathExists(root interface{}, parts []string) bool {
	current := root
	for _, part := range parts {
		switch typed := current.(type) {
		case map[string]interface{}:
			var exists bool
			current, exists = typed[part]
			if !exists {
				return false
			}
		case []interface{}:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(typed) {
				return false
			}
			current = typed[index]
		default:
			return false
		}
	}
	return current != nil
}

func removeNodePath(root *yaml.Node, parts []string) {
	if root == nil || len(parts) == 0 {
		return
	}
	current := root
	for _, part := range parts[:len(parts)-1] {
		if current.Kind == yaml.SequenceNode {
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(current.Content) {
				return
			}
			current = current.Content[index]
			continue
		}
		current, _ = mappingValue(current, part)
		if current == nil {
			return
		}
	}
	if current.Kind == yaml.SequenceNode {
		index, err := strconv.Atoi(parts[len(parts)-1])
		if err == nil && index >= 0 && index < len(current.Content) {
			current.Content[index] = scalarNode("")
		}
		return
	}
	removeMappingKey(current, parts[len(parts)-1])
	pruneEmptyMappings(root)
}

func pruneEmptyMappings(node *yaml.Node) bool {
	if node == nil || node.Kind != yaml.MappingNode {
		return false
	}
	kept := node.Content[:0]
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if value.Kind == yaml.MappingNode && pruneEmptyMappings(value) {
			continue
		}
		kept = append(kept, key, value)
	}
	node.Content = kept
	return len(node.Content) == 0
}

func mergeSecretsIntoConfig(merged *yaml.Node) error {
	values, err := readSecretsFile()
	if err != nil {
		return err
	}
	data, err := yaml.Marshal(values)
	if err != nil {
		return fmt.Errorf("encode secrets layer: %w", err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parse secrets layer: %w", err)
	}
	root, err := rootMapping(&doc)
	if err != nil || root == nil {
		return err
	}
	return mergeSecretNodes(merged, root)
}

func removeSecretConfigValues(root *yaml.Node) {
	var keys []string
	walkConfigLeaves(root, "", func(key string, value *yaml.Node) {
		if isSecretConfigKey(key, value.Value) {
			keys = append(keys, key)
		}
	})
	for _, key := range keys {
		removeNodePath(root, strings.Split(key, "."))
	}
}

func mergeSecretNodes(dst, src *yaml.Node) error {
	if dst == nil || src == nil {
		return nil
	}
	if dst.Kind == yaml.MappingNode && src.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(src.Content); i += 2 {
			key := src.Content[i].Value
			value := src.Content[i+1]
			current, exists := mappingValue(dst, key)
			if !exists {
				appendMapping(dst, cloneYAMLNode(src.Content[i]), cloneYAMLNode(value))
				continue
			}
			if err := mergeSecretNodes(current, value); err != nil {
				return err
			}
		}
		return nil
	}
	if dst.Kind == yaml.SequenceNode && src.Kind == yaml.SequenceNode {
		for index, value := range src.Content {
			if index >= len(dst.Content) {
				dst.Content = append(dst.Content, cloneYAMLNode(value))
				continue
			}
			if err := mergeSecretNodes(dst.Content[index], value); err != nil {
				return err
			}
		}
		return nil
	}
	*dst = *cloneYAMLNode(src)
	return nil
}

type secretConfigValue struct {
	key       string
	sourceKey string
	value     *yaml.Node
}

func persistSecretConfigValues(values []secretConfigValue) error {
	stored := make([]secretConfigValue, 0, len(values))
	for _, value := range values {
		if value.value != nil && value.value.Tag != "!!null" {
			stored = append(stored, value)
		}
	}
	if len(stored) == 0 {
		return nil
	}
	secretsFileMu.Lock()
	defer secretsFileMu.Unlock()
	if SecretsFileUnreadable() {
		return fmt.Errorf("secrets.yml is unreadable; refusing to replace it")
	}

	root, err := readSecretsFile()
	if err != nil {
		return err
	}
	for _, item := range stored {
		var decoded interface{}
		if err := item.value.Decode(&decoded); err != nil {
			return fmt.Errorf("decode secret %s: %w", item.key, err)
		}
		if err := setSecretValue(root, strings.Split(item.key, "."), decoded); err != nil {
			return fmt.Errorf("store secret %s: %w", item.key, err)
		}
	}
	data, err := yaml.Marshal(root)
	if err != nil {
		return fmt.Errorf("encode secrets config: %w", err)
	}
	path := secretsConfigPath()
	dir := filepath.Dir(path)
	if err := secureConfigDirectory(dir); err != nil {
		return fmt.Errorf("secure secrets directory: %w", err)
	}
	if err := writeConfigAtomic(filepath.Join(dir, "secrets.yml"), data, 0o600); err != nil {
		return fmt.Errorf("write secrets file: %w", err)
	}
	return nil
}

func isSecretConfigKey(key, value string) bool {
	key = canonicalCredentialKey(key)
	switch key {
	case "server.token", "security.encryption_key", "security.encryption_key_version",
		"notify.email.smtp_password", "cache.password", "builds.egress_proxy_token", "db.password", "db.token",
		"page.contact.captcha_secret_key", "data.cve.api_key", "backup.encryption.password",
		"agents.signing_key":
		return true
	}
	if key == "ssl.letsencrypt.dns_credentials" || strings.HasPrefix(key, "ssl.letsencrypt.dns_credentials.") ||
		isPathOrChild(key, "metrics.prometheus.token") || isPathOrChild(key, "metrics.grafana.token") ||
		isPathOrChild(key, "metrics.loki.token") || key == "metrics.loki.username" || key == "metrics.loki.password" ||
		strings.HasPrefix(key, "auth.ldap.providers.") && strings.HasSuffix(key, ".bind_password") ||
		strings.HasPrefix(key, "auth.oidc.providers.") && strings.HasSuffix(key, ".client_secret") ||
		(strings.HasPrefix(key, "auth.saml.providers.") && (strings.HasSuffix(key, ".sp_private_key_pem") || strings.HasSuffix(key, ".sp_private_key_pem_next"))) ||
		isContactWebhookSecretKey(key, value) {
		return true
	}
	if key == "db.url" || key == "cache.url" {
		if nativeConnectionStringHasCredential(value) {
			return true
		}
		parsed, err := url.Parse(value)
		if err != nil {
			return false
		}
		if parsed.User != nil {
			if password, hasPassword := parsed.User.Password(); hasPassword && password != "" {
				return true
			}
		}
		for name, values := range parsed.Query() {
			if strings.EqualFold(name, "password") || strings.EqualFold(name, "pwd") || strings.EqualFold(name, "token") || strings.EqualFold(name, "authToken") {
				for _, queryValue := range values {
					if queryValue != "" {
						return true
					}
				}
			}
		}
	}
	return false
}

func canonicalCredentialKey(key string) string {
	switch key {
	case "server.auth.email_verify_ttl", "auth.email_verify_ttl":
		return "user.registration.email_verify_ttl"
	case "server.auth.password_reset_ttl", "auth.password_reset_ttl":
		return "user.password_reset_ttl"
	case "server.email.smtp.host", "server.notifications.email.smtp.host":
		return "notify.email.smtp_host"
	case "server.email.smtp.port", "server.notifications.email.smtp.port":
		return "notify.email.smtp_port"
	case "server.email.smtp.username", "server.notifications.email.smtp.username":
		return "notify.email.smtp_username"
	case "server.email.smtp.password", "server.notifications.email.smtp.password":
		return "notify.email.smtp_password"
	case "server.email.smtp.tls", "server.notifications.email.smtp.tls":
		return "notify.email.smtp_tls"
	case "server.email.from_name", "server.notifications.email.from_name":
		return "notify.email.from_name"
	case "server.email.from_email", "server.notifications.email.from_email":
		return "notify.email.from_email"
	}
	for _, mapping := range [][2]string{
		{"server.logs.", "log."},
		{"server.logging.", "log."},
		{"server.database.", "db."},
		{"server.rate_limit.", "limit."},
		{"server.limits.", "limit."},
		{"server.notifications.", "notify."},
		{"server.users.", "user."},
		{"server.orgs.", "org."},
		{"server.tokens.", "token."},
		{"server.trusted_proxies.", "proxy."},
		{"server.cache.", "cache."},
		{"server.security.", "security."},
		{"server.notifications.", "notify."},
		{"server.pages.", "page."},
		{"server.ssl.", "ssl."},
		{"server.metrics.", "metrics."},
		{"server.auth.", "auth."},
		{"server.contact.", "contact."},
		{"server.backup.", "backup."},
	} {
		if strings.HasPrefix(key, mapping[0]) {
			key = mapping[1] + strings.TrimPrefix(key, mapping[0])
			break
		}
	}
	if strings.HasPrefix(key, "server.security.csrf.") {
		key = "web.csrf." + strings.TrimPrefix(key, "server.security.csrf.")
	} else if strings.HasPrefix(key, "server.security.hsts.") {
		key = "web.hsts." + strings.TrimPrefix(key, "server.security.hsts.")
	} else if strings.HasPrefix(key, "server.security.nel.") {
		key = "web.headers.nel_" + strings.ReplaceAll(strings.TrimPrefix(key, "server.security.nel."), ".", "_")
	} else if strings.HasPrefix(key, "server.security.headers.clear_site_data.") {
		key = "web.headers.clear_site_data_" + strings.ReplaceAll(strings.TrimPrefix(key, "server.security.headers.clear_site_data."), ".", "_")
	} else if strings.HasPrefix(key, "server.ssl.dns01.provider") || key == "server.ssl.letsencrypt.provider" {
		key = "ssl.letsencrypt.dns_provider"
	}
	if key == "backup.encryption_password" {
		key = "backup.encryption.password"
	}
	if strings.HasPrefix(key, "metrics.auth.tokens.") {
		service := strings.TrimPrefix(key, "metrics.auth.tokens.")
		if service == "loki" {
			return "metrics.loki.token.pull"
		}
		return "metrics." + service + ".token"
	}
	if key == "metrics.loki.token" {
		return "metrics.loki.token.push"
	}
	parts := strings.Split(key, ".")
	if len(parts) >= 4 && parts[0] == "contact" && parts[2] == "webhooks" {
		transport := parts[3]
		if len(parts) == 4 && strings.HasSuffix(transport, "_secret") {
			transport = strings.TrimSuffix(transport, "_secret")
			return strings.Join(parts[:3], ".") + "_" + transport + "_secret"
		}
		canonical := strings.Join(parts[:3], ".") + "_" + transport
		if len(parts) == 5 && (parts[4] == "secret" || parts[4] == "_secret") {
			canonical += "_secret"
			return canonical
		}
		if len(parts) == 4 || len(parts) == 5 && parts[4] == "url" {
			return canonical
		}
	}
	return key
}

func isPathOrChild(key, prefix string) bool {
	return key == prefix || strings.HasPrefix(key, prefix+".")
}

func isContactWebhookSecretKey(key, value string) bool {
	parts := strings.Split(key, ".")
	if len(parts) < 3 || parts[0] != "contact" {
		return false
	}
	if strings.HasPrefix(parts[2], "webhooks_") {
		return true
	}
	if parts[2] != "webhooks" {
		return false
	}
	return len(parts) == 3 || strings.HasSuffix(key, ".url") || strings.HasSuffix(key, ".secret") ||
		strings.HasSuffix(key, "_secret") || strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "http://")
}

func nativeConnectionStringHasCredential(value string) bool {
	for _, field := range strings.FieldsFunc(value, func(r rune) bool { return r == ';' || r == ' ' || r == '\t' || r == '\n' }) {
		name, credential, ok := strings.Cut(field, "=")
		if ok && credential != "" {
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "password", "pwd", "token", "authtoken", "auth_token", "jwt":
				return true
			}
		}
	}
	return false
}

func walkConfigLeaves(node *yaml.Node, prefix string, visit func(string, *yaml.Node)) {
	if node == nil {
		return
	}
	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i].Value
			if prefix != "" {
				key = prefix + "." + key
			}
			walkConfigLeaves(node.Content[i+1], key, visit)
		}
	case yaml.SequenceNode:
		for i, value := range node.Content {
			walkConfigLeaves(value, prefix+"."+strconv.Itoa(i), visit)
		}
	default:
		visit(prefix, node)
	}
}

func readConfigRoot(path string) (*yaml.Node, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return newMappingNode(), nil
		}
		return nil, fmt.Errorf("read config area %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse config area %s: %w", path, err)
	}
	root, err := rootMapping(&doc)
	if err != nil || root == nil {
		if err != nil {
			return nil, fmt.Errorf("parse config area %s: %w", path, err)
		}
		return newMappingNode(), nil
	}
	return cloneYAMLNode(root), nil
}

func nodeAtPath(root *yaml.Node, parts []string) *yaml.Node {
	current := root
	for _, part := range parts {
		if current == nil {
			return nil
		}
		if current.Kind == yaml.SequenceNode {
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(current.Content) {
				return nil
			}
			current = current.Content[index]
			continue
		}
		current, _ = mappingValue(current, part)
	}
	return current
}

func setNodePath(root *yaml.Node, parts []string, value *yaml.Node) error {
	if len(parts) == 0 {
		return fmt.Errorf("empty config key")
	}
	current := root
	for i, part := range parts {
		last := i == len(parts)-1
		if current.Kind == yaml.SequenceNode {
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index > 10000 {
				return fmt.Errorf("invalid sequence index %q", part)
			}
			for len(current.Content) <= index {
				current.Content = append(current.Content, newMappingNode())
			}
			if last {
				current.Content[index] = value
				return nil
			}
			current = current.Content[index]
			continue
		}
		if current.Kind != yaml.MappingNode {
			return fmt.Errorf("config key crosses a non-mapping node")
		}
		child, exists := mappingValue(current, part)
		if last {
			if exists {
				for j := 0; j+1 < len(current.Content); j += 2 {
					if current.Content[j].Value == part {
						current.Content[j+1] = value
						return nil
					}
				}
			}
			appendMapping(current, scalarNode(part), value)
			return nil
		}
		if !exists {
			if _, err := strconv.Atoi(parts[i+1]); err == nil {
				child = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			} else {
				child = newMappingNode()
			}
			appendMapping(current, scalarNode(part), child)
		}
		current = child
	}
	return nil
}

func setSecretValue(root map[string]interface{}, parts []string, value interface{}) error {
	_, err := setSecretPath(root, parts, value)
	return err
}

func setSecretPath(current interface{}, parts []string, value interface{}) (interface{}, error) {
	if len(parts) == 0 {
		return value, nil
	}
	switch typed := current.(type) {
	case map[string]interface{}:
		part := parts[0]
		if len(parts) == 1 {
			typed[part] = value
			return typed, nil
		}
		child := typed[part]
		if child == nil {
			if _, err := strconv.Atoi(parts[1]); err == nil {
				child = []interface{}{}
			} else {
				child = make(map[string]interface{})
			}
		}
		updated, err := setSecretPath(child, parts[1:], value)
		if err != nil {
			return nil, err
		}
		typed[part] = updated
		return typed, nil
	case []interface{}:
		index, err := strconv.Atoi(parts[0])
		if err != nil || index < 0 || index > 10000 {
			return nil, fmt.Errorf("invalid sequence index %q", parts[0])
		}
		for len(typed) <= index {
			typed = append(typed, map[string]interface{}{})
		}
		updated, err := setSecretPath(typed[index], parts[1:], value)
		if err != nil {
			return nil, err
		}
		typed[index] = updated
		return typed, nil
	default:
		return nil, fmt.Errorf("secret path crosses non-container")
	}
}

func cloneYAMLNode(node *yaml.Node) *yaml.Node {
	if node == nil {
		return nil
	}
	copy := *node
	copy.Content = make([]*yaml.Node, len(node.Content))
	for i, child := range node.Content {
		copy.Content[i] = cloneYAMLNode(child)
	}
	return &copy
}

func sourceForConfigKey(sources map[string]string, key string) string {
	if source := sources[key]; source != "" {
		return source
	}
	for sourceKey, source := range sources {
		if strings.HasPrefix(key, sourceKey+".") || strings.HasPrefix(sourceKey, key+".") {
			return source
		}
	}
	return ""
}
