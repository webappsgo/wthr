package handler

import (
	"encoding/json"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

type LoggingHandler struct {
	logsDir string
}

func NewLoggingHandler(logsDir string) *LoggingHandler {
	return &LoggingHandler{logsDir: logsDir}
}

func (h *LoggingHandler) GetFormats(w http.ResponseWriter, r *http.Request) {
	current, err := readLogFormats()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.internal_error"))
		return
	}
	RespondData(w, r, route.AdminLogFormatsResponse{
		OK:      true,
		Current: current,
		Supported: route.AdminLogFormatOptions{
			Access: []string{"apache", "nginx", "json", "custom"},
			Server: []string{"text", "json"}, Error: []string{"text", "json"},
			Security: []string{"fail2ban", "syslog", "cef", "json", "text"},
			Debug:    []string{"text", "json"}, Audit: []string{"json"},
		},
	})
}

func readLogFormats() (route.AdminLogFormatConfiguration, error) {
	values := []struct {
		key, fallback string
		output        *string
	}{
		{"log.access.type", "apache", nil},
		{"log.server.type", "text", nil},
		{"log.error.type", "text", nil},
		{"log.security.type", "fail2ban", nil},
		{"log.debug.type", "text", nil},
		{"log.audit.type", "json", nil},
	}
	result := route.AdminLogFormatConfiguration{}
	fields := []*string{&result.Access, &result.Server, &result.Error, &result.Security, &result.Debug, &result.Audit}
	for i := range values {
		value, exists, err := config.ReadSetting(values[i].key)
		if err != nil {
			return result, err
		}
		text, ok := value.(string)
		if exists && ok && text != "" {
			*fields[i] = text
		} else {
			*fields[i] = values[i].fallback
		}
	}
	result.Audit = "json"
	return result, nil
}

func (h *LoggingHandler) UpdateFormats(w http.ResponseWriter, r *http.Request) {
	var request route.AdminLogFormatsUpdateRequest
	if !DecodeAndValidate(w, r, &request) {
		return
	}
	choices := []struct {
		key, value string
		allowed    []string
	}{
		{"log.access.type", request.Access, []string{"apache", "nginx", "json", "custom"}},
		{"log.server.type", request.Server, []string{"text", "json"}},
		{"log.error.type", request.Error, []string{"text", "json"}},
		{"log.security.type", request.Security, []string{"fail2ban", "syslog", "cef", "json", "text"}},
		{"log.debug.type", request.Debug, []string{"text", "json"}},
	}
	for _, choice := range choices {
		valid := false
		for _, allowed := range choice.allowed {
			valid = valid || choice.value == allowed
		}
		if !valid {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.admin.logging.invalid_format"))
			return
		}
	}
	old, err := readLogFormats()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.internal_error"))
		return
	}
	oldValues := []string{old.Access, old.Server, old.Error, old.Security, old.Debug}
	for i, choice := range choices {
		if err := config.WriteSetting(choice.key, choice.value); err != nil {
			for rollback := i - 1; rollback >= 0; rollback-- {
				if rollbackErr := config.WriteSetting(choices[rollback].key, oldValues[rollback]); rollbackErr != nil {
					log.Printf("logging configuration rollback failed operation=update_format setting=%s: %v", choices[rollback].key, rollbackErr)
				}
			}
			InternalError(w, r, Translate(r, "errors.internal_error"))
			return
		}
	}
	current := route.AdminLogFormatConfiguration{Access: request.Access, Server: request.Server, Error: request.Error, Security: request.Security, Debug: request.Debug, Audit: "json"}
	RespondData(w, r, route.AdminLogFormatsUpdateResponse{OK: true, Message: Translate(r, "success.admin.logging.logging_formats_updated_successfully"), Current: current})
}

func readSyslogConfiguration() (route.AdminSyslogConfiguration, error) {
	result := route.AdminSyslogConfiguration{Transport: "udp", AppName: util.ProjectName, Facility: "user", TLSVerifyPeer: true}
	fields := []struct {
		key string
		set func(any)
	}{
		{"log.syslog.enabled", func(v any) { result.Enabled, _ = v.(bool) }},
		{"log.syslog.forward_debug", func(v any) { result.ForwardDebug, _ = v.(bool) }},
		{"log.syslog.address", func(v any) { result.Address, _ = v.(string) }},
		{"log.syslog.transport", func(v any) { result.Transport, _ = v.(string) }},
		{"log.syslog.app_name", func(v any) { result.AppName, _ = v.(string) }},
		{"log.syslog.facility", func(v any) { result.Facility, _ = v.(string) }},
		{"log.syslog.tls_verify_peer", func(v any) { result.TLSVerifyPeer, _ = v.(bool) }},
		{"log.syslog.tls_ca_file", func(v any) { result.TLSCAFile, _ = v.(string) }},
		{"log.syslog.tls_client_cert_file", func(v any) { result.TLSClientCertFile, _ = v.(string) }},
		{"log.syslog.tls_client_key_file", func(v any) { result.TLSClientKeyFile, _ = v.(string) }},
	}
	for _, field := range fields {
		value, exists, err := config.ReadSetting(field.key)
		if err != nil {
			return result, err
		}
		if exists {
			field.set(value)
		}
	}
	return result, nil
}

func (h *LoggingHandler) GetSyslogConfig(w http.ResponseWriter, r *http.Request) {
	value, err := readSyslogConfiguration()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.internal_error"))
		return
	}
	RespondData(w, r, value)
}

