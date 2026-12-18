package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/runtimes/shared"
	"github.com/google/uuid"
)

// modelRefSuffix is the value suffix that signals credential injection.
// A Bearer token "api-key:ref" means: look up "api-key" in the secret cache.
const modelRefSuffix = ":ref"

// modelExplicitTokenPrefix signals an adapter-provided hardcoded secret.
// "Bearer token:<secret>" is forwarded as "Bearer <secret>" (prefix stripped).
// Adapters that must satisfy OpenAI SDK requirements (e.g. OPENAI_API_KEY="local")
// should not rely on placeholder Bearer values — the sidecar injects the SA token
// for all non-ref, non-token: requests.
const modelExplicitTokenPrefix = "token:"

// Key-naming conventions for multi-service secrets.
//
// _api-key holds an opaque API key forwarded as-is.
// _sa_token holds a bearer token; when its value is empty the sidecar injects the pod SA token
// from saTokenPath — this is the mechanism for KFP and other SA-token-authenticated services.
// _url holds the real upstream URL for the corresponding prefix.
const (
	modelSingleAPIKey  = "api-key"
	modelAPIKeySuffix  = "_api-key"
	modelSATokenSuffix = "_sa_token"
	modelURLSuffix     = "_url"
)

// xModelAuthError is an internal sentinel header set by Rewrite when ref resolution fails.
// The modelRoundTripper checks for it and returns 400 to the eval container instead of
// forwarding a request with a literal ref token.
const xModelAuthError = "X-Model-Cred-Error"

const globalTransactionIDHeader = "X-Global-Transaction-Id"

// getOrCreateRequestID returns X-Global-Transaction-Id from req or a new UUID.
func getOrCreateRequestID(req *http.Request) string {
	if req != nil {
		if id := strings.TrimSpace(req.Header.Get(globalTransactionIDHeader)); id != "" {
			return id
		}
	}
	return uuid.New().String()
}

func loggerForRequest(logger *slog.Logger, req *http.Request) *slog.Logger {
	return logger.With("request_id", getOrCreateRequestID(req))
}

