package main

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

// runIDLabel is the per-run ownership marker attached to every sandbox the
// harness creates. It is the only thing an ambiguous Create failure may
// reconcile against: a sandbox without this exact run ID is never ours to
// delete.
const runIDLabel = "evalhub.io/feasibility-run-id"

type runState struct {
	evidence    evidence
	cfg         config
	sandboxName string
	createID    string
	created     bool
	deleted     bool
	pvcsBefore  []string
	pvcsKnown   bool
}

// Run executes the ordered feasibility checks and returns the evidence
// document. Cleanup requires proof of this run's ownership.
func (h *harness) Run(ctx context.Context) evidence {
	createID := uuid.NewString()
	execID := uuid.NewString()
	for execID == createID {
		execID = uuid.NewString()
	}
	transport := h.cfg.Transport
	if transport == "" {
		transport = "tls"
	}
	auth := "token-file"
	if h.cfg.NoAuth {
		auth = "none"
	}

	st := &runState{
		cfg:      h.cfg,
		createID: createID,
		evidence: evidence{
			Schema:         evidenceSchema,
			HarnessVersion: harnessVersion,
			Workspace:      h.cfg.Workspace,
			Transport:      transport,
			Auth:           auth,
			StartedAt:      time.Now().UTC(),
			RequestIDs:     requestIDEvidence{Create: createID, Exec: execID, Distinct: createID != execID, Mode: requestIDMode},
		},
	}
	st.sandboxName = h.cfg.SandboxName
	if st.sandboxName == "" {
		st.sandboxName = shortSandboxName()
	}
	if h.pveLister != nil {
		if list, err := h.pveLister(ctx); err == nil {
			st.pvcsBefore = list
			st.pvcsKnown = true
		}
	}

	h.stageVersions(ctx, st)
	if !h.versionsFailed(st) {
		h.stageCreate(ctx, st)
		sandboxReady := st.created && !createFailed(st)
		policyOK := false
		if sandboxReady {
			policyOK = h.stagePolicy(ctx, st)
		} else {
			st.evidence.Checks = append(st.evidence.Checks, h.skip("policy", "sandbox readiness was not confirmed"))
		}
		if policyOK {
			h.stageExec(ctx, st, execID)
		} else {
			st.evidence.Checks = append(st.evidence.Checks, h.skip("exec", "policy verification did not pass; execution not attempted"))
		}
		if st.created {
			h.stageDelete(st)
		} else {
			st.evidence.Checks = append(st.evidence.Checks, h.skip("delete", "no verified sandbox identity"))
		}
		h.stageStorage(ctx, st)
	}

	if st.created && !st.deleted {
		cleanupStart := time.Now()
		// Fresh bounded context: the run context may already be cancelled or
		// expired when the run fails; cleanup still gets its own budget.
		cleanupCtx, cancel := context.WithTimeout(context.Background(), h.cfg.ReadyTimeout)
		_, _, err := h.deleteAndWaitAbsent(cleanupCtx, st)
		cancel()
		st.evidence.Checks = append(st.evidence.Checks, h.record("cleanup", cleanupStart, err, "best-effort delete after failure"))
	}
	st.evidence.CompletedAt = time.Now().UTC()
	st.evidence.Overall = overallStatus(st.evidence.Checks)
	return st.evidence
}

func (h *harness) stageVersions(ctx context.Context, st *runState) {
	start := time.Now()
	gwEv, callerEv, err := h.checkVersions(ctx)
	st.evidence.Gateway = gwEv
	st.evidence.Caller = callerEv
	detail := versionsDetail(gwEv, callerEv)
	st.evidence.Checks = append(st.evidence.Checks, h.record("versions", start, err, detail))
	if err != nil {
		// Versions is the admission check: without a healthy gateway, a known
		// version and a non-admin caller there is no point continuing. Run
		// records the outcome; the overall result is derived from the checks.
		st.evidence.Checks = append(st.evidence.Checks,
			h.skip("create", "versions check failed"), h.skip("policy", "versions check failed"),
			h.skip("exec", "versions check failed"), h.skip("delete", "no sandbox created"),
			h.skip("storage", "versions check failed"))
	}
}

func (h *harness) versionsFailed(st *runState) bool {
	for _, c := range st.evidence.Checks {
		if c.Name == "versions" && c.Status == "fail" {
			return true
		}
	}
	return false
}

