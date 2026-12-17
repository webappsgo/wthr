package model

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/webappsgo/wthr/src/database"
)

// TestPasskeyTransportRoundTrip covers marshal/unmarshal of the transport
// list, including the empty and nil edge cases used by both user and admin
// passkey models.
func TestPasskeyTransportRoundTrip(t *testing.T) {
	tests := []struct {
		name       string
		transports []protocol.AuthenticatorTransport
	}{
		{name: "empty", transports: nil},
		{name: "single", transports: []protocol.AuthenticatorTransport{protocol.USB}},
		{name: "multiple", transports: []protocol.AuthenticatorTransport{protocol.USB, protocol.NFC, protocol.Internal}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			encoded, err := marshalPasskeyTransport(tt.transports)
			if err != nil {
				t.Fatalf("marshalPasskeyTransport() error = %v", err)
			}
			decoded, err := unmarshalPasskeyTransport(encoded)
			if err != nil {
				t.Fatalf("unmarshalPasskeyTransport() error = %v", err)
			}
			if len(decoded) != len(tt.transports) {
				t.Errorf("round trip length = %d, want %d", len(decoded), len(tt.transports))
			}
		})
	}

	t.Run("unmarshal empty string", func(t *testing.T) {
		decoded, err := unmarshalPasskeyTransport("")
		if err != nil {
			t.Fatalf("unmarshalPasskeyTransport() error = %v", err)
		}
		if decoded != nil {
			t.Errorf("unmarshalPasskeyTransport(\"\") = %v, want nil", decoded)
		}
	})

	t.Run("unmarshal invalid json", func(t *testing.T) {
		if _, err := unmarshalPasskeyTransport("not-json"); err == nil {
			t.Error("unmarshalPasskeyTransport() expected error for invalid JSON")
		}
	})
}

// TestPasskeyBytesRoundTrip covers the base64url encode/decode helpers,
// including the empty-input and invalid-input edge cases.
func TestPasskeyBytesRoundTrip(t *testing.T) {
	data := []byte{1, 2, 3, 255, 0}
	encoded := encodePasskeyBytes(data)
	decoded, err := decodePasskeyBytes(encoded)
	if err != nil {
		t.Fatalf("decodePasskeyBytes() error = %v", err)
	}
	if string(decoded) != string(data) {
		t.Errorf("round trip = %v, want %v", decoded, data)
	}

	t.Run("empty input", func(t *testing.T) {
		decoded, err := decodePasskeyBytes("")
		if err != nil {
			t.Fatalf("decodePasskeyBytes() error = %v", err)
		}
		if decoded != nil {
			t.Errorf("decodePasskeyBytes(\"\") = %v, want nil", decoded)
		}
	})

	t.Run("invalid base64", func(t *testing.T) {
		if _, err := decodePasskeyBytes("not valid base64!!!"); err == nil {
			t.Error("decodePasskeyBytes() expected error for invalid input")
		}
	})
}

func testCredential(id byte) *webauthn.Credential {
	return &webauthn.Credential{
		ID:              []byte{id, id, id},
		PublicKey:       []byte{id + 1, id + 1},
		AttestationType: "none",
		Transport:       []protocol.AuthenticatorTransport{protocol.USB},
		Flags: webauthn.CredentialFlags{
			BackupEligible: true,
			BackupState:    false,
		},
		Authenticator: webauthn.Authenticator{
			AAGUID:    []byte{9, 9},
			SignCount: 1,
		},
	}
}

