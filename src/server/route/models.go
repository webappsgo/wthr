package route

import (
	"bytes"
	"encoding/json"
)

type PublicHealthProject struct {
	Name        string `json:"name"`
	Tagline     string `json:"tagline"`
	Description string `json:"description"`
}

type PublicHealthBuild struct {
	Commit string `json:"commit"`
	Date   string `json:"date"`
}

type PublicHealthIPs struct {
	IPv4        string `json:"ipv4,omitempty"`
	IPv6        string `json:"ipv6,omitempty"`
	LastChecked string `json:"last_checked"`
}

type PublicHealthCluster struct {
	Enabled   bool     `json:"enabled"`
	Status    string   `json:"status,omitempty"`
	Primary   string   `json:"primary,omitempty"`
	Nodes     []string `json:"nodes,omitempty"`
	NodeCount int      `json:"node_count,omitempty"`
	Role      string   `json:"role,omitempty"`
}

type PublicHealthTor struct {
	Enabled  bool   `json:"enabled"`
	Running  bool   `json:"running"`
	State    string `json:"state"`
	Status   string `json:"status"`
	Hostname string `json:"hostname"`
}

type PublicHealthI2P struct {
	Enabled  bool   `json:"enabled"`
	Running  bool   `json:"running"`
	State    string `json:"state"`
	Status   string `json:"status"`
	Hostname string `json:"hostname"`
	Provider string `json:"provider"`
}

type PublicHealthDatabase struct {
	Fallback bool `json:"fallback"`
}

type PublicHealthCache struct {
	Fallback bool `json:"fallback"`
}

type PublicHealthFeatures struct {
	Tor       PublicHealthTor       `json:"tor"`
	I2P       PublicHealthI2P       `json:"i2p"`
	GeoIP     string                `json:"geoip"`
	Cache     *PublicHealthCache    `json:"cache,omitempty"`
	Database  *PublicHealthDatabase `json:"database,omitempty"`
	MultiUser bool                  `json:"multi_user"`
}

type PublicHealthDatasetCheck struct {
	Key    string
	Label  string
	Status string
}

type PublicHealthChecks struct {
	Database  string                     `json:"database"`
	Cache     string                     `json:"cache"`
	Disk      string                     `json:"disk"`
	Scheduler string                     `json:"scheduler"`
	Cluster   string                     `json:"cluster,omitempty"`
	Tor       string                     `json:"tor,omitempty"`
	I2P       string                     `json:"i2p,omitempty"`
	Datasets  []PublicHealthDatasetCheck `json:"-"`
}

func (c PublicHealthChecks) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	first := true
	add := func(key, value string) {
		if value == "" {
			return
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		k, _ := json.Marshal(key)
		v, _ := json.Marshal(value)
		out.Write(k)
		out.WriteByte(':')
		out.Write(v)
	}
	add("database", c.Database)
	add("cache", c.Cache)
	add("disk", c.Disk)
	add("scheduler", c.Scheduler)
	add("cluster", c.Cluster)
	add("tor", c.Tor)
	add("i2p", c.I2P)
	for _, dataset := range c.Datasets {
		add(dataset.Key, dataset.Status)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

type PublicHealthStats struct {
	RequestsTotal     int `json:"requests_total"`
	Requests24H       int `json:"requests_24h"`
	ActiveConnections int `json:"active_connections"`
}

// PublicHealthMaintenance reports safe maintenance diagnostics to public health clients.
type PublicHealthMaintenance struct {
	Reason      string                  `json:"reason"`
	Message     string                  `json:"message"`
	Since       string                  `json:"since"`
	SelfHealing PublicHealthSelfHealing `json:"self_healing"`
}

// PublicHealthSelfHealing reports the current automated recovery state.
type PublicHealthSelfHealing struct {
	Enabled     bool    `json:"enabled"`
	Exhausted   bool    `json:"exhausted"`
	Attempts    int     `json:"attempts"`
	LastAttempt *string `json:"last_attempt"`
	NextAttempt *string `json:"next_attempt"`
}

type PublicHealthResponse struct {
	Project         PublicHealthProject      `json:"project"`
	Status          string                   `json:"status"`
	PendingRestart  bool                     `json:"pending_restart,omitempty"`
	RestartReason   []string                 `json:"restart_reason,omitempty"`
	DegradedReasons []string                 `json:"degraded_reasons,omitempty"`
	Maintenance     *PublicHealthMaintenance `json:"maintenance,omitempty"`
	Version         string                   `json:"version"`
	GoVersion       string                   `json:"go_version"`
	Build           PublicHealthBuild        `json:"build"`
	Uptime          string                   `json:"uptime"`
	Mode            string                   `json:"mode"`
	Timestamp       string                   `json:"timestamp"`
	PublicIPs       *PublicHealthIPs         `json:"public_ips,omitempty"`
	Cluster         PublicHealthCluster      `json:"cluster"`
	Features        PublicHealthFeatures     `json:"features"`
	Checks          PublicHealthChecks       `json:"checks"`
	Stats           PublicHealthStats        `json:"stats"`
}
