package cluster

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/secret"
	"github.com/webappsgo/wthr/src/server/metric"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

var learnedCORSHostsLoader func(context.Context, *database.Store) error

// SetLearnedCORSHostsLoader installs the optional server middleware loader.
func SetLearnedCORSHostsLoader(loader func(context.Context, *database.Store) error) {
	learnedCORSHostsLoader = loader
}

// The timestamp helpers below are thin aliases over src/common/dbtime, the
// project's single source of truth for SQL timestamp formatting, parsing and
// comparison. dbtime imports only the standard library, so this package shares
// that code with model and scheduler without any import cycle.

// sqlTimestampLayout is the canonical "YYYY-MM-DD HH:MM:SS" layout SQLite's
// CURRENT_TIMESTAMP emits and that PostgreSQL/MySQL accept as a timestamp
// literal. Heartbeats are computed in Go, converted to UTC and formatted with
// this layout so every producer of cluster_nodes.last_heartbeat agrees on one
// zone and one layout.
const sqlTimestampLayout = dbtime.SQLTimestampLayout

// heartbeatDegradedThreshold is AI.md requirements's 90-second (3 missed heartbeats)
// window after which a node stops counting as healthy.
const heartbeatDegradedThreshold = 90 * time.Second

// updateChunkSize caps how many node IDs one UPDATE statement binds, keeping the
// statement well inside every driver's bind-parameter limit.
const updateChunkSize = 500
const deletedConfigSentinel = `"__wthr_config_deleted__"`
const clusterAssetPrefix = "__wthr_asset_v1__:"

type staleClusterNode struct{ id, heartbeat string }

// parseStoredTimestamp converts a value scanned from a TIMESTAMP column into a
// UTC time.Time, reporting false for NULL and for layouts the project never
// writes so an unrecognised value can never mark a live node unhealthy.
func parseStoredTimestamp(value interface{}) (time.Time, bool) {
	return dbtime.ParseStoredTimestamp(value)
}

