//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/sha512"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	cdplog "github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/webappsgo/wthr/src/util"
	"gopkg.in/yaml.v3"
)

const adminPassword = "Wthr-E2E-Admin-Password-93!"
const e2eSetupToken = "00112233445566778899aabbccddeeff"

var (
	baseURL             string
	chromeURL           string
	serverCmd           *exec.Cmd
	serverLog           *os.File
	serverDir           string
	artifactDir         string
	geometryFailureKeys sync.Map
)

var geometryFailureNumber = regexp.MustCompile(`\d+(?:\.\d+)?`)

const axeCoreVersion = "4.14.1"
const axeCoreIntegrity = "sha512-5j5ln5gG165b1AiZBDsIcaUGLFRCsBs/Gj7fXq9Qv1w6cQSnJGMpO0rRt3xmGg1OQOhQ3sid6dbs5wqME6mvFw=="

//go:embed vendor/axe.min.js
var axeCoreSource string

func TestPinnedAxeCoreAsset(t *testing.T) {
	digest := sha512.Sum512([]byte(axeCoreSource))
	actual := "sha512-" + base64.StdEncoding.EncodeToString(digest[:])
	if actual != axeCoreIntegrity {
		t.Fatalf("vendored axe-core %s integrity = %s", axeCoreVersion, actual)
	}
}

func TestServerAddressDiscoveryIdentity(t *testing.T) {
	response, err := http.Get(baseURL + "/api/autodiscover")
	if err != nil {
		t.Fatalf("request server discovery: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("discovery status = %d, want 200", response.StatusCode)
	}
	var discovery struct {
		OK   bool `json:"ok"`
		Data struct {
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&discovery); err != nil {
		t.Fatalf("decode server discovery: %v", err)
	}
	if !discovery.OK || discovery.Data.Name != util.ProjectName {
		t.Fatal("discovery identity did not match this project")
	}
}

func TestMain(m *testing.M) {
	var err error
	baseURL = strings.TrimRight(os.Getenv("WTHR_E2E_BASE_URL"), "/")
	chromeURL = os.Getenv("WTHR_E2E_CHROME_WS_URL")
	binary := os.Getenv("WTHR_E2E_SERVER_BINARY")
	if baseURL == "auto" {
		port := os.Getenv("WTHR_E2E_SERVER_PORT")
		if port == "" {
			port = "64127"
		}
		ip, err := containerIPv4()
		if err != nil {
			fmt.Fprintln(os.Stderr, "find the E2E container address:", err)
			os.Exit(2)
		}
		baseURL = "http://" + net.JoinHostPort(ip, port)
	}
	if baseURL == "" || chromeURL == "" || binary == "" {
		fmt.Fprintln(os.Stderr, "WTHR_E2E_BASE_URL, WTHR_E2E_CHROME_WS_URL, and WTHR_E2E_SERVER_BINARY are required")
		os.Exit(2)
	}
	if err := waitForChrome(); err != nil {
		fmt.Fprintln(os.Stderr, "connect to headless Chromium:", err)
		os.Exit(1)
	}

	projectTmpDir := os.Getenv("PROJECT_TMP_DIR")
	if projectTmpDir == "" {
		fmt.Fprintln(os.Stderr, "PROJECT_TMP_DIR is required for E2E runtime data")
		os.Exit(2)
	}
	tempBase := filepath.Join(projectTmpDir, "runs")
	if err = os.MkdirAll(tempBase, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "create E2E temp root:", err)
		os.Exit(2)
	}
	internalName := os.Getenv("INTERNAL_NAME")
	if internalName == "" {
		fmt.Fprintln(os.Stderr, "INTERNAL_NAME is required for E2E runtime data")
		os.Exit(2)
	}
	serverDir, err = os.MkdirTemp(tempBase, internalName+"-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "create E2E server temp directory:", err)
		os.Exit(2)
	}
	if err := os.Chmod(serverDir, 0o711); err != nil {
		fmt.Fprintln(os.Stderr, "allow the service account to traverse the E2E directory:", err)
		os.Exit(2)
	}
	artifactDir = filepath.Join(serverDir, "artifacts")
	if err = os.MkdirAll(artifactDir, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "create E2E artifact directory:", err)
		os.Exit(2)
	}
	if err = startServer(binary); err != nil {
		fmt.Fprintln(os.Stderr, "start E2E server:", err)
		stopServer()
		preserveServerLog(binary)
		fmt.Fprintln(os.Stderr, "server logs retained at", filepath.Join(serverDir, "server.log"))
		os.Exit(1)
	}
	if err = createAdmin(); err != nil {
		fmt.Fprintln(os.Stderr, "prepare E2E admin:", err)
		stopServer()
		preserveServerLog(binary)
		fmt.Fprintln(os.Stderr, "server logs retained at", filepath.Join(serverDir, "server.log"))
		os.Exit(1)
	}

	code := m.Run()
	stopServer()
	if code == 0 {
		_ = os.RemoveAll(serverDir)
	} else {
		preserveServerLog(binary)
		fmt.Fprintln(os.Stderr, "E2E artifacts retained at", serverDir)
	}
	os.Exit(code)
}

func containerIPv4() (string, error) {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return "", err
	}
	for _, address := range addresses {
		ipNet, ok := address.(*net.IPNet)
		if !ok || ipNet.IP.IsLoopback() {
			continue
		}
		if ip := ipNet.IP.To4(); ip != nil {
			return ip.String(), nil
		}
	}
	return "", fmt.Errorf("no non-loopback IPv4 address is available")
}

func preserveServerLog(binary string) {
	contents, err := os.ReadFile(filepath.Join(serverDir, "server.log"))
	if err != nil {
		return
	}
	destination := filepath.Join(filepath.Dir(binary), "e2e-server.log")
	if err := os.WriteFile(destination, contents, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "could not preserve E2E server log:", err)
	}
}

func startServer(binary string) error {
	for _, dir := range []string{"config", "data", "log", "cache", "backup"} {
		if err := os.MkdirAll(filepath.Join(serverDir, dir), 0o700); err != nil {
			return fmt.Errorf("create %s directory: %w", dir, err)
		}
	}
	config := "server:\n  database:\n    sync:\n      enabled: false\n  rate_limit:\n    read:\n      requests: 10000\n      window: 60\n    global_burst: 10000\n  tor:\n    enabled: false\n  i2p:\n    enabled: false\n  scheduler:\n    timezone: UTC\n    catch_up_window: 0s\n  privacy:\n    consent:\n      message: \"We use cookies for essential functionality and, with your consent, analytics. Your data is never sold.\"\n      policy:\n        text: Privacy Policy\n        url: /server/privacy\n      buttons:\n        decline: Decline\n        accept: I Agree\n      show_preferences: true\n      preferences_text: Manage Preferences\nuser:\n  enabled: true\n  registration:\n    mode: open\n    require_email_verification: false\n"
	if err := os.WriteFile(filepath.Join(serverDir, "config", "server.yml"), []byte(config), 0o600); err != nil {
		return fmt.Errorf("write isolated E2E config: %w", err)
	}
	var err error
	serverLog, err = os.OpenFile(filepath.Join(serverDir, "server.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open server log: %w", err)
	}
	port := os.Getenv("WTHR_E2E_SERVER_PORT")
	if port == "" {
		port = "64127"
	}
	serverCmd = exec.Command(binary,
		"--mode", "development",
		"--config", filepath.Join(serverDir, "config"),
		"--data", filepath.Join(serverDir, "data"),
		"--log", filepath.Join(serverDir, "log"),
		"--cache", filepath.Join(serverDir, "cache"),
		"--backup", filepath.Join(serverDir, "backup"),
		"--address", "0.0.0.0",
		"--port", port,
		"--debug",
	)
	serverCmd.Stdout = serverLog
	serverCmd.Stderr = serverLog
	if err := serverCmd.Start(); err != nil {
		return fmt.Errorf("launch server process: %w", err)
	}

	client := &http.Client{Timeout: 3 * time.Second}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		response, err := client.Get(baseURL + "/server/healthz")
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				setupTokenPath := filepath.Join(serverDir, "config", "setup_token.txt")
				setupTokenDeadline := time.Now().Add(60 * time.Second)
				for !util.SetupTokenExists(filepath.Dir(setupTokenPath)) && time.Now().Before(setupTokenDeadline) {
					time.Sleep(50 * time.Millisecond)
				}
				if !util.SetupTokenExists(filepath.Dir(setupTokenPath)) {
					return fmt.Errorf("server did not persist the pending setup token hash before the 60 second deadline")
				}
				if err := os.WriteFile(setupTokenPath, []byte(util.HashSetupToken(e2eSetupToken)), 0o600); err != nil {
					return fmt.Errorf("seed isolated E2E setup token: %w", err)
				}
				return nil
			}
		}
		if err := serverCmd.Process.Signal(syscall.Signal(0)); err != nil {
			return fmt.Errorf("server exited before becoming ready: %w", err)
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("server did not answer health checks before the 60 second deadline")
}

