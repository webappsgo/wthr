package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/webappsgo/wthr/src/database"
)

// testAdminPassword is a fake fixture password, not a real credential.
const testAdminPassword = "test-password-123"

func TestVerifyDummyPasswordUsesFixedArgon2idHash(t *testing.T) {
	if !VerifyDummyPassword("wthr-fixed-dummy-password") {
		t.Fatal("fixed dummy password did not verify against the dummy hash")
	}
	if VerifyDummyPassword("user-submitted-password") {
		t.Fatal("submitted password unexpectedly matched the dummy hash")
	}
}

// TestHashPasswordAndVerifyPassword covers the real Argon2id round trip:
// happy path, wrong password, and malformed-hash error paths.
func TestHashPasswordAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword(testAdminPassword)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=3,p=4$") {
		t.Fatalf("unexpected hash format: %s", hash)
	}

	t.Run("correct password verifies", func(t *testing.T) {
		ok, err := VerifyPassword(testAdminPassword, hash)
		if err != nil {
			t.Fatalf("VerifyPassword: %v", err)
		}
		if !ok {
			t.Fatal("expected password to verify")
		}
	})

	t.Run("wrong password fails", func(t *testing.T) {
		ok, err := VerifyPassword("not-the-password", hash)
		if err != nil {
			t.Fatalf("VerifyPassword: %v", err)
		}
		if ok {
			t.Fatal("expected wrong password to fail verification")
		}
	})

	t.Run("empty password produces a valid distinct hash", func(t *testing.T) {
		emptyHash, err := HashPassword("")
		if err != nil {
			t.Fatalf("HashPassword empty: %v", err)
		}
		ok, err := VerifyPassword("", emptyHash)
		if err != nil {
			t.Fatalf("VerifyPassword empty: %v", err)
		}
		if !ok {
			t.Fatal("expected empty password to verify against its own hash")
		}
	})

	t.Run("malformed hash returns error", func(t *testing.T) {
		if _, err := VerifyPassword(testAdminPassword, "not-a-valid-hash"); err == nil {
			t.Fatal("expected error for malformed hash")
		}
	})

	t.Run("unsupported algorithm returns error", func(t *testing.T) {
		bogus := "$bcrypt$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA"
		if _, err := VerifyPassword(testAdminPassword, bogus); err == nil {
			t.Fatal("expected error for unsupported algorithm")
		}
	})
}

// TestGenerateAPITokenAndHash covers token generation format, hashing, and
// the prefix helper's boundary behavior on short input.
func TestGenerateAPITokenAndHash(t *testing.T) {
	token, err := GenerateAPIToken()
	if err != nil {
		t.Fatalf("GenerateAPIToken: %v", err)
	}
	if !strings.HasPrefix(token, "adm_") {
		t.Fatalf("expected adm_ prefix, got %s", token)
	}

	t.Run("hash is deterministic", func(t *testing.T) {
		h1 := HashAPIToken(token)
		h2 := HashAPIToken(token)
		if h1 != h2 {
			t.Fatal("expected HashAPIToken to be deterministic")
		}
		if len(h1) != 64 {
			t.Fatalf("expected 64-char hex sha256, got %d chars", len(h1))
		}
	})

	t.Run("different tokens hash differently", func(t *testing.T) {
		token2, err := GenerateAPIToken()
		if err != nil {
			t.Fatalf("GenerateAPIToken: %v", err)
		}
		if HashAPIToken(token) == HashAPIToken(token2) {
			t.Fatal("expected distinct tokens to hash differently")
		}
	})

	t.Run("prefix returns first 8 chars", func(t *testing.T) {
		if got := GetAPITokenPrefix(token); got != token[:8] {
			t.Fatalf("expected prefix %s, got %s", token[:8], got)
		}
	})

	t.Run("prefix on short string returns input unchanged", func(t *testing.T) {
		short := "abc"
		if got := GetAPITokenPrefix(short); got != short {
			t.Fatalf("expected %s, got %s", short, got)
		}
	})

	t.Run("prefix on empty string returns empty", func(t *testing.T) {
		if got := GetAPITokenPrefix(""); got != "" {
			t.Fatalf("expected empty string, got %q", got)
		}
	})
}

