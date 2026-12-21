package openshellpolicy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

const validPolicyJSON = `{
  "version": 1,
  "filesystem_policy": {"include_workdir": true, "read_only": ["/usr", "/lib"], "read_write": ["/tmp"]},
  "landlock": {"compatibility": "hard_requirement"},
  "process": {"run_as_user": "1001", "run_as_group": "1001"},
  "network_policies": {
    "example_api": {
      "endpoints": [
        {"host": "api.example.com", "port": 443, "protocol": "rest",
         "enforcement": "enforce", "access": "read-only", "tls": "skip",
         "allowed_ips": ["192.0.2.10"], "rules": [{"allow": {"method": "GET", "path": "/v1/**"}}]}
      ],
      "binaries": [{"path": "/usr/bin/curl"}]
    }
  },
  "network_middlewares": {
    "audit": {"middleware": "openshell/regex", "order": 10, "on_error": "fail_closed",
              "endpoints": {"include": ["*.example.com"]}, "config": {"mode": "redact"}}
  }
}`

func writePolicyFile(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadPolicyFileMapsNativeSchema(t *testing.T) {
	path := writePolicyFile(t, validPolicyJSON)
	policy, _, _, err := LoadPolicyFile(path)
	if err != nil {
		t.Fatalf("LoadPolicyFile: %v", err)
	}
	if policy.Version != 1 {
		t.Fatalf("version = %d, want 1", policy.Version)
	}
	if policy.Filesystem == nil || !policy.Filesystem.IncludeWorkdir {
		t.Fatalf("filesystem policy not mapped: %+v", policy.Filesystem)
	}
	if len(policy.Filesystem.ReadOnly) != 2 || policy.Filesystem.ReadOnly[0] != "/usr" {
		t.Fatalf("read_only not mapped: %+v", policy.Filesystem.ReadOnly)
	}
	if len(policy.Filesystem.ReadWrite) != 1 || policy.Filesystem.ReadWrite[0] != "/tmp" {
		t.Fatalf("read_write not mapped: %+v", policy.Filesystem.ReadWrite)
	}
	if policy.Landlock == nil || policy.Landlock.Compatibility != "hard_requirement" {
		t.Fatalf("landlock not mapped: %+v", policy.Landlock)
	}
	if policy.Process == nil || policy.Process.RunAsUser != "1001" || policy.Process.RunAsGroup != "1001" {
		t.Fatalf("process policy not mapped: %+v", policy.Process)
	}
	rule, ok := policy.NetworkPolicies["example_api"]
	if !ok {
		t.Fatalf("network rule missing: %+v", policy.NetworkPolicies)
	}
	if len(rule.Endpoints) != 1 {
		t.Fatalf("endpoint missing: %+v", rule.Endpoints)
	}
	ep := rule.Endpoints[0]
	if ep.Host != "api.example.com" || ep.Port != 443 || ep.Protocol != "rest" {
		t.Fatalf("endpoint not mapped: %+v", ep)
	}
	if ep.Enforcement != types.NetworkEnforcementModeEnforce {
		t.Fatalf("enforcement = %v, want enforce", ep.Enforcement)
	}
	if ep.Access != types.NetworkAccessPresetReadOnly {
		t.Fatalf("access = %v, want read-only", ep.Access)
	}
	if ep.TLS != types.NetworkTLSModeSkip {
		t.Fatalf("tls = %v, want skip", ep.TLS)
	}
	if len(ep.AllowedIPs) != 1 || ep.AllowedIPs[0] != "192.0.2.10" {
		t.Fatalf("allowed_ips not mapped: %+v", ep.AllowedIPs)
	}
	if len(ep.Rules) != 1 || ep.Rules[0].Allow == nil || ep.Rules[0].Allow.Method != "GET" {
		t.Fatalf("rules not mapped: %+v", ep.Rules)
	}
	if len(rule.Binaries) != 1 || rule.Binaries[0].Path != "/usr/bin/curl" {
		t.Fatalf("binaries not mapped: %+v", rule.Binaries)
	}
	mw, ok := policy.NetworkMiddlewares["audit"]
	if !ok {
		t.Fatalf("middleware missing: %+v", policy.NetworkMiddlewares)
	}
	if mw.Middleware != "openshell/regex" || mw.Order != 10 || mw.OnError != "fail_closed" {
		t.Fatalf("middleware not mapped: %+v", mw)
	}
	if mw.Endpoints == nil || len(mw.Endpoints.Include) != 1 {
		t.Fatalf("middleware endpoints not mapped: %+v", mw.Endpoints)
	}
	if mw.Config["mode"] != "redact" {
		t.Fatalf("middleware config not mapped: %+v", mw.Config)
	}
}

func TestLoadPolicyFileYAMLMapsNativeSchema(t *testing.T) {
	yamlPolicy := "version: 1\nprocess:\n  run_as_user: \"1001\"\n  run_as_group: \"1001\"\nfilesystem_policy:\n  read_only: [/usr]\nnetwork_policies:\n  api:\n    endpoints:\n      - host: api.example.com\n        port: 443\n"
	path := writePolicyFile(t, yamlPolicy)
	policy, _, _, err := LoadPolicyFile(path)
	if err != nil {
		t.Fatalf("LoadPolicyFile(yaml): %v", err)
	}
	if policy.Process == nil || policy.Process.RunAsUser != "1001" {
		t.Fatalf("process policy not mapped from YAML: %+v", policy.Process)
	}
	if policy.Filesystem == nil || len(policy.Filesystem.ReadOnly) != 1 {
		t.Fatalf("filesystem policy not mapped from YAML: %+v", policy.Filesystem)
	}
	if _, ok := policy.NetworkPolicies["api"]; !ok {
		t.Fatalf("network policy not mapped from YAML: %+v", policy.NetworkPolicies)
	}
}

func TestLoadPolicyFileRejectsTrailingDocuments(t *testing.T) {
	for name, contents := range map[string]string{
		"yaml":      "version: 1\n---\nversion: 1\n",
		"json":      validPolicyJSON + "\n---\nversion: 1\n",
		"empty":     "version: 1\n---\n",
		"malformed": "version: 1\n---\n[",
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, _, err := LoadPolicyFile(writePolicyFile(t, contents)); err == nil {
				t.Fatal("expected trailing document to be rejected")
			}
		})
	}
}

