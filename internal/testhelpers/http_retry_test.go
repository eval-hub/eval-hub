package testhelpers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestIsIdempotentMethod(t *testing.T) {
	tests := []struct {
		method string
		want   bool
	}{
		{http.MethodGet, true},
		{http.MethodDelete, true},
		{http.MethodPut, true},
		{http.MethodHead, true},
		{http.MethodOptions, true},
		{http.MethodPost, false},
		{http.MethodPatch, false},
		{"CONNECT", false},
		{"TRACE", false},
		{"", false},
		{"get", false},
		{"POST", false},
	}
	for _, tc := range tests {
		if got := IsIdempotentMethod(tc.method); got != tc.want {
			t.Errorf("IsIdempotentMethod(%q)=%v, want %v", tc.method, got, tc.want)
		}
	}
}

func TestIsRetryableTransportError(t *testing.T) {
	active := context.Background()
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	expiredCtx, expire := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer expire()

	if IsRetryableTransportError(nil, active) {
		t.Fatal("nil error should not be retryable")
	}
	if IsRetryableTransportError(context.Canceled, active) {
		t.Fatal("context.Canceled should not be retryable")
	}
	if IsRetryableTransportError(context.Canceled, nil) {
		t.Fatal("context.Canceled with nil request context should not be retryable")
	}
	if IsRetryableTransportError(context.DeadlineExceeded, canceledCtx) {
		t.Fatal("deadline with canceled request context should not be retryable")
	}
	if IsRetryableTransportError(context.DeadlineExceeded, expiredCtx) {
		t.Fatal("deadline with expired request context should not be retryable")
	}
	if IsRetryableTransportError(context.DeadlineExceeded, nil) {
		t.Fatal("deadline with nil request context should not be retryable")
	}
	if !IsRetryableTransportError(context.DeadlineExceeded, active) {
		t.Fatal("client-timeout deadline with active request context should be retryable")
	}
	if IsRetryableTransportError(fmt.Errorf("wrap: %w", context.Canceled), active) {
		t.Fatal("wrapped context.Canceled should not be retryable")
	}
	if IsRetryableTransportError(fmt.Errorf("wrap: %w", context.DeadlineExceeded), canceledCtx) {
		t.Fatal("wrapped deadline with canceled request context should not be retryable")
	}
	if !IsRetryableTransportError(fmt.Errorf("wrap: %w", context.DeadlineExceeded), active) {
		t.Fatal("wrapped client-timeout deadline with active request context should be retryable")
	}
	if !IsRetryableTransportError(fmt.Errorf("proxy timeout"), active) {
		t.Fatal("generic error should be retryable")
	}
	if !IsRetryableTransportError(errors.New("dial tcp 10.4.209.37:3128: i/o timeout"), active) {
		t.Fatal("proxy i/o timeout should be retryable")
	}
}
func TestRetryConfigFromEnv(t *testing.T) {
	cases := []struct {
		name         string
		envRetries   *string
		envDelay     *string
		defaultMax   int
		defaultDelay time.Duration
		wantMax      int
		wantDelay    time.Duration
	}{
		{
			name:         "defaults when env unset",
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      3,
			wantDelay:    500 * time.Millisecond,
		},
		{
			name:         "valid retries",
			envRetries:   strPtr("5"),
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      5,
			wantDelay:    500 * time.Millisecond,
		},
		{
			name:         "retries trimmed whitespace",
			envRetries:   strPtr("  2  "),
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      2,
			wantDelay:    500 * time.Millisecond,
		},
		{
			name:         "invalid retries keeps default",
			envRetries:   strPtr("abc"),
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      3,
			wantDelay:    500 * time.Millisecond,
		},
		{
			name:         "negative retries keeps default",
			envRetries:   strPtr("-1"),
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      3,
			wantDelay:    500 * time.Millisecond,
		},
		{
			name:         "zero retries allowed",
			envRetries:   strPtr("0"),
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      0,
			wantDelay:    500 * time.Millisecond,
		},
		{
			name:         "retries clamped to cap",
			envRetries:   strPtr("20"),
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      10,
			wantDelay:    500 * time.Millisecond,
		},
		{
			name:         "default clamped when large",
			defaultMax:   20,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      10,
			wantDelay:    500 * time.Millisecond,
		},
		{
			name:         "env overrides even when default clamped",
			envRetries:   strPtr("2"),
			defaultMax:   20,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      2,
			wantDelay:    500 * time.Millisecond,
		},
		{
			name:         "empty retries after trim keeps default",
			envRetries:   strPtr("   "),
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      3,
			wantDelay:    500 * time.Millisecond,
		},
		{
			name:         "valid delay",
			envDelay:     strPtr("100ms"),
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      3,
			wantDelay:    100 * time.Millisecond,
		},
		{
			name:         "delay trimmed",
			envDelay:     strPtr("  200ms  "),
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      3,
			wantDelay:    200 * time.Millisecond,
		},
		{
			name:         "invalid delay keeps default",
			envDelay:     strPtr("abc"),
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      3,
			wantDelay:    500 * time.Millisecond,
		},
		{
			name:         "negative delay keeps default",
			envDelay:     strPtr("-1s"),
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      3,
			wantDelay:    500 * time.Millisecond,
		},
		{
			name:         "zero delay allowed",
			envDelay:     strPtr("0s"),
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      3,
			wantDelay:    0,
		},
		{
			name:         "both set",
			envRetries:   strPtr("4"),
			envDelay:     strPtr("10ms"),
			defaultMax:   3,
			defaultDelay: 500 * time.Millisecond,
			wantMax:      4,
			wantDelay:    10 * time.Millisecond,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.envRetries != nil {
				t.Setenv("FVT_MAX_RETRIES", *tc.envRetries)
			} else {
				t.Setenv("FVT_MAX_RETRIES", "")
			}
			if tc.envDelay != nil {
				t.Setenv("FVT_RETRY_DELAY", *tc.envDelay)
			} else {
				t.Setenv("FVT_RETRY_DELAY", "")
			}
			gotMax, gotDelay := RetryConfigFromEnv(tc.defaultMax, tc.defaultDelay)
			if gotMax != tc.wantMax {
				t.Fatalf("maxRetries=%d want %d", gotMax, tc.wantMax)
			}
			if gotDelay != tc.wantDelay {
				t.Fatalf("delay=%v want %v", gotDelay, tc.wantDelay)
			}
		})
	}
}

