package k8s

import (
	"testing"
)

func TestThisPodIPv4FromPOD_IPEnv(t *testing.T) {
	t.Setenv("POD_IP", "10.244.0.42")
	if got := thisPodIPv4Default(); got != "10.244.0.42" {
		t.Fatalf("thisPodIPv4Default() = %q, want 10.244.0.42", got)
	}
}

// TestPodIPv4FromHostsFile covers the /etc/hosts parsing thisPodIPv4Default
// falls back to, from a fixture so nothing depends on this machine's hosts file.
func TestPodIPv4FromHostsFile(t *testing.T) {
	hosts := []byte(`# kubelet-managed /etc/hosts
127.0.0.1	localhost localhost.localdomain
10.244.0.42	pod-0 tenant-a.pod-0
::1	ipv6-only
not-an-ip	pod-0
10.244.0.43

`)
	if got := podIPv4FromHostsFile(hosts, "pod-0"); got != "10.244.0.42" {
		t.Fatalf("first name on a line = %q, want 10.244.0.42", got)
	}
	if got := podIPv4FromHostsFile(hosts, "tenant-a.pod-0"); got != "10.244.0.42" {
		t.Fatalf("second name on a line = %q, want 10.244.0.42", got)
	}
	if got := podIPv4FromHostsFile(hosts, "localhost"); got != "127.0.0.1" {
		t.Fatalf("localhost = %q, want 127.0.0.1", got)
	}
	if got := podIPv4FromHostsFile(hosts, "ipv6-only"); got != "" {
		t.Fatalf("IPv6-only entry = %q, want empty", got)
	}
	if got := podIPv4FromHostsFile(hosts, "missing"); got != "" {
		t.Fatalf("unknown name = %q, want empty", got)
	}
	if got := podIPv4FromHostsFile(nil, "pod-0"); got != "" {
		t.Fatalf("empty hosts file = %q, want empty", got)
	}
}

func TestResolveModelServiceHostAliasOnlyInCluster(t *testing.T) {
	// External endpoints are never pinned, even when they do resolve.
	stubLookupIPv4(t, "203.0.113.7")
	if host, ip := resolveModelServiceHostAlias("https://llm.apps.example.com/v1"); host != "" || ip != "" {
		t.Fatalf("external model URL should not pin HostAlias, got host=%q ip=%q", host, ip)
	}
	stubLookupIPv4(t, "10.244.0.7")
	host, ip := resolveModelServiceHostAlias("https://model.tenant.svc.cluster.local:8080/v1")
	if host != "model.tenant.svc.cluster.local" || ip != "10.244.0.7" {
		t.Fatalf("in-cluster model URL pin = (%q, %q), want (model.tenant.svc.cluster.local, 10.244.0.7)", host, ip)
	}
	// An unresolvable in-cluster name pins nothing rather than a half-built alias.
	stubLookupIPv4(t, "")
	if host, ip := resolveModelServiceHostAlias("https://model.tenant.svc.cluster.local:8080/v1"); host != "" || ip != "" {
		t.Fatalf("unresolvable in-cluster model URL pin = (%q, %q), want empty", host, ip)
	}
}

func TestJobDevDNSConfigGated(t *testing.T) {
	t.Setenv("EVALHUB_DISABLE_JOB_NETWORK_POLICY", "")
	if got := jobDevDNSConfig(); got != nil {
		t.Fatalf("jobDevDNSConfig() = %#v, want nil when Kind/dev networking is off", got)
	}
	t.Setenv("EVALHUB_DISABLE_JOB_NETWORK_POLICY", "true")
	got := jobDevDNSConfig()
	if got == nil || len(got.Options) != 1 || got.Options[0].Name != "ndots" || got.Options[0].Value == nil || *got.Options[0].Value != "2" {
		t.Fatalf("jobDevDNSConfig() = %#v, want ndots:2 when Kind/dev networking is on", got)
	}
}

func TestLookupIPv4PassthroughAndEmpty(t *testing.T) {
	if got := lookupIPv4Default("10.96.0.1"); got != "10.96.0.1" {
		t.Fatalf("lookupIPv4Default(literal) = %q, want 10.96.0.1", got)
	}
	if got := lookupIPv4Default(""); got != "" {
		t.Fatalf("lookupIPv4Default(empty) = %q, want empty", got)
	}
	if got := lookupIPv4Default("::1"); got != "" {
		t.Fatalf("lookupIPv4Default(::1) = %q, want empty", got)
	}
}

func TestResolveEvalHubServiceIPPrefersPodIPWhenDevNetworkingEnabled(t *testing.T) {
	t.Setenv("EVALHUB_DISABLE_JOB_NETWORK_POLICY", "true")
	t.Setenv("POD_IP", "10.244.1.9")
	t.Setenv("EVALHUB_SERVICE_HOST", "10.96.0.50")
	cfg := &jobConfig{evalHubInstanceName: "evalhub"}
	if got := resolveEvalHubServiceIP(cfg); got != "10.244.1.9" {
		t.Fatalf("resolveEvalHubServiceIP() = %q, want pod IP 10.244.1.9", got)
	}
}

func TestResolveEvalHubServiceIPPrefersClusterIPByDefault(t *testing.T) {
	t.Setenv("EVALHUB_DISABLE_JOB_NETWORK_POLICY", "")
	t.Setenv("POD_IP", "10.244.1.9")
	t.Setenv("EVALHUB_SERVICE_HOST", "10.96.0.50")
	cfg := &jobConfig{evalHubInstanceName: "evalhub"}
	if got := resolveEvalHubServiceIP(cfg); got != "10.96.0.50" {
		t.Fatalf("resolveEvalHubServiceIP() = %q, want ClusterIP 10.96.0.50", got)
	}
}

func TestResolveEvalHubServiceIPFallsBackToServiceHost(t *testing.T) {
	t.Setenv("EVALHUB_DISABLE_JOB_NETWORK_POLICY", "true")
	t.Setenv("EVALHUB_SERVICE_HOST", "10.96.0.50")
	// Pin the pod-IP resolver empty instead of skipping: thisPodIPv4() would
	// otherwise report whatever /etc/hosts says about this machine's hostname.
	stubThisPodIPv4(t, "")
	cfg := &jobConfig{evalHubInstanceName: "evalhub"}
	if got := resolveEvalHubServiceIP(cfg); got != "10.96.0.50" {
		t.Fatalf("resolveEvalHubServiceIP() = %q, want SERVICE_HOST 10.96.0.50", got)
	}
}

func TestIPv4String(t *testing.T) {
	if got := ipv4String(" 10.1.2.3 "); got != "10.1.2.3" {
		t.Fatalf("ipv4String = %q", got)
	}
	if got := ipv4String("::1"); got != "" {
		t.Fatalf("ipv4String(::1) = %q, want empty", got)
	}
	if got := ipv4String("nope"); got != "" {
		t.Fatalf("ipv4String(nope) = %q, want empty", got)
	}
}
