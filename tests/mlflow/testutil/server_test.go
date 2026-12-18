package testutil

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// fakeListener satisfies net.Listener without holding a real socket, so a port
// the fake binder reports as free cannot be claimed by another process before
// the assertion runs.
type fakeListener struct {
	port int
}

func (l *fakeListener) Accept() (net.Conn, error) {
	return nil, errors.New("fake listener does not accept connections")
}

func (l *fakeListener) Close() error { return nil }

func (l *fakeListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: l.port}
}

// fakeBinder is a controllable stand-in for net.Listen: the ports in busy fail
// with EADDRINUSE and every other port binds successfully.
type fakeBinder struct {
	busy map[int]bool
}

func (b *fakeBinder) bind(network, address string) (net.Listener, error) {
	port, err := portFromAddress(address)
	if err != nil {
		return nil, err
	}
	if b.busy[port] {
		return nil, &net.OpError{Op: "listen", Net: network, Err: syscall.EADDRINUSE}
	}
	return &fakeListener{port: port}, nil
}

// useFakeBinder replaces the package bind function for the current test and
// restores it afterwards, making port availability deterministic.
func useFakeBinder(t *testing.T, busy ...int) *fakeBinder {
	t.Helper()

	binder := &fakeBinder{busy: make(map[int]bool, len(busy))}
	for _, port := range busy {
		binder.busy[port] = true
	}
	previous := listenTCP
	listenTCP = binder.bind
	t.Cleanup(func() { listenTCP = previous })
	return binder
}

func portFromAddress(address string) (int, error) {
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(port)
}

// bindEphemeralPort binds an ephemeral port on the default host and keeps the
// listener open for the duration of the test. Holding a real socket makes the
// port unusable for anyone else, so the returned port cannot be claimed before
// an assertion runs. Only port exhaustion (EADDRINUSE) is retried; any other
// bind error is reported unchanged.
func bindEphemeralPort(t *testing.T) (net.Listener, int) {
	t.Helper()

	var lastErr error
	for attempt := 0; attempt < 16; attempt++ {
		listener, err := net.Listen("tcp", net.JoinHostPort(defaultHost, "0"))
		if err != nil {
			if !errors.Is(err, syscall.EADDRINUSE) {
				t.Fatalf("listen on an ephemeral port: %v", err)
			}
			lastErr = err
			continue
		}
		addr, ok := listener.Addr().(*net.TCPAddr)
		if !ok {
			_ = listener.Close()
			t.Fatalf("unexpected listener address type %T", listener.Addr())
		}
		t.Cleanup(func() { _ = listener.Close() })
		return listener, addr.Port
	}
	t.Fatalf("listen on an ephemeral port after repeated EADDRINUSE: %v", lastErr)
	return nil, 0
}

func TestPortAvailable(t *testing.T) {
	t.Run("free port", func(t *testing.T) {
		useFakeBinder(t)

		if !PortAvailable(defaultHost, defaultPort) {
			t.Fatalf("PortAvailable(%s, %d) = false for a free port", defaultHost, defaultPort)
		}
	})

	t.Run("port reported as in use", func(t *testing.T) {
		useFakeBinder(t, defaultPort)

		if PortAvailable(defaultHost, defaultPort) {
			t.Fatalf("PortAvailable(%s, %d) = true while the port is in use", defaultHost, defaultPort)
		}
	})

	t.Run("port held by another listener", func(t *testing.T) {
		_, port := bindEphemeralPort(t)
		if PortAvailable(defaultHost, port) {
			t.Fatalf("PortAvailable(%s, %d) = true while the port is bound", defaultHost, port)
		}
	})
}

func TestNextAvailablePort(t *testing.T) {
	t.Run("keeps the assigned port when it is free", func(t *testing.T) {
		useFakeBinder(t)

		got, err := NextAvailablePort(defaultHost, defaultPort, 10)
		if err != nil {
			t.Fatalf("NextAvailablePort() err = %v", err)
		}
		if got != defaultPort {
			t.Fatalf("NextAvailablePort() = %d, want the assigned port %d", got, defaultPort)
		}
	})

	t.Run("tries the next port when the assigned one is taken", func(t *testing.T) {
		useFakeBinder(t, defaultPort)

		got, err := NextAvailablePort(defaultHost, defaultPort, 10)
		if err != nil {
			t.Fatalf("NextAvailablePort() err = %v", err)
		}
		if want := defaultPort + 1; got != want {
			t.Fatalf("NextAvailablePort() = %d, want the next port %d", got, want)
		}
		if !PortAvailable(defaultHost, got) {
			t.Fatalf("NextAvailablePort() = %d but that port is not available", got)
		}
	})

	t.Run("errors when no candidate in range is free", func(t *testing.T) {
		useFakeBinder(t, defaultPort)

		if _, err := NextAvailablePort(defaultHost, defaultPort, 1); err == nil {
			t.Fatal("expected an error when the only candidate port is busy")
		}
	})

	t.Run("rejects an invalid start port", func(t *testing.T) {
		for _, start := range []int{-1, 0, 65536} {
			if _, err := NextAvailablePort(defaultHost, start, 1); err == nil {
				t.Fatalf("NextAvailablePort(%d) expected an error", start)
			}
		}
	})
}