func TestFVTRetryConfig(t *testing.T) {
	t.Setenv("FVT_MAX_RETRIES", "")
	t.Setenv("FVT_RETRY_DELAY", "")
	max, delay := FVTRetryConfig()
	if max != DefaultRetryMaxRetries {
		t.Fatalf("FVTRetryConfig max=%d want %d", max, DefaultRetryMaxRetries)
	}
	if delay != DefaultRetryDelay {
		t.Fatalf("FVTRetryConfig delay=%v want %v", delay, DefaultRetryDelay)
	}
	t.Setenv("FVT_MAX_RETRIES", "2")
	t.Setenv("FVT_RETRY_DELAY", "5ms")
	max, delay = FVTRetryConfig()
	if max != 2 || delay != 5*time.Millisecond {
		t.Fatalf("FVTRetryConfig env override max=%d delay=%v want 2 5ms", max, delay)
	}
}

func TestRetryBackoff(t *testing.T) {
	if got := retryBackoff(1, 0); got != 0 {
		t.Fatalf("retryBackoff zero base got %v want 0", got)
	}
	if got := retryBackoff(1, -1*time.Millisecond); got != 0 {
		t.Fatalf("retryBackoff negative base got %v want 0", got)
	}
	if got := retryBackoff(1, 100*time.Millisecond); got != 100*time.Millisecond {
		t.Fatalf("attempt 1 got %v want 100ms", got)
	}
	if got := retryBackoff(2, 100*time.Millisecond); got != 200*time.Millisecond {
		t.Fatalf("attempt 2 got %v want 200ms", got)
	}
	if got := retryBackoff(3, 100*time.Millisecond); got != 400*time.Millisecond {
		t.Fatalf("attempt 3 got %v want 400ms", got)
	}
	if got := retryBackoff(0, 100*time.Millisecond); got != 100*time.Millisecond {
		t.Fatalf("attempt 0 clamped got %v want 100ms", got)
	}
	if got := retryBackoff(-5, 100*time.Millisecond); got != 100*time.Millisecond {
		t.Fatalf("attempt -5 clamped got %v want 100ms", got)
	}
	if got := retryBackoff(11, 100*time.Millisecond); got != 10*time.Second {
		t.Fatalf("attempt 11 capped got %v want 10s", got)
	}
	if got := retryBackoff(100, 100*time.Millisecond); got != 10*time.Second {
		t.Fatalf("large attempt capped got %v want 10s", got)
	}
	if got := retryBackoff(1, 20*time.Second); got != 10*time.Second {
		t.Fatalf("large base capped got %v want 10s", got)
	}
	if got := retryBackoff(2, time.Duration(math.MaxInt64)); got != 10*time.Second {
		t.Fatalf("overflow capped got %v want 10s", got)
	}
	if got := retryBackoff(2, time.Duration(math.MaxInt64/2)); got != 10*time.Second {
		t.Fatalf("overflow large base capped got %v want 10s", got)
	}
}

