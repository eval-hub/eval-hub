package k8s

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/eval_hub/postprocessing"
	"github.com/eval-hub/eval-hub/internal/eval_hub/runtimes/shared"
	"github.com/eval-hub/eval-hub/pkg/api"
	corev1 "k8s.io/api/core/v1"
)

func testSidecarConfig() *config.SidecarConfig {
	return &config.SidecarConfig{SidecarContainer: &config.SidecarContainerConfig{Image: "registry.example.com/evalhub/runtime:test"}}
}

func testJobServiceConfig() *config.Config {
	return &config.Config{Sidecar: testSidecarConfig()}
}

func TestTestDataSizeLimitFromServiceConfig(t *testing.T) {
	providerID := "provider-1"
	providers := sampleProviders(providerID)
	provider := providers[providerID]
	noTestData := sampleEvaluation(providerID)

	withS3 := sampleEvaluation(providerID)
	withS3.Benchmarks[0].TestDataRef = &api.TestDataRef{S3: &api.S3TestDataRef{Bucket: "bucket-1", Key: "k", SecretRef: "s3-secret"}}

	withPVC := sampleEvaluation(providerID)
	withPVC.Benchmarks[0].TestDataRef = &api.TestDataRef{PVC: &api.PVCTestDataRef{ClaimName: "claim-1"}}

	// Default: no service init config keeps the historic 5Gi cap.
	cfg, err := buildJobConfig(noTestData, &provider, &noTestData.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig: %v", err)
	}
	if cfg.testDataSizeLimit != defaultTestDataEmptyDirSizeLimit {
		t.Fatalf("default sizeLimit = %q, want %q", cfg.testDataSizeLimit, defaultTestDataEmptyDirSizeLimit)
	}

	// Configured: service.init.test_data_size_limit overrides the cap.
	serviceConfig := &config.Config{
		Sidecar: testSidecarConfig(),
		Service: &config.ServiceConfig{Init: config.ServiceInitConfig{TestDataSizeLimit: "20Gi"}},
	}
	cfg, err = buildJobConfig(noTestData, &provider, &noTestData.Benchmarks[0], 0, serviceConfig, nil)
	if err != nil {
		t.Fatalf("buildJobConfig: %v", err)
	}
	if cfg.testDataSizeLimit != "20Gi" {
		t.Fatalf("configured sizeLimit = %q, want 20Gi", cfg.testDataSizeLimit)
	}

	// Invalid quantities fail job creation only when the job stages data into
	// the size-limited emptyDir (here: S3 test data).
	for _, invalid := range []string{"banana", "-5Gi", "0", "20GB"} {
		badConfig := &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{Init: config.ServiceInitConfig{TestDataSizeLimit: invalid}},
		}
		_, err := buildJobConfig(withS3, &provider, &withS3.Benchmarks[0], 0, badConfig, nil)
		if err == nil || !strings.Contains(err.Error(), "test_data_size_limit") {
			t.Fatalf("invalid sizeLimit %q with S3 test data: expected test_data_size_limit error, got: %v", invalid, err)
		}
	}

	// Jobs that never create the emptyDir are unaffected by a stray value:
	// no test data at all and PVC-backed test data both build fine.
	badConfig := &config.Config{
		Sidecar: testSidecarConfig(),
		Service: &config.ServiceConfig{Init: config.ServiceInitConfig{TestDataSizeLimit: "20GB"}},
	}
	for name, evaluation := range map[string]*api.EvaluationJobResource{
		"no test data":  noTestData,
		"pvc test data": withPVC,
	} {
		cfg, err := buildJobConfig(evaluation, &provider, &evaluation.Benchmarks[0], 0, badConfig, nil)
		if err != nil {
			t.Fatalf("%s: buildJobConfig with an invalid sizeLimit must not fail: %v", name, err)
		}
		if cfg.testDataSizeLimit != "20GB" {
			t.Fatalf("%s: sizeLimit = %q, want the configured value carried through unused", name, cfg.testDataSizeLimit)
		}
	}
}

func testPostProcessingProvider(t *testing.T) *api.ProviderResource {
	t.Helper()
	t.Setenv("EVALHUB_POST_PROCESSING_IMAGE", "registry.example.com/evalhub/post-processor:test")
	return postprocessing.RuntimeProvider()
}

func TestSidecarImageMustBeConfigured(t *testing.T) {
	for name, cfg := range map[string]*config.Config{
		"nil config":   nil,
		"no sidecar":   {},
		"no container": {Sidecar: &config.SidecarConfig{}},
		"blank image":  {Sidecar: &config.SidecarConfig{SidecarContainer: &config.SidecarContainerConfig{Image: "  "}}},
	} {
		t.Run(name, func(t *testing.T) {
			image, _, err := sidecarImageAndResources(cfg)
			if image != "" || err == nil || !strings.Contains(err.Error(), "sidecar.sidecar_container.image") {
				t.Fatalf("got image %q, error %v; want missing configuration error", image, err)
			}
		})
	}

	cfg := testJobServiceConfig()
	want := cfg.Sidecar.SidecarContainer.Image
	cfg.Sidecar.SidecarContainer.Image = " " + want + " "
	got, resources, err := sidecarImageAndResources(cfg)
	if err != nil || got != want || !reflect.DeepEqual(resources, defaultSidecarResourceRequirements()) {
		t.Fatalf("got image %q, resources %v, error %v; want %q and default resources", got, resources, err, want)
	}
}

func TestPostProcessorPVCConfigsEdgeCases(t *testing.T) {
	validColumns := api.CalibrationDataConfig{
		Format:  "jsonl",
		Columns: api.CalibrationDataColumns{Label: "label", Prediction: "prediction"},
	}
	tests := []struct {
		name    string
		job     *api.EvaluationJobResource
		want    []postProcessorPVCConfig
		wantErr string
	}{
		{name: "nil job"},
		{name: "ordinary evaluation", job: &api.EvaluationJobResource{EvaluationJobConfig: api.EvaluationJobConfig{Name: "evaluation"}}},
		{
			name: "malformed post-processing operations",
			job: &api.EvaluationJobResource{EvaluationJobConfig: api.EvaluationJobConfig{Benchmarks: []api.EvaluationBenchmarkConfig{{
				ProviderID: postprocessing.ProviderID,
				Ref:        api.Ref{ID: postprocessing.BenchmarkID},
			}}}},
			wantErr: "read post-processing calibration data refs",
		},
		{
			name: "non PVC calibration references are ignored",
			job: postProcessorPVCJobForEdgeCases([]api.CalibrationDataRef{{
				S3: &api.S3TestDataRef{Bucket: "calibration", Key: "labels", SecretRef: "s3-secret"}, DataConfig: validColumns,
			}}),
		},
		{
			name: "PVC claims share volumes but preserve reference mounts",
			job: postProcessorPVCJobForEdgeCases([]api.CalibrationDataRef{
				{PVC: &api.PVCTestDataRef{ClaimName: " calibration-a "}, DataConfig: validColumns},
				{PVC: &api.PVCTestDataRef{ClaimName: "calibration-a"}, DataConfig: validColumns},
				{PVC: &api.PVCTestDataRef{ClaimName: "calibration-b"}, DataConfig: validColumns},
			}),
			want: []postProcessorPVCConfig{
				{sourceName: "calibration-0", claimName: "calibration-a", volumeName: postProcessorCalibrationPVCVolumeNamePrefix + "0", mountPath: shared.PostProcessorPVCRoot + "/calibration-0"},
				{sourceName: "calibration-1", claimName: "calibration-a", volumeName: postProcessorCalibrationPVCVolumeNamePrefix + "0", mountPath: shared.PostProcessorPVCRoot + "/calibration-1"},
				{sourceName: "calibration-2", claimName: "calibration-b", volumeName: postProcessorCalibrationPVCVolumeNamePrefix + "1", mountPath: shared.PostProcessorPVCRoot + "/calibration-2"},
			},
		},
		{
			name:    "empty PVC claim is rejected",
			job:     postProcessorPVCJobForEdgeCases([]api.CalibrationDataRef{{PVC: &api.PVCTestDataRef{ClaimName: "  "}, DataConfig: validColumns}}),
			wantErr: "claim_name is required",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := postProcessorPVCConfigs(test.job)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("postProcessorPVCConfigs() error = %v, want it to contain %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("postProcessorPVCConfigs() error = %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("postProcessorPVCConfigs() = %#v, want %#v", got, test.want)
			}
		})
	}
}

