package route

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// NetworkListener describes one configured HTTP or HTTPS listener.
type NetworkListener struct {
	Address  string      `json:"address"`
	Port     NetworkPort `json:"port"`
	Protocol string      `json:"protocol"`
}

// NetworkTLSStatus is the public-safe TLS state in the network overview.
type NetworkTLSStatus struct {
	Enabled bool `json:"enabled"`
}

// NetworkTrustedProxies contains the editable trusted proxy policy.
type NetworkTrustedProxies struct {
	Additional     []string `json:"additional"`
	ClientIPHeader string   `json:"client_ip_header"`
}

// NetworkSettingsResponse is the authenticated network overview.
type NetworkSettingsResponse struct {
	Listeners      []NetworkListener     `json:"listeners"`
	TLS            NetworkTLSStatus      `json:"tls"`
	TrustedProxies NetworkTrustedProxies `json:"trusted_proxies"`
	Tor            AdminTorStatus        `json:"tor"`
	I2P            AdminI2PStatus        `json:"i2p"`
}

// NetworkPort accepts the documented number or string form, including a
// comma-separated HTTP/HTTPS dual-port pair.
type NetworkPort string

func (p *NetworkPort) UnmarshalJSON(data []byte) error {
	var value string
	if len(data) > 0 && data[0] == '"' {
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
	} else {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		var number json.Number
		if err := decoder.Decode(&number); err != nil {
			return fmt.Errorf("port must be an integer or string")
		}
		if _, err := number.Int64(); err != nil {
			return fmt.Errorf("port must be an integer")
		}
		value = number.String()
	}
	if err := ValidateNetworkPort(value); err != nil {
		return err
	}
	parts := strings.Split(value, ",")
	for index := range parts {
		parts[index] = strings.TrimSpace(parts[index])
	}
	*p = NetworkPort(strings.Join(parts, ","))
	return nil
}

// ConfigValue keeps single ports numeric and preserves dual-port strings.
func (p NetworkPort) ConfigValue() interface{} {
	value := string(p)
	if !strings.Contains(value, ",") {
		if port, err := strconv.Atoi(value); err == nil {
			return port
		}
	}
	return value
}

// MarshalJSON preserves the listener port's numeric or dual-port wire type.
func (p NetworkPort) MarshalJSON() ([]byte, error) {
	return json.Marshal(p.ConfigValue())
}

// ValidateNetworkPort checks one port or a documented HTTP/HTTPS port pair.
func ValidateNetworkPort(value string) error {
	parts := strings.Split(strings.TrimSpace(value), ",")
	if len(parts) < 1 || len(parts) > 2 {
		return fmt.Errorf("port must contain one port or a dual-port pair")
	}
	for _, part := range parts {
		port, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("port must be between 1 and 65535")
		}
	}
	return nil
}

// NetworkTrustedProxiesPatch is a partial update of trusted proxy settings.
type NetworkTrustedProxiesPatch struct {
	Additional     *[]string `json:"additional,omitempty"`
	ClientIPHeader *string   `json:"client_ip_header,omitempty"`
}

// NetworkSettingsPatch is the documented partial network settings request.
type NetworkSettingsPatch struct {
	Address        *string                     `json:"address,omitempty"`
	Port           *NetworkPort                `json:"port,omitempty"`
	TrustedProxies *NetworkTrustedProxiesPatch `json:"trusted_proxies,omitempty"`
}

// NetworkSettingsUpdateResponse reports persistence and restart requirements.
type NetworkSettingsUpdateResponse struct {
	Saved           bool `json:"saved"`
	RestartRequired bool `json:"restart_required"`
}

// GeoIPUpdateResponse acknowledges a queued one-shot database refresh.
type GeoIPUpdateResponse struct {
	Started bool `json:"started"`
}
