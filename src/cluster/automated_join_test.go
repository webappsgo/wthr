package cluster

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	_ "modernc.org/sqlite"
)

func TestRequestClusterIdentitySendsClusterKeyAndDecodesEnvelope(t *testing.T) {
	const key = "kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/server/cluster/identity" {
			t.Errorf("request = %s %s, want GET /api/v1/server/cluster/identity", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+key {
			t.Errorf("Authorization = %q, want configured cluster key", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"instance_id":"instance-1","role":"primary","primary_url":"https://primary.example.test","join_url":"https://primary.example.test/api/v1/server/administration/nodes/join"}}`))
	}))
	t.Cleanup(server.Close)

	identity, endpoint, err := requestClusterIdentity(server.URL, key)
	if err != nil {
		t.Fatalf("requestClusterIdentity() error = %v", err)
	}
	if identity.InstanceID != "instance-1" || identity.Role != "primary" || identity.PrimaryURL != "https://primary.example.test" || identity.JoinURL != "https://primary.example.test/api/v1/server/administration/nodes/join" {
		t.Fatalf("identity = %#v, want decoded identity envelope", identity)
	}
	if endpoint != server.URL+"/api/v1/server/cluster/identity" {
		t.Fatalf("endpoint = %q, want the identity route", endpoint)
	}
}

func TestRequestClusterIdentityRejectsBadResponses(t *testing.T) {
	const key = "kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk"
	tests := []struct {
		name      string
		status    int
		body      string
		wantError string
	}{
		{name: "unauthorized", status: http.StatusUnauthorized, body: `{"error":"unauthorized"}`, wantError: "HTTP 401"},
		{name: "server failure", status: http.StatusServiceUnavailable, body: `{"error":"unavailable"}`, wantError: "HTTP 503"},
		{name: "redirect", status: http.StatusFound, body: "", wantError: "HTTP 302"},
		{name: "malformed envelope", status: http.StatusOK, body: `{"data":`, wantError: "unexpected EOF"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.body))
			}))
			t.Cleanup(server.Close)

			if _, _, err := requestClusterIdentity(server.URL, key); err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("requestClusterIdentity() error = %v, want text %q", err, test.wantError)
			}
		})
	}
}

func TestAutomatedJoinPending(t *testing.T) {
	setAutomatedJoinPending(false)
	t.Cleanup(func() { setAutomatedJoinPending(false) })
	if AutomatedJoinPending() {
		t.Fatal("join must not be pending by default")
	}
	setAutomatedJoinPending(true)
	if !AutomatedJoinPending() {
		t.Fatal("join pending state was not exposed")
	}
	setAutomatedJoinPending(false)
}

func TestJoinMaintenanceMiddleware(t *testing.T) {
	originalConfig := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.AdminPath = "administration"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(originalConfig) })
	setAutomatedJoinPending(true)
	t.Cleanup(func() { setAutomatedJoinPending(false) })
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	handler := JoinMaintenanceMiddleware(next)
	for _, test := range []struct {
		method     string
		path       string
		wantStatus int
	}{
		{http.MethodGet, "/weather", http.StatusServiceUnavailable},
		{http.MethodGet, "/api/v1/weather", http.StatusServiceUnavailable},
		{http.MethodGet, "/server/healthz", http.StatusNoContent},
		{http.MethodGet, "/api/v1/server/healthz", http.StatusNoContent},
		{http.MethodGet, "/api/v1/server/cluster/identity", http.StatusNoContent},
		{http.MethodGet, "/static/site.css", http.StatusNoContent},
		{http.MethodGet, "/debug/info", http.StatusNoContent},
		{http.MethodGet, "/server/administration/nodes/settings", http.StatusNoContent},
		{http.MethodPost, "/server/administration/nodes/settings", http.StatusNoContent},
		{http.MethodDelete, "/server/administration/nodes/settings", http.StatusServiceUnavailable},
		{http.MethodGet, "/server/other/nodes/settings", http.StatusServiceUnavailable},
	} {
		t.Run(test.method+" "+test.path, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.path, nil)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d", response.Code, test.wantStatus)
			}
			if test.wantStatus == http.StatusServiceUnavailable && response.Header().Get("Retry-After") != "30" {
				t.Fatalf("Retry-After = %q, want 30", response.Header().Get("Retry-After"))
			}
		})
	}
}

func TestStartAutomatedJoinKeepsPendingMarkerGateWithExistingClusterID(t *testing.T) {
	configDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(configDir, joinPendingName), []byte(`{"join_token_id":"join-row"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	originalConfig := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.Cluster.ID = "cluster-existing"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(originalConfig) })
	t.Setenv("CLUSTER_API_KEY", "")
	t.Setenv("CLUSTER_API_SERVER", "")
	setAutomatedJoinPending(false)
	t.Cleanup(func() { setAutomatedJoinPending(false) })

	StartAutomatedJoin(configDir, t.TempDir(), "instance")
	if !AutomatedJoinPending() {
		t.Fatal("pending enrollment with an existing cluster ID released the maintenance gate")
	}
}

func TestValidateClusterAPIKey(t *testing.T) {
	valid := make([]byte, 64)
	for i := range valid {
		valid[i] = 'a'
	}
	if err := ValidateClusterAPIKey(string(valid)); err != nil {
		t.Fatalf("valid key rejected: %v", err)
	}
	for _, key := range []string{string(valid[:63]), strings.Repeat("a", 513), " " + string(valid[1:]), string(append(valid[:63], '\n'))} {
		if err := ValidateClusterAPIKey(key); err == nil {
			t.Errorf("invalid key accepted: length=%d", len(key))
		}
	}
}

func TestValidateClusterAPIServer(t *testing.T) {
	for _, test := range []struct {
		url string
		ok  bool
	}{
		{"https://primary.example.com", true},
		{"http://primary", true},
		{"http://192.168.1.4:8080", true},
		{"http://[fd00::1]:8080", true},
		{"http://8.8.8.8", false},
		{"http://primary.example.com", false},
		{"https://primary.example.com/path", false},
		{"https://user@primary.example.com", false},
	} {
		_, err := ValidateClusterAPIServer(test.url)
		if (err == nil) != test.ok {
			t.Errorf("ValidateClusterAPIServer(%q) err=%v", test.url, err)
		}
	}
}

func TestClusterAPIKeyLifecycle(t *testing.T) {
	db := newTestDB(t)
	store := database.NewStore(db)
	ctx := context.Background()
	key := strings.Repeat("k", 64)

	if ClusterAPIKeyMatches(ctx, nil, key) {
		t.Fatal("nil store matched a cluster key")
	}
	if err := StoreClusterAPIKey(ctx, nil, key); err == nil {
		t.Fatal("nil store accepted a cluster key")
	}
	if err := StoreClusterAPIKey(ctx, store, "short"); err == nil {
		t.Fatal("invalid key was stored")
	}
	if err := StoreClusterAPIKey(ctx, store, key); err != nil {
		t.Fatalf("StoreClusterAPIKey() error = %v", err)
	}
	if !ClusterAPIKeyMatches(ctx, store, key) {
		t.Fatal("stored cluster key did not match")
	}
	if ClusterAPIKeyMatches(ctx, store, strings.Repeat("x", 64)) {
		t.Fatal("different cluster key matched")
	}
	if _, err := db.Exec(`UPDATE cluster_state SET value = 'invalid' WHERE key = ?`, ClusterAPIKeyState); err != nil {
		t.Fatal(err)
	}
	if ClusterAPIKeyMatches(ctx, store, key) {
		t.Fatal("malformed stored hash matched")
	}
	if err := RemoveClusterAPIKey(ctx, store); err != nil {
		t.Fatalf("RemoveClusterAPIKey() error = %v", err)
	}
	if ClusterAPIKeyMatches(ctx, store, key) {
		t.Fatal("removed cluster key still matched")
	}
	if err := RemoveClusterAPIKey(ctx, nil); err == nil {
		t.Fatal("nil store removal succeeded")
	}
}

func TestEnsureClusterAPIKeyHonorsInitializationAndEnvironment(t *testing.T) {
	db := newTestDB(t)
	store := database.NewStore(db)
	ctx := context.Background()
	key := strings.Repeat("k", 64)

	t.Setenv("CLUSTER_API_KEY", "")
	if err := EnsureClusterAPIKey(ctx, store); err != nil {
		t.Fatalf("EnsureClusterAPIKey() with no key error = %v", err)
	}
	t.Setenv("CLUSTER_API_KEY", "short")
	if err := EnsureClusterAPIKey(ctx, store); err == nil || !strings.Contains(err.Error(), "CLUSTER_API_KEY") {
		t.Fatalf("EnsureClusterAPIKey() with invalid key error = %v", err)
	}
	t.Setenv("CLUSTER_API_KEY", key)
	if err := EnsureClusterAPIKey(ctx, store); err != nil {
		t.Fatalf("EnsureClusterAPIKey() first initialization error = %v", err)
	}
	if !ClusterAPIKeyMatches(ctx, store, key) {
		t.Fatal("initialization did not store the key hash")
	}
	t.Setenv("CLUSTER_API_KEY", strings.Repeat("x", 64))
	if err := EnsureClusterAPIKey(ctx, store); err != nil {
		t.Fatalf("EnsureClusterAPIKey() after initialization error = %v", err)
	}
	if !ClusterAPIKeyMatches(ctx, store, key) {
		t.Fatal("initialized key was replaced by a later environment value")
	}
}

func TestStartAutomatedJoinClearsPendingForSameInstance(t *testing.T) {
	const key = "kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk"
	requested := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+key {
			t.Errorf("Authorization = %q, want configured key", got)
		}
		_, _ = fmt.Fprintf(w, `{"data":{"instance_id":"this-instance","role":"primary"}}`)
		requested <- struct{}{}
	}))
	t.Cleanup(server.Close)
	t.Setenv("CLUSTER_API_KEY", key)
	t.Setenv("CLUSTER_API_SERVER", server.URL)
	setAutomatedJoinPending(false)
	t.Cleanup(func() { setAutomatedJoinPending(false) })

	StartAutomatedJoin(t.TempDir(), t.TempDir(), "this-instance")
	select {
	case <-requested:
	case <-time.After(3 * time.Second):
		t.Fatal("automated join did not request the primary identity")
	}
	deadline := time.Now().Add(3 * time.Second)
	for AutomatedJoinPending() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if AutomatedJoinPending() {
		t.Fatal("automated join remained pending after identifying this instance")
	}
}

