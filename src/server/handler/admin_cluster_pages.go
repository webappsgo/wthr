package handler

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/cluster"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/metric"
	"github.com/webappsgo/wthr/src/server/middleware"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

var (
	errClusterNodeIDTooLong      = errors.New("node ID must contain at most 128 characters")
	errClusterNodeIDInvalid      = errors.New("node ID must be a lowercase ASCII slug")
	errClusterNodeIDImmutable    = errors.New("node ID cannot change after joining a cluster")
	errClusterDisplayNameTooLong = errors.New("display name must contain at most 80 characters")
	errClusterDisplayNameControl = errors.New("display name cannot contain control characters")
	errClusterNodeIDAlreadyUsed  = errors.New("node ID is already used by another cluster member")
)

var clusterNodeIdentityMu sync.Mutex

type clusterNodeDatabaseInfo struct {
	Status    string `json:"status"`
	LatencyMS int64  `json:"latency_ms"`
}

type clusterNodeTorInfo struct {
	Status  string `json:"status"`
	Address string `json:"onion_address"`
}

type clusterNodeMetadata struct {
	Version     string                  `json:"version"`
	CommitHash  string                  `json:"commit_hash"`
	SystemInfo  metric.NodeSystemInfo   `json:"system_info"`
	Database    clusterNodeDatabaseInfo `json:"database"`
	Tor         clusterNodeTorInfo      `json:"tor"`
}

type clusterNodePageData struct {
	ID            string              `json:"id"`
	NodeID        string              `json:"-"`
	Name          string              `json:"display_name"`
	Hostname      string              `json:"hostname"`
	PublicURL     string              `json:"public_url"`
	IPAddress     string              `json:"-"`
	Status        string              `json:"status"`
	Version       string              `json:"version"`
	LastHeartbeat time.Time           `json:"last_heartbeat,omitempty"`
	HasHeartbeat  bool                `json:"-"`
	IsCurrent     bool                `json:"is_current"`
	Uptime        string              `json:"uptime"`
	Metadata      clusterNodeMetadata `json:"metadata"`
	JoinedAt      time.Time           `json:"-"`
	HasJoinedAt   bool                `json:"-"`
	UptimeSeconds int64               `json:"-"`
}

// ShowClusterNodesPage renders the current shared cluster membership.
func ShowClusterNodesPage(w http.ResponseWriter, r *http.Request) {
	nodes, err := getClusterNodePageData(r.Context())
	if err != nil {
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", AdminTemplateData(r, map[string]interface{}{
			"title": Translate(r, "admin.cluster_nodes.page_title"),
			"error": Translate(r, "admin.cluster_nodes.error_load"),
		}))
		return
	}
	store := database.GetServerStore()
	clusterEnabled := store != nil && store.IsClusterPrimary()
	clusterKeyConfigured := false
	if clusterEnabled {
		var err error
		clusterKeyConfigured, err = isClusterAPIKeyConfigured(r.Context(), store)
		if err != nil {
			InternalErrorCause(w, r, "load cluster API key state", err)
			return
		}
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_cluster_nodes.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.cluster_nodes.page_title"), "page": "cluster_nodes", "nodes": nodes,
		"cluster_enabled": clusterEnabled, "cluster_api_key_configured": clusterKeyConfigured,
	}))
}

// ShowClusterNodeDetailPage renders safe heartbeat details for one cluster node.
func ShowClusterNodeDetailPage(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "node")
	nodes, err := getClusterNodePageData(r.Context())
	if err != nil {
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", AdminTemplateData(r, map[string]interface{}{
			"title": Translate(r, "admin.cluster_node.page_title_generic"),
			"error": Translate(r, "admin.cluster_node.error_load"),
		}))
		return
	}
	for _, node := range nodes {
		if node.ID == nodeID {
			title := TranslateFormat(r, "admin.cluster_node.page_title", map[string]string{"name": node.Name})
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_cluster_node.tmpl", AdminTemplateData(r, map[string]interface{}{"title": title, "page": "cluster_nodes", "node": node}))
			return
		}
	}
	middleware.RenderHTML(w, r, http.StatusNotFound, "page/error.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.cluster_node.page_title_generic"),
		"error": Translate(r, "admin.cluster_node.error_not_found"),
	}))
}

