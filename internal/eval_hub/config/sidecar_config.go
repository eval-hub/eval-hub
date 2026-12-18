package config

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"time"
)

// Duration wraps time.Duration with human-readable JSON unmarshalling (e.g. "5m", "2h").
type Duration struct {
	time.Duration
}

func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.String())
}

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	var err error
	d.Duration, err = time.ParseDuration(s)
	return err
}

const (
	DefaultSidecarPort    = 8080
	DefaultSidecarBaseURL = "http://localhost:8080"
)

type SidecarConfig struct {
	Guardrails       *SidecarGuardrailsConfig `mapstructure:"-" json:"guardrails,omitempty"`
	LocalMode        bool                     `mapstructure:"local_mode,omitempty" json:"local_mode,omitempty"`
	Local            *LocalConfig             `mapstructure:"local,omitempty" json:"local,omitempty"`
	BaseURL          string                   `mapstructure:"base_url,omitempty" json:"base_url,omitempty"`
	Port             int32                    `mapstructure:"-" json:"-"` // derived from BaseURL by ResolvePort; never serialised
	EvalHub          *EvalHubClientConfig     `mapstructure:"eval_hub" json:"eval_hub,omitempty"`
	MLFlow           *SidecarMLFlowConfig     `mapstructure:"mlflow,omitempty" json:"mlflow,omitempty"`
	OCI              *SidecarOCIConfig        `mapstructure:"oci,omitempty" json:"oci,omitempty"`
	Model            *SidecarModelConfig      `mapstructure:"model,omitempty" json:"model,omitempty"`
	InitContainer    *InitContainerConfig     `mapstructure:"init_container,omitempty" json:"init_container,omitempty"`
	SidecarContainer *SidecarContainerConfig  `mapstructure:"sidecar_container,omitempty" json:"sidecar_container,omitempty"`
	OTEL             *OTELConfig              `mapstructure:"otel,omitempty" json:"otel,omitempty"`
}

// LocalConfig holds local-mode-only tuning knobs. Ignored when LocalMode is false.
// All fields are optional; zero values fall back to defaults.
type LocalConfig struct {
	JobCacheSweepInterval Duration `mapstructure:"job_cache_sweep_interval,omitempty" json:"job_cache_sweep_interval,omitempty"`
	JobCacheEntryTTL      Duration `mapstructure:"job_cache_entry_ttl,omitempty" json:"job_cache_entry_ttl,omitempty"`
}

// InitContainerConfig holds metadata written by eval-hub for the init container phase.
// The sidecar reads this at startup to configure init-container-specific behaviour.
type InitContainerConfig struct {
	IsGitJob bool `mapstructure:"is_git_job,omitempty" json:"is_git_job,omitempty"`
}

// EffectiveBaseURL returns BaseURL if non-empty, otherwise DefaultSidecarBaseURL.
func (sc *SidecarConfig) EffectiveBaseURL() string {
	if sc.BaseURL != "" {
		return sc.BaseURL
	}
	return DefaultSidecarBaseURL
}

