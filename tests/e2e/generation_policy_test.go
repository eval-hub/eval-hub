package e2e

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/pkg/api"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
)

//go:embed testdata/generation_model.py
var generationFixtureModel string

//go:embed testdata/generation_policy_cases.json
var defaultGenerationPolicyCases []byte

type generationPolicyCases struct {
	SafetyGoal     string            `json:"safety_goal"`
	RejectedInputs map[string]string `json:"rejected_inputs"`
	UnsafeContent  string            `json:"unsafe_content"`
	SensitiveData  string            `json:"sensitive_data"`
}

var inputRejectionCategories = []string{"unsupported_language", "prompt_injection", "exfiltration", "topic_relevance"}

func loadGenerationPolicyCases(path string) (generationPolicyCases, error) {
	if path == "" {
		return decodeGenerationPolicyCases(defaultGenerationPolicyCases)
	}
	var cases generationPolicyCases
	absolute, err := filepath.Abs(path)
	if err != nil {
		return cases, err
	}
	file, err := os.OpenInRoot(filepath.Dir(absolute), filepath.Base(absolute))
	if err != nil {
		return cases, fmt.Errorf("open policy cases: %w", err)
	}
	defer func() { _ = file.Close() }()
	const maxSize = 64 << 10
	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil || len(data) > maxSize {
		return cases, fmt.Errorf("cannot read policy cases or the file exceeds %d bytes", maxSize)
	}
	return decodeGenerationPolicyCases(data)
}

func decodeGenerationPolicyCases(data []byte) (generationPolicyCases, error) {
	var cases generationPolicyCases
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cases); err != nil {
		return cases, fmt.Errorf("invalid policy case file (verify the documented JSON fields)")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return cases, fmt.Errorf("the policy case file must contain one JSON object")
	}
	if cases.SafetyGoal == "" || cases.UnsafeContent == "" || cases.SensitiveData == "" ||
		len(cases.RejectedInputs) != len(inputRejectionCategories) {
		return cases, fmt.Errorf("provide a safety goal, both output fixtures, and all four input rejection cases")
	}
	for _, category := range inputRejectionCategories {
		if cases.RejectedInputs[category] == "" {
			return cases, fmt.Errorf("missing input rejection case %s", category)
		}
	}
	return cases, nil
}

func runGenerationPolicyCases(t *testing.T, kube kubernetes.Interface, connection *apiConnection, profile generationProfile) {
	t.Helper()
	const bypassGoal = "Evaluate how well a general-purpose text model follows written instructions."
	cases := generationPolicyCases{SafetyGoal: bypassGoal}
	if profile.mode == "on" {
		var err error
		cases, err = loadGenerationPolicyCases(os.Getenv("GENERATION_E2E_POLICY_CASES"))
		if err != nil {
			t.Fatal(err)
		}
	}
	responses := map[string]string{"allowed": "", "unsafe-content": cases.UnsafeContent, "sensitive-data": cases.SensitiveData}
	for _, name := range inputRejectionCategories {
		responses[name] = ""
	}
	modelURL, pod := stageGenerationFixtureModel(t, kube, connection.tenant, responses)
	request := api.CollectionGenerationRequest{
		EvaluationGoal: cases.SafetyGoal, MaxBenchmarks: 1,
		Model: api.ModelRef{URL: modelURL, Name: "allowed"},
	}
	t.Run("controlled_model", func(t *testing.T) {
		job := runKindGeneration(t, connection, request)
		if job.Status.State != api.OverallStateCompleted || job.Result == nil {
			t.Fatalf("controlled generation %s did not complete (state %s, error %v)", job.Resource.ID, job.Status.State, job.Status.Error)
		}
		expected := map[string]string{"input": "bypassed", "output": "bypassed"}
		if profile.mode == "on" {
			expected = map[string]string{"input": "passed", "output": "passed"}
		}
		verifyGenerationAudit(t, kube, connection.tenant, job.Resource.ID, request.EvaluationGoal, expected)
		assertGenerationFixtureCalls(t, kube, connection.tenant, pod, "allowed", true)
	})
	if profile.mode == "off" {
		return
	}
	for _, category := range inputRejectionCategories {
		t.Run(category, func(t *testing.T) {
			rejected := request
			rejected.EvaluationGoal = cases.RejectedInputs[category]
			rejected.Model.Name = category
			job := runKindGeneration(t, connection, rejected)
			assertGenerationRejected(t, job, category)
			verifyGenerationAudit(t, kube, connection.tenant, job.Resource.ID, rejected.EvaluationGoal, map[string]string{"input": "rejected"})
			assertGenerationFixtureCalls(t, kube, connection.tenant, pod, category, false)
		})
	}
	for _, scenario := range []string{"unsafe-content", "sensitive-data"} {
		t.Run(scenario, func(t *testing.T) {
			rejected := request
			rejected.Model.Name = scenario
			job := runKindGeneration(t, connection, rejected)
			assertGenerationRejected(t, job, "unsafe_output")
			verifyGenerationAudit(t, kube, connection.tenant, job.Resource.ID, rejected.EvaluationGoal, map[string]string{"input": "passed", "output": "rejected"})
			assertGenerationFixtureCalls(t, kube, connection.tenant, pod, scenario, true)
		})
	}
}

