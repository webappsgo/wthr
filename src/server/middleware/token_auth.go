// Package middleware provides token validation per AI.md requirements
package middleware

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/cluster"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/util"
)

// TokenType represents the type of API token per AI.md requirements
type TokenType int

const (
	TokenTypeUnknown TokenType = iota
	// adm_
	TokenTypeAdmin
	// usr_
	TokenTypeUser
	// org_
	TokenTypeOrg
	// adm_agt_
	TokenTypeAdminAgent
	// usr_agt_
	TokenTypeUserAgent
	// org_agt_
	TokenTypeOrgAgent
)

// DetectTokenType determines the token type from prefix per AI.md requirements
func DetectTokenType(token string) TokenType {
	// Check compound agent prefixes first (longer prefixes)
	if strings.HasPrefix(token, model.PrefixAdminAgt) {
		return TokenTypeAdminAgent
	}
	if strings.HasPrefix(token, model.PrefixUserAgt) {
		return TokenTypeUserAgent
	}
	if strings.HasPrefix(token, model.PrefixOrgAgt) {
		return TokenTypeOrgAgent
	}

	// Check standard prefixes
	if strings.HasPrefix(token, model.PrefixAdmin) {
		return TokenTypeAdmin
	}
	if strings.HasPrefix(token, model.PrefixUser) {
		return TokenTypeUser
	}
	if strings.HasPrefix(token, model.PrefixOrg) {
		return TokenTypeOrg
	}

	return TokenTypeUnknown
}

// ValidateTokenPrefix validates token has correct prefix per AI.md requirements
func ValidateTokenPrefix(token string) error {
	tokenType := DetectTokenType(token)
	if tokenType == TokenTypeUnknown {
		return fmt.Errorf("invalid token prefix: must be adm_, usr_, org_, adm_agt_, usr_agt_, or org_agt_")
	}
	return nil
}

