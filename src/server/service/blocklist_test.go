package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	_ "modernc.org/sqlite"
)

func TestParseBlocklistAcceptsIPsAndDropsUnsafeRanges(t *testing.T) {
	entries, err := ParseBlocklist(strings.NewReader("# comment\n203.0.113.7\n198.51.100.0/24 label\n10.1.2.3\n"), "ip", "auto")
	if err != nil {
		t.Fatalf("ParseBlocklist returned an error: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(entries))
	}
	if entries[0].prefix.String() != "203.0.113.7/32" || entries[1].prefix.String() != "198.51.100.0/24" {
		t.Fatalf("unexpected parsed prefixes: %v, %v", entries[0].prefix, entries[1].prefix)
	}
}

func TestParseBlocklistNormalizesDomainSource(t *testing.T) {
	entries, err := ParseBlocklist(strings.NewReader("Example.COM.\n*.Sub.Example.com\n"), "domain", "auto")
	if err != nil {
		t.Fatalf("ParseBlocklist returned an error: %v", err)
	}
	if len(entries) != 2 || entries[0].domain != "example.com" || entries[1].domain != "*.sub.example.com" {
		t.Fatalf("unexpected parsed domains: %+v", entries)
	}
}

func TestValidateBlocklistURLRejectsUnsafeDestinations(t *testing.T) {
	for _, rawURL := range []string{
		"http://example.com/list.txt",
		"https://127.0.0.1/list.txt",
		"https://user:password@example.com/list.txt",
		"https://example.com/list.txt#fragment",
	} {
		if err := ValidateBlocklistURL(context.Background(), rawURL); err == nil {
			t.Errorf("ValidateBlocklistURL(%q) unexpectedly succeeded", rawURL)
		}
	}
}

func TestBlocklistManagerLoadsAndChecksPersistedSource(t *testing.T) {
	dataDir := t.TempDir()
	blocklistDir := filepath.Join(dataDir, "security", "blocklists")
	if err := os.MkdirAll(blocklistDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocklistDir, "test_source.txt"), []byte("203.0.113.0/24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocklistDir, "test_source.last_updated"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := NewBlocklistManager(dataDir, config.BlocklistConfig{
		Enabled:      true,
		ExtraSources: []config.BlocklistSourceConfig{{ID: "test_source", Type: "ip", URL: "https://example.com/list", Format: "auto", Enabled: true}},
	})
	result, err := manager.CheckIP("203.0.113.9")
	if err != nil {
		t.Fatalf("CheckIP returned an error: %v", err)
	}
	if !result.Blocked || len(result.MatchedLists) != 1 || result.MatchedLists[0] != "test_source" {
		t.Fatalf("unexpected blocklist result: %+v", result)
	}
}

func TestBlocklistCacheSummaryOmitsSourceDetails(t *testing.T) {
	credentialURL := (&url.URL{
		Scheme: "https",
		User:   url.UserPassword("operator", "secret"),
		Host:   "example.test",
		Path:   "/list",
	}).String()
	dataDir := t.TempDir()
	blocklistDir := filepath.Join(dataDir, "security", "blocklists")
	if err := os.MkdirAll(blocklistDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocklistDir, "test_source.txt"), []byte("203.0.113.0/24\n198.51.100.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	updated := time.Now().UTC().Truncate(time.Second)
	if err := os.WriteFile(filepath.Join(blocklistDir, "test_source.last_updated"), []byte(updated.Format(time.RFC3339)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := NewBlocklistManager(dataDir, config.BlocklistConfig{
		Enabled: true,
		ExtraSources: []config.BlocklistSourceConfig{{
			ID: "test_source", Type: "ip", URL: credentialURL, Format: "auto", Enabled: true,
		}},
	})
	value, err := json.Marshal(manager.CacheSummary())
	if err != nil {
		t.Fatalf("marshal blocklist cache summary: %v", err)
	}
	if strings.Contains(string(value), "operator") || strings.Contains(string(value), "secret") || strings.Contains(string(value), "example.test") {
		t.Fatalf("cache summary exposed source configuration: %s", value)
	}
	var summary BlocklistCacheSummary
	if err := json.Unmarshal(value, &summary); err != nil {
		t.Fatalf("unmarshal blocklist cache summary: %v", err)
	}
	var testSource *BlocklistCacheSourceSummary
	for index := range summary.Sources {
		if summary.Sources[index].ID == "test_source" {
			testSource = &summary.Sources[index]
			break
		}
	}
	if summary.TotalRules != 2 || testSource == nil || testSource.RuleCount != 2 || testSource.UpdatedAt == nil || !testSource.UpdatedAt.Equal(updated) {
		t.Fatalf("unexpected blocklist cache summary: %+v", summary)
	}
}

func TestBlocklistUpdateFailureDoesNotRefreshSummary(t *testing.T) {
	manager := NewBlocklistManager(t.TempDir(), config.BlocklistConfig{
		Enabled: true,
		ExtraSources: []config.BlocklistSourceConfig{{
			ID: "invalid_source", Type: "ip", URL: "http://127.0.0.1/list", Format: "auto", Enabled: true,
		}},
	})
	updates := 0
	manager.SetOnChange(func() { updates++ })
	result := manager.Update(context.Background(), "invalid_source", true)
	if result.Status != "error" {
		t.Fatalf("Update() status = %q, want error", result.Status)
	}
	if updates != 1 {
		t.Fatalf("summary refresh count = %d, want only the initial warm", updates)
	}
}

func TestBlocklistManagerProtectsTrustedProxyAndListenSubnets(t *testing.T) {
	dataDir := t.TempDir()
	blocklistDir := filepath.Join(dataDir, "security", "blocklists")
	if err := os.MkdirAll(blocklistDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocklistDir, "test_source.txt"), []byte("198.51.100.9\n203.0.114.5\n203.0.113.8\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocklistDir, "test_source.last_updated"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := NewBlocklistManager(dataDir, config.BlocklistConfig{Enabled: true, ExtraSources: []config.BlocklistSourceConfig{{ID: "test_source", Type: "ip", URL: "https://example.test/list", Format: "auto", Enabled: true}}})
	manager.SetProtectedRanges("203.0.114.18", []string{"198.51.100.0/24"})
	for _, address := range []string{"198.51.100.9", "203.0.114.5"} {
		result, err := manager.CheckIP(address)
		if err != nil {
			t.Fatalf("CheckIP(%s): %v", address, err)
		}
		if result.Blocked {
			t.Errorf("protected address %s remained in the external blocklist", address)
		}
	}
	result, err := manager.CheckIP("203.0.113.8")
	if err != nil || !result.Blocked {
		t.Fatalf("unprotected address should remain blocked: result=%+v err=%v", result, err)
	}
}

func TestBlocklistManagerPersistsRecentBlockedRequests(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+t.Name()+"_blocklist?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(database.ServerSchema); err != nil {
		t.Fatalf("apply server schema: %v", err)
	}
	manager := NewBlocklistManager(t.TempDir(), config.DefaultBlocklistConfig())
	manager.SetStore(serviceStoreForDB(db))
	manager.RecordBlocked("firehol_level1")
	if got := manager.BlockedToday(); got != 1 {
		t.Fatalf("BlockedToday() = %d, want 1", got)
	}
	manager2 := NewBlocklistManager(t.TempDir(), config.DefaultBlocklistConfig())
	manager2.SetStore(serviceStoreForDB(db))
	if got := manager2.BlockedToday(); got != 1 {
		t.Fatalf("BlockedToday() after manager restart = %d, want persisted count 1", got)
	}
}
