package config

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

var secretsFileMu sync.Mutex
var secretFileStateMu sync.Mutex
var secretFileStates = make(map[string]*secretFileState)
var secretAuditMu sync.Mutex
var secretAuditHook func(string)
var pendingSecretAuditKeys []string

type secretFileState struct {
	lastGood []byte
	line     int
	bad      bool
	logged   bool
}

// SecretsFileUnreadable reports whether the current secrets.yml could not be
// parsed or read. Reads continue from the last valid snapshot when available.
func SecretsFileUnreadable() bool {
	path := secretsFilePath()
	secretFileStateMu.Lock()
	defer secretFileStateMu.Unlock()
	return secretFileStates[path] != nil && secretFileStates[path].bad
}

// SetSecretGeneratedAuditHook installs the application audit sink and flushes
// names generated before the logger was ready. Secret values never leave here.
func SetSecretGeneratedAuditHook(hook func(string)) {
	secretAuditMu.Lock()
	secretAuditHook = hook
	pending := append([]string(nil), pendingSecretAuditKeys...)
	pendingSecretAuditKeys = nil
	secretAuditMu.Unlock()
	if hook != nil {
		for _, key := range pending {
			hook(key)
		}
	}
}

func recordSecretGenerated(key string) {
	secretAuditMu.Lock()
	hook := secretAuditHook
	if hook == nil {
		pendingSecretAuditKeys = append(pendingSecretAuditKeys, key)
	}
	secretAuditMu.Unlock()
	if hook != nil {
		hook(key)
	}
}

// ReadSecret returns a dotted secret value from secrets.yml without exposing
// the file contents through the general configuration API.
func ReadSecret(key string) (string, error) {
	value, exists, err := ReadSecretValue(key)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", nil
	}
	text, _ := value.(string)
	return text, nil
}

// ReadBackupEncryptionPassword migrates the legacy backup secret path atomically.
func ReadBackupEncryptionPassword() (string, error) {
	const canonicalKey = "backup.encryption.password"
	const legacyKey = "server.backup.encryption_password"
	secretsFileMu.Lock()
	defer secretsFileMu.Unlock()
	values, err := readSecretsFile()
	if err != nil {
		return "", err
	}
	if SecretsFileUnreadable() {
		return "", fmt.Errorf("secrets.yml is unreadable")
	}
	readString := func(key string) string {
		var current interface{} = values
		for _, part := range strings.Split(key, ".") {
			mapping, ok := current.(map[string]interface{})
			if !ok {
				return ""
			}
			current = mapping[part]
		}
		text, _ := current.(string)
		return text
	}
	canonical := readString(canonicalKey)
	legacy := readString(legacyKey)
	if canonical != "" {
		if legacy != "" {
			if SecretsFileUnreadable() {
				return "", fmt.Errorf("secrets.yml is unreadable; refusing to migrate it")
			}
			path := secretsFilePath()
			root, err := readConfigRoot(path)
			if err != nil {
				return "", err
			}
			deleteNodePath(root, strings.Split(legacyKey, "."))
			if err := writeSecretsNode(path, root); err != nil {
				return "", err
			}
		}
		return canonical, nil
	}
	if legacy == "" {
		return "", nil
	}
	if SecretsFileUnreadable() {
		return "", fmt.Errorf("secrets.yml is unreadable; refusing to migrate it")
	}
	path := secretsFilePath()
	root, err := readConfigRoot(path)
	if err != nil {
		return "", err
	}
	value := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: legacy}
	if err := setNodePath(root, strings.Split(canonicalKey, "."), value); err != nil {
		return "", err
	}
	deleteNodePath(root, strings.Split(legacyKey, "."))
	if err := writeSecretsNode(path, root); err != nil {
		return "", err
	}
	return legacy, nil
}

// WriteBackupEncryptionPassword stores the scheduled backup password canonically.
func WriteBackupEncryptionPassword(value string) error {
	if value == "" {
		return fmt.Errorf("secret value is required")
	}
	if _, err := ReadBackupEncryptionPassword(); err != nil {
		return err
	}
	return WriteSecret("backup.encryption.password", value)
}

