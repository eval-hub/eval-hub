package proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

func startModelTestUpstream(t *testing.T, handler http.HandlerFunc, useTLS bool) (*url.URL, *http.Client) {
	t.Helper()
	if useTLS {
		srv := httptest.NewTLSServer(handler)
		t.Cleanup(srv.Close)
		target, err := url.Parse(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		return target, srv.Client()
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return target, &http.Client{}
}

func TestModelProxyForwardsSATokenOnHTTPUpstream(t *testing.T) {
	var gotAuth string
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	target, client := startModelTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}, false)

	saTokenDir := t.TempDir()
	saTokenPath := filepath.Join(saTokenDir, "token")
	if err := os.WriteFile(saTokenPath, []byte("sa-token-from-sidecar"), 0600); err != nil {
		t.Fatal(err)
	}

	rp := NewModelReverseProxy(target, client, log, t.TempDir(), saTokenPath, 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer local")
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if gotAuth != "Bearer sa-token-from-sidecar" {
		t.Fatalf("expected SA token on HTTP upstream, got %q", gotAuth)
	}
	if !strings.Contains(logBuf.String(), "Injected SA token for model request") {
		t.Fatalf("logs = %q, want SA injection log", logBuf.String())
	}
}

func TestModelProxyForwardsRefCredentialOnHTTPUpstream(t *testing.T) {
	var gotAuth string
	target, client := startModelTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}, false)

	secretDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretDir, "api-key"), []byte("sk-http-model"), 0600); err != nil {
		t.Fatal(err)
	}

	rp := NewModelReverseProxy(target, client, slog.New(slog.NewTextHandler(io.Discard, nil)), secretDir, "", 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer api-key:ref")
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if gotAuth != "Bearer sk-http-model" {
		t.Fatalf("expected resolved api-key on HTTP upstream, got %q", gotAuth)
	}
}

func TestLoadSecretCache_OpenRootFails(t *testing.T) {
	t.Parallel()
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	missing := filepath.Join(t.TempDir(), "no-such-mount")
	cache := loadSecretCache(missing, log)
	if len(cache) != 0 {
		t.Fatalf("cache = %#v, want empty", cache)
	}
	if !strings.Contains(logBuf.String(), "model secret mount unreadable") {
		t.Fatalf("logs = %q, want unreadable mount warning", logBuf.String())
	}
}

func TestGetOrCreateRequestID(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(globalTransactionIDHeader, "incoming-req-id")
	if got := getOrCreateRequestID(req); got != "incoming-req-id" {
		t.Fatalf("expected header value, got %q", got)
	}

	generated := getOrCreateRequestID(httptest.NewRequest(http.MethodGet, "/", nil))
	if generated == "" {
		t.Fatal("expected generated request ID")
	}
}

func TestModelProxyLogsRequestID(t *testing.T) {
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	target, _ := url.Parse(upstream.URL)
	secretDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretDir, "api-key"), []byte("sk-real-key"), 0600); err != nil {
		t.Fatal(err)
	}

	rp := NewModelReverseProxy(target, &http.Client{}, log, secretDir, "", 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set(globalTransactionIDHeader, "model-proxy-req-id")
	req.Header.Set("Authorization", "Bearer api-key:ref")
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if !strings.Contains(logBuf.String(), "request_id=model-proxy-req-id") {
		t.Fatalf("logs = %q, want request_id field", logBuf.String())
	}
}

func TestResolveModelCredentialLogsRequestID(t *testing.T) {
	var logBuf bytes.Buffer
	base := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	// Callers pass a logger pre-enriched with request_id; simulate that here.
	log := base.With("request_id", "resolve-req-id")

	secretDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretDir, "api-key"), []byte("sk-real-key"), 0600); err != nil {
		t.Fatal(err)
	}

	target, _ := url.Parse("https://model.example.com/v1")
	cache := loadSecretCache(secretDir, base)
	_, _, err := resolveModelCredential(log, "Bearer api-key:ref", cache, target, "")
	if err != nil {
		t.Fatalf("resolveModelCredential: %v", err)
	}
	if !strings.Contains(logBuf.String(), "request_id=resolve-req-id") {
		t.Fatalf("logs = %q, want request_id field", logBuf.String())
	}
}

func TestModelProxyReturns400OnMissingRef(t *testing.T) {
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError}))

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	target, _ := url.Parse(upstream.URL)
	secretDir := t.TempDir() // no files — ref key will be missing

	rp := NewModelReverseProxy(target, &http.Client{}, log, secretDir, "", 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set(globalTransactionIDHeader, "cred-fail-req-id")
	req.Header.Set("Authorization", "Bearer api-key:ref")
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rr.Code)
	}
	if got := rr.Header().Get(globalTransactionIDHeader); got != "cred-fail-req-id" {
		t.Fatalf("response %s = %q, want cred-fail-req-id", globalTransactionIDHeader, got)
	}
	if !strings.Contains(logBuf.String(), "request_id=cred-fail-req-id") {
		t.Fatalf("logs = %q, want request_id on credential failure", logBuf.String())
	}
}

func TestModelProxySingleModelResolves(t *testing.T) {
	var gotAuth string
	target, client := startModelTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}, true)
	secretDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretDir, "api-key"), []byte("sk-real-key"), 0600); err != nil {
		t.Fatal(err)
	}

	rp := NewModelReverseProxy(target, client, slog.New(slog.NewTextHandler(io.Discard, nil)), secretDir, "", 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer api-key:ref")
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if gotAuth != "Bearer sk-real-key" {
		t.Fatalf("expected Authorization %q, got %q", "Bearer sk-real-key", gotAuth)
	}
}

func TestModelProxyMultiModelRoutesToCorrectUpstream(t *testing.T) {
	var model1GotAuth, model2GotAuth string

	upstream1 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		model1GotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream1.Close)

	upstream2 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		model2GotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream2.Close)

	// defaultTarget is upstream1 (also what model-1 resolves to via _url file).
	defaultTarget, _ := url.Parse(upstream1.URL)
	client := upstream1.Client()
	secretDir := t.TempDir()

	writeFile := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(secretDir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("model-1_api-key", "sk-model1")
	writeFile("model-1_url", upstream1.URL)
	writeFile("model-2_api-key", "sk-model2")
	writeFile("model-2_url", upstream2.URL)

	rp := NewModelReverseProxy(defaultTarget, client, slog.New(slog.NewTextHandler(io.Discard, nil)), secretDir, "", 0, 0)

	// Request for model-1 should go to upstream1 with model-1's real key.
	req1 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req1.Header.Set("Authorization", "Bearer model-1_api-key:ref")
	rr1 := httptest.NewRecorder()
	rp.ServeHTTP(rr1, req1)
	if rr1.Code != http.StatusOK {
		t.Fatalf("model-1: expected 200, got %d", rr1.Code)
	}
	if model1GotAuth != "Bearer sk-model1" {
		t.Fatalf("model-1: expected auth %q, got %q", "Bearer sk-model1", model1GotAuth)
	}

	// Request for model-2 should go to upstream2 with model-2's real key.
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req2.Header.Set("Authorization", "Bearer model-2_api-key:ref")
	rr2 := httptest.NewRecorder()
	rp.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("model-2: expected 200, got %d", rr2.Code)
	}
	if model2GotAuth != "Bearer sk-model2" {
		t.Fatalf("model-2: expected auth %q, got %q", "Bearer sk-model2", model2GotAuth)
	}
}

