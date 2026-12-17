package httputil

import (
	"mime"
	"net/http"
	"strconv"
	"strings"
)

// httpToolAgents is the AI.md requirements denylist of non-interactive HTTP clients.
// Any User-Agent not matched here is treated as a browser.
var httpToolAgents = []string{
	"curl/", "wget/", "httpie/", "xh/", "hurl/", "libcurl/",
	"python-requests/", "python-urllib/", "python-httpx/", "aiohttp/", "urllib3/",
	"go-http-client/", "go-resty/", "fasthttp", "reqwest/", "ureq/", "hyper/",
	"axios/", "node-fetch/", "undici", "superagent/", "deno/", "bun/",
	"okhttp/", "apache-httpclient/", "java/", "guzzlehttp/", "libwww-perl/", "lwp-trivial/", "faraday", "dart/", "windowspowershell/",
	"postmanruntime/", "insomnia/", "bruno-runtime/", "k6/",
}

// textBrowserAgents are interactive text-mode browsers that receive no-JS HTML.
var textBrowserAgents = []string{
	"lynx/", "w3m/", "links ", "links/", "elinks/", "browsh/", "carbonyl/", "netsurf",
}

// IsHTTPTool reports whether the request came from a recognized non-interactive
// HTTP tool, which AI.md answers with formatted text on frontend routes.
func IsHTTPTool(r *http.Request) bool {
	ua := strings.ToLower(r.Header.Get("User-Agent"))
	if ua == "" {
		return false
	}
	for _, tool := range httpToolAgents {
		if strings.Contains(ua, tool) {
			return true
		}
	}

	return false
}

// IsTextBrowser reports whether the request came from a text-mode browser,
// which receives regular no-JavaScript HTML.
func IsTextBrowser(r *http.Request) bool {
	ua := strings.ToLower(r.Header.Get("User-Agent"))
	for _, name := range textBrowserAgents {
		if strings.Contains(ua, name) {
			return true
		}
	}

	return false
}

// FrontendWantsText applies the frontend negotiation chain to a request whose
// page is already rendered as HTML.
func FrontendWantsText(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	switch {
	case acceptsExplicit(accept, "application/json"), acceptsExplicit(accept, "text/html"):
		return false
	case acceptsExplicit(accept, "text/plain"):
		return true
	case strings.HasPrefix(r.Header.Get("User-Agent"), "wthr-cli/"):
		return false
	case IsTextBrowser(r):
		return false
	}

	return IsHTTPTool(r)
}

func acceptsExplicit(accept, mediaType string) bool {
	for _, part := range strings.Split(accept, ",") {
		matchedType, params, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil || !strings.EqualFold(matchedType, mediaType) {
			continue
		}
		if quality, ok := params["q"]; ok {
			value, err := strconv.ParseFloat(quality, 64)
			if err != nil || value <= 0 || value > 1 {
				continue
			}
		}
		return true
	}
	return false
}
