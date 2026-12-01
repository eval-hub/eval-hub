package k8s

import (
	"reflect"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/pkg/api"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func assertTestDataEmptyDirSizeLimit(t *testing.T, volumes []corev1.Volume) {
	t.Helper()
	vol := findVolume(volumes, testDataVolumeName)
	if vol == nil || vol.EmptyDir == nil || vol.EmptyDir.SizeLimit == nil {
		t.Fatal("expected test-data emptyDir volume with sizeLimit")
	}
	want := resource.MustParse(defaultTestDataEmptyDirSizeLimit)
	if vol.EmptyDir.SizeLimit.Cmp(want) != 0 {
		t.Fatalf("test-data sizeLimit = %s, want %s", vol.EmptyDir.SizeLimit.String(), want.String())
	}
}

func TestTestDataEmptyDirSizeLimitConfigured(t *testing.T) {
	want := resource.MustParse("20Gi")
	cfg := &jobConfig{
		jobID:             "job-s3",
		resourceGUID:      "guid-s3",
		benchmarkIndex:    0,
		namespace:         "default",
		providerID:        "provider-1",
		benchmarkID:       "bench-1",
		adapterImage:      "adapter:latest",
		defaultEnv:        []api.EnvVar{},
		testDataInitImage: "quay.io/evalhub/evalhub:test",
		testDataS3: s3TestDataConfig{
			bucket:    "bucket-1",
			key:       "/a/b",
			secretRef: "s3-secret",
		},
		testDataSizeLimit: &want,
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	vol := findVolume(job.Spec.Template.Spec.Volumes, testDataVolumeName)
	if vol == nil || vol.EmptyDir == nil || vol.EmptyDir.SizeLimit == nil {
		t.Fatal("expected test-data emptyDir volume with sizeLimit")
	}
	if vol.EmptyDir.SizeLimit.Cmp(want) != 0 {
		t.Fatalf("test-data sizeLimit = %s, want %s", vol.EmptyDir.SizeLimit.String(), want.String())
	}
	init := findContainer(job.Spec.Template.Spec.InitContainers, initContainerName)
	if init == nil {
		t.Fatal("expected staging init container")
	}
	request := init.Resources.Requests[corev1.ResourceEphemeralStorage]
	if request.Cmp(want) != 0 {
		t.Fatalf("staging ephemeral-storage request = %s, want %s", request.String(), want.String())
	}
}

func TestBuildJobMountsPostProcessorCalibrationPVCs(t *testing.T) {
	refs := []api.CalibrationDataRef{{PVC: &api.PVCTestDataRef{ClaimName: "calibration-a", SubPath: "datasets/first"}}, {PVC: &api.PVCTestDataRef{ClaimName: "calibration-a", SubPath: "datasets/second"}}, {PVC: &api.PVCTestDataRef{ClaimName: "calibration-b"}}}
	evaluation := postProcessorPVCJobForEdgeCases(refs)
	cfg, err := buildJobConfig(evaluation, testPostProcessingProvider(t), &evaluation.Benchmarks[0], 0, testJobServiceConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	adapter := findContainer(job.Spec.Template.Spec.Containers, adapterContainerName)
	if len(cfg.postProcessorPVCs) != 3 {
		t.Fatal("each reference needs a mount")
	}
	counts := map[string]int{}
	for _, volume := range job.Spec.Template.Spec.Volumes {
		if volume.PersistentVolumeClaim != nil {
			counts[volume.PersistentVolumeClaim.ClaimName]++
		}
	}
	if !reflect.DeepEqual(counts, map[string]int{"calibration-a": 1, "calibration-b": 1}) {
		t.Fatalf("claim volumes: %v", counts)
	}
	for _, pvc := range cfg.postProcessorPVCs {
		found := false
		for _, mount := range adapter.VolumeMounts {
			if mount.MountPath == pvc.mountPath {
				found = mount.ReadOnly && mount.SubPath == pvc.subPath
			}
		}
		if !found {
			t.Fatalf("missing direct PVC subpath mount: %+v", pvc)
		}
	}
}

func TestBuildJobSidecarMountsMLFlowToken(t *testing.T) {
	cfg := &jobConfig{
		jobID:             "job-mlflow-token",
		resourceGUID:      "guid-mlflow",
		benchmarkIndex:    0,
		namespace:         "default",
		providerID:        "provider-1",
		benchmarkID:       "bench-1",
		adapterImage:      "adapter:latest",
		defaultEnv:        []api.EnvVar{},
		mlflowTrackingURI: "http://mlflow:5000",
	}
	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob: %v", err)
	}
	foundVol := findVolume(job.Spec.Template.Spec.Volumes, mlflowTokenVolumeName)
	if foundVol == nil {
		t.Fatalf("expected volume %q", mlflowTokenVolumeName)
	}
	sidecar := findContainer(job.Spec.Template.Spec.InitContainers, sidecarContainerName)
	if sidecar == nil {
		t.Fatal("expected sidecar init container")
	}
	foundMount := findVolumeMount(sidecar.VolumeMounts, mlflowTokenVolumeName)
	if foundMount == nil {
		t.Fatalf("expected sidecar mount %q", mlflowTokenVolumeName)
	}
	if foundMount.MountPath != mlflowAuthMountPath {
		t.Fatalf("MountPath = %q, want %q", foundMount.MountPath, mlflowAuthMountPath)
	}
	if !foundMount.ReadOnly {
		t.Fatal("expected read-only mlflow token mount")
	}
}

func TestBuildJobMountsMLFlowCABundle(t *testing.T) {
	cfg := &jobConfig{
		jobID:                   "job-mlflow-ca",
		resourceGUID:            "guid-mlflow-ca",
		benchmarkIndex:          0,
		namespace:               "default",
		providerID:              "provider-1",
		benchmarkID:             "bench-1",
		adapterImage:            "adapter:latest",
		defaultEnv:              []api.EnvVar{},
		mlflowTrackingURI:       "https://mlflow.example:443",
		mlflowCABundleConfigMap: "my-evalhub-mlflow-ca-bundle",
		serviceCAConfigMap:      "my-evalhub-service-ca",
	}
	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob: %v", err)
	}

	foundVol := findVolume(job.Spec.Template.Spec.Volumes, mlflowCABundleVolumeName)
	if foundVol == nil {
		t.Fatalf("expected volume %q", mlflowCABundleVolumeName)
	}
	if foundVol.ConfigMap == nil || foundVol.ConfigMap.Name != "my-evalhub-mlflow-ca-bundle" {
		t.Fatalf("unexpected ConfigMap volume source: %+v", foundVol.ConfigMap)
	}

	sidecar := findContainer(job.Spec.Template.Spec.InitContainers, sidecarContainerName)
	if sidecar == nil {
		t.Fatal("expected sidecar init container")
	}
	sidecarMount := findVolumeMount(sidecar.VolumeMounts, mlflowCABundleVolumeName)
	if sidecarMount == nil {
		t.Fatalf("expected sidecar mount %q", mlflowCABundleVolumeName)
	}
	if sidecarMount.MountPath != mlflowCABundleMountPath {
		t.Fatalf("sidecar MountPath = %q, want %q", sidecarMount.MountPath, mlflowCABundleMountPath)
	}

	adapter := findContainer(job.Spec.Template.Spec.Containers, adapterContainerName)
	if adapter == nil {
		t.Fatal("expected adapter container")
	}
	adapterMount := findVolumeMount(adapter.VolumeMounts, mlflowCABundleVolumeName)
	if adapterMount == nil {
		t.Fatalf("expected adapter mount %q", mlflowCABundleVolumeName)
	}

	var certEnv *corev1.EnvVar
	for i := range adapter.Env {
		if adapter.Env[i].Name == envMLFlowCertPathName {
			certEnv = &adapter.Env[i]
			break
		}
	}
	if certEnv == nil {
		t.Fatalf("expected adapter env %q", envMLFlowCertPathName)
	}
	wantCert := mlflowCABundleMountPath + "/" + mlflowCABundleFile
	if certEnv.Value != wantCert {
		t.Fatalf("%s = %q, want %q", envMLFlowCertPathName, certEnv.Value, wantCert)
	}
}

