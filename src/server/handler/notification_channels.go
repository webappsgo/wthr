package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

// NotificationChannelHandler handles notification channel management
type NotificationChannelHandler struct {
	DB             *database.Store
	ChannelManager *service.ChannelManager
	SMTP           *service.SMTPService
}

func notificationNullTime(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	return &value.Time
}

func notificationNullString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}

// NewNotificationChannelHandler creates a new notification channel handler
func NewNotificationChannelHandler(db *database.Store) *NotificationChannelHandler {
	cm := service.NewChannelManager(db)
	smtp := service.SharedSMTPService(db)

	return &NotificationChannelHandler{
		DB:             db,
		ChannelManager: cm,
		SMTP:           smtp,
	}
}

// AdminChannelRow is one configured notification channel as the session-auth
// admin channels page renders it. It is deliberately narrower than the JSON
// API channel: the page only shows type, name, state, and the enabled flag.
type AdminChannelRow struct {
	ChannelType string
	ChannelName string
	Enabled     bool
	State       string
}

// ListChannelRows returns the configured channels for the admin channels page.
// The handler owns the query so the page does not reach around the handler to
// the database handle it already holds.
func (h *NotificationChannelHandler) ListChannelRows() ([]AdminChannelRow, error) {
	rows, err := database.QueryContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `
		SELECT channel_type, channel_name, enabled, state
		FROM server_notification_channels
		ORDER BY channel_name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var channels []AdminChannelRow
	for rows.Next() {
		var row AdminChannelRow
		if err := rows.Scan(&row.ChannelType, &row.ChannelName, &row.Enabled, &row.State); err != nil {
			continue
		}

		channels = append(channels, row)
	}

	return channels, rows.Err()
}

// ListChannels returns all notification channels
func (h *NotificationChannelHandler) ListChannels(w http.ResponseWriter, r *http.Request) {
	rows, err := database.QueryContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `
		SELECT channel_type, channel_name, enabled, state,
		       last_test_at, last_success_at, last_error, failure_count,
		       created_at, updated_at
		FROM server_notification_channels
		ORDER BY channel_name ASC
	`)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.channels.failed_to_fetch_channels"))
		return
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close notification channel rows: %v", err)
		}
	}()

	var channels []serverroute.AdminNotificationChannel
	for rows.Next() {
		var channelType, channelName, state string
		var enabled bool
		var lastTestAt, lastSuccessAt, createdAt, updatedAt sql.NullTime
		var lastError sql.NullString
		var failureCount int

		err := rows.Scan(&channelType, &channelName, &enabled, &state,
			&lastTestAt, &lastSuccessAt, &lastError, &failureCount,
			&createdAt, &updatedAt)
		if err != nil {
			continue
		}

		channel := serverroute.AdminNotificationChannel{ChannelType: channelType, ChannelName: channelName,
			Enabled: enabled, State: state, FailureCount: failureCount,
			LastTestAt: notificationNullTime(lastTestAt), LastSuccessAt: notificationNullTime(lastSuccessAt),
			LastError: notificationNullString(lastError), CreatedAt: notificationNullTime(createdAt),
			UpdatedAt: notificationNullTime(updatedAt)}

		channels = append(channels, channel)
	}

	writeJSON(w, http.StatusOK, serverroute.AdminNotificationChannelsResponse{Channels: channels, Total: len(channels)})
}

// GetChannel returns a specific channel
func (h *NotificationChannelHandler) GetChannel(w http.ResponseWriter, r *http.Request) {
	channelType := chi.URLParam(r, "type")

	var channelName, state, config string
	var enabled bool
	var lastTestAt, lastSuccessAt sql.NullTime
	var lastError sql.NullString
	var failureCount int

	err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `
		SELECT channel_name, enabled, state, config,
		       last_test_at, last_success_at, last_error, failure_count
		FROM server_notification_channels
		WHERE channel_type = ?
	`, channelType).Scan(&channelName, &enabled, &state, &config,
		&lastTestAt, &lastSuccessAt, &lastError, &failureCount)

	if err != nil {
		NotFound(w, r, Translate(r, "errors.notifications.channels.channel_not_found"))
		return
	}

	writeJSON(w, http.StatusOK, serverroute.AdminNotificationChannelResponse{ChannelType: channelType,
		ChannelName: channelName, Enabled: enabled, State: state, Config: config, FailureCount: failureCount,
		LastTestAt: notificationNullTime(lastTestAt), LastSuccessAt: notificationNullTime(lastSuccessAt),
		LastError: notificationNullString(lastError)})
}

// UpdateChannel updates channel configuration
func (h *NotificationChannelHandler) UpdateChannel(w http.ResponseWriter, r *http.Request) {
	channelType := chi.URLParam(r, "type")

	var req serverroute.AdminNotificationChannelPatch

	if wantsFormSubmission(r) {
		var formRequest serverroute.AdminNotificationChannelFormPatch
		if !DecodeAndValidate(w, r, &formRequest) {
			return
		}
		req.Enabled = formRequest.Enabled
		req.Config = make(map[string]json.RawMessage, len(formRequest.Config))
		for key, value := range formRequest.Config {
			encoded, err := json.Marshal(value)
			if err != nil {
				InternalError(w, r, Translate(r, "errors.notifications.channels.failed_to_update_channel"))
				return
			}
			req.Config[key] = encoded
		}
		req.Config = h.mergeChannelFormConfig(channelType, req.Config)
	} else if !DecodeAndValidate(w, r, &req) {
		return
	}

	if err := h.saveChannel(channelType, req.Enabled, req.Config); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/notifications/channels"), "flash.channel_updated", "flash.channel_update_failed", err)
			return
		}
		InternalError(w, r, Translate(r, "errors.notifications.channels.failed_to_update_channel"))
		return
	}

	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/notifications/channels"), "flash.channel_updated", "flash.channel_update_failed", nil)
		return
	}

	writeJSON(w, http.StatusOK, serverroute.AdminNotificationChannelMessageResponse{Message: Translate(r, "success.notifications.channels.channel_updated_successfully")})
}

// mergeChannelFormConfig folds a form post's config.* fields over the channel's
// stored config. A browser form carries only the fields on screen, so an
// update that omits a field would otherwise silently drop the stored value.
// The merge lives here rather than in the template so the form route and the
// JSON route agree on what a config update means.
func (h *NotificationChannelHandler) mergeChannelFormConfig(channelType string, submitted map[string]json.RawMessage) map[string]json.RawMessage {
	merged := make(map[string]json.RawMessage)

	var stored string
	if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `
		SELECT config
		FROM server_notification_channels
		WHERE channel_type = ?
	`, channelType).Scan(&stored); err == nil {
		existing := make(map[string]json.RawMessage)
		if json.Unmarshal([]byte(stored), &existing) == nil {
			for key, value := range existing {
				merged[key] = value
			}
		}
	}

	for key, value := range submitted {
		merged[key] = value
	}

	return merged
}

// saveChannel persists the enabled flag and configuration for a channel. It is
// shared by the token-auth JSON route and the session-auth admin form route.
func (h *NotificationChannelHandler) saveChannel(channelType string, enabled bool, cfg map[string]json.RawMessage) error {
	configJSON, err := json.Marshal(cfg)
	if err != nil {
		return err
	}

	// updated_at is bound as canonical UTC text instead of datetime('now'):
	// that spelling only exists on SQLite, and binding the value keeps this
	// writer in the single layout every reader parses.
	_, err = database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		UPDATE server_notification_channels
		SET enabled = ?, config = ?, updated_at = ?
		WHERE channel_type = ?
	`, enabled, string(configJSON), dbtime.FormatSQLTimestamp(time.Now()), channelType)

	return err
}

