package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/util"

	"github.com/go-chi/chi/v5"
)

// NotificationHandler serves the user notification center. DB must be the
// users database handle (database.GetUsersStore() / DualDB.Users): the
// user_notifications table this handler reads lives in database.UsersSchema,
// not database.ServerSchema.
type NotificationHandler struct {
	DB *database.Store
}

// defaultNotificationPageSize is the page size used when the request omits
// "limit" or asks for a value outside the accepted range.
const defaultNotificationPageSize = 20

// maxNotificationPageSize caps how many rows one page may request, so a
// hostile "limit" cannot turn a listing into a full-table read.
const maxNotificationPageSize = 100

// Notification is the API projection of one user_notifications row. The
// primary key is a ULID string, not an integer, and the optional link is
// carried inside the table's action_json column rather than a "link" column.
type Notification struct {
	ID        string    `json:"id"`
	UserID    int       `json:"user_id"`
	Type      string    `json:"type"`
	Display   string    `json:"display"`
	Title     string    `json:"title"`
	Message   string    `json:"message"`
	Link      string    `json:"link,omitempty"`
	Read      bool      `json:"read"`
	Dismissed bool      `json:"dismissed"`
	CreatedAt time.Time `json:"created_at"`
}

// notificationColumns is the explicit column list every read in this file
// selects, in scan order. Naming the columns keeps the scan stable if the
// table gains columns later.
const notificationRecordColumns = "user_id, type, display, title, message, action_json, read, dismissed, created_at"

// unreadNotificationPredicate narrows a user-scoped query to notifications
// that still need the user's attention. A dismissed notification is no longer
// "unread" anywhere else in the app (see model.UserNotificationModel.GetUnread),
// so both the unread listing filter and the unread count exclude dismissed rows.
const unreadNotificationPredicate = " AND read = 0 AND dismissed = 0"

// authedUserID returns the authenticated user's id from context. Unlike
// reqctx.GetInt, which silently returns 0 when the key is absent, this
// reports whether a valid caller was actually authenticated so handlers can
// reject unauthenticated requests instead of silently scoping them to
// user_id=0.
func authedUserID(r *http.Request) (int, bool) {
	val, exists := reqctx.GetValue(r.Context(), "user_id")
	if !exists {
		return 0, false
	}
	id, ok := val.(int)
	if !ok {
		return 0, false
	}
	return id, true
}

// notificationLinkFromAction extracts the action URL stored in action_json.
// A NULL, empty or unparseable payload yields an empty link rather than an
// error: a malformed action must not hide the notification itself.
func notificationLinkFromAction(actionJSON sql.NullString) string {
	if !actionJSON.Valid || actionJSON.String == "" {
		return ""
	}

	var action model.NotificationAction
	if err := json.Unmarshal([]byte(actionJSON.String), &action); err != nil {
		return ""
	}

	return action.URL
}

// scanNotification reads one user_notifications row in notificationColumns
// order. created_at is scanned untyped and parsed with dbtime so rows written
// in the canonical UTC layout and rows written by an older local-zone writer
// both resolve to the same absolute instant.
func scanNotification(scan func(dest ...interface{}) error) (Notification, error) {
	var n Notification
	var actionJSON sql.NullString
	var storedCreatedAt interface{}

	err := scan(&n.ID, &n.UserID, &n.Type, &n.Display, &n.Title, &n.Message,
		&actionJSON, &n.Read, &n.Dismissed, &storedCreatedAt)
	if err != nil {
		return Notification{}, err
	}
	n.ID = database.CanonicalNotificationID(n.ID)

	n.Link = notificationLinkFromAction(actionJSON)
	if parsed, ok := dbtime.ParseStoredTimestamp(storedCreatedAt); ok {
		n.CreatedAt = parsed
	}

	return n, nil
}

