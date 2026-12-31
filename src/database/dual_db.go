package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/paths"
	_ "modernc.org/sqlite"
)

// DualDB holds connections to both server and users databases per AI.md requirements
type DualDB struct {
	// Server database (server.db) - admin sessions, config, scheduler, audit log, etc.
	Server *sql.DB

	// Users database (users.db) - Server Admins, user accounts, tokens, sessions, passkeys, etc.
	Users *sql.DB

	serverStore  *Store
	usersStore   *Store
	Mirror       *LocalSQLiteMirror
	remoteServer atomic.Pointer[sql.DB]
	remoteUsers  atomic.Pointer[sql.DB]
	remoteDriver string
	remoteURL    string
	dataDir      string
	recoveryMu   sync.Mutex
	recoveryRun  *recoveryRuntime
}

// InitDualDB initializes both server and users databases
// AI.md: Database paths must be {data_dir}/db/server.db and {data_dir}/db/users.db
func InitDualDB(dataDir string) (*DualDB, error) {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = "./data"
	}
	if err := seedDatabaseEnvironmentOnFirstRun(dataDir); err != nil {
		return initRemoteDualDB("invalid", "", dataDir)
	}
	if err := normalizeLibSQLConnectionSettings(); err != nil {
		return initRemoteDualDB("invalid", "jdbc:invalid", dataDir)
	}
	driverValue, _, driverErr := config.ReadSetting("db.driver")
	urlValue, _, urlErr := config.ReadSetting("db.url")
	if driverErr != nil || urlErr != nil {
		return nil, fmt.Errorf("read configured database connection: %w", errors.Join(driverErr, urlErr))
	}
	driver := strings.ToLower(settingText(driverValue))
	connectionURL := settingText(urlValue)
	if driver != "" && driver != "file" && driver != "sqlite" || remoteURLScheme(connectionURL) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(connectionURL)), "jdbc:") {
		return initRemoteDualDB(driver, connectionURL, dataDir)
	}
	if dataDir == "" {
		dataDir = "./data"
	}

	// AI.md requirements: Databases go in {data_dir}/db/ subdirectory
	dbDir := filepath.Join(dataDir, "db")
	if err := os.MkdirAll(dbDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create database directory: %w", err)
	}

	serverDBPath := filepath.Join(dbDir, "server.db")
	usersDBPath := filepath.Join(dbDir, "users.db")

	log.Printf("Initializing dual databases:")
	log.Printf("  Server DB: %s", serverDBPath)
	log.Printf("  Users DB:  %s", usersDBPath)

	// Initialize server database
	serverStore, err := initServerDB(serverDBPath)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize server database: %w", err)
	}
	serverDB := serverStore.DB()

	// Initialize users database
	usersStore, err := initUsersDB(usersDBPath)
	if err != nil {
		_ = serverStore.Close()
		return nil, fmt.Errorf("failed to initialize users database: %w", err)
	}
	usersDB := usersStore.DB()

	return &DualDB{
		Server:      serverDB,
		Users:       usersDB,
		serverStore: serverStore,
		usersStore:  usersStore,
	}, nil
}

