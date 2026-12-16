package main

import (
	"context"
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
		problems = append(problems, "caller appears to hold an administrator role")
	}
	if len(problems) > 0 {
		return gwEv, callerEv, checkError(strings.Join(problems, "; "))
	}
	if h.cfg.RequireNonAdmin {
		if err := h.verifyWorkspaceAccess(ctx, callerEv); err != nil {
			return gwEv, callerEv, err
		}
	}
	return gwEv, callerEv, nil
}

// Check the same read-only RPC in both workspaces. In v0.1.12 a platform
// admin (including auth-only mode) bypasses workspace membership. A member
// record alone therefore cannot establish restricted access.
func (h *harness) verifyWorkspaceAccess(ctx context.Context, caller *callerEvidence) error {
	if h.cfg.NoAuth || strings.TrimSpace(caller.Subject) == "" || strings.TrimSpace(h.cfg.DeniedWorkspace) == "" || h.cfg.DeniedWorkspace == h.cfg.Workspace {
		return checkError("non-admin check requires an authenticated subject and a distinct control workspace")
	}
	members, err := h.gw.ListMembers(h.cfg.Workspace)
	if err != nil {
		return err
	}
	for {
		page, err := members.NextPage(ctx)
		if err != nil {
			return err
		}
		if page == nil {
			return checkError("caller has no workspace membership")
		}
		for _, member := range page.Items {
			if member != nil && member.PrincipalSubject == caller.Subject {
				caller.WorkspaceRole = string(member.Role)
				if member.Role != types.WorkspaceRoleUser {
					caller.AppearsAdmin = member.Role == types.WorkspaceRoleAdmin
					return checkError("caller must hold the User workspace role")
				}
				break
			}
		}
		if caller.WorkspaceRole != "" {
			break
		}
	}
	caller.DeniedWorkspace = h.cfg.DeniedWorkspace
	control, err := h.gw.ListMembers(h.cfg.DeniedWorkspace)
	if err != nil {
		return err
	}
	// ListMembers is lazy. Only the RPC made by NextPage proves denial.
	_, err = control.NextPage(ctx)
	if err == nil {
		return checkError("caller can access the control workspace")
	}
	if !types.IsPermissionDenied(err) {
		return checkError("control workspace did not return PermissionDenied")
	}
	caller.NonAdminVerified = true
	return nil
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
				return last, checkError("policy revision failed to load")
			case types.PolicyLoadStatusLoaded:
				if status.ActiveVersion == 0 || status.ActiveVersion != status.Revision.Version {
					break
				}
				if strings.TrimSpace(status.Revision.PolicyHash) == "" {
					return last, checkError("active policy has no hash")
				}
				// A global override can leave the sandbox revision marked Loaded.
				effective, err := h.gw.SandboxConfig(ctx, h.cfg.Workspace, sandboxName)
				if err != nil {
					return last, err
				}
				if effective.PolicySource != types.PolicySourceSandbox ||
					effective.PolicyVersion != status.ActiveVersion || effective.PolicyHash != status.Revision.PolicyHash {
					return last, checkError("effective policy does not match the loaded sandbox revision")
				}
				return last, nil
			}
		}
		select {
		case <-ctx.Done():
			if ctx.Err() == context.Canceled {
				return last, ctx.Err()
			}
			if last != nil {
				return last, checkError("policy did not become active before the deadline")
			}
			return nil, checkError("policy status unavailable before the deadline")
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
		if err == nil {
			st.evidence.Policy.PolicyHash = status.Revision.PolicyHash
			st.evidence.Policy.Provenance = status.Revision.Provenance
		}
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