func TestModelProxySATokenInjectedWhenPlaceholderToken(t *testing.T) {
	var gotAuth string
	target, client := startModelTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}, true)

	saTokenDir := t.TempDir()
	saTokenPath := filepath.Join(saTokenDir, "token")
	if err := os.WriteFile(saTokenPath, []byte("sa-token-from-sidecar"), 0600); err != nil {
		t.Fatal(err)
	}

	rp := NewModelReverseProxy(target, client, slog.New(slog.NewTextHandler(io.Discard, nil)), t.TempDir(), saTokenPath, 0, 0)

	for _, placeholder := range []string{"Bearer local", "Bearer sk-already-real"} {
		t.Run(placeholder, func(t *testing.T) {
			gotAuth = ""
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			req.Header.Set("Authorization", placeholder)
			rr := httptest.NewRecorder()
			rp.ServeHTTP(rr, req)

			if rr.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d", rr.Code)
			}
			if gotAuth != "Bearer sa-token-from-sidecar" {
				t.Fatalf("expected SA token injected for %q, got %q", placeholder, gotAuth)
			}
		})
	}
}

func TestModelProxyReturns400OnEmptyCredential(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	target, _ := url.Parse(upstream.URL)
	secretDir := t.TempDir()
	// Write empty file — credential is present but empty.
	if err := os.WriteFile(filepath.Join(secretDir, "api-key"), []byte("   "), 0600); err != nil {
		t.Fatal(err)
	}

	rp := NewModelReverseProxy(target, &http.Client{}, slog.New(slog.NewTextHandler(io.Discard, nil)), secretDir, "", 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer api-key:ref")
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty credential, got %d", rr.Code)
	}
}

// TestModelProxySATokenInjectedWhenNoAuth verifies that when the adapter sends no Authorization
// header, the sidecar injects the SA token as a Bearer token before forwarding to the model.
func TestModelProxySATokenInjectedWhenNoAuth(t *testing.T) {
	var gotAuth string
	target, client := startModelTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}, true)

	saTokenDir := t.TempDir()
	saTokenPath := filepath.Join(saTokenDir, "token")
	if err := os.WriteFile(saTokenPath, []byte("sa-token-from-sidecar"), 0600); err != nil {
		t.Fatal(err)
	}

	rp := NewModelReverseProxy(target, client, slog.New(slog.NewTextHandler(io.Discard, nil)), t.TempDir(), saTokenPath, 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	// No Authorization header set — simulates adapter with no SA token access.
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if gotAuth != "Bearer sa-token-from-sidecar" {
		t.Fatalf("expected SA token injected, got %q", gotAuth)
	}
}

// TestModelProxySATokenInjectedWhenBareBearer verifies that "Authorization: Bearer" (no
// trailing space — what Go's HTTP parser stores when Python sends "Bearer ") triggers SA
// token injection. This is the primary on-wire form when OPENAI_API_KEY is unset.
func TestModelProxySATokenInjectedWhenBareBearer(t *testing.T) {
	var gotAuth string
	target, client := startModelTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}, true)

	saTokenDir := t.TempDir()
	saTokenPath := filepath.Join(saTokenDir, "token")
	if err := os.WriteFile(saTokenPath, []byte("sa-token-from-sidecar"), 0600); err != nil {
		t.Fatal(err)
	}

	rp := NewModelReverseProxy(target, client, slog.New(slog.NewTextHandler(io.Discard, nil)), t.TempDir(), saTokenPath, 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/v1/completions", nil)
	// Go HTTP parser strips trailing space: Python's "Bearer " arrives as "Bearer".
	req.Header.Set("Authorization", "Bearer")
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if gotAuth != "Bearer sa-token-from-sidecar" {
		t.Fatalf("expected SA token injected for bare Bearer, got %q", gotAuth)
	}
}

// TestModelProxySATokenInjectedWhenEmptyBearer verifies that "Authorization: Bearer " (empty
// Bearer value, sent by lm-eval when OPENAI_API_KEY is unset) is treated as absent auth and
// the SA token is injected. This is the real SA-token-auth path from the adapter.
func TestModelProxySATokenInjectedWhenEmptyBearer(t *testing.T) {
	var gotAuth string
	target, client := startModelTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}, true)

	saTokenDir := t.TempDir()
	saTokenPath := filepath.Join(saTokenDir, "token")
	if err := os.WriteFile(saTokenPath, []byte("sa-token-from-sidecar"), 0600); err != nil {
		t.Fatal(err)
	}

	rp := NewModelReverseProxy(target, client, slog.New(slog.NewTextHandler(io.Discard, nil)), t.TempDir(), saTokenPath, 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer ") // lm-eval sends this when OPENAI_API_KEY=""
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if gotAuth != "Bearer sa-token-from-sidecar" {
		t.Fatalf("expected SA token injected for empty Bearer, got %q", gotAuth)
	}
}

