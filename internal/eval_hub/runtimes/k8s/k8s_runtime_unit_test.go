package k8s

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/agent/loop"
	"github.com/eval-hub/eval-hub/internal/eval_hub/abstractions"
	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/eval_hub/generation"
	"github.com/eval-hub/eval-hub/internal/eval_hub/handlers"
	"github.com/eval-hub/eval-hub/internal/eval_hub/messages"
	"github.com/eval-hub/eval-hub/internal/eval_hub/postprocessing"
	"github.com/eval-hub/eval-hub/internal/eval_hub/runtimes/shared"
	"github.com/eval-hub/eval-hub/internal/eval_hub/serviceerrors"
	"github.com/eval-hub/eval-hub/internal/eval_hub/workloads"
	"github.com/eval-hub/eval-hub/internal/guardrails"
	"github.com/eval-hub/eval-hub/internal/testhelpers/guardrailstest"
	"github.com/eval-hub/eval-hub/pkg/api"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

type fakeStorage struct {
	logger            *slog.Logger
	called            bool
	ctx               context.Context
	runStatus         *api.StatusEvent
	runStatusChan     chan *api.StatusEvent
	updateErr         error
	tenant            api.Tenant
	owner             api.User
	providerConfigs   map[string]api.ProviderResource
	collectionConfigs map[string]api.CollectionResource
	// evaluationJob, when set, is returned by GetEvaluationJob (RuntimeStorage).
	// getJobErr overrides that return. Default is a non-cancelled pending job so
	// create loops are not aborted unless a test opts in.
	// getJobFn, when set, takes precedence over evaluationJob/getJobErr (for
	// sequenced transient→deleted abort checks).
	evaluationJob *api.EvaluationJobResource
	getJobErr     error
	getJobFn      func(id string) (*api.EvaluationJobResource, error)
	getJobMu      sync.Mutex
}

// UpdateEvaluationJob implements [abstractions.Storage].
func (f *fakeStorage) UpdateEvaluationJob(id string, runStatus *api.StatusEvent) error {
	f.called = true
	f.runStatus = runStatus
	if f.runStatusChan != nil {
		select {
		case f.runStatusChan <- runStatus:
		default:
		}
	}
	return f.updateErr
}

func (f *fakeStorage) UpdateEvaluationJobWithOutcome(_ string, _ *api.StatusEvent) (abstractions.EvaluationJobUpdateOutcome, error) {
	return abstractions.EvaluationJobUpdateOutcome{}, errors.New("unexpected benchmark update with outcome")
}

func (f *fakeStorage) UpdateEvaluationJobStatusWithOutcome(_ string, _ api.OverallState, _ *api.MessageInfo) (abstractions.EvaluationJobUpdateOutcome, error) {
	return abstractions.EvaluationJobUpdateOutcome{}, errors.New("unexpected job status update with outcome")
}

func (f *fakeStorage) Ping(_ time.Duration) error { return nil }
func (f *fakeStorage) CreateEvaluationJob(_ *api.EvaluationJobResource) error {
	return nil
}
func (f *fakeStorage) CreateEvaluationJobAndUpdateCollection(_ *api.EvaluationJobResource) error {
	return nil
}
func (f *fakeStorage) GetEvaluationJob(id string) (*api.EvaluationJobResource, error) {
	f.getJobMu.Lock()
	fn := f.getJobFn
	err := f.getJobErr
	job := f.evaluationJob
	f.getJobMu.Unlock()
	if fn != nil {
		return fn(id)
	}
	if err != nil {
		return nil, err
	}
	if job != nil {
		return job, nil
	}
	return &api.EvaluationJobResource{
		Resource: api.EvaluationResource{Resource: api.Resource{ID: id}},
		Status:   &api.EvaluationJobStatus{EvaluationJobState: api.EvaluationJobState{State: api.OverallStatePending}},
	}, nil
}

func (f *fakeStorage) setEvaluationJob(job *api.EvaluationJobResource, err error) {
	f.getJobMu.Lock()
	defer f.getJobMu.Unlock()
	f.evaluationJob = job
	f.getJobErr = err
	f.getJobFn = nil
}

func (f *fakeStorage) setGetJobFn(fn func(id string) (*api.EvaluationJobResource, error)) {
	f.getJobMu.Lock()
	defer f.getJobMu.Unlock()
	f.getJobFn = fn
}
func (f *fakeStorage) GetEvaluationJobs(_ *abstractions.QueryFilter) (*abstractions.QueryResults[api.EvaluationJobResource], error) {
	return nil, nil
}
func (f *fakeStorage) DeleteEvaluationJob(_ string) error {
	return nil
}
func (f *fakeStorage) UpdateEvaluationJobStatus(_ string, _ api.OverallState, _ *api.MessageInfo) error {
	f.called = true
	return nil
}
func (f *fakeStorage) UpdateEvaluationJobResolvedSHA(_ string, _ int, _ string) error { return nil }
func (f *fakeStorage) CreateCollection(_ *api.CollectionResource) error {
	return nil
}
func (f *fakeStorage) GetCollection(id string) (*api.CollectionResource, error) {
	if cr, ok := f.collectionConfigs[id]; ok {
		return &cr, nil
	}
	return nil, fmt.Errorf("collection %q not found", id)
}
func (f *fakeStorage) GetCollections(_ *abstractions.QueryFilter) (*abstractions.QueryResults[api.CollectionResource], error) {
	return nil, nil
}
func (f *fakeStorage) UpdateCollection(_ string, _ *api.CollectionConfig) (*api.CollectionResource, error) {
	return nil, nil
}
func (f *fakeStorage) PatchCollection(_ string, _ *api.Patch) (*api.CollectionResource, error) {
	return nil, nil
}
func (f *fakeStorage) DeleteCollection(_ string) error { return nil }
func (f *fakeStorage) UpdateCollectionStatus(_ string, _ *api.CollectionStatus) (*api.CollectionResource, error) {
	return nil, nil
}
func (f *fakeStorage) CreateProvider(_ *api.ProviderResource) error {
	return nil
}
func (f *fakeStorage) GetProvider(id string) (*api.ProviderResource, error) {
	if pr, ok := f.providerConfigs[id]; ok {
		return &pr, nil
	}
	return nil, fmt.Errorf("provider %q not found", id)
}
func (f *fakeStorage) DeleteProvider(_ string) error {
	return nil
}
func (f *fakeStorage) GetProviders(_ *abstractions.QueryFilter) (*abstractions.QueryResults[api.ProviderResource], error) {
	return nil, nil
}
func (f *fakeStorage) UpdateProvider(_ string, _ *api.ProviderConfig) (*api.ProviderResource, error) {
	return nil, nil
}
func (f *fakeStorage) PatchProvider(_ string, _ *api.Patch) (*api.ProviderResource, error) {
	return nil, nil
}
func (f *fakeStorage) Close() error { return nil }
func (f *fakeStorage) LoadSystemResources(_ map[string]api.CollectionResource, _ map[string]api.ProviderResource) error {
	return nil
}

func (f *fakeStorage) WithLogger(logger *slog.Logger) abstractions.Storage {
	return &fakeStorage{
		logger:            logger,
		ctx:               f.ctx,
		runStatusChan:     f.runStatusChan,
		updateErr:         f.updateErr,
		tenant:            f.tenant,
		owner:             f.owner,
		providerConfigs:   f.providerConfigs,
		collectionConfigs: f.collectionConfigs,
	}
}

func (f *fakeStorage) WithContext(ctx context.Context) abstractions.Storage {
	return &fakeStorage{
		logger:            f.logger,
		ctx:               ctx,
		runStatusChan:     f.runStatusChan,
		updateErr:         f.updateErr,
		tenant:            f.tenant,
		owner:             f.owner,
		providerConfigs:   f.providerConfigs,
		collectionConfigs: f.collectionConfigs,
	}
}

func (f *fakeStorage) WithWorkloadType(workloadType workloads.Type) abstractions.Storage {
	return f.WithContext(workloads.WithType(f.ctx, workloadType))
}

func (f *fakeStorage) WithTenant(tenant api.Tenant) abstractions.Storage {
	return &fakeStorage{
		logger:            f.logger,
		ctx:               f.ctx,
		runStatusChan:     f.runStatusChan,
		updateErr:         f.updateErr,
		tenant:            tenant,
		owner:             f.owner,
		providerConfigs:   f.providerConfigs,
		collectionConfigs: f.collectionConfigs,
	}
}

func (f *fakeStorage) WithOwner(owner api.User) abstractions.Storage {
	return &fakeStorage{
		logger:            f.logger,
		ctx:               f.ctx,
		runStatusChan:     f.runStatusChan,
		updateErr:         f.updateErr,
		tenant:            f.tenant,
		owner:             owner,
		providerConfigs:   f.providerConfigs,
		collectionConfigs: f.collectionConfigs,
	}
}

func TestK8sRuntimeName(t *testing.T) {
	runtime := &K8sRuntime{}
	if runtime.Name() != "kubernetes" {
		t.Fatalf("expected Name to be kubernetes")
	}
}

func TestPostProcessingProviderUsesImageEnvironment(t *testing.T) {
	t.Setenv("EVALHUB_POST_PROCESSING_IMAGE", "post-processor:custom")
	benchmark := api.EvaluationBenchmarkConfig{Ref: api.Ref{ID: postprocessing.BenchmarkID}, ProviderID: postprocessing.ProviderID}
	evaluation := &api.EvaluationJobResource{EvaluationJobConfig: api.EvaluationJobConfig{Benchmarks: []api.EvaluationBenchmarkConfig{benchmark}}}

	provider, err := shared.ProviderForBenchmark(evaluation, benchmark, nil)
	if err != nil {
		t.Fatalf("ProviderForBenchmark failed without catalog storage: %v", err)
	}
	if provider.Resource.ID != postprocessing.ProviderID || provider.Runtime.K8s.Image != "post-processor:custom" {
		t.Fatalf("unexpected runtime provider: %#v", provider)
	}
}

func TestCreateBenchmarkResourcesSetsConfigMapOwner(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)

	clientset := fake.NewClientset()
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{
				EvalInitImage: "eval-init-image",
			},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	configMaps := listConfigMapsByJobID(t, clientset, evaluation.Resource.ID)
	if len(configMaps) != 1 {
		t.Fatalf("expected 1 configmap, got %d", len(configMaps))
	}
	cm := configMaps[0]
	if len(cm.OwnerReferences) != 1 {
		t.Fatalf("expected 1 owner reference, got %d", len(cm.OwnerReferences))
	}
	owner := cm.OwnerReferences[0]
	if owner.Kind != "Job" || owner.APIVersion != "batch/v1" {
		t.Fatalf("expected owner to be batch/v1 Job, got %s %s", owner.APIVersion, owner.Kind)
	}
	jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	if owner.Name != jobs[0].Name {
		t.Fatalf("expected owner name to match job name, got %q", owner.Name)
	}
	if owner.Controller == nil || !*owner.Controller {
		t.Fatalf("expected owner reference to be controller")
	}
}

func TestCreateBenchmarkResourcesSetsAnnotations(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)

	clientset := fake.NewClientset()
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{
				EvalInitImage: "eval-init-image",
			},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	configMaps := listConfigMapsByJobID(t, clientset, evaluation.Resource.ID)
	if len(configMaps) != 1 {
		t.Fatalf("expected 1 configmap, got %d", len(configMaps))
	}
	cm := configMaps[0]
	if cm.Annotations[annotationJobIDKey] != evaluation.Resource.ID {
		t.Fatalf("expected configmap job_id annotation %q, got %q", evaluation.Resource.ID, cm.Annotations[annotationJobIDKey])
	}
	if cm.Annotations[annotationProviderIDKey] != evaluation.Benchmarks[0].ProviderID {
		t.Fatalf("expected configmap provider_id annotation %q, got %q", evaluation.Benchmarks[0].ProviderID, cm.Annotations[annotationProviderIDKey])
	}
	if cm.Annotations[annotationBenchmarkIDKey] != evaluation.Benchmarks[0].ID {
		t.Fatalf("expected configmap benchmark_id annotation %q, got %q", evaluation.Benchmarks[0].ID, cm.Annotations[annotationBenchmarkIDKey])
	}

	jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	job := jobs[0]
	if job.Annotations[annotationJobIDKey] != evaluation.Resource.ID {
		t.Fatalf("expected job job_id annotation %q, got %q", evaluation.Resource.ID, job.Annotations[annotationJobIDKey])
	}
	if job.Annotations[annotationProviderIDKey] != evaluation.Benchmarks[0].ProviderID {
		t.Fatalf("expected job provider_id annotation %q, got %q", evaluation.Benchmarks[0].ProviderID, job.Annotations[annotationProviderIDKey])
	}
	if job.Annotations[annotationBenchmarkIDKey] != evaluation.Benchmarks[0].ID {
		t.Fatalf("expected job benchmark_id annotation %q, got %q", evaluation.Benchmarks[0].ID, job.Annotations[annotationBenchmarkIDKey])
	}
	if job.Spec.Template.Annotations[annotationJobIDKey] != evaluation.Resource.ID {
		t.Fatalf("expected pod job_id annotation %q, got %q", evaluation.Resource.ID, job.Spec.Template.Annotations[annotationJobIDKey])
	}
	if job.Spec.Template.Annotations[annotationProviderIDKey] != evaluation.Benchmarks[0].ProviderID {
		t.Fatalf("expected pod provider_id annotation %q, got %q", evaluation.Benchmarks[0].ProviderID, job.Spec.Template.Annotations[annotationProviderIDKey])
	}
	if job.Spec.Template.Annotations[annotationBenchmarkIDKey] != evaluation.Benchmarks[0].ID {
		t.Fatalf("expected pod benchmark_id annotation %q, got %q", evaluation.Benchmarks[0].ID, job.Spec.Template.Annotations[annotationBenchmarkIDKey])
	}
}

func TestBuildInternalModelRefSecretMultiModel(t *testing.T) {
	// Multi-model credential secret: *_api-key keys become refs, *_url keys become the sidecar
	// proxy URL with the original path preserved, ca_cert is excluded (projected directly
	// from the real secret into the adapter).
	data := map[string][]byte{
		"model-1_api-key": []byte("sk-model1"),
		"model-1_url":     []byte("https://api.openai.com/v1"),
		"model-2_api-key": []byte("sk-model2"),
		"model-2_url":     []byte("https://azure.example.com/v1"),
		"judge_url":       []byte("https://my-vllm.example.com/v1"),
		"attacker_url":    []byte("https://attacker.example.com"),
		"ca_cert":         []byte("-----BEGIN CERTIFICATE-----"),
	}
	clientset := fake.NewClientset()
	helper := &KubernetesHelper{clientset: clientset}

	const sidecarURL = "http://localhost:8080"
	secret, err := buildInternalModelRefSecret(context.Background(), "default", "multi-model-ref", data, sidecarURL, nil, helper)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	cases := map[string]string{
		"model-1_api-key": "model-1_api-key:ref",
		"model-2_api-key": "model-2_api-key:ref",
		"model-1_url":     "http://localhost:8080/v1",
		"model-2_url":     "http://localhost:8080/v1",
		"judge_url":       "http://localhost:8080/v1",
		"attacker_url":    "http://localhost:8080",
	}
	for k, want := range cases {
		got := string(secret.Data[k])
		if got != want {
			t.Errorf("key %q: want %q, got %q", k, want, got)
		}
	}
	if _, ok := secret.Data["ca_cert"]; ok {
		t.Error("ca_cert must not appear in the internalModelRef secret")
	}
}

func TestBuildInternalModelRefSecretInvalidURL(t *testing.T) {
	data := map[string][]byte{
		"judge_url": []byte("://bad"),
	}
	helper := &KubernetesHelper{clientset: fake.NewClientset()}
	_, err := buildInternalModelRefSecret(context.Background(), "default", "bad-url-ref", data, "http://localhost:8080", nil, helper)
	if err == nil {
		t.Fatal("expected error for invalid *_url value")
	}
}

