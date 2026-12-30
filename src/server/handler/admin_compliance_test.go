package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

func TestComplianceAssessmentTextIsLocalizedWithoutChangingCanonicalValues(t *testing.T) {
	previous := i18n.GetGlobalI18n()
	instance, err := i18n.NewEmbeddedI18n("en")
	if err != nil {
		t.Fatalf("load embedded locales: %v", err)
	}
	i18n.SetGlobalI18n(instance)
	t.Cleanup(func() { i18n.SetGlobalI18n(previous) })

	request, _ := newTestRequestPlain(http.MethodGet, "/server/api/v1/admin/compliance")
	request = request.WithContext(reqctx.SetValue(request.Context(), "lang", "es"))
	assessment := []model.ComplianceStandardStatus{{
		Standard: "gdpr",
		Controls: []model.ComplianceControl{{
			ID: "gdpr/consent-tracking", Requirement: "Consent tracking", Evidence: "user_consents append-only table and compliance.consent_updated audit event", Remediation: "Keep consent history and audit writes available.",
		}},
		Findings: []model.ComplianceFinding{{
			ControlID: "gdpr/consent-tracking", Evidence: "user_consents append-only table and compliance.consent_updated audit event", Remediation: "Keep consent history and audit writes available.",
		}},
	}}
	localized := localizeComplianceAssessment(request, assessment)
	control := localized[0].Controls[0]
	if control.Requirement != "Seguimiento de consentimiento" {
		t.Errorf("localized requirement = %q", control.Requirement)
	}
	if control.Evidence == assessment[0].Controls[0].Evidence || control.Remediation == assessment[0].Controls[0].Remediation {
		t.Error("assessment evidence or remediation remained in English")
	}
	if localized[0].Findings[0].Evidence == assessment[0].Findings[0].Evidence || localized[0].Findings[0].Remediation == assessment[0].Findings[0].Remediation {
		t.Error("finding evidence or remediation remained in English")
	}
	if assessment[0].Controls[0].Requirement != "Consent tracking" {
		t.Error("localization changed the canonical evaluator result")
	}
}