func seedDatabaseEnvironmentOnFirstRun(dataDir string) error {
	dbVars := []string{"DB_TYPE", "DB_HOST", "DB_PORT", "DB_NAME", "DB_USER", "DB_PASSWORD", "DB_TOKEN"}
	setDBVars := environmentValues(dbVars)
	localPath := filepath.Join(dataDir, "db", "server.db")
	if _, err := os.Stat(localPath); err == nil {
		warnIgnoredDatabaseEnvironment(setDBVars)
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	_, savedURLExists, err := config.ReadSetting("db.url")
	if err != nil {
		return err
	}
	savedDriverValue, savedDriverExists, err := config.ReadSetting("db.driver")
	if err != nil {
		return err
	}
	savedDriver := strings.ToLower(settingText(savedDriverValue))
	if savedURLExists {
		warnIgnoredDatabaseEnvironment(setDBVars)
		return nil
	}
	if savedDriverExists && savedDriver != "" && savedDriver != "file" && savedDriver != "sqlite" {
		if os.Getenv("DATABASE_URL") != "" || len(setDBVars) != 0 {
			warnIgnoredDatabaseEnvironment(setDBVars)
		}
		return nil
	}
	if envURL := strings.TrimSpace(os.Getenv("DATABASE_URL")); envURL != "" {
		var parsed *DatabaseConfig
		if isLibSQLURLScheme(envURL) {
			parsed = &DatabaseConfig{Type: "libsql"}
		} else {
			parsed, err = ParseConnectionString(envURL)
			if err != nil {
				if saveErr := config.WriteSetting("db.url", envURL); saveErr != nil {
					return saveErr
				}
				if saveErr := config.WriteSetting("db.driver", "invalid"); saveErr != nil {
					return saveErr
				}
				return nil
			}
		}
		if parsed.Type != "sqlite" && parsed.Type != "postgres" && parsed.Type != "mysql" && parsed.Type != "mssql" && parsed.Type != "libsql" {
			return fmt.Errorf("DATABASE_URL uses an unsupported database driver")
		}
		ignored := environmentNames(setDBVars)
		for _, name := range []string{"DB_TYPE"} {
			value := strings.TrimSpace(os.Getenv(name))
			if value == "" {
				continue
			}
			hint, hintErr := normalizeEnvironmentDatabaseDriver(value)
			if hintErr != nil || hint != parsed.Type {
				ignored = appendUniqueEnvironmentName(ignored, name)
			}
		}
		if len(ignored) != 0 {
			log.Printf("WARNING: DATABASE_URL takes precedence; ignored variables: %s", strings.Join(ignored, ", "))
		}
		if err := config.WriteSetting("db.driver", parsed.Type); err != nil {
			return fmt.Errorf("save first-run database driver: %w", err)
		}
		if err := config.WriteSetting("db.url", envURL); err != nil {
			return fmt.Errorf("save first-run database URL: %w", err)
		}
		return nil
	}
	if len(setDBVars) == 0 && strings.TrimSpace(os.Getenv("DB_TYPE")) == "" {
		return nil
	}
	driverText := strings.TrimSpace(os.Getenv("DB_TYPE"))
	driver, err := normalizeEnvironmentDatabaseDriver(driverText)
	if err != nil {
		return err
	}
	host := strings.TrimSpace(os.Getenv("DB_HOST"))
	if driver == "" {
		if strings.HasPrefix(strings.ToLower(host), "file:") || filepath.IsAbs(host) {
			driver = "sqlite"
		} else if host != "" {
			if err := config.WriteSetting("db.host", host); err != nil {
				return err
			}
			if err := config.WriteSetting("db.driver", "invalid"); err != nil {
				return err
			}
			return nil
		}
	}
	if driver == "sqlite" && host != "" {
		if err := config.WriteSetting("db.url", host); err != nil {
			return fmt.Errorf("save first-run SQLite path: %w", err)
		}
		return config.WriteSetting("db.driver", "sqlite")
	}
	if driver == "" {
		if len(setDBVars) != 0 {
			if err := config.WriteSetting("db.driver", "invalid"); err != nil {
				return err
			}
			return nil
		}
		return nil
	}
	if err := config.WriteSetting("db.driver", driver); err != nil {
		return fmt.Errorf("save first-run database driver: %w", err)
	}
	values := []struct {
		env, key string
		parseInt bool
	}{
		{"DB_HOST", "db.host", false}, {"DB_PORT", "db.port", true}, {"DB_NAME", "db.name", false},
		{"DB_USER", "db.username", false}, {"DB_PASSWORD", "db.password", false}, {"DB_TOKEN", "db.token", false},
	}
	for _, item := range values {
		value := strings.TrimSpace(os.Getenv(item.env))
		if value == "" {
			continue
		}
		if item.parseInt {
			port, parseErr := strconv.Atoi(value)
			if parseErr != nil || port < 1 || port > 65535 {
				return fmt.Errorf("invalid %s", item.env)
			}
			if err := config.WriteSetting(item.key, port); err != nil {
				return fmt.Errorf("save first-run %s: %w", item.env, err)
			}
			continue
		}
		if err := config.WriteSetting(item.key, value); err != nil {
			return fmt.Errorf("save first-run %s: %w", item.env, err)
		}
	}
	return nil
}

func appendUniqueEnvironmentName(names []string, value string) []string {
	for _, name := range names {
		if name == value {
			return names
		}
	}
	return append(names, value)
}

func environmentValues(names []string) map[string]string {
	values := make(map[string]string)
	for _, name := range names {
		if value := os.Getenv(name); strings.TrimSpace(value) != "" {
			values[name] = value
		}
	}
	return values
}

func environmentNames(values map[string]string) []string {
	names := make([]string, 0, len(values))
	for _, name := range []string{"DB_TYPE", "DB_HOST", "DB_PORT", "DB_NAME", "DB_USER", "DB_PASSWORD", "DB_TOKEN"} {
		if _, ok := values[name]; ok {
			names = append(names, name)
		}
	}
	return names
}

func warnIgnoredDatabaseEnvironment(values map[string]string) {
	envURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	var differing []string
	savedURL, savedURLExists, readErr := config.ReadSetting("db.url")
	if readErr == nil && savedURLExists {
		if envURL != "" && settingText(savedURL) != envURL {
			differing = append(differing, "DATABASE_URL")
		}
		if len(values) != 0 {
			differing = append(differing, environmentNames(values)...)
		}
	} else if envURL != "" {
		differing = append(differing, "DATABASE_URL")
	}
	if readErr == nil && !savedURLExists {
		fieldKeys := map[string]string{"DB_TYPE": "db.driver", "DB_HOST": "db.host", "DB_PORT": "db.port", "DB_NAME": "db.name", "DB_USER": "db.username", "DB_PASSWORD": "db.password", "DB_TOKEN": "db.token"}
		for _, name := range environmentNames(values) {
			key := fieldKeys[name]
			saved, exists, err := config.ReadSetting(key)
			if err == nil && exists && settingText(saved) != values[name] {
				if name == "DB_TYPE" {
					want, wantErr := normalizeEnvironmentDatabaseDriver(values[name])
					if wantErr == nil && strings.EqualFold(settingText(saved), want) {
						continue
					}
				}
				differing = append(differing, name)
			}
		}
	}
	if len(differing) != 0 {
		log.Printf("WARNING: saved database connection takes precedence; ignored variables differ: %s", strings.Join(differing, ", "))
	}
}

func normalizeEnvironmentDatabaseDriver(value string) (string, error) {
	aliases := map[string]string{"sqlite2": "sqlite", "sqlite3": "sqlite", "pgsql": "postgres", "postgresql": "postgres", "mariadb": "mysql", "turso": "libsql"}
	driver := strings.ToLower(strings.TrimSpace(value))
	if canonical, ok := aliases[driver]; ok {
		driver = canonical
	}
	switch driver {
	case "", "sqlite", "postgres", "mysql", "mssql", "libsql":
		return driver, nil
	}
	return "", fmt.Errorf("DB_TYPE uses an unsupported database driver")
}

func remoteURLScheme(connectionURL string) bool {
	connectionURL = strings.ToLower(strings.TrimSpace(connectionURL))
	return strings.HasPrefix(connectionURL, "postgres://") || strings.HasPrefix(connectionURL, "postgresql://") || strings.HasPrefix(connectionURL, "mysql://") || strings.HasPrefix(connectionURL, "mariadb://") || strings.HasPrefix(connectionURL, "sqlserver://") || strings.HasPrefix(connectionURL, "mssql://") || isLibSQLURLScheme(connectionURL)
}

func isLibSQLURLScheme(connectionURL string) bool {
	connectionURL = strings.ToLower(strings.TrimSpace(connectionURL))
	return strings.HasPrefix(connectionURL, "libsql://") || strings.HasPrefix(connectionURL, "https://") || strings.HasPrefix(connectionURL, "http://")
}

func normalizeLibSQLConnectionSettings() error {
	driverValue, driverExists, err := config.ReadSetting("db.driver")
	if err != nil {
		return fmt.Errorf("read configured database driver: %w", err)
	}
	urlValue, urlExists, err := config.ReadSetting("db.url")
	if err != nil {
		return fmt.Errorf("read configured database URL: %w", err)
	}
	driver := strings.ToLower(settingText(driverValue))
	connectionURL := settingText(urlValue)
	parsedURL, parseErr := url.Parse(connectionURL)
	urlScheme := ""
	if parseErr == nil && parsedURL != nil {
		urlScheme = strings.ToLower(parsedURL.Scheme)
	}
	isLibSQL := driver == "libsql" || driver == "turso" || ((driver == "" || driver == "file" || driver == "sqlite") && (urlScheme == "libsql" || urlScheme == "http" || urlScheme == "https"))
	if !isLibSQL {
		return nil
	}
	if driver != "libsql" {
		if err := config.WriteSetting("db.driver", "libsql"); err != nil {
			return fmt.Errorf("normalize libSQL database driver: %w", err)
		}
	}
	if connectionURL == "" {
		return nil
	}
	if parseErr != nil || parsedURL.Hostname() == "" {
		return fmt.Errorf("invalid libSQL server URL")
	}
	query := parsedURL.Query()
	var urlToken string
	hasURLToken := false
	for key := range query {
		if strings.EqualFold(key, "tls") {
			return fmt.Errorf("db.url contains forbidden libSQL query parameter %q", key)
		}
		if !strings.EqualFold(key, "authtoken") && !strings.EqualFold(key, "auth_token") && !strings.EqualFold(key, "jwt") {
			continue
		}
		hasURLToken = true
		for _, value := range query[key] {
			if urlToken != "" && urlToken != value {
				return fmt.Errorf("db.url contains conflicting libSQL authentication parameters")
			}
			urlToken = value
		}
		query.Del(key)
	}
	if hasURLToken {
		savedToken, tokenExists, err := config.ReadSetting("db.token")
		if err != nil {
			return fmt.Errorf("read libSQL authentication token: %w", err)
		}
		if !tokenExists || settingText(savedToken) == "" {
			if err := config.WriteSetting("db.token", urlToken); err != nil {
				return fmt.Errorf("store libSQL authentication token: %w", err)
			}
		} else if settingText(savedToken) != urlToken {
			log.Printf("WARNING: db.url token was dropped because db.token already has a value")
		}
		parsedURL.RawQuery = query.Encode()
		connectionURL = parsedURL.String()
		if err := config.WriteSetting("db.url", connectionURL); err != nil {
			return fmt.Errorf("remove libSQL token from db.url: %w", err)
		}
	}
	if !urlExists && !driverExists {
		return nil
	}
	ca, _, err := config.ReadSetting("db.ssl_ca")
	if err != nil {
		return fmt.Errorf("read database CA setting: %w", err)
	}
	if settingText(ca) != "" {
		log.Printf("WARNING: db.ssl_ca is ignored for libSQL; install a private CA in the system trust store")
	}
	return nil
}

// RemoteDatabaseConfigured reports whether server.yml or secrets.yml selects
// a shared PostgreSQL or MySQL database.
func RemoteDatabaseConfigured() bool {
	driverValue, _, _ := config.ReadSetting("db.driver")
	urlValue, _, _ := config.ReadSetting("db.url")
	driver := strings.ToLower(settingText(driverValue))
	envDriver := strings.ToLower(strings.TrimSpace(os.Getenv("DB_TYPE")))
	return remoteURLScheme(settingText(urlValue)) || remoteURLScheme(os.Getenv("DATABASE_URL")) || driver == "postgres" || driver == "postgresql" || driver == "pgsql" || driver == "mysql" || driver == "mariadb" || driver == "mssql" || driver == "sqlserver" || driver == "libsql" || driver == "turso" || envDriver == "libsql" || envDriver == "turso"
}

func initRemoteDualDB(driver, connectionURL, dataDir string) (*DualDB, error) {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = "./data"
	}
	configuredMirrorPath, configuredMirrorPathExists, err := config.ReadSetting("db.cache.path")
	if err != nil {
		return nil, fmt.Errorf("read configured database mirror path: %w", err)
	}
	mirrorPath := settingText(configuredMirrorPath)
	if !configuredMirrorPathExists || strings.TrimSpace(mirrorPath) == "" {
		mirrorPath = config.DefaultDatabaseMirrorConfig().Path
	}
	mirrorPath = resolveLocalMirrorPath(dataDir, mirrorPath)
	mirror, err := OpenLocalSQLiteMirrorAt(mirrorPath)
	if err != nil {
		return nil, fmt.Errorf("initialize remote database mirror: %w", err)
	}
	keepMirror := false
	defer func() {
		if !keepMirror {
			_ = mirror.Close()
		}
	}()
	readString := func(key string) string {
		value, _, _ := config.ReadSetting(key)
		return settingText(value)
	}
	portValue, _, _ := config.ReadSetting("db.port")
	port, _ := strconv.Atoi(settingText(portValue))
	openScoped := func(prefix string) (*sql.DB, error) {
		return openConfiguredScoped(driver, connectionURL, readString("db.host"), port, readString("db.name"), readString("db.username"), readString("db.password"), readString("db.sslmode"), prefix)
	}
	serverDB, err := openScoped("srv_")
	if err != nil {
		logDatabaseConnectionFailure(driver, connectionURL)
		keepMirror = true
		return remoteUnavailableDualDBConfigured(mirror, err, driver, connectionURL, dataDir), nil
	}
	usersDB, err := openScoped("usr_")
	if err != nil {
		logDatabaseConnectionFailure(driver, connectionURL)
		_ = serverDB.Close()
		keepMirror = true
		return remoteUnavailableDualDBConfigured(mirror, err, driver, connectionURL, dataDir), nil
	}
	configurePool(serverDB)
	configurePool(usersDB)
	if err := PingWithTimeout(serverDB); err != nil {
		logDatabaseConnectionFailure(driver, connectionURL)
		keepMirror = true
		return remoteUnavailableDualDBWithConfig(mirror, err, serverDB, usersDB, driver, connectionURL, dataDir), nil
	}
	if err := PingWithTimeout(usersDB); err != nil {
		logDatabaseConnectionFailure(driver, connectionURL)
		keepMirror = true
		return remoteUnavailableDualDBWithConfig(mirror, err, serverDB, usersDB, driver, connectionURL, dataDir), nil
	}
	if err := initializeRemoteSchema(serverDB, driver); err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, fmt.Errorf("initialize configured remote database schema: %w", err)
	}
	if err := mirror.Snapshot(context.Background(), serverDB, usersDB); err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, fmt.Errorf("synchronize local database mirror: %w", err)
	}
	mirror.SetState("connected", nil)
	maxAge := configuredMirrorMaxAge()
	ddb := &DualDB{Mirror: mirror, remoteDriver: driver, remoteURL: connectionURL, dataDir: dataDir}
	ddb.remoteServer.Store(serverDB)
	ddb.remoteUsers.Store(usersDB)
	routedServer := newMirrorRoutingDBRef(&ddb.remoteServer, mirror, false, maxAge)
	routedUsers := newMirrorRoutingDBRef(&ddb.remoteUsers, mirror, true, maxAge)
	serverStore := NewStore(routedServer)
	usersStore := NewStore(routedUsers)
	keepMirror = true
	ddb.Server, ddb.Users, ddb.serverStore, ddb.usersStore = routedServer, routedUsers, serverStore, usersStore
	return ddb, nil
}

