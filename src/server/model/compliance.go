package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/webappsgo/wthr/src/database"
)

var ErrBreachNotFound = errors.New("breach not found")

type BreachStatus string

const (
	BreachDetected      BreachStatus = "detected"
	BreachInvestigating BreachStatus = "investigating"
	BreachContained     BreachStatus = "contained"
	BreachNotifying     BreachStatus = "notifying"
	BreachRemediated    BreachStatus = "remediated"
	BreachResolved      BreachStatus = "resolved"
)

type BreachEvent struct {
	ID        string       `json:"id"`
	Status    BreachStatus `json:"status"`
	Action    string       `json:"action"`
	Actor     string       `json:"actor"`
	Notes     string       `json:"notes,omitempty"`
	CreatedAt time.Time    `json:"created_at"`
}

type Breach struct {
	ID              string        `json:"id"`
	Status          BreachStatus  `json:"status"`
	Severity        string        `json:"severity"`
	Type            string        `json:"type"`
	Summary         string        `json:"summary"`
	Description     string        `json:"description"`
	OccurredAt      time.Time     `json:"occurred_at"`
	DiscoveredAt    time.Time     `json:"discovered_at"`
	DetectedBy      string        `json:"detected_by"`
	DetectionMethod string        `json:"detection_method"`
	AffectedData    []string      `json:"affected_data"`
	AffectedCount   int           `json:"affected_count"`
	ContainedAt     *time.Time    `json:"contained_at,omitempty"`
	NotifiedAt      *time.Time    `json:"notified_at,omitempty"`
	ResolvedAt      *time.Time    `json:"resolved_at,omitempty"`
	RootCause       string        `json:"root_cause"`
	Remediation     string        `json:"remediation"`
	Containment     string        `json:"containment"`
	Timeline        []BreachEvent `json:"timeline"`
	Compliance      []string      `json:"compliance"`
	NotifyDeadline  time.Time     `json:"notify_deadline"`
}

type BreachModel struct{ Store *database.Store }

func (m *BreachModel) Create(b *Breach) error {
	if m == nil || m.Store == nil || b == nil {
		return errors.New("compliance database unavailable")
	}
	if b.ID == "" {
		b.ID = uuid.NewString()
	}
	if b.Status == "" {
		b.Status = BreachDetected
	}
	if b.Timeline == nil {
		b.Timeline = []BreachEvent{}
	}
	if b.AffectedData == nil {
		b.AffectedData = []string{}
	}
	if b.Compliance == nil {
		b.Compliance = []string{}
	}
	data, err := json.Marshal(b.AffectedData)
	if err != nil {
		return err
	}
	standards, err := json.Marshal(b.Compliance)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if b.DiscoveredAt.IsZero() {
		b.DiscoveredAt = now
	}
	if b.OccurredAt.IsZero() {
		b.OccurredAt = b.DiscoveredAt
	}
	if b.NotifyDeadline.IsZero() {
		b.NotifyDeadline = b.DiscoveredAt.Add(7 * 24 * time.Hour)
	}
	err = database.WithTransaction(context.Background(), m.Store, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO compliance_breaches
		(id,status,severity,type,summary,description,occurred_at,discovered_at,detected_by,detection_method,affected_data,affected_count,root_cause,remediation,containment,compliance,notify_deadline,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, b.ID, b.Status, b.Severity, b.Type, b.Summary, b.Description,
			b.OccurredAt.UTC().Format(time.RFC3339Nano), b.DiscoveredAt.UTC().Format(time.RFC3339Nano), b.DetectedBy, b.DetectionMethod,
			string(data), b.AffectedCount, b.RootCause, b.Remediation, b.Containment, string(standards), b.NotifyDeadline.UTC().Format(time.RFC3339Nano),
			now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
			return err
		}
		return addBreachEventTx(context.Background(), tx, b.ID, b.Status, "created", b.DetectedBy, "", now)
	})
	if err != nil {
		return err
	}
	return nil
}