// NewModelReverseProxy returns an httputil.ReverseProxy that performs model credential injection
// and retries transient upstream failures with exponential backoff.
//
// All credential files under secretMountPath are read once at construction time into an
// in-memory cache. The mount is a static Kubernetes secret volume — files do not change
// for the pod's lifetime — so per-request file reads are unnecessary.
//
// A reference such as "Bearer judge_api-key:ref" selects the credential and
// its matching role endpoint (judge_url). A role reference falls back to the
// default target when its endpoint is absent or invalid. An empty *_sa_token
// entry requests the Pod's service account token (for example, kfp_sa_token).
//
// With a default target, "Bearer token:<secret>" forwards the explicit token
// after stripping the prefix. Other non-reference requests use the Pod's
// service account token when available, including adapter placeholders such as
// "Bearer local". The sidecar reads that token on behalf of the adapter.
//
// Without a default target, the request must carry a role credential reference
// with a matching HTTP or HTTPS endpoint. An empty *_api-key in this mode
// selects the endpoint and removes Authorization before forwarding. An empty
// API key with a default target is rejected.
//
// Transient upstream errors (HTTP 500, 502, 503, 504, 429) are retried up to
// retryMaxAttempts times with exponential backoff starting at retryBaseBackoff.
// Permanent errors are returned to the adapter immediately. Set
// retryMaxAttempts to 0 to disable retry.
//
// Resolved credentials are forwarded to HTTP and HTTPS upstreams, including
// in-cluster HTTP endpoints that require authentication. Failed resolution
// returns HTTP 400 without forwarding.
func NewModelReverseProxy(defaultTarget *url.URL, client *http.Client, logger *slog.Logger, secretMountPath, saTokenPath string, retryMaxAttempts int, retryBaseBackoff time.Duration) *httputil.ReverseProxy {
	secretCache := loadSecretCache(secretMountPath, logger)

	var transport http.RoundTripper = &modelClientRoundTripper{client: client}
	if retryMaxAttempts > 0 && defaultTarget != nil {
		// Use the model HTTP client's timeout as the retry budget. The
		// sidecar server sets no request deadline, so this is the only
		// bound on how long the retry loop can wait before returning
		// the upstream response to the adapter.
		budget := client.Timeout
		if budget <= 0 {
			budget = shared.DefaultModelHTTPTimeout
		}
		transport = &retryRoundTripper{
			inner:       transport,
			maxAttempts: retryMaxAttempts,
			baseBackoff: retryBaseBackoff,
			maxBodyBits: defaultMaxRetryBodyBytes,
			totalBudget: budget,
			logger:      logger,
		}
	}

	rp := &httputil.ReverseProxy{
		Transport: &modelRoundTripper{
			inner:  transport,
			logger: logger,
		},
	}

	rp.Rewrite = func(pr *httputil.ProxyRequest) {
		reqID := getOrCreateRequestID(pr.In)
		reqLog := logger.With("request_id", reqID)
		// Propagate the request ID to the upstream service.
		pr.Out.Header.Set(globalTransactionIDHeader, reqID)

		target := defaultTarget

		authHeader := pr.In.Header.Get("Authorization")
		var credential string
		switch {
		case isModelRefToken(authHeader):
			resolvedTarget, realToken, err := resolveModelCredential(reqLog, authHeader, secretCache, defaultTarget, saTokenPath)
			if err != nil {
				// Signal the RoundTripper to return 400 without forwarding.
				pr.Out.Header.Set(xModelAuthError, err.Error())
				return
			}
			target = resolvedTarget
			credential = realToken
			if credential == "" {
				pr.Out.Header.Del("Authorization")
			}
		case defaultTarget == nil:
			pr.Out.Header.Set(xModelAuthError, "a role credential reference is required")
			return
		case isExplicitHardcodedToken(authHeader):
			if tok := extractExplicitHardcodedToken(authHeader); tok != "" {
				credential = tok
			} else {
				pr.Out.Header.Del("Authorization")
				reqLog.Warn("Explicit token: prefix with empty value; SA token not injected")
			}
		default:
			// Always inject SA token for non-ref requests, including placeholder values such as
			// "Bearer local" sent when OPENAI_API_KEY is set to satisfy the OpenAI SDK.
			if tok := resolveEvalHubOrMLflowToken(reqLog, AuthTokenInput{
				TargetEndpoint: "model-sa",
				AuthTokenPath:  saTokenPath,
			}); tok != "" {
				credential = tok
			} else {
				reqLog.Warn("SA token injection skipped: token unavailable", "path", saTokenPath)
			}
		}

		if target == nil {
			pr.Out.Header.Set(xModelAuthError, "a role credential reference is required")
			return
		}

		if credential != "" {
			SetAuthHeader(pr.Out, credential)
			switch {
			case isExplicitHardcodedToken(authHeader):
				reqLog.Info("Using adapter hardcoded token (token: prefix)")
			case !isModelRefToken(authHeader):
				reqLog.Info("Injected SA token for model request")
			}
		}

		// Set only scheme and host from the target — do not join the target path with the
		// incoming path. The incoming path already contains the full API path (e.g. /v1/completions)
		// so prepending the target's path prefix (e.g. /v1) would produce /v1/v1/completions.
		pr.Out.URL.Scheme = target.Scheme
		pr.Out.URL.Host = target.Host
		pr.Out.Host = target.Host
		pr.Out.RequestURI = ""
		// Store the primary-route decision in the request context. The
		// unexported key type ensures only this proxy can set it — incoming
		// requests cannot spoof eligibility for retry. The retryRoundTripper
		// reads it from the context, not from a forwardable header.
		if target == defaultTarget {
			ctx := context.WithValue(pr.Out.Context(), primaryRouteCtxKey{}, true)
			pr.Out = pr.Out.WithContext(ctx)
		}
		// Do not log request headers: CodeQL treats http.Header as sensitive even when
		// Authorization is masked (go/clear-text-logging).
		reqLog.Info("Proxying model request", "method", pr.Out.Method, "url", pr.Out.URL.String())
	}

	rp.ModifyResponse = proxyModifyResponse(logger, "Response from model proxy")

	rp.ErrorHandler = proxyErrorHandler(logger, "Error proxying model request")

	return rp
}

// modelRoundTripper handles model auth errors and forwards model requests.
type modelRoundTripper struct {
	inner  http.RoundTripper
	logger *slog.Logger
}

func (t *modelRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if errMsg := req.Header.Get(xModelAuthError); errMsg != "" {
		req.Header.Del(xModelAuthError)
		t.logger.Error("model credential resolution failed, returning 400",
			"request_id", getOrCreateRequestID(req), "error", errMsg)
		return newSyntheticResponse(req, http.StatusBadRequest, strings.NewReader(errMsg+"\n")), nil
	}
	return t.inner.RoundTrip(req)
}

type modelClientRoundTripper struct {
	client *http.Client
}

func (t *modelClientRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return doModelProxyRequest(t.client, req)
}

func isModelWebSocketUpgrade(req *http.Request) bool {
	// ReverseProxy validates the Connection token before forwarding Upgrade.
	// Keep the exact protocol match: ReverseProxy compares the full Upgrade
	// value, and Go's transport forces HTTP/1.1 only for an exact WebSocket match.
	return strings.EqualFold(req.Header.Get("Upgrade"), "websocket")
}

