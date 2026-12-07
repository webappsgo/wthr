package replication

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/service"
)

const (
	primaryChangeStream     = "db:changes:primary"
	primaryPublisherLease   = "db:publisher:primary"
	primarySnapshotSourceID = "shared-primary-sequence-v1"
	replicationBatch        = 100
)

// Runtime publishes primary outbox rows and applies stream changes to each
// node-local replica. Stop cancels and joins its workers before closing targets.
type Runtime struct {
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
}

// StartRuntime starts durable publication and per-replica stream consumers.
// The primary stores remain the only application read/write source of truth.
func StartRuntime(parent context.Context, cfg config.DatabaseConfig, serverStore, usersStore *database.Store, cache *service.CacheManager, nodeID string) (*Runtime, error) {
	if !cfg.Sync.Enabled {
		return nil, nil
	}
	if serverStore == nil || usersStore == nil || cache == nil {
		return nil, errors.New("database replication dependencies are unavailable")
	}
	if serverStore.IsSQLite() || usersStore.IsSQLite() {
		return nil, errors.New("mixed mode requires one shared remote primary database")
	}
	if !cache.IsDistributed() {
		return nil, errors.New("mixed mode replication requires a distributed Valkey or Redis cache")
	}
	if parent == nil {
		parent = context.Background()
	}
	interval, err := time.ParseDuration(strings.TrimSpace(cfg.Sync.Interval))
	if err != nil || interval <= 0 {
		interval = 5 * time.Second
	}
	ctx, cancel := context.WithCancel(parent)
	runtime := &Runtime{cancel: cancel}
	origin := safeRuntimeName(nodeID)
	serverPublisher, err := NewManager(serverStore, cache, origin, primaryChangeStream, ServerDatabase)
	if err != nil {
		cancel()
		return nil, err
	}
	usersPublisher, err := NewManager(usersStore, cache, origin, primaryChangeStream, UsersDatabase)
	if err != nil {
		cancel()
		return nil, err
	}
	runtime.wg.Add(1)
	go runtime.publishLoop(ctx, interval, serverPublisher, usersPublisher)
	for _, replica := range cfg.Replicas {
		if replica.Sync != nil && !*replica.Sync {
			continue
		}
		replica := replica
		runtime.wg.Add(1)
		go runtime.consumeReplica(ctx, replica, cache, origin, serverStore, usersStore)
	}
	return runtime, nil
}

// Stop stops workers, waits for in-flight deliveries, and closes replica DBs.
func (r *Runtime) Stop() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.cancel()
		r.wg.Wait()
	})
}

func (r *Runtime) publishLoop(ctx context.Context, interval time.Duration, managers ...*Manager) {
	defer r.wg.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	owner := safeRuntimeName(managers[0].nodeID + ":" + uuid.NewString())
	ttl := 3 * interval
	if ttl < 15*time.Second {
		ttl = 15 * time.Second
	}
	owned := false
	defer func() {
		if owned {
			releaseCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := managers[0].cache.ReleaseDatabasePublisherLease(releaseCtx, primaryPublisherLease, owner); err != nil {
				log.Printf("WARNING: database replication publisher lease could not be released cleanly")
			}
		}
	}()
	publish := func() {
		if owned {
			renewed, err := managers[0].cache.RenewDatabasePublisherLease(ctx, primaryPublisherLease, owner, ttl)
			if err != nil || !renewed {
				owned = false
				return
			}
		} else {
			acquired, err := managers[0].cache.AcquireDatabasePublisherLease(ctx, primaryPublisherLease, owner, ttl)
			if err != nil || !acquired {
				return
			}
			owned = true
		}
		for ctx.Err() == nil {
			var selected *Manager
			var selectedSequence int64
			for _, manager := range managers {
				sequence, found, err := manager.NextPendingSequence(ctx)
				if err != nil {
					log.Printf("WARNING: database replication publisher will retry after an outbox read error: %v", err)
					return
				}
				if found && (selected == nil || sequence < selectedSequence) {
					selected, selectedSequence = manager, sequence
				}
			}
			if selected == nil {
				return
			}
			if _, err := selected.PublishPending(ctx, 1); err != nil {
				if ctx.Err() == nil {
					log.Printf("WARNING: database replication publisher will retry after a delivery error: %v", err)
				}
				return
			}
			renewed, err := managers[0].cache.RenewDatabasePublisherLease(ctx, primaryPublisherLease, owner, ttl)
			if err != nil || !renewed {
				owned = false
				return
			}
		}
	}
	publish()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			publish()
		}
	}
}

