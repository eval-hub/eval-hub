package collectiongenerationquality

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/validation"
	"github.com/eval-hub/eval-hub/pkg/api"
	"k8s.io/apimachinery/pkg/util/wait"
)

const (
	evaluationsPath = "/api/v1/evaluations"
	generationPath  = evaluationsPath + "/collections/generation"
	maxResponse     = 8 << 20
)

type fvtClient struct {
	client  *http.Client
	baseURL string
	tenant  string
	user    string
	token   string
}

func (c fvtClient) request(ctx context.Context, method, path string, body []byte, wantStatus int) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("build %s %s request: %w", method, path, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Tenant", c.tenant)
	req.Header.Set("X-User", c.user)
	req.Header.Set("Authorization", "Bearer "+c.token)
	if len(body) != 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(responseBody) > maxResponse {
		return nil, nil, fmt.Errorf("unreadable or oversized response for %s %s", method, path)
	}
	if resp.StatusCode != wantStatus {
		var apiError struct {
			Code string `json:"message_code"`
		}
		_ = json.Unmarshal(responseBody, &apiError)
		return nil, nil, fmt.Errorf("%s %s returned HTTP %d, want %d (message_code=%q)", method, path, resp.StatusCode, wantStatus, apiError.Code)
	}
	return responseBody, resp.Header, nil
}

func (c fvtClient) snapshotCatalog(ctx context.Context, providerIDs []string) ([]catalogEntry, map[benchmarkKey][]string, error) {
	entries := make([]catalogEntry, 0)
	index := make(map[benchmarkKey][]string)
	for _, providerID := range providerIDs {
		path := evaluationsPath + "/providers/" + url.PathEscape(providerID)
		body, _, err := c.request(ctx, http.MethodGet, path, nil, http.StatusOK)
		if err != nil {
			return nil, nil, err
		}
		var provider api.ProviderResource
		if err := json.Unmarshal(body, &provider); err != nil {
			return nil, nil, fmt.Errorf("decode catalog provider %q: %w", providerID, err)
		}
		if provider.Resource.ID != providerID || len(provider.Benchmarks) == 0 {
			return nil, nil, fmt.Errorf("provider %q returned the wrong ID or no benchmarks", providerID)
		}
		for _, benchmark := range provider.Benchmarks {
			key := benchmarkKey{ProviderID: providerID, BenchmarkID: benchmark.ID}
			if _, duplicate := index[key]; duplicate || benchmark.ID == "" {
				return nil, nil, fmt.Errorf("duplicate or empty benchmark ID in provider %q: %q", providerID, benchmark.ID)
			}
			metrics := slices.Clone(benchmark.Metrics)
			if benchmark.PrimaryScore != nil && benchmark.PrimaryScore.Metric != "" {
				metrics = append(metrics, benchmark.PrimaryScore.Metric)
			}
			slices.Sort(metrics)
			metrics = slices.Compact(metrics)
			entries = append(entries, catalogEntry{benchmarkKey: key, Metrics: metrics})
			index[key] = metrics
		}
	}
	slices.SortFunc(entries, func(a, b catalogEntry) int {
		if order := strings.Compare(a.ProviderID, b.ProviderID); order != 0 {
			return order
		}
		return strings.Compare(a.BenchmarkID, b.BenchmarkID)
	})
	return entries, index, nil
}

// Read the generation status and collection fields shared by supported REST versions.
type generationResponse struct {
	Resource api.Resource                   `json:"resource"`
	Status   api.CollectionGenerationStatus `json:"status"`
	Result   *struct {
		Collection json.RawMessage `json:"collection"`
	} `json:"result"`
}