func (h *LoggingHandler) ConfigureSyslog(w http.ResponseWriter, r *http.Request) {
	var request route.AdminSyslogConfigureRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&request); err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.invalid_request_body"))
		return
	}
	configuration := route.AdminSyslogConfiguration(request)
	if err := validateSyslogConfiguration(configuration); err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	keys := []struct {
		key   string
		value any
	}{
		{"log.syslog.enabled", configuration.Enabled}, {"log.syslog.forward_debug", configuration.ForwardDebug},
		{"log.syslog.address", configuration.Address}, {"log.syslog.transport", configuration.Transport},
		{"log.syslog.app_name", configuration.AppName}, {"log.syslog.facility", configuration.Facility},
		{"log.syslog.tls_verify_peer", configuration.TLSVerifyPeer}, {"log.syslog.tls_ca_file", configuration.TLSCAFile},
		{"log.syslog.tls_client_cert_file", configuration.TLSClientCertFile}, {"log.syslog.tls_client_key_file", configuration.TLSClientKeyFile},
	}
	previous := make([]struct {
		value  any
		exists bool
	}, len(keys))
	for i, key := range keys {
		value, exists, err := config.ReadSetting(key.key)
		if err != nil {
			InternalError(w, r, Translate(r, "errors.internal_error"))
			return
		}
		previous[i] = struct {
			value  any
			exists bool
		}{value: value, exists: exists}
	}
	for i, key := range keys {
		if err := config.WriteSetting(key.key, key.value); err != nil {
			for rollback := i - 1; rollback >= 0; rollback-- {
				if previous[rollback].exists {
					if rollbackErr := config.WriteSetting(keys[rollback].key, previous[rollback].value); rollbackErr != nil {
						log.Printf("logging configuration rollback failed operation=configure_syslog setting=%s: %v", keys[rollback].key, rollbackErr)
					}
				} else {
					if rollbackErr := config.DeleteSetting(keys[rollback].key); rollbackErr != nil {
						log.Printf("logging configuration rollback failed operation=configure_syslog setting=%s: %v", keys[rollback].key, rollbackErr)
					}
				}
			}
			InternalError(w, r, Translate(r, "errors.internal_error"))
			return
		}
	}
	if err := util.ReconfigureProcessSyslog(); err != nil {
		for rollback := len(keys) - 1; rollback >= 0; rollback-- {
			var rollbackErr error
			if previous[rollback].exists {
				rollbackErr = config.WriteSetting(keys[rollback].key, previous[rollback].value)
			} else {
				rollbackErr = config.DeleteSetting(keys[rollback].key)
			}
			if rollbackErr != nil {
				log.Printf("logging configuration rollback failed operation=configure_syslog setting=%s: %v", keys[rollback].key, rollbackErr)
			}
		}
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	RespondData(w, r, route.AdminSyslogConfigureResponse{Configuration: configuration})
}

func validateSyslogConfiguration(value route.AdminSyslogConfiguration) error {
	if value.Enabled && strings.TrimSpace(value.Address) == "" {
		return errInvalidSyslogConfiguration("enabled syslog requires an address")
	}
	if value.Address != "" && !validSyslogAddress(strings.TrimSpace(value.Address)) {
		return errInvalidSyslogConfiguration("address must be a host, host:port, or absolute Unix socket path")
	}
	if value.Transport != "udp" && value.Transport != "tcp" && value.Transport != "tls" {
		return errInvalidSyslogConfiguration("transport must be udp, tcp, or tls")
	}
	if strings.TrimSpace(value.AppName) == "" || len(value.AppName) > 48 || strings.ContainsAny(value.AppName, " \t\r\n") {
		return errInvalidSyslogConfiguration("app_name must be a non-empty RFC 5424 APP-NAME")
	}
	if !containsString([]string{"kern", "user", "mail", "daemon", "auth", "syslog", "lpr", "news", "uucp", "cron", "authpriv", "ftp", "ntp", "audit", "alert", "clock", "local0", "local1", "local2", "local3", "local4", "local5", "local6", "local7"}, value.Facility) {
		return errInvalidSyslogConfiguration("facility is not supported")
	}
	if (value.TLSClientCertFile == "") != (value.TLSClientKeyFile == "") {
		return errInvalidSyslogConfiguration("client certificate and key must be configured together")
	}
	for _, name := range []string{value.TLSCAFile, value.TLSClientCertFile, value.TLSClientKeyFile} {
		if name != "" && !filepath.IsLocal(name) {
			return errInvalidSyslogConfiguration("TLS file paths must remain inside the config ssl directory")
		}
	}
	return nil
}

func validSyslogAddress(address string) bool {
	if filepath.IsAbs(address) && filepath.Clean(address) == address {
		return true
	}
	if strings.ContainsAny(address, " \t\r\n") {
		return false
	}
	if host, port, err := net.SplitHostPort(address); err == nil {
		if host == "" {
			return false
		}
		parsed, err := strconv.Atoi(port)
		return err == nil && parsed > 0 && parsed <= 65535
	}
	if strings.Count(address, ":") == 0 {
		return address != ""
	}
	return net.ParseIP(strings.Trim(address, "[]")) != nil
}

type syslogValidationError string

func (e syslogValidationError) Error() string { return string(e) }

func errInvalidSyslogConfiguration(message string) error { return syslogValidationError(message) }

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
