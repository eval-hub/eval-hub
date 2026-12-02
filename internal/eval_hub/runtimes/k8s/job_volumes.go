package k8s

import (
	"fmt"
	"strings"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/runtimes/shared"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// mergeVolumesByName merges volume slices by name; first occurrence of each name is kept, later duplicates are skipped.
func mergeVolumesByName(slices ...[]corev1.Volume) []corev1.Volume {
	seen := make(map[string]bool)
	var out []corev1.Volume
	for _, sl := range slices {
		for _, v := range sl {
			if seen[v.Name] {
				continue
			}
			seen[v.Name] = true
			out = append(out, v)
		}
	}
	return out
}

// testDataEmptyDirVolumeSource sizes the test-data emptyDir from
// cfg.testDataSizeLimit (service.init.test_data_size_limit), keeping the
// historic default when unset so hand-built jobConfigs keep working.
func testDataEmptyDirVolumeSource(cfg *jobConfig) *corev1.EmptyDirVolumeSource {
	limit := resource.MustParse(defaultTestDataEmptyDirSizeLimit)
	if cfg != nil && cfg.testDataSizeLimit != nil {
		limit = cfg.testDataSizeLimit.DeepCopy()
	}
	return &corev1.EmptyDirVolumeSource{
		SizeLimit: &limit,
	}
}

func buildRuntimeContainerVolumesAndMounts(configMap string, cfg *jobConfig) ([]corev1.Volume, []corev1.VolumeMount) {
	volumes := []corev1.Volume{
		{
			Name: jobSpecVolumeName,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: configMap},
				},
			},
		},
		{
			Name: dataVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
		{
			Name: terminationFileVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
		// Pod namespace exposed via DownwardAPI so the adapter SDK can read it to set the
		// X-Tenant header on sidecar requests. Pod-level SA auto-mount is disabled, so the
		// standard /var/run/secrets/kubernetes.io/serviceaccount/namespace file is absent
		// on the adapter; we project it explicitly via DownwardAPI instead.
		{
			Name: adapterNamespaceVolumeName,
			VolumeSource: corev1.VolumeSource{
				Projected: &corev1.ProjectedVolumeSource{
					Sources: []corev1.VolumeProjection{{
						DownwardAPI: &corev1.DownwardAPIProjection{
							Items: []corev1.DownwardAPIVolumeFile{{
								Path: adapterNamespaceFile,
								FieldRef: &corev1.ObjectFieldSelector{
									FieldPath: "metadata.namespace",
								},
							}},
						},
					}},
				},
			},
		},
	}

	// Build volume mounts list
	volumeMounts := []corev1.VolumeMount{
		{
			Name:      jobSpecVolumeName,
			MountPath: jobSpecMountPath,
			SubPath:   jobSpecFileName,
			ReadOnly:  true,
		},
		{
			Name:      dataVolumeName,
			MountPath: dataMountPath,
		},
		{
			Name:      terminationFileVolumeName,
			MountPath: adapterTerminationSharedMountPath,
		},
		{
			Name:      adapterNamespaceVolumeName,
			MountPath: k8sSAMountPath,
			ReadOnly:  true,
		},
	}

	serviceCAConfigMap := cfg.serviceCAConfigMap
	// Ensure service CA volume/mount when configured (EvalHub API TLS).
	if serviceCAConfigMap != "" {
		volumes = ensureServiceCAVolume(volumes, serviceCAConfigMap)
		volumeMounts = ensureServiceCAMount(volumeMounts)
	}
	// Mount the operator-merged MLflow CA bundle when MLflow is configured so
	// MLFLOW_TRACKING_SERVER_CERT_PATH (if set) resolves inside the adapter.
	if cfg.mlflowCABundleConfigMap != "" && cfg.mlflowTrackingURI != "" {
		volumes = ensureMLFlowCABundleVolume(volumes, cfg.mlflowCABundleConfigMap)
		volumeMounts = ensureMLFlowCABundleMount(volumeMounts)
	}

	// Add OCI credentials volume/mount when a K8s secret connection is configured.
	if cfg.ociCredentialsSecret != "" {
		volumes = append(volumes, corev1.Volume{
			Name: ociCredentialsVolumeName,
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: cfg.ociCredentialsSecret,
				},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      ociCredentialsVolumeName,
			MountPath: ociAuthMountPath,
			SubPath:   ociDockerConfigSubPath,
			ReadOnly:  true,
		})
	}

	// Add model auth volume for the adapter. The sidecar is always active when modelAuthSecretRef
	// is set (k8s_runtime.go unconditionally redirects the adapter URL to the sidecar), so there
	// is only one adapter path: a projected volume of passthrough keys (hf-token, ca_cert, both
	// optional) from the real secret. When credential injection is also active
	// (modelInternalRefSecretName set), the internalRef secret is prepended so the adapter
	// receives the synthetic ref tokens alongside the passthrough keys.
	if cfg.modelAuthSecretRef != "" && !cfg.generationWorkload {
		optionalTrue := true
		projectedSources := []corev1.VolumeProjection{
			{
				Secret: &corev1.SecretProjection{
					LocalObjectReference: corev1.LocalObjectReference{Name: cfg.modelAuthSecretRef},
					Items: []corev1.KeyToPath{
						{Key: modelHFTokenKey, Path: modelHFTokenKey},
						{Key: modelCACertKey, Path: modelCACertKey},
					},
					Optional: &optionalTrue,
				},
			},
		}
		if cfg.modelInternalRefSecretName != "" {
			projectedSources = append([]corev1.VolumeProjection{
				{
					Secret: &corev1.SecretProjection{
						LocalObjectReference: corev1.LocalObjectReference{Name: cfg.modelInternalRefSecretName},
					},
				},
			}, projectedSources...)
		}
		volumes = append(volumes, corev1.Volume{
			Name: modelInternalAuthVolumeName,
			VolumeSource: corev1.VolumeSource{
				Projected: &corev1.ProjectedVolumeSource{Sources: projectedSources},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      modelInternalAuthVolumeName,
			MountPath: modelAuthMountPath,
			ReadOnly:  true,
		})
	}

	// PVC test data: mount the PVC directly — no init container required.
	// Git and S3 are exclusive with PVC (enforced by the API validator).
	// All test-data mounts are read-only on the adapter; result files go to /data.
	if hasS3TestData(cfg) || hasGitTestData(cfg) || hasHFTestData(cfg) {
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      testDataVolumeName,
			MountPath: testDataMountPath,
			ReadOnly:  true,
		})
	}

	if hasPVCTestData(cfg) {
		volumes = append(volumes, corev1.Volume{
			Name: testDataVolumeName,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: cfg.testDataPVC.claimName,
					ReadOnly:  true,
				},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      testDataVolumeName,
			MountPath: testDataMountPath,
			SubPath:   cfg.testDataPVC.subPath,
			ReadOnly:  true,
		})
	}

	if cfg.postProcessorDownloads != nil {
		// Init owns writes; computation containers only read the staged inputs.
		volumes = append(volumes, corev1.Volume{Name: postProcessorDataVolumeName, VolumeSource: corev1.VolumeSource{EmptyDir: testDataEmptyDirVolumeSource(cfg)}})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{Name: postProcessorDataVolumeName, MountPath: shared.PostProcessorStagingRoot, ReadOnly: true})
	}

	// Post-processing results and calibration PVCs are independent of benchmark test data.
	// Each reference is mounted directly, with Kubernetes applying sub_path as
	// for evaluation test data. A shared claim needs only one volume definition.
	for _, pvc := range cfg.postProcessorPVCs {
		volumes = append(volumes, corev1.Volume{
			Name: pvc.volumeName,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: pvc.claimName,
					ReadOnly:  true,
				},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      pvc.volumeName,
			MountPath: pvc.mountPath,
			ReadOnly:  true,
			SubPath:   pvc.subPath,
		})
	}

	return volumes, volumeMounts
}

