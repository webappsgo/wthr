package cluster

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/argon2"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/secret"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

const (
	joinTokenLifetime = 15 * time.Minute
	joinTokenLockout  = 90 * 24 * time.Hour
	joinTokenPrefix   = "node_"
	joinTokenAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	joinMarkerName    = ".cluster-joined"
	joinPendingName   = ".cluster-join-pending"
	removedMarkerName = ".cluster-removed"
)

var joinTokenPattern = regexp.MustCompile(`^node_[A-Za-z0-9]{32}$`)
var joinNodeIDPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

const automatedJoinTokenID = "__cluster_api_key__"

var joinClientVersion = "unknown"

var (
	ErrJoinTokenInvalid = errors.New("join token is invalid")
	ErrJoinTokenExpired = errors.New("join token has expired")
	ErrJoinTokenUsed    = errors.New("join token has already been used")
	ErrJoinTokenLocked  = errors.New("join token is locked")
	ErrNodeRemoved      = errors.New("cluster node was removed")
)

// CreateJoinToken creates a one-time join token and stores only its SHA-256 hash.
func CreateJoinToken(ctx context.Context, db *database.Store, createdBy, hostname, label string) (string, time.Time, error) {
	if db == nil || db.IsSQLite() {
		return "", time.Time{}, errors.New("cluster joining requires a configured remote database")
	}
	var err error
	if hostname, err = normalizeJoinHostname(hostname); err != nil {
		return "", time.Time{}, err
	}
	label = strings.TrimSpace(label)
	if len([]rune(label)) > 80 {
		return "", time.Time{}, errors.New("join label must be at most 80 characters")
	}
	if err := requireSharedCache(); err != nil {
		return "", time.Time{}, err
	}
	token, err := newJoinToken()
	if err != nil {
		return "", time.Time{}, err
	}
	hash := hashJoinToken(token)
	now := time.Now().UTC()
	expires := now.Add(joinTokenLifetime)
	_, err = database.ExecContext(ctx, db, database.TimeoutWrite, `INSERT INTO cluster_join_tokens (id, token, token_hash, hostname, label, created_by, created_at, expires_at, lockout_until) VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL)`, uuid.NewString(), hash, hash, hostname, label, createdBy, dbtime.FormatSQLTimestamp(now), dbtime.FormatSQLTimestamp(expires))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("store cluster join token: %w", err)
	}
	return token, expires, nil
}

// SetJoinClientVersion supplies the application build version used in enrollment requests.
func SetJoinClientVersion(version string) {
	if strings.TrimSpace(version) != "" {
		joinClientVersion = strings.TrimSpace(version)
	}
}

func normalizeJoinHostname(hostname string) (string, error) {
	hostname = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(hostname)), ".")
	if len(hostname) == 0 || len(hostname) > 253 || strings.Contains(hostname, ":") || net.ParseIP(hostname) != nil {
		return "", errors.New("join hostname must be a valid RFC 1123 hostname")
	}
	for _, label := range strings.Split(hostname, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", errors.New("join hostname must be a valid RFC 1123 hostname")
		}
		for _, char := range label {
			switch {
			case char >= 'a' && char <= 'z', char >= '0' && char <= '9', char == '-':
			default:
				return "", errors.New("join hostname must be a valid RFC 1123 hostname")
			}
		}
	}
	return hostname, nil
}

// NormalizeJoinHostname validates and canonicalizes a requested enrollment host.
func NormalizeJoinHostname(hostname string) (string, error) {
	return normalizeJoinHostname(hostname)
}

// DefaultNodeID returns the canonical local node ID for a hostname.
func DefaultNodeID(hostname string) string {
	label := strings.ToLower(strings.Split(strings.TrimSuffix(strings.TrimSpace(hostname), "."), ".")[0])
	if joinNodeIDPattern.MatchString(label) {
		return label
	}
	data := make([]byte, 4)
	if _, err := rand.Read(data); err != nil {
		return "node-00000000"
	}
	return fmt.Sprintf("node-%08x", data)
}

// DefaultNodePublicURL builds the default HTTPS origin from the configured FQDN.
func DefaultNodePublicURL(fqdn string) string {
	fqdn = strings.TrimSpace(fqdn)
	if fqdn == "" {
		return ""
	}
	return "https://" + fqdn
}

// IsValidNodeID reports whether value matches the stable cluster node ID syntax.
func IsValidNodeID(value string) bool { return joinNodeIDPattern.MatchString(value) }

// ValidateNodePublicURL checks the public origin and requires its health endpoint to be healthy.
func ValidateNodePublicURL(ctx context.Context, rawURL string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	u, addresses, err := resolveNodePublicURL(ctx, rawURL)
	if err != nil {
		return err
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	if port != "443" {
		return errors.New("public URL must use the default HTTPS port")
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var lastErr error
		for _, address := range addresses {
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(address.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+u.Host+"/server/healthz", nil)
	if err != nil {
		return errors.New("public URL is invalid")
	}
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return errors.New("public URL health check failed")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return errors.New("public URL health check did not return HTTP 200")
	}
	var health struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&health); err != nil || health.Status != "healthy" {
		return errors.New("public URL health check did not report healthy")
	}
	return nil
}

// ValidateNodePublicURLForJoin rechecks the saved origin's public DNS before enrollment.
func ValidateNodePublicURLForJoin(ctx context.Context, rawURL string) error {
	_, _, err := resolveNodePublicURL(ctx, rawURL)
	return err
}

func resolveNodePublicURL(ctx context.Context, rawURL string) (*url.URL, []net.IP, error) {
	u, err := url.ParseRequestURI(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Hostname() == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, nil, errors.New("public URL must be an HTTPS origin without credentials, path, query, or fragment")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") || strings.EqualFold(host, "localhost") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil, nil, errors.New("public URL host must be a public DNS name")
	}
	if u.Port() != "" && u.Port() != "443" {
		return nil, nil, errors.New("public URL must use the default HTTPS port")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	resolved, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	if err != nil || len(resolved) == 0 {
		return nil, nil, errors.New("public URL host does not resolve")
	}
	addresses := make([]net.IP, 0, len(resolved))
	for _, result := range resolved {
		ip := result.IP
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
			return nil, nil, errors.New("public URL host resolves to a non-public address")
		}
		addresses = append(addresses, ip)
	}
	return u, addresses, nil
}

func newJoinToken() (string, error) {
	data := make([]byte, 32)
	if _, err := rand.Read(data); err != nil {
		return "", fmt.Errorf("generate cluster join token: %w", err)
	}
	var token strings.Builder
	token.WriteString(joinTokenPrefix)
	for _, value := range data {
		token.WriteByte(joinTokenAlphabet[int(value)%len(joinTokenAlphabet)])
	}
	return token.String(), nil
}

func hashJoinToken(token string) string {
	hash := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%x", hash[:])
}

func deriveJoinKey(token string) []byte {
	salt := sha256.Sum256([]byte("cluster_join_" + token))
	return argon2.IDKey([]byte(token), salt[:16], 3, 64*1024, 4, 32)
}

func encryptJoinPayload(plain []byte, token string) (string, error) {
	block, err := aes.NewCipher(deriveJoinKey(token))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, plain, []byte("wthr-cluster-join-v1"))
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func decryptJoinPayload(encoded, token string) ([]byte, error) {
	sealed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("invalid encrypted bootstrap field")
	}
	block, err := aes.NewCipher(deriveJoinKey(token))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize()+gcm.Overhead() {
		return nil, errors.New("encrypted bootstrap field is too short")
	}
	nonce, ciphertext := sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, []byte("wthr-cluster-join-v1"))
	if err != nil {
		return nil, errors.New("bootstrap authentication failed")
	}
	return plain, nil
}

