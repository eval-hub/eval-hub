package handlers_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/eval-hub/eval-hub/internal/eval_hub/abstractions"
	"github.com/eval-hub/eval-hub/internal/eval_hub/constants"
	"github.com/eval-hub/eval-hub/internal/eval_hub/executioncontext"
	"github.com/eval-hub/eval-hub/internal/eval_hub/handlers"
	"github.com/eval-hub/eval-hub/internal/eval_hub/messages"
	"github.com/eval-hub/eval-hub/internal/eval_hub/serviceerrors"
	"github.com/eval-hub/eval-hub/internal/testhelpers"
	"github.com/eval-hub/eval-hub/pkg/api"
)

// collection methods for fakeStorage - required for Storage interface
func (f *fakeStorage) GetCollections(_ *abstractions.QueryFilter) (*abstractions.QueryResults[api.CollectionResource], error) {
	return &abstractions.QueryResults[api.CollectionResource]{Items: []api.CollectionResource{}, TotalCount: 0}, nil
}

func (f *fakeStorage) CreateCollection(_ *api.CollectionResource) error {
	return nil
}

func (f *fakeStorage) GetCollection(id string) (*api.CollectionResource, error) {
	return nil, serviceerrors.NewServiceError(messages.ResourceNotFound, "Type", "collection", "ResourceId", id)
}

func (f *fakeStorage) UpdateCollection(_ string, _ *api.CollectionConfig) (*api.CollectionResource, error) {
	return nil, nil
}

func (f *fakeStorage) PatchCollection(_ string, _ *api.Patch) (*api.CollectionResource, error) {
	return nil, nil
}

func (f *fakeStorage) DeleteCollection(_ string) error {
	return nil
}

func (f *fakeStorage) UpdateCollectionStatus(_ string, _ *api.CollectionStatus) (*api.CollectionResource, error) {
	return nil, nil
}

type listCollectionsStorage struct {
	*fakeStorage
	collections []api.CollectionResource
	err         error
	lastSortBy  *string
}

func (s *listCollectionsStorage) WithLogger(_ *slog.Logger) abstractions.Storage {
	copy := *s
	return &copy
}
func (s *listCollectionsStorage) WithContext(_ context.Context) abstractions.Storage {
	copy := *s
	return &copy
}
func (s *listCollectionsStorage) WithTenant(_ api.Tenant) abstractions.Storage {
	copy := *s
	return &copy
}
func (s *listCollectionsStorage) WithOwner(_ api.User) abstractions.Storage {
	copy := *s
	return &copy
}

func (s *listCollectionsStorage) GetCollections(filter *abstractions.QueryFilter) (*abstractions.QueryResults[api.CollectionResource], error) {
	if s.lastSortBy != nil {
		*s.lastSortBy = filter.SortBy
	}
	if s.err != nil {
		return nil, s.err
	}
	return &abstractions.QueryResults[api.CollectionResource]{
		Items:      s.collections,
		TotalCount: len(s.collections),
	}, nil
}

type getCollectionStorage struct {
	*fakeStorage
	collection *api.CollectionResource
	err        error
}

func (s *getCollectionStorage) WithLogger(_ *slog.Logger) abstractions.Storage {
	copy := *s
	return &copy
}
func (s *getCollectionStorage) WithContext(_ context.Context) abstractions.Storage {
	copy := *s
	return &copy
}
func (s *getCollectionStorage) WithTenant(_ api.Tenant) abstractions.Storage {
	copy := *s
	return &copy
}
func (s *getCollectionStorage) WithOwner(_ api.User) abstractions.Storage {
	copy := *s
	return &copy
}

func (s *getCollectionStorage) GetCollection(id string) (*api.CollectionResource, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.collection != nil && s.collection.Resource.ID == id {
		return s.collection, nil
	}
	return nil, serviceerrors.NewServiceError(messages.ResourceNotFound, "Type", "collection", "ResourceId", id)
}

type createCollectionStorage struct {
	*fakeStorage
	created *api.CollectionResource
	err     error
}

func (s *createCollectionStorage) WithLogger(_ *slog.Logger) abstractions.Storage {
	copy := *s
	return &copy
}
func (s *createCollectionStorage) WithContext(_ context.Context) abstractions.Storage {
	copy := *s
	return &copy
}
func (s *createCollectionStorage) WithTenant(_ api.Tenant) abstractions.Storage {
	copy := *s
	return &copy
}
func (s *createCollectionStorage) WithOwner(_ api.User) abstractions.Storage {
	copy := *s
	return &copy
}

func (s *createCollectionStorage) CreateCollection(c *api.CollectionResource) error {
	if s.err != nil {
		return s.err
	}
	s.created = c
	return nil
}

type updatePatchDeleteCollectionStorage struct {
	*fakeStorage
	collection *api.CollectionResource
	updateErr  error
	patchErr   error
	deleteErr  error
}

func (s *updatePatchDeleteCollectionStorage) WithLogger(_ *slog.Logger) abstractions.Storage {
	return s
}
func (s *updatePatchDeleteCollectionStorage) WithContext(_ context.Context) abstractions.Storage {
	return s
}
func (s *updatePatchDeleteCollectionStorage) WithTenant(_ api.Tenant) abstractions.Storage { return s }
func (s *updatePatchDeleteCollectionStorage) WithOwner(_ api.User) abstractions.Storage    { return s }

func (s *updatePatchDeleteCollectionStorage) GetCollection(id string) (*api.CollectionResource, error) {
	if s.collection != nil && s.collection.Resource.ID == id {
		return s.collection, nil
	}
	return nil, serviceerrors.NewServiceError(messages.ResourceNotFound, "Type", "collection", "ResourceId", id)
}

func (s *updatePatchDeleteCollectionStorage) UpdateCollection(id string, c *api.CollectionConfig) (*api.CollectionResource, error) {
	if s.updateErr != nil {
		return nil, s.updateErr
	}
	s.collection = &api.CollectionResource{
		Resource: api.Resource{
			ID: id,
		},
		CollectionConfig: *c,
	}
	return s.collection, nil
}

func (s *updatePatchDeleteCollectionStorage) PatchCollection(id string, patches *api.Patch) (*api.CollectionResource, error) {
	if s.patchErr != nil {
		return nil, s.patchErr
	}
	if s.collection != nil && s.collection.Resource.ID == id {
		for _, p := range *patches {
			if p.Op == api.PatchOpReplace && p.Path == "/name" {
				if v, ok := p.Value.(string); ok {
					s.collection.Name = v
				}
			}
		}
	}
	return s.collection, nil
}

func (s *updatePatchDeleteCollectionStorage) DeleteCollection(id string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	return nil
}

func TestHandleListCollections(t *testing.T) {
	collections := []api.CollectionResource{
		{
			Resource: api.Resource{ID: "coll-1"},
			CollectionConfig: api.CollectionConfig{
				Name:        "Collection 1",
				Description: "Test collection",
				Benchmarks:  []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}},
			},
		},
	}
	storage := &listCollectionsStorage{
		fakeStorage: &fakeStorage{},
		collections: collections,
	}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/collections"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleListCollections(ctx, req, resp)

	if recorder.Code != 200 {
		t.Fatalf("expected status 200, got %d body %s", recorder.Code, recorder.Body.String())
	}
	var got api.CollectionResourceList
	if err := json.NewDecoder(recorder.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.TotalCount != 1 {
		t.Errorf("expected TotalCount 1, got %d", got.TotalCount)
	}
	if len(got.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(got.Items))
	}
	if got.Items[0].Resource.ID != "coll-1" {
		t.Errorf("expected id coll-1, got %s", got.Items[0].Resource.ID)
	}
	if got.Items[0].Name != "Collection 1" {
		t.Errorf("expected name Collection 1, got %s", got.Items[0].Name)
	}
}

