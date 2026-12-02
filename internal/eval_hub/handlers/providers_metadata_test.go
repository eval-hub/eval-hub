package handlers_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eval-hub/eval-hub/internal/eval_hub/constants"
	"github.com/eval-hub/eval-hub/internal/eval_hub/executioncontext"
	"github.com/eval-hub/eval-hub/internal/eval_hub/handlers"
	"github.com/eval-hub/eval-hub/internal/logging"
	"github.com/eval-hub/eval-hub/internal/testhelpers"
	"github.com/eval-hub/eval-hub/pkg/api"
)

func createProviderRequest(t *testing.T, body string) (*providersRequest, MockResponseWrapper, *executioncontext.ExecutionContext) {
	t.Helper()
	req := &providersRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/providers"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{},
	}
	req.SetBody([]byte(body))
	recorder := httptest.NewRecorder()
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logging.FallbackLogger(), "test-user", "test-tenant")
	return req, MockResponseWrapper{recorder: recorder}, ctx
}

func TestHandleCreateProvider_RejectsProviderLevelMetadata(t *testing.T) {
	h := handlers.New(&fakeStorage{}, testhelpers.NewValidator(t), nil, nil, nil, nil, nil, nil)
	body := `{"name":"My Provider","benchmarks":[{"id":"bench-1"}],"metadata":{"schema_version":1,"evaluation_targets":["model"]}}`
	req, resp, ctx := createProviderRequest(t, body)

	h.HandleCreateProvider(ctx, req, resp)

	if resp.recorder.Code != 400 {
		t.Fatalf("expected status 400, got %d body %s", resp.recorder.Code, resp.recorder.Body.String())
	}
	if !strings.Contains(resp.recorder.Body.String(), "provider level") {
		t.Fatalf("expected the error to name the provider-level metadata block, got %s", resp.recorder.Body.String())
	}
}

func TestHandleCreateProvider_RejectsUnknownBenchmarkMetadataKey(t *testing.T) {
	h := handlers.New(&fakeStorage{}, testhelpers.NewValidator(t), nil, nil, nil, nil, nil, nil)
	body := `{"name":"My Provider","benchmarks":[{"id":"bench-1","metadata":{"schema_version":1,"evaluation_targets":["model"],"model_roles":[{"role":"judge","seperate_connection":true}]}}]}`
	req, resp, ctx := createProviderRequest(t, body)

	h.HandleCreateProvider(ctx, req, resp)

	if resp.recorder.Code != 400 {
		t.Fatalf("expected status 400, got %d body %s", resp.recorder.Code, resp.recorder.Body.String())
	}
	if !strings.Contains(resp.recorder.Body.String(), "benchmarks[0].metadata.model_roles[0]") {
		t.Fatalf("expected the error to name the field path, got %s", resp.recorder.Body.String())
	}
}

func TestHandleUpdateProvider_RejectsProviderLevelMetadata(t *testing.T) {
	h := handlers.New(&fakeStorage{}, testhelpers.NewValidator(t), nil, nil, nil, nil, nil, nil)
	body := `{"name":"My Provider","benchmarks":[],"metadata":{"schema_version":1,"evaluation_targets":["model"]}}`
	req := &providersRequest{
		MockRequest: createMockRequest("PUT", "/api/v1/evaluations/providers/p1"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterProviderID: "p1"},
	}
	req.SetBody([]byte(body))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logging.FallbackLogger(), "test-user", "test-tenant")

	h.HandleUpdateProvider(ctx, req, resp)

	if resp.recorder.Code != 400 {
		t.Fatalf("expected status 400, got %d body %s", resp.recorder.Code, resp.recorder.Body.String())
	}
	if !strings.Contains(resp.recorder.Body.String(), "provider level") {
		t.Fatalf("expected the error to name the provider-level metadata block, got %s", resp.recorder.Body.String())
	}
}

func TestHandlePatchProvider_RejectsInvalidBenchmarkMetadata(t *testing.T) {
	providerConfigs := map[string]api.ProviderResource{
		"p1": {
			Resource: api.Resource{ID: "p1"},
			ProviderConfig: api.ProviderConfig{
				Name:       "My Provider",
				Benchmarks: []api.BenchmarkResource{{ID: "b1"}},
			},
		},
	}
	h := handlers.New(&fakeStorage{providerConfigs: providerConfigs}, testhelpers.NewValidator(t), nil, nil, nil, nil, nil, nil)
	body := `[{"op":"replace","path":"/benchmarks","value":[{"id":"b1","metadata":{"schema_version":1,"evaluation_targets":["model"],"paramters":[]}}]}]`
	req := &providersRequest{
		MockRequest: createMockRequest("PATCH", "/api/v1/evaluations/providers/p1"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterProviderID: "p1"},
	}
	req.SetBody([]byte(body))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logging.FallbackLogger(), "test-user", "test-tenant")

	h.HandlePatchProvider(ctx, req, resp)

	if resp.recorder.Code != 400 {
		t.Fatalf("expected status 400, got %d body %s", resp.recorder.Code, resp.recorder.Body.String())
	}
	if !strings.Contains(resp.recorder.Body.String(), `benchmarks[0].metadata`) {
		t.Fatalf("expected the error to name the field path, got %s", resp.recorder.Body.String())
	}
}

func TestHandleCreateProvider_ReturnsBenchmarkMetadata(t *testing.T) {
	h := handlers.New(&fakeStorage{}, testhelpers.NewValidator(t), nil, nil, nil, nil, nil, nil)
	body := `{"name":"My Provider","benchmarks":[{"id":"bench-1","metadata":{"schema_version":1,"evaluation_targets":["model"],"test_data":{"required":false,"accepted_types":[]}}}]}`
	req, resp, ctx := createProviderRequest(t, body)

	h.HandleCreateProvider(ctx, req, resp)

	if resp.recorder.Code != 201 {
		t.Fatalf("expected status 201, got %d body %s", resp.recorder.Code, resp.recorder.Body.String())
	}
	var created api.ProviderResource
	if err := json.NewDecoder(resp.recorder.Body).Decode(&created); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(created.Benchmarks) != 1 || created.Benchmarks[0].Metadata == nil {
		t.Fatalf("expected metadata to be returned as authored, got %+v", created.Benchmarks)
	}
	metadata := created.Benchmarks[0].Metadata
	if metadata.SchemaVersion != 1 || len(metadata.EvaluationTargets) != 1 || metadata.EvaluationTargets[0] != "model" {
		t.Errorf("metadata = %+v, want schema_version 1 and evaluation_targets [model]", metadata)
	}
	if metadata.TestData == nil || metadata.TestData.Required || metadata.TestData.AcceptedTypes == nil || len(metadata.TestData.AcceptedTypes) != 0 {
		t.Errorf("test_data = %+v, want required false and an empty accepted_types list", metadata.TestData)
	}
}
