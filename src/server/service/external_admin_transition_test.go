package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

func TestExternalAdminDemotionRevokesAccessAndResolvesUser(t *testing.T) {
	usersStore, serverStore := newExternalAdminTransitionStores(t)
	if _, err := usersStore.DB().Exec(`INSERT INTO server_roles (id,name) VALUES (1,'user')`); err != nil {
		t.Fatalf("create user role: %v", err)
	}
	if _, err := usersStore.DB().Exec(`INSERT INTO admins (id,username,email,password,source,external_id,groups_json) VALUES (7,'weather-admin','admin@example.test','argon-hash','oidc:weather','sub-7','["operators"]')`); err != nil {
		t.Fatalf("create external admin: %v", err)
	}
	if _, err := usersStore.DB().Exec(`INSERT INTO users (id,username,email,source,external_id,role_id) VALUES (11,'weather-user','user@example.test','oidc:weather','sub-7',1)`); err != nil {
		t.Fatalf("create mapped regular user: %v", err)
	}
	if _, err := usersStore.DB().Exec(`INSERT INTO tokens (owner_type,owner_id,name,token_hash,token_prefix,token_last4,scope) VALUES ('admin',7,'profile','hash','adm_12345','abcd','global')`); err != nil {
		t.Fatalf("create admin token: %v", err)
	}
	if _, err := serverStore.DB().Exec(`INSERT INTO admin_sessions (id,token_hash,admin_id,ip_address,expires_at) VALUES ('session-7','session-hash',7,'127.0.0.1',?)`, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatalf("create admin session: %v", err)
	}

	result, err := DemoteExternalAdmin(context.Background(), usersStore, serverStore, "oidc:weather", "sub-7", "weather", "192.0.2.8", "test-agent")
	if err != nil {
		t.Fatalf("DemoteExternalAdmin: %v", err)
	}
	if !result.AdminFound || !result.AdminWasActive || result.AdminID != 7 || result.AdminUsername != "weather-admin" || result.UserID != 11 {
		t.Fatalf("demotion result = %+v", result)
	}
	var active int
	var groups string
	if err := usersStore.DB().QueryRow(`SELECT is_active,groups_json FROM admins WHERE id=7`).Scan(&active, &groups); err != nil {
		t.Fatalf("read demoted admin: %v", err)
	}
	if active != 0 || groups != "[]" {
		t.Fatalf("admin after demotion = (active %d, groups %s), want disabled with empty groups", active, groups)
	}
	for _, query := range []string{
		`SELECT COUNT(*) FROM tokens WHERE owner_type='admin' AND owner_id=7`,
		`SELECT COUNT(*) FROM admin_sessions WHERE admin_id=7`,
	} {
		var count int
		db := usersStore.DB()
		if query == `SELECT COUNT(*) FROM admin_sessions WHERE admin_id=7` {
			db = serverStore.DB()
		}
		if err := db.QueryRow(query).Scan(&count); err != nil || count != 0 {
			t.Fatalf("remaining access rows for %q = %d, error %v", query, count, err)
		}
	}
	var auditDetails string
	if err := serverStore.DB().QueryRow(`SELECT details FROM audit_log WHERE action='admin.demoted'`).Scan(&auditDetails); err != nil {
		t.Fatalf("read demotion audit: %v", err)
	}
	var details map[string]string
	if err := json.Unmarshal([]byte(auditDetails), &details); err != nil || details["username"] != "weather-admin" || details["provider"] != "weather" {
		t.Fatalf("demotion audit details = %q, error %v", auditDetails, err)
	}

	if err := EnableExternalAdmin(context.Background(), usersStore, serverStore, 7, "oidc:weather", "sub-7", "weather", "192.0.2.8", "test-agent", []string{"operators"}); err != nil {
		t.Fatalf("EnableExternalAdmin: %v", err)
	}
	if err := usersStore.DB().QueryRow(`SELECT is_active,groups_json FROM admins WHERE id=7`).Scan(&active, &groups); err != nil {
		t.Fatalf("read re-enabled admin: %v", err)
	}
	if active != 1 || groups != `["operators"]` {
		t.Fatalf("admin after re-enable = (active %d, groups %s)", active, groups)
	}
	var enabledCount int
	if err := serverStore.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action='admin.enabled'`).Scan(&enabledCount); err != nil || enabledCount != 1 {
		t.Fatalf("admin.enabled event count = %d, error %v", enabledCount, err)
	}
}

func TestExternalAdminDemotionCommitsWithoutRegularUser(t *testing.T) {
	usersStore, serverStore := newExternalAdminTransitionStores(t)
	if _, err := usersStore.DB().Exec(`INSERT INTO admins (id,username,email,password,source,external_id,groups_json) VALUES (8,'no-user-admin','admin@example.test','argon-hash','ldap:weather','entry-8','["operators"]')`); err != nil {
		t.Fatalf("create external admin: %v", err)
	}
	result, err := DemoteExternalAdmin(context.Background(), usersStore, serverStore, "ldap:weather", "entry-8", "weather", "192.0.2.8", "test-agent")
	if err != nil {
		t.Fatalf("DemoteExternalAdmin: %v", err)
	}
	if !result.AdminFound || result.UserID != 0 {
		t.Fatalf("demotion result = %+v, want admin found without a user", result)
	}
	var active int
	if err := usersStore.DB().QueryRow(`SELECT is_active FROM admins WHERE id=8`).Scan(&active); err != nil || active != 0 {
		t.Fatalf("admin active state = %d, error %v; want disabled", active, err)
	}
}

func TestExternalAdminDemotionDoesNotSelectAmbiguousRegularUser(t *testing.T) {
	usersStore, serverStore := newExternalAdminTransitionStores(t)
	if _, err := usersStore.DB().Exec(`DROP INDEX idx_users_external_identity`); err != nil {
		t.Fatalf("drop uniqueness index for duplicate fixture: %v", err)
	}
	if _, err := usersStore.DB().Exec(`INSERT INTO server_roles (id,name) VALUES (1,'user')`); err != nil {
		t.Fatalf("create user role: %v", err)
	}
	if _, err := usersStore.DB().Exec(`INSERT INTO admins (id,username,email,password,source,external_id,groups_json) VALUES (10,'ambiguous-admin','admin@example.test','hash','oidc:weather','duplicate-sub','[]')`); err != nil {
		t.Fatalf("create external admin: %v", err)
	}
	for _, row := range []struct {
		id              int
		username, email string
	}{
		{21, "duplicate-one", "one@example.test"},
		{22, "duplicate-two", "two@example.test"},
	} {
		if _, err := usersStore.DB().Exec(`INSERT INTO users (id,username,email,source,external_id,role_id) VALUES (?,?,?,?,?,1)`, row.id, row.username, row.email, "oidc:weather", "duplicate-sub"); err != nil {
			t.Fatalf("create duplicate regular user: %v", err)
		}
	}
	result, err := DemoteExternalAdmin(context.Background(), usersStore, serverStore, "oidc:weather", "duplicate-sub", "weather", "192.0.2.8", "test-agent")
	if err != nil {
		t.Fatalf("DemoteExternalAdmin: %v", err)
	}
	if !result.AdminFound || result.UserID != 0 {
		t.Fatalf("demotion result = %+v, want admin demoted without choosing an ambiguous user", result)
	}
	var active int
	if err := usersStore.DB().QueryRow(`SELECT is_active FROM admins WHERE id=10`).Scan(&active); err != nil || active != 0 {
		t.Fatalf("demoted admin active state = %d, error %v", active, err)
	}
}

func TestExternalAdminTransitionHandlesMissingAndAlreadyDisabledAdmins(t *testing.T) {
	usersStore, serverStore := newExternalAdminTransitionStores(t)
	if _, err := usersStore.DB().Exec(`INSERT INTO admins (id,username,email,password,source,external_id,is_active,groups_json) VALUES (9,'disabled-admin','disabled@example.test','hash','oidc:weather','sub-9',0,'[]')`); err != nil {
		t.Fatalf("create disabled external admin: %v", err)
	}
	if _, err := serverStore.DB().Exec(`INSERT INTO admin_sessions (id,token_hash,admin_id,ip_address,expires_at) VALUES ('session-9','session-hash-9',9,'127.0.0.1',?)`, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatalf("create stale admin session: %v", err)
	}
	result, err := DemoteExternalAdmin(context.Background(), usersStore, serverStore, "oidc:weather", "missing", "weather", "192.0.2.9", "test-agent")
	if err != nil || result.AdminFound {
		t.Fatalf("missing-admin demotion = %+v, error %v", result, err)
	}
	result, err = DemoteExternalAdmin(context.Background(), usersStore, serverStore, "oidc:weather", "sub-9", "weather", "192.0.2.9", "test-agent")
	if err != nil || !result.AdminFound || result.AdminWasActive {
		t.Fatalf("already-disabled demotion = %+v, error %v", result, err)
	}
	var sessions int
	if err := serverStore.DB().QueryRow(`SELECT COUNT(*) FROM admin_sessions WHERE admin_id=9`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("stale admin sessions = %d, error %v", sessions, err)
	}
	var audits int
	if err := serverStore.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action='admin.demoted'`).Scan(&audits); err != nil || audits != 0 {
		t.Fatalf("already-disabled admin audit count = %d, error %v", audits, err)
	}
	if err := EnableExternalAdmin(context.Background(), usersStore, serverStore, 9, "oidc:weather", "wrong-subject", "weather", "192.0.2.9", "test-agent", nil); err == nil {
		t.Fatal("EnableExternalAdmin accepted a mismatched identity")
	}
	if err := EnableExternalAdmin(context.Background(), usersStore, serverStore, 9, "oidc:weather", "sub-9", "weather", "192.0.2.9", "test-agent", []string{"operators"}); err != nil {
		t.Fatalf("EnableExternalAdmin: %v", err)
	}
	if err := EnableExternalAdmin(context.Background(), usersStore, serverStore, 9, "oidc:weather", "sub-9", "weather", "192.0.2.9", "test-agent", []string{"operators"}); err != nil {
		t.Fatalf("idempotent EnableExternalAdmin: %v", err)
	}
	if err := serverStore.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action='admin.enabled'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("admin.enabled audit count = %d, error %v", audits, err)
	}
}

