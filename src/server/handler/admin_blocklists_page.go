package handler

import (
	"net/http"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/server/middleware"
)

// ShowBlocklists renders the blocklist settings and source management page.
func (h *AdminBlocklistHandler) ShowBlocklists(w http.ResponseWriter, r *http.Request) {
	h.renderBlocklistsPage(w, r, http.StatusOK, "")
}

func (h *AdminBlocklistHandler) renderBlocklistsPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	cfg := h.Manager.Config()
	sources := h.Manager.Sources()
	totalRules := 0
	var lastUpdated *time.Time
	for _, source := range sources {
		totalRules += source.RuleCount
		if source.LastUpdated != nil && (lastUpdated == nil || source.LastUpdated.After(*lastUpdated)) {
			lastUpdated = source.LastUpdated
		}
	}
	var checked interface{}
	if address := strings.TrimSpace(r.URL.Query().Get("ip")); address != "" {
		result, err := h.Manager.CheckIP(address)
		if err != nil {
			checked = map[string]string{"IP": address, "Error": "invalid"}
		} else {
			checked = map[string]interface{}{"IP": result.IP, "Blocked": result.Blocked, "MatchedLists": strings.Join(result.MatchedLists, ", "), "MatchedRange": result.MatchedRange}
		}
	}
	middleware.RenderHTML(w, r, status, "admin/admin_blocklists.tmpl", AdminTemplateData(r, map[string]interface{}{
		"Title": "Blocklists", "Config": cfg, "Sources": sources,
		"TotalRules": totalRules, "BlockedToday": h.Manager.BlockedToday(),
		"LastUpdated": lastUpdated, "Checked": checked,
		"flash": TakeFlash(w, r), "form_error": func() string {
			if errorKey == "" {
				return ""
			}
			return Translate(r, errorKey)
		}(),
	}))
}

func (h *AdminBlocklistHandler) refuseBlocklistForm(w http.ResponseWriter, r *http.Request, status int) {
	h.renderBlocklistsPage(w, r, status, "flash.settings_save_failed")
}
