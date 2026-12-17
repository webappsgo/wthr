package model

import (
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

// TestAdminPasskeyModel_CreateListCountDelete mirrors the user passkey
// lifecycle test but against the unified passkeys table in users.db, verifying the two
// models don't cross-contaminate storage.
func TestAdminPasskeyModel_CreateListCountDelete(t *testing.T) {
	db := newModelUsersDB(t)
	model := &AdminPasskeyModel{testDB: db}
	adminID := int64(1)

	t.Run("empty before creation", func(t *testing.T) {
		has, err := model.HasPasskeys(adminID)
		if err != nil {
			t.Fatalf("HasPasskeys() error = %v", err)
		}
		if has {
			t.Error("HasPasskeys() = true, want false")
		}
	})

	created, err := model.CreateAdminPasskeyForRPID(adminID, "Admin Key", "example.com", testCredential(1))
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if created.AdminID != adminID {
		t.Errorf("Create() AdminID = %d, want %d", created.AdminID, adminID)
	}
	if created.RPID == "" || created.CredentialJSON == "" {
		t.Error("Create() did not persist the RP ID and serialized credential")
	}
	if _, err := model.CreateAdminPasskeyForRPID(adminID, "Second Admin Key", "example.com", testCredential(2)); err != nil {
		t.Fatalf("Create() second key error = %v", err)
	}

	t.Run("ListByAdminID", func(t *testing.T) {
		list, err := model.ListByAdminID(adminID)
		if err != nil {
			t.Fatalf("ListByAdminID() error = %v", err)
		}
		if len(list) != 2 {
			t.Fatalf("ListByAdminID() = %d passkeys, want 2", len(list))
		}
	})

	t.Run("CountByAdminID and HasPasskeys", func(t *testing.T) {
		count, err := model.CountByAdminID(adminID)
		if err != nil {
			t.Fatalf("CountByAdminID() error = %v", err)
		}
		if count != 2 {
			t.Errorf("CountByAdminID() = %d, want 2", count)
		}
		has, err := model.HasPasskeys(adminID)
		if err != nil {
			t.Fatalf("HasPasskeys() error = %v", err)
		}
		if !has {
			t.Error("HasPasskeys() = false, want true")
		}
	})

	t.Run("ListCredentialsByAdminID reconstructs webauthn.Credential", func(t *testing.T) {
		creds, err := model.ListCredentialsByAdminIDForRPID(adminID, "example.com")
		if err != nil {
			t.Fatalf("ListCredentialsByAdminID() error = %v", err)
		}
		if len(creds) != 2 {
			t.Fatalf("ListCredentialsByAdminID() = %d credentials, want 2", len(creds))
		}
	})

	t.Run("UpdateCredential", func(t *testing.T) {
		cred := testCredential(1)
		cred.Authenticator.SignCount = 7
		if err := model.UpdateCredentialForRPID(adminID, "example.com", cred); err != nil {
			t.Fatalf("UpdateCredential() error = %v", err)
		}
		list, err := model.ListByAdminID(adminID)
		if err != nil {
			t.Fatalf("ListByAdminID() error = %v", err)
		}
		found := false
		for _, p := range list {
			if p.ID == created.ID {
				found = true
				if p.SignCount != 7 {
					t.Errorf("SignCount = %d, want 7", p.SignCount)
				}
			}
		}
		if !found {
			t.Fatal("updated admin passkey not found in list")
		}
	})

	t.Run("UpdateCredential unknown credential", func(t *testing.T) {
		if err := model.UpdateCredentialForRPID(adminID, "example.com", testCredential(200)); err == nil {
			t.Error("UpdateCredential() expected error for unknown credential")
		}
	})

	t.Run("DeleteByID", func(t *testing.T) {
		if err := model.DeleteByID(adminID, created.ID); err != nil {
			t.Fatalf("DeleteByID() error = %v", err)
		}
		count, err := model.CountByAdminID(adminID)
		if err != nil {
			t.Fatalf("CountByAdminID() error = %v", err)
		}
		if count != 1 {
			t.Errorf("CountByAdminID() after delete = %d, want 1", count)
		}
	})

	t.Run("DeleteByID not found", func(t *testing.T) {
		if err := model.DeleteByID(adminID, "00000000-0000-4000-8000-000000000001"); err == nil {
			t.Error("DeleteByID() expected error for missing passkey")
		}
	})
}

// TestAdminPasskeyModel_GetDB_FallsBackToGlobal mirrors the user-passkey
// fallback test for the users DB accessor.
func TestAdminPasskeyModel_GetDB_FallsBackToGlobal(t *testing.T) {
	db := newModelUsersDB(t)
	model := &AdminPasskeyModel{testDB: db}
	if model.getDB().DB() != db {
		t.Error("getDB() should return the injected DB")
	}

	setModelGlobalDualDB(t, nil, db)
	fallback := &AdminPasskeyModel{}
	if fallback.getDB().DB() != db {
		t.Error("getDB() should fall back to database.GetUsersStore() when DB field is nil")
	}
}

func TestAdminPasskeyRecoveryAcknowledgementActivatesOnce(t *testing.T) {
	db := newModelUsersDB(t)
	store := database.NewStore(db)
	admin, err := (&AdminModel{Store: store}).CreateAdminAccount("passkeyack", "passkeyack@example.com", "password123", false)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	passkeyModel := &AdminPasskeyModel{Store: store}
	passkey, err := passkeyModel.CreateAdminPasskeyForRPID(admin.ID, "Recovery key", "example.com", testCredential(5))
	if err != nil {
		t.Fatalf("create passkey: %v", err)
	}
	keys, ackID, err := PrepareAdminPasskeyAcknowledgement(store, admin.ID, passkey.StoredID)
	if err != nil {
		t.Fatalf("prepare acknowledgement: %v", err)
	}
	if len(keys) != 10 || ackID == "" {
		t.Fatalf("got %d recovery keys and acknowledgement %q", len(keys), ackID)
	}
	credentials, err := passkeyModel.ListCredentialsByAdminIDForRPID(admin.ID, "example.com")
	if err != nil || len(credentials) != 0 {
		t.Fatalf("pending passkey was usable: %d credentials, err=%v", len(credentials), err)
	}
	if err := AcknowledgeAdminPasskey(store, admin.ID, "invalid"); err == nil {
		t.Fatal("invalid acknowledgement accepted")
	}
	if err := AcknowledgeAdminPasskey(store, admin.ID, ackID); err != nil {
		t.Fatalf("acknowledge recovery keys: %v", err)
	}
	if err := AcknowledgeAdminPasskey(store, admin.ID, ackID); err == nil {
		t.Fatal("replayed acknowledgement accepted")
	}
	credentials, err = passkeyModel.ListCredentialsByAdminIDForRPID(admin.ID, "example.com")
	if err != nil || len(credentials) != 1 {
		t.Fatalf("acknowledged passkey not activated: %d credentials, err=%v", len(credentials), err)
	}
	renamed, err := passkeyModel.RenameByPublicID(admin.ID, passkey.ID, "  Admin key  ")
	if err != nil || renamed.Name != "Admin key" {
		t.Fatalf("rename passkey: %+v, err=%v", renamed, err)
	}
	if _, err := passkeyModel.RenameByPublicID(admin.ID, passkey.ID, "bad\nname"); err == nil {
		t.Fatal("control character in passkey name accepted")
	}
}

func TestAdminPasskeyPendingCredentialExpires(t *testing.T) {
	db := newModelUsersDB(t)
	store := database.NewStore(db)
	admin, err := (&AdminModel{Store: store}).CreateAdminAccount("passkeyexpire", "passkeyexpire@example.com", "password123", false)
	if err != nil {
		t.Fatal(err)
	}
	passkeys := &AdminPasskeyModel{Store: store}
	passkey, err := passkeys.CreateAdminPasskeyForRPID(admin.ID, "Temporary", "example.com", testCredential(6))
	if err != nil {
		t.Fatal(err)
	}
	_, acknowledgementID, err := PrepareAdminPasskeyAcknowledgement(store, admin.ID, passkey.StoredID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE recovery_acknowledgements SET expires_at = ? WHERE user_type='admin' AND user_id=? AND credential_kind='passkey'`, time.Now().Add(-time.Minute).UTC().Unix(), admin.ID); err != nil {
		t.Fatal(err)
	}
	if err := AcknowledgeAdminPasskey(store, admin.ID, acknowledgementID); err == nil {
		t.Fatal("expired acknowledgement accepted")
	}
	count, err := passkeys.CountByAdminID(admin.ID)
	if err != nil || count != 0 {
		t.Fatalf("expired credential remains: count=%d err=%v", count, err)
	}
}
