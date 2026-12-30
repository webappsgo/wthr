package cluster

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
)

func TestJoinHandlerRejectsInvalidRequests(t *testing.T) {
	previousVersion := joinClientVersion
	SetJoinClientVersion("1.0.0")
	t.Cleanup(func() { SetJoinClientVersion(previousVersion) })
	handler := JoinHandler(nil)
	tests := []struct {
		name       string
		method     string
		remoteAddr string
		body       string
		wantStatus int
		wantCode   string
	}{
		{name: "method", method: http.MethodGet, remoteAddr: "127.0.0.1:1234", wantStatus: http.StatusMethodNotAllowed},
		{name: "requires tls", method: http.MethodPost, remoteAddr: "192.0.2.1:1234", body: `{}`, wantStatus: http.StatusUpgradeRequired},
		{name: "malformed json", method: http.MethodPost, remoteAddr: "127.0.0.1:1234", body: `{`, wantStatus: http.StatusBadRequest},
		{name: "identity is not accepted", method: http.MethodPost, remoteAddr: "127.0.0.1:1234", body: `{"token":"bad","node_id":"node-1"}`, wantStatus: http.StatusBadRequest},
		{name: "invalid token", method: http.MethodPost, remoteAddr: "127.0.0.1:1234", body: `{"token":"bad","version":"1.0.0","hostname":"node.example.test"}`, wantStatus: http.StatusUnauthorized},
		{name: "version mismatch", method: http.MethodPost, remoteAddr: "127.0.0.1:1234", body: `{"token":"bad","version":"2.0.0","hostname":"node.example.test"}`, wantStatus: http.StatusConflict, wantCode: "VERSION_MISMATCH"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(test.method, "/cluster/join", strings.NewReader(test.body))
			req.RemoteAddr = test.remoteAddr
			response := httptest.NewRecorder()
			handler(response, req)
			if response.Code != test.wantStatus {
				t.Fatalf("JoinHandler status = %d, want %d; body=%s", response.Code, test.wantStatus, response.Body.String())
			}
			if test.wantCode != "" && !strings.Contains(response.Body.String(), `"error":"`+test.wantCode+`"`) {
				t.Fatalf("JoinHandler error = %s, want code %q", response.Body.String(), test.wantCode)
			}
		})
	}
}

func TestWriteTokenFailureMapsKnownErrors(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{name: "invalid", err: ErrJoinTokenInvalid, wantStatus: http.StatusUnauthorized, wantCode: "TOKEN_INVALID"},
		{name: "expired", err: ErrJoinTokenExpired, wantStatus: http.StatusUnauthorized, wantCode: "TOKEN_EXPIRED"},
		{name: "used", err: ErrJoinTokenUsed, wantStatus: http.StatusUnauthorized, wantCode: "TOKEN_USED"},
		{name: "locked", err: ErrJoinTokenLocked, wantStatus: http.StatusUnauthorized, wantCode: "TOKEN_LOCKED"},
		{name: "database", err: errors.New("database unavailable"), wantStatus: http.StatusInternalServerError, wantCode: "DATABASE_ERROR"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			writeTokenFailure(response, test.err)
			if response.Code != test.wantStatus || !strings.Contains(response.Body.String(), `"error":"`+test.wantCode+`"`) {
				t.Fatalf("writeTokenFailure() = %d %s, want status %d and code %q", response.Code, response.Body.String(), test.wantStatus, test.wantCode)
			}
		})
	}
}

func TestJoinTokenFormatAndUniqueness(t *testing.T) {
	first, err := newJoinToken()
	if err != nil {
		t.Fatal(err)
	}
	second, err := newJoinToken()
	if err != nil {
		t.Fatal(err)
	}
	if !joinTokenPattern.MatchString(first) {
		t.Fatalf("generated token has invalid format")
	}
	if first == second {
		t.Fatal("generated tokens must be unique")
	}
	if hashJoinToken(first) == first {
		t.Fatal("token storage value must be a hash")
	}
}

func TestCreateJoinTokenRequiresRemoteDatabase(t *testing.T) {
	if _, _, err := CreateJoinToken(context.Background(), nil, "admin", "node.example.test", "node"); err == nil {
		t.Fatal("CreateJoinToken accepted a nil database")
	}
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		t.Fatalf("OpenSQLite(): %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, _, err := CreateJoinToken(context.Background(), db, "admin", "node.example.test", "node"); err == nil || !strings.Contains(err.Error(), "remote database") {
		t.Fatalf("CreateJoinToken() error = %v, want remote database requirement", err)
	}
}