func TestEnrichBenchmarkURLsFromProviders(t *testing.T) {
	t.Parallel()
	t.Run("fills URL from provider", func(t *testing.T) {
		t.Parallel()
		storage := &fakeStorage{
			providerConfigs: map[string]api.ProviderResource{
				"prov": {
					Resource: api.Resource{ID: "prov"},
					ProviderConfig: api.ProviderConfig{
						Benchmarks: []api.BenchmarkResource{{ID: "b1", URL: "https://u.example/b1"}},
					},
				},
			},
		}
		coll := &api.CollectionResource{
			CollectionConfig: api.CollectionConfig{
				Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "prov"}},
			},
		}
		handlers.EnrichBenchmarkURLsFromProviders(storage, coll)
		if coll.Benchmarks[0].URL != "https://u.example/b1" {
			t.Fatalf("URL = %q", coll.Benchmarks[0].URL)
		}
	})
	t.Run("clears stale URL when provider missing", func(t *testing.T) {
		t.Parallel()
		storage := &fakeStorage{providerConfigs: map[string]api.ProviderResource{}}
		coll := &api.CollectionResource{
			CollectionConfig: api.CollectionConfig{
				Benchmarks: []api.CollectionBenchmarkConfig{{
					Ref:        api.Ref{ID: "b1"},
					ProviderID: "missing",
					URL:        "https://stale.example/old",
				}},
			},
		}
		handlers.EnrichBenchmarkURLsFromProviders(storage, coll)
		if coll.Benchmarks[0].URL != "" {
			t.Fatalf("want empty URL, got %q", coll.Benchmarks[0].URL)
		}
	})
	t.Run("clears stale URL when benchmark not on provider", func(t *testing.T) {
		t.Parallel()
		storage := &fakeStorage{
			providerConfigs: map[string]api.ProviderResource{
				"prov": {
					Resource: api.Resource{ID: "prov"},
					ProviderConfig: api.ProviderConfig{
						Benchmarks: []api.BenchmarkResource{{ID: "other", URL: "https://u.example/other"}},
					},
				},
			},
		}
		coll := &api.CollectionResource{
			CollectionConfig: api.CollectionConfig{
				Benchmarks: []api.CollectionBenchmarkConfig{{
					Ref:        api.Ref{ID: "b1"},
					ProviderID: "prov",
					URL:        "https://stale.example/old",
				}},
			},
		}
		handlers.EnrichBenchmarkURLsFromProviders(storage, coll)
		if coll.Benchmarks[0].URL != "" {
			t.Fatalf("want empty URL, got %q", coll.Benchmarks[0].URL)
		}
	})
}

func TestHandleListCollections_ReturnsStoredBenchmarkURL(t *testing.T) {
	collections := []api.CollectionResource{
		{
			Resource: api.Resource{ID: "coll-1"},
			CollectionConfig: api.CollectionConfig{
				Name: "C",
				Benchmarks: []api.CollectionBenchmarkConfig{{
					Ref:        api.Ref{ID: "sweep"},
					ProviderID: "guidellm",
					URL:        "https://example.com/sweep",
				}},
			},
		},
	}
	storage := &listCollectionsStorage{
		fakeStorage: &fakeStorage{
			// Provide provider config so EnrichCollectionFromProviders can resolve benchmark URLs
			providerConfigs: map[string]api.ProviderResource{
				"guidellm": {
					Resource: api.Resource{ID: "guidellm"},
					ProviderConfig: api.ProviderConfig{
						Benchmarks: []api.BenchmarkResource{{ID: "sweep", URL: "https://example.com/sweep"}},
					},
				},
			},
		},
		collections: collections,
	}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/collections"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleListCollections(ctx, req, resp)

	if recorder.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
	var got api.CollectionResourceList
	if err := json.NewDecoder(recorder.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got.Items) != 1 || len(got.Items[0].Benchmarks) != 1 {
		t.Fatalf("unexpected items: %+v", got.Items)
	}
	if got.Items[0].Benchmarks[0].URL != "https://example.com/sweep" {
		t.Errorf("benchmark url = %q, want https://example.com/sweep", got.Items[0].Benchmarks[0].URL)
	}
}

func TestHandleGetCollection_ReturnsStoredBenchmarkURL(t *testing.T) {
	coll := &api.CollectionResource{
		Resource: api.Resource{ID: "coll-1"},
		CollectionConfig: api.CollectionConfig{
			Name: "C",
			Benchmarks: []api.CollectionBenchmarkConfig{{
				Ref:        api.Ref{ID: "sweep"},
				ProviderID: "guidellm",
				URL:        "https://example.com/sweep",
			}},
		},
	}
	storage := &getCollectionStorage{
		fakeStorage: &fakeStorage{
			// Provide provider config so EnrichCollectionFromProviders can resolve benchmark URLs
			providerConfigs: map[string]api.ProviderResource{
				"guidellm": {
					Resource: api.Resource{ID: "guidellm"},
					ProviderConfig: api.ProviderConfig{
						Benchmarks: []api.BenchmarkResource{{ID: "sweep", URL: "https://example.com/sweep"}},
					},
				},
			},
		},
		collection: coll,
	}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/collections/coll-1"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "coll-1"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleGetCollection(ctx, req, resp)

	if recorder.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
	var got api.CollectionResource
	if err := json.NewDecoder(recorder.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got.Benchmarks) != 1 {
		t.Fatalf("unexpected benchmarks: %+v", got.Benchmarks)
	}
	if got.Benchmarks[0].URL != "https://example.com/sweep" {
		t.Errorf("benchmark url = %q, want https://example.com/sweep", got.Benchmarks[0].URL)
	}
}

func TestHandleListCollections_StorageError(t *testing.T) {
	storage := &listCollectionsStorage{
		fakeStorage: &fakeStorage{},
		err:         serviceerrors.NewServiceError(messages.InternalServerError, "Error", "db error"),
	}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/collections"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleListCollections(ctx, req, resp)

	if recorder.Code < 400 {
		t.Fatalf("expected error status, got %d", recorder.Code)
	}
}