const (
	guardrailCredentialsVolumeName = "generation-guardrails"
	guardrailsMountDir             = "/var/run/secrets/evalhub/guardrails"
	guardrailJWTFileName           = "service-account.jwt"
	guardrailCAKey                 = "ca-bundle.crt"
)

func buildSidecarContainerVolumesAndMounts(configMap string, cfg *jobConfig) ([]corev1.Volume, []corev1.VolumeMount) {
	volumes := []corev1.Volume{
		{
			Name: jobSpecVolumeName,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: configMap},
				},
			},
		},
		{
			Name: dataVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
		{
			Name: terminationFileVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
	}

	// Build volume mounts list
	volumeMounts := []corev1.VolumeMount{
		{
			Name:      jobSpecVolumeName,
			MountPath: jobSpecMountPath,
			SubPath:   jobSpecFileName,
			ReadOnly:  true,
		},
		{
			Name:      jobSpecVolumeName,
			MountPath: sidecarConfigMountPath,
			SubPath:   sidecarConfigFileName,
			ReadOnly:  true,
		},
		{
			Name:      dataVolumeName,
			MountPath: dataMountPath,
		},
		{
			Name:      terminationFileVolumeName,
			MountPath: adapterTerminationSharedMountPath,
		},
	}

	if safety := cfg.generationGuardrails; safety != nil {
		// Let a missing CA reach the worker as a pollable guardrail failure.
		optional := true
		expiration := int64(600)
		volumes = append(volumes, corev1.Volume{
			Name: guardrailCredentialsVolumeName,
			VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
				Sources: []corev1.VolumeProjection{
					{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
						Audience: safety.Endpoint, ExpirationSeconds: &expiration, Path: guardrailJWTFileName,
					}},
					{ConfigMap: &corev1.ConfigMapProjection{
						LocalObjectReference: corev1.LocalObjectReference{Name: safety.CAConfigMap},
						Items:                []corev1.KeyToPath{{Key: guardrailCAKey, Path: guardrailCAKey}}, Optional: &optional,
					}},
				},
			}},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name: guardrailCredentialsVolumeName, MountPath: guardrailsMountDir, ReadOnly: true,
		})
	}

	serviceCAConfigMap := cfg.serviceCAConfigMap
	// Ensure service CA volume/mount when configured (EvalHub API TLS).
	if serviceCAConfigMap != "" {
		volumes = ensureServiceCAVolume(volumes, serviceCAConfigMap)
		volumeMounts = ensureServiceCAMount(volumeMounts)
	}
	// Mount the operator-merged MLflow CA bundle so the sidecar can verify MLflow
	// over either the in-cluster Service hostname or the public Route.
	if cfg.mlflowCABundleConfigMap != "" && cfg.mlflowTrackingURI != "" {
		volumes = ensureMLFlowCABundleVolume(volumes, cfg.mlflowCABundleConfigMap)
		volumeMounts = ensureMLFlowCABundleMount(volumeMounts)
	}

	// Projected ServiceAccountToken for the sidecar only.
	// Pod-level auto-mount is disabled (AutomountServiceAccountToken=false on PodSpec) so that
	// the adapter cannot access the SA token. The sidecar needs it to authenticate callbacks to
	// the eval-hub API server (X-Tenant header via kube-rbac-proxy). On ROSA/STS clusters the
	// default auto-mounted token carries the wrong audience (AWS OIDC); projecting explicitly
	// gives us a token scoped to the Kubernetes API audience.
	{
		expSeconds := int64(3600)
		volumes = append(volumes, corev1.Volume{
			Name: evalhubSAVolumeName,
			VolumeSource: corev1.VolumeSource{
				Projected: &corev1.ProjectedVolumeSource{
					Sources: []corev1.VolumeProjection{
						{
							ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
								Path:              evalhubSATokenFile,
								ExpirationSeconds: &expSeconds,
							},
						},
					},
				},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      evalhubSAVolumeName,
			MountPath: k8sSAMountPath,
			ReadOnly:  true,
		})
	}

	// Add projected ServiceAccountToken volume for MLFlow authentication (sidecar proxies MLflow).
	// On ROSA/STS clusters, the auto-mounted SA token has the wrong audience
	// (AWS OIDC instead of Kubernetes API), so we mint a token with the default
	// audience that MLFlow's kubernetes-auth plugin can use for SelfSubjectAccessReview.
	if cfg.mlflowTrackingURI != "" {
		expSeconds := int64(3600)
		volumes = append(volumes, corev1.Volume{
			Name: mlflowTokenVolumeName,
			VolumeSource: corev1.VolumeSource{
				Projected: &corev1.ProjectedVolumeSource{
					Sources: []corev1.VolumeProjection{
						{
							ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
								Path:              mlflowTokenFile,
								ExpirationSeconds: &expSeconds,
							},
						},
					},
				},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      mlflowTokenVolumeName,
			MountPath: mlflowAuthMountPath,
			ReadOnly:  true,
		})
	}

	// Mount the real credentials secret in the sidecar whenever model auth is configured.
	// The sidecar needs it for ca_cert TLS and (in the credential-injection path) for
	// resolving ref tokens. The adapter never sees this volume.
	if cfg.modelAuthSecretRef != "" {
		volumes = append(volumes, corev1.Volume{
			Name: modelAuthVolumeName,
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: cfg.modelAuthSecretRef,
				},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      modelAuthVolumeName,
			MountPath: modelAuthMountPath,
			ReadOnly:  true,
		})
	}

	// Mount the init-metadata volume on the sidecar so it can read .git-metadata written
	// by the init container and report the resolved commit SHA to eval-hub.
	// The volume is declared by initContainerVolumesAndMounts; only the mount is added here.
	if hasGitTestData(cfg) || hasHFTestData(cfg) {
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      initMetadataVolumeName,
			MountPath: initMetadataMountPath,
			ReadOnly:  true,
		})
	}

	// Mount OCI credentials on the sidecar so it can proxy calls to the OCI registry.
	// The runtime container declares the same volume; mergeVolumesByName deduplicates it by name,
	// so declaring it here keeps this builder self-contained.
	if cfg.ociCredentialsSecret != "" {
		volumes = append(volumes, corev1.Volume{
			Name: ociCredentialsVolumeName,
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: cfg.ociCredentialsSecret,
				},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      ociCredentialsVolumeName,
			MountPath: ociAuthMountPath,
			SubPath:   ociDockerConfigSubPath,
			ReadOnly:  true,
		})
	}

	return volumes, volumeMounts
}

