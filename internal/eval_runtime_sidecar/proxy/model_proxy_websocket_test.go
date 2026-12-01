package proxy

import (
	"bufio"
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
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
)

const modelWebSocketTestTimeout = 250 * time.Millisecond

func TestModelProxyRelaysWebSocketUpgrade(t *testing.T) {
	// RFC 6455 example handshake and masked/unmasked "Hello" frames.
	const accept = "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="
	const maskedHello = "\x81\x85\x37\xfa\x21\x3d\x7f\x9f\x4d\x51\x58"
	const hello = "\x81\x05Hello"

	conn, reader, resp := requestModelWebSocketUpgrade(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

func TestModelProxyStalledUpgradeHandshakeTimesOut(t *testing.T) {
	_, _, resp := requestModelWebSocketUpgrade(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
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

func TestModelProxyRejectedUpgradeBodyTimesOut(t *testing.T) {
	_, _, resp := requestModelWebSocketUpgrade(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

func requestModelWebSocketUpgrade(t *testing.T, handler http.Handler) (net.Conn, *bufio.Reader, *http.Response) {
	t.Helper()
	UpdateCachedToken(AuthTokenInput{TargetEndpoint: "model-sa"}, "")
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client, err := NewModelHTTPClient(&config.Config{Sidecar: &config.SidecarConfig{
		Model: &config.SidecarModelConfig{URL: upstream.URL, HTTPTimeout: modelWebSocketTestTimeout},
	}}, false, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	server := httptest.NewServer(NewModelReverseProxy(target, client, logger, t.TempDir(), ""))
	t.Cleanup(server.Close)

	req, err := http.NewRequest(http.MethodGet, server.URL+"/ws", nil)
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
