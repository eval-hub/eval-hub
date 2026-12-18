package config_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
)

func TestSidecarModelRetryBackoffDuration(t *testing.T) {
	cases := []struct {
		name    string
		model   *config.SidecarModelConfig
		want    time.Duration
		wantErr bool
	}{
		{"nil model defaults", nil, 5 * time.Second, false},
		{"unset field defaults", &config.SidecarModelConfig{}, 5 * time.Second, false},
		{"explicit zero is immediate", &config.SidecarModelConfig{RetryBackoffSeconds: ptr(0)}, 0, false},
		{"ordinary positive", &config.SidecarModelConfig{RetryBackoffSeconds: ptr(10)}, 10 * time.Second, false},
		{"negative rejected", &config.SidecarModelConfig{RetryBackoffSeconds: ptr(-1)}, 0, true},
		{
			// 10_000_000_000 seconds fits int on 64-bit targets, but
			// seconds * time.Second overflows time.Duration to a
			// negative value — it must be rejected, not wrapped.
			"overflow-large rejected",
			&config.SidecarModelConfig{RetryBackoffSeconds: ptr(10_000_000_000)},
			0,
			true,
		},
		{
			"maximum accepted",
			&config.SidecarModelConfig{RetryBackoffSeconds: ptr(int(config.MaxRetryBackoffSeconds))},
			time.Duration(config.MaxRetryBackoffSeconds) * time.Second,
			false,
		},
		{
			"above maximum rejected",
			&config.SidecarModelConfig{RetryBackoffSeconds: ptr(int(config.MaxRetryBackoffSeconds) + 1)},
			0,
			true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.model.RetryBackoffDuration()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("RetryBackoffDuration() = %v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("RetryBackoffDuration() error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("RetryBackoffDuration() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSidecarModelRetryMaxAttemptsValue(t *testing.T) {
	if got := (*config.SidecarModelConfig)(nil).RetryMaxAttemptsValue(); got != 3 {
		t.Fatalf("nil model attempts = %d, want 3 (default)", got)
	}
	if got := (&config.SidecarModelConfig{}).RetryMaxAttemptsValue(); got != 3 {
		t.Fatalf("unset attempts = %d, want 3 (default)", got)
	}
	if got := (&config.SidecarModelConfig{RetryMaxAttempts: ptr(0)}).RetryMaxAttemptsValue(); got != 0 {
		t.Fatalf("explicit zero attempts = %d, want 0 (disabled)", got)
	}
	if got := (&config.SidecarModelConfig{RetryMaxAttempts: ptr(7)}).RetryMaxAttemptsValue(); got != 7 {
		t.Fatalf("explicit attempts = %d, want 7", got)
	}
}

func ptr[T any](v T) *T { return &v }

func TestMLFlowConfigEffectiveTrackingURI(t *testing.T) {
	tests := []struct {
		name   string
		config *config.MLFlowConfig
		want   string
	}{
		{name: "nil config", config: nil},
		{name: "blank URI", config: &config.MLFlowConfig{TrackingURI: " \t\n"}},
		{
			name:   "trimmed URI",
			config: &config.MLFlowConfig{TrackingURI: "  http://mlflow.example:5000  "},
			want:   "http://mlflow.example:5000",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.config.EffectiveTrackingURI(); got != tc.want {
				t.Fatalf("EffectiveTrackingURI() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestIsOTELEnabled(t *testing.T) {
	t.Run("nil config returns false", func(t *testing.T) {
		var c *config.Config
		if c.IsOTELEnabled() {
			t.Error("IsOTELEnabled() on nil config should return false")
		}
	})
	t.Run("nil OTEL returns false", func(t *testing.T) {
		c := &config.Config{}
		if c.IsOTELEnabled() {
			t.Error("IsOTELEnabled() with nil OTEL should return false")
		}
	})
	t.Run("OTEL disabled returns false", func(t *testing.T) {
		c := &config.Config{OTEL: &config.OTELConfig{Enabled: false}}
		if c.IsOTELEnabled() {
			t.Error("IsOTELEnabled() with Enabled=false should return false")
		}
	})
	t.Run("OTEL enabled returns true", func(t *testing.T) {
		c := &config.Config{OTEL: &config.OTELConfig{Enabled: true}}
		if !c.IsOTELEnabled() {
			t.Error("IsOTELEnabled() with Enabled=true should return true")
		}
	})
}

func TestIsPrometheusEnabled(t *testing.T) {
	t.Run("nil config returns false", func(t *testing.T) {
		var c *config.Config
		if c.IsPrometheusEnabled() {
			t.Error("IsPrometheusEnabled() on nil config should return false")
		}
	})
	t.Run("nil Prometheus returns false", func(t *testing.T) {
		c := &config.Config{}
		if c.IsPrometheusEnabled() {
			t.Error("IsPrometheusEnabled() with nil Prometheus should return false")
		}
	})
	t.Run("Prometheus disabled returns false", func(t *testing.T) {
		c := &config.Config{Prometheus: &config.PrometheusConfig{Enabled: false}}
		if c.IsPrometheusEnabled() {
			t.Error("IsPrometheusEnabled() with Enabled=false should return false")
		}
	})
	t.Run("Prometheus enabled returns true", func(t *testing.T) {
		c := &config.Config{Prometheus: &config.PrometheusConfig{Enabled: true}}
		if !c.IsPrometheusEnabled() {
			t.Error("IsPrometheusEnabled() with Enabled=true should return true")
		}
	})
}

func TestIsOTELMetricsEnabled(t *testing.T) {
	t.Run("nil config returns false", func(t *testing.T) {
		var c *config.Config
		if c.IsOTELMetricsEnabled() {
			t.Error("IsOTELMetricsEnabled() on nil config should return false")
		}
	})
	t.Run("OTEL disabled returns false", func(t *testing.T) {
		c := &config.Config{OTEL: &config.OTELConfig{Enabled: false, EnableMetrics: true}}
		if c.IsOTELMetricsEnabled() {
			t.Error("expected false when OTEL disabled")
		}
	})
	t.Run("metrics disabled returns false", func(t *testing.T) {
		c := &config.Config{OTEL: &config.OTELConfig{Enabled: true, EnableMetrics: false}}
		if c.IsOTELMetricsEnabled() {
			t.Error("expected false when EnableMetrics is false")
		}
	})
	t.Run("OTEL and metrics enabled returns true", func(t *testing.T) {
		c := &config.Config{OTEL: &config.OTELConfig{Enabled: true, EnableMetrics: true}}
		if !c.IsOTELMetricsEnabled() {
			t.Error("expected true when OTEL and metrics enabled")
		}
	})
}

func TestIsOTELLogsEnabled(t *testing.T) {
	t.Run("nil config returns false", func(t *testing.T) {
		var c *config.Config
		if c.IsOTELLogsEnabled() {
			t.Error("expected false")
		}
	})
	t.Run("logs disabled returns false", func(t *testing.T) {
		c := &config.Config{OTEL: &config.OTELConfig{Enabled: true, EnableLogs: false}}
		if c.IsOTELLogsEnabled() {
			t.Error("expected false when EnableLogs is false")
		}
	})
	t.Run("OTEL and logs enabled returns true", func(t *testing.T) {
		c := &config.Config{OTEL: &config.OTELConfig{Enabled: true, EnableLogs: true}}
		if !c.IsOTELLogsEnabled() {
			t.Error("expected true")
		}
	})
}

func TestIsOTELJobContainerLogsEnabled(t *testing.T) {
	t.Run("container logs without enable_logs returns false", func(t *testing.T) {
		c := &config.Config{OTEL: &config.OTELConfig{Enabled: true, EnableJobContainerLogs: true}}
		if c.IsOTELJobContainerLogsEnabled() {
			t.Error("expected false without enable_logs")
		}
	})
	t.Run("all flags enabled returns true", func(t *testing.T) {
		c := &config.Config{OTEL: &config.OTELConfig{Enabled: true, EnableLogs: true, EnableJobContainerLogs: true}}
		if !c.IsOTELJobContainerLogsEnabled() {
			t.Error("expected true")
		}
	})
}

func TestIsOTELStorageScansEnabled(t *testing.T) {
	t.Run("OTEL off returns false", func(t *testing.T) {
		c := &config.Config{OTEL: &config.OTELConfig{Enabled: false, DisableDatabaseOTELScans: false}}
		if c.IsOTELStorageScansEnabled() {
			t.Error("expected false when OTEL disabled")
		}
	})
	t.Run("OTEL on and scans disabled returns false", func(t *testing.T) {
		c := &config.Config{OTEL: &config.OTELConfig{Enabled: true, DisableDatabaseOTELScans: true}}
		if c.IsOTELStorageScansEnabled() {
			t.Error("expected false when DisableDatabaseOTELScans")
		}
	})
	t.Run("OTEL on and scans not disabled returns true", func(t *testing.T) {
		c := &config.Config{OTEL: &config.OTELConfig{Enabled: true, DisableDatabaseOTELScans: false}}
		if !c.IsOTELStorageScansEnabled() {
			t.Error("expected true when OTEL enabled and scans allowed")
		}
	})
}

func TestRequiresIdentityHeaders(t *testing.T) {
	t.Run("nil config returns false", func(t *testing.T) {
		var c *config.Config
		if c.RequiresIdentityHeaders() {
			t.Error("nil config")
		}
	})
	t.Run("nil service returns false", func(t *testing.T) {
		c := &config.Config{}
		if c.RequiresIdentityHeaders() {
			t.Error("nil Service")
		}
	})
	t.Run("local mode returns false", func(t *testing.T) {
		c := &config.Config{Service: &config.ServiceConfig{LocalMode: true}}
		if c.RequiresIdentityHeaders() {
			t.Error("LocalMode")
		}
	})
	t.Run("cluster mode returns true", func(t *testing.T) {
		c := &config.Config{Service: &config.ServiceConfig{LocalMode: false}}
		if !c.RequiresIdentityHeaders() {
			t.Error("expected true")
		}
	})
}

func TestServiceConfig_TLS(t *testing.T) {
	t.Run("TLSEnabled false when incomplete", func(t *testing.T) {
		cases := []*config.ServiceConfig{
			{TLSCertFile: "", TLSKeyFile: ""},
			{TLSCertFile: "/c", TLSKeyFile: ""},
			{TLSCertFile: "", TLSKeyFile: "/k"},
		}
		for _, c := range cases {
			if c.TLSEnabled() {
				t.Errorf("TLSEnabled() = true for %#v", c)
			}
		}
	})
	t.Run("TLSEnabled true when both set", func(t *testing.T) {
		c := &config.ServiceConfig{TLSCertFile: "/c", TLSKeyFile: "/k"}
		if !c.TLSEnabled() {
			t.Error("expected true")
		}
	})
	t.Run("ValidateTLSConfig nil error when both or neither", func(t *testing.T) {
		if err := (&config.ServiceConfig{}).ValidateTLSConfig(); err != nil {
			t.Errorf("empty: %v", err)
		}
		if err := (&config.ServiceConfig{TLSCertFile: "/c", TLSKeyFile: "/k"}).ValidateTLSConfig(); err != nil {
			t.Errorf("both: %v", err)
		}
	})
	t.Run("ValidateTLSConfig error when partial", func(t *testing.T) {
		if err := (&config.ServiceConfig{TLSCertFile: "/c"}).ValidateTLSConfig(); err == nil {
			t.Error("cert only: want error")
		}
		if err := (&config.ServiceConfig{TLSKeyFile: "/k"}).ValidateTLSConfig(); err == nil {
			t.Error("key only: want error")
		}
	})
}

func TestServiceConfig_HTTP(t *testing.T) {
	t.Run("EffectiveReadHeaderTimeout default", func(t *testing.T) {
		var c *config.ServiceConfig
		if got := c.EffectiveReadHeaderTimeout(); got != 15*time.Second {
			t.Errorf("nil ServiceConfig: got %v", got)
		}
		if got := (&config.ServiceConfig{}).EffectiveReadHeaderTimeout(); got != 15*time.Second {
			t.Errorf("empty: got %v", got)
		}
	})
	t.Run("EffectiveReadHeaderTimeout explicit", func(t *testing.T) {
		c := &config.ServiceConfig{ReadHeaderTimeout: 3 * time.Second}
		if got := c.EffectiveReadHeaderTimeout(); got != 3*time.Second {
			t.Errorf("got %v", got)
		}
	})
	t.Run("EffectiveReadWriteIdleTimeout defaults", func(t *testing.T) {
		var c *config.ServiceConfig
		if got := c.EffectiveReadTimeout(); got != 15*time.Second {
			t.Errorf("ReadTimeout nil: got %v", got)
		}
		if got := c.EffectiveWriteTimeout(); got != 15*time.Second {
			t.Errorf("WriteTimeout nil: got %v", got)
		}
		if got := c.EffectiveIdleTimeout(); got != 60*time.Second {
			t.Errorf("IdleTimeout nil: got %v", got)
		}
		empty := &config.ServiceConfig{}
		if got := empty.EffectiveReadTimeout(); got != 15*time.Second {
			t.Errorf("ReadTimeout empty: got %v", got)
		}
		if got := empty.EffectiveWriteTimeout(); got != 15*time.Second {
			t.Errorf("WriteTimeout empty: got %v", got)
		}
		if got := empty.EffectiveIdleTimeout(); got != 60*time.Second {
			t.Errorf("IdleTimeout empty: got %v", got)
		}
	})
	t.Run("EffectiveReadWriteIdleTimeout explicit", func(t *testing.T) {
		c := &config.ServiceConfig{
			ReadTimeout:  30 * time.Second,
			WriteTimeout: 45 * time.Second,
			IdleTimeout:  120 * time.Second,
		}
		if c.EffectiveReadTimeout() != 30*time.Second || c.EffectiveWriteTimeout() != 45*time.Second || c.EffectiveIdleTimeout() != 120*time.Second {
			t.Errorf("got read=%v write=%v idle=%v", c.EffectiveReadTimeout(), c.EffectiveWriteTimeout(), c.EffectiveIdleTimeout())
		}
	})
	t.Run("EffectiveMaxHeaderBytes", func(t *testing.T) {
		var c *config.ServiceConfig
		if got := c.EffectiveMaxHeaderBytes(); got != http.DefaultMaxHeaderBytes {
			t.Errorf("nil: got %d want %d", got, http.DefaultMaxHeaderBytes)
		}
		if got := (&config.ServiceConfig{}).EffectiveMaxHeaderBytes(); got != http.DefaultMaxHeaderBytes {
			t.Errorf("empty: got %d want %d", got, http.DefaultMaxHeaderBytes)
		}
		if got := (&config.ServiceConfig{MaxHeaderBytes: 8192}).EffectiveMaxHeaderBytes(); got != 8192 {
			t.Errorf("explicit: got %d", got)
		}
	})
	t.Run("EffectiveMaxRequestBodyBytes", func(t *testing.T) {
		var c *config.ServiceConfig
		if got := c.EffectiveMaxRequestBodyBytes(); got != config.DefaultMaxRequestBodyBytes {
			t.Errorf("nil: got %d", got)
		}
		if got := (&config.ServiceConfig{}).EffectiveMaxRequestBodyBytes(); got != config.DefaultMaxRequestBodyBytes {
			t.Errorf("zero: got %d", got)
		}
		if got := (&config.ServiceConfig{MaxRequestBodyBytes: -1}).EffectiveMaxRequestBodyBytes(); got != -1 {
			t.Errorf("unlimited: got %d", got)
		}
		if got := (&config.ServiceConfig{MaxRequestBodyBytes: 1024}).EffectiveMaxRequestBodyBytes(); got != 1024 {
			t.Errorf("explicit: got %d", got)
		}
	})
	t.Run("EffectiveMaxLogResponseBytes", func(t *testing.T) {
		var c *config.ServiceConfig
		if got := c.EffectiveMaxLogResponseBytes(); got != config.DefaultMaxLogResponseBytes {
			t.Errorf("nil: got %d", got)
		}
		if got := (&config.ServiceConfig{}).EffectiveMaxLogResponseBytes(); got != config.DefaultMaxLogResponseBytes {
			t.Errorf("zero: got %d", got)
		}
		if got := (&config.ServiceConfig{MaxLogResponseBytes: -1}).EffectiveMaxLogResponseBytes(); got != -1 {
			t.Errorf("unlimited: got %d", got)
		}
		if got := (&config.ServiceConfig{MaxLogResponseBytes: 1024}).EffectiveMaxLogResponseBytes(); got != 1024 {
			t.Errorf("explicit: got %d", got)
		}
	})
	t.Run("EffectiveLogStreamTimeout", func(t *testing.T) {
		var c *config.ServiceConfig
		if got := c.EffectiveLogStreamTimeout(); got != config.DefaultLogStreamTimeout {
			t.Errorf("nil: got %v", got)
		}
		if got := (&config.ServiceConfig{}).EffectiveLogStreamTimeout(); got != config.DefaultLogStreamTimeout {
			t.Errorf("zero: got %v", got)
		}
		if got := (&config.ServiceConfig{LogStreamTimeout: 10 * time.Minute}).EffectiveLogStreamTimeout(); got != 10*time.Minute {
			t.Errorf("explicit: got %v", got)
		}
	})
	t.Run("ValidateHTTPConfig", func(t *testing.T) {
		if err := (&config.ServiceConfig{}).ValidateHTTPConfig(); err != nil {
			t.Errorf("empty: %v", err)
		}
		if err := (&config.ServiceConfig{ReadTimeout: -1}).ValidateHTTPConfig(); err == nil {
			t.Error("negative read_timeout: want error")
		}
		if err := (&config.ServiceConfig{WriteTimeout: -1}).ValidateHTTPConfig(); err == nil {
			t.Error("negative write_timeout: want error")
		}
		if err := (&config.ServiceConfig{IdleTimeout: -1}).ValidateHTTPConfig(); err == nil {
			t.Error("negative idle_timeout: want error")
		}
		if err := (&config.ServiceConfig{ReadHeaderTimeout: -1}).ValidateHTTPConfig(); err == nil {
			t.Error("negative readheader: want error")
		}
		if err := (&config.ServiceConfig{MaxHeaderBytes: -1}).ValidateHTTPConfig(); err == nil {
			t.Error("negative max_header_bytes: want error")
		}
		if err := (&config.ServiceConfig{MaxRequestBodyBytes: -2}).ValidateHTTPConfig(); err == nil {
			t.Error("max body < -1: want error")
		}
		if err := (&config.ServiceConfig{MaxLogResponseBytes: -2}).ValidateHTTPConfig(); err == nil {
			t.Error("max log response < -1: want error")
		}
		if err := (&config.ServiceConfig{MaxLogResponseBytes: -1}).ValidateHTTPConfig(); err != nil {
			t.Errorf("max log response -1 should be valid: %v", err)
		}
		if err := (&config.ServiceConfig{LogStreamTimeout: -1}).ValidateHTTPConfig(); err == nil {
			t.Error("negative log_stream_timeout: want error")
		}
		if err := (&config.ServiceConfig{Init: config.ServiceInitConfig{TestDataTimeout: -1}}).ValidateHTTPConfig(); err == nil {
			t.Error("negative init.test_data_timeout: want error")
		}
		if err := (&config.ServiceConfig{Init: config.ServiceInitConfig{TestDataSizeLimit: "20Gi"}}).ValidateHTTPConfig(); err != nil {
			t.Errorf("valid init.test_data_size_limit: %v", err)
		}
		for _, invalid := range []string{"20GB", "banana", "0", "-5Gi"} {
			cfg := &config.ServiceConfig{Init: config.ServiceInitConfig{TestDataSizeLimit: invalid}}
			err := cfg.ValidateHTTPConfig()
			if err == nil || !strings.Contains(err.Error(), "test_data_size_limit") {
				t.Errorf("invalid init.test_data_size_limit %q: want error naming the key, got: %v", invalid, err)
			}
		}
	})
}
