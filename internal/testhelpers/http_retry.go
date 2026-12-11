package testhelpers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultRetryMaxRetries = 3
	DefaultRetryDelay      = 500 * time.Millisecond
	// Clamp exponential backoff so a misconfigured FVT_MAX_RETRIES (e.g. 30)
	// cannot produce year-long sleeps: 1<<29 * 500ms ≈ 8.5 years. The proxy
	// blip we retry is sub-second; capping at 10s is more than enough.
	maxRetryMaxRetriesCap = 10
	maxRetryBackoffCap    = 10 * time.Second
)

// IsIdempotentMethod reports whether method is safe to retry on transient
// transport/5xx failures. Only idempotent methods are retried so POST
// /jobs is not duplicated if the request reached the server but the
// response was lost. DELETE ?hard_delete=true is the canonical case from
// the CI proxy timeout.
func IsIdempotentMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodDelete, http.MethodPut, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// IsRetryableTransportError reports whether err from http.Client.Do is
// worth retrying. Context cancellation is not retryable — it signals
// intentional shutdown, not a proxy blip. A deadline error is terminal
// only when the request context itself is done; if reqCtx is still
// active the deadline came from the http.Client's own Timeout, which is
// transient and may be retried. A nil reqCtx treats deadline errors as
// terminal.
func IsRetryableTransportError(err error, reqCtx context.Context) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		if reqCtx == nil || reqCtx.Err() != nil {
			return false
		}
		return true
	}
	return true
}

// RetryConfigFromEnv returns maxRetries/delay from FVT_MAX_RETRIES and
// FVT_RETRY_DELAY, falling back to defaults. This is the single place
// CI can tune the proxy retry without a rebuild. maxRetries is clamped to
// maxRetryMaxRetriesCap so a typo (e.g. 30) cannot produce year-long
// exponential backoffs.
func RetryConfigFromEnv(defaultMax int, defaultDelay time.Duration) (int, time.Duration) {
	maxRetries := defaultMax
	if v := strings.TrimSpace(os.Getenv("FVT_MAX_RETRIES")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			if n > maxRetryMaxRetriesCap {
				n = maxRetryMaxRetriesCap
			}
			maxRetries = n
		}
	}
	// Clamp the default as well, in case callers pass a large constant.
	if maxRetries > maxRetryMaxRetriesCap {
		maxRetries = maxRetryMaxRetriesCap
	}
	retryDelay := defaultDelay
	if v := strings.TrimSpace(os.Getenv("FVT_RETRY_DELAY")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			retryDelay = d
		}
	}
	return maxRetries, retryDelay
}

// retryBackoff returns exponential backoff for attempt (1-indexed retry)
// with exponent clamped so 1<<exp never overflows and total delay is
// capped at maxRetryBackoffCap. The multiplication is guarded by
// comparing the base delay against the cap first so a huge configured
// delay cannot overflow time.Duration before the cap is applied.
func retryBackoff(attempt int, baseDelay time.Duration) time.Duration {
	if baseDelay <= 0 {
		return 0
	}
	exp := attempt - 1
	// 2^10 = 1024, enough headroom before 10s cap; beyond that cap anyway.
	if exp > 10 {
		exp = 10
	}
	if exp < 0 {
		exp = 0
	}
	// Check before multiplying: baseDelay*(1<<exp) can overflow time.Duration.
	// At or above the cap the result is the cap either way.
	if baseDelay >= maxRetryBackoffCap>>exp {
		return maxRetryBackoffCap
	}
	backoff := baseDelay * time.Duration(1<<exp)
	// Overflow yields negative duration; cap both overflow and huge values.
	if backoff < 0 || backoff > maxRetryBackoffCap {
		backoff = maxRetryBackoffCap
	}
	return backoff
}

// FVTRetryConfig is a convenience for the FVT test suite.
func FVTRetryConfig() (int, time.Duration) {
	return RetryConfigFromEnv(DefaultRetryMaxRetries, DefaultRetryDelay)
}

// DoWithRetry executes client.Do via reqFactory with retries on transient
// transport errors and, optionally, on 5xx. reqFactory is called per
// attempt so a request with a body can be replayed (bytes.NewReader).
//
// Every retry is clearly logged via logWarn (transport error, 5xx) with
// method, URL, error/status, attempt m/n and backoff. When a retry
// finishes with a non-retryable final status (2xx or an accepted non-2xx
// such as 404), a neutral completion line including the final HTTP status
// is logged via logInfo — it is not reported as success. If
// logWarn/logInfo are nil, logging is skipped.
// shouldRetryStatus, when non-nil, decides if an HTTP status should be
// retried (e.g. c>=500). Only logWarn/logInfo are used for visibility in
// Jenkins/console/JUnit — no retry is silent.
func DoWithRetry(
	client *http.Client,
	reqFactory func() (*http.Request, error),
	maxRetries int,
	retryDelay time.Duration,
	shouldRetryStatus func(int) bool,
	logWarn func(string, ...any),
	logInfo func(string, ...any),
) (*http.Response, error) {
	var lastErr error
	var lastMethod, lastURL string
	var lastCtx context.Context
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			backoff := retryBackoff(attempt, retryDelay)
			if logWarn != nil {
				logWarn("WARN: retrying %s %s after %v (attempt %d/%d, backoff %v)\n", lastMethod, lastURL, lastErr, attempt+1, maxRetries+1, backoff)
			}
			if lastCtx == nil {
				lastCtx = context.Background()
			}
			select {
			case <-lastCtx.Done():
				return nil, lastCtx.Err()
			case <-time.After(backoff):
			}
		}
		req, err := reqFactory()
		if err != nil {
			return nil, err
		}
		lastMethod = req.Method
		lastURL = req.URL.String()
		lastCtx = req.Context()

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			if !IsRetryableTransportError(err, req.Context()) || attempt == maxRetries {
				if logWarn != nil && attempt == maxRetries && maxRetries > 0 {
					logWarn("FAIL: %s %s exhausted retries after transport error: %v\n", lastMethod, lastURL, err)
				}
				return nil, err
			}
			if logWarn != nil {
				logWarn("WARN: transient transport error on %s %s: %v (attempt %d/%d) — will retry\n", lastMethod, lastURL, err, attempt+1, maxRetries+1)
			}
			continue
		}

		if shouldRetryStatus != nil && shouldRetryStatus(resp.StatusCode) && attempt < maxRetries {
			// Close without draining: a stalled response body could block
			// Read indefinitely and consume the shared retry budget. The
			// connection is abandoned instead of reused.
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("server error HTTP %d", resp.StatusCode)
			if logWarn != nil {
				logWarn("WARN: transient HTTP %d on %s %s (attempt %d/%d) — will retry\n", resp.StatusCode, lastMethod, lastURL, attempt+1, maxRetries+1)
			}
			continue
		}

		if attempt > 0 && logInfo != nil && (resp == nil || shouldRetryStatus == nil || !shouldRetryStatus(resp.StatusCode)) {
			logInfo("INFO: %s %s completed with HTTP %d after %d retry(ies)\n", lastMethod, lastURL, resp.StatusCode, attempt)
		}
		return resp, nil
	}
	return nil, fmt.Errorf("exhausted retries")
}
