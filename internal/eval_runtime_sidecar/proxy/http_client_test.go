package proxy

import (
	"crypto/fips140"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/guardrails"
	"github.com/eval-hub/eval-hub/internal/platform"
	"github.com/eval-hub/eval-hub/internal/testhelpers/guardrailstest"
)

func TestSchemeRequiresTLS(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		url    string
		expect bool
	}{
		{"empty defaults to true", "", true},
		{"http does not require TLS", "http://localhost:8080", false},
		{"https requires TLS", "https://evalhub.example.com", true},
		{"no scheme defaults to true", "example.com", true},
		{"unparseable defaults to true", "://bad", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := schemeRequiresTLS(tc.url); got != tc.expect {
				t.Errorf("schemeRequiresTLS(%q) = %v, want %v", tc.url, got, tc.expect)
			}
		})
	}
}

func TestNewEvalHubHTTPClient(t *testing.T) {
	logger := slog.Default()

	t.Run("returns nil when config is nil", func(t *testing.T) {
		client, err := NewEvalHubHTTPClient(nil, false, logger)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client != nil {
			t.Error("expected nil client when config is nil")
		}
	})

	t.Run("returns nil when Sidecar is nil", func(t *testing.T) {
		cfg := &config.Config{}
		client, err := NewEvalHubHTTPClient(cfg, false, logger)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client != nil {
			t.Error("expected nil client when Sidecar is nil")
		}
	})

	t.Run("returns client when Sidecar and EvalHub set", func(t *testing.T) {
		cfg := &config.Config{
			Sidecar: &config.SidecarConfig{
				EvalHub: &config.EvalHubClientConfig{
					InsecureSkipVerify: true,
				},
			},
		}
		client, err := NewEvalHubHTTPClient(cfg, false, logger)
		if platform.IsFIPS() || fips140.Enabled() {
			if err == nil || client != nil || !strings.Contains(err.Error(), "FIPS") {
				t.Fatalf("expected FIPS rejection, got client %v and error %v", client, err)
			}
			return
		}
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client == nil {
			t.Fatal("expected non-nil client")
		}
		if client.Timeout == 0 {
			t.Error("expected non-zero timeout")
		}
	})

	t.Run("http URL skips TLS config without insecure_skip_verify", func(t *testing.T) {
		cfg := &config.Config{
			Sidecar: &config.SidecarConfig{
				EvalHub: &config.EvalHubClientConfig{
					BaseURL: "http://localhost:8080",
				},
			},
		}
		client, err := NewEvalHubHTTPClient(cfg, false, logger)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client == nil {
			t.Fatal("expected non-nil client")
		}
	})

	t.Run("https URL with insecure_skip_verify does not require CA cert", func(t *testing.T) {
		cfg := &config.Config{
			Sidecar: &config.SidecarConfig{
				EvalHub: &config.EvalHubClientConfig{
					BaseURL:            "https://evalhub.example.com",
					InsecureSkipVerify: true,
				},
			},
		}
		client, err := NewEvalHubHTTPClient(cfg, false, logger)
		if platform.IsFIPS() || fips140.Enabled() {
			if err == nil || client != nil || !strings.Contains(err.Error(), "FIPS") {
				t.Fatalf("expected FIPS rejection, got client %v and error %v", client, err)
			}
			return
		}
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client == nil {
			t.Fatal("expected non-nil client")
		}
	})
}

func TestNewMLFlowHTTPClient(t *testing.T) {
	logger := slog.Default()

	t.Run("returns nil when config is nil", func(t *testing.T) {
		client, err := NewMLFlowHTTPClient(nil, false, logger)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client != nil {
			t.Error("expected nil client when config is nil")
		}
	})

	t.Run("returns nil when MLFlow is nil", func(t *testing.T) {
		cfg := &config.Config{}
		client, err := NewMLFlowHTTPClient(cfg, false, logger)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client != nil {
			t.Error("expected nil client when MLFlow is nil")
		}
	})

	t.Run("returns nil when TrackingURI is empty", func(t *testing.T) {
		cfg := &config.Config{
			MLFlow: &config.MLFlowConfig{},
		}
		client, err := NewMLFlowHTTPClient(cfg, false, logger)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client != nil {
			t.Error("expected nil client when TrackingURI is empty")
		}
	})

	t.Run("returns client when MLFlow and TrackingURI set", func(t *testing.T) {
		cfg := &config.Config{
			MLFlow: &config.MLFlowConfig{
				TrackingURI: "https://mlflow.example.com",
			},
		}
		client, err := NewMLFlowHTTPClient(cfg, false, logger)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client == nil {
			t.Fatal("expected non-nil client")
		}
		if client.Timeout == 0 {
			t.Error("expected non-zero timeout")
		}
	})

	t.Run("http TrackingURI skips TLS config", func(t *testing.T) {
		cfg := &config.Config{
			MLFlow: &config.MLFlowConfig{
				TrackingURI: "http://localhost:5000",
			},
		}
		client, err := NewMLFlowHTTPClient(cfg, false, logger)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client == nil {
			t.Fatal("expected non-nil client")
		}
	})
}

