// Package testutil starts and stops a local MLflow tracking server for integration tests.
// It shells out to the Makefile and scripts under tests/mlflow.
package testutil

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	defaultHost = "127.0.0.1"
	defaultPort = 5000

	// portScanLimit bounds how many consecutive ports are probed when the
	// assigned port is already in use.
	portScanLimit = 100

	// startAttempts bounds how many ports StartMLFlowServer tries before it
	// reports a start failure. A probe releases each candidate before MLflow
	// binds it, so an unrelated process can still claim the port; the extra
	// attempts cover that race.
	startAttempts = 5

	startTimeout   = 5 * time.Minute
	stopTimeout    = 30 * time.Second
	healthTimeout  = 30 * time.Second
	healthInterval = 500 * time.Millisecond

	// DefaultVenvDir is the virtualenv the scripts use by default and the venv a
	// manual `make start-mlflow` works with. Test servers never use it: a venv
	// holds one MLflow distribution at a time, so every release the tests exercise
	// gets its own DefaultVenvDir-<version> (see VenvDirForVersion).
	DefaultVenvDir = ".venv"

	// parallelServersEnv bounds how many servers run at once. Each server is a
	// separate Python process, so the default stays well below the core count.
	parallelServersEnv     = "MLFLOW_TEST_PARALLEL"
	defaultParallelServers = 4
)

// installMu serializes installs, each of which writes one version-scoped
// virtualenv. Only the install writes a venv; servers started afterwards only read
// it, so they can run concurrently on distinct ports.
var installMu sync.Mutex

// ServerOptions configures MLflow server startup (passed to tests/mlflow Makefile targets).
type ServerOptions struct {
	Version string
	// VenvDir is the virtualenv (relative to tests/mlflow) holding Version's
	// MLflow install. Empty derives it from Version through VenvDirForVersion, so
	// two releases never share a venv.
	VenvDir              string
	EnableWorkspaces     bool
	Host                 string
	Port                 int
	BackendStoreURI      string
	ArtifactRoot         string
	ArtifactsDestination string
	// Workers is the number of `mlflow server --workers` processes. Zero leaves
	// MLflow's default (4); tests use 1 to shorten startup.
	Workers int
	// LockFile serializes makes that touch this port. Empty derives it from Port
	// so servers on different ports never wait on each other.
	LockFile string
	Logger   *slog.Logger
}

// Server represents a running MLflow tracking server started for a test.
type Server struct {
	TrackingURI string
	options     ServerOptions
	dir         string
}

// MaxParallelServers is how many tracking servers StartMLFlowServer may run at
// once, from MLFLOW_TEST_PARALLEL (default 4). Each server is a separate Python
// process, so a higher value trades memory for wall-clock time.
func MaxParallelServers() int {
	value := strings.TrimSpace(os.Getenv(parallelServersEnv))
	if value == "" {
		return defaultParallelServers
	}
	parallel, err := strconv.Atoi(value)
	if err != nil || parallel < 1 {
		return defaultParallelServers
	}
	return parallel
}

// EnsureVersion installs version into its own version-scoped virtualenv (see
// VenvDirForVersion) unless it is already there, so servers for that version can
// start without writing the venv. Call it once per version before starting that
// version's servers: installs are serialized and StartMLFlowServer deliberately
// does not install.
func EnsureVersion(t *testing.T, version string, logger *slog.Logger) {
	t.Helper()

	EnsureVenv(t, ServerOptions{Version: version, Logger: logger})
}

// EnsureVenv installs the release described by opts into the virtualenv opts
// selects, its VenvDir or the one derived from opts.Version. A caller that pins
// VenvDir on StartMLFlowServer must install through the same options, so the
// release that is installed is the release that is started.
func EnsureVenv(t *testing.T, opts ServerOptions) {
	t.Helper()

	opts = opts.withDefaults()

	dir, err := findMLFlowDir()
	if err != nil {
		if opts.Logger != nil {
			opts.Logger.Error("Skipping install: MLflow test directory not found", "error", err)
		}
		t.Skipf("MLflow test directory not found: %v", err)
	}

	installMu.Lock()
	defer installMu.Unlock()

	if err := runMakeTarget(t, dir, startTimeout, "install-mlflow", opts); err != nil {
		if opts.Logger != nil {
			opts.Logger.Error("Skipping tests: failed to install MLflow", "error", err, "version", opts.Version, "venv", opts.VenvDir)
		}
		t.Fatalf("failed to install MLflow %s into %s: %v", opts.Version, opts.VenvDir, err)
	}
}

