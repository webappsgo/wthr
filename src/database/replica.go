package database

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/webappsgo/wthr/src/config"
)

// OpenMixedModeReplica opens a configured SQLite, PostgreSQL, MySQL, MariaDB,
// or SQL Server destination and ensures it has the standard server and users
// schemas.
func OpenMixedModeReplica(replica config.DatabaseReplicaConfig) (*Store, *Store, func() error, error) {
	driver := strings.ToLower(strings.TrimSpace(replica.Driver))
	if driver == "sqlite" {
		parsed, err := ParseConnectionString(strings.TrimSpace(replica.URL))
		if err != nil || strings.TrimSpace(parsed.Database) == "" {
			return nil, nil, nil, fmt.Errorf("database replica %q has an invalid SQLite path", replica.Name)
		}
		directory := filepath.Clean(parsed.Database)
		if err := os.MkdirAll(directory, 0700); err != nil {
			return nil, nil, nil, fmt.Errorf("database replica %q could not create its local directory", replica.Name)
		}
		serverStore, err := initServerDB(filepath.Join(directory, "server.db"))
		if err != nil {
			return nil, nil, nil, fmt.Errorf("database replica %q could not initialize its server database", replica.Name)
		}
		usersStore, err := initUsersDB(filepath.Join(directory, "users.db"))
		if err != nil {
			_ = serverStore.Close()
			return nil, nil, nil, fmt.Errorf("database replica %q could not initialize its users database", replica.Name)
		}
		closeStores := func() error {
			serverErr := serverStore.Close()
			usersErr := usersStore.Close()
			if serverErr != nil {
				return serverErr
			}
			return usersErr
		}
		return serverStore, usersStore, closeStores, nil
	}
	if driver != "postgres" && driver != "postgresql" && driver != "pgsql" && driver != "mysql" && driver != "mariadb" && driver != "mssql" && driver != "sqlserver" {
		return nil, nil, nil, fmt.Errorf("unsupported database replica driver %q", driver)
	}
	serverDB, err := openConfiguredScoped(driver, strings.TrimSpace(replica.URL), "", 0, "", "", "", "", "srv_")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("could not open database replica %q", replica.Name)
	}
	usersDB, err := openConfiguredScoped(driver, strings.TrimSpace(replica.URL), "", 0, "", "", "", "", "usr_")
	if err != nil {
		_ = serverDB.Close()
		return nil, nil, nil, fmt.Errorf("could not open users database replica %q", replica.Name)
	}
	configurePool(serverDB)
	configurePool(usersDB)
	if err := PingWithTimeout(serverDB); err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, nil, nil, fmt.Errorf("database replica %q is unavailable", replica.Name)
	}
	if err := PingWithTimeout(usersDB); err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, nil, nil, fmt.Errorf("users database replica %q is unavailable", replica.Name)
	}
	if err := InitializeRemoteReplicaSchema(serverDB, driver); err != nil {
		_ = serverDB.Close()
		_ = usersDB.Close()
		return nil, nil, nil, fmt.Errorf("database replica %q has an incompatible schema: %w", replica.Name, err)
	}
	serverStore := NewStore(serverDB)
	usersStore := NewStore(usersDB)
	closeStores := func() error {
		serverErr := serverDB.Close()
		usersErr := usersDB.Close()
		return errors.Join(serverErr, usersErr)
	}
	return serverStore, usersStore, closeStores, nil
}