// ListNotifications returns all notifications for the current user
func (h *NotificationHandler) ListNotifications(w http.ResponseWriter, r *http.Request) {
	userID, ok := authedUserID(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	// Get pagination params. Both values are clamped: a non-numeric, zero or
	// negative "limit" would otherwise reach SQLite as LIMIT -1 (no limit at
	// all) and a page below 1 would produce a negative OFFSET.
	pageParam := r.URL.Query().Get("page")
	if pageParam == "" {
		pageParam = "1"
	}
	page, _ := strconv.Atoi(pageParam)
	if page < 1 {
		page = 1
	}
	limitParam := r.URL.Query().Get("limit")
	if limitParam == "" {
		limitParam = strconv.Itoa(defaultNotificationPageSize)
	}
	limit, _ := strconv.Atoi(limitParam)
	if limit < 1 || limit > maxNotificationPageSize {
		limit = defaultNotificationPageSize
	}
	offset := (page - 1) * limit

	// Get unread filter
	unreadParam := r.URL.Query().Get("unread")
	if unreadParam == "" {
		unreadParam = "false"
	}
	unreadOnly := unreadParam == "true"

	// Build query
	idColumn, _, err := database.NotificationIDColumn(h.DB, "user_notifications")
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}
	query := "SELECT " + idColumn + ", " + notificationRecordColumns + " FROM user_notifications WHERE user_id = ?"
	args := []interface{}{userID}

	if unreadOnly {
		query += unreadNotificationPredicate
	}

	query += " ORDER BY created_at DESC LIMIT ? OFFSET ?"
	args = append(args, limit, offset)

	rows, err := database.QueryContext(context.Background(), h.DB, database.TimeoutSimpleSelect, query, args...)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close notification listing rows: %v", err)
		}
	}()

	notifications := []Notification{}
	for rows.Next() {
		n, scanErr := scanNotification(rows.Scan)
		if scanErr != nil {
			InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
			return
		}

		notifications = append(notifications, n)
	}
	if err := rows.Err(); err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}

	// Get total count
	var total int
	countQuery := "SELECT COUNT(*) FROM user_notifications WHERE user_id = ?"
	countArgs := []interface{}{userID}
	if unreadOnly {
		countQuery += unreadNotificationPredicate
	}
	if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, countQuery, countArgs...).Scan(&total); err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"notifications": notifications,
		"total":         total,
		"page":          page,
		"limit":         limit,
	})
}

// GetUnreadCount returns the count of unread notifications
func (h *NotificationHandler) GetUnreadCount(w http.ResponseWriter, r *http.Request) {
	userID, ok := authedUserID(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	var count int
	err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
		"SELECT COUNT(*) FROM user_notifications WHERE user_id = ?"+unreadNotificationPredicate, userID).Scan(&count)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_get_unread_count"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"unread_count": count,
	})
}

