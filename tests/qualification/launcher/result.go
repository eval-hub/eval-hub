package main

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"math"
)

// agentResultSchema is the only result document the launcher accepts.
const agentResultSchema = "evalhub.reference-agent.result/v1"

type agentMetric struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
}

type agentResult struct {
	Schema    string        `json:"schema"`
	Benchmark string        `json:"benchmark_id"`
	Model     string        `json:"model"`
	Count     int           `json:"num_examples_evaluated"`
	Metrics   []agentMetric `json:"metrics"`
	Score     float64       `json:"overall_score"`
	Calls     []struct {
		Task int    `json:"task"`
		Name string `json:"name"`
		OK   bool   `json:"ok"`
	} `json:"tool_calls"`
}

func metricByName(metrics []agentMetric, name string) (float64, bool) {
	value, found := 0.0, false
	for _, m := range metrics {
		if m.Name == name {
			if found {
				return 0, false // duplicate metric
			}
			value, found = m.Value, true
		}
	}
	return value, found
}

func scoreInRange(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1
}

// parseAgentResult validates the bounded result document and reduces it to
// the evidence-safe subset. Errors identify the violated constraint only —
// they never quote document contents.
func parseAgentResult(raw []byte, benchmark string) (*resultEvidence, error) {
	var document agentResult
	if err := json.Unmarshal(raw, &document, json.RejectUnknownMembers(true)); err != nil {
		if errors.Is(err, jsontext.ErrDuplicateName) {
			return nil, checkError("result document contains a duplicate field")
		}
		return nil, checkError("result document is not the expected schema")
	}
	if document.Schema != agentResultSchema {
		return nil, checkError("result schema is not evalhub.reference-agent.result/v1")
	}
	if document.Benchmark != benchmark {
		return nil, checkError("result benchmark does not match the requested benchmark")
	}
	if document.Model != "reference-model" {
		return nil, checkError("result model is not the fixed reference-model alias")
	}
	if document.Count != 3 {
		return nil, checkError("result must report exactly 3 evaluated examples")
	}
	accuracy, ok := metricByName(document.Metrics, "accuracy")
	if !ok || !scoreInRange(accuracy) {
		return nil, checkError("result accuracy metric is missing or out of range")
	}
	toolUse, ok := metricByName(document.Metrics, "tool_use_rate")
	if !ok || !scoreInRange(toolUse) {
		return nil, checkError("result tool_use_rate metric is missing or out of range")
	}
	if !scoreInRange(document.Score) {
		return nil, checkError("result overall_score is out of range")
	}
	// The deterministic scorer sets overall_score equal to accuracy.
	if math.Abs(document.Score-accuracy) > 1e-9 {
		return nil, checkError("result overall_score does not match the accuracy metric")
	}
	seen := map[int]struct{}{}
	calls := make([]toolCallEvidence, 0, len(document.Calls))
	for _, call := range document.Calls {
		if call.Task < 1 || call.Task > 3 {
			return nil, checkError("result tool call task is out of range")
		}
		if call.Name != "lookup" {
			return nil, checkError("result tool call is not a lookup call")
		}
		if _, duplicate := seen[call.Task]; duplicate {
			return nil, checkError("result contains a duplicate tool call task")
		}
		seen[call.Task] = struct{}{}
		calls = append(calls, toolCallEvidence{Task: call.Task, Name: call.Name, OK: call.OK})
	}
	return &resultEvidence{
		SchemaValid:          true,
		Schema:               agentResultSchema,
		BenchmarkID:          document.Benchmark,
		NumExamplesEvaluated: document.Count,
		OverallScore:         document.Score,
		Accuracy:             accuracy,
		ToolUseRate:          toolUse,
		ToolCalls:            calls,
	}, nil
}