func TestGetComplianceStatusReturnsLocalizedAssessmentAndStandardNames(t *testing.T) {
	previousI18n := i18n.GetGlobalI18n()
	instance, err := i18n.NewEmbeddedI18n("en")
	if err != nil {
		t.Fatalf("load embedded locales: %v", err)
	}
	i18n.SetGlobalI18n(instance)
	t.Cleanup(func() { i18n.SetGlobalI18n(previousI18n) })

	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })

	request, response := newTestRequestPlain(http.MethodGet, "/server/api/v1/admin/compliance")
	request = request.WithContext(reqctx.SetValue(request.Context(), "lang", "es"))
	GetComplianceStatus(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status response=%d body=%s", response.Code, response.Body.String())
	}
	var result struct {
		Data serverroute.ComplianceStatusResponse `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if result.Data.Standards[0].Name != "Reglamento General de Protección de Datos (RGPD)" {
		t.Errorf("localized standard name = %q", result.Data.Standards[0].Name)
	}
	for _, control := range result.Data.Assessment[0].Controls {
		if control.ID == "gdpr/consent-tracking" {
			if control.Requirement != "Seguimiento de consentimiento" {
				t.Errorf("localized control requirement = %q", control.Requirement)
			}
			return
		}
	}
	t.Error("GDPR consent-tracking control was not returned")
}

func TestGetComplianceReportLocalizesStoredSnapshotForRequestLanguage(t *testing.T) {
	previousI18n := i18n.GetGlobalI18n()
	instance, err := i18n.NewEmbeddedI18n("en")
	if err != nil {
		t.Fatalf("load embedded locales: %v", err)
	}
	i18n.SetGlobalI18n(instance)
	t.Cleanup(func() { i18n.SetGlobalI18n(previousI18n) })

	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	standards := []model.ComplianceStandardStatus{{
		Standard: "gdpr", Enabled: true,
		Controls: []model.ComplianceControl{{ID: "gdpr/consent-tracking", Requirement: "Consent tracking", Evidence: "user_consents append-only table and compliance.consent_updated audit event", Remediation: "Keep consent history and audit writes available."}},
		Findings: []model.ComplianceFinding{{ControlID: "gdpr/consent-tracking", Evidence: "user_consents append-only table and compliance.consent_updated audit event", Remediation: "Keep consent history and audit writes available."}},
	}}
	payload, err := marshalComplianceReportSnapshot("report-localized", time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC), standards)
	if err != nil {
		t.Fatalf("marshal report snapshot: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO compliance_reports (id,status,requested_by,created_at,payload) VALUES (?,'ready','admin',?,?)`, "report-localized", "2026-12-04T15:00:00Z", payload); err != nil {
		t.Fatalf("store report snapshot: %v", err)
	}
	request, response := newTestRequestPlain(http.MethodGet, "/server/api/v1/admin/compliance/report/report-localized")
	request = request.WithContext(reqctx.SetValue(request.Context(), "lang", "es"))
	routeContext := chi.NewRouteContext()
	routeContext.URLParams.Add("report_id", "report-localized")
	request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, routeContext))
	request = request.WithContext(reqctx.SetValue(request.Context(), "lang", "es"))
	GetComplianceReport(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("report response=%d body=%s", response.Code, response.Body.String())
	}
	var snapshot serverroute.ComplianceReportSnapshot
	if err := json.Unmarshal(response.Body.Bytes(), &snapshot); err != nil {
		t.Fatalf("decode report snapshot: %v", err)
	}
	if got := snapshot.Standards[0].Controls[0].Requirement; got != "Seguimiento de consentimiento" {
		t.Errorf("report control requirement = %q", got)
	}
	if got := snapshot.Findings[0].Remediation; got == "Keep consent history and audit writes available." {
		t.Errorf("report finding remediation remained English: %q", got)
	}
}

func TestShowAdminCompliancePassesLocalizedAssessmentToTemplate(t *testing.T) {
	previousI18n := i18n.GetGlobalI18n()
	instance, err := i18n.NewEmbeddedI18n("en")
	if err != nil {
		t.Fatalf("load embedded locales: %v", err)
	}
	i18n.SetGlobalI18n(instance)
	t.Cleanup(func() { i18n.SetGlobalI18n(previousI18n) })

	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })

	previousRenderer := middleware.RenderHTML
	var templateName string
	var templateData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		templateName, templateData = name, data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	request, response := newTestRequestPlain(http.MethodGet, "/server/administration/compliance")
	request = request.WithContext(reqctx.SetValue(request.Context(), "lang", "es"))
	ShowAdminCompliance(response, request)
	if response.Code != http.StatusOK || templateName != "admin/admin_compliance.tmpl" {
		t.Fatalf("page response=%d template=%q", response.Code, templateName)
	}
	assessment, ok := templateData["assessment"].([]model.ComplianceStandardStatus)
	if !ok || len(assessment) == 0 {
		t.Fatalf("assessment template value = %#v", templateData["assessment"])
	}
	for _, control := range assessment[0].Controls {
		if control.ID == "gdpr/consent-tracking" {
			if control.Requirement != "Seguimiento de consentimiento" {
				t.Errorf("template requirement = %q", control.Requirement)
			}
			return
		}
	}
	t.Error("GDPR consent-tracking control was not passed to the template")
}

