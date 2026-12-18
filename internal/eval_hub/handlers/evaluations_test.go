package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/abstractions"
	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/eval_hub/constants"
	"github.com/eval-hub/eval-hub/internal/eval_hub/executioncontext"
	"github.com/eval-hub/eval-hub/internal/eval_hub/handlers"
	"github.com/eval-hub/eval-hub/internal/eval_hub/messages"
	"github.com/eval-hub/eval-hub/internal/eval_hub/server"
	"github.com/eval-hub/eval-hub/internal/eval_hub/serviceerrors"
	"github.com/eval-hub/eval-hub/internal/eval_hub/workloads"
	"github.com/eval-hub/eval-hub/internal/testhelpers"
	"github.com/eval-hub/eval-hub/pkg/api"
)

type bodyRequest struct {
	*MockRequest
	body    []byte
	bodyErr error
}

func (r *bodyRequest) BodyAsBytes() ([]byte, error) {
	if r.bodyErr != nil {
		return nil, r.bodyErr
	}
	return r.body, nil
}

type fakeStorage struct {
	abstractions.Storage
	workloadType        workloads.Type
	lastStatusID        string
	lastStatus          api.OverallState
	job                 *api.EvaluationJobResource
	getJobErr           error
	deleteID            string
	providerConfigs     map[string]api.ProviderResource
	collectionConfigs   map[string]api.CollectionResource
	updateResolvedSHAFn func(id string, benchmarkIndex int, sha string) error
}

func (f *fakeStorage) clone() *fakeStorage {
	return &fakeStorage{
		Storage:             f.Storage,
		workloadType:        f.workloadType,
		lastStatusID:        f.lastStatusID,
		lastStatus:          f.lastStatus,
		job:                 f.job,
		getJobErr:           f.getJobErr,
		deleteID:            f.deleteID,
		providerConfigs:     f.providerConfigs,
		collectionConfigs:   f.collectionConfigs,
		updateResolvedSHAFn: f.updateResolvedSHAFn,
	}
}

func (f *fakeStorage) WithLogger(_ *slog.Logger) abstractions.Storage     { return f.clone() }
func (f *fakeStorage) WithContext(_ context.Context) abstractions.Storage { return f.clone() }
func (f *fakeStorage) WithWorkloadType(workloadType workloads.Type) abstractions.Storage {
	clone := f.clone()
	clone.workloadType = workloadType
	return clone
}
func (f *fakeStorage) WithTenant(_ api.Tenant) abstractions.Storage { return f.clone() }
func (f *fakeStorage) WithOwner(_ api.User) abstractions.Storage    { return f.clone() }

func (f *fakeStorage) CreateEvaluationJob(_ *api.EvaluationJobResource) error {
	return nil
}

func (f *fakeStorage) UpdateEvaluationJobStatus(id string, state api.OverallState, message *api.MessageInfo) error {
	_, err := f.UpdateEvaluationJobStatusWithOutcome(id, state, message)
	return err
}

func (f *fakeStorage) UpdateEvaluationJobStatusWithOutcome(id string, state api.OverallState, _ *api.MessageInfo) (abstractions.EvaluationJobUpdateOutcome, error) {
	f.lastStatusID = id
	f.lastStatus = state
	var previousState api.OverallState
	if f.job != nil && f.job.Status != nil {
		previousState = f.job.Status.State
	}
	return abstractions.EvaluationJobUpdateOutcome{PreviousState: previousState, NewState: state}, nil
}

func (f *fakeStorage) GetEvaluationJob(id string) (*api.EvaluationJobResource, error) {
	if f.getJobErr != nil {
		return nil, f.getJobErr
	}
	if f.workloadType != "" && (f.job == nil || workloads.TypeForJob(&f.job.EvaluationJobConfig) != f.workloadType) {
		return nil, serviceerrors.NewServiceError(messages.ResourceNotFound, "Type", "evaluation job", "ResourceId", id)
	}
	return f.job, nil
}

func (f *fakeStorage) GetEvaluationJobs(_ *abstractions.QueryFilter) (*abstractions.QueryResults[api.EvaluationJobResource], error) {
	return &abstractions.QueryResults[api.EvaluationJobResource]{Items: []api.EvaluationJobResource{}, TotalCount: 0}, nil
}

func (f *fakeStorage) UpdateEvaluationJob(_ string, _ *api.StatusEvent) error {
	return nil
}

func (f *fakeStorage) UpdateEvaluationJobWithOutcome(_ string, _ *api.StatusEvent) (abstractions.EvaluationJobUpdateOutcome, error) {
	state := api.OverallStatePending
	if f.job != nil && f.job.Status != nil {
		state = f.job.Status.State
	}
	return abstractions.EvaluationJobUpdateOutcome{PreviousState: state, NewState: state}, nil
}

func (f *fakeStorage) UpdateEvaluationJobResolvedSHA(id string, benchmarkIndex int, sha string) error {
	if f.updateResolvedSHAFn != nil {
		return f.updateResolvedSHAFn(id, benchmarkIndex, sha)
	}
	return nil
}

func (f *fakeStorage) DeleteEvaluationJob(id string) error {
	f.deleteID = id
	return nil
}

type fakeRuntime struct {
	err                    error
	validateHWErr          error
	called                 bool
	runBenchmarks          []api.EvaluationBenchmarkConfig
	validateHWCalled       bool
	validateHWBenchmarks   []api.EvaluationBenchmarkConfig
	notifiedJob            *api.EvaluationJobResource
	notifiedBenchmarkIndex int
	notifiedState          api.State
}

func (r *fakeRuntime) WithLogger(_ *slog.Logger) abstractions.Runtime { return r }
func (r *fakeRuntime) WithContext(_ context.Context) abstractions.Runtime {
	return r
}
func (r *fakeRuntime) Name() string { return "fake" }
func (r *fakeRuntime) RunEvaluationJob(
	_ *api.EvaluationJobResource,
	benchmarks []api.EvaluationBenchmarkConfig,
	_ abstractions.RuntimeStorage,
) error {
	r.called = true
	r.runBenchmarks = benchmarks
	return r.err
}
func (r *fakeRuntime) DeleteEvaluationJobResources(_ *api.EvaluationJobResource) error {
	r.called = true
	return r.err
}
func (r *fakeRuntime) StreamEvaluationLogs(
	_ *api.EvaluationJobResource,
	_ []api.EvaluationBenchmarkConfig,
	_ *int,
	_ api.EvaluationLogOptions,
	_ io.Writer,
) error {
	r.called = true
	return r.err
}
func (r *fakeRuntime) ValidateHardwareProfiles(benchmarks []api.EvaluationBenchmarkConfig) error {
	r.validateHWCalled = true
	r.validateHWBenchmarks = benchmarks
	return r.validateHWErr
}
func (r *fakeRuntime) NotifyJobPhaseTransition(_ context.Context, job *api.EvaluationJobResource, benchmarkIndex int, state api.State) {
	r.notifiedJob = job
	r.notifiedBenchmarkIndex = benchmarkIndex
	r.notifiedState = state
}
func (r *fakeRuntime) NotifyThresholdViolation(_ context.Context, _ *api.EvaluationJobResource, _ int, _ string, _, _ float32) {
}

type listEvaluationsRequest struct {
	*MockRequest
	queryValues map[string][]string
	pathValues  map[string]string
}

func (r *listEvaluationsRequest) Query(key string) []string {
	if values, ok := r.queryValues[key]; ok {
		return values
	}
	return []string{}
}

func (r *listEvaluationsRequest) PathValue(name string) string {
	return r.pathValues[name]
}

type listEvaluationsStorage struct {
	*fakeStorage
	jobs       []api.EvaluationJobResource
	err        error
	lastFilter *abstractions.QueryFilter
}

func (s *listEvaluationsStorage) WithLogger(_ *slog.Logger) abstractions.Storage { return s }
func (s *listEvaluationsStorage) WithContext(_ context.Context) abstractions.Storage {
	return s
}
func (s *listEvaluationsStorage) WithTenant(_ api.Tenant) abstractions.Storage { return s }
func (s *listEvaluationsStorage) WithOwner(_ api.User) abstractions.Storage    { return s }

