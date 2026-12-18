package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/abstractions"
	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/eval_hub/evalcards"
	"github.com/eval-hub/eval-hub/internal/eval_hub/executioncontext"
	"github.com/eval-hub/eval-hub/internal/eval_hub/handlers"
	"github.com/eval-hub/eval-hub/internal/eval_hub/metrics"
	"github.com/eval-hub/eval-hub/internal/eval_hub/storage"
	"github.com/eval-hub/eval-hub/internal/eval_hub/workloads"
	"github.com/eval-hub/eval-hub/internal/testhelpers"
	"github.com/eval-hub/eval-hub/pkg/api"
	"github.com/eval-hub/eval-hub/pkg/cards"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

const callbackJobID = "overlap-job"
const callbackTenant = api.Tenant("overlap-tenant")
const callbackSHA = "0123456789abcdef0123456789abcdef01234567"

type callbackStorage struct {
	abstractions.Storage
	ctx         context.Context
	afterCommit func(int, abstractions.EvaluationJobUpdateOutcome)
	onRead      func(context.Context, *api.EvaluationJobResource, error) (*api.EvaluationJobResource, error)
}

func (s callbackStorage) WithContext(ctx context.Context) abstractions.Storage {
	s.ctx = ctx
	s.Storage = s.Storage.WithContext(ctx)
	return s
}
func (s callbackStorage) WithLogger(logger *slog.Logger) abstractions.Storage {
	s.Storage = s.Storage.WithLogger(logger)
	return s
}
func (s callbackStorage) WithTenant(tenant api.Tenant) abstractions.Storage {
	s.Storage = s.Storage.WithTenant(tenant)
	return s
}
func (s callbackStorage) WithOwner(owner api.User) abstractions.Storage {
	s.Storage = s.Storage.WithOwner(owner)
	return s
}
func (s callbackStorage) WithWorkloadType(workloadType workloads.Type) abstractions.Storage {
	s.Storage = s.Storage.WithWorkloadType(workloadType)
	return s
}
func (s callbackStorage) GetEvaluationJob(id string) (*api.EvaluationJobResource, error) {
	job, err := s.Storage.GetEvaluationJob(id)
	if s.onRead != nil {
		return s.onRead(s.ctx, job, err)
	}
	return job, err
}
func (s callbackStorage) UpdateEvaluationJobWithOutcome(id string, event *api.StatusEvent) (abstractions.EvaluationJobUpdateOutcome, error) {
	outcome, err := s.Storage.UpdateEvaluationJobWithOutcome(id, event)
	if err == nil && s.afterCommit != nil {
		s.afterCommit(event.BenchmarkStatusEvent.BenchmarkIndex, outcome)
	}
	return outcome, err
}

type callbackEffects struct {
	logsRuntime
	exports    atomic.Int32
	logFetches atomic.Int32
	cleanups   atomic.Int32
	violations []int
	phases     []int
	exportSHA  atomic.Value
}

func (e *callbackEffects) WithLogger(*slog.Logger) abstractions.Runtime     { return e }
func (e *callbackEffects) WithContext(context.Context) abstractions.Runtime { return e }
func (e *callbackEffects) NotifyJobPhaseTransition(_ context.Context, _ *api.EvaluationJobResource, index int, _ api.State) {
	e.phases = append(e.phases, index)
}
func (e *callbackEffects) NotifyThresholdViolation(_ context.Context, _ *api.EvaluationJobResource, index int, _ string, _, _ float32) {
	e.violations = append(e.violations, index)
}
func (e *callbackEffects) StreamEvaluationLogs(*api.EvaluationJobResource, []api.EvaluationBenchmarkConfig, *int, api.EvaluationLogOptions, io.Writer) error {
	e.logFetches.Add(1)
	return nil
}
func (e *callbackEffects) DeleteEvaluationJobResources(*api.EvaluationJobResource) error {
	e.cleanups.Add(1)
	return nil
}
func (e *callbackEffects) Export(_ context.Context, job *api.EvaluationJobResource, _ *cards.EvaluationCard) (evalcards.ExportResult, error) {
	e.exports.Add(1)
	if ref := job.Benchmarks[len(job.Benchmarks)-1].TestDataRef; ref != nil && ref.Git != nil {
		e.exportSHA.Store(ref.ResolvedSHA)
	}
	return evalcards.ExportResult{}, nil
}