func (r *Runtime) consumeReplica(ctx context.Context, replica config.DatabaseReplicaConfig, cache *service.CacheManager, nodeID string, primaryServer, primaryUsers *database.Store) {
	defer r.wg.Done()
	for ctx.Err() == nil {
		serverStore, usersStore, closeReplica, err := database.OpenMixedModeReplica(replica)
		if err != nil {
			log.Printf("WARNING: database replica %q is unavailable; synchronization will retry", replica.Name)
			if !waitReplicationRetry(ctx) {
				return
			}
			continue
		}
		serverManager, serverErr := NewManager(serverStore, cache, nodeID, primaryChangeStream, ServerDatabase)
		usersManager, usersErr := NewManager(usersStore, cache, nodeID, primaryChangeStream, UsersDatabase)
		if serverErr != nil || usersErr != nil {
			closeReplicaDatabase(replica.Name, closeReplica)
			log.Printf("WARNING: database replica %q could not initialize synchronization; retrying", replica.Name)
			if !waitReplicationRetry(ctx) {
				return
			}
			continue
		}
		replicaID := nodeID + ":" + replica.Name
		group := streamGroup(nodeID, replica.Name, "primary")
		if err := serverManager.EnsureConsumerGroupFromLatest(ctx, group); err != nil {
			closeReplicaDatabase(replica.Name, closeReplica)
			log.Printf("WARNING: database replica %q could not establish its primary snapshot cursor; retrying", replica.Name)
			if !waitReplicationRetry(ctx) {
				return
			}
			continue
		}
		primaryManager, err := NewManager(primaryServer, cache, safeRuntimeName(nodeID), primaryChangeStream, ServerDatabase)
		if err != nil {
			closeReplicaDatabase(replica.Name, closeReplica)
			log.Printf("WARNING: database replica %q could not inspect the primary sequence; retrying", replica.Name)
			if !waitReplicationRetry(ctx) {
				return
			}
			continue
		}
		serverSnapshotMarker := snapshotMarkerID(primarySnapshotSourceID, replicaID, ServerDatabase)
		serverSnapshotState, err := snapshotMarker(ctx, serverManager, serverSnapshotMarker)
		if err != nil {
			closeReplicaDatabase(replica.Name, closeReplica)
			log.Printf("WARNING: database replica %q could not read its snapshot state; retrying", replica.Name)
			if !waitReplicationRetry(ctx) {
				return
			}
			continue
		}
		usersSnapshotMarker := snapshotMarkerID(primarySnapshotSourceID, replicaID, UsersDatabase)
		usersSnapshotState, err := snapshotMarker(ctx, usersManager, usersSnapshotMarker)
		if err != nil {
			closeReplicaDatabase(replica.Name, closeReplica)
			log.Printf("WARNING: database replica %q could not read its users snapshot state; retrying", replica.Name)
			if !waitReplicationRetry(ctx) {
				return
			}
			continue
		}
		snapshotNeeded := serverSnapshotState != "complete" || usersSnapshotState != "complete"
		var snapshotBaseline int64
		if snapshotNeeded {
			snapshotBaseline, err = primaryManager.CurrentCommitSequence(ctx)
			if err != nil {
				closeReplicaDatabase(replica.Name, closeReplica)
				log.Printf("WARNING: database replica %q could not read its snapshot sequence; retrying", replica.Name)
				if !waitReplicationRetry(ctx) {
					return
				}
				continue
			}
			if err := serverManager.SetReplicaCommitSequence(ctx, snapshotBaseline); err != nil {
				closeReplicaDatabase(replica.Name, closeReplica)
				log.Printf("WARNING: database replica %q could not save its snapshot sequence; retrying", replica.Name)
				if !waitReplicationRetry(ctx) {
					return
				}
				continue
			}
		}
		snapshot := BootstrapSnapshot
		if snapshotNeeded {
			snapshot = RefreshSnapshot
		}
		if err := snapshot(ctx, primaryServer, serverManager, ServerDatabase, primarySnapshotSourceID, replicaID, func(ctx context.Context, tx *sql.Tx, event Event) error {
			return ApplyRowEvent(ctx, tx, serverStore, ServerDatabase, event)
		}); err != nil {
			closeReplicaDatabase(replica.Name, closeReplica)
			log.Printf("WARNING: database replica %q snapshot is incomplete; synchronization will retry: %v", replica.Name, err)
			if !waitReplicationRetry(ctx) {
				return
			}
			continue
		}
		if err := snapshot(ctx, primaryUsers, usersManager, UsersDatabase, primarySnapshotSourceID, replicaID, func(ctx context.Context, tx *sql.Tx, event Event) error {
			return ApplyRowEvent(ctx, tx, usersStore, UsersDatabase, event)
		}); err != nil {
			closeReplicaDatabase(replica.Name, closeReplica)
			log.Printf("WARNING: database replica %q snapshot is incomplete; synchronization will retry: %v", replica.Name, err)
			if !waitReplicationRetry(ctx) {
				return
			}
			continue
		}
		for ctx.Err() == nil {
			if err := serverManager.EnsureConsumerGroup(ctx, group); err != nil {
				log.Printf("WARNING: database replica %q could not join the primary change stream; retrying", replica.Name)
				break
			}
			if _, err := consumeReplicaOnce(ctx, cache, group, nodeID, serverManager, usersManager, serverStore, usersStore); err != nil {
				log.Printf("WARNING: database replica %q failed to apply a primary change; delivery will retry", replica.Name)
				break
			}
		}
		closeReplicaDatabase(replica.Name, closeReplica)
		if !waitReplicationRetry(ctx) {
			return
		}
	}
}