// PruneStaleNodes removes members whose last heartbeat exceeds the configured
// shared retention period. It only acts when this node is the recorded primary.
func PruneStaleNodes(ctx context.Context, nodeID string) error {
	store := database.GetServerStore()
	if store == nil || !store.IsClusterPrimary() {
		return nil
	}
	var primaryID string
	if err := database.QueryRowContext(ctx, store, database.TimeoutSimpleSelect, `SELECT node_id FROM cluster_nodes WHERE state = 'primary'`).Scan(&primaryID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if primaryID != nodeID {
		return nil
	}
	threshold := config.ClusterPruneAfter()
	if threshold == 0 {
		return nil
	}
	cutoff := time.Now().UTC().Add(-threshold)
	rows, err := database.QueryContext(ctx, store, database.TimeoutSimpleSelect, `SELECT node_id, last_heartbeat FROM cluster_nodes WHERE node_id <> ?`, nodeID)
	if err != nil {
		return err
	}
	var stale []staleClusterNode
	for rows.Next() {
		var node staleClusterNode
		if err := rows.Scan(&node.id, &node.heartbeat); err != nil {
			return errors.Join(err, rows.Close())
		}
		stamp, ok := parseStoredTimestamp(node.heartbeat)
		if ok && stamp.Before(cutoff) {
			stale = append(stale, node)
		}
	}
	if err := rows.Err(); err != nil {
		return errors.Join(err, rows.Close())
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, node := range stale {
		removed, err := pruneNode(ctx, store, node, cutoff, threshold)
		if err != nil {
			return err
		}
		if !removed {
			continue
		}
		paths, err := util.GetDirectoryPaths()
		if err != nil {
			return err
		}
		logger, err := service.NewAuditLogger(paths.Log)
		if err != nil {
			return err
		}
		err = logger.Log(service.AuditEvent{Event: "cluster.node_pruned", Category: "configuration", Actor: service.Actor{Type: "system", ID: "cluster_prune"}, NodeID: node.id, Details: map[string]any{"node_id": node.id, "last_heartbeat": node.heartbeat, "threshold": threshold.String()}, Result: "success"})
		closeErr := logger.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func pruneNode(ctx context.Context, store *database.Store, node staleClusterNode, cutoff time.Time, threshold time.Duration) (bool, error) {
	removed := false
	err := store.Write(ctx, func(tx *sql.Tx) error {
		var heartbeat string
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT last_heartbeat, state FROM cluster_nodes WHERE node_id = ?`, node.id).Scan(&heartbeat, &state); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if state == string(NodeStatePrimary) {
			return nil
		}
		stamp, ok := parseStoredTimestamp(heartbeat)
		if !ok || !stamp.Before(cutoff) {
			return nil
		}
		var held [3]int64
		rowErr := tx.QueryRowContext(ctx, `SELECT installation_secret_version, cookie_signing_key_version, csrf_token_secret_version FROM server_nodes WHERE node_id = ?`, node.id).Scan(&held[0], &held[1], &held[2])
		if rowErr != nil && !errors.Is(rowErr, sql.ErrNoRows) {
			return rowErr
		}
		names := []string{secret.InstallationSecret, secret.CookieSigningKey, secret.CSRFTokenSecret}
		now := dbtime.FormatSQLTimestamp(time.Now())
		for i, name := range names {
			versions := map[int64]struct{}{}
			if rowErr == nil {
				versions[held[i]] = struct{}{}
			}
			var current int64
			err := tx.QueryRowContext(ctx, `SELECT version FROM app_secrets WHERE name = ?`, name).Scan(&current)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil {
				if rowErr != nil || current > held[i] {
					versions[current] = struct{}{}
				}
			}
			for version := range versions {
				if _, err := tx.ExecContext(ctx, `INSERT INTO app_secret_revocations (node_id, name, version, revoked_at) VALUES (?, ?, ?, ?) ON CONFLICT(node_id, name, version) DO NOTHING`, node.id, name, version, now); err != nil {
					return err
				}
			}
		}
		details, err := json.Marshal(map[string]string{"node_id": node.id, "last_heartbeat": heartbeat, "threshold": threshold.String()})
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO audit_log (ulid, timestamp, actor_type, actor_id, action, resource_type, resource_id, details, source, status) VALUES (?, ?, 'system', 'cluster_prune', 'cluster.node_pruned', 'node', ?, ?, 'cluster', 'success')`, ulid.Make().String(), now, node.id, string(details)); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM cluster_nodes WHERE node_id = ? AND state <> 'primary' AND last_heartbeat < ?`, node.id, dbtime.FormatSQLTimestamp(cutoff))
		if err != nil {
			return err
		}
		deleted, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if deleted != 1 {
			return sql.ErrNoRows
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM server_nodes WHERE node_id = ?`, node.id); err != nil {
			return err
		}
		removed = true
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return removed, err
}

// NodeState represents the state of a cluster node
type NodeState string

const (
	NodeStatePrimary   NodeState = "primary"
	NodeStateSecondary NodeState = "secondary"
	NodeStateUnknown   NodeState = "unknown"
)

// Node represents a cluster node
type Node struct {
	ID            string
	Address       string
	LastHeartbeat time.Time
	State         NodeState
	IsHealthy     bool
}

// ClusterManager manages cluster operations
// AI.md requirements: Cluster support with heartbeat, primary election, config sync
type ClusterManager struct {
	mu              sync.RWMutex
	db              *database.Store
	nodeID          string
	nodeDisplayName string
	nodeVersion     string
	nodeCommit      string
	startedAt       time.Time
	// Runtime-detected node address (host:port)
	nodeAddress       string
	currentState      NodeState
	nodes             map[string]*Node
	heartbeatTick     *time.Ticker
	stopChan          chan struct{}
	enabled           bool
	lastConfigVersion int64
	pendingFileSync   bool
	newNode           bool
	configRevisions   map[string]int64
	secretSnapshot    map[string]string
}

// NewClusterManager creates a new cluster manager
// nodeAddress should be the runtime-detected address (e.g., "192.168.1.100:8080")
func NewClusterManager(db *database.Store, nodeID, nodeAddress string, enabled bool) *ClusterManager {
	return &ClusterManager{
		db:                db,
		nodeID:            nodeID,
		nodeAddress:       nodeAddress,
		currentState:      NodeStateUnknown,
		nodes:             make(map[string]*Node),
		stopChan:          make(chan struct{}),
		enabled:           enabled,
		lastConfigVersion: -1,
		configRevisions:   make(map[string]int64),
		nodeDisplayName:   nodeID,
		startedAt:         time.Now().UTC(),
	}
}

// SetNodeDetails sets public-safe metadata included in this node's heartbeat.
func (cm *ClusterManager) SetNodeDetails(displayName, version, commit string) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if strings.TrimSpace(displayName) != "" {
		cm.nodeDisplayName = strings.TrimSpace(displayName)
	}
	cm.nodeVersion = strings.TrimSpace(version)
	cm.nodeCommit = strings.TrimSpace(commit)
}

// StartClusterManager initializes and starts the cluster manager
// AI.md requirements: Starts heartbeat, election, and config sync processes
func (cm *ClusterManager) StartClusterManager() error {
	if !cm.enabled {
		util.LogInfo("Cluster mode disabled - running in standalone mode")
		cm.currentState = NodeStatePrimary
		return nil
	}

	util.LogInfo("Starting cluster manager...")

	// Initialize cluster tables
	if err := cm.initializeClusterTables(); err != nil {
		return fmt.Errorf("failed to initialize cluster tables: %w", err)
	}
	if err := cm.initializeConfigSyncTables(); err != nil {
		return fmt.Errorf("failed to initialize cluster config tables: %w", err)
	}
	if _, err := getOrCreateClusterID(context.Background(), cm.db); err != nil {
		return fmt.Errorf("initialize cluster identity in the primary database: %w", err)
	}
	config.SetSharedConfigSyncHooks(cm.writeSharedSetting, cm.deleteSharedSetting, cm.writeConfigToSharedDatabase)
	var registered int
	if err := database.QueryRowContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM cluster_nodes WHERE node_id = ?`, cm.nodeID).Scan(&registered); err != nil {
		return fmt.Errorf("check prior cluster registration: %w", err)
	}
	cm.newNode = registered == 0

	// Register this node
	if err := cm.registerNode(); err != nil {
		return fmt.Errorf("failed to register node: %w", err)
	}

	// Start heartbeat (30 second interval per AI.md)
	cm.heartbeatTick = time.NewTicker(30 * time.Second)
	go cm.heartbeatLoop()

	// Perform initial election
	if err := cm.electPrimary(); err != nil {
		util.LogWarn("Initial election failed: %v", err)
	}
	if err := cm.SyncConfig(); err != nil {
		util.LogWarn("Initial cluster config sync failed: %v", err)
	}
	if err := cm.SyncSecrets(); err != nil {
		util.LogWarn("Initial cluster secrets sync failed: %v", err)
	}
	go cm.configSyncLoop()

	util.LogInfo("Cluster manager started (Node ID: %s, State: %s)", cm.nodeID, cm.currentState)
	return nil
}

// StopClusterManager stops the cluster manager
func (cm *ClusterManager) StopClusterManager() {
	if !cm.enabled {
		return
	}

	util.LogInfo("Stopping cluster manager...")
	close(cm.stopChan)

	if cm.heartbeatTick != nil {
		cm.heartbeatTick.Stop()
	}
	config.SetSharedConfigSyncHooks(nil, nil)

	// Mark node as offline
	_ = cm.unregisterNode()
}

// IsPrimary returns true if this node is the primary
func (cm *ClusterManager) IsPrimary() bool {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.currentState == NodeStatePrimary
}

// GetState returns the current node state
func (cm *ClusterManager) GetState() NodeState {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.currentState
}

// heartbeatLoop sends periodic heartbeats
// AI.md requirements: Heartbeat every 30 seconds
func (cm *ClusterManager) heartbeatLoop() {
	for {
		select {
		case <-cm.heartbeatTick.C:
			if err := cm.sendHeartbeat(); err != nil {
				if errors.Is(err, ErrNodeRemoved) {
					paths, pathErr := util.GetDirectoryPaths()
					if pathErr == nil {
						pathErr = CleanupRemovedNodeLocal(paths.Config, paths.Log, cm.nodeID)
					}
					if pathErr != nil {
						util.LogError("Removed-node cleanup failed: %v", pathErr)
					}
					return
				}
				util.LogWarn("Heartbeat failed: %v", err)
			}

			// Check cluster health and trigger election if needed
			if err := cm.checkClusterHealth(); err != nil {
				util.LogWarn("Cluster health check failed: %v", err)
			}

		case <-cm.stopChan:
			return
		}
	}
}

// sendHeartbeat updates this node's heartbeat timestamp
// The instant is formatted as canonical UTC text rather than bound as a raw
// time.Time: modernc.org/sqlite writes a bound time.Time as its local-zone
// String() form, which no longer compares correctly against timestamps written
// by CURRENT_TIMESTAMP or by another node in a different zone.
func (cm *ClusterManager) sendHeartbeat() error {
	now := dbtime.FormatSQLTimestamp(time.Now())
	_, err := database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `
		UPDATE cluster_nodes
		SET last_heartbeat = ?, state = ?
		WHERE node_id = ?
	`, now, cm.currentState, cm.nodeID)
	if err == nil {
		var heartbeat nodeHeartbeatMetadata
		var metadata string
		heartbeat, metadata, err = cm.serverNodeMetadata()
		if err == nil {
			err = updateServerNodeHeartbeat(context.Background(), cm.db, cm.nodeID, now, metadata, heartbeat)
		}
	}

	return err
}

// checkClusterHealth checks if nodes are healthy and triggers election if primary is dead
func (cm *ClusterManager) checkClusterHealth() error {
	// AI.md requirements: a node whose last heartbeat is older than 90 seconds (3x the
	// heartbeat interval) stops counting as healthy. The freshness test runs in Go
	// against a UTC cutoff rather than as an SQL text comparison, because
	// last_heartbeat has more than one producer and a lexicographic comparison
	// across mixed zones and layouts marked live nodes dead.
	threshold := time.Now().UTC().Add(-heartbeatDegradedThreshold)

	staleIDs, err := cm.staleNodeIDs(threshold)
	if err != nil {
		return err
	}

	if err := cm.markNodesUnhealthy(staleIDs); err != nil {
		return err
	}
	if err := cm.checkSecretVersionDrift(); err != nil {
		return err
	}

	// Check if primary is unhealthy
	var primaryHealthy bool
	err = database.QueryRowContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `
		SELECT is_healthy
		FROM cluster_nodes
		WHERE state = 'primary'
		LIMIT 1
	`).Scan(&primaryHealthy)

	if err == sql.ErrNoRows || !primaryHealthy {
		// No primary or primary is dead - trigger election
		util.LogInfo("Primary node unavailable - triggering election")
		return cm.electPrimary()
	}

	return err
}

// staleNodeIDs returns the IDs of currently-healthy nodes whose last heartbeat
// is older than cutoff. Nodes whose last_heartbeat is NULL or stored in a layout
// this package does not recognise are left alone rather than assumed dead.
func (cm *ClusterManager) staleNodeIDs(cutoff time.Time) ([]string, error) {
	rows, err := database.QueryContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `
		SELECT node_id, last_heartbeat
		FROM cluster_nodes
		WHERE is_healthy = 1 AND last_heartbeat IS NOT NULL
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var staleIDs []string
	for rows.Next() {
		var nodeID string
		var stored interface{}
		if scanErr := rows.Scan(&nodeID, &stored); scanErr != nil {
			return nil, scanErr
		}

		parsed, ok := parseStoredTimestamp(stored)
		if !ok {
			continue
		}

		if parsed.Before(cutoff.UTC()) {
			staleIDs = append(staleIDs, nodeID)
		}
	}

	return staleIDs, rows.Err()
}

// markNodesUnhealthy clears the healthy flag for the given node IDs in chunks.
// Only the node IDs are bound values, so no untrusted data reaches the
// statement text.
func (cm *ClusterManager) markNodesUnhealthy(nodeIDs []string) error {
	for start := 0; start < len(nodeIDs); start += updateChunkSize {
		end := start + updateChunkSize
		if end > len(nodeIDs) {
			end = len(nodeIDs)
		}

		chunk := nodeIDs[start:end]
		args := make([]interface{}, len(chunk))
		for i, nodeID := range chunk {
			args[i] = nodeID
		}

		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		query := "UPDATE cluster_nodes SET is_healthy = 0 WHERE node_id IN (" + placeholders + ")"

		if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutBulk, query, args...); err != nil {
			return err
		}
	}

	return nil
}

// electPrimary performs primary node election
// AI.md requirements: Simple primary election (first healthy node wins)
func (cm *ClusterManager) electPrimary() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	// NOTE: This is a simplified election algorithm
	// Production would use Raft or similar consensus algorithm

	// Get all healthy nodes ordered by node_id
	rows, err := database.QueryContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `
		SELECT node_id
		FROM cluster_nodes
		WHERE is_healthy = 1
		ORDER BY node_id ASC
	`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	var candidates []string
	for rows.Next() {
		var nodeID string
		if err := rows.Scan(&nodeID); err != nil {
			continue
		}
		candidates = append(candidates, nodeID)
	}

	if len(candidates) == 0 {
		return fmt.Errorf("no healthy nodes available for election")
	}

	// Elect first node (deterministic)
	newPrimary := candidates[0]

	// Update all nodes to secondary
	_, err = database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `UPDATE cluster_nodes SET state = 'secondary'`)
	if err != nil {
		return err
	}

	// Set the elected node as primary
	_, err = database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `
		UPDATE cluster_nodes
		SET state = 'primary'
		WHERE node_id = ?
	`, newPrimary)

	if err != nil {
		return err
	}

	// Update local state
	if newPrimary == cm.nodeID {
		cm.currentState = NodeStatePrimary
		util.LogInfo("Elected as PRIMARY node")
	} else {
		cm.currentState = NodeStateSecondary
		util.LogInfo("Running as SECONDARY node (Primary: %s)", newPrimary)
	}

	return nil
}

