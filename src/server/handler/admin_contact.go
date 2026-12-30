package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

var contactWebhookTransports = []string{"telegram", "discord", "slack", "mattermost", "pushover", "gotify", "generic"}

type contactWebhookFormRole struct {
	Key        string
	TitleKey   string
	Email      string
	Transports []contactWebhookFormTransport
}

// GetAdminContactSettings returns contact recipients and webhook URLs without
// exposing webhook signing secrets.
func GetAdminContactSettings(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.common.internal_error"))
		return
	}
	settings := make(map[string]string, 4+len(contactWebhookTransports)*4+2)
	for _, roleName := range []string{"admin", "security", "abuse", "general"} {
		role := contactRoleConfig(&cfg.Server.Contact, roleName)
		settings["contact."+roleName+".email"] = role.Email
		for _, transport := range contactWebhookTransports {
			settings[fmt.Sprintf("contact.%s.webhooks_%s", roleName, transport)] = role.Webhooks[transport]
		}
	}
	settings["contact.dpo.email"] = cfg.Server.Contact.DPO.Email
	settings["contact.dpo.name"] = cfg.Server.Contact.DPO.Name
	RespondData(w, r, serverroute.AdminContactSettingsResponse{Settings: settings})
}

// PatchAdminContactSettings updates only known canonical contact keys.
func PatchAdminContactSettings(w http.ResponseWriter, r *http.Request) {
	var patch serverroute.AdminContactSettingsPatch
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
	if err := decoder.Decode(&patch); err != nil || patch == nil {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.invalid_request"))
		return
	}
	if decoder.Decode(new(interface{})) != io.EOF || len(patch) == 0 {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.invalid_request"))
		return
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.common.internal_error"))
		return
	}
	encoded, err := yaml.Marshal(cfg)
	var next config.AppConfig
	if err == nil {
		err = yaml.Unmarshal(encoded, &next)
	}
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.common.internal_error"))
		return
	}
	updates := make(map[string]string, len(patch))
	for key, raw := range patch {
		var value string
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &value) != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": key})
			return
		}
		if !validAdminContactSetting(key) {
			RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": key})
			return
		}
		value = strings.TrimSpace(value)
		if strings.HasSuffix(key, ".email") && value != "" {
			parsed, parseErr := mail.ParseAddress(value)
			if parseErr != nil || parsed.Address != value || strings.ContainsAny(value, "\\r\\n") {
				RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": key})
				return
			}
		}
		if strings.Contains(key, ".webhooks_") {
			if err := service.ValidateContactWebhookURL(value); err != nil {
				RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": key})
				return
			}
		}
		updates[key] = value
	}
	for key, value := range updates {
		if strings.HasPrefix(key, "contact.dpo.") {
			if strings.HasSuffix(key, ".email") {
				next.Server.Contact.DPO.Email = value
			} else {
				next.Server.Contact.DPO.Name = value
			}
			continue
		}
		parts := strings.SplitN(strings.TrimPrefix(key, "contact."), ".", 2)
		role := contactRoleConfig(&next.Server.Contact, parts[0])
		if strings.HasPrefix(parts[1], "webhooks_") {
			transport := strings.TrimPrefix(parts[1], "webhooks_")
			urlKey := key
			secretKey := urlKey + "_secret"
			if value == "" {
				delete(role.Webhooks, transport)
				if err := config.DeleteSecret(urlKey); err != nil {
					InternalErrorCause(w, r, "remove contact webhook URL", err)
					return
				}
				if err := config.DeleteSecret(secretKey); err != nil {
					InternalErrorCause(w, r, "remove contact webhook secret", err)
					return
				}
			} else {
				if err := config.WriteSecret(urlKey, value); err != nil {
					InternalErrorCause(w, r, "save contact webhook URL", err)
					return
				}
				if role.Webhooks == nil {
					role.Webhooks = make(map[string]string)
				}
				role.Webhooks[transport] = value
			}
		} else {
			role.Email = value
		}
	}
	if err := config.SaveConfig(&next); err != nil {
		InternalErrorCause(w, r, "save contact settings", err)
		return
	}
	if err := config.EnsureContactWebhookSecrets(&next); err != nil {
		InternalErrorCause(w, r, "ensure contact webhook secrets", err)
		return
	}
	reloaded, err := config.LoadConfig()
	if err != nil {
		InternalErrorCause(w, r, "reload contact settings", err)
		return
	}
	config.SetGlobalConfig(reloaded)
	auditConfigUpdated(r, "contact")
	GetAdminContactSettings(w, r)
}

