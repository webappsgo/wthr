package handler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	routemodels "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

const (
	privacyProofTTL        = 15 * time.Minute
	privacyJobLease        = 15 * time.Minute
	privacyExportRetention = 7 * 24 * time.Hour
	privacyMetadataKeep    = 30 * 24 * time.Hour
	privacyDeleteCooling   = 24 * time.Hour
	privacyMaxAttempts     = 3
	privacyRetryMaxDelay   = 24 * time.Hour
)

var errPrivacyReauthenticationRequired = errors.New("reauthentication required")
var errOrganizationOwnershipTransfer = errors.New("organization ownership transfer required")

type PrivacyRequestHandler struct {
	Users     *database.Store
	avatarDir string
}

type privacyRequest = routemodels.PrivacyRequest
type privacyReauthRequest = routemodels.PrivacyReauthenticateRequest
type privacySecondFactor = routemodels.PrivacySecondFactor
type privacyDeleteRequest = routemodels.PrivacyDeleteRequest

func NewPrivacyRequestHandler(users *database.Store) *PrivacyRequestHandler {
	return &PrivacyRequestHandler{Users: users}
}

func (h *PrivacyRequestHandler) avatarStorageDirectory() string {
	if h != nil && h.avatarDir != "" {
		return h.avatarDir
	}
	return filepath.Join(paths.GetDataDir(), "uploads", "avatars")
}

func (h *PrivacyRequestHandler) ensurePrivacySchema(ctx context.Context) error {
	if h == nil || h.Users == nil {
		return errors.New("user database unavailable")
	}
	return h.ensurePrivacySubjectSchema(ctx)
}

func privacyIdentity(r *http.Request) (*models.User, string, bool) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok || user == nil || user.ID <= 0 || user.Role != "user" {
		return nil, "", false
	}
	identity := ""
	if session, ok := middleware.GetCurrentSession(r); ok && session != nil && session.ID != "" {
		identity = "session:" + session.ID
	} else if header := r.Header.Get("Authorization"); strings.HasPrefix(header, "Bearer ") {
		identity = "token:" + strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	}
	if identity == "" {
		return nil, "", false
	}
	hash := sha256.Sum256([]byte(identity))
	return user, hex.EncodeToString(hash[:]), true
}

func privacyJSON(w http.ResponseWriter, r *http.Request, destination interface{}) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

func (h *PrivacyRequestHandler) Reauthenticate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	user, binding, ok := privacyIdentity(r)
	if !ok {
		RespondError(w, r, http.StatusUnauthorized, "REAUTHENTICATION_REQUIRED", "Reauthentication required")
		return
	}
	var request privacyReauthRequest
	if err := privacyJSON(w, r, &request); err != nil || strings.TrimSpace(request.Password) == "" {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "Invalid reauthentication request")
		return
	}
	if err := h.ensurePrivacySchema(r.Context()); err != nil {
		InternalError(w, r, "Reauthentication is unavailable")
		return
	}
	if !(&models.UserModel{Store: h.Users}).CheckPassword(user, request.Password) {
		privacyReauthFailure(w, r)
		return
	}
	if user.TwoFactorEnabled {
		if request.SecondFactor == nil || !h.verifyPrivacySecondFactor(r, user, binding, request.SecondFactor) {
			privacyReauthFailure(w, r)
			return
		}
	} else if request.SecondFactor != nil {
		privacyReauthFailure(w, r)
		return
	}
	now := time.Now().UTC()
	if _, err := database.ExecContext(r.Context(), h.Users, database.TimeoutWrite,
		`INSERT INTO privacy_reauth_proofs (id,user_id,binding_hash,verified_at,expires_at,used_at) VALUES (?,?,?,?,?,NULL)`,
		uuid.NewString(), user.ID, binding, now, now.Add(privacyProofTTL)); err != nil {
		InternalError(w, r, "Failed to record reauthentication")
		return
	}
	RespondSuccessData(w, r, routemodels.UserReauthenticationResponse{Verified: true, ExpiresAt: now.Add(privacyProofTTL).Format(time.RFC3339)})
}

