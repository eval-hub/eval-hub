package main

import (
	"os"
	"strings"
	"testing"
)

func TestParseFlagsValidation(t *testing.T) {
	clearConnectionEnv(t)
	tokenFile := writeTempFile(t, "token", []byte("ok"))
	caCert := writeTempFile(t, "ca", []byte("ca"))
	policyFile := writeTempFile(t, "policy.json", []byte(`{"version":1}`))
	evidence := t.TempDir() + "/evidence.json"

	base := []string{
		"--endpoint", "gw.example.test:443", "--workspace", "ws",
		"--ca-cert", caCert, "--token-file", tokenFile,
		"--image", pinnedImage, "--model-url", "https://model.example.test/v1",
		"--policy-file", policyFile,
		"--evidence", evidence,
	}

	for name, tc := range map[string]struct {
		args    []string
		wantErr string
	}{
		"missing benchmark":           {base, "--benchmark"},
		"unknown benchmark":           {append(base, "--benchmark", "agent-typo"), "--benchmark"},
		"unpinned image":              {append([]string{}, replaceArgs(base, "--image", "registry.example.test/evalhub:latest")...), "digest-pinned"},
		"local with lookup":           {append(base, "--benchmark", benchmarkLocal, "--lookup-url", "https://lookup.example.test"), "must be empty for agent-local-lookup"},
		"remote without lookup":       {append(base, "--benchmark", benchmarkRemote), "--lookup-url"},
		"remote with loopback lookup": {append(base, "--benchmark", benchmarkRemote, "--lookup-url", "http://127.0.0.1:8080"), ""},
		"plain http model":            {append(append([]string{}, replaceArgs(base, "--model-url", "http://model.example.test/v1")...), "--benchmark", benchmarkLocal), "HTTPS"},
		"model URL with credentials":  {append(append([]string{}, replaceArgs(base, "--model-url", "https://user:password@model.example.test/v1")...), "--benchmark", benchmarkLocal), "HTTPS"},
		"happy remote":                {append(base, "--benchmark", benchmarkRemote, "--lookup-url", "https://lookup.example.test"), ""},
		"happy local":                 {append(base, "--benchmark", benchmarkLocal), ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseFlags(tc.args)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func replaceArgs(args []string, flag, value string) []string {
	out := append([]string{}, args...)
	for i := 0; i+1 < len(out); i++ {
		if out[i] == flag {
			out[i+1] = value
			return out
		}
	}
	return append(out, flag, value)
}

func writeTempFile(t *testing.T, name string, contents []byte) string {
	t.Helper()
	path := t.TempDir() + "/" + name
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
