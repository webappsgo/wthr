package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

// AdminInvitesAPIHandler manages anonymous Server Admin invitations.
type AdminInvitesAPIHandler struct {
	DB *database.Store
}

// NewAdminInvitesAPIHandler binds the handler to the users database.
func NewAdminInvitesAPIHandler() *AdminInvitesAPIHandler {
	return &AdminInvitesAPIHandler{DB: database.GetUsersStore()}
}

func (h *AdminInvitesAPIHandler) inviteModel() *model.AdminInviteModel {
	return &model.AdminInviteModel{Store: h.DB}
}

func decodeAdminInviteCreateRequest(w http.ResponseWriter, r *http.Request, dst any) bool {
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

func adminInviteStatus(invite model.AdminInvite, now time.Time) string {
	switch {
	case invite.RevokedAt != nil:
		return "revoked"
	case invite.MaxUses > 0 && invite.UseCount >= invite.MaxUses:
		return "used"
	case !invite.ExpiresAt.After(now):
		return "expired"
	default:
		return "active"
	}
}

func adminInviteMetadata(invite model.AdminInvite, now time.Time) serverroute.AdminInviteMetadata {
	return serverroute.AdminInviteMetadata{
		ID: invite.ID, Status: adminInviteStatus(invite, now), UseCount: invite.UseCount,
		MaxUses: invite.MaxUses, ExpiresAt: invite.ExpiresAt, CreatedAt: invite.CreatedAt,
	}
}

// Create issues an anonymous admin invite and returns its URL exactly once.
func (h *AdminInvitesAPIHandler) Create(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
		Unauthorized(w, r, "administrator authentication required")
		return
	}
	if h == nil || h.DB == nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}
	var request serverroute.AdminInviteCreateRequest
	if !decodeAdminInviteCreateRequest(w, r, &request) {
		return
	}
	expiresAt := time.Now().UTC().Add(7 * 24 * time.Hour)
	if request.ExpiresAt != nil {
		_, offset := request.ExpiresAt.Zone()
		if offset != 0 {
			RespondError(w, r, http.StatusBadRequest, "INVALID_EXPIRATION", Translate(r, "errors.invalid_request"))
			return
		}
		expiresAt = request.ExpiresAt.UTC()
	}
	if !expiresAt.After(time.Now().UTC()) {
		RespondError(w, r, http.StatusBadRequest, "INVALID_EXPIRATION", Translate(r, "errors.invalid_request"))
		return
	}
	maxUses := 1
	if request.MaxUses != nil {
		maxUses = *request.MaxUses
		if maxUses < 0 || maxUses > 100 {
			RespondError(w, r, http.StatusBadRequest, "INVALID_MAX_USES", Translate(r, "errors.invalid_request"))
			return
		}
	}
	invite, err := h.inviteModel().CreateAnonymousInvite(adminID, expiresAt, maxUses)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	RespondCreatedData(w, r, serverroute.AdminInviteCreateResponse{
		ID: invite.ID, URL: util.BuildURL(r, "/server/auth/invite/server/"+invite.Token),
		ExpiresAt: invite.ExpiresAt, MaxUses: invite.MaxUses,
	})
}

// List returns only the current administrator's invite metadata.
func (h *AdminInvitesAPIHandler) List(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
		Unauthorized(w, r, "administrator authentication required")
		return
	}
	if h == nil || h.DB == nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}
	invitations, err := h.inviteModel().ListOwnedInvites(adminID)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}
	now := time.Now().UTC()
	response := serverroute.AdminInvitesListResponse{Invites: make([]serverroute.AdminInviteMetadata, 0, len(invitations))}
	for _, invite := range invitations {
		response.Invites = append(response.Invites, adminInviteMetadata(invite, now))
	}
	RespondData(w, r, response)
}

// Revoke invalidates one of the caller's own unused invites and retains it.
func (h *AdminInvitesAPIHandler) Revoke(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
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
	invitations, err := h.inviteModel().ListOwnedInvites(adminID)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
		return
	}
	var invite *model.AdminInvite
	for index := range invitations {
		if invitations[index].ID == id {
			invite = &invitations[index]
			break
		}
	}
	if invite == nil {
		NotFound(w, r, "invite not found")
		return
	}
	if invite.UsedAt != nil || invite.MaxUses > 0 && invite.UseCount >= invite.MaxUses {
		RespondError(w, r, http.StatusConflict, "INVITE_ALREADY_USED", Translate(r, "errors.invalid_request"))
		return
	}
	if invite.RevokedAt == nil {
		revoked, err := h.inviteModel().RevokeOwnedInvite(adminID, id)
		if err != nil {
			RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.internal_server_error"))
			return
		}
		if !revoked {
			NotFound(w, r, "invite not found")
			return
		}
	}
	RespondSuccessData(w, r, serverroute.AdminInviteRevokeResponse{Status: "revoked"})
}