// EnableChannel enables a channel
func (h *NotificationChannelHandler) EnableChannel(w http.ResponseWriter, r *http.Request) {
	channelType := chi.URLParam(r, "type")

	err := h.ChannelManager.EnableChannel(channelType)
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/notifications/channels"), "flash.channel_enabled", "flash.channel_update_failed", err)
		return
	}

	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.channels.failed_to_enable_channel"))
		return
	}

	writeJSON(w, http.StatusOK, serverroute.AdminNotificationChannelMessageResponse{Message: Translate(r, "success.notifications.channels.channel_enabled_successfully")})
}

// DisableChannel disables a channel
func (h *NotificationChannelHandler) DisableChannel(w http.ResponseWriter, r *http.Request) {
	channelType := chi.URLParam(r, "type")

	err := h.ChannelManager.DisableChannel(channelType)
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/notifications/channels"), "flash.channel_disabled", "flash.channel_update_failed", err)
		return
	}

	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.channels.failed_to_disable_channel"))
		return
	}

	writeJSON(w, http.StatusOK, serverroute.AdminNotificationChannelMessageResponse{Message: Translate(r, "success.notifications.channels.channel_disabled_successfully")})
}

// TestChannel tests a channel configuration
func (h *NotificationChannelHandler) TestChannel(w http.ResponseWriter, r *http.Request) {
	channelType := chi.URLParam(r, "type")

	var req serverroute.AdminNotificationChannelTestRequest

	if !DecodeAndValidate(w, r, &req) {
		return
	}

	smtpChannel, err := h.sendChannelTest(channelType, req.Recipient)
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/notifications/channels"), "flash.channel_test_sent", "flash.channel_test_failed", err)
		return
	}

	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.channels.test_notification_failed"))
		return
	}

	if smtpChannel {
		writeJSON(w, http.StatusOK, serverroute.AdminNotificationChannelMessageResponse{Message: Translate(r, "success.notifications.channels.test_email_sent_successfully")})
		return
	}

	writeJSON(w, http.StatusOK, serverroute.AdminNotificationChannelMessageResponse{Message: Translate(r, "success.notifications.channels.test_notification_sent_successfully")})
}

