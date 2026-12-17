package handler

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/secret"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// newEncryptionKeyRotator builds the rotator over the live databases.
func newEncryptionKeyRotator() *service.EncryptionKeyRotator {
	return &service.EncryptionKeyRotator{ServerDB: database.GetServerStore(), UsersDB: database.GetUsersStore()}
}

// encryptionKeyView is what the admin panel and API may show about the key: that it is
// configured, its version and the state of a rotation in progress, never any key material.
// currentEncryptionKeyView reads the key state.
func currentEncryptionKeyView() route.EncryptionKeyState {
	view := route.EncryptionKeyState{GraceDaysTotal: int(service.EncryptionKeyGrace / (24 * time.Hour))}
	cfg := config.GetGlobalConfig()
	if cfg == nil || cfg.Server.Security.EncryptionKey == "" {
		return view
	}
	view.Configured = true
	view.Version = cfg.Server.Security.EncryptionKeyVersion

	rotator := newEncryptionKeyRotator()
	if rotator.ServerDB == nil {
		return view
	}
	if until, ok := rotator.GraceUntil(); ok {
		view.GraceActive = true
		view.GraceUntil = until.Format("2006-01-02")
		if pending, err := rotator.PendingRows(); err == nil {
			view.PendingRows = pending
		}
	}
	return view
}

// AdminEncryptionKeyHandler manages server.security.encryption_key on the admin security pages.
type AdminEncryptionKeyHandler struct {
	verifyPassword  func(*http.Request, string) bool
	rotateSecret    func(string) error
	rotateWithAudit func(string, secret.RotateOptions) error
}

// NewAdminEncryptionKeyHandler creates the handler.
func NewAdminEncryptionKeyHandler() *AdminEncryptionKeyHandler {
	return &AdminEncryptionKeyHandler{verifyPassword: verifyAdminPassword, rotateSecret: rotateAdminSecret, rotateWithAudit: rotateAdminSecretWithAudit}
}

// ShowEncryptionPage renders the encryption key page.
// GET /server/{admin_path}/security/encryption
func (h *AdminEncryptionKeyHandler) ShowEncryptionPage(w http.ResponseWriter, r *http.Request) {
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_security_encryption.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title":      Translate(r, "admin.security_encryption.title"),
		"page":       "security",
		"breadcrumb": Translate(r, "admin.security_encryption.title"),
		"flash":      TakeFlash(w, r),
		"Key":        currentEncryptionKeyView(),
	}))
}

// GetEncryptionKey returns the key state without any key material.
// GET /api/{api_version}/server/{admin_path}/security/encryption
func (h *AdminEncryptionKeyHandler) GetEncryptionKey(w http.ResponseWriter, r *http.Request) {
	RespondData(w, r, currentEncryptionKeyView())
}

// RotateSecret performs the AI.md sensitive-operation flow for a root secret.
// POST /server/{admin_path}/security/secrets/{name}/rotate
func (h *AdminEncryptionKeyHandler) RotateSecret(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	backSuffix := map[string]string{
		"installation_secret": "/keypair",
		"encryption_key":      "/encryption",
	}[name]
	if backSuffix == "" {
		http.NotFound(w, r)
		return
	}
	back := adminPagePath(r, adminSecurityPath+backSuffix)
	reason := ""
	auditReason := func() string {
		if len([]rune(reason)) >= 10 && len([]rune(reason)) <= 500 {
			return "reason=" + reason
		}
		return "reason=invalid_length"
	}
	deny := func(message string) {
		logSecurityAudit(r, "security."+name+"_rotation_denied", name, auditReason()+" outcome=denied "+message)
		if name == "encryption_key" {
			SetFlash(w, r, "error", "flash.encryption_password_invalid")
		} else {
			SetFlash(w, r, "error", "flash.keypair_failed")
		}
		http.Redirect(w, r, back, http.StatusSeeOther)
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if err := r.ParseForm(); err != nil {
		deny("invalid rotation form")
		return
	}
	password := r.PostForm.Get("password")
	reason = strings.TrimSpace(r.PostForm.Get("reason"))
	if r.PostForm.Get("confirm") != "ROTATE" || len([]rune(reason)) < 10 || len([]rune(reason)) > 500 {
		deny("typed confirmation or reason invalid")
		return
	}
	if strings.TrimSpace(password) == "" || passwordHasSurroundingWhitespace(password) || h.verifyPassword == nil || !h.verifyPassword(r, password) {
		deny("password re-prompt failed")
		return
	}
	var err error
	if h.rotateWithAudit != nil {
		err = h.rotateWithAudit(name, secret.RotateOptions{Actor: AdminUsername(r), Reason: reason, Source: util.TrustedGetClientIP(r), Event: "security.installation_secret_rotated"})
	} else {
		err = h.rotateSecret(name)
	}
	if err != nil {
		logSecurityAudit(r, "security."+name+"_rotation_failed", name, auditReason()+" outcome=failed")
		if name == "encryption_key" && errors.Is(err, service.ErrEncryptionRotationPending) {
			SetFlash(w, r, "error", "flash.encryption_rotation_pending")
		} else if name == "encryption_key" {
			SetFlash(w, r, "error", "flash.encryption_rotation_failed")
		} else {
			SetFlash(w, r, "error", "flash.keypair_failed")
		}
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if name == "encryption_key" {
		SetFlash(w, r, "success", "flash.encryption_rotated")
	} else {
		SetFlash(w, r, "success", "flash.keypair_done")
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

func rotateAdminSecret(name string) error {
	switch name {
	case "encryption_key":
		return newEncryptionKeyRotator().Rotate()
	case "installation_secret":
		store := newSecurityStore()
		if store == nil {
			return errors.New("security store is unavailable")
		}
		return service.RotateInstallationSecret(store.Store, store.PGP)
	default:
		return errors.New("unsupported secret")
	}
}

func rotateAdminSecretWithAudit(name string, options secret.RotateOptions) error {
	if name == "encryption_key" {
		rotator := newEncryptionKeyRotator()
		rotator.Actor = options.Actor
		rotator.Reason = options.Reason
		rotator.Source = options.Source
		return rotator.Rotate()
	}
	if name != "installation_secret" {
		return secret.ErrUnknownSecret
	}
	store := newSecurityStore()
	if store == nil {
		return errors.New("security store is unavailable")
	}
	return service.RotateInstallationSecretWithOptions(store.Store, store.PGP, options)
}