func (h *PrivacyRequestHandler) ReauthenticatePasskeyChallenge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	user, binding, ok := privacyIdentity(r)
	if !ok || !user.TwoFactorEnabled {
		RespondError(w, r, http.StatusUnauthorized, "REAUTHENTICATION_REQUIRED", "Reauthentication required")
		return
	}
	if err := h.ensurePrivacySchema(r.Context()); err != nil {
		InternalError(w, r, "Reauthentication is unavailable")
		return
	}
	passkeys := &PasskeyHandler{DB: h.Users}
	envelope := passkeyEnvelopeFromRequest(r)
	_, rpID, err := passkeyOriginParts(envelope)
	if err != nil {
		privacyReauthFailure(w, r)
		return
	}
	originScheme := "http"
	if envelope.HTTPS {
		originScheme = "https"
	}
	origin := originScheme + "://" + envelope.Host
	wa, err := passkeys.buildWebAuthn(r)
	if err != nil {
		InternalError(w, r, "Passkey reauthentication is unavailable")
		return
	}
	waUser, err := passkeys.loadWebAuthnUser(user, rpID)
	if err != nil || len(waUser.credentials) == 0 {
		privacyReauthFailure(w, r)
		return
	}
	options, sessionData, err := wa.BeginLogin(waUser, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		InternalError(w, r, "Failed to begin passkey reauthentication")
		return
	}
	serialized, err := json.Marshal(sessionData)
	if err != nil {
		InternalError(w, r, "Failed to save passkey challenge")
		return
	}
	id := uuid.NewString()
	if _, err := database.ExecContext(r.Context(), h.Users, database.TimeoutWrite,
		`INSERT INTO webauthn_challenges (id,purpose,user_type,user_id,binding,challenge,rp_id,origin,session_data,expires_at,used_at) VALUES (?,'reauth','user',?,?,?,?,?,?,?,NULL)`,
		id, user.ID, binding, sessionData.Challenge, rpID, origin, string(serialized), time.Now().UTC().Add(5*time.Minute).Unix()); err != nil {
		InternalError(w, r, "Failed to save passkey challenge")
		return
	}
	RespondSuccessData(w, r, routemodels.UserPasskeyReauthenticationResponse{ChallengeID: id, PublicKey: options})
}

func (h *PrivacyRequestHandler) verifyPrivacySecondFactor(r *http.Request, user *models.User, binding string, factor *privacySecondFactor) bool {
	switch factor.Type {
	case "totp":
		if factor.ChallengeID != "" {
			return false
		}
		var code string
		if json.Unmarshal(factor.Proof, &code) != nil || strings.TrimSpace(code) == "" {
			return false
		}
		secret, err := models.DecryptTwoFactorSecret(user.TwoFactorSecret)
		if err != nil || secret == "" {
			return false
		}
		valid, err := util.VerifyTOTP(secret, code)
		return err == nil && valid
	case "recovery_key":
		if factor.ChallengeID != "" {
			return false
		}
		var key string
		if json.Unmarshal(factor.Proof, &key) != nil || strings.TrimSpace(key) == "" {
			return false
		}
		valid, err := (&models.RecoveryKeyModel{Store: h.Users}).VerifyAndUseRecoveryKey(int(user.ID), key)
		return err == nil && valid
	case "passkey":
		return h.verifyPrivacyPasskey(r, user, binding, factor)
	default:
		return false
	}
}

func (h *PrivacyRequestHandler) verifyPrivacyPasskey(r *http.Request, user *models.User, binding string, factor *privacySecondFactor) bool {
	if factor.ChallengeID == "" || len(factor.Proof) == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), database.TimeoutWrite)
	defer cancel()
	var stored, storedRPID, storedOrigin, storedChallenge string
	now := time.Now().UTC()
	err := database.WithTransaction(ctx, h.Users, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx,
			`SELECT session_data,rp_id,origin,challenge FROM webauthn_challenges WHERE id=? AND purpose='reauth' AND user_type='user' AND user_id=? AND binding=? AND used_at IS NULL AND expires_at>?`,
			factor.ChallengeID, user.ID, binding, now.Unix()).Scan(&stored, &storedRPID, &storedOrigin, &storedChallenge)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx,
			`UPDATE webauthn_challenges SET used_at=? WHERE id=? AND purpose='reauth' AND user_type='user' AND user_id=? AND binding=? AND used_at IS NULL AND expires_at>?`,
			now.Unix(), factor.ChallengeID, user.ID, binding, now.Unix())
		if err != nil {
			return err
		}
		updated, err := result.RowsAffected()
		if err != nil || updated != 1 {
			return errPrivacyReauthenticationRequired
		}
		return nil
	})
	if err != nil {
		return false
	}
	var sessionData webauthn.SessionData
	if json.Unmarshal([]byte(stored), &sessionData) != nil {
		return false
	}
	passkeys := &PasskeyHandler{DB: h.Users}
	envelope := passkeyEnvelopeFromRequest(r)
	_, rpID, err := passkeyOriginParts(envelope)
	if err != nil {
		return false
	}
	originScheme := "http"
	if envelope.HTTPS {
		originScheme = "https"
	}
	origin := originScheme + "://" + envelope.Host
	if subtle.ConstantTimeCompare([]byte(storedRPID), []byte(rpID)) != 1 ||
		subtle.ConstantTimeCompare([]byte(storedOrigin), []byte(origin)) != 1 ||
		subtle.ConstantTimeCompare([]byte(storedChallenge), []byte(sessionData.Challenge)) != 1 {
		return false
	}
	wa, err := passkeys.buildWebAuthn(r)
	if err != nil {
		return false
	}
	waUser, err := passkeys.loadWebAuthnUser(user, rpID)
	if err != nil {
		return false
	}
	credential, err := wa.FinishLogin(waUser, sessionData, cloneRequestWithBody(r, factor.Proof))
	if err != nil || credential == nil {
		return false
	}
	return (&models.UserPasskeyModel{Store: h.Users}).UpdateCredentialForRPID(user.ID, rpID, credential) == nil
}