// sendChannelTest delivers a test notification through the named channel. The
// boolean reports whether the channel was the SMTP-backed email channel, which
// carries a different success message. The raw error is returned to the caller
// for logging only; it is never rendered into a response.
func (h *NotificationChannelHandler) sendChannelTest(channelType, recipient string) (bool, error) {
	if channelType == "email" {
		if err := h.SMTP.LoadConfig(); err != nil {
			return true, err
		}
		if err := h.SMTP.SendTestEmail(recipient); err != nil {
			return true, err
		}
		if err := h.SMTP.EnableChannel(); err != nil {
			return true, err
		}
		return true, nil
	}

	return false, h.ChannelManager.TestChannel(channelType, recipient)
}

// GetChannelStats returns statistics for a channel
func (h *NotificationChannelHandler) GetChannelStats(w http.ResponseWriter, r *http.Request) {
	channelType := chi.URLParam(r, "type")

	stats, err := h.ChannelManager.GetChannelStats(channelType)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.notifications.channels.channel_not_found"))
		return
	}

	writeJSON(w, http.StatusOK, serverroute.AdminNotificationChannelStatsResponse{
		Enabled: stats["enabled"].(bool), State: stats["state"].(string),
		FailureCount: stats["failure_count"].(int), LastTestAt: notificationMapTime(stats["last_test_at"]),
		LastSuccessAt: notificationMapTime(stats["last_success_at"]), LastError: notificationMapString(stats["last_error"]),
	})
}

func notificationMapTime(value interface{}) *time.Time {
	parsed, ok := value.(time.Time)
	if !ok {
		return nil
	}
	return &parsed
}

func notificationMapString(value interface{}) *string {
	parsed, ok := value.(string)
	if !ok {
		return nil
	}
	return &parsed
}