// DeleteBackupEncryptionPassword removes both canonical and legacy backup paths atomically.
func DeleteBackupEncryptionPassword() error {
	secretsFileMu.Lock()
	defer secretsFileMu.Unlock()
	if SecretsFileUnreadable() {
		return fmt.Errorf("secrets.yml is unreadable; refusing to replace it")
	}
	path := secretsFilePath()
	root, err := readConfigRoot(path)
	if err != nil {
		return err
	}
	deleteNodePath(root, strings.Split("backup.encryption.password", "."))
	deleteNodePath(root, strings.Split("server.backup.encryption_password", "."))
	return writeSecretsNode(path, root)
}

// ReadSecretValue reads any scalar, mapping, or sequence stored at a dotted
// secret path and reports whether the path exists.
func ReadSecretValue(key string) (any, bool, error) {
	key = canonicalCredentialKey(key)
	secretsFileMu.Lock()
	defer secretsFileMu.Unlock()
	values, err := readSecretsFile()
	if err != nil {
		return nil, false, err
	}
	var current any = values
	for _, part := range strings.Split(key, ".") {
		switch typed := current.(type) {
		case map[string]interface{}:
			var exists bool
			current, exists = typed[part]
			if !exists {
				return nil, false, nil
			}
		case []interface{}:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(typed) {
				return nil, false, nil
			}
			current = typed[index]
		default:
			return nil, false, nil
		}
	}
	return current, current != nil, nil
}

// SecretValuesForRedaction returns scalar values from secrets.yml only for
// outbound log redaction. Callers must not display, persist, or log the result.
func SecretValuesForRedaction() ([]string, error) {
	secretsFileMu.Lock()
	defer secretsFileMu.Unlock()
	values, err := readSecretsFile()
	if err != nil {
		return nil, err
	}
	result := make([]string, 0)
	var visit func(any)
	visit = func(value any) {
		switch typed := value.(type) {
		case string:
			if typed != "" {
				result = append(result, typed)
			}
		case map[string]interface{}:
			for _, child := range typed {
				visit(child)
			}
		case []interface{}:
			for _, child := range typed {
				visit(child)
			}
		}
	}
	visit(values)
	return result, nil
}

// WriteSecret atomically stores a dotted secret value in secrets.yml with
// owner-only permissions.
func WriteSecret(key, value string) error {
	if value == "" {
		return fmt.Errorf("secret value is required")
	}
	return WriteSecretValue(key, value)
}

// WriteSecretValues atomically stores multiple dotted secret values in
// secrets.yml. Existing YAML comments and owner-only permissions are retained.
func WriteSecretValues(values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	secretsFileMu.Lock()
	defer secretsFileMu.Unlock()
	if SecretsFileUnreadable() {
		return fmt.Errorf("secrets.yml is unreadable; refusing to replace it")
	}
	path := secretsFilePath()
	root, err := readConfigRoot(path)
	if err != nil {
		return err
	}
	for key, value := range values {
		key = canonicalCredentialKey(key)
		if !validSecretPath(key) || value == "" {
			return fmt.Errorf("invalid secret value")
		}
		if err := setNodePath(root, strings.Split(key, "."), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}); err != nil {
			return err
		}
	}
	return writeSecretsNode(path, root)
}

// StageEncryptionKeyRotation writes the next AES key and version to the
// fsynced secrets.yml.new file while retaining the current secrets.yml.
func StageEncryptionKeyRotation(key string, version int) error {
	if key == "" || version < 1 {
		return fmt.Errorf("invalid staged encryption key")
	}
	secretsFileMu.Lock()
	defer secretsFileMu.Unlock()
	if SecretsFileUnreadable() {
		return fmt.Errorf("secrets.yml is unreadable; refusing to stage rotation")
	}
	path := secretsFilePath()
	root, err := readConfigRoot(path)
	if err != nil {
		return err
	}
	if err := setConfigScalar(root, "security.encryption_key", key); err != nil {
		return err
	}
	if err := setConfigScalar(root, "security.encryption_key_version", version); err != nil {
		return err
	}
	return writeSecretsNode(path+".new", root)
}

// ReadStagedEncryptionKeyRotation reads the staged AES key and version.
func ReadStagedEncryptionKeyRotation() (string, int, error) {
	secretsFileMu.Lock()
	defer secretsFileMu.Unlock()
	path := secretsFilePath() + ".new"
	if _, err := os.Stat(path); err != nil {
		return "", 0, err
	}
	root, err := readConfigRoot(path)
	if err != nil {
		return "", 0, err
	}
	key, err := configScalar(root, "security.encryption_key")
	if err != nil {
		return "", 0, err
	}
	versionText, err := configScalar(root, "security.encryption_key_version")
	if err != nil {
		return "", 0, err
	}
	version, err := strconv.Atoi(versionText)
	if err != nil {
		return "", 0, err
	}
	return key, version, nil
}