// doModelProxyRequest forwards requests for both the per-job and local model proxies.
func doModelProxyRequest(client *http.Client, req *http.Request) (*http.Response, error) {
	if client.Timeout <= 0 || !isModelWebSocketUpgrade(req) {
		return client.Do(req)
	}

	// Client.Timeout hides the Write method ReverseProxy needs on a 101 body.
	// Keep the same transport and redirect policy, but enforce the budget via
	// the request context so we can stop the timer once the upgrade succeeds.
	upgradeClient := *client
	upgradeClient.Timeout = 0
	ctx, cancel := context.WithCancelCause(req.Context())
	timer := time.AfterFunc(client.Timeout, func() { cancel(context.DeadlineExceeded) })
	stopOnCancel := context.AfterFunc(ctx, func() { timer.Stop() })

	resp, err := upgradeClient.Do(req.WithContext(ctx))
	if err != nil {
		cancel(err)
		return nil, err
	}
	if resp.StatusCode == http.StatusSwitchingProtocols {
		// Detach the cancellation callback before checking whether the timer stopped or fired.
		stopOnCancel()
		if !timer.Stop() {
			// The timer fired (or the downstream canceled) as the 101 arrived.
			cancel(context.DeadlineExceeded)
			_ = resp.Body.Close()
			return nil, context.Cause(ctx)
		}
	}
	// Keep the timer active while ReverseProxy copies a non-101 body. net/http
	// cancels the parent request context when the handler returns, stopping the timer.
	return resp, nil
}

// retryRoundTripper retries transient upstream failures with exponential backoff.
// It sits between the credential-injection layer (modelRoundTripper) and the
// actual HTTP transport, so each retry reuses the already-injected credentials.
//
// Only inference requests are retried. POSTs to endpoints such as KFP pipeline
// creation are not idempotent — replaying them can create duplicate resources —
// so non-inference paths are forwarded without retry. GET and HEAD are always
// safe to retry per HTTP semantics.
//
// The request body is buffered in memory for replay, bounded by maxBodyBytes.
// Larger requests (e.g. multimodal payloads) are forwarded once without retry
// to avoid unbounded memory growth under concurrency.
//
// Transient status codes (500, 502, 503, 504, 429) are retried up to
// maxAttempts times after the initial request, waiting baseBackoff * 2^attempt
// between tries. Permanent errors and successes are returned immediately.
//
// The retry loop has its own time budget derived from the model HTTP client's
// timeout. The sidecar's HTTP server sets no request deadline (WriteTimeout
// is 0 for reverse proxying), so the adapter's per-request timeout does not
// propagate as a context deadline on the sidecar's upstream context until the
// adapter actually disconnects. The totalBudget bounds the retry loop
// independently: when the next retry delay would exhaust it, the upstream
// response is returned so the adapter sees the 429 or 5xx rather than a
// context-cancellation error after the adapter has already timed out.
type retryRoundTripper struct {
	inner       http.RoundTripper
	maxAttempts int
	baseBackoff time.Duration
	maxBodyBits int64         // maximum buffered body size in bytes for replay
	totalBudget time.Duration // maximum total time for all attempts including waits; 0 = no budget
	logger      *slog.Logger
}

// defaultMaxRetryBodyBytes caps the in-memory replay buffer. Typical inference
// requests (JSON prompts) are well under this; multimodal payloads above the
// cap are forwarded without retry.
const defaultMaxRetryBodyBytes = 10 << 20 // 10 MiB

// isTransientUpstreamStatus reports whether a status code is worth retrying.
func isTransientUpstreamStatus(code int) bool {
	return code == http.StatusInternalServerError ||
		code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout ||
		code == http.StatusTooManyRequests
}

// primaryRouteCtxKey is an unexported context key that only the proxy's
// Rewrite function can set. It carries the primary-versus-role routing
// decision from credential resolution into the retry check. Because the key
// type is unexported, incoming requests cannot spoof it — an adapter sending
// X-Primary-Route: true has no effect on retry eligibility.
type primaryRouteCtxKey struct{}

// isRetryableInferenceRequest reports whether a request to the primary model
// endpoint can be safely replayed. GET and HEAD are always idempotent. POST
// is retried only on inference endpoint paths where a replay cannot create
// duplicate work. POST /v1/responses is excluded because the Responses API
// can create a background response; replaying after a 502/504 could create
// a duplicate. This is a safety net on top of the primary-route check, not
// the sole gate.
func isRetryableInferenceRequest(method, path string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		return true
	}
	if method != http.MethodPost {
		return false
	}
	last := path
	if idx := strings.LastIndex(path, "/"); idx >= 0 {
		last = path[idx+1:]
	}
	switch last {
	case "completions", "embeddings", "generate":
		return true
	}
	return false
}

// maxRetryAfterWait caps how long the proxy honors an upstream Retry-After
// header before giving up and returning the response to the adapter.
const maxRetryAfterWait = 60 * time.Second

// backoffForAttempt returns base << (attempt-1), saturating at math.MaxInt64
// so the shift cannot overflow time.Duration. A saturated wait exceeds any
// deadline, which the callers treat as "the wait does not fit — return the
// response"; that is behaviorally identical to any very large wait.
func backoffForAttempt(base time.Duration, attempt int) time.Duration {
	if attempt <= 1 || base <= 0 {
		return base
	}
	shift := uint(attempt - 1)
	if shift >= 63 || int64(base) > math.MaxInt64>>shift {
		return time.Duration(math.MaxInt64)
	}
	return base << shift
}