func TestHandleCreateCollection(t *testing.T) {
	storage := &createCollectionStorage{fakeStorage: &fakeStorage{
		providerConfigs: map[string]api.ProviderResource{
			"p1": {
				Resource: api.Resource{ID: "p1"},
				ProviderConfig: api.ProviderConfig{
					Benchmarks: []api.BenchmarkResource{{ID: "b1", URL: "https://example.com/b1"}},
				},
			},
		},
	}}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	body := `
	{
	  "name": "My Collection",
	  "description": "A test collection",
	  "category": "test",
	  "benchmarks":[
	    {
	      "id": "b1",
		  "provider_id": "p1"
		}
	  ]
	}`

	req := &providersRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/collections"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{},
	}
	req.SetBody([]byte(body))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleCreateCollection(ctx, req, resp)

	if recorder.Code != 201 {
		t.Fatalf("expected status 201, got %d body %s", recorder.Code, recorder.Body.String())
	}
	var got api.CollectionResource
	if err := json.NewDecoder(recorder.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Resource.ID == "" {
		t.Error("expected non-empty resource ID")
	}
	if got.Status == nil || got.Status.RunCount != 0 {
		t.Errorf("expected new custom collection status with run_count 0, got %+v", got.Status)
	}
	if got.Name != "My Collection" {
		t.Errorf("expected name My Collection, got %s", got.Name)
	}
	if len(got.Benchmarks) != 1 {
		t.Fatalf("expected 1 benchmark, got %d", len(got.Benchmarks))
	}
	if got.Benchmarks[0].URL != "https://example.com/b1" {
		t.Errorf("benchmark url = %q, want https://example.com/b1", got.Benchmarks[0].URL)
	}
}

func TestHandleCreateCollection_RequiresCategoryOrDomains(t *testing.T) {
	storage := &createCollectionStorage{fakeStorage: &fakeStorage{}}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/collections"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{},
	}
	req.SetBody([]byte(`{
		"name": "My Collection",
		"benchmarks": [{"id": "b1", "provider_id": "p1"}]
	}`))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleCreateCollection(ctx, req, resp)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d body %s", http.StatusBadRequest, recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "either category or a non-empty domains array must be provided") {
		t.Fatalf("expected classification validation error, got %s", recorder.Body.String())
	}
}

func TestHandleCreateCollection_AllowsDomainsWithoutCategory(t *testing.T) {
	storage := &createCollectionStorage{fakeStorage: &fakeStorage{
		providerConfigs: map[string]api.ProviderResource{
			"p1": {
				Resource: api.Resource{ID: "p1"},
				ProviderConfig: api.ProviderConfig{
					Benchmarks: []api.BenchmarkResource{{ID: "b1", URL: "https://example.com/b1"}},
				},
			},
		},
	}}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/collections"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{},
	}
	req.SetBody([]byte(`{
		"name": "My Collection",
		"domains": ["knowledge_and_reasoning"],
		"benchmarks": [{"id": "b1", "provider_id": "p1"}]
	}`))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleCreateCollection(ctx, req, resp)

	if recorder.Code != http.StatusCreated {
		t.Fatalf("expected status %d, got %d body %s", http.StatusCreated, recorder.Code, recorder.Body.String())
	}
	var got api.CollectionResource
	if err := json.NewDecoder(recorder.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Category != "" {
		t.Errorf("expected no category, got %q", got.Category)
	}
	if !reflect.DeepEqual(got.Domains, []string{"knowledge_and_reasoning"}) {
		t.Errorf("Domains: got %v, want [knowledge_and_reasoning]", got.Domains)
	}
}

func TestHandleGetCollection(t *testing.T) {
	coll := &api.CollectionResource{
		Resource: api.Resource{ID: "coll-123"},
		CollectionConfig: api.CollectionConfig{
			Name:        "Found Collection",
			Description: "Test",
			Benchmarks:  []api.CollectionBenchmarkConfig{},
		},
	}
	storage := &getCollectionStorage{fakeStorage: &fakeStorage{}, collection: coll}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/collections/coll-123"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "coll-123"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleGetCollection(ctx, req, resp)

	if recorder.Code != 200 {
		t.Fatalf("expected status 200, got %d body %s", recorder.Code, recorder.Body.String())
	}
	var got api.CollectionResource
	if err := json.NewDecoder(recorder.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Resource.ID != "coll-123" {
		t.Errorf("expected id coll-123, got %s", got.Resource.ID)
	}
}

func TestHandleGetCollection_MissingPathParam(t *testing.T) {
	storage := &fakeStorage{}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/collections/"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{}, // no collection_id
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleGetCollection(ctx, req, resp)

	if recorder.Code != 400 {
		t.Fatalf("expected status 400 for missing path param, got %d", recorder.Code)
	}
}

func TestHandleUpdateCollection(t *testing.T) {
	storage := &updatePatchDeleteCollectionStorage{
		fakeStorage: &fakeStorage{
			providerConfigs: map[string]api.ProviderResource{
				"p1": {
					Resource: api.Resource{ID: "p1"},
					ProviderConfig: api.ProviderConfig{
						Benchmarks: []api.BenchmarkResource{{ID: "b1", URL: "https://example.com/b1"}},
					},
				},
			},
		},
		collection: &api.CollectionResource{
			Resource: api.Resource{ID: "coll-update"},
			CollectionConfig: api.CollectionConfig{
				Name:        "Original",
				Description: "Original",
				Benchmarks:  []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}},
			},
		},
	}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	body := `
	{
	  "name": "Updated Name",
	  "description": "Updated desc",
	  "category": "test",
	  "benchmarks":[
	    {
	      "id": "b1",
		  "provider_id": "p1"
		}
	  ]
	}`

	req := &providersRequest{
		MockRequest: createMockRequest("PUT", "/api/v1/evaluations/collections/coll-update"),
		pathValues:  map[string]string{constants.PathParameterCollectionID: "coll-update"},
	}
	req.SetBody([]byte(body))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleUpdateCollection(ctx, req, resp)

	if recorder.Code != 200 {
		t.Fatalf("expected status 200, got %d body %s", recorder.Code, recorder.Body.String())
	}
	var got api.CollectionResource
	if err := json.NewDecoder(recorder.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Name != "Updated Name" {
		t.Errorf("expected name Updated Name, got %s", got.Name)
	}
	if len(got.Benchmarks) != 1 || got.Benchmarks[0].URL != "https://example.com/b1" {
		t.Errorf("expected benchmark URL from provider on update, got %+v", got.Benchmarks)
	}
}

// patchReceivedHook holds the patch pointer last passed to PatchCollection (shared across WithContext copies).
type patchReceivedHook struct {
	patches *api.Patch
}

type patchCaptureCollectionStorage struct {
	*fakeStorage
	collection *api.CollectionResource
	hook       *patchReceivedHook
}

func (s *patchCaptureCollectionStorage) WithLogger(_ *slog.Logger) abstractions.Storage {
	c := *s
	return &c
}
func (s *patchCaptureCollectionStorage) WithContext(_ context.Context) abstractions.Storage {
	c := *s
	return &c
}
func (s *patchCaptureCollectionStorage) WithTenant(_ api.Tenant) abstractions.Storage {
	c := *s
	return &c
}
func (s *patchCaptureCollectionStorage) WithOwner(_ api.User) abstractions.Storage {
	c := *s
	return &c
}

func (s *patchCaptureCollectionStorage) GetCollection(id string) (*api.CollectionResource, error) {
	if s.collection != nil && s.collection.Resource.ID == id {
		return s.collection, nil
	}
	return nil, serviceerrors.NewServiceError(messages.ResourceNotFound, "Type", "collection", "ResourceId", id)
}

func (s *patchCaptureCollectionStorage) PatchCollection(_ string, patches *api.Patch) (*api.CollectionResource, error) {
	if s.hook != nil {
		s.hook.patches = patches
	}
	return s.collection, nil
}

