package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestClusterIdentityRejectsMissingAndWrongKeysWithoutSharedClusterState(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.AdminPath = "administration"
	cfg.Server.APIVersion = "v1"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	for _, test := range []struct {
		name       string
		authorize  bool
		wantStatus int
	}{
		{name: "missing key", wantStatus: http.StatusUnauthorized},
		{name: "wrong key", authorize: true, wantStatus: http.StatusUnauthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, w := newTestRequestPlain(http.MethodGet, "/api/v1/server/cluster/identity")
			r.Header.Set("Accept", "application/json")
			if test.authorize {
				r.Header.Set("Authorization", "Bearer abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789")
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
		})
	}
}
