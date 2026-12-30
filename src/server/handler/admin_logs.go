package handler

import (
	"bufio"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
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
	"github.com/webappsgo/wthr/src/server/lifecycle"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

type LogsHandler struct {
	logsDir   string
	logFile   string
	auditFile string
}

// ShowAuditPage renders the searchable audit log and its plain-link exports.
func (h *LogsHandler) ShowAuditPage(w http.ResponseWriter, r *http.Request) {
	events, _, err := h.readAuditLogs(filepath.Join(h.logsDir, h.auditFile), -1, 0, "", "", "", "")
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.logs.failed_to_read_audit_logs"))
		return
	}
	filtered := filterAuditEvents(events, r)
	categoryCounts := make(map[string]int)
	severityCounts := make(map[string]int)
	for _, event := range events {
		categoryCounts[event.Category]++
		severityCounts[event.Severity]++
	}
	page := 1
	if value := r.URL.Query().Get("page"); value != "" {
		parsed, parseErr := strconv.Atoi(value)
		if parseErr != nil || parsed < 1 {
			RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
			return
		}
		page = parsed
	}
	const pageSize = 50
	start := (page - 1) * pageSize
	if start > len(filtered) {
		start = len(filtered)
	}
	end := start + pageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	pageEvents := filtered[start:end]
	for i := range pageEvents {
		maskAuditEvent(&pageEvents[i])
		pageEvents[i].Time = pageEvents[i].Time.Local()
	}
	if format := strings.ToLower(r.URL.Query().Get("export")); format != "" {
		rangeType := r.URL.Query().Get("range")
		if rangeType == "" {
			rangeType = "matching"
		}
		if rangeType != "current" && rangeType != "matching" && rangeType != "full" {
			RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
			return
		}
		exportEvents := filtered
		if rangeType == "current" {
			exportEvents = pageEvents
		}
		if rangeType == "full" {
			exportEvents = append([]service.AuditEvent(nil), events...)
		}
		h.exportAuditEvents(w, r, exportEvents, format)
		return
	}
	retention := "none"
	if cfg := config.GetGlobalConfig(); cfg != nil && cfg.Server.Logs.Audit.Keep != "" {
		retention = cfg.Server.Logs.Audit.Keep
	}
	categoryLabels := make([]auditStat, 0, len(categoryCounts))
	for label, count := range categoryCounts {
		categoryLabels = append(categoryLabels, auditStat{Label: label, Count: count})
	}
	severityLabels := make([]auditStat, 0, len(severityCounts))
	for label, count := range severityCounts {
		severityLabels = append(severityLabels, auditStat{Label: label, Count: count})
	}
	sort.Slice(categoryLabels, func(i, j int) bool { return categoryLabels[i].Label < categoryLabels[j].Label })
	sort.Slice(severityLabels, func(i, j int) bool { return severityLabels[i].Label < severityLabels[j].Label })
	categoryOptions := make([]auditOption, 0, len(categoryLabels)+1)
	categoryOptions = append(categoryOptions, auditOption{Value: "all", Label: Translate(r, "admin.audit.filter.all")})
	for _, category := range categoryLabels {
		categoryOptions = append(categoryOptions, auditOption{Value: category.Label, Label: category.Label})
	}
	prevURL, nextURL := "", ""
	if page > 1 {
		prevURL = auditPageURL(r, page-1)
	}
	totalPages := (len(filtered) + pageSize - 1) / pageSize
	if page < totalPages {
		nextURL = auditPageURL(r, page+1)
	}
	filters := map[string]interface{}{
		"Category": r.URL.Query().Get("category"), "Severity": r.URL.Query().Get("severity"),
		"Result": r.URL.Query().Get("result"), "DateRange": auditQueryValue(r, "date", "date_range"),
		"From": auditQueryValue(r, "start_date", "from"), "To": auditQueryValue(r, "end_date", "to"),
		"Actor": r.URL.Query().Get("actor"), "IP": r.URL.Query().Get("ip"), "Event": r.URL.Query().Get("event"),
		"Active": auditFiltersActive(r),
	}
	if filters["Category"] == "" {
		filters["Category"] = "all"
	}
	if filters["Severity"] == "" {
		filters["Severity"] = "all"
	}
	if filters["Result"] == "" {
		filters["Result"] = "all"
	}
	if filters["DateRange"] == "" {
		filters["DateRange"] = "today"
	}
	exportURL := r.URL.Path
	if err := validateAuditDateFilters(r.URL.Query()); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	data := AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.pages.audit_logs_admin"), "page": "audit", "breadcrumb": Translate(r, "admin.dashboard.tab_logs"),
		"entries": pageEvents, "filters": filters, "category_options": categoryOptions,
		"stats":     map[string]interface{}{"Total": len(events), "Categories": categoryLabels, "Severities": severityLabels},
		"retention": retention, "pagination": map[string]interface{}{"Page": page, "TotalPages": totalPages, "Total": len(filtered), "PrevURL": prevURL, "NextURL": nextURL},
		"export_current_json_url":  auditExportURL(exportURL, r, "json", "current"),
		"export_current_csv_url":   auditExportURL(exportURL, r, "csv", "current"),
		"export_matching_json_url": auditExportURL(exportURL, r, "json", "matching"),
		"export_matching_csv_url":  auditExportURL(exportURL, r, "csv", "matching"),
		"export_full_json_url":     auditExportURL(exportURL, r, "json", "full"),
		"export_full_csv_url":      auditExportURL(exportURL, r, "csv", "full"),
	})
	middleware.RenderHTML(w, r, http.StatusOK, "admin/logs.tmpl", data)
}

func auditFiltersActive(r *http.Request) bool {
	query := r.URL.Query()
	for _, key := range []string{"category", "severity", "result", "date", "date_range", "start_date", "from", "end_date", "to", "actor", "ip", "event", "q"} {
		value := query.Get(key)
		if value != "" && value != "all" {
			return true
		}
	}
	return false
}

func auditQueryValue(r *http.Request, primary, alias string) string {
	if value := r.URL.Query().Get(primary); value != "" {
		return value
	}
	return r.URL.Query().Get(alias)
}

type auditStat struct {
	Label string
	Count int
}
type auditOption struct {
	Value string
	Label string
}

