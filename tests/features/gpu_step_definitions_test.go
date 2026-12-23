package features

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cucumber/godog"
	"github.com/eval-hub/eval-hub/internal/eval_hub/server"
	"github.com/google/uuid"
)

// GPU-specific step definitions for testing GPU resource management

// GPU test resource state
type gpuTestResources struct {
	resourceFlavorsCreated []string
	clusterQueuesCreated   []string
	localQueuesCreated     map[string][]string          // namespace -> queue names
	nodeLabelsAdded        map[string]map[string]string // node -> label key -> original value
}

const (
	gpuFVTProviderTag               = "gpu_fvt"
	envGPUTestProviderID            = "GPU_TEST_PROVIDER_ID"
	envGPUTestProviderA100ID        = "GPU_TEST_PROVIDER_A100_ID"
	envGPUTestProviderUnavailableID = "GPU_TEST_PROVIDER_UNAVAILABLE_ID"
	envGPUTestProviderConflictingID = "GPU_TEST_PROVIDER_CONFLICTING_ID"
)

var (
	gpuResources = &gpuTestResources{
		localQueuesCreated: make(map[string][]string),
		nodeLabelsAdded:    make(map[string]map[string]string),
	}
	gpuResourcesSetup  = false
	gpuScenarioSetup   godog.BeforeScenarioHook
	gpuTestProviderIDs = make(map[string]string)

	gpuFTSuiteRequestID     string
	gpuFTSuiteRequestIDOnce sync.Once
)

type providerCreateResponse struct {
	Resource struct {
		ID string `json:"id"`
	} `json:"resource"`
	Runtime *struct {
		K8s *struct {
			GPU json.RawMessage `json:"gpu"`
		} `json:"k8s"`
	} `json:"runtime"`
}

// setupBasicGPUResources creates ResourceFlavors and ClusterQueues without GPU-specific nodeLabels
func setupBasicGPUResources() error {
	// Create default flavor without nodeSelector
	if err := applyYAML(`
apiVersion: kueue.x-k8s.io/v1beta1
kind: ResourceFlavor
metadata:
  name: test-default-flavor
spec: {}
`); err != nil {
		return fmt.Errorf("failed to create test-default-flavor ResourceFlavor: %w", err)
	}
	gpuResources.resourceFlavorsCreated = append(gpuResources.resourceFlavorsCreated, "test-default-flavor")

	// Create basic ClusterQueue without GPU-specific nodeLabels
	if err := applyYAML(`
apiVersion: kueue.x-k8s.io/v1beta1
kind: ClusterQueue
metadata:
  name: gpu-cluster-queue
spec:
  namespaceSelector: {}
  resourceGroups:
  - coveredResources: ["cpu", "memory", "nvidia.com/gpu"]
    flavors:
    - name: test-default-flavor
      resources:
      - name: "cpu"
        nominalQuota: 100
      - name: "memory"
        nominalQuota: 200Gi
      - name: "nvidia.com/gpu"
        nominalQuota: 4
`); err != nil {
		return fmt.Errorf("failed to create gpu-cluster-queue ClusterQueue: %w", err)
	}
	gpuResources.clusterQueuesCreated = append(gpuResources.clusterQueuesCreated, "gpu-cluster-queue")

	// Create CPU-only ClusterQueue
	if err := applyYAML(`
apiVersion: kueue.x-k8s.io/v1beta1
kind: ClusterQueue
metadata:
  name: cpu-only-cluster-queue
spec:
  namespaceSelector: {}
  resourceGroups:
  - coveredResources: ["cpu", "memory"]
    flavors:
    - name: test-default-flavor
      resources:
      - name: "cpu"
        nominalQuota: 100
      - name: "memory"
        nominalQuota: 200Gi
`); err != nil {
		return fmt.Errorf("failed to create cpu-only-cluster-queue ClusterQueue: %w", err)
	}
	gpuResources.clusterQueuesCreated = append(gpuResources.clusterQueuesCreated, "cpu-only-cluster-queue")

	return nil
}

// setupGPUResourcesWithNodeSelector creates ResourceFlavors and ClusterQueues with GPU-specific nodeLabels
func setupGPUResourcesWithNodeSelector(gpuProduct string) error {
	// Create ResourceFlavor for detected GPU
	resourceFlavorYAML := fmt.Sprintf(`
apiVersion: kueue.x-k8s.io/v1beta1
kind: ResourceFlavor
metadata:
  name: gpu-detected
spec:
  nodeLabels:
    nvidia.com/gpu.product: %s
`, gpuProduct)
	if err := applyYAML(resourceFlavorYAML); err != nil {
		return fmt.Errorf("failed to create gpu-detected ResourceFlavor: %w", err)
	}
	gpuResources.resourceFlavorsCreated = append(gpuResources.resourceFlavorsCreated, "gpu-detected")

	// Create default flavor without GPU
	if err := applyYAML(`
apiVersion: kueue.x-k8s.io/v1beta1
kind: ResourceFlavor
metadata:
  name: test-default-flavor
spec: {}
`); err != nil {
		return fmt.Errorf("failed to create test-default-flavor ResourceFlavor: %w", err)
	}
	gpuResources.resourceFlavorsCreated = append(gpuResources.resourceFlavorsCreated, "test-default-flavor")

	// Create ClusterQueue with detected GPU
	if err := applyYAML(`
apiVersion: kueue.x-k8s.io/v1beta1
kind: ClusterQueue
metadata:
  name: gpu-cluster-queue
spec:
  namespaceSelector: {}
  resourceGroups:
  - coveredResources: ["cpu", "memory", "nvidia.com/gpu"]
    flavors:
    - name: gpu-detected
      resources:
      - name: "cpu"
        nominalQuota: 100
      - name: "memory"
        nominalQuota: 200Gi
      - name: "nvidia.com/gpu"
        nominalQuota: 4
`); err != nil {
		return fmt.Errorf("failed to create gpu-cluster-queue ClusterQueue: %w", err)
	}
	gpuResources.clusterQueuesCreated = append(gpuResources.clusterQueuesCreated, "gpu-cluster-queue")

	// Create ClusterQueue without GPU (CPU-only)
	if err := applyYAML(`
apiVersion: kueue.x-k8s.io/v1beta1
kind: ClusterQueue
metadata:
  name: cpu-only-cluster-queue
spec:
  namespaceSelector: {}
  resourceGroups:
  - coveredResources: ["cpu", "memory"]
    flavors:
    - name: test-default-flavor
      resources:
      - name: "cpu"
        nominalQuota: 100
      - name: "memory"
        nominalQuota: 200Gi
`); err != nil {
		return fmt.Errorf("failed to create cpu-only-cluster-queue ClusterQueue: %w", err)
	}
	gpuResources.clusterQueuesCreated = append(gpuResources.clusterQueuesCreated, "cpu-only-cluster-queue")

	return nil
}