func waitForChrome() error {
	deadline := time.Now().Add(60 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		allocCtx, cancelAlloc := chromedp.NewRemoteAllocator(ctx, chromeURL)
		browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
		err := chromedp.Run(browserCtx, chromedp.Navigate("about:blank"))
		lastErr = err
		cancelBrowser()
		cancelAlloc()
		cancel()
		if err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("browser did not answer within 60 seconds: %w", lastErr)
}

func createAdmin() error {
	logData, err := os.ReadFile(filepath.Join(serverDir, "server.log"))
	if err != nil {
		return fmt.Errorf("read isolated server log: %w", err)
	}
	if bytes.Contains(logData, []byte(e2eSetupToken)) {
		return fmt.Errorf("setup token was written to the server log")
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return fmt.Errorf("create setup cookie jar: %w", err)
	}
	client := &http.Client{Jar: jar, Timeout: 15 * time.Second}
	setupAPI := baseURL + "/api/v1/server/administration/setup"
	verifyRequest, err := http.NewRequest(http.MethodPost, setupAPI+"/verify", nil)
	if err != nil {
		return fmt.Errorf("create setup verification request: %w", err)
	}
	verifyRequest.Header.Set("Authorization", "Bearer "+e2eSetupToken)
	response, err := client.Do(verifyRequest)
	if err != nil {
		return fmt.Errorf("verify setup token: %w", err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("verify setup token returned HTTP %d", response.StatusCode)
	}
	account, err := json.Marshal(map[string]string{
		"username":         "e2eadmin",
		"email":            "admin@wthr.test",
		"password":         adminPassword,
		"confirm_password": adminPassword,
	})
	if err != nil {
		return fmt.Errorf("encode E2E admin account: %w", err)
	}
	request, err := http.NewRequest(http.MethodPost, setupAPI+"/account", bytes.NewReader(account))
	if err != nil {
		return fmt.Errorf("create setup account request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+e2eSetupToken)
	request.Header.Set("Content-Type", "application/json")
	response, err = client.Do(request)
	if err != nil {
		return fmt.Errorf("create E2E admin account: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("create E2E admin returned HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	_ = response.Body.Close()

	postSetupStep := func(path, payload string) ([]byte, error) {
		request, err := http.NewRequest(http.MethodPost, setupAPI+path, strings.NewReader(payload))
		if err != nil {
			return nil, err
		}
		request.Header.Set("Authorization", "Bearer "+e2eSetupToken)
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			return nil, err
		}
		defer response.Body.Close()
		body, err := io.ReadAll(io.LimitReader(response.Body, 4096))
		if err != nil {
			return nil, err
		}
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("setup step %s returned HTTP %d", path, response.StatusCode)
		}
		return body, nil
	}

	tokenBody, err := postSetupStep("/token", "{}")
	if err != nil {
		return err
	}
	var tokenResponse struct {
		OK   bool `json:"ok"`
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(tokenBody, &tokenResponse); err != nil || !tokenResponse.OK || tokenResponse.Data.Token == "" {
		return fmt.Errorf("setup token step did not disclose the one-time API token")
	}
	for _, step := range []struct {
		path    string
		payload string
	}{
		{path: "/config", payload: `{"app_name":"Weather","domain":"","mode":"development"}`},
		{path: "/security", payload: `{"two_factor":false}`},
		{path: "/services", payload: `{"enable_ssl":false,"enable_letsencrypt":false}`},
		{path: "/complete", payload: `{}`},
	} {
		if _, err := postSetupStep(step.path, step.payload); err != nil {
			return err
		}
	}
	return nil
}

func registeredServerHTMLRoutes(t *testing.T) []string {
	t.Helper()
	paths := registeredServerRoutes(t, "/server/")
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var pages []string
	for _, path := range paths {
		if isServerPageAction(path) {
			continue
		}
		request, err := http.NewRequest(http.MethodGet, baseURL+path, nil)
		if err != nil {
			t.Fatalf("create page probe for %s: %v", path, err)
		}
		request.Header.Set("Accept", "text/html")
		response, err := client.Do(request)
		if err != nil {
			t.Errorf("probe registered route %s: %v", path, err)
			continue
		}
		isHTML := response.StatusCode == http.StatusOK &&
			strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "text/html") &&
			response.Request != nil && response.Request.URL.Path == path
		_ = response.Body.Close()
		if isHTML {
			pages = append(pages, path)
		}
	}
	pages = uniqueSortedPaths(pages)
	if len(pages) == 0 {
		t.Fatal("route discovery found no registered server HTML pages")
	}
	return pages
}

func registeredServerRoutes(t *testing.T, prefix string) []string {
	t.Helper()
	operatorToken := readOperatorToken(t)
	request, err := http.NewRequest(http.MethodGet, baseURL+"/debug/routes", nil)
	if err != nil {
		t.Fatalf("create route discovery request: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+operatorToken)
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		t.Fatalf("discover registered routes: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("route discovery returned HTTP %d", response.StatusCode)
	}
	var routeList struct {
		Data struct {
			Routes []struct {
				Method string `json:"method"`
				Path   string `json:"path"`
			} `json:"routes"`
		} `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&routeList); err != nil {
		t.Fatalf("decode registered routes: %v", err)
	}
	parameter := regexp.MustCompile(`\{([a-zA-Z0-9_]+)\}`)
	values := map[string]string{
		"admin_username": "e2eadmin",
		"username":       "e2euser",
		"tracking_id":    "01ARZ3NDEKTSV4RRFFQ69G5FAV",
		"id":             "1",
		"provider":       "e2e-provider",
		"code":           "invalid-code",
		"token":          "invalid-token",
		"node":           "unknown-node",
	}
	paths := make(map[string]struct{})
	for _, route := range routeList.Data.Routes {
		if route.Method != http.MethodGet || !strings.HasPrefix(route.Path, prefix) || strings.Contains(route.Path, "*") {
			continue
		}
		path := parameter.ReplaceAllStringFunc(route.Path, func(match string) string {
			name := strings.Trim(match, "{}")
			if value, ok := values[name]; ok {
				return value
			}
			return "sample"
		})
		paths[path] = struct{}{}
	}
	result := make([]string, 0, len(paths))
	for path := range paths {
		result = append(result, path)
	}
	sort.Strings(result)
	return result
}

func isServerPageAction(path string) bool {
	for _, suffix := range []string{"/preferences/sync/import", "/info/export", "/download", "/export", "/logout"} {
		if strings.HasSuffix(path, suffix) {
			return true
		}
	}
	return false
}

func browserHTMLRoutes(ctx context.Context, paths []string) []string {
	var pages []string
	for _, path := range paths {
		if isServerPageAction(path) {
			continue
		}
		encodedPath, _ := json.Marshal(path)
		var response struct {
			Status      int    `json:"status"`
			ContentType string `json:"contentType"`
			Path        string `json:"path"`
		}
		script := `fetch(` + string(encodedPath) + `,{headers:{Accept:'text/html'}}).then(response=>({status:response.status,contentType:response.headers.get('content-type')||'',path:new URL(response.url).pathname}))`
		if err := chromedp.Run(ctx, chromedp.Evaluate(script, &response)); err != nil {
			continue
		}
		if response.Status == http.StatusOK && strings.Contains(strings.ToLower(response.ContentType), "text/html") && response.Path == path {
			pages = append(pages, path)
		}
	}
	return uniqueSortedPaths(pages)
}

func readOperatorToken(t *testing.T) string {
	t.Helper()
	secretData, err := os.ReadFile(filepath.Join(serverDir, "config", "secrets.yml"))
	if err != nil {
		t.Fatalf("read operator credentials: %v", err)
	}
	var secrets struct {
		Server struct {
			Token string `yaml:"token"`
		} `yaml:"server"`
	}
	if err := yaml.Unmarshal(secretData, &secrets); err != nil {
		t.Fatalf("parse operator credentials: %v", err)
	}
	if secrets.Server.Token == "" {
		t.Fatal("operator token is missing")
	}
	return secrets.Server.Token
}

func uniqueSortedPaths(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	result := make([]string, 0, len(paths))
	for _, path := range paths {
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		result = append(result, path)
	}
	sort.Strings(result)
	return result
}

func stopServer() {
	if serverCmd != nil && serverCmd.Process != nil {
		_ = serverCmd.Process.Signal(os.Interrupt)
		wait := make(chan struct{})
		go func() {
			_ = serverCmd.Wait()
			close(wait)
		}()
		select {
		case <-wait:
		case <-time.After(10 * time.Second):
			_ = serverCmd.Process.Kill()
			<-wait
		}
	}
	if serverLog != nil {
		_ = serverLog.Close()
	}
}

func newBrowser(t *testing.T, noJavaScript bool) context.Context {
	t.Helper()
	allocCtx, cancelAlloc := chromedp.NewRemoteAllocator(context.Background(), chromeURL)
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx, chromedp.WithNewBrowserContext())
	t.Cleanup(cancelBrowser)
	t.Cleanup(cancelAlloc)
	if err := chromedp.Run(browserCtx, network.Enable(), network.SetCacheDisabled(true)); err != nil {
		t.Fatalf("disable browser cache for current embedded assets: %v", err)
	}
	if noJavaScript {
		if err := chromedp.Run(browserCtx, emulation.SetScriptExecutionDisabled(true)); err != nil {
			t.Fatalf("disable JavaScript for no-JS tier: %v", err)
		}
	}
	return browserCtx
}

type staleWorkerBrowserState struct {
	Stamp         string   `json:"stamp"`
	AppStamp      string   `json:"appStamp"`
	Caches        []string `json:"caches"`
	PageReady     bool     `json:"pageReady"`
	PageError     bool     `json:"pageError"`
	Controller    bool     `json:"controller"`
	Active        bool     `json:"active"`
	Waiting       bool     `json:"waiting"`
	Registrations int      `json:"registrations"`
	Online        bool     `json:"online"`
	SetupError    string   `json:"setupError"`
	UpdatePrompt  bool     `json:"updatePrompt"`
}

func staleWorkerProxy(t *testing.T, worker []byte) (string, *atomic.Bool) {
	t.Helper()
	target, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("parse E2E server URL: %v", err)
	}
	servedPrevious := &atomic.Bool{}
	reverse := httputil.NewSingleHostReverseProxy(target)
	listener, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("listen for stale-worker proxy: %v", err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__stale_worker_setup__" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<!doctype html><title>worker setup</title><body>worker setup</body>`)
			return
		}
		if r.URL.Path == "/sw.js" && servedPrevious.CompareAndSwap(false, true) {
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Service-Worker-Allowed", "/")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(worker)
			return
		}
		reverse.ServeHTTP(w, r)
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	})
	return "http://localhost:" + strconv.Itoa(listener.Addr().(*net.TCPAddr).Port), servedPrevious
}

func installPreviousWorkerBeforePageLoad(t *testing.T, ctx context.Context, installed bool) (string, *atomic.Bool) {
	t.Helper()
	worker, err := os.ReadFile(filepath.Join("..", "..", "src", "server", "pwa", "sw.js"))
	if err != nil {
		t.Fatalf("read worker source for previous-build fixture: %v", err)
	}
	workerSource := strings.NewReplacer("{asset_stamp}", "previous-build", "{app_name}", "wthr").Replace(string(worker))
	proxyURL, servedPrevious := staleWorkerProxy(t, []byte(workerSource))
	if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		script := `(() => {
			if (` + strconv.FormatBool(installed) + `) Object.defineProperty(navigator, 'standalone', { configurable: true, value: true });
			if (sessionStorage.getItem('__wthr_previous_worker_seeded') === 'true') return;
			sessionStorage.setItem('__wthr_previous_worker_seeded', 'true');
			window.__wthrPreviousWorkerReady = caches.open('wthr-cache-previous-build')
				.then(cache => cache.put('/static/js/app.js?v=previous-build', new Response('previous build')))
				.then(() => navigator.serviceWorker.register('/sw.js', { scope: '/', updateViaCache: 'none' }))
				.catch(error => { window.__wthrPreviousWorkerError = String(error); });
		})();`
		_, err := page.AddScriptToEvaluateOnNewDocument(script).Do(ctx)
		return err
	})); err != nil {
		t.Fatalf("prepare previous worker: %v", err)
	}
	return proxyURL, servedPrevious
}

func readStaleWorkerBrowserState(ctx context.Context) (staleWorkerBrowserState, error) {
	var state staleWorkerBrowserState
	err := chromedp.Run(ctx, chromedp.Evaluate(`(async () => {
		const registrations = await navigator.serviceWorker.getRegistrations();
		const registration = registrations.find(item => item.scope === location.origin + '/') || null;
		const app = [...document.scripts].find(script => script.src.includes('/static/js/app.js'));
		return {
			stamp: document.querySelector('meta[name="wthr-build-stamp"]')?.content || '',
			appStamp: app ? new URL(app.src).searchParams.get('v') || '' : '',
			caches: await caches.keys(),
			pageReady: document.readyState === 'complete' && document.body.children.length > 0,
			pageError: document.querySelector('main[role="alert"]') !== null,
			controller: navigator.serviceWorker.controller !== null,
			active: !!(registration && registration.active),
			waiting: !!(registration && registration.waiting),
			registrations: registrations.length,
			online: navigator.onLine,
			setupError: window.__wthrPreviousWorkerError || '',
			updatePrompt: document.querySelector('[data-update-banner]') !== null
		};
	})()`, &state, func(params *runtime.EvaluateParams) *runtime.EvaluateParams {
		return params.WithAwaitPromise(true)
	}))
	return state, err
}

func waitForStaleWorkerState(ctx context.Context, installed bool) (staleWorkerBrowserState, error) {
	deadline := time.Now().Add(45 * time.Second)
	var lastState staleWorkerBrowserState
	var lastErr error
	for time.Now().Before(deadline) {
		state, err := readStaleWorkerBrowserState(ctx)
		if err == nil {
			lastState = state
			if installed && state.Stamp != "" && state.AppStamp == state.Stamp && state.PageReady && !state.PageError && state.Controller && state.Active && !state.Waiting && hasOnlyCurrentWorkerCache(state.Caches, state.Stamp) {
				return state, nil
			}
			if !installed && state.PageReady && !state.PageError && state.Registrations == 0 && len(state.Caches) == 0 {
				return state, nil
			}
		} else if ctx.Err() != nil {
			return state, err
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return state, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return lastState, fmt.Errorf("worker state did not converge before deadline: state=%+v last_error=%v", lastState, lastErr)
}

func waitForStaleWorkerUpdatePrompt(ctx context.Context) (staleWorkerBrowserState, error) {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		state, err := readStaleWorkerBrowserState(ctx)
		if err == nil && state.Waiting && state.UpdatePrompt {
			return state, nil
		}
		if ctx.Err() != nil {
			return state, ctx.Err()
		}
		time.Sleep(250 * time.Millisecond)
	}
	return staleWorkerBrowserState{}, fmt.Errorf("installed-app update prompt did not appear")
}

func waitForPreviousWorkerInstall(ctx context.Context) (staleWorkerBrowserState, error) {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		state, err := readStaleWorkerBrowserState(ctx)
		if err == nil && state.Active && contains(state.Caches, "wthr-cache-previous-build") {
			return state, nil
		}
		if ctx.Err() != nil {
			return state, ctx.Err()
		}
		time.Sleep(250 * time.Millisecond)
	}
	return staleWorkerBrowserState{}, fmt.Errorf("previous-build worker did not install")
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func hasOnlyCurrentWorkerCache(caches []string, stamp string) bool {
	current := "wthr-cache-" + stamp
	if !contains(caches, current) {
		return false
	}
	for _, cache := range caches {
		if strings.HasPrefix(cache, "wthr-cache-") && cache != current {
			return false
		}
	}
	return true
}

func TestStaleServiceWorkerRecoveryAndOrdinaryTabCleanup(t *testing.T) {
	for _, test := range []struct {
		name      string
		installed bool
	}{
		{name: "installed app updates and clears previous cache", installed: true},
		{name: "installed app recovers after offline window", installed: true},
		{name: "ordinary tab removes previous worker and caches"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := newBrowser(t, false)
			proxyURL, servedPrevious := installPreviousWorkerBeforePageLoad(t, ctx, test.installed)
			if err := chromedp.Run(ctx, chromedp.Navigate(proxyURL+"/__stale_worker_setup__")); err != nil {
				t.Fatalf("install previous worker before loading the app: %v", err)
			}
			if _, err := waitForPreviousWorkerInstall(ctx); err != nil {
				t.Fatalf("wait for previous worker installation: %v", err)
			}
			if err := chromedp.Run(ctx, chromedp.Navigate(proxyURL+"/server/about")); err != nil {
				t.Fatalf("load site with previous worker: %v", err)
			}
			if !servedPrevious.Load() {
				t.Fatal("previous-build worker was not served before the current worker")
			}
			var state staleWorkerBrowserState
			var err error
			if test.installed {
				state, err = waitForStaleWorkerUpdatePrompt(ctx)
				if err == nil {
					err = chromedp.Run(ctx, chromedp.Click(`[data-update-banner] .btn-primary`, chromedp.ByQuery))
				}
				if err == nil {
					state, err = waitForStaleWorkerState(ctx, true)
				}
			} else {
				state, err = waitForStaleWorkerState(ctx, false)
			}
			if err != nil {
				t.Fatalf("wait for worker handover or cleanup: %v", err)
			}
			if state.SetupError != "" {
				t.Fatalf("previous-worker registration failed in the browser: %s", state.SetupError)
			}
			if test.name == "installed app recovers after offline window" {
				if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
					return network.OverrideNetworkState(true, 0, -1, -1).Do(ctx)
				})); err != nil {
					t.Fatalf("disable browser network: %v", err)
				}
				time.Sleep(10 * time.Second)
				state, err = readStaleWorkerBrowserState(ctx)
				if err != nil || state.Online || !state.PageReady || state.PageError {
					t.Fatalf("page did not stay usable during the offline window: state=%+v err=%v", state, err)
				}
				if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
					return network.OverrideNetworkState(false, 0, -1, -1).Do(ctx)
				})); err != nil {
					t.Fatalf("restore browser network: %v", err)
				}
				state, err = waitForStaleWorkerState(ctx, true)
				if err != nil || !state.Online {
					t.Fatalf("page did not recover after restoring network: state=%+v err=%v", state, err)
				}
				return
			}
			if test.installed {
				if err := chromedp.Run(ctx, chromedp.Navigate(proxyURL+"/server/about")); err != nil {
					t.Fatalf("reload site after stale-worker update: %v", err)
				}
				state, err = waitForStaleWorkerState(ctx, true)
				if err != nil {
					t.Fatalf("verify second load after stale-worker update: %v", err)
				}
			}
		})
	}
}

