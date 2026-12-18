package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCollectionGenerationActionUnmarshalJSON(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{
			name:  "valid zero duration",
			input: `{"name":"model_call","outcome":"success","started_at":"2026-12-03T12:00:00Z","duration_ms":0}`,
		},
		{
			name:    "duration is required",
			input:   `{"name":"model_call","outcome":"success","started_at":"2026-12-03T12:00:00Z"}`,
			wantErr: "duration_ms is required",
		},
		{
			name:    "duration cannot be null",
			input:   `{"name":"model_call","outcome":"success","started_at":"2026-12-03T12:00:00Z","duration_ms":null}`,
			wantErr: "duration_ms is required",
		},
		{
			name:    "duration has an invalid JSON type",
			input:   `{"duration_ms":"invalid"}`,
			wantErr: "cannot unmarshal string",
		},
		{
			name:    "invalid action field type",
			input:   `{"name":1,"outcome":"success","started_at":"2026-12-03T12:00:00Z","duration_ms":0}`,
			wantErr: "cannot unmarshal number",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var action CollectionGenerationAction
			err := json.Unmarshal([]byte(test.input), &action)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("UnmarshalJSON() error = %v, want it to contain %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("UnmarshalJSON() error = %v", err)
			}
			if action.Name != "model_call" || action.Outcome != "success" || action.DurationMS != 0 {
				t.Fatalf("UnmarshalJSON() = %+v, want the valid zero-duration action", action)
			}
		})
	}
}
