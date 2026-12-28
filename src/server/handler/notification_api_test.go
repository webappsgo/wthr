package handler

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

// newNotificationAPIHandlers wires a real NotificationService against
// in-memory databases carrying the actual production schemas, since
// (unlike notifications.go/notification_preferences.go) notification_api.go
// goes through the service/model layer whose SQL matches ServerSchema and
// UsersSchema exactly.
func newNotificationAPIHandlers(t *testing.T) *NotificationAPIHandlers {
	t.Helper()
	usersDB := newTestUsersDB(t)
	serverDB := newTestServerDB(t)
	svc := service.NewNotificationService(storeForDB(usersDB), storeForDB(serverDB), service.NewWebSocketHub())
	return NewNotificationAPIHandlers(svc, nil)
}

func TestNotificationAPIHandlers_ClearUserNotifications(t *testing.T) {
	usersDB := newTestUsersDB(t)
	if _, err := usersDB.Exec(`INSERT INTO users (id, username, email, password_hash) VALUES
		(1, 'alice', 'alice@example.test', 'hash'),
		(2, 'bob', 'bob@example.test', 'hash')`); err != nil {
		t.Fatalf("seed users: %v", err)
	}
	serverDB := newTestServerDB(t)
	notificationSvc := service.NewNotificationService(storeForDB(usersDB), storeForDB(serverDB), service.NewWebSocketHub())
	for _, userID := range []int{1, 1, 2} {
		if _, err := notificationSvc.UserNotif.CreateUserNotification(userID, model.NotificationTypeInfo, model.NotificationDisplayCenter, "Title", "Message", nil); err != nil {
			t.Fatalf("create notification for user %d: %v", userID, err)
		}
	}
	h := NewNotificationAPIHandlers(notificationSvc, nil)
	r, w := newAPIRequest(t, http.MethodDelete, "/api/v1/users/notifications", nil)
	r = setUserIDContext(r, 1)
	h.ClearUserNotifications(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var userOne, userTwo int
	if err := usersDB.QueryRow(`SELECT COUNT(*) FROM user_notifications WHERE user_id = 1`).Scan(&userOne); err != nil {
		t.Fatal(err)
	}
	if err := usersDB.QueryRow(`SELECT COUNT(*) FROM user_notifications WHERE user_id = 2`).Scan(&userTwo); err != nil {
		t.Fatal(err)
	}
	if userOne != 0 || userTwo != 1 {
		t.Fatalf("remaining notifications: user 1=%d user 2=%d, want 0 and 1", userOne, userTwo)
	}
}

// newAPIRequest builds a request/recorder pair for direct handler
// invocation, encoding non-string bodies as JSON and passing string bodies
// through verbatim (used to exercise malformed-JSON test cases).
func newAPIRequest(t *testing.T, method, target string, body interface{}) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()

	var bodyReader io.Reader
	switch v := body.(type) {
	case nil:
		bodyReader = nil
	case string:
		if v != "" {
			bodyReader = strings.NewReader(v)
		}
	default:
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("failed to marshal body: %v", err)
		}
		bodyReader = bytes.NewReader(b)
	}

	req := httptest.NewRequest(method, target, bodyReader)
	req.Header.Set("User-Agent", "Mozilla/5.0 Chrome/120")
	req.Header.Set("Content-Type", "application/json")
	return req, httptest.NewRecorder()
}

// setUserIDContext / setAdminIDContext mirror exactly what notification_api.go
// reads (reqctx.GetValue(r.Context(), "user_id") / reqctx.GetValue(r.Context(),
// "admin_id")) so the success paths are reachable; see the
// context-key-mismatch subtest below for what real middleware actually sets.
func setUserIDContext(r *http.Request, id int) *http.Request {
	return r.WithContext(reqctx.SetValue(r.Context(), "user_id", id))
}

func setAdminIDContext(r *http.Request, id int) *http.Request {
	return r.WithContext(reqctx.SetValue(r.Context(), "admin_id", id))
}

// GetUserNotifications covers the success path (service call reaches the
// real user_notifications table with no rows) and the auth-required path.
func TestNotificationAPIHandlers_GetUserNotifications(t *testing.T) {
	h := newNotificationAPIHandlers(t)

	t.Run("success with no notifications yet", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodGet, "/api/v1/user/notifications", "")
		r = setUserIDContext(r, 1)

		h.GetUserNotifications(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `"count": 0`) {
			t.Errorf("body = %s, want count:0", w.Body.String())
		}
	})

	t.Run("missing user_id context returns 401", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodGet, "/api/v1/user/notifications", "")

		h.GetUserNotifications(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})
}