// TestUserPasskeyModel_CreateListCountDelete exercises the full lifecycle:
// schema self-migration on first use, create, list, count, HasPasskeys,
// credential reconstruction for WebAuthn, update, and delete (including
// not-found).
func TestUserPasskeyModel_CreateListCountDelete(t *testing.T) {
	db := newModelUsersDB(t)
	userID := insertTestUser(t, db, "pk-user", "pk-user@example.com")
	model := &UserPasskeyModel{testDB: db}

	t.Run("empty before creation", func(t *testing.T) {
		has, err := model.HasPasskeys(userID)
		if err != nil {
			t.Fatalf("HasPasskeys() error = %v", err)
		}
		if has {
			t.Error("HasPasskeys() = true, want false")
		}
		count, err := model.CountByUserID(userID)
		if err != nil {
			t.Fatalf("CountByUserID() error = %v", err)
		}
		if count != 0 {
			t.Errorf("CountByUserID() = %d, want 0", count)
		}
	})

	created, err := model.CreateUserPasskeyForRPID(userID, "My Key", "example.com", testCredential(1))
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := uuid.Parse(created.ID); err != nil {
		t.Errorf("Create() ID = %q, want opaque UUID: %v", created.ID, err)
	}
	if created.Name != "My Key" {
		t.Errorf("Create() name = %q, want %q", created.Name, "My Key")
	}
	if created.RPID == "" || created.CredentialJSON == "" {
		t.Error("Create() did not persist the RP ID and serialized credential")
	}
	if _, err := model.CreateUserPasskeyForRPID(userID, "Second Key", "example.com", testCredential(2)); err != nil {
		t.Fatalf("Create() second key error = %v", err)
	}

	t.Run("ListByUserID", func(t *testing.T) {
		list, err := model.ListByUserID(userID)
		if err != nil {
			t.Fatalf("ListByUserID() error = %v", err)
		}
		if len(list) != 2 {
			t.Fatalf("ListByUserID() = %d passkeys, want 2", len(list))
		}
	})

	t.Run("CountByUserID and HasPasskeys", func(t *testing.T) {
		count, err := model.CountByUserID(userID)
		if err != nil {
			t.Fatalf("CountByUserID() error = %v", err)
		}
		if count != 2 {
			t.Errorf("CountByUserID() = %d, want 2", count)
		}
		has, err := model.HasPasskeys(userID)
		if err != nil {
			t.Fatalf("HasPasskeys() error = %v", err)
		}
		if !has {
			t.Error("HasPasskeys() = false, want true")
		}
	})

	t.Run("ListCredentialsByUserID reconstructs webauthn.Credential", func(t *testing.T) {
		creds, err := model.ListCredentialsByUserIDForRPID(userID, "example.com")
		if err != nil {
			t.Fatalf("ListCredentialsByUserID() error = %v", err)
		}
		if len(creds) != 2 {
			t.Fatalf("ListCredentialsByUserID() = %d credentials, want 2", len(creds))
		}
		if len(creds[0].ID) == 0 {
			t.Error("reconstructed credential has empty ID")
		}
		if !creds[0].Flags.BackupEligible {
			t.Error("reconstructed credential should have BackupEligible=true")
		}
	})

	t.Run("UpdateCredential", func(t *testing.T) {
		cred := testCredential(1)
		cred.Authenticator.SignCount = 42
		if err := model.UpdateCredentialForRPID(userID, "example.com", cred); err != nil {
			t.Fatalf("UpdateCredential() error = %v", err)
		}
		list, err := model.ListByUserID(userID)
		if err != nil {
			t.Fatalf("ListByUserID() error = %v", err)
		}
		found := false
		for _, p := range list {
			if p.ID == created.ID {
				found = true
				if p.SignCount != 42 {
					t.Errorf("SignCount = %d, want 42", p.SignCount)
				}
			}
		}
		if !found {
			t.Fatal("updated passkey not found in list")
		}
	})

	t.Run("UpdateCredential unknown credential", func(t *testing.T) {
		cred := testCredential(200)
		if err := model.UpdateCredentialForRPID(userID, "example.com", cred); err == nil {
			t.Error("UpdateCredential() expected error for unknown credential")
		}
	})

	t.Run("DeleteByID", func(t *testing.T) {
		if err := model.DeleteByID(userID, created.ID); err != nil {
			t.Fatalf("DeleteByID() error = %v", err)
		}
		count, err := model.CountByUserID(userID)
		if err != nil {
			t.Fatalf("CountByUserID() error = %v", err)
		}
		if count != 1 {
			t.Errorf("CountByUserID() after delete = %d, want 1", count)
		}
	})

	t.Run("DeleteByID not found", func(t *testing.T) {
		if err := model.DeleteByID(userID, "00000000-0000-4000-8000-000000000001"); err == nil {
			t.Error("DeleteByID() expected error for missing passkey")
		}
	})
}

