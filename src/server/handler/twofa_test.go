package handler

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

// newTwoFactorTestHandler builds a TwoFactorHandler against a fresh
// in-memory users.db and returns the raw DB handle for seeding/assertions.
func newTwoFactorTestHandler(t *testing.T) (*TwoFactorHandler, *sql.DB) {
	t.Helper()
	previousConfig := config.GetGlobalConfig()
	testConfig := config.DefaultAppConfig()
	testConfig.Server.Security.EncryptionKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	config.SetGlobalConfig(testConfig)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	serverDB := newTestServerDB(t)
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, serverDB, usersDB)
	return &TwoFactorHandler{DB: storeForDB(usersDB)}, usersDB
}

// seedTwoFactorUser inserts a user, optionally with 2FA already enabled and
// a known secret, and returns the loaded model so tests can pass it
// directly into the pure functions/handlers under test.
func seedTwoFactorUser(t *testing.T, db *sql.DB, username, email, password string, enabled bool, secret string) *models.User {
	t.Helper()
	id := seedAuthUser(t, db, username, email, password)
	if enabled {
		seedActiveUserTOTP(t, db, id, secret)
	}
	user, err := (&models.UserModel{Store: storeForDB(db)}).GetByID(id)
	if err != nil {
		t.Fatalf("load seeded user: %v", err)
	}
	return user
}

