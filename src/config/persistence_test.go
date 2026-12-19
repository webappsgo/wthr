package config

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestCanonicalConfigOwnerUsesCurrentDropinSource(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	serverPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(serverPath, []byte("server:\n  port: 8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeLayerFile(t, filepath.Join(configDir, DropinDirName, "20-operator.yml"), "web:\n  cors: fqdn\n", 0o600)
	_, report, err := loadLayers(serverPath, false)
	if err != nil {
		t.Fatal(err)
	}
	setLayerReport(report)
	if got := CanonicalConfigOwner("server.port"); got != "server.yml" {
		t.Errorf("server.port owner = %q, want server.yml", got)
	}
	if got := CanonicalConfigOwner("web.cors"); got != "server.d/20-operator.yml" {
		t.Errorf("web.cors owner = %q, want current supplying drop-in", got)
	}
	if got := CanonicalConfigOwner("server.token"); got != "secrets.yml" {
		t.Errorf("server.token owner = %q, want secrets.yml", got)
	}
	for _, key := range []string{
		"security.encryption_key", "db.password", "db.token", "cache.password",
		"builds.egress_proxy_token", "notify.email.smtp_password", "backup.encryption.password",
		"metrics.loki.token.push", "auth.oidc.providers.0.client_secret",
	} {
		if got := CanonicalConfigOwner(key); got != "secrets.yml" {
			t.Errorf("%s owner = %q, want secrets.yml", key, got)
		}
	}
}

func TestIsNodeLocalConfigKeyClusterIdentity(t *testing.T) {
	tests := []struct {
		key  string
		want bool
	}{
		{key: "server.cluster.node_id", want: true},
		{key: "server.cluster.display_name", want: true},
		{key: "server.cluster.public_url", want: true},
		{key: "server.cluster.prune_after", want: false},
		{key: "cluster.node_id", want: true},
		{key: "cluster.display_name", want: true},
		{key: "cluster.public_url", want: true},
		{key: "cluster.prune_after", want: false},
		{key: "cluster.enabled", want: false},
		{key: "cluster.project_setting", want: false},
		{key: "server.cluster.project_setting", want: false},
	}
	for _, test := range tests {
		t.Run(test.key, func(t *testing.T) {
			if got := IsNodeLocalConfigKey(test.key); got != test.want {
				t.Errorf("IsNodeLocalConfigKey(%q) = %t, want %t", test.key, got, test.want)
			}
		})
	}
}

func TestValidateSettingKeyRejectsDerivedClusterStatus(t *testing.T) {
	for _, key := range []string{"cluster.enabled", "server.cluster.enabled"} {
		t.Run(key, func(t *testing.T) {
			if err := validateSettingKey(key); err == nil {
				t.Fatalf("validateSettingKey(%q) accepted a derived status", key)
			}
		})
	}
}

func TestFlattenSettingNodesOmitsDerivedClusterStatus(t *testing.T) {
	var document yaml.Node
	if err := yaml.Unmarshal([]byte("cluster:\n  enabled: true\n  id: legacy-id\n  node_id: local\n"), &document); err != nil {
		t.Fatal(err)
	}
	root, err := rootMapping(&document)
	if err != nil {
		t.Fatal(err)
	}
	values := make(map[string]any)
	flattenSettingNodes(root, "", values)
	if _, exists := values["cluster.enabled"]; exists {
		t.Fatal("derived cluster.enabled was exposed as a configuration setting")
	}
	if _, exists := values["cluster.id"]; exists {
		t.Fatal("legacy cluster.id was exposed as a configuration setting")
	}
	if got := values["cluster.node_id"]; got != "local" {
		t.Fatalf("cluster.node_id = %#v, want local", got)
	}
}

func TestCanonicalCredentialClassification(t *testing.T) {
	databaseURL := (&url.URL{Scheme: "postgresql", User: url.UserPassword("user", "secret"), Host: "db.example.test", Path: "/app"}).String()
	tests := []struct {
		key, value string
		want       bool
	}{
		{key: "security.encryption_key", want: true},
		{key: "security.encryption_key_version", want: true},
		{key: "builds.egress_proxy_token", want: true},
		{key: "notify.email.smtp_password", want: true},
		{key: "auth.ldap.providers.0.bind_password", want: true},
		{key: "auth.saml.providers.2.sp_private_key_pem_next", want: true},
		{key: "contact.admin.webhooks_email", value: "https://hooks.example.test/secret", want: true},
		{key: "contact.admin.webhooks.email.url", value: "https://hooks.example.test/secret", want: true},
		{key: "metrics.loki.username", value: "operator", want: true},
		{key: "metrics.loki.token.pull", value: "pull-secret", want: true},
		{key: "db.url", value: databaseURL, want: true},
		{key: "db.url", value: "host=db.example.test user=app password=secret", want: true},
		{key: "cache.url", value: "valkey://cache.example.test:6379/0", want: false},
		{key: "user.tokens.default_expiry", want: false},
	}
	for _, test := range tests {
		if got := isSecretConfigKey(test.key, test.value); got != test.want {
			t.Errorf("isSecretConfigKey(%q, %q) = %t, want %t", test.key, test.value, got, test.want)
		}
	}
}

func TestMigrateCanonicalCredentialsIntoSecretsFile(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	configPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(configPath, []byte("db:\n  password: db-secret\nnotify:\n  email:\n    smtp_password: smtp-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateServerFileSecrets(configPath); err != nil {
		t.Fatalf("migrateServerFileSecrets(): %v", err)
	}
	secrets, err := readSecretsFile()
	if err != nil {
		t.Fatal(err)
	}
	if got := secrets["db"].(map[string]interface{})["password"]; got != "db-secret" {
		t.Errorf("db.password = %v, want migrated credential", got)
	}
	if got := secrets["notify"].(map[string]interface{})["email"].(map[string]interface{})["smtp_password"]; got != "smtp-secret" {
		t.Errorf("notify.email.smtp_password = %v, want migrated credential", got)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "db-secret") || strings.Contains(string(data), "smtp-secret") {
		t.Fatalf("source config retains credentials: %s", data)
	}
}

func TestSaveConfigWritesChangedKeyToSupplyingFile(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	serverPath := filepath.Join(configDir, "server.yml")
	serverData := []byte("# operator comment\nserver:\n  address: '[::]'\n  port: 8080\n")
	if err := os.WriteFile(serverPath, serverData, 0o600); err != nil {
		t.Fatal(err)
	}
	dropinPath := filepath.Join(configDir, DropinDirName, "30-custom.yml")
	writeLayerFile(t, dropinPath, "weather:\n  forecast_days: 5\n", 0o600)

	cfg := DefaultAppConfig()
	cfg.Server.Port = 8090
	cfg.Weather.ForecastDays = 7
	if err := SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig(): %v", err)
	}
	gotServer, err := os.ReadFile(serverPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotServer), "# operator comment") || !strings.Contains(string(gotServer), "port: 8090") {
		t.Fatalf("server.yml did not preserve comment and update its key:\n%s", gotServer)
	}
	gotDropin, err := os.ReadFile(dropinPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotDropin), "forecast_days: 7") {
		t.Fatalf("supplying drop-in was not updated in place:\n%s", gotDropin)
	}
	entries, err := os.ReadDir(DropinDir(serverPath))
	if err != nil || len(entries) != 1 || entries[0].Name() != "30-custom.yml" {
		t.Fatalf("save created or moved drop-ins: entries=%v err=%v", entries, err)
	}
}

