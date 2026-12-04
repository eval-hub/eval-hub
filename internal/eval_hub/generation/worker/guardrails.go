package worker

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/generation"
	"github.com/eval-hub/eval-hub/internal/eval_hub/generation/orchestration"
	"github.com/eval-hub/eval-hub/internal/guardrails"
)

func workerGuardrail(client *http.Client, base url.URL, snapshot *generation.GuardrailSnapshot, logger *slog.Logger, jobID, tenant, role string) orchestration.Guardrail {
	base.Path = guardrails.SidecarPath
	checkClient := *client
	// The sidecar enforces the configured timeout. Keep this request within
	// the worker budget as well, even if the sidecar does not respond.
	checkClient.Timeout = guardrails.MaxTimeout
	return func(ctx context.Context, text string) (string, error) {
		start := time.Now()
		decision, err := guardrails.Decision{}, guardrails.ErrUnavailable
		outcome, version := "unavailable", ""
		if snapshot != nil {
			version = snapshot.PolicyVersion
			switch snapshot.Mode {
			case guardrails.DevBypass:
				outcome, err = "bypassed", ctx.Err()
			case guardrails.Required:
				decision, err = guardrails.CheckSidecar(ctx, &checkClient, base.String(), guardrails.Check{
					Role: role, Text: text, PolicyVersion: version,
				})
				if err == nil {
					outcome = "passed"
					if decision.Category != "" {
						outcome = "rejected"
					}
				}
			}
		}
		direction := "input"
		if role == guardrails.OutputRole {
			direction = "output"
		}
		logger.InfoContext(ctx, "collection generation safety decision", "tenant", tenant, "job_id", jobID,
			"direction", direction, "policy_version", version, "outcome", outcome,
			"category", decision.Category, "latency_ms", time.Since(start).Milliseconds())
		return decision.Category, err
	}
}
