package handler

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestUserConsentHandlerUpdateIsAppendOnlyAndOwnerScoped(t *testing.T) {
	db := newTestUsersDB(t)
	seedUserAccountRow(t, db, 41, "one@example.test", "one")
	seedUserAccountRow(t, db, 42, "two@example.test", "two")
	handler := NewUserConsentHandler(storeForDB(db))
	request, response := newUSTestRequest(t, http.MethodPatch, "/api/v1/users/consents", `{"consents":{"preferences":true,"analytics":false}}`)
	request = withUSCurrentUser(request, 41)
	handler.UpdateConsentHistory(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("update status = %d; body=%s", response.Code, response.Body.String())
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM user_consents WHERE user_id = 41`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Fatalf("appended rows = %d, want essential and two optional categories", count)
	}
	request, response = newUSTestRequest(t, http.MethodGet, "/api/v1/users/consents", "")
	request = withUSCurrentUser(request, 42)
	handler.GetConsentHistory(response, request)
	var payload struct {
		Data struct {
			History []json.RawMessage `json:"history"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Data.History) != 0 {
		t.Fatalf("another user's consent history exposed: %s", response.Body.String())
	}
}

func TestUserConsentHandlerRejectsInvalidUpdates(t *testing.T) {
	db := newTestUsersDB(t)
	seedUserAccountRow(t, db, 41, "one@example.test", "one")
	handler := NewUserConsentHandler(storeForDB(db))
	for _, body := range []string{
		`{"consents":{"essential":false}}`,
		`{"consents":{"marketing":true}}`,
		`{"consents":{"analytics":"yes"}}`,
		`{"consents":{"preferences":true},"user_id":41}`,
	} {
		request, response := newUSTestRequest(t, http.MethodPatch, "/api/v1/users/consents", body)
		request = withUSCurrentUser(request, 41)
		handler.UpdateConsentHistory(response, request)
		if response.Code != http.StatusBadRequest {
			t.Errorf("body %s status = %d, want 400", body, response.Code)
		}
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM user_consents`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("invalid requests appended %d rows", count)
	}
}

func TestUserConsentHandlerImportsEncodedCookieSnapshot(t *testing.T) {
	db := newTestUsersDB(t)
	seedUserAccountRow(t, db, 41, "one@example.test", "one")
	handler := NewUserConsentHandler(storeForDB(db))
	request, response := newUSTestRequest(t, http.MethodPost, "/api/v1/users/consents/import", `{"cookie_consent":"%7B%22essential%22%3Atrue%2C%22preferences%22%3Afalse%2C%22analytics%22%3Atrue%2C%22timestamp%22%3A1735689600%7D"}`)
	request = withUSCurrentUser(request, 41)
	handler.ImportCookieConsent(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("import status = %d; body=%s", response.Code, response.Body.String())
	}
	var imported int
	if err := db.QueryRow(`SELECT COUNT(*) FROM user_consents WHERE user_id = 41 AND source = 'user_import'`).Scan(&imported); err != nil {
		t.Fatal(err)
	}
	if imported != 3 {
		t.Fatalf("imported rows = %d, want 3", imported)
	}
}