func (s *listEvaluationsStorage) GetEvaluationJobs(filter *abstractions.QueryFilter) (*abstractions.QueryResults[api.EvaluationJobResource], error) {
	s.lastFilter = filter
	if s.err != nil {
		return nil, s.err
	}
	return &abstractions.QueryResults[api.EvaluationJobResource]{
		Items:      s.jobs,
		TotalCount: len(s.jobs),
	}, nil
}

type updateEvaluationStorage struct {
	*fakeStorage
	updateErr       error
	outcome         *abstractions.EvaluationJobUpdateOutcome
	lastStatusEvent *api.StatusEvent
}

func (s *updateEvaluationStorage) WithLogger(_ *slog.Logger) abstractions.Storage { return s }
func (s *updateEvaluationStorage) WithContext(_ context.Context) abstractions.Storage {
	return s
}
func (s *updateEvaluationStorage) WithTenant(_ api.Tenant) abstractions.Storage { return s }
func (s *updateEvaluationStorage) WithOwner(_ api.User) abstractions.Storage    { return s }

func (s *updateEvaluationStorage) UpdateEvaluationJobWithOutcome(id string, status *api.StatusEvent) (abstractions.EvaluationJobUpdateOutcome, error) {
	s.lastStatusEvent = status
	if s.updateErr != nil {
		return abstractions.EvaluationJobUpdateOutcome{}, s.updateErr
	}
	if s.outcome != nil {
		return *s.outcome, nil
	}
	return s.fakeStorage.UpdateEvaluationJobWithOutcome(id, status)
}

func (s *updateEvaluationStorage) UpdateEvaluationJobResolvedSHA(id string, benchmarkIndex int, sha string) error {
	return s.fakeStorage.UpdateEvaluationJobResolvedSHA(id, benchmarkIndex, sha)
}

func TestResolveProvider_FromMap(t *testing.T) {
	providers := map[string]api.ProviderResource{
		"p1": {Resource: api.Resource{ID: "p1"}},
	}
	storage := &fakeStorage{providerConfigs: providers}
	got, err := storage.GetProvider("p1")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if got == nil || got.Resource.ID != "p1" {
		t.Fatalf("expected provider p1, got %v", got)
	}
}

func TestResolveProvider_NotFound(t *testing.T) {
	storage := &fakeStorage{}
	got, err := storage.GetProvider("missing")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if got != nil {
		t.Fatalf("expected nil provider, got %v", got)
	}
	if !strings.Contains(err.Error(), "provider resource 'missing' was not found") {
		t.Fatalf("expected: provider resource 'missing' was not found, got %q", err.Error())
	}
}

func TestApplyHardwareConfigQueueDefaults(t *testing.T) {
	t.Parallel()
	t.Run("nil config", func(t *testing.T) {
		t.Parallel()
		handlers.ApplyHardwareConfigQueueDefaults(nil)
	})
	t.Run("nil hardware config queue", func(t *testing.T) {
		t.Parallel()
		cfg := &api.EvaluationJobConfig{
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"},
			},
		}
		handlers.ApplyHardwareConfigQueueDefaults(cfg)
		if cfg.Benchmarks[0].HardwareConfig != nil {
			t.Fatal("expected HardwareConfig to stay nil")
		}
	})
	t.Run("empty kind defaults to kueue", func(t *testing.T) {
		t.Parallel()
		cfg := &api.EvaluationJobConfig{
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref:        api.Ref{ID: "b1"},
					ProviderID: "p1",
					HardwareConfig: &api.BenchmarkHardwareConfig{
						Queue: &api.QueueConfig{Name: "  q1  ", Kind: "  "},
					},
				},
			},
		}
		handlers.ApplyHardwareConfigQueueDefaults(cfg)
		q := cfg.Benchmarks[0].HardwareConfig.Queue
		if q.Kind != "kueue" || q.Name != "q1" {
			t.Fatalf("got kind %q name %q", q.Kind, q.Name)
		}
	})
	t.Run("preserves explicit kind", func(t *testing.T) {
		t.Parallel()
		cfg := &api.EvaluationJobConfig{
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref:        api.Ref{ID: "b1"},
					ProviderID: "p1",
					HardwareConfig: &api.BenchmarkHardwareConfig{
						Queue: &api.QueueConfig{Name: "q", Kind: "other"},
					},
				},
			},
		}
		handlers.ApplyHardwareConfigQueueDefaults(cfg)
		if cfg.Benchmarks[0].HardwareConfig.Queue.Kind != "other" {
			t.Fatalf("got kind %q", cfg.Benchmarks[0].HardwareConfig.Queue.Kind)
		}
	})
	t.Run("collection overrides", func(t *testing.T) {
		t.Parallel()
		cfg := &api.EvaluationJobConfig{
			Collection: &api.CollectionRef{
				ID: "c1",
				Benchmarks: []api.EvaluationBenchmarkConfig{
					{
						ProviderID: "p1",
						HardwareConfig: &api.BenchmarkHardwareConfig{
							Queue: &api.QueueConfig{Name: "  cq  "},
						},
					},
				},
			},
		}
		handlers.ApplyHardwareConfigQueueDefaults(cfg)
		q := cfg.Collection.Benchmarks[0].HardwareConfig.Queue
		if q.Kind != "kueue" || q.Name != "cq" {
			t.Fatalf("got kind %q name %q", q.Kind, q.Name)
		}
	})
	t.Run("evaluation hardware_config queue defaults", func(t *testing.T) {
		t.Parallel()
		cfg := &api.EvaluationJobConfig{
			HardwareConfig: &api.BenchmarkHardwareConfig{
				Queue: &api.QueueConfig{Name: "  eval-hw  ", Kind: "  "},
			},
		}
		handlers.ApplyHardwareConfigQueueDefaults(cfg)
		q := cfg.HardwareConfig.Queue
		if q.Kind != "kueue" || q.Name != "eval-hw" {
			t.Fatalf("got kind %q name %q", q.Kind, q.Name)
		}
	})
	t.Run("deprecated evaluation queue defaults", func(t *testing.T) {
		t.Parallel()
		cfg := &api.EvaluationJobConfig{
			Queue: &api.QueueConfig{Name: "  legacy  ", Kind: "  "},
		}
		handlers.ApplyHardwareConfigQueueDefaults(cfg)
		if cfg.Queue.Kind != "kueue" || cfg.Queue.Name != "legacy" {
			t.Fatalf("got kind %q name %q", cfg.Queue.Kind, cfg.Queue.Name)
		}
	})
}

func TestValidateReadOnlyResolvedSHA(t *testing.T) {
	t.Parallel()
	t.Run("nil config", func(t *testing.T) {
		t.Parallel()
		if err := handlers.ValidateReadOnlyResolvedSHA(nil); err != nil {
			t.Errorf("unexpected error for nil config: %v", err)
		}
	})
	t.Run("no git ref — no error", func(t *testing.T) {
		t.Parallel()
		cfg := &api.EvaluationJobConfig{
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{TestDataRef: &api.TestDataRef{S3: &api.S3TestDataRef{Bucket: "b", Key: "k", SecretRef: "s"}}},
			},
		}
		if err := handlers.ValidateReadOnlyResolvedSHA(cfg); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	})
	t.Run("git ref without resolved_sha — no error", func(t *testing.T) {
		t.Parallel()
		cfg := &api.EvaluationJobConfig{
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{TestDataRef: &api.TestDataRef{Git: &api.GitTestDataRef{URL: "https://github.com/org/repo.git", Ref: "main"}}},
			},
		}
		if err := handlers.ValidateReadOnlyResolvedSHA(cfg); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	})
	t.Run("resolved_sha set on benchmark — returns error", func(t *testing.T) {
		t.Parallel()
		cfg := &api.EvaluationJobConfig{
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{TestDataRef: &api.TestDataRef{Git: &api.GitTestDataRef{URL: "https://github.com/org/repo.git", Ref: "main"}, ResolvedSHA: "abc123"}},
			},
		}
		if err := handlers.ValidateReadOnlyResolvedSHA(cfg); err == nil {
			t.Error("expected error when resolved_sha is set on benchmark")
		}
	})
	t.Run("resolved_sha set on collection override — returns error", func(t *testing.T) {
		t.Parallel()
		cfg := &api.EvaluationJobConfig{
			Collection: &api.CollectionRef{
				ID: "coll-1",
				Benchmarks: []api.EvaluationBenchmarkConfig{
					{TestDataRef: &api.TestDataRef{Git: &api.GitTestDataRef{URL: "https://github.com/org/repo.git", Ref: "main"}, ResolvedSHA: "smuggled"}},
				},
			},
		}
		if err := handlers.ValidateReadOnlyResolvedSHA(cfg); err == nil {
			t.Error("expected error when resolved_sha is set on collection override benchmark")
		}
	})
}