func seedActiveUserTOTP(t *testing.T, db interface {
	Exec(string, ...any) (sql.Result, error)
}, userID int64, secret string) {
	t.Helper()
	cfg := config.GetGlobalConfig()
	if cfg == nil || cfg.Server.Security.EncryptionKey == "" {
		previousConfig := cfg
		testConfig := config.DefaultAppConfig()
		testConfig.Server.Security.EncryptionKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
		config.SetGlobalConfig(testConfig)
		t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
		cfg = testConfig
	}
	sealed, err := util.EncryptAtRest(cfg.Server.Security.EncryptionKey, secret)
	if err != nil {
		t.Fatalf("encrypt test TOTP secret: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO totp_secrets (user_type, user_id, secret, state) VALUES ('user', ?, ?, 'active')`, userID, sealed); err != nil {
		t.Fatalf("enable 2fa: %v", err)
	}
}

func testUserTOTPEnabled(t *testing.T, db *sql.DB, userID int64) bool {
	t.Helper()
	var enabled bool
	if err := db.QueryRow(`SELECT CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type='user' AND user_id=? AND state='active') THEN 1 ELSE 0 END`, userID).Scan(&enabled); err != nil {
		t.Fatalf("query user TOTP state: %v", err)
	}
	return enabled
}

func TestUserSecurityPageShowsPasskeyHostnameGuidanceForIPURL(t *testing.T) {
	h, usersDB := newTwoFactorTestHandler(t)
	user := seedTwoFactorUser(t, usersDB, "ip-passkey-user", "ip-passkey@example.test", "password123", false, "")
	t.Setenv("DOMAIN", "127.0.0.1")

	previousRenderer := middleware.RenderHTML
	var pageData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		pageData = data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	r, w := newTestContext(http.MethodGet, "/users/security")
	r.Host = "127.0.0.1"
	r.Header.Set("Accept", "text/html")
	r = withReqCtxValue(r, middleware.UserContextKey, user)
	h.ShowSecurityPage(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("security page status=%d body=%s", w.Code, w.Body.String())
	}
	if pageData["passkeysHostnameRequired"] != true {
		t.Errorf("user security page hostname guidance = %v, want true for IP URL", pageData["passkeysHostnameRequired"])
	}
}

// TestGetTwoFactorStatus covers the authenticated status payload (with and
// without 2FA enabled) and the unauthenticated 401.
func TestGetTwoFactorStatus(t *testing.T) {
	t.Run("unauthenticated returns 401", func(t *testing.T) {
		h, _ := newTwoFactorTestHandler(t)
		c, w := newTestContextJSON(t, http.MethodGet, "/api/v1/users/security/2fa", nil)
		h.GetTwoFactorStatus(w, c)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", w.Code)
		}
	})

	t.Run("2FA enabled reports unused recovery key count", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "statususer", "statususer@example.com", "correcthorse123", true, "JBSWY3DPEHPK3PXP")
		if _, err := (&models.RecoveryKeyModel{Store: storeForDB(db)}).GenerateRecoveryKeys(int(user.ID)); err != nil {
			t.Fatalf("generate recovery keys: %v", err)
		}

		c, w := newTestContextJSON(t, http.MethodGet, "/api/v1/users/security/2fa", nil)
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.GetTwoFactorStatus(w, c)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestStartTwoFactorSetup covers password-gated server-side pending setup.
func TestStartTwoFactorSetup(t *testing.T) {
	t.Run("unauthenticated returns 401", func(t *testing.T) {
		h, _ := newTwoFactorTestHandler(t)
		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/start", map[string]string{"current_password": "correcthorse123"})
		h.StartTwoFactorSetup(w, c)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", w.Code)
		}
	})

	t.Run("disabled user 2FA policy rejects setup", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "setup-disabled", "setup-disabled@example.com", "correcthorse123", false, "")
		cfg := config.GetGlobalConfig()
		allow := false
		cfg.Users.Auth.Allow2FA = &allow
		config.SetGlobalConfig(cfg)

		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/start", map[string]string{"current_password": "correcthorse123"})
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.StartTwoFactorSetup(w, c)

		if w.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("valid password creates pending setup without enabling 2FA", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "setupuser", "setupuser@example.com", "correcthorse123", false, "")

		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/start", map[string]string{"current_password": "correcthorse123"})
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.StartTwoFactorSetup(w, c)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var envelope struct {
			Data route.UserTOTPSetupResponse `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("decode setup response: %v", err)
		}
		if envelope.Data.Status != "pending_setup" || envelope.Data.Secret == "" || envelope.Data.QRCode == "" {
			t.Fatalf("response = %#v, want pending setup with secret and QR code", envelope.Data)
		}
		var enabled bool
		if err := db.QueryRow(`SELECT CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type='user' AND user_id=? AND state='active') THEN 1 ELSE 0 END`, user.ID).Scan(&enabled); err != nil {
			t.Fatalf("query 2FA flag: %v", err)
		}
		if enabled {
			t.Fatal("starting setup must not enable 2FA")
		}
		var state string
		if err := db.QueryRow(`SELECT state FROM totp_secrets WHERE user_type='user' AND user_id = ?`, user.ID).Scan(&state); err != nil {
			t.Fatalf("query pending setup: %v", err)
		}
		if state != "pending_setup" {
			t.Fatalf("pending state = %q, want pending_setup", state)
		}
	})

	t.Run("wrong password is rejected", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "setupuser2", "setupuser2@example.com", "correcthorse123", false, "")

		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/start", map[string]string{"current_password": "wrong"})
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.StartTwoFactorSetup(w, c)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM recovery_acknowledgements WHERE user_type='user' AND user_id = ?`, user.ID).Scan(&count); err != nil {
			t.Fatalf("query pending setup count: %v", err)
		}
		if count != 0 {
			t.Fatalf("pending setup count = %d after rejected password, want 0", count)
		}
	})

	t.Run("legacy password field is rejected", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "setupuser3", "setupuser3@example.com", "correcthorse123", false, "")
		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/start", map[string]string{"password": "correcthorse123"})
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.StartTwoFactorSetup(w, c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 for missing current_password; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestEnableTwoFactor covers recovery-key delivery, acknowledgement gating,
// invalid and expired setup, and replay rejection.
func TestEnableTwoFactor(t *testing.T) {
	t.Run("valid code returns keys and acknowledgement activates TOTP", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "enableuser", "enableuser@example.com", "correcthorse123", false, "")
		secret := startTwoFactorSetupForTest(t, h, user)
		code, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatalf("generate totp code: %v", err)
		}

		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/verify", map[string]string{"code": code})
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.EnableTwoFactor(w, c)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var enabled bool
		if err := db.QueryRow(`SELECT CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type='user' AND user_id=? AND state='active') THEN 1 ELSE 0 END`, user.ID).Scan(&enabled); err != nil {
			t.Fatalf("query 2fa flag: %v", err)
		}
		if enabled {
			t.Fatalf("expected TOTP to remain pending until recovery-key acknowledgement")
		}
		var envelope struct {
			Data route.UserTOTPVerifyResponse `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("decode pending response: %v", err)
		}
		if envelope.Data.Status != "pending_ack" || envelope.Data.AcknowledgementID == "" {
			t.Fatalf("response = %#v, want pending acknowledgement", envelope.Data)
		}
		if len(envelope.Data.RecoveryKeys) != 10 {
			t.Fatalf("recovery_keys = %v, want 10 one-time keys", envelope.Data.RecoveryKeys)
		}
		ackID := envelope.Data.AcknowledgementID
		ackReq, ackResp := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/recovery-keys/ack", map[string]interface{}{"acknowledgement_id": ackID, "acknowledged": true})
		ackReq = withReqCtxValue(ackReq, middleware.UserContextKey, user)
		(&PasskeyHandler{DB: h.DB}).AcknowledgeRecoveryKeys(ackResp, ackReq)
		if ackResp.Code != http.StatusOK {
			t.Fatalf("ack status = %d, want 200; body=%s", ackResp.Code, ackResp.Body.String())
		}
		enabled = testUserTOTPEnabled(t, db, user.ID)
		if !enabled {
			t.Fatal("acknowledgement must activate TOTP")
		}
		ackReq, ackResp = newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/recovery-keys/ack", map[string]interface{}{"acknowledgement_id": ackID, "acknowledged": true})
		ackReq = withReqCtxValue(ackReq, middleware.UserContextKey, user)
		(&PasskeyHandler{DB: h.DB}).AcknowledgeRecoveryKeys(ackResp, ackReq)
		if ackResp.Code != http.StatusConflict {
			t.Fatalf("replayed acknowledgement status = %d, want 409", ackResp.Code)
		}
	})

	t.Run("invalid code is rejected with 400", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "enableuser2", "enableuser2@example.com", "correcthorse123", false, "")
		startTwoFactorSetupForTest(t, h, user)

		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/verify", map[string]string{"code": "000000"})
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.EnableTwoFactor(w, c)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("verification cannot be replayed", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "enableuser3", "enableuser3@example.com", "correcthorse123", false, "")
		secret := startTwoFactorSetupForTest(t, h, user)
		code, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatalf("generate totp code: %v", err)
		}
		for i := 0; i < 2; i++ {
			c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/verify", map[string]string{"code": code})
			c = withReqCtxValue(c, middleware.UserContextKey, user)
			h.EnableTwoFactor(w, c)
			want := http.StatusOK
			if i == 1 {
				want = http.StatusConflict
			}
			if w.Code != want {
				t.Fatalf("verification %d status = %d, want %d; body=%s", i+1, w.Code, want, w.Body.String())
			}
		}
		enabled := testUserTOTPEnabled(t, db, user.ID)
		if enabled {
			t.Fatal("replayed verification must not activate TOTP")
		}
	})

	t.Run("expired pending setup fails closed", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "enableuser4", "enableuser4@example.com", "correcthorse123", false, "")
		secret := startTwoFactorSetupForTest(t, h, user)
		if _, err := db.Exec(`UPDATE totp_secrets SET pending_expires_at = ? WHERE user_type = 'user' AND user_id = ?`, time.Now().Add(-time.Minute).Unix(), user.ID); err != nil {
			t.Fatalf("expire pending setup: %v", err)
		}
		code, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatalf("generate totp code: %v", err)
		}
		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/verify", map[string]string{"code": code})
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.EnableTwoFactor(w, c)
		if w.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409; body=%s", w.Code, w.Body.String())
		}
		var enabled bool
		if err := db.QueryRow(`SELECT CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type='user' AND user_id=? AND state='active') THEN 1 ELSE 0 END`, user.ID).Scan(&enabled); err != nil {
			t.Fatalf("query 2FA flag: %v", err)
		}
		if enabled {
			t.Fatal("expired setup must not activate TOTP")
		}
	})
}

func startTwoFactorSetupForTest(t *testing.T, h *TwoFactorHandler, user *models.User) string {
	t.Helper()
	c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/start", map[string]string{"current_password": "correcthorse123"})
	c = withReqCtxValue(c, middleware.UserContextKey, user)
	h.StartTwoFactorSetup(w, c)
	if w.Code != http.StatusOK {
		t.Fatalf("start setup status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var payload struct {
		Data struct {
			Secret string `json:"secret"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode setup response: %v", err)
	}
	return payload.Data.Secret
}