func TestLoadPolicyFileRejectsUnknownFields(t *testing.T) {
	path := writePolicyFile(t, `{"version": 1, "filesystem_policy": {"read_onlye": ["/etc"]}}`)
	_, _, _, err := LoadPolicyFile(path)
	if err == nil {
		t.Fatal("unknown field must be rejected")
	}
	if !strings.Contains(err.Error(), "read_onlye") {
		t.Fatalf("error should identify the field: %v", err)
	}
}

func TestLoadPolicyFileRejectsBadTypesWithoutValues(t *testing.T) {
	path := writePolicyFile(t, `{"version": 1, "filesystem_policy": {"read_only": ["SUPERSECRETVALUE", 42]}}`)
	_, _, _, err := LoadPolicyFile(path)
	if err == nil {
		t.Fatal("wrong element type must be rejected")
	}
	if strings.Contains(err.Error(), "SUPERSECRETVALUE") {
		t.Fatalf("error must not echo policy values: %v", err)
	}
}

func TestLoadPolicyFileRejectsWrongVersion(t *testing.T) {
	path := writePolicyFile(t, `{"version": 7}`)
	_, _, _, err := LoadPolicyFile(path)
	if err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("version must be rejected, got %v", err)
	}
}

func TestLoadPolicyFileRejectsOversizedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.json")
	big := `{"version": 1, "pad": "` + strings.Repeat("x", maxPolicyFileBytes) + `"}`
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := LoadPolicyFile(path)
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversize file must be rejected, got %v", err)
	}
}

func TestPolicyFileDigestIsStable(t *testing.T) {
	path := writePolicyFile(t, validPolicyJSON)
	_, _, digest1, err := LoadPolicyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, _, digest2, err := LoadPolicyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if digest1 == "" || digest1 != digest2 {
		t.Fatalf("digest unstable: %q != %q", digest1, digest2)
	}
}

func TestRejectDuplicatePolicyKeys(t *testing.T) {
	for name, raw := range map[string]string{
		"root":     `{"version":2,"version":1}`,
		"escaped":  `{"version":1,"process":{"run_as_user":"a","run_as_\u0075ser":"b"}}`,
		"rule":     `{"version":1,"network_policies":{"r":{},"r":{}}}`,
		"endpoint": `{"version":1,"network_policies":{"r":{"endpoints":[{"port":80,"port":443}]}}}`,
		"config":   `{"version":1,"network_middlewares":{"m":{"config":{"key":1,"key":2}}}}`,
		"yaml":     "version: 1\nprocess:\n  run_as_user: a\n  run_as_user: b\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, _, err := LoadPolicyFile(writePolicyFile(t, raw)); err == nil {
				t.Fatal("duplicate key accepted")
			}
		})
	}
}

