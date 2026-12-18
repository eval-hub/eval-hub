package features

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/eval-hub/eval-hub/internal/eval_hub/generation"
	"github.com/eval-hub/eval-hub/pkg/api"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/wait"
)

const generatedCollectionCreatePath = "/api/v1/evaluations/collections"
const collectionGenerationPath = generatedCollectionCreatePath + "/generation"

type collectionGenerationScenario struct {
	*scenarioConfig
	admission                    api.CollectionGenerationResource
	location                     string
	completed                    *api.CollectionGenerationResult
	resultJSON                   json.RawMessage
	collectionJSON               json.RawMessage
	collectionIDsBeforeAdmission map[string]struct{}
}

// The tracking fields are shared by released and current generation APIs.
type generationTrackingResponse struct {
	Resource api.Resource                    `json:"resource"`
	Request  api.CollectionGenerationRequest `json:"request"`
	Status   api.CollectionGenerationStatus  `json:"status"`
	Result   json.RawMessage                 `json:"result"`
}

func InitializeCollectionGenerationSteps(ctx *godog.ScenarioContext, tc *scenarioConfig) {
	sc := &collectionGenerationScenario{scenarioConfig: tc}
	ctx.Step(`^I generate and score one customer-support proposal$`, sc.scoreCustomerSupportProposal)
	ctx.Step(`^the live collection generation fixture is configured$`, generationFixtureConfigured)
	ctx.Step(`^the unconfigured generation target is selected$`, func() error {
		if os.Getenv("FVT_GENERATION_UNCONFIGURED") != "true" {
			return godog.ErrSkip
		}
		return nil
	})
	ctx.Step(`^I prepare a generation input of (\d+) characters$`, func(length int) error {
		tc.values["generation_long_input"] = strings.Repeat("a", length)
		return nil
	})
	ctx.Step(`^I submit a collection generation request with:$`, sc.submit)
	ctx.Step(`^the collection generation request should be admitted$`, sc.checkAdmission)
	ctx.Step(`^the collection generation request should be rejected with (\d+)$`, sc.checkAdmissionRejection)
	ctx.Step(`^I poll the generation Location until it is "([^"]*)"$`, sc.poll)
	ctx.Step(`^the generated proposal should match the collection creation contract$`, sc.checkProposal)
	ctx.Step(`^the generation should use all visible providers$`, func() error {
		if sc.admission.Request.ProviderFilter != "" {
			return fmt.Errorf("unfiltered generation defaulted to %q", sc.admission.Request.ProviderFilter)
		}
		return nil
	})
	ctx.Step(`^the generated proposal should select benchmarks from both "([^"]*)" and "([^"]*)"$`, sc.checkSelectedProviders)
	ctx.Step(`^the completed generation should remain readable after its pod exits$`, sc.checkDurability)
	ctx.Step(`^I record the tenant's existing collections$`, sc.recordCollectionBaseline)
	ctx.Step(`^the generation should leave no collection or ordinary evaluation job$`, sc.checkDryRun)
	ctx.Step(`^I submit the proposal(?: without "(name|description)")? as a separate collection$`, sc.submitCollection)
	ctx.Step(`^the created collection should match the proposal( without a description)?$`, sc.checkCreatedCollection)
	ctx.Step(`^I send a (GET|DELETE) generation request as "([^"]*)"$`, sc.requestAs)
	ctx.Step(`^the guardrail should reject generation with category "([^"]*)"$`, sc.checkGuardrailRejection)
	ctx.Step(`^the guardrail test generator is ready$`, sc.startGuardrailGenerator)
	ctx.Step(`^the guardrail test generator should (receive|not receive) a request$`, sc.checkGuardrailGeneratorCalls)
}