func auditPageURL(r *http.Request, page int) string {
	query := r.URL.Query()
	query.Set("page", strconv.Itoa(page))
	return r.URL.Path + "?" + query.Encode()
}

func auditExportURL(path string, r *http.Request, format, exportRange string) string {
	query := r.URL.Query()
	query.Set("export", format)
	query.Set("range", exportRange)
	if exportRange != "current" {
		query.Del("page")
	}
	return path + "?" + query.Encode()
}

func validateAuditDateFilters(query interface{ Get(string) string }) error {
	dateRange := query.Get("date")
	if dateRange == "" {
		dateRange = query.Get("date_range")
	}
	if dateRange != "" && dateRange != "all" && dateRange != "today" && dateRange != "7d" && dateRange != "30d" && dateRange != "custom" {
		return errors.New("date must be all, today, 7d, 30d or custom")
	}
	if dateRange != "custom" {
		return nil
	}
	dateKeys := []struct{ key, alias string }{{"start_date", "from"}, {"end_date", "to"}}
	for _, dateKey := range dateKeys {
		value := query.Get(dateKey.key)
		if value == "" {
			value = query.Get(dateKey.alias)
		}
		if value != "" {
			if _, err := time.Parse("2006-01-02", value); err != nil {
				return fmt.Errorf("%s must use YYYY-MM-DD", dateKey.key)
			}
		}
	}
	start, end := query.Get("start_date"), query.Get("end_date")
	if start == "" {
		start = query.Get("from")
	}
	if end == "" {
		end = query.Get("to")
	}
	if start != "" && end != "" && start > end {
		return errors.New("start_date must not be after end_date")
	}
	return nil
}

func filterAuditEvents(events []service.AuditEvent, r *http.Request) []service.AuditEvent {
	query := r.URL.Query()
	category, severity, result := strings.ToLower(query.Get("category")), strings.ToLower(query.Get("severity")), strings.ToLower(query.Get("result"))
	actor, ip := strings.ToLower(query.Get("actor")), strings.ToLower(query.Get("ip"))
	eventQuery := strings.ToLower(query.Get("event"))
	search := strings.ToLower(strings.TrimSpace(query.Get("q")))
	start, end := time.Time{}, time.Time{}
	now := time.Now().UTC()
	dateRange := query.Get("date")
	if dateRange == "" {
		dateRange = query.Get("date_range")
	}
	if dateRange == "" {
		dateRange = "today"
		if search != "" {
			dateRange = "all"
		}
	}
	switch dateRange {
	case "all":
	case "today":
		start = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	case "7d":
		start = now.AddDate(0, 0, -7)
	case "30d":
		start = now.AddDate(0, 0, -30)
	case "custom":
		from, to := query.Get("start_date"), query.Get("end_date")
		if from == "" {
			from = query.Get("from")
		}
		if to == "" {
			to = query.Get("to")
		}
		if from != "" {
			start, _ = time.Parse("2006-01-02", from)
		}
		if to != "" {
			end, _ = time.Parse("2006-01-02", to)
			end = end.AddDate(0, 0, 1)
		}
	}
	filtered := make([]service.AuditEvent, 0, len(events))
	for _, event := range events {
		if search != "" {
			searchable := event.Event + " " + event.Category + " " + event.Actor.Type + " " + event.Actor.ID + " " + event.Actor.IP
			if event.Target != nil {
				searchable += " " + event.Target.Type + " " + event.Target.ID
			}
			searchable += " " + fmt.Sprint(event.Details)
			if !strings.Contains(strings.ToLower(searchable), search) {
				continue
			}
		}
		if category != "" && category != "all" && !strings.EqualFold(event.Category, category) {
			continue
		}
		if severity != "" && severity != "all" && !strings.EqualFold(event.Severity, severity) {
			continue
		}
		if result != "" && result != "all" && !strings.EqualFold(event.Result, result) {
			continue
		}
		if eventQuery != "" && !strings.Contains(strings.ToLower(event.Event), eventQuery) {
			continue
		}
		actorValue := strings.ToLower(event.Actor.Type + " " + event.Actor.ID)
		if actor != "" && !strings.Contains(actorValue, actor) {
			continue
		}
		if ip != "" && !strings.Contains(strings.ToLower(event.Actor.IP), ip) {
			continue
		}
		if !start.IsZero() && event.Time.Before(start) {
			continue
		}
		if !end.IsZero() && !event.Time.Before(end) {
			continue
		}
		filtered = append(filtered, event)
	}
	return filtered
}

func maskAuditEvent(event *service.AuditEvent) {
	if event == nil {
		return
	}
	event.Actor.ID = maskAuditIdentifier(event.Actor.ID)
	event.Actor.UserAgent = maskAuditText(event.Actor.UserAgent)
	if event.Target != nil {
		event.Target.ID = maskAuditIdentifier(event.Target.ID)
	}
	event.Details = maskAuditDetails(event.Details)
	event.Reason = maskAuditText(event.Reason)
}

var auditEmailPattern = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
var logTypePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

