package sql

import (
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/pkg/api"
)

func TestServerGeneratedBenchmarkTimestamps(t *testing.T) {
	for _, tc := range []struct {
		nanos int
		want  api.DateTime
	}{
		{0, "2026-01-02T03:04:05Z"},
		{120000000, "2026-01-02T03:04:05.12Z"},
		{123456789, "2026-01-02T03:04:05.123456789Z"},
	} {
		now := time.Date(2026, 1, 2, 4, 4, 5, tc.nanos, time.FixedZone("UTC+1", 3600))
		var store sqlStorage
		var job api.EvaluationJobResource
		store.updateBenchmarkStatus(&job, &api.BenchmarkStatus{Status: api.StateRunning}, -1, now, false)
		if got := job.Status.Benchmarks[0].StartedAt; got != tc.want {
			t.Errorf("started_at = %q, want %q", got, tc.want)
		}

		completed := api.BenchmarkStatus{Status: api.StateCompleted}
		setBenchmarkCompletionTime(&completed, now)
		if got := completed.CompletedAt; got != tc.want {
			t.Errorf("completed_at = %q, want %q", got, tc.want)
		}
	}
}