func TestBuildInternalModelRefSecretInvalidURLDoesNotLeakSecret(t *testing.T) {
	secretURL := "https://user:secret-value@host%GG/v1"
	data := map[string][]byte{
		"judge_api-key": []byte("token"),
		"judge_url":     []byte(secretURL),
	}
	helper := &KubernetesHelper{clientset: fake.NewClientset()}
	_, err := buildInternalModelRefSecret(context.Background(), "default", "bad-url-ref", data, "http://localhost:8080", nil, helper)
	if err == nil || strings.Contains(err.Error(), "secret-value") || strings.Contains(err.Error(), secretURL) {
		t.Fatalf("malformed Secret URL leaked through error: %v", err)
	}
}

func TestInspectModelSecretPassthroughOnly(t *testing.T) {
	// Passthrough-only secret (ca_cert + unknown key): inspectModelSecret must report
	// hasCredentialKeys=false so no internalModelRef secret is created and no model proxy starts.
	realSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "tls-only-creds", Namespace: "default"},
		Data: map[string][]byte{
			"ca_cert":        []byte("-----BEGIN CERTIFICATE-----"),
			"some-other-key": []byte("value"),
		},
	}
	clientset := fake.NewClientset(realSecret)
	helper := &KubernetesHelper{clientset: clientset}

	info, err := inspectModelSecret(context.Background(), "default", "tls-only-creds", helper)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if info.hasCredentialKeys {
		t.Fatal("expected hasCredentialKeys=false for passthrough-only (ca_cert-only) secret")
	}
}

func TestIsModelCredentialKey(t *testing.T) {
	tests := []struct {
		key  string
		want bool
	}{
		{"api-key", true},
		{"model-1_api-key", true},
		{"model-1_url", true},
		{"kfp_sa_token", true},
		{"svc_sa_token", true},
		{"kfp_token", false},
		{"hf-token", false},
		{"ca_cert", false},
		{"some-other-key", false},
	}
	for _, tt := range tests {
		got := isModelCredentialKey(tt.key)
		if got != tt.want {
			t.Errorf("isModelCredentialKey(%q) = %v, want %v", tt.key, got, tt.want)
		}
	}
}

func TestBuildInternalModelRefSecretWithSATokenSuffix(t *testing.T) {
	// buildInternalModelRefSecret maps *_sa_token keys to <key>:ref regardless of the input
	// value (including empty). The adapter sends "Authorization: Bearer kfp_sa_token:ref";
	// empty-value SA injection is handled by the sidecar model proxy, not this layer.
	data := map[string][]byte{
		"kfp_sa_token": []byte(""), // empty is preserved through ref mapping; sidecar injects SA at runtime
		"kfp_url":      []byte("https://kfp-svc"),
	}
	clientset := fake.NewClientset()
	helper := &KubernetesHelper{clientset: clientset}

	const sidecarURL = "http://localhost:8080"
	secret, err := buildInternalModelRefSecret(context.Background(), "default", "kfp-ref", data, sidecarURL, nil, helper)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got := string(secret.Data["kfp_sa_token"]); got != "kfp_sa_token:ref" {
		t.Errorf("kfp_sa_token: want %q, got %q", "kfp_sa_token:ref", got)
	}
	if got := string(secret.Data["kfp_url"]); got != sidecarURL {
		t.Errorf("kfp_url: want %q, got %q", sidecarURL, got)
	}
}

// TestCreateBenchmarkResourcesPassthroughOnlyModelAuth verifies that when the model credential
// secret contains only ca_cert (SA token auth, no api-key), the sidecar proxy is still started:
// the adapter URL is redirected to the sidecar, the sidecar gets the real secret mount for TLS,
// TestCreateBenchmarkResourcesOpenModelRoutedThroughSidecar verifies that even when no
// model.auth is configured, the adapter URL is redirected to the sidecar and the sidecar

func TestCreateBenchmarkResourcesAddsInitContainerForS3TestData(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)
	evaluation.Benchmarks[0].TestDataRef = &api.TestDataRef{
		S3: &api.S3TestDataRef{
			Bucket:    "bucket-1",
			Key:       "/a/b",
			SecretRef: "s3-secret",
		},
	}

	clientset := fake.NewClientset()
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{
				EvalInitImage: "eval-init-image",
			},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	job := jobs[0]
	initContainer := findContainer(job.Spec.Template.Spec.InitContainers, initContainerName)
	if initContainer == nil {
		t.Fatal("expected test-data init container")
	}
	if len(initContainer.Command) != 1 || initContainer.Command[0] != defaultTestDataInitCmd {
		t.Fatalf("expected init container command %q, got %v", defaultTestDataInitCmd, initContainer.Command)
	}

	var foundBucketEnv, foundKeyEnv bool
	for _, env := range initContainer.Env {
		if env.Name == envTestDataS3BucketName {
			foundBucketEnv = true
			if env.Value != "bucket-1" {
				t.Fatalf("expected bucket env %q, got %q", "bucket-1", env.Value)
			}
		}
		if env.Name == envTestDataS3KeyName {
			foundKeyEnv = true
			if env.Value != "a/b" {
				t.Fatalf("expected key env %q, got %q", "a/b", env.Value)
			}
		}
	}
	if !foundBucketEnv || !foundKeyEnv {
		t.Fatalf("expected bucket/key env vars on init container")
	}

	var foundTestDataVolume, foundSecretVolume bool
	for _, volume := range job.Spec.Template.Spec.Volumes {
		if volume.Name == testDataVolumeName {
			foundTestDataVolume = true
		}
		if volume.Name == testDataSecretVolumeName {
			foundSecretVolume = true
			if volume.Secret == nil || volume.Secret.SecretName != "s3-secret" {
				t.Fatalf("expected secret volume %q with secret %q", testDataSecretVolumeName, "s3-secret")
			}
		}
	}
	if !foundTestDataVolume || !foundSecretVolume {
		t.Fatalf("expected test data and secret volumes to be present")
	}

	var foundInitMounts bool
	for _, mount := range initContainer.VolumeMounts {
		if mount.Name == testDataVolumeName && mount.MountPath == testDataMountPath {
			foundInitMounts = true
		}
	}
	if !foundInitMounts {
		t.Fatalf("expected init container to mount %s", testDataMountPath)
	}

	var foundAdapterMount bool
	for _, mount := range job.Spec.Template.Spec.Containers[0].VolumeMounts {
		if mount.Name == testDataVolumeName && mount.MountPath == testDataMountPath {
			foundAdapterMount = true
		}
	}
	if !foundAdapterMount {
		t.Fatalf("expected adapter container to mount %s", testDataMountPath)
	}
}

func TestCreateBenchmarkResourcesMountsPVCTestData(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)
	evaluation.Benchmarks[0].TestDataRef = &api.TestDataRef{
		PVC: &api.PVCTestDataRef{
			ClaimName: "eval-datasets-pvc",
			SubPath:   "benchmark-a/v1",
		},
	}

	clientset := fake.NewClientset()
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	job := jobs[0]

	// No data-fetch init container expected for PVC-backed jobs (sidecar runs as native init container).
	if findContainer(job.Spec.Template.Spec.InitContainers, initContainerName) != nil {
		t.Fatal("expected no data-fetch init container for PVC test data")
	}

	// PVC volume must be present with correct claimName and readOnly.
	var foundPVCVolume bool
	for _, volume := range job.Spec.Template.Spec.Volumes {
		if volume.Name == testDataVolumeName {
			if volume.PersistentVolumeClaim == nil {
				t.Fatalf("expected PVC volume source for %q", testDataVolumeName)
			}
			if volume.PersistentVolumeClaim.ClaimName != "eval-datasets-pvc" {
				t.Fatalf("expected claimName %q, got %q", "eval-datasets-pvc", volume.PersistentVolumeClaim.ClaimName)
			}
			if !volume.PersistentVolumeClaim.ReadOnly {
				t.Fatal("expected PVC volume to be read-only")
			}
			foundPVCVolume = true
		}
	}
	if !foundPVCVolume {
		t.Fatalf("expected PVC volume %q in pod spec", testDataVolumeName)
	}

	// Adapter container must have read-only mount at /test_data with sub_path.
	var foundAdapterMount bool
	for _, mount := range job.Spec.Template.Spec.Containers[0].VolumeMounts {
		if mount.Name == testDataVolumeName && mount.MountPath == testDataMountPath {
			if !mount.ReadOnly {
				t.Fatal("expected adapter test-data mount to be read-only")
			}
			if mount.SubPath != "benchmark-a/v1" {
				t.Fatalf("expected SubPath %q, got %q", "benchmark-a/v1", mount.SubPath)
			}
			foundAdapterMount = true
		}
	}
	if !foundAdapterMount {
		t.Fatalf("expected adapter container to mount %s", testDataMountPath)
	}
}

func TestCreateBenchmarkResourcesMountsPVCTestDataNoSubPath(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)
	evaluation.Benchmarks[0].TestDataRef = &api.TestDataRef{
		PVC: &api.PVCTestDataRef{
			ClaimName: "my-pvc",
		},
	}

	clientset := fake.NewClientset()
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
	job := jobs[0]

	if findContainer(job.Spec.Template.Spec.InitContainers, initContainerName) != nil {
		t.Fatal("expected no data-fetch init container for PVC test data")
	}

	for _, mount := range job.Spec.Template.Spec.Containers[0].VolumeMounts {
		if mount.Name == testDataVolumeName {
			if mount.SubPath != "" {
				t.Fatalf("expected empty SubPath when not set, got %q", mount.SubPath)
			}
			return
		}
	}
	t.Fatalf("expected adapter container to mount %s", testDataMountPath)
}

func TestCreateBenchmarkResourcesDeletesConfigMapOnJobFailure(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)

	clientset := fake.NewClientset()
	clientset.PrependReactor("create", "jobs", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, fmt.Errorf("job create failed")
	})

	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{
				EvalInitImage: "eval-init-image",
			},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err == nil {
		t.Fatalf("expected error, got nil")
	}

	configMaps := listConfigMapsByJobID(t, clientset, evaluation.Resource.ID)
	if len(configMaps) != 0 {
		t.Fatalf("expected configmap to be deleted, got %d", len(configMaps))
	}
	policies, listErr := clientset.NetworkingV1().NetworkPolicies("default").List(context.Background(), metav1.ListOptions{})
	if listErr != nil {
		t.Fatalf("list NetworkPolicies: %v", listErr)
	}
	if len(policies.Items) != 1 || len(policies.Items[0].OwnerReferences) != 1 || policies.Items[0].OwnerReferences[0].Kind != "ConfigMap" {
		t.Fatalf("expected orphan-safe policy ownership by the deleted ConfigMap for garbage collection, got %#v", policies.Items)
	}
}

func TestCreateBenchmarkResourcesAppliesHardwareProfile(t *testing.T) {
	t.Setenv(hardwareProfilesNamespaceEnv, "default")
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)
	evaluation.Benchmarks[0].HardwareConfig = &api.BenchmarkHardwareConfig{
		HardwareProfileName: "cpu-profile",
	}

	profile := testHardwareProfileUnstructured("default", "cpu-profile")
	profile.Object["spec"] = map[string]any{
		"identifiers": []any{
			map[string]any{
				"identifier":   "cpu",
				"resourceType": "CPU",
				"defaultCount": int64(4),
				"maxCount":     int64(8),
			},
			map[string]any{
				"identifier":   "memory",
				"resourceType": "Memory",
				"defaultCount": "2Gi",
				"maxCount":     "4Gi",
			},
		},
	}

	clientset := fake.NewClientset()
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{
			clientset:     clientset,
			dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme(), profile),
		},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err != nil {
		t.Fatalf("createBenchmarkResources returned error: %v", err)
	}

	jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	adapter, err := adapterContainerFromJob(&jobs[0])
	if err != nil {
		t.Fatalf("adapter container: %v", err)
	}
	if cpu := adapter.Resources.Requests.Cpu().String(); cpu != "4" {
		t.Fatalf("cpu request = %q, want 4", cpu)
	}
	if memory := adapter.Resources.Requests.Memory().String(); memory != "2Gi" {
		t.Fatalf("memory request = %q, want 2Gi", memory)
	}
	if cpuLimit := adapter.Resources.Limits.Cpu().String(); cpuLimit != "8" {
		t.Fatalf("cpu limit = %q, want 8", cpuLimit)
	}
	if memoryLimit := adapter.Resources.Limits.Memory().String(); memoryLimit != "4Gi" {
		t.Fatalf("memory limit = %q, want 4Gi", memoryLimit)
	}
}

func TestCreateBenchmarkResourcesAppliesDirectHardwareConfig(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)
	evaluation.Benchmarks[0].HardwareConfig = &api.BenchmarkHardwareConfig{
		CPU:    &api.HardwareResourceQuantity{Request: "1", Limit: "2"},
		Memory: &api.HardwareResourceQuantity{Request: "1Gi", Limit: "2Gi"},
		GPU:    &api.HardwareGPUConfig{Name: "nvidia.com/gpu", Count: 1},
		Queue:  &api.QueueConfig{Kind: "kueue", Name: "my-queue"},
	}

	clientset := fake.NewClientset()
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{
			clientset:     clientset,
			dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme()),
		},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err != nil {
		t.Fatalf("createBenchmarkResources returned error: %v", err)
	}

	jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	adapter, err := adapterContainerFromJob(&jobs[0])
	if err != nil {
		t.Fatalf("adapter container: %v", err)
	}
	if cpu := adapter.Resources.Requests.Cpu().String(); cpu != "1" {
		t.Fatalf("cpu request = %q, want 1", cpu)
	}
	if memory := adapter.Resources.Requests.Memory().String(); memory != "1Gi" {
		t.Fatalf("memory request = %q, want 1Gi", memory)
	}
	if cpuLimit := adapter.Resources.Limits.Cpu().String(); cpuLimit != "2" {
		t.Fatalf("cpu limit = %q, want 2", cpuLimit)
	}
	if memoryLimit := adapter.Resources.Limits.Memory().String(); memoryLimit != "2Gi" {
		t.Fatalf("memory limit = %q, want 2Gi", memoryLimit)
	}
	gpuQty := adapter.Resources.Requests["nvidia.com/gpu"]
	if gpuQty.IsZero() || gpuQty.Value() != 1 {
		t.Fatalf("gpu request = %s, want 1", gpuQty.String())
	}
	if jobs[0].Labels[labelKueueQueueNameKey] != "my-queue" {
		t.Fatalf("kueue queue label = %q, want my-queue", jobs[0].Labels[labelKueueQueueNameKey])
	}
}

func TestCreateBenchmarkResourcesHardwareProfileNotFound(t *testing.T) {
	t.Setenv(hardwareProfilesNamespaceEnv, "default")
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)
	evaluation.Benchmarks[0].HardwareConfig = &api.BenchmarkHardwareConfig{
		HardwareProfileName: "missing-profile",
	}

	clientset := fake.NewClientset()
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{
			clientset:     clientset,
			dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme()),
		},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err == nil {
		t.Fatal("expected error when hardware profile is missing")
	}
	if !strings.Contains(err.Error(), "fetch hardware profile") {
		t.Fatalf("expected fetch hardware profile error, got: %v", err)
	}
}

func TestCreateBenchmarkResourcesInvalidHardwareProfileSpec(t *testing.T) {
	t.Setenv(hardwareProfilesNamespaceEnv, "default")
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)
	evaluation.Benchmarks[0].HardwareConfig = &api.BenchmarkHardwareConfig{
		HardwareProfileName: "bad-profile",
	}

	profile := testHardwareProfileUnstructured("default", "bad-profile")
	profile.Object["spec"] = map[string]any{
		"identifiers": []any{
			map[string]any{
				"identifier":   "nvidia.com/gpu",
				"resourceType": "Accelerator",
				"defaultCount": "not-a-number",
			},
		},
	}

	clientset := fake.NewClientset()
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{
			clientset:     clientset,
			dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme(), profile),
		},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err == nil {
		t.Fatal("expected error when hardware profile spec is invalid")
	}
	if !strings.Contains(err.Error(), "parse hardware profile") {
		t.Fatalf("expected parse hardware profile error, got: %v", err)
	}
}

