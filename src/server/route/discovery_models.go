package route

// CLIReleaseVersion describes one available CLI release binary.
type CLIReleaseVersion struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

// APIVersionInfo reports the active API version.
type APIVersionInfo struct {
	CurrentVersion string `json:"current_version"`
}

// APIDiscoveryResponse is the public API discovery document data.
type APIDiscoveryResponse struct {
	Name          string                       `json:"name"`
	Version       string                       `json:"version"`
	API           APIVersionInfo               `json:"api"`
	URLs          []string                     `json:"urls"`
	Onion         string                       `json:"onion,omitempty"`
	I2P           string                       `json:"i2p,omitempty"`
	CLIVersions   map[string]CLIReleaseVersion `json:"cli_versions"`
	CLIMinVersion string                       `json:"cli_min_version"`
}