type JoinBootstrap struct {
	Cluster struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"cluster"`
	Database   map[string]any    `json:"database"`
	Cache      map[string]any    `json:"cache"`
	Encryption map[string]string `json:"encryption"`
	Secrets    map[string]string `json:"secrets"`
	TLSFiles   map[string]string `json:"tls_files"`
	TokenID    string            `json:"token_id"`
}

type joinSecrets struct {
	Shared     map[string]any    `json:"shared"`
	AppSecrets []appSecretRecord `json:"app_secrets"`
}

type appSecretRecord struct {
	Name      string `json:"name"`
	Value     string `json:"value"`
	Version   int64  `json:"version"`
	UpdatedAt string `json:"updated_at"`
}

type joinFiles map[string]string

func buildJoinBootstrap(ctx context.Context, db *database.Store, token string) (*JoinBootstrap, error) {
	if db == nil {
		return nil, errors.New("cluster database unavailable")
	}
	if db.IsSQLite() {
		return nil, errors.New("cluster joining requires a configured remote database")
	}
	if err := requireSharedCache(); err != nil {
		return nil, err
	}
	bootstrap := &JoinBootstrap{}
	if joinTokenPattern.MatchString(token) {
		if err := database.QueryRowContext(ctx, db, database.TimeoutSimpleSelect, `SELECT id FROM cluster_join_tokens WHERE token_hash = ?`, hashJoinToken(token)).Scan(&bootstrap.TokenID); err != nil {
			return nil, err
		}
		if strings.TrimSpace(bootstrap.TokenID) == "" {
			candidate := uuid.NewString()
			if _, err := database.ExecContext(ctx, db, database.TimeoutWrite, `UPDATE cluster_join_tokens SET id = ? WHERE token_hash = ? AND (id IS NULL OR id = '')`, candidate, hashJoinToken(token)); err != nil {
				return nil, err
			}
			if err := database.QueryRowContext(ctx, db, database.TimeoutSimpleSelect, `SELECT id FROM cluster_join_tokens WHERE token_hash = ?`, hashJoinToken(token)).Scan(&bootstrap.TokenID); err != nil {
				return nil, err
			}
		}
	} else if ValidateClusterAPIKey(token) == nil {
		bootstrap.TokenID = automatedJoinTokenID
	} else {
		return nil, ErrJoinTokenInvalid
	}
	clusterID, err := getOrCreateClusterID(ctx, db)
	if err != nil {
		return nil, err
	}
	bootstrap.Cluster.ID = clusterID
	bootstrap.Cluster.Name = "wthr cluster"
	cfg, err := config.CurrentConfig()
	if err != nil {
		return nil, err
	}
	bootstrap.Database = map[string]any{
		"driver":   cfg.Server.Database.Driver,
		"host":     cfg.Server.Database.Host,
		"port":     cfg.Server.Database.Port,
		"name":     cfg.Server.Database.Name,
		"username": cfg.Server.Database.Username,
		"sslmode":  cfg.Server.Database.SSLMode,
	}
	databaseURL, _, err := config.ReadSetting("server.database.url")
	if err != nil {
		return nil, err
	}
	if text := settingText(databaseURL); text != "" {
		encoded, err := encryptJoinPayload([]byte(text), token)
		if err != nil {
			return nil, err
		}
		bootstrap.Database["url_encrypted"] = encoded
	} else if password, _, err := config.ReadSetting("server.database.password"); err != nil {
		return nil, err
	} else if text := settingText(password); text != "" {
		encoded, err := encryptJoinPayload([]byte(text), token)
		if err != nil {
			return nil, err
		}
		bootstrap.Database["password_encrypted"] = encoded
	}
	bootstrap.Cache = map[string]any{
		"type": cfg.Server.Cache.Type, "host": cfg.Server.Cache.Host, "port": cfg.Server.Cache.Port,
		"db": cfg.Server.Cache.DB, "username": cfg.Server.Cache.Username, "tls": cfg.Server.Cache.TLS,
		"tls_skip_verify": cfg.Server.Cache.TLSSkipVerify,
	}
	cacheURL, _, err := config.ReadSetting("server.cache.url")
	if err != nil {
		return nil, err
	}
	if text := settingText(cacheURL); text != "" {
		encoded, err := encryptJoinPayload([]byte(text), token)
		if err != nil {
			return nil, err
		}
		bootstrap.Cache["url_encrypted"] = encoded
	} else if password, _, err := config.ReadSetting("server.cache.password"); err != nil {
		return nil, err
	} else if text := settingText(password); text != "" {
		encoded, err := encryptJoinPayload([]byte(text), token)
		if err != nil {
			return nil, err
		}
		bootstrap.Cache["password_encrypted"] = encoded
	}
	if cfg.Server.Security.EncryptionKey != "" {
		encoded, err := encryptJoinPayload([]byte(cfg.Server.Security.EncryptionKey), token)
		if err != nil {
			return nil, err
		}
		bootstrap.Encryption = map[string]string{"key_encrypted": encoded}
	} else {
		bootstrap.Encryption = map[string]string{}
	}
	sharedSecrets, err := loadClusterSecrets(ctx, db)
	if err != nil {
		return nil, err
	}
	secretPayload := joinSecrets{Shared: sharedSecrets, AppSecrets: []appSecretRecord{}}
	rows, err := database.QueryContext(ctx, db, database.TimeoutSimpleSelect, `SELECT name, value, version, updated_at FROM app_secrets ORDER BY name`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var record appSecretRecord
		if err := rows.Scan(&record.Name, &record.Value, &record.Version, &record.UpdatedAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		secretPayload.AppSecrets = append(secretPayload.AppSecrets, record)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	requiredSecrets := map[string]bool{"installation_secret": false, "cookie_signing_key": false, "csrf_token_secret": false}
	for _, record := range secretPayload.AppSecrets {
		if _, required := requiredSecrets[record.Name]; required && record.Value != "" {
			requiredSecrets[record.Name] = true
		}
	}
	for name, present := range requiredSecrets {
		if !present {
			return nil, fmt.Errorf("required shared application secret %s is missing", name)
		}
	}
	encodedSecrets, err := json.Marshal(secretPayload)
	if err != nil {
		return nil, err
	}
	encryptedSecrets, err := encryptJoinPayload(encodedSecrets, token)
	if err != nil {
		return nil, err
	}
	bootstrap.Secrets = map[string]string{"encrypted": encryptedSecrets}
	files, fileNames, err := readConnectionTLSFiles()
	if err != nil {
		return nil, err
	}
	for field, name := range fileNames {
		if strings.HasPrefix(field, "server.database.") {
			bootstrap.Database[strings.TrimPrefix(field, "server.database.")] = name
		}
		if strings.HasPrefix(field, "server.cache.") {
			bootstrap.Cache[strings.TrimPrefix(field, "server.cache.")] = name
		}
	}
	encodedFiles, err := json.Marshal(files)
	if err != nil {
		return nil, err
	}
	encryptedFiles, err := encryptJoinPayload(encodedFiles, token)
	if err != nil {
		return nil, err
	}
	bootstrap.TLSFiles = map[string]string{"encrypted": encryptedFiles}
	return bootstrap, nil
}

func readConnectionTLSFiles() (joinFiles, map[string]string, error) {
	files := make(joinFiles)
	fileNames := make(map[string]string)
	for _, field := range []string{"server.database.ssl_ca", "server.database.ssl_cert", "server.database.ssl_key", "server.cache.tls_ca", "server.cache.tls_cert", "server.cache.tls_key"} {
		value, exists, err := config.ReadSetting(field)
		if err != nil {
			return nil, nil, err
		}
		if !exists || settingText(value) == "" {
			continue
		}
		name := filepath.Base(settingText(value))
		if name == "." || name == string(filepath.Separator) || strings.Contains(name, "..") {
			return nil, nil, fmt.Errorf("invalid connection TLS filename")
		}
		data, err := os.ReadFile(filepath.Join(config.CurrentConfigDir(), "ssl", name))
		if err != nil {
			return nil, nil, fmt.Errorf("read connection TLS file %s: %w", name, err)
		}
		if len(data) == 0 || len(data) > 2<<20 {
			return nil, nil, fmt.Errorf("invalid connection TLS file size")
		}
		encoded := base64.StdEncoding.EncodeToString(data)
		if previous, exists := files[name]; exists && previous != encoded {
			return nil, nil, fmt.Errorf("connection TLS filenames collide")
		}
		files[name] = encoded
		fileNames[field] = name
	}
	return files, fileNames, nil
}

func getOrCreateClusterID(ctx context.Context, db *database.Store) (string, error) {
	var id string
	if err := database.QueryRowContext(ctx, db, database.TimeoutSimpleSelect, `SELECT cluster_id FROM srv_config_meta WHERE id = 1`).Scan(&id); err != nil {
		return "", err
	}
	if id != "" {
		return id, nil
	}
	candidate := "cluster_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	result, err := database.ExecContext(ctx, db, database.TimeoutWrite, `UPDATE srv_config_meta SET cluster_id = ? WHERE id = 1 AND cluster_id = ''`, candidate)
	if err != nil {
		return "", err
	}
	if _, err := result.RowsAffected(); err != nil {
		return "", err
	}
	if err := database.QueryRowContext(ctx, db, database.TimeoutSimpleSelect, `SELECT cluster_id FROM srv_config_meta WHERE id = 1`).Scan(&id); err != nil {
		return "", err
	}
	return id, nil
}

func validateJoinToken(ctx context.Context, db *database.Store, token string) error {
	if !joinTokenPattern.MatchString(token) {
		return ErrJoinTokenInvalid
	}
	var expires, usedAt, lockout sql.NullString
	if err := database.QueryRowContext(ctx, db, database.TimeoutSimpleSelect, `SELECT expires_at, used_at, lockout_until FROM cluster_join_tokens WHERE token_hash = ?`, hashJoinToken(token)).Scan(&expires, &usedAt, &lockout); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrJoinTokenInvalid
		}
		return err
	}
	now := time.Now().UTC()
	if lockout.Valid {
		if expiry, ok := dbtime.ParseStoredTimestamp(lockout.String); ok && now.Before(expiry) {
			return ErrJoinTokenLocked
		}
	}
	if usedAt.Valid {
		return ErrJoinTokenUsed
	}
	if expires.Valid {
		if expiry, ok := dbtime.ParseStoredTimestamp(expires.String); ok && !now.Before(expiry) {
			return ErrJoinTokenExpired
		}
	}
	return nil
}

func validateJoinTokenHostname(ctx context.Context, db *database.Store, token, hostname string) error {
	if err := validateJoinToken(ctx, db, token); err != nil {
		return err
	}
	var bound string
	if err := database.QueryRowContext(ctx, db, database.TimeoutSimpleSelect, `SELECT hostname FROM cluster_join_tokens WHERE token_hash = ?`, hashJoinToken(token)).Scan(&bound); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrJoinTokenInvalid
		}
		return err
	}
	normalized, err := normalizeJoinHostname(hostname)
	if err != nil || !strings.EqualFold(bound, normalized) {
		return ErrJoinTokenInvalid
	}
	return nil
}

// JoinHandler serves the public, one-time authenticated cluster bootstrap endpoint.
func JoinHandler(db *database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !secureJoinRequest(r) {
			writeJoinError(w, http.StatusUpgradeRequired, "TLS_REQUIRED", "cluster enrollment requires HTTPS")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
		var request struct {
			Token    string `json:"token"`
			Version  string `json:"version"`
			Hostname string `json:"hostname"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			writeJoinError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid join request")
			return
		}
		request.Version = strings.TrimSpace(request.Version)
		hostname, err := normalizeJoinHostname(request.Hostname)
		if request.Version == "" || len(request.Version) > 64 || err != nil {
			writeJoinError(w, http.StatusBadRequest, "BAD_REQUEST", "version and a valid hostname are required")
			return
		}
		if request.Version != joinClientVersion {
			writeJoinError(w, http.StatusConflict, "VERSION_MISMATCH", "joining node must run the version of this cluster node")
			return
		}
		request.Hostname = hostname
		apiKey := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		automated := request.Token == "" && ClusterAPIKeyMatches(r.Context(), db, apiKey)
		if !automated {
			if err := validateJoinTokenHostname(r.Context(), db, request.Token, request.Hostname); err != nil {
				writeTokenFailure(w, err)
				return
			}
		}
		credential := request.Token
		if automated {
			credential = apiKey
		}
		bootstrap, err := buildJoinBootstrap(r.Context(), db, credential)
		if err != nil {
			log.Printf("cluster bootstrap payload failed")
			writeJoinError(w, http.StatusInternalServerError, "DATABASE_ERROR", "cluster bootstrap is unavailable")
			return
		}
		if automated {
			bootstrap.TokenID = automatedJoinTokenID
		} else {
			var tokenErr error
			err = db.Write(r.Context(), func(tx *sql.Tx) error {
				_, tokenErr = consumeJoinTokenTx(r.Context(), tx, request.Token, request.Hostname)
				return tokenErr
			})
			if tokenErr != nil {
				writeTokenFailure(w, tokenErr)
				return
			}
		}
		if err != nil {
			log.Printf("cluster node registration failed")
			writeJoinError(w, http.StatusInternalServerError, "DATABASE_ERROR", "cluster bootstrap is unavailable")
			return
		}
		writeJoinJSON(w, http.StatusOK, map[string]any{"ok": true, "data": bootstrap})
	}
}