func TestHandlePatchCollection_EnrichesFullBenchmarkElementBeforeStorage(t *testing.T) {
	hook := &patchReceivedHook{}
	storage := &patchCaptureCollectionStorage{
		fakeStorage: &fakeStorage{
			providerConfigs: map[string]api.ProviderResource{
				"p1": {
					Resource: api.Resource{ID: "p1"},
					ProviderConfig: api.ProviderConfig{
						Benchmarks: []api.BenchmarkResource{{ID: "b1", URL: "https://patch.example/b1"}},
					},
				},
			},
		},
		collection: &api.CollectionResource{
			Resource: api.Resource{ID: "coll-patch-url"},
			CollectionConfig: api.CollectionConfig{
				Name:     "n",
				Category: "c",
				Benchmarks: []api.CollectionBenchmarkConfig{
					{Ref: api.Ref{ID: "b1"}, ProviderID: "p1", URL: "https://patch.example/b1"},
				},
			},
		},
		hook: hook,
	}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	body := `[{"op":"replace","path":"/benchmarks/0","value":{"id":"b1","provider_id":"p1"}}]`
	req := &providersRequest{
		MockRequest: createMockRequest("PATCH", "/api/v1/evaluations/collections/coll-patch-url"),
		pathValues:  map[string]string{constants.PathParameterCollectionID: "coll-patch-url"},
	}
	req.SetBody([]byte(body))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandlePatchCollection(ctx, req, resp)

	if recorder.Code != 200 {
		t.Fatalf("expected status 200, got %d body %s", recorder.Code, recorder.Body.String())
	}
	if hook.patches == nil || len(*hook.patches) != 1 {
		t.Fatalf("expected one patch passed to storage, got %#v", hook.patches)
	}
	m, ok := (*hook.patches)[0].Value.(map[string]any)
	if !ok {
		t.Fatalf("expected patch value map, got %T", (*hook.patches)[0].Value)
	}
	if m["url"] != "https://patch.example/b1" {
		t.Fatalf("storage should receive enriched url, got %#v", m["url"])
	}
}

func TestHandlePatchCollection_EnrichesFullBenchmarksArrayBeforeStorage(t *testing.T) {
	hook := &patchReceivedHook{}
	storage := &patchCaptureCollectionStorage{
		fakeStorage: &fakeStorage{
			providerConfigs: map[string]api.ProviderResource{
				"p1": {
					Resource: api.Resource{ID: "p1"},
					ProviderConfig: api.ProviderConfig{
						Benchmarks: []api.BenchmarkResource{{ID: "b1", URL: "https://patch.example/b1"}},
					},
				},
				"p2": {
					Resource: api.Resource{ID: "p2"},
					ProviderConfig: api.ProviderConfig{
						Benchmarks: []api.BenchmarkResource{{ID: "b2", URL: "https://patch.example/b2"}},
					},
				},
			},
		},
		collection: &api.CollectionResource{
			Resource: api.Resource{ID: "coll-patch-url-array"},
			CollectionConfig: api.CollectionConfig{
				Name:     "n",
				Category: "c",
				Benchmarks: []api.CollectionBenchmarkConfig{
					{Ref: api.Ref{ID: "b1"}, ProviderID: "p1", URL: "https://patch.example/b1"},
				},
			},
		},
		hook: hook,
	}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	body := `[{"op":"replace","path":"/benchmarks","value":[{"id":"b1","provider_id":"p1"},{"id":"b2","provider_id":"p2"}]}]`
	req := &providersRequest{
		MockRequest: createMockRequest("PATCH", "/api/v1/evaluations/collections/coll-patch-url-array"),
		pathValues:  map[string]string{constants.PathParameterCollectionID: "coll-patch-url-array"},
	}
	req.SetBody([]byte(body))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandlePatchCollection(ctx, req, resp)

	if recorder.Code != 200 {
		t.Fatalf("expected status 200, got %d body %s", recorder.Code, recorder.Body.String())
	}
	if hook.patches == nil || len(*hook.patches) != 1 {
		t.Fatalf("expected one patch passed to storage, got %#v", hook.patches)
	}
	arr, ok := (*hook.patches)[0].Value.([]any)
	if !ok {
		t.Fatalf("expected patch value array, got %T", (*hook.patches)[0].Value)
	}
	if len(arr) != 2 {
		t.Fatalf("expected two benchmarks in patch value, got %d", len(arr))
	}
	m0, _ := arr[0].(map[string]any)
	m1, _ := arr[1].(map[string]any)
	if m0["url"] != "https://patch.example/b1" || m1["url"] != "https://patch.example/b2" {
		t.Fatalf("storage should receive enriched urls, got %#v and %#v", m0["url"], m1["url"])
	}
}

func TestHandlePatchCollection(t *testing.T) {
	storage := &updatePatchDeleteCollectionStorage{
		fakeStorage: &fakeStorage{},
		collection: &api.CollectionResource{
			Resource: api.Resource{ID: "coll-patch"},
			CollectionConfig: api.CollectionConfig{
				Name:        "Original",
				Description: "Original",
				Benchmarks:  []api.CollectionBenchmarkConfig{},
			},
		},
	}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	body := `[{"op":"replace","path":"/name","value":"Patched Name"}]`
	req := &providersRequest{
		MockRequest: createMockRequest("PATCH", "/api/v1/evaluations/collections/coll-patch"),
		pathValues:  map[string]string{constants.PathParameterCollectionID: "coll-patch"},
	}
	req.SetBody([]byte(body))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandlePatchCollection(ctx, req, resp)

	if recorder.Code != 200 {
		t.Fatalf("expected status 200, got %d body %s", recorder.Code, recorder.Body.String())
	}
}

func TestHandleDeleteCollection(t *testing.T) {
	storage := &updatePatchDeleteCollectionStorage{fakeStorage: &fakeStorage{}}
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("DELETE", "/api/v1/evaluations/collections/coll-del"),
		pathValues:  map[string]string{constants.PathParameterCollectionID: "coll-del"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "test-user", "test-tenant")

	h.HandleDeleteCollection(ctx, req, resp)

	if recorder.Code != 204 {
		t.Fatalf("expected status 204, got %d", recorder.Code)
	}
}

// tenantTrackingStorage records tenant and owner passed via WithTenant/WithOwner.
type tenantTrackingStorage struct {
	*fakeStorage
	tenant api.Tenant
	owner  api.User
}

func (s *tenantTrackingStorage) WithLogger(_ *slog.Logger) abstractions.Storage     { return s }
func (s *tenantTrackingStorage) WithContext(_ context.Context) abstractions.Storage { return s }
func (s *tenantTrackingStorage) WithTenant(t api.Tenant) abstractions.Storage       { s.tenant = t; return s }
func (s *tenantTrackingStorage) WithOwner(u api.User) abstractions.Storage          { s.owner = u; return s }
func (s *tenantTrackingStorage) GetCollections(_ *abstractions.QueryFilter) (*abstractions.QueryResults[api.CollectionResource], error) {
	return &abstractions.QueryResults[api.CollectionResource]{Items: []api.CollectionResource{}, TotalCount: 0}, nil
}
func (s *tenantTrackingStorage) GetCollection(id string) (*api.CollectionResource, error) {
	return &api.CollectionResource{Resource: api.Resource{ID: id}}, nil
}
func (s *tenantTrackingStorage) CreateCollection(_ *api.CollectionResource) error { return nil }
func (s *tenantTrackingStorage) UpdateCollection(_ string, _ *api.CollectionConfig) (*api.CollectionResource, error) {
	return nil, nil
}
func (s *tenantTrackingStorage) PatchCollection(_ string, _ *api.Patch) (*api.CollectionResource, error) {
	return nil, nil
}
func (s *tenantTrackingStorage) DeleteCollection(_ string) error { return nil }

