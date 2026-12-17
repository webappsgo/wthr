package route

import "encoding/json"

type AdminCacheSettingsPatch struct {
	Type          string `json:"type"`
	URL           string `json:"url"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Username      string `json:"username"`
	Password      string `json:"password"`
	DB            int    `json:"db"`
	TLS           bool   `json:"tls"`
	TLSSkipVerify bool   `json:"tls_skip_verify"`
	PoolSize      int    `json:"pool_size"`
	MinIdle       int    `json:"min_idle"`
	Timeout       string `json:"timeout"`
	Prefix        string `json:"prefix"`
	TTL           string `json:"ttl"`
	Cluster       bool   `json:"cluster"`
	ClusterNodes  string `json:"cluster_nodes"`
	ClearURL      bool   `json:"clear_url"`
	ClearUsername bool   `json:"clear_username"`
	ClearPassword bool   `json:"clear_password"`
}

type AdminCacheSettingsView struct {
	Type               string `json:"type"`
	URLConfigured      bool   `json:"url_configured"`
	Host               string `json:"host"`
	Port               int    `json:"port"`
	UsernameConfigured bool   `json:"username_configured"`
	PasswordConfigured bool   `json:"password_configured"`
	DB                 int    `json:"db"`
	TLS                bool   `json:"tls"`
	TLSSkipVerify      bool   `json:"tls_skip_verify"`
	PoolSize           int    `json:"pool_size"`
	MinIdle            int    `json:"min_idle"`
	Timeout            string `json:"timeout"`
	Prefix             string `json:"prefix"`
	TTL                string `json:"ttl"`
	Cluster            bool   `json:"cluster"`
	ClusterNodes       string `json:"cluster_nodes"`
}

type AdminCacheSettingsUpdateResponse struct {
	Message         string                 `json:"message"`
	RequiresRestart bool                   `json:"requires_restart"`
	Cache           AdminCacheSettingsView `json:"cache"`
}

type AdminEmailSettingsResponse struct {
	Enabled  bool   `json:"enabled"`
	Provider string `json:"provider"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	From     string `json:"from"`
}

type AdminEmailSettingsPatch map[string]json.RawMessage

type AdminDatabaseSettingsRequest struct {
	Driver   string          `json:"driver"`
	URL      string          `json:"url"`
	Token    json.RawMessage `json:"token,omitempty" secret:"true"`
	Host     string          `json:"host"`
	Port     int             `json:"port"`
	Name     string          `json:"name"`
	Username string          `json:"username"`
	Password json.RawMessage `json:"password,omitempty" secret:"true"`
	SSLMode  string          `json:"ssl_mode"`
}

type AdminDatabaseSettingsResponse struct {
	Saved           bool   `json:"saved"`
	RestartRequired bool   `json:"restart_required"`
	Driver          string `json:"driver"`
}

type AdminDatabaseConnectionTestRequest struct {
	Driver   string          `json:"driver"`
	URL      string          `json:"url"`
	Token    json.RawMessage `json:"token,omitempty" secret:"true"`
	Host     string          `json:"host"`
	Port     int             `json:"port"`
	Name     string          `json:"name"`
	Username string          `json:"username"`
	Password json.RawMessage `json:"password,omitempty" secret:"true"`
	SSLMode  string          `json:"ssl_mode"`
}

type AdminDatabaseConnectionTestResponse struct {
	OK bool `json:"ok"`
}

type AdminSettingsValuesPatch map[string]json.RawMessage

type AdminEmailTestResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

type AdminNotificationSendRequest struct {
	Type    string                       `json:"type"`
	Display string                       `json:"display"`
	Title   string                       `json:"title"`
	Message string                       `json:"message"`
	Action  *AdminNotificationSendAction `json:"action,omitempty"`
}

type AdminNotificationSendAction struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type AdminNotificationSentItem struct {
	ID        int64  `json:"id"`
	AdminID   int64  `json:"admin_id"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Message   string `json:"message"`
	Link      string `json:"link,omitempty"`
	Read      bool   `json:"read"`
	CreatedAt string `json:"created_at"`
}

type AdminNotificationSendResponse struct {
	Message      string                    `json:"message"`
	Notification AdminNotificationSentItem `json:"notification"`
}