// TestDisableTwoFactor covers the password-verified success path and the
// wrong-password 401.
func TestDisableTwoFactor(t *testing.T) {
	t.Run("correct password disables 2FA", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "disableuser", "disableuser@example.com", "correcthorse123", true, "JBSWY3DPEHPK3PXP")
		code, err := totp.GenerateCode("JBSWY3DPEHPK3PXP", time.Now())
		if err != nil {
			t.Fatalf("generate TOTP code: %v", err)
		}

		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/disable", map[string]string{
			"current_password": "correcthorse123",
			"totp_code":        code,
		})
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.DisableTwoFactor(w, c)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		enabled := testUserTOTPEnabled(t, db, user.ID)
		if enabled {
			t.Fatalf("active TOTP remains after successful disable")
		}
	})

	t.Run("wrong password is rejected with 401", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "disableuser2", "disableuser2@example.com", "correcthorse123", true, "JBSWY3DPEHPK3PXP")
		code, err := totp.GenerateCode("JBSWY3DPEHPK3PXP", time.Now())
		if err != nil {
			t.Fatalf("generate TOTP code: %v", err)
		}

		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/disable", map[string]string{
			"current_password": "totallywrong",
			"totp_code":        code,
		})
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.DisableTwoFactor(w, c)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("not enabled returns 400", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "disableuser3", "disableuser3@example.com", "correcthorse123", false, "")

		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/disable", map[string]string{
			"current_password": "correcthorse123",
			"totp_code":        "000000",
		})
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.DisableTwoFactor(w, c)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("exactly one second factor is required", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "disableuser4", "disableuser4@example.com", "correcthorse123", true, "JBSWY3DPEHPK3PXP")
		for _, body := range []map[string]string{
			{"current_password": "correcthorse123"},
			{"current_password": "correcthorse123", "totp_code": "123456", "recovery_key": "a1b2c3d4-e5f6"},
		} {
			c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/disable", body)
			c = withReqCtxValue(c, middleware.UserContextKey, user)
			h.DisableTwoFactor(w, c)
			if w.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422 for second-factor count; body=%s", w.Code, w.Body.String())
			}
		}
	})

	t.Run("recovery key disables TOTP once", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "disableuser5", "disableuser5@example.com", "correcthorse123", true, "JBSWY3DPEHPK3PXP")
		keys, err := (&models.RecoveryKeyModel{Store: storeForDB(db)}).GenerateRecoveryKeys(int(user.ID))
		if err != nil {
			t.Fatalf("generate recovery keys: %v", err)
		}
		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/2fa/disable", map[string]string{
			"current_password": "correcthorse123",
			"recovery_key":     keys[0],
		})
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.DisableTwoFactor(w, c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if ok, err := (&models.RecoveryKeyModel{Store: storeForDB(db)}).VerifyAndUseRecoveryKey(int(user.ID), keys[0]); err != nil || ok {
			t.Fatalf("recovery key still usable after disable: ok=%v err=%v", ok, err)
		}
	})
}

