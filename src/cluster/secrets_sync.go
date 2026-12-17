package cluster

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

type sharedSecretRow struct {
	key, value string
	version    int64
}

var errClusterSecretConflict = errors.New("cluster secret changed concurrently")

// SyncSecrets seeds and synchronizes encrypted cluster-wide secrets.
func (cm *ClusterManager) SyncSecrets() error {
	if cm == nil || cm.db == nil {
		return fmt.Errorf("cluster database is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := database.ExecContext(ctx, cm.db, database.TimeoutWrite, `CREATE TABLE IF NOT EXISTS srv_secrets (key VARCHAR(512) PRIMARY KEY, value_enc TEXT NOT NULL, version BIGINT NOT NULL, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_by VARCHAR(255) NOT NULL)`); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, cm.db, database.TimeoutWrite, `INSERT INTO srv_secrets (key,value_enc,version,updated_at,updated_by) SELECT oldrow.key,oldrow.value_enc,oldrow.version,oldrow.updated_at,oldrow.updated_by FROM secrets oldrow WHERE NOT EXISTS (SELECT 1 FROM srv_secrets newrow WHERE newrow.key=oldrow.key)`); err != nil && !legacySecretsTableMissing(err) {
		return fmt.Errorf("migrate legacy cluster secrets: %w", err)
	}
	local, err := config.ReadClusterSharedSecrets()
	if err != nil {
		return err
	}
	rows, err := database.QueryContext(ctx, cm.db, database.TimeoutSimpleSelect, `SELECT key, value_enc, version FROM srv_secrets ORDER BY key`)
	if err != nil {
		return err
	}
	remote := make(map[string]sharedSecretRow)
	for rows.Next() {
		var row sharedSecretRow
		if err := rows.Scan(&row.key, &row.value, &row.version); err != nil {
			_ = rows.Close()
			return err
		}
		remote[row.key] = row
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	cm.mu.Lock()
	if cm.secretSnapshot == nil {
		cm.secretSnapshot = make(map[string]string)
	}
	snapshot := make(map[string]string, len(cm.secretSnapshot))
	for k, v := range cm.secretSnapshot {
		snapshot[k] = v
	}
	cm.mu.Unlock()
	if len(remote) == 0 && cm.IsPrimary() {
		for key, value := range local {
			if err := cm.writeClusterSecret(ctx, key, value, 1); err != nil {
				return err
			}
		}
		cm.rememberSecrets(local)
		return nil
	}
	key := ""
	cfg := config.GetGlobalConfig()
	if cfg != nil {
		if err := cm.syncEncryptionKeyRotation(ctx, remote, cfg); err != nil {
			return err
		}
		cfg = config.GetGlobalConfig()
		key = cfg.Server.Security.EncryptionKey
	}
	if key == "" {
		return fmt.Errorf("server.security.encryption_key is required for cluster secrets")
	}
	updates := make(map[string]any)
	changedLocal := make(map[string]any)
	for name, value := range local {
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if previous, seen := snapshot[name]; (seen && previous != string(encoded)) || (!seen && remote[name].key == "" && cm.IsPrimary()) {
			changedLocal[name] = value
		}
	}
	for name := range snapshot {
		if _, exists := local[name]; !exists {
			if _, exists := remote[name]; exists {
				changedLocal[name] = nil
			}
		}
	}
	for name, record := range remote {
		body, ok := strings.CutPrefix(record.value, "enc:v1:")
		if !ok {
			return fmt.Errorf("cluster secret %q has unsupported ciphertext format", name)
		}
		plain, err := util.DecryptAtRest(key, body)
		if err != nil {
			return fmt.Errorf("decrypt cluster secret %q: %w", name, err)
		}
		var value any
		if err := json.Unmarshal([]byte(plain), &value); err != nil {
			return fmt.Errorf("decode cluster secret %q: %w", name, err)
		}
		updates[name] = value
	}
	if len(changedLocal) > 0 {
		for name, value := range changedLocal {
			version := int64(1)
			if previous, exists := remote[name]; exists {
				version = previous.version + 1
			}
			if err := cm.writeClusterSecret(ctx, name, value, version); err != nil {
				if !errors.Is(err, errClusterSecretConflict) {
					return err
				}
				authoritative, readErr := loadClusterSecrets(ctx, cm.db)
				if readErr != nil {
					return readErr
				}
				if writeErr := config.WriteClusterSharedSecrets(authoritative); writeErr != nil {
					return writeErr
				}
				cm.rememberSecrets(authoritative)
				return nil
			}
		}
		cm.rememberSecrets(local)
		return nil
	}
	toApply := make(map[string]any)
	for name, remoteValue := range updates {
		encoded, _ := json.Marshal(remoteValue)
		if localValue, exists := local[name]; !exists || !jsonValuesEqual(localValue, encoded) {
			toApply[name] = remoteValue
		}
	}
	for name := range local {
		if _, exists := remote[name]; !exists {
			toApply[name] = nil
		}
	}
	if len(toApply) > 0 {
		if err := config.WriteClusterSharedSecrets(toApply); err != nil {
			return err
		}
	}
	cm.rememberSecrets(updates)
	return nil
}

func (cm *ClusterManager) syncEncryptionKeyRotation(ctx context.Context, remote map[string]sharedSecretRow, cfg *config.AppConfig) error {
	const rotationKey = "security.encryption_key_rotation"
	row, exists := remote[rotationKey]
	if !exists {
		return nil
	}
	delete(remote, rotationKey)
	if cfg.Server.Security.EncryptionKeyVersion < int(row.version) {
		body, ok := strings.CutPrefix(row.value, "enc:v1:")
		if !ok {
			return fmt.Errorf("cluster encryption rotation has unsupported ciphertext format")
		}
		plain, err := util.DecryptAtRest(cfg.Server.Security.EncryptionKey, body)
		if err != nil {
			return fmt.Errorf("decrypt pending cluster encryption key: %w", err)
		}
		var nextKey string
		if err := json.Unmarshal([]byte(plain), &nextKey); err != nil {
			return fmt.Errorf("decode pending cluster encryption key: %w", err)
		}
		decoded, err := base64.StdEncoding.DecodeString(nextKey)
		if err != nil || len(decoded) != 32 {
			return fmt.Errorf("pending cluster encryption key is invalid")
		}
		if err := config.StageEncryptionKeyRotation(nextKey, int(row.version)); err != nil {
			return err
		}
		if err := config.PromoteStagedEncryptionKeyRotation(); err != nil {
			return err
		}
		updated, err := config.LoadConfig()
		if err != nil {
			return err
		}
		config.SetGlobalConfig(updated)
		cfg = updated
	}
	if cm.IsPrimary() && cfg.Server.Security.EncryptionKeyVersion >= int(row.version) {
		var total, lagging int
		if err := database.QueryRowContext(ctx, cm.db, database.TimeoutSimpleSelect, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN status <> 'offline' AND server_security_encryption_key_version < ? THEN 1 ELSE 0 END), 0) FROM server_nodes`, row.version).Scan(&total, &lagging); err != nil {
			return err
		}
		if total > 0 && lagging == 0 {
			if _, err := database.ExecContext(ctx, cm.db, database.TimeoutWrite, `DELETE FROM srv_secrets WHERE key = ? AND version = ?`, rotationKey, row.version); err != nil {
				return err
			}
		}
	}
	return nil
}

func legacySecretsTableMissing(err error) bool {
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "no such table: secrets") || strings.Contains(message, "invalid object name 'secrets'") || strings.Contains(message, "relation \"secrets\" does not exist") || (strings.Contains(message, "table '") && strings.Contains(message, "secrets' doesn't exist"))
}

func jsonValuesEqual(value any, encoded []byte) bool {
	local, err := json.Marshal(value)
	return err == nil && string(local) == string(encoded)
}

func loadClusterSecrets(ctx context.Context, db *database.Store) (result map[string]any, resultErr error) {
	cfg := config.GetGlobalConfig()
	if cfg == nil || cfg.Server.Security.EncryptionKey == "" {
		return nil, fmt.Errorf("server.security.encryption_key is required for cluster secrets")
	}
	rows, err := database.QueryContext(ctx, db, database.TimeoutSimpleSelect, `SELECT key, value_enc FROM srv_secrets ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := rows.Close(); resultErr == nil {
			resultErr = err
		}
	}()
	values := make(map[string]any)
	for rows.Next() {
		var key, stored string
		if err := rows.Scan(&key, &stored); err != nil {
			return nil, err
		}
		if key == "security.encryption_key_rotation" {
			continue
		}
		body, ok := strings.CutPrefix(stored, "enc:v1:")
		if !ok {
			return nil, fmt.Errorf("cluster secret %q has unsupported ciphertext format", key)
		}
		plain, err := util.DecryptAtRest(cfg.Server.Security.EncryptionKey, body)
		if err != nil {
			return nil, fmt.Errorf("decrypt cluster secret %q: %w", key, err)
		}
		var value any
		if err := json.Unmarshal([]byte(plain), &value); err != nil {
			return nil, err
		}
		values[key] = value
	}
	return values, rows.Err()
}

func (cm *ClusterManager) rememberSecrets(values map[string]any) {
	snapshot := make(map[string]string, len(values))
	for key, value := range values {
		encoded, err := json.Marshal(value)
		if err == nil {
			snapshot[key] = string(encoded)
		}
	}
	cm.mu.Lock()
	cm.secretSnapshot = snapshot
	cm.mu.Unlock()
}

func (cm *ClusterManager) writeClusterSecret(ctx context.Context, key string, value any, version int64) error {
	if key == "server.security.encryption_key" {
		return fmt.Errorf("encryption key cannot be stored in cluster secrets")
	}
	global := config.GetGlobalConfig()
	if global == nil || global.Server.Security.EncryptionKey == "" {
		return fmt.Errorf("server.security.encryption_key is required for cluster secrets")
	}
	plain, err := json.Marshal(value)
	if err != nil {
		return err
	}
	sealed, err := util.EncryptAtRest(global.Server.Security.EncryptionKey, string(plain))
	if err != nil {
		return err
	}
	result, err := database.ExecContext(ctx, cm.db, database.TimeoutWrite, `INSERT INTO srv_secrets (key,value_enc,version,updated_at,updated_by) VALUES (?,?,?,CURRENT_TIMESTAMP,?) ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, version=excluded.version, updated_at=CURRENT_TIMESTAMP, updated_by=excluded.updated_by WHERE excluded.version > srv_secrets.version`, key, "enc:v1:"+sealed, version, cm.nodeID)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count > 0 {
		return cm.auditSecretChange(key)
	}
	util.LogWarn("Cluster secret conflict for key %s on node %s; the higher stored version remains authoritative", key, cm.nodeID)
	return errClusterSecretConflict
}

func (cm *ClusterManager) auditSecretChange(key string) error {
	paths, err := util.GetDirectoryPaths()
	if err != nil {
		return err
	}
	logger, err := service.NewAuditLogger(paths.Log)
	if err != nil {
		return err
	}
	logErr := logger.LogSuccess("config.secret_changed", "config", "node", cm.nodeID, "", map[string]interface{}{"key": key, "node_id": cm.nodeID})
	closeErr := logger.Close()
	if logErr != nil {
		return logErr
	}
	return closeErr
}