func TestComplianceFormRefusalRendersSamePageWithoutMutation(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	previousRenderer := middleware.RenderHTML
	var page string
	var data map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, template string, values map[string]interface{}) {
		page, data = template, values
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	form := url.Values{"standard": {"unknown"}, "enabled": {"true"}}
	r := httptest.NewRequest(http.MethodPost, "/server/administration/compliance/standards", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	SaveComplianceStandardForm(w, r)
	if w.Code != http.StatusUnprocessableEntity || w.Header().Get("Location") != "" || page != "admin/admin_compliance.tmpl" {
		t.Fatalf("refusal response=%d location=%q page=%q", w.Code, w.Header().Get("Location"), page)
	}
	if data["form_error"] != "errors.admin.compliance.invalid_breach_request" || data["form_standard"] != "unknown" {
		t.Fatalf("refusal form data = %#v", data)
	}
	if config.GetGlobalConfig().Server.Compliance.GDPR != cfg.Server.Compliance.GDPR {
		t.Fatal("invalid standard changed compliance settings")
	}
}

func TestProcessComplianceReportsCreatesReadyImmutableSnapshot(t *testing.T) {
	db := newTestServerDB(t)
	store := storeForDB(db)
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Compliance.GDPR = true
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	created := time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC)
	if _, err := store.ExecContext(context.Background(), `INSERT INTO compliance_reports (id,status,requested_by,created_at,payload) VALUES (?,'queued',?,?,?)`, "report-immutable", "admin", created.Format(time.RFC3339Nano), []byte(`{"standard":"gdpr"}`)); err != nil {
		t.Fatal(err)
	}
	if err := ProcessComplianceReports(context.Background(), store); err != nil {
		t.Fatalf("process queued report: %v", err)
	}
	var status string
	var payload []byte
	if err := store.QueryRowContext(context.Background(), `SELECT status,payload FROM compliance_reports WHERE id=?`, "report-immutable").Scan(&status, &payload); err != nil {
		t.Fatal(err)
	}
	if status != "ready" {
		t.Fatalf("report status=%q, want ready", status)
	}
	var snapshot serverroute.ComplianceReportSnapshot
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		t.Fatalf("decode report snapshot: %v", err)
	}
	if snapshot.ID != "report-immutable" || len(snapshot.Standards) != 1 || snapshot.Standards[0].Standard != "gdpr" || snapshot.Scores["gdpr"] == nil {
		t.Fatalf("incomplete immutable report snapshot: %+v", snapshot)
	}
	if err := ProcessComplianceReports(context.Background(), store); err != nil {
		t.Fatalf("process completed report again: %v", err)
	}
	var after []byte
	if err := store.QueryRowContext(context.Background(), `SELECT payload FROM compliance_reports WHERE id=?`, "report-immutable").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if string(after) != string(payload) {
		t.Fatal("completed report snapshot changed during reprocessing")
	}
}

