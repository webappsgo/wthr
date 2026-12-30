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
	"regexp"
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
	driverValue, _, driverErr := config.ReadSetting("server.database.driver")
	urlValue, _, urlErr := config.ReadSetting("server.database.url")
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

	// Server Admin data moved from server.db to users.db (AI.md requirements)
	if err := migrateLegacyAdminTables(serverDB, usersDB); err != nil {
		_ = serverStore.Close()
		_ = usersStore.Close()
		return nil, fmt.Errorf("failed to carry legacy admin data forward: %w", err)
	}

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
	_, savedURLExists, err := config.ReadSetting("server.database.url")
	if err != nil {
		return err
	}
	savedDriverValue, savedDriverExists, err := config.ReadSetting("server.database.driver")
	if err != nil {
		return err
	}
	savedDriver := strings.ToLower(settingText(savedDriverValue))
	if savedURLExists {
		warnIgnoredDatabaseEnvironment(setDBVars)
		return nil
	}
	if savedDriverExists && savedDriver != "" && savedDriver != "file" && savedDriver != "sqlite" {
		if os.Getenv("DATABASE_URL") != "" || os.Getenv("DATABASE_DRIVER") != "" || len(setDBVars) != 0 {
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
				if saveErr := config.WriteSetting("server.database.url", envURL); saveErr != nil {
					return saveErr
				}
				if saveErr := config.WriteSetting("server.database.driver", "invalid"); saveErr != nil {
					return saveErr
				}
				return nil
			}
		}
		if parsed.Type != "sqlite" && parsed.Type != "postgres" && parsed.Type != "mysql" && parsed.Type != "mssql" && parsed.Type != "libsql" {
			return fmt.Errorf("DATABASE_URL uses an unsupported database driver")
		}
		ignored := environmentNames(setDBVars)
		for _, name := range []string{"DB_TYPE", "DATABASE_DRIVER"} {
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
		if err := config.WriteSetting("server.database.url", envURL); err != nil {
			return fmt.Errorf("save first-run database URL: %w", err)
		}
		if err := config.WriteSetting("server.database.driver", parsed.Type); err != nil {
			return fmt.Errorf("save first-run database driver: %w", err)
		}
		return nil
	}
	if len(setDBVars) == 0 && strings.TrimSpace(os.Getenv("DATABASE_DRIVER")) == "" {
		return nil
	}
	driverText := strings.TrimSpace(os.Getenv("DB_TYPE"))
	legacyDriver := strings.TrimSpace(os.Getenv("DATABASE_DRIVER"))
	if driverText != "" && legacyDriver != "" {
		primary, primaryErr := normalizeEnvironmentDatabaseDriver(driverText)
		legacy, legacyErr := normalizeEnvironmentDatabaseDriver(legacyDriver)
		if primaryErr != nil || legacyErr != nil || primary != legacy {
			log.Printf("WARNING: DB_TYPE takes precedence over DATABASE_DRIVER")
		}
	}
	if driverText == "" {
		driverText = legacyDriver
	}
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
	if legacy := strings.TrimSpace(os.Getenv("DATABASE_DRIVER")); legacy != "" {
		if saved, exists, err := config.ReadSetting("db.driver"); err == nil && exists && !strings.EqualFold(settingText(saved), legacy) {
			want, wantErr := normalizeEnvironmentDatabaseDriver(legacy)
			if wantErr != nil || !strings.EqualFold(settingText(saved), want) {
				differing = append(differing, "DATABASE_DRIVER")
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
	driverValue, driverExists, err := config.ReadSetting("server.database.driver")
	if err != nil {
		return fmt.Errorf("read configured database driver: %w", err)
	}
	urlValue, urlExists, err := config.ReadSetting("server.database.url")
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
		if err := config.WriteSetting("server.database.driver", "libsql"); err != nil {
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
			return fmt.Errorf("server.database.url contains forbidden libSQL query parameter %q", key)
		}
		if !strings.EqualFold(key, "authtoken") && !strings.EqualFold(key, "auth_token") && !strings.EqualFold(key, "jwt") {
			continue
		}
		hasURLToken = true
		for _, value := range query[key] {
			if urlToken != "" && urlToken != value {
				return fmt.Errorf("server.database.url contains conflicting libSQL authentication parameters")
			}
			urlToken = value
		}
		query.Del(key)
	}
	if hasURLToken {
		savedToken, tokenExists, err := config.ReadSetting("server.database.token")
		if err != nil {
			return fmt.Errorf("read libSQL authentication token: %w", err)
		}
		if !tokenExists || settingText(savedToken) == "" {
			if err := config.WriteSetting("server.database.token", urlToken); err != nil {
				return fmt.Errorf("store libSQL authentication token: %w", err)
			}
		} else if settingText(savedToken) != urlToken {
			log.Printf("WARNING: server.database.url token was dropped because server.database.token already has a value")
		}
		parsedURL.RawQuery = query.Encode()
		connectionURL = parsedURL.String()
		if err := config.WriteSetting("server.database.url", connectionURL); err != nil {
			return fmt.Errorf("remove libSQL token from server.database.url: %w", err)
		}
	}
	if !urlExists && !driverExists {
		return nil
	}
	ca, _, err := config.ReadSetting("server.database.ssl_ca")
	if err != nil {
		return fmt.Errorf("read database CA setting: %w", err)
	}
	if settingText(ca) != "" {
		log.Printf("WARNING: server.database.ssl_ca is ignored for libSQL; install a private CA in the system trust store")
	}
	return nil
}

// RemoteDatabaseConfigured reports whether server.yml or secrets.yml selects
// a shared PostgreSQL or MySQL database.
func RemoteDatabaseConfigured() bool {
	driverValue, _, _ := config.ReadSetting("server.database.driver")
	urlValue, _, _ := config.ReadSetting("server.database.url")
	driver := strings.ToLower(settingText(driverValue))
	envDriver := strings.ToLower(strings.TrimSpace(os.Getenv("DATABASE_DRIVER")))
	return remoteURLScheme(settingText(urlValue)) || remoteURLScheme(os.Getenv("DATABASE_URL")) || driver == "postgres" || driver == "postgresql" || driver == "pgsql" || driver == "mysql" || driver == "mariadb" || driver == "mssql" || driver == "sqlserver" || driver == "libsql" || driver == "turso" || envDriver == "libsql" || envDriver == "turso"
}

func initRemoteDualDB(driver, connectionURL, dataDir string) (*DualDB, error) {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = "./data"
	}
	configuredMirrorPath, configuredMirrorPathExists, err := config.ReadSetting("server.database.cache.path")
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
	localServerPath := filepath.Join(dataDir, "db", "server.db")
	if _, err := os.Stat(localServerPath); err == nil {
		localStore, openErr := OpenSQLite(localServerPath, 1)
		if openErr != nil {
			return nil, fmt.Errorf("open local SQLite database for migration: %w", openErr)
		}
		if migrateErr := config.MigrateLegacyDatabaseSettings(localStore); migrateErr != nil {
			_ = localStore.Close()
			return nil, fmt.Errorf("migrate local settings before remote database startup: %w", migrateErr)
		}
		if closeErr := localStore.Close(); closeErr != nil {
			return nil, fmt.Errorf("close local SQLite database after settings migration: %w", closeErr)
		}
	}
	readString := func(key string) string {
		value, _, _ := config.ReadSetting(key)
		return settingText(value)
	}
	portValue, _, _ := config.ReadSetting("server.database.port")
	port, _ := strconv.Atoi(settingText(portValue))
	openScoped := func(prefix string) (*sql.DB, error) {
		return openConfiguredScoped(driver, connectionURL, readString("server.database.host"), port, readString("server.database.name"), readString("server.database.username"), readString("server.database.password"), readString("server.database.sslmode"), prefix)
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
	roleColumnExists, err := remoteColumnExists(usersDB, driver, "usr_users", "role_id")
	if err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, fmt.Errorf("inspect configured remote role schema: %w", err)
	}
	if err := initializeRemoteSchema(serverDB, driver); err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, fmt.Errorf("initialize configured remote database schema: %w", err)
	}
	if err := migrateLegacyPasskeyState(usersDB, "usr_"); err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, fmt.Errorf("migrate configured remote passkey state: %w", err)
	}
	hasRemoteData, err := remoteDatabaseHasApplicationData(serverDB, usersDB)
	if err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, fmt.Errorf("check configured remote database contents: %w", err)
	}
	if !hasRemoteData {
		if err := migrateLocalSQLiteData(dataDir, serverDB, usersDB); err != nil {
			_ = serverDB.Close()
			_ = usersDB.Close()
			return nil, fmt.Errorf("migrate local SQLite data into empty remote database: %w", err)
		}
	}
	if err := migrateUserRoles(usersDB, "usr_", !roleColumnExists); err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, fmt.Errorf("migrate configured remote regular-user roles: %w", err)
	}
	if err := migrateLegacyTOTPCredentials(usersDB, "usr_"); err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, fmt.Errorf("migrate configured remote TOTP credentials: %w", err)
	}
	if err := migrateLegacyRecoveryKeys(usersDB, "usr_"); err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, fmt.Errorf("migrate configured remote recovery keys: %w", err)
	}
	if err := migrateLegacyAdminRecoveryKeys(usersDB, "usr_"); err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, fmt.Errorf("migrate configured remote admin recovery keys: %w", err)
	}
	if err := migrateLegacyRecoveryAcknowledgements(usersDB, "usr_"); err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, fmt.Errorf("migrate configured remote recovery acknowledgements: %w", err)
	}
	if RemoteDatabaseDialect(serverDB) == "postgres" {
		if err := synchronizePostgresSequences(serverDB); err != nil {
			_ = serverDB.Close()
			_ = usersDB.Close()
			return nil, fmt.Errorf("synchronize PostgreSQL sequences after local data migration: %w", err)
		}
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
	value, exists, err := config.ReadSetting("server.database.cache.max_age")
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
	if err := migrateLegacyPasskeyState(db, "usr_"); err != nil {
		return fmt.Errorf("migrate replica passkey state: %w", err)
	}
	if err := migrateLegacyTOTPCredentials(db, "usr_"); err != nil {
		return fmt.Errorf("migrate replica TOTP credentials: %w", err)
	}
	if err := migrateLegacyRecoveryKeys(db, "usr_"); err != nil {
		return fmt.Errorf("migrate replica recovery keys: %w", err)
	}
	if err := migrateLegacyAdminRecoveryKeys(db, "usr_"); err != nil {
		return fmt.Errorf("migrate replica admin recovery keys: %w", err)
	}
	if err := migrateLegacyRecoveryAcknowledgements(db, "usr_"); err != nil {
		return fmt.Errorf("migrate replica recovery acknowledgements: %w", err)
	}
	return migrateUserRoles(db, "usr_", false)
}

