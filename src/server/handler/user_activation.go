package handler

import (
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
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
	middleware.RenderHTML(w, r, http.StatusOK, "page/user/activate.tmpl", util.TemplateData(r, map[string]interface{}{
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
	if len(password) < 8 {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.common.invalid_request_body"))
		return
	}
	passwordHash, err := util.HashPassword(password)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.auth.registration_failed"))
		return
	}
	if err := (&models.UserActivationModel{Store: h.DB}).ConsumeAndSetPassword(token, passwordHash, time.Now()); err != nil {
		RespondError(w, r, http.StatusNotFound, "INVALID_ACTIVATION", Translate(r, "verify.invalid_activation"))
		return
	}
	SetFlash(w, r, "success", "verify.activation_complete")
	http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
}

func (h *AuthAPIHandler) ValidateUserActivation(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	setActivationResponseHeaders(w)
	token := strings.TrimSpace(chi.URLParam(r, "token"))
	if !(&models.UserActivationModel{Store: h.DB}).IsValid(token, time.Now()) {
		RespondError(w, r, http.StatusNotFound, "INVALID_ACTIVATION", Translate(r, "verify.invalid_activation"))
		return
	}
	RespondSuccess(w, r, "activation is valid", map[string]interface{}{"valid": true})
}

func (h *AuthAPIHandler) CompleteUserActivation(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	setActivationResponseHeaders(w)
	var req struct {
		Password string `json:"password" binding:"required,min=8"`
	}
	if !DecodeAndValidate(w, r, &req) {
		return
	}
	passwordHash, err := util.HashPassword(req.Password)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.auth.registration_failed"))
		return
	}
	if err := (&models.UserActivationModel{Store: h.DB}).ConsumeAndSetPassword(chi.URLParam(r, "token"), passwordHash, time.Now()); err != nil {
		RespondError(w, r, http.StatusNotFound, "INVALID_ACTIVATION", Translate(r, "verify.invalid_activation"))
		return
	}
	RespondSuccess(w, r, "account activated", map[string]interface{}{"status": "active"})
}
