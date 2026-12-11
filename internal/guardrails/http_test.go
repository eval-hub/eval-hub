package guardrails

import (
	"context"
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