// parseRetryAfter extracts a wait duration from a Retry-After header value.
// Both the integer-seconds form ("30") and the HTTP-date form
// ("Wed, 21 Oct 2025 07:28:00 GMT") are handled; an HTTP date in the past
// or an unparseable value returns 0 and the caller falls back to
// exponential backoff. Integer seconds at or above the proxy's honor cap
// saturate just above it: the caller returns the response for any value
// above maxRetryAfterWait, and saturating before the multiplication keeps
// absurdly large values (e.g. "9223372036854775807") from overflowing
// time.Duration to a negative duration, which the caller would misread
// as "no Retry-After".
func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds <= 0 {
			return 0
		}
		// Compare against the cap in seconds BEFORE multiplying.
		if int64(seconds) > int64(maxRetryAfterWait/time.Second) {
			return maxRetryAfterWait + time.Second
		}
		return time.Duration(seconds) * time.Second
	}
	// RFC 9110 defines delay-seconds as one or more digits with no
	// machine-integer limit: a digit string that overflows int (Atoi range
	// error) is far above the honor cap, so saturate instead of falling
	// through to date parsing, which would misread it as "no Retry-After".
	if isDecimalDigits(value) {
		return maxRetryAfterWait + time.Second
	}
	if t, err := http.ParseTime(value); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// isDecimalDigits reports whether s is a nonempty string of ASCII digits.
func isDecimalDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseRetryAfterTime returns the absolute time named by the HTTP-date form
// of Retry-After, or the zero time for the delay-seconds and invalid forms.
// Unlike a duration, an HTTP date stays meaningful as time passes: the
// remaining interval shrinks while the response body drains, so the wait
// computation re-derives it from the absolute time.
func parseRetryAfterTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if at, err := http.ParseTime(value); err == nil {
		return at
	}
	return time.Time{}
}

// bodyReadCloser combines a buffered prefix with the remaining original body
// stream and closes the original body on Close so connections are not leaked.
type bodyReadCloser struct {
	reader   io.Reader
	original io.Closer
}

func (b *bodyReadCloser) Read(p []byte) (int, error) { return b.reader.Read(p) }
func (b *bodyReadCloser) Close() error               { return b.original.Close() }

// contextBodyCloser cancels the attempt context when the response body is
// closed, keeping the context alive for streamed response reading. RoundTrip
// returns when response headers arrive; the reverse proxy still needs the
// context to read the body, so cancelling immediately would truncate
// successful responses, especially streamed completions.
type responseReadError struct{ err error }

func (r responseReadError) Read([]byte) (int, error) { return 0, r.err }

type contextBodyCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *contextBodyCloser) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

// readAllWithContext reads all of r but aborts when ctx is done. On abort
// it closes body (when non-nil) to unblock the read goroutine. Without
// this bound, a slow or stalled adapter upload would block the handler
// past the model-client timeout — a bound the client.Do path replaced by
// the retryRoundTripper did have via its request context.
func readAllWithContext(ctx context.Context, r io.Reader, body io.Closer) ([]byte, error) {
	type result struct {
		data []byte
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		data, err := io.ReadAll(r)
		ch <- result{data: data, err: err}
	}()
	select {
	case res := <-ch:
		return res.data, res.err
	case <-ctx.Done():
		if body != nil {
			_ = body.Close() // unblock the read goroutine
		}
		return nil, ctx.Err()
	}
}

// forwardOnce forwards the request a single time without retry, bounded by
// the effective deadline. inner.RoundTrip goes through the model HTTP
// client, whose own timeout starts fresh at this call — but the replay
// buffer read has already consumed part of the budget, so a slow upload
// could otherwise outlive the deadline and return a success after the
// original budget expired. Bounding the forward by the absolute deadline
// keeps the total within the documented limit, and the context stays alive
// until the response body closes, matching the retry path.
func (t *retryRoundTripper) forwardOnce(req *http.Request, deadline time.Time) (*http.Response, error) {
	if deadline.IsZero() {
		return t.inner.RoundTrip(req)
	}
	if time.Until(deadline) <= 0 {
		_ = req.Body.Close() // best-effort close of the reassembled body
		return nil, context.DeadlineExceeded
	}
	ctx, cancel := context.WithDeadline(req.Context(), deadline)
	// Context cancellation alone does not interrupt the transport's write
	// loop when it is blocked reading a slow or stalled request body, so
	// the forward would only abort once the body finishes. Closing the
	// body on deadline unblocks that read and aborts the forward at the
	// budget.
	watchDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = req.Body.Close()
		case <-watchDone:
		}
	}()
	resp, err := t.inner.RoundTrip(req.WithContext(ctx))
	close(watchDone)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.logger.Warn("forward deadline exceeded", "request_id", getOrCreateRequestID(req), "error", err)
			cancel()
			return nil, errors.Join(context.DeadlineExceeded, err)
		}
		cancel()
		return nil, err
	}
	if resp != nil && resp.Body != nil {
		resp.Body = &contextBodyCloser{
			ReadCloser: resp.Body,
			cancel:     cancel,
		}
	} else {
		// No body to wrap: cancel immediately.
		cancel()
	}
	return resp, nil
}

