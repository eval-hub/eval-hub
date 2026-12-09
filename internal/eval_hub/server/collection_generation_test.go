package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/agent/loop"
	"github.com/eval-hub/eval-hub/internal/eval_hub/abstractions"
	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/eval_hub/generation"
	"github.com/eval-hub/eval-hub/internal/eval_hub/messages"
	"github.com/eval-hub/eval-hub/internal/eval_hub/serviceerrors"
	"github.com/eval-hub/eval-hub/internal/eval_hub/storage"
	"github.com/eval-hub/eval-hub/internal/eval_hub/workloads"
	"github.com/eval-hub/eval-hub/internal/testhelpers"
	"github.com/eval-hub/eval-hub/internal/testhelpers/guardrailstest"
	"github.com/eval-hub/eval-hub/pkg/api"
	"github.com/google/uuid"
	"sigs.k8s.io/yaml"
)

const generationRoute = "/api/v1/evaluations/collections/generation"
const evaluationRoute = "/api/v1/evaluations/jobs"
const generationFixtureBenchmarkURL = "https://catalog.example.invalid/inspect/safety"
const validGenerationRequest = `{
  "evaluation_goal":"  Evaluate text model safety  ",
  "collection_name":"  Safety checks  ",
  "collection_description":"  Evaluate safety.  ",
  "provider_filter":" inspect , another-provider ",
  "model":{"name":"generator","url":"https://generator.example/v1","auth":{"secret_ref":"generator-credentials"}}
}`

type generationRESTTestRuntime struct {
	abstractions.Runtime
	supported       bool
	job             *api.EvaluationJobResource
	store           abstractions.RuntimeStorage
	launches        int
	deletes         int
	secretValidator func(string, string) error
	launchError     error
	cleanup         func() error
}

func (r *generationRESTTestRuntime) WithLogger(*slog.Logger) abstractions.Runtime     { return r }
func (r *generationRESTTestRuntime) WithContext(context.Context) abstractions.Runtime { return r }
func (r *generationRESTTestRuntime) SupportsCollectionGeneration() bool               { return r.supported }
func (r *generationRESTTestRuntime) ValidateModelSecret(_ context.Context, tenant, name string) error {
	if r.secretValidator != nil {
		return r.secretValidator(tenant, name)
	}
	return nil
}
func (r *generationRESTTestRuntime) RunEvaluationJob(job *api.EvaluationJobResource, _ []api.EvaluationBenchmarkConfig, store abstractions.RuntimeStorage) error {
	r.job, r.store = job, store
	r.launches++
	return r.launchError
}
func (r *generationRESTTestRuntime) DeleteEvaluationJobResources(_ *api.EvaluationJobResource) error {
	r.deletes++
	if r.cleanup != nil {
		return r.cleanup()
	}
	return nil
}

type generationRESTTestStore struct {
	abstractions.Storage
	db *sql.DB
}