// MarkAsRead marks a notification as read
func (h *NotificationHandler) MarkAsRead(w http.ResponseWriter, r *http.Request) {
	userID, ok := authedUserID(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	notificationID := chi.URLParam(r, "id")

	// Verify ownership
	idColumn, usesPublicID, err := database.NotificationIDColumn(h.DB, "user_notifications")
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_mark_notification_as_read"))
		return
	}
	primaryID, legacyID := database.NotificationStorageIDs(notificationID, usesPublicID)
	var ownerID int
	err = database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
		"SELECT user_id FROM user_notifications WHERE "+idColumn+" IN (?, ?)", primaryID, legacyID).Scan(&ownerID)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.notifications.core.notification_not_found"))
		return
	}

	if ownerID != userID {
		Forbidden(w, r, Translate(r, "errors.locations.access_denied"))
		return
	}

	// Mark as read. user_id is repeated in the WHERE clause so the write stays
	// scoped to the owner even if the row changed between the check above and
	// this statement.
	_, err = database.ExecContext(context.Background(), h.DB, database.TimeoutWrite,
		"UPDATE user_notifications SET read = 1 WHERE "+idColumn+" IN (?, ?) AND user_id = ?", primaryID, legacyID, userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_mark_notification_as_read"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

// MarkAllAsRead marks all notifications as read for the current user
func (h *NotificationHandler) MarkAllAsRead(w http.ResponseWriter, r *http.Request) {
	userID, ok := authedUserID(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}

	_, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite,
		"UPDATE user_notifications SET read = 1 WHERE user_id = ? AND read = 0", userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_mark_notifications_as_read"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

// DeleteNotification deletes a notification
func (h *NotificationHandler) DeleteNotification(w http.ResponseWriter, r *http.Request) {
	userID, ok := authedUserID(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	notificationID := chi.URLParam(r, "id")

	// Verify ownership
	idColumn, usesPublicID, err := database.NotificationIDColumn(h.DB, "user_notifications")
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_delete_notification"))
		return
	}
	primaryID, legacyID := database.NotificationStorageIDs(notificationID, usesPublicID)
	var ownerID int
	err = database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
		"SELECT user_id FROM user_notifications WHERE "+idColumn+" IN (?, ?)", primaryID, legacyID).Scan(&ownerID)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.notifications.core.notification_not_found"))
		return
	}

	if ownerID != userID {
		Forbidden(w, r, Translate(r, "errors.locations.access_denied"))
		return
	}

	// Delete, scoped to the owner for the same reason as MarkAsRead.
	_, err = database.ExecContext(context.Background(), h.DB, database.TimeoutWrite,
		"DELETE FROM user_notifications WHERE "+idColumn+" IN (?, ?) AND user_id = ?", primaryID, legacyID, userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_delete_notification"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

// MarkAsReadForm handles the no-JavaScript notification read action.
func (h *NotificationHandler) MarkAsReadForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		BadRequest(w, r, Translate(r, "errors.user.notifications.notification_id_required"))
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		RespondError(w, r, http.StatusForbidden, ErrForbidden, "CSRF validation failed")
		return
	}
	userID, ok := authedUserID(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	notificationID := notificationIDFromRequest(r)
	if notificationID == "" {
		BadRequest(w, r, Translate(r, "errors.user.notifications.notification_id_required"))
		return
	}
	idColumn, usesPublicID, err := database.NotificationIDColumn(h.DB, "user_notifications")
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_mark_notification_as_read"))
		return
	}
	primaryID, legacyID := database.NotificationStorageIDs(notificationID, usesPublicID)
	result, err := database.ExecContext(r.Context(), h.DB, database.TimeoutWrite,
		"UPDATE user_notifications SET read = 1 WHERE "+idColumn+" IN (?, ?) AND user_id = ?", primaryID, legacyID, userID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_mark_notification_as_read"))
		return
	}
	if affected, err := result.RowsAffected(); err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_mark_notification_as_read"))
		return
	} else if affected == 0 {
		NotFound(w, r, Translate(r, "errors.notifications.core.notification_not_found"))
		return
	}
	h.redirectNotificationsForm(w, r, r.PostForm.Get("redirect_to"))
}

// MarkAllAsReadForm handles the no-JavaScript mark-all-read action.
func (h *NotificationHandler) MarkAllAsReadForm(w http.ResponseWriter, r *http.Request) {
	if !middleware.ValidateCSRFRequest(r) {
		RespondError(w, r, http.StatusForbidden, ErrForbidden, "CSRF validation failed")
		return
	}
	userID, ok := authedUserID(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	if _, err := database.ExecContext(r.Context(), h.DB, database.TimeoutWrite,
		"UPDATE user_notifications SET read = 1 WHERE user_id = ? AND read = 0", userID); err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_mark_notifications_as_read"))
		return
	}
	h.redirectNotificationsForm(w, r, "")
}

// ClearAllForm clears the signed-in user's notification center only.
func (h *NotificationHandler) ClearAllForm(w http.ResponseWriter, r *http.Request) {
	if !middleware.ValidateCSRFRequest(r) {
		RespondError(w, r, http.StatusForbidden, ErrForbidden, "CSRF validation failed")
		return
	}
	userID, ok := authedUserID(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.notifications.core.unauthorized"))
		return
	}
	if _, err := database.ExecContext(r.Context(), h.DB, database.TimeoutWrite,
		"DELETE FROM user_notifications WHERE user_id = ?", userID); err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_delete_notification"))
		return
	}
	h.redirectNotificationsForm(w, r, "")
}

func notificationIDFromRequest(r *http.Request) string {
	if id := chi.URLParam(r, "notification_id"); id != "" {
		return id
	}
	return chi.URLParam(r, "id")
}

func (h *NotificationHandler) redirectNotificationsForm(w http.ResponseWriter, r *http.Request, candidate string) {
	destination := "/users/notifications"
	if r.URL.Query().Get("unread") == "true" {
		destination += "?unread=true"
	}
	if safeCandidate := util.SafeRedirectPath(candidate); safeCandidate != "" {
		destination = safeCandidate
	}
	http.Redirect(w, r, destination, http.StatusSeeOther)
}

