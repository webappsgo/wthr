package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/webappsgo/wthr/src/config"
)

type recoveryRuntime struct {
	mu          sync.RWMutex
	since       time.Time
	attempts    int
	lastAttempt *time.Time
	nextAttempt *time.Time
	exhausted   bool
}

type RecoveryStatus struct {
	Since       time.Time
	Attempts    int
	LastAttempt *time.Time
	NextAttempt *time.Time
	Exhausted   bool
}

func (ddb *DualDB) RecoveryStatus() RecoveryStatus {
	if ddb == nil {
		return RecoveryStatus{}
	}
	ddb.recoveryMu.Lock()
	runtime := ddb.recoveryRun
	ddb.recoveryMu.Unlock()
	if runtime == nil {
		return RecoveryStatus{}
	}
	runtime.mu.RLock()
	defer runtime.mu.RUnlock()
	status := RecoveryStatus{Since: runtime.since, Attempts: runtime.attempts, Exhausted: runtime.exhausted}
	if runtime.lastAttempt != nil {
		value := *runtime.lastAttempt
		status.LastAttempt = &value
	}
	if runtime.nextAttempt != nil {
		value := *runtime.nextAttempt
		status.NextAttempt = &value
	}
	return status
}

func (ddb *DualDB) BeginRecovery(since time.Time) {
	if ddb == nil {
		return
	}
	if since.IsZero() {
		since = time.Now().UTC()
	}
	ddb.recoveryMu.Lock()
	defer ddb.recoveryMu.Unlock()
	ddb.recoveryRun = &recoveryRuntime{since: since.UTC()}
}

