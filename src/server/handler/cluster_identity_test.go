package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestClusterIdentityRequiresGlobalKeyAndReturnsCurrentInstance(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.AdminPath = "administration"
	cfg.Server.APIVersion = "v1"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	instanceID, err := NewClusterInstanceID()
	if err != nil {
		t.Fatal(err)
	}
	key := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	digest := sha256.Sum256([]byte(key))
	if _, err := db.Exec(`INSERT INTO cluster_state(key,node_id,value,updated_at) VALUES('cluster.api_key_hash','',?,CURRENT_TIMESTAMP)`, hex.EncodeToString(digest[:])); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name       string
		authorize  bool
		wantStatus int
	}{
		{name: "missing key", wantStatus: http.StatusUnauthorized},
		{name: "wrong key", authorize: true, wantStatus: http.StatusUnauthorized},
		{name: "global key", authorize: true, wantStatus: http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, w := newTestRequestPlain(http.MethodGet, "/api/v1/server/cluster/identity")
			r.Header.Set("Accept", "application/json")
			if test.authorize {
				value := key
				if test.name == "wrong key" {
					value = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
				}
				r.Header.Set("Authorization", "Bearer "+value)
			}
			ClusterIdentity(w, r)
			if w.Code != test.wantStatus {
				t.Fatalf("status=%d, want %d; body=%s", w.Code, test.wantStatus, w.Body.String())
			}
			if w.Code != http.StatusOK {
				return
			}
			var response struct {
				Data struct {
					InstanceID string  `json:"instance_id"`
					Role       string  `json:"role"`
					ClusterID  *string `json:"cluster_id"`
				} `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if response.Data.InstanceID != instanceID || response.Data.Role != "standalone" || response.Data.ClusterID != nil {
				t.Fatalf("identity=%+v, want instance %q standalone with null cluster", response.Data, instanceID)
			}
			if strings.Contains(w.Body.String(), key) {
				t.Fatal("identity response exposed the cluster API key")
			}
		})
	}
}

func TestClusterIdentityReturnsPrimaryAndMemberRoutingFields(t *testing.T) {
	for _, test := range []struct {
		name   string
		nodeID string
		role   string
	}{
		{name: "primary", nodeID: "primary-node", role: "primary"},
		{name: "member", nodeID: "member-node", role: "member"},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := newTestServerDB(t)
			setGlobalTestDualDB(t, db, db)
			previous := config.GetGlobalConfig()
			cfg := config.DefaultAppConfig()
			cfg.Server.AdminPath = "administration"
			cfg.Server.APIVersion = "v1"
			cfg.Server.Cluster.ID = "cluster-1"
			cfg.Server.Cluster.NodeID = test.nodeID
			cfg.Server.Cluster.PublicURL = "https://member.example.test"
			config.SetGlobalConfig(cfg)
			t.Cleanup(func() { config.SetGlobalConfig(previous) })
			instanceID, err := NewClusterInstanceID()
			if err != nil {
				t.Fatal(err)
			}

			const key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
			digest := sha256.Sum256([]byte(key))
			if _, err := db.Exec(`INSERT INTO cluster_state(key,node_id,value,updated_at) VALUES('cluster.api_key_hash','',?,CURRENT_TIMESTAMP)`, hex.EncodeToString(digest[:])); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`CREATE TABLE cluster_nodes (node_id TEXT PRIMARY KEY, state TEXT NOT NULL)`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO cluster_nodes(node_id,state) VALUES('primary-node','primary')`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO server_nodes(node_id,hostname,public_url) VALUES('primary-node','primary','https://primary.example.test')`); err != nil {
				t.Fatal(err)
			}

			r, w := newTestRequestPlain(http.MethodGet, "/api/v1/server/cluster/identity")
			r.Header.Set("Accept", "application/json")
			r.Header.Set("Authorization", "Bearer "+key)
			ClusterIdentity(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("status=%d, want %d; body=%s", w.Code, http.StatusOK, w.Body.String())
			}
			var response struct {
				Data struct {
					InstanceID string  `json:"instance_id"`
					NodeID     string  `json:"node_id"`
					ClusterID  *string `json:"cluster_id"`
					Role       string  `json:"role"`
					PrimaryURL string  `json:"primary_url"`
					JoinURL    string  `json:"join_url"`
				} `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if response.Data.InstanceID != instanceID || response.Data.NodeID != test.nodeID || response.Data.ClusterID == nil || *response.Data.ClusterID != "cluster-1" || response.Data.Role != test.role || response.Data.PrimaryURL != "https://primary.example.test" || response.Data.JoinURL != "https://primary.example.test/api/v1/server/administration/nodes/join" {
				t.Fatalf("identity=%+v, want node=%q role=%q with primary routing fields", response.Data, test.nodeID, test.role)
			}
		})
	}
}
