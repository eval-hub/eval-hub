package features

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	networking "k8s.io/api/networking/v1"
	"sigs.k8s.io/yaml"
)

const networkManifestDir = "../../docs/manifests/network-restriction"

// The namespace allows must never add upstream access to the workload
// selected by the driver's empty egress list.
func TestSupervisorAllowances(t *testing.T) {
	for _, file := range []string{
		"11-networkpolicy-allow-dns.yaml",
		"12-networkpolicy-allow-model.yaml",
		"13-networkpolicy-allow-lookup.yaml",
		"14-networkpolicy-allow-gateway.yaml",
	} {
		t.Run(file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(networkManifestDir, file))
			if err != nil {
				t.Fatal(err)
			}
			var policy networking.NetworkPolicy
			if err := yaml.UnmarshalStrict(raw, &policy); err != nil {
				t.Fatal(err)
			}
			spec := policy.Spec
			if spec.PodSelector.MatchLabels["openshell.ai/boundary-role"] != "supervisor" {
				t.Fatal("only supervisors may initiate upstream connections")
			}
			if len(spec.Egress) != 1 || len(spec.Egress[0].To) != 1 || len(spec.Egress[0].Ports) == 0 {
				t.Fatal("expected a single destination with explicit ports")
			}
			peer := spec.Egress[0].To[0]
			if peer.NamespaceSelector == nil || len(peer.NamespaceSelector.MatchLabels) == 0 ||
				peer.PodSelector == nil || len(peer.PodSelector.MatchLabels) == 0 {
				t.Fatal("in-cluster destinations must select both namespace and pods")
			}
		})
	}
}

// The ANP types below model only the fields the manifests may use. Strict
// decoding rejects anything else, such as matchExpressions, namespaces or
// nodes peers, and port ranges, so a widened rule cannot slip past.
type anpSelector struct {
	MatchLabels map[string]string `json:"matchLabels"`
}

type anpPods struct {
	NamespaceSelector anpSelector `json:"namespaceSelector"`
	PodSelector       anpSelector `json:"podSelector"`
}

type anpPeer struct {
	Pods     *anpPods `json:"pods,omitempty"`
	Networks []string `json:"networks,omitempty"`
}

type anpPortNumber struct {
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
}

type anpPort struct {
	PortNumber *anpPortNumber `json:"portNumber"`
}

type anpRule struct {
	Name   string    `json:"name"`
	Action string    `json:"action"`
	To     []anpPeer `json:"to"`
	Ports  []anpPort `json:"ports,omitempty"`
}

type adminNetworkPolicy struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Priority int `json:"priority"`
		Subject  struct {
			Namespaces *anpSelector `json:"namespaces,omitempty"`
			Pods       *anpPods     `json:"pods,omitempty"`
		} `json:"subject"`
		Egress []anpRule `json:"egress"`
	} `json:"spec"`
}

func loadAdminNetworkPolicy(t *testing.T, file string) adminNetworkPolicy {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(networkManifestDir, file))
	if err != nil {
		t.Fatal(err)
	}
	var policy adminNetworkPolicy
	if err := yaml.UnmarshalStrict(raw, &policy); err != nil {
		t.Fatal(err)
	}
	if policy.Kind != "AdminNetworkPolicy" || len(policy.Spec.Egress) == 0 {
		t.Fatalf("%s: expected an AdminNetworkPolicy with egress rules", file)
	}
	return policy
}

// selectsPods reports whether the peer selects only labelled pods in
// labelled namespaces, with no CIDR alongside.
func selectsPods(peer anpPeer) bool {
	return peer.Pods != nil && len(peer.Networks) == 0 &&
		len(peer.Pods.NamespaceSelector.MatchLabels) != 0 && len(peer.Pods.PodSelector.MatchLabels) != 0
}

// explicitPorts reports whether every port is a single TCP or UDP port.
func explicitPorts(ports []anpPort) bool {
	if len(ports) == 0 {
		return false
	}
	for _, p := range ports {
		if p.PortNumber == nil || (p.PortNumber.Protocol != "TCP" && p.PortNumber.Protocol != "UDP") ||
			p.PortNumber.Port <= 0 || p.PortNumber.Port > 65535 {
			return false
		}
	}
	return true
}

