package features

import "testing"

func TestMetricMatchesDeclaredMetric(t *testing.T) {
	tests := []struct {
		name           string
		providerID     string
		benchmark      map[string]any
		actualMetric   string
		declaredMetric string
		want           bool
	}{
		{
			name:           "exact metric name matches for any provider",
			providerID:     "inspect",
			actualMetric:   "accuracy",
			declaredMetric: "accuracy",
			want:           true,
		},
		{
			name:           "prefixed metric does not match for other providers",
			providerID:     "inspect",
			actualMetric:   "task.accuracy",
			declaredMetric: "accuracy",
			want:           false,
		},
		{
			name:       "MTEB metric matches when its task was evaluated",
			providerID: "mteb",
			benchmark: map[string]any{
				"additional_info": map[string]any{
					"num_examples_by_task": map[string]any{"STS12": 2},
				},
			},
			actualMetric:   "STS12.test.main_score",
			declaredMetric: "main_score",
			want:           true,
		},
		{
			name:       "MTEB metric does not match an unrequested task",
			providerID: "mteb",
			benchmark: map[string]any{
				"additional_info": map[string]any{
					"num_examples_by_task": map[string]any{"STS12": 2},
				},
			},
			actualMetric:   "STS14.test.main_score",
			declaredMetric: "main_score",
			want:           false,
		},
		{
			name:       "MTEB prefix must match a task boundary",
			providerID: "mteb",
			benchmark: map[string]any{
				"additional_info": map[string]any{
					"num_examples_by_task": map[string]any{"STS12": 2},
				},
			},
			actualMetric:   "STS120.test.main_score",
			declaredMetric: "main_score",
			want:           false,
		},
		{
			name:           "MTEB prefixed metric does not match without evaluated task metadata",
			providerID:     "mteb",
			actualMetric:   "STS12.test.main_score",
			declaredMetric: "main_score",
			want:           false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := metricMatchesDeclaredMetric(tt.providerID, tt.benchmark, tt.actualMetric, tt.declaredMetric)
			if got != tt.want {
				t.Errorf("metricMatchesDeclaredMetric() = %t, want %t", got, tt.want)
			}
		})
	}
}
