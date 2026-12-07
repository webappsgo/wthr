package middleware

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

const (
	UserContextKey = "user"
	// UserIDContextKey carries the authenticated user's numeric id; handlers, CSRF and rate limiting all read this key
	UserIDContextKey  = "user_id"
	SessionContextKey = "session"
)

// AuthMiddleware checks for valid session or API token
func AuthMiddleware(store *database.Store, required bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sessionModel := &model.SessionModel{Store: store}
			userModel := &model.UserModel{Store: store}
			tokenModel := &model.TokenModel{Store: store}

			var user *model.User
			var session *model.Session

			// First, check for API token in Authorization header
			authHeader := r.Header.Get("Authorization")
			if authHeader != "" {
				// Extract token from "Bearer <token>" format
				parts := strings.SplitN(authHeader, " ", 2)
				if len(parts) == 2 && parts[0] == "Bearer" {
					token := parts[1]
					apiToken, err := tokenModel.GetByToken(token)
					if err == nil {
						// Valid API token found
						user, err = userModel.GetByID(int64(apiToken.UserID))
						if err == nil {
							if model.ShouldUpdateLastUsed(apiToken.LastUsedAt, time.Now()) {
								if err := tokenModel.QueueLastUsed(apiToken.ID); err != nil {
									log.Printf("Unable to queue API token last-used time: %v", err)
								}
							}
							ctx := reqctx.SetValue(userTorPreferenceContext(r.Context(), store, user.ID), UserContextKey, user)
							// Handlers read the numeric id via reqctx.GetInt(UserIDContextKey); model.User.ID is int64, which GetInt cannot assert
							ctx = reqctx.SetValue(ctx, UserIDContextKey, int(user.ID))
							ctx = reqctx.SetValue(ctx, "auth_method", "api_token")
							r = r.WithContext(ctx)
							recordSensitiveCountryAccess(r, user)
							next.ServeHTTP(w, r)
							return
						}
					}
				}
			}

			// Check for session cookie
			sessionCookie, err := r.Cookie(UserSessionCookieName())
			if err == nil && sessionCookie.Value != "" {
				sessionID := sessionCookie.Value
				session, err = sessionModel.GetByID(sessionID)
				if err == nil {
					settings := SessionSettingsFor(SessionAccountUser)
					if settings.IdleTimeout > 0 && !time.Now().Before(session.LastUsedAt.Add(settings.IdleTimeout)) {
						_ = sessionModel.DeleteSession(sessionID)
						err = sql.ErrNoRows
					} else {
						anomaly, detectionErr := service.CheckSessionAnomaly(r.Context(), database.GetUsersStore(), database.GetServerStore(), session, util.TrustedGetClientIP(r))
						if detectionErr != nil {
							log.Printf("WARNING: session anomaly detection failed")
						}
						cfg := config.GetGlobalConfig()
						if anomaly && (cfg == nil || cfg.Server.Security.BreachDetection.AutoInvalidateSessions) {
							err = sql.ErrNoRows
						} else if sessionConfig().ExtendOnActivity && model.ShouldUpdateLastUsed(&session.LastUsedAt, time.Now()) {
							err = sessionModel.Touch(sessionID)
						}
					}
				}
				if err == nil {
					user, err = userModel.GetByID(int64(session.UserID))
					if err == nil {
						ctx := reqctx.SetValue(userTorPreferenceContext(r.Context(), store, user.ID), UserContextKey, user)
						// Handlers read the numeric id via reqctx.GetInt(UserIDContextKey); model.User.ID is int64, which GetInt cannot assert
						ctx = reqctx.SetValue(ctx, UserIDContextKey, int(user.ID))
						ctx = reqctx.SetValue(ctx, SessionContextKey, session)
						ctx = reqctx.SetValue(ctx, "auth_method", "session")
						if session.Data["admin_impersonation"] == true {
							ctx = reqctx.SetValue(ctx, "admin_impersonation", true)
						}
						r = r.WithContext(ctx)
						recordSensitiveCountryAccess(r, user)
						next.ServeHTTP(w, r)
						return
					}
				}
			}

			// No valid authentication found
			if required {
				// Check if request is from browser or API
				acceptHeader := r.Header.Get("Accept")
				if strings.Contains(acceptHeader, "text/html") {
					http.Redirect(w, r, "/server/auth/login", http.StatusFound)
					return
				}

				writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required")
				return
			}

			// Authentication not required, continue
			next.ServeHTTP(w, r)
		})
	}
}

