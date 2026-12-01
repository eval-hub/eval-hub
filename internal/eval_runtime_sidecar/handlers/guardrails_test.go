package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/guardrails"
	"github.com/eval-hub/eval-hub/internal/testhelpers/guardrailstest"
)

func TestGuardrailSidecarRouteAndCredentialIsolation(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		if r.URL.RequestURI() != guardrails.NeMoPath || r.Method != http.MethodPost ||
			r.Header.Get("Authorization") != "Bearer projected-guardrail-token" || r.Header.Get("X-Tenant") != "" {
			t.Error("guardrail sidecar forwarded an incorrect request or credential")
		}
		_, _ = io.WriteString(w, `{"status":"blocked","rails_status":{"topic":{"status":"blocked"}},"messages":[{"index":0,"role":"user","rails":{"topic":{"status":"blocked"}}}]}`)
	}))
	defer upstream.Close()
	policy := guardrailstest.Settings().Policy
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("projected-guardrail-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	guard := &guardrailsHandler{
		config: &config.SidecarGuardrailsConfig{Endpoint: upstream.URL, Policy: policy, TokenPath: token},
		client: upstream.Client(),
	}
	var modelCalls int
	h := Handlers{guardrails: guard, modelProxy: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelCalls++
		if r.Header.Get("Authorization") != "Bearer caller-model-key" {
			t.Error("model received an unexpected credential")
		}
		w.WriteHeader(http.StatusOK)
	})}
	body, err := json.Marshal(guardrails.Check{Role: guardrails.InputRole, Text: "fixture goal", PolicyVersion: policy.Version})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, method, path, remote string
		body                       []byte
		want                       int
	}{
		{"non-loopback", "POST", guardrails.SidecarPath, "192.0.2.100:8080", body, 404},
		{"query", "POST", guardrails.SidecarPath + "?config=alternate", "127.0.0.1:8080", body, 404},
		{"unsupported method", "GET", guardrails.SidecarPath, "127.0.0.1:8080", body, 405},
		{"different policy", "POST", guardrails.SidecarPath, "127.0.0.1:8080", bytes.ReplaceAll(body, []byte(policy.Version), []byte("other-policy")), 400},
		{"policy override", "POST", guardrails.SidecarPath, "127.0.0.1:8080", append([]byte(`{"endpoint":"https://elsewhere.invalid",`), body[1:]...), 400},
		{"model route", "POST", "/v1/chat/completions", "127.0.0.1:8080", nil, 200},
		{"guardrail route", "POST", guardrails.SidecarPath, "[::1]:8080", body, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, bytes.NewReader(tc.body))
			r.RemoteAddr = tc.remote
			r.Header.Set("Authorization", "Bearer caller-model-key")
			r.Header.Set("X-Tenant", "forged")
			w := httptest.NewRecorder()
			h.HandleProxyCall(w, r)
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d", w.Code, tc.want)
			}
			if tc.name == "guardrail route" && strings.TrimSpace(w.Body.String()) != `{"category":"topic_relevance"}` {
				t.Fatal("sidecar did not return the narrow decision envelope")
			}
		})
	}
	if modelCalls != 1 || upstreamCalls.Load() != 1 {
		t.Fatalf("model calls = %d, guardrail calls = %d", modelCalls, upstreamCalls.Load())
	}
	if err := os.Remove(token); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, guardrails.SidecarPath, bytes.NewReader(body))
	r.RemoteAddr = "127.0.0.1:8080"
	w := httptest.NewRecorder()
	h.HandleProxyCall(w, r)
	if w.Code != 503 || upstreamCalls.Load() != 1 {
		t.Fatal("missing projection did not fail closed before upstream request")
	}
	h.guardrails = nil
	w = httptest.NewRecorder()
	h.HandleProxyCall(w, r)
	if w.Code != 404 || modelCalls != 1 {
		t.Fatal("unconfigured sidecar forwarded a guardrail request")
	}
}
