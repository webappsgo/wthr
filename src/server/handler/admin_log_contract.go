package handler

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/privilege"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

var customLogVariablePattern = regexp.MustCompile(`\{([^{}]+)\}`)
var errLogExportTooLarge = errors.New("log export exceeds 100 MiB")

var customLogVariables = map[string]bool{
	"time": true, "date": true, "datetime": true, "remote_ip": true,
	"method": true, "path": true, "query": true, "status": true,
	"bytes": true, "latency": true, "latency_ms": true,
	"user_agent": true, "referer": true, "request_id": true, "fqdn": true,
	"protocol": true, "tls_version": true, "country": true, "asn": true,
}

var logFormatChoices = map[string][]string{
	"access": {"apache", "nginx", "json", "custom"},
	"server": {"text", "json"}, "error": {"text", "json"},
	"audit": {"json"}, "security": {"fail2ban", "syslog", "cef", "json", "text"},
	"debug": {"text", "json"},
}

func (h *LoggingHandler) GetSettings(w http.ResponseWriter, r *http.Request) {
	result, err := currentAdminLogSettings()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.internal_error"))
		return
	}
	RespondData(w, r, result)
}

func currentAdminLogSettings() (route.AdminLogSettingsResponse, error) {
	result := route.AdminLogSettingsResponse{AllowedTypes: make(map[string][]string, len(logFormatChoices))}
	defaults := map[string]string{"access": "apache", "server": "text", "error": "text", "audit": "json", "security": "fail2ban", "debug": "text"}
	for kind, allowed := range logFormatChoices {
		value, exists, err := config.ReadSetting("log." + kind + ".type")
		if err != nil {
			return result, err
		}
		current := defaults[kind]
		if text, ok := value.(string); exists && ok && text != "" {
			current = text
		}
		result.AllowedTypes[kind] = append([]string(nil), allowed...)
		switch kind {
		case "access":
			result.Log.Access = route.AdminLogAccessSettings{Type: current, Custom: readLoggingString("log.access.custom", "")}
		case "server":
			result.Log.Server = route.AdminLogKindSettings{Type: current}
		case "error":
			result.Log.Error = route.AdminLogKindSettings{Type: current}
		case "audit":
			result.Log.Audit = route.AdminLogKindSettings{Type: current}
		case "security":
			result.Log.Security = route.AdminLogKindSettings{Type: current}
		case "debug":
			result.Log.Debug = route.AdminLogKindSettings{Type: current}
		}
	}
	result.Log.Custom = readLoggingString("log.custom", "")
	if value, exists, err := config.ReadSetting("log.compress"); err != nil {
		return result, err
	} else if exists {
		result.Log.Compress, _ = value.(bool)
	}
	syslog, err := readSyslogConfiguration()
	if err != nil {
		return result, err
	}
	syslog.TLSCAFile = logSettingsTLSFileName(syslog.TLSCAFile)
	syslog.TLSClientCertFile = logSettingsTLSFileName(syslog.TLSClientCertFile)
	syslog.TLSClientKeyFile = logSettingsTLSFileName(syslog.TLSClientKeyFile)
	result.Log.Syslog = syslog
	return result, nil
}

