package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/util"
)

func TestPrivacyExportAPIRequiresAndConsumesReauthentication(t *testing.T) {
	userStore, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatalf("open users database: %v", err)
	}
	t.Cleanup(func() { _ = userStore.Close() })
	usersDB := userStore.DB()
	if _, err := usersDB.Exec(database.UsersSchema); err != nil {
		t.Fatalf("apply users schema: %v", err)
	}
	if _, err := usersDB.Exec(`INSERT INTO server_roles (id,name) VALUES (3,'user')`); err != nil {
		t.Fatalf("seed user role: %v", err)
	}
	serverDB := newTestServerDB(t)
	setGlobalTestDualDB(t, serverDB, usersDB)
	store := userStore
	userID := seedAuthUser(t, usersDB, "privacy-export", "privacy-export@example.test", "correct horse battery staple")
	user, err := (&models.UserModel{Store: store}).GetByID(userID)
	if err != nil {
		t.Fatalf("load test user: %v", err)
	}
	session := &models.Session{ID: "privacy-export-session", UserID: int(userID)}
	requestWithIdentity := func(method, target, body string) *http.Request {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json")
		ctx := reqctx.SetValue(r.Context(), middleware.UserContextKey, user)
		ctx = reqctx.SetValue(ctx, middleware.SessionContextKey, session)
		return r.WithContext(ctx)
	}
	h := NewPrivacyRequestHandler(store)

	r := requestWithIdentity(http.MethodPost, "/api/v1/users/data/export", `{}`)
	w := httptest.NewRecorder()
	h.RequestExportAPI(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("export without proof = %d %s, want 401", w.Code, w.Body.String())
	}

	r = requestWithIdentity(http.MethodPost, "/api/v1/users/data/reauthenticate", `{"password":"wrong password"}`)
	w = httptest.NewRecorder()
	h.Reauthenticate(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong reauthentication password = %d %s, want 401", w.Code, w.Body.String())
	}

	r = requestWithIdentity(http.MethodPost, "/api/v1/users/data/reauthenticate", `{"password":"correct horse battery staple"}`)
	w = httptest.NewRecorder()
	h.Reauthenticate(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"verified": true`) {
		t.Fatalf("successful reauthentication = %d %s", w.Code, w.Body.String())
	}

	r = requestWithIdentity(http.MethodPost, "/api/v1/users/data/export", `{}`)
	w = httptest.NewRecorder()
	h.RequestExportAPI(w, r)
	if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"status": "queued"`) {
		t.Fatalf("export request after proof = %d %s", w.Code, w.Body.String())
	}
	r = requestWithIdentity(http.MethodPost, "/api/v1/users/data/export", `{}`)
	w = httptest.NewRecorder()
	h.RequestExportAPI(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("reused reauthentication proof = %d %s, want 401", w.Code, w.Body.String())
	}
}

func TestPrivacyDeletionAPIRequiresExplicitConfirmation(t *testing.T) {
	h := NewPrivacyRequestHandler(nil)
	for _, body := range []string{"", `{}`, `{"confirm":false}`, `{"confirm":true,"extra":true}`} {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/users/data/deletion", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.RequestDeletionAPI(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("deletion request %q = %d, want 400", body, w.Code)
		}
	}
}