func TestEnsureMLFlowCABundleVolumeAndMountIdempotent(t *testing.T) {
	const cmName = "evalhub-mlflow-ca-bundle"

	vols := ensureMLFlowCABundleVolume(nil, cmName)
	if len(vols) != 1 {
		t.Fatalf("first ensure volume len = %d, want 1", len(vols))
	}
	volsAgain := ensureMLFlowCABundleVolume(vols, cmName)
	if len(volsAgain) != 1 {
		t.Fatalf("second ensure volume len = %d, want 1 (no duplicate)", len(volsAgain))
	}
	if volsAgain[0].ConfigMap == nil || volsAgain[0].ConfigMap.Name != cmName {
		t.Fatalf("ConfigMap name = %v, want %q", volsAgain[0].ConfigMap, cmName)
	}

	mounts := ensureMLFlowCABundleMount(nil)
	if len(mounts) != 1 {
		t.Fatalf("first ensure mount len = %d, want 1", len(mounts))
	}
	mountsAgain := ensureMLFlowCABundleMount(mounts)
	if len(mountsAgain) != 1 {
		t.Fatalf("second ensure mount len = %d, want 1 (no duplicate)", len(mountsAgain))
	}
	if mountsAgain[0].MountPath != mlflowCABundleMountPath {
		t.Fatalf("MountPath = %q, want %q", mountsAgain[0].MountPath, mlflowCABundleMountPath)
	}
}