func initContainerVolumesAndMounts(cfg *jobConfig) ([]corev1.Container, []corev1.Volume, error) {
	var initContainers []corev1.Container
	var volumes []corev1.Volume

	// Staging init containers share the same resource settings.
	initResources := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse(defaultInitCPURequest),
			corev1.ResourceMemory: resource.MustParse(defaultInitMemoryRequest),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse(defaultInitCPULimit),
			corev1.ResourceMemory: resource.MustParse(defaultInitMemoryLimit),
		},
	}
	if cfg.testDataSizeLimit != nil {
		initResources.Requests[corev1.ResourceEphemeralStorage] = cfg.testDataSizeLimit.DeepCopy()
	}
	if cfg.postProcessorDownloads != nil {
		// Use the shared init executable instead of the ordinary single-source setup.
		container, sourceVolumes, err := postProcessorInitContainer(cfg, initResources)
		if err != nil {
			return nil, nil, err
		}
		return []corev1.Container{*container}, sourceVolumes, nil
	}

	if hasS3TestData(cfg) {
		if cfg.testDataInitImage == "" {
			return nil, nil, fmt.Errorf("init image is required when S3 test data is configured")
		}
		volumes = append(volumes, corev1.Volume{
			Name: testDataVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: testDataEmptyDirVolumeSource(cfg),
			},
		})
		volumes = append(volumes, corev1.Volume{
			Name: testDataSecretVolumeName,
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: cfg.testDataS3.secretRef,
				},
			},
		})

		s3Env := []corev1.EnvVar{
			{Name: envTestDataS3BucketName, Value: cfg.testDataS3.bucket},
			{Name: envTestDataS3KeyName, Value: normalizeS3Key(cfg.testDataS3.key)},
		}
		s3Env = appendTestDataInitTimeoutEnv(s3Env, cfg.testDataInitTimeout)

		initContainers = append(initContainers, corev1.Container{
			Name:            initContainerName,
			Image:           cfg.testDataInitImage,
			ImagePullPolicy: corev1.PullIfNotPresent,
			Command:         []string{defaultTestDataInitCmd},
			Resources:       initResources,
			Env:             s3Env,
			SecurityContext: defaultSecurityContext(),
			VolumeMounts: []corev1.VolumeMount{
				{
					Name:      testDataVolumeName,
					MountPath: testDataMountPath,
				},
				{
					Name:      testDataSecretVolumeName,
					MountPath: testDataInitMountPath,
					ReadOnly:  true,
				},
			},
		})
	}
	if hasGitTestData(cfg) {
		if cfg.testDataInitImage == "" {
			return nil, nil, fmt.Errorf("init image is required when git test data is configured")
		}
		volumes = append(volumes,
			corev1.Volume{
				Name: testDataVolumeName,
				VolumeSource: corev1.VolumeSource{
					EmptyDir: testDataEmptyDirVolumeSource(cfg),
				},
			},
			corev1.Volume{
				Name: initMetadataVolumeName,
				VolumeSource: corev1.VolumeSource{
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				},
			},
		)

		envVars := []corev1.EnvVar{
			{Name: envTestDataGitURLName, Value: cfg.testDataGit.url},
			{Name: envTestDataGitRefName, Value: cfg.testDataGit.ref},
		}
		envVars = appendTestDataInitTimeoutEnv(envVars, cfg.testDataInitTimeout)
		if cfg.testDataGit.subPath != "" {
			envVars = append(envVars, corev1.EnvVar{Name: envTestDataGitSubPathName, Value: cfg.testDataGit.subPath})
		}

		gitInitVolumeMounts := []corev1.VolumeMount{
			{
				Name:      testDataVolumeName,
				MountPath: testDataMountPath,
			},
			{
				Name:      initMetadataVolumeName,
				MountPath: initMetadataMountPath,
			},
		}

		if cfg.testDataGit.secretRef != "" {
			volumes = append(volumes, corev1.Volume{
				Name: testDataGitAuthVolumeName,
				VolumeSource: corev1.VolumeSource{
					Secret: &corev1.SecretVolumeSource{
						SecretName: cfg.testDataGit.secretRef,
					},
				},
			})
			gitInitVolumeMounts = append(gitInitVolumeMounts, corev1.VolumeMount{
				Name:      testDataGitAuthVolumeName,
				MountPath: testDataInitMountPath,
				ReadOnly:  true,
			})
		}

		initContainers = append(initContainers, corev1.Container{
			Name:            initContainerName,
			Image:           cfg.testDataInitImage,
			ImagePullPolicy: corev1.PullIfNotPresent,
			Command:         []string{defaultTestDataInitCmd},
			Resources:       initResources,
			Env:             envVars,
			SecurityContext: defaultSecurityContext(),
			VolumeMounts:    gitInitVolumeMounts,
		})
	}
	if hasHFTestData(cfg) {
		if cfg.testDataInitImage == "" {
			return nil, nil, fmt.Errorf("init image is required when Hugging Face test data is configured")
		}
		volumes = append(volumes,
			corev1.Volume{
				Name: testDataVolumeName,
				VolumeSource: corev1.VolumeSource{
					EmptyDir: testDataEmptyDirVolumeSource(cfg),
				},
			},
			corev1.Volume{
				Name: initMetadataVolumeName,
				VolumeSource: corev1.VolumeSource{
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				},
			},
		)

		envVars := []corev1.EnvVar{
			{Name: envTestDataHFRepoIDName, Value: cfg.testDataHF.repoID},
		}
		envVars = appendTestDataInitTimeoutEnv(envVars, cfg.testDataInitTimeout)
		if cfg.testDataHF.revision != "" {
			envVars = append(envVars, corev1.EnvVar{Name: envTestDataHFRevisionName, Value: cfg.testDataHF.revision})
		}
		if cfg.testDataHF.subPath != "" {
			envVars = append(envVars, corev1.EnvVar{Name: envTestDataHFSubPathName, Value: cfg.testDataHF.subPath})
		}

		hfInitVolumeMounts := []corev1.VolumeMount{
			{
				Name:      testDataVolumeName,
				MountPath: testDataMountPath,
			},
			{
				Name:      initMetadataVolumeName,
				MountPath: initMetadataMountPath,
			},
		}

		if cfg.testDataHF.secretRef != "" {
			volumes = append(volumes, corev1.Volume{
				Name: testDataHFAuthVolumeName,
				VolumeSource: corev1.VolumeSource{
					Secret: &corev1.SecretVolumeSource{
						SecretName: cfg.testDataHF.secretRef,
					},
				},
			})
			hfInitVolumeMounts = append(hfInitVolumeMounts, corev1.VolumeMount{
				Name:      testDataHFAuthVolumeName,
				MountPath: testDataInitMountPath,
				ReadOnly:  true,
			})
		}

		initContainers = append(initContainers, corev1.Container{
			Name:            initContainerName,
			Image:           cfg.testDataInitImage,
			ImagePullPolicy: corev1.PullIfNotPresent,
			Command:         []string{defaultTestDataInitCmd},
			Resources:       initResources,
			Env:             envVars,
			SecurityContext: defaultSecurityContext(),
			VolumeMounts:    hfInitVolumeMounts,
		})
	}
	return initContainers, volumes, nil
}

