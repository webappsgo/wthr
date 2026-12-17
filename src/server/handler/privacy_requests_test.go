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
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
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
	serverStore, err := database.OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serverStore.Close() })
	if _, err := serverStore.DB().Exec(database.ServerSchema); err != nil {
		t.Fatal(err)
	}
	serverDB := serverStore.DB()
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

func TestPrivacyRequestRoutesRejectAnonymousAndUnprotectedRequests(t *testing.T) {
	handler := NewPrivacyRequestHandler(nil)
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	tests := []struct {
		name   string
		call   func(http.ResponseWriter, *http.Request)
		method string
		path   string
		status int
	}{
		{"export page redirects anonymous user", handler.ShowExportPage, http.MethodGet, "/users/data/export", http.StatusSeeOther},
		{"status page redirects anonymous user", handler.ShowRequestStatusPage, http.MethodGet, "/users/data/requests/id", http.StatusSeeOther},
		{"request status API rejects anonymous user", handler.RequestStatusAPI, http.MethodGet, "/api/v1/users/data/requests/id", http.StatusUnauthorized},
		{"export download rejects anonymous user", handler.DownloadExport, http.MethodGet, "/users/data/exports/id", http.StatusUnauthorized},
		{"deletion cancellation API rejects anonymous user", handler.CancelDeletionAPI, http.MethodPost, "/api/v1/users/data/deletion/id/cancel", http.StatusUnauthorized},
		{"export form rejects missing CSRF proof", handler.RequestExportForm, http.MethodPost, "/users/data/export", http.StatusForbidden},
		{"deletion form rejects missing CSRF proof", handler.RequestDeletionForm, http.MethodPost, "/users/data/deletion", http.StatusForbidden},
		{"deletion cancellation form rejects missing CSRF proof", handler.CancelDeletionForm, http.MethodPost, "/users/data/deletion/id/cancel", http.StatusForbidden},
		{"capability consume rejects missing CSRF proof", handler.ConsumeStatusCapability, http.MethodPost, "/users/data/requests/id/status", http.StatusForbidden},
		{"capability page rejects missing database", handler.ShowStatusCapabilityPage, http.MethodGet, "/users/data/requests/id/status", http.StatusInternalServerError},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.path, nil)
			request = withPasskeyURLParam(request, "request_id", "id")
			request = withPasskeyURLParam(request, "export_id", "id")
			response := httptest.NewRecorder()
			test.call(response, request)
			if response.Code != test.status {
				t.Fatalf("response = %d %s, want %d", response.Code, response.Body.String(), test.status)
			}
		})
	}
}

