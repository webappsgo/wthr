package integration

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/handler"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
	_ "modernc.org/sqlite"
)

func setupNotificationAPITest(t *testing.T) (chi.Router, *sql.DB, *sql.DB, *service.NotificationService, func()) {
	// Create test databases with shared cache mode
	// Using file:NAME?mode=memory&cache=shared ensures all connections share the same in-memory database
	// This is required because sql.DB uses connection pooling, and with plain :memory:
	// each connection would get its own separate database
	// We use unique names per test to ensure test isolation
	testName := t.Name()
	userDB, err := sql.Open("sqlite", "file:"+testName+"_user?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("Failed to open user database: %v", err)
	}

	serverDB, err := sql.Open("sqlite", "file:"+testName+"_server?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("Failed to open server database: %v", err)
	}

	// Create tables
	createNotificationTables(t, userDB, serverDB)

	// Note: We don't set global database here to avoid test isolation issues
	// when tests run in parallel. The handler uses the explicitly provided
	// NotificationService which has its own DB references.

	// Create WebSocket hub and notification service
	wsHub := service.NewWebSocketHub()
	go wsHub.RunWebSocketHub()
	userStore := database.NewStore(userDB)
	serverStore := database.NewStore(serverDB)

	notificationService := &service.NotificationService{
		UserDB:     userStore,
		ServerDB:   serverStore,
		WSHub:      wsHub,
		UserNotif:  &models.UserNotificationModel{Store: userStore},
		AdminNotif: &models.AdminNotificationModel{Store: userStore},
		Prefs:      &models.NotificationPreferencesModel{UserStore: userStore},
	}

	// Create handlers
	notificationAPIHandler := &handler.NotificationAPIHandlers{
		NotificationService: notificationService,
		WSHub:               wsHub,
	}

	// Create router
	r := chi.NewRouter()

	// User notification routes
	user := chi.NewRouter()
	r.Mount("/api/v1/users/notifications", user)
	// Mock user ID = 1
	user.Use(mockAuthMiddleware(1, false))
	user.Get("/", notificationAPIHandler.GetUserNotifications)
	user.Get("/unread", notificationAPIHandler.GetUserUnreadNotifications)
	user.Get("/count", notificationAPIHandler.GetUserUnreadCount)
	user.Get("/stats", notificationAPIHandler.GetUserStats)
	user.Patch("/{id}/read", notificationAPIHandler.MarkUserNotificationRead)
	user.Patch("/read", notificationAPIHandler.MarkAllUserNotificationsRead)
	user.Patch("/{id}/dismiss", notificationAPIHandler.DismissUserNotification)
	user.Delete("/{id}", notificationAPIHandler.DeleteUserNotification)
	user.Get("/preferences", notificationAPIHandler.GetUserPreferences)
	user.Patch("/preferences", notificationAPIHandler.UpdateUserPreferences)

	// Admin notification routes
	admin := chi.NewRouter()
	r.Mount("/api/v1/admin/notifications", admin)
	// Mock admin ID = 1
	admin.Use(mockAuthMiddleware(1, true))
	admin.Get("/", notificationAPIHandler.GetAdminNotifications)
	admin.Get("/unread", notificationAPIHandler.GetAdminUnreadNotifications)
	admin.Get("/count", notificationAPIHandler.GetAdminUnreadCount)
	admin.Get("/stats", notificationAPIHandler.GetAdminStats)
	admin.Patch("/{id}/read", notificationAPIHandler.MarkAdminNotificationRead)
	admin.Patch("/read", notificationAPIHandler.MarkAllAdminNotificationsRead)
	admin.Patch("/{id}/dismiss", notificationAPIHandler.DismissAdminNotification)
	admin.Delete("/{id}", notificationAPIHandler.DeleteAdminNotification)
	admin.Get("/preferences", notificationAPIHandler.GetAdminPreferences)
	admin.Patch("/preferences", notificationAPIHandler.UpdateAdminPreferences)
	admin.Post("/send", notificationAPIHandler.SendTestNotification)

	cleanup := func() {
		wsHub.StopWebSocketHub()
		// Note: We don't close databases here since other code might reference the global
		// The databases use in-memory mode so they'll be garbage collected
	}

	return r, userDB, serverDB, notificationService, cleanup
}

func createNotificationTables(t *testing.T, userDB, serverDB *sql.DB) {
	// Use the full schemas to ensure all required tables exist
	_, err := userDB.Exec(database.UsersSchema)
	if err != nil {
		t.Fatalf("Failed to create users schema: %v", err)
	}

	_, err = serverDB.Exec(database.ServerSchema)
	if err != nil {
		t.Fatalf("Failed to create server schema: %v", err)
	}
}

