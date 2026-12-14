package main

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

type runState struct {
	evidence    evidence
	cfg         config
	sandboxName string
	created     bool
	deleted     bool
	pvcsBefore  []string
	pvcsKnown   bool
}

// Run executes the ordered feasibility checks and returns the evidence
// document. The sandbox is always deleted when one was created, regardless
// of where the flow fails.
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
		cfg: h.cfg,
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
			st.evidence.Checks = append(st.evidence.Checks, h.skip("policy", "sandbox was not created"))
		}
		if policyOK {
			h.stageExec(ctx, st, execID)
		} else {
			st.evidence.Checks = append(st.evidence.Checks, h.skip("exec", "policy verification did not pass; execution not attempted"))
		}
		if st.created {
			h.stageDelete(ctx, st)
		} else {
			st.evidence.Checks = append(st.evidence.Checks, h.skip("delete", "no sandbox was created"))
		}
		h.stageStorage(ctx, st)
	}

	if st.created && !st.deleted {
		cleanupStart := time.Now()
		_, _, err := h.deleteAndWaitAbsent(ctx, st.sandboxName)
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
	}
	if _, err := h.gw.Create(ctx, st.cfg.Workspace, st.sandboxName, spec, labels); err != nil {
		st.evidence.Checks = append(st.evidence.Checks, h.record("create", start, err, "sandbox create failed"))
		return
	}
	st.created = true

	waitCtx, cancel := context.WithTimeout(ctx, h.cfg.ReadyTimeout)
	sandbox, err := h.gw.WaitReady(waitCtx, st.cfg.Workspace, st.sandboxName, h.cfg.PollInterval)
	cancel()
	if err != nil {
		st.evidence.Checks = append(st.evidence.Checks, h.record("create", start, err, "sandbox did not reach Ready"))
		return
	}
	st.evidence.Sandbox = &sandboxEvidence{
		Name:                 sandbox.Name,
		ID:                   sandbox.ID,
		Image:                h.cfg.Image,
		Phase:                sandboxPhaseString(sandbox.Status.Phase),
		CreatedAt:            sandbox.CreatedAt.UTC(),
		CurrentPolicyVersion: sandbox.Status.CurrentPolicyVersion,
	}
	detail := fmt.Sprintf("sandbox %s ready (id %s)", sandbox.Name, sandbox.ID)
	st.evidence.Checks = append(st.evidence.Checks, h.record("create", start, nil, detail))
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
