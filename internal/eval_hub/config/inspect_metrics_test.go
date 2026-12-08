package config_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"slices"
	"testing"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/testhelpers"
)

// RHAI-138368: completion alone does not establish that the catalog's metric
// declarations describe the scorer output. Keep these expectations independent
// of the YAML, using the adapter observations recorded with the fixture.
func TestBundledInspectMetricsMatchScorerContracts(t *testing.T) {
	data, err := os.ReadFile("testdata/inspect_metric_contracts.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		SchemaVersion int `json:"schema_version"`
		Benchmarks    []struct {
			ProviderID  string   `json:"provider_id"`
			BenchmarkID string   `json:"benchmark_id"`
			MetricNames []string `json:"metric_names"`
		} `json:"benchmarks"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.SchemaVersion != 1 || len(fixture.Benchmarks) == 0 {
		t.Fatal("expected versioned, nonempty scorer contracts")
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	providers, err := config.LoadProviderConfigs(logger, testhelpers.NewValidator(t), "../../../config")
	if err != nil {
		t.Fatal(err)
	}
	for _, contract := range fixture.Benchmarks {
		t.Run(contract.BenchmarkID, func(t *testing.T) {
			provider, ok := providers[contract.ProviderID]
			if !ok {
				t.Fatalf("provider %q not loaded", contract.ProviderID)
			}
			for _, benchmark := range provider.Benchmarks {
				if benchmark.ID != contract.BenchmarkID {
					continue
				}
				if len(benchmark.Metrics) == 0 {
					t.Fatal("standard benchmark must declare its stable scorer metrics")
				}
				declared := slices.Sorted(slices.Values(benchmark.Metrics))
				expected := slices.Sorted(slices.Values(contract.MetricNames))
				if !slices.Equal(declared, expected) {
					t.Errorf("declared stable metrics %v do not match scorer contract %v", declared, expected)
				}
				if primary := benchmark.PrimaryScore; primary != nil && !slices.Contains(contract.MetricNames, primary.Metric) {
					t.Errorf("primary metric %q is absent from scorer output %v", primary.Metric, contract.MetricNames)
				}
				return
			}
			t.Fatalf("benchmark %q not loaded", contract.BenchmarkID)
		})
	}
}