func (h *LoggingHandler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	var raw map[string]json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	if field := unknownLogSettingsField(raw); field != "" {
		logSettingsValidationError(w, r, field)
		return
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	var patch route.AdminLogSettingsPatch
	if err := json.Unmarshal(encoded, &patch); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	updates := make(map[string]any)
	if patch.Log == nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]any{"field": "log"})
		return
	}
	values := patch.Log
	for kind, item := range map[string]*route.AdminLogKindPatch{
		"access": values.Access, "server": values.Server, "error": values.Error,
		"audit": values.Audit, "security": values.Security, "debug": values.Debug,
	} {
		if item == nil {
			continue
		}
		if item.Type != nil {
			if !containsString(logFormatChoices[kind], *item.Type) {
				logSettingsValidationError(w, r, "log."+kind+".type")
				return
			}
			updates["log."+kind+".type"] = *item.Type
		}
		if item.Custom != nil {
			if kind != "access" {
				logSettingsValidationError(w, r, "log."+kind+".custom")
				return
			}
			if err := validateCustomLogFormat(*item.Custom); err != nil {
				logSettingsValidationError(w, r, "log.access.custom")
				return
			}
			updates["log.access.custom"] = *item.Custom
		}
	}
	if values.Custom != nil {
		if err := validateCustomLogFormat(*values.Custom); err != nil {
			logSettingsValidationError(w, r, "log.custom")
			return
		}
		updates["log.custom"] = *values.Custom
	}
	if values.Compress != nil {
		updates["log.compress"] = *values.Compress
	}
	currentSyslog, err := readSyslogConfiguration()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.internal_error"))
		return
	}
	if values.Syslog != nil {
		applySyslogPatch(&currentSyslog, values.Syslog)
		if err := validateSyslogConfiguration(currentSyslog); err != nil {
			logSettingsValidationError(w, r, "log.syslog")
			return
		}
		appendSyslogUpdates(updates, *values.Syslog)
	}
	if len(updates) == 0 {
		h.GetSettings(w, r)
		return
	}
	keys := make([]string, 0, len(updates))
	previous := make(map[string]logSettingSnapshot, len(updates))
	for key := range updates {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value, exists, readErr := config.ReadSetting(key)
		if readErr != nil {
			InternalError(w, r, Translate(r, "errors.internal_error"))
			return
		}
		previous[key] = logSettingSnapshot{value: value, exists: exists}
	}
	changed := make([]string, 0, len(keys))
	for _, key := range keys {
		if err := config.WriteSetting(key, updates[key]); err != nil {
			rollbackLogSettings(previous, changed)
			InternalError(w, r, Translate(r, "errors.internal_error"))
			return
		}
		changed = append(changed, key)
	}
	if values.Syslog != nil {
		if err := util.ReconfigureProcessSyslog(); err != nil {
			rollbackLogSettings(previous, changed)
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]any{"field": "log.syslog"})
			return
		}
	}
	auditLogSettingsUpdated(r, keys)
	h.GetSettings(w, r)
}

func unknownLogSettingsField(body map[string]json.RawMessage) string {
	allowedTop := map[string]bool{"log": true}
	for key := range body {
		if !allowedTop[key] {
			return key
		}
	}
	var log map[string]json.RawMessage
	if json.Unmarshal(body["log"], &log) != nil {
		return ""
	}
	allowedLog := map[string]bool{"access": true, "server": true, "error": true, "audit": true, "security": true, "debug": true, "custom": true, "compress": true, "syslog": true}
	for key, value := range log {
		if !allowedLog[key] {
			return "log." + key
		}
		if key == "syslog" {
			var fields map[string]json.RawMessage
			if json.Unmarshal(value, &fields) != nil {
				continue
			}
			allowed := map[string]bool{"enabled": true, "forward_debug": true, "address": true, "transport": true, "app_name": true, "facility": true, "tls_verify_peer": true, "tls_ca_file": true, "tls_client_cert_file": true, "tls_client_key_file": true}
			for field := range fields {
				if !allowed[field] {
					return "log.syslog." + field
				}
			}
			continue
		}
		if _, isKind := logFormatChoices[key]; isKind {
			var fields map[string]json.RawMessage
			if json.Unmarshal(value, &fields) != nil {
				continue
			}
			for field := range fields {
				if field == "type" || key == "access" && field == "custom" {
					continue
				}
				return "log." + key + "." + field
			}
		}
	}
	return ""
}

type logSettingSnapshot struct {
	value  any
	exists bool
}

func rollbackLogSettings(previous map[string]logSettingSnapshot, keys []string) {
	for index := len(keys) - 1; index >= 0; index-- {
		key := keys[index]
		var err error
		if previous[key].exists {
			err = config.WriteSetting(key, previous[key].value)
		} else {
			err = config.DeleteSetting(key)
		}
		if err != nil {
			log.Printf("logging configuration rollback failed setting=%s: %v", key, err)
		}
	}
}

func logSettingsValidationError(w http.ResponseWriter, r *http.Request, key string) {
	RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]any{"field": key})
}