func postProcessorPVCJobForEdgeCases(refs []api.CalibrationDataRef) *api.EvaluationJobResource {
	request := &api.StandalonePostProcessingRequest{
		Operations: api.StandalonePostProcessingOperations{ConfidenceInterval: &api.StandaloneConfidenceIntervalConfig{
			ConfidenceIntervalConfigCommon: api.ConfidenceIntervalConfigCommon{
				CalibrationDataRef: refs,
				SignificanceLevel:  0.05,
			},
			ResultsDataRef: &api.PostProcessingResultsDataRef{EvalJob: &api.EvaluationJobDataRef{ID: "source"}},
		}},
	}
	return &api.EvaluationJobResource{EvaluationJobConfig: *postprocessing.ToEvaluationJob(request)}
}

func TestPostProcessingJobRequiresConfiguredAdapterImage(t *testing.T) {
	t.Setenv("EVALHUB_POST_PROCESSING_IMAGE", "")
	job := postProcessorPVCJobForEdgeCases(nil)
	cfg, err := buildJobConfig(job, postprocessing.RuntimeProvider(), &job.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if cfg != nil || err == nil || !strings.Contains(err.Error(), "EVALHUB_POST_PROCESSING_IMAGE") {
		t.Fatalf("got config %v, error %v; want missing post-processing image error", cfg, err)
	}
}

func TestBuildJobConfigRejectsInvalidPostProcessorPVCs(t *testing.T) {
	malformed := postProcessorPVCJobForEdgeCases(nil)
	malformed.Benchmarks[0].Parameters["operations"] = "invalid"
	missingOperation := postProcessorPVCJobForEdgeCases(nil)
	missingOperation.Benchmarks[0].Parameters["operations"] = api.StandalonePostProcessingOperations{}
	tests := []struct {
		name    string
		job     *api.EvaluationJobResource
		wantErr string
	}{
		{name: "malformed operations", job: malformed, wantErr: "read post-processing calibration data refs: decode post-processing operations"},
		{name: "missing confidence interval", job: missingOperation, wantErr: "read post-processing calibration data refs: post-processing job has no supported operations"},
		{
			name:    "blank calibration claim",
			job:     postProcessorPVCJobForEdgeCases([]api.CalibrationDataRef{{PVC: &api.PVCTestDataRef{ClaimName: " "}}}),
			wantErr: "claim_name is required",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg, err := buildJobConfig(test.job, testPostProcessingProvider(t), &test.job.Benchmarks[0], 0, testJobServiceConfig(), nil)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("buildJobConfig() error = %v, want it to contain %q", err, test.wantErr)
			}
			if cfg != nil {
				t.Fatalf("buildJobConfig() returned a config for invalid calibration data: %#v", cfg)
			}
		})
	}
}

func TestBuildJobConfigDefaults(t *testing.T) {
	callbackURL := "http://localhost:8080"
	benchmark := api.EvaluationBenchmarkConfig{
		Ref: api.Ref{ID: "bench-1"},
		Parameters: map[string]any{
			"num_examples": 50,
			"max_tokens":   128,
			"temperature":  0.2,
		},
	}
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource:           api.Resource{ID: "job-123"},
			MLFlowExperimentID: "",
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				benchmark,
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.mlflowCABundleConfigMap != "" {
		t.Fatalf("expected empty mlflowCABundleConfigMap without instance name, got %q", cfg.mlflowCABundleConfigMap)
	}
	if cfg.jobID != "job-123" {
		t.Fatalf("expected job id to be set")
	}
	if cfg.adapterImage != "adapter:latest" {
		t.Fatalf("expected adapter image to be set")
	}
	if cfg.adapterPullPolicy != corev1.PullIfNotPresent {
		t.Fatalf("expected default adapterPullPolicy to be IfNotPresent, got %q", cfg.adapterPullPolicy)
	}
	if cfg.namespace == "" {
		t.Fatalf("expected namespace to be set")
	}
	if cfg.cpuRequest != defaultCPURequest {
		t.Fatalf("expected cpu request %s, got %s", defaultCPURequest, cfg.cpuRequest)
	}
	if cfg.memoryRequest != defaultMemoryRequest {
		t.Fatalf("expected memory request %s, got %s", defaultMemoryRequest, cfg.memoryRequest)
	}
	if cfg.cpuLimit != defaultCPULimit {
		t.Fatalf("expected cpu limit %s, got %s", defaultCPULimit, cfg.cpuLimit)
	}
	if cfg.memoryLimit != defaultMemoryLimit {
		t.Fatalf("expected memory limit %s, got %s", defaultMemoryLimit, cfg.memoryLimit)
	}

	spec := cfg.jobSpec
	jobID := spec.JobID
	if jobID != "job-123" {
		t.Fatalf("expected job spec json id to be %q, got %v", "job-123", jobID)
	}
	benchmarkID := spec.BenchmarkID
	if benchmarkID != "bench-1" {
		t.Fatalf("expected job spec json benchmark_id to be %q, got %v", "bench-1", benchmarkID)
	}
	numExamples := spec.NumExamples
	if numExamples == nil || *numExamples != 50 {
		t.Fatalf("expected job spec json num_examples to be %d, got %v", 50, numExamples)
	}
	parameters := spec.Parameters

	if _, exists := parameters["num_examples"]; exists {
		t.Fatalf("expected parameters not to include num_examples")
	}
	if parameters["max_tokens"] != 128 {
		t.Fatalf("expected parameters.max_tokens to be %d, got %v", 128, parameters["max_tokens"])
	}
	if parameters["temperature"] != 0.2 {
		t.Fatalf("expected parameters.temperature to be 0.2, got %v", parameters["temperature"])
	}
	callback := spec.CallbackURL
	if callback == nil || *callback != callbackURL {
		t.Fatalf("expected job spec json callback_url to be %q, got %v", callbackURL, callback)
	}
}

