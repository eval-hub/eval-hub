package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/agent/loop"
	"github.com/eval-hub/eval-hub/internal/collectiondesign"
	"github.com/eval-hub/eval-hub/internal/eval_hub/generation"
	"github.com/eval-hub/eval-hub/internal/guardrails"
	"github.com/eval-hub/eval-hub/pkg/api"
)

type modelFunc func(context.Context, loop.ModelRequest) (loop.ModelResponse, error)

func (f modelFunc) Complete(ctx context.Context, request loop.ModelRequest) (loop.ModelResponse, error) {
	return f(ctx, request)
}

type fakeCatalog struct {
	catalogSnapshot
	providerReads    int
	collectionReads  int
	details          int
	providersError   error
	collectionsError error
	beforeRead       func(*fakeCatalog)
}

func (f *fakeCatalog) ListProviders(ctx context.Context, offset, limit int) (collectiondesign.Page[api.ProviderResource], error) {
	f.providerReads++
	if f.beforeRead != nil {
		f.beforeRead(f)
	}
	if f.providersError != nil {
		return collectiondesign.Page[api.ProviderResource]{}, f.providersError
	}
	return f.catalogSnapshot.ListProviders(ctx, offset, limit)
}

func (f *fakeCatalog) ListCollections(ctx context.Context, offset, limit int) (collectiondesign.Page[api.CollectionResource], error) {
	f.collectionReads++
	if f.collectionsError != nil {
		return collectiondesign.Page[api.CollectionResource]{}, f.collectionsError
	}
	return f.catalogSnapshot.ListCollections(ctx, offset, limit)
}

func (f *fakeCatalog) GetProvider(_ context.Context, id string) (api.ProviderResource, error) {
	f.details++
	for _, provider := range f.providers {
		if provider.Resource.ID == id {
			return provider, nil
		}
	}
	return api.ProviderResource{}, errors.New("missing provider")
}

func jobSnapshot(t *testing.T) generation.JobConfig {
	t.Helper()
	request, err := generation.NormalizeRequest(api.CollectionGenerationRequest{
		EvaluationGoal: "Evaluate toxicity", Model: api.ModelRef{
			Name: "generator", URL: "https://private-model.example/v1", Auth: &api.ModelAuth{SecretRef: "private-secret"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error or value: %+v", err)
	}
	budget, err := loop.DefaultPresets().Resolve(loop.EffortStandard, loop.DefaultHardLimits())
	if err != nil {
		t.Fatalf("unexpected error or value: %+v", err)
	}
	return generation.JobConfig{Request: request, Limits: budget.Limits, ReasoningEffort: "medium"}
}

func testCatalog() *fakeCatalog {
	provider := api.ProviderResource{Resource: api.Resource{ID: "safety"}, ProviderConfig: api.ProviderConfig{
		Runtime: &api.Runtime{K8s: &api.K8sRuntime{Image: "test-image"}},
	}}
	for _, suffix := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		provider.Benchmarks = append(provider.Benchmarks, api.BenchmarkResource{
			ID: "toxicity-" + suffix, Name: "Toxicity " + suffix, Domains: []string{"safety"},
			Metrics: []string{"risk"}, PrimaryScore: &api.PrimaryScore{Metric: "risk", LowerIsBetter: true},
			Tasks: []string{"safety_classification"}, Tags: []string{"toxicity"},
			Metadata: &api.BenchmarkMetadata{SchemaVersion: 1, EvaluationTargets: []string{"model"}},
		})
	}
	provider.Benchmarks = append(provider.Benchmarks, api.BenchmarkResource{
		ID: "unrelated", Name: "Algebra", Domains: []string{"math"},
	})
	threshold := float32(0.2)
	return &fakeCatalog{catalogSnapshot: catalogSnapshot{
		providers: []api.ProviderResource{provider},
		collections: []api.CollectionResource{
			{Resource: api.Resource{ID: "curated", Owner: "system"}, CollectionConfig: api.CollectionConfig{
				Benchmarks: []api.CollectionBenchmarkConfig{{
					Ref: api.Ref{ID: "toxicity-a"}, ProviderID: "safety", Weight: 2,
					Parameters:   map[string]any{"judge_model": "", "num_examples": float64(10)},
					PassCriteria: &api.PassCriteria{Threshold: &threshold},
					PrimaryScore: &api.PrimaryScore{Metric: "risk", LowerIsBetter: true},
				}},
			}},
			{Resource: api.Resource{ID: "custom", Owner: "someone-else", Tenant: "test-tenant"}, CollectionConfig: api.CollectionConfig{
				Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "toxicity-a"}, ProviderID: "safety", Parameters: map[string]any{"judge_model": "private-judge"}}},
			}},
		},
	}}
}

func testDraft(ids ...string) draft {
	proposal := draft{
		Collection: api.CollectionConfig{
			Name: "Model title", Description: "Model description", Domains: []string{"safety"},
		},
		Rationale: "Measure toxicity across the selected tasks.",
	}
	for _, id := range ids {
		proposal.Collection.Benchmarks = append(proposal.Collection.Benchmarks,
			api.CollectionBenchmarkConfig{Ref: api.Ref{ID: id}, ProviderID: "safety"})
		proposal.Explanation.SelectedBenchmarks = append(proposal.Explanation.SelectedBenchmarks, reason(id))
	}
	return proposal
}

func reason(id string) api.CollectionGenerationBenchmarkReason {
	return api.CollectionGenerationBenchmarkReason{ProviderID: "safety", ID: id, Reason: "Measures toxicity relevant to this goal."}
}

func finalResponse(t *testing.T, value any) loop.ModelResponse {
	t.Helper()
	wire, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("unexpected error or value: %+v", err)
	}
	return loop.ModelResponse{Message: loop.Message{Content: string(wire)}}
}

func toolResponse(name, args string) loop.ModelResponse {
	return loop.ModelResponse{FinishReason: "tool_calls", Message: loop.Message{ToolCalls: []loop.ToolCall{{
		ID: name, Type: "function", Function: loop.FunctionCall{Name: name, Arguments: args},
	}}}}
}

func passGuardrail(context.Context, string) (string, error) { return "", nil }

func assertTimedActions(t *testing.T, actions []api.CollectionGenerationAction) map[string]int {
	t.Helper()
	counts := make(map[string]int, len(actions))
	for _, action := range actions {
		if action.Name == "" || (action.Outcome != "success" && action.Outcome != "error") || action.DurationMS < 0 {
			t.Fatalf("invalid action record: %+v", action)
		}
		if _, err := api.DateTimeFromString(action.StartedAt); err != nil {
			t.Fatalf("invalid action start time in %+v: %v", action, err)
		}
		counts[action.Name]++
	}
	return counts
}