func TestExternalAdminTransitionRejectsUnavailableInputs(t *testing.T) {
	if _, err := DemoteExternalAdmin(context.Background(), nil, nil, "", "", "", "", ""); err == nil {
		t.Fatal("DemoteExternalAdmin accepted unavailable dependencies")
	}
	if err := EnableExternalAdmin(context.Background(), nil, nil, 0, "", "", "", "", "", nil); err == nil {
		t.Fatal("EnableExternalAdmin accepted unavailable dependencies")
	}
}

func newExternalAdminTransitionStores(t *testing.T) (*database.Store, *database.Store) {
	t.Helper()
	users, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatalf("open users database: %v", err)
	}
	if _, err := users.DB().Exec(database.UsersSchema); err != nil {
		_ = users.Close()
		t.Fatalf("create users schema: %v", err)
	}
	server, err := database.OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		_ = users.Close()
		t.Fatalf("open server database: %v", err)
	}
	if _, err := server.DB().Exec(database.ServerSchema); err != nil {
		_ = users.Close()
		_ = server.Close()
		t.Fatalf("create server schema: %v", err)
	}
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Errorf("close server database: %v", err)
		}
		if err := users.Close(); err != nil {
			t.Errorf("close users database: %v", err)
		}
	})
	return users, server
}
