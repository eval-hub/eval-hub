package k8s

// Helper wrapper around the Kubernetes clientset.
import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/retry"

	"github.com/eval-hub/eval-hub/pkg/api"
)

// KubernetesHelper wraps the Kubernetes client-go client and exposes methods to interact with the cluster.
// Keeping this abstraction in one place allows all call sites to stay unchanged if we switch
// to a different underlying Kubernetes client implementation.
type KubernetesHelper struct {
	clientset     kubernetes.Interface
	dynamicClient dynamic.Interface
	recorder      record.EventRecorder
	broadcaster   record.EventBroadcaster
}

var hardwareProfileGVR = schema.GroupVersionResource{
	Group:    hardwareProfileAPIGroup,
	Version:  hardwareProfileAPIVersion,
	Resource: hardwareProfileResource,
}

var localQueueGVR = schema.GroupVersionResource{
	Group:    "kueue.x-k8s.io",
	Version:  "v1beta1",
	Resource: "localqueues",
}

func loadKubernetesConfig() (*rest.Config, error) {
	config, err := rest.InClusterConfig()
	if err != nil {
		loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
		configOverrides := &clientcmd.ConfigOverrides{}
		config, err = clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
			loadingRules,
			configOverrides,
		).ClientConfig()
		if err != nil {
			return nil, err
		}
	}
	return config, nil
}

// NewKubernetesHelper builds a Kubernetes client (in-cluster config, then default kubeconfig)
// and returns a KubernetesHelper.
func NewKubernetesHelper() (*KubernetesHelper, error) {
	config, err := loadKubernetesConfig()
	if err != nil {
		return nil, err
	}
	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	dynamicClient, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	broadcaster := record.NewBroadcaster()
	broadcaster.StartRecordingToSink(&typedcorev1.EventSinkImpl{Interface: clientset.CoreV1().Events("")})
	recorder := broadcaster.NewRecorder(scheme.Scheme, corev1.EventSource{Component: "evalhub-server"})
	return &KubernetesHelper{
		clientset:     clientset,
		dynamicClient: dynamicClient,
		recorder:      recorder,
		broadcaster:   broadcaster,
	}, nil
}

// Close shuts down the event broadcaster, stopping its background goroutines.
// It should be called when the helper is no longer needed.
func (h *KubernetesHelper) Close() error {
	if h.broadcaster != nil {
		h.broadcaster.Shutdown()
	}
	return nil
}

// NewKubernetesHelperWithClientset returns a helper backed by the given clientset.
// It is intended for unit tests that need deterministic Kubernetes API behavior.
func NewKubernetesHelperWithClientset(clientset kubernetes.Interface) *KubernetesHelper {
	return &KubernetesHelper{clientset: clientset}
}

// NewKubernetesHelperWithRecorder returns a helper backed by the given clientset and recorder.
// It is intended for unit tests that need to assert on emitted Kubernetes Events.
func NewKubernetesHelperWithRecorder(clientset kubernetes.Interface, recorder record.EventRecorder) *KubernetesHelper {
	return &KubernetesHelper{clientset: clientset, recorder: recorder}
}