func saveBrowserArtifacts(t *testing.T, ctx context.Context, label string) {
	t.Helper()
	name := strings.NewReplacer("/", "_", "?", "_", "&", "_", "=", "_").Replace(label)
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		artifactCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var screenshot []byte
		if err := chromedp.Run(artifactCtx, chromedp.CaptureScreenshot(&screenshot)); err == nil {
			_ = os.WriteFile(filepath.Join(artifactDir, name+".png"), screenshot, 0o600)
		}
		var html string
		if err := chromedp.Run(artifactCtx, chromedp.OuterHTML("html", &html)); err == nil {
			_ = os.WriteFile(filepath.Join(artifactDir, name+".html"), []byte(html), 0o600)
		}
	})
}

func acceptCookieConsent(ctx context.Context) error {
	consentCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var present bool
	if err := chromedp.Run(consentCtx, chromedp.Evaluate(`document.querySelector('#cookie-consent') !== null`, &present)); err != nil {
		return err
	}
	if !present {
		return nil
	}
	if err := chromedp.Run(consentCtx, chromedp.Click(`#cookie-consent form:has(input[name="choice"][value="accept"]) button[type="submit"]`, chromedp.ByQuery)); err != nil {
		return fmt.Errorf("submit consent: %w", err)
	}
	if err := chromedp.Run(consentCtx, chromedp.Sleep(500*time.Millisecond)); err != nil {
		return fmt.Errorf("wait for accepted consent to render: %w", err)
	}
	if err := chromedp.Run(consentCtx, chromedp.Evaluate(`document.querySelector('#cookie-consent') !== null`, &present)); err != nil {
		return err
	}
	return nil
}

func TestSSRWeatherAndAccountPages(t *testing.T) {
	pages := []struct {
		path                  string
		text                  string
		allowGeoIPUnavailable bool
	}{
		{path: "/", text: "weather", allowGeoIPUnavailable: true},
		{path: "/server/about", text: "about"},
		{path: "/server/help", text: "help"},
		{path: "/server/privacy"},
		{path: "/server/contact"},
		{path: "/server/terms"},
		{path: "/server/dpo"},
		{path: "/server/security"},
		{path: "/server/security/policy"},
		{path: "/server/security/thanks"},
		{path: "/server/healthz"},
		{path: "/server/docs/graphql"},
		{path: "/server/docs/swagger"},
		{path: "/server/preferences"},
		{path: "/server/auth/login", text: "login"},
		{path: "/server/auth/register"},
		{path: "/server/auth/password/forgot"},
		{path: "/server/auth/username/forgot"},
		{path: "/moon?location=51.5074,-0.1278", text: "moon"},
		{path: "/severe-weather?location=40.7128,-74.0060", text: "severe"},
	}
	client := &http.Client{Timeout: 20 * time.Second}
	for _, page := range pages {
		page := page
		t.Run(page.path, func(t *testing.T) {
			request, err := http.NewRequest(http.MethodGet, baseURL+page.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Accept", "text/html")
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != http.StatusOK && !(page.allowGeoIPUnavailable && response.StatusCode == http.StatusInternalServerError) {
				t.Fatalf("GET %s returned HTTP %d: %s", page.path, response.StatusCode, string(body[:min(len(body), 1200)]))
			}
			if !strings.Contains(response.Header.Get("Content-Type"), "text/html") {
				t.Fatalf("GET %s content type = %q, want text/html", page.path, response.Header.Get("Content-Type"))
			}
			for _, marker := range []string{"<title>", `lang="en"`, `name="viewport"`, "<main"} {
				if !strings.Contains(string(body), marker) {
					t.Errorf("GET %s SSR response is missing %q", page.path, marker)
				}
			}
			if strings.Contains(strings.ToLower(string(body)), "<title></title>") {
				t.Errorf("GET %s has an empty title", page.path)
			}
			if response.StatusCode == http.StatusOK && !strings.Contains(strings.ToLower(string(body)), page.text) {
				t.Errorf("GET %s does not include page-specific %q content", page.path, page.text)
			}
		})
	}
}

func TestSSRUnknownRouteIsThemedNotFound(t *testing.T) {
	request, err := http.NewRequest(http.MethodGet, baseURL+"/server/e2e-not-a-route", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Accept", "text/html")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown route returned HTTP %d, want 404", response.StatusCode)
	}
	if !strings.Contains(string(body), "<main") || strings.Contains(string(body), "goroutine ") {
		t.Fatalf("unknown route did not render the themed error page")
	}
}

const earthquakeDetailUnavailablePath = "/earthquakes/detail/e2e-unavailable?feed=all_day"
const earthquakeFeedUnavailableMessage = "The earthquake feed is temporarily unavailable. Please try again later."

func assertEarthquakeUnavailablePage(t *testing.T, body string) {
	t.Helper()
	for _, marker := range []string{"<title>", `lang="en"`, `name="viewport"`, `<main`, `id="error-title"`, earthquakeFeedUnavailableMessage} {
		if !strings.Contains(body, marker) {
			t.Errorf("unavailable earthquake detail page is missing %q", marker)
		}
	}
	for _, marker := range []string{"goroutine ", ".go:", "stack trace", "internal server error", "runtime error"} {
		if strings.Contains(strings.ToLower(body), marker) {
			t.Errorf("unavailable earthquake detail page exposes internal output %q", marker)
		}
	}
}

func earthquakeDetailResponseListener(ctx context.Context) <-chan *network.Response {
	responses := make(chan *network.Response, 1)
	chromedp.ListenTarget(ctx, func(event any) {
		response, ok := event.(*network.EventResponseReceived)
		if !ok || response.Type != network.ResourceTypeDocument || !strings.HasPrefix(response.Response.URL, baseURL+"/earthquakes/detail/") {
			return
		}
		select {
		case responses <- response.Response:
		default:
		}
	})
	return responses
}

func assertEarthquakeDetailBrowserUnavailable(t *testing.T, ctx context.Context, responses <-chan *network.Response) {
	t.Helper()
	if err := chromedp.Run(ctx,
		network.SetExtraHTTPHeaders(network.Headers{"Accept-Language": "en"}),
		chromedp.Navigate(baseURL+earthquakeDetailUnavailablePath),
		chromedp.WaitVisible("#error-title", chromedp.ByQuery),
	); err != nil {
		t.Fatalf("load unavailable earthquake detail page: %v", err)
	}
	var body string
	if err := chromedp.Run(ctx, chromedp.Evaluate("document.documentElement.outerHTML", &body)); err != nil {
		t.Fatalf("read unavailable earthquake detail HTML: %v", err)
	}
	assertEarthquakeUnavailablePage(t, body)
	select {
	case response := <-responses:
		if response.Status != http.StatusServiceUnavailable {
			t.Errorf("earthquake detail document status = %d, want 503", response.Status)
		}
		retryAfter := ""
		for name, value := range response.Headers {
			if strings.EqualFold(name, "Retry-After") {
				retryAfter = fmt.Sprint(value)
				break
			}
		}
		if retryAfter != "60" {
			t.Errorf("earthquake detail Retry-After = %q, want 60", retryAfter)
		}
	case <-time.After(5 * time.Second):
		t.Error("timed out waiting for earthquake detail document response")
	}
}

func TestSSREarthquakeDetailUnavailableUpstream(t *testing.T) {
	request, err := http.NewRequest(http.MethodGet, baseURL+earthquakeDetailUnavailablePath, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Accept", "text/html")
	request.Header.Set("Accept-Language", "en")
	response, err := (&http.Client{Timeout: 2 * time.Minute}).Do(request)
	if err != nil {
		t.Fatalf("request unavailable earthquake detail page: %v", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("earthquake detail status = %d, want 503: %s", response.StatusCode, string(body[:min(len(body), 1200)]))
	}
	if !strings.Contains(response.Header.Get("Content-Type"), "text/html") {
		t.Errorf("earthquake detail content type = %q, want HTML", response.Header.Get("Content-Type"))
	}
	if response.Header.Get("Retry-After") != "60" {
		t.Errorf("earthquake detail Retry-After = %q, want 60", response.Header.Get("Retry-After"))
	}
	assertEarthquakeUnavailablePage(t, string(body))
}

func TestNoJavaScriptEarthquakeDetailUnavailableUpstream(t *testing.T) {
	ctx := newBrowser(t, true)
	saveBrowserArtifacts(t, ctx, "nojs-earthquake-detail-unavailable")
	responses := earthquakeDetailResponseListener(ctx)
	assertEarthquakeDetailBrowserUnavailable(t, ctx, responses)
}

func TestBrowserEarthquakeDetailUnavailableUpstream(t *testing.T) {
	ctx := newBrowser(t, false)
	saveBrowserArtifacts(t, ctx, "browser-earthquake-detail-unavailable")
	responses := earthquakeDetailResponseListener(ctx)
	assertEarthquakeDetailBrowserUnavailable(t, ctx, responses)
}

func TestNoJavaScriptLoginForm(t *testing.T) {
	ctx := newBrowser(t, true)
	saveBrowserArtifacts(t, ctx, "nojs-login")
	var form struct {
		Action     string `json:"action"`
		Method     string `json:"method"`
		CSRF       bool   `json:"csrf"`
		LoginField bool   `json:"loginField"`
	}
	if err := chromedp.Run(ctx,
		chromedp.Navigate(baseURL+"/server/auth/login"),
		chromedp.Evaluate(`(() => { const f = document.querySelector('form[action="/server/auth/login"]'); return {action:f?.getAttribute("action"), method:f?.getAttribute("method"), csrf:!!f?.querySelector("input[name=csrf_token]"), loginField:!!f?.querySelector("input[name=identifier]")}; })()`, &form),
	); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(form.Method, http.MethodPost) || !strings.Contains(form.Action, "/server/auth/login") || !form.CSRF || !form.LoginField {
		t.Fatalf("no-JS login form contract = %+v", form)
	}
}

func TestSubmitButtonBehaviorByFormMethod(t *testing.T) {
	ctx := newBrowser(t, false)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	saveBrowserArtifacts(t, ctx, "submit-button-behavior")
	var state struct {
		PostBusy             bool `json:"postBusy"`
		LinkedBusy           bool `json:"linkedBusy"`
		PostNotDisabled      bool `json:"postNotDisabled"`
		LoadingText          bool `json:"loadingText"`
		RepeatPrevented      bool `json:"repeatPrevented"`
		GetBusy              bool `json:"getBusy"`
		DialogNotBusy        bool `json:"dialogNotBusy"`
		RestoredAfterBFCache bool `json:"restoredAfterBFCache"`
	}
	if err := chromedp.Run(ctx,
		chromedp.Navigate(baseURL+"/server/about"),
		chromedp.WaitReady("body", chromedp.ByQuery),
		chromedp.Evaluate(`(() => {
		  const post = document.createElement('form');
		  post.method = 'post';
		  post.id = 'submit-behavior-post';
		  const button = document.createElement('button');
		  button.type = 'submit';
		  button.dataset.loadingText = 'Saving...';
		  button.textContent = 'Save';
		  post.append(button);
		  const linked = document.createElement('button');
		  linked.type = 'submit';
		  linked.setAttribute('form', post.id);
		  linked.textContent = 'Confirm';
		  document.body.append(post, linked);
		  const submit = form => form.dispatchEvent(new Event('submit', {bubbles:true, cancelable:true}));
		  submit(post);
		  const repeated = new Event('submit', {bubbles:true, cancelable:true});
		  post.dispatchEvent(repeated);

		  const get = document.createElement('form');
		  get.method = 'get';
		  const getButton = document.createElement('button');
		  getButton.type = 'submit';
		  get.append(getButton);
		  document.body.append(get);
		  submit(get);

		  const dialog = document.createElement('dialog');
		  const dialogForm = document.createElement('form');
		  dialogForm.method = 'dialog';
		  const cancel = document.createElement('button');
		  cancel.type = 'submit';
		  dialogForm.append(cancel);
		  dialog.append(dialogForm);
		  document.body.append(dialog);
		  submit(dialogForm);

		  const result = {
		    postBusy: button.getAttribute('aria-busy') === 'true',
		    linkedBusy: linked.getAttribute('aria-busy') === 'true',
		    postNotDisabled: !button.disabled,
		    loadingText: button.textContent.includes('Saving...'),
		    repeatPrevented: repeated.defaultPrevented,
		    getBusy: getButton.getAttribute('aria-busy') === 'true',
		    dialogNotBusy: !cancel.hasAttribute('aria-busy')
		  };
		  window.dispatchEvent(new PageTransitionEvent('pageshow', {persisted:true}));
		  result.restoredAfterBFCache = !post.hasAttribute('data-submitting') && !button.hasAttribute('aria-busy');
		  post.remove(); linked.remove(); get.remove(); dialog.remove();
		  return result;
		})()`, &state),
	); err != nil {
		t.Fatalf("check form-specific submit behavior: %v", err)
	}
	if !state.PostBusy || !state.LinkedBusy || !state.PostNotDisabled || !state.LoadingText || !state.RepeatPrevented || !state.GetBusy || !state.DialogNotBusy || !state.RestoredAfterBFCache {
		t.Fatalf("submit behavior = %+v", state)
	}
}

func TestNoJavaScriptNavigationDrawer(t *testing.T) {
	ctx := newBrowser(t, true)
	saveBrowserArtifacts(t, ctx, "nojs-navigation")
	if err := chromedp.Run(ctx,
		emulation.SetDeviceMetricsOverride(375, 812, 1, false),
		chromedp.Navigate(baseURL+"/server/about"),
		chromedp.Click("label.nav-toggle", chromedp.ByQuery),
	); err != nil {
		t.Fatalf("open navigation without JavaScript: %v", err)
	}
	var opened struct {
		Checked       bool      `json:"checked"`
		Visible       bool      `json:"visible"`
		AfterMain     bool      `json:"afterMain"`
		ToggleRect    []float64 `json:"toggleRect"`
		LabelRect     []float64 `json:"labelRect"`
		PointerEvents string    `json:"pointerEvents"`
		TopElement    string    `json:"topElement"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => { const toggle=document.querySelector('.nav-checkbox'); const label=document.querySelector('.nav-toggle'); const panel=document.querySelector('.nav-panel'); const r=e=>{const b=e.getBoundingClientRect();return [b.x,b.y,b.width,b.height]}; const b=label.getBoundingClientRect(); const top=document.elementFromPoint(b.x+b.width/2,b.y+b.height/2); return {checked:toggle.checked,visible:getComputedStyle(panel).visibility==='visible' && getComputedStyle(document.querySelector('.nav-overlay')).display!=='none',afterMain:!!(document.querySelector('main').compareDocumentPosition(panel)&Node.DOCUMENT_POSITION_FOLLOWING),toggleRect:r(toggle),labelRect:r(label),pointerEvents:getComputedStyle(label).pointerEvents,topElement:top?.tagName+'.'+top?.className}; })()`, &opened)); err != nil {
		t.Fatal(err)
	}
	if !opened.Checked || !opened.Visible || !opened.AfterMain {
		t.Fatalf("no-JavaScript drawer state = %+v", opened)
	}
	var scrimX float64
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.documentElement.dir === "rtl" ? innerWidth - 20 : 20`, &scrimX)); err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Run(ctx, chromedp.MouseClickXY(scrimX, 406)); err != nil {
		t.Fatalf("close navigation without JavaScript: %v", err)
	}
	var checked bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.querySelector('.nav-checkbox').checked`, &checked)); err != nil {
		t.Fatal(err)
	}
	if checked {
		t.Fatal("scrim did not close the navigation drawer without JavaScript")
	}
}