func generationRESTServer(t *testing.T, image string, runtime *generationRESTTestRuntime, settings *config.GenerationGuardrailsConfig) (http.Handler, generationRESTTestStore, *bytes.Buffer) {
	t.Helper()
	logs := new(bytes.Buffer)
	logger := slog.New(slog.NewTextHandler(logs, nil))
	providers := map[string]api.ProviderResource{
		"inspect": {
			Resource: api.Resource{ID: "inspect", Owner: "system"},
			ProviderConfig: api.ProviderConfig{
				Name: "Inspect",
				Benchmarks: []api.BenchmarkResource{{
					ID: "safety", Name: "Safety", URL: generationFixtureBenchmarkURL,
					Domains: []string{"trustworthiness"}, Metrics: []string{"accuracy"},
				}},
			},
		},
	}
	url := "file:" + uuid.NewString() + "?mode=memory&cache=shared"
	db := map[string]any{"driver": "sqlite", "url": url}
	store, err := storage.NewStorage(&db, nil, providers, false, false, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	conn, err := sql.Open("sqlite", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	cfg := &config.Config{
		Service:    &config.ServiceConfig{},
		Generation: &config.GenerationConfig{RunnerImage: image, Guardrails: settings},
	}
	srv, err := NewServer(logger, cfg, store, testhelpers.NewValidator(t), runtime, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := srv.SetupRoutes()
	if err != nil {
		t.Fatal(err)
	}
	return handler, generationRESTTestStore{Storage: store.WithTenant("team-a").WithOwner("user-a"), db: conn}, logs
}

func generationRequest(handler http.Handler, method, path, body, tenant, user string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set(TenantHeader, tenant)
	req.Header.Set(UserHeader, user)
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	return response
}

func generationRequestInTenant(handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	return generationRequest(handler, method, path, body, "team-a", "user-a")
}

func requireGenerationStatus(t *testing.T, response *httptest.ResponseRecorder, want int) {
	t.Helper()
	if response.Code != want {
		t.Fatalf("status = %d, want %d, response: %s", response.Code, want, response.Body.String())
	}
}

func requireGenerationError(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	requireGenerationStatus(t, response, status)
	var got api.Error
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || got.MessageCode != code || got.Trace == "" {
		t.Fatalf("unexpected error response: %s, decode: %v", response.Body.String(), err)
	}
}

func decodeGeneration(t *testing.T, response *httptest.ResponseRecorder, status int) api.CollectionGenerationResource {
	t.Helper()
	requireGenerationStatus(t, response, status)
	if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("X-EvalHub-Mock") != "" {
		t.Fatalf("unexpected response headers: %v", response.Header())
	}
	var resource api.CollectionGenerationResource
	decoder := json.NewDecoder(bytes.NewReader(response.Body.Bytes()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&resource); err != nil {
		t.Fatal(err)
	}
	return resource
}

func requireJobCount(t *testing.T, store generationRESTTestStore, expected int) {
	t.Helper()
	var count int
	err := store.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM evaluations WHERE workload_type = ?", workloads.CollectionGeneration).Scan(&count)
	if err != nil || count != expected {
		t.Fatalf("expected %d generation rows, got %d, error: %v", expected, count, err)
	}
}

func TestCollectionGenerationAdmissionAndRoutes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		image     string
		supported bool
		settings  *config.GenerationGuardrailsConfig
	}{
		{"guardrails absent", "runner:v1", true, nil},
		{"guardrails invalid", "runner:v1", true, &config.GenerationGuardrailsConfig{Endpoint: "https://external.example"}},
		{"missing runner image", "", true, guardrailstest.Settings()},
		{"unsupported runtime", "runner:v1", false, guardrailstest.Settings()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime := &generationRESTTestRuntime{supported: tc.supported}
			handler, store, _ := generationRESTServer(t, tc.image, runtime, tc.settings)
			for _, path := range []string{generationRoute, generationRoute + "?mock=true"} {
				response := generationRequestInTenant(handler, http.MethodPost, path, validGenerationRequest)
				requireGenerationError(t, response, http.StatusServiceUnavailable, "collection_generation_not_configured")
			}
			requireJobCount(t, store, 0)
			if runtime.launches != 0 {
				t.Fatal("an unconfigured deployment launched a worker")
			}
		})
	}

	runtime := &generationRESTTestRuntime{supported: true}
	handler, store, logs := generationRESTServer(t, "runner:v1", runtime, nil)
	for _, request := range []string{
		`{"evaluation_goal":"goal"}`,
		strings.Replace(validGenerationRequest, " inspect , another-provider ", "  ", 1),
		strings.Replace(validGenerationRequest, " inspect , another-provider ", "inspect, ,another-provider", 1),
		strings.Replace(validGenerationRequest, "https://generator.example/v1", "https://generator.example/v1?api-key=private-value", 1),
		strings.Replace(validGenerationRequest, "collection_name", "private-value", 1),
	} {
		response := generationRequestInTenant(handler, http.MethodPost, generationRoute, request)
		requireGenerationError(t, response, http.StatusBadRequest, "request_validation_failed")
		if strings.Contains(response.Body.String(), "private-value") {
			t.Fatal("request content escaped into the error response")
		}
	}
	tooLarge := strings.Repeat(" ", int(config.DefaultMaxRequestBodyBytes)+1)
	requireGenerationError(t, generationRequestInTenant(handler, http.MethodPost, generationRoute, tooLarge), 413, "request_body_too_large")
	if strings.Contains(logs.String(), "private-value") {
		t.Fatal("request content escaped into logs")
	}
	requireJobCount(t, store, 0)

	requireGenerationError(t, generationRequest(handler, http.MethodPost, generationRoute, validGenerationRequest, "", "user-a"), 400, "missing_tenant_header")
	requireGenerationError(t, generationRequest(handler, http.MethodPost, generationRoute, validGenerationRequest, "team-a", ""), 400, "missing_user_header")
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, generationRoute},
		{http.MethodPost, generationRoute + "/id"},
		{http.MethodPost, generationRoute + "/clones"},
		{http.MethodPut, generationRoute + "/id"},
		{http.MethodGet, "/api/v1/evaluations/collections/custom/clones"},
	} {
		requireGenerationError(t, generationRequestInTenant(handler, tc.method, tc.path, ""), 405, "method_not_allowed")
	}
	for _, suffix := range []string{"/models", "/550e8400-e29b-41d4-a716-446655440099?mock=complete"} {
		requireGenerationError(t, generationRequestInTenant(handler, http.MethodGet, generationRoute+suffix, ""), 404, "resource_not_found")
	}
	requireGenerationStatus(t, generationRequestInTenant(handler, http.MethodPost, "/api/v1/evaluations/collections/unknown/unknown", ""), 404)
}

