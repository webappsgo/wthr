package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/cluster"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// ShowClusterAddPage renders the one-time join token form for an existing node.
func ShowClusterAddPage(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.CurrentConfig()
	if err != nil {
		renderClusterAddError(w, r, http.StatusInternalServerError, "Could not load local server configuration.")
		return
	}
	remoteDatabase := database.RemoteDatabaseConfigured()
	clusterDatabase := clusterDatabaseAvailable()
	sharedCache := cfg != nil && (strings.EqualFold(cfg.Server.Cache.Type, "valkey") || strings.EqualFold(cfg.Server.Cache.Type, "redis"))
	data := map[string]interface{}{
		"title":              Translate(r, "admin.pages.add_cluster_node_admin"),
		"page":               "server-cluster-add",
		"cluster_enabled":    database.GetServerStore().IsClusterPrimary(),
		"remote_database":    remoteDatabase,
		"shared_cache":       sharedCache,
		"needs_conversion":   !clusterDatabase || !sharedCache,
		"primary_url":        util.BuildURL(r, ""),
		"primary_admin_path": config.DefaultAdminPath,
		"join_complete":      r.URL.Query().Get("joined") == "1",
		"restart_required":   r.URL.Query().Get("joined") == "1" || r.URL.Query().Get("restart") == "1",
	}
	if cfg != nil {
		data["primary_admin_path"] = cfg.GetAdminPath()
	}
	if cookie, err := r.Cookie("cluster_join_token"); err == nil && cookie.Value != "" {
		data["join_token"] = cookie.Value
		w.Header().Set("Cache-Control", "no-store")
	}
	if cookie, err := r.Cookie("cluster_join_token_expires"); err == nil && cookie.Value != "" {
		data["expires_at"] = cookie.Value
	}
	clearClusterJoinTokenCookie(w, r)
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_cluster_add.tmpl", AdminTemplateData(r, data))
}

// JoinExistingClusterForm enrolls this node in a cluster using its own
// versioned API route and the primary node's configurable admin path.
func JoinExistingClusterForm(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	if err := r.ParseForm(); err != nil {
		renderClusterAddError(w, r, http.StatusBadRequest, "Invalid form data")
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil || cfg == nil {
		renderClusterAddError(w, r, http.StatusInternalServerError, "Could not load local server configuration.")
		return
	}
	primaryURL := strings.TrimRight(strings.TrimSpace(r.FormValue("primary_url")), "/")
	primaryAdminPath := strings.Trim(strings.TrimSpace(r.FormValue("primary_admin_path")), "/")
	if primaryAdminPath == "" {
		primaryAdminPath = config.DefaultAdminPath
	}
	if !config.IsValidAdminPath(primaryAdminPath) {
		renderClusterAddError(w, r, http.StatusUnprocessableEntity, "Enter a valid primary admin path.")
		return
	}
	base, err := url.ParseRequestURI(primaryURL)
	if err != nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		renderClusterAddError(w, r, http.StatusUnprocessableEntity, "Enter a valid primary server URL.")
		return
	}
	endpoint := strings.TrimRight(primaryURL, "/") + "/api/" + url.PathEscape(cfg.GetAPIVersion()) + "/server/" + url.PathEscape(primaryAdminPath) + "/nodes/join"
	paths, err := util.GetDirectoryPaths()
	if err == nil {
		err = cluster.JoinFromDetails(paths.Config, paths.Log, endpoint, r.FormValue("join_token"))
	}
	if err != nil {
		renderClusterAddError(w, r, http.StatusBadGateway, "Cluster enrollment failed. Check the primary URL, matching version, token, and this node's public URL.")
		return
	}
	http.Redirect(w, r, adminPagePath(r, "/nodes/add")+"?joined=1", http.StatusSeeOther)
}