func TestBuildJobWithOCICredentials(t *testing.T) {
	cfg := &jobConfig{
		jobID:                "job-oci",
		benchmarkIndex:       0,
		resourceGUID:         "guid-oci",
		namespace:            "default",
		providerID:           "provider-1",
		benchmarkID:          "bench-1",
		adapterImage:         "adapter:latest",
		defaultEnv:           []api.EnvVar{},
		ociCredentialsSecret: "my-pull-secret",
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	// Check volume exists with correct secret name
	foundVolume := findVolume(job.Spec.Template.Spec.Volumes, ociCredentialsVolumeName)
	if foundVolume == nil {
		t.Fatalf("expected volume %s to be present", ociCredentialsVolumeName)
	}
	if foundVolume.Secret == nil {
		t.Fatalf("expected secret volume source for %s", ociCredentialsVolumeName)
	}
	if foundVolume.Secret.SecretName != "my-pull-secret" {
		t.Fatalf("expected secret name %q, got %q", "my-pull-secret", foundVolume.Secret.SecretName)
	}

	// Check volume mount exists with correct path and subPath
	container := job.Spec.Template.Spec.Containers[0]
	foundMount := findVolumeMount(container.VolumeMounts, ociCredentialsVolumeName)
	if foundMount == nil {
		t.Fatalf("expected volume mount %s to be present", ociCredentialsVolumeName)
	}
	if foundMount.MountPath != ociAuthMountPath {
		t.Fatalf("expected mount path %q, got %q", ociAuthMountPath, foundMount.MountPath)
	}
	if foundMount.SubPath != ociDockerConfigSubPath {
		t.Fatalf("expected sub path %q, got %q", ociDockerConfigSubPath, foundMount.SubPath)
	}
	if !foundMount.ReadOnly {
		t.Fatalf("expected mount to be read-only")
	}

	// Check env var exists
	var foundEnv bool
	for _, e := range container.Env {
		if e.Name == envOCIAuthConfigPathName {
			foundEnv = true
			if e.Value != ociAuthMountPath {
				t.Fatalf("expected env value %q, got %q", ociAuthMountPath, e.Value)
			}
		}
	}
	if !foundEnv {
		t.Fatalf("expected env var %s to be present", envOCIAuthConfigPathName)
	}
}

func TestBuildJobTerminationFileVolume(t *testing.T) {
	cfg := &jobConfig{
		jobID:          "job-term-vol",
		resourceGUID:   "guid-tv",
		benchmarkIndex: 0,
		namespace:      "default",
		providerID:     "provider-1",
		benchmarkID:    "bench-1",
		adapterImage:   "adapter:latest",
		defaultEnv:     []api.EnvVar{},
	}
	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob: %v", err)
	}
	foundVol := findVolume(job.Spec.Template.Spec.Volumes, terminationFileVolumeName)
	if foundVol == nil {
		t.Fatalf("expected volume %q", terminationFileVolumeName)
	}
	if foundVol.EmptyDir == nil {
		t.Fatalf("expected EmptyDir for %s", terminationFileVolumeName)
	}
	adapter := job.Spec.Template.Spec.Containers[0]
	adapterMount := findVolumeMount(adapter.VolumeMounts, terminationFileVolumeName)
	if adapterMount == nil || adapterMount.MountPath != adapterTerminationSharedMountPath {
		t.Fatalf("adapter should mount %q at %q", terminationFileVolumeName, adapterTerminationSharedMountPath)
	}
	sidecar := findContainer(job.Spec.Template.Spec.InitContainers, sidecarContainerName)
	if sidecar == nil {
		t.Fatal("expected sidecar init container")
	}
	sidecarMount := findVolumeMount(sidecar.VolumeMounts, terminationFileVolumeName)
	if sidecarMount == nil || sidecarMount.MountPath != adapterTerminationSharedMountPath {
		t.Fatalf("sidecar should mount %q at %q", terminationFileVolumeName, adapterTerminationSharedMountPath)
	}
}

func TestBuildJobSidecarDoesNotUseEvalhubConfigVolume(t *testing.T) {
	cfg := &jobConfig{
		jobID:          "job-sidecar-vol",
		resourceGUID:   "guid-sc",
		benchmarkIndex: 0,
		namespace:      "default",
		providerID:     "provider-1",
		benchmarkID:    "bench-1",
		adapterImage:   "adapter:latest",
		defaultEnv:     []api.EnvVar{},
	}
	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob: %v", err)
	}
	for _, v := range job.Spec.Template.Spec.Volumes {
		if v.ConfigMap != nil && v.ConfigMap.Name == "evalhub-config" {
			t.Fatalf("job pod must not reference evalhub-config ConfigMap volume, got volume %q", v.Name)
		}
	}
	sidecar := findContainer(job.Spec.Template.Spec.InitContainers, sidecarContainerName)
	if sidecar == nil {
		t.Fatal("expected sidecar init container")
	}
	for _, m := range sidecar.VolumeMounts {
		if m.MountPath == "/etc/evalhub/config" {
			t.Fatalf("sidecar must not mount evalhub-config at /etc/evalhub/config")
		}
	}
	if len(sidecar.Env) > 0 {
		t.Fatalf("sidecar should have no env vars, got %d", len(sidecar.Env))
	}
}