func TestUserPasskeyModel_LegacyIntegerIDsUseStablePublicUUID(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	t.Setenv("DOMAIN", "example.com")
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatalf("write isolated server config: %v", err)
	}
	dataDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dataDir, "db"), 0o700); err != nil {
		t.Fatalf("create isolated database directory: %v", err)
	}
	legacyStore, err := database.OpenSQLite(filepath.Join(dataDir, "db", "users.db"), 1)
	if err != nil {
		t.Fatalf("open users database: %v", err)
	}
	if _, err := legacyStore.DB().Exec(database.UsersSchema); err != nil {
		_ = legacyStore.Close()
		t.Fatalf("create users schema: %v", err)
	}
	if _, err := legacyStore.DB().Exec(`INSERT INTO server_roles (id, name) VALUES (3, 'user')`); err != nil {
		_ = legacyStore.Close()
		t.Fatalf("seed user role: %v", err)
	}
	if _, err := legacyStore.DB().Exec(`INSERT INTO users (id, username, email, password_hash) VALUES (7, 'legacy-pk-user', 'legacy-pk-user@example.com', 'hash')`); err != nil {
		_ = legacyStore.Close()
		t.Fatalf("seed user: %v", err)
	}
	if _, err := legacyStore.DB().Exec(`DROP TABLE passkeys`); err != nil {
		_ = legacyStore.Close()
		t.Fatalf("drop canonical passkeys table: %v", err)
	}
	legacySchema := `CREATE TABLE passkeys (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_type TEXT NOT NULL DEFAULT 'user', user_id INTEGER NOT NULL,
		credential_id TEXT UNIQUE NOT NULL, public_key TEXT NOT NULL, aaguid TEXT,
		sign_count INTEGER DEFAULT 0, name TEXT NOT NULL, transport TEXT NOT NULL DEFAULT '[]',
		attestation_type TEXT NOT NULL DEFAULT '', backup_eligible BOOLEAN NOT NULL DEFAULT 0,
		backup_state BOOLEAN NOT NULL DEFAULT 0, state TEXT NOT NULL DEFAULT 'active', pending_expires_at INTEGER,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		last_used_at DATETIME
	)`
	if _, err := legacyStore.DB().Exec(legacySchema); err != nil {
		_ = legacyStore.Close()
		t.Fatalf("create legacy integer passkeys table: %v", err)
	}
	if err := legacyStore.Close(); err != nil {
		t.Fatalf("close legacy users database: %v", err)
	}
	dualDB, err := database.InitDualDB(dataDir)
	if err != nil {
		t.Fatalf("initialize legacy database migration: %v", err)
	}
	t.Cleanup(func() { _ = dualDB.Close() })
	db := dualDB.Users
	userID := int64(7)
	model := &UserPasskeyModel{Store: database.NewStore(db)}
	created, err := model.CreateUserPasskeyForRPID(userID, "Legacy Key", "example.com", testCredential(3))
	if err != nil {
		t.Fatalf("CreateUserPasskey() error = %v", err)
	}
	publicID, err := uuid.Parse(created.ID)
	if err != nil {
		t.Fatalf("public passkey ID %q is not a UUID: %v", created.ID, err)
	}
	if created.StoredID == created.ID {
		t.Fatal("public passkey ID exposed the stored integer ID")
	}
	again, err := EnsurePasskeyPublicID(model.getDB(), created.StoredID)
	if err != nil {
		t.Fatalf("EnsurePasskeyPublicID() error = %v", err)
	}
	if again != publicID.String() {
		t.Errorf("EnsurePasskeyPublicID() = %q, want stable %q", again, publicID.String())
	}
	resolved, err := LookupPasskeyStoredID(model.getDB(), created.ID)
	if err != nil {
		t.Fatalf("LookupPasskeyStoredID() error = %v", err)
	}
	if resolved != created.StoredID {
		t.Errorf("resolved stored ID = %q, want %q", resolved, created.StoredID)
	}
}