func (t *retryRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	// The model client bounds the handshake itself. A retry deadline or body
	// wrapper would interfere with the writable stream returned by a 101.
	if isModelWebSocketUpgrade(req) {
		return t.inner.RoundTrip(req)
	}

	// Only retry requests the Rewrite function marked as primary-route (routed
	// to the model.url endpoint) AND that are idempotent inference operations.
	// The context key carries the routing decision from credential resolution —
	// scheme/host/path matching cannot distinguish a role URL that shares the
	// primary's upstream, and the unexported key type means incoming headers
	// cannot spoof eligibility. The inference-request check eliminates
	// non-idempotent endpoints (Responses API creation, management operations)
	// even on the primary host.
	isPrimary, _ := req.Context().Value(primaryRouteCtxKey{}).(bool)
	if !isPrimary || !isRetryableInferenceRequest(req.Method, req.URL.Path) {
		return t.inner.RoundTrip(req)
	}

	// The effective deadline is the earlier of the retryRoundTripper's own
	// totalBudget (derived from the model HTTP client's timeout, since the
	// sidecar server sets no request deadline) and the request context's
	// deadline when the caller set one. Using the earlier limit ensures a
	// short adapter deadline is never overridden by a longer proxy budget.
	var deadline time.Time
	if t.totalBudget > 0 {
		deadline = time.Now().Add(t.totalBudget)
	}
	if ctxDeadline, ok := req.Context().Deadline(); ok {
		if deadline.IsZero() || ctxDeadline.Before(deadline) {
			deadline = ctxDeadline
		}
	}

	// Buffer the body for replay, bounded by maxBodyBytes. Requests above
	// the cap are forwarded once without retry to avoid unbounded memory.
	// The read itself is bounded by the effective deadline and request
	// cancellation: a slow or stalled adapter upload must not block the
	// handler past the model-client timeout — the bound the replaced
	// client.Do path had via its request context.
	var body []byte
	if req.Body != nil && req.Body != http.NoBody {
		if req.ContentLength > t.maxBodyBits {
			// Known to exceed the cap — stream through without buffering.
			return t.forwardOnce(req, deadline)
		}
		readCtx, cancelRead := context.WithCancel(req.Context())
		if !deadline.IsZero() {
			readCtx, cancelRead = context.WithDeadline(req.Context(), deadline)
		}
		defer cancelRead()
		// Read up to the cap plus one byte to detect overflow without
		// loading the entire payload.
		limited := io.LimitReader(req.Body, t.maxBodyBits+1)
		var err error
		body, err = readAllWithContext(readCtx, limited, req.Body)
		if err != nil {
			_ = req.Body.Close() // best-effort close of partially-read body
			return nil, fmt.Errorf("retry: read request body: %w", err)
		}
		if len(body) > int(t.maxBodyBits) {
			// Exceeds the cap — reassemble what was read with the remaining
			// stream and forward once without retry. The bodyReadCloser
			// ensures the original body is closed after the single forward.
			forwardReq := req.WithContext(req.Context())
			forwardReq.Body = &bodyReadCloser{
				reader:   io.MultiReader(bytes.NewReader(body), req.Body),
				original: req.Body,
			}
			t.logger.Warn("request body exceeds retry buffer, forwarding without retry",
				"size_bytes", len(body), "limit_bytes", t.maxBodyBits,
				"request_id", getOrCreateRequestID(req))
			return t.forwardOnce(forwardReq, deadline)
		}
		_ = req.Body.Close() // best-effort close of fully-read body
	}

	// Stored completions can create durable upstream state. Forward these
	// once, along with bodies whose storage setting we cannot determine.
	if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/chat/completions") && len(body) > 0 {
		var options struct {
			Store bool `json:"store"`
		}
		if json.Unmarshal(body, &options) != nil || options.Store {
			forwardReq := req.WithContext(req.Context())
			forwardReq.Body = io.NopCloser(bytes.NewReader(body))
			return t.forwardOnce(forwardReq, deadline)
		}
	}

	var resp *http.Response
	var err error
	var lastRetryAfter time.Duration
	// HTTP-date Retry-After values name an absolute retry time; the wait
	// computation re-derives the remaining interval from it (see
	// effectiveRetryAfter) so time spent draining the response body is not
	// counted twice.
	var lastRetryAfterAt time.Time
	// preserved is the previous transient response with its drained body
	// re-buffered, kept so the retry loop can return it when the drain
	// consumes the remaining retry window: the adapter then sees the
	// upstream 429/5xx with its status, headers, and body instead of a
	// synthetic 502.
	var preserved *http.Response

	// effectiveRetryAfter returns the Retry-After wait to apply right now.
	// The delay-seconds form is relative to the response's arrival and
	// stays as recorded; the HTTP-date form is recomputed from the absolute
	// time because the remaining interval shrinks while the previous
	// response body drains.
	effectiveRetryAfter := func() time.Duration {
		if !lastRetryAfterAt.IsZero() {
			if d := time.Until(lastRetryAfterAt); d > 0 {
				return d
			}
			return 0
		}
		return lastRetryAfter
	}

	// closePreserved releases the preserved response when a newer one makes
	// it obsolete. Its body may still hold the open original stream (the
	// over-cap reassembly case), so it must be closed explicitly.
	closePreserved := func() {
		if preserved != nil {
			_ = preserved.Body.Close()
			preserved = nil
		}
	}

	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			wait := backoffForAttempt(t.baseBackoff, attempt)
			// Honor Retry-After from the previous 429 response when it
			// asks for a longer wait than the exponential schedule.
			if ra := effectiveRetryAfter(); ra > wait {
				wait = ra
			}
			// If the remaining deadline budget cannot accommodate the wait,
			// return the same error as the post-wait deadline check.
			// Without this, the proxy would enter the select and wait
			// the full duration before discovering the budget expired,
			// wasting time on a retry that can never be sent.
			if !deadline.IsZero() && time.Until(deadline) <= wait {
				t.logger.Warn("retry wait exceeds deadline, returning",
					"request_id", getOrCreateRequestID(req),
					"wait", wait.String(),
					"remaining", time.Until(deadline).String())
				if preserved != nil {
					// Draining the previous response consumed the retry
					// window: return it with its preserved body rather
					// than a synthetic 502.
					return preserved, nil
				}
				return nil, context.DeadlineExceeded
			}
			select {
			case <-time.After(wait):
			case <-req.Context().Done():
				closePreserved()
				return nil, req.Context().Err()
			}
			t.logger.Warn("retrying transient upstream error",
				"request_id", getOrCreateRequestID(req),
				"attempt", attempt,
				"of", t.maxAttempts,
				"wait", wait.String())
		}
		// Apply the remaining budget to this attempt so the total time
		// (all attempts plus waits) stays within the documented limit.
		// Without this, a retry that starts late in the budget could
		// still spend the full client timeout on a single upstream call.
		attemptReq := req
		var cancelAttempt context.CancelFunc
		if !deadline.IsZero() {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				// The budget expired during the wait or the previous
				// attempt's drain. When the drained response was
				// preserved, return it with its status, headers, and body
				// so the adapter sees the upstream 429/5xx instead of a
				// synthetic 502; otherwise return the error and the
				// reverse proxy synthesizes one.
				if preserved != nil {
					return preserved, nil
				}
				return nil, context.DeadlineExceeded
			}
			var attemptCtx context.Context
			// Use the absolute deadline rather than the sampled remaining
			// duration: a scheduling delay between sampling and this call
			// would otherwise re-extend the budget past the deadline.
			attemptCtx, cancelAttempt = context.WithDeadline(req.Context(), deadline)
			attemptReq = req.WithContext(attemptCtx)
		}

		if body != nil {
			if attemptReq == req {
				attemptReq = req.WithContext(req.Context())
			}
			attemptReq.Body = io.NopCloser(bytes.NewReader(body))
		}
		resp, err = t.inner.RoundTrip(attemptReq)
		// Do NOT cancel the attempt context here: RoundTrip returns when
		// response headers arrive, and the reverse proxy still needs the
		// context alive to read the response body (especially streamed
		// completions). Instead, wrap the body so the context is
		// cancelled when the caller closes the body. When the retry loop
		// drains a transient response, the drain closes the body which
		// cancels the context — the next attempt creates a fresh one.
		if cancelAttempt != nil {
			if err == nil && resp != nil && resp.Body != nil {
				resp.Body = &contextBodyCloser{
					ReadCloser: resp.Body,
					cancel:     cancelAttempt,
				}
			} else {
				// No body to wrap (error or nil body): cancel immediately.
				cancelAttempt()
			}
		}
		if err != nil || !isTransientUpstreamStatus(resp.StatusCode) {
			closePreserved()
			return resp, err
		}
		// Capture Retry-After before draining so the next wait can honor it.
		// The HTTP-date form is also kept as an absolute time so the wait
		// can be re-derived after the drain.
		lastRetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
		lastRetryAfterAt = parseRetryAfterTime(resp.Header.Get("Retry-After"))
		if lastRetryAfter > maxRetryAfterWait {
			// Upstream asks for a wait beyond what the proxy can honor —
			// return the response so the adapter can handle it.
			t.logger.Warn("upstream Retry-After exceeds proxy budget, returning response",
				"request_id", getOrCreateRequestID(req),
				"retry_after", lastRetryAfter.String(),
				"budget", maxRetryAfterWait.String())
			closePreserved()
			return resp, nil
		}
		if attempt >= t.maxAttempts {
			t.logger.Warn("transient upstream error persisted after all retries",
				"request_id", getOrCreateRequestID(req),
				"attempts", attempt+1,
				"status", resp.StatusCode)
			closePreserved()
			return resp, nil
		}
		// Check whether the next retry delay fits within the effective
		// deadline. The deadline is either the retryRoundTripper's own
		// totalBudget (derived from the model HTTP client's timeout, since
		// the sidecar server sets no request deadline) or the request
		// context's deadline when the caller set one. If the effective wait
		// (Retry-After or exponential backoff) would meet or exceed it,
		// return the upstream response with its headers so the adapter
		// sees the 429 instead of a context-cancellation error.
		nextWait := backoffForAttempt(t.baseBackoff, attempt+1)
		if ra := effectiveRetryAfter(); ra > nextWait {
			nextWait = ra
		}
		if !deadline.IsZero() {
			if remaining := time.Until(deadline); nextWait >= remaining {
				t.logger.Warn("retry delay exceeds time budget, returning response",
					"request_id", getOrCreateRequestID(req),
					"retry_delay", nextWait.String(),
					"remaining", remaining.String())
				closePreserved()
				return resp, nil
			}
		}
		// Drain the response body before retrying so the underlying
		// connection can be reused. The drained bytes are preserved —
		// bounded by the replay cap, with anything beyond reassembled from
		// the still-open stream — so that when the drain consumes the
		// remaining retry window, the original upstream response can be
		// returned to the adapter with its status, headers, and body
		// instead of a synthetic 502.
		closePreserved()
		if resp.Body != nil {
			limited := io.LimitReader(resp.Body, t.maxBodyBits+1)
			drained, drainErr := io.ReadAll(limited)
			if drainErr != nil {
				_ = resp.Body.Close()
				resp.Body = io.NopCloser(io.MultiReader(bytes.NewReader(drained), responseReadError{drainErr}))
				return resp, nil
			}
			if len(drained) > int(t.maxBodyBits) {
				// Exceeds the preserve cap: reassemble the buffered prefix
				// with the unread remainder. The original body stays open
				// (its connection is not reused), keeping the response
				// fully returnable.
				resp.Body = &bodyReadCloser{
					reader:   io.MultiReader(bytes.NewReader(drained), resp.Body),
					original: resp.Body,
				}
			} else {
				_ = resp.Body.Close()
				resp.Body = io.NopCloser(bytes.NewReader(drained))
			}
			preserved = resp
		}
	}
}

