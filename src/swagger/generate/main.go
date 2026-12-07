package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/webappsgo/wthr/src/swagger/generator"
)

func main() {
	if err := run(); err != nil {
		if _, writeErr := fmt.Fprintln(os.Stderr, err); writeErr != nil {
			os.Exit(1)
		}
		os.Exit(1)
	}
}

func run() error {
	printRoutes := flag.Bool("print-routes", false, "print the deterministic registered API route inventory")
	outputDir := flag.String("output-dir", "", "write OpenAPI and GraphQL candidates into this directory")
	check := flag.Bool("check", false, "generate candidates under PROJECT_TMP_DIR and compare committed snapshots")
	flag.Parse()
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	if filepath.Base(root) == "swagger" && filepath.Base(filepath.Dir(root)) == "src" {
		root = filepath.Dir(filepath.Dir(root))
	}
	if *printRoutes {
		routes, err := generator.ExtractRegisteredAPIRoutes(root)
		if err != nil {
			return err
		}
		for _, route := range routes {
			if _, err := fmt.Fprintf(os.Stdout, "%s\t%s\n", route.Method, route.Path); err != nil {
				return err
			}
		}
		return nil
	}
	if *check {
		if *outputDir != "" {
			return fmt.Errorf("--check and --output-dir cannot be used together")
		}
		if err := checkSnapshots(root); err != nil {
			return err
		}
		return nil
	}
	if *outputDir == "" {
		return fmt.Errorf("--output-dir is required; generated snapshots must be compared without modifying the checkout")
	}
	return generator.GenerateAPICandidates(root, *outputDir)
}

func checkSnapshots(root string) error {
	projectTmp := os.Getenv("PROJECT_TMP_DIR")
	if projectTmp == "" {
		return fmt.Errorf("PROJECT_TMP_DIR is required for --check")
	}
	runsDir := filepath.Join(projectTmp, "runs")
	if err := os.MkdirAll(runsDir, 0700); err != nil {
		return fmt.Errorf("create API check run directory: %w", err)
	}
	runDir, err := os.MkdirTemp(runsDir, "api-check-")
	if err != nil {
		return fmt.Errorf("create API check run: %w", err)
	}
	defer func() { _ = os.RemoveAll(runDir) }()
	candidateDir := filepath.Join(runDir, "generated-api")
	if err := os.Mkdir(candidateDir, 0700); err != nil {
		return fmt.Errorf("create generated API directory: %w", err)
	}
	if err := generator.GenerateAPICandidates(root, candidateDir); err != nil {
		return err
	}
	for _, artifact := range []string{"openapi.json", "schema.graphql"} {
		committed, err := os.ReadFile(filepath.Join(root, "src", artifactDir(artifact), artifact))
		if err != nil {
			return fmt.Errorf("read committed %s snapshot: %w", artifact, err)
		}
		candidate, err := os.ReadFile(filepath.Join(candidateDir, artifact))
		if err != nil {
			return fmt.Errorf("read generated %s candidate: %w", artifact, err)
		}
		if !bytes.Equal(committed, candidate) {
			return fmt.Errorf("generated %s differs from committed snapshot", artifact)
		}
	}
	return nil
}

func artifactDir(name string) string {
	if name == "schema.graphql" {
		return "graphql"
	}
	return "swagger"
}
