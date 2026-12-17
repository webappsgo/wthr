package database

import (
	"path/filepath"
	"testing"
)

func TestStoreIsClusterPrimary(t *testing.T) {
	t.Run("local SQLite is single instance", func(t *testing.T) {
		store, err := OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
		if err != nil {
			t.Fatalf("OpenSQLite() error = %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })
		if store.IsClusterPrimary() {
			t.Fatal("SQLite store must not enable cluster mode")
		}
	})

	t.Run("remote SQL primary enables cluster mode", func(t *testing.T) {
		db, err := openRemoteSQLDriverScoped("postgres", "postgres://localhost/wthr?sslmode=disable", "srv_")
		if err != nil {
			t.Fatalf("openRemoteSQLDriverScoped() error = %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if !NewStore(db).IsClusterPrimary() {
			t.Fatal("remote PostgreSQL primary must enable cluster mode")
		}
	})

	t.Run("libSQL remains single instance", func(t *testing.T) {
		db, err := openLibSQLScoped("http://localhost:8080", "", "srv_")
		if err != nil {
			t.Fatalf("openLibSQLScoped() error = %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if NewStore(db).IsClusterPrimary() {
			t.Fatal("libSQL store must not enable cluster mode")
		}
	})
}
