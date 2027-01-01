package backup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/database"
)

func TestSeedRemoteFromSQLiteCopiesOnlyIntoEmptyRemoteTables(t *testing.T) {
	dataDir := t.TempDir()
	databaseDir := filepath.Join(dataDir, "db")
	if err := os.MkdirAll(databaseDir, 0o700); err != nil {
		t.Fatal(err)
	}
	serverSource, err := database.OpenSQLite(filepath.Join(databaseDir, "server.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	usersSource, err := database.OpenSQLite(filepath.Join(databaseDir, "users.db"), 1)
	if err != nil {
		_ = serverSource.Close()
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		store *database.Store
		ddl   []string
		rows  []string
	}{
		{serverSource, []string{`CREATE TABLE server_state (id TEXT PRIMARY KEY, value TEXT NOT NULL)`, `CREATE TABLE app_secrets (name TEXT PRIMARY KEY, value TEXT NOT NULL)`}, []string{`INSERT INTO server_state VALUES ('server.spec_version', '202612311200')`, `INSERT INTO app_secrets VALUES ('installation_secret', 'source-secret')`}},
		{usersSource, []string{`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT NOT NULL)`}, []string{`INSERT INTO users VALUES (7, 'restored-user')`}},
	} {
		for _, statement := range fixture.ddl {
			if _, err := fixture.store.DB().Exec(statement); err != nil {
				t.Fatalf("create SQLite fixture: %v", err)
			}
		}
		for _, statement := range fixture.rows {
			if _, err := fixture.store.DB().Exec(statement); err != nil {
				t.Fatalf("seed SQLite fixture: %v", err)
			}
		}
	}
	if err := serverSource.Close(); err != nil {
		t.Fatal(err)
	}
	if err := usersSource.Close(); err != nil {
		t.Fatal(err)
	}

	serverTarget, err := database.OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = serverTarget.Close() }()
	usersTarget, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = usersTarget.Close() }()
	for _, fixture := range []struct {
		store *database.Store
		ddl   []string
		rows  []string
	}{
		{serverTarget, []string{`CREATE TABLE server_state (id TEXT PRIMARY KEY, value TEXT NOT NULL)`, `CREATE TABLE app_secrets (name TEXT PRIMARY KEY, value TEXT NOT NULL)`}, []string{`INSERT INTO app_secrets VALUES ('installation_secret', 'remote-secret')`}},
		{usersTarget, []string{`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT NOT NULL)`}, nil},
	} {
		for _, statement := range fixture.ddl {
			if _, err := fixture.store.DB().Exec(statement); err != nil {
				t.Fatalf("create target fixture: %v", err)
			}
		}
		for _, statement := range fixture.rows {
			if _, err := fixture.store.DB().Exec(statement); err != nil {
				t.Fatalf("seed target fixture: %v", err)
			}
		}
	}
	if err := seedRemoteFromSQLite(serverTarget, usersTarget, dataDir); err != nil {
		t.Fatalf("seedRemoteFromSQLite(): %v", err)
	}
	var version, restoredUser, secret string
	if err := serverTarget.DB().QueryRow(`SELECT value FROM server_state WHERE id='server.spec_version'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := usersTarget.DB().QueryRow(`SELECT username FROM users WHERE id=7`).Scan(&restoredUser); err != nil {
		t.Fatal(err)
	}
	if err := serverTarget.DB().QueryRow(`SELECT value FROM app_secrets WHERE name='installation_secret'`).Scan(&secret); err != nil {
		t.Fatal(err)
	}
	if version != "202612311200" || restoredUser != "restored-user" || secret != "remote-secret" {
		t.Fatalf("seeded values = (%q, %q, %q), want restored server/user rows and preserved remote secret", version, restoredUser, secret)
	}
}
