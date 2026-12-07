package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/middleware"
)

func TestNewDebugHandlers(t *testing.T) {
	db := newTestServerDB(t)
	router := chi.NewRouter()

	h := NewDebugHandlers(storeForDB(db), router)
	if h == nil {
		t.Fatal("NewDebugHandlers returned nil")
	}
	if h.db.DB() != db {
		t.Error("db not set correctly")
	}
	if h.router != router {
		t.Error("router not set correctly (expected chi.Router)")
	}
}

func TestDebugHandlers_ListRoutes(t *testing.T) {
	db := newTestServerDB(t)
	router := chi.NewRouter()
	router.Get("/example", func(w http.ResponseWriter, r *http.Request) {})

	h := NewDebugHandlers(storeForDB(db), router)

	r := httptest.NewRequest(http.MethodGet, "/debug/routes", nil)
	w := httptest.NewRecorder()

	h.ListRoutes(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "routes") {
		t.Error("expected response to contain 'routes'")
	}
}

func TestDebugHandlers_ShowComponents(t *testing.T) {
	previousRenderer := middleware.RenderHTML
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	var gotTemplate string
	var gotModes []map[string]string
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		gotTemplate = name
		gotModes, _ = data["component_modes"].([]map[string]string)
		w.WriteHeader(status)
	}

	db := newTestServerDB(t)
	h := NewDebugHandlers(storeForDB(db), chi.NewRouter())
	r := httptest.NewRequest(http.MethodGet, "/debug/components", nil)
	w := httptest.NewRecorder()
	h.ShowComponents(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("ShowComponents status = %d, want %d", w.Code, http.StatusOK)
	}
	if gotTemplate != "page/debug_components.tmpl" {
		t.Fatalf("rendered template = %q, want page/debug_components.tmpl", gotTemplate)
	}
	if len(gotModes) != 4 {
		t.Fatalf("gallery modes = %d, want all theme and direction combinations", len(gotModes))
	}
}

func TestDebugHandlers_ShowMemory(t *testing.T) {
	db := newTestServerDB(t)
	router := chi.NewRouter()
	h := NewDebugHandlers(storeForDB(db), router)

	r := httptest.NewRequest(http.MethodGet, "/debug/memory", nil)
	w := httptest.NewRecorder()

	h.ShowMemory(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "alloc_mb") {
		t.Error("expected response to contain 'alloc_mb'")
	}
}

func TestDebugHandlers_TriggerGC(t *testing.T) {
	db := newTestServerDB(t)
	router := chi.NewRouter()
	h := NewDebugHandlers(storeForDB(db), router)

	r := httptest.NewRequest(http.MethodPost, "/debug/gc", nil)
	w := httptest.NewRecorder()

	h.TriggerGC(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Garbage collection triggered") {
		t.Error("expected response to contain 'Garbage collection triggered'")
	}
}

func TestDebugHandlers_ReloadConfig(t *testing.T) {
	db := newTestServerDB(t)
	router := chi.NewRouter()
	h := NewDebugHandlers(storeForDB(db), router)

	r := httptest.NewRequest(http.MethodPost, "/debug/reload", nil)
	w := httptest.NewRecorder()

	h.ReloadConfig(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Configuration reload triggered") {
		t.Error("expected response to contain 'Configuration reload triggered'")
	}
}