func recordSensitiveCountryAccess(r *http.Request, user *model.User) {
	if user == nil || r.Method != http.MethodPost || !isSensitivePrivacyAction(r.URL.Path) {
		return
	}
	if _, err := service.CheckUnusualCountryAccess(r.Context(), database.GetUsersStore(), database.GetServerStore(), user.ID, GeoIPCountry(r), util.TrustedGetClientIP(r)); err != nil {
		log.Printf("WARNING: unusual access detection failed")
	}
}

func isSensitivePrivacyAction(path string) bool {
	if strings.HasSuffix(path, "/users/data/export") || strings.HasSuffix(path, "/users/data/delete") {
		return true
	}
	if !strings.Contains(path, "/users/data/delete/") || !strings.HasSuffix(path, "/cancel") {
		return false
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	return len(parts) >= 5 && parts[len(parts)-1] == "cancel" && parts[len(parts)-3] == "delete"
}

func recordAnonymousAdminAction(r *http.Request) {
	if err := service.RecordAnonymousAdminAction(r.Context(), database.GetUsersStore(), database.GetServerStore(), util.TrustedGetClientIP(r)); err != nil {
		log.Printf("WARNING: anonymous administrator action detection failed")
	}
}

func userTorPreferenceContext(ctx context.Context, store *database.Store, userID int64) context.Context {
	var preference sql.NullBool
	if err := database.QueryRowContext(ctx, store, database.TimeoutSimpleSelect,
		`SELECT use_tor_network FROM user_preferences WHERE user_id = ?`, userID).Scan(&preference); err == nil && preference.Valid {
		value := preference.Bool
		return reqctx.SetValue(ctx, "tor_user_preference", &value)
	}
	return reqctx.SetValue(ctx, "tor_user_preference", (*bool)(nil))
}

// RequireAuth is a convenience wrapper for required authentication
func RequireAuth(store *database.Store) func(http.Handler) http.Handler {
	return AuthMiddleware(store, true)
}

// OptionalAuth is a convenience wrapper for optional authentication
func OptionalAuth(store *database.Store) func(http.Handler) http.Handler {
	return AuthMiddleware(store, false)
}

// RequireAdmin checks if user has admin role
func RequireAdmin() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userInterface, exists := reqctx.GetValue(r.Context(), UserContextKey)
			if !exists {
				recordAnonymousAdminAction(r)
				writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required")
				return
			}

			user, ok := userInterface.(*model.User)
			if !ok || user.Role != "admin" {
				if ok {
					if session, hasSession := GetCurrentSession(r); hasSession && session.ID != "" {
						_ = (&model.SessionModel{Store: database.GetUsersStore()}).DeleteSession(session.ID)
					}
					if _, err := service.RecordAutomatedBreach(r.Context(), database.GetUsersStore(), database.GetServerStore(), service.AutomatedBreachInput{Trigger: "privilege_escalation", Severity: "critical", Type: "Unauthorized administrator action", Summary: "An authenticated non-admin account attempted an administrator action", Description: "Authorization middleware rejected an administrative action and invalidated the current session.", SourceIP: util.TrustedGetClientIP(r), AffectedData: []string{}, AffectedCount: 0, AffectedScope: "single session", AutoActions: "Request rejected and current session invalidated."}); err != nil {
						log.Printf("WARNING: privilege escalation detection failed")
					}
				}
				writeAPIError(w, http.StatusForbidden, "FORBIDDEN", "Admin access required")
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// GetCurrentUser retrieves the current user from context
func GetCurrentUser(r *http.Request) (*model.User, bool) {
	userInterface, exists := reqctx.GetValue(r.Context(), UserContextKey)
	if !exists {
		return nil, false
	}

	user, ok := userInterface.(*model.User)
	return user, ok
}

// GetCurrentSession retrieves the current session from context
func GetCurrentSession(r *http.Request) (*model.Session, bool) {
	sessionInterface, exists := reqctx.GetValue(r.Context(), SessionContextKey)
	if !exists {
		return nil, false
	}

	session, ok := sessionInterface.(*model.Session)
	return session, ok
}

// IsAuthenticated checks if user is authenticated
func IsAuthenticated(r *http.Request) bool {
	_, ok := GetCurrentUser(r)
	return ok
}

// IsAdmin checks if user is admin
func IsAdmin(r *http.Request) bool {
	user, ok := GetCurrentUser(r)
	return ok && user.Role == "admin"
}

// RestrictAdminToAdminRoutes middleware that forces admins to only access /server/administration routes
// Admins are treated as guest/anonymous on all non-admin routes
func RestrictAdminToAdminRoutes() func(http.Handler) http.Handler {
	// Get admin path from config (AI.md: use configurable admin_path)
	cfg, _ := config.CurrentConfig()
	adminPath := "/server/administration"
	if cfg != nil {
		adminPath = "/server/" + cfg.GetAdminPath()
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path

			// Skip this middleware for admin routes, setup routes, API routes, static files, and auth routes
			if strings.HasPrefix(path, adminPath) ||
				strings.HasPrefix(path, "/api") ||
				strings.HasPrefix(path, "/static") ||
				strings.HasPrefix(path, "/server/auth/login") ||
				strings.HasPrefix(path, "/server/auth/logout") ||
				strings.HasPrefix(path, "/server/auth/register") ||
				strings.HasPrefix(path, "/server/healthz") ||
				strings.HasPrefix(path, "/healthz") ||
				strings.HasPrefix(path, "/debug") ||
				strings.HasPrefix(path, "/docs") {
				next.ServeHTTP(w, r)
				return
			}

			// Check if user is admin
			user, ok := GetCurrentUser(r)
			if ok && user.Role == "admin" {
				// Admin accessing non-admin route - treat as guest/anonymous
				// Clear user and session context so they appear as unauthenticated
				ctx := reqctx.SetValue(r.Context(), UserContextKey, nil)
				ctx = reqctx.SetValue(ctx, SessionContextKey, nil)
				r = r.WithContext(ctx)
			}

			next.ServeHTTP(w, r)
		})
	}
}

// BlockAdminFromUserRoutes blocks admin users from accessing /users routes
// Admins should only access admin routes
func BlockAdminFromUserRoutes() func(http.Handler) http.Handler {
	// Get admin path from config (AI.md: use configurable admin_path)
	cfg, _ := config.CurrentConfig()
	adminPath := "/server/administration"
	if cfg != nil {
		adminPath = "/server/" + cfg.GetAdminPath()
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path

			// Only apply to /users routes
			if !strings.HasPrefix(path, "/users") {
				next.ServeHTTP(w, r)
				return
			}

			// Check if user is admin
			user, ok := GetCurrentUser(r)
			if ok && user.Role == "admin" {
				// Admin trying to access user route - block them
				acceptHeader := r.Header.Get("Accept")
				if strings.Contains(acceptHeader, "text/html") {
					// Redirect to admin dashboard for HTML requests
					http.Redirect(w, r, adminPath, http.StatusFound)
					return
				}

				// Return error for API requests
				writeAPIError(w, http.StatusForbidden, "FORBIDDEN", "Admin users cannot access user routes. Please use the admin routes instead.")
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