func consumeJoinTokenTx(ctx context.Context, tx *sql.Tx, token, hostname string) (string, error) {
	if !joinTokenPattern.MatchString(token) {
		return "", ErrJoinTokenInvalid
	}
	normalized, err := normalizeJoinHostname(hostname)
	if err != nil {
		return "", ErrJoinTokenInvalid
	}
	hash := hashJoinToken(token)
	now := time.Now().UTC()
	result, err := tx.ExecContext(ctx, `UPDATE cluster_join_tokens SET used_at = ?, lockout_until = ? WHERE token_hash = ? AND lower(hostname) = ? AND used_at IS NULL AND expires_at > ?`, dbtime.FormatSQLTimestamp(now), dbtime.FormatSQLTimestamp(now.Add(joinTokenLockout)), hash, normalized, dbtime.FormatSQLTimestamp(now))
	if err != nil {
		return "", err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if updated == 1 {
		var id string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM cluster_join_tokens WHERE token_hash = ?`, hash).Scan(&id); err != nil {
			return "", err
		}
		return id, nil
	}
	var expires, usedAt, lockout sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT expires_at, used_at, lockout_until FROM cluster_join_tokens WHERE token_hash = ?`, hash).Scan(&expires, &usedAt, &lockout); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrJoinTokenInvalid
		}
		return "", err
	}
	if lockout.Valid {
		if expiry, ok := dbtime.ParseStoredTimestamp(lockout.String); ok && now.Before(expiry) {
			return "", ErrJoinTokenLocked
		}
	}
	if usedAt.Valid {
		return "", ErrJoinTokenUsed
	}
	if expires.Valid {
		if expiry, ok := dbtime.ParseStoredTimestamp(expires.String); ok && !now.Before(expiry) {
			return "", ErrJoinTokenExpired
		}
	}
	return "", ErrJoinTokenInvalid
}

