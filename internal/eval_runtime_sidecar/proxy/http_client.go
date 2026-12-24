package proxy

import (
	"crypto/fips140"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/guardrails"
	"github.com/eval-hub/eval-hub/internal/platform"
	"github.com/eval-hub/eval-hub/internal/safefile"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

const DefaultCACertPath = "/etc/pki/ca-trust/source/anchors/service-ca.crt"
const DefaultInsecureSkipVerify = false
const DefaultHTTPTimeout = 30 * time.Second

// NewHTTPClient creates an HTTP client with the given timeout and TLS config.
// If isOTELEnabled is true, the transport is wrapped with OTEL instrumentation.
func newHTTPClient(timeout time.Duration, transport *http.Transport, isOTELEnabled bool, logger *slog.Logger, transportLabel string) *http.Client {
	client := &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}
	if isOTELEnabled {
		client = &http.Client{
			Transport: otelhttp.NewTransport(client.Transport),
			Timeout:   client.Timeout,
		}
		logger.Info("Enabled OTEL transport", "label", transportLabel)
	}
	return client
}

// buildTLSConfig creates a TLS config from CA cert path and insecure flag.
// When insecureSkipVerify is false and caCertPath is non-empty, the CA PEM is appended to
// the system roots so a shared client can reach both public and private HTTPS destinations.
// When insecureSkipVerify is true, custom CA files are not read: verification is off, so loading a CA
// would not affect trust and skipping avoids failing on missing paths in local/test environments.
// When caCertPath is empty and insecureSkipVerify is false, system roots are used (default *tls.Config).
// MLflow and OCI callers always pass insecureSkipVerify=false; skip-verify is not supported for those TLS paths.
func buildTLSConfig(caCertPath string, insecureSkipVerify bool, logger *slog.Logger, certLabel string, additionalCAPaths ...string) (*tls.Config, error) {
	if insecureSkipVerify && (platform.IsFIPS() || fips140.Enabled()) {
		return nil, fmt.Errorf("%s: TLS certificate verification cannot be disabled in FIPS mode", certLabel)
	}
	tlsConfig := &tls.Config{
		MinVersion: tls.VersionTLS12,
		MaxVersion: tls.VersionTLS13,
	}
	for _, path := range append([]string{caCertPath}, additionalCAPaths...) {
		if path == "" || insecureSkipVerify {
			continue
		}
		if err := appendTLSRootCA(tlsConfig, path, certLabel, logger); err != nil {
			return nil, err
		}
	}
	if insecureSkipVerify {
		tlsConfig.InsecureSkipVerify = true
		logger.Warn("TLS certificate verification is disabled", "label", certLabel)
	}
	return tlsConfig, nil
}

func appendTLSRootCA(tlsConfig *tls.Config, path, label string, logger *slog.Logger) error {
	caCert, err := safefile.ReadFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return fmt.Errorf("failed to read %s CA certificate at %s: %w", label, path, err)
	}
	pool := tlsConfig.RootCAs
	if pool == nil {
		pool, err = x509.SystemCertPool()
		if err != nil {
			return fmt.Errorf("failed to load system CA certificates for %s: %w", label, err)
		}
	}
	if !pool.AppendCertsFromPEM(caCert) {
		return fmt.Errorf("failed to parse %s CA certificate at %s: file contains no valid PEM certificates", label, path)
	}
	tlsConfig.RootCAs = pool
	logger.Info("Loaded CA certificate", "label", label, "path", path)
	return nil
}

// schemeRequiresTLS returns false only for an explicit "http" scheme;
// all other cases default to TLS. BaseURL scheme is validated by ResolvePort.
func schemeRequiresTLS(rawURL string) bool {
	if rawURL == "" {
		return true
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return true
	}
	return u.Scheme != "http"
}