// TestAdminInviteHelpers covers IsExpired/IsUsed boundary conditions.
func TestAdminInviteHelpers(t *testing.T) {
	t.Run("not expired", func(t *testing.T) {
		inv := AdminInvite{ExpiresAt: time.Now().Add(time.Hour)}
		if inv.IsExpired() {
			t.Fatal("expected invite not to be expired")
		}
	})

	t.Run("expired", func(t *testing.T) {
		inv := AdminInvite{ExpiresAt: time.Now().Add(-time.Hour)}
		if !inv.IsExpired() {
			t.Fatal("expected invite to be expired")
		}
	})

	t.Run("unused", func(t *testing.T) {
		inv := AdminInvite{}
		if inv.IsUsed() {
			t.Fatal("expected invite not to be used")
		}
	})

	t.Run("used", func(t *testing.T) {
		now := time.Now()
		inv := AdminInvite{UsedAt: &now}
		if !inv.IsUsed() {
			t.Fatal("expected invite to be used")
		}
	})
}

// TestAdminSessionExpired covers the AdminSession.SessionExpired boundary.
func TestAdminSessionExpired(t *testing.T) {
	t.Run("active session", func(t *testing.T) {
		s := AdminSession{ExpiresAt: time.Now().Add(time.Hour)}
		if s.SessionExpired() {
			t.Fatal("expected session not expired")
		}
	})

	t.Run("expired session", func(t *testing.T) {
		s := AdminSession{ExpiresAt: time.Now().Add(-time.Hour)}
		if !s.SessionExpired() {
			t.Fatal("expected session expired")
		}
	})
}

func TestCreateOrRotateProfileAPITokenPreservesItsSettings(t *testing.T) {
	newAdminTestDB(t)
	m := &AdminModel{}
	admin, err := m.CreateAdminAccount("profile-token-admin", "profile-token@example.com", testAdminPassword, true)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	var defaultHash string
	if err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, "SELECT token_hash FROM tokens WHERE owner_type = 'admin' AND owner_id = ? AND name = 'default'", admin.ID).Scan(&defaultHash); err != nil {
		t.Fatalf("load default token hash: %v", err)
	}
	first, tokenID, created, err := m.CreateOrRotateProfileAPIToken(admin.ID)
	if err != nil {
		t.Fatalf("create profile token: %v", err)
	}
	if !created || tokenID <= 0 || !strings.HasPrefix(first, "adm_") {
		t.Fatalf("unexpected initial profile token result: id=%d created=%t", tokenID, created)
	}
	expiresAt := "2030-01-02T03:04:05Z"
	if _, err := database.ExecContext(context.Background(), m.getDB(), database.TimeoutWrite, "UPDATE tokens SET scope = ?, expires_at = ? WHERE id = ?", "read-write", expiresAt, tokenID); err != nil {
		t.Fatalf("set profile token settings: %v", err)
	}
	second, rotatedID, created, err := m.CreateOrRotateProfileAPIToken(admin.ID)
	if err != nil {
		t.Fatalf("rotate profile token: %v", err)
	}
	if created || rotatedID != tokenID || second == first {
		t.Fatalf("rotation did not retain the profile token row: id=%d want=%d created=%t", rotatedID, tokenID, created)
	}
	var gotHash, gotScope, gotExpiry, gotDefaultHash string
	if err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, "SELECT token_hash, scope, expires_at FROM tokens WHERE id = ?", tokenID).Scan(&gotHash, &gotScope, &gotExpiry); err != nil {
		t.Fatalf("load rotated profile token: %v", err)
	}
	if err := database.QueryRowContext(context.Background(), m.getDB(), database.TimeoutSimpleSelect, "SELECT token_hash FROM tokens WHERE owner_type = 'admin' AND owner_id = ? AND name = 'default'", admin.ID).Scan(&gotDefaultHash); err != nil {
		t.Fatalf("reload default token hash: %v", err)
	}
	if gotHash != HashAPIToken(second) || gotScope != "read-write" || gotExpiry != expiresAt || gotDefaultHash != defaultHash {
		t.Fatalf("rotation changed token settings or unrelated token: scope=%q expiry=%q", gotScope, gotExpiry)
	}
}

// newAdminTestDB creates an in-memory server DB with ServerSchema applied
// and wires it as the global server DB for AdminModel/AdminInviteModel/
// AdminSessionModel, all of which read via database.GetServerStore().
func newAdminTestDB(t *testing.T) {
	t.Helper()
	// admins live in users.db and admin_sessions in server.db (AI.md requirements)
	setModelGlobalDualDB(t, newModelServerDB(t), newModelUsersDB(t))
}

