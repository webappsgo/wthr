package handler

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/server/service"
)

// newTorTestHandler wires a TorAdminHandler against a fresh in-memory server
// DB and a temporary data directory for Tor keys and state.
func newTorTestHandler(t *testing.T) *TorAdminHandler {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	serverDB := newTestServerDB(t)
	// The settings and service models use the package-level database accessors,
	// so point those accessors at the in-memory database for these tests.
	setGlobalTestDualDB(t, serverDB, serverDB)
	dataDir := t.TempDir()
	torService := service.NewTorService(storeForDB(serverDB), dataDir)
	return NewTorAdminHandler(torService, dataDir)
}

func stopTorVanityGeneration(t *testing.T, handler *TorAdminHandler) {
	t.Helper()
	t.Cleanup(func() {
		if status := handler.vanityGenerator.GetStatus(); status != nil {
			if status.Running {
				_ = handler.vanityGenerator.Cancel()
			}
			handler.vanityGenerator.Wait()
		}
	})
}

func TestTorAdminHandler_GetStatus(t *testing.T) {
	h := newTorTestHandler(t)
	c, w := newTestContext(http.MethodGet, "/admin/tor/status")
	h.GetStatus(w, c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	data, ok := resp["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing data object: %+v", resp)
	}
	if _, ok := data["status"]; !ok {
		t.Fatalf("missing status key: %+v", data)
	}
	if _, ok := data["config"]; !ok {
		t.Fatalf("missing config key: %+v", data)
	}
}