// NewHTTPClient creates an HTTP client for the eval-hub service from config.
// Returns (nil, nil) when Sidecar.EvalHub is not configured.
func NewEvalHubHTTPClient(config *config.Config, isOTELEnabled bool, logger *slog.Logger) (*http.Client, error) {
	if config == nil || config.Sidecar == nil {
		return nil, nil
	}
	cfg := config.Sidecar.EvalHub

	timeout := DefaultHTTPTimeout
	if cfg != nil && cfg.HTTPTimeout > 0 {
		timeout = cfg.HTTPTimeout
	}

	caCertPath := DefaultCACertPath
	if cfg != nil && cfg.CACertPath != "" {
		caCertPath = cfg.CACertPath
	}
	insecureSkipVerify := DefaultInsecureSkipVerify
	if cfg != nil && cfg.InsecureSkipVerify {
		insecureSkipVerify = cfg.InsecureSkipVerify
	}

	var tlsConfig *tls.Config
	var err error
	if cfg != nil && schemeRequiresTLS(cfg.BaseURL) {
		tlsConfig, err = buildTLSConfig(caCertPath, insecureSkipVerify, logger, "EvalHub")
		if err != nil {
			return nil, err
		}
	}

	client := newHTTPClient(timeout, &http.Transport{TLSClientConfig: tlsConfig}, isOTELEnabled, logger, "EvalHub")
	return client, nil
}

// NewHTTPClient creates an HTTP client for the MLflow service from config.
// Returns (nil, nil) when MLFlow is not configured or TrackingURI is empty.
func NewMLFlowHTTPClient(serviceConfig *config.Config, isOTELEnabled bool, logger *slog.Logger) (*http.Client, error) {
	if serviceConfig == nil || serviceConfig.MLFlow == nil || serviceConfig.MLFlow.TrackingURI == "" {
		logger.Warn("MLFlow tracking URI is not set, skipping MLFlow client creation")
		return nil, nil
	}
	// Job pod: MLFlow TLS/timeout come from sidecar_config.json (mlflow) merged into MLFlow at load.
	mlflowConfig := serviceConfig.MLFlow

	timeout := DefaultHTTPTimeout
	if mlflowConfig.HTTPTimeout > 0 {
		timeout = mlflowConfig.HTTPTimeout
	}

	// TLS verification is always enabled for MLflow; use CACertPath for custom CAs.
	var tlsConfig *tls.Config
	if schemeRequiresTLS(mlflowConfig.TrackingURI) {
		var err error
		tlsConfig, err = buildTLSConfig(mlflowConfig.CACertPath, false, logger, "MLflow")
		if err != nil {
			return nil, err
		}
	}

	client := newHTTPClient(timeout, &http.Transport{TLSClientConfig: tlsConfig}, isOTELEnabled, logger, "MLflow")
	return client, nil
}

// NewModelHTTPClient creates an HTTP client for the model credential-injection proxy.
// The client trusts system roots plus the mounted service CA and any CA
// supplied in the model Secret. Role endpoints can use HTTPS even when the
// primary model endpoint uses HTTP.
func NewModelHTTPClient(serviceConfig *config.Config, isOTELEnabled bool, logger *slog.Logger) (*http.Client, error) {
	return newModelHTTPClient(serviceConfig, isOTELEnabled, logger, DefaultCACertPath)
}