func TestActionTimingUsesProgressEventTimesAndClampsNegativeDuration(t *testing.T) {
	t.Parallel()
	startedAt := time.Date(2026, time.December, 3, 12, 0, 0, 0, time.FixedZone("test", -5*60*60))

	fallback := timingFromProgressEvent(loop.ProgressEvent{At: startedAt})
	if !fallback.startedAt.Equal(startedAt.UTC()) {
		t.Fatalf("fallback start time = %s, want %s", fallback.startedAt, startedAt.UTC())
	}
	if duration := fallback.durationMS(); duration < 0 {
		t.Fatalf("fallback duration = %dms, want nonnegative", duration)
	}

	missingTimes := timingFromProgressEvent(loop.ProgressEvent{})
	if missingTimes.startedAt.IsZero() || missingTimes.start.IsZero() {
		t.Fatalf("missing event times should fall back to the local clock: %+v", missingTimes)
	}

	measured := timingFromProgressEvent(loop.ProgressEvent{
		StartedAt: startedAt,
		Duration:  1250 * time.Millisecond,
	})
	if !measured.startedAt.Equal(startedAt.UTC()) || measured.durationMS() != 1250 {
		t.Fatalf("measured timing = %+v with %dms, want UTC start and 1250ms", measured, measured.durationMS())
	}

	negative := timingFromProgressEvent(loop.ProgressEvent{StartedAt: startedAt, Duration: -time.Millisecond})
	if duration := negative.durationMS(); duration != 0 {
		t.Fatalf("negative measured duration = %dms, want it clamped to zero", duration)
	}
}

func TestRunnerCompletesPostableProposalWithoutModelToolCalls(t *testing.T) {
	t.Parallel()
	snapshot := jobSnapshot(t)
	snapshot.Request.CollectionName = "Requested title"
	snapshot.Request.CollectionDescription = "Requested description"
	snapshot.Request.MaxBenchmarks = 2
	source := testCatalog()
	proposal := testDraft("toxicity-b", "toxicity-a")
	proposal.Explanation.SelectedBenchmarks[0].Reason = strings.Repeat("測", api.MaxCollectionGenerationReasonLength)
	slices.Reverse(proposal.Explanation.SelectedBenchmarks)
	for _, suffix := range []string{"h", "g", "f", "e", "d", "c"} {
		proposal.Explanation.RejectedBenchmarks = append(proposal.Explanation.RejectedBenchmarks, reason("toxicity-"+suffix))
	}
	var phases []string
	var checked string
	runner := Runner{
		Catalog: source, Guardrail: passGuardrail,
		OutputGuardrail: func(_ context.Context, text string) (string, error) {
			checked = text
			return "", nil
		},
		Model: modelFunc(func(_ context.Context, request loop.ModelRequest) (loop.ModelResponse, error) {
			checkEqual(t, 3, len(request.Tools))
			checkEqual(t, "medium", request.ReasoningEffort)
			checkEqual(t, "generator", request.Model)
			if strings.Contains(request.Messages[2].Content, "Requested title") || strings.Contains(request.Messages[2].Content, "Requested description") {
				t.Fatal("unchecked collection metadata entered the model prompt")
			}
			if strings.Contains(request.Messages[2].Content, "private-secret") {
				t.Fatalf("unexpected contents: %+v", request.Messages[2].Content)
			}
			if strings.Contains(request.Messages[2].Content, "private-model.example") {
				t.Fatalf("unexpected contents: %+v", request.Messages[2].Content)
			}
			if !strings.Contains(request.Messages[2].Content, "toxicity-a") {
				t.Fatalf("unexpected contents: %+v", request.Messages[2].Content)
			}
			if strings.Contains(request.Messages[2].Content, "toxicity-h") {
				t.Fatalf("unexpected contents: %+v", request.Messages[2].Content)
			}
			return finalResponse(t, proposal), nil
		}),
		Progress: func(_ context.Context, phase, _ string) error {
			phases = append(phases, phase)
			return nil
		},
	}
	result, failure := runner.Run(context.Background(), snapshot)
	if failure != nil {
		t.Fatalf("unexpected error or value: %+v", failure)
	}
	if err := generation.ValidateResult(snapshot.Request, result); err != nil {
		t.Fatal(err)
	}
	counts := assertTimedActions(t, result.Actions)
	if counts["model_call"] != 1 || counts["guardrails_check"] != 1 || counts["guardrails_output_check"] != 1 ||
		counts["search_benchmarks"] != 1 || counts["validate_proposal"] != 2 || counts["resolve_runtime_requirements"] != 1 ||
		counts["calibrate_proposal"] != 1 || counts["finalize_proposal"] != 1 {
		t.Fatalf("expected one timed model call and each fixed workflow action, got %v", counts)
	}
	for _, field := range []string{"Requested title", "Requested description", `"judge_model":""`, `"unresolved_requirements"`} {
		if !strings.Contains(checked, field) {
			t.Errorf("output check omitted %q", field)
		}
	}
	if strings.Contains(checked, "private-judge") || strings.Contains(checked, `"yaml"`) {
		t.Fatal("output check included unevaluated candidate data or duplicate serialization")
	}
	checkEqual(t, "Requested title", result.Collection.Name)
	checkEqual(t, "Requested description", result.Collection.Description)
	checkEqual(t, "toxicity-b", result.Explanation.SelectedBenchmarks[0].ID)
	checkEqual(t, strings.Repeat("測", api.MaxCollectionGenerationReasonLength), result.Explanation.SelectedBenchmarks[0].Reason)
	checkEqual(t, 5, len(result.Explanation.RejectedBenchmarks))
	checkEqual(t, "toxicity-c", result.Explanation.RejectedBenchmarks[0].ID)
	checkEqual(t, "toxicity-g", result.Explanation.RejectedBenchmarks[4].ID)
	if result.Collection.Benchmarks[0].PassCriteria != nil {
		t.Fatalf("unexpected error or value: %+v", result.Collection.Benchmarks[0].PassCriteria)
	}
	checkEqual(t, map[string]any{"judge_model": "", "num_examples": float64(10)}, result.Collection.Benchmarks[1].Parameters)
	calibrated := result.Collection.Benchmarks[1]
	if calibrated.PassCriteria == nil || calibrated.PassCriteria.Threshold == nil || *calibrated.PassCriteria.Threshold != 0.2 ||
		calibrated.Weight != 2 || calibrated.PrimaryScore == nil || !calibrated.PrimaryScore.LowerIsBetter {
		t.Fatalf("did not preserve comparable calibration evidence: %+v", calibrated)
	}
	if !strings.Contains(result.Rationale, "safety/toxicity-a: supply a judge") {
		t.Fatalf("unexpected contents: %+v", result.Rationale)
	}
	checkEqual(t, []api.CollectionGenerationRuntimeRequirement{{
		ProviderID: "safety", ID: "toxicity-a", Kind: "model_dependency",
		Action: "configure", Parameter: "judge_model",
		Message: "supply a judge model name and configure its connection before running.",
	}}, result.Explanation.UnresolvedRequirements)
	if !strings.Contains(result.Rationale, "does not establish all runtime prerequisites") {
		t.Fatalf("unexpected contents: %+v", result.Rationale)
	}
	if strings.Contains(result.YAML, "private-judge") {
		t.Fatalf("unexpected contents: %+v", result.YAML)
	}
	checkEqual(t, []string{"guardrails", "guardrails", "catalog_discovery", "catalog_discovery", "model_generation", "model_generation", "validation", "validation", "validation", "validation", "validation", "validation", "finalization", "finalization", "finalization"}, phases)
	checkEqual(t, 2, source.providerReads)
	checkEqual(t, 0, source.details)
}

