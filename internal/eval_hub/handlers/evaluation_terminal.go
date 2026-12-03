package handlers

import (
	"context"
	"errors"
	"log/slog"

	"github.com/eval-hub/eval-hub/internal/eval_hub/abstractions"
	"github.com/eval-hub/eval-hub/internal/eval_hub/messages"
	"github.com/eval-hub/eval-hub/internal/otel"
	"github.com/eval-hub/eval-hub/pkg/api"
)

func (h *Handlers) onEvaluationJobUpdated(
	ctx context.Context,
	storage abstractions.Storage,
	getJob func(context.Context) (*api.EvaluationJobResource, error),
	outcome abstractions.EvaluationJobUpdateOutcome,
	logger *slog.Logger,
) {
	if outcome.PreviousState == outcome.NewState {
		return
	}
	recordEvaluationJobUpdateMetrics(ctx, outcome)

	// The update is committed. Cancellation of the event request must not cancel
	// the handoff read; retain identity and tracing values with a separate bound.
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), exportStorageTimeout)
	job, err := getJob(readCtx)
	cancel()
	if err != nil || job == nil || job.Status == nil {
		if err != nil && logger != nil {
			logger.ErrorContext(ctx, "Failed to read evaluation job after update", "error", err)
		}
		var serviceErr abstractions.ServiceError
		if errors.As(err, &serviceErr) && serviceErr.MessageCode() == messages.ResourceNotFound {
			// Respect a racing hard delete; do not start terminal work from the snapshot.
			return
		}
		// Only the callback that committed the terminal transition can use the snapshot.
		// It predates later writes, such as resolved SHA persistence.
		job = outcome.TerminalJob
		if job == nil || job.Status == nil {
			return
		}
	}
	recordEvaluationJobDetailsAfterUpdate(ctx, job, outcome)
	if !outcome.BecameTerminal() {
		return
	}

	h.exportEvaluationResultsAsync(ctx, storage, job, logger)

	if h.runtime != nil && job.Results != nil {
		h.notifyThresholdViolations(ctx, job, logger)
	}

	if h.serviceConfig == nil || !h.serviceConfig.IsOTELJobContainerLogsEnabled() || h.runtime == nil {
		return
	}

	benchmarks, err := h.resolveJobBenchmarksForStorage(storage, job)
	if err != nil {
		if logger != nil {
			logger.WarnContext(ctx, "failed to resolve benchmarks for OTEL container log export",
				"job_id", job.Resource.ID,
				"error", err,
			)
		}
		return
	}

	otel.ExportJobContainerLogsAsync(ctx, h.runtime, job, benchmarks, logger)
}

// notifyThresholdViolations emits EvaluationThresholdViolated signals for every benchmark result
// that has a failing threshold test. Signals are best-effort: errors are absorbed by the runtime.
func (h *Handlers) notifyThresholdViolations(ctx context.Context, job *api.EvaluationJobResource, logger *slog.Logger) {
	for _, bench := range job.Results.Benchmarks {
		if bench.Test == nil || bench.Test.Pass {
			continue
		}
		if logger != nil {
			logger.InfoContext(ctx, "threshold violation detected",
				"job_id", job.Resource.ID,
				"benchmark_index", bench.BenchmarkIndex,
				"metric", bench.Test.PrimaryScoreMetric,
				"actual", bench.Test.PrimaryScore,
				"threshold", bench.Test.Threshold,
			)
		}
		h.runtime.NotifyThresholdViolation(ctx, job, bench.BenchmarkIndex, bench.Test.PrimaryScoreMetric, bench.Test.PrimaryScore, bench.Test.Threshold)
	}
}

func (h *Handlers) resolveJobBenchmarksForStorage(storage abstractions.Storage, job *api.EvaluationJobResource) ([]api.EvaluationBenchmarkConfig, error) {
	var collection *api.CollectionResource
	if job.Collection != nil && job.Collection.ID != "" {
		var err error
		collection, err = storage.GetCollection(job.Collection.ID)
		if err != nil {
			return nil, err
		}
	}
	return GetJobBenchmarks(job, collection)
}
