package handler

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
)

// TestNewSSLHandler verifies the handler stores its directory and database.
func TestNewSSLHandler(t *testing.T) {
	db := newTestServerDB(t)
	h := NewSSLHandler("/tmp/example/certs", storeForDB(db), "192.0.2.1:8443")
	if h == nil {
		t.Fatal("expected non-nil handler")
	}
	if h.certsDir != "/tmp/example/certs" {
		t.Errorf("certsDir = %q, want %q", h.certsDir, "/tmp/example/certs")
	}
	if h.db.DB() != db {
		t.Error("expected db field to be the passed *sql.DB")
	}
}

func TestGetCertificateInfoUsesVerifiedActiveCertificate(t *testing.T) {
	now := time.Now()
	cert := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "weather.example"},
		Issuer:    pkix.Name{CommonName: "Example CA"},
		NotBefore: now.Add(-time.Hour),
		NotAfter:  now.Add(48 * time.Hour),
		DNSNames:  []string{"weather.example"},
	}
	h := NewSSLHandler(t.TempDir(), nil, "127.0.0.1:443")
	h.SetCertificateInfoSource(func() *x509.Certificate { return cert })
	info, err := h.getCertificateInfo()
	if err != nil {
		t.Fatal(err)
	}
	if info.Subject != "weather.example" || info.Issuer != "Example CA" || !info.IsValid {
		t.Fatalf("certificate info = %+v", info)
	}
}

func TestGetCertificateInfoWithoutActiveCertificate(t *testing.T) {
	h := NewSSLHandler(t.TempDir(), nil, "")
	if _, err := h.getCertificateInfo(); err == nil {
		t.Fatal("expected missing active certificate error")
	}
}

// TestCalculateNextRenewal_Future verifies a certificate expiring well in
// the future returns a formatted renewal date 30 days before expiry.
func TestCalculateNextRenewal_Future(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	notAfter := time.Now().Add(60 * 24 * time.Hour)
	got := calculateNextRenewal(req, notAfter)

	want := notAfter.Add(-30 * 24 * time.Hour).Format("2006-01-02 15:04")
	if got != want {
		t.Errorf("calculateNextRenewal() = %q, want %q", got, want)
	}
}

// TestCalculateNextRenewal_PastRenewalWindow verifies a certificate whose
// 30-day-before-expiry renewal window has already passed returns the
// translated "Now" value.
func TestCalculateNextRenewal_PastRenewalWindow(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	// Expires in 10 days: the renewal date (expiry-30d) is already in the past.
	notAfter := time.Now().Add(10 * 24 * time.Hour)
	got := calculateNextRenewal(req, notAfter)

	want := Translate(req, "admin.ssl.status.now")
	if got != want {
		t.Errorf("calculateNextRenewal() = %q, want %q", got, want)
	}
}

func TestSSLAdminActionFormRefusalsRenderWithoutRedirect(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		form   url.Values
		status int
		action func(http.ResponseWriter, *http.Request)
	}{
		{
			name:   "certificate revocation",
			path:   "/server/console/ssl/revoke",
			form:   url.Values{"domain": {"example.com"}},
			status: http.StatusInternalServerError,
			action: func(w http.ResponseWriter, r *http.Request) {
				NewSSLHandler(t.TempDir(), nil, "").RevokeCertificate(w, r)
			},
		},
		{
			name:   "automatic renewal",
			path:   "/server/console/ssl/auto-renew",
			form:   url.Values{"domains": {"example.com, api.example.com"}, "challengeType": {"http-01"}},
			status: http.StatusBadRequest,
			action: func(w http.ResponseWriter, r *http.Request) {
				NewSSLHandler(t.TempDir(), nil, "").StartAutoRenewal(w, r)
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			previousConfig := config.GetGlobalConfig()
			cfg := config.DefaultAppConfig()
			cfg.Server.SSL.LetsEncrypt.Email = ""
			cfg.Server.Contact.Admin.Email = ""
			config.SetGlobalConfig(cfg)
			t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
			previousRenderer := middleware.RenderHTML
			middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(status)
				_, _ = w.Write([]byte("SSL/TLS"))
			}
			t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
			request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(test.form.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			response := httptest.NewRecorder()
			test.action(response, request)
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d; body: %s", response.Code, test.status, response.Body.String())
			}
			if got := response.Header().Get("Location"); got != "" {
				t.Errorf("refusal redirected to %q", got)
			}
			if !strings.Contains(response.Header().Get("Content-Type"), "text/html") || !strings.Contains(response.Body.String(), "SSL/TLS") {
				t.Errorf("form refusal did not render the SSL page: %s", response.Body.String())
			}
		})
	}
}

func TestSplitSSLFormDomains(t *testing.T) {
	got := splitSSLFormDomains(" example.com,\napi.example.com \t, ")
	want := []string{"example.com", "api.example.com"}
	if len(got) != len(want) {
		t.Fatalf("domains = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("domains = %v, want %v", got, want)
			break
		}
	}
	for _, challenge := range []string{"http-01", "tls-alpn-01", "dns-01"} {
		if !isSSLChallengeType(challenge) {
			t.Errorf("isSSLChallengeType(%q) = false, want true", challenge)
		}
	}
	if isSSLChallengeType("invalid") {
		t.Error("isSSLChallengeType(invalid) = true, want false")
	}
}
