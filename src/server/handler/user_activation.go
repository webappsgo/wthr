package handler

import (
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

func setActivationResponseHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func (h *AuthHandler) ShowUserActivation(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	setActivationResponseHeaders(w)
	token := strings.TrimSpace(chi.URLParam(r, "token"))
	activationModel := &models.UserActivationModel{Store: h.DB}
	if !activationModel.IsValid(token, time.Now()) {
		RespondError(w, r, http.StatusNotFound, "INVALID_ACTIVATION", Translate(r, "verify.invalid_activation"))
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/user/activate.tmpl", PublicTemplateData(r, map[string]interface{}{
		"title":           Translate(r, "verify.activate_account_title"),
		"activationToken": token,
	}))
}

func (h *AuthHandler) CompleteUserActivation(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	setActivationResponseHeaders(w)
	token := strings.TrimSpace(chi.URLParam(r, "token"))
	if r.ParseForm() != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.common.invalid_request_body"))
		return
	}
	password := r.PostFormValue("password")
	if password != r.PostFormValue("confirm_password") || models.ValidatePassword(password) != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.common.invalid_request_body"))
		return
	}
	if err := (&models.UserActivationModel{Store: h.DB}).ConsumeAndSetPassword(token, password, time.Now()); err != nil {
		RespondError(w, r, http.StatusNotFound, "INVALID_ACTIVATION", Translate(r, "verify.invalid_activation"))
		return
	}
	SetFlash(w, r, "success", "verify.activation_complete")
	http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
}

// ValidateUserActivation validates a direct-create activation token without
// consuming it and uses one generic error for unavailable tokens.
// @Summary Validate direct user activation
// @Description Validate a pending user's activation token without consuming it; invalid, expired, and consumed tokens all return 404 INVALID_ACTIVATION.
// @Tags Auth
// @Produce json
// @Param token path string true "Activation token"
// @Success 200 {object} map[string]interface{} "Activation token is valid"
// @Failure 404 {object} map[string]interface{} "Invalid, expired, or consumed activation token"
// @Router /api/v1/server/auth/activate/{token} [get]
func (h *AuthAPIHandler) ValidateUserActivation(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	setActivationResponseHeaders(w)
	token := strings.TrimSpace(chi.URLParam(r, "token"))
	if !(&models.UserActivationModel{Store: h.DB}).IsValid(token, time.Now()) {
		RespondError(w, r, http.StatusNotFound, "INVALID_ACTIVATION", Translate(r, "verify.invalid_activation"))
		return
	}
	RespondSuccessData(w, r, serverroute.UserActivationValidationResponse{Valid: true})
}

// CompleteUserActivation atomically consumes an activation token and sets the
// account password without changing the account email verification state.
// @Summary Complete direct user activation
// @Description Atomically consumes the one-time activation token, sets the user's Argon2id password, activates the account, and preserves the account email verification state.
// @Tags Auth
// @Accept json
// @Produce json
// @Param token path string true "Activation token"
// @Param body body map[string]interface{} true "Password"
// @Success 200 {object} map[string]interface{} "Account activated"
// @Failure 404 {object} map[string]interface{} "Invalid, expired, or consumed activation token"
// @Router /api/v1/server/auth/activate/{token} [post]
func (h *AuthAPIHandler) CompleteUserActivation(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	setActivationResponseHeaders(w)
	var req serverroute.UserActivationRequest
	if !DecodeAndValidate(w, r, &req) {
		return
	}
	if models.ValidatePassword(req.Password) != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.common.invalid_request_body"))
		return
	}
	if err := (&models.UserActivationModel{Store: h.DB}).ConsumeAndSetPassword(chi.URLParam(r, "token"), req.Password, time.Now()); err != nil {
		RespondError(w, r, http.StatusNotFound, "INVALID_ACTIVATION", Translate(r, "verify.invalid_activation"))
		return
	}
	RespondSuccessData(w, r, serverroute.UserActivationResponse{Status: "active"})
}