func generationFixtureConfigured() error {
	if os.Getenv("FVT_GENERATION_MODEL_URL") == "" {
		return godog.ErrSkip
	}
	for _, key := range []string{"SERVER_URL", "X_TENANT", "FVT_GENERATION_MODEL_NAME"} {
		if strings.TrimSpace(os.Getenv(key)) == "" {
			return fmt.Errorf("%s is required for live collection generation FVT", key)
		}
	}
	return nil
}

func (sc *collectionGenerationScenario) submit(ctx context.Context, doc *godog.DocString) error {
	body, err := sc.substituteValues(doc.Content)
	if err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		return fmt.Errorf("invalid collection generation test fixture: %w", err)
	}
	if fields == nil {
		return fmt.Errorf("collection generation fixture must be a JSON object")
	}
	if _, ok := fields["model"]; !ok {
		fields["model"], err = json.Marshal(configuredGenerationModel())
		if err != nil {
			return err
		}
	}
	payload, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return sc.submitGeneration(ctx, payload)
}

func configuredGenerationModel() api.ModelRef {
	model := api.ModelRef{Name: os.Getenv("FVT_GENERATION_MODEL_NAME"), URL: os.Getenv("FVT_GENERATION_MODEL_URL")}
	if secret := os.Getenv("FVT_GENERATION_MODEL_SECRET_REF"); secret != "" {
		model.Auth = &api.ModelAuth{SecretRef: secret}
	}
	return model
}

func (sc *collectionGenerationScenario) submitGeneration(ctx context.Context, payload []byte) error {
	return sc.sendScenarioRequest(ctx, http.MethodPost, joinBaseURL(sc.apiFeature.baseURL, collectionGenerationPath), bytes.NewReader(payload), false)
}

func (tc *scenarioConfig) deleteGeneration(ctx context.Context, id string) error {
	// Leave time for the server to persist the result after runtime cleanup.
	const timeout = generation.RuntimeResourceCleanupTimeout + 15*time.Second
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	client := *tc.apiFeature.client
	client.Timeout = timeout
	path := collectionGenerationPath + "/" + url.PathEscape(id)
	endpoint := joinBaseURL(tc.apiFeature.baseURL, path)
	if err := tc.sendScenarioRequestWithClient(ctx, &client, http.MethodDelete, endpoint, nil, false); err != nil {
		return fmt.Errorf("clean up generation %q: %w", id, err)
	}
	if code := tc.response.StatusCode; code != http.StatusNoContent && code != http.StatusNotFound {
		return fmt.Errorf("failed to clean up generation %q: HTTP %d", id, code)
	}
	tc.removeAsset(collectionGenerationAsset, id)
	return nil
}

func (sc *collectionGenerationScenario) trackAdmission() error {
	if err := sc.theResponseStatusShouldBe(http.StatusAccepted); err != nil {
		return err
	}
	var admitted generationTrackingResponse
	if err := json.Unmarshal(sc.body, &admitted); err != nil {
		return fmt.Errorf("decode generation admission: %w", err)
	}
	resource := admitted.Resource
	if resource.ID == "" || resource.Tenant.String() != sc.reqHeaders["X-Tenant"] {
		return fmt.Errorf("invalid admitted generation identity")
	}
	sc.location = sc.response.Header.Get("Location")
	want := collectionGenerationPath + "/" + url.PathEscape(resource.ID)
	if sc.location != want {
		return fmt.Errorf("expected generation Location %q, got %q", want, sc.location)
	}
	// The readback can already contain the worker's final state.
	if err := checkGenerationEnvelope(admitted.Status, admitted.Result); err != nil {
		return fmt.Errorf("invalid generation admission: %w", err)
	}
	sc.admission.Resource = resource
	sc.admission.Request = admitted.Request
	return nil
}

func checkGenerationState(state api.OverallState) error {
	switch state {
	case api.OverallStatePending, api.OverallStateRunning, api.OverallStateCompleted, api.OverallStateFailed, api.OverallStateCancelled:
		return nil
	default:
		return fmt.Errorf("unexpected generation state %q", state)
	}
}