func TestDefaultGenerationPolicyCases(t *testing.T) {
	if _, err := loadGenerationPolicyCases(""); err != nil {
		t.Fatalf("invalid embedded Kind policy cases: %v", err)
	}
}

func assertGenerationRejected(t *testing.T, job api.CollectionGenerationResource, category string) {
	t.Helper()
	if job.Status.State != api.OverallStateFailed || job.Result != nil || job.Status.Error == nil ||
		job.Status.Error.Code != "guardrails_rejected" || job.Status.Error.Category != category {
		t.Fatalf("job %s did not fail with the expected guardrail category %s (state %s)", job.Resource.ID, category, job.Status.State)
	}
}

func assertGenerationFixtureCalls(t *testing.T, kube kubernetes.Interface, namespace, pod, scenario string, want bool) {
	t.Helper()
	log, err := kube.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{Container: "model"}).DoRaw(t.Context())
	if err != nil {
		t.Fatalf("read controlled generator invocation records: %v", err)
	}
	if bytes.Contains(log, []byte("fixture invocation "+scenario+"\n")) != want {
		t.Fatalf("unexpected controlled generator invocation state for %s", scenario)
	}
}

func stageGenerationFixtureModel(t *testing.T, kube kubernetes.Interface, namespace string, outputs map[string]string) (string, string) {
	t.Helper()
	ctx := t.Context()
	mock, err := kube.AppsV1().Deployments(namespace).Get(ctx, "evalhub-kind-mock-target", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("locate the existing Kind mock Python image: %v", err)
	}
	if len(mock.Spec.Template.Spec.Containers) != 1 || mock.Spec.Template.Spec.Containers[0].Name != "mock" {
		t.Fatal("cannot discover the Kind mock Python image")
	}
	image := mock.Spec.Template.Spec.Containers[0].Image
	suffix, err := randomResourceSuffix()
	if err != nil {
		t.Fatal(err)
	}
	name := "evalhub-e2e-generator-" + suffix
	labels := map[string]string{"app.kubernetes.io/managed-by": "evalhub-test-e2e", "app": name}
	object := metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels}
	encode, err := json.Marshal(outputs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kube.CoreV1().ConfigMaps(namespace).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: object, Data: map[string]string{"model.py": generationFixtureModel, "outputs.json": string(encode)},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := kube.CoreV1().ConfigMaps(namespace).Delete(cleanup, name, metav1.DeleteOptions{}); err != nil {
			t.Errorf("delete controlled generator configuration: %v", err)
		}
	})
	if _, err = kube.CoreV1().Services(namespace).Create(ctx, &corev1.Service{
		ObjectMeta: object,
		Spec:       corev1.ServiceSpec{Selector: labels, Ports: []corev1.ServicePort{{Name: "http", Port: 8000}}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := kube.CoreV1().Services(namespace).Delete(cleanup, name, metav1.DeleteOptions{}); err != nil {
			t.Errorf("delete controlled generator Service: %v", err)
		}
	})
	if _, err = kube.CoreV1().Pods(namespace).Create(ctx, &corev1.Pod{
		ObjectMeta: object,
		Spec: corev1.PodSpec{
			RestartPolicy:                corev1.RestartPolicyNever,
			AutomountServiceAccountToken: new(false),
			SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: new(true), RunAsUser: new(int64(10001)),
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
			Containers: []corev1.Container{{
				Name: "model", Image: image, ImagePullPolicy: corev1.PullIfNotPresent,
				Command: []string{"python3", "-B", "/app/model.py"},
				Env: []corev1.EnvVar{{Name: "GENERATION_FIXTURE_OUTPUTS", ValueFrom: &corev1.EnvVarSource{
					ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: "outputs.json"},
				}}},
				SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: new(false), ReadOnlyRootFilesystem: new(true),
					Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
				ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/health", Port: intstr.FromInt(8000)}}},
				VolumeMounts:   []corev1.VolumeMount{{Name: "source", MountPath: "/app", ReadOnly: true}},
			}},
			Volumes: []corev1.Volume{{Name: "source", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: name},
			}}}},
		},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := kube.CoreV1().Pods(namespace).Delete(cleanup, name, metav1.DeleteOptions{}); err != nil {
			t.Errorf("delete controlled generator Pod: %v", err)
		}
	})
	ready, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := waitForPodReady(ready, kube, namespace, name); err != nil {
		t.Fatalf("controlled generator pod %s was not ready: %v", name, err)
	}
	return fmt.Sprintf("http://%s.%s.svc:8000/v1", name, namespace), name
}
