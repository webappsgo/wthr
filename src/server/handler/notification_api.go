package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/mode"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// Note: Uses standard response helpers from response.go

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin: func(r *http.Request) bool {
		// Implement proper origin checking per AI.md requirements
		// Development mode: allow all origins
		if !mode.IsAppModeProd() {
			return true
		}

		// Production mode: check against configured CORS origins
		origin := r.Header.Get("Origin")
		if origin == "" {
			// No origin header - allow (same-origin)
			return true
		}

		// Load config to check allowed origins
		cfg, err := config.CurrentConfig()
		if err != nil || cfg == nil {
			// Config load failed - reject for safety
			return false
		}

		// Check if CORS is set to allow all
		if cfg.Web.CORS == "*" {
			return true
		}

		// Check if origin is in allowed CORS list
		if cfg.Web.CORS != "" {
			allowedOrigins := strings.Split(cfg.Web.CORS, ",")
			for _, allowed := range allowedOrigins {
				if strings.TrimSpace(allowed) == origin {
					return true
				}
			}
		}

		// Origin not allowed
		return false
	},
}

// NotificationAPIHandlers handles all notification API endpoints
type NotificationAPIHandlers struct {
	NotificationService *service.NotificationService
	WSHub               *service.WebSocketHub
}

// NewNotificationAPIHandlers creates a new notification API handlers instance
func NewNotificationAPIHandlers(notificationService *service.NotificationService, wsHub *service.WebSocketHub) *NotificationAPIHandlers {
	return &NotificationAPIHandlers{
		NotificationService: notificationService,
		WSHub:               wsHub,
	}
}

func notificationResponses(notifications []*model.Notification) []route.Notification {
	responses := make([]route.Notification, 0, len(notifications))
	for _, notification := range notifications {
		if notification == nil {
			continue
		}
		response := route.Notification{
			ID: notification.ID, Type: string(notification.Type), Title: notification.Title,
			Message: notification.Message, Read: notification.Read, CreatedAt: notification.CreatedAt,
		}
		if notification.Action != nil {
			response.Link = notification.Action.URL
		}
		responses = append(responses, response)
	}
	return responses
}

func notificationStatisticsResponse(stats *model.NotificationStatistics) route.NotificationStatistics {
	response := route.NotificationStatistics{ByType: make(map[string]int), ByDisplay: make(map[string]int)}
	if stats == nil {
		return response
	}
	response.Total = stats.Total
	response.Unread = stats.Unread
	response.Read = stats.Read
	for kind, count := range stats.ByType {
		response.ByType[string(kind)] = count
	}
	for display, count := range stats.ByDisplay {
		response.ByDisplay[string(display)] = count
	}
	return response
}

func notificationPreferencesResponse(admin bool, prefs *model.NotificationEventPreferences) route.NotificationPreferencesResponse {
	response := route.NotificationPreferencesResponse{Notifications: route.NotificationPreferences{WebUI: map[string]bool{}, Email: map[string]bool{}}, Required: []string{}}
	if !admin {
		response.Notifications.WebPush = map[string]bool{}
	}
	if prefs != nil {
		response.Notifications.WebUI = prefs.WebUI
		response.Notifications.Email = prefs.Email
		response.Notifications.WebPush = prefs.WebPush
	}
	for _, event := range model.NotificationPreferenceEvents(admin) {
		if event.Required {
			response.Required = append(response.Required, event.Key)
		}
	}
	return response
}