func readLoggingString(key, fallback string) string {
	value, exists, err := config.ReadSetting(key)
	if err == nil && exists {
		if text, ok := value.(string); ok {
			return text
		}
	}
	return fallback
}

func validateCustomLogFormat(value string) error {
	if len(value) > 4096 {
		return errors.New("custom log format is too long")
	}
	for _, match := range customLogVariablePattern.FindAllStringSubmatch(value, -1) {
		if !customLogVariables[match[1]] {
			return fmt.Errorf("unknown custom log variable %q", match[1])
		}
	}
	stripped := customLogVariablePattern.ReplaceAllString(value, "")
	if strings.ContainsAny(stripped, "{}") {
		return errors.New("malformed custom log variable")
	}
	return nil
}

func applySyslogPatch(value *route.AdminSyslogConfiguration, patch *route.AdminSyslogSettingsPatch) {
	if patch.Enabled != nil {
		value.Enabled = *patch.Enabled
	}
	if patch.ForwardDebug != nil {
		value.ForwardDebug = *patch.ForwardDebug
	}
	if patch.Address != nil {
		value.Address = *patch.Address
	}
	if patch.Transport != nil {
		value.Transport = *patch.Transport
	}
	if patch.AppName != nil {
		value.AppName = *patch.AppName
	}
	if patch.Facility != nil {
		value.Facility = *patch.Facility
	}
	if patch.TLSVerifyPeer != nil {
		value.TLSVerifyPeer = *patch.TLSVerifyPeer
	}
	if patch.TLSCAFile != nil {
		value.TLSCAFile = *patch.TLSCAFile
	}
	if patch.TLSClientCertFile != nil {
		value.TLSClientCertFile = *patch.TLSClientCertFile
	}
	if patch.TLSClientKeyFile != nil {
		value.TLSClientKeyFile = *patch.TLSClientKeyFile
	}
}

func appendSyslogUpdates(updates map[string]any, patch route.AdminSyslogSettingsPatch) {
	if patch.Enabled != nil {
		updates["log.syslog.enabled"] = *patch.Enabled
	}
	if patch.ForwardDebug != nil {
		updates["log.syslog.forward_debug"] = *patch.ForwardDebug
	}
	if patch.Address != nil {
		updates["log.syslog.address"] = *patch.Address
	}
	if patch.Transport != nil {
		updates["log.syslog.transport"] = *patch.Transport
	}
	if patch.AppName != nil {
		updates["log.syslog.app_name"] = *patch.AppName
	}
	if patch.Facility != nil {
		updates["log.syslog.facility"] = *patch.Facility
	}
	if patch.TLSVerifyPeer != nil {
		updates["log.syslog.tls_verify_peer"] = *patch.TLSVerifyPeer
	}
	if patch.TLSCAFile != nil {
		updates["log.syslog.tls_ca_file"] = logSettingsTLSFileName(*patch.TLSCAFile)
	}
	if patch.TLSClientCertFile != nil {
		updates["log.syslog.tls_client_cert_file"] = logSettingsTLSFileName(*patch.TLSClientCertFile)
	}
	if patch.TLSClientKeyFile != nil {
		updates["log.syslog.tls_client_key_file"] = logSettingsTLSFileName(*patch.TLSClientKeyFile)
	}
}

func auditLogSettingsUpdated(r *http.Request, keys []string) {
	value, ok := reqctx.GetValue(r.Context(), "auditLogger")
	logger, valid := value.(*service.AuditLogger)
	if !ok || !valid || logger == nil {
		return
	}
	changed := append([]string(nil), keys...)
	_ = logger.LogSuccess("config.updated", "configuration", "admin", strconv.FormatInt(int64(AdminID(r)), 10), util.TrustedGetClientIP(r), map[string]any{"keys": changed})
}

