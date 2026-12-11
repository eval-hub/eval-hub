package generationfixture

import (
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

const fixtureNamespace = "tenant"
const fixtureName = "test-generator"

func TestModelCloseDeletesEachResource(t *testing.T) {
	config := metav1.ObjectMeta{Name: fixtureName, Namespace: fixtureNamespace, UID: "config-uid"}
	service := metav1.ObjectMeta{Name: fixtureName, Namespace: fixtureNamespace, UID: "service-uid"}
	pod := metav1.ObjectMeta{Name: fixtureName, Namespace: fixtureNamespace, UID: "pod-uid"}
	client := fake.NewSimpleClientset(&corev1.ConfigMap{ObjectMeta: config},
		&corev1.Service{ObjectMeta: service}, &corev1.Pod{ObjectMeta: pod})
	model := &Model{
		client:     client,
		namespace:  fixtureNamespace,
		name:       fixtureName,
		configUID:  config.UID,
		serviceUID: service.UID,
		podUID:     pod.UID,
	}

	if err := model.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireFixtureRemoved(t, client)
	if err := model.Close(t.Context()); err != nil {
		t.Fatalf("repeated close: %v", err)
	}
}

func TestStartDeletesResourcesAfterReadinessFailure(t *testing.T) {
	client := fake.NewSimpleClientset()
	client.PrependReactor("create", "*", func(action ktesting.Action) (bool, runtime.Object, error) {
		object := action.(ktesting.CreateAction).GetObject().(metav1.Object)
		object.SetName(fixtureName)
		object.SetUID(types.UID(action.GetResource().Resource + "-uid"))
		return false, nil, nil
	})
	unavailable := errors.New("temporary readiness failure")
	client.PrependReactor("get", "pods", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, unavailable
	})

	model, err := Start(t.Context(), client, fixtureNamespace, "fixture-image", nil, nil)
	if model != nil || !errors.Is(err, unavailable) {
		t.Fatalf("start returned model %v and error %v, want readiness failure", model, err)
	}
	requireFixtureRemoved(t, client)
}

func requireFixtureRemoved(t *testing.T, client *fake.Clientset) {
	t.Helper()
	for _, resource := range []string{"pods", "services", "configmaps"} {
		_, err := client.Tracker().Get(corev1.SchemeGroupVersion.WithResource(resource), fixtureNamespace, fixtureName)
		if !apierrors.IsNotFound(err) {
			t.Errorf("%s fixture still exists or lookup failed: %v", resource, err)
		}
	}
}
