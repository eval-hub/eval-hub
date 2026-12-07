package features

import "testing"

func TestResponseShouldNotContainFieldAtJSONPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		body    string
		path    string
		wantErr bool
	}{
		{
			name: "field is absent",
			body: `{"results":{"benchmarks":[{"id":"throughput"}]}}`,
			path: "$.results.benchmarks[0].mlflow_run_id",
		},
		{
			name:    "field exists with a value unrelated to its name",
			body:    `{"results":{"benchmarks":[{"mlflow_run_id":"run-123"}]}}`,
			path:    "$.results.benchmarks[0].mlflow_run_id",
			wantErr: true,
		},
		{
			name:    "field exists with a null value",
			body:    `{"resource":{"mlflow_experiment_id":null}}`,
			path:    "$.resource.mlflow_experiment_id",
			wantErr: true,
		},
		{
			name: "parent path is absent",
			body: `{"status":{"state":"failed"}}`,
			path: "$.resource.mlflow_experiment_id",
		},
		{
			name:    "path expression is invalid",
			body:    `{"resource":{}}`,
			path:    "$[",
			wantErr: true,
		},
		{
			name: "wildcard path matches zero elements",
			body: `{"results":{"benchmarks":[{"id":"throughput"}]}}`,
			path: "$.results.benchmarks[*].mlflow_run_id",
		},
		{
			name:    "wildcard path matches one element with the field",
			body:    `{"results":{"benchmarks":[{"id":"throughput","mlflow_run_id":"run-123"}]}}`,
			path:    "$.results.benchmarks[*].mlflow_run_id",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tc := &scenarioConfig{body: []byte(tt.body)}
			err := tc.theResponseShouldNotContainFieldAtJSONPath(tt.path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("theResponseShouldNotContainFieldAtJSONPath(%q) err = %v, wantErr %t", tt.path, err, tt.wantErr)
			}
		})
	}
}