func TestCollectionGenerationSecretErrorsAndLaunchFailure(t *testing.T) {
	t.Parallel()

	runtime := &generationRESTTestRuntime{supported: true}
	handler, store, logs := generationRESTServer(t, "runner:v1", runtime, guardrailstest.Settings())
	runtime.secretValidator = func(_, _ string) error {
		return errors.New("unexpected Secret lookup")
	}
	malformed := strings.Replace(validGenerationRequest, "generator-credentials", "other-namespace/private-value", 1)
	response := generationRequestInTenant(handler, http.MethodPost, generationRoute, malformed)
	requireGenerationError(t, response, http.StatusBadRequest, "request_validation_failed")
	if strings.Contains(response.Body.String(), "private-value") {
		t.Fatal("invalid Secret reference escaped into the error response")
	}
	requireJobCount(t, store, 0)
	for _, tc := range []struct {
		code   *messages.MessageCode
		params []any
	}{
		{messages.RequestValidationFailed, []any{"Error", "private-value"}},
		{messages.GenerationModelSecretAccessDenied, nil},
		{messages.GenerationModelSecretLookupUnavailable, nil},
	} {
		runtime.secretValidator = func(tenant, name string) error {
			if tenant != "team-a" || name != "generator-credentials" {
				t.Fatalf("Secret lookup used %q/%q", tenant, name)
			}
			return serviceerrors.NewServiceError(tc.code, tc.params...).WithCause(errors.New("private-value"))
		}
		requireGenerationError(t, generationRequestInTenant(handler, http.MethodPost, generationRoute, validGenerationRequest), tc.code.GetStatusCode(), tc.code.GetCode())
		requireJobCount(t, store, 0)
		if runtime.launches != 0 {
			t.Fatal("worker started after invalid Secret")
		}
	}
	runtime.secretValidator = nil
	runtime.launchError = errors.New("private-value")
	response = generationRequestInTenant(handler, http.MethodPost, generationRoute, validGenerationRequest)
	admitted := decodeGeneration(t, response, 202)
	location := response.Header().Get("Location")
	if location != generationRoute+"/"+admitted.Resource.ID {
		t.Fatalf("wrong Location: %q", location)
	}
	failed := decodeGeneration(t, generationRequestInTenant(handler, http.MethodGet, location, ""), 200)
	if failed.Status.State != api.OverallStateFailed || failed.Status.Error == nil || failed.Status.Error.Code != "launch_failed" || failed.Result != nil {
		t.Fatalf("launch failure was not retained: %+v", failed)
	}
	requireJobCount(t, store, 1)
	if strings.Contains(logs.String(), "private-value") || strings.Contains(response.Body.String(), "private-value") {
		t.Fatal("underlying error escaped")
	}
}