func newCallbackJob(t *testing.T, scoped abstractions.Storage, state api.OverallState, benchmarks int) {
	t.Helper()
	threshold := float32(0.5)
	job := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{Resource: api.Resource{
			ID: callbackJobID, Tenant: callbackTenant, Owner: "owner", CreatedAt: time.Now().Add(-time.Minute),
		}},
		Status: &api.EvaluationJobStatus{EvaluationJobState: api.EvaluationJobState{State: state}},
	}
	for i := range benchmarks {
		event := callbackEvent(i, api.StateRunning).BenchmarkStatusEvent
		job.Benchmarks = append(job.Benchmarks, api.EvaluationBenchmarkConfig{
			Ref: api.Ref{ID: event.ID}, ProviderID: event.ProviderID,
			PrimaryScore: &api.PrimaryScore{Metric: "score"},
			PassCriteria: &api.PassCriteria{Threshold: &threshold},
			TestDataRef:  &api.TestDataRef{Git: &api.GitTestDataRef{URL: "https://example.com/data.git"}},
		})
	}
	if err := scoped.CreateEvaluationJob(job); err != nil {
		t.Fatal(err)
	}
}

func callbackEvent(index int, state api.State) *api.StatusEvent {
	event := &api.BenchmarkStatusEvent{ID: "bench-a", ProviderID: "provider-a", BenchmarkIndex: index, Status: state}
	score := 0.25
	if index == 1 {
		event.ID, event.ProviderID, score = "bench-b", "provider-b", 0.75
	}
	if state == api.StateCompleted {
		event.Metrics = map[string]any{"score": score}
		event.StartedAt = api.DateTimeToString(time.Now().Add(-time.Minute))
	}
	return &api.StatusEvent{BenchmarkStatusEvent: event}
}

