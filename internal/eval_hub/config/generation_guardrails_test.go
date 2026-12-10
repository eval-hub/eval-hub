package config_test

import (
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/guardrails"
	"github.com/eval-hub/eval-hub/internal/testhelpers/guardrailstest"
)

func TestGenerationGuardrailsConfig(t *testing.T) {
	t.Setenv(config.DevDeploymentEnv, "false")
	for _, tc := range []struct {
		name   string
		change func(*config.GenerationGuardrailsConfig)
	}{
		{"unrecognized mode", func(c *config.GenerationGuardrailsConfig) { c.Mode = "disabled" }},
		{"product bypass", func(c *config.GenerationGuardrailsConfig) { c.Mode = guardrails.DevBypass }},
		{"missing version", func(c *config.GenerationGuardrailsConfig) { c.Policy.Version = "" }},
		{"unrecognized checks API", func(c *config.GenerationGuardrailsConfig) { c.Policy.ChecksAPI = "unknown" }},
		{"missing input rail", func(c *config.GenerationGuardrailsConfig) { c.Policy.Input.Exfiltration = "" }},
		{"duplicated input rail", func(c *config.GenerationGuardrailsConfig) {
			c.Policy.Input.Exfiltration = c.Policy.Input.PromptInjection
		}},
		{"missing output rail", func(c *config.GenerationGuardrailsConfig) { c.Policy.Output.SensitiveData = "" }},
		{"missing CA", func(c *config.GenerationGuardrailsConfig) { c.CAConfigMap = "" }},
		{"excessive timeout", func(c *config.GenerationGuardrailsConfig) { c.Timeout = time.Hour }},
		{"invalid timeout", func(c *config.GenerationGuardrailsConfig) { c.Timeout = -time.Second }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := guardrailstest.Settings()
			tc.change(s)
			cfg := &config.GenerationConfig{Guardrails: s}
			if _, ok := cfg.EffectiveGuardrails(); ok {
				t.Fatal("invalid guardrail settings admitted")
			}
		})
	}
	cfg := &config.GenerationConfig{Guardrails: guardrailstest.Settings()}
	if resolved, ok := cfg.EffectiveGuardrails(); !ok || resolved.Mode != guardrails.Required || resolved.Timeout != guardrails.DefaultTimeout {
		t.Fatal("guardrail defaults not applied")
	}
}

func TestGuardrailsEndpointRequiresInternalTLSOrigin(t *testing.T) {
	for _, s := range []string{"https://nemo.test.svc", "https://nemo.test.svc:8443"} {
		if !config.ValidGuardrailsEndpoint(s) {
			t.Errorf("TLS Service origin rejected: %s", s)
		}
	}
	for _, s := range []string{"https://nemo.test.svc:0", "https://nemo.test.svc:65536", "https://nemo.test.svc:", "http://nemo.test.svc", "https://user@nemo.test.svc",
		"https://nemo.test.svc.evil.example", "https://nemo.test.svc?", "https://nemo.test.svc#", "https://nemo.test.svc/check", "https://127.0.0.1:8443"} {
		if config.ValidGuardrailsEndpoint(s) {
			t.Errorf("untrusted origin accepted: %s", s)
		}
	}
}