func TestCollectionGenerationRejectsOversizedSnapshot(t *testing.T) {
	t.Parallel()

	runtime := &generationRESTTestRuntime{supported: true}
	handler, store, _ := generationRESTServer(t, "runner:v1", runtime, guardrailstest.Settings())
	request := strings.Replace(validGenerationRequest, "Safety checks", strings.Repeat("x", 64*1024), 1)
	response := generationRequestInTenant(handler, http.MethodPost, generationRoute, request)
	requireGenerationError(t, response, http.StatusBadRequest, "request_validation_failed")
	requireJobCount(t, store, 0)
	if runtime.launches != 0 {
		t.Fatal("worker started for an oversized generation request")
	}
}

func generationStatusEvent(status api.State) *api.StatusEvent {
	return &api.StatusEvent{BenchmarkStatusEvent: &api.BenchmarkStatusEvent{
		ID: generation.BenchmarkID, ProviderID: generation.ProviderID, BenchmarkIndex: 0, Status: status,
	}}
}

func completedGenerationEvent(t *testing.T, request api.CollectionGenerationRequest, withRequirements bool) (*api.StatusEvent, api.CollectionGenerationResult) {
	t.Helper()
	threshold := float32(0.75)
	collection := api.CollectionConfig{
		Name: request.CollectionName, Description: request.CollectionDescription,
		Domains: []string{"trustworthiness"},
		Benchmarks: []api.CollectionBenchmarkConfig{{
			Ref: api.Ref{ID: "safety"}, ProviderID: "inspect",
			Weight:       2,
			PrimaryScore: &api.PrimaryScore{Metric: "accuracy"},
			PassCriteria: &api.PassCriteria{Threshold: &threshold},
			Parameters:   map[string]any{"judge_model": "", "num_examples": float64(10)},
		}},
	}
	serialized, err := yaml.Marshal(collection)
	if err != nil {
		t.Fatal(err)
	}
	result := api.CollectionGenerationResult{
		Collection: collection, YAML: string(serialized), Rationale: "Select a judge before running the benchmark.",
		Explanation: api.CollectionGenerationExplanation{
			SelectedBenchmarks: []api.CollectionGenerationBenchmarkReason{{ID: "safety", ProviderID: "inspect", Reason: "Measures safety."}},
			RejectedBenchmarks: []api.CollectionGenerationBenchmarkReason{},
		},
		Actions: []api.CollectionGenerationAction{},
	}
	if withRequirements {
		for _, parameter := range []string{"judge_model", "tokenizer_path"} {
			requirement := api.CollectionGenerationRuntimeRequirement{
				ID: "safety", ProviderID: "inspect", Kind: api.GenerationRequirementModelDependency,
				Action: api.GenerationRequirementVerify, Parameter: parameter,
			}
			if parameter == "judge_model" {
				requirement.Action = api.GenerationRequirementConfigure
			}
			requirement.Message = generation.RuntimeRequirementMessage(requirement)
			result.Explanation.UnresolvedRequirements = append(result.Explanation.UnresolvedRequirements, requirement)
		}
	}
	event := generationStatusEvent(api.StateCompleted)
	event.BenchmarkStatusEvent.AdditionalInfo = map[string]any{"collection_generation_result": result}
	return event, result
}

func sendGenerationEvent(t *testing.T, runtime *generationRESTTestRuntime, event *api.StatusEvent) {
	t.Helper()
	if err := runtime.store.UpdateEvaluationJob(runtime.job.Resource.ID, event); err != nil {
		t.Fatal(err)
	}
}

