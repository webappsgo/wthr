package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
)

func TestGetClusterNodePageData(t *testing.T) {
	serverDB := newTestServerDB(t)
	createClusterNodesConsumerTable(t, serverDB)
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, serverDB, usersDB)
	previous := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{Cluster: config.ClusterConfig{NodeID: "node-a"}}})

	started := time.Now().UTC().Add(-11 * time.Minute)
	metadata, err := json.Marshal(clusterNodeMetadata{
		Version:     "1.2.3",
		Database:    clusterNodeDatabaseInfo{Status: "connected", LatencyMS: 4},
		Tor:         clusterNodeTorInfo{Status: "disabled"},
	})
	if err != nil {
		t.Fatal(err)
	}
	lastSeen := time.Now().UTC()
	if _, err := serverDB.Exec(`INSERT INTO srv_nodes (id, hostname, ip_address, public_url, version, commit_hash, status, last_heartbeat, joined_at, display_name, uptime_seconds, system_info) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, "node-a", "host-a", "192.0.2.10", "https://node.example.test", "1.2.3", "abc123", "healthy", lastSeen, started, "Weather A", int64(660), string(metadata)); err != nil {
		t.Fatal(err)
	}

	nodes, err := getClusterNodePageData(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 {
		t.Fatalf("got %d nodes, want 1", len(nodes))
	}
	node := nodes[0]
	if node.ID != "node-a" || node.Name != "Weather A" || node.Status != "healthy" || !node.IsCurrent {
		t.Errorf("node identity/status = %+v", node)
	}
	if node.Uptime == "Unknown" || !node.HasHeartbeat || node.Metadata.Database.Status != "connected" || node.Metadata.Database.LatencyMS != 4 {
		t.Errorf("node heartbeat details = %+v", node)
	}
}

func TestShowClusterNodeDetailPageRendersNodeData(t *testing.T) {
	serverDB := newTestServerDB(t)
	createClusterNodesConsumerTable(t, serverDB)
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, serverDB, usersDB)
	previous := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{Cluster: config.ClusterConfig{NodeID: "node-a"}}})
	metadata, err := json.Marshal(clusterNodeMetadata{Database: clusterNodeDatabaseInfo{Status: "connected", LatencyMS: 4}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := serverDB.Exec(`INSERT INTO srv_nodes (id, hostname, ip_address, public_url, version, commit_hash, status, last_heartbeat, joined_at, display_name, uptime_seconds, system_info) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, "node-a", "host-a", "192.0.2.10", "https://node.example.test", "1.2.3", "abc123", "healthy", now, now, "Weather A", int64(3600), string(metadata)); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/server/administration/nodes/node-a", nil)
	routeContext := chi.NewRouteContext()
	routeContext.URLParams.Add("node", "node-a")
	request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, routeContext))
	response := httptest.NewRecorder()
	previousRenderer := middleware.RenderHTML
	var renderedName string
	var renderedData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		w.WriteHeader(status)
		renderedName = name
		renderedData = data
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	ShowClusterNodeDetailPage(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", response.Code, response.Body.String())
	}
	if renderedName != "admin/admin_cluster_node.tmpl" {
		t.Fatalf("rendered template = %q", renderedName)
	}
	node, ok := renderedData["node"].(clusterNodePageData)
	if !ok || node.Name != "Weather A" || node.IPAddress != "192.0.2.10" || node.Metadata.Database.Status != "connected" || node.Metadata.Database.LatencyMS != 4 {
		t.Fatalf("rendered node data = %#v", renderedData["node"])
	}
}

