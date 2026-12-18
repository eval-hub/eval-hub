package handlers

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/eval_runtime_sidecar/proxy"
)

// newModelProxy forwards model requests to an explicit primary endpoint or to
// role endpoints selected by references from the mounted Secret.
func newModelProxy(config *config.Config, logger *slog.Logger) (http.Handler, error) {
	if config == nil || config.Sidecar == nil || config.Sidecar.Model == nil {
		return nil, nil
	}
	mc := config.Sidecar.Model
	targetURL := strings.TrimSpace(mc.URL)
	secretMountPath := strings.TrimSpace(mc.AuthSecretMountPath)
	if targetURL == "" && secretMountPath == "" {
		return nil, nil
	}

	modelHTTPClient, err := proxy.NewModelHTTPClient(config, config.IsOTELEnabled(), logger)
	if err != nil {
		logger.Error("failed to create model HTTP client", "error", err)
		return nil, fmt.Errorf("failed to create model HTTP client: %w", err)
	}

	var target *url.URL
	if targetURL != "" {
		target, err = url.Parse(strings.TrimSuffix(targetURL, "/"))
		if err != nil {
			return nil, fmt.Errorf("invalid model url %q: %w", targetURL, err)
		}
	}

	// Retry configuration: each field defaults independently when nil.
	// An explicit retry_max_attempts: 0 disables retry. The backoff is
	// validated before conversion so a value whose seconds→Duration
	// conversion would overflow time.Duration is rejected instead of
	// wrapping negative and being misread as an immediate retry.
	retryMaxAttempts, retryBackoff, err := mc.ModelRetrySettings()
	if err != nil {
		return nil, fmt.Errorf("invalid sidecar model retry config: %w", err)
	}

	rp := proxy.NewModelReverseProxy(target, modelHTTPClient, logger, secretMountPath, ServiceAccountAuthFileDefault,
		retryMaxAttempts, retryBackoff)
	logger.Info("Model proxy enabled",
		"url", targetURL,
		"retry_max_attempts", retryMaxAttempts,
		"retry_backoff", retryBackoff.String())

	var handler http.Handler = rp
	if mc.UseDefaultAPIKey {
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") == "" {
				r = r.Clone(r.Context())
				r.Header.Set("Authorization", "Bearer api-key:ref")
			}
			rp.ServeHTTP(w, r)
		})
	}
	if retryMaxAttempts > 0 && modelHTTPClient.Timeout > 0 {
		// Set a server-side read deadline before the retry transport
		// starts buffering the request body. Go's HTTP/1 server body
		// holds a mutex while reading, so the transport's timeout path
		// cannot unblock a stalled upload by closing the body — Close
		// waits for the same mutex. The deadline makes the blocked read
		// return at the budget (the same value bounds the retry loop),
		// releasing the mutex so the timeout branch can proceed.
		inner := handler
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Bodyless requests, including normal WebSocket handshakes,
			// have no upload to unblock and are bounded by the model transport.
			if r.Body != nil && r.Body != http.NoBody {
				_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(modelHTTPClient.Timeout))
			}
			inner.ServeHTTP(w, r)
		})
	}
	return handler, nil
}

// newLocalModelProxy creates a reverse proxy for local mode that routes /model/<job-id>/<path>
// requests to per-job upstream model URLs using a TTL cache of sidecar-job-info.json files.
// A background sweep goroutine is started and will exit when ctx is cancelled.
func newLocalModelProxy(ctx context.Context, localCfg *config.LocalConfig, logger *slog.Logger) http.Handler {
	ttl := proxy.DefaultJobCacheTTL
	sweepInterval := proxy.DefaultJobCacheSweepInterval
	if localCfg != nil {
		if localCfg.JobCacheEntryTTL.Duration > 0 {
			ttl = localCfg.JobCacheEntryTTL.Duration
		}
		if localCfg.JobCacheSweepInterval.Duration > 0 {
			sweepInterval = localCfg.JobCacheSweepInterval.Duration
		}
	}

	cache := proxy.NewJobInfoCache("", ttl, logger)
	cache.StartSweep(ctx, sweepInterval)
	logger.Info("Job cache sweep started", "sweep_interval", sweepInterval, "entry_ttl", ttl)
	return proxy.NewLocalModelReverseProxy(cache, logger)
}