func TestCreateBenchmarkResourcesIgnoresEmptyHardwareProfileName(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)
	evaluation.Benchmarks[0].HardwareConfig = &api.BenchmarkHardwareConfig{
		HardwareProfileName: "   ",
	}

	clientset := fake.NewClientset()
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{
			clientset:     clientset,
			dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme()),
		},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	if err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage); err != nil {
		t.Fatalf("createBenchmarkResources returned error: %v", err)
	}
}

func TestCreateBenchmarkResourcesRequiresHardwareProfilesNamespace(t *testing.T) {
	t.Setenv(hardwareProfilesNamespaceEnv, "")
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)
	evaluation.Benchmarks[0].HardwareConfig = &api.BenchmarkHardwareConfig{
		HardwareProfileName: "cpu-profile",
	}

	clientset := fake.NewClientset()
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{
			clientset:     clientset,
			dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme()),
		},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err == nil {
		t.Fatal("expected error when hardware profiles namespace env is unset")
	}
	if !strings.Contains(err.Error(), hardwareProfilesNamespaceEnv) && !strings.Contains(err.Error(), "not set") {
		t.Fatalf("expected namespace configuration error, got: %v", err)
	}
}

func TestCreateBenchmarkResourcesAppliesNodeAndQueueScheduling(t *testing.T) {
	t.Setenv(hardwareProfilesNamespaceEnv, "default")
	providerID := "provider-1"

	t.Run("node scheduling", func(t *testing.T) {
		evaluation := sampleEvaluation(providerID)
		evaluation.Benchmarks[0].HardwareConfig = &api.BenchmarkHardwareConfig{
			HardwareProfileName: "node-profile",
		}
		profile := testHardwareProfileUnstructured("default", "node-profile")
		profile.Object["spec"] = map[string]any{
			"scheduling": map[string]any{
				"type": "Node",
				"node": map[string]any{
					"nodeSelector": map[string]any{"node.kubernetes.io/instance-type": "g6.12xlarge"},
					"tolerations": []any{
						map[string]any{
							"key":      "nvidia.com/gpu",
							"operator": "Exists",
							"effect":   "NoSchedule",
						},
					},
				},
			},
		}
		clientset := fake.NewClientset()
		runtime := &K8sRuntime{
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			helper: &KubernetesHelper{
				clientset:     clientset,
				dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme(), profile),
			},
			serviceConfig: &config.Config{
				Sidecar: testSidecarConfig(),
				Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
			},
		}
		storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
		if err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage); err != nil {
			t.Fatalf("createBenchmarkResources: %v", err)
		}
		jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
		if len(jobs) != 1 {
			t.Fatalf("expected 1 job, got %d", len(jobs))
		}
		podSpec := jobs[0].Spec.Template.Spec
		if podSpec.NodeSelector["node.kubernetes.io/instance-type"] != "g6.12xlarge" {
			t.Fatalf("nodeSelector = %v", podSpec.NodeSelector)
		}
		if len(podSpec.Tolerations) != 1 || podSpec.Tolerations[0].Key != "nvidia.com/gpu" {
			t.Fatalf("tolerations = %+v", podSpec.Tolerations)
		}
	})

	t.Run("queue scheduling", func(t *testing.T) {
		evaluation := sampleEvaluation(providerID)
		evaluation.Benchmarks[0].HardwareConfig = &api.BenchmarkHardwareConfig{
			HardwareProfileName: "queue-profile",
		}
		profile := testHardwareProfileUnstructured("default", "queue-profile")
		profile.Object["spec"] = map[string]any{
			"scheduling": map[string]any{
				"type": "Queue",
				"kueue": map[string]any{
					"localQueueName": "gpu-queue",
					"priorityClass":  "high-priority",
				},
			},
		}
		clientset := fake.NewClientset()
		runtime := &K8sRuntime{
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			helper: &KubernetesHelper{
				clientset:     clientset,
				dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme(), profile),
			},
			serviceConfig: &config.Config{
				Sidecar: testSidecarConfig(),
				Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
			},
		}
		storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
		if err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage); err != nil {
			t.Fatalf("createBenchmarkResources: %v", err)
		}
		jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
		if len(jobs) != 1 {
			t.Fatalf("expected 1 job, got %d", len(jobs))
		}
		labels := jobs[0].Labels
		if labels[labelKueueQueueNameKey] != "gpu-queue" {
			t.Fatalf("queue label = %q", labels[labelKueueQueueNameKey])
		}
		if labels[labelKueuePriorityClassKey] != "high-priority" {
			t.Fatalf("priority label = %q", labels[labelKueuePriorityClassKey])
		}
		if jobs[0].Spec.Template.Spec.PriorityClassName != "high-priority" {
			t.Fatalf("PriorityClassName = %q", jobs[0].Spec.Template.Spec.PriorityClassName)
		}
		if len(jobs[0].Spec.Template.Spec.NodeSelector) != 0 {
			t.Fatalf("expected empty nodeSelector for queue profile, got %v", jobs[0].Spec.Template.Spec.NodeSelector)
		}
	})

	t.Run("hardware_config queue when no hardware profile queue", func(t *testing.T) {
		evaluation := sampleEvaluation(providerID)
		evaluation.Benchmarks[0].HardwareConfig = &api.BenchmarkHardwareConfig{
			Queue: &api.QueueConfig{Kind: "kueue", Name: "eval-local-queue"},
		}
		clientset := fake.NewClientset()
		runtime := &K8sRuntime{
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			helper: &KubernetesHelper{
				clientset:     clientset,
				dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme()),
			},
			serviceConfig: &config.Config{
				Sidecar: testSidecarConfig(),
				Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
			},
		}
		storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
		if err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage); err != nil {
			t.Fatalf("createBenchmarkResources: %v", err)
		}
		jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
		if len(jobs) != 1 {
			t.Fatalf("expected 1 job, got %d", len(jobs))
		}
		if jobs[0].Labels[labelKueueQueueNameKey] != "eval-local-queue" {
			t.Fatalf("queue label = %q", jobs[0].Labels[labelKueueQueueNameKey])
		}
	})

	t.Run("hardware profile queue wins over hardware_config queue", func(t *testing.T) {
		evaluation := sampleEvaluation(providerID)
		evaluation.Benchmarks[0].HardwareConfig = &api.BenchmarkHardwareConfig{
			HardwareProfileName: "queue-profile",
		}
		profile := testHardwareProfileUnstructured("default", "queue-profile")
		profile.Object["spec"] = map[string]any{
			"scheduling": map[string]any{
				"type": "Queue",
				"kueue": map[string]any{
					"localQueueName": "profile-queue",
				},
			},
		}
		clientset := fake.NewClientset()
		runtime := &K8sRuntime{
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			helper: &KubernetesHelper{
				clientset:     clientset,
				dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme(), profile),
			},
			serviceConfig: &config.Config{
				Sidecar: testSidecarConfig(),
				Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
			},
		}
		storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
		if err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage); err != nil {
			t.Fatalf("createBenchmarkResources: %v", err)
		}
		jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
		if len(jobs) != 1 {
			t.Fatalf("expected 1 job, got %d", len(jobs))
		}
		if jobs[0].Labels[labelKueueQueueNameKey] != "profile-queue" {
			t.Fatalf("queue label = %q, want profile-queue", jobs[0].Labels[labelKueueQueueNameKey])
		}
	})

	t.Run("evaluation queue when no hardware_config", func(t *testing.T) {
		evaluation := sampleEvaluation(providerID)
		evaluation.Queue = &api.QueueConfig{Kind: "kueue", Name: "eval-local-queue"}
		clientset := fake.NewClientset()
		runtime := &K8sRuntime{
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			helper: &KubernetesHelper{
				clientset:     clientset,
				dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme()),
			},
			serviceConfig: &config.Config{
				Sidecar: testSidecarConfig(),
				Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
			},
		}
		storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
		if err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage); err != nil {
			t.Fatalf("createBenchmarkResources: %v", err)
		}
		jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
		if len(jobs) != 1 {
			t.Fatalf("expected 1 job, got %d", len(jobs))
		}
		if jobs[0].Labels[labelKueueQueueNameKey] != "eval-local-queue" {
			t.Fatalf("queue label = %q", jobs[0].Labels[labelKueueQueueNameKey])
		}
	})

	t.Run("evaluation hardware_config fallback when benchmark has none", func(t *testing.T) {
		evaluation := sampleEvaluation(providerID)
		evaluation.HardwareConfig = &api.BenchmarkHardwareConfig{
			Queue: &api.QueueConfig{Kind: "kueue", Name: "fallback-queue"},
			CPU:   &api.HardwareResourceQuantity{Request: "1", Limit: "2"},
		}
		evaluation.Queue = &api.QueueConfig{Kind: "kueue", Name: "legacy-queue"}
		clientset := fake.NewClientset()
		runtime := &K8sRuntime{
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			helper: &KubernetesHelper{
				clientset:     clientset,
				dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme()),
			},
			serviceConfig: &config.Config{
				Sidecar: testSidecarConfig(),
				Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
			},
		}
		storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
		if err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage); err != nil {
			t.Fatalf("createBenchmarkResources: %v", err)
		}
		jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
		if len(jobs) != 1 {
			t.Fatalf("expected 1 job, got %d", len(jobs))
		}
		if jobs[0].Labels[labelKueueQueueNameKey] != "fallback-queue" {
			t.Fatalf("queue label = %q, want fallback-queue", jobs[0].Labels[labelKueueQueueNameKey])
		}
		adapter, err := adapterContainerFromJob(&jobs[0])
		if err != nil {
			t.Fatalf("adapter container: %v", err)
		}
		if cpu := adapter.Resources.Requests.Cpu().String(); cpu != "1" {
			t.Fatalf("cpu request = %q, want 1", cpu)
		}
	})

	t.Run("benchmark hardware_config wins over evaluation hardware_config and queue", func(t *testing.T) {
		evaluation := sampleEvaluation(providerID)
		evaluation.Benchmarks[0].HardwareConfig = &api.BenchmarkHardwareConfig{
			Queue: &api.QueueConfig{Kind: "kueue", Name: "bench-queue"},
		}
		evaluation.HardwareConfig = &api.BenchmarkHardwareConfig{
			Queue: &api.QueueConfig{Kind: "kueue", Name: "fallback-queue"},
		}
		evaluation.Queue = &api.QueueConfig{Kind: "kueue", Name: "legacy-queue"}
		clientset := fake.NewClientset()
		runtime := &K8sRuntime{
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			helper: &KubernetesHelper{
				clientset:     clientset,
				dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme()),
			},
			serviceConfig: &config.Config{
				Sidecar: testSidecarConfig(),
				Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
			},
		}
		storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
		if err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage); err != nil {
			t.Fatalf("createBenchmarkResources: %v", err)
		}
		jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
		if len(jobs) != 1 {
			t.Fatalf("expected 1 job, got %d", len(jobs))
		}
		if jobs[0].Labels[labelKueueQueueNameKey] != "bench-queue" {
			t.Fatalf("queue label = %q, want bench-queue", jobs[0].Labels[labelKueueQueueNameKey])
		}
	})

	t.Run("hardware profile queue wins over evaluation queue", func(t *testing.T) {
		evaluation := sampleEvaluation(providerID)
		evaluation.Queue = &api.QueueConfig{Kind: "kueue", Name: "eval-local-queue"}
		evaluation.Benchmarks[0].HardwareConfig = &api.BenchmarkHardwareConfig{
			HardwareProfileName: "queue-profile",
		}
		profile := testHardwareProfileUnstructured("default", "queue-profile")
		profile.Object["spec"] = map[string]any{
			"scheduling": map[string]any{
				"type": "Queue",
				"kueue": map[string]any{
					"localQueueName": "profile-queue",
				},
			},
		}
		clientset := fake.NewClientset()
		runtime := &K8sRuntime{
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			helper: &KubernetesHelper{
				clientset:     clientset,
				dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme(), profile),
			},
			serviceConfig: &config.Config{
				Sidecar: testSidecarConfig(),
				Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
			},
		}
		storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
		if err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage); err != nil {
			t.Fatalf("createBenchmarkResources: %v", err)
		}
		jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
		if len(jobs) != 1 {
			t.Fatalf("expected 1 job, got %d", len(jobs))
		}
		if jobs[0].Labels[labelKueueQueueNameKey] != "profile-queue" {
			t.Fatalf("queue label = %q, want profile-queue", jobs[0].Labels[labelKueueQueueNameKey])
		}
	})
}

func adapterContainerFromJob(job *batchv1.Job) (*corev1.Container, error) {
	for i := range job.Spec.Template.Spec.Containers {
		if job.Spec.Template.Spec.Containers[i].Name == adapterContainerName {
			return &job.Spec.Template.Spec.Containers[i], nil
		}
	}
	return nil, fmt.Errorf("adapter container not found in job %s", job.Name)
}

func TestRunEvaluationJobMarksBenchmarkFailedOnCreateError(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)

	clientset := fake.NewSimpleClientset()
	clientset.PrependReactor("create", "configmaps", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, fmt.Errorf("configmap create failed")
	})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	runtime := &K8sRuntime{
		logger: logger,
		helper: &KubernetesHelper{clientset: clientset},
		ctx:    context.Background(),
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{
				EvalInitImage: "eval-init-image",
			},
		},
	}

	statusCh := make(chan *api.StatusEvent, 1)
	storage := &fakeStorage{logger: logger, ctx: context.Background(), runStatusChan: statusCh, providerConfigs: sampleProviders(providerID)}
	var store abstractions.Storage = storage

	benchmarks, err := handlers.GetJobBenchmarks(evaluation, nil)
	if err != nil {
		t.Fatalf("RunEvaluationJob failed to resolve benchmarks: %v", err)
	}

	if err := runtime.RunEvaluationJob(evaluation, benchmarks, store); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	select {
	case runStatus := <-statusCh:
		if runStatus == nil {
			t.Fatalf("expected run status, got nil")
		}
		if runStatus.BenchmarkStatusEvent.Status != api.StateFailed {
			t.Fatalf("expected status failed, got %s", runStatus.BenchmarkStatusEvent.Status)
		}
		if runStatus.BenchmarkStatusEvent.ID != evaluation.Benchmarks[0].ID {
			t.Fatalf("expected benchmark ID %q, got %q", evaluation.Benchmarks[0].ID, runStatus.BenchmarkStatusEvent.ID)
		}
		if runStatus.BenchmarkStatusEvent.ProviderID != evaluation.Benchmarks[0].ProviderID {
			t.Fatalf("expected provider ID %q, got %q", evaluation.Benchmarks[0].ProviderID, runStatus.BenchmarkStatusEvent.ProviderID)
		}
		if runStatus.BenchmarkStatusEvent.ErrorMessage == nil {
			t.Fatal("expected error message on failed benchmark status")
		}
		if runStatus.BenchmarkStatusEvent.ErrorMessage.MessageOrigin != api.MessageOriginServer {
			t.Fatalf("expected server error origin, got %q", runStatus.BenchmarkStatusEvent.ErrorMessage.MessageOrigin)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("expected UpdateEvaluationJob to be called")
	}
}

func TestValidateGenerationModelSecretIsScopedToTenant(t *testing.T) {
	const secretName = "generator-auth"
	client := fake.NewSimpleClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: "tenant-a"},
	})
	runtime := &K8sRuntime{helper: &KubernetesHelper{clientset: client}}
	ctx := context.Background()
	if err := runtime.ValidateModelSecret(ctx, "tenant-a", secretName); err != nil {
		t.Fatalf("valid tenant secret: %v", err)
	}
	if err := runtime.ValidateModelSecret(ctx, "tenant-b", secretName); !apierrors.IsNotFound(err) {
		t.Fatalf("expected a tenant-scoped not-found error, got %v", err)
	}
	if err := runtime.ValidateModelSecret(ctx, "", secretName); err == nil {
		t.Fatal("accepted an empty Secret namespace")
	}
	if err := (&K8sRuntime{}).ValidateModelSecret(ctx, "tenant-a", secretName); err == nil {
		t.Fatal("accepted a Secret reference with no Kubernetes client")
	}
}