func mergeNotificationPreferences(admin bool, current *model.NotificationEventPreferences, patch map[string]map[string]json.RawMessage) (*model.NotificationEventPreferences, error) {
	if current == nil {
		current = model.DefaultNotificationEventPreferences(admin)
	}
	merged := &model.NotificationEventPreferences{
		WebUI: cloneBoolMap(current.WebUI), Email: cloneBoolMap(current.Email), WebPush: cloneBoolMap(current.WebPush),
	}
	channels := map[string]map[string]bool{"webui": merged.WebUI, "email": merged.Email}
	if !admin {
		channels["webpush"] = merged.WebPush
	}
	events := make(map[string]model.NotificationEventDefinition)
	for _, definition := range model.NotificationPreferenceEvents(admin) {
		events[definition.Key] = definition
	}
	for channel, values := range patch {
		if _, ok := channels[channel]; !ok {
			return nil, fmt.Errorf("unknown notification preference channel %q", channel)
		}
		for key, raw := range values {
			event, ok := events[key]
			if !ok || (channel == "email" && !event.HasEmail) || (channel == "webpush" && admin) {
				return nil, fmt.Errorf("unknown notification preference key %q", channel+"."+key)
			}
			var enabled bool
			switch string(bytes.TrimSpace(raw)) {
			case "true":
				enabled = true
			case "false":
				enabled = false
			default:
				return nil, fmt.Errorf("notification preference %q must be boolean", channel+"."+key)
			}
			if event.Required && !enabled {
				return nil, fmt.Errorf("required notification preference %q cannot be disabled", channel+"."+key)
			}
			channels[channel][key] = enabled
		}
	}
	return merged, nil
}

func cloneBoolMap(source map[string]bool) map[string]bool {
	copy := make(map[string]bool, len(source))
	for key, value := range source {
		copy[key] = value
	}
	return copy
}

// ========== USER NOTIFICATION ENDPOINTS ==========

// GetUserNotifications returns all notifications for the authenticated user
// GET /{api_version}/users/notifications
func (h *NotificationAPIHandlers) GetUserNotifications(w http.ResponseWriter, r *http.Request) {
	userIDVal, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDVal.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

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

	if limit < 1 || limit > 100 {
		limit = 50
	}

	notifications, err := h.NotificationService.GetUserNotifications(userID, limit, offset)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}

	RespondData(w, r, route.NotificationList{Notifications: notificationResponses(notifications), Limit: limit, Offset: offset, Count: len(notifications)})
}

// GetUserUnreadNotifications returns unread notifications for the authenticated user
// GET /{api_version}/users/notifications/unread
func (h *NotificationAPIHandlers) GetUserUnreadNotifications(w http.ResponseWriter, r *http.Request) {
	userIDVal, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDVal.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	notifications, err := h.NotificationService.GetUserUnreadNotifications(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}

	RespondData(w, r, route.NotificationList{Notifications: notificationResponses(notifications), Count: len(notifications)})
}

// GetUserUnreadCount returns the count of unread notifications
// GET /{api_version}/users/notifications/count
func (h *NotificationAPIHandlers) GetUserUnreadCount(w http.ResponseWriter, r *http.Request) {
	userIDVal, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDVal.(int)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	count, err := h.NotificationService.GetUserUnreadCount(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_get_unread_count"))
		return
	}

	RespondData(w, r, route.NotificationCount{Count: count})
}

// GetUserNotificationStats returns notification statistics
// GET /{api_version}/users/notifications/stats
func (h *NotificationAPIHandlers) GetUserNotificationStats(w http.ResponseWriter, r *http.Request) {
	userIDVal, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDVal.(int)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	stats, err := h.NotificationService.GetUserStatistics(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}

	RespondData(w, r, notificationStatisticsResponse(stats))
}

// MarkUserNotificationRead marks a notification as read
// PATCH /{api_version}/users/notifications/{id}/read
func (h *NotificationAPIHandlers) MarkUserNotificationRead(w http.ResponseWriter, r *http.Request) {
	userIDVal, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDVal.(int)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	notificationID := notificationIDFromRequest(r)
	if notificationID == "" {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}

	err := h.NotificationService.MarkUserNotificationAsRead(notificationID, userID)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.notifications.core.notification_not_found"))
		return
	}

	RespondData(w, r, route.NotificationActionResponse{ID: database.CanonicalNotificationID(notificationID)})
}

