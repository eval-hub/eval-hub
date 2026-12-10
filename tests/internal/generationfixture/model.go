// Package generationfixture serves scripted model responses for generation tests.
package generationfixture

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
)

//go:embed model.py
var modelSource string

const modelPort = 8000

type Model struct {
	URL       string
	client    kubernetes.Interface
	namespace string
	name      string
}

// Start serves one scripted response per model name from a temporary tenant Service.
// Each response value replaces the rationale in an otherwise valid proposal.
func Start(ctx context.Context, client kubernetes.Interface, namespace, image string, uid *int64, responses map[string]string) (_ *Model, err error) {
	outputs, err := json.Marshal(responses)
	if err != nil {
		return nil, err
	}
	core := client.CoreV1()
	settings, err := core.ConfigMaps(namespace).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: "evalhub-test-generator-",
			Labels:       map[string]string{"app.kubernetes.io/managed-by": "evalhub-test-e2e"},
		},
		Data: map[string]string{"model.py": modelSource, "outputs.json": string(outputs)},
	}, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("create fixture generator config: %w", err)
	}
	model := &Model{
		URL:       fmt.Sprintf("http://%s.%s.svc:%d/v1", settings.Name, namespace, modelPort),
		client:    client,
		namespace: namespace,
		name:      settings.Name,
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, model.Close(context.WithoutCancel(ctx)))
		}
	}()

	labels := map[string]string{"app.kubernetes.io/managed-by": "evalhub-test-e2e", "app": settings.Name}
	object := metav1.ObjectMeta{
		Name:      settings.Name,
		Namespace: namespace,
		Labels:    labels,
		OwnerReferences: []metav1.OwnerReference{{
			APIVersion: "v1",
			Kind:       "ConfigMap",
			Name:       settings.Name,
			UID:        settings.UID,
		}},
	}
	if _, err = core.Services(namespace).Create(ctx, &corev1.Service{
		ObjectMeta: object,
		Spec:       corev1.ServiceSpec{Selector: labels, Ports: []corev1.ServicePort{{Name: "http", Port: modelPort}}},
	}, metav1.CreateOptions{}); err != nil {
		return nil, fmt.Errorf("create fixture generator Service: %w", err)
	}
	if _, err = core.Pods(namespace).Create(ctx, &corev1.Pod{
		ObjectMeta: object,
		Spec: corev1.PodSpec{
			RestartPolicy:                corev1.RestartPolicyNever,
			AutomountServiceAccountToken: new(false),
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot:   new(true),
				RunAsUser:      uid,
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []corev1.Container{{
				Name: "model", Image: image, ImagePullPolicy: corev1.PullIfNotPresent,
				Command: []string{"python3", "-B", "/fixture/model.py"},
				Env: []corev1.EnvVar{{Name: "GENERATION_FIXTURE_OUTPUTS", ValueFrom: &corev1.EnvVarSource{
					ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: settings.Name}, Key: "outputs.json"},
				}}},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("20m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
					Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
				},
				SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: new(false), ReadOnlyRootFilesystem: new(true),
					Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
				ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/health", Port: intstr.FromInt(modelPort)}}},
				VolumeMounts:   []corev1.VolumeMount{{Name: "source", MountPath: "/fixture", ReadOnly: true}},
			}},
			Volumes: []corev1.Volume{{Name: "source", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: settings.Name},
			}}}},
		},
	}, metav1.CreateOptions{}); err != nil {
		return nil, fmt.Errorf("create fixture generator Pod: %w", err)
	}
	err = wait.PollUntilContextTimeout(ctx, time.Second, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		pod, err := core.Pods(namespace).Get(ctx, model.name, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
			return false, fmt.Errorf("fixture generator exited: %s", pod.Status.Phase)
		}
		for _, condition := range pod.Status.Conditions {
			if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
				return true, nil
			}
		}
		return false, nil
	})
	if err != nil {
		return nil, fmt.Errorf("wait for fixture generator %s/%s: %w", namespace, model.name, err)
	}
	return model, nil
}

// CheckCalls verifies that a scenario did or did not reach the generator.
func (m *Model) CheckCalls(ctx context.Context, modelName string, want bool) error {
	log, err := m.client.CoreV1().Pods(m.namespace).GetLogs(m.name, &corev1.PodLogOptions{Container: "model"}).DoRaw(ctx)
	if err != nil {
		return fmt.Errorf("read fixture generator calls: %w", err)
	}
	if called := bytes.Contains(log, []byte("fixture invocation "+modelName+"\n")); called != want {
		return fmt.Errorf("fixture generator invocation for %q = %t, want %t", modelName, called, want)
	}
	return nil
}

// Close deletes the ConfigMap and its dependent Pod and Service.
func (m *Model) Close(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	policy := metav1.DeletePropagationBackground
	err := m.client.CoreV1().ConfigMaps(m.namespace).Delete(ctx, m.name, metav1.DeleteOptions{PropagationPolicy: &policy})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete fixture generator %s/%s: %w", m.namespace, m.name, err)
	}
	return nil
}