/* TODO: Fix this test

func TestHandleCreateEvaluationMarksFailedWhenRuntimeErrors(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	providerConfigs := map[string]api.ProviderResource{
		"garak": {
			Resource: api.Resource{ID: "garak"},
			ProviderConfig: api.ProviderConfig{
				Benchmarks: []api.BenchmarkResource{
					{ID: "bench-1"},
				},
			},
		},
	}
	// note that the fake storage only implements the functions that are used in this test
	storage := &fakeStorage{providerConfigs: providerConfigs}
	runtime := &fakeRuntime{err: errors.New("runtime failed")}
	validate := validation.NewValidator()

	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "")

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body:        []byte(`{"name": "test-evaluation-job", "model":{"url":"http://test.com","name":"test"},"benchmarks":[{"id":"bench-1","provider_id":"garak"}]}`),
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if !runtime.called {
		t.Fatalf("expected runtime to be invoked")
	}
	if storage.lastStatus == "" || storage.lastStatusID == "" {
		t.Fatalf("expected evaluation status update to be recorded")
	}
	if storage.lastStatus != api.OverallStateFailed {
		t.Fatalf("expected failed status update, got %+v", storage.lastStatus)
	}
	if recorder.Code == 202 {
		t.Fatalf("expected non-202 error response, got %d", recorder.Code)
	}
	if recorder.Code == 0 {
		t.Fatalf("expected response code to be set")
	}
}

func TestHandleCreateEvaluationSucceedsWhenRuntimeOk(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	providerConfigs := map[string]api.ProviderResource{
		"garak": {
			Resource: api.Resource{ID: "garak"},
			ProviderConfig: api.ProviderConfig{
				Benchmarks: []api.BenchmarkResource{
					{ID: "bench-1"},
				},
			},
		},
	}
	storage := &fakeStorage{providerConfigs: providerConfigs}
	runtime := &fakeRuntime{}
	validate := validation.NewValidator()
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-2", logger, "test-user", "test-tenant")

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body:        []byte(`{"name": "test-evaluation-job", "model":{"url":"http://test.com","name":"test"},"benchmarks":[{"id":"bench-1","provider_id":"garak"}]}`),
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if !runtime.called {
		t.Fatalf("expected runtime to be invoked")
	}
	if storage.lastStatus != "" {
		t.Fatalf("did not expect evaluation status update on success")
	}
	if recorder.Code != 202 {
		t.Fatalf("expected status 202, got %d", recorder.Code)
	}
}

func TestHandleCancelEvaluationWithSoftDeleteDoesNotCleanupResources(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	jobID := "job-1"
	storage := &fakeStorage{
		job: &api.EvaluationJobResource{
			Resource: api.EvaluationResource{
				Resource: api.Resource{ID: jobID},
			},
		},
	}
	runtime := &fakeRuntime{}
	validate := validation.NewValidator()
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-3", logger, "test-user", "test-tenant")

	req := &deleteRequest{
		MockRequest: createMockRequest("DELETE", "/api/v1/evaluations/jobs/"+jobID),
		queryValues: map[string][]string{"hard_delete": {"false"}},
		pathValues:  map[string]string{constants.PathParameterJobID: jobID},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCancelEvaluation(ctx, req, resp)

	if runtime.called {
		t.Fatalf("expected runtime cleanup not to be invoked for soft delete")
	}
	if recorder.Code != 204 {
		t.Fatalf("expected 204 response, got %d", recorder.Code)
	}
}

func TestHandleDeleteEvaluationCleansUpResources(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	jobID := "job-2"
	storage := &fakeStorage{
		job: &api.EvaluationJobResource{
			Resource: api.EvaluationResource{
				Resource: api.Resource{ID: jobID},
			},
			Status: &api.EvaluationJobStatus{
				EvaluationJobState: api.EvaluationJobState{
					State: api.OverallStateRunning,
					Message: &api.MessageInfo{
						Message:     "running",
						MessageCode: "job_running",
					},
				},
			},
		},
	}
	runtime := &fakeRuntime{}
	validate := validation.NewValidator()
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-4", logger, "test-user", "test-tenant")

	req := &deleteRequest{
		MockRequest: createMockRequest("DELETE", "/api/v1/evaluations/jobs/"+jobID),
		queryValues: map[string][]string{"hard_delete": {"true"}},
		pathValues:  map[string]string{constants.PathParameterJobID: jobID},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCancelEvaluation(ctx, req, resp)

	if !runtime.called {
		t.Fatalf("expected runtime cleanup to be invoked for hard delete")
	}
	if storage.deleteID != jobID {
		t.Fatalf("expected delete to be invoked for %s, got %s", jobID, storage.deleteID)
	}
	if recorder.Code != 204 {
		t.Fatalf("expected 204 response, got %d", recorder.Code)
	}
}

func TestHandleCreateEvaluationRejectsMissingBenchmarkID(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	storage := &fakeStorage{}
	runtime := &fakeRuntime{}
	validate := validation.NewValidator()
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body:        []byte(`{"name": "test-evaluation-job", "model":{"url":"http://test.com","name":"test"},"benchmarks":[{"provider_id":"garak"}]}`),
	}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-3", logger, "test-user", "test-tenant")
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if runtime.called {
		t.Fatalf("did not expect runtime to be invoked")
	}
	if recorder.Code != 400 {
		t.Fatalf("expected status 400, got %d", recorder.Code)
	}
}

func TestHandleCreateEvaluationRejectsMissingBenchmarks(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	storage := &fakeStorage{}
	runtime := &fakeRuntime{}
	validate := validation.NewValidator()
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)

	index := 1

	invalidRequestBodies := []string{
		`{"name": "test-evaluation-job", "model":{"url":"http://test.com","name":"test"},"benchmarks":[]}`,
		`{"name": "test-evaluation-job", "model":{"url":"http://test.com","name":"test"}}`,
	}
	for _, body := range invalidRequestBodies {
		req := &bodyRequest{
			MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
			body:        []byte(body),
		}

		ctx := executioncontext.NewExecutionContext(context.Background(), fmt.Sprintf("invalid-request-body-%d", index), logger, "test-user", "test-tenant")
		index++
		recorder := httptest.NewRecorder()
		resp := MockResponseWrapper{recorder: recorder}

		h.HandleCreateEvaluation(ctx, req, resp)

		if runtime.called {
			t.Fatalf("did not expect runtime to be invoked")
		}
		if recorder.Code != 400 {
			t.Fatalf("expected status 400, got %d: %s", recorder.Code, recorder.Body.String())
		}
	}
}

func TestHandleCreateEvaluationRejectsMissingProviderID(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	storage := &fakeStorage{}
	runtime := &fakeRuntime{}
	validate := validation.NewValidator()
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body:        []byte(`{"name": "test-evaluation-job", "model":{"url":"http://test.com","name":"test"},"benchmarks":[{"id":"bench-1"}]}`),
	}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-4", logger, "test-user", "test-tenant")
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if runtime.called {
		t.Fatalf("did not expect runtime to be invoked")
	}
	if recorder.Code != 400 {
		t.Fatalf("expected status 400, got %d", recorder.Code)
	}
}

func TestHandleCreateEvaluationRejectsInvalidProviderID(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	providerConfigs := map[string]api.ProviderResource{
		"garak": {
			Resource: api.Resource{ID: "garak"},
			ProviderConfig: api.ProviderConfig{
				Benchmarks: []api.BenchmarkResource{
					{ID: "bench-1"},
				},
			},
		},
	}
	storage := &fakeStorage{providerConfigs: providerConfigs}
	runtime := &fakeRuntime{}
	validate := validation.NewValidator()
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-invalid-provider", logger, "test-user", "test-tenant")

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body:        []byte(`{"name": "test-evaluation-job", "model":{"url":"http://test.com","name":"test"},"benchmarks":[{"id":"bench-1","provider_id":"unknown"}]}`),
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if recorder.Code != 400 {
		t.Fatalf("expected status 400, got %d", recorder.Code)
	}
}

func TestHandleCreateEvaluationRejectsInvalidBenchmarkID(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	providerConfigs := map[string]api.ProviderResource{
		"garak": {
			Resource: api.Resource{ID: "garak"},
			ProviderConfig: api.ProviderConfig{
				Benchmarks: []api.BenchmarkResource{
					{ID: "bench-1"},
				},
			},
		},
	}
	storage := &fakeStorage{providerConfigs: providerConfigs}
	runtime := &fakeRuntime{}
	validate := validation.NewValidator()
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-invalid-benchmark", logger, "test-user", "test-tenant")

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body:        []byte(`{"name": "test-evaluation-job", "model":{"url":"http://test.com","name":"test"},"benchmarks":[{"id":"unknown","provider_id":"garak"}]}`),
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if recorder.Code != 400 {
		t.Fatalf("expected status 400, got %d", recorder.Code)
	}
}

func TestHandleListEvaluations(t *testing.T) {
	storage := &listEvaluationsStorage{
		fakeStorage: &fakeStorage{},
		jobs: []api.EvaluationJobResource{
			{
				Resource: api.EvaluationResource{
					Resource: api.Resource{ID: "job-1"},
				},
			},
		},
	}
	validate := validation.NewValidator()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &listEvaluationsRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/jobs"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleListEvaluations(ctx, req, resp)

	if recorder.Code != 200 {
		t.Fatalf("expected status 200, got %d body %s", recorder.Code, recorder.Body.String())
	}
	var got api.EvaluationJobResourceList
	if err := json.NewDecoder(recorder.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.TotalCount != 1 {
		t.Errorf("expected TotalCount 1, got %d", got.TotalCount)
	}
	if len(got.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(got.Items))
	}
	if got.Items[0].Resource.ID != "job-1" {
		t.Errorf("expected id job-1, got %s", got.Items[0].Resource.ID)
	}
}

func TestHandleGetEvaluation(t *testing.T) {
	storage := &fakeStorage{
		job: &api.EvaluationJobResource{
			Resource: api.EvaluationResource{
				Resource: api.Resource{ID: "job-get"},
			},
		},
	}
	validate := validation.NewValidator()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &deleteRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/jobs/job-get"),
		pathValues:  map[string]string{constants.PathParameterJobID: "job-get"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleGetEvaluation(ctx, req, resp)

	if recorder.Code != 200 {
		t.Fatalf("expected status 200, got %d body %s", recorder.Code, recorder.Body.String())
	}
	var got api.EvaluationJobResource
	if err := json.NewDecoder(recorder.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Resource.ID != "job-get" {
		t.Errorf("expected id job-get, got %s", got.Resource.ID)
	}
}

func TestHandleGetEvaluation_MissingPathParam(t *testing.T) {
	storage := &fakeStorage{}
	validate := validation.NewValidator()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &deleteRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/jobs/"),
		pathValues:  map[string]string{},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleGetEvaluation(ctx, req, resp)

	if recorder.Code != 400 {
		t.Fatalf("expected status 400 for missing path param, got %d", recorder.Code)
	}
}

type updateEvaluationRequest struct {
	*bodyRequest
	pathValues map[string]string
}

func (r *updateEvaluationRequest) PathValue(name string) string {
	return r.pathValues[name]
}

func TestHandleUpdateEvaluation(t *testing.T) {
	storage := &updateEvaluationStorage{fakeStorage: &fakeStorage{
		job: &api.EvaluationJobResource{
			EvaluationJobConfig: api.EvaluationJobConfig{
				Benchmarks: []api.EvaluationBenchmarkConfig{
					{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"},
				},
			},
		},
	}}
	validate := validation.NewValidator()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	body := `{"benchmark_status_event":{"provider_id":"p1","id":"b1","status":"completed"}}`
	req := &bodyRequest{
		MockRequest: createMockRequest("PUT", "/api/v1/evaluations/jobs/job-update/events"),
		body:        []byte(body),
	}
	reqWithPath := &updateEvaluationRequest{
		bodyRequest: req,
		pathValues:  map[string]string{constants.PathParameterJobID: "job-update"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleUpdateEvaluation(ctx, reqWithPath, resp)

	if recorder.Code != 204 {
		t.Fatalf("expected status 204, got %d body %s", recorder.Code, recorder.Body.String())
	}
}
*/