func TestStartAutomatedJoinDiscoversPrimaryAndJoinsIt(t *testing.T) {
	const key = "kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk"
	seed := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(seed.Close)
	t.Setenv("CLUSTER_API_KEY", key)
	t.Setenv("CLUSTER_API_SERVER", seed.URL)
	t.Setenv("CONFIG_DIR", t.TempDir())
	originalConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(nil)
	t.Cleanup(func() { config.SetGlobalConfig(originalConfig) })
	setAutomatedJoinPending(false)
	t.Cleanup(func() { setAutomatedJoinPending(false) })

	primaryURL := "http://primary.internal"
	joinURL := "https://primary.example.test/api/v1/server/admin/nodes/join"
	var visited []string
	joined := make(chan struct{}, 1)
	startAutomatedJoin(context.Background(), t.TempDir(), t.TempDir(), "joining-instance",
		func(target, gotKey string) (clusterIdentity, string, error) {
			if gotKey != key {
				t.Errorf("identity key = %q, want configured key", gotKey)
			}
			visited = append(visited, target)
			switch target {
			case seed.URL:
				return clusterIdentity{Role: "member", PrimaryURL: primaryURL}, target, nil
			case primaryURL:
				return clusterIdentity{Role: "primary", JoinURL: joinURL}, target, nil
			default:
				return clusterIdentity{}, target, fmt.Errorf("unexpected identity target %q", target)
			}
		},
		func(configDir, logDir, endpoint, gotKey string) error {
			if endpoint != joinURL || gotKey != key || configDir == "" || logDir == "" {
				t.Errorf("join args = (%q, %q, %q, configured key=%t)", configDir, logDir, endpoint, gotKey == key)
			}
			joined <- struct{}{}
			return nil
		})
	select {
	case <-joined:
	case <-time.After(3 * time.Second):
		t.Fatal("automated join did not use the discovered primary join URL")
	}
	deadline := time.Now().Add(3 * time.Second)
	for AutomatedJoinPending() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if AutomatedJoinPending() {
		t.Fatal("maintenance gate remained pending after successful join")
	}
	if len(visited) != 2 || visited[0] != seed.URL || visited[1] != primaryURL {
		t.Fatalf("identity targets = %v, want seed followed by primary", visited)
	}
}

