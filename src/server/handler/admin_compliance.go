package handler

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/oklog/ulid/v2"
	"gopkg.in/yaml.v3"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

type complianceStandard = serverroute.ComplianceStandard

var complianceStandardNames = []struct{ id, name string }{
	{"gdpr", "General Data Protection Regulation"}, {"ccpa", "California Consumer Privacy Act"},
	{"hipaa", "Health Insurance Portability and Accountability Act"}, {"soc2", "Service Organization Control 2"},
	{"pci_dss", "Payment Card Industry Data Security Standard"}, {"iso27001", "Information Security Management"},
	{"fedramp", "Federal Risk and Authorization Management"}, {"lgpd", "Lei Geral de Proteção de Dados"},
	{"pipeda", "Personal Information Protection and Electronic Documents Act"}, {"appi", "Act on Protection of Personal Information"},
	{"pdpa", "Personal Data Protection Act"},
}

func complianceEnabled(cfg *config.AppConfig, id string) bool {
	if cfg == nil {
		return false
	}
	c := cfg.Server.Compliance
	switch id {
	case "gdpr":
		return c.GDPR
	case "ccpa":
		return c.CCPA
	case "hipaa":
		return c.HIPAA
	case "soc2":
		return c.SOC2
	case "pci_dss":
		return c.PCIDSS
	case "iso27001":
		return c.ISO27001
	case "fedramp":
		return c.FedRAMP
	case "lgpd":
		return c.LGPD
	case "pipeda":
		return c.PIPEDA
	case "appi":
		return c.APPI
	case "pdpa":
		return c.PDPA
	default:
		return false
	}
}

func setComplianceEnabled(cfg *config.AppConfig, id string, value bool) bool {
	switch id {
	case "gdpr":
		cfg.Server.Compliance.GDPR = value
	case "ccpa":
		cfg.Server.Compliance.CCPA = value
	case "hipaa":
		cfg.Server.Compliance.HIPAA = value
	case "soc2":
		cfg.Server.Compliance.SOC2 = value
	case "pci_dss":
		cfg.Server.Compliance.PCIDSS = value
	case "iso27001":
		cfg.Server.Compliance.ISO27001 = value
	case "fedramp":
		cfg.Server.Compliance.FedRAMP = value
	case "lgpd":
		cfg.Server.Compliance.LGPD = value
	case "pipeda":
		cfg.Server.Compliance.PIPEDA = value
	case "appi":
		cfg.Server.Compliance.APPI = value
	case "pdpa":
		cfg.Server.Compliance.PDPA = value
	default:
		return false
	}
	return true
}

func listComplianceStandards(cfg *config.AppConfig) []complianceStandard {
	out := make([]complianceStandard, 0, len(complianceStandardNames))
	for _, item := range complianceStandardNames {
		out = append(out, complianceStandard{ID: item.id, Name: item.name, Enabled: complianceEnabled(cfg, item.id)})
	}
	return out
}

// GetComplianceStatus returns the same status representation used by the admin page.
func GetComplianceStatus(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	status := localizeComplianceAssessment(r, evaluateCompliance(cfg))
	breaches, err := (&model.BreachModel{Store: database.GetServerStore()}).List()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "DATABASE_ERROR", "Compliance status is unavailable")
		return
	}
	RespondSuccess(w, r, "", serverroute.ComplianceStatusResponse{Standards: localizeComplianceStandards(r, listComplianceStandards(cfg)), Assessment: status, BreachCount: len(breaches)})
}

func GenerateComplianceReport(w http.ResponseWriter, r *http.Request) {
	var body serverroute.ComplianceReportRequest
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			RespondError(w, r, 400, "INVALID_INPUT", "Invalid report request")
			return
		}
		if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			RespondError(w, r, 400, "INVALID_INPUT", "Invalid report request")
			return
		}
	}
	cfg := config.GetGlobalConfig()
	if body.Standard != "" && (!validComplianceStandard(body.Standard) || !complianceEnabled(cfg, body.Standard)) {
		RespondError(w, r, 422, "INVALID_INPUT", "Standard must name an enabled compliance standard")
		return
	}
	standards := enabledComplianceStandards(cfg, body.Standard)
	if len(standards) == 0 {
		RespondError(w, r, 422, "INVALID_INPUT", "Enable at least one compliance standard before generating a report")
		return
	}
	generated := time.Now().UTC()
	id := uuid.NewString()
	payload, err := json.Marshal(complianceReportRequest(body))
	if err == nil {
		_, err = database.GetServerStore().ExecContext(context.Background(), `INSERT INTO compliance_reports (id,status,requested_by,created_at,payload) VALUES (?,'queued',?,?,?)`, id, AdminUsername(r), generated.Format(time.RFC3339Nano), payload)
	}
	if err != nil {
		RespondError(w, r, 500, "DATABASE_ERROR", "Could not persist compliance report")
		return
	}
	logComplianceEvent(r, "compliance.report_generated", map[string]interface{}{"report_id": id, "standards": len(standards), "actor": AdminUsername(r)})
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, http.StatusAccepted, APIResponse{OK: true, Data: serverroute.ComplianceReportQueuedResponse{ReportID: id, Status: "queued", StatusURL: complianceAPIPath(r, "/compliance/report/"+id)}})
}