// ShowClusterNodeSettingsPage renders this node's identity settings.
func ShowClusterNodeSettingsPage(w http.ResponseWriter, r *http.Request) {
	settings, err := currentClusterNodeIdentity()
	if err != nil {
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", AdminTemplateData(r, map[string]interface{}{
			"title": Translate(r, "admin.cluster_settings.page_title"),
			"error": Translate(r, "admin.cluster_settings.error_load"),
		}))
		return
	}
	renderClusterNodeSettingsPage(w, r, http.StatusOK, settings, "")
}

func renderClusterNodeSettingsPage(w http.ResponseWriter, r *http.Request, status int, settings clusterNodeIdentity, errorKey string) {
	_, markerErr := os.Stat(filepath.Join(config.CurrentConfigDir(), ".cluster-joined"))
	if markerErr != nil && !errors.Is(markerErr, os.ErrNotExist) {
		status = http.StatusInternalServerError
		if errorKey == "" {
			errorKey = "admin.cluster_settings.error_load"
		}
	}
	clusterKeyConfigured := false
	store := database.GetServerStore()
	if store == nil {
		status = http.StatusInternalServerError
	} else if store.IsClusterPrimary() {
		var err error
		clusterKeyConfigured, err = isClusterAPIKeyConfigured(r.Context(), store)
		if err != nil {
			status = http.StatusInternalServerError
		}
	}
	_, pendingErr := os.Stat(filepath.Join(config.CurrentConfigDir(), ".cluster-join-pending"))
	pendingMessage := ""
	if pendingErr == nil {
		pendingMessage = Translate(r, "admin.cluster_settings.join_pending")
	} else if !errors.Is(pendingErr, os.ErrNotExist) {
		status = http.StatusInternalServerError
	}
	if status == http.StatusInternalServerError {
		if errorKey == "" {
			errorKey = "admin.cluster_settings.error_load"
		}
	}
	var message string
	if errorKey != "" {
		message = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_cluster_settings.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.cluster_settings.page_title"), "page": "cluster_settings",
		"settings": settings, "saved": status == http.StatusOK && r.URL.Query().Get("saved") == "1", "node_id_locked": markerErr == nil, "join_pending": pendingMessage, "cluster_api_key_configured": clusterKeyConfigured, "error": message,
	}))
}

func isClusterAPIKeyConfigured(ctx context.Context, store *database.Store) (bool, error) {
	var raw string
	err := database.QueryRowContext(ctx, store, database.TimeoutSimpleSelect,
		`SELECT value FROM srv_cluster_state WHERE key = ? AND node_id = ''`, cluster.ClusterAPIKeyState).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var hash string
	if json.Unmarshal([]byte(raw), &hash) != nil {
		hash = raw
	}
	decoded, decodeErr := hex.DecodeString(hash)
	return decodeErr == nil && len(decoded) == 32, nil
}

func renderCurrentClusterNodeSettingsPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	settings, err := currentClusterNodeIdentity()
	if err != nil {
		renderClusterNodeSettingsPage(w, r, http.StatusInternalServerError, clusterNodeIdentity{}, "admin.cluster_settings.error_load")
		return
	}
	renderClusterNodeSettingsPage(w, r, status, settings, errorKey)
}

func UpdateClusterAPIKeyForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderCurrentClusterNodeSettingsPage(w, r, http.StatusBadRequest, "admin.cluster_settings.error_invalid_form")
		return
	}
	if !verifyAdminPassword(r, r.FormValue("password")) {
		logSecurityAudit(r, "cluster.api_key_set_denied", "cluster", "sensitive operation re-prompt failed")
		renderCurrentClusterNodeSettingsPage(w, r, http.StatusForbidden, "errors.admin.admins.current_password_is_incorrect")
		return
	}
	key := r.FormValue("key")
	if err := cluster.ValidateClusterAPIKey(key); err != nil {
		renderCurrentClusterNodeSettingsPage(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	if err := cluster.StoreClusterAPIKey(r.Context(), database.GetServerStore(), key); err != nil {
		renderCurrentClusterNodeSettingsPage(w, r, http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	logSecurityAudit(r, "cluster.api_key_set", "cluster", "")
	http.Redirect(w, r, adminPagePath(r, "/nodes/settings")+"?saved=1", http.StatusSeeOther)
}

func RemoveClusterAPIKeyForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderCurrentClusterNodeSettingsPage(w, r, http.StatusBadRequest, "admin.cluster_settings.error_invalid_form")
		return
	}
	if !verifyAdminPassword(r, r.FormValue("password")) {
		logSecurityAudit(r, "cluster.api_key_removed_denied", "cluster", "sensitive operation re-prompt failed")
		renderCurrentClusterNodeSettingsPage(w, r, http.StatusForbidden, "errors.admin.admins.current_password_is_incorrect")
		return
	}
	if err := cluster.RemoveClusterAPIKey(r.Context(), database.GetServerStore()); err != nil {
		renderCurrentClusterNodeSettingsPage(w, r, http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	logSecurityAudit(r, "cluster.api_key_removed", "cluster", "")
	http.Redirect(w, r, adminPagePath(r, "/nodes/settings")+"?saved=1", http.StatusSeeOther)
}

// UpdateClusterNodeSettings saves node-local identity settings and requires a restart to apply them.
func UpdateClusterNodeSettings(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "admin/admin_cluster_settings.tmpl", AdminTemplateData(r, map[string]interface{}{
			"title": Translate(r, "admin.cluster_settings.page_title"), "page": "cluster_settings",
			"error": Translate(r, "admin.cluster_settings.error_invalid_form"),
		}))
		return
	}
	nodeID, displayName, publicURL := r.FormValue("node_id"), r.FormValue("display_name"), r.FormValue("public_url")
	if err := validateClusterNodeIdentity(nodeID, displayName); err != nil {
		settings := clusterNodeIdentity{NodeID: strings.TrimSpace(nodeID), DisplayName: strings.TrimSpace(displayName), PublicURL: strings.TrimSpace(publicURL)}
		middleware.RenderHTML(w, r, http.StatusBadRequest, "admin/admin_cluster_settings.tmpl", AdminTemplateData(r, map[string]interface{}{
			"title": Translate(r, "admin.cluster_settings.page_title"), "page": "cluster_settings",
			"settings": settings, "error": Translate(r, clusterNodeIdentityErrorKey(err)),
		}))
		return
	}
	if err := cluster.ValidateNodePublicURL(r.Context(), publicURL); err != nil {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "admin/admin_cluster_settings.tmpl", AdminTemplateData(r, map[string]interface{}{
			"title": Translate(r, "admin.cluster_settings.page_title"), "page": "cluster_settings",
			"settings": clusterNodeIdentity{NodeID: strings.TrimSpace(nodeID), DisplayName: strings.TrimSpace(displayName), PublicURL: strings.TrimSpace(publicURL)}, "error": Translate(r, "admin.cluster_settings.error_public_url"),
		}))
		return
	}
	if err := saveClusterNodeIdentity(nodeID, displayName, publicURL); err != nil {
		status := http.StatusInternalServerError
		message := Translate(r, "admin.cluster_settings.error_save")
		if errors.Is(err, errClusterNodeIDAlreadyUsed) {
			status = http.StatusConflict
			message = Translate(r, "admin.cluster_settings.error_node_id_in_use")
		} else if errors.Is(err, errClusterNodeIDImmutable) {
			status = http.StatusConflict
			message = Translate(r, "admin.cluster_settings.error_node_id_immutable")
		}
		middleware.RenderHTML(w, r, status, "admin/admin_cluster_settings.tmpl", AdminTemplateData(r, map[string]interface{}{
			"title": Translate(r, "admin.cluster_settings.page_title"), "page": "cluster_settings",
			"settings": clusterNodeIdentity{NodeID: nodeID, DisplayName: displayName, PublicURL: publicURL}, "error": message,
		}))
		return
	}
	resumePendingJoinAfterNodeSettingsSave()
	http.Redirect(w, r, adminPagePath(r, "/nodes/settings")+"?saved=1", http.StatusSeeOther)
}

