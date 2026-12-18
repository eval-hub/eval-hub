package k8s

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
)

// newDevNetworkingRuntime builds a K8sRuntime backed by a fake clientset, in the
// same shape the other createBenchmarkResources unit tests use.
func newDevNetworkingRuntime() (*K8sRuntime, *fake.Clientset) {
	clientset := fake.NewClientset()
	return &K8sRuntime{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		helper: &KubernetesHelper{
			clientset:     clientset,
			dynamicClient: dynamicfake.NewSimpleDynamicClient(k8sruntime.NewScheme()),
		},
		serviceConfig: &config.Config{
			Sidecar: testSidecarConfig(),
			Service: &config.ServiceConfig{EvalInitImage: "eval-init-image"},
		},
	}, clientset
}

// TestBuildJobHostAliases covers the HostAlias assembly that pins the EvalHub
// Service (and, in Kind/dev, the model Service) so sidecar callbacks and model
// proxy traffic survive DNS saturation.
func TestBuildJobHostAliases(t *testing.T) {
	base := func() *jobConfig {
		return &jobConfig{
			jobID:               "job-hosts",
			resourceGUID:        "guid-hosts",
			benchmarkIndex:      0,
			namespace:           "tenant-a",
			providerID:          "provider-1",
			benchmarkID:         "bench-1",
			adapterImage:        "adapter:latest",
			evalHubServiceIP:    "10.96.0.50",
			evalHubInstanceName: "evalhub",
			evalHubCRNamespace:  "evalhub-ns",
		}
	}

	t.Run("evalhub alias only", func(t *testing.T) {
		job, err := buildJob(base(), nil)
		if err != nil {
			t.Fatalf("buildJob: %v", err)
		}
		aliases := job.Spec.Template.Spec.HostAliases
		if len(aliases) != 1 {
			t.Fatalf("expected 1 host alias, got %#v", aliases)
		}
		if aliases[0].IP != "10.96.0.50" {
			t.Fatalf("host alias IP = %q, want 10.96.0.50", aliases[0].IP)
		}
		want := []string{"evalhub.evalhub-ns.svc.cluster.local", "evalhub.evalhub-ns.svc"}
		if len(aliases[0].Hostnames) != len(want) {
			t.Fatalf("hostnames = %#v, want %#v", aliases[0].Hostnames, want)
		}
		for i := range want {
			if aliases[0].Hostnames[i] != want[i] {
				t.Fatalf("hostnames = %#v, want %#v", aliases[0].Hostnames, want)
			}
		}
	})

	t.Run("model alias appended", func(t *testing.T) {
		cfg := base()
		cfg.modelServiceHost = "model.tenant-a.svc.cluster.local"
		cfg.modelServiceIP = "10.244.0.7"
		job, err := buildJob(cfg, nil)
		if err != nil {
			t.Fatalf("buildJob: %v", err)
		}
		aliases := job.Spec.Template.Spec.HostAliases
		if len(aliases) != 2 {
			t.Fatalf("expected 2 host aliases, got %#v", aliases)
		}
		if aliases[1].IP != "10.244.0.7" || len(aliases[1].Hostnames) != 1 || aliases[1].Hostnames[0] != cfg.modelServiceHost {
			t.Fatalf("model host alias = %#v, want IP 10.244.0.7 host %q", aliases[1], cfg.modelServiceHost)
		}
	})

	t.Run("no alias without CR namespace", func(t *testing.T) {
		cfg := base()
		cfg.evalHubCRNamespace = ""
		job, err := buildJob(cfg, nil)
		if err != nil {
			t.Fatalf("buildJob: %v", err)
		}
		if aliases := job.Spec.Template.Spec.HostAliases; len(aliases) != 0 {
			t.Fatalf("expected no host aliases, got %#v", aliases)
		}
	})
}

// stubThisPodIPv4 pins the pod-IP seam for one test and restores it afterwards.
// thisPodIPv4() falls back to /etc/hosts, so a machine (or CI runner) that maps
// its own hostname would otherwise decide which branch runs.
func stubThisPodIPv4(t *testing.T, ip string) {
	t.Helper()
	previous := thisPodIPv4
	thisPodIPv4 = func() string { return ip }
	t.Cleanup(func() { thisPodIPv4 = previous })
}

// stubLookupIPv4 pins the DNS seam for one test and restores it afterwards.
// lookupIPv4() asks the local resolver, which only answers for names the
// machine's /etc/hosts or DNS server knows about.
func stubLookupIPv4(t *testing.T, ip string) {
	t.Helper()
	previous := lookupIPv4
	lookupIPv4 = func(string) string { return ip }
	t.Cleanup(func() { lookupIPv4 = previous })
}