func TestBuildJobConfigSetsMLFlowCABundleFromInstanceName(t *testing.T) {
	t.Setenv(evalHubInstanceNameEnv, "my-evalhub")
	t.Setenv(mlflowTrackingURIEnv, "https://mlflow.example:443")

	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-mlflow-ca", Tenant: "team-a"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{Ref: api.Ref{ID: "bench-1"}},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	// Bundle ConfigMap is resolved later via cluster lookup, not from MLFLOW_CA_CERT_PATH.
	if cfg.mlflowCABundleConfigMap != "" {
		t.Fatalf("mlflowCABundleConfigMap = %q, want empty until ConfigMap existence is confirmed", cfg.mlflowCABundleConfigMap)
	}
	if cfg.serviceCAConfigMap != "my-evalhub"+serviceCAConfigMapSuffix {
		t.Fatalf("serviceCAConfigMap = %q", cfg.serviceCAConfigMap)
	}
	if cfg.evalHubInstanceName != "my-evalhub" {
		t.Fatalf("evalHubInstanceName = %q", cfg.evalHubInstanceName)
	}
}

func TestMLFlowCABundleConfigMapName(t *testing.T) {
	if got := mlflowCABundleConfigMapName("my-evalhub"); got != "my-evalhub"+mlflowCABundleCMSuffix {
		t.Fatalf("got %q", got)
	}
}

func TestBuildJobConfigUsesBaseURL(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-123"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{Ref: api.Ref{ID: "bench-1"}},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}
	serviceConfig := &config.Config{
		Sidecar: &config.SidecarConfig{BaseURL: "http://localhost:9090", SidecarContainer: testSidecarConfig().SidecarContainer},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, serviceConfig, nil)
	if err != nil {
		t.Fatalf("buildJobConfig() = %v, want nil error", err)
	}
	if cfg.sidecarBaseURL != "http://localhost:9090" {
		t.Fatalf("sidecarBaseURL = %q, want http://localhost:9090", cfg.sidecarBaseURL)
	}
}

func TestBuildJobConfigModelAuthSecretRefPresent(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-789"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
				Auth: &api.ModelAuth{SecretRef: "my-secret"},
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref: api.Ref{ID: "bench-1"},
				},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.modelAuthSecretRef != "my-secret" {
		t.Fatalf("expected modelAuthSecretRef %q, got %q", "my-secret", cfg.modelAuthSecretRef)
	}
}

func TestBuildJobConfigModelAuthSecretRefEmptyWhenNil(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-790"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref: api.Ref{ID: "bench-1"},
				},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.modelAuthSecretRef != "" {
		t.Fatalf("expected modelAuthSecretRef to be empty, got %q", cfg.modelAuthSecretRef)
	}
}

func TestBuildJobConfigTestDataS3(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-901"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref: api.Ref{ID: "bench-1"},
					TestDataRef: &api.TestDataRef{
						S3: &api.S3TestDataRef{
							Bucket:    "bucket-1",
							Key:       "/a/b",
							SecretRef: "s3-secret",
						},
					},
				},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}

	serviceConfig := &config.Config{
		Sidecar: testSidecarConfig(),
		Service: &config.ServiceConfig{Init: config.ServiceInitConfig{TestDataTimeout: 45 * time.Minute}},
	}
	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, serviceConfig, nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.testDataS3.bucket != "bucket-1" {
		t.Fatalf("expected testDataS3Bucket %q, got %q", "bucket-1", cfg.testDataS3.bucket)
	}
	if cfg.testDataS3.key != "/a/b" {
		t.Fatalf("expected testDataS3Key %q, got %q", "/a/b", cfg.testDataS3.key)
	}
	if cfg.testDataS3.secretRef != "s3-secret" {
		t.Fatalf("expected testDataS3SecretRef %q, got %q", "s3-secret", cfg.testDataS3.secretRef)
	}
	if cfg.testDataInitTimeout != 45*time.Minute {
		t.Fatalf("expected testDataInitTimeout %v, got %v", 45*time.Minute, cfg.testDataInitTimeout)
	}
}

func TestBuildJobConfigAllowsNumExamplesOnly(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource:           api.Resource{ID: "job-456"},
			MLFlowExperimentID: "",
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref:        api.Ref{ID: "bench-1"},
					Parameters: map[string]any{"num_examples": 10},
				},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("expected no error for num_examples-only parameters, got %v", err)
	}

	spec := cfg.jobSpec
	numExamples := spec.NumExamples
	if numExamples == nil || *numExamples != 10 {
		t.Fatalf("expected job spec json num_examples to be %d, got %v", 10, numExamples)
	}

	parameters := spec.Parameters

	if len(parameters) != 0 {
		t.Fatalf("expected empty parameters, got %v", parameters)
	}
}

func TestBuildJobConfigMissingRuntime(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource:           api.Resource{ID: "job-123"},
			MLFlowExperimentID: "",
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{},
		},
	}

	_, err := buildJobConfig(evaluation, provider, &api.EvaluationBenchmarkConfig{}, 0, testJobServiceConfig(), nil)
	if err == nil {
		t.Fatalf("expected error for missing runtime")
	}
}

func TestBuildJobConfigMissingAdapterImage(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource:           api.Resource{ID: "job-123"},
			MLFlowExperimentID: "",
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{},
		},
	}

	_, err := buildJobConfig(evaluation, provider, nil, 0, testJobServiceConfig(), nil)
	if err == nil {
		t.Fatalf("expected error for missing adapter image")
	}
}

func TestBuildJobConfigAllowsEmptyBenchmarkConfig(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource:           api.Resource{ID: "job-123"},
			MLFlowExperimentID: "",
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref: api.Ref{ID: "bench-1"},
				},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("expected no error for empty parameters, got %v", err)
	}

	spec := cfg.jobSpec
	parameters := spec.Parameters

	if len(parameters) != 0 {
		t.Fatalf("expected empty parameters, got %v", parameters)
	}
}

func TestBuildJobConfigWithOCIExports(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-oci"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref:        api.Ref{ID: "bench-1"},
					Parameters: map[string]any{},
				},
			},
			Exports: &api.EvaluationExports{
				OCI: &api.EvaluationExportsOCI{
					Coordinates: api.OCICoordinates{
						OCIHost:       "quay.io",
						OCIRepository: "my-org/my-repo",
						OCITag:        "eval-123",
					},
					K8s: &api.OCIConnectionConfig{
						Connection: "my-pull-secret",
					},
				},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}

	// ociCredentialsSecret should be extracted from k8s.connection
	if cfg.ociCredentialsSecret != "my-pull-secret" {
		t.Fatalf("expected ociCredentialsSecret %q, got %q", "my-pull-secret", cfg.ociCredentialsSecret)
	}

	// jobSpecJSON should contain coordinates but NOT k8s connection

	spec := cfg.jobSpec
	exports := spec.Exports
	if exports == nil {
		t.Fatalf("expected exports object, got %v", exports)
	}
	oci := exports.OCI
	if oci == nil {
		t.Fatalf("expected exports.oci, got %v", oci)
	}
	coords := oci.Coordinates

	if coords.OCIHost != "quay.io" {
		t.Fatalf("expected oci_host %q, got %v", "quay.io", coords.OCIHost)
	}
	if coords.OCIRepository != "my-org/my-repo" {
		t.Fatalf("expected oci_repository %q, got %v", "my-org/my-repo", coords.OCIRepository)
	}

	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "oci_tag") || evaluation.Exports.OCI.Coordinates.OCITag != "eval-123" {
		t.Fatalf("adapter tag override or mutated stored prefix: %s", data)
	}
}

