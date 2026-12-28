package model

import (
	"database/sql"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
)

func TestAccountLockoutUsesCanonicalTablesAndClearsPermanently(t *testing.T) {
	usersDB := newModelUsersDB(t)
	serverDB := newModelServerDB(t)
	setModelGlobalDualDB(t, serverDB, usersDB)
	userID := insertTestUser(t, usersDB, "lockout-user", "lockout@example.test")
	store := database.NewStore(usersDB)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	for attempt := 0; attempt < 15; attempt++ {
		if err := RecordAccountLoginFailure(store, "user", userID, now.Add(time.Duration(attempt)*time.Minute)); err != nil {
			t.Fatalf("record failure %d: %v", attempt+1, err)
		}
	}
	locked, err := AccountLocked(store, "user", userID, now.Add(time.Hour))
	if err != nil || !locked {
		t.Fatalf("AccountLocked() = (%t, %v), want true", locked, err)
	}
	var failures, failedAttempts int
	if err := usersDB.QueryRow(`SELECT COUNT(*) FROM login_failures WHERE account_kind='user' AND account_id=?`, userID).Scan(&failures); err != nil {
		t.Fatal(err)
	}
	if err := usersDB.QueryRow(`SELECT failed_attempts FROM users WHERE id=?`, userID).Scan(&failedAttempts); err != nil {
		t.Fatal(err)
	}
	if failures != 15 || failedAttempts != 15 {
		t.Fatalf("stored failures=%d failed_attempts=%d, want 15 each", failures, failedAttempts)
	}
	var permanent int
	if err := usersDB.QueryRow(`SELECT COUNT(*) FROM account_locks WHERE account_kind='user' AND account_id=?`, userID).Scan(&permanent); err != nil {
		t.Fatal(err)
	}
	if permanent != 1 {
		t.Fatalf("permanent account lock rows=%d, want 1", permanent)
	}
	if err := ClearAccountLoginFailures(store, "user", userID, now.Add(time.Hour)); err != nil {
		t.Fatalf("clear lockout: %v", err)
	}
	locked, err = AccountLocked(store, "user", userID, now.Add(time.Hour))
	if err != nil || locked {
		t.Fatalf("AccountLocked() after clear = (%t, %v), want false", locked, err)
	}
	var activity int
	if err := usersDB.QueryRow(`SELECT COUNT(*) FROM user_activity WHERE user_id=? AND event_type='login'`, userID).Scan(&activity); err != nil {
		t.Fatal(err)
	}
	if activity != 16 {
		t.Fatalf("login activity rows=%d, want 15 failures and one success", activity)
	}
}

func TestPrepareAdminLoginResetsAccountStateBeforeSessionWork(t *testing.T) {
	usersDB := newModelUsersDB(t)
	store := database.NewStore(usersDB)
	if _, err := usersDB.Exec(`INSERT INTO admins(username,email,password_hash,failed_attempts,locked_until,lockout_until) VALUES('locked-admin','locked-admin@example.test','hash',8,'2026-12-27 13:00:00','2026-12-27 13:00:00')`); err != nil {
		t.Fatal(err)
	}
	var adminID int64
	if err := usersDB.QueryRow(`SELECT id FROM admins WHERE username='locked-admin'`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := usersDB.Exec(`INSERT INTO login_failures(account_kind,account_id,created_at) VALUES('admin',?,?)`, adminID, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := usersDB.Exec(`INSERT INTO account_locks(account_kind,account_id,created_at) VALUES('admin',?,?)`, adminID, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC)
	if err := PrepareAdminLogin(store, adminID, at); err != nil {
		t.Fatalf("PrepareAdminLogin(): %v", err)
	}
	var failedAttempts int
	var lockedUntil, lastLogin sql.NullString
	if err := usersDB.QueryRow(`SELECT failed_attempts,locked_until,last_login_at FROM admins WHERE id=?`, adminID).Scan(&failedAttempts, &lockedUntil, &lastLogin); err != nil {
		t.Fatal(err)
	}
	actualLogin, parsed := dbtime.ParseStoredTimestamp(lastLogin.String)
	if failedAttempts != 0 || lockedUntil.Valid || !lastLogin.Valid || !parsed || !actualLogin.Equal(at) {
		t.Fatalf("admin login state=(%d,%v,%v), want cleared counters and last_login_at=%s", failedAttempts, lockedUntil, lastLogin, at.Format(time.RFC3339))
	}
	var failures, locks int
	if err := usersDB.QueryRow(`SELECT COUNT(*) FROM login_failures WHERE account_kind='admin' AND account_id=?`, adminID).Scan(&failures); err != nil {
		t.Fatal(err)
	}
	if err := usersDB.QueryRow(`SELECT COUNT(*) FROM account_locks WHERE account_kind='admin' AND account_id=?`, adminID).Scan(&locks); err != nil {
		t.Fatal(err)
	}
	if failures != 0 || locks != 0 {
		t.Fatalf("admin login history remains: failures=%d locks=%d", failures, locks)
	}
}

func TestRecordUserAPIRequestUsesCanonicalDailyCounts(t *testing.T) {
	usersDB := newModelUsersDB(t)
	userID := insertTestUser(t, usersDB, "count-user", "count@example.test")
	store := database.NewStore(usersDB)
	at := time.Date(2026, 12, 27, 23, 30, 0, 0, time.FixedZone("UTC-5", -5*60*60))
	for range 2 {
		if err := RecordUserAPIRequest(store, userID, "success", at); err != nil {
			t.Fatalf("RecordUserAPIRequest(): %v", err)
		}
	}
	var day string
	var requests int
	if err := usersDB.QueryRow(`SELECT day,requests FROM user_api_daily_counts WHERE user_id=?`, userID).Scan(&day, &requests); err != nil {
		t.Fatal(err)
	}
	if day != "2026-12-28" || requests != 2 {
		t.Fatalf("daily aggregate=(%q,%d), want (2026-12-28,2)", day, requests)
	}
	var loginRows int
	if err := usersDB.QueryRow(`SELECT COUNT(*) FROM user_activity WHERE user_id=?`, userID).Scan(&loginRows); err != nil {
		t.Fatal(err)
	}
	if loginRows != 0 {
		t.Fatalf("API requests created %d login activity rows", loginRows)
	}
}
