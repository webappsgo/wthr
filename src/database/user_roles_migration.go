package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/webappsgo/wthr/src/config"
)

var roleSlugPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

var builtInRolePermissions = map[string][]string{
	"admin":     {"read", "write", "delete", "moderate"},
	"moderator": {"read", "write", "moderate"},
	"user":      {"read"},
}

func migrateSQLiteUserRoleID(db *sql.DB) (bool, error) {
	conn, err := db.Conn(context.Background())
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()
	columns, err := conn.QueryContext(context.Background(), `PRAGMA table_info(users)`)
	if err != nil {
		return false, err
	}
	found := false
	roleIDNotNull := false
	for columns.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue sql.NullString
		if err := columns.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			_ = columns.Close()
			return false, err
		}
		if name == "role_id" {
			found = true
			roleIDNotNull = notNull != 0
		}
	}
	if err := columns.Err(); err != nil {
		_ = columns.Close()
		return false, err
	}
	if err := columns.Close(); err != nil {
		return false, err
	}
	if found {
		if roleIDNotNull {
			return false, nil
		}
		var missing int
		if err := conn.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM users WHERE role_id IS NULL`).Scan(&missing); err != nil {
			return false, err
		}
		var triggerCount int
		if err := conn.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sqlite_master WHERE type='trigger' AND name IN ('users_role_id_required_insert','users_role_id_required_update')`).Scan(&triggerCount); err != nil {
			return false, err
		}
		return missing != 0 || triggerCount != 2, nil
	}
	var foreignKeys int
	if err := conn.QueryRowContext(context.Background(), `PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
		return false, err
	}
	if foreignKeys != 0 {
		if _, err := conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`); err != nil {
			return false, err
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`) }()
	}
	_, err = conn.ExecContext(context.Background(), `ALTER TABLE users ADD COLUMN role_id INTEGER REFERENCES server_roles(id)`)
	return err == nil, err
}

// migrateUserRoles seeds configured roles, then performs the one-time legacy
// slug backfill. A legacy role without a configured definition stops startup.
func migrateUserRoles(db *sql.DB, tablePrefix string, backfillLegacy bool) error {
	if db == nil {
		return errors.New("users database is unavailable")
	}
	rolesTable := tablePrefix + "server_roles"
	usersTable := tablePrefix + "users"
	configured, err := configuredUserRoles()
	if err != nil {
		return err
	}
	ordered := make([]string, 0, len(configured))
	configuredSet := make(map[string]bool, len(configured))
	for _, name := range configured {
		configuredSet[name] = true
	}
	for _, name := range []string{"admin", "moderator", "user"} {
		if configuredSet[name] {
			ordered = append(ordered, name)
			delete(configuredSet, name)
		}
	}
	for _, name := range configured {
		if configuredSet[name] {
			ordered = append(ordered, name)
		}
	}
	for _, name := range ordered {
		permissions := builtInRolePermissions[name]
		builtin := 0
		id := int64(0)
		if permissions != nil {
			builtin = 1
			switch name {
			case "admin":
				id = 1
			case "moderator":
				id = 2
			case "user":
				id = 3
			}
		} else {
			permissions, err = configuredRolePermissions(name)
			if err != nil {
				return fmt.Errorf("configured role %q has invalid permissions: %w", name, err)
			}
		}
		encoded, err := json.Marshal(permissions)
		if err != nil {
			return fmt.Errorf("encode role %q permissions: %w", name, err)
		}
		var existingID int64
		err = db.QueryRow(`SELECT id FROM `+rolesTable+` WHERE name = ?`, name).Scan(&existingID)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("look up role %q: %w", name, err)
		}
		if id == 0 {
			_, err = db.Exec(`INSERT INTO `+rolesTable+` (name, permissions_json, builtin) VALUES (?, ?, ?)`, name, string(encoded), builtin)
		} else {
			_, err = db.Exec(`INSERT INTO `+rolesTable+` (id, name, permissions_json, builtin) VALUES (?, ?, ?, ?)`, id, name, string(encoded), builtin)
		}
		if err != nil {
			return fmt.Errorf("seed role %q: %w", name, err)
		}
	}
	rows, err := db.Query(`SELECT DISTINCT COALESCE(role, 'user') FROM ` + usersTable)
	if err != nil {
		return fmt.Errorf("read legacy user roles: %w", err)
	}
	var legacy []string
	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan legacy user role: %w", err)
		}
		legacy = append(legacy, role)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate legacy user roles: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close legacy user roles: %w", err)
	}
	if backfillLegacy {
		roleIDs := make(map[string]int64, len(legacy))
		for _, role := range legacy {
			if !roleSlugPattern.MatchString(role) {
				return fmt.Errorf("legacy user role %q has no valid role definition; migration stopped without changing accounts", role)
			}
			var roleID int64
			if err := db.QueryRow(`SELECT id FROM `+rolesTable+` WHERE name = ?`, role).Scan(&roleID); err != nil {
				return fmt.Errorf("legacy user role %q has no configured definition; migration stopped without changing accounts: %w", role, err)
			}
			roleIDs[role] = roleID
		}
		tx, err := db.BeginTx(context.Background(), nil)
		if err != nil {
			return fmt.Errorf("begin user role backfill: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		for role, roleID := range roleIDs {
			if _, err := tx.Exec(`UPDATE `+usersTable+` SET role_id = ? WHERE role = ?`, roleID, role); err != nil {
				return fmt.Errorf("backfill users for role %q: %w", role, err)
			}
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit user role backfill: %w", err)
		}
	}
	return enforceUserRoleID(db, tablePrefix)
}

func enforceUserRoleID(db *sql.DB, tablePrefix string) error {
	if dialect := RemoteDatabaseDialect(db); dialect != "" {
		table := tablePrefix + "users"
		var statement string
		switch normalizeRemoteDriver(dialect) {
		case "postgres":
			statement = `ALTER TABLE ` + table + ` ALTER COLUMN role_id SET NOT NULL`
		case "mysql", "mariadb":
			statement = `ALTER TABLE ` + table + ` MODIFY COLUMN role_id INTEGER NOT NULL`
		case "mssql":
			statement = `ALTER TABLE ` + table + ` ALTER COLUMN role_id INTEGER NOT NULL`
		default:
			return nil
		}
		_, err := db.Exec(statement)
		return err
	}
	for _, statement := range []string{
		`CREATE TRIGGER IF NOT EXISTS users_role_id_required_insert BEFORE INSERT ON users WHEN NEW.role_id IS NULL BEGIN SELECT RAISE(ABORT, 'users.role_id is required'); END`,
		`CREATE TRIGGER IF NOT EXISTS users_role_id_required_update BEFORE UPDATE OF role_id ON users WHEN NEW.role_id IS NULL BEGIN SELECT RAISE(ABORT, 'users.role_id is required'); END`,
	} {
		if _, err := db.Exec(statement); err != nil {
			return fmt.Errorf("enforce users.role_id: %w", err)
		}
	}
	return nil
}

func configuredUserRoles() ([]string, error) {
	value, exists, err := config.ReadSetting("server.users.roles.available")
	if err != nil {
		return nil, fmt.Errorf("read configured user roles: %w", err)
	}
	roles := []string{"admin", "moderator", "user"}
	if exists {
		roles = []string{}
		switch values := value.(type) {
		case []string:
			roles = append(roles, values...)
		case []interface{}:
			for _, item := range values {
				if name, ok := item.(string); ok {
					roles = append(roles, name)
				}
			}
		}
	}
	seen := make(map[string]bool, len(roles))
	unique := roles[:0]
	for _, name := range roles {
		name = strings.ToLower(strings.TrimSpace(name))
		if !roleSlugPattern.MatchString(name) {
			return nil, fmt.Errorf("configured user role %q is not a valid lowercase slug", name)
		}
		if !seen[name] {
			seen[name] = true
			unique = append(unique, name)
		}
	}
	for name := range builtInRolePermissions {
		if !seen[name] {
			return nil, fmt.Errorf("configured role list omits required built-in role %q", name)
		}
	}
	sort.Strings(unique)
	return unique, nil
}

func configuredRolePermissions(name string) ([]string, error) {
	value, exists, err := config.ReadSetting("server.users.roles.permissions." + name)
	if err != nil {
		return nil, err
	}
	if !exists {
		return []string{}, nil
	}
	permissions := make([]string, 0, 4)
	allowed := map[string]bool{"read": true, "write": true, "delete": true, "moderate": true}
	switch values := value.(type) {
	case []string:
		for _, permission := range values {
			if !allowed[permission] {
				return nil, fmt.Errorf("unknown permission %q", permission)
			}
			permissions = append(permissions, permission)
		}
	case []interface{}:
		for _, item := range values {
			permission, ok := item.(string)
			if !ok || !allowed[permission] {
				return nil, fmt.Errorf("unknown permission %v", item)
			}
			permissions = append(permissions, permission)
		}
	default:
		return nil, fmt.Errorf("permissions must be a list")
	}
	sort.Strings(permissions)
	return permissions, nil
}
