package database

import (
	"strings"
	"testing"
)

func TestReplicationTablesAreCreatedForBothDatabaseSchemas(t *testing.T) {
	for name, schema := range map[string]string{"server": ServerSchema, "users": UsersSchema} {
		t.Run(name, func(t *testing.T) {
			db := openMemDB(t, "replication-schema-"+name)
			if _, err := db.Exec(schema); err != nil {
				t.Fatalf("apply %s schema: %v", name, err)
			}
			for _, table := range []string{"replication_outbox", "replication_events", "replication_versions", "replication_tombstones"} {
				var count int
				if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&count); err != nil {
					t.Fatalf("check %s table: %v", table, err)
				}
				if count != 1 {
					t.Errorf("%s table count = %d, want 1", table, count)
				}
			}
		})
	}
}

func TestReplicationTablesUseRemoteSchemaPrefixes(t *testing.T) {
	query := rewriteRemoteTableNames(`INSERT INTO srv_replication_outbox (event_id) VALUES (?) SELECT * FROM srv_replication_versions`)
	for _, table := range []string{"srv_replication_outbox", "srv_replication_versions"} {
		if !strings.Contains(query, table) {
			t.Errorf("remote query %q does not include %q", query, table)
		}
	}
	createQuery := rewriteRemoteTableNames(`CREATE TABLE IF NOT EXISTS app_secret_revocations (name TEXT PRIMARY KEY)`)
	if !strings.Contains(createQuery, "CREATE TABLE IF NOT EXISTS srv_app_secret_revocations") {
		t.Errorf("remote schema query %q does not prefix created table", createQuery)
	}
	userQuery := rewriteRemoteTableNames(`SELECT * FROM usr_replication_tombstones JOIN usr_replication_events ON 1 = 1`)
	for _, table := range []string{"usr_replication_tombstones", "usr_replication_events"} {
		if !strings.Contains(userQuery, table) {
			t.Errorf("remote user query %q does not include %q", userQuery, table)
		}
	}
}

func TestRemoteTableNamesUseDatabaseScope(t *testing.T) {
	query := `SELECT * FROM replication_outbox JOIN replication_events ON 1 = 1`
	server := rewriteRemoteTableNamesForPrefix(query, "srv_")
	users := rewriteRemoteTableNamesForPrefix(query, "usr_")
	if !strings.Contains(server, "FROM srv_replication_outbox") || !strings.Contains(server, "JOIN srv_replication_events") {
		t.Errorf("server-scoped query = %q", server)
	}
	if !strings.Contains(users, "FROM usr_replication_outbox") || !strings.Contains(users, "JOIN usr_replication_events") {
		t.Errorf("users-scoped query = %q", users)
	}
	create := rewriteRemoteTableNamesForPrefix(`CREATE TABLE IF NOT EXISTS app_secret_revocations (name TEXT PRIMARY KEY)`, "srv_")
	if !strings.Contains(create, "CREATE TABLE IF NOT EXISTS srv_app_secret_revocations") {
		t.Errorf("server-scoped migration query = %q", create)
	}
}