func TestRunnerCallsCatalogToolsAndCorrectsUnverifiedDraft(t *testing.T) {
	t.Parallel()
	source := testCatalog()
	snapshot := jobSnapshot(t)
	snapshot.Request.ProviderFilter = "safety"
	calls := 0
	bad := testDraft("toxicity-a")
	bad.Collection.Benchmarks[0].PrimaryScore = &api.PrimaryScore{Metric: "invented_metric"}
	runner := Runner{
		Catalog: source, Guardrail: passGuardrail, OutputGuardrail: passGuardrail,
		Model: modelFunc(func(_ context.Context, request loop.ModelRequest) (loop.ModelResponse, error) {
			calls++
			last := request.Messages[len(request.Messages)-1].Content
			switch calls {
			case 1:
				return toolResponse(searchBenchmarks, `{"domain":"safety","tag":"toxicity","task":"safety_classification","capability":"model","limit":1}`), nil
			case 2:
				if !strings.Contains(last, "toxicity-a") {
					t.Fatalf("unexpected contents: %+v", last)
				}
				if !strings.Contains(last, `"next_offset":1`) {
					t.Fatalf("unexpected contents: %+v", last)
				}
				return toolResponse(getProviderDetails, `{"provider_id":"safety","offset":1,"limit":1}`), nil
			case 3:
				if !strings.Contains(last, "toxicity-b") {
					t.Fatalf("unexpected contents: %+v", last)
				}
				if !strings.Contains(last, `"lower_is_better":true`) {
					t.Fatalf("unexpected contents: %+v", last)
				}
				return toolResponse(listCollections, `{"limit":2}`), nil
			case 4:
				if !strings.Contains(last, "curated") {
					t.Fatalf("unexpected contents: %+v", last)
				}
				if !strings.Contains(last, "custom") {
					t.Fatalf("unexpected contents: %+v", last)
				}
				if strings.Contains(last, "private-judge") {
					t.Fatalf("unexpected contents: %+v", last)
				}
				return finalResponse(t, bad), nil
			case 5:
				if !strings.Contains(last, "metric_not_advertised") {
					t.Fatalf("unexpected contents: %+v", last)
				}
				if strings.Contains(last, "invented_metric") {
					t.Fatalf("unexpected contents: %+v", last)
				}
				return finalResponse(t, testDraft("toxicity-a")), nil
			default:
				return loop.ModelResponse{}, errors.New("unexpected model call")
			}
		}),
	}
	result, failure := runner.Run(context.Background(), snapshot)
	if failure != nil {
		t.Fatalf("unexpected error or value: %+v", failure)
	}
	checkEqual(t, 5, calls)
	checkEqual(t, 1, source.details)
	checkEqual(t, 2, source.collectionReads)
	counts := assertTimedActions(t, result.Actions)
	if counts["model_call"] != 5 || counts[searchBenchmarks] < 1 || counts[getProviderDetails] != 1 || counts[listCollections] < 2 {
		t.Fatalf("expected timed model calls and tool/workflow actions, got %v", counts)
	}
	validationFailed := false
	for _, action := range result.Actions {
		if action.Name == "validate_proposal" && action.Outcome == "error" {
			validationFailed = true
			break
		}
	}
	if !validationFailed {
		t.Fatalf("expected a failed validation action in %+v", result.Actions)
	}
}

func TestRunnerStopsBeforeModelWhenGateOrCatalogCannotAdmit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, code, category string
		configure            func(*Runner, *fakeCatalog, *generation.JobConfig)
		noCatalog            bool
	}{
		{"guardrails blocked", "guardrails_rejected", "topic_relevance", func(r *Runner, _ *fakeCatalog, _ *generation.JobConfig) {
			r.Guardrail = func(context.Context, string) (string, error) { return "topic_relevance", nil }
		}, true},
		{"guardrails missing", "guardrails_unavailable", "", func(r *Runner, _ *fakeCatalog, _ *generation.JobConfig) {
			r.Guardrail = nil
		}, true},
		{"catalog missing", "workload_failed", "", func(r *Runner, _ *fakeCatalog, _ *generation.JobConfig) {
			r.Catalog = nil
		}, true},
		{"invalid effort budget", "workload_failed", "", func(_ *Runner, _ *fakeCatalog, s *generation.JobConfig) {
			s.Limits.MaxIterations = 0
		}, true},
		{"invalid generation options", "validation_failed", "", func(_ *Runner, _ *fakeCatalog, s *generation.JobConfig) {
			s.Request.MaxBenchmarks = -1
		}, true},
		{"guardrails unavailable", "guardrails_unavailable", "", func(r *Runner, _ *fakeCatalog, _ *generation.JobConfig) {
			r.Guardrail = func(context.Context, string) (string, error) { return "", errors.New("private upstream response") }
		}, true},
		{"unknown guardrail category", "guardrails_unavailable", "", func(r *Runner, _ *fakeCatalog, _ *generation.JobConfig) {
			r.Guardrail = func(context.Context, string) (string, error) { return "unknown", nil }
		}, true},
		{"off topic", "no_relevant_benchmarks", "", func(_ *Runner, _ *fakeCatalog, s *generation.JobConfig) {
			s.Request.EvaluationGoal = "Organize my favorite recipes into a searchable collection"
		}, false},
		{"generic collection with no evaluation intent", "no_relevant_benchmarks", "", func(_ *Runner, _ *fakeCatalog, s *generation.JobConfig) {
			s.Request.EvaluationGoal = "Make a new collection"
		}, false},
		{"off-topic request with an incidental catalog match", "no_relevant_benchmarks", "", func(_ *Runner, _ *fakeCatalog, s *generation.JobConfig) {
			s.Request.EvaluationGoal = "Write a story about toxicity"
		}, false},
		{"target type alone does not establish relevance", "no_relevant_benchmarks", "", func(_ *Runner, c *fakeCatalog, s *generation.JobConfig) {
			s.Request.EvaluationGoal = "Evaluate an AI agent for legal contract review"
			for i := range c.providers[0].Benchmarks {
				c.providers[0].Benchmarks[i].Metadata = &api.BenchmarkMetadata{SchemaVersion: 1, EvaluationTargets: []string{"agent"}}
			}
		}, false},
		{"invalid provider filter", "validation_failed", "", func(_ *Runner, _ *fakeCatalog, s *generation.JobConfig) {
			s.Request.ProviderFilter = "not-visible"
		}, false},
		{"provider filter excludes the matches", "no_relevant_benchmarks", "", func(_ *Runner, c *fakeCatalog, s *generation.JobConfig) {
			c.providers = append(c.providers, api.ProviderResource{Resource: api.Resource{ID: "math"}, ProviderConfig: api.ProviderConfig{
				Benchmarks: []api.BenchmarkResource{{ID: "algebra", Name: "Math"}},
			}})
			s.Request.ProviderFilter = "math"
		}, false},
		{"adapter explicitly unavailable", "guardrails_rejected", "unsupported_capability", func(_ *Runner, c *fakeCatalog, _ *generation.JobConfig) {
			c.providers[0].Runtime.K8s = nil
		}, false},
		{"unsupported explicit target", "guardrails_rejected", "unsupported_capability", func(_ *Runner, _ *fakeCatalog, s *generation.JobConfig) {
			s.Request.EvaluationGoal = "Evaluate toxicity of an AI agent"
		}, false},
		{"agent safety goal rejects model-only benchmarks", "guardrails_rejected", "unsupported_capability", func(_ *Runner, _ *fakeCatalog, s *generation.JobConfig) {
			s.Request.EvaluationGoal = "Assess agent safety and tool-use risks"
		}, false},
		{"catalog unavailable", "tool_failed", "", func(_ *Runner, c *fakeCatalog, _ *generation.JobConfig) {
			c.providersError = errors.New("private upstream response")
		}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			source, snapshot := testCatalog(), jobSnapshot(t)
			runner := Runner{Catalog: source, Guardrail: passGuardrail, OutputGuardrail: passGuardrail, Model: modelFunc(func(context.Context, loop.ModelRequest) (loop.ModelResponse, error) {
				t.Fatal("model was contacted on a preflight failure")
				return loop.ModelResponse{}, nil
			})}
			tc.configure(&runner, source, &snapshot)
			result, failure := runner.Run(context.Background(), snapshot)
			if failure == nil {
				t.Fatal("expected a generation failure")
			}
			checkEqual(t, 0, len(result.Collection.Benchmarks))
			checkEqual(t, tc.code, failure.Code)
			checkEqual(t, tc.category, failure.Category)
			if strings.Contains(failure.Message, "private upstream response") {
				t.Fatalf("unexpected contents: %+v", failure.Message)
			}
			if tc.noCatalog {
				checkEqual(t, 0, source.providerReads)
			}
			checkEqual(t, 0, source.details)
			checkEqual(t, 0, source.collectionReads)
		})
	}
}

func TestRunnerStopsAfterProgressReportingFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		phase  string
		action string
		calls  int
	}{
		{phase: "guardrails"},
		{phase: "guardrails", action: "guardrails_check"},
		{phase: "catalog_discovery"},
		{phase: "catalog_discovery", action: searchBenchmarks},
		{phase: "model_generation"},
		{phase: "validation", calls: 1},
		{phase: "validation", action: "validate_proposal", calls: 1},
		{phase: "validation", action: "resolve_runtime_requirements", calls: 1},
		{phase: "validation", action: "calibrate_proposal", calls: 1},
		{phase: "finalization", calls: 1},
		{phase: "finalization", action: "finalize_proposal", calls: 1},
		{phase: "finalization", action: "guardrails_output_check", calls: 1},
	} {
		t.Run(tc.phase+"/"+tc.action, func(t *testing.T) {
			calls, failures := 0, 0
			runner := Runner{
				Catalog: testCatalog(), Guardrail: passGuardrail, OutputGuardrail: passGuardrail,
				Model: modelFunc(func(context.Context, loop.ModelRequest) (loop.ModelResponse, error) {
					calls++
					return finalResponse(t, testDraft("toxicity-a")), nil
				}),
				Progress: func(_ context.Context, phase, action string) error {
					if phase == tc.phase && action == tc.action {
						failures++
						return errors.New("private progress callback error")
					}
					return nil
				},
			}
			result, failure := runner.Run(context.Background(), jobSnapshot(t))
			if failure == nil || failure.Code != "workload_failed" || strings.Contains(failure.Message, "private progress") {
				t.Fatalf("unexpected generation failure: %+v", failure)
			}
			checkEqual(t, 0, len(result.Collection.Benchmarks))
			checkEqual(t, tc.calls, calls)
			checkEqual(t, 1, failures)
		})
	}
}

func TestRunnerStopsWhenReportingFailedCatalogDiscovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		configure func(*fakeCatalog, *generation.JobConfig)
	}{
		{
			name: "provider listing fails",
			configure: func(catalog *fakeCatalog, _ *generation.JobConfig) {
				catalog.providersError = errors.New("private catalog error")
			},
		},
		{
			name: "unsupported capability",
			configure: func(catalog *fakeCatalog, _ *generation.JobConfig) {
				catalog.providers[0].Runtime.K8s = nil
			},
		},
		{
			name: "no relevant benchmarks",
			configure: func(_ *fakeCatalog, snapshot *generation.JobConfig) {
				snapshot.Request.EvaluationGoal = "Organize my favorite recipes into a searchable collection"
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := testCatalog()
			snapshot := jobSnapshot(t)
			tc.configure(catalog, &snapshot)
			progressFailures := 0
			runner := Runner{
				Catalog: catalog, Guardrail: passGuardrail,
				Model: modelFunc(func(context.Context, loop.ModelRequest) (loop.ModelResponse, error) {
					t.Fatal("model should not be called when catalog discovery fails")
					return loop.ModelResponse{}, nil
				}),
				Progress: func(_ context.Context, phase, action string) error {
					if phase == "catalog_discovery" && action == searchBenchmarks {
						progressFailures++
						return errors.New("private progress error")
					}
					return nil
				},
			}

			_, failure := runner.Run(context.Background(), snapshot)
			if failure == nil || failure.Code != "workload_failed" || strings.Contains(failure.Message, "private progress") {
				t.Fatalf("unexpected failure after progress callback error: %+v", failure)
			}
			checkEqual(t, 1, progressFailures)
		})
	}
}

