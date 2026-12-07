package service

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
)

// NotificationService handles all notification operations
type NotificationService struct {
	UserDB   *database.Store
	ServerDB *database.Store
	WSHub    *WebSocketHub

	// Models
	UserNotif  *model.UserNotificationModel
	AdminNotif *model.AdminNotificationModel
	Prefs      *model.NotificationPreferencesModel
}

// NewNotificationService creates a new notification service
func NewNotificationService(userDB, serverDB *database.Store, wsHub *WebSocketHub) *NotificationService {
	return &NotificationService{
		UserDB:   userDB,
		ServerDB: serverDB,
		WSHub:    wsHub,
		UserNotif: &model.UserNotificationModel{
			Store: userDB,
		},
		AdminNotif: &model.AdminNotificationModel{
			Store: userDB,
		},
		Prefs: &model.NotificationPreferencesModel{
			UserStore: userDB,
		},
	}
}

// SendUserNotification sends a notification to a user
func (s *NotificationService) SendUserNotification(userID int, notifType model.NotificationType, display model.NotificationDisplay, title, message string, action *model.NotificationAction) (*model.Notification, error) {
	// Get user preferences
	prefs, err := s.Prefs.GetUserPreferences(userID)
	if err != nil {
		log.Printf("Error getting user preferences: %v (using defaults)", err)
	}

	// Check if notification type is enabled
	if prefs != nil {
		if !s.shouldSendNotification(display, prefs.EnableToast, prefs.EnableBanner, prefs.EnableCenter) {
			log.Printf("Notification not sent to user %d: display type %s disabled", userID, display)
			return nil, fmt.Errorf("notification display type disabled")
		}
	}

	// Create notification
	notif, err := s.UserNotif.CreateUserNotification(userID, notifType, display, title, message, action)
	if err != nil {
		return nil, fmt.Errorf("failed to create user notification: %w", err)
	}

	// Send via WebSocket if user is online
	if s.WSHub.IsUserConnected(userID) {
		s.WSHub.BroadcastToUser(userID, notif)
		log.Printf("Notification sent to user %d via WebSocket: %s", userID, notif.ID)
	} else {
		log.Printf("User %d offline, notification %s saved for later", userID, notif.ID)
	}

	// Enforce 100 notification limit per user
	go func() {
		deleted, err := s.UserNotif.EnforceLimit(userID, 100)
		if err != nil {
			log.Printf("Error enforcing user notification limit: %v", err)
		} else if deleted > 0 {
			log.Printf("Deleted %d old notifications for user %d", deleted, userID)
		}
	}()

	return notif, nil
}

// SendAdminNotification sends a notification to an admin
func (s *NotificationService) SendAdminNotification(adminID int, notifType model.NotificationType, display model.NotificationDisplay, title, message string, action *model.NotificationAction) (*model.Notification, error) {
	// Get admin preferences
	prefs, err := s.Prefs.GetAdminPreferences(adminID)
	if err != nil {
		log.Printf("Error getting admin preferences: %v (using defaults)", err)
	}

	// Check if notification type is enabled
	if prefs != nil {
		if !s.shouldSendNotification(display, prefs.EnableToast, prefs.EnableBanner, prefs.EnableCenter) {
			log.Printf("Notification not sent to admin %d: display type %s disabled", adminID, display)
			return nil, fmt.Errorf("notification display type disabled")
		}
	}

	// Create notification
	notif, err := s.AdminNotif.CreateAdminNotification(adminID, notifType, display, title, message, action)
	if err != nil {
		return nil, fmt.Errorf("failed to create admin notification: %w", err)
	}

	// Send via WebSocket if admin is online
	if s.WSHub.IsAdminConnected(adminID) {
		s.WSHub.BroadcastToAdmin(adminID, notif)
		log.Printf("Notification sent to admin %d via WebSocket: %s", adminID, notif.ID)
	} else {
		log.Printf("Admin %d offline, notification %s saved for later", adminID, notif.ID)
	}

	// Enforce 100 notification limit per admin
	go func() {
		deleted, err := s.AdminNotif.EnforceLimit(adminID, 100)
		if err != nil {
			log.Printf("Error enforcing admin notification limit: %v", err)
		} else if deleted > 0 {
			log.Printf("Deleted %d old notifications for admin %d", deleted, adminID)
		}
	}()

	return notif, nil
}