func TestCollectPrivacyExportIncludesOnlyAccountOwnedRecords(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatalf("open users database: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := store.DB()
	if _, err := db.Exec(database.UsersSchema); err != nil {
		t.Fatalf("apply users schema: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO server_roles (id, name) VALUES (3, 'user')`); err != nil {
		t.Fatal(err)
	}
	for id, username := range map[int]string{1: "alice", 2: "bob"} {
		if _, err := db.Exec(`INSERT INTO users (id,username,email,password_hash) VALUES (?,?,?,?)`, id, username, username+"@example.test", "sensitive-password-hash"); err != nil {
			t.Fatal(err)
		}
	}
	for _, location := range []struct {
		id     int
		userID int
		name   string
	}{{1, 1, "Alice home"}, {2, 2, "Bob home"}} {
		if _, err := db.Exec(`INSERT INTO user_saved_locations (id,user_id,name,latitude,longitude) VALUES (?,?,?,?,?)`, location.id, location.userID, location.name, 1.0, 2.0); err != nil {
			t.Fatal(err)
		}
	}

	handler := NewPrivacyRequestHandler(store)
	document, err := handler.collectPrivacyExport(context.Background(), 1)
	if err != nil {
		t.Fatalf("collectPrivacyExport() error = %v", err)
	}
	if _, exists := document.Account["password_hash"]; exists {
		t.Fatal("export contains the password hash")
	}
	locations := document.Resources["user_saved_locations"]
	if len(locations) != 1 || locations[0]["name"] != "Alice home" {
		t.Fatalf("export locations = %#v, want only Alice's location", locations)
	}
}

func TestCollectPrivacyExportIncludesUploadedProfileAvatar(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO server_roles (id, name) VALUES (3, 'user')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO users (id,username,email,password_hash,avatar_type,avatar_url) VALUES (1,'alice','alice@example.test','hash','upload','/uploads/avatars/user_1_original.png')`); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "avatars")
	original, err := makeUserAvatarVariants(bytes.NewReader(validAvatarPNG(t, 64, 64)))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeUserAvatarAssets(root, 1, original); err != nil {
		t.Fatal(err)
	}
	handler := NewPrivacyRequestHandler(store)
	handler.avatarDir = root
	document, err := handler.collectPrivacyExport(context.Background(), 1)
	if err != nil {
		t.Fatalf("collectPrivacyExport: %v", err)
	}
	if len(document.ProfileAssets) != 1 {
		t.Fatalf("export profile asset count = %d, want 1", len(document.ProfileAssets))
	}
	encoded, ok := document.ProfileAssets[0]["data"].(string)
	if !ok || document.ProfileAssets[0]["encoding"] != "base64" || document.ProfileAssets[0]["content_type"] != "image/png" {
		t.Fatalf("export profile asset metadata = %#v", document.ProfileAssets[0])
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := readUserAvatarOriginal(root, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, stored) {
		t.Fatal("exported avatar bytes differ from the owner-scoped stored original")
	}
}

func TestPrivacyReauthenticationProofExpiryAndSingleUse(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO server_roles (id, name) VALUES (3, 'user')`); err != nil {
		t.Fatal(err)
	}
	handler := NewPrivacyRequestHandler(store)
	now := time.Now().UTC()
	for _, proof := range []struct {
		id      string
		userID  int64
		expires time.Time
	}{{"expired", 9, now.Add(-time.Second)}, {"fresh", 10, now.Add(time.Minute)}} {
		if _, err := store.DB().Exec(`INSERT INTO privacy_reauth_proofs (id,user_id,binding_hash,verified_at,expires_at) VALUES (?,?,?,?,?)`, proof.id, proof.userID, "session-binding", now.Add(-time.Minute), proof.expires); err != nil {
			t.Fatal(err)
		}
	}
	consume := func(userID int64, at time.Time) error {
		return database.WithTransaction(context.Background(), store, func(tx *sql.Tx) error {
			return handler.consumeProofTx(context.Background(), tx, userID, "session-binding", at)
		})
	}
	if err := consume(9, now); !errors.Is(err, errPrivacyReauthenticationRequired) {
		t.Fatalf("consume expired proof error = %v, want reauthentication required", err)
	}
	if err := consume(10, now.Add(-2*time.Minute)); err != nil {
		t.Fatalf("consume fresh proof: %v", err)
	}
	if err := consume(10, now.Add(-2*time.Minute)); !errors.Is(err, errPrivacyReauthenticationRequired) {
		t.Fatalf("replay proof error = %v, want reauthentication required", err)
	}
}

func TestPrivacyRequestQueueIsIdempotentPerOwnerAndKind(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO server_roles (id, name) VALUES (3, 'user')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO users (id,username,email,password_hash) VALUES (1,'alice','alice@example.test','hash')`); err != nil {
		t.Fatal(err)
	}
	handler := NewPrivacyRequestHandler(store)
	now := time.Now().UTC()
	for _, proofID := range []string{"proof-1", "proof-2"} {
		if _, err := store.DB().Exec(`INSERT INTO privacy_reauth_proofs (id,user_id,binding_hash,verified_at,expires_at) VALUES (?,?,?,?,?)`, proofID, 1, "session-binding", now, now.Add(privacyProofTTL)); err != nil {
			t.Fatal(err)
		}
	}
	first, _, err := handler.enqueue(context.Background(), 1, "session-binding", "export", now, true)
	if err != nil {
		t.Fatalf("first enqueue: %v", err)
	}
	second, _, err := handler.enqueue(context.Background(), 1, "session-binding", "export", now.Add(time.Second), true)
	if err != nil {
		t.Fatalf("duplicate enqueue: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("duplicate request ID = %q, want existing %q", second.ID, first.ID)
	}
	var count int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM privacy_data_requests WHERE user_id=1 AND kind='export'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("active export requests = %d, want 1", count)
	}
}

func TestPrivacyRequestOwnershipAndWorkerRetry(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, id := range []string{"owned", "other"} {
		owner := 1
		if id == "other" {
			owner = 2
		}
		if _, err := store.DB().Exec(`INSERT INTO privacy_data_requests (id,user_id,kind,status,subject_id,queued_at,available_at,claimed_by,attempts) VALUES (?,?,'export','processing','subject',?,?, 'worker',1)`, id, owner, now, now); err != nil {
			t.Fatal(err)
		}
	}
	handler := NewPrivacyRequestHandler(store)
	if _, err := handler.getOwnedRequest(context.Background(), "other", 1); err == nil {
		t.Fatal("request belonging to another user was readable")
	}
	job := privacyRequest{ID: "owned", ClaimedBy: "worker", Attempts: 1}
	if err := handler.failOrRetryPrivacyRequest(context.Background(), job, "processing_failed", now); err != nil {
		t.Fatalf("retry request: %v", err)
	}
	var status, code string
	var available string
	if err := store.DB().QueryRow(`SELECT status,error_code,available_at FROM privacy_data_requests WHERE id='owned'`).Scan(&status, &code, &available); err != nil {
		t.Fatal(err)
	}
	when, err := parsePrivacyTime(available)
	if err != nil {
		t.Fatal(err)
	}
	if status != "queued" || code != "processing_failed" || !when.Equal(now.Add(time.Minute)) {
		t.Fatalf("retry state = (%q,%q,%s), want queued/processing_failed/%s", status, code, when, now.Add(time.Minute))
	}
	if got := privacyRetryDelay(4); got != 8*time.Minute {
		t.Fatalf("privacyRetryDelay(4) = %s, want 8m", got)
	}
	if got := privacyRetryDelay(100); got != privacyRetryMaxDelay {
		t.Fatalf("privacyRetryDelay(100) = %s, want cap %s", got, privacyRetryMaxDelay)
	}
}

func TestPrivacyExportEncryptionRoundTrip(t *testing.T) {
	keyBytes := make([]byte, 32)
	for index := range keyBytes {
		keyBytes[index] = byte(index + 1)
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	plaintext := `{"format":1,"private":"alice@example.test"}`
	ciphertext, err := encryptPrivacyExport(key, plaintext)
	if err != nil {
		t.Fatal(err)
	}
	if ciphertext == plaintext || strings.Contains(ciphertext, "alice@example.test") {
		t.Fatal("encrypted export contains plaintext")
	}
	decrypted, err := util.DecryptAtRest(key, ciphertext)
	if err != nil {
		t.Fatal(err)
	}
	if decrypted != plaintext {
		t.Fatalf("decrypted export = %q, want %q", decrypted, plaintext)
	}
}

func TestPrivacyCleanupExpiresExportAndRemovesOldMetadata(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	root := filepath.Join(t.TempDir(), "privacy-exports")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	exportPath := filepath.Join(root, "expired.json.enc")
	if err := os.WriteFile(exportPath, []byte("ciphertext"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		id       string
		status   string
		readyAt  time.Time
		terminal interface{}
		path     string
	}{{"expired-export", "ready", now.Add(-privacyExportRetention - time.Second), nil, exportPath}, {"old-terminal", "failed", now.Add(-time.Hour), now.Add(-privacyMetadataKeep - time.Second), ""}, {"recent-terminal", "failed", now.Add(-time.Hour), now.Add(-time.Hour), ""}} {
		if _, err := store.DB().Exec(`INSERT INTO privacy_data_requests (id,user_id,kind,status,subject_id,queued_at,available_at,ready_at,terminal_at,claimed_by,attempts,file_path) VALUES (?,1,'export',?,'subject',?,?,?,?, '',0,?)`, row.id, row.status, row.readyAt, row.readyAt, row.readyAt, row.terminal, row.path); err != nil {
			t.Fatalf("insert request %s: %v", row.id, err)
		}
	}
	handler := NewPrivacyRequestHandler(store)
	if err := handler.cleanupPrivacyRequestsAt(context.Background(), now, root); err != nil {
		t.Fatalf("cleanupPrivacyRequestsAt: %v", err)
	}
	if _, err := os.Stat(exportPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired export file still exists or stat error unexpected: %v", err)
	}
	var status, filePath string
	if err := store.DB().QueryRow(`SELECT status,file_path FROM privacy_data_requests WHERE id='expired-export'`).Scan(&status, &filePath); err != nil {
		t.Fatal(err)
	}
	if status != "expired" || filePath != "" {
		t.Fatalf("expired request = (%q,%q), want (expired, empty path)", status, filePath)
	}
	var count int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM privacy_data_requests WHERE id='old-terminal'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("terminal metadata older than 30 days was retained")
	}
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM privacy_data_requests WHERE id='recent-terminal'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("recent terminal metadata was removed early")
	}
}

func TestPrivacySafeColumnsExcludesCredentials(t *testing.T) {
	got := privacySafeColumns([]string{"username", "email", "password_hash", "api_token", "two_factor_secret", "recovery_keys_hash", "avatar_url"})
	want := []string{"avatar_url", "email", "username"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("privacySafeColumns() = %v, want %v", got, want)
	}
}

func TestPrivacyOwnerCatalogQueriesSupportAllDatabaseDrivers(t *testing.T) {
	for _, dialect := range []string{"mysql", "mariadb", "postgres", "postgresql", "mssql", "sqlserver"} {
		query, err := privacyOwnerColumnsQuery(dialect)
		if err != nil || query == "" {
			t.Errorf("privacyOwnerColumnsQuery(%q) = (%q,%v)", dialect, query, err)
		}
	}
	mysqlQuery, _ := privacyOwnerColumnsQuery("mysql")
	if !strings.Contains(mysqlQuery, "referenced_table_name") || !strings.Contains(mysqlQuery, "referenced_column_name") {
		t.Fatal("MySQL catalog query does not use MySQL's foreign-key reference columns")
	}
	postgresQuery, _ := privacyOwnerColumnsQuery("postgres")
	if !strings.Contains(postgresQuery, "pg_constraint") || !strings.Contains(postgresQuery, "generate_subscripts") {
		t.Fatal("PostgreSQL catalog query does not map composite FK columns positionally")
	}
	mssqlQuery, _ := privacyOwnerColumnsQuery("mssql")
	if !strings.Contains(mssqlQuery, "sys.foreign_key_columns") {
		t.Fatal("SQL Server catalog query does not use its system foreign-key catalog")
	}
	if _, err := privacyOwnerColumnsQuery("unknown"); err == nil {
		t.Fatal("unknown database dialect unexpectedly produced a catalog query")
	}
}

func TestNewPrivacyCapabilityReturnsOnlyDigestForStorage(t *testing.T) {
	capability, digest, err := newPrivacyCapability()
	if err != nil {
		t.Fatal(err)
	}
	if capability == "" || len(digest) != sha256.Size*2 {
		t.Fatalf("capability or digest has invalid length: %d, %d", len(capability), len(digest))
	}
	computed := sha256.Sum256([]byte(capability))
	if digest != hex.EncodeToString(computed[:]) {
		t.Fatal("stored capability digest does not match the one-time capability")
	}
	other, _, err := newPrivacyCapability()
	if err != nil {
		t.Fatal(err)
	}
	if other == capability {
		t.Fatal("capabilities must be unique")
	}
}

func TestPrivacyPathWithin(t *testing.T) {
	root := filepath.Join("/tmp", "wthr", "privacy-exports")
	if !privacyPathWithin(root, filepath.Join(root, "request.json.enc")) {
		t.Fatal("expected child path to be within export root")
	}
	for _, path := range []string{root, filepath.Join(root, "..", "outside.enc"), root + "-other/file.enc"} {
		if privacyPathWithin(root, path) {
			t.Errorf("privacyPathWithin(%q, %q) unexpectedly returned true", root, path)
		}
	}
}
