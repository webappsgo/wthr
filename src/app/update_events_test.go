package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/updater"
)

type updateEventAudit struct {
	eventType string
	resource  string
	success   bool
	reason    string
}

type updateEventAuditRecorder struct {
	entries []updateEventAudit
}

func (r *updateEventAuditRecorder) Audit(_, eventType, resource, _, _, _, _ string, success bool, reason string) error {
	r.entries = append(r.entries, updateEventAudit{eventType: eventType, resource: resource, success: success, reason: reason})
	return nil
}

func TestRelayUpdateEventsNotifiesAdminsAndAcknowledgesInstall(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test executable: %v", err)
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		t.Fatalf("make test executable path absolute: %v", err)
	}
	eventsPath := executable + ".update-events.json"
	eventsFile, err := os.OpenFile(eventsPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatalf("create isolated update event file: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Remove(eventsPath); err != nil && !os.IsNotExist(err) {
			t.Errorf("remove isolated update event file: %v", err)
		}
	})
	events := []updater.Event{{
		Type:             "update.installed",
		PreviousVersion:  "1.2.3",
		AttemptedVersion: "1.2.4",
	}}
	if err := json.NewEncoder(eventsFile).Encode(events); err != nil {
		_ = eventsFile.Close()
		t.Fatalf("write update event file: %v", err)
	}
	if err := eventsFile.Close(); err != nil {
		t.Fatalf("close update event file: %v", err)
	}

	usersStore, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatalf("open test users database: %v", err)
	}
	t.Cleanup(func() {
		if err := usersStore.Close(); err != nil {
			t.Errorf("close test users database: %v", err)
		}
	})
	if _, err := usersStore.DB().Exec(database.UsersSchema); err != nil {
		t.Fatalf("initialize test users schema: %v", err)
	}
	dataDir := t.TempDir()
	admin, err := (&model.AdminModel{Store: usersStore}).CreateAdminAccount("update-event-admin", "update-event@example.com", "fixture-password-for-update-test", true)
	if err != nil {
		t.Fatalf("create test admin: %v", err)
	}
	notifications := service.NewNotificationService(usersStore, usersStore, service.NewWebSocketHub())
	logger := &updateEventAuditRecorder{}
	if err := relayUpdateEvents(dataDir, logger, nil, usersStore, notifications); err != nil {
		t.Fatalf("relay update event: %v", err)
	}

	var notificationCount int
	if err := usersStore.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM admin_notifications WHERE admin_id = ?", admin.ID).Scan(&notificationCount); err != nil {
		t.Fatalf("count admin notifications: %v", err)
	}
	if notificationCount != 1 {
		t.Fatalf("admin notification count = %d, want 1", notificationCount)
	}
	if len(logger.entries) != 1 || logger.entries[0] != (updateEventAudit{eventType: "update.installed", resource: "update", success: true}) {
		t.Fatalf("audit entries = %#v, want one successful update.installed event", logger.entries)
	}
	pending, err := updater.PendingEvents(dataDir)
	if err != nil {
		t.Fatalf("read acknowledged update events: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending update events after relay = %v, want none", pending)
	}
}