// PromoteStagedEncryptionKeyRotation atomically installs secrets.yml.new.
func PromoteStagedEncryptionKeyRotation() error {
	secretsFileMu.Lock()
	defer secretsFileMu.Unlock()
	path := secretsFilePath()
	if err := os.Rename(path+".new", path); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = directory.Close() }()
	if err := directory.Sync(); err != nil && runtime.GOOS != "windows" {
		return err
	}
	return nil
}

func setConfigScalar(root *yaml.Node, key string, value any) error {
	data, err := yaml.Marshal(value)
	if err != nil {
		return err
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return err
	}
	node, err := rootValue(&document)
	if err != nil {
		return err
	}
	return setNodePath(root, strings.Split(key, "."), node)
}

func configScalar(root *yaml.Node, key string) (string, error) {
	node := nodeAtPath(root, strings.Split(key, "."))
	if node == nil {
		return "", os.ErrNotExist
	}
	return node.Value, nil
}

// EnsureContactWebhookSecrets creates one 32-byte HMAC key for every
// configured contact webhook that does not already have a saved key.
func EnsureContactWebhookSecrets(cfg *AppConfig) error {
	if cfg == nil {
		return nil
	}
	roles := map[string]ContactRoleConfig{
		"admin":    cfg.Server.Contact.Admin,
		"security": cfg.Server.Contact.Security,
		"abuse":    cfg.Server.Contact.Abuse,
		"general":  cfg.Server.Contact.General,
	}
	for role, contact := range roles {
		for transport, endpoint := range contact.Webhooks {
			if strings.TrimSpace(endpoint) == "" {
				continue
			}
			key := fmt.Sprintf("contact.%s.webhooks_%s_secret", role, transport)
			secret, err := ReadSecret(key)
			if err != nil {
				return fmt.Errorf("read contact webhook secret: %w", err)
			}
			if secret != "" {
				continue
			}
			value := make([]byte, 32)
			if _, err := rand.Read(value); err != nil {
				return fmt.Errorf("generate contact webhook secret: %w", err)
			}
			if err := WriteSecret(key, base64.RawURLEncoding.EncodeToString(value)); err != nil {
				return fmt.Errorf("persist contact webhook secret: %w", err)
			}
			recordSecretGenerated(key)
		}
	}
	return nil
}

// EnsureMetricsTokens stores one distinct mtr_ bearer token per metrics service.
func EnsureMetricsTokens(cfg *AppConfig) error {
	if cfg == nil {
		return nil
	}
	if cfg.Server.Metrics.Auth.Tokens == nil {
		cfg.Server.Metrics.Auth.Tokens = make(map[string]string)
	}
	for _, service := range []string{"prometheus", "grafana", "loki"} {
		key := "server.metrics.auth.tokens." + service
		value, exists, err := ReadSecretValue(key)
		if err != nil {
			return fmt.Errorf("read metrics token: %w", err)
		}
		token, _ := value.(string)
		persist := !exists || token == ""
		if token == "" {
			token = cfg.Server.Metrics.Auth.Tokens[service]
		}
		if !validMetricsToken(token) {
			token, err = newMetricsToken()
			if err != nil {
				return fmt.Errorf("generate metrics token: %w", err)
			}
			recordSecretGenerated(key)
			persist = true
		}
		if persist {
			if err := WriteSecret(key, token); err != nil {
				return fmt.Errorf("persist metrics token: %w", err)
			}
		}
		cfg.Server.Metrics.Auth.Tokens[service] = token
	}
	return nil
}

func validMetricsToken(token string) bool {
	if !strings.HasPrefix(token, "mtr_") || len(token) != 36 {
		return false
	}
	for _, char := range token[4:] {
		if !strings.ContainsRune("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz", char) {
			return false
		}
	}
	return true
}

func newMetricsToken() (string, error) {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	base := big.NewInt(int64(len(alphabet)))
	token := make([]byte, 32)
	for index := range token {
		value, err := rand.Int(rand.Reader, base)
		if err != nil {
			return "", err
		}
		token[index] = alphabet[value.Int64()]
	}
	return "mtr_" + string(token), nil
}

