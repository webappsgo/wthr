package middleware

import (
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
)

const forcedPasswordChangePath = "/server/auth/password/change-required"

// BlockForcedPasswordChange restricts a request when its authenticated account
// is awaiting a password change. It returns true when it wrote a response.
func BlockForcedPasswordChange(w http.ResponseWriter, r *http.Request) bool {
	path := strings.TrimSuffix(r.URL.Path, "/")
	if path == forcedPasswordChangePath || strings.HasSuffix(path, forcedPasswordChangePath) ||
		path == "/server/auth/logout" || strings.HasSuffix(path, "/server/auth/logout") {
		return false
	}
	if strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Redirect(w, r, forcedPasswordChangePath, http.StatusSeeOther)
		return true
	}
	writeAPIError(w, http.StatusForbidden, "PASSWORD_CHANGE_REQUIRED", "Password change required")
	return true
}

func blockUserPasswordChange(w http.ResponseWriter, r *http.Request, user *model.User, store *database.Store) bool {
	if user == nil {
		return false
	}
	if store == nil {
		store = database.GetUsersStore()
	}
	required, err := model.PasswordChangeRequired(store, "user", user.ID, time.Now().UTC())
	if err != nil {
		log.Printf("WARNING: user password lifecycle check failed")
		http.Error(w, setupTranslate(r, "errors.service_unavailable"), http.StatusServiceUnavailable)
		return true
	}
	return required && BlockForcedPasswordChange(w, r)
}
