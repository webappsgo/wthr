package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestTorAdminHandler_ValidateConfigDoesNotSave(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	handler := newTorTestHandler(t)
	request, response := newTestContext(http.MethodPost, "/api/v1/server/admin/network/tor/validate")
	request.Body = io.NopCloser(strings.NewReader(`{"max_circuits":129}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	handler.ValidateConfig(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var result struct {
		Data struct {
			Valid  bool `json:"valid"`
			Errors []struct {
				Field string `json:"field"`
			} `json:"errors"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if result.Data.Valid || len(result.Data.Errors) != 1 || result.Data.Errors[0].Field != "max_circuits" {
		t.Fatalf("unexpected validation response: %+v", result.Data)
	}
	if cfg.Server.Tor.MaxCircuits != config.DefaultTorConfig().MaxCircuits {
		t.Fatal("validation changed the active Tor configuration")
	}
}