// isModelRefToken reports whether authHeader is a Bearer ref token.
func isModelRefToken(authHeader string) bool {
	if !strings.HasPrefix(authHeader, "Bearer ") {
		return false
	}
	return strings.HasSuffix(strings.TrimPrefix(authHeader, "Bearer "), modelRefSuffix)
}

// isExplicitHardcodedToken reports whether authHeader uses the adapter hardcoded-token prefix.
func isExplicitHardcodedToken(authHeader string) bool {
	if !strings.HasPrefix(authHeader, "Bearer ") {
		return false
	}
	return strings.HasPrefix(strings.TrimPrefix(authHeader, "Bearer "), modelExplicitTokenPrefix)
}

// extractExplicitHardcodedToken returns the credential after the "token:" prefix.
func extractExplicitHardcodedToken(authHeader string) string {
	if !isExplicitHardcodedToken(authHeader) {
		return ""
	}
	return strings.TrimPrefix(strings.TrimPrefix(authHeader, "Bearer "), modelExplicitTokenPrefix)
}

// loadSecretCache reads all files in mountPath into a map at proxy startup.
// The model secret mount is static for the pod's lifetime, so this avoids
// per-request file reads. Returns an empty map if mountPath is empty or unreadable.
func loadSecretCache(mountPath string, logger *slog.Logger) map[string]string {
	cache := make(map[string]string)
	if mountPath == "" {
		return cache
	}
	root, err := os.OpenRoot(mountPath)
	if err != nil {
		logger.Warn("model secret mount unreadable; credential resolution will fail for ref tokens", "path", mountPath, "error", err)
		return cache
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		logger.Warn("model secret mount unreadable; credential resolution will fail for ref tokens", "path", mountPath, "error", err)
		return cache
	}
	for _, e := range entries {
		// Skip directories and Kubernetes secret mount internals (..data, ..2024_... symlinks).
		if e.IsDir() || strings.HasPrefix(e.Name(), "..") || strings.Contains(e.Name(), string(filepath.Separator)) {
			continue
		}
		data, err := root.ReadFile(e.Name())
		if err != nil {
			logger.Warn("skipping unreadable secret file", "file", e.Name(), "error", err)
			continue
		}
		// Store all values including empty ones: _sa_token keys may legitimately be empty
		// (signals SA token injection), and we need to distinguish "key present, value
		// empty" from "key absent".
		cache[e.Name()] = strings.TrimSpace(string(data))
	}
	keys := make([]string, 0, len(cache))
	for k := range cache {
		keys = append(keys, k)
	}
	logger.Info("Loaded model secret cache", "path", mountPath, "keys", keys)
	return cache
}