// SendSuccessToUser sends a success notification to a user
func (s *NotificationService) SendSuccessToUser(userID int, title, message string) (*model.Notification, error) {
	return s.SendUserNotification(userID, model.NotificationTypeSuccess, model.NotificationDisplayToast, title, message, nil)
}

// SendInfoToUser sends an info notification to a user
func (s *NotificationService) SendInfoToUser(userID int, title, message string) (*model.Notification, error) {
	return s.SendUserNotification(userID, model.NotificationTypeInfo, model.NotificationDisplayToast, title, message, nil)
}

// SendWarningToUser sends a warning notification to a user
func (s *NotificationService) SendWarningToUser(userID int, title, message string) (*model.Notification, error) {
	return s.SendUserNotification(userID, model.NotificationTypeWarning, model.NotificationDisplayToast, title, message, nil)
}

// SendErrorToUser sends an error notification to a user
func (s *NotificationService) SendErrorToUser(userID int, title, message string) (*model.Notification, error) {
	return s.SendUserNotification(userID, model.NotificationTypeError, model.NotificationDisplayToast, title, message, nil)
}

// SendSecurityToUser sends a security notification to a user
func (s *NotificationService) SendSecurityToUser(userID int, title, message string) (*model.Notification, error) {
	return s.SendUserNotification(userID, model.NotificationTypeSecurity, model.NotificationDisplayBanner, title, message, nil)
}

// SendSuccessToAdmin sends a success notification to an admin
func (s *NotificationService) SendSuccessToAdmin(adminID int, title, message string) (*model.Notification, error) {
	return s.SendAdminNotification(adminID, model.NotificationTypeSuccess, model.NotificationDisplayToast, title, message, nil)
}

// SendInfoToAdmin sends an info notification to an admin
func (s *NotificationService) SendInfoToAdmin(adminID int, title, message string) (*model.Notification, error) {
	return s.SendAdminNotification(adminID, model.NotificationTypeInfo, model.NotificationDisplayToast, title, message, nil)
}

// SendWarningToAdmin sends a warning notification to an admin
func (s *NotificationService) SendWarningToAdmin(adminID int, title, message string) (*model.Notification, error) {
	return s.SendAdminNotification(adminID, model.NotificationTypeWarning, model.NotificationDisplayToast, title, message, nil)
}

// SendErrorToAdmin sends an error notification to an admin
func (s *NotificationService) SendErrorToAdmin(adminID int, title, message string) (*model.Notification, error) {
	return s.SendAdminNotification(adminID, model.NotificationTypeError, model.NotificationDisplayToast, title, message, nil)
}

// SendSecurityToAdmin sends a security notification to an admin
func (s *NotificationService) SendSecurityToAdmin(adminID int, title, message string) (*model.Notification, error) {
	return s.SendAdminNotification(adminID, model.NotificationTypeSecurity, model.NotificationDisplayBanner, title, message, nil)
}

// GetUserNotifications retrieves notifications for a user with pagination
func (s *NotificationService) GetUserNotifications(userID int, limit, offset int) ([]*model.Notification, error) {
	return s.UserNotif.GetByUserID(userID, limit, offset)
}

// GetAdminNotifications retrieves notifications for an admin with pagination
func (s *NotificationService) GetAdminNotifications(adminID int, limit, offset int) ([]*model.Notification, error) {
	return s.AdminNotif.GetByAdminID(adminID, limit, offset)
}

// GetUserUnreadNotifications retrieves unread notifications for a user
func (s *NotificationService) GetUserUnreadNotifications(userID int) ([]*model.Notification, error) {
	return s.UserNotif.GetUnread(userID)
}

// GetAdminUnreadNotifications retrieves unread notifications for an admin
func (s *NotificationService) GetAdminUnreadNotifications(adminID int) ([]*model.Notification, error) {
	return s.AdminNotif.GetUnread(adminID)
}

// GetUserUnreadCount returns the count of unread notifications for a user
func (s *NotificationService) GetUserUnreadCount(userID int) (int, error) {
	return s.UserNotif.GetUnreadCount(userID)
}

// GetAdminUnreadCount returns the count of unread notifications for an admin
func (s *NotificationService) GetAdminUnreadCount(adminID int) (int, error) {
	return s.AdminNotif.GetUnreadCount(adminID)
}

// MarkUserNotificationAsRead marks a user notification as read
func (s *NotificationService) MarkUserNotificationAsRead(notifID string, userID int) error {
	return s.UserNotif.MarkAsRead(notifID, userID)
}

