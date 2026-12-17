package main

import (
	"flag"
	"os"
	"strings"
	"testing"
)

func runWithArgs(t *testing.T, args ...string) error {
	t.Helper()
	previousFlags, previousArgs := flag.CommandLine, os.Args
	flag.CommandLine = flag.NewFlagSet("swagger-generate-test", flag.ContinueOnError)
	os.Args = append([]string{"swagger-generate-test"}, args...)
	t.Cleanup(func() {
		flag.CommandLine = previousFlags
		os.Args = previousArgs
	})
	return run()
}

func TestRunRequiresOutputAndRejectsConflictingModes(t *testing.T) {
	if err := runWithArgs(t); err == nil || !strings.Contains(err.Error(), "--output-dir is required") {
		t.Fatalf("run without output directory error = %v", err)
	}
	if err := runWithArgs(t, "--check", "--output-dir", "candidate"); err == nil || !strings.Contains(err.Error(), "cannot be used together") {
		t.Fatalf("run with conflicting modes error = %v", err)
	}
}

func TestArtifactDirSelectsGraphQLSnapshot(t *testing.T) {
	if got := artifactDir("schema.graphql"); got != "graphql" {
		t.Fatalf("artifactDir(schema.graphql) = %q, want graphql", got)
	}
	if got := artifactDir("openapi.json"); got != "swagger" {
		t.Fatalf("artifactDir(openapi.json) = %q, want swagger", got)
	}
}