func TestStartAutomatedJoinRetriesUnavailableIdentity(t *testing.T) {
	const key = "kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk"
	for _, test := range []struct {
		name   string
		first  clusterIdentity
		firstErr error
	}{
		{name: "standalone", first: clusterIdentity{Role: "standalone"}},
		{name: "unreachable", firstErr: fmt.Errorf("connection refused")},
		{name: "unauthorized", firstErr: fmt.Errorf("HTTP 401")},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("CLUSTER_API_KEY", key)
			t.Setenv("CLUSTER_API_SERVER", "http://primary")
			originalConfig := config.GetGlobalConfig()
			config.SetGlobalConfig(nil)
			t.Cleanup(func() { config.SetGlobalConfig(originalConfig) })
			setAutomatedJoinPending(false)
			t.Cleanup(func() { setAutomatedJoinPending(false) })

			var calls int
			joined := make(chan struct{}, 1)
			startAutomatedJoin(context.Background(), t.TempDir(), t.TempDir(), "joining-instance",
				func(string, string) (clusterIdentity, string, error) {
					calls++
					if calls == 1 {
						return test.first, "http://primary", test.firstErr
					}
					return clusterIdentity{Role: "primary", JoinURL: "https://primary.test/join"}, "http://primary", nil
				},
				func(_, _, endpoint, _ string) error {
					if endpoint != "https://primary.test/join" {
						t.Errorf("join endpoint = %q", endpoint)
					}
					joined <- struct{}{}
					return nil
				})
			select {
			case <-joined:
			case <-time.After(7 * time.Second):
				t.Fatalf("automated join did not retry %s identity failure", test.name)
			}
			if calls != 2 {
				t.Fatalf("identity calls = %d, want initial request and one retry", calls)
			}
		})
	}
}