// MarkAllUserNotificationsRead marks all notifications as read
// PATCH /{api_version}/users/notifications/read
func (h *NotificationAPIHandlers) MarkAllUserNotificationsRead(w http.ResponseWriter, r *http.Request) {
	userIDVal, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDVal.(int)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	err := h.NotificationService.MarkAllUserNotificationsAsRead(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_mark_notifications_as_read"))
		return
	}

	RespondData(w, r, route.NotificationMessageResponse{Message: "all notifications marked as read"})
}

// DismissUserNotification dismisses a notification
// PATCH /{api_version}/users/notifications/{id}/dismiss
func (h *NotificationAPIHandlers) DismissUserNotification(w http.ResponseWriter, r *http.Request) {
	userIDVal, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDVal.(int)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	notificationID := notificationIDFromRequest(r)
	if notificationID == "" {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}

	err := h.NotificationService.DismissUserNotification(notificationID, userID)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.notifications.core.notification_not_found"))
		return
	}

	RespondData(w, r, route.NotificationActionResponse{ID: database.CanonicalNotificationID(notificationID)})
}

// DeleteUserNotification deletes a notification
// DELETE /{api_version}/users/notifications/{id}
func (h *NotificationAPIHandlers) DeleteUserNotification(w http.ResponseWriter, r *http.Request) {
	userIDVal, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDVal.(int)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	notificationID := notificationIDFromRequest(r)
	if notificationID == "" {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}

	err := h.NotificationService.DeleteUserNotification(notificationID, userID)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.notifications.core.notification_not_found"))
		return
	}

	RespondData(w, r, route.NotificationActionResponse{ID: database.CanonicalNotificationID(notificationID)})
}

// ClearUserNotifications removes all center entries belonging to the caller.
func (h *NotificationAPIHandlers) ClearUserNotifications(w http.ResponseWriter, r *http.Request) {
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
	if h.NotificationService == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	if err := h.NotificationService.DeleteAllUserNotifications(userID); err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_delete_notification"))
		return
	}
	RespondData(w, r, route.NotificationMessageResponse{Message: "notifications cleared"})
}

// GetUserNotificationPreferences returns notification preferences
// GET /{api_version}/users/notifications/preferences
func (h *NotificationAPIHandlers) GetUserNotificationPreferences(w http.ResponseWriter, r *http.Request) {
	userIDVal, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDVal.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	if h.NotificationService == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	prefs, err := h.NotificationService.GetUserEventPreferences(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}

	RespondData(w, r, notificationPreferencesResponse(false, prefs))
}

// UpdateUserNotificationPreferences updates notification preferences
// PATCH /{api_version}/users/notifications/preferences
func (h *NotificationAPIHandlers) UpdateUserNotificationPreferences(w http.ResponseWriter, r *http.Request) {
	userIDVal, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	userID, ok := userIDVal.(int)
	if !ok || userID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	var request route.NotificationPreferencesPatch
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || request.Notifications == nil {
		ValidationFailed(w, r, Translate(r, "errors.common.invalid_request_body"), nil)
		return
	}
	if h.NotificationService == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	current, err := h.NotificationService.GetUserEventPreferences(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}
	updated, err := mergeNotificationPreferences(false, current, request.Notifications)
	if err != nil {
		ValidationFailed(w, r, Translate(r, "errors.invalid_request"), nil)
		return
	}
	err = h.NotificationService.UpdateUserEventPreferences(userID, updated)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_mark_notifications_as_read"))
		return
	}
	resolved, err := h.NotificationService.GetUserEventPreferences(userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}
	RespondData(w, r, notificationPreferencesResponse(false, resolved))
}

// UpdateUserNotificationPreferencesForm saves the no-JavaScript preferences form.
func (h *NotificationAPIHandlers) UpdateUserNotificationPreferencesForm(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil || !middleware.ValidateCSRFRequest(r) {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/settings/notifications", http.StatusSeeOther)
		return
	}
	if h.NotificationService == nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/settings/notifications", http.StatusSeeOther)
		return
	}
	if err := h.NotificationService.UpdateUserEventPreferences(int(user.ID), notificationPreferenceForm(r, false)); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
	} else {
		SetFlash(w, r, "success", "flash.settings_saved")
	}
	http.Redirect(w, r, "/users/settings/notifications", http.StatusSeeOther)
}

