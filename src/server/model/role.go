package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
)

var (
	ErrRoleNotFound = errors.New("role not found")
	ErrBuiltinRole  = errors.New("built-in role is immutable")
	ErrRoleConflict = errors.New("role name already exists")
	ErrDefaultRole  = errors.New("configured default role cannot be renamed or deleted")
	ErrInvalidRole  = errors.New("invalid role")
)

var roleNameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

var validRolePermissions = map[string]bool{"read": true, "write": true, "delete": true, "moderate": true}

type ServerRole struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Permissions []string  `json:"permissions"`
	Builtin     bool      `json:"builtin"`
	UserCount   int       `json:"user_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type RoleModel struct {
	Store *database.Store
}

func (m *RoleModel) store() *database.Store {
	if m != nil && m.Store != nil {
		return m.Store
	}
	if ddb := database.GetGlobalDualDB(); ddb != nil {
		return ddb.GetUsersStore()
	}
	return nil
}

func NormalizeRoleName(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !roleNameRE.MatchString(name) {
		return "", ErrInvalidRole
	}
	return name, nil
}

func ConfiguredDefaultRole() (string, error) {
	value, exists, err := config.ReadSetting("server.users.roles.default")
	if err != nil {
		return "", err
	}
	name := "user"
	if exists {
		if configured, ok := value.(string); ok && strings.TrimSpace(configured) != "" {
			name = configured
		}
	}
	return NormalizeRoleName(name)
}

func ValidateRolePermissions(permissions []string) ([]string, error) {
	unique := make(map[string]bool, len(permissions))
	for _, permission := range permissions {
		if !validRolePermissions[permission] {
			return nil, ErrInvalidRole
		}
		unique[permission] = true
	}
	result := make([]string, 0, len(unique))
	for permission := range unique {
		result = append(result, permission)
	}
	sort.Strings(result)
	return result, nil
}

func (m *RoleModel) List() ([]ServerRole, error) {
	store := m.store()
	if store == nil {
		return nil, errors.New("users database is unavailable")
	}
	if err := ensureBuiltinRoles(store); err != nil {
		return nil, err
	}
	rows, err := database.QueryContext(context.Background(), store, database.TimeoutComplexSelect, `
		SELECT r.id, r.name, r.permissions_json, r.builtin, r.created_at, r.updated_at,
		       (SELECT COUNT(*) FROM users u WHERE u.role_id = r.id)
		FROM server_roles r ORDER BY r.builtin DESC, r.name ASC`)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var roles []ServerRole
	for rows.Next() {
		role, err := scanServerRole(rows)
		if err != nil {
			return nil, err
		}
		roles = append(roles, role)
	}
	return roles, rows.Err()
}

func (m *RoleModel) Get(id int64) (*ServerRole, error) {
	store := m.store()
	if store == nil {
		return nil, errors.New("users database is unavailable")
	}
	if err := ensureBuiltinRoles(store); err != nil {
		return nil, err
	}
	row := database.QueryRowContext(context.Background(), store, database.TimeoutSimpleSelect, `
		SELECT r.id, r.name, r.permissions_json, r.builtin, r.created_at, r.updated_at,
		       (SELECT COUNT(*) FROM users u WHERE u.role_id = r.id)
		FROM server_roles r WHERE r.id = ?`, id)
	role, err := scanServerRole(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrRoleNotFound
	}
	if err != nil {
		return nil, err
	}
	return &role, nil
}

func (m *RoleModel) IDByName(name string) (int64, error) {
	name, err := NormalizeRoleName(name)
	if err != nil {
		return 0, err
	}
	store := m.store()
	if store == nil {
		return 0, errors.New("users database is unavailable")
	}
	if err := ensureBuiltinRoles(store); err != nil {
		return 0, err
	}
	var id int64
	if err := database.QueryRowContext(context.Background(), store, database.TimeoutSimpleSelect, `SELECT id FROM server_roles WHERE name = ?`, name).Scan(&id); errors.Is(err, sql.ErrNoRows) {
		return 0, ErrRoleNotFound
	} else if err != nil {
		return 0, err
	}
	return id, nil
}

func ensureBuiltinRoles(store *database.Store) error {
	for _, role := range []struct {
		id          int64
		name        string
		permissions []string
	}{{1, "admin", []string{"read", "write", "delete", "moderate"}}, {2, "moderator", []string{"read", "write", "moderate"}}, {3, "user", []string{"read"}}} {
		var exists int
		if err := database.QueryRowContext(context.Background(), store, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM server_roles WHERE name = ?`, role.name).Scan(&exists); err != nil {
			return err
		}
		if exists != 0 {
			continue
		}
		encoded, err := json.Marshal(role.permissions)
		if err != nil {
			return err
		}
		if _, err := database.ExecContext(context.Background(), store, database.TimeoutWrite, `INSERT INTO server_roles (id, name, permissions_json, builtin) VALUES (?, ?, ?, 1)`, role.id, role.name, string(encoded)); err != nil {
			return fmt.Errorf("seed built-in role %q: %w", role.name, err)
		}
	}
	return nil
}

func scanServerRole(row interface{ Scan(...any) error }) (ServerRole, error) {
	var role ServerRole
	var permissions string
	var createdRaw, updatedRaw any
	err := row.Scan(&role.ID, &role.Name, &permissions, &role.Builtin, &createdRaw, &updatedRaw, &role.UserCount)
	if err != nil {
		return ServerRole{}, err
	}
	if err := json.Unmarshal([]byte(permissions), &role.Permissions); err != nil {
		return ServerRole{}, fmt.Errorf("decode role permissions: %w", err)
	}
	if parsed, ok := dbtime.ParseStoredTimestamp(createdRaw); ok {
		role.CreatedAt = parsed
	}
	if parsed, ok := dbtime.ParseStoredTimestamp(updatedRaw); ok {
		role.UpdatedAt = parsed
	}
	return role, nil
}