func GetComplianceReport(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "report_id")
	var status string
	var payload []byte
	err := database.GetServerStore().QueryRowContext(r.Context(), `SELECT status,payload FROM compliance_reports WHERE id=?`, id).Scan(&status, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		RespondError(w, r, 404, "NOT_FOUND", "Compliance report not found")
		return
	}
	if err != nil {
		RespondError(w, r, 500, "DATABASE_ERROR", "Compliance report unavailable")
		return
	}
	if status != "ready" {
		w.Header().Set("Retry-After", "2")
		w.WriteHeader(http.StatusAccepted)
		if !middleware.IsAdminFrontendPath(r.URL.Path) {
			writeJSON(w, http.StatusAccepted, APIResponse{OK: true, Data: serverroute.ComplianceReportStatusResponse{ReportID: id, Status: status}})
		}
		return
	}
	var snapshot serverroute.ComplianceReportSnapshot
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		RespondError(w, r, 500, "DATABASE_ERROR", "Compliance report unavailable")
		return
	}
	snapshot.Standards = localizeComplianceAssessment(r, snapshot.Standards)
	snapshot.Findings = localizeComplianceFindings(r, snapshot.Findings)
	payload, err = json.Marshal(snapshot)
	if err != nil {
		RespondError(w, r, 500, "DATABASE_ERROR", "Compliance report unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="compliance-report-%s.json"`, id))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(payload, '\n'))
}

type complianceReportRequest = serverroute.ComplianceReportRequest

func enabledComplianceStandards(cfg *config.AppConfig, standard string) []model.ComplianceStandardStatus {
	selected := []model.ComplianceStandardStatus{}
	for _, item := range evaluateCompliance(cfg) {
		if item.Enabled && (standard == "" || item.Standard == standard) {
			selected = append(selected, item)
		}
	}
	return selected
}

func marshalComplianceReportSnapshot(id string, generated time.Time, standards []model.ComplianceStandardStatus) ([]byte, error) {
	scores := map[string]*int{}
	findings := []model.ComplianceFinding{}
	controls := []serverroute.ComplianceReportControl{}
	for _, standard := range standards {
		scores[standard.Standard] = standard.Score
		findings = append(findings, standard.Findings...)
		for _, control := range standard.Controls {
			switch control.Status {
			case "pass", "partial", "fail":
				controls = append(controls, serverroute.ComplianceReportControl{ControlID: control.ID, Standard: standard.Standard, Status: control.Status})
			}
		}
	}
	sort.Slice(controls, func(i, j int) bool { return controls[i].ControlID < controls[j].ControlID })
	return json.Marshal(serverroute.ComplianceReportSnapshot{ID: id, GeneratedAt: generated.UTC(), Controls: controls, Standards: standards, Scores: scores, Findings: findings})
}

// ProcessComplianceReports evaluates queued requests and commits each immutable
// snapshot together with its ready state.
func ProcessComplianceReports(ctx context.Context, serverDB *database.Store) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if serverDB == nil {
		return errors.New("compliance report database unavailable")
	}
	rows, err := serverDB.QueryContext(ctx, `SELECT id,payload FROM compliance_reports WHERE status='queued' ORDER BY created_at,id LIMIT 50`)
	if err != nil {
		return err
	}
	type pending struct {
		id      string
		payload []byte
	}
	batch := []pending{}
	for rows.Next() {
		var item pending
		if err := rows.Scan(&item.id, &item.payload); err != nil {
			_ = rows.Close()
			return err
		}
		batch = append(batch, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	for _, item := range batch {
		var request complianceReportRequest
		if err := json.Unmarshal(item.payload, &request); err != nil {
			return err
		}
		cfg := config.GetGlobalConfig()
		standards := enabledComplianceStandards(cfg, request.Standard)
		if len(standards) == 0 {
			if _, err := serverDB.ExecContext(ctx, `UPDATE compliance_reports SET status='failed',error_code='standard_unavailable',completed_at=? WHERE id=? AND status='queued'`, time.Now().UTC().Format(time.RFC3339Nano), item.id); err != nil {
				return err
			}
			continue
		}
		snapshot, err := marshalComplianceReportSnapshot(item.id, time.Now().UTC(), standards)
		if err != nil {
			return err
		}
		err = database.WithTransaction(ctx, serverDB, func(tx *sql.Tx) error {
			result, err := tx.ExecContext(ctx, `UPDATE compliance_reports SET payload=?,status='ready',completed_at=? WHERE id=? AND status='queued'`, snapshot, time.Now().UTC().Format(time.RFC3339Nano), item.id)
			if err != nil {
				return err
			}
			_, err = result.RowsAffected()
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func ListComplianceAudit(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			RespondError(w, r, 400, "INVALID_INPUT", "limit must be between 1 and 100")
			return
		}
		limit = parsed
	}
	conditions := []string{"(action LIKE 'compliance.%' OR resource_type='compliance')"}
	args := []interface{}{}
	if eventType := strings.TrimSpace(r.URL.Query().Get("event_type")); eventType != "" {
		conditions = append(conditions, "action=?")
		args = append(args, eventType)
	}
	for _, bound := range []struct{ name, op string }{{"since", ">="}, {"until", "<"}} {
		if value := r.URL.Query().Get(bound.name); value != "" {
			parsed, err := time.Parse(time.RFC3339, value)
			if err != nil {
				RespondError(w, r, 400, "INVALID_INPUT", bound.name+" must be RFC3339")
				return
			}
			conditions = append(conditions, "timestamp "+bound.op+" ?")
			args = append(args, dbtime.FormatSQLTimestamp(parsed))
		}
	}
	if raw := r.URL.Query().Get("cursor"); raw != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil {
			RespondError(w, r, 400, "INVALID_INPUT", "Invalid audit cursor")
			return
		}
		parts := strings.SplitN(string(decoded), "|", 2)
		if len(parts) != 2 || len(parts[0]) > 64 || parts[0] == "" || parts[1] == "" || len(parts[1]) > 64 {
			RespondError(w, r, 400, "INVALID_INPUT", "Invalid audit cursor")
			return
		}
		conditions = append(conditions, "(timestamp < ? OR (timestamp = ? AND ulid < ?))")
		args = append(args, parts[0], parts[0], parts[1])
	}
	args = append(args, limit+1)
	query := `SELECT ulid,timestamp,actor_type,COALESCE(actor_id,''),action,resource_type,resource_id,ip_address,user_agent,status FROM audit_log WHERE ` + strings.Join(conditions, " AND ") + ` ORDER BY timestamp DESC,ulid DESC LIMIT ?`
	rows, err := database.GetServerStore().QueryContext(r.Context(), query, args...)
	if err != nil {
		RespondError(w, r, 500, "DATABASE_ERROR", "Compliance audit records unavailable")
		return
	}
	defer func() { _ = rows.Close() }()
	type auditRow struct {
		item     serverroute.ComplianceAuditEvent
		sourceIP sql.NullString
		agent    sql.NullString
	}
	items := []serverroute.ComplianceAuditEvent{}
	for rows.Next() {
		var row auditRow
		if err := rows.Scan(&row.item.ID, &row.item.Timestamp, &row.item.ActorType, &row.item.ActorID, &row.item.Event, &row.item.ResourceType, &row.item.ResourceID, &row.sourceIP, &row.agent, &row.item.Status); err != nil {
			RespondError(w, r, 500, "DATABASE_ERROR", "Compliance audit records unavailable")
			return
		}
		row.item.SourceIP = row.sourceIP.String
		row.item.UserAgent = row.agent.String
		items = append(items, row.item)
	}
	if err := rows.Err(); err != nil {
		RespondError(w, r, 500, "DATABASE_ERROR", "Compliance audit records unavailable")
		return
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	nextCursor := ""
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		nextCursor = base64.RawURLEncoding.EncodeToString([]byte(last.Timestamp + "|" + last.ID))
	}
	RespondSuccess(w, r, "", serverroute.ComplianceAuditResponse{Events: items, NextCursor: nextCursor})
}

func SaveComplianceStandardForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderAdminCompliance(w, r, http.StatusBadRequest, "errors.admin.compliance.invalid_breach_request", nil)
		return
	}
	for field := range r.PostForm {
		if field != "csrf_token" && field != "standard" && field != "enabled" {
			renderAdminCompliance(w, r, http.StatusUnprocessableEntity, "errors.admin.compliance.invalid_breach_request", complianceFormValues(r))
			return
		}
	}
	standard := strings.TrimSpace(r.PostFormValue("standard"))
	value := r.PostFormValue("enabled")
	if !validComplianceStandard(standard) || (value != "true" && value != "false") {
		renderAdminCompliance(w, r, http.StatusUnprocessableEntity, "errors.admin.compliance.invalid_breach_request", complianceFormValues(r))
		return
	}
	enabled := value == "true"
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		renderAdminCompliance(w, r, http.StatusInternalServerError, "errors.common.internal_error", complianceFormValues(r))
		return
	}
	old := complianceEnabled(cfg, standard)
	var next config.AppConfig
	raw, err := yaml.Marshal(cfg)
	if err == nil {
		err = yaml.Unmarshal(raw, &next)
	}
	if err != nil || !setComplianceEnabled(&next, standard, enabled) {
		renderAdminCompliance(w, r, http.StatusUnprocessableEntity, "errors.admin.compliance.invalid_breach_request", complianceFormValues(r))
		return
	}
	if old != enabled {
		if err := config.SaveComplianceConfig(&next); err != nil {
			renderAdminCompliance(w, r, http.StatusInternalServerError, "errors.common.internal_error", complianceFormValues(r))
			return
		}
		config.SetGlobalConfig(&next)
		logComplianceEvent(r, "compliance.standard_"+map[bool]string{true: "enabled", false: "disabled"}[enabled], map[string]interface{}{"standard": standard, "previous": old, "enabled": enabled, "actor": AdminUsername(r)})
	}
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, adminPagePath(r, "/compliance"), http.StatusSeeOther)
}

func GenerateComplianceReportForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderAdminCompliance(w, r, http.StatusBadRequest, "errors.admin.compliance.invalid_breach_request", nil)
		return
	}
	for field := range r.PostForm {
		if field != "csrf_token" && field != "standard" {
			renderAdminCompliance(w, r, http.StatusUnprocessableEntity, "errors.admin.compliance.invalid_breach_request", complianceFormValues(r))
			return
		}
	}
	standard := strings.TrimSpace(r.PostFormValue("standard"))
	cfg := config.GetGlobalConfig()
	if (standard != "" && (!validComplianceStandard(standard) || !complianceEnabled(cfg, standard))) || len(enabledComplianceStandards(cfg, standard)) == 0 {
		renderAdminCompliance(w, r, http.StatusUnprocessableEntity, "errors.admin.compliance.invalid_breach_request", complianceFormValues(r))
		return
	}
	generated := time.Now().UTC()
	id := uuid.NewString()
	payload, err := json.Marshal(complianceReportRequest{Standard: standard})
	store := database.GetServerStore()
	if store == nil {
		err = fmt.Errorf("server database unavailable")
	} else if err == nil {
		_, err = store.ExecContext(r.Context(), `INSERT INTO compliance_reports (id,status,requested_by,created_at,payload) VALUES (?,'queued',?,?,?)`, id, AdminUsername(r), generated.Format(time.RFC3339Nano), payload)
	}
	if err != nil {
		renderAdminCompliance(w, r, http.StatusInternalServerError, "errors.common.internal_error", complianceFormValues(r))
		return
	}
	logComplianceEvent(r, "compliance.report_generated", map[string]interface{}{"report_id": id, "standards": len(enabledComplianceStandards(cfg, standard)), "actor": AdminUsername(r)})
	http.Redirect(w, r, adminPagePath(r, "/compliance/report/"+id), http.StatusSeeOther)
}