func (sc *collectionGenerationScenario) checkAdmission() error {
	if err := sc.trackAdmission(); err != nil {
		return err
	}
	if err := decodeGenerationResponse(sc.body, &sc.admission); err != nil {
		return err
	}
	resource := sc.admission.Resource
	if resource.Owner == "" || resource.CreatedAt.IsZero() || resource.UpdatedAt.Before(resource.CreatedAt) {
		return fmt.Errorf("invalid admitted generation owner or timestamps")
	}
	return nil
}

func (sc *collectionGenerationScenario) checkAdmissionRejection(status int) error {
	if err := sc.theResponseStatusShouldBe(status); err != nil {
		return err
	}
	if sc.response.Header.Get("Location") != "" {
		return fmt.Errorf("rejected generation returned a polling Location")
	}
	var response map[string]json.RawMessage
	if err := json.Unmarshal(sc.body, &response); err != nil {
		return err
	}
	if _, admitted := response["resource"]; admitted {
		return fmt.Errorf("rejected generation returned a resource")
	}
	return nil
}

func decodeGenerationResponse(body []byte, response *api.CollectionGenerationResource) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(response); err != nil {
		return fmt.Errorf("decode generation resource: %w", err)
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return err
	}
	return checkGenerationEnvelope(response.Status, envelope["result"])
}

func checkGenerationEnvelope(status api.CollectionGenerationStatus, result json.RawMessage) error {
	if err := checkGenerationState(status.State); err != nil {
		return err
	}
	if status.State == api.OverallStateCompleted {
		if len(result) == 0 || bytes.Equal(bytes.TrimSpace(result), []byte("null")) {
			return fmt.Errorf("completed generation omitted its proposal")
		}
	} else if len(result) != 0 {
		return fmt.Errorf("generation in state %q returned a proposal", status.State)
	}
	if (status.State == api.OverallStateFailed) != (status.Error != nil) {
		return fmt.Errorf("generation in state %q has an invalid error envelope", status.State)
	}
	return checkGenerationProgress(status)
}

func checkGenerationProgress(status api.CollectionGenerationStatus) error {
	progress := status.Progress
	if progress == nil {
		return nil
	}
	if status.State != api.OverallStateRunning {
		return fmt.Errorf("progress was returned in state %q", status.State)
	}
	phases := []string{"guardrails", "catalog_discovery", "model_generation", "validation", "finalization"}
	if !slices.Contains(phases, progress.Phase) || progress.UpdatedAt.IsZero() {
		return fmt.Errorf("invalid generation progress phase or update timestamp")
	}
	if action := progress.LastCompletedAction; action != nil {
		actions := []string{
			"model_call", "guardrails_check", "guardrails_output_check", "search_benchmarks",
			"get_provider_details", "list_collections", "validate_proposal", "resolve_runtime_requirements",
			"calibrate_proposal", "finalize_proposal",
		}
		if !slices.Contains(actions, action.Name) || action.CompletedAt.IsZero() || action.CompletedAt.After(progress.UpdatedAt) {
			return fmt.Errorf("invalid last completed generation action or timestamp")
		}
	}
	return nil
}

func (sc *collectionGenerationScenario) readGenerationStatus(ctx context.Context) (generationTrackingResponse, error) {
	var polled generationTrackingResponse
	if sc.location == "" {
		return polled, fmt.Errorf("no generation Location was admitted")
	}
	if err := sc.iSendARequestWithContext(ctx, http.MethodGet, sc.location, "", "poll collection generation"); err != nil {
		return polled, err
	}
	if err := sc.theResponseStatusShouldBe(http.StatusOK); err != nil {
		return polled, err
	}
	if err := json.Unmarshal(sc.body, &polled); err != nil {
		return polled, fmt.Errorf("decode generation status: %w", err)
	}
	if err := checkGenerationEnvelope(polled.Status, polled.Result); err != nil {
		return polled, err
	}
	admitted := sc.admission
	if polled.Resource.ID != admitted.Resource.ID || polled.Resource.Tenant != admitted.Resource.Tenant ||
		polled.Resource.Owner != admitted.Resource.Owner || !polled.Resource.CreatedAt.Equal(admitted.Resource.CreatedAt) ||
		!reflect.DeepEqual(polled.Request, admitted.Request) {
		return polled, fmt.Errorf("polled generation changed the admitted identity or normalized request")
	}
	return polled, nil
}