func TestValidateGenerationModelSecretClassifiesLookupErrors(t *testing.T) {
	const secretName = "generator-auth"
	const tenant = "tenant-a"
	const privateDetail = "private Kubernetes details"
	resource := schema.GroupResource{Resource: "secrets"}
	for _, tc := range []struct {
		name   string
		cause  error
		code   *messages.MessageCode
		status int
	}{
		{"missing", apierrors.NewNotFound(resource, secretName), messages.RequestValidationFailed, 400},
		{"invalid", apierrors.NewBadRequest(privateDetail), messages.RequestValidationFailed, 400},
		{"forbidden", apierrors.NewForbidden(resource, secretName, errors.New(privateDetail)), messages.GenerationModelSecretAccessDenied, 503},
		{"transient", apierrors.NewServiceUnavailable(privateDetail), messages.GenerationModelSecretLookupUnavailable, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewSimpleClientset()
			client.PrependReactor("get", "secrets", func(k8stesting.Action) (bool, k8sruntime.Object, error) {
				return true, nil, tc.cause
			})
			runtime := &K8sRuntime{helper: &KubernetesHelper{clientset: client}}
			err := runtime.ValidateModelSecret(context.Background(), tenant, secretName)
			var serviceErr *serviceerrors.ServiceError
			if !errors.As(err, &serviceErr) || serviceErr.MessageCode() != tc.code ||
				serviceErr.MessageCode().GetStatusCode() != tc.status || !errors.Is(err, tc.cause) {
				t.Fatalf("lookup error = %v, want code %s, status %d, and original cause", err, tc.code.GetCode(), tc.status)
			}
			for _, value := range []string{secretName, tenant, privateDetail} {
				if strings.Contains(err.Error(), value) {
					t.Fatalf("lookup error exposes %q: %v", value, err)
				}
			}
		})
	}
}

func TestCreateGenerationJobUsesOnlyOriginalModelSecret(t *testing.T) {
	for _, key := range []string{"api-key", "ca_cert"} {
		t.Run(key, func(t *testing.T) {
			testGenerationJobModelSecret(t, key)
		})
	}
}

func testGenerationJobModelSecret(t *testing.T, secretKey string) {
	t.Helper()
	const tenant = "tenant-a"
	const secretName = "generator-auth"
	const goal = "Assess safe tool use"
	budget := loop.DefaultPresets()[loop.EffortStandard]
	settings := guardrailstest.Settings()
	evaluation, err := generation.NewJob("generation-job", tenant, "user-a", api.CollectionGenerationRequest{
		EvaluationGoal: goal,
		Model: api.ModelRef{
			URL: "http://model.example/v1", Name: "generator",
			Auth: &api.ModelAuth{SecretRef: secretName},
		},
	}, "runner:v1", budget, "", 24*time.Hour, time.Now().UTC(), &generation.GuardrailSnapshot{Mode: guardrails.Required, PolicyVersion: settings.Policy.Version})
	if err != nil {
		t.Fatal(err)
	}
	client := fake.NewSimpleClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: tenant},
		Data:       map[string][]byte{secretKey: []byte("fixture-key")},
	})
	var logs strings.Builder
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(&logs, nil)),
		helper: &KubernetesHelper{clientset: client},
		serviceConfig: &config.Config{Sidecar: testSidecarConfig(), Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
			Generation: &config.GenerationConfig{Guardrails: settings}},
	}
	ctx := context.Background()
	storage := &fakeStorage{evaluationJob: evaluation}
	if err := runtime.createBenchmarkResources(ctx, runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage); err != nil {
		t.Fatalf("create generation job: %v", err)
	}
	secrets, err := client.CoreV1().Secrets(tenant).List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(secrets.Items) != 1 || secrets.Items[0].Name != secretName || len(secrets.Items[0].OwnerReferences) != 0 {
		t.Fatal("generation should leave only the caller's Secret, with no Job owner")
	}
	jobs, err := client.BatchV1().Jobs(tenant).List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs.Items) != 1 || jobs.Items[0].Spec.TTLSecondsAfterFinished == nil {
		t.Fatalf("expected one generation Job with TTL, got %d Jobs", len(jobs.Items))
	}
	spec := jobs.Items[0].Spec.Template.Spec
	sidecar := findContainer(spec.InitContainers, sidecarContainerName)
	if sidecar == nil || findVolumeMount(sidecar.VolumeMounts, modelAuthVolumeName) == nil {
		t.Fatal("generation sidecar must retain the model Secret mount")
	}
	guardrailMount := findVolumeMount(sidecar.VolumeMounts, guardrailCredentialsVolumeName)
	if guardrailMount == nil || !guardrailMount.ReadOnly || guardrailMount.MountPath != guardrailsMountDir {
		t.Fatal("guardrail credential projection missing from generation sidecar")
	}
	var projection *corev1.ProjectedVolumeSource
	for _, volume := range spec.Volumes {
		if volume.Name == guardrailCredentialsVolumeName {
			projection = volume.Projected
		}
	}
	if projection == nil || len(projection.Sources) != 2 {
		t.Fatal("guardrail projected sources missing")
	}
	token, ca := projection.Sources[0].ServiceAccountToken, projection.Sources[1].ConfigMap
	if token == nil || token.Audience != settings.Endpoint || token.Path != guardrailJWTFileName || token.ExpirationSeconds == nil || *token.ExpirationSeconds != 600 ||
		ca == nil || ca.Name != settings.CAConfigMap || ca.Optional == nil || !*ca.Optional {
		t.Fatal("guardrail trust projection does not use the dedicated audience and CA")
	}
	worker := spec.Containers[0]
	if findVolumeMount(worker.VolumeMounts, guardrailCredentialsVolumeName) != nil {
		t.Fatal("generation worker has access to the guardrail credential")
	}
	if findVolumeMount(worker.VolumeMounts, modelAuthVolumeName) != nil || findVolumeMount(worker.VolumeMounts, modelInternalAuthVolumeName) != nil {
		t.Fatal("generation worker must not mount any model Secret")
	}
	configMaps, err := client.CoreV1().ConfigMaps(tenant).List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(configMaps.Items) != 1 {
		t.Fatalf("expected one job ConfigMap, got %d", len(configMaps.Items))
	}
	if !strings.Contains(logs.String(), "kind=ConfigMap name="+configMaps.Items[0].Name+" namespace="+tenant) ||
		strings.Contains(logs.String(), goal) {
		t.Fatal("ConfigMap log must identify the resource without logging the generation goal")
	}
	data := configMaps.Items[0].Data[sidecarConfigFileName]
	var sidecarConfig config.SidecarConfig
	if err := json.Unmarshal([]byte(data), &sidecarConfig); err != nil {
		t.Fatal(err)
	}
	if sidecarConfig.Guardrails == nil || sidecarConfig.Guardrails.Endpoint != settings.Endpoint || sidecarConfig.Guardrails.Policy != settings.Policy ||
		sidecarConfig.Guardrails.TokenPath != guardrailsMountDir+"/"+guardrailJWTFileName ||
		strings.Contains(configMaps.Items[0].Data[jobSpecFileName], settings.Endpoint) {
		t.Fatal("guardrail endpoint and policy should be scoped to sidecar settings")
	}
	if sidecarConfig.Model == nil || sidecarConfig.Model.UseDefaultAPIKey != (secretKey == "api-key") ||
		sidecarConfig.Model.AuthSecretMountPath != modelAuthMountPath || strings.Contains(data, "fixture-key") {
		t.Fatal("generation sidecar config must select the mounted api-key without embedding its value")
	}
}

func TestRunGenerationJobReportsStructuredFailureOnCreateError(t *testing.T) {
	budget, err := loop.DefaultPresets().Resolve(loop.EffortStandard, loop.DefaultHardLimits())
	if err != nil {
		t.Fatal(err)
	}
	job, err := generation.NewJob("generation-job", "tenant-a", "user-a", api.CollectionGenerationRequest{
		EvaluationGoal: "Assess safe tool use",
		Model:          api.ModelRef{URL: "http://model.example/v1", Name: "generator"},
	}, "runner:v1", budget, "", 24*time.Hour, time.Now().UTC(), nil)
	if err != nil {
		t.Fatal(err)
	}
	clientset := fake.NewSimpleClientset()
	clientset.PrependReactor("create", "configmaps", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, fmt.Errorf("configmap create failed")
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	runtime := &K8sRuntime{
		logger: logger,
		helper: &KubernetesHelper{clientset: clientset},
		ctx:    context.Background(),
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
		},
	}
	statusCh := make(chan *api.StatusEvent, 1)
	storage := &fakeStorage{logger: logger, ctx: context.Background(), runStatusChan: statusCh, evaluationJob: job}
	benchmarks, err := handlers.GetJobBenchmarks(job, nil)
	if err != nil {
		t.Fatalf("GetJobBenchmarks(): %v", err)
	}
	if err := runtime.RunEvaluationJob(job, benchmarks, storage); err != nil {
		t.Fatalf("RunEvaluationJob(): %v", err)
	}
	select {
	case event := <-statusCh:
		status := event.BenchmarkStatusEvent
		if status == nil || status.Status != api.StateFailed || status.ProviderID != generation.ProviderID || status.ID != generation.BenchmarkID {
			t.Fatalf("generation create failure event = %+v", event)
		}
		failure, err := generation.FailureFromAdditionalInfo(status.AdditionalInfo)
		if err != nil || failure.Code != "launch_failed" || status.ErrorMessage == nil || status.ErrorMessage.MessageOrigin != api.MessageOriginServer {
			t.Fatalf("generation launch failure is not structured and safe: status=%+v failure=%+v err=%v", status, failure, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for generation launch-failure event")
	}
}

func TestRunEvaluationJobHandlesUpdateFailure(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)

	clientset := fake.NewSimpleClientset()
	clientset.PrependReactor("create", "configmaps", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, fmt.Errorf("configmap create failed")
	})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	runtime := &K8sRuntime{
		logger: logger,
		helper: &KubernetesHelper{clientset: clientset},
		ctx:    context.Background(),
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{
				EvalInitImage: "eval-init-image",
			},
		},
	}

	statusCh := make(chan *api.StatusEvent, 1)
	storage := &fakeStorage{
		logger:          logger,
		ctx:             context.Background(),
		runStatusChan:   statusCh,
		updateErr:       fmt.Errorf("update failed"),
		providerConfigs: sampleProviders(providerID),
	}
	var store abstractions.Storage = storage

	benchmarks, err := handlers.GetJobBenchmarks(evaluation, nil)
	if err != nil {
		t.Fatalf("RunEvaluationJob failed to resolve benchmarks: %v", err)
	}

	if err := runtime.RunEvaluationJob(evaluation, benchmarks, store); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	select {
	case runStatus := <-statusCh:
		if runStatus == nil {
			t.Fatalf("expected run status, got nil")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("expected UpdateEvaluationJob to be called")
	}
}

func sampleEvaluation(providerID string) *api.EvaluationJobResource {
	return &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-1"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model.example",
				Name: "model-1",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref: api.Ref{ID: "bench-1"},
					Parameters: map[string]any{
						"foo":          "bar",
						"num_examples": 5,
					},
					ProviderID: providerID,
				},
			},
			Experiment: &api.ExperimentConfig{
				Name: "exp-1",
			},
		},
	}
}

// TestCreateBenchmarkResourcesDeletesOrphanedJobWhenConfigMapDeletedMidCreation verifies
// that when SetConfigMapOwner fails with NotFound (the ConfigMap was hard-deleted by a
// concurrent DELETE request between Job creation and owner-reference setup), the orphaned
// K8s Job is cleaned up so it cannot remain stuck in a permanent FailedMount loop.
func TestCreateBenchmarkResourcesDeletesOrphanedJobWhenConfigMapDeletedMidCreation(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)

	clientset := fake.NewClientset()
	// Simulate the race: ConfigMap GET inside SetConfigMapOwner returns NotFound,
	// as if the ConfigMap was deleted by a concurrent hard_delete after Job creation.
	clientset.PrependReactor("get", "configmaps", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "configmaps"}, action.(k8stesting.GetAction).GetName())
	})

	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{
				EvalInitImage: "eval-init-image",
			},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	// The orphaned K8s Job must be deleted to prevent it getting stuck in FailedMount.
	jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
	if len(jobs) != 0 {
		t.Fatalf("expected orphaned job to be deleted, got %d job(s)", len(jobs))
	}
}

func TestCreateBenchmarkResourcesReturnsErrorWhenOrphanedJobDeletionFails(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)

	clientset := fake.NewClientset()
	clientset.PrependReactor("get", "configmaps", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "configmaps"}, action.(k8stesting.GetAction).GetName())
	})
	clientset.PrependReactor("delete", "jobs", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, fmt.Errorf("job delete failed")
	})

	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{
				EvalInitImage: "eval-init-image",
			},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err == nil {
		t.Fatal("expected error when orphaned job deletion fails, got nil")
	}
}

func TestDeleteEvaluationJobResourcesDeletesRefSecrets(t *testing.T) {
	evaluation := sampleEvaluation("provider-1")
	jobID := evaluation.Resource.ID
	namespace := "default"
	labelKey := labelJobIDKey
	labelVal := sanitizeLabelValue(jobID)

	// Pre-create a Job, ConfigMap, and ref Secret all carrying the job-ID label,
	// as they would exist after a successful createBenchmarkResources call.
	clientset := fake.NewClientset(
		&batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "eval-job-1",
				Namespace: namespace,
				Labels:    map[string]string{labelKey: labelVal},
			},
		},
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "eval-cm-1",
				Namespace: namespace,
				Labels:    map[string]string{labelKey: labelVal},
			},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "eval-ref-secret-1",
				Namespace: namespace,
				Labels:    map[string]string{labelKey: labelVal},
			},
		},
	)

	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		ctx:    context.Background(),
	}

	err := runtime.DeleteEvaluationJobResources(evaluation)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	secrets, listErr := clientset.CoreV1().Secrets(namespace).List(context.Background(), metav1.ListOptions{
		LabelSelector: fmt.Sprintf("%s=%s", labelKey, labelVal),
	})
	if listErr != nil {
		t.Fatalf("failed to list secrets: %v", listErr)
	}
	if len(secrets.Items) != 0 {
		t.Fatalf("expected ref secret to be deleted, got %d secret(s)", len(secrets.Items))
	}
	// DELETE must not sweep ConfigMaps: an empty/gone Job list cannot prove another
	// replica has stopped creating against a ConfigMap-owned NetworkPolicy.
	if got := listConfigMapsByJobID(t, clientset, jobID); len(got) != 1 {
		t.Fatalf("expected ConfigMap left for Job GC / creator rollback, got %d", len(got))
	}
}

// TestDeleteEvaluationJobResourcesLeavesOrphanConfigMapsWithoutJob covers partial-create
// leftovers: DELETE must not remove ConfigMaps that have no Job owner yet. Empty Job
// lists are insufficient to prove creation has stopped on another replica.
func TestDeleteEvaluationJobResourcesLeavesOrphanConfigMapsWithoutJob(t *testing.T) {
	evaluation := sampleEvaluation("provider-1")
	jobID := evaluation.Resource.ID
	namespace := resolveNamespace(string(evaluation.Resource.Tenant))
	labels := map[string]string{labelJobIDKey: sanitizeLabelValue(jobID)}

	clientset := fake.NewClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "pre-job-cm", Namespace: namespace, Labels: labels},
	})
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		ctx:    context.Background(),
	}

	if err := runtime.DeleteEvaluationJobResources(evaluation); err != nil {
		t.Fatalf("DeleteEvaluationJobResources: %v", err)
	}
	if got := listConfigMapsByJobID(t, clientset, jobID); len(got) != 1 {
		t.Fatalf("expected orphan ConfigMap without Job to be retained, got %d", len(got))
	}
}