// MarkAdminNotificationAsRead marks an admin notification as read
func (s *NotificationService) MarkAdminNotificationAsRead(notifID string, adminID int) error {
	return s.AdminNotif.MarkAsRead(notifID, adminID)
}

// MarkAllUserNotificationsAsRead marks all user notifications as read
func (s *NotificationService) MarkAllUserNotificationsAsRead(userID int) error {
	return s.UserNotif.MarkAllAsRead(userID)
}

// MarkAllAdminNotificationsAsRead marks all admin notifications as read
func (s *NotificationService) MarkAllAdminNotificationsAsRead(adminID int) error {
	return s.AdminNotif.MarkAllAsRead(adminID)
}

// DismissUserNotification dismisses a user notification
func (s *NotificationService) DismissUserNotification(notifID string, userID int) error {
	return s.UserNotif.Dismiss(notifID, userID)
}

// DismissAdminNotification dismisses an admin notification
func (s *NotificationService) DismissAdminNotification(notifID string, adminID int) error {
	return s.AdminNotif.Dismiss(notifID, adminID)
}

// DeleteUserNotification deletes a user notification
func (s *NotificationService) DeleteUserNotification(notifID string, userID int) error {
	return s.UserNotif.DeleteUserNotification(notifID, userID)
}

// DeleteAllUserNotifications clears only the given user's notification center.
func (s *NotificationService) DeleteAllUserNotifications(userID int) error {
	if s == nil || s.UserNotif == nil {
		return errors.New("user notification model is unavailable")
	}
	return s.UserNotif.DeleteAllForUser(userID)
}

// DeleteAdminNotification deletes an admin notification
func (s *NotificationService) DeleteAdminNotification(notifID string, adminID int) error {
	return s.AdminNotif.DeleteAdminNotification(notifID, adminID)
}

func (s *NotificationService) DeleteAllAdminNotifications(adminID int) error {
	if s == nil || s.AdminNotif == nil {
		return errors.New("admin notification model is unavailable")
	}
	return s.AdminNotif.DeleteAllForAdmin(adminID)
}

// GetUserStatistics returns notification statistics for a user
func (s *NotificationService) GetUserStatistics(userID int) (*model.NotificationStatistics, error) {
	return s.UserNotif.GetStatistics(userID)
}

// GetAdminStatistics returns notification statistics for an admin
func (s *NotificationService) GetAdminStatistics(adminID int) (*model.NotificationStatistics, error) {
	return s.AdminNotif.GetStatistics(adminID)
}

// GetUserPreferences retrieves notification preferences for a user
func (s *NotificationService) GetUserPreferences(userID int) (*model.NotificationPreferences, error) {
	return s.Prefs.GetUserPreferences(userID)
}

// GetAdminPreferences retrieves notification preferences for an admin
func (s *NotificationService) GetAdminPreferences(adminID int) (*model.NotificationPreferences, error) {
	return s.Prefs.GetAdminPreferences(adminID)
}

// UpdateUserPreferences updates notification preferences for a user
func (s *NotificationService) UpdateUserPreferences(userID int, prefs *model.NotificationPreferences) error {
	return s.Prefs.UpdateUserPreferences(userID, prefs)
}

// UpdateAdminPreferences updates notification preferences for an admin
func (s *NotificationService) UpdateAdminPreferences(adminID int, prefs *model.NotificationPreferences) error {
	return s.Prefs.UpdateAdminPreferences(adminID, prefs)
}

func (s *NotificationService) GetUserEventPreferences(userID int) (*model.NotificationEventPreferences, error) {
	if s == nil || s.Prefs == nil {
		return nil, errors.New("notification preferences model is unavailable")
	}
	return s.Prefs.GetUserEventPreferences(userID)
}

func (s *NotificationService) UpdateUserEventPreferences(userID int, prefs *model.NotificationEventPreferences) error {
	if s == nil || s.Prefs == nil {
		return errors.New("notification preferences model is unavailable")
	}
	return s.Prefs.UpdateUserEventPreferences(userID, prefs)
}

func (s *NotificationService) GetAdminEventPreferences(adminID int) (*model.NotificationEventPreferences, error) {
	if s == nil || s.Prefs == nil {
		return nil, errors.New("notification preferences model is unavailable")
	}
	return s.Prefs.GetAdminEventPreferences(adminID)
}

func (s *NotificationService) UpdateAdminEventPreferences(adminID int, prefs *model.NotificationEventPreferences) error {
	if s == nil || s.Prefs == nil {
		return errors.New("notification preferences model is unavailable")
	}
	return s.Prefs.UpdateAdminEventPreferences(adminID, prefs)
}

