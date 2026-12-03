package server

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/evalhub_mcp/config"
	"github.com/eval-hub/eval-hub/internal/testhelpers"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var discardLogger = slog.New(slog.DiscardHandler)

func connectServer(t *testing.T, info *ServerInfo) (context.Context, *mcp.ClientSession) {
	t.Helper()

	srv := New(info, discardLogger, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	return ctx, connectClient(t, ctx, srv)
}

// --- ServerInfo ---

func TestVersionString(t *testing.T) {
	t.Parallel()
	repoVersion := testhelpers.Version(t)
	tests := []struct {
		info *ServerInfo
		want string
	}{
		{&ServerInfo{Build: "abc123"}, "abc123"},
		{&ServerInfo{Build: repoVersion, BuildDate: "2026-01-01"}, repoVersion},
	}
	for _, tt := range tests {
		if got := tt.info.VersionString(); got != tt.want {
			t.Errorf("VersionString() = %q, want %q", got, tt.want)
		}
	}
}

// --- NewEvalHubClient ---

func TestNewEvalHubClientNilWhenNoBaseURL(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	client := NewEvalHubClient(cfg, discardLogger)
	if client != nil {
		t.Error("expected nil client when BaseURL is empty")
	}
}

func TestNewEvalHubClientCreated(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{
		BaseURL: "http://localhost:8080",
		Token:   "test-token",
		Tenant:  "test-tenant",
	}
	client := NewEvalHubClient(cfg, discardLogger)
	if client == nil {
		t.Fatal("expected non-nil client when BaseURL is set")
	}
}

// --- MCP server via in-memory transport ---

func TestProtocolDiscovery(t *testing.T) {
	t.Parallel()
	_, cs := connectServer(t, &ServerInfo{Build: "test123"})
	if got := cs.InitializeResult().ProtocolVersion; got != "2026-07-28" {
		t.Fatalf("discovered protocol version = %q, want 2026-07-28", got)
	}
}

func TestServerMetadata(t *testing.T) {
	t.Parallel()
	_, cs := connectServer(t, &ServerInfo{Build: "0.2.0"})

	initResult := cs.InitializeResult()
	if initResult == nil {
		t.Fatal("InitializeResult is nil")
	}
	if initResult.ServerInfo.Name != "evalhub-mcp" {
		t.Errorf("server name = %q, want %q", initResult.ServerInfo.Name, "evalhub-mcp")
	}
	if initResult.ServerInfo.Version != "0.2.0" {
		t.Errorf("server version = %q, want %q", initResult.ServerInfo.Version, "0.2.0")
	}
}

func TestCapabilitiesAdvertised(t *testing.T) {
	t.Parallel()
	_, cs := connectServer(t, &ServerInfo{Build: "0.1.0"})

	initResult := cs.InitializeResult()
	if initResult == nil {
		t.Fatal("InitializeResult is nil")
	}
	caps := initResult.Capabilities
	if caps.Tools == nil {
		t.Error("expected tools capability to be advertised")
	}
	if caps.Resources == nil {
		t.Error("expected resources capability to be advertised")
	}
	if caps.Prompts == nil {
		t.Error("expected prompts capability to be advertised")
	}
}

func TestToolsListEmpty(t *testing.T) {
	t.Parallel()
	ctx, cs := connectServer(t, &ServerInfo{Build: "0.1.0"})

	toolsResult, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	if len(toolsResult.Tools) != 0 {
		t.Errorf("expected 0 tools, got %d", len(toolsResult.Tools))
	}
}

func TestResourcesListEmpty(t *testing.T) {
	t.Parallel()
	ctx, cs := connectServer(t, &ServerInfo{Build: "0.1.0"})

	resourcesResult, err := cs.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("ListResources failed: %v", err)
	}
	if len(resourcesResult.Resources) != 0 {
		t.Errorf("expected 0 resources, got %d", len(resourcesResult.Resources))
	}
}

func TestPromptsListEmpty(t *testing.T) {
	t.Parallel()
	ctx, cs := connectServer(t, &ServerInfo{Build: "0.1.0"})

	promptsResult, err := cs.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatalf("ListPrompts failed: %v", err)
	}
	if len(promptsResult.Prompts) != 0 {
		t.Errorf("expected 0 prompts, got %d", len(promptsResult.Prompts))
	}
}

// --- Transport selection ---

// newTestTransport returns a transport for requests against a server started by
// serveOnFreePort.
//
// Keep-alives are disabled on purpose: a connection the client keeps pooled is a
// connection the server cannot retire during http.Server.Shutdown, and a spare
// one that never sent a request holds Shutdown for up to 5 seconds (net/http
// only treats a connection in StateNew as idle once it is 5 seconds old).
func newTestTransport(t *testing.T) *http.Transport {
	t.Helper()

	transport := &http.Transport{DisableKeepAlives: true}
	t.Cleanup(transport.CloseIdleConnections)

	return transport
}