// TestDeleteEvaluationJobResourcesRetainsConfigMapWhileJobRemains ensures we do not
// delete ConfigMaps (and ConfigMap-owned NetworkPolicies) while a labeled Job still
// exists after a failed Job delete.
func TestDeleteEvaluationJobResourcesRetainsConfigMapWhileJobRemains(t *testing.T) {
	evaluation := sampleEvaluation("provider-1")
	jobID := evaluation.Resource.ID
	namespace := resolveNamespace(string(evaluation.Resource.Tenant))
	labels := map[string]string{labelJobIDKey: sanitizeLabelValue(jobID)}

	clientset := fake.NewClientset(
		&batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "stuck-job", Namespace: namespace, Labels: labels},
		},
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: "job-cm", Namespace: namespace, Labels: labels},
		},
	)
	clientset.PrependReactor("delete", "jobs", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, fmt.Errorf("job delete denied")
	})
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		ctx:    context.Background(),
	}

	if err := runtime.DeleteEvaluationJobResources(evaluation); err == nil {
		t.Fatal("expected Job delete error")
	}
	if got := listConfigMapsByJobID(t, clientset, jobID); len(got) != 1 {
		t.Fatalf("expected ConfigMap retained while Job remains, got %d", len(got))
	}
	if got := listJobsByJobID(t, clientset, jobID); len(got) != 1 {
		t.Fatalf("expected Job to remain after failed delete, got %d", len(got))
	}
}

// TestDeleteEvaluationJobResourcesSkipsJobOwnedConfigMapWhenNoJobsRemain covers the
// case where a ConfigMap still carries a Job owner ref after Jobs are gone: leave it
// to Kubernetes GC rather than racing owner cleanup.
func TestDeleteEvaluationJobResourcesSkipsJobOwnedConfigMapWhenNoJobsRemain(t *testing.T) {
	evaluation := sampleEvaluation("provider-1")
	jobID := evaluation.Resource.ID
	namespace := resolveNamespace(string(evaluation.Resource.Tenant))
	labels := map[string]string{labelJobIDKey: sanitizeLabelValue(jobID)}

	clientset := fake.NewClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-owned-cm",
			Namespace: namespace,
			Labels:    labels,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "batch/v1",
				Kind:       "Job",
				Name:       "already-gone",
				UID:        "00000000-0000-0000-0000-000000000001",
			}},
		},
	})
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		ctx:    context.Background(),
	}

	if err := runtime.DeleteEvaluationJobResources(evaluation); err != nil {
		t.Fatalf("DeleteEvaluationJobResources: %v", err)
	}
	if got := listConfigMapsByJobID(t, clientset, jobID); len(got) != 1 {
		t.Fatalf("expected Job-owned ConfigMap left to GC, got %d", len(got))
	}
}

func TestDeleteEvaluationJobResourcesIgnoresMissingRefSecret(t *testing.T) {
	evaluation := sampleEvaluation("provider-1")

	// No pre-created resources — everything is already gone (e.g. GC already ran).
	clientset := fake.NewClientset()
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		ctx:    context.Background(),
	}

	err := runtime.DeleteEvaluationJobResources(evaluation)
	if err != nil {
		t.Fatalf("expected no error when resources already gone, got %v", err)
	}
}

// TestRunEvaluationJobStopsCreateLoopWhenJobDeleted verifies RHAI-16217: when shared
// storage reports the evaluation gone (hard_delete on any replica), the create loop stops
// and does not record the abort as a benchmark failure.
func TestRunEvaluationJobStopsCreateLoopWhenJobDeleted(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)
	evaluation.Benchmarks = []api.EvaluationBenchmarkConfig{
		{Ref: api.Ref{ID: "bench-1"}, ProviderID: providerID, Parameters: map[string]any{"num_examples": 1}},
		{Ref: api.Ref{ID: "bench-2"}, ProviderID: providerID, Parameters: map[string]any{"num_examples": 1}},
		{Ref: api.Ref{ID: "bench-3"}, ProviderID: providerID, Parameters: map[string]any{"num_examples": 1}},
		{Ref: api.Ref{ID: "bench-4"}, ProviderID: providerID, Parameters: map[string]any{"num_examples": 1}},
		{Ref: api.Ref{ID: "bench-5"}, ProviderID: providerID, Parameters: map[string]any{"num_examples": 1}},
		{Ref: api.Ref{ID: "bench-6"}, ProviderID: providerID, Parameters: map[string]any{"num_examples": 1}},
	}

	clientset := fake.NewClientset()
	var jobCreates atomic.Int32
	firstCreateSeen := make(chan struct{})
	createLoopDone := make(chan struct{})
	var firstOnce sync.Once
	clientset.PrependReactor("create", "jobs", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		n := jobCreates.Add(1)
		if n == 1 {
			firstOnce.Do(func() { close(firstCreateSeen) })
		}
		time.Sleep(80 * time.Millisecond)
		return false, nil, nil
	})

	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		ctx:    context.Background(),
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
		},
		afterCreateLoop: func() { close(createLoopDone) },
	}
	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}

	if err := runtime.RunEvaluationJob(evaluation, evaluation.Benchmarks, storage); err != nil {
		t.Fatalf("RunEvaluationJob: %v", err)
	}

	select {
	case <-firstCreateSeen:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for first Kubernetes Job create")
	}

	// Simulate hard_delete on this or another replica: row gone from shared storage.
	storage.setEvaluationJob(nil, serviceerrors.NewServiceError(messages.ResourceNotFound, "Type", "evaluation job", "ResourceId", evaluation.Resource.ID))

	if err := runtime.DeleteEvaluationJobResources(evaluation); err != nil {
		t.Fatalf("DeleteEvaluationJobResources: %v", err)
	}

	// Wait for the create-loop goroutine to exit before asserting create count.
	// Breaking on the first "creates < N" observation can race the background loop.
	waitClosed(t, createLoopDone, "timed out waiting for create loop to exit after delete")
	if got := int(jobCreates.Load()); got >= len(evaluation.Benchmarks) {
		t.Fatalf("expected create loop to stop before all benchmarks, job creates=%d want <%d", got, len(evaluation.Benchmarks))
	}
	if storage.called {
		t.Fatalf("expected no failed status write when create was aborted by delete, got %#v", storage.runStatus)
	}

	jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
	if len(jobs) != 0 {
		t.Fatalf("expected no leftover Jobs after delete+sweep, got %d", len(jobs))
	}
}

func waitClosed(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal(msg)
	}
}

func markEvaluationDeleted(storage *fakeStorage, jobID string) {
	storage.setEvaluationJob(nil, serviceerrors.NewServiceError(messages.ResourceNotFound, "Type", "evaluation job", "ResourceId", jobID))
}

func waitLabeledJobsGone(t *testing.T, clientset *fake.Clientset, jobID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(listJobsByJobID(t, clientset, jobID)) == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected Jobs swept, got %d", len(listJobsByJobID(t, clientset, jobID)))
}

func newSingleBenchmarkRaceFixture(providerID string) (*api.EvaluationJobResource, string, *fake.Clientset, *fakeStorage) {
	evaluation := sampleEvaluation(providerID)
	evaluation.Benchmarks = []api.EvaluationBenchmarkConfig{
		{Ref: api.Ref{ID: "bench-1"}, ProviderID: providerID, Parameters: map[string]any{"num_examples": 1}},
	}
	return evaluation, evaluation.Resource.ID, fake.NewClientset(), &fakeStorage{providerConfigs: sampleProviders(providerID)}
}

func gateBeforeCreate(entered, release chan struct{}) (func(), func()) {
	var once sync.Once
	return func() {
			once.Do(func() { close(entered) })
			<-release
		}, func() {
			close(release)
		}
}