func (sc *collectionGenerationScenario) readGeneration(ctx context.Context) (api.CollectionGenerationResource, error) {
	var polled api.CollectionGenerationResource
	if _, err := sc.readGenerationStatus(ctx); err != nil {
		return polled, err
	}
	err := decodeGenerationResponse(sc.body, &polled)
	return polled, err
}

func (sc *collectionGenerationScenario) poll(ctx context.Context, expected string) error {
	return sc.pollGeneration(ctx, expected, func() error {
		var polled api.CollectionGenerationResource
		if err := decodeGenerationResponse(sc.body, &polled); err != nil {
			return err
		}
		sc.completed = polled.Result
		return nil
	})
}

func (sc *collectionGenerationScenario) pollGeneration(ctx context.Context, expected string, checkEnvelope func() error) error {
	var lastState api.OverallState
	err := wait.PollUntilContextTimeout(ctx, sc.waitInterval, sc.waitDeadline, true, func(ctx context.Context) (bool, error) {
		polled, err := sc.readGenerationStatus(ctx)
		if err != nil {
			return false, err
		}
		if checkEnvelope != nil {
			if err := checkEnvelope(); err != nil {
				return false, err
			}
		}
		lastState = polled.Status.State
		if lastState.String() == expected {
			if lastState == api.OverallStateCompleted {
				var result struct {
					Collection json.RawMessage `json:"collection"`
				}
				if err := json.Unmarshal(polled.Result, &result); err != nil {
					return false, err
				}
				if len(result.Collection) == 0 {
					return false, fmt.Errorf("completed generation omitted its proposal")
				}
				sc.resultJSON = polled.Result
				sc.collectionJSON = result.Collection
			}
			return true, nil
		}
		if lastState.IsTerminalState() {
			return false, fmt.Errorf("unexpected terminal generation state %q (%+v)", lastState, polled.Status.Error)
		}
		return false, nil
	})
	if err != nil {
		return fmt.Errorf("waiting for generation %q to reach %q (last state %q): %w", sc.admission.Resource.ID, expected, lastState, err)
	}
	return nil
}

func (sc *collectionGenerationScenario) checkProposal(ctx context.Context) error {
	result := sc.completed
	if result == nil || result.Actions == nil || result.Explanation.RejectedBenchmarks == nil {
		return fmt.Errorf("completed proposal omitted its result, action array, or rejected benchmark array")
	}
	if err := generation.ValidateResult(sc.admission.Request, *result); err != nil {
		return fmt.Errorf("invalid completed proposal: %w", err)
	}

	// Read the catalog under the same tenant and preserve the poll response for subsequent steps.
	response, body, method, endpoint := sc.response, sc.body, sc.lastMethod, sc.lastURL
	defer func() {
		sc.response, sc.body, sc.lastMethod, sc.lastURL = response, body, method, endpoint
	}()
	catalog := make(map[string]map[string][]string)
	check := func(providerID, benchmarkID string, primary *api.PrimaryScore) error {
		if catalog[providerID] == nil {
			provider, err := sc.readGenerationProvider(ctx, providerID)
			if err != nil {
				return err
			}
			catalog[providerID] = make(map[string][]string, len(provider.Benchmarks))
			for _, benchmark := range provider.Benchmarks {
				metrics := slices.Clone(benchmark.Metrics)
				if benchmark.PrimaryScore != nil {
					metrics = append(metrics, benchmark.PrimaryScore.Metric)
				}
				catalog[providerID][benchmark.ID] = metrics
			}
		}
		metrics, found := catalog[providerID][benchmarkID]
		if !found {
			return fmt.Errorf("proposal referenced invisible benchmark %s/%s", providerID, benchmarkID)
		}
		if primary != nil && !slices.Contains(metrics, primary.Metric) {
			return fmt.Errorf("proposal used unadvertised metric %q for %s/%s", primary.Metric, providerID, benchmarkID)
		}
		return nil
	}
	for _, benchmark := range result.Collection.Benchmarks {
		if err := check(benchmark.ProviderID, benchmark.ID, benchmark.PrimaryScore); err != nil {
			return err
		}
	}
	for _, reason := range result.Explanation.RejectedBenchmarks {
		if err := check(reason.ProviderID, reason.ID, nil); err != nil {
			return err
		}
	}
	return nil
}