func TestBuildJoinBootstrapRequiresDatabase(t *testing.T) {
	if _, err := buildJoinBootstrap(context.Background(), nil, "invalid"); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("buildJoinBootstrap(nil) error = %v, want unavailable database", err)
	}
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		t.Fatalf("OpenSQLite(): %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := buildJoinBootstrap(context.Background(), db, "invalid"); err == nil || !strings.Contains(err.Error(), "remote database") {
		t.Fatalf("buildJoinBootstrap(SQLite) error = %v, want remote database requirement", err)
	}
}

func TestGetOrCreateClusterIDPersistsStableIdentity(t *testing.T) {
	manager := newReadyManager(t, "node-cluster-id", "127.0.0.1:8080")
	if err := manager.initializeConfigSyncTables(); err != nil {
		t.Fatalf("initializeConfigSyncTables(): %v", err)
	}
	first, err := getOrCreateClusterID(context.Background(), manager.db)
	if err != nil {
		t.Fatalf("getOrCreateClusterID() first call: %v", err)
	}
	if !strings.HasPrefix(first, "cluster_") || len(first) != len("cluster_")+32 {
		t.Fatalf("cluster ID = %q, want generated cluster identity", first)
	}
	second, err := getOrCreateClusterID(context.Background(), manager.db)
	if err != nil || second != first {
		t.Fatalf("getOrCreateClusterID() second call = %q, %v; want %q", second, err, first)
	}
}

func TestJoinPayloadEncryptionAuthenticatesToken(t *testing.T) {
	plain := []byte(`{"database":{"password":"private"}}`)
	encrypted, err := encryptJoinPayload(plain, "node_0123456789abcdefghijklmnopqrstuv")
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decryptJoinPayload(encrypted, "node_0123456789abcdefghijklmnopqrstuv")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, plain) {
		t.Fatal("decrypted bootstrap differs from original")
	}
	if _, err := decryptJoinPayload(encrypted, "node_1123456789abcdefghijklmnopqrstuv"); err == nil {
		t.Fatal("bootstrap decrypted with a different token")
	}
}

func TestJoinPayloadRejectsMalformedCiphertext(t *testing.T) {
	if _, err := decryptJoinPayload("not-base64!", "node_0123456789abcdefghijklmnopqrstuv"); err == nil {
		t.Fatal("malformed ciphertext was accepted")
	}
}

func TestInstallJoinBootstrapWritesProtectedConfigAndTLS(t *testing.T) {
	configDir := t.TempDir()
	logDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	token := "node_0123456789abcdefghijklmnopqrstuv"
	secretPayload, err := encryptJoinPayload([]byte("shared-encryption-secret"), token)
	if err != nil {
		t.Fatal(err)
	}
	tlsPayload, err := encryptJoinPayload([]byte(`{"db-ca.pem":"Y2EtY2VydGlmaWNhdGU="}`), token)
	if err != nil {
		t.Fatal(err)
	}
	var bootstrap JoinBootstrap
	bootstrap.Cluster.ID = "cluster-test"
	bootstrap.Database = map[string]any{"driver": "mysql", "host": "db.example.test", "ssl_ca": "db-ca.pem"}
	bootstrap.Cache = map[string]any{"type": "valkey", "host": "cache.example.test"}
	bootstrap.Encryption = map[string]string{"key_encrypted": secretPayload}
	bootstrap.TLSFiles = map[string]string{"encrypted": tlsPayload}
	if err := installJoinBootstrap(configDir, logDir, bootstrap, token); err != nil {
		t.Fatalf("installJoinBootstrap(): %v", err)
	}
	for key, want := range map[string]any{
		"server.database.driver": "mysql",
		"server.database.host":   "db.example.test",
		"server.database.ssl_ca": "db-ca.pem",
		"server.cache.type":      "valkey",
	} {
		got, _, err := config.ReadSetting(key)
		if err != nil || got != want {
			t.Errorf("ReadSetting(%q) = %v, %v; want %v", key, got, err, want)
		}
	}
	serverConfig, err := os.ReadFile(filepath.Join(configDir, "server.yml"))
	if err != nil {
		t.Fatalf("read joined server config: %v", err)
	}
	if strings.Contains(string(serverConfig), "cluster:") || strings.Contains(string(serverConfig), "cluster.enabled") || strings.Contains(string(serverConfig), "cluster.id") {
		t.Errorf("joined server config persisted cluster topology metadata:\n%s", serverConfig)
	}
	tlsPath := filepath.Join(configDir, "ssl", "db-ca.pem")
	tlsBytes, err := os.ReadFile(tlsPath)
	if err != nil || string(tlsBytes) != "ca-certificate" {
		t.Fatalf("installed TLS file = %q, %v", tlsBytes, err)
	}
	info, err := os.Stat(tlsPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("TLS file permissions = %v, %v; want 0600", info, err)
	}
	secrets, err := os.ReadFile(filepath.Join(configDir, "secrets.yml"))
	if err != nil || !strings.Contains(string(secrets), "shared-encryption-secret") {
		t.Fatalf("encrypted bootstrap secret was not installed: %v", err)
	}
}

