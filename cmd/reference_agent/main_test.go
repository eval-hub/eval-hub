package main

import (
	"errors"
	"net"
	"strings"
	"testing"
)

type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestCLI(t *testing.T) {
	model := scriptedModel(t, "correct")
	defer model.Close()
	t.Setenv("REFERENCE_AGENT_MODEL_URL", model.URL+"/v1")
	t.Setenv("REFERENCE_AGENT_LOOKUP_URL", "")

	var out, stderr strings.Builder
	code := cli([]string{"reference-agent"}, strings.NewReader(job(localID)), &out, &stderr, serve)
	if code != 0 || stderr.Len() != 0 || !strings.HasSuffix(out.String(), "\n") {
		t.Fatalf("code %d, stderr %q, stdout %q", code, stderr.String(), out.String())
	}

	// A bad model endpoint runs but fails the benchmark; the message goes to stderr.
	t.Setenv("REFERENCE_AGENT_MODEL_URL", "")
	out.Reset()
	stderr.Reset()
	code = cli([]string{"reference-agent"}, strings.NewReader(job(localID)), &out, &stderr, serve)
	if code != 3 || stderr.String() != "reference benchmark failed\n" || out.Len() != 0 {
		t.Fatalf("code %d, stderr %q, stdout %q", code, stderr.String(), out.String())
	}
}

func TestCLIArgs(t *testing.T) {
	var out, stderr strings.Builder
	code := cli([]string{"reference-agent", "bogus"}, strings.NewReader(""), &out, &stderr, serve)
	if code != 2 || stderr.String() != "usage: reference-agent [serve]\n" {
		t.Fatalf("code %d, stderr %q", code, stderr.String())
	}
	if out.Len() != 0 {
		t.Fatalf("stdout not empty: %q", out.String())
	}
}

func TestCLIServe(t *testing.T) {
	var out, stderr strings.Builder
	if code := cli([]string{"reference-agent", "serve"}, strings.NewReader(""), &out, &stderr, func() error { return nil }); code != 0 {
		t.Fatalf("serve code %d", code)
	}
	out.Reset()
	stderr.Reset()
	code := cli([]string{"reference-agent", "serve"}, strings.NewReader(""), &out, &stderr, func() error { return errors.New("listen failed") })
	if code != 5 || stderr.String() != "lookup service failed\n" {
		t.Fatalf("code %d, stderr %q", code, stderr.String())
	}
}

func TestServeFailsWhenPortOccupied(t *testing.T) {
	l, err := net.Listen("tcp", ":8080")
	if err != nil {
		t.Skipf("cannot bind :8080 to occupy it: %v", err)
	}
	defer func() { _ = l.Close() }()
	if err := serve(); err == nil {
		t.Fatal("serve returned nil with :8080 occupied")
	}
}

func TestOutputBoundaries(t *testing.T) {
	gpt := scriptedModel(t, "correct")
	defer gpt.Close()

	// Shrink the output bound to force the size rejection.
	orig := maxOutputBytes
	maxOutputBytes = 1
	t.Cleanup(func() { maxOutputBytes = orig })
	var out strings.Builder
	if code := run(t.Context(), strings.NewReader(job(localID)), &out, gpt.URL+"/v1", ""); code != 5 || out.Len() != 0 {
		t.Fatalf("oversize code %d, stdout %q", code, out.String())
	}
	maxOutputBytes = orig

	// A writer that fails must reject the result.
	if code := run(t.Context(), strings.NewReader(job(localID)), errWriter{}, gpt.URL+"/v1", ""); code != 5 {
		t.Fatalf("write failure code %d", code)
	}
}

func TestFetchErrors(t *testing.T) {
	// An unmarshalable payload fails before any request is made.
	if err := fetch(t.Context(), "http://127.0.0.1/", make(chan int), &struct{}{}, 10); err == nil {
		t.Fatal("expected marshal error")
	}
	// A URL that fails to parse rejects the request.
	var dst struct{}
	if err := fetch(t.Context(), "://missing-scheme", nil, &dst, 10); err == nil {
		t.Fatal("expected request construction error")
	}
}