type mockTransport struct {
	calls     int
	responses []*http.Response
	errs      []error
	bodies    []string
}

func (m *mockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	idx := m.calls
	m.calls++
	if req.Body != nil {
		b, _ := io.ReadAll(req.Body)
		_ = req.Body.Close()
		m.bodies = append(m.bodies, string(b))
		req.Body = io.NopCloser(bytes.NewReader(b))
	} else {
		m.bodies = append(m.bodies, "")
	}
	var err error
	var resp *http.Response
	if idx < len(m.errs) {
		err = m.errs[idx]
	}
	if idx < len(m.responses) {
		resp = m.responses[idx]
	}
	if err != nil {
		return nil, err
	}
	if resp != nil {
		return resp, nil
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader("ok")),
		Header:     make(http.Header),
	}, nil
}

func mustParseURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

func newTestRequest(method, urlStr string, body string, ctx context.Context) *http.Request {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, urlStr, r)
	if err != nil {
		panic(err)
	}
	return req
}

func strPtr(s string) *string { return &s }

var _ = mustParseURL
var _ = bytes.NewReader

func TestDoWithRetrySuccessFirstTry(t *testing.T) {
	mt := &mockTransport{
		responses: []*http.Response{
			{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)},
		},
	}
	client := &http.Client{Transport: mt}
	var warns, infos []string
	logWarn := func(f string, a ...any) { warns = append(warns, fmt.Sprintf(f, a...)) }
	logInfo := func(f string, a ...any) { infos = append(infos, fmt.Sprintf(f, a...)) }
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	resp, err := DoWithRetry(client, reqFactory, 3, 10*time.Millisecond, func(c int) bool { return c >= 500 }, logWarn, logInfo)
	if err != nil {
		t.Fatalf("DoWithRetry err=%v", err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}
	_ = resp.Body.Close()
	if len(warns) != 0 {
		t.Fatalf("warns=%v want empty on first try success", warns)
	}
	if len(infos) != 0 {
		t.Fatalf("infos=%v want empty on first try success", infos)
	}
	if mt.calls != 1 {
		t.Fatalf("calls=%d want 1", mt.calls)
	}
}

