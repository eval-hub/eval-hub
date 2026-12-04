package handlers_test

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/abstractions"
	"github.com/eval-hub/eval-hub/internal/eval_hub/evalcards"
	"github.com/eval-hub/eval-hub/internal/eval_hub/executioncontext"
	"github.com/eval-hub/eval-hub/internal/eval_hub/handlers"
	"github.com/eval-hub/eval-hub/internal/testhelpers"
	"github.com/eval-hub/eval-hub/pkg/api"
	"github.com/eval-hub/eval-hub/pkg/cards"
)

type recordingResultsExporter struct {
	called  atomic.Bool
	done    chan struct{}
	cardURL string
}

func (r *recordingResultsExporter) Export(_ context.Context, _ *api.EvaluationJobResource, _ *cards.EvaluationCard) (evalcards.ExportResult, error) {
	r.called.Store(true)
	if r.done != nil {
		defer close(r.done)
	}
	return evalcards.ExportResult{CardURL: r.cardURL}, nil
}

type terminalExportStorage struct {
	*fakeStorage
}

func (s *terminalExportStorage) WithLogger(_ *slog.Logger) abstractions.Storage { return s }
func (s *terminalExportStorage) WithContext(_ context.Context) abstractions.Storage {
	return s
}
func (s *terminalExportStorage) WithTenant(_ api.Tenant) abstractions.Storage { return s }
func (s *terminalExportStorage) WithOwner(_ api.User) abstractions.Storage    { return s }

func (s *terminalExportStorage) UpdateEvaluationJobWithOutcome(id string, status *api.StatusEvent) (abstractions.EvaluationJobUpdateOutcome, error) {
	outcome, err := s.fakeStorage.UpdateEvaluationJobWithOutcome(id, status)
	if s.job != nil && s.job.Status != nil && status != nil && status.BenchmarkStatusEvent != nil {
		s.job.Status.State = api.OverallState(status.BenchmarkStatusEvent.Status)
		outcome.NewState = s.job.Status.State
	}
	return outcome, err
}

func TestHandleUpdateEvaluationSkipsCardExportWhenNotTerminal(t *testing.T) {
	t.Parallel()
	exporter := &recordingResultsExporter{cardURL: "https://example.com/card.json"}
	storage := &terminalExportStorage{
		fakeStorage: &fakeStorage{
			job: &api.EvaluationJobResource{
				Resource: api.EvaluationResource{Resource: api.Resource{ID: "job-1"}},
				Status: &api.EvaluationJobStatus{
					EvaluationJobState: api.EvaluationJobState{State: api.OverallStateRunning},
				},
			},
		},
	}
	h := handlers.New(storage, testhelpers.NewValidator(t), nil, nil, nil, nil, exporter, nil)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-running", logger, "test-user", "test-tenant")

	body := `{"benchmark_status_event":{"provider_id":"p1","id":"b1","status":"running"}}`
	req := &updateEvaluationRequest{
		bodyRequest: &bodyRequest{
			MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-1/events"),
			body:        []byte(body),
		},
		pathValues: map[string]string{"job_id": "job-1"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleUpdateEvaluation(ctx, req, resp)

	if recorder.Code != 204 {
		t.Fatalf("expected status 204, got %d body %s", recorder.Code, recorder.Body.String())
	}
	if exporter.called.Load() {
		t.Fatal("expected card export to be skipped for non-terminal job")
	}
}

func TestHandleUpdateEvaluationExportsCardOnTerminalTransition(t *testing.T) {
	t.Parallel()
	exporter := &recordingResultsExporter{cardURL: "https://example.com/card.json", done: make(chan struct{})}
	storage := &terminalExportStorage{
		fakeStorage: &fakeStorage{
			job: &api.EvaluationJobResource{
				Resource: api.EvaluationResource{Resource: api.Resource{ID: "job-1"}},
				Status: &api.EvaluationJobStatus{
					EvaluationJobState: api.EvaluationJobState{State: api.OverallStateRunning},
				},
			},
		},
	}
	h := handlers.New(storage, testhelpers.NewValidator(t), nil, nil, nil, nil, exporter, nil)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-completed", logger, "test-user", "test-tenant")

	body := `{"benchmark_status_event":{"provider_id":"p1","id":"b1","status":"completed"}}`
	req := &updateEvaluationRequest{
		bodyRequest: &bodyRequest{
			MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-1/events"),
			body:        []byte(body),
		},
		pathValues: map[string]string{"job_id": "job-1"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleUpdateEvaluation(ctx, req, resp)

	if recorder.Code != 204 {
		t.Fatalf("expected status 204, got %d body %s", recorder.Code, recorder.Body.String())
	}
	select {
	case <-exporter.done:
	case <-time.After(5 * time.Second):
		t.Fatal("export did not start")
	}
	if !exporter.called.Load() {
		t.Fatal("expected card export when job transitions to terminal state")
	}
}

func TestHandleUpdateEvaluationSkipsCardExportOnFailedTransition(t *testing.T) {
	t.Parallel()
	exporter := &recordingResultsExporter{cardURL: "https://example.com/card.json"}
	storage := &terminalExportStorage{
		fakeStorage: &fakeStorage{
			job: &api.EvaluationJobResource{
				Resource: api.EvaluationResource{Resource: api.Resource{ID: "job-1"}},
				Status: &api.EvaluationJobStatus{
					EvaluationJobState: api.EvaluationJobState{State: api.OverallStateRunning},
				},
			},
		},
	}
	h := handlers.New(storage, testhelpers.NewValidator(t), nil, nil, nil, nil, exporter, nil)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-failed", logger, "test-user", "test-tenant")

	body := `{"benchmark_status_event":{"provider_id":"p1","id":"b1","status":"failed"}}`
	req := &updateEvaluationRequest{
		bodyRequest: &bodyRequest{
			MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-1/events"),
			body:        []byte(body),
		},
		pathValues: map[string]string{"job_id": "job-1"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleUpdateEvaluation(ctx, req, resp)

	if recorder.Code != 204 {
		t.Fatalf("expected status 204, got %d body %s", recorder.Code, recorder.Body.String())
	}
	if exporter.called.Load() {
		t.Fatal("expected card export to be skipped when job transitions to failed")
	}
}

func TestHandleUpdateEvaluationSkipsCardExportWhenTerminalStateUnchanged(t *testing.T) {
	t.Parallel()
	exporter := &recordingResultsExporter{cardURL: "https://example.com/card.json"}
	storage := &terminalExportStorage{
		fakeStorage: &fakeStorage{
			job: &api.EvaluationJobResource{
				Resource: api.EvaluationResource{Resource: api.Resource{ID: "job-1"}},
				Status: &api.EvaluationJobStatus{
					EvaluationJobState: api.EvaluationJobState{State: api.OverallStateCompleted},
				},
			},
		},
	}
	h := handlers.New(storage, testhelpers.NewValidator(t), nil, nil, nil, nil, exporter, nil)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-completed-again", logger, "test-user", "test-tenant")

	body := `{"benchmark_status_event":{"provider_id":"p1","id":"b1","status":"completed"}}`
	req := &updateEvaluationRequest{
		bodyRequest: &bodyRequest{
			MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/job-1/events"),
			body:        []byte(body),
		},
		pathValues: map[string]string{"job_id": "job-1"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}

	h.HandleUpdateEvaluation(ctx, req, resp)

	if recorder.Code != 204 {
		t.Fatalf("expected status 204, got %d body %s", recorder.Code, recorder.Body.String())
	}
	if exporter.called.Load() {
		t.Fatal("expected card export to be skipped when terminal state is unchanged")
	}
}