func TestSaveConfigPreservesRobotsPathPlaceholders(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	serverPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(serverPath, []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultAppConfig()
	cfg.Web.Robots.Deny = []string{"/server/{admin_path}", "/private"}
	if err := SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig(): %v", err)
	}
	loaded, err := LoadConfigStrict()
	if err != nil {
		t.Fatalf("LoadConfigStrict(): %v", err)
	}
	if len(loaded.Web.Robots.Deny) != 2 || loaded.Web.Robots.Deny[0] != "/server/{admin_path}" || loaded.Web.Robots.Deny[1] != "/private" {
		t.Fatalf("robots deny = %q, want both literal paths", loaded.Web.Robots.Deny)
	}
}

func TestMergeSecretsIntoConfigMergesProviderFieldsByIndex(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	secretData := []byte("server:\n  token: operator-secret\n  auth:\n    oidc:\n      providers:\n        - client_secret: oidc-secret\n")
	if err := os.WriteFile(filepath.Join(configDir, "secrets.yml"), secretData, 0o600); err != nil {
		t.Fatal(err)
	}
	var merged yaml.Node
	if err := yaml.Unmarshal([]byte("server:\n  auth:\n    oidc:\n      providers:\n        - name: login\n          client_id: public-id\n          client_secret: ''\n"), &merged); err != nil {
		t.Fatal(err)
	}
	root, err := rootMapping(&merged)
	if err != nil {
		t.Fatal(err)
	}
	if err := mergeSecretsIntoConfig(root); err != nil {
		t.Fatal(err)
	}
	var got map[string]interface{}
	if err := root.Decode(&got); err != nil {
		t.Fatal(err)
	}
	server := got["server"].(map[string]interface{})
	provider := server["auth"].(map[string]interface{})["oidc"].(map[string]interface{})["providers"].([]interface{})[0].(map[string]interface{})
	if provider["name"] != "login" || provider["client_id"] != "public-id" || provider["client_secret"] != "oidc-secret" {
		t.Fatalf("provider after secret merge = %#v", provider)
	}
	if server["token"] != "operator-secret" {
		t.Fatal("operator token was not restored from secrets.yml")
	}
}

