package handler

import (
	"bytes"
	"errors"
	"log"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/server/model"
)

func TestAdminPasswordChangedEmailRequiresRequiredPreferenceAndWorkingSMTP(t *testing.T) {
	prefs := model.NormalizeNotificationEventPreferences(true, nil)
	if !shouldSendAdminPasswordChangedEmail(prefs, true) {
		t.Fatal("required password_changed email should send when SMTP is enabled")
	}
	if shouldSendAdminPasswordChangedEmail(prefs, false) {
		t.Fatal("password_changed email must not send when SMTP is disabled")
	}
	prefs.Email["password_changed"] = false
	if shouldSendAdminPasswordChangedEmail(prefs, true) {
		t.Fatal("password_changed email must respect a disabled event preference")
	}
}

func TestAdminPasswordChangedEmailDeliveryIsBestEffortAndDoesNotLogSecrets(t *testing.T) {
	var output bytes.Buffer
	previousWriter := log.Writer()
	previousFlags := log.Flags()
	log.SetOutput(&output)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(previousWriter)
		log.SetFlags(previousFlags)
	})

	called := false
	deliverAdminPasswordChangedEmail(false, func() error {
		called = true
		return nil
	})
	if called {
		t.Fatal("delivery callback called while SMTP was disabled")
	}

	const secret = "smtp-recipient-or-error-secret"
	deliverAdminPasswordChangedEmail(true, func() error {
		return errors.New(secret)
	})
	if strings.Contains(output.String(), secret) {
		t.Fatal("email delivery log exposed error details")
	}
	if !strings.Contains(output.String(), "administrator password change email delivery failed") {
		t.Fatal("expected generic delivery failure log")
	}
}

func TestRecordAdminPasswordChangePersistsRequiredNotification(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	admin, err := (&model.AdminModel{Store: storeForDB(usersDB)}).CreateAdminAccount(
		"password-change-admin", "password-change@example.test", "Fixture-Only-Password-123!", true,
	)
	if err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	if err := RecordAdminPasswordChange(httptest.NewRequest("POST", "/", nil), admin.ID); err != nil {
		t.Fatalf("RecordAdminPasswordChange: %v", err)
	}
	var count int
	if err := usersDB.QueryRow(`SELECT COUNT(*) FROM admin_notifications WHERE admin_id = ?`, admin.ID).Scan(&count); err != nil {
		t.Fatalf("count admin notifications: %v", err)
	}
	if count != 1 {
		t.Fatalf("admin notification count = %d, want 1", count)
	}
}
