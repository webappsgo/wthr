package handler

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"os"
	"strings"

	"github.com/webappsgo/wthr/src/cluster"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

var clusterInstanceID string

func NewClusterInstanceID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	clusterInstanceID = hex.EncodeToString(value)
	return clusterInstanceID, nil
}

func ClusterIdentity(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if key == "" || !cluster.ClusterAPIKeyMatches(r.Context(), database.GetServerStore(), key) {
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.auth.invalid_token"))
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil || cfg == nil {
		RespondError(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", Translate(r, "errors.common.internal_error"))
		return
	}
	store := database.GetServerStore()
	clusterID := ""
	role := "standalone"
	if store != nil && store.IsClusterPrimary() {
		if err := store.QueryRowContext(r.Context(), `SELECT cluster_id FROM srv_config_meta WHERE id = 1`).Scan(&clusterID); err != nil || strings.TrimSpace(clusterID) == "" {
			RespondError(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", Translate(r, "errors.common.internal_error"))
			return
		}
		clusterID = strings.TrimSpace(clusterID)
		role = "member"
	}
	nodeID := strings.TrimSpace(cfg.Server.Cluster.NodeID)
	if nodeID == "" {
		nodeID, _ = os.Hostname()
	}
	primaryURL := ""
	if store != nil && clusterID != "" {
		primaryURL = strings.TrimSpace(cfg.Server.Cluster.PublicURL)
		var primaryNodeID string
		if err := store.QueryRowContext(r.Context(), `SELECT node_id FROM cluster_nodes WHERE state = 'primary' ORDER BY node_id LIMIT 1`).Scan(&primaryNodeID); err == nil {
			if primaryNodeID == nodeID {
				role = "primary"
			}
			var sharedURL string
			if err := store.QueryRowContext(r.Context(), `SELECT public_url FROM server_nodes WHERE node_id = ?`, primaryNodeID).Scan(&sharedURL); err == nil && strings.TrimSpace(sharedURL) != "" {
				primaryURL = strings.TrimSpace(sharedURL)
			}
		}
	}
	joinURL := ""
	if primaryURL != "" {
		joinURL = strings.TrimRight(primaryURL, "/") + "/api/" + cfg.GetAPIVersion() + "/server/" + cfg.GetAdminPath() + "/nodes/join"
	}
	var clusterIDValue *string
	if clusterID != "" {
		clusterIDValue = &clusterID
	}
	RespondSuccess(w, r, "Cluster identity", serverroute.ClusterIdentityResponse{
		InstanceID: clusterInstanceID,
		NodeID:     nodeID,
		ClusterID:  clusterIDValue,
		Role:       role,
		PrimaryURL: primaryURL,
		JoinURL:    joinURL,
	})
}