// EnableClusterMode validates shared endpoints, migrates the local databases,
// prepares cluster metadata and issues the first one-time join token.
func EnableClusterMode(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if err := r.ParseForm(); err != nil {
		renderClusterAddError(w, r, http.StatusBadRequest, "Invalid form data")
		return
	}
	databaseURL := strings.TrimSpace(r.FormValue("database_url"))
	cacheURL := strings.TrimSpace(r.FormValue("cache_url"))
	hostname, hostErr := cluster.NormalizeJoinHostname(r.FormValue("hostname"))
	label := strings.TrimSpace(r.FormValue("label"))
	if hostErr != nil || len([]rune(label)) > 80 {
		renderClusterAddError(w, r, http.StatusUnprocessableEntity, "Enter a valid hostname and a label of at most 80 characters.")
		return
	}
	existingRemote := database.RemoteDatabaseConfigured()
	if existingRemote && database.GetServerStore() != nil && strings.EqualFold(database.GetServerStore().Dialect(), "libsql") {
		renderClusterAddError(w, r, http.StatusConflict, "A libSQL database is supported for Single Instance mode and cannot be converted to cluster mode without migrating its data to PostgreSQL or MySQL.")
		return
	}
	dbParts, err := database.ParseConnectionString(databaseURL)
	if databaseURL != "" || !existingRemote {
		if err != nil || (dbParts.Type != "postgres" && dbParts.Type != "mysql") {
			renderClusterAddError(w, r, http.StatusBadRequest, "Enter a valid PostgreSQL or MySQL connection URL.")
			return
		}
	}
	cacheParsed, err := url.Parse(cacheURL)
	if err != nil || cacheParsed.Hostname() == "" || (cacheParsed.Scheme != "redis" && cacheParsed.Scheme != "rediss" && cacheParsed.Scheme != "valkey") {
		renderClusterAddError(w, r, http.StatusBadRequest, "Enter a valid Valkey or Redis connection URL.")
		return
	}
	keys := []string{"server.database.driver", "server.database.url", "server.cache.type", "server.cache.url"}
	saved := make(map[string]settingSnapshot, len(keys))
	for _, key := range keys {
		value, exists, readErr := config.ReadSetting(key)
		if readErr != nil {
			renderClusterAddError(w, r, http.StatusInternalServerError, "Could not read current configuration.")
			return
		}
		saved[key] = settingSnapshot{value: value, exists: exists}
	}
	restore := func() {
		for _, key := range keys {
			_ = config.DeleteSyncedSetting(key)
			snapshot := saved[key]
			if snapshot.exists {
				_ = config.WriteSetting(key, snapshot.value)
			}
		}
	}
	settings := []struct {
		key   string
		value any
	}{{"server.cache.type", cacheTypeForURL(cacheParsed.Scheme)}, {"server.cache.url", cacheURL}}
	if databaseURL != "" {
		settings = append(settings, struct {
			key   string
			value any
		}{"server.database.driver", dbParts.Type}, struct {
			key   string
			value any
		}{"server.database.url", databaseURL})
	}
	for _, setting := range settings {
		if err := config.WriteSetting(setting.key, setting.value); err != nil {
			restore()
			renderClusterAddError(w, r, http.StatusInternalServerError, "Could not save cluster configuration.")
			return
		}
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		restore()
		renderClusterAddError(w, r, http.StatusBadRequest, "Cluster configuration is invalid.")
		return
	}
	cache := service.NewCacheManager(cfg.Server.Cache)
	if !cache.IsEnabled() {
		_ = cache.Close()
		restore()
		renderClusterAddError(w, r, http.StatusServiceUnavailable, "Could not connect to the shared cache.")
		return
	}
	_ = cache.Close()
	paths, err := util.GetDirectoryPaths()
	if err != nil {
		restore()
		renderClusterAddError(w, r, http.StatusInternalServerError, "Could not resolve application directories.")
		return
	}
	remoteDB := database.GetServerStore()
	var temporaryRemote *database.DualDB
	if !existingRemote {
		temporaryRemote, err = database.InitDualDB(paths.Data)
		if err != nil {
			restore()
			renderClusterAddError(w, r, http.StatusServiceUnavailable, "Could not connect to the shared database or migrate local data.")
			return
		}
		remoteDB = temporaryRemote.GetServerStore()
	}
	nodeID, _ := os.Hostname()
	if err := cluster.PrepareClusterDatabase(remoteDB, nodeID, ""); err != nil {
		if temporaryRemote != nil {
			_ = temporaryRemote.Close()
		}
		restore()
		renderClusterAddError(w, r, http.StatusInternalServerError, "Could not prepare cluster metadata.")
		return
	}
	token, expires, err := cluster.CreateJoinToken(r.Context(), remoteDB, AdminUsername(r), hostname, label)
	if temporaryRemote != nil {
		_ = temporaryRemote.Close()
	}
	if err != nil {
		restore()
		renderClusterAddError(w, r, http.StatusInternalServerError, "Could not create the join token.")
		return
	}
	setClusterJoinTokenCookie(w, r, token, expires)
	http.Redirect(w, r, adminPagePath(r, "/nodes/add")+"?restart=1", http.StatusSeeOther)
}

type settingSnapshot struct {
	value  any
	exists bool
}

func cacheTypeForURL(scheme string) string {
	if scheme == "valkey" {
		return "valkey"
	}
	return "redis"
}