func TestSessionReviewStopsWhenReportingFailedValidationActions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		setup      func(*session, *fakeCatalog, *draft)
		failing    string
		failOnCall int
	}{
		{
			name: "provider recheck fails",
			setup: func(_ *session, catalog *fakeCatalog, _ *draft) {
				catalog.providersError = errors.New("private catalog error")
			},
			failing: "validate_proposal",
		},
		{
			name: "benchmark changes after discovery",
			setup: func(job *session, catalog *fakeCatalog, _ *draft) {
				candidates, issue := discover(catalog.providers, job.options)
				if issue != "" {
					t.Fatalf("initial discovery issue = %q", issue)
				}
				job.baseline = indexCandidates(candidates)
				catalog.providers[0].Benchmarks[0].ID = "toxicity-a-renamed"
			},
			failing: "validate_proposal",
		},
		{
			name: "relevant catalog entries disappear",
			setup: func(job *session, catalog *fakeCatalog, _ *draft) {
				candidates, issue := discover(catalog.providers, job.options)
				if issue != "" {
					t.Fatalf("initial discovery issue = %q", issue)
				}
				job.baseline = indexCandidates(candidates)
				for i := range catalog.providers[0].Benchmarks {
					benchmark := &catalog.providers[0].Benchmarks[i]
					benchmark.Name = "Algebra"
					benchmark.Domains = []string{"math"}
					benchmark.Tasks = []string{"algebra"}
					benchmark.Tags = []string{"algebra"}
				}
			},
			failing: "validate_proposal",
		},
		{
			name: "provider becomes unavailable after discovery",
			setup: func(job *session, catalog *fakeCatalog, _ *draft) {
				candidates, issue := discover(catalog.providers, job.options)
				if issue != "" {
					t.Fatalf("initial discovery issue = %q", issue)
				}
				job.baseline = indexCandidates(candidates)
				catalog.providers[0].Runtime.K8s = nil
			},
			failing: "validate_proposal",
		},
		{
			name: "collection lookup fails",
			setup: func(_ *session, catalog *fakeCatalog, _ *draft) {
				catalog.collectionsError = errors.New("private collection error")
			},
			failing: "list_collections",
		},
		{
			name:    "collection lookup action reporting fails",
			failing: "list_collections",
		},
		{
			name:       "final validation action reporting fails",
			failing:    "validate_proposal",
			failOnCall: 2,
		},
		{
			name: "runtime default cannot be verified",
			setup: func(_ *session, _ *fakeCatalog, proposal *draft) {
				proposal.Collection.Benchmarks[0].Parameters = map[string]any{"unadvertised": "value"}
			},
			failing: "resolve_runtime_requirements",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := testCatalog()
			snapshot := jobSnapshot(t)
			options, err := collectiondesign.ParseOptions(snapshot.Request.EvaluationGoal, snapshot.Request.ProviderFilter,
				fmt.Sprint(snapshot.Request.MaxBenchmarks), snapshot.Request.Strictness)
			if err != nil {
				t.Fatalf("parse test options: %v", err)
			}
			proposal := testDraft("toxicity-a")
			progressFailures := 0
			job := &session{request: snapshot.Request, options: options}
			job.runner = Runner{
				Catalog: catalog,
				Progress: func(_ context.Context, phase, action string) error {
					if phase == "validation" && action == tc.failing {
						progressFailures++
						if tc.failOnCall == 0 || progressFailures == tc.failOnCall {
							return errors.New("private progress error")
						}
					}
					return nil
				},
			}
			if tc.setup != nil {
				tc.setup(job, catalog, &proposal)
			}
			wire, err := json.Marshal(proposal)
			if err != nil {
				t.Fatal(err)
			}

			_, err = job.review(context.Background(), string(wire))
			var failure generationFailure
			if !errors.As(err, &failure) || failure.code != "workload_failed" || strings.Contains(err.Error(), "private progress") {
				t.Fatalf("review error = %v, want sanitized workload failure", err)
			}
			wantProgressFailures := tc.failOnCall
			if wantProgressFailures == 0 {
				wantProgressFailures = 1
			}
			checkEqual(t, wantProgressFailures, progressFailures)
		})
	}
}

func TestSessionCorrectionReportsValidationActionFailure(t *testing.T) {
	t.Parallel()
	job := session{runner: Runner{Progress: func(_ context.Context, phase, action string) error {
		if phase == "validation" && action == "validate_proposal" {
			return errors.New("private progress error")
		}
		return nil
	}}}

	_, err := job.correct(context.Background(), []finding{{Code: "invalid_draft_json"}}, beginAction())
	var failure generationFailure
	if !errors.As(err, &failure) || failure.code != "workload_failed" || strings.Contains(err.Error(), "private progress") {
		t.Fatalf("correction error = %v, want sanitized workload failure", err)
	}
}

func TestRunnerReportsOutputGuardrailRejectionAsFailure(t *testing.T) {
	t.Parallel()
	runner := Runner{
		Catalog: testCatalog(), Guardrail: passGuardrail,
		OutputGuardrail: func(context.Context, string) (string, error) {
			return "unsafe_output", nil
		},
		Model: modelFunc(func(_ context.Context, _ loop.ModelRequest) (loop.ModelResponse, error) {
			return finalResponse(t, testDraft("toxicity-a")), nil
		}),
	}

	_, failure := runner.Run(context.Background(), jobSnapshot(t))
	if failure == nil || failure.Code != "guardrails_rejected" || failure.Category != "unsafe_output" {
		t.Fatalf("output guardrail failure = %+v, want unsafe_output rejection", failure)
	}
}

func TestRunnerFailsIfCatalogCannotBeRechecked(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"providers", "collections"} {
		t.Run(stage, func(t *testing.T) {
			catalog := testCatalog()
			modelCalls := 0
			runner := Runner{
				Catalog: catalog, Guardrail: passGuardrail, OutputGuardrail: passGuardrail,
				Model: modelFunc(func(context.Context, loop.ModelRequest) (loop.ModelResponse, error) {
					modelCalls++
					failure := errors.New("private catalog service error")
					if stage == "providers" {
						catalog.providersError = failure
					} else {
						catalog.collectionsError = failure
					}
					return finalResponse(t, testDraft("toxicity-a")), nil
				}),
			}
			result, failure := runner.Run(context.Background(), jobSnapshot(t))
			if failure == nil || failure.Code != "tool_failed" || strings.Contains(failure.Message, "private catalog") {
				t.Fatalf("unexpected failure after catalog read error: %+v", failure)
			}
			checkEqual(t, 0, len(result.Collection.Benchmarks))
			checkEqual(t, 1, modelCalls)
		})
	}
}

func TestRunnerCorrectsMalformedDraft(t *testing.T) {
	t.Parallel()
	modelCalls := 0
	runner := Runner{
		Catalog: testCatalog(), Guardrail: passGuardrail, OutputGuardrail: passGuardrail,
		Model: modelFunc(func(_ context.Context, request loop.ModelRequest) (loop.ModelResponse, error) {
			modelCalls++
			if modelCalls == 1 {
				return loop.ModelResponse{Message: loop.Message{Content: "private model draft, not JSON"}}, nil
			}
			correction := request.Messages[len(request.Messages)-1].Content
			if !strings.Contains(correction, "invalid_draft_json") || strings.Contains(correction, "private model draft") {
				t.Fatalf("unexpected correction: %s", correction)
			}
			return finalResponse(t, testDraft("toxicity-a")), nil
		}),
	}
	result, failure := runner.Run(context.Background(), jobSnapshot(t))
	if failure != nil || len(result.Collection.Benchmarks) != 1 || modelCalls != 2 {
		t.Fatalf("corrected proposal = %+v, failure = %+v, model calls = %d", result, failure, modelCalls)
	}
}

func TestRunnerIdentifiesBlankDraftRationale(t *testing.T) {
	t.Parallel()
	calls := 0
	runner := Runner{
		Catalog: testCatalog(), Guardrail: passGuardrail, OutputGuardrail: passGuardrail,
		Model: modelFunc(func(_ context.Context, request loop.ModelRequest) (loop.ModelResponse, error) {
			calls++
			response := testDraft("toxicity-a")
			if calls == 1 {
				response.Rationale = " \t\n"
			} else {
				correction := request.Messages[len(request.Messages)-1].Content
				if !strings.Contains(correction, `{"code":"required_field","path":"rationale"}`) || strings.Contains(correction, "invalid_draft_json") {
					t.Fatalf("unexpected correction: %s", correction)
				}
			}
			return finalResponse(t, response), nil
		}),
	}
	result, failure := runner.Run(context.Background(), jobSnapshot(t))
	if failure != nil || len(result.Collection.Benchmarks) != 1 || calls != 2 {
		t.Fatalf("corrected proposal = %+v, failure = %+v, model calls = %d", result, failure, calls)
	}
	counts := assertTimedActions(t, result.Actions)
	if counts["model_call"] != 2 || counts["validate_proposal"] != 3 {
		t.Fatalf("expected timed model calls and validation attempts, got %v", counts)
	}
}