var logBearerCredentialPattern = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/-]+=*`)
var logNamedCredentialPattern = regexp.MustCompile(`(?i)(\b(?:password|passwd|secret|token|api[_-]?key|authorization|bearer)\b["']?\s*[:=]\s*["']?(?:bearer\s+)?)([^,"'\s}\]]+)(["']?)`)

func redactLogLine(value string) string {
	value = logBearerCredentialPattern.ReplaceAllString(value, "Bearer xxxxx")
	return logNamedCredentialPattern.ReplaceAllString(value, "${1}xxxxx${3}")
}

func maskAuditText(value string) string {
	value = auditEmailPattern.ReplaceAllStringFunc(value, util.MaskEmail)
	return redactLogLine(value)
}

func maskAuditIdentifier(value string) string {
	if strings.Contains(value, "@") {
		return util.MaskEmail(value)
	}
	if strings.Contains(strings.ToLower(value), "token_") {
		return maskAuditTokenID(value)
	}
	return value
}

func maskAuditDetails(details map[string]interface{}) map[string]interface{} {
	masked := make(map[string]interface{}, len(details))
	for key, value := range details {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "private_key") || strings.Contains(lower, "privatekey") || strings.Contains(lower, "recovery_key") || strings.Contains(lower, "totp") || strings.Contains(lower, "credit_card") || strings.Contains(lower, "creditcard") || strings.Contains(lower, "authorization") || strings.Contains(lower, "api_key") || strings.Contains(lower, "api-key") || (strings.Contains(lower, "token") && !strings.Contains(lower, "token_id")) {
			masked[key] = "[redacted]"
			continue
		}
		if strings.Contains(lower, "token_id") {
			if tokenID, ok := value.(string); ok {
				masked[key] = maskAuditTokenID(tokenID)
				continue
			}
		}
		switch typed := value.(type) {
		case map[string]interface{}:
			masked[key] = maskAuditDetails(typed)
		case []interface{}:
			masked[key] = maskAuditValues(typed)
		case string:
			masked[key] = maskAuditText(typed)
		default:
			masked[key] = value
		}
	}
	return masked
}

func maskAuditTokenID(value string) string {
	if len(value) <= 8 {
		return value
	}
	return value[:8] + "..."
}

func maskAuditValues(values []interface{}) []interface{} {
	masked := make([]interface{}, len(values))
	for index, value := range values {
		switch typed := value.(type) {
		case map[string]interface{}:
			masked[index] = maskAuditDetails(typed)
		case []interface{}:
			masked[index] = maskAuditValues(typed)
		case string:
			masked[index] = maskAuditText(typed)
		default:
			masked[index] = value
		}
	}
	return masked
}

func (h *LogsHandler) exportAuditEvents(w http.ResponseWriter, r *http.Request, events []service.AuditEvent, format string) {
	if format != "json" && format != "csv" {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	for index := range events {
		maskAuditEvent(&events[index])
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "audit-logs."+format))
	if format == "json" {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(events); err != nil {
			return
		}
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	csvWriter := csv.NewWriter(w)
	if err := csvWriter.Write([]string{"time", "event", "actor", "target", "ip", "result", "details"}); err != nil {
		return
	}
	for _, event := range events {
		actor := strings.TrimSpace(event.Actor.Type + " " + event.Actor.ID)
		target := ""
		if event.Target != nil {
			target = event.Target.Type + " " + event.Target.ID
		}
		details, _ := json.Marshal(event.Details)
		if err := csvWriter.Write([]string{event.Time.UTC().Format(time.RFC3339Nano), safeCSVCell(event.Event), safeCSVCell(actor), safeCSVCell(target), safeCSVCell(event.Actor.IP), safeCSVCell(event.Result), safeCSVCell(string(details))}); err != nil {
			return
		}
	}
	csvWriter.Flush()
}

func safeCSVCell(value string) string {
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed == "" || !strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return value
	}
	return "'" + value
}

func NewLogsHandler(logsDir string) *LogsHandler {
	auditFile := "audit.log"
	if cfg := config.GetGlobalConfig(); cfg != nil && cfg.Server.Logs.Audit.Filename != "" {
		auditFile = cfg.Server.Logs.Audit.Filename
	}
	return &LogsHandler{
		logsDir:   logsDir,
		logFile:   filepath.Join(logsDir, "server.log"),
		auditFile: auditFile,
	}
}

// ShowLogsPage renders log entries and filtering controls in HTML for no-JavaScript use.
func (h *LogsHandler) ShowLogsPage(w http.ResponseWriter, r *http.Request) {
	h.renderLogsPage(w, r, http.StatusOK, "")
}

func (h *LogsHandler) renderLogsPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	files, err := h.availableLogFiles()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.logs.failed_to_read_logs_directory"))
		return
	}
	typ := strings.TrimSpace(chi.URLParam(r, "type"))
	data := map[string]interface{}{
		"title": Translate(r, "admin.pages.system_logs_admin"), "page": "logs", "breadcrumb": Translate(r, "admin.logs.title"),
		"files": files, "limit": 100, "q": r.URL.Query().Get("q"),
		"since": r.URL.Query().Get("since"), "until": r.URL.Query().Get("until"),
	}
	if strings.TrimSpace(chi.URLParam(r, "type")) != "" {
		data["auto_refresh_enabled"] = r.URL.Query().Get("refresh") == "30"
		data["meta_refresh"] = r.URL.Query().Get("refresh") == "30"
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	if typ != "" {
		data["export_url"] = filteredLogExportURL(r)
		path, pathErr := h.logPath(typ)
		if pathErr != nil && errorKey == "" {
			NotFound(w, r, Translate(r, "errors.admin.logs.log_file_not_found"))
			return
		}
		if pathErr == nil {
			data["selected_file"] = typ
			if err := h.renderLogPage(w, r, path, typ, data); err != nil {
				data["error_message"] = Translate(r, "errors.admin.logs.failed_to_read_logs")
			}
		}
	}
	pageData := AdminTemplateData(r, data)
	middleware.RenderHTML(w, r, status, "admin/admin_logs.tmpl", pageData)
}

func filteredLogExportURL(r *http.Request) string {
	query := url.Values{}
	for _, key := range []string{"since", "until", "q", "limit"} {
		if value := r.URL.Query().Get(key); value != "" {
			query.Set(key, value)
		}
	}
	query.Set("format", "text")
	return strings.TrimRight(r.URL.Path, "/") + "/export?" + query.Encode()
}

type logPageEntry struct{ Time, Level, Source, Message string }