func TestCollectionHandlers_PropagateTenantAndOwner(t *testing.T) {
	validate := testhelpers.NewValidator(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	tests := []struct {
		name    string
		method  string
		path    string
		body    string
		pathVal map[string]string
		handler func(h *handlers.Handlers, ctx *executioncontext.ExecutionContext, req *providersRequest, resp MockResponseWrapper)
	}{
		{
			name:   "ListCollections",
			method: "GET",
			path:   "/api/v1/evaluations/collections",
			handler: func(h *handlers.Handlers, ctx *executioncontext.ExecutionContext, req *providersRequest, resp MockResponseWrapper) {
				h.HandleListCollections(ctx, req, resp)
			},
		},
		{
			name:   "CreateCollection",
			method: "POST",
			path:   "/api/v1/evaluations/collections",
			body:   `{"name":"Test","benchmarks":[{"id":"b1","provider_id":"p1"}]}`,
			handler: func(h *handlers.Handlers, ctx *executioncontext.ExecutionContext, req *providersRequest, resp MockResponseWrapper) {
				h.HandleCreateCollection(ctx, req, resp)
			},
		},
		{
			name:    "GetCollection",
			method:  "GET",
			path:    "/api/v1/evaluations/collections/coll-1",
			pathVal: map[string]string{constants.PathParameterCollectionID: "coll-1"},
			handler: func(h *handlers.Handlers, ctx *executioncontext.ExecutionContext, req *providersRequest, resp MockResponseWrapper) {
				h.HandleGetCollection(ctx, req, resp)
			},
		},
		{
			name:    "UpdateCollection",
			method:  "PUT",
			path:    "/api/v1/evaluations/collections/coll-1",
			body:    `{"name":"Updated","benchmarks":[{"id":"b1","provider_id":"p1"}]}`,
			pathVal: map[string]string{constants.PathParameterCollectionID: "coll-1"},
			handler: func(h *handlers.Handlers, ctx *executioncontext.ExecutionContext, req *providersRequest, resp MockResponseWrapper) {
				h.HandleUpdateCollection(ctx, req, resp)
			},
		},
		{
			name:    "PatchCollection",
			method:  "PATCH",
			path:    "/api/v1/evaluations/collections/coll-1",
			body:    `[{"op":"replace","path":"/name","value":"Patched"}]`,
			pathVal: map[string]string{constants.PathParameterCollectionID: "coll-1"},
			handler: func(h *handlers.Handlers, ctx *executioncontext.ExecutionContext, req *providersRequest, resp MockResponseWrapper) {
				h.HandlePatchCollection(ctx, req, resp)
			},
		},
		{
			name:    "DeleteCollection",
			method:  "DELETE",
			path:    "/api/v1/evaluations/collections/coll-1",
			pathVal: map[string]string{constants.PathParameterCollectionID: "coll-1"},
			handler: func(h *handlers.Handlers, ctx *executioncontext.ExecutionContext, req *providersRequest, resp MockResponseWrapper) {
				h.HandleDeleteCollection(ctx, req, resp)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storage := &tenantTrackingStorage{fakeStorage: &fakeStorage{}}
			h := handlers.New(storage, validate, &fakeRuntime{}, nil, nil, nil, nil, nil)

			req := &providersRequest{
				MockRequest: createMockRequest(tt.method, tt.path),
				queryValues: map[string][]string{},
				pathValues:  tt.pathVal,
			}
			if tt.body != "" {
				req.SetBody([]byte(tt.body))
			}
			recorder := httptest.NewRecorder()
			resp := MockResponseWrapper{recorder: recorder}
			ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "my-user", "my-tenant")

			tt.handler(h, ctx, req, resp)

			if storage.tenant != "my-tenant" {
				t.Errorf("expected tenant 'my-tenant', got '%s'", storage.tenant)
			}
			if storage.owner != "my-user" {
				t.Errorf("expected owner 'my-user', got '%s'", storage.owner)
			}
		})
	}
}

// cloneCollectionStorage supports clone handler tests
type cloneCollectionStorage struct {
	*fakeStorage
	source  *api.CollectionResource
	created *api.CollectionResource
}

func (s *cloneCollectionStorage) WithLogger(_ *slog.Logger) abstractions.Storage     { return s }
func (s *cloneCollectionStorage) WithContext(_ context.Context) abstractions.Storage { return s }
func (s *cloneCollectionStorage) WithTenant(_ api.Tenant) abstractions.Storage       { return s }
func (s *cloneCollectionStorage) WithOwner(_ api.User) abstractions.Storage          { return s }

func (s *cloneCollectionStorage) GetCollection(id string) (*api.CollectionResource, error) {
	if s.source != nil && s.source.Resource.ID == id {
		return s.source, nil
	}
	if s.created != nil && s.created.Resource.ID == id {
		return s.created, nil
	}
	return nil, serviceerrors.NewServiceError(messages.ResourceNotFound, "Type", "collection", "ResourceId", id)
}

func (s *cloneCollectionStorage) CreateCollection(c *api.CollectionResource) error {
	s.created = c
	return nil
}

func TestHandleCloneCollection_Success(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	source := &api.CollectionResource{
		Resource: api.Resource{ID: "src-1", Owner: "system"},
		CollectionConfig: api.CollectionConfig{
			Name: "RAG Eval v1", Category: "doc",
			Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "crag"}, ProviderID: "ragas"}},
		},
	}
	storage := &cloneCollectionStorage{fakeStorage: &fakeStorage{}, source: source}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/collections/src-1/clones"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "src-1"},
	}
	req.SetBody([]byte(`{"name":"my-clone"}`))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleCloneCollection(ctx, req, resp)

	if recorder.Code != 201 {
		t.Fatalf("expected 201, got %d: %s", recorder.Code, recorder.Body.String())
	}
	if storage.created == nil {
		t.Fatal("expected a collection to be created")
	}
	if storage.created.Name != "my-clone" {
		t.Errorf("expected name 'my-clone', got %q", storage.created.Name)
	}
	if storage.created.DerivedFrom != "src-1" {
		t.Errorf("expected DerivedFrom 'src-1', got %q", storage.created.DerivedFrom)
	}
	if storage.created.CurationOrder != 0 {
		t.Errorf("cloned collection must have CurationOrder=0, got %d", storage.created.CurationOrder)
	}
}

func TestHandleCloneCollection_SourceNotFound(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	storage := &cloneCollectionStorage{fakeStorage: &fakeStorage{}}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/collections/missing/clones"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "missing"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleCloneCollection(ctx, req, resp)

	if recorder.Code != 404 {
		t.Errorf("expected 404, got %d", recorder.Code)
	}
}