// This directly demonstrates BUG #7: real auth middleware (see
// src/server/middleware/auth.go) stores the authenticated user under
// middleware.UserContextKey ("user"), and never calls
// reqctx.SetValue(ctx, "user_id", ...) anywhere in production code. A genuinely
// authenticated request therefore still gets 401 from every user-facing
// notification API endpoint.
func TestNotificationAPIHandlers_GetUserNotifications_RealMiddlewareContextKeyMismatch(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	r, w := newAPIRequest(t, http.MethodGet, "/api/v1/user/notifications", "")

	// Mirrors what real auth middleware actually does: sets "user" to a
	// value, never "user_id" to an int.
	r = r.WithContext(reqctx.SetValue(r.Context(), "user", struct{ ID int }{ID: 1}))

	h.GetUserNotifications(w, r)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (BUG #7: handler reads \"user_id\" but middleware sets \"user\"); body=%s", w.Code, w.Body.String())
	}
}

func TestNotificationAPIHandlers_GetUserUnreadNotifications(t *testing.T) {
	h := newNotificationAPIHandlers(t)

	t.Run("success", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodGet, "/api/v1/user/notifications/unread", "")
		r = setUserIDContext(r, 1)

		h.GetUserUnreadNotifications(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("missing auth returns 401", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodGet, "/api/v1/user/notifications/unread", "")

		h.GetUserUnreadNotifications(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestNotificationAPIHandlers_GetUserUnreadCount(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	r, w := newAPIRequest(t, http.MethodGet, "/api/v1/user/notifications/count", "")
	r = setUserIDContext(r, 1)

	h.GetUserUnreadCount(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"count": 0`) {
		t.Errorf("body = %s, want count:0", w.Body.String())
	}
}

func TestNotificationAPIHandlers_GetUserNotificationStats(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	r, w := newAPIRequest(t, http.MethodGet, "/api/v1/user/notifications/stats", "")
	r = setUserIDContext(r, 1)

	h.GetUserNotificationStats(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
}

// MarkUserNotificationRead exercises both the not-found path (empty DB) and
// the missing-auth path.
func TestNotificationAPIHandlers_MarkUserNotificationRead(t *testing.T) {
	h := newNotificationAPIHandlers(t)

	t.Run("unknown id returns 404", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodPatch, "/api/v1/user/notifications/does-not-exist/read", "")
		r = setUserIDContext(r, 1)
		r = withURLParam(r, "id", "does-not-exist")

		h.MarkUserNotificationRead(w, r)

		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("missing auth returns 401 before touching id", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodPatch, "/api/v1/user/notifications/x/read", "")
		r = withURLParam(r, "id", "x")

		h.MarkUserNotificationRead(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestNotificationAPIHandlers_MarkAllUserNotificationsRead(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	r, w := newAPIRequest(t, http.MethodPatch, "/api/v1/user/notifications/read", "")
	r = setUserIDContext(r, 1)

	h.MarkAllUserNotificationsRead(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
}

func TestNotificationAPIHandlers_DismissUserNotification(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	r, w := newAPIRequest(t, http.MethodPatch, "/api/v1/user/notifications/x/dismiss", "")
	r = setUserIDContext(r, 1)
	r = withURLParam(r, "id", "x")

	h.DismissUserNotification(w, r)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for unknown notification; body=%s", w.Code, w.Body.String())
	}
}

func TestNotificationAPIHandlers_DeleteUserNotification(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	r, w := newAPIRequest(t, http.MethodDelete, "/api/v1/user/notifications/x", "")
	r = setUserIDContext(r, 1)
	r = withURLParam(r, "id", "x")

	h.DeleteUserNotification(w, r)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for unknown notification; body=%s", w.Code, w.Body.String())
	}
}

// GetUserNotificationPreferences returns event defaults and keeps required
// Security events enabled when the user has no stored preference row.
func TestNotificationAPIHandlers_UserPreferences(t *testing.T) {
	h := newNotificationAPIHandlers(t)

	t.Run("get returns defaults with no row present", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodGet, "/api/v1/user/notifications/preferences", "")
		r = setUserIDContext(r, 1)

		h.GetUserNotificationPreferences(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `"webui"`) || !strings.Contains(w.Body.String(), `"password_changed": true`) {
			t.Errorf("body = %s, want per-event WebUI preferences and required security events", w.Body.String())
		}
	})

	t.Run("update success", func(t *testing.T) {
		body := map[string]interface{}{"notifications": map[string]interface{}{
			"webui": map[string]bool{"profile_updated": false},
			"email": map[string]bool{},
		}}
		r, w := newAPIRequest(t, http.MethodPatch, "/api/v1/user/notifications/preferences", body)
		r = setUserIDContext(r, 1)

		h.UpdateUserNotificationPreferences(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("update rejects missing notification maps", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodPatch, "/api/v1/user/notifications/preferences", map[string]interface{}{"other": true})
		r = setUserIDContext(r, 1)

		h.UpdateUserNotificationPreferences(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "notifications must be an object") {
			t.Fatalf("validation response exposed an untranslated internal detail: %s", w.Body.String())
		}
	})

	t.Run("update rejects malformed JSON body", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodPatch, "/api/v1/user/notifications/preferences", "{not-json")
		r = setUserIDContext(r, 1)

		h.UpdateUserNotificationPreferences(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})
}

// Admin-side endpoints use "admin_id", which real admin_auth middleware does
// set (unlike "user_id"), so these are both a functional-coverage pass and a
// contrast case showing the admin surface is NOT affected by BUG #7.
func TestNotificationAPIHandlers_GetAdminNotifications(t *testing.T) {
	h := newNotificationAPIHandlers(t)

	t.Run("success with no notifications yet", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodGet, "/api/v1/server/administration/admin/notifications", "")
		r = setAdminIDContext(r, 1)

		h.GetAdminNotifications(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("missing admin_id returns 401", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodGet, "/api/v1/server/administration/admin/notifications", "")

		h.GetAdminNotifications(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestNotificationAPIHandlers_GetAdminUnreadCount(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	r, w := newAPIRequest(t, http.MethodGet, "/api/v1/server/administration/admin/notifications/count", "")
	r = setAdminIDContext(r, 1)

	h.GetAdminUnreadCount(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
}

func TestNotificationAPIHandlers_GetAdminNotificationStats(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	r, w := newAPIRequest(t, http.MethodGet, "/api/v1/server/administration/admin/notifications/stats", "")
	r = setAdminIDContext(r, 1)

	h.GetAdminNotificationStats(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
}

func TestNotificationAPIHandlers_MarkAdminNotificationRead(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	r, w := newAPIRequest(t, http.MethodPatch, "/api/v1/server/administration/admin/notifications/x/read", "")
	r = setAdminIDContext(r, 1)
	r = withURLParam(r, "id", "x")

	h.MarkAdminNotificationRead(w, r)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for unknown notification; body=%s", w.Code, w.Body.String())
	}
}

func TestNotificationAPIHandlers_MarkAllAdminNotificationsRead(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	r, w := newAPIRequest(t, http.MethodPatch, "/api/v1/server/administration/admin/notifications/read", "")
	r = setAdminIDContext(r, 1)

	h.MarkAllAdminNotificationsRead(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
}

func newAdminNotificationFormFixture(t *testing.T) (*NotificationAPIHandlers, *sql.DB) {
	t.Helper()
	usersDB := newTestUsersDB(t)
	if _, err := usersDB.Exec("INSERT INTO admins (id, username, email, password_hash) VALUES (1, 'admin', 'admin@example.test', 'hash')"); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	serverDB := newTestServerDB(t)
	service := service.NewNotificationService(storeForDB(usersDB), storeForDB(serverDB), service.NewWebSocketHub())
	return NewNotificationAPIHandlers(service, nil), usersDB
}

func newAdminNotificationFormRequest(t *testing.T, target string, values url.Values) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(values.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r = setAdminIDContext(r, 1)
	r = r.WithContext(reqctx.SetValue(r.Context(), "admin_username", "admin"))
	return r, httptest.NewRecorder()
}

func TestNotificationAPIHandlers_MarkAdminNotificationReadForm(t *testing.T) {
	h, usersDB := newAdminNotificationFormFixture(t)
	created, err := h.NotificationService.AdminNotif.CreateAdminNotification(1, model.NotificationTypeInfo, model.NotificationDisplayCenter, "Title", "Message", nil)
	if err != nil {
		t.Fatalf("create notification: %v", err)
	}
	r, w := newAdminNotificationFormRequest(t, "/server/custom/admin/notifications/"+created.ID+"/read", url.Values{"redirect_to": {"/server/custom/admin/report"}})
	r = withURLParam(r, "notification_id", created.ID)
	h.MarkAdminNotificationReadForm(w, r)

	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/server/custom/admin/report" {
		t.Fatalf("response = %d %q, want 303 to safe same-origin action path", w.Code, w.Header().Get("Location"))
	}
	var read bool
	if err := usersDB.QueryRow("SELECT read FROM admin_notifications WHERE id = ? AND admin_id = 1", created.ID).Scan(&read); err != nil {
		t.Fatalf("read notification state: %v", err)
	}
	if !read {
		t.Fatal("notification was not marked read")
	}
}

func TestNotificationAPIHandlers_MarkAdminNotificationReadFormRejectsOpenRedirect(t *testing.T) {
	h, _ := newAdminNotificationFormFixture(t)
	created, err := h.NotificationService.AdminNotif.CreateAdminNotification(1, model.NotificationTypeInfo, model.NotificationDisplayCenter, "Title", "Message", nil)
	if err != nil {
		t.Fatalf("create notification: %v", err)
	}
	r, w := newAdminNotificationFormRequest(t, "/server/custom/admin/notifications/"+created.ID+"/read", url.Values{"redirect_to": {"https://attacker.example/"}})
	r = withURLParam(r, "notification_id", created.ID)
	h.MarkAdminNotificationReadForm(w, r)

	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/server/custom/admin/notifications" {
		t.Fatalf("response = %d %q, want 303 to the admin notifications page", w.Code, w.Header().Get("Location"))
	}
}

func TestNotificationAPIHandlers_MarkAllAdminNotificationsReadForm(t *testing.T) {
	h, usersDB := newAdminNotificationFormFixture(t)
	for _, title := range []string{"First", "Second"} {
		if _, err := h.NotificationService.AdminNotif.CreateAdminNotification(1, model.NotificationTypeInfo, model.NotificationDisplayCenter, title, "Message", nil); err != nil {
			t.Fatalf("create notification: %v", err)
		}
	}
	r, w := newAdminNotificationFormRequest(t, "/server/custom/admin/notifications/read-all", url.Values{})
	h.MarkAllAdminNotificationsReadForm(w, r)

	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/server/custom/admin/notifications" {
		t.Fatalf("response = %d %q, want 303 to the admin notifications page", w.Code, w.Header().Get("Location"))
	}
	var unread int
	if err := usersDB.QueryRow("SELECT COUNT(*) FROM admin_notifications WHERE admin_id = 1 AND read = 0").Scan(&unread); err != nil {
		t.Fatalf("count unread notifications: %v", err)
	}
	if unread != 0 {
		t.Fatalf("unread notifications = %d, want 0", unread)
	}
}

func TestNotificationAPIHandlers_DismissAdminNotification(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	r, w := newAPIRequest(t, http.MethodPatch, "/api/v1/server/administration/admin/notifications/x/dismiss", "")
	r = setAdminIDContext(r, 1)
	r = withURLParam(r, "id", "x")

	h.DismissAdminNotification(w, r)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for unknown notification; body=%s", w.Code, w.Body.String())
	}
}

func TestNotificationAPIHandlers_DeleteAdminNotification(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	r, w := newAPIRequest(t, http.MethodDelete, "/api/v1/server/administration/admin/notifications/x", "")
	r = setAdminIDContext(r, 1)
	r = withURLParam(r, "id", "x")

	h.DeleteAdminNotification(w, r)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for unknown notification; body=%s", w.Code, w.Body.String())
	}
}

func TestNotificationAPIHandlers_AdminPreferences(t *testing.T) {
	h := newNotificationAPIHandlers(t)

	t.Run("get returns defaults", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodGet, "/api/v1/server/administration/admin/notifications/preferences", "")
		r = setAdminIDContext(r, 1)

		h.GetAdminNotificationPreferences(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("update success", func(t *testing.T) {
		body := map[string]interface{}{"notifications": map[string]interface{}{
			"webui": map[string]bool{"ssl_renewed": false},
			"email": map[string]bool{},
		}}
		r, w := newAPIRequest(t, http.MethodPatch, "/api/v1/server/administration/admin/notifications/preferences", body)
		r = setAdminIDContext(r, 1)

		h.UpdateAdminNotificationPreferences(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("update rejects missing notification maps", func(t *testing.T) {
		body := map[string]bool{"legacy": true}
		r, w := newAPIRequest(t, http.MethodPatch, "/api/v1/server/administration/admin/notifications/preferences", body)
		r = setAdminIDContext(r, 1)

		h.UpdateAdminNotificationPreferences(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})
}

// SendTestNotification validates the request body and the two enum fields
// before reaching the service layer.
func TestNotificationAPIHandlers_SendTestNotification(t *testing.T) {
	h := newNotificationAPIHandlers(t)

	t.Run("success", func(t *testing.T) {
		body := map[string]interface{}{
			"type":    "info",
			"display": "toast",
			"title":   "Hello",
			"message": "World",
		}
		r, w := newAPIRequest(t, http.MethodPost, "/api/v1/server/administration/admin/notifications/send", body)
		r = setAdminIDContext(r, 1)

		h.SendTestNotification(w, r)

		if w.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("missing auth returns 401", func(t *testing.T) {
		body := map[string]interface{}{
			"type": "info", "display": "toast", "title": "t", "message": "m",
		}
		r, w := newAPIRequest(t, http.MethodPost, "/api/v1/server/administration/admin/notifications/send", body)

		h.SendTestNotification(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("missing required field returns 400", func(t *testing.T) {
		body := map[string]interface{}{
			"type": "info", "display": "toast", "message": "m",
		}
		r, w := newAPIRequest(t, http.MethodPost, "/api/v1/server/administration/admin/notifications/send", body)
		r = setAdminIDContext(r, 1)

		h.SendTestNotification(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("invalid notification type returns 400", func(t *testing.T) {
		body := map[string]interface{}{
			"type": "bogus", "display": "toast", "title": "t", "message": "m",
		}
		r, w := newAPIRequest(t, http.MethodPost, "/api/v1/server/administration/admin/notifications/send", body)
		r = setAdminIDContext(r, 1)

		h.SendTestNotification(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("invalid display type returns 400", func(t *testing.T) {
		body := map[string]interface{}{
			"type": "info", "display": "bogus", "title": "t", "message": "m",
		}
		r, w := newAPIRequest(t, http.MethodPost, "/api/v1/server/administration/admin/notifications/send", body)
		r = setAdminIDContext(r, 1)

		h.SendTestNotification(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})
}

// HandleWebSocketConnection requires auth before attempting the protocol
// upgrade; this is reachable without a real WS client since the auth check
// runs first and short-circuits.
func TestNotificationAPIHandlers_HandleWebSocketConnection_Unauthorized(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	r, w := newAPIRequest(t, http.MethodGet, "/ws/notifications", "")

	h.HandleWebSocketConnection(w, r)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
	}
}

// Method aliases must delegate to the same underlying handler and behavior.
func TestNotificationAPIHandlers_Aliases(t *testing.T) {
	h := newNotificationAPIHandlers(t)

	t.Run("GetUserStats delegates and requires auth", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodGet, "/api/v1/user/notifications/stats", "")
		h.GetUserStats(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("GetAdminStats delegates and requires auth", func(t *testing.T) {
		r, w := newAPIRequest(t, http.MethodGet, "/api/v1/server/administration/admin/notifications/stats", "")
		h.GetAdminStats(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestCanonicalUserNotificationRouteUsesRouteRegistry verifies that the
// incomplete notification contracts are not mounted by the RouteRegistry.
func TestCanonicalUserNotificationRouteIsNotMountedWithoutContract(t *testing.T) {
	h := newNotificationAPIHandlers(t)
	router := chi.NewRouter()
	registry := serverroute.NewRegistry(router, serverroute.Conditions{"users.enabled": true})
	if err := registry.Add(serverroute.MustBind("users.notifications.unread", h.GetUserUnreadNotifications)); err != nil {
		t.Fatalf("register canonical notification route: %v", err)
	}

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/notifications/unread", nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 Chrome/120")
	router.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
	}
}
