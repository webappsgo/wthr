package route

import "time"

// CreateUserLocationRequest is the payload for adding a saved location.
type CreateUserLocationRequest struct {
	Name      string  `json:"name" binding:"required"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Timezone  string  `json:"timezone"`
}

// ReplaceUserLocationRequest is the complete payload for replacing a saved location.
type ReplaceUserLocationRequest struct {
	Name          string  `json:"name" binding:"required"`
	Latitude      float64 `json:"latitude"`
	Longitude     float64 `json:"longitude"`
	Timezone      string  `json:"timezone"`
	AlertsEnabled bool    `json:"alerts_enabled"`
}

// UserLocationResponse is the caller-scoped saved-location representation.
type UserLocationResponse struct {
	ID            int       `json:"id"`
	Name          string    `json:"name"`
	Latitude      float64   `json:"latitude"`
	Longitude     float64   `json:"longitude"`
	Timezone      string    `json:"timezone,omitempty"`
	AlertsEnabled bool      `json:"alerts_enabled"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// UserLocationListResponse is the JSON array returned by the collection route.
type UserLocationListResponse []UserLocationResponse

// UserLocationAlertsRequest replaces the alerts-enabled setting.
type UserLocationAlertsRequest struct {
	Enabled bool `json:"enabled"`
}

// UserLocationAlertsResponse reports the saved alert setting.
type UserLocationAlertsResponse struct {
	Message string `json:"message"`
	Enabled bool   `json:"enabled"`
}

// UserLocationMessageResponse confirms a saved-location mutation.
type UserLocationMessageResponse struct {
	Message string `json:"message"`
}
