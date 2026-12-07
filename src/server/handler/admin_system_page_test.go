package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestExportAdminSystemInfoProvidesSafeRuntimeDocument(t *testing.T) {
	w := httptest.NewRecorder()
	ExportAdminSystemInfo(w, httptest.NewRequest(http.MethodGet, "/system-info", nil))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Content-Disposition") == "" {
		t.Fatalf("export response headers/status = %d %v", w.Code, w.Header())
	}
	var data map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatalf("decode export: %v", err)
	}
	for _, key := range []string{"version", "go_version", "hostname", "uptime", "memory_alloc"} {
		if _, ok := data[key]; !ok {
			t.Errorf("system info missing %q", key)
		}
	}
}
