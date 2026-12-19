package middleware

import (
	"context"
	"database/sql"
	"errors"
	"html/template"
	"net/http"
	"strings"

	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/util"
)

// htmlTemplates is the page-template set used by SetupTokenRequired to
// render the setup-token entry form and the shared error page. gin.Engine
// carried its own template registry (SetHTMLTemplate); net/http has no
// built-in equivalent, so Phase 6 (main.go/router bootstrap) is expected to
// call SetHTMLTemplates once at startup with the loaded page/*.tmpl and
// admin/*.tmpl set, mirroring what router.SetHTMLTemplate(...) did.
var htmlTemplates *template.Template
var htmlTemplateRenderer func(http.ResponseWriter, *http.Request, int, string, map[string]interface{})

// SetHTMLTemplates registers the page-template set this middleware renders
// from. Must be called during server bootstrap before SetupTokenRequired
// serves any request that reaches its HTML-rendering branches.
func SetHTMLTemplates(t *template.Template) {
	htmlTemplates = t
}

// SetHTMLTemplateRenderer registers the request-aware page renderer used by
// setup middleware when each route must be parsed with its own page template.
func SetHTMLTemplateRenderer(renderer func(http.ResponseWriter, *http.Request, int, string, map[string]interface{})) {
	htmlTemplateRenderer = renderer
}