func remoteDatabaseHasApplicationData(serverDB *sql.DB, otherUsersDB ...*sql.DB) (bool, error) {
	usersDB := serverDB
	if len(otherUsersDB) > 0 && otherUsersDB[0] != nil {
		usersDB = otherUsersDB[0]
	}
	if serverDB == nil || usersDB == nil {
		return false, fmt.Errorf("remote database is unavailable")
	}
	sources := []struct {
		prefix string
		schema string
		db     *sql.DB
	}{{"srv_", ServerSchema, serverDB}, {"usr_", UsersSchema, usersDB}}
	if RemoteDatabaseDialect(serverDB) != "libsql" {
		sources = append(sources, struct {
			prefix string
			schema string
			db     *sql.DB
		}{"srv_", ClusterSchema, serverDB})
	}
	for _, source := range sources {
		for _, match := range regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindAllStringSubmatch(source.schema, -1) {
			var count int64
			table := source.prefix + match[1]
			if err := source.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil {
				return false, fmt.Errorf("count remote table %s: %w", table, err)
			}
			if count > 0 {
				return true, nil
			}
		}
	}
	return false, nil
}

func synchronizePostgresSequences(db *sql.DB) error {
	for _, source := range []struct{ prefix, schema string }{{"srv_", ServerSchema}, {"usr_", UsersSchema}} {
		for _, match := range regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindAllStringSubmatch(source.schema, -1) {
			if len(match) != 2 {
				continue
			}
			body := regexp.MustCompile(`(?is)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+` + regexp.QuoteMeta(match[1]) + `\s*\((.*?)\n\)`).FindStringSubmatch(source.schema)
			if len(body) != 2 || !regexp.MustCompile(`(?i)\bid\s+INTEGER\s+PRIMARY\s+KEY\s+AUTOINCREMENT\b`).MatchString(body[1]) {
				continue
			}
			table := source.prefix + match[1]
			var maxID int64
			if err := db.QueryRow("SELECT COALESCE(MAX(id), 0) FROM " + table).Scan(&maxID); err != nil {
				return fmt.Errorf("read maximum ID for %s: %w", table, err)
			}
			if maxID == 0 {
				continue
			}
			var sequence sql.NullString
			if err := db.QueryRow("SELECT pg_get_serial_sequence($1, 'id')", table).Scan(&sequence); err != nil {
				return fmt.Errorf("find sequence for %s: %w", table, err)
			}
			if !sequence.Valid || sequence.String == "" {
				continue
			}
			var lastValue sql.NullInt64
			if err := db.QueryRow(`
			SELECT ps.last_value
			FROM pg_sequences ps
			JOIN pg_class seq ON seq.relname = ps.sequencename
			JOIN pg_namespace ns ON ns.nspname = ps.schemaname AND ns.oid = seq.relnamespace
			WHERE seq.oid = $1::regclass`, sequence.String).Scan(&lastValue); err != nil {
				return fmt.Errorf("read current sequence value for %s: %w", table, err)
			}
			if lastValue.Valid && lastValue.Int64 >= maxID {
				continue
			}
			// Advance with nextval rather than setval: nextval is atomic across
			// server nodes, and cannot move a live sequence backward after deletes.
			for {
				var nextID int64
				if err := db.QueryRow("SELECT nextval($1::regclass)", sequence.String).Scan(&nextID); err != nil {
					return fmt.Errorf("advance sequence for %s: %w", table, err)
				}
				if nextID >= maxID {
					break
				}
			}
		}
	}
	return nil
}