func appendTestDataInitTimeoutEnv(env []corev1.EnvVar, timeout time.Duration) []corev1.EnvVar {
	if timeout <= 0 {
		return env
	}
	value := timeout.String()
	env = append(env, corev1.EnvVar{Name: envTestDataInitTimeoutName, Value: value})
	return env
}

func ensureServiceCAVolume(volumes []corev1.Volume, configMapName string) []corev1.Volume {
	for _, volume := range volumes {
		if volume.Name == serviceCAVolumeName {
			return volumes
		}
	}
	return append(volumes, corev1.Volume{
		Name: serviceCAVolumeName,
		VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: configMapName},
			},
		},
	})
}

func ensureServiceCAMount(mounts []corev1.VolumeMount) []corev1.VolumeMount {
	for _, mount := range mounts {
		if mount.Name == serviceCAVolumeName {
			return mounts
		}
	}
	return append(mounts, corev1.VolumeMount{
		Name:      serviceCAVolumeName,
		MountPath: serviceCAMountPath,
		ReadOnly:  true,
	})
}

func ensureMLFlowCABundleVolume(volumes []corev1.Volume, configMapName string) []corev1.Volume {
	for _, volume := range volumes {
		if volume.Name == mlflowCABundleVolumeName {
			return volumes
		}
	}
	return append(volumes, corev1.Volume{
		Name: mlflowCABundleVolumeName,
		VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: configMapName},
			},
		},
	})
}

