package model

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/database"
)

func TestBreachLifecycleRollsBackWhenTimelineAuditFails(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close test store: %v", err)
		}
	})
	if _, err := store.DB().Exec(database.ServerSchema); err != nil {
		t.Fatalf("apply server schema: %v", err)
	}
	model := &BreachModel{Store: store}
	breach := &Breach{Severity: "high", Type: "test", Summary: "test incident", Description: "", DetectedBy: "admin"}
	if _, err := store.DB().Exec(`CREATE TRIGGER reject_breach_audit BEFORE INSERT ON compliance_breach_events BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`); err != nil {
		t.Fatalf("create audit trigger: %v", err)
	}
	if err := model.Create(breach); err == nil {
		t.Fatal("Create succeeded without its required timeline audit event")
	}
	var count int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM compliance_breaches`).Scan(&count); err != nil {
		t.Fatalf("count rolled-back breach: %v", err)
	}
	if count != 0 {
		t.Fatalf("breach row remained after audit failure: count=%d", count)
	}
	if _, err := store.DB().Exec(`DROP TRIGGER reject_breach_audit`); err != nil {
		t.Fatalf("drop audit trigger: %v", err)
	}
	if err := model.Create(breach); err != nil {
		t.Fatalf("create breach: %v", err)
	}
	if _, err := store.DB().Exec(`CREATE TRIGGER reject_breach_audit BEFORE INSERT ON compliance_breach_events WHEN NEW.action='status_changed' BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`); err != nil {
		t.Fatalf("create update audit trigger: %v", err)
	}
	next := BreachContained
	if _, err := model.Update(breach.ID, &next, nil, nil, nil, "admin"); err == nil {
		t.Fatal("Update succeeded without its required timeline audit event")
	}
	stored, err := model.Get(breach.ID)
	if err != nil {
		t.Fatalf("reload breach: %v", err)
	}
	if stored.Status != BreachDetected {
		t.Fatalf("status changed despite audit failure: got %q", stored.Status)
	}
	if len(stored.Timeline) != 1 {
		t.Fatalf("unexpected timeline after failed update: %d events", len(stored.Timeline))
	}
}
