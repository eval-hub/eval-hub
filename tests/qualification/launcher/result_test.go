package main

import (
	"strings"
	"testing"
)

func validResultJSON(benchmark string, score float64) string {
	acc := score
	toolUse := 1.0
	if score == 0 {
		toolUse = 1.0
	}
	calls := `[{"task":1,"name":"lookup","ok":true},{"task":2,"name":"lookup","ok":true},{"task":3,"name":"lookup","ok":true}]`
	return `{"schema":"evalhub.reference-agent.result/v1","benchmark_id":"` + benchmark + `","model":"reference-model","num_examples_evaluated":3,` +
		`"metrics":[{"name":"accuracy","value":` + ftos(acc) + `},{"name":"tool_use_rate","value":` + ftos(toolUse) + `}],` +
		`"overall_score":` + ftos(score) + `,"tool_calls":` + calls + `}`
}

func ftos(v float64) string {
	switch v {
	case 1:
		return "1"
	case 0:
		return "0"
	case 1.0 / 3.0:
		return "0.3333333333333333"
	default:
		return "0.5"
	}
}

func TestParseAgentResultAcceptsValidDocument(t *testing.T) {
	for _, benchmark := range []string{benchmarkLocal, benchmarkRemote} {
		got, err := parseAgentResult([]byte(validResultJSON(benchmark, 1.0/3.0)), benchmark)
		if err != nil {
			t.Fatalf("parseAgentResult(%s): %v", benchmark, err)
		}
		if !got.SchemaValid || got.NumExamplesEvaluated != 3 || got.ToolUseRate != 1.0 {
			t.Fatalf("unexpected evidence: %+v", got)
		}
		if len(got.ToolCalls) != 3 {
			t.Fatalf("tool calls = %d, want 3", len(got.ToolCalls))
		}
		if accuracy := got.Accuracy; accuracy < 0.3333 || accuracy > 0.3334 {
			t.Fatalf("accuracy = %v", accuracy)
		}
	}
}

func TestParseAgentResultRejects(t *testing.T) {
	valid := validResultJSON(benchmarkLocal, 1)
	for name, document := range map[string]string{
		"wrong schema":        `{"schema":"evalhub.reference-agent.result/v2","benchmark_id":"agent-local-lookup","model":"reference-model","num_examples_evaluated":3,"metrics":[{"name":"accuracy","value":1},{"name":"tool_use_rate","value":1}],"overall_score":1,"tool_calls":[]}`,
		"wrong benchmark":     validResultJSON(benchmarkRemote, 1),
		"wrong model":         strings.Replace(valid, `"model":"reference-model"`, `"model":"other-model"`, 1),
		"wrong example count": strings.Replace(valid, `"num_examples_evaluated":3`, `"num_examples_evaluated":4`, 1),
		"score inconsistent":  strings.Replace(valid, `"overall_score":1`, `"overall_score":0.5`, 1),
		"duplicate metric":    strings.Replace(valid, `{"name":"accuracy","value":1}`, `{"name":"accuracy","value":1},{"name":"accuracy","value":1}`, 1),
		"unknown field":       `{"schema":"evalhub.reference-agent.result/v1","benchmark_id":"agent-local-lookup","model":"reference-model","num_examples_evaluated":3,"metrics":[{"name":"accuracy","value":1},{"name":"tool_use_rate","value":1}],"overall_score":1,"tool_calls":[],"extra":true}`,
		"duplicate tool task": strings.Replace(valid, `[{"task":1,"name":"lookup","ok":true}`, `[{"task":1,"name":"lookup","ok":true},{"task":1,"name":"lookup","ok":true}`, 1),
		"not JSON":            `{`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseAgentResult([]byte(document), benchmarkLocal); err == nil {
				t.Fatal("expected rejection")
			} else if strings.Contains(err.Error(), "agent-remote-lookup") || strings.Contains(err.Error(), document) {
				t.Fatalf("error leaks document contents: %v", err)
			}
		})
	}
}
