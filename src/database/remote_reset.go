package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/config"
)

// ErrRemoteResetUnavailable reports a configured remote database that cannot
// be reached for the pre-start reset check.
var ErrRemoteResetUnavailable = errors.New("remote database is unavailable for reset check")

// ReadRemoteSpecVersion reads the primary remote server.spec_version record
// without creating or changing application schema.
func ReadRemoteSpecVersion(driver, connectionURL string) (string, bool, error) {
	db, err := openResetRemoteDatabase(driver, connectionURL, "srv_")
	if err != nil {
		return "", false, fmt.Errorf("%w: %v", ErrRemoteResetUnavailable, err)
	}
	defer db.Close()
	if err := PingWithTimeout(db); err != nil {
		return "", false, fmt.Errorf("%w: %v", ErrRemoteResetUnavailable, err)
	}
	var exists int
	if err := db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM server_state").Scan(&exists); err != nil {
		if isMissingRemoteTable(err) {
			var otherTable int
			if err := db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM server_nodes").Scan(&otherTable); err == nil {
				return "", true, nil
			} else if isMissingRemoteTable(err) {
				return "", false, nil
			}
		}
		return "", false, err
	}
	var version string
	err = db.QueryRowContext(context.Background(), "SELECT value FROM server_state WHERE id = ?", "server.spec_version").Scan(&version)
	if err == sql.ErrNoRows {
		return "", true, nil
	}
	return version, true, err
}

// ResetRemoteApplicationDatabase drops only prefixed application tables in
// the configured remote database, leaving the database and unrelated tables.
func ResetRemoteApplicationDatabase(driver, connectionURL string) error {
	db, err := openResetRemoteDatabase(driver, connectionURL, "")
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRemoteResetUnavailable, err)
	}
	defer db.Close()
	if err := PingWithTimeout(db); err != nil {
		return fmt.Errorf("%w: %v", ErrRemoteResetUnavailable, err)
	}
	dialect := normalizeRemoteDriver(driver)
	if strings.TrimSpace(connectionURL) != "" {
		if parsed, parseErr := ParseConnectionString(connectionURL); parseErr == nil {
			dialect = normalizeRemoteDriver(parsed.Type)
		}
	}
	query := "SELECT table_name FROM information_schema.tables WHERE table_type = 'BASE TABLE'"
	switch dialect {
	case "mysql":
		query = "SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE'"
	case "postgres":
		query = "SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'"
	case "mssql":
		query = "SELECT TABLE_NAME FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_TYPE = 'BASE TABLE'"
	case "libsql":
		query = "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'"
	}
	rows, err := db.QueryContext(context.Background(), query)
	if err != nil {
		return fmt.Errorf("list remote application tables: %w", err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return err
		}
		if strings.HasPrefix(name, "srv_") || strings.HasPrefix(name, "usr_") {
			tables = append(tables, name)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	sort.SliceStable(tables, func(i, j int) bool {
		if tables[i] == "srv_server_state" {
			return false
		}
		if tables[j] == "srv_server_state" {
			return true
		}
		return tables[i] < tables[j]
	})
	if dialect == "mysql" {
		if _, err := db.ExecContext(context.Background(), "SET FOREIGN_KEY_CHECKS = 0"); err != nil {
			return err
		}
		defer db.ExecContext(context.Background(), "SET FOREIGN_KEY_CHECKS = 1")
	}
	for _, table := range tables {
		quoted := "\"" + strings.ReplaceAll(table, "\"", "\"\"") + "\""
		switch dialect {
		case "mysql":
			quoted = "`" + strings.ReplaceAll(table, "`", "``") + "`"
		case "mssql":
			quoted = "[" + strings.ReplaceAll(table, "]", "]]") + "]"
		}
		statement := "DROP TABLE IF EXISTS " + quoted
		if dialect == "postgres" {
			statement += " CASCADE"
		}
		if _, err := db.ExecContext(context.Background(), statement); err != nil {
			return fmt.Errorf("drop remote application table %s: %w", table, err)
		}
	}
	return nil
}

func openResetRemoteDatabase(driver, connectionURL, prefix string) (*sql.DB, error) {
	read := func(key string) (string, error) {
		value, _, err := config.ReadSetting(key)
		if err != nil {
			return "", err
		}
		return settingText(value), nil
	}
	host, err := read("db.host")
	if err != nil {
		return nil, err
	}
	portText, err := read("db.port")
	if err != nil {
		return nil, err
	}
	port, _ := strconv.Atoi(portText)
	name, err := read("db.name")
	if err != nil {
		return nil, err
	}
	username, err := read("db.user")
	if err != nil {
		return nil, err
	}
	password, err := read("db.password")
	if err != nil {
		return nil, err
	}
	sslmode, err := read("db.tls.mode")
	if err != nil {
		return nil, err
	}
	return openConfiguredScoped(driver, connectionURL, host, port, name, username, password, sslmode, prefix)
}

func isMissingRemoteTable(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "does not exist") || strings.Contains(message, "no such table") || strings.Contains(message, "unknown table") || strings.Contains(message, "invalid object name")
}