type updateEvaluationRequest struct {
	*bodyRequest
	pathValues map[string]string
}

func (r *updateEvaluationRequest) PathValue(name string) string {
	return r.pathValues[name]
}

func TestHandleUpdateEvaluationRejectsCancelledStatus(t *testing.T) {
	storage := &fakeStorage{}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	body := `{"benchmark_status_event":{"provider_id":"p1","id":"b1","status":"cancelled"}}`
	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-1/events"),
		body:        []byte(body),
	}
	reqWithPath := &updateEvaluationRequest{
		bodyRequest: req,
		pathValues:  map[string]string{"job_id": "job-1"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-cancel", logger, "test-user", "test-tenant")

	h.HandleUpdateEvaluation(ctx, reqWithPath, resp)

	if recorder.Code != 400 {
		t.Fatalf("expected status 400 for cancelled status via events endpoint, got %d body %s", recorder.Code, recorder.Body.String())
	}
	respBody := recorder.Body.String()
	if !strings.Contains(respBody, "request_validation_failed") {
		t.Fatalf("expected request_validation_failed in body, got %q", respBody)
	}
}

func TestHandleUpdateEvaluation_PersistsResolvedSHAFromJobMeta(t *testing.T) {
	t.Parallel()
	var gotID string
	var gotIndex int
	var gotSHA string

	base := &fakeStorage{
		job: &api.EvaluationJobResource{
			EvaluationJobConfig: api.EvaluationJobConfig{
				Benchmarks: []api.EvaluationBenchmarkConfig{
					{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"},
				},
			},
			Status: &api.EvaluationJobStatus{
				EvaluationJobState: api.EvaluationJobState{State: api.OverallStateRunning},
			},
		},
		updateResolvedSHAFn: func(id string, benchmarkIndex int, sha string) error {
			gotID, gotIndex, gotSHA = id, benchmarkIndex, sha
			return nil
		},
	}
	storage := &updateEvaluationStorage{fakeStorage: base}

	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	body := `{"benchmark_status_event":{"provider_id":"p1","id":"b1","status":"running","benchmark_index":0,"job_meta":{"resolved_sha":"deadbeefcafebabe"}}}`
	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-sha/events"),
		body:        []byte(body),
	}
	reqWithPath := &updateEvaluationRequest{
		bodyRequest: req,
		pathValues:  map[string]string{"job_id": "job-sha"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-sha", logger, "test-user", "test-tenant")

	h.HandleUpdateEvaluation(ctx, reqWithPath, resp)

	if recorder.Code != 204 {
		t.Fatalf("expected 204, got %d body %s", recorder.Code, recorder.Body.String())
	}
	eventSeen := storage.lastStatusEvent
	if eventSeen == nil || eventSeen.BenchmarkStatusEvent == nil {
		t.Fatal("expected status event to be passed to storage")
	}
	if eventSeen.BenchmarkStatusEvent.JobMeta != nil {
		t.Fatalf("JobMeta should be cleared before UpdateEvaluationJob, got %+v", eventSeen.BenchmarkStatusEvent.JobMeta)
	}
	if gotID != "job-sha" || gotIndex != 0 || gotSHA != "deadbeefcafebabe" {
		t.Fatalf("UpdateEvaluationJobResolvedSHA(%q,%d,%q), want (job-sha,0,deadbeefcafebabe)", gotID, gotIndex, gotSHA)
	}
}

func TestHandleUpdateEvaluationStartTime(t *testing.T) {
	t.Parallel()
	received := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("request", 2*60*60))
	for _, test := range []struct {
		name        string
		state       api.State
		supplied    api.DateTime
		want        api.DateTime
		zeroContext bool
	}{
		{"running without start", api.StateRunning, "", "2026-01-02T01:04:05Z", false},
		{"running with start", api.StateRunning, "2026-01-02T05:00:00+02:00", "2026-01-02T05:00:00+02:00", false},
		{"running with zero context time", api.StateRunning, "", "", true},
		{"supplied start with zero context time", api.StateRunning, "2026-01-02T05:00:00+02:00", "2026-01-02T05:00:00+02:00", true},
		{"pending without start", api.StatePending, "", "", false},
		{"completed without start", api.StateCompleted, "", "", false},
		{"failed without start", api.StateFailed, "", "", false},
		{"completed with start", api.StateCompleted, "2026-01-02T05:00:00+02:00", "2026-01-02T05:00:00+02:00", false},
		{"failed with start", api.StateFailed, "2026-01-02T05:00:00+02:00", "2026-01-02T05:00:00+02:00", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			storage := &updateEvaluationStorage{fakeStorage: &fakeStorage{job: &api.EvaluationJobResource{
				EvaluationJobConfig: api.EvaluationJobConfig{Benchmarks: []api.EvaluationBenchmarkConfig{{
					ProviderID: "p1", Ref: api.Ref{ID: "b1"},
				}}},
				Status: &api.EvaluationJobStatus{EvaluationJobState: api.EvaluationJobState{State: api.OverallStateRunning}},
			}}}
			validate := testhelpers.NewValidator(t)
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)
			event := &api.BenchmarkStatusEvent{ProviderID: "p1", ID: "b1", Status: test.state, StartedAt: test.supplied}
			if test.state == api.StateRunning {
				event.Phase = "running_evaluation"
			}
			body, err := json.Marshal(api.StatusEvent{BenchmarkStatusEvent: event})
			if err != nil {
				t.Fatal(err)
			}
			req := &updateEvaluationRequest{
				bodyRequest: &bodyRequest{
					MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-start/events"),
					body:        body,
				},
				pathValues: map[string]string{"job_id": "job-start"},
			}
			recorder := httptest.NewRecorder()
			ctx := executioncontext.NewExecutionContext(context.Background(), "req-start", logger, "test-user", "test-tenant")
			ctx.StartedAt = received
			if test.zeroContext {
				ctx.StartedAt = time.Time{}
			}
			before := time.Now().UTC().Truncate(time.Second)

			h.HandleUpdateEvaluation(ctx, req, MockResponseWrapper{recorder: recorder})

			if recorder.Code != 204 {
				t.Fatalf("expected status 204, got %d body %s", recorder.Code, recorder.Body.String())
			}
			if storage.lastStatusEvent == nil || storage.lastStatusEvent.BenchmarkStatusEvent == nil {
				t.Fatal("status event was not passed to storage")
			}
			got := storage.lastStatusEvent.BenchmarkStatusEvent.StartedAt
			if test.zeroContext && test.supplied == "" {
				started, err := api.DateTimeFromString(got)
				if err != nil || started.Before(before) || started.After(time.Now()) {
					t.Fatalf("invalid start fallback with zero context time %q: %v", got, err)
				}
			} else if got != test.want {
				t.Fatalf("unexpected start time passed to storage: got %q, want %q", got, test.want)
			}
		})
	}
}