// SyncConfig synchronizes configuration from primary to secondaries
// AI.md requirements: Config sync across cluster nodes
func (cm *ClusterManager) SyncConfig() error {
	if !cm.enabled {
		return nil
	}

	if err := cm.pullConfigFromSharedDatabase(); err != nil {
		return err
	}
	cm.mu.RLock()
	sharedConfigExists := len(cm.configRevisions) > 0
	cm.mu.RUnlock()
	if cm.newNode && sharedConfigExists {
		return nil
	}
	if !cm.IsPrimary() {
		return nil
	}
	return cm.writeConfigToSharedDatabase()
}

func (cm *ClusterManager) initializeConfigSyncTables() error {
	conn, release, err := cm.acquireConfigSyncLock()
	if err != nil {
		return err
	}
	defer release()
	configValueType := "TEXT"
	if cm.db.Dialect() == "mysql" || cm.db.Dialect() == "mariadb" {
		configValueType = "MEDIUMTEXT"
	}
	statements := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS srv_config (key VARCHAR(255) PRIMARY KEY, value %s NOT NULL, revision BIGINT NOT NULL DEFAULT 1, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_by VARCHAR(255) NOT NULL DEFAULT 'admin')`, configValueType),
		`CREATE TABLE IF NOT EXISTS srv_config_meta (id INTEGER PRIMARY KEY, version BIGINT NOT NULL DEFAULT 0, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, cluster_id VARCHAR(64) NOT NULL DEFAULT '')`,
	}
	for _, statement := range statements {
		if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutMigration, statement); err != nil {
			return err
		}
	}
	var revisionExists bool
	if cm.db.Dialect() == "mssql" {
		var count int
		if err := database.QueryRowContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM sys.columns c JOIN sys.tables t ON c.object_id = t.object_id WHERE t.name = 'srv_config' AND c.name = 'revision'`).Scan(&count); err != nil {
			return fmt.Errorf("inspect srv_config revision column: %w", err)
		}
		revisionExists = count > 0
	} else {
		var err error
		revisionExists, err = database.ColumnExists(cm.db, "srv_config", "revision")
		if err != nil {
			return fmt.Errorf("inspect srv_config revision column: %w", err)
		}
	}
	if !revisionExists {
		statement := `ALTER TABLE srv_config ADD COLUMN revision BIGINT NOT NULL DEFAULT 1`
		if cm.db.Dialect() == "mssql" {
			statement = `ALTER TABLE srv_config ADD revision BIGINT NOT NULL DEFAULT 1`
		}
		if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutMigration, statement); err != nil {
			return fmt.Errorf("add srv_config revision column: %w", err)
		}
	}
	if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutMigration, `ALTER TABLE srv_config_meta ADD COLUMN cluster_id VARCHAR(64) NOT NULL DEFAULT ''`); err != nil {
		message := strings.ToLower(err.Error())
		if !strings.Contains(message, "duplicate column") && !strings.Contains(message, "already exists") && !strings.Contains(message, "duplicate column name") {
			return err
		}
	}
	if configValueType == "MEDIUMTEXT" {
		if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutMigration, `ALTER TABLE srv_config MODIFY value MEDIUMTEXT NOT NULL`); err != nil {
			return err
		}
	}
	var exists int
	if err := database.QueryRowContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM srv_config_meta WHERE id = 1`).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `INSERT INTO srv_config_meta (id, version) VALUES (1, 0)`); err != nil {
			return err
		}
	}
	if err := cm.removeLegacyClusterConfig(conn); err != nil {
		return err
	}
	return nil
}

func (cm *ClusterManager) removeLegacyClusterConfig(conn *sql.Conn) error {
	legacyConfigID, _, err := config.ReadLegacyClusterID()
	if err != nil {
		return fmt.Errorf("read legacy file-backed cluster identity: %w", err)
	}
	legacyKeys := []string{
		"cluster.enabled", "server.cluster.enabled", "cluster.id", "server.cluster.id",
		"cluster.node_id", "cluster.display_name", "cluster.public_url",
		"server.cluster.node_id", "server.cluster.display_name", "server.cluster.public_url",
	}
	for _, key := range legacyKeys {
		if err := config.DeleteSyncedSetting(key); err != nil {
			return fmt.Errorf("remove legacy cluster setting %s from local sync file: %w", key, err)
		}
	}
	tx, err := conn.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return fmt.Errorf("begin legacy cluster setting cleanup: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	placeholders := strings.TrimRight(strings.Repeat("?,", len(legacyKeys)), ",")
	args := make([]any, len(legacyKeys))
	for index, key := range legacyKeys {
		args[index] = key
	}
	var clusterID string
	if err := tx.QueryRowContext(context.Background(), `SELECT cluster_id FROM srv_config_meta WHERE id = 1`).Scan(&clusterID); err != nil {
		return fmt.Errorf("read primary database cluster identity: %w", err)
	}
	if strings.TrimSpace(clusterID) == "" {
		candidateID := ""
		for _, key := range []string{"cluster.id", "server.cluster.id"} {
			var raw string
			if err := tx.QueryRowContext(context.Background(), `SELECT value FROM srv_config WHERE key = ?`, key).Scan(&raw); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return fmt.Errorf("read legacy cluster identity %s: %w", key, err)
			}
			var candidate string
			if err := json.Unmarshal([]byte(raw), &candidate); err != nil {
				candidate = strings.Trim(strings.TrimSpace(raw), `"`)
			}
			if candidate = strings.TrimSpace(candidate); candidate != "" && len(candidate) <= 64 {
				candidateID = candidate
				break
			}
		}
		if candidateID == "" {
			candidateID = legacyConfigID
		}
		if candidateID != "" && len(candidateID) <= 64 {
			if _, err := tx.ExecContext(context.Background(), `UPDATE srv_config_meta SET cluster_id = ? WHERE id = 1 AND cluster_id = ''`, candidateID); err != nil {
				return fmt.Errorf("migrate legacy cluster identity: %w", err)
			}
		}
	}
	result, err := tx.ExecContext(context.Background(), `DELETE FROM srv_config WHERE key IN (`+placeholders+`)`, args...)
	if err != nil {
		return fmt.Errorf("remove legacy cluster settings from shared database: %w", err)
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count removed legacy cluster settings: %w", err)
	}
	if removed > 0 {
		if _, err := tx.ExecContext(context.Background(), `UPDATE srv_config_meta SET version = version + 1, updated_at = ? WHERE id = 1`, dbtime.FormatSQLTimestamp(time.Now().UTC())); err != nil {
			return fmt.Errorf("publish legacy cluster setting cleanup: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit legacy cluster setting cleanup: %w", err)
	}
	if err := config.DeleteLegacyClusterID(); err != nil {
		return err
	}
	return nil
}

