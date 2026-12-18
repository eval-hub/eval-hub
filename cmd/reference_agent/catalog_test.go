package main

import (
	_ "embed"
	"slices"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/eval_hub/validation"
	"github.com/eval-hub/eval-hub/internal/logging"
)

//go:embed testdata/providers/reference-agent.yaml
var catalog []byte

func TestQualificationCatalog(t *testing.T) {
	validate, err := validation.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	providers, err := config.LoadProviderConfigs(logging.FallbackLogger(), validate, "testdata")
	if err != nil {
		t.Fatal(err)
	}
	provider := providers["reference-agent"]
	if provider.Runtime != nil || len(provider.Benchmarks) != 2 {
		t.Fatal("expected two qualification benchmarks without ordinary runtime dispatch")
	}
	// The production loader does not yet retain sandbox policy references.
	var raw struct {
		Benchmarks []struct {
			Sandbox struct {
				Policy string `yaml:"policy_ref"`
			} `yaml:"sandbox"`
		} `yaml:"benchmarks"`
	}
	if err := yaml.Unmarshal(catalog, &raw); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{localID: "model-only", remoteID: "model-and-lookup"}
	for i, b := range provider.Benchmarks {
		policy, ok := want[b.ID]
		if !ok || raw.Benchmarks[i].Sandbox.Policy != policy || b.Metadata == nil || len(b.Metadata.Parameters) != 0 ||
			!slices.Equal(b.Metadata.EvaluationTargets, []string{"agent"}) || b.PrimaryScore == nil ||
			b.PrimaryScore.Metric != "accuracy" || !slices.Equal(b.Metrics, []string{"accuracy", "tool_use_rate"}) {
			t.Errorf("unexpected registration for %q", b.ID)
		}
		delete(want, b.ID)
	}
}