// ListSMTPProviders returns available SMTP provider presets
func (h *NotificationChannelHandler) ListSMTPProviders(w http.ResponseWriter, r *http.Request) {
	category := r.URL.Query().Get("category")

	var providerPresets []service.SMTPProviderPreset
	if category != "" {
		providerPresets = service.ListProvidersByCategory(category)
	} else {
		providerPresets = service.ListProviderPresets()
	}
	providers := make([]serverroute.AdminSMTPProviderPreset, 0, len(providerPresets))
	for _, provider := range providerPresets {
		providers = append(providers, serverroute.AdminSMTPProviderPreset{Name: provider.Name, Host: provider.Host,
			Port: provider.Port, UseTLS: provider.UseTLS, Category: provider.Category})
	}

	// Group by category
	grouped := make(map[string][]serverroute.AdminSMTPProviderPreset)
	for _, p := range providers {
		grouped[p.Category] = append(grouped[p.Category], p)
	}

	writeJSON(w, http.StatusOK, serverroute.AdminNotificationSMTPProvidersResponse{Providers: providers, Grouped: grouped, Total: len(providers)})
}

// AutoDetectSMTP attempts to auto-detect SMTP server
func (h *NotificationChannelHandler) AutoDetectSMTP(w http.ResponseWriter, r *http.Request) {
	found, err := h.SMTP.AutoDetect()
	if err != nil {
		NotFound(w, r, Translate(r, "errors.notifications.channels.no_smtp_server_detected"))
		return
	}

	if found {
		// Load the detected config
		if err := h.SMTP.LoadConfig(); err != nil {
			InternalError(w, r, Translate(r, "errors.notifications.channels.failed_to_load_smtp_config"))
			return
		}
		config := h.SMTP.GetConfig()
		writeJSON(w, http.StatusOK, serverroute.AdminNotificationSMTPDetectionResponse{Message: Translate(r, "success.notifications.channels.smtp_server_detected"), Host: config.Host, Port: config.Port})
		return
	}

	NotFound(w, r, Translate(r, "errors.notifications.channels.no_smtp_server_detected"))
}

// InitializeChannels initializes all channels in database
func (h *NotificationChannelHandler) InitializeChannels(w http.ResponseWriter, r *http.Request) {
	err := h.ChannelManager.InitializeChannels()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.channels.failed_to_initialize_channels"))
		return
	}

	writeJSON(w, http.StatusOK, serverroute.AdminNotificationChannelInitializationResponse{Message: Translate(r, "success.notifications.channels.channels_initialized_successfully"), Total: len(service.ChannelRegistry)})
}

// GetChannelDefinitions returns channel definitions from registry
func (h *NotificationChannelHandler) GetChannelDefinitions(w http.ResponseWriter, r *http.Request) {
	category := r.URL.Query().Get("category")

	var registryDefinitions []service.ChannelDefinition
	for _, def := range service.ChannelRegistry {
		if category == "" || def.Category == category {
			registryDefinitions = append(registryDefinitions, def)
		}
	}
	definitions := make([]serverroute.AdminNotificationChannelDefinition, 0, len(registryDefinitions))
	for _, def := range registryDefinitions {
		configFields := make([]serverroute.AdminNotificationChannelConfigField, 0, len(def.ConfigFields))
		for _, field := range def.ConfigFields {
			configFields = append(configFields, serverroute.AdminNotificationChannelConfigField{
				Key: field.Key, Label: field.Label, Type: field.Type, Required: field.Required,
				DefaultValue: field.DefaultValue, Placeholder: field.Placeholder, HelpText: field.HelpText,
				Options: field.Options,
			})
		}
		definitions = append(definitions, serverroute.AdminNotificationChannelDefinition{Type: def.Type, Name: def.Name,
			Description: def.Description, Category: def.Category, Enabled: def.Enabled, ConfigFields: configFields})
	}

	// Group by category
	grouped := make(map[string][]serverroute.AdminNotificationChannelDefinition)
	for _, def := range definitions {
		grouped[def.Category] = append(grouped[def.Category], def)
	}

	writeJSON(w, http.StatusOK, serverroute.AdminNotificationChannelDefinitionsResponse{Definitions: definitions, Grouped: grouped, Total: len(definitions)})
}

