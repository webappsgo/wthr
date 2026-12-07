package model

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/webappsgo/wthr/src/database"
)

func TestRoleModelCRUDAndTransactionalUserReassignment(t *testing.T) {
	db := newModelUsersDB(t)
	model := &RoleModel{Store: storeForModelTest(db)}
	roles, err := model.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(roles) != 3 || roles[0].Name != "admin" || roles[2].ID != 3 {
		t.Fatalf("built-in roles = %#v", roles)
	}
	role, err := model.Create("  Editor ", []string{"write", "read", "read"})
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	if role.Name != "editor" || len(role.Permissions) != 2 {
		t.Fatalf("created role = %#v", role)
	}
	if _, err := model.Create("editor", []string{"read"}); !errors.Is(err, ErrRoleConflict) {
		t.Fatalf("duplicate name error = %v, want ErrRoleConflict", err)
	}
	if _, err := model.Create("reviewer", []string{"admin"}); !errors.Is(err, ErrInvalidRole) {
		t.Fatalf("unknown permission error = %v, want ErrInvalidRole", err)
	}
	if _, err := model.Update(1, "root", []string{"read"}); !errors.Is(err, ErrBuiltinRole) {
		t.Fatalf("built-in update error = %v, want ErrBuiltinRole", err)
	}
	updated, err := model.Update(role.ID, "reviewer", []string{"read", "moderate"})
	if err != nil || updated.Name != "reviewer" {
		t.Fatalf("update role = %#v, %v", updated, err)
	}
	if _, err := db.Exec(`INSERT INTO users (username,email,password_hash,role,role_id) VALUES ('alice','alice@example.test','hash','reviewer',?)`, role.ID); err != nil {
		t.Fatalf("insert assigned user: %v", err)
	}
	if err := model.Delete(role.ID, 3); err != nil {
		t.Fatalf("delete role with reassignment: %v", err)
	}
	var roleID int64
	var legacySlug string
	if err := db.QueryRow(`SELECT role_id, role FROM users WHERE username='alice'`).Scan(&roleID, &legacySlug); err != nil {
		t.Fatal(err)
	}
	if roleID != 3 || legacySlug != "user" {
		t.Fatalf("reassigned user = %d/%q, want 3/user", roleID, legacySlug)
	}
	if _, err := model.Get(role.ID); !errors.Is(err, ErrRoleNotFound) {
		t.Fatalf("deleted role lookup error = %v, want ErrRoleNotFound", err)
	}
}

func TestValidateDefaultRoleChangeProtectsConfiguredRole(t *testing.T) {
	tests := []struct {
		name        string
		currentName string
		nextName    string
		defaultName string
		wantErr     error
	}{
		{name: "configured role cannot be renamed", currentName: "reviewer", nextName: "editor", defaultName: "reviewer", wantErr: ErrDefaultRole},
		{name: "configured role cannot be deleted", currentName: "reviewer", defaultName: "reviewer", wantErr: ErrDefaultRole},
		{name: "other role can be renamed", currentName: "editor", nextName: "reviewer", defaultName: "user"},
		{name: "configured role can keep its name", currentName: "reviewer", nextName: "reviewer", defaultName: "reviewer"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateDefaultRoleChange(test.currentName, test.nextName, test.defaultName)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("validateDefaultRoleChange() error = %v, want %v", err, test.wantErr)
			}
		})
	}
}

func storeForModelTest(db *sql.DB) *database.Store {
	return database.NewStore(db)
}