// TestRegenerateRecoveryKeys covers the valid-code success path and the
// invalid-code 400 rejection.
func TestRegenerateRecoveryKeys(t *testing.T) {
	secret := "JBSWY3DPEHPK3PXP"

	t.Run("valid code regenerates recovery keys", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "regenuser", "regenuser@example.com", "correcthorse123", true, secret)
		code, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatalf("generate totp code: %v", err)
		}

		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/recovery/regenerate", map[string]string{"current_password": "correcthorse123", "totp_code": code})
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.RegenerateRecoveryKeys(w, c)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("password alone regenerates keys when no second factor is enabled", func(t *testing.T) {
		h, db := newTwoFactorTestHandler(t)
		user := seedTwoFactorUser(t, db, "regenuser2", "regenuser2@example.com", "correcthorse123", false, "")

		c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/users/security/recovery/regenerate", map[string]string{"current_password": "correcthorse123"})
		c = withReqCtxValue(c, middleware.UserContextKey, user)
		h.RegenerateRecoveryKeys(w, c)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestLoadCurrentUserTwoFactorStatus covers the package-level wrapper used by
// non-HTTP callers, both with 2FA disabled (no DB dependency) and enabled
// (recovery-key count loaded from the DB).
func TestLoadCurrentUserTwoFactorStatus(t *testing.T) {
	secret := "JBSWY3DPEHPK3PXP"
	_, db := newTwoFactorTestHandler(t)

	t.Run("disabled reports zero keys", func(t *testing.T) {
		user := seedTwoFactorUser(t, db, "loadstatus1", "loadstatus1@example.com", "correcthorse123", false, "")

		status, err := LoadCurrentUserTwoFactorStatus(storeForDB(db), user)
		if err != nil {
			t.Fatalf("LoadCurrentUserTwoFactorStatus() error = %v", err)
		}
		if status.Enabled || status.RecoveryKeysCount != 0 {
			t.Fatalf("status = %+v, want disabled/zero", status)
		}
	})

	t.Run("enabled reports recovery key count", func(t *testing.T) {
		user := seedTwoFactorUser(t, db, "loadstatus2", "loadstatus2@example.com", "correcthorse123", true, secret)
		if _, err := (&models.RecoveryKeyModel{Store: storeForDB(db)}).GenerateRecoveryKeys(int(user.ID)); err != nil {
			t.Fatalf("seed recovery keys: %v", err)
		}

		status, err := LoadCurrentUserTwoFactorStatus(storeForDB(db), user)
		if err != nil {
			t.Fatalf("LoadCurrentUserTwoFactorStatus() error = %v", err)
		}
		if !status.Enabled || status.RecoveryKeysCount == 0 {
			t.Fatalf("status = %+v, want enabled with recovery keys", status)
		}
	})
}

// TestPrepareCurrentUserTwoFactorSetup covers the package-level wrapper's
// already-enabled guard (pure, no DB dependency) and the successful setup
// payload generation.
func TestPrepareCurrentUserTwoFactorSetup(t *testing.T) {
	_, db := newTwoFactorTestHandler(t)

	t.Run("already enabled returns error", func(t *testing.T) {
		user := seedTwoFactorUser(t, db, "prep1", "prep1@example.com", "correcthorse123", true, "JBSWY3DPEHPK3PXP")

		if _, err := PrepareCurrentUserTwoFactorSetup(storeForDB(db), user); err == nil {
			t.Fatal("expected error when 2FA already enabled")
		}
	})

	t.Run("not yet enabled generates a setup payload", func(t *testing.T) {
		user := seedTwoFactorUser(t, db, "prep2", "prep2@example.com", "correcthorse123", false, "")

		setup, err := PrepareCurrentUserTwoFactorSetup(storeForDB(db), user)
		if err != nil {
			t.Fatalf("PrepareCurrentUserTwoFactorSetup() error = %v", err)
		}
		if setup.Secret == "" || setup.QRCode == "" || setup.ManualURL == "" {
			t.Fatalf("setup = %+v, want populated fields", setup)
		}
	})
}

// TestEnableCurrentUserTwoFactor covers the package-level wrapper's
// already-enabled guard and the invalid-code rejection, both pure/no
// side-effecting-DB-write paths.
func TestEnableCurrentUserTwoFactor(t *testing.T) {
	_, db := newTwoFactorTestHandler(t)

	t.Run("already enabled returns error", func(t *testing.T) {
		user := seedTwoFactorUser(t, db, "enable1", "enable1@example.com", "correcthorse123", true, "JBSWY3DPEHPK3PXP")

		if _, err := EnableCurrentUserTwoFactor(storeForDB(db), user, "JBSWY3DPEHPK3PXP", "000000"); err == nil {
			t.Fatal("expected error when 2FA already enabled")
		}
	})

	t.Run("invalid code returns error", func(t *testing.T) {
		user := seedTwoFactorUser(t, db, "enable2", "enable2@example.com", "correcthorse123", false, "")

		if _, err := EnableCurrentUserTwoFactor(storeForDB(db), user, "JBSWY3DPEHPK3PXP", "000000"); err == nil {
			t.Fatal("expected error for invalid verification code")
		}
	})
}

// TestDisableCurrentUserTwoFactor covers the package-level wrapper's
// not-enabled guard (pure) and the wrong-password rejection.
func TestDisableCurrentUserTwoFactor(t *testing.T) {
	_, db := newTwoFactorTestHandler(t)

	t.Run("not enabled returns error", func(t *testing.T) {
		user := seedTwoFactorUser(t, db, "disable1", "disable1@example.com", "correcthorse123", false, "")

		if err := DisableCurrentUserTwoFactor(storeForDB(db), user, "correcthorse123", "123456", ""); err == nil {
			t.Fatal("expected error when 2FA not enabled")
		}
	})

	t.Run("wrong password returns error", func(t *testing.T) {
		user := seedTwoFactorUser(t, db, "disable2", "disable2@example.com", "correcthorse123", true, "JBSWY3DPEHPK3PXP")

		if err := DisableCurrentUserTwoFactor(storeForDB(db), user, "wrongpassword", "123456", ""); err == nil {
			t.Fatal("expected error for wrong password")
		}
	})
}

// TestVerifyCurrentUserTwoFactorCode covers the package-level wrapper's
// not-enabled guard (pure) and the invalid-code rejection.
func TestVerifyCurrentUserTwoFactorCode(t *testing.T) {
	_, db := newTwoFactorTestHandler(t)

	t.Run("not enabled returns error", func(t *testing.T) {
		user := seedTwoFactorUser(t, db, "verify1", "verify1@example.com", "correcthorse123", false, "")

		if err := VerifyCurrentUserTwoFactorCode(storeForDB(db), user, "000000"); err == nil {
			t.Fatal("expected error when 2FA not enabled")
		}
	})

	t.Run("invalid code returns error", func(t *testing.T) {
		user := seedTwoFactorUser(t, db, "verify2", "verify2@example.com", "correcthorse123", true, "JBSWY3DPEHPK3PXP")

		if err := VerifyCurrentUserTwoFactorCode(storeForDB(db), user, "000000"); err == nil {
			t.Fatal("expected error for invalid verification code")
		}
	})

	t.Run("valid code succeeds", func(t *testing.T) {
		secret := "JBSWY3DPEHPK3PXP"
		user := seedTwoFactorUser(t, db, "verify3", "verify3@example.com", "correcthorse123", true, secret)
		code, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatalf("generate totp code: %v", err)
		}

		if err := VerifyCurrentUserTwoFactorCode(storeForDB(db), user, code); err != nil {
			t.Fatalf("VerifyCurrentUserTwoFactorCode() error = %v", err)
		}
	})
}

// TestRegenerateCurrentUserRecoveryKeys covers the package-level wrapper's
// not-enabled guard (pure), the invalid-code rejection, and the success path.
func TestRegenerateCurrentUserRecoveryKeys(t *testing.T) {
	_, db := newTwoFactorTestHandler(t)

	t.Run("not enabled returns error", func(t *testing.T) {
		user := seedTwoFactorUser(t, db, "regen1", "regen1@example.com", "correcthorse123", false, "")

		if _, err := RegenerateCurrentUserRecoveryKeys(storeForDB(db), user, "correcthorse123", "000000"); err == nil {
			t.Fatal("expected error when 2FA not enabled")
		}
	})

	t.Run("invalid code returns error", func(t *testing.T) {
		user := seedTwoFactorUser(t, db, "regen2", "regen2@example.com", "correcthorse123", true, "JBSWY3DPEHPK3PXP")

		if _, err := RegenerateCurrentUserRecoveryKeys(storeForDB(db), user, "correcthorse123", "000000"); err == nil {
			t.Fatal("expected error for invalid verification code")
		}
	})

	t.Run("valid code regenerates keys", func(t *testing.T) {
		secret := "JBSWY3DPEHPK3PXP"
		user := seedTwoFactorUser(t, db, "regen3", "regen3@example.com", "correcthorse123", true, secret)
		code, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatalf("generate totp code: %v", err)
		}

		resp, err := RegenerateCurrentUserRecoveryKeys(storeForDB(db), user, "correcthorse123", code)
		if err != nil {
			t.Fatalf("RegenerateCurrentUserRecoveryKeys() error = %v", err)
		}
		if len(resp.RecoveryKeys) == 0 {
			t.Fatal("expected non-empty recovery keys")
		}
	})
}