// TestDeleteEvaluationJobResourcesRetainsConfigMapWhileCreatePausedBeforeJob proves
// DELETE does not remove a ConfigMap (and its ConfigMap-owned NetworkPolicy) while
// another replica is paused after creating supporting resources and before CreateJob.
func TestDeleteEvaluationJobResourcesRetainsConfigMapWhileCreatePausedBeforeJob(t *testing.T) {
	evaluation, jobID, clientset, storage := newSingleBenchmarkRaceFixture("provider-1")
	enteredBeforeJob := make(chan struct{})
	releaseCreateJob := make(chan struct{})
	createErrCh := make(chan error, 1)
	allowAbortSweep := make(chan struct{})
	var allowSweepOnce sync.Once
	releaseAbortSweep := func() { allowSweepOnce.Do(func() { close(allowAbortSweep) }) }
	var beforeJobOnce sync.Once
	beforeCreateJob := func() {
		beforeJobOnce.Do(func() { close(enteredBeforeJob) })
		<-releaseCreateJob
	}
	defer func() {
		select {
		case <-releaseCreateJob:
		default:
			close(releaseCreateJob)
		}
		releaseAbortSweep()
	}()

	runtime := &K8sRuntime{
		logger:                        slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper:                        &KubernetesHelper{clientset: clientset},
		ctx:                           context.Background(),
		serviceConfig:                 &config.Config{Sidecar: testSidecarConfig(), Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"}},
		beforeCreateJob:               beforeCreateJob,
		afterCreateBenchmarkResources: func(err error) { createErrCh <- err },
		beforeSweepAfterAbort:         func() { <-allowAbortSweep },
	}
	if err := runtime.RunEvaluationJob(evaluation, evaluation.Benchmarks, storage); err != nil {
		t.Fatalf("RunEvaluationJob: %v", err)
	}
	waitClosed(t, enteredBeforeJob, "timed out waiting for create to pause before CreateJob")

	if got := listConfigMapsByJobID(t, clientset, jobID); len(got) != 1 {
		t.Fatalf("expected ConfigMap before CreateJob, got %d", len(got))
	}
	if got := listJobsByJobID(t, clientset, jobID); len(got) != 0 {
		t.Fatalf("expected no Job yet while paused before CreateJob, got %d", len(got))
	}

	markEvaluationDeleted(storage, jobID)
	if err := runtime.DeleteEvaluationJobResources(evaluation); err != nil {
		t.Fatalf("DeleteEvaluationJobResources: %v", err)
	}
	if got := listConfigMapsByJobID(t, clientset, jobID); len(got) != 1 {
		t.Fatalf("expected DELETE to retain ConfigMap while create is paused before Job, got %d", len(got))
	}

	close(releaseCreateJob)
	select {
	case err := <-createErrCh:
		if err != nil {
			t.Fatalf("expected late CreateJob to succeed so abort sweep runs, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for late CreateJob to finish")
	}
	releaseAbortSweep()
	waitLabeledJobsGone(t, clientset, jobID)
}

// TestRunEvaluationJobSweepsSuccessfulCreateAfterDeleteRace covers the multi-replica
// window where delete finishes both sweeps before any benchmark resources are created:
// the subsequent successful create must be swept by the success-path abort check.
func TestRunEvaluationJobSweepsSuccessfulCreateAfterDeleteRace(t *testing.T) {
	evaluation, jobID, clientset, storage := newSingleBenchmarkRaceFixture("provider-1")
	enteredCreate := make(chan struct{})
	releaseCreate := make(chan struct{})
	createErrCh := make(chan error, 1)
	allowAbortSweep := make(chan struct{})
	var allowSweepOnce sync.Once
	releaseAbortSweep := func() { allowSweepOnce.Do(func() { close(allowAbortSweep) }) }
	beforeCreate, release := gateBeforeCreate(enteredCreate, releaseCreate)
	defer releaseAbortSweep()

	runtime := &K8sRuntime{
		logger:                         slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper:                         &KubernetesHelper{clientset: clientset},
		ctx:                            context.Background(),
		serviceConfig:                  &config.Config{Sidecar: testSidecarConfig(), Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"}},
		beforeCreateBenchmarkResources: beforeCreate,
		afterCreateBenchmarkResources:  func(err error) { createErrCh <- err },
		beforeSweepAfterAbort:          func() { <-allowAbortSweep },
	}
	if err := runtime.RunEvaluationJob(evaluation, evaluation.Benchmarks, storage); err != nil {
		t.Fatalf("RunEvaluationJob: %v", err)
	}
	waitClosed(t, enteredCreate, "timed out waiting for create to block before resources")

	markEvaluationDeleted(storage, jobID)
	if err := runtime.DeleteEvaluationJobResources(evaluation); err != nil {
		t.Fatalf("DeleteEvaluationJobResources: %v", err)
	}
	if got := listJobsByJobID(t, clientset, jobID); len(got) != 0 {
		t.Fatalf("expected no Jobs before late create is released, got %d", len(got))
	}
	if got := listConfigMapsByJobID(t, clientset, jobID); len(got) != 0 {
		t.Fatalf("expected no ConfigMaps before late create is released, got %d", len(got))
	}

	release()
	select {
	case err := <-createErrCh:
		if err != nil {
			t.Fatalf("expected late create to succeed so the success-path abort runs, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for late create to finish")
	}
	if got := listJobsByJobID(t, clientset, jobID); len(got) == 0 {
		t.Fatal("expected Job to exist after successful late create, before abort sweep")
	}
	if got := listConfigMapsByJobID(t, clientset, jobID); len(got) == 0 {
		t.Fatal("expected ConfigMap to exist after successful late create, before abort sweep")
	}
	if storage.called {
		t.Fatalf("expected no failed status write on successful late create, got %#v", storage.runStatus)
	}

	releaseAbortSweep()
	waitLabeledJobsGone(t, clientset, jobID)
}

// TestRunEvaluationJobSweepsFailedCreateAfterDeleteRace covers a late create that
// returns an error while a Job was still persisted (uncertain confirm): the abort
// path must delete that late Job, not return immediately.
func TestRunEvaluationJobSweepsFailedCreateAfterDeleteRace(t *testing.T) {
	evaluation, jobID, clientset, storage := newSingleBenchmarkRaceFixture("provider-1")
	namespace := resolveNamespace(string(evaluation.Resource.Tenant))
	enteredCreate := make(chan struct{})
	releaseCreate := make(chan struct{})
	lateJobPersisted := make(chan struct{})
	sweepStarted := make(chan struct{})
	var persistOnce, sweepOnce sync.Once
	beforeCreate, release := gateBeforeCreate(enteredCreate, releaseCreate)

	clientset.PrependReactor("create", "jobs", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		createAction, ok := action.(k8stesting.CreateAction)
		if !ok {
			return true, nil, fmt.Errorf("unexpected create action %T", action)
		}
		job, ok := createAction.GetObject().(*batchv1.Job)
		if !ok {
			return true, nil, fmt.Errorf("unexpected create object %T", createAction.GetObject())
		}
		persisted := job.DeepCopy()
		if persisted.Namespace == "" {
			persisted.Namespace = namespace
		}
		if err := clientset.Tracker().Create(batchv1.SchemeGroupVersion.WithResource("jobs"), persisted, persisted.Namespace); err != nil {
			return true, nil, err
		}
		persistOnce.Do(func() { close(lateJobPersisted) })
		return true, persisted, fmt.Errorf("create response lost")
	})
	clientset.PrependReactor("get", "jobs", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, fmt.Errorf("confirm get unavailable")
	})
	clientset.PrependReactor("delete", "jobs", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		sweepOnce.Do(func() { close(sweepStarted) })
		return false, nil, nil
	})

	runtime := &K8sRuntime{
		logger:                         slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper:                         &KubernetesHelper{clientset: clientset},
		ctx:                            context.Background(),
		serviceConfig:                  &config.Config{Sidecar: testSidecarConfig(), Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"}},
		beforeCreateBenchmarkResources: beforeCreate,
	}
	if err := runtime.RunEvaluationJob(evaluation, evaluation.Benchmarks, storage); err != nil {
		t.Fatalf("RunEvaluationJob: %v", err)
	}
	waitClosed(t, enteredCreate, "timed out waiting for blocked create")

	markEvaluationDeleted(storage, jobID)
	if err := runtime.DeleteEvaluationJobResources(evaluation); err != nil {
		t.Fatalf("DeleteEvaluationJobResources: %v", err)
	}
	release()
	waitClosed(t, lateJobPersisted, "timed out waiting for uncertain late Job persist")
	waitClosed(t, sweepStarted, "timed out waiting for abort sweep after failed/uncertain create")
	waitLabeledJobsGone(t, clientset, jobID)
	if storage.called {
		t.Fatalf("expected no failed status write when create was aborted by delete, got %#v", storage.runStatus)
	}
}

func TestCheckCreateAbort(t *testing.T) {
	t.Parallel()
	runtime := &K8sRuntime{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	jobID := "job-abort"
	if status, _ := runtime.checkCreateAbort(context.Background(), nil, jobID); status != createAbortActive {
		t.Fatalf("nil storage must be active, got %v", status)
	}
	storage := &fakeStorage{}
	storage.setEvaluationJob(&api.EvaluationJobResource{
		Resource: api.EvaluationResource{Resource: api.Resource{ID: jobID}},
		Status: &api.EvaluationJobStatus{
			EvaluationJobState: api.EvaluationJobState{State: api.OverallStateRunning},
		},
	}, nil)
	if status, _ := runtime.checkCreateAbort(context.Background(), storage, jobID); status != createAbortActive {
		t.Fatalf("running job must be active, got %v", status)
	}
	storage.setEvaluationJob(&api.EvaluationJobResource{
		Resource: api.EvaluationResource{Resource: api.Resource{ID: jobID}},
		Status: &api.EvaluationJobStatus{
			EvaluationJobState: api.EvaluationJobState{State: api.OverallStateCancelled},
		},
	}, nil)
	if status, reason := runtime.checkCreateAbort(context.Background(), storage, jobID); status != createAbortAborted || reason != "evaluation job cancelled" {
		t.Fatalf("cancelled job status=%v reason=%q", status, reason)
	}
	markEvaluationDeleted(storage, jobID)
	if status, reason := runtime.checkCreateAbort(context.Background(), storage, jobID); status != createAbortAborted || reason != "evaluation job deleted" {
		t.Fatalf("deleted job status=%v reason=%q", status, reason)
	}
	storage.setEvaluationJob(nil, fmt.Errorf("transient storage blip"))
	if status, _ := runtime.checkCreateAbort(context.Background(), storage, jobID); status != createAbortUnknown {
		t.Fatalf("transient storage errors must be unknown, got %v", status)
	}
}

func TestAwaitCreateAbortStatusRetriesTransientThenDeleted(t *testing.T) {
	withCreateAbortBackoffTuning(t, time.Millisecond, time.Millisecond)

	jobID := "job-await-abort"
	storage := &fakeStorage{}
	var calls atomic.Int32
	storage.setGetJobFn(func(id string) (*api.EvaluationJobResource, error) {
		n := calls.Add(1)
		if n < 3 {
			return nil, fmt.Errorf("transient storage blip %d", n)
		}
		return nil, serviceerrors.NewServiceError(messages.ResourceNotFound, "Type", "evaluation job", "ResourceId", id)
	})
	runtime := &K8sRuntime{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	status, reason := runtime.awaitCreateAbortStatus(storage, jobID, "bench-1")
	if status != createAbortAborted || reason != "evaluation job deleted" {
		t.Fatalf("expected aborted/deleted after retries, got status=%v reason=%q calls=%d", status, reason, calls.Load())
	}
	if calls.Load() < 3 {
		t.Fatalf("expected at least 3 storage probes, got %d", calls.Load())
	}
}

func withCreateAbortBackoffTuning(t *testing.T, initial, max time.Duration) {
	t.Helper()
	origInitial := createAbortBackoffInitial
	origMax := createAbortBackoffMax
	origReadTimeout := createAbortReadTimeout
	createAbortBackoffInitial = initial
	createAbortBackoffMax = max
	createAbortReadTimeout = time.Second
	t.Cleanup(func() {
		createAbortBackoffInitial = origInitial
		createAbortBackoffMax = origMax
		createAbortReadTimeout = origReadTimeout
	})
}

// TestRunEvaluationJobPostCreateTransientThenDeletedSweeps covers a transient
// post-create storage error: the create goroutine must wait until delete is
// visible and then sweep, not treat unknown as active.
func TestRunEvaluationJobPostCreateTransientThenDeletedSweeps(t *testing.T) {
	withCreateAbortBackoffTuning(t, time.Millisecond, time.Millisecond)

	evaluation, jobID, clientset, storage := newSingleBenchmarkRaceFixture("provider-1")
	enteredCreate := make(chan struct{})
	releaseCreate := make(chan struct{})
	createLoopDone := make(chan struct{})
	beforeCreate, release := gateBeforeCreate(enteredCreate, releaseCreate)

	var postCreateCalls atomic.Int32
	runtime := &K8sRuntime{
		logger:                         slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper:                         &KubernetesHelper{clientset: clientset},
		ctx:                            context.Background(),
		serviceConfig:                  &config.Config{Sidecar: testSidecarConfig(), Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"}},
		beforeCreateBenchmarkResources: beforeCreate,
		afterCreateBenchmarkResources: func(err error) {
			storage.setGetJobFn(func(id string) (*api.EvaluationJobResource, error) {
				n := postCreateCalls.Add(1)
				if n <= 2 {
					return nil, fmt.Errorf("transient storage blip %d", n)
				}
				return nil, serviceerrors.NewServiceError(messages.ResourceNotFound, "Type", "evaluation job", "ResourceId", id)
			})
		},
		afterCreateLoop: func() { close(createLoopDone) },
	}
	if err := runtime.RunEvaluationJob(evaluation, evaluation.Benchmarks, storage); err != nil {
		t.Fatalf("RunEvaluationJob: %v", err)
	}
	waitClosed(t, enteredCreate, "timed out waiting to enter create")
	release()
	waitClosed(t, createLoopDone, "timed out waiting for create loop")
	waitLabeledJobsGone(t, clientset, jobID)
	if postCreateCalls.Load() < 3 {
		t.Fatalf("expected post-create abort retries against storage, got %d calls", postCreateCalls.Load())
	}
}

// TestRunEvaluationJobResumeCreatesAfterLongOutageThenActive covers P1: the
// creator stays paused across storage outage retries; when storage later reports
// active, remaining benchmarks are still created at the same point.
func TestRunEvaluationJobResumeCreatesAfterLongOutageThenActive(t *testing.T) {
	withCreateAbortBackoffTuning(t, time.Millisecond, time.Millisecond)

	evaluation, jobID, clientset, storage := newSingleBenchmarkRaceFixture("provider-1")
	evaluation.Benchmarks = []api.EvaluationBenchmarkConfig{
		{Ref: api.Ref{ID: "bench-1"}, ProviderID: "provider-1", Parameters: map[string]any{"num_examples": 1}},
		{Ref: api.Ref{ID: "bench-2"}, ProviderID: "provider-1", Parameters: map[string]any{"num_examples": 1}},
	}
	createLoopDone := make(chan struct{})
	var postCreateArmed atomic.Bool
	var probes atomic.Int32
	activeJob := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{Resource: api.Resource{ID: jobID}},
		Status: &api.EvaluationJobStatus{
			EvaluationJobState: api.EvaluationJobState{State: api.OverallStateRunning},
		},
	}
	const unknownProbesBeforeActive = 8

	runtime := &K8sRuntime{
		logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper:        &KubernetesHelper{clientset: clientset},
		ctx:           context.Background(),
		serviceConfig: &config.Config{Sidecar: testSidecarConfig(), Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"}},
		afterCreateBenchmarkResources: func(err error) {
			if !postCreateArmed.CompareAndSwap(false, true) {
				return
			}
			storage.setGetJobFn(func(id string) (*api.EvaluationJobResource, error) {
				n := probes.Add(1)
				if n <= unknownProbesBeforeActive {
					return nil, fmt.Errorf("transient storage blip %d", n)
				}
				return activeJob, nil
			})
		},
		afterCreateLoop: func() { close(createLoopDone) },
	}
	if err := runtime.RunEvaluationJob(evaluation, evaluation.Benchmarks, storage); err != nil {
		t.Fatalf("RunEvaluationJob: %v", err)
	}
	waitClosed(t, createLoopDone, "timed out waiting for create loop")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(listJobsByJobID(t, clientset, jobID)) == 2 {
			if probes.Load() <= unknownProbesBeforeActive {
				t.Fatalf("expected backoff probes before resume, got %d", probes.Load())
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected 2 Jobs after resume, got %d (probes=%d)", len(listJobsByJobID(t, clientset, jobID)), probes.Load())
}

// TestRunEvaluationJobSweepsAfterLongOutageThenDeleted covers a long outage in
// the paused create goroutine: when storage later reports deleted, leftovers are
// swept without a separate reconcile worker.
func TestRunEvaluationJobSweepsAfterLongOutageThenDeleted(t *testing.T) {
	withCreateAbortBackoffTuning(t, time.Millisecond, time.Millisecond)

	evaluation, jobID, clientset, storage := newSingleBenchmarkRaceFixture("provider-1")
	createLoopDone := make(chan struct{})
	var probes atomic.Int32
	const unknownProbesBeforeDeleted = 8

	runtime := &K8sRuntime{
		logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper:        &KubernetesHelper{clientset: clientset},
		ctx:           context.Background(),
		serviceConfig: &config.Config{Sidecar: testSidecarConfig(), Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"}},
		afterCreateBenchmarkResources: func(err error) {
			storage.setGetJobFn(func(id string) (*api.EvaluationJobResource, error) {
				n := probes.Add(1)
				if n <= unknownProbesBeforeDeleted {
					return nil, fmt.Errorf("storage unavailable %d", n)
				}
				return nil, serviceerrors.NewServiceError(messages.ResourceNotFound, "Type", "evaluation job", "ResourceId", id)
			})
		},
		afterCreateLoop: func() { close(createLoopDone) },
	}
	if err := runtime.RunEvaluationJob(evaluation, evaluation.Benchmarks, storage); err != nil {
		t.Fatalf("RunEvaluationJob: %v", err)
	}
	waitClosed(t, createLoopDone, "timed out waiting for create loop")
	waitLabeledJobsGone(t, clientset, jobID)
	if probes.Load() <= unknownProbesBeforeDeleted {
		t.Fatalf("expected backoff probes before sweep, got %d", probes.Load())
	}
}

// TestRunEvaluationJobAbortWaitStopsOnShutdown covers tying the pause to
// runtime Close: unknown status must not block forever after shutdown.
func TestRunEvaluationJobAbortWaitStopsOnShutdown(t *testing.T) {
	withCreateAbortBackoffTuning(t, 20*time.Millisecond, 20*time.Millisecond)

	evaluation, jobID, clientset, storage := newSingleBenchmarkRaceFixture("provider-1")
	shutdownCtx, shutdownCancel := context.WithCancel(context.Background())
	createLoopDone := make(chan struct{})
	enteredWait := make(chan struct{})
	var enteredWaitOnce sync.Once

	runtime := &K8sRuntime{
		logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper:         &KubernetesHelper{clientset: clientset},
		ctx:            context.Background(),
		shutdownCtx:    shutdownCtx,
		shutdownCancel: shutdownCancel,
		serviceConfig:  &config.Config{Sidecar: testSidecarConfig(), Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"}},
		afterCreateBenchmarkResources: func(err error) {
			storage.setGetJobFn(func(id string) (*api.EvaluationJobResource, error) {
				enteredWaitOnce.Do(func() { close(enteredWait) })
				return nil, fmt.Errorf("storage unavailable")
			})
		},
		afterCreateLoop: func() { close(createLoopDone) },
	}
	if err := runtime.RunEvaluationJob(evaluation, evaluation.Benchmarks, storage); err != nil {
		t.Fatalf("RunEvaluationJob: %v", err)
	}
	waitClosed(t, enteredWait, "timed out waiting for abort wait probes")
	if got := len(listJobsByJobID(t, clientset, jobID)); got != 1 {
		t.Fatalf("expected late Job while paused on unknown, got %d", got)
	}
	if err := runtime.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	waitClosed(t, createLoopDone, "timed out waiting for create loop to exit on shutdown")
}

// TestRunEvaluationJobPreCheckAbortSweepsLeftovers covers the path where storage already
// signals delete/cancel before the next benchmark create starts: skip create and still sweep
// in case a prior handler cleanup failed.
func TestRunEvaluationJobPreCheckAbortSweepsLeftovers(t *testing.T) {
	evaluation, jobID, clientset, storage := newSingleBenchmarkRaceFixture("provider-1")
	namespace := resolveNamespace(string(evaluation.Resource.Tenant))
	labels := map[string]string{labelJobIDKey: sanitizeLabelValue(jobID)}
	if err := clientset.Tracker().Add(&batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "leftover-job", Namespace: namespace, Labels: labels},
	}); err != nil {
		t.Fatalf("seed leftover job: %v", err)
	}
	markEvaluationDeleted(storage, jobID)

	runtime := &K8sRuntime{
		logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper:        &KubernetesHelper{clientset: clientset},
		ctx:           context.Background(),
		serviceConfig: &config.Config{Sidecar: testSidecarConfig(), Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"}},
	}
	if err := runtime.RunEvaluationJob(evaluation, evaluation.Benchmarks, storage); err != nil {
		t.Fatalf("RunEvaluationJob: %v", err)
	}
	waitLabeledJobsGone(t, clientset, jobID)
}

// TestRunEvaluationJobStopsCreateLoopWhenJobCancelled covers soft-cancel: cancelled status
// in shared storage stops further creates and sweeps leftovers.
func TestRunEvaluationJobStopsCreateLoopWhenJobCancelled(t *testing.T) {
	evaluation, jobID, clientset, storage := newSingleBenchmarkRaceFixture("provider-1")
	enteredCreate := make(chan struct{})
	releaseCreate := make(chan struct{})
	createErrCh := make(chan error, 1)
	createLoopDone := make(chan struct{})
	beforeCreate, release := gateBeforeCreate(enteredCreate, releaseCreate)

	runtime := &K8sRuntime{
		logger:                         slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper:                         &KubernetesHelper{clientset: clientset},
		ctx:                            context.Background(),
		serviceConfig:                  &config.Config{Sidecar: testSidecarConfig(), Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"}},
		beforeCreateBenchmarkResources: beforeCreate,
		afterCreateBenchmarkResources:  func(err error) { createErrCh <- err },
		afterCreateLoop:                func() { close(createLoopDone) },
	}
	if err := runtime.RunEvaluationJob(evaluation, evaluation.Benchmarks, storage); err != nil {
		t.Fatalf("RunEvaluationJob: %v", err)
	}
	waitClosed(t, enteredCreate, "timed out waiting for create gate")

	storage.setEvaluationJob(&api.EvaluationJobResource{
		Resource: api.EvaluationResource{Resource: api.Resource{ID: jobID}},
		Status: &api.EvaluationJobStatus{
			EvaluationJobState: api.EvaluationJobState{State: api.OverallStateCancelled},
		},
	}, nil)
	release()
	select {
	case err := <-createErrCh:
		if err != nil {
			t.Fatalf("expected late create to succeed so the abort sweep runs, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for late create to finish")
	}
	waitClosed(t, createLoopDone, "timed out waiting for create loop to exit after cancel")
	if got := listJobsByJobID(t, clientset, jobID); len(got) != 0 {
		t.Fatalf("expected cancelled create to be swept, got %d Jobs", len(got))
	}
	if storage.called {
		t.Fatalf("expected no failed status write when create was aborted by cancel, got %#v", storage.runStatus)
	}
}

func TestDeleteEvaluationJobResourcesListJobsError(t *testing.T) {
	evaluation := sampleEvaluation("provider-1")
	clientset := fake.NewClientset()
	clientset.PrependReactor("list", "jobs", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, fmt.Errorf("list jobs denied")
	})
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		ctx:    context.Background(),
	}
	if err := runtime.DeleteEvaluationJobResources(evaluation); err == nil {
		t.Fatal("expected list jobs error")
	}
}

func TestSweepEvaluationResourcesAfterAbortLogsDeleteFailure(t *testing.T) {
	evaluation := sampleEvaluation("provider-1")
	clientset := fake.NewClientset()
	clientset.PrependReactor("list", "jobs", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, fmt.Errorf("sweep list failed")
	})
	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		ctx:    context.Background(),
	}
	// Must not panic; failure is logged only.
	runtime.sweepEvaluationResourcesAfterAbort(evaluation, evaluation.Resource.ID, "bench-1")
}

// TestCreateBenchmarkResourcesCleansUpWhenCreateContextCancelled covers RHAI-16217 P2:
// hard_delete cancels the create context after ConfigMap/NetworkPolicy exist but before
// the Job. Rollback must use an independent context so those unowned resources are removed.
func TestCreateBenchmarkResourcesCleansUpWhenCreateContextCancelled(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)

	createCtx, cancelCreate := context.WithCancel(context.Background())
	defer cancelCreate()

	clientset := fake.NewClientset()
	clientset.PrependReactor("create", "jobs", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		// Cancel mid-create (after ConfigMap/NetworkPolicy) the way hard_delete does.
		cancelCreate()
		return true, nil, context.Canceled
	})

	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
		},
	}
	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}

	err := runtime.createBenchmarkResources(createCtx, runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err == nil {
		t.Fatal("expected create to fail when context is cancelled")
	}

	if got := listConfigMapsByJobID(t, clientset, evaluation.Resource.ID); len(got) != 0 {
		t.Fatalf("expected ConfigMap cleanup despite cancelled create ctx, got %d", len(got))
	}
	if got := listJobsByJobID(t, clientset, evaluation.Resource.ID); len(got) != 0 {
		t.Fatalf("expected no Jobs after cancelled create, got %d", len(got))
	}
}

// TestCreateBenchmarkResourcesDeletesRefSecretWhenConfigMapDeletedMidCreation verifies that
// when the ConfigMap disappears between Job creation and owner-ref setup (race with hard_delete),
// the ephemeral internalModelRef secret is cleaned up together with the orphaned Job.
func TestCreateBenchmarkResourcesDeletesRefSecretWhenConfigMapDeletedMidCreation(t *testing.T) {
	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)
	evaluation.Model.Auth = &api.ModelAuth{SecretRef: "model-auth-secret"}

	realSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "model-auth-secret", Namespace: "default"},
		Data:       map[string][]byte{"api-key": []byte("sk-real-key")},
	}
	clientset := fake.NewClientset(realSecret)
	// Simulate ConfigMap NotFound during SetConfigMapOwner (mid-creation race).
	clientset.PrependReactor("get", "configmaps", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "configmaps"}, action.(k8stesting.GetAction).GetName())
	})

	runtime := &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{clientset: clientset},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{
				EvalInitImage: "eval-init-image",
			},
		},
	}

	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
	err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	// Both the orphaned Job and the internalModelRef secret must be gone.
	jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
	if len(jobs) != 0 {
		t.Fatalf("expected orphaned job to be deleted, got %d job(s)", len(jobs))
	}
	secrets, listErr := clientset.CoreV1().Secrets("default").List(context.Background(), metav1.ListOptions{
		LabelSelector: fmt.Sprintf("%s=%s", labelJobIDKey, sanitizeLabelValue(evaluation.Resource.ID)),
	})
	if listErr != nil {
		t.Fatalf("failed to list secrets: %v", listErr)
	}
	if len(secrets.Items) != 0 {
		t.Fatalf("expected internalModelRef secret to be deleted after mid-creation race, got %d secret(s)", len(secrets.Items))
	}
}