func TestInstallJoinBootstrapRejectsUnsafeTLSFilename(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	token := "node_0123456789abcdefghijklmnopqrstuv"
	payload, err := encryptJoinPayload([]byte(`{"../outside.pem":"Y2E="}`), token)
	if err != nil {
		t.Fatal(err)
	}
	err = installJoinBootstrap(configDir, t.TempDir(), JoinBootstrap{TLSFiles: map[string]string{"encrypted": payload}}, token)
	if err == nil || !strings.Contains(err.Error(), "invalid TLS filename") {
		t.Fatalf("installJoinBootstrap() error = %v, want unsafe filename error", err)
	}
}

func TestJoinFromEnvironmentIgnoresUndocumentedVariables(t *testing.T) {
	for _, test := range []struct {
		name     string
		endpoint string
		token    string
		wantErr  bool
	}{
		{name: "not configured"},
		{name: "missing token", endpoint: "https://cluster.example.test/join"},
		{name: "invalid token", endpoint: "https://cluster.example.test/join", token: "invalid"},
		{name: "remote HTTP ignored", endpoint: "http://cluster.example.test/join", token: "node_0123456789abcdefghijklmnopqrstuv"},
		{name: "URL credentials ignored", endpoint: "https://user@cluster.example.test/join", token: "node_0123456789abcdefghijklmnopqrstuv"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("CLUSTER_JOIN_URL", test.endpoint)
			t.Setenv("CLUSTER_JOIN_TOKEN", test.token)
			err := JoinFromEnvironment(t.TempDir(), t.TempDir())
			if err != nil {
				t.Fatalf("JoinFromEnvironment() error = %v, want nil", err)
			}
		})
	}
}

func TestJoinFromDetailsValidatesEndpointAndToken(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		token    string
	}{
		{name: "missing token", endpoint: "https://cluster.example.test/api/v1/join"},
		{name: "invalid token", endpoint: "https://cluster.example.test/api/v1/join", token: "invalid"},
		{name: "remote HTTP rejected", endpoint: "http://cluster.example.test/api/v1/join", token: "node_0123456789abcdefghijklmnopqrstuv"},
		{name: "URL credentials rejected", endpoint: "https://user@cluster.example.test/api/v1/join", token: "node_0123456789abcdefghijklmnopqrstuv"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := JoinFromDetails(t.TempDir(), t.TempDir(), test.endpoint, test.token)
			if err == nil {
				t.Fatal("JoinFromDetails() accepted invalid endpoint or token")
			}
			if test.token != "" && strings.Contains(err.Error(), test.token) {
				t.Fatal("JoinFromDetails() exposed the token in its error")
			}
		})
	}
}

