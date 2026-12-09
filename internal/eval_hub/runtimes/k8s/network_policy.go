package k8s

import (
	"fmt"
	"os"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	annotationJobNetworkPolicyEgressKey   = "eval-hub.github.io/network-policy-egress"
	annotationJobNetworkPolicyEgressValue = "unmanaged-by-this-policy"
	// envDisableJobNetworkPolicy enables Kind/dev networking workarounds on the
	// EvalHub API Deployment:
	//  1) skip creating the per-execution ingress NetworkPolicy
	//  2) pin sidecar→EvalHub HostAliases to this API pod IP (bypass kube-proxy)
	//  3) pin in-cluster model DNS via HostAlias (avoids CoreDNS under fan-out)
	//  4) set job-pod resolv.conf ndots:2 (skip search-domain amplification)
	//
	// Kind/kindnet incorrectly isolates egress for pods selected by an
	// Ingress-only policy, which blackholes sidecar callbacks and model proxy
	// traffic. Explicit allow-all egress cannot be used here: NetworkPolicy
	// egress allows are a union, so it would punch through airgap egress
	// policies.
	//
	// MUST NOT be set in production: it removes job-pod ingress isolation (peers
	// can reach the sidecar), can pin callbacks to a single replica that
	// disappears on restart, and can freeze model proxy traffic to one backend
	// pod IP. Kind e2e (k8s-tests) sets this on the EvalHub Deployment only.
	envDisableJobNetworkPolicy = "EVALHUB_DISABLE_JOB_NETWORK_POLICY"
)

// evalHubDevNetworkingEnabled reports whether Kind/dev networking workarounds
// are on (EVALHUB_DISABLE_JOB_NETWORK_POLICY). Production must leave this unset.
func evalHubDevNetworkingEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(envDisableJobNetworkPolicy))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// jobNetworkPolicyDisabled reports whether per-execution job NetworkPolicies are off.
func jobNetworkPolicyDisabled() bool {
	return evalHubDevNetworkingEnabled()
}

// pinJobHostAliasesToPodIP reports whether callback HostAliases should prefer
// this API pod's IP over the Service ClusterIP (Kind/Podman only).
func pinJobHostAliasesToPodIP() bool {
	return evalHubDevNetworkingEnabled()
}

// buildJobNetworkPolicy denies peer-Pod ingress for one EvalHub execution.
// Egress is intentionally not selected by this policy until an egress contract is approved;
// Kubernetes therefore leaves egress to the other policies and platform controls in the Pod's
// namespace. This policy does not claim egress isolation.
func buildJobNetworkPolicy(cfg *jobConfig) (*networkingv1.NetworkPolicy, error) {
	if cfg == nil {
		return nil, fmt.Errorf("job config is required")
	}
	if cfg.namespace == "" {
		return nil, fmt.Errorf("job namespace is required")
	}
	if cfg.resourceGUID == "" {
		return nil, fmt.Errorf("job execution identity is required")
	}
	if problems := validation.IsValidLabelValue(cfg.resourceGUID); len(problems) > 0 {
		return nil, fmt.Errorf("job execution identity is invalid: %s", strings.Join(problems, "; "))
	}

	executionID := sanitizeLabelValue(cfg.resourceGUID)
	name := buildK8sName("evalhub", executionID, "-netpol")
	labels := jobLabels(cfg)

	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: cfg.namespace,
			Labels:    labels,
			Annotations: map[string]string{
				annotationJobNetworkPolicyEgressKey: annotationJobNetworkPolicyEgressValue,
			},
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{
				MatchLabels: map[string]string{
					labelAppKey:         labelAppValue,
					labelComponentKey:   labelComponentValue,
					labelExecutionIDKey: executionID,
				},
			},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress:     []networkingv1.NetworkPolicyIngressRule{},
		},
	}, nil
}

// jobMatchesExecution verifies a Job returned after an ambiguous create response has the
// server-generated identity expected by this request before treating it as our created Job.
func jobMatchesExecution(job, expected *batchv1.Job) bool {
	if job == nil || expected == nil || job.Namespace != expected.Namespace || job.Name != expected.Name {
		return false
	}
	executionID := expected.Spec.Template.Labels[labelExecutionIDKey]
	return executionID != "" &&
		job.Labels[labelExecutionIDKey] == executionID &&
		job.Spec.Template.Labels[labelExecutionIDKey] == executionID
}