// isCredentialKey reports whether key is a valid credential ref key.
// Only "api-key", *_api-key, and *_sa_token keys may appear as Bearer ref tokens.
// _url and other keys are not credentials and must not be forwarded as tokens.
func isCredentialKey(key string) bool {
	return key == modelSingleAPIKey ||
		strings.HasSuffix(key, modelAPIKeySuffix) ||
		strings.HasSuffix(key, modelSATokenSuffix)
}

// resolveModelCredential resolves a Bearer ref token to a (upstream URL, credential) pair
// using the pre-loaded in-memory secret cache.
//
// Key derivation:
//   - "*_api-key:ref" → credential must be non-empty; upstream URL from *_url.
//   - "*_sa_token:ref" → when secret value is empty, the SA token from saTokenPath is injected
//     instead (KFP path); upstream URL from *_url.
//   - "api-key:ref"   → single-model shorthand; always uses defaultTarget.
//
// Any other key suffix (e.g. *_url) is rejected with an error — non-credential
// keys must not be forwarded as bearer tokens.
func resolveModelCredential(logger *slog.Logger, authHeader string, secretCache map[string]string, defaultTarget *url.URL, saTokenPath string) (*url.URL, string, error) {
	token := strings.TrimPrefix(authHeader, "Bearer ")
	key := strings.TrimSuffix(token, modelRefSuffix)

	if key == "" || strings.ContainsAny(key, "/\\") {
		return nil, "", fmt.Errorf("model ref token has invalid key %q", key)
	}

	// Reject non-credential key suffixes early — _url and any unknown suffixes
	// must not be resolved as bearer tokens.
	if !isCredentialKey(key) {
		return nil, "", fmt.Errorf("ref key %q is not a credential key (must be api-key, *_api-key, or *_sa_token)", key)
	}

	secretValue, ok := secretCache[key]
	if !ok {
		logger.Error("model credential not found in cache", "key", key)
		return nil, "", fmt.Errorf("credential not found for key %q", key)
	}

	var realToken string
	switch {
	case strings.HasSuffix(key, modelSATokenSuffix):
		// _sa_token keys: empty value means inject the pod SA token from saTokenPath.
		if secretValue != "" {
			realToken = secretValue
		} else {
			realToken = resolveEvalHubOrMLflowToken(logger, AuthTokenInput{
				TargetEndpoint: "model-sa",
				AuthTokenPath:  saTokenPath,
			})
			if realToken == "" {
				return nil, "", fmt.Errorf("_sa_token credential for key %q is empty and SA token is unavailable", key)
			}
			logger.Info("Injected SA token for _sa_token credential", "key", key)
		}
	default:
		// With no default target, an empty role key selects an unauthenticated endpoint.
		if secretValue == "" && (defaultTarget != nil || !strings.HasSuffix(key, modelAPIKeySuffix)) {
			return nil, "", fmt.Errorf("credential for key %q is empty", key)
		}
		realToken = secretValue
	}

	target := resolveUpstreamURL(logger, key, secretCache, defaultTarget)
	if target == nil {
		return nil, "", fmt.Errorf("no valid upstream URL for credential key %q", key)
	}
	logger.Info("Resolved model ref token", "key", key, "target_host", target.Host)
	return target, realToken, nil
}