func (h *harness) stageCreate(ctx context.Context, st *runState) {
	if h.versionsFailed(st) {
		return
	}
	start := time.Now()
	spec := &types.SandboxSpec{
		Template: &types.SandboxTemplate{Image: h.cfg.Image},
		Command:  []string{"sleep", "infinity"},
	}
	if h.cfg.PolicyFile != "" {
		policy, path, digest, err := loadPolicyFile(h.cfg.PolicyFile)
		if err != nil {
			st.evidence.Checks = append(st.evidence.Checks, h.record("create", start, err, "policy file rejected"))
			return
		}
		spec.Policy = policy
		st.evidence.Policy = &policyEvidence{PolicyFile: path, PolicyFileSHA256: digest}
	}
	labels := map[string]string{
		"app.kubernetes.io/name":       "evalhub-feasibility",
		"app.kubernetes.io/component":  "phase1-qualification",
		"app.kubernetes.io/managed-by": "evalhub",
		runIDLabel:                     st.createID,
	}
	sandbox, createErr := h.gw.Create(ctx, st.cfg.Workspace, st.sandboxName, spec, labels)
	if createErr != nil {
		// An ambiguous failure (transport error, deadline exceeded) may mean
		// the gateway created the sandbox but the response was lost. Reconcile
		// against the gateway in a fresh bounded context before deciding
		// there is nothing to clean up. A sandbox is adopted for cleanup only
		// when it provably belongs to this run; anything else — including a
		// pre-existing sandbox that collides on the requested name — is left
		// alone.
		if types.IsInvalidArgument(createErr) || types.IsPermissionDenied(createErr) ||
			types.IsUnauthenticated(createErr) || types.IsAlreadyExists(createErr) {
			st.evidence.Checks = append(st.evidence.Checks, h.record("create", start, createErr, "sandbox create rejected"))
			return
		}
		owned, err := h.reconcileCreatedSandbox(st)
		if err == nil {
			st.created = true
			st.evidence.Sandbox = &sandboxEvidence{
				Name:  owned.Name,
				ID:    owned.ID,
				Image: h.cfg.Image,
				Phase: sandboxPhaseString(owned.Status.Phase),
			}
			st.evidence.Checks = append(st.evidence.Checks, h.record("create", start, createErr, "create result ambiguous; gateway reports the sandbox as created — marked for cleanup"))
			return
		}
		st.evidence.Checks = append(st.evidence.Checks, h.record("create", start, createErr, "sandbox create failed"),
			h.record("reconcile", start, err, fmt.Sprintf("sandbox %q, run %s; manual reconciliation required", st.sandboxName, st.createID)))
		return
	}
	st.created = true
	// Save the identity immediately — before WaitReady — so stageStorage can
	// attribute orphaned PVCs even if readiness fails.
	st.evidence.Sandbox = &sandboxEvidence{
		Name:  sandbox.Name,
		ID:    sandbox.ID,
		Image: h.cfg.Image,
	}

	waitCtx, cancel := context.WithTimeout(ctx, h.cfg.ReadyTimeout)
	ready, err := h.gw.WaitReady(waitCtx, st.cfg.Workspace, st.sandboxName, h.cfg.PollInterval)
	cancel()
	if err != nil {
		st.evidence.Checks = append(st.evidence.Checks, h.record("create", start, err, "sandbox did not reach Ready"))
		return
	}
	if !st.owns(ready) {
		st.evidence.Checks = append(st.evidence.Checks, h.record("create", start, errOwnership, "ready sandbox identity mismatch"))
		return
	}
	st.evidence.Sandbox.Phase = sandboxPhaseString(ready.Status.Phase)
	// sdk-go v0.1.12 also returns Completed from WaitReady without error.
	if ready.Status.Phase != types.SandboxReady {
		st.evidence.Checks = append(st.evidence.Checks, h.record("create", start, checkError("expected Ready phase"), "sandbox did not reach Ready"))
		return
	}
	st.evidence.Sandbox.CreatedAt = ready.CreatedAt.UTC()
	st.evidence.Sandbox.CurrentPolicyVersion = ready.Status.CurrentPolicyVersion
	detail := fmt.Sprintf("sandbox %s ready (id %s)", ready.Name, ready.ID)
	st.evidence.Checks = append(st.evidence.Checks, h.record("create", start, nil, detail))
}

const errOwnership = checkError("sandbox identity or ownership marker does not match this run")

func (st *runState) owns(sb *types.Sandbox) bool {
	return sb != nil && sb.Name == st.sandboxName && sb.ID != "" &&
		sb.Labels[runIDLabel] == st.createID &&
		(st.evidence.Sandbox == nil || sb.ID == st.evidence.Sandbox.ID)
}

// A timed-out Create can commit after the first Get. Keep looking through
// transient errors and not-found, but never adopt a foreign sandbox.
func (h *harness) reconcileCreatedSandbox(st *runState) (*types.Sandbox, error) {
	ctx, cancel := context.WithTimeout(context.Background(), h.cfg.ReadyTimeout)
	defer cancel()
	for {
		sb, err := h.gw.Get(ctx, st.cfg.Workspace, st.sandboxName)
		if err == nil {
			if !st.owns(sb) {
				return nil, errOwnership
			}
			return sb, nil
		}
		if types.IsPermissionDenied(err) || types.IsUnauthenticated(err) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("create outcome unresolved before deadline: %w", err)
		case <-time.After(h.cfg.PollInterval):
		}
	}
}

func overallStatus(checks []checkResult) string {
	for _, c := range checks {
		if c.Status == "fail" {
			return "fail"
		}
	}
	return "pass"
}

func setOf(items []string) map[string]struct{} {
	set := make(map[string]struct{}, len(items))
	for _, item := range items {
		set[item] = struct{}{}
	}
	return set
}

func createFailed(st *runState) bool {
	for _, c := range st.evidence.Checks {
		if c.Name == "create" && c.Status == "fail" {
			return true
		}
	}
	return false
}