func TestHandleUpdateCollection_CuratedCollectionReturns403(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	curated := &api.CollectionResource{
		Resource: api.Resource{ID: "curated-1", Owner: "tenant-user"},
		CollectionConfig: api.CollectionConfig{
			Name: "Curated RAG", Category: "rag", CurationOrder: 1,
			Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "crag"}, ProviderID: "ragas"}},
		},
	}
	storage := &updatePatchDeleteCollectionStorage{fakeStorage: &fakeStorage{}, collection: curated}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	body := `{"name":"updated","category":"rag","benchmarks":[{"id":"crag","provider_id":"ragas"}]}`
	req := &providersRequest{
		MockRequest: createMockRequest("PUT", "/api/v1/evaluations/collections/curated-1"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "curated-1"},
	}
	req.SetBody([]byte(body))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleUpdateCollection(ctx, req, resp)

	if recorder.Code != 403 {
		t.Errorf("expected 403 (ReadOnlyCollection) for curated collection, got %d: %s", recorder.Code, recorder.Body.String())
	}
}

func TestHandleListCollections_NewParamsAccepted(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	storage := &listCollectionsStorage{fakeStorage: &fakeStorage{}, collections: []api.CollectionResource{}}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	newParams := []string{"domains", "tasks", "modalities", "industries", "evaluation_targets"}
	for _, param := range newParams {
		param := param
		t.Run(param, func(t *testing.T) {
			t.Parallel()
			req := &providersRequest{
				MockRequest: createMockRequest("GET", "/api/v1/evaluations/collections"),
				queryValues: map[string][]string{param: {"test-value"}},
				pathValues:  map[string]string{},
			}
			recorder := httptest.NewRecorder()
			resp := MockResponseWrapper{recorder: recorder}
			ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

			h.HandleListCollections(ctx, req, resp)

			if recorder.Code == 400 {
				t.Errorf("param %q should be accepted, got 400: %s", param, recorder.Body.String())
			}
		})
	}
}

func TestHandleCloneCollection_CopiesToTenantScope(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	source := &api.CollectionResource{
		Resource: api.Resource{ID: "src-2", Owner: "system"},
		CollectionConfig: api.CollectionConfig{
			Name: "Curated Source", Category: "doc", CurationOrder: 5,
			Domains:    []string{"grounded_document_understanding"},
			Tasks:      []string{"rag"},
			Modalities: []string{"text"},
			Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}},
		},
	}
	storage := &cloneCollectionStorage{fakeStorage: &fakeStorage{}, source: source}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/collections/src-2/clones"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "src-2"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "cloner", "tenant-x")

	h.HandleCloneCollection(ctx, req, resp)

	if recorder.Code != 201 {
		t.Fatalf("expected 201, got %d: %s", recorder.Code, recorder.Body.String())
	}
	if storage.created == nil {
		t.Fatal("expected collection to be created")
	}
	// Domains/Tasks/Modalities are copied from source
	if len(storage.created.Domains) == 0 {
		t.Error("expected Domains to be copied from source")
	}
	// CurationOrder must be reset to 0
	if storage.created.CurationOrder != 0 {
		t.Errorf("CurationOrder must be 0 for clone, got %d", storage.created.CurationOrder)
	}
	// Owner should be the cloner, not "system"
	if storage.created.Resource.Owner != "cloner" {
		t.Errorf("Owner: got %q, want %q", storage.created.Resource.Owner, "cloner")
	}
}

func TestHandlePatchCollection_CuratedReturns403(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	curated := &api.CollectionResource{
		Resource: api.Resource{ID: "curated-patch", Owner: "tenant-user"},
		CollectionConfig: api.CollectionConfig{
			Name: "Curated", Category: "rag", CurationOrder: 1,
			Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "crag"}, ProviderID: "ragas"}},
		},
	}
	storage := &updatePatchDeleteCollectionStorage{fakeStorage: &fakeStorage{}, collection: curated}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("PATCH", "/api/v1/evaluations/collections/curated-patch"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "curated-patch"},
	}
	req.SetBody([]byte(`[{"op":"replace","path":"/name","value":"new"}]`))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandlePatchCollection(ctx, req, resp)

	if recorder.Code != 403 {
		t.Errorf("expected 403 (ReadOnlyCollection) for curated collection, got %d: %s", recorder.Code, recorder.Body.String())
	}
}

func TestHandleUpdateCollection_SystemCollectionReturns403(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	sysColl := &api.CollectionResource{
		Resource: api.Resource{ID: "sys-put", Owner: "system"},
		CollectionConfig: api.CollectionConfig{
			Name: "System", Category: "test",
			Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}},
		},
	}
	storage := &updatePatchDeleteCollectionStorage{fakeStorage: &fakeStorage{}, collection: sysColl}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	body := `{"name":"new","category":"test","benchmarks":[{"id":"b1","provider_id":"p1"}]}`
	req := &providersRequest{
		MockRequest: createMockRequest("PUT", "/api/v1/evaluations/collections/sys-put"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "sys-put"},
	}
	req.SetBody([]byte(body))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleUpdateCollection(ctx, req, resp)

	if recorder.Code != 403 {
		t.Errorf("expected 403 for system collection, got %d: %s", recorder.Code, recorder.Body.String())
	}
}
func TestHandlePatchCollection_SystemCollectionReturns403(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	sysColl := &api.CollectionResource{
		Resource: api.Resource{ID: "sys-patch", Owner: "system"},
		CollectionConfig: api.CollectionConfig{
			Name: "System", Category: "test",
			Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}},
		},
	}
	storage := &updatePatchDeleteCollectionStorage{fakeStorage: &fakeStorage{}, collection: sysColl}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("PATCH", "/api/v1/evaluations/collections/sys-patch"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "sys-patch"},
	}
	req.SetBody([]byte(`[{"op":"replace","path":"/name","value":"new"}]`))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandlePatchCollection(ctx, req, resp)

	if recorder.Code != 403 {
		t.Errorf("expected 403 for system collection, got %d: %s", recorder.Code, recorder.Body.String())
	}
}

func TestEnrichCollectionFromProviders_AutoPopulatesDomains(t *testing.T) {
	t.Parallel()
	storage := &fakeStorage{
		providerConfigs: map[string]api.ProviderResource{
			"p1": {
				Resource: api.Resource{ID: "p1"},
				ProviderConfig: api.ProviderConfig{
					Benchmarks: []api.BenchmarkResource{{
						ID:         "b1",
						URL:        "https://example.com/b1",
						Domains:    []string{"knowledge_and_reasoning"},
						Tasks:      []string{"reasoning"},
						Modalities: []string{"text"},
					}},
				},
			},
		},
	}

	coll := &api.CollectionResource{
		CollectionConfig: api.CollectionConfig{
			Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}},
		},
	}
	handlers.EnrichCollectionFromProviders(storage, coll)

	if len(coll.Domains) == 0 {
		t.Error("Domains should be auto-populated from benchmarks")
	}
	if len(coll.Tasks) == 0 {
		t.Error("Tasks should be auto-populated from benchmarks")
	}
	if len(coll.Modalities) == 0 {
		t.Error("Modalities should be auto-populated from benchmarks")
	}
	if coll.Benchmarks[0].URL != "https://example.com/b1" {
		t.Errorf("URL should be enriched from provider, got %q", coll.Benchmarks[0].URL)
	}
}