func TestIsExplicitHardcodedToken(t *testing.T) {
	cases := []struct {
		header string
		want   bool
	}{
		{"Bearer token:my-secret", true},
		{"Bearer token:", true},
		{"Bearer local", false},
		{"Bearer api-key:ref", false},
		{"Bearer sk-real", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isExplicitHardcodedToken(tc.header); got != tc.want {
			t.Errorf("isExplicitHardcodedToken(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}

func TestExtractExplicitHardcodedToken(t *testing.T) {
	cases := []struct {
		header string
		want   string
	}{
		{"Bearer token:my-secret", "my-secret"},
		{"Bearer token:", ""},
		{"Bearer local", ""},
	}
	for _, tc := range cases {
		if got := extractExplicitHardcodedToken(tc.header); got != tc.want {
			t.Errorf("extractExplicitHardcodedToken(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
}

func TestModelProxyExplicitHardcodedToken(t *testing.T) {
	var gotAuth string
	target, client := startModelTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}, true)

	saTokenDir := t.TempDir()
	saTokenPath := filepath.Join(saTokenDir, "token")
	if err := os.WriteFile(saTokenPath, []byte("sa-token-should-not-be-used"), 0600); err != nil {
		t.Fatal(err)
	}

	rp := NewModelReverseProxy(target, client, slog.New(slog.NewTextHandler(io.Discard, nil)), t.TempDir(), saTokenPath, 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer token:adapter-hardcoded-secret")
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if gotAuth != "Bearer adapter-hardcoded-secret" {
		t.Fatalf("expected explicit hardcoded token forwarded, got %q", gotAuth)
	}
}

// TestModelProxySATokenSuffixInjectsSATokenWhenEmpty verifies the KFP path:
// secret has "kfp_sa_token: """ (empty) — sidecar injects the SA token and routes to kfp_url.
func TestModelProxySATokenSuffixInjectsSATokenWhenEmpty(t *testing.T) {
	// Clear the shared SA token cache so we read from the file written by this test.
	UpdateCachedToken(AuthTokenInput{TargetEndpoint: "model-sa"}, "")
	var gotAuth, gotHost string
	kfpUpstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotHost = r.Host
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(kfpUpstream.Close)

	defaultUpstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(defaultUpstream.Close)

	saTokenDir := t.TempDir()
	saTokenPath := filepath.Join(saTokenDir, "token")
	if err := os.WriteFile(saTokenPath, []byte("sa-token-injected"), 0600); err != nil {
		t.Fatal(err)
	}

	secretDir := t.TempDir()
	writeFile := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(secretDir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// kfp_sa_token is intentionally empty — SA token should be injected.
	writeFile("kfp_sa_token", "")
	writeFile("kfp_url", kfpUpstream.URL)

	defaultTarget, _ := url.Parse(defaultUpstream.URL)
	rp := NewModelReverseProxy(defaultTarget, defaultUpstream.Client(), slog.New(slog.NewTextHandler(io.Discard, nil)), secretDir, saTokenPath, 0, 0)

	req := httptest.NewRequest(http.MethodGet, "/apis/v1beta1/runs", nil)
	req.Header.Set("Authorization", "Bearer kfp_sa_token:ref")
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	if gotAuth != "Bearer sa-token-injected" {
		t.Fatalf("expected SA token injected, got %q", gotAuth)
	}
	kfpHost := strings.TrimPrefix(strings.TrimPrefix(kfpUpstream.URL, "https://"), "http://")
	if gotHost != kfpHost {
		t.Fatalf("expected request routed to kfp upstream %q, got host %q", kfpHost, gotHost)
	}
}

// TestModelProxySATokenSuffixUsesExplicitValueWhenNonEmpty verifies that when kfp_sa_token has a
// non-empty value (e.g. a user-provided JWT), it is forwarded as-is without SA injection.
func TestModelProxySATokenSuffixUsesExplicitValueWhenNonEmpty(t *testing.T) {
	var gotAuth string
	target, client := startModelTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}, true)

	secretDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretDir, "kfp_sa_token"), []byte("user-provided-jwt"), 0600); err != nil {
		t.Fatal(err)
	}

	rp := NewModelReverseProxy(target, client, slog.New(slog.NewTextHandler(io.Discard, nil)), secretDir, "", 0, 0)

	req := httptest.NewRequest(http.MethodGet, "/apis/v1beta1/runs", nil)
	req.Header.Set("Authorization", "Bearer kfp_sa_token:ref")
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if gotAuth != "Bearer user-provided-jwt" {
		t.Fatalf("expected explicit token forwarded, got %q", gotAuth)
	}
}

// TestModelProxyReturns400OnURLKeyRef verifies that a *_url:ref Bearer token is rejected
// with 400. URL keys are routing hints — not credentials — and must never be forwarded
// as bearer tokens even if the key exists in the secret cache.
func TestModelProxyReturns400OnURLKeyRef(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	secretDir := t.TempDir()
	// kfp_url is present in cache — proxy must still reject it as a ref token.
	if err := os.WriteFile(filepath.Join(secretDir, "kfp_url"), []byte(upstream.URL), 0600); err != nil {
		t.Fatal(err)
	}

	target, _ := url.Parse(upstream.URL)
	rp := NewModelReverseProxy(target, &http.Client{}, slog.New(slog.NewTextHandler(io.Discard, nil)), secretDir, "", 0, 0)

	req := httptest.NewRequest(http.MethodGet, "/v1/completions", nil)
	req.Header.Set("Authorization", "Bearer kfp_url:ref")
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for _url ref key, got %d body=%s", rr.Code, rr.Body.String())
	}
}

// TestModelProxySATokenSuffixReturns400WhenEmptyAndNoSAToken verifies that when kfp_sa_token is
// empty and no SA token is available, the proxy returns 400 rather than forwarding.
func TestModelProxySATokenSuffixReturns400WhenEmptyAndNoSAToken(t *testing.T) {
	// Clear the shared SA token cache so a stale token from a prior test doesn't mask the error.
	UpdateCachedToken(AuthTokenInput{TargetEndpoint: "model-sa"}, "")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	secretDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretDir, "kfp_sa_token"), []byte(""), 0600); err != nil {
		t.Fatal(err)
	}

	target, _ := url.Parse(upstream.URL)
	// No SA token path — simulates unavailable SA token.
	rp := NewModelReverseProxy(target, &http.Client{}, slog.New(slog.NewTextHandler(io.Discard, nil)), secretDir, "", 0, 0)

	req := httptest.NewRequest(http.MethodGet, "/apis/v1beta1/runs", nil)
	req.Header.Set("Authorization", "Bearer kfp_sa_token:ref")
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when _sa_token empty and no SA token, got %d", rr.Code)
	}
}

func TestLoadSecretCache_EmptyMountPath(t *testing.T) {
	t.Parallel()
	cache := loadSecretCache("", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if len(cache) != 0 {
		t.Fatalf("cache = %#v, want empty", cache)
	}
}

func TestLoadSecretCache_SkipsDirectoriesAndLoadsFiles(t *testing.T) {
	t.Parallel()
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	secretDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(secretDir, "ignored-dir"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secretDir, "api-key"), []byte("sk-test"), 0600); err != nil {
		t.Fatal(err)
	}

	cache := loadSecretCache(secretDir, log)
	if cache["api-key"] != "sk-test" {
		t.Fatalf("cache = %#v, want api-key loaded", cache)
	}
	if _, ok := cache["ignored-dir"]; ok {
		t.Fatal("expected directories to be skipped")
	}
	if !strings.Contains(logBuf.String(), "Loaded model secret cache") {
		t.Fatalf("logs = %q, want cache loaded info", logBuf.String())
	}
}

