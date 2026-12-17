package handler

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestLokiMetricsEndpointReturnsOnlyDeliveryStatus(t *testing.T) {
	h := NewMetricsHandler(config.MetricsConfig{Enabled: true, Auth: config.MetricsAuthConfig{AllowUnauthenticated: true}}, "")
	w := httptest.NewRecorder()
	h.ServeLokiStreams(w, httptest.NewRequest("GET", "/server/metrics/loki", nil))
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	want := []string{"enabled", "state", "queue_depth", "last_success_at", "last_failure_code"}
	if len(got) != len(want) {
		t.Fatalf("response keys=%v", got)
	}
	for _, key := range want {
		if _, ok := got[key]; !ok {
			t.Errorf("response missing %q", key)
		}
	}
	if got["enabled"] != false || got["state"] != "disabled" || got["queue_depth"] != float64(0) {
		t.Errorf("disabled status=%v", got)
	}
	for _, forbidden := range []string{"streams", "url", "tenant", "token", "logs"} {
		if _, ok := got[forbidden]; ok {
			t.Errorf("response exposed forbidden field %q", forbidden)
		}
	}
}
