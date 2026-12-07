package middleware

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/util"
)

// RenderHTML renders a named template to w for the given request. It is
// wired up by main.go during startup (dependency injection), since the
// template registry gin's LoadHTMLGlob populated is owned by main.go and
// middleware cannot import the handler package (handler already imports
// middleware, so importing it back here would create an import cycle).
var RenderHTML func(w http.ResponseWriter, r *http.Request, status int, name string, data map[string]interface{})

// RequireAdminAuth checks if user is authenticated as admin
// Redirects to the shared /server/auth/login form when there is no valid admin session (AI.md PART 17)
func RequireAdminAuth() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Load config for branding
			cfg, err := config.CurrentConfig()
			var title string
			if err == nil && cfg.Server.Branding.Title != "" {
				title = cfg.Server.Branding.Title
			} else {
				title = "Weather"
			}

			// Get version from main package
			version := GetVersion()

			// Check for admin session
			sessionCookie, err := r.Cookie(AdminSessionCookieName())
			if err != nil || sessionCookie.Value == "" {
				recordAnonymousAdminAction(r)
				redirectAdminUnauthenticated(w, r)
				return
			}
			session := sessionCookie.Value

			// Validate session against database (AI.md PART 18 requirement)
			// Check if session exists in admin_sessions table and is not expired
			db := GetDB(r)
			if db == nil {
				// Database not available - reject
				RenderHTML(w, r, http.StatusServiceUnavailable, "admin/login.tmpl", map[string]interface{}{
					"error": "Service temporarily unavailable",
					"branding": map[string]interface{}{
						"Title": title,
					},
					"version": version,
				})
				return
			}

			// Query admin_sessions table for the session row.
			//
			// expires_at is judged in Go, never by SQL. "expires_at >
			// CURRENT_TIMESTAMP" is a raw lexicographic TEXT comparison, and this
			// column can hold either canonical UTC text or the local-zone
			// time.Time.String() form an older build bound directly. A row written
			// in a zone behind UTC therefore compared as still valid for hours
			// after it had really expired (authentication bypass), and one written
			// ahead of UTC compared as expired while still live (denial of
			// service); wrapping the column in datetime() instead yields NULL for
			// the local-zone layout, so the predicate matches nothing at all.
			// dbtime.IsAfter resolves both layouts to the same absolute instant and
			// reports false for a NULL or unparseable value, so a session this
			// project cannot interpret is rejected rather than trusted.
			usersStore := database.GetUsersStore()
			if usersStore == nil {
				usersStore = db
			}
			activity, err := model.LookupAdminSessionActivity(db, usersStore, model.HashAdminSessionToken(session))
			now := time.Now().UTC()
			createdAt, createdAtOK := dbtime.ParseStoredTimestamp(activity.CreatedAt)
			lastUsedAt, lastUsedAtOK := dbtime.ParseStoredTimestamp(activity.LastUsedAt)
			if !lastUsedAtOK {
				lastUsedAt = createdAt
				lastUsedAtOK = createdAtOK
			}
			var storedLastUsedAt *time.Time
			if lastUsedAtOK {
				storedLastUsedAt = &lastUsedAt
			}
			settings := SessionSettingsFor(SessionAccountAdmin)
			idleExpired := settings.IdleTimeout > 0 && (!lastUsedAtOK || !now.Before(lastUsedAt.Add(settings.IdleTimeout)))
			if err == nil && !idleExpired && dbtime.IsAfter(activity.ExpiresAt, now) &&
				sessionConfig().ExtendOnActivity && model.ShouldUpdateLastUsed(storedLastUsedAt, now) {
				err = (&model.AdminSessionModel{Store: db}).QueueSessionLastUsed(session)
			}

			if err != nil || idleExpired || !dbtime.IsAfter(activity.ExpiresAt, now) {
				// Invalid or expired session
				recordAnonymousAdminAction(r)
				if idleExpired {
					_ = (&model.AdminSessionModel{Store: db}).DeleteSession(session)
				}
				redirectAdminUnauthenticated(w, r)
				return
			}

			// Valid session - store admin_id in context for handlers
			ctx := reqctx.SetValue(r.Context(), "admin_id", activity.AdminID)
			r = r.WithContext(ctx)

			// Session valid - continue to admin panel
			next.ServeHTTP(w, r)
		})
	}
}