func renderClusterAddError(w http.ResponseWriter, r *http.Request, status int, message string) {
	cfg, configErr := config.CurrentConfig()
	if configErr != nil {
		status = http.StatusInternalServerError
		message = "Could not load local server configuration."
	}
	remoteDatabase := database.RemoteDatabaseConfigured()
	sharedCache := cfg != nil && (strings.EqualFold(cfg.Server.Cache.Type, "valkey") || strings.EqualFold(cfg.Server.Cache.Type, "redis"))
	messageKey := "errors.common.internal_error"
	switch message {
	case "Invalid form data":
		messageKey = "errors.setup.invalid_form_data"
	case "Enter a valid primary admin path.":
		messageKey = "admin.cluster_add.error_admin_path"
	case "Enter a valid primary server URL.":
		messageKey = "admin.cluster_add.error_primary_url"
	case "Cluster enrollment failed. Check the primary URL, matching version, token, and this node's public URL.":
		messageKey = "admin.cluster_add.error_enrollment"
	case "Enter a valid hostname and a label of at most 80 characters.":
		messageKey = "admin.cluster_add.error_hostname_label"
	case "A libSQL database is supported for Single Instance mode and cannot be converted to cluster mode without migrating its data to PostgreSQL or MySQL.":
		messageKey = "admin.cluster_add.error_libsql_conversion"
	case "Enter a valid PostgreSQL or MySQL connection URL.":
		messageKey = "admin.cluster_add.error_database_url"
	case "Enter a valid Valkey or Redis connection URL.":
		messageKey = "admin.cluster_add.error_cache_url"
	case "Cluster configuration is invalid.":
		messageKey = "admin.cluster_add.error_configuration"
	case "Could not connect to the shared cache.", "Could not connect to the shared database or migrate local data.", "A shared PostgreSQL or MySQL database and Valkey or Redis cache are required before a node can join.":
		messageKey = "admin.cluster_add.error_shared_services"
	}
	store := database.GetServerStore()
	middleware.RenderHTML(w, r, status, "admin/admin_cluster_add.tmpl", AdminTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.add_cluster_node_admin"), "page": "server-cluster-add", "error": Translate(r, messageKey), "cluster_enabled": store != nil && store.IsClusterPrimary(), "remote_database": remoteDatabase, "shared_cache": sharedCache, "needs_conversion": !clusterDatabaseAvailable() || !sharedCache}))
}

func clusterDatabaseAvailable() bool {
	store := database.GetServerStore()
	return store != nil && isClusterDatabaseDialect(store.Dialect())
}

func isClusterDatabaseDialect(dialect string) bool {
	switch strings.ToLower(strings.TrimSpace(dialect)) {
	case "postgres", "mysql", "mariadb":
		return true
	default:
		return false
	}
}

// ShowClusterRemovePage confirms removal of this node only.
func ShowClusterRemovePage(w http.ResponseWriter, r *http.Request) {
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_cluster_remove.tmpl", AdminTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.remove_this_node_admin"), "page": "server-cluster-remove"}))
}

// LeaveClusterForm removes this node from shared membership and configures its next startup as standalone.
func LeaveClusterForm(w http.ResponseWriter, r *http.Request) {
	paths, err := util.GetDirectoryPaths()
	if err == nil {
		nodeID := hostnameOrEmpty()
		err = cluster.LeaveCluster(r.Context(), database.GetServerStore(), paths.Data, paths.Config, nodeID)
		if err == nil {
			err = logClusterNodeRemoval(paths.Log, nodeID)
		}
	}
	if err != nil {
		renderClusterRemoveFailure(w, r, http.StatusInternalServerError)
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_cluster_remove.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.cluster_remove.title"), "page": "server-cluster-remove", "removed": true,
	}))
}

func renderClusterRemoveFailure(w http.ResponseWriter, r *http.Request, status int) {
	middleware.RenderHTML(w, r, status, "admin/admin_cluster_remove.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.cluster_remove.title"), "page": "server-cluster-remove",
		"error": Translate(r, "admin.cluster_remove.error"),
	}))
}

func LeaveClusterAPI(w http.ResponseWriter, r *http.Request) {
	paths, err := util.GetDirectoryPaths()
	if err == nil {
		nodeID := hostnameOrEmpty()
		err = cluster.LeaveCluster(r.Context(), database.GetServerStore(), paths.Data, paths.Config, nodeID)
		if err == nil {
			err = logClusterNodeRemoval(paths.Log, nodeID)
		}
	}
	if err != nil {
		RespondErrorCause(w, r, http.StatusConflict, "CLUSTER_LEAVE_FAILED", "leave cluster", err)
		return
	}
	RespondSuccess(w, r, "This node was removed from the cluster; restart to create fresh local databases", serverroute.ClusterLeaveResponse{RestartRequired: true})
}