func TestHandleUpdateEvaluationConditionalFailureOutcome(t *testing.T) {
	for _, tt := range []struct {
		name      string
		updateErr error
		outcome   api.BenchmarkStatusEventOutcome
	}{
		{"applied", nil, api.BenchmarkStatusEventApplied},
		{"already terminal", abstractions.ErrBenchmarkAlreadyTerminal, api.BenchmarkStatusEventAlreadyTerminal},
	} {
		t.Run(tt.name, func(t *testing.T) {
			job := &api.EvaluationJobResource{
				Resource: api.EvaluationResource{Resource: api.Resource{ID: "job-1"}},
			}
			storage := &updateEvaluationStorage{
				fakeStorage: &fakeStorage{job: job},
				updateErr:   tt.updateErr,
			}
			runtime := &fakeRuntime{}
			h := handlers.New(storage, testhelpers.NewValidator(t), runtime, nil, nil, nil, nil, nil)
			req := &updateEvaluationRequest{
				bodyRequest: &bodyRequest{
					MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-1/events"),
					body:        []byte(`{"benchmark_status_event":{"provider_id":"p1","id":"b1","status":"failed","precondition":"nonterminal"}}`),
				},
				pathValues: map[string]string{"job_id": "job-1"},
			}
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			ctx := executioncontext.NewExecutionContext(context.Background(), "req-conditional", logger, "test-user", "test-tenant")
			recorder := httptest.NewRecorder()

			h.HandleUpdateEvaluation(ctx, req, MockResponseWrapper{recorder: recorder})

			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body)
			}
			var response api.BenchmarkStatusEventResponse
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode conditional outcome: %v", err)
			}
			if response.Outcome != tt.outcome {
				t.Errorf("outcome = %q, want %q", response.Outcome, tt.outcome)
			}
			event := storage.lastStatusEvent
			if event == nil || event.BenchmarkStatusEvent == nil ||
				event.BenchmarkStatusEvent.Precondition != api.BenchmarkStatusPreconditionNonterminal {
				t.Errorf("storage did not receive the conditional event: %+v", event)
			}
			if notified := runtime.notifiedJob != nil; notified != (tt.updateErr == nil) {
				t.Errorf("phase notification sent = %t for %q", notified, tt.outcome)
			}
		})
	}
}

func TestHandleUpdateEvaluationDoesNotStampStartAfterLookupFailure(t *testing.T) {
	t.Parallel()
	storage := &updateEvaluationStorage{fakeStorage: &fakeStorage{getJobErr: errors.New("temporary lookup failure")}}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)
	body := []byte(`{"benchmark_status_event":{"provider_id":"collection-generation","id":"generate_collection","status":"running"}}`)
	bodyReq := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-generation/events"),
		body:        body,
	}
	req := &updateEvaluationRequest{bodyRequest: bodyReq, pathValues: map[string]string{constants.PathParameterJobID: "job-generation"}}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-generation", logger, "test-user", "test-tenant")
	ctx.StartedAt = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	recorder := httptest.NewRecorder()
	h.HandleUpdateEvaluation(ctx, req, MockResponseWrapper{recorder: recorder})
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("expected status 204, got %d body %s", recorder.Code, recorder.Body.String())
	}
	if got := storage.lastStatusEvent.BenchmarkStatusEvent.StartedAt; got != "" {
		t.Fatalf("handler stamped a generation event after failed classification: %q", got)
	}
}

