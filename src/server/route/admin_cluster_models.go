package route

import "time"

// ClusterNodeListResponse is the data object returned by the cluster nodes API.
type ClusterNodeListResponse struct {
	Nodes []ClusterNodeData `json:"nodes"`
}

// ClusterNodeData contains only the public-safe fields exposed to admins.
type ClusterNodeData struct {
	ID            string     `json:"id"`
	DisplayName   string     `json:"display_name"`
	PublicURL     string     `json:"public_url"`
	Hostname      string     `json:"hostname"`
	Version       string     `json:"version"`
	CommitHash    string     `json:"commit_hash"`
	Status        string     `json:"status"`
	LastHeartbeat *time.Time `json:"last_heartbeat"`
	JoinedAt      *time.Time `json:"joined_at"`
}

// ClusterNodeDetailResponse wraps one node and its latest heartbeat details.
type ClusterNodeDetailResponse struct {
	Node ClusterNodeDetailData `json:"node"`
}

// ClusterNodeDetailData contains safe node identity and latest heartbeat data.
type ClusterNodeDetailData struct {
	ClusterNodeData
	System   ClusterNodeSystemData   `json:"system"`
	Database ClusterNodeDatabaseData `json:"database"`
	Tor      ClusterNodeTorData      `json:"tor"`
}

type ClusterNodeSystemData struct {
	CPUPercent       *float64 `json:"cpu_percent"`
	MemoryUsedBytes  *uint64  `json:"memory_used_bytes"`
	MemoryTotalBytes *uint64  `json:"memory_total_bytes"`
	DiskUsedBytes    *uint64  `json:"disk_used_bytes"`
	DiskTotalBytes   *uint64  `json:"disk_total_bytes"`
}

type ClusterNodeDatabaseData struct {
	Status    string `json:"status"`
	LatencyMS *int64 `json:"latency_ms"`
}

type ClusterNodeTorData struct {
	Status  string  `json:"status"`
	Address *string `json:"address"`
}

// ClusterNodeSettingsRequest is the writable node identity API payload.
type ClusterNodeSettingsRequest struct {
	ID          string `json:"id,omitempty"`
	DisplayName string `json:"display_name"`
	PublicURL   string `json:"public_url"`
}

// ClusterNodeSettingsResponse is the node-local identity returned by the API.
type ClusterNodeSettingsResponse struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	PublicURL   string `json:"public_url"`
}

// ClusterJoinTokenRequest identifies the joining node for a one-use token.
type ClusterJoinTokenRequest struct {
	Hostname string `json:"hostname"`
	Label    string `json:"label"`
}

// ClusterJoinTokenResponse returns a one-use token exactly once.
type ClusterJoinTokenResponse struct {
	Token     string    `json:"token"`
	Hostname  string    `json:"hostname"`
	Label     string    `json:"label"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ClusterAPIKeyRequest carries a write-only cluster API key.
type ClusterAPIKeyRequest struct {
	Key string `json:"key"`
}

// ClusterJoinRequest is the one-use bootstrap payload accepted by a new node.
type ClusterJoinRequest struct {
	Token    string `json:"token"`
	Version  string `json:"version"`
	Hostname string `json:"hostname"`
}

// ClusterJoinBootstrapResponse carries the configuration needed by a joining node.
type ClusterJoinBootstrapResponse struct {
	Cluster struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"cluster"`
	Database   map[string]any    `json:"database"`
	Cache      map[string]any    `json:"cache"`
	Encryption map[string]string `json:"encryption"`
	Secrets    map[string]string `json:"secrets"`
	TLSFiles   map[string]string `json:"tls_files"`
	TokenID    string            `json:"token_id"`
}

// ClusterIdentityResponse describes this process for automated enrollment.
type ClusterIdentityResponse struct {
	InstanceID string  `json:"instance_id"`
	NodeID     string  `json:"node_id"`
	ClusterID  *string `json:"cluster_id"`
	Role       string  `json:"role"`
	PrimaryURL string  `json:"primary_url"`
	JoinURL    string  `json:"join_url"`
}

// ClusterLeaveResponse tells the caller that a restart is required.
type ClusterLeaveResponse struct {
	RestartRequired bool `json:"restart_required"`
}
