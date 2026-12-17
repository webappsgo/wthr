package route

import "time"

// IPBlock is the documented administrator view of one blocked address or CIDR.
type IPBlock struct {
	ID           int64   `json:"-"`
	IP           string  `json:"ip,omitempty"`
	CIDR         string  `json:"cidr,omitempty"`
	Type         string  `json:"type"`
	Reason       string  `json:"reason"`
	BlockedAt    string  `json:"blocked_at"`
	ExpiresAt    *string `json:"expires_at,omitempty"`
	OffenseCount int     `json:"offense_count"`
	AutoBlocked  bool    `json:"auto_blocked"`
	BlockedBy    string  `json:"blocked_by,omitempty"`
	History      bool    `json:"-"`
}

// IPBlockCreateRequest is the documented manual-block request shape.
type IPBlockCreateRequest struct {
	IP       string `json:"ip"`
	Reason   string `json:"reason,omitempty"`
	Duration string `json:"duration,omitempty"`
}

// IPBlockCreatedResponse is the safe data returned after a manual block.
type IPBlockCreatedResponse struct {
	ID           string  `json:"id"`
	Message      string  `json:"message"`
	IP           string  `json:"ip,omitempty"`
	CIDR         string  `json:"cidr,omitempty"`
	Type         string  `json:"type"`
	Reason       string  `json:"reason"`
	BlockedAt    string  `json:"blocked_at"`
	ExpiresAt    *string `json:"expires_at,omitempty"`
	OffenseCount int     `json:"offense_count"`
	AutoBlocked  bool    `json:"auto_blocked"`
	BlockedBy    string  `json:"blocked_by,omitempty"`
}

// IPBlockUpdateRequest selects exactly one documented block update operation.
type IPBlockUpdateRequest struct {
	Extend    string `json:"extend,omitempty"`
	Permanent *bool  `json:"permanent,omitempty"`
}

// IPBlockBulkRequest is the documented bulk unblock request.
type IPBlockBulkRequest struct {
	Action string   `json:"action"`
	IPs    []string `json:"ips"`
}

// IPBlockBulkResponse summarizes independent unblock results.
type IPBlockBulkResponse struct {
	Unblocked int      `json:"unblocked"`
	NotFound  []string `json:"not_found"`
}

// IPBlockPurgeResponse reports how many expired rows were removed.
type IPBlockPurgeResponse struct {
	Removed int64 `json:"removed"`
}

// AllowlistEntry is the public-safe administrator representation.
type AllowlistEntry struct {
	ID          string `json:"id"`
	CIDR        string `json:"cidr"`
	Description string `json:"description"`
}

// AllowlistCreateRequest adds one trusted IP or CIDR.
type AllowlistCreateRequest struct {
	CIDR        string `json:"cidr"`
	Description string `json:"description,omitempty"`
}

type AllowlistCreateResponse struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

// AllowlistCheckResponse reports a normalized address and allowlist match.
type AllowlistCheckResponse struct {
	IP          string `json:"ip"`
	Allowlisted bool   `json:"allowlisted"`
}

// BlocklistSettingsPatch is a partial update to global blocklist policy.
type BlocklistSettingsPatch struct {
	Enabled       *bool   `json:"enabled,omitempty"`
	AutoUpdate    *bool   `json:"auto_update,omitempty"`
	Action        *string `json:"action,omitempty"`
	RejectMessage *string `json:"reject_message,omitempty"`
	LogBlocked    *bool   `json:"log_blocked,omitempty"`
}

// BlocklistSourceCreateRequest adds an external source.
type BlocklistSourceCreateRequest struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	URL     string `json:"url"`
	Format  string `json:"format,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"`
}

// BlocklistSourcePatch is a partial update; source IDs are immutable.
type BlocklistSourcePatch struct {
	ID      *string `json:"id,omitempty"`
	Type    *string `json:"type,omitempty"`
	URL     *string `json:"url,omitempty"`
	Format  *string `json:"format,omitempty"`
	Enabled *bool   `json:"enabled,omitempty"`
}

// BlocklistUpdateRequest controls a manual update without relaxing safety checks.
type BlocklistUpdateRequest struct {
	Force bool `json:"force,omitempty"`
}

// BlocklistUpdateResult reports one source update without exposing upstream data.
type BlocklistUpdateResult struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	ErrorCode string `json:"error_code,omitempty"`
	Message   string `json:"message,omitempty"`
}

// BlocklistUpdateResponse reports synchronous results for all enabled sources.
type BlocklistUpdateResponse struct {
	Started bool                    `json:"started"`
	Results []BlocklistUpdateResult `json:"results"`
}

// BlocklistSource is the documented safe metadata for one configured source.
type BlocklistSource struct {
	ID          string     `json:"id"`
	Type        string     `json:"type"`
	URL         string     `json:"url"`
	Format      string     `json:"format"`
	Enabled     bool       `json:"enabled"`
	RuleCount   int        `json:"rule_count"`
	LastUpdated *time.Time `json:"last_updated"`
	LastError   string     `json:"last_error"`
	FileSize    int64      `json:"file_size"`
}

// BlocklistResponse is the documented aggregate blocklist resource.
type BlocklistResponse struct {
	Enabled       bool              `json:"enabled"`
	Action        string            `json:"action"`
	AutoUpdate    bool              `json:"auto_update"`
	RejectMessage string            `json:"reject_message"`
	LogBlocked    bool              `json:"log_blocked"`
	TotalRules    int               `json:"total_rules"`
	BlockedToday  int               `json:"blocked_today"`
	LastUpdated   *time.Time        `json:"last_updated,omitempty"`
	Sources       []BlocklistSource `json:"sources"`
}

// BlocklistSettingsResponse is the resource returned after a settings patch.
type BlocklistSettingsResponse struct {
	Enabled       bool   `json:"enabled"`
	AutoUpdate    bool   `json:"auto_update"`
	Action        string `json:"action"`
	RejectMessage string `json:"reject_message"`
	LogBlocked    bool   `json:"log_blocked"`
}

// BlocklistStatsResponse contains aggregate status only, never rule data.
type BlocklistStatsResponse struct {
	Enabled       bool       `json:"enabled"`
	TotalSources  int        `json:"total_sources"`
	ActiveSources int        `json:"active_sources"`
	TotalRules    int        `json:"total_rules"`
	LastUpdated   *time.Time `json:"last_updated"`
	BlockedToday  int        `json:"blocked_today"`
}

// BlocklistCheckResponse reports a match without exposing downloaded contents.
type BlocklistCheckResponse struct {
	IP           string   `json:"ip"`
	Blocked      bool     `json:"blocked"`
	MatchedLists []string `json:"matched_lists"`
	MatchedRange string   `json:"matched_range"`
}
