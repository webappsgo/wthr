package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"

	"github.com/go-chi/chi/v5"
	"github.com/oklog/ulid/v2"
)

// logAdminPasskeyAudit writes an admin.passkey_added or admin.passkey_removed
// event to audit_log (server.db). Errors are non-fatal — the passkey
// operation has already completed; logging failure must not roll it back.
func logAdminPasskeyAudit(db *database.Store, action string, adminID int64, passkeyID, passkeyName, clientIP, userAgent string) {
	auditDetails := map[string]string{"name": passkeyName}
	if action == "admin.passkey_renamed" {
		parts := strings.SplitN(passkeyName, " -> ", 2)
		if len(parts) == 2 {
			auditDetails = map[string]string{"old_name": parts[0], "new_name": parts[1], "passkey_id": passkeyID, "actor": fmt.Sprintf("%d", adminID)}
		}
	}
	details, _ := json.Marshal(auditDetails)

	// timestamp is bound explicitly rather than left to the column's
	// DEFAULT CURRENT_TIMESTAMP. The default is an implicit producer no
	// application-side discipline reaches: on PostgreSQL and MySQL it renders
	// in the server's own zone and type, which would leave this one column
	// holding two layouts that no ORDER BY or range comparison can reconcile.
	// The other two writers of audit_log (src/server/middleware/audit.go
	// and src/scheduler/scheduler.go) already bind canonical UTC text.
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `
		INSERT INTO audit_log
			(ulid, timestamp, actor_type, actor_id, action, resource_type, resource_id, details, ip_address, user_agent, status)
		VALUES (?, ?, 'admin', ?, ?, 'admin_passkey', ?, ?, ?, ?, 'success')
	`,
		ulid.Make().String(),
		dbtime.FormatSQLTimestamp(time.Now()),
		fmt.Sprintf("%d", adminID),
		action,
		passkeyID,
		string(details),
		clientIP,
		userAgent,
	)
	if err != nil {
		// Non-fatal: the passkey operation already completed. The audit trail
		// still must not lose the failure silently, so record it with context.
		log.Printf("audit log write failed: action=%s admin_id=%d passkey_id=%s error=%v", action, adminID, passkeyID, err)
	}
}

// AdminPasskeyHandler hosts the chi REST routes for admin-side WebAuthn
// passkey management (registration, listing, and deletion).
type AdminPasskeyHandler struct {
	// DB is the users.db handle holding admins and passkeys (AI.md requirements)
	DB *database.Store
	// AuditDB is the server.db handle holding audit_log; nil falls back to DB
	AuditDB *database.Store
}

// NewAdminPasskeyHandler builds the handler around the users.db handle and
// takes the audit_log handle from the process-global server database.
func NewAdminPasskeyHandler(usersDB *database.Store) *AdminPasskeyHandler {
	return &AdminPasskeyHandler{DB: usersDB, AuditDB: database.GetServerStore()}
}

// auditDB returns the database audit rows are written to.
func (h *AdminPasskeyHandler) auditDB() *database.Store {
	if h.AuditDB != nil {
		return h.AuditDB
	}
	return h.DB
}

func (h *AdminPasskeyHandler) loadAdminFromContext(r *http.Request) (*models.Admin, bool) {
	value, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		return nil, false
	}

	var adminID int64
	switch v := value.(type) {
	case int:
		if v <= 0 {
			return nil, false
		}
		adminID = int64(v)
	case int64:
		if v <= 0 {
			return nil, false
		}
		adminID = v
	default:
		return nil, false
	}

	adminModel := &models.AdminModel{Store: h.DB}
	admin, err := adminModel.GetByID(adminID)
	if err != nil || admin == nil {
		return nil, false
	}
	return admin, true
}

func adminPasskeyEnvelope(r *http.Request) PasskeyEnvelope {
	return passkeyEnvelopeFromRequest(r)
}

// ListPasskeys handles GET /api/{api_version}/server/{admin_path}/{admin_username}/profile/security/passkeys.
func (h *AdminPasskeyHandler) ListPasskeys(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.loadAdminFromContext(r)
	if !ok {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.not_authenticated")
		return
	}

	summaries, err := ListAdminPasskeys(h.DB, admin.ID)
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_load_passkeys")
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":       true,
		"passkeys": summaries,
	})
}