func (cm *ClusterManager) configSyncLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	fileSyncTicker := time.NewTicker(5 * time.Minute)
	defer fileSyncTicker.Stop()
	for {
		select {
		case <-fileSyncTicker.C:
			if err := config.SyncSharedConfigFromFiles(); err != nil {
				util.LogWarn("Cluster file config sync failed: %v", err)
			}
			if err := cm.pullConfigFromSharedDatabase(); err != nil {
				util.LogWarn("Cluster config refresh failed: %v", err)
			}
		case <-ticker.C:
			if err := cm.SyncSecrets(); err != nil {
				util.LogWarn("Cluster secrets sync failed: %v", err)
			}
			cm.mu.RLock()
			pending := cm.pendingFileSync
			cm.mu.RUnlock()
			var err error
			if pending {
				err = cm.writeConfigToSharedDatabase()
				if err == nil {
					cm.mu.Lock()
					cm.pendingFileSync = false
					cm.mu.Unlock()
				}
			}
			if err == nil {
				err = cm.pullConfigFromSharedDatabase()
			}
			if err != nil {
				util.LogWarn("Cluster config sync failed: %v", err)
			}
		case <-cm.stopChan:
			return
		}
	}
}

func (cm *ClusterManager) writeConfigToSharedDatabase() (returnErr error) {
	defer func() {
		if returnErr != nil {
			cm.markPendingConfigSync()
		}
	}()
	settings, err := config.ReadAllSettings()
	if err != nil {
		return err
	}
	assets, err := config.ReadBrandingAssets()
	if err != nil {
		return fmt.Errorf("read branding assets for cluster sync: %w", err)
	}
	for name, data := range assets {
		settings["assets."+name] = clusterAssetPrefix + base64.StdEncoding.EncodeToString(data)
	}
	keys := sortedSharedConfigKeys(settings)
	conn, release, lockErr := cm.acquireConfigSyncLock()
	if lockErr != nil {
		return lockErr
	}
	defer release()
	tx, err := conn.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	changed := false
	conflicted := false
	cm.mu.RLock()
	observedRevisions := make(map[string]int64, len(cm.configRevisions))
	for key, revision := range cm.configRevisions {
		observedRevisions[key] = revision
	}
	cm.mu.RUnlock()
	nextRevisions := make(map[string]int64)
	for _, key := range keys {
		value, err := json.Marshal(settings[key])
		if err != nil {
			return fmt.Errorf("encode cluster setting %s: %w", key, err)
		}
		var existing string
		var revision int64
		err = tx.QueryRowContext(context.Background(), `SELECT value, revision FROM srv_config WHERE key = ?`, key).Scan(&existing, &revision)
		if err == nil && existing == string(value) {
			nextRevisions[key] = revision
			continue
		}
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		updatedAt := dbtime.FormatSQLTimestamp(time.Now().UTC())
		if err == sql.ErrNoRows {
			if _, wasObserved := observedRevisions[key]; wasObserved {
				conflicted = true
				continue
			}
			if _, err := tx.ExecContext(context.Background(), `INSERT INTO srv_config (key, value, revision, updated_at, updated_by) VALUES (?, ?, 1, ?, ?)`, key, string(value), updatedAt, "node:"+cm.nodeID); err != nil {
				return err
			}
			nextRevisions[key] = 1
		} else {
			observed, wasObserved := observedRevisions[key]
			if !wasObserved || observed != revision {
				conflicted = true
				continue
			}
			result, err := tx.ExecContext(context.Background(), `UPDATE srv_config SET value = ?, revision = revision + 1, updated_at = ?, updated_by = ? WHERE key = ? AND revision = ?`, string(value), updatedAt, "node:"+cm.nodeID, key, observed)
			if err != nil {
				return err
			}
			rows, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if rows != 1 {
				conflicted = true
				continue
			}
			nextRevisions[key] = revision + 1
		}
		changed = true
	}
	if changed {
		if _, err := tx.ExecContext(context.Background(), `UPDATE srv_config_meta SET version = version + 1, updated_at = ? WHERE id = 1`, dbtime.FormatSQLTimestamp(time.Now())); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	var version int64
	if err := database.QueryRowContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `SELECT version FROM srv_config_meta WHERE id = 1`).Scan(&version); err != nil {
		return err
	}
	cm.mu.Lock()
	cm.lastConfigVersion = version
	for key, revision := range nextRevisions {
		cm.configRevisions[key] = revision
	}
	cm.mu.Unlock()
	if conflicted {
		cm.mu.Lock()
		cm.lastConfigVersion = -1
		cm.mu.Unlock()
	}
	return nil
}

