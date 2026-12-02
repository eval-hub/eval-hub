package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/logging"
	"github.com/eval-hub/eval-hub/internal/testhelpers"
	"github.com/eval-hub/eval-hub/pkg/api"
)

func writeProviderDoc(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	providersDir := filepath.Join(dir, "providers")
	if err := os.MkdirAll(providersDir, 0755); err != nil {
		t.Fatalf("MkdirAll providers: %v", err)
	}
	if err := os.WriteFile(filepath.Join(providersDir, "metadata.yaml"), []byte(content), 0600); err != nil {
		t.Fatalf("write provider: %v", err)
	}
	return dir
}

func TestLoadProviderBenchmarkMetadata(t *testing.T) {
	logger := logging.FallbackLogger()
	content := `id: metadata_provider
name: Metadata Provider
benchmarks:
  - id: bench
    name: Benchmark
    category: safety
    metadata:
      schema_version: 1
      evaluation_targets: [model, agent]
      parameters:
        - name: num_few_shot
          type: integer
          default: 0
          minimum: 0
      model_roles:
        - role: target
          required: true
        - role: judge
          default: target
          capabilities: [chat_completions, structured_output]
      tokenizer:
        required: true
        source: model_name
      test_data:
        requirement: required
        accepted_types: [data_set]
  - id: legacy
    name: Legacy Benchmark
    category: safety
`
	providers, err := config.LoadProviderConfigs(logger, testhelpers.NewValidator(t), writeProviderDoc(t, content))
	if err != nil {
		t.Fatalf("LoadProviderConfigs: %v", err)
	}
	provider, ok := providers["metadata_provider"]
	if !ok {
		t.Fatalf("expected provider metadata_provider, got %v", providers)
	}
	if len(provider.Benchmarks) != 2 {
		t.Fatalf("expected 2 benchmarks, got %d", len(provider.Benchmarks))
	}
	benchmark := provider.Benchmarks[0]
	if benchmark.Metadata == nil {
		t.Fatal("expected benchmark metadata to be decoded")
	}
	if benchmark.Metadata.SchemaVersion != 1 {
		t.Errorf("schema_version = %d, want 1", benchmark.Metadata.SchemaVersion)
	}
	if got := benchmark.EffectiveEvaluationTargets(); len(got) != 2 || got[0] != "model" || got[1] != "agent" {
		t.Errorf("evaluation targets = %v, want [model agent]", got)
	}
	if len(benchmark.Metadata.Parameters) != 1 || benchmark.Metadata.Parameters[0].Name != "num_few_shot" {
		t.Fatalf("parameters = %+v, want num_few_shot", benchmark.Metadata.Parameters)
	}
	if got := benchmark.Metadata.Parameters[0].Default; got == nil || toNumber(t, got) != 0 {
		t.Errorf("parameter default = %v, want 0", got)
	}
	if len(benchmark.Metadata.ModelRoles) != 2 || benchmark.Metadata.ModelRoles[1].Default != "target" {
		t.Errorf("model roles = %+v, want judge defaulting to target", benchmark.Metadata.ModelRoles)
	}
	if benchmark.Metadata.Tokenizer == nil || benchmark.Metadata.Tokenizer.Source != "model_name" {
		t.Errorf("tokenizer = %+v, want source model_name", benchmark.Metadata.Tokenizer)
	}
	if benchmark.Metadata.TestData == nil ||
		benchmark.Metadata.TestData.Requirement != api.TestDataRequirementRequired ||
		len(benchmark.Metadata.TestData.AcceptedTypes) != 1 {
		t.Errorf("test data = %+v, want requirement required and accepted_types [data_set]", benchmark.Metadata.TestData)
	}
	if provider.Benchmarks[1].Metadata != nil {
		t.Error("a benchmark without metadata must keep a nil metadata block")
	}
}

func toNumber(t *testing.T, value any) float64 {
	t.Helper()
	switch typed := value.(type) {
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case float64:
		return typed
	default:
		t.Fatalf("value %v is not numeric", value)
		return 0
	}
}

func TestLoadProviderBenchmarkMetadataRejected(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name: "provider level metadata",
			content: `id: p
metadata:
  schema_version: 1
benchmarks:
  - id: b
    name: B
    category: safety
`,
			wantErr: "provider level",
		},
		{
			name: "unknown metadata key",
			content: `id: p
benchmarks:
  - id: b
    name: B
    category: safety
    metadata:
      schema_version: 1
      evaluation_targets: [model]
      paramters: []
`,
			wantErr: `benchmarks[0].metadata: unknown key "paramters"`,
		},
		{
			name: "unsupported schema version",
			content: `id: p
benchmarks:
  - id: b
    name: B
    category: safety
    metadata:
      schema_version: 2
      evaluation_targets: [model]
`,
			wantErr: "unsupported schema version 2",
		},
		{
			name: "bundled benchmark declares an accepted type",
			content: `id: p
benchmarks:
  - id: b
    name: B
    category: safety
    metadata:
      schema_version: 1
      evaluation_targets: [model]
      test_data:
        requirement: bundled
        accepted_types: [data_set]
`,
			wantErr: `must be empty when requirement is "bundled"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := config.LoadProviderConfigs(logging.FallbackLogger(), testhelpers.NewValidator(t), writeProviderDoc(t, tt.content))
			if err == nil {
				t.Fatalf("LoadProviderConfigs() = nil, want error containing %q", tt.wantErr)
			}

			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("LoadProviderConfigs() = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}