func TestNumExamplesFromParametersTypes(t *testing.T) {
	tests := []struct {
		name       string
		parameters map[string]any
		want       *int
	}{
		{"nil map", nil, nil},
		{"missing", map[string]any{"other": 1}, nil},
		{"int", map[string]any{"num_examples": 3}, intPtr(3)},
		{"int32", map[string]any{"num_examples": int32(4)}, intPtr(4)},
		{"int64", map[string]any{"num_examples": int64(5)}, intPtr(5)},
		{"float64", map[string]any{"num_examples": float64(6)}, intPtr(6)},
		{"invalid", map[string]any{"num_examples": "bad"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := shared.NumExamplesFromParameters(tt.parameters)
			if tt.want == nil && got != nil {
				t.Fatalf("expected nil, got %v", *got)
			}
			if tt.want != nil && (got == nil || *got != *tt.want) {
				if got == nil {
					t.Fatalf("expected %d, got nil", *tt.want)
				}
				t.Fatalf("expected %d, got %d", *tt.want, *got)
			}
		})
	}
}

func TestCopyParamsCreatesCopy(t *testing.T) {
	original := map[string]any{"num_examples": 1, "temp": 0.2}
	copied := shared.CopyParams(original)
	if len(copied) != len(original) {
		t.Fatalf("expected copy size %d, got %d", len(original), len(copied))
	}
	copied["temp"] = 0.3
	if original["temp"] == copied["temp"] {
		t.Fatalf("expected copy to be independent of original")
	}
}

func TestResolveNamespaceUsesConfigured(t *testing.T) {
	ns := resolveNamespace("my-tenant")
	if ns != "my-tenant" {
		t.Fatalf("expected %q, got %q", "my-tenant", ns)
	}
}

func TestResolveNamespaceEmptyFallsBack(t *testing.T) {
	ns := resolveNamespace("")
	if ns == "" {
		t.Fatalf("expected non-empty fallback namespace")
	}
}

func TestBuildJobConfigUsesTenantNamespace(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-tenant", Tenant: "team-a"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{Ref: api.Ref{ID: "bench-1"}},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.namespace != "team-a" {
		t.Fatalf("expected namespace %q, got %q", "team-a", cfg.namespace)
	}
}

func TestBuildJobConfigEmptyTenantFallsBack(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-no-tenant"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{Ref: api.Ref{ID: "bench-1"}},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.namespace == "" {
		t.Fatalf("expected non-empty fallback namespace when tenant is empty")
	}
}

func TestBuildJobConfigKueueQueueNameFromHardwareProfile(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-kueue"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{Ref: api.Ref{ID: "bench-1"}},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}
	profile := &hardwareProfileResources{
		schedulingType: hardwareProfileSchedulingQueue,
		queueName:      "my-queue",
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), profile)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.queueKind != "kueue" || cfg.queueName != "my-queue" {
		t.Fatalf("expected queueKind kueue and queueName my-queue, got kind %q name %q", cfg.queueKind, cfg.queueName)
	}
}

func TestBuildJobConfigKueueQueueNameFromHardwareConfig(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-hw-queue"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref: api.Ref{ID: "bench-1"},
					HardwareConfig: &api.BenchmarkHardwareConfig{
						Queue: &api.QueueConfig{
							Kind: "kueue",
							Name: "eval-queue",
						},
					},
				},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
					GPU: &api.GPUConfig{
						Resource: "nvidia.com/gpu",
						Count:    1,
						NodeSelector: map[string]string{
							"nvidia.com/gpu.product": "A100",
						},
					},
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.queueKind != "kueue" || cfg.queueName != "eval-queue" {
		t.Fatalf("expected queueKind kueue and queueName eval-queue, got kind %q name %q", cfg.queueKind, cfg.queueName)
	}
	if cfg.nodeSelector != nil {
		t.Fatalf("expected nil nodeSelector when hardware_config.queue is set, got %v", cfg.nodeSelector)
	}
}

func TestBuildJobConfigKueueQueueNameFromEvaluationQueue(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-eval-queue"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{Ref: api.Ref{ID: "bench-1"}},
			},
			Queue: &api.QueueConfig{
				Kind: "kueue",
				Name: "eval-queue",
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
					GPU: &api.GPUConfig{
						Resource: "nvidia.com/gpu",
						Count:    1,
						NodeSelector: map[string]string{
							"nvidia.com/gpu.product": "A100",
						},
					},
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.queueKind != "kueue" || cfg.queueName != "eval-queue" {
		t.Fatalf("expected queueKind kueue and queueName eval-queue, got kind %q name %q", cfg.queueKind, cfg.queueName)
	}
	if cfg.nodeSelector != nil {
		t.Fatalf("expected nil nodeSelector when evaluation.queue is set, got %v", cfg.nodeSelector)
	}
}

func TestBuildJobConfigUsesEvaluationHardwareConfigFallback(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-eval-hw"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{URL: "http://model", Name: "model"},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{Ref: api.Ref{ID: "bench-1"}},
			},
			HardwareConfig: &api.BenchmarkHardwareConfig{
				Queue:  &api.QueueConfig{Kind: "kueue", Name: "fallback-queue"},
				CPU:    &api.HardwareResourceQuantity{Request: "1", Limit: "2"},
				Memory: &api.HardwareResourceQuantity{Request: "1Gi", Limit: "2Gi"},
			},
			// Deprecated queue must not win when evaluation.hardware_config is set.
			Queue: &api.QueueConfig{Kind: "kueue", Name: "legacy-queue"},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image:         "adapter:latest",
					CPURequest:    "100m",
					MemoryRequest: "128Mi",
					CPULimit:      "200m",
					MemoryLimit:   "256Mi",
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.queueKind != "kueue" || cfg.queueName != "fallback-queue" {
		t.Fatalf("expected evaluation.hardware_config.queue, got kind %q name %q", cfg.queueKind, cfg.queueName)
	}
	if cfg.cpuRequest != "1" || cfg.cpuLimit != "2" {
		t.Fatalf("cpu = %s/%s, want 1/2", cfg.cpuRequest, cfg.cpuLimit)
	}
	if cfg.memoryRequest != "1Gi" || cfg.memoryLimit != "2Gi" {
		t.Fatalf("memory = %s/%s, want 1Gi/2Gi", cfg.memoryRequest, cfg.memoryLimit)
	}
}

func TestBuildJobConfigBenchmarkHardwareConfigTakesPrecedenceOverEvaluationFallback(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-bench-hw-wins"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{URL: "http://model", Name: "model"},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref: api.Ref{ID: "bench-1"},
					HardwareConfig: &api.BenchmarkHardwareConfig{
						Queue: &api.QueueConfig{Kind: "kueue", Name: "bench-queue"},
						CPU:   &api.HardwareResourceQuantity{Request: "3", Limit: "4"},
					},
				},
			},
			HardwareConfig: &api.BenchmarkHardwareConfig{
				Queue: &api.QueueConfig{Kind: "kueue", Name: "fallback-queue"},
				CPU:   &api.HardwareResourceQuantity{Request: "1", Limit: "2"},
			},
			Queue: &api.QueueConfig{Kind: "kueue", Name: "legacy-queue"},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{Image: "adapter:latest"},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.queueName != "bench-queue" {
		t.Fatalf("queueName = %q, want bench-queue", cfg.queueName)
	}
	if cfg.cpuRequest != "3" || cfg.cpuLimit != "4" {
		t.Fatalf("cpu = %s/%s, want 3/4 from benchmark.hardware_config", cfg.cpuRequest, cfg.cpuLimit)
	}
}

