package cluster

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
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
// this layout so every producer of nodes.last_heartbeat agrees on one
// zone and one layout.
const sqlTimestampLayout = dbtime.SQLTimestampLayout

// heartbeatDegradedThreshold is AI.md requirements's 90-second (3 missed heartbeats)
// window after which a node stops counting as healthy.
const heartbeatDegradedThreshold = 90 * time.Second
const heartbeatOfflineThreshold = 5 * time.Minute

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
	var primaryValue string
	if err := database.QueryRowContext(ctx, store, database.TimeoutSimpleSelect, `SELECT value FROM cluster_state WHERE key = 'cluster.primary' AND node_id = ''`).Scan(&primaryValue); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	var primary recordedPrimary
	if err := json.Unmarshal([]byte(primaryValue), &primary); err != nil {
		return fmt.Errorf("decode recorded cluster primary: %w", err)
	}
	if primary.NodeID != nodeID {
		return nil
	}
	threshold := config.ClusterPruneAfter()
	if threshold == 0 {
		return nil
	}
	cutoff := time.Now().UTC().Add(-threshold)
	rows, err := database.QueryContext(ctx, store, database.TimeoutSimpleSelect, `SELECT id, last_heartbeat FROM nodes WHERE id <> ?`, nodeID)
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
		if err := tx.QueryRowContext(ctx, `SELECT last_heartbeat FROM nodes WHERE id = ?`, node.id).Scan(&heartbeat); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		var primaryValue string
		if err := tx.QueryRowContext(ctx, `SELECT value FROM cluster_state WHERE key = 'cluster.primary' AND node_id = ''`).Scan(&primaryValue); err != nil {
			return err
		}
		var primary recordedPrimary
		if err := json.Unmarshal([]byte(primaryValue), &primary); err != nil {
			return err
		}
		if primary.NodeID == node.id {
			return nil
		}
		stamp, ok := parseStoredTimestamp(heartbeat)
		if !ok || !stamp.Before(cutoff) {
			return nil
		}
		var held [3]int64
		rowErr := tx.QueryRowContext(ctx, `SELECT installation_secret_version, cookie_signing_key_version, csrf_token_secret_version FROM nodes WHERE id = ?`, node.id).Scan(&held[0], &held[1], &held[2])
		if rowErr != nil && !errors.Is(rowErr, sql.ErrNoRows) {
			return rowErr
		}
		names := []string{secret.InstallationSecret, secret.CookieSigningKey, secret.CSRFTokenSecret}
		now := dbtime.FormatSQLTimestamp(time.Now().UTC())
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
		result, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id = ? AND last_heartbeat < ?`, node.id, dbtime.FormatSQLTimestamp(cutoff.UTC()))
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
	if !cm.enabled || cm.db == nil || !cm.db.IsClusterPrimary() {
		util.LogInfo("Cluster mode disabled - running in standalone mode")
		cm.currentState = NodeStatePrimary
		return nil
	}

	util.LogInfo("Starting cluster manager...")

	if err := cm.initializeConfigSyncTables(); err != nil {
		return fmt.Errorf("failed to initialize cluster config tables: %w", err)
	}
	if err := cm.initializeClusterState(); err != nil {
		return fmt.Errorf("initialize cluster membership and primary state: %w", err)
	}
	config.SetSharedConfigSyncHooks(cm.writeSharedSetting, cm.deleteSharedSetting, cm.writeConfigToSharedDatabase)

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
	now := dbtime.FormatSQLTimestamp(time.Now().UTC())
	heartbeat, _, err := cm.serverNodeMetadata()
	if err != nil {
		return err
	}
	updated, err := cm.updateNodeHeartbeat(context.Background(), heartbeat, now)
	if err != nil {
		return err
	}
	if !updated {
		return ErrNodeRemoved
	}
	return nil
}

// checkClusterHealth checks if nodes are healthy and triggers election if primary is dead
func (cm *ClusterManager) checkClusterHealth() error {
	if err := cm.refreshNodeStatuses(time.Now().UTC()); err != nil {
		return err
	}
	if err := cm.checkSecretVersionDrift(); err != nil {
		return err
	}
	if err := cm.refreshNodeStatuses(time.Now().UTC()); err != nil {
		return err
	}
	return cm.electPrimary()
}

func (cm *ClusterManager) refreshNodeStatuses(now time.Time) error {
	rows, err := database.QueryContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `SELECT id, last_heartbeat, status FROM nodes`)
	if err != nil {
		return err
	}
	type statusRow struct {
		id, status string
		heartbeat  any
	}
	var nodes []statusRow
	for rows.Next() {
		var node statusRow
		if err := rows.Scan(&node.id, &node.heartbeat, &node.status); err != nil {
			_ = rows.Close()
			return err
		}
		nodes = append(nodes, node)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, node := range nodes {
		stamp, ok := parseStoredTimestamp(node.heartbeat)
		if !ok {
			continue
		}
		age := now.Sub(stamp)
		status := "healthy"
		if age >= heartbeatOfflineThreshold {
			status = "offline"
		} else if age >= heartbeatDegradedThreshold {
			status = "degraded"
		}
		if status != node.status {
			if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `UPDATE nodes SET status = ? WHERE id = ?`, status, node.id); err != nil {
				return err
			}
		}
	}
	return nil
}

// electPrimary performs primary node election
// AI.md requirements: Simple primary election (first healthy node wins)
func (cm *ClusterManager) electPrimary() error {
	for attempt := 0; attempt < 5; attempt++ {
		var current recordedPrimary
		var raw string
		if err := database.QueryRowContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `SELECT value FROM cluster_state WHERE key = 'cluster.primary' AND node_id = ''`).Scan(&raw); err != nil {
			return fmt.Errorf("read recorded cluster primary: %w", err)
		}
		if err := json.Unmarshal([]byte(raw), &current); err != nil || current.NodeID == "" || current.Epoch < 1 {
			return errors.New("recorded cluster primary is invalid")
		}
		primaryHealthy, err := nodeIsHealthy(context.Background(), cm.db, current.NodeID, time.Now().UTC())
		if err != nil {
			return err
		}
		if primaryHealthy {
			cm.setCurrentPrimary(current.NodeID)
			return nil
		}
		candidate, err := lowestHealthyNode(context.Background(), cm.db, time.Now().UTC())
		if err != nil {
			return err
		}
		if candidate == "" {
			cm.mu.Lock()
			cm.currentState = NodeStateUnknown
			cm.mu.Unlock()
			return errors.New("no healthy nodes available for election")
		}
		if candidate != cm.nodeID {
			cm.setCurrentPrimary(current.NodeID)
			return nil
		}
		newValue, err := json.Marshal(recordedPrimary{NodeID: cm.nodeID, Epoch: current.Epoch + 1})
		if err != nil {
			return err
		}
		var changed bool
		err = cm.db.Write(context.Background(), func(tx *sql.Tx) error {
			var err error
			changed, err = compareAndSetRecordedPrimaryTx(tx, raw, string(newValue), time.Now().UTC())
			return err
		})
		if err != nil {
			return err
		}
		if changed {
			cm.setCurrentPrimary(cm.nodeID)
			util.LogInfo("Elected as PRIMARY node (epoch %d)", current.Epoch+1)
			return nil
		}
	}
	return errors.New("recorded primary changed repeatedly during election")
}

func compareAndSetRecordedPrimaryTx(tx *sql.Tx, observedValue, newValue string, now time.Time) (bool, error) {
	var currentValue string
	if err := tx.QueryRowContext(context.Background(), `SELECT value FROM cluster_state WHERE key = 'cluster.primary' AND node_id = ''`).Scan(&currentValue); err != nil {
		return false, err
	}
	if currentValue != observedValue {
		return false, nil
	}
	result, err := tx.ExecContext(context.Background(), `UPDATE cluster_state SET value = ?, updated_at = ? WHERE key = 'cluster.primary' AND node_id = '' AND value = ?`, newValue, dbtime.FormatSQLTimestamp(now), observedValue)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func nodeIsHealthy(ctx context.Context, store *database.Store, nodeID string, now time.Time) (bool, error) {
	var status string
	var stored any
	if err := database.QueryRowContext(ctx, store, database.TimeoutSimpleSelect, `SELECT status, last_heartbeat FROM nodes WHERE id = ?`, nodeID).Scan(&status, &stored); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	stamp, ok := parseStoredTimestamp(stored)
	if !ok || status != "healthy" || now.Sub(stamp) >= heartbeatDegradedThreshold {
		return false, nil
	}
	_, drifting, err := readNodeSecretDrift(ctx, store, nodeID)
	return !drifting, err
}

func lowestHealthyNode(ctx context.Context, store *database.Store, now time.Time) (string, error) {
	rows, err := database.QueryContext(ctx, store, database.TimeoutSimpleSelect, `SELECT id, last_heartbeat FROM nodes WHERE status = 'healthy' ORDER BY id ASC`)
	if err != nil {
		return "", err
	}
	type candidateRow struct {
		id        string
		heartbeat any
	}
	var candidates []candidateRow
	for rows.Next() {
		var candidate candidateRow
		if err := rows.Scan(&candidate.id, &candidate.heartbeat); err != nil {
			_ = rows.Close()
			return "", err
		}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return "", err
	}
	if err := rows.Close(); err != nil {
		return "", err
	}
	for _, candidate := range candidates {
		stamp, ok := parseStoredTimestamp(candidate.heartbeat)
		if ok && now.Sub(stamp) < heartbeatDegradedThreshold {
			_, drifting, err := readNodeSecretDrift(ctx, store, candidate.id)
			if err != nil {
				return "", err
			}
			if !drifting {
				return candidate.id, nil
			}
		}
	}
	return "", nil
}

func (cm *ClusterManager) setCurrentPrimary(nodeID string) {
	cm.mu.Lock()
	if nodeID == cm.nodeID {
		cm.currentState = NodeStatePrimary
	} else {
		cm.currentState = NodeStateSecondary
	}
	cm.mu.Unlock()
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

// initializeClusterTables verifies the topology is backed by a shared remote
// database. ClusterSchema is installed by database initialization for remote
// PostgreSQL, MySQL/MariaDB, and MSSQL databases; SQLite never gets these tables.
func (cm *ClusterManager) initializeClusterTables() error {
	if cm.db == nil || !cm.db.IsClusterPrimary() {
		return errors.New("cluster state requires a shared PostgreSQL, MySQL, MariaDB, or MSSQL database")
	}
	return nil
}

// initializeClusterState is retry-safe: the row, identity, primary record, and
// initial shared settings either commit together or remain absent together.
func (cm *ClusterManager) initializeClusterState() error {
	if err := cm.initializeClusterTables(); err != nil {
		return err
	}
	settings, err := config.ReadAllSettings()
	if err != nil {
		return fmt.Errorf("read merged configuration for cluster initialization: %w", err)
	}
	assets, err := config.ReadBrandingAssets()
	if err != nil {
		return fmt.Errorf("read branding assets for cluster initialization: %w", err)
	}
	for name, data := range assets {
		settings["assets."+name] = clusterAssetPrefix + base64.StdEncoding.EncodeToString(data)
	}
	keys := sortedSharedConfigKeys(settings)
	heartbeat, _, err := cm.serverNodeMetadata()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	conn, release, err := cm.acquireConfigSyncLock()
	if err != nil {
		return err
	}
	defer release()
	tx, err := conn.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	newNode, err := initializeClusterStateTx(tx, cm, settings, keys, heartbeat, now, os.Getenv("CLUSTER_API_KEY"))
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	cm.newNode = newNode
	return nil
}

// initializeClusterStateTx performs the complete first-node write inside the
// caller's transaction. Keeping this boundary explicit lets tests exercise the
// atomic unit with a SQLite ClusterSchema fixture while production stays remote-only.
func initializeClusterStateTx(tx *sql.Tx, cm *ClusterManager, settings map[string]any, keys []string, heartbeat nodeHeartbeatMetadata, now time.Time, apiKey string) (bool, error) {
	var nodeCount int
	if err := tx.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM nodes`).Scan(&nodeCount); err != nil {
		return false, fmt.Errorf("count cluster nodes: %w", err)
	}
	var nodeExists int
	if err := tx.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM nodes WHERE id = ?`, cm.nodeID).Scan(&nodeExists); err != nil {
		return false, fmt.Errorf("check cluster node membership: %w", err)
	}
	var primaryValue string
	primaryErr := tx.QueryRowContext(context.Background(), `SELECT value FROM cluster_state WHERE key = 'cluster.primary' AND node_id = ''`).Scan(&primaryValue)
	if primaryErr != nil && !errors.Is(primaryErr, sql.ErrNoRows) {
		return false, fmt.Errorf("read recorded cluster primary: %w", primaryErr)
	}
	if nodeCount > 0 || primaryErr == nil {
		if nodeExists == 0 {
			return false, ErrNodeRemoved
		}
		if primaryErr != nil {
			return false, errors.New("cluster nodes exist without a recorded primary")
		}
		return false, nil
	}
	if err := cm.writeNodeRowTx(tx, heartbeat, now, true); err != nil {
		return false, fmt.Errorf("insert first cluster node: %w", err)
	}
	clusterID, err := initializeClusterIdentityTx(tx, now)
	if err != nil {
		return false, err
	}
	primary, err := json.Marshal(recordedPrimary{NodeID: cm.nodeID, Epoch: 1})
	if err != nil {
		return false, err
	}
	clusterIDValue, err := json.Marshal(clusterID)
	if err != nil {
		return false, err
	}
	updatedAt := dbtime.FormatSQLTimestamp(now)
	for _, state := range []struct{ key, value string }{
		{key: "cluster.id", value: string(clusterIDValue)},
		{key: "cluster.primary", value: string(primary)},
	} {
		if err := ensureClusterStateTx(tx, state.key, state.value, updatedAt); err != nil {
			return false, fmt.Errorf("insert initial cluster state %s: %w", state.key, err)
		}
	}
	if err := initializeClusterAPIKeyTx(tx, apiKey, updatedAt); err != nil {
		return false, err
	}
	var configCount int
	if err := tx.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM srv_config`).Scan(&configCount); err != nil {
		return false, fmt.Errorf("count shared settings: %w", err)
	}
	if configCount == 0 {
		for _, key := range keys {
			value, err := json.Marshal(settings[key])
			if err != nil {
				return false, fmt.Errorf("encode initial shared setting %s: %w", key, err)
			}
			if _, err := tx.ExecContext(context.Background(), `INSERT INTO srv_config (key, value, revision, updated_at, updated_by) VALUES (?, ?, 1, ?, ?)`, key, string(value), updatedAt, "node:"+cm.nodeID); err != nil {
				return false, fmt.Errorf("insert initial shared setting %s: %w", key, err)
			}
		}
		if len(keys) > 0 {
			if _, err := tx.ExecContext(context.Background(), `UPDATE srv_config_meta SET version = version + 1, updated_at = ? WHERE id = 1`, updatedAt); err != nil {
				return false, fmt.Errorf("publish initial shared settings: %w", err)
			}
		}
	}
	return true, nil
}