func newCallbackStorage(t *testing.T) abstractions.Storage {
	t.Helper()
	database := map[string]any{"driver": "sqlite", "url": "file:callback-overlap?mode=memory&cache=shared"}
	store, err := storage.NewStorage(&database, nil, nil, false, false, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store.WithTenant(callbackTenant).WithOwner("owner")
}

type callbackRequestKey struct{}

func sendCallback(h *handlers.Handlers, transport string, event *api.StatusEvent) error {
	ctx := context.WithValue(context.Background(), callbackRequestKey{}, event.BenchmarkStatusEvent.BenchmarkIndex)
	execCtx := executioncontext.NewExecutionContext(ctx, "event", slog.New(slog.DiscardHandler), "owner", callbackTenant)
	if transport == "runtime" {
		return handlers.NewRuntimeStorageForTest(h, execCtx).UpdateEvaluationJob(callbackJobID, event)
	}
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	request := &updateEvaluationRequest{
		bodyRequest: &bodyRequest{
			MockRequest: createMockRequest("POST", "/api/v1/evaluations/jobs/"+callbackJobID+"/events"),
			body:        body,
		},
		pathValues: map[string]string{"job_id": callbackJobID},
	}
	recorder := httptest.NewRecorder()
	h.HandleUpdateEvaluation(execCtx, request, MockResponseWrapper{recorder: recorder})
	if recorder.Code != http.StatusNoContent {
		return errors.New(recorder.Result().Status + ": " + recorder.Body.String())
	}
	return nil
}

func callbackHandlers(t *testing.T, wrapped callbackStorage, effects *callbackEffects) *handlers.Handlers {
	t.Helper()
	cfg := &config.Config{OTEL: &config.OTELConfig{Enabled: true, EnableLogs: true, EnableJobContainerLogs: true}}
	return handlers.New(wrapped, testhelpers.NewValidator(t), effects, nil, nil, cfg, effects, nil)
}

func callbackMetrics(t *testing.T) *metric.ManualReader {
	t.Helper()
	reader := metric.NewManualReader()
	provider := metric.NewMeterProvider(metric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	otel.SetMeterProvider(provider)
	if err := metrics.Init(); err != nil {
		t.Fatal(err)
	}
	return reader
}

type callbackMetric struct {
	name, tenant, label string
}

func assertCallbackMetrics(t *testing.T, reader *metric.ManualReader, baseline, want map[callbackMetric]int64) {
	t.Helper()
	for key, value := range readCallbackMetrics(t, reader) {
		if delta := value - baseline[key]; delta != want[key] {
			t.Errorf("metric %v delta = %d, want %d", key, delta, want[key])
		}
		delete(want, key)
	}
	for key, delta := range want {
		if delta != 0 {
			t.Errorf("metric %v missing, want delta %d", key, delta)
		}
	}
}

func readCallbackMetrics(t *testing.T, reader *metric.ManualReader) map[callbackMetric]int64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatal(err)
	}
	values := make(map[callbackMetric]int64)
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case "evalhub.evaluation_job_completions", "evalhub.evaluation_job_actions", "evalhub.eval.job_state_transitions",
				"evalhub.eval.active_jobs", "evalhub.eval.queue_depth", "evalhub.eval.benchmark_completions":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					label := func(k attribute.Key) string {
						value, _ := dp.Attributes.Value(k)
						return value.AsString()
					}
					key := callbackMetric{name: m.Name}
					switch m.Name {
					case "evalhub.evaluation_job_actions":
						key.tenant, key.label = label("tenant"), label("action")
					case "evalhub.evaluation_job_completions":
						key.tenant, key.label = label("tenant"), label("state")
					case "evalhub.eval.active_jobs", "evalhub.eval.queue_depth":
						key.tenant = label("tenant")
					default:
						key.label = label("status")
					}
					values[key] += dp.Value
				}
			case "evalhub.eval.job_duration", "evalhub.eval.benchmark_duration":
				for _, dp := range m.Data.(metricdata.Histogram[float64]).DataPoints {
					label, _ := dp.Attributes.Value("provider")
					values[callbackMetric{name: m.Name, label: label.AsString()}] += int64(dp.Count)
				}
			}
		}
	}
	return values
}

func TestOverlappingEvaluationCancellations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newCallbackStorage(t)
		newCallbackJob(t, store, api.OverallStatePending, 1)
		reader := callbackMetrics(t)
		metrics.IncActiveJobs(context.Background(), callbackTenant.String())
		metrics.IncQueueDepth(context.Background(), callbackTenant.String())
		baseline := readCallbackMetrics(t, reader)

		arrived, release := make(chan struct{}), make(chan struct{})
		resume := sync.OnceFunc(func() { close(release) })
		defer resume()
		effects := &callbackEffects{}
		h := callbackHandlers(t, callbackStorage{Storage: store, onRead: func(ctx context.Context, job *api.EvaluationJobResource, err error) (*api.EvaluationJobResource, error) {
			if err != nil || job == nil || job.Status == nil || job.Status.State != api.OverallStatePending {
				t.Errorf("expected a pending job before cancellation, got job=%+v err=%v", job, err)
			}
			if ctx.Value(callbackRequestKey{}) == 0 {
				close(arrived)
				<-release
			}
			return job, err
		}}, effects)
		cancel := func(index int) error {
			ctx := context.WithValue(context.Background(), callbackRequestKey{}, index)
			// A local request can omit the tenant even when the stored job has one.
			execCtx := executioncontext.NewExecutionContext(ctx, "cancel", slog.New(slog.DiscardHandler), "owner", "")
			recorder := httptest.NewRecorder()
			h.HandleCancelEvaluation(execCtx, newCancelRequest(callbackJobID, false), MockResponseWrapper{recorder: recorder})
			if recorder.Code != http.StatusNoContent {
				return errors.New(recorder.Result().Status + ": " + recorder.Body.String())
			}
			return nil
		}
		first := make(chan error, 1)
		go func() { first <- cancel(0) }()
		awaitCallbackPause(t, arrived, first)
		secondErr := cancel(1)
		resume()
		if firstErr := <-first; firstErr != nil || secondErr != nil {
			t.Fatalf("cancel requests: first=%v second=%v", firstErr, secondErr)
		}

		job, err := store.GetEvaluationJob(callbackJobID)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status.State != api.OverallStateCancelled {
			t.Errorf("persisted state = %s, want cancelled", job.Status.State)
		}
		if got := effects.cleanups.Load(); got != 1 {
			t.Errorf("runtime cleanup calls = %d, want 1", got)
		}
		assertCallbackMetrics(t, reader, baseline, map[callbackMetric]int64{
			{name: "evalhub.evaluation_job_actions", tenant: callbackTenant.String(), label: "cancelled"}:     1,
			{name: "evalhub.evaluation_job_completions", tenant: callbackTenant.String(), label: "cancelled"}: 1,
			{name: "evalhub.eval.job_state_transitions", label: "cancelled"}:                                  1,
			{name: "evalhub.eval.active_jobs", tenant: callbackTenant.String()}:                               -1,
			{name: "evalhub.eval.queue_depth", tenant: callbackTenant.String()}:                               -1,
			{name: "evalhub.eval.job_duration", label: "provider-a"}:                                          1,
		})
	})
}