func logDatabaseConnectionFailure(driver, connectionURL string) {
	if strings.TrimSpace(connectionURL) != "" && !isLibSQLURLScheme(connectionURL) {
		if _, err := ParseConnectionString(connectionURL); err != nil {
			log.Printf("ERROR: db.url is rejected; use the URL form or the driver's native form; starting in maintenance mode")
			return
		}
	}
	if strings.EqualFold(strings.TrimSpace(driver), "invalid") && strings.TrimSpace(connectionURL) == "" {
		if strings.TrimSpace(os.Getenv("DB_HOST")) != "" && strings.TrimSpace(os.Getenv("DB_TYPE")) == "" {
			log.Printf("ERROR: DB_HOST requires DB_TYPE; starting in maintenance mode")
			return
		}
		if value := strings.TrimSpace(os.Getenv("DB_TYPE")); value != "" {
			if _, err := normalizeEnvironmentDatabaseDriver(value); err != nil {
				log.Printf("ERROR: DB_TYPE is unsupported; starting in maintenance mode")
				return
			}
		}
		if strings.TrimSpace(os.Getenv("DB_PORT")) != "" {
			log.Printf("ERROR: DB_PORT is invalid; starting in maintenance mode")
			return
		}
	}
	log.Printf("ERROR: database connection from db.url or db fields is unavailable; starting in maintenance mode")
}

