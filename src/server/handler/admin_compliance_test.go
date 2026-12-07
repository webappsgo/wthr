package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/model"
)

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
	var snapshot struct {
		ID        string                           `json:"id"`
		Standards []model.ComplianceStandardStatus `json:"standards"`
		Scores    map[string]*int                  `json:"scores"`
	}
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
		Data struct {
			Events     []map[string]interface{} `json:"events"`
			NextCursor string                   `json:"next_cursor"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Data.Events) != 1 || first.Data.Events[0]["event"] != "compliance.breach_reported" || first.Data.NextCursor == "" {
		t.Fatalf("unexpected first audit page: %+v", first.Data)
	}
	r, w = newTestRequestPlain(http.MethodGet, "/compliance/audit?limit=1&cursor="+first.Data.NextCursor)
	ListComplianceAudit(w, r)
	var second struct {
		Data struct {
			Events []map[string]interface{} `json:"events"`
		} `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &second) != nil || len(second.Data.Events) != 1 || second.Data.Events[0]["event"] != "compliance.report_generated" {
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
	standards := []model.ComplianceStandardStatus{{Standard: "gdpr", Enabled: true, Score: &score, Findings: []model.ComplianceFinding{{ControlID: "gdpr/consent", Status: "partial", Severity: "medium", Evidence: "server.privacy.consent", Remediation: "Enable consent"}}}}
	payload, err := marshalComplianceReportSnapshot("report-1", generated, standards)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var snapshot struct {
		ID          string                           `json:"id"`
		GeneratedAt time.Time                        `json:"generated_at"`
		Standards   []model.ComplianceStandardStatus `json:"standards"`
		Scores      map[string]*int                  `json:"scores"`
		Findings    []model.ComplianceFinding        `json:"findings"`
	}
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