func validAdminContactSetting(key string) bool {
	if key == "contact.dpo.email" || key == "contact.dpo.name" {
		return true
	}
	for _, role := range []string{"admin", "security", "abuse", "general"} {
		if key == "contact."+role+".email" {
			return true
		}
		for _, transport := range contactWebhookTransports {
			if key == fmt.Sprintf("contact.%s.webhooks_%s", role, transport) {
				return true
			}
		}
	}
	return false
}

// TestAdminContactWebhooksAPI dispatches a sample through a role's configured
// transports and returns the number of successful deliveries.
func TestAdminContactWebhooksAPI(w http.ResponseWriter, r *http.Request) {
	var request serverroute.AdminContactTestRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request); err != nil || !validContactRole(strings.ToLower(strings.TrimSpace(request.Role))) {
		RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"))
		return
	}
	role := strings.ToLower(strings.TrimSpace(request.Role))
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.common.internal_error"))
		return
	}
	message := service.ContactWebhookMessage{Event: "notify.webhook_test", Subject: Translate(r, "admin.notify.test_action"), Body: Translate(r, "admin.notify.test_action"), Severity: "info", ProjectName: "wthr", ProjectVersion: Version, AppURL: util.BuildURL(r, "/")}
	count, err := service.DispatchContactWebhooks(r.Context(), cfg.Server.Contact, role, message)
	if err != nil || count == 0 {
		RespondError(w, r, http.StatusBadGateway, ErrInternal, Translate(r, "flash.settings_save_failed"))
		return
	}
	RespondData(w, r, serverroute.AdminContactTestResponse{Delivered: count})
}

type contactWebhookFormTransport struct {
	Name string
	URL  string
}

// ShowAdminContactNotifications renders private role-based contact delivery settings.
func ShowAdminContactNotifications(w http.ResponseWriter, r *http.Request) {
	renderAdminContactNotifications(w, r, http.StatusOK, "")
}

func renderAdminContactNotifications(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		if errorKey == "" {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
			return
		}
		cfg = config.DefaultAppConfig()
	}
	roles := []contactWebhookFormRole{
		{Key: "admin", TitleKey: "admin.notify.admin_role", Email: cfg.Server.Contact.Admin.Email, Transports: contactWebhookTransportsFor(cfg.Server.Contact.Admin)},
		{Key: "security", TitleKey: "admin.notify.security_role", Email: cfg.Server.Contact.Security.Email, Transports: contactWebhookTransportsFor(cfg.Server.Contact.Security)},
		{Key: "abuse", TitleKey: "admin.notify.abuse_role", Email: cfg.Server.Contact.Abuse.Email, Transports: contactWebhookTransportsFor(cfg.Server.Contact.Abuse)},
		{Key: "general", TitleKey: "admin.notify.general_role", Email: cfg.Server.Contact.General.Email, Transports: contactWebhookTransportsFor(cfg.Server.Contact.General)},
	}
	data := map[string]interface{}{
		"title": Translate(r, "admin.notify.title"), "page": "contact", "roles": roles, "dpo": cfg.Server.Contact.DPO, "flash": TakeFlash(w, r),
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_notify.tmpl", AdminTemplateData(r, data))
}

func contactWebhookTransportsFor(role config.ContactRoleConfig) []contactWebhookFormTransport {
	transports := make([]contactWebhookFormTransport, 0, len(contactWebhookTransports))
	for _, name := range contactWebhookTransports {
		transports = append(transports, contactWebhookFormTransport{Name: name, URL: role.Webhooks[name]})
	}
	sort.Slice(transports, func(i, j int) bool { return transports[i].Name < transports[j].Name })
	return transports
}

