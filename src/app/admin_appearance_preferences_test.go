package app

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

func TestAdminAppearancePreferencesReadAndPatchUseOnlyAppearanceFields(t *testing.T) {
	dsn := fmt.Sprintf("file:admin_appearance_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	_, err = db.Exec(`CREATE TABLE admin_preferences (
		admin_id INTEGER PRIMARY KEY, theme TEXT NOT NULL, font_size TEXT NOT NULL,
		reduce_motion BOOLEAN NOT NULL, date_format TEXT NOT NULL, time_format TEXT NOT NULL,
		preferences TEXT NOT NULL DEFAULT '{}', updated_at TEXT NOT NULL DEFAULT ''
	)`)
	if err != nil {
		t.Fatalf("create admin preference table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO admin_preferences (admin_id, theme, font_size, reduce_motion, date_format, time_format, preferences) VALUES (7, 'dark', 'medium', 0, 'YYYY-MM-DD', '24h', '{}')`); err != nil {
		t.Fatalf("insert preferences: %v", err)
	}
	store := database.NewStore(db)
	preferences, err := loadAdminAppearancePreferences(store, 7)
	if err != nil {
		t.Fatalf("load admin appearance preferences: %v", err)
	}
	if preferences != (serverroute.AdminAppearancePreferences{Theme: "dark", FontSize: "medium", DateFormat: "YYYY-MM-DD", TimeFormat: "24h"}) {
		t.Fatalf("loaded preferences = %#v", preferences)
	}
	fontSize := "large"
	reduceMotion := true
	updated, err := updateAdminAppearancePreferences(store, 7, serverroute.AdminAppearancePreferencesPatch{FontSize: &fontSize, ReduceMotion: &reduceMotion})
	if err != nil {
		t.Fatalf("update admin appearance preferences: %v", err)
	}
	if updated.FontSize != "large" || !updated.ReduceMotion || updated.Theme != "dark" {
		t.Fatalf("updated preferences = %#v", updated)
	}
	var savedFontSize string
	var savedReduceMotion bool
	if err := db.QueryRow(`SELECT font_size, reduce_motion FROM admin_preferences WHERE admin_id = 7`).Scan(&savedFontSize, &savedReduceMotion); err != nil {
		t.Fatalf("read saved preferences: %v", err)
	}
	if savedFontSize != "large" || !savedReduceMotion {
		t.Fatalf("stored font_size/reduce_motion = %q/%t", savedFontSize, savedReduceMotion)
	}
	invalid := "huge"
	if _, err := updateAdminAppearancePreferences(store, 7, serverroute.AdminAppearancePreferencesPatch{FontSize: &invalid}); err == nil {
		t.Fatal("invalid font size was accepted")
	}
}

func TestSaveAdminAppearancePreferencesForm(t *testing.T) {
	t.Run("malformed form redirects with an error", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/server/admin/preferences", strings.NewReader("%"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()

		saveAdminAppearancePreferencesForm(response, req, nil)

		if response.Code != http.StatusSeeOther || response.Header().Get("Location") != req.URL.Path {
			t.Fatalf("response = %d %q, want redirect to %q", response.Code, response.Header().Get("Location"), req.URL.Path)
		}
	})

	t.Run("unauthenticated form redirects with an error", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/server/admin/preferences", strings.NewReader("theme=dark"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()

		saveAdminAppearancePreferencesForm(response, req, nil)

		if response.Code != http.StatusSeeOther || response.Header().Get("Location") != req.URL.Path {
			t.Fatalf("response = %d %q, want redirect to %q", response.Code, response.Header().Get("Location"), req.URL.Path)
		}
	})

	t.Run("valid and invalid preferences use post redirect get feedback", func(t *testing.T) {
		db, store := newAppearancePreferencesTestStore(t)
		for _, test := range []struct {
			name       string
			form       url.Values
			wantTheme  string
			wantCookie bool
		}{
			{name: "valid", form: url.Values{"theme": {"light"}, "font_size": {"large"}, "reduce_motion": {"on"}, "date_format": {"MM/DD/YYYY"}, "time_format": {"12h"}}, wantTheme: "light", wantCookie: true},
			{name: "invalid font size", form: url.Values{"theme": {"dark"}, "font_size": {"huge"}}},
		} {
			t.Run(test.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, "/server/admin/preferences", strings.NewReader(test.form.Encode()))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				req = req.WithContext(reqctx.SetValue(req.Context(), "admin_id", int64(7)))
				response := httptest.NewRecorder()

				saveAdminAppearancePreferencesForm(response, req, store)

				if response.Code != http.StatusSeeOther || response.Header().Get("Location") != req.URL.Path {
					t.Fatalf("response = %d %q, want redirect to %q", response.Code, response.Header().Get("Location"), req.URL.Path)
				}
				if test.wantCookie && len(response.Result().Cookies()) == 0 {
					t.Fatal("successful save did not return flash feedback")
				}
				var theme string
				if err := db.QueryRow(`SELECT theme FROM admin_preferences WHERE admin_id = 7`).Scan(&theme); err != nil {
					t.Fatalf("read saved theme: %v", err)
				}
				wantTheme := test.wantTheme
				if wantTheme == "" {
					wantTheme = "light"
				}
				if theme != wantTheme {
					t.Fatalf("saved theme = %q, want %q", theme, wantTheme)
				}
			})
		}
	})
}

func newAppearancePreferencesTestStore(t *testing.T) (*sql.DB, *database.Store) {
	t.Helper()
	dsn := fmt.Sprintf("file:admin_appearance_form_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	_, err = db.Exec(`CREATE TABLE admin_preferences (
		admin_id INTEGER PRIMARY KEY, theme TEXT NOT NULL, font_size TEXT NOT NULL,
		reduce_motion BOOLEAN NOT NULL, date_format TEXT NOT NULL, time_format TEXT NOT NULL,
		preferences TEXT NOT NULL DEFAULT '{}', updated_at TEXT NOT NULL DEFAULT ''
	)`)
	if err != nil {
		t.Fatalf("create admin preference table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO admin_preferences (admin_id, theme, font_size, reduce_motion, date_format, time_format, preferences) VALUES (7, 'dark', 'medium', 0, 'YYYY-MM-DD', '24h', '{}')`); err != nil {
		t.Fatalf("insert preferences: %v", err)
	}
	return db, database.NewStore(db)
}
