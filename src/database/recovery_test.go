package database

import (
	"testing"
	"time"
)

func TestBeginRecoveryResetsAttemptState(t *testing.T) {
	ddb := &DualDB{}
	firstStart := time.Date(2026, time.December, 16, 12, 0, 0, 0, time.UTC)
	ddb.BeginRecovery(firstStart)

	first := ddb.RecoveryStatus()
	if !first.Since.Equal(firstStart) || first.Attempts != 0 || first.Exhausted {
		t.Fatalf("first recovery status = %+v, want fresh state at %s", first, firstStart)
	}

	ddb.recoveryRun.mu.Lock()
	ddb.recoveryRun.attempts = 3
	ddb.recoveryRun.exhausted = true
	ddb.recoveryRun.mu.Unlock()

	secondStart := firstStart.Add(time.Hour)
	ddb.BeginRecovery(secondStart)
	second := ddb.RecoveryStatus()
	if !second.Since.Equal(secondStart) || second.Attempts != 0 || second.Exhausted {
		t.Fatalf("restarted recovery status = %+v, want fresh state at %s", second, secondStart)
	}
}

func TestRecoveryStatusReturnsCopiedAttemptTimes(t *testing.T) {
	ddb := &DualDB{}
	startedAt := time.Date(2026, time.December, 16, 12, 0, 0, 0, time.UTC)
	lastAttempt := startedAt.Add(time.Minute)
	nextAttempt := startedAt.Add(2 * time.Minute)
	ddb.BeginRecovery(startedAt)
	ddb.recoveryRun.mu.Lock()
	ddb.recoveryRun.attempts = 1
	ddb.recoveryRun.lastAttempt = &lastAttempt
	ddb.recoveryRun.nextAttempt = &nextAttempt
	ddb.recoveryRun.mu.Unlock()

	status := ddb.RecoveryStatus()
	if status.LastAttempt == nil || status.NextAttempt == nil {
		t.Fatal("recovery status omitted attempt timestamps")
	}
	*status.LastAttempt = time.Time{}
	*status.NextAttempt = time.Time{}

	current := ddb.RecoveryStatus()
	if current.LastAttempt == nil || !current.LastAttempt.Equal(lastAttempt) {
		t.Errorf("last attempt timestamp was not copied: %+v", current.LastAttempt)
	}
	if current.NextAttempt == nil || !current.NextAttempt.Equal(nextAttempt) {
		t.Errorf("next attempt timestamp was not copied: %+v", current.NextAttempt)
	}
}