// setupGPUTestResources creates Kueue resources for GPU testing
func setupGPUTestResources(namespace string) error {
	logDebug("Setting up GPU test resources in namespace: %s\n", namespace)

	// Check if Kueue is installed
	cmd := exec.Command("oc", "get", "crd", "clusterqueues.kueue.x-k8s.io")
	output, err := cmd.CombinedOutput()
	if err != nil {
		out := strings.ToLower(string(output))
		if strings.Contains(out, "notfound") || strings.Contains(out, "not found") {
			logDebug("Kueue not installed, skipping GPU resource setup\n")
			return nil
		}
		return fmt.Errorf("failed to check Kueue CRD availability: %v, output: %s", err, string(output))
	}

	// Get GPU product from environment variable (skip nodeSelector tests if not set)
	gpuProduct := os.Getenv("GPU_PRODUCT")

	// Create ResourceFlavors and ClusterQueues based on GPU_PRODUCT setting
	if gpuProduct == "" {
		logDebug("GPU_PRODUCT environment variable not set, skipping GPU nodeSelector tests\n")
		// Create basic resources without GPU-specific nodeLabels
		if err := setupBasicGPUResources(); err != nil {
			return err
		}
	} else {
		logDebug("Using GPU product from environment: %s\n", gpuProduct)
		// Create resources with GPU-specific nodeLabels
		if err := setupGPUResourcesWithNodeSelector(gpuProduct); err != nil {
			return err
		}
	}
	// Create namespace if needed
	cmd = exec.Command("oc", "create", "namespace", namespace, "--dry-run=client", "-o", "yaml")
	out, _ := cmd.Output()
	cmd = exec.Command("oc", "apply", "-f", "-")
	cmd.Stdin = strings.NewReader(string(out))
	_ = cmd.Run()

	// Create LocalQueue pointing to GPU ClusterQueue
	if err := applyYAML(fmt.Sprintf(`
apiVersion: kueue.x-k8s.io/v1beta1
kind: LocalQueue
metadata:
  name: test-local-queue
  namespace: %s
spec:
  clusterQueue: gpu-cluster-queue
`, namespace)); err != nil {
		return fmt.Errorf("failed to create test-local-queue LocalQueue: %w", err)
	}
	gpuResources.localQueuesCreated[namespace] = append(gpuResources.localQueuesCreated[namespace], "test-local-queue")

	// Create LocalQueue pointing to CPU-only ClusterQueue
	if err := applyYAML(fmt.Sprintf(`
apiVersion: kueue.x-k8s.io/v1beta1
kind: LocalQueue
metadata:
  name: cpu-local-queue
  namespace: %s
spec:
  clusterQueue: cpu-only-cluster-queue
`, namespace)); err != nil {
		return fmt.Errorf("failed to create cpu-local-queue LocalQueue: %w", err)
	}
	gpuResources.localQueuesCreated[namespace] = append(gpuResources.localQueuesCreated[namespace], "cpu-local-queue")

	// Label one worker node with detected GPU for testing (only if GPU_PRODUCT is set)
	if gpuProduct != "" {
		cmd = exec.Command("oc", "get", "nodes", "-l", "node-role.kubernetes.io/worker", "-o", "jsonpath={.items[0].metadata.name}")
		output, err := cmd.Output()
		if err == nil && len(output) > 0 {
			nodeName := strings.TrimSpace(string(output))
			labelKey := "nvidia.com/gpu.product"
			labelValue := gpuProduct

			// Save original label value if exists - use bracket notation for dotted keys
			cmd = exec.Command("oc", "get", "node", nodeName, "-o", fmt.Sprintf("jsonpath={.metadata.labels['%s']}", labelKey))
			origValue, _ := cmd.Output()

			if gpuResources.nodeLabelsAdded[nodeName] == nil {
				gpuResources.nodeLabelsAdded[nodeName] = make(map[string]string)
			}
			gpuResources.nodeLabelsAdded[nodeName][labelKey] = strings.TrimSpace(string(origValue))

			// Add the label
			cmd = exec.Command("oc", "label", "node", nodeName, fmt.Sprintf("%s=%s", labelKey, labelValue), "--overwrite")
			if err := cmd.Run(); err != nil {
				logDebug("WARNING: Failed to label node %s: %v\n", nodeName, err)
			} else {
				logDebug("Labeled node %s with %s=%s\n", nodeName, labelKey, labelValue)
			}
		}
	}

	logDebug("GPU test resources setup complete\n")
	return nil
}

// cleanupGPUTestResources removes Kueue resources created for testing
func cleanupGPUTestResources() error {
	logDebug("Cleaning up GPU test resources\n")

	// Delete LocalQueues
	for namespace, queues := range gpuResources.localQueuesCreated {
		for _, queue := range queues {
			cmd := exec.Command("oc", "delete", "localqueue", queue, "-n", namespace, "--ignore-not-found=true")
			_ = cmd.Run()
			logDebug("Deleted LocalQueue %s in namespace %s\n", queue, namespace)
		}

	}

	// Delete ClusterQueues
	for _, cq := range gpuResources.clusterQueuesCreated {
		cmd := exec.Command("oc", "delete", "clusterqueue", cq, "--ignore-not-found=true", "--timeout=30s")
		_ = cmd.Run()
		logDebug("Deleted ClusterQueue %s\n", cq)
	}

	// Wait for Kueue to process ClusterQueue deletions and remove finalizers from ResourceFlavors
	// This prevents ResourceFlavor deletion from hanging
	time.Sleep(5 * time.Second)

	// Delete ResourceFlavors with timeout to prevent hanging
	for _, rf := range gpuResources.resourceFlavorsCreated {
		cmd := exec.Command("oc", "delete", "resourceflavor", rf, "--ignore-not-found=true", "--timeout=10s")
		_ = cmd.Run()
		logDebug("Deleted ResourceFlavor %s\n", rf)
	}

	// Restore original node labels
	for nodeName, labels := range gpuResources.nodeLabelsAdded {
		for labelKey, originalValue := range labels {
			if originalValue == "" {
				// Remove label if it didn't exist before
				cmd := exec.Command("oc", "label", "node", nodeName, labelKey+"-", "--ignore-not-found=true")
				_ = cmd.Run()
				logDebug("Removed label %s from node %s\n", labelKey, nodeName)
			} else {
				// Restore original value
				cmd := exec.Command("oc", "label", "node", nodeName, fmt.Sprintf("%s=%s", labelKey, originalValue), "--overwrite")
				_ = cmd.Run()
				logDebug("Restored label %s=%s on node %s\n", labelKey, originalValue, nodeName)
			}
		}
	}

	// Reset state
	gpuResources.resourceFlavorsCreated = nil
	gpuResources.clusterQueuesCreated = nil
	gpuResources.localQueuesCreated = make(map[string][]string)
	gpuResources.nodeLabelsAdded = make(map[string]map[string]string)

	logDebug("GPU test resources cleanup complete\n")
	return nil
}

// applyYAML applies YAML configuration using oc apply
func applyYAML(yaml string) error {
	cmd := exec.Command("oc", "apply", "-f", "-")
	cmd.Stdin = strings.NewReader(yaml)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to apply YAML: %v, output: %s", err, string(output))
	}
	return nil
}

// setupGPUTestEnvironment is called before GPU test scenarios
func setupGPUTestEnvironment(namespace string) error {
	// Create GPU test provider ConfigMaps first
	if err := createGPUTestProviders(namespace); err != nil {
		logDebug("WARNING: Failed to create GPU test providers: %v\n", err)
	}

	// Setup Kueue resources
	return setupGPUTestResources(namespace)
}

