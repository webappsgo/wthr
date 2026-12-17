package handler

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestUserSettingsResourceAPIs(t *testing.T) {
	t.Run("privacy get and partial patch", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 31, "privacy-api@example.com", "privacy-api")
		r, w := newUSTestRequest(t, http.MethodGet, "/api/v1/users/settings/privacy", nil)
		h.GetPrivacySettingsAPI(w, withUSCurrentUser(r, 31))
		if w.Code != http.StatusOK {
			t.Fatalf("GET status = %d, want 200: %s", w.Code, w.Body.String())
		}
		var envelope struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		got := envelope.Data
		if len(got) != 3 || got["visibility"] != "public" || got["show_email"] != false || got["use_tor_network"] != nil {
			t.Fatalf("GET privacy = %#v, want public visibility, show_email=false, and inherited Tor preference", got)
		}

		r, w = newUSTestRequest(t, http.MethodPatch, "/api/v1/users/settings/privacy", `{"visibility":"private","show_email":true,"use_tor_network":true}`)
		h.PatchPrivacySettingsAPI(w, withUSCurrentUser(r, 31))
		if w.Code != http.StatusOK {
			t.Fatalf("PATCH status = %d, want 200: %s", w.Code, w.Body.String())
		}
		var visibility string
		var showEmail bool
		var useTorNetwork bool
		if err := db.QueryRow("SELECT visibility FROM users WHERE id = ?", 31).Scan(&visibility); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT show_email FROM user_preferences WHERE user_id = ?", 31).Scan(&showEmail); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT use_tor_network FROM user_preferences WHERE user_id = ?", 31).Scan(&useTorNetwork); err != nil {
			t.Fatal(err)
		}
		if visibility != "private" || !showEmail || !useTorNetwork {
			t.Fatalf("saved privacy = %q/%t/%t, want private/true/true", visibility, showEmail, useTorNetwork)
		}
	})

	t.Run("privacy rejects unknown and invalid values", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 32, "privacy-invalid@example.com", "privacy-invalid")
		r, w := newUSTestRequest(t, http.MethodPatch, "/api/v1/users/settings/privacy", `{"extra":true}`)
		h.PatchPrivacySettingsAPI(w, withUSCurrentUser(r, 32))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("unknown field status = %d, want 400", w.Code)
		}
		r, w = newUSTestRequest(t, http.MethodPatch, "/api/v1/users/settings/privacy", `{"visibility":"hidden"}`)
		h.PatchPrivacySettingsAPI(w, withUSCurrentUser(r, 32))
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid visibility status = %d, want 422", w.Code)
		}
	})

	t.Run("appearance get and partial patch", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 33, "appearance-api@example.com", "appearance-api")
		r, w := newUSTestRequest(t, http.MethodGet, "/api/v1/users/settings/appearance", nil)
		h.GetAppearanceSettingsAPI(w, withUSCurrentUser(r, 33))
		if w.Code != http.StatusOK {
			t.Fatalf("GET status = %d, want 200: %s", w.Code, w.Body.String())
		}
		var envelope struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		get := envelope.Data
		if _, exists := get["account"]; exists || get["theme"] != "dark" {
			t.Fatalf("GET appearance is not a flat resource: %#v", get)
		}

		r, w = newUSTestRequest(t, http.MethodPatch, "/api/v1/users/settings/appearance", `{"theme":"light","reduce_motion":true}`)
		h.PatchAppearanceSettingsAPI(w, withUSCurrentUser(r, 33))
		if w.Code != http.StatusOK {
			t.Fatalf("PATCH status = %d, want 200: %s", w.Code, w.Body.String())
		}
		var theme, fontSize string
		var reduceMotion bool
		if err := db.QueryRow("SELECT theme, font_size, reduce_motion FROM user_preferences WHERE user_id = ?", 33).Scan(&theme, &fontSize, &reduceMotion); err != nil {
			t.Fatal(err)
		}
		if theme != "light" || fontSize != "medium" || !reduceMotion {
			t.Fatalf("saved appearance = %q/%q/%t, want light/medium/true", theme, fontSize, reduceMotion)
		}
	})

	t.Run("appearance rejects unknown and invalid values", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 34, "appearance-invalid@example.com", "appearance-invalid")
		r, w := newUSTestRequest(t, http.MethodPatch, "/api/v1/users/settings/appearance", `{"extra":true}`)
		h.PatchAppearanceSettingsAPI(w, withUSCurrentUser(r, 34))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("unknown field status = %d, want 400", w.Code)
		}
		r, w = newUSTestRequest(t, http.MethodPatch, "/api/v1/users/settings/appearance", `{"theme":"rainbow"}`)
		h.PatchAppearanceSettingsAPI(w, withUSCurrentUser(r, 34))
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid theme status = %d, want 422", w.Code)
		}
	})
}