func TestShouldRetryStart(t *testing.T) {
	t.Run("retries when another process claimed the port", func(t *testing.T) {
		useFakeBinder(t, defaultPort)

		if !shouldRetryStart(defaultHost, defaultPort, 1) {
			t.Fatalf("shouldRetryStart(%s, %d, 1) = false after the port was claimed", defaultHost, defaultPort)
		}
	})

	t.Run("reports a failure on a port that is still free", func(t *testing.T) {
		useFakeBinder(t)

		if shouldRetryStart(defaultHost, defaultPort, 1) {
			t.Fatalf("shouldRetryStart(%s, %d, 1) = true while the port is free", defaultHost, defaultPort)
		}
	})

	t.Run("stops after the last attempt", func(t *testing.T) {
		useFakeBinder(t, defaultPort)

		if shouldRetryStart(defaultHost, defaultPort, startAttempts) {
			t.Fatalf("shouldRetryStart(%s, %d, %d) = true after the last attempt", defaultHost, defaultPort, startAttempts)
		}
	})
}

func TestServerOptionsWithAvailablePort(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("keeps the assigned port when free", func(t *testing.T) {
		useFakeBinder(t)

		opts := ServerOptions{Host: defaultHost, Port: defaultPort, Logger: logger}.
			withConnectionDefaults().
			withAvailablePort(t).
			withStorageDefaults()

		if opts.Port != defaultPort {
			t.Fatalf("Port = %d, want the assigned port %d", opts.Port, defaultPort)
		}
		if want := fmt.Sprintf("sqlite:///bin/mlflow_test_%d.db", defaultPort); opts.BackendStoreURI != want {
			t.Fatalf("BackendStoreURI = %q, want %q", opts.BackendStoreURI, want)
		}
	})

	t.Run("moves to the next port and derives storage paths from it", func(t *testing.T) {
		useFakeBinder(t, defaultPort)

		opts := ServerOptions{Host: defaultHost, Port: defaultPort, Logger: logger}.
			withConnectionDefaults().
			withAvailablePort(t).
			withStorageDefaults()

		wantPort := defaultPort + 1
		if opts.Port != wantPort {
			t.Fatalf("Port = %d, want the next port %d", opts.Port, wantPort)
		}
		if !PortAvailable(defaultHost, opts.Port) {
			t.Fatalf("Port = %d but that port is not available", opts.Port)
		}
		want := fmt.Sprintf("sqlite:///bin/mlflow_test_%d.db", wantPort)
		if opts.BackendStoreURI != want {
			t.Fatalf("BackendStoreURI = %q, want %q", opts.BackendStoreURI, want)
		}
		for _, path := range []string{opts.ArtifactRoot, opts.ArtifactsDestination} {
			if !strings.Contains(path, fmt.Sprintf("_%d", wantPort)) {
				t.Fatalf("derived path %q does not use the fallback port %d", path, wantPort)
			}
		}
	})
}

func TestVenvDirForVersion(t *testing.T) {
	t.Run("derives a venv per version", func(t *testing.T) {
		got := VenvDirForVersion("3.8.1")
		if want := DefaultVenvDir + "-3.8.1"; got != want {
			t.Fatalf("VenvDirForVersion(%q) = %q, want %q", "3.8.1", got, want)
		}
		if VenvDirForVersion("3.8.1") == VenvDirForVersion("3.18.0") {
			t.Fatal("two releases resolved to the same venv, so the later install would replace the earlier one")
		}
	})

	t.Run("trims the version", func(t *testing.T) {
		if got, want := VenvDirForVersion(" 3.8.1 "), DefaultVenvDir+"-3.8.1"; got != want {
			t.Fatalf("VenvDirForVersion(%q) = %q, want %q", " 3.8.1 ", got, want)
		}
	})

	t.Run("falls back to the default venv without a version", func(t *testing.T) {
		for _, version := range []string{"", "   "} {
			if got := VenvDirForVersion(version); got != DefaultVenvDir {
				t.Fatalf("VenvDirForVersion(%q) = %q, want %q", version, got, DefaultVenvDir)
			}
		}
	})
}

func TestServerOptionsVenv(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("derives the venv from the version", func(t *testing.T) {
		opts := ServerOptions{Version: "3.8.1", Logger: logger}.withDefaults()
		if want := DefaultVenvDir + "-3.8.1"; opts.VenvDir != want {
			t.Fatalf("VenvDir = %q, want %q", opts.VenvDir, want)
		}
	})

	t.Run("derives the venv for the fallback version", func(t *testing.T) {
		opts := ServerOptions{Logger: logger}.withDefaults()
		if want := DefaultVenvDir + "-" + FallbackLatestVersion; opts.VenvDir != want {
			t.Fatalf("VenvDir = %q, want %q", opts.VenvDir, want)
		}
	})

	t.Run("keeps an explicitly pinned venv", func(t *testing.T) {
		opts := ServerOptions{Version: "3.8.1", VenvDir: ".venv-custom", Logger: logger}.withDefaults()
		if opts.VenvDir != ".venv-custom" {
			t.Fatalf("VenvDir = %q, want the pinned .venv-custom", opts.VenvDir)
		}
	})

	t.Run("passes the venv to the make targets without installing", func(t *testing.T) {
		env := ServerOptions{Version: "3.8.1", Logger: logger}.env()

		if want := "VENV_DIR=" + DefaultVenvDir + "-3.8.1"; !slices.Contains(env, want) {
			t.Fatalf("env() = %v, want it to contain %q", env, want)
		}
		// A start must never install: that would replace another release's venv.
		if !slices.Contains(env, "MLFLOW_SKIP_INSTALL=true") {
			t.Fatalf("env() = %v, want MLFLOW_SKIP_INSTALL=true", env)
		}
	})

	t.Run("uses the pinned venv in the make environment", func(t *testing.T) {
		env := ServerOptions{Version: "3.8.1", VenvDir: ".venv-custom", Logger: logger}.env()
		if !slices.Contains(env, "VENV_DIR=.venv-custom") {
			t.Fatalf("env() = %v, want it to contain VENV_DIR=.venv-custom", env)
		}
	})
}