func TestBuildJobWithoutOCICredentials(t *testing.T) {
	cfg := &jobConfig{
		jobID:          "job-no-oci",
		resourceGUID:   "guid-no-oci",
		benchmarkIndex: 0,
		namespace:      "default",
		providerID:     "provider-1",
		benchmarkID:    "bench-1",
		adapterImage:   "adapter:latest",
		defaultEnv:     []api.EnvVar{},
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	for _, v := range job.Spec.Template.Spec.Volumes {
		if v.Name == ociCredentialsVolumeName {
			t.Fatalf("expected no %s volume when ociCredentialsSecret is empty", ociCredentialsVolumeName)
		}
	}
	container := job.Spec.Template.Spec.Containers[0]
	for _, e := range container.Env {
		if e.Name == envOCIAuthConfigPathName {
			t.Fatalf("expected no %s env var when ociCredentialsSecret is empty", envOCIAuthConfigPathName)
		}
	}
}

func TestBuildJobWithS3TestData(t *testing.T) {
	cfg := &jobConfig{
		jobID:               "job-s3",
		resourceGUID:        "guid-s3",
		benchmarkIndex:      0,
		namespace:           "default",
		providerID:          "provider-1",
		benchmarkID:         "bench-1",
		adapterImage:        "adapter:latest",
		defaultEnv:          []api.EnvVar{},
		testDataInitImage:   "quay.io/evalhub/evalhub:test",
		testDataInitTimeout: 45 * time.Minute,
		testDataS3: s3TestDataConfig{
			bucket:    "bucket-1",
			key:       "/a/b",
			secretRef: "s3-secret",
		},
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	initContainer := findContainer(job.Spec.Template.Spec.InitContainers, initContainerName)
	if initContainer == nil {
		t.Fatal("expected test-data init container")
	}
	if initContainer.Image != "quay.io/evalhub/evalhub:test" {
		t.Fatalf("expected init container image %q, got %q", "quay.io/evalhub/evalhub:test", initContainer.Image)
	}
	if len(initContainer.Command) != 1 || initContainer.Command[0] != defaultTestDataInitCmd {
		t.Fatalf("expected init container command %q, got %v", defaultTestDataInitCmd, initContainer.Command)
	}

	var foundBucketEnv, foundKeyEnv, foundTimeoutEnv bool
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
		if env.Name == envTestDataInitTimeoutName {
			foundTimeoutEnv = true
			if env.Value != "45m0s" {
				t.Fatalf("expected timeout env %q, got %q", "45m0s", env.Value)
			}
		}
	}
	if !foundBucketEnv || !foundKeyEnv || !foundTimeoutEnv {
		t.Fatalf("expected bucket/key/timeout env vars on init container")
	}

	var foundTestDataVolume, foundSecretVolume bool
	for _, v := range job.Spec.Template.Spec.Volumes {
		if v.Name == testDataVolumeName {
			foundTestDataVolume = true
		}
		if v.Name == testDataSecretVolumeName {
			foundSecretVolume = true
			if v.Secret == nil || v.Secret.SecretName != "s3-secret" {
				t.Fatalf("expected secret volume %q with secret %q", testDataSecretVolumeName, "s3-secret")
			}
		}
	}
	if !foundTestDataVolume || !foundSecretVolume {
		t.Fatalf("expected test data and secret volumes to be present")
	}
	assertTestDataEmptyDirSizeLimit(t, job.Spec.Template.Spec.Volumes)

	var foundTestDataMount bool
	for _, m := range job.Spec.Template.Spec.Containers[0].VolumeMounts {
		if m.Name == testDataVolumeName && m.MountPath == testDataMountPath {
			foundTestDataMount = true
		}
	}
	if !foundTestDataMount {
		t.Fatalf("expected adapter to mount %s", testDataMountPath)
	}
}

func TestBuildJobWithS3TestDataOmitsDefaultInitTimeout(t *testing.T) {
	cfg := &jobConfig{
		jobID:             "job-s3-default-timeout",
		resourceGUID:      "guid-s3-default-timeout",
		benchmarkIndex:    0,
		namespace:         "default",
		providerID:        "provider-1",
		benchmarkID:       "bench-1",
		adapterImage:      "adapter:latest",
		defaultEnv:        []api.EnvVar{},
		testDataInitImage: "quay.io/evalhub/evalhub:test",
		testDataS3: s3TestDataConfig{
			bucket:    "bucket-1",
			key:       "/a/b",
			secretRef: "s3-secret",
		},
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	initContainer := mustFindContainer(t, job.Spec.Template.Spec.InitContainers, initContainerName)
	for _, env := range initContainer.Env {
		if env.Name == envTestDataInitTimeoutName {
			t.Fatalf("unexpected %s env var for default timeout: %q", envTestDataInitTimeoutName, env.Value)
		}
	}
}

func TestBuildJobWithS3TestDataSkipsEmptyNormalizedKey(t *testing.T) {
	cfg := &jobConfig{
		jobID:          "job-s3-empty",
		resourceGUID:   "guid-s3-empty",
		benchmarkIndex: 0,
		namespace:      "default",
		providerID:     "provider-1",
		benchmarkID:    "bench-1",
		adapterImage:   "adapter:latest",
		defaultEnv:     []api.EnvVar{},
		testDataS3: s3TestDataConfig{
			bucket:    "bucket-1",
			key:       "/",
			secretRef: "s3-secret",
		},
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	// Only the sidecar init container should be present (no test-data init container)
	if findContainer(job.Spec.Template.Spec.InitContainers, initContainerName) != nil {
		t.Fatalf("expected no test-data init container when normalized key is empty")
	}
	for _, v := range job.Spec.Template.Spec.Volumes {
		if v.Name == testDataVolumeName || v.Name == testDataSecretVolumeName {
			t.Fatalf("expected no test data volumes when normalized key is empty")
		}
	}
}

// TestBuildJobWithModelAuthSecret verifies that when only modelAuthSecretRef is set (sidecar-proxy
// path, SA token auth), the adapter receives a projected volume with passthrough keys only
// (hf-token, ca_cert, both optional). There is no direct-mount path — the sidecar is always
// active when model auth is configured.
func TestBuildJobWithModelAuthSecret(t *testing.T) {
	cfg := &jobConfig{
		jobID:              "job-auth",
		benchmarkIndex:     0,
		resourceGUID:       "guid-auth",
		namespace:          "default",
		providerID:         "provider-1",
		benchmarkID:        "bench-1",
		adapterImage:       "adapter:latest",
		defaultEnv:         []api.EnvVar{},
		modelAuthSecretRef: "model-auth-secret",
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	// Adapter must have the projected passthrough volume, not the raw secret volume.
	foundVolume := findVolume(job.Spec.Template.Spec.Volumes, modelInternalAuthVolumeName)
	if foundVolume == nil {
		t.Fatalf("expected projected volume %s on adapter", modelInternalAuthVolumeName)
	}
	if foundVolume.Projected == nil {
		t.Fatalf("expected projected volume source for %s", modelInternalAuthVolumeName)
	}
	if len(foundVolume.Projected.Sources) != 1 {
		t.Fatalf("expected exactly 1 projected source (passthrough only), got %d", len(foundVolume.Projected.Sources))
	}
	src := foundVolume.Projected.Sources[0]
	if src.Secret == nil || src.Secret.Name != "model-auth-secret" {
		t.Fatalf("expected projected source from real secret %q, got %+v", "model-auth-secret", src)
	}
	if src.Secret.Optional == nil || !*src.Secret.Optional {
		t.Fatal("expected passthrough projection to be optional:true")
	}

	container := job.Spec.Template.Spec.Containers[0]
	foundMount := findVolumeMount(container.VolumeMounts, modelInternalAuthVolumeName)
	if foundMount == nil {
		t.Fatalf("expected volume mount %s to be present on adapter", modelInternalAuthVolumeName)
	}
	if foundMount.MountPath != modelAuthMountPath {
		t.Fatalf("expected mount path %q, got %q", modelAuthMountPath, foundMount.MountPath)
	}
	if !foundMount.ReadOnly {
		t.Fatal("expected mount to be read-only")
	}

	// Raw secret volume must not be mounted on the adapter container (it belongs to the sidecar).
	if findVolumeMount(container.VolumeMounts, modelAuthVolumeName) != nil {
		t.Fatalf("unexpected raw secret mount %s on adapter container; direct-mount path is gone", modelAuthVolumeName)
	}
}

func TestBuildGenerationJobDoesNotProjectModelSecretToWorker(t *testing.T) {
	cfg := &jobConfig{
		jobID: "generation-job", resourceGUID: "generation-guid", namespace: "default",
		providerID: "evalhub-collection-generation", benchmarkID: "collection-generation",
		adapterImage: "generation:latest", defaultEnv: []api.EnvVar{},
		modelAuthSecretRef: "generator-secret", generationWorkload: true,
	}
	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob(): %v", err)
	}
	adapter := job.Spec.Template.Spec.Containers[0]
	if findVolumeMount(adapter.VolumeMounts, modelInternalAuthVolumeName) != nil || findVolumeMount(adapter.VolumeMounts, modelAuthVolumeName) != nil {
		t.Fatal("generation worker must not mount the real or projected model Secret")
	}
	sidecar := findContainer(job.Spec.Template.Spec.InitContainers, sidecarContainerName)
	if sidecar == nil || findVolumeMount(sidecar.VolumeMounts, modelAuthVolumeName) == nil {
		t.Fatal("sidecar must retain the real model Secret mount")
	}
}

func TestBuildJobWithoutModelAuthSecret(t *testing.T) {
	cfg := &jobConfig{
		jobID:          "job-no-auth",
		resourceGUID:   "guid-no-auth",
		benchmarkIndex: 0,
		namespace:      "default",
		providerID:     "provider-1",
		benchmarkID:    "bench-1",
		adapterImage:   "adapter:latest",
		defaultEnv:     []api.EnvVar{},
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	for _, v := range job.Spec.Template.Spec.Volumes {
		if v.Name == modelAuthVolumeName || v.Name == modelInternalAuthVolumeName {
			t.Fatalf("expected no %s volume when modelAuthSecretRef is empty", v.Name)
		}
	}
	container := job.Spec.Template.Spec.Containers[0]
	for _, e := range container.Env {
		if e.Name == "MODEL_AUTH_API_KEY_PATH" || e.Name == "MODEL_AUTH_CA_CERT_PATH" {
			t.Fatalf("expected no model auth env vars, found %s", e.Name)
		}
	}
}

// TestBuildJobSATokenSidecarOnly verifies that:
//   - pod-level AutomountServiceAccountToken is explicitly disabled
//   - the evalhub-sa-token projected volume exists on the pod and is mounted in the sidecar
//   - the adapter container has no evalhub-sa-token mount
//   - the adapter has the pod-namespace DownwardAPI volume mounted at k8sSAMountPath
func TestBuildJobSATokenSidecarOnly(t *testing.T) {
	cfg := &jobConfig{
		jobID:          "sa-token-job",
		resourceGUID:   "guid-sa",
		benchmarkIndex: 0,
		namespace:      "default",
		providerID:     "p",
		benchmarkID:    "b",
		adapterImage:   "adapter:latest",
		defaultEnv:     []api.EnvVar{},
	}
	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob: %v", err)
	}

	// Pod must disable auto-mount so SA token is not injected into adapter.
	if job.Spec.Template.Spec.AutomountServiceAccountToken == nil || *job.Spec.Template.Spec.AutomountServiceAccountToken {
		t.Fatal("expected AutomountServiceAccountToken=false on PodSpec")
	}

	// Pod volumes must contain the evalhub-sa-token projected volume.
	foundPodVolume := findVolume(job.Spec.Template.Spec.Volumes, evalhubSAVolumeName)
	if foundPodVolume == nil {
		t.Fatalf("expected pod volume %q", evalhubSAVolumeName)
	}
	if foundPodVolume.Projected == nil {
		t.Fatal("evalhub-sa-token volume must be a projected volume")
	}
	hasSAToken := false
	for _, src := range foundPodVolume.Projected.Sources {
		if src.ServiceAccountToken != nil {
			hasSAToken = true
		}
	}
	if !hasSAToken {
		t.Fatal("evalhub-sa-token projected volume must contain a ServiceAccountToken source")
	}

	// Sidecar must mount evalhub-sa-token at the standard SA token path.
	sidecar := findContainer(job.Spec.Template.Spec.InitContainers, sidecarContainerName)
	if sidecar == nil {
		t.Fatal("sidecar init container not found")
	}
	foundSidecarMount := findVolumeMount(sidecar.VolumeMounts, evalhubSAVolumeName)
	if foundSidecarMount == nil {
		t.Fatalf("sidecar must mount %q", evalhubSAVolumeName)
	}
	if foundSidecarMount.MountPath != k8sSAMountPath {
		t.Errorf("sidecar SA token mount path: got %q, want %q", foundSidecarMount.MountPath, k8sSAMountPath)
	}
	if !foundSidecarMount.ReadOnly {
		t.Error("sidecar SA token mount must be read-only")
	}

	// Adapter must NOT mount evalhub-sa-token.
	adapter := findContainer(job.Spec.Template.Spec.Containers, adapterContainerName)
	if adapter == nil {
		t.Fatal("adapter container not found")
	}
	if findVolumeMount(adapter.VolumeMounts, evalhubSAVolumeName) != nil {
		t.Fatalf("adapter must not have %q volume mount", evalhubSAVolumeName)
	}

	// Adapter must have the pod-namespace DownwardAPI volume mounted at k8sSAMountPath
	// so the SDK can read the namespace file to set X-Tenant on sidecar requests.
	foundNamespaceVolume := findVolume(job.Spec.Template.Spec.Volumes, adapterNamespaceVolumeName)
	if foundNamespaceVolume == nil {
		t.Fatalf("expected pod-namespace DownwardAPI volume %q on pod", adapterNamespaceVolumeName)
	}
	if foundNamespaceVolume.Projected == nil {
		t.Fatal("pod-namespace volume must be a projected volume")
	}
	hasDownwardAPI := false
	for _, src := range foundNamespaceVolume.Projected.Sources {
		if src.DownwardAPI != nil {
			hasDownwardAPI = true
		}
	}
	if !hasDownwardAPI {
		t.Fatal("pod-namespace projected volume must contain a DownwardAPI source")
	}
	foundNamespaceMount := findVolumeMount(adapter.VolumeMounts, adapterNamespaceVolumeName)
	if foundNamespaceMount == nil {
		t.Fatalf("adapter must mount %q at %q", adapterNamespaceVolumeName, k8sSAMountPath)
	}
	if foundNamespaceMount.MountPath != k8sSAMountPath {
		t.Errorf("adapter namespace mount path: got %q, want %q", foundNamespaceMount.MountPath, k8sSAMountPath)
	}
	if !foundNamespaceMount.ReadOnly {
		t.Error("adapter namespace mount must be read-only")
	}
}

func TestBuildJobWithGitTestDataPublicRepo(t *testing.T) {
	cfg := &jobConfig{
		jobID:               "job-git-public",
		resourceGUID:        "guid-git-public",
		benchmarkIndex:      0,
		namespace:           "default",
		providerID:          "provider-1",
		benchmarkID:         "bench-1",
		adapterImage:        "adapter:latest",
		defaultEnv:          []api.EnvVar{},
		testDataInitImage:   "quay.io/evalhub/evalhub:test",
		testDataInitTimeout: 45 * time.Minute,
		testDataGit: gitTestDataConfig{
			url: "https://github.com/org/repo.git",
			ref: "main",
		},
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	initContainer := findContainer(job.Spec.Template.Spec.InitContainers, initContainerName)
	if initContainer == nil {
		t.Fatal("expected git init container")
		return
	}
	if len(initContainer.Command) != 1 || initContainer.Command[0] != defaultTestDataInitCmd {
		t.Fatalf("expected init container command %q, got %v", defaultTestDataInitCmd, initContainer.Command)
	}

	var foundURL, foundRef, foundTimeout bool
	for _, env := range initContainer.Env {
		if env.Name == envTestDataGitURLName {
			foundURL = true
			if env.Value != "https://github.com/org/repo.git" {
				t.Fatalf("expected git URL env %q, got %q", "https://github.com/org/repo.git", env.Value)
			}
		}
		if env.Name == envTestDataGitRefName {
			foundRef = true
			if env.Value != "main" {
				t.Fatalf("expected git ref env %q, got %q", "main", env.Value)
			}
		}
		if env.Name == envTestDataInitTimeoutName {
			foundTimeout = true
			if env.Value != "45m0s" {
				t.Fatalf("expected git timeout env %q, got %q", "45m0s", env.Value)
			}
		}
	}
	if !foundURL || !foundRef || !foundTimeout {
		t.Fatal("expected URL/ref/timeout env vars on git init container")
	}

	// No secret volume for public repos.
	for _, v := range job.Spec.Template.Spec.Volumes {
		if v.Name == testDataGitAuthVolumeName {
			t.Fatalf("expected no %s volume for public repo", testDataGitAuthVolumeName)
		}
	}

	if findVolume(job.Spec.Template.Spec.Volumes, testDataVolumeName) == nil {
		t.Fatal("expected test-data emptyDir volume")
	}
	assertTestDataEmptyDirSizeLimit(t, job.Spec.Template.Spec.Volumes)

	var foundTestDataMount bool
	for _, m := range job.Spec.Template.Spec.Containers[0].VolumeMounts {
		if m.Name == testDataVolumeName && m.MountPath == testDataMountPath {
			foundTestDataMount = true
			if !m.ReadOnly {
				t.Fatal("expected adapter test-data mount to be read-only")
			}
		}
	}
	if !foundTestDataMount {
		t.Fatalf("expected adapter to mount %s", testDataMountPath)
	}

	// Sidecar must not mount test-data — it uses init-metadata instead.
	sidecar := findContainer(job.Spec.Template.Spec.InitContainers, sidecarContainerName)
	if sidecar == nil {
		t.Fatal("expected sidecar init container")
		return
	}
	for _, m := range sidecar.VolumeMounts {
		if m.Name == testDataVolumeName {
			t.Fatal("sidecar must not mount test-data volume")
		}
	}
}

func TestBuildJobWithGitTestDataPrivateRepo(t *testing.T) {
	cfg := &jobConfig{
		jobID:             "job-git-private",
		resourceGUID:      "guid-git-private",
		benchmarkIndex:    0,
		namespace:         "default",
		providerID:        "provider-1",
		benchmarkID:       "bench-1",
		adapterImage:      "adapter:latest",
		defaultEnv:        []api.EnvVar{},
		testDataInitImage: "quay.io/evalhub/evalhub:test",
		testDataGit: gitTestDataConfig{
			url:       "https://github.com/org/private-repo.git",
			ref:       "v1.2.0",
			subPath:   "datasets/lm-eval",
			secretRef: "my-git-secret",
		},
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	initContainer := findContainer(job.Spec.Template.Spec.InitContainers, initContainerName)
	if initContainer == nil {
		t.Fatal("expected git init container")
		return
	}

	var foundSubPath bool
	for _, env := range initContainer.Env {
		if env.Name == envTestDataGitSubPathName {
			foundSubPath = true
			if env.Value != "datasets/lm-eval" {
				t.Fatalf("expected sub_path env %q, got %q", "datasets/lm-eval", env.Value)
			}
		}
	}
	if !foundSubPath {
		t.Fatal("expected sub_path env var on git init container")
	}

	var foundSecretVolume, foundSecretMount bool
	for _, v := range job.Spec.Template.Spec.Volumes {
		if v.Name == testDataGitAuthVolumeName {
			foundSecretVolume = true
			if v.Secret == nil || v.Secret.SecretName != "my-git-secret" {
				t.Fatalf("expected secret volume with secret %q", "my-git-secret")
			}
		}
	}
	for _, m := range initContainer.VolumeMounts {
		if m.Name == testDataGitAuthVolumeName && m.MountPath == testDataInitMountPath && m.ReadOnly {
			foundSecretMount = true
		}
	}
	if !foundSecretVolume {
		t.Fatal("expected git secret volume for private repo")
	}
	if !foundSecretMount {
		t.Fatal("expected git secret mount in init container for private repo")
	}

	// Secret must NOT be mounted in the adapter container.
	for _, m := range job.Spec.Template.Spec.Containers[0].VolumeMounts {
		if m.Name == testDataGitAuthVolumeName {
			t.Fatalf("adapter must not mount git secret volume")
		}
	}
}

func TestBuildJobSidecarMountsTestDataVolumeForGitSource(t *testing.T) {
	cfg := &jobConfig{
		jobID:             "job-git-sidecar-mount",
		resourceGUID:      "guid-git-sidecar",
		benchmarkIndex:    0,
		namespace:         "default",
		providerID:        "provider-1",
		benchmarkID:       "bench-1",
		adapterImage:      "adapter:latest",
		defaultEnv:        []api.EnvVar{},
		testDataInitImage: "quay.io/evalhub/evalhub:test",
		sidecarConfig:     &config.SidecarConfig{BaseURL: config.DefaultSidecarBaseURL},
		testDataGit: gitTestDataConfig{
			url: "https://github.com/org/repo.git",
			ref: "main",
		},
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	sidecar := findContainer(job.Spec.Template.Spec.InitContainers, sidecarContainerName)
	if sidecar == nil {
		t.Fatal("expected sidecar init container")
		return
	}

	var found bool
	for _, m := range sidecar.VolumeMounts {
		if m.Name == initMetadataVolumeName && m.MountPath == initMetadataMountPath {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected sidecar to mount %s at %s for git SHA reporting", initMetadataVolumeName, initMetadataMountPath)
	}
}

func TestBuildJobSidecarDoesNotMountTestDataVolumeForNonGitSource(t *testing.T) {
	cfg := &jobConfig{
		jobID:          "job-no-git",
		resourceGUID:   "guid-no-git",
		benchmarkIndex: 0,
		namespace:      "default",
		providerID:     "provider-1",
		benchmarkID:    "bench-1",
		adapterImage:   "adapter:latest",
		defaultEnv:     []api.EnvVar{},
		sidecarConfig:  &config.SidecarConfig{BaseURL: config.DefaultSidecarBaseURL},
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	sidecar := findContainer(job.Spec.Template.Spec.InitContainers, sidecarContainerName)
	if sidecar == nil {
		t.Fatal("expected sidecar init container")
		return
	}

	for _, m := range sidecar.VolumeMounts {
		if m.Name == initMetadataVolumeName {
			t.Fatalf("sidecar must not mount init-metadata volume when no git source is configured")
		}
	}
}

func TestBuildJobWithGitTestDataMissingInitImage(t *testing.T) {
	cfg := &jobConfig{
		jobID:          "job-git-no-image",
		resourceGUID:   "guid-git-no-image",
		benchmarkIndex: 0,
		namespace:      "default",
		providerID:     "provider-1",
		benchmarkID:    "bench-1",
		adapterImage:   "adapter:latest",
		defaultEnv:     []api.EnvVar{},
		testDataGit: gitTestDataConfig{
			url: "https://github.com/org/repo.git",
			ref: "main",
		},
	}

	_, err := buildJob(cfg, nil)
	if err == nil {
		t.Fatal("expected error when git test data is set but init image is missing")
	}
}

func TestBuildJobWithHFTestDataPublicRepo(t *testing.T) {
	cfg := &jobConfig{
		jobID:               "job-hf-public",
		resourceGUID:        "guid-hf-public",
		benchmarkIndex:      0,
		namespace:           "default",
		providerID:          "provider-1",
		benchmarkID:         "bench-1",
		adapterImage:        "adapter:latest",
		defaultEnv:          []api.EnvVar{},
		testDataInitImage:   "quay.io/evalhub/evalhub:test",
		testDataInitTimeout: 45 * time.Minute,
		testDataHF: hfTestDataConfig{
			repoID:   "cais/mmlu",
			revision: "main",
		},
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	initContainer := mustFindContainer(t, job.Spec.Template.Spec.InitContainers, initContainerName)
	if initContainer.Image != "quay.io/evalhub/evalhub:test" {
		t.Fatalf("unexpected init image: %s", initContainer.Image)
	}
	if len(initContainer.Command) != 1 || initContainer.Command[0] != defaultTestDataInitCmd {
		t.Fatalf("expected init command [%q], got %v", defaultTestDataInitCmd, initContainer.Command)
	}

	var foundRepoID, foundRevision, foundTimeout bool
	for _, env := range initContainer.Env {
		switch env.Name {
		case envTestDataHFRepoIDName:
			foundRepoID = env.Value == "cais/mmlu"
		case envTestDataHFRevisionName:
			if env.Value != "main" {
				t.Fatalf("expected revision main, got %q", env.Value)
			}
			foundRevision = true
		case envTestDataInitTimeoutName:
			if env.Value != "45m0s" {
				t.Fatalf("expected timeout 45m0s, got %q", env.Value)
			}
			foundTimeout = true
		}
	}
	if !foundRepoID {
		t.Fatal("expected repo_id env var on HF init container")
	}
	if !foundRevision {
		t.Fatal("expected revision env var on HF init container")
	}
	if !foundTimeout {
		t.Fatal("expected timeout env var on HF init container")
	}
	assertTestDataEmptyDirSizeLimit(t, job.Spec.Template.Spec.Volumes)

	sidecar := mustFindContainer(t, job.Spec.Template.Spec.InitContainers, sidecarContainerName)
	var foundMetadataMount bool
	for _, m := range sidecar.VolumeMounts {
		if m.Name == initMetadataVolumeName {
			foundMetadataMount = true
		}
	}
	if !foundMetadataMount {
		t.Fatal("expected sidecar to mount init-metadata volume for HF source")
	}
}

func TestBuildJobWithHFTestDataSubPath(t *testing.T) {
	cfg := &jobConfig{
		jobID:             "job-hf-subpath",
		resourceGUID:      "guid-hf-subpath",
		benchmarkIndex:    0,
		namespace:         "default",
		providerID:        "provider-1",
		benchmarkID:       "bench-1",
		adapterImage:      "adapter:latest",
		defaultEnv:        []api.EnvVar{},
		testDataInitImage: "quay.io/evalhub/evalhub:test",
		testDataHF: hfTestDataConfig{
			repoID:   "org/offline-dataset",
			revision: "main",
			subPath:  "staging_sub_path",
		},
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	initContainer := mustFindContainer(t, job.Spec.Template.Spec.InitContainers, initContainerName)

	var foundSubPath bool
	for _, env := range initContainer.Env {
		if env.Name == envTestDataHFSubPathName {
			foundSubPath = true
			if env.Value != "staging_sub_path" {
				t.Fatalf("expected sub_path env %q, got %q", "staging_sub_path", env.Value)
			}
		}
	}
	if !foundSubPath {
		t.Fatal("expected sub_path env var on HF init container")
	}
}

func TestBuildJobWithHFTestDataPrivateRepo(t *testing.T) {
	cfg := &jobConfig{
		jobID:             "job-hf-private",
		resourceGUID:      "guid-hf-private",
		benchmarkIndex:    0,
		namespace:         "default",
		providerID:        "provider-1",
		benchmarkID:       "bench-1",
		adapterImage:      "adapter:latest",
		defaultEnv:        []api.EnvVar{},
		testDataInitImage: "quay.io/evalhub/evalhub:test",
		testDataHF: hfTestDataConfig{
			repoID:    "org/gated-dataset",
			secretRef: "my-hf-secret",
		},
	}

	job, err := buildJob(cfg, nil)
	if err != nil {
		t.Fatalf("buildJob returned error: %v", err)
	}

	initContainer := mustFindContainer(t, job.Spec.Template.Spec.InitContainers, initContainerName)

	var foundSecretVolume, foundSecretMount bool
	for _, v := range job.Spec.Template.Spec.Volumes {
		if v.Name == testDataHFAuthVolumeName {
			foundSecretVolume = true
			if v.Secret == nil || v.Secret.SecretName != "my-hf-secret" {
				t.Fatalf("expected secret volume with secret %q", "my-hf-secret")
			}
		}
	}
	for _, m := range initContainer.VolumeMounts {
		if m.Name == testDataHFAuthVolumeName && m.MountPath == testDataInitMountPath && m.ReadOnly {
			foundSecretMount = true
		}
	}
	if !foundSecretVolume {
		t.Fatal("expected HF secret volume for gated repo")
	}
	if !foundSecretMount {
		t.Fatal("expected HF secret mount in init container for gated repo")
	}

	for _, m := range job.Spec.Template.Spec.Containers[0].VolumeMounts {
		if m.Name == testDataHFAuthVolumeName {
			t.Fatalf("adapter must not mount HF secret volume")
		}
	}
}

func TestBuildJobWithHFTestDataMissingInitImage(t *testing.T) {
	cfg := &jobConfig{
		jobID:          "job-hf-no-image",
		resourceGUID:   "guid-hf-no-image",
		benchmarkIndex: 0,
		namespace:      "default",
		providerID:     "provider-1",
		benchmarkID:    "bench-1",
		adapterImage:   "adapter:latest",
		defaultEnv:     []api.EnvVar{},
		testDataHF: hfTestDataConfig{
			repoID: "cais/mmlu",
		},
	}

	_, err := buildJob(cfg, nil)
	if err == nil {
		t.Fatal("expected error when HF test data is set but init image is missing")
	}
}