func TestLoadSecretCache_SkipsUnreadableSecretFile(t *testing.T) {
	t.Parallel()
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	secretDir := t.TempDir()
	if err := os.Symlink(filepath.Join(secretDir, "missing-target"), filepath.Join(secretDir, "broken-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secretDir, "api-key"), []byte("sk-test"), 0600); err != nil {
		t.Fatal(err)
	}

	cache := loadSecretCache(secretDir, log)
	if cache["api-key"] != "sk-test" {
		t.Fatalf("cache = %#v, want readable secret loaded", cache)
	}
	if !strings.Contains(logBuf.String(), "skipping unreadable secret file") {
		t.Fatalf("logs = %q, want unreadable file warning", logBuf.String())
	}
}

func TestResolveModelCredentialRejectsInvalidRefKey(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	target, _ := url.Parse("https://model.example.com/v1")

	for _, authHeader := range []string{"Bearer :ref", `Bearer bad/key:ref`} {
		_, _, err := resolveModelCredential(log, authHeader, map[string]string{}, target, "")
		if err == nil {
			t.Fatalf("resolveModelCredential(%q) = nil, want error", authHeader)
		}
		if !strings.Contains(err.Error(), "invalid key") {
			t.Fatalf("error = %q, want invalid key", err.Error())
		}
	}
}

func TestResolveUpstreamURLInvalidFallsBackToDefault(t *testing.T) {
	t.Parallel()
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	defaultTarget, _ := url.Parse("https://default.example.com/v1")
	cache := map[string]string{
		"model-1_api-key": "sk-test",
		"model-1_url":     "://invalid",
	}

	got := resolveUpstreamURL(log, "model-1_api-key", cache, defaultTarget)
	if got.String() != defaultTarget.String() {
		t.Fatalf("got %q, want default %q", got, defaultTarget)
	}
	if !strings.Contains(logBuf.String(), "Ignoring invalid role endpoint") || !strings.Contains(logBuf.String(), "fallback_to_default=true") {
		t.Fatalf("logs = %q, want invalid URL warning", logBuf.String())
	}
}

func TestModelProxyExplicitEmptyTokenPrefixOnHTTPS(t *testing.T) {
	var gotAuth string
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	target, client := startModelTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}, true)

	rp := NewModelReverseProxy(target, client, log, t.TempDir(), "", 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer token:")
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if gotAuth != "" {
		t.Fatalf("expected adapter Authorization stripped when token empty, got %q", gotAuth)
	}
	if !strings.Contains(logBuf.String(), "Explicit token: prefix with empty value") {
		t.Fatalf("logs = %q, want empty token warning", logBuf.String())
	}
}

func TestModelProxySATokenUnavailableOnHTTPS(t *testing.T) {
	var gotAuth string
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	target, client := startModelTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}, true)

	rp := NewModelReverseProxy(target, client, log, t.TempDir(), "", 0, 0)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	rr := httptest.NewRecorder()
	rp.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if gotAuth != "" {
		t.Fatalf("expected no Authorization when SA token unavailable, got %q", gotAuth)
	}
	if !strings.Contains(logBuf.String(), "SA token injection skipped") {
		t.Fatalf("logs = %q, want SA token unavailable warning", logBuf.String())
	}
}

