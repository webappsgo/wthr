package handler

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

// UserNotificationHandlers handles user notification endpoints
type UserNotificationHandlers struct {
	NotificationService *service.NotificationService
}

// NewUserNotificationHandlers creates a new user notification handlers instance
func NewUserNotificationHandlers(notificationService *service.NotificationService) *UserNotificationHandlers {
	return &UserNotificationHandlers{
		NotificationService: notificationService,
	}
}

// GetNotifications returns all notifications for the authenticated user
// GET /{api_version}/users/notifications
func (h *UserNotificationHandlers) GetNotifications(w http.ResponseWriter, r *http.Request) {
	// Get authenticated user ID from context
	userIDValue, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDValue.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	// Parse pagination parameters
	limitStr := r.URL.Query().Get("limit")
	if limitStr == "" {
		limitStr = "50"
	}
	offsetStr := r.URL.Query().Get("offset")
	if offsetStr == "" {
		offsetStr = "0"
	}
	limit, _ := strconv.Atoi(limitStr)
	offset, _ := strconv.Atoi(offsetStr)

	// Validate limit
	if limit < 1 || limit > 100 {
		limit = 50
	}

	// Get notifications
	notifications, err := h.NotificationService.GetUserNotifications(userID, limit, offset)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.notifications.failed_to_retrieve_notifications"))
		return
	}

	RespondData(w, r, route.NotificationList{Notifications: notificationResponses(notifications), Limit: limit, Offset: offset, Count: len(notifications)})
}

// GetUnreadNotifications returns unread notifications for the authenticated user
// GET /{api_version}/users/notifications/unread
func (h *UserNotificationHandlers) GetUnreadNotifications(w http.ResponseWriter, r *http.Request) {
	userIDValue, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDValue.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	notifications, err := h.NotificationService.GetUserUnreadNotifications(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.notifications.failed_to_retrieve_unread_notifications"))
		return
	}

	RespondData(w, r, route.NotificationList{Notifications: notificationResponses(notifications), Count: len(notifications)})
}

// GetUnreadCount returns the count of unread notifications
// GET /{api_version}/users/notifications/count
func (h *UserNotificationHandlers) GetUnreadCount(w http.ResponseWriter, r *http.Request) {
	userIDValue, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDValue.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	count, err := h.NotificationService.GetUserUnreadCount(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.notifications.failed_to_get_unread_count"))
		return
	}

	RespondData(w, r, route.NotificationCount{Count: count})
}

// GetStatistics returns notification statistics for the authenticated user
// GET /{api_version}/users/notifications/stats
func (h *UserNotificationHandlers) GetStatistics(w http.ResponseWriter, r *http.Request) {
	userIDValue, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDValue.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	stats, err := h.NotificationService.GetUserStatistics(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.notifications.failed_to_get_statistics"))
		return
	}

	RespondData(w, r, notificationStatisticsResponse(stats))
}

// MarkAsRead marks a notification as read
// PATCH /{api_version}/users/notifications/{id}/read
func (h *UserNotificationHandlers) MarkAsRead(w http.ResponseWriter, r *http.Request) {
	userIDValue, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDValue.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	notificationID := chi.URLParam(r, "id")
	if notificationID == "" {
		BadRequest(w, r, Translate(r, "errors.user.notifications.notification_id_required"))
		return
	}

	err := h.NotificationService.MarkUserNotificationAsRead(notificationID, userID)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.user.notifications.notification_not_found_or_access_denied"))
		return
	}

	RespondData(w, r, route.NotificationActionResponse{ID: notificationID})
}

// MarkAllAsRead marks all notifications as read
// PATCH /{api_version}/users/notifications/read
func (h *UserNotificationHandlers) MarkAllAsRead(w http.ResponseWriter, r *http.Request) {
	userIDValue, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDValue.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	err := h.NotificationService.MarkAllUserNotificationsAsRead(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.notifications.failed_to_mark_notifications_as_read"))
		return
	}

	RespondData(w, r, route.NotificationMessageResponse{Message: Translate(r, "success.user.notifications.all_notifications_marked_as_read")})
}

// Dismiss dismisses a notification
// PATCH /{api_version}/users/notifications/{id}/dismiss
func (h *UserNotificationHandlers) Dismiss(w http.ResponseWriter, r *http.Request) {
	userIDValue, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDValue.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	notificationID := chi.URLParam(r, "id")
	if notificationID == "" {
		BadRequest(w, r, Translate(r, "errors.user.notifications.notification_id_required"))
		return
	}

	err := h.NotificationService.DismissUserNotification(notificationID, userID)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.user.notifications.notification_not_found_or_access_denied"))
		return
	}

	RespondData(w, r, route.NotificationActionResponse{ID: notificationID})
}

// DeleteUserNotification deletes a notification
// DELETE /{api_version}/users/notifications/{id}
func (h *UserNotificationHandlers) DeleteUserNotification(w http.ResponseWriter, r *http.Request) {
	userIDValue, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDValue.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	notificationID := chi.URLParam(r, "id")
	if notificationID == "" {
		BadRequest(w, r, Translate(r, "errors.user.notifications.notification_id_required"))
		return
	}

	err := h.NotificationService.DeleteUserNotification(notificationID, userID)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.user.notifications.notification_not_found_or_access_denied"))
		return
	}

	RespondData(w, r, route.NotificationActionResponse{ID: notificationID})
}

// GetPreferences returns notification preferences for the authenticated user
// GET /{api_version}/users/notifications/preferences
func (h *UserNotificationHandlers) GetPreferences(w http.ResponseWriter, r *http.Request) {
	userIDValue, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDValue.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	prefs, err := h.NotificationService.GetUserEventPreferences(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.notifications.failed_to_get_preferences"))
		return
	}

	RespondData(w, r, notificationPreferencesResponse(false, prefs))
}

// UpdatePreferences updates notification preferences for the authenticated user
// PATCH /{api_version}/users/notifications/preferences
func (h *UserNotificationHandlers) UpdatePreferences(w http.ResponseWriter, r *http.Request) {
	userIDValue, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDValue.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	var request route.NotificationPreferencesPatch
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || request.Notifications == nil {
		BadRequest(w, r, Translate(r, "errors.user.notifications.invalid_request_body"))
		return
	}
	current, err := h.NotificationService.GetUserEventPreferences(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.notifications.failed_to_get_preferences"))
		return
	}
	prefs, err := mergeNotificationPreferences(false, current, request.Notifications)
	if err != nil {
		RespondValidationError(w, r, http.StatusBadRequest, ErrValidationFailed, err)
		return
	}
	if err := h.NotificationService.UpdateUserEventPreferences(userID, prefs); err != nil {
		InternalError(w, r, Translate(r, "errors.user.notifications.failed_to_update_preferences"))
		return
	}
	resolved, err := h.NotificationService.GetUserEventPreferences(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.notifications.failed_to_get_preferences"))
		return
	}
	RespondData(w, r, notificationPreferencesResponse(false, resolved))
}
