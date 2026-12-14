package guardrails

import (
	"context"
	"encoding/json"
	"net/http"
)

type nemoV1Options struct {
	ConfigID  string   `json:"config_id"`
	RailTypes []string `json:"rail_types"`
}

type nemoV1Response struct {
	Status         string            `json:"status"`
	Content        *string           `json:"content"`
	Rail           string            `json:"rail"`
	Reason         string            `json:"reason"`
	ToolViolations []json.RawMessage `json:"tool_violations"`
}

// CheckNeMo evaluates one message using the operator-managed NeMo policy.
func CheckNeMo(ctx context.Context, client *http.Client, endpoint, token string, policy Policy, check Check) (Decision, error) {
	if !policy.Valid() || !check.Valid() || check.PolicyVersion != policy.Version || token == "" {
		return Decision{}, ErrUnavailable
	}
	direction := "input"
	if check.Role == OutputRole {
		direction = "output"
	}
	request := struct {
		Model      string        `json:"model"`
		Messages   []message     `json:"messages"`
		Guardrails nemoV1Options `json:"guardrails"`
	}{
		Model:      "evalhub-collection-generation",
		Messages:   []message{{Role: check.Role, Content: check.Text}},
		Guardrails: nemoV1Options{ConfigID: "evalhub-generation", RailTypes: []string{direction}},
	}
	// NeMo echoes the checked content. Allow the bounded request size plus
	// room for response metadata, including when a proposal exceeds 256 KiB.
	var result nemoV1Response
	if err := post(ctx, client, endpoint, token, request, &result, MaxRequestBytes+MaxResponseBytes); err != nil {
		return Decision{}, err
	}
	// Collection generation only requests input and output rails.
	if result.Content == nil || *result.Content == "" || len(result.ToolViolations) != 0 {
		return Decision{}, ErrUnavailable
	}
	switch result.Status {
	case "passed":
		if result.Rail != "" || *result.Content != check.Text {
			return Decision{}, ErrUnavailable
		}
		// v1 reports the overall decision for the deployment-validated policy.
		return Decision{}, nil
	case "blocked":
		for _, candidate := range policy.rails(check.Role) {
			if result.Rail == candidate.name {
				return Decision{Category: candidate.category}, nil
			}
		}
	}
	return Decision{}, ErrUnavailable
}