func TestOverlappingBenchmarkCallbacks(t *testing.T) {
	for _, transport := range []string{"http", "runtime"} {
		t.Run(transport, func(t *testing.T) {
			t.Run("terminal processing", func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					testTerminalCallbackOverlap(t, newCallbackStorage(t), transport, nil)
				})
			})
			t.Run("delayed running metrics", func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					testDelayedRunningMetrics(t, newCallbackStorage(t), transport)
				})
			})
		})
	}
	t.Run("http pending pre-reads", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			testPendingCallbackReads(t, newCallbackStorage(t))
		})
	})
	t.Run("unavailable handoff", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			transport string
			failure   callbackHandoffFailure
		}{
			{name: "http read error", transport: "http", failure: callbackHandoffFailure{err: errors.New("read failed")}},
			{name: "runtime read error", transport: "runtime", failure: callbackHandoffFailure{err: errors.New("read failed")}},
			{name: "nil job", transport: "runtime"},
			{name: "nil status", transport: "runtime", failure: callbackHandoffFailure{job: &api.EvaluationJobResource{}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					testTerminalCallbackOverlap(t, newCallbackStorage(t), tc.transport, &tc.failure)
				})
			})
		}
	})
}

type callbackHandoffFailure struct {
	job *api.EvaluationJobResource
	err error
}

