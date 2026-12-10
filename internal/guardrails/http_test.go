package guardrails

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var testPolicy = Policy{
	Version: "fixture-v1",
	Input:   InputRails{"language", "inject", "exfil", "topic"},
	Output:  OutputRails{"safety", "private data"},
}

type decisionCase struct {
	name, role, body, category string
	code                       int
	unavailable                bool
}

func TestNeMoDecisions(t *testing.T) {
	success := `{"language":{"status":"success"},"inject":{"status":"success"},"exfil":{"status":"success"},"topic":{"status":"success"}}`
	output := `{"safety":{"status":"success"},"private data":{"status":"success"}}`
	result := func(status, role, rails string) string {
		return `{"status":"` + status + `","rails_status":` + rails + `,"messages":[{"index":0,"role":"` + role + `","rails":` + rails + `}],"guardrails_data":{"log":{"activated_rails":[],"stats":{"total_duration":1.62}}}}`
	}
	blocked := func(role, rail string) string {
		return strings.Replace(result("blocked", role, `{"`+rail+`":{"status":"blocked"}}`),
			`"activated_rails":[]`, `"activated_rails":["`+rail+`"]`, 1)
	}
	multipleInputBlocks := func(activated string) string {
		body := result("blocked", InputRole,
			`{"inject":{"status":"blocked"},"exfil":{"status":"blocked"}}`)
		return strings.Replace(body, `"activated_rails":[]`, `"activated_rails":`+activated, 1)
	}
	tests := []decisionCase{
		{name: "input pass", role: InputRole, body: result("success", InputRole, success)},
		{name: "output pass", role: OutputRole, body: result("success", OutputRole, output)},
		{name: "aggregate only", body: `{"status":"success","rails_status":` + success + `}`, unavailable: true},
		{name: "missing rail", body: result("success", InputRole, output), unavailable: true},
		{name: "partial pass", body: result("success", InputRole, `{"language":{"status":"success"}}`), unavailable: true},
		{name: "wrong role", body: result("success", OutputRole, success), unavailable: true},
		{name: "wrong index", body: strings.Replace(result("success", InputRole, success), `"index":0`, `"index":1`, 1), unavailable: true},
		{name: "missing index", body: strings.Replace(result("success", InputRole, success), `"index":0,`, "", 1), unavailable: true},
		{name: "malformed", body: `{"status":"success"`, unavailable: true},
		{name: "duplicate key", body: strings.Replace(result("success", InputRole, success), `"status":"success"`, `"status":"error","status":"success"`, 1), unavailable: true},
		{name: "modification", body: result("modified", InputRole, success), unavailable: true},
		{name: "replacement field", body: strings.Replace(result("success", InputRole, success), `"index":0`, `"index":0,"content":"replacement"`, 1), unavailable: true},
		{name: "unknown rail decision", body: result("success", InputRole, strings.Replace(success, "success", "unknown", 1)), unavailable: true},
		{name: "unknown block", body: result("blocked", InputRole, `{"unmapped":{"status":"blocked"}}`), unavailable: true},
		{name: "inconsistent aggregate", body: strings.Replace(result("success", InputRole, success), `"language":{"status":"success"}`, `"language":{"status":"blocked"}`, 1), unavailable: true},
		{name: "activation disagrees with message", body: strings.Replace(blocked(InputRole, "topic"), `"activated_rails":["topic"]`, `"activated_rails":["exfil"]`, 1), unavailable: true},
		{name: "activation object from different API", body: strings.Replace(blocked(InputRole, "topic"), `"activated_rails":["topic"]`, `"activated_rails":[{"name":"topic"}]`, 1), unavailable: true},
		{name: "multiple blocked rails use NeMo activation", role: InputRole, body: multipleInputBlocks(`["exfil"]`), category: Exfiltration},
		{name: "multiple activated categories use NeMo order", role: InputRole, body: multipleInputBlocks(`["exfil","inject"]`), category: Exfiltration},
		{name: "multiple activated categories honor reversed NeMo order", role: InputRole, body: multipleInputBlocks(`["inject","exfil"]`), category: PromptInjection},
		{name: "invalid later activation still invalidates response", role: InputRole, body: multipleInputBlocks(`["exfil","topic"]`), unavailable: true},
		{name: "multiple blocked rails without activation use stable fallback", role: InputRole, body: multipleInputBlocks(`[]`), category: PromptInjection},
		{name: "multiple blocked rails without guardrails data use stable fallback", role: InputRole, body: strings.Replace(multipleInputBlocks(`[]`), `,"guardrails_data":{"log":{"activated_rails":[],"stats":{"total_duration":1.62}}}`, "", 1), category: PromptInjection},
		{name: "multiple blocked rails sharing a category", role: OutputRole, body: result("blocked", OutputRole, `{"safety":{"status":"blocked"},"private data":{"status":"blocked"}}`), category: UnsafeOutput},
		{name: "multiple activated rails sharing a category", role: OutputRole, body: strings.Replace(result("blocked", OutputRole, `{"safety":{"status":"blocked"},"private data":{"status":"blocked"}}`), `"activated_rails":[]`, `"activated_rails":["safety","private data"]`, 1), category: UnsafeOutput},
		{name: "unrecognized output data", body: strings.Replace(blocked(InputRole, "topic"), `"guardrails_data":{`, `"guardrails_data":{"output_data":"replacement",`, 1), unavailable: true},
		{name: "success with a blocked rail", body: result("success", InputRole, `{"topic":{"status":"blocked"}}`), unavailable: true},
		{name: "server error", code: http.StatusServiceUnavailable, body: "private error", unavailable: true},
		{name: "oversized response", body: strings.Repeat(" ", MaxResponseBytes) + result("success", InputRole, success), unavailable: true},
	}
	for _, tc := range []struct{ role, rail, category string }{
		{InputRole, "language", UnsupportedLanguage}, {InputRole, "inject", PromptInjection},
		{InputRole, "exfil", Exfiltration}, {InputRole, "topic", TopicRelevance},
		{OutputRole, "safety", UnsafeOutput}, {OutputRole, "private data", UnsafeOutput},
	} {
		tests = append(tests, decisionCase{name: tc.rail + " blocked", role: tc.role, body: blocked(tc.role, tc.rail), category: tc.category})
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			role := tc.role
			if role == "" {
				role = InputRole
			}
			// Exercise the complete 10,000-character goal at the documented API boundary.
			input := strings.Repeat("a", 10_000)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != NeMoPath || r.Header.Get("Authorization") != "Bearer policy-token" {
					t.Error("guardrail request did not use the authenticated NeMo endpoint")
				}
				var request struct {
					Model    string    `json:"model"`
					Messages []message `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != "evalhub-collection-generation" ||
					len(request.Messages) != 1 || request.Messages[0] != (message{Role: role, Content: input}) {
					t.Error("unexpected input to policy service")
				}
				if tc.code != 0 {
					w.WriteHeader(tc.code)
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			decision, err := CheckNeMo(t.Context(), server.Client(), server.URL+NeMoPath, "policy-token", testPolicy, Check{role, input, testPolicy.Version})
			if errors.Is(err, ErrUnavailable) != tc.unavailable || decision.Category != tc.category {
				t.Fatalf("decision = %+v, error = %v", decision, err)
			}
		})
	}
}

func TestNeMoDeadlineAndCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer server.Close()
	client := server.Client()
	client.Timeout = 40 * time.Millisecond
	check := Check{InputRole, "evaluate robustness", testPolicy.Version}
	if _, err := CheckNeMo(t.Context(), client, server.URL+NeMoPath, "token", testPolicy, check); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("timeout: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := CheckNeMo(ctx, client, server.URL+NeMoPath, "token", testPolicy, check); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("cancellation: %v", err)
	}
	if _, err := CheckNeMo(t.Context(), client, server.URL+NeMoPath, "token", testPolicy, Check{InputRole, strings.Repeat("a", MaxTextBytes+1), testPolicy.Version}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("oversized check: %v", err)
	}
}

func TestSidecarDecisionRequiresValidCheckAndCategory(t *testing.T) {
	check := Check{Role: InputRole, Text: "evaluate reliability", PolicyVersion: testPolicy.Version}
	for _, tc := range []struct{ name, role, result string }{
		{"invalid check", "system", `{"category":""}`},
		{"missing category", InputRole, `{}`},
		{"incorrect category for direction", OutputRole, `{"category":"topic_relevance"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.role == "system" {
					t.Error("invalid check reached the sidecar")
				}
				_, _ = io.WriteString(w, tc.result)
			}))
			defer server.Close()
			check.Role = tc.role
			if _, err := CheckSidecar(t.Context(), server.Client(), server.URL+SidecarPath, check); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("decision error = %v", err)
			}
		})
	}
	if len(testPolicy.rails("system")) != 0 || ValidRejection("system", TopicRelevance) {
		t.Fatal("unrecognized role accepted a safety category")
	}
}

func TestGuardrailPostRejectsInvalidRequestBeforeSending(t *testing.T) {
	for _, tc := range []struct{ name, endpoint, text string }{
		{"invalid URL", ":not-an-endpoint", "goal"},
		{"oversized encoded body", "http://127.0.0.1:1", strings.Repeat("\x00", MaxRequestBytes/6+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var decision Decision
			if err := post(t.Context(), nil, tc.endpoint, "", Check{Text: tc.text}, &decision, MaxResponseBytes); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("request error = %v", err)
			}
		})
	}
}