func TestCollectionGenerationLifecycle(t *testing.T) {
	t.Parallel()

	for _, withRequirements := range []bool{true, false} {
		name := "legacy result"
		if withRequirements {
			name = "structured requirements"
		}
		t.Run(name, func(t *testing.T) {
			settings := guardrailstest.Settings()
			runtime := &generationRESTTestRuntime{supported: true}
			handler, store, _ := generationRESTServer(t, "runner:v1", runtime, settings)
			created := generationRequestInTenant(handler, http.MethodPost, generationRoute, validGenerationRequest)
			pending := decodeGeneration(t, created, 202)
			location := created.Header().Get("Location")
			if location != generationRoute+"/"+pending.Resource.ID || pending.Status.State != api.OverallStatePending ||
				pending.Result != nil || pending.Resource.Owner != "user-a" || pending.Resource.Tenant != "team-a" || runtime.launches != 1 {
				t.Fatalf("unexpected admission: %+v, Location %q", pending, location)
			}
			if req := pending.Request; req.EvaluationGoal != "Evaluate text model safety" || req.CollectionName != "Safety checks" ||
				req.CollectionDescription != "Evaluate safety." || req.ProviderFilter != "inspect,another-provider" ||
				req.MaxBenchmarks != 12 || req.GenerationEffort != "standard" || req.Strictness != "moderate" ||
				req.Model.Name != "generator" || req.Model.URL != "https://generator.example/v1" ||
				req.Model.Auth == nil || req.Model.Auth.SecretRef != "generator-credentials" {
				t.Fatalf("unexpected normalized request: %+v", req)
			}
			requireJobCount(t, store, 1)

			settings.Endpoint = ""
			for _, method := range []string{http.MethodGet, http.MethodDelete} {
				requireGenerationError(t, generationRequest(handler, method, location, "", "team-b", "user-a"), 404, "resource_not_found")
				requireGenerationError(t, generationRequestInTenant(handler, method, evaluationRoute+"/"+pending.Resource.ID, ""), 404, "resource_not_found")
			}
			if runtime.deletes != 0 {
				t.Fatal("invisible generation job reached cleanup")
			}
			list := generationRequestInTenant(handler, http.MethodGet, evaluationRoute, "")
			requireGenerationStatus(t, list, 200)
			if strings.Contains(list.Body.String(), pending.Resource.ID) {
				t.Fatal("ordinary evaluation list includes generation")
			}

			runningEvent := generationStatusEvent(api.StateRunning)
			runningEvent.BenchmarkStatusEvent.CollectionGenerationProgress = &api.CollectionGenerationProgressEvent{
				Sequence: 1, Phase: "catalog_discovery", LastCompletedAction: "search_benchmarks",
			}
			sendGenerationEvent(t, runtime, runningEvent)
			running := decodeGeneration(t, generationRequest(handler, http.MethodGet, location, "", "team-a", "user-b"), 200)
			progress := running.Status.Progress
			if running.Status.State != api.OverallStateRunning || progress == nil ||
				progress.Phase != "catalog_discovery" || progress.UpdatedAt.IsZero() ||
				progress.LastCompletedAction == nil || progress.LastCompletedAction.Name != "search_benchmarks" ||
				!progress.LastCompletedAction.CompletedAt.Equal(progress.UpdatedAt) || running.Result != nil {
				t.Fatalf("unexpected running result: %+v", running)
			}

			event, expected := completedGenerationEvent(t, pending.Request, withRequirements)
			sendGenerationEvent(t, runtime, event)
			response := generationRequestInTenant(handler, http.MethodGet, location, "")
			completed := decodeGeneration(t, response, 200)
			if completed.Status.State != api.OverallStateCompleted || completed.Status.Progress != nil || completed.Status.Error != nil ||
				completed.Resource.Owner != "user-a" || !reflect.DeepEqual(completed.Request, pending.Request) ||
				completed.Result == nil || !reflect.DeepEqual(*completed.Result, expected) {
				t.Fatalf("unexpected completed resource: %s", response.Body.String())
			}
			if strings.Contains(response.Body.String(), `"unresolved_requirements"`) != withRequirements {
				t.Fatalf("wrong requirements encoding: %s", response.Body.String())
			}
			collections, err := store.GetCollections(&abstractions.QueryFilter{Limit: 20})
			if err != nil || collections.TotalCount != 0 {
				t.Fatalf("generation changed the collection catalog: %+v, %v", collections, err)
			}
			payload, err := json.Marshal(completed.Result.Collection)
			if err != nil {
				t.Fatal(err)
			}
			collectionResponse := generationRequestInTenant(handler, http.MethodPost, "/api/v1/evaluations/collections", string(payload))
			requireGenerationStatus(t, collectionResponse, 201)
			var collection api.CollectionResource
			if err := json.Unmarshal(collectionResponse.Body.Bytes(), &collection); err != nil || collection.Resource.ID == "" {
				t.Fatalf("postable collection failed: %s", collectionResponse.Body.String())
			}
			wantBenchmark := expected.Collection.Benchmarks[0]
			wantBenchmark.URL = generationFixtureBenchmarkURL
			wantBenchmarks := []api.CollectionBenchmarkConfig{wantBenchmark}
			if !reflect.DeepEqual(collection.Benchmarks, wantBenchmarks) {
				t.Fatalf("collection POST changed proposal benchmarks: %s", collectionResponse.Body.String())
			}
			collectionPath := "/api/v1/evaluations/collections/" + collection.Resource.ID
			requireGenerationStatus(t, generationRequestInTenant(handler, http.MethodPost, collectionPath+"/clones", `{"name":"Copy of safety checks"}`), 201)

			deleted := generationRequest(handler, http.MethodDelete, location, "", "team-a", "user-b")
			requireGenerationStatus(t, deleted, 204)
			if deleted.Body.Len() != 0 || runtime.deletes != 1 {
				t.Fatalf("unexpected cleanup: %s, deletes = %d", deleted.Body.String(), runtime.deletes)
			}
			for _, method := range []string{http.MethodGet, http.MethodDelete} {
				requireGenerationError(t, generationRequestInTenant(handler, method, location, ""), 404, "resource_not_found")
			}
			readBack := generationRequestInTenant(handler, http.MethodGet, collectionPath, "")
			requireGenerationStatus(t, readBack, 200)
			var saved api.CollectionResource
			if err := json.Unmarshal(readBack.Body.Bytes(), &saved); err != nil || !reflect.DeepEqual(saved.Benchmarks, wantBenchmarks) {
				t.Fatalf("collection GET changed proposal benchmarks: %s, decode: %v", readBack.Body.String(), err)
			}
		})
	}
}