func (h *LoggingHandler) TestFormat(w http.ResponseWriter, r *http.Request) {
	var request route.AdminLogFormatTestRequest
	if !DecodeAndValidate(w, r, &request) {
		return
	}
	allowed, ok := logFormatChoices[request.Kind]
	if !ok {
		logSettingsValidationError(w, r, "kind")
		return
	}
	if !containsString(allowed, request.Type) {
		logSettingsValidationError(w, r, "type")
		return
	}
	if request.Kind == "audit" && request.Type != "json" {
		logSettingsValidationError(w, r, "type")
		return
	}
	if request.Type == "custom" {
		if err := validateCustomLogFormat(request.Custom); err != nil {
			logSettingsValidationError(w, r, "custom")
			return
		}
	}
	entry := &service.LogEntry{
		Timestamp: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), RemoteAddr: "192.0.2.1",
		Method: "GET", Path: "/api/v1/weather", Protocol: "HTTP/1.1", StatusCode: 401,
		BytesSent: 123, Referer: "-", UserAgent: "wthr-format-test", RequestTime: 0.125,
		RequestID: "sample-request-id", ErrorMessage: "Failed login attempt from 192.0.2.1 for user sample",
		Severity: "warning", DeviceVendor: "webappsgo", DeviceProduct: "wthr", DeviceVersion: "1",
		SignatureID: "auth-failure", Name: "Failed login attempt",
	}
	line := formatLogSample(request.Kind, request.Type, request.Custom, entry)
	RespondData(w, r, route.AdminLogFormatTestResponse{Kind: request.Kind, Type: request.Type, Line: line})
}

func (h *LoggingHandler) GenerateFail2ban(w http.ResponseWriter, r *http.Request) {
	format := readLoggingString("log.security.type", "fail2ban")
	if format != "fail2ban" {
		RespondError(w, r, http.StatusConflict, "CONFLICT", Translate(r, "errors.conflict"))
		return
	}
	files := buildFail2banFiles(h.logsDir)
	switch r.URL.Query().Get("part") {
	case "":
		RespondData(w, r, files)
	case "filter":
		downloadText(w, files.Filter.File, files.Filter.Content)
	case "jail":
		downloadText(w, files.Jail.File, files.Jail.Content)
	default:
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
	}
}

func buildFail2banFiles(logsDir string) route.AdminFail2banResponse {
	internalName := util.ProjectName
	logPath := filepath.Join(logsDir, readLogFileName("security", "security.log"))
	return route.AdminFail2banResponse{
		Filter: route.AdminFail2banFile{
			File: internalName + ".conf", InstallTo: "/etc/fail2ban/filter.d/",
			Content: "[Definition]\nfailregex = ^\\S+ \\[security\\] Failed login attempt from <HOST> for user .*$\n            ^\\S+ \\[security\\] Rate limit exceeded from <HOST>$\n",
		},
		Jail: route.AdminFail2banFile{
			File: internalName + ".local", InstallTo: "/etc/fail2ban/jail.d/",
			Content: fmt.Sprintf("[%s]\nenabled  = true\nfilter   = %s\nlogpath  = %s\nmaxretry = 5\n", internalName, internalName, logPath),
		},
	}
}

func (h *LoggingHandler) ShowSettingsPage(w http.ResponseWriter, r *http.Request) {
	h.renderSettingsPage(w, r, http.StatusOK, "", "")
}

func (h *LoggingHandler) renderSettingsPage(w http.ResponseWriter, r *http.Request, status int, errorMessage, sampleLine string) {
	settings, err := currentAdminLogSettings()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.internal_error"))
		return
	}
	data := AdminTemplateData(r, map[string]any{
		"title": Translate(r, "admin.logs.settings_title"), "page": "logs", "breadcrumb": Translate(r, "admin.logs.title"),
		"settings": settings, "log_kinds": logSettingsPageKinds(settings), "flash": TakeFlash(w, r), "form_error": errorMessage, "sample_line": sampleLine,
	})
	middleware.RenderHTML(w, r, status, "admin/admin_log_settings.tmpl", data)
}

type adminLogPageKind struct {
	Type    string
	Allowed []string
	Custom  string
}

