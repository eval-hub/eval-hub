package guardrails

import (
	"context"
	"net/http"
)

type nemoV1Options struct {
	ConfigID  string   `json:"config_id"`
	RailTypes []string `json:"rail_types"`
}

type nemoV1Response struct {
	Status    string                `json:"status"`
	Content   *string               `json:"content"`
	Rail      string                `json:"rail"`
	Reason    string                `json:"reason"`
	Aggregate map[string]railStatus `json:"rails_status"`
	Messages  []messageDecision     `json:"messages"`
}

func checkNeMoV1(ctx context.Context, client *http.Client, endpoint, token string, required []rail, check Check) (Decision, error) {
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
	// room for the rail evidence, including when a proposal exceeds 256 KiB.
	var result nemoV1Response
	if err := post(ctx, client, endpoint, token, request, &result, MaxRequestBytes+MaxResponseBytes); err != nil {
		return Decision{}, err
	}
	if result.Content == nil {
		return Decision{}, ErrUnavailable
	}
	switch result.Status {
	case "passed":
		if result.Rail != "" || *result.Content != check.Text {
			return Decision{}, ErrUnavailable
		}
		// A stock /v1/checks pass omits this evidence. The migration requires
		// the service to report the same per-message flow results as before.
		return (nemoDecision{Status: "success", Aggregate: result.Aggregate, Messages: result.Messages}).decision(required, check.Role)
	case "blocked":
		for _, candidate := range required {
			if result.Rail == candidate.name {
				return Decision{Category: candidate.category}, nil
			}
		}
	}
	return Decision{}, ErrUnavailable
}
