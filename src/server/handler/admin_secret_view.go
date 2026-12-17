package handler

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

const adminSecretViewTTL = 5 * time.Minute

var adminSecretViews = struct {
	sync.Mutex
	values map[string]adminSecretView
}{values: make(map[string]adminSecretView)}

type adminSecretView struct {
	value     string
	expiresAt time.Time
}

// NewAdminSecretViewID creates a random identifier for a one-time secret view.
func NewAdminSecretViewID() (string, error) {
	return model.GenerateSecureToken(32)
}

// StoreAdminSecretView holds a secret outside the cookie and grants one read
// to the same authenticated admin through a short-lived, HTTP-only cookie.
func StoreAdminSecretView(w http.ResponseWriter, r *http.Request, adminID int64, cookieName, viewID, value string) bool {
	return StoreAdminSecretViewAtPath(w, r, adminID, cookieName, viewID, value, util.OriginRelativePathForRequest(r, r.URL.Path))
}

// StoreAdminSecretViewAtPath stores a one-time secret with a cookie scoped to its destination page.
func StoreAdminSecretViewAtPath(w http.ResponseWriter, r *http.Request, adminID int64, cookieName, viewID, value, cookiePath string) bool {
	now := time.Now()
	key := adminSecretViewKey(adminID, viewID)
	cache := adminSecretViewCache(r)
	if cache != nil && cache.IsDistributed() {
		if err := cache.SetCachedValue(key, value, adminSecretViewTTL); err == nil {
			http.SetCookie(w, adminSecretViewCookie(r, cookieName, viewID, cookiePath, adminSecretViewTTL))
			return true
		}
		log.Printf("admin one-time secret view shared-cache write failed")
		return false
	}
	adminSecretViews.Lock()
	for expiredKey, entry := range adminSecretViews.values {
		if !entry.expiresAt.After(now) {
			delete(adminSecretViews.values, expiredKey)
		}
	}
	adminSecretViews.values[key] = adminSecretView{value: value, expiresAt: now.Add(adminSecretViewTTL)}
	adminSecretViews.Unlock()
	http.SetCookie(w, adminSecretViewCookie(r, cookieName, viewID, cookiePath, adminSecretViewTTL))
	return true
}

func adminSecretViewCookie(r *http.Request, cookieName, viewID, cookiePath string, ttl time.Duration) *http.Cookie {
	return &http.Cookie{
		Name:     cookieName,
		Value:    viewID,
		Path:     cookiePath,
		MaxAge:   int(ttl.Seconds()),
		Secure:   util.TrustedIsHTTPS(r),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	}
}

// TakeAdminSecretView consumes a one-time reveal and clears its cookie.
func TakeAdminSecretView(w http.ResponseWriter, r *http.Request, adminID int64, cookieName string) string {
	return TakeAdminSecretViewAtPath(w, r, adminID, cookieName, util.OriginRelativePathForRequest(r, r.URL.Path))
}

// TakeAdminSecretViewAtPath consumes a one-time secret and clears its destination-scoped cookie.
func TakeAdminSecretViewAtPath(w http.ResponseWriter, r *http.Request, adminID int64, cookieName, cookiePath string) string {
	cookie, err := r.Cookie(cookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return ""
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     cookiePath,
		MaxAge:   -1,
		Secure:   util.TrustedIsHTTPS(r),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	key := adminSecretViewKey(adminID, cookie.Value)
	now := time.Now()
	cache := adminSecretViewCache(r)
	if cache != nil && cache.IsDistributed() {
		if value, err := cache.TakeCachedValue(key); err == nil {
			return value
		}
		return ""
	}
	adminSecretViews.Lock()
	defer adminSecretViews.Unlock()
	entry, found := adminSecretViews.values[key]
	delete(adminSecretViews.values, key)
	if !found || !entry.expiresAt.After(now) {
		return ""
	}
	return entry.value
}

func adminSecretViewKey(adminID int64, viewID string) string {
	return "admin-secret-view:" + model.HashAPIToken(fmt.Sprintf("%d:%s", adminID, viewID))
}

func adminSecretViewCache(r *http.Request) *service.CacheManager {
	value, ok := reqctx.GetValue(r.Context(), "cache")
	if !ok {
		return nil
	}
	cache, _ := value.(*service.CacheManager)
	return cache
}
