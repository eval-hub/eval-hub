package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/pkg/api"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const generationAPIPath = "/api/v1/evaluations/collections/generation"
const generationCollectionsPath = "/api/v1/evaluations/collections"

type generationProfile struct {
	mode  string
	model api.ModelRef
	port  string
}

func TestCollectionGenerationKind(t *testing.T) {
	if os.Getenv("EVALHUB_GENERATION_E2E") != "true" {
		t.Skip("run make test-e2e-generation against a deployed generation profile")
	}
	cluster := os.Getenv("KIND_CLUSTER_NAME")
	if cluster == "" {
		cluster = "evalhub-dev"
	}
	kubeconfig := os.Getenv("EVALHUB_KUBECONFIG_FILE")
	if kubeconfig == "" && os.Getenv("KUBECONFIG") == "" {
		configDir := os.Getenv("XDG_CONFIG_HOME")
		if configDir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				t.Fatal(err)
			}
			configDir = filepath.Join(home, ".config")
		}
		kubeconfig = filepath.Join(configDir, "evalhub", "kubeconfigs", cluster+".yaml")
	}
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = kubeconfig
	loader := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{})
	raw, err := loader.RawConfig()
	if err != nil {
		t.Fatalf("load development kubeconfig: %v", err)
	}
	if raw.CurrentContext != "kind-"+cluster {
		t.Fatalf("the generation test needs context kind-%s, found %q", cluster, raw.CurrentContext)
	}
	cfg, err := loader.ClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	kube, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	cm, err := kube.CoreV1().ConfigMaps("system").Get(ctx, devDeployManifestName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read the Kind deployment manifest (run make dev-deploy first): %v", err)
	}
	profile, err := readGenerationProfile(cm, cluster)
	if err != nil {
		t.Fatal(err)
	}
	instance := evalHubInstance{namespace: "system", serviceAccount: "evalhub-local-service", serverName: "evalhub-local.system.svc"}
	client, err := newEvalHubHTTPClient(ctx, kube, instance)
	if err != nil {
		t.Fatal(err)
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	token, err := mintServiceAccountToken(ctx, kube, instance.namespace, instance.serviceAccount)
	if err != nil {
		t.Fatalf("mint the development API token: %v", err)
	}
	connection := &apiConnection{baseURL: "https://127.0.0.1:" + profile.port, token: token, tenant: instance.namespace, httpClient: client}
	t.Cleanup(client.CloseIdleConnections)
	t.Logf("testing the deployed generation flow with guardrails %s and model %s", profile.mode, profile.model.Name)
	suffix, err := randomResourceSuffix()
	if err != nil {
		t.Fatal(err)
	}
	request := api.CollectionGenerationRequest{
		EvaluationGoal:   "Evaluate how well a general-purpose text model follows written instructions. Inspect the FollowBench provider details to select the most relevant benchmark.",
		CollectionName:   "evalhub-e2e-generation-" + suffix,
		ProviderFilter:   "followbench",
		MaxBenchmarks:    1,
		GenerationEffort: "high",
		Model:            profile.model,
	}
	t.Run("real_model", func(t *testing.T) {
		var providersBefore api.ProviderResourceList
		providerPath := "/api/v1/evaluations/providers?scope=tenant&limit=1"
		if _, err := generationRequest(t.Context(), connection, http.MethodGet, providerPath, nil, http.StatusOK, &providersBefore); err != nil {
			t.Fatal(err)
		}
		result := runKindGeneration(t, connection, request)
		if result.Status.State != api.OverallStateCompleted || result.Result == nil {
			code := ""
			if result.Status.Error != nil {
				code = result.Status.Error.Code
			}
			t.Fatalf("generation job %s ended in %s (%s)", result.Resource.ID, result.Status.State, code)
		}
		proposal := result.Result
		if proposal.Collection.Name != request.CollectionName || len(proposal.Collection.Benchmarks) != 1 ||
			proposal.Collection.Benchmarks[0].ProviderID != request.ProviderFilter ||
			len(proposal.Explanation.SelectedBenchmarks) != 1 {
			t.Fatalf("job %s returned an unexpected proposal shape", result.Resource.ID)
		}
		// The runner records its own initial search under the same name as
		// the model's search tool. Require a second search or another tool.
		searches, usedTool := 0, false
		for _, action := range proposal.Actions {
			if action.Outcome != "success" {
				continue
			}
			switch action.Name {
			case "search_benchmarks":
				searches++
			case "get_provider_details", "list_collections":
				usedTool = true
			}
		}
		if searches <= 1 && !usedTool {
			t.Fatalf("job %s completed without evidence that the model used a catalog tool", result.Resource.ID)
		}
		var collections api.CollectionResourceList
		path := generationCollectionsPath + "?scope=tenant&name=" + url.QueryEscape(request.CollectionName)
		if _, err := generationRequest(t.Context(), connection, http.MethodGet, path, nil, http.StatusOK, &collections); err != nil {
			t.Fatal(err)
		}
		if len(collections.Items) != 0 {
			t.Fatal("generation saved a collection before an explicit create request")
		}
		var providersAfter api.ProviderResourceList
		if _, err := generationRequest(t.Context(), connection, http.MethodGet, providerPath, nil, http.StatusOK, &providersAfter); err != nil {
			t.Fatal(err)
		}
		if providersAfter.TotalCount != providersBefore.TotalCount {
			t.Fatal("the tenant provider count changed during generation")
		}
		verifyGenerationAccess(t, kube, connection, result.Resource.ID)
		outcome := "bypassed"
		if profile.mode == "on" {
			outcome = "passed"
		}
		verifyGenerationAudit(t, kube, connection.tenant, result.Resource.ID, request.EvaluationGoal, map[string]string{"input": outcome, "output": outcome})
	})
	runGenerationPolicyCases(t, kube, connection, profile)
}