func TestModelProxyWithoutDefaultRequiresMatchingEndpoint(t *testing.T) {
	requests := make(chan string, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	secretDir := t.TempDir()
	for key, value := range map[string]string{
		"judge_url":      upstream.URL,
		"judge_api-key":  "judge-key",
		"grader_api-key": "grader-key",
		"open_url":       upstream.URL,
		"open_api-key":   "",
		"api-key":        "primary-key",
	} {
		if err := os.WriteFile(filepath.Join(secretDir, key), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}

	rp := NewModelReverseProxy(nil, upstream.Client(), slog.New(slog.NewTextHandler(io.Discard, nil)), secretDir, "", 0, 0)
	for _, auth := range []string{"", "Bearer token:direct", "Bearer api-key:ref", "Bearer grader_api-key:ref"} {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req.Header.Set("Authorization", auth)
		rec := httptest.NewRecorder()
		rp.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("auth %q: expected 400, got %d", auth, rec.Code)
		}
	}
	if len(requests) != 0 {
		t.Fatal("an unmatched request reached the upstream")
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer judge_api-key:ref")
	rec := httptest.NewRecorder()
	rp.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(requests) != 1 {
		t.Fatalf("matching judge request returned %d, upstream calls: %d", rec.Code, len(requests))
	}
	if got := <-requests; got != "Bearer judge-key" {
		t.Error("upstream did not receive the judge credential")
	}
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer open_api-key:ref")
	rec = httptest.NewRecorder()
	rp.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(requests) != 1 {
		t.Fatalf("unauthenticated request returned %d, upstream calls: %d", rec.Code, len(requests))
	}
	if got := <-requests; got != "" {
		t.Fatal("unauthenticated request forwarded an Authorization header")
	}

}

func TestRetryRoundTripperRecoversTransientErrorWithBodyIntact(t *testing.T) {
	var requestCount int32
	var receivedBodies []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&requestCount, 1)
		body, _ := io.ReadAll(r.Body)
		receivedBodies = append(receivedBodies, string(body))
		if n <= 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"result":"ok"}`))
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	target, _ := url.Parse(upstream.URL)
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		logger:      logger,
	}

	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions",
		strings.NewReader(`{"prompt":"hello","max_tokens":10}`))
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true)) // primary route: eligible for retry
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after retries, got %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(&requestCount); got != 3 {
		t.Fatalf("expected 3 attempts (2 transient + 1 success), got %d", got)
	}
	// The request body must be replayed identically on every attempt.
	want := `{"prompt":"hello","max_tokens":10}`
	for i, got := range receivedBodies {
		if got != want {
			t.Fatalf("attempt %d body = %q, want %q", i+1, got, want)
		}
	}
}

func TestRetryRoundTripperExplicitZeroDisablesRetry(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()

	// Construct the proxy through NewModelReverseProxy with an explicit
	// retry count of 0: the test must fail if the constructor substitutes
	// the default retry count for the explicit zero instead of disabling
	// retry.
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	target, _ := url.Parse(upstream.URL)
	proxy := NewModelReverseProxy(target, client, logger, "", "", 0, time.Millisecond)

	// A plain POST with no Authorization resolves to the default target,
	// so the proxy marks it primary-route — eligible for retry if any
	// retry transport were wired in.
	req := httptest.NewRequest(http.MethodPost, "/v1/completions", nil)
	rw := httptest.NewRecorder()
	proxy.ServeHTTP(rw, req)

	if rw.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d: %s", rw.Code, rw.Body.String())
	}
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("expected exactly 1 attempt with retry disabled, got %d", got)
	}
}

func TestRetryRoundTripperSkipsRequestsWithoutPrimaryRouteHeader(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.WriteHeader(http.StatusBadGateway) // transient code that would trigger retry
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)

	// Case 1: no sentinel header — a role-routed request (e.g., via
	// judge_url on a shared gateway) is forwarded without retry.
	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions",
		strings.NewReader(`{"prompt":"hello"}`))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("request without primary-route header must not be retried, got %d attempts", got)
	}

	// Case 2: overlapping paths on the same host — still a role-routed
	// request because the Rewrite function only sets the header for the
	// primary route, and path matching alone cannot tell them apart.
	atomic.StoreInt32(&requestCount, 0)
	req, _ = http.NewRequest(http.MethodPost, target.String()+"/v1/judge/completions",
		strings.NewReader(`{"prompt":"hello"}`))
	resp, err = transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("role-routed request on overlapping path must not be retried, got %d attempts", got)
	}
}

func TestRetryRoundTripperSkipsResponsesCreationOnPrimaryTarget(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.WriteHeader(http.StatusBadGateway) // transient code that would trigger retry
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	target, _ := url.Parse(upstream.URL)
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		logger:      logger,
	}

	// POST /v1/responses on the primary target — the Responses API can
	// create a background response; replaying could create a duplicate.
	// The primary-route key is set so the exclusion comes from
	// isRetryableInferenceRequest, not from the route check.
	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/responses", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("POST /v1/responses must not be retried (background response risk), got %d attempts", got)
	}

	// POST /v1/completions on the same target — safe to retry.
	atomic.StoreInt32(&requestCount, 0)
	upstream2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&requestCount, 1)
		if n <= 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream2.Close()
	client2 := upstream2.Client()
	target2, _ := url.Parse(upstream2.URL)
	transport2 := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client2},
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		logger:      logger,
	}
	req, _ = http.NewRequest(http.MethodPost, target2.String()+"/v1/completions", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true)) // primary route: eligible for retry
	resp, err = transport2.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after retries, got %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(&requestCount); got != 3 {
		t.Fatalf("POST /v1/completions on primary target should be retried, got %d attempts", got)
	}
}

func TestRetryRoundTripperNoRetryWhenDefaultTargetNil(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer upstream.Close()

	// Construct the proxy through NewModelReverseProxy with a nil default
	// target (pre-recorded-data job with no model.url) and retries ENABLED:
	// a valid role reference must resolve to the role endpoint without
	// Rewrite marking it primary-route, so the transient 502 is forwarded
	// once. The test must fail if Rewrite marks every resolved target as
	// primary.
	secretDir := t.TempDir()
	for key, value := range map[string]string{
		"judge_url":     upstream.URL,
		"judge_api-key": "judge-key",
	} {
		if err := os.WriteFile(filepath.Join(secretDir, key), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	proxy := NewModelReverseProxy(nil, client, logger, secretDir, "", 3, time.Millisecond)

	req := httptest.NewRequest(http.MethodPost, "/v1/completions", nil)
	req.Header.Set("Authorization", "Bearer judge_api-key:ref")
	rw := httptest.NewRecorder()
	proxy.ServeHTTP(rw, req)

	if rw.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", rw.Code, rw.Body.String())
	}
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("role route must not be retried, got %d attempts", got)
	}
}

func TestRetryRoundTripperRoleRouteNotPrimaryWithRetryEnabled(t *testing.T) {
	// Both the default target and the judge endpoint live on the same
	// upstream host, with retries enabled: a role-routed request must make
	// exactly one attempt on a transient response (Rewrite must not mark
	// the resolved role target as primary-route), while a primary request
	// to the same host must be retried. This detects incorrect primary
	// marking that the nil-default-target test cannot, because a nil
	// default prevents the constructor from installing the retry transport.
	var judgeCount, primaryCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer judge-key" {
			atomic.AddInt32(&judgeCount, 1)
		} else {
			atomic.AddInt32(&primaryCount, 1)
		}
		w.WriteHeader(http.StatusBadGateway) // transient
	}))
	defer upstream.Close()

	// The judge endpoint shares the default target's host.
	secretDir := t.TempDir()
	for key, value := range map[string]string{
		"judge_url":     upstream.URL,
		"judge_api-key": "judge-key",
	} {
		if err := os.WriteFile(filepath.Join(secretDir, key), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	target, _ := url.Parse(upstream.URL)
	proxy := NewModelReverseProxy(target, client, logger, secretDir, "", 3, time.Millisecond)

	// Role-routed request: exactly one attempt despite retries enabled.
	req := httptest.NewRequest(http.MethodPost, "/v1/completions", nil)
	req.Header.Set("Authorization", "Bearer judge_api-key:ref")
	rw := httptest.NewRecorder()
	proxy.ServeHTTP(rw, req)
	if rw.Code != http.StatusBadGateway {
		t.Fatalf("role request: expected 502, got %d: %s", rw.Code, rw.Body.String())
	}
	if got := atomic.LoadInt32(&judgeCount); got != 1 {
		t.Fatalf("role-routed request must not be retried even with retries enabled, got %d judge attempts", got)
	}

	// Primary request to the same host: retried up to the limit.
	req = httptest.NewRequest(http.MethodPost, "/v1/completions", nil)
	rw = httptest.NewRecorder()
	proxy.ServeHTTP(rw, req)
	if rw.Code != http.StatusBadGateway {
		t.Fatalf("primary request: expected 502, got %d: %s", rw.Code, rw.Body.String())
	}
	if got := atomic.LoadInt32(&primaryCount); got != 4 {
		t.Fatalf("primary request must be retried (1 initial + 3 retries), got %d attempts", got)
	}
}

func TestParseRetryAfter(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  time.Duration
		// approx allows a tolerance for the HTTP-date cases where parsing
		// and time.Until introduce a small delay. Numeric delay-seconds
		// forms are exact: a tolerance there could let an off-by-one
		// around the honor cap (e.g. 60s becoming 61s) pass unnoticed.
		approx bool
	}{
		{name: "empty", value: "", want: 0},
		{name: "seconds", value: "30", want: 30 * time.Second},
		{name: "zero seconds", value: "0", want: 0},
		{name: "negative seconds", value: "-5", want: 0},
		{name: "whitespace seconds", value: "  10  ", want: 10 * time.Second},
		{name: "cap boundary", value: "60", want: 60 * time.Second},
		{name: "just above cap saturates", value: "61", want: maxRetryAfterWait + time.Second},
		{name: "large value saturates", value: "3600", want: maxRetryAfterWait + time.Second},
		{name: "int64 max saturates without overflow", value: "9223372036854775807", want: maxRetryAfterWait + time.Second},
		{name: "int64 max plus one saturates", value: "9223372036854775808", want: maxRetryAfterWait + time.Second},
		{name: "far beyond int64 saturates", value: "99999999999999999999999999999999", want: maxRetryAfterWait + time.Second},
		{name: "http date future", value: time.Now().Add(45 * time.Second).UTC().Format(http.TimeFormat), want: 45 * time.Second, approx: true},
		{name: "http date past", value: time.Now().Add(-10 * time.Second).UTC().Format(http.TimeFormat), want: 0},
		{name: "garbage", value: "not-a-duration", want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseRetryAfter(tc.value)
			if tc.approx {
				// Allow a 2-second tolerance for the HTTP-date cases where
				// parsing and time.Until introduce a small delay.
				tolerance := 2 * time.Second
				diff := got - tc.want
				if diff < 0 {
					diff = -diff
				}
				if diff > tolerance {
					t.Fatalf("parseRetryAfter(%q) = %v, want ~%v (±%v)", tc.value, got, tc.want, tolerance)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("parseRetryAfter(%q) = %v, want exactly %v", tc.value, got, tc.want)
			}
		})
	}
}

func TestRetryRoundTripperReturnsResponseWhenRetryAfterOverflowsInt64(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		// Absurdly large value: time.Duration(seconds) * time.Second would
		// overflow to a negative duration without the pre-multiplication
		// cap comparison, and the proxy would retry after the normal
		// backoff instead of returning the response.
		w.Header().Set("Retry-After", "9223372036854775807")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		totalBudget: 5 * time.Minute, // large budget: only the cap can stop the retry
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)

	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	start := time.Now()
	resp, err := transport.RoundTrip(req)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("RoundTrip must return the upstream 429, got error: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("expected exactly 1 attempt (overflowed Retry-After must exceed the cap), got %d", got)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("response must be returned immediately, took %v", elapsed)
	}
}

func TestBackoffForAttemptSaturates(t *testing.T) {
	cases := []struct {
		name    string
		base    time.Duration
		attempt int
		want    time.Duration
	}{
		{"first attempt returns base", 5 * time.Second, 1, 5 * time.Second},
		{"second attempt doubles", 5 * time.Second, 2, 10 * time.Second},
		{"third attempt quadruples", 5 * time.Second, 3, 20 * time.Second},
		{"zero base stays zero", 0, 5, 0},
		{"huge base saturates on first shift", time.Duration(math.MaxInt64), 2, time.Duration(math.MaxInt64)},
		{"large base saturates before overflow", math.MaxInt64 / 2 * time.Nanosecond, 3, time.Duration(math.MaxInt64)},
		{"huge attempt count saturates", time.Hour, 100, time.Duration(math.MaxInt64)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := backoffForAttempt(tc.base, tc.attempt)
			if got != tc.want {
				t.Fatalf("backoffForAttempt(%v, %d) = %v, want %v", tc.base, tc.attempt, got, tc.want)
			}
			if got < 0 {
				t.Fatalf("backoffForAttempt(%v, %d) overflowed to a negative duration: %v", tc.base, tc.attempt, got)
			}
		})
	}
}

func TestRetryRoundTripperReturnsResponseWhenRetryExceedsDeadline(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: 50 * time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		totalBudget: 200 * time.Millisecond, // budget shorter than Retry-After
		logger:      logger,
	}

	// No context deadline — the totalBudget alone must bound the retry.
	target, _ := url.Parse(upstream.URL)
	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip must return the upstream 429, got error: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 to be returned to the adapter, got %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Retry-After"); got != "30" {
		t.Fatalf("expected Retry-After header to be preserved, got %q", got)
	}
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("expected exactly 1 attempt (retry skipped due to budget), got %d", got)
	}
}

func TestRetryRoundTripperReturnsResponseWhenContextDeadlineExceeded(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: 50 * time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		// No totalBudget — the request context deadline alone must bound
		// the retry (this exercises the fallback path).
		logger: logger,
	}

	// Set a context deadline that leaves less time than Retry-After.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	target, _ := url.Parse(upstream.URL)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, target.String()+"/v1/completions", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip must return the upstream 429, got error: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 to be returned to the adapter, got %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("expected exactly 1 attempt (retry skipped due to context deadline), got %d", got)
	}
}

func TestRetryRoundTripperUsesEarlierDeadlineWhenBothSet(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.Header().Set("Retry-After", "20")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: 50 * time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		// totalBudget (30s) is longer than the context deadline (200ms).
		// The earlier limit (context deadline) must win.
		totalBudget: 30 * time.Second,
		logger:      logger,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	target, _ := url.Parse(upstream.URL)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, target.String()+"/v1/completions", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip must return the upstream 429, got error: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("earlier deadline (context) must bound the retry, got %d attempts", got)
	}
}

func TestRetryRoundTripperWaitExceedsDeadlineReturnsResponse(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: 30 * time.Second, // wait longer than the budget
		totalBudget: 100 * time.Millisecond,
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)

	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	start := time.Now()
	resp, err := transport.RoundTrip(req)
	elapsed := time.Since(start)

	// When the next retry wait (30s) exceeds the totalBudget (100ms), the
	// upstream response is returned immediately — the adapter sees the 502
	// rather than waiting for a retry that can never be sent.
	if err != nil {
		t.Fatalf("expected the upstream response, got error: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d", resp.StatusCode)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("should return quickly when wait exceeds deadline, took %v", elapsed)
	}
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("only 1 attempt should be made, got %d", got)
	}
}

func TestRetryRoundTripperContextCancellationDuringWait(t *testing.T) {
	var requestCount int32
	attempted := make(chan struct{}, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		// Signal that the first upstream attempt completed: the retry
		// loop is about to enter its 10s backoff wait, so cancelling now
		// deterministically exercises the wait path instead of racing a
		// fixed sleep against the first request.
		select {
		case attempted <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: 10 * time.Second, // long wait — cancelled once inside it
		totalBudget: 0,                // no proxy budget
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String()+"/v1/completions", nil)
	if err != nil {
		t.Fatal(err)
	}
	req = req.WithContext(context.WithValue(ctx, primaryRouteCtxKey{}, true))

	// Cancel as soon as the first upstream attempt completes: the retry
	// loop is then entering its 10s backoff wait, so the cancellation
	// deterministically lands inside the wait instead of racing a fixed
	// sleep against the first request.
	go func() {
		<-attempted
		cancel()
	}()

	resp, err := transport.RoundTrip(req)
	if err == nil {
		defer func() { _ = resp.Body.Close() }()
		t.Fatal("expected context cancellation error, got response")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("expected exactly one upstream attempt before cancellation, got %d", got)
	}
}

func TestRetryRoundTripperReturnsResponseAfterRetriesExhausted(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 2,
		baseBackoff: time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		totalBudget: 10 * time.Second,
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)

	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// 1 initial attempt + 2 retries, then the 500 is returned to the adapter.
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("expected 500 after retries exhausted, got %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(&requestCount); got != 3 {
		t.Fatalf("expected 3 attempts (1 initial + 2 retries), got %d", got)
	}
}

func TestRetryRoundTripperReturnsResponseWhenRetryAfterExceedsCap(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.Header().Set("Retry-After", "120") // > maxRetryAfterWait (60s)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		totalBudget: 10 * time.Second, // budget would allow the retry
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)

	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Retry-After beyond the proxy's honor cap returns the 429 immediately.
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("expected 1 attempt (Retry-After exceeds cap), got %d", got)
	}
}

func TestRetryRoundTripperHonorsRetryAfterOverExponentialBackoff(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&requestCount, 1) == 1 {
			w.Header().Set("Retry-After", "1") // 1s — longer than the 10ms backoff
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: 10 * time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		totalBudget: 10 * time.Second,
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)

	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	start := time.Now()
	resp, err := transport.RoundTrip(req)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after retry, got %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(&requestCount); got != 2 {
		t.Fatalf("expected 2 attempts, got %d", got)
	}
	// The Retry-After wait (1s) must be honored over the 10ms exponential
	// backoff — the second attempt starts no earlier than ~1s in.
	if elapsed < 900*time.Millisecond {
		t.Fatalf("Retry-After (1s) must be honored over exponential backoff, retry happened after %v", elapsed)
	}
}

func TestRetryRoundTripperBodyReadError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		totalBudget: 5 * time.Second,
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)

	// A body reader that fails on Read: buffering for replay must surface
	// the error instead of silently retrying with a truncated body.
	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions",
		iotest.ErrReader(errors.New("boom")))
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	_, err := transport.RoundTrip(req)
	if err == nil {
		t.Fatal("expected a body read error, got nil")
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected the reader error to be wrapped, got: %v", err)
	}
}

func TestRetryRoundTripperGETIsRetryableAndDeleteIsNot(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&requestCount, 1)
		if r.Method == http.MethodGet && n <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable) // transient
			return
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusBadGateway) // transient, but DELETE is never retried
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		totalBudget: 5 * time.Second,
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)

	// GET is idempotent per HTTP semantics and is retried on transient errors.
	req, _ := http.NewRequest(http.MethodGet, target.String()+"/v1/models", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("GET RoundTrip: %v", err)
	}
	getStatus := resp.StatusCode
	_ = resp.Body.Close()
	if getStatus != http.StatusOK {
		t.Fatalf("expected GET to recover to 200, got %d", getStatus)
	}
	if got := atomic.LoadInt32(&requestCount); got != 3 {
		t.Fatalf("expected GET to be retried (3 attempts), got %d", got)
	}

	// DELETE is never retried even on the primary route — not idempotent.
	atomic.StoreInt32(&requestCount, 0)
	req, _ = http.NewRequest(http.MethodDelete, target.String()+"/v1/completions", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	resp, err = transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("DELETE RoundTrip: %v", err)
	}
	deleteStatus := resp.StatusCode
	_ = resp.Body.Close()
	if deleteStatus != http.StatusBadGateway {
		t.Fatalf("expected DELETE to return 502, got %d", deleteStatus)
	}
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("DELETE must not be retried, got %d attempts", got)
	}
}

type modelTestRoundTripper func(*http.Request) (*http.Response, error)

func (f modelTestRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRetryRoundTripperBudgetBoundsEachAttempt(t *testing.T) {
	const budget = 100 * time.Millisecond
	var observed time.Time
	transport := &retryRoundTripper{
		inner: modelTestRoundTripper(func(req *http.Request) (*http.Response, error) {
			var ok bool
			observed, ok = req.Context().Deadline()
			if !ok {
				t.Fatal("upstream attempt has no deadline")
			}
			<-req.Context().Done()
			return nil, req.Context().Err()
		}),
		totalBudget: budget,
		logger:      slog.Default(),
	}
	req := httptest.NewRequest(http.MethodGet, "http://upstream.example/v1/models", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	start := time.Now()
	_, err := transport.RoundTrip(req)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected attempt deadline exceeded, got %v", err)
	}
	if delay := observed.Sub(start); delay < budget || delay > budget+50*time.Millisecond {
		t.Fatalf("attempt deadline offset = %v, want %v", delay, budget)
	}
}

func TestRetryRoundTripperPreservesResponseBodyAfterRoundTrip(t *testing.T) {
	// The upstream sends headers immediately, then the body after a delay.
	// RoundTrip returns when headers arrive; the body must still be readable
	// afterwards (the attempt context must not be cancelled prematurely).
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush() // send headers now
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{"delta":"hello"}`))
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		totalBudget: 5 * time.Second,
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)
	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions", nil)
	// Mark the request primary-route so RoundTrip takes the retry path and
	// the attempt-context/contextBodyCloser handling actually runs; without
	// the key RoundTrip short-circuits to the inner transport and none of
	// the code under test executes.
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// Read the body AFTER RoundTrip returned — it arrives 300ms after headers.
	// If the attempt context was cancelled when RoundTrip returned, this read
	// would fail with "context canceled".
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading response body after RoundTrip must work (streamed body), got: %v", err)
	}
	if string(body) != `{"delta":"hello"}` {
		t.Fatalf("body = %q, want %q", string(body), `{"delta":"hello"}`)
	}
}

