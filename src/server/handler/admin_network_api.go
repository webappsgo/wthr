package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

var networkHeaderToken = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]{1,64}$")

type AdminNetworkHandler struct {
	Tor        *TorAdminHandler
	I2P        *I2PAdminHandler
	Blocklists *service.BlocklistManager
}

// GetNetworkSettingsAPI returns the active listener and network policy state.
func (h *AdminNetworkHandler) GetNetworkSettingsAPI(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.CurrentConfig()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.internal_error"))
		return
	}
	port := route.NetworkPort(fmt.Sprint(cfg.Server.Port))
	listeners := []route.NetworkListener{{Address: cfg.Server.Address, Port: port, Protocol: "http"}}
	if cfg.Server.SSL.Enabled {
		listeners = append(listeners, route.NetworkListener{Address: cfg.Server.Address, Port: port, Protocol: "https"})
	}
	additional := cfg.Server.TrustedProxies.Additional
	if additional == nil {
		additional = []string{}
	}
	header := cfg.Server.TrustedProxies.ClientIPHeader
	if header == "" {
		header = "auto"
	}
	torStatus := route.AdminTorStatus{State: "disabled"}
	if cfg.Server.Tor.Enabled {
		torStatus.State = "unavailable"
	}
	if h.Tor != nil {
		torStatus = adminTorStatus(h.Tor.GetServiceStatus())
	}
	i2pStatus := (&I2PAdminHandler{}).i2pAPIStatus()
	if h.I2P != nil {
		i2pStatus = h.I2P.i2pAPIStatus()
	}
	RespondSuccessData(w, r, route.NetworkSettingsResponse{
		Listeners:      listeners,
		TLS:            route.NetworkTLSStatus{Enabled: cfg.Server.SSL.Enabled},
		TrustedProxies: route.NetworkTrustedProxies{Additional: additional, ClientIPHeader: header},
		Tor:            torStatus,
		I2P:            i2pStatus,
	})
}

// PatchNetworkSettingsAPI validates and persists editable listener and proxy settings.
func (h *AdminNetworkHandler) PatchNetworkSettingsAPI(w http.ResponseWriter, r *http.Request) {
	var patch route.NetworkSettingsPatch
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&patch); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			RespondError(w, r, http.StatusRequestEntityTooLarge, ErrBadRequest, Translate(r, "errors.invalid_request_body"))
			return
		}
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.invalid_request_body"))
		return
	}
	if err := decoder.Decode(new(interface{})); err != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			RespondError(w, r, http.StatusRequestEntityTooLarge, ErrBadRequest, Translate(r, "errors.invalid_request_body"))
			return
		}
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.invalid_request_body"))
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.internal_error"))
		return
	}
	updated := *cfg
	restartRequired := false
	if patch.Address != nil {
		address := strings.TrimSpace(*patch.Address)
		if address == "" || strings.ContainsAny(address, "\r\n\x00") {
			RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "address"})
			return
		}
		if address != cfg.Server.Address {
			updated.Server.Address = address
			restartRequired = true
		}
	}
	if patch.Port != nil {
		port := strings.TrimSpace(string(*patch.Port))
		if port != fmt.Sprint(cfg.Server.Port) {
			updated.Server.Port = patch.Port.ConfigValue()
			restartRequired = true
		}
	}
	if patch.TrustedProxies != nil {
		if patch.TrustedProxies.Additional != nil {
			if len(*patch.TrustedProxies.Additional) > 256 {
				RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "trusted_proxies.additional"})
				return
			}
			values := make([]string, 0, len(*patch.TrustedProxies.Additional))
			for i, value := range *patch.TrustedProxies.Additional {
				normalized, err := normalizeTrustedProxy(value)
				if err != nil {
					RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "trusted_proxies.additional", "index": i})
					return
				}
				values = append(values, normalized)
			}
			updated.Server.TrustedProxies.Additional = values
		}
		if patch.TrustedProxies.ClientIPHeader != nil {
			header := strings.TrimSpace(*patch.TrustedProxies.ClientIPHeader)
			if header != "auto" && !networkHeaderToken.MatchString(header) {
				RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "trusted_proxies.client_ip_header"})
				return
			}
			updated.Server.TrustedProxies.ClientIPHeader = header
		}
	}
	if err := config.SaveConfig(&updated); err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.internal_error"))
		return
	}
	config.SetGlobalConfig(&updated)
	if h.Blocklists != nil {
		h.Blocklists.SetProtectedRanges(updated.Server.Address, updated.Server.TrustedProxies.Additional)
	}
	RespondSuccessData(w, r, route.NetworkSettingsUpdateResponse{Saved: true, RestartRequired: restartRequired})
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
