package proxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/eval_hub/runtimes/shared"
)

const modelWebSocketTestTimeout = 250 * time.Millisecond

func TestModelProxyWebSocket(t *testing.T) {
	for _, mode := range []struct {
		name  string
		local bool
	}{{"per-job", false}, {"local", true}} {
		t.Run(mode.name, func(t *testing.T) {
			t.Run("relay", func(t *testing.T) { testModelProxyRelaysWebSocketUpgrade(t, mode.local) })
			t.Run("stalled_handshake", func(t *testing.T) { testModelProxyStalledUpgradeHandshakeTimesOut(t, mode.local) })
			t.Run("rejected_body", func(t *testing.T) { testModelProxyRejectedUpgradeBodyTimesOut(t, mode.local) })
		})
	}
}

func TestModelProxyClosesLateWebSocketUpgrade(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		body, peer := net.Pipe()
		defer func() { _ = body.Close() }()
		defer func() { _ = peer.Close() }()
		client := &http.Client{
			Timeout: modelWebSocketTestTimeout,
			Transport: webSocketTestTransport(func(req *http.Request) (*http.Response, error) {
				// Order the response after the handshake timer fires, without a wall-clock race.
				<-req.Context().Done()
				return &http.Response{StatusCode: http.StatusSwitchingProtocols, Body: body}, nil
			}),
		}
		req, err := http.NewRequest(http.MethodGet, "http://model.example/ws", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")

		resp, err := doModelProxyRequest(client, req)
		if resp != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("late upgrade returned response %v and error %v; want no response and context.DeadlineExceeded", resp, err)
		}
		if err := body.SetDeadline(time.Time{}); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("late upgrade body is not closed: SetDeadline returned %v", err)
		}
	})
}

type webSocketTestTransport func(*http.Request) (*http.Response, error)

func (f webSocketTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func testModelProxyRelaysWebSocketUpgrade(t *testing.T, localMode bool) {
	t.Helper()
	// RFC 6455 example handshake and masked/unmasked "Hello" frames.
	const accept = "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="
	const maskedHello = "\x81\x85\x37\xfa\x21\x3d\x7f\x9f\x4d\x51\x58"
	const hello = "\x81\x05Hello"

	conn, reader, resp := requestModelWebSocketUpgrade(t, localMode, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			http.Redirect(w, r, "/echo", http.StatusFound)
			return
		}
		upstream, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer func() { _ = upstream.Close() }()
		if err := upstream.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return
		}
		if _, err := fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept); err != nil {
			return
		}
		if err := rw.Flush(); err != nil {
			return
		}
		frame := make([]byte, len(maskedHello))
		if _, err := io.ReadFull(rw, frame); err != nil || string(frame) != maskedHello {
			return
		}
		_, _ = io.WriteString(upstream, hello)
	}))
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, err := io.ReadAll(resp.Body)
		t.Fatalf("upgrade status = %d, want 101; body = %q (read error: %v)", resp.StatusCode, body, err)
	}
	if got := resp.Header.Get("Sec-WebSocket-Accept"); got != accept {
		t.Fatalf("Sec-WebSocket-Accept = %q, want %q", got, accept)
	}

	// An established stream must still work after the model HTTP timeout.
	time.Sleep(2 * modelWebSocketTestTimeout)
	if _, err := io.WriteString(conn, maskedHello); err != nil {
		t.Fatalf("write WebSocket frame: %v", err)
	}
	echo := make([]byte, len(hello))
	if _, err := io.ReadFull(reader, echo); err != nil {
		t.Fatalf("read WebSocket echo: %v", err)
	}
	if string(echo) != hello {
		t.Fatalf("echo frame = %x, want %x", echo, hello)
	}
}

func testModelProxyStalledUpgradeHandshakeTimesOut(t *testing.T, localMode bool) {
	t.Helper()
	_, _, resp := requestModelWebSocketUpgrade(t, localMode, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read stalled handshake response: %v", err)
	}
	message := strings.ToLower(string(body))
	if resp.StatusCode != http.StatusBadGateway || (!strings.Contains(message, "timeout") && !strings.Contains(message, "deadline exceeded")) {
		t.Fatalf("stalled handshake status = %d, body = %q; want 502 with a timeout error", resp.StatusCode, body)
	}
}

func testModelProxyRejectedUpgradeBodyTimesOut(t *testing.T, localMode bool) {
	t.Helper()
	_, _, resp := requestModelWebSocketUpgrade(t, localMode, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream") // Flush partial bodies through the proxy.
		w.Header().Set("Content-Length", "2")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "x")
		if err := http.NewResponseController(w).Flush(); err != nil {
			return
		}
		<-r.Context().Done()
	}))
	body, err := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest || string(body) != "x" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("rejected upgrade status = %d, body = %q, error = %v; want 400 with a body interrupted by the model timeout", resp.StatusCode, body, err)
	}
}

func requestModelWebSocketUpgrade(t *testing.T, localMode bool, handler http.Handler) (net.Conn, *bufio.Reader, *http.Response) {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	modelProxy, path := newWebSocketTestProxy(t, localMode, upstream.URL)
	server := httptest.NewServer(modelProxy)
	t.Cleanup(server.Close)

	req, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	req.Header.Set("Sec-WebSocket-Version", "13")
	conn, err := net.DialTimeout("tcp", req.URL.Host, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		t.Fatalf("read upgrade response: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Cleanup(func() { _ = resp.Body.Close() })
	}
	return conn, reader, resp
}

func newWebSocketTestProxy(t *testing.T, localMode bool, upstreamURL string) (http.Handler, string) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	retries := 1
	model := &config.SidecarModelConfig{URL: upstreamURL, HTTPTimeout: modelWebSocketTestTimeout, RetryMaxAttempts: &retries}
	if localMode {
		const jobID = "websocket-job"
		jobsDir := t.TempDir()
		if _, err := shared.WriteSidecarJobInfo(jobsDir, jobID, &shared.SidecarJobInfo{Model: model}); err != nil {
			t.Fatal(err)
		}
		cache := NewJobInfoCache(jobsDir, DefaultJobCacheTTL, logger)
		return NewLocalModelReverseProxy(cache, logger), "/model/" + jobID + "/ws"
	}

	UpdateCachedToken(AuthTokenInput{TargetEndpoint: "model-sa"}, "")
	target, err := url.Parse(upstreamURL)
	if err != nil {
		t.Fatal(err)
	}
	client, err := newModelClientWithoutServiceCA(&config.Config{Sidecar: &config.SidecarConfig{Model: model}}, false, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	return NewModelReverseProxy(target, client, logger, t.TempDir(), "", retries, time.Millisecond), "/ws"
}