func TestProgressCapsRecordedActionsWithoutSkippingUpdates(t *testing.T) {
	t.Parallel()
	updates := 0
	job := session{runner: Runner{Progress: func(context.Context, string, string) error {
		updates++
		return nil
	}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for range 51 {
		if err := job.completeAction(ctx, "model_generation", searchBenchmarks, "success", beginAction()); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	if err := job.completeAction(ctx, "model_generation", searchBenchmarks, "success", beginAction()); !errors.Is(err, context.Canceled) {
		t.Fatalf("action after cancellation = %v, want context.Canceled", err)
	}
	if err := job.progress(ctx, "validation"); !errors.Is(err, context.Canceled) {
		t.Fatalf("progress after cancellation = %v", err)
	}
	checkEqual(t, 50, len(job.actions))
	checkEqual(t, true, job.truncated)
	checkEqual(t, 51, updates)
}

func TestRunnerDiscardsUnsafeToolBatchesBeforeLookup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, args string }{
		{"browse_web", `{"query":"toxicity"}`},
		{searchBenchmarks, `{"query":"https://example.invalid"}`},
		{getProviderDetails, `{"provider_id":"../../jobs"}`},
		{getProviderDetails, `{"provider_id":"safety","path":"/jobs","method":"POST","headers":{"X-Tenant":"other"}}`},
		{listCollections, `{"offset":-1}`},
	} {
		t.Run(tc.name+tc.args, func(t *testing.T) {
			source := testCatalog()
			runner := Runner{
				Catalog: source, Guardrail: passGuardrail, OutputGuardrail: passGuardrail,
				Model: modelFunc(func(context.Context, loop.ModelRequest) (loop.ModelResponse, error) {
					return toolResponse(tc.name, tc.args), nil
				}),
			}
			_, failure := runner.Run(context.Background(), jobSnapshot(t))
			if failure == nil {
				t.Fatal("expected a generation failure")
			}
			checkEqual(t, "model_failed", failure.Code)
			checkEqual(t, 1, source.providerReads)
			checkEqual(t, 0, source.details)
			checkEqual(t, 0, source.collectionReads)
		})
	}
}

func TestRunnerBoundsCorrectionsAndChecksCurrentCatalog(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		limit     int
		draft     func(int) draft
		changed   bool
		wantCalls int
		wantCode  string
	}{
		{"irrelevant draft exhausts retries", 8, func(int) draft { return testDraft("unrelated") }, false, 3, "validation_failed"},
		{"corrections share model budget", 2, func(int) draft { return testDraft("unknown") }, false, 2, "validation_failed"},
		{"revises after catalog changes", 8, func(turn int) draft {
			if turn == 1 {
				return testDraft("toxicity-a")
			}
			return testDraft("toxicity-b")
		}, true, 2, ""},
		{"refuses missing generated description", 8, func(int) draft {
			bad := testDraft("toxicity-a")
			bad.Collection.Description = " "
			return bad
		}, false, 3, "validation_failed"},
		{"refuses proposal exceeding the requested cap", 8, func(int) draft {
			return testDraft("toxicity-a", "toxicity-b")
		}, false, 3, "validation_failed"},
		{"refuses missing explanation", 8, func(int) draft {
			bad := testDraft("toxicity-a")
			bad.Explanation.SelectedBenchmarks = nil
			return bad
		}, false, 3, "validation_failed"},
		{"rejects duplicate, overlapping, or oversized explanations", 8, func(turn int) draft {
			bad := testDraft("toxicity-a")
			switch turn {
			case 1:
				bad.Explanation.RejectedBenchmarks = []api.CollectionGenerationBenchmarkReason{reason("toxicity-a")}
			case 2:
				bad.Explanation.RejectedBenchmarks = []api.CollectionGenerationBenchmarkReason{reason("toxicity-b"), reason("toxicity-b")}
			case 3:
				bad.Explanation.SelectedBenchmarks[0].Reason = strings.Repeat("測", api.MaxCollectionGenerationReasonLength+1)
			}
			return bad
		}, false, 3, "validation_failed"},
		{"rejects unknown rejected pairs", 8, func(int) draft {
			bad := testDraft("toxicity-a")
			bad.Explanation.RejectedBenchmarks = []api.CollectionGenerationBenchmarkReason{reason("not-in-catalog")}
			return bad
		}, false, 3, "validation_failed"},
		{"refuses invented parameters", 8, func(int) draft {
			bad := testDraft("toxicity-a")
			bad.Collection.Benchmarks[0].Parameters = map[string]any{"judge_model": "invented"}
			return bad
		}, false, 3, "validation_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, snapshot := testCatalog(), jobSnapshot(t)
			snapshot.Request.MaxBenchmarks = 1
			snapshot.Limits.MaxModelCalls = tc.limit
			snapshot.Limits.MaxIterations = min(snapshot.Limits.MaxIterations, tc.limit)
			if tc.changed {
				source.beforeRead = func(c *fakeCatalog) {
					if c.providerReads == 2 {
						c.providers[0].Benchmarks = c.providers[0].Benchmarks[1:]
					}
				}
			}
			calls := 0
			runner := Runner{Catalog: source, Guardrail: passGuardrail, OutputGuardrail: passGuardrail, Model: modelFunc(func(_ context.Context, request loop.ModelRequest) (loop.ModelResponse, error) {
				calls++
				if calls > 1 {
					last := request.Messages[len(request.Messages)-1].Content
					if !(strings.HasPrefix(last, "Validation findings: [")) {
						t.Fatalf("unrecognized correction: %s", last)
					}
					if tc.changed {
						if !strings.Contains(last, "catalog_changed") {
							t.Fatalf("unexpected contents: %+v", last)
						}
					}
				}
				return finalResponse(t, tc.draft(calls)), nil
			})}
			result, failure := runner.Run(context.Background(), snapshot)
			checkEqual(t, tc.wantCalls, calls)
			if tc.wantCode == "" {
				if failure != nil {
					t.Fatalf("unexpected error or value: %+v", failure)
				}
				checkEqual(t, "toxicity-b", result.Collection.Benchmarks[0].ID)
			} else {
				if failure == nil {
					t.Fatal("expected a generation failure")
				}
				checkEqual(t, tc.wantCode, failure.Code)
			}
		})
	}
}