// StartMLFlowServer starts MLflow via make start-mlflow, in the virtualenv that
// holds opts.Version's install.
// The assigned port is probed first: when another process already holds it, the
// next free port is used and the switch is logged. A probe cannot reserve the
// port, so a start that loses it to another process in the meantime is retried on
// the next free port instead of failing the test.
//
// The version must already be installed (see EnsureVersion): the start only reads
// that version's virtualenv and takes a per-port lock, so servers for different
// versions and ports can run concurrently.
// Server start or health-check failures fail the test (t.Fatalf). If the
// tests/mlflow directory cannot be found, the test is skipped (t.Skipf).
func StartMLFlowServer(t *testing.T, opts ServerOptions) *Server {
	t.Helper()

	dir, err := findMLFlowDir()
	if err != nil {
		opts.Logger.Error("Skipping tests: MLflow test directory not found", "error", err)
		t.Skipf("MLflow test directory not found: %v", err)
	}

	// base keeps the caller's options: the port is resolved before the storage
	// paths are derived, so a fallback port gets its own database and artifact
	// directories on every attempt.
	base := opts.withConnectionDefaults().withVenvDefault()

	var started ServerOptions
	for attempt := 1; ; attempt++ {
		started = base.withAvailablePort(t).withStorageDefaults().withPortLock()

		err := runMakeTarget(t, dir, startTimeout, "start-mlflow", started)
		if err == nil {
			break
		}
		if !shouldRetryStart(started.Host, started.Port, attempt) {
			started.Logger.Error("Skipping tests: failed to start MLflow server", "error", err, "version", started.Version, "workspaces", started.EnableWorkspaces, "port", started.Port)
			t.Fatalf(
				"failed to start MLflow server (version=%s workspaces=%t port=%d): %v",
				started.Version, started.EnableWorkspaces, started.Port, err,
			)
		}
		started.Logger.Warn(
			"MLflow port was claimed before the server could bind; retrying on another port",
			"port", started.Port,
			"attempt", attempt,
			"error", err,
		)
		t.Logf(
			"MLflow port %d was claimed before the server could bind (attempt %d/%d); retrying on another port: %v",
			started.Port, attempt, startAttempts, err,
		)
		// A half-started server would hold the port against the next attempt.
		_ = runMakeTarget(t, dir, stopTimeout, "stop-mlflow", started)
	}

	trackingURI := fmt.Sprintf("http://%s:%d", started.Host, started.Port)
	if err := waitForHealth(trackingURI, healthTimeout); err != nil {
		_ = runMakeTarget(t, dir, stopTimeout, "stop-mlflow", started)
		started.Logger.Error("Skipping tests: MLflow server at %s did not become healthy", "error", err, "trackingURI", trackingURI)
		t.Fatalf("MLflow server at %s did not become healthy: %v", trackingURI, err)
	}

	srv := &Server{
		TrackingURI: trackingURI,
		options:     started,
		dir:         dir,
	}
	t.Cleanup(func() { srv.stop(t) })
	started.Logger.Info("MLflow server ready", "trackingURI", trackingURI, "version", started.Version, "workspaces", started.EnableWorkspaces)
	return srv
}

// shouldRetryStart reports whether a failed start is retried on another port. It
// retries only while attempts remain and the failed port can no longer be bound:
// that means another process claimed the port between the availability probe and
// the server bind. A failure on a port that is still free is reported unchanged,
// so a genuine startup fault keeps its original error.
func shouldRetryStart(host string, port, attempt int) bool {
	if attempt >= startAttempts {
		return false
	}
	return !PortAvailable(host, port)
}

func (s *Server) stop(t *testing.T) {
	t.Helper()
	if err := runMakeTarget(t, s.dir, stopTimeout, "stop-mlflow", s.options); err != nil {
		s.options.Logger.Error("failed to stop MLflow server", "error", err)
	}
}

// withDefaults fills unset options. It is split into connection, venv and storage
// defaults so the port-derived storage paths are only computed once the final
// (available) port is known, and the venv is derived from the resolved version.
func (opts ServerOptions) withDefaults() ServerOptions {
	return opts.withConnectionDefaults().withVenvDefault().withStorageDefaults()
}