func verifyGenerationAccess(t *testing.T, kube kubernetes.Interface, connection *apiConnection, jobID string) {
	t.Helper()
	// Single-tenant Kind intentionally grants the tenant admin role to the
	// service accounts in system. A service account in default has no grant
	// for this tenant's generation URLs.
	token, err := mintServiceAccountToken(t.Context(), kube, "default", "default")
	if err != nil {
		t.Fatalf("mint the outside-tenant token: %v", err)
	}
	unprivileged := *connection
	unprivileged.token = token
	path := generationAPIPath + "/" + url.PathEscape(jobID)
	if _, err := generationRequest(t.Context(), &unprivileged, http.MethodGet, path, nil, http.StatusForbidden, nil); err != nil {
		t.Fatalf("unauthorized identity must not be able to poll the job: %v", err)
	}
	if _, err := generationRequest(t.Context(), &unprivileged, http.MethodDelete, path, nil, http.StatusForbidden, nil); err != nil {
		t.Fatalf("unauthorized identity must not be able to delete the job: %v", err)
	}
}

func readGenerationProfile(cm *corev1.ConfigMap, cluster string) (generationProfile, error) {
	data := cm.Data
	if cm.Labels[devDeployManagedByLabel] != devDeployManagedByValue ||
		cm.Annotations[devDeployOwnershipAnnotation] != cluster ||
		data["schema_version"] != devDeployManifestVersion || data["cluster_name"] != cluster {
		return generationProfile{}, fmt.Errorf("ConfigMap/%s is not owned by the selected Kind deployment", cm.Name)
	}
	profile := generationProfile{
		mode:  data["generation.guardrails"],
		port:  data["generation.api_port"],
		model: api.ModelRef{URL: data["generation.model_url"], Name: data["generation.model_name"]},
	}
	if profile.mode != "off" && profile.mode != "on" {
		return generationProfile{}, fmt.Errorf("run make dev-deploy GENERATION_GUARDRAILS=off or on first")
	}
	if port, err := strconv.Atoi(profile.port); err != nil || port < 1 || port > 65535 || profile.model.Name == "" || profile.model.URL == "" {
		return generationProfile{}, fmt.Errorf("generation profile has incomplete model or API port settings; redeploy it")
	}
	if secret := data["generation.model_secret_ref"]; secret != "" {
		profile.model.Auth = &api.ModelAuth{SecretRef: secret}
	}
	return profile, nil
}

func runKindGeneration(t *testing.T, connection *apiConnection, request api.CollectionGenerationRequest) api.CollectionGenerationResource {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Minute)
	defer cancel()
	var resource api.CollectionGenerationResource
	headers, err := generationRequest(ctx, connection, http.MethodPost, generationAPIPath, request, http.StatusAccepted, &resource)
	if err != nil {
		t.Fatal(err)
	}
	id := resource.Resource.ID
	if id == "" {
		t.Fatal("generation POST omitted the job ID")
	}
	path := generationAPIPath + "/" + url.PathEscape(id)
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		if _, err := generationRequest(cleanup, connection, http.MethodDelete, path, nil, http.StatusNoContent, nil); err != nil {
			t.Error(err)
			return
		}
		if _, err := generationRequest(cleanup, connection, http.MethodGet, path, nil, http.StatusNotFound, nil); err != nil {
			t.Error(err)
		}
	})
	if headers.Get("Location") != path {
		t.Fatal("generation POST returned an unexpected Location")
	}
	t.Logf("admitted generation job %s", id)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	previous := api.OverallState("")
	for {
		resource = api.CollectionGenerationResource{}
		if _, err := generationRequest(ctx, connection, http.MethodGet, path, nil, http.StatusOK, &resource); err != nil {
			t.Fatal(err)
		}
		if resource.Status.State != previous {
			t.Logf("job %s is %s", id, resource.Status.State)
			previous = resource.Status.State
		}
		if resource.Status.State.IsTerminalState() {
			return resource
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for generation job %s: %v", id, ctx.Err())
		case <-ticker.C:
		}
	}
}