func privacyReauthFailure(w http.ResponseWriter, r *http.Request) {
	RespondError(w, r, http.StatusUnauthorized, "REAUTHENTICATION_REQUIRED", "Reauthentication required")
}

func (h *PrivacyRequestHandler) consumeProofTx(ctx context.Context, tx *sql.Tx, userID int64, binding string, now time.Time) error {
	var id string
	query := `SELECT id FROM privacy_reauth_proofs WHERE user_id = ? AND binding_hash = ? AND used_at IS NULL AND expires_at > ? ORDER BY verified_at DESC LIMIT 1`
	if privacyIsMSSQL(h.Users.Dialect()) {
		query = `SELECT TOP (1) id FROM privacy_reauth_proofs WHERE user_id = ? AND binding_hash = ? AND used_at IS NULL AND expires_at > ? ORDER BY verified_at DESC`
	}
	err := tx.QueryRowContext(ctx, query, userID, binding, now.UTC()).Scan(&id)
	if err != nil {
		return errPrivacyReauthenticationRequired
	}
	result, err := tx.ExecContext(ctx, `UPDATE privacy_reauth_proofs SET used_at = ? WHERE id = ? AND used_at IS NULL AND expires_at > ?`, now.UTC(), id, now.UTC())
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		return errPrivacyReauthenticationRequired
	}
	return nil
}

func newPrivacyCapability() (string, string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	capability := base64.RawURLEncoding.EncodeToString(raw)
	digest := sha256.Sum256([]byte(capability))
	return capability, hex.EncodeToString(digest[:]), nil
}

func (h *PrivacyRequestHandler) RequestExportAPI(w http.ResponseWriter, r *http.Request) {
	h.requestAPI(w, r, "export")
}

func (h *PrivacyRequestHandler) RequestDeletionAPI(w http.ResponseWriter, r *http.Request) {
	var request privacyDeleteRequest
	if err := privacyJSON(w, r, &request); err != nil || !request.Confirm {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "Explicit confirmation is required")
		return
	}
	h.requestAPI(w, r, "delete")
}

func (h *PrivacyRequestHandler) requestAPI(w http.ResponseWriter, r *http.Request, kind string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	user, binding, ok := privacyIdentity(r)
	if !ok {
		Unauthorized(w, r, "authentication required")
		return
	}
	if err := h.ensurePrivacySchema(r.Context()); err != nil {
		InternalError(w, r, "Data requests are unavailable")
		return
	}
	request, capability, err := h.enqueue(r.Context(), user.ID, binding, kind, time.Now().UTC(), true)
	if err != nil {
		if errors.Is(err, errPrivacyReauthenticationRequired) {
			privacyReauthFailure(w, r)
			return
		}
		if errors.Is(err, errOrganizationOwnershipTransfer) {
			RespondError(w, r, http.StatusConflict, "ORG_OWNERSHIP_TRANSFER_REQUIRED", "Transfer organization ownership before deleting this account")
			return
		}
		InternalError(w, r, "Failed to create data request")
		return
	}
	if kind == "delete" {
		clearSiteDataOnAccountDelete(w)
	}
	apiPath := "/api/v1"
	if cfg := config.GetGlobalConfig(); cfg != nil {
		apiPath = cfg.GetAPIPath()
	}
	data := routemodels.PrivacyRequestAccepted{RequestID: request.ID, Status: request.Status, StatusURL: apiPath + "/users/data/requests/" + request.ID, StatusCapability: capability}
	logPrivacyEvent(r, request.SubjectID, "compliance.data_"+kind+"_requested", request.ID, request.Status, 0)
	if kind == "export" {
		if err := service.RecordMassExportRequest(r.Context(), h.Users, database.GetServerStore(), user.ID, util.TrustedGetClientIP(r)); err != nil {
			util.LogError("mass export detection failed: %v", err)
		}
	}
	writeJSON(w, http.StatusAccepted, APIResponse{OK: true, Data: data})
}