func newModelHTTPClient(serviceConfig *config.Config, isOTELEnabled bool, logger *slog.Logger, mountedServiceCAPath string) (*http.Client, error) {
	if serviceConfig == nil || serviceConfig.Sidecar == nil {
		return nil, nil
	}
	mc := serviceConfig.Sidecar.Model
	timeout := DefaultHTTPTimeout
	if mc != nil && mc.HTTPTimeout > 0 {
		timeout = mc.HTTPTimeout
	}
	caCertPath := ""
	if mc != nil && mc.AuthSecretMountPath != "" {
		candidate := mc.AuthSecretMountPath + "/ca_cert"
		if _, statErr := os.Stat(candidate); statErr == nil {
			caCertPath = candidate
		} else {
			logger.Info("Model CA cert absent in secret mount, using system roots", "path", candidate)
		}
	}
	insecureSkipVerify := DefaultInsecureSkipVerify
	if mc != nil && mc.InsecureSkipVerify {
		insecureSkipVerify = mc.InsecureSkipVerify
	}
	targetURL := ""
	if mc != nil {
		targetURL = mc.URL
	}
	serviceCAPath := ""
	if mountedServiceCAPath != "" && !insecureSkipVerify {
		if _, err := os.Stat(mountedServiceCAPath); err == nil {
			serviceCAPath = mountedServiceCAPath
		} else if !os.IsNotExist(err) {
			logger.Warn("Could not inspect optional model proxy service CA", "path", mountedServiceCAPath, "error", err)
		}
	}
	var tlsConfig *tls.Config
	if caCertPath != "" || serviceCAPath != "" || schemeRequiresTLS(targetURL) {
		var err error
		tlsConfig, err = buildTLSConfig(caCertPath, insecureSkipVerify, logger, "Model")
		if err != nil {
			return nil, err
		}
	}
	if serviceCAPath != "" {
		if err := appendTLSRootCA(tlsConfig, serviceCAPath, "OpenShift service", logger); err != nil {
			logger.Warn("Could not load optional model proxy service CA", "path", serviceCAPath, "error", err)
		}
	}
	// A custom TLS config otherwise disables automatic HTTP/2 negotiation.
	client := newHTTPClient(timeout, &http.Transport{
		TLSClientConfig:   tlsConfig,
		ForceAttemptHTTP2: true,
	}, isOTELEnabled, logger, "Model")
	return client, nil
}

// NewOCIHTTPClient creates an HTTP client for the OCI registry from config (TLS, timeout).
// Registry host comes from the job spec, not this config. When Sidecar.OCI is nil, defaults
// are used; non-nil sidecar.oci in sidecar_config.json supplies optional CA and http_timeout
// overrides. TLS verification is always enabled.
// Returns (nil, nil) only when Sidecar is nil.
func NewOCIHTTPClient(serviceConfig *config.Config, isOTELEnabled bool, logger *slog.Logger) (*http.Client, error) {
	if serviceConfig == nil || serviceConfig.Sidecar == nil {
		return nil, nil
	}
	ociConfig := serviceConfig.Sidecar.OCI
	timeout := DefaultHTTPTimeout
	if ociConfig != nil && ociConfig.HTTPTimeout > 0 {
		timeout = ociConfig.HTTPTimeout
	}
	caCertPath := ""
	if ociConfig != nil && ociConfig.CACertPath != "" {
		caCertPath = ociConfig.CACertPath
	}
	tlsConfig, err := buildTLSConfig(caCertPath, false, logger, "OCI")
	if err != nil {
		return nil, err
	}
	client := newHTTPClient(timeout, &http.Transport{TLSClientConfig: tlsConfig}, isOTELEnabled, logger, "OCI")
	return client, nil
}

// NewGuardrailsHTTPClient uses only the configured policy service CA and never
// redirects requests or sends guardrail input through an environment proxy.
func NewGuardrailsHTTPClient(cfg *config.SidecarGuardrailsConfig) (*http.Client, error) {
	switch {
	case !config.ValidGuardrailsEndpoint(cfg.Endpoint):
		return nil, fmt.Errorf("%w: endpoint must be an internal Kubernetes HTTPS Service origin", guardrails.ErrUnavailable)
	case !cfg.Policy.Valid():
		return nil, fmt.Errorf("%w: policy requires a version and distinct flow names", guardrails.ErrUnavailable)
	case cfg.CACertPath == "" || cfg.TokenPath == "":
		return nil, fmt.Errorf("%w: CA and credential file paths are required", guardrails.ErrUnavailable)
	case cfg.Timeout < time.Millisecond || cfg.Timeout > guardrails.MaxTimeout:
		return nil, fmt.Errorf("%w: timeout must be between 1ms and %s", guardrails.ErrUnavailable, guardrails.MaxTimeout)
	}
	pem, err := safefile.ReadFile(filepath.Dir(cfg.CACertPath), filepath.Base(cfg.CACertPath))
	if err != nil {
		return nil, fmt.Errorf("%w: could not read the guardrails CA bundle", guardrails.ErrUnavailable)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%w: guardrails CA bundle contains no valid PEM certificates", guardrails.ErrUnavailable)
	}
	return &http.Client{
		Timeout: cfg.Timeout,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    roots,
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}