func resumePendingJoinAfterNodeSettingsSave() {
	if err := cluster.ResumePendingJoin(config.CurrentConfigDir()); err != nil {
		log.Printf("WARNING: cluster enrollment remains pending after Node Identity settings were saved")
	}
}

func clusterNodeIdentityErrorKey(err error) string {
	switch {
	case errors.Is(err, errClusterNodeIDTooLong):
		return "admin.cluster_settings.error_node_id_too_long"
	case errors.Is(err, errClusterNodeIDInvalid):
		return "admin.cluster_settings.error_node_id_invalid"
	case errors.Is(err, errClusterNodeIDImmutable):
		return "admin.cluster_settings.error_node_id_immutable"
	case errors.Is(err, errClusterDisplayNameTooLong):
		return "admin.cluster_settings.error_display_name_too_long"
	case errors.Is(err, errClusterDisplayNameControl):
		return "admin.cluster_settings.error_display_name_control"
	default:
		return "admin.cluster_settings.error_invalid_form"
	}
}

type clusterNodeIdentity struct {
	NodeID      string `json:"id"`
	DisplayName string `json:"display_name"`
	PublicURL   string `json:"public_url"`
}

func currentClusterNodeIdentity() (clusterNodeIdentity, error) {
	cfg, err := config.CurrentConfig()
	if err != nil {
		return clusterNodeIdentity{}, err
	}
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown"
	}
	nodeID := strings.TrimSpace(cfg.Server.Cluster.NodeID)
	if nodeID == "" {
		nodeID = cluster.DefaultNodeID(hostname)
		if err := config.WriteSetting("server.cluster.node_id", nodeID); err != nil {
			return clusterNodeIdentity{}, err
		}
		cfg.Server.Cluster.NodeID = nodeID
	}
	displayName := strings.TrimSpace(cfg.Server.Cluster.DisplayName)
	if displayName == "" {
		displayName = hostname
		if len([]rune(displayName)) > 80 {
			displayName = string([]rune(displayName)[:80])
		}
		if err := config.WriteSetting("server.cluster.display_name", displayName); err != nil {
			return clusterNodeIdentity{}, err
		}
		cfg.Server.Cluster.DisplayName = displayName
	}
	publicURL := strings.TrimSpace(cfg.Server.Cluster.PublicURL)
	if publicURL == "" {
		fqdn := cfg.Server.FQDN
		if strings.TrimSpace(fqdn) == "" {
			fqdn = hostname
		}
		publicURL = cluster.DefaultNodePublicURL(fqdn)
	}
	return clusterNodeIdentity{NodeID: nodeID, DisplayName: displayName, PublicURL: publicURL}, nil
}

func validateClusterNodeIdentity(nodeID, displayName string) error {
	nodeID = strings.TrimSpace(nodeID)
	displayName = strings.TrimSpace(displayName)
	if len(nodeID) > 63 {
		return errClusterNodeIDTooLong
	}
	if !cluster.IsValidNodeID(nodeID) {
		return errClusterNodeIDInvalid
	}
	if len([]rune(displayName)) == 0 || len([]rune(displayName)) > 80 {
		return errClusterDisplayNameTooLong
	}
	for _, char := range displayName {
		if unicode.IsControl(char) {
			return errClusterDisplayNameControl
		}
	}
	return nil
}

