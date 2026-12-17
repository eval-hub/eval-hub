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
)

type qualityWorkflowFixture struct {
	admissionState api.OverallState
	wrongTenant    bool
	categoryOnly   bool
	noReportDir    bool
	wantError      string
}

func TestQualityWorkflowAgainstRESTFixture(t *testing.T) {
	for _, state := range []api.OverallState{api.OverallStatePending, api.OverallStateRunning, api.OverallStateCompleted} {
		t.Run(string(state), func(t *testing.T) {
			testQualityWorkflowAgainstRESTFixture(t, qualityWorkflowFixture{admissionState: state})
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
	providerBenchmarks := map[string]string{
		"deepeval": "summarization", "lm_evaluation_harness": "ifeval", "ruler": "qa-squad",
	}
	generationResponse := func(id string, state api.OverallState) map[string]any {
		// The timing fields are absent on the RHOAI 3.7 EA1 response.
		response := map[string]any{
			"resource": api.Resource{ID: id, Tenant: api.Tenant(tenant)},
			"status":   api.CollectionGenerationStatus{State: state},
		}
		if state == api.OverallStateCompleted {
			collection := api.CollectionConfig{
				Name: fixtureName, Domains: []string{"instruction_and_output_reliability"}, Tags: []string{"formatting"},
				Benchmarks: []api.CollectionBenchmarkConfig{{
					Ref: api.Ref{ID: "ifeval"}, ProviderID: "lm_evaluation_harness",
				}},
			}
			if fixture.categoryOnly {
				collection.Category = "instruction_and_output_reliability"
				collection.Domains = nil
			}
			response["result"] = map[string]any{
				"actions":    []map[string]string{{"name": "finalize_proposal", "outcome": "success"}},
				"collection": collection,
			}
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
			reply(http.StatusOK, api.ProviderResource{
				Resource: api.Resource{ID: provider},
				ProviderConfig: api.ProviderConfig{Benchmarks: []api.BenchmarkResource{{
					ID: providerBenchmarks[provider], Metrics: []string{"inst_level_strict_acc"},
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
			polled.Add(1)
			reply(http.StatusOK, generationResponse(id, api.OverallStateCompleted))
		case req.Method == http.MethodGet && path == evaluationsPath+"/collections":
			if name := req.URL.Query().Get("name"); name != "" && name != fixtureName {
				t.Errorf("dry-run lookup queried wrong collection name: %s", req.URL.RawQuery)
			}
			namedCollectionReads.Add(1)
			reply(http.StatusOK, map[string]any{"total_count": 1, "items": []map[string]any{{
				"resource": map[string]string{"id": "existing-collection"},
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
		"proposal-01.json", "scores.json",
	} {
		info, err := os.Stat(filepath.Join(reportDir, artifact))
		if err != nil || info.Size() == 0 {
			t.Fatalf("missing or empty %s: %v", artifact, err)
		}
	}
	if fixture.wantError != "" {
		data, err := os.ReadFile(filepath.Join(reportDir, "proposal-01.json"))
		if err != nil {
			t.Fatal(err)
		}
		var report attemptReport
		if err := json.Unmarshal(data, &report); err != nil {
			t.Fatal(err)
		}
		if report.GenerationID != "fixture-1" || !strings.Contains(report.Error, fixture.wantError) {
			t.Fatalf("unexpected proposal failure: ID %q, error %q", report.GenerationID, report.Error)
		}
		if (fixture.wrongTenant || fixture.admissionState == "") && polled.Load() != 0 {
			t.Fatalf("polled a generation after rejecting its admission response")
		}
		return
	}
	if polled.Load() != 1 {
		t.Fatalf("want one generation status read, got %d", polled.Load())
	}
	if namedCollectionReads.Load() != 2 {
		t.Fatalf("want named collection checks before and after generation, got %d reads", namedCollectionReads.Load())
	}
	data, err := os.ReadFile(filepath.Join(reportDir, "scores.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report runReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	coverage := report.Scores["coverage"]
	if report.Attempts != 1 || report.Failures != 0 || report.Unscorable != 0 || coverage.Count != 1 {
		t.Fatalf("unexpected summary: %+v", report)
	}
	assertScore(t, "coverage mean", &coverage.Mean, 0.25)
	validity := report.Scores["validity"]
	assertScore(t, "validity mean with omitted metrics and thresholds", &validity.Mean, 0.6)
}