func configuredMirrorMaxAge() time.Duration {
	value, exists, err := config.ReadSetting("db.cache.max_age")
	if err != nil || !exists || strings.TrimSpace(settingText(value)) == "" {
		parsed, _ := time.ParseDuration(config.DefaultDatabaseMirrorConfig().MaxAge)
		return parsed
	}
	parsed, err := time.ParseDuration(settingText(value))
	if err != nil || parsed <= 0 {
		parsed, _ = time.ParseDuration(config.DefaultDatabaseMirrorConfig().MaxAge)
	}
	return parsed
}

func newMirrorRoutingDBRef(remote *atomic.Pointer[sql.DB], mirror *LocalSQLiteMirror, users bool, maxAge time.Duration) *sql.DB {
	db := sql.OpenDB(mirrorRoutingConnector{remoteRef: remote, mirror: mirror, users: users, maxAge: maxAge})
	driverName := "sqlite"
	if current := remote.Load(); current != nil {
		driverName = RemoteDatabaseDialect(current)
	}
	remoteDBHandles.Store(db, driverName)
	prefix := "srv_"
	if users {
		prefix = "usr_"
	}
	remoteDBTablePrefixes.Store(db, prefix)
	configurePool(db)
	return db
}

func resolveLocalMirrorPath(dataDir, configuredPath string) string {
	if strings.TrimSpace(configuredPath) == "" {
		configuredPath = config.DefaultDatabaseMirrorConfig().Path
	}
	configuredPath = strings.ReplaceAll(configuredPath, "{data_dir}", dataDir)
	return paths.ResolvePath(configuredPath)
}

