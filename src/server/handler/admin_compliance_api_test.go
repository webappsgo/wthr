package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

func setupAdminComplianceAPI(t *testing.T) {
	t.Helper()
	t.Setenv("CONFIG_DIR", t.TempDir())
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Compliance.GDPR = true
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
}

func complianceJSONRequest(t *testing.T, method, target string, body any) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	r, w := newTestContextJSON(t, method, target, body)
	r.Header.Set("Accept", "application/json")
	return r, w
}

func TestComplianceStandardsAndStatusAPI(t *testing.T) {
	setupAdminComplianceAPI(t)
	r, w := adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/compliance/standards")
	GetComplianceStandards(w, r)
	var standards struct {
		Data serverroute.ComplianceStandardsResponse `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &standards) != nil || len(standards.Data.Standards) != len(complianceStandardNames) || standards.Data.Standards[0].ID != "gdpr" {
		t.Fatalf("GetComplianceStandards() = %d %s", w.Code, w.Body.String())
	}

	r, w = complianceJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/compliance/standards", map[string]any{"standard": "ccpa", "enabled": true})
	PatchComplianceStandard(w, r)
	var updatedStandard struct {
		Data serverroute.ComplianceStandardResponse `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &updatedStandard) != nil || updatedStandard.Data.Standard != "ccpa" || !updatedStandard.Data.Enabled || !config.GetGlobalConfig().Server.Compliance.CCPA {
		t.Fatalf("PatchComplianceStandard() = %d %s", w.Code, w.Body.String())
	}

	for _, body := range []string{`{`, `{"standard":"unknown","enabled":true}`, `{"standard":"gdpr","enabled":true,"unexpected":true}`} {
		r, w = complianceJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/compliance/standards", body)
		PatchComplianceStandard(w, r)
		if w.Code != http.StatusUnprocessableEntity {
			t.Errorf("PatchComplianceStandard(%s) status = %d, want 422", body, w.Code)
		}
	}

	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/compliance/status")
	GetComplianceStatus(w, r)
	var status struct {
		Data serverroute.ComplianceStatusResponse `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &status) != nil || len(status.Data.Assessment) != len(complianceStandardNames) || status.Data.BreachCount != 0 {
		t.Fatalf("GetComplianceStatus() = %d %s", w.Code, w.Body.String())
	}
}

func TestComplianceReportRequestAndDownloadStates(t *testing.T) {
	setupAdminComplianceAPI(t)
	for _, body := range []string{`{`, `{"standard":"not-a-standard"}`, `{"standard":"ccpa"}`, `{"unknown":true}`} {
		r, w := complianceJSONRequest(t, http.MethodPost, "/api/v1/server/administration/compliance/report", body)
		GenerateComplianceReport(w, r)
		if w.Code != http.StatusBadRequest && w.Code != http.StatusUnprocessableEntity {
			t.Errorf("GenerateComplianceReport(%s) status = %d", body, w.Code)
		}
	}

	r, w := complianceJSONRequest(t, http.MethodPost, "/api/v1/server/administration/compliance/report", map[string]string{"standard": "gdpr"})
	GenerateComplianceReport(w, r)
	if w.Code != http.StatusAccepted {
		t.Fatalf("GenerateComplianceReport() = %d %s", w.Code, w.Body.String())
	}
	var queued struct {
		Data serverroute.ComplianceReportQueuedResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &queued); err != nil || queued.Data.ReportID == "" || queued.Data.Status != "queued" || queued.Data.StatusURL == "" {
		t.Fatalf("queued report response = %s, err=%v", w.Body.String(), err)
	}

	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/compliance/report/missing")
	GetComplianceReport(w, setURLParam(r, "report_id", "missing"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing compliance report status = %d, want 404", w.Code)
	}
	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/compliance/report/"+queued.Data.ReportID)
	GetComplianceReport(w, setURLParam(r, "report_id", queued.Data.ReportID))
	var reportStatus struct {
		Data serverroute.ComplianceReportStatusResponse `json:"data"`
	}
	if w.Code != http.StatusAccepted || w.Header().Get("Retry-After") != "2" || json.Unmarshal(w.Body.Bytes(), &reportStatus) != nil || reportStatus.Data.ReportID != queued.Data.ReportID || reportStatus.Data.Status != "queued" {
		t.Fatalf("queued compliance report = %d retry=%q body=%s", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}
	if err := ProcessComplianceReports(context.Background(), database.GetServerStore()); err != nil {
		t.Fatalf("ProcessComplianceReports() = %v", err)
	}
	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/compliance/report/"+queued.Data.ReportID)
	GetComplianceReport(w, setURLParam(r, "report_id", queued.Data.ReportID))
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Disposition"), queued.Data.ReportID) {
		t.Fatalf("completed compliance report = %d headers=%v body=%s", w.Code, w.Header(), w.Body.String())
	}
	var snapshot serverroute.ComplianceReportSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil || snapshot.ID != queued.Data.ReportID || len(snapshot.Standards) != 1 || snapshot.Standards[0].Standard != "gdpr" {
		t.Fatalf("completed compliance report snapshot = %+v, err=%v", snapshot, err)
	}
}

func TestComplianceHelpersValidateStandardsAndBreachInput(t *testing.T) {
	setupAdminComplianceAPI(t)
	if !validComplianceStandard("gdpr") || validComplianceStandard("unknown") {
		t.Fatal("validComplianceStandard returned an incorrect result")
	}
	cfg := config.GetGlobalConfig()
	wantPath := "/api/" + cfg.GetAPIVersion() + "/server/" + cfg.GetAdminPath() + "/compliance/report"
	if path := complianceAPIPath(httptest.NewRequest(http.MethodPost, "/api/v2/server/admin/compliance", nil), "/compliance/report"); path != wantPath {
		t.Fatalf("complianceAPIPath() = %q", path)
	}
	if got := normalizeCategories([]string{" account ", "account", "account"}); len(got) != 1 || got[0] != "account" {
		t.Fatalf("normalizeCategories() = %v", got)
	}
	if deadline := breachDeadline(time.Now(), "critical", []string{"gdpr"}); deadline.IsZero() {
		t.Fatal("critical breach has no notification deadline")
	}
	if got := parseBreachFormTime("invalid"); !got.IsZero() {
		t.Fatalf("invalid breach form time = %v", got)
	}
	if got := parseBreachFormTime("2026-12-06T12:00"); got.IsZero() {
		t.Fatal("valid breach form time parsed as zero")
	}
	if err := validateNewBreach("critical", "data_loss", "summary", "description", []string{"account"}, 1, "manual", time.Now().Add(-time.Hour), time.Now()); err != nil {
		t.Fatalf("valid breach input rejected: %v", err)
	}
	for _, test := range []struct {
		severity string
		summary  string
		count    int
	}{
		{severity: "unknown", summary: "summary", count: 1},
		{severity: "low", summary: "", count: 1},
		{severity: "low", summary: "summary", count: -1},
	} {
		if err := validateNewBreach(test.severity, "data_loss", test.summary, "description", nil, test.count, "manual", time.Now().Add(-time.Hour), time.Now()); err == nil {
			t.Errorf("invalid breach input severity=%q summary=%q count=%d was accepted", test.severity, test.summary, test.count)
		}
	}
}

func TestEvaluateComplianceAcrossEnabledStandards(t *testing.T) {
	setupAdminComplianceAPI(t)
	cfg := config.GetGlobalConfig()
	cfg.Server.Compliance = config.ComplianceConfig{
		GDPR: true, CCPA: true, HIPAA: true, SOC2: true, PCIDSS: true,
		ISO27001: true, FedRAMP: true, LGPD: true, PIPEDA: true, APPI: true, PDPA: true,
	}
	cfg.Users.Enabled = true
	cfg.Server.Privacy.Consent.Message = "Consent is required."
	cfg.Server.Privacy.Consent.ShowUntilAcknowledged = true
	cfg.Server.Privacy.Retention.ExportAvailable = true
	cfg.Server.Privacy.Retention.DeletionAvailable = true
	cfg.Server.Privacy.Content.DataCollection = "Account and service data."
	cfg.Server.Privacy.Content.DataSecurity = "Encrypted and access controlled."
	cfg.Server.Privacy.Content.DataUsage = "Service delivery."
	cfg.Server.Contact.DPO.Email = "privacy@example.test"
	cfg.Server.Security.EncryptionKey = strings.Repeat("a", 32)
	cfg.Server.SSL.Enabled = true
	cfg.Server.Metrics.Enabled = true
	cfg.Server.Logs.Audit.Enabled = true
	cfg.Server.Session.User.IdleTimeout = "10m"
	cfg.Server.Maintenance.Backup.Encryption.Enabled = true

	statuses := evaluateCompliance(cfg)
	if len(statuses) != len(complianceStandardNames) {
		t.Fatalf("evaluateCompliance() returned %d standards, want %d", len(statuses), len(complianceStandardNames))
	}
	for _, status := range statuses {
		if !status.Enabled || len(status.Controls) == 0 {
			t.Errorf("standard %q lacks enabled controls: %+v", status.Standard, status)
		}
		scored := false
		for _, control := range status.Controls {
			if control.ID == "" || control.Requirement == "" || control.Status == "" {
				t.Errorf("standard %q has incomplete control: %+v", status.Standard, control)
			}
			scored = scored || control.Status == "pass" || control.Status == "partial" || control.Status == "fail"
		}
		if scored != (status.Score != nil) {
			t.Errorf("standard %q score presence = %t, scored controls = %t", status.Standard, status.Score != nil, scored)
		}
	}
	if got := normalizeControlID("  Data Access & Rights "); got != "data-access-rights" {
		t.Fatalf("normalizeControlID() = %q", got)
	}
}

func TestComplianceBreachAPIWorkflow(t *testing.T) {
	setupAdminComplianceAPI(t)
	now := time.Now().UTC().Truncate(time.Second)
	payload := map[string]any{
		"occurred_at": now.Add(-time.Hour), "discovered_at": now,
		"severity": "high", "type": "data_loss", "summary": "Storage incident",
		"description": "A test incident", "affected_data": []string{" account ", "account"},
		"affected_count": 3, "detection_method": "manual", "containment": "Isolated storage",
	}
	r, w := complianceJSONRequest(t, http.MethodPost, "/api/v1/server/administration/compliance/breaches", payload)
	CreateComplianceBreach(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateComplianceBreach() = %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Data serverroute.ComplianceBreachCreatedResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Data.ID == "" || created.Data.Status != model.BreachDetected {
		t.Fatalf("created breach response = %s, err=%v", w.Body.String(), err)
	}
	id := created.Data.ID

	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/compliance/breaches")
	ListComplianceBreaches(w, r)
	var listed struct {
		Data serverroute.ComplianceBreachListResponse `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &listed) != nil || len(listed.Data.Breaches) != 1 || listed.Data.Breaches[0].ID != id {
		t.Fatalf("ListComplianceBreaches() = %d %s", w.Code, w.Body.String())
	}
	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/compliance/breaches/"+id)
	GetComplianceBreach(w, setURLParam(r, "breach_id", id))
	var detail struct {
		Data serverroute.ComplianceBreachResponse `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &detail) != nil || detail.Data.Breach == nil || len(detail.Data.Breach.AffectedData) != 1 || detail.Data.Breach.AffectedData[0] != "account" {
		t.Fatalf("GetComplianceBreach() = %d %s", w.Code, w.Body.String())
	}
	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/compliance/breaches/missing")
	GetComplianceBreach(w, setURLParam(r, "breach_id", "missing"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing breach status = %d, want 404", w.Code)
	}

	r, w = complianceJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/compliance/breaches/"+id, map[string]any{"containment": "Network isolated"})
	PatchComplianceBreach(w, setURLParam(r, "breach_id", id))
	var update struct {
		Data serverroute.ComplianceBreachUpdateResponse `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &update) != nil || update.Data.ID != id || update.Data.Status != model.BreachDetected {
		t.Fatalf("PatchComplianceBreach() = %d %s", w.Code, w.Body.String())
	}
	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/compliance/breaches/"+id+"/affected")
	ComplianceBreachAffected(w, setURLParam(r, "breach_id", id))
	var affected struct {
		Data serverroute.ComplianceBreachAffectedResponse `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &affected) != nil || affected.Data.AffectedCount != 3 || len(affected.Data.AffectedData) != 1 {
		t.Fatalf("ComplianceBreachAffected() = %d %s", w.Code, w.Body.String())
	}
	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/compliance/breaches/"+id+"/timeline")
	ComplianceBreachTimeline(w, setURLParam(r, "breach_id", id))
	var timeline struct {
		Data serverroute.ComplianceBreachTimelineResponse `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &timeline) != nil || len(timeline.Data.Timeline) < 2 || timeline.Data.Timeline[0].Action == "" {
		t.Fatalf("ComplianceBreachTimeline() = %d %s", w.Code, w.Body.String())
	}

	r, w = complianceJSONRequest(t, http.MethodPost, "/api/v1/server/administration/compliance/breaches/"+id+"/investigate", map[string]any{"notes": "Review started"})
	ApplyComplianceBreachAction(w, setURLParam(r, "breach_id", id))
	var actionResult struct {
		Data serverroute.ComplianceBreachResponse `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &actionResult) != nil || actionResult.Data.Breach == nil || actionResult.Data.Breach.Status != model.BreachInvestigating {
		t.Fatalf("investigate action = %d %s", w.Code, w.Body.String())
	}
	for _, action := range []struct {
		name string
		body map[string]string
		want model.BreachStatus
	}{
		{name: "contain", body: map[string]string{"notes": "Storage isolated"}, want: model.BreachContained},
		{name: "notify", body: map[string]string{"notes": "Affected users queued"}, want: model.BreachNotifying},
		{name: "resolve", body: map[string]string{"root_cause": "Storage failure", "remediation": "Restored and verified"}, want: model.BreachResolved},
	} {
		r, w = complianceJSONRequest(t, http.MethodPost, "/api/v1/server/administration/compliance/breaches/"+id+"/"+action.name, action.body)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("breach_id", id)
		rctx.URLParams.Add("action", action.name)
		ApplyComplianceBreachAction(w, r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx)))
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &actionResult) != nil || actionResult.Data.Breach == nil || actionResult.Data.Breach.Status != action.want {
			t.Fatalf("%s action = %d %s", action.name, w.Code, w.Body.String())
		}
	}
	var notificationJobs int
	if err := database.GetServerStore().QueryRowContext(context.Background(), "SELECT COUNT(*) FROM breach_notification_jobs WHERE breach_id=?", id).Scan(&notificationJobs); err != nil || notificationJobs != 1 {
		t.Fatalf("breach notification jobs = %d, err=%v; want one queued job", notificationJobs, err)
	}
	r, w = complianceJSONRequest(t, http.MethodPost, "/api/v1/server/administration/compliance/breaches/"+id+"/unknown", map[string]any{})
	ApplyComplianceBreachAction(w, setURLParam(r, "breach_id", id))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown breach action status = %d, want 404", w.Code)
	}

	for _, target := range []string{
		"/api/v1/server/administration/compliance/breaches/" + id + "/report?authority=gdpr",
		"/api/v1/server/administration/compliance/breaches/" + id + "/report?authority=gdpr&format=md",
	} {
		r, w = adminContentGetRequest(http.MethodGet, target)
		ReportAdminBreach(w, setURLParam(r, "breach_id", id))
		if w.Code != http.StatusOK {
			t.Errorf("ReportAdminBreach(%s) = %d %s", target, w.Code, w.Body.String())
		}
	}
}

func TestComplianceAdminFormsAndPages(t *testing.T) {
	setupAdminComplianceAPI(t)
	renderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = renderer })

	r := httptest.NewRequest(http.MethodPost, "/server/admin/compliance", strings.NewReader("standard=ccpa&enabled=true"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	SaveComplianceStandardForm(w, r)
	if w.Code != http.StatusSeeOther || !config.GetGlobalConfig().Server.Compliance.CCPA {
		t.Fatalf("SaveComplianceStandardForm() = %d %s, ccpa=%t", w.Code, w.Body.String(), config.GetGlobalConfig().Server.Compliance.CCPA)
	}

	r = httptest.NewRequest(http.MethodPost, "/server/admin/compliance/report", strings.NewReader("standard=gdpr"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	GenerateComplianceReportForm(w, r)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "/compliance/report/") {
		t.Fatalf("GenerateComplianceReportForm() = %d location=%q", w.Code, w.Header().Get("Location"))
	}

	breach := &model.Breach{Status: model.BreachDetected, Severity: "low", Type: "data_loss", Summary: "Reported incident", Description: "A reportable incident", DiscoveredAt: time.Now().UTC(), OccurredAt: time.Now().UTC(), NotifyDeadline: time.Now().UTC().Add(time.Hour)}
	if err := (&model.BreachModel{Store: database.GetServerStore()}).Create(breach); err != nil {
		t.Fatalf("create breach fixture: %v", err)
	}
	for _, test := range []struct {
		name string
		call func(http.ResponseWriter, *http.Request)
	}{
		{name: "dashboard", call: ShowAdminCompliance},
		{name: "breach list", call: ShowAdminComplianceBreaches},
		{name: "breach detail", call: ShowAdminComplianceBreach},
		{name: "investigation", call: ShowAdminComplianceInvestigate},
	} {
		r := httptest.NewRequest(http.MethodGet, "/server/admin/compliance", nil)
		if test.name == "breach detail" || test.name == "investigation" {
			r = setURLParam(r, "breach_id", breach.ID)
		}
		w := httptest.NewRecorder()
		test.call(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("%s page = %d %s", test.name, w.Code, w.Body.String())
		}
	}
}
