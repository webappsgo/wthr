package database

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestDeleteUserAccountRemovesDependentRowsInOrder(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(UsersSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO server_roles (id, name) VALUES (3, 'user')`); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO users (id, username, email, password_hash) VALUES (7, 'u', 'u@example.com', 'hash')`,
		`INSERT INTO admins (id, username, email, password_hash) VALUES (7, 'a', 'a@example.com', 'hash')`,
		`INSERT INTO user_sessions (id, user_id, token_hash, expires_at) VALUES (11, 7, 'session-hash', '2099-01-01')`,
		`INSERT INTO user_saml_sessions (session_id, provider_name, external_id, name_id) VALUES (11, 'idp', 'ext', 'name')`,
		`INSERT INTO user_saved_locations (id, user_id, name, latitude, longitude) VALUES (13, 7, 'home', 1, 2)`,
		`INSERT INTO user_weather_alerts (location_id, alert_type, severity, title, message) VALUES (13, 'rain', 'info', 'Rain', 'Rain expected')`,
		`INSERT INTO user_weather_alert_history (user_id, location_id, alert_type) VALUES (7, 13, 'rain')`,
		`INSERT INTO user_invites (code, invited_by, used_by) VALUES ('invite', 7, 7)`,
		`INSERT INTO invites (kind, code_hash, username, role, max_uses, use_count, status, created_by, used_by) VALUES ('user', 'user-hash', 'invitee', 'user', 1, 0, 'active', 8, 7)`,
		`INSERT INTO user_notifications (id, user_id, type, title, message) VALUES ('n', 7, 'info', 'Title', 'Body')`,
		`INSERT INTO user_notification_preferences (user_id) VALUES (7)`,
		`INSERT INTO user_notification_channel_preferences (user_id, channel_type) VALUES (7, 'email')`,
		`INSERT INTO notification_subscriptions (user_id, subscription_type, subscription_category) VALUES (7, 'weather', 'alerts')`,
		`INSERT INTO recovery_keys (user_type, user_id, set_id, key_hash, state) VALUES ('user', 7, 'set', 'recovery', 'active')`,
		`INSERT INTO user_preferences (user_id) VALUES (7)`,
		`INSERT INTO user_oidc_mappings (user_id, provider_name, provider_user_id, issuer) VALUES (7, 'oidc', 'sub', 'issuer')`,
		`INSERT INTO user_ldap_mappings (user_id, ldap_server, ldap_dn, ldap_uid) VALUES (7, 'ldap', 'dn', 'uid')`,
		`INSERT INTO user_saml_mappings (user_id, provider_name, external_id) VALUES (7, 'saml', 'ext')`,
		`INSERT INTO email_verifications (user_id, email, token_hash, token, expires_at) VALUES (7, 'u@example.com', 'verify-hash', 'verify', '2099-01-01')`,
		`INSERT INTO email_verifications (user_type, user_id, email, token_hash, token, expires_at) VALUES ('admin', 7, 'a@example.com', 'admin-verify-hash', 'admin-verify', '2099-01-01')`,
		`INSERT INTO password_resets (user_id, token, expires_at) VALUES (7, 'reset', '2099-01-01')`,
		`INSERT INTO user_activity_log (user_id, activity_type) VALUES (7, 'login')`,
		`INSERT INTO passkeys (user_type, user_id, credential_id, public_key, name, rp_id, credential_json) VALUES ('user', 7, 'cred', 'pk', 'key', 'example.com', '{}')`,
		`INSERT INTO webauthn_users (user_type, user_id, rp_id, user_handle) VALUES ('user', 7, 'example.com', 'opaque-user-handle')`,
		`INSERT INTO tokens (owner_type, owner_id, name, token_hash, token_prefix, token_last4) VALUES ('user', 7, 'api', 'api-hash', 'usr_', '1234')`,
	} {
		if _, err := store.DB().Exec(statement); err != nil {
			t.Fatalf("seed dependent rows: %v\n%s", err, statement)
		}
	}
	if err := DeleteUserAccount(context.Background(), store, 7); err != nil {
		t.Fatalf("DeleteUserAccount: %v", err)
	}
	for _, table := range []string{
		"users", "user_sessions", "user_saml_sessions", "user_saved_locations",
		"user_weather_alerts", "user_weather_alert_history", "user_notifications",
		"user_notification_preferences", "user_notification_channel_preferences",
		"notification_subscriptions", "recovery_keys",
		"user_preferences", "user_oidc_mappings", "user_ldap_mappings",
		"user_saml_mappings", "password_resets",
		"user_activity_log", "passkeys", "webauthn_users", "tokens",
	} {
		var count int
		if err := store.DB().QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if count != 0 {
			t.Errorf("%s has %d rows after deletion", table, count)
		}
	}
	var remainingVerifications int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM email_verifications WHERE user_type = 'admin' AND user_id = 7`).Scan(&remainingVerifications); err != nil {
		t.Fatal(err)
	}
	if remainingVerifications != 1 {
		t.Fatalf("admin verifications after user deletion = %d, want 1", remainingVerifications)
	}
	var invitedBy, usedBy int
	if err := store.DB().QueryRow(`SELECT invited_by IS NULL, used_by IS NULL FROM user_invites WHERE code='invite'`).Scan(&invitedBy, &usedBy); err != nil {
		t.Fatal(err)
	}
	if invitedBy != 1 || usedBy != 1 {
		t.Fatalf("invite references = (%d, %d), want both NULL", invitedBy, usedBy)
	}
	var sharedUsedBy sql.NullInt64
	var sharedCreatedBy int64
	if err := store.DB().QueryRow(`SELECT created_by, used_by FROM invites WHERE code_hash = 'user-hash'`).Scan(&sharedCreatedBy, &sharedUsedBy); err != nil {
		t.Fatal(err)
	}
	if sharedCreatedBy != 8 || sharedUsedBy.Valid {
		t.Fatalf("shared invite references = (%d, %+v), want creator 8 and no deleted redeemer", sharedCreatedBy, sharedUsedBy)
	}
}

func TestDeleteAdminRowsRemovesDependentRowsInOrder(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(UsersSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO server_roles (id, name) VALUES (3, 'user')`); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO admins (id, username, email, password_hash) VALUES (3, 'admin', 'a@example.com', 'hash')`,
		`INSERT INTO email_verifications (user_type, user_id, email, token_hash, token, expires_at) VALUES ('admin', 3, 'a@example.com', 'admin-verify-hash', 'admin-verify', '2099-01-01')`,
		`INSERT INTO admin_saml_mappings (admin_id, provider_name, external_id) VALUES (3, 'saml', 'ext')`,
		`INSERT INTO recovery_keys (user_type, user_id, set_id, key_hash, state) VALUES ('admin', 3, 'set', 'recovery', 'active')`,
		`INSERT INTO admin_invites (token, invited_by, expires_at, used_by) VALUES ('invite', 3, '2099-01-01', 3)`,
		`INSERT INTO invites (kind, code_hash, role, max_uses, use_count, status, created_by, used_by) VALUES ('server_admin', 'admin-hash', 'admin', 1, 0, 'active', 3, 3)`,
		`INSERT INTO admin_notifications (id, admin_id, type, title, message) VALUES ('n', 3, 'info', 'Title', 'Body')`,
		`INSERT INTO admin_notification_preferences (admin_id) VALUES (3)`,
		`INSERT INTO admin_preferences (admin_id, preferences) VALUES (3, '{}')`,
		`INSERT INTO passkeys (user_type, user_id, credential_id, public_key, name, rp_id, credential_json) VALUES ('admin', 3, 'cred', 'pk', 'key', 'example.com', '{}')`,
		`INSERT INTO webauthn_users (user_type, user_id, rp_id, user_handle) VALUES ('admin', 3, 'example.com', 'opaque-admin-handle')`,
		`INSERT INTO tokens (owner_type, owner_id, name, token_hash, token_prefix, token_last4) VALUES ('admin', 3, 'api', 'api-hash', 'adm_', '1234')`,
	} {
		if _, err := store.DB().Exec(statement); err != nil {
			t.Fatalf("seed dependent rows: %v\n%s", err, statement)
		}
	}
	if err := WithTransaction(context.Background(), store, func(tx *sql.Tx) error {
		return DeleteAdminRows(context.Background(), tx, 3)
	}); err != nil {
		t.Fatalf("DeleteAdminRows: %v", err)
	}
	for _, table := range []string{
		"admins", "email_verifications", "admin_saml_mappings", "recovery_keys", "admin_invites",
		"admin_notifications", "admin_notification_preferences", "admin_preferences", "passkeys", "webauthn_users", "tokens",
	} {
		var count int
		if err := store.DB().QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if count != 0 {
			t.Errorf("%s has %d rows after deletion", table, count)
		}
	}
	var sharedCreator, sharedRedeemer sql.NullInt64
	if err := store.DB().QueryRow(`SELECT created_by, used_by FROM invites WHERE code_hash = 'admin-hash'`).Scan(&sharedCreator, &sharedRedeemer); err != nil {
		t.Fatal(err)
	}
	if sharedCreator.Valid || sharedRedeemer.Valid {
		t.Fatalf("shared invite retained deleted admin references: created_by=%+v used_by=%+v", sharedCreator, sharedRedeemer)
	}
}

func TestSessionDeletesRequireExplicitSAMLChildCleanup(t *testing.T) {
	users, err := OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = users.Close() })
	if _, err := users.DB().Exec(UsersSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := users.DB().Exec(`INSERT INTO server_roles (id, name) VALUES (3, 'user')`); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO users (id, username, email, password_hash) VALUES (1, 'u', 'u@example.com', 'hash')`,
		`INSERT INTO user_sessions (id, user_id, token_hash, expires_at) VALUES (2, 1, 'user-hash', '2099-01-01')`,
		`INSERT INTO user_saml_sessions (session_id, provider_name, external_id, name_id) VALUES (2, 'idp', 'ext', 'name')`,
	} {
		if _, err := users.DB().Exec(statement); err != nil {
			t.Fatalf("seed user session: %v", err)
		}
	}
	if _, err := users.DB().Exec(`DELETE FROM user_sessions WHERE id = 2`); err == nil {
		t.Fatal("direct user session delete succeeded while SAML metadata still references it")
	}
	if err := DeleteUserSessionByID(context.Background(), users, 2); err != nil {
		t.Fatalf("DeleteUserSessionByID: %v", err)
	}

	server, err := OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	if _, err := server.DB().Exec(ServerSchema); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO admin_sessions (id, token_hash, admin_id, expires_at) VALUES ('a', 'admin-hash', 1, '2099-01-01')`,
		`INSERT INTO admin_saml_sessions (session_id, provider_name, external_id, name_id) VALUES ('a', 'idp', 'ext', 'name')`,
	} {
		if _, err := server.DB().Exec(statement); err != nil {
			t.Fatalf("seed admin session: %v", err)
		}
	}
	if _, err := server.DB().Exec(`DELETE FROM admin_sessions WHERE id = 'a'`); err == nil {
		t.Fatal("direct admin session delete succeeded while SAML metadata still references it")
	}
	if err := DeleteAdminSessionByID(context.Background(), server, "a"); err != nil {
		t.Fatalf("DeleteAdminSessionByID: %v", err)
	}
}