// GetQueueStats returns notification queue statistics
func (h *NotificationChannelHandler) GetQueueStats(w http.ResponseWriter, r *http.Request) {
	var stats serverroute.AdminNotificationChannelQueueStatsResponse

	for _, item := range []struct {
		query string
		dest  *int
	}{
		{"SELECT COUNT(*) FROM notification_queue", &stats.Total},
		{"SELECT COUNT(*) FROM notification_queue WHERE state IN ('created', 'queued')", &stats.Pending},
		{"SELECT COUNT(*) FROM notification_queue WHERE state = 'sending'", &stats.Sending},
		{"SELECT COUNT(*) FROM notification_queue WHERE state = 'delivered'", &stats.Delivered},
		{"SELECT COUNT(*) FROM notification_queue WHERE state = 'failed'", &stats.Failed},
		{"SELECT COUNT(*) FROM notification_queue WHERE state = 'dead_letter'", &stats.DeadLetters},
	} {
		if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, item.query).Scan(item.dest); err != nil {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
			return
		}
	}

	// By channel
	stats.ByChannel = make(map[string]int)
	rows, err := database.QueryContext(context.Background(), h.DB, database.TimeoutReport, "SELECT channel_type, COUNT(*) as count FROM notification_queue GROUP BY channel_type")
	if err != nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var channelType string
		var count int
		if err := rows.Scan(&channelType, &count); err != nil {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
			return
		}
		stats.ByChannel[channelType] = count
	}
	if err := rows.Err(); err != nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}

	writeJSON(w, http.StatusOK, stats)
}

// GetNotificationHistory returns notification history
func (h *NotificationChannelHandler) GetNotificationHistory(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil {
			limit = parsed
		}
	}

	channelType := r.URL.Query().Get("channel")
	status := r.URL.Query().Get("status")

	query := `
		SELECT id, queue_id, user_id, channel_type, status, subject,
		       created_at, delivered_at, error_message
		FROM notification_history
		WHERE 1=1
	`
	args := []interface{}{}

	if channelType != "" {
		query += " AND channel_type = ?"
		args = append(args, channelType)
	}
	if status != "" {
		query += " AND status = ?"
		args = append(args, status)
	}

	query += " ORDER BY created_at DESC LIMIT ?"
	args = append(args, limit)

	rows, err := database.QueryContext(context.Background(), h.DB, database.TimeoutSimpleSelect, query, args...)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.channels.failed_to_fetch_history"))
		return
	}
	defer func() { _ = rows.Close() }()

	var history []serverroute.AdminNotificationChannelHistoryEntry
	for rows.Next() {
		var id, queueID sql.NullInt64
		var userID sql.NullInt64
		var channelType, status, subject string
		var createdAt sql.NullTime
		var deliveredAt sql.NullTime
		var errorMessage sql.NullString

		if err := rows.Scan(&id, &queueID, &userID, &channelType, &status, &subject,
			&createdAt, &deliveredAt, &errorMessage); err != nil {
			InternalError(w, r, Translate(r, "errors.notifications.channels.failed_to_fetch_history"))
			return
		}

		item := serverroute.AdminNotificationChannelHistoryEntry{ID: id.Int64, ChannelType: channelType,
			Status: status, Subject: subject, CreatedAt: notificationNullTime(createdAt),
			DeliveredAt: notificationNullTime(deliveredAt)}
		if queueID.Valid {
			item.QueueID = &queueID.Int64
		}
		if userID.Valid {
			item.UserID = &userID.Int64
		}
		item.ErrorMessage = notificationNullString(errorMessage)

		history = append(history, item)
	}
	if err := rows.Err(); err != nil {
		InternalError(w, r, Translate(r, "errors.notifications.channels.failed_to_fetch_history"))
		return
	}

	writeJSON(w, http.StatusOK, serverroute.AdminNotificationChannelHistoryResponse{History: history, Total: len(history)})
}