func TestNoJavaScriptServerPages(t *testing.T) {
	ctx := newBrowser(t, true)
	saveBrowserArtifacts(t, ctx, "nojs-server-pages")
	if err := chromedp.Run(ctx, emulation.SetDeviceMetricsOverride(320, 640, 1, false)); err != nil {
		t.Fatalf("set no-JavaScript page viewport: %v", err)
	}
	paths := append([]string{"/", "/moon?location=London", "/severe-weather?location=London"}, registeredServerHTMLRoutes(t)...)
	for _, path := range paths {
		if err := chromedp.Run(ctx, chromedp.Navigate(baseURL+path), chromedp.WaitReady("body", chromedp.ByQuery)); err != nil {
			t.Errorf("navigate to %s without JavaScript: %v", path, err)
			continue
		}
		var page struct {
			Path      string `json:"path"`
			MainCount int    `json:"mainCount"`
			Heading   string `json:"heading"`
			Width     int    `json:"width"`
			Scroll    int    `json:"scroll"`
		}
		if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => ({path:location.pathname,mainCount:document.querySelectorAll('main#main-content').length,heading:document.querySelector('main h1')?.textContent.trim()||'',width:document.documentElement.clientWidth,scroll:document.documentElement.scrollWidth}))()`, &page)); err != nil {
			t.Errorf("inspect %s without JavaScript: %v", path, err)
			continue
		}
		expectedPath := strings.SplitN(path, "?", 2)[0]
		if page.Path != expectedPath || page.MainCount != 1 || page.Heading == "" {
			t.Errorf("%s did not render its server page shell without JavaScript: %+v", path, page)
		}
		if page.Scroll > page.Width {
			t.Errorf("%s overflows at 320 px without JavaScript: client=%d scroll=%d", path, page.Width, page.Scroll)
		}
		if expectedPath == "/server/healthz" {
			var healthRefreshBaseline bool
			if err := chromedp.Run(ctx, chromedp.Evaluate(`document.querySelector('.auto-refresh') === null && !!document.querySelector('[data-health-refresh]')`, &healthRefreshBaseline)); err != nil {
				t.Errorf("inspect health refresh baseline without JavaScript: %v", err)
			} else if !healthRefreshBaseline {
				t.Error("health page omitted its plain refresh link or rendered the JavaScript-only countdown without JavaScript")
			}
		}
		assertPageMarkupQuality(t, ctx, path)
	}
}

func TestBrowserHealthRefreshControl(t *testing.T) {
	ctx := newBrowser(t, false)
	if err := chromedp.Run(ctx, chromedp.Navigate(baseURL+"/server/healthz"), chromedp.WaitReady("body", chromedp.ByQuery)); err != nil {
		t.Fatalf("navigate to health page: %v", err)
	}
	var result struct {
		RefreshLink bool   `json:"refreshLink"`
		Indicator   bool   `json:"indicator"`
		Initial     string `json:"initial"`
		Paused      string `json:"paused"`
		Label       string `json:"label"`
	}
	script := `(() => {
		const indicator = document.querySelector('.auto-refresh');
		const toggle = document.querySelector('.auto-refresh button');
		const refresh = Array.from(document.querySelectorAll('a')).find(link => link.textContent.trim() === 'Refresh');
		const initial = toggle?.getAttribute('aria-pressed') || '';
		if (toggle) toggle.click();
		return {refreshLink: !!refresh, indicator: !!indicator && !indicator.hidden, initial, paused: toggle?.getAttribute('aria-pressed') || '', label: toggle?.textContent.trim() || ''};
	})()`
	if err := chromedp.Run(ctx, chromedp.Evaluate(script, &result)); err != nil {
		t.Fatalf("inspect health refresh control: %v", err)
	}
	expectedLabel := "Pause"
	if result.Initial == "false" {
		expectedLabel = "Resume"
	}
	if !result.RefreshLink || !result.Indicator || result.Initial == result.Paused || result.Label != expectedLabel {
		t.Errorf("health refresh control does not expose the expected link and pause state: %+v", result)
	}
}

func TestBrowserRegisteredPageStressContent(t *testing.T) {
	ctx := newBrowser(t, false)
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	saveBrowserArtifacts(t, ctx, "registered-page-stress-content")
	if err := chromedp.Run(ctx, emulation.SetDeviceMetricsOverride(320, 640, 1, false)); err != nil {
		t.Fatalf("set stress viewport: %v", err)
	}
	for _, path := range registeredServerHTMLRoutes(t) {
		if err := chromedp.Run(ctx, chromedp.Navigate(baseURL+path), chromedp.WaitReady("body", chromedp.ByQuery)); err != nil {
			t.Errorf("navigate to %s for stress content: %v", path, err)
			continue
		}
		var result struct {
			Width       int      `json:"width"`
			ScrollWidth int      `json:"scrollWidth"`
			Overflow    string   `json:"overflow"`
			Main        bool     `json:"main"`
			Wide        []string `json:"wide"`
		}
		script := `(() => {
			document.documentElement.style.fontSize = '200%';
			for (const value of ['a'.repeat(56)+'.onion', 'adm_'+'t'.repeat(60), 'N'.repeat(64), 'A long translated description '.repeat(8)]) {
				const card = document.createElement('section');
				card.className = 'section-card';
				const heading = document.createElement('h2');
				heading.textContent = 'Long value stress content';
				const paragraph = document.createElement('p');
				paragraph.textContent = value;
				card.append(heading, paragraph);
				document.querySelector('main')?.append(card);
			}
			for (const count of [0, 1, 25]) {
				const card = document.createElement('section');
				card.className = 'section-card';
				const heading = document.createElement('h2');
				heading.textContent = 'List stress: ' + count;
				const list = document.createElement('ul');
				for (let i = 0; i < count; i++) {
					const item = document.createElement('li');
					item.textContent = 'Item ' + (i + 1) + ' — ' + 'Long realistic list value '.repeat(4);
					list.append(item);
				}
				card.append(heading, list);
				document.querySelector('main')?.append(card);
			}
			for (const element of [document.documentElement, document.body]) element.style.setProperty('overflow-x', 'visible', 'important');
			const wide=Array.from(document.querySelectorAll('body *')).map(el=>{const r=el.getBoundingClientRect();return {el,right:r.right,width:r.width};}).filter(item=>item.right>innerWidth+1).slice(0,8).map(item=>item.el.tagName.toLowerCase()+(item.el.id?'#'+item.el.id:'')+(typeof item.el.className==='string'&&item.el.className?'.'+item.el.className.trim().replace(/\\s+/g,'.'):'')+' right='+Math.round(item.right)+' width='+Math.round(item.width));
			return {width: innerWidth, scrollWidth: document.documentElement.scrollWidth, overflow: getComputedStyle(document.body).overflowX, main: !!document.querySelector('main'), wide};
		})()`
		if err := chromedp.Run(ctx, chromedp.Evaluate(script, &result)); err != nil {
			t.Errorf("apply stress content to %s: %v", path, err)
			continue
		}
		if !result.Main || result.Width != 320 || result.ScrollWidth > result.Width {
			t.Errorf("%s overflows at 320px with 200%% text zoom and stress content: %+v", path, result)
		}
	}
}

func TestBrowserComponentGalleryModal(t *testing.T) {
	ctx := newBrowser(t, false)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	saveBrowserArtifacts(t, ctx, "component-gallery-modal")
	if err := chromedp.Run(ctx,
		network.SetExtraHTTPHeaders(network.Headers{"Authorization": "Bearer " + readOperatorToken(t)}),
		chromedp.Navigate(baseURL+"/debug/components"),
		chromedp.WaitVisible("[data-open-component-modal]", chromedp.ByQuery),
		network.SetExtraHTTPHeaders(network.Headers{}),
	); err != nil {
		t.Fatalf("load component gallery: %v", err)
	}
	var initiallyClosed bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`!document.querySelector("dialog.modal-overlay").open`, &initiallyClosed)); err != nil {
		t.Fatal(err)
	}
	if !initiallyClosed {
		t.Fatal("component gallery modal should start closed")
	}
	if err := chromedp.Run(ctx, chromedp.Click("[data-open-component-modal]", chromedp.ByQuery)); err != nil {
		t.Fatalf("open component gallery modal: %v", err)
	}
	var modalState struct {
		Open        bool `json:"open"`
		HasBackdrop bool `json:"hasBackdrop"`
		FocusInside bool `json:"focusInside"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => { const dialog=document.querySelector("dialog.modal-overlay"); return {open:dialog.matches(":modal"),hasBackdrop:!!getComputedStyle(dialog,"::backdrop").backgroundColor,focusInside:dialog.contains(document.activeElement)}; })()`, &modalState)); err != nil {
		t.Fatal(err)
	}
	if !modalState.Open || !modalState.HasBackdrop || !modalState.FocusInside {
		t.Fatalf("component gallery modal state after open = %+v", modalState)
	}
	if err := chromedp.Run(ctx,
		chromedp.Evaluate(`document.querySelector("dialog.modal-overlay .btn-primary").focus()`, nil),
		chromedp.KeyEvent(kb.Tab),
	); err != nil {
		t.Fatalf("check modal focus trap: %v", err)
	}
	var focusInside bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.querySelector("dialog.modal-overlay").contains(document.activeElement)`, &focusInside)); err != nil {
		t.Fatal(err)
	}
	if !focusInside {
		t.Fatal("modal focus escaped while tabbing")
	}
	if err := chromedp.Run(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
		t.Fatalf("close component gallery modal with Escape: %v", err)
	}
	var closeState struct {
		Closed        bool `json:"closed"`
		FocusRestored bool `json:"focusRestored"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => { const dialog=document.querySelector("dialog.modal-overlay"); return {closed:!dialog.open,focusRestored:document.activeElement.matches("[data-open-component-modal]")}; })()`, &closeState)); err != nil {
		t.Fatal(err)
	}
	if !closeState.Closed || !closeState.FocusRestored {
		t.Fatalf("component gallery modal state after close = %+v", closeState)
	}
}