func migrateLocalSQLiteData(dataDir string, serverRemote, usersRemote *sql.DB) error {
	for _, source := range []struct {
		file    string
		renames []legacyRename
		schemas []string
		remote  *sql.DB
	}{
		{filepath.Join(dataDir, "db", "server.db"), serverLegacyRenames, []string{ServerSchema}, serverRemote},
		{filepath.Join(dataDir, "db", "users.db"), usersLegacyRenames, []string{UsersSchema}, usersRemote},
	} {
		if _, err := os.Stat(source.file); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		localStore, err := OpenSQLite(source.file, 1)
		if err != nil {
			return err
		}
		local := localStore.DB()
		if err := renameLegacyTables(local, source.renames); err != nil {
			_ = localStore.Close()
			return err
		}
		var names []string
		for _, schema := range source.schemas {
			for _, match := range regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindAllStringSubmatch(schema, -1) {
				if match[1] != "server_config" {
					names = append(names, match[1])
				}
			}
		}
		for _, table := range names {
			exists, err := sqliteTableExists(local, table)
			if err != nil {
				_ = localStore.Close()
				return err
			}
			if !exists {
				continue
			}
			columns, err := sqliteColumns(local, table)
			if err != nil {
				_ = localStore.Close()
				return err
			}
			if len(columns) == 0 {
				continue
			}
			rows, err := local.Query("SELECT * FROM " + table)
			if err != nil {
				_ = localStore.Close()
				return err
			}
			placeholders := strings.TrimSuffix(strings.Repeat("?,", len(columns)), ",")
			insert := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) ON CONFLICT DO NOTHING", table, strings.Join(columns, ","), placeholders)
			for rows.Next() {
				values := make([]any, len(columns))
				dest := make([]any, len(columns))
				for i := range values {
					dest[i] = &values[i]
				}
				if err := rows.Scan(dest...); err != nil {
					_ = rows.Close()
					_ = localStore.Close()
					return err
				}
				if _, err := source.remote.Exec(insert, values...); err != nil {
					_ = rows.Close()
					_ = localStore.Close()
					return fmt.Errorf("copy %s row: %w", table, err)
				}
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				_ = localStore.Close()
				return err
			}
			if err := rows.Close(); err != nil {
				_ = localStore.Close()
				return err
			}
		}
		if err := localStore.Close(); err != nil {
			return err
		}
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

	// Databases created before AI.md requirements naming keep their data under the
	// legacy table names; rename them before the base schema runs
	if err := renameLegacyTables(db, serverLegacyRenames); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to rename legacy server tables: %w", err)
	}
	// Create server tables before applying migrations; indexes run after columns and data migrations.
	if err := executeSchemaBase(db, ServerSchema, false); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to create server schema: %w", err)
	}
	if err := applySchemaUpdatesBeforeIndexes(db, serverSchemaUpdates); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to apply server schema updates: %w", err)
	}
	if err := migrateSchedulerSchema(db); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate scheduler schema: %w", err)
	}
	if err := migrateRateLimitSchema(db); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate rate-limit schema: %w", err)
	}
	if err := copyLegacyAdminSessions(db); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to carry legacy admin sessions forward: %w", err)
	}
	if err := migrateLegacyAdminSessions(db); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate legacy admin sessions: %w", err)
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

	// Databases created before AI.md requirements naming keep their data under the
	// legacy table names; rename them before the base schema runs
	if err := renameLegacyTables(db, usersLegacyRenames); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to rename legacy users tables: %w", err)
	}

	// Create users tables before applying migrations; indexes run after columns and data migrations.
	if err := executeSchemaBase(db, UsersSchema, false); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to create users schema: %w", err)
	}
	if err := MigrateNotificationPublicIDs(db, "sqlite", ""); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate notification public IDs: %w", err)
	}
	adminPreferenceColumns, err := tableColumns(context.Background(), db, "admin_preferences")
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to inspect admin preferences schema: %w", err)
	}
	migrateAdminPreferenceBlob := adminPreferenceColumns["preferences"] && !adminPreferenceColumns["notifications"]
	// Copy rows from legacy child tables before rebuilding users.password_hash.
	// SQLite may remove child rows when the parent table is rebuilt.
	if err := migrateLegacyUserTokens(db); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to carry legacy user tokens forward: %w", err)
	}
	if _, err := copyLegacyRows(db, db, "user_passkeys", "passkeys", nil,
		map[string]interface{}{"user_type": "user"}, map[string]bool{"id": true}, "", false); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to carry legacy user passkeys forward: %w", err)
	}
	if err := migrateSQLiteNullablePasswordHash(db); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to allow passwordless pending users: %w", err)
	}
	roleBackfill, err := migrateSQLiteUserRoleID(db)
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to add canonical user role references: %w", err)
	}

	if err := applySchemaUpdatesBeforeIndexes(db, usersSchemaUpdates); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to apply users schema updates: %w", err)
	}
	if err := migrateCanonicalAccountColumns(db, "sqlite", ""); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate canonical account columns: %w", err)
	}
	if err := migrateLegacyInvites(db); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate legacy invites: %w", err)
	}
	if err := migrateLegacyPasskeyState(db, ""); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate legacy passkey state: %w", err)
	}
	if err := migrateLegacyTOTPCredentials(db, ""); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate legacy TOTP credentials: %w", err)
	}
	if err := migrateLegacyRecoveryKeys(db, ""); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate legacy recovery keys: %w", err)
	}
	if err := migrateLegacyAdminRecoveryKeys(db, ""); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate legacy admin recovery keys: %w", err)
	}
	if err := migrateLegacyRecoveryAcknowledgements(db, ""); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate legacy recovery acknowledgements: %w", err)
	}
	if err := migrateSQLiteEmailVerificationOwners(db); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate email verification owners: %w", err)
	}
	if err := migrateUserRoles(db, "", roleBackfill); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate regular-user roles: %w", err)
	}
	if migrateAdminPreferenceBlob {
		if err := migrateLegacyAdminPreferences(db); err != nil {
			_ = store.Close()
			return nil, fmt.Errorf("failed to migrate admin preference values: %w", err)
		}
	}
	if err := migrateAdminExternalIdentityIndex(db, "sqlite", "admins"); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate external admin identity index: %w", err)
	}
	if err := migrateUserExternalIdentityIndex(db, "sqlite", "users"); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to migrate external user identity index: %w", err)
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