// redirectAdminUnauthenticated sends a request without a valid admin session
// away from the admin panel with no admin-specific hint (AI.md PART 17):
// an authenticated regular user goes to their own dashboard, everyone else to
// the shared login form.
func redirectAdminUnauthenticated(w http.ResponseWriter, r *http.Request) {
	if IsAuthenticated(r) {
		http.Redirect(w, r, "/users/dashboard", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/server/auth/login", http.StatusFound)
}

// GetVersion returns the application version (helper for middleware)
func GetVersion() string {
	// This will be injected by main package
	// Fallback, overridden by main.Version
	return "1.0.0"
}

// GetDB returns the database connection from context (helper for middleware)
func GetDB(r *http.Request) *database.Store {
	if db, exists := reqctx.GetValue(r.Context(), "db"); exists {
		if store, ok := db.(*database.Store); ok {
			return store
		}
	}
	return database.GetServerStore()
}

// AdminLoginHandler handles admin login per AI.md PART 18
func AdminLoginHandler(store *database.Store) http.HandlerFunc {
	if store == nil {
		store = database.GetUsersStore()
	}
	return func(w http.ResponseWriter, r *http.Request) {
		// Load config for branding and HTTPS detection
		cfg, _ := config.CurrentConfig()
		title := "Weather"
		if cfg != nil && cfg.Server.Branding.Title != "" {
			title = cfg.Server.Branding.Title
		}
		version := GetVersion()

		username := r.PostFormValue("username")
		password := r.PostFormValue("password")
		remember := r.PostFormValue("remember") == "1"

		// Input validation
		if username == "" || password == "" {
			RenderHTML(w, r, http.StatusUnauthorized, "admin/login.tmpl", map[string]interface{}{
				"error": "Invalid username or password",
				"branding": map[string]interface{}{
					"Title": title,
				},
				"version": version,
			})
			return
		}

		// Verify the stored credentials and update last_login together so a
		// successful authentication cannot race a credential change.
		var adminID int
		accountLocked := false
		credentialsInvalid := errors.New("invalid admin credentials")
		if store == nil {
			RenderHTML(w, r, http.StatusServiceUnavailable, "admin/login.tmpl", map[string]interface{}{
				"error":    "Service temporarily unavailable",
				"branding": map[string]interface{}{"Title": title},
				"version":  version,
			})
			return
		}
		err := store.Write(r.Context(), func(tx *sql.Tx) error {
			var passwordHash string
			var lockedUntil sql.NullString
			if err := tx.QueryRowContext(r.Context(), `
				SELECT id, password_hash, lockout_until
				FROM admins
				WHERE username = ? AND is_active = 1
			`, username).Scan(&adminID, &passwordHash, &lockedUntil); err != nil {
				return err
			}
			if lockedUntil.Valid {
				if until, ok := dbtime.ParseStoredTimestamp(lockedUntil.String); ok && until.After(time.Now()) {
					accountLocked = true
					return credentialsInvalid
				}
			}
			if !verifyPasswordHash(password, passwordHash) {
				return credentialsInvalid
			}
			_, err := tx.ExecContext(r.Context(), "UPDATE admins SET last_login_at = ? WHERE id = ?", dbtime.FormatSQLTimestamp(time.Now()), adminID)
			return err
		})

		if err == sql.ErrNoRows || errors.Is(err, credentialsInvalid) {
			if adminID > 0 && !accountLocked {
				if lockErr := model.RecordAccountLoginFailure(store, model.OwnerTypeAdmin, int64(adminID), time.Now()); lockErr != nil {
					log.Printf("WARNING: failed to record administrator lockout attempt: %v", lockErr)
				}
			}
			// Admin not found - generic error to prevent enumeration
			RenderHTML(w, r, http.StatusUnauthorized, "admin/login.tmpl", map[string]interface{}{
				"error": "Invalid credentials",
				"branding": map[string]interface{}{
					"Title": title,
				},
				"version": version,
			})
			return
		}

		if err != nil {
			// Database error
			RenderHTML(w, r, http.StatusInternalServerError, "admin/login.tmpl", map[string]interface{}{
				"error": "An error occurred. Please try again.",
				"branding": map[string]interface{}{
					"Title": title,
				},
				"version": version,
			})
			return
		}
		if clearErr := model.ClearAccountLoginFailures(store, model.OwnerTypeAdmin, int64(adminID), time.Now()); clearErr != nil {
			log.Printf("WARNING: failed to clear administrator lockout attempts: %v", clearErr)
		}

		// Calculate expiry time
		// Remember me: 90 days, normal: 30 days per AI.md PART 18
		// 30 days in seconds
		maxAge := 30 * 24 * 60 * 60
		if remember {
			// 90 days
			maxAge = 90 * 24 * 60 * 60
		}

		sessionStore := GetDB(r)
		if sessionStore == nil {
			sessionStore = store
		}
		sessionModel := &model.AdminSessionModel{Store: sessionStore}
		adminSession, err := sessionModel.CreateSession(int64(adminID), util.TrustedGetClientIP(r), r.UserAgent(), time.Duration(maxAge)*time.Second)
		if err != nil {
			RenderHTML(w, r, http.StatusInternalServerError, "admin/login.tmpl", map[string]interface{}{
				"error": "Failed to create session. Please try again.",
				"branding": map[string]interface{}{
					"Title": title,
				},
				"version": version,
			})
			return
		}
		sessionToken := adminSession.SessionID

		// Get admin path from config (AI.md: use configurable admin_path)
		adminPath := "/server/administration"
		if cfg != nil {
			adminPath = "/server/" + cfg.GetAdminPath()
		}

		// Set admin_session cookie with proper security (AI.md PART 18)
		http.SetCookie(w, NewSessionCookie(r, SessionAccountAdmin, sessionToken, time.Duration(maxAge)*time.Second))

		// Redirect to admin dashboard
		http.Redirect(w, r, adminPath+"/dashboard", http.StatusFound)
	}
}

// AdminLogoutHandler handles admin logout per AI.md PART 18
func AdminLogoutHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Get admin path from config (AI.md: use configurable admin_path)
		cfg, _ := config.CurrentConfig()
		adminPath := "/server/administration"
		if cfg != nil {
			adminPath = "/server/" + cfg.GetAdminPath()
		}
		if cookie, err := r.Cookie(AdminSessionCookieName()); err == nil && cookie.Value != "" {
			sessionModel := &model.AdminSessionModel{Store: GetDB(r)}
			if err := sessionModel.DeleteSession(cookie.Value); err != nil {
				log.Printf("WARNING: admin-logout: failed to delete admin session: %v", err)
			}
		}

		// Clear admin session cookie
		http.SetCookie(w, ClearSessionCookie(r, SessionAccountAdmin))

		// Redirect to admin login
		http.Redirect(w, r, adminPath, http.StatusFound)
	}
}

// verifyPasswordHash verifies a password against its Argon2id hash
// Per AI.md PART 3: MUST use Argon2id for password verification
func verifyPasswordHash(password, hash string) bool {
	if password != strings.TrimSpace(password) {
		return false
	}
	// Use proper Argon2id verification from model package
	// AI.md PART 3 requirement: MUST use Argon2id with constant-time comparison
	valid, err := model.VerifyPassword(password, hash)
	if err != nil {
		// Log error but don't expose to user
		return false
	}
	return valid
}