func GetComplianceStandards(w http.ResponseWriter, r *http.Request) {
	RespondSuccess(w, r, "", serverroute.ComplianceStandardsResponse{Standards: listComplianceStandards(config.GetGlobalConfig())})
}

func PatchComplianceStandard(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var body serverroute.ComplianceStandardPatch
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.Enabled == nil || dec.Decode(&struct{}{}) != io.EOF {
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", "Expected exactly a standard and boolean enabled value")
		return
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Configuration unavailable")
		return
	}
	standard := strings.ToLower(strings.TrimSpace(body.Standard))
	old := complianceEnabled(cfg, standard)
	var next config.AppConfig
	encoded, err := yaml.Marshal(cfg)
	if err == nil {
		err = yaml.Unmarshal(encoded, &next)
	}
	if err != nil || !setComplianceEnabled(&next, standard, *body.Enabled) {
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", "Unknown compliance standard")
		return
	}
	if old != *body.Enabled {
		if err := config.SaveComplianceConfig(&next); err != nil {
			RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Compliance setting could not be saved")
			return
		}
		config.SetGlobalConfig(&next)
		logComplianceEvent(r, "compliance.standard_"+map[bool]string{true: "enabled", false: "disabled"}[*body.Enabled], map[string]interface{}{"standard": standard, "previous": old, "enabled": *body.Enabled, "actor": AdminUsername(r)})
	}
	RespondSuccess(w, r, "", serverroute.ComplianceStandardResponse{Standard: standard, Enabled: *body.Enabled})
}

func ShowAdminCompliance(w http.ResponseWriter, r *http.Request) {
	renderAdminCompliance(w, r, http.StatusOK, "", nil)
}

func complianceFormValues(r *http.Request) map[string]string {
	return map[string]string{"standard": strings.TrimSpace(r.PostFormValue("standard")), "enabled": r.PostFormValue("enabled")}
}

func renderAdminCompliance(w http.ResponseWriter, r *http.Request, status int, errorKey string, values map[string]string) {
	formActive := values != nil
	cfg := config.GetGlobalConfig()
	breaches, err := (&model.BreachModel{Store: database.GetServerStore()}).List()
	if err != nil {
		if status == http.StatusOK {
			status = http.StatusInternalServerError
			errorKey = "errors.common.internal_error"
		} else {
			http.Error(w, Translate(r, "errors.common.internal_error"), http.StatusInternalServerError)
			return
		}
	}
	if values == nil {
		values = map[string]string{}
	}
	middleware.RenderHTML(w, r, status, "admin/admin_compliance.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": "Compliance", "page": "compliance", "standards": localizeComplianceStandards(r, listComplianceStandards(cfg)), "assessment": localizeComplianceAssessment(r, evaluateCompliance(cfg)), "breaches": breaches,
		"adminPath": adminPagePath(r, ""), "flash": TakeFlash(w, r), "form_error": errorKey,
		"form_active": formActive, "form_standard": values["standard"], "form_enabled": values["enabled"],
	}))
}

func localizeComplianceStandards(r *http.Request, standards []complianceStandard) []complianceStandard {
	localized := make([]complianceStandard, len(standards))
	copy(localized, standards)
	for index := range localized {
		localized[index].Name = Translate(r, "admin.compliance.standard."+localized[index].ID)
	}
	return localized
}

func localizeComplianceAssessment(r *http.Request, assessment []model.ComplianceStandardStatus) []model.ComplianceStandardStatus {
	localized := make([]model.ComplianceStandardStatus, len(assessment))
	copy(localized, assessment)
	for standardIndex := range localized {
		localized[standardIndex].Controls = append([]model.ComplianceControl(nil), localized[standardIndex].Controls...)
		for controlIndex := range localized[standardIndex].Controls {
			control := &localized[standardIndex].Controls[controlIndex]
			control.Requirement = translateComplianceAssessmentText(r, "requirement", control.Requirement)
			control.Evidence = translateComplianceAssessmentText(r, "evidence", control.Evidence)
			control.Remediation = translateComplianceAssessmentText(r, "remediation", control.Remediation)
		}
		localized[standardIndex].Findings = localizeComplianceFindings(r, localized[standardIndex].Findings)
	}
	return localized
}

func localizeComplianceFindings(r *http.Request, findings []model.ComplianceFinding) []model.ComplianceFinding {
	localized := make([]model.ComplianceFinding, len(findings))
	copy(localized, findings)
	for index := range localized {
		localized[index].Evidence = translateComplianceAssessmentText(r, "evidence", localized[index].Evidence)
		localized[index].Remediation = translateComplianceAssessmentText(r, "remediation", localized[index].Remediation)
	}
	return localized
}

func translateComplianceAssessmentText(r *http.Request, field, value string) string {
	if value == "" {
		return value
	}
	key := "admin.compliance.assessment." + field + "." + normalizeControlID(value)
	translated := Translate(r, key)
	if translated == key {
		return value
	}
	return translated
}

func ShowAdminComplianceBreaches(w http.ResponseWriter, r *http.Request) {
	breaches, err := (&model.BreachModel{Store: database.GetServerStore()}).List()
	if err != nil {
		http.Error(w, Translate(r, "errors.common.internal_error"), http.StatusInternalServerError)
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_compliance_breaches.tmpl", AdminTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.data_breaches"), "page": "compliance", "breaches": breaches, "adminPath": adminPagePath(r, ""), "flash": TakeFlash(w, r)}))
}

func ShowAdminComplianceBreach(w http.ResponseWriter, r *http.Request) {
	b, err := (&model.BreachModel{Store: database.GetServerStore()}).Get(chiURLParam(r, "breach_id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	counts, _ := (&model.BreachModel{Store: database.GetServerStore()}).NotificationCounts(b.ID)
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_compliance_breach.tmpl", AdminTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.breach_detail"), "page": "compliance", "breach": b, "notificationCounts": counts, "standards": listComplianceStandards(config.GetGlobalConfig()), "adminPath": adminPagePath(r, ""), "flash": TakeFlash(w, r)}))
}