// TestCreateBenchmarkResourcesSkipsNetworkPolicyInDevMode covers the
// EVALHUB_DISABLE_JOB_NETWORK_POLICY branch: Kind/dev must still create the Job
// (with callback HostAliases) but no per-execution NetworkPolicy.
func TestCreateBenchmarkResourcesSkipsNetworkPolicyInDevMode(t *testing.T) {
	t.Setenv(envDisableJobNetworkPolicy, "true")
	t.Setenv(evalHubInstanceNameEnv, "evalhub")
	t.Setenv("EVALHUB_SERVICE_HOST", "10.96.0.50")
	// Dev mode prefers this pod's IP over the ClusterIP, so pin the pod-IP
	// resolver empty to assert the SERVICE_HOST fallback deterministically.
	stubThisPodIPv4(t, "")

	providerID := "provider-1"
	evaluation := sampleEvaluation(providerID)
	runtime, clientset := newDevNetworkingRuntime()
	storage := &fakeStorage{providerConfigs: sampleProviders(providerID)}

	if err := runtime.createBenchmarkResources(context.Background(), runtime.logger, evaluation, &evaluation.Benchmarks[0], 0, storage); err != nil {
		t.Fatalf("createBenchmarkResources returned error: %v", err)
	}

	for _, action := range clientset.Actions() {
		if action.GetVerb() == "create" && action.GetResource().Resource == "networkpolicies" {
			t.Fatalf("dev mode must not create a job NetworkPolicy, got %s %s", action.GetVerb(), action.GetResource().Resource)
		}
	}

	jobs := listJobsByJobID(t, clientset, evaluation.Resource.ID)
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	spec := jobs[0].Spec.Template.Spec
	if len(spec.HostAliases) != 1 || spec.HostAliases[0].IP != "10.96.0.50" {
		t.Fatalf("expected callback HostAlias pinned to 10.96.0.50, got %#v", spec.HostAliases)
	}
	wantHost := "evalhub." + jobs[0].Namespace + ".svc.cluster.local"
	if len(spec.HostAliases[0].Hostnames) != 2 || spec.HostAliases[0].Hostnames[0] != wantHost {
		t.Fatalf("callback HostAlias hostnames = %#v, want %q first", spec.HostAliases[0].Hostnames, wantHost)
	}
	if spec.DNSConfig == nil || len(spec.DNSConfig.Options) != 1 || spec.DNSConfig.Options[0].Name != "ndots" {
		t.Fatalf("expected ndots override in dev mode, got %#v", spec.DNSConfig)
	}
}

// TestResolveEvalHubServiceIPGuards covers the fallback chain: no config, no
// instance name, no SERVICE_HOST, empty/invalid evalHubURL, and the hostname lookup.
func TestResolveEvalHubServiceIPGuards(t *testing.T) {
	t.Setenv(envDisableJobNetworkPolicy, "")
	t.Setenv("EVALHUB_SERVICE_HOST", "")
	// Pin both seams: thisPodIPv4() reads this host's /etc/hosts entry and
	// lookupIPv4() asks the local resolver, so neither answer is portable.
	stubThisPodIPv4(t, "")
	stubLookupIPv4(t, "10.99.0.9")

	if got := resolveEvalHubServiceIP(nil); got != "" {
		t.Fatalf("nil cfg = %q, want empty", got)
	}
	if got := resolveEvalHubServiceIP(&jobConfig{}); got != "" {
		t.Fatalf("empty instance name = %q, want empty", got)
	}
	cfg := &jobConfig{evalHubInstanceName: "evalhub"}
	if got := resolveEvalHubServiceIP(cfg); got != "" {
		t.Fatalf("no SERVICE_HOST and no evalHubURL = %q, want empty", got)
	}
	cfg.evalHubURL = "://missing-scheme"
	if got := resolveEvalHubServiceIP(cfg); got != "" {
		t.Fatalf("unparseable evalHubURL = %q, want empty", got)
	}
	cfg.evalHubURL = "https://evalhub.example:8080"
	if got := resolveEvalHubServiceIP(cfg); got != "10.99.0.9" {
		t.Fatalf("evalHubURL hostname lookup = %q, want the resolved 10.99.0.9", got)
	}
}

// TestLookupIPv4ResolvesName covers the real resolver path (not just literal
// IPs) through lookupIPv4Default. Whether "localhost" answers depends on the
// machine's /etc/hosts, systemd-resolved or the runner image, so the negative
// case is the hard assertion and a resolved "localhost" must be 127.0.0.1.
func TestLookupIPv4ResolvesName(t *testing.T) {
	if got := lookupIPv4Default("localhost"); got != "" && got != "127.0.0.1" {
		t.Fatalf("lookupIPv4Default(localhost) = %q, want 127.0.0.1 or empty", got)
	}
	if got := lookupIPv4Default("no-such-host.invalid"); got != "" {
		t.Fatalf("lookupIPv4Default(no-such-host.invalid) = %q, want empty", got)
	}
}

// TestResolveModelServiceHostAliasInvalidURL covers the parse/empty-host guard.
func TestResolveModelServiceHostAliasInvalidURL(t *testing.T) {
	for _, raw := range []string{"", "   ", "://missing-scheme", "https:///no-host"} {
		host, ip := resolveModelServiceHostAlias(raw)
		if host != "" || ip != "" {
			t.Fatalf("resolveModelServiceHostAlias(%q) = (%q, %q), want empty", raw, host, ip)
		}
	}
}

// TestGetService covers the KubernetesHelper.GetService accessor.
func TestGetService(t *testing.T) {
	clientset := fake.NewClientset(&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "evalhub", Namespace: "evalhub-ns"}})
	helper := &KubernetesHelper{clientset: clientset}

	svc, err := helper.GetService(context.Background(), "evalhub-ns", "evalhub")
	if err != nil {
		t.Fatalf("GetService: %v", err)
	}
	if svc.Name != "evalhub" {
		t.Fatalf("GetService name = %q, want evalhub", svc.Name)
	}
	if _, err := helper.GetService(context.Background(), "", "evalhub"); err == nil {
		t.Fatal("expected error for empty namespace")
	}
}