func logSettingsPageKinds(settings route.AdminLogSettingsResponse) map[string]adminLogPageKind {
	return map[string]adminLogPageKind{
		"access":   {Type: settings.Log.Access.Type, Allowed: settings.AllowedTypes["access"], Custom: settings.Log.Access.Custom},
		"server":   {Type: settings.Log.Server.Type, Allowed: settings.AllowedTypes["server"]},
		"error":    {Type: settings.Log.Error.Type, Allowed: settings.AllowedTypes["error"]},
		"audit":    {Type: settings.Log.Audit.Type, Allowed: settings.AllowedTypes["audit"]},
		"security": {Type: settings.Log.Security.Type, Allowed: settings.AllowedTypes["security"]},
		"debug":    {Type: settings.Log.Debug.Type, Allowed: settings.AllowedTypes["debug"]},
	}
}

func (h *LoggingHandler) SaveSettingsForm(w http.ResponseWriter, r *http.Request) {
	if !middleware.ValidateCSRFRequest(r) {
		h.renderSettingsPage(w, r, http.StatusForbidden, Translate(r, "errors.forbidden"), "")
		return
	}
	if err := r.ParseForm(); err != nil {
		h.renderSettingsPage(w, r, http.StatusBadRequest, Translate(r, "errors.invalid_request"), "")
		return
	}
	patch := route.AdminLogSettingsPatch{
		Log: &route.AdminLogSettingsPatchValues{
			Access:   &route.AdminLogKindPatch{Type: formString(r, "log.access.type"), Custom: formString(r, "log.access.custom")},
			Server:   &route.AdminLogKindPatch{Type: formString(r, "log.server.type")},
			Error:    &route.AdminLogKindPatch{Type: formString(r, "log.error.type")},
			Audit:    &route.AdminLogKindPatch{Type: formString(r, "log.audit.type")},
			Security: &route.AdminLogKindPatch{Type: formString(r, "log.security.type")},
			Debug:    &route.AdminLogKindPatch{Type: formString(r, "log.debug.type")},
			Custom:   formString(r, "log.custom"), Compress: formBool(r, "log.compress"),
			Syslog: &route.AdminSyslogSettingsPatch{
				Enabled: formBool(r, "log.syslog.enabled"), ForwardDebug: formBool(r, "log.syslog.forward_debug"),
				Address: formString(r, "log.syslog.address"), Transport: formString(r, "log.syslog.transport"),
				AppName: formString(r, "log.syslog.app_name"), Facility: formString(r, "log.syslog.facility"),
				TLSVerifyPeer: formBool(r, "log.syslog.tls_verify_peer"), TLSCAFile: formString(r, "log.syslog.tls_ca_file"),
				TLSClientCertFile: formString(r, "log.syslog.tls_client_cert_file"), TLSClientKeyFile: formString(r, "log.syslog.tls_client_key_file"),
			},
		},
	}
	status, body := invokeLogSettingsUpdate(h, r, patch)
	if status != http.StatusOK {
		h.renderSettingsPage(w, r, status, Translate(r, "errors.validation_failed"), "")
		_ = body
		return
	}
	SetFlash(w, r, "success", "success.admin.logging.logging_formats_updated_successfully")
	http.Redirect(w, r, strings.TrimSuffix(r.URL.Path, "/settings")+"/settings", http.StatusSeeOther)
}

func formString(r *http.Request, name string) *string { value := r.Form.Get(name); return &value }

func invokeLogSettingsUpdate(h *LoggingHandler, r *http.Request, patch route.AdminLogSettingsPatch) (int, []byte) {
	body, err := json.Marshal(patch)
	if err != nil {
		return http.StatusInternalServerError, nil
	}
	request := r.Clone(r.Context())
	request.Method = http.MethodPatch
	request.Header = request.Header.Clone()
	request.Header.Set("Content-Type", "application/json")
	request.Body = io.NopCloser(bytes.NewReader(body))
	recorder := httptest.NewRecorder()
	h.UpdateSettings(recorder, request)
	return recorder.Code, recorder.Body.Bytes()
}

