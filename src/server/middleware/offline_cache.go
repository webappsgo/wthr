package middleware

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var offlineLanguagePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{2,35}$`)

// OfflinePageEligible restricts offline copies to public pages whose rendered
// content is independent of identity and contains no page-specific forms.
func OfflinePageEligible(r *http.Request) bool {
	if r == nil || r.Method != http.MethodGet {
		return false
	}
	switch r.URL.Path {
	case "/server/about", "/server/privacy", "/server/terms", "/server/help":
	default:
		return false
	}
	for _, cookie := range r.Cookies() {
		if isSessionCookieName(cookie.Name) || cookie.Name == "owner_token" || cookie.Name == "partial_session" {
			return false
		}
		switch cookie.Name {
		case "theme", "lang", "cookie_consent", CurrentCSRFConfig().CookieName:
		default:
			return false
		}
	}
	return true
}

func offlineVariant(r *http.Request, theme, language string) string {
	if !offlineLanguagePattern.MatchString(language) {
		language = "en"
	}
	analytics, preferences := false, false
	if cookie, err := r.Cookie("cookie_consent"); err == nil {
		if value, err := url.QueryUnescape(cookie.Value); err == nil {
			var consent struct {
				Analytics   bool `json:"analytics"`
				Preferences bool `json:"preferences"`
			}
			if json.Unmarshal([]byte(value), &consent) == nil {
				analytics = consent.Analytics && !GPCOptOut(r)
				preferences = consent.Preferences && !GPCOptOut(r)
			}
		}
	}
	analyticsBit, preferencesBit := 0, 0
	if analytics {
		analyticsBit = 1
	}
	if preferences {
		preferencesBit = 1
	}
	consent := "a" + strconv.Itoa(analyticsBit) + "_p" + strconv.Itoa(preferencesBit)
	if theme != "dark" && theme != "light" && theme != "auto" {
		theme = "dark"
	}
	return theme + "." + language + "." + consent
}

// OfflineCacheHeaders marks only successful, eligible HTML page responses for
// the service worker. HTTP caches still vary by cookies and language.
func OfflineCacheHeaders() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !OfflinePageEligible(r) {
				next.ServeHTTP(w, r)
				return
			}
			variant := ""
			if server, ok := GetServerContext(r.Context()); ok {
				variant = offlineVariant(r, server.Theme, server.Lang)
			}
			if variant == "" {
				next.ServeHTTP(w, r)
				return
			}
			writer := &offlineHeaderWriter{ResponseWriter: w, variant: variant}
			next.ServeHTTP(writer, r)
		})
	}
}

type offlineHeaderWriter struct {
	http.ResponseWriter
	variant string
	wrote   bool
}

func (w *offlineHeaderWriter) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	if status == http.StatusOK && strings.Contains(strings.ToLower(w.Header().Get("Content-Type")), "text/html") {
		w.Header().Set("X-Offline-Cache", "public")
		w.Header().Set("X-Offline-Variant", w.variant)
		w.Header().Add("Vary", "Cookie")
		w.Header().Add("Vary", "Accept-Language")
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *offlineHeaderWriter) Write(body []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}

func (w *offlineHeaderWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
