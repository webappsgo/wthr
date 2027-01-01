package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var nodeConfigPrefixes = []string{
	"server.port", "server.address", "server.fqdn", "server.mode", "server.api_version", "server.baseurl", "server.spec_version",
	"server.pid", "server.daemonize", "server.public_origin", "debug", "db", "ssl", "proxy",
	"cluster.node_id", "cluster.display_name", "cluster.public_url",
	"server.cluster.node_id", "server.cluster.display_name", "server.cluster.public_url",
}

const canonicalServerConfigHeader = "# Base configuration. Files in server.d/ override it, credentials are in secrets.yml; see docs/configuration.md.\n\n"

// IsNodeLocalConfigKey reports whether a setting belongs to this node rather
// than to the cluster-wide configuration database.
func IsNodeLocalConfigKey(key string) bool {
	if key == "cache.dir" {
		return true
	}
	for _, prefix := range nodeConfigPrefixes {
		if key == prefix || strings.HasPrefix(key, prefix+".") {
			return true
		}
	}
	return false
}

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

func secureConfigDirectory(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	return nil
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
	if key == "ssl.letsencrypt.dns.credentials" || strings.HasPrefix(key, "ssl.letsencrypt.dns.credentials.") ||
		isPathOrChild(key, "metrics.prometheus.token") || isPathOrChild(key, "metrics.grafana.token") ||
		isPathOrChild(key, "metrics.loki.token") || key == "metrics.loki.username" || key == "metrics.loki.password" ||
		strings.HasPrefix(key, "auth.ldap.providers.") && strings.HasSuffix(key, ".bind_password") ||
		strings.HasPrefix(key, "auth.oidc.providers.") && strings.HasSuffix(key, ".client_secret") ||
		(strings.HasPrefix(key, "auth.saml.providers.") && (strings.HasSuffix(key, ".sp_private_key_pem") || strings.HasSuffix(key, ".sp_private_key_pem_next"))) ||
		isContactWebhookSecretKey(key, value) {
		return true
	}
	if key == "db.url" || key == "db.cache.url" {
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
	key = strings.TrimPrefix(key, "server.ssl.")
	key = strings.TrimPrefix(key, "server.security.")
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
