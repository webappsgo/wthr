package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
)

func (h *LDAPAuthHandler) ShowProviders(w http.ResponseWriter, r *http.Request) {
	if h.LDAPService == nil || !h.LDAPService.Enabled() {
		http.NotFound(w, r)
		return
	}
	providers := make([]map[string]string, 0)
	for _, provider := range h.LDAPService.ProviderConfigs() {
		if provider.Enabled {
			label := provider.DisplayName
			if label == "" {
				label = provider.Name
			}
			providers = append(providers, map[string]string{"Name": provider.Name, "DisplayName": label})
		}
	}
	if len(providers) == 0 {
		http.NotFound(w, r)
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/ldap_providers.tmpl", PublicTemplateData(r, map[string]interface{}{"providers": providers}))
}

func (h *LDAPAuthHandler) ListProvidersAPI(w http.ResponseWriter, r *http.Request) {
	providers := make([]route.LDAPLoginProvider, 0)
	if h.LDAPService != nil && h.LDAPService.Enabled() {
		for _, provider := range h.LDAPService.ProviderConfigs() {
			if !provider.Enabled {
				continue
			}
			label := provider.DisplayName
			if label == "" {
				label = provider.Name
			}
			providers = append(providers, route.LDAPLoginProvider{ID: provider.Name, DisplayName: label})
		}
	}
	RespondData(w, r, route.LDAPLoginProvidersResponse{Providers: providers})
}

func (h *LDAPAuthHandler) ExchangeAPILogin(w http.ResponseWriter, r *http.Request) {
	if h.OIDC == nil {
		RespondError(w, r, http.StatusServiceUnavailable, ErrServiceUnavail, Translate(r, "errors.service_unavailable"))
		return
	}
	h.OIDC.ExchangeAPILogin(w, r)
}

func (h *LDAPAuthHandler) ShowProviderLogin(w http.ResponseWriter, r *http.Request) {
	if h.LDAPService == nil {
		http.NotFound(w, r)
		return
	}
	provider, err := h.LDAPService.ProviderConfig(chi.URLParam(r, "provider"))
	if err != nil || !h.LDAPService.Enabled() || !provider.Enabled {
		http.NotFound(w, r)
		return
	}
	label := provider.DisplayName
	if label == "" {
		label = provider.Name
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/ldap_login.tmpl", PublicTemplateData(r, map[string]interface{}{"provider": provider.Name, "display_name": label}))
}