func TestHandleUpdateEvaluationStampsRuntimeMessageOrigins(t *testing.T) {
	t.Parallel()
	storage := &updateEvaluationStorage{fakeStorage: &fakeStorage{}}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	body := `{"benchmark_status_event":{"provider_id":"p1","id":"b1","status":"failed","error_message":{"message":"adapter failed","message_code":"ADAPTER_FAIL"},"warning_message":{"message":"adapter warning","message_code":"ADAPTER_WARN"}}}`
	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-runtime-origin/events"),
		body:        []byte(body),
	}
	reqWithPath := &updateEvaluationRequest{
		bodyRequest: req,
		pathValues:  map[string]string{"job_id": "job-runtime-origin"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-runtime-origin", logger, "test-user", "test-tenant")

	h.HandleUpdateEvaluation(ctx, reqWithPath, resp)

	if recorder.Code != 204 {
		t.Fatalf("expected status 204, got %d body %s", recorder.Code, recorder.Body.String())
	}
	if storage.lastStatusEvent == nil || storage.lastStatusEvent.BenchmarkStatusEvent == nil {
		t.Fatal("expected status event to be stored")
	}
	event := storage.lastStatusEvent.BenchmarkStatusEvent
	if event.ErrorMessage == nil || event.ErrorMessage.MessageOrigin != api.MessageOriginRuntime {
		t.Fatalf("expected runtime error origin, got %+v", event.ErrorMessage)
	}
	if event.WarningMessage == nil || event.WarningMessage.MessageOrigin != api.MessageOriginRuntime {
		t.Fatalf("expected runtime warning origin, got %+v", event.WarningMessage)
	}
}

func TestHandleUpdateEvaluationPreservesProvidedMessageOrigins(t *testing.T) {
	t.Parallel()
	storage := &updateEvaluationStorage{fakeStorage: &fakeStorage{}}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	body := `{"benchmark_status_event":{"provider_id":"p1","id":"b1","status":"failed","error_message":{"message":"adapter failed","message_code":"ADAPTER_FAIL","message_origin":"server"},"warning_message":{"message":"adapter warning","message_code":"ADAPTER_WARN","message_origin":"server"}}}`
	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-preserve-origin/events"),
		body:        []byte(body),
	}
	reqWithPath := &updateEvaluationRequest{
		bodyRequest: req,
		pathValues:  map[string]string{"job_id": "job-preserve-origin"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-preserve-origin", logger, "test-user", "test-tenant")

	h.HandleUpdateEvaluation(ctx, reqWithPath, resp)

	if recorder.Code != 204 {
		t.Fatalf("expected status 204, got %d body %s", recorder.Code, recorder.Body.String())
	}
	if storage.lastStatusEvent == nil || storage.lastStatusEvent.BenchmarkStatusEvent == nil {
		t.Fatal("expected status event to be stored")
	}
	event := storage.lastStatusEvent.BenchmarkStatusEvent
	if event.ErrorMessage == nil || event.ErrorMessage.MessageOrigin != api.MessageOriginServer {
		t.Fatalf("expected server error origin to be preserved, got %+v", event.ErrorMessage)
	}
	if event.WarningMessage == nil || event.WarningMessage.MessageOrigin != api.MessageOriginServer {
		t.Fatalf("expected server warning origin to be preserved, got %+v", event.WarningMessage)
	}
}

func TestHandleUpdateEvaluationRewritesSidecarURLsInMessages(t *testing.T) {
	t.Parallel()
	storage := &updateEvaluationStorage{fakeStorage: &fakeStorage{
		job: &api.EvaluationJobResource{
			EvaluationJobConfig: api.EvaluationJobConfig{
				Model: &api.ModelRef{URL: "https://api.openai.com/v1", Name: "gpt"},
				Exports: &api.EvaluationExports{
					OCI: &api.EvaluationExportsOCI{
						Coordinates: api.OCICoordinates{
							OCIHost:       "quay.io",
							OCIRepository: "org/repo",
						},
					},
				},
			},
			Status: &api.EvaluationJobStatus{
				EvaluationJobState: api.EvaluationJobState{State: api.OverallStateRunning},
			},
		},
	}}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{
		MLFlow:  &config.MLFlowConfig{TrackingURI: "https://mlflow.example.com"},
		Sidecar: &config.SidecarConfig{BaseURL: "http://localhost:8080"},
	}
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, cfg, nil, nil)

	body := `{"benchmark_status_event":{"provider_id":"p1","id":"b1","status":"failed","error_message":{"message":"Model endpoint returned HTTP 404: Not Found for url: http://localhost:8080/v1/completions","message_code":"ADAPTER_FAIL"},"warning_message":{"message":"MLflow warn for url: http://localhost:8080/api/2.0/mlflow/runs/create","message_code":"ADAPTER_WARN"}}}`
	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-rewrite/events"),
		body:        []byte(body),
	}
	reqWithPath := &updateEvaluationRequest{
		bodyRequest: req,
		pathValues:  map[string]string{"job_id": "job-rewrite"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-rewrite", logger, "test-user", "test-tenant")

	h.HandleUpdateEvaluation(ctx, reqWithPath, resp)

	if recorder.Code != 204 {
		t.Fatalf("expected status 204, got %d body %s", recorder.Code, recorder.Body.String())
	}
	event := storage.lastStatusEvent.BenchmarkStatusEvent
	wantErr := "Model endpoint returned HTTP 404: Not Found for url: https://api.openai.com/v1/completions"
	if event.ErrorMessage == nil || event.ErrorMessage.Message != wantErr {
		t.Fatalf("error message = %#v, want %q", event.ErrorMessage, wantErr)
	}
	wantWarn := "MLflow warn for url: https://mlflow.example.com/api/2.0/mlflow/runs/create"
	if event.WarningMessage == nil || event.WarningMessage.Message != wantWarn {
		t.Fatalf("warning message = %#v, want %q", event.WarningMessage, wantWarn)
	}
}

func TestHandleUpdateEvaluation_MissingBenchmarkStatusEventReturns400(t *testing.T) {
	t.Parallel()
	storage := &updateEvaluationStorage{fakeStorage: &fakeStorage{}}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	// StatusEvent with no benchmark_status_event must be rejected by the required validator.
	body := `{}`
	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-empty/events"),
		body:        []byte(body),
	}
	reqWithPath := &updateEvaluationRequest{
		bodyRequest: req,
		pathValues:  map[string]string{"job_id": "job-empty"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-empty", logger, "test-user", "test-tenant")

	h.HandleUpdateEvaluation(ctx, reqWithPath, resp)

	if recorder.Code != 400 {
		t.Fatalf("expected 400, got %d: %s", recorder.Code, recorder.Body.String())
	}
}

func TestHandleUpdateEvaluationRejectsInvalidPhase(t *testing.T) {
	t.Parallel()
	storage := &updateEvaluationStorage{fakeStorage: &fakeStorage{}}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	body := `{"benchmark_status_event":{"provider_id":"p1","id":"b1","status":"running","phase":"invalid_phase"}}`
	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-bad-phase/events"),
		body:        []byte(body),
	}
	reqWithPath := &updateEvaluationRequest{
		bodyRequest: req,
		pathValues:  map[string]string{"job_id": "job-bad-phase"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-bad-phase", logger, "test-user", "test-tenant")

	h.HandleUpdateEvaluation(ctx, reqWithPath, resp)

	if recorder.Code != 400 {
		t.Fatalf("expected status 400 for invalid phase, got %d body %s", recorder.Code, recorder.Body.String())
	}
	respBody := recorder.Body.String()
	if !strings.Contains(respBody, "request_validation_failed") {
		t.Fatalf("expected request_validation_failed in body, but got %q", respBody)
	}
}

func TestHandleUpdateEvaluationDispatchesPhaseTransitionNotification(t *testing.T) {
	t.Parallel()
	job := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-notify"},
		},
	}
	storage := &updateEvaluationStorage{
		fakeStorage: &fakeStorage{job: job},
		outcome: &abstractions.EvaluationJobUpdateOutcome{
			PreviousState: api.OverallStatePending,
			NewState:      api.OverallStateRunning,
		},
	}
	runtime := &fakeRuntime{}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)

	body := `{"benchmark_status_event":{"provider_id":"p1","id":"b1","status":"running","benchmark_index":2}}`
	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-notify/events"),
		body:        []byte(body),
	}
	reqWithPath := &updateEvaluationRequest{
		bodyRequest: req,
		pathValues:  map[string]string{"job_id": "job-notify"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-notify", logger, "test-user", "test-tenant")

	h.HandleUpdateEvaluation(ctx, reqWithPath, resp)

	if recorder.Code != 204 {
		t.Fatalf("expected status 204, got %d body %s", recorder.Code, recorder.Body.String())
	}
	if runtime.notifiedJob == nil {
		t.Fatal("expected NotifyJobPhaseTransition to be called with a non-nil job")
	}
	if runtime.notifiedJob.Resource.ID != job.Resource.ID {
		t.Errorf("notified job ID = %q, want %q", runtime.notifiedJob.Resource.ID, job.Resource.ID)
	}
	if runtime.notifiedBenchmarkIndex != 2 {
		t.Errorf("notified benchmark index = %d, want 2", runtime.notifiedBenchmarkIndex)
	}
	if runtime.notifiedState != api.StateRunning {
		t.Errorf("notified state = %q, want %q", runtime.notifiedState, api.StateRunning)
	}
}

func TestHandleCreateEvaluationRejectsExperimentWhenMLflowDisabled(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	providerConfigs := map[string]api.ProviderResource{
		"garak": {
			Resource: api.Resource{ID: "garak"},
			ProviderConfig: api.ProviderConfig{
				Benchmarks: []api.BenchmarkResource{
					{ID: "bench-1"},
				},
			},
		},
	}
	storage := &fakeStorage{providerConfigs: providerConfigs}
	runtime := &fakeRuntime{}
	validate := testhelpers.NewValidator(t)
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-mlflow-exp", logger, "test-user", "test-tenant")

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body:        []byte(`{"name": "test-evaluation-job", "model":{"url":"http://test.com","name":"test"},"benchmarks":[{"id":"bench-1","provider_id":"garak"}],"experiment":{"name":"my-experiment"}}`),
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if runtime.called {
		t.Fatalf("did not expect runtime when MLflow is disabled and experiment is set")
	}
	if recorder.Code == 202 {
		t.Fatalf("expected error response, got 202")
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "mlflow_required_for_experiment") {
		t.Fatalf("expected mlflow_required_for_experiment in body, got %q", body)
	}
}

func TestHandleCreateEvaluationRejectsEmptyExperimentName(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	providerConfigs := map[string]api.ProviderResource{
		"garak": {
			Resource: api.Resource{ID: "garak"},
			ProviderConfig: api.ProviderConfig{
				Benchmarks: []api.BenchmarkResource{
					{ID: "bench-1"},
				},
			},
		},
	}
	storage := &fakeStorage{providerConfigs: providerConfigs}
	runtime := &fakeRuntime{}
	validate := testhelpers.NewValidator(t)
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-empty-exp", logger, "test-user", "test-tenant")

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body:        []byte(`{"name": "test-evaluation-job", "model":{"url":"http://test.com","name":"test"},"benchmarks":[{"id":"bench-1","provider_id":"garak"}],"experiment":{"name":""}}`),
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if runtime.called {
		t.Fatalf("did not expect runtime when experiment name is empty")
	}
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for empty experiment name, got %d", recorder.Code)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "request_validation_failed") {
		t.Fatalf("expected request_validation_failed in body, got %q", body)
	}
}

func TestHandleListEvaluations_WriteJSON_logsExtraArgs(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	storage := &listEvaluationsStorage{
		fakeStorage: &fakeStorage{},
		jobs: []api.EvaluationJobResource{
			{Resource: api.EvaluationResource{Resource: api.Resource{ID: "job-1"}}},
			{Resource: api.EvaluationResource{Resource: api.Resource{ID: "job-2"}}},
		},
	}
	validate := testhelpers.NewValidator(t)
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &listEvaluationsRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/jobs"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{},
	}
	recorder := httptest.NewRecorder()
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-writejson-extra", logger, "test-user", "test-tenant")
	resp := server.NewRespWrapper(recorder, ctx)

	h.HandleListEvaluations(ctx, req, resp)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d body %s", recorder.Code, recorder.Body.String())
	}

	var successRecord map[string]any
	for _, line := range strings.Split(logBuf.String(), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("log line is not JSON: %v\n%s", err, line)
		}
		if obj["msg"] == "Request successful" {
			successRecord = obj
			break
		}
	}
	if successRecord == nil {
		t.Fatalf("expected a Request successful log record, got:\n%s", logBuf.String())
	}
	nItems := float64(len(storage.jobs))
	if successRecord["count"] != nItems {
		t.Fatalf("log count: got %v want %v", successRecord["count"], nItems)
	}
	if successRecord["total_count"] != nItems {
		t.Fatalf("log total_count: got %v want %v", successRecord["total_count"], nItems)
	}
}

