package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	models "github.com/webappsgo/wthr/src/server/model"
)

func TestPGPKeyserverPublishPersistsRetriesAndSkipsAcceptedServers(t *testing.T) {
	db := setupSecurityTxtServerDB(t)
	dir := t.TempDir()
	manager := NewPGPKeyManager(serviceStoreForDB(db), dir)
	if _, err := manager.Generate("Weather", "security@example.com", false); err != nil {
		t.Fatal(err)
	}
	manager.publisher = func(context.Context, string, string) error { return errors.New("temporary network failure") }
	results, err := manager.PublishToKeyservers(context.Background(), []string{"keys.example"})
	if err != nil || results["keys.example"] == nil {
		t.Fatalf("PublishToKeyservers() = %v, %v; want retryable failure", results, err)
	}
	info, err := manager.Info()
	if err != nil {
		t.Fatal(err)
	}
	state, err := manager.publishState()
	if err != nil {
		t.Fatal(err)
	}
	record := state.Fingerprints[info.Fingerprint]["keys.example"]
	if record.Attempts != 1 || record.NextAttempt == nil || record.Final || record.PublishedAt != nil {
		t.Fatalf("failed publish state = %#v", record)
	}
	past := time.Now().UTC().Add(-time.Minute)
	record.NextAttempt = &past
	state.Fingerprints[info.Fingerprint]["keys.example"] = record
	if err := manager.savePublishState(state); err != nil {
		t.Fatal(err)
	}
	calls := 0
	manager.publisher = func(context.Context, string, string) error { calls++; return nil }
	if err := manager.RetryKeyserverPublishes(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("retry publisher calls = %d, want 1", calls)
	}
	info, err = manager.Info()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := info.KeyserversPublished["keys.example"]; !ok {
		t.Fatal("successful retry was not recorded in the database")
	}
	results, err = manager.PublishToKeyservers(context.Background(), []string{"keys.example"})
	if err != nil || len(results) != 0 || calls != 1 {
		t.Fatalf("accepted server was not skipped: results=%v err=%v calls=%d", results, err, calls)
	}
}

func TestPGPKeyserverPermanentFailureIsFinal(t *testing.T) {
	db := setupSecurityTxtServerDB(t)
	manager := NewPGPKeyManager(serviceStoreForDB(db), t.TempDir())
	if _, err := manager.Generate("Weather", "security@example.com", false); err != nil {
		t.Fatal(err)
	}
	manager.publisher = func(context.Context, string, string) error { return errors.New("status 400") }
	if _, err := manager.PublishToKeyservers(context.Background(), []string{"keys.example"}); err != nil {
		t.Fatal(err)
	}
	info, err := manager.Info()
	if err != nil {
		t.Fatal(err)
	}
	state, err := manager.publishState()
	if err != nil {
		t.Fatal(err)
	}
	if record := state.Fingerprints[info.Fingerprint]["keys.example"]; !record.Final || record.NextAttempt != nil {
		t.Fatalf("permanent failure state = %#v", record)
	}
	encoded, err := json.Marshal(state)
	if err != nil || len(encoded) == 0 {
		t.Fatalf("persisted state is not valid JSON: %v", err)
	}
}

