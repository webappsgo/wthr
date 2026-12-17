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
				var response ErrorResponse
				if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
					t.Fatalf("decode error response: %v", err)
				}
				if response.OK || response.Error != "UNAUTHORIZED" || response.Message != Translate(r, "errors.auth.invalid_token") {
					t.Fatalf("unexpected cluster identity error: %+v", response)
				}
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