func TestCollectionGenerationFailuresAndCleanupRetry(t *testing.T) {
	t.Parallel()

	runtime := &generationRESTTestRuntime{supported: true}
	handler, store, logs := generationRESTServer(t, "runner:v1", runtime, guardrailstest.Settings())
	for _, tc := range []struct{ code, category string }{
		{"no_relevant_benchmarks", ""},
		{"model_failed", ""},
		{"tool_failed", ""},
		{"timeout", ""},
		{"guardrails_rejected", "topic_relevance"},
		{"guardrails_rejected", "unsupported_language"},
		{"guardrails_rejected", "unsafe_output"},
		{"guardrails_unavailable", ""},
	} {
		t.Run(tc.code, func(t *testing.T) {
			response := generationRequestInTenant(handler, http.MethodPost, generationRoute, validGenerationRequest)
			decodeGeneration(t, response, 202)
			location := response.Header().Get("Location")
			failure, err := generation.SafeFailure(tc.code, tc.category)
			if err != nil {
				t.Fatal(err)
			}
			const privateDetail = "private worker failure detail"
			workerFailure := failure
			workerFailure.Message = privateDetail
			event := generationStatusEvent(api.StateFailed)
			event.BenchmarkStatusEvent.AdditionalInfo = map[string]any{"collection_generation_error": workerFailure}
			sendGenerationEvent(t, runtime, event)
			for range 2 {
				poll := generationRequestInTenant(handler, http.MethodGet, location, "")
				resource := decodeGeneration(t, poll, 200)
				if resource.Status.State != api.OverallStateFailed || resource.Result != nil ||
					resource.Status.Error == nil || *resource.Status.Error != failure ||
					strings.Contains(poll.Body.String(), privateDetail) {
					t.Fatalf("unexpected terminal failure: %s", poll.Body.String())
				}
			}
			requireGenerationStatus(t, generationRequestInTenant(handler, http.MethodDelete, location, ""), 204)
		})
	}

	response := generationRequestInTenant(handler, http.MethodPost, generationRoute, validGenerationRequest)
	admitted := decodeGeneration(t, response, 202)
	location := response.Header().Get("Location")
	sendGenerationEvent(t, runtime, generationStatusEvent(api.StateRunning))
	late, _ := completedGenerationEvent(t, admitted.Request, true)
	runtime.cleanup = func() error {
		// This callback arrives after DELETE has atomically claimed cancellation.
		_ = runtime.store.UpdateEvaluationJob(runtime.job.Resource.ID, late)
		return errors.New("private-cleanup-detail")
	}
	failedDelete := generationRequestInTenant(handler, http.MethodDelete, location, "")
	requireGenerationError(t, failedDelete, 500, "internal_server_error")
	if strings.Contains(failedDelete.Body.String(), "private-cleanup-detail") || strings.Contains(logs.String(), "private-cleanup-detail") {
		t.Fatal("cleanup cause escaped")
	}
	cancelled := decodeGeneration(t, generationRequestInTenant(handler, http.MethodGet, location, ""), 200)
	if cancelled.Status.State != api.OverallStateCancelled || cancelled.Result != nil {
		t.Fatalf("cleanup lost retained cancellation: %+v", cancelled)
	}
	requireJobCount(t, store, 1)
	runtime.cleanup = nil
	requireGenerationStatus(t, generationRequestInTenant(handler, http.MethodDelete, location, ""), 204)
	_ = runtime.store.UpdateEvaluationJob(runtime.job.Resource.ID, late)
	requireGenerationError(t, generationRequestInTenant(handler, http.MethodGet, location, ""), 404, "resource_not_found")
	requireJobCount(t, store, 0)
}