func (h *LogsHandler) renderLogPage(w http.ResponseWriter, r *http.Request, path, typ string, data map[string]interface{}) error {
	query := r.URL.Query()
	limit := 100
	if value := query.Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > 500 {
			return errors.New("limit must be between 1 and 500")
		}
		limit = parsed
	}
	data["limit"] = limit
	lines, err := readLogLines(path)
	if err != nil {
		return err
	}
	var since, until time.Time
	for key, target := range map[string]*time.Time{"since": &since, "until": &until} {
		if value := query.Get(key); value != "" {
			parsed, parseErr := parseLogFilterTime(value)
			if parseErr != nil {
				return fmt.Errorf("%s must be a UTC RFC 3339 timestamp", key)
			}
			*target = parsed
		}
	}
	if !since.IsZero() && !until.IsZero() && !since.Before(until) {
		return errors.New("since must be earlier than until")
	}
	search := strings.ToLower(query.Get("q"))
	matched := make([]LogEntry, 0, len(lines))
	for index := len(lines) - 1; index >= 0; index-- {
		entry := h.parseLine(lines[index])
		stamp, parseErr := parseLogTimestamp(entry.Timestamp)
		if (!since.IsZero() || !until.IsZero()) && (parseErr != nil || (!since.IsZero() && stamp.Before(since)) || (!until.IsZero() && !stamp.Before(until))) {
			continue
		}
		searchable := strings.ToLower(entry.Timestamp + " " + entry.Level + " " + entry.Source + " " + entry.Message)
		if search != "" && !strings.Contains(searchable, search) {
			continue
		}
		matched = append(matched, entry)
	}
	autoRefresh := query.Get("refresh") == "30"
	var offset int
	if !autoRefresh {
		offset, err = decodeLogCursor(query.Get("cursor"))
	}
	if err != nil || offset > len(matched) {
		return errors.New("invalid cursor")
	}
	end := offset + limit
	var cursor string
	if end < len(matched) {
		cursor = encodeLogCursor(end)
	} else {
		end = len(matched)
	}
	entries := make([]logPageEntry, 0, end-offset)
	for _, entry := range matched[offset:end] {
		entries = append(entries, logPageEntry{Time: entry.Timestamp, Level: entry.Level, Source: entry.Source, Message: maskAuditText(entry.Message)})
	}
	data["entries"], data["next_cursor"] = entries, cursor
	data["q"] = query.Get("q")
	data["since"], data["until"] = query.Get("since"), query.Get("until")
	data["refresh_url"] = logRefreshURL(r, typ, autoRefresh)
	if cursor != "" {
		nextURL := logPageURL(r, typ, cursor)
		if autoRefresh {
			nextQuery := r.URL.Query()
			nextQuery.Del("refresh")
			nextQuery.Set("cursor", cursor)
			nextURL = r.URL.Path + "?" + nextQuery.Encode()
		}
		data["next_url"] = nextURL
	}
	return nil
}

func logRefreshURL(r *http.Request, typ string, enabled bool) string {
	query := r.URL.Query()
	query.Del("cursor")
	query.Del("tail")
	if enabled {
		query.Del("refresh")
	} else {
		query.Set("refresh", "30")
	}
	path := r.URL.Path
	if typ != "" && !strings.HasSuffix(path, "/"+typ) {
		path = strings.TrimRight(path, "/") + "/" + typ
	}
	return path + "?" + query.Encode()
}

func parseLogFilterTime(value string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, err
	}
	_, offset := parsed.Zone()
	if offset != 0 {
		return time.Time{}, errors.New("timestamp is not UTC")
	}
	return parsed, nil
}

func logPageURL(r *http.Request, typ, cursor string) string {
	query := r.URL.Query()
	query.Del("cursor")
	query.Del("tail")
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	path := r.URL.Path
	if typ != "" && !strings.HasSuffix(path, "/"+typ) {
		path = strings.TrimRight(path, "/") + "/" + typ
	}
	if len(query) == 0 {
		return path
	}
	return path + "?" + query.Encode()
}