// WriteSecretValue stores any YAML value at a dotted secret path atomically.
func WriteSecretValue(key string, value any) error {
	if strings.TrimSpace(key) == "" || value == nil {
		return fmt.Errorf("secret key and value are required")
	}
	key = canonicalCredentialKey(key)
	encoded, err := yaml.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode secret value: %w", err)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(encoded, &document); err != nil {
		return fmt.Errorf("parse secret value: %w", err)
	}
	valueNode, err := rootValue(&document)
	if err != nil {
		return fmt.Errorf("parse secret value: %w", err)
	}
	return persistSecretConfigValues([]secretConfigValue{{key: key, value: valueNode}})
}

// ReadClusterSharedSecrets returns only generated credentials that AI.md
// explicitly shares during the authenticated cluster join handshake.
func ReadClusterSharedSecrets() (map[string]any, error) {
	secretsFileMu.Lock()
	defer secretsFileMu.Unlock()
	values, err := readSecretsFile()
	if err != nil {
		return nil, err
	}
	shared := make(map[string]any)
	flattenClusterSecrets(values, "", shared)
	return shared, nil
}

// WriteClusterSharedSecrets replaces only keys supplied by the authenticated
// join payload and preserves every unrelated local secret.
func WriteClusterSharedSecrets(values map[string]any) error {
	secretsFileMu.Lock()
	defer secretsFileMu.Unlock()
	if SecretsFileUnreadable() {
		return fmt.Errorf("secrets.yml is unreadable; refusing to replace it")
	}
	path := secretsFilePath()
	root, err := readConfigRoot(path)
	if err != nil {
		return err
	}
	for key, value := range values {
		if !isClusterSharedSecretKey(key) {
			return fmt.Errorf("invalid shared secret key")
		}
		if value == nil {
			deleteNodePath(root, strings.Split(key, "."))
			continue
		}
		encoded, err := yaml.Marshal(value)
		if err != nil {
			return err
		}
		var document yaml.Node
		if err := yaml.Unmarshal(encoded, &document); err != nil {
			return err
		}
		valueNode, err := rootValue(&document)
		if err != nil {
			return err
		}
		if err := setNodePath(root, strings.Split(key, "."), valueNode); err != nil {
			return err
		}
	}
	return writeSecretsNode(path, root)
}

func writeSecretsNode(path string, root *yaml.Node) error {
	var document yaml.Node
	document.Kind = yaml.DocumentNode
	document.Content = []*yaml.Node{root}
	data, err := marshalYAMLNode(&document)
	if err != nil {
		return fmt.Errorf("encode secrets.yml: %w", err)
	}
	dir := filepath.Dir(path)
	if err := secureConfigDirectory(dir); err != nil {
		return err
	}
	return writeConfigAtomic(path, data, 0o600)
}

