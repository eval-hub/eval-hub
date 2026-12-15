package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

func (h *harness) checkVersions(ctx context.Context) (*gatewayEvidence, *callerEvidence, error) {
	callerEv := &callerEvidence{}
	gwEv := &gatewayEvidence{Endpoint: h.cfg.Endpoint, SDKVersion: sdkVersion}

	health, err := h.gw.HealthCheck(ctx)
	if err != nil {
		return gwEv, callerEv, fmt.Errorf("health check: %w", err)
	}
	gwEv.HealthVersion = health.Version
	gwEv.Healthy = health.Healthy

	info, err := h.gw.GatewayInfo(ctx)
	if err != nil {
		return gwEv, callerEv, fmt.Errorf("gateway info: %w", err)
	}
	gwEv.ServiceStatus = string(info.Status)
	gwEv.GatewayVersion = info.Version
	gwEv.ComputeDrivers = driverStrings(info.ComputeDrivers)
	gwEv.Extensions = extensionStrings(info.Extensions)

	user, err := h.gw.CurrentUser(ctx)
	if err != nil {
		return gwEv, callerEv, fmt.Errorf("current user: %w", err)
	}
	callerEv.Subject = user.Subject
	callerEv.Roles = append([]string(nil), user.Roles...)
	callerEv.IdentityProvider = user.IdentityProvider
	callerEv.AppearsAdmin = apparentAdmin(user)

	var problems []string
	if !health.Healthy {
		problems = append(problems, "gateway reports unhealthy")
	}
	if info.Version == "" {
		problems = append(problems, "gateway reports no version")
	}
	if h.cfg.RequireNonAdmin && callerEv.AppearsAdmin {
		problems = append(problems, "caller appears to hold an administrator role (openshell-admin/platform-admin class); the feasibility run must use a non-admin workspace member")
	}
	if len(problems) > 0 {
		return gwEv, callerEv, errors.New(joinSemicolons(problems))
	}
	return gwEv, callerEv, nil
}

func joinSemicolons(items []string) string {
	out := ""
	for i, item := range items {
		if i > 0 {
			out += "; "
		}
		out += item
	}
	return out
}

func versionsDetail(gw *gatewayEvidence, caller *callerEvidence) string {
	if gw == nil {
		return ""
	}
	detail := fmt.Sprintf("gateway %s (%s)", gw.GatewayVersion, gw.ServiceStatus)
	if caller != nil && caller.Subject != "" {
		detail += fmt.Sprintf(", caller %q", caller.Subject)
	}
	return detail
}

func (h *harness) waitForActivePolicy(ctx context.Context, sandboxName string) (*types.PolicyStatusResult, error) {
	ctx, cancel := context.WithTimeout(ctx, h.cfg.PolicyTimeout)
	defer cancel()
	var last *types.PolicyStatusResult
	for {
		status, err := h.gw.PolicyStatus(ctx, h.cfg.Workspace, sandboxName)
		if err == nil {
			last = status
			switch status.Revision.Status {
			case types.PolicyLoadStatusFailed:
				return last, fmt.Errorf("policy revision %d failed to load: %s", status.Revision.Version, status.Revision.LoadError)
			case types.PolicyLoadStatusLoaded:
				if status.ActiveVersion == status.Revision.Version && status.ActiveVersion >= 1 {
					if strings.TrimSpace(status.Revision.PolicyHash) == "" {
						return last, errors.New("active policy has no hash")
					}
					return last, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			if last != nil {
				return last, fmt.Errorf("policy did not become active before the deadline (active=%d, revision=%d status=%s)",
					last.ActiveVersion, last.Revision.Version, policyStatusString(last.Revision.Status))
			}
			return nil, fmt.Errorf("policy status unavailable before the deadline")
		case <-time.After(h.cfg.PollInterval):
		}
	}
}

func (h *harness) stagePolicy(ctx context.Context, st *runState) bool {
	start := time.Now()
	status, err := h.waitForActivePolicy(ctx, st.sandboxName)
	if st.evidence.Policy == nil {
		st.evidence.Policy = &policyEvidence{}
	}
	if status != nil {
		st.evidence.Policy.ActiveVersion = status.ActiveVersion
		st.evidence.Policy.RevisionVersion = status.Revision.Version
		st.evidence.Policy.RevisionStatus = policyStatusString(status.Revision.Status)
		st.evidence.Policy.PolicyHash = status.Revision.PolicyHash
		st.evidence.Policy.Provenance = status.Revision.Provenance
	}
	st.evidence.Checks = append(st.evidence.Checks, h.record("policy", start, err, policyDetail(status)))
	return err == nil
}

func policyDetail(status *types.PolicyStatusResult) string {
	if status == nil {
		return "policy status unavailable"
	}
	return fmt.Sprintf("active=%d revision=%d status=%s", status.ActiveVersion, status.Revision.Version, policyStatusString(status.Revision.Status))
}