func remoteUnavailableDualDB(mirror *LocalSQLiteMirror, cause error) *DualDB {
	return remoteUnavailableDualDBWithHandles(mirror, cause, nil, nil)
}

func remoteUnavailableDualDBConfigured(mirror *LocalSQLiteMirror, cause error, driver, connectionURL, dataDir string) *DualDB {
	return remoteUnavailableDualDBWithConfig(mirror, cause, nil, nil, driver, connectionURL, dataDir)
}

func remoteUnavailableDualDBWithConfig(mirror *LocalSQLiteMirror, cause error, remoteServer, remoteUsers *sql.DB, driver, connectionURL, dataDir string) *DualDB {
	ddb := remoteUnavailableDualDBWithHandles(mirror, cause, remoteServer, remoteUsers)
	ddb.remoteDriver = driver
	ddb.remoteURL = connectionURL
	ddb.dataDir = dataDir
	ddb.recoveryRun = &recoveryRuntime{since: time.Now().UTC()}
	remoteDBHandles.Store(ddb.Server, driver)
	remoteDBHandles.Store(ddb.Users, driver)
	return ddb
}

func remoteUnavailableDualDBWithHandles(mirror *LocalSQLiteMirror, cause error, remoteServer, remoteUsers *sql.DB) *DualDB {
	state := "maintenance"
	if mirror.Status(context.Background()).Synced {
		state = "degraded"
	}
	mirror.SetState(state, cause)
	ddb := &DualDB{Mirror: mirror}
	if remoteServer != nil {
		ddb.remoteServer.Store(remoteServer)
	}
	if remoteUsers != nil {
		ddb.remoteUsers.Store(remoteUsers)
	}
	maxAge := configuredMirrorMaxAge()
	serverDB := newMirrorRoutingDBRef(&ddb.remoteServer, mirror, false, maxAge)
	usersDB := newMirrorRoutingDBRef(&ddb.remoteUsers, mirror, true, maxAge)
	serverStore := NewStore(serverDB)
	usersStore := NewStore(usersDB)
	if state == "maintenance" {
		if remoteServer == nil {
			serverStore.EnterMaintenance()
		}
		if remoteUsers == nil {
			usersStore.EnterMaintenance()
		}
	}
	ddb.Server, ddb.Users = serverDB, usersDB
	ddb.serverStore, ddb.usersStore = serverStore, usersStore
	return ddb
}

