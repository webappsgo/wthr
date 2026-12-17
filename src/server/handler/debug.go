package handler

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"runtime"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/scheduler"
	"github.com/webappsgo/wthr/src/server/middleware"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"

	"github.com/go-chi/chi/v5"
)

// DebugHandlers provides debug endpoints when DEBUG mode is enabled
type DebugHandlers struct {
	db     *database.Store
	router chi.Router
	routes *serverroute.Registry
	cache  *service.CacheManager
	tasks  *scheduler.Scheduler
}

// NewDebugHandlers creates debug endpoint handlers
func NewDebugHandlers(db *database.Store, router chi.Router) *DebugHandlers {
	return &DebugHandlers{
		db:     db,
		router: router,
	}
}

func (h *DebugHandlers) SetRouteRegistry(registry *serverroute.Registry) {
	h.routes = registry
}

func (h *DebugHandlers) SetCacheManager(cache *service.CacheManager) {
	h.cache = cache
}

func (h *DebugHandlers) SetScheduler(tasks *scheduler.Scheduler) {
	h.tasks = tasks
}

// RegisterDebugRoutes registers all custom debug endpoints through the route registry.
func (h *DebugHandlers) RegisterDebugRoutes(registry *serverroute.Registry) {
	for _, route := range []serverroute.Route{
		serverroute.MustBind("debug.routes", h.ListRoutes),
		serverroute.MustBind("debug.components", h.ShowComponents),
		serverroute.MustBind("debug.error500", h.Error500),
		serverroute.MustBind("debug.config", h.ShowConfig),
		serverroute.MustBind("debug.memory", h.ShowMemory),
		serverroute.MustBind("debug.db", h.ShowDatabase),
		serverroute.MustBind("debug.cache", h.ShowCache),
		serverroute.MustBind("debug.scheduler", h.ShowScheduler),
		serverroute.MustBind("debug.goroutines", h.ShowGoroutines),
	} {
		if err := registry.Add(route); err != nil {
			panic(err)
		}
	}
}

func (h *DebugHandlers) ShowCache(w http.ResponseWriter, r *http.Request) {
	if h.cache == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]interface{}{"error": Translate(r, "errors.server.cache_manager_is_unavailable")})
		return
	}
	stats, err := h.cache.GetStats()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]interface{}{"error": Translate(r, "errors.server.cache_statistics_are_unavailable")})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"cache": stats})
}

func (h *DebugHandlers) ShowScheduler(w http.ResponseWriter, r *http.Request) {
	if h.tasks == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]interface{}{"error": Translate(r, "errors.server.scheduler_is_unavailable")})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"tasks": h.tasks.GetTaskStatus()})
}

func (h *DebugHandlers) ShowGoroutines(w http.ResponseWriter, r *http.Request) {
	const maxStackBytes = 1 << 20
	stack := make([]byte, maxStackBytes)
	n := runtime.Stack(stack, true)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"count":     runtime.NumGoroutine(),
		"stack":     string(stack[:n]),
		"truncated": n == len(stack),
	})
}

// ShowComponents renders the shared and project component gallery for visual review.
func (h *DebugHandlers) ShowComponents(w http.ResponseWriter, r *http.Request) {
	modes := []map[string]string{
		{"theme": "dark", "direction": "ltr"},
		{"theme": "dark", "direction": "rtl"},
		{"theme": "light", "direction": "ltr"},
		{"theme": "light", "direction": "rtl"},
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/debug_components.tmpl", PublicTemplateData(r, map[string]interface{}{
		"title":           Translate(r, "debug.components.title"),
		"page":            "debug-components",
		"component_modes": modes,
	}))
}

// Error500 renders the standard themed error page for browser verification.
func (h *DebugHandlers) Error500(w http.ResponseWriter, r *http.Request) {
	middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", PublicTemplateData(r, map[string]interface{}{
		"error": Translate(r, "error.unexpected"),
	}))
}

// ListRoutes shows all registered routes
func (h *DebugHandlers) ListRoutes(w http.ResponseWriter, r *http.Request) {
	routeList := make([]serverroute.DebugRouteItem, 0)
	if h.routes != nil {
		for _, route := range h.routes.Routes() {
			routeList = append(routeList, serverroute.DebugRouteItem{
				Method:  route.Method,
				Path:    route.Path,
				Kind:    route.Kind,
				Handler: fmt.Sprintf("%T", route.Handler),
			})
		}
	}

	writeJSON(w, http.StatusOK, serverroute.DebugRoutesResponse{
		Routes: routeList,
		Count:  len(routeList),
	})
}

