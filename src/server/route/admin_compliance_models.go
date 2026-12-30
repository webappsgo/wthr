package route

import (
	"time"

	"github.com/webappsgo/wthr/src/server/model"
)

// ComplianceStandard describes one supported compliance standard.
type ComplianceStandard struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

// ComplianceStandardsResponse contains every supported standard and state.
type ComplianceStandardsResponse struct {
	Standards []ComplianceStandard `json:"standards"`
}

// ComplianceStatusResponse is the dashboard status payload.
type ComplianceStatusResponse struct {
	Standards   []ComplianceStandard             `json:"standards"`
	Assessment  []model.ComplianceStandardStatus `json:"assessment"`
	BreachCount int                              `json:"breach_count"`
}

// ComplianceStandardPatch changes one standard's enabled state.
type ComplianceStandardPatch struct {
	Standard string `json:"standard"`
	Enabled  *bool  `json:"enabled"`
}

// ComplianceStandardResponse reports the resulting state of one standard.
type ComplianceStandardResponse struct {
	Standard string `json:"standard"`
	Enabled  bool   `json:"enabled"`
}

// ComplianceReportRequest optionally limits a generated report to one
// enabled standard.
type ComplianceReportRequest struct {
	Standard string `json:"standard,omitempty"`
}

// ComplianceReportQueuedResponse describes an accepted asynchronous report.
type ComplianceReportQueuedResponse struct {
	ReportID  string `json:"report_id"`
	Status    string `json:"status"`
	StatusURL string `json:"status_url"`
}

// ComplianceReportStatusResponse describes a report that is not ready yet.
type ComplianceReportStatusResponse struct {
	ReportID string `json:"report_id"`
	Status   string `json:"status"`
}

// ComplianceReportSnapshot is an immutable completed evaluation.
type ComplianceReportSnapshot struct {
	ID          string                           `json:"id"`
	GeneratedAt time.Time                        `json:"generated_at"`
	Controls    []ComplianceReportControl         `json:"controls"`
	Standards   []model.ComplianceStandardStatus `json:"standards"`
	Scores      map[string]*int                  `json:"scores"`
	Findings    []model.ComplianceFinding        `json:"findings"`
}

// ComplianceReportControl is the compact per-control status in an immutable report.
type ComplianceReportControl struct {
	ControlID string `json:"control_id"`
	Standard  string `json:"standard"`
	Status    string `json:"status"`
}

// ComplianceAuditEvent contains privacy-safe metadata for one compliance
// audit entry.
type ComplianceAuditEvent struct {
	ID           string `json:"id"`
	Timestamp    string `json:"timestamp"`
	ActorType    string `json:"actor_type"`
	ActorID      string `json:"actor_id,omitempty"`
	Event        string `json:"event"`
	ResourceType string `json:"resource_type"`
	ResourceID   string `json:"resource_id"`
	SourceIP     string `json:"source_ip"`
	UserAgent    string `json:"user_agent"`
	Status       string `json:"status"`
}

// ComplianceAuditResponse is one cursor-paginated audit result.
type ComplianceAuditResponse struct {
	Events     []ComplianceAuditEvent `json:"events"`
	NextCursor string                 `json:"next_cursor"`
}

// ComplianceBreachListResponse contains the breach records.
type ComplianceBreachListResponse struct {
	Breaches []model.Breach `json:"breaches"`
}

// ComplianceBreachResponse contains one breach record.
type ComplianceBreachResponse struct {
	Breach *model.Breach `json:"breach"`
}

// ComplianceBreachUpdateResponse reports the updated opaque ID and status.
type ComplianceBreachUpdateResponse struct {
	ID     string             `json:"id"`
	Status model.BreachStatus `json:"status"`
}

// ComplianceBreachCreateRequest records a new incident.
type ComplianceBreachCreateRequest struct {
	OccurredAt      time.Time `json:"occurred_at"`
	DiscoveredAt    time.Time `json:"discovered_at"`
	Severity        string    `json:"severity"`
	Type            string    `json:"type"`
	Summary         string    `json:"summary"`
	Description     string    `json:"description"`
	AffectedData    []string  `json:"affected_data"`
	AffectedCount   int       `json:"affected_count"`
	DetectionMethod string    `json:"detection_method"`
	Containment     string    `json:"containment"`
}

// ComplianceBreachCreatedResponse reports the new opaque ID and initial
// status.
type ComplianceBreachCreatedResponse struct {
	ID     string             `json:"id"`
	Status model.BreachStatus `json:"status"`
}

// ComplianceBreachPatch updates the optional fields allowed by the API.
type ComplianceBreachPatch struct {
	Status      *model.BreachStatus `json:"status"`
	Containment *string             `json:"containment"`
	RootCause   *string             `json:"root_cause"`
	Remediation *string             `json:"remediation"`
}

// ComplianceBreachActionRequest carries notes for a lifecycle action.
type ComplianceBreachActionRequest struct {
	RootCause   string `json:"root_cause"`
	Remediation string `json:"remediation"`
	Notes       string `json:"notes"`
}

// ComplianceBreachAffectedResponse exposes the estimate and notification
// delivery counts without exposing affected-user identities.
type ComplianceBreachAffectedResponse struct {
	AffectedCount int            `json:"affected_count"`
	AffectedData  []string       `json:"affected_data"`
	Notifications map[string]int `json:"notifications"`
}

// ComplianceBreachTimelineResponse contains the lifecycle event history.
type ComplianceBreachTimelineResponse struct {
	Timeline []model.BreachEvent `json:"timeline"`
}

// ComplianceBreachReportRequest selects an enabled authority and format.
type ComplianceBreachReportRequest struct {
	Authority string `json:"authority"`
	Format    string `json:"format"`
}

// ComplianceBreachAuthorityReport is the JSON attachment representation.
type ComplianceBreachAuthorityReport struct {
	BreachID       string              `json:"breach_id"`
	Standard       string              `json:"standard"`
	GeneratedAt    time.Time           `json:"generated_at"`
	Severity       string              `json:"severity"`
	Type           string              `json:"type"`
	Summary        string              `json:"summary"`
	Description    string              `json:"description"`
	OccurredAt     time.Time           `json:"occurred_at"`
	DiscoveredAt   time.Time           `json:"discovered_at"`
	NotifyDeadline time.Time           `json:"notify_deadline"`
	AffectedCount  int                 `json:"affected_count"`
	AffectedData   []string            `json:"affected_data"`
	Containment    string              `json:"containment"`
	RootCause      string              `json:"root_cause"`
	Remediation    string              `json:"remediation"`
	Notifications  map[string]int      `json:"notifications"`
	Timeline       []model.BreachEvent `json:"timeline"`
}