func TestEnrichCollectionFromProviders_PrefersMetadataEvaluationTargets(t *testing.T) {
	t.Parallel()
	storage := &fakeStorage{
		providerConfigs: map[string]api.ProviderResource{
			"p1": {
				Resource: api.Resource{ID: "p1"},
				ProviderConfig: api.ProviderConfig{
					Benchmarks: []api.BenchmarkResource{
						{
							ID: "b1",
							// The deprecated alias must lose when metadata is set.
							EvaluationTargets: []string{"model"},
							Metadata: &api.BenchmarkMetadata{
								SchemaVersion:     1,
								EvaluationTargets: []string{"agent", "rag_system"},
							},
						},
						{
							ID: "b2",
							// A benchmark without metadata still contributes the
							// deprecated top-level value.
							EvaluationTargets: []string{"model"},
						},
					},
				},
			},
		},
	}

	coll := &api.CollectionResource{
		CollectionConfig: api.CollectionConfig{
			Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}},
		},
	}
	asSet := func(targets []string) map[string]struct{} {
		set := make(map[string]struct{}, len(targets))
		for _, target := range targets {
			set[target] = struct{}{}
		}
		return set
	}

	// b1 alone: metadata.evaluation_targets must win outright, so the deprecated
	// alias's "model" may not appear anywhere in the result.
	handlers.EnrichCollectionFromProviders(storage, coll)
	want := map[string]struct{}{"agent": {}, "rag_system": {}}
	if got := asSet(coll.EvaluationTargets); !reflect.DeepEqual(got, want) {
		t.Fatalf("evaluation_targets = %v, want exactly %v; the deprecated alias must lose when metadata is set", coll.EvaluationTargets, want)
	}

	// b2 has no metadata, so its deprecated top-level value still contributes.
	coll.Benchmarks = append(coll.Benchmarks, api.CollectionBenchmarkConfig{Ref: api.Ref{ID: "b2"}, ProviderID: "p1"})
	coll.EvaluationTargets = nil
	handlers.EnrichCollectionFromProviders(storage, coll)
	want["model"] = struct{}{}
	if got := asSet(coll.EvaluationTargets); !reflect.DeepEqual(got, want) {
		t.Fatalf("evaluation_targets = %v, want the union %v", coll.EvaluationTargets, want)
	}
}

func TestEnrichCollectionFromProviders_ExplicitValuesNotOverridden(t *testing.T) {
	t.Parallel()
	storage := &fakeStorage{
		providerConfigs: map[string]api.ProviderResource{
			"p1": {
				Resource: api.Resource{ID: "p1"},
				ProviderConfig: api.ProviderConfig{
					Benchmarks: []api.BenchmarkResource{{
						ID:      "b1",
						Domains: []string{"knowledge_and_reasoning"},
					}},
				},
			},
		},
	}

	coll := &api.CollectionResource{
		CollectionConfig: api.CollectionConfig{
			Domains:    []string{"software"}, // explicitly set — should not be overridden
			Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}},
		},
	}
	handlers.EnrichCollectionFromProviders(storage, coll)

	if len(coll.Domains) != 1 || coll.Domains[0] != "software" {
		t.Errorf("explicit Domains should not be overridden, got %v", coll.Domains)
	}
}

func TestHandleListCollections_ScopeCuratedRejected(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	storage := &listCollectionsStorage{fakeStorage: &fakeStorage{}, collections: nil}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/collections"),
		queryValues: map[string][]string{"scope": {"curated"}},
		pathValues:  map[string]string{},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleListCollections(ctx, req, resp)

	// scope=curated is no longer a valid scope value; only system and tenant are accepted
	if recorder.Code != 400 {
		t.Errorf("scope=curated should be rejected with 400, got %d: %s", recorder.Code, recorder.Body.String())
	}
}

func TestHandleDeleteCollection_Success(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	coll := &api.CollectionResource{
		Resource: api.Resource{ID: "del-ok", Owner: "user1"},
		CollectionConfig: api.CollectionConfig{
			Name: "Delete Me", Category: "test",
			Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}},
		},
	}
	storage := &updatePatchDeleteCollectionStorage{fakeStorage: &fakeStorage{}, collection: coll}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("DELETE", "/api/v1/evaluations/collections/del-ok"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "del-ok"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleDeleteCollection(ctx, req, resp)

	if recorder.Code != 204 {
		t.Errorf("expected 204, got %d: %s", recorder.Code, recorder.Body.String())
	}
}
func TestHandleDeleteCollection_SystemCollectionReturns403(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	storage := &updatePatchDeleteCollectionStorage{
		fakeStorage: &fakeStorage{},
		collection:  &api.CollectionResource{Resource: api.Resource{ID: "sys-delete", Owner: "system"}},
		deleteErr:   serviceerrors.NewServiceError(messages.ReadOnlyCollection, "CollectionID", "sys-delete"),
	}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("DELETE", "/api/v1/evaluations/collections/sys-delete"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "sys-delete"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleDeleteCollection(ctx, req, resp)

	if recorder.Code != 403 {
		t.Errorf("expected 403 for system collection, got %d: %s", recorder.Code, recorder.Body.String())
	}
}

func TestHandleDeleteCollection_MissingPathParam(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	h := handlers.New(&fakeStorage{}, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)
	req := &providersRequest{
		MockRequest: createMockRequest("DELETE", "/api/v1/evaluations/collections/"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleDeleteCollection(ctx, req, resp)

	if recorder.Code == 204 {
		t.Error("expected non-204 for missing path param")
	}
}

func TestHandleDeleteCollection_StorageError(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	storage := &updatePatchDeleteCollectionStorage{
		fakeStorage: &fakeStorage{},
		collection: &api.CollectionResource{
			Resource: api.Resource{ID: "del-err", Owner: "user1"},
			CollectionConfig: api.CollectionConfig{
				Name: "N", Category: "c",
				Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}},
			},
		},
		deleteErr: serviceerrors.NewServiceError(messages.InternalServerError, "Error", "db error"),
	}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("DELETE", "/api/v1/evaluations/collections/del-err"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "del-err"},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleDeleteCollection(ctx, req, resp)

	if recorder.Code == 204 {
		t.Errorf("expected error response, got 204")
	}
}

func TestHandlePatchCollection_MissingPathParam(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	h := handlers.New(&fakeStorage{}, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)
	req := &providersRequest{
		MockRequest: createMockRequest("PATCH", "/api/v1/evaluations/collections/"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandlePatchCollection(ctx, req, resp)

	if recorder.Code == 200 {
		t.Error("expected non-200 for missing path param")
	}
}

func TestHandlePatchCollection_InvalidJSON(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	h := handlers.New(&fakeStorage{}, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)
	req := &providersRequest{
		MockRequest: createMockRequest("PATCH", "/api/v1/evaluations/collections/coll-1"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "coll-1"},
	}
	req.SetBody([]byte(`not-valid-json`))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandlePatchCollection(ctx, req, resp)

	if recorder.Code == 200 {
		t.Error("expected non-200 for invalid JSON patch body")
	}
}

func TestHandleUpdateCollection_MissingPathParam(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	h := handlers.New(&fakeStorage{}, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)
	req := &providersRequest{
		MockRequest: createMockRequest("PUT", "/api/v1/evaluations/collections/"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleUpdateCollection(ctx, req, resp)

	if recorder.Code != 400 {
		t.Errorf("expected 400 for missing collection ID, got %d", recorder.Code)
	}
}

func TestHandleListCollections_MultiValueFilter(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	collections := []api.CollectionResource{
		{
			Resource:         api.Resource{ID: "c1"},
			CollectionConfig: api.CollectionConfig{Name: "C1", Category: "test", Domains: []string{"rag", "grounding"}, Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}}},
		},
	}
	storage := &listCollectionsStorage{fakeStorage: &fakeStorage{}, collections: collections}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/collections"),
		queryValues: map[string][]string{"domains": {"rag", "grounding"}},
		pathValues:  map[string]string{},
	}
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleListCollections(ctx, req, resp)

	if recorder.Code == 400 {
		t.Errorf("multi-value domains filter should be accepted, got 400: %s", recorder.Body.String())
	}
}

func TestHandleCloneCollection_UnknownFieldRejected(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	source := &api.CollectionResource{
		Resource: api.Resource{ID: "src-unk", Owner: "system"},
		CollectionConfig: api.CollectionConfig{
			Name: "Source", Category: "test",
			Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}},
		},
	}
	storage := &cloneCollectionStorage{fakeStorage: &fakeStorage{}, source: source}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/collections/src-unk/clones"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "src-unk"},
	}
	// unknown_field is not a CollectionConfig field and should be rejected by DisallowUnknownFields
	req.SetBody([]byte(`{"unknown_field": "oops"}`))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleCloneCollection(ctx, req, resp)

	if recorder.Code != 400 {
		t.Errorf("expected 400 for unknown field in clone body, got %d: %s", recorder.Code, recorder.Body.String())
	}
	if storage.created != nil {
		t.Error("collection must not be persisted when unknown field is present")
	}
}