func ShowAdminComplianceInvestigate(w http.ResponseWriter, r *http.Request) {
	b, err := (&model.BreachModel{Store: database.GetServerStore()}).Get(chiURLParam(r, "breach_id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_compliance_investigate.tmpl", AdminTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.investigate_breach"), "page": "compliance", "breach": b, "adminPath": adminPagePath(r, ""), "flash": TakeFlash(w, r)}))
}

func ReportAdminBreach(w http.ResponseWriter, r *http.Request) {
	m := &model.BreachModel{Store: database.GetServerStore()}
	b, err := m.Get(chiURLParam(r, "breach_id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	query := serverroute.ComplianceBreachReportRequest{Authority: r.URL.Query().Get("authority"), Format: r.URL.Query().Get("format")}
	standard := strings.ToLower(strings.TrimSpace(query.Authority))
	if !validComplianceStandard(standard) || !complianceEnabled(config.GetGlobalConfig(), standard) {
		RespondError(w, r, http.StatusUnprocessableEntity, "AUTHORITY_NOT_ENABLED", "Select an enabled compliance standard")
		return
	}
	format := strings.ToLower(query.Format)
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "md" {
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_FORMAT", "Format must be json or md")
		return
	}
	counts, err := m.NotificationCounts(b.ID)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "DATABASE_ERROR", "Breach report unavailable")
		return
	}
	report := serverroute.ComplianceBreachAuthorityReport{BreachID: b.ID, Standard: standard, GeneratedAt: time.Now().UTC(), Severity: b.Severity, Type: b.Type, Summary: b.Summary, Description: b.Description, OccurredAt: b.OccurredAt, DiscoveredAt: b.DiscoveredAt, NotifyDeadline: b.NotifyDeadline, AffectedCount: b.AffectedCount, AffectedData: b.AffectedData, Containment: b.Containment, RootCause: b.RootCause, Remediation: b.Remediation, Notifications: counts, Timeline: b.Timeline}
	logComplianceEvent(r, "compliance.breach_report_generated", map[string]interface{}{"breach_id": b.ID, "standard": standard, "format": format, "actor": AdminUsername(r)})
	var content []byte
	if format == "json" {
		content, err = json.MarshalIndent(report, "", "  ")
		content = append(content, '\n')
	} else {
		var buf strings.Builder
		fmt.Fprintf(&buf, "# Breach report\n\n- Breach: %s\n- Standard: %s\n- Generated: %s\n- Severity: %s\n- Type: %s\n- Occurred: %s\n- Discovered: %s\n- Notification deadline: %s\n- Estimated affected users: %d\n- Affected data: %s\n- Notifications: queued %d, sent %d, failed %d\n\n## Summary\n\n%s\n\n## Description\n\n%s\n\n## Containment\n\n%s\n\n## Root cause\n\n%s\n\n## Remediation\n\n%s\n", b.ID, standard, time.Now().UTC().Format(time.RFC3339), b.Severity, b.Type, b.OccurredAt.Format(time.RFC3339), b.DiscoveredAt.Format(time.RFC3339), b.NotifyDeadline.Format(time.RFC3339), b.AffectedCount, strings.Join(b.AffectedData, ", "), counts["queued"], counts["sent"], counts["failed"], b.Summary, b.Description, b.Containment, b.RootCause, b.Remediation)
		content = []byte(buf.String())
	}
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Breach report could not be generated")
		return
	}
	w.Header().Set("Content-Type", map[string]string{"json": "application/json; charset=utf-8", "md": "text/markdown; charset=utf-8"}[format])
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="breach-%s-%s.%s"`, b.ID, standard, format))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}

func ListComplianceBreaches(w http.ResponseWriter, r *http.Request) {
	items, err := (&model.BreachModel{Store: database.GetServerStore()}).List()
	if err != nil {
		RespondError(w, r, 500, "DATABASE_ERROR", "Could not list breaches")
		return
	}
	RespondSuccess(w, r, "", serverroute.ComplianceBreachListResponse{Breaches: items})
}

func GetComplianceBreach(w http.ResponseWriter, r *http.Request) {
	b, err := (&model.BreachModel{Store: database.GetServerStore()}).Get(chiURLParam(r, "breach_id"))
	if errors.Is(err, model.ErrBreachNotFound) {
		RespondError(w, r, 404, "NOT_FOUND", "Breach not found")
		return
	}
	if err != nil {
		RespondError(w, r, 500, "DATABASE_ERROR", "Could not load breach")
		return
	}
	RespondSuccess(w, r, "", serverroute.ComplianceBreachResponse{Breach: b})
}

func CreateComplianceBreach(w http.ResponseWriter, r *http.Request) {
	var body serverroute.ComplianceBreachCreateRequest
	if isHTMLForm(r) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		if err := r.ParseForm(); err != nil {
			http.Error(w, Translate(r, "errors.admin.compliance.invalid_breach_request"), http.StatusBadRequest)
			return
		}
		body.Severity = r.FormValue("severity")
		body.Type = r.FormValue("type")
		body.Summary = r.FormValue("summary")
		body.Description = r.FormValue("description")
		body.DetectionMethod = r.FormValue("detection_method")
		body.Containment = r.FormValue("containment")
		body.AffectedData = r.Form["affected_data"]
		countText := strings.TrimSpace(r.FormValue("affected_count"))
		if countText != "" {
			var err error
			body.AffectedCount, err = strconv.Atoi(countText)
			if err != nil {
				RespondError(w, r, 422, "INVALID_INPUT", "affected_count must be a nonnegative integer")
				return
			}
		}
		body.OccurredAt = parseBreachFormTime(r.FormValue("occurred_at"))
		body.DiscoveredAt = parseBreachFormTime(r.FormValue("discovered_at"))
	} else if err := decodeComplianceJSON(w, r, &body, 1<<16); err != nil {
		RespondError(w, r, 400, "INVALID_INPUT", "Invalid breach request")
		return
	}
	if err := validateNewBreach(body.Severity, body.Type, body.Summary, body.Description, body.AffectedData, body.AffectedCount, body.DetectionMethod, body.OccurredAt, body.DiscoveredAt); err != nil {
		RespondValidationError(w, r, http.StatusUnprocessableEntity, ErrInvalidInput, err)
		return
	}
	cfg := config.GetGlobalConfig()
	standards := []string{}
	for _, s := range listComplianceStandards(cfg) {
		if s.Enabled {
			standards = append(standards, s.ID)
		}
	}
	b := &model.Breach{Status: model.BreachDetected, Severity: strings.ToLower(body.Severity), Type: strings.TrimSpace(body.Type), Summary: strings.TrimSpace(body.Summary), Description: strings.TrimSpace(body.Description), OccurredAt: body.OccurredAt, DiscoveredAt: body.DiscoveredAt, DetectedBy: AdminUsername(r), DetectionMethod: body.DetectionMethod, AffectedData: normalizeCategories(body.AffectedData), AffectedCount: body.AffectedCount, Containment: strings.TrimSpace(body.Containment), Compliance: standards}
	b.NotifyDeadline = breachDeadline(b.DiscoveredAt, b.Severity, standards)
	m := &model.BreachModel{Store: database.GetServerStore()}
	if err := m.Create(b); err != nil {
		RespondError(w, r, 500, "DATABASE_ERROR", "Could not create breach")
		return
	}
	logComplianceEvent(r, "compliance.breach_reported", map[string]interface{}{"breach_id": b.ID, "status": "detected", "actor": b.DetectedBy, "method": b.DetectionMethod})
	if err := service.NotifyBreachAdmins(r.Context(), database.GetUsersStore(), database.GetServerStore(), b, service.AutomatedBreachInput{Trigger: b.DetectionMethod, Severity: b.Severity, Type: b.Type, Summary: b.Summary, Description: b.Description, SourceIP: util.TrustedGetClientIP(r), AffectedData: b.AffectedData, AffectedCount: b.AffectedCount, AffectedScope: "reported incident", AutoActions: "Incident recorded; no automatic containment performed."}); err != nil {
		util.LogError("compliance admin alert queue failed: %v", err)
	}
	if isHTMLForm(r) {
		http.Redirect(w, r, adminPagePath(r, "/compliance/breaches/"+b.ID), http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, http.StatusCreated, APIResponse{OK: true, Data: serverroute.ComplianceBreachCreatedResponse{ID: b.ID, Status: b.Status}})
}

func PatchComplianceBreach(w http.ResponseWriter, r *http.Request) {
	var body serverroute.ComplianceBreachPatch
	if isHTMLForm(r) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, Translate(r, "errors.admin.compliance.invalid_breach_update"), http.StatusBadRequest)
			return
		}
		if v := strings.TrimSpace(r.FormValue("status")); v != "" {
			status := model.BreachStatus(v)
			body.Status = &status
		}
		if r.Form.Has("containment") {
			v := r.FormValue("containment")
			body.Containment = &v
		}
		if r.Form.Has("root_cause") {
			v := r.FormValue("root_cause")
			body.RootCause = &v
		}
		if r.Form.Has("remediation") {
			v := r.FormValue("remediation")
			body.Remediation = &v
		}
	} else if err := decodeComplianceJSON(w, r, &body, 16384); err != nil {
		RespondError(w, r, 400, "INVALID_INPUT", "Invalid breach update")
		return
	}
	for _, v := range []*string{body.Containment, body.RootCause, body.Remediation} {
		if v != nil && len(*v) > 4000 {
			RespondError(w, r, 422, "INVALID_INPUT", "Breach notes must be at most 4000 characters")
			return
		}
	}
	b, err := (&model.BreachModel{Store: database.GetServerStore()}).Update(chiURLParam(r, "breach_id"), body.Status, body.Containment, body.RootCause, body.Remediation, AdminUsername(r))
	if errors.Is(err, model.ErrBreachNotFound) {
		RespondError(w, r, 404, "NOT_FOUND", "Breach not found")
		return
	}
	if err != nil {
		RespondError(w, r, 422, "INVALID_TRANSITION", "Breach update was rejected")
		return
	}
	if isHTMLForm(r) {
		http.Redirect(w, r, adminPagePath(r, "/compliance/breaches/"+b.ID), http.StatusSeeOther)
		return
	}
	RespondSuccess(w, r, "", serverroute.ComplianceBreachUpdateResponse{ID: b.ID, Status: b.Status})
}

func ApplyComplianceBreachAction(w http.ResponseWriter, r *http.Request) {
	var body serverroute.ComplianceBreachActionRequest
	if r.Method == http.MethodPost && strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		if err := decodeComplianceJSON(w, r, &body, 16384); err != nil {
			RespondError(w, r, 400, "INVALID_INPUT", "Invalid action body")
			return
		}
	} else {
		_ = r.ParseForm()
		body.RootCause = r.FormValue("root_cause")
		body.Remediation = r.FormValue("remediation")
		body.Notes = r.FormValue("notes")
	}
	if len(body.RootCause) > 4000 || len(body.Remediation) > 4000 || len(body.Notes) > 4000 {
		RespondError(w, r, 422, "INVALID_INPUT", "Breach notes must be at most 4000 characters")
		return
	}
	action := chiURLParam(r, "action")
	if action == "" {
		segments := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(segments) > 0 {
			action = segments[len(segments)-1]
		}
	}
	target := map[string]model.BreachStatus{"investigate": model.BreachInvestigating, "contain": model.BreachContained, "notify": model.BreachNotifying, "resolve": model.BreachResolved}[action]
	if target == "" {
		RespondError(w, r, 404, "NOT_FOUND", "Unknown breach action")
		return
	}
	status := &target
	note := strings.TrimSpace(body.Notes)
	if action == "resolve" {
		note = strings.TrimSpace(body.Remediation)
	}
	var rootCause, remediation *string
	if action == "resolve" {
		rootCause = &body.RootCause
		remediation = &body.Remediation
	}
	modelBreach := &model.BreachModel{Store: database.GetServerStore()}
	b, err := modelBreach.Update(chiURLParam(r, "breach_id"), status, nil, rootCause, remediation, AdminUsername(r))
	if errors.Is(err, model.ErrBreachNotFound) {
		RespondError(w, r, 404, "NOT_FOUND", "Breach not found")
		return
	}
	if err != nil {
		RespondError(w, r, 422, "INVALID_TRANSITION", "Breach action was rejected")
		return
	}
	if action == "notify" {
		if err := queueBreachNotificationJob(modelBreach, b.ID); err != nil {
			RespondError(w, r, 500, "DATABASE_ERROR", "Notification job could not be queued")
			return
		}
	}
	if note != "" {
		_ = modelBreach.AddEvent(b.ID, target, action, AdminUsername(r), note)
	}
	logComplianceEvent(r, "compliance.breach_"+action, map[string]interface{}{"breach_id": b.ID, "status": target, "actor": AdminUsername(r), "late": action == "notify" && time.Now().After(b.NotifyDeadline)})
	if isHTMLForm(r) {
		http.Redirect(w, r, adminPagePath(r, "/compliance/breaches/"+b.ID), http.StatusSeeOther)
		return
	}
	RespondSuccess(w, r, "", serverroute.ComplianceBreachResponse{Breach: b})
}

func ComplianceBreachAffected(w http.ResponseWriter, r *http.Request) {
	m := &model.BreachModel{Store: database.GetServerStore()}
	b, err := m.Get(chiURLParam(r, "breach_id"))
	if errors.Is(err, model.ErrBreachNotFound) {
		RespondError(w, r, 404, "NOT_FOUND", "Breach not found")
		return
	}
	if err != nil {
		RespondError(w, r, 500, "DATABASE_ERROR", "Could not load breach")
		return
	}
	counts, err := m.NotificationCounts(b.ID)
	if err != nil {
		RespondError(w, r, 500, "DATABASE_ERROR", "Could not load notifications")
		return
	}
	RespondSuccess(w, r, "", serverroute.ComplianceBreachAffectedResponse{AffectedCount: b.AffectedCount, AffectedData: b.AffectedData, Notifications: counts})
}

func ComplianceBreachTimeline(w http.ResponseWriter, r *http.Request) {
	m := &model.BreachModel{Store: database.GetServerStore()}
	if _, err := m.Get(chiURLParam(r, "breach_id")); errors.Is(err, model.ErrBreachNotFound) {
		RespondError(w, r, 404, "NOT_FOUND", "Breach not found")
		return
	}
	events, err := m.Timeline(chiURLParam(r, "breach_id"))
	if err != nil {
		RespondError(w, r, 500, "DATABASE_ERROR", "Could not load timeline")
		return
	}
	RespondSuccess(w, r, "", serverroute.ComplianceBreachTimelineResponse{Timeline: events})
}

func queueBreachNotificationJob(m *model.BreachModel, breachID string) error {
	if m == nil || m.Store == nil {
		return errors.New("compliance database unavailable")
	}
	return m.Store.Write(context.Background(), func(tx *sql.Tx) error {
		var exists int
		err := tx.QueryRowContext(context.Background(), `SELECT 1 FROM breach_notification_jobs WHERE breach_id=?`, breachID).Scan(&exists)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		_, err = tx.ExecContext(context.Background(), `INSERT INTO breach_notification_jobs (breach_id,status,queued_at) VALUES (?,'queued',?)`, breachID, time.Now().UTC().Format(time.RFC3339Nano))
		return err
	})
}

func logComplianceEvent(r *http.Request, event string, details map[string]interface{}) {
	if details == nil {
		details = map[string]interface{}{}
	}
	payload, err := json.Marshal(details)
	if err != nil {
		return
	}
	now := time.Now().UTC()
	id, err := ulid.New(ulid.Timestamp(now), rand.Reader)
	if err != nil {
		return
	}
	_, err = database.ExecContext(context.Background(), database.GetServerStore(), database.TimeoutWrite, `INSERT INTO audit_log (ulid,timestamp,actor_type,actor_id,action,resource_type,resource_id,ip_address,user_agent,source,status,details) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, id.String(), dbtime.FormatSQLTimestamp(now), "admin", strconv.FormatInt(AdminID(r), 10), event, "compliance", "", util.TrustedGetClientIP(r), r.UserAgent(), "api", "success", string(payload))
	if err != nil {
		util.LogError("compliance audit event write failed: %v", err)
	}
}