// InitializeRemoteReplicaSchema installs the standard prefixed server and users
// schemas on a configured Mixed Mode destination.
func InitializeRemoteReplicaSchema(db *sql.DB, driver string) error {
	if db == nil {
		return fmt.Errorf("replica database is unavailable")
	}
	if driver != "postgres" && driver != "postgresql" && driver != "pgsql" && driver != "mysql" && driver != "mariadb" && driver != "mssql" && driver != "sqlserver" {
		return fmt.Errorf("unsupported replica database driver %q", driver)
	}
	if err := initializeRemoteSchema(db, driver); err != nil {
		return err
	}
	return nil
}

func settingText(value any) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

// initServerDB initializes the server database with server schema
func initServerDB(path string) (*Store, error) {
	store, err := OpenSQLite(path, poolMaxOpen)
	if err != nil {
		return nil, fmt.Errorf("failed to open server database: %w", err)
	}
	db := store.DB()

	// AI.md requirements: every connection uses the standard pool configuration
	configurePool(db)

	// Test connection
	if err := PingWithTimeout(db); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to connect to server database: %w", err)
	}

	// Create the current server schema and its additive updates.
	if err := executeSchemaBase(db, ServerSchema, false); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to create server schema: %w", err)
	}
	if err := applySchemaUpdatesBeforeIndexes(db, serverSchemaUpdates); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to apply server schema updates: %w", err)
	}
	if err := applySchemaIndexes(db, serverSchemaUpdates); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to create server schema indexes: %w", err)
	}
	if err := executeSchemaBase(db, ServerSchema, true); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to create server indexes: %w", err)
	}

	return store, nil
}