// ========== ADMIN NOTIFICATION ENDPOINTS ==========

// GetAdminNotifications returns all notifications for the authenticated admin
// GET /{api_version}/admin/notifications
func (h *NotificationAPIHandlers) GetAdminNotifications(w http.ResponseWriter, r *http.Request) {
	adminID, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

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

	if limit < 1 || limit > 100 {
		limit = 50
	}

	notifications, err := h.NotificationService.GetAdminNotifications(adminID.(int), limit, offset)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}

	RespondData(w, r, route.NotificationList{Notifications: notificationResponses(notifications), Limit: limit, Offset: offset, Count: len(notifications)})
}

// GetAdminUnreadNotifications returns unread notifications for the authenticated admin
// GET /{api_version}/admin/notifications/unread
func (h *NotificationAPIHandlers) GetAdminUnreadNotifications(w http.ResponseWriter, r *http.Request) {
	adminID, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	notifications, err := h.NotificationService.GetAdminUnreadNotifications(adminID.(int))
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}

	RespondData(w, r, route.NotificationList{Notifications: notificationResponses(notifications), Count: len(notifications)})
}

// GetAdminUnreadCount returns the count of unread notifications
// GET /{api_version}/admin/notifications/count
func (h *NotificationAPIHandlers) GetAdminUnreadCount(w http.ResponseWriter, r *http.Request) {
	adminID, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	count, err := h.NotificationService.GetAdminUnreadCount(adminID.(int))
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_get_unread_count"))
		return
	}

	RespondData(w, r, route.NotificationCount{Count: count})
}

// GetAdminNotificationStats returns notification statistics
// GET /{api_version}/admin/notifications/stats
func (h *NotificationAPIHandlers) GetAdminNotificationStats(w http.ResponseWriter, r *http.Request) {
	adminID, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	stats, err := h.NotificationService.GetAdminStatistics(adminID.(int))
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}

	RespondData(w, r, notificationStatisticsResponse(stats))
}

// MarkAdminNotificationRead marks a notification as read
// PATCH /{api_version}/admin/notifications/{id}/read
func (h *NotificationAPIHandlers) MarkAdminNotificationRead(w http.ResponseWriter, r *http.Request) {
	adminID, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	notificationID := notificationIDFromRequest(r)
	if notificationID == "" {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}

	err := h.NotificationService.MarkAdminNotificationAsRead(notificationID, adminID.(int))
	if err != nil {
		NotFound(w, r, Translate(r, "errors.notifications.core.notification_not_found"))
		return
	}

	RespondData(w, r, route.NotificationActionResponse{ID: database.CanonicalNotificationID(notificationID)})
}

// MarkAdminNotificationReadForm handles the no-JavaScript admin notification action.
func (h *NotificationAPIHandlers) MarkAdminNotificationReadForm(w http.ResponseWriter, r *http.Request) {
	redirectTo := adminNotificationFormRedirectTarget(r, "")
	if err := r.ParseForm(); err != nil {
		SetFlash(w, r, "error", "flash.notification_mark_read_failed")
		http.Redirect(w, r, redirectTo, http.StatusSeeOther)
		return
	}
	redirectTo = adminNotificationFormRedirectTarget(r, r.PostForm.Get("redirect_to"))
	adminID := AdminID(r)
	notificationID := chi.URLParam(r, "notification_id")
	if adminID <= 0 || notificationID == "" || h.NotificationService == nil {
		SetFlash(w, r, "error", "flash.notification_mark_read_failed")
		http.Redirect(w, r, adminNotificationFormRedirectTarget(r, ""), http.StatusSeeOther)
		return
	}
	if err := h.NotificationService.MarkAdminNotificationAsRead(notificationID, int(adminID)); err != nil {
		SetFlash(w, r, "error", "flash.notification_mark_read_failed")
		http.Redirect(w, r, adminNotificationFormRedirectTarget(r, ""), http.StatusSeeOther)
		return
	}
	SetFlash(w, r, "success", "flash.notification_marked_read")
	http.Redirect(w, r, redirectTo, http.StatusSeeOther)
}

