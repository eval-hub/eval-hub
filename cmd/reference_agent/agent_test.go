package main

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func job(id string) string { return fmt.Sprintf(`{"benchmark_id":%q}`, id) }

func scriptedModel(t *testing.T, mode string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string     `json:"model"`
			Messages []message  `json:"messages"`
			Tools    []toolCall `json:"tools"`
		}
		if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || json.UnmarshalRead(r.Body, &req) != nil ||
			req.Model != model || len(req.Tools) != 1 || req.Tools[0].Function.Name != "lookup" ||
			(len(req.Messages) != 2 && len(req.Messages) != 4) {
			t.Error("unexpected chat request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		key := strings.TrimPrefix(req.Messages[1].Content, "Inventory key: ")
		var code string
		for _, fixture := range tasks {
			if fixture.key == key {
				code = fixture.code
			}
		}
		if code == "" || strings.Contains(req.Messages[0].Content+req.Messages[1].Content, code) {
			t.Error("invalid task prompt")
		}
		if mode == "late-failure" && key == tasks[2].key {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if mode == "direct" {
			answer(w, code)
			return
		}
		if len(req.Messages) == 2 || mode == "repeat" {
			if mode == "wrong-key" {
				key = "../private"
			}
			args := fmt.Sprintf(`{"key":%q}`, key)
			_, _ = fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,
				"tool_calls":[{"id":"call-1","type":"function","function":{"name":"lookup","arguments":%q}}]}}]}`, args)
			return
		}
		tool := req.Messages[3]
		if len(req.Messages[2].Calls) != 1 || tool.Role != "tool" || tool.CallID != "call-1" || tool.Content != code {
			t.Error("missing or incorrect lookup result")
		}
		if mode == "wrong" || (mode == "partial" && key != tasks[0].key) {
			code = "wrong"
		}
		answer(w, code)
	}))
}

func answer(w http.ResponseWriter, text string) {
	_, _ = fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, text)
}

func TestBenchmarks(t *testing.T) {
	for _, tc := range []struct {
		id, mode        string
		score           float64
		calls, requests int
	}{
		{localID, "correct", 1, 3, 0},
		{remoteID, "correct", 1, 3, 3},
		{localID, "wrong", 0, 3, 0},
		{remoteID, "partial", 1.0 / 3, 3, 3},
		{remoteID, "direct", 0, 0, 0},
		{remoteID, "wrong-key", 0, 3, 0},
	} {
		t.Run(tc.id+"/"+tc.mode, func(t *testing.T) {
			s := scriptedModel(t, tc.mode)
			defer s.Close()
			var requests atomic.Int32
			var lookup string
			if tc.id == remoteID {
				handler := lookupHandler()
				svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					handler.ServeHTTP(w, r)
				}))
				defer svc.Close()
				lookup = svc.URL
			}
			var out strings.Builder
			exit := run(t.Context(), strings.NewReader(job(tc.id)), &out, s.URL+"/v1", lookup)
			var got result
			if exit != 0 || out.Len() > 16*1024 || json.Unmarshal([]byte(out.String()), &got, json.RejectUnknownMembers(true)) != nil {
				t.Fatalf("exit %d, output %q", exit, out.String())
			}
			if got.Schema != "evalhub.reference-agent.result/v1" || got.Model != model || got.Benchmark != tc.id || got.Count != 3 ||
				got.Score != tc.score || len(got.Metrics) != 2 || got.Metrics[0] != (metric{"accuracy", tc.score}) ||
				got.Metrics[1] != (metric{"tool_use_rate", float64(tc.calls) / 3}) ||
				len(got.Calls) != tc.calls || int(requests.Load()) != tc.requests {
				t.Fatalf("unexpected result %+v, remote requests %d", got, requests.Load())
			}
			for i, call := range got.Calls {
				if call != (evidence{i + 1, "lookup", tc.mode != "wrong-key"}) {
					t.Errorf("unexpected evidence %+v", call)
				}
			}
			for _, fixture := range tasks {
				if strings.Contains(out.String(), fixture.key) || strings.Contains(out.String(), fixture.code) {
					t.Fatal("result exposes fixture data")
				}
			}
		})
	}
}

func assertFailure(t *testing.T, ctx context.Context, input, endpoint, lookup string, want int) {
	t.Helper()
	var out strings.Builder
	exit := run(ctx, strings.NewReader(input), &out, endpoint, lookup)
	if exit != want || out.Len() != 0 {
		t.Fatalf("exit %d, want %d with empty stdout, got %q", exit, want, out.String())
	}
}

func TestRejectOverrides(t *testing.T) {
	const endpoint = "https://model.example/v1"
	for _, input := range []string{
		"", "{", job("unknown"), job(localID) + job(remoteID), strings.Repeat(" ", 1024) + job(localID),
		`{"benchmark_id":"agent-local-lookup","benchmark_id":"agent-remote-lookup"}`,
		`{"benchmark_id":"agent-local-lookup","model_url":"https://other.example"}`,
		`{"benchmark_id":"agent-local-lookup","max_steps":9}`,
	} {
		assertFailure(t, t.Context(), input, endpoint, "", 3)
	}
	assertFailure(t, t.Context(), job(remoteID), endpoint, "", 3)
	assertFailure(t, t.Context(), job(localID), endpoint, "https://lookup.example", 3)
	for _, raw := range []string{"", "http://model.example", "https://user:pass@host", "https://host?token=abc", "file:///tmp"} {
		assertFailure(t, t.Context(), job(localID), raw, "", 3)
	}
}

func TestExecutionFailure(t *testing.T) {
	for name, body := range map[string]string{
		"inference":     "",
		"truncated":     `{"choices":[`,
		"oversize":      strings.Repeat(" ", 1<<20) + `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"guess"}}]}`,
		"missing":       `{"choices":[]}`,
		"invalid":       `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":""}}]}`,
		"bad arguments": `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"1","type":"function","function":{"name":"lookup","arguments":"{"}}]}}]}`,
		"wrong role":    `{"choices":[{"finish_reason":"stop","message":{"role":"tool","content":"hello"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if body == "" {
					w.WriteHeader(http.StatusInternalServerError)
				}
				_, _ = w.Write([]byte(body))
			}))
			defer s.Close()
			assertFailure(t, t.Context(), job(localID), s.URL, "", 4)
		})
	}
	for _, mode := range []string{"repeat", "late-failure"} {
		s := scriptedModel(t, mode)
		assertFailure(t, t.Context(), job(localID), s.URL+"/v1", "", 4)
		s.Close()
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s := scriptedModel(t, "correct")
	defer s.Close()
	assertFailure(t, ctx, job(localID), s.URL+"/v1", "", 4)
}

func TestRemoteDoesNotFallBack(t *testing.T) {
	modelServer := scriptedModel(t, "correct")
	defer modelServer.Close()
	target := httptest.NewServer(lookupHandler())
	defer target.Close()
	for _, body := range []string{"redirect", `{"value":"unexpected"}`, strings.Repeat(" ", 1024) + `{"value":"HN-7QU2-1143"}`} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if body == "redirect" {
				http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
				return
			}
			_, _ = w.Write([]byte(body))
		}))
		assertFailure(t, t.Context(), job(remoteID), modelServer.URL+"/v1", s.URL, 4)
		s.Close()
	}
}
