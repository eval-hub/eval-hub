package main

import (
	"os"
	"path/filepath"
	"testing"

	networking "k8s.io/api/networking/v1"
	"sigs.k8s.io/yaml"
)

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
			raw, err := os.ReadFile(filepath.Join("../../../docs/manifests/network-restriction", file))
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

func TestReferenceCatalogIsMetadataOnly(t *testing.T) {
	raw, err := os.ReadFile("../../../reference-agents/catalog/reference-agent.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var provider struct {
		Runtime    any
		Benchmarks []struct {
			Metadata struct {
				Parameters []struct{ Name string }
			}
		}
	}
	if err := yaml.Unmarshal(raw, &provider); err != nil {
		t.Fatal(err)
	}
	if provider.Runtime != nil || len(provider.Benchmarks) != 2 {
		t.Fatal("expected two reference benchmarks without direct runtime dispatch")
	}
	for _, benchmark := range provider.Benchmarks {
		for _, param := range benchmark.Metadata.Parameters {
			if param.Name == "lookup_url" {
				t.Fatal("lookup destination must not be a job parameter")
			}
		}
	}
}

func TestBackstopPreservesControlPaths(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/manifests/network-restriction/20-adminnetworkpolicy-backstop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var policy struct {
		Spec struct {
			Egress []struct {
				Name, Action string
				Ports        []struct {
					PortNumber struct {
						Protocol string
						Port     int
					}
				}
				To []struct {
					Pods struct {
						NamespaceSelector, PodSelector struct {
							MatchLabels map[string]string
						}
					}
				}
			}
		}
	}
	if err := yaml.Unmarshal(raw, &policy); err != nil {
		t.Fatal(err)
	}
	required := map[string]bool{"pass-paired-control": true, "pass-gateway": true}
	for _, rule := range policy.Spec.Egress {
		if rule.Action == "Deny" {
			if len(required) != 0 {
				t.Fatalf("missing control exceptions before deny: %v", required)
			}
			return
		}
		if !required[rule.Name] {
			continue
		}
		if rule.Action != "Pass" || len(rule.Ports) != 1 || rule.Ports[0].PortNumber.Protocol != "TCP" ||
			rule.Ports[0].PortNumber.Port <= 0 || len(rule.To) != 1 ||
			len(rule.To[0].Pods.NamespaceSelector.MatchLabels) == 0 || len(rule.To[0].Pods.PodSelector.MatchLabels) == 0 {
			t.Fatalf("invalid control exception %s", rule.Name)
		}
		delete(required, rule.Name)
	}
	t.Fatal("missing backstop deny")
}