// MarkAllAdminNotificationsRead marks all notifications as read
// PATCH /{api_version}/admin/notifications/read
func (h *NotificationAPIHandlers) MarkAllAdminNotificationsRead(w http.ResponseWriter, r *http.Request) {
	adminID, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	err := h.NotificationService.MarkAllAdminNotificationsAsRead(adminID.(int))
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_mark_notifications_as_read"))
		return
	}

	RespondData(w, r, route.NotificationMessageResponse{Message: "all notifications marked as read"})
}

// MarkAllAdminNotificationsReadForm handles the no-JavaScript admin form.
func (h *NotificationAPIHandlers) MarkAllAdminNotificationsReadForm(w http.ResponseWriter, r *http.Request) {
	redirectTo := adminNotificationFormRedirectTarget(r, "")
	if err := r.ParseForm(); err != nil {
		SetFlash(w, r, "error", "flash.notifications_mark_read_failed")
		http.Redirect(w, r, redirectTo, http.StatusSeeOther)
		return
	}
	adminID := AdminID(r)
	if adminID <= 0 || h.NotificationService == nil {
		SetFlash(w, r, "error", "flash.notifications_mark_read_failed")
		http.Redirect(w, r, redirectTo, http.StatusSeeOther)
		return
	}
	if err := h.NotificationService.MarkAllAdminNotificationsAsRead(int(adminID)); err != nil {
		SetFlash(w, r, "error", "flash.notifications_mark_read_failed")
		http.Redirect(w, r, redirectTo, http.StatusSeeOther)
		return
	}
	SetFlash(w, r, "success", "flash.notifications_marked_read")
	http.Redirect(w, r, redirectTo, http.StatusSeeOther)
}

func adminNotificationFormRedirectTarget(r *http.Request, candidate string) string {
	if safeCandidate := util.SafeRedirectPath(candidate); safeCandidate != "" {
		return safeCandidate
	}
	fallbackPage := "/"
	if username := AdminUsername(r); username != "" {
		fallbackPage = "/" + url.PathEscape(username) + "/notifications"
	}
	fallback := adminPagePath(r, fallbackPage)
	if safeFallback := util.SafeRedirectPath(fallback); safeFallback != "" {
		return safeFallback
	}
	return "/"
}

func (h *NotificationAPIHandlers) ClearAdminNotificationsAPI(w http.ResponseWriter, r *http.Request) {
	adminID, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	if err := h.NotificationService.DeleteAllAdminNotifications(adminID.(int)); err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_delete_notification"))
		return
	}
	RespondData(w, r, route.NotificationMessageResponse{Message: "notifications cleared"})
}

// DismissAdminNotification dismisses a notification
// PATCH /{api_version}/admin/notifications/{id}/dismiss
func (h *NotificationAPIHandlers) DismissAdminNotification(w http.ResponseWriter, r *http.Request) {
	adminID, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	notificationID := notificationIDFromRequest(r)
	if notificationID == "" {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}

	err := h.NotificationService.DismissAdminNotification(notificationID, adminID.(int))
	if err != nil {
		NotFound(w, r, Translate(r, "errors.notifications.core.notification_not_found"))
		return
	}

	RespondData(w, r, route.NotificationActionResponse{ID: database.CanonicalNotificationID(notificationID)})
}

// DeleteAdminNotification deletes a notification
// DELETE /{api_version}/admin/notifications/{id}
func (h *NotificationAPIHandlers) DeleteAdminNotification(w http.ResponseWriter, r *http.Request) {
	adminID, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	notificationID := notificationIDFromRequest(r)
	if notificationID == "" {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}

	err := h.NotificationService.DeleteAdminNotification(notificationID, adminID.(int))
	if err != nil {
		NotFound(w, r, Translate(r, "errors.notifications.core.notification_not_found"))
		return
	}

	RespondData(w, r, route.NotificationActionResponse{ID: database.CanonicalNotificationID(notificationID)})
}