func TestAdminModelDetectsDuplicateExternalIdentity(t *testing.T) {
	newAdminTestDB(t)
	db := database.GetUsersStore()
	if _, err := db.DB().Exec(`DROP INDEX idx_admins_external_identity`); err != nil {
		t.Fatalf("drop uniqueness index for duplicate fixture: %v", err)
	}
	for _, admin := range []struct{ username, email string }{
		{"first-linked", "first@example.test"},
		{"second-linked", "second@example.test"},
	} {
		if _, err := database.ExecContext(context.Background(), db, database.TimeoutWrite,
			`INSERT INTO admins (username,email,password,source,external_id) VALUES (?,?,?,'oidc:example','duplicate-subject')`, admin.username, admin.email, "hash"); err != nil {
			t.Fatalf("insert admin %s: %v", admin.username, err)
		}
	}
	duplicate, err := (&AdminModel{Store: db}).HasDuplicateExternalIdentity("oidc:example", "duplicate-subject")
	if err != nil || !duplicate {
		t.Fatalf("HasDuplicateExternalIdentity() = (%t, %v), want (true, nil)", duplicate, err)
	}
	unique, err := (&AdminModel{Store: db}).HasDuplicateExternalIdentity("oidc:example", "missing-subject")
	if err != nil || unique {
		t.Fatalf("HasDuplicateExternalIdentity() for missing subject = (%t, %v), want (false, nil)", unique, err)
	}
}