func (h *PrivacyRequestHandler) enqueue(ctx context.Context, userID int64, binding, kind string, now time.Time, useProof bool) (privacyRequest, string, error) {
	if kind != "export" && kind != "delete" {
		return privacyRequest{}, "", errors.New("unsupported request kind")
	}
	if kind == "delete" {
		if err := h.rejectOrganizationOwner(ctx, userID); err != nil {
			return privacyRequest{}, "", err
		}
	}
	id := uuid.NewString()
	availableAt := now
	if kind == "delete" {
		availableAt = now.Add(privacyDeleteCooling)
	}
	capability, capabilityHash := "", ""
	if kind == "delete" {
		var err error
		capability, capabilityHash, err = newPrivacyCapability()
		if err != nil {
			return privacyRequest{}, "", err
		}
	}
	var created privacyRequest
	err := database.WithTransaction(ctx, h.Users, func(tx *sql.Tx) error {
		if err := h.lockPrivacyUserTx(ctx, tx, userID); err != nil {
			return err
		}
		if useProof {
			if err := h.consumeProofTx(ctx, tx, userID, binding, now); err != nil {
				return errPrivacyReauthenticationRequired
			}
		}
		subjectID, err := h.ensurePrivacySubjectTx(ctx, tx, userID, now)
		if err != nil {
			return err
		}
		activeKey := subjectID + ":" + kind
		var existingID, existingStatus string
		existingQuery := `SELECT id,status FROM privacy_requests WHERE active_key = ? LIMIT 1`
		if privacyIsMSSQL(h.Users.Dialect()) {
			existingQuery = `SELECT TOP (1) id,status FROM privacy_requests WHERE active_key = ?`
		}
		err = tx.QueryRowContext(ctx, existingQuery, activeKey).Scan(&existingID, &existingStatus)
		if err == nil {
			created = privacyRequest{ID: existingID, Kind: kind, Status: existingStatus}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE privacy_requests SET active_key=? WHERE active_key=? AND status IN ('ready','completed','failed','cancelled','expired')`, activeKey+":"+id, activeKey); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO privacy_requests (id,user_id,kind,status,subject_ref,active_key,attempts,run_after,status_hash,created_at,updated_at) VALUES (?,?,?,'queued',?,?,0,?,?,?,?)`, id, userID, kind, subjectID, activeKey, availableAt.Unix(), nullStringValue(capabilityHash), now.Unix(), now.Unix())
		if err != nil {
			return err
		}
		created = privacyRequest{ID: id, Kind: kind, Status: "queued", SubjectID: subjectID, QueuedAt: now, AvailableAt: availableAt}
		return nil
	})
	if err != nil {
		return privacyRequest{}, "", err
	}
	if created.ID != id {
		capability = ""
	}
	return created, capability, nil
}

func (h *PrivacyRequestHandler) lockPrivacyUserTx(ctx context.Context, tx *sql.Tx, userID int64) error {
	query := `SELECT id FROM users WHERE id=? FOR UPDATE`
	if h.Users.IsSQLite() {
		query = `SELECT id FROM users WHERE id=?`
	} else if privacyIsMSSQL(h.Users.Dialect()) {
		query = `SELECT id FROM users WITH (UPDLOCK,HOLDLOCK) WHERE id=?`
	}
	var lockedID int64
	return tx.QueryRowContext(ctx, query, userID).Scan(&lockedID)
}