func TestNewModelHTTPClient(t *testing.T) {
	logger := slog.Default()

	t.Run("returns nil when config is nil", func(t *testing.T) {
		client, err := newModelHTTPClient(nil, false, logger, "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client != nil {
			t.Error("expected nil client when config is nil")
		}
	})

	t.Run("returns nil when Sidecar is nil", func(t *testing.T) {
		cfg := &config.Config{}
		client, err := newModelHTTPClient(cfg, false, logger, "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client != nil {
			t.Error("expected nil client when Sidecar is nil")
		}
	})

	t.Run("returns client with defaults when Model is nil", func(t *testing.T) {
		cfg := &config.Config{Sidecar: &config.SidecarConfig{}}
		client, err := newModelHTTPClient(cfg, false, logger, "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client == nil {
			t.Fatal("expected non-nil client")
		}
		if client.Timeout != DefaultHTTPTimeout {
			t.Errorf("timeout = %v, want %v", client.Timeout, DefaultHTTPTimeout)
		}
	})

	t.Run("http URL without CA cert skips TLS config", func(t *testing.T) {
		cfg := &config.Config{
			Sidecar: &config.SidecarConfig{
				Model: &config.SidecarModelConfig{
					URL: "http://localhost:8080",
				},
			},
		}
		client, err := newModelHTTPClient(cfg, false, logger, "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client == nil {
			t.Fatal("expected non-nil client")
		}
	})

	t.Run("http URL with CA cert builds TLS config for multi-destination routing", func(t *testing.T) {
		previousToken := modelSACachedToken.Swap(nil)
		t.Cleanup(func() { modelSACachedToken.Store(previousToken) })
		model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		defer model.Close()
		kfp := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ProtoMajor != 2 {
				w.WriteHeader(http.StatusHTTPVersionNotSupported)
				return
			}
			if r.Header.Get("Authorization") != "Bearer test-sa-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusAccepted)
		}))
		kfp.EnableHTTP2 = true
		kfp.StartTLS()
		defer kfp.Close()
		for _, caSource := range []string{"secret", "service", "both", "absent"} {
			t.Run(caSource, func(t *testing.T) {
				secretDir := t.TempDir()
				files := map[string][]byte{
					"kfp_url":      []byte(kfp.URL),
					"kfp_sa_token": {},
				}
				kfpCA := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: kfp.Certificate().Raw})
				serviceCAPath := filepath.Join(t.TempDir(), "service-ca.crt")
				switch caSource {
				case "secret":
					files["ca_cert"] = kfpCA
				case "both":
					modelCA, err := os.ReadFile(writeProxyTestCACert(t))
					if err != nil {
						t.Fatal(err)
					}
					files["ca_cert"] = modelCA
				}
				if caSource == "service" || caSource == "both" {
					if err := os.WriteFile(serviceCAPath, kfpCA, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				for name, data := range files {
					if err := os.WriteFile(filepath.Join(secretDir, name), data, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				saTokenPath := filepath.Join(t.TempDir(), "token")
				if err := os.WriteFile(saTokenPath, []byte("test-sa-token"), 0o600); err != nil {
					t.Fatal(err)
				}
				cfg := &config.Config{Sidecar: &config.SidecarConfig{Model: &config.SidecarModelConfig{
					URL: model.URL, AuthSecretMountPath: secretDir,
				}}}
				client, err := newModelHTTPClient(cfg, false, logger, serviceCAPath)
				if err != nil {
					t.Fatalf("NewModelHTTPClient: %v", err)
				}
				t.Cleanup(client.CloseIdleConnections)
				if caSource == "both" {
					wantRoots, err := x509.SystemCertPool()
					if err != nil {
						t.Fatal(err)
					}
					if !wantRoots.AppendCertsFromPEM(kfpCA) || !wantRoots.AppendCertsFromPEM(files["ca_cert"]) {
						t.Fatal("failed to load test certificates")
					}
					got := client.Transport.(*http.Transport).TLSClientConfig.RootCAs
					if !got.Equal(wantRoots) {
						t.Fatal("model client must trust both configured CAs and system roots")
					}
				}
				target, err := url.Parse(model.URL)
				if err != nil {
					t.Fatal(err)
				}
				proxy := NewModelReverseProxy(target, client, logger, secretDir, saTokenPath, 0, 0)
				for _, useRef := range []bool{false, true} {
					req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
					wantStatus := http.StatusNoContent
					if useRef {
						req.Header.Set("Authorization", "Bearer kfp_sa_token:ref")
						wantStatus = http.StatusBadGateway
						if caSource != "absent" {
							wantStatus = http.StatusAccepted
						}
					}
					rr := httptest.NewRecorder()
					proxy.ServeHTTP(rr, req)
					if rr.Code != wantStatus {
						t.Fatalf("ref=%t: status = %d, want %d; body = %s", useRef, rr.Code, wantStatus, rr.Body.String())
					}
				}
			})
		}
	})

	t.Run("https URL with insecure_skip_verify", func(t *testing.T) {
		cfg := &config.Config{
			Sidecar: &config.SidecarConfig{
				Model: &config.SidecarModelConfig{
					URL:                "https://model.example.com",
					InsecureSkipVerify: true,
				},
			},
		}
		client, err := newModelHTTPClient(cfg, false, logger, "")
		if platform.IsFIPS() || fips140.Enabled() {
			if err == nil || client != nil || !strings.Contains(err.Error(), "FIPS") {
				t.Fatalf("expected FIPS rejection, got client %v and error %v", client, err)
			}
			return
		}
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client == nil {
			t.Fatal("expected non-nil client")
		}
	})
}