func TestDoWithRetryTransportRetrySuccess(t *testing.T) {
	mt := &mockTransport{
		errs: []error{fmt.Errorf("proxy timeout"), nil},
		responses: []*http.Response{
			nil,
			{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)},
		},
	}
	client := &http.Client{Transport: mt}
	var warns, infos []string
	logWarn := func(f string, a ...any) { warns = append(warns, fmt.Sprintf(f, a...)) }
	logInfo := func(f string, a ...any) { infos = append(infos, fmt.Sprintf(f, a...)) }
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodDelete, "http://example.com/jobs/123?hard_delete=true", "", context.Background()), nil
	}
	resp, err := DoWithRetry(client, reqFactory, 3, 1*time.Millisecond, func(c int) bool { return c >= 500 }, logWarn, logInfo)
	if err != nil {
		t.Fatalf("DoWithRetry err=%v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}
	if mt.calls != 2 {
		t.Fatalf("calls=%d want 2", mt.calls)
	}
	joinedWarns := strings.Join(warns, "\n")
	if !strings.Contains(joinedWarns, "transient transport error") {
		t.Fatalf("warns missing transient transport error: %v", warns)
	}
	if !strings.Contains(joinedWarns, "retrying") {
		t.Fatalf("warns missing retrying: %v", warns)
	}
	if len(infos) != 1 {
		t.Fatalf("infos=%v want 1 completion log", infos)
	}
	if !strings.Contains(infos[0], "completed with HTTP 200") || !strings.Contains(infos[0], "after 1 retry") {
		t.Fatalf("infos=%v want neutral completion log with final status", infos)
	}
}

func TestDoWithRetryTransportNonRetryable(t *testing.T) {
	mt := &mockTransport{
		errs: []error{context.Canceled},
	}
	client := &http.Client{Transport: mt}
	var warns []string
	logWarn := func(f string, a ...any) { warns = append(warns, fmt.Sprintf(f, a...)) }
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	_, err := DoWithRetry(client, reqFactory, 3, 1*time.Millisecond, func(c int) bool { return c >= 500 }, logWarn, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v want context.Canceled", err)
	}
	if mt.calls != 1 {
		t.Fatalf("calls=%d want 1 (no retry on non-retryable)", mt.calls)
	}
	for _, w := range warns {
		if strings.Contains(w, "FAIL") {
			t.Fatalf("unexpected FAIL log for non-retryable early return: %v", warns)
		}
	}
}

func TestDoWithRetryTransportExhausted(t *testing.T) {
	mt := &mockTransport{
		errs: []error{fmt.Errorf("proxy timeout"), fmt.Errorf("proxy timeout"), fmt.Errorf("proxy timeout")},
	}
	client := &http.Client{Transport: mt}
	var warns []string
	logWarn := func(f string, a ...any) { warns = append(warns, fmt.Sprintf(f, a...)) }
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	_, err := DoWithRetry(client, reqFactory, 2, 1*time.Millisecond, func(c int) bool { return c >= 500 }, logWarn, nil)
	if err == nil {
		t.Fatal("expected error after exhausted retries")
	}
	if mt.calls != 3 {
		t.Fatalf("calls=%d want 3 (maxRetries=2 => 3 attempts)", mt.calls)
	}
	joined := strings.Join(warns, "\n")
	if !strings.Contains(joined, "FAIL") {
		t.Fatalf("expected FAIL log on exhausted retries, got %v", warns)
	}
}

func TestDoWithRetryTransportMaxRetriesZero(t *testing.T) {
	mt := &mockTransport{
		errs: []error{fmt.Errorf("proxy timeout")},
	}
	client := &http.Client{Transport: mt}
	var warns []string
	logWarn := func(f string, a ...any) { warns = append(warns, fmt.Sprintf(f, a...)) }
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	_, err := DoWithRetry(client, reqFactory, 0, 1*time.Millisecond, func(c int) bool { return c >= 500 }, logWarn, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if mt.calls != 1 {
		t.Fatalf("calls=%d want 1", mt.calls)
	}
	for _, w := range warns {
		if strings.Contains(w, "FAIL") {
			t.Fatalf("unexpected FAIL for maxRetries 0: %v", warns)
		}
	}
}

func TestDoWithRetryNilLoggers(t *testing.T) {
	mt := &mockTransport{
		errs: []error{fmt.Errorf("proxy timeout"), nil},
		responses: []*http.Response{
			nil,
			{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)},
		},
	}
	client := &http.Client{Transport: mt}
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	resp, err := DoWithRetry(client, reqFactory, 1, 1*time.Millisecond, func(c int) bool { return c >= 500 }, nil, nil)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	_ = resp.Body.Close()
	if mt.calls != 2 {
		t.Fatalf("calls=%d want 2", mt.calls)
	}
}
func TestDoWithRetryStatusRetrySuccess(t *testing.T) {
	mt := &mockTransport{
		responses: []*http.Response{
			{StatusCode: 500, Body: io.NopCloser(strings.NewReader("err")), Header: make(http.Header)},
			{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)},
		},
	}
	client := &http.Client{Transport: mt}
	var warns, infos []string
	logWarn := func(f string, a ...any) { warns = append(warns, fmt.Sprintf(f, a...)) }
	logInfo := func(f string, a ...any) { infos = append(infos, fmt.Sprintf(f, a...)) }
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	resp, err := DoWithRetry(client, reqFactory, 3, 1*time.Millisecond, func(c int) bool { return c >= 500 }, logWarn, logInfo)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}
	if mt.calls != 2 {
		t.Fatalf("calls=%d want 2", mt.calls)
	}
	if !strings.Contains(strings.Join(warns, "\n"), "transient HTTP 500") {
		t.Fatalf("warns missing 500 retry: %v", warns)
	}
	if !strings.Contains(strings.Join(warns, "\n"), "retrying") {
		t.Fatalf("warns missing retrying: %v", warns)
	}
	if len(infos) != 1 {
		t.Fatalf("infos=%v want 1 success log", infos)
	}
}