// CleanupExpired deletes all expired notifications (called by scheduler)
func (s *NotificationService) CleanupExpired() error {
	// Cleanup user notifications
	userDeleted, err := s.UserNotif.CleanupExpired()
	if err != nil {
		log.Printf("Error cleaning up expired user notifications: %v", err)
		return err
	}
	if userDeleted > 0 {
		log.Printf("Cleaned up %d expired user notifications", userDeleted)
	}

	// Cleanup admin notifications
	adminDeleted, err := s.AdminNotif.CleanupExpired()
	if err != nil {
		log.Printf("Error cleaning up expired admin notifications: %v", err)
		return err
	}
	if adminDeleted > 0 {
		log.Printf("Cleaned up %d expired admin notifications", adminDeleted)
	}

	totalDeleted := userDeleted + adminDeleted
	if totalDeleted > 0 {
		log.Printf("Total expired notifications cleaned up: %d", totalDeleted)
	}

	return nil
}

// EnforceLimits enforces the 100 notification limit for all users and admins
func (s *NotificationService) EnforceLimits() error {
	if s == nil || s.UserNotif == nil || s.AdminNotif == nil {
		return fmt.Errorf("notification models are unavailable")
	}
	if err := enforceNotificationModelLimits(s.UserNotif.Store, "user_notifications", "user_id", s.UserNotif.EnforceLimit); err != nil {
		return fmt.Errorf("enforce user notification limits: %w", err)
	}
	if err := enforceNotificationModelLimits(s.AdminNotif.Store, "admin_notifications", "admin_id", s.AdminNotif.EnforceLimit); err != nil {
		return fmt.Errorf("enforce admin notification limits: %w", err)
	}
	log.Println("Notification limit enforcement task completed")
	return nil
}

func enforceNotificationModelLimits(store *database.Store, table, recipientColumn string, enforce func(int, int) (int64, error)) error {
	if store == nil {
		return fmt.Errorf("notification database is unavailable")
	}
	rows, err := database.QueryContext(context.Background(), store, database.TimeoutSimpleSelect,
		"SELECT DISTINCT "+recipientColumn+" FROM "+table)
	if err != nil {
		return err
	}
	recipients := make([]int, 0)
	for rows.Next() {
		var recipientID int
		if err := rows.Scan(&recipientID); err != nil {
			return errors.Join(err, rows.Close())
		}
		recipients = append(recipients, recipientID)
	}
	if err := rows.Err(); err != nil {
		return errors.Join(err, rows.Close())
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close notification recipient rows: %w", err)
	}
	for _, recipientID := range recipients {
		if _, err := enforce(recipientID, 100); err != nil {
			return err
		}
	}
	return nil
}

// shouldSendNotification checks if a notification should be sent based on preferences
func (s *NotificationService) shouldSendNotification(display model.NotificationDisplay, enableToast, enableBanner, enableCenter bool) bool {
	switch display {
	case model.NotificationDisplayToast:
		return enableToast
	case model.NotificationDisplayBanner:
		return enableBanner
	case model.NotificationDisplayCenter:
		return enableCenter
	default:
		return true
	}
}

// ShouldSendEmail determines if an email should be sent based on notification decision logic
// Per TEMPLATE.md Part 25: Email vs WebUI notification decision logic
func (s *NotificationService) ShouldSendEmail(userID int, eventType string, severity string, smtpConfigured bool) bool {
	// SMTP not configured = NO email
	if !smtpConfigured {
		return false
	}

	// Critical events ALWAYS send email if SMTP configured
	if severity == "critical" || severity == "error" {
		return true
	}

	// User offline = send email
	if !s.WSHub.IsUserConnected(userID) {
		return true
	}

	// User online = WebUI only (no email)
	return false
}

// ShouldSendEmailToAdmin determines if an email should be sent to admin
func (s *NotificationService) ShouldSendEmailToAdmin(adminID int, eventType string, severity string, smtpConfigured bool) bool {
	// SMTP not configured = NO email
	if !smtpConfigured {
		return false
	}

	// Critical events ALWAYS send email if SMTP configured
	if severity == "critical" || severity == "error" {
		return true
	}

	// Admin offline = send email
	if !s.WSHub.IsAdminConnected(adminID) {
		return true
	}

	// Admin online = WebUI only (no email)
	return false
}