func sampleProviders(providerID string) map[string]api.ProviderResource {
	return map[string]api.ProviderResource{
		providerID: {
			Resource: api.Resource{ID: providerID},
			ProviderConfig: api.ProviderConfig{
				Runtime: &api.Runtime{
					K8s: &api.K8sRuntime{
						Image: "quay.io/evalhub/adapter:latest",
					},
				},
			},
		},
	}
}

// findConfigMapVolumeName locates the job-spec ConfigMap volume by iterating volumes by name,
// avoiding a fragile positional index that panics when volume ordering changes.
func findConfigMapVolumeName(t *testing.T, volumes []corev1.Volume) string {
	t.Helper()
	for _, v := range volumes {
		if v.ConfigMap != nil {
			return v.ConfigMap.Name
		}
	}
	t.Fatal("expected a ConfigMap-backed volume on the pod")
	return ""
}

// TestModelAuthCombinations is a table-driven end-to-end test covering every meaningful
// combination of model credential secret contents through createBenchmarkResources.
//
// Each case drives the full resource-creation path and asserts the resulting K8s objects:
//   - job.json adapter URL → always localhost (sidecar)
//   - sidecar_config.json model section → real URL always present; auth_secret_mount_path only when secret set
//   - model-auth volume (sidecar)  → present iff secret is configured
//   - model-auth-internal volume (adapter) → present iff secret is configured
//   - projected sources: 2 (ref+real) when api-key present; 1 (real only) when ca_cert-only
//   - ephemeral internalModelRef secret → created iff api-key (or *_api-key) present
//   - ref secret keys → api-key→"api-key:ref", *_api-key→"<k>:ref", *_url→sidecarURL+path
//   - adapter projected passthrough keys → ca_cert / hf-token projected optional when present in real secret
//
// TestModelAuthCombinations is a table-driven end-to-end test covering every meaningful
// combination of model credential secret contents through createBenchmarkResources.
//
// Replaces the three former individual model-auth tests
// (AddsModelAuthVolumeAndEnv, PassthroughOnlyModelAuth, OpenModelRoutedThroughSidecar)
// and adds new cases: hf-token only, secret not found, empty secret,
// url-key without api-key, and SA token with no recognisable keys.
//
// Assertions per case:
//   - adapter job.json URL → sidecar (localhost), never direct model URL
//   - sidecar_config.json → real URL always present; auth_secret_mount_path only when secret set
//   - model-auth volume (sidecar) and model-auth-internal volume (adapter) present/absent
//   - projected source count + ordering: internalRef is sources[0] when api-key present
//   - real-secret projection carries optional:true (absent keys silently skipped at runtime)
//   - ephemeral internalModelRef secret created iff api-key (or *_api-key/*_url) present
//   - ref secret values correct; raw ca_cert / hf-token never in ref secret
//   - adapter volume mounted at modelAuthMountPath
//   - no legacy MODEL_AUTH_* env vars on adapter container
func TestModelAuthCombinations(t *testing.T) {
	type refSecretExpect struct {
		key  string
		want string
	}

	cases := []struct {
		name            string
		secretData      map[string][]byte // nil = open model (no model.auth); use wantErr for missing-secret case
		wantErr         bool
		wantErrContains string // when wantErr=true, assert error message contains this substring
		emptyModelURL   bool   // submit an empty model URL (pre-recorded-data job)

		wantInternalRefSecret     bool
		wantModelAuthVol          bool
		wantModelInternalAuthVol  bool
		wantProjectedSources      int  // 0 = not checked
		wantInternalRefFirstSrc   bool // internalRef must be sources[0]
		wantRealSecretOptional    bool // real-secret projection must have optional:true
		wantAuthMountInSidecarCfg bool
		wantSecretBackedProxy     bool
		missingAuthSecret         bool
		refKeys                   []refSecretExpect
		passthroughItemKeys       []string // keys that must appear in real-secret Items
	}{
		{
			name:                      "open model — no secret",
			secretData:                nil,
			wantInternalRefSecret:     false,
			wantModelAuthVol:          false,
			wantModelInternalAuthVol:  false,
			wantAuthMountInSidecarCfg: false,
		},
		{
			// secret_ref is set but the secret does not exist → should propagate error
			name:            "secret not found",
			wantErr:         true,
			wantErrContains: "reading model auth secret",
		},
		{
			// Empty Model.URL is valid for pre-recorded-data jobs; sidecar model proxy is
			// simply not configured and the adapter runs without a live model endpoint.
			name:    "empty model URL",
			wantErr: false,
		},
		{
			// Whitespace-only URL is normalized to empty; treated the same as empty.
			name:    "whitespace-only model URL",
			wantErr: false,
		},
		{
			// Whitespace URL with auth secret: secret inspection is skipped because
			// there is no model endpoint to authenticate with.
			name:    "whitespace-only model URL with auth",
			wantErr: false,
		},
		{
			// Pre-recorded-data job whose auth secret declares a judge endpoint:
			// the sidecar requires a role reference, the internal ref secret
			// maps judge_url to the sidecar, and the job spec's model URL stays
			// empty for judge-aware adapters. Any <role>_url prefix is honored;
			// judge_url is just the common case.
			name:          "empty model URL with judge_url ending in a newline",
			emptyModelURL: true,
			secretData: map[string][]byte{
				"judge_api-key": []byte("sk-judge"),
				"unused_url":    []byte(" \n"),
				"judge_url":     []byte("https://judge.example.com/v1\n"),
			},
			wantInternalRefSecret:     true,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      2,
			wantInternalRefFirstSrc:   true,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			wantSecretBackedProxy:     true,
			refKeys: []refSecretExpect{
				{"judge_api-key", "judge_api-key:ref"},
				{"judge_url", "http://localhost:8080/v1"},
			},
		},
		{
			// Pre-recorded-data job whose auth secret declares an arbitrary role
			// pair: any <prefix>_url / <prefix>_api-key combination activates the
			// pipeline, not just judge_url.
			name:          "empty model URL with arbitrary role url",
			emptyModelURL: true,
			secretData: map[string][]byte{
				"some_other_model_api-key": []byte("sk-other"),
				"some_other_model_url":     []byte("https://some-other.example.com/v1"),
			},
			wantInternalRefSecret:     true,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      2,
			wantInternalRefFirstSrc:   true,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			wantSecretBackedProxy:     true,
			refKeys: []refSecretExpect{
				{"some_other_model_api-key", "some_other_model_api-key:ref"},
				{"some_other_model_url", "http://localhost:8080/v1"},
			},
		},
		{
			// Pre-recorded-data job whose auth secret declares multiple role
			// endpoints: every <role>_url and <role>_api-key lands in the internal
			// ref secret without configuring a default target.
			name:          "empty model URL with multiple role urls",
			emptyModelURL: true,
			secretData: map[string][]byte{
				"grader_api-key": []byte("sk-grader"),
				"grader_url":     []byte("https://grader.example.com/v1"),
				"judge_api-key":  []byte("sk-judge"),
				"judge_url":      []byte("https://judge.example.com/v1"),
			},
			wantInternalRefSecret:     true,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      2,
			wantInternalRefFirstSrc:   true,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			wantSecretBackedProxy:     true,
			refKeys: []refSecretExpect{
				{"grader_api-key", "grader_api-key:ref"},
				{"grader_url", "http://localhost:8080/v1"},
				{"judge_api-key", "judge_api-key:ref"},
				{"judge_url", "http://localhost:8080/v1"},
			},
		},
		{
			// Empty model URL with an auth secret that declares no <role>_url: the
			// model auth pipeline stays off, exactly as before <role>_url support.
			name:          "empty model URL with auth but no role url",
			emptyModelURL: true,
			secretData: map[string][]byte{
				"api-key": []byte("sk-real"),
			},
		},
		{
			name:              "empty model URL with missing auth secret",
			emptyModelURL:     true,
			missingAuthSecret: true,
			wantErr:           true,
			wantErrContains:   "reading model auth secret",
		},
		{
			name:          "empty model URL with an orphan role credential",
			emptyModelURL: true,
			secretData: map[string][]byte{
				"judge_url":       []byte("https://judge.example.com/v1"),
				"judge_api-key":   []byte("test-key"),
				"grader_sa_token": nil,
			},
			wantErr:         true,
			wantErrContains: "missing non-blank role endpoints: grader_url",
		},
		{
			name:          "empty model URL with relative role URL",
			emptyModelURL: true,
			secretData: map[string][]byte{
				"judge_url":     []byte("/v1"),
				"judge_api-key": []byte("test-key"),
			},
			wantErr:         true,
			wantErrContains: `key "judge_url" must contain an absolute HTTP or HTTPS URL with a host`,
		},
		{
			// A role URL without a matching credential reference cannot be routed
			// by the sidecar proxy (no default target): job creation fails with a
			// setup error instead of rewriting an unusable localhost URL for the
			// adapter and failing later with HTTP 400 per request.
			name:          "empty model URL with unpaired role url",
			emptyModelURL: true,
			secretData: map[string][]byte{
				"judge_url": []byte("https://judge.example.com/v1"),
			},
			wantErr:         true,
			wantErrContains: "without a matching credential reference",
		},
		{
			name:          "empty model URL with empty role api-key",
			emptyModelURL: true,
			secretData: map[string][]byte{
				"judge_api-key": []byte(""),
				"judge_url":     []byte("https://judge.example.com/v1"),
			},
			wantInternalRefSecret:     true,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      2,
			wantInternalRefFirstSrc:   true,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			wantSecretBackedProxy:     true,
			refKeys: []refSecretExpect{
				{"judge_api-key", "judge_api-key:ref"},
				{"judge_url", "http://localhost:8080/v1"},
			},
		},
		{
			// An empty *_sa_token pairs: it tells the sidecar to inject the job's
			// service-account token for that role, so the pipeline activates.
			name:          "empty model URL with empty sa_token role",
			emptyModelURL: true,
			secretData: map[string][]byte{
				"judge_sa_token": []byte(""),
				"judge_url":      []byte("https://judge.example.com/v1"),
			},
			wantInternalRefSecret:     true,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      2,
			wantInternalRefFirstSrc:   true,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			wantSecretBackedProxy:     true,
			refKeys: []refSecretExpect{
				{"judge_sa_token", "judge_sa_token:ref"},
				{"judge_url", "http://localhost:8080/v1"},
			},
		},
		{
			name: "api-key only",
			secretData: map[string][]byte{
				"api-key": []byte("sk-real"),
			},
			wantInternalRefSecret:     true,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      2,
			wantInternalRefFirstSrc:   true,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			refKeys:                   []refSecretExpect{{"api-key", "api-key:ref"}},
		},
		{
			name: "api-key + ca_cert",
			secretData: map[string][]byte{
				"api-key": []byte("sk-real"),
				"ca_cert": []byte("-----BEGIN CERTIFICATE-----"),
			},
			wantInternalRefSecret:     true,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      2,
			wantInternalRefFirstSrc:   true,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			refKeys:                   []refSecretExpect{{"api-key", "api-key:ref"}},
			passthroughItemKeys:       []string{"ca_cert"},
		},
		{
			name: "api-key + hf-token",
			secretData: map[string][]byte{
				"api-key":  []byte("sk-real"),
				"hf-token": []byte("hf-real"),
			},
			wantInternalRefSecret:     true,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      2,
			wantInternalRefFirstSrc:   true,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			refKeys:                   []refSecretExpect{{"api-key", "api-key:ref"}},
			passthroughItemKeys:       []string{"hf-token"},
		},
		{
			name: "api-key + ca_cert + hf-token",
			secretData: map[string][]byte{
				"api-key":  []byte("sk-real"),
				"ca_cert":  []byte("-----BEGIN CERTIFICATE-----"),
				"hf-token": []byte("hf-real"),
			},
			wantInternalRefSecret:     true,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      2,
			wantInternalRefFirstSrc:   true,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			refKeys:                   []refSecretExpect{{"api-key", "api-key:ref"}},
			passthroughItemKeys:       []string{"ca_cert", "hf-token"},
		},
		{
			// hf-token is not a credential key → no internalRef, but volumes still present
			// and hf-token is projected to the adapter; sidecar handles SA token injection.
			name: "hf-token only",
			secretData: map[string][]byte{
				"hf-token": []byte("hf-real"),
			},
			wantInternalRefSecret:     false,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      1,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			passthroughItemKeys:       []string{"hf-token"},
		},
		{
			// SA token auth: only ca_cert in secret for TLS; sidecar injects SA token.
			name: "SA token / ca_cert only (passthrough)",
			secretData: map[string][]byte{
				"ca_cert": []byte("-----BEGIN CERTIFICATE-----"),
			},
			wantInternalRefSecret:     false,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      1,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			passthroughItemKeys:       []string{"ca_cert"},
		},
		{
			// Secret set but contains no keys the sidecar recognises.
			name: "SA token — no recognisable keys",
			secretData: map[string][]byte{
				"some-unrelated": []byte("value"),
			},
			wantInternalRefSecret:     false,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      1,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
		},
		{
			// Secret exists but has no data at all.
			name:                      "empty secret",
			secretData:                map[string][]byte{},
			wantInternalRefSecret:     false,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      1,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
		},
		{
			// *_url IS a credential key, so internalRef is created even without an api-key.
			name: "url key without matching api-key",
			secretData: map[string][]byte{
				"model-1_url": []byte("https://api.openai.com/v1"),
			},
			wantInternalRefSecret:     true,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      2,
			wantInternalRefFirstSrc:   true,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			refKeys:                   []refSecretExpect{{"model-1_url", "http://localhost:8080/v1"}},
		},
		{
			name: "multi-model api-keys + urls",
			secretData: map[string][]byte{
				"model-1_api-key": []byte("sk-m1"),
				"model-1_url":     []byte("https://api.openai.com/v1"),
				"model-2_api-key": []byte("sk-m2"),
				"model-2_url":     []byte("https://azure.example.com/v1"),
			},
			wantInternalRefSecret:     true,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      2,
			wantInternalRefFirstSrc:   true,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			refKeys: []refSecretExpect{
				{"model-1_api-key", "model-1_api-key:ref"},
				{"model-1_url", "http://localhost:8080/v1"},
				{"model-2_api-key", "model-2_api-key:ref"},
				{"model-2_url", "http://localhost:8080/v1"},
			},
		},
		{
			name: "multi-model api-keys + urls + ca_cert",
			secretData: map[string][]byte{
				"model-1_api-key": []byte("sk-m1"),
				"model-1_url":     []byte("https://api.openai.com/v1"),
				"ca_cert":         []byte("-----BEGIN CERTIFICATE-----"),
			},
			wantInternalRefSecret:     true,
			wantModelAuthVol:          true,
			wantModelInternalAuthVol:  true,
			wantProjectedSources:      2,
			wantInternalRefFirstSrc:   true,
			wantRealSecretOptional:    true,
			wantAuthMountInSidecarCfg: true,
			refKeys: []refSecretExpect{
				{"model-1_api-key", "model-1_api-key:ref"},
				{"model-1_url", "http://localhost:8080/v1"},
			},
			passthroughItemKeys: []string{"ca_cert"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const secretName = "model-auth-secret"
			const modelURL = "https://model.example.com/v1"

			providerID := "provider-1"
			evaluation := sampleEvaluation(providerID)
			evaluation.Model.URL = modelURL
			if tc.emptyModelURL {
				evaluation.Model.URL = ""
			}

			var clientset *fake.Clientset
			if tc.name == "empty model URL" {
				evaluation.Model.URL = ""
				clientset = fake.NewClientset()
			} else if tc.name == "whitespace-only model URL" {
				evaluation.Model.URL = "   "
				clientset = fake.NewClientset()
			} else if tc.name == "whitespace-only model URL with auth" {
				evaluation.Model.URL = "   "
				evaluation.Model.Auth = &api.ModelAuth{SecretRef: secretName}
				clientset = fake.NewClientset(&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: "default"},
					Data:       map[string][]byte{"api-key": []byte("sk-real")},
				})
			} else if (tc.wantErr && tc.secretData == nil) || tc.missingAuthSecret {
				// secret_ref set but secret absent from fake store → error expected
				evaluation.Model.Auth = &api.ModelAuth{SecretRef: secretName}
				clientset = fake.NewClientset()
			} else if tc.secretData != nil {
				evaluation.Model.Auth = &api.ModelAuth{SecretRef: secretName}
				clientset = fake.NewClientset(&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: "default"},
					Data:       tc.secretData,
				})
			} else {
				clientset = fake.NewClientset()
			}

			runtime := &K8sRuntime{
				logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
				helper: &KubernetesHelper{clientset: clientset},
				serviceConfig: &config.Config{
					Sidecar: testSidecarConfig(),
					Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
				},
			}

			storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}
			err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got nil")
				}
				if tc.wantErrContains != "" && !strings.Contains(err.Error(), tc.wantErrContains) {
					t.Fatalf("expected error containing %q, got: %v", tc.wantErrContains, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("createBenchmarkResources: %v", err)
			}

			jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
			job := jobs[0]
			adapterContainer := job.Spec.Template.Spec.Containers[0]

			cmName := findConfigMapVolumeName(t, job.Spec.Template.Spec.Volumes)
			cm, err := clientset.CoreV1().ConfigMaps("default").Get(context.Background(), cmName, metav1.GetOptions{})
			if err != nil {
				t.Fatalf("get configmap: %v", err)
			}

			sidecarCfg := cm.Data["sidecar_config.json"]
			if strings.Contains(sidecarCfg, "use_default_api_key") {
				t.Error("evaluation adapters must keep explicit credential-reference selection")
			}
			if strings.TrimSpace(evaluation.Model.URL) != "" {
				// adapter URL routes through the sidecar when a model URL is present
				if strings.Contains(cm.Data["job.json"], "model.example.com") {
					t.Errorf("job.json must not contain direct model URL; adapter should talk to sidecar")
				}
				if !strings.Contains(cm.Data["job.json"], "localhost") {
					t.Errorf("job.json model URL must point to sidecar (localhost), got: %s", cm.Data["job.json"])
				}
				// sidecar_config.json: real URL present; auth_secret_mount_path conditional
				if !strings.Contains(sidecarCfg, "model.example.com") {
					t.Errorf("sidecar_config.json must contain the real model URL, got: %s", sidecarCfg)
				}
			} else if tc.wantSecretBackedProxy {
				var sidecar config.SidecarConfig
				if err := json.Unmarshal([]byte(sidecarCfg), &sidecar); err != nil {
					t.Fatalf("unmarshal sidecar config: %v", err)
				}
				if sidecar.Model == nil || sidecar.Model.AuthSecretMountPath == "" || sidecar.Model.URL != "" {
					t.Fatal("expected Secret-backed proxy without a default URL")
				}
				// the job spec's model URL stays empty: role-aware adapters resolve
				// the endpoint from <role>_url in the internal ref secret
				var jobSpec shared.JobSpec
				if err := json.Unmarshal([]byte(cm.Data["job.json"]), &jobSpec); err != nil {
					t.Fatalf("unmarshal job.json: %v", err)
				}
				if jobSpec.Model == nil || jobSpec.Model.URL != "" {
					t.Errorf("job.json model URL must stay empty for role-endpoint-only jobs, got: %+v", jobSpec.Model)
				}
			} else {
				// pre-recorded-data jobs: no sidecar model proxy configured
				if strings.Contains(sidecarCfg, "model") {
					t.Errorf("sidecar_config.json must not have model config when model URL is empty, got: %s", sidecarCfg)
				}
			}
			if tc.wantAuthMountInSidecarCfg && !strings.Contains(sidecarCfg, "auth_secret_mount_path") {
				t.Errorf("sidecar_config.json must have auth_secret_mount_path when secret is configured")
			}
			if !tc.wantAuthMountInSidecarCfg && strings.Contains(sidecarCfg, "auth_secret_mount_path") {
				t.Errorf("sidecar_config.json must not have auth_secret_mount_path when no secret configured")
			}

			// volume presence
			var modelAuthVol, modelInternalAuthVol *corev1.Volume
			for i := range job.Spec.Template.Spec.Volumes {
				v := &job.Spec.Template.Spec.Volumes[i]
				switch v.Name {
				case modelAuthVolumeName:
					modelAuthVol = v
				case modelInternalAuthVolumeName:
					modelInternalAuthVol = v
				}
			}
			if tc.wantModelAuthVol && modelAuthVol == nil {
				t.Errorf("expected model-auth volume (sidecar real secret mount) to be present")
			}
			if !tc.wantModelAuthVol && modelAuthVol != nil {
				t.Errorf("expected no model-auth volume for this case")
			}
			if tc.wantModelInternalAuthVol && modelInternalAuthVol == nil {
				t.Errorf("expected model-auth-internal volume (adapter projected) to be present")
			}
			if !tc.wantModelInternalAuthVol && modelInternalAuthVol != nil {
				t.Errorf("expected no model-auth-internal volume for this case")
			}

			// adapter volume mount path
			if tc.wantModelInternalAuthVol {
				var foundMount bool
				for _, m := range adapterContainer.VolumeMounts {
					if m.Name == modelInternalAuthVolumeName {
						foundMount = true
						if m.MountPath != modelAuthMountPath {
							t.Errorf("adapter mount path: want %q, got %q", modelAuthMountPath, m.MountPath)
						}
					}
				}
				if !foundMount {
					t.Errorf("expected adapter volume mount %s", modelInternalAuthVolumeName)
				}
			}

			// projected source count, ordering, optional flag
			if tc.wantProjectedSources > 0 && modelInternalAuthVol != nil {
				if modelInternalAuthVol.Projected == nil {
					t.Fatalf("model-auth-internal must be a projected volume")
				}
				sources := modelInternalAuthVol.Projected.Sources
				if got := len(sources); got != tc.wantProjectedSources {
					t.Errorf("projected sources: want %d, got %d", tc.wantProjectedSources, got)
				}
				if tc.wantInternalRefFirstSrc && len(sources) >= 1 {
					if sources[0].Secret == nil {
						t.Errorf("sources[0] must be a Secret source (internalRef)")
					} else if sources[0].Secret.Name == secretName {
						t.Errorf("sources[0] must be the internalRef secret, not the real secret %q", secretName)
					}
				}
				if tc.wantRealSecretOptional && len(sources) > 0 {
					last := sources[len(sources)-1]
					if last.Secret == nil {
						t.Errorf("last projected source must be a Secret source (real secret)")
					} else if last.Secret.Optional == nil || !*last.Secret.Optional {
						t.Errorf("real-secret projection must have optional:true so absent keys are silently skipped")
					}
				}
			}

			// ephemeral internalModelRef secret
			secrets, err := clientset.CoreV1().Secrets("default").List(context.Background(), metav1.ListOptions{})
			if err != nil {
				t.Fatalf("list secrets: %v", err)
			}
			var refSecret *corev1.Secret
			for i := range secrets.Items {
				if strings.Contains(secrets.Items[i].Name, "-model-ref") {
					refSecret = &secrets.Items[i]
					break
				}
			}
			if tc.wantInternalRefSecret && refSecret == nil {
				t.Errorf("expected ephemeral internalModelRef secret to be created")
			}
			if !tc.wantInternalRefSecret && refSecret != nil {
				t.Errorf("expected no ephemeral internalModelRef secret, found %q", refSecret.Name)
			}
			// ref key values
			for _, rk := range tc.refKeys {
				if refSecret == nil {
					t.Errorf("cannot check ref key %q: ref secret not created", rk.key)
					continue
				}
				if got := string(refSecret.Data[rk.key]); got != rk.want {
					t.Errorf("ref secret key %q: want %q, got %q", rk.key, rk.want, got)
				}
			}
			// raw credentials must never appear in the ref secret
			if refSecret != nil {
				for key, value := range tc.secretData {
					if strings.HasSuffix(key, modelURLSuffix) && strings.TrimSpace(string(value)) == "" {
						if _, ok := refSecret.Data[key]; ok {
							t.Errorf("blank role URL %q must not appear in the internalModelRef secret", key)
						}
					}
				}
				for _, forbidden := range []string{"ca_cert", "hf-token"} {
					if _, ok := refSecret.Data[forbidden]; ok {
						t.Errorf("%q must not appear in the internalModelRef secret", forbidden)
					}
				}
			}

			// passthrough keys declared in the real-secret Items projection
			if len(tc.passthroughItemKeys) > 0 && modelInternalAuthVol != nil && modelInternalAuthVol.Projected != nil {
				itemSet := map[string]bool{}
				for _, src := range modelInternalAuthVol.Projected.Sources {
					if src.Secret != nil && src.Secret.Name == secretName {
						for _, item := range src.Secret.Items {
							itemSet[item.Key] = true
						}
					}
				}
				for _, key := range tc.passthroughItemKeys {
					if !itemSet[key] {
						t.Errorf("expected key %q declared in real-secret projection Items", key)
					}
				}
			}

			// no legacy MODEL_AUTH_* env vars on adapter container
			for _, env := range adapterContainer.Env {
				if strings.HasPrefix(env.Name, "MODEL_AUTH_") {
					t.Errorf("legacy env var %q must not be set on adapter container", env.Name)
				}
			}

			// Isolation invariants: adapter must never have the SA token or raw credentials mounts.
			// evalhub-sa-token is projected only to the sidecar so the adapter cannot read it.
			// model-auth (raw real secret) is mounted only in the sidecar; the adapter gets the
			// synthetic model-auth-internal (ref tokens + optional passthrough) instead.
			for _, m := range adapterContainer.VolumeMounts {
				if m.Name == evalhubSAVolumeName {
					t.Errorf("adapter must never have the SA token volume mounted (name %q)", m.Name)
				}
				if m.Name == modelAuthVolumeName {
					t.Errorf("adapter must never have the raw model-auth secret mounted (name %q); it should get model-auth-internal instead", m.Name)
				}
			}

			// Verify AutomountServiceAccountToken=false on the pod spec — this is the mechanism
			// that prevents Kubernetes from auto-mounting the default SA token onto the adapter.
			if job.Spec.Template.Spec.AutomountServiceAccountToken == nil || *job.Spec.Template.Spec.AutomountServiceAccountToken {
				t.Errorf("pod AutomountServiceAccountToken must be explicitly false to prevent adapter SA token access")
			}

			// Sidecar always has the SA token mount (needed for eval-hub API callbacks on all jobs;
			// also used for model SA token injection when auth is configured).
			sidecarContainer := findContainer(job.Spec.Template.Spec.InitContainers, sidecarContainerName)
			if sidecarContainer == nil {
				t.Fatalf("expected sidecar init container to be present")
			}
			var sidecarHasSAToken bool
			for _, m := range sidecarContainer.VolumeMounts {
				if m.Name == evalhubSAVolumeName {
					sidecarHasSAToken = true
				}
			}
			if !sidecarHasSAToken {
				t.Errorf("sidecar must always have evalhub-sa-token mounted")
			}
			// sidecar must NOT have model-auth-internal (adapter's synthetic volume)
			if tc.wantModelAuthVol {
				for _, m := range sidecarContainer.VolumeMounts {
					if m.Name == modelInternalAuthVolumeName {
						t.Errorf("sidecar must never have the model-auth-internal (adapter) volume mounted")
					}
				}
			}
		})
	}
}