func TestListComplianceAuditFiltersPaginatesAndRejectsInvalidCursor(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	for _, row := range []struct{ id, stamp, action, resource string }{
		{"01ARZ3NDEKTSV4RRFFQ69G5FAV", "2026-12-04T12:00:00Z", "compliance.breach_reported", "compliance"},
		{"01ARZ3NDEKTSV4RRFFQ69G5FAW", "2026-12-04T11:00:00Z", "compliance.report_generated", "compliance"},
		{"01ARZ3NDEKTSV4RRFFQ69G5FAX", "2026-12-04T10:00:00Z", "user.login", "auth"},
	} {
		if _, err := db.Exec(`INSERT INTO audit_log (ulid,timestamp,actor_type,action,resource_type,resource_id,status) VALUES (?,?,'admin',?,?,'', 'success')`, row.id, row.stamp, row.action, row.resource); err != nil {
			t.Fatal(err)
		}
	}
	r, w := newTestRequestPlain(http.MethodGet, "/compliance/audit?limit=1")
	ListComplianceAudit(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("first page status=%d body=%s", w.Code, w.Body.String())
	}
	var first struct {
		Data serverroute.ComplianceAuditResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Data.Events) != 1 || first.Data.Events[0].Event != "compliance.breach_reported" || first.Data.NextCursor == "" {
		t.Fatalf("unexpected first audit page: %+v", first.Data)
	}
	r, w = newTestRequestPlain(http.MethodGet, "/compliance/audit?limit=1&cursor="+first.Data.NextCursor)
	ListComplianceAudit(w, r)
	var second struct {
		Data serverroute.ComplianceAuditResponse `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &second) != nil || len(second.Data.Events) != 1 || second.Data.Events[0].Event != "compliance.report_generated" {
		t.Fatalf("unexpected second audit page status=%d body=%s", w.Code, w.Body.String())
	}
	r, w = newTestRequestPlain(http.MethodGet, "/compliance/audit?cursor=invalid")
	ListComplianceAudit(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid cursor status=%d, want 400", w.Code)
	}
}

func TestMarshalComplianceReportSnapshotContainsImmutableAssessment(t *testing.T) {
	score := 82
	generated := time.Date(2026, 12, 4, 15, 0, 0, 0, time.FixedZone("offset", -5*60*60))
	standards := []model.ComplianceStandardStatus{{Standard: "gdpr", Enabled: true, Score: &score,
		Controls: []model.ComplianceControl{{ID: "gdpr/z-control", Status: "partial"}, {ID: "gdpr/a-control", Status: "pass"}, {ID: "gdpr/operator-control", Status: "operator"}},
		Findings: []model.ComplianceFinding{{ControlID: "gdpr/consent", Status: "partial", Severity: "medium", Evidence: "server.privacy.consent", Remediation: "Enable consent"}}}}
	payload, err := marshalComplianceReportSnapshot("report-1", generated, standards)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var snapshot serverroute.ComplianceReportSnapshot
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if snapshot.ID != "report-1" || !snapshot.GeneratedAt.Equal(generated.UTC()) {
		t.Fatalf("snapshot identity/time mismatch: %+v", snapshot)
	}
	if len(snapshot.Standards) != 1 || snapshot.Scores["gdpr"] == nil || *snapshot.Scores["gdpr"] != 82 {
		t.Fatalf("snapshot omitted standard score: %+v", snapshot)
	}
	if len(snapshot.Findings) != 1 || snapshot.Findings[0].ControlID != "gdpr/consent" {
		t.Fatalf("snapshot omitted findings: %+v", snapshot.Findings)
	}
	if len(snapshot.Controls) != 2 || snapshot.Controls[0].ControlID != "gdpr/a-control" || snapshot.Controls[0].Status != "pass" || snapshot.Controls[1].ControlID != "gdpr/z-control" || snapshot.Controls[1].Status != "partial" {
		t.Fatalf("snapshot controls were omitted, unsorted, or included an unassessed control: %+v", snapshot.Controls)
	}
}

func TestEvaluateComplianceCoversEveryControlWithoutGenericFindings(t *testing.T) {
	cfg := config.DefaultAppConfig()
	for _, standard := range complianceStandardNames {
		if !setComplianceEnabled(cfg, standard.id, true) {
			t.Fatalf("enable %q", standard.id)
		}
	}
	wantCounts := map[string]int{"gdpr": 15, "ccpa": 11, "hipaa": 11, "soc2": 15, "pci_dss": 13, "iso27001": 16, "fedramp": 9, "lgpd": 8, "pipeda": 9, "appi": 9, "pdpa": 10}
	assessment := evaluateCompliance(cfg)
	if len(assessment) != len(wantCounts) {
		t.Fatalf("standards evaluated=%d, want %d", len(assessment), len(wantCounts))
	}
	for _, standard := range assessment {
		if got, want := len(standard.Controls), wantCounts[standard.Standard]; got != want {
			t.Errorf("%s controls=%d, want %d", standard.Standard, got, want)
		}
		for _, control := range standard.Controls {
			switch control.Kind {
			case "operator":
				if control.Status != "operator" {
					t.Errorf("%s operator control status=%q", control.ID, control.Status)
				}
			case "not_applicable":
				if control.Status != "not_applicable" {
					t.Errorf("%s N/A control status=%q", control.ID, control.Status)
				}
			case "server":
				if control.Status != "pass" && control.Status != "partial" && control.Status != "fail" {
					t.Errorf("%s server control has no deterministic assessment: %q", control.ID, control.Status)
				}
			default:
				t.Errorf("%s has unsupported kind %q", control.ID, control.Kind)
			}
		}
	}
}
