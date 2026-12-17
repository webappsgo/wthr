package handler

import (
	"net/http"

	"github.com/webappsgo/wthr/src/config"
)

func clearSiteDataOnLogout(w http.ResponseWriter) {
	if siteDataSwitchEnabled("web.headers.clear_site_data_on_logout") {
		w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	}
}

func clearSiteDataOnAccountDelete(w http.ResponseWriter) {
	if siteDataSwitchEnabled("web.headers.clear_site_data_on_account_delete") {
		w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	}
}

func clearSiteDataOnConsentWithdrawal(w http.ResponseWriter) {
	if siteDataSwitchEnabled("web.headers.clear_site_data_on_consent_withdrawal") {
		w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	}
}

func clearSiteDataOnTokenRevocation(w http.ResponseWriter) {
	value, exists, err := config.ReadSetting("web.headers.clear_site_data_execution_contexts")
	if err != nil || !exists {
		return
	}
	enabled, ok := value.(bool)
	if ok && enabled {
		w.Header().Set("Clear-Site-Data", `"cache", "storage", "executionContexts"`)
	}
}

func siteDataSwitchEnabled(key string) bool {
	value, exists, err := config.ReadSetting(key)
	if err != nil || !exists {
		return true
	}
	enabled, ok := value.(bool)
	return !ok || enabled
}
