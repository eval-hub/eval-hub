package features

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cucumber/godog"
	"github.com/eval-hub/eval-hub/internal/eval_hub/generation"
	"github.com/eval-hub/eval-hub/pkg/api"
	"sigs.k8s.io/yaml"
)

type qualityWorkflowFixture struct {
	admissionState api.OverallState
	wrongTenant    bool
	categoryOnly   bool
	noReportDir    bool
	pollStates     []api.OverallState
	incomplete     bool
	wrongError     bool
	unrated        bool
	drift          bool
	dryRunChanged  bool
	wantError      string
}

func TestQualityWorkflowAgainstRESTFixture(t *testing.T) {
	for _, state := range []api.OverallState{api.OverallStatePending, api.OverallStateRunning, api.OverallStateCompleted} {
		t.Run(string(state), func(t *testing.T) {
			testQualityWorkflowAgainstRESTFixture(t, qualityWorkflowFixture{admissionState: state})
		})
	}
	for _, tc := range []struct {
		name    string
		fixture qualityWorkflowFixture
	}{
		{"poll progression", qualityWorkflowFixture{pollStates: []api.OverallState{api.OverallStatePending, api.OverallStateRunning, api.OverallStateCompleted}}},
		{"failed generation", qualityWorkflowFixture{pollStates: []api.OverallState{api.OverallStateFailed}, wantError: "unexpected terminal generation state"}},
		{"wrong error envelope", qualityWorkflowFixture{wrongError: true, wantError: "invalid error envelope"}},
		{"incomplete result", qualityWorkflowFixture{incomplete: true, wantError: "proposal requires a named collection, YAML, and rationale"}},
		{"unrated selection", qualityWorkflowFixture{unrated: true, wantError: "missing benchmark capability ratings"}},
		{"catalog drift", qualityWorkflowFixture{drift: true, wantError: "catalog changed during generation"}},
		{"dry run created a collection", qualityWorkflowFixture{dryRunChanged: true, wantError: "generation created collection"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.fixture.admissionState = api.OverallStatePending
			testQualityWorkflowAgainstRESTFixture(t, tc.fixture)
		})
	}
	t.Run("wrong admission tenant", func(t *testing.T) {
		testQualityWorkflowAgainstRESTFixture(t, qualityWorkflowFixture{
			admissionState: api.OverallStatePending,
			wrongTenant:    true,
			wantError:      "invalid admitted generation identity",
		})
	})
	t.Run("missing admission state", func(t *testing.T) {
		testQualityWorkflowAgainstRESTFixture(t, qualityWorkflowFixture{
			wantError: "unexpected generation state",
		})
	})
	t.Run("missing report directory", func(t *testing.T) {
		testQualityWorkflowAgainstRESTFixture(t, qualityWorkflowFixture{
			noReportDir: true,
			wantError:   "FVT_REPORT_DIR is required for the collection quality scenario",
		})
	})
	t.Run("category without domains", func(t *testing.T) {
		testQualityWorkflowAgainstRESTFixture(t, qualityWorkflowFixture{
			admissionState: api.OverallStatePending,
			categoryOnly:   true,
			wantError:      "generation proposal must include lowercase snake_case domains",
		})
	})
}

type qualityFixtureTransport func(*http.Request) (*http.Response, error)