// adminPasskeyRegistrationStartRequest mirrors passkeyRegistrationStartRequest
// (user-side) — admins also need to confirm their password before
// registering a new passkey.
type adminPasskeyRegistrationStartRequest struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

// RegisterPasskey handles POST /api/{api_version}/server/{admin_path}/{admin_username}/profile/security/passkeys.
// Two-phase: a request body without `response` starts the ceremony and
// returns the WebAuthn options; a request body with `response` finishes it.
func (h *AdminPasskeyHandler) RegisterPasskey(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.loadAdminFromContext(r)
	if !ok {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.not_authenticated")
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
		return
	}
	registrationName := ""
	if strings.HasSuffix(r.URL.Path, "/passkey/register") {
		var request struct {
			ChallengeID string          `json:"challenge_id"`
			Credential  json.RawMessage `json:"credential"`
			Name        string          `json:"name"`
		}
		if json.Unmarshal(body, &request) != nil || request.ChallengeID == "" || len(request.Credential) == 0 {
			writeTranslatedAPIError(w, r, http.StatusBadRequest, "")
			return
		}
		registrationName = request.Name
		var payload map[string]json.RawMessage
		if json.Unmarshal(request.Credential, &payload) != nil {
			writeTranslatedAPIError(w, r, http.StatusBadRequest, "")
			return
		}
		challenge, _ := json.Marshal(request.ChallengeID)
		payload["ceremony_token"] = challenge
		body, err = json.Marshal(payload)
		if err != nil {
			writeTranslatedAPIError(w, r, http.StatusBadRequest, "")
			return
		}
	}

	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
		return
	}

	if _, hasResponse := envelope["response"]; hasResponse {
		// Finish: caller must include the ceremony_token they were given.
		var finish struct {
			CeremonyToken string `json:"ceremony_token"`
		}
		if err := json.Unmarshal(body, &finish); err != nil {
			writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
			return
		}
		if strings.TrimSpace(finish.CeremonyToken) == "" {
			writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.ceremony_token_required")
			return
		}

		result, err := FinishAdminPasskeyRegistrationToken(h.DB, admin, adminPasskeyEnvelope(r), finish.CeremonyToken, body)
		if err != nil {
			writePasskeyError(w, r, http.StatusBadRequest, err)
			return
		}
		if registrationName != "" {
			updated, renameErr := (&models.AdminPasskeyModel{Store: h.DB}).RenameByPublicID(admin.ID, result.Passkey.ID, registrationName)
			if renameErr != nil {
				writeTranslatedAPIError(w, r, http.StatusUnprocessableEntity, "errors.server.invalid_passkey_name")
				return
			}
			result.Passkey = summarizeAdminPasskey(updated)
		}

		// Audit: admin.passkey_added per AI.md requirements shape.
		logAdminPasskeyAudit(h.auditDB(), "admin.passkey_added", admin.ID, result.Passkey.ID,
			result.Passkey.Name, util.TrustedGetClientIP(r), r.UserAgent())

		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok": true, "message": Translate(r, "success.passkey.registered"), "passkey": result.Passkey,
			"recovery_keys": result.RecoveryKeys, "acknowledgement_id": result.AcknowledgementID, "status": "pending_ack",
		})
		return
	}

	// Begin: parse start request, verify password, return options + token.
	var req adminPasskeyRegistrationStartRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
		return
	}

	result, err := BeginAdminPasskeyRegistrationToken(h.DB, admin, adminPasskeyEnvelope(r), req.Name, req.Password)
	if err != nil {
		// Map password-related errors to 401 to match the user-side handler.
		status := http.StatusBadRequest
		if errors.Is(err, ErrPasskeyInvalidPassword) {
			status = http.StatusUnauthorized
		}
		writePasskeyError(w, r, status, err)
		return
	}

	writeJSON(w, http.StatusOK, serverroute.AdminPasskeySetupResponse{
		OK:          true,
		ChallengeID: result.CeremonyToken,
		Options:     result.Options,
	})
}

// adminPasskeyChallengeRequest is the body shape for
// POST /api/{api_version}/auth/admin/passkey/challenge.
type adminPasskeyChallengeRequest = serverroute.AdminPasskeyChallengeRequest