// newTestClient returns a one-shot client for a server started by
// serveOnFreePort.
func newTestClient(t *testing.T) *http.Client {
	t.Helper()

	return &http.Client{Transport: newTestTransport(t), Timeout: 5 * time.Second}
}

// serveOnFreePort starts the server on a listener this process binds before Run
// and returns the port it serves on plus a stop function.
//
// Holding the listener removes the race a free-port lookup followed by Run has:
// such a lookup closes its listener, so another process (or a test running in
// parallel in another package) can claim the port before Run binds it, and the
// server then fails with "address already in use". The server is stopped and its
// result checked during cleanup, so stop may also be called early; it is
// idempotent.
func serveOnFreePort(t *testing.T, cfg *config.Config, info *ServerInfo, logger *slog.Logger) (int, func()) {
	t.Helper()

	listener, err := net.Listen("tcp", net.JoinHostPort(cfg.Host, "0"))
	if err != nil {
		t.Fatalf("listen on a free %s port: %v", cfg.Host, err)
	}
	// Registered first so it runs last: the server closes the listener itself,
	// this only covers a server that exits before serving.
	t.Cleanup(func() { _ = listener.Close() })
	cfg.Port = listener.Addr().(*net.TCPAddr).Port

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = run(ctx, cfg, info, logger, listener)
	}()

	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
				if runErr != nil {
					t.Errorf("server stopped with error: %v", runErr)
				}
			// The server gives http.Server.Shutdown 5 seconds before it closes
			// the remaining connections, so allow more than that here.
			case <-time.After(10 * time.Second):
				t.Error("server did not stop within 10 seconds")
			}
		})
	}
	t.Cleanup(stop)

	// Readiness is a real request: a socket we already bound answers the TCP
	// handshake before the server accepts anything, so dialing it would not show
	// that the server is serving.
	healthURL := fmt.Sprintf("http://%s/health", listener.Addr().String())
	client := newTestClient(t)
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case <-done:
			t.Fatalf("server exited before serving on port %d: %v", cfg.Port, runErr)
		default:
		}
		resp, err := client.Get(healthURL)
		if err == nil {
			_ = resp.Body.Close()
			return cfg.Port, stop
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not serve %s: %v", healthURL, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestRunHTTPStartsAndStops(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{
		Transport: config.TransportHTTP,
		Host:      "127.0.0.1",
	}
	_, stop := serveOnFreePort(t, cfg, &ServerInfo{Build: "test"}, discardLogger)

	stop()
}

func TestRunLegacyHTTPSSEStartsAndStops(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	cfg := &config.Config{
		Transport: config.TransportHTTPSSE,
		Host:      "127.0.0.1",
	}
	_, stop := serveOnFreePort(t, cfg, &ServerInfo{Build: "test"}, logger)

	stop()

	// Read logBuf only after Run returns; slog writes to the buffer from the server goroutine.
	if !strings.Contains(logBuf.String(), "deprecated") {
		t.Errorf("expected deprecation warning in logs, got: %s", logBuf.String())
	}
}

func TestHealthEndpoint(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{
		Transport: config.TransportHTTP,
		Host:      "127.0.0.1",
	}
	port, _ := serveOnFreePort(t, cfg, &ServerInfo{Build: "test"}, discardLogger)

	resp, err := newTestClient(t).Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	if err != nil {
		t.Fatalf("health request failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("health status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("health content-type = %q, want %q", ct, "application/json")
	}
}

func TestHealthEndpointLegacyHTTPSSE(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{
		Transport: config.TransportHTTPSSE,
		Host:      "127.0.0.1",
	}
	port, _ := serveOnFreePort(t, cfg, &ServerInfo{Build: "test"}, discardLogger)

	resp, err := newTestClient(t).Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	if err != nil {
		t.Fatalf("health request failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("health status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
}

func TestRunHTTPPortInUse(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("setting up listener: %v", err)
	}
	defer func() { _ = l.Close() }()
	port := l.Addr().(*net.TCPAddr).Port

	cfg := &config.Config{
		Transport: "http",
		Host:      "127.0.0.1",
		Port:      port,
	}
	info := &ServerInfo{Build: "test"}

	err = Run(context.Background(), cfg, info, discardLogger)
	if err == nil {
		t.Fatal("expected error when port is in use")
	}
}

func TestRunInvalidTransport(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{
		Transport: "grpc",
	}
	info := &ServerInfo{Build: "test"}

	err := Run(context.Background(), cfg, info, discardLogger)
	if err == nil {
		t.Fatal("expected error for unsupported transport")
	}
}

// --- helpers ---
