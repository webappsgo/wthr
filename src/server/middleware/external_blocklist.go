package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// ExternalBlocklistMiddleware applies the configured external IP sources.
func ExternalBlocklistMiddleware(manager *service.BlocklistManager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if manager == nil || !manager.Config().Enabled {
				next.ServeHTTP(w, r)
				return
			}
			matched := []string{}
			clientIP := util.TrustedGetClientIP(r)
			if address, err := netip.ParseAddr(clientIP); err == nil {
				result, err := manager.CheckIP(address.String())
				if err == nil && result.Blocked {
					matched = result.MatchedLists
				}
			}
			if len(matched) == 0 && manager.HasDomainSources() {
				for _, domain := range requestDomainTargets(r) {
					if matches := manager.CheckDomain(domain); len(matches) > 0 {
						matched = matches
						break
					}
				}
			}
			if len(matched) == 0 {
				next.ServeHTTP(w, r)
				return
			}
			manager.RecordBlocked(matched[0])
			config := manager.Config()
			if config.LogBlocked {
				log.Printf("SECURITY: external_blocklist_blocked client_ip=%s path=%s source=%s", clientIP, RedactOneShotTokenPath(r.URL.Path), matched[0])
			}
			if config.Action == "drop" {
				if hijacker, ok := w.(http.Hijacker); ok {
					connection, _, err := hijacker.Hijack()
					if err == nil {
						_ = connection.Close()
					}
				}
				return
			}
			if config.RejectMessage != "" {
				http.Error(w, config.RejectMessage, http.StatusForbidden)
				return
			}
			writeIPBlockError(w, r)
		})
	}
}

func requestDomainTargets(r *http.Request) []string {
	targets := []string{}
	origin := r.Header.Get("Origin")
	if origin == "" {
		origin = r.Header.Get("Referer")
	}
	if domain := hostFromURL(origin); domain != "" {
		targets = append(targets, domain)
	}
	addFormValues := func(values url.Values) {
		for _, email := range values["email"] {
			if at := strings.LastIndex(email, "@"); at > 0 && at < len(email)-1 {
				targets = append(targets, email[at+1:])
			}
		}
		for _, field := range []string{"url", "reported_url", "affected_endpoint", "researcher_gpg"} {
			for _, rawURL := range values[field] {
				if domain := hostFromURL(rawURL); domain != "" {
					targets = append(targets, domain)
				}
			}
		}
	}
	addFormValues(r.URL.Query())
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if r.Body != nil && (mediaType == "application/x-www-form-urlencoded" || mediaType == "application/json") {
		body, err := io.ReadAll(r.Body)
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), r.Body))
		if err == nil {
			if mediaType == "application/x-www-form-urlencoded" {
				if values, err := url.ParseQuery(string(body)); err == nil {
					addFormValues(values)
				}
			} else {
				var value interface{}
				if json.Unmarshal(body, &value) == nil {
					targets = append(targets, jsonDomainTargets(value)...)
				}
			}
		}
	}
	return targets
}

func jsonDomainTargets(value interface{}) []string {
	targets := []string{}
	switch current := value.(type) {
	case map[string]interface{}:
		for key, item := range current {
			switch key {
			case "email":
				if email, ok := item.(string); ok {
					if at := strings.LastIndex(email, "@"); at > 0 && at < len(email)-1 {
						targets = append(targets, email[at+1:])
					}
				}
			case "url", "reported_url", "affected_endpoint", "researcher_gpg":
				if rawURL, ok := item.(string); ok {
					if domain := hostFromURL(rawURL); domain != "" {
						targets = append(targets, domain)
					}
				}
			default:
				targets = append(targets, jsonDomainTargets(item)...)
			}
		}
	case []interface{}:
		for _, item := range current {
			targets = append(targets, jsonDomainTargets(item)...)
		}
	}
	return targets
}

func hostFromURL(value string) string {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Hostname() == "" {
		return ""
	}
	if _, err := netip.ParseAddr(parsed.Hostname()); err == nil {
		return ""
	}
	return parsed.Hostname()
}