func TestStartAutomatedJoinCancellationInterruptsBackoff(t *testing.T) {
	const key = "kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk"
	t.Setenv("CLUSTER_API_KEY", key)
	t.Setenv("CLUSTER_API_SERVER", "http://primary")
	originalConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(nil)
	t.Cleanup(func() { config.SetGlobalConfig(originalConfig) })
	setAutomatedJoinPending(false)
	t.Cleanup(func() { setAutomatedJoinPending(false) })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	identified := make(chan struct{}, 1)
	startAutomatedJoin(ctx, t.TempDir(), t.TempDir(), "joining-instance",
		func(string, string) (clusterIdentity, string, error) {
			identified <- struct{}{}
			return clusterIdentity{Role: "standalone"}, "http://primary", nil
		}, func(_, _, _, _ string) error { t.Error("standalone identity must not join"); return nil })
	select {
	case <-identified:
	case <-time.After(2 * time.Second):
		t.Fatal("automated join did not make its initial identity request")
	}
	if !AutomatedJoinPending() {
		t.Fatal("maintenance gate cleared before enrollment resolved")
	}
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for AutomatedJoinPending() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if AutomatedJoinPending() {
		t.Fatal("canceled retry loop left the maintenance gate pending")
	}
}

func TestStartAutomatedJoinLimitsMemberDiscoveryToThreeHops(t *testing.T) {
	const key = "kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk"
	t.Setenv("CLUSTER_API_KEY", key)
	t.Setenv("CLUSTER_API_SERVER", "http://seed")
	originalConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(nil)
	t.Cleanup(func() { config.SetGlobalConfig(originalConfig) })
	setAutomatedJoinPending(false)
	t.Cleanup(func() { setAutomatedJoinPending(false) })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	targets := make(chan []string, 1)
	var visited []string
	startAutomatedJoin(ctx, t.TempDir(), t.TempDir(), "joining-instance",
		func(target, _ string) (clusterIdentity, string, error) {
			visited = append(visited, target)
			if len(visited) == 4 {
				targets <- append([]string(nil), visited...)
				cancel()
			}
			return clusterIdentity{Role: "member", PrimaryURL: "http://member"}, target, nil
		}, func(_, _, _, _ string) error { t.Error("member identities must never be joined"); return nil })
	select {
	case got := <-targets:
		want := []string{"http://seed", "http://member", "http://member", "http://member"}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("identity targets = %v, want seed plus three member hops", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("automated join did not stop member discovery after three hops")
	}
}

func TestEnsureClusterAPIKeyRejectsDatabaseFailure(t *testing.T) {
	const key = "kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk"
	t.Setenv("CLUSTER_API_KEY", key)
	if err := EnsureClusterAPIKey(context.Background(), nil); err == nil {
		t.Fatal("nil database was accepted")
	}
	db, err := sql.Open("sqlite", "file:cluster-api-key-error?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := EnsureClusterAPIKey(context.Background(), database.NewStore(db)); err == nil {
		t.Fatal("closed database was accepted")
	}
}
