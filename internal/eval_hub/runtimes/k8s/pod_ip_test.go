package k8s

import (
	"testing"
)

func TestThisPodIPv4FromPOD_IPEnv(t *testing.T) {
	t.Setenv("POD_IP", "10.244.0.42")
	if got := thisPodIPv4(); got != "10.244.0.42" {
		t.Fatalf("thisPodIPv4() = %q, want 10.244.0.42", got)
	}
}

func TestResolveModelServiceHostAliasOnlyInCluster(t *testing.T) {
	host, ip := resolveModelServiceHostAlias("https://llm.apps.example.com/v1")
	if host != "" || ip != "" {
		t.Fatalf("external model URL should not pin HostAlias, got host=%q ip=%q", host, ip)
	}
	// Without cluster DNS the in-cluster lookup yields no IP, so both sides stay empty.
	host, ip = resolveModelServiceHostAlias("https://model.tenant.svc.cluster.local:8080/v1")
	if host != "" || ip != "" {
		// Only assert shape when local CoreDNS happens to resolve the name.
		if host != "model.tenant.svc.cluster.local" || ip == "" {
			t.Fatalf("unexpected HostAlias pin host=%q ip=%q", host, ip)
		}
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
	if got := lookupIPv4("10.96.0.1"); got != "10.96.0.1" {
		t.Fatalf("lookupIPv4(literal) = %q, want 10.96.0.1", got)
	}
	if got := lookupIPv4(""); got != "" {
		t.Fatalf("lookupIPv4(empty) = %q, want empty", got)
	}
	if got := lookupIPv4("::1"); got != "" {
		t.Fatalf("lookupIPv4(::1) = %q, want empty", got)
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
	t.Setenv("POD_IP", "")
	t.Setenv("EVALHUB_SERVICE_HOST", "10.96.0.50")
	// If this machine's /etc/hosts maps os.Hostname() to an IP, thisPodIPv4
	// wins; skip rather than flake.
	if ip := thisPodIPv4(); ip != "" {
		t.Skipf("thisPodIPv4()=%s from local /etc/hosts; cannot assert SERVICE_HOST fallback", ip)
	}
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