func saveClusterNodeIdentity(nodeID, displayName, publicURL string) error {
	clusterNodeIdentityMu.Lock()
	defer clusterNodeIdentityMu.Unlock()
	candidate := strings.TrimSpace(nodeID)
	if candidate == "" {
		current, err := currentClusterNodeIdentity()
		if err != nil {
			return err
		}
		candidate = current.NodeID
	}
	current, err := currentClusterNodeIdentity()
	if err != nil {
		return err
	}
	_, markerErr := os.Stat(filepath.Join(config.CurrentConfigDir(), ".cluster-joined"))
	joined := markerErr == nil
	if markerErr != nil && !os.IsNotExist(markerErr) {
		return fmt.Errorf("inspect cluster enrollment state: %w", markerErr)
	}
	if joined && candidate != current.NodeID {
		return errClusterNodeIDImmutable
	}
	if !joined && candidate != current.NodeID {
		var count int
		store := database.GetServerStore()
		if store == nil || !store.IsClusterPrimary() {
			count = 0
		} else if err := database.QueryRowContext(context.Background(), store, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM srv_nodes WHERE id = ?`, candidate).Scan(&count); err != nil {
			return fmt.Errorf("check cluster node ID: %w", err)
		}
		if count > 0 {
			return errClusterNodeIDAlreadyUsed
		}
	}
	previous, err := config.LoadConfig()
	if err != nil {
		return err
	}
	updated := *previous
	updated.Server.Cluster.NodeID = candidate
	updated.Server.Cluster.DisplayName = strings.TrimSpace(displayName)
	updated.Server.Cluster.PublicURL = strings.TrimSpace(publicURL)
	if err := config.SaveConfig(&updated); err != nil {
		return err
	}
	if joined {
		store := database.GetServerStore()
		if store == nil {
			_ = config.SaveConfig(previous)
			config.SetGlobalConfig(previous)
			return errors.New("cluster database is unavailable")
		}
		if err := store.Write(context.Background(), func(tx *sql.Tx) error {
			result, err := tx.Exec(`UPDATE srv_nodes SET display_name = ?, public_url = ? WHERE id = ?`, updated.Server.Cluster.DisplayName, updated.Server.Cluster.PublicURL, candidate)
			if err != nil {
				return err
			}
			count, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if count != 1 {
				return sql.ErrNoRows
			}
			return nil
		}); err != nil {
			rollbackErr := config.SaveConfig(previous)
			config.SetGlobalConfig(previous)
			return errors.Join(err, rollbackErr)
		}
	}
	config.SetGlobalConfig(&updated)
	return nil
}

func getClusterNodePageData(ctx context.Context) ([]clusterNodePageData, error) {
	store := database.GetServerStore()
	rows, err := database.QueryContext(ctx, store, database.TimeoutSimpleSelect, `SELECT id, hostname, COALESCE(ip_address, ''), COALESCE(display_name, ''), COALESCE(public_url, ''), COALESCE(status, ''), last_heartbeat, COALESCE(version, ''), COALESCE(commit_hash, ''), COALESCE(system_info, ''), joined_at, COALESCE(uptime_seconds, 0) FROM srv_nodes ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("query cluster nodes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	nodes := make([]clusterNodePageData, 0)
	identity, _ := currentClusterNodeIdentity()
	now := time.Now().UTC()
	for rows.Next() {
		var node clusterNodePageData
		var heartbeat, rawMetadata, joinedAt interface{}
		if err := rows.Scan(&node.ID, &node.Hostname, &node.IPAddress, &node.Name, &node.PublicURL, &node.Status, &heartbeat, &node.Metadata.Version, &node.Metadata.CommitHash, &rawMetadata, &joinedAt, &node.UptimeSeconds); err != nil {
			return nil, fmt.Errorf("scan cluster node: %w", err)
		}
		node.NodeID = node.ID
		if parsed, ok := dbtime.ParseStoredTimestamp(heartbeat); ok {
			node.LastHeartbeat = parsed
			node.HasHeartbeat = true
			age := now.Sub(parsed)
			switch {
			case age < 90*time.Second:
				node.Status = "healthy"
			case age < 5*time.Minute:
				node.Status = "degraded"
			default:
				node.Status = "offline"
			}
		} else {
			node.Status = "offline"
		}
		if parsed, ok := dbtime.ParseStoredTimestamp(joinedAt); ok {
			node.JoinedAt = parsed
			node.HasJoinedAt = true
		}
		if raw, ok := rawMetadata.([]byte); ok {
			rawMetadata = string(raw)
		}
		if raw, ok := rawMetadata.(string); ok && strings.TrimSpace(raw) != "" {
			var heartbeatData struct {
				SystemInfo json.RawMessage          `json:"system_info"`
				Database   clusterNodeDatabaseInfo `json:"database"`
				Tor        clusterNodeTorInfo      `json:"tor"`
			}
			if err := json.Unmarshal([]byte(raw), &heartbeatData); err != nil {
				return nil, fmt.Errorf("decode cluster node metadata: %w", err)
			}
			systemInfo := heartbeatData.SystemInfo
			if len(systemInfo) == 0 {
				systemInfo = json.RawMessage(raw)
			}
			if err := json.Unmarshal(systemInfo, &node.Metadata.SystemInfo); err != nil {
				return nil, fmt.Errorf("decode cluster node system info: %w", err)
			}
			node.Metadata.Database = heartbeatData.Database
			node.Metadata.Tor = heartbeatData.Tor
		}
		node.Name = strings.TrimSpace(node.Name)
		if node.Name == "" {
			node.Name = node.Hostname
		}
		node.IsCurrent = node.ID == identity.NodeID
		if node.UptimeSeconds > 0 {
			node.Uptime = (time.Duration(node.UptimeSeconds) * time.Second).String()
		}
		if node.Uptime == "" {
			node.Uptime = "Unknown"
		}
		nodes = append(nodes, node)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cluster nodes: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close cluster nodes: %w", err)
	}
	return nodes, nil
}

// ListClusterNodesAPI returns the shared cluster node list to admin tokens.
func ListClusterNodesAPI(w http.ResponseWriter, r *http.Request) {
	nodes, err := getClusterNodePageData(r.Context())
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "CLUSTER_NODES_FAILED", Translate(r, "admin.cluster_nodes.error_load"))
		return
	}
	items := make([]serverroute.ClusterNodeData, 0, len(nodes))
	for _, node := range nodes {
		items = append(items, clusterNodeAPIData(node))
	}
	RespondSuccess(w, r, Translate(r, "admin.cluster_nodes.title"), serverroute.ClusterNodeListResponse{Nodes: items})
}

// GetClusterNodeAPI returns one node's heartbeat details.
func GetClusterNodeAPI(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "node")
	nodes, err := getClusterNodePageData(r.Context())
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "CLUSTER_NODE_FAILED", Translate(r, "admin.cluster_node.error_load"))
		return
	}
	for _, node := range nodes {
		if node.ID == nodeID {
			RespondSuccess(w, r, Translate(r, "admin.cluster_node.page_title_generic"), serverroute.ClusterNodeDetailResponse{Node: clusterNodeDetailAPIData(node)})
			return
		}
	}
	RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "admin.cluster_node.error_not_found"))
}