// ShowConfig shows current configuration
func (h *DebugHandlers) ShowConfig(w http.ResponseWriter, r *http.Request) {
	settings, err := config.ReadAllSettings()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
			"error": Translate(r, "errors.server.failed_to_query_settings"),
		})
		return
	}
	categories := make(map[string][]map[string]interface{})
	for key, value := range settings {
		parts := strings.Split(key, ".")
		category := parts[0]
		typ := "string"
		switch value.(type) {
		case bool:
			typ = "boolean"
		case int, int64, float64:
			typ = "number"
		case map[string]interface{}, []interface{}:
			typ = "json"
		}
		if categories[category] == nil {
			categories[category] = make([]map[string]interface{}, 0)
		}
		categories[category] = append(categories[category], map[string]interface{}{
			"key":   key,
			"value": value,
			"type":  typ,
		})
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"settings":   settings,
		"categories": categories,
		"count":      len(settings),
	})
}

// ShowMemory shows memory usage statistics
func (h *DebugHandlers) ShowMemory(w http.ResponseWriter, r *http.Request) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"alloc_mb":       m.Alloc / 1024 / 1024,
		"total_alloc_mb": m.TotalAlloc / 1024 / 1024,
		"sys_mb":         m.Sys / 1024 / 1024,
		"num_gc":         m.NumGC,
		"goroutines":     runtime.NumGoroutine(),
		"heap_alloc_mb":  m.HeapAlloc / 1024 / 1024,
		"heap_sys_mb":    m.HeapSys / 1024 / 1024,
		"heap_idle_mb":   m.HeapIdle / 1024 / 1024,
		"heap_inuse_mb":  m.HeapInuse / 1024 / 1024,
		"stack_inuse_mb": m.StackInuse / 1024 / 1024,
	})
}

// ShowDatabase shows database statistics
func (h *DebugHandlers) ShowDatabase(w http.ResponseWriter, r *http.Request) {
	store := database.GetServerStore()
	stats := store.Stats()

	// Count tables
	var tableCount int
	// Get table names and row counts
	tables := make([]map[string]interface{}, 0)
	tableQuery := "SELECT name FROM sqlite_master WHERE type='table' ORDER BY name"
	dialect := store.Dialect()
	if dialect != "sqlite" {
		if dialect == "mysql" || dialect == "mariadb" {
			tableQuery = `SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE() AND (table_name LIKE 'srv!_%' ESCAPE '!' OR table_name LIKE 'usr!_%' ESCAPE '!') ORDER BY table_name`
		} else {
			tableQuery = `SELECT tablename FROM pg_tables WHERE schemaname = current_schema() AND (tablename LIKE 'srv!_%' ESCAPE '!' OR tablename LIKE 'usr!_%' ESCAPE '!') ORDER BY tablename`
		}
	}
	rows, err := database.QueryContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, tableQuery)
	if err == nil {
		defer func() {
			if err := rows.Close(); err != nil {
				log.Printf("WARNING: failed to close database table rows: %v", err)
			}
		}()
		for rows.Next() {
			var tableName string
			if err := rows.Scan(&tableName); err == nil {
				tableCount++
				var rowCount int
				query := fmt.Sprintf("SELECT COUNT(*) FROM \"%s\"", tableName)
				if dialect == "mysql" || dialect == "mariadb" {
					query = fmt.Sprintf("SELECT COUNT(*) FROM `%s`", tableName)
				}
				if err := database.QueryRowContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, query).Scan(&rowCount); err != nil {
					log.Printf("ERROR: ShowDatabase: failed to count rows in table %s: %v", tableName, err)
				}

				tables = append(tables, map[string]interface{}{
					"name": tableName,
					"rows": rowCount,
				})
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"connection_stats": map[string]interface{}{
			"max_open_connections": stats.MaxOpenConnections,
			"open_connections":     stats.OpenConnections,
			"in_use":               stats.InUse,
			"idle":                 stats.Idle,
			"wait_count":           stats.WaitCount,
			"wait_duration":        stats.WaitDuration.String(),
		},
		"tables": tables,
		"count":  tableCount,
	})
}