// GetHardwareProfile fetches a HardwareProfile custom resource by name in the given namespace.
func (h *KubernetesHelper) GetHardwareProfile(ctx context.Context, namespace, name string) (*unstructured.Unstructured, error) {
	if namespace == "" || name == "" {
		return nil, fmt.Errorf("namespace and name are required")
	}
	if h.dynamicClient == nil {
		return nil, fmt.Errorf("dynamic kubernetes client is not configured")
	}
	return h.dynamicClient.Resource(hardwareProfileGVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
}

// ListHardwareProfiles lists profiles from the configured platform namespace.
func (h *KubernetesHelper) ListHardwareProfiles(ctx context.Context, namespace string) (*unstructured.UnstructuredList, error) {
	if namespace == "" {
		return nil, fmt.Errorf("namespace is required")
	}
	if h.dynamicClient == nil {
		return nil, fmt.Errorf("dynamic kubernetes client is not configured")
	}
	return h.dynamicClient.Resource(hardwareProfileGVR).Namespace(namespace).List(ctx, metav1.ListOptions{})
}

// ListLocalQueues returns Kueue LocalQueues from a tenant namespace, including their Active
// condition when one is present.
func (h *KubernetesHelper) ListLocalQueues(ctx context.Context, namespace string) ([]api.QueueInfo, error) {
	if namespace == "" {
		return nil, fmt.Errorf("namespace is required")
	}
	if h.dynamicClient == nil {
		return nil, fmt.Errorf("dynamic kubernetes client is not configured")
	}

	list, err := h.dynamicClient.Resource(localQueueGVR).Namespace(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	queues := make([]api.QueueInfo, 0, len(list.Items))
	for _, item := range list.Items {
		queue := api.QueueInfo{Name: item.GetName(), Status: api.QueueAvailabilityUnknown}
		conditions, found, err := unstructured.NestedSlice(item.Object, "status", "conditions")
		if err != nil {
			return nil, fmt.Errorf("read LocalQueue %q conditions: %w", item.GetName(), err)
		}
		if found {
			for _, rawCondition := range conditions {
				condition, ok := rawCondition.(map[string]any)
				if !ok || condition["type"] != "Active" {
					continue
				}
				status, _ := condition["status"].(string)
				switch status {
				case "True":
					queue.Status = api.QueueAvailabilityActive
				case "False":
					queue.Status = api.QueueAvailabilityInactive
				}
				queue.Active = queue.Status == api.QueueAvailabilityActive
				queue.Reason, _ = condition["reason"].(string)
				queue.Message, _ = condition["message"].(string)
				break
			}
		}
		queues = append(queues, queue)
	}

	slices.SortFunc(queues, func(a, b api.QueueInfo) int {
		return strings.Compare(a.Name, b.Name)
	})
	return queues, nil
}

// DeleteHardwareProfile deletes a HardwareProfile custom resource by name in the given namespace.
func (h *KubernetesHelper) DeleteHardwareProfile(ctx context.Context, namespace, name string) error {
	if namespace == "" || name == "" {
		return fmt.Errorf("namespace and name are required")
	}
	if h.dynamicClient == nil {
		return fmt.Errorf("dynamic kubernetes client is not configured")
	}
	return h.dynamicClient.Resource(hardwareProfileGVR).Namespace(namespace).Delete(ctx, name, metav1.DeleteOptions{})
}

// CreateConfigMap creates a ConfigMap in the given namespace.
// name is the ConfigMap name; data is the key-value map for ConfigMap.Data.
// opts may be nil; use it to set labels and annotations.
func (h *KubernetesHelper) CreateConfigMap(
	ctx context.Context,
	namespace, name string,
	data map[string]string,
	opts *CreateConfigMapOptions,
) (*corev1.ConfigMap, error) {
	if namespace == "" || name == "" {
		return nil, fmt.Errorf("namespace and name are required")
	}
	ctx, span := startK8sSpan(ctx, "create_configmap", "ConfigMap", namespace, name)
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      name,
		},
		Data: data,
	}
	if opts != nil {
		if len(opts.Labels) > 0 {
			cm.Labels = opts.Labels
		}
		if len(opts.Annotations) > 0 {
			cm.Annotations = opts.Annotations
		}
	}
	created, err := h.clientset.CoreV1().ConfigMaps(namespace).Create(ctx, cm, metav1.CreateOptions{})
	endK8sSpan(span, err)
	return created, err
}

// CreateJob creates a Job in the given namespace.
func (h *KubernetesHelper) CreateJob(ctx context.Context, job *batchv1.Job) (*batchv1.Job, error) {
	if job == nil || job.Namespace == "" || job.Name == "" {
		return nil, fmt.Errorf("job, namespace, and name are required")
	}
	ctx, span := startK8sSpan(ctx, "create_job", "Job", job.Namespace, job.Name)
	created, err := h.clientset.BatchV1().Jobs(job.Namespace).Create(ctx, job, metav1.CreateOptions{})
	endK8sSpan(span, err)
	return created, err
}

