package service

import (
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

func TestLocalizedBreachActionsReflectTimelineOnly(t *testing.T) {
	timeline := []model.BreachEvent{
		{Status: model.BreachDetected, Action: "created"},
		{Status: model.BreachInvestigating, Action: "status_changed"},
		{Status: model.BreachContained, Action: "status_changed"},
	}
	got := localizedBreachActions("en", timeline)
	if !strings.Contains(got, "Investigation started.") || !strings.Contains(got, "The incident was contained.") {
		t.Fatalf("actions do not reflect timeline: %q", got)
	}
	if strings.Contains(strings.ToLower(got), "authority") || strings.Contains(strings.ToLower(got), "enhanced security") {
		t.Fatalf("actions assert unrecorded steps: %q", got)
	}
	if got := localizedBreachActions("en", []model.BreachEvent{{Status: model.BreachDetected, Action: "created"}}); got != "We are looking into this incident." {
		t.Fatalf("empty timeline actions = %q", got)
	}
}

func TestLocalizedBreachDeadlineDistinguishesLateAndPending(t *testing.T) {
	now := time.Now().UTC()
	late := localizedBreachDeadline("en", now.Add(-73*time.Hour), now.Add(-time.Hour))
	if !strings.Contains(late, "after the 72-hour deadline") {
		t.Fatalf("late notification deadline = %q", late)
	}
	pending := localizedBreachDeadline("en", now, now.Add(24*time.Hour))
	if !strings.Contains(pending, "within 24 hours") {
		t.Fatalf("pending notification deadline = %q", pending)
	}
}

func TestBreachRegulatoryNoticeIncludesEnabledStandardsOnly(t *testing.T) {
	got := breachRegulatoryNotice([]string{"gdpr", "pdpa"})
	if !strings.Contains(got, "Article 34") || !strings.Contains(got, "Singapore's Personal Data Protection Act") {
		t.Fatalf("notice omitted an enabled standard: %q", got)
	}
	if strings.Contains(got, "HIPAA") {
		t.Fatalf("notice included a disabled standard: %q", got)
	}
}

func TestBreachNotificationOriginUsesResolvedHostAndStartupScheme(t *testing.T) {
	previous := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	util.SetLearnedURLHosts(nil)
	t.Cleanup(func() { util.SetLearnedURLHosts(nil) })
	t.Setenv("DOMAIN", "example.org")
	cfg := &config.AppConfig{}
	cfg.Server.FQDN = "example.org"
	cfg.Server.PublicOrigin = "https://accounts.example.org"
	config.SetGlobalConfig(cfg)
	if got := breachNotificationOrigin(); got != "https://example.org" {
		t.Fatalf("resolved host origin = %q", got)
	}
	cfg.Server.PublicOrigin = ""
	cfg.Server.FQDN = "reference-only.example.net"
	cfg.Server.Port = 443
	if got := breachNotificationOrigin(); got != "https://example.org" {
		t.Fatalf("listener scheme origin = %q", got)
	}
}
