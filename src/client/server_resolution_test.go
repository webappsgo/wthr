package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/util"
)

func TestCheckServerAddressRequiresProjectDiscoveryIdentity(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want bool
	}{
		{name: "matching identity", body: `{"ok":true,"data":{"name":"wthr"}}`, want: true},
		{name: "other project", body: `{"ok":true,"data":{"name":"other"}}`},
		{name: "not a discovery document", body: `{"ok":false,"data":{"name":"wthr"}}`},
		{name: "invalid json", body: `<html>not found</html>`},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/autodiscover" {
					t.Errorf("request path = %q", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(test.body))
			}))
			defer server.Close()
			_, err := checkServerAddress(server.URL)
			if (err == nil) != test.want {
				t.Errorf("checkServerAddress() error present = %t, want %t", err != nil, !test.want)
			}
		})
	}
}

func TestResolveServerAddressUsesValidatedExplicitServer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WTHR_SERVER_PRIMARY", "")
	t.Setenv("DOMAIN", "")
	t.Setenv("PORT", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(autodiscoverResponse{OK: true, Data: autodiscoverData{Name: projectName}})
	}))
	defer server.Close()

	config := DefaultConfig()
	resolved, tried, err := resolveServerAddress(config, server.URL)
	if err != nil {
		t.Fatalf("resolveServerAddress() error: %v", err)
	}
	if !resolved || config.GetPrimaryServer() != server.URL || len(tried) != 0 {
		t.Fatalf("resolved server = %q, resolved = %t, tried = %v", config.GetPrimaryServer(), resolved, tried)
	}
	stored, err := readStoredServerPrimary("")
	if err != nil {
		t.Fatalf("read stored primary: %v", err)
	}
	if stored != server.URL {
		t.Fatal("validated --server value was not saved when the config primary was empty")
	}
}

func TestResolveServerAddressRejectsInvalidExplicitServer(t *testing.T) {
	t.Setenv("WTHR_SERVER_PRIMARY", "")
	t.Setenv("DOMAIN", "")
	t.Setenv("PORT", "")
	previousOfficialSite := OfficialSite
	OfficialSite = "https://fallback.invalid"
	t.Cleanup(func() { OfficialSite = previousOfficialSite })

	config := DefaultConfig()
	resolved, tried, err := resolveServerAddress(config, "file:///not-a-server")
	if err == nil || resolved || len(tried) != 0 {
		t.Fatal("invalid explicit server did not fail without falling back")
	}
}

func TestDomainServerAddress(t *testing.T) {
	for _, test := range []struct {
		domain string
		port   string
		want   string
	}{
		{domain: "weather.example.test", want: "https://weather.example.test"},
		{domain: "weather.example.test", port: "80", want: "http://weather.example.test:80"},
		{domain: "weather.example.test", port: "64127", want: "https://weather.example.test:64127"},
		{domain: "http://weather.example.test/base", port: "64127", want: "http://weather.example.test:64127/base"},
	} {
		got, err := domainServerAddress(test.domain, test.port)
		if err != nil || got != test.want {
			t.Errorf("domainServerAddress(%q, %q) = %q, %v; want %q", test.domain, test.port, got, err, test.want)
		}
	}
	if _, err := domainServerAddress("weather.example.test", "70000"); err == nil {
		t.Error("invalid port was accepted")
	}
}

func TestDomainServerAddressUsesCleanedDomainEntry(t *testing.T) {
	domains := util.NormalizeDomainEntries("https://Weather.Example.Test.:8443/path?query=1#fragment,weather.example.test")
	if len(domains) != 1 || domains[0] != "weather.example.test" {
		t.Fatalf("normalized DOMAIN entries = %v, want one cleaned primary", domains)
	}
	got, err := domainServerAddress(domains[0], "64127")
	if err != nil || got != "https://weather.example.test:64127" {
		t.Fatalf("domainServerAddress(cleaned DOMAIN) = %q, %v", got, err)
	}
	ftpDomain := (&url.URL{Scheme: "ftp", Host: "invalid.example.test"}).String()
	credentialedDomain := (&url.URL{Scheme: "http", User: url.UserPassword("user", "password"), Host: "example.test"}).String()
	if domains := util.NormalizeDomainEntries(strings.Join([]string{ftpDomain, credentialedDomain}, ",")); len(domains) != 0 {
		t.Fatalf("invalid DOMAIN entries were retained: %v", domains)
	}
}