// SaveAdminContactNotifications updates one role and keeps endpoint URLs in secrets.yml.
func SaveAdminContactNotifications(w http.ResponseWriter, r *http.Request) {
	target := adminPagePath(r, "/contact")
	fail := func(status int, key string) { renderAdminContactNotifications(w, r, status, key) }
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, "errors.invalid_request")
		return
	}
	allowed := map[string]bool{"csrf_token": true, "role": true, "email": true, "dpo_name": true, "dpo_email": true}
	for _, transport := range contactWebhookTransports {
		allowed["webhook_"+transport] = true
	}
	for name := range r.PostForm {
		if !allowed[name] {
			fail(http.StatusBadRequest, "errors.invalid_request")
			return
		}
	}
	roleName := strings.ToLower(strings.TrimSpace(r.PostFormValue("role")))
	if !validContactRole(roleName) {
		fail(http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	current := config.GetGlobalConfig()
	if current == nil {
		fail(http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	encoded, err := yaml.Marshal(current)
	var next config.AppConfig
	if err == nil {
		err = yaml.Unmarshal(encoded, &next)
	}
	if err != nil {
		fail(http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	contactRole := contactRoleConfig(&next.Server.Contact, roleName)
	if contactRole == nil {
		fail(http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	email := strings.TrimSpace(r.PostFormValue("email"))
	if email != "" {
		parsed, parseErr := mail.ParseAddress(email)
		if parseErr != nil || parsed.Address != email || strings.ContainsAny(email, "\r\n") {
			fail(http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
	}
	contactRole.Email = email
	if roleName == "general" {
		dpoEmail := strings.TrimSpace(r.PostFormValue("dpo_email"))
		if dpoEmail != "" {
			parsed, parseErr := mail.ParseAddress(dpoEmail)
			if parseErr != nil || parsed.Address != dpoEmail || strings.ContainsAny(dpoEmail, "\\r\\n") {
				fail(http.StatusUnprocessableEntity, "errors.validation_failed")
				return
			}
		}
		next.Server.Contact.DPO.Email = dpoEmail
		next.Server.Contact.DPO.Name = strings.TrimSpace(r.PostFormValue("dpo_name"))
	}
	if contactRole.Webhooks == nil {
		contactRole.Webhooks = make(map[string]string)
	}
	var removed []string
	for _, transport := range contactWebhookTransports {
		if !r.PostForm.Has("webhook_" + transport) {
			continue
		}
		endpoint := strings.TrimSpace(r.PostFormValue("webhook_" + transport))
		if err := service.ValidateContactWebhookURL(endpoint); err != nil {
			fail(http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
		urlKey := fmt.Sprintf("contact.%s.webhooks_%s", roleName, transport)
		secretKey := urlKey + "_secret"
		if endpoint == "" {
			delete(contactRole.Webhooks, transport)
			removed = append(removed, urlKey, secretKey)
			continue
		}
		if err := config.WriteSecret(urlKey, endpoint); err != nil {
			fail(http.StatusInternalServerError, "errors.common.internal_error")
			return
		}
		contactRole.Webhooks[transport] = endpoint
	}
	if err := config.SaveConfig(&next); err != nil {
		fail(http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	for _, key := range removed {
		if err := config.DeleteSecret(key); err != nil {
			fail(http.StatusInternalServerError, "errors.common.internal_error")
			return
		}
	}
	if err := config.EnsureContactWebhookSecrets(&next); err != nil {
		fail(http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	reloaded, err := config.LoadConfig()
	if err != nil {
		fail(http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	config.SetGlobalConfig(reloaded)
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// TestAdminContactWebhooks sends a sample event through every configured transport for a role.
func TestAdminContactWebhooks(w http.ResponseWriter, r *http.Request) {
	role := strings.ToLower(strings.TrimSpace(r.FormValue("role")))
	cfg := config.GetGlobalConfig()
	if cfg == nil || !validContactRole(role) {
		renderAdminContactNotifications(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	message := service.ContactWebhookMessage{
		Event: "notify.webhook_test", Subject: Translate(r, "admin.notify.test_action"),
		Body: Translate(r, "admin.notify.test_action"), Severity: "info",
		ProjectName: "wthr", ProjectVersion: Version, AppURL: util.BuildURL(r, "/"),
	}
	count, err := service.DispatchContactWebhooks(r.Context(), cfg.Server.Contact, role, message)
	if err != nil || count == 0 {
		renderAdminContactNotifications(w, r, http.StatusBadGateway, "flash.settings_save_failed")
		return
	} else {
		SetFlash(w, r, "success", "flash.settings_saved")
	}
	http.Redirect(w, r, adminPagePath(r, "/contact"), http.StatusSeeOther)
}

func validContactRole(role string) bool {
	switch role {
	case "admin", "security", "abuse", "general":
		return true
	default:
		return false
	}
}

func contactRoleConfig(contact *config.ContactConfig, role string) *config.ContactRoleConfig {
	switch role {
	case "admin":
		return &contact.Admin
	case "security":
		return &contact.Security
	case "abuse":
		return &contact.Abuse
	case "general":
		return &contact.General
	default:
		return nil
	}
}
