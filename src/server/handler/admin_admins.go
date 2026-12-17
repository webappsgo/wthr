package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/webappsgo/wthr/src/server/middleware"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// AdminsHandler handles admin account management
// AI.md requirements: Multiple admin accounts support
type AdminsHandler struct {
	Management *service.AdminManagementService
}

func (h *AdminsHandler) SetManagementService(management *service.AdminManagementService) {
	h.Management = management
}

// GetAdminCount returns only the aggregate administrator count.
func (h *AdminsHandler) GetAdminCount(w http.ResponseWriter, r *http.Request) {
	count, err := (&model.AdminModel{}).GetCount()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.admins.failed_to_count_admins"))
		return
	}
	writeJSON(w, http.StatusOK, route.AdminCountResponse{OK: true, Count: count})
}

func (h *AdminsHandler) ManageAdminForm(w http.ResponseWriter, r *http.Request) {
	redirect := util.OriginRelativePathForRequest(r, adminPagePath(r, "/admins"))
	fail := func(status int, key string) {
		renderServerAdminsPage(w, r, status, key, false)
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])) != "application/x-www-form-urlencoded" {
		fail(http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		fail(http.StatusForbidden, "errors.forbidden")
		return
	}
	for name := range r.PostForm {
		if name != "csrf_token" && name != "username" && name != "action" && name != "reason" && name != "confirm" {
			fail(http.StatusBadRequest, "errors.invalid_request")
			return
		}
	}
	if h.Management == nil {
		fail(http.StatusServiceUnavailable, "errors.common.internal_error")
		return
	}
	actorID := AdminID(r)
	actorUsername := AdminUsername(r)
	var err error
	switch r.PostFormValue("action") {
	case "disable":
		_, err = h.Management.Disable(r.Context(), actorID, actorUsername, r.PostFormValue("username"), r.PostFormValue("reason"), util.TrustedGetClientIP(r), r.UserAgent(), middleware.GetRequestID(r.Context()))
	case "enable":
		_, err = h.Management.Enable(r.Context(), actorID, actorUsername, r.PostFormValue("username"), r.PostFormValue("reason"), util.TrustedGetClientIP(r), r.UserAgent(), middleware.GetRequestID(r.Context()))
	case "delete":
		err = h.Management.Delete(r.Context(), actorID, actorUsername, r.PostFormValue("username"), r.PostFormValue("confirm"), util.TrustedGetClientIP(r), r.UserAgent(), middleware.GetRequestID(r.Context()))
	default:
		fail(http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if err != nil {
		if errors.Is(err, service.ErrAdminManagementUnavailable) {
			fail(http.StatusNotFound, "flash.legacy.errors.admin.admins.other_admin_details_private")
		} else if errors.Is(err, service.ErrAdminManagementReason) || errors.Is(err, service.ErrAdminManagementConfirm) {
			fail(http.StatusUnprocessableEntity, "errors.validation_failed")
		} else if errors.Is(err, service.ErrAdminManagementTransition) {
			fail(http.StatusConflict, "errors.admin.admins.failed_to_update_admin")
		} else {
			fail(http.StatusInternalServerError, "errors.admin.admins.failed_to_update_admin")
		}
		return
	}
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

func (h *AdminsHandler) DisableAdminByUsername(w http.ResponseWriter, r *http.Request) {
	if h.Management == nil {
		InternalError(w, r, Translate(r, "errors.admin.admins.failed_to_update_admin"))
		return
	}
	var request route.AdminManagementReasonRequest
	if err := decodeAdminManagementJSON(w, r, &request); err != nil {
		RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", Translate(r, "errors.admin.admins.invalid_request_body"))
		return
	}
	result, err := h.Management.Disable(r.Context(), AdminID(r), AdminUsername(r), chi.URLParam(r, "username"), request.Reason, util.TrustedGetClientIP(r), r.UserAgent(), middleware.GetRequestID(r.Context()))
	writeAdminManagementResult(w, r, result, err)
}

func (h *AdminsHandler) EnableAdminByUsername(w http.ResponseWriter, r *http.Request) {
	if h.Management == nil {
		InternalError(w, r, Translate(r, "errors.admin.admins.failed_to_update_admin"))
		return
	}
	var request route.AdminManagementReasonRequest
	if err := decodeAdminManagementJSON(w, r, &request); err != nil {
		RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", Translate(r, "errors.admin.admins.invalid_request_body"))
		return
	}
	result, err := h.Management.Enable(r.Context(), AdminID(r), AdminUsername(r), chi.URLParam(r, "username"), request.Reason, util.TrustedGetClientIP(r), r.UserAgent(), middleware.GetRequestID(r.Context()))
	writeAdminManagementResult(w, r, result, err)
}

func (h *AdminsHandler) DeleteAdminByUsername(w http.ResponseWriter, r *http.Request) {
	if h.Management == nil {
		InternalError(w, r, Translate(r, "errors.admin.admins.failed_to_update_admin"))
		return
	}
	username := chi.URLParam(r, "username")
	err := h.Management.Delete(r.Context(), AdminID(r), AdminUsername(r), username, username, util.TrustedGetClientIP(r), r.UserAgent(), middleware.GetRequestID(r.Context()))
	if err != nil {
		writeAdminManagementError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, route.AdminManagementDeleteResponse{OK: true, Deleted: true})
}

func decodeAdminManagementJSON(w http.ResponseWriter, r *http.Request, dst interface{}) error {
	if mediaType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])); mediaType != "application/json" {
		return errors.New("expected JSON body")
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		return errors.New("request body must contain one JSON object")
	}
	return nil
}

func writeAdminManagementResult(w http.ResponseWriter, r *http.Request, result service.AdminManagementResult, err error) {
	if err != nil {
		writeAdminManagementError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, route.AdminManagementResponse{
		Username:              result.Username,
		Status:                result.Status,
		Changed:               result.Changed,
		ActiveSessionsRevoked: result.ActiveSessionsRevoked,
	})
}

func writeAdminManagementError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, service.ErrAdminManagementUnavailable):
		RespondError(w, r, http.StatusNotFound, ErrNotFound, Translate(r, "errors.not_found"))
	case errors.Is(err, service.ErrAdminManagementReason), errors.Is(err, service.ErrAdminManagementConfirm):
		RespondValidationError(w, r, http.StatusUnprocessableEntity, ErrInvalidInput, err)
	case errors.Is(err, service.ErrAdminManagementTransition):
		RespondError(w, r, http.StatusConflict, ErrConflict, Translate(r, "errors.invalid_request"))
	default:
		InternalError(w, r, Translate(r, "errors.admin.admins.failed_to_update_admin"))
	}
}

// NewAdminsHandler creates a new admins handler
func NewAdminsHandler() *AdminsHandler { return &AdminsHandler{} }

// UpdateAdmin updates an admin's information
// DeleteAdmin removes an admin account
// ChangePassword updates an admin's password