func TestBackstopPreservesControlPaths(t *testing.T) {
	policy := loadAdminNetworkPolicy(t, "20-adminnetworkpolicy-backstop.yaml")
	egress := policy.Spec.Egress
	required := map[string]bool{"pass-paired-control": true, "pass-gateway": true}
	denied := false
	for _, rule := range egress {
		switch rule.Action {
		case "Deny":
			denied = true
			continue
		case "Pass":
		default:
			// Allow skips the NetworkPolicy tier entirely.
			t.Fatalf("rule %s: action %q is not permitted; use Pass or Deny", rule.Name, rule.Action)
		}
		// A Pass hands the decision to the NetworkPolicy tier, where the
		// driver's additive supervisor rule allows everything, so each one
		// must stay as narrow as an approved destination.
		if len(rule.To) != 1 || !selectsPods(rule.To[0]) || !explicitPorts(rule.Ports) {
			t.Fatalf("rule %s: a Pass needs exactly one pods peer with namespace and pod labels and explicit TCP/UDP ports", rule.Name)
		}
		if !required[rule.Name] {
			continue
		}
		if denied {
			t.Fatalf("control exception %s must come before the first deny", rule.Name)
		}
		if len(rule.Ports) != 1 || rule.Ports[0].PortNumber.Protocol != "TCP" {
			t.Fatalf("control exception %s must pass a single TCP port", rule.Name)
		}
		delete(required, rule.Name)
	}
	if len(required) != 0 {
		t.Fatalf("missing control exceptions: %v", required)
	}

	last := egress[len(egress)-1]
	var networks []string
	for _, peer := range last.To {
		networks = append(networks, peer.Networks...)
	}
	if last.Action != "Deny" || len(last.Ports) != 0 ||
		!slices.Contains(networks, "0.0.0.0/0") || !slices.Contains(networks, "::/0") {
		t.Fatal("the last egress rule must be a port-less Deny covering 0.0.0.0/0 and ::/0")
	}
}

// The admin tier cannot pair a source with its destination, so supervisors
// must be denied the control port that 20 passes to the driver's policy.
func TestSupervisorPeerDenyPrecedesControlPass(t *testing.T) {
	backstop := loadAdminNetworkPolicy(t, "20-adminnetworkpolicy-backstop.yaml")
	peerDeny := loadAdminNetworkPolicy(t, "19-adminnetworkpolicy-supervisor-peer-deny.yaml")

	if peerDeny.Spec.Priority < 0 || peerDeny.Spec.Priority >= backstop.Spec.Priority {
		t.Fatalf("peer deny priority %d must take precedence over backstop priority %d",
			peerDeny.Spec.Priority, backstop.Spec.Priority)
	}
	subject := peerDeny.Spec.Subject
	if subject.Namespaces != nil || subject.Pods == nil || backstop.Spec.Subject.Namespaces == nil ||
		!maps.Equal(subject.Pods.NamespaceSelector.MatchLabels, backstop.Spec.Subject.Namespaces.MatchLabels) ||
		!maps.Equal(subject.Pods.PodSelector.MatchLabels, map[string]string{"openshell.ai/boundary-role": "supervisor"}) {
		t.Fatal("peer deny must select only supervisors in the backstop's namespaces")
	}

	var control *anpRule
	for i := range backstop.Spec.Egress {
		if backstop.Spec.Egress[i].Name == "pass-paired-control" {
			control = &backstop.Spec.Egress[i]
		}
	}
	if control == nil || len(control.To) != 1 || control.To[0].Pods == nil || len(control.Ports) != 1 {
		t.Fatal("backstop is missing its pass-paired-control rule")
	}
	want := *control.Ports[0].PortNumber
	covered := false
	for _, rule := range peerDeny.Spec.Egress {
		if rule.Action != "Deny" {
			t.Fatalf("peer deny rule %s: only Deny is permitted", rule.Name)
		}
		if len(rule.To) != 1 || rule.To[0].Pods == nil || len(rule.To[0].Networks) != 0 ||
			!maps.Equal(rule.To[0].Pods.NamespaceSelector.MatchLabels, control.To[0].Pods.NamespaceSelector.MatchLabels) ||
			!maps.Equal(rule.To[0].Pods.PodSelector.MatchLabels, control.To[0].Pods.PodSelector.MatchLabels) {
			continue
		}
		if len(rule.Ports) == 0 || slices.ContainsFunc(rule.Ports, func(p anpPort) bool {
			return p.PortNumber != nil && *p.PortNumber == want
		}) {
			covered = true
		}
	}
	if !covered {
		t.Fatal("peer deny must deny supervisors the pass-paired-control destination and port")
	}
}