func (f qualityFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func testQualityWorkflowAgainstRESTFixture(t *testing.T, fixture qualityWorkflowFixture) {
	t.Helper()
	const fixtureName, tenant = "EvalHub customer support quality", "fixture-tenant"
	const evaluationsPath = "/api/v1/evaluations"
	defaultThreshold := float32(0.75)
	var created, polled, cleanedUp, namedCollectionReads atomic.Int64
	pollStates := fixture.pollStates
	if len(pollStates) == 0 {
		pollStates = []api.OverallState{api.OverallStateCompleted}
	}
	providerBenchmarks := map[string]string{
		"deepeval": "summarization", "lm_evaluation_harness": "ifeval", "ruler": "qa-squad",
	}
	if fixture.unrated {
		providerBenchmarks["lm_evaluation_harness"] = "unrated"
	}
	generationResponse := func(id string, state api.OverallState) map[string]any {
		// The timing fields are absent on the RHOAI 3.7 EA1 response.
		status := api.CollectionGenerationStatus{State: state}
		if state == api.OverallStateFailed || (state == api.OverallStateCompleted && fixture.wrongError) {
			status.Error = &api.CollectionGenerationError{Code: "fixture_failure", Message: "fixture generation failed"}
		}
		response := map[string]any{
			"resource": api.Resource{ID: id, Tenant: api.Tenant(tenant)},
			"status":   status,
		}
		if state == api.OverallStateCompleted {
			benchmarkID := providerBenchmarks["lm_evaluation_harness"]
			collection := api.CollectionConfig{
				Name: fixtureName, Domains: []string{"instruction_and_output_reliability"}, Tags: []string{"formatting"},
				Benchmarks: []api.CollectionBenchmarkConfig{{
					Ref: api.Ref{ID: benchmarkID}, ProviderID: "lm_evaluation_harness",
				}},
			}
			if fixture.categoryOnly {
				collection.Category = "instruction_and_output_reliability"
				collection.Domains = nil
			}
			serialized, err := yaml.Marshal(collection)
			if err != nil {
				t.Errorf("marshal fixture collection: %v", err)
			}
			result := map[string]any{
				"actions":    []map[string]string{{"name": "finalize_proposal", "outcome": "success"}},
				"collection": collection,
				"yaml":       string(serialized),
				"rationale":  "Test instruction following",
				"explanation": api.CollectionGenerationExplanation{
					SelectedBenchmarks: []api.CollectionGenerationBenchmarkReason{{
						ProviderID: "lm_evaluation_harness", ID: benchmarkID, Reason: "Measures instruction following",
					}},
					RejectedBenchmarks: []api.CollectionGenerationBenchmarkReason{},
				},
			}
			if fixture.incomplete {
				delete(result, "yaml")
			}
			response["result"] = result
		}
		return response
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if fixture.noReportDir {
			t.Errorf("unexpected REST request with no report directory: %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Header.Get("X-Tenant") != tenant || req.Header.Get("X-User") != "test-user" ||
			req.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Errorf("request to %s lacked the fixture identity", req.URL.Path)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply := func(status int, value any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			if err := json.NewEncoder(w).Encode(value); err != nil {
				t.Errorf("write mock response: %v", err)
			}
		}
		path := req.URL.Path
		switch {
		case req.Method == http.MethodGet && strings.HasPrefix(path, evaluationsPath+"/providers/"):
			provider := strings.TrimPrefix(path, evaluationsPath+"/providers/")
			metrics := []string{"inst_level_strict_acc"}
			if fixture.drift && cleanedUp.Load() > 0 {
				metrics = append(metrics, "added_metric")
			}
			reply(http.StatusOK, api.ProviderResource{
				Resource: api.Resource{ID: provider},
				ProviderConfig: api.ProviderConfig{Benchmarks: []api.BenchmarkResource{{
					ID: providerBenchmarks[provider], Metrics: metrics,
					PrimaryScore: &api.PrimaryScore{Metric: "inst_level_strict_acc"},
					PassCriteria: &api.PassCriteria{Threshold: &defaultThreshold},
				}}},
			})
		case req.Method == http.MethodPost && path == collectionGenerationPath:
			var request api.CollectionGenerationRequest
			if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
				t.Errorf("decode generation POST: %v", err)
			}
			if request.CollectionName != fixtureName || request.MaxBenchmarks != maxBenchmarks ||
				request.ProviderFilter != "deepeval,lm_evaluation_harness,ruler" || request.Model.Name != "fixture-model" ||
				request.Model.Auth == nil || request.Model.Auth.SecretRef != "fixture-model-secret" {
				t.Errorf("unexpected generation request: %+v", request)
			}
			id := fmt.Sprintf("fixture-%d", created.Add(1))
			w.Header().Set("Location", collectionGenerationPath+"/"+id)
			response := generationResponse(id, fixture.admissionState)
			if fixture.wrongTenant {
				response["resource"] = api.Resource{ID: id, Tenant: "different-tenant"}
			}
			reply(http.StatusAccepted, response)
		case req.Method == http.MethodGet && strings.HasPrefix(path, collectionGenerationPath+"/"):
			id := strings.TrimPrefix(path, collectionGenerationPath+"/")
			index := int(polled.Add(1)) - 1
			if index >= len(pollStates) {
				t.Errorf("unexpected generation status read %d", index+1)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			reply(http.StatusOK, generationResponse(id, pollStates[index]))
		case req.Method == http.MethodGet && path == evaluationsPath+"/collections":
			if name := req.URL.Query().Get("name"); name != "" && name != fixtureName {
				t.Errorf("dry-run lookup queried wrong collection name: %s", req.URL.RawQuery)
			}
			collectionID := "existing-collection"
			if namedCollectionReads.Add(1) > 1 && fixture.dryRunChanged {
				collectionID = "created-collection"
			}
			reply(http.StatusOK, map[string]any{"total_count": 1, "items": []map[string]any{{
				"resource": map[string]string{"id": collectionID},
				"name":     fixtureName,
			}}})
		case req.Method == http.MethodGet && strings.HasPrefix(path, evaluationsPath+"/jobs/fixture-"):
			w.WriteHeader(http.StatusNotFound)
		case req.Method == http.MethodGet && path == evaluationsPath+"/jobs":
			reply(http.StatusOK, api.EvaluationJobResourceList{})
		case req.Method == http.MethodDelete && strings.HasPrefix(path, collectionGenerationPath+"/fixture-"):
			cleanedUp.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected fixture request %s %s", req.Method, path)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	t.Setenv("SERVER_URL", server.URL)
	t.Setenv("X_TENANT", tenant)
	t.Setenv("X_USER", "")
	if err := os.Unsetenv("X_USER"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AUTH_TOKEN", "fixture-token")
	t.Setenv("FVT_GENERATION_MODEL_NAME", "fixture-model")
	t.Setenv("FVT_GENERATION_MODEL_URL", "http://fixture-model.invalid/v1")
	t.Setenv("FVT_GENERATION_MODEL_SECRET_REF", "fixture-model-secret")
	t.Setenv("FVT_GENERATION_WAIT_DEADLINE", "5s")
	t.Setenv("FVT_GENERATION_WAIT_INTERVAL", "1ms")
	t.Setenv("FVT_CA_CERT_PATH", "")

	reportDir := t.TempDir()
	if fixture.noReportDir {
		t.Setenv("FVT_REPORT_DIR", "")
	} else {
		t.Setenv("FVT_REPORT_DIR", reportDir)
		if err := writeArtifact(reportDir, afterCatalogFile, "stale"); err != nil {
			t.Fatal(err)
		}
	}
	junitPath := filepath.Join(reportDir, "junit-collection-generation-quality.xml")
	baseURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := server.Client()
	transport := client.Transport
	client.Timeout = 5 * time.Second
	client.Transport = qualityFixtureTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodDelete {
			if deadline, ok := req.Context().Deadline(); !ok || time.Until(deadline) <= generation.RuntimeResourceCleanupTimeout {
				t.Error("generation cleanup deadline must exceed the server's runtime cleanup timeout")
			}
		}
		return transport.RoundTrip(req)
	})
	feature := &apiFeature{client: client, baseURL: baseURL}
	suite := godog.TestSuite{
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			initializeScenario(ctx, feature)
		},
		Options: &godog.Options{
			Paths:  []string{"collection_generation.feature"},
			Tags:   "@collection_quality",
			Format: "junit:" + junitPath,
			Strict: true,
		},
	}
	status := suite.Run()
	if (status != 0) != (fixture.wantError != "") {
		t.Fatalf("quality FVT exited with status %d, expected error %q", status, fixture.wantError)
	}
	if fixture.noReportDir {
		junit, err := os.ReadFile(junitPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(junit), fixture.wantError) {
			t.Fatalf("JUnit report omitted the configuration error %q", fixture.wantError)
		}
		return
	}
	if created.Load() != 1 || cleanedUp.Load() != 1 {
		t.Fatalf("want one created and cleaned-up generation, got %d and %d", created.Load(), cleanedUp.Load())
	}
	for _, artifact := range []string{
		"junit-collection-generation-quality.xml", promptFile, ratingsFile, catalogFile,
		proposalFile, scoresFile,
	} {
		info, err := os.Stat(filepath.Join(reportDir, artifact))
		if err != nil || info.Size() == 0 {
			t.Fatalf("missing or empty %s: %v", artifact, err)
		}
	}
	if fixture.drift {
		if _, err := os.Stat(filepath.Join(reportDir, afterCatalogFile)); err != nil {
			t.Fatal(err)
		}
	} else if _, err := os.Stat(filepath.Join(reportDir, afterCatalogFile)); !os.IsNotExist(err) {
		t.Fatalf("stale catalog snapshot was not removed: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(reportDir, scoresFile))
	if err != nil {
		t.Fatal(err)
	}
	var report runReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if fixture.drift {
		if report.CatalogDrift != fixture.wantError || report.Scores == nil {
			t.Fatalf("unexpected catalog drift summary: %+v", report)
		}
		return
	}
	if fixture.wantError != "" {
		data, err := os.ReadFile(filepath.Join(reportDir, proposalFile))
		if err != nil {
			t.Fatal(err)
		}
		var proposal proposalReport
		if err := json.Unmarshal(data, &proposal); err != nil {
			t.Fatal(err)
		}
		if proposal.GenerationID != "fixture-1" || !strings.Contains(proposal.Error, fixture.wantError) || report.Error != proposal.Error {
			t.Fatalf("unexpected proposal failure: ID %q, error %q", proposal.GenerationID, proposal.Error)
		}
		if fixture.unrated && (report.Scores == nil || report.Scores.OverallPercentage != nil || len(report.Scores.MissingBenchmarkRatings) != 1) {
			t.Fatalf("unexpected scores for an unrated benchmark: %+v", report.Scores)
		}
		if (fixture.wrongTenant || fixture.admissionState == "") && polled.Load() != 0 {
			t.Fatalf("polled a generation after rejecting its admission response")
		}
		return
	}
	if polled.Load() != int64(len(pollStates)) {
		t.Fatalf("want %d generation status reads, got %d", len(pollStates), polled.Load())
	}
	if namedCollectionReads.Load() != 2 {
		t.Fatalf("want named collection checks before and after generation, got %d reads", namedCollectionReads.Load())
	}
	if report.Scores == nil || report.Error != "" {
		t.Fatalf("unexpected summary: %+v", report)
	}
	assertScore(t, "coverage", report.Scores.Coverage, 0.25)
	assertScore(t, "validity with omitted metrics and thresholds", &report.Scores.Validity, 0.6)
}
