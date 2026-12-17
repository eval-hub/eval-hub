package features

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cucumber/godog"
	"github.com/cucumber/godog/colors"
	"github.com/spf13/pflag"
)

var opts = godog.Options{
	Output:   colors.Colored(os.Stdout),
	Format:   "junit:bin/junit-fvt.xml",
	Strict:   true,
	Tags:     "~@ignore && ~@non-admin && ~@collection_generation_quality",
	Paths:    []string{"."},
	TestingT: nil,
}

// func TestFeatures(t *testing.T) {
func TestMain(m *testing.M) {
	for i, arg := range os.Args {
		if after, ok := strings.CutPrefix(arg, "-test.run="); ok && after != "" && after != ".*" {
			os.Exit(m.Run())
		}
		if arg == "-test.run" && i+1 < len(os.Args) {
			if after := os.Args[i+1]; after != "" && after != ".*" {
				os.Exit(m.Run())
			}
		}
	}

	godog.BindCommandLineFlags("godog.", &opts)

	pflag.Parse()
	opts.Paths = pflag.Args()

	if serverURL := os.Getenv("SERVER_URL"); serverURL != "" {
		fmt.Printf("Running FVT tests against the server %s\n", serverURL)
	}
	if metricsURL := os.Getenv("METRICS_URL"); metricsURL != "" {
		fmt.Printf("Prometheus scrape requests will use METRICS_URL %s\n", metricsURL)
	}

	workDir, err := os.Getwd()
	if err != nil {
		panic(fmt.Sprintf("failed to get working directory: %v", err))
	}
	if filepath.Base(workDir) == "features" {
		projectRoot := filepath.Join(workDir, "..", "..")
		if err := os.Chdir(projectRoot); err != nil {
			panic(fmt.Sprintf("failed to chdir to project root: %v", err))
		}
		workDir = projectRoot
	}
	featuresPath := filepath.Join(workDir, "tests", "features")

	paths := []string{featuresPath}
	if envPaths := os.Getenv("GODOG_PATHS"); envPaths != "" {
		paths = normalizePaths(splitPaths(envPaths), workDir)
	}
	opts.Paths = paths

	tags := os.Getenv("GODOG_TAGS")
	if tags != "" {
		opts.Tags = tags
	}

	fmt.Printf("Running FVT tests with tags=%s and paths=%s from args %s\n", opts.Tags, opts.Paths, os.Args[1:])

	if status := runFeatureSuite(); status != 0 {
		os.Exit(status)
	}
}

func runFeatureSuite() (status int) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Restore default signal handling after cancellation so a second signal can stop a stuck step.
	stopOnCancel := context.AfterFunc(ctx, stop)
	defer stopOnCancel()

	opts.DefaultContext = ctx
	defer func() {
		if apiFeat != nil {
			if model := apiFeat.generationGuardrailFixture.currentModel(); model != nil {
				if err := model.Close(context.WithoutCancel(ctx)); err != nil {
					fmt.Fprintln(os.Stderr, err)
					status = 1
				}
			}
		}
		if ctx.Err() != nil {
			status = 1
		}
	}()
	suite := godog.TestSuite{
		Name:                 "EvalHub Feature Tests",
		TestSuiteInitializer: InitializeTestSuite,
		ScenarioInitializer:  InitializeScenario,
		Options:              &opts,
	}
	return suite.Run()
}

func splitPaths(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';'
	})
	paths := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			paths = append(paths, trimmed)
		}
	}
	return paths
}

func normalizePaths(paths []string, workDir string) []string {
	normalized := make([]string, 0, len(paths))
	for _, path := range paths {
		trimmed := strings.TrimSpace(path)
		if trimmed == "" {
			continue
		}
		normalized = append(normalized, normalizePath(trimmed, workDir))
	}
	return normalized
}

func normalizePath(path string, workDir string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if _, err := os.Stat(path); err == nil {
		return path
	}
	// If running from tests/features, allow "tests/features/..." input.
	if filepath.Base(workDir) == "features" && strings.HasPrefix(path, "tests/features/") {
		trimmed := strings.TrimPrefix(path, "tests/features/")
		if _, err := os.Stat(trimmed); err == nil {
			return trimmed
		}
	}
	joined := filepath.Join(workDir, path)
	if _, err := os.Stat(joined); err == nil {
		return joined
	}
	return path
}