func TestClusterNodePagesAndReadAPIsRenderConfiguredNode(t *testing.T) {
	serverDB := newTestServerDB(t)
	createClusterNodesConsumerTable(t, serverDB)
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, serverDB, usersDB)
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{Cluster: config.ClusterConfig{
		NodeID: "node-a", DisplayName: "Weather A", PublicURL: "https://node.example.test",
	}}})
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	now := time.Now().UTC()
	if _, err := serverDB.Exec(`INSERT INTO srv_nodes (id, hostname, public_url, version, commit_hash, status, last_heartbeat, joined_at, display_name, uptime_seconds, system_info) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, "node-a", "host-a", "https://node.example.test", "1.2.3", "abc123", "healthy", now, now, "Weather A", int64(120), `{}`); err != nil {
		t.Fatalf("seed cluster node: %v", err)
	}
	previousRenderer := middleware.RenderHTML
	var renderedName string
	var renderedData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		w.WriteHeader(status)
		renderedName = name
		renderedData = data
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	page := httptest.NewRecorder()
	ShowClusterNodesPage(page, httptest.NewRequest(http.MethodGet, "/server/administration/nodes", nil))
	nodes, ok := renderedData["nodes"].([]clusterNodePageData)
	if page.Code != http.StatusOK || renderedName != "admin/admin_cluster_nodes.tmpl" || !ok || len(nodes) != 1 || nodes[0].NodeID != "node-a" {
		t.Fatalf("nodes page status/template/data = %d/%q/%#v", page.Code, renderedName, renderedData)
	}

	settingsPage := httptest.NewRecorder()
	ShowClusterNodeSettingsPage(settingsPage, httptest.NewRequest(http.MethodGet, "/server/administration/nodes/settings", nil))
	settings, ok := renderedData["settings"].(clusterNodeIdentity)
	if settingsPage.Code != http.StatusOK || renderedName != "admin/admin_cluster_settings.tmpl" || !ok || settings.NodeID != "node-a" || settings.PublicURL != "https://node.example.test" {
		t.Fatalf("settings page status/template/data = %d/%q/%#v", settingsPage.Code, renderedName, renderedData)
	}

	listResponse := httptest.NewRecorder()
	ListClusterNodesAPI(listResponse, httptest.NewRequest(http.MethodGet, "/api/v1/server/nodes", nil))
	if listResponse.Code != http.StatusOK || !strings.Contains(listResponse.Body.String(), "node-a") {
		t.Fatalf("list cluster nodes API = %d %s", listResponse.Code, listResponse.Body.String())
	}
	detailRequest := setURLParam(httptest.NewRequest(http.MethodGet, "/api/v1/server/nodes/node-a", nil), "node", "node-a")
	detailResponse := httptest.NewRecorder()
	GetClusterNodeAPI(detailResponse, detailRequest)
	if detailResponse.Code != http.StatusOK || !strings.Contains(detailResponse.Body.String(), "node-a") {
		t.Fatalf("cluster node API = %d %s", detailResponse.Code, detailResponse.Body.String())
	}
	settingsResponse := httptest.NewRecorder()
	GetClusterNodeSettingsAPI(settingsResponse, httptest.NewRequest(http.MethodGet, "/api/v1/server/nodes/settings", nil))
	if settingsResponse.Code != http.StatusOK || !strings.Contains(settingsResponse.Body.String(), "https://node.example.test") {
		t.Fatalf("cluster node settings API = %d %s", settingsResponse.Code, settingsResponse.Body.String())
	}
}

func TestClusterNodeMutationRoutesRejectInvalidRequests(t *testing.T) {
	serverDB := newTestServerDB(t)
	createClusterNodesConsumerTable(t, serverDB)
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, serverDB, usersDB)
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{Cluster: config.ClusterConfig{
		NodeID: "node-a", DisplayName: "Weather A", PublicURL: "https://node.example.test",
	}}})
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	previousRenderer := middleware.RenderHTML
	var renderedStatus int
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		renderedStatus = status
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	for _, tt := range []struct {
		name    string
		handler http.HandlerFunc
	}{
		{name: "set API key form", handler: UpdateClusterAPIKeyForm},
		{name: "remove API key form", handler: RemoveClusterAPIKeyForm},
	} {
		t.Run(tt.name, func(t *testing.T) {
			renderedStatus = 0
			response := httptest.NewRecorder()
			tt.handler(response, httptest.NewRequest(http.MethodPost, "/server/administration/nodes/settings", strings.NewReader("")))
			if response.Code != http.StatusForbidden || response.Header().Get("Location") != "" || renderedStatus != http.StatusForbidden {
				t.Fatalf("response = %d, rendered status=%d, Location=%q", response.Code, renderedStatus, response.Header().Get("Location"))
			}
		})
	}

	form := httptest.NewRecorder()
	formRequest := httptest.NewRequest(http.MethodPost, "/server/administration/nodes/settings", strings.NewReader("node_id=bad%2Fnode&display_name=Weather&public_url=https%3A%2F%2Fnode.example.test"))
	formRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	UpdateClusterNodeSettings(form, formRequest)
	if form.Code != http.StatusBadRequest || renderedStatus != http.StatusBadRequest {
		t.Fatalf("invalid node settings form status = %d (render %d)", form.Code, renderedStatus)
	}

	for _, body := range []string{"{", `{"display_name":""}`} {
		response := httptest.NewRecorder()
		UpdateClusterNodeSettingsAPI(response, httptest.NewRequest(http.MethodPatch, "/api/v1/server/nodes/settings", strings.NewReader(body)))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("invalid node settings API body %q returned %d, want 400", body, response.Code)
		}
	}
	missingNode := setURLParam(httptest.NewRequest(http.MethodGet, "/api/v1/server/nodes/missing", nil), "node", "missing")
	missingResponse := httptest.NewRecorder()
	GetClusterNodeAPI(missingResponse, missingNode)
	if missingResponse.Code != http.StatusNotFound {
		t.Fatalf("missing cluster node status = %d, want %d", missingResponse.Code, http.StatusNotFound)
	}
}

func TestValidateClusterNodeIdentity(t *testing.T) {
	tests := []struct {
		name        string
		nodeID      string
		displayName string
		wantErr     bool
	}{
		{name: "missing identity", nodeID: "", displayName: "", wantErr: true},
		{name: "custom identity", nodeID: "node-1", displayName: "Weather Node"},
		{name: "invalid node id", nodeID: "node/1", displayName: "Weather", wantErr: true},
		{name: "uppercase node id", nodeID: "Node-1", displayName: "Weather", wantErr: true},
		{name: "control character", nodeID: "node-1", displayName: "bad\nname", wantErr: true},
		{name: "long node id", nodeID: strings.Repeat("n", 64), displayName: "Weather", wantErr: true},
		{name: "long display name", nodeID: "node-1", displayName: strings.Repeat("n", 81), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateClusterNodeIdentity(tt.nodeID, tt.displayName)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateClusterNodeIdentity() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestClusterDatabaseAvailabilityRejectsLibSQL(t *testing.T) {
	for _, test := range []struct {
		dialect string
		want    bool
	}{{"libsql", false}, {"sqlite", false}, {"postgres", true}, {"mysql", true}, {"mariadb", true}} {
		if got := isClusterDatabaseDialect(test.dialect); got != test.want {
			t.Errorf("isClusterDatabaseDialect(%q) = %t, want %t", test.dialect, got, test.want)
		}
	}
}

func TestClusterNodeIdentityValidationUsesTranslationKeys(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		wantKey string
	}{
		{name: "long node ID", err: errClusterNodeIDTooLong, wantKey: "admin.cluster_settings.error_node_id_too_long"},
		{name: "invalid node ID", err: errClusterNodeIDInvalid, wantKey: "admin.cluster_settings.error_node_id_invalid"},
		{name: "immutable node ID", err: errClusterNodeIDImmutable, wantKey: "admin.cluster_settings.error_node_id_immutable"},
		{name: "long display name", err: errClusterDisplayNameTooLong, wantKey: "admin.cluster_settings.error_display_name_too_long"},
		{name: "display name control character", err: errClusterDisplayNameControl, wantKey: "admin.cluster_settings.error_display_name_control"},
		{name: "unknown validation error", err: context.DeadlineExceeded, wantKey: "admin.cluster_settings.error_invalid_form"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := clusterNodeIdentityErrorKey(tt.err); got != tt.wantKey {
				t.Fatalf("clusterNodeIdentityErrorKey() = %q, want %q", got, tt.wantKey)
			}
		})
	}
}

func TestSaveClusterNodeIdentityPersistsNodeLocalSettings(t *testing.T) {
	serverDB := newTestServerDB(t)
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, serverDB, usersDB)
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	configPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(configPath, []byte("server:\n  cluster:\n    node_id: current\n    display_name: Old Name\n"), 0600); err != nil {
		t.Fatal(err)
	}
	previous := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{Cluster: config.ClusterConfig{NodeID: "current"}}})
	if err := saveClusterNodeIdentity("next", "New Name", "https://node.example.test"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Cluster.NodeID != "next" || cfg.Server.Cluster.DisplayName != "New Name" {
		t.Fatalf("saved identity = %+v", cfg.Server.Cluster)
	}
	if owner := config.CanonicalConfigOwner("server.cluster.node_id"); owner != "server.yml" {
		t.Errorf("node identity config owner = %q, want server.yml", owner)
	}
}

func createClusterNodesConsumerTable(t *testing.T, serverDB *sql.DB) {
	t.Helper()
	if _, err := serverDB.Exec(`CREATE TABLE srv_nodes (
		id TEXT PRIMARY KEY,
		hostname TEXT NOT NULL,
		ip_address TEXT NOT NULL DEFAULT '',
		public_url TEXT NOT NULL DEFAULT '',
		version TEXT NOT NULL DEFAULT '',
		commit_hash TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'offline',
		last_heartbeat DATETIME,
		joined_at DATETIME,
		display_name TEXT NOT NULL DEFAULT '',
		uptime_seconds BIGINT NOT NULL DEFAULT 0,
		system_info TEXT NOT NULL DEFAULT '{}'
	)`); err != nil {
		t.Fatalf("create canonical cluster node test table: %v", err)
	}
}