func (h *NotificationAPIHandlers) ClearAdminNotificationsForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !middleware.ValidateCSRFRequest(r) {
		http.Error(w, Translate(r, "errors.invalid_request"), http.StatusForbidden)
		return
	}
	adminID := AdminID(r)
	if adminID <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	if err := h.NotificationService.DeleteAllAdminNotifications(int(adminID)); err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_delete_notification"))
		return
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	target := "/server/" + cfg.GetAdminPath() + "/" + chi.URLParam(r, "admin_username") + "/notifications"
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// GetAdminNotificationPreferences returns notification preferences
// GET /{api_version}/admin/notifications/preferences
func (h *NotificationAPIHandlers) GetAdminNotificationPreferences(w http.ResponseWriter, r *http.Request) {
	adminID, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	adminIDInt, ok := adminID.(int)
	if !ok || adminIDInt <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	if h.NotificationService == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	prefs, err := h.NotificationService.GetAdminEventPreferences(adminIDInt)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}

	RespondData(w, r, notificationPreferencesResponse(true, prefs))
}

// UpdateAdminNotificationPreferences updates notification preferences
// PATCH /{api_version}/admin/notifications/preferences
func (h *NotificationAPIHandlers) UpdateAdminNotificationPreferences(w http.ResponseWriter, r *http.Request) {
	adminID, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	adminIDInt, ok := adminID.(int)
	if !ok || adminIDInt <= 0 {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	var request route.NotificationPreferencesPatch
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || request.Notifications == nil {
		ValidationFailed(w, r, Translate(r, "errors.common.invalid_request_body"), nil)
		return
	}
	if h.NotificationService == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	current, err := h.NotificationService.GetAdminEventPreferences(adminIDInt)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}
	updated, err := mergeNotificationPreferences(true, current, request.Notifications)
	if err != nil {
		ValidationFailed(w, r, Translate(r, "errors.invalid_request"), nil)
		return
	}
	err = h.NotificationService.UpdateAdminEventPreferences(adminIDInt, updated)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_mark_notifications_as_read"))
		return
	}
	resolved, err := h.NotificationService.GetAdminEventPreferences(adminIDInt)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}
	RespondData(w, r, notificationPreferencesResponse(true, resolved))
}