// GetClusterNodeSettingsAPI returns the current node's identity settings.
func GetClusterNodeSettingsAPI(w http.ResponseWriter, r *http.Request) {
	settings, err := currentClusterNodeIdentity()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "NODE_SETTINGS_FAILED", Translate(r, "admin.cluster_settings.error_load"))
		return
	}
	RespondSuccess(w, r, Translate(r, "admin.cluster_settings.page_title"), serverroute.ClusterNodeSettingsResponse{ID: settings.NodeID, DisplayName: settings.DisplayName, PublicURL: settings.PublicURL})
}

// UpdateClusterNodeSettingsAPI updates this node's identity and local cluster registry.
func UpdateClusterNodeSettingsAPI(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var request serverroute.ClusterNodeSettingsRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_BODY", Translate(r, "admin.cluster_settings.error_invalid_form"))
		return
	}
	settings := clusterNodeIdentity{NodeID: request.ID, DisplayName: request.DisplayName, PublicURL: request.PublicURL}
	if strings.TrimSpace(settings.NodeID) == "" {
		current, err := currentClusterNodeIdentity()
		if err != nil {
			RespondError(w, r, http.StatusInternalServerError, "NODE_SETTINGS_FAILED", Translate(r, "admin.cluster_settings.error_load"))
			return
		}
		settings.NodeID = current.NodeID
	}
	if err := validateClusterNodeIdentity(settings.NodeID, settings.DisplayName); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_SETTINGS", Translate(r, clusterNodeIdentityErrorKey(err)))
		return
	}
	if err := cluster.ValidateNodePublicURL(r.Context(), settings.PublicURL); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_PUBLIC_URL", Translate(r, "admin.cluster_settings.error_public_url"))
		return
	}
	if err := saveClusterNodeIdentity(settings.NodeID, settings.DisplayName, settings.PublicURL); err != nil {
		if errors.Is(err, errClusterNodeIDAlreadyUsed) {
			RespondError(w, r, http.StatusConflict, "NODE_ID_IN_USE", Translate(r, "admin.cluster_settings.error_node_id_in_use"))
			return
		}
		if errors.Is(err, errClusterNodeIDImmutable) {
			RespondError(w, r, http.StatusConflict, "NODE_ID_IMMUTABLE", Translate(r, "admin.cluster_settings.error_node_id_immutable"))
			return
		}
		RespondError(w, r, http.StatusInternalServerError, "NODE_SETTINGS_FAILED", Translate(r, "admin.cluster_settings.error_save"))
		return
	}
	resumePendingJoinAfterNodeSettingsSave()
	current, _ := currentClusterNodeIdentity()
	RespondSuccess(w, r, Translate(r, "admin.cluster_settings.saved"), serverroute.ClusterNodeSettingsResponse{ID: current.NodeID, DisplayName: current.DisplayName, PublicURL: current.PublicURL})
}