func (c fvtClient) generate(ctx context.Context, request api.CollectionGenerationRequest, interval time.Duration) (json.RawMessage, string, error) {
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, "", err
	}
	body, headers, err := c.request(ctx, http.MethodPost, generationPath, payload, http.StatusAccepted)
	if err != nil {
		return nil, "", err
	}
	var admitted generationResponse
	if err := json.Unmarshal(body, &admitted); err != nil {
		return nil, "", fmt.Errorf("decode generation admission: %w", err)
	}
	id := admitted.Resource.ID
	if id == "" || admitted.Resource.Tenant != api.Tenant(c.tenant) {
		return nil, "", fmt.Errorf("generation admission returned an invalid resource identity")
	}
	location := generationPath + "/" + url.PathEscape(id)
	state := admitted.Status.State
	if headers.Get("Location") != location || admitted.Result != nil || (state != api.OverallStatePending && state != api.OverallStateRunning) {
		return nil, id, fmt.Errorf("generation %q admission should return a pending or running resource, the expected Location, and no result (state %q)", id, state)
	}
	var collection json.RawMessage
	err = wait.PollUntilContextCancel(ctx, interval, true, func(ctx context.Context) (bool, error) {
		body, _, err := c.request(ctx, http.MethodGet, location, nil, http.StatusOK)
		if err != nil {
			return false, err
		}
		var status generationResponse
		if err := json.Unmarshal(body, &status); err != nil {
			return false, fmt.Errorf("decode generation status: %w", err)
		}
		if status.Resource.ID != id || status.Resource.Tenant != api.Tenant(c.tenant) {
			return false, fmt.Errorf("polling returned a different generation identity")
		}
		switch state := status.Status.State; state {
		case api.OverallStatePending, api.OverallStateRunning:
			return false, nil
		case api.OverallStateCompleted:
			if status.Result == nil || len(status.Result.Collection) == 0 {
				return false, errors.New("completed resource has no proposal")
			}
			collection = status.Result.Collection
			return true, nil
		default:
			if failure := status.Status.Error; failure != nil {
				return false, fmt.Errorf("generation %q ended in state %q (%s)", id, state, failure.Code)
			}
			return false, fmt.Errorf("generation %q ended in state %q", id, state)
		}
	})
	if err != nil {
		return nil, id, fmt.Errorf("poll generation %q: %w", id, err)
	}
	return collection, id, nil
}

func (c fvtClient) verifyProposal(ctx context.Context, request api.CollectionGenerationRequest, id string, raw json.RawMessage, catalog map[benchmarkKey][]string, initialCount int) error {
	validator, err := validation.NewValidator()
	if err != nil {
		return err
	}
	var collection api.CollectionConfig
	if err := json.Unmarshal(raw, &collection); err != nil {
		return fmt.Errorf("decode proposed collection: %w", err)
	}
	if err := validator.Struct(collection); err != nil {
		return fmt.Errorf("generation proposal failed the collection schema: %w", err)
	}
	if collection.Name != request.CollectionName || len(collection.Benchmarks) > request.MaxBenchmarks ||
		(collection.Category == "" && len(collection.Domains) == 0) {
		return errors.New("generation proposal failed the expected name, selection size, or classification contract")
	}
	for _, benchmark := range collection.Benchmarks {
		key := benchmarkKey{ProviderID: benchmark.ProviderID, BenchmarkID: benchmark.ID}
		metrics, found := catalog[key]
		if !found {
			return fmt.Errorf("proposal selected unknown benchmark %s/%s", key.ProviderID, key.BenchmarkID)
		}
		if benchmark.PrimaryScore != nil && !slices.Contains(metrics, benchmark.PrimaryScore.Metric) {
			return fmt.Errorf("proposal selected unadvertised metric %q for %s/%s", benchmark.PrimaryScore.Metric, key.ProviderID, key.BenchmarkID)
		}
	}
	count, err := c.countNamedCollections(ctx, collection.Name)
	if err != nil {
		return err
	}
	if count != initialCount {
		return fmt.Errorf("dry run changed the number of collections named %q from %d to %d", collection.Name, initialCount, count)
	}
	_, _, err = c.request(ctx, http.MethodGet, evaluationsPath+"/jobs/"+url.PathEscape(id), nil, http.StatusNotFound)
	return err
}

func (c fvtClient) countNamedCollections(ctx context.Context, name string) (int, error) {
	query := url.Values{"scope": {"tenant"}, "name": {name}, "limit": {"1"}}
	body, _, err := c.request(ctx, http.MethodGet, evaluationsPath+"/collections?"+query.Encode(), nil, http.StatusOK)
	if err != nil {
		return 0, err
	}
	var page api.CollectionResourceList
	if err := json.Unmarshal(body, &page); err != nil {
		return 0, fmt.Errorf("decode collection visibility check: %w", err)
	}
	return page.TotalCount, nil
}

func (c fvtClient) deleteGeneration(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, _, err := c.request(ctx, http.MethodDelete, generationPath+"/"+url.PathEscape(id), nil, http.StatusNoContent)
	return err
}
