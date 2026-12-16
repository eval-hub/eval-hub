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

	"github.com/eval-hub/eval-hub/pkg/api"
	"github.com/eval-hub/eval-hub/tests/internal/generationfixture"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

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
	model := stageGenerationFixtureModel(t, kube, connection.tenant, responses)
	request := api.CollectionGenerationRequest{
		EvaluationGoal: cases.SafetyGoal, MaxBenchmarks: 1,
		Model: api.ModelRef{URL: model.URL, Name: "allowed"},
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
		if err := model.CheckCalls(t.Context(), "allowed", true); err != nil {
			t.Fatal(err)
		}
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
			if err := model.CheckCalls(t.Context(), category, false); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, scenario := range []string{"unsafe-content", "sensitive-data"} {
		t.Run(scenario, func(t *testing.T) {
			rejected := request
			rejected.Model.Name = scenario
			job := runKindGeneration(t, connection, rejected)
			assertGenerationRejected(t, job, "unsafe_output")
			verifyGenerationAudit(t, kube, connection.tenant, job.Resource.ID, rejected.EvaluationGoal, map[string]string{"input": "passed", "output": "rejected"})
			if err := model.CheckCalls(t.Context(), scenario, true); err != nil {
				t.Fatal(err)
			}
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

func stageGenerationFixtureModel(t *testing.T, kube kubernetes.Interface, namespace string, outputs map[string]string) *generationfixture.Model {
	t.Helper()
	mock, err := kube.AppsV1().Deployments(namespace).Get(t.Context(), "evalhub-kind-mock-target", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("locate the existing Kind mock Python image: %v", err)
	}
	if len(mock.Spec.Template.Spec.Containers) != 1 || mock.Spec.Template.Spec.Containers[0].Name != "mock" {
		t.Fatal("cannot discover the Kind mock Python image")
	}
	model, err := generationfixture.Start(t.Context(), kube, namespace, mock.Spec.Template.Spec.Containers[0].Image, new(int64(10001)), outputs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := model.Close(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	return model
}