func (h *PrivacyRequestHandler) rejectOrganizationOwner(ctx context.Context, userID int64) error {
	if h.Users.IsSQLite() {
		var exists int
		if err := database.QueryRowContext(ctx, h.Users, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='orgs'`).Scan(&exists); err != nil || exists == 0 {
			return nil
		}
	}
	var count int
	err := database.QueryRowContext(ctx, h.Users, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM orgs WHERE owner_id = ?`, userID).Scan(&count)
	if err != nil {
		message := strings.ToLower(err.Error())
		if strings.Contains(message, "no such table") || strings.Contains(message, "does not exist") || strings.Contains(message, "invalid object name") {
			return nil
		}
		return err
	}
	if count > 0 {
		return errOrganizationOwnershipTransfer
	}
	return nil
}

func logPrivacyEvent(r *http.Request, subjectID, event, requestID, status string, exportBytes int64) {
	logger, err := service.NewAuditLogger(paths.GetLogDir())
	if err != nil {
		return
	}
	ip := ""
	if r != nil {
		ip = util.TrustedGetClientIP(r)
	}
	data := map[string]interface{}{"request_id": requestID, "status": status}
	if event == "compliance.data_deletion_completed" {
		data["deleted_count"] = exportBytes
	} else if strings.HasPrefix(event, "compliance.data_export_") {
		data["file_size"] = exportBytes
	}
	_ = logger.LogSuccess(event, "compliance", "user", subjectID, ip, data)
	_ = logger.Close()
}

func (h *PrivacyRequestHandler) ShowExportPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if err := h.ensurePrivacySchema(r.Context()); err != nil {
		InternalError(w, r, "Data requests are unavailable")
		return
	}
	items, err := h.listRequests(r.Context(), user.ID)
	if err != nil {
		InternalError(w, r, "Failed to load data requests")
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/user/data_export.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.your_data"), "page": "data-export", "user": user, "requests": items, "flash": TakeFlash(w, r)}))
}

func (h *PrivacyRequestHandler) RequestExportForm(w http.ResponseWriter, r *http.Request) {
	if !middleware.ValidateCSRFRequest(r) {
		RespondError(w, r, http.StatusForbidden, ErrForbidden, "CSRF validation failed")
		return
	}
	h.requestForm(w, r, "export")
}

func (h *PrivacyRequestHandler) RequestDeletionForm(w http.ResponseWriter, r *http.Request) {
	if !middleware.ValidateCSRFRequest(r) {
		RespondError(w, r, http.StatusForbidden, ErrForbidden, "CSRF validation failed")
		return
	}
	if r.FormValue("confirm") != "true" {
		BadRequest(w, r, "Explicit confirmation is required")
		return
	}
	h.requestForm(w, r, "delete")
}

func (h *PrivacyRequestHandler) requestForm(w http.ResponseWriter, r *http.Request, kind string) {
	user, binding, ok := privacyIdentity(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if err := h.ensurePrivacySchema(r.Context()); err != nil {
		InternalError(w, r, "Data requests are unavailable")
		return
	}
	if err := h.verifyFormIdentity(r, user); err != nil {
		SetFlash(w, r, "error", "Reauthentication failed. Check your password and second factor.")
		http.Redirect(w, r, "/users/data/export", http.StatusSeeOther)
		return
	}
	request, capability, err := h.enqueue(r.Context(), user.ID, binding, kind, time.Now().UTC(), false)
	if err != nil {
		if errors.Is(err, errOrganizationOwnershipTransfer) {
			SetFlash(w, r, "error", "Transfer organization ownership before requesting account deletion.")
			http.Redirect(w, r, "/users/data/export", http.StatusSeeOther)
		} else {
			InternalError(w, r, "Failed to create data request")
		}
		return
	}
	if kind == "delete" {
		clearSiteDataOnAccountDelete(w)
	}
	logPrivacyEvent(r, request.SubjectID, "compliance.data_"+kind+"_requested", request.ID, request.Status, 0)
	if kind == "export" {
		if err := service.RecordMassExportRequest(r.Context(), h.Users, database.GetServerStore(), user.ID, util.TrustedGetClientIP(r)); err != nil {
			util.LogError("mass export detection failed: %v", err)
		}
	}
	if kind == "delete" && capability != "" {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		middleware.RenderHTML(w, r, http.StatusAccepted, "page/user/data_deletion_status_once.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.deletion_request"), "request": request, "status_capability": capability}))
		return
	}
	SetFlash(w, r, "success", "Your data request has been queued")
	http.Redirect(w, r, "/users/data/export", http.StatusSeeOther)
}

