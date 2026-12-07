package service

import (
	"context"
	"encoding/base64"
	"errors"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

func newSecurityTestStore(t *testing.T) *SecurityReportStore {
	t.Helper()
	ddb, err := database.InitDualDB(t.TempDir())
	if err != nil {
		t.Fatalf("InitDualDB: %v", err)
	}
	t.Cleanup(func() { _ = ddb.Close() })
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	return &SecurityReportStore{Store: ddb.GetServerStore(), EncryptionKey: key, PGP: NewPGPKeyManager(ddb.GetServerStore(), t.TempDir())}
}

func sampleReport() SecurityReport {
	return SecurityReport{ResearcherName: "Ada", Component: "api", Severity: "high", Summary: "xss", Steps: "1. do", Impact: "bad",
		CreditPreference: "handle", CreditHandle: "ada77", CVERequested: true}
}

func TestImportPrivateKeepsMetadataAndClusterRowsAtomic(t *testing.T) {
	store := newSecurityTestStore(t)
	manager := store.PGP
	info, err := manager.Generate("Weather", "security@example.test", false)
	if err != nil {
		t.Fatal(err)
	}
	publicBefore, err := manager.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	privateKey, err := manager.PrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	var publicValue, privateValue string
	var publicVersion, privateVersion int64
	for name, target := range map[string]struct {
		value   *string
		version *int64
	}{
		"pgp_pub":      {&publicValue, &publicVersion},
		"pgp_priv_enc": {&privateValue, &privateVersion},
	} {
		if err := store.Store.DB().QueryRow(`SELECT value, version FROM app_secrets WHERE name = ?`, name).Scan(target.value, target.version); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Store.DB().Exec(`CREATE TRIGGER reject_pgp_import BEFORE UPDATE ON app_secrets WHEN NEW.name = 'pgp_priv_enc' BEGIN SELECT RAISE(ABORT, 'injected PGP row failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ImportPrivate(privateKey, "Weather Security"); err == nil {
		t.Fatal("ImportPrivate() succeeded despite the injected app_secrets failure")
	}
	after, err := manager.Info()
	if err != nil {
		t.Fatal(err)
	}
	if after.Fingerprint != info.Fingerprint {
		t.Fatalf("keypair fingerprint after failed import = %q, want %q", after.Fingerprint, info.Fingerprint)
	}
	var publicAfter, privateAfter string
	var publicVersionAfter, privateVersionAfter int64
	for name, target := range map[string]struct {
		value   *string
		version *int64
	}{
		"pgp_pub":      {&publicAfter, &publicVersionAfter},
		"pgp_priv_enc": {&privateAfter, &privateVersionAfter},
	} {
		if err := store.Store.DB().QueryRow(`SELECT value, version FROM app_secrets WHERE name = ?`, name).Scan(target.value, target.version); err != nil {
			t.Fatal(err)
		}
	}
	if publicAfter != publicValue || privateAfter != privateValue || publicVersionAfter != publicVersion || privateVersionAfter != privateVersion {
		t.Fatal("failed PGP import changed one or more cluster key rows")
	}
	publicAfter, err = manager.PublicKey()
	if err != nil || publicAfter != publicBefore {
		t.Fatalf("public key after failed import = %q, %v; want original key", publicAfter, err)
	}
}

func TestSecurityIDWindows(t *testing.T) {
	store := newSecurityTestStore(t)
	id, err := CurrentSecurityID(store.Store)
	if err != nil || len(id) != 16 {
		t.Fatalf("CurrentSecurityID = %q, %v", id, err)
	}
	if !ValidSecurityID(store.Store, id) {
		t.Error("current id must validate")
	}
	secret, _ := InstallationSecret(store.Store)
	if !ValidSecurityID(store.Store, securityIDFor(secret, time.Now().Add(-securityIDWindow*time.Second))) {
		t.Error("previous window id must validate")
	}
	if ValidSecurityID(store.Store, securityIDFor(secret, time.Now().Add(-3*securityIDWindow*time.Second))) {
		t.Error("an id three windows old must not validate")
	}
	for _, bad := range []string{"", "short", strings.Repeat("z", 16)} {
		if ValidSecurityID(store.Store, bad) {
			t.Errorf("%q must not validate", bad)
		}
	}
	again, _ := InstallationSecret(store.Store)
	if string(again) != string(secret) {
		t.Error("installation secret must be stable")
	}
	if fp := SecurityIDFingerprint(id); len(fp) != 8 || strings.Contains(id, fp) && fp == id[:8] {
		t.Errorf("fingerprint %q must be 8 chars and not the raw id prefix", fp)
	}
}

func TestSecurityReportAESRoundTrip(t *testing.T) {
	store := newSecurityTestStore(t)
	tracking, token, err := store.Create("0123456789abcdef", sampleReport(), ReportContact{Name: "Ada", Email: "ada@example.com"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.HasPrefix(tracking, "sec_") || len(tracking) != 20 || len(token) != 64 {
		t.Fatalf("bad ids: %q %q", tracking, token)
	}
	var stored []byte
	var alg string
	_ = database.QueryRowContext(context.Background(), store.Store, database.TimeoutSimpleSelect, `SELECT body_enc, body_alg FROM security_reports WHERE tracking_id = ?`, tracking).Scan(&stored, &alg)
	if alg != "aes-256-gcm" || strings.Contains(string(stored), "xss") {
		t.Fatalf("body must be encrypted with aes-256-gcm, alg=%q", alg)
	}
	var raw string
	_ = database.QueryRowContext(context.Background(), store.Store, database.TimeoutSimpleSelect, `SELECT security_id FROM security_reports WHERE tracking_id = ?`, tracking).Scan(&raw)
	if raw == "0123456789abcdef" {
		t.Error("the raw security id must never be stored")
	}
	report, contact, err := store.Body(tracking)
	if err != nil || report.Summary != "xss" || contact == nil || contact.Email != "ada@example.com" {
		t.Fatalf("Body = %+v %+v %v", report, contact, err)
	}
	if _, _, err := store.Body("sec_missing"); !errors.Is(err, ErrReportNotFound) {
		t.Errorf("missing report error = %v", err)
	}
}

func TestSecurityReportPGPRoundTrip(t *testing.T) {
	store := newSecurityTestStore(t)
	if store.PGP.Exists() {
		t.Fatal("no keypair yet")
	}
	info, err := store.PGP.Generate("Weather", "security@example.com", false)
	if err != nil || len(info.Fingerprint) != 40 || info.ExpiresAt.Before(time.Now().Add(700*24*time.Hour)) {
		t.Fatalf("Generate = %+v %v", info, err)
	}
	if !store.PGP.Exists() {
		t.Fatal("keypair must exist after Generate")
	}
	tracking, _, err := store.Create("0123456789abcdef", sampleReport(), ReportContact{Email: "ada@example.com"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	var alg string
	var stored []byte
	_ = database.QueryRowContext(context.Background(), store.Store, database.TimeoutSimpleSelect, `SELECT body_alg, body_enc FROM security_reports WHERE tracking_id = ?`, tracking).Scan(&alg, &stored)
	if alg != "pgp" || !strings.HasPrefix(string(stored), "-----BEGIN PGP MESSAGE") {
		t.Fatalf("expected a PGP body, alg=%q", alg)
	}
	report, contact, err := store.Body(tracking)
	if err != nil || report.Summary != "xss" || contact == nil || contact.Email != "ada@example.com" {
		t.Fatalf("Body = %+v %+v %v", report, contact, err)
	}
	pub, err := store.PGP.PublicKey()
	if err != nil || !strings.Contains(pub, "BEGIN PGP PUBLIC KEY BLOCK") {
		t.Fatalf("PublicKey = %v", err)
	}
	priv, err := store.PGP.PrivateKey()
	if err != nil || !strings.Contains(priv, "BEGIN PGP PRIVATE KEY BLOCK") {
		t.Fatalf("PrivateKey = %v", err)
	}

	// researcher keys: validation re-armors the public part and drops private material
	cleaned, err := ValidatePublicKey(priv)
	if err != nil || strings.Contains(cleaned, "PRIVATE") {
		t.Fatalf("ValidatePublicKey(private) = %q %v", cleaned, err)
	}
	sealed, err := EncryptToArmoredKey(pub, []byte("hello"))
	if err != nil || !strings.Contains(string(sealed), "BEGIN PGP MESSAGE") {
		t.Fatalf("EncryptToArmoredKey = %v", err)
	}
	if plain, err := store.PGP.Decrypt(sealed); err != nil || string(plain) != "hello" {
		t.Fatalf("Decrypt = %q %v", plain, err)
	}
	if _, err := ValidatePublicKey("not a key"); err == nil {
		t.Error("garbage must not validate")
	}
	if _, err := EncryptToArmoredKey("nope", []byte("x")); err == nil {
		t.Error("EncryptToArmoredKey must reject garbage")
	}

	var previousBody []byte
	if err := database.QueryRowContext(context.Background(), store.Store, database.TimeoutSimpleSelect, `SELECT body_enc FROM security_reports WHERE tracking_id = ?`, tracking).Scan(&previousBody); err != nil {
		t.Fatalf("read report before rotation: %v", err)
	}
	// Rotation re-encrypts every retained report and preserves the previous key briefly.
	rotated, err := store.PGP.Generate("Weather", "security@example.com", true)
	if err != nil || rotated.LastRotatedAt == nil || rotated.Fingerprint == info.Fingerprint {
		t.Fatalf("rotate = %+v %v", rotated, err)
	}
	var currentBody []byte
	if err := database.QueryRowContext(context.Background(), store.Store, database.TimeoutSimpleSelect, `SELECT body_enc FROM security_reports WHERE tracking_id = ?`, tracking).Scan(&currentBody); err != nil {
		t.Fatalf("read report after rotation: %v", err)
	}
	if string(currentBody) == string(previousBody) {
		t.Fatal("rotation must replace each retained PGP-encrypted report body")
	}
	if _, err := os.Stat(store.PGP.oldPrivPath()); err != nil {
		t.Fatalf("previous private key must be retained: %v", err)
	}
	if plain, err := store.PGP.Decrypt(previousBody); err != nil || !strings.Contains(string(plain), `"summary":"xss"`) {
		t.Fatalf("previous in-flight PGP message must remain decryptable during grace: %q %v", plain, err)
	}
	if report, _, err := store.Body(tracking); err != nil || report.Summary != "xss" {
		t.Fatalf("report body after rotation = %+v %v", report, err)
	}

	// export then import restores the same identity without a mismatch warning
	exported, _ := store.PGP.PrivateKey()
	warning, err := store.PGP.ImportPrivate(exported, "Weather Security")
	if err != nil || warning != "" {
		t.Fatalf("ImportPrivate = %q %v", warning, err)
	}
	if warning, _ := store.PGP.ImportPrivate(exported, "someone else"); warning != "identity_mismatch" {
		t.Errorf("identity mismatch warning = %q", warning)
	}
	if _, err := store.PGP.ImportPrivate("garbage", "x"); err == nil {
		t.Error("garbage private key must be rejected")
	}

	// delete revokes and removes the files
	if err := store.PGP.Delete(); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if store.PGP.Exists() {
		t.Error("keypair must not exist after Delete")
	}
	if _, err := store.PGP.PublicKey(); !errors.Is(err, ErrNoKeypair) {
		t.Errorf("PublicKey after Delete = %v", err)
	}
}

func TestPGPRotationFailureKeepsOldKeyAndReportBytes(t *testing.T) {
	store := newSecurityTestStore(t)
	initial, err := store.PGP.Generate("Weather", "security@example.com", false)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	tracking, _, err := store.Create("0123456789abcdef", sampleReport(), ReportContact{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	corrupt := []byte("not an armored PGP message")
	if _, err := database.ExecContext(context.Background(), store.Store, database.TimeoutWrite, `UPDATE security_reports SET body_enc = ? WHERE tracking_id = ?`, corrupt, tracking); err != nil {
		t.Fatalf("corrupt report for rollback test: %v", err)
	}
	if _, err := store.PGP.Generate("Weather", "security@example.com", true); err == nil {
		t.Fatal("rotation must fail when any retained body cannot be decrypted")
	}
	current, err := store.PGP.Info()
	if err != nil || current.Fingerprint != initial.Fingerprint {
		t.Fatalf("failed rotation changed key metadata: %+v %v", current, err)
	}
	var body []byte
	if err := database.QueryRowContext(context.Background(), store.Store, database.TimeoutSimpleSelect, `SELECT body_enc FROM security_reports WHERE tracking_id = ?`, tracking).Scan(&body); err != nil {
		t.Fatalf("read report after rollback: %v", err)
	}
	if string(body) != string(corrupt) {
		t.Fatal("failed rotation must leave report bytes untouched")
	}
	if _, err := store.PGP.PrivateKey(); err != nil {
		t.Fatalf("old private key must remain active after rollback: %v", err)
	}
	for _, path := range []string{store.PGP.pubPath() + ".new", store.PGP.privPath() + ".new", store.PGP.oldPrivPath() + ".new"} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("staged file %q remains after rollback: %v", path, err)
		}
	}
}

func TestSecurityReportStatusMoves(t *testing.T) {
	store := newSecurityTestStore(t)
	tracking, _, _ := store.Create("0123456789abcdef", sampleReport(), ReportContact{})
	if _, err := store.Update(tracking, "triaged", "looking", "2026-12-01"); err != nil {
		t.Fatalf("forward move: %v", err)
	}
	if _, err := store.Update(tracking, "received", "", ""); !errors.Is(err, ErrBadStatusMove) {
		t.Errorf("backward move error = %v", err)
	}
	if _, err := store.Update(tracking, "bogus", "", ""); err == nil {
		t.Error("unknown status must be rejected")
	}
	if _, err := store.Update(tracking, "triaged", strings.Repeat("x", 2001), ""); err == nil {
		t.Error("long comment must be rejected")
	}
	if _, err := store.Update(tracking, "triaged", "", "12/01/2026"); err == nil {
		t.Error("non ISO date must be rejected")
	}
	old, err := store.Update(tracking, "disclosed", "fixed", "")
	if err != nil || old != "triaged" {
		t.Fatalf("close: %q %v", old, err)
	}
	row, _ := store.Get(tracking)
	if row.ClosedAt == nil || row.Status != "disclosed" || row.ResearcherComment != "fixed" {
		t.Fatalf("closed row = %+v", row)
	}
	if _, err := store.Update(tracking, "wont_fix", "", ""); err != nil {
		t.Errorf("wont_fix is allowed from any state: %v", err)
	}
	if rows, err := store.List("wont_fix"); err != nil || len(rows) != 1 {
		t.Errorf("List(wont_fix) = %d %v", len(rows), err)
	}
	if rows, _ := store.List(""); len(rows) != 1 {
		t.Errorf("List(all) = %d", len(rows))
	}
}

func TestSecurityReportResearcherToken(t *testing.T) {
	store := newSecurityTestStore(t)
	tracking, token, _ := store.Create("0123456789abcdef", sampleReport(), ReportContact{})
	if _, err := store.ResearcherView(tracking, "wrong"); !errors.Is(err, ErrReportNotFound) {
		t.Errorf("wrong token = %v", err)
	}
	if _, err := store.ResearcherView("sec_missing", token); !errors.Is(err, ErrReportNotFound) {
		t.Errorf("unknown report = %v", err)
	}
	if row, err := store.ResearcherView(tracking, token); err != nil || row.TrackingID != tracking {
		t.Fatalf("first view = %v", err)
	}
	if _, err := store.ResearcherView(tracking, token); !errors.Is(err, ErrReportNotFound) {
		t.Error("the token works once per day")
	}
	_, _ = database.ExecContext(context.Background(), store.Store, database.TimeoutWrite, `UPDATE security_reports SET token_last_used = '2000-01-01' WHERE tracking_id = ?`, tracking)
	if _, err := store.ResearcherView(tracking, token); err != nil {
		t.Errorf("the token works again on another day: %v", err)
	}
	_, _ = database.ExecContext(context.Background(), store.Store, database.TimeoutWrite, `UPDATE security_reports SET token_last_used = '2000-01-01', closed_at = ? WHERE tracking_id = ?`, time.Now().Add(-31*24*time.Hour), tracking)
	if _, err := store.ResearcherView(tracking, token); !errors.Is(err, ErrReportNotFound) {
		t.Error("the link stops working 30 days after closing")
	}
}

func TestSecurityReportPurgeAndThanks(t *testing.T) {
	store := newSecurityTestStore(t)
	open, _, _ := store.Create("0123456789abcdef", sampleReport(), ReportContact{})
	closedOld, _, _ := store.Create("0123456789abcdef", sampleReport(), ReportContact{})
	closedNew, _, _ := store.Create("0123456789abcdef", sampleReport(), ReportContact{})
	_, _ = database.ExecContext(context.Background(), store.Store, database.TimeoutWrite, `UPDATE security_reports SET status = 'disclosed', closed_at = ? WHERE tracking_id = ?`, time.Now().AddDate(-2, 0, 0), closedOld)
	_, _ = database.ExecContext(context.Background(), store.Store, database.TimeoutWrite, `UPDATE security_reports SET status = 'disclosed', closed_at = ? WHERE tracking_id = ?`, time.Now(), closedNew)
	n, err := store.Purge(0)
	if err != nil || n != 1 {
		t.Fatalf("Purge = %d %v", n, err)
	}
	if _, err := store.Get(open); err != nil {
		t.Error("open reports are never purged")
	}
	if _, err := store.Get(closedOld); !errors.Is(err, ErrReportNotFound) {
		t.Error("an old closed report must be purged")
	}

	if err := store.AddThanks(closedNew); err != nil {
		t.Fatalf("AddThanks: %v", err)
	}
	entries, err := store.Thanks(true)
	if err != nil || len(entries) != 1 || entries[0].Credit != "ada77" {
		t.Fatalf("Thanks = %+v %v", entries, err)
	}
	if err := store.UpdateThanks(entries[0].ID, "Ada L.", false, 2); err != nil {
		t.Fatalf("UpdateThanks: %v", err)
	}
	if visible, _ := store.Thanks(true); len(visible) != 0 {
		t.Error("a hidden entry must not be public")
	}
	if all, _ := store.Thanks(false); len(all) != 1 || all[0].Credit != "Ada L." {
		t.Errorf("admin list = %+v", all)
	}
	if err := store.UpdateThanks(entries[0].ID, " ", true, 0); err == nil {
		t.Error("blank credit must be rejected")
	}

	// preferences: anonymous is numbered, "no" adds nothing
	anon := sampleReport()
	anon.CreditPreference = "anonymous"
	t1, _, _ := store.Create("0123456789abcdef", anon, ReportContact{})
	if err := store.AddThanks(t1); err != nil {
		t.Fatal(err)
	}
	none := sampleReport()
	none.CreditPreference = "no"
	t2, _, _ := store.Create("0123456789abcdef", none, ReportContact{})
	if err := store.AddThanks(t2); err != nil {
		t.Fatal(err)
	}
	all, _ := store.Thanks(false)
	if len(all) != 2 {
		t.Fatalf("expected 2 entries, got %+v", all)
	}
}

func TestBlockedAddr(t *testing.T) {
	for addr, blocked := range map[string]bool{
		"127.0.0.1": true, "10.1.2.3": true, "192.168.0.5": true, "169.254.169.254": true, "::1": true,
		"fe80::1": true, "0.0.0.0": true, "::ffff:10.0.0.1": true, "93.184.216.34": false, "2606:2800:220:1::1": false,
	} {
		if got := blockedAddr(netip.MustParseAddr(addr)); got != blocked {
			t.Errorf("blockedAddr(%s) = %v, want %v", addr, got, blocked)
		}
	}
}

func TestFetchResearcherKeyRefusesUnsafeTargets(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if key, err := FetchResearcherKey(ctx, "  "); key != "" || err != nil {
		t.Errorf("empty input = %q %v", key, err)
	}
	for _, in := range []string{"https://127.0.0.1/key.asc", "https://localhost/key.asc", "https://[::1]/k", "https://" + strings.Repeat("a", 2100)} {
		if _, err := FetchResearcherKey(ctx, in); err == nil {
			t.Errorf("%q must be refused", in)
		}
	}
	if _, err := FetchResearcherKey(ctx, "http://example.com/key.asc"); err == nil {
		t.Error("plain http is not an accepted URL form and not a key block")
	}
}
