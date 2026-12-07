package replication

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/service"
)

func TestMSSQLReplicaSchemaCaptureAndUpsertIntegration(t *testing.T) {
	connectionURL := strings.TrimSpace(os.Getenv("WTHR_TEST_MSSQL_URL"))
	if connectionURL == "" {
		urlFile := strings.TrimSpace(os.Getenv("WTHR_TEST_MSSQL_URL_FILE"))
		if urlFile != "" {
			data, err := os.ReadFile(urlFile)
			if err != nil {
				t.Fatalf("read SQL Server integration URL file: %v", err)
			}
			connectionURL = strings.TrimSpace(string(data))
		}
	}
	if connectionURL == "" {
		t.Skip("neither WTHR_TEST_MSSQL_URL nor WTHR_TEST_MSSQL_URL_FILE is configured")
	}
	serverStore, usersStore, closeStores, err := database.OpenMixedModeReplica(config.DatabaseReplicaConfig{
		Name:   "mssql-integration",
		Driver: "mssql",
		URL:    connectionURL,
	})
	if err != nil {
		t.Fatalf("open and initialize SQL Server replica schema: %v", err)
	}
	t.Cleanup(func() {
		if err := closeStores(); err != nil {
			t.Errorf("close SQL Server replica stores: %v", err)
		}
	})
	if serverStore == nil || usersStore == nil {
		t.Fatal("SQL Server replica did not return both standard stores")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var tableCount int
	if err := database.QueryRowContext(ctx, serverStore, database.TimeoutSimpleSelect,
		`SELECT COUNT(*) FROM sys.tables WHERE name IN (?, ?)`, "srv_cluster_state", "usr_users").Scan(&tableCount); err != nil {
		t.Fatalf("verify initialized SQL Server schemas: %v", err)
	}
	if tableCount != 2 {
		t.Fatalf("SQL Server schema table count = %d, want 2 standard tables", tableCount)
	}
	if err := InstallOutboxTriggers(ctx, serverStore, ServerDatabase); err != nil {
		t.Fatalf("install SQL Server transactional capture triggers: %v", err)
	}
	if err := InstallOutboxTriggers(ctx, usersStore, UsersDatabase); err != nil {
		t.Fatalf("install SQL Server users capture triggers: %v", err)
	}
	key := fmt.Sprintf("wthr-integration-%d", time.Now().UnixNano())
	username := "wthr-integration-" + key
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := serverStore.DB().ExecContext(cleanupCtx, `DELETE FROM [srv_cluster_state] WHERE [key] = ?`, key); err != nil {
			t.Errorf("clean up SQL Server integration row: %v", err)
		}
		if _, err := database.ExecContext(cleanupCtx, serverStore, database.TimeoutSimpleSelect, `DELETE FROM replication_outbox WHERE primary_key LIKE ?`, "%"+key+"%"); err != nil {
			t.Errorf("clean up SQL Server outbox events: %v", err)
		}
		if _, err := usersStore.DB().ExecContext(cleanupCtx, `DELETE FROM [usr_users] WHERE [username] = ?`, username); err != nil {
			t.Errorf("clean up SQL Server integration user: %v", err)
		}
	})
	var baselineSequence int64
	if err := database.QueryRowContext(ctx, serverStore, database.TimeoutSimpleSelect, `SELECT last_value FROM replication_sequence WHERE id = 1`).Scan(&baselineSequence); err != nil {
		t.Fatalf("read SQL Server baseline commit sequence: %v", err)
	}
	if _, err := database.ExecContext(ctx, serverStore, database.TimeoutSimpleSelect, `INSERT INTO cluster_state ([key], value, node_id) VALUES (?, ?, ?)`, key, "captured", "mssql-integration"); err != nil {
		t.Fatalf("insert SQL Server source row: %v", err)
	}
	var event Event
	var occurredAt, payload string
	if err := database.QueryRowContext(ctx, serverStore, database.TimeoutSimpleSelect,
		`SELECT TOP (1) event_id, primary_commit_seq, database_name, origin_node_id, table_name, operation, primary_key, occurred_at, payload FROM replication_outbox WHERE primary_key LIKE ? ORDER BY primary_commit_seq DESC`, "%"+key+"%").Scan(&event.EventID, &event.CommitSequence, &event.Database, &event.OriginNode, &event.Table, &event.Operation, &event.PrimaryKey, &occurredAt, &payload); err != nil {
		t.Fatalf("read captured SQL Server outbox event: %v", err)
	}
	var usersOutboxCount int
	if err := database.QueryRowContext(ctx, usersStore, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM replication_outbox WHERE primary_key LIKE ?`, "%"+key+"%").Scan(&usersOutboxCount); err != nil {
		t.Fatalf("verify SQL Server users outbox scope: %v", err)
	}
	if usersOutboxCount != 0 {
		t.Fatalf("server event appeared in the users outbox: %d matching rows", usersOutboxCount)
	}
	event.OccurredAt, err = time.Parse(time.RFC3339Nano, occurredAt)
	if err != nil {
		t.Fatalf("parse SQL Server event timestamp %q: %v", occurredAt, err)
	}
	event.Payload = json.RawMessage(payload)
	if event.CommitSequence <= 0 || event.Database != string(ServerDatabase) || event.Table != "cluster_state" || event.Operation != "insert" || !json.Valid(event.Payload) {
		t.Fatalf("captured SQL Server event = %#v", event)
	}
	if event.CommitSequence != baselineSequence+1 {
		t.Fatalf("first captured SQL Server commit sequence = %d, want %d", event.CommitSequence, baselineSequence+1)
	}
	if _, err := usersStore.DB().ExecContext(ctx, `INSERT INTO [usr_users] ([username], [email], [password_hash]) VALUES (?, ?, ?)`, username, username+"@example.invalid", "test-hash"); err != nil {
		t.Fatalf("insert SQL Server users source row: %v", err)
	}
	var userSequence int64
	var userDatabase string
	if err := database.QueryRowContext(ctx, usersStore, database.TimeoutSimpleSelect,
		`SELECT TOP (1) primary_commit_seq, database_name FROM replication_outbox WHERE table_name = 'users' AND payload LIKE ? ORDER BY primary_commit_seq`, "%"+username+"%").Scan(&userSequence, &userDatabase); err != nil {
		t.Fatalf("read captured SQL Server users outbox event: %v", err)
	}
	if userSequence != event.CommitSequence+1 || userDatabase != string(UsersDatabase) {
		t.Fatalf("users outbox sequence/database = %d/%q, want %d/%q", userSequence, userDatabase, event.CommitSequence+1, UsersDatabase)
	}
	if _, err := serverStore.DB().ExecContext(ctx, `DELETE FROM [srv_cluster_state] WHERE [key] = ?`, key); err != nil {
		t.Fatalf("remove source row before replica apply: %v", err)
	}
	apply := func(ctx context.Context, event Event) error {
		return database.WithTransaction(ctx, serverStore, func(tx *sql.Tx) error {
			return ApplyRowEvent(ctx, tx, serverStore, ServerDatabase, event)
		})
	}
	if err := apply(ctx, event); err != nil {
		t.Fatalf("apply captured SQL Server insert event: %v", err)
	}
	updated := event
	updated.EventID = "mssql-update-" + key
	updated.Operation = "update"
	updated.Payload = json.RawMessage(strings.Replace(string(event.Payload), `"captured"`, `"updated"`, 1))
	if !json.Valid(updated.Payload) {
		t.Fatalf("updated SQL Server test payload is invalid: %s", updated.Payload)
	}
	if err := apply(ctx, updated); err != nil {
		t.Fatalf("apply SQL Server update event: %v", err)
	}
	var value string
	if err := database.QueryRowContext(ctx, serverStore, database.TimeoutSimpleSelect, `SELECT value FROM cluster_state WHERE [key] = ?`, key).Scan(&value); err != nil {
		t.Fatalf("read applied SQL Server row: %v", err)
	}
	if value != "updated" {
		t.Fatalf("SQL Server upsert value = %q, want updated", value)
	}
	if _, err := database.ExecContext(ctx, serverStore, database.TimeoutSimpleSelect, `DELETE FROM cluster_state WHERE [key] = ?`, key); err != nil {
		t.Errorf("remove SQL Server integration row: %v", err)
	}
}

func TestMixedModeRuntimeReplicatesServerAndUsersInCommitOrder(t *testing.T) {
	connectionURL := strings.TrimSpace(os.Getenv("WTHR_TEST_MSSQL_URL"))
	if connectionURL == "" {
		urlFile := strings.TrimSpace(os.Getenv("WTHR_TEST_MSSQL_URL_FILE"))
		if urlFile != "" {
			data, err := os.ReadFile(urlFile)
			if err != nil {
				t.Fatalf("read SQL Server integration URL file: %v", err)
			}
			connectionURL = strings.TrimSpace(string(data))
		}
	}
	if connectionURL == "" {
		t.Skip("neither WTHR_TEST_MSSQL_URL nor WTHR_TEST_MSSQL_URL_FILE is configured")
	}
	redisURL := strings.TrimSpace(os.Getenv("WTHR_TEST_REDIS_URL"))
	if redisURL == "" {
		t.Skip("WTHR_TEST_REDIS_URL is not configured")
	}
	primaryServer, primaryUsers, closePrimary, err := database.OpenMixedModeReplica(config.DatabaseReplicaConfig{
		Name: "runtime-primary", Driver: "mssql", URL: connectionURL,
	})
	if err != nil {
		t.Fatalf("open shared SQL Server primary: %v", err)
	}
	defer func() {
		if err := closePrimary(); err != nil {
			t.Errorf("close shared SQL Server primary: %v", err)
		}
	}()
	if err := InstallOutboxTriggers(context.Background(), primaryServer, ServerDatabase); err != nil {
		t.Fatalf("install primary server triggers: %v", err)
	}
	if err := InstallOutboxTriggers(context.Background(), primaryUsers, UsersDatabase); err != nil {
		t.Fatalf("install primary users triggers: %v", err)
	}
	cache := service.NewCacheManager(config.CacheConfig{Type: "redis", URL: redisURL, Prefix: fmt.Sprintf("wthr:runtime:%d:", time.Now().UnixNano()), Timeout: "2s"})
	if !cache.IsDistributed() {
		_ = cache.Close()
		t.Fatal("test Valkey cache did not initialize")
	}
	defer func() {
		if err := cache.Close(); err != nil {
			t.Errorf("close test Valkey cache: %v", err)
		}
	}()
	replicaDir := filepath.Join(t.TempDir(), "replica")
	runtime, err := StartRuntime(context.Background(), config.DatabaseConfig{
		Sync:     config.DatabaseSyncConfig{Enabled: true, Interval: "1s"},
		Replicas: []config.DatabaseReplicaConfig{{Name: "runtime-sqlite", Driver: "sqlite", URL: "sqlite://" + replicaDir}},
	}, primaryServer, primaryUsers, cache, "runtime-primary")
	if err != nil {
		t.Fatalf("start Mixed Mode runtime: %v", err)
	}
	defer runtime.Stop()
	serverReplica, err := sql.Open("sqlite", filepath.Join(replicaDir, "server.db"))
	if err != nil {
		t.Fatalf("open node-local server replica: %v", err)
	}
	defer func() {
		if err := serverReplica.Close(); err != nil {
			t.Errorf("close node-local server replica: %v", err)
		}
	}()
	usersReplica, err := sql.Open("sqlite", filepath.Join(replicaDir, "users.db"))
	if err != nil {
		t.Fatalf("open node-local users replica: %v", err)
	}
	defer func() {
		if err := usersReplica.Close(); err != nil {
			t.Errorf("close node-local users replica: %v", err)
		}
	}()
	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		var serverState, usersState string
		serverErr := serverReplica.QueryRow(`SELECT outcome FROM replication_events WHERE event_id = ?`, snapshotMarkerID(primarySnapshotSourceID, "runtime-primary:runtime-sqlite", ServerDatabase)).Scan(&serverState)
		usersErr := usersReplica.QueryRow(`SELECT outcome FROM replication_events WHERE event_id = ?`, snapshotMarkerID(primarySnapshotSourceID, "runtime-primary:runtime-sqlite", UsersDatabase)).Scan(&usersState)
		if serverErr == nil && usersErr == nil && serverState == "complete" && usersState == "complete" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	var serverState, usersState string
	if err := serverReplica.QueryRow(`SELECT outcome FROM replication_events WHERE event_id = ?`, snapshotMarkerID(primarySnapshotSourceID, "runtime-primary:runtime-sqlite", ServerDatabase)).Scan(&serverState); err != nil || serverState != "complete" {
		t.Fatalf("server snapshot state = %q, %v", serverState, err)
	}
	if err := usersReplica.QueryRow(`SELECT outcome FROM replication_events WHERE event_id = ?`, snapshotMarkerID(primarySnapshotSourceID, "runtime-primary:runtime-sqlite", UsersDatabase)).Scan(&usersState); err != nil || usersState != "complete" {
		t.Fatalf("users snapshot state = %q, %v", usersState, err)
	}
	var baselineSequence int64
	if err := database.QueryRowContext(context.Background(), primaryServer, database.TimeoutSimpleSelect, `SELECT last_value FROM replication_sequence WHERE id = 1`).Scan(&baselineSequence); err != nil {
		t.Fatalf("read primary runtime sequence baseline: %v", err)
	}
	key := fmt.Sprintf("wthr-runtime-%d", time.Now().UnixNano())
	username := key
	if _, err := primaryServer.DB().Exec(`INSERT INTO cluster_state ([key], value, node_id) VALUES (?, ?, ?)`, key, "ordered", "runtime-primary"); err != nil {
		t.Fatalf("write server primary row: %v", err)
	}
	if _, err := primaryUsers.DB().Exec(`INSERT INTO users (username, email, password_hash) VALUES (?, ?, ?)`, username, username+"@example.invalid", "test-hash"); err != nil {
		t.Fatalf("write users primary row: %v", err)
	}
	deadline = time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		var replicatedServerValue, replicatedUsername string
		serverErr := serverReplica.QueryRow(`SELECT value FROM cluster_state WHERE key = ?`, key).Scan(&replicatedServerValue)
		usersErr := usersReplica.QueryRow(`SELECT username FROM users WHERE username = ?`, username).Scan(&replicatedUsername)
		if serverErr == nil && usersErr == nil && replicatedServerValue == "ordered" && replicatedUsername == username {
			var sequence int64
			if err := serverReplica.QueryRow(`SELECT last_value FROM replication_sequence WHERE id = 1`).Scan(&sequence); err != nil {
				t.Fatalf("read replica commit sequence: %v", err)
			}
			if sequence != baselineSequence+2 {
				t.Fatalf("replica commit sequence = %d, want %d after server and users writes", sequence, baselineSequence+2)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("primary changes were not replicated before the timeout")
}