func (h *PrivacyRequestHandler) verifyFormIdentity(r *http.Request, user *models.User) error {
	password := r.FormValue("password")
	if strings.TrimSpace(password) == "" || !(&models.UserModel{Store: h.Users}).CheckPassword(user, password) {
		return errPrivacyReauthenticationRequired
	}
	if !user.TwoFactorEnabled {
		if r.FormValue("totp_code") != "" || r.FormValue("recovery_key") != "" {
			return errPrivacyReauthenticationRequired
		}
		return nil
	}
	if code := strings.TrimSpace(r.FormValue("totp_code")); code != "" {
		secret, err := models.DecryptTwoFactorSecret(user.TwoFactorSecret)
		if err != nil {
			return errPrivacyReauthenticationRequired
		}
		valid, err := util.VerifyTOTP(secret, code)
		if err == nil && valid {
			return nil
		}
	}
	if key := strings.TrimSpace(r.FormValue("recovery_key")); key != "" {
		valid, err := (&models.RecoveryKeyModel{Store: h.Users}).VerifyAndUseRecoveryKey(int(user.ID), key)
		if err == nil && valid {
			return nil
		}
	}
	return errPrivacyReauthenticationRequired
}

func (h *PrivacyRequestHandler) RequestStatusAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, "authentication required")
		return
	}
	if err := h.ensurePrivacySchema(r.Context()); err != nil {
		InternalError(w, r, "Data requests are unavailable")
		return
	}
	request, err := h.getOwnedRequest(r.Context(), chi.URLParam(r, "request_id"), user.ID)
	if err != nil {
		NotFound(w, r, "data request not found")
		return
	}
	RespondSuccess(w, r, "", routemodels.PrivacyRequestStatus{RequestID: request.ID, Kind: request.Kind, Status: request.Status, QueuedAt: request.QueuedAt, AvailableAt: request.AvailableAt, ReadyAt: request.ReadyAt, ErrorCode: request.ErrorCode})
}

func (h *PrivacyRequestHandler) ShowRequestStatusPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if err := h.ensurePrivacySchema(r.Context()); err != nil {
		InternalError(w, r, "Data request status is unavailable")
		return
	}
	request, err := h.getOwnedRequest(r.Context(), chi.URLParam(r, "request_id"), user.ID)
	if err != nil {
		NotFound(w, r, "data request not found")
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/user/data_request_status_result.tmpl", PublicTemplateData(r, map[string]interface{}{
		"title": Translate(r, "user.data_status.result_title"), "request": request, "user": user,
	}))
}

