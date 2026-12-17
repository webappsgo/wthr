package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/server/reqctx"
)

// TestPathSecurityMiddleware_BlocksTraversal verifies the HTTP-level
// middleware rejects raw and percent-encoded traversal sequences with 400,
// and lets legitimate paths through.
func TestPathSecurityMiddleware_BlocksTraversal(t *testing.T) {
	tests := []struct {
		name       string
		rawPath    string
		wantStatus int
	}{
		{"legitimate path", "/api/v1/weather/london", http.StatusOK},
		{"legitimate nested path", "/users/settings/profile", http.StatusOK},
		{"dot-dot traversal", "/api/v1/../../../etc/passwd", http.StatusBadRequest},
		{"encoded dot-dot lower", "/api/v1/%2e%2e/etc/passwd", http.StatusBadRequest},
		{"encoded dot-dot upper", "/api/v1/%2E%2E/etc/passwd", http.StatusBadRequest},
		{"mixed encoded traversal", "/api/v1/..%2f..%2fetc/passwd", http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := PathSecurityMiddleware()(stubOKHandler)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tt.rawPath, nil)
			handler.ServeHTTP(w, req)

			if w.Code != tt.wantStatus {
				t.Errorf("path %q: status = %d, want %d (body=%s)", tt.rawPath, w.Code, tt.wantStatus, w.Body.String())
			}
		})
	}
}

// TestURLNormalizeMiddleware_CollapsesDoubleSlashes verifies repeated
// slashes are collapsed in place (no redirect) before the handler sees the
// path.
func TestURLNormalizeMiddleware_CollapsesDoubleSlashes(t *testing.T) {
	var seenPath string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
	})
	handler := URLNormalizeMiddleware()(next)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api//v1///weather", nil)
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	if seenPath == "" {
		t.Fatal("handler never observed a request path")
	}
	for i := 0; i+1 < len(seenPath); i++ {
		if seenPath[i] == '/' && seenPath[i+1] == '/' {
			t.Errorf("normalized path %q still contains a double slash", seenPath)
			break
		}
	}
}

func TestURLNormalizeMiddlewareRedirectsTrailingSlash(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		wantStatus int
	}{
		{name: "GET", method: http.MethodGet, wantStatus: http.StatusMovedPermanently},
		{name: "HEAD", method: http.MethodHead, wantStatus: http.StatusMovedPermanently},
		{name: "POST preserves method", method: http.MethodPost, wantStatus: http.StatusPermanentRedirect},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				t.Fatal("non-canonical path reached the next handler")
			})
			handler := URLNormalizeMiddleware()(next)
			request := httptest.NewRequest(test.method, "/api/v1/users/?page=2", strings.NewReader("payload"))
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d", response.Code, test.wantStatus)
			}
			if got := response.Header().Get("Location"); got != "/api/v1/users?page=2" {
				t.Errorf("Location = %q, want canonical path with query", got)
			}
		})
	}
}

// TestURLNormalizeMiddleware_RecordsTextRequest verifies the .txt suffix is
// stripped for routing but the text-negotiation signal survives in the
// request context, so handlers still see the AI.md requirements .txt request.
func TestURLNormalizeMiddleware_RecordsTextRequest(t *testing.T) {
	tests := []struct {
		name        string
		requestPath string
		wantPath    string
		wantText    bool
	}{
		{"api route with .txt", "/api/v1/weather.txt", "/api/v1/weather", true},
		{"api route without .txt", "/api/v1/weather", "/api/v1/weather", false},
		{"literal robots.txt left intact", "/robots.txt", "/robots.txt", false},
		{"literal security.txt left intact", "/security.txt", "/security.txt", false},
		{"well-known preview name with txt suffix left intact", "/api/v1/server/administration/web/well-known/preview/security.txt", "/api/v1/server/administration/web/well-known/preview/security.txt", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var seenPath string
			var seenText bool
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seenPath = r.URL.Path
				seenText = reqctx.GetBool(r.Context(), TextRequestKey)
				w.WriteHeader(http.StatusOK)
			})
			handler := URLNormalizeMiddleware()(next)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tt.requestPath, nil)
			handler.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body=%s)", w.Code, w.Body.String())
			}
			if seenPath != tt.wantPath {
				t.Errorf("handler path = %q, want %q", seenPath, tt.wantPath)
			}
			if seenText != tt.wantText {
				t.Errorf("text request signal = %v, want %v", seenText, tt.wantText)
			}
		})
	}
}

// TestValidatePath covers the pure validatePath helper directly - the
// traversal defense used by SafePath/SafeFilePath outside the HTTP layer.
func TestValidatePath(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{"simple relative path", "weather/london", false},
		{"nested relative path", "cache/2026/07/data", false},
		{"empty path treated as root, not an error", "", false},
		{"parent traversal", "../etc/passwd", true},
		{"embedded traversal", "cache/../../etc/passwd", true},
		{"path with dotted segment rejected by segment regex", "cache/file.json", true},
		{"single dot segment", "./cache/file", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validatePath(tt.path)
			if tt.wantErr && err == nil {
				t.Errorf("validatePath(%q) = nil error, want error", tt.path)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("validatePath(%q) = %v, want nil error", tt.path, err)
			}
		})
	}
}

// TestSafePath_NormalizesAndRejectsTraversal verifies SafePath normalizes a
// legitimate relative path and rejects traversal attempts.
func TestSafePath_NormalizesAndRejectsTraversal(t *testing.T) {
	t.Run("legitimate path is normalized", func(t *testing.T) {
		got, err := SafePath("weather/london")
		if err != nil {
			t.Fatalf("SafePath: %v", err)
		}
		if got == "" {
			t.Error("SafePath returned empty string for a legitimate path")
		}
	})

	t.Run("traversal attempt rejected", func(t *testing.T) {
		_, err := SafePath("../../../etc/passwd")
		if err == nil {
			t.Error("SafePath with traversal = nil error, want error")
		}
	})
}

// TestSafeFilePath_RejectsTraversal mirrors TestSafePath_JoinsWithinBase but
// for the file-path-specific helper (used for on-disk file access).
func TestSafeFilePath_RejectsTraversal(t *testing.T) {
	base := "/var/lib/webappsgo/wthr/uploads"

	_, err := SafeFilePath(base, "../../etc/shadow")
	if err == nil {
		t.Error("SafeFilePath with traversal = nil error, want error")
	}

	got, err := SafeFilePath(base, "avatars/user123")
	if err != nil {
		t.Fatalf("SafeFilePath legitimate file: %v", err)
	}
	if got == "" {
		t.Error("SafeFilePath returned empty path for legitimate file")
	}
}
