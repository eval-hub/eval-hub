package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"

	"github.com/eval-hub/eval-hub/internal/openshellpolicy"
)

const errOwnership = checkError("sandbox identity or ownership marker does not match this run")

func (l *launcher) stageVersions(ctx context.Context, st *runState) {
	start := time.Now()
	gwEv := &gatewayEvidence{Endpoint: l.cfg.Endpoint, SDKVersion: sdkVersion}
	callerEv := &callerEvidence{}
	var err error
	health, healthErr := l.gw.HealthCheck(ctx)
	if healthErr != nil {
		err = fmt.Errorf("health check: %w", healthErr)
	} else {
		gwEv.HealthVersion = health.Version
		gwEv.Healthy = health.Healthy
		info, infoErr := l.gw.GatewayInfo(ctx)
		if infoErr != nil {
			err = fmt.Errorf("gateway info: %w", infoErr)
		} else {
			gwEv.ServiceStatus = string(info.Status)
			gwEv.GatewayVersion = info.Version
			gwEv.ComputeDrivers = driverStrings(info.ComputeDrivers)
			gwEv.Extensions = extensionStrings(info.Extensions)
			user, userErr := l.gw.CurrentUser(ctx)
			if userErr != nil {
				err = fmt.Errorf("current user: %w", userErr)
			} else {
				callerEv.Subject = user.Subject
				callerEv.Roles = append([]string(nil), user.Roles...)
				callerEv.IdentityProvider = user.IdentityProvider
			}
		}
		if err == nil && !health.Healthy {
			err = checkError("gateway reports unhealthy")
		}
		if err == nil && gwEv.GatewayVersion == "" {
			err = checkError("gateway reports no version")
		}
	}
	st.evidence.Gateway = gwEv
	st.evidence.Caller = callerEv
	detail := fmt.Sprintf("gateway %s (%s)", gwEv.GatewayVersion, gwEv.ServiceStatus)
	if callerEv.Subject != "" {
		detail += fmt.Sprintf(", caller %q", callerEv.Subject)
	}
	st.evidence.Checks = append(st.evidence.Checks, l.record("versions", start, err, detail))
}

func (l *launcher) stageCreate(ctx context.Context, st *runState) {
	start := time.Now()
	spec := &types.SandboxSpec{
		Template: &types.SandboxTemplate{Image: l.cfg.Image},
		Command:  []string{"sleep", "infinity"},
	}
	st.evidence.Sandbox = &sandboxEvidence{ImagePinned: imagePinned(l.cfg.Image)}
	if l.cfg.PolicyFile != "" {
		policy, path, digest, err := openshellpolicy.LoadPolicyFile(l.cfg.PolicyFile)
		if err != nil {
			st.evidence.Checks = append(st.evidence.Checks, l.record("create", start, err, "policy file rejected"))
			return
		}
		spec.Policy = policy
		st.evidence.Policy = &policyEvidence{PolicyFile: path, PolicyFileSHA256: digest}
	}
	labels := map[string]string{
		"app.kubernetes.io/name":       "evalhub-reference-agent-launcher",
		"app.kubernetes.io/component":  "phase1-qualification",
		"app.kubernetes.io/managed-by": "evalhub",
		runIDLabel:                     st.createID,
	}
	sandbox, createErr := l.gw.Create(ctx, st.cfg.Workspace, st.sandboxName, spec, labels)
	if createErr != nil {
		// Even AlreadyExists can leave cleanup pending after a driver
		// collision. Reconcile by run marker before adopting any sandbox.
		if types.IsInvalidArgument(createErr) || types.IsPermissionDenied(createErr) ||
			types.IsUnauthenticated(createErr) {
			st.evidence.Checks = append(st.evidence.Checks, l.record("create", start, createErr, "sandbox create rejected"))
			return
		}
		owned, err := l.reconcileCreatedSandbox(st)
		if err == nil {
			st.created = true
			st.evidence.Sandbox.Name = owned.Name
			st.evidence.Sandbox.ID = owned.ID
			st.evidence.Sandbox.Image = l.cfg.Image
			st.evidence.Sandbox.Phase = sandboxPhaseString(owned.Status.Phase)
			st.evidence.Checks = append(st.evidence.Checks, l.record("create", start, createErr, "create result ambiguous; gateway reports the sandbox as created — marked for cleanup"))
			return
		}
		st.evidence.Checks = append(st.evidence.Checks, l.record("create", start, createErr, "sandbox create failed"),
			l.record("reconcile", start, err, fmt.Sprintf("sandbox %q, run %s; manual reconciliation required", st.sandboxName, st.createID)))
		return
	}
	st.created = true
	// Save the identity immediately — before WaitReady — so cleanup can
	// attribute the sandbox even if readiness fails.
	st.evidence.Sandbox.Name = sandbox.Name
	st.evidence.Sandbox.ID = sandbox.ID
	st.evidence.Sandbox.Image = l.cfg.Image

	waitCtx, cancel := context.WithTimeout(ctx, l.cfg.ReadyTimeout)
	ready, err := l.gw.WaitReady(waitCtx, st.cfg.Workspace, st.sandboxName, l.cfg.PollInterval)
	cancel()
	if err != nil {
		st.evidence.Checks = append(st.evidence.Checks, l.record("create", start, err, "sandbox did not reach Ready"))
		return
	}
	if !st.owns(ready) {
		st.evidence.Checks = append(st.evidence.Checks, l.record("create", start, errOwnership, "ready sandbox identity mismatch"))
		return
	}
	st.evidence.Sandbox.Phase = sandboxPhaseString(ready.Status.Phase)
	// sdk-go v0.1.12 also returns Completed from WaitReady without error.
	if ready.Status.Phase != types.SandboxReady {
		st.evidence.Checks = append(st.evidence.Checks, l.record("create", start, checkError("expected Ready phase"), "sandbox did not reach Ready"))
		return
	}
	st.evidence.Sandbox.CreatedAt = ready.CreatedAt.UTC()
	st.evidence.Sandbox.CurrentPolicyVersion = ready.Status.CurrentPolicyVersion
	detail := fmt.Sprintf("sandbox %s ready (id %s)", ready.Name, ready.ID)
	st.evidence.Checks = append(st.evidence.Checks, l.record("create", start, nil, detail))
}

func (st *runState) owns(sb *types.Sandbox) bool {
	return sb != nil && sb.Name == st.sandboxName && sb.ID != "" &&
		sb.Labels[runIDLabel] == st.createID &&
		(st.evidence.Sandbox == nil || st.evidence.Sandbox.ID == "" || sb.ID == st.evidence.Sandbox.ID)
}
