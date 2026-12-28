package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

// AdminUserInvitesAPIHandler manages administrator-issued regular-user invites.
type AdminUserInvitesAPIHandler struct {
	DB *database.Store
}

const maxUserInviteLifetime = 7 * 24 * time.Hour

// IsValidUserInviteExpiration accepts only future expirations at most seven
// days after the supplied current time.
func IsValidUserInviteExpiration(expiresAt, now time.Time) bool {
	return expiresAt.After(now) && !expiresAt.After(now.Add(maxUserInviteLifetime))
}

// UserInviteExpirationDuration parses the supported user-invite lifetime.
func UserInviteExpirationDuration(value string) (time.Duration, bool) {
	switch strings.TrimSpace(value) {
	case "1h":
		return time.Hour, true
	case "6h":
		return 6 * time.Hour, true
	case "24h":
		return 24 * time.Hour, true
	case "48h":
		return 48 * time.Hour, true
	case "7d":
		return maxUserInviteLifetime, true
	default:
		return 0, false
	}
}

// NewAdminUserInvitesAPIHandler binds the handler to the users database.
func NewAdminUserInvitesAPIHandler() *AdminUserInvitesAPIHandler {
	return &AdminUserInvitesAPIHandler{DB: database.GetUsersStore()}
}

func (h *AdminUserInvitesAPIHandler) inviteModel() *model.UserInviteModel {
	return &model.UserInviteModel{Store: h.DB}
}

func decodeAdminUserInviteRequest(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_BODY", Translate(r, "errors.invalid_request_body"))
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		RespondError(w, r, http.StatusBadRequest, "INVALID_BODY", Translate(r, "errors.invalid_request_body"))
		return false
	}
	return true
}

func adminUserInviteStatus(invite model.UserInvite, now time.Time) string {
	switch {
	case invite.RevokedAt != nil:
		return "revoked"
	case invite.UsedAt != nil || invite.MaxUses > 0 && invite.UseCount >= invite.MaxUses:
		return "used"
	case !invite.ExpiresAt.After(now):
		return "expired"
	default:
		return "active"
	}
}

func adminUserInviteMetadata(invite model.UserInvite, now time.Time) serverroute.AdminUserInviteMetadata {
	return serverroute.AdminUserInviteMetadata{
		ID: invite.ID, Username: invite.Username, Role: invite.Role,
		ExpiresAt: invite.ExpiresAt, UseCount: invite.UseCount,
		Status: adminUserInviteStatus(invite, now),
	}
}

// List returns invite metadata and never returns raw codes or hashes.
func (h *AdminUserInvitesAPIHandler) List(w http.ResponseWriter, r *http.Request) {
	if AdminID(r) <= 0 {
		Unauthorized(w, r, "administrator authentication required")
		return
	}
	if h == nil || h.DB == nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}
	invitations, err := h.inviteModel().ListInvites()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}
	now := time.Now().UTC()
	response := serverroute.AdminUserInviteListResponse{Invites: make([]serverroute.AdminUserInviteMetadata, 0, len(invitations))}
	for _, invite := range invitations {
		response.Invites = append(response.Invites, adminUserInviteMetadata(invite, now))
	}
	RespondData(w, r, response)
}

// Create issues a single-use invite and returns its code exactly once.
func (h *AdminUserInvitesAPIHandler) Create(w http.ResponseWriter, r *http.Request) {
	if AdminID(r) <= 0 {
		Unauthorized(w, r, "administrator authentication required")
		return
	}
	if h == nil || h.DB == nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}
	var request serverroute.AdminUserInviteCreateRequest
	if !decodeAdminUserInviteRequest(w, r, &request) {
		return
	}
	username := util.NormalizeUsername(request.Username)
	if err := util.ValidateUsername(username); err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_INVITE", Translate(r, "errors.invalid_request"))
		return
	}

	var existingUserID int64
	if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
		`SELECT id FROM users WHERE username = ?`, username).Scan(&existingUserID); err == nil {
		RespondError(w, r, http.StatusConflict, "USERNAME_UNAVAILABLE", Translate(r, "errors.invalid_request"))
		return
	} else if !errors.Is(err, sql.ErrNoRows) {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}

	role := strings.TrimSpace(request.Role)
	if role == "" {
		role = "user"
	}
	role, err := model.NormalizeRoleName(role)
	if err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_ROLE", Translate(r, "errors.invalid_request"))
		return
	}
	if _, err := (&model.RoleModel{Store: h.DB}).IDByName(role); err != nil {
		if errors.Is(err, model.ErrInvalidRole) || errors.Is(err, model.ErrRoleNotFound) {
			RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_ROLE", Translate(r, "errors.invalid_request"))
		} else {
			RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		}
		return
	}

	now := time.Now().UTC()
	expiresAt := now.Add(config.GetUserInviteExpiration())
	if request.ExpiresAt != nil {
		expiresAt = request.ExpiresAt.UTC()
	}
	if !IsValidUserInviteExpiration(expiresAt, now) {
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_EXPIRATION", Translate(r, "errors.invalid_request"))
		return
	}
	invite, err := h.inviteModel().CreateAdminInviteUntil(username, role, expiresAt, AdminID(r))
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	RespondCreatedData(w, r, serverroute.AdminUserInviteCreateResponse{
		ID: invite.ID, Code: invite.Token, Username: invite.Username,
		Role: invite.Role, ExpiresAt: invite.ExpiresAt, MaxUses: invite.MaxUses,
	})
}

// Get returns a single invite's metadata without its raw code or hash.
func (h *AdminUserInvitesAPIHandler) Get(w http.ResponseWriter, r *http.Request) {
	if AdminID(r) <= 0 {
		Unauthorized(w, r, "administrator authentication required")
		return
	}
	if h == nil || h.DB == nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		NotFound(w, r, "invite not found")
		return
	}
	invite, err := h.inviteModel().GetByID(id)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}
	if invite == nil {
		NotFound(w, r, "invite not found")
		return
	}
	RespondData(w, r, adminUserInviteMetadata(*invite, time.Now().UTC()))
}

// Revoke invalidates an invite while retaining its audit row.
func (h *AdminUserInvitesAPIHandler) Revoke(w http.ResponseWriter, r *http.Request) {
	if AdminID(r) <= 0 {
		Unauthorized(w, r, "administrator authentication required")
		return
	}
	if h == nil || h.DB == nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		NotFound(w, r, "invite not found")
		return
	}
	invite, err := h.inviteModel().GetByID(id)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}
	if invite == nil {
		NotFound(w, r, "invite not found")
		return
	}
	if invite.UsedAt != nil || invite.UseCount >= invite.MaxUses {
		RespondError(w, r, http.StatusConflict, "INVITE_ALREADY_USED", Translate(r, "errors.invalid_request"))
		return
	}
	if invite.RevokedAt == nil {
		if err := h.inviteModel().RevokeInvite(id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				RespondError(w, r, http.StatusConflict, "INVITE_UNAVAILABLE", Translate(r, "errors.invalid_request"))
				return
			}
			RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
			return
		}
	}
	RespondSuccessData(w, r, serverroute.AdminUserInviteRevokeResponse{Status: "revoked"})
}