func ensureMLFlowCABundleMount(mounts []corev1.VolumeMount) []corev1.VolumeMount {
	for _, mount := range mounts {
		if mount.Name == mlflowCABundleVolumeName {
			return mounts
		}
	}
	return append(mounts, corev1.VolumeMount{
		Name:      mlflowCABundleVolumeName,
		MountPath: mlflowCABundleMountPath,
		ReadOnly:  true,
	})
}

func hasS3TestData(cfg *jobConfig) bool {
	if cfg.testDataS3.secretRef == "" || cfg.testDataS3.bucket == "" {
		return false
	}
	return normalizeS3Key(cfg.testDataS3.key) != ""
}

func hasPVCTestData(cfg *jobConfig) bool {
	return cfg.testDataPVC.claimName != ""
}

// hasGitTestData returns true when url and ref are both set.
// secretRef is intentionally not required here — public repos need no auth.
func hasGitTestData(cfg *jobConfig) bool {
	return cfg.testDataGit.url != "" && cfg.testDataGit.ref != ""
}

func hasHFTestData(cfg *jobConfig) bool {
	return strings.TrimSpace(cfg.testDataHF.repoID) != ""
}

func normalizeS3Key(key string) string {
	return strings.TrimPrefix(strings.TrimSpace(key), "/")
}
