package handler

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/webappsgo/wthr/src/server/middleware"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

// adminUsernameKey is the reqctx key holding the resolved admin username.
const adminUsernameKey = "admin_username"

// Lang returns the active request language, defaulting to English when the
// i18n middleware has not resolved one (AI.md requirements fallback chain). This
// is a general-purpose helper for every handler in this package (admin and
// non-admin alike) — the "lang" reqctx key is populated by the shared i18n
// middleware in main.go for all requests, not just admin routes.
func Lang(r *http.Request) string {
	if value, ok := reqctx.GetValue(r.Context(), "lang"); ok {
		if lang, ok := value.(string); ok && lang != "" {
			return lang
		}
	}
	return "en"
}

// Translate resolves a translation key for the active request language. A
// missing global i18n instance falls back to the key itself so a response
// never fails to render because translations are unavailable (AI.md requirements:
// unsupported/missing language must never error or crash).
func Translate(r *http.Request, key string) string {
	if instance := i18n.GetGlobalI18n(); instance != nil {
		return instance.T(Lang(r), key)
	}
	return key
}

// TranslateFormat resolves a translation key and substitutes named {token}
// placeholders with the supplied values, per AI.md requirements (interpolation is
// literal string replacement - a translation is never used as a fmt format
// string). It falls back to the raw key when no global i18n instance exists so
// a response never fails to render.
func TranslateFormat(r *http.Request, key string, args map[string]string) string {
	if instance := i18n.GetGlobalI18n(); instance != nil {
		return instance.TranslateFormat(Lang(r), key, args)
	}
	return key
}

// AdminLang is a naming-compatible alias for Lang, kept for admin-panel call
// sites that predate the general-purpose rename.
func AdminLang(r *http.Request) string {
	return Lang(r)
}

// AdminTranslate is a naming-compatible alias for Translate, kept for
// admin-panel call sites that predate the general-purpose rename.
func AdminTranslate(r *http.Request, key string) string {
	return Translate(r, key)
}

// AdminUsername returns the username of the currently authenticated Server
// Admin. The API group carries the full admin record on the context; the HTML
// session group only carries the admin id, so that case is resolved from the
// server database on every call (net/http's immutable *http.Request context
// cannot be memoized the way gin.Context.Set could).
func AdminUsername(r *http.Request) string {
	if value, ok := reqctx.GetValue(r.Context(), adminUsernameKey); ok {
		if username, ok := value.(string); ok && username != "" {
			return username
		}
	}

	if value, ok := reqctx.GetValue(r.Context(), "admin"); ok {
		if admin, ok := value.(*model.Admin); ok && admin != nil && admin.Username != "" {
			return admin.Username
		}
	}

	adminID, ok := reqctx.GetValue(r.Context(), "admin_id")
	if !ok {
		return ""
	}
	var id int64
	switch typed := adminID.(type) {
	case int:
		id = int64(typed)
	case int64:
		id = typed
	default:
		return ""
	}

	db := database.GetUsersStore()
	if db == nil {
		return ""
	}
	var username string
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		"SELECT username FROM admins WHERE id = ?", id).Scan(&username)
	if err != nil || username == "" {
		return ""
	}
	return username
}

// AdminID returns the authenticated Server Admin id from the request context.
func AdminID(r *http.Request) int64 {
	value, ok := reqctx.GetValue(r.Context(), "admin_id")
	if !ok {
		return 0
	}
	switch id := value.(type) {
	case int:
		return int64(id)
	case int64:
		return id
	}
	if admin, ok := reqctx.GetValue(r.Context(), "admin"); ok {
		if typed, ok := admin.(*model.Admin); ok && typed != nil {
			return typed.ID
		}
	}
	return 0
}