// BeginPasskeyChallenge handles
// POST /api/{api_version}/auth/admin/passkey/challenge. Public route — the
// pending-session token (issued by HandleLogin when an admin with passkeys
// has just verified their password) authenticates the request.
func (h *AdminPasskeyHandler) BeginPasskeyChallenge(w http.ResponseWriter, r *http.Request) {
	var req adminPasskeyChallengeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
		return
	}
	if strings.TrimSpace(req.SessionToken) == "" {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.session_token_required")
		return
	}

	result, err := BeginAdminPasskeyLoginToken(h.DB, adminPasskeyEnvelope(r), req.SessionToken)
	if err != nil {
		writePasskeyError(w, r, http.StatusUnauthorized, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":             true,
		"ceremony_token": result.CeremonyToken,
		"options":        result.Options,
	})
}

// VerifyPasskey handles the public admin login challenge and returns a
// revocable Bearer token after the ceremony token authenticates the request.
func (h *AdminPasskeyHandler) VerifyPasskey(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil || len(body) == 0 {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
		return
	}

	var req serverroute.AdminPasskeyVerifyRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
		return
	}
	if strings.TrimSpace(req.CeremonyToken) == "" {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.ceremony_token_required")
		return
	}

	result, err := FinishAdminPasskeyLoginToken(
		h.DB,
		adminPasskeyEnvelope(r),
		req.CeremonyToken,
		body,
		util.TrustedGetClientIP(r),
	)
	if err != nil {
		writePasskeyError(w, r, http.StatusUnauthorized, err)
		return
	}

	writeJSON(w, http.StatusOK, serverroute.AdminPasskeyVerifyResponse{
		OK: true,
		Data: serverroute.AdminPasskeyVerifyData{
			Token: result.Token,
			Admin: serverroute.AdminPasskeyLoginIdentity{
				ID:       result.Admin.ID,
				Username: result.Admin.Username,
				Email:    result.Admin.Email,
			},
			ExpiresAt: result.ExpiresAt,
		},
	})
}

// DeletePasskey handles DELETE /api/{api_version}/server/{admin_path}/{admin_username}/profile/security/passkeys/:passkey_id.
func (h *AdminPasskeyHandler) DeletePasskey(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.loadAdminFromContext(r)
	if !ok {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.not_authenticated")
		return
	}

	var req serverroute.AdminPasskeyDeleteRequest
	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		if r.Body != nil && r.ContentLength != 0 {
			if json.NewDecoder(r.Body).Decode(&req) != nil {
				writeTranslatedAPIError(w, r, http.StatusBadRequest, "")
				return
			}
		}
	} else if r.Body != nil && r.ContentLength != 0 {
		if r.ParseForm() != nil {
			writeTranslatedAPIError(w, r, http.StatusBadRequest, "")
			return
		}
		req.CurrentPassword = r.Form.Get("current_password")
	}
	if req.CurrentPassword != "" {
		if valid, _ := models.VerifyPassword(req.CurrentPassword, admin.PasswordHash); !valid {
			writeTranslatedAPIError(w, r, http.StatusUnprocessableEntity, "errors.server.current_password_is_invalid")
			return
		}
	}
	publicID := chi.URLParam(r, "id")
	passkey, err := (&models.AdminPasskeyModel{Store: h.DB}).FindByPublicID(admin.ID, publicID)
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusNotFound, "")
		return
	}
	passkeyID := passkey.ID

	// Fetch the passkey name before deletion so the audit log entry is meaningful.
	passkeyName := passkey.Name

	if err := DeleteAdminPasskey(h.DB, admin.ID, passkeyID); err != nil {
		status := http.StatusInternalServerError
		if isPasskeyNotFound(err) {
			status = http.StatusNotFound
		}
		writePasskeyError(w, r, status, err)
		return
	}

	// Audit: admin.passkey_removed per AI.md requirements shape.
	logAdminPasskeyAudit(h.auditDB(), "admin.passkey_removed", admin.ID, passkeyID,
		passkeyName, util.TrustedGetClientIP(r), r.UserAgent())

	writeJSON(w, http.StatusOK, serverroute.AdminPasskeyDeleteResponse{
		OK:      true,
		Message: Translate(r, "success.passkey.deleted"),
	})
}