func (h *PrivacyRequestHandler) DownloadExport(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, "authentication required")
		return
	}
	if err := h.ensurePrivacySchema(r.Context()); err != nil {
		InternalError(w, r, "Data requests are unavailable")
		return
	}
	var id, status, path string
	exportID := chi.URLParam(r, "export_id")
	if exportID == "" {
		exportID = chi.URLParam(r, "id")
	}
	err := database.QueryRowContext(r.Context(), h.Users, database.TimeoutSimpleSelect, `SELECT id,status,file_path FROM privacy_requests WHERE id = ? AND user_id = ? AND kind = 'export'`, exportID, user.ID).Scan(&id, &status, &path)
	if errors.Is(err, sql.ErrNoRows) {
		if detectErr := service.RecordFileAccessAnomaly(r.Context(), database.GetUsersStore(), database.GetServerStore(), util.TrustedGetClientIP(r)); detectErr != nil {
			util.LogError("export access detection failed: %v", detectErr)
		}
		NotFound(w, r, "export is not ready")
		return
	}
	if err != nil {
		InternalError(w, r, "Export is unavailable")
		return
	}
	if status != "ready" {
		NotFound(w, r, "export is not ready")
		return
	}
	root := filepath.Join(paths.GetDataDir(), "privacy-exports")
	if !privacyPathWithin(root, path) {
		if detectErr := service.RecordFileAccessAnomaly(r.Context(), database.GetUsersStore(), database.GetServerStore(), util.TrustedGetClientIP(r)); detectErr != nil {
			util.LogError("export access detection failed: %v", detectErr)
		}
		InternalError(w, r, "Export is unavailable")
		return
	}
	ciphertext, err := os.ReadFile(path)
	if err != nil {
		InternalError(w, r, "Export is unavailable")
		return
	}
	plaintext, err := util.DecryptAtRest(privacyEncryptionKey(), string(ciphertext))
	if err != nil {
		InternalError(w, r, "Export is unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="personal-data-`+id+`.json"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(plaintext))
}

func (h *PrivacyRequestHandler) CancelDeletionAPI(w http.ResponseWriter, r *http.Request) {
	h.cancelDeletion(w, r, false)
}

func (h *PrivacyRequestHandler) CancelDeletionForm(w http.ResponseWriter, r *http.Request) {
	if !middleware.ValidateCSRFRequest(r) {
		RespondError(w, r, http.StatusForbidden, ErrForbidden, "CSRF validation failed")
		return
	}
	h.cancelDeletion(w, r, true)
}

func (h *PrivacyRequestHandler) cancelDeletion(w http.ResponseWriter, r *http.Request, form bool) {
	user, binding, ok := privacyIdentity(r)
	if !ok {
		Unauthorized(w, r, "authentication required")
		return
	}
	if err := h.ensurePrivacySchema(r.Context()); err != nil {
		InternalError(w, r, "Data requests are unavailable")
		return
	}
	if form {
		if err := h.verifyFormIdentity(r, user); err != nil {
			privacyReauthFailure(w, r)
			return
		}
	}
	now := time.Now().UTC()
	err := database.WithTransaction(r.Context(), h.Users, func(tx *sql.Tx) error {
		if !form {
			if err := h.consumeProofTx(r.Context(), tx, user.ID, binding, now); err != nil {
				return errPrivacyReauthenticationRequired
			}
		}
		result, err := tx.ExecContext(r.Context(), `UPDATE privacy_requests SET status='cancelled',finished_at=?,status_expires_at=?,updated_at=? WHERE id=? AND user_id=? AND kind='delete' AND status='queued'`, now.Unix(), now.Add(privacyMetadataKeep).Unix(), now.Unix(), chi.URLParam(r, "request_id"), user.ID)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count != 1 {
			return sql.ErrNoRows
		}
		return nil
	})
	if errors.Is(err, errPrivacyReauthenticationRequired) {
		privacyReauthFailure(w, r)
		return
	}
	if err != nil {
		NotFound(w, r, "queued deletion request not found")
		return
	}
	logPrivacyEvent(r, "", "compliance.data_deletion_cancelled", chi.URLParam(r, "request_id"), "cancelled", 0)
	if form {
		SetFlash(w, r, "success", "Deletion request cancelled")
		http.Redirect(w, r, "/users/data/export", http.StatusSeeOther)
		return
	}
	RespondSuccess(w, r, "deletion request cancelled", routemodels.CanceledPrivacyRequestResponse{RequestID: chi.URLParam(r, "request_id"), Status: "cancelled"})
}

func privacyEncryptionKey() string {
	if cfg := config.GetGlobalConfig(); cfg != nil {
		return cfg.Server.Security.EncryptionKey
	}
	return ""
}

func privacyPathWithin(root, path string) bool {
	absoluteRoot, errRoot := filepath.Abs(root)
	absolutePath, errPath := filepath.Abs(path)
	if errRoot != nil || errPath != nil {
		return false
	}
	relative, err := filepath.Rel(absoluteRoot, absolutePath)
	return err == nil && relative != "." && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (h *PrivacyRequestHandler) listRequests(ctx context.Context, userID int64) ([]privacyRequest, error) {
	rows, err := database.QueryContext(ctx, h.Users, database.TimeoutSimpleSelect,
		`SELECT id,kind,status,subject_ref,created_at,run_after,finished_at,file_size,error_code FROM privacy_requests WHERE user_id = ? ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	items := make([]privacyRequest, 0)
	for rows.Next() {
		var item privacyRequest
		var createdAt, runAfter int64
		var finishedAt, exportBytes sql.NullInt64
		var errorCode sql.NullString
		if err := rows.Scan(&item.ID, &item.Kind, &item.Status, &item.SubjectID, &createdAt, &runAfter, &finishedAt, &exportBytes, &errorCode); err != nil {
			return nil, err
		}
		if exportBytes.Valid {
			item.ExportBytes = exportBytes.Int64
		}
		if errorCode.Valid {
			item.ErrorCode = errorCode.String
		}
		item.QueuedAt = time.Unix(createdAt, 0).UTC()
		item.AvailableAt = time.Unix(runAfter, 0).UTC()
		if finishedAt.Valid {
			value := time.Unix(finishedAt.Int64, 0).UTC()
			item.TerminalAt = &value
			if item.Status == "ready" {
				item.ReadyAt = &value
			}
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (h *PrivacyRequestHandler) getOwnedRequest(ctx context.Context, requestID string, userID int64) (privacyRequest, error) {
	var item privacyRequest
	var createdAt, runAfter int64
	var finishedAt, exportBytes sql.NullInt64
	var errorCode sql.NullString
	err := database.QueryRowContext(ctx, h.Users, database.TimeoutSimpleSelect,
		`SELECT id,kind,status,subject_ref,created_at,run_after,finished_at,file_size,error_code FROM privacy_requests WHERE id = ? AND user_id = ?`, requestID, userID).
		Scan(&item.ID, &item.Kind, &item.Status, &item.SubjectID, &createdAt, &runAfter, &finishedAt, &exportBytes, &errorCode)
	if err != nil {
		return privacyRequest{}, err
	}
	if exportBytes.Valid {
		item.ExportBytes = exportBytes.Int64
	}
	if errorCode.Valid {
		item.ErrorCode = errorCode.String
	}
	item.QueuedAt = time.Unix(createdAt, 0).UTC()
	item.AvailableAt = time.Unix(runAfter, 0).UTC()
	if finishedAt.Valid {
		value := time.Unix(finishedAt.Int64, 0).UTC()
		item.TerminalAt = &value
		if item.Status == "ready" {
			item.ReadyAt = &value
		}
	}
	return item, nil
}

func (h *PrivacyRequestHandler) ShowStatusCapabilityPage(w http.ResponseWriter, r *http.Request) {
	if err := h.ensurePrivacySchema(r.Context()); err != nil {
		InternalError(w, r, "Data request status is unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	middleware.RenderHTML(w, r, http.StatusOK, "page/user/data_request_status.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.deletion_request_status"), "request_id": chi.URLParam(r, "request_id")}))
}

func (h *PrivacyRequestHandler) ConsumeStatusCapability(w http.ResponseWriter, r *http.Request) {
	if !middleware.ValidateCSRFRequest(r) {
		RespondError(w, r, http.StatusForbidden, ErrForbidden, "CSRF validation failed")
		return
	}
	if err := h.ensurePrivacySchema(r.Context()); err != nil {
		InternalError(w, r, "Data request status is unavailable")
		return
	}
	capability := strings.TrimSpace(r.FormValue("capability"))
	if capability == "" {
		NotFound(w, r, "deletion status capability is invalid")
		return
	}
	digest := sha256.Sum256([]byte(capability))
	capabilityHash := hex.EncodeToString(digest[:])
	now := time.Now().UTC()
	var item privacyRequest
	err := database.WithTransaction(r.Context(), h.Users, func(tx *sql.Tx) error {
		var kind string
		var expires sql.NullInt64
		var createdAt, runAfter int64
		var finishedAt sql.NullInt64
		var exportBytes sql.NullInt64
		var errorCode sql.NullString
		var storedHash string
		err := tx.QueryRowContext(r.Context(), `SELECT kind,status,created_at,run_after,finished_at,file_size,error_code,status_hash,status_expires_at FROM privacy_requests WHERE id = ? AND status_hash IS NOT NULL AND status_used_at IS NULL`, chi.URLParam(r, "request_id")).
			Scan(&kind, &item.Status, &createdAt, &runAfter, &finishedAt, &exportBytes, &errorCode, &storedHash, &expires)
		if err != nil || kind != "delete" || item.Status != "completed" && item.Status != "failed" && item.Status != "cancelled" || !expires.Valid {
			return sql.ErrNoRows
		}
		if subtle.ConstantTimeCompare([]byte(storedHash), []byte(capabilityHash)) != 1 {
			return sql.ErrNoRows
		}
		if !time.Unix(expires.Int64, 0).After(now) {
			return sql.ErrNoRows
		}
		result, err := tx.ExecContext(r.Context(), `UPDATE privacy_requests SET status_used_at=? WHERE id = ? AND status_hash = ? AND status_used_at IS NULL`, now.Unix(), chi.URLParam(r, "request_id"), storedHash)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed != 1 {
			return sql.ErrNoRows
		}
		item.ID = chi.URLParam(r, "request_id")
		item.Kind = kind
		if exportBytes.Valid {
			item.ExportBytes = exportBytes.Int64
		}
		if errorCode.Valid {
			item.ErrorCode = errorCode.String
		}
		item.QueuedAt = time.Unix(createdAt, 0).UTC()
		item.AvailableAt = time.Unix(runAfter, 0).UTC()
		if finishedAt.Valid {
			value := time.Unix(finishedAt.Int64, 0).UTC()
			item.TerminalAt = &value
		}
		return nil
	})
	if err != nil {
		NotFound(w, r, "deletion status capability is invalid, expired, or already used")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	middleware.RenderHTML(w, r, http.StatusOK, "page/user/data_request_status_result.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.deletion_request_status"), "request": item}))
}