// GetJob returns the Job with the given name in namespace.
func (h *KubernetesHelper) GetJob(ctx context.Context, namespace, name string) (*batchv1.Job, error) {
	if namespace == "" || name == "" {
		return nil, fmt.Errorf("namespace and name are required")
	}
	return h.clientset.BatchV1().Jobs(namespace).Get(ctx, name, metav1.GetOptions{})
}

// GetService returns the Service with the given name in namespace.
func (h *KubernetesHelper) GetService(ctx context.Context, namespace, name string) (*corev1.Service, error) {
	if namespace == "" || name == "" {
		return nil, fmt.Errorf("namespace and name are required")
	}
	return h.clientset.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{})
}

// DeleteJob deletes a Job in the given namespace.
func (h *KubernetesHelper) DeleteJob(ctx context.Context, namespace, name string, opts metav1.DeleteOptions) error {
	if namespace == "" || name == "" {
		return fmt.Errorf("namespace and name are required")
	}
	ctx, span := startK8sSpan(ctx, "delete_job", "Job", namespace, name)
	err := h.clientset.BatchV1().Jobs(namespace).Delete(ctx, name, opts)
	endK8sSpan(span, err)
	return err
}

// DeleteConfigMap deletes a ConfigMap in the given namespace.
func (h *KubernetesHelper) DeleteConfigMap(ctx context.Context, namespace, name string) error {
	if namespace == "" || name == "" {
		return fmt.Errorf("namespace and name are required")
	}
	ctx, span := startK8sSpan(ctx, "delete_configmap", "ConfigMap", namespace, name)
	err := h.clientset.CoreV1().ConfigMaps(namespace).Delete(ctx, name, metav1.DeleteOptions{})
	endK8sSpan(span, err)
	return err
}

// CreateNetworkPolicy creates a NetworkPolicy in the policy's namespace.
func (h *KubernetesHelper) CreateNetworkPolicy(ctx context.Context, policy *networkingv1.NetworkPolicy) (*networkingv1.NetworkPolicy, error) {
	if policy == nil || policy.Namespace == "" || policy.Name == "" {
		return nil, fmt.Errorf("network policy, namespace, and name are required")
	}
	ctx, span := startK8sSpan(ctx, "create_network_policy", "NetworkPolicy", policy.Namespace, policy.Name)
	created, err := h.clientset.NetworkingV1().NetworkPolicies(policy.Namespace).Create(ctx, policy, metav1.CreateOptions{})
	endK8sSpan(span, err)
	return created, err
}

// GetNetworkPolicy returns the NetworkPolicy with the given name in namespace.
func (h *KubernetesHelper) GetNetworkPolicy(ctx context.Context, namespace, name string) (*networkingv1.NetworkPolicy, error) {
	if namespace == "" || name == "" {
		return nil, fmt.Errorf("namespace and name are required")
	}
	return h.clientset.NetworkingV1().NetworkPolicies(namespace).Get(ctx, name, metav1.GetOptions{})
}

// SetNetworkPolicyOwner sets a single owner reference on the NetworkPolicy.
func (h *KubernetesHelper) SetNetworkPolicyOwner(ctx context.Context, namespace, name string, owner metav1.OwnerReference) error {
	if namespace == "" || name == "" {
		return fmt.Errorf("namespace and name are required")
	}
	ctx, span := startK8sSpan(ctx, "set_network_policy_owner", "NetworkPolicy", namespace, name)
	var err error
	defer func() { endK8sSpan(span, err) }()

	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		policy, getErr := h.clientset.NetworkingV1().NetworkPolicies(namespace).Get(ctx, name, metav1.GetOptions{})
		if getErr != nil {
			return getErr
		}
		policy.OwnerReferences = []metav1.OwnerReference{owner}
		_, updateErr := h.clientset.NetworkingV1().NetworkPolicies(namespace).Update(ctx, policy, metav1.UpdateOptions{})
		return updateErr
	})
	return err
}

// ListJobs returns Jobs matching the label selector.
func (h *KubernetesHelper) ListJobs(ctx context.Context, namespace, labelSelector string) ([]batchv1.Job, error) {
	if namespace == "" {
		return nil, fmt.Errorf("namespace is required")
	}
	list, err := h.clientset.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{LabelSelector: labelSelector})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

