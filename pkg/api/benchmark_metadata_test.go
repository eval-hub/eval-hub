package api_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/eval-hub/eval-hub/pkg/api"
)

func TestBenchmarkTestDataMarshalJSON(t *testing.T) {
	tests := []struct {
		name      string
		testData  api.BenchmarkTestData
		want      string
		mustAvoid string
	}{
		{
			name:      "omitted accepted_types renders as an empty array",
			testData:  api.BenchmarkTestData{Requirement: api.TestDataRequirementBundled},
			want:      `{"requirement":"bundled","accepted_types":[]}`,
			mustAvoid: "null",
		},
		{
			name:     "authored empty list renders as an empty array",
			testData: api.BenchmarkTestData{Requirement: api.TestDataRequirementGenerated, AcceptedTypes: []string{}},
			want:     `{"requirement":"generated","accepted_types":[]}`,
		},
		{
			name:     "populated list is preserved",
			testData: api.BenchmarkTestData{Requirement: api.TestDataRequirementRequired, AcceptedTypes: []string{api.TestDataTypeDataSet}},
			want:     `{"requirement":"required","accepted_types":["data_set"]}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data, err := json.Marshal(test.testData)
			if err != nil {
				t.Fatalf("MarshalJSON() error = %v", err)
			}
			if got := string(data); got != test.want {
				t.Fatalf("MarshalJSON() = %s, want %s", got, test.want)
			}
			if test.mustAvoid != "" && strings.Contains(string(data), test.mustAvoid) {
				t.Fatalf("MarshalJSON() = %s, must not contain %q", data, test.mustAvoid)
			}
		})
	}
}

func TestBenchmarkMetadataMarshalJSONNeverRendersNullAcceptedTypes(t *testing.T) {
	metadata := api.BenchmarkMetadata{
		SchemaVersion:     api.BenchmarkMetadataSchemaVersion,
		EvaluationTargets: []string{api.EvaluationTargetModel},
		TestData:          &api.BenchmarkTestData{Requirement: api.TestDataRequirementGenerated},
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		t.Fatalf("marshal metadata: %v", err)
	}
	if !strings.Contains(string(data), `"accepted_types":[]`) {
		t.Fatalf("metadata = %s, want an empty accepted_types array", data)
	}
}