func consumeReplicaOnce(ctx context.Context, cache *service.CacheManager, group, consumer string, serverManager, usersManager *Manager, serverStore, usersStore *database.Store) (int, error) {
	events, err := cache.ReadPendingDatabaseChanges(ctx, primaryChangeStream, group, consumer, replicationBatch)
	if err != nil {
		return 0, err
	}
	if len(events) == 0 {
		events, err = cache.ReadDatabaseChanges(ctx, primaryChangeStream, group, consumer, replicationBatch, time.Second)
		if err != nil {
			return 0, err
		}
	}
	processed := 0
	for _, event := range events {
		lastApplied, err := serverManager.CurrentCommitSequence(ctx)
		if err != nil {
			return processed, err
		}
		if event.CommitSequence <= lastApplied {
			if err := cache.AcknowledgeDatabaseChanges(ctx, primaryChangeStream, group, event.MessageID); err != nil {
				return processed, err
			}
			processed++
			continue
		}
		if event.CommitSequence != lastApplied+1 {
			return processed, fmt.Errorf("replication commit sequence gap: received %d after %d", event.CommitSequence, lastApplied)
		}
		manager, store, kind := serverManager, serverStore, ServerDatabase
		if event.Database == string(UsersDatabase) {
			manager, store, kind = usersManager, usersStore, UsersDatabase
		} else if event.Database != string(ServerDatabase) {
			return processed, fmt.Errorf("unsupported replicated database %q", event.Database)
		}
		if err := manager.ApplyRemoteEvent(ctx, event, func(ctx context.Context, tx *sql.Tx, event Event) error {
			return ApplyRowEvent(ctx, tx, store, kind, event)
		}); err != nil {
			return processed, err
		}
		if err := serverManager.SetReplicaCommitSequence(ctx, event.CommitSequence); err != nil {
			return processed, err
		}
		if err := cache.AcknowledgeDatabaseChanges(ctx, primaryChangeStream, group, event.MessageID); err != nil {
			return processed, err
		}
		processed++
	}
	return processed, nil
}

func closeReplicaDatabase(name string, closeReplica func() error) {
	if closeReplica == nil {
		return
	}
	if err := closeReplica(); err != nil {
		log.Printf("WARNING: failed to close database replica %q after synchronization: %v", name, err)
	}
}

func streamGroup(nodeID, replica, kind string) string {
	return safeRuntimeName("replica-" + nodeID + "-" + replica + "-" + kind)
}

func safeRuntimeName(value string) string {
	value = strings.TrimSpace(value)
	var result strings.Builder
	for _, character := range value {
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' || character >= '0' && character <= '9' || strings.ContainsRune("._:-", character) {
			result.WriteRune(character)
		} else {
			result.WriteByte('-')
		}
	}
	if result.Len() == 0 {
		return "default"
	}
	name := result.String()
	if len(name) > 128 {
		name = name[:128]
	}
	return name
}

func waitReplicationRetry(ctx context.Context) bool {
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