func testTerminalCallbackOverlap(t *testing.T, store abstractions.Storage, transport string, failure *callbackHandoffFailure) {
	t.Helper()
	newCallbackJob(t, store, api.OverallStateRunning, 2)
	reader := callbackMetrics(t)
	metrics.IncActiveJobs(context.Background(), callbackTenant.String())
	baseline := readCallbackMetrics(t, reader)
	committed, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	var outcomes [2]abstractions.EvaluationJobUpdateOutcome
	handoffReads := 0
	effects := &callbackEffects{}
	h := callbackHandlers(t, callbackStorage{
		Storage: store,
		afterCommit: func(index int, outcome abstractions.EvaluationJobUpdateOutcome) {
			outcomes[index] = outcome
			if index == 0 {
				close(committed)
				<-release
			}
		},
		onRead: func(ctx context.Context, job *api.EvaluationJobResource, err error) (*api.EvaluationJobResource, error) {
			// Leave the HTTP pre-read and the earlier callback's reads healthy.
			if ctx.Value(callbackRequestKey{}) == 1 && outcomes[1].BecameTerminal() {
				handoffReads++
				if handoffReads == 1 && failure != nil {
					return failure.job, failure.err
				}
			}
			return job, err
		},
	}, effects)

	aDone := make(chan error, 1)
	go func() { aDone <- sendCallback(h, transport, callbackEvent(0, api.StateCompleted)) }()
	awaitCallbackPause(t, committed, aDone)
	event := callbackEvent(1, api.StateCompleted)
	if transport == "http" {
		event.BenchmarkStatusEvent.JobMeta = &api.JobMeta{ResolvedSHA: callbackSHA}
	}
	bErr := sendCallback(h, transport, event)
	resume()
	if aErr := <-aDone; aErr != nil || bErr != nil {
		t.Fatalf("callback A: %v, callback B: %v", aErr, bErr)
	}
	synctest.Wait() // Both callbacks have returned and their async workers have finished.
	if handoffReads != 1 {
		t.Errorf("terminal handoff reads = %d, want 1", handoffReads)
	}
	assertCallbackOutcome(t, outcomes[0], api.OverallStateRunning, api.OverallStateRunning)
	assertCallbackOutcome(t, outcomes[1], api.OverallStateRunning, api.OverallStateCompleted)

	job, err := store.GetEvaluationJob(callbackJobID)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status.State != api.OverallStateCompleted || len(job.Status.Benchmarks) != 2 ||
		job.Status.Benchmarks[0].Status != api.StateCompleted || job.Status.Benchmarks[1].Status != api.StateCompleted ||
		job.Results == nil || len(job.Results.Benchmarks) != 2 {
		t.Fatalf("expected both benchmark completions to persist: status=%+v results=%+v", job.Status, job.Results)
	}
	if effects.exports.Load() != 1 || effects.logFetches.Load() != 1 ||
		len(effects.violations) != 1 || effects.violations[0] != 0 {
		t.Errorf("terminal effects: %d exports, %d log fetches, violations for %v",
			effects.exports.Load(), effects.logFetches.Load(), effects.violations)
	}
	if transport == "http" {
		if len(effects.phases) != 2 || effects.phases[0] != 1 || effects.phases[1] != 0 {
			t.Errorf("phase notifications = %v, want one for each HTTP event", effects.phases)
		}
		wantSHA := callbackSHA
		if failure != nil {
			wantSHA = "" // Snapshot predates SHA persistence.
		}
		if got := effects.exportSHA.Load(); got != wantSHA {
			t.Errorf("export saw resolved SHA %v, want %q", got, wantSHA)
		}
	}
	assertCallbackMetrics(t, reader, baseline, map[callbackMetric]int64{
		{name: "evalhub.evaluation_job_completions", tenant: callbackTenant.String(), label: "completed"}: 1,
		{name: "evalhub.eval.job_state_transitions", label: "completed"}:                                  2,
		{name: "evalhub.eval.active_jobs", tenant: callbackTenant.String()}:                               -1,
		{name: "evalhub.eval.job_duration", label: "provider-a"}:                                          1,
		{name: "evalhub.eval.job_duration", label: "provider-b"}:                                          1,
		{name: "evalhub.eval.benchmark_completions", label: "completed"}:                                  2,
		{name: "evalhub.eval.benchmark_duration", label: "provider-a"}:                                    1,
		{name: "evalhub.eval.benchmark_duration", label: "provider-b"}:                                    1,
	})
}

func testDelayedRunningMetrics(t *testing.T, store abstractions.Storage, transport string) {
	t.Helper()
	newCallbackJob(t, store, api.OverallStatePending, 1)
	reader := callbackMetrics(t)
	metrics.IncActiveJobs(context.Background(), callbackTenant.String())
	metrics.IncQueueDepth(context.Background(), callbackTenant.String())
	baseline := readCallbackMetrics(t, reader)
	committed, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	var outcomes []abstractions.EvaluationJobUpdateOutcome
	h := callbackHandlers(t, callbackStorage{Storage: store, afterCommit: func(_ int, outcome abstractions.EvaluationJobUpdateOutcome) {
		outcomes = append(outcomes, outcome)
		if len(outcomes) == 1 {
			close(committed)
			<-release
		}
	}}, &callbackEffects{})
	aDone := make(chan error, 1)
	go func() { aDone <- sendCallback(h, transport, callbackEvent(0, api.StateRunning)) }()
	awaitCallbackPause(t, committed, aDone)
	bErr := sendCallback(h, transport, callbackEvent(0, api.StateCompleted))
	resume()
	if aErr := <-aDone; aErr != nil || bErr != nil {
		t.Fatalf("callback A: %v, callback B: %v", aErr, bErr)
	}
	synctest.Wait()
	assertCallbackOutcome(t, outcomes[0], api.OverallStatePending, api.OverallStateRunning)
	assertCallbackOutcome(t, outcomes[1], api.OverallStateRunning, api.OverallStateCompleted)
	assertCallbackMetrics(t, reader, baseline, map[callbackMetric]int64{
		{name: "evalhub.evaluation_job_completions", tenant: callbackTenant.String(), label: "completed"}: 1,
		{name: "evalhub.eval.job_state_transitions", label: "running"}:                                    1,
		{name: "evalhub.eval.job_state_transitions", label: "completed"}:                                  1,
		{name: "evalhub.eval.active_jobs", tenant: callbackTenant.String()}:                               -1,
		{name: "evalhub.eval.queue_depth", tenant: callbackTenant.String()}:                               -1,
		{name: "evalhub.eval.job_duration", label: "provider-a"}:                                          1,
		{name: "evalhub.eval.benchmark_completions", label: "completed"}:                                  1,
	})
}

