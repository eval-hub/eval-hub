package sql_test

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eval-hub/eval-hub/internal/eval_hub/abstractions"
	"github.com/eval-hub/eval-hub/internal/eval_hub/common"
	"github.com/eval-hub/eval-hub/internal/eval_hub/generation"
	"github.com/eval-hub/eval-hub/internal/eval_hub/messages"
	"github.com/eval-hub/eval-hub/internal/eval_hub/workloads"
	"github.com/eval-hub/eval-hub/pkg/api"
)

func TestEvaluationJobUpdateOutcome(t *testing.T) {
	databaseName := getDBName()
	store, err := getTestStorage(t, drivers[0], databaseName)
	if err != nil {
		t.Fatal(err)
	}
	tenant := api.Tenant(common.GUID())
	scoped := store.WithTenant(tenant).WithOwner("owner")
	config := api.EvaluationJobConfig{Benchmarks: []api.EvaluationBenchmarkConfig{{Ref: api.Ref{ID: "bench"}, ProviderID: "provider"}}}
	event := &api.StatusEvent{BenchmarkStatusEvent: &api.BenchmarkStatusEvent{ID: "bench", ProviderID: "provider", Status: api.StateRunning}}

	for _, tc := range []struct {
		name  string
		event *api.StatusEvent
	}{
		{name: "nil event"},
		{name: "missing benchmark status event", event: &api.StatusEvent{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outcome, err := scoped.UpdateEvaluationJobWithOutcome(common.GUID(), tc.event)
			assertRejectedUpdate(t, outcome, err, messages.RequestValidationFailed)
		})
	}

	for _, tc := range []struct {
		name  string
		state api.OverallState
		code  *messages.MessageCode
	}{
		{"empty state", "", messages.InternalServerError},
		{"unknown state", "unknown", messages.InternalServerError},
		{"terminal state", api.OverallStateCompleted, messages.JobCanNotBeUpdated},
		{"same state", api.OverallStateRunning, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := postProcessingTestJob(common.GUID(), tenant, config)
			job.Status.State = tc.state
			if err := scoped.CreateEvaluationJob(job); err != nil {
				t.Fatal(err)
			}

			outcome, err := scoped.UpdateEvaluationJobWithOutcome(job.Resource.ID, event)
			if tc.code == nil {
				assertUpdateOutcome(t, outcome, err, tc.state, tc.state)
				return
			}
			assertRejectedUpdate(t, outcome, err, tc.code)
			stored, err := scoped.GetEvaluationJob(job.Resource.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.Status.State != tc.state || len(stored.Status.Benchmarks) != 0 || stored.Results != nil {
				t.Fatalf("rejected update changed job: status=%+v results=%+v", stored.Status, stored.Results)
			}
		})
	}

	t.Run("tenant scoping and error-only wrapper", func(t *testing.T) {
		job := postProcessingTestJob(common.GUID(), tenant, config)
		if err := scoped.CreateEvaluationJob(job); err != nil {
			t.Fatal(err)
		}
		outcome, err := scoped.WithTenant("other-tenant").UpdateEvaluationJobWithOutcome(job.Resource.ID, event)
		assertRejectedUpdate(t, outcome, err, messages.ResourceNotFound)

		if err := scoped.UpdateEvaluationJob(job.Resource.ID, event); err != nil {
			t.Fatal(err)
		}
		stored, err := scoped.GetEvaluationJob(job.Resource.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Status.State != api.OverallStateRunning {
			t.Fatalf("wrapper persisted state %q, want running", stored.Status.State)
		}
	})

	t.Run("post-write service error rolls back", func(t *testing.T) {
		source := postProcessingTestJob(common.GUID(), tenant, config)
		job := postProcessingTestJob(common.GUID(), tenant, postProcessingTestConfig(source.Resource.ID))
		for _, resource := range []*api.EvaluationJobResource{source, job} {
			if err := scoped.CreateEvaluationJob(resource); err != nil {
				t.Fatal(err)
			}
		}

		outcome, err := scoped.UpdateEvaluationJobWithOutcome(job.Resource.ID, postProcessingCompletion())
		assertRejectedUpdate(t, outcome, err, messages.PostProcessingSourceNotCompleted)
		stored, err := scoped.GetEvaluationJob(job.Resource.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Status.State != api.OverallStatePending || len(stored.Status.Benchmarks) != 0 || stored.Results != nil {
			t.Fatalf("completion did not roll back: status=%+v results=%+v", stored.Status, stored.Results)
		}
	})

	t.Run("retry returns the committed transition", testEvaluationUpdateOutcomeAfterRetry)

	t.Run("generation", func(t *testing.T) {
		testGenerationUpdateOutcome(t, scoped.WithWorkloadType(workloads.CollectionGeneration), tenant, databaseName)
	})
}

func testGenerationUpdateOutcome(t *testing.T, scoped abstractions.Storage, tenant api.Tenant, databaseName string) {
	t.Helper()
	const owner api.User = "owner"
	provider := createCatalogProvider(t, scoped, tenant, owner)
	t.Run("progress and completion", func(t *testing.T) {
		id := createRunningGenerationJob(t, scoped, tenant, owner)
		progress := &api.StatusEvent{BenchmarkStatusEvent: &api.BenchmarkStatusEvent{
			ProviderID: generation.ProviderID, ID: generation.BenchmarkID, Status: api.StateRunning,
			CollectionGenerationProgress: &api.CollectionGenerationProgressEvent{Sequence: 2, Phase: "finalization"},
		}}
		outcome, err := scoped.UpdateEvaluationJobWithOutcome(id, progress)
		assertUpdateOutcome(t, outcome, err, api.OverallStateRunning, api.OverallStateRunning)

		event := proposalEvent(t, provider, "bench-a", nil)
		outcome, err = scoped.UpdateEvaluationJobWithOutcome(id, event)
		assertUpdateOutcome(t, outcome, err, api.OverallStateRunning, api.OverallStateCompleted)
		if event.BenchmarkStatusEvent.Status != api.StateCompleted {
			t.Fatalf("caller event status = %q, want completed", event.BenchmarkStatusEvent.Status)
		}
		stored, err := scoped.GetEvaluationJob(id)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Status.State != api.OverallStateCompleted || stored.Status.CollectionGenerationProgress.Sequence != 2 {
			t.Fatalf("generation progress or completion did not persist: %+v", stored.Status)
		}
	})

	t.Run("normalized completion", func(t *testing.T) {
		id := createRunningGenerationJob(t, scoped, tenant, owner)
		event := proposalEvent(t, provider, "not-in-catalog", nil)
		outcome, err := scoped.UpdateEvaluationJobWithOutcome(id, event)
		assertUpdateOutcome(t, outcome, err, api.OverallStateRunning, api.OverallStateFailed)
		if event.BenchmarkStatusEvent.Status != api.StateFailed {
			t.Fatalf("caller event status = %q, want failed", event.BenchmarkStatusEvent.Status)
		}
		stored, err := scoped.GetEvaluationJob(id)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Status.State != api.OverallStateFailed || stored.Status.Benchmarks[0].Status != api.StateFailed {
			t.Fatalf("normalized failure did not persist: %+v", stored.Status)
		}
	})

	t.Run("failed write leaves proposal untouched", func(t *testing.T) {
		id := createRunningGenerationJob(t, scoped, tenant, owner)
		db, err := sql.Open("sqlite", getDBInMemoryURL(databaseName))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		_, err = db.ExecContext(t.Context(), `CREATE TRIGGER reject_generation_failure BEFORE UPDATE ON evaluations
			WHEN NEW.status = 'failed' BEGIN SELECT RAISE(ABORT, 'forced failure write rejection'); END;`)
		if err != nil {
			t.Fatal(err)
		}

		event := proposalEvent(t, provider, "not-in-catalog", nil)
		outcome, err := scoped.UpdateEvaluationJobWithOutcome(id, event)
		assertRejectedUpdate(t, outcome, err, messages.DatabaseOperationFailed)
		if !strings.Contains(err.Error(), "forced failure write rejection") {
			t.Fatalf("expected the normalized failure write to reach SQLite, got %v", err)
		}
		if event.BenchmarkStatusEvent.Status != api.StateCompleted {
			t.Fatalf("caller event status = %q, want original completed proposal", event.BenchmarkStatusEvent.Status)
		}
		stored, err := scoped.GetEvaluationJob(id)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Status.State != api.OverallStateRunning || stored.Results != nil {
			t.Fatalf("failed write changed job: status=%+v results=%+v", stored.Status, stored.Results)
		}
	})
}

func assertUpdateOutcome(t *testing.T, got abstractions.EvaluationJobUpdateOutcome, err error, from, to api.OverallState) {
	t.Helper()
	if err != nil || got.PreviousState != from || got.NewState != to {
		t.Fatalf("update outcome = (%+v, %v), want %s → %s", got, err, from, to)
	}
}

func assertRejectedUpdate(t *testing.T, got abstractions.EvaluationJobUpdateOutcome, err error, code *messages.MessageCode) {
	t.Helper()
	var serviceErr abstractions.ServiceError
	if got != (abstractions.EvaluationJobUpdateOutcome{}) || !errors.As(err, &serviceErr) || serviceErr.MessageCode() != code {
		t.Fatalf("update outcome = (%+v, %v), want zero outcome with %v", got, err, code)
	}
}