// ResolvePort extracts the listen port from BaseURL and stores it in Port.
// When BaseURL is empty both fields are left at their zero values; each
// consumer module is responsible for falling back to the defaults.
// A non-empty BaseURL must use http/https, include a hostname, and carry
// an explicit port (required for Kubernetes probe/container port alignment).
// Call once after loading config to fail fast on malformed URLs.
func (sc *SidecarConfig) ResolvePort() error {
	if sc.BaseURL == "" {
		return nil
	}
	u, err := url.Parse(sc.BaseURL)
	if err != nil {
		return fmt.Errorf("invalid sidecar base URL %q: %w", sc.BaseURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("sidecar base URL %q must use http or https scheme", sc.BaseURL)
	}
	if u.Hostname() == "" {
		return fmt.Errorf("sidecar base URL %q must include a hostname", sc.BaseURL)
	}
	portStr := u.Port()
	if portStr == "" {
		return fmt.Errorf("sidecar base URL %q must include an explicit port", sc.BaseURL)
	}
	port, err := strconv.ParseInt(portStr, 10, 32)
	if err != nil {
		return fmt.Errorf("invalid port in sidecar base URL %q: %w", sc.BaseURL, err)
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("sidecar port %d out of range (1-65535)", port)
	}
	sc.Port = int32(port)
	return nil
}

// SidecarModelConfig holds the model credential-injection proxy settings written into
// sidecar_config.json. The sidecar reads this at startup to configure the model reverse
// proxy: URL is the model endpoint; AuthSecretMountPath is where the sidecar mounts the
// model credential secret. The adapter container only sees the ephemeral ref secret
// with placeholder values like "api-key:ref".
type SidecarModelConfig struct {
	URL                 string        `mapstructure:"url,omitempty" json:"url,omitempty"`
	AuthSecretMountPath string        `mapstructure:"auth_secret_mount_path,omitempty" json:"auth_secret_mount_path,omitempty"`
	HTTPTimeout         time.Duration `mapstructure:"http_timeout,omitempty" json:"http_timeout,omitempty"`
	InsecureSkipVerify  bool          `mapstructure:"insecure_skip_verify,omitempty" json:"insecure_skip_verify,omitempty"`
	// UseDefaultAPIKey selects the mounted api-key for generation requests with no Authorization.
	UseDefaultAPIKey bool `mapstructure:"use_default_api_key,omitempty" json:"use_default_api_key,omitempty"`
	// RetryMaxAttempts is the number of retries after the initial attempt for
	// transient upstream errors (HTTP 500, 502, 503, 504, 429) on inference
	// requests. Nil applies the default (3); an explicit 0 disables retry.
	RetryMaxAttempts *int `mapstructure:"retry_max_attempts,omitempty" json:"retry_max_attempts,omitempty"`
	// RetryBackoffSeconds is the base delay in seconds for exponential backoff
	// between retries (e.g. 5 produces waits of 5s, 10s, 20s). Nil applies the
	// default (5); an explicit 0 retries immediately; each field defaults
	// independently.
	RetryBackoffSeconds *int `mapstructure:"retry_backoff_seconds,omitempty" json:"retry_backoff_seconds,omitempty"`
}

// DefaultRetryMaxAttempts is the retry count applied when RetryMaxAttempts is nil.
const DefaultRetryMaxAttempts = 3

// DefaultRetryBackoff is the base backoff applied when RetryBackoffSeconds is nil.
const DefaultRetryBackoff = 5 * time.Second

// MaxRetryBackoffSeconds is the largest retry_backoff_seconds that cannot
// overflow time.Duration when converted: seconds * time.Second must stay
// within int64 nanoseconds. Values above it are rejected rather than
// silently wrapping to a negative duration, which the retry loop would
// misread as an immediate retry.
const MaxRetryBackoffSeconds = int64(math.MaxInt64 / int64(time.Second))

// RetryBackoffDuration returns the retry base backoff: the default when the
// field is unset, an explicit 0 (immediate retries) when set to zero, and an
// error for negative values or values whose conversion would overflow
// time.Duration.
func (m *SidecarModelConfig) RetryBackoffDuration() (time.Duration, error) {
	if m == nil || m.RetryBackoffSeconds == nil {
		return DefaultRetryBackoff, nil
	}
	seconds := int64(*m.RetryBackoffSeconds)
	if seconds < 0 {
		return 0, fmt.Errorf("retry_backoff_seconds must not be negative, got %d", seconds)
	}
	if seconds > MaxRetryBackoffSeconds {
		return 0, fmt.Errorf("retry_backoff_seconds %d exceeds the maximum %d", seconds, MaxRetryBackoffSeconds)
	}
	return time.Duration(seconds) * time.Second, nil
}

// RetryMaxAttemptsValue returns the configured retry count: the default when
// the field is unset, and the explicit value (including 0, which disables
// retry) when set.
func (m *SidecarModelConfig) RetryMaxAttemptsValue() int {
	if m == nil || m.RetryMaxAttempts == nil {
		return DefaultRetryMaxAttempts
	}
	return *m.RetryMaxAttempts
}

// SidecarOCIConfig holds optional TLS/timeout overrides for the OCI registry HTTP client.
// Whether the OCI reverse proxy runs is determined from the job spec (exports.oci), not from
// the presence of this block; when nil, the sidecar uses defaults for registry TLS.
type SidecarOCIConfig struct {
	// PushTimeout bounds the API service's complete registry publication.
	PushTimeout time.Duration `mapstructure:"push_timeout,omitempty" json:"push_timeout,omitempty" validate:"gte=0"`
	CACertPath  string        `mapstructure:"ca_cert_path,omitempty" json:"ca_cert_path,omitempty"` // optional PEM CA for registry TLS
	HTTPTimeout time.Duration `mapstructure:"http_timeout,omitempty" json:"http_timeout,omitempty"` // HTTP client timeout for registry requests (e.g. 30s)
}

type EvalHubClientConfig struct {
	BaseURL            string        `mapstructure:"base_url,omitempty" json:"base_url,omitempty"` // eval-hub API base (sidecar proxy upstream)
	HTTPTimeout        time.Duration `mapstructure:"http_timeout" json:"http_timeout,omitempty"`
	CACertPath         string        `mapstructure:"ca_cert_path,omitempty" json:"ca_cert_path,omitempty"`
	InsecureSkipVerify bool          `mapstructure:"insecure_skip_verify,omitempty" json:"insecure_skip_verify,omitempty"`
	Token              string        `mapstructure:"token,omitempty" json:"-"`
	TokenCacheTimeout  time.Duration `mapstructure:"token_cache_timeout" json:"token_cache_timeout,omitempty"`
	TLSConfig          *tls.Config   `json:"-"` // set at runtime, not from config file
}

// SidecarMLFlowConfig holds sidecar-specific MLflow settings (e.g. token cache TTL).
// CACertPath may also be set under sidecar.mlflow in YAML; when writing sidecar_config.json
// for job pods, that field is overwritten from the operator-merged MLflow CA bundle
// ({instance}-mlflow-ca-bundle), falling back to top-level mlflow.ca_cert_path /
// MLFLOW_CA_CERT_PATH, then the service-serving CA. TLS verification is always enabled
// for MLflow; use CACertPath for custom CAs.
type SidecarMLFlowConfig struct {
	TrackingURI       string        `mapstructure:"tracking_uri,omitempty" json:"tracking_uri,omitempty"`
	TokenPath         string        `mapstructure:"token_path,omitempty" json:"token_path,omitempty"`
	Workspace         string        `mapstructure:"workspace,omitempty" json:"workspace,omitempty"`
	TokenCacheTimeout time.Duration `mapstructure:"token_cache_timeout" json:"token_cache_timeout,omitempty"`
	HTTPTimeout       time.Duration `mapstructure:"http_timeout" json:"http_timeout,omitempty"`
	CACertPath        string        `mapstructure:"ca_cert_path,omitempty" json:"ca_cert_path,omitempty"`
}

type ServiceAccountConfig struct {
	Path     string `mapstructure:"path,omitempty"`
	FileName string `mapstructure:"file_name,omitempty"`
}

type SidecarContainerConfig struct {
	Image     string                `mapstructure:"image,omitempty" json:"image,omitempty"`
	Resources *ResourceRequirements `mapstructure:"resources,omitempty" json:"resources,omitempty"`
}

type ResourceRequirements struct {
	Requests *ResourceRequirementDef `mapstructure:"requests,omitempty" json:"requests,omitempty"`
	Limits   *ResourceRequirementDef `mapstructure:"limits,omitempty" json:"limits,omitempty"`
}

type ResourceRequirementDef struct {
	CPU    string `mapstructure:"cpu,omitempty" json:"cpu,omitempty"`
	Memory string `mapstructure:"memory,omitempty" json:"memory,omitempty"`
}

// ModelRetrySettings resolves and validates the retry settings together.
func (m *SidecarModelConfig) ModelRetrySettings() (int, time.Duration, error) {
	attempts := m.RetryMaxAttemptsValue()
	if attempts < 0 {
		return 0, 0, fmt.Errorf("retry_max_attempts must not be negative, got %d", attempts)
	}
	backoff, err := m.RetryBackoffDuration()
	return attempts, backoff, err
}
