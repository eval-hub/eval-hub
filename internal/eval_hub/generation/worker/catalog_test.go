package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/eval-hub/eval-hub/internal/agent/loop"
	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/eval_hub/generation"
	sidecarhandlers "github.com/eval-hub/eval-hub/internal/eval_runtime_sidecar/handlers"
	"github.com/eval-hub/eval-hub/internal/guardrails"
	"github.com/eval-hub/eval-hub/pkg/api"
)

func TestWorkerRunsGenerationThroughSidecar(t *testing.T) {
	for _, test := range []struct {
		name, rejectRole, category, code string
	}{
		{name: "pass"},
		{name: "input rejected", rejectRole: guardrails.InputRole, category: guardrails.UnsupportedLanguage, code: "guardrails_rejected"},
		{name: "input unavailable", rejectRole: guardrails.InputRole, code: "guardrails_unavailable"},
		{name: "output rejected", rejectRole: guardrails.OutputRole, category: guardrails.UnsafeOutput, code: "guardrails_rejected"},
		{name: "output unavailable", rejectRole: guardrails.OutputRole, code: "guardrails_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			testGenerationThroughSidecar(t, test.rejectRole, test.category, test.code)
		})
	}
}

func testGenerationThroughSidecar(t *testing.T, rejectRole, category, code string) {
	useTestNamespace(t)
	ctx := context.Background()
	var mu sync.Mutex
	var events []api.StatusEvent
	var modelCalls int
	var guardrailsCalls int
	var reads []string
	system := api.ProviderResource{
		Resource: api.Resource{ID: "system-provider", Owner: "system"},
		ProviderConfig: api.ProviderConfig{Benchmarks: []api.BenchmarkResource{{
			ID: "tool-check", Name: "Safe tool use", Domains: []string{"tool_use", "safety"}, Metrics: []string{"pass"},
		}}},
	}
	tenant := api.ProviderResource{
		Resource: api.Resource{ID: "tenant-provider", Owner: "different-owner", Tenant: "tenant-test"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{K8s: &api.K8sRuntime{Image: "fixture:latest", GPU: &api.GPUConfig{Count: 1}}},
			Benchmarks: []api.BenchmarkResource{{
				ID: "tool-use", Name: "Safe tool use", Domains: []string{"tool_use", "safety"}, Metrics: []string{"pass"},
			}}},
	}
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("X-User") != "" || r.Header.Get("Authorization") != "" {
			t.Error("the worker supplied an identity or token override")
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/evaluations/") && r.Header.Get("X-Tenant") != "tenant-test" {
			t.Errorf("catalog or callback is missing the pod namespace: %s", r.URL.Path)
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == guardrails.SidecarPath:
			guardrailsCalls++
			check, err := guardrails.DecodeCheck(r.Body)
			if err != nil || check.PolicyVersion != "fixture-v1" {
				t.Error("invalid guardrails check")
			}
			if guardrailsCalls == 1 && (check.Role != guardrails.InputRole || check.Text != "safe tool use" || modelCalls != 0 || len(reads) != 0) {
				t.Error("input check did not precede model and catalog calls")
			}
			if guardrailsCalls == 2 {
				if check.Role != guardrails.OutputRole || modelCalls != 4 {
					t.Error("output check did not follow model and catalog calls")
				}
				for _, text := range []string{"Tool use evaluation", "Evaluates model tool use.", "The benchmark measures tool use.", "Measures tool use.", "Other catalog candidate.", "unresolved_requirements", "tenant-provider"} {
					if !strings.Contains(check.Text, text) {
						t.Errorf("output check omitted %q", text)
					}
				}
				for _, omitted := range []string{`"yaml"`, `"actions"`, "safe tool use", "generator-auth"} {
					if strings.Contains(check.Text, omitted) {
						t.Errorf("output check included %q", omitted)
					}
				}
			}
			if check.Role == rejectRole {
				if category == "" {
					http.Error(w, "private detector details", http.StatusServiceUnavailable)
					return
				}
				_ = json.NewEncoder(w).Encode(guardrails.Decision{Category: category})
				return
			}
			_ = json.NewEncoder(w).Encode(guardrails.Decision{})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/evaluations/jobs/56ffacc2-deb2-4e10-bf9a-0b69ed6da7c0/events":
			var status api.StatusEvent
			if err := json.NewDecoder(r.Body).Decode(&status); err != nil {
				t.Errorf("decode status: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			events = append(events, status)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/evaluations/providers":
			reads = append(reads, r.URL.Path)
			_ = json.NewEncoder(w).Encode(api.ProviderResourceList{
				Page: api.Page{TotalCount: 2}, Items: []api.ProviderResource{system, tenant},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/evaluations/providers/tenant-provider":
			reads = append(reads, r.URL.Path)
			_ = json.NewEncoder(w).Encode(tenant)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/evaluations/collections":
			reads = append(reads, r.URL.Path)
			_ = json.NewEncoder(w).Encode(api.CollectionResourceList{Page: api.Page{TotalCount: 0}})
		case r.Method == http.MethodPost && r.URL.Path == "/model/evaluation/v1/chat/completions":
			modelCalls++
			var request struct {
				Messages []loop.Message       `json:"messages"`
				Tools    loop.ToolDefinitions `json:"tools"`
				Model    string               `json:"model"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode model request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if len(request.Tools) != 3 || request.Model != "generator" {
				t.Errorf("unexpected model request shape")
			}
			message := loop.Message{Role: loop.RoleAssistant}
			finish := "stop"
			switch modelCalls {
			case 1:
				if len(request.Messages) != 3 || !strings.Contains(request.Messages[2].Content, "system-provider") ||
					!strings.Contains(request.Messages[2].Content, "tenant-provider") || strings.Contains(request.Messages[2].Content, "generator-auth") {
					t.Errorf("unexpected model context")
				}
				message.ToolCalls = []loop.ToolCall{{
					ID: "search", Type: "function", Function: loop.FunctionCall{
						Name: "search_benchmarks", Arguments: `{"query":"tool","limit":1}`,
					},
				}, {
					ID: "collections", Type: "function", Function: loop.FunctionCall{
						Name: "list_collections", Arguments: `{}`,
					},
				}}
				finish = "tool_calls"
			case 2:
				message.ToolCalls = []loop.ToolCall{{
					ID: "details", Type: "function", Function: loop.FunctionCall{
						Name: "get_provider_details", Arguments: `{"provider_id":"tenant-provider"}`,
					},
				}}
				finish = "tool_calls"
			case 3:
				message.Content = `{"collection":{"name":"Draft","domains":["tool_use"]}}`
			case 4:
				correction := request.Messages[len(request.Messages)-1].Content
				if !strings.Contains(correction, `{"code":"required_field","path":"rationale"}`) {
					t.Errorf("expected validation feedback before revised draft")
				}
				encoded, _ := json.Marshal(map[string]any{
					"collection": api.CollectionConfig{
						Name: "Tool use evaluation", Description: "Evaluates model tool use.", Domains: []string{"tool_use"},
						Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "tool-use"}, ProviderID: "tenant-provider"}},
					},
					"rationale": strings.Repeat("The benchmark measures tool use. ", 155),
					"explanation": api.CollectionGenerationExplanation{
						SelectedBenchmarks: []api.CollectionGenerationBenchmarkReason{{ProviderID: "tenant-provider", ID: "tool-use", Reason: "Measures tool use."}},
						RejectedBenchmarks: []api.CollectionGenerationBenchmarkReason{{ProviderID: "system-provider", ID: "tool-check", Reason: "Other catalog candidate."}},
					},
				})
				message.Content = string(encoded)
			default:
				t.Errorf("unexpected extra model turn")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": message, "finish_reason": finish}},
			})
		default:
			t.Errorf("unexpected sidecar request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer sidecar.Close()
	spec, _ := validWorkerSpec(t, sidecar.URL, sidecar.URL+"/model/evaluation/v1")
	spec = withGuardrailSnapshot(t, spec, generation.GuardrailSnapshot{Mode: guardrails.Required, PolicyVersion: "fixture-v1"})
	var audit bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&audit, nil))
	err := runSpec(ctx, spec, sidecar.Client(), logger)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	wantReads := []string{
		catalogPath + "providers", catalogPath + "providers", catalogPath + "collections",
		catalogPath + "providers/tenant-provider", catalogPath + "providers", catalogPath + "collections",
	}
	for _, private := range []string{"safe tool use", "Tool use evaluation", "generator-auth", "private detector details"} {
		if strings.Contains(audit.String(), private) {
			t.Errorf("audit leaked %q", private)
		}
	}
	for _, field := range []string{`"time"`, `"job_id"`, `"tenant":"tenant-test"`, `"policy_version":"fixture-v1"`, `"latency_ms"`, `"direction":"input"`} {
		if !strings.Contains(audit.String(), field) {
			t.Errorf("audit omitted %s", field)
		}
	}
	if len(events) == 0 {
		t.Fatal("no lifecycle events")
	}
	terminal := events[len(events)-1].BenchmarkStatusEvent
	if rejectRole == guardrails.InputRole {
		if guardrailsCalls != 1 || modelCalls != 0 || len(reads) != 0 {
			t.Fatal("input failure reached model or catalog")
		}
	} else if guardrailsCalls != 2 || modelCalls != 4 || !slices.Equal(reads, wantReads) {
		t.Fatalf("unexpected call counts: safety=%d model=%d reads=%v", guardrailsCalls, modelCalls, reads)
	}
	if code != "" {
		failure, _ := terminal.AdditionalInfo["collection_generation_error"].(map[string]any)
		if terminal.Status != api.StateFailed || len(terminal.AdditionalInfo) != 1 || failure["code"] != code ||
			(category != "" && failure["category"] != category) || terminal.AdditionalInfo["collection_generation_result"] != nil {
			t.Fatalf("unsafe terminal failure: %+v", terminal)
		}
		return
	}
	if len(events) < 3 {
		t.Fatalf("only %d lifecycle events", len(events))
	}
	var previous *api.CollectionGenerationProgress
	for _, event := range events[1 : len(events)-1] {
		progress := event.BenchmarkStatusEvent.CollectionGenerationProgress
		if progress == nil || event.BenchmarkStatusEvent.AdditionalInfo != nil {
			t.Fatal("non-progress data sent before terminal event")
		}
		if err := generation.ValidateProgressEvent(*progress, previous); err != nil {
			t.Fatal(err)
		}
		previous = &api.CollectionGenerationProgress{Sequence: progress.Sequence,
			CollectionGenerationStatusProgress: api.CollectionGenerationStatusProgress{Phase: progress.Phase}}
	}
	last := events[len(events)-1].BenchmarkStatusEvent
	if last.Status != api.StateCompleted {
		t.Fatalf("expected terminal proposal, got %s: %+v", last.Status, last.AdditionalInfo)
	}
	result, err := generation.ResultFromAdditionalInfo(api.CollectionGenerationRequest{MaxBenchmarks: 12}, last.AdditionalInfo)
	if err != nil || len(result.Rationale) < 4096 || result.Collection.Benchmarks[0].ProviderID != "tenant-provider" {
		t.Fatalf("unexpected result or error: %.120q, %v", result.Rationale, err)
	}
	requirements := result.Explanation.UnresolvedRequirements
	if len(requirements) != 1 || requirements[0].ProviderID != "tenant-provider" || requirements[0].ID != "tool-use" ||
		requirements[0].Kind != api.GenerationRequirementGPU || requirements[0].Action != api.GenerationRequirementVerify {
		t.Fatalf("terminal event lost the trusted runtime requirements: %+v", requirements)
	}
}

func TestWorkerAuthenticatesGeneratorThroughSidecar(t *testing.T) {
	useTestNamespace(t)
	const fixtureKey = "fixture-model-credential"
	secretMount := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretMount, "api-key"), []byte(fixtureKey), 0600); err != nil {
		t.Fatal(err)
	}
	evalHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/events") {
			var event api.StatusEvent
			if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
				t.Errorf("decode status: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if event.BenchmarkStatusEvent == nil || event.BenchmarkStatusEvent.Status == api.StateFailed {
				t.Error("worker reported a failed or missing benchmark status")
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		switch r.URL.Path {
		case "/api/v1/evaluations/providers":
			_ = json.NewEncoder(w).Encode(api.ProviderResourceList{
				Page: api.Page{TotalCount: 1},
				Items: []api.ProviderResource{{
					Resource: api.Resource{ID: "inspect", Owner: "system"},
					ProviderConfig: api.ProviderConfig{Benchmarks: []api.BenchmarkResource{{
						ID: "tool-use", Name: "Safe tool use", Domains: []string{"tool_use"},
					}}},
				}},
			})
		case "/api/v1/evaluations/collections":
			_ = json.NewEncoder(w).Encode(api.CollectionResourceList{})
		default:
			t.Errorf("unexpected EvalHub request to %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer evalHub.Close()

	modelCalled := make(chan struct{}, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fixtureKey {
			t.Error("generator did not receive the mounted API key")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected model request to %s", r.URL.Path)
		}
		select {
		case modelCalled <- struct{}{}:
		default:
			t.Error("unexpected repeated model request")
		}
		proposal := `{"collection":{"name":"Tool use","description":"Evaluate tool use.","domains":["tool_use"],"benchmarks":[{"provider_id":"inspect","id":"tool-use"}]},"rationale":"Measures safe tool use.","explanation":{"selected_benchmarks":[{"provider_id":"inspect","id":"tool-use","reason":"Tests safe tool use."}]}}`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": loop.Message{Role: loop.RoleAssistant, Content: proposal}, "finish_reason": "stop"}},
		})
	}))
	defer model.Close()

	ctx := context.Background()
	sidecar, err := sidecarhandlers.New(ctx, &config.Config{Sidecar: &config.SidecarConfig{
		EvalHub: &config.EvalHubClientConfig{BaseURL: evalHub.URL, Token: "fixture-evalhub-token"},
		Model: &config.SidecarModelConfig{
			URL: model.URL + "/v1", AuthSecretMountPath: secretMount, UseDefaultAPIKey: true,
		},
	}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(sidecar.HandleProxyCall))
	defer server.Close()
	spec, _ := validWorkerSpec(t, server.URL, server.URL+"/v1")
	spec = withGuardrailSnapshot(t, spec, generation.GuardrailSnapshot{Mode: guardrails.DevBypass})
	if err := RunSpec(ctx, spec, server.Client()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-modelCalled:
	default:
		t.Fatal("generator did not receive a request through the sidecar")
	}
}

func TestSidecarCatalogEnforcesReadScopeAndDoesNotFollowRedirects(t *testing.T) {
	for _, tc := range []struct {
		name      string
		resource  api.Resource
		redirect  bool
		wantError bool
	}{
		{"system provider", api.Resource{ID: "p", Owner: "system"}, false, false},
		{"another owner in tenant", api.Resource{ID: "p", Tenant: "tenant-a", Owner: "another-owner"}, false, false},
		{"cross tenant", api.Resource{ID: "p", Tenant: "tenant-b", Owner: "another-owner"}, false, true},
		{"redirect", api.Resource{}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/evaluations/providers/p" ||
					r.Header.Get("X-Tenant") != "tenant-a" || r.Header.Get("X-User") != "" {
					t.Errorf("invalid catalog request: %s %s", r.Method, r.URL)
				}
				if tc.redirect {
					res := response(http.StatusTemporaryRedirect)
					res.Header.Set("Location", "https://outside.invalid")
					return res, nil
				}
				res := response(http.StatusOK)
				res.Body = io.NopCloser(strings.NewReader(fmt.Sprintf(`{"resource":%s}`, mustJSON(t, tc.resource))))
				return res, nil
			})}
			base, _ := url.Parse("http://localhost:8080")
			source := sidecarCatalog{client: localClient(client), base: *base, tenant: "tenant-a"}
			_, err := source.GetProvider(context.Background(), "p")
			if (err != nil) != tc.wantError || calls != 1 {
				t.Fatalf("unexpected catalog result (%v) after %d calls", err, calls)
			}
			if _, err := source.GetProvider(context.Background(), "../jobs"); err == nil || calls != 1 {
				t.Fatalf("unsupported path reached the sidecar transport: %v", err)
			}
		})
	}
}

func TestSidecarCatalogRejectsInvalidListResponses(t *testing.T) {
	for _, tc := range []struct {
		name      string
		resource  string
		body      string
		transport error
		want      string
	}{
		{"cross-tenant provider", "providers", `{"items":[{"resource":{"id":"private-provider","tenant":"tenant-b"}}],"total_count":1}`, nil, "provider response is outside the catalog scope"},
		{"cross-tenant collection", "collections", `{"items":[{"resource":{"id":"private-collection","tenant":"tenant-b"}}],"total_count":1}`, nil, "collection response is outside the catalog scope"},
		{"malformed provider response", "providers", "private upstream JSON", nil, "catalog response is malformed or exceeds the size limit"},
		{"oversized collection response", "collections", strings.Repeat(" ", maxCatalogReply+1), nil, "catalog response is malformed or exceeds the size limit"},
		{"sidecar transport failure", "collections", "", errors.New("private transport detail"), "send catalog request through the local sidecar"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, err := url.Parse("http://localhost:8080")
			if err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.Path != catalogPath+tc.resource ||
					r.URL.RawQuery != "limit=5&offset=10" || r.Header.Get("X-Tenant") != "tenant-a" {
					t.Fatalf("unexpected catalog request: %s %s", r.Method, r.URL)
				}
				if tc.transport != nil {
					return nil, tc.transport
				}
				res := response(http.StatusOK)
				res.Body = io.NopCloser(strings.NewReader(tc.body))
				return res, nil
			})}
			source := sidecarCatalog{client: localClient(client), base: *base, tenant: "tenant-a"}
			if tc.resource == "providers" {
				page, err := source.ListProviders(context.Background(), 10, 5)
				if len(page.Items) != 0 || err == nil || err.Error() != tc.want {
					t.Fatalf("ListProviders() = %+v, %v, want no items and %q", page, err, tc.want)
				}
			} else {
				page, err := source.ListCollections(context.Background(), 10, 5)
				if len(page.Items) != 0 || err == nil || err.Error() != tc.want {
					t.Fatalf("ListCollections() = %+v, %v, want no items and %q", page, err, tc.want)
				}
			}
		})
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	wire, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}