// AdminTemplateData enriches the shared template data with the admin's own
// account paths. AI.md requirements puts the admin's profile, preferences and
// notifications under /{admin_path}/{admin_username}/, so admin chrome needs
// the resolved username to build those links.
func AdminTemplateData(r *http.Request, data map[string]interface{}) map[string]interface{} {
	enriched := util.TemplateData(r, data)
	applyRequestTemplateFormatters(r, enriched)
	enriched["AdminSignedIn"] = AdminID(r) > 0
	if dual := database.GetGlobalDualDB(); dual != nil && dual.Mirror != nil && dual.Mirror.Status(context.Background()).State == "degraded" {
		enriched["database_degraded_message"] = Translate(r, "admin.database.degraded_banner")
	}
	username := AdminUsername(r)
	enriched[adminUsernameKey] = username

	selfPath := ""
	if username != "" {
		if adminPath, ok := enriched["admin_path"].(string); ok && adminPath != "" {
			selfPath = adminPath + "/" + username
		}
	}
	enriched["admin_self_path"] = selfPath
	adminPath, _ := enriched["admin_path"].(string)
	if adminPath == "" {
		adminPath = "/server/administration"
	}
	setAdminBreadcrumbData(r, enriched, adminPath, username)

	selfAPIPath := ""
	if username != "" {
		if adminAPIPath, ok := enriched["admin_api_path"].(string); ok && adminAPIPath != "" {
			selfAPIPath = adminAPIPath + "/" + username
		}
	}
	enriched["admin_self_api_path"] = selfAPIPath

	onlineNames, onlineErr := loadOnlineAdminUsernames()
	enriched["admin_online_names"] = onlineNames
	enriched["admin_online_count"] = len(onlineNames)
	enriched["admin_online_available"] = onlineErr == nil

	adminID := AdminID(r)
	if adminID > 0 {
		notifications := &model.AdminNotificationModel{Store: database.GetUsersStore()}
		unreadCount, countErr := notifications.GetUnreadCount(int(adminID))
		latest, listErr := notifications.GetByAdminID(int(adminID), 5, 0)
		if countErr == nil && listErr == nil {
			preview := make([]map[string]interface{}, 0, len(latest))
			for _, notification := range latest {
				if notification == nil || notification.Dismissed {
					continue
				}
				row := map[string]interface{}{
					"id":         notification.ID,
					"title":      notification.Title,
					"message":    notification.Message,
					"type":       notification.Type,
					"read":       notification.Read,
					"created_at": notification.CreatedAt,
				}
				if notification.Action != nil {
					actionURL := notification.Action.URL
					if strings.HasPrefix(actionURL, "/") && !strings.HasPrefix(actionURL, "//") {
						row["action_url"] = actionURL
						row["action_label"] = notification.Action.Label
					}
				}
				preview = append(preview, row)
			}
			enriched["admin_unread_notification_count"] = unreadCount
			enriched["admin_notifications"] = preview
			enriched["admin_notifications_available"] = true
		} else {
			enriched["admin_unread_notification_count"] = 0
			enriched["admin_notifications"] = []map[string]interface{}{}
			enriched["admin_notifications_available"] = false
		}
	} else {
		enriched["admin_unread_notification_count"] = 0
		enriched["admin_notifications"] = []map[string]interface{}{}
		enriched["admin_notifications_available"] = false
	}

	enriched["admin_nav_open"] = AdminNavOpenSections(r)

	return enriched
}

func setAdminBreadcrumbData(r *http.Request, data map[string]interface{}, adminPath, username string) {
	path := strings.TrimSuffix(r.URL.Path, "/")
	if path == adminPath {
		return
	}
	remainder := strings.TrimPrefix(path, adminPath+"/")
	if remainder == path || remainder == "" {
		return
	}
	parts := strings.Split(remainder, "/")
	if username != "" && parts[0] == username {
		data["admin_breadcrumb_section"] = username
		data["admin_breadcrumb_page"] = currentAdminBreadcrumbPage(data)
		data["admin_breadcrumb_visible"] = len(parts) > 1
		return
	}
	section := parts[0]
	if !util.IsAdminSectionName(section) {
		return
	}
	data["admin_breadcrumb_section"] = Translate(r, adminBreadcrumbSectionKey(section))
	data["admin_breadcrumb_page"] = currentAdminBreadcrumbPage(data)
	data["admin_breadcrumb_visible"] = true
	sectionPath := adminPath + "/" + section
	for _, page := range serverroute.PageCatalog() {
		if page.Route.Method == http.MethodGet && page.Route.Path == "/server/{admin_path}/"+section {
			data["admin_breadcrumb_section_url"] = sectionPath
			break
		}
	}
}

