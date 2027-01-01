package app

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
)

func TestBuildSpecVersionMatchesAITitle(t *testing.T) {
	data, err := os.ReadFile("../../AI.md")
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`Specification - [0-9]+\.[0-9]+\.([0-9]{12})`).FindSubmatch(data)
	if len(match) != 2 {
		t.Fatal("AI.md title has no specification timestamp")
	}
	if Wthr_SPEC_VERSION != string(match[1]) {
		t.Fatalf("build spec version %q does not match AI.md title %q", Wthr_SPEC_VERSION, match[1])
	}
	if got := config.DefaultAppConfig().Server.SpecVersion; got != Wthr_SPEC_VERSION {
		t.Fatalf("default server spec version %q does not match build version %q", got, Wthr_SPEC_VERSION)
	}
}

func TestAppResetBuildSettingsMatchSPEC(t *testing.T) {
	data, err := os.ReadFile("../../SPEC.md")
	if err != nil {
		t.Fatal(err)
	}
	section := strings.SplitN(string(data), "## App reset", 2)
	if len(section) != 2 {
		t.Fatal("SPEC.md has no App reset section")
	}
	section = strings.SplitN(section[1], "\n## ", 2)
	resetMatch := regexp.MustCompile(`(?m)^app_reset:\s*(\S+)\s*$`).FindStringSubmatch(section[0])
	cutoffMatch := regexp.MustCompile(`(?m)^reset_cutoff:\s*([0-9]{12})\s*$`).FindStringSubmatch(section[0])
	if len(resetMatch) != 2 || resetMatch[1] != "true" {
		t.Fatalf("SPEC.md app_reset does not match build constant: %q", resetMatch)
	}
	if len(cutoffMatch) != 2 || cutoffMatch[1] != AppResetCutoff {
		t.Fatalf("build reset cutoff %q does not match SPEC.md %q", AppResetCutoff, cutoffMatch)
	}
	if !AppReset {
		t.Fatal("AppReset is false but SPEC.md enables it")
	}
}

func TestRequiredSpecVersionAppliesReachedResetCutoff(t *testing.T) {
	if got := requiredSpecVersion(time.Date(2027, 1, 1, 2, 44, 0, 0, time.UTC)); got != Wthr_SPEC_VERSION {
		t.Fatalf("before cutoff, required version = %q", got)
	}
	if got := requiredSpecVersion(time.Date(2027, 1, 1, 4, 22, 0, 0, time.UTC)); got != AppResetCutoff {
		t.Fatalf("at cutoff, required version = %q", got)
	}
}
