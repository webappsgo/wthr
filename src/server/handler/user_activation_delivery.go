package handler

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/service"
)

func sendUserActivationEmail(r *http.Request, email, activationURL string) error {
	smtp := service.SharedSMTPService(database.GetServerStore())
	if err := smtp.LoadConfig(); err != nil || !smtp.IsEnabled() {
		return fmt.Errorf("email delivery is unavailable")
	}
	lang := "en"
	if localization := i18n.GetGlobalI18n(); localization != nil && r != nil {
		lang = localization.ParseAcceptLanguage(r.Header.Get("Accept-Language"))
	}
	appName := "wthr"
	origin, _ := url.Parse(activationURL)
	if cfg := config.GetGlobalConfig(); cfg != nil && strings.TrimSpace(cfg.Server.Branding.Title) != "" {
		appName = strings.TrimSpace(cfg.Server.Branding.Title)
	}
	subject, body, err := service.RenderEmailTemplate("user_welcome", lang, map[string]any{
		"app_name":        appName,
		"app_url":         activationURL,
		"fqdn":            origin.Hostname(),
		"recipient_email": email,
		"activation_link": activationURL,
		"expires":         "24 hours",
		"timestamp":       time.Now().UTC().Format(time.RFC1123),
	})
	if err != nil {
		return err
	}
	return smtp.SendEmail(email, subject, body)
}