func (sc *collectionGenerationScenario) readGenerationProvider(ctx context.Context, providerID string) (api.ProviderResource, error) {
	var provider api.ProviderResource
	path := "/api/v1/evaluations/providers/" + url.PathEscape(providerID)
	if err := sc.iSendARequestWithContext(ctx, http.MethodGet, path, "", "read generation catalog"); err != nil {
		return provider, err
	}
	if err := sc.theResponseStatusShouldBe(http.StatusOK); err != nil {
		return provider, err
	}
	if err := json.Unmarshal(sc.body, &provider); err != nil {
		return provider, fmt.Errorf("decode catalog provider %q: %w", providerID, err)
	}
	return provider, nil
}

func (sc *collectionGenerationScenario) checkSelectedProviders(first, second string) error {
	var providers []string
	for _, benchmark := range sc.completed.Collection.Benchmarks {
		providers = append(providers, benchmark.ProviderID)
	}
	if !slices.Contains(providers, first) || !slices.Contains(providers, second) {
		return fmt.Errorf("proposal must select from both %q and %q, got %v", first, second, providers)
	}
	return nil
}

func (sc *collectionGenerationScenario) checkGuardrailRejection(category string) error {
	var polled api.CollectionGenerationResource
	if err := decodeGenerationResponse(sc.body, &polled); err != nil {
		return err
	}
	failure := polled.Status.Error
	if failure == nil || failure.Code != "guardrails_rejected" || failure.Category != category {
		return fmt.Errorf("expected guardrails_rejected with category %q, got %+v", category, failure)
	}
	if strings.TrimSpace(failure.Message) == "" || strings.Contains(failure.Message, sc.admission.Request.EvaluationGoal) {
		return fmt.Errorf("guardrail error message was empty or echoed the submitted goal")
	}
	return nil
}

func (sc *collectionGenerationScenario) checkDurability(ctx context.Context) error {
	if err := sc.waitForCompletedWorkload(ctx); err != nil {
		return err
	}
	polled, err := sc.readGeneration(ctx)
	if err != nil {
		return err
	}
	if polled.Status.State != api.OverallStateCompleted || !reflect.DeepEqual(polled.Result, sc.completed) {
		return fmt.Errorf("completed proposal changed after the Kubernetes Job finished")
	}
	return nil
}

func (sc *collectionGenerationScenario) waitForCompletedWorkload(ctx context.Context) error {
	k8s, err := newFVTK8sClient()
	if err != nil {
		return err
	}
	resource := sc.admission.Resource
	selector := "job_id=" + resource.ID
	err = wait.PollUntilContextTimeout(ctx, sc.waitInterval, sc.waitDeadline, true, func(ctx context.Context) (bool, error) {
		jobs, err := k8s.listJobs(ctx, resource.Tenant.String(), selector)
		if err != nil {
			return false, err
		}
		if len(jobs) > 1 {
			return false, fmt.Errorf("generation %q created %d Kubernetes Jobs", resource.ID, len(jobs))
		}
		if len(jobs) == 0 {
			return false, nil
		}
		for _, condition := range jobs[0].Status.Conditions {
			if condition.Type == batchv1.JobComplete && condition.Status == corev1.ConditionTrue {
				return true, nil
			}
		}
		return false, nil
	})
	if err != nil {
		return fmt.Errorf("waiting for the Kubernetes Job for generation %q to complete: %w", resource.ID, err)
	}
	return nil
}