func TestTorAdminHandler_GetHealth(t *testing.T) {
	h := newTorTestHandler(t)
	c, w := newTestContext(http.MethodGet, "/admin/tor/health")
	h.GetHealth(w, c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := resp["health"]; !ok {
		t.Fatalf("missing health key: %+v", resp)
	}
}

func TestTorAdminHandler_UpdateSettings(t *testing.T) {
	t.Run("invalid body returns 400", func(t *testing.T) {
		h := newTorTestHandler(t)
		c, w := newTestContextJSON(t, http.MethodPatch, "/admin/tor", "{bad")
		h.UpdateSettings(w, c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("empty settings patch returns 400", func(t *testing.T) {
		h := newTorTestHandler(t)
		c, w := newTestContextJSON(t, http.MethodPatch, "/admin/tor", map[string]interface{}{})
		h.UpdateSettings(w, c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("forbidden enabled field is rejected", func(t *testing.T) {
		h := newTorTestHandler(t)
		c, w := newTestContextJSON(t, http.MethodPatch, "/admin/tor", map[string]interface{}{"enabled": true})
		h.UpdateSettings(w, c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("enabled false is still rejected", func(t *testing.T) {
		h := newTorTestHandler(t)
		c, w := newTestContextJSON(t, http.MethodPatch, "/admin/tor", map[string]interface{}{"enabled": false})
		h.UpdateSettings(w, c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestTorAdminHandler_Regenerate(t *testing.T) {
	h := newTorTestHandler(t)
	c, w := newTestContext(http.MethodPost, "/admin/tor/regenerate")
	h.Regenerate(w, c)
	// Stop() succeeds (never started), then Start() fails (no tor binary).
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
	}
}

func TestTorAdminHandler_GenerateVanity(t *testing.T) {
	t.Run("missing prefix returns 400", func(t *testing.T) {
		h := newTorTestHandler(t)
		c, w := newTestContextJSON(t, http.MethodPost, "/admin/tor/vanity/generate", map[string]interface{}{})
		h.GenerateVanity(w, c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("invalid prefix chars returns 400", func(t *testing.T) {
		h := newTorTestHandler(t)
		c, w := newTestContextJSON(t, http.MethodPost, "/admin/tor/vanity/generate", map[string]interface{}{"prefix": "AB!"})
		h.GenerateVanity(w, c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("valid prefix starts generation", func(t *testing.T) {
		h := newTorTestHandler(t)
		stopTorVanityGeneration(t, h)
		c, w := newTestContextJSON(t, http.MethodPost, "/admin/tor/vanity/generate", map[string]interface{}{"prefix": "zzzzzz"})
		h.GenerateVanity(w, c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestTorAdminHandler_GetVanityStatus(t *testing.T) {
	t.Run("not started returns running=false", func(t *testing.T) {
		h := newTorTestHandler(t)
		c, w := newTestContext(http.MethodGet, "/admin/tor/vanity/status")
		h.GetVanityStatus(w, c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var resp map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp["running"] != false {
			t.Fatalf("unexpected resp: %+v", resp)
		}
	})

	t.Run("started returns full status fields", func(t *testing.T) {
		h := newTorTestHandler(t)
		stopTorVanityGeneration(t, h)
		if err := h.vanityGenerator.StartVanityGeneration("zzzzzz"); err != nil {
			t.Fatalf("start: %v", err)
		}

		c, w := newTestContext(http.MethodGet, "/admin/tor/vanity/status")
		h.GetVanityStatus(w, c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var resp map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if _, ok := resp["prefix"]; !ok {
			t.Fatalf("missing prefix field: %+v", resp)
		}
	})
}

func TestTorAdminHandler_CancelVanity(t *testing.T) {
	t.Run("nothing running returns 400", func(t *testing.T) {
		h := newTorTestHandler(t)
		c, w := newTestContext(http.MethodPost, "/admin/tor/vanity/cancel")
		h.CancelVanity(w, c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("running generation cancels successfully", func(t *testing.T) {
		h := newTorTestHandler(t)
		stopTorVanityGeneration(t, h)
		if err := h.vanityGenerator.StartVanityGeneration("zzzzzz"); err != nil {
			t.Fatalf("start: %v", err)
		}
		c, w := newTestContext(http.MethodPost, "/admin/tor/vanity/cancel")
		h.CancelVanity(w, c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestTorAdminHandler_ApplyVanity(t *testing.T) {
	h := newTorTestHandler(t)
	c, w := newTestContext(http.MethodPost, "/admin/tor/vanity/apply")
	h.ApplyVanity(w, c)
	// No keys have ever been generated, so GetKeys() fails -> NO_KEYS.
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp["ok"] != false || resp["error"] != "NO_KEYS" {
		t.Fatalf("unexpected error payload: %+v", resp)
	}
}

func TestTorAdminHandler_ImportKeys(t *testing.T) {
	h := newTorTestHandler(t)
	c, w := newTestContext(http.MethodPost, "/admin/tor/keys/import")
	h.ImportKeys(w, c)
	// No multipart file attached.
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp["ok"] != false || resp["error"] != "NO_FILE" {
		t.Fatalf("unexpected error payload: %+v", resp)
	}
}

func TestTorAdminHandler_ExportKeys(t *testing.T) {
	h := newTorTestHandler(t)
	c, w := newTestContext(http.MethodGet, "/admin/tor/keys/export")
	h.ExportKeys(w, c)
	// No key files on disk yet.
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp["ok"] != false || resp["error"] != "EXPORT_FAILED" {
		t.Fatalf("unexpected error payload: %+v", resp)
	}
}

// TestTorAdminHandler_NonHandlerMethods covers the plain (non-gin) wrapper
// methods used by non-HTTP callers (e.g. WebSocket admin push).
func TestTorAdminHandler_NonHandlerMethods(t *testing.T) {
	h := newTorTestHandler(t)

	if status := h.GetServiceStatus(); status == nil {
		t.Fatal("GetServiceStatus returned nil")
	}
	if health := h.GetServiceHealth(); health == nil {
		t.Fatal("GetServiceHealth returned nil")
	}
	if _, err := h.RegenerateService(8080); err == nil {
		t.Fatal("RegenerateService: expected error (no tor binary)")
	}
	if status := h.GetVanityGenerationStatus(); status != nil {
		t.Fatalf("expected nil status before Start, got %+v", status)
	}
	if err := h.StartVanityGeneration("aaaaaa"); err != nil {
		t.Fatalf("StartVanityGeneration: unexpected error: %v", err)
	}
	if err := h.CancelVanityGeneration(); err != nil {
		t.Fatalf("CancelVanityGeneration: unexpected error: %v", err)
	}
	h.vanityGenerator.Wait()
	if _, err := h.ApplyVanityKeys(8080); err == nil {
		t.Fatal("ApplyVanityKeys: expected error (no keys)")
	}
	if _, _, err := h.ExportTorKeys(); err == nil {
		t.Fatal("ExportTorKeys: expected error (no keys on disk)")
	}
	if _, err := h.ImportTorKeys([]byte("pub"), make([]byte, 32), 8080); err == nil {
		t.Fatal("ImportTorKeys: expected error (invalid key material propagates to RegenerateAddress failure)")
	}
}