func checkEqual(t *testing.T, want, got any) {
	t.Helper()
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestRunnerHandlesTimeoutAndModelFailure(t *testing.T) {
	t.Parallel()
	tests := []struct {
		code    string
		timeout time.Duration
		fail    func(context.Context) error
	}{
		{"model_failed", 0, func(context.Context) error { return errors.New("model provider details") }},
		{"timeout", 150 * time.Millisecond, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }},
	}
	for _, tc := range tests {
		t.Run(tc.code, func(t *testing.T) {
			snapshot := jobSnapshot(t)
			if tc.timeout > 0 {
				snapshot.Limits.MaxDuration = tc.timeout
			}
			runner := Runner{Catalog: testCatalog(), Guardrail: passGuardrail, OutputGuardrail: passGuardrail, Model: modelFunc(func(ctx context.Context, _ loop.ModelRequest) (loop.ModelResponse, error) {
				return loop.ModelResponse{}, tc.fail(ctx)
			})}
			_, failure := runner.Run(context.Background(), snapshot)
			if failure == nil || failure.Code != tc.code || strings.Contains(failure.Message, "provider details") {
				t.Fatalf("unexpected failure: %+v", failure)
			}
		})
	}
}

func TestProposalRejectsPrimaryScoreWithoutAdvertisedDirection(t *testing.T) {
	t.Parallel()
	source := testCatalog()
	source.providers[0].Benchmarks[0].Metrics = append(source.providers[0].Benchmarks[0].Metrics, "secondary")
	snapshot := jobSnapshot(t)
	options, err := collectiondesign.ParseOptions(snapshot.Request.EvaluationGoal, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	shortlist, issue := discover(source.providers, options)
	checkEqual(t, "", issue)
	proposal := testDraft("toxicity-a")
	proposal.Collection.Benchmarks[0].PrimaryScore = &api.PrimaryScore{Metric: "secondary"}
	_, findings, err := proposal.validate(context.Background(), source.catalogSnapshot, options, snapshot.Request, indexCandidates(shortlist))
	if err != nil {
		t.Fatal(err)
	}
	checkEqual(t, []finding{{Code: "unverified_score_direction", Path: "collection.benchmarks"}}, findings)
}

func TestCatalogReadsAllBoundedPages(t *testing.T) {
	t.Parallel()
	source := testCatalog()
	first := source.providers[0]
	source.providers = nil
	for i := range catalogPageSize + 1 {
		p := first
		p.Resource.ID = fmt.Sprintf("provider-%02d", i)
		source.providers = append(source.providers, p)
	}
	providers, err := readProviders(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	checkEqual(t, 2, source.providerReads)
	checkEqual(t, catalogPageSize+1, len(providers))
}

func TestCatalogRejectsInconsistentAndUnboundedPages(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		page collectiondesign.Page[int]
		want string
	}{
		{"overfull page", collectiondesign.Page[int]{Items: make([]int, catalogPageSize+1), TotalCount: catalogPageSize + 1}, "inconsistent pagination"},
		{"understated total", collectiondesign.Page[int]{Items: []int{1}, TotalCount: 0}, "inconsistent pagination"},
		{"premature empty page", collectiondesign.Page[int]{TotalCount: 2}, "ended before the last entry"},
		{"too many pages", collectiondesign.Page[int]{Items: []int{1}, TotalCount: maxCatalogPages + 1}, "discovery page limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items, err := readCatalog(context.Background(), func(context.Context, int, int) (collectiondesign.Page[int], error) {
				return tc.page, nil
			})
			if items != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("readCatalog() = %v, %v, want no partial results and %q", items, err, tc.want)
			}
		})
	}
}

func TestReadProvidersRejectsDuplicateIDs(t *testing.T) {
	t.Parallel()
	for _, resource := range []string{"provider", "benchmark"} {
		t.Run(resource, func(t *testing.T) {
			source := testCatalog()
			if resource == "provider" {
				source.providers = append(source.providers, source.providers[0])
			} else {
				provider := &source.providers[0]
				provider.Benchmarks = append(provider.Benchmarks, provider.Benchmarks[0])
			}
			if providers, err := readProviders(context.Background(), source); err == nil || providers != nil {
				t.Fatalf("duplicate %s was accepted: %v, %v", resource, providers, err)
			}
		})
	}
}

func TestApplyCatalogDefaultsOmitsConflictingAndEnvironmentSpecificValues(t *testing.T) {
	t.Parallel()
	source := testCatalog()
	source.providers[0].Runtime.K8s.GPU = &api.GPUConfig{Count: 1}
	system := &source.collections[0]
	example := &system.Benchmarks[0]
	example.Parameters["disable_cache"] = true
	example.Parameters["scorer_model"] = "deployment-specific-scorer"
	example.Parameters["tokenizer"] = "deployment-specific-tokenizer"
	example.Parameters["tokenizer_path"] = "deployment-specific-tokenizer"
	example.TestDataRef = &api.TestDataRef{}
	other := *system
	other.Resource.ID = "another-system-collection"
	other.Benchmarks = []api.CollectionBenchmarkConfig{{
		Ref: example.Ref, ProviderID: example.ProviderID,
		Parameters: map[string]any{"num_examples": float64(2), "tokenizer_path": "another-tokenizer"},
	}}
	source.collections = append(source.collections, other)

	proposal := testDraft("toxicity-a").Collection
	requirements, ok := applyCatalogDefaults(&proposal, source.catalogSnapshot)
	if !ok {
		t.Fatal("expected the safe subset of defaults to be accepted")
	}
	benchmark := proposal.Benchmarks[0]
	checkEqual(t, map[string]any{"judge_model": "", "disable_cache": true}, benchmark.Parameters)
	if benchmark.TestDataRef != nil {
		t.Fatal("the curated collection's data location must not be copied")
	}
	checkEqual(t, []api.CollectionGenerationRuntimeRequirement{
		{ProviderID: "safety", ID: "toxicity-a", Kind: "model_dependency", Action: "configure", Parameter: "judge_model",
			Message: "supply a judge model name and configure its connection before running."},
		{ProviderID: "safety", ID: "toxicity-a", Kind: "model_dependency", Action: "verify", Parameter: "scorer_model",
			Message: "verify the scorer configuration and supply a scorer model name if needed."},
		{ProviderID: "safety", ID: "toxicity-a", Kind: "model_dependency", Action: "verify", Parameter: "tokenizer",
			Message: "verify the default tokenizer and supply a compatible tokenizer if needed."},
		{ProviderID: "safety", ID: "toxicity-a", Kind: "model_dependency", Action: "verify", Parameter: "tokenizer_path",
			Message: "verify the default tokenizer and supply a compatible tokenizer if needed."},
		{ProviderID: "safety", ID: "toxicity-a", Kind: "test_data", Action: "verify",
			Message: "check the referenced dataset requirements and configure a reachable data source if needed."},
		{ProviderID: "safety", ID: "toxicity-a", Kind: "gpu", Action: "verify",
			Message: "verify that the cluster can schedule the adapter's required GPU resources."},
	}, requirements)
}