func (h *LoggingHandler) TestFormatForm(w http.ResponseWriter, r *http.Request) {
	if !middleware.ValidateCSRFRequest(r) {
		h.renderSettingsPage(w, r, http.StatusForbidden, Translate(r, "errors.forbidden"), "")
		return
	}
	if err := r.ParseForm(); err != nil {
		h.renderSettingsPage(w, r, http.StatusBadRequest, Translate(r, "errors.invalid_request"), "")
		return
	}
	requestBody, _ := json.Marshal(route.AdminLogFormatTestRequest{Kind: r.Form.Get("kind"), Type: r.Form.Get("type"), Custom: r.Form.Get("custom")})
	request := r.Clone(r.Context())
	request.Method = http.MethodPost
	request.Header = request.Header.Clone()
	request.Header.Set("Content-Type", "application/json")
	request.Body = io.NopCloser(bytes.NewReader(requestBody))
	recorder := httptest.NewRecorder()
	h.TestFormat(recorder, request)
	if recorder.Code != http.StatusOK {
		h.renderSettingsPage(w, r, recorder.Code, Translate(r, "errors.validation_failed"), "")
		return
	}
	var envelope struct {
		Data route.AdminLogFormatTestResponse `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		InternalError(w, r, Translate(r, "errors.internal_error"))
		return
	}
	h.renderSettingsPage(w, r, http.StatusOK, "", envelope.Data.Line)
}

func (h *LoggingHandler) ShowFail2banPage(w http.ResponseWriter, r *http.Request) {
	if readLoggingString("log.security.type", "fail2ban") != "fail2ban" {
		data := AdminTemplateData(r, map[string]any{
			"title": Translate(r, "admin.logs.fail2ban_title"), "page": "logs", "breadcrumb": Translate(r, "admin.logs.title"),
			"form_error": Translate(r, "errors.conflict"),
		})
		middleware.RenderHTML(w, r, http.StatusConflict, "admin/admin_logs_fail2ban.tmpl", data)
		return
	}
	data := AdminTemplateData(r, map[string]any{
		"title": Translate(r, "admin.logs.fail2ban_title"), "page": "logs", "breadcrumb": Translate(r, "admin.logs.title"),
		"files": buildFail2banFiles(h.logsDir), "install_filter_url": strings.TrimSuffix(r.URL.Path, "/") + "/download?part=filter", "install_jail_url": strings.TrimSuffix(r.URL.Path, "/") + "/download?part=jail",
	})
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_logs_fail2ban.tmpl", data)
}

func downloadText(w http.ResponseWriter, name, value string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, value)
}

func (h *LoggingHandler) ExportLog(w http.ResponseWriter, r *http.Request) {
	typ := strings.TrimSpace(chi.URLParam(r, "type"))
	if !containsString([]string{"access", "server", "error", "audit", "security", "debug"}, typ) {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "errors.admin.logs.log_file_not_found"))
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "text"
	}
	allowed := []string{"json", "text"}
	if typ == "security" && storedLogFormat("security") == "cef" {
		allowed = append(allowed, "cef")
	}
	if !containsString(allowed, format) {
		logSettingsValidationError(w, r, "format")
		return
	}
	var since, until time.Time
	for key, target := range map[string]*time.Time{"since": &since, "until": &until} {
		if raw := r.URL.Query().Get(key); raw != "" {
			parsed, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
				return
			}
			_, offset := parsed.Zone()
			if offset != 0 {
				RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
				return
			}
			*target = parsed
		}
	}
	if !since.IsZero() && !until.IsZero() && since.After(until) {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	limit := 100000
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100000 {
			logSettingsValidationError(w, r, "limit")
			return
		}
		limit = parsed
	}
	path := filepath.Join(h.logsDir, readLogFileName(typ, typ+".log"))
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "errors.admin.logs.log_file_not_found"))
		return
	}
	file, err := os.Open(path)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "errors.admin.logs.log_file_not_found"))
		return
	}
	defer func() { _ = file.Close() }()
	info, err = file.Stat()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.logs.failed_to_read_logs"))
		return
	}
	fileSize := info.Size()
	storedFormat := storedLogFormat(typ)
	count := 0
	bodySize := int64(0)
	count, err = walkExportLines(file, fileSize, since, until, r.URL.Query().Get("q"), limit, func(entry exportLine) error {
		encoded, encodeErr := encodeExportLine(entry, typ, format, storedFormat)
		if encodeErr != nil {
			return encodeErr
		}
		if bodySize+int64(len(encoded)) > 100<<20 {
			return errLogExportTooLarge
		}
		bodySize += int64(len(encoded))
		return nil
	})
	if err != nil {
		if errors.Is(err, errLogExportTooLarge) {
			RespondError(w, r, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", Translate(r, "errors.validation_failed"))
			return
		}
		InternalError(w, r, Translate(r, "errors.admin.logs.failed_to_read_logs"))
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.logs.failed_to_read_logs"))
		return
	}
	filters := r.URL.Query()
	filters.Set("format", format)
	filters.Set("limit", strconv.Itoa(limit))
	auditLogExport(r, typ, filters, count)
	w.Header().Set("Content-Type", exportContentType(format))
	extension := "log"
	if format == "json" {
		extension = "ndjson"
	}
	filename := fmt.Sprintf("%s-%s-%s.%s", privilege.InternalName, typ, time.Now().UTC().Format("20060102150405"), extension)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.FormatInt(bodySize, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = walkExportLines(file, fileSize, since, until, r.URL.Query().Get("q"), limit, func(entry exportLine) error {
		encoded, encodeErr := encodeExportLine(entry, typ, format, storedFormat)
		if encodeErr != nil {
			return encodeErr
		}
		_, writeErr := w.Write(encoded)
		return writeErr
	})
}

type exportLine struct {
	raw   string
	stamp time.Time
}

func walkExportLines(file *os.File, fileSize int64, since, until time.Time, query string, limit int, visit func(exportLine) error) (int, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	scanner := bufio.NewScanner(io.LimitReader(file, fileSize))
	scanner.Buffer(make([]byte, 64*1024), (100<<20)+1)
	count := 0
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || (query != "" && !strings.Contains(line, query)) {
			continue
		}
		stamp := extractLogTimestamp(line)
		if (!since.IsZero() || !until.IsZero()) && (stamp.IsZero() || (!since.IsZero() && stamp.Before(since)) || (!until.IsZero() && stamp.After(until))) {
			continue
		}
		if err := visit(exportLine{raw: line, stamp: stamp}); err != nil {
			return count, err
		}
		count++
		if count >= limit {
			break
		}
	}
	if err := scanner.Err(); err != nil {
		if strings.Contains(err.Error(), "token too long") {
			return count, errLogExportTooLarge
		}
		return count, err
	}
	return count, nil
}

func extractLogTimestamp(line string) time.Time {
	var item struct {
		Time string `json:"time"`
	}
	if json.Unmarshal([]byte(line), &item) == nil && item.Time != "" {
		stamp, _ := time.Parse(time.RFC3339Nano, item.Time)
		return stamp
	}
	firstField := ""
	fields := strings.Fields(line)
	if len(fields) > 0 {
		firstField = fields[0]
	}
	if len(fields) > 1 && isRFC5424PriorityVersion(firstField) {
		if stamp, err := time.Parse(time.RFC3339Nano, fields[1]); err == nil {
			return stamp
		}
	}
	for _, layout := range []string{time.RFC3339Nano, "02/Jan/2006:15:04:05 -0700", "2006-01-02 15:04:05"} {
		for _, candidate := range []string{line, firstField, firstBracketValue(line)} {
			stamp, err := time.Parse(layout, candidate)
			if err == nil {
				return stamp
			}
		}
	}
	return time.Time{}
}

func isRFC5424PriorityVersion(value string) bool {
	if len(value) < 4 || value[0] != '<' || value[len(value)-1] != '1' {
		return false
	}
	separator := strings.IndexByte(value, '>')
	if separator <= 1 || separator != len(value)-2 {
		return false
	}
	for _, digit := range value[1:separator] {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

func firstBracketValue(line string) string {
	start := strings.IndexByte(line, '[')
	if start < 0 {
		return ""
	}
	end := strings.IndexByte(line[start+1:], ']')
	if end < 0 {
		return ""
	}
	return line[start+1 : start+1+end]
}

func encodeLogExport(entries []exportLine, kind, format string) ([]byte, error) {
	var output bytes.Buffer
	storedFormat := storedLogFormat(kind)
	for _, entry := range entries {
		encoded, err := encodeExportLine(entry, kind, format, storedFormat)
		if err != nil {
			return nil, err
		}
		output.Write(encoded)
	}
	return output.Bytes(), nil
}

func encodeExportLine(entry exportLine, kind, format, storedFormat string) ([]byte, error) {
	line := entry.raw
	if format != "json" {
		return []byte(line + "\n"), nil
	}
	item := map[string]any{"time": entry.stamp.UTC().Format(time.RFC3339Nano), "line": line}
	if storedFormat == "json" {
		var structured map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &structured); err != nil || structured == nil {
			return nil, errors.New("stored JSON log line is invalid")
		}
		item = map[string]any{"time": entry.stamp.UTC().Format(time.RFC3339Nano), "entry": structured}
	}
	encoded, err := json.Marshal(item)
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

func formatLogSample(kind, format, custom string, entry *service.LogEntry) string {
	if kind == "access" {
		if format == "custom" {
			return service.NewCustomLogFormatter(custom).Format(entry)
		}
		return service.NewLogFormatter(service.LogFormat(format)).Format(entry)
	}
	if kind == "security" {
		switch format {
		case "fail2ban":
			return entry.Timestamp.Format(time.RFC3339) + " [security] Failed login attempt from 192.0.2.1 for user sample"
		case "syslog", "cef":
			return service.NewLogFormatter(service.LogFormat(format)).Format(entry)
		case "json":
			return fmt.Sprintf(`{"time":%q,"level":"warn","event":"login_failed","ip":"192.0.2.1","msg":"Failed login attempt for user sample"}`, entry.Timestamp.UTC().Format(time.RFC3339Nano))
		default:
			return entry.Timestamp.Format(time.RFC3339) + " [security] Failed login attempt from 192.0.2.1 for user sample"
		}
	}
	if kind == "audit" {
		encoded, _ := json.Marshal(map[string]any{"time": entry.Timestamp.UTC().Format(time.RFC3339Nano), "event": "auth.login.failed", "actor": "sample", "ip": "192.0.2.1", "details": map[string]string{"reason": "invalid_credentials"}})
		return string(encoded)
	}
	if format == "json" {
		message := map[string]any{"time": entry.Timestamp.UTC().Format(time.RFC3339Nano), "level": strings.ToUpper(kind), "msg": "Sample log event"}
		if kind == "error" {
			message["error"] = "Sample error"
		}
		encoded, _ := json.Marshal(message)
		return string(encoded)
	}
	level := strings.ToUpper(kind)
	return entry.Timestamp.Format(time.RFC3339) + " [" + level + "] Sample log event"
}

func storedLogFormat(kind string) string {
	fallback := map[string]string{"access": "apache", "server": "text", "error": "text", "audit": "json", "security": "fail2ban", "debug": "text"}[kind]
	value, exists, err := config.ReadSetting("log." + kind + ".type")
	if err == nil && exists {
		if format, ok := value.(string); ok && containsString(logFormatChoices[kind], format) {
			return format
		}
	}
	return fallback
}

func exportContentType(format string) string {
	if format == "json" {
		return "application/x-ndjson"
	}
	return "text/plain; charset=utf-8"
}

func readLogFileName(kind, fallback string) string {
	key := "log." + kind + ".file"
	if kind == "audit" {
		key = "log.audit.file"
	}
	value, exists, err := config.ReadSetting(key)
	if err == nil && exists {
		if name, ok := value.(string); ok && name != "" && filepath.Base(name) == name {
			return name
		}
	}
	return fallback
}

func auditLogExport(r *http.Request, kind string, query url.Values, count int) {
	value, ok := reqctx.GetValue(r.Context(), "auditLogger")
	logger, valid := value.(*service.AuditLogger)
	if !ok || !valid || logger == nil {
		return
	}
	filters := map[string]any{"q": query.Get("q"), "since": query.Get("since"), "until": query.Get("until"), "limit": query.Get("limit"), "format": query.Get("format")}
	_ = logger.LogSuccess("log.exported", "admin", "admin", strconv.FormatInt(int64(AdminID(r)), 10), util.TrustedGetClientIP(r), map[string]any{"type": kind, "filters": filters, "entry_count": count})
}

func logSettingsTLSFileName(value string) string {
	if value == "" {
		return ""
	}
	return filepath.Base(value)
}