func TestNativeEndpointPorts(t *testing.T) {
	for _, tc := range []struct {
		input nativeNetworkPolicyEndpoint
		port  uint32
		ports []uint32
	}{
		{nativeNetworkPolicyEndpoint{Port: 443}, 443, []uint32{443}},
		{nativeNetworkPolicyEndpoint{Ports: []uint32{443}}, 443, []uint32{443}},
		{nativeNetworkPolicyEndpoint{Port: 80, Ports: []uint32{443, 8443}}, 443, []uint32{443, 8443}},
		{nativeNetworkPolicyEndpoint{}, 0, nil},
	} {
		got, err := mapEndpoint(tc.input)
		if err != nil || got.Port != tc.port || !slices.Equal(got.Ports, tc.ports) {
			t.Errorf("mapEndpoint(%+v) = %+v, %v", tc.input, got, err)
		}
	}
}

func TestNativeNetworkSchema(t *testing.T) {
	const policy = `
version: 1
network_policies:
  api:
    name: approved-api
    endpoints:
      - host: api.example.test
        port: 443
        protocol: rest
        rules:
          - allow:
              query: {repo: "org/*", branch: {any: [main, stable]}, on: off}
      - host: rpc.example.test
        port: 443
        protocol: json-rpc
        json_rpc: {max_body_bytes: 4096}
      - host: tools.example.test
        port: 443
        protocol: mcp
        mcp: {max_body_bytes: 8192, strict_tool_names: true}
        deny_rules:
          - method: tools/call
            tool: private
            params: {arguments: {scope: "internal*"}}
`
	got, _, _, err := LoadPolicyFile(writePolicyFile(t, policy))
	if err != nil {
		t.Fatal(err)
	}
	r := got.NetworkPolicies["api"]
	if r.Name != "approved-api" || len(r.Endpoints) != 3 {
		t.Fatalf("unexpected rule: %+v", r)
	}
	q := r.Endpoints[0].Rules[0].Allow.Query
	if q["on"].Glob != "off" || q["repo"].Glob != "org/*" || strings.Join(q["branch"].Any, ",") != "main,stable" {
		t.Fatalf("query: %+v", q)
	}
	if r.Endpoints[1].JSONRPCMaxBodyBytes != 4096 || r.Endpoints[2].JSONRPCMaxBodyBytes != 8192 || r.Endpoints[2].Mcp == nil {
		t.Fatal("missing RPC/MCP settings")
	}
	params := r.Endpoints[2].DenyRules[0].Params
	if params["name"].Glob != "private" || params["arguments.scope"].Glob != "internal*" {
		t.Fatalf("params: %+v", params)
	}
}

func TestRejectAmbiguousMatchers(t *testing.T) {
	for _, rule := range []string{
		`{"query":{"repo":{"any":["a"],"unknown":"b"}}}`,
		`{"query":{"repo":{"any":[1]}}}`,
		`{"params":{"a.b":"one","a":{"b":"two"}}}`,
		`{"tool":"one","params":{"name":"two"}}`,
	} {
		raw := `{"version":1,"network_policies":{"r":{"endpoints":[{"deny_rules":[` + rule + `]}]}}}`
		if _, _, _, err := LoadPolicyFile(writePolicyFile(t, raw)); err == nil {
			t.Fatalf("accepted %s", rule)
		}
	}
}

func TestLoadPolicyFileMissingVersion(t *testing.T) {
	_, _, _, err := LoadPolicyFile(writePolicyFile(t, `{"filesystem_policy":{"read_only":["/usr"]}}`))
	if err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("missing version must be rejected, got %v", err)
	}
}

func TestLoadPolicyFilePathIsDirectory(t *testing.T) {
	if _, _, _, err := LoadPolicyFile(t.TempDir()); err == nil {
		t.Fatal("a directory path must not read as a policy")
	}
}