// PrepareClusterDatabase creates cluster metadata before the first node starts
// its manager. It is used by the conversion wizard while the running process
// still has its original SQLite handles open.
func PrepareClusterDatabase(db *database.Store, nodeID, address string) error {
	manager := NewClusterManager(db, nodeID, address, true)
	if err := manager.initializeClusterTables(); err != nil {
		return err
	}
	if err := manager.initializeConfigSyncTables(); err != nil {
		return err
	}
	clusterID, err := getOrCreateClusterID(context.Background(), db)
	if err != nil {
		return err
	}
	if err := manager.writeConfigToSharedDatabase(); err != nil {
		return err
	}
	return config.WriteSetting("server.cluster.id", clusterID)
}

// LeaveCluster removes only the calling node from cluster membership and
// switches its next startup to fresh local SQLite and in-memory cache.
func LeaveCluster(ctx context.Context, db *database.Store, dataDir, configDir, nodeID string) error {
	if db == nil || db.IsSQLite() {
		return errors.New("this node is not connected to a cluster database")
	}
	tlsFiles := make(map[string]struct{})
	for _, key := range []string{"server.database.ssl_ca", "server.database.ssl_cert", "server.database.ssl_key", "server.cache.tls_ca", "server.cache.tls_cert", "server.cache.tls_key"} {
		value, _, err := config.ReadSetting(key)
		if err != nil {
			return err
		}
		if name := filepath.Base(settingText(value)); name != "." && name != string(filepath.Separator) && name != "" {
			tlsFiles[name] = struct{}{}
		}
	}
	for _, key := range []string{"server.ssl.cert", "server.ssl.key"} {
		value, _, err := config.ReadSetting(key)
		if err != nil {
			return err
		}
		delete(tlsFiles, filepath.Base(settingText(value)))
	}
	if err := RevokeNodeSecretVersions(ctx, db, nodeID); err != nil {
		return fmt.Errorf("revoke cluster secrets for removed node: %w", err)
	}
	details, err := json.Marshal(map[string]string{"node_id": nodeID})
	if err != nil {
		return fmt.Errorf("encode node removal audit details: %w", err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO audit_log (ulid, timestamp, actor_type, actor_id, action, resource_type, resource_id, details, source, status) VALUES (?, ?, 'node', ?, 'cluster.node_removed', 'node', ?, ?, 'cluster', 'success')`, uuid.NewString(), dbtime.FormatSQLTimestamp(time.Now()), nodeID, nodeID, string(details)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cluster_nodes WHERE node_id = ?`, nodeID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM server_nodes WHERE node_id = ?`, nodeID)
		return err
	}); err != nil {
		return err
	}
	if err := writeRemovedNodeMarker(configDir, nodeID); err != nil {
		return fmt.Errorf("record cluster removal: %w", err)
	}
	secret.SetDefault(nil)
	for _, key := range []string{"server.database.url", "server.database.password", "server.database.driver", "server.database.host", "server.database.port", "server.database.name", "server.database.username", "server.database.sslmode", "server.database.ssl_ca", "server.database.ssl_cert", "server.database.ssl_key", "server.cache.url", "server.cache.password", "server.cache.host", "server.cache.port", "server.cache.username", "server.cache.db", "server.cache.tls", "server.cache.tls_skip_verify", "server.cache.tls_ca", "server.cache.tls_cert", "server.cache.tls_key", "server.cluster.id", "server.cluster.node_id", "server.cluster.display_name"} {
		if err := config.DeleteSyncedSetting(key); err != nil {
			return fmt.Errorf("remove cluster setting %s: %w", key, err)
		}
	}
	for _, key := range []string{"server.security.encryption_key", "server.security.encryption_key_version"} {
		if err := config.DeleteSyncedSetting(key); err != nil {
			return fmt.Errorf("remove cluster secret %s: %w", key, err)
		}
	}
	if err := config.WriteSetting("server.database.driver", "sqlite"); err != nil {
		return err
	}
	if err := config.WriteSetting("server.cache.type", "memory"); err != nil {
		return err
	}
	if err := config.WriteSetting("server.cluster.enabled", false); err != nil {
		return err
	}
	if strings.TrimSpace(dataDir) != "" {
		if err := preserveLocalDatabases(dataDir, nodeID); err != nil {
			return err
		}
	}
	for name := range tlsFiles {
		if err := os.Remove(filepath.Join(configDir, "ssl", name)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove stale connection TLS file %s: %w", name, err)
		}
	}
	if strings.TrimSpace(configDir) != "" {
		if err := wipeSharedPGPKey(configDir); err != nil {
			return fmt.Errorf("remove shared PGP private key: %w", err)
		}
		if err := os.Remove(filepath.Join(configDir, joinMarkerName)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove cluster enrollment marker: %w", err)
		}
	}
	return nil
}

// RemovedNodeMiddleware blocks requests after this host has been removed from its cluster.
func RemovedNodeMiddleware(configDir string) func(http.Handler) http.Handler {
	marker := filepath.Join(configDir, removedMarkerName)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := os.Stat(marker); err == nil {
				writeJoinError(w, http.StatusForbidden, "NODE_REMOVED", "this node was removed from the cluster and must rejoin before serving requests")
				return
			} else if !os.IsNotExist(err) {
				writeJoinError(w, http.StatusServiceUnavailable, "NODE_STATE_UNAVAILABLE", "node enrollment state is unavailable")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CleanupRemovedNodeLocal clears cluster credentials after a node discovers
// that its membership was revoked in the shared database.
func CleanupRemovedNodeLocal(configDir, logDir, nodeID string) error {
	if err := writeRemovedNodeMarker(configDir, nodeID); err != nil {
		return fmt.Errorf("record cluster removal: %w", err)
	}
	secret.SetDefault(nil)
	shared, sharedErr := config.ReadClusterSharedSecrets()
	var cleanupErrors []error
	if sharedErr != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("read cluster-shared secrets: %w", sharedErr))
	} else {
		for key := range shared {
			if err := config.DeleteSecret(key); err != nil {
				cleanupErrors = append(cleanupErrors, fmt.Errorf("remove cluster secret %s: %w", key, err))
			}
		}
	}
	if err := config.DeleteSecret("server.security.encryption_key"); err != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("remove cluster encryption key: %w", err))
	}
	tlsFiles := make(map[string]struct{})
	for _, key := range []string{"server.database.ssl_ca", "server.database.ssl_cert", "server.database.ssl_key", "server.cache.tls_ca", "server.cache.tls_cert", "server.cache.tls_key"} {
		value, _, err := config.ReadSetting(key)
		if err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("read connection TLS setting %s: %w", key, err))
			continue
		}
		if name := filepath.Base(settingText(value)); name != "." && name != string(filepath.Separator) && name != "" {
			tlsFiles[name] = struct{}{}
		}
	}
	for _, key := range []string{
		"server.database.url", "server.database.password", "server.database.driver", "server.database.host", "server.database.port", "server.database.name", "server.database.username", "server.database.sslmode", "server.database.ssl_ca", "server.database.ssl_cert", "server.database.ssl_key",
		"server.cache.url", "server.cache.password", "server.cache.type", "server.cache.host", "server.cache.port", "server.cache.username", "server.cache.db", "server.cache.tls", "server.cache.tls_skip_verify", "server.cache.tls_ca", "server.cache.tls_cert", "server.cache.tls_key",
		"server.cluster.enabled", "server.cluster.id", "server.cluster.node_id", "server.cluster.display_name", "server.security.encryption_key", "server.security.encryption_key_version",
	} {
		if err := config.DeleteSyncedSetting(key); err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("remove cluster setting %s: %w", key, err))
		}
	}
	if err := config.WriteSetting("server.database.driver", "sqlite"); err != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("switch removed node to SQLite: %w", err))
	}
	if err := config.WriteSetting("server.cache.type", "memory"); err != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("switch removed node to local cache: %w", err))
	}
	if err := wipeSharedPGPKey(configDir); err != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("remove shared PGP private key: %w", err))
	}
	for name := range tlsFiles {
		if err := os.Remove(filepath.Join(configDir, "ssl", name)); err != nil && !os.IsNotExist(err) {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("remove connection TLS file %s: %w", name, err))
		}
	}
	audit, err := service.NewAuditLogger(logDir)
	if err != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("open local cluster audit log: %w", err))
	} else {
		logErr := audit.LogSuccess("cluster.removed_self_cleanup", "cluster", "node", nodeID, "", map[string]interface{}{"node_id": nodeID})
		closeErr := audit.Close()
		if logErr != nil {
			cleanupErrors = append(cleanupErrors, logErr)
		}
		if closeErr != nil {
			cleanupErrors = append(cleanupErrors, closeErr)
		}
	}
	return errors.Join(cleanupErrors...)
}

func wipeSharedPGPKey(configDir string) error {
	return service.WithPGPKeyOperation(nil, func() error {
		return wipeRemovedNodeFile(filepath.Join(configDir, "security", "pgp.priv.asc.enc"))
	})
}

func writeRemovedNodeMarker(configDir, nodeID string) error {
	if strings.TrimSpace(configDir) == "" {
		return errors.New("configuration directory is empty")
	}
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return err
	}
	marker := filepath.Join(configDir, removedMarkerName)
	return os.WriteFile(marker, []byte(strings.TrimSpace(nodeID)+"\n"), 0600)
}

func preserveLocalDatabases(dataDir, nodeID string) error {
	databaseDir := filepath.Join(dataDir, "db")
	archiveDir := filepath.Join(databaseDir, "removed-nodes", safeNodeArchiveName(nodeID)+"-"+time.Now().UTC().Format("20060102T150405.000000000Z"))
	if err := os.MkdirAll(archiveDir, 0700); err != nil {
		return fmt.Errorf("create local database archive: %w", err)
	}
	for _, name := range []string{"server.db", "users.db", "server.db-shm", "server.db-wal", "users.db-shm", "users.db-wal"} {
		source := filepath.Join(databaseDir, name)
		if err := os.Rename(source, filepath.Join(archiveDir, name)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("preserve local database file %s: %w", name, err)
		}
	}
	return nil
}

func safeNodeArchiveName(nodeID string) string {
	var out strings.Builder
	for _, char := range nodeID {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || strings.ContainsRune("._-", char) {
			out.WriteRune(char)
		}
	}
	if out.Len() == 0 {
		return "node"
	}
	return out.String()
}

func wipeRemovedNodeFile(path string) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	info, statErr := file.Stat()
	if statErr != nil {
		_ = file.Close()
		return statErr
	}
	zeros := make([]byte, 32*1024)
	remaining := info.Size()
	for remaining > 0 {
		chunk := int64(len(zeros))
		if remaining < chunk {
			chunk = remaining
		}
		written, writeErr := file.Write(zeros[:chunk])
		if writeErr != nil {
			_ = file.Close()
			return writeErr
		}
		if written == 0 {
			_ = file.Close()
			return io.ErrShortWrite
		}
		remaining -= int64(written)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func secureJoinRequest(r *http.Request) bool {
	if r.TLS != nil || strings.EqualFold(r.URL.Scheme, "https") {
		return true
	}
	if strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") && util.IsTrustedProxyPeer(r) {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func writeTokenFailure(w http.ResponseWriter, err error) {
	status, code, message := http.StatusUnauthorized, "TOKEN_INVALID", "join token is invalid or unavailable"
	switch err {
	case ErrJoinTokenExpired:
		code, message = "TOKEN_EXPIRED", "join token has expired"
	case ErrJoinTokenUsed:
		code, message = "TOKEN_USED", "join token has already been used"
	case ErrJoinTokenLocked:
		code, message = "TOKEN_LOCKED", "join token is locked"
	case ErrJoinTokenInvalid: // Keep the generic invalid response.
	default:
		status, code, message = http.StatusInternalServerError, "DATABASE_ERROR", "cluster bootstrap is unavailable"
		log.Printf("cluster join token validation failed: %v", err)
	}
	writeJoinError(w, status, code, message)
}

func writeJoinError(w http.ResponseWriter, status int, code, message string) {
	writeJoinJSON(w, status, map[string]any{"ok": false, "error": code, "message": message})
}

func writeJoinJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func requireSharedCache() error {
	cfg, err := config.CurrentConfig()
	if err != nil {
		return err
	}
	cacheType := strings.ToLower(strings.TrimSpace(cfg.Server.Cache.Type))
	if cacheType != "valkey" && cacheType != "redis" {
		return errors.New("cluster mode requires a shared Valkey or Redis cache")
	}
	return nil
}

// JoinFromEnvironment performs first-start cluster enrollment before server.yml
// is generated or the application opens its databases.
func JoinFromEnvironment(configDir, logDir string) error {
	pendingPath := filepath.Join(configDir, joinPendingName)
	if pending, err := os.ReadFile(pendingPath); err == nil {
		var state struct {
			JoinTokenID string `json:"join_token_id"`
		}
		if err := json.Unmarshal(pending, &state); err != nil || strings.TrimSpace(state.JoinTokenID) == "" {
			return errors.New("cluster join pending state is invalid")
		}
		return completePendingJoin(configDir, state.JoinTokenID)
	} else if !os.IsNotExist(err) {
		return err
	}
	endpoint := strings.TrimSpace(os.Getenv("CLUSTER_JOIN_URL"))
	token := strings.TrimSpace(os.Getenv("CLUSTER_JOIN_TOKEN"))
	if endpoint == "" && token == "" {
		return nil
	}
	if endpoint == "" || !joinTokenPattern.MatchString(token) {
		return errors.New("cluster join requires CLUSTER_JOIN_URL and a valid CLUSTER_JOIN_TOKEN")
	}
	return JoinFromDetails(configDir, logDir, endpoint, token)
}

// JoinFromDetails enrolls this node using values supplied by an authenticated
// setup form. The token is never included in an error or log message.
func JoinFromDetails(configDir, logDir, endpoint, token string) error {
	pendingPath := filepath.Join(configDir, joinPendingName)
	endpoint = strings.TrimSpace(endpoint)
	token = strings.TrimSpace(token)
	apiKey := ValidateClusterAPIKey(token) == nil
	if endpoint == "" || (!apiKey && !joinTokenPattern.MatchString(token)) {
		return errors.New("cluster join requires a valid endpoint and token")
	}
	parsedEndpoint, err := url.ParseRequestURI(endpoint)
	if err != nil || parsedEndpoint.Host == "" || parsedEndpoint.User != nil || parsedEndpoint.Fragment != "" || (parsedEndpoint.Scheme != "https" && parsedEndpoint.Scheme != "http") {
		return errors.New("cluster join URL is invalid")
	}
	if parsedEndpoint.Scheme == "http" {
		host := parsedEndpoint.Hostname()
		if !isPrivateClusterHost(host) {
			return errors.New("cluster join URL must use HTTPS")
		}
	}
	marker := filepath.Join(configDir, joinMarkerName)
	if _, err := os.Stat(marker); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	hostname, err := os.Hostname()
	if err != nil {
		return errors.New("joining node hostname is unavailable")
	}
	hostname, err = normalizeJoinHostname(hostname)
	if err != nil {
		return fmt.Errorf("joining node hostname is invalid: %w", err)
	}
	bodyToken := token
	if apiKey {
		bodyToken = ""
	}
	body, err := json.Marshal(map[string]string{"token": bodyToken, "version": joinClientVersion, "hostname": hostname})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid cluster join URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if apiKey {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{
		Timeout: 45 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	client = service.NewOutboundHTTPClientWithFallback(ctx, client.Timeout, client)
	response, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("connect to cluster join endpoint: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 20<<20))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("cluster join endpoint returned status %d", response.StatusCode)
	}
	var envelope struct {
		OK   bool          `json:"ok"`
		Data JoinBootstrap `json:"data"`
	}
	if err := json.Unmarshal(responseBody, &envelope); err != nil || !envelope.OK {
		return errors.New("cluster join endpoint returned an invalid bootstrap response")
	}
	if strings.TrimSpace(envelope.Data.TokenID) == "" {
		return errors.New("cluster join endpoint omitted the consumed token row ID")
	}
	if err := installJoinBootstrap(configDir, logDir, envelope.Data, token); err != nil {
		return err
	}
	if err := writePendingJoin(pendingPath, envelope.Data.TokenID); err != nil {
		return err
	}
	return completePendingJoin(configDir, envelope.Data.TokenID)
}

func writePendingJoin(path, tokenID string) error {
	data, err := json.Marshal(map[string]string{"join_token_id": tokenID})
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("record pending cluster enrollment: %w", err)
	}
	if _, err := file.Write(append(data, '\n')); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func completePendingJoin(configDir, tokenID string) error {
	cfg, err := config.LoadConfig()
	if err != nil {
		return fmt.Errorf("load joining node configuration: %w", err)
	}
	identity, hostname, err := localJoinIdentity(cfg)
	if err != nil {
		return err
	}
	if strings.TrimSpace(cfg.Server.Cluster.NodeID) == "" {
		if err := config.WriteSetting("server.cluster.node_id", identity.ID); err != nil {
			return fmt.Errorf("persist default node ID: %w", err)
		}
	}
	if strings.TrimSpace(cfg.Server.Cluster.DisplayName) == "" {
		if err := config.WriteSetting("server.cluster.display_name", identity.DisplayName); err != nil {
			return fmt.Errorf("persist default node display name: %w", err)
		}
	}
	pendingPath := filepath.Join(configDir, joinPendingName)
	if !identity.PublicURLExplicit {
		message := "save a valid server.cluster.public_url in Node Identity settings before enrollment can finish"
		log.Printf("cluster join pending: %s", message)
		if err := updatePendingJoinMessage(pendingPath, tokenID, message); err != nil {
			return err
		}
		if writeErr := config.WriteSetting("server.cluster.enabled", false); writeErr != nil {
			return fmt.Errorf("disable cluster membership while join is pending: %w", writeErr)
		}
		return nil
	}
	if err := ValidateNodePublicURLForJoin(context.Background(), identity.PublicURL); err != nil {
		message := fmt.Sprintf("save a valid server.cluster.public_url in /server/%s/nodes/settings: %v", cfg.Server.AdminPath, err)
		log.Printf("cluster join pending: %s", message)
		if updateErr := updatePendingJoinMessage(pendingPath, tokenID, message); updateErr != nil {
			return updateErr
		}
		if writeErr := config.WriteSetting("server.cluster.enabled", false); writeErr != nil {
			return fmt.Errorf("disable cluster membership while join is pending: %w", writeErr)
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	remote, err := database.OpenConfiguredServer(cfg.Server.Database.Driver, cfg.Server.Database.URL, cfg.Server.Database.Host, cfg.Server.Database.Port, cfg.Server.Database.Name, cfg.Server.Database.Username, cfg.Server.Database.Password, cfg.Server.Database.SSLMode)
	if err != nil {
		return fmt.Errorf("open shared database to finish cluster enrollment: %w", err)
	}
	defer func() { _ = remote.Close() }()
	if err := remote.PingContext(ctx); err != nil {
		return fmt.Errorf("connect to shared database to finish cluster enrollment: %w", err)
	}
	store := database.NewStore(remote)
	if err := store.Write(ctx, func(tx *sql.Tx) error {
		return finalizeJoinedNodeTx(ctx, tx, tokenID, identity, hostname, joinClientVersion)
	}); err != nil {
		if errors.Is(err, ErrJoinNodeIDConflict) {
			message := fmt.Sprintf("409 CONFLICT: node ID %q is already present; choose another ID in Node Identity settings before retrying", identity.ID)
			log.Printf("cluster join pending: %s", message)
			if updateErr := updatePendingJoinMessage(pendingPath, tokenID, message); updateErr != nil {
				return updateErr
			}
			if writeErr := config.WriteSetting("server.cluster.enabled", false); writeErr != nil {
				return fmt.Errorf("disable cluster membership while join is pending: %w", writeErr)
			}
			return nil
		}
		return fmt.Errorf("register joining node in shared database: %w", err)
	}
	if err := config.WriteSetting("server.cluster.enabled", true); err != nil {
		return fmt.Errorf("enable cluster membership after enrollment: %w", err)
	}
	marker := filepath.Join(configDir, joinMarkerName)
	if err := os.WriteFile(marker, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		return fmt.Errorf("record cluster enrollment: %w", err)
	}
	if err := os.Remove(filepath.Join(configDir, joinPendingName)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("clear pending cluster enrollment: %w", err)
	}
	if err := os.Remove(filepath.Join(configDir, removedMarkerName)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("clear removed-node enrollment marker: %w", err)
	}
	return nil
}

type joinNodeIdentity struct {
	ID                string
	DisplayName       string
	PublicURL         string
	PublicURLExplicit bool
}

func localJoinIdentity(cfg *config.AppConfig) (joinNodeIdentity, string, error) {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		return joinNodeIdentity{}, "", errors.New("joining node hostname is unavailable")
	}
	identity := joinNodeIdentity{ID: strings.TrimSpace(cfg.Server.Cluster.NodeID), DisplayName: strings.TrimSpace(cfg.Server.Cluster.DisplayName), PublicURL: strings.TrimSpace(cfg.Server.Cluster.PublicURL), PublicURLExplicit: strings.TrimSpace(cfg.Server.Cluster.PublicURL) != ""}
	if identity.ID == "" {
		identity.ID = DefaultNodeID(hostname)
	}
	if identity.DisplayName == "" {
		identity.DisplayName = hostname
		if len([]rune(identity.DisplayName)) > 80 {
			identity.DisplayName = string([]rune(identity.DisplayName)[:80])
		}
	}
	if identity.PublicURL == "" && strings.TrimSpace(cfg.Server.FQDN) != "" {
		identity.PublicURL = DefaultNodePublicURL(cfg.Server.FQDN)
	}
	if !joinNodeIDPattern.MatchString(identity.ID) {
		return joinNodeIdentity{}, "", errors.New("server.cluster.node_id is invalid")
	}
	return identity, hostname, nil
}

func updatePendingJoinMessage(path, tokenID, message string) error {
	data, err := json.Marshal(map[string]string{"join_token_id": tokenID, "message": message})
	if err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, append(data, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		return err
	}
	return nil
}

var ErrJoinNodeIDConflict = errors.New("cluster node ID already exists")

func registerJoinedNodeTx(ctx context.Context, tx *sql.Tx, identity joinNodeIdentity, hostname, version string) error {
	var existing string
	if err := tx.QueryRowContext(ctx, `SELECT node_id FROM server_nodes WHERE id = ?`, identity.ID).Scan(&existing); err == nil {
		return ErrJoinNodeIDConflict
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	joined := dbtime.FormatSQLTimestamp(time.Now().UTC())
	_, err := tx.ExecContext(ctx, `INSERT INTO server_nodes (id, node_id, hostname, display_name, public_url, status, last_heartbeat, created_at, joined_at, version) VALUES (?, ?, ?, ?, ?, 'healthy', ?, ?, ?, ?)`, identity.ID, identity.ID, hostname, identity.DisplayName, identity.PublicURL, joined, joined, joined, version)
	if err != nil && (strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "duplicate")) {
		return ErrJoinNodeIDConflict
	}
	return err
}

func finalizeJoinedNodeTx(ctx context.Context, tx *sql.Tx, tokenID string, identity joinNodeIdentity, hostname, version string) error {
	if tokenID == automatedJoinTokenID {
		return registerJoinedNodeTx(ctx, tx, identity, hostname, version)
	}
	var usedBy sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT used_by FROM cluster_join_tokens WHERE id = ? AND used_at IS NOT NULL`, tokenID).Scan(&usedBy); err != nil {
		return err
	}
	if usedBy.Valid {
		if usedBy.String == identity.ID {
			return nil
		}
		return ErrJoinTokenUsed
	}
	if err := registerJoinedNodeTx(ctx, tx, identity, hostname, version); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE cluster_join_tokens SET used_by = ? WHERE id = ? AND used_at IS NOT NULL AND used_by IS NULL`, identity.ID, tokenID)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated != 1 {
		return ErrJoinTokenUsed
	}
	return nil
}

func installJoinBootstrap(configDir, logDir string, bootstrap JoinBootstrap, token string) error {
	replaced := make(map[string]struct{})
	for _, key := range []string{"driver", "host", "port", "name", "username", "sslmode"} {
		if value, ok := bootstrap.Database[key]; ok {
			if err := config.WriteSetting("server.database."+key, value); err != nil {
				return err
			}
		}
	}
	if encoded := stringValue(bootstrap.Database["url_encrypted"]); encoded != "" {
		plain, err := decryptJoinPayload(encoded, token)
		if err != nil {
			return err
		}
		if err := config.WriteSetting("server.database.url", string(plain)); err != nil {
			return err
		}
		replaced["server.database.url"] = struct{}{}
	} else if encoded := stringValue(bootstrap.Database["password_encrypted"]); encoded != "" {
		plain, err := decryptJoinPayload(encoded, token)
		if err != nil {
			return err
		}
		if err := config.WriteSecretValue("server.database.password", string(plain)); err != nil {
			return err
		}
		replaced["server.database.password"] = struct{}{}
	}
	for _, key := range []string{"type", "host", "port", "db", "username", "tls", "tls_skip_verify"} {
		if value, ok := bootstrap.Cache[key]; ok {
			if err := config.WriteSetting("server.cache."+key, value); err != nil {
				return err
			}
		}
	}
	if encoded := stringValue(bootstrap.Cache["url_encrypted"]); encoded != "" {
		plain, err := decryptJoinPayload(encoded, token)
		if err != nil {
			return err
		}
		if err := config.WriteSetting("server.cache.url", string(plain)); err != nil {
			return err
		}
		replaced["server.cache.url"] = struct{}{}
	} else if encoded := stringValue(bootstrap.Cache["password_encrypted"]); encoded != "" {
		plain, err := decryptJoinPayload(encoded, token)
		if err != nil {
			return err
		}
		if err := config.WriteSecretValue("server.cache.password", string(plain)); err != nil {
			return err
		}
		replaced["server.cache.password"] = struct{}{}
	}
	if encoded := bootstrap.Encryption["key_encrypted"]; encoded != "" {
		plain, err := decryptJoinPayload(encoded, token)
		if err != nil {
			return err
		}
		if err := config.WriteSecretValue("server.security.encryption_key", string(plain)); err != nil {
			return err
		}
		replaced["server.security.encryption_key"] = struct{}{}
	}
	if encoded := bootstrap.Secrets["encrypted"]; encoded != "" {
		plain, err := decryptJoinPayload(encoded, token)
		if err != nil {
			return err
		}
		var values joinSecrets
		if err := json.Unmarshal(plain, &values); err != nil {
			return err
		}
		if len(values.AppSecrets) == 0 {
			return errors.New("cluster bootstrap is missing shared application secrets")
		}
		// These records are already authoritative in the shared SQL database the
		// joining node will open next; never generate or overwrite node-local copies.
		if err := config.WriteClusterSharedSecrets(values.Shared); err != nil {
			return err
		}
		for key := range values.Shared {
			replaced[key] = struct{}{}
		}
	}
	if encoded := bootstrap.TLSFiles["encrypted"]; encoded != "" {
		plain, err := decryptJoinPayload(encoded, token)
		if err != nil {
			return err
		}
		var files joinFiles
		if err := json.Unmarshal(plain, &files); err != nil {
			return err
		}
		sslDir := filepath.Join(configDir, "ssl")
		if err := os.MkdirAll(sslDir, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(sslDir, 0o700); err != nil {
			return err
		}
		for name, encodedData := range files {
			if filepath.Base(name) != name || strings.Contains(name, "..") || strings.HasPrefix(name, ".") {
				return errors.New("invalid TLS filename in cluster bootstrap")
			}
			data, err := base64.StdEncoding.DecodeString(encodedData)
			if err != nil || len(data) > 2<<20 {
				return errors.New("invalid TLS data in cluster bootstrap")
			}
			if err := config.WritePrivateFile(filepath.Join(sslDir, name), data); err != nil {
				return err
			}
		}
		for key, value := range bootstrap.Database {
			if strings.HasSuffix(key, "ssl_ca") || strings.HasSuffix(key, "ssl_cert") || strings.HasSuffix(key, "ssl_key") {
				if err := config.WriteSetting("server.database."+key, value); err != nil {
					return err
				}
			}
		}
		for key, value := range bootstrap.Cache {
			if strings.HasSuffix(key, "tls_ca") || strings.HasSuffix(key, "tls_cert") || strings.HasSuffix(key, "tls_key") {
				if err := config.WriteSetting("server.cache."+key, value); err != nil {
					return err
				}
			}
		}
	}
	if err := config.WriteSetting("server.cluster.enabled", true); err != nil {
		return err
	}
	if err := config.WriteSetting("server.cluster.id", bootstrap.Cluster.ID); err != nil {
		return err
	}
	if err := logSecretReplacementAudit(logDir, replaced); err != nil {
		return err
	}
	return nil
}

func logSecretReplacementAudit(logDir string, keys map[string]struct{}) error {
	if len(keys) == 0 {
		return nil
	}
	logger, err := service.NewAuditLogger(logDir)
	if err != nil {
		return err
	}
	defer func() { _ = logger.Close() }()
	for key := range keys {
		if err := logger.Log(service.AuditEvent{Event: "config.secret_replaced", Category: "configuration", Severity: "info", Actor: service.Actor{Type: "system", ID: "cluster_join"}, Details: map[string]any{"key": key}, Result: "success"}); err != nil {
			return err
		}
	}
	return nil
}

func stringValue(value any) string { text, _ := value.(string); return text }

func settingText(value any) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}