func TestDoWithRetryStatusNoRetryWhenNil(t *testing.T) {
	mt := &mockTransport{
		responses: []*http.Response{
			{StatusCode: 500, Body: io.NopCloser(strings.NewReader("err")), Header: make(http.Header)},
		},
	}
	client := &http.Client{Transport: mt}
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	resp, err := DoWithRetry(client, reqFactory, 3, 1*time.Millisecond, nil, nil, nil)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 500 {
		t.Fatalf("status=%d want 500 (no retry when shouldRetry nil)", resp.StatusCode)
	}
	if mt.calls != 1 {
		t.Fatalf("calls=%d want 1", mt.calls)
	}
}

func TestDoWithRetryStatusNoRetryWhenFalse(t *testing.T) {
	mt := &mockTransport{
		responses: []*http.Response{
			{StatusCode: 500, Body: io.NopCloser(strings.NewReader("err")), Header: make(http.Header)},
		},
	}
	client := &http.Client{Transport: mt}
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	resp, err := DoWithRetry(client, reqFactory, 3, 1*time.Millisecond, func(c int) bool { return false }, nil, nil)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 500 {
		t.Fatalf("status=%d want 500", resp.StatusCode)
	}
	if mt.calls != 1 {
		t.Fatalf("calls=%d want 1", mt.calls)
	}
}

func TestDoWithRetryStatusNotRetriedOnLastAttempt(t *testing.T) {
	mt := &mockTransport{
		responses: []*http.Response{
			{StatusCode: 500, Body: io.NopCloser(strings.NewReader("err1")), Header: make(http.Header)},
			{StatusCode: 500, Body: io.NopCloser(strings.NewReader("err2")), Header: make(http.Header)},
		},
	}
	client := &http.Client{Transport: mt}
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	resp, err := DoWithRetry(client, reqFactory, 1, 1*time.Millisecond, func(c int) bool { return c >= 500 }, nil, nil)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 500 {
		t.Fatalf("status=%d want 500 on last attempt", resp.StatusCode)
	}
	if mt.calls != 2 {
		t.Fatalf("calls=%d want 2", mt.calls)
	}
}

func TestDoWithRetryReqFactoryError(t *testing.T) {
	mt := &mockTransport{}
	client := &http.Client{Transport: mt}
	calls := 0
	reqFactory := func() (*http.Request, error) {
		calls++
		return nil, fmt.Errorf("factory fail")
	}
	_, err := DoWithRetry(client, reqFactory, 3, 1*time.Millisecond, func(c int) bool { return c >= 500 }, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "factory fail") {
		t.Fatalf("err=%v want factory fail", err)
	}
	if calls != 1 {
		t.Fatalf("factory calls=%d want 1 (no retry on factory error)", calls)
	}
	if mt.calls != 0 {
		t.Fatalf("transport calls=%d want 0", mt.calls)
	}
}