func mockAuthMiddleware(id int, isAdmin bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			if isAdmin {
				ctx = reqctx.SetValue(ctx, "admin_id", id)
			} else {
				ctx = reqctx.SetValue(ctx, "user_id", id)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func TestUserNotificationAPI_GetNotifications(t *testing.T) {
	r, _, _, service, cleanup := setupNotificationAPITest(t)
	defer cleanup()

	// Create test notifications
	_, _ = service.SendSuccessToUser(1, "Test 1", "Message 1")
	_, _ = service.SendInfoToUser(1, "Test 2", "Message 2")

	// Make request
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/users/notifications", nil)
	req.Header.Set("Accept", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status code = %v, want %v. Body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	var response struct {
		Data struct {
			Notifications []interface{} `json:"notifications"`
		} `json:"data"`
	}
	err := json.Unmarshal(w.Body.Bytes(), &response)
	if err != nil {
		t.Fatalf("Failed to unmarshal response: %v", err)
	}

	if len(response.Data.Notifications) == 0 && !strings.Contains(w.Body.String(), `"notifications": []`) {
		t.Fatalf("response is missing the notifications array: %s", w.Body.String())
	}

	if len(response.Data.Notifications) != 2 {
		t.Errorf("Notifications length = %v, want 2", len(response.Data.Notifications))
	}
}

func TestUserNotificationAPI_GetUnreadCount(t *testing.T) {
	r, _, _, service, cleanup := setupNotificationAPITest(t)
	defer cleanup()

	// Create test notifications
	notif1, _ := service.SendSuccessToUser(1, "Test 1", "Message 1")
	_, _ = service.SendInfoToUser(1, "Test 2", "Message 2")

	// Mark one as read
	_ = service.MarkUserNotificationAsRead(notif1.ID, 1)

	// Make request
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/users/notifications/count", nil)
	req.Header.Set("Accept", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status code = %v, want %v. Body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	var response struct {
		Data struct {
			Count int `json:"count"`
		} `json:"data"`
	}
	err := json.Unmarshal(w.Body.Bytes(), &response)
	if err != nil {
		t.Fatalf("Failed to unmarshal response: %v", err)
	}

	if response.Data.Count != 1 {
		t.Errorf("Unread count = %v, want 1", response.Data.Count)
	}
}

func TestUserNotificationAPI_MarkAsRead(t *testing.T) {
	r, _, _, service, cleanup := setupNotificationAPITest(t)
	defer cleanup()

	// Create test notification
	notif, _ := service.SendSuccessToUser(1, "Test", "Message")

	// Make request
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("PATCH", "/api/v1/users/notifications/"+notif.ID+"/read", nil)
	req.Header.Set("Accept", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status code = %v, want %v", w.Code, http.StatusOK)
	}

	// Verify it's marked as read
	retrieved, _ := service.UserNotif.GetByID(notif.ID)
	if !retrieved.Read {
		t.Error("Notification should be marked as read")
	}
}

func TestUserNotificationAPI_MarkAllAsRead(t *testing.T) {
	r, _, _, service, cleanup := setupNotificationAPITest(t)
	defer cleanup()

	// Create test notifications
	_, _ = service.SendSuccessToUser(1, "Test 1", "Message 1")
	_, _ = service.SendInfoToUser(1, "Test 2", "Message 2")

	// Make request
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("PATCH", "/api/v1/users/notifications/read", nil)
	req.Header.Set("Accept", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status code = %v, want %v", w.Code, http.StatusOK)
	}

	// Verify all are marked as read
	count, _ := service.GetUserUnreadCount(1)
	if count != 0 {
		t.Errorf("Unread count = %v, want 0", count)
	}
}

func TestUserNotificationAPI_DismissNotification(t *testing.T) {
	r, _, _, service, cleanup := setupNotificationAPITest(t)
	defer cleanup()

	// Create test notification
	notif, _ := service.SendSuccessToUser(1, "Test", "Message")

	// Make request
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("PATCH", "/api/v1/users/notifications/"+notif.ID+"/dismiss", nil)
	req.Header.Set("Accept", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status code = %v, want %v", w.Code, http.StatusOK)
	}

	// Verify it's dismissed
	retrieved, _ := service.UserNotif.GetByID(notif.ID)
	if !retrieved.Dismissed {
		t.Error("Notification should be dismissed")
	}
}

func TestUserNotificationAPI_DeleteNotification(t *testing.T) {
	r, _, _, service, cleanup := setupNotificationAPITest(t)
	defer cleanup()

	// Create test notification
	notif, _ := service.SendSuccessToUser(1, "Test", "Message")

	// Make request
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("DELETE", "/api/v1/users/notifications/"+notif.ID, nil)
	req.Header.Set("Accept", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status code = %v, want %v", w.Code, http.StatusOK)
	}

	// Verify it's deleted
	_, err := service.UserNotif.GetByID(notif.ID)
	if err == nil {
		t.Error("Notification should be deleted")
	}
}

func TestUserNotificationAPI_GetPreferences(t *testing.T) {
	r, _, _, _, cleanup := setupNotificationAPITest(t)
	defer cleanup()

	// Make request
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/users/notifications/preferences", nil)
	req.Header.Set("Accept", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status code = %v, want %v", w.Code, http.StatusOK)
	}

	var response struct {
		Data struct {
			Notifications models.NotificationEventPreferences `json:"notifications"`
		} `json:"data"`
	}
	err := json.Unmarshal(w.Body.Bytes(), &response)
	if err != nil {
		t.Fatalf("Failed to unmarshal response: %v", err)
	}

	if !response.Data.Notifications.WebUI["api_token_created"] {
		t.Error("optional account notifications should default to WebUI enabled")
	}
	if !response.Data.Notifications.WebUI["login_alert"] || !response.Data.Notifications.Email["login_alert"] {
		t.Error("required security notifications must be synthesized as enabled")
	}
}

func TestUserNotificationAPI_UpdatePreferences(t *testing.T) {
	r, _, _, service, cleanup := setupNotificationAPITest(t)
	defer cleanup()

	updateData := map[string]interface{}{
		"notifications": map[string]interface{}{
			"webui":   map[string]bool{"api_token_created": false},
			"email":   map[string]bool{},
			"webpush": map[string]bool{"api_token_created": true},
		},
	}

	body, _ := json.Marshal(updateData)

	// Make request
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("PATCH", "/api/v1/users/notifications/preferences", bytes.NewBuffer(body))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status code = %v, want %v", w.Code, http.StatusOK)
	}

	// Verify preferences were updated
	prefs, err := service.GetUserEventPreferences(1)
	if err != nil {
		t.Fatalf("Failed to get preferences: %v", err)
	}

	if prefs.WebUI["api_token_created"] {
		t.Error("api_token_created WebUI preference should be false after update")
	}
	if !prefs.WebPush["api_token_created"] {
		t.Error("api_token_created Web Push preference should be true after update")
	}
	if !prefs.WebUI["login_alert"] || !prefs.Email["login_alert"] {
		t.Error("required security preferences must remain enabled after update")
	}
}

func TestUserNotificationAPI_GetStatistics(t *testing.T) {
	r, _, _, service, cleanup := setupNotificationAPITest(t)
	defer cleanup()

	// Create test notifications
	notif1, err1 := service.SendSuccessToUser(1, "Success", "Message")
	notif2, err2 := service.SendInfoToUser(1, "Info", "Message")
	notif3, err3 := service.SendWarningToUser(1, "Warning", "Message")

	// Check for creation errors
	if err1 != nil || notif1 == nil {
		t.Fatalf("Failed to create success notification: %v", err1)
	}
	if err2 != nil || notif2 == nil {
		t.Fatalf("Failed to create info notification: %v", err2)
	}
	if err3 != nil || notif3 == nil {
		t.Fatalf("Failed to create warning notification: %v", err3)
	}

	// Mark one as read
	_ = service.MarkUserNotificationAsRead(notif3.ID, 1)

	// Make request
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/users/notifications/stats", nil)
	req.Header.Set("Accept", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Status code = %v, want %v", w.Code, http.StatusOK)
	}

	var response struct {
		Data models.NotificationStatistics `json:"data"`
	}
	err := json.Unmarshal(w.Body.Bytes(), &response)
	if err != nil {
		t.Fatalf("Failed to unmarshal response: %v", err)
	}

	if response.Data.Total != 3 {
		t.Errorf("Total = %v, want 3", response.Data.Total)
	}
	if response.Data.Unread != 2 {
		t.Errorf("Unread = %v, want 2", response.Data.Unread)
	}
	if response.Data.Read != 1 {
		t.Errorf("Read = %v, want 1", response.Data.Read)
	}
}

func TestAdminNotificationAPI_SendTestNotification(t *testing.T) {
	r, _, _, service, cleanup := setupNotificationAPITest(t)
	defer cleanup()

	// Prepare request body
	testData := map[string]interface{}{
		"type":    "success",
		"display": "toast",
		"title":   "Test Notification",
		"message": "This is a test notification",
	}

	body, _ := json.Marshal(testData)

	// Make request
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/v1/admin/notifications/send", bytes.NewBuffer(body))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Errorf("Status code = %v, want %v", w.Code, http.StatusCreated)
		t.Logf("Response body: %s", w.Body.String())
	}

	// Verify notification was created
	count, _ := service.GetAdminUnreadCount(1)
	if count != 1 {
		t.Errorf("Admin unread count = %v, want 1", count)
	}
}
