package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/service"
)

var networkHeaderToken = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]{1,64}$")

type adminNetworkPatch struct {
	Address        *string              `json:"address"`
	Port           json.RawMessage      `json:"port"`
	TrustedProxies *trustedProxiesPatch `json:"trusted_proxies"`
}

type trustedProxiesPatch struct {
	Additional     *[]string `json:"additional"`
	ClientIPHeader *string   `json:"client_ip_header"`
}

type AdminNetworkHandler struct {
	Tor        *TorAdminHandler
	I2P        *I2PAdminHandler
	Blocklists *service.BlocklistManager
}

// GetNetworkSettingsAPI returns the active listener and network policy state.
func (h *AdminNetworkHandler) GetNetworkSettingsAPI(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.CurrentConfig()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Network configuration is unavailable")
		return
	}
	listeners := []map[string]interface{}{{"address": cfg.Server.Address, "port": cfg.Server.Port, "protocol": "http"}}
	if cfg.Server.SSL.Enabled {
		listeners = append(listeners, map[string]interface{}{"address": cfg.Server.Address, "port": cfg.Server.Port, "protocol": "https"})
	}
	additional := cfg.Server.TrustedProxies.Additional
	if additional == nil {
		additional = []string{}
	}
	header := cfg.Server.TrustedProxies.ClientIPHeader
	if header == "" {
		header = "auto"
	}
	torStatus := interface{}(map[string]interface{}{"enabled": cfg.Server.Tor.Enabled, "address": cfg.Server.Tor.OnionAddr})
	if h.Tor != nil {
		torStatus = h.Tor.GetServiceStatus()
	}
	i2pStatus := interface{}(map[string]interface{}{"enabled": cfg.Server.I2P.Enabled, "sam_address": cfg.Server.I2P.SAMAddress})
	if h.I2P != nil {
		i2pStatus = h.I2P.i2pStatusPayload()
	}
	RespondSuccess(w, r, "", map[string]interface{}{
		"listeners":       listeners,
		"tls":             map[string]interface{}{"enabled": cfg.Server.SSL.Enabled},
		"trusted_proxies": map[string]interface{}{"additional": additional, "client_ip_header": header},
		"tor":             torStatus,
		"i2p":             i2pStatus,
	})
}

// PatchNetworkSettingsAPI validates and persists editable listener and proxy settings.
func (h *AdminNetworkHandler) PatchNetworkSettingsAPI(w http.ResponseWriter, r *http.Request) {
	var patch adminNetworkPatch
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&patch); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "Invalid network settings request")
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Network configuration is unavailable")
		return
	}
	updated := *cfg
	restartRequired := false
	if patch.Address != nil {
		address := strings.TrimSpace(*patch.Address)
		if address == "" || strings.ContainsAny(address, "\r\n\x00") {
			RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, "address must be a non-empty listen address", map[string]interface{}{"field": "address"})
			return
		}
		if address != cfg.Server.Address {
			updated.Server.Address = address
			restartRequired = true
		}
	}
	if len(patch.Port) > 0 {
		port, err := decodeNetworkPort(patch.Port)
		if err != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, "port must be a valid port or dual-port pair", map[string]interface{}{"field": "port"})
			return
		}
		if port != fmt.Sprint(cfg.Server.Port) {
			updated.Server.Port = port
			restartRequired = true
		}
	}
	if patch.TrustedProxies != nil {
		if patch.TrustedProxies.Additional != nil {
			if len(*patch.TrustedProxies.Additional) > 256 {
				RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, "trusted proxy list may contain at most 256 entries", map[string]interface{}{"field": "trusted_proxies.additional"})
				return
			}
			values := make([]string, 0, len(*patch.TrustedProxies.Additional))
			for i, value := range *patch.TrustedProxies.Additional {
				normalized, err := normalizeTrustedProxy(value)
				if err != nil {
					RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, fmt.Sprintf("invalid trusted proxy at index %d", i), map[string]interface{}{"field": "trusted_proxies.additional", "index": i})
					return
				}
				values = append(values, normalized)
			}
			updated.Server.TrustedProxies.Additional = values
		}
		if patch.TrustedProxies.ClientIPHeader != nil {
			header := strings.TrimSpace(*patch.TrustedProxies.ClientIPHeader)
			if header != "auto" && !networkHeaderToken.MatchString(header) {
				RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, "client_ip_header must be auto or a valid HTTP header token", map[string]interface{}{"field": "trusted_proxies.client_ip_header"})
				return
			}
			updated.Server.TrustedProxies.ClientIPHeader = header
		}
	}
	if err := config.SaveConfig(&updated); err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Failed to save network settings")
		return
	}
	config.SetGlobalConfig(&updated)
	if h.Blocklists != nil {
		h.Blocklists.SetProtectedRanges(updated.Server.Address, updated.Server.TrustedProxies.Additional)
	}
	RespondSuccess(w, r, "Network settings saved", map[string]interface{}{"saved": true, "restart_required": restartRequired})
}

func decodeNetworkPort(raw json.RawMessage) (interface{}, error) {
	var value interface{}
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	var text string
	switch typed := value.(type) {
	case float64:
		if typed != float64(int(typed)) {
			return nil, fmt.Errorf("port must be an integer")
		}
		text = strconv.Itoa(int(typed))
	case string:
		text = strings.TrimSpace(typed)
	default:
		return nil, fmt.Errorf("port must be a number or string")
	}
	parts := strings.Split(text, ",")
	if len(parts) < 1 || len(parts) > 2 {
		return nil, fmt.Errorf("invalid port")
	}
	for _, part := range parts {
		port, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("invalid port")
		}
	}
	if len(parts) == 1 {
		port, _ := strconv.Atoi(parts[0])
		return port, nil
	}
	return text, nil
}

func normalizeTrustedProxy(value string) (string, error) {
	value = strings.TrimSpace(value)
	if address, err := netip.ParseAddr(value); err == nil {
		return address.Unmap().String(), nil
	}
	prefix, err := netip.ParsePrefix(value)
	if err != nil || prefix != prefix.Masked() {
		return "", fmt.Errorf("invalid IP or CIDR")
	}
	return prefix.String(), nil
}