func adminBreadcrumbSectionKey(section string) string {
	switch section {
	case "security", "compliance", "privacy", "breaches":
		return "admin.nav.security"
	case "network":
		return "admin.nav.network"
	case "users", "admins", "moderation", "roles", "orgs":
		return "admin.nav.users"
	case "nodes", "cluster", "agents":
		return "admin.nav.cluster"
	case "pages":
		return "admin.nav.help"
	default:
		return "admin.nav.server"
	}
}

func currentAdminBreadcrumbPage(data map[string]interface{}) string {
	if title, ok := data["title"].(string); ok && title != "" {
		return title
	}
	if title, ok := data["Title"].(string); ok {
		return title
	}
	return ""
}

type adminOnlineIdentity struct {
	id       int64
	username string
}

func loadOnlineAdminUsernames() ([]string, error) {
	usersStore := database.GetUsersStore()
	sessionsStore := database.GetServerStore()
	if usersStore == nil || sessionsStore == nil {
		return nil, errors.New("admin session stores are unavailable")
	}

	rows, err := database.QueryContext(context.Background(), usersStore, database.TimeoutSimpleSelect,
		"SELECT id, username FROM admins WHERE is_active = 1 ORDER BY id ASC")
	if err != nil {
		return nil, err
	}
	admins := make([]adminOnlineIdentity, 0)
	for rows.Next() {
		var admin adminOnlineIdentity
		if err := rows.Scan(&admin.id, &admin.username); err != nil {
			_ = rows.Close()
			return nil, err
		}
		admins = append(admins, admin)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	activeSessions := make(map[int64]struct{}, len(admins))
	sessionModel := &model.AdminSessionModel{Store: sessionsStore}
	for _, admin := range admins {
		sessions, err := sessionModel.GetActiveSessions(admin.id)
		if err != nil {
			return nil, err
		}
		if len(sessions) > 0 {
			activeSessions[admin.id] = struct{}{}
		}
	}
	return projectOnlineAdminUsernames(admins, activeSessions), nil
}

func projectOnlineAdminUsernames(admins []adminOnlineIdentity, activeSessions map[int64]struct{}) []string {
	names := make([]string, 0, len(activeSessions))
	for _, admin := range admins {
		if _, online := activeSessions[admin.id]; online && admin.username != "" {
			names = append(names, admin.username)
		}
	}
	sort.Strings(names)
	return names
}

// RequireAdminSelf rejects HTML requests whose {admin_username} segment does
// not belong to the authenticated admin. AI.md requirements scopes that subtree to
// the admin's OWN account, and a mismatch must not disclose whether another
// admin exists, so it answers 404 rather than 403.
func RequireAdminSelf() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if adminSelfMatches(r) {
				next.ServeHTTP(w, r)
				return
			}
			middleware.RenderHTML(w, r, http.StatusNotFound, "page/error.tmpl", PublicTemplateData(r, map[string]interface{}{
				"title": AdminTranslate(r, "error.not_found"),
				"error": AdminTranslate(r, "error.not_found"),
			}))
		})
	}
}

// RequireAdminSelfAPI is the JSON counterpart of RequireAdminSelf, returning
// the canonical error shape from AI.md requirements.
func RequireAdminSelfAPI() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if adminSelfMatches(r) {
				next.ServeHTTP(w, r)
				return
			}
			NotFound(w, r, AdminTranslate(r, "error.not_found"))
		})
	}
}

// adminSelfMatches reports whether the {admin_username} path segment matches
// the authenticated admin.
func adminSelfMatches(r *http.Request) bool {
	requested := chi.URLParam(r, "admin_username")
	if requested == "" {
		return false
	}
	current := AdminUsername(r)
	return current != "" && requested == current
}