// SendTestNotification sends a test notification to the authenticated admin
// POST /{api_version}/admin/notifications/send
func (h *NotificationAPIHandlers) SendTestNotification(w http.ResponseWriter, r *http.Request) {
	adminID, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	var req struct {
		Type    model.NotificationType    `json:"type"`
		Display model.NotificationDisplay `json:"display"`
		Title   string                    `json:"title"`
		Message string                    `json:"message"`
		Action  *model.NotificationAction `json:"action,omitempty"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		BadRequest(w, r, Translate(r, "errors.notifications.channels.invalid_request"))
		return
	}

	if req.Type == "" || req.Display == "" || req.Title == "" || req.Message == "" {
		BadRequest(w, r, Translate(r, "errors.notifications.channels.invalid_request"))
		return
	}

	// Validate notification type
	validTypes := map[model.NotificationType]bool{
		model.NotificationTypeSuccess:  true,
		model.NotificationTypeInfo:     true,
		model.NotificationTypeWarning:  true,
		model.NotificationTypeError:    true,
		model.NotificationTypeSecurity: true,
	}
	if !validTypes[req.Type] {
		BadRequest(w, r, Translate(r, "errors.notifications.channels.invalid_request"))
		return
	}

	// Validate display type
	validDisplays := map[model.NotificationDisplay]bool{
		model.NotificationDisplayToast:  true,
		model.NotificationDisplayBanner: true,
		model.NotificationDisplayCenter: true,
	}
	if !validDisplays[req.Display] {
		BadRequest(w, r, Translate(r, "errors.notifications.channels.invalid_request"))
		return
	}

	// Send test notification
	notification, err := h.NotificationService.SendAdminNotification(
		adminID.(int),
		req.Type,
		req.Display,
		req.Title,
		req.Message,
		req.Action,
	)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.channels.test_notification_failed"))
		return
	}

	RespondCreated(w, r, "test notification sent successfully", "", map[string]interface{}{
		"notification": notification,
	})
}

// ========== WEBSOCKET ENDPOINT ==========

// HandleWebSocketConnection handles WebSocket connections for real-time notifications
// GET /ws/notifications
func (h *NotificationAPIHandlers) HandleWebSocketConnection(w http.ResponseWriter, r *http.Request) {
	// Check if user or admin is authenticated
	userIDRaw, userExists := reqctx.GetValue(r.Context(), "user_id")
	adminIDRaw, adminExists := reqctx.GetValue(r.Context(), "admin_id")

	if !userExists && !adminExists {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	// Upgrade HTTP connection to WebSocket
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}

	// Create WebSocket client
	var client *service.WebSocketClient
	if userExists {
		userIDInt, ok := userIDRaw.(int)
		if !ok {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
			return
		}
		client = &service.WebSocketClient{
			ID:       fmt.Sprintf("user-%d", userIDInt),
			Conn:     conn,
			Hub:      h.WSHub,
			Send:     make(chan []byte, 256),
			UserID:   &userIDInt,
			LastPing: time.Now(),
		}
	} else {
		adminIDInt, ok := adminIDRaw.(int)
		if !ok {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
			return
		}
		client = &service.WebSocketClient{
			ID:       fmt.Sprintf("admin-%d", adminIDInt),
			Conn:     conn,
			Hub:      h.WSHub,
			Send:     make(chan []byte, 256),
			AdminID:  &adminIDInt,
			LastPing: time.Now(),
		}
	}

	// Register client with hub
	h.WSHub.RegisterClient(client)

	// Start read and write pumps
	go client.WritePump()
	go client.ReadPump()
}

// HandleSameOriginWebSocketConnection requires a browser Origin header that
// matches this server before upgrading an authenticated page connection.
func (h *NotificationAPIHandlers) HandleSameOriginWebSocketConnection(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.Header.Get("Origin")) == "" || !CheckContactOrigin(r, util.BuildURL(r, "")) {
		Forbidden(w, r, "cross-origin WebSocket connection rejected")
		return
	}
	h.HandleWebSocketConnection(w, r)
}

// ========== METHOD ALIASES FOR BACKWARDS COMPATIBILITY ==========

// GetUserStats is an alias for GetUserNotificationStats
func (h *NotificationAPIHandlers) GetUserStats(w http.ResponseWriter, r *http.Request) {
	h.GetUserNotificationStats(w, r)
}

// GetUserPreferences is an alias for GetUserNotificationPreferences
func (h *NotificationAPIHandlers) GetUserPreferences(w http.ResponseWriter, r *http.Request) {
	h.GetUserNotificationPreferences(w, r)
}

// UpdateUserPreferences is an alias for UpdateUserNotificationPreferences
func (h *NotificationAPIHandlers) UpdateUserPreferences(w http.ResponseWriter, r *http.Request) {
	h.UpdateUserNotificationPreferences(w, r)
}

// GetAdminStats is an alias for GetAdminNotificationStats
func (h *NotificationAPIHandlers) GetAdminStats(w http.ResponseWriter, r *http.Request) {
	h.GetAdminNotificationStats(w, r)
}

// GetAdminPreferences is an alias for GetAdminNotificationPreferences
func (h *NotificationAPIHandlers) GetAdminPreferences(w http.ResponseWriter, r *http.Request) {
	h.GetAdminNotificationPreferences(w, r)
}

// UpdateAdminPreferences is an alias for UpdateAdminNotificationPreferences
func (h *NotificationAPIHandlers) UpdateAdminPreferences(w http.ResponseWriter, r *http.Request) {
	h.UpdateAdminNotificationPreferences(w, r)
}