func TestValidExternalIdentityIDUses255UnicodeCharacters(t *testing.T) {
	for _, test := range []struct {
		name string
		id   string
		want bool
	}{
		{name: "empty", id: "", want: false},
		{name: "255 characters", id: strings.Repeat("é", 255), want: true},
		{name: "256 characters", id: strings.Repeat("é", 256), want: false},
		{name: "invalid UTF-8", id: string([]byte{0xff}), want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := ValidExternalIdentityID(test.id); got != test.want {
				t.Fatalf("ValidExternalIdentityID() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestAdminModelCreateAndGet(t *testing.T) {
	newAdminTestDB(t)
	m := &AdminModel{}

	admin, err := m.CreateAdminAccount("alice", "alice@example.com", testAdminPassword, true)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if admin.ID == 0 {
		t.Fatal("expected non-zero admin ID")
	}
	if admin.Username != "alice" || admin.Email != "alice@example.com" {
		t.Fatalf("unexpected admin fields: %+v", admin)
	}
	if !admin.IsSuperAdmin || !admin.IsActive {
		t.Fatalf("expected new admin to be super admin and active: %+v", admin)
	}

	t.Run("GetByID happy path", func(t *testing.T) {
		got, err := m.GetByID(admin.ID)
		if err != nil {
			t.Fatalf("GetByID: %v", err)
		}
		if got.Username != "alice" {
			t.Fatalf("unexpected username: %s", got.Username)
		}
	})

	t.Run("GetByID not found", func(t *testing.T) {
		if _, err := m.GetByID(999999); err == nil {
			t.Fatal("expected error for missing admin")
		}
	})

	t.Run("GetByEmail happy path", func(t *testing.T) {
		got, err := m.GetByEmail("alice@example.com")
		if err != nil {
			t.Fatalf("GetByEmail: %v", err)
		}
		if got.ID != admin.ID {
			t.Fatalf("expected id %d, got %d", admin.ID, got.ID)
		}
	})

	t.Run("GetByEmail not found", func(t *testing.T) {
		if _, err := m.GetByEmail("nobody@example.com"); err == nil {
			t.Fatal("expected error for missing admin email")
		}
	})

	t.Run("GetAll includes created admin", func(t *testing.T) {
		all, err := m.GetAll()
		if err != nil {
			t.Fatalf("GetAll: %v", err)
		}
		if len(all) != 1 {
			t.Fatalf("expected 1 admin, got %d", len(all))
		}
	})

	t.Run("GetCount", func(t *testing.T) {
		count, err := m.GetCount()
		if err != nil {
			t.Fatalf("GetCount: %v", err)
		}
		if count != 1 {
			t.Fatalf("expected count 1, got %d", count)
		}
	})

	t.Run("GetByAPIToken not found for random token", func(t *testing.T) {
		if _, err := m.GetByAPIToken("adm_doesnotexist"); err == nil {
			t.Fatal("expected error for unknown API token")
		}
	})

	t.Run("RegenerateAPIToken then GetByAPIToken succeeds", func(t *testing.T) {
		token, err := m.RegenerateAPIToken(admin.ID)
		if err != nil {
			t.Fatalf("RegenerateAPIToken: %v", err)
		}
		got, err := m.GetByAPIToken(token)
		if err != nil {
			t.Fatalf("GetByAPIToken: %v", err)
		}
		if got.ID != admin.ID {
			t.Fatalf("expected id %d, got %d", admin.ID, got.ID)
		}

		if err := m.RevokeAPIToken(admin.ID); err != nil {
			t.Fatalf("RevokeAPIToken: %v", err)
		}
		if _, err := m.GetByAPIToken(token); err == nil {
			t.Fatal("expected revoked token to no longer resolve")
		}
	})
}

// TestAdminModelUpdate covers both the simple and full-flags Update variants.
func TestAdminModelUpdate(t *testing.T) {
	newAdminTestDB(t)
	m := &AdminModel{}
	admin, err := m.CreateAdminAccount("bob", "bob@example.com", testAdminPassword, false)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	t.Run("simple update", func(t *testing.T) {
		if err := m.UpdateAdminAccount(admin.ID, "bobby", "bobby@example.com"); err != nil {
			t.Fatalf("Update: %v", err)
		}
		got, err := m.GetByID(admin.ID)
		if err != nil {
			t.Fatalf("GetByID: %v", err)
		}
		if got.Username != "bobby" || got.Email != "bobby@example.com" {
			t.Fatalf("unexpected fields after update: %+v", got)
		}
	})

	t.Run("full update with flags", func(t *testing.T) {
		if err := m.UpdateAdminAccount(admin.ID, "bobby2", "bobby2@example.com", true, false); err != nil {
			t.Fatalf("Update: %v", err)
		}
		got, err := m.GetByID(admin.ID)
		if err != nil {
			t.Fatalf("GetByID: %v", err)
		}
		if !got.IsSuperAdmin || got.IsActive {
			t.Fatalf("expected super admin=true, active=false, got: %+v", got)
		}
	})

	t.Run("UpdatePassword allows login with new password", func(t *testing.T) {
		if err := m.UpdatePassword(admin.ID, "new-test-password-456"); err != nil {
			t.Fatalf("UpdatePassword: %v", err)
		}
		got, err := m.GetByID(admin.ID)
		if err != nil {
			t.Fatalf("GetByID: %v", err)
		}
		ok, err := VerifyPassword("new-test-password-456", got.PasswordHash)
		if err != nil {
			t.Fatalf("VerifyPassword: %v", err)
		}
		if !ok {
			t.Fatal("expected new password to verify")
		}
	})

	t.Run("UpdateLastLogin sets timestamp", func(t *testing.T) {
		if err := m.UpdateLastLogin(admin.ID); err != nil {
			t.Fatalf("UpdateLastLogin: %v", err)
		}
		got, err := m.GetByID(admin.ID)
		if err != nil {
			t.Fatalf("GetByID: %v", err)
		}
		if got.LastLoginAt == nil {
			t.Fatal("expected LastLoginAt to be set")
		}
	})
}

// TestAdminModelVerifyCredentials covers the login path by username and by
// email, plus wrong-password, unknown-user, and disabled-account error paths.
func TestAdminModelVerifyCredentials(t *testing.T) {
	newAdminTestDB(t)
	m := &AdminModel{}
	admin, err := m.CreateAdminAccount("carol", "carol@example.com", testAdminPassword, false)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	t.Run("valid credentials by email", func(t *testing.T) {
		got, err := m.VerifyCredentials("carol@example.com", testAdminPassword)
		if err != nil {
			t.Fatalf("VerifyCredentials: %v", err)
		}
		if got.ID != admin.ID {
			t.Fatalf("expected id %d, got %d", admin.ID, got.ID)
		}
	})

	t.Run("valid credentials by username", func(t *testing.T) {
		got, err := m.VerifyCredentials("carol", testAdminPassword)
		if err != nil {
			t.Fatalf("VerifyCredentials: %v", err)
		}
		if got.ID != admin.ID {
			t.Fatalf("expected id %d, got %d", admin.ID, got.ID)
		}
	})

	t.Run("wrong password", func(t *testing.T) {
		if _, err := m.VerifyCredentials("carol", "wrong-password"); err == nil {
			t.Fatal("expected error for wrong password")
		}
	})

	t.Run("unknown user", func(t *testing.T) {
		if _, err := m.VerifyCredentials("nobody", testAdminPassword); err == nil {
			t.Fatal("expected error for unknown user")
		}
	})

	t.Run("disabled account", func(t *testing.T) {
		if err := m.UpdateAdminAccount(admin.ID, "carol", "carol@example.com", false, false); err != nil {
			t.Fatalf("Update: %v", err)
		}
		if _, err := m.VerifyCredentials("carol", testAdminPassword); err == nil {
			t.Fatal("expected error for disabled account")
		}
	})
}

// TestAdminModelDelete covers deleting a non-last super admin, deleting a
// regular admin, and the "cannot delete last super admin" error path.
func TestAdminModelDelete(t *testing.T) {
	newAdminTestDB(t)
	m := &AdminModel{}

	t.Run("cannot delete last super admin", func(t *testing.T) {
		admin, err := m.CreateAdminAccount("sole-super", "sole-super@example.com", testAdminPassword, true)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := m.DeleteAdminAccount(admin.ID); err == nil {
			t.Fatal("expected error deleting the last super admin")
		}
	})

	t.Run("can delete super admin when another exists", func(t *testing.T) {
		a1, err := m.CreateAdminAccount("super-1", "super-1@example.com", testAdminPassword, true)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		_, err = m.CreateAdminAccount("super-2", "super-2@example.com", testAdminPassword, true)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := m.DeleteAdminAccount(a1.ID); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if _, err := m.GetByID(a1.ID); err == nil {
			t.Fatal("expected deleted admin to be gone")
		}
	})

	t.Run("can delete regular admin", func(t *testing.T) {
		a, err := m.CreateAdminAccount("regular", "regular@example.com", testAdminPassword, false)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := m.DeleteAdminAccount(a.ID); err != nil {
			t.Fatalf("Delete: %v", err)
		}
	})

	t.Run("delete unknown id errors", func(t *testing.T) {
		if err := m.DeleteAdminAccount(999999); err == nil {
			t.Fatal("expected error deleting unknown admin id")
		}
	})
}

// TestAdminInviteModel covers the create/get/mark-used/expire lifecycle.
// TestAdminSessionModel covers session create/get/delete/expire lifecycle,
// including the store-raw-id-as-primary-key behavior documented in GetSession.
func TestAdminSessionModel(t *testing.T) {
	newAdminTestDB(t)
	adminModel := &AdminModel{}
	admin, err := adminModel.CreateAdminAccount("sessuser", "sessuser@example.com", testAdminPassword, true)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	sm := &AdminSessionModel{}

	t.Run("create and get session", func(t *testing.T) {
		sess, err := sm.CreateSession(admin.ID, "127.0.0.1", "test-agent", time.Hour)
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		if !strings.HasPrefix(sess.SessionID, "adm:") {
			t.Fatalf("session token = %q, want adm: prefix", sess.SessionID)
		}
		if _, err := uuid.Parse(sess.ID); err != nil {
			t.Fatalf("row id = %q, want a UUID: %v", sess.ID, err)
		}
		var storedHash string
		if err := database.GetServerStore().QueryRowContext(context.Background(), `SELECT token_hash FROM admin_sessions WHERE id = ?`, sess.ID).Scan(&storedHash); err != nil {
			t.Fatalf("read stored token hash: %v", err)
		}
		if storedHash != HashAdminSessionToken(sess.SessionID) {
			t.Fatal("stored token_hash does not match the SHA-256 digest")
		}
		if storedHash == sess.SessionID {
			t.Fatal("stored token_hash contains the raw token")
		}

		got, err := sm.GetSession(sess.SessionID)
		if err != nil {
			t.Fatalf("GetSession: %v", err)
		}
		if got.AdminID != admin.ID {
			t.Fatalf("expected admin id %d, got %d", admin.ID, got.AdminID)
		}
		if got.LastUsedAt.IsZero() {
			t.Fatal("expected LastUsedAt to be approximated from CreatedAt")
		}
	})

	t.Run("get unknown session errors", func(t *testing.T) {
		if _, err := sm.GetSession("does-not-exist"); err == nil {
			t.Fatal("expected error for unknown session id")
		}
	})

	t.Run("UpdateSessionLastUsed is a no-op that never errors", func(t *testing.T) {
		if err := sm.UpdateSessionLastUsed("anything"); err != nil {
			t.Fatalf("expected no-op nil error, got %v", err)
		}
	})

	t.Run("delete session removes it", func(t *testing.T) {
		sess, err := sm.CreateSession(admin.ID, "127.0.0.1", "test-agent", time.Hour)
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		if err := sm.DeleteSession(sess.SessionID); err != nil {
			t.Fatalf("DeleteSession: %v", err)
		}
		if _, err := sm.GetSession(sess.SessionID); err == nil {
			t.Fatal("expected session to be gone after delete")
		}
	})

	t.Run("password change retains only current browser session", func(t *testing.T) {
		current, err := sm.CreateSession(admin.ID, "127.0.0.1", "current-agent", time.Hour)
		if err != nil {
			t.Fatalf("CreateSession current: %v", err)
		}
		if _, err := sm.CreateSession(admin.ID, "127.0.0.2", "other-agent", time.Hour); err != nil {
			t.Fatalf("CreateSession other: %v", err)
		}
		if err := sm.DeleteOtherSessionsForAdmin(admin.ID, HashAdminSessionToken(current.SessionID)); err != nil {
			t.Fatalf("DeleteOtherSessionsForAdmin: %v", err)
		}
		active, err := sm.GetActiveSessions(admin.ID)
		if err != nil {
			t.Fatalf("GetActiveSessions: %v", err)
		}
		if len(active) != 1 || active[0].ID != current.ID {
			t.Fatalf("active sessions = %#v, want only %q", active, current.ID)
		}
	})

	t.Run("token password change revokes every session", func(t *testing.T) {
		if _, err := sm.CreateSession(admin.ID, "127.0.0.1", "first-agent", time.Hour); err != nil {
			t.Fatalf("CreateSession first: %v", err)
		}
		if _, err := sm.CreateSession(admin.ID, "127.0.0.2", "second-agent", time.Hour); err != nil {
			t.Fatalf("CreateSession second: %v", err)
		}
		if err := sm.DeleteOtherSessionsForAdmin(admin.ID, ""); err != nil {
			t.Fatalf("DeleteOtherSessionsForAdmin: %v", err)
		}
		active, err := sm.GetActiveSessions(admin.ID)
		if err != nil {
			t.Fatalf("GetActiveSessions: %v", err)
		}
		if len(active) != 0 {
			t.Fatalf("active sessions = %#v, want none", active)
		}
	})

	t.Run("active sessions excludes expired", func(t *testing.T) {
		_, err := sm.CreateSession(admin.ID, "127.0.0.1", "test-agent", time.Hour)
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		expiredSess, err := sm.CreateSession(admin.ID, "127.0.0.1", "test-agent", time.Nanosecond)
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		time.Sleep(2 * time.Millisecond)

		active, err := sm.GetActiveSessions(admin.ID)
		if err != nil {
			t.Fatalf("GetActiveSessions: %v", err)
		}
		for _, s := range active {
			if s.ID == expiredSess.ID {
				t.Fatal("expired session should not be active")
			}
		}
	})

	t.Run("active session listing exposes UUIDs but no session credentials", func(t *testing.T) {
		created, err := sm.CreateSession(admin.ID, "127.0.0.1", "test-agent", time.Hour)
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		active, err := sm.GetActiveSessions(admin.ID)
		if err != nil {
			t.Fatalf("GetActiveSessions: %v", err)
		}
		encoded, err := json.Marshal(active)
		if err != nil {
			t.Fatalf("marshal active sessions: %v", err)
		}
		if strings.Contains(string(encoded), created.SessionID) || strings.Contains(string(encoded), HashAdminSessionToken(created.SessionID)) {
			t.Fatal("active-session response exposed a session credential")
		}
		if !strings.Contains(string(encoded), created.ID) {
			t.Fatal("active-session response omitted the UUID row ID")
		}
	})

	t.Run("delete all sessions for admin", func(t *testing.T) {
		if err := sm.DeleteAllSessionsForAdmin(admin.ID); err != nil {
			t.Fatalf("DeleteAllSessionsForAdmin: %v", err)
		}
		active, err := sm.GetActiveSessions(admin.ID)
		if err != nil {
			t.Fatalf("GetActiveSessions: %v", err)
		}
		if len(active) != 0 {
			t.Fatalf("expected 0 active sessions, got %d", len(active))
		}
	})

	t.Run("delete expired sessions", func(t *testing.T) {
		if err := sm.DeleteExpiredSessions(); err != nil {
			t.Fatalf("DeleteExpiredSessions: %v", err)
		}
	})
}