func TestModelHTTPClientToleratesUnavailableServiceCA(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	invalid := filepath.Join(dir, "invalid.pem")
	if err := os.WriteFile(invalid, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	loop := filepath.Join(dir, "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	secretDir := t.TempDir()
	modelCA := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(filepath.Join(secretDir, "ca_cert"), modelCA, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Sidecar: &config.SidecarConfig{Model: &config.SidecarModelConfig{
		URL: server.URL, AuthSecretMountPath: secretDir,
	}}}
	for _, path := range []string{invalid, dir, loop} {
		client, err := newModelHTTPClient(cfg, false, slog.Default(), path)
		if err != nil {
			t.Fatalf("optional service CA %q prevented startup: %v", path, err)
		}
		t.Cleanup(client.CloseIdleConnections)
		if client.Transport.(*http.Transport).TLSClientConfig.InsecureSkipVerify {
			t.Fatal("TLS verification must remain enabled")
		}
		resp, err := client.Get(server.URL)
		if err != nil {
			t.Fatalf("configured model CA stopped working with service CA %q: %v", path, err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("model response status = %d, want %d", resp.StatusCode, http.StatusNoContent)
		}
	}

	if err := os.WriteFile(filepath.Join(secretDir, "ca_cert"), []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newModelHTTPClient(cfg, false, slog.Default(), invalid); err == nil || !strings.Contains(err.Error(), "failed to parse Model CA certificate") {
		t.Fatalf("expected explicitly configured model CA to fail, got %v", err)
	}
}

func TestNewOCIHTTPClient(t *testing.T) {
	logger := slog.Default()

	t.Run("returns nil when config is nil", func(t *testing.T) {
		client, err := NewOCIHTTPClient(nil, false, logger)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client != nil {
			t.Error("expected nil client when config is nil")
		}
	})

	t.Run("returns nil when Sidecar is nil", func(t *testing.T) {
		cfg := &config.Config{}
		client, err := NewOCIHTTPClient(cfg, false, logger)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client != nil {
			t.Error("expected nil client when Sidecar is nil")
		}
	})

	t.Run("returns client with defaults when OCI is nil", func(t *testing.T) {
		cfg := &config.Config{Sidecar: &config.SidecarConfig{}}
		client, err := NewOCIHTTPClient(cfg, false, logger)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client == nil {
			t.Fatal("expected non-nil client")
		}
		if client.Timeout != DefaultHTTPTimeout {
			t.Errorf("timeout = %v, want %v", client.Timeout, DefaultHTTPTimeout)
		}
	})

	t.Run("uses custom timeout from OCI config", func(t *testing.T) {
		cfg := &config.Config{
			Sidecar: &config.SidecarConfig{
				OCI: &config.SidecarOCIConfig{
					HTTPTimeout: 60_000_000_000,
				},
			},
		}
		client, err := NewOCIHTTPClient(cfg, false, logger)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if client == nil {
			t.Fatal("expected non-nil client")
		}
	})
}

func TestBuildTLSConfig_LoadsCACert(t *testing.T) {
	t.Parallel()
	caPath := writeProxyTestCACert(t)
	tlsCfg, err := buildTLSConfig(caPath, false, slog.Default(), "test")
	if err != nil {
		t.Fatalf("buildTLSConfig: %v", err)
	}
	if tlsCfg == nil || tlsCfg.RootCAs == nil {
		t.Fatal("expected TLS config with RootCAs")
	}
}

func TestBuildTLSConfig_PreservesSystemRoots(t *testing.T) {
	t.Parallel()
	caPath, additionalCA := writeProxyTestCACert(t), writeProxyTestCACert(t)
	wantRoots, err := x509.SystemCertPool()
	if err != nil {
		t.Fatalf("SystemCertPool: %v", err)
	}
	for _, path := range []string{caPath, additionalCA} {
		caPEM, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !wantRoots.AppendCertsFromPEM(caPEM) {
			t.Fatal("failed to parse test CA")
		}
	}
	tlsCfg, err := buildTLSConfig(caPath, false, slog.Default(), "test", additionalCA)
	if err != nil {
		t.Fatalf("buildTLSConfig: %v", err)
	}
	if !tlsCfg.RootCAs.Equal(wantRoots) {
		t.Fatal("custom CA must extend the system trust store so other HTTPS destinations remain trusted")
	}
}

func writeProxyTestCACert(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "proxy-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	path := filepath.Join(t.TempDir(), "ca.crt")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	defer func() { _ = f.Close() }()
	if err := pem.Encode(f, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
		t.Fatalf("pem.Encode: %v", err)
	}
	return path
}

func TestGuardrailsHTTPClientRequiresConfiguredTLSAndRejectsRedirects(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != guardrails.NeMoPath {
			t.Error("guardrail client followed an upstream redirect")
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/unexpected", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	ca := filepath.Join(t.TempDir(), "ca-bundle.crt")
	settings := &config.SidecarGuardrailsConfig{
		Endpoint: "https://guardrails.system.svc:8443", Policy: guardrailstest.Settings().Policy,
		CACertPath: ca, TokenPath: "/var/run/secrets/evalhub/guardrails/token", Timeout: time.Second,
	}
	if _, err := NewGuardrailsHTTPClient(settings); !errors.Is(err, guardrails.ErrUnavailable) {
		t.Fatalf("missing CA error = %v", err)
	}
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	client, err := NewGuardrailsHTTPClient(settings)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	// The test server presents a loopback certificate. The production handler
	// supplies the Kubernetes Service URL rather than this test-only address.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+guardrails.NeMoPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("status = %d, want unfollowed redirect", res.StatusCode)
	}
}

func TestGuardrailsHTTPClientReportsInvalidConfiguration(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "invalid-ca.crt")
	if err := os.WriteFile(ca, []byte("not a PEM certificate"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, reason string
		change       func(*config.SidecarGuardrailsConfig)
	}{
		{"endpoint", "internal Kubernetes HTTPS Service origin", func(c *config.SidecarGuardrailsConfig) { c.Endpoint = "https://outside.invalid" }},
		{"policy", "policy requires a version and distinct flow names", func(c *config.SidecarGuardrailsConfig) { c.Policy.Version = "" }},
		{"missing token path", "CA and credential file paths are required", func(c *config.SidecarGuardrailsConfig) { c.TokenPath = "" }},
		{"timeout", "timeout must be between", func(c *config.SidecarGuardrailsConfig) { c.Timeout = 2 * guardrails.MaxTimeout }},
		{"invalid CA bundle", "contains no valid PEM certificates", func(*config.SidecarGuardrailsConfig) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := &config.SidecarGuardrailsConfig{
				Endpoint: guardrailstest.Settings().Endpoint, Policy: guardrailstest.Settings().Policy,
				CACertPath: ca, TokenPath: "service-account.jwt", Timeout: time.Second,
			}
			tc.change(settings)
			client, err := NewGuardrailsHTTPClient(settings)
			if client != nil || !errors.Is(err, guardrails.ErrUnavailable) || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("client=%v error=%v, want %q", client, err, tc.reason)
			}
		})
	}
}