func clusterNodeAPIData(node clusterNodePageData) serverroute.ClusterNodeData {
	var heartbeat, joined *time.Time
	if node.HasHeartbeat {
		value := node.LastHeartbeat.UTC()
		heartbeat = &value
	}
	if node.HasJoinedAt {
		value := node.JoinedAt.UTC()
		joined = &value
	}
	return serverroute.ClusterNodeData{
		ID: node.NodeID, DisplayName: node.Name, PublicURL: node.PublicURL, Hostname: node.Hostname,
		Version: node.Metadata.Version, CommitHash: node.Metadata.CommitHash, Status: node.Status,
		LastHeartbeat: heartbeat, JoinedAt: joined,
	}
}

func clusterNodeDetailAPIData(node clusterNodePageData) serverroute.ClusterNodeDetailData {
	base := clusterNodeAPIData(node)
	var latency *int64
	var address *string
	databaseStatus := node.Metadata.Database.Status
	torStatus := node.Metadata.Tor.Status
	if node.HasHeartbeat {
		latencyValue := node.Metadata.Database.LatencyMS
		latency = &latencyValue
		if value := strings.TrimSpace(node.Metadata.Tor.Address); value != "" {
			address = &value
		}
	} else {
		databaseStatus = "degraded"
		torStatus = "unavailable"
	}
	if databaseStatus == "" {
		databaseStatus = "unavailable"
	}
	if torStatus == "" {
		torStatus = "unavailable"
	}
	return serverroute.ClusterNodeDetailData{
		ClusterNodeData: base,
		System: serverroute.ClusterNodeSystemData{
			CPUPercent:       node.Metadata.SystemInfo.CPUUsagePercent,
			MemoryUsedBytes:  node.Metadata.SystemInfo.MemoryUsedBytes,
			MemoryTotalBytes: node.Metadata.SystemInfo.MemoryTotalBytes,
			DiskUsedBytes:    node.Metadata.SystemInfo.DiskUsedBytes,
			DiskTotalBytes:   node.Metadata.SystemInfo.DiskTotalBytes,
		},
		Database: serverroute.ClusterNodeDatabaseData{Status: databaseStatus, LatencyMS: latency},
		Tor:      serverroute.ClusterNodeTorData{Status: torStatus, Address: address},
	}
}