func (sc *collectionGenerationScenario) listTenantCollectionIDs(ctx context.Context, name string) (map[string]struct{}, error) {
	query := url.Values{"scope": {"tenant"}, "limit": {"100"}}
	if name != "" {
		query.Set("name", name)
	}
	ids := make(map[string]struct{})
	visited := make(map[string]bool)
	for next := generatedCollectionCreatePath + "?" + query.Encode(); next != ""; {
		href, err := url.Parse(next)
		if err != nil || href.IsAbs() || href.Host != "" || href.Path != generatedCollectionCreatePath || visited[next] {
			return nil, fmt.Errorf("invalid collection list pagination link %q", next)
		}
		visited[next] = true
		if err := sc.iSendARequestWithContext(ctx, http.MethodGet, next, "", "list tenant collections for dry-run check"); err != nil {
			return nil, err
		}
		if err := sc.theResponseStatusShouldBe(http.StatusOK); err != nil {
			return nil, err
		}
		var page api.CollectionResourceList
		if err := json.Unmarshal(sc.body, &page); err != nil {
			return nil, err
		}
		for _, collection := range page.Items {
			if name == "" || collection.Name == name {
				ids[collection.Resource.ID] = struct{}{}
			}
		}
		if page.Next == nil {
			break
		}
		next = page.Next.Href
	}
	return ids, nil
}

func (sc *collectionGenerationScenario) recordCollectionBaseline(ctx context.Context) error {
	ids, err := sc.listTenantCollectionIDs(ctx, "")
	if err != nil {
		return err
	}
	sc.collectionIDsBeforeAdmission = ids
	return nil
}

func (sc *collectionGenerationScenario) checkDryRun(ctx context.Context) error {
	return sc.checkGenerationDryRun(ctx, sc.completed.Collection.Name)
}

func (sc *collectionGenerationScenario) checkGenerationDryRun(ctx context.Context, name string) error {
	if sc.collectionIDsBeforeAdmission == nil {
		return fmt.Errorf("tenant collections were not recorded before generation admission")
	}
	// Check the proposed name so concurrent scenarios can create unrelated collections.
	matching, err := sc.listTenantCollectionIDs(ctx, name)
	if err != nil {
		return err
	}
	for id := range matching {
		if _, existed := sc.collectionIDsBeforeAdmission[id]; !existed {
			return fmt.Errorf("generation created collection %q with ID %q before explicit creation", name, id)
		}
	}
	id := sc.admission.Resource.ID
	jobsPath := "/api/v1/evaluations/jobs"
	if err := sc.iSendARequestWithContext(ctx, http.MethodGet, jobsPath+"/"+url.PathEscape(id), "", "verify ordinary job GET"); err != nil {
		return err
	}
	if err := sc.theResponseStatusShouldBe(http.StatusNotFound); err != nil {
		return err
	}
	next := jobsPath + "?limit=100"
	visited := map[string]bool{}
	for next != "" {
		href, err := url.Parse(next)
		if err != nil || href.IsAbs() || href.Host != "" || href.Path != jobsPath || visited[next] {
			return fmt.Errorf("invalid ordinary job list pagination link %q", next)
		}
		visited[next] = true
		if err := sc.iSendARequestWithContext(ctx, http.MethodGet, next, "", "verify ordinary job list"); err != nil {
			return err
		}
		if err := sc.theResponseStatusShouldBe(http.StatusOK); err != nil {
			return err
		}
		var page api.EvaluationJobResourceList
		if err := json.Unmarshal(sc.body, &page); err != nil {
			return err
		}
		for _, job := range page.Items {
			if job.Resource.ID == id {
				return fmt.Errorf("ordinary job list exposed generation %q", id)
			}
		}
		if page.Next == nil {
			return nil
		}
		next = page.Next.Href
	}
	return nil
}