func TestDoWithRetryBodyReplay(t *testing.T) {
	mt := &mockTransport{
		responses: []*http.Response{
			{StatusCode: 500, Body: io.NopCloser(strings.NewReader("err")), Header: make(http.Header)},
			{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)},
		},
	}
	client := &http.Client{Transport: mt}
	body := "{\"name\":\"test\"}"
	var factoryBodies []string
	reqFactory := func() (*http.Request, error) {
		b := body
		factoryBodies = append(factoryBodies, b)
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPut, "http://example.com/api", strings.NewReader(b))
		return req, nil
	}
	resp, err := DoWithRetry(client, reqFactory, 1, 1*time.Millisecond, func(c int) bool { return c >= 500 }, nil, nil)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	_ = resp.Body.Close()
	if mt.calls != 2 {
		t.Fatalf("calls=%d want 2", mt.calls)
	}
	if len(mt.bodies) != 2 {
		t.Fatalf("recorded bodies len=%d want 2", len(mt.bodies))
	}
	for i, b := range mt.bodies {
		if b != body {
			t.Fatalf("body %d=%q want %q", i, b, body)
		}
	}
	_ = factoryBodies
}
func TestDoWithRetryContextCancelDuringBackoff(t *testing.T) {
	mt := &mockTransport{
		errs: []error{fmt.Errorf("proxy timeout")},
	}
	client := &http.Client{Transport: mt}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", ctx), nil
	}
	start := time.Now()
	_, err := DoWithRetry(client, reqFactory, 3, 100*time.Millisecond, func(c int) bool { return c >= 500 }, nil, nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected context error")
	}
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v want context deadline/canceled", err)
	}
	if elapsed > 80*time.Millisecond {
		t.Fatalf("elapsed %v too long, should have cancelled early", elapsed)
	}
	if mt.calls != 1 {
		t.Fatalf("calls=%d want 1 (backoff cancelled before second attempt)", mt.calls)
	}
}

func TestDoWithRetryExhaustedRetriesMessage(t *testing.T) {
	mt := &mockTransport{}
	client := &http.Client{Transport: mt}
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	_, err := DoWithRetry(client, reqFactory, -1, 1*time.Millisecond, func(c int) bool { return c >= 500 }, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "exhausted retries") {
		t.Fatalf("err=%v want exhausted retries", err)
	}
}

func TestDoWithRetrySuccessAfterRetriesLogsInfoWithNilInfoStillSucceeds(t *testing.T) {
	mt := &mockTransport{
		responses: []*http.Response{
			{StatusCode: 500, Body: io.NopCloser(strings.NewReader("err")), Header: make(http.Header)},
			{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)},
		},
	}
	client := &http.Client{Transport: mt}
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	resp, err := DoWithRetry(client, reqFactory, 1, 1*time.Millisecond, func(c int) bool { return c >= 500 }, nil, nil)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	_ = resp.Body.Close()
}

func TestDoWithRetryWrappedContextErrorsNotRetryable(t *testing.T) {
	mt := &mockTransport{
		errs: []error{fmt.Errorf("wrap: %w", context.Canceled)},
	}
	client := &http.Client{Transport: mt}
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	_, err := DoWithRetry(client, reqFactory, 3, 1*time.Millisecond, func(c int) bool { return c >= 500 }, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v want context.Canceled", err)
	}
	if mt.calls != 1 {
		t.Fatalf("calls=%d want 1", mt.calls)
	}
}

func TestDoWithRetryLogsContainMethodAndURL(t *testing.T) {
	mt := &mockTransport{
		errs: []error{fmt.Errorf("proxy timeout"), nil},
		responses: []*http.Response{
			nil,
			{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)},
		},
	}
	client := &http.Client{Transport: mt}
	var warns []string
	logWarn := func(f string, a ...any) { warns = append(warns, fmt.Sprintf(f, a...)) }
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/test?x=1", "", context.Background()), nil
	}
	resp, err := DoWithRetry(client, reqFactory, 1, 1*time.Millisecond, func(c int) bool { return c >= 500 }, logWarn, nil)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	_ = resp.Body.Close()
	joined := strings.Join(warns, " ")
	if !strings.Contains(joined, "GET") || !strings.Contains(joined, "http://example.com/test?x=1") {
		t.Fatalf("logs missing method/url: %v", warns)
	}
}