func TestBrowserAdminLogin(t *testing.T) {
	ctx := newBrowser(t, false)
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	saveBrowserArtifacts(t, ctx, "admin-login")
	if err := chromedp.Run(ctx,
		chromedp.Navigate(baseURL+"/server/auth/login"),
	); err != nil {
		t.Fatal(err)
	}
	if err := acceptCookieConsent(ctx); err != nil {
		t.Fatalf("accept the consent banner before login: %v", err)
	}
	loginCtx, cancelLogin := context.WithTimeout(ctx, 45*time.Second)
	loginErr := chromedp.Run(loginCtx,
		chromedp.WaitVisible(`input[name="identifier"]`, chromedp.ByQuery),
		chromedp.SendKeys(`input[name="identifier"]`, "e2eadmin", chromedp.ByQuery),
		chromedp.SendKeys(`input[name="password"]`, adminPassword, chromedp.ByQuery),
		chromedp.Click(`form[action="/server/auth/login"] button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitReady("admin-nav", chromedp.ByID),
	)
	cancelLogin()
	if loginErr != nil {
		t.Fatalf("admin login flow failed: %v", loginErr)
	}
	var path string
	if err := chromedp.Run(ctx, chromedp.Evaluate("window.location.pathname", &path)); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(path, "/server/administration") {
		t.Fatalf("admin login landed on %q", path)
	}
	var adminPages []string
	if err := chromedp.Run(ctx, chromedp.Evaluate(`Array.from(new Set(Array.from(document.querySelectorAll('#admin-nav a[href]'), link => new URL(link.href).pathname).filter(path => path.startsWith('/server/administration')))).sort()`, &adminPages)); err != nil {
		t.Fatalf("collect administration page links: %v", err)
	}
	if len(adminPages) == 0 {
		t.Fatal("administrator navigation exposed no administration pages")
	}
	navigationPages := make(map[string]struct{}, len(adminPages))
	for _, pagePath := range adminPages {
		navigationPages[pagePath] = struct{}{}
	}
	adminCandidates := registeredServerRoutes(t, "/server/administration")
	adminPages = append(adminPages, browserHTMLRoutes(ctx, adminCandidates)...)
	adminPages = uniqueSortedPaths(adminPages)
	if requested := strings.TrimSpace(os.Getenv("WTHR_E2E_ADMIN_PATHS")); requested != "" {
		available := make(map[string]struct{}, len(adminPages))
		for _, pagePath := range adminPages {
			available[pagePath] = struct{}{}
		}
		adminPages = nil
		for _, pagePath := range strings.Split(requested, ",") {
			pagePath = strings.TrimSpace(pagePath)
			if _, ok := available[pagePath]; !ok {
				t.Fatalf("requested admin page %q is not a registered HTML route", pagePath)
			}
			adminPages = append(adminPages, pagePath)
		}
		adminPages = uniqueSortedPaths(adminPages)
	}
	viewports := []struct {
		width  int64
		height int64
	}{
		{320, 640}, {375, 812}, {390, 844}, {639, 900}, {640, 900},
		{767, 900}, {768, 1024}, {820, 1180}, {1023, 900}, {1024, 768},
		{1279, 900}, {1280, 800}, {1440, 900}, {1920, 1080},
	}
	for _, adminPage := range adminPages {
		for _, theme := range []string{"dark", "light", "auto"} {
			for _, lang := range []string{"en", "ar"} {
				if err := chromedp.Run(ctx,
					chromedp.Navigate(baseURL),
					chromedp.Evaluate(`document.cookie = "theme=`+theme+`; path=/; SameSite=Strict"; document.cookie = "lang=`+lang+`; path=/; SameSite=Strict"`, nil),
					chromedp.Navigate(baseURL+adminPage),
					chromedp.WaitReady("body", chromedp.ByQuery),
				); err != nil {
					t.Errorf("navigate to administration page %s in %s/%s: %v", adminPage, theme, lang, err)
					continue
				}
				assertPageContrast(t, ctx, adminPage)
				assertPageMarkupQuality(t, ctx, adminPage)
				var pageState struct {
					Path       string `json:"path"`
					Heading    string `json:"heading"`
					AdminShell bool   `json:"adminShell"`
					AdminCSS   bool   `json:"adminCSS"`
					PublicCSS  bool   `json:"publicCSS"`
					Main       bool   `json:"main"`
					Content    string `json:"content"`
					Theme      string `json:"theme"`
					Lang       string `json:"lang"`
					Dir        string `json:"dir"`
				}
				if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => ({path:location.pathname,heading:document.querySelector('main h1')?.textContent.trim()||'',adminShell:!!document.querySelector('.admin-shell'),adminCSS:Array.from(document.styleSheets).some(sheet=>sheet.href?.includes('/static/css/admin.css')),publicCSS:Array.from(document.styleSheets).some(sheet=>sheet.href?.includes('/static/css/public.css')),main:!!document.querySelector('main'),content:document.contentType,theme:document.documentElement.className,lang:document.documentElement.lang,dir:document.documentElement.dir}))()`, &pageState)); err != nil {
					t.Errorf("inspect administration page %s: %v", adminPage, err)
					continue
				}
				if pageState.Content != "text/html" || !pageState.Main || !strings.HasPrefix(pageState.Path, "/server/administration") {
					t.Errorf("registered server page %s did not render its HTML page in %s/%s: %+v", adminPage, theme, lang, pageState)
				}
				if !strings.Contains(pageState.Theme, "theme-"+theme) || pageState.Lang != lang {
					t.Errorf("administration page %s ignored theme or language %s/%s: %+v", adminPage, theme, lang, pageState)
				}
				wantDir := "ltr"
				if lang == "ar" {
					wantDir = "rtl"
				}
				if pageState.Dir != wantDir {
					t.Errorf("administration page %s direction = %q, want %q", adminPage, pageState.Dir, wantDir)
				}
				if _, isNavigationPage := navigationPages[adminPage]; isNavigationPage && (pageState.Heading == "" || !pageState.AdminShell || !pageState.AdminCSS || pageState.PublicCSS) {
					t.Errorf("administration page %s rendered an invalid shared shell: %+v", adminPage, pageState)
				}
				for _, zoom := range []string{"100%", "200%"} {
					if err := chromedp.Run(ctx, chromedp.Evaluate(`document.documentElement.style.fontSize='`+zoom+`'`, nil)); err != nil {
						t.Fatalf("set %s text zoom on %s: %v", zoom, adminPage, err)
					}
					for _, viewport := range viewports {
						if err := chromedp.Run(ctx, emulation.SetDeviceMetricsOverride(viewport.width, viewport.height, 1, false)); err != nil {
							t.Fatalf("set %dx%d viewport on %s: %v", viewport.width, viewport.height, adminPage, err)
						}
						assertToggleGeometry(t, ctx, adminPage, viewport.width)
					}
				}
			}
		}
	}
	if err := chromedp.Run(ctx,
		chromedp.Click(`form.admin-logout-form button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`input[name="identifier"]`, chromedp.ByQuery),
	); err != nil {
		t.Fatalf("admin logout flow failed: %v", err)
	}
}

func assertToggleGeometry(t *testing.T, ctx context.Context, pagePath string, viewportWidth int64) {
	t.Helper()
	var state struct {
		Width       int      `json:"width"`
		ScrollWidth int      `json:"scrollWidth"`
		Failures    []string `json:"failures"`
	}
	inspect := `(() => {
  const failures = [];
  const graphiqlPage=location.pathname==='/server/docs/graphql/ui';
  const visible = el => { const style=getComputedStyle(el),rect=el.getBoundingClientRect(); return style.display!=='none' && style.visibility!=='hidden' && Number(style.opacity)>0 && rect.width>0 && rect.height>0 && (!el.matches('.skip-link') || el.matches(':focus')); };
  if(!graphiqlPage)for (const el of [document.documentElement,document.body]) el.style.setProperty('overflow-x','visible','important');
  const targets=Array.from(document.querySelectorAll('a[href],button,input:not([type=hidden]),select,textarea,[role="switch"],[role="radio"],[role="tab"]'));
  for (const [index, target] of targets.entries()) {
    const style=getComputedStyle(target),rect=target.getBoundingClientRect();
    if (!visible(target)) continue;
    if(graphiqlPage&&(target.matches('.CodeMirror textarea')||target.closest('.graphiql-plugin,.CodeMirror')))continue;
    let bounds=rect;
    if (target.matches('input[type="checkbox"],input[type="radio"]')) {
      bounds=rect;
    }
    const clipped=style.clipPath!=='none'||(style.position==='absolute'&&rect.width<=1&&rect.height<=1);
    if(clipped){const label=Array.from(target.labels||[]).find(visible);if(!label)continue;bounds=label.getBoundingClientRect();}
    const smallControl=target.matches('.btn-sm,.input-sm,.toggle-sm');
    const minimum=innerWidth<768||!smallControl?44:24;
    if (bounds.width < minimum || bounds.height < minimum) {
      const details=target.matches('.stat-card-link,input[type="checkbox"],input[type="radio"]')?' display='+style.display+' inline='+style.inlineSize+' block='+style.blockSize+' width='+style.width+' height='+style.height+' min-block='+style.minBlockSize+' token='+getComputedStyle(document.documentElement).getPropertyValue('--size-md')+' styles='+Array.from(document.styleSheets).map(sheet=>sheet.href).join('|')+' matches='+Array.from(document.styleSheets).flatMap(sheet=>{try{return Array.from(sheet.cssRules)}catch{return[]}}).filter(rule=>rule.selectorText?.includes('.stat-card-link')).map(rule=>rule.cssText).join('|'):'';
		failures.push('interactive ' + target.tagName.toLowerCase() + '.' + (typeof target.className==='string'?target.className:'') + ' ' + (target.name||target.id||index) + ' is ' + Math.round(bounds.width) + 'x' + Math.round(bounds.height) + ', needs ' + minimum + 'x' + minimum + '; min-inline=' + style.minInlineSize + '; min-width=' + style.minWidth + '; flex=' + style.flex + details);
    }
  }
  for (const [index, toggle] of Array.from(document.querySelectorAll('.toggle')).entries()) {
    const track = toggle.querySelector('.toggle-track');
    const thumb = toggle.querySelector('.toggle-thumb');
    if (!track || !thumb) {
      failures.push('toggle ' + index + ' is missing its track or thumb');
      continue;
    }
    const trackRect = track.getBoundingClientRect();
    const thumbRect = thumb.getBoundingClientRect();
    if (trackRect.width < 40 || trackRect.height < 24) failures.push('toggle ' + index + ' track is below 40x24 px');
    if (thumbRect.left < trackRect.left || thumbRect.right > trackRect.right || thumbRect.top < trackRect.top || thumbRect.bottom > trackRect.bottom) failures.push('toggle ' + index + ' thumb escapes its track: thumb=' + JSON.stringify({left:thumbRect.left,right:thumbRect.right,top:thumbRect.top,bottom:thumbRect.bottom}) + ' track=' + JSON.stringify({left:trackRect.left,right:trackRect.right,top:trackRect.top,bottom:trackRect.bottom}));
  }
  const editorRoot=graphiqlPage?document.querySelector('#graphiql'):null;
  const editorBounds=editorRoot?editorRoot.getBoundingClientRect():null;
  const scrollWidth=graphiqlPage?(editorBounds&&(editorBounds.left < -1||editorBounds.right > innerWidth+1)?innerWidth+1:innerWidth):document.documentElement.scrollWidth;
  if(scrollWidth>innerWidth){
    const scrollables='.table-wrapper,.table-responsive,.admin-table-scroll,.code-block';
    const candidates=Array.from(document.querySelectorAll('body *')).filter(el=>{
      const style=getComputedStyle(el),rect=el.getBoundingClientRect();
      return style.display!=='none'&&style.visibility!=='hidden'&&Number(style.opacity)>0&&(!el.closest(scrollables)||el.matches(scrollables));
    });
    const describe=el=>{const rect=el.getBoundingClientRect();return el.tagName.toLowerCase()+'.'+(typeof el.className==='string'?el.className:'')+'#'+el.id+':'+Math.round(rect.left)+'..'+Math.round(rect.right)+' scroll='+el.scrollWidth+'/'+el.clientWidth+' text='+(el.innerText||'').slice(0,35)};
    const offenders=candidates.filter(el=>{const rect=el.getBoundingClientRect();return rect.left< -1||rect.right>innerWidth+1}).slice(0,8).map(describe);
    const overflowing=candidates.filter(el=>el.scrollWidth>el.clientWidth+1).sort((a,b)=>a.clientWidth-b.clientWidth).slice(0,12).map(describe);
    failures.push('document scroll width is '+scrollWidth+' at '+innerWidth+' px; html='+document.documentElement.scrollWidth+'/'+document.documentElement.clientWidth+' body='+document.body.scrollWidth+'/'+document.body.clientWidth+' elements='+offenders.join(',')+' overflowing='+overflowing.join(','));
  }
  for(const el of document.querySelectorAll('body *')){
    const style=getComputedStyle(el),rect=el.getBoundingClientRect();
    if(style.display==='none'||style.visibility==='hidden'||Number(style.opacity)===0)continue;
    if(location.pathname==='/server/docs/graphql/ui')continue;
    const clippedContent=!el.matches('.table-wrapper,.table-responsive,.admin-table-scroll,.code-block')&&el.closest('.table-wrapper,.table-responsive,.admin-table-scroll,.code-block');
    if(!clippedContent&&(rect.left< -1||rect.right>innerWidth+1))failures.push('element outside viewport '+el.tagName.toLowerCase()+'.'+(typeof el.className==='string'?el.className:'')+' '+Math.round(rect.left)+'..'+Math.round(rect.right)+' dir='+el.dir+'/'+style.direction+' text='+(el.innerText||'').slice(0,40));
  }
  return {width: innerWidth, scrollWidth, failures: failures.slice(0,32)};
})()`
	if err := chromedp.Run(ctx, chromedp.Evaluate(inspect, &state)); err != nil {
		t.Errorf("inspect toggles on %s at %d px: %v", pagePath, viewportWidth, err)
		return
	}
	if state.Width != int(viewportWidth) || state.ScrollWidth > state.Width || len(state.Failures) != 0 {
		var failures []string
		for _, failure := range state.Failures {
			key := pagePath + ":" + geometryFailureNumber.ReplaceAllString(failure, "#")
			if _, exists := geometryFailureKeys.LoadOrStore(key, struct{}{}); !exists {
				failures = append(failures, failure)
			}
		}
		if state.Width != int(viewportWidth) || state.ScrollWidth > state.Width {
			failure := fmt.Sprintf("document viewport=%d scroll=%d", state.Width, state.ScrollWidth)
			key := pagePath + ":" + geometryFailureNumber.ReplaceAllString(failure, "#")
			if _, exists := geometryFailureKeys.LoadOrStore(key, struct{}{}); !exists {
				failures = append(failures, failure)
			}
		}
		if len(failures) > 0 {
			t.Errorf("toggle layout on %s at %d px: %s", pagePath, viewportWidth, strings.Join(failures, "; "))
		}
	}
}

func assertPageContrast(t *testing.T, ctx context.Context, pagePath string) {
	t.Helper()
	type axeFailure struct {
		Rule   string   `json:"rule"`
		Impact string   `json:"impact"`
		Nodes  []string `json:"nodes"`
	}
	var result struct {
		Error    string       `json:"error"`
		Failures []axeFailure `json:"failures"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(`for (const animation of document.getAnimations()) { try { const timing=animation.effect?.getComputedTiming(); if (timing && timing.iterations !== Infinity) animation.finish(); } catch {} }`, nil)); err != nil {
		t.Errorf("finish page animations before contrast analysis on %s: %v", pagePath, err)
		return
	}
	start := `(() => { window.__axeComplete=false; window.__axeError=''; window.__axeFailures=[]; axe.run(document,{runOnly:{type:'rule',values:['color-contrast']}},(error,results)=>{ if(error){window.__axeError=String(error);window.__axeComplete=true;return;} window.__axeFailures=results.violations.map(v=>({rule:v.id,impact:v.impact||'',nodes:v.nodes.slice(0,8).map(n=>n.target.join(' ')+' '+(n.html||'').slice(0,180)+' '+n.failureSummary)})); window.__axeComplete=true; }); })()`
	if err := chromedp.Run(ctx,
		chromedp.Evaluate(axeCoreSource, nil),
		chromedp.Evaluate(start, nil),
		chromedp.Poll(`window.__axeComplete === true`, nil, chromedp.WithPollingTimeout(30*time.Second)),
		chromedp.Evaluate(`({error:window.__axeError,failures:window.__axeFailures})`, &result),
	); err != nil {
		t.Errorf("axe-core %s contrast check failed on %s: %v", axeCoreVersion, pagePath, err)
		return
	}
	if result.Error != "" {
		t.Errorf("axe-core %s could not analyze %s: %s", axeCoreVersion, pagePath, result.Error)
	}
	if len(result.Failures) != 0 {
		t.Errorf("axe-core %s found contrast failures on %s: %+v", axeCoreVersion, pagePath, result.Failures)
	}
}