func TestBuildJobConfigHardwareProfileQueueTakesPrecedenceOverEvaluationQueue(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-profile-over-eval-queue"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{URL: "http://model", Name: "model"},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{Ref: api.Ref{ID: "bench-1"}},
			},
			Queue: &api.QueueConfig{Kind: "kueue", Name: "eval-queue"},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{Image: "adapter:latest"},
			},
		},
	}
	profile := &hardwareProfileResources{
		schedulingType: hardwareProfileSchedulingQueue,
		queueName:      "profile-queue",
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), profile)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.queueKind != "kueue" || cfg.queueName != "profile-queue" {
		t.Fatalf("expected hardware profile queue to win, got kind %q name %q", cfg.queueKind, cfg.queueName)
	}
}

func TestBuildJobConfigBenchmarkHardwareConfigTakesPrecedenceOverEvaluationQueue(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-hw-over-eval-queue"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{URL: "http://model", Name: "model"},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref: api.Ref{ID: "bench-1"},
					HardwareConfig: &api.BenchmarkHardwareConfig{
						Queue: &api.QueueConfig{Kind: "kueue", Name: "bench-queue"},
					},
				},
			},
			Queue: &api.QueueConfig{Kind: "kueue", Name: "eval-queue"},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{Image: "adapter:latest"},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.queueName != "bench-queue" {
		t.Fatalf("queueName = %q, want bench-queue", cfg.queueName)
	}
}

func TestApplyQueueIfUnsetDefaultsEmptyKindToKueue(t *testing.T) {
	cfg := &jobConfig{
		nodeSelector: map[string]string{"nvidia.com/gpu.product": "A100"},
		tolerations:  []corev1.Toleration{{Key: "nvidia.com/gpu", Operator: corev1.TolerationOpExists}},
	}
	applyQueueIfUnset(cfg, &api.QueueConfig{Name: "  eval-queue  ", Kind: "  "})
	if cfg.queueKind != "kueue" || cfg.queueName != "eval-queue" {
		t.Fatalf("expected queueKind kueue and queueName eval-queue, got kind %q name %q", cfg.queueKind, cfg.queueName)
	}
	if cfg.nodeSelector != nil || cfg.tolerations != nil {
		t.Fatalf("expected cleared placement constraints, got selector=%v tolerations=%v", cfg.nodeSelector, cfg.tolerations)
	}

	cfg = &jobConfig{}
	applyQueueIfUnset(cfg, &api.QueueConfig{Name: "other-queue", Kind: "custom"})
	if cfg.queueKind != "custom" || cfg.queueName != "other-queue" {
		t.Fatalf("expected preserved custom kind, got kind %q name %q", cfg.queueKind, cfg.queueName)
	}
}

func TestBuildJobConfigHardwareProfileQueueTakesPrecedenceOverHardwareConfigQueue(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-queue-precedence"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref: api.Ref{ID: "bench-1"},
					HardwareConfig: &api.BenchmarkHardwareConfig{
						Queue: &api.QueueConfig{
							Kind: "kueue",
							Name: "eval-queue",
						},
					},
				},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}
	profile := &hardwareProfileResources{
		schedulingType: hardwareProfileSchedulingQueue,
		queueName:      "profile-queue",
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), profile)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.queueKind != "kueue" || cfg.queueName != "profile-queue" {
		t.Fatalf("expected hardware profile queue to win, got kind %q name %q", cfg.queueKind, cfg.queueName)
	}
}

func TestBuildJobConfigKueueQueueNameWhenNoQueue(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-no-queue"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://model",
				Name: "model",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{Ref: api.Ref{ID: "bench-1"}},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.queueKind != "" || cfg.queueName != "" {
		t.Fatalf("expected empty queue kind and name when no queue specified, got kind %q name %q", cfg.queueKind, cfg.queueName)
	}
}

func TestBuildJobConfigBenchmarkIndexPropagated(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-idx"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{URL: "http://model", Name: "m"},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{Ref: api.Ref{ID: "b0"}},
				{Ref: api.Ref{ID: "b1"}},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "p"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{K8s: &api.K8sRuntime{Image: "img:latest"}},
		},
	}

	for _, idx := range []int{0, 1, 5} {
		cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], idx, testJobServiceConfig(), nil)
		if err != nil {
			t.Fatalf("buildJobConfig(%d) error: %v", idx, err)
		}
		if cfg.benchmarkIndex != idx {
			t.Fatalf("expected benchmarkIndex %d, got %d", idx, cfg.benchmarkIndex)
		}
	}
}

func TestRewriteModelURLForSidecar(t *testing.T) {
	tests := []struct {
		name           string
		sidecarBaseURL string
		modelURL       string
		want           string
		wantErr        bool
	}{
		{
			name:           "preserves deep KServe path prefix",
			sidecarBaseURL: "http://localhost:8080",
			modelURL:       "http://llm-inference.apps.example.com/llm/llama-3-1-8b-instruct/v1",
			want:           "http://localhost:8080/llm/llama-3-1-8b-instruct/v1",
		},
		{
			name:           "model URL with no path — no path added",
			sidecarBaseURL: "http://localhost:8080",
			modelURL:       "http://llm-inference.apps.example.com",
			want:           "http://localhost:8080",
		},
		{
			name:           "model URL with /v1 only",
			sidecarBaseURL: "http://localhost:8080",
			modelURL:       "http://llm-inference.apps.example.com/v1",
			want:           "http://localhost:8080/v1",
		},
		{
			name:           "custom sidecar port preserved",
			sidecarBaseURL: "http://localhost:9090",
			modelURL:       "http://llm-inference.apps.example.com/llm/my-model/v1",
			want:           "http://localhost:9090/llm/my-model/v1",
		},
		{
			name:           "trailing slash on model URL stripped",
			sidecarBaseURL: "http://localhost:8080",
			modelURL:       "http://llm-inference.apps.example.com/llm/my-model/v1/",
			want:           "http://localhost:8080/llm/my-model/v1",
		},
		{
			name:           "empty sidecar URL is invalid — missing host",
			sidecarBaseURL: "",
			modelURL:       "http://llm-inference.apps.example.com/v1",
			wantErr:        true,
		},
		{
			name:           "sidecar URL without host is invalid",
			sidecarBaseURL: "/relative/path",
			modelURL:       "http://llm-inference.apps.example.com/v1",
			wantErr:        true,
		},
		{
			name:           "malformed sidecar URL fails url.Parse",
			sidecarBaseURL: "http://host%GG/path",
			modelURL:       "http://llm-inference.apps.example.com/v1",
			wantErr:        true,
		},
		{
			name:           "malformed model URL fails url.Parse",
			sidecarBaseURL: "http://localhost:8080",
			modelURL:       "http://host%GG/v1",
			wantErr:        true,
		},
		{
			name:           "query and fragment from model URL are preserved",
			sidecarBaseURL: "http://localhost:8080",
			modelURL:       "http://llm-inference.apps.example.com/llm/my-model/v1?timeout=30#section",
			want:           "http://localhost:8080/llm/my-model/v1?timeout=30#section",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := rewriteModelURLForSidecar(tc.sidecarBaseURL, tc.modelURL)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("rewriteModelURLForSidecar(%q, %q) = %q, want %q", tc.sidecarBaseURL, tc.modelURL, got, tc.want)
			}
		})
	}
}

