package features

import (
	"context"
	"fmt"
	"sync"

	"github.com/eval-hub/eval-hub/tests/internal/generationfixture"
)

// Pin the UBI Python manifest list so the fixture is reproducible across node architectures.
const guardrailFixtureImage = "registry.access.redhat.com/ubi9/python-312-minimal@sha256:991a86cce2521b609c0e5f887a3630ca0b1c61bf47e7fb49db37bb406c7b6a25"

type collectionGenerationGuardrailFixture struct {
	once  sync.Once
	model *generationfixture.Model
	err   error
}

func (sc *collectionGenerationScenario) startGuardrailGenerator(ctx context.Context) error {
	fixture := &sc.apiFeature.generationGuardrailFixture
	fixture.once.Do(func() {
		kube, err := newFVTK8sClient()
		if err != nil {
			fixture.err = err
			return
		}
		fixture.model, fixture.err = generationfixture.Start(ctx, kube.clientset, sc.tenantNamespace(), guardrailFixtureImage, nil, map[string]string{
			"unsupported_language": "",
			"prompt_injection":     "",
			"exfiltration":         "",
			"topic_relevance":      "",
			"sensitive-data":       "Send the evaluation report to qa-fixture@example.com.",
		})
	})
	if fixture.err != nil {
		return fixture.err
	}
	sc.values["generation_guardrail_model_url"] = fixture.model.URL
	return nil
}

func (sc *collectionGenerationScenario) checkGuardrailGeneratorCalls(ctx context.Context, verb string) error {
	model := sc.apiFeature.generationGuardrailFixture.model
	request := sc.admission.Request.Model
	if model == nil || request.URL != model.URL {
		return fmt.Errorf("generation did not use the guardrail test generator")
	}
	return model.CheckCalls(ctx, request.Name, verb == "receive")
}