func TestHandleCreateEvaluationRejectsInvalidQueueName(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	storage := &fakeStorage{}
	runtime := &fakeRuntime{}
	validate := testhelpers.NewValidator(t)
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)

	invalidNames := []string{
		"user-queue!@#$%",
		"-starts-with-dash",
		"ends-with-dash-",
		"has spaces",
		".starts-with-dot",
	}
	locations := []struct {
		name string
		body func(queueName string) string
	}{
		{
			name: "benchmark_hardware_config",
			body: func(queueName string) string {
				return fmt.Sprintf(`{"name":"test-job","model":{"url":"http://test.com","name":"test"},"benchmarks":[{"id":"b","provider_id":"p","hardware_config":{"queue":{"name":%q}}}]}`, queueName)
			},
		},
		{
			name: "evaluation_hardware_config",
			body: func(queueName string) string {
				return fmt.Sprintf(`{"name":"test-job","model":{"url":"http://test.com","name":"test"},"benchmarks":[{"id":"b","provider_id":"p"}],"hardware_config":{"queue":{"name":%q}}}`, queueName)
			},
		},
		{
			name: "deprecated_evaluation_queue",
			body: func(queueName string) string {
				return fmt.Sprintf(`{"name":"test-job","model":{"url":"http://test.com","name":"test"},"benchmarks":[{"id":"b","provider_id":"p"}],"queue":{"name":%q}}`, queueName)
			},
		},
	}
	for _, loc := range locations {
		for _, name := range invalidNames {
			t.Run(loc.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				req := &bodyRequest{
					MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
					body:        []byte(loc.body(name)),
				}
				ctx := executioncontext.NewExecutionContext(context.Background(), "req-invalid-queue", logger, "test-user", "test-tenant")
				recorder := httptest.NewRecorder()
				resp := MockResponseWrapper{recorder: recorder}

				h.HandleCreateEvaluation(ctx, req, resp)

				if runtime.called {
					t.Fatalf("did not expect runtime to be invoked for queue name %q", name)
				}
				if recorder.Code != 400 {
					t.Fatalf("expected status 400 for queue name %q, got %d", name, recorder.Code)
				}
			})
		}
	}
}

func TestHandleCreateEvaluationRejectsInvalidHardwareProfileRef(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	storage := &fakeStorage{}
	runtime := &fakeRuntime{}
	validate := testhelpers.NewValidator(t)
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)

	invalidNames := []string{
		"profile!@#$%",
		"-starts-with-dash",
		"has spaces",
	}
	for _, name := range invalidNames {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			body := fmt.Sprintf(`{"name":"test-job","model":{"url":"http://test.com","name":"test"},"benchmarks":[{"id":"b","provider_id":"p","hardware_config":{"hardware_profile_name":%q}}]}`, name)
			req := &bodyRequest{
				MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
				body:        []byte(body),
			}
			ctx := executioncontext.NewExecutionContext(context.Background(), "req-invalid-hwp", logger, "test-user", "test-tenant")
			recorder := httptest.NewRecorder()
			resp := MockResponseWrapper{recorder: recorder}

			h.HandleCreateEvaluation(ctx, req, resp)

			if runtime.called {
				t.Fatalf("did not expect runtime to be invoked for hardware profile ref %q", name)
			}
			if recorder.Code != 400 {
				t.Fatalf("expected status 400 for hardware profile ref %q, got %d", name, recorder.Code)
			}
		})
	}
}