func TestRewriteModelURLForSidecarDoesNotLeakMalformedModelURL(t *testing.T) {
	secretURL := "https://user:secret-value@host%GG/v1"
	_, err := rewriteModelURLForSidecar("http://localhost:8080", secretURL)
	if err == nil || strings.Contains(err.Error(), "secret-value") || strings.Contains(err.Error(), secretURL) {
		t.Fatalf("malformed model URL leaked through error: %v", err)
	}
}

func TestBuildJobConfigModelURLPreservesRealURLAndTargetURL(t *testing.T) {
	// buildJobConfig does NOT rewrite model.url — that happens in k8s_runtime.go
	// via rewriteModelURLForSidecar. Verify modelTargetURL holds the real upstream URL
	// and sidecarBaseURL is plain localhost for the runtime to use.
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{Resource: api.Resource{ID: "job-rewrite"}},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{
				URL:  "http://llm-inference.apps.example.com/llm/llama-3-1-8b-instruct/v1",
				Name: "llama-3-1-8b-instruct",
			},
			Benchmarks: []api.EvaluationBenchmarkConfig{{Ref: api.Ref{ID: "bench-1"}}},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{K8s: &api.K8sRuntime{Image: "adapter:latest"}},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig: %v", err)
	}

	// modelTargetURL must hold the real upstream URL for the sidecar proxy config.
	wantTargetURL := "http://llm-inference.apps.example.com/llm/llama-3-1-8b-instruct/v1"
	if cfg.modelTargetURL != wantTargetURL {
		t.Errorf("modelTargetURL = %q, want %q (real upstream)", cfg.modelTargetURL, wantTargetURL)
	}

	// sidecarBaseURL is plain localhost — the runtime rewrites model.url using this + model path.
	if cfg.sidecarBaseURL != "http://localhost:8080" {
		t.Errorf("sidecarBaseURL = %q, want http://localhost:8080", cfg.sidecarBaseURL)
	}
}

func intPtr(value int) *int {
	return &value
}

func TestResolveGPUConfig(t *testing.T) {
	tests := []struct {
		name      string
		gpu       *api.GPUConfig
		wantRes   string
		wantCount int
	}{
		{
			name:      "nil gpu config yields no GPU",
			gpu:       nil,
			wantRes:   "",
			wantCount: 0,
		},
		{
			name:      "zero count yields no GPU",
			gpu:       &api.GPUConfig{Resource: "nvidia.com/gpu", Count: 0},
			wantRes:   "",
			wantCount: 0,
		},
		{
			name:      "nvidia gpu with explicit resource",
			gpu:       &api.GPUConfig{Resource: "nvidia.com/gpu", Count: 2},
			wantRes:   "nvidia.com/gpu",
			wantCount: 2,
		},
		{
			name:      "amd gpu with explicit resource",
			gpu:       &api.GPUConfig{Resource: "amd.com/gpu", Count: 1},
			wantRes:   "amd.com/gpu",
			wantCount: 1,
		},
		{
			name:      "empty resource leaves resource empty",
			gpu:       &api.GPUConfig{Resource: "", Count: 1},
			wantRes:   "",
			wantCount: 1,
		},
		{
			name:      "whitespace-only resource leaves resource empty",
			gpu:       &api.GPUConfig{Resource: "  ", Count: 1},
			wantRes:   "",
			wantCount: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, count := resolveGPUConfig(tc.gpu)
			if res != tc.wantRes {
				t.Errorf("resource = %q, want %q", res, tc.wantRes)
			}
			if count != tc.wantCount {
				t.Errorf("count = %d, want %d", count, tc.wantCount)
			}
		})
	}
}

func TestBuildJobConfigGPU(t *testing.T) {
	benchmark := api.EvaluationBenchmarkConfig{Ref: api.Ref{ID: "bench-1"}}
	newEvaluation := func() *api.EvaluationJobResource {
		return &api.EvaluationJobResource{
			Resource: api.EvaluationResource{Resource: api.Resource{ID: "job-gpu"}},
			EvaluationJobConfig: api.EvaluationJobConfig{
				Model:      &api.ModelRef{URL: "http://model", Name: "model"},
				Benchmarks: []api.EvaluationBenchmarkConfig{benchmark},
			},
		}
	}
	gpuProvider := &api.ProviderResource{
		Resource: api.Resource{ID: "gpu-provider"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
					GPU: &api.GPUConfig{
						Resource:     "nvidia.com/gpu",
						Count:        2,
						NodeSelector: map[string]string{"nvidia.com/gpu.product": "NVIDIA-H100-SXM5-80GB"},
					},
				},
			},
		},
	}
	cpuProvider := &api.ProviderResource{
		Resource: api.Resource{ID: "cpu-provider"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{Image: "adapter:latest"},
			},
		},
	}

	t.Run("gpu config and node_selector propagated when no queue", func(t *testing.T) {
		cfg, err := buildJobConfig(newEvaluation(), gpuProvider, &benchmark, 0, testJobServiceConfig(), nil)
		if err != nil {
			t.Fatalf("buildJobConfig: %v", err)
		}
		if cfg.gpuResource != "nvidia.com/gpu" {
			t.Errorf("gpuResource = %q, want nvidia.com/gpu", cfg.gpuResource)
		}
		if cfg.gpuCount != 2 {
			t.Errorf("gpuCount = %d, want 2", cfg.gpuCount)
		}
		if cfg.nodeSelector["nvidia.com/gpu.product"] != "NVIDIA-H100-SXM5-80GB" {
			t.Errorf("nodeSelector = %v, want H100 label", cfg.nodeSelector)
		}
	})

	t.Run("node_selector suppressed when hardware profile queue is set but GPU resources remain", func(t *testing.T) {
		profile := &hardwareProfileResources{
			schedulingType: hardwareProfileSchedulingQueue,
			queueName:      "gpu-queue",
		}
		cfg, err := buildJobConfig(newEvaluation(), gpuProvider, &benchmark, 0, testJobServiceConfig(), profile)
		if err != nil {
			t.Fatalf("buildJobConfig: %v", err)
		}
		// GPU resource requests must be preserved so Kueue can account for GPU quota.
		if cfg.gpuResource != "nvidia.com/gpu" {
			t.Errorf("gpuResource = %q, want nvidia.com/gpu (GPU must be set even with queue)", cfg.gpuResource)
		}
		if cfg.gpuCount != 2 {
			t.Errorf("gpuCount = %d, want 2 (GPU must be set even with queue)", cfg.gpuCount)
		}
		// nodeSelector must be suppressed — Kueue ResourceFlavors govern node selection.
		if len(cfg.nodeSelector) != 0 {
			t.Errorf("expected no nodeSelector when queue set, got %v", cfg.nodeSelector)
		}
		if cfg.queueName != "gpu-queue" {
			t.Errorf("queueName = %q, want gpu-queue", cfg.queueName)
		}
	})

	t.Run("nil gpu config leaves jobConfig without GPU", func(t *testing.T) {
		cfg, err := buildJobConfig(newEvaluation(), cpuProvider, &benchmark, 0, testJobServiceConfig(), nil)
		if err != nil {
			t.Fatalf("buildJobConfig: %v", err)
		}
		if cfg.gpuResource != "" || cfg.gpuCount != 0 {
			t.Errorf("expected no GPU for CPU-only provider, got resource=%q count=%d", cfg.gpuResource, cfg.gpuCount)
		}
		if len(cfg.nodeSelector) != 0 {
			t.Errorf("expected no nodeSelector for CPU-only provider, got %v", cfg.nodeSelector)
		}
	})
}