func TestLoadPolicyFileRejectsBadEnums(t *testing.T) {
	for name, fragment := range map[string]string{
		"tls":           `{"version":1,"network_policies":{"r":{"endpoints":[{"host":"h","port":443,"tls":"bogus"}]}}}`,
		"enforcement":   `{"version":1,"network_policies":{"r":{"endpoints":[{"host":"h","port":443,"enforcement":"bogus"}]}}}`,
		"access":        `{"version":1,"network_policies":{"r":{"endpoints":[{"host":"h","port":443,"access":"bogus"}]}}}`,
		"allow missing": `{"version":1,"network_policies":{"r":{"endpoints":[{"host":"h","port":443,"rules":[{}]}]}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, _, err := LoadPolicyFile(writePolicyFile(t, fragment)); err == nil {
				t.Fatal("invalid endpoint must be rejected")
			} else if strings.Contains(err.Error(), "SUPERSECRETVALUE") {
				t.Fatalf("error must not echo policy values: %v", err)
			}
		})
	}
}

func TestLoadPolicyFileRejectsNestedParamMatcher(t *testing.T) {
	doc := `{"version":1,"network_policies":{"r":{"endpoints":[{"host":"h","port":443,"deny_rules":[{"params":{"arguments":{"scope":{"any":"not-an-array"}}}}]}]}}}`
	_, _, _, err := LoadPolicyFile(writePolicyFile(t, doc))
	if err == nil {
		t.Fatal("invalid nested matcher must be rejected")
	}
}

func TestLoadPolicyFileRejectsDeepParameterNesting(t *testing.T) {
	// Build 65 levels of nesting programmatically.
	value := `"leaf":"x"`
	for i := 0; i < 65; i++ {
		value = `"nest":{` + value + `}`
	}
	doc := `{"version":1,"network_policies":{"r":{"endpoints":[{"host":"h","port":443,"deny_rules":[{"params":{` + value + `}}]}]}}}`
	_, _, _, err := LoadPolicyFile(writePolicyFile(t, doc))
	if err == nil || !strings.Contains(err.Error(), "nesting exceeds") {
		t.Fatalf("deep nesting must be rejected, got %v", err)
	}
}

func TestLoadPolicyFileMapsAdvancedEndpointFields(t *testing.T) {
	doc := `{"version":1,"network_policies":{"r":{"endpoints":[{
		"host":"h","port":443,"protocol":"graphql",
		"graphql_max_body_bytes":8192,
		"graphql_persisted_queries":{"q":{"operation_type":"query","operation_name":"GetThing","fields":["id"]}},
		"credential_binding":{"provider":"example-provider"},
		"json_rpc":{"max_body_bytes":4096}
	}]}}}`
	policy, _, _, err := LoadPolicyFile(writePolicyFile(t, doc))
	if err != nil {
		t.Fatal(err)
	}
	ep := policy.NetworkPolicies["r"].Endpoints[0]
	if ep.GraphqlMaxBodyBytes != 8192 || ep.GraphqlPersistedQueries["q"].OperationName != "GetThing" {
		t.Fatalf("graphql fields not mapped: %+v", ep)
	}
	if ep.CredentialBinding == nil || ep.CredentialBinding.Provider != "example-provider" {
		t.Fatalf("credential binding not mapped: %+v", ep.CredentialBinding)
	}
	if ep.JSONRPCMaxBodyBytes != 4096 {
		t.Fatalf("json_rpc body limit not mapped: %+v", ep)
	}
}

func TestLoadPolicyFileRejectsMCPWithJSONRPC(t *testing.T) {
	doc := `{"version":1,"network_policies":{"r":{"endpoints":[{"host":"h","port":443,"protocol":"mcp","mcp":{"max_body_bytes":8192},"json_rpc":{"max_body_bytes":4096}}]}}}`
	_, _, _, err := LoadPolicyFile(writePolicyFile(t, doc))
	if err == nil || !strings.Contains(err.Error(), "mcp and json_rpc") {
		t.Fatalf("mcp with json_rpc must be rejected, got %v", err)
	}
}

func TestLoadPolicyFileRejectsEmptyMCPVersions(t *testing.T) {
	doc := `{"version":1,"network_policies":{"r":{"endpoints":[{"host":"h","port":443,"protocol":"mcp","mcp":{"max_body_bytes":8192,"versions":[]}}]}}}`
	_, _, _, err := LoadPolicyFile(writePolicyFile(t, doc))
	if err == nil || !strings.Contains(err.Error(), "empty MCP version list") {
		t.Fatalf("empty MCP versions must be rejected, got %v", err)
	}
}

func TestLoadPolicyFileRejectsInvalidToolMatcher(t *testing.T) {
	doc := `{"version":1,"network_policies":{"r":{"endpoints":[{"host":"h","port":443,"deny_rules":[{"tool":{"any":[1]}}]}]}}}`
	_, _, _, err := LoadPolicyFile(writePolicyFile(t, doc))
	if err == nil {
		t.Fatal("invalid tool matcher must be rejected")
	}
}

func TestLoadPolicyFileUnreadablePath(t *testing.T) {
	_, _, _, err := LoadPolicyFile(filepath.Join(t.TempDir(), "missing", "nope.json"))
	if err == nil {
		t.Fatal("a missing policy file must be rejected")
	}
}

func TestLoadPolicyFileRejectsInvalidAllowMatcher(t *testing.T) {
	doc := `{"version":1,"network_policies":{"r":{"endpoints":[{"host":"h","port":443,"rules":[{"allow":{"query":{"repo":{"any":[1]}}}}]}]}}}`
	_, _, _, err := LoadPolicyFile(writePolicyFile(t, doc))
	if err == nil {
		t.Fatal("invalid allow matcher must be rejected")
	}
}