// resolveUpstreamURL returns the upstream URL for a secret key by stripping the credential
// suffix (_api-key or _sa_token) and looking up <prefix>_url in the cache.
// Falls back to defaultTarget when no URL entry exists or the entry is invalid.
func resolveUpstreamURL(logger *slog.Logger, key string, secretCache map[string]string, defaultTarget *url.URL) *url.URL {
	var prefix string
	switch {
	case strings.HasSuffix(key, modelAPIKeySuffix):
		prefix = strings.TrimSuffix(key, modelAPIKeySuffix)
	case strings.HasSuffix(key, modelSATokenSuffix):
		prefix = strings.TrimSuffix(key, modelSATokenSuffix)
	default:
		return defaultTarget
	}

	urlKey := prefix + modelURLSuffix
	rawURL, exists := secretCache[urlKey]
	if !exists || rawURL == "" {
		return defaultTarget
	}
	parsed, err := url.Parse(strings.TrimSuffix(rawURL, "/"))
	var invalidReason string
	switch {
	case err != nil:
		invalidReason = "could not parse URL"
	case !parsed.IsAbs() || parsed.Host == "":
		invalidReason = "expected an absolute URL with a host"
	case defaultTarget == nil && parsed.Scheme != "http" && parsed.Scheme != "https":
		invalidReason = "expected HTTP or HTTPS"
	}
	if invalidReason != "" {
		logger.Warn("Ignoring invalid role endpoint",
			"reason", invalidReason, "fallback_to_default", defaultTarget != nil)
		return defaultTarget
	}
	return parsed
}