func TestHandleCloneCollection_InvalidJSONBody(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	source := &api.CollectionResource{
		Resource: api.Resource{ID: "src-json", Owner: "system"},
		CollectionConfig: api.CollectionConfig{
			Name: "Source", Category: "test",
			Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}},
		},
	}
	storage := &cloneCollectionStorage{fakeStorage: &fakeStorage{}, source: source}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/collections/src-json/clones"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "src-json"},
	}
	req.SetBody([]byte(`{invalid json`))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleCloneCollection(ctx, req, resp)

	if recorder.Code != 400 {
		t.Errorf("expected 400 for invalid JSON body, got %d: %s", recorder.Code, recorder.Body.String())
	}
}

func TestHandleCloneCollection_InvalidBenchmarkOverride(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)

	source := &api.CollectionResource{
		Resource: api.Resource{ID: "src-bench", Owner: "system"},
		CollectionConfig: api.CollectionConfig{
			Name: "Source", Category: "test",
			Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b1"}, ProviderID: "p1"}},
		},
	}
	storage := &cloneCollectionStorage{fakeStorage: &fakeStorage{}, source: source}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)

	req := &providersRequest{
		MockRequest: createMockRequest("POST", "/api/v1/evaluations/collections/src-bench/clones"),
		queryValues: map[string][]string{},
		pathValues:  map[string]string{constants.PathParameterCollectionID: "src-bench"},
	}
	// Override benchmarks with an entry missing required provider_id
	req.SetBody([]byte(`{"benchmarks":[{"id":"","provider_id":""}]}`))
	recorder := httptest.NewRecorder()
	resp := MockResponseWrapper{recorder: recorder}
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	h.HandleCloneCollection(ctx, req, resp)

	if recorder.Code != 400 {
		t.Errorf("expected 400 for invalid benchmark override, got %d: %s", recorder.Code, recorder.Body.String())
	}
	if storage.created != nil {
		t.Error("collection must not be persisted when validation fails")
	}
}

func TestApplyOverrides_AllFields(t *testing.T) {
	t.Parallel()
	base := api.CollectionConfig{
		Name: "Base", Category: "base", CurationOrder: 5,
		Benchmarks: []api.CollectionBenchmarkConfig{{Ref: api.Ref{ID: "b-base"}, ProviderID: "p1"}},
	}
	customData := map[string]any{"key": "value"}
	overrides := &api.CollectionConfig{
		Name:              "Override",
		Description:       "desc",
		Category:          "override-cat",
		Tags:              []string{"t1"},
		Custom:            &customData,
		Domains:           []string{"d1"},
		Tasks:             []string{"t1"},
		Modalities:        []string{"text"},
		Industries:        []string{"health"},
		EvaluationTargets: []string{"agent"},
		Agent:             &api.CollectionAgentMetadata{Summary: "override-agent"},
	}

	result := base.ApplyOverrides(overrides)

	if result.Name != "Override" {
		t.Errorf("Name: got %q", result.Name)
	}
	if result.Description != "desc" {
		t.Errorf("Description: got %q", result.Description)
	}
	if result.Category != "override-cat" {
		t.Errorf("Category: got %q", result.Category)
	}
	if len(result.Tags) == 0 || result.Tags[0] != "t1" {
		t.Errorf("Tags: got %v", result.Tags)
	}
	if result.Custom == nil {
		t.Error("Custom should be set")
	}
	if result.CurationOrder != 0 {
		t.Errorf("CurationOrder should be 0 (admin-only), got %d", result.CurationOrder)
	}
	// Benchmarks not overridden (no override provided for benchmarks)
	if result.Benchmarks[0].ID != "b-base" {
		t.Errorf("Benchmarks should keep base when no override, got %v", result.Benchmarks)
	}
	if result.Agent == nil || result.Agent.Summary != "override-agent" {
		t.Errorf("Agent: expected override, got %v", result.Agent)
	}
}

func TestHandleListCollections_CurationOrderSort(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validator := testhelpers.NewValidator(t)
	sortBy := ""
	storage := &listCollectionsStorage{
		fakeStorage: &fakeStorage{},
		collections: []api.CollectionResource{},
		lastSortBy:  &sortBy,
	}
	h := handlers.New(storage, validator, &fakeRuntime{}, nil, nil, nil, nil, nil)
	ctx := executioncontext.NewExecutionContext(context.Background(), "req-1", logger, "user1", "tenant1")

	req := &providersRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/collections?sort_by=curation_order"),
		queryValues: map[string][]string{"sort_by": {"curation_order"}},
		pathValues:  map[string]string{},
	}
	recorder := httptest.NewRecorder()
	h.HandleListCollections(ctx, req, MockResponseWrapper{recorder: recorder})
	if recorder.Code != 200 {
		t.Fatalf("expected 200 for curation_order sort, got %d: %s", recorder.Code, recorder.Body.String())
	}
	if sortBy != "curation_order" {
		t.Fatalf("storage sort_by = %q, want curation_order", sortBy)
	}

	invalidReq := &providersRequest{
		MockRequest: createMockRequest("GET", "/api/v1/evaluations/collections?sort_by=name"),
		queryValues: map[string][]string{"sort_by": {"name"}},
		pathValues:  map[string]string{},
	}
	invalidRecorder := httptest.NewRecorder()
	h.HandleListCollections(ctx, invalidReq, MockResponseWrapper{recorder: invalidRecorder})
	if invalidRecorder.Code != 400 {
		t.Errorf("expected 400 for unsupported sort_by, got %d: %s", invalidRecorder.Code, invalidRecorder.Body.String())
	}
}