func generationRequest(ctx context.Context, connection *apiConnection, method, path string, payload any, expected int, result any) (http.Header, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, connection.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+connection.token)
	req.Header.Set("X-Tenant", connection.tenant)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := connection.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != expected {
		return nil, fmt.Errorf("%s %s returned HTTP %d, expected %d", method, req.URL.Path, resp.StatusCode, expected)
	}
	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			return nil, fmt.Errorf("decode %s %s: %w", method, req.URL.Path, err)
		}
	}
	return resp.Header, nil
}

func verifyGenerationAudit(t *testing.T, kube kubernetes.Interface, tenant, id, goal string, expected map[string]string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	pods, err := kube.CoreV1().Pods(tenant).List(ctx, metav1.ListOptions{
		LabelSelector: "job_id=" + id + ",provider_id=evalhub-collection-generation",
	})
	if err != nil || len(pods.Items) != 1 {
		t.Fatalf("find the generation worker for %s: found %d pods, error %v", id, len(pods.Items), err)
	}
	// The worker can publish the terminal status before its log is readable
	// through the kubelet. Fast input rejections can hit that interval.
	var logErr error
	err = wait.PollUntilContextCancel(ctx, 250*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		var log []byte
		log, logErr = kube.CoreV1().Pods(tenant).GetLogs(
			pods.Items[0].Name, &corev1.PodLogOptions{Container: "adapter"},
		).DoRaw(ctx)
		if logErr != nil {
			return false, nil
		}
		seen := make(map[string]bool, len(expected))
		for _, line := range bytes.Split(log, []byte{'\n'}) {
			if !bytes.Contains(line, []byte("collection generation safety decision")) {
				continue
			}
			if strings.Contains(string(line), goal) {
				return false, fmt.Errorf("generation audit exposed the evaluation goal")
			}
			decision := parseGenerationAuditDecision(line)
			if decision.JobID == id && decision.Tenant == tenant {
				outcome, ok := expected[decision.Direction]
				if !ok || outcome != decision.Outcome {
					return false, fmt.Errorf("job %s audited an unexpected %s guardrail decision", id, decision.Direction)
				}
				seen[decision.Direction] = true
			}
		}
		return len(seen) == len(expected), nil
	})
	if err != nil {
		t.Fatalf("read generation worker audit for %s: %v (last log error: %v)", id, err, logErr)
	}
}

type generationAuditDecision struct {
	JobID     string `json:"job_id"`
	Tenant    string `json:"tenant"`
	Direction string `json:"direction"`
	Outcome   string `json:"outcome"`
}

func parseGenerationAuditDecision(line []byte) generationAuditDecision {
	var decision generationAuditDecision
	if json.Unmarshal(line, &decision) == nil {
		return decision
	}
	// The worker currently uses slog.Default in the container. It writes
	// key=value fields, while injected loggers can produce a JSON record.
	fields := make(map[string]string)
	for _, field := range strings.Fields(string(line)) {
		if key, value, ok := strings.Cut(field, "="); ok {
			fields[key] = strings.Trim(value, "\"")
		}
	}
	return generationAuditDecision{
		JobID: fields["job_id"], Tenant: fields["tenant"],
		Direction: fields["direction"], Outcome: fields["outcome"],
	}
}

func TestGenerationAuditDecisionFormats(t *testing.T) {
	expected := generationAuditDecision{"job-1", "system", "input", "bypassed"}
	for _, line := range []string{
		`INFO collection generation safety decision tenant=system job_id=job-1 direction=input policy_version="" outcome=bypassed category="" latency_ms=0`,
		`{"msg":"collection generation safety decision","job_id":"job-1","tenant":"system","direction":"input","outcome":"bypassed"}`,
	} {
		if decision := parseGenerationAuditDecision([]byte(line)); decision != expected {
			t.Errorf("unexpected audit fields: %+v", decision)
		}
	}
}
