package proxy

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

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

// NewModelReverseProxy returns an httputil.ReverseProxy that performs model credential injection.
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
// Resolved credentials are forwarded to HTTP and HTTPS upstreams, including
// in-cluster HTTP endpoints that require authentication. Failed resolution
// returns HTTP 400 without forwarding.
func NewModelReverseProxy(defaultTarget *url.URL, client *http.Client, logger *slog.Logger, secretMountPath, saTokenPath string) *httputil.ReverseProxy {
	secretCache := loadSecretCache(secretMountPath, logger)

	rp := &httputil.ReverseProxy{
		Transport: &modelRoundTripper{
			client: client,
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
	client *http.Client
	logger *slog.Logger
}

func (t *modelRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if errMsg := req.Header.Get(xModelAuthError); errMsg != "" {
		req.Header.Del(xModelAuthError)
		t.logger.Error("model credential resolution failed, returning 400",
			"request_id", getOrCreateRequestID(req), "error", errMsg)
		return newSyntheticResponse(req, http.StatusBadRequest, strings.NewReader(errMsg+"\n")), nil
	}
	return doModelProxyRequest(t.client, req)
}

// doModelProxyRequest forwards requests for both the per-job and local model proxies.
func doModelProxyRequest(client *http.Client, req *http.Request) (*http.Response, error) {
	// ReverseProxy validates the Connection token before forwarding Upgrade.
	// Keep the exact protocol match: ReverseProxy compares the full Upgrade
	// value, and Go's transport forces HTTP/1.1 only for an exact WebSocket match.
	if client.Timeout <= 0 || !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") {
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
