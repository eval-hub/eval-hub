package config_test

import (
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/testhelpers"
)

// TestBundledInspectPetriBenchmarksHaveScoring guards RHAI-137869: every Inspect
// Petri benchmark must declare both a primary_score and a pass_criteria
// threshold. Without a threshold the service cannot build
// results.benchmarks[].test, so a completed standalone Petri job returns results
// with no "test" block, which fails the "@benchmark_providers" FVT assertion
// "all benchmarks ... should have a test block with pass criteria". The
// primary_score keeps the pass/fail metric explicit in the catalog instead of
// relying on the adapter's event-reported value.
func TestBundledInspectPetriBenchmarksHaveScoring(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validate := testhelpers.NewValidator(t)
	const configDir = "../../../config"

	providers, err := config.LoadProviderConfigs(logger, validate, configDir)
	if err != nil {
		t.Fatalf("load bundled providers: %v", err)
	}
	inspect, ok := providers["inspect"]
	if !ok {
		t.Fatalf("bundled inspect provider not found; have %v", providerIDs(providers))
	}

	var checked int
	for _, benchmark := range inspect.Benchmarks {
		if !strings.HasPrefix(benchmark.ID, "inspect/petri") {
			continue
		}
		checked++
		if benchmark.PrimaryScore == nil || benchmark.PrimaryScore.Metric == "" {
			t.Errorf("%s: missing primary_score.metric (RHAI-137869)", benchmark.ID)
		}
		if benchmark.PassCriteria == nil || benchmark.PassCriteria.Threshold == nil {
			t.Errorf("%s: missing pass_criteria.threshold (RHAI-137869)", benchmark.ID)
			continue
		}
		if *benchmark.PassCriteria.Threshold <= 0 {
			t.Errorf("%s: pass_criteria.threshold = %v, want > 0", benchmark.ID, *benchmark.PassCriteria.Threshold)
		}
	}
	if checked == 0 {
		t.Fatal("no inspect/petri benchmarks found in bundled config")
	}
}