func TestUserPasskeyModel_PendingAcknowledgementGatesLoginAndRecoveryKeys(t *testing.T) {
	db := newModelUsersDB(t)
	userID := insertTestUser(t, db, "pending-pk-user", "pending-pk-user@example.com")
	model := &UserPasskeyModel{testDB: db}
	created, keys, acknowledgementID, err := model.CreatePendingUserPasskeyForRPID(userID, "Pending Key", "example.com", testCredential(4))
	if err != nil {
		t.Fatalf("CreatePendingUserPasskey() error = %v", err)
	}
	if len(keys) != 10 || acknowledgementID == "" {
		t.Fatalf("pending registration returned %d recovery keys and acknowledgement %q", len(keys), acknowledgementID)
	}
	if !created.PendingAck {
		t.Fatal("new passkey must remain pending until recovery keys are acknowledged")
	}
	if has, err := model.HasPasskeys(userID); err != nil || has {
		t.Fatalf("HasPasskeys() = %v, %v before acknowledgement; want false", has, err)
	}
	if credentials, err := model.ListCredentialsByUserIDForRPID(userID, "example.com"); err != nil || len(credentials) != 0 {
		t.Fatalf("ListCredentialsByUserID() returned %d credentials, %v before acknowledgement", len(credentials), err)
	}
	if _, err := (&RecoveryKeyModel{testDB: db}).GetUnusedKeysCount(int(userID)); err != nil {
		t.Fatalf("GetUnusedKeysCount() error = %v", err)
	} else if count, _ := (&RecoveryKeyModel{testDB: db}).GetUnusedKeysCount(int(userID)); count != 0 {
		t.Errorf("active recovery key count = %d before acknowledgement, want 0", count)
	}
	if err := model.AcknowledgePendingPasskey(userID, "incorrect"); err == nil {
		t.Fatal("AcknowledgePendingPasskey() accepted the wrong acknowledgement")
	}
	if err := model.AcknowledgePendingPasskey(userID, acknowledgementID); err != nil {
		t.Fatalf("AcknowledgePendingPasskey() error = %v", err)
	}
	if has, err := model.HasPasskeys(userID); err != nil || !has {
		t.Fatalf("HasPasskeys() = %v, %v after acknowledgement; want true", has, err)
	}
	if count, err := (&RecoveryKeyModel{testDB: db}).GetUnusedKeysCount(int(userID)); err != nil || count != 10 {
		t.Fatalf("active recovery key count = %d, %v after acknowledgement; want 10", count, err)
	}
	if err := model.AcknowledgePendingPasskey(userID, acknowledgementID); err == nil {
		t.Fatal("AcknowledgePendingPasskey() accepted a replayed acknowledgement")
	}
}

func TestUserPasskeyModel_ExpiredAcknowledgementDeletesPendingCredential(t *testing.T) {
	db := newModelUsersDB(t)
	userID := insertTestUser(t, db, "expired-pk-user", "expired-pk-user@example.com")
	model := &UserPasskeyModel{testDB: db}
	created, _, acknowledgementID, err := model.CreatePendingUserPasskeyForRPID(userID, "Expired Key", "example.com", testCredential(5))
	if err != nil {
		t.Fatalf("CreatePendingUserPasskey() error = %v", err)
	}
	if _, err := db.Exec(`UPDATE recovery_acknowledgements SET expires_at = ? WHERE user_type = 'user' AND user_id = ? AND credential_kind = 'passkey'`, time.Now().Add(-time.Minute).UTC().Unix(), userID); err != nil {
		t.Fatalf("expire pending acknowledgement: %v", err)
	}
	if err := model.AcknowledgePendingPasskey(userID, acknowledgementID); !errors.Is(err, ErrPasskeyAcknowledgementExpired) {
		t.Fatalf("AcknowledgePendingPasskey() error = %v, want %v", err, ErrPasskeyAcknowledgementExpired)
	}
	if _, err := LookupPasskeyStoredID(model.getDB(), created.ID); err == nil {
		t.Fatal("expired pending credential still resolves by public ID")
	}
	if count, err := model.CountByUserID(userID); err != nil || count != 0 {
		t.Fatalf("CountByUserID() = %d, %v after expiry; want 0", count, err)
	}
}

// TestUserPasskeyModel_GetDB_FallsBackToGlobal verifies getDB() prefers the
// injected DB field but falls back to the global accessor when nil.
func TestUserPasskeyModel_GetDB_FallsBackToGlobal(t *testing.T) {
	db := newModelUsersDB(t)
	model := &UserPasskeyModel{testDB: db}
	if model.getDB().DB() != db {
		t.Error("getDB() should return the injected DB")
	}

	setModelGlobalDualDB(t, nil, db)
	fallback := &UserPasskeyModel{}
	if fallback.getDB().DB() != db {
		t.Error("getDB() should fall back to database.GetUsersStore() when DB field is nil")
	}
}