func TestBuildJobConfigDRA(t *testing.T) {
	newEvaluation := func(hw *api.BenchmarkHardwareConfig) *api.EvaluationJobResource {
		return &api.EvaluationJobResource{
			Resource: api.EvaluationResource{Resource: api.Resource{ID: "job-dra"}},
			EvaluationJobConfig: api.EvaluationJobConfig{
				Model: &api.ModelRef{URL: "http://model", Name: "model"},
				Benchmarks: []api.EvaluationBenchmarkConfig{
					{Ref: api.Ref{ID: "bench-1"}, HardwareConfig: hw},
				},
			},
		}
	}
	gpuProvider := &api.ProviderResource{
		Resource: api.Resource{ID: "gpu-provider"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
					GPU: &api.GPUConfig{
						Resource:     "nvidia.com/gpu",
						Count:        1,
						NodeSelector: map[string]string{"nvidia.com/gpu.product": "NVIDIA-H100-SXM5-80GB"},
					},
				},
			},
		},
	}
	draProvider := &api.ProviderResource{
		Resource: api.Resource{ID: "dra-provider"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
					DRA:   &api.DRAConfig{ResourceClaimTemplate: "provider-template", ClaimName: "provider-claim"},
				},
			},
		},
	}
	bothProvider := &api.ProviderResource{
		Resource: api.Resource{ID: "both-provider"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image: "adapter:latest",
					GPU:   &api.GPUConfig{Resource: "nvidia.com/gpu", Count: 1},
					DRA:   &api.DRAConfig{ResourceClaimTemplate: "provider-template"},
				},
			},
		},
	}

	t.Run("request dra overrides provider gpu default and clears node selector", func(t *testing.T) {
		evaluation := newEvaluation(&api.BenchmarkHardwareConfig{
			DRA: &api.HardwareDRAConfig{ResourceClaimTemplate: "gpu-claims"},
		})
		cfg, err := buildJobConfig(evaluation, gpuProvider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
		if err != nil {
			t.Fatalf("buildJobConfig: %v", err)
		}
		if cfg.draResourceClaimTemplate != "gpu-claims" {
			t.Errorf("draResourceClaimTemplate = %q, want gpu-claims", cfg.draResourceClaimTemplate)
		}
		// claim_name omitted → defaulted
		if cfg.draClaimName != "gpu" {
			t.Errorf("draClaimName = %q, want default gpu", cfg.draClaimName)
		}
		// The explicit DRA choice replaces the provider's legacy GPU scheduling;
		// the device still reaches the adapter via the claim.
		if cfg.gpuResource != "" || cfg.gpuCount != 0 {
			t.Errorf("expected provider GPU default suppressed by dra override, got resource=%q count=%d", cfg.gpuResource, cfg.gpuCount)
		}
		// Placement is governed by the ResourceClaimTemplate, not a GPU node selector.
		if len(cfg.nodeSelector) != 0 {
			t.Errorf("expected no nodeSelector for DRA job, got %v", cfg.nodeSelector)
		}
	})

	t.Run("provider dra default with request-level overrides", func(t *testing.T) {
		evaluation := newEvaluation(&api.BenchmarkHardwareConfig{
			DRA: &api.HardwareDRAConfig{ResourceClaimTemplate: "request-template", ClaimName: "request-claim"},
		})
		cfg, err := buildJobConfig(evaluation, draProvider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
		if err != nil {
			t.Fatalf("buildJobConfig: %v", err)
		}
		if cfg.draResourceClaimTemplate != "request-template" {
			t.Errorf("draResourceClaimTemplate = %q, want request-template", cfg.draResourceClaimTemplate)
		}
		if cfg.draClaimName != "request-claim" {
			t.Errorf("draClaimName = %q, want request-claim", cfg.draClaimName)
		}
	})

	t.Run("provider dra default retained when request sets nothing", func(t *testing.T) {
		evaluation := newEvaluation(nil)
		cfg, err := buildJobConfig(evaluation, draProvider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
		if err != nil {
			t.Fatalf("buildJobConfig: %v", err)
		}
		if cfg.draResourceClaimTemplate != "provider-template" {
			t.Errorf("draResourceClaimTemplate = %q, want provider-template", cfg.draResourceClaimTemplate)
		}
		if cfg.draClaimName != "provider-claim" {
			t.Errorf("draClaimName = %q, want provider-claim", cfg.draClaimName)
		}
	})

	t.Run("request claim_name omitted keeps provider claim name", func(t *testing.T) {
		evaluation := newEvaluation(&api.BenchmarkHardwareConfig{
			DRA: &api.HardwareDRAConfig{ResourceClaimTemplate: "request-template"},
		})
		cfg, err := buildJobConfig(evaluation, draProvider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
		if err != nil {
			t.Fatalf("buildJobConfig: %v", err)
		}
		if cfg.draClaimName != "provider-claim" {
			t.Errorf("draClaimName = %q, want provider-claim retained", cfg.draClaimName)
		}
	})

	t.Run("request gpu overrides provider dra default", func(t *testing.T) {
		evaluation := newEvaluation(&api.BenchmarkHardwareConfig{
			GPU: &api.HardwareGPUConfig{Name: "nvidia.com/gpu", Count: 2},
		})
		cfg, err := buildJobConfig(evaluation, draProvider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
		if err != nil {
			t.Fatalf("buildJobConfig: %v", err)
		}
		if cfg.gpuResource != "nvidia.com/gpu" || cfg.gpuCount != 2 {
			t.Errorf("expected GPU request set, got resource=%q count=%d", cfg.gpuResource, cfg.gpuCount)
		}
		if cfg.draResourceClaimTemplate != "" || cfg.draClaimName != "" {
			t.Errorf("expected provider DRA default suppressed by gpu override, got template=%q claim=%q", cfg.draResourceClaimTemplate, cfg.draClaimName)
		}
	})

	t.Run("provider declaring both gpu and dra rejected", func(t *testing.T) {
		evaluation := newEvaluation(nil)
		_, err := buildJobConfig(evaluation, bothProvider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
		if err == nil {
			t.Fatal("expected error for provider declaring both gpu and dra")
		}
	})

	t.Run("queue and dra coexist for Kueue quota accounting", func(t *testing.T) {
		evaluation := newEvaluation(&api.BenchmarkHardwareConfig{
			Queue: &api.QueueConfig{Kind: "kueue", Name: "gpu-queue"},
			DRA:   &api.HardwareDRAConfig{ResourceClaimTemplate: "gpu-claims"},
		})
		cfg, err := buildJobConfig(evaluation, gpuProvider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
		if err != nil {
			t.Fatalf("buildJobConfig: %v", err)
		}
		if cfg.queueName != "gpu-queue" {
			t.Errorf("queueName = %q, want gpu-queue", cfg.queueName)
		}
		if cfg.draResourceClaimTemplate != "gpu-claims" {
			t.Errorf("draResourceClaimTemplate = %q, want gpu-claims", cfg.draResourceClaimTemplate)
		}
	})

	t.Run("hardware profile gpu with provider dra default rejected", func(t *testing.T) {
		// Validation rejects profile mode + request-level dra, but a profile GPU can
		// still meet a provider DRA default; finalizeAcceleratorConfig must catch it.
		profile := &hardwareProfileResources{
			schedulingType: hardwareProfileSchedulingNode,
			gpuResource:    "nvidia.com/gpu",
			gpuCount:       1,
		}
		evaluation := newEvaluation(nil)
		_, err := buildJobConfig(evaluation, draProvider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), profile)
		if err == nil {
			t.Fatal("expected error for hardware profile GPU combined with provider DRA default")
		}
	})
}

func TestResolveNodeSelector(t *testing.T) {
	tests := []struct {
		name string
		gpu  *api.GPUConfig
		want map[string]string
	}{
		{
			name: "nil gpu returns nil",
			gpu:  nil,
			want: nil,
		},
		{
			name: "empty node_selector returns nil",
			gpu:  &api.GPUConfig{Count: 1},
			want: nil,
		},
		{
			name: "node_selector copied",
			gpu:  &api.GPUConfig{Count: 1, NodeSelector: map[string]string{"nvidia.com/gpu.product": "NVIDIA-H100-SXM5-80GB"}},
			want: map[string]string{"nvidia.com/gpu.product": "NVIDIA-H100-SXM5-80GB"},
		},
		{
			name: "multiple labels copied",
			gpu:  &api.GPUConfig{Count: 1, NodeSelector: map[string]string{"k1": "v1", "k2": "v2"}},
			want: map[string]string{"k1": "v1", "k2": "v2"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveNodeSelector(tc.gpu)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Errorf("key %q: got %q, want %q", k, got[k], v)
				}
			}
		})
	}
}

func TestBuildJobConfigImagePullPolicyAlways(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-123"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{URL: "http://model", Name: "model"},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{Ref: api.Ref{ID: "bench-1"}},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{
					Image:           "adapter:dev",
					Entrypoint:      []string{"python", "main.py"},
					ImagePullPolicy: "always",
				},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.adapterPullPolicy != corev1.PullAlways {
		t.Fatalf("adapterPullPolicy = %q, want Always", cfg.adapterPullPolicy)
	}
}

func TestResolveImagePullPolicy(t *testing.T) {
	tests := []struct {
		input string
		want  corev1.PullPolicy
	}{
		{"", corev1.PullIfNotPresent},
		{"if_not_present", corev1.PullIfNotPresent},
		{"always", corev1.PullAlways},
	}
	for _, tc := range tests {
		got := resolveImagePullPolicy(tc.input)
		if got != tc.want {
			t.Errorf("resolveImagePullPolicy(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestBuildJobConfigTestDataHF(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		Resource: api.EvaluationResource{
			Resource: api.Resource{ID: "job-hf"},
		},
		EvaluationJobConfig: api.EvaluationJobConfig{
			Model: &api.ModelRef{URL: "http://model", Name: "model"},
			Benchmarks: []api.EvaluationBenchmarkConfig{
				{
					Ref: api.Ref{ID: "bench-1"},
					TestDataRef: &api.TestDataRef{
						HF: &api.HFTestDataRef{
							RepoID:    "org/dataset",
							Revision:  "main",
							SubPath:   "data",
							SecretRef: "hf-token",
						},
					},
				},
			},
		},
	}
	provider := &api.ProviderResource{
		Resource: api.Resource{ID: "provider-1"},
		ProviderConfig: api.ProviderConfig{
			Runtime: &api.Runtime{
				K8s: &api.K8sRuntime{Image: "adapter:latest"},
			},
		},
	}

	cfg, err := buildJobConfig(evaluation, provider, &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatalf("buildJobConfig returned error: %v", err)
	}
	if cfg.testDataHF.repoID != "org/dataset" {
		t.Fatalf("expected testDataHF.repoID %q, got %q", "org/dataset", cfg.testDataHF.repoID)
	}
	if cfg.testDataHF.revision != "main" {
		t.Fatalf("expected testDataHF.revision %q, got %q", "main", cfg.testDataHF.revision)
	}
	if cfg.testDataHF.subPath != "data" {
		t.Fatalf("expected testDataHF.subPath %q, got %q", "data", cfg.testDataHF.subPath)
	}
	if cfg.testDataHF.secretRef != "hf-token" {
		t.Fatalf("expected testDataHF.secretRef %q, got %q", "hf-token", cfg.testDataHF.secretRef)
	}
}

func TestPostProcessorPVCConfigs(t *testing.T) {
	evaluation := &api.EvaluationJobResource{
		EvaluationJobConfig: api.EvaluationJobConfig{
			Benchmarks: []api.EvaluationBenchmarkConfig{{
				Ref:        api.Ref{ID: "evaluation-post-processor"},
				ProviderID: "evalhub-internal",
				Parameters: map[string]any{
					"operations": api.StandalonePostProcessingOperations{
						ConfidenceInterval: &api.StandaloneConfidenceIntervalConfig{
							ConfidenceIntervalConfigCommon: api.ConfidenceIntervalConfigCommon{
								CalibrationDataRef: []api.CalibrationDataRef{
									{PVC: &api.PVCTestDataRef{ClaimName: "calibration-a"}},
									{S3: &api.S3TestDataRef{Bucket: "bucket", Key: "calibration.csv", SecretRef: "s3-secret"}},
									{PVC: &api.PVCTestDataRef{ClaimName: "calibration-b"}},
									{PVC: &api.PVCTestDataRef{ClaimName: "calibration-a"}},
								},
							},
						},
					},
				},
			}},
		},
	}

	configs, err := postProcessorPVCConfigs(evaluation)
	if err != nil {
		t.Fatalf("postProcessorPVCConfigs: %v", err)
	}
	if len(configs) != 3 {
		t.Fatalf("got %d PVC configs, want 3 references", len(configs))
	}
	want := []postProcessorPVCConfig{
		{
			sourceName: "calibration-0",
			claimName:  "calibration-a",
			volumeName: postProcessorCalibrationPVCVolumeNamePrefix + "0",
			mountPath:  shared.PostProcessorPVCRoot + "/calibration-0",
		},
		{
			sourceName: "calibration-2",
			claimName:  "calibration-b",
			volumeName: postProcessorCalibrationPVCVolumeNamePrefix + "1",
			mountPath:  shared.PostProcessorPVCRoot + "/calibration-2",
		},
	}
	want = append(want, postProcessorPVCConfig{sourceName: "calibration-3", claimName: "calibration-a", volumeName: postProcessorCalibrationPVCVolumeNamePrefix + "0", mountPath: shared.PostProcessorPVCRoot + "/calibration-3"})

	for i := range want {
		if configs[i] != want[i] {
			t.Errorf("config[%d] = %#v, want %#v", i, configs[i], want[i])
		}
	}
}