func migrateSQLiteNullablePasswordHash(db *sql.DB) error {
	return migrateSQLiteNullablePasswordHashForTable(db, "users")
}

func migrateSQLiteNullablePasswordHashForTable(db *sql.DB, table string) error {
	if !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`).MatchString(table) {
		return fmt.Errorf("invalid database table for password-hash migration")
	}
	legacyTable := table + "_activation_legacy"
	conn, err := db.Conn(context.Background())
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	columns, err := conn.QueryContext(context.Background(), `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return err
	}
	passwordRequired := false
	foundPassword := false
	for columns.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue sql.NullString
		if err := columns.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			_ = columns.Close()
			return err
		}
		if name == "password_hash" {
			foundPassword = true
			passwordRequired = notNull != 0
		}
	}
	if err := columns.Err(); err != nil {
		_ = columns.Close()
		return err
	}
	_ = columns.Close()
	if !foundPassword || !passwordRequired {
		return nil
	}

	var tableDDL string
	if err := conn.QueryRowContext(context.Background(), `SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&tableDDL); err != nil {
		return err
	}
	newDDL := regexp.MustCompile(`(?i)(password_hash\s+TEXT)\s+NOT\s+NULL`).ReplaceAllString(tableDDL, `${1}`)
	if newDDL == tableDDL {
		return fmt.Errorf("users.password_hash nullability could not be rewritten")
	}

	var columnsList []string
	columnRows, err := conn.QueryContext(context.Background(), `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return err
	}
	for columnRows.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue sql.NullString
		if err := columnRows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			_ = columnRows.Close()
			return err
		}
		columnsList = append(columnsList, `"`+strings.ReplaceAll(name, `"`, `""`)+`"`)
	}
	if err := columnRows.Err(); err != nil {
		_ = columnRows.Close()
		return err
	}
	_ = columnRows.Close()
	if len(columnsList) == 0 {
		return fmt.Errorf("database table has no columns")
	}

	objects, err := conn.QueryContext(context.Background(), `SELECT sql FROM sqlite_master WHERE tbl_name = ? AND type IN ('index', 'trigger') AND sql IS NOT NULL ORDER BY type, name`, table)
	if err != nil {
		return err
	}
	var objectDDLs []string
	for objects.Next() {
		var ddl string
		if err := objects.Scan(&ddl); err != nil {
			_ = objects.Close()
			return err
		}
		objectDDLs = append(objectDDLs, ddl)
	}
	if err := objects.Err(); err != nil {
		_ = objects.Close()
		return err
	}
	_ = objects.Close()

	if _, err := conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	if _, err := conn.ExecContext(context.Background(), `PRAGMA legacy_alter_table = ON`); err != nil {
		return err
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `PRAGMA legacy_alter_table = OFF`)
		_, _ = conn.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`)
	}()
	tx, err := conn.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	rollback := true
	defer func() {
		if rollback {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(context.Background(), `ALTER TABLE `+table+` RENAME TO `+legacyTable); err != nil {
		return err
	}
	if _, err := tx.ExecContext(context.Background(), newDDL); err != nil {
		return err
	}
	quotedColumns := strings.Join(columnsList, ", ")
	if _, err := tx.ExecContext(context.Background(), `INSERT INTO `+table+` (`+quotedColumns+`) SELECT `+quotedColumns+` FROM `+legacyTable); err != nil {
		return err
	}
	if _, err := tx.ExecContext(context.Background(), `DROP TABLE `+legacyTable); err != nil {
		return err
	}
	for _, ddl := range objectDDLs {
		if _, err := tx.ExecContext(context.Background(), ddl); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	rollback = false
	return nil
}

// Close closes both database connections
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