// withConnectionDefaults applies the version, host and port defaults needed to
// probe for an available port.
func (opts ServerOptions) withConnectionDefaults() ServerOptions {
	if opts.Version == "" {
		opts.Version = FallbackLatestVersion
	}
	if opts.Host == "" {
		opts.Host = defaultHost
	}
	if opts.Port == 0 {
		opts.Port = defaultPort
	}
	return opts
}

// withVenvDefault gives the options the virtualenv for their version, so installing
// and starting always agree on where that release lives.
func (opts ServerOptions) withVenvDefault() ServerOptions {
	if opts.VenvDir == "" {
		opts.VenvDir = VenvDirForVersion(opts.Version)
	}
	return opts
}

// VenvDirForVersion is the virtualenv, relative to tests/mlflow, that holds
// version's MLflow install: DefaultVenvDir-<version> unless version is empty, in
// which case DefaultVenvDir is returned.
//
// A venv holds exactly one MLflow distribution: installing a second release into
// the same venv replaces the first, and every server started from it would then run
// whichever release was installed last, whatever version it was started for. One
// venv per release is what keeps a concurrent version matrix honest.
func VenvDirForVersion(version string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		return DefaultVenvDir
	}
	return DefaultVenvDir + "-" + version
}

// withStorageDefaults derives the storage paths from opts.Port for callers that
// do not pin them explicitly.
func (opts ServerOptions) withStorageDefaults() ServerOptions {
	if opts.BackendStoreURI == "" {
		opts.BackendStoreURI = fmt.Sprintf("sqlite:///bin/mlflow_test_%d.db", opts.Port)
	}
	if opts.ArtifactRoot == "" {
		opts.ArtifactRoot = fmt.Sprintf("./bin/mlruns_test_%d", opts.Port)
	}
	if opts.ArtifactsDestination == "" {
		opts.ArtifactsDestination = fmt.Sprintf("./bin/mlartifacts_test_%d", opts.Port)
	}
	return opts
}

// withPortLock gives the options a lock file scoped to their port, so concurrent
// servers do not serialize on the shared bin/.mlflow.lock.
func (opts ServerOptions) withPortLock() ServerOptions {
	if opts.LockFile == "" {
		opts.LockFile = fmt.Sprintf("bin/.mlflow_%d.lock", opts.Port)
	}
	return opts
}

// withAvailablePort returns opts with a port that can actually be bound. When
// another process (a stale tracking server, a developer tool) already holds the
// assigned port, the next free port is used instead of failing the start.
func (opts ServerOptions) withAvailablePort(t *testing.T) ServerOptions {
	t.Helper()

	port, err := NextAvailablePort(opts.Host, opts.Port, portScanLimit)
	if err != nil {
		opts.Logger.Error("No available port for MLflow server", "error", err, "assignedPort", opts.Port)
		t.Fatalf("no available port for MLflow server starting at %d: %v", opts.Port, err)
	}
	if port != opts.Port {
		opts.Logger.Warn(
			"Assigned MLflow port is not available; trying the next one",
			"assignedPort", opts.Port,
			"port", port,
		)
		t.Logf("Assigned MLflow port %d is not available; using port %d instead", opts.Port, port)
		opts.Port = port
	}
	return opts
}

// listenTCP opens a TCP listener and is net.Listen in production. Tests replace
// it with a controllable binder so port availability assertions do not depend on
// a released real socket staying free until the assertion runs.
var listenTCP = net.Listen

