package handler

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// SaveEmailForm persists the SMTP settings submitted by the session-authenticated admin page.
func SaveEmailForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderAdminEmailForm(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		renderAdminEmailForm(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	allowed := map[string]bool{"csrf_token": true, "recipient": true, "notify.email.smtp_host": true, "notify.email.smtp_port": true, "notify.email.smtp_username": true, "notify.email.smtp_password": true, "notify.email.smtp_tls": true, "notify.email.from_name": true, "notify.email.from_email": true}
	for name := range r.PostForm {
		if !allowed[name] {
			renderAdminEmailForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
	}
	values := map[string]string{
		"notify.email.smtp_host":     r.FormValue("notify.email.smtp_host"),
		"notify.email.smtp_username": r.FormValue("notify.email.smtp_username"),
		"notify.email.smtp_tls":      r.FormValue("notify.email.smtp_tls"),
		"notify.email.from_email":    r.FormValue("notify.email.from_email"),
		"notify.email.from_name":     r.FormValue("notify.email.from_name"),
	}
	port, portErr := strconv.Atoi(r.FormValue("notify.email.smtp_port"))
	if portErr != nil || port < 1 || port > 65535 {
		renderAdminEmailForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	if tlsMode := values["notify.email.smtp_tls"]; tlsMode != "auto" && tlsMode != "starttls" && tlsMode != "tls" && tlsMode != "none" {
		renderAdminEmailForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	fromAddress := strings.TrimSpace(values["notify.email.from_email"])
	if fromAddress != "" {
		parsedAddress, addressErr := mail.ParseAddress(fromAddress)
		if addressErr != nil || parsedAddress.Address != fromAddress {
			renderAdminEmailForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
	}
	values["notify.email.smtp_port"] = strconv.Itoa(port)
	for key, value := range values {
		if err := config.WriteSetting(key, value); err != nil {
			renderAdminEmailForm(w, r, http.StatusInternalServerError, "errors.common.internal_error")
			return
		}
	}
	if password := r.FormValue("notify.email.smtp_password"); password != "" {
		if err := config.WriteSecret("notify.email.smtp_password", password); err != nil {
			renderAdminEmailForm(w, r, http.StatusInternalServerError, "errors.common.internal_error")
			return
		}
	}
	if err := service.SharedSMTPService(database.GetServerStore()).VerifyConfiguredConnection(); err != nil {
		log.Printf("WARNING: SMTP recheck after configuration update failed: %v", err)
	}
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, adminPagePath(r, "/email"), http.StatusSeeOther)
}

// SaveDatabaseForm persists validated database settings from either database page form.
func SaveDatabaseForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderAdminDatabaseForm(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		renderAdminDatabaseForm(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	allowed := map[string]bool{"csrf_token": true, "driver": true, "url": true, "token": true, "host": true, "port": true, "name": true, "username": true, "password": true, "ssl_mode": true, "db.pool.max_open": true}
	for name := range r.PostForm {
		if !allowed[name] {
			renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
	}
	if _, hasDriver := r.PostForm["driver"]; !hasDriver {
		poolText := strings.TrimSpace(r.FormValue("db.pool.max_open"))
		pool, err := strconv.Atoi(poolText)
		if err != nil || pool < 1 || pool > 100 {
			renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
		if err := config.WriteSetting("db.pool.max_open", pool); err != nil {
			renderAdminDatabaseForm(w, r, http.StatusInternalServerError, "errors.common.internal_error")
			return
		}
		SetFlash(w, r, "success", "flash.settings_saved")
		http.Redirect(w, r, adminPagePath(r, "/database"), http.StatusSeeOther)
		return
	}
	driver := strings.ToLower(strings.TrimSpace(r.FormValue("driver")))
	formToken := json.RawMessage(nil)
	if token := r.FormValue("token"); token != "" {
		formToken, _ = json.Marshal(token)
	}
	urlValue, restoreErr := restoreRedactedDatabaseURL(r.FormValue("url"))
	if restoreErr != nil {
		renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	urlValue, normalizedToken, normalizeErr := normalizeLibSQLDatabaseURL(driver, urlValue, formToken)
	if normalizeErr != nil {
		renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	formToken = normalizedToken
	sslmode := strings.TrimSpace(r.FormValue("ssl_mode"))
	port := strings.TrimSpace(r.FormValue("port"))
	portNumber := 0
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
		portNumber = n
	}
	host := strings.TrimSpace(r.FormValue("host"))
	name := strings.TrimSpace(r.FormValue("name"))
	username := strings.TrimSpace(r.FormValue("username"))
	passwordInput := json.RawMessage(nil)
	if password := r.FormValue("password"); password != "" {
		passwordInput, _ = json.Marshal(password)
	}
	if field := validateDatabaseFormSettings(serverroute.AdminDatabaseSettingsRequest{
		Driver: driver, URL: urlValue, Token: formToken, Host: host, Port: portNumber,
		Name: name, Username: username, Password: passwordInput, SSLMode: sslmode,
	}); field != "" {
		renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	pool := 0
	if poolText := strings.TrimSpace(r.FormValue("db.pool.max_open")); poolText != "" {
		var parseErr error
		pool, parseErr = strconv.Atoi(poolText)
		if parseErr != nil || pool < 1 || pool > 100 {
			renderAdminDatabaseForm(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
	}
	if password := r.FormValue("password"); password != "" {
		if err := config.WriteSecret("db.password", password); err != nil {
			renderAdminDatabaseForm(w, r, http.StatusInternalServerError, "errors.common.internal_error")
			return
		}
	}
	if err := writeDatabaseSecret("db.token", formToken); err != nil {
		renderAdminDatabaseForm(w, r, http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	values := map[string]interface{}{
		"db.driver": driver, "db.host": host,
		"db.name": name, "db.username": username, "db.sslmode": sslmode,
		"db.port": portNumber,
	}
	if err := writeDatabaseURLSetting(urlValue); err != nil {
		renderAdminDatabaseForm(w, r, http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	for key, value := range values {
		if err := config.WriteSetting(key, value); err != nil {
			renderAdminDatabaseForm(w, r, http.StatusInternalServerError, "errors.common.internal_error")
			return
		}
	}
	if pool > 0 {
		if err := config.WriteSetting("db.pool.max_open", pool); err != nil {
			renderAdminDatabaseForm(w, r, http.StatusInternalServerError, "errors.common.internal_error")
			return
		}
	}
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, adminPagePath(r, "/database"), http.StatusSeeOther)
}

func writeDatabaseURLSetting(value string) error {
	if err := config.WriteSetting("db.url", value); err != nil {
		return err
	}
	storedSecret, err := config.ReadSecret("db.url")
	if err != nil {
		return err
	}
	if storedSecret != value {
		return config.DeleteSecret("db.url")
	}
	return nil
}

func validateDatabaseFormSettings(request serverroute.AdminDatabaseSettingsRequest) string {
	return validateDatabaseSettings(request)
}

func renderAdminEmailForm(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	value := func(key, fallback string) string {
		if v, ok, err := config.ReadSetting(key); err == nil && ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
		return fallback
	}
	data := map[string]interface{}{"title": "Email Settings - Admin", "page": "email", "breadcrumb": "Email", "flash": TakeFlash(w, r),
		"smtp_enabled": value("notify.email.smtp_host", "") != "", "smtp_host": value("notify.email.smtp_host", ""),
		"smtp_port": value("notify.email.smtp_port", "587"), "smtp_username": value("notify.email.smtp_username", ""),
		"smtp_from_address": value("notify.email.from_email", ""), "smtp_from_name": value("notify.email.from_name", ""),
		"smtp_tls": value("notify.email.smtp_tls", "auto"), "admin_email": "", "form_error": Translate(r, errorKey)}
	if adminValue, ok := reqctx.GetValue(r.Context(), "admin"); ok {
		if admin, ok := adminValue.(*model.Admin); ok && admin != nil {
			data["admin_email"] = admin.Email
		}
	}
	middleware.RenderHTML(w, r, status, "admin/admin_email.tmpl", AdminTemplateData(r, data))
}

func renderAdminDatabaseForm(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	value := func(key, fallback string) string {
		if v, ok, err := config.ReadSetting(key); err == nil && ok {
			return fmt.Sprint(v)
		}
		return fallback
	}
	driver := value("db.driver", "sqlite")
	host, port, name, username, connectionURL, sslmode := value("db.host", ""), value("db.port", ""), value("db.name", ""), value("db.username", ""), SafeDatabaseURL(value("db.url", "")), value("db.sslmode", "")
	if r.Method == http.MethodPost {
		for key, target := range map[string]*string{"driver": &driver, "host": &host, "port": &port, "name": &name, "username": &username, "url": &connectionURL, "ssl_mode": &sslmode} {
			if submitted, ok := r.PostForm[key]; ok && len(submitted) > 0 {
				*target = submitted[0]
			}
		}
	}
	connectionURL = SafeDatabaseURL(connectionURL)
	data := map[string]interface{}{"title": "Database & Cache - Admin", "page": "database", "breadcrumb": "Database", "flash": TakeFlash(w, r),
		"database_driver": driver, "database_current_driver": driver, "database_host": host, "database_port": port,
		"database_name": name, "database_username": username, "database_url": connectionURL, "database_sslmode": sslmode,
		"database_pool_size": value("db.pool.max_open", "25"),
		"database_status":    "admin.database.status.unavailable", "cache_status": "admin.database.status.disabled", "cache_type": "none",
		"form_error": ""}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	if notice, ok := reqctx.GetValue(r.Context(), "databaseTestNotice"); ok {
		if key, ok := notice.(string); ok {
			data["connection_test_notice"] = Translate(r, key)
		}
	}
	middleware.RenderHTML(w, r, status, "admin/admin_database.tmpl", AdminTemplateData(r, data))
}

// SafeDatabaseURL returns a display-safe database URL or native connection string.
func SafeDatabaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "://") && strings.Contains(trimmed, "=") {
		masked := regexp.MustCompile(`(?i)(password|pwd)\s*=\s*(?:'[^']*'|"[^"]*"|\{[^}]*\}|[^;\s&]+)`).ReplaceAllString(raw, "$1=********")
		return masked
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "[redacted database connection string]"
	}
	redacted := false
	if parsed.User != nil {
		if password, hasPassword := parsed.User.Password(); hasPassword && password != "" {
			parsed.User = url.UserPassword(parsed.User.Username(), "********")
			redacted = true
		}
	}
	if strings.EqualFold(parsed.Scheme, "libsql") || strings.EqualFold(parsed.Scheme, "http") || strings.EqualFold(parsed.Scheme, "https") {
		if parsed.RawQuery != "" || parsed.ForceQuery {
			parsed.RawQuery = ""
			parsed.ForceQuery = false
			redacted = true
		}
		if !redacted {
			return raw
		}
		return strings.ReplaceAll(parsed.String(), "%2A%2A%2A%2A%2A%2A%2A%2A", "********")
	}
	query := parsed.Query()
	for key := range query {
		switch strings.ToLower(key) {
		case "password", "pwd", "token", "authtoken", "auth_token", "jwt":
			for index := range query[key] {
				query[key][index] = "********"
			}
			redacted = true
		}
	}
	if !redacted {
		return raw
	}
	parsed.RawQuery = query.Encode()
	return strings.ReplaceAll(parsed.String(), "%2A%2A%2A%2A%2A%2A%2A%2A", "********")
}

func restoreRedactedDatabaseURL(raw string) (string, error) {
	if !strings.Contains(raw, "********") {
		return raw, nil
	}
	var saved string
	if value, exists, err := config.ReadSetting("db.url"); err != nil {
		return "", err
	} else if exists {
		saved = fmt.Sprint(value)
	}
	if saved == "" {
		secret, err := config.ReadSecret("db.url")
		if err != nil {
			return "", err
		}
		saved = secret
	}
	if saved == "" {
		return "", fmt.Errorf("redacted database URL has no stored credential")
	}
	if SafeDatabaseURL(saved) == raw {
		return saved, nil
	}
	return "", fmt.Errorf("redacted database URL can only be saved unchanged")
}

func normalizeLibSQLDatabaseURL(driver, raw string, token json.RawMessage) (string, json.RawMessage, error) {
	if driver != "libsql" {
		return raw, token, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", token, fmt.Errorf("invalid libSQL URL")
	}
	query := parsed.Query()
	urlToken := ""
	removed := make([]string, 0, len(query))
	for key, values := range query {
		lower := strings.ToLower(key)
		switch lower {
		case "authtoken", "auth_token", "jwt":
			if urlToken == "" && len(values) > 0 {
				urlToken = values[0]
			}
		default:
			removed = append(removed, key)
		}
	}
	if len(removed) > 0 {
		sort.Strings(removed)
		log.Printf("WARNING: database libSQL URL parameters were removed: %s", strings.Join(removed, ","))
	}
	parsed.RawQuery = ""
	parsed.ForceQuery = false

	secretValue, secretPresent, secretErr := parseDatabaseSecret(token)
	if secretErr != nil {
		return "", token, secretErr
	}
	if !secretPresent || secretValue != nil && *secretValue == "" {
		stored, readErr := config.ReadSecret("db.token")
		if readErr != nil {
			return "", token, readErr
		}
		if stored != "" {
			if urlToken != "" && stored != urlToken {
				log.Printf("WARNING: database libSQL URL token did not match saved key db.token; saved key was retained")
			}
		} else if urlToken != "" {
			encoded, marshalErr := json.Marshal(urlToken)
			if marshalErr != nil {
				return "", token, marshalErr
			}
			token = encoded
		}
	}
	return parsed.String(), token, nil
}

// SaveMetricsForm persists the metrics page's plain HTML form.
func SaveMetricsForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderAdminMetricsPage(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		renderAdminMetricsPage(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	allowed := map[string]bool{"csrf_token": true, "metrics.enabled": true, "metrics.root.enabled": true, "metrics.include_system": true, "metrics.include_runtime": true, "metrics.allow_unauthenticated": true, "metrics.loki.max_entries": true, "metrics.loki.max_age": true, "metrics.loki.enabled": true, "metrics.loki.debug": true, "metrics.loki.url": true, "metrics.loki.tenant": true, "metrics.loki.environment": true, "metrics.loki.username": true, "metrics.loki.password": true, "metrics.loki.token.push": true, "clear_loki_credentials": true, "metrics.prometheus.token": true, "metrics.grafana.token": true, "metrics.loki.token.pull": true}
	for name := range r.PostForm {
		if !allowed[name] {
			renderAdminMetricsPage(w, r, http.StatusBadRequest, "errors.invalid_request")
			return
		}
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		renderAdminMetricsPage(w, r, http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	next := cfg.Server.Metrics
	next.Enabled = checkedAdminFormValue(r, "metrics.enabled")
	next.Root.Enabled = checkedAdminFormValue(r, "metrics.root.enabled")
	next.IncludeSystem = checkedAdminFormValue(r, "metrics.include_system")
	next.IncludeRuntime = checkedAdminFormValue(r, "metrics.include_runtime")
	next.Auth.AllowUnauthenticated = checkedAdminFormValue(r, "metrics.allow_unauthenticated")
	if n, err := strconv.Atoi(r.FormValue("metrics.loki.max_entries")); err != nil || n < 1 {
		renderAdminMetricsPage(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	} else {
		next.Loki.MaxEntries = n
	}
	if age := r.FormValue("metrics.loki.max_age"); age != "" {
		next.Loki.MaxAge = age
	}
	next.Loki.Enabled = checkedAdminFormValue(r, "metrics.loki.enabled")
	next.Loki.Debug = checkedAdminFormValue(r, "metrics.loki.debug")
	next.Loki.URL = strings.TrimSpace(r.FormValue("metrics.loki.url"))
	next.Loki.Tenant = strings.TrimSpace(r.FormValue("metrics.loki.tenant"))
	next.Loki.Environment = strings.TrimSpace(r.FormValue("metrics.loki.environment"))
	if next.Loki.Enabled {
		if err := util.ValidateLokiPushURL(next.Loki.URL); err != nil {
			renderAdminMetricsPage(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
	}
	if !checkedAdminFormValue(r, "clear_loki_credentials") {
		username, _, readErr := config.ReadSetting("metrics.loki.username")
		if readErr != nil {
			renderAdminMetricsPage(w, r, http.StatusInternalServerError, "errors.common.internal_error")
			return
		}
		password, _, readErr := config.ReadSetting("metrics.loki.password")
		if readErr != nil {
			renderAdminMetricsPage(w, r, http.StatusInternalServerError, "errors.common.internal_error")
			return
		}
		token, _, readErr := config.ReadSetting("metrics.loki.token.push")
		if readErr != nil {
			renderAdminMetricsPage(w, r, http.StatusInternalServerError, "errors.common.internal_error")
			return
		}
		userValue, _ := username.(string)
		passwordValue, _ := password.(string)
		tokenValue, _ := token.(string)
		if entered := strings.TrimSpace(r.FormValue("metrics.loki.username")); entered != "" {
			userValue = entered
		}
		if entered := strings.TrimSpace(r.FormValue("metrics.loki.password")); entered != "" {
			passwordValue = entered
		}
		if entered := strings.TrimSpace(r.FormValue("metrics.loki.token.push")); entered != "" {
			tokenValue = entered
		}
		if credentialErr := util.ValidateLokiCredentials(tokenValue, userValue, passwordValue); credentialErr != nil {
			renderAdminMetricsPage(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
	}
	if next.Auth.Tokens == nil {
		next.Auth.Tokens = map[string]string{}
	}
	for service, key := range map[string]string{"prometheus": "metrics.prometheus.token", "grafana": "metrics.grafana.token", "loki": "metrics.loki.token.pull"} {
		if token := r.FormValue(key); token != "" {
			next.Auth.Tokens[service] = token
		}
	}
	if errs := config.UpdateMetricsConfig(next); len(errs) > 0 {
		renderAdminMetricsPage(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	var err error
	if checkedAdminFormValue(r, "clear_loki_credentials") {
		for _, key := range []string{"metrics.loki.token.push", "metrics.loki.username", "metrics.loki.password"} {
			if deleteErr := config.DeleteSetting(key); deleteErr != nil {
				err = deleteErr
				break
			}
		}
	} else {
		for field, key := range map[string]string{"metrics.loki.token.push": "metrics.loki.token.push", "metrics.loki.username": "metrics.loki.username", "metrics.loki.password": "metrics.loki.password"} {
			if value := strings.TrimSpace(r.FormValue(field)); value != "" {
				if writeErr := config.WriteSetting(key, value); writeErr != nil {
					err = writeErr
					break
				}
			}
		}
	}
	if err == nil {
		err = util.ReconfigureProcessLoki()
	}
	if err != nil {
		renderAdminMetricsPage(w, r, http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, adminPagePath(r, "/metrics"), http.StatusSeeOther)
}

func ShowAdminMetricsPage(w http.ResponseWriter, r *http.Request) {
	renderAdminMetricsPage(w, r, http.StatusOK, "")
}

func renderAdminMetricsPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	metrics := config.DefaultMetricsConfig()
	if cfg := config.GetGlobalConfig(); cfg != nil {
		metrics = cfg.Server.Metrics
	}
	data := map[string]interface{}{"title": Translate(r, "admin.metrics.title"), "page": "metrics", "breadcrumb": Translate(r, "admin.metrics.title"), "flash": TakeFlash(w, r), "metrics_enabled": metrics.Enabled, "metrics_root_alias_enabled": metrics.Root.Enabled, "metrics_allow_unauthenticated": metrics.Auth.AllowUnauthenticated, "metrics_include_system": metrics.IncludeSystem, "metrics_include_runtime": metrics.IncludeRuntime, "metrics_loki_max_entries": metrics.Loki.MaxEntries, "metrics_loki_max_age": metrics.Loki.MaxAge, "metrics_loki_push_enabled": metrics.Loki.Enabled, "metrics_loki_debug": metrics.Loki.Debug, "metrics_loki_url": metrics.Loki.URL, "metrics_loki_tenant": metrics.Loki.Tenant, "metrics_loki_environment": metrics.Loki.Environment}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_metrics.tmpl", AdminTemplateData(r, data))
}

func checkedAdminFormValue(r *http.Request, key string) bool {
	values := r.PostForm[key]
	if len(values) == 0 {
		return false
	}
	value := strings.TrimSpace(values[len(values)-1])
	return value != "" && value != "0" && !strings.EqualFold(value, "false")
}
