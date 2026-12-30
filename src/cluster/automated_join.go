package cluster

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/util"
)

const ClusterAPIKeyState = "cluster.api_key_hash"
const clusterAPIKeyInitializedState = "cluster.api_key_initialized"

var automatedJoinPending atomic.Bool

// AutomatedJoinPending reports whether this process is withholding application
// routes while it enrolls through CLUSTER_API_SERVER.
func AutomatedJoinPending() bool {
	return automatedJoinPending.Load()
}

func setAutomatedJoinPending(pending bool) {
	automatedJoinPending.Store(pending)
}

// JoinMaintenanceMiddleware withholds application responses until automated
// cluster enrollment completes while preserving health and setup diagnostics.
func JoinMaintenanceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		isHealth := path == "/healthz" || path == "/server/healthz" || path == "/api/healthz" || (strings.HasPrefix(path, "/api/") && strings.HasSuffix(path, "/server/healthz"))
		isPublicNamespace := path == "/debug" || strings.HasPrefix(path, "/debug/") || path == "/static" || strings.HasPrefix(path, "/static/")
		isClusterIdentity := strings.HasPrefix(path, "/api/") && strings.HasSuffix(path, "/server/cluster/identity")
		isNodeIdentityRecovery := false
		if r.Method == http.MethodGet || r.Method == http.MethodPost {
			if cfg := config.GetGlobalConfig(); cfg != nil {
				isNodeIdentityRecovery = path == "/server/"+cfg.GetAdminPath()+"/nodes/settings"
			}
		}
		if AutomatedJoinPending() && !isHealth && !isPublicNamespace && !isClusterIdentity && !isNodeIdentityRecovery {
			w.Header().Set("Retry-After", "30")
			http.Error(w, "Service is in maintenance while cluster enrollment is pending", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func ValidateClusterAPIKey(key string) error {
	if len(key) < 64 || len(key) > 512 {
		return errors.New("must contain 64 to 512 printable ASCII characters")
	}
	for i := 0; i < len(key); i++ {
		if key[i] < '!' || key[i] > '~' {
			return errors.New("must contain 64 to 512 printable ASCII characters")
		}
	}
	return nil
}

func clusterAPIKeyHash(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

func ClusterAPIKeyMatches(ctx context.Context, store *database.Store, key string) bool {
	if store == nil || ValidateClusterAPIKey(key) != nil {
		return false
	}
	var stored string
	err := store.QueryRowContext(ctx, `SELECT value FROM cluster_state WHERE key = ? AND node_id = ''`, ClusterAPIKeyState).Scan(&stored)
	if err != nil {
		return false
	}
	var storedHash string
	if json.Unmarshal([]byte(stored), &storedHash) != nil {
		storedHash = stored
	}
	if len(storedHash) != sha256.Size*2 {
		return false
	}
	want := clusterAPIKeyHash(key)
	return subtle.ConstantTimeCompare([]byte(storedHash), []byte(want)) == 1
}

func StoreClusterAPIKey(ctx context.Context, store *database.Store, key string) error {
	if err := ValidateClusterAPIKey(key); err != nil {
		return err
	}
	if store == nil || store.IsSQLite() {
		return errors.New("cluster API key requires a shared database")
	}
	encodedHash, err := json.Marshal(clusterAPIKeyHash(key))
	if err != nil {
		return fmt.Errorf("encode cluster API key hash: %w", err)
	}
	_, err = database.ExecContext(ctx, store, database.TimeoutWrite, `INSERT INTO cluster_state (key, node_id, value, updated_at) VALUES (?, '', ?, ?) ON CONFLICT(key, node_id) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, ClusterAPIKeyState, string(encodedHash), time.Now().UTC())
	if err != nil {
		return err
	}
	_, err = database.ExecContext(ctx, store, database.TimeoutWrite, `INSERT INTO cluster_state (key, node_id, value, updated_at) VALUES (?, '', '1', ?) ON CONFLICT(key, node_id) DO UPDATE SET value = '1', updated_at = excluded.updated_at`, clusterAPIKeyInitializedState, time.Now().UTC())
	return err
}

func RemoveClusterAPIKey(ctx context.Context, store *database.Store) error {
	if store == nil {
		return errors.New("cluster state is unavailable")
	}
	_, err := database.ExecContext(ctx, store, database.TimeoutWrite, `DELETE FROM cluster_state WHERE key = ? AND node_id = ''`, ClusterAPIKeyState)
	return err
}

func EnsureClusterAPIKey(ctx context.Context, store *database.Store) error {
	key := os.Getenv("CLUSTER_API_KEY")
	if key == "" {
		return nil
	}
	if err := ValidateClusterAPIKey(key); err != nil {
		return fmt.Errorf("CLUSTER_API_KEY %w", err)
	}
	if store == nil {
		return errors.New("cluster state is unavailable")
	}
	var exists int
	err := store.QueryRowContext(ctx, `SELECT 1 FROM cluster_state WHERE key = ? AND node_id = ''`, clusterAPIKeyInitializedState).Scan(&exists)
	if err == nil {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return StoreClusterAPIKey(ctx, store, key)
}

func ValidateClusterAPIServer(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("must be a base URL without path, query, or credentials")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, errors.New("must use HTTPS")
	}
	if u.Scheme == "http" && !isPrivateClusterHost(u.Hostname()) {
		return nil, errors.New("HTTP is allowed only for private, loopback, or single-label hosts")
	}
	return u, nil
}

func isPrivateClusterHost(host string) bool {
	if !strings.Contains(host, ".") {
		return true
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	if ip != nil {
		return ip.IsPrivate() || ip.IsLoopback()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addresses) == 0 {
		return false
	}
	for _, address := range addresses {
		if address.IP == nil || (!address.IP.IsPrivate() && !address.IP.IsLoopback()) {
			return false
		}
	}
	return true
}

type clusterIdentity struct {
	InstanceID string `json:"instance_id"`
	Role       string `json:"role"`
	PrimaryURL string `json:"primary_url"`
	JoinURL    string `json:"join_url"`
}

// StartAutomatedJoin runs the optional environment-driven enrollment retry loop.
func StartAutomatedJoin(configDir, logDir, instanceID string) {
	startAutomatedJoin(context.Background(), configDir, logDir, instanceID, requestClusterIdentity, JoinFromDetails)
}

func startAutomatedJoin(ctx context.Context, configDir, logDir, instanceID string, identify func(string, string) (clusterIdentity, string, error), join func(string, string, string, string) error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if identify == nil || join == nil {
		return
	}
	pendingJoin := pendingJoinMarkerExists(configDir)
	setAutomatedJoinPending(pendingJoin)
	if !pendingJoin && database.GetServerStore().IsClusterPrimary() {
		return
	}
	key := strings.TrimSpace(os.Getenv("CLUSTER_API_KEY"))
	raw := strings.TrimSpace(os.Getenv("CLUSTER_API_SERVER"))
	if key == "" && raw == "" {
		return
	}
	if raw == "" {
		return
	}
	if key == "" {
		util.LogError("CLUSTER_API_SERVER is set without CLUSTER_API_KEY; automated cluster join is disabled")
		return
	}
	if err := ValidateClusterAPIKey(key); err != nil {
		util.LogError("CLUSTER_API_KEY is invalid: %v", err)
		return
	}
	target, err := ValidateClusterAPIServer(raw)
	if err != nil {
		util.LogError("CLUSTER_API_SERVER is invalid: %v", err)
		return
	}
	if target.Scheme == "http" {
		util.LogWarn("CLUSTER_API_SERVER uses plain HTTP for a private or single-label host; the cluster API key will be sent without transport encryption")
	}
	// Set the gate before starting the retry loop so requests cannot reach
	// application handlers while enrollment is unresolved.
	setAutomatedJoinPending(true)
	go func() {
		defer func() {
			if ctx.Err() != nil {
				setAutomatedJoinPending(false)
			}
		}()
		delay := 5 * time.Second
		lastWarn := time.Time{}
		for {
			if pendingJoinMarkerExists(configDir) {
				requestErr := ResumePendingJoin(configDir)
				if !pendingJoinMarkerExists(configDir) {
					setAutomatedJoinPending(false)
					return
				}
				if requestErr == nil {
					requestErr = errors.New("cluster enrollment still needs Node Identity settings")
				}
				if lastWarn.IsZero() || time.Since(lastWarn) >= 5*time.Minute {
					util.LogWarn("Automated cluster join is waiting for %s: %v", target.String(), requestErr)
					lastWarn = time.Now()
				}
				if !waitAutomatedJoinRetry(ctx, delay) {
					return
				}
				if delay < 5*time.Minute {
					delay *= 2
					if delay > 5*time.Minute {
						delay = 5 * time.Minute
					}
				}
				continue
			}
			if database.GetServerStore().IsClusterPrimary() {
				setAutomatedJoinPending(false)
				return
			}
			identity, _, requestErr := identify(target.String(), key)
			if requestErr == nil && identity.InstanceID == instanceID {
				setAutomatedJoinPending(false)
				return
			}
			if requestErr == nil {
				for hops := 0; identity.Role == "member" && hops < 3; hops++ {
					if identity.PrimaryURL == "" {
						requestErr = errors.New("member identity has no primary URL")
						break
					}
					identity, _, requestErr = identify(identity.PrimaryURL, key)
					if requestErr != nil || identity.Role != "member" {
						break
					}
				}
				if requestErr == nil && identity.Role == "primary" && identity.JoinURL != "" {
					if joinErr := join(configDir, logDir, identity.JoinURL, key); joinErr == nil && !pendingJoinMarkerExists(configDir) {
						setAutomatedJoinPending(false)
						return
					} else if joinErr != nil {
						requestErr = joinErr
					} else {
						requestErr = errors.New("cluster enrollment still needs Node Identity settings")
					}
				}
			}
			if requestErr == nil {
				requestErr = errors.New("target is not a primary or this process")
			}
			if lastWarn.IsZero() || time.Since(lastWarn) >= 5*time.Minute {
				util.LogWarn("Automated cluster join is waiting for %s: %v", target.String(), requestErr)
				lastWarn = time.Now()
			}
			if !waitAutomatedJoinRetry(ctx, delay) {
				return
			}
			if delay < 5*time.Minute {
				delay *= 2
				if delay > 5*time.Minute {
					delay = 5 * time.Minute
				}
			}
		}
	}()
}

func waitAutomatedJoinRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func pendingJoinMarkerExists(configDir string) bool {
	_, err := os.Stat(filepath.Join(configDir, joinPendingName))
	return err == nil || !os.IsNotExist(err)
}

// ResumePendingJoin completes an enrollment whose operator-managed node
// identity settings were invalid or conflicted when the node first joined.
func ResumePendingJoin(configDir string) error {
	pendingPath := filepath.Join(configDir, joinPendingName)
	data, err := os.ReadFile(pendingPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	setAutomatedJoinPending(true)
	var state struct {
		JoinTokenID string `json:"join_token_id"`
	}
	if err := json.Unmarshal(data, &state); err != nil || strings.TrimSpace(state.JoinTokenID) == "" {
		return errors.New("cluster join pending state is invalid")
	}
	if err := completePendingJoin(configDir, state.JoinTokenID); err != nil {
		return err
	}
	if !pendingJoinMarkerExists(configDir) {
		setAutomatedJoinPending(false)
	}
	return nil
}

func requestClusterIdentity(baseURL, key string) (clusterIdentity, string, error) {
	target, err := ValidateClusterAPIServer(baseURL)
	if err != nil {
		return clusterIdentity{}, baseURL, err
	}
	version := "v1"
	if cfg, cfgErr := config.CurrentConfig(); cfgErr == nil && cfg != nil && cfg.GetAPIVersion() != "" {
		version = cfg.GetAPIVersion()
	}
	endpoint := strings.TrimRight(target.String(), "/") + "/api/" + version + "/server/cluster/identity"
	request, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return clusterIdentity{}, endpoint, err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if target.Scheme == "https" {
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	}
	response, err := client.Do(request)
	if err != nil {
		return clusterIdentity{}, endpoint, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return clusterIdentity{}, endpoint, fmt.Errorf("identity returned HTTP %d", response.StatusCode)
	}
	var envelope struct {
		Data clusterIdentity `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&envelope); err != nil {
		return clusterIdentity{}, endpoint, err
	}
	return envelope.Data, endpoint, nil
}
