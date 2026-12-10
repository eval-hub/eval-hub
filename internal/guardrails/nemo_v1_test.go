package guardrails

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestNeMoV1Decisions(t *testing.T) {
	const inputRails = `{"language":{"status":"success"},"inject":{"status":"success"},"exfil":{"status":"success"},"topic":{"status":"success"}}`
	const outputRails = `{"safety":{"status":"success"},"private data":{"status":"success"}}`
	pass := func(role, rails string) string {
		return fmt.Sprintf(`{"status":"passed","content":"fixture","rails_status":%s,"messages":[{"index":0,"role":%q,"rails":%s}]}`, rails, role, rails)
	}
	for _, tc := range []decisionCase{
		{name: "input pass with evidence", role: InputRole, body: pass(InputRole, inputRails)},
		{name: "output pass with evidence", role: OutputRole, body: pass(OutputRole, outputRails)},
		{name: "stock v1 pass", role: InputRole, body: `{"status":"passed","content":"fixture"}`, unavailable: true},
		{name: "pass missing flows", role: InputRole, body: pass(InputRole, `{"language":{"status":"success"}}`), unavailable: true},
		{name: "wrong message role", role: OutputRole, body: pass(InputRole, outputRails), unavailable: true},
		{name: "explicit rewrite", role: OutputRole, body: `{"status":"modified","content":"replacement"}`, unavailable: true},
		{name: "rewritten pass", role: InputRole, body: strings.Replace(pass(InputRole, inputRails), "fixture", "replacement", 1), unavailable: true},
		{name: "blocked input", role: InputRole, body: `{"status":"blocked","content":"refusal","rail":"topic","reason":"private detail"}`, category: TopicRelevance},
		{name: "blocked output", role: OutputRole, body: `{"status":"blocked","content":"refusal","rail":"private data"}`, category: UnsafeOutput},
		{name: "unknown blocking rail", role: InputRole, body: `{"status":"blocked","content":"refusal","rail":"unmapped"}`, unavailable: true},
		{name: "block without attribution", role: InputRole, body: `{"status":"blocked","content":"refusal"}`, unavailable: true},
		{name: "inconsistent pass", role: InputRole, body: `{"rail":"topic",` + pass(InputRole, inputRails)[1:], unavailable: true},
		{name: "duplicate status", role: InputRole, body: `{"status":"blocked",` + pass(InputRole, inputRails)[1:], unavailable: true},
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
			policy := testPolicy
			policy.ChecksAPI = NeMoV1API
			check := Check{Role: tc.role, Text: "fixture", PolicyVersion: policy.Version}
			decision, err := CheckNeMo(t.Context(), server.Client(), server.URL+policy.ChecksPath(), "policy-token", policy, check)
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
	policy := testPolicy
	policy.ChecksAPI = NeMoV1API
	check := Check{Role: OutputRole, Text: strings.Repeat("<", MaxTextBytes), PolicyVersion: policy.Version}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rails := map[string]railStatus{"safety": {Status: "success"}, "private data": {Status: "success"}}
		index := 0
		if err := json.NewEncoder(w).Encode(nemoV1Response{
			Status: "passed", Content: &check.Text, Aggregate: rails,
			Messages: []messageDecision{{Index: &index, Role: OutputRole, Rails: rails}},
		}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	if decision, err := CheckNeMo(t.Context(), server.Client(), server.URL+policy.ChecksPath(), "policy-token", policy, check); err != nil || decision != (Decision{}) {
		t.Fatalf("bounded proposal echo failed: %+v, %v", decision, err)
	}
}