func (m *BreachModel) Get(id string) (*Breach, error) {
	if m == nil || m.Store == nil {
		return nil, errors.New("compliance database unavailable")
	}
	var b Breach
	var occurred, discovered, affected, standards, deadline string
	var contained, notified, resolved sql.NullString
	err := m.Store.QueryRowContext(context.Background(), `SELECT id,status,severity,type,summary,description,occurred_at,discovered_at,detected_by,detection_method,affected_data,affected_count,contained_at,notified_at,resolved_at,root_cause,remediation,containment,compliance,notify_deadline FROM compliance_breaches WHERE id=?`, id).Scan(
		&b.ID, &b.Status, &b.Severity, &b.Type, &b.Summary, &b.Description, &occurred, &discovered, &b.DetectedBy, &b.DetectionMethod, &affected, &b.AffectedCount, &contained, &notified, &resolved, &b.RootCause, &b.Remediation, &b.Containment, &standards, &deadline)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrBreachNotFound
	}
	if err != nil {
		return nil, err
	}
	if b.OccurredAt, err = parseComplianceTime(occurred); err != nil {
		return nil, err
	}
	if b.DiscoveredAt, err = parseComplianceTime(discovered); err != nil {
		return nil, err
	}
	if b.NotifyDeadline, err = parseComplianceTime(deadline); err != nil {
		return nil, err
	}
	if b.ContainedAt, err = parseComplianceOptionalTime(contained.String); err != nil {
		return nil, err
	}
	if b.NotifiedAt, err = parseComplianceOptionalTime(notified.String); err != nil {
		return nil, err
	}
	if b.ResolvedAt, err = parseComplianceOptionalTime(resolved.String); err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(affected), &b.AffectedData); err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(standards), &b.Compliance); err != nil {
		return nil, err
	}
	b.Timeline, err = m.Timeline(id)
	return &b, err
}

func (m *BreachModel) List() ([]Breach, error) {
	if m == nil || m.Store == nil {
		return nil, errors.New("compliance database unavailable")
	}
	rows, err := m.Store.QueryContext(context.Background(), `SELECT id FROM compliance_breaches ORDER BY discovered_at DESC,id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Breach
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		item, err := m.Get(id)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func (m *BreachModel) Update(id string, status *BreachStatus, containment, rootCause, remediation *string, actor string) (*Breach, error) {
	b, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	previousStatus := b.Status
	if previousStatus == BreachResolved && (containment != nil || rootCause != nil || remediation != nil) {
		return nil, errors.New("resolved breach is immutable")
	}
	if status != nil {
		if !validBreachTransition(b.Status, *status) {
			return nil, fmt.Errorf("invalid breach status transition: %s to %s", b.Status, *status)
		}
		b.Status = *status
	}
	if containment != nil {
		b.Containment = *containment
	}
	if rootCause != nil {
		b.RootCause = *rootCause
	}
	if remediation != nil {
		b.Remediation = *remediation
	}
	now := time.Now().UTC()
	var contained, notified, resolved any
	if b.ContainedAt != nil {
		contained = b.ContainedAt.UTC().Format(time.RFC3339Nano)
	}
	if b.NotifiedAt != nil {
		notified = b.NotifiedAt.UTC().Format(time.RFC3339Nano)
	}
	if b.ResolvedAt != nil {
		resolved = b.ResolvedAt.UTC().Format(time.RFC3339Nano)
	}
	switch b.Status {
	case BreachContained:
		if b.ContainedAt == nil {
			b.ContainedAt = &now
			contained = now.Format(time.RFC3339Nano)
		}
	case BreachNotifying:
		if b.NotifiedAt == nil {
			b.NotifiedAt = &now
			notified = now.Format(time.RFC3339Nano)
		}
	case BreachResolved:
		if b.ResolvedAt == nil {
			b.ResolvedAt = &now
			resolved = now.Format(time.RFC3339Nano)
		}
	}
	err = database.WithTransaction(context.Background(), m.Store, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(context.Background(), `UPDATE compliance_breaches SET status=?,contained_at=?,notified_at=?,resolved_at=?,containment=?,root_cause=?,remediation=?,updated_at=? WHERE id=? AND status=?`, b.Status, contained, notified, resolved, b.Containment, b.RootCause, b.Remediation, now.Format(time.RFC3339Nano), id, previousStatus)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if changed != 1 {
			return errors.New("breach changed concurrently")
		}
		if status != nil && previousStatus != b.Status {
			return addBreachEventTx(context.Background(), tx, id, b.Status, "status_changed", actor, fmt.Sprintf("%s -> %s", previousStatus, b.Status), now)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return m.Get(id)
}

func (m *BreachModel) AddEvent(breachID string, status BreachStatus, action, actor, notes string) error {
	return database.WithTransaction(context.Background(), m.Store, func(tx *sql.Tx) error {
		return addBreachEventTx(context.Background(), tx, breachID, status, action, actor, notes, time.Now().UTC())
	})
}

func addBreachEventTx(ctx context.Context, tx *sql.Tx, breachID string, status BreachStatus, action, actor, notes string, at time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO compliance_breach_events (id,breach_id,status,action,actor,notes,created_at) VALUES (?,?,?,?,?,?,?)`, uuid.NewString(), breachID, status, action, actor, notes, at.UTC().Format(time.RFC3339Nano))
	return err
}