func TestCollectionGenerationPollAndDeleteHideOtherWorkloadsAndExpiredJobs(t *testing.T) {
	t.Parallel()

	runtime := &generationRESTTestRuntime{supported: true}
	handler, store, _ := generationRESTServer(t, "runner:v1", runtime, nil)
	ordinary := &api.EvaluationJobResource{
		Resource:            api.EvaluationResource{Resource: api.Resource{ID: uuid.NewString(), Tenant: "team-a", Owner: "user-a", CreatedAt: time.Now()}},
		EvaluationJobConfig: api.EvaluationJobConfig{Name: "Ordinary evaluation"},
		Status:              &api.EvaluationJobStatus{EvaluationJobState: api.EvaluationJobState{State: api.OverallStatePending}},
	}
	if err := store.CreateEvaluationJob(ordinary); err != nil {
		t.Fatal(err)
	}
	request := api.CollectionGenerationRequest{
		EvaluationGoal: "Evaluate safety",
		Model:          api.ModelRef{Name: "generator", URL: "https://generator.example/v1"},
	}
	expired, err := generation.NewJob(uuid.NewString(), "team-a", "user-a", request, "runner:v1", loop.DefaultPresets()[loop.EffortStandard], "", time.Hour, time.Now().Add(-2*time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	scoped := store.WithWorkloadType(workloads.CollectionGeneration)
	if err := scoped.CreateEvaluationJob(expired); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(),
		"UPDATE evaluations SET expires_at = ? WHERE id = ?", "2020-01-01T00:00:00Z", expired.Resource.ID); err != nil {
		t.Fatal(err)
	}
	requireJobCount(t, store, 1)
	for _, id := range []string{ordinary.Resource.ID, expired.Resource.ID, uuid.NewString()} {
		for _, method := range []string{http.MethodGet, http.MethodDelete} {
			requireGenerationError(t, generationRequestInTenant(handler, method, generationRoute+"/"+id, ""), 404, "resource_not_found")
		}
	}
	if runtime.deletes != 0 {
		t.Fatal("cleanup reached an invisible workload")
	}
}
