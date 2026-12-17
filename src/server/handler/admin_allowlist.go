package handler

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/netip"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
)

type allowlistView = route.AllowlistEntry

// ShowFirewall renders the read-only overview of active security protections.
func ShowFirewall(w http.ResponseWriter, r *http.Request) {
	links := []map[string]string{
		{"href": adminPagePath(r, "/security/ratelimit"), "label": Translate(r, "admin.ratelimit.title")},
		{"href": adminPagePath(r, "/network/blocklists"), "label": Translate(r, "admin.blocklists.title")},
		{"href": adminPagePath(r, "/network/geoip"), "label": Translate(r, "admin.geoip.title")},
		{"href": adminPagePath(r, "/security/blocked-ips"), "label": Translate(r, "admin.firewall.blocklist_heading")},
		{"href": adminPagePath(r, "/security/allowlist"), "label": Translate(r, "admin.allowlist.title")},
		{"href": adminPagePath(r, "/security/locked-accounts"), "label": Translate(r, "admin.locked_accounts.title")},
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_firewall.tmpl", AdminTemplateData(r, map[string]interface{}{
		"Title": Translate(r, "admin.firewall.title"),
		"Links": links,
	}))
}

// ListAllowlist returns configured trusted IPs and CIDRs.
func ListAllowlist(w http.ResponseWriter, r *http.Request) {
	RespondData(w, r, currentAllowlistViews())
}

// AddAllowlist accepts a browser form or a JSON API request.
func AddAllowlist(w http.ResponseWriter, r *http.Request) {
	var cidr, description string
	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil {
			renderAdminAllowlistPage(w, r, http.StatusBadRequest, "errors.invalid_request")
			return
		}
		cidr, description = r.PostForm.Get("cidr"), r.PostForm.Get("description")
	} else {
		var request route.AllowlistCreateRequest
		if !DecodeAndValidate(w, r, &request) {
			return
		}
		cidr, description = request.CIDR, request.Description
	}
	cidr = strings.TrimSpace(cidr)
	description = strings.TrimSpace(description)
	cidr, err := normalizeAllowlistCIDR(cidr)
	if err == nil {
		err = validateAllowlistEntry(cidr, description)
	}
	persistenceFailed := false
	if err == nil {
		cfg := config.GetGlobalConfig()
		if cfg == nil {
			err = fmt.Errorf("configuration is not initialized")
			persistenceFailed = true
		} else {
			entries := append([]config.IPAllowlistEntry(nil), cfg.Server.Security.Allowlist...)
			for _, existing := range entries {
				existingCIDR, _ := normalizeAllowlistCIDR(existing.CIDR)
				if existingCIDR == cidr {
					err = fmt.Errorf("IP or CIDR is already allowlisted")
					break
				}
			}
			if err == nil {
				entries = append(entries, config.IPAllowlistEntry{CIDR: cidr, Description: description})
				err = config.SaveIPAllowlistArea(entries)
				persistenceFailed = err != nil
				if err == nil {
					cfg.Server.Security.Allowlist = entries
					config.SetGlobalConfig(cfg)
					logSecurityAudit(r, "security.allowlist_added", cidr, "")
				}
			}
		}
	}
	if wantsFormSubmission(r) {
		if err != nil {
			status, key := http.StatusUnprocessableEntity, "errors.validation_failed"
			if persistenceFailed {
				status, key = http.StatusInternalServerError, "errors.common.internal_error"
			}
			if strings.Contains(err.Error(), "already allowlisted") {
				status, key = http.StatusConflict, "errors.invalid_request"
			}
			renderAdminAllowlistPage(w, r, status, key)
		} else {
			SetFlash(w, r, "success", "flash.settings_saved")
			http.Redirect(w, r, adminPagePath(r, "/security/allowlist"), http.StatusSeeOther)
		}
		return
	}
	if err != nil {
		if persistenceFailed {
			InternalErrorCause(w, r, "save admin allowlist", err)
			return
		}
		status := http.StatusUnprocessableEntity
		message := Translate(r, "errors.validation_failed")
		if strings.Contains(err.Error(), "already allowlisted") {
			status = http.StatusConflict
			message = Translate(r, "errors.invalid_request")
		}
		RespondError(w, r, status, "ALLOWLIST_INVALID", message)
		return
	}
	RespondCreated(w, r, "Allowlist entry added", allowlistID(cidr))
}