func TestSyncClusterKeyFilesCopiesVersionedRowsAndRejectsIncompletePair(t *testing.T) {
	db := setupSecurityTxtServerDB(t)
	store := serviceStoreForDB(db)
	dir := t.TempDir()
	manager := NewPGPKeyManager(store, dir)
	if err := manager.SyncClusterKeyFiles(); err != nil {
		t.Fatalf("SyncClusterKeyFiles() with no keypair: %v", err)
	}
	publicKey := []byte("armored public key")
	privateKey := []byte("encrypted private key")
	for _, row := range []struct {
		name  string
		value []byte
	}{{"pgp_pub", publicKey}, {"pgp_priv_enc", privateKey}} {
		if _, err := db.Exec(`INSERT INTO app_secrets (name, value, version, updated_at) VALUES (?, ?, 7, CURRENT_TIMESTAMP)`, row.name, base64.StdEncoding.EncodeToString(row.value)); err != nil {
			t.Fatal(err)
		}
	}
	if err := manager.SyncClusterKeyFiles(); err != nil {
		t.Fatalf("SyncClusterKeyFiles(): %v", err)
	}
	for _, file := range []struct {
		path string
		want []byte
		mode os.FileMode
	}{{manager.pubPath(), publicKey, 0o644}, {manager.privPath(), privateKey, 0o600}} {
		data, err := os.ReadFile(file.path)
		if err != nil {
			t.Fatalf("read synced key %s: %v", filepath.Base(file.path), err)
		}
		if string(data) != string(file.want) {
			t.Errorf("synced key %s = %q, want %q", filepath.Base(file.path), data, file.want)
		}
		info, err := os.Stat(file.path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != file.mode {
			t.Errorf("synced key %s mode = %04o, want %04o", filepath.Base(file.path), info.Mode().Perm(), file.mode)
		}
	}
	if _, err := db.Exec(`UPDATE app_secrets SET value = ?, version = 8 WHERE name = 'pgp_pub'`, base64.StdEncoding.EncodeToString([]byte("updated public key"))); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE app_secrets SET value = ?, version = 8 WHERE name = 'pgp_priv_enc'`, base64.StdEncoding.EncodeToString([]byte("updated private key"))); err != nil {
		t.Fatal(err)
	}
	if err := manager.SyncClusterKeyFiles(); err != nil {
		t.Fatalf("SyncClusterKeyFiles() after version change: %v", err)
	}
	if data, err := os.ReadFile(manager.pubPath()); err != nil || string(data) != "updated public key" {
		t.Fatalf("versioned public key = %q, %v", data, err)
	}

	if _, err := db.Exec(`DELETE FROM app_secrets WHERE name = 'pgp_priv_enc'`); err != nil {
		t.Fatal(err)
	}
	manager.syncedVersion = 0
	if err := manager.SyncClusterKeyFiles(); err == nil {
		t.Fatal("SyncClusterKeyFiles() accepted an incomplete cluster keypair")
	}
}

func TestSyncClusterKeyFilesRejectsCorruptionAndAppliesTombstones(t *testing.T) {
	tests := []struct {
		name           string
		publicValue    string
		publicVersion  int
		privateValue   string
		privateVersion int
		wantError      bool
		wantTombstone  bool
	}{
		{name: "mismatched versions", publicValue: base64.StdEncoding.EncodeToString([]byte("public")), publicVersion: 3, privateValue: base64.StdEncoding.EncodeToString([]byte("private")), privateVersion: 4, wantError: true},
		{name: "half-empty pair", publicValue: "", publicVersion: 3, privateValue: base64.StdEncoding.EncodeToString([]byte("private")), privateVersion: 3, wantError: true},
		{name: "invalid public data", publicValue: "%%%", publicVersion: 3, privateValue: base64.StdEncoding.EncodeToString([]byte("private")), privateVersion: 3, wantError: true},
		{name: "invalid private data", publicValue: base64.StdEncoding.EncodeToString([]byte("public")), publicVersion: 3, privateValue: "%%%", privateVersion: 3, wantError: true},
		{name: "tombstone removes local key files", publicValue: "", publicVersion: 3, privateValue: "", privateVersion: 3, wantTombstone: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db := setupSecurityTxtServerDB(t)
			dir := t.TempDir()
			manager := NewPGPKeyManager(serviceStoreForDB(db), dir)
			for _, row := range []struct {
				name    string
				value   string
				version int
			}{{"pgp_pub", test.publicValue, test.publicVersion}, {"pgp_priv_enc", test.privateValue, test.privateVersion}} {
				if _, err := db.Exec(`INSERT INTO app_secrets (name, value, version, updated_at) VALUES (?, ?, ?, CURRENT_TIMESTAMP)`, row.name, row.value, row.version); err != nil {
					t.Fatal(err)
				}
			}
			if test.wantTombstone {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				for _, path := range []string{manager.pubPath(), manager.privPath()} {
					if err := os.WriteFile(path, []byte("stale"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			err := manager.SyncClusterKeyFiles()
			if (err != nil) != test.wantError {
				t.Fatalf("SyncClusterKeyFiles() error = %v, wantError %t", err, test.wantError)
			}
			if test.wantTombstone {
				for _, path := range []string{manager.pubPath(), manager.privPath()} {
					if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("tombstoned key file %s still exists or could not be checked: %v", filepath.Base(path), err)
					}
				}
			}
		})
	}
}

// setupSecurityTxtServerDB opens a fresh in-memory SQLite database with the
// real production ServerSchema applied (server_config lives there),
// uniquely named per test via t.Name().
func setupSecurityTxtServerDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+t.Name()+"_securitytxt?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})

	if _, err := db.Exec(database.ServerSchema); err != nil {
		t.Fatalf("apply ServerSchema: %v", err)
	}
	return db
}

// wireSecurityTxtGlobalDB wires database.SetGlobalDualDB since SettingsModel
// reads/writes via database.GetServerDB() rather than its injected DB
// field, and restores nil afterward.
func wireSecurityTxtGlobalDB(t *testing.T, serverDB *sql.DB) {
	t.Helper()
	database.SetGlobalDualDB(&database.DualDB{Server: serverDB})
	t.Cleanup(func() { database.SetGlobalDualDB(nil) })
}

// newSecurityTxtService is the standard fixture: in-memory DB with schema
// applied, global DB wired, and a real SettingsModel/SecurityTxtService.
func newSecurityTxtService(t *testing.T) (*SecurityTxtService, *sql.DB) {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatalf("write isolated config: %v", err)
	}
	previousConfig := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Web.Security.ReportURL = ""
	cfg.Server.Contact.Security.Email = "security@example.com"
	cfg.Server.Pages.Contact.Enabled = true
	cfg.Server.I18n.DefaultLanguage = "en"
	cfg.Server.I18n.AvailableLanguages = []string{"en"}
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	db := setupSecurityTxtServerDB(t)
	wireSecurityTxtGlobalDB(t, db)
	sm := &models.SettingsModel{Store: serviceStoreForDB(db)}
	return NewSecurityTxtService(sm), db
}

// TestSecurityTxt_Generate_DefaultContact covers canonical contacts and
// required fields when the repository contact URL is unset.
func TestSecurityTxt_Generate_DefaultContact(t *testing.T) {
	svc, _ := newSecurityTxtService(t)
	out := svc.Generate("https://example.com")

	if !strings.Contains(out, "Contact: mailto:security@example.com") {
		t.Errorf("expected canonical security contact line, got:\n%s", out)
	}
	if !strings.Contains(out, "# This file follows RFC 9116") {
		t.Errorf("expected RFC 9116 comment header, got:\n%s", out)
	}
	if strings.Contains(out, "Preferred-Languages:") {
		t.Errorf("single-language configuration must omit Preferred-Languages, got:\n%s", out)
	}
	if strings.Contains(out, "Canonical:") {
		t.Errorf("AI.md does not configure a Canonical field, got:\n%s", out)
	}
}

func TestSecurityTxt_Generate_ContactOrder(t *testing.T) {
	svc, db := newSecurityTxtService(t)
	cfg := config.GetGlobalConfig()
	cfg.Web.Security.ReportURL = "https://github.com/o/r/security/advisories/new"
	cfg.Server.Contact.Security.Email = "security@example.com"
	out := svc.Generate("https://example.com")
	id, err := CurrentSecurityID(serviceStoreForDB(db))
	if err != nil {
		t.Fatal(err)
	}
	first := strings.Index(out, "Contact: https://github.com/o/r/security/advisories/new")
	second := strings.Index(out, "Contact: https://example.com/server/contact?security_id="+id)
	third := strings.Index(out, "Contact: mailto:security@example.com")
	if first < 0 || second < first || third < second {
		t.Fatalf("Contact lines must use repository, instance form, then canonical email:\n%s", out)
	}
}

// TestSecurityTxt_Generate_ExpiresAutoRenew_Empty covers the boundary where
// security.expires is unset: Generate must auto-renew to ~1 year from now
// AND persist it, so a subsequent call returns the SAME value (idempotency
// of the side-effecting read after the first renewal).
func TestSecurityTxt_Generate_ExpiresAutoRenew_Empty(t *testing.T) {
	svc, _ := newSecurityTxtService(t)

	out1 := svc.Generate("https://example.com")
	expires1 := extractSecurityTxtField(t, out1, "Expires")
	parsed1, err := time.Parse(time.RFC3339, expires1)
	if err != nil {
		t.Fatalf("parse first Expires value %q: %v", expires1, err)
	}
	wantApprox := time.Now().AddDate(1, 0, 0)
	if diff := parsed1.Sub(wantApprox); diff > time.Minute || diff < -time.Minute {
		t.Errorf("Expires = %v, want ~%v", parsed1, wantApprox)
	}

	// Idempotency: generating again must reuse the persisted value, not
	// silently drift forward another year.
	out2 := svc.Generate("https://example.com")
	expires2 := extractSecurityTxtField(t, out2, "Expires")
	if expires1 != expires2 {
		t.Errorf("expected persisted Expires to be stable across calls, got %q then %q", expires1, expires2)
	}
}

// TestSecurityTxt_Generate_ExpiresAutoRenew_Unparsable covers a corrupted
// stored value (not RFC3339): must be treated the same as empty (auto-renew
// and persist).
func TestSecurityTxt_Generate_ExpiresAutoRenew_Unparsable(t *testing.T) {
	svc, db := newSecurityTxtService(t)
	sm := &models.SettingsModel{Store: serviceStoreForDB(db)}
	if err := sm.SetString("security.expires", "not-a-date"); err != nil {
		t.Fatalf("seed expires: %v", err)
	}

	out := svc.Generate("https://example.com")
	expires := extractSecurityTxtField(t, out, "Expires")
	if _, err := time.Parse(time.RFC3339, expires); err != nil {
		t.Errorf("expected renewed Expires to be valid RFC3339, got %q: %v", expires, err)
	}
}

// TestSecurityTxt_Generate_ExpiresAutoRenew_Past covers a stored value that
// is a valid timestamp but already in the past: must be renewed, not kept.
func TestSecurityTxt_Generate_ExpiresAutoRenew_Past(t *testing.T) {
	svc, db := newSecurityTxtService(t)
	sm := &models.SettingsModel{Store: serviceStoreForDB(db)}
	past := time.Now().AddDate(0, 0, -1).Format(time.RFC3339)
	if err := sm.SetString("security.expires", past); err != nil {
		t.Fatalf("seed expires: %v", err)
	}

	out := svc.Generate("https://example.com")
	expires := extractSecurityTxtField(t, out, "Expires")
	if expires == past {
		t.Error("expected past Expires value to be renewed, but it was unchanged")
	}
}

// TestSecurityTxt_Generate_ExpiresPreservedWhenValid covers the case where
// a valid future Expires is already stored: Generate must NOT overwrite it.
func TestSecurityTxt_Generate_ExpiresPreservedWhenValid(t *testing.T) {
	svc, _ := newSecurityTxtService(t)
	future := time.Now().AddDate(0, 6, 0).Format(time.RFC3339)
	config.GetGlobalConfig().Web.Security.Expires = future

	out := svc.Generate("https://example.com")
	expires := extractSecurityTxtField(t, out, "Expires")
	if expires != future {
		t.Errorf("expected preserved Expires %q, got %q", future, expires)
	}
}

// TestSecurityTxt_Generate_OptionalFields covers the PART 11 lines: Policy and
// Only the configured RFC 9116 fields and a present PGP key are emitted.
func TestSecurityTxt_Generate_OptionalFields(t *testing.T) {
	svc, db := newSecurityTxtService(t)
	svc.keyDir = t.TempDir()

	out := svc.Generate("https://example.com")
	for _, want := range []string{"Policy: https://example.com/server/security/policy\n", "Expires:"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in output:\n%s", want, out)
		}
	}
	for _, prefix := range []string{"Encryption:", "Hiring:", "Acknowledgments:", "Canonical:"} {
		if strings.Contains(out, prefix) {
			t.Errorf("did not expect %q line when unset, got:\n%s", prefix, out)
		}
	}

	if _, err := NewPGPKeyManager(serviceStoreForDB(db), svc.keyDir).Generate("Weather", "security@example.com", false); err != nil {
		t.Fatalf("generate keypair: %v", err)
	}
	cfg := config.GetGlobalConfig()
	cfg.Web.Security.ReportURL = "https://github.com/o/r/security/advisories/new"
	cfg.Server.Contact.Security.Email = "sec@example.com"
	out = svc.Generate("https://example.com")
	id, _ := CurrentSecurityID(serviceStoreForDB(db))
	for _, want := range []string{
		"Encryption: https://example.com/.well-known/pgp-key.asc",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected line %q in output:\n%s", want, out)
		}
	}
	first := strings.Index(out, "Contact: https://github.com/o/r/security/advisories/new")
	second := strings.Index(out, "Contact: https://example.com/server/contact?security_id="+id)
	third := strings.Index(out, "Contact: mailto:sec@example.com")
	if first < 0 || second < first || third < second {
		t.Errorf("Contact lines must be report URL, form, mailto in order:\n%s", out)
	}
}

// TestSecurityTxt_GetConfig covers both the empty-DB default map and a
// fully-populated map, verifying all 8 keys are present.
func TestSecurityTxt_GetConfig(t *testing.T) {
	svc, db := newSecurityTxtService(t)

	cfg := svc.GetConfig()
	wantKeys := []string{"contact", "expires", "languages", "canonical", "report_url", "keyservers", "hiring"}
	for _, k := range wantKeys {
		if _, ok := cfg[k]; !ok {
			t.Errorf("expected key %q in GetConfig() result, got %v", k, cfg)
		}
	}
	if cfg["languages"] != "en" {
		t.Errorf("languages default = %v, want %q", cfg["languages"], "en")
	}
	if cfg["contact"] != "" {
		t.Errorf("contact default = %v, want empty string", cfg["contact"])
	}

	sm := &models.SettingsModel{Store: serviceStoreForDB(db)}
	if err := sm.SetString("security.contact", "sec@example.com"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	cfg = svc.GetConfig()
	if cfg["contact"] != "sec@example.com" {
		t.Errorf("contact = %v, want %q", cfg["contact"], "sec@example.com")
	}
}

// TestSecurityTxt_UpdateConfig covers writing multiple keys at once and
// verifies each is persisted and readable back via GetConfig.
func TestSecurityTxt_UpdateConfig(t *testing.T) {
	svc, _ := newSecurityTxtService(t)

	err := svc.UpdateConfig(map[string]string{
		"contact":   "new-sec@example.com",
		"languages": "en, es",
	})
	if err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}

	cfg := svc.GetConfig()
	if cfg["contact"] != "new-sec@example.com" {
		t.Errorf("contact = %v, want %q", cfg["contact"], "new-sec@example.com")
	}
	if cfg["languages"] != "en, es" {
		t.Errorf("languages = %v, want %q", cfg["languages"], "en, es")
	}
}

// TestSecurityTxt_UpdateConfig_Empty covers the boundary of an empty map:
// must be a safe no-op, not an error.
func TestSecurityTxt_UpdateConfig_Empty(t *testing.T) {
	svc, _ := newSecurityTxtService(t)
	if err := svc.UpdateConfig(map[string]string{}); err != nil {
		t.Errorf("UpdateConfig(empty) unexpected error: %v", err)
	}
}

// TestSecurityTxt_CheckExpiry is table-driven over: unset, unparsable,
// expiring soon (<30d), and far in the future.
func TestSecurityTxt_CheckExpiry(t *testing.T) {
	tests := []struct {
		name string
		// empty means do not seed
		seed           string
		wantNeedsRenew bool
	}{
		{"unset", "", true},
		{"unparsable", "garbage", true},
		{"expiring in 10 days", time.Now().Add(10 * 24 * time.Hour).Format(time.RFC3339), true},
		{"already expired", time.Now().Add(-24 * time.Hour).Format(time.RFC3339), true},
		{"far future", time.Now().AddDate(2, 0, 0).Format(time.RFC3339), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, db := newSecurityTxtService(t)
			if tt.seed != "" {
				sm := &models.SettingsModel{Store: serviceStoreForDB(db)}
				if err := sm.SetString("security.expires", tt.seed); err != nil {
					t.Fatalf("seed: %v", err)
				}
			}
			needsRenewal, _ := svc.CheckExpiry()
			if needsRenewal != tt.wantNeedsRenew {
				t.Errorf("CheckExpiry() needsRenewal = %v, want %v", needsRenewal, tt.wantNeedsRenew)
			}
		})
	}
}

// TestSecurityTxt_AutoRenew covers the happy path (sets ~1yr from now) and
// idempotency (calling twice in a row both succeed and each leaves a valid,
// non-expiring value).
func TestSecurityTxt_AutoRenew(t *testing.T) {
	svc, db := newSecurityTxtService(t)

	if err := svc.AutoRenew(); err != nil {
		t.Fatalf("AutoRenew: %v", err)
	}
	sm := &models.SettingsModel{Store: serviceStoreForDB(db)}
	got := sm.GetString("security.expires", "")
	parsed, err := time.Parse(time.RFC3339, got)
	if err != nil {
		t.Fatalf("parse renewed expires %q: %v", got, err)
	}
	want := time.Now().AddDate(1, 0, 0)
	if diff := parsed.Sub(want); diff > time.Minute || diff < -time.Minute {
		t.Errorf("AutoRenew set Expires = %v, want ~%v", parsed, want)
	}

	// Idempotency: calling again succeeds and still yields a non-expired value.
	if err := svc.AutoRenew(); err != nil {
		t.Fatalf("second AutoRenew: %v", err)
	}
	needsRenewal, _ := svc.CheckExpiry()
	if needsRenewal {
		t.Error("expected CheckExpiry to report no renewal needed after AutoRenew")
	}
}

// extractSecurityTxtField pulls the value portion of a "Field: value" line
// out of a generated security.txt body, failing the test if absent.
func extractSecurityTxtField(t *testing.T, content, field string) string {
	t.Helper()
	prefix := field + ": "
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	t.Fatalf("field %q not found in content:\n%s", field, content)
	return ""
}