// initUsersDB initializes the users database with users schema
func initUsersDB(path string) (*Store, error) {
	store, err := OpenSQLite(path, poolMaxOpen)
	if err != nil {
		return nil, fmt.Errorf("failed to open users database: %w", err)
	}
	db := store.DB()

	// AI.md requirements: every connection uses the standard pool configuration
	configurePool(db)

	// Test connection
	if err := PingWithTimeout(db); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to connect to users database: %w", err)
	}

	// Create the current users schema and its additive updates.
	if err := executeSchemaBase(db, UsersSchema, false); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to create users schema: %w", err)
	}
	if err := applySchemaUpdatesBeforeIndexes(db, usersSchemaUpdates); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to apply users schema updates: %w", err)
	}
	if err := applySchemaIndexes(db, usersSchemaUpdates); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to create users schema indexes: %w", err)
	}
	if err := executeSchemaBase(db, UsersSchema, true); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to create users indexes: %w", err)
	}

	return store, nil
}

func (ddb *DualDB) Close() error {
	var errs []string

	if ddb.serverStore != nil && ddb.serverStore.owned {
		if err := ddb.serverStore.Close(); err != nil {
			errs = append(errs, fmt.Sprintf("server db: %v", err))
		}
	} else if ddb.Server != nil {
		if err := ddb.Server.Close(); err != nil {
			errs = append(errs, fmt.Sprintf("server db: %v", err))
		}
	}

	if ddb.usersStore != nil && ddb.usersStore.owned && ddb.usersStore != ddb.serverStore {
		if err := ddb.usersStore.Close(); err != nil {
			errs = append(errs, fmt.Sprintf("users db: %v", err))
		}
	} else if (ddb.usersStore == nil || !ddb.usersStore.owned) && ddb.Users != nil && ddb.Users != ddb.Server {
		if err := ddb.Users.Close(); err != nil {
			errs = append(errs, fmt.Sprintf("users db: %v", err))
		}
	}
	closedRemote := make(map[*sql.DB]bool)
	for _, remoteDB := range []*sql.DB{ddb.remoteServer.Load(), ddb.remoteUsers.Load()} {
		if remoteDB == nil || closedRemote[remoteDB] {
			continue
		}
		closedRemote[remoteDB] = true
		if err := remoteDB.Close(); err != nil {
			errs = append(errs, fmt.Sprintf("remote database: %v", err))
		}
	}
	if ddb.Mirror != nil {
		if err := ddb.Mirror.Close(); err != nil {
			errs = append(errs, fmt.Sprintf("database mirror: %v", err))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("failed to close databases: %s", strings.Join(errs, "; "))
	}

	return nil
}

// HealthCheck checks health of both databases
func (ddb *DualDB) HealthCheck() (string, int64, error) {
	start := time.Now()
	if ddb.Mirror != nil && ddb.Mirror.State() == "degraded" {
		return "degraded", time.Since(start).Milliseconds(), nil
	}

	// Check server database
	if err := PingWithTimeout(ddb.Server); err != nil {
		return "error", 0, fmt.Errorf("server database unhealthy: %w", err)
	}

	// Check users database
	if err := PingWithTimeout(ddb.Users); err != nil {
		return "error", 0, fmt.Errorf("users database unhealthy: %w", err)
	}

	latency := time.Since(start).Milliseconds()
	return "connected", latency, nil
}

// SyncMirror refreshes a connected mirror or replays and fully reconciles a
// degraded mirror before returning traffic to the remote primary.
func (ddb *DualDB) SyncMirror(ctx context.Context) error {
	if ddb == nil || ddb.Mirror == nil {
		return nil
	}
	remoteServer, remoteUsers := ddb.remoteServer.Load(), ddb.remoteUsers.Load()
	if remoteServer == nil || remoteUsers == nil {
		return ErrDatabaseMaintenance
	}
	if ddb.Mirror.State() == "connected" {
		if err := PingWithTimeout(remoteServer); err != nil {
			ddb.Mirror.SetState("degraded", err)
			return err
		}
		if err := PingWithTimeout(remoteUsers); err != nil {
			ddb.Mirror.SetState("degraded", err)
			return err
		}
		if err := ddb.Mirror.Reconcile(ctx, remoteServer, remoteUsers); err != nil {
			if isRemoteConnectionError(err) {
				ddb.Mirror.SetState("degraded", err)
			}
			return err
		}
		return nil
	}
	return ddb.Mirror.Recover(ctx, remoteServer, remoteUsers)
}

// GetServerDB returns the server database connection
func (ddb *DualDB) GetServerDB() *sql.DB {
	return ddb.Server
}

// GetUsersDB returns the users database connection
func (ddb *DualDB) GetUsersDB() *sql.DB {
	return ddb.Users
}

// GetServerStore returns the store for server.db when SQLite is configured.
func (ddb *DualDB) GetServerStore() *Store {
	if ddb == nil {
		return nil
	}
	if ddb.serverStore != nil {
		return ddb.serverStore
	}
	return NewStore(ddb.Server)
}

// GetUsersStore returns the store for users.db when SQLite is configured.
func (ddb *DualDB) GetUsersStore() *Store {
	if ddb == nil {
		return nil
	}
	if ddb.usersStore != nil {
		return ddb.usersStore
	}
	return NewStore(ddb.Users)
}

// QueryServer executes a query on the server database.
// AI.md requirements: callers pass arbitrary SELECTs (including JOINs), so the
// Complex Select timeout tier (15s) is used here.
func (ddb *DualDB) QueryServer(query string, args ...interface{}) (*sql.Rows, error) {
	return QueryContext(context.Background(), ddb.Server, TimeoutComplexSelect, query, args...)
}

// QueryRowServer executes a query on the server database and returns a single
// row. AI.md requirements: Simple Select timeout tier (5s).
func (ddb *DualDB) QueryRowServer(query string, args ...interface{}) *sql.Row {
	return QueryRowContext(context.Background(), ddb.Server, TimeoutSimpleSelect, query, args...)
}

// ExecServer executes a statement on the server database.
// AI.md requirements: Write timeout tier (10s).
func (ddb *DualDB) ExecServer(query string, args ...interface{}) (sql.Result, error) {
	return ExecContext(context.Background(), ddb.Server, TimeoutWrite, query, args...)
}

// QueryUsers executes a query on the users database.
// AI.md requirements: Complex Select timeout tier (15s).
func (ddb *DualDB) QueryUsers(query string, args ...interface{}) (*sql.Rows, error) {
	return QueryContext(context.Background(), ddb.Users, TimeoutComplexSelect, query, args...)
}

// QueryRowUsers executes a query on the users database and returns a single
// row. AI.md requirements: Simple Select timeout tier (5s).
func (ddb *DualDB) QueryRowUsers(query string, args ...interface{}) *sql.Row {
	return QueryRowContext(context.Background(), ddb.Users, TimeoutSimpleSelect, query, args...)
}

// ExecUsers executes a statement on the users database.
// AI.md requirements: Write timeout tier (10s).
func (ddb *DualDB) ExecUsers(query string, args ...interface{}) (sql.Result, error) {
	return ExecContext(context.Background(), ddb.Users, TimeoutWrite, query, args...)
}
