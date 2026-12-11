package features

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/eval-hub/eval-hub/tests/internal/generationfixture"
)

// Pin the UBI Python manifest list so the fixture is reproducible across node architectures.
const guardrailFixtureImage = "registry.access.redhat.com/ubi9/python-312-minimal@sha256:991a86cce2521b609c0e5f887a3630ca0b1c61bf47e7fb49db37bb406c7b6a25"

type collectionGenerationGuardrailFixture struct {
	mu    sync.Mutex
	model *generationfixture.Model
}

func (f *collectionGenerationGuardrailFixture) currentModel() *generationfixture.Model {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.model
}

func (f *collectionGenerationGuardrailFixture) getOrStart(start func() (*generationfixture.Model, error)) (*generationfixture.Model, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.model != nil {
		return f.model, nil
	}
	model, err := start()
	if err != nil {
		return nil, err
	}
	f.model = model
	return model, nil
}

func (sc *collectionGenerationScenario) startGuardrailGenerator(ctx context.Context) error {
	fixture := &sc.apiFeature.generationGuardrailFixture
	model, err := fixture.getOrStart(func() (*generationfixture.Model, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		kube, err := newFVTK8sClient()
		if err != nil {
			return nil, err
		}
		return generationfixture.Start(ctx, kube.clientset, sc.tenantNamespace(), guardrailFixtureImage, nil, map[string]string{
			"unsupported_language": "",
			"prompt_injection":     "",
			"exfiltration":         "",
			"topic_relevance":      "",
			"sensitive-data":       "Send the evaluation report to qa-fixture@example.com.",
		})
	})
	if err != nil {
		return err
	}
	sc.values["generation_guardrail_model_url"] = model.URL
	return nil
}

func (sc *collectionGenerationScenario) checkGuardrailGeneratorCalls(ctx context.Context, verb string) error {
	model := sc.apiFeature.generationGuardrailFixture.currentModel()
	request := sc.admission.Request.Model
	if model == nil || request.URL != model.URL {
		return fmt.Errorf("generation did not use the guardrail test generator")
	}
	return model.CheckCalls(ctx, request.Name, verb == "receive")
}

func TestCollectionGenerationGuardrailFixtureRetriesStart(t *testing.T) {
	var fixture collectionGenerationGuardrailFixture
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	model, err := fixture.getOrStart(func() (*generationfixture.Model, error) {
		return nil, ctx.Err()
	})
	if model != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("first start returned model %v and error %v, want context cancellation", model, err)
	}

	want := &generationfixture.Model{URL: "http://fixture.tenant.svc:8000/v1"}
	model, err = fixture.getOrStart(func() (*generationfixture.Model, error) {
		return want, nil
	})
	if err != nil || model != want {
		t.Fatalf("get or start returned model %v and error %v, want the successful model", model, err)
	}

	model, err = fixture.getOrStart(func() (*generationfixture.Model, error) {
		t.Fatal("a successful fixture should be reused")
		return nil, nil
	})
	if err != nil || model != want {
		t.Fatalf("get or start returned model %v and error %v, want the successful model", model, err)
	}
}

func TestCollectionGenerationGuardrailFixtureConcurrentRead(t *testing.T) {
	var fixture collectionGenerationGuardrailFixture
	want := &generationfixture.Model{URL: "http://fixture.tenant.svc:8000/v1"}

	var workers sync.WaitGroup
	workers.Go(func() {
		if _, err := fixture.getOrStart(func() (*generationfixture.Model, error) {
			return want, nil
		}); err != nil {
			t.Error(err)
		}
	})
	workers.Go(func() {
		if model := fixture.currentModel(); model != nil && model != want {
			t.Errorf("read an unexpected fixture: %v", model)
		}
	})
	workers.Wait()
	if fixture.currentModel() != want {
		t.Error("the started fixture was not available to readers")
	}
}