func TestSaveServerIfUnsetPreservesValidPrimary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	valid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(autodiscoverResponse{OK: true, Data: autodiscoverData{Name: projectName}})
	}))
	defer valid.Close()
	config := DefaultConfig()
	config.Server.Primary = valid.URL
	if err := SaveConfigToProfile(config, ""); err != nil {
		t.Fatalf("save configured primary: %v", err)
	}
	if err := saveServerIfUnset(config, "https://replacement.example.test"); err != nil {
		t.Fatalf("saveServerIfUnset() error: %v", err)
	}
	stored, err := readStoredServerPrimary("")
	if err != nil || stored != valid.URL {
		t.Fatal("valid configured primary was overwritten")
	}
}

func TestOwnerTokenResponseIsSavedForNextRequest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WTHR_TOKEN", "")
	t.Setenv("WTHR_SERVER_PRIMARY", "")
	var requests int
	const issuedToken = "own_unit_test_owner_token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 1 {
			if r.Header.Get("Authorization") != "" {
				t.Error("first anonymous request unexpectedly had authorization")
			}
			_, _ = w.Write([]byte(`{"ok":true,"data":{"owner_token":"` + issuedToken + `"}}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+issuedToken {
			t.Error("the saved owner token was not sent on the next request")
		}
		_, _ = w.Write([]byte(`{"ok":true,"data":{"created":true}}`))
	}))
	defer server.Close()

	config := DefaultConfig()
	config.Server.Primary = server.URL
	client := NewHTTPClient(config)
	stderr, stderrWriter, err := os.Pipe()
	if err != nil {
		t.Fatal("create stderr capture pipe")
	}
	previousStderr := os.Stderr
	os.Stderr = stderrWriter
	t.Cleanup(func() { os.Stderr = previousStderr })
	var first map[string]any
	firstErr := client.PostJSON("/api/v1/locations", map[string]string{"name": "one"}, &first)
	var second map[string]any
	secondErr := client.PostJSON("/api/v1/locations", map[string]string{"name": "two"}, &second)
	os.Stderr = previousStderr
	_ = stderrWriter.Close()
	notice, readErr := io.ReadAll(stderr)
	if readErr != nil {
		t.Fatal("read saved-token notice")
	}
	_ = stderr.Close()
	if firstErr != nil || secondErr != nil {
		t.Fatal("owner-token creation requests failed")
	}
	if requests != 2 || first["ok"] != true || second["ok"] != true {
		t.Fatal("create response bodies were not preserved")
	}
	configPath := CLIConfigFile()
	saved, err := LoadConfig()
	if err != nil || saved.Auth.Token != issuedToken {
		t.Fatal("issued owner token was not persisted")
	}
	info, err := os.Stat(configPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("CLI config file does not have mode 0600")
	}
	if strings.Count(string(notice), "Saved your owner token to ") != 1 || strings.Contains(string(notice), issuedToken) {
		t.Fatal("saved-token notice was missing, repeated, or exposed the token")
	}
}

func TestOwnerTokenIsNotSavedWhenTokenWasAlreadyConfigured(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer existing-token" {
			t.Error("configured token was not sent")
		}
		_, _ = w.Write([]byte(`{"ok":true,"data":{"owner_token":"own_ignored"}}`))
	}))
	defer server.Close()
	config := DefaultConfig()
	config.Server.Primary = server.URL
	config.Auth.Token = "existing-token"
	client := NewHTTPClient(config)
	var response map[string]any
	if err := client.PostJSON("/api/v1/locations", map[string]string{"name": "one"}, &response); err != nil {
		t.Fatalf("PostJSON() error: %v", err)
	}
	if _, err := os.Stat(CLIConfigFile()); !os.IsNotExist(err) {
		t.Fatal("owner token response wrote config despite an existing token")
	}
}