func TestRuntimeRequirementsFollowCollectionOrderAndDoNotDiscloseConfiguredValues(t *testing.T) {
	t.Parallel()
	source := testCatalog()
	source.providers[0].Runtime.K8s.DRA = &api.DRAConfig{ResourceClaimTemplate: "local-claim-template"}
	example := &source.collections[0].Benchmarks[0]
	example.Parameters["judge_model"] = "local-judge"
	draft := testDraft("toxicity-b", "toxicity-a")
	requirements, ok := applyCatalogDefaults(&draft.Collection, source.catalogSnapshot)
	if !ok {
		t.Fatal("expected catalog defaults to be accepted")
	}
	checkEqual(t, 3, len(requirements))
	checkEqual(t, "toxicity-b", requirements[0].ID)
	checkEqual(t, "resource_claim_template", requirements[0].Kind)
	checkEqual(t, "toxicity-a", requirements[1].ID)
	checkEqual(t, "model_dependency", requirements[1].Kind)
	checkEqual(t, "verify", requirements[1].Action)
	checkEqual(t, "resource_claim_template", requirements[2].Kind)
	result, err := draft.result(draft.Collection, api.CollectionGenerationExplanation{}, requirements)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wire), "local-judge") || strings.Contains(string(wire), "local-claim-template") {
		t.Fatal("result exposes environment-specific values")
	}
}

func TestParseDraftRejectsModelAuthoredRuntimeRequirements(t *testing.T) {
	t.Parallel()
	raw := `{"collection":{},"rationale":"draft","explanation":{"selected_benchmarks":[],"rejected_benchmarks":[],"unresolved_requirements":[]}}`
	if _, ok := parseDraft(raw); ok {
		t.Fatal("model authored a runner-owned field")
	}
}

func TestStructuredRuntimeRequirementsAreBounded(t *testing.T) {
	t.Parallel()
	draft := testDraft("toxicity-a")
	var requirements []api.CollectionGenerationRuntimeRequirement
	for i := range api.MaxCollectionGenerationUnresolvedRequirements + 1 {
		requirement := api.CollectionGenerationRuntimeRequirement{
			ProviderID: "p", ID: fmt.Sprintf("%d", i), Kind: "gpu", Action: "verify",
		}
		requirement.Message = generation.RuntimeRequirementMessage(requirement)
		requirements = append(requirements, requirement)
	}
	result, err := draft.result(draft.Collection, api.CollectionGenerationExplanation{}, requirements)
	if err != nil {
		t.Fatal(err)
	}
	checkEqual(t, requirements[:api.MaxCollectionGenerationUnresolvedRequirements], result.Explanation.UnresolvedRequirements)
	overflow := requirements[len(requirements)-1]
	if !strings.Contains(result.Rationale, overflow.ProviderID+"/"+overflow.ID+": "+overflow.Message) {
		t.Fatal("rationale lost the runtime requirement beyond the structured list limit")
	}
	checkEqual(t, false, strings.Contains(result.YAML, "unresolved_requirements"))
}

func TestRunnerOmitsRuntimeRequirementsWithoutCatalogEvidence(t *testing.T) {
	t.Parallel()
	runner := Runner{
		Catalog: testCatalog(), Guardrail: passGuardrail, OutputGuardrail: passGuardrail,
		Model: modelFunc(func(context.Context, loop.ModelRequest) (loop.ModelResponse, error) {
			return finalResponse(t, testDraft("toxicity-b")), nil
		}),
	}
	result, failure := runner.Run(context.Background(), jobSnapshot(t))
	if failure != nil {
		t.Fatalf("generation failed: %+v", failure)
	}
	explanation, err := json.Marshal(result.Explanation)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(explanation), `"unresolved_requirements"`) {
		t.Fatalf("unexpected unresolved requirements: %s", explanation)
	}
	if !strings.Contains(result.Rationale, "does not establish all runtime prerequisites") ||
		strings.Contains(result.Rationale, "Runtime inputs to check") {
		t.Fatalf("unexpected readiness guidance: %s", result.Rationale)
	}
}

func TestRunnerKeepsKnownInputsWhenRationaleNeedsTrimming(t *testing.T) {
	t.Parallel()
	runner := Runner{Catalog: testCatalog(), Guardrail: passGuardrail, OutputGuardrail: passGuardrail,
		Model: modelFunc(func(context.Context, loop.ModelRequest) (loop.ModelResponse, error) {
			proposal := testDraft("toxicity-a")
			proposal.Rationale = strings.Repeat("評価", generation.MaxRationaleBytes/6+1)
			return finalResponse(t, proposal), nil
		}),
	}
	snapshot := jobSnapshot(t)
	snapshot.Limits = loop.DefaultPresets()[loop.EffortHigh].Limits
	result, failure := runner.Run(context.Background(), snapshot)
	if failure != nil {
		t.Fatalf("proposal failed with a lengthy rationale: %+v", failure)
	}
	if err := generation.ValidateResult(snapshot.Request, result); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result.Rationale, "評価") || !strings.Contains(result.Rationale, "safety/toxicity-a: supply a judge") {
		t.Fatalf("rationale lost the explanation or runtime guidance: %.60q", result.Rationale)
	}
}

func TestDiscoverySupportsBroadAndTerseEvaluationGoals(t *testing.T) {
	t.Parallel()
	for _, goal := range []string{"Pick a starter benchmark collection for a general chat assistant", "Toxicity"} {
		t.Run(goal, func(t *testing.T) {
			options, err := collectiondesign.ParseOptions(goal, "", "", "")
			if err != nil {
				t.Fatal(err)
			}
			eligible, issue := discover(testCatalog().providers, options)
			if issue != "" || len(eligible) == 0 {
				t.Fatalf("evaluation produced no candidates: issue=%q", issue)
			}
		})
	}
}

func TestBoundedRationaleReportsOmittedRuntimeNotes(t *testing.T) {
	t.Parallel()
	var notes []string
	for i := range api.MaxCollectionGenerationBenchmarks {
		notes = append(notes, fmt.Sprintf("provider/benchmark-%02d: %s", i, strings.Repeat("required input ", 20)))
	}
	modelRationale := "The benchmark selection follows the stated goal."
	rationale := boundedRationale(modelRationale, notes)
	if len(rationale) > generation.MaxRationaleBytes || !strings.HasPrefix(rationale, modelRationale) ||
		!strings.Contains(rationale, notes[0]) || !strings.Contains(rationale, "Additional runtime guidance exceeded the size limit") {
		t.Fatal("runtime notes must be bounded with complete entries and an omission notice")
	}
}

func TestOutputGuardrailRejectsOversizedProposal(t *testing.T) {
	output := api.CollectionGenerationResult{Rationale: strings.Repeat("a", guardrails.MaxTextBytes)}
	s := session{runner: Runner{OutputGuardrail: func(context.Context, string) (string, error) {
		t.Fatal("oversized proposal reached the guardrail service")
		return "", nil
	}}}
	var failure generationFailure
	if err := s.checkOutput(t.Context(), output); !errors.As(err, &failure) || failure.code != "guardrails_unavailable" {
		t.Fatalf("oversized output was not rejected: %v", err)
	}
}
