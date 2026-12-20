package pwa

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/server/buildstamp"
)

func TestServiceWorkerRendersStamp(t *testing.T) {
	buildstamp.Set("2.0.0", "abc1234")
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/sw.js", nil)
	r.Header.Set("If-None-Match", buildstamp.ETag())
	ServiceWorker(w, r)

	body := w.Body.String()
	if strings.Contains(body, "{asset_stamp}") || strings.Contains(body, "{app_name}") {
		t.Fatal("placeholders left in /sw.js")
	}
	if !strings.Contains(body, "'2.0.0-abc1234'") || !strings.Contains(body, "wthr-cache-") {
		t.Fatalf("stamp or cache name missing: %s", body[:200])
	}
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-cache" || w.Header().Get("ETag") != buildstamp.ETag() {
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

// TestServiceWorkerFollowsLifecycleRules checks the AI.md requirements safety rules: an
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
	if !strings.Contains(body, "async function offlineFallbackResponse(request)") || !strings.Contains(body, "offline-strings.json") {
		t.Error("the offline document must be synthesized from the translated strings stored by the page")
	}
	for _, required := range []string{"OFFLINE_STRINGS", "self.navigator.onLine === false", "offline ? strings.message : strings.unavailable_message", "unavailable_title", "unavailable_heading", "color-scheme", "http-equiv=\"refresh\"", "strings.reload"} {
		if !strings.Contains(body, required) {
			t.Errorf("offline fallback is missing %q", required)
		}
	}
	for _, required := range []string{"OFFLINE_VARIANT", "X-Offline-Variant", "X-Offline-Cache", "/__offline/", "currentVariant(cache)", "deleteOfflineCopies(cache, url)"} {
		if !strings.Contains(body, required) {
			t.Errorf("offline variant behavior is missing %q", required)
		}
	}
}

func TestAppBootWatchdogRecoversFromStaleStorage(t *testing.T) {
	app, err := os.ReadFile(filepath.Join("..", "static", "js", "app.js"))
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	for _, required := range []string{"setTimeout(function ()", "}, 10000)", "sessionStorage.getItem('wthr_recovered')", "getRegistrations()", "win.caches.keys()", "showBootFailure()", "wthr-offline-' + name", "type: 'OFFLINE_STRINGS'"} {
		if !strings.Contains(string(app), required) {
			t.Errorf("boot watchdog is missing %q", required)
		}
	}
}

func TestOfflineVariantIsRenderedAndReportedByThePage(t *testing.T) {
	head, err := os.ReadFile(filepath.Join("..", "template", "partial", "head.tmpl"))
	if err != nil {
		t.Fatalf("read shared head: %v", err)
	}
	app, err := os.ReadFile(filepath.Join("..", "static", "js", "app.js"))
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	for _, source := range []struct {
		name string
		body string
		want string
	}{
		{name: "shared head", body: string(head), want: `<meta name="offline-variant" content="{{.server.OfflineVariant}}">`},
		{name: "page worker message", body: string(app), want: `type: 'OFFLINE_VARIANT'`},
		{name: "private page clears active variant", body: string(app), want: `variant: variantMeta ? variantMeta.content : ''`},
	} {
		if !strings.Contains(source.body, source.want) {
			t.Errorf("%s is missing %q", source.name, source.want)
		}
	}
}

func TestAppUpdateLifecycleWaitsForAcceptance(t *testing.T) {
	app, err := os.ReadFile(filepath.Join("..", "static", "js", "app.js"))
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	dock, err := os.ReadFile(filepath.Join("..", "template", "partial", "banner_dock.tmpl"))
	if err != nil {
		t.Fatalf("read banner dock: %v", err)
	}
	for _, required := range []string{"registration.addEventListener('updatefound'", "registration.waiting", "type: 'SKIP_WAITING'", "controllerchange", "}, 5000)", "display-mode: standalone", "data-update-banner", "X-Build", "wthr-build-stamp"} {
		if !strings.Contains(string(app), required) {
			t.Errorf("app update flow is missing %q", required)
		}
	}
	for _, required := range []string{"updateViaCache: 'none'", "registration.update().catch", "doc.visibilityState === 'visible'", "win.addEventListener('online', checkForUpdate)", "win.setInterval(checkForUpdate, 60 * 60 * 1000)", "acceptUpdate(registration.waiting)"} {
		if !strings.Contains(string(app), required) {
			t.Errorf("app update discovery is missing %q", required)
		}
	}
	for _, required := range []string{"meta[name=\"service-worker\"][content=\"required\"]", "if (!installed && !workerRequired)", "navigator.serviceWorker.getRegistrations()", "name.startsWith('wthr-')", "registration.unregister()"} {
		if !strings.Contains(string(app), required) {
			t.Errorf("app service worker ownership is missing %q", required)
		}
	}
	if !strings.Contains(string(dock), `data-update-later="{{t .lang "update.later"}}"`) {
		t.Error("banner dock is missing its translated later label")
	}
}
