package middleware

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
)

const (
	// tokenKeyTTL is how long a validated token keeps its own rate-limit
	// bucket without another database lookup.
	tokenKeyTTL = 30 * time.Second
	// tokenKeyCacheMax bounds the validated-token cache.
	tokenKeyCacheMax = 4096
)

var (
	tokenKeyMu      sync.Mutex
	tokenKeyServer  *database.Store
	tokenKeyUsers   *database.Store
	tokenKeyExpires = map[string]time.Time{}
)

// SetRateLimitTokenDBs gives the rate limiter the databases it needs to tell a
// valid Bearer token from a forged one. Until it is called every request is
// limited per IP.
func SetRateLimitTokenDBs(serverStore, usersStore *database.Store) {
	tokenKeyMu.Lock()
	tokenKeyServer = serverStore
	tokenKeyUsers = usersStore
	tokenKeyExpires = map[string]time.Time{}
	tokenKeyMu.Unlock()
	setRateLimitCounterStore(serverStore)
}

// bearerToken returns the Bearer credential of a request, or "".
func bearerToken(r *http.Request) string {
	parts := strings.SplitN(r.Header.Get("Authorization"), " ", 2)
	if len(parts) != 2 || parts[0] != "Bearer" {
		return ""
	}

	return strings.TrimSpace(parts[1])
}

func existingBearerTokenPrefix(r *http.Request) string {
	token := bearerToken(r)
	if ValidateTokenPrefix(token) != nil || len(token) < 8 {
		return ""
	}
	prefix := token[:8]
	tokenKeyMu.Lock()
	store := tokenKeyUsers
	tokenKeyMu.Unlock()
	if store == nil {
		return ""
	}
	var exists int
	if err := database.QueryRowContext(r.Context(), store, database.TimeoutSimpleSelect,
		"SELECT 1 FROM tokens WHERE token_prefix = ? LIMIT 1", prefix).Scan(&exists); err != nil {
		return ""
	}
	return prefix
}

// rateLimitKey keys a request by its valid Bearer token (AI.md requirements: clients
// that share an egress IP never throttle one another) and by client IP
// otherwise. A missing, malformed, unknown, expired or revoked token falls back
// to the IP, so failed authentication always counts per IP and a forged token
// can never mint a fresh bucket.
func rateLimitKey(r *http.Request) (string, error) {
	if token := bearerToken(r); token != "" && validTokenForRateLimit(token) {
		sum := sha256.Sum256([]byte(token))

		return "token:" + hex.EncodeToString(sum[:16]), nil
	}

	return rateLimitClientIP(r)
}

// validTokenForRateLimit reports whether token is a currently valid admin or
// user API token, caching a positive answer for tokenKeyTTL.
func validTokenForRateLimit(token string) bool {
	if ValidateTokenPrefix(token) != nil {
		return false
	}
	sum := sha256.Sum256([]byte(token))
	id := hex.EncodeToString(sum[:])

	tokenKeyMu.Lock()
	serverStore, usersStore := tokenKeyServer, tokenKeyUsers
	if expires, ok := tokenKeyExpires[id]; ok && time.Now().Before(expires) {
		tokenKeyMu.Unlock()
		return true
	}
	tokenKeyMu.Unlock()

	valid := false
	switch DetectTokenType(token) {
	case TokenTypeAdmin:
		if usersStore == nil {
			usersStore = serverStore
		}
		if usersStore != nil {
			_, err := (&model.AdminModel{Store: usersStore}).GetByAPIToken(token)
			valid = err == nil
		}
	case TokenTypeUser:
		if usersStore != nil {
			_, err := (&model.TokenModelV2{Store: usersStore}).ValidateToken(token)
			valid = err == nil
		}
	}
	if !valid {
		return false
	}

	tokenKeyMu.Lock()
	defer tokenKeyMu.Unlock()
	if len(tokenKeyExpires) >= tokenKeyCacheMax {
		now := time.Now()
		for key, expires := range tokenKeyExpires {
			if now.After(expires) {
				delete(tokenKeyExpires, key)
			}
		}
		if len(tokenKeyExpires) >= tokenKeyCacheMax {
			tokenKeyExpires = map[string]time.Time{}
		}
	}
	tokenKeyExpires[id] = time.Now().Add(tokenKeyTTL)

	return true
}
