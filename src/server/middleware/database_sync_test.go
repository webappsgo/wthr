package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDatabaseSyncMaintenanceRejectsWrites(t *testing.T) {
	handler := DatabaseSyncMaintenance(func() bool { return true })(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/settings", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusServiceUnavailable)
	}
	if recorder.Header().Get("Retry-After") != "5" || recorder.Header().Get("X-Maintenance-Mode") != "true" || recorder.Header().Get("X-Maintenance-Reason") != "database_sync" {
		t.Fatalf("maintenance headers = %v", recorder.Header())
	}
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	assertCanonicalError(t, body, "MAINTENANCE")
	details, ok := body["details"].(map[string]any)
	if !ok || details["reason"] != "database_sync" {
		t.Fatalf("details = %v, want database_sync reason", body["details"])
	}
}

func TestDatabaseSyncMaintenanceAllowsReadsAndIdleWrites(t *testing.T) {
	syncing := true
	called := false
	handler := DatabaseSyncMaintenance(func() bool { return syncing })(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodOptions} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(method, "/", nil))
		if !called || recorder.Code != http.StatusNoContent {
			t.Errorf("%s during sync: called=%v status=%d", method, called, recorder.Code)
		}
		called = false
	}
	syncing = false
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/", nil))
	if !called || recorder.Code != http.StatusNoContent {
		t.Errorf("POST outside sync: called=%v status=%d", called, recorder.Code)
	}
}
