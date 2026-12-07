package pwa

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/server/buildstamp"
)

func TestServiceWorkerRendersStamp(t *testing.T) {
	buildstamp.Set("2.0.0", "abc1234")
	w := httptest.NewRecorder()
	ServiceWorker(w, httptest.NewRequest(http.MethodGet, "/sw.js", nil))

	body := w.Body.String()
	if strings.Contains(body, "{asset_stamp}") || strings.Contains(body, "{app_name}") {
		t.Fatal("placeholders left in /sw.js")
	}
	if !strings.Contains(body, "'2.0.0-abc1234'") || !strings.Contains(body, "wthr-cache-") {
		t.Fatalf("stamp or cache name missing: %s", body[:200])
	}
	if w.Header().Get("Cache-Control") != "no-cache" || w.Header().Get("ETag") != `"2.0.0-abc1234"` {
		t.Fatalf("headers = %v", w.Header())
	}
}

func TestNotModifiedOnMatchingETag(t *testing.T) {
	buildstamp.Set("2.0.0", "abc1234")
	r := httptest.NewRequest(http.MethodGet, "/manifest.json", nil)
	r.Header.Set("If-None-Match", buildstamp.ETag())
	w := httptest.NewRecorder()
	Manifest(w, r)
	if w.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want 304", w.Code)
	}
}

func TestManifestIsValidJSON(t *testing.T) {
	var m map[string]interface{}
	if err := json.Unmarshal(manifestSource, &m); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"name", "short_name", "start_url", "display", "icons"} {
		if m[key] == nil {
			t.Errorf("manifest missing %s", key)
		}
	}
}

func TestStaticCache(t *testing.T) {
	buildstamp.Set("2.0.0", "abc1234")
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})

	w := httptest.NewRecorder()
	StaticCache(next).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x.css?v=2.0.0-abc1234", nil))
	if got := w.Header().Get("Cache-Control"); !strings.Contains(got, "immutable") {
		t.Fatalf("matching stamp = %q", got)
	}

	w = httptest.NewRecorder()
	StaticCache(next).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x.css?v=old", nil))
	if got := w.Header().Get("Cache-Control"); got != "no-cache" || w.Header().Get("ETag") == "" {
		t.Fatalf("mismatched stamp = %q", got)
	}
}

// TestServiceWorkerFollowsLifecycleRules checks the AI.md PART 16 safety rules: an
// updated worker waits for the user, navigations are bounded, and a redirect or an
// error response is never cached.
func TestServiceWorkerFollowsLifecycleRules(t *testing.T) {
	w := httptest.NewRecorder()
	ServiceWorker(w, httptest.NewRequest(http.MethodGet, "/sw.js", nil))
	body := w.Body.String()

	install := body[strings.Index(body, "'install'"):strings.Index(body, "'activate'")]
	if strings.Contains(install, "self.skipWaiting()") {
		t.Error("install must not call skipWaiting: an updated worker waits for the update prompt")
	}
	if !strings.Contains(body, "NAV_TIMEOUT_MS = 8000") || !strings.Contains(body, "async function fetchNavigation(request)") {
		t.Error("navigations must use the bounded retry helper")
	}
	if !strings.Contains(body, "const remaining = deadline - Date.now()") || !strings.Contains(body, "if (remaining <= 0) throw error") || !strings.Contains(body, "return withTimeout(fetch(request), remaining)") {
		t.Error("navigation retries must use only the remaining time and must not retry after timeout")
	}
	if !strings.Contains(body, "fetchNavigation(request)") {
		t.Error("navigation fetch must use the retry helper")
	}
	if got := strings.Count(body, "response.ok && !response.redirected"); got != 3 {
		t.Errorf("navigation, static, and generated CSS caching must skip redirects and errors, found %d guards", got)
	}
	runtimeCSS := strings.Index(body, "url.pathname === '/static/css/runtime.css'")
	if runtimeCSS < 0 {
		t.Fatal("runtime CSS must have its own network-first cache rule")
	}
	runtimeRule := body[runtimeCSS:]
	if fetch := strings.Index(runtimeRule, "fetch(request)"); fetch < 0 || strings.Index(runtimeRule, "caches.match(request)") < fetch {
		t.Error("runtime CSS must try the network before reading its cached copy")
	}
	if !strings.Contains(body, "type === 'SKIP_WAITING'") {
		t.Error("the worker must still honor SKIP_WAITING from the update prompt")
	}
	if strings.Contains(body, "'/offline.html'") {
		t.Error("the worker must synthesize its offline document instead of precaching a static page")
	}
	if !strings.Contains(body, "async function offlineFallbackResponse()") || !strings.Contains(body, "offline-strings.json") {
		t.Error("the offline document must be synthesized from the translated strings stored by the page")
	}
}