// RemoveAllowlist removes one entry by its stable identifier.
func RemoveAllowlist(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var err error
	persistenceFailed := false
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		err = fmt.Errorf("allowlist entry not found")
	} else {
		entries := append([]config.IPAllowlistEntry(nil), cfg.Server.Security.Allowlist...)
		found := -1
		for index, entry := range entries {
			if allowlistID(entry.CIDR) == id {
				found = index
				break
			}
		}
		if found < 0 {
			err = fmt.Errorf("allowlist entry not found")
		} else {
			removed := entries[found]
			entries = append(entries[:found], entries[found+1:]...)
			err = config.SaveIPAllowlistArea(entries)
			persistenceFailed = err != nil
			if err == nil {
				cfg.Server.Security.Allowlist = entries
				config.SetGlobalConfig(cfg)
				logSecurityAudit(r, "security.allowlist_removed", removed.CIDR, "")
			}
		}
	}
	if wantsFormSubmission(r) {
		if err != nil {
			status, key := http.StatusNotFound, "errors.not_found"
			if persistenceFailed {
				status, key = http.StatusInternalServerError, "errors.common.internal_error"
			}
			renderAdminAllowlistPage(w, r, status, key)
		} else {
			SetFlash(w, r, "success", "flash.settings_saved")
			http.Redirect(w, r, adminPagePath(r, "/security/allowlist"), http.StatusSeeOther)
		}
		return
	}
	if err != nil {
		if persistenceFailed {
			InternalErrorCause(w, r, "remove admin allowlist entry", err)
			return
		}
		RespondError(w, r, http.StatusNotFound, "ALLOWLIST_NOT_FOUND", Translate(r, "errors.not_found"))
		return
	}
	RespondSuccess(w, r, "Allowlist entry removed")
}

// CheckAllowlist reports whether an IP is covered by the configured entries.
func CheckAllowlist(w http.ResponseWriter, r *http.Request) {
	ip := strings.TrimSpace(chi.URLParam(r, "ip"))
	if parsed, err := netip.ParseAddr(ip); err == nil {
		ip = parsed.String()
	} else {
		RespondError(w, r, http.StatusBadRequest, "INVALID_IP", Translate(r, "errors.validation_failed"))
		return
	}
	RespondData(w, r, route.AllowlistCheckResponse{IP: ip, Allowlisted: config.IsIPAllowlisted(ip)})
}

// CheckAllowlistForm shows whether one address matches the configured allowlist.
func CheckAllowlistForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderAdminAllowlistCheck(w, r, http.StatusUnprocessableEntity, "", nil, "errors.validation_failed")
		return
	}
	address, err := netip.ParseAddr(strings.TrimSpace(r.PostForm.Get("ip")))
	if err != nil {
		renderAdminAllowlistCheck(w, r, http.StatusUnprocessableEntity, "", nil, "errors.validation_failed")
		return
	}
	ip := address.String()
	result := route.AllowlistCheckResponse{IP: ip, Allowlisted: config.IsIPAllowlisted(ip)}
	var match *allowlistView
	for _, entry := range currentAllowlistViews() {
		prefix, parseErr := netip.ParsePrefix(entry.CIDR)
		if parseErr == nil && prefix.Contains(address) {
			matched := entry
			match = &matched
			break
		}
	}
	renderAdminAllowlistCheck(w, r, http.StatusOK, ip, map[string]interface{}{"Result": result, "Match": match}, "")
}

func renderAdminAllowlistCheck(w http.ResponseWriter, r *http.Request, status int, ip string, result map[string]interface{}, errorKey string) {
	data := map[string]interface{}{"Title": Translate(r, "admin.allowlist.title"), "Entries": currentAllowlistViews(), "CheckIP": ip, "flash": TakeFlash(w, r)}
	if result != nil {
		data["CheckResult"] = result["Result"]
		data["CheckMatch"] = result["Match"]
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_allowlist.tmpl", AdminTemplateData(r, data))
}

func currentAllowlistViews() []allowlistView {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return []allowlistView{}
	}
	entries := make([]allowlistView, 0, len(cfg.Server.Security.Allowlist))
	for _, entry := range cfg.Server.Security.Allowlist {
		cidr, err := normalizeAllowlistCIDR(entry.CIDR)
		if err != nil {
			continue
		}
		entries = append(entries, allowlistView{ID: allowlistID(cidr), CIDR: cidr, Description: entry.Description})
	}
	return entries
}

func allowlistID(cidr string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(cidr))
}

func normalizeAllowlistCIDR(value string) (string, error) {
	if prefix, err := netip.ParsePrefix(value); err == nil {
		return prefix.Masked().String(), nil
	}
	address, err := netip.ParseAddr(value)
	if err != nil {
		return "", fmt.Errorf("a valid IP address or CIDR is required")
	}
	bits := 128
	if address.Is4() {
		bits = 32
	}
	return netip.PrefixFrom(address, bits).String(), nil
}

func validateAllowlistEntry(cidr, description string) error {
	if len(description) > 120 {
		return fmt.Errorf("description must be 120 characters or fewer")
	}
	_, err := normalizeAllowlistCIDR(cidr)
	return err
}
