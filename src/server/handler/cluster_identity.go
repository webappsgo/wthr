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
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required")
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil || cfg == nil {
		RespondError(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Cluster identity is unavailable")
		return
	}
	clusterID := strings.TrimSpace(cfg.Server.Cluster.ID)
	role := "standalone"
	if clusterID != "" {
		role = "member"
	}
	nodeID := strings.TrimSpace(cfg.Server.Cluster.NodeID)
	if nodeID == "" {
		nodeID, _ = os.Hostname()
	}
	primaryURL := strings.TrimSpace(cfg.Server.Cluster.PublicURL)
	if store := database.GetServerStore(); store != nil && clusterID != "" {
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
	RespondSuccess(w, r, "Cluster identity", map[string]interface{}{
		"instance_id": clusterInstanceID,
		"node_id":     nodeID,
		"cluster_id":  nullableClusterID(clusterID),
		"role":        role,
		"primary_url": primaryURL,
		"join_url":    joinURL,
	})
}

func nullableClusterID(value string) interface{} {
	if value == "" {
		return nil
	}
	return value
}