func validComplianceStandard(id string) bool {
	for _, s := range complianceStandardNames {
		if s.id == id {
			return true
		}
	}
	return false
}

func complianceAPIPath(r *http.Request, suffix string) string {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return ""
	}
	return "/api/" + cfg.GetAPIVersion() + "/server/" + cfg.GetAdminPath() + suffix
}

func evaluateCompliance(cfg *config.AppConfig) []model.ComplianceStandardStatus {
	if cfg == nil {
		return []model.ComplianceStandardStatus{}
	}
	definitions := map[string][]model.ComplianceControl{
		"gdpr":     {cc("Cookie consent", "server", "server.privacy.consent and consent middleware", "Enable consent before non-essential processing."), cc("Data export", "server", "privacy request export endpoint and worker", "Enable multi-user data export."), cc("Data deletion", "server", "privacy deletion endpoint and worker", "Enable multi-user data deletion."), cc("Consent tracking", "server", "user_consents append-only table and compliance.consent_updated audit event", "Keep consent history and audit writes available."), cc("Data residency", "operator", "Operator-configured hosting regions", "Document approved processing regions outside the product."), cc("Privacy policy", "server", "built-in /server/privacy page, extended by branding.content.privacy", "Publish the current privacy policy and operator extension."), cc("DPO contact", "server", "server.contact.dpo and public /server/dpo fallback", "Configure a DPO or general contact address."), cc("Breach notification", "server", "breach lifecycle, admin alert, queued user notifications and audit log", "Enable the breach notification worker and verified email delivery.")},
		"hipaa":    {cc("PHI encryption", "server", "server.security.encryption_key and AES-256-GCM field encryption", "Configure the AES-256-GCM encryption key."), cc("Audit trail", "server", "tamper-evident audit log and server.logs.audit retention", "Enable audit logging and keep records for at least six years."), cc("Access controls", "server", "admin/user role authorization middleware", "Maintain minimum-necessary role assignments."), cc("Session timeout", "server", "server.session.user.idle_timeout", "Set the maximum idle timeout to 15 minutes."), cc("MFA", "server", "TOTP and WebAuthn enrollment and authentication", "Require MFA for all applicable user accounts."), cc("BAA tracking", "operator", "Operator-maintained BAA records", "Maintain required business associate agreements outside the product."), cc("Breach notification", "server", "breach lifecycle, admin alert, queued user notifications and audit log", "Enable the breach notification worker and verified email delivery.")},
		"soc2":     {cc("Change management", "operator", "Operator approval workflow", "Document and operate a configuration approval workflow."), cc("Access reviews", "operator", "Operator access review process", "Review administrator and user access quarterly."), cc("Vulnerability management", "server", "cve_update scheduler task", "Enable cve_update and review its findings."), cc("Incident response", "operator", "Operator escalation procedures", "Document incident roles and escalation paths."), cc("Vendor management", "operator", "Operator vendor risk records", "Maintain third-party risk records."), cc("Availability monitoring", "server", "/server/healthz and /server/metrics", "Enable health and metrics endpoints and monitor service-level objectives.")},
		"pci_dss":  {cc("Cardholder data", "server", "application data inventory (the product handles no card data)", "Continue to avoid storing or logging cardholder data."), cc("Network segmentation", "operator", "Operator network boundary", "Isolate any cardholder environment outside this product."), cc("Password policy", "server", "server-admin and user password validation", "Enforce the required length, complexity and rotation policy."), cc("Session timeout", "server", "server.session.user.idle_timeout", "Set the maximum idle timeout to 15 minutes."), cc("Audit logging", "server", "tamper-evident audit log and server.logs.audit", "Enable audit logging and retain records for at least one year."), cc("Vulnerability scanning", "operator", "Operator quarterly scans", "Run and document quarterly vulnerability scans."), cc("Penetration testing", "operator", "Operator annual testing", "Run and document annual penetration testing.")},
		"ccpa":     {cc("Data disclosure", "server", "privacy export request and subject inventory", "Keep the user data export inventory current."), cc("Opt-out of sale", "server", "server.privacy.data.sold and shared ccpa_opt_out cookie", "Expose and honor the opt-out if data.sold is enabled."), cc("Right to delete", "server", "privacy deletion request endpoint and worker", "Enable account deletion and its cooling-off flow."), cc("Non-discrimination", "operator", "Operator service policy", "Do not deny service because a person exercises privacy rights."), cc("Privacy notice", "server", "server.privacy.data.sold and localized privacy page", "Publish the accurate sold/shared data disclosure."), cc("Verification", "server", "session-bound reauthentication proof for data requests", "Require fresh identity verification for privacy requests."), cc("Response time", "operator", "Operator request handling process", "Meet the applicable response deadline outside the product.")},
		"iso27001": {cc("Risk assessment", "operator", "Operator risk register", "Maintain a documented risk register."), cc("Asset inventory", "operator", "Operator asset inventory", "Track data assets outside the product."), cc("Access control", "server", "admin/user role authorization middleware", "Apply least-privilege roles."), cc("Cryptography", "server", "AES-256-GCM encryption, TLS configuration and SHA-256 token hashes", "Configure encryption and TLS and protect token digests."), cc("Physical security", "not_applicable", "N/A for this cloud-native product", "No product remediation applies."), cc("Operations security", "operator", "Operator change management and capacity planning", "Document operational change and capacity processes."), cc("Incident management", "operator", "Operator incident response procedures", "Document and exercise incident response procedures."), cc("Business continuity", "server", "backup and restore commands plus backup scheduler", "Enable and test backups with required encryption."), cc("Audit logging", "server", "tamper-evident audit log and server.logs.audit retention", "Enable audit logging and retain records for at least three years.")},
		"fedramp":  {cc("Authorization level", "operator", "Operator impact-level decision", "Determine the applicable authorization level outside the product."), cc("Continuous monitoring", "operator", "Operator security scanning", "Operate continuous security monitoring."), cc("FIPS 140-2", "operator", "Operator cryptographic module validation", "Use and document validated cryptographic modules where required."), cc("Data residency", "operator", "Operator US data center configuration", "Keep regulated data in approved US regions."), cc("Personnel security", "operator", "Operator personnel records", "Track required personnel screening."), cc("Incident response", "operator", "Operator US-CERT procedures", "Maintain required government incident response procedures."), cc("Vulnerability scanning", "operator", "Operator monthly scans", "Run and document monthly scans."), cc("Penetration testing", "operator", "Operator annual testing", "Run and document annual penetration testing."), cc("POA&M tracking", "operator", "Operator POA&M records", "Maintain the plan of action and milestones outside the product.")},
		"lgpd":     {cc("Legal basis", "operator", "Operator legal-basis records", "Document the legal basis for each processing purpose."), cc("Data subject rights", "server", "privacy export/deletion endpoints and owner-controlled resource updates", "Keep access, portability, deletion and correction workflows available."), cc("DPO requirement", "server", "server.contact.dpo and /server/dpo", "Configure the DPO contact when applicable."), cc("International transfer", "operator", "Operator transfer safeguards", "Document the required transfer safeguards."), cc("Breach notification", "server", "breach lifecycle, admin alert, queued user notifications and audit log", "Keep incident records, notifications and audit events available."), cc("Privacy notice", "server", "localized /server/privacy page", "Publish the current privacy notice."), cc("Consent", "server", "granular consent banner and user consent history", "Enable granular consent and append consent changes."), cc("Children's data", "operator", "Operator parental consent process", "Operate parental consent procedures where applicable.")},
		"pipeda":   {cc("Consent", "server", "consent banner defaults and category settings", "Require opt-in for non-essential processing."), cc("Purpose limitation", "operator", "Operator purpose records", "Use personal data only for stated purposes."), cc("Access rights", "server", "privacy export endpoint and worker", "Keep personal data export operational."), cc("Accuracy", "server", "owner-controlled account and resource update routes", "Allow owners to correct their own records."), cc("Retention limits", "server", "privacy retention policy, token_cleanup and security_cleanup tasks", "Set and enforce documented retention periods."), cc("Safeguards", "server", "AES-GCM encryption, TLS, hashed tokens and audit log", "Keep technical safeguards configured and healthy."), cc("Openness", "server", "public localized /server/privacy page", "Publish the current privacy policy."), cc("Accountability", "operator", "Operator privacy officer assignment", "Designate and document an accountable privacy officer."), cc("Breach notification", "server", "breach lifecycle, admin alert, queued user notifications and audit log", "Keep incident records and notification delivery available.")},
		"appi":     {cc("Purpose specification", "operator", "Operator purpose notice", "State collection purposes before collecting personal data."), cc("Use limitation", "operator", "Operator processing controls", "Limit use to the notified purposes."), cc("Proper acquisition", "operator", "Operator collection procedures", "Use fair and non-deceptive collection practices."), cc("Accuracy", "operator", "Operator accuracy process", "Maintain accurate and current personal data."), cc("Security control", "server", "AES-GCM encryption, TLS, hashed tokens and audit log", "Keep safeguards configured and healthy."), cc("Third-party oversight", "operator", "Operator processor oversight", "Supervise third-party data handling."), cc("Disclosure restrictions", "server", "consent-gated analytics and third-party sharing configuration", "Require visitor consent before non-essential sharing."), cc("Cross-border transfer", "operator", "Operator transfer consent and protections", "Document required transfer safeguards."), cc("Breach notification", "server", "breach lifecycle, admin alert, queued user notifications and audit log", "Keep incident records and notification delivery available.")},
		"pdpa":     {cc("Consent", "server", "consent banner and user consent history", "Require opt-in for non-essential processing."), cc("Purpose limitation", "operator", "Operator purpose records", "Use personal data only for notified purposes."), cc("Notification", "server", "consent banner and public privacy notice", "State purposes in the consent banner and privacy notice."), cc("Access and correction", "server", "data export and owner-controlled updates", "Keep access and correction features available."), cc("Accuracy", "operator", "Operator accuracy process", "Take reasonable steps to keep data accurate."), cc("Protection", "server", "AES-GCM encryption, TLS, hashed tokens and audit log", "Keep security safeguards configured and healthy."), cc("Retention limitation", "server", "cleanup tasks and owner deletion", "Apply configured retention and deletion."), cc("Transfer limitation", "operator", "Operator transfer protections", "Document adequate overseas transfer safeguards."), cc("DPO requirement", "operator", "Operator DPO appointment", "Appoint a DPO where required."), cc("Breach notification", "server", "breach lifecycle, admin alert, queued user notifications and audit log", "Keep incident records and affected-user notification delivery available.")},
	}
	matrix := map[string][]model.ComplianceControl{
		"gdpr":     {cc("Data encryption at rest", "server", "server.security.encryption_key and AES-256-GCM storage", "Configure and verify encryption at rest."), cc("Data encryption in transit", "server", "server.ssl and trusted proxy TLS configuration", "Serve requests over TLS and verify trusted proxy transport."), cc("Audit log retention (min)", "server", "server.logs.audit.keep", "Retain audit records for at least one year."), cc("Right to erasure", "server", "privacy deletion request and anonymization workflow", "Keep verified deletion requests and anonymization operational."), cc("Data portability", "server", "privacy export request and export worker", "Keep personal data exports operational."), cc("Access logging", "server", "tamper-evident audit_log table", "Keep access/security audit events available."), cc("Password policy", "server", "account password validation and configuration", "Enforce standard-specific password length and complexity.")},
		"ccpa":     {cc("Audit log retention (min)", "server", "server.logs.audit.keep", "Retain audit records for at least one year."), cc("Right to erasure", "server", "privacy deletion request and anonymization workflow", "Keep verified deletion requests and anonymization operational."), cc("Data portability", "server", "privacy export request and export worker", "Keep personal data exports operational."), cc("Consent tracking", "server", "user_consents table and compliance.consent_updated audit event", "Keep consent history and audit writes available.")},
		"hipaa":    {cc("Data encryption in transit", "server", "server.ssl and trusted proxy TLS configuration", "Serve requests over TLS and verify trusted proxy transport."), cc("Consent tracking", "server", "user_consents table and compliance.consent_updated audit event", "Keep consent history and audit writes available."), cc("Password policy", "server", "account password validation and configuration", "Enforce a strong password policy."), cc("Access logging", "server", "tamper-evident audit_log table", "Keep access/security audit events available.")},
		"soc2":     {cc("Data encryption at rest", "server", "server.security.encryption_key and AES-256-GCM storage", "Configure and verify encryption at rest."), cc("Data encryption in transit", "server", "server.ssl and trusted proxy TLS configuration", "Serve requests over TLS and verify trusted proxy transport."), cc("Audit log retention (min)", "server", "server.logs.audit.keep", "Retain audit records for at least one year."), cc("Access logging", "server", "tamper-evident audit_log table", "Keep access/security audit events available."), cc("Breach notification", "server", "breach lifecycle, admin alerts, user notification queue", "Keep breach response and notification delivery operational."), cc("MFA requirement", "server", "admin and user authentication policy", "Require MFA where this standard applies."), cc("Password policy", "server", "account password validation and configuration", "Enforce a strong password policy."), cc("Session timeout", "server", "server.session.user.idle_timeout", "Set the maximum idle timeout to 15 minutes."), cc("Vulnerability scanning", "server", "cve_update scheduler task and scanner state", "Enable the scanner task and review current findings.")},
		"pci_dss":  {cc("Data encryption at rest", "server", "server.security.encryption_key and AES-256-GCM storage", "Configure and verify encryption at rest."), cc("Data encryption in transit", "server", "server.ssl and trusted proxy TLS configuration", "Serve requests over TLS and verify trusted proxy transport."), cc("Audit log retention (min)", "server", "server.logs.audit.keep", "Retain audit records for at least one year."), cc("Access logging", "server", "tamper-evident audit_log table", "Keep access/security audit events available."), cc("Breach notification", "server", "breach lifecycle, admin alerts, user notification queue", "Keep breach response and notification delivery operational."), cc("MFA requirement", "server", "admin and user authentication policy", "Require MFA for applicable accounts.")},
		"iso27001": {cc("Data encryption at rest", "server", "server.security.encryption_key and AES-256-GCM storage", "Configure and verify encryption at rest."), cc("Data encryption in transit", "server", "server.ssl and trusted proxy TLS configuration", "Serve requests over TLS and verify trusted proxy transport."), cc("Audit log retention (min)", "server", "server.logs.audit.keep", "Retain audit records for at least three years."), cc("Access logging", "server", "tamper-evident audit_log table", "Keep access/security audit events available."), cc("Breach notification", "server", "breach lifecycle, admin alerts, user notification queue", "Keep breach response and notification delivery operational."), cc("Password policy", "server", "account password validation and configuration", "Enforce a strong password policy."), cc("Vulnerability scanning", "server", "cve_update scheduler task and scanner state", "Enable the scanner task and review current findings.")},
	}
	for standard, defaults := range matrix {
		for _, definition := range defaults {
			id := standard + "/" + normalizeControlID(definition.Requirement)
			found := false
			for _, existing := range definitions[standard] {
				if standard+"/"+normalizeControlID(existing.Requirement) == id {
					found = true
					break
				}
			}
			if !found {
				definitions[standard] = append(definitions[standard], definition)
			}
		}
	}
	out := make([]model.ComplianceStandardStatus, 0, len(complianceStandardNames))
	for _, standard := range complianceStandardNames {
		enabled := complianceEnabled(cfg, standard.id)
		item := model.ComplianceStandardStatus{Standard: standard.id, Enabled: enabled, Controls: []model.ComplianceControl{}, Findings: []model.ComplianceFinding{}}
		if enabled {
			pass, partial, fail := 0, 0, 0
			for _, definition := range definitions[standard.id] {
				control := definition
				control.ID = standard.id + "/" + normalizeControlID(control.Requirement)
				control.Status = assessComplianceControl(cfg, control)
				if control.Status == "operator" || control.Status == "not_applicable" {
					item.Controls = append(item.Controls, control)
					continue
				}
				switch control.Status {
				case "pass":
					pass++
				case "partial":
					partial++
				case "fail":
					fail++
				case "not_assessed":
				}
				if control.Status == "partial" || control.Status == "fail" {
					severity := "medium"
					if control.Status == "fail" {
						severity = "high"
					}
					item.Findings = append(item.Findings, model.ComplianceFinding{ControlID: control.ID, Status: control.Status, Severity: severity, Evidence: control.Evidence, Remediation: control.Remediation})
				}
				item.Controls = append(item.Controls, control)
			}
			den := pass + partial + fail
			if den > 0 {
				score := (200*pass + 100*partial + den) / (2 * den)
				item.Score = &score
			}
			model.SortComplianceFindings(item.Findings)
		} else {
			for _, definition := range definitions[standard.id] {
				control := definition
				control.ID = standard.id + "/" + normalizeControlID(control.Requirement)
				switch control.Kind {
				case "operator":
					control.Status = "operator"
				case "not_applicable":
					control.Status = "not_applicable"
				default:
					control.Status = "disabled"
				}
				item.Controls = append(item.Controls, control)
			}
		}
		out = append(out, item)
	}
	return out
}

