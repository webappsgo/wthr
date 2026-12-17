package route

import (
	"encoding/json"
	"time"
)

// AdminNotificationChannel is one configured server notification channel.
type AdminNotificationChannel struct {
	ChannelType   string     `json:"channel_type"`
	ChannelName   string     `json:"channel_name"`
	Enabled       bool       `json:"enabled"`
	State         string     `json:"state"`
	Config        string     `json:"config,omitempty"`
	FailureCount  int        `json:"failure_count"`
	LastTestAt    *time.Time `json:"last_test_at"`
	LastSuccessAt *time.Time `json:"last_success_at"`
	LastError     *string    `json:"last_error"`
	CreatedAt     *time.Time `json:"created_at"`
	UpdatedAt     *time.Time `json:"updated_at"`
}

// AdminNotificationChannelsResponse lists configured channels.
type AdminNotificationChannelsResponse struct {
	Channels []AdminNotificationChannel `json:"channels"`
	Total    int                        `json:"total"`
}

// AdminNotificationChannelResponse contains a single channel's settings.
type AdminNotificationChannelResponse struct {
	ChannelType   string     `json:"channel_type"`
	ChannelName   string     `json:"channel_name"`
	Enabled       bool       `json:"enabled"`
	State         string     `json:"state"`
	Config        string     `json:"config"`
	FailureCount  int        `json:"failure_count"`
	LastTestAt    *time.Time `json:"last_test_at"`
	LastSuccessAt *time.Time `json:"last_success_at"`
	LastError     *string    `json:"last_error"`
}

// AdminNotificationChannelPatch updates channel state and configuration.
type AdminNotificationChannelPatch struct {
	Enabled bool                       `json:"enabled"`
	Config  map[string]json.RawMessage `json:"config"`
}

// AdminNotificationChannelFormPatch decodes the string-valued browser form.
type AdminNotificationChannelFormPatch struct {
	Enabled bool              `json:"enabled"`
	Config  map[string]string `json:"config"`
}

// AdminNotificationChannelTestRequest asks a channel to deliver a test.
type AdminNotificationChannelTestRequest struct {
	Recipient string `json:"recipient" binding:"required"`
}

// AdminNotificationChannelMessageResponse contains an operation message.
type AdminNotificationChannelMessageResponse struct {
	Message string `json:"message"`
}

// AdminNotificationChannelInitializationResponse reports initialized channels.
type AdminNotificationChannelInitializationResponse struct {
	Message string `json:"message"`
	Total   int    `json:"total"`
}

// AdminNotificationChannelDefinition describes a configurable delivery channel.
type AdminNotificationChannelDefinition struct {
	Type         string                                `json:"Type"`
	Name         string                                `json:"Name"`
	Description  string                                `json:"Description"`
	Category     string                                `json:"Category"`
	Enabled      bool                                  `json:"Enabled"`
	ConfigFields []AdminNotificationChannelConfigField `json:"ConfigFields"`
}

// AdminNotificationChannelConfigField describes one channel configuration input.
type AdminNotificationChannelConfigField struct {
	Key          string   `json:"key"`
	Label        string   `json:"label"`
	Type         string   `json:"type"`
	Required     bool     `json:"required"`
	DefaultValue string   `json:"default_value"`
	Placeholder  string   `json:"placeholder"`
	HelpText     string   `json:"help_text"`
	Options      []string `json:"options,omitempty"`
}

// AdminNotificationChannelDefinitionsResponse groups channel definitions.
type AdminNotificationChannelDefinitionsResponse struct {
	Definitions []AdminNotificationChannelDefinition            `json:"definitions"`
	Grouped     map[string][]AdminNotificationChannelDefinition `json:"grouped"`
	Total       int                                             `json:"total"`
}

// AdminNotificationChannelQueueStatsResponse reports queue state counts.
type AdminNotificationChannelQueueStatsResponse struct {
	Total       int            `json:"total"`
	Pending     int            `json:"pending"`
	Sending     int            `json:"sending"`
	Delivered   int            `json:"delivered"`
	Failed      int            `json:"failed"`
	DeadLetters int            `json:"dead_letters"`
	ByChannel   map[string]int `json:"by_channel"`
}

// AdminNotificationChannelHistoryEntry is one delivery-history row.
type AdminNotificationChannelHistoryEntry struct {
	ID           int64      `json:"id"`
	QueueID      *int64     `json:"queue_id,omitempty"`
	UserID       *int64     `json:"user_id,omitempty"`
	ChannelType  string     `json:"channel_type"`
	Status       string     `json:"status"`
	Subject      string     `json:"subject"`
	CreatedAt    *time.Time `json:"created_at,omitempty"`
	DeliveredAt  *time.Time `json:"delivered_at,omitempty"`
	ErrorMessage *string    `json:"error_message,omitempty"`
}

// AdminNotificationChannelHistoryResponse contains recent delivery history.
type AdminNotificationChannelHistoryResponse struct {
	History []AdminNotificationChannelHistoryEntry `json:"history"`
	Total   int                                    `json:"total"`
}

// AdminNotificationChannelStatsResponse reports one channel's delivery state.
type AdminNotificationChannelStatsResponse struct {
	Enabled       bool       `json:"enabled"`
	State         string     `json:"state"`
	FailureCount  int        `json:"failure_count"`
	LastTestAt    *time.Time `json:"last_test_at"`
	LastSuccessAt *time.Time `json:"last_success_at"`
	LastError     *string    `json:"last_error"`
}

// AdminSMTPProviderPreset preserves the existing provider preset field names.
type AdminSMTPProviderPreset struct {
	Name     string
	Host     string
	Port     string
	UseTLS   bool
	Category string
}

// AdminNotificationSMTPProvidersResponse lists and groups SMTP presets.
type AdminNotificationSMTPProvidersResponse struct {
	Providers []AdminSMTPProviderPreset            `json:"providers"`
	Grouped   map[string][]AdminSMTPProviderPreset `json:"grouped"`
	Total     int                                  `json:"total"`
}

// AdminNotificationSMTPDetectionResponse reports a detected relay endpoint.
type AdminNotificationSMTPDetectionResponse struct {
	Message string `json:"message"`
	Host    string `json:"host"`
	Port    string `json:"port"`
}
