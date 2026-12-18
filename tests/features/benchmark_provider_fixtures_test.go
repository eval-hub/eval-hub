package features

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/eval-hub/eval-hub/internal/safefile"
	"github.com/eval-hub/eval-hub/internal/testhelpers"
	"go.yaml.in/yaml/v4"
)

// Keep the provider scenarios' result-count assertions in sync with the job
// payloads, so changing a benchmark selection cannot leave a stale expectation.
func TestBenchmarkProviderFixtureCounts(t *testing.T) {
	featurePath := filepath.Join(filepath.Dir(testDataRoot()), "evaluation_jobs_for_benchmark_providers.feature")
	feature, err := os.ReadFile(featurePath)
	if err != nil {
		t.Fatal(err)
	}
	scenarios := strings.Split(string(feature), "\n  Scenario: ")
	if len(scenarios) < 2 {
		t.Fatal("no benchmark provider scenarios found")
	}
	jobStep := regexp.MustCompile(`(?m)^\s*When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/([^"]+)"$`)
	countStep := regexp.MustCompile(`(?m)^\s*And the array at path "results.benchmarks" in the response should have length (\d+)$`)
	failedWaitStep := regexp.MustCompile(`(?m)^\s*And I wait for the evaluation job status to be "failed"$`)
	failedStateStep := regexp.MustCompile(`(?m)^\s*And the response should contain the value "failed" at path "\$\.status\.state"$`)
	benchmarkErrorStep := regexp.MustCompile(`(?m)^\s*And the response should contain the value ".+" at path "\$\.status\.benchmarks\[0\]\.error_message\.message"$`)

	for _, scenario := range scenarios[1:] {
		name, _, _ := strings.Cut(scenario, "\n")
		t.Run(name, func(t *testing.T) {
			job := jobStep.FindStringSubmatch(scenario)
			count := countStep.FindStringSubmatch(scenario)
			if len(job) == 0 && len(count) == 0 {
				t.Skip("scenario does not submit a job fixture")
			}
			if len(job) != 2 {
				t.Fatal("scenario with a result-count assertion must submit a job fixture")
			}
			if len(count) != 2 {
				// Expected-failure scenarios that verify both the failed job state and
				// its benchmark error do not produce successful benchmark results.
				if failedWaitStep.MatchString(scenario) && failedStateStep.MatchString(scenario) && benchmarkErrorStep.MatchString(scenario) {
					t.Log("allowing expected-failure scenario without a benchmark result-count assertion")
					return
				}
				t.Fatal("scenario must submit a job fixture and assert its benchmark result count")
			}
			want, err := strconv.Atoi(count[1])
			if err != nil {
				t.Fatal(err)
			}
			fixture := (&scenarioConfig{}).jsonnetSiblingName(job[1])
			for _, mode := range []string{"connected", "disconnected"} {
				t.Run(mode, func(t *testing.T) {
					mlflowOff := false
					tc := &scenarioConfig{
						values: map[string]string{},
						jsonnetHarnessEnv: map[string]string{
							"ENVIRONMENT_ID":        mode,
							"RAGAS_EMBEDDING_MODEL": "test-embedding-model",
						},
						jsonnetMlflowEnabled: &mlflowOff,
					}
					doc := evaluateJsonnetPayloadDocument(t, tc, fixture)
					if got := len(doc.Benchmarks); got != want {
						t.Errorf("%s submits %d benchmarks, but the feature expects %d results", fixture, got, want)
					}
					if mode == "disconnected" {
						for _, benchmark := range doc.Benchmarks {
							if benchmark.TestDataRef == nil {
								continue
							}
							key := benchmark.TestDataRef.S3.Key
							if (key == "offline" || strings.HasPrefix(key, "offline/")) && key != benchmarkTestDataKey(benchmark.ProviderID, benchmark.ID) {
								t.Errorf("%s/%s S3 bundle key = %q, want %q", benchmark.ProviderID, benchmark.ID, key, benchmarkTestDataKey(benchmark.ProviderID, benchmark.ID))
							}
						}
					}
				})
			}
		})
	}
}

// The group 3 scenario is ignored in FVT, so check its catalog references here.
func TestInspectGroup3FixtureMatchesCatalog(t *testing.T) {
	const providerID = "inspect"
	root, err := testhelpers.RepoRoot()
	if err != nil {
		t.Fatalf("locate repository root: %v", err)
	}
	data, err := safefile.ReadFile(root, filepath.Join("config", "providers", providerID+".yaml"))
	if err != nil {
		t.Fatalf("read Inspect catalog: %v", err)
	}
	var catalog struct {
		Benchmarks []struct {
			ID string `yaml:"id"`
		} `yaml:"benchmarks"`
	}
	if err := yaml.Unmarshal(data, &catalog); err != nil {
		t.Fatal(err)
	}
	registered := make(map[string]bool, len(catalog.Benchmarks))
	for _, benchmark := range catalog.Benchmarks {
		registered[benchmark.ID] = true
	}

	expectedFields, err := loadExpectedFieldsConfig()
	if err != nil {
		t.Fatal(err)
	}
	doc := evaluateJsonnetPayloadDocument(t, &scenarioConfig{}, "evaluation_job_inspect_group3.jsonnet")
	for _, benchmark := range doc.Benchmarks {
		if benchmark.ProviderID != providerID || !registered[benchmark.ID] {
			t.Errorf("group 3 submits %s/%s, which is absent from the Inspect catalog", benchmark.ProviderID, benchmark.ID)
		}
		if len(expectedFields[providerID][benchmark.ID].AdditionalInfo) == 0 {
			t.Errorf("group 3 benchmark %s has no expected additional_info fields", benchmark.ID)
		}
	}
}