func (cm *ClusterManager) writeSharedSetting(key string, value any) (returnErr error) {
	defer func() {
		if returnErr != nil {
			cm.markPendingConfigSync()
		}
	}()
	if cm.db == nil || !cm.enabled {
		return nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	conn, release, lockErr := cm.acquireConfigSyncLock()
	if lockErr != nil {
		cm.markPendingConfigSync()
		return lockErr
	}
	defer release()
	tx, err := conn.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		cm.markPendingConfigSync()
		return err
	}
	defer func() { _ = tx.Rollback() }()
	updatedAtTime := time.Now().UTC()
	updatedAt := dbtime.FormatSQLTimestamp(updatedAtTime)
	var existing string
	var revision int64
	queryErr := tx.QueryRowContext(context.Background(), `SELECT value, revision FROM srv_config WHERE key = ?`, key).Scan(&existing, &revision)
	if queryErr == nil && existing == string(encoded) {
		if err := tx.Commit(); err != nil {
			return err
		}
		cm.rememberConfigRevision(key, revision)
		return nil
	}
	if queryErr != nil && queryErr != sql.ErrNoRows {
		cm.markPendingConfigSync()
		return queryErr
	}
	nextRevision := int64(1)
	if queryErr == sql.ErrNoRows {
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO srv_config (key, value, revision, updated_at, updated_by) VALUES (?, ?, 1, ?, ?)`, key, string(encoded), updatedAt, "node:"+cm.nodeID); err != nil {
			return err
		}
	} else {
		nextRevision = revision + 1
		result, err := tx.ExecContext(context.Background(), `UPDATE srv_config SET value = ?, revision = revision + 1, updated_at = ?, updated_by = ? WHERE key = ? AND revision = ?`, string(encoded), updatedAt, "node:"+cm.nodeID, key, revision)
		if err != nil {
			cm.markPendingConfigSync()
			return err
		}
		updated, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if updated != 1 {
			cm.mu.Lock()
			cm.lastConfigVersion = -1
			cm.mu.Unlock()
			return fmt.Errorf("cluster config conflict for %s", key)
		}
	}
	if _, err := tx.ExecContext(context.Background(), `UPDATE srv_config_meta SET version = version + 1, updated_at = ? WHERE id = 1`, updatedAt); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	cm.rememberConfigRevision(key, nextRevision)
	return nil
}

func (cm *ClusterManager) rememberConfigRevision(key string, revision int64) {
	cm.mu.Lock()
	cm.configRevisions[key] = revision
	cm.mu.Unlock()
}

func (cm *ClusterManager) markPendingConfigSync() {
	cm.mu.Lock()
	cm.pendingFileSync = true
	cm.mu.Unlock()
}

func (cm *ClusterManager) acquireConfigSyncLock() (*sql.Conn, func(), error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	conn, err := cm.db.DB().Conn(ctx)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	dialect := cm.db.Dialect()
	switch dialect {
	case "postgres":
		for {
			var acquired bool
			if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(?)`, int64(731942817)).Scan(&acquired); err != nil {
				_ = conn.Close()
				cancel()
				return nil, nil, err
			}
			if acquired {
				release := func() {
					var released bool
					_ = conn.QueryRowContext(context.Background(), `SELECT pg_advisory_unlock(?)`, int64(731942817)).Scan(&released)
					_ = conn.Close()
					cancel()
				}
				return conn, release, nil
			}
			select {
			case <-ctx.Done():
				_ = conn.Close()
				cancel()
				return nil, nil, ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	case "mysql":
		var acquired sql.NullInt64
		if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK(?, 30)`, "wthr:srv_config:init").Scan(&acquired); err != nil || !acquired.Valid || acquired.Int64 != 1 {
			_ = conn.Close()
			cancel()
			if err != nil {
				return nil, nil, err
			}
			return nil, nil, fmt.Errorf("timed out waiting for cluster config lock")
		}
		release := func() {
			var released sql.NullInt64
			_ = conn.QueryRowContext(context.Background(), `SELECT RELEASE_LOCK(?)`, "wthr:srv_config:init").Scan(&released)
			_ = conn.Close()
			cancel()
		}
		return conn, release, nil
	default:
		return conn, func() { _ = conn.Close(); cancel() }, nil
	}
}

func (cm *ClusterManager) deleteSharedSetting(key string) error {
	if cm.db == nil || !cm.enabled {
		return nil
	}
	value, err := config.DefaultSettingValue(key)
	if err != nil {
		return err
	}
	if err := cm.writeSharedSetting(key, value); err != nil {
		return err
	}
	if err := config.WriteSyncedSetting(key, value); err != nil {
		cm.markPendingConfigSync()
		return err
	}
	return nil
}

func (cm *ClusterManager) pullConfigFromSharedDatabase() (returnErr error) {
	var version int64
	if err := database.QueryRowContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `SELECT version FROM srv_config_meta WHERE id = 1`).Scan(&version); err != nil {
		cm.mu.Lock()
		cm.lastConfigVersion = -1
		cm.mu.Unlock()
		return err
	}
	cm.mu.RLock()
	lastVersion := cm.lastConfigVersion
	cm.mu.RUnlock()
	if version == lastVersion {
		return nil
	}
	rows, err := database.QueryContext(context.Background(), cm.db, database.TimeoutComplexSelect, `SELECT key, value, revision FROM srv_config ORDER BY key`)
	if err != nil {
		return err
	}
	type entry struct {
		key, raw string
		revision int64
	}
	var entries []entry
	for rows.Next() {
		var item entry
		if err := rows.Scan(&item.key, &item.raw, &item.revision); err != nil {
			_ = rows.Close()
			return err
		}
		entries = append(entries, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	legacyConfigReset := false
	for index := range entries {
		item := entries[index]
		if item.raw == deletedConfigSentinel {
			if strings.HasPrefix(item.key, "assets.") {
				if err := config.DeleteBrandingAsset(strings.TrimPrefix(item.key, "assets.")); err != nil {
					return fmt.Errorf("remove synced asset %s: %w", item.key, err)
				}
				continue
			}
			defaultValue, err := config.DefaultSettingValue(item.key)
			if err != nil {
				return fmt.Errorf("reset legacy deleted setting %s: %w", item.key, err)
			}
			if err := cm.writeSharedSetting(item.key, defaultValue); err != nil {
				return fmt.Errorf("write default for legacy deleted setting %s: %w", item.key, err)
			}
			if err := config.WriteSyncedSetting(item.key, defaultValue); err != nil {
				return fmt.Errorf("apply default for legacy deleted setting %s: %w", item.key, err)
			}
			encoded, err := json.Marshal(defaultValue)
			if err != nil {
				return fmt.Errorf("encode default for legacy deleted setting %s: %w", item.key, err)
			}
			item.raw = string(encoded)
			item.revision++
			entries[index] = item
			legacyConfigReset = true
			continue
		}
		var value any
		if err := json.Unmarshal([]byte(item.raw), &value); err != nil {
			return fmt.Errorf("decode cluster setting %s: %w", item.key, err)
		}
		if strings.HasPrefix(item.key, "assets.") {
			encoded, ok := value.(string)
			if !ok || !strings.HasPrefix(encoded, clusterAssetPrefix) {
				return fmt.Errorf("decode synced asset %s: invalid payload", item.key)
			}
			data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, clusterAssetPrefix))
			if err != nil {
				return fmt.Errorf("decode synced asset %s: %w", item.key, err)
			}
			if err := config.SaveBrandingAsset(strings.TrimPrefix(item.key, "assets."), data); err != nil {
				return fmt.Errorf("write synced asset %s: %w", item.key, err)
			}
			continue
		}
		if err := config.WriteSyncedSetting(item.key, value); err != nil {
			return fmt.Errorf("write synced setting %s: %w", item.key, err)
		}
	}
	if legacyConfigReset {
		if err := database.QueryRowContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `SELECT version FROM srv_config_meta WHERE id = 1`).Scan(&version); err != nil {
			return err
		}
	}
	cm.mu.Lock()
	cm.lastConfigVersion = version
	cm.configRevisions = make(map[string]int64, len(entries))
	for _, item := range entries {
		cm.configRevisions[item.key] = item.revision
	}
	cm.mu.Unlock()
	return nil
}

func sortedSharedConfigKeys(settings map[string]any) []string {
	keys := make([]string, 0, len(settings))
	for key := range settings {
		if strings.HasPrefix(key, "assets.") {
			keys = append(keys, key)
			continue
		}
		if key == "cluster.enabled" || key == "server.cluster.enabled" || key == "cluster.id" || key == "server.cluster.id" {
			continue
		}
		if config.IsNodeLocalConfigKey(key) || config.CanonicalConfigOwner(key) == "secrets.yml" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// initializeClusterTables creates cluster-related database tables
func (cm *ClusterManager) initializeClusterTables() error {
	_, err := database.ExecContext(context.Background(), cm.db, database.TimeoutMigration, `
		CREATE TABLE IF NOT EXISTS cluster_nodes (
			node_id TEXT PRIMARY KEY,
			address TEXT NOT NULL,
			state TEXT NOT NULL DEFAULT 'secondary',
			last_heartbeat TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			is_healthy INTEGER NOT NULL DEFAULT 1,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`)
	return err
}

// registerNode registers this node in the cluster
// created_at and updated_at are supplied explicitly rather than left to the
// column's CURRENT_TIMESTAMP default, which produces a different type and zone
// on PostgreSQL, MySQL and SQL Server than the canonical UTC text every reader
// in this package parses.
func (cm *ClusterManager) registerNode() error {
	now := dbtime.FormatSQLTimestamp(time.Now())

	_, err := database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `
		INSERT INTO cluster_nodes (node_id, address, state, last_heartbeat, is_healthy, created_at, updated_at)
		VALUES (?, ?, ?, ?, 1, ?, ?)
		ON CONFLICT(node_id) DO UPDATE SET address = excluded.address, state = excluded.state,
		last_heartbeat = excluded.last_heartbeat, is_healthy = excluded.is_healthy, updated_at = excluded.updated_at
	`, cm.nodeID, cm.nodeAddress, NodeStateSecondary, now, now, now)

	if err != nil {
		return err
	}
	host, portText, splitErr := net.SplitHostPort(cm.nodeAddress)
	if splitErr != nil {
		host = cm.nodeID
		portText = ""
	}
	port, _ := strconv.Atoi(portText)
	if address := net.ParseIP(host); address != nil {
		host = canonicalIP(address)
	}
	heartbeat, metadata, err := cm.serverNodeMetadata()
	if err != nil {
		return err
	}
	systemInfo, err := marshalSystemInfo(heartbeat.SystemInfo)
	if err != nil {
		return err
	}
	_, err = database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `INSERT INTO server_nodes (id, node_id, hostname, ip_address, port, status, last_heartbeat, created_at, joined_at, metadata, version, commit_hash, system_info, installation_secret_version, server_security_encryption_key_version, cookie_signing_key_version, csrf_token_secret_version, learned_origins_version) VALUES (?, ?, ?, ?, ?, 'healthy', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(node_id) DO UPDATE SET id = excluded.id, hostname = excluded.hostname, ip_address = excluded.ip_address, port = excluded.port, status = 'healthy', last_heartbeat = excluded.last_heartbeat, metadata = excluded.metadata, version = excluded.version, commit_hash = excluded.commit_hash, system_info = excluded.system_info, installation_secret_version = excluded.installation_secret_version, server_security_encryption_key_version = excluded.server_security_encryption_key_version, cookie_signing_key_version = excluded.cookie_signing_key_version, csrf_token_secret_version = excluded.csrf_token_secret_version, learned_origins_version = excluded.learned_origins_version`, cm.nodeID, cm.nodeID, cm.nodeID, host, port, now, now, now, metadata, heartbeat.Version, heartbeat.CommitHash, systemInfo, heartbeat.InstallationSecretVersion, heartbeat.ServerSecurityEncryptionKeyVersion, heartbeat.CookieSigningKeyVersion, heartbeat.CSRFTokenSecretVersion, nullableTimestamp(heartbeat.LearnedOriginsVersion))
	return err
}

type nodeDatabaseInfo struct {
	Status    string `json:"status"`
	LatencyMS int64  `json:"latency_ms"`
}

type nodeHeartbeatMetadata struct {
	ID                                 string                `json:"id"`
	DisplayName                        string                `json:"display_name"`
	Version                            string                `json:"version"`
	CommitHash                         string                `json:"commit_hash"`
	StartedAt                          string                `json:"started_at"`
	SystemInfo                         metric.NodeSystemInfo `json:"system_info"`
	Database                           nodeDatabaseInfo      `json:"database"`
	Tor                                nodeHeartbeatTorInfo  `json:"tor"`
	InstallationSecretVersion          int64                 `json:"installation_secret_version"`
	ServerSecurityEncryptionKeyVersion int                   `json:"server_security_encryption_key_version"`
	CookieSigningKeyVersion            int64                 `json:"cookie_signing_key_version"`
	CSRFTokenSecretVersion             int64                 `json:"csrf_token_secret_version"`
	LearnedOriginsVersion              string                `json:"learned_origins_version,omitempty"`
}

type nodeHeartbeatTorInfo struct {
	Status  string `json:"status"`
	Address string `json:"onion_address"`
}

func (cm *ClusterManager) serverNodeMetadata() (nodeHeartbeatMetadata, string, error) {
	cm.mu.RLock()
	metadata := nodeHeartbeatMetadata{
		ID:          cm.nodeID,
		DisplayName: cm.nodeDisplayName,
		Version:     cm.nodeVersion,
		CommitHash:  cm.nodeCommit,
		StartedAt:   cm.startedAt.Format(time.RFC3339),
	}
	cm.mu.RUnlock()
	var err error
	paths, err := util.GetDirectoryPaths()
	if err != nil {
		return nodeHeartbeatMetadata{}, "", fmt.Errorf("resolve node data directory: %w", err)
	}
	dataDir := ""
	if paths != nil {
		dataDir = paths.Data
	}
	metadata.SystemInfo = metric.CollectNodeSystemInfo(dataDir)
	secretStore := secret.Default()
	if secretStore == nil {
		secretStore = secret.NewStore(cm.db)
	}
	if metadata.InstallationSecretVersion, err = secretStore.Version(secret.InstallationSecret); err != nil {
		return nodeHeartbeatMetadata{}, "", fmt.Errorf("read installation secret version: %w", err)
	}
	if metadata.CookieSigningKeyVersion, err = secretStore.Version(secret.CookieSigningKey); err != nil {
		return nodeHeartbeatMetadata{}, "", fmt.Errorf("read cookie signing key version: %w", err)
	}
	if metadata.CSRFTokenSecretVersion, err = secretStore.Version(secret.CSRFTokenSecret); err != nil {
		return nodeHeartbeatMetadata{}, "", fmt.Errorf("read CSRF token secret version: %w", err)
	}
	cfg, err := config.CurrentConfig()
	if err != nil {
		return nodeHeartbeatMetadata{}, "", fmt.Errorf("load node configuration for heartbeat: %w", err)
	}
	metadata.ServerSecurityEncryptionKeyVersion = cfg.Server.Security.EncryptionKeyVersion
	if metadata.ServerSecurityEncryptionKeyVersion < 1 {
		metadata.ServerSecurityEncryptionKeyVersion = 1
	}
	if learnedCORSHostsLoader != nil {
		if err := learnedCORSHostsLoader(context.Background(), cm.db); err != nil {
			return nodeHeartbeatMetadata{}, "", fmt.Errorf("refresh learned origins: %w", err)
		}
	}
	var learned sql.NullInt64
	if err := database.QueryRowContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `SELECT MAX(observed_at) FROM learned_origins`).Scan(&learned); err != nil {
		return nodeHeartbeatMetadata{}, "", fmt.Errorf("read learned-origin version: %w", err)
	}
	if learned.Valid {
		metadata.LearnedOriginsVersion = strconv.FormatInt(learned.Int64, 10)
	}
	if cfg.Server.Tor.Enabled {
		metadata.Tor = nodeHeartbeatTorInfo{Status: "enabled", Address: cfg.Server.Tor.OnionAddr}
	} else {
		metadata.Tor = nodeHeartbeatTorInfo{Status: "disabled"}
	}
	started := time.Now()
	var one int
	if err := database.QueryRowContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `SELECT 1`).Scan(&one); err != nil {
		return nodeHeartbeatMetadata{}, "", fmt.Errorf("check node database: %w", err)
	}
	metadata.Database = nodeDatabaseInfo{Status: "connected", LatencyMS: time.Since(started).Milliseconds()}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return nodeHeartbeatMetadata{}, "", fmt.Errorf("encode node heartbeat metadata: %w", err)
	}
	return metadata, string(encoded), nil
}

func marshalSystemInfo(info metric.NodeSystemInfo) (string, error) {
	encoded, err := json.Marshal(info)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func nullableTimestamp(value string) any {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if epoch, err := strconv.ParseInt(value, 10, 64); err == nil {
		return dbtime.FormatSQLTimestamp(time.Unix(epoch, 0).UTC())
	}
	return value
}

func updateServerNodeHeartbeat(ctx context.Context, db *database.Store, nodeID, heartbeatAt, metadata string, heartbeat nodeHeartbeatMetadata) error {
	systemInfo, err := marshalSystemInfo(heartbeat.SystemInfo)
	if err != nil {
		return err
	}
	result, err := database.ExecContext(ctx, db, database.TimeoutWrite, `UPDATE server_nodes SET id = ?, last_heartbeat = ?, status = 'healthy', metadata = ?, version = ?, commit_hash = ?, system_info = ?, installation_secret_version = ?, server_security_encryption_key_version = ?, cookie_signing_key_version = ?, csrf_token_secret_version = ?, learned_origins_version = ? WHERE node_id = ?`,
		nodeID, heartbeatAt, metadata, heartbeat.Version, heartbeat.CommitHash, systemInfo, heartbeat.InstallationSecretVersion, heartbeat.ServerSecurityEncryptionKeyVersion, heartbeat.CookieSigningKeyVersion, heartbeat.CSRFTokenSecretVersion, nullableTimestamp(heartbeat.LearnedOriginsVersion), nodeID)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated == 0 {
		return fmt.Errorf("%w: %s", ErrNodeRemoved, nodeID)
	}
	return nil
}

type nodeSecretVersionState struct {
	nodeID       string
	installation int64
	encryption   int64
	cookie       int64
	csrf         int64
	origins      sql.NullString
	driftSince   sql.NullString
}

func (cm *ClusterManager) checkSecretVersionDrift() error {
	secretStore := secret.Default()
	if secretStore == nil {
		secretStore = secret.NewStore(cm.db)
	}
	currentInstallation, err := secretStore.Version(secret.InstallationSecret)
	if err != nil {
		return err
	}
	currentCookie, err := secretStore.Version(secret.CookieSigningKey)
	if err != nil {
		return err
	}
	currentCSRF, err := secretStore.Version(secret.CSRFTokenSecret)
	if err != nil {
		return err
	}
	rows, err := database.QueryContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `SELECT node_id, installation_secret_version, server_security_encryption_key_version, cookie_signing_key_version, csrf_token_secret_version, learned_origins_version, secret_drift_since FROM server_nodes ORDER BY node_id`)
	if err != nil {
		return err
	}
	var states []nodeSecretVersionState
	for rows.Next() {
		var state nodeSecretVersionState
		if err := rows.Scan(&state.nodeID, &state.installation, &state.encryption, &state.cookie, &state.csrf, &state.origins, &state.driftSince); err != nil {
			_ = rows.Close()
			return err
		}
		states = append(states, state)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	var currentEncryption int64
	var currentOrigins time.Time
	for _, state := range states {
		if state.encryption > currentEncryption {
			currentEncryption = state.encryption
		}
		if parsed, ok := parseLearnedOriginsVersion(state.origins.String); ok && parsed.After(currentOrigins) {
			currentOrigins = parsed
		}
	}
	now := time.Now().UTC()
	for _, state := range states {
		var mismatches []struct {
			name  string
			local int64
			max   int64
		}
		if state.installation < currentInstallation {
			mismatches = append(mismatches, struct {
				name       string
				local, max int64
			}{secret.InstallationSecret, state.installation, currentInstallation})
		}
		if state.encryption < currentEncryption {
			mismatches = append(mismatches, struct {
				name       string
				local, max int64
			}{"server_security_encryption_key", state.encryption, currentEncryption})
		}
		if state.cookie < currentCookie {
			mismatches = append(mismatches, struct {
				name       string
				local, max int64
			}{secret.CookieSigningKey, state.cookie, currentCookie})
		}
		if state.csrf < currentCSRF {
			mismatches = append(mismatches, struct {
				name       string
				local, max int64
			}{secret.CSRFTokenSecret, state.csrf, currentCSRF})
		}
		if parsed, ok := parseLearnedOriginsVersion(state.origins.String); ok && parsed.Before(currentOrigins) {
			mismatches = append(mismatches, struct {
				name       string
				local, max int64
			}{"learned_origins", parsed.Unix(), currentOrigins.Unix()})
		}
		if len(mismatches) == 0 {
			if state.driftSince.Valid {
				if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `UPDATE server_nodes SET secret_drift_since = NULL WHERE node_id = ?`, state.nodeID); err != nil {
					return err
				}
				if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `UPDATE cluster_nodes SET is_healthy = 1 WHERE node_id = ?`, state.nodeID); err != nil {
					return err
				}
			}
			continue
		}
		// Any version lag makes the node stale for quorum purposes. Keep the
		// stored heartbeat status healthy; stale is a derived condition.
		if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `UPDATE cluster_nodes SET is_healthy = 0 WHERE node_id = ?`, state.nodeID); err != nil {
			return err
		}
		if !state.driftSince.Valid {
			for _, mismatch := range mismatches {
				util.LogWarn("cluster.secret_version_drift node=%s secret=%s version_delta=%d", state.nodeID, mismatch.name, mismatch.max-mismatch.local)
			}
			if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `UPDATE server_nodes SET secret_drift_since = ? WHERE node_id = ?`, dbtime.FormatSQLTimestamp(now), state.nodeID); err != nil {
				return err
			}
			continue
		}
		driftStarted, ok := dbtime.ParseStoredTimestamp(state.driftSince.String)
		if ok && now.Sub(driftStarted) > secret.InstallationGrace {
			util.LogWarn("cluster.secret_version_drift_degraded node=%s", state.nodeID)
		}
	}
	return nil
}

func parseLearnedOriginsVersion(value string) (time.Time, bool) {
	if epoch, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil {
		return time.Unix(epoch, 0).UTC(), true
	}
	return dbtime.ParseStoredTimestamp(value)
}

// RevokeNodeSecretVersions retains a per-node record of every shared secret
// version the node held when it left the cluster.
func RevokeNodeSecretVersions(ctx context.Context, db *database.Store, nodeID string) error {
	return db.Write(ctx, func(tx *sql.Tx) error {
		var installation, cookie, csrf int64
		if err := tx.QueryRowContext(ctx, `SELECT installation_secret_version, cookie_signing_key_version, csrf_token_secret_version FROM server_nodes WHERE node_id = ?`, nodeID).Scan(&installation, &cookie, &csrf); err != nil {
			return err
		}
		versions := []struct {
			name    string
			version int64
		}{
			{secret.InstallationSecret, installation},
			{secret.CookieSigningKey, cookie},
			{secret.CSRFTokenSecret, csrf},
		}
		for _, item := range versions {
			seen := map[int64]struct{}{item.version: {}}
			var current int64
			err := tx.QueryRowContext(ctx, `SELECT version FROM app_secrets WHERE name = ?`, item.name).Scan(&current)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil && current > item.version {
				seen[current] = struct{}{}
			}
			for version := range seen {
				if _, err := tx.ExecContext(ctx, `INSERT INTO app_secret_revocations (node_id, name, version, revoked_at) VALUES (?, ?, ?, ?) ON CONFLICT(node_id, name, version) DO NOTHING`, nodeID, item.name, version, dbtime.FormatSQLTimestamp(time.Now())); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func canonicalIP(address net.IP) string {
	if ipv4 := address.To4(); ipv4 != nil {
		return ipv4.String()
	}
	return address.String()
}

// unregisterNode marks this node as offline
func (cm *ClusterManager) unregisterNode() error {
	_, err := database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `
		UPDATE cluster_nodes
		SET is_healthy = 0, state = 'unknown'
		WHERE node_id = ?
	`, cm.nodeID)
	if err == nil {
		_, err = database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `UPDATE server_nodes SET status = 'offline' WHERE node_id = ?`, cm.nodeID)
	}

	return err
}

// GetClusterInfo returns information about all cluster nodes
func (cm *ClusterManager) GetClusterInfo() ([]Node, error) {
	rows, err := database.QueryContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `
		SELECT node_id, address, state, last_heartbeat, is_healthy
		FROM cluster_nodes
		ORDER BY state DESC, node_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var nodes []Node
	for rows.Next() {
		var node Node
		var stored interface{}
		if err := rows.Scan(&node.ID, &node.Address, &node.State, &stored, &node.IsHealthy); err != nil {
			continue
		}

		// last_heartbeat is read through the same parser the freshness check
		// uses, so a row written in any historical layout still reports a usable
		// instant instead of silently dropping the node on a scan error.
		if parsed, ok := parseStoredTimestamp(stored); ok {
			node.LastHeartbeat = parsed
		}

		nodes = append(nodes, node)
	}

	return nodes, rows.Err()
}