func (sc *collectionGenerationScenario) submitCollection(ctx context.Context, omittedField string) error {
	payload := sc.collectionJSON
	if omittedField != "" {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(payload, &fields); err != nil {
			return fmt.Errorf("decode generated collection: %w", err)
		}
		if _, ok := fields[omittedField]; !ok {
			return fmt.Errorf("generated collection did not contain %q to omit", omittedField)
		}
		delete(fields, omittedField)
		var err error
		payload, err = json.Marshal(fields)
		if err != nil {
			return err
		}
	}
	return sc.sendScenarioRequest(ctx, http.MethodPost, joinBaseURL(sc.apiFeature.baseURL, generatedCollectionCreatePath), bytes.NewReader(payload), false)
}

func (sc *collectionGenerationScenario) checkCreatedCollection(ctx context.Context, withoutDescription string) error {
	collection := sc.completed.Collection
	if withoutDescription != "" {
		collection.Description = ""
	}
	if err := sc.iSendARequestWithContext(ctx, http.MethodGet, generatedCollectionCreatePath+"/{id}", "", "read separately created collection"); err != nil {
		return err
	}
	if err := sc.theResponseStatusShouldBe(http.StatusOK); err != nil {
		return err
	}
	var created api.CollectionResource
	if err := json.Unmarshal(sc.body, &created); err != nil {
		return err
	}
	sameBenchmark := func(created, proposed api.CollectionBenchmarkConfig) bool {
		// Collection creation enriches URL from the provider catalog.
		created.URL, proposed.URL = "", ""
		return reflect.DeepEqual(created, proposed)
	}
	if created.Resource.ID == sc.admission.Resource.ID || created.Name != collection.Name ||
		created.Description != collection.Description || !slices.EqualFunc(created.Benchmarks, collection.Benchmarks, sameBenchmark) ||
		(created.Status != nil && created.Status.RunCount != 0) {
		return fmt.Errorf("created collection does not match the submitted proposal or has recorded evaluation runs")
	}
	return nil
}

func (sc *collectionGenerationScenario) requestAs(ctx context.Context, method, identity string) error {
	path := sc.location
	if path == "" {
		path = collectionGenerationPath + "/00000000-0000-0000-0000-000000000000"
	}
	headers := sc.reqHeaders
	sc.reqHeaders = map[string]string{"X-Tenant": headers["X-Tenant"]}
	defer func() { sc.reqHeaders = headers }()
	var tokenKey string
	switch identity {
	case "same-tenant reader":
		tokenKey = "PROV_TOKEN_PROJECT_VIEWER"
	case "forbidden caller":
		tokenKey = "PROV_TOKEN_NO_RBAC"
	case "unauthenticated caller":
		sc.reqHeaders["Authorization"] = ""
	default:
		return fmt.Errorf("unknown generation test identity %q", identity)
	}
	if tokenKey != "" {
		token := os.Getenv(tokenKey)
		if token == "" {
			return fmt.Errorf("%s is required for the %s generation test", tokenKey, identity)
		}
		sc.reqHeaders["Authorization"] = "Bearer " + token
	}
	if identity == "same-tenant reader" && method == http.MethodGet {
		polled, err := sc.readGeneration(ctx)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(polled.Result, sc.completed) {
			return fmt.Errorf("same-tenant reader received a different proposal")
		}
		return nil
	}
	return sc.iSendARequestWithContext(ctx, method, path, "", "verify collection generation authorization")
}