// ListConfigMaps returns ConfigMaps matching the label selector.
func (h *KubernetesHelper) ListConfigMaps(ctx context.Context, namespace, labelSelector string) ([]corev1.ConfigMap, error) {
	if namespace == "" {
		return nil, fmt.Errorf("namespace is required")
	}
	list, err := h.clientset.CoreV1().ConfigMaps(namespace).List(ctx, metav1.ListOptions{LabelSelector: labelSelector})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

// GetConfigMap returns the ConfigMap with the given name in namespace.
func (h *KubernetesHelper) GetConfigMap(ctx context.Context, namespace, name string) (*corev1.ConfigMap, error) {
	if namespace == "" || name == "" {
		return nil, fmt.Errorf("namespace and name are required")
	}
	return h.clientset.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
}

// SetConfigMapOwner sets a single owner reference on the ConfigMap.
func (h *KubernetesHelper) SetConfigMapOwner(ctx context.Context, namespace, name string, owner metav1.OwnerReference) error {
	if namespace == "" || name == "" {
		return fmt.Errorf("namespace and name are required")
	}
	ctx, span := startK8sSpan(ctx, "set_configmap_owner", "ConfigMap", namespace, name)
	var err error
	defer func() { endK8sSpan(span, err) }()

	cm, err := h.clientset.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	cm.OwnerReferences = []metav1.OwnerReference{owner}
	_, err = h.clientset.CoreV1().ConfigMaps(namespace).Update(ctx, cm, metav1.UpdateOptions{})
	return err
}

// GetSecret returns the Secret with the given name in namespace.
func (h *KubernetesHelper) GetSecret(ctx context.Context, namespace, name string) (*corev1.Secret, error) {
	if namespace == "" || name == "" {
		return nil, fmt.Errorf("namespace and name are required")
	}
	return h.clientset.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
}

// CreateSecret creates a Secret in the given namespace.
func (h *KubernetesHelper) CreateSecret(ctx context.Context, namespace string, secret *corev1.Secret) (*corev1.Secret, error) {
	if secret == nil || namespace == "" || secret.Name == "" {
		return nil, fmt.Errorf("secret, namespace, and name are required")
	}
	ctx, span := startK8sSpan(ctx, "create_secret", "Secret", namespace, secret.Name)
	secret.Namespace = namespace
	created, err := h.clientset.CoreV1().Secrets(namespace).Create(ctx, secret, metav1.CreateOptions{})
	endK8sSpan(span, err)
	return created, err
}

// DeleteSecret deletes a Secret in the given namespace.
func (h *KubernetesHelper) DeleteSecret(ctx context.Context, namespace, name string, opts metav1.DeleteOptions) error {
	if namespace == "" || name == "" {
		return fmt.Errorf("namespace and name are required")
	}
	ctx, span := startK8sSpan(ctx, "delete_secret", "Secret", namespace, name)
	err := h.clientset.CoreV1().Secrets(namespace).Delete(ctx, name, opts)
	endK8sSpan(span, err)
	return err
}

// ListSecrets returns Secrets matching the label selector.
func (h *KubernetesHelper) ListSecrets(ctx context.Context, namespace, labelSelector string) ([]corev1.Secret, error) {
	if namespace == "" {
		return nil, fmt.Errorf("namespace is required")
	}
	list, err := h.clientset.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{LabelSelector: labelSelector})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

// SetSecretOwner sets a single owner reference on the Secret.
func (h *KubernetesHelper) SetSecretOwner(ctx context.Context, namespace, name string, owner metav1.OwnerReference) error {
	if namespace == "" || name == "" {
		return fmt.Errorf("namespace and name are required")
	}
	ctx, span := startK8sSpan(ctx, "set_secret_owner", "Secret", namespace, name)
	var err error
	defer func() { endK8sSpan(span, err) }()

	secret, err := h.clientset.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	secret.OwnerReferences = []metav1.OwnerReference{owner}
	_, err = h.clientset.CoreV1().Secrets(namespace).Update(ctx, secret, metav1.UpdateOptions{})
	return err
}

// ListPods returns Pods matching the label selector.
func (h *KubernetesHelper) ListPods(ctx context.Context, namespace, labelSelector string) ([]corev1.Pod, error) {
	if namespace == "" {
		return nil, fmt.Errorf("namespace is required")
	}
	list, err := h.clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: labelSelector})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