func cc(requirement, kind, evidence, remediation string) model.ComplianceControl {
	return model.ComplianceControl{Requirement: requirement, Kind: kind, Evidence: evidence, Remediation: remediation}
}

func normalizeControlID(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var out strings.Builder
	dash := false
	for _, r := range value {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			out.WriteRune(r)
			dash = false
		} else if !dash && out.Len() > 0 {
			out.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(out.String(), "-")
}

func assessComplianceControl(cfg *config.AppConfig, c model.ComplianceControl) string {
	if c.Kind == "operator" {
		return "operator"
	}
	if c.Kind == "not_applicable" {
		return "not_applicable"
	}
	privacy := cfg.Server.Privacy
	switch c.Requirement {
	case "Cookie consent", "Consent":
		if strings.TrimSpace(privacy.Consent.Message) != "" && privacy.Consent.ShowUntilAcknowledged {
			return "pass"
		}
		return "fail"
	case "Data export", "Data disclosure", "Access rights":
		if cfg.Users.Enabled && privacy.Retention.ExportAvailable {
			return "pass"
		}
		return "fail"
	case "Data portability":
		if cfg.Users.Enabled && privacy.Retention.ExportAvailable {
			return "pass"
		}
		return "fail"
	case "Data deletion", "Right to delete", "Right to erasure":
		if cfg.Users.Enabled && privacy.Retention.DeletionAvailable {
			return "pass"
		}
		return "fail"
	case "Consent tracking":
		if tableExists(database.GetUsersStore(), "user_consents") {
			return "pass"
		}
		return "fail"
	case "Privacy policy", "Openness":
		content := config.BuiltinPrivacyContent()
		if strings.TrimSpace(content.DataCollection) != "" && strings.TrimSpace(content.DataSecurity) != "" {
			return "pass"
		}
		return "partial"
	case "DPO contact", "DPO requirement":
		if cfg.Server.Contact.DPO.Email != "" || cfg.Server.Contact.General.Email != "" {
			return "pass"
		}
		return "fail"
	case "Breach notification":
		if cfg.Server.Scheduler.SchedulerTaskSettings("breach_notification_worker").Enabled && database.GetServerStore() != nil && service.SharedSMTPService(database.GetServerStore()).IsEnabled() {
			return "pass"
		}
		return "partial"
	case "PHI encryption", "Cryptography", "Safeguards", "Security control", "Protection", "Data encryption at rest":
		if strings.TrimSpace(cfg.Server.Security.EncryptionKey) == "" {
			return "fail"
		}
		if c.Requirement == "Data encryption at rest" {
			return "pass"
		}
		if !cfg.Server.SSL.Enabled {
			return "partial"
		}
		return "pass"
	case "Data encryption in transit":
		if cfg.Server.SSL.Enabled {
			return "pass"
		}
		return "partial"
	case "Audit trail", "Audit logging", "Audit log retention (min)":
		return auditRetentionStatus(cfg, requiredAuditYears(c.ID))
	case "Access logging":
		if cfg.Server.Logs.Audit.Enabled {
			return "pass"
		}
		return "fail"
	case "Session timeout":
		duration, err := time.ParseDuration(cfg.Server.Session.User.IdleTimeout)
		if err != nil {
			return "fail"
		}
		if duration <= 15*time.Minute {
			return "pass"
		}
		return "fail"
	case "Access control", "Access controls":
		return "partial"
	case "MFA", "MFA requirement":
		return "fail"
	case "Password policy":
		return "fail"
	case "Availability monitoring":
		if cfg.Server.Metrics.Enabled {
			return "pass"
		}
		return "partial"
	case "Vulnerability management", "Vulnerability scanning":
		if cfg.Server.Scheduler.SchedulerTaskSettings("cve_update").Enabled {
			return "partial"
		}
		return "fail"
	case "Opt-out of sale":
		return "pass"
	case "Privacy notice":
		if strings.HasPrefix(c.ID, "ccpa/") && privacy.Data.Sold {
			return "partial"
		}
		if strings.TrimSpace(config.BuiltinPrivacyContent().DataCollection) != "" {
			return "pass"
		}
		return "partial"
	case "Verification":
		if cfg.Users.Enabled && privacy.Retention.ExportAvailable && privacy.Retention.DeletionAvailable {
			return "pass"
		}
		return "fail"
	case "Business continuity":
		if cfg.Server.Scheduler.SchedulerTaskSettings("backup_daily").Enabled && cfg.Server.Maintenance.Backup.Encryption.Enabled {
			return "pass"
		}
		return "fail"
	case "Disclosure restrictions":
		if privacy.Consent.ShowUntilAcknowledged {
			return "partial"
		}
		return "fail"
	case "Retention limits", "Retention limitation":
		if cfg.Server.Scheduler.SchedulerTaskSettings("token_cleanup").Enabled && cfg.Server.Scheduler.SchedulerTaskSettings("security_cleanup").Enabled {
			return "pass"
		}
		return "fail"
	case "Data subject rights":
		if cfg.Users.Enabled && privacy.Retention.ExportAvailable && privacy.Retention.DeletionAvailable {
			return "pass"
		}
		return "fail"
	case "Access and correction", "Accuracy":
		if cfg.Users.Enabled {
			return "pass"
		}
		return "fail"
	case "Cardholder data":
		return "pass"
	case "Notification":
		content := config.BuiltinPrivacyContent()
		if strings.TrimSpace(content.DataCollection) != "" && strings.TrimSpace(privacy.GetDataUsageContent()) != "" {
			return "pass"
		}
		return "fail"
	default:
		return "not_assessed"
	}
}

func tableExists(store *database.Store, table string) bool {
	if store == nil || table != "user_consents" {
		return false
	}
	var exists bool
	var err error
	switch store.Dialect() {
	case "sqlite":
		var name string
		err = store.QueryRowContext(context.Background(), `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
		exists = err == nil && name == table
	case "postgres":
		err = store.QueryRowContext(context.Background(), `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema=current_schema() AND table_name=?)`, table).Scan(&exists)
	case "mysql":
		err = store.QueryRowContext(context.Background(), `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?)`, table).Scan(&exists)
	case "mssql":
		err = store.QueryRowContext(context.Background(), `SELECT CAST(CASE WHEN OBJECT_ID(?) IS NULL THEN 0 ELSE 1 END AS BIT)`, table).Scan(&exists)
	default:
		return false
	}
	return err == nil && exists
}

func requiredAuditYears(id string) int {
	if strings.HasPrefix(id, "hipaa/") {
		return 6
	}
	if strings.HasPrefix(id, "iso27001/") {
		return 3
	}
	return 1
}

func auditRetentionStatus(cfg *config.AppConfig, years int) string {
	a := cfg.Server.Logs.Audit
	if !a.Enabled {
		return "fail"
	}
	keep := strings.ToLower(strings.TrimSpace(a.Keep))
	if keep == "forever" || keep == "unlimited" {
		return "pass"
	}
	days := 0
	if strings.HasSuffix(keep, "d") {
		days, _ = strconv.Atoi(strings.TrimSuffix(keep, "d"))
	}
	if strings.HasSuffix(keep, "y") {
		days, _ = strconv.Atoi(strings.TrimSuffix(keep, "y"))
		days *= 365
	}
	if days >= years*365 {
		return "pass"
	}
	return "fail"
}

func decodeComplianceJSON(w http.ResponseWriter, r *http.Request, dest interface{}, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		return err
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		return errors.New("unexpected trailing JSON")
	}
	return nil
}

func validateNewBreach(severity, kind, summary, description string, categories []string, count int, method string, occurred, discovered time.Time) error {
	if severity != "critical" && severity != "high" && severity != "medium" && severity != "low" {
		return errors.New("severity must be critical, high, medium or low")
	}
	if strings.TrimSpace(kind) == "" || len(kind) > 120 || strings.TrimSpace(summary) == "" || len(summary) > 500 || strings.TrimSpace(description) == "" || len(description) > 10000 {
		return errors.New("type, summary and description are required and must fit their limits")
	}
	if len(categories) == 0 || len(categories) > 32 {
		return errors.New("at least one affected data category is required")
	}
	for _, c := range categories {
		if strings.TrimSpace(c) == "" || len(c) > 64 {
			return errors.New("affected data category is invalid")
		}
	}
	if count < 0 {
		return errors.New("affected_count must not be negative")
	}
	if method != "automated" && method != "manual" && method != "external" {
		return errors.New("detection_method must be automated, manual or external")
	}
	if occurred.IsZero() || discovered.IsZero() || occurred.After(discovered) {
		return errors.New("occurred_at and discovered_at must be valid and ordered")
	}
	return nil
}

func normalizeCategories(values []string) []string {
	set := map[string]bool{}
	out := []string{}
	for _, v := range values {
		v = strings.TrimSpace(v)
		if !set[v] {
			set[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func breachDeadline(discovered time.Time, severity string, standards []string) time.Time {
	d := map[string]time.Duration{"critical": 0, "high": 24 * time.Hour, "medium": 72 * time.Hour, "low": 7 * 24 * time.Hour}[severity]
	if d == 0 {
		return discovered
	}
	for _, s := range standards {
		var limit time.Duration
		switch s {
		case "gdpr":
			limit = 72 * time.Hour
		case "pdpa":
			limit = 72 * time.Hour
		case "hipaa":
			limit = 60 * 24 * time.Hour
		}
		if limit > 0 && (d == 0 || limit < d) {
			d = limit
		}
	}
	return discovered.Add(d)
}

func parseBreachFormTime(value string) time.Time {
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02T15:04", "2006-01-02T15:04:05"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC()
		}
	}
	return time.Time{}
}

func isHTMLForm(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") || strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data")
}

func chiURLParam(r *http.Request, key string) string { return chi.URLParam(r, key) }
