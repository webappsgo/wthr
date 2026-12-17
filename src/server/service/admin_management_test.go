package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/database"
	models "github.com/webappsgo/wthr/src/server/model"
	_ "modernc.org/sqlite"
)

func setupAdminManagementDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+t.Name()+"_admin_management?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	for _, schema := range []string{database.ServerSchema, database.UsersSchema} {
		if _, err := db.Exec(schema); err != nil {
			t.Fatalf("apply test schema: %v", err)
		}
	}
	return db
}

func wireAdminManagementGlobalDB(t *testing.T, db *sql.DB) {
	t.Helper()
	database.SetGlobalDualDB(&database.DualDB{Server: db, Users: db})
	t.Cleanup(func() { database.SetGlobalDualDB(nil) })
}

func TestAdminManagementDisableEnableDelete(t *testing.T) {
	db := setupAdminManagementDB(t)
	wireAdminManagementGlobalDB(t, db)
	store := serviceStoreForDB(db)
	adminModel := &models.AdminModel{Store: store}
	primary, err := adminModel.CreateAdminAccount("primaryadmin", "primary@example.test", "correct-horse-battery-staple", true)
	if err != nil {
		t.Fatalf("create primary admin: %v", err)
	}
	actor, err := adminModel.CreateAdminAccount("ordinaryactor", "actor@example.test", "correct-horse-battery-staple", false)
	if err != nil {
		t.Fatalf("create acting admin: %v", err)
	}
	target, err := adminModel.CreateAdminAccount("managedadmin", "managed@example.test", "correct-horse-battery-staple", false)
	if err != nil {
		t.Fatalf("create target admin: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO admin_sessions (id, token_hash, admin_id, expires_at) VALUES ('managed-session', 'session-hash', ?, ?)`, target.ID, time.Now().UTC().Add(time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatalf("create target session: %v", err)
	}
	var events []AuditEvent
	management := NewAdminManagementService(store, store, func(event AuditEvent) error {
		events = append(events, event)
		return nil
	})
	ctx := context.Background()
	const reason = "account access needs temporary suspension"

	if _, err := management.Disable(ctx, actor.ID, actor.Username, target.Username, "short", "127.0.0.1", "test-agent", "request-1"); !errors.Is(err, ErrAdminManagementReason) {
		t.Fatalf("short reason error = %v, want validation error", err)
	}
	if _, err := management.Disable(ctx, actor.ID, actor.Username, primary.Username, reason, "127.0.0.1", "test-agent", "request-1"); !errors.Is(err, ErrAdminManagementUnavailable) {
		t.Fatalf("primary target error = %v, want generic unavailable", err)
	}
	if _, err := management.Disable(ctx, actor.ID, actor.Username, actor.Username, reason, "127.0.0.1", "test-agent", "request-1"); !errors.Is(err, ErrAdminManagementUnavailable) {
		t.Fatalf("self target error = %v, want generic unavailable", err)
	}
	if _, err := management.Disable(ctx, actor.ID, actor.Username, "unknownadmin", reason, "127.0.0.1", "test-agent", "request-1"); !errors.Is(err, ErrAdminManagementUnavailable) {
		t.Fatalf("unknown target error = %v, want generic unavailable", err)
	}

	result, err := management.Disable(ctx, actor.ID, actor.Username, target.Username, reason, "127.0.0.1", "test-agent", "request-1")
	if err != nil {
		t.Fatalf("disable target: %v", err)
	}
	if result.Status != "disabled" || !result.Changed || result.ActiveSessionsRevoked != 1 {
		t.Fatalf("disable result = %+v", result)
	}
	var active bool
	if err := db.QueryRow(`SELECT is_active FROM admins WHERE id = ?`, target.ID).Scan(&active); err != nil || active {
		t.Fatalf("target is_active = %v, err=%v; want false", active, err)
	}
	var tokens, sessions int
	if err := db.QueryRow(`SELECT COUNT(*) FROM tokens WHERE owner_type = 'admin' AND owner_id = ?`, target.ID).Scan(&tokens); err != nil || tokens != 0 {
		t.Fatalf("target token count = %d, err=%v; want 0", tokens, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM admin_sessions WHERE admin_id = ?`, target.ID).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("target session count = %d, err=%v; want 0", sessions, err)
	}
	result, err = management.Disable(ctx, actor.ID, actor.Username, target.Username, reason, "127.0.0.1", "test-agent", "request-2")
	if err != nil || result.Changed || result.Status != "disabled" {
		t.Fatalf("idempotent disable = %+v, err=%v", result, err)
	}
	if _, err := management.Enable(ctx, actor.ID, actor.Username, target.Username, "short", "127.0.0.1", "test-agent", "request-3"); !errors.Is(err, ErrAdminManagementReason) {
		t.Fatalf("short enable reason error = %v, want validation error", err)
	}
	result, err = management.Enable(ctx, actor.ID, actor.Username, target.Username, "access review completed successfully", "127.0.0.1", "test-agent", "request-3")
	if err != nil || !result.Changed || result.Status != "active" {
		t.Fatalf("enable = %+v, err=%v", result, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM tokens WHERE owner_type = 'admin' AND owner_id = ?`, target.ID).Scan(&tokens); err != nil || tokens != 0 {
		t.Fatalf("target tokens after enable = %d, err=%v; want credentials to remain revoked", tokens, err)
	}
	if err := management.Delete(ctx, actor.ID, actor.Username, target.Username, "wrong", "127.0.0.1", "test-agent", "request-4"); !errors.Is(err, ErrAdminManagementConfirm) {
		t.Fatalf("mismatched delete confirmation error = %v, want validation error", err)
	}
	if err := management.Delete(ctx, actor.ID, actor.Username, target.Username, target.Username, "127.0.0.1", "test-agent", "request-4"); err != nil {
		t.Fatalf("delete target: %v", err)
	}
	if _, err := adminModel.GetByID(target.ID); err == nil {
		t.Fatal("target admin remains after delete")
	}
	if len(events) != 4 || events[0].Event != "admin.disabled" || events[0].Reason != reason || events[1].Event != "admin.disabled" || events[2].Event != "admin.enabled" || events[3].Event != "admin.deleted" {
		t.Fatalf("audit events = %+v", events)
	}
}

func TestAdminManagementCannotDisableFinalActiveAdmin(t *testing.T) {
	db := setupAdminManagementDB(t)
	wireAdminManagementGlobalDB(t, db)
	store := serviceStoreForDB(db)
	adminModel := &models.AdminModel{Store: store}
	primary, err := adminModel.CreateAdminAccount("finalprimary", "primary@example.test", "correct-horse-battery-staple", true)
	if err != nil {
		t.Fatalf("create primary admin: %v", err)
	}
	actor, err := adminModel.CreateAdminAccount("disabledactor", "actor@example.test", "correct-horse-battery-staple", false)
	if err != nil {
		t.Fatalf("create acting admin: %v", err)
	}
	target, err := adminModel.CreateAdminAccount("finalactive", "target@example.test", "correct-horse-battery-staple", false)
	if err != nil {
		t.Fatalf("create target admin: %v", err)
	}
	if _, err := db.Exec(`UPDATE admins SET is_active = 0 WHERE id IN (?, ?)`, primary.ID, actor.ID); err != nil {
		t.Fatalf("leave one active admin: %v", err)
	}
	management := NewAdminManagementService(store, store, func(AuditEvent) error { return nil })
	if _, err := management.Disable(context.Background(), actor.ID, actor.Username, target.Username, "valid reason for disable", "", "", ""); !errors.Is(err, ErrAdminManagementTransition) {
		t.Fatalf("last active target error = %v, want transition conflict", err)
	}
}

func TestAdminManagementCanReenablePrimary(t *testing.T) {
	db := setupAdminManagementDB(t)
	wireAdminManagementGlobalDB(t, db)
	store := serviceStoreForDB(db)
	adminModel := &models.AdminModel{Store: store}
	primary, err := adminModel.CreateAdminAccount("disabledprimary", "primary@example.test", "correct-horse-battery-staple", true)
	if err != nil {
		t.Fatalf("create primary admin: %v", err)
	}
	actor, err := adminModel.CreateAdminAccount("primaryrestorer", "restorer@example.test", "correct-horse-battery-staple", false)
	if err != nil {
		t.Fatalf("create acting admin: %v", err)
	}
	if _, err := db.Exec(`UPDATE admins SET is_active = 0 WHERE id = ?`, primary.ID); err != nil {
		t.Fatalf("disable primary fixture: %v", err)
	}
	management := NewAdminManagementService(store, store, func(AuditEvent) error { return nil })
	result, err := management.Enable(context.Background(), actor.ID, actor.Username, primary.Username, "primary admin access has been restored", "", "", "")
	if err != nil {
		t.Fatalf("enable primary admin: %v", err)
	}
	if !result.Changed || result.Status != "active" {
		t.Fatalf("enable result = %+v, want changed active account", result)
	}
}
