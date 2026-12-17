package handler

import (
	"testing"
	"time"
)

func TestNotifyRenewalFailedPassesSanitizedEventFields(t *testing.T) {
	expiresAt := time.Date(2027, time.January, 2, 3, 4, 5, 0, time.UTC)
	var gotDomain, gotClass string
	var gotExpiry, gotRetry time.Time
	h := &SSLHandler{}
	h.SetRenewalFailedNotifier(func(domain, errorClass string, expiry, retry time.Time) error {
		gotDomain, gotClass = domain, errorClass
		gotExpiry, gotRetry = expiry, retry
		return nil
	})

	h.notifyRenewalFailed("weather.example", "ACME_ERROR", expiresAt)
	if gotDomain != "weather.example" || gotClass != "ACME_ERROR" {
		t.Fatalf("event identity = (%q, %q), want sanitized failure identity", gotDomain, gotClass)
	}
	if !gotExpiry.Equal(expiresAt) {
		t.Fatalf("expiry = %s, want %s", gotExpiry, expiresAt)
	}
	localRetry := gotRetry.In(time.Local)
	if gotRetry.IsZero() || localRetry.Hour() != 3 || localRetry.Minute() != 0 || localRetry.Second() != 0 {
		t.Fatalf("next retry = %s, want the next scheduled renewal check", gotRetry)
	}
}
