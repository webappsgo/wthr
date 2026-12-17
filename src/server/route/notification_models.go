package route

import (
	"encoding/json"
	"time"
)

// Notification is the owner-independent representation returned by the
// notification center APIs.
type Notification struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	Title     string    `json:"title"`
	Message   string    `json:"message"`
	Link      string    `json:"link,omitempty"`
	Read      bool      `json:"read"`
	CreatedAt time.Time `json:"created_at"`
}

// NotificationList is a paginated notification-center response.
type NotificationList struct {
	Notifications []Notification `json:"notifications"`
	Limit         int            `json:"limit,omitempty"`
	Offset        int            `json:"offset,omitempty"`
	Count         int            `json:"count"`
}

// NotificationCount contains the number of unread notifications.
type NotificationCount struct {
	Count int `json:"count"`
}

// NotificationStatistics contains counts without owner identifiers.
type NotificationStatistics struct {
	Total     int            `json:"total"`
	Unread    int            `json:"unread"`
	Read      int            `json:"read"`
	ByType    map[string]int `json:"by_type"`
	ByDisplay map[string]int `json:"by_display"`
}

// NotificationActionResponse is the data returned after an item action.
type NotificationActionResponse struct {
	ID string `json:"id"`
}

// NotificationMessageResponse is the success payload for a collection action.
type NotificationMessageResponse struct {
	Message string `json:"message"`
}

// NotificationPreferences stores the effective event preference maps.
type NotificationPreferences struct {
	WebUI   map[string]bool `json:"webui"`
	Email   map[string]bool `json:"email"`
	WebPush map[string]bool `json:"webpush,omitempty"`
}

// NotificationPreferencesResponse documents the resolved preferences and the
// security events that are always enabled and never persisted.
type NotificationPreferencesResponse struct {
	Notifications NotificationPreferences `json:"notifications"`
	Required      []string                `json:"required"`
}

// NotificationPreferencesPatch retains raw JSON values so handlers can reject
// unknown keys and non-boolean values rather than silently dropping them.
type NotificationPreferencesPatch struct {
	Notifications map[string]map[string]json.RawMessage `json:"notifications"`
}