func ensureClusterStateTx(tx *sql.Tx, key, value, updatedAt string) error {
	var existing string
	err := tx.QueryRowContext(context.Background(), `SELECT value FROM cluster_state WHERE key = ? AND node_id = ''`, key).Scan(&existing)
	if err == nil {
		if existing != value {
			return fmt.Errorf("cluster state %s already has a different value", key)
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = tx.ExecContext(context.Background(), `INSERT INTO cluster_state (key, node_id, value, updated_at) VALUES (?, '', ?, ?)`, key, value, updatedAt)
	return err
}

type recordedPrimary struct {
	NodeID string `json:"node_id"`
	Epoch  int64  `json:"epoch"`
}

func initializeClusterIdentityTx(tx *sql.Tx, now time.Time) (string, error) {
	var clusterID string
	if err := tx.QueryRowContext(context.Background(), `SELECT cluster_id FROM srv_config_meta WHERE id = 1`).Scan(&clusterID); err != nil {
		return "", fmt.Errorf("read cluster identity: %w", err)
	}
	if strings.TrimSpace(clusterID) == "" {
		clusterID = "cluster_" + strings.ToLower(ulid.Make().String())
		if _, err := tx.ExecContext(context.Background(), `UPDATE srv_config_meta SET cluster_id = ? WHERE id = 1 AND cluster_id = ''`, clusterID); err != nil {
			return "", fmt.Errorf("store cluster identity: %w", err)
		}
	}
	return clusterID, nil
}

func initializeClusterAPIKeyTx(tx *sql.Tx, key, updatedAt string) error {
	if strings.TrimSpace(key) == "" {
		return nil
	}
	if err := ValidateClusterAPIKey(key); err != nil {
		return fmt.Errorf("CLUSTER_API_KEY %w", err)
	}
	var initialized int
	err := tx.QueryRowContext(context.Background(), `SELECT 1 FROM cluster_state WHERE key = ? AND node_id = ''`, clusterAPIKeyInitializedState).Scan(&initialized)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	hash, err := json.Marshal(clusterAPIKeyHash(key))
	if err != nil {
		return err
	}
	for _, state := range []struct{ key, value string }{
		{key: ClusterAPIKeyState, value: string(hash)},
		{key: clusterAPIKeyInitializedState, value: `"1"`},
	} {
		if err := ensureClusterStateTx(tx, state.key, state.value, updatedAt); err != nil {
			return fmt.Errorf("initialize cluster API-key state: %w", err)
		}
	}
	return nil
}

func (cm *ClusterManager) registerNode() error {
	heartbeat, _, err := cm.serverNodeMetadata()
	if err != nil {
		return err
	}
	return cm.db.Write(context.Background(), func(tx *sql.Tx) error {
		return cm.writeNodeRowTx(tx, heartbeat, time.Now().UTC(), true)
	})
}

func (cm *ClusterManager) updateNodeHeartbeat(ctx context.Context, heartbeat nodeHeartbeatMetadata, at string) (bool, error) {
	hostname := "localhost"
	publicURL := ""
	if cfg := config.GetGlobalConfig(); cfg != nil {
		if value := strings.TrimSpace(cfg.Server.FQDN); value != "" {
			hostname = value
		}
		publicURL = strings.TrimSpace(cfg.Server.Cluster.PublicURL)
	}
	addressHost := hostname
	if host, _, err := net.SplitHostPort(cm.nodeAddress); err == nil && host != "" {
		addressHost = strings.Trim(host, "[]")
		if hostname == "localhost" {
			hostname = addressHost
		}
	}
	if publicURL == "" {
		publicURL = DefaultNodePublicURL(hostname)
	}
	ipAddress := ""
	if parsedAddress := net.ParseIP(addressHost); parsedAddress != nil {
		ipAddress = canonicalIP(parsedAddress)
	}
	systemInfo, err := json.Marshal(map[string]any{"cpu": heartbeat.SystemInfo, "database": heartbeat.Database, "tor": heartbeat.Tor})
	if err != nil {
		return false, fmt.Errorf("encode node system info: %w", err)
	}
	var updated bool
	err = cm.db.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE nodes SET hostname = ?, ip_address = ?, public_url = ?, version = ?, commit_hash = ?, status = 'healthy', last_heartbeat = ?, display_name = ?, uptime_seconds = ?, system_info = ?, installation_secret_version = ?, server_security_encryption_key_version = ?, cookie_signing_key_version = ?, csrf_token_secret_version = ?, learned_origins_version = ? WHERE id = ?`, hostname, ipAddress, publicURL, heartbeat.Version, heartbeat.CommitHash, at, cm.nodeDisplayName, int64(time.Since(cm.startedAt).Seconds()), string(systemInfo), heartbeat.InstallationSecretVersion, heartbeat.ServerSecurityEncryptionKeyVersion, heartbeat.CookieSigningKeyVersion, heartbeat.CSRFTokenSecretVersion, nullableTimestamp(heartbeat.LearnedOriginsVersion), cm.nodeID)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		updated = count == 1
		return nil
	})
	return updated, err
}

func (cm *ClusterManager) writeNodeRowTx(tx *sql.Tx, heartbeat nodeHeartbeatMetadata, now time.Time, insert bool) error {
	hostname := "localhost"
	publicURL := ""
	if cfg := config.GetGlobalConfig(); cfg != nil {
		if value := strings.TrimSpace(cfg.Server.FQDN); value != "" {
			hostname = value
		}
		publicURL = strings.TrimSpace(cfg.Server.Cluster.PublicURL)
	}
	addressHost := hostname
	if host, _, err := net.SplitHostPort(cm.nodeAddress); err == nil && host != "" {
		addressHost = strings.Trim(host, "[]")
		if hostname == "localhost" {
			hostname = addressHost
		}
	}
	if publicURL == "" {
		publicURL = DefaultNodePublicURL(hostname)
	}
	ipAddress := ""
	if parsed := net.ParseIP(addressHost); parsed != nil {
		ipAddress = canonicalIP(parsed)
	}
	systemInfo, err := json.Marshal(map[string]any{
		"cpu": heartbeat.SystemInfo, "database": heartbeat.Database, "tor": heartbeat.Tor,
	})
	if err != nil {
		return fmt.Errorf("encode node system info: %w", err)
	}
	joinedAt := dbtime.FormatSQLTimestamp(now)
	if !insert {
		if err := tx.QueryRowContext(context.Background(), `SELECT joined_at FROM nodes WHERE id = ?`, cm.nodeID).Scan(&joinedAt); err != nil {
			return err
		}
	}
	query := `INSERT INTO nodes (id, hostname, ip_address, public_url, version, commit_hash, status, last_heartbeat, joined_at, display_name, uptime_seconds, system_info, installation_secret_version, server_security_encryption_key_version, cookie_signing_key_version, csrf_token_secret_version, learned_origins_version) VALUES (?, ?, ?, ?, ?, ?, 'healthy', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET hostname = excluded.hostname, ip_address = excluded.ip_address, public_url = excluded.public_url, version = excluded.version, commit_hash = excluded.commit_hash, status = excluded.status, last_heartbeat = excluded.last_heartbeat, display_name = excluded.display_name, uptime_seconds = excluded.uptime_seconds, system_info = excluded.system_info, installation_secret_version = excluded.installation_secret_version, server_security_encryption_key_version = excluded.server_security_encryption_key_version, cookie_signing_key_version = excluded.cookie_signing_key_version, csrf_token_secret_version = excluded.csrf_token_secret_version, learned_origins_version = excluded.learned_origins_version`
	_, err = tx.ExecContext(context.Background(), query, cm.nodeID, hostname, ipAddress, publicURL, heartbeat.Version, heartbeat.CommitHash, dbtime.FormatSQLTimestamp(now), joinedAt, cm.nodeDisplayName, int64(time.Since(cm.startedAt).Seconds()), string(systemInfo), heartbeat.InstallationSecretVersion, heartbeat.ServerSecurityEncryptionKeyVersion, heartbeat.CookieSigningKeyVersion, heartbeat.CSRFTokenSecretVersion, nullableTimestamp(heartbeat.LearnedOriginsVersion))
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
	rows, err := database.QueryContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `SELECT id, installation_secret_version, server_security_encryption_key_version, cookie_signing_key_version, csrf_token_secret_version, learned_origins_version FROM nodes ORDER BY id`)
	if err != nil {
		return err
	}
	var states []nodeSecretVersionState
	for rows.Next() {
		var state nodeSecretVersionState
		if err := rows.Scan(&state.nodeID, &state.installation, &state.encryption, &state.cookie, &state.csrf, &state.origins); err != nil {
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
		driftSince, drift, err := readNodeSecretDrift(context.Background(), cm.db, state.nodeID)
		if err != nil {
			return err
		}
		if drift {
			state.driftSince = sql.NullString{String: dbtime.FormatSQLTimestamp(driftSince), Valid: true}
		}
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
				if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `DELETE FROM cluster_state WHERE key = 'cluster.secret_version_drift_since' AND node_id = ?`, state.nodeID); err != nil {
					return err
				}
			}
			continue
		}
		if !state.driftSince.Valid {
			for _, mismatch := range mismatches {
				util.LogWarn("cluster.secret_version_drift node=%s secret=%s version_delta=%d", state.nodeID, mismatch.name, mismatch.max-mismatch.local)
			}
			encoded, err := json.Marshal(dbtime.FormatSQLTimestamp(now))
			if err != nil {
				return err
			}
			if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `INSERT INTO cluster_state (key, node_id, value, updated_at) VALUES ('cluster.secret_version_drift_since', ?, ?, ?)`, state.nodeID, string(encoded), dbtime.FormatSQLTimestamp(now)); err != nil {
				return err
			}
			continue
		}
		driftStarted, ok := dbtime.ParseStoredTimestamp(state.driftSince.String)
		if ok && now.Sub(driftStarted) > secret.InstallationGrace {
			util.LogWarn("cluster.secret_version_drift_degraded node=%s", state.nodeID)
			if _, err := database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `UPDATE nodes SET status = 'degraded' WHERE id = ? AND status = 'healthy'`, state.nodeID); err != nil {
				return err
			}
		}
	}
	return nil
}

func readNodeSecretDrift(ctx context.Context, store *database.Store, nodeID string) (time.Time, bool, error) {
	var raw string
	err := database.QueryRowContext(ctx, store, database.TimeoutSimpleSelect, `SELECT value FROM cluster_state WHERE key = 'cluster.secret_version_drift_since' AND node_id = ?`, nodeID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	var value string
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return time.Time{}, false, err
	}
	parsed, ok := dbtime.ParseStoredTimestamp(value)
	return parsed, ok, nil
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
		if err := tx.QueryRowContext(ctx, `SELECT installation_secret_version, cookie_signing_key_version, csrf_token_secret_version FROM nodes WHERE id = ?`, nodeID).Scan(&installation, &cookie, &csrf); err != nil {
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
	_, err := database.ExecContext(context.Background(), cm.db, database.TimeoutWrite, `UPDATE nodes SET status = 'offline' WHERE id = ?`, cm.nodeID)
	return err
}

// GetClusterInfo returns information about all cluster nodes
func (cm *ClusterManager) GetClusterInfo() ([]Node, error) {
	var primaryValue string
	if err := database.QueryRowContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `SELECT value FROM cluster_state WHERE key = 'cluster.primary' AND node_id = ''`).Scan(&primaryValue); err != nil {
		return nil, err
	}
	var primary recordedPrimary
	if err := json.Unmarshal([]byte(primaryValue), &primary); err != nil {
		return nil, err
	}
	rows, err := database.QueryContext(context.Background(), cm.db, database.TimeoutSimpleSelect, `
		SELECT id, public_url, status, last_heartbeat
		FROM nodes
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var nodes []Node
	for rows.Next() {
		var node Node
		var stored interface{}
		var status string
		if err := rows.Scan(&node.ID, &node.Address, &status, &stored); err != nil {
			continue
		}
		if parsed, ok := parseStoredTimestamp(stored); ok {
			node.LastHeartbeat = parsed
			node.IsHealthy = status == "healthy" && time.Since(parsed) < heartbeatDegradedThreshold
		}
		if node.ID == primary.NodeID {
			node.State = NodeStatePrimary
		} else {
			node.State = NodeStateSecondary
		}
		nodes = append(nodes, node)
	}

	return nodes, rows.Err()
}