func (ddb *DualDB) TryLocalRecovery(ctx context.Context, retryInterval time.Duration, maxAttempts int) (bool, error) {
	if ddb == nil || ddb.Mirror != nil {
		return false, errors.New("local database recovery is unavailable")
	}
	stores := []*Store{ddb.GetServerStore(), ddb.GetUsersStore()}
	var since time.Time
	needsRecovery := false
	for _, store := range stores {
		if store == nil || !store.InMaintenance() {
			continue
		}
		needsRecovery = true
		started := store.MaintenanceSince()
		if !started.IsZero() && (since.IsZero() || started.Before(since)) {
			since = started
		}
	}
	if !needsRecovery {
		return false, nil
	}
	if retryInterval <= 0 {
		return false, errors.New("local database recovery interval is invalid")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	versions := make([]uint64, len(stores))
	for index, store := range stores {
		if store == nil {
			return false, errors.New("local database recovery store is unavailable")
		}
		versions[index], _ = store.maintenanceSnapshot()
	}
	ddb.recoveryMu.Lock()
	if ddb.recoveryRun == nil {
		if since.IsZero() {
			since = time.Now().UTC()
		}
		ddb.recoveryRun = &recoveryRuntime{since: since}
	}
	runtime := ddb.recoveryRun
	ddb.recoveryMu.Unlock()
	markExhaustedAtLimit := func() {
		runtime.mu.Lock()
		if maxAttempts > 0 && runtime.attempts >= maxAttempts {
			runtime.exhausted = true
			runtime.nextAttempt = nil
		}
		runtime.mu.Unlock()
	}
	runtime.mu.Lock()
	if runtime.exhausted || (runtime.nextAttempt != nil && time.Now().Before(*runtime.nextAttempt)) {
		runtime.mu.Unlock()
		return false, nil
	}
	if maxAttempts > 0 && runtime.attempts >= maxAttempts {
		runtime.exhausted = true
		runtime.nextAttempt = nil
		runtime.mu.Unlock()
		return false, nil
	}
	now := time.Now().UTC()
	runtime.attempts++
	runtime.lastAttempt = &now
	if maxAttempts > 0 && runtime.attempts >= maxAttempts {
		runtime.nextAttempt = nil
	} else {
		next := now.Add(retryInterval)
		runtime.nextAttempt = &next
	}
	runtime.mu.Unlock()

	for _, store := range stores {
		if err := store.Probe(ctx); err != nil {
			markExhaustedAtLimit()
			return false, err
		}
	}
	exited := make([]*Store, 0, len(stores))
	for index, store := range stores {
		if !store.exitMaintenanceIfUnchanged(versions[index]) {
			for _, recoveredStore := range exited {
				recoveredStore.EnterMaintenance()
			}
			markExhaustedAtLimit()
			return false, errors.New("local database maintenance state changed during recovery")
		}
		exited = append(exited, store)
	}
	for _, store := range stores {
		if store.InMaintenance() {
			for _, recoveredStore := range exited {
				recoveredStore.EnterMaintenance()
			}
			markExhaustedAtLimit()
			return false, errors.New("local database failed stability check during recovery")
		}
	}
	runtime.mu.Lock()
	runtime.attempts = 0
	runtime.lastAttempt = nil
	runtime.nextAttempt = nil
	runtime.exhausted = false
	runtime.mu.Unlock()
	return true, nil
}

func (ddb *DualDB) TryRemoteRecovery(ctx context.Context, retryInterval time.Duration, maxAttempts int) (bool, error) {
	if ddb == nil || ddb.Mirror == nil {
		return false, errors.New("remote database recovery is unavailable")
	}
	if ddb.Mirror.State() == "connected" {
		return true, nil
	}
	if ddb.remoteDriver == "" || retryInterval <= 0 {
		return false, errors.New("remote database recovery configuration is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ddb.recoveryMu.Lock()
	defer ddb.recoveryMu.Unlock()
	if ddb.recoveryRun == nil {
		ddb.recoveryRun = &recoveryRuntime{since: time.Now().UTC()}
	}
	runtime := ddb.recoveryRun
	runtime.mu.Lock()
	if runtime.exhausted || (runtime.nextAttempt != nil && time.Now().Before(*runtime.nextAttempt)) {
		runtime.mu.Unlock()
		return false, nil
	}
	if maxAttempts > 0 && runtime.attempts >= maxAttempts {
		runtime.exhausted = true
		runtime.nextAttempt = nil
		runtime.mu.Unlock()
		return false, nil
	}
	now := time.Now().UTC()
	runtime.attempts++
	runtime.lastAttempt = &now
	if maxAttempts > 0 && runtime.attempts >= maxAttempts {
		runtime.nextAttempt = nil
	} else {
		next := now.Add(retryInterval)
		runtime.nextAttempt = &next
	}
	runtime.mu.Unlock()

	if err := ddb.reconnectRemote(ctx); err != nil {
		runtime.mu.Lock()
		if maxAttempts > 0 && runtime.attempts >= maxAttempts {
			runtime.exhausted = true
			runtime.nextAttempt = nil
		}
		runtime.mu.Unlock()
		return false, err
	}
	runtime.mu.Lock()
	runtime.attempts = 0
	runtime.lastAttempt = nil
	runtime.nextAttempt = nil
	runtime.exhausted = false
	runtime.mu.Unlock()
	ddb.serverStore.ExitMaintenance()
	ddb.usersStore.ExitMaintenance()
	return true, nil
}

func (ddb *DualDB) reconnectRemote(ctx context.Context) error {
	driver := strings.ToLower(strings.TrimSpace(ddb.remoteDriver))
	if value, exists, err := config.ReadSetting("server.database.driver"); err == nil && exists && settingText(value) != "" {
		driver = strings.ToLower(settingText(value))
	}
	urlValue, _, err := config.ReadSetting("server.database.url")
	if err != nil {
		return fmt.Errorf("read remote database URL: %w", err)
	}
	connectionURL := settingText(urlValue)
	if connectionURL == "" {
		connectionURL = ddb.remoteURL
	}
	readString := func(key string) string {
		value, _, _ := config.ReadSetting(key)
		return settingText(value)
	}
	portValue, _, err := config.ReadSetting("server.database.port")
	if err != nil {
		return fmt.Errorf("read remote database port: %w", err)
	}
	port, err := strconv.Atoi(settingText(portValue))
	if err != nil && settingText(portValue) != "" {
		return fmt.Errorf("parse remote database port: %w", err)
	}
	open := func(prefix string) (*sql.DB, error) {
		return openConfiguredScoped(driver, connectionURL, readString("server.database.host"), port, readString("server.database.name"), readString("server.database.username"), readString("server.database.password"), readString("server.database.sslmode"), prefix)
	}
	serverDB, err := open("srv_")
	if err != nil {
		return err
	}
	usersDB, err := open("usr_")
	if err != nil {
		_ = serverDB.Close()
		return err
	}
	configurePool(serverDB)
	configurePool(usersDB)
	closeOnFailure := true
	defer func() {
		if closeOnFailure {
			_ = serverDB.Close()
			_ = usersDB.Close()
		}
	}()
	if err := PingWithTimeout(serverDB); err != nil {
		return err
	}
	if err := PingWithTimeout(usersDB); err != nil {
		return err
	}
	roleColumnExists, err := remoteColumnExists(usersDB, driver, "usr_users", "role_id")
	if err != nil {
		return err
	}
	if err := initializeRemoteSchema(serverDB, driver); err != nil {
		return err
	}
	hasRemoteData, err := remoteDatabaseHasApplicationData(serverDB, usersDB)
	if err != nil {
		return err
	}
	if !hasRemoteData {
		if err := migrateLocalSQLiteData(ddb.dataDir, serverDB, usersDB); err != nil {
			return err
		}
	}
	if err := migrateUserRoles(usersDB, "usr_", !roleColumnExists); err != nil {
		return err
	}
	if err := migrateLegacyPasskeyState(usersDB, "usr_"); err != nil {
		return err
	}
	if err := migrateLegacyTOTPCredentials(usersDB, "usr_"); err != nil {
		return err
	}
	if err := migrateLegacyRecoveryKeys(usersDB, "usr_"); err != nil {
		return err
	}
	if err := migrateLegacyAdminRecoveryKeys(usersDB, "usr_"); err != nil {
		return err
	}
	if err := migrateLegacyRecoveryAcknowledgements(usersDB, "usr_"); err != nil {
		return err
	}
	if RemoteDatabaseDialect(serverDB) == "postgres" {
		if err := synchronizePostgresSequences(serverDB); err != nil {
			return err
		}
	}
	oldServer := ddb.remoteServer.Swap(serverDB)
	oldUsers := ddb.remoteUsers.Swap(usersDB)
	if err := ddb.Mirror.Recover(ctx, serverDB, usersDB); err != nil {
		ddb.remoteServer.Store(oldServer)
		ddb.remoteUsers.Store(oldUsers)
		return err
	}
	closeOnFailure = false
	if oldServer != nil && oldServer != serverDB {
		_ = oldServer.Close()
	}
	if oldUsers != nil && oldUsers != usersDB && oldUsers != oldServer {
		_ = oldUsers.Close()
	}
	return nil
}