// PortAvailable reports whether a TCP listener can be bound to host:port, which
// is the precondition for `mlflow server --host host --port port`.
func PortAvailable(host string, port int) bool {
	listener, err := listenTCP("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = listener.Close()
	return true
}

// NextAvailablePort returns the first port at or after start that can be bound
// on host, probing at most limit consecutive ports (portScanLimit when limit <=
// 0). It returns an error when no candidate is free, so callers never silently
// fall back to a port outside the probed range.
func NextAvailablePort(host string, start, limit int) (int, error) {
	if limit <= 0 {
		limit = portScanLimit
	}
	if limit > 65535 {
		limit = 65535
	}
	if start < 1 || start > 65535 {
		return 0, fmt.Errorf("invalid start port %d: must be between 1 and 65535", start)
	}
	last := min(start+limit-1, 65535)
	for port := start; port <= last; port++ {
		if PortAvailable(host, port) {
			return port, nil
		}
	}
	return 0, fmt.Errorf("no available TCP port on %s in range %d-%d", host, start, last)
}

func (opts ServerOptions) env() []string {
	opts = opts.withDefaults().withPortLock()
	enableWorkspaces := "false"
	if opts.EnableWorkspaces {
		enableWorkspaces = "true"
	}
	env := []string{
		"MLFLOW_VERSION=" + opts.Version,
		"VENV_DIR=" + opts.VenvDir,
		"MLFLOW_HOST=" + opts.Host,
		"MLFLOW_PORT=" + strconv.Itoa(opts.Port),
		"MLFLOW_BACKEND_STORE_URI=" + opts.BackendStoreURI,
		"MLFLOW_DEFAULT_ARTIFACT_ROOT=" + opts.ArtifactRoot,
		"MLFLOW_ARTIFACTS_DESTINATION=" + opts.ArtifactsDestination,
		"MLFLOW_ENABLE_WORKSPACES=" + enableWorkspaces,
		"MLFLOW_TRACKING_URI=" + fmt.Sprintf("http://%s:%d", opts.Host, opts.Port),
		"MLFLOW_LOCK_FILE=" + opts.LockFile,
	}
	// The harness installs each version into that version's own venv with
	// EnsureVersion, so a start must not write a venv: only then can servers for
	// different releases run concurrently without replacing each other.
	env = append(env, "MLFLOW_SKIP_INSTALL=true")
	if opts.Workers > 0 {
		env = append(env, fmt.Sprintf("MLFLOW_WORKERS=%d", opts.Workers))
	}
	return env
}

func findMLFlowDir() (string, error) {
	return findDir(filepath.Join("tests", "mlflow"), ".", "..", "../..", "../../..", "../../../..")
}

func findDir(dirName string, dirs ...string) (string, error) {
	var tried []string
	for _, dir := range dirs {
		name, err := filepath.Abs(filepath.Join(dir, dirName))
		if err != nil {
			return "", fmt.Errorf("resolve path for %s: %w", filepath.Join(dir, dirName), err)
		}
		tried = append(tried, name)
		if info, err := os.Stat(name); err == nil && info.IsDir() {
			return name, nil
		}
	}
	return "", fmt.Errorf("directory %s not found (tried %v)", dirName, tried)
}

func runMakeTarget(t *testing.T, dir string, timeout time.Duration, target string, opts ServerOptions) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	logPath, err := makeOutputLogPath(dir, opts)
	if err != nil {
		return fmt.Errorf("resolve make output log path: %w", err)
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open make output log %s: %w", logPath, err)
	}
	defer func() { _ = logFile.Close() }()

	if _, err := fmt.Fprintf(logFile, "\n--- make %s (%s) at %s ---\n", target, opts.Version, time.Now().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("write make log header: %w", err)
	}

	cmd := exec.CommandContext(ctx, "make", target)
	cmd.Dir = dir
	if os.Getenv("MLFLOW_SHOW_LOGS") == "true" {
		cmd.Stdout = io.MultiWriter(logFile, os.Stdout)
		cmd.Stderr = io.MultiWriter(logFile, os.Stderr)
	} else {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}
	cmd.Env = append(os.Environ(), opts.env()...)

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("make %s in %s (log: %s): %w", target, dir, logPath, err)
	}
	return nil
}

func makeOutputLogPath(mlflowDir string, opts ServerOptions) (string, error) {
	opts = opts.withDefaults()
	binDir, err := repoBinDirFromMLFlowDir(mlflowDir)
	if err != nil {
		return "", err
	}
	name := "mlflow_" + strings.ReplaceAll(opts.Version, ".", "_")
	if opts.EnableWorkspaces {
		name += "_workspaces"
	}
	return filepath.Join(binDir, name+".log"), nil
}

func repoBinDirFromMLFlowDir(mlflowDir string) (string, error) {
	repoRoot := filepath.Clean(filepath.Join(mlflowDir, "..", ".."))
	binDir := filepath.Join(repoRoot, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return "", fmt.Errorf("create bin directory at %s: %w", binDir, err)
	}
	return binDir, nil
}

func waitForHealth(trackingURI string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	healthURL := trackingURI + "/health"
	client := &http.Client{Timeout: 2 * time.Second}

	for time.Now().Before(deadline) {
		resp, err := client.Get(healthURL)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(healthInterval)
	}
	return fmt.Errorf("timed out after %s waiting for %s", timeout, healthURL)
}