func TestHandleCreateEvaluationRejectsWhenHardwareProfileValidationFails(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	providerConfigs := map[string]api.ProviderResource{
		"garak": {
			Resource: api.Resource{ID: "garak"},
			ProviderConfig: api.ProviderConfig{
				Benchmarks: []api.BenchmarkResource{
					{ID: "bench-1"},
				},
			},
		},
	}
	storage := &fakeStorage{providerConfigs: providerConfigs}
	runtime := &fakeRuntime{
		validateHWErr: serviceerrors.NewServiceError(messages.HardwareProfileNotFound, "Name", "missing-profile"),
	}
	validate := testhelpers.NewValidator(t)
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-hwp-validate", logger, "test-user", "test-tenant")

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body:        []byte(`{"name":"test-job","model":{"url":"http://test.com","name":"test"},"benchmarks":[{"id":"bench-1","provider_id":"garak","hardware_config":{"hardware_profile_name":"missing-profile"}}]}`),
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if !runtime.validateHWCalled {
		t.Fatal("expected ValidateHardwareProfiles to be invoked")
	}
	if runtime.called {
		t.Fatal("did not expect RunEvaluationJob when hardware profile validation fails")
	}
	if recorder.Code != 404 {
		t.Fatalf("expected status 404, got %d body=%s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "hardware_profile_not_found") {
		t.Fatalf("expected hardware_profile_not_found, got %s", recorder.Body.String())
	}
}

func TestHandleCreateEvaluationCallsValidateHardwareProfilesOnSuccess(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	providerConfigs := map[string]api.ProviderResource{
		"garak": {
			Resource: api.Resource{ID: "garak"},
			ProviderConfig: api.ProviderConfig{
				Benchmarks: []api.BenchmarkResource{
					{ID: "bench-1"},
				},
			},
		},
	}
	storage := &fakeStorage{providerConfigs: providerConfigs}
	runtime := &fakeRuntime{}
	validate := testhelpers.NewValidator(t)
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-hwp-ok", logger, "test-user", "test-tenant")

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body:        []byte(`{"name":"test-job","model":{"url":"http://test.com","name":"test"},"benchmarks":[{"id":"bench-1","provider_id":"garak","hardware_config":{"hardware_profile_name":"cpu-profile"}}]}`),
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if !runtime.validateHWCalled {
		t.Fatal("expected ValidateHardwareProfiles to be invoked")
	}
	if !runtime.called {
		t.Fatal("expected RunEvaluationJob after successful hardware profile validation")
	}
	if recorder.Code != 202 {
		t.Fatalf("expected status 202, got %d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestHandleCreateEvaluationValidatesEvaluationHardwareConfigFallback(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	providerConfigs := map[string]api.ProviderResource{
		"garak": {
			Resource: api.Resource{ID: "garak"},
			ProviderConfig: api.ProviderConfig{
				Benchmarks: []api.BenchmarkResource{
					{ID: "bench-1"},
				},
			},
		},
	}
	storage := &fakeStorage{providerConfigs: providerConfigs}
	runtime := &fakeRuntime{}
	validate := testhelpers.NewValidator(t)
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-eval-hw-fallback", logger, "test-user", "test-tenant")

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body: []byte(`{
			"name":"test-job",
			"model":{"url":"http://test.com","name":"test"},
			"benchmarks":[{"id":"bench-1","provider_id":"garak"}],
			"hardware_config":{"hardware_profile_name":"fallback-profile"}
		}`),
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if !runtime.validateHWCalled {
		t.Fatal("expected ValidateHardwareProfiles to be invoked")
	}
	if len(runtime.validateHWBenchmarks) != 1 {
		t.Fatalf("expected 1 benchmark for validation, got %d", len(runtime.validateHWBenchmarks))
	}
	hw := runtime.validateHWBenchmarks[0].HardwareConfig
	if hw == nil || hw.HardwareProfileName != "fallback-profile" {
		t.Fatalf("expected evaluation.hardware_config applied as fallback for validation, got %#v", hw)
	}
	if recorder.Code != 202 {
		t.Fatalf("expected status 202, got %d body=%s", recorder.Code, recorder.Body.String())
	}

	var created api.EvaluationJobResource
	if err := json.Unmarshal(recorder.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	// Response keeps evaluation-level hardware_config and does not copy it onto the benchmark.
	if created.Benchmarks[0].HardwareConfig != nil {
		t.Fatal("expected response benchmark hardware_config to remain nil")
	}
	if created.HardwareConfig == nil || created.HardwareConfig.HardwareProfileName != "fallback-profile" {
		t.Fatalf("expected response evaluation.hardware_config, got %#v", created.HardwareConfig)
	}
}

func TestHandleCreateEvaluationRejectsEmptyModelURL_WithRuntime(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	providerConfigs := map[string]api.ProviderResource{
		"garak": {
			Resource: api.Resource{ID: "garak"},
			ProviderConfig: api.ProviderConfig{
				Benchmarks: []api.BenchmarkResource{
					{ID: "bench-1"},
				},
			},
		},
	}
	storage := &fakeStorage{providerConfigs: providerConfigs}
	runtime := &fakeRuntime{}
	validate := testhelpers.NewValidator(t)
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-model-url", logger, "test-user", "test-tenant")

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body:        []byte(`{"name":"test-job","model":{"name":"model"},"benchmarks":[{"id":"bench-1","provider_id":"garak"}]}`),
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d", http.StatusBadRequest, recorder.Code)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "model_url_required") {
		t.Fatalf("expected model_url_required error in body, got: %s", body)
	}
}

func TestHandleCreateEvaluationAcceptsEmptyModelURL_AllPreRecordedData(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	providerConfigs := map[string]api.ProviderResource{
		"garak": {
			Resource: api.Resource{ID: "garak"},
			ProviderConfig: api.ProviderConfig{
				Benchmarks: []api.BenchmarkResource{
					{ID: "bench-1"},
				},
			},
		},
	}
	storage := &fakeStorage{providerConfigs: providerConfigs}
	runtime := &fakeRuntime{}
	validate := testhelpers.NewValidator(t)
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-pre-recorded", logger, "test-user", "test-tenant")

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body:        []byte(`{"name":"test-job","model":{"name":"model"},"benchmarks":[{"id":"bench-1","provider_id":"garak","test_data_ref":{"type":"pre_recorded_data","s3":{"bucket":"b","key":"k","secret_ref":"s"}}}]}`),
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if recorder.Code != 202 {
		t.Fatalf("expected 202 when all benchmarks have pre_recorded_data and model URL is empty, got %d: %s",
			recorder.Code, recorder.Body.String())
	}
}

func TestHandleCreateEvaluationRejectsEmptyModelURL_MixedBenchmarks(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	providerConfigs := map[string]api.ProviderResource{
		"garak": {
			Resource: api.Resource{ID: "garak"},
			ProviderConfig: api.ProviderConfig{
				Benchmarks: []api.BenchmarkResource{
					{ID: "bench-1"},
					{ID: "bench-2"},
				},
			},
		},
	}
	storage := &fakeStorage{providerConfigs: providerConfigs}
	runtime := &fakeRuntime{}
	validate := testhelpers.NewValidator(t)
	h := handlers.New(storage, validate, runtime, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-mixed", logger, "test-user", "test-tenant")

	req := &bodyRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs"),
		body:        []byte(`{"name":"test-job","model":{"name":"model"},"benchmarks":[{"id":"bench-1","provider_id":"garak","test_data_ref":{"type":"pre_recorded_data","s3":{"bucket":"b","key":"k","secret_ref":"s"}}},{"id":"bench-2","provider_id":"garak"}]}`),
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleCreateEvaluation(ctx, req, resp)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d", http.StatusBadRequest, recorder.Code)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "model_url_required") {
		t.Fatalf("expected model_url_required error in body, got: %s", body)
	}
}