func TestJoinFromEnvironmentDoesNotEnrollFromUndocumentedVariables(t *testing.T) {
	configDir := t.TempDir()
	logDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var bootstrap JoinBootstrap
	bootstrap.Cluster.ID = "cluster-enrollment"
	bootstrap.TokenID = "token-row-id"
	bootstrap.Database = map[string]any{"driver": "mysql", "host": "db.example.test"}
	bootstrap.Cache = map[string]any{"type": "valkey", "host": "cache.example.test"}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("join request = %s %q", r.Method, r.Header.Get("Content-Type"))
		}
		var request map[string]string
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request) != 3 || !joinTokenPattern.MatchString(request["token"]) || request["hostname"] == "" || request["version"] == "" {
			t.Errorf("join request payload = %v, %v", request, err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": bootstrap})
	}))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "http://localhost" + parsed.Host[strings.LastIndex(parsed.Host, ":"):]
	t.Setenv("CLUSTER_JOIN_URL", endpoint)
	t.Setenv("CLUSTER_JOIN_TOKEN", "node_0123456789abcdefghijklmnopqrstuv")
	if err := JoinFromEnvironment(configDir, logDir); err != nil {
		t.Fatalf("JoinFromEnvironment(): %v", err)
	}
	if requests != 0 {
		t.Fatalf("join requests = %d, want 0", requests)
	}
	if _, err := os.Stat(filepath.Join(configDir, joinPendingName)); !os.IsNotExist(err) {
		t.Fatalf("unexpected pending enrollment marker: %v", err)
	}
	if err := JoinFromEnvironment(configDir, logDir); err != nil {
		t.Fatalf("repeat JoinFromEnvironment(): %v", err)
	}
	if requests != 0 {
		t.Fatalf("repeat enrollment made %d requests, want 0", requests)
	}
}