// StreamPodLogs streams plain-text logs for a pod container directly to w.
func (h *KubernetesHelper) StreamPodLogs(ctx context.Context, namespace, podName string, opts *corev1.PodLogOptions, w io.Writer) error {
	if namespace == "" || podName == "" {
		return fmt.Errorf("namespace and pod name are required")
	}
	if opts == nil {
		opts = &corev1.PodLogOptions{}
	}
	req := h.clientset.CoreV1().Pods(namespace).GetLogs(podName, opts)
	stream, err := req.Stream(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	_, err = io.Copy(w, stream)
	return err
}

// EmitEvent emits a Kubernetes Event against the given Job using the configured EventRecorder.
// eventtype must be corev1.EventTypeNormal or corev1.EventTypeWarning.
// Returns an error if the recorder is not configured or job is nil; the recorder records asynchronously.
func (h *KubernetesHelper) EmitEvent(job *batchv1.Job, eventtype, reason, messageFmt string, args ...any) error {
	if h.recorder == nil {
		return fmt.Errorf("event recorder is not configured")
	}
	if job == nil {
		return fmt.Errorf("job is required")
	}
	if eventtype != corev1.EventTypeNormal && eventtype != corev1.EventTypeWarning {
		return fmt.Errorf("unsupported event type %q: must be %q or %q", eventtype, corev1.EventTypeNormal, corev1.EventTypeWarning)
	}
	h.recorder.Eventf(job, eventtype, reason, messageFmt, args...)
	return nil
}

// PatchJobStatusAnnotation patches the trustyai.opendatahub.io/evaluation-status annotation on a Job
// with a JSON-encoded status payload. The annotation is best-effort; callers must not block on failures.
func (h *KubernetesHelper) PatchJobStatusAnnotation(ctx context.Context, namespace, name string, payload map[string]any) error {
	if namespace == "" || name == "" {
		return fmt.Errorf("namespace and name are required")
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal annotation payload: %w", err)
	}
	patch := map[string]any{
		"metadata": map[string]any{
			"annotations": map[string]string{
				annotationEvaluationStatusKey: string(data),
			},
		},
	}
	patchBytes, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("marshal patch: %w", err)
	}
	ctx, span := startK8sSpan(ctx, "patch_job_status_annotation", "Job", namespace, name)
	_, err = h.clientset.BatchV1().Jobs(namespace).Patch(ctx, name, types.StrategicMergePatchType, patchBytes, metav1.PatchOptions{})
	endK8sSpan(span, err)
	return err
}

// PatchJobPhaseLabel patches the trustyai.opendatahub.io/evaluation-phase label on a Job.
// Patching metadata labels does not restart the Job or its Pods.
func (h *KubernetesHelper) PatchJobPhaseLabel(ctx context.Context, namespace, name, phase string) error {
	if namespace == "" || name == "" {
		return fmt.Errorf("namespace and name are required")
	}
	if phase == "" {
		return fmt.Errorf("phase is required")
	}
	patch := map[string]any{
		"metadata": map[string]any{
			"labels": map[string]string{
				labelEvaluationPhaseKey: phase,
			},
		},
	}
	patchBytes, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("marshal patch: %w", err)
	}
	ctx, span := startK8sSpan(ctx, "patch_job_phase_label", "Job", namespace, name)
	_, err = h.clientset.BatchV1().Jobs(namespace).Patch(ctx, name, types.StrategicMergePatchType, patchBytes, metav1.PatchOptions{})
	endK8sSpan(span, err)
	return err
}

// CreateConfigMapOptions holds optional metadata for CreateConfigMap.
type CreateConfigMapOptions struct {
	Labels      map[string]string
	Annotations map[string]string
}
