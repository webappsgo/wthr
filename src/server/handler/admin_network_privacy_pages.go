package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

type privacySharingFormRow struct {
	Index     int
	Condition string
	When      string
	Data      string
}

func (h *AdminNetworkHandler) ShowAdminNetworkPage(w http.ResponseWriter, r *http.Request) {
	h.renderAdminNetworkPage(w, r, http.StatusOK, "")
}

func (h *AdminNetworkHandler) renderAdminNetworkPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalErrorCause(w, r, "load network configuration", err)
		return
	}
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	view := networkSettingsView(cfg, h)
	data := map[string]interface{}{
		"title": Translate(r, "admin.pages.network_admin"), "page": "network", "breadcrumb": "Network",
		"flash": TakeFlash(w, r), "Network": view,
		"Address": cfg.Server.Address, "Port": fmt.Sprint(cfg.Server.Port),
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middlewareRenderAdminPage(w, r, status, "admin/admin_network.tmpl", data)
}

func networkSettingsView(cfg *config.AppConfig, h *AdminNetworkHandler) route.NetworkSettingsResponse {
	listeners := make([]route.NetworkListener, 0, 2)
	httpPort, httpsPort, portErr := util.ParsePortSpec(fmt.Sprint(cfg.Server.Port))
	tlsEnabled := false
	if portErr == nil {
		switch {
		case httpsPort > 0:
			listeners = append(listeners,
				route.NetworkListener{Address: cfg.Server.Address, Port: route.NetworkPort(strconv.Itoa(httpPort)), Protocol: "http"},
				route.NetworkListener{Address: cfg.Server.Address, Port: route.NetworkPort(strconv.Itoa(httpsPort)), Protocol: "https"},
			)
			tlsEnabled = true
		case httpPort == 443 || cfg.Server.SSL.Enabled:
			listeners = append(listeners, route.NetworkListener{Address: cfg.Server.Address, Port: route.NetworkPort(strconv.Itoa(httpPort)), Protocol: "https"})
			tlsEnabled = true
		default:
			listeners = append(listeners, route.NetworkListener{Address: cfg.Server.Address, Port: route.NetworkPort(strconv.Itoa(httpPort)), Protocol: "http"})
		}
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
	if h != nil && h.Tor != nil {
		torStatus = adminTorStatus(h.Tor.GetServiceStatus())
	}
	i2pStatus := (&I2PAdminHandler{}).i2pAPIStatus()
	if h != nil && h.I2P != nil {
		i2pStatus = h.I2P.i2pAPIStatus()
	}
	return route.NetworkSettingsResponse{
		Listeners: listeners, TLS: route.NetworkTLSStatus{Enabled: tlsEnabled},
		TrustedProxies: route.NetworkTrustedProxies{Additional: additional, ClientIPHeader: header},
		Tor:            torStatus, I2P: i2pStatus,
	}
}

func (h *AdminNetworkHandler) SaveAdminNetworkForm(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, key string) { h.renderAdminNetworkPage(w, r, status, key) }
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil || r.ContentLength > 1<<20 {
		fail(http.StatusBadRequest, "errors.invalid_request")
		return
	}
	allowed := map[string]bool{"csrf_token": true, "address": true, "port": true, "proxy.trusted": true, "proxy.ip_header": true}
	for key := range r.PostForm {
		if !allowed[key] {
			fail(http.StatusBadRequest, "errors.invalid_request")
			return
		}
	}
	cfg, err := config.CurrentConfig()
	if err != nil || cfg == nil {
		fail(http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	address := strings.TrimSpace(r.PostForm.Get("address"))
	if address == "" || strings.ContainsAny(address, "\r\n\x00") {
		fail(http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	port := strings.TrimSpace(r.PostForm.Get("port"))
	if err := route.ValidateNetworkPort(port); err != nil {
		fail(http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	proxies := strings.Split(r.PostForm.Get("proxy.trusted"), "\n")
	if len(proxies) == 1 && strings.TrimSpace(proxies[0]) == "" {
		proxies = []string{}
	}
	normalized := make([]string, 0, len(proxies))
	for _, value := range proxies {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if len(normalized) >= 256 {
			fail(http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
		if parsed, parseErr := netip.ParseAddr(value); parseErr == nil {
			normalized = append(normalized, parsed.Unmap().String())
			continue
		}
		prefix, parseErr := netip.ParsePrefix(value)
		if parseErr != nil || prefix != prefix.Masked() {
			fail(http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
		normalized = append(normalized, prefix.String())
	}
	header := strings.TrimSpace(r.PostForm.Get("proxy.ip_header"))
	if header != "auto" && !networkHeaderToken.MatchString(header) {
		fail(http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	updated := *cfg
	updated.Server.Address = address
	updated.Server.Port = route.NetworkPort(port).ConfigValue()
	updated.Server.TrustedProxies.Additional = normalized
	updated.Server.TrustedProxies.ClientIPHeader = header
	if err := config.SaveConfig(&updated); err != nil {
		fail(http.StatusInternalServerError, "flash.settings_save_failed")
		return
	}
	config.SetGlobalConfig(&updated)
	if h != nil && h.Blocklists != nil {
		h.Blocklists.SetProtectedRanges(updated.Server.Address, updated.Server.TrustedProxies.Additional)
	}
	auditConfigUpdated(r, "server.network")
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, adminPagePath(r, "/network"), http.StatusSeeOther)
}

func ShowAdminPrivacyPage(w http.ResponseWriter, r *http.Request) {
	renderAdminPrivacyPage(w, r, http.StatusOK, "")
}

func renderAdminPrivacyPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalErrorCause(w, r, "load privacy configuration", err)
		return
	}
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	rows := make([]privacySharingFormRow, 20)
	for i := range rows {
		rows[i].Index = i
		if i < len(cfg.Server.Privacy.Data.Sharing) {
			item := cfg.Server.Privacy.Data.Sharing[i]
			rows[i].Condition, rows[i].When, rows[i].Data = item.Condition, item.When, item.Data
		}
	}
	data := map[string]interface{}{
		"title": Translate(r, "admin.pages.privacy_admin"), "page": "privacy", "breadcrumb": "Privacy",
		"flash": TakeFlash(w, r), "Privacy": cfg.Server.Privacy, "SharingFormRows": rows,
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middlewareRenderAdminPage(w, r, status, "admin/admin_privacy.tmpl", data)
}

func SaveAdminPrivacyForm(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, key string) { renderAdminPrivacyPage(w, r, status, key) }
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, "errors.invalid_request")
		return
	}
	patch, err := privacyFormPatch(r.PostForm)
	if err != nil {
		fail(http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	current, err := config.CurrentConfig()
	if err != nil || current == nil {
		fail(http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	merged, err := json.Marshal(current.Server.Privacy)
	if err != nil {
		fail(http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(merged, &values); err != nil {
		fail(http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	mergePrivacyJSON(values, patch)
	merged, err = json.Marshal(values)
	var updated config.PrivacyConfig
	if err != nil || json.Unmarshal(merged, &updated) != nil {
		fail(http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	updated.Content = current.Server.Privacy.Content
	if err := validatePrivacyConfig(updated); err != nil {
		fail(http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	copy := *current
	copy.Server.Privacy = updated
	if err := config.SaveConfig(&copy); err != nil {
		fail(http.StatusInternalServerError, "flash.settings_save_failed")
		return
	}
	config.SetGlobalConfig(&copy)
	auditConfigUpdated(r, "server.privacy")
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, adminPagePath(r, "/privacy"), http.StatusSeeOther)
}

func privacyFormPatch(form map[string][]string) (map[string]json.RawMessage, error) {
	paths := map[string]string{
		"privacy.data.sold": "data.sold", "privacy.data.stored_on_server": "data.stored_on_server",
		"privacy.retention.period": "retention.period", "privacy.retention.export_available": "retention.export_available",
		"privacy.retention.deletion_available":    "retention.deletion_available",
		"privacy.consent.show_until_acknowledged": "consent.show_until_acknowledged",
		"privacy.consent.message":                 "consent.message", "privacy.consent.message_if_sold": "consent.message_if_sold",
		"privacy.consent.policy_text": "consent.policy.text", "privacy.consent.policy_url": "consent.policy.url",
		"privacy.consent.policy_version": "consent.policy.version", "privacy.consent.buttons_decline": "consent.buttons.decline",
		"privacy.consent.buttons_accept": "consent.buttons.accept", "privacy.consent.show_preferences": "consent.show_preferences",
		"privacy.consent.preferences_text":    "consent.preferences_text",
		"privacy.cookies.preferences_enabled": "cookies.preferences.enabled", "privacy.cookies.analytics_enabled": "cookies.analytics.enabled",
	}
	boolean := map[string]bool{
		"privacy.data.sold": true, "privacy.data.stored_on_server": true,
		"privacy.retention.export_available": true, "privacy.retention.deletion_available": true,
		"privacy.consent.show_until_acknowledged": true, "privacy.consent.show_preferences": true,
		"privacy.cookies.preferences_enabled": true, "privacy.cookies.analytics_enabled": true,
	}
	root := map[string]interface{}{}
	for key, values := range form {
		if key == "csrf_token" {
			continue
		}
		if target, ok := paths[key]; ok {
			if (boolean[key] && len(values) == 0) || (!boolean[key] && len(values) != 1) {
				return nil, fmt.Errorf("duplicate privacy setting")
			}
			posted := values[0]
			if boolean[key] {
				posted = values[len(values)-1]
			}
			var value interface{} = posted
			if boolean[key] {
				parsed, err := config.ParseBool(posted, false)
				if err != nil {
					return nil, fmt.Errorf("invalid privacy boolean")
				}
				value = parsed
			}
			if err := setNestedPrivacyValue(root, strings.Split(target, "."), value); err != nil {
				return nil, err
			}
			continue
		}
		if key == "privacy.data.sharing" {
			continue
		}
		if !strings.HasPrefix(key, "privacy.data.sharing.") {
			return nil, fmt.Errorf("unknown privacy setting")
		}
	}
	indices := map[int]map[string]string{}
	for key, values := range form {
		if !strings.HasPrefix(key, "privacy.data.sharing.") {
			continue
		}
		parts := strings.Split(key, ".")
		if len(parts) != 5 || len(values) != 1 {
			return nil, fmt.Errorf("invalid sharing row")
		}
		index, err := strconv.Atoi(parts[3])
		if err != nil || index < 0 || index >= 20 || (parts[4] != "condition" && parts[4] != "when" && parts[4] != "data") {
			return nil, fmt.Errorf("invalid sharing row")
		}
		if indices[index] == nil {
			indices[index] = map[string]string{}
		}
		indices[index][parts[4]] = values[0]
	}
	if len(indices) > 0 {
		sharing := make([]map[string]string, 0, len(indices))
		ordered := make([]int, 0, len(indices))
		for index := range indices {
			ordered = append(ordered, index)
		}
		sort.Ints(ordered)
		for _, index := range ordered {
			row := indices[index]
			item := map[string]string{"condition": row["condition"], "when": row["when"], "data": row["data"]}
			if strings.TrimSpace(item["condition"]+item["when"]+item["data"]) == "" {
				continue
			}
			sharing = append(sharing, item)
		}
		if err := setNestedPrivacyValue(root, []string{"data", "sharing"}, sharing); err != nil {
			return nil, err
		}
	}
	encoded, err := json.Marshal(root)
	if err != nil {
		return nil, err
	}
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &patch); err != nil {
		return nil, err
	}
	if err := validatePrivacyPatchKeys(patch, ""); err != nil {
		return nil, err
	}
	return patch, nil
}

func setNestedPrivacyValue(root map[string]interface{}, path []string, value interface{}) error {
	current := root
	for _, part := range path[:len(path)-1] {
		next, ok := current[part].(map[string]interface{})
		if !ok {
			next = map[string]interface{}{}
			current[part] = next
		}
		current = next
	}
	current[path[len(path)-1]] = value
	return nil
}

func middlewareRenderAdminPage(w http.ResponseWriter, r *http.Request, status int, template string, data map[string]interface{}) {
	// Kept in the handler package so the page and its form use the same shell.
	middleware.RenderHTML(w, r, status, template, AdminTemplateData(r, data))
}
