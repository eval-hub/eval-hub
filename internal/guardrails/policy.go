// Package guardrails implements the fixed transport and decision contract for
// collection-generation safety checks.
package guardrails

import (
	"errors"
	"strings"
	"time"
)

const (
	Required  = "required"
	DevBypass = "dev_bypass"

	InputRole  = "user"
	OutputRole = "assistant"

	UnsupportedLanguage = "unsupported_language"
	PromptInjection     = "prompt_injection"
	Exfiltration        = "exfiltration"
	TopicRelevance      = "topic_relevance"
	UnsafeOutput        = "unsafe_output"

	SidecarPath = "/collection-generation/guardrails/check"
	NeMoPath    = "/v1/guardrail/checks"

	DefaultTimeout   = 15 * time.Second
	MaxTimeout       = 60 * time.Second
	MaxTextBytes     = 512 << 10
	MaxRequestBytes  = 4 << 20 // includes JSON escaping of the bounded text
	MaxResponseBytes = 256 << 10
)

var ErrUnavailable = errors.New("generation safety check unavailable")

// Policy identifies the operator-managed policy revision and its exact flow names.
// Distinct flow names permit attribution even when a detector is shared.
type Policy struct {
	Version string      `mapstructure:"version" json:"version"`
	Input   InputRails  `mapstructure:"input" json:"input"`
	Output  OutputRails `mapstructure:"output" json:"output"`
}

type InputRails struct {
	Language        string `mapstructure:"language" json:"language"`
	PromptInjection string `mapstructure:"prompt_injection" json:"prompt_injection"`
	Exfiltration    string `mapstructure:"exfiltration" json:"exfiltration"`
	TopicRelevance  string `mapstructure:"topic_relevance" json:"topic_relevance"`
}

type OutputRails struct {
	ContentSafety string `mapstructure:"content_safety" json:"content_safety"`
	SensitiveData string `mapstructure:"sensitive_data" json:"sensitive_data"`
}

type rail struct {
	name     string
	category string
}

func (p Policy) rails(role string) []rail {
	switch role {
	case InputRole:
		return []rail{
			{p.Input.Language, UnsupportedLanguage},
			{p.Input.PromptInjection, PromptInjection},
			{p.Input.Exfiltration, Exfiltration},
			{p.Input.TopicRelevance, TopicRelevance},
		}
	case OutputRole:
		return []rail{{p.Output.ContentSafety, UnsafeOutput}, {p.Output.SensitiveData, UnsafeOutput}}
	default:
		return nil
	}
}

func (p Policy) Valid() bool {
	if !validIdentifier(p.Version) {
		return false
	}
	seen := make(map[string]bool, 6)
	for _, r := range append(p.rails(InputRole), p.rails(OutputRole)...) {
		if !validIdentifier(r.name) || seen[r.name] {
			return false
		}
		seen[r.name] = true
	}
	return true
}

func validIdentifier(name string) bool {
	return len(name) > 0 && len(name) <= 160 && strings.TrimSpace(name) == name && !strings.ContainsAny(name, "\r\n\t\x00")
}

func ValidRejection(role, category string) bool {
	switch role {
	case InputRole:
		return category == UnsupportedLanguage || category == PromptInjection || category == Exfiltration || category == TopicRelevance
	case OutputRole:
		return category == UnsafeOutput
	default:
		return false
	}
}