func TestPrivacyRequestStatusRoutesRespectOwnershipAndRenderQueuedRequests(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO server_roles (id,name) VALUES (3,'user')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO users (id,username,email,password_hash) VALUES (1,'privacy-status','privacy-status@example.test','hash')`); err != nil {
		t.Fatal(err)
	}
	setGlobalTestDualDB(t, newTestServerDB(t), store.DB())
	user := &models.User{ID: 1, Username: "privacy-status", Email: "privacy-status@example.test", Role: "user"}
	handler := NewPrivacyRequestHandler(store)
	if err := handler.ensurePrivacySchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	request, _, err := handler.enqueue(context.Background(), user.ID, "session-binding", "export", time.Now().UTC(), false)
	if err != nil {
		t.Fatalf("enqueue privacy export: %v", err)
	}
	if stored, err := handler.getOwnedRequest(context.Background(), request.ID, user.ID); err != nil || stored.ID != request.ID {
		t.Fatalf("load queued request id=%q user=%d: stored=%+v err=%v", request.ID, user.ID, stored, err)
	}

	statusRequest := withPasskeyURLParam(httptest.NewRequest(http.MethodGet, "/users/data/requests/"+request.ID, nil), "request_id", request.ID)
	statusRequest.Header.Set("Accept", "application/json")
	statusRequest = withPasskeyUser(statusRequest, user)
	statusResponse := httptest.NewRecorder()
	handler.RequestStatusAPI(statusResponse, statusRequest)
	if statusResponse.Code != http.StatusOK || statusResponse.Header().Get("Cache-Control") != "no-store" || !strings.Contains(statusResponse.Body.String(), `"status": "queued"`) {
		t.Fatalf("owned request status = %d, headers=%v body=%s", statusResponse.Code, statusResponse.Header(), statusResponse.Body.String())
	}

	other := *user
	other.ID += 100
	foreignRequest := withPasskeyUser(statusRequest.Clone(statusRequest.Context()), &other)
	foreignResponse := httptest.NewRecorder()
	handler.RequestStatusAPI(foreignResponse, foreignRequest)
	if foreignResponse.Code != http.StatusNotFound {
		t.Fatalf("foreign request status = %d %s, want 404", foreignResponse.Code, foreignResponse.Body.String())
	}

	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		if name != "page/user/data_export.tmpl" {
			t.Errorf("privacy export template = %q", name)
		}
		items, ok := data["requests"].([]privacyRequest)
		if !ok || len(items) != 1 || items[0].ID != request.ID {
			t.Errorf("privacy export page requests = %#v", data["requests"])
		}
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	pageRequest := withPasskeyUser(httptest.NewRequest(http.MethodGet, "/users/data/export", nil), user)
	pageResponse := httptest.NewRecorder()
	handler.ShowExportPage(pageResponse, pageRequest)
	if pageResponse.Code != http.StatusOK || pageResponse.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("privacy export page = %d headers=%v", pageResponse.Code, pageResponse.Header())
	}
}

func TestPrivacyExportDownloadRequiresOwnedReadyExport(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO server_roles (id,name) VALUES (3,'user')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO users (id,username,email,password_hash) VALUES (1,'privacy-download','privacy-download@example.test','hash')`); err != nil {
		t.Fatal(err)
	}
	setGlobalTestDualDB(t, newTestServerDB(t), store.DB())
	user := &models.User{ID: 1, Username: "privacy-download", Email: "privacy-download@example.test", Role: "user"}
	dataDir := t.TempDir()
	pathConfig := paths.GetInstance()
	previousDataDir := pathConfig.DataDir
	pathConfig.DataDir = dataDir
	t.Cleanup(func() { pathConfig.DataDir = previousDataDir })
	previousConfig := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	root := filepath.Join(dataDir, "privacy-exports")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "export.enc")
	sealed, err := util.EncryptAtRest(cfg.Server.Security.EncryptionKey, `{"account":"owned"}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(sealed), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Unix()
	if _, err := store.DB().Exec(`INSERT INTO privacy_requests (id,user_id,kind,status,subject_ref,active_key,file_path,file_size,run_after,created_at,updated_at,finished_at) VALUES ('export-ready',1,'export','ready','subject','subject:export',?,?,?, ?,?,?)`, path, len(sealed), now, now, now, now); err != nil {
		t.Fatal(err)
	}
	handler := NewPrivacyRequestHandler(store)
	request := withPasskeyURLParam(httptest.NewRequest(http.MethodGet, "/users/data/exports/export-ready/download", nil), "export_id", "export-ready")
	request = withPasskeyUser(request, user)
	response := httptest.NewRecorder()
	handler.DownloadExport(response, request)
	if response.Code != http.StatusOK || response.Body.String() != `{"account":"owned"}` || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("owned export download = %d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}

	other := *user
	other.ID = 2
	foreignRequest := withPasskeyUser(request.Clone(request.Context()), &other)
	foreignResponse := httptest.NewRecorder()
	handler.DownloadExport(foreignResponse, foreignRequest)
	if foreignResponse.Code != http.StatusNotFound {
		t.Fatalf("foreign export download = %d %s, want 404", foreignResponse.Code, foreignResponse.Body.String())
	}
}

func TestPrivacyDeletionStatusCapabilityIsSingleUseWithNullableMetadata(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	handler := NewPrivacyRequestHandler(store)
	if err := handler.ensurePrivacySchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	capability := "single-use-status-capability"
	digest := sha256.Sum256([]byte(capability))
	now := time.Now().UTC()
	if _, err := store.DB().Exec(`INSERT INTO privacy_requests (id,kind,status,subject_ref,active_key,run_after,status_hash,status_expires_at,created_at,updated_at,finished_at) VALUES ('delete-complete','delete','completed','subject','subject:delete',?,?,?,?,?,?)`, now.Unix(), hex.EncodeToString(digest[:]), now.Add(time.Hour).Unix(), now.Unix(), now.Unix(), now.Unix()); err != nil {
		t.Fatal(err)
	}
	previousConfig := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Web.CSRF.Enabled = false
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		if name != "page/user/data_request_status_result.tmpl" {
			t.Errorf("status capability template = %q", name)
		}
		request, ok := data["request"].(privacyRequest)
		if !ok || request.ID != "delete-complete" || request.Status != "completed" || request.ExportBytes != 0 {
			t.Errorf("status capability request = %#v", data["request"])
		}
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	consume := func() *httptest.ResponseRecorder {
		form := url.Values{"capability": {capability}}
		r := httptest.NewRequest(http.MethodPost, "/users/data/requests/delete-complete/status", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r = withPasskeyURLParam(r, "request_id", "delete-complete")
		w := httptest.NewRecorder()
		handler.ConsumeStatusCapability(w, r)
		return w
	}
	if response := consume(); response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("first status capability use = %d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}
	if response := consume(); response.Code != http.StatusNotFound {
		t.Fatalf("replayed status capability = %d %s, want 404", response.Code, response.Body.String())
	}
}

func TestPrivacyDeletionCancellationConsumesReauthenticationProof(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO server_roles (id,name) VALUES (3,'user')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO users (id,username,email,password_hash) VALUES (1,'privacy-cancel','privacy-cancel@example.test','hash')`); err != nil {
		t.Fatal(err)
	}
	setGlobalTestDualDB(t, newTestServerDB(t), store.DB())
	handler := NewPrivacyRequestHandler(store)
	if err := handler.ensurePrivacySchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := store.DB().Exec(`INSERT INTO privacy_requests (id,user_id,kind,status,subject_ref,active_key,run_after,created_at,updated_at) VALUES ('delete-queued',1,'delete','queued','subject','subject:delete',?,?,?)`, now.Unix(), now.Unix(), now.Unix()); err != nil {
		t.Fatal(err)
	}
	user := &models.User{ID: 1, Username: "privacy-cancel", Email: "privacy-cancel@example.test", Role: "user"}
	session := &models.Session{ID: "privacy-cancel-session", UserID: 1}
	identity := "session:" + session.ID
	binding := sha256.Sum256([]byte(identity))
	if _, err := store.DB().Exec(`INSERT INTO privacy_reauth_proofs (id,user_id,binding_hash,verified_at,expires_at) VALUES ('cancel-proof',1,?,?,?)`, hex.EncodeToString(binding[:]), now, now.Add(privacyProofTTL)); err != nil {
		t.Fatal(err)
	}
	cancel := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/users/data/deletion/delete-queued/cancel", nil)
		r = withPasskeyURLParam(r, "request_id", "delete-queued")
		ctx := reqctx.SetValue(r.Context(), middleware.UserContextKey, user)
		ctx = reqctx.SetValue(ctx, middleware.SessionContextKey, session)
		r = r.WithContext(ctx)
		w := httptest.NewRecorder()
		handler.CancelDeletionAPI(w, r)
		return w
	}
	if response := cancel(); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "cancelled") {
		t.Fatalf("deletion cancellation = %d %s", response.Code, response.Body.String())
	}
	var status string
	if err := store.DB().QueryRow(`SELECT status FROM privacy_requests WHERE id='delete-queued'`).Scan(&status); err != nil || status != "cancelled" {
		t.Fatalf("cancelled request status = %q err=%v", status, err)
	}
	if response := cancel(); response.Code != http.StatusUnauthorized {
		t.Fatalf("replayed cancellation proof = %d %s, want 401", response.Code, response.Body.String())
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
	serverDB := newTestServerDB(t)
	setGlobalTestDualDB(t, serverDB, db)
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
	if _, err := serverDB.Exec(`INSERT INTO notification_queue (user_id,channel_type,body) VALUES (1,'email','Alice forecast')`); err != nil {
		t.Fatal(err)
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
	queued := document.Resources["notification_queue"]
	if len(queued) != 1 || queued[0]["body"] != "Alice forecast" {
		t.Fatalf("export server notification rows = %#v, want Alice's row", queued)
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
	serverDB := newTestServerDB(t)
	setGlobalTestDualDB(t, serverDB, store.DB())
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

func TestPrivacyOwnershipRegistryCoversUserOwnedSchema(t *testing.T) {
	usersStore, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = usersStore.Close() })
	if _, err := usersStore.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	serverStore, err := database.OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serverStore.Close() })
	if _, err := serverStore.DB().Exec(database.ServerSchema); err != nil {
		t.Fatal(err)
	}
	serverDB := serverStore.DB()
	setGlobalTestDualDB(t, serverDB, usersStore.DB())
	for _, source := range []struct {
		name string
		db   *sql.DB
	}{{"users", usersStore.DB()}, {"server", serverDB}} {
		rows, err := source.db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
		if err != nil {
			t.Fatal(err)
		}
		var tables []string
		for rows.Next() {
			var table string
			if err := rows.Scan(&table); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			tables = append(tables, table)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		for _, table := range tables {
			ownedColumns := make(map[string]bool)
			columns, err := source.db.Query(`PRAGMA table_info("` + strings.ReplaceAll(table, `"`, `""`) + `")`)
			if err != nil {
				t.Fatal(err)
			}
			for columns.Next() {
				var cid, notNull, primary int
				var name, dataType string
				var defaultValue interface{}
				if err := columns.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primary); err != nil {
					_ = columns.Close()
					t.Fatal(err)
				}
				if strings.EqualFold(name, "user_id") {
					ownedColumns[name] = true
				}
			}
			if err := columns.Close(); err != nil {
				t.Fatal(err)
			}
			foreignKeys, err := source.db.Query(`PRAGMA foreign_key_list("` + strings.ReplaceAll(table, `"`, `""`) + `")`)
			if err != nil {
				t.Fatal(err)
			}
			for foreignKeys.Next() {
				var id, sequence int
				var referenced, from, to, onUpdate, onDelete, match string
				if err := foreignKeys.Scan(&id, &sequence, &referenced, &from, &to, &onUpdate, &onDelete, &match); err != nil {
					_ = foreignKeys.Close()
					t.Fatal(err)
				}
				if strings.EqualFold(referenced, "users") && strings.EqualFold(to, "id") {
					ownedColumns[from] = true
				}
			}
			if err := foreignKeys.Close(); err != nil {
				t.Fatal(err)
			}
			for ownerColumn := range ownedColumns {
				registered := false
				for _, item := range privacyOwnershipRegistry {
					if item.Database == source.name && strings.EqualFold(item.Table, table) && strings.EqualFold(item.OwnerColumn, ownerColumn) && item.DeletionOperation != "" {
						if !item.Exportable && strings.TrimSpace(item.ExportExclusion) == "" {
							t.Errorf("%s.%s owner column %s has neither export coverage nor an exclusion reason", source.name, table, ownerColumn)
						}
						registered = true
						break
					}
				}
				if !registered {
					t.Errorf("%s.%s owner column %s is missing from the privacy ownership registry", source.name, table, ownerColumn)
				}
			}
		}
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
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM privacy_requests WHERE user_id=1 AND kind='export'`).Scan(&count); err != nil {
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
		if _, err := store.DB().Exec(`INSERT INTO privacy_requests (id,user_id,kind,status,subject_ref,active_key,run_after,created_at,updated_at,claimed_by,attempts) VALUES (?,?,'export','processing','subject',?,?,?,?,'worker',1)`, id, owner, "active:"+id, now.Unix(), now.Unix(), now.Unix()); err != nil {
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
	var available int64
	if err := store.DB().QueryRow(`SELECT status,error_code,run_after FROM privacy_requests WHERE id='owned'`).Scan(&status, &code, &available); err != nil {
		t.Fatal(err)
	}
	if status != "queued" || code != "processing_failed" || available != now.Add(time.Minute).Unix() {
		t.Fatalf("retry state = (%q,%q,%d), want queued/processing_failed/%s", status, code, available, now.Add(time.Minute))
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
		finished := row.readyAt.Unix()
		if row.terminal != nil {
			finished = row.terminal.(time.Time).Unix()
		}
		if _, err := store.DB().Exec(`INSERT INTO privacy_requests (id,user_id,kind,status,subject_ref,active_key,attempts,run_after,created_at,updated_at,finished_at,file_path) VALUES (?,1,'export',?,'subject',?,0,?,?,?, ?,?)`, row.id, row.status, "active:"+row.id, row.readyAt.Unix(), row.readyAt.Unix(), row.readyAt.Unix(), finished, row.path); err != nil {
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
	if err := store.DB().QueryRow(`SELECT status,file_path FROM privacy_requests WHERE id='expired-export'`).Scan(&status, &filePath); err != nil {
		t.Fatal(err)
	}
	if status != "expired" || filePath != "" {
		t.Fatalf("expired request = (%q,%q), want (expired, empty path)", status, filePath)
	}
	var count int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM privacy_requests WHERE id='old-terminal'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("terminal metadata older than 30 days was retained")
	}
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM privacy_requests WHERE id='recent-terminal'`).Scan(&count); err != nil {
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