// SetClusterAPIKeyAPI stores only the hash of the global automation credential.
func SetClusterAPIKeyAPI(w http.ResponseWriter, r *http.Request) {
	var input serverroute.ClusterAPIKeyRequest
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.validation_failed"))
		return
	}
	if err := cluster.ValidateClusterAPIKey(input.Key); err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", Translate(r, "errors.validation_failed"))
		return
	}
	if err := cluster.StoreClusterAPIKey(r.Context(), database.GetServerStore(), input.Key); err != nil {
		RespondErrorCause(w, r, http.StatusInternalServerError, "PERSISTENCE_ERROR", "store cluster API key", err)
		return
	}
	logSecurityAudit(r, "cluster.api_key_set", "cluster", "")
	RespondSuccess(w, r, "Cluster API key saved")
}

// RemoveClusterAPIKeyAPI removes the global automation credential.
func RemoveClusterAPIKeyAPI(w http.ResponseWriter, r *http.Request) {
	if err := cluster.RemoveClusterAPIKey(r.Context(), database.GetServerStore()); err != nil {
		RespondErrorCause(w, r, http.StatusInternalServerError, "PERSISTENCE_ERROR", "remove cluster API key", err)
		return
	}
	logSecurityAudit(r, "cluster.api_key_removed", "cluster", "")
	RespondSuccess(w, r, "Cluster API key removed")
}

func logClusterNodeRemoval(logDir, nodeID string) error {
	audit, err := service.NewAuditLogger(logDir)
	if err != nil {
		return fmt.Errorf("open local cluster audit log: %w", err)
	}
	logErr := audit.LogSuccess("cluster.node_removed", "cluster", "node", nodeID, "", map[string]interface{}{"node_id": nodeID})
	closeErr := audit.Close()
	return errors.Join(logErr, closeErr)
}

func hostnameOrEmpty() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return name
}

// GenerateClusterJoinTokenForm creates a one-time token and displays it once.
func GenerateClusterJoinTokenForm(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	if err := r.ParseForm(); err != nil {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "admin/admin_cluster_add.tmpl", AdminTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.add_cluster_node_admin"), "page": "server-cluster-add", "error": Translate(r, "errors.setup.invalid_form_data")}))
		return
	}
	createClusterJoinTokenPage(w, r)
}

func createClusterJoinTokenPage(w http.ResponseWriter, r *http.Request) {
	db := database.GetServerStore()
	hostname, hostErr := cluster.NormalizeJoinHostname(r.FormValue("hostname"))
	label := strings.TrimSpace(r.FormValue("label"))
	if hostErr != nil || len([]rune(label)) > 80 {
		renderClusterAddError(w, r, http.StatusUnprocessableEntity, "Enter a valid hostname and a label of at most 80 characters.")
		return
	}
	token, expires, err := cluster.CreateJoinToken(r.Context(), db, AdminUsername(r), hostname, label)
	if err != nil {
		renderClusterAddError(w, r, http.StatusServiceUnavailable, "A shared PostgreSQL or MySQL database and Valkey or Redis cache are required before a node can join.")
		return
	}
	setClusterJoinTokenCookie(w, r, token, expires)
	http.Redirect(w, r, adminPagePath(r, "/nodes/add"), http.StatusSeeOther)
}

func setClusterJoinTokenCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	path := adminPagePath(r, "/nodes/add")
	http.SetCookie(w, &http.Cookie{Name: "cluster_join_token", Value: token, Path: path, MaxAge: 60, Secure: util.TrustedIsHTTPS(r), HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "cluster_join_token_expires", Value: expires.UTC().Format(time.RFC3339), Path: path, MaxAge: 60, Secure: util.TrustedIsHTTPS(r), HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func clearClusterJoinTokenCookie(w http.ResponseWriter, r *http.Request) {
	path := adminPagePath(r, "/nodes/add")
	for _, name := range []string{"cluster_join_token", "cluster_join_token_expires"} {
		if _, err := r.Cookie(name); err == nil {
			http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: path, MaxAge: -1, Secure: util.TrustedIsHTTPS(r), HttpOnly: true, SameSite: http.SameSiteLaxMode})
		}
	}
}

// GenerateClusterJoinTokenAPI issues a one-time token to an authenticated admin.
func GenerateClusterJoinTokenAPI(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var request serverroute.ClusterJoinTokenRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_BODY", Translate(r, "errors.validation_failed"))
		return
	}
	hostname, err := cluster.NormalizeJoinHostname(request.Hostname)
	if err != nil || len([]rune(strings.TrimSpace(request.Label))) > 80 {
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_HOSTNAME", Translate(r, "errors.validation_failed"))
		return
	}
	label := strings.TrimSpace(request.Label)
	token, expires, err := cluster.CreateJoinToken(r.Context(), database.GetServerStore(), AdminUsername(r), hostname, label)
	if err != nil {
		RespondError(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", Translate(r, "errors.common.internal_error"))
		return
	}
	RespondCreated(w, r, "", "", serverroute.ClusterJoinTokenResponse{Token: token, Hostname: hostname, Label: label, ExpiresAt: expires.UTC()})
}
