package database

import (
	"context"
	"testing"
)

func TestMigrateAdminExternalIdentityIndexDefersDuplicatesAndRetries(t *testing.T) {
	db := openMemDB(t, "admin_identity_index")
	if _, err := db.Exec(UsersSchema); err != nil {
		t.Fatalf("apply users schema: %v", err)
	}
	if _, err := db.Exec(`CREATE INDEX idx_admins_source_external ON admins(source, external_id)`); err != nil {
		t.Fatalf("create legacy index: %v", err)
	}
	for _, row := range []struct{ username, email string }{
		{"linked-one", "one@example.test"},
		{"linked-two", "two@example.test"},
	} {
		if _, err := db.Exec(`INSERT INTO admins (username,email,password_hash,source,external_id) VALUES (?,?,?,'oidc:example','subject-1')`, row.username, row.email, "hash"); err != nil {
			t.Fatalf("seed duplicate identity: %v", err)
		}
	}
	if err := migrateAdminExternalIdentityIndex(db, "sqlite", "admins"); err != nil {
		t.Fatalf("migration with duplicate identities: %v", err)
	}
	exists, unique, err := adminIdentityIndexState(context.Background(), db, "sqlite", "admins", "idx_admins_source_external")
	if err != nil || !exists || unique {
		t.Fatalf("legacy index state with duplicates = (%t, %t, %v), want (true, false, nil)", exists, unique, err)
	}
	if _, err := db.Exec(`DELETE FROM admins WHERE username='linked-two'`); err != nil {
		t.Fatalf("resolve duplicate identity: %v", err)
	}
	if err := migrateAdminExternalIdentityIndex(db, "sqlite", "admins"); err != nil {
		t.Fatalf("migration after duplicate resolution: %v", err)
	}
	if err := migrateAdminExternalIdentityIndex(db, "sqlite", "admins"); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	exists, unique, err = adminIdentityIndexState(context.Background(), db, "sqlite", "admins", "idx_admins_source_external")
	if err != nil || !exists || !unique {
		t.Fatalf("migrated index state = (%t, %t, %v), want (true, true, nil)", exists, unique, err)
	}
}