func TestRetryRoundTripperBodyReadBoundedByDeadline(t *testing.T) {
	// A slow or stalled adapter upload must not block the handler past the
	// model-client timeout — the bound the replaced client.Do path had via
	// its request context. The pipe below never delivers data, so the
	// buffering read would block forever without the deadline bound.
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: http.DefaultClient}, // never reached
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		totalBudget: 200 * time.Millisecond,
		logger:      logger,
	}

	req, _ := http.NewRequest(http.MethodPost, "http://upstream.example/v1/completions", pr)
	req.ContentLength = -1 // unknown length: takes the buffering path
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))

	// Independent escape: if the deadline bound regresses, RoundTrip blocks
	// on the pipe and the deferred pipe close never runs — the test would
	// hang until the package timeout. The watchdog closes the pipe after
	// the assertion window so the blocked read returns; the
	// context.DeadlineExceeded assertion below still makes the watchdog
	// unable to turn a regression into a pass (a watchdog-triggered return
	// surfaces as a pipe error instead).
	watchdog := time.AfterFunc(3*time.Second, func() { _ = pw.Close() })
	defer watchdog.Stop()

	start := time.Now()
	_, err := transport.RoundTrip(req)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected the stalled body read to abort at the budget")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded from the bounded read, got: %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("stalled body read must abort at the budget (~200ms), took %v", elapsed)
	}
}