func testPendingCallbackReads(t *testing.T, store abstractions.Storage) {
	t.Helper()
	newCallbackJob(t, store, api.OverallStatePending, 2)
	reader := callbackMetrics(t)
	metrics.IncQueueDepth(context.Background(), callbackTenant.String())
	baseline := readCallbackMetrics(t, reader)
	arrived := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	release := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	done := [2]chan error{make(chan error, 1), make(chan error, 1)}
	var resume [2]func()
	for i := range resume {
		resume[i] = sync.OnceFunc(func() { close(release[i]) })
		defer resume[i]()
	}
	var readState [2]api.OverallState
	var firstRead [2]bool
	var outcomes [2]abstractions.EvaluationJobUpdateOutcome
	h := callbackHandlers(t, callbackStorage{Storage: store,
		onRead: func(ctx context.Context, job *api.EvaluationJobResource, err error) (*api.EvaluationJobResource, error) {
			index := ctx.Value(callbackRequestKey{}).(int)
			if !firstRead[index] {
				firstRead[index] = true
				if err == nil && job != nil && job.Status != nil {
					readState[index] = job.Status.State
				}
				close(arrived[index])
				<-release[index]
			}
			return job, err
		},
		afterCommit: func(index int, outcome abstractions.EvaluationJobUpdateOutcome) { outcomes[index] = outcome },
	}, &callbackEffects{})
	for i := range done {
		go func() { done[i] <- sendCallback(h, "http", callbackEvent(i, api.StateRunning)) }()
	}
	for i := range arrived {
		awaitCallbackPause(t, arrived[i], done[i])
	}
	for i := range release {
		resume[i]()
		if err := <-done[i]; err != nil {
			t.Errorf("callback %d: %v", i, err)
		}
		if readState[i] != api.OverallStatePending {
			t.Errorf("callback %d pre-read saw %q, want pending", i, readState[i])
		}
	}
	assertCallbackOutcome(t, outcomes[0], api.OverallStatePending, api.OverallStateRunning)
	assertCallbackOutcome(t, outcomes[1], api.OverallStateRunning, api.OverallStateRunning)
	assertCallbackMetrics(t, reader, baseline, map[callbackMetric]int64{
		{name: "evalhub.eval.job_state_transitions", label: "running"}:      2,
		{name: "evalhub.eval.queue_depth", tenant: callbackTenant.String()}: -1,
	})
}

func awaitCallbackPause(t *testing.T, arrived <-chan struct{}, done <-chan error) {
	t.Helper()
	select {
	case <-arrived:
	case err := <-done:
		t.Fatalf("callback returned before its pause: %v", err)
	}
}

func assertCallbackOutcome(t *testing.T, got abstractions.EvaluationJobUpdateOutcome, from, to api.OverallState) {
	t.Helper()
	if got.PreviousState != from || got.NewState != to {
		t.Errorf("committed outcome = %+v, want %s → %s", got, from, to)
	}
}
