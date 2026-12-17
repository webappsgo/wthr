package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

// TestSMTPEmailForm sends the configured SMTP test message to the signed-in
// administrator's email address using a normal session-authenticated form.
func TestSMTPEmailForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderAdminEmailForm(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		renderAdminEmailForm(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	recipient := strings.TrimSpace(r.FormValue("recipient"))
	parsed, err := mail.ParseAddress(recipient)
	if err != nil || parsed.Address != recipient {
		renderAdminEmailForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	smtp := service.SharedSMTPService(database.GetServerStore())
	if err := smtp.VerifyConfiguredConnection(); err != nil {
		log.Printf("WARNING: SMTP test email connection verification failed: %v", err)
		renderAdminEmailForm(w, r, http.StatusServiceUnavailable, "errors.service_unavailable")
		return
	}
	if err := smtp.SendTestEmail(recipient); err != nil {
		log.Printf("WARNING: SMTP test email delivery failed: %v", err)
		renderAdminEmailForm(w, r, http.StatusBadGateway, "errors.common.internal_error")
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/email"), "flash.test_email_sent", "flash.test_email_failed", nil)
}

// AutoDetectSMTPForm runs the configured SMTP discovery and returns to the
// email page with a one-shot status message.
func AutoDetectSMTPForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderAdminEmailForm(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		renderAdminEmailForm(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	for name := range r.PostForm {
		if name != "csrf_token" {
			renderAdminEmailForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
	}
	smtp := service.SharedSMTPService(database.GetServerStore())
	found, err := smtp.AutoDetect()
	if err == nil && !found {
		err = fmt.Errorf("no SMTP server detected")
	}
	if err != nil {
		status := http.StatusServiceUnavailable
		if found {
			status = http.StatusBadGateway
		}
		renderAdminEmailForm(w, r, status, "errors.service_unavailable")
		return
	}
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, adminPagePath(r, "/email"), http.StatusSeeOther)
}

// DatabaseActionForm dispatches the existing, bounded database/cache
// operations from a session-authenticated HTML form and uses POST/redirect/GET.
func DatabaseActionForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderAdminDatabaseForm(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		renderAdminDatabaseForm(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	for name := range r.PostForm {
		if name != "csrf_token" && name != "operation" {
			renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
	}
	var operation func(http.ResponseWriter, *http.Request)
	switch r.FormValue("operation") {
	case "optimize":
		operation = OptimizeDatabase
	case "vacuum":
		operation = VacuumDatabase
	case "clear-cache":
		operation = ClearCache
	default:
		renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	result := httptest.NewRecorder()
	operation(result, r)
	if result.Code < http.StatusOK || result.Code >= http.StatusMultipleChoices {
		log.Printf("WARNING: admin database %s operation failed: HTTP %d", r.FormValue("operation"), result.Code)
		renderAdminDatabaseForm(w, r, result.Code, "errors.common.internal_error")
		return
	}
	successKey := "flash.settings_saved"
	if r.FormValue("operation") == "vacuum" {
		successKey = "admin.database.vacuum_queued"
	}
	redirectAdminForm(w, r, adminPagePath(r, "/database"), successKey, "flash.settings_save_failed", nil)
}

// TestDatabaseConfigForm validates connection settings entered in the database
// settings form without saving them. It matches the existing API's validation
// contract and never includes credentials in the response or redirect.
func TestDatabaseConfigForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderAdminDatabaseForm(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		renderAdminDatabaseForm(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	allowed := map[string]bool{"csrf_token": true, "driver": true, "url": true, "token": true, "host": true, "port": true, "name": true, "username": true, "password": true, "ssl_mode": true}
	for name := range r.PostForm {
		if !allowed[name] {
			renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
	}
	request := serverroute.AdminDatabaseSettingsRequest{
		Driver: strings.ToLower(strings.TrimSpace(r.FormValue("driver"))), URL: strings.TrimSpace(r.FormValue("url")),
		Host: strings.TrimSpace(r.FormValue("host")), Name: strings.TrimSpace(r.FormValue("name")),
		Username: strings.TrimSpace(r.FormValue("username")), SSLMode: strings.TrimSpace(r.FormValue("ssl_mode")),
	}
	if port := strings.TrimSpace(r.FormValue("port")); port != "" {
		parsedPort, err := strconv.Atoi(port)
		if err != nil {
			renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
		request.Port = parsedPort
	}
	if password := r.FormValue("password"); password != "" {
		request.Password, _ = json.Marshal(password)
	}
	if token := r.FormValue("token"); token != "" {
		request.Token, _ = json.Marshal(token)
	}
	restoredURL, restoreErr := restoreRedactedDatabaseURL(request.URL)
	if restoreErr != nil {
		renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	request.URL = restoredURL
	normalizedURL, normalizedToken, err := normalizeLibSQLDatabaseURL(request.Driver, request.URL, request.Token)
	if err != nil {
		renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	request.URL, request.Token = normalizedURL, normalizedToken
	if field := validateDatabaseFormSettings(request); field != "" {
		renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	password, _, err := resolveDatabaseSecret("db.password", request.Password)
	if err != nil {
		renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	token, _, err := resolveDatabaseSecret("db.token", request.Token)
	if err != nil {
		renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	if request.Driver == "sqlite" && request.URL == "" {
		store := database.GetServerStore()
		if store == nil || store.Probe(r.Context()) != nil {
			renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
	} else {
		remote, err := database.OpenConfiguredServerWithToken(request.Driver, request.URL, request.Host, request.Port, request.Name, request.Username, password, token, request.SSLMode)
		if err != nil {
			renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err := remote.PingContext(ctx); err != nil {
			_ = remote.Close()
			renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
		if err := remote.Close(); err != nil {
			renderAdminDatabaseForm(w, r, http.StatusInternalServerError, "errors.common.internal_error")
			return
		}
	}
	r = r.WithContext(reqctx.SetValue(r.Context(), "databaseTestNotice", "admin.database.connection_test_succeeded"))
	renderAdminDatabaseForm(w, r, http.StatusOK, "")
}