func TestRetryRoundTripperOversizedChunkedForwardBoundedByDeadline(t *testing.T) {
	// The chunked-body-over-cap forward must run under the absolute retry
	// deadline, not a fresh client timeout: the replay-buffer read already
	// consumed part of the budget. The pipe below delivers the first bytes
	// (over the tiny cap) immediately but withholds the remainder until
	// well after the budget expired — the forward must abort at the
	// deadline instead of succeeding after it.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	// io.Pipe writes block until read, so all writes happen in a goroutine:
	// the first bytes (over the tiny cap) are available as soon as the
	// replay-buffer read starts; the remainder arrives only after the
	// budget has expired.
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte(`{"prompt":"0123456789`))
		time.Sleep(600 * time.Millisecond)
		_, _ = pw.Write([]byte(`rest"}`))
		_ = pw.Close()
	}()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	client.Timeout = 5 * time.Second // far longer than the retry budget
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: 8, // tiny cap: the 18 buffered bytes exceed it
		totalBudget: 150 * time.Millisecond,
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)
	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions", pr)
	req.ContentLength = -1 // unknown length: takes the buffering path
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))

	start := time.Now()
	_, err := transport.RoundTrip(req)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected the over-cap forward to abort at the deadline, got a response")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got: %v", err)
	}
	// The budget is 150ms and the body completes at 600ms: without the
	// deadline bound the fresh 5s client timeout would succeed at ~600ms.
	if elapsed > 500*time.Millisecond {
		t.Fatalf("over-cap forward must abort at the budget (~150ms), took %v", elapsed)
	}
}

func TestRetryRoundTripperReturnsPreservedResponseWhenDrainConsumesWindow(t *testing.T) {
	// When draining a transient response's body consumes the retry
	// window, the original upstream response must be returned with its
	// status, headers, and body instead of a synthetic 502: the drain
	// preserves the body (bounded), and the next wait check finds no
	// budget left. The 200ms backoff fits the budget when the headers
	// arrive (~495ms remaining) but not after the 400ms drain (~95ms
	// remaining), so the pre-drain check proceeds and the post-drain
	// check returns the preserved response.
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.Header().Set("X-Upstream-Id", "first-429")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("rate-limited"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// The body finishes ~400ms after the headers: the drain consumes
		// most of the 500ms budget, leaving less than the 200ms backoff.
		time.Sleep(400 * time.Millisecond)
		_, _ = w.Write([]byte("-slow-body"))
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: 200 * time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		totalBudget: 500 * time.Millisecond,
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)
	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))

	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("the preserved upstream response must be returned, got error: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected the preserved 429, got %d", resp.StatusCode)
	}
	if got := resp.Header.Get("X-Upstream-Id"); got != "first-429" {
		t.Fatalf("preserved response must keep its headers, X-Upstream-Id = %q", got)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the preserved body must work: %v", err)
	}
	if string(body) != "rate-limited-slow-body" {
		t.Fatalf("preserved body = %q, want the complete upstream body", string(body))
	}
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("expected exactly 1 attempt (no retry after the drain), got %d", got)
	}
}