func TestMigrateDropinSecretsPreservesWinnerAndRemovesSourceValues(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	areaDir := filepath.Join(configDir, DropinDirName)
	if err := os.Mkdir(areaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "secrets.yml"), []byte("server:\n  token: existing-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"10-early.yml": "server:\n  token: early-token\n  notifications:\n    email:\n      smtp:\n        password: smtp-secret\n",
		"20-late.yml":  "server:\n  token: late-token\n  logs:\n    level: info\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(areaDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrateDropinSecrets(filepath.Join(configDir, "server.yml")); err != nil {
		t.Fatalf("migrateDropinSecrets() error = %v", err)
	}
	secrets, err := readSecretsFile()
	if err != nil {
		t.Fatal(err)
	}
	if got := secrets["server"].(map[string]interface{})["token"]; got != "existing-secret" {
		t.Fatalf("secrets token = %v, want existing winner", got)
	}
	if got := secrets["notify"].(map[string]interface{})["email"].(map[string]interface{})["smtp_password"]; got != "smtp-secret" {
		t.Fatalf("smtp password = %v, want migrated value", got)
	}
	for _, name := range []string{"10-early.yml", "20-late.yml"} {
		data, err := os.ReadFile(filepath.Join(areaDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "token:") || strings.Contains(string(data), "password:") {
			t.Fatalf("%s still contains a credential: %s", name, data)
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(areaDir, "10-early.yml"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("migrated drop-in mode = %04o; want 0600", info.Mode().Perm())
		}
	}
}

func TestMigrateConfigAreasRedactsCredentialsFromBackup(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	configPath := filepath.Join(configDir, "server.yml")
	original := []byte("server:\n  port: 8080\n  token: plaintext-token\n  branding:\n    title: Weather\n")
	if err := os.WriteFile(configPath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateConfigAreas(configPath); err != nil {
		t.Fatalf("migrateConfigAreas() error = %v", err)
	}
	backup, err := os.ReadFile(configPath + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(backup), "plaintext-token") || strings.Contains(string(backup), "token:") {
		t.Fatalf("redacted backup contains a credential path/value: %s", backup)
	}
	if !strings.Contains(string(backup), "port: 8080") {
		t.Fatalf("backup lost nonsecret recovery data: %s", backup)
	}
	serverData, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(serverData), "plaintext-token") || strings.Contains(string(serverData), "token:") {
		t.Fatalf("server.yml retained credential path/value: %s", serverData)
	}
}
