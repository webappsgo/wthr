package route

import "encoding/json"

type AdminCacheSettingsPatch struct {
	Type          string `json:"type"`
	URL           string `json:"url"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	User          string `json:"user"`
	Password      string `json:"password"`
	DB            int    `json:"db"`
	TLSMode       string `json:"tls_mode"`
	TLSCA         string `json:"tls_ca"`
	TLSCert       string `json:"tls_cert"`
	TLSKey        string `json:"tls_key"`
	PoolSize      int    `json:"pool_size"`
	Timeout       string `json:"timeout"`
	KeyPrefix     string `json:"key_prefix"`
	ClusterNodes  string `json:"cluster_nodes"`
	ClearURL      bool   `json:"clear_url"`
	ClearUser     bool   `json:"clear_user"`
	ClearPassword bool   `json:"clear_password"`
}

type AdminCacheSettingsView struct {
	Type               string `json:"type"`
	URLConfigured      bool   `json:"url_configured"`
	Host               string `json:"host"`
	Port               int    `json:"port"`
	UserConfigured     bool   `json:"user_configured"`
	PasswordConfigured bool   `json:"password_configured"`
	DB                 int    `json:"db"`
	TLSMode            string `json:"tls_mode"`
	TLSCA              string `json:"tls_ca"`
	TLSCert            string `json:"tls_cert"`
	TLSKey             string `json:"tls_key"`
	PoolSize           int    `json:"pool_size"`
	Timeout            string `json:"timeout"`
	KeyPrefix          string `json:"key_prefix"`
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
	User     string          `json:"user"`
	Password json.RawMessage `json:"password,omitempty" secret:"true"`
	TLSMode  string          `json:"tls_mode"`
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
	User     string          `json:"user"`
	Password json.RawMessage `json:"password,omitempty" secret:"true"`
	TLSMode  string          `json:"tls_mode"`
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