func TestRetryRoundTripperHTTPDateRetryAfterRecomputedAfterDrain(t *testing.T) {
	// Leave a known interval after draining so ignoring the date retries
	// too early and reusing the original delay retries too late.
	var requestCount int32
	retryTime := make(chan time.Time, 1)
	arrival := make(chan time.Time, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&requestCount, 1) == 1 {
			at := time.Now().Add(3 * time.Second).Truncate(time.Second)
			retryTime <- at
			w.Header().Set("Retry-After", at.UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("rate-limited"))
			w.(http.Flusher).Flush()
			time.Sleep(time.Until(at.Add(-750 * time.Millisecond)))
			_, _ = w.Write([]byte("-slow"))
			return
		}
		arrival <- time.Now()
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: 10 * time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		totalBudget: 6 * time.Second,
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)
	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))

	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after the honored retry, got %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(&requestCount); got != 2 {
		t.Fatalf("expected 2 attempts (429 then 200), got %d", got)
	}
	at, arrived := <-retryTime, <-arrival
	if arrived.Before(at) || arrived.After(at.Add(time.Second)) {
		t.Fatalf("retry arrived at %v, expected at or shortly after %v", arrived, at)
	}
}

func TestParseRetryAfterTime(t *testing.T) {
	at := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if got := parseRetryAfterTime(at.Format(http.TimeFormat)); !got.Equal(at) {
		t.Fatalf("parseRetryAfterTime(date) = %v, want %v", got, at)
	}
	// Delay-seconds and invalid forms carry no absolute time.
	if got := parseRetryAfterTime("30"); !got.IsZero() {
		t.Fatalf("parseRetryAfterTime(\"30\") = %v, want zero time", got)
	}
	if got := parseRetryAfterTime("not-a-date"); !got.IsZero() {
		t.Fatalf("parseRetryAfterTime(garbage) = %v, want zero time", got)
	}
	if got := parseRetryAfterTime(""); !got.IsZero() {
		t.Fatalf("parseRetryAfterTime(\"\") = %v, want zero time", got)
	}
}

func TestRetryRoundTripperIncomingHeaderCannotSpoofPrimaryRoute(t *testing.T) {
	var requestCount int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: defaultMaxRetryBodyBytes,
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)

	// An incoming X-Primary-Route header must not make a role-routed
	// request eligible for retry. Only the proxy's Rewrite function can
	// set the unexported context key that gates retry.
	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions", nil)
	req.Header.Set("X-Primary-Route", "true") // spoofed by the adapter
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("spoofed X-Primary-Route header must not enable retry, got %d attempts", got)
	}
}

func TestRetryRoundTripperForwardsKnownOversizedBodyWithoutRetry(t *testing.T) {
	const input = `{"prompt":"a prompt long enough"}` // 30 bytes > maxBodyBits (16)
	var requestCount int32
	var receivedBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		data, _ := io.ReadAll(r.Body)
		receivedBody = string(data)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: 16, // very small cap
		totalBudget: 5 * time.Second,
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)

	// ContentLength exceeds maxBodyBits — forwarded once without retry.
	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions",
		strings.NewReader(input))
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("oversized body must not be retried, got %d attempts", got)
	}
	// The complete body must reach the upstream, not just the buffered prefix.
	if receivedBody != input {
		t.Fatalf("forwarded body = %q, want the complete input %q", receivedBody, input)
	}
}

func TestRetryRoundTripperForwardsChunkedOversizedBodyWithoutRetry(t *testing.T) {
	const input = `{"prompt":"a longer prompt that exceeds the cap"}` // > maxBodyBits (8)
	var requestCount int32
	var receivedBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		data, _ := io.ReadAll(r.Body)
		receivedBody = string(data)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer upstream.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := upstream.Client()
	transport := &retryRoundTripper{
		inner:       &roundTripperFromClient{client: client},
		maxAttempts: 3,
		baseBackoff: time.Millisecond,
		maxBodyBits: 8, // very small cap
		totalBudget: 5 * time.Second,
		logger:      logger,
	}

	target, _ := url.Parse(upstream.URL)

	// Unknown length (chunked) body that exceeds maxBodyBits after reading.
	// The body is reassembled with bodyReadCloser and forwarded once.
	req, _ := http.NewRequest(http.MethodPost, target.String()+"/v1/completions",
		strings.NewReader(input))
	req.ContentLength = -1 // unknown length
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("oversized chunked body must not be retried, got %d attempts", got)
	}
	// The complete body must reach the upstream: the buffered prefix
	// reassembled with the unread remainder of the stream.
	if receivedBody != input {
		t.Fatalf("forwarded body = %q, want the complete input %q", receivedBody, input)
	}
}

func TestRetryRoundTripperPreservesStatusWhenDrainFails(t *testing.T) {
	attempts := 0
	transport := &retryRoundTripper{
		inner: modelTestRoundTripper(func(req *http.Request) (*http.Response, error) {
			attempts++
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Retry-After": {"1"}},
				Body:       io.NopCloser(io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(context.DeadlineExceeded))),
			}, nil
		}),
		maxAttempts: 1,
		maxBodyBits: defaultMaxRetryBodyBytes,
		logger:      slog.Default(),
	}
	req := httptest.NewRequest(http.MethodGet, "http://upstream.example/v1/models", nil)
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if attempts != 1 || resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "1" {
		t.Fatalf("got %d attempts, status %d, headers %v", attempts, resp.StatusCode, resp.Header)
	}
	body, err := io.ReadAll(resp.Body)
	if string(body) != "partial" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("body = %q, error = %v", body, err)
	}
}

func TestRetryRoundTripperDoesNotReplayStoredCompletions(t *testing.T) {
	attempts := 0
	transport := &retryRoundTripper{
		inner: modelTestRoundTripper(func(req *http.Request) (*http.Response, error) {
			attempts++
			_ = req.Body.Close()
			return &http.Response{StatusCode: http.StatusGatewayTimeout, Body: http.NoBody}, nil
		}),
		maxAttempts: 1,
		maxBodyBits: defaultMaxRetryBodyBytes,
		logger:      slog.Default(),
	}
	req := httptest.NewRequest(http.MethodPost, "http://upstream.example/v1/chat/completions", strings.NewReader(`{"store":true}`))
	req = req.WithContext(context.WithValue(req.Context(), primaryRouteCtxKey{}, true))
	originalBody := req.Body
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if attempts != 1 || resp.StatusCode != http.StatusGatewayTimeout || req.Body != originalBody {
		t.Fatalf("got %d attempts, status %d, body replaced = %t", attempts, resp.StatusCode, req.Body != originalBody)
	}
}