// isValidNotificationType reports whether notifType is one of the five values
// the user_notifications.type CHECK constraint accepts. Writing anything else
// aborts the INSERT at the database level, so it is rejected here first.
func isValidNotificationType(notifType string) bool {
	switch model.NotificationType(notifType) {
	case model.NotificationTypeSuccess,
		model.NotificationTypeInfo,
		model.NotificationTypeWarning,
		model.NotificationTypeError,
		model.NotificationTypeSecurity:
		return true
	}

	return false
}

// CreateNotification creates a new notification (internal use).
// The insert itself is delegated to model.UserNotificationModel.Create, which
// owns the canonical row shape for this table: a generated ULID primary key,
// a CHECK-valid display value, a canonical UTC created_at and a 30-day
// expires_at. link is stored inside action_json, the only column the real
// table has for one; the caller-supplied title doubles as the action label so
// no untranslated string is invented here.
func (h *NotificationHandler) CreateNotification(userID int, notifType, title, message, link string) error {
	if !isValidNotificationType(notifType) {
		return fmt.Errorf("invalid notification type %q", notifType)
	}

	var action *model.NotificationAction
	if link != "" {
		action = &model.NotificationAction{Label: title, URL: link}
	}

	notificationModel := &model.UserNotificationModel{Store: h.DB}
	_, err := notificationModel.CreateUserNotification(userID, model.NotificationType(notifType),
		model.NotificationDisplayToast, title, message, action)

	return err
}

// ShowNotificationsPage renders the notifications page
func (h *NotificationHandler) ShowNotificationsPage(w http.ResponseWriter, r *http.Request) {
	userID, ok := authedUserID(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	page, limit := notificationPageQuery(r)
	unreadOnly := r.URL.Query().Get("unread") == "true"
	userNotificationModel := &model.UserNotificationModel{Store: h.DB}
	var records []*model.Notification
	var total int
	var err error
	if unreadOnly {
		records, err = userNotificationModel.GetUnread(userID)
		if err == nil {
			total = len(records)
			start := (page - 1) * limit
			if start >= total {
				records = nil
			} else {
				end := start + limit
				if end > total {
					end = total
				}
				records = records[start:end]
			}
		}
	} else {
		var stats *model.NotificationStatistics
		stats, err = userNotificationModel.GetStatistics(userID)
		if err == nil {
			total = stats.Total
			records, err = userNotificationModel.GetByUserID(userID, limit, (page-1)*limit)
		}
	}
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
		return
	}
	notifications := make([]Notification, 0, limit)
	for _, record := range records {
		var recordUserID int
		if record.UserID != nil {
			recordUserID = *record.UserID
		}
		item := Notification{
			ID: record.ID, UserID: recordUserID, Type: string(record.Type), Display: string(record.Display),
			Title: record.Title, Message: record.Message, Read: record.Read, Dismissed: record.Dismissed, CreatedAt: record.CreatedAt,
		}
		if record.Action != nil {
			item.Link = safeNotificationLink(record.Action.URL)
		}
		notifications = append(notifications, item)
	}
	userRole := reqctx.GetString(r.Context(), "user_role")
	NegotiateResponse(w, r, "page/notifications.tmpl", map[string]interface{}{
		"IsAdmin":       userRole == "admin",
		"title":         Translate(r, "notifications.notifications_page_title"),
		"page":          "notifications",
		"notifications": notifications,
		"total":         total,
		"page_number":   page,
		"page_size":     limit,
		"unread_only":   unreadOnly,
		"has_previous":  page > 1,
		"has_next":      page*limit < total,
	})
}

func notificationPageQuery(r *http.Request) (int, int) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > maxNotificationPageSize {
		limit = defaultNotificationPageSize
	}
	return page, limit
}

func safeNotificationLink(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" || strings.ContainsAny(value, "\\\r\n") {
		return ""
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return ""
	}
	if parsed.IsAbs() {
		if (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" {
			return value
		}
		return ""
	}
	if strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "//") {
		return value
	}
	return ""
}