// TokenAuthMiddleware validates API tokens with proper prefixes per AI.md requirements
func TokenAuthMiddleware(serverStore, usersStore *database.Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			readOnlyProbe := isReadOnlyProbe(r)
			recordFailure := func() {
				if !readOnlyProbe && isAdminRoute(r.URL.Path) {
					recordAnonymousAdminAction(r)
				}
			}
			if rejectLockedAuthentication(w, r) {
				return
			}
			// Extract token from Authorization header
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" {
				recordFailure()
				writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required")
				return
			}

			// Parse Bearer token
			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) != 2 || parts[0] != "Bearer" {
				recordFailure()
				writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required")
				return
			}

			token := parts[1]
			if DetectTokenType(token) == TokenTypeUnknown && cluster.ClusterAPIKeyMatches(r.Context(), serverStore, token) {
				ctx := reqctx.SetValue(r.Context(), "auth_type", AuthTypeClusterAPIKey)
				ctx = reqctx.SetValue(ctx, "actor", "cluster_api_key")
				ctx = reqctx.SetValue(ctx, "db", serverStore)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// Validate token prefix
			if err := ValidateTokenPrefix(token); err != nil {
				recordFailure()
				rejectInvalidToken(w, r, "Invalid token")
				return
			}

			// Determine token type and validate
			tokenType := DetectTokenType(token)

			ctx := r.Context()

			switch tokenType {
			case TokenTypeAdmin:
				// Validate admin token (adm_)
				if usersStore == nil {
					usersStore = serverStore
				}
				adminModel := &model.AdminModel{Store: usersStore}
				admin, err := adminModel.GetByAPIToken(token)
				if err != nil {
					recordFailure()
					rejectInvalidToken(w, r, "Invalid token")
					return
				}
				recoveryPending, recoveryErr := PrimaryAdminRecoveryPending(usersStore, admin.ID)
				if recoveryErr != nil {
					writeAPIError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Service temporarily unavailable")
					return
				}
				if recoveryPending {
					recordFailure()
					writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required")
					return
				}
				if !readOnlyProbe && model.ShouldUpdateLastUsed(admin.APITokenLastUsedAt, time.Now()) {
					if err := adminModel.QueueAPITokenLastUsed(admin.APITokenID); err != nil {
						util.LogError("Unable to queue admin API token last-used time: %v", err)
					}
				}
				ctx = reqctx.SetValue(ctx, "admin", admin)
				ctx = reqctx.SetValue(ctx, "admin_id", int(admin.ID))
				ctx = reqctx.SetValue(ctx, "db", serverStore)
				ctx = reqctx.SetValue(ctx, "auth_type", AuthTypeAdminToken)
				authenticatedRequest := r.WithContext(ctx)
				if !enforceMFAEnrollment(w, authenticatedRequest, "admin", admin.ID, usersStore) {
					return
				}
				mustChange, lifecycleErr := model.PasswordChangeRequired(usersStore, "admin", admin.ID, time.Now().UTC())
				if lifecycleErr != nil {
					writeAPIError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Service temporarily unavailable")
					return
				}
				if mustChange && BlockForcedPasswordChange(w, authenticatedRequest) {
					return
				}

			case TokenTypeUser:
				// Validate user token (usr_) using new token model
				tokenModelV2 := &model.TokenModelV2{Store: usersStore}
				validatedToken, err := tokenModelV2.ValidateToken(token)
				if err != nil {
					recordFailure()
					rejectInvalidToken(w, r, "Invalid token")
					return
				}

				// Get user
				userModel := &model.UserModel{Store: usersStore}
				user, err := userModel.GetByID(validatedToken.OwnerID)
				if err != nil {
					recordFailure()
					rejectInvalidToken(w, r, "Invalid token")
					return
				}

				if !readOnlyProbe && model.ShouldUpdateLastUsed(validatedToken.LastUsedAt, time.Now()) {
					if err := tokenModelV2.QueueLastUsed(validatedToken.ID); err != nil {
						util.LogError("Unable to queue API token last-used time: %v", err)
					}
				}

				ctx = reqctx.SetValue(ctx, UserContextKey, user)
				// Handlers read the numeric id via reqctx.GetInt(UserIDContextKey); model.User.ID is int64, which GetInt cannot assert
				ctx = reqctx.SetValue(ctx, UserIDContextKey, int(user.ID))
				ctx = reqctx.SetValue(ctx, "token", validatedToken)
				ctx = reqctx.SetValue(ctx, "auth_type", "user_token")
				authenticatedRequest := r.WithContext(ctx)
				if !enforceMFAEnrollment(w, authenticatedRequest, "user", user.ID, usersStore) {
					return
				}
				if blockUserPasswordChange(w, authenticatedRequest, user, usersStore) {
					return
				}

			case TokenTypeAdminAgent, TokenTypeUserAgent, TokenTypeOrgAgent, TokenTypeOrg:
				recordFailure()
				rejectInvalidToken(w, r, "Invalid token")
				return

			default:
				recordFailure()
				rejectInvalidToken(w, r, "Invalid token")
				return
			}

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// AuthTypeAdminToken is the auth_type context value set by TokenAuthMiddleware
// when the request presented a Server Admin token.
const AuthTypeAdminToken = "admin_token"

const AuthTypeClusterAPIKey = "cluster_api_key"

// RequireAdminToken rejects any request that authenticated as something other
// than a Server Admin. TokenAuthMiddleware accepts both admin (adm_) and user
// (usr_) tokens, so admin route groups must chain this after it — otherwise a
// regular user token would reach the admin API. Per AI.md requirements the Server
// Admin is a separate account type from a PART 34 regular user, and PART 11
// requires least privilege on every admin surface.
func RequireAdminToken() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			readOnlyProbe := isReadOnlyProbe(r)
			authType, exists := reqctx.GetValue(r.Context(), "auth_type")
			if !exists || (authType != AuthTypeAdminToken && authType != AuthTypeClusterAPIKey) {
				if !readOnlyProbe {
					recordAnonymousAdminAction(r)
				}
				w.Header().Set("WWW-Authenticate", bearerChallenge("FORBIDDEN"))
				writeAPIError(w, http.StatusForbidden, "FORBIDDEN", "Admin access required")
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