func TestValidateJoinTokenStates(t *testing.T) {
	token := "node_0123456789abcdefghijklmnopqrstuv"
	for _, test := range []struct {
		name      string
		expires   string
		usedAt    any
		lockout   string
		wantErr   error
		insertRow bool
	}{
		{name: "valid", expires: time.Now().UTC().Add(time.Hour).Format("2006-01-02 15:04:05"), insertRow: true},
		{name: "expired", expires: time.Now().UTC().Add(-time.Hour).Format("2006-01-02 15:04:05"), wantErr: ErrJoinTokenExpired, insertRow: true},
		{name: "used", expires: time.Now().UTC().Add(time.Hour).Format("2006-01-02 15:04:05"), usedAt: time.Now().UTC().Format("2006-01-02 15:04:05"), wantErr: ErrJoinTokenUsed, insertRow: true},
		{name: "locked", expires: time.Now().UTC().Add(time.Hour).Format("2006-01-02 15:04:05"), lockout: time.Now().UTC().Add(time.Hour).Format("2006-01-02 15:04:05"), wantErr: ErrJoinTokenLocked, insertRow: true},
		{name: "missing", wantErr: ErrJoinTokenInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := newTestDB(t)
			store := database.NewStore(db)
			createJoinTestSchema(t, db)
			if test.insertRow {
				if _, err := db.Exec(`INSERT INTO cluster_join_tokens (id, token_hash, hostname, created_by, created_on, created_at, expires_at, used_at, lockout_until) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, "row-"+test.name, hashJoinToken(token), "node.example.test", "admin", "primary", time.Now().UTC(), test.expires, test.usedAt, test.lockout); err != nil {
					t.Fatalf("insert join token: %v", err)
				}
			}
			err := validateJoinToken(context.Background(), store, token)
			if test.wantErr == nil && err != nil || test.wantErr != nil && !errors.Is(err, test.wantErr) {
				t.Fatalf("validateJoinToken() error = %v, want %v", err, test.wantErr)
			}
		})
	}
}

func TestRegisterJoinedNodeAndConsumeToken(t *testing.T) {
	db := newTestDB(t)
	createJoinTestSchema(t, db)
	token := "node_0123456789abcdefghijklmnopqrstuv"
	if _, err := db.Exec(`INSERT INTO cluster_join_tokens (id, token_hash, hostname, created_by, created_on, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, "join-row", hashJoinToken(token), "node.example.test", "admin", "primary", time.Now().UTC(), time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatalf("insert join token: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rowID, err := consumeJoinTokenTx(ctx, tx, token, "node.example.test")
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("consumeJoinTokenTx(): %v", err)
	}
	if rowID != "join-row" {
		_ = tx.Rollback()
		t.Fatalf("consumed token row ID = %q, want join-row", rowID)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var usedAt sql.NullString
	var usedBy sql.NullString
	if err := db.QueryRow(`SELECT used_at, used_by FROM cluster_join_tokens WHERE id = ?`, rowID).Scan(&usedAt, &usedBy); err != nil {
		t.Fatal(err)
	}
	if !usedAt.Valid || usedBy.Valid {
		t.Fatalf("existing node token consumption = used_at %v used_by %v; want used_at and NULL used_by", usedAt, usedBy)
	}
	identity := joinNodeIdentity{ID: "node-joined", DisplayName: "Joined Node", PublicURL: "https://node.example.test"}
	joinTx := mustBeginTx(t, db)
	if err := finalizeJoinedNodeTx(ctx, joinTx, rowID, identity, "node.example.test", "1.2.3"); err != nil {
		t.Fatalf("finalizeJoinedNodeTx(): %v", err)
	}
	if err := joinTx.Commit(); err != nil {
		t.Fatal(err)
	}
	var displayName, publicURL string
	if err := db.QueryRow(`SELECT display_name, public_url FROM nodes WHERE id = ?`, identity.ID).Scan(&displayName, &publicURL); err != nil {
		t.Fatal(err)
	}
	if displayName != identity.DisplayName || publicURL != identity.PublicURL {
		t.Fatalf("registered identity = %q %q", displayName, publicURL)
	}
	if err := db.QueryRow(`SELECT used_by FROM cluster_join_tokens WHERE token_hash = ?`, hashJoinToken(token)).Scan(&usedBy); err != nil {
		t.Fatal(err)
	}
	if !usedBy.Valid || usedBy.String != "node-joined" {
		t.Fatalf("consumed token owner = %v", usedBy)
	}
	if _, err := consumeJoinTokenTx(ctx, mustBeginTx(t, db), token, "node.example.test"); !errors.Is(err, ErrJoinTokenLocked) {
		t.Fatalf("reused token error = %v, want locked", err)
	}
}

func createJoinTestSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, statement := range strings.Split(database.ClusterSchema, ";") {
		statement = strings.TrimSpace(statement)
		if statement == "" {
			continue
		}
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("create cluster join test schema: %v", err)
		}
	}
}

func mustBeginTx(t *testing.T, db *sql.DB) *sql.Tx {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

func TestRemovedNodeMiddlewareBlocksOnlyRemovedNodes(t *testing.T) {
	configDir := t.TempDir()
	middleware := RemovedNodeMiddleware(configDir)
	nextCalls := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nextCalls++
		w.WriteHeader(http.StatusNoContent)
	})
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	response := httptest.NewRecorder()
	middleware(next).ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || nextCalls != 1 {
		t.Fatalf("unmarked node response = %d, next calls = %d", response.Code, nextCalls)
	}
	if err := os.WriteFile(filepath.Join(configDir, removedMarkerName), []byte("node-removed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	middleware(next).ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "NODE_REMOVED") || nextCalls != 1 {
		t.Fatalf("removed node response = %d %s, next calls = %d", response.Code, response.Body.String(), nextCalls)
	}
}

func TestReadConnectionTLSFiles(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(nil)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sslDir := filepath.Join(configDir, "ssl")
	if err := os.Mkdir(sslDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sslDir, "db-ca.pem"), []byte("certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSetting("server.database.ssl_ca", "db-ca.pem"); err != nil {
		t.Fatal(err)
	}
	if value, exists, err := config.ReadSetting("server.database.ssl_ca"); err != nil || !exists || value != "db-ca.pem" {
		serverConfig, _ := os.ReadFile(filepath.Join(configDir, "server.yml"))
		t.Fatalf("configured TLS setting = %v, %t, %v; server.yml=%s", value, exists, err, serverConfig)
	}
	files, names, err := readConnectionTLSFiles()
	if err != nil {
		t.Fatalf("readConnectionTLSFiles(): %v", err)
	}
	if files["db-ca.pem"] != "Y2VydGlmaWNhdGU=" || names["server.database.ssl_ca"] != "db-ca.pem" {
		t.Fatalf("TLS file payload = %v, names = %v", files, names)
	}
	if err := config.WriteSetting("server.cache.tls_ca", "missing.pem"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readConnectionTLSFiles(); err == nil || !strings.Contains(err.Error(), "read connection TLS file") {
		t.Fatalf("missing TLS file error = %v", err)
	}
}