func validSecretPath(key string) bool {
	if strings.TrimSpace(key) != key || key == "" {
		return false
	}
	for _, part := range strings.Split(key, ".") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func flattenClusterSecrets(node map[string]interface{}, prefix string, values map[string]any) {
	for key, value := range node {
		path := key
		if prefix != "" {
			path = prefix + "." + key
		}
		if nested, ok := value.(map[string]interface{}); ok {
			flattenClusterSecrets(nested, path, values)
			continue
		}
		if isClusterSharedSecretKey(path) {
			values[path] = value
		}
	}
}

func isClusterSharedSecretKey(key string) bool {
	key = canonicalCredentialKey(key)
	return validSecretPath(key) && key != "security.encryption_key" && key != "security.encryption_key_rotation"
}

// DeleteSecret removes a dotted secret from secrets.yml using the same atomic,
// owner-only write guarantees as WriteSecret.
func DeleteSecret(key string) error {
	key = canonicalCredentialKey(key)
	secretsFileMu.Lock()
	defer secretsFileMu.Unlock()
	if SecretsFileUnreadable() {
		return fmt.Errorf("secrets.yml is unreadable; refusing to replace it")
	}
	if !validSecretPath(key) {
		return fmt.Errorf("secret key is required")
	}
	path := secretsFilePath()
	root, err := readConfigRoot(path)
	if err != nil {
		return err
	}
	deleteNodePath(root, strings.Split(key, "."))
	return writeSecretsNode(path, root)
}

// migrateContactWebhookSecretKeys moves historical nested webhook secrets to
// the canonical contact.{role}.webhooks_{transport}_secret paths.
func migrateContactWebhookSecretKeys() error {
	secretsFileMu.Lock()
	defer secretsFileMu.Unlock()
	if SecretsFileUnreadable() {
		return nil
	}
	path := secretsFilePath()
	root, err := readConfigRoot(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var moves []struct {
		oldKey, newKey string
		value          *yaml.Node
	}
	walkConfigLeaves(root, "", func(key string, value *yaml.Node) {
		legacyKey := strings.Replace(key, ".webhooks.", ".webhooks_", 1)
		canonical := canonicalCredentialKey(legacyKey)
		if canonical != key && strings.HasPrefix(canonical, "contact.") && strings.Contains(canonical, ".webhooks_") {
			moves = append(moves, struct {
				oldKey, newKey string
				value          *yaml.Node
			}{key, canonical, cloneYAMLNode(value)})
		}
	})
	if len(moves) == 0 {
		return nil
	}
	for _, move := range moves {
		deleteNodePath(root, strings.Split(move.oldKey, "."))
		if nodeAtPath(root, strings.Split(move.newKey, ".")) == nil {
			if err := setNodePath(root, strings.Split(move.newKey, "."), move.value); err != nil {
				return err
			}
		}
	}
	pruneEmptyMappings(root)
	return writeSecretsNode(path, root)
}

func readSecretsFile() (map[string]interface{}, error) {
	path := secretsFilePath()
	if runtime.GOOS != "windows" {
		warning, err := enforceConfigPrivateMode(path, 0o600, true)
		if warning != "" {
			log.Printf("WARNING: private configuration file %s", warning)
		}
		if err != nil {
			return secretsFileFallback(path, 0), err
		}
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		clearSecretFileState(path)
		return make(map[string]interface{}), nil
	}
	if err != nil {
		return secretsFileFallback(path, 0), nil
	}
	if !info.Mode().IsRegular() {
		return secretsFileFallback(path, 0), nil
	}
	if info.Mode().Perm() != 0600 {
		if err := os.Chmod(path, 0600); err != nil {
			return secretsFileFallback(path, 0), nil
		}
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		clearSecretFileState(path)
		return make(map[string]interface{}), nil
	}
	if err != nil {
		return secretsFileFallback(path, 0), nil
	}
	values := make(map[string]interface{})
	if err := yaml.Unmarshal(data, &values); err != nil {
		return secretsFileFallback(path, yamlErrorLine(err)), nil
	}
	secretFileStateMu.Lock()
	secretFileStates[path] = &secretFileState{lastGood: append([]byte(nil), data...)}
	secretFileStateMu.Unlock()
	return values, nil
}

func secretsFilePath() string {
	return filepath.Join(filepath.Dir(secretsConfigPath()), "secrets.yml")
}

func clearSecretFileState(path string) {
	secretFileStateMu.Lock()
	delete(secretFileStates, path)
	secretFileStateMu.Unlock()
}

func secretsFileFallback(path string, line int) map[string]interface{} {
	secretFileStateMu.Lock()
	state := secretFileStates[path]
	if state == nil {
		state = &secretFileState{}
		secretFileStates[path] = state
	}
	state.bad = true
	state.line = line
	shouldLog := !state.logged
	state.logged = true
	lastGood := append([]byte(nil), state.lastGood...)
	secretFileStateMu.Unlock()
	if shouldLog {
		log.Printf("ERROR: secrets file %s line %d is unreadable; retaining the last valid secrets", path, line)
	}
	values := make(map[string]interface{})
	if len(lastGood) != 0 {
		if err := yaml.Unmarshal(lastGood, &values); err != nil {
			return make(map[string]interface{})
		}
	}
	return values
}

func yamlErrorLine(err error) int {
	message := err.Error()
	index := strings.Index(message, "line ")
	if index < 0 {
		return 0
	}
	index += len("line ")
	end := index
	for end < len(message) && message[end] >= '0' && message[end] <= '9' {
		end++
	}
	line, _ := strconv.Atoi(message[index:end])
	return line
}

func secretsConfigPath() string {
	if configDir := strings.TrimSpace(os.Getenv("CONFIG_DIR")); configDir != "" {
		return filepath.Join(configDir, "server.yml")
	}
	if configPath := findConfigFile(); configPath != "" {
		return configPath
	}
	return getConfigPath()
}