func assertPageMarkupQuality(t *testing.T, ctx context.Context, pagePath string) {
	t.Helper()
	var failures []string
	script := `(() => {
  const failures=[];
  const visible=el=>{const s=getComputedStyle(el),r=el.getBoundingClientRect();return s.display!=='none'&&s.visibility!=='hidden'&&Number(s.opacity)>0&&r.width>0&&r.height>0;};
  const mains=document.querySelectorAll('main');
  const headings=document.querySelectorAll('h1');
  if(mains.length!==1) failures.push('page has '+mains.length+' main landmarks');
  if(headings.length!==1||!mains[0]?.contains(headings[0])) failures.push('page has '+headings.length+' h1 headings outside its main landmark');
  const idCounts=new Map();
  for(const el of document.querySelectorAll('[id]')) idCounts.set(el.id,(idCounts.get(el.id)||0)+1);
  for(const [id,count] of idCounts) if(count>1) failures.push('duplicate id '+id+' appears '+count+' times');
  const title=(headings[0]?.innerText||'').trim();
  if(title) for(const heading of document.querySelectorAll('main h2')) if(heading.innerText.trim()===title) failures.push('h2 repeats the page h1: '+title);
  for(const select of document.querySelectorAll('select')) if(!select.options.length||select.selectedIndex<0||!(select.selectedOptions[0]?.textContent||'').trim()) failures.push('select has no visible selected option');
  const accessibleName=el=>{if((el.getAttribute('aria-label')||'').trim())return true;const ids=(el.getAttribute('aria-labelledby')||'').split(/\s+/).filter(Boolean);if(ids.some(id=>(document.getElementById(id)?.innerText||'').trim()))return true;return Array.from(el.labels||[]).some(visible);};
  for(const control of document.querySelectorAll('input:not([type=hidden]):not([type=submit]):not([type=button]):not([type=reset]),select,textarea')) if(visible(control)&&!accessibleName(control)) failures.push('missing accessible label for '+control.tagName.toLowerCase()+' '+(control.name||control.id||''));
  for(const button of document.querySelectorAll('button')) if(visible(button)){const text=(button.innerText||'').trim();if(!text&&!accessibleName(button))failures.push('unlabeled button '+(button.className||''));}
  const badText=/\b(?:undefined|null|NaN|TODO|FIXME)\b|\[object Object\]|\{\{\s*(?:if|else|end|range|template|block|(?:\$|\.)?[A-Za-z_][A-Za-z0-9_]*)/i;
  const rawTranslationKey=/^[a-z0-9_]+(?:\.[a-z0-9_]+)+$/;
  const versionString=/^[a-z]+\d+(?:\.\d+)+$/i;
  for(const line of (document.body.innerText||'').split(/\n+/).map(x=>x.trim()).filter(Boolean)){if(rawTranslationKey.test(line)&&!versionString.test(line))failures.push('raw translation key '+line);else if(badText.test(line))failures.push('placeholder text '+line.slice(0,80));}
  const interactive='a[href],button,input:not([type=hidden]),select,textarea,[role="switch"],[role="radio"],[role="tab"]';
  const overlays='.modal,.modal-backdrop,.popover,.dropdown-menu,.toast,.cookie-banner,.nav-overlay,.nav-panel';
  for(const parent of document.querySelectorAll('main *')){
    const children=Array.from(parent.children).filter(el=>visible(el)&&(el.matches(interactive)||(el.innerText||'').trim().length>0));
    for(let i=0;i<children.length;i++) for(let j=i+1;j<children.length;j++){
      const a=children[i],b=children[j];
      if(a.matches(overlays)||b.matches(overlays)||a.closest(overlays)||b.closest(overlays))continue;
      const ar=a.getBoundingClientRect(),br=b.getBoundingClientRect();
      if(Math.min(ar.right,br.right)-Math.max(ar.left,br.left)>1&&Math.min(ar.bottom,br.bottom)-Math.max(ar.top,br.top)>1)failures.push('overlapping siblings '+a.tagName.toLowerCase()+'.'+a.className+' / '+b.tagName.toLowerCase()+'.'+b.className);
    }
  }
  return failures.slice(0,24);
})()`
	if err := chromedp.Run(ctx, chromedp.Evaluate(script, &failures)); err != nil {
		t.Errorf("inspect page markup on %s: %v", pagePath, err)
		return
	}
	if len(failures) != 0 {
		t.Errorf("page markup on %s is incomplete: %s", pagePath, strings.Join(failures, "; "))
	}
}

func TestBrowserThemedInternalServerError(t *testing.T) {
	secrets, err := os.ReadFile(filepath.Join(serverDir, "config", "secrets.yml"))
	if err != nil {
		t.Fatalf("read generated operator-token file: %v", err)
	}
	var credentials struct {
		Server struct {
			Token string `yaml:"token"`
		} `yaml:"server"`
	}
	if err := yaml.Unmarshal(secrets, &credentials); err != nil {
		t.Fatalf("parse generated operator-token file: %v", err)
	}
	if credentials.Server.Token == "" {
		t.Fatal("generated operator token is missing")
	}

	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get(baseURL + "/debug/error500")
	if err != nil {
		t.Fatalf("request protected error route without credentials: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated debug error status = %d, want %d", response.StatusCode, http.StatusUnauthorized)
	}

	ctx := newBrowser(t, false)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	saveBrowserArtifacts(t, ctx, "themed-internal-server-error")
	var mu sync.Mutex
	var status int64
	chromedp.ListenTarget(ctx, func(event any) {
		if received, ok := event.(*network.EventResponseReceived); ok && strings.HasSuffix(received.Response.URL, "/debug/error500") {
			mu.Lock()
			status = received.Response.Status
			mu.Unlock()
		}
	})
	if err := chromedp.Run(ctx,
		network.Enable(),
		network.SetExtraHTTPHeaders(network.Headers{"Authorization": "Bearer " + credentials.Server.Token}),
		chromedp.Navigate(baseURL+"/debug/error500"),
		chromedp.WaitReady("main .page-lead", chromedp.ByQuery),
	); err != nil {
		t.Fatalf("load authenticated themed 500 page: %v", err)
	}
	var pageState struct {
		Heading string `json:"heading"`
		Error   string `json:"error"`
		CSS     bool   `json:"css"`
		Stack   bool   `json:"stack"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => ({heading:document.querySelector('main h1')?.textContent.trim()||'',error:document.querySelector('main .page-lead + p')?.textContent.trim()||'',css:Array.from(document.styleSheets).some(sheet=>sheet.href?.includes('/static/css/common.css'))&&Array.from(document.styleSheets).some(sheet=>sheet.href?.includes('/static/css/public.css')),stack:/goroutine|\\.go:\\d+/.test(document.body.innerText)}))()`, &pageState)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotStatus := status
	mu.Unlock()
	if gotStatus != http.StatusInternalServerError || pageState.Heading == "" || pageState.Error == "" || !pageState.CSS || pageState.Stack {
		t.Fatalf("themed error page status=%v state=%+v", gotStatus, pageState)
	}
}

