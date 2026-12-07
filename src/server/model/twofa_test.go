package model

import (
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/pquerna/otp/totp"
	"github.com/webappsgo/wthr/src/database"
)

func TestPendingUserTOTPRequiresRecoveryKeyAcknowledgement(t *testing.T) {
	db := newModelUsersDB(t)
	store := database.NewStore(db)
	userID := insertTestUser(t, db, "totp-pending", "totp-pending@example.com")
	secret := "JBSWY3DPEHPK3PXP"
	if err := BeginUserTOTPSetup(store, userID, secret); err != nil {
		t.Fatalf("BeginUserTOTPSetup() error = %v", err)
	}
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatalf("GenerateCode() error = %v", err)
	}
	keys, acknowledgementID, err := VerifyPendingUserTOTP(store, userID, code)
	if err != nil {
		t.Fatalf("VerifyPendingUserTOTP() error = %v", err)
	}
	if len(keys) != 10 || acknowledgementID == "" {
		t.Fatalf("verification returned %d keys and ack %q", len(keys), acknowledgementID)
	}
	var enabled bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM totp_secrets WHERE user_type = 'user' AND user_id = ? AND state = 'active')`, userID).Scan(&enabled); err != nil {
		t.Fatalf("query TOTP activation: %v", err)
	}
	if enabled {
		t.Fatal("TOTP activated before recovery-key acknowledgement")
	}
	if err := AcknowledgePendingUserMFA(store, userID, acknowledgementID); err != nil {
		t.Fatalf("AcknowledgePendingUserMFA() error = %v", err)
	}
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM totp_secrets WHERE user_type = 'user' AND user_id = ? AND state = 'active')`, userID).Scan(&enabled); err != nil {
		t.Fatalf("query TOTP activation after acknowledgement: %v", err)
	}
	if !enabled {
		t.Fatal("TOTP not activated after recovery-key acknowledgement")
	}
	if err := AcknowledgePendingUserMFA(store, userID, acknowledgementID); err == nil {
		t.Fatal("replayed acknowledgement was accepted")
	}
}

func TestUserTOTPAndPasskeyPendingEnrollmentsInvalidateEachOther(t *testing.T) {
	t.Run("starting passkey removes pending TOTP", func(t *testing.T) {
		db := newModelUsersDB(t)
		store := database.NewStore(db)
		userID := insertTestUser(t, db, "totp-cancelled", "totp-cancelled@example.com")
		if err := BeginUserTOTPSetup(store, userID, "JBSWY3DPEHPK3PXP"); err != nil {
			t.Fatalf("BeginUserTOTPSetup() error = %v", err)
		}
		passkeys := &UserPasskeyModel{Store: store}
		if _, _, _, err := passkeys.CreatePendingUserPasskey(userID, "Test key", &webauthn.Credential{ID: []byte("pending-key"), PublicKey: []byte{1}}); err != nil {
			t.Fatalf("CreatePendingUserPasskey() error = %v", err)
		}
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM totp_secrets WHERE user_type='user' AND user_id = ? AND state <> 'active'`, userID).Scan(&count); err != nil {
			t.Fatalf("count pending TOTP: %v", err)
		}
		if count != 0 {
			t.Fatalf("pending TOTP count = %d, want 0", count)
		}
	})

	t.Run("starting TOTP removes pending passkey", func(t *testing.T) {
		db := newModelUsersDB(t)
		store := database.NewStore(db)
		userID := insertTestUser(t, db, "passkey-cancelled", "passkey-cancelled@example.com")
		passkeys := &UserPasskeyModel{Store: store}
		if _, _, _, err := passkeys.CreatePendingUserPasskey(userID, "Test key", &webauthn.Credential{ID: []byte("pending-key"), PublicKey: []byte{1}}); err != nil {
			t.Fatalf("CreatePendingUserPasskey() error = %v", err)
		}
		if err := BeginUserTOTPSetup(store, userID, "JBSWY3DPEHPK3PXP"); err != nil {
			t.Fatalf("BeginUserTOTPSetup() error = %v", err)
		}
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM recovery_acknowledgements WHERE user_type = 'user' AND user_id = ? AND credential_kind = 'passkey'`, userID).Scan(&count); err != nil {
			t.Fatalf("count pending passkeys: %v", err)
		}
		if count != 0 {
			t.Fatalf("pending passkey count = %d, want 0", count)
		}
	})
}

