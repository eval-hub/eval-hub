package guardrailstest

import (
	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/guardrails"
)

// Settings returns syntactically valid settings with test-only
// flow identifiers. This fixture does not require any Kubernetes resources.
func Settings() *config.GenerationGuardrailsConfig {
	return &config.GenerationGuardrailsConfig{
		Endpoint: "https://guardrails.system.svc:8443", CAConfigMap: "guardrails-ca",
		Policy: guardrails.Policy{
			Version: "fixture-v1",
			Input: guardrails.InputRails{
				Language: "language", PromptInjection: "injection", Exfiltration: "exfiltration", TopicRelevance: "topic",
			},
			Output: guardrails.OutputRails{ContentSafety: "safety", SensitiveData: "sensitive data"},
		},
	}
}
