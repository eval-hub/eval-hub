package config

import (
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/eval-hub/eval-hub/internal/guardrails"
	"k8s.io/apimachinery/pkg/util/validation"
)

// DevDeploymentEnv independently designates a development deployment. Setting
// only generation.guardrails.mode cannot disable checks in a product deployment.
const DevDeploymentEnv = "EVALHUB_DEV_DEPLOYMENT"

// GenerationGuardrailsConfig is operator-owned. Endpoint also identifies the
// dedicated token audience. CAConfigMap is in the generation Job namespace.
type GenerationGuardrailsConfig struct {
	Mode        string            `mapstructure:"mode"`
	Endpoint    string            `mapstructure:"endpoint"`
	Policy      guardrails.Policy `mapstructure:"policy"`
	CAConfigMap string            `mapstructure:"ca_config_map"`
	Timeout     time.Duration     `mapstructure:"timeout"`
}

// EffectiveGuardrails checks admission wiring without contacting Kubernetes or
// NeMo. This check is separate from startup validation so existing jobs remain
// accessible when deployment wiring is missing or invalid.
func (c *GenerationConfig) EffectiveGuardrails() (GenerationGuardrailsConfig, bool) {
	if c == nil || c.Guardrails == nil {
		return GenerationGuardrailsConfig{}, false
	}
	settings := *c.Guardrails
	if settings.Mode == "" {
		settings.Mode = guardrails.Required
	}
	if settings.Mode == guardrails.DevBypass && os.Getenv(DevDeploymentEnv) == "true" {
		return GenerationGuardrailsConfig{Mode: guardrails.DevBypass}, true
	}
	if settings.Timeout == 0 {
		settings.Timeout = guardrails.DefaultTimeout
	}
	if settings.Mode != guardrails.Required || !settings.Policy.Valid() ||
		!ValidGuardrailsEndpoint(settings.Endpoint) || len(validation.IsDNS1123Subdomain(settings.CAConfigMap)) != 0 ||
		settings.Timeout < time.Millisecond || settings.Timeout > guardrails.MaxTimeout {
		return GenerationGuardrailsConfig{}, false
	}
	return settings, true
}

// ValidGuardrailsEndpoint accepts a TLS origin for an internal Kubernetes
// Service. The sidecar appends the one supported check path itself.
func ValidGuardrailsEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Path != "" || u.RawPath != "" ||
		u.RawQuery != "" || u.ForceQuery || strings.Contains(endpoint, "#") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	host := strings.Split(u.Hostname(), ".")
	if len(host) != 3 || host[2] != "svc" || len(validation.IsDNS1035Label(host[0])) != 0 || len(validation.IsDNS1123Label(host[1])) != 0 {
		return false
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		return err == nil && port > 0
	}
	return true
}

// SidecarGuardrailsConfig holds the authenticated route settings written only
// for required-mode generation pods. Paths point to sidecar-only projections.
type SidecarGuardrailsConfig struct {
	Endpoint   string            `json:"endpoint"`
	Policy     guardrails.Policy `json:"policy"`
	TokenPath  string            `json:"token_path"`
	CACertPath string            `json:"ca_cert_path"`
	Timeout    time.Duration     `json:"timeout"`
}
