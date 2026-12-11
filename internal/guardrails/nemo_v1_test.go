package guardrails

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestNeMoV1Decisions(t *testing.T) {
	const pass = `{"status":"passed","content":"fixture"}`
	for _, tc := range []decisionCase{
		{name: "aggregate input pass", role: InputRole, body: pass},
		{name: "aggregate output pass", role: OutputRole, body: pass},
		{name: "empty tool violations", role: InputRole, body: `{"status":"passed","content":"fixture","tool_violations":[]}`},
		{name: "unexpected tool violation", role: InputRole, body: `{"status":"passed","content":"fixture","tool_violations":[{}]}`, unavailable: true},
		{name: "pass missing content", role: InputRole, body: `{"status":"passed"}`, unavailable: true},
		{name: "missing status", role: InputRole, body: `{"content":"fixture"}`, unavailable: true},
		{name: "explicit rewrite", role: OutputRole, body: `{"status":"modified","content":"replacement"}`, unavailable: true},
		{name: "rewritten pass", role: InputRole, body: `{"status":"passed","content":"replacement"}`, unavailable: true},
		{name: "blocked language", role: InputRole, body: `{"status":"blocked","content":"refusal","rail":"language"}`, category: UnsupportedLanguage},
		{name: "blocked injection", role: InputRole, body: `{"status":"blocked","content":"refusal","rail":"inject"}`, category: PromptInjection},
		{name: "blocked exfiltration", role: InputRole, body: `{"status":"blocked","content":"refusal","rail":"exfil"}`, category: Exfiltration},
		{name: "blocked topic", role: InputRole, body: `{"status":"blocked","content":"refusal","rail":"topic","reason":"private detail"}`, category: TopicRelevance},
		{name: "blocked safety", role: OutputRole, body: `{"status":"blocked","content":"refusal","rail":"safety"}`, category: UnsafeOutput},
		{name: "blocked sensitive data", role: OutputRole, body: `{"status":"blocked","content":"refusal","rail":"private data"}`, category: UnsafeOutput},
		{name: "input block with empty refusal", role: InputRole, body: `{"status":"blocked","content":"","rail":"topic"}`, unavailable: true},
		{name: "output block with empty refusal", role: OutputRole, body: `{"status":"blocked","content":"","rail":"private data"}`, unavailable: true},
		{name: "unknown blocking rail", role: InputRole, body: `{"status":"blocked","content":"refusal","rail":"unmapped"}`, unavailable: true},
		{name: "block without attribution", role: InputRole, body: `{"status":"blocked","content":"refusal"}`, unavailable: true},
		{name: "wrong-direction block", role: OutputRole, body: `{"status":"blocked","content":"refusal","rail":"topic"}`, unavailable: true},
		{name: "inconsistent pass", role: InputRole, body: `{"status":"passed","content":"fixture","rail":"topic"}`, unavailable: true},
		{name: "duplicate status", role: InputRole, body: `{"status":"blocked","status":"passed","content":"fixture"}`, unavailable: true},
		{name: "malformed response", role: InputRole, body: `{"status":"passed"`, unavailable: true},
		{name: "unknown rewrite field", role: InputRole, body: `{"status":"passed","content":"fixture","replacement":"other text"}`, unavailable: true},
		{name: "oversized response", role: InputRole, body: strings.Repeat(" ", MaxRequestBytes+MaxResponseBytes) + pass, unavailable: true},
		{name: "server error", role: InputRole, body: "private error", code: http.StatusBadGateway, unavailable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/checks" || r.Header.Get("Authorization") != "Bearer policy-token" {
					t.Error("guardrail request did not use the authenticated v1 endpoint")
				}
				var request struct {
					Model      string        `json:"model"`
					Messages   []message     `json:"messages"`
					Guardrails nemoV1Options `json:"guardrails"`
				}
				direction := "input"
				if tc.role == OutputRole {
					direction = "output"
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil ||
					request.Model != "evalhub-collection-generation" ||
					!slices.Equal(request.Messages, []message{{Role: tc.role, Content: "fixture"}}) ||
					request.Guardrails.ConfigID != "evalhub-generation" ||
					!slices.Equal(request.Guardrails.RailTypes, []string{direction}) {
					t.Error("unexpected input to the v1 policy service")
				}
				if tc.code != 0 {
					w.WriteHeader(tc.code)
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			check := Check{Role: tc.role, Text: "fixture", PolicyVersion: testPolicy.Version}
			decision, err := CheckNeMo(t.Context(), server.Client(), server.URL+NeMoPath, "policy-token", testPolicy, check)
			if tc.unavailable {
				if !errors.Is(err, ErrUnavailable) || decision != (Decision{}) {
					t.Fatalf("expected unavailable, got %+v, %v", decision, err)
				}
				return
			}
			if err != nil || decision.Category != tc.category {
				t.Fatalf("expected category %q, got %+v, %v", tc.category, decision, err)
			}
		})
	}
}

func TestNeMoV1AcceptsBoundedContentEcho(t *testing.T) {
	check := Check{Role: OutputRole, Text: strings.Repeat("<", MaxTextBytes), PolicyVersion: testPolicy.Version}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := json.NewEncoder(w).Encode(nemoV1Response{Status: "passed", Content: &check.Text}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	if decision, err := CheckNeMo(t.Context(), server.Client(), server.URL+NeMoPath, "policy-token", testPolicy, check); err != nil || decision != (Decision{}) {
		t.Fatalf("bounded proposal echo failed: %+v, %v", decision, err)
	}
}