func (*fakeStorage) UpdateEvaluationJobOCI(_ string, _ *api.OCIProcessingStatus, _, _ *api.OCIArtifactReference) error {
	return nil
}

func TestBuildGenerationJobRejectsMissingOrChangedGuardrailPolicy(t *testing.T) {
	settings := guardrailstest.Settings()
	job, err := generation.NewJob("generation-job", "tenant-a", "user-a", api.CollectionGenerationRequest{
		EvaluationGoal: "Assess safe tool use",
		Model:          api.ModelRef{URL: "http://model.example/v1", Name: "generator"},
	}, "runner:v1", loop.DefaultPresets()[loop.EffortStandard], "", 24*time.Hour, time.Now().UTC(),
		&generation.GuardrailSnapshot{Mode: guardrails.Required, PolicyVersion: settings.Policy.Version})
	if err != nil {
		t.Fatal(err)
	}
	provider := generation.RuntimeProviderForJob(&job.EvaluationJobConfig)
	cfg := testJobServiceConfig()
	if _, err := buildJobConfig(job, provider, &job.Benchmarks[0], 0, cfg, nil); err == nil || !strings.Contains(err.Error(), "no longer match the admitted policy") {
		t.Fatalf("missing policy returned %v", err)
	}
	settings.Policy.Version = "fixture-v2"
	cfg.Generation = &config.GenerationConfig{Guardrails: settings}
	if _, err := buildJobConfig(job, provider, &job.Benchmarks[0], 0, cfg, nil); err == nil || !strings.Contains(err.Error(), "no longer match the admitted policy") {
		t.Fatalf("changed policy returned %v", err)
	}
	job.Benchmarks[0].Parameters[generation.ConfigParameter] = "malformed snapshot"
	if _, err := buildJobConfig(job, provider, &job.Benchmarks[0], 0, cfg, nil); err == nil || !strings.Contains(err.Error(), "snapshot is malformed") {
		t.Fatalf("malformed snapshot returned %v", err)
	}
}