// ClearLogsForm clears one non-audit log through the session-authenticated form route.
func (h *LogsHandler) ClearLogsForm(w http.ResponseWriter, r *http.Request) {
	typ := strings.TrimSpace(chi.URLParam(r, "type"))
	back := adminPagePath(r, "/logs/"+url.PathEscape(typ))
	if err := r.ParseForm(); err != nil {
		h.renderLogsPage(w, r, http.StatusBadRequest, "errors.validation_failed")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		h.renderLogsPage(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	if r.Form.Get("confirm") != "CLEAR" {
		h.renderLogsPage(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	auditType := strings.TrimSuffix(h.auditFile, filepath.Ext(h.auditFile))
	if strings.EqualFold(typ, h.auditFile) || strings.EqualFold(typ, auditType) || strings.EqualFold(typ, "audit") || strings.HasPrefix(strings.ToLower(typ), "audit-") {
		h.renderLogsPage(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	path, err := h.logPath(typ)
	if err != nil {
		h.renderLogsPage(w, r, http.StatusNotFound, "errors.admin.logs.log_file_not_found")
		return
	}
	if err := os.Truncate(path, 0); err != nil {
		h.renderLogsPage(w, r, http.StatusInternalServerError, "errors.admin.core.failed_to_clear_logs")
		return
	}
	http.Redirect(w, r, back+"?cleared=1", http.StatusSeeOther)
}

type LogEntry struct {
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`
	Source    string `json:"source"`
	Message   string `json:"message"`
}

// ListLogFiles returns the available log files without exposing their paths.
func (h *LogsHandler) ListLogFiles(w http.ResponseWriter, r *http.Request) {
	result, err := h.availableLogFiles()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.logs.failed_to_read_logs_directory"))
		return
	}
	writeJSON(w, http.StatusOK, route.AdminLogsResponse{Files: result})
}

func (h *LogsHandler) availableLogFiles() ([]route.AdminLogFile, error) {
	files, err := os.ReadDir(h.logsDir)
	if err != nil {
		return nil, err
	}
	result := make([]route.AdminLogFile, 0, len(files))
	for _, file := range files {
		if file.IsDir() || filepath.Base(file.Name()) != file.Name() || (file.Name() != h.auditFile && !strings.HasSuffix(file.Name(), ".log") && !strings.HasSuffix(file.Name(), ".jsonl")) {
			continue
		}
		info, err := file.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		typ := file.Name()
		typ = strings.TrimSuffix(typ, ".log")
		if !logTypePattern.MatchString(typ) {
			continue
		}
		result = append(result, route.AdminLogFile{Type: typ, Size: info.Size(), ModifiedAt: info.ModTime().UTC().Format(time.RFC3339)})
	}
	return result, nil
}

// GetLogs retrieves one bounded, filtered log page.
func (h *LogsHandler) GetLogs(w http.ResponseWriter, r *http.Request) {
	query, queryErr := url.ParseQuery(r.URL.RawQuery)
	if queryErr != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	typ := strings.TrimSpace(chi.URLParam(r, "type"))
	path, err := h.logPath(typ)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "errors.admin.logs.log_file_not_found"))
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed < 1 || parsed > 500 {
			RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
			return
		}
		limit = parsed
	}
	var since, until time.Time
	for key, target := range map[string]*time.Time{"since": &since, "until": &until} {
		if value := query.Get(key); value != "" {
			parsed, parseErr := time.Parse(time.RFC3339, value)
			if parseErr != nil {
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
	if !since.IsZero() && !until.IsZero() && !since.Before(until) {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	lines, err := readLogLines(path)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.logs.failed_to_read_logs"))
		return
	}
	entries := make([]route.AdminLogEntry, 0, len(lines))
	search := strings.ToLower(query.Get("q"))
	for index := len(lines) - 1; index >= 0; index-- {
		entry := h.parseLine(lines[index])
		stamp, parseErr := parseLogTimestamp(entry.Timestamp)
		if !since.IsZero() || !until.IsZero() {
			if parseErr != nil || (!since.IsZero() && stamp.Before(since)) || (!until.IsZero() && !stamp.Before(until)) {
				continue
			}
		}
		searchable := strings.ToLower(entry.Message + " " + entry.Level + " " + entry.Source + " " + entry.Timestamp)
		if search != "" && !strings.Contains(searchable, search) {
			continue
		}
		entries = append(entries, route.AdminLogEntry{Timestamp: entry.Timestamp, Level: entry.Level, Source: entry.Source, Message: redactLogLine(entry.Message)})
	}
	offset, err := decodeLogCursor(query.Get("cursor"))
	if err != nil || offset > len(entries) {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	end := offset + limit
	var cursor *string
	if end < len(entries) {
		encoded := encodeLogCursor(end)
		cursor = &encoded
	} else {
		end = len(entries)
	}
	writeJSON(w, http.StatusOK, route.AdminLogEntriesResponse{Entries: entries[offset:end], NextCursor: cursor})
}

func (h *LogsHandler) logPath(typ string) (string, error) {
	if !logTypePattern.MatchString(typ) || filepath.Base(typ) != typ || strings.ContainsAny(typ, `/\\`) {
		return "", os.ErrNotExist
	}
	pathName := typ + ".log"
	if typ == h.auditFile || strings.HasSuffix(typ, ".log") || strings.HasSuffix(typ, ".jsonl") {
		pathName = typ
	}
	path := filepath.Join(h.logsDir, pathName)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", os.ErrNotExist
	}
	return path, nil
}

func readLogLines(path string) ([]string, error) {
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var lines []string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		if line := scanner.Text(); line != "" {
			lines = append(lines, line)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	return lines, nil
}

func parseLogTimestamp(value string) (time.Time, error) {
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return parsed, nil
	}
	return time.Parse("2006-01-02 15:04:05", value)
}

func encodeLogCursor(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

func decodeLogCursor(cursor string) (int, error) {
	if cursor == "" {
		return 0, nil
	}
	value, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, err
	}
	offset, err := strconv.Atoi(string(value))
	if err != nil || offset < 0 {
		return 0, errors.New("invalid cursor")
	}
	return offset, nil
}

// DownloadLogs allows downloading the complete log file
func (h *LogsHandler) DownloadLogs(w http.ResponseWriter, r *http.Request) {
	typ := strings.TrimSpace(chi.URLParam(r, "type"))
	path, err := h.logPath(typ)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.admin.logs.log_file_not_found"))
		return
	}

	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(path)))
	w.Header().Set("Content-Type", "text/plain")
	http.ServeFile(w, r, path)
}

// ClearLogs clears all log entries
func (h *LogsHandler) ClearLogs(w http.ResponseWriter, r *http.Request) {
	// Truncate log file
	if err := os.Truncate(h.logFile, 0); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_clear_logs"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message": Translate(r, "success.admin.logs.logs_cleared_successfully"),
	})
}

// DeleteLogType truncates one named log file; audit logs are append-only.
func (h *LogsHandler) DeleteLogType(w http.ResponseWriter, r *http.Request) {
	typ := strings.TrimSpace(chi.URLParam(r, "type"))
	auditType := strings.TrimSuffix(h.auditFile, filepath.Ext(h.auditFile))
	if strings.EqualFold(typ, h.auditFile) || strings.EqualFold(typ, auditType) || strings.EqualFold(typ, "audit") || strings.HasPrefix(strings.ToLower(typ), "audit-") {
		RespondError(w, r, http.StatusForbidden, "FORBIDDEN", Translate(r, "errors.forbidden"))
		return
	}
	path, err := h.logPath(typ)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "errors.admin.logs.log_file_not_found"))
		return
	}
	if err := os.Truncate(path, 0); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_clear_logs"))
		return
	}
	writeJSON(w, http.StatusOK, route.AdminLogDeleteResponse{Type: typ, Deleted: true})
}

// GetLogStats returns statistics about the logs
func (h *LogsHandler) GetLogStats(w http.ResponseWriter, r *http.Request) {
	// Read all logs
	logs, err := h.readLogs(-1)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.logs.failed_to_read_logs"))
		return
	}

	stats := map[string]interface{}{
		"total":   len(logs),
		"debug":   0,
		"info":    0,
		"warn":    0,
		"error":   0,
		"fatal":   0,
		"sources": make(map[string]int),
	}

	for _, log := range logs {
		switch log.Level {
		case "DEBUG":
			stats["debug"] = stats["debug"].(int) + 1
		case "INFO":
			stats["info"] = stats["info"].(int) + 1
		case "WARN":
			stats["warn"] = stats["warn"].(int) + 1
		case "ERROR":
			stats["error"] = stats["error"].(int) + 1
		case "FATAL":
			stats["fatal"] = stats["fatal"].(int) + 1
		}

		sources := stats["sources"].(map[string]int)
		sources[log.Source]++
	}

	writeJSON(w, http.StatusOK, stats)
}

// StreamLogs streams logs in real-time (Server-Sent Events)
func (h *LogsHandler) StreamLogs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	flusher, ok := w.(http.Flusher)
	if !ok {
		InternalError(w, r, Translate(r, "errors.admin.logs.streaming_unsupported"))
		return
	}

	// Get current file size
	fileInfo, err := os.Stat(h.logFile)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.logs.failed_to_stat_log_file"))
		return
	}

	lastSize := fileInfo.Size()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	// AI.md requirements: clients reconnect with a 3s base delay after a clean close
	if _, err := fmt.Fprint(w, "retry: 3000\n\n"); err != nil {
		return
	}
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-lifecycle.Done():
			if _, err := fmt.Fprint(w, "event: shutdown\ndata: {}\n\n"); err != nil {
				return
			}
			flusher.Flush()
			return
		case <-ticker.C:
			// Check for new content
			fileInfo, err := os.Stat(h.logFile)
			if err != nil {
				continue
			}

			if fileInfo.Size() > lastSize {
				// Read new content
				file, err := os.Open(h.logFile)
				if err != nil {
					continue
				}

				if _, err := file.Seek(lastSize, 0); err != nil {
					_ = file.Close()
					return
				}
				scanner := bufio.NewScanner(file)

				for scanner.Scan() {
					line := scanner.Text()
					if line != "" {
						entry := h.parseLine(line)
						if err := writeSSEEvent(w, "log", entry); err != nil {
							_ = file.Close()
							return
						}
					}
				}

				if err := file.Close(); err != nil {
					log.Printf("WARNING: failed to close streamed log file: %v", err)
					return
				}
				lastSize = fileInfo.Size()
				flusher.Flush()
			}
		}
	}
}

// Helper: write a Server-Sent Event using the standard SSE wire framing
// ("event: <name>\ndata: <json>\n\n").
func writeSSEEvent(w http.ResponseWriter, event string, data interface{}) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
	return err
}

// Helper: Read logs from file
func (h *LogsHandler) readLogs(tailLines int) (result []LogEntry, retErr error) {
	// Check if log file exists
	if _, err := os.Stat(h.logFile); os.IsNotExist(err) {
		// Return empty logs if file doesn't exist yet
		return []LogEntry{}, nil
	}

	file, err := os.Open(h.logFile)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()

	var lines []string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	// Apply tail if requested
	if tailLines > 0 && len(lines) > tailLines {
		lines = lines[len(lines)-tailLines:]
	}

	// Parse lines into log entries
	logs := make([]LogEntry, 0, len(lines))
	for _, line := range lines {
		if line != "" {
			logs = append(logs, h.parseLine(line))
		}
	}

	return logs, nil
}

// Helper: Parse a log line into a LogEntry
func (h *LogsHandler) parseLine(line string) LogEntry {
	// Expected format: [2025-12-13 10:30:45] [INFO] [server] Message here
	entry := LogEntry{
		Timestamp: "",
		Level:     "INFO",
		Source:    "unknown",
		Message:   maskAuditText(line),
	}
	var structured struct {
		Time      string `json:"time"`
		Level     string `json:"level"`
		Source    string `json:"source"`
		Logger    string `json:"logger"`
		Message   string `json:"msg"`
		Error     string `json:"error"`
		IP        string `json:"ip"`
		Method    string `json:"method"`
		Path      string `json:"path"`
		Status    int    `json:"status"`
		Size      int64  `json:"size"`
		UserAgent string `json:"ua"`
	}
	if json.Unmarshal([]byte(line), &structured) == nil && structured.Time != "" {
		entry.Timestamp = structured.Time
		if structured.Level != "" {
			entry.Level = strings.ToUpper(structured.Level)
		}
		if structured.Source != "" {
			entry.Source = structured.Source
		} else if structured.Logger != "" {
			entry.Source = structured.Logger
		}
		fields := []string{structured.Message, structured.Error, structured.IP, structured.Method, structured.Path, structured.UserAgent}
		if structured.Status != 0 {
			fields = append(fields, strconv.Itoa(structured.Status))
		}
		if structured.Size != 0 {
			fields = append(fields, strconv.FormatInt(structured.Size, 10))
		}
		entry.Message = maskAuditText(strings.Join(fields, " "))
		return entry
	}
	if open, close := strings.IndexByte(line, '['), strings.IndexByte(line, ']'); open > 0 && close > open {
		if parsed, err := time.Parse("02/Jan/2006:15:04:05 -0700", line[open+1:close]); err == nil {
			entry.Timestamp = parsed.Format(time.RFC3339)
			fields := strings.Fields(line)
			if len(fields) > 0 {
				entry.Source = fields[0]
			}
			after := strings.Fields(line[close+1:])
			if len(after) > 3 {
				if status, err := strconv.Atoi(after[3]); err == nil {
					switch {
					case status >= 500:
						entry.Level = "ERROR"
					case status >= 400:
						entry.Level = "WARN"
					}
				}
			}
			return entry
		}
	}
	if timeEnd := strings.IndexByte(line, ' '); timeEnd > 0 {
		if parsed, err := time.Parse(time.RFC3339Nano, line[:timeEnd]); err == nil {
			entry.Timestamp = parsed.Format(time.RFC3339)
			remainder := strings.TrimSpace(line[timeEnd+1:])
			if strings.HasPrefix(remainder, "[") {
				parts := strings.SplitN(remainder, "]", 3)
				if len(parts) == 2 {
					entry.Level = strings.TrimPrefix(parts[0], "[")
					entry.Message = maskAuditText(strings.TrimSpace(parts[1]))
					return entry
				}
				if len(parts) >= 3 {
					entry.Level = strings.TrimPrefix(parts[0], "[")
					entry.Source = strings.TrimPrefix(strings.TrimSpace(parts[1]), "[")
					entry.Message = maskAuditText(strings.TrimSpace(parts[2]))
					return entry
				}
			}
			entry.Message = maskAuditText(remainder)
			return entry
		}
	}

	// Try to parse structured log
	if strings.HasPrefix(line, "[") {
		parts := strings.SplitN(line, "]", 4)
		if len(parts) >= 4 {
			entry.Timestamp = strings.TrimPrefix(parts[0], "[")
			entry.Level = strings.TrimPrefix(strings.TrimSpace(parts[1]), "[")
			entry.Source = strings.TrimPrefix(strings.TrimSpace(parts[2]), "[")
			entry.Message = strings.TrimSpace(parts[3])
			entry.Message = maskAuditText(entry.Message)
		}
	}

	return entry
}

// RotateLogs rotates the current log file
func (h *LogsHandler) RotateLogs(w http.ResponseWriter, r *http.Request) {
	// Create archive filename
	timestamp := time.Now().Format("2006-01-02_15-04-05")
	archivePath := filepath.Join(h.logsDir, fmt.Sprintf("weather_%s.log", timestamp))

	// Copy current log to archive
	if err := copyFile(h.logFile, archivePath); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.logs.failed_to_archive_logs"))
		return
	}

	// Truncate current log file
	if err := os.Truncate(h.logFile, 0); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.logs.failed_to_truncate_log_file"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message": Translate(r, "success.admin.logs.logs_rotated_successfully"),
		"archive": archivePath,
	})
}

// ListArchivedLogs lists all archived log files
func (h *LogsHandler) ListArchivedLogs(w http.ResponseWriter, r *http.Request) {
	files, err := os.ReadDir(h.logsDir)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.logs.failed_to_read_logs_directory"))
		return
	}

	archives := make([]map[string]interface{}, 0)
	for _, file := range files {
		if file.IsDir() || !strings.HasPrefix(file.Name(), "weather_") {
			continue
		}

		info, err := file.Info()
		if err != nil {
			continue
		}

		archives = append(archives, map[string]interface{}{
			"name": file.Name(),
			"size": info.Size(),
			"date": info.ModTime().Format("2006-01-02 15:04:05"),
		})
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"archives": archives})
}

// Helper: Copy file
func copyFile(src, dst string) (retErr error) {
	sourceFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, sourceFile.Close()) }()

	destFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, destFile.Close()) }()

	_, err = destFile.ReadFrom(sourceFile)
	return err
}

// GetAuditLogs retrieves audit logs with filtering and pagination
func (h *LogsHandler) GetAuditLogs(w http.ResponseWriter, r *http.Request) {
	auditFile := filepath.Join(h.logsDir, h.auditFile)

	// Get query parameters
	query := r.URL.Query()
	limitParam := query.Get("limit")
	if limitParam == "" {
		limitParam = "100"
	}
	offsetParam := query.Get("offset")
	if offsetParam == "" {
		offsetParam = "0"
	}
	eventType := query.Get("event_type")
	username := query.Get("username")
	startDate := query.Get("start_date")
	endDate := query.Get("end_date")

	limit, limitErr := strconv.Atoi(limitParam)
	offset, offsetErr := strconv.Atoi(offsetParam)
	if limitErr != nil || limit < 1 || limit > 500 || offsetErr != nil || offset < 0 {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	if err := validateAuditDates(startDate, endDate); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}

	// Read audit log
	events, total, err := h.readAuditLogs(auditFile, limit, offset, eventType, username, startDate, endDate)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "READ_FAILED", Translate(r, "errors.admin.logs.failed_to_read_audit_logs"))
		return
	}

	writeJSON(w, http.StatusOK, route.AdminAuditLogsResponse{OK: true, Data: route.AdminAuditLogsData{Events: auditEventDTOs(events), Total: total, Limit: limit, Offset: offset}})
}

// DownloadAuditLogs allows downloading the complete audit log file
func (h *LogsHandler) DownloadAuditLogs(w http.ResponseWriter, r *http.Request) {
	auditFile := filepath.Join(h.logsDir, h.auditFile)
	if info, err := os.Stat(auditFile); err != nil || !info.Mode().IsRegular() {
		NotFound(w, r, Translate(r, "errors.admin.logs.log_file_not_found"))
		return
	}
	events, _, err := h.readAuditLogs(auditFile, -1, 0, "", "", "", "")
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "READ_FAILED", Translate(r, "errors.admin.logs.failed_to_read_audit_logs"))
		return
	}
	format := strings.ToLower(r.URL.Query().Get("format"))
	if format == "" {
		format = "json"
	}
	h.exportAuditEvents(w, r, events, format)
}

// SearchAuditLogs searches audit logs with advanced filtering
func (h *LogsHandler) SearchAuditLogs(w http.ResponseWriter, r *http.Request) {
	var req route.AdminAuditSearchRequest

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.admin.logs.invalid_search_parameters"))
		return
	}

	// Default limits
	if req.Limit == 0 {
		req.Limit = 100
	}
	if req.Limit < 1 || req.Limit > 500 || req.Offset < 0 {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	if err := validateAuditDates(req.StartDate, req.EndDate); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}

	auditFile := filepath.Join(h.logsDir, h.auditFile)
	events, total, err := h.searchAuditLogs(auditFile, req)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "SEARCH_FAILED", Translate(r, "errors.admin.logs.failed_to_search_audit_logs"))
		return
	}

	writeJSON(w, http.StatusOK, route.AdminAuditLogsResponse{OK: true, Data: route.AdminAuditLogsData{Events: auditEventDTOs(events), Total: total, Limit: req.Limit, Offset: req.Offset}})
}

// GetAuditStats returns statistics about audit events
func (h *LogsHandler) GetAuditStats(w http.ResponseWriter, r *http.Request) {
	auditFile := filepath.Join(h.logsDir, h.auditFile)

	// Read all audit logs
	events, _, err := h.readAuditLogs(auditFile, -1, 0, "", "", "", "")
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "READ_FAILED", Translate(r, "errors.admin.logs.failed_to_read_audit_logs"))
		return
	}

	stats := map[string]interface{}{
		"total":           len(events),
		"successful":      0,
		"failed":          0,
		"event_types":     make(map[string]int),
		"users":           make(map[string]int),
		"recent_events":   []service.AuditEvent{},
		"recent_failures": []service.AuditEvent{},
		"top_event_types": []map[string]interface{}{},
		"hourly_activity": make(map[string]int),
	}

	for _, event := range events {
		if event.Result == "success" {
			stats["successful"] = stats["successful"].(int) + 1
		} else {
			stats["failed"] = stats["failed"].(int) + 1
		}

		// Count event types
		eventTypes := stats["event_types"].(map[string]int)
		eventTypes[event.Event]++

		// Count users
		if event.Actor.ID != "" {
			users := stats["users"].(map[string]int)
			users[maskAuditIdentifier(event.Actor.ID)]++
		}

		// Hourly activity (last 24 hours)
		hour := event.Time.Format("2006-01-02 15")
		hourlyActivity := stats["hourly_activity"].(map[string]int)
		hourlyActivity[hour]++
	}

	// Get recent events (last 10)
	if len(events) > 10 {
		stats["recent_events"] = events[:10]
	} else {
		stats["recent_events"] = events
	}

	// Get recent failures
	failures := []service.AuditEvent{}
	for _, event := range events {
		if event.Result == "failure" {
			failures = append(failures, event)
			if len(failures) >= 10 {
				break
			}
		}
	}
	stats["recent_failures"] = failures

	statsData := route.AdminAuditStatsData{
		Total: stats["total"].(int), Successful: stats["successful"].(int), Failed: stats["failed"].(int),
		EventTypes: stats["event_types"].(map[string]int), Users: stats["users"].(map[string]int),
		RecentEvents:   auditEventDTOs(stats["recent_events"].([]service.AuditEvent)),
		RecentFailures: auditEventDTOs(stats["recent_failures"].([]service.AuditEvent)),
		TopEventTypes:  stats["top_event_types"].([]map[string]interface{}), HourlyActivity: stats["hourly_activity"].(map[string]int),
	}
	writeJSON(w, http.StatusOK, route.AdminAuditStatsResponse{OK: true, Data: statsData})
}

func auditEventDTOs(events []service.AuditEvent) []route.AdminAuditEvent {
	result := make([]route.AdminAuditEvent, 0, len(events))
	for _, event := range events {
		maskAuditEvent(&event)
		converted := route.AdminAuditEvent{
			ID: event.ID, RequestID: event.RequestID, Time: event.Time.UTC().Format(time.RFC3339Nano),
			Event: event.Event, Category: event.Category, Severity: event.Severity,
			Actor:   route.AdminAuditActor{Type: event.Actor.Type, ID: event.Actor.ID, IP: event.Actor.IP, UserAgent: event.Actor.UserAgent},
			Details: event.Details, Result: event.Result, Prev: event.Prev, NodeID: event.NodeID, Reason: event.Reason, Source: event.Source,
		}
		if event.Target != nil {
			converted.Target = &route.AdminAuditTarget{Type: event.Target.Type, ID: event.Target.ID}
		}
		result = append(result, converted)
	}
	return result
}

func validateAuditDates(startDate, endDate string) error {
	var start, end time.Time
	if startDate != "" {
		parsed, err := time.Parse("2006-01-02", startDate)
		if err != nil {
			return errors.New("start_date must use YYYY-MM-DD")
		}
		start = parsed
	}
	if endDate != "" {
		parsed, err := time.Parse("2006-01-02", endDate)
		if err != nil {
			return errors.New("end_date must use YYYY-MM-DD")
		}
		end = parsed
	}
	if !start.IsZero() && !end.IsZero() && end.Before(start) {
		return errors.New("end_date must not be before start_date")
	}
	return nil
}

// Helper: Read audit logs from file
func (h *LogsHandler) readAuditLogs(filePath string, limit, offset int, eventType, username, startDate, endDate string) (events []service.AuditEvent, count int, retErr error) {
	// Check if file exists
	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		// Return empty events if file doesn't exist yet
		return []service.AuditEvent{}, 0, nil
	}

	file, err := os.Open(filePath)
	if err != nil {
		return nil, 0, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()

	var allEvents []service.AuditEvent
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	// Parse start and end dates if provided
	var start, end time.Time
	if startDate != "" {
		start, _ = time.Parse("2006-01-02", startDate)
	}
	if endDate != "" {
		end, _ = time.Parse("2006-01-02", endDate)
		// Include full end date
		end = end.AddDate(0, 0, 1)
	}

	for scanner.Scan() {
		var event service.AuditEvent
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			// Skip invalid lines
			continue
		}

		// Apply filters
		if eventType != "" && event.Event != eventType {
			continue
		}
		if username != "" && event.Actor.ID != username {
			continue
		}
		if !start.IsZero() && event.Time.Before(start) {
			continue
		}
		if !end.IsZero() && !event.Time.Before(end) {
			continue
		}

		allEvents = append(allEvents, event)
	}

	if err := scanner.Err(); err != nil {
		return nil, 0, err
	}

	// Reverse to show newest first
	for i := len(allEvents)/2 - 1; i >= 0; i-- {
		opp := len(allEvents) - 1 - i
		allEvents[i], allEvents[opp] = allEvents[opp], allEvents[i]
	}

	total := len(allEvents)

	// Apply pagination
	if offset >= len(allEvents) && offset > 0 {
		return []service.AuditEvent{}, total, nil
	}
	if offset > 0 {
		allEvents = allEvents[offset:]
	}
	if limit > 0 && limit < len(allEvents) {
		allEvents = allEvents[:limit]
	}

	return allEvents, total, nil
}

// Helper: Search audit logs with advanced filtering
func (h *LogsHandler) searchAuditLogs(filePath string, searchReq route.AdminAuditSearchRequest) (events []service.AuditEvent, count int, retErr error) {
	// Check if file exists
	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		return []service.AuditEvent{}, 0, nil
	}

	file, err := os.Open(filePath)
	if err != nil {
		return nil, 0, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()

	var allEvents []service.AuditEvent
	scanner := bufio.NewScanner(file)

	// Parse dates
	var start, end time.Time
	if searchReq.StartDate != "" {
		start, _ = time.Parse("2006-01-02", searchReq.StartDate)
	}
	if searchReq.EndDate != "" {
		end, _ = time.Parse("2006-01-02", searchReq.EndDate)
		end = end.AddDate(0, 0, 1)
	}

	for scanner.Scan() {
		var event service.AuditEvent
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			continue
		}

		// Apply all filters
		if searchReq.EventType != "" && event.Event != searchReq.EventType {
			continue
		}
		if searchReq.Username != "" && event.Actor.ID != searchReq.Username {
			continue
		}
		if searchReq.IP != "" && event.Actor.IP != searchReq.IP {
			continue
		}
		if searchReq.Success != nil {
			isSuccess := event.Result == "success"
			if isSuccess != *searchReq.Success {
				continue
			}
		}
		if !start.IsZero() && event.Time.Before(start) {
			continue
		}
		if !end.IsZero() && !event.Time.Before(end) {
			continue
		}

		allEvents = append(allEvents, event)
	}

	if err := scanner.Err(); err != nil {
		return nil, 0, err
	}

	// Reverse to show newest first
	for i := len(allEvents)/2 - 1; i >= 0; i-- {
		opp := len(allEvents) - 1 - i
		allEvents[i], allEvents[opp] = allEvents[opp], allEvents[i]
	}

	total := len(allEvents)

	// Apply pagination
	if searchReq.Offset > 0 && searchReq.Offset < len(allEvents) {
		allEvents = allEvents[searchReq.Offset:]
	}
	if searchReq.Limit > 0 && searchReq.Limit < len(allEvents) {
		allEvents = allEvents[:searchReq.Limit]
	}

	return allEvents, total, nil
}
