package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
)

const adminUserActivationViewCookie = "admin_user_activation_view"

type adminUserCreateForm struct {
	Username string `json:"username"`
	Email    string `json:"email"`
	Role     string `json:"role"`
}

type adminUserCreateResponse struct {
	ID            int64   `json:"id"`
	ActivationURL *string `json:"activation_url"`
	Delivery      string  `json:"delivery"`
}

func (h *AdminHandler) renderUsersPage(w http.ResponseWriter, r *http.Request, status int, data map[string]interface{}) {
	roles, err := (&model.RoleModel{Store: h.DB}).List()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.admins.failed_to_fetch_roles"))
		return
	}
	payload := map[string]interface{}{
		"title":      Translate(r, "admin.users.title"),
		"page":       "users",
		"breadcrumb": Translate(r, "admin.users.title"),
		"roles":      roles,
		"form":       adminUserCreateForm{Role: "user"},
		"flash":      TakeFlash(w, r),
	}
	for key, value := range data {
		payload[key] = value
	}
	if activationURL := TakeAdminSecretView(w, r, AdminID(r), adminUserActivationViewCookie); activationURL != "" {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		payload["activation_url"] = activationURL
	}
	middleware.RenderHTML(w, r, status, "admin/admin_users.tmpl", AdminTemplateData(r, payload))
}

// ShowUsersPage renders the regular-user management page only in multi-user
// mode; server user settings remain reachable in admin-only mode.
func (h *AdminHandler) ShowUsersPage(w http.ResponseWriter, r *http.Request) {
	h.renderUsersPage(w, r, http.StatusOK, nil)
}

func (h *AdminHandler) renderUsersPageError(w http.ResponseWriter, r *http.Request, status int, form adminUserCreateForm) {
	h.renderUsersPage(w, r, status, map[string]interface{}{
		"error": Translate(r, "flash.admin_user_create_failed"),
		"form":  form,
	})
}

// CreateUserForm adapts the server-rendered form to the same creation handler
// used by the paired JSON API route.
func (h *AdminHandler) CreateUserForm(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if mediaType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])); mediaType != "application/x-www-form-urlencoded" {
		h.renderUsersPageError(w, r, http.StatusBadRequest, adminUserCreateForm{Role: "user"})
		return
	}
	if err := r.ParseForm(); err != nil {
		h.renderUsersPageError(w, r, http.StatusBadRequest, adminUserCreateForm{Role: "user"})
		return
	}
	form := adminUserCreateForm{
		Username: strings.TrimSpace(r.PostForm.Get("username")),
		Email:    strings.TrimSpace(r.PostForm.Get("email")),
		Role:     strings.TrimSpace(r.PostForm.Get("role")),
	}
	if form.Role == "" {
		form.Role = "user"
	}
	for name := range r.PostForm {
		if name != "csrf_token" && name != "username" && name != "email" && name != "role" {
			h.renderUsersPageError(w, r, http.StatusBadRequest, form)
			return
		}
	}
	viewID, err := NewAdminSecretViewID()
	if err != nil {
		h.renderUsersPageError(w, r, http.StatusInternalServerError, form)
		return
	}
	body, err := json.Marshal(form)
	if err != nil {
		h.renderUsersPageError(w, r, http.StatusInternalServerError, form)
		return
	}
	apiRequest := r.Clone(r.Context())
	apiRequest.Body = io.NopCloser(bytes.NewReader(body))
	apiRequest.Header = r.Header.Clone()
	apiRequest.Header.Set("Content-Type", "application/json")
	apiRequest.Header.Set("Accept", "application/json")
	apiResponse := httptest.NewRecorder()
	h.CreateUser(apiResponse, apiRequest)
	if apiResponse.Code != http.StatusCreated {
		h.renderUsersPageError(w, r, apiResponse.Code, form)
		return
	}
	var response struct {
		OK   bool                    `json:"ok"`
		Data adminUserCreateResponse `json:"data"`
	}
	if err := json.Unmarshal(apiResponse.Body.Bytes(), &response); err != nil || !response.OK {
		h.renderUsersPageError(w, r, http.StatusInternalServerError, form)
		return
	}
	if response.Data.ActivationURL != nil && *response.Data.ActivationURL != "" {
		StoreAdminSecretView(w, r, AdminID(r), adminUserActivationViewCookie, viewID, *response.Data.ActivationURL)
	}
	SetFlash(w, r, "success", "flash.admin_user_created")
	http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
}
