package collectiongenerationquality

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eval-hub/eval-hub/pkg/api"
)

func TestQualityWorkflowAgainstRESTFixture(t *testing.T) {
	for _, state := range []api.OverallState{api.OverallStatePending, api.OverallStateRunning, api.OverallStateCompleted} {
		t.Run(string(state), func(t *testing.T) {
			testQualityWorkflowAgainstRESTFixture(t, state)
		})
	}
}

func testQualityWorkflowAgainstRESTFixture(t *testing.T, admissionState api.OverallState) {
	t.Helper()
	const fixtureName, tenant = "EvalHub customer support quality", "fixture-tenant"
	defaultThreshold := float32(0.75)
	var created, polled, cleanedUp, namedCollectionReads atomic.Int64
	providerBenchmarks := map[string]string{
		"deepeval": "summarization", "lm_evaluation_harness": "ifeval", "ruler": "qa-squad",
	}
	generation := func(id string, state api.OverallState) map[string]any {
		// The timing fields are absent on the RHOAI 3.7 EA1 response.
		response := map[string]any{
			"resource": api.Resource{ID: id, Tenant: api.Tenant(tenant)},
			"status":   api.CollectionGenerationStatus{State: state},
		}
		if state == api.OverallStateCompleted {
			response["result"] = map[string]any{
				"actions": []map[string]string{{"name": "finalize_proposal", "outcome": "success"}},
				"collection": api.CollectionConfig{
					Name: fixtureName, Domains: []string{"instruction_and_output_reliability"}, Tags: []string{"formatting"},
					Benchmarks: []api.CollectionBenchmarkConfig{{
						Ref: api.Ref{ID: "ifeval"}, ProviderID: "lm_evaluation_harness",
					}},
				},
			}
		}
		return response
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Tenant") != tenant || req.Header.Get("Authorization") != "Bearer fixture-token" {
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
		case req.Method == http.MethodPost && path == generationPath:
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
			w.Header().Set("Location", generationPath+"/"+id)
			reply(http.StatusAccepted, generation(id, admissionState))
		case req.Method == http.MethodGet && strings.HasPrefix(path, generationPath+"/"):
			id := strings.TrimPrefix(path, generationPath+"/")
			polled.Add(1)
			reply(http.StatusOK, generation(id, api.OverallStateCompleted))
		case req.Method == http.MethodGet && path == evaluationsPath+"/collections":
			if req.URL.Query().Get("name") != fixtureName {
				t.Errorf("dry-run lookup queried wrong collection name: %s", req.URL.RawQuery)
			}
			namedCollectionReads.Add(1)
			reply(http.StatusOK, map[string]any{"total_count": 1, "items": []map[string]any{{
				"resource": map[string]string{"id": "existing-collection"},
				"name":     fixtureName,
			}}})
		case req.Method == http.MethodGet && strings.HasPrefix(path, evaluationsPath+"/jobs/fixture-"):
			w.WriteHeader(http.StatusNotFound)
		case req.Method == http.MethodDelete && strings.HasPrefix(path, generationPath+"/fixture-"):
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
	t.Setenv("AUTH_TOKEN", "fixture-token")
	t.Setenv("FVT_GENERATION_MODEL_NAME", "fixture-model")
	t.Setenv("FVT_GENERATION_MODEL_URL", "http://fixture-model.invalid/v1")
	t.Setenv("FVT_GENERATION_MODEL_SECRET_REF", "fixture-model-secret")
	t.Setenv("FVT_GENERATION_WAIT_DEADLINE", "5s")
	t.Setenv("FVT_GENERATION_WAIT_INTERVAL", "1ms")
	t.Setenv("FVT_CA_CERT_PATH", "")

	reportDir := t.TempDir()
	run, err := newQualityRun(reportDir)
	if err != nil {
		t.Fatal(err)
	}
	runQualitySuite(t, run)
	if created.Load() != 1 || cleanedUp.Load() != 1 {
		t.Fatalf("want one created and cleaned-up generation, got %d and %d", created.Load(), cleanedUp.Load())
	}
	if polled.Load() != 1 {
		t.Fatalf("want one generation status read, got %d", polled.Load())
	}
	if namedCollectionReads.Load() != 2 {
		t.Fatalf("want named collection checks before and after generation, got %d reads", namedCollectionReads.Load())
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