func TestBrowserUserRegistrationAndLogout(t *testing.T) {
	ctx := newBrowser(t, false)
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	saveBrowserArtifacts(t, ctx, "user-registration-logout")
	username := fmt.Sprintf("e2euser%d", time.Now().UnixNano()%1_000_000_000)
	password := "Wthr-E2E-User-Password-93!"
	registrationCtx, cancelRegistration := context.WithTimeout(ctx, 30*time.Second)
	defer cancelRegistration()
	if err := chromedp.Run(registrationCtx,
		chromedp.Navigate(baseURL+"/server/auth/register"),
	); err != nil {
		t.Fatal(err)
	}
	if err := acceptCookieConsent(registrationCtx); err != nil {
		t.Fatalf("accept the consent banner before registration: %v", err)
	}
	if err := chromedp.Run(registrationCtx,
		chromedp.WaitVisible(`#registerForm input[name="username"]`, chromedp.ByQuery),
		chromedp.SendKeys(`#registerForm input[name="username"]`, username, chromedp.ByQuery),
		chromedp.SendKeys(`#registerForm input[name="email"]`, username+"@wthr.test", chromedp.ByQuery),
		chromedp.SendKeys(`#registerForm input[name="password"]`, password, chromedp.ByQuery),
		chromedp.SendKeys(`#registerForm input[name="confirm_password"]`, password, chromedp.ByQuery),
		chromedp.Click(`#registerForm button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitReady("dl.stats-grid", chromedp.ByQuery),
	); err != nil {
		t.Fatalf("user registration flow failed: %v", err)
	}
	var path string
	if err := chromedp.Run(ctx, chromedp.Evaluate("window.location.pathname", &path)); err != nil {
		t.Fatal(err)
	}
	if path != "/users/dashboard" {
		t.Fatalf("user registration landed on %q", path)
	}
	userPages := []string{
		"/users", "/users/dashboard", "/users/profile", "/users/security",
		"/users/security/passkeys", "/users/security/sessions", "/users/settings", "/users/settings/privacy",
		"/users/settings/notifications", "/users/settings/appearance", "/users/tokens",
		"/users/notifications", "/users/locations/new",
	}
	userPages = append(userPages, browserHTMLRoutes(ctx, registeredServerRoutes(t, "/users"))...)
	userPages = uniqueSortedPaths(userPages)
	viewports := []struct {
		width  int64
		height int64
	}{
		{320, 640}, {375, 812}, {390, 844}, {639, 900}, {640, 900},
		{767, 900}, {768, 1024}, {820, 1180}, {1023, 900}, {1024, 768},
		{1279, 900}, {1280, 800}, {1440, 900}, {1920, 1080},
	}
	for _, theme := range []string{"dark", "light", "auto"} {
		for _, lang := range []string{"en", "ar"} {
			for _, userPage := range userPages {
				if err := chromedp.Run(ctx,
					chromedp.Navigate(baseURL),
					chromedp.Evaluate(`document.cookie = "theme=`+theme+`; path=/; SameSite=Strict"; document.cookie = "lang=`+lang+`; path=/; SameSite=Strict"`, nil),
					chromedp.Navigate(baseURL+userPage),
					chromedp.WaitReady("main", chromedp.ByQuery),
				); err != nil {
					t.Errorf("navigate to user page %s in %s/%s: %v", userPage, theme, lang, err)
					continue
				}
				var pageState struct {
					Path    string `json:"path"`
					Heading string `json:"heading"`
					CSS     bool   `json:"css"`
					Theme   string `json:"theme"`
					Lang    string `json:"lang"`
					Dir     string `json:"dir"`
				}
				if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => ({path:location.pathname,heading:document.querySelector('main h1')?.textContent.trim()||'',css:Array.from(document.styleSheets).some(sheet=>sheet.href?.includes('/static/css/common.css'))&&Array.from(document.styleSheets).some(sheet=>sheet.href?.includes('/static/css/public.css')),theme:document.documentElement.className,lang:document.documentElement.lang,dir:document.documentElement.dir}))()`, &pageState)); err != nil {
					t.Errorf("inspect user page %s: %v", userPage, err)
					continue
				}
				expectedPath := userPage
				if userPage == "/users/profile" {
					expectedPath = "/users"
				}
				if pageState.Path != expectedPath || pageState.Heading == "" || !pageState.CSS || !strings.Contains(pageState.Theme, "theme-"+theme) || pageState.Lang != lang {
					t.Errorf("user page %s rendered an invalid shared shell or ignored %s/%s: %+v", userPage, theme, lang, pageState)
				}
				wantDir := "ltr"
				if lang == "ar" {
					wantDir = "rtl"
				}
				if pageState.Dir != wantDir {
					t.Errorf("user page %s direction = %q, want %q", userPage, pageState.Dir, wantDir)
				}
				if userPage == "/users/security/sessions" {
					var revokeFormsValid bool
					if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => {
						const forms = Array.from(document.querySelectorAll('main form[action^="/users/security/sessions/"]'));
						return forms.length > 0 && forms.every(form => form.method === 'post' &&
							Array.from(form.querySelectorAll('input')).map(input => input.name).join(',') === 'csrf_token');
					})()`, &revokeFormsValid)); err != nil {
						t.Errorf("inspect session revoke forms: %v", err)
					} else if !revokeFormsValid {
						t.Error("session list must provide POST revoke forms with only the CSRF field")
					}
				}
				assertPageContrast(t, ctx, userPage)
				assertPageMarkupQuality(t, ctx, userPage)
				for _, zoom := range []string{"100%", "200%"} {
					if err := chromedp.Run(ctx, chromedp.Evaluate(`document.documentElement.style.fontSize='`+zoom+`'`, nil)); err != nil {
						t.Fatalf("set %s text zoom on %s: %v", zoom, userPage, err)
					}
					for _, viewport := range viewports {
						if err := chromedp.Run(ctx, emulation.SetDeviceMetricsOverride(viewport.width, viewport.height, 1, false)); err != nil {
							t.Fatalf("set %dx%d viewport on %s: %v", viewport.width, viewport.height, userPage, err)
						}
						assertToggleGeometry(t, ctx, userPage, viewport.width)
					}
				}
			}
		}
	}
	if err := chromedp.Run(ctx, emulation.SetDeviceMetricsOverride(1280, 800, 1, false), chromedp.Navigate(baseURL+"/users"), chromedp.WaitReady("main", chromedp.ByQuery)); err != nil {
		t.Fatalf("return to the user dashboard before logout: %v", err)
	}
	navigated := make(chan string, 4)
	chromedp.ListenTarget(ctx, func(event interface{}) {
		if frame, ok := event.(*page.EventFrameNavigated); ok && frame.Frame.ParentID == "" {
			select {
			case navigated <- frame.Frame.URL:
			default:
			}
		}
	})
	if err := chromedp.Run(ctx,
		chromedp.Click("#profile-avatar", chromedp.ByQuery),
		chromedp.WaitVisible(".profile-dropdown", chromedp.ByQuery),
		chromedp.Click(`form[action="/server/auth/logout"] button[type="submit"]`, chromedp.ByQuery),
	); err != nil {
		t.Fatalf("user logout flow failed: %v", err)
	}
	navigationTimer := time.NewTimer(10 * time.Second)
	defer navigationTimer.Stop()
	loggedOut := false
	for !loggedOut {
		select {
		case navigatedURL := <-navigated:
			if parsed, err := url.Parse(navigatedURL); err == nil && parsed.Path == "/" {
				loggedOut = true
			}
		case <-navigationTimer.C:
			t.Fatal("logout did not navigate to the signed-out landing page")
		case <-ctx.Done():
			t.Fatalf("logout navigation was not observed: %v", ctx.Err())
		}
	}
	if err := chromedp.Run(ctx,
		chromedp.Navigate(baseURL+"/users"),
		chromedp.WaitVisible(`input[name="identifier"]`, chromedp.ByQuery),
	); err != nil {
		t.Fatalf("logged-out access to /users was not redirected to login: %v", err)
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate("window.location.pathname", &path)); err != nil {
		t.Fatal(err)
	}
	if path != "/server/auth/login" {
		t.Fatalf("logged-out user visit to /users landed on %q", path)
	}
}

func TestBrowserResponsiveThemeAndLanguage(t *testing.T) {
	ctx := newBrowser(t, false)
	saveBrowserArtifacts(t, ctx, "responsive-theme-language")
	if err := chromedp.Run(ctx,
		emulation.SetDeviceMetricsOverride(375, 812, 1, false),
		chromedp.Navigate(baseURL+"/server/about"),
	); err != nil {
		t.Fatal(err)
	}
	if err := acceptCookieConsent(ctx); err != nil {
		t.Fatalf("accept the consent banner before responsive checks: %v", err)
	}
	for _, theme := range []string{"dark", "light", "auto"} {
		if err := chromedp.Run(ctx,
			chromedp.Evaluate(fmt.Sprintf(`document.cookie = "theme=%s; path=/"`, theme), nil),
			chromedp.Reload(),
			chromedp.WaitReady("body", chromedp.ByQuery),
		); err != nil {
			t.Fatalf("load %s theme: %v", theme, err)
		}
		var actualTheme string
		if err := chromedp.Run(ctx, chromedp.Evaluate("document.documentElement.className", &actualTheme)); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(actualTheme, "theme-"+theme) {
			t.Errorf("theme %q did not render, html class=%q", theme, actualTheme)
		}
		if theme == "auto" {
			for _, preference := range []struct {
				name  string
				color string
			}{{"dark", "#282a36"}, {"light", "#ffffff"}} {
				if err := chromedp.Run(ctx,
					emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: preference.name}}),
					chromedp.Sleep(100*time.Millisecond),
				); err != nil {
					t.Fatalf("emulate %s color preference: %v", preference.name, err)
				}
				var colors struct {
					Background string `json:"background"`
					ThemeColor string `json:"themeColor"`
				}
				if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => { const meta = Array.from(document.querySelectorAll('meta[name="theme-color"]')).find(item => !item.media || matchMedia(item.media).matches); return {background:getComputedStyle(document.documentElement).getPropertyValue('--color-bg').trim(),themeColor:meta?.content||''}; })()`, &colors)); err != nil {
					t.Fatalf("read %s auto theme colors: %v", preference.name, err)
				}
				if colors.Background != preference.color || colors.ThemeColor != preference.color {
					t.Errorf("auto theme did not follow %s preference: %+v", preference.name, colors)
				}
			}
		}
	}
	if err := chromedp.Run(ctx,
		chromedp.Evaluate(`document.cookie = "lang=ar; path=/"`, nil),
		chromedp.Reload(),
	); err != nil {
		t.Fatal(err)
	}
	var locale struct {
		Lang string `json:"lang"`
		Dir  string `json:"dir"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(`({lang:document.documentElement.lang, dir:document.documentElement.dir})`, &locale)); err != nil {
		t.Fatal(err)
	}
	if locale.Lang != "ar" || locale.Dir != "rtl" {
		t.Errorf("Arabic document language/direction = %+v", locale)
	}
	var horizontalOverflow bool
	if err := chromedp.Run(ctx, chromedp.Evaluate("document.documentElement.scrollWidth > window.innerWidth", &horizontalOverflow)); err != nil {
		t.Fatal(err)
	}
	if horizontalOverflow {
		t.Error("about page overflows the 375px viewport")
	}
}

func TestBrowserPagesHaveNoJavaScriptExceptions(t *testing.T) {
	ctx := newBrowser(t, false)
	saveBrowserArtifacts(t, ctx, "browser-pages")
	var mu sync.Mutex
	var errors []string
	seenErrors := make(map[string]struct{})
	recordError := func(message string) {
		mu.Lock()
		defer mu.Unlock()
		if _, exists := seenErrors[message]; exists {
			return
		}
		seenErrors[message] = struct{}{}
		if len(errors) < 20 {
			errors = append(errors, message)
		}
	}
	recordResponseError := func(message string) {
		mu.Lock()
		defer mu.Unlock()
		if _, exists := seenErrors[message]; exists {
			return
		}
		seenErrors[message] = struct{}{}
		if len(errors) < 20 {
			errors = append(errors, message)
			return
		}
		errors[len(errors)-1] = message
	}
	chromedp.ListenTarget(ctx, func(event any) {
		if response, ok := event.(*network.EventResponseReceived); ok && response.Type == network.ResourceTypeDocument && strings.HasPrefix(response.Response.URL, baseURL) {
			oac := ""
			csp := ""
			for name, value := range response.Response.Headers {
				switch {
				case strings.EqualFold(name, "Origin-Agent-Cluster"):
					oac = fmt.Sprint(value)
				case strings.EqualFold(name, "Content-Security-Policy"):
					csp = fmt.Sprint(value)
				}
			}
			if oac != "?1" {
				recordResponseError(fmt.Sprintf("missing Origin-Agent-Cluster on %s: %q", response.Response.URL, oac))
			}
			if strings.HasSuffix(response.Response.URL, "/server/docs/graphql/ui") && !strings.Contains(csp, "font-src 'self' data: https:") {
				recordResponseError(fmt.Sprintf("GraphiQL CSP does not allow its embedded fonts: %q", csp))
			}
		}
		if exception, ok := event.(*runtime.EventExceptionThrown); ok {
			recordError("exception: " + exception.ExceptionDetails.Text)
		}
		if message, ok := event.(*runtime.EventConsoleAPICalled); ok {
			var parts []string
			for _, argument := range message.Args {
				text := argument.Description
				if len(argument.Value) != 0 {
					var value string
					if json.Unmarshal(argument.Value, &value) == nil {
						text += " " + value
					}
				}
				parts = append(parts, strings.TrimSpace(text))
			}
			text := strings.TrimSpace(strings.Join(parts, " "))
			if message.Type == "error" || message.Type == "warning" || strings.Contains(text, "Unrecognized feature") || strings.Contains(text, "Refused to apply style") {
				recordError(string(message.Type) + ": " + text)
			}
		}
		if entry, ok := event.(*cdplog.EventEntryAdded); ok && entry.Entry != nil {
			if entry.Entry.Level == "error" || entry.Entry.Level == "warning" {
				recordError(fmt.Sprintf("%s: %s (%s:%d)", entry.Entry.Level, entry.Entry.Text, entry.Entry.URL, entry.Entry.LineNumber))
			}
		}
	})
	if err := chromedp.Run(ctx, cdplog.Clear(), cdplog.Enable()); err != nil {
		t.Fatalf("enable clean browser console events: %v", err)
	}
	paths := []string{
		"/server/about", "/server/help", "/server/help/mcp", "/server/privacy",
		"/server/terms", "/server/contact", "/server/dpo", "/server/security",
		"/server/security/policy", "/server/security/thanks", "/server/healthz",
		"/server/docs/graphql", "/server/docs/swagger", "/server/preferences",
		"/server/auth/login", "/server/auth/register", "/server/auth/password/forgot",
		"/server/auth/username/forgot", "/debug/components",
	}
	for _, path := range registeredServerHTMLRoutes(t) {
		paths = append(paths, path)
	}
	for _, path := range uniqueSortedPaths(paths) {
		var err error
		if strings.HasPrefix(path, "/debug/") {
			err = chromedp.Run(ctx,
				network.SetExtraHTTPHeaders(network.Headers{"Authorization": "Bearer " + readOperatorToken(t)}),
				chromedp.Navigate(baseURL+path),
				chromedp.WaitReady("body", chromedp.ByQuery),
				network.SetExtraHTTPHeaders(network.Headers{}),
			)
		} else {
			err = chromedp.Run(ctx, chromedp.Navigate(baseURL+path), chromedp.WaitReady("body", chromedp.ByQuery))
		}
		if err != nil {
			t.Fatalf("navigate %s: %v", path, err)
		}
		if path == "/server/healthz" {
			var healthState struct {
				Status string   `json:"status"`
				Errors []string `json:"errors"`
			}
			if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => ({
				status: document.querySelector('.status-banner')?.innerText.trim() || '',
				errors: Array.from(document.querySelectorAll('tr')).filter(row => row.querySelector('.status-error')).map(row => row.cells[0]?.innerText.trim() + ': ' + row.cells[1]?.innerText.trim())
			}))()`, &healthState)); err != nil {
				t.Errorf("inspect health page status: %v", err)
			} else if len(healthState.Errors) > 0 {
				recordResponseError(fmt.Sprintf("health page reports status %q with failed checks: %s", healthState.Status, strings.Join(healthState.Errors, ", ")))
			}
		}
		if path == "/server/about" {
			var consent struct {
				Present     bool   `json:"present"`
				Message     string `json:"message"`
				Policy      string `json:"policy"`
				Decline     string `json:"decline"`
				Accept      string `json:"accept"`
				Preferences string `json:"preferences"`
			}
			if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => {const banner=document.querySelector('#cookie-consent');const choice=value=>Array.from(banner?.querySelectorAll('form button[type="submit"]')||[]).find(button=>button.closest('form')?.querySelector('input[name="choice"]')?.value===value)?.textContent.trim()||'';return {present:!!banner,message:banner?.querySelector('.cookie-message')?.innerText.trim()||'',policy:banner?.querySelector('.policy-link')?.textContent.trim()||'',decline:choice('decline'),accept:choice('accept'),preferences:banner?.querySelector('.policy-link[href*="#cookie-preferences"]')?.textContent.trim()||''}})()`, &consent)); err != nil {
				t.Fatalf("inspect localized consent banner: %v", err)
			}
			if !consent.Present || consent.Message == "" || consent.Policy == "" || consent.Decline == "" || consent.Accept == "" || consent.Preferences == "" {
				t.Errorf("consent banner has missing text: %+v", consent)
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(errors) != 0 {
		t.Errorf("browser console errors, warnings, or JavaScript exceptions: %s", strings.Join(errors, "; "))
	}
}

func TestBrowserSharedPageShellResponsiveLayout(t *testing.T) {
	ctx := newBrowser(t, false)
	saveBrowserArtifacts(t, ctx, "responsive-shared-shell")
	viewports := []struct {
		width  int64
		height int64
	}{
		{320, 640}, {375, 812}, {390, 844}, {639, 900}, {640, 900},
		{767, 900}, {768, 1024}, {820, 1180}, {1023, 900}, {1024, 768},
		{1279, 900}, {1280, 800}, {1440, 900}, {1920, 1080},
	}
	if width := strings.TrimSpace(os.Getenv("WTHR_E2E_LAYOUT_WIDTH")); width != "" {
		filtered := viewports[:0]
		for _, viewport := range viewports {
			if fmt.Sprint(viewport.width) == width {
				filtered = append(filtered, viewport)
			}
		}
		if len(filtered) == 0 {
			t.Fatalf("WTHR_E2E_LAYOUT_WIDTH %q is not a registered layout viewport", width)
		}
		viewports = filtered
	}
	pages := []string{"/", "/moon?location=London", "/severe-weather?location=London", "/server/about", "/server/help", "/server/help/mcp", "/server/privacy", "/server/terms", "/server/contact", "/server/preferences", "/server/auth/login", "/server/auth/register", "/debug/components", "/debug/error500"}
	for _, path := range registeredServerHTMLRoutes(t) {
		if !strings.HasPrefix(path, "/server/administration") {
			pages = append(pages, path)
		}
	}
	pages = uniqueSortedPaths(pages)
	if path := strings.TrimSpace(os.Getenv("WTHR_E2E_LAYOUT_PATH")); path != "" {
		pages = []string{path}
	}
	for _, theme := range []string{"dark", "light", "auto"} {
		for _, lang := range []string{"en", "ar"} {
			if err := chromedp.Run(ctx, chromedp.Navigate(baseURL), chromedp.Evaluate(`document.cookie = "theme=`+theme+`; path=/; SameSite=Strict"; document.cookie = "lang=`+lang+`; path=/; SameSite=Strict"`, nil)); err != nil {
				t.Fatalf("set %s theme: %v", theme, err)
			}
			for _, path := range pages {
				pageURL := baseURL + path
				var err error
				if strings.HasPrefix(path, "/debug/") {
					err = chromedp.Run(ctx,
						network.SetExtraHTTPHeaders(network.Headers{"Authorization": "Bearer " + readOperatorToken(t)}),
						chromedp.Navigate(pageURL),
						chromedp.WaitReady("body", chromedp.ByQuery),
						network.SetExtraHTTPHeaders(network.Headers{}),
					)
				} else {
					err = chromedp.Run(ctx, chromedp.Navigate(pageURL), chromedp.WaitReady("body", chromedp.ByQuery))
				}
				if err != nil {
					t.Fatalf("navigate %s in %s theme/%s direction: %v", path, theme, lang, err)
				}
				assertPageContrast(t, ctx, path)
				assertPageMarkupQuality(t, ctx, path)
				for _, zoom := range []string{"100%", "200%"} {
					if err := chromedp.Run(ctx, chromedp.Evaluate(`document.documentElement.style.fontSize='`+zoom+`'`, nil)); err != nil {
						t.Fatalf("set %s text zoom on %s: %v", zoom, path, err)
					}
					for _, viewport := range viewports {
						if err := chromedp.Run(ctx, emulation.SetDeviceMetricsOverride(viewport.width, viewport.height, 1, false)); err != nil {
							t.Fatalf("set %dx%d viewport on %s: %v", viewport.width, viewport.height, path, err)
						}
						var state struct {
							Width           int    `json:"width"`
							ScrollWidth     int    `json:"scrollWidth"`
							StylesheetCount int    `json:"stylesheetCount"`
							HasPublicCSS    bool   `json:"hasPublicCSS"`
							HasAdminCSS     bool   `json:"hasAdminCSS"`
							HasAccentLink   bool   `json:"hasAccentLink"`
							HasRuntimeCSS   bool   `json:"hasRuntimeCSS"`
							DialogBackdrop  bool   `json:"dialogBackdrop"`
							ThemeClass      string `json:"themeClass"`
							Lang            string `json:"lang"`
							Dir             string `json:"dir"`
							Heading         string `json:"heading"`
							OverflowItems   string `json:"overflowItems"`
							LayoutRoots     string `json:"layoutRoots"`
						}
						inspect := `(() => { if(location.pathname!=='/server/docs/graphql/ui')for (const el of [document.documentElement, document.body]) el.style.setProperty('overflow-x','visible','important'); const root=document.querySelector('#graphiql'),rootRect=root?.getBoundingClientRect(); const pageScroll=location.pathname==='/server/docs/graphql/ui'?(rootRect&&(rootRect.left< -1||rootRect.right>innerWidth+1)?innerWidth+1:innerWidth):document.documentElement.scrollWidth; const styles=Array.from(document.querySelectorAll('link[rel="stylesheet"]'),link=>new URL(link.href).pathname); const dialog=document.querySelector('#cookie-consent'); const backdrop=dialog?getComputedStyle(dialog,'::before'):null; const bounds=r=>({left:Number(r.left.toFixed(2)),right:Number(r.right.toFixed(2)),width:Number(r.width.toFixed(2))}); const overflow=[...document.querySelectorAll('body *')].map(el=>{const r=el.getBoundingClientRect();return {tag:el.tagName,cls:typeof el.className==='string'?el.className:'',id:el.id,left:Number(r.left.toFixed(2)),right:Number(r.right.toFixed(2)),width:Number(r.width.toFixed(2)),scrollWidth:el.scrollWidth,text:(el.innerText||'').slice(0,40)}}).filter(el=>el.right>innerWidth||el.left<0||el.scrollWidth>el.width+1).sort((a,b)=>(b.scrollWidth-b.width)-(a.scrollWidth-a.width)).slice(0,12); const layoutRoots=[document.documentElement,document.body,...document.body.children].map(el=>{const r=el.getBoundingClientRect();const before=getComputedStyle(el,'::before'),after=getComputedStyle(el,'::after');return {tag:el.tagName,cls:typeof el.className==='string'?el.className:'',id:el.id,bounds:bounds(r),scrollWidth:el.scrollWidth,before:before.content==='none'?null:{content:before.content,bounds:bounds(el.getBoundingClientRect()),display:before.display,position:before.position},after:after.content==='none'?null:{content:after.content,display:after.display,position:after.position}}}); return {width:innerWidth,scrollWidth:pageScroll,stylesheetCount:styles.length,hasPublicCSS:styles.includes('/static/css/public.css'),hasAdminCSS:styles.includes('/static/css/admin.css'),hasAccentLink:styles.includes('/static/css/accent.css'),hasRuntimeCSS:styles.includes('/static/css/runtime.css'),dialogBackdrop:!!backdrop&&backdrop.content!=='none'&&backdrop.position==='fixed'&&parseFloat(backdrop.width)>=innerWidth&&parseFloat(backdrop.height)>=innerHeight,themeClass:document.documentElement.className,lang:document.documentElement.lang,dir:document.documentElement.dir,heading:document.querySelector('h1')?.textContent||'',overflowItems:JSON.stringify(overflow),layoutRoots:JSON.stringify(layoutRoots)}; })()`
						if err := chromedp.Run(ctx, chromedp.Evaluate(inspect, &state)); err != nil {
							t.Fatalf("inspect %s at %dx%d: %v", path, viewport.width, viewport.height, err)
						}
						if state.Width != int(viewport.width) || state.ScrollWidth > state.Width {
							t.Errorf("%s at %dx%d/%s/%s overflows: viewport=%d scroll=%d elements=%s roots=%s", path, viewport.width, viewport.height, theme, lang, state.Width, state.ScrollWidth, state.OverflowItems, state.LayoutRoots)
						}
						if path == "/server/docs/graphql/ui" {
							if state.StylesheetCount != 2 || state.HasPublicCSS || state.HasAdminCSS {
								t.Errorf("standalone GraphiQL tool loaded an invalid stylesheet stack at %dx%d/%s/%s: %+v", viewport.width, viewport.height, theme, lang, state)
							}
						} else if state.StylesheetCount != 4 || !state.HasPublicCSS || state.HasAdminCSS || !state.HasRuntimeCSS {
							t.Errorf("%s loaded an invalid public stylesheet stack at %dx%d/%s/%s: %+v", path, viewport.width, viewport.height, theme, lang, state)
						}
						if state.HasAccentLink {
							t.Errorf("%s links to the absent generated accent stylesheet without an accent", path)
						}
						if state.DialogBackdrop {
							t.Errorf("%s cookie dialog paints a full-screen pseudo-element backdrop", path)
						}
						if !strings.Contains(state.ThemeClass, "theme-"+theme) {
							t.Errorf("%s rendered theme class %q, want theme-%s", path, state.ThemeClass, theme)
						}
						wantDir := "ltr"
						if lang == "ar" {
							wantDir = "rtl"
						}
						if state.Lang != lang || state.Dir != wantDir {
							t.Errorf("%s rendered lang=%q dir=%q, want lang=%q dir=%q", path, state.Lang, state.Dir, lang, wantDir)
						}
						assertToggleGeometry(t, ctx, path, viewport.width)
						if path == "/server/help" && lang == "en" && strings.Contains(state.Heading, "&amp;") {
							t.Errorf("help heading contains an HTML entity in visible text: %q", state.Heading)
						}
						if viewport.width < 768 {
							var navigation struct {
								HasToggle   bool     `json:"hasToggle"`
								PanelHeight int      `json:"panelHeight"`
								Viewport    int      `json:"viewport"`
								Visible     bool     `json:"visible"`
								AfterMain   bool     `json:"afterMain"`
								Desktop     []string `json:"desktop"`
								Mobile      []string `json:"mobile"`
							}
							inspectNavigation := `(() => { const toggle=document.querySelector('.nav-checkbox'); const panel=document.querySelector('.nav-panel'); if (!toggle || !panel) return {hasToggle:false}; toggle.checked=true; toggle.dispatchEvent(new Event('change',{bubbles:true})); const rect=panel.getBoundingClientRect(); const state={hasToggle:true,panelHeight:Math.round(rect.height),viewport:innerHeight,visible:getComputedStyle(panel).visibility==='visible' && getComputedStyle(document.querySelector('.nav-overlay')).display!=='none',afterMain:!!(document.querySelector('main').compareDocumentPosition(panel)&Node.DOCUMENT_POSITION_FOLLOWING),desktop:Array.from(document.querySelectorAll('.nav-links a[href]')).filter(link=>!link.closest('main')).map(link=>new URL(link.href).pathname),mobile:Array.from(panel.querySelectorAll('a[href]'),link=>new URL(link.href).pathname)}; toggle.checked=false; toggle.dispatchEvent(new Event('change',{bubbles:true})); return state; })()`
							if err := chromedp.Run(ctx, chromedp.Evaluate(inspectNavigation, &navigation)); err != nil {
								t.Fatalf("inspect navigation %s at %dx%d: %v", path, viewport.width, viewport.height, err)
							}
							if navigation.HasToggle && (navigation.PanelHeight < navigation.Viewport || !navigation.Visible || !navigation.AfterMain || strings.Join(navigation.Desktop, "\n") != strings.Join(navigation.Mobile, "\n")) {
								t.Errorf("%s navigation drawer failed at %dx%d/%s/%s: %+v", path, viewport.width, viewport.height, theme, lang, navigation)
							}
						}
					}
				}
			}
		}
	}
}