func TestDisableUserTwoFactorWithRecoveryKeyIsAtomic(t *testing.T) {
	db := newModelUsersDB(t)
	store := database.NewStore(db)
	userID := insertTestUser(t, db, "recovery-disable", "recovery-disable@example.com")
	if _, err := db.Exec(`INSERT INTO totp_secrets (user_type, user_id, secret, state) VALUES ('user', ?, 'enc:v1:test-fixture', 'active')`, userID); err != nil {
		t.Fatalf("enable TOTP: %v", err)
	}
	keys, err := (&RecoveryKeyModel{Store: store}).GenerateRecoveryKeys(int(userID))
	if err != nil {
		t.Fatalf("GenerateRecoveryKeys() error = %v", err)
	}
	if err := DisableUserTwoFactorWithRecoveryKey(store, userID, "not-a-key"); err == nil {
		t.Fatal("invalid recovery key unexpectedly disabled TOTP")
	}
	var enabled bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM totp_secrets WHERE user_type = 'user' AND user_id = ? AND state = 'active')`, userID).Scan(&enabled); err != nil {
		t.Fatalf("query TOTP after invalid key: %v", err)
	}
	if !enabled {
		t.Fatal("invalid recovery key disabled TOTP")
	}
	if err := DisableUserTwoFactorWithRecoveryKey(store, userID, keys[0]); err != nil {
		t.Fatalf("DisableUserTwoFactorWithRecoveryKey() error = %v", err)
	}
	if err := DisableUserTwoFactorWithRecoveryKey(store, userID, keys[0]); err == nil {
		t.Fatal("replayed recovery key unexpectedly disabled TOTP")
	}
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM totp_secrets WHERE user_type = 'user' AND user_id = ? AND state = 'active')`, userID).Scan(&enabled); err != nil {
		t.Fatalf("query TOTP after valid key: %v", err)
	}
	if enabled {
		t.Fatal("valid recovery key did not disable TOTP")
	}
}

func TestDisableUserTOTPLeavesSharedRecoveryKeysForActivePasskeys(t *testing.T) {
	db := newModelUsersDB(t)
	store := database.NewStore(db)
	userID := insertTestUser(t, db, "shared-recovery", "shared-recovery@example.com")
	if _, err := db.Exec(`INSERT INTO totp_secrets (user_type,user_id,secret,state) VALUES ('user',?,'enc:v1:test-fixture','active')`, userID); err != nil {
		t.Fatalf("seed active TOTP: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO passkeys (id,user_type,user_id,credential_id,public_key,name,state) VALUES ('active-passkey','user',?,'credential','public','Key','active')`, userID); err != nil {
		t.Fatalf("seed active passkey: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO recovery_keys (user_type,user_id,set_id,key_hash,state) VALUES ('user',?,'shared-set','hash','active')`, userID); err != nil {
		t.Fatalf("seed shared recovery key: %v", err)
	}
	if err := DisableUserTwoFactor(store, userID); err != nil {
		t.Fatalf("DisableUserTwoFactor(): %v", err)
	}
	var totpCount, passkeyCount, recoveryCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM totp_secrets WHERE user_type='user' AND user_id=?`, userID).Scan(&totpCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM passkeys WHERE user_type='user' AND user_id=? AND state='active'`, userID).Scan(&passkeyCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM recovery_keys WHERE user_type='user' AND user_id=? AND state='active'`, userID).Scan(&recoveryCount); err != nil {
		t.Fatal(err)
	}
	if totpCount != 0 || passkeyCount != 1 || recoveryCount != 1 {
		t.Fatalf("after TOTP disable, TOTP/passkey/recovery counts = %d/%d/%d, want 0/1/1", totpCount, passkeyCount, recoveryCount)
	}
}
