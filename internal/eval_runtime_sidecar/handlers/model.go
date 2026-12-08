package handlers

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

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
	retryMaxAttempts := mc.RetryMaxAttemptsValue()
	retryBackoff, err := mc.RetryBackoffDuration()
	if err != nil {
		return nil, fmt.Errorf("invalid sidecar model retry config: %w", err)
	}

	rp := proxy.NewModelReverseProxy(target, modelHTTPClient, logger, secretMountPath, ServiceAccountAuthFileDefault,
		retryMaxAttempts, retryBackoff)
	logger.Info("Model proxy enabled",
		"url", targetURL,
		"retry_max_attempts", retryMaxAttempts,
		"retry_backoff", retryBackoff.String())
	if !mc.UseDefaultAPIKey {
		return rp, nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			r = r.Clone(r.Context())
			r.Header.Set("Authorization", "Bearer api-key:ref")
		}
		rp.ServeHTTP(w, r)
	}), nil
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