func gpuFTBaseURL() string {
	if apiFeat != nil && apiFeat.baseURL != nil {
		return strings.TrimRight(apiFeat.baseURL.String(), "/")
	}
	if u := os.Getenv("SERVER_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	if u := os.Getenv("SERVICE_BASE_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return "http://localhost:8080"
}

func gpuFTAuthToken(tenant string) (string, error) {
	if token := os.Getenv("AUTH_TOKEN"); token != "" {
		return token, nil
	}
	saName := os.Getenv("SERVICE_ACCOUNT_NAME")
	if saName == "" {
		saName = "evalhub-service"
	}
	cmd := exec.Command("oc", "create", "token", saName, "-n", tenant, "--duration=10m")
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("failed to get auth token: %w", err)
	}
	return strings.TrimSpace(string(output)), nil
}

func gpuFTHTTPClient() *http.Client {
	if apiFeat != nil && apiFeat.client != nil {
		return apiFeat.client
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func gpuFTSuiteRequestIDValue() string {
	gpuFTSuiteRequestIDOnce.Do(func() {
		gpuFTSuiteRequestID = uuid.NewString()
	})
	return gpuFTSuiteRequestID
}

func gpuFTRequestTransactionID(requestID string) string {
	if id := strings.TrimSpace(requestID); id != "" {
		return id
	}
	return gpuFTSuiteRequestIDValue()
}

func gpuFTNewRequest(method, url string, body io.Reader, headers map[string]string, requestID string) (*http.Request, error) {
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set(server.TransactionIDHeader, gpuFTRequestTransactionID(requestID))
	if token, err := gpuFTAuthToken(headers["X-Tenant"]); err == nil && token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	} else if err != nil && os.Getenv("AUTH_TOKEN") == "" {
		logDebug("WARNING: No auth token for GPU FVT API request: %v\n", err)
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

// gpuFTSuiteAPIHeaders builds identity headers for suite-level API setup (BeforeSuite),
// using the same env/default pattern as X_TENANT in suite hooks.
func gpuFTSuiteAPIHeaders(tenant string) map[string]string {
	user := os.Getenv("X_USER")
	if user == "" {
		user = "test-user"
	}
	return map[string]string{
		"X-Tenant": tenant,
		"X-User":   user,
	}
}

func loadGPUTestProviderBody(filename string) ([]byte, error) {
	path := filepath.Join("tests", "features", "test_data", filename)
	return os.ReadFile(path)
}

// gpuTestSuiteSubstValue resolves GPU FVT provider IDs from suite-local state (not process env).
// Returns ok=true when name is a known GPU test substitution key, even if the ID is not set yet.
func gpuTestSuiteSubstValue(name string) (value string, ok bool) {
	switch name {
	case envGPUTestProviderID, envGPUTestProviderA100ID, envGPUTestProviderUnavailableID, envGPUTestProviderConflictingID:
		v, found := gpuTestProviderIDs[name]
		return v, found
	default:
		return "", false
	}
}

/*
func providerHasGPUTag(tags []string) bool {
	return slices.Contains(tags, gpuFVTProviderTag)
}
*/

func deleteGPUTestProvidersAPI(headers map[string]string) error {
	if apiFeat == nil {
		return fmt.Errorf("API feature not initialized")
	}
	if len(gpuTestProviderIDs) == 0 {
		return nil
	}

	baseURL := gpuFTBaseURL()
	for _, id := range gpuTestProviderIDs {
		deleteURL := baseURL + "/api/v1/evaluations/providers/" + id
		delReq, err := gpuFTNewRequest(http.MethodDelete, deleteURL, nil, headers, "")
		if err != nil {
			return err
		}
		delResp, err := gpuFTHTTPClient().Do(delReq)
		if err != nil {
			logDebug("WARNING: Failed to delete GPU test provider %s: %v\n", id, err)
			continue
		}
		_ = delResp.Body.Close()
		if delResp.StatusCode != http.StatusNoContent && delResp.StatusCode != http.StatusNotFound {
			logDebug("WARNING: Delete provider %s returned %d\n", id, delResp.StatusCode)
		} else {
			logDebug("Deleted GPU test provider %s\n", id)
		}
	}

	gpuTestProviderIDs = make(map[string]string)
	return nil
}

func createGPUTestProviderViaAPI(headers map[string]string, bodyFile string) (string, error) {
	body, err := loadGPUTestProviderBody(bodyFile)
	if err != nil {
		return "", err
	}

	baseURL := gpuFTBaseURL()
	createURL := baseURL + "/api/v1/evaluations/providers"
	req, err := gpuFTNewRequest(http.MethodPost, createURL, strings.NewReader(string(body)), headers, "")
	if err != nil {
		return "", err
	}
	resp, err := gpuFTHTTPClient().Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("create provider from %s returned %d: %s", bodyFile, resp.StatusCode, string(respBody))
	}

	var created providerCreateResponse
	if err := json.Unmarshal(respBody, &created); err != nil {
		return "", err
	}
	if created.Resource.ID == "" {
		return "", fmt.Errorf("create provider from %s: response missing resource.id", bodyFile)
	}
	return created.Resource.ID, nil
}

// createGPUTestProviders registers GPU test providers via the EvalHub providers API.
func createGPUTestProviders(namespace string) error {
	if apiFeat == nil {
		return fmt.Errorf("API feature not initialized")
	}

	logDebug("Creating GPU test providers via API in tenant: %s\n", namespace)

	headers := gpuFTSuiteAPIHeaders(namespace)
	if err := deleteGPUTestProvidersAPI(headers); err != nil {
		logDebug("WARNING: Could not clean up prior GPU test providers: %v\n", err)
	}

	providerSpecs := []struct {
		envKey string
		file   string
	}{
		{envGPUTestProviderID, "gpu_provider_test.json"},
		{envGPUTestProviderA100ID, "gpu_provider_a100.json"},
		{envGPUTestProviderUnavailableID, "gpu_provider_unavailable.json"},
		{envGPUTestProviderConflictingID, "gpu_provider_conflicting.json"},
	}

	gpuTestProviderIDs = make(map[string]string, len(providerSpecs))
	for _, spec := range providerSpecs {
		id, err := createGPUTestProviderViaAPI(headers, spec.file)
		if err != nil {
			return fmt.Errorf("failed to create GPU test provider from %s: %w", spec.file, err)
		}
		gpuTestProviderIDs[spec.envKey] = id
		logDebug("Created GPU test provider from %s with id %s (%s)\n", spec.file, id, spec.envKey)
	}

	logDebug("GPU test providers created via API\n")
	return nil
}

// GPU-specific step definitions for testing GPU resource management

func (tc *scenarioConfig) iWaitForKubernetesJobToBeCreated(evalJobID string) error {
	id, err := tc.getValue(evalJobID)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	namespace := tc.reqHeaders["X-Tenant"]
	if namespace == "" {
		namespace = "test-tenant"
	}

	for {
		select {
		case <-ctx.Done():
			return tc.logError(fmt.Errorf("timeout waiting for Kubernetes Job to be created for eval job %s", id))
		case <-ticker.C:
			cmd := exec.Command("oc", "get", "job", "-n", namespace, "-l", fmt.Sprintf("job_id=%s", id), "-o", "jsonpath={.items[0].metadata.name}")
			output, err := cmd.CombinedOutput()
			if err == nil && string(output) != "" {
				logDebug("Kubernetes Job created: %s\n", string(output))
				return nil
			}
		}
	}
}

func (tc *scenarioConfig) iWaitForKubernetesJobToComplete(evalJobID string) error {
	id, err := tc.getValue(evalJobID)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	namespace := tc.reqHeaders["X-Tenant"]
	if namespace == "" {
		namespace = "test-tenant"
	}

	for {
		select {
		case <-ctx.Done():
			return tc.logError(fmt.Errorf("timeout waiting for Kubernetes Job to complete for eval job %s", id))
		case <-ticker.C:
			// Check Job status
			cmd := exec.Command("oc", "get", "job", "-n", namespace, "-l", fmt.Sprintf("job_id=%s", id), "-o", "jsonpath={.items[0].status.conditions[?(@.type=='Complete')].status}")
			output, err := cmd.CombinedOutput()
			if err == nil && strings.TrimSpace(string(output)) == "True" {
				logDebug("Kubernetes Job completed for eval job %s\n", id)
				return nil
			}

			// Check for Job failure
			cmd = exec.Command("oc", "get", "job", "-n", namespace, "-l", fmt.Sprintf("job_id=%s", id), "-o", "jsonpath={.items[0].status.conditions[?(@.type=='Failed')].status}")
			output, err = cmd.CombinedOutput()
			if err == nil && strings.TrimSpace(string(output)) == "True" {
				// Get failure reason
				cmd = exec.Command("oc", "get", "job", "-n", namespace, "-l", fmt.Sprintf("job_id=%s", id), "-o", "jsonpath={.items[0].status.conditions[?(@.type=='Failed')].message}")
				msg, _ := cmd.CombinedOutput()
				return tc.logError(fmt.Errorf("Kubernetes Job failed for eval job %s: %s", id, string(msg)))
			}
		}
	}
}

func (tc *scenarioConfig) jobSpecShouldHaveGPURequest(expectedValue string) error {
	return tc.checkJobResourceSpec("requests", "nvidia.com/gpu", expectedValue)
}

func (tc *scenarioConfig) jobSpecShouldHaveGPULimit(expectedValue string) error {
	return tc.checkJobResourceSpec("limits", "nvidia.com/gpu", expectedValue)
}

func (tc *scenarioConfig) checkJobResourceSpec(resourceType, resourceName, expectedValue string) error {
	namespace := tc.reqHeaders["X-Tenant"]
	if namespace == "" {
		namespace = "test-tenant"
	}

	id := tc.lastId
	if id == "" {
		return tc.logError(fmt.Errorf("no evaluation job ID found"))
	}

	// First verify the Job exists
	checkCmd := exec.Command("oc", "get", "job", "-n", namespace, "-l",
		fmt.Sprintf("job_id=%s", id),
		"-o", "jsonpath={.items[0].metadata.name}")
	checkOutput, err := checkCmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(checkOutput)) == "" {
		return tc.logError(fmt.Errorf("Job with job_id=%s not found in namespace %s: %v, output: %s", id, namespace, err, string(checkOutput)))
	}
	jobName := strings.TrimSpace(string(checkOutput))
	logDebug("Found Job: %s\n", jobName)

	// GPU resources are on the adapter container
	// Escape dots in resource name for JSONPath (nvidia.com/gpu -> nvidia\.com/gpu)
	escapedResourceName := strings.ReplaceAll(resourceName, ".", "\\.")
	jsonPath := fmt.Sprintf("jsonpath={.items[0].spec.template.spec.containers[0].resources.%s.%s}", resourceType, escapedResourceName)
	cmd := exec.Command("oc", "get", "job", "-n", namespace, "-l",
		fmt.Sprintf("job_id=%s", id),
		"-o", jsonPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return tc.logError(fmt.Errorf("failed to get Job %s for resource %s: %v, output: %s", resourceType, resourceName, err, string(output)))
	}

	actualValue := strings.TrimSpace(string(output))
	if actualValue != expectedValue {
		return tc.logError(fmt.Errorf("expected GPU %s to be %s, got %s", resourceType, expectedValue, actualValue))
	}

	logDebug("Job has GPU %s set to %s\n", resourceType, actualValue)
	return nil
}

func (tc *scenarioConfig) jobSpecShouldHaveNodeSelector(selectorKeyValue string) error {
	namespace := tc.reqHeaders["X-Tenant"]
	if namespace == "" {
		namespace = "test-tenant"
	}

	id := tc.lastId
	if id == "" {
		return tc.logError(fmt.Errorf("no evaluation job ID found"))
	}

	var err error
	selectorKeyValue, err = tc.getValue(selectorKeyValue)
	if err != nil {
		return err
	}

	parts := strings.SplitN(selectorKeyValue, "=", 2)
	if len(parts) != 2 {
		return tc.logError(fmt.Errorf("invalid nodeSelector format: %s, expected key=value", selectorKeyValue))
	}
	key := parts[0]
	expectedValue := parts[1]

	// First, let's debug by getting the full nodeSelector to see what's actually set
	debugCmd := exec.Command("oc", "get", "job", "-n", namespace, "-l",
		fmt.Sprintf("job_id=%s", id),
		"-o", "jsonpath={.items[0].spec.template.spec.nodeSelector}")
	debugOutput, _ := debugCmd.CombinedOutput()
	logDebug("DEBUG: Full nodeSelector: %s\n", string(debugOutput))

	// Escape dots in key for JSONPath (nvidia.com/gpu.product -> nvidia\.com/gpu\.product)
	escapedKey := strings.ReplaceAll(key, ".", "\\.")
	jsonPath := fmt.Sprintf("jsonpath={.items[0].spec.template.spec.nodeSelector.%s}", escapedKey)
	cmd := exec.Command("oc", "get", "job", "-n", namespace, "-l",
		fmt.Sprintf("job_id=%s", id),
		"-o", jsonPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return tc.logError(fmt.Errorf("failed to get Job nodeSelector for %s: %v, output: %s", key, err, string(output)))
	}

	actualValue := strings.TrimSpace(string(output))
	if actualValue != expectedValue {
		return tc.logError(fmt.Errorf("expected nodeSelector %s to be %s, got %s", key, expectedValue, actualValue))
	}

	logDebug("Job has nodeSelector %s=%s\n", key, actualValue)
	return nil
}

// gpuProductNodeSelectorKey is the node label Kueue copies from an admitted
// ResourceFlavor's nodeLabels onto the Job's pod template. Both eval-hub (from a
// provider's node_selector) and Kueue (from the ResourceFlavor) write this same key,
// so assertions must distinguish them by value.
const gpuProductNodeSelectorKey = "nvidia.com/gpu.product"

// kueueQueueNameLabelKey is set by eval-hub at Job creation for queue-backed Kueue
// Jobs. Its presence is the race-free signal that a GPU_PRODUCT nodeSelector may
// have been injected by Kueue admission rather than leaked by eval-hub.
const kueueQueueNameLabelKey = "kueue.x-k8s.io/queue-name"

// getJobNodeSelector returns the nodeSelector map and Job labels from the
// evaluation job's Kubernetes Job. Maps are empty (non-nil) when unset.
func (tc *scenarioConfig) getJobNodeSelector() (map[string]string, map[string]string, error) {
	namespace := tc.reqHeaders["X-Tenant"]
	if namespace == "" {
		namespace = "test-tenant"
	}

	id := tc.lastId
	if id == "" {
		return nil, nil, tc.logError(fmt.Errorf("no evaluation job ID found"))
	}

	cmd := exec.Command("oc", "get", "job", "-n", namespace, "-l",
		fmt.Sprintf("job_id=%s", id),
		"-o", "json")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, nil, tc.logError(fmt.Errorf("failed to get Job for nodeSelector: %v, output: %s", err, string(output)))
	}

	var list struct {
		Items []struct {
			Metadata struct {
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Spec struct {
				Template struct {
					Spec struct {
						NodeSelector map[string]string `json:"nodeSelector"`
					} `json:"spec"`
				} `json:"template"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal(output, &list); err != nil {
		return nil, nil, tc.logError(fmt.Errorf("failed to parse Job JSON for nodeSelector: %v", err))
	}
	if len(list.Items) == 0 {
		return nil, nil, tc.logError(fmt.Errorf("no Job found for job_id=%s in namespace %s", id, namespace))
	}
	sel := list.Items[0].Spec.Template.Spec.NodeSelector
	if sel == nil {
		sel = map[string]string{}
	}
	labels := list.Items[0].Metadata.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	return sel, labels, nil
}

// jobSpecShouldNotHaveNodeSelector asserts that eval-hub did not set a nodeSelector on
// the Job. For queue-backed Kueue Jobs (kueue.x-k8s.io/queue-name set), Kueue injects
// the admitted ResourceFlavor's nodeLabels (nvidia.com/gpu.product=<GPU_PRODUCT>) onto
// the pod template *on admission*, which races with the read. That Kueue-injected label
// is expected and tolerated only for those Jobs. Non-Kueue Jobs (e.g. scenario 1a) must
// have an empty nodeSelector. Any other selector — including nvidia.com/gpu.product with
// a value other than GPU_PRODUCT (e.g. a provider's leaked node_selector) — can only
// come from eval-hub and fails the assertion. This is race-free: eval-hub sets
// nodeSelector and the queue-name label synchronously at Job creation, so a leak is
// present immediately, whereas Kueue can only ever inject the flavor's own product value.
func (tc *scenarioConfig) jobSpecShouldNotHaveNodeSelector() error {
	sel, labels, err := tc.getJobNodeSelector()
	if err != nil {
		return err
	}

	gpuProduct := os.Getenv("GPU_PRODUCT")
	queueBacked := labels[kueueQueueNameLabelKey] != ""
	for k, v := range sel {
		// Tolerate the ResourceFlavor label only on queue-backed Kueue Jobs.
		if queueBacked && k == gpuProductNodeSelectorKey && gpuProduct != "" && v == gpuProduct {
			continue
		}
		if queueBacked {
			return tc.logError(fmt.Errorf(
				"expected no eval-hub-set nodeSelector, but found %s=%s (only the Kueue-injected ResourceFlavor label %s=%s is allowed)",
				k, v, gpuProductNodeSelectorKey, gpuProduct))
		}
		return tc.logError(fmt.Errorf("expected no nodeSelector, but found %s=%s", k, v))
	}

	if queueBacked {
		logDebug("Job has no eval-hub-set nodeSelector (Kueue flavor label %s=%s tolerated)\n", gpuProductNodeSelectorKey, gpuProduct)
	} else {
		logDebug("Job has no nodeSelector\n")
	}
	return nil
}

func (tc *scenarioConfig) jobSpecShouldHaveLabel(labelKeyValue string) error {
	namespace := tc.reqHeaders["X-Tenant"]
	if namespace == "" {
		namespace = "test-tenant"
	}

	id := tc.lastId
	if id == "" {
		return tc.logError(fmt.Errorf("no evaluation job ID found"))
	}

	// First, debug by getting all labels
	debugCmd := exec.Command("oc", "get", "job", "-n", namespace, "-l",
		fmt.Sprintf("job_id=%s", id),
		"-o", "jsonpath={.items[0].metadata.labels}")
	debugOutput, _ := debugCmd.CombinedOutput()
	logDebug("DEBUG: Full Job labels: %s\n", string(debugOutput))

	parts := strings.SplitN(labelKeyValue, "=", 2)
	if len(parts) != 2 {
		return tc.logError(fmt.Errorf("invalid label format: %s, expected key=value", labelKeyValue))
	}
	key := parts[0]
	expectedValue := parts[1]

	// Escape both dots and slashes for JSONPath (kueue.x-k8s.io/queue-name -> kueue\.x-k8s\.io\/queue-name)
	escapedKey := strings.ReplaceAll(key, ".", "\\.")
	escapedKey = strings.ReplaceAll(escapedKey, "/", "\\/")
	jsonPath := fmt.Sprintf("jsonpath={.items[0].metadata.labels.%s}", escapedKey)
	cmd := exec.Command("oc", "get", "job", "-n", namespace, "-l",
		fmt.Sprintf("job_id=%s", id),
		"-o", jsonPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return tc.logError(fmt.Errorf("failed to get Job label %s: %v, output: %s", key, err, string(output)))
	}

	actualValue := strings.TrimSpace(string(output))
	if actualValue != expectedValue {
		return tc.logError(fmt.Errorf("expected label %s to be %s, got %s", key, expectedValue, actualValue))
	}

	logDebug("Job has label %s=%s\n", key, actualValue)
	return nil
}

func (tc *scenarioConfig) podShouldHaveGPUAttached(evalJobID string) error {
	id, err := tc.getValue(evalJobID)
	if err != nil {
		return err
	}

	namespace := tc.reqHeaders["X-Tenant"]
	if namespace == "" {
		namespace = "test-tenant"
	}

	// Escape dots in resource name for JSONPath
	// Use index 0 (single container mode)
	cmd := exec.Command("oc", "get", "pod", "-n", namespace, "-l",
		fmt.Sprintf("job_id=%s", id),
		"-o", "jsonpath={.items[0].spec.containers[0].resources.limits.nvidia\\.com/gpu}")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return tc.logError(fmt.Errorf("failed to check GPU on pod: %v, output: %s", err, string(output)))
	}

	gpuLimit := strings.TrimSpace(string(output))
	if gpuLimit == "" || gpuLimit == "0" {
		return tc.logError(fmt.Errorf("pod does not have GPU attached, gpu limit: %s", gpuLimit))
	}

	logDebug("Pod has GPU attached with limit: %s\n", gpuLimit)
	return nil
}

func (tc *scenarioConfig) podShouldBeOnNodeWithLabel(evalJobID, labelKeyValue string) error {
	// Skip if GPU_PRODUCT is not set (nodeSelector tests are skipped)
	if os.Getenv("GPU_PRODUCT") == "" {
		logDebug("Skipping pod node label check (GPU_PRODUCT not set)\n")
		return nil
	}

	id, err := tc.getValue(evalJobID)
	if err != nil {
		return err
	}

	namespace := tc.reqHeaders["X-Tenant"]
	if namespace == "" {
		namespace = "test-tenant"
	}

	parts := strings.SplitN(labelKeyValue, "=", 2)
	if len(parts) != 2 {
		return tc.logError(fmt.Errorf("invalid label format: %s, expected key=value", labelKeyValue))
	}
	key := parts[0]
	expectedValue := parts[1]

	// First get the node name
	cmd := exec.Command("oc", "get", "pod", "-n", namespace, "-l",
		fmt.Sprintf("job_id=%s", id),
		"-o", "jsonpath={.items[0].spec.nodeName}")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return tc.logError(fmt.Errorf("failed to get pod node name: %v, output: %s", err, string(output)))
	}

	nodeName := strings.TrimSpace(string(output))
	if nodeName == "" {
		return tc.logError(fmt.Errorf("pod is not scheduled on any node"))
	}

	// Then check the node label - use bracket notation with single quotes for dotted keys
	jsonPath := fmt.Sprintf("jsonpath={.metadata.labels['%s']}", key)
	cmd = exec.Command("oc", "get", "node", nodeName, "-o", jsonPath)
	output, err = cmd.CombinedOutput()
	if err != nil {
		return tc.logError(fmt.Errorf("failed to get node label %s: %v, output: %s", key, err, string(output)))
	}

	actualValue := strings.TrimSpace(string(output))
	if actualValue != expectedValue {
		return tc.logError(fmt.Errorf("expected node label %s to be %s, got %s", key, expectedValue, actualValue))
	}

	logDebug("Pod is on node %s with label %s=%s\n", nodeName, key, actualValue)
	return nil
}

func (tc *scenarioConfig) podShouldNotBeScheduled(evalJobID string) error {
	id, err := tc.getValue(evalJobID)
	if err != nil {
		return err
	}

	namespace := tc.reqHeaders["X-Tenant"]
	if namespace == "" {
		namespace = "test-tenant"
	}

	cmd := exec.Command("oc", "get", "pod", "-n", namespace, "-l",
		fmt.Sprintf("job_id=%s", id),
		"-o", "jsonpath={.items[0].status.phase}")
	output, err := cmd.CombinedOutput()
	if err != nil {
		out := strings.ToLower(string(output))
		// Pod might not exist yet, which is fine
		if strings.Contains(out, "not found") || strings.Contains(out, "array index out of bounds") {
			return nil
		}
		return tc.logError(fmt.Errorf("failed to check pod scheduling state: %v, output: %s", err, string(output)))
	}

	phase := strings.TrimSpace(string(output))
	if phase != "Pending" && phase != "" {
		return tc.logError(fmt.Errorf("expected pod not to be scheduled, but it's in phase: %s", phase))
	}

	logDebug("Pod is not scheduled as expected (phase: %s)\n", phase)
	return nil
}

func (tc *scenarioConfig) iWaitForSchedulingError(duration string) error {
	// Parse duration
	waitDuration, err := time.ParseDuration(duration)
	if err != nil {
		return tc.logError(fmt.Errorf("invalid duration format: %s", duration))
	}

	namespace := tc.reqHeaders["X-Tenant"]
	if namespace == "" {
		namespace = "test-tenant"
	}

	id := tc.lastId
	if id == "" {
		return tc.logError(fmt.Errorf("no evaluation job ID found"))
	}

	ctx, cancel := context.WithTimeout(context.Background(), waitDuration)
	defer cancel()

	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			logDebug("Finished waiting for scheduling error\n")
			return nil
		case <-ticker.C:
			// Check pod events for scheduling errors
			cmd := exec.Command("oc", "get", "events", "-n", namespace,
				"--field-selector", "involvedObject.kind=Pod,reason=FailedScheduling",
				"-o", "jsonpath={.items[*].message}")
			output, err := cmd.CombinedOutput()
			if err == nil && strings.Contains(string(output), "gpu") {
				logDebug("Found scheduling error: %s\n", string(output))
				return nil
			}
		}
	}
}

func (tc *scenarioConfig) responseShouldContainGPUErrorMessage() error {
	bodyStr := string(tc.body)
	if !strings.Contains(strings.ToLower(bodyStr), "gpu") &&
		!strings.Contains(strings.ToLower(bodyStr), "unavailable") &&
		!strings.Contains(strings.ToLower(bodyStr), "not available") &&
		!strings.Contains(strings.ToLower(bodyStr), "scheduling") {
		return tc.logError(fmt.Errorf("response does not contain error message about GPU availability: %s", bodyStr))
	}
	logDebug("Response contains GPU error message\n")
	return nil
}

func (tc *scenarioConfig) responseShouldContainQueueGPUErrorMessage() error {
	bodyStr := string(tc.body)
	if !strings.Contains(strings.ToLower(bodyStr), "gpu") &&
		!strings.Contains(strings.ToLower(bodyStr), "queue") &&
		!strings.Contains(strings.ToLower(bodyStr), "unavailable") {
		return tc.logError(fmt.Errorf("response does not contain error message about GPU availability in queue: %s", bodyStr))
	}
	logDebug("Response contains queue GPU error message\n")
	return nil
}

func (tc *scenarioConfig) gpuNodeWithLabelExists(labelKeyValue string) error {
	// Skip if GPU_PRODUCT is not set (nodeSelector tests are skipped)
	if os.Getenv("GPU_PRODUCT") == "" {
		logDebug("Skipping GPU node label check (GPU_PRODUCT not set)\n")
		return nil
	}

	parts := strings.SplitN(labelKeyValue, "=", 2)
	if len(parts) != 2 {
		return tc.logError(fmt.Errorf("invalid label format: %s, expected key=value", labelKeyValue))
	}
	key := parts[0]
	value := parts[1]

	cmd := exec.Command("oc", "get", "nodes", "-l", fmt.Sprintf("%s=%s", key, value), "-o", "jsonpath={.items[*].metadata.name}")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return tc.logError(fmt.Errorf("failed to check for GPU nodes: %v, output: %s", err, string(output)))
	}

	if strings.TrimSpace(string(output)) == "" {
		logDebug("WARNING: No GPU nodes found with label %s=%s, test may fail\n", key, value)
	} else {
		logDebug("Found GPU node(s) with label %s=%s: %s\n", key, value, string(output))
	}

	return nil
}

func (tc *scenarioConfig) kueueIsInstalled() error {
	cmd := exec.Command("oc", "get", "crd", "clusterqueues.kueue.x-k8s.io")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return tc.logError(fmt.Errorf("Kueue is not installed on the cluster: %v, output: %s", err, string(output)))
	}
	logDebug("Kueue is installed\n")
	return nil
}

func (tc *scenarioConfig) clusterQueueWithGPUExists(clusterQueueName string) error {
	cmd := exec.Command("oc", "get", "clusterqueue", clusterQueueName, "-o", "jsonpath={.metadata.name}")
	output, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) == "" {
		return tc.logError(fmt.Errorf("ClusterQueue %s does not exist: %v, output: %s", clusterQueueName, err, string(output)))
	}
	logDebug("ClusterQueue %s exists\n", clusterQueueName)
	return nil
}

func (tc *scenarioConfig) clusterQueueWithGPUFlavorExists(clusterQueueName, flavorName string) error {
	// Create or update the ClusterQueue to use the specified flavor
	yaml := fmt.Sprintf(`
apiVersion: kueue.x-k8s.io/v1beta1
kind: ClusterQueue
metadata:
  name: %s
spec:
  namespaceSelector: {}
  resourceGroups:
  - coveredResources: ["cpu", "memory", "nvidia.com/gpu"]
    flavors:
    - name: %s
      resources:
      - name: "cpu"
        nominalQuota: 100
      - name: "memory"
        nominalQuota: 200Gi
      - name: "nvidia.com/gpu"
        nominalQuota: 4
`, clusterQueueName, flavorName)

	if err := applyYAML(yaml); err != nil {
		return tc.logError(fmt.Errorf("failed to create ClusterQueue %s with flavor %s: %v", clusterQueueName, flavorName, err))
	}

	// Track for cleanup (add to gpuResources if not already there)
	found := false
	for _, cq := range gpuResources.clusterQueuesCreated {
		if cq == clusterQueueName {
			found = true
			break
		}
	}
	if !found {
		gpuResources.clusterQueuesCreated = append(gpuResources.clusterQueuesCreated, clusterQueueName)
	}

	logDebug("ClusterQueue %s with flavor %s exists\n", clusterQueueName, flavorName)
	return nil
}

func (tc *scenarioConfig) clusterQueueWithoutGPUExists(clusterQueueName string) error {
	cmd := exec.Command("oc", "get", "clusterqueue", clusterQueueName, "-o", "jsonpath={.metadata.name}")
	output, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) == "" {
		return tc.logError(fmt.Errorf("ClusterQueue %s does not exist: %v, output: %s", clusterQueueName, err, string(output)))
	}
	logDebug("ClusterQueue %s (without GPU) exists\n", clusterQueueName)
	return nil
}

func (tc *scenarioConfig) localQueueExists(localQueueName, namespace string) error {
	ns, err := tc.getValue(namespace)
	if err != nil {
		return err
	}

	cmd := exec.Command("oc", "get", "localqueue", localQueueName, "-n", ns, "-o", "jsonpath={.metadata.name}")
	output, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) == "" {
		return tc.logError(fmt.Errorf("LocalQueue %s does not exist in namespace %s: %v, output: %s", localQueueName, ns, err, string(output)))
	}
	logDebug("LocalQueue %s exists in namespace %s\n", localQueueName, ns)
	return nil
}

func (tc *scenarioConfig) queueBackedHardwareProfileIsConfigured() error {
	name := strings.TrimSpace(os.Getenv("TEST_QUEUE_HARDWARE_PROFILE"))
	if name == "" {
		tc.logDebug(
			"Skipping scenario: missing TEST_QUEUE_HARDWARE_PROFILE (pipeline should create a queue-backed HardwareProfile for LocalQueue test-local-queue and export its name)\n",
		)
		return godog.ErrSkip
	}
	logDebug("Using queue-backed hardware profile %q\n", name)
	return nil
}

func (tc *scenarioConfig) cpuQueueBackedHardwareProfileIsConfigured() error {
	name := strings.TrimSpace(os.Getenv("TEST_CPU_QUEUE_HARDWARE_PROFILE"))
	if name == "" {
		tc.logDebug(
			"Skipping scenario: missing TEST_CPU_QUEUE_HARDWARE_PROFILE (pipeline should create a queue-backed HardwareProfile for LocalQueue cpu-local-queue and export its name)\n",
		)
		return godog.ErrSkip
	}
	logDebug("Using cpu-queue-backed hardware profile %q\n", name)
	return nil
}

func (tc *scenarioConfig) resourceFlavorHasNodeSelector(flavorName, selectorKeyValue string) error {
	// Skip if GPU_PRODUCT is not set (nodeSelector tests are skipped)
	if os.Getenv("GPU_PRODUCT") == "" {
		logDebug("Skipping ResourceFlavor nodeSelector check (GPU_PRODUCT not set)\n")
		return nil
	}

	var err error
	flavorName, err = tc.getValue(flavorName)
	if err != nil {
		return err
	}
	selectorKeyValue, err = tc.getValue(selectorKeyValue)
	if err != nil {
		return err
	}

	parts := strings.SplitN(selectorKeyValue, "=", 2)
	if len(parts) != 2 {
		return tc.logError(fmt.Errorf("invalid nodeSelector format: %s, expected key=value", selectorKeyValue))
	}
	key := parts[0]
	expectedValue := parts[1]

	// Debug: get full nodeLabels first
	debugCmd := exec.Command("oc", "get", "resourceflavor", flavorName, "-o", "jsonpath={.spec.nodeLabels}")
	debugOutput, _ := debugCmd.CombinedOutput()
	logDebug("DEBUG: ResourceFlavor %s nodeLabels: %s\n", flavorName, string(debugOutput))

	// Escape dots in key for JSONPath (nvidia.com/gpu.product -> nvidia\.com/gpu\.product)
	escapedKey := strings.ReplaceAll(key, ".", "\\.")
	jsonPath := fmt.Sprintf("jsonpath={.spec.nodeLabels.%s}", escapedKey)
	cmd := exec.Command("oc", "get", "resourceflavor", flavorName, "-o", jsonPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return tc.logError(fmt.Errorf("failed to get ResourceFlavor %s nodeSelector: %v, output: %s", flavorName, err, string(output)))
	}

	actualValue := strings.TrimSpace(string(output))
	if actualValue != expectedValue {
		return tc.logError(fmt.Errorf("expected ResourceFlavor %s nodeSelector %s to be %s, got %s", flavorName, key, expectedValue, actualValue))
	}

	logDebug("ResourceFlavor %s has nodeSelector %s=%s\n", flavorName, key, actualValue)
	return nil
}

func (tc *scenarioConfig) gpuTestProviderIsLoaded() error {
	providerID, ok := gpuTestSuiteSubstValue(envGPUTestProviderID)
	if !ok || providerID == "" {
		return tc.logError(fmt.Errorf("GPU test provider ID is not set; GPU test provider setup may have failed"))
	}

	baseURL := gpuFTBaseURL()
	getURL := baseURL + "/api/v1/evaluations/providers/" + providerID
	req, err := gpuFTNewRequest(http.MethodGet, getURL, nil, tc.reqHeaders, "")
	if err != nil {
		return tc.logError(err)
	}
	resp, err := gpuFTHTTPClient().Do(req)
	if err != nil {
		return tc.logError(fmt.Errorf("failed to check GPU test provider: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return tc.logError(err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return tc.logError(fmt.Errorf("GPU test provider %s not found", providerID))
	}
	if resp.StatusCode != http.StatusOK {
		return tc.logError(fmt.Errorf("get provider %s returned %d: %s", providerID, resp.StatusCode, string(body)))
	}

	var provider providerCreateResponse
	if err := json.Unmarshal(body, &provider); err != nil {
		return tc.logError(fmt.Errorf("failed to parse provider response: %w", err))
	}
	if provider.Runtime == nil || provider.Runtime.K8s == nil || len(provider.Runtime.K8s.GPU) == 0 {
		return tc.logError(fmt.Errorf("GPU test provider %s has no GPU configuration", providerID))
	}

	logDebug("GPU test provider %s validated successfully\n", providerID)
	return nil
}

// setupForGPUScenarios runs setup once, when Godog actually selects a GPU scenario.
func setupForGPUScenarios(setup func()) godog.BeforeScenarioHook {
	setupOnce := sync.OnceFunc(setup)
	return func(ctx context.Context, scenario *godog.Scenario) (context.Context, error) {
		for _, tag := range scenario.Tags {
			if tag.Name == "@gpu" {
				setupOnce()
				break
			}
		}
		return ctx, nil
	}
}

func TestGPUSetupRequiresSelectedGPUScenario(t *testing.T) {
	for _, tc := range []struct {
		tags                     string
		wantSetup, wantScenarios int
	}{
		{tags: "~@gpu", wantScenarios: 1},
		{tags: "@gpu", wantSetup: 1, wantScenarios: 2},
	} {
		t.Run(tc.tags, func(t *testing.T) {
			setupCalls, scenarios := 0, 0
			hook := setupForGPUScenarios(func() {
				setupCalls++
			})
			suite := godog.TestSuite{
				ScenarioInitializer: func(ctx *godog.ScenarioContext) {
					ctx.Before(hook)
					ctx.Step(`^a scenario runs$`, func() error { scenarios++; return nil })
				},
				Options: &godog.Options{
					Tags:   tc.tags,
					Output: io.Discard,
					Format: "progress",
					Strict: true,
					FeatureContents: []godog.Feature{{Name: "gpu-setup.feature", Contents: []byte(`
Feature: GPU setup
  Scenario: CPU scenario
    Given a scenario runs

  @gpu
  Scenario: First GPU scenario
    Given a scenario runs

  @gpu
  Scenario: Second GPU scenario
    Given a scenario runs
`)}},
				},
			}
			if status := suite.Run(); status != 0 {
				t.Fatalf("Godog exited with status %d", status)
			}
			if setupCalls != tc.wantSetup || scenarios != tc.wantScenarios {
				t.Fatalf("got %d setup calls and %d scenarios, want %d and %d", setupCalls, scenarios, tc.wantSetup, tc.wantScenarios)
			}
		})
	}
}

func InitializeGPUTestSuite(ctx *godog.TestSuiteContext) {
	ctx.BeforeSuite(func() {
		gpuScenarioSetup = setupForGPUScenarios(func() {
			namespace := os.Getenv("X_TENANT")
			if namespace == "" {
				namespace = "test-tenant"
			}
			if err := setupGPUTestEnvironment(namespace); err != nil {
				logDebug("WARNING: Failed to set up GPU test environment: %v\n", err)
				return
			}
			gpuResourcesSetup = true
		})
	})

	ctx.AfterSuite(func() {
		gpuScenarioSetup = nil
		namespace := os.Getenv("X_TENANT")
		if namespace == "" {
			namespace = "test-tenant"
		}
		if len(gpuTestProviderIDs) > 0 {
			logDebug("Cleaning up GPU test providers via API\n")
			if err := deleteGPUTestProvidersAPI(gpuFTSuiteAPIHeaders(namespace)); err != nil {
				logDebug("WARNING: Failed to cleanup GPU test providers: %v\n", err)
			}
		}
		if gpuResourcesSetup {
			logDebug("Cleaning up GPU test resources for test suite\n")
			if err := cleanupGPUTestResources(); err != nil {
				logDebug("WARNING: Failed to cleanup GPU test resources: %v\n", err)
			}
			gpuResourcesSetup = false
		}
	})
}

// InitializeGPUSteps registers GPU-specific step definitions
func InitializeGPUSteps(ctx *godog.ScenarioContext, tc *scenarioConfig) {
	ctx.Before(func(ctx context.Context, scenario *godog.Scenario) (context.Context, error) {
		if gpuScenarioSetup == nil {
			return ctx, nil
		}
		return gpuScenarioSetup(ctx, scenario)
	})

	ctx.Step(`^I wait for the Kubernetes Job to be created for evaluation job "([^"]*)"$`, tc.iWaitForKubernetesJobToBeCreated)
	ctx.Step(`^I wait for the Kubernetes Job to complete for evaluation job "([^"]*)"$`, tc.iWaitForKubernetesJobToComplete)
	ctx.Step(`^the Job spec should have GPU request set to "([^"]*)"$`, tc.jobSpecShouldHaveGPURequest)
	ctx.Step(`^the Job spec should have GPU limit set to "([^"]*)"$`, tc.jobSpecShouldHaveGPULimit)
	ctx.Step(`^the Job spec should have nodeSelector "([^"]*)"$`, tc.jobSpecShouldHaveNodeSelector)
	ctx.Step(`^the Job spec should not have nodeSelector$`, tc.jobSpecShouldNotHaveNodeSelector)
	ctx.Step(`^the Job spec should have label "([^"]*)"$`, tc.jobSpecShouldHaveLabel)
	ctx.Step(`^the pod for evaluation job "([^"]*)" should have a GPU attached$`, tc.podShouldHaveGPUAttached)
	ctx.Step(`^the pod for evaluation job "([^"]*)" should be on a node with label "([^"]*)"$`, tc.podShouldBeOnNodeWithLabel)
	ctx.Step(`^the pod for evaluation job "([^"]*)" should not be scheduled$`, tc.podShouldNotBeScheduled)
	ctx.Step(`^I wait up to "([^"]*)" for the evaluation job to have scheduling error$`, tc.iWaitForSchedulingError)
	ctx.Step(`^the response should contain an error message about GPU not being available$`, tc.responseShouldContainGPUErrorMessage)
	ctx.Step(`^the response should contain an error message about GPU not being available in queue$`, tc.responseShouldContainQueueGPUErrorMessage)
	ctx.Step(`^GPU node with label "([^"]*)" exists$`, tc.gpuNodeWithLabelExists)
	ctx.Step(`^the GPU test provider is loaded$`, tc.gpuTestProviderIsLoaded)
	ctx.Step(`^Kueue is installed on the cluster$`, tc.kueueIsInstalled)
	ctx.Step(`^ClusterQueue "([^"]*)" with GPU ResourceFlavor exists$`, tc.clusterQueueWithGPUExists)
	ctx.Step(`^ClusterQueue "([^"]*)" with GPU ResourceFlavor "([^"]*)" exists$`, tc.clusterQueueWithGPUFlavorExists)
	ctx.Step(`^ClusterQueue "([^"]*)" without GPU ResourceFlavor exists$`, tc.clusterQueueWithoutGPUExists)
	ctx.Step(`^LocalQueue "([^"]*)" in namespace "([^"]*)" exists$`, tc.localQueueExists)
	ctx.Step(`^the queue-backed hardware profile is configured$`, tc.queueBackedHardwareProfileIsConfigured)
	ctx.Step(`^the cpu-queue-backed hardware profile is configured$`, tc.cpuQueueBackedHardwareProfileIsConfigured)
	ctx.Step(`^ResourceFlavor "([^"]*)" has nodeSelector "([^"]*)"$`, tc.resourceFlavorHasNodeSelector)
}