// renderHTML renders the named template from htmlTemplates, mirroring
// gin.Context.HTML(status, name, data). If no template set has been
// registered (e.g. a test that never called SetHTMLTemplates), it falls
// back to writing the status code with no body rather than panicking.
func renderHTML(w http.ResponseWriter, r *http.Request, status int, name string, data interface{}) {
	if htmlTemplateRenderer != nil {
		values, ok := data.(map[string]interface{})
		if !ok {
			values = map[string]interface{}{}
		}
		htmlTemplateRenderer(w, r, status, name, values)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if htmlTemplates == nil {
		return
	}
	_ = htmlTemplates.ExecuteTemplate(w, name, data)
}

// requestLang returns the language the shared i18n middleware resolved for
// this request, defaulting to English when it did not run (AI.md requirements).
func requestLang(r *http.Request) string {
	value, ok := reqctx.GetValue(r.Context(), "lang")
	if !ok {
		return "en"
	}
	lang, ok := value.(string)
	if !ok || lang == "" {
		return "en"
	}
	return lang
}

// setupTranslate resolves a translation key for the active request language.
// The shared i18n middleware stores the resolved language on the request
// context for every route, so the setup pages get the same fallback chain as
// the rest of the app (AI.md requirements). A missing global instance falls back
// to the key itself rather than failing the response.
func setupTranslate(r *http.Request, key string) string {
	instance := i18n.GetGlobalI18n()
	if instance == nil {
		return key
	}
	return instance.T(requestLang(r), key)
}

// SetupPending derives setup mode from the setup-token file and active primary
// administrator state. Setup has no independent completion flag.
func SetupPending() (bool, error) {
	activePrimary, err := activePrimaryAdminExists()
	if err != nil {
		return false, err
	}
	if activePrimary {
		scope, scopeErr := util.SetupTokenRecoveryScope(paths.GetConfigDir())
		return scopeErr == nil && scope != "", nil
	}
	return util.SetupTokenExists(paths.GetConfigDir()), nil
}

func activePrimaryAdminExists() (bool, error) {
	var count int
	if err := database.QueryRowContext(context.Background(), database.GetUsersStore(), database.TimeoutSimpleSelect,
		`SELECT COUNT(*) FROM admins WHERE is_super_admin = 1 AND is_active = 1`).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func PrimaryAdminRecoveryPending(usersStore *database.Store, adminID int64) (bool, error) {
	if usersStore == nil || adminID <= 0 || !util.SetupTokenExists(paths.GetConfigDir()) {
		return false, nil
	}
	var isPrimary, active bool
	if err := database.QueryRowContext(context.Background(), usersStore, database.TimeoutSimpleSelect,
		`SELECT is_super_admin, is_active FROM admins WHERE id = ?`, adminID).Scan(&isPrimary, &active); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if !isPrimary || !active {
		return false, nil
	}
	scope, err := util.SetupTokenRecoveryScope(paths.GetConfigDir())
	return scope != "", err
}

// SetupTokenRequired shows setup token entry form at /server/administration when no admin exists
// AI.md: User navigates to /server/administration → User enters setup token → Redirect to /server/{admin_path}/setup
// AI.md: Admin panel (/server/administration) - YES (requires setup token) - accessible before setup
func SetupTokenRequired(cfg *config.AppConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if IsMaintenanceDashboardRequest(r) {
				next.ServeHTTP(w, r)
				return
			}
			reqPath := r.URL.Path
			adminPath := "/server/" + cfg.GetAdminPath()

			// Only apply to admin routes
			if !strings.HasPrefix(reqPath, adminPath) {
				next.ServeHTTP(w, r)
				return
			}

			// Skip check for setup routes (setup wizard handles its own auth)
			setupPath := adminPath + "/setup"
			if strings.HasPrefix(reqPath, setupPath) {
				next.ServeHTTP(w, r)
				return
			}

			activePrimary, err := activePrimaryAdminExists()
			if err != nil {
				writeAPIError(w, http.StatusInternalServerError, "DATABASE_ERROR", "Could not determine setup state")
				return
			}
			if activePrimary {
				var primaryID int64
				if err := database.QueryRowContext(context.Background(), database.GetUsersStore(), database.TimeoutSimpleSelect,
					`SELECT id FROM admins WHERE is_super_admin = 1 AND is_active = 1 ORDER BY id LIMIT 1`).Scan(&primaryID); err != nil {
					writeAPIError(w, http.StatusInternalServerError, "DATABASE_ERROR", "Could not determine setup state")
					return
				}
				recoveryPending, err := PrimaryAdminRecoveryPending(database.GetUsersStore(), primaryID)
				if err != nil {
					writeAPIError(w, http.StatusInternalServerError, "DATABASE_ERROR", "Could not determine setup state")
					return
				}
				if recoveryPending && reqPath == adminPath {
					if cookie, cookieErr := r.Cookie(AdminSessionCookieName()); cookieErr == nil {
						serverStore := GetDB(r)
						if serverStore == nil {
							serverStore = database.GetServerStore()
						}
						session, sessionErr := (&model.AdminSessionModel{Store: serverStore}).GetSession(cookie.Value)
						if sessionErr == nil && session != nil && session.AdminID != primaryID {
							next.ServeHTTP(w, r)
							return
						}
					}
					renderSetupTokenEntry(w, r, adminPath)
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			// No admin exists - check for setup token file
			configDir := paths.GetConfigDir()
			if !util.SetupTokenExists(configDir) {
				// No setup token file - setup was somehow skipped, show error
				renderHTML(w, r, http.StatusServiceUnavailable, "page/error.tmpl", util.TemplateData(r, map[string]interface{}{
					"error":   setupTranslate(r, "errors.setup.incomplete"),
					"message": setupTranslate(r, "errors.setup.restart_required"),
				}))
				return
			}

			// No active primary admin, setup token exists. The setup-token
			// form only exists at the admin root, so any other admin sub-path
			// redirects there instead of rendering the form at a URL the
			// wizard does not own (AI.md requirements: admin panel reachable only
			// by typing the URL directly; PART 29: unauthenticated admin
			// access must redirect, never serve 200).
			if reqPath != adminPath {
				http.Redirect(w, r, adminPath, http.StatusFound)
				return
			}

			renderSetupTokenEntry(w, r, adminPath)
		})
	}
}

func renderSetupTokenEntry(w http.ResponseWriter, r *http.Request, adminPath string) {
	title := "Weather"
	cfg, _ := config.CurrentConfig()
	if cfg != nil && cfg.Server.Branding.Title != "" {
		title = cfg.Server.Branding.Title
	}
	renderHTML(w, r, http.StatusOK, "admin/setup_token.tmpl", map[string]interface{}{
		"title":      title + " - " + setupTranslate(r, "admin.setup_token.page_title"),
		"lang":       requestLang(r),
		"admin_path": adminPath,
		"branding":   map[string]interface{}{"Title": title},
	})
}

// BlockSetupAfterComplete blocks access to setup routes after server setup is complete
// AI.md: Setup token file deleted after successful setup completion
func BlockSetupAfterComplete(cfg *config.AppConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			pending, err := SetupPending()
			if err != nil {
				writeAPIError(w, http.StatusInternalServerError, "DATABASE_ERROR", "Could not determine setup state")
				return
			}
			if !pending {
				http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
				return
			}
			activePrimary, err := activePrimaryAdminExists()
			if err != nil {
				writeAPIError(w, http.StatusInternalServerError, "DATABASE_ERROR", "Could not determine setup state")
				return
			}
			if activePrimary {
				scope, scopeErr := util.SetupTokenRecoveryScope(paths.GetConfigDir())
				adminSetupPath := "/server/" + cfg.GetAdminPath() + "/setup"
				allowed := r.URL.Path == adminSetupPath && (r.Method == http.MethodPost || r.Method == http.MethodGet)
				allowed = allowed || r.URL.Path == adminSetupPath+"/recovery" && r.Method == http.MethodPost
				if scopeErr != nil || scope == "" || !allowed || r.URL.Path == adminSetupPath+"/recovery" && scope != "credentials" {
					http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
					return
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}

// RequireSetupTokenVerified leaves credential checks to each setup action.
// Setup pages carry the setup token in each form; setup API calls use Bearer.
func RequireSetupTokenVerified(cfg *config.AppConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return next
	}
}

// BlockSetupAfterAdminExists blocks access to admin setup if admin account already exists
func BlockSetupAfterAdminExists(cfg *config.AppConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			activePrimary, err := activePrimaryAdminExists()
			if err != nil {
				writeAPIError(w, http.StatusInternalServerError, "DATABASE_ERROR", "Could not determine setup state")
				return
			}
			if activePrimary {
				http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
