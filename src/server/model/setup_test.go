package model

import (
	"testing"

	"github.com/webappsgo/wthr/src/database"
)

func TestSetupProgressAndCompletion(t *testing.T) {
	db := newModelUsersDB(t)
	setup := &SetupModel{testDB: db}
	progress, err := setup.Progress()
	if err != nil {
		t.Fatalf("read initial progress: %v", err)
	}
	if progress.Account != "pending" || progress.Token != "pending" || progress.Config != "pending" || progress.Security != "pending" || progress.Services != "pending" {
		t.Fatalf("initial progress = %#v, want every step pending", progress)
	}
	if err := setup.RequireStepOrder("token"); err == nil {
		t.Fatal("token step passed before account completion")
	}

	if _, err := db.Exec(`INSERT INTO admins (username, email, password_hash, is_super_admin, is_active) VALUES ('primary', 'primary@example.com', 'hash', 1, 0)`); err != nil {
		t.Fatalf("insert pending admin: %v", err)
	}
	if err := setup.MarkStepDone("account"); err != nil {
		t.Fatalf("mark account done: %v", err)
	}
	if err := (&AdminModel{Store: database.NewStore(db)}).StoreDefaultAPIToken(1, "adm_setup_test_token"); err != nil {
		t.Fatalf("store pending API token hash: %v", err)
	}
	if err := setup.MarkStepDone("token"); err != nil {
		t.Fatalf("acknowledge token: %v", err)
	}
	for _, step := range []string{"config", "security"} {
		if err := setup.MarkStepDone(step); err != nil {
			t.Fatalf("mark %s done: %v", step, err)
		}
	}
	if err := setup.Complete(); err == nil {
		t.Fatal("completion passed while services are pending")
	}
	var active bool
	if err := db.QueryRow(`SELECT is_active FROM admins WHERE id = 1`).Scan(&active); err != nil {
		t.Fatalf("read admin after rejected completion: %v", err)
	}
	if active {
		t.Fatal("rejected completion activated the pending administrator")
	}

	if err := setup.MarkStepDone("services"); err != nil {
		t.Fatalf("mark services done: %v", err)
	}
	if err := setup.Complete(); err != nil {
		t.Fatalf("complete setup: %v", err)
	}
	if err := db.QueryRow(`SELECT is_active FROM admins WHERE id = 1`).Scan(&active); err != nil {
		t.Fatalf("read activated admin: %v", err)
	}
	if !active {
		t.Fatal("successful completion left the primary administrator inactive")
	}
}