func (m *RoleModel) Create(name string, permissions []string) (*ServerRole, error) {
	name, err := NormalizeRoleName(name)
	if err != nil {
		return nil, err
	}
	permissions, err = ValidateRolePermissions(permissions)
	if err != nil {
		return nil, err
	}
	store := m.store()
	if store == nil {
		return nil, errors.New("users database is unavailable")
	}
	if err := ensureBuiltinRoles(store); err != nil {
		return nil, err
	}
	var exists int
	if err := database.QueryRowContext(context.Background(), store, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM server_roles WHERE name = ?`, name).Scan(&exists); err != nil {
		return nil, err
	}
	if exists != 0 {
		return nil, ErrRoleConflict
	}
	encoded, err := json.Marshal(permissions)
	if err != nil {
		return nil, err
	}
	if _, err := database.ExecContext(context.Background(), store, database.TimeoutWrite, `INSERT INTO server_roles (name, permissions_json, builtin) VALUES (?, ?, 0)`, name, string(encoded)); err != nil {
		var count int
		if checkErr := database.QueryRowContext(context.Background(), store, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM server_roles WHERE name = ?`, name).Scan(&count); checkErr == nil && count > 0 {
			return nil, ErrRoleConflict
		}
		return nil, err
	}
	var id int64
	if err := database.QueryRowContext(context.Background(), store, database.TimeoutSimpleSelect, `SELECT id FROM server_roles WHERE name = ?`, name).Scan(&id); err != nil {
		return nil, err
	}
	return m.Get(id)
}

func (m *RoleModel) Update(id int64, name string, permissions []string) (*ServerRole, error) {
	name, err := NormalizeRoleName(name)
	if err != nil {
		return nil, err
	}
	permissions, err = ValidateRolePermissions(permissions)
	if err != nil {
		return nil, err
	}
	store := m.store()
	if store == nil {
		return nil, errors.New("users database is unavailable")
	}
	defaultRole, err := ConfiguredDefaultRole()
	if err != nil {
		return nil, fmt.Errorf("resolve configured default role: %w", err)
	}
	encoded, err := json.Marshal(permissions)
	if err != nil {
		return nil, err
	}
	err = database.WithTransaction(context.Background(), store, func(tx *sql.Tx) error {
		var currentName string
		var builtin bool
		if err := tx.QueryRow(`SELECT name, builtin FROM server_roles WHERE id = ?`, id).Scan(&currentName, &builtin); errors.Is(err, sql.ErrNoRows) {
			return ErrRoleNotFound
		} else if err != nil {
			return err
		}
		if builtin {
			return ErrBuiltinRole
		}
		if err := validateDefaultRoleChange(currentName, name, defaultRole); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE server_roles SET name = ?, permissions_json = ?, updated_at = ? WHERE id = ? AND builtin = 0`, name, string(encoded), time.Now().UTC().Unix(), id)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrRoleNotFound) || errors.Is(err, ErrBuiltinRole) || errors.Is(err, ErrDefaultRole) {
			return nil, err
		}
		var count int
		if checkErr := database.QueryRowContext(context.Background(), store, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM server_roles WHERE name = ? AND id <> ?`, name, id).Scan(&count); checkErr == nil && count > 0 {
			return nil, ErrRoleConflict
		}
		return nil, err
	}
	return m.Get(id)
}

func (m *RoleModel) Delete(id, replacementID int64) error {
	if id <= 0 || replacementID <= 0 || id == replacementID {
		return ErrInvalidRole
	}
	store := m.store()
	if store == nil {
		return errors.New("users database is unavailable")
	}
	if err := ensureBuiltinRoles(store); err != nil {
		return err
	}
	defaultRole, err := ConfiguredDefaultRole()
	if err != nil {
		return fmt.Errorf("resolve configured default role: %w", err)
	}
	return database.WithTransaction(context.Background(), store, func(tx *sql.Tx) error {
		var builtin bool
		var roleName string
		if err := tx.QueryRow(`SELECT name, builtin FROM server_roles WHERE id = ?`, id).Scan(&roleName, &builtin); errors.Is(err, sql.ErrNoRows) {
			return ErrRoleNotFound
		} else if err != nil {
			return err
		}
		if builtin {
			return ErrBuiltinRole
		}
		if err := validateDefaultRoleChange(roleName, "", defaultRole); err != nil {
			return err
		}
		var replacementName string
		if err := tx.QueryRow(`SELECT name FROM server_roles WHERE id = ?`, replacementID).Scan(&replacementName); errors.Is(err, sql.ErrNoRows) {
			return ErrRoleNotFound
		} else if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE users SET role_id = ?, role = ?, updated_at = ? WHERE role_id = ?`, replacementID, replacementName, time.Now().UTC(), id); err != nil {
			return err
		}
		result, err := tx.Exec(`DELETE FROM server_roles WHERE id = ? AND builtin = 0`, id)
		if err != nil {
			return err
		}
		deleted, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if deleted == 0 {
			return ErrRoleNotFound
		}
		return nil
	})
}

func validateDefaultRoleChange(currentName, nextName, defaultName string) error {
	if currentName == defaultName && currentName != nextName {
		return ErrDefaultRole
	}
	return nil
}