func (m *BreachModel) Timeline(id string) ([]BreachEvent, error) {
	rows, err := m.Store.QueryContext(context.Background(), `SELECT id,status,action,actor,notes,created_at FROM compliance_breach_events WHERE breach_id=? ORDER BY created_at,id`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []BreachEvent{}
	for rows.Next() {
		var item BreachEvent
		var created string
		if err := rows.Scan(&item.ID, &item.Status, &item.Action, &item.Actor, &item.Notes, &created); err != nil {
			return nil, err
		}
		item.CreatedAt, err = parseComplianceTime(created)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (m *BreachModel) NotificationCounts(id string) (map[string]int, error) {
	counts := map[string]int{"queued": 0, "sent": 0, "failed": 0}
	rows, err := m.Store.QueryContext(context.Background(), `SELECT status,COUNT(*) FROM breach_notifications WHERE breach_id=? GROUP BY status`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, err
		}
		if _, ok := counts[status]; ok {
			counts[status] = count
		}
	}
	return counts, rows.Err()
}

func validBreachTransition(from, to BreachStatus) bool {
	order := []BreachStatus{BreachDetected, BreachInvestigating, BreachContained, BreachNotifying, BreachRemediated, BreachResolved}
	positions := map[BreachStatus]int{}
	for i, status := range order {
		positions[status] = i
	}
	f, fok := positions[from]
	t, tok := positions[to]
	return fok && tok && t >= f
}

func parseComplianceTime(value string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid compliance timestamp")
}

func parseComplianceOptionalTime(value string) (*time.Time, error) {
	if value == "" {
		return nil, nil
	}
	t, err := parseComplianceTime(value)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func SortComplianceFindings(findings []ComplianceFinding) {
	sort.Slice(findings, func(i, j int) bool {
		if findings[i].Severity != findings[j].Severity {
			return findings[i].Severity == "high"
		}
		return findings[i].ControlID < findings[j].ControlID
	})
}

type ComplianceFinding struct {
	ControlID   string `json:"control_id"`
	Status      string `json:"status"`
	Severity    string `json:"severity"`
	Evidence    string `json:"evidence"`
	Remediation string `json:"remediation"`
}

type ComplianceControl struct {
	ID          string `json:"id"`
	Requirement string `json:"requirement"`
	Kind        string `json:"kind"`
	Status      string `json:"status,omitempty"`
	Evidence    string `json:"evidence"`
	Remediation string `json:"remediation,omitempty"`
}

type ComplianceStandardStatus struct {
	Standard string              `json:"standard"`
	Enabled  bool                `json:"enabled"`
	Score    *int                `json:"score"`
	Controls []ComplianceControl `json:"controls"`
	Findings []ComplianceFinding `json:"findings"`
}