func TestDoWithRetryBackoffTiming(t *testing.T) {
	mt := &mockTransport{
		errs: []error{fmt.Errorf("e"), fmt.Errorf("e"), nil},
		responses: []*http.Response{
			nil, nil,
			{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)},
		},
	}
	client := &http.Client{Transport: mt}
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	start := time.Now()
	resp, err := DoWithRetry(client, reqFactory, 2, 5*time.Millisecond, func(c int) bool { return c >= 500 }, nil, nil)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	_ = resp.Body.Close()
	elapsed := time.Since(start)
	if elapsed < 10*time.Millisecond {
		t.Fatalf("elapsed %v too short, expected backoff", elapsed)
	}
}

func TestDoWithRetryClientTimeoutDeadlineRetryable(t *testing.T) {
	// http.Client{Timeout: ...} surfaces an error wrapping
	// context.DeadlineExceeded while the request context stays active.
	// That is a transient client-side timeout, not an intentional cancel,
	// so the request must be retried.
	mt := &mockTransport{
		errs: []error{fmt.Errorf("Client.Timeout exceeded while awaiting headers: %w", context.DeadlineExceeded), nil},
		responses: []*http.Response{
			nil,
			{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)},
		},
	}
	client := &http.Client{Transport: mt}
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	resp, err := DoWithRetry(client, reqFactory, 3, 1*time.Millisecond, func(c int) bool { return c >= 500 }, nil, nil)
	if err != nil {
		t.Fatalf("DoWithRetry err=%v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if mt.calls != 2 {
		t.Fatalf("calls=%d want 2 (client timeout with active request context is retryable)", mt.calls)
	}
}

func TestDoWithRetryDeadlineWithCanceledRequestContextNotRetryable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	mt := &mockTransport{
		errs: []error{fmt.Errorf("wrap: %w", context.DeadlineExceeded)},
	}
	client := &http.Client{Transport: mt}
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", ctx), nil
	}
	_, err := DoWithRetry(client, reqFactory, 3, 1*time.Millisecond, func(c int) bool { return c >= 500 }, nil, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if mt.calls != 1 {
		t.Fatalf("calls=%d want 1 (deadline with canceled request context is not retryable)", mt.calls)
	}
}

func TestDoWithRetryAcceptedNon2xxLogsNeutralCompletion(t *testing.T) {
	// A final non-retryable non-2xx (e.g. 404) is returned to the caller,
	// and the completion log must be neutral about the outcome and include
	// the final HTTP status.
	mt := &mockTransport{
		responses: []*http.Response{
			{StatusCode: 500, Body: io.NopCloser(strings.NewReader("err")), Header: make(http.Header)},
			{StatusCode: 404, Body: io.NopCloser(strings.NewReader("not found")), Header: make(http.Header)},
		},
	}
	client := &http.Client{Transport: mt}
	var infos []string
	logInfo := func(f string, a ...any) { infos = append(infos, fmt.Sprintf(f, a...)) }
	reqFactory := func() (*http.Request, error) {
		return newTestRequest(http.MethodGet, "http://example.com/api", "", context.Background()), nil
	}
	resp, err := DoWithRetry(client, reqFactory, 3, 1*time.Millisecond, func(c int) bool { return c >= 500 }, nil, logInfo)
	if err != nil {
		t.Fatalf("err=%v (accepted non-2xx must be returned to the caller)", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 404 {
		t.Fatalf("status=%d want 404", resp.StatusCode)
	}
	if len(infos) != 1 {
		t.Fatalf("infos=%v want 1 completion log", infos)
	}
	if !strings.Contains(infos[0], "HTTP 404") {
		t.Fatalf("infos=%v want final HTTP status in completion log", infos)
	}
	if strings.Contains(infos[0], "succeeded") {
		t.Fatalf("infos=%v must not report a non-2xx completion as success", infos)
	}
}
