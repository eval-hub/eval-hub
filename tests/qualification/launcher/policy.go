package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

// A timed-out Create can commit after the first Get. Keep looking through
// transient errors and not-found, but never adopt a foreign sandbox.
func (l *launcher) reconcileCreatedSandbox(st *runState) (*types.Sandbox, error) {
	ctx, cancel := context.WithTimeout(context.Background(), l.cfg.ReadyTimeout)
	defer cancel()
	for {
		sandbox, err := l.gw.Get(ctx, st.cfg.Workspace, st.sandboxName)
		if err == nil {
			if !st.owns(sandbox) {
				return nil, errOwnership
			}
			return sandbox, nil
		}
		if types.IsPermissionDenied(err) || types.IsUnauthenticated(err) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, errCreateUnresolved
		case <-time.After(l.cfg.PollInterval):
		}
	}
}

var errCreateUnresolved = checkError("create outcome unresolved before deadline")

func (l *launcher) waitForActivePolicy(ctx context.Context, sandboxName string) (*types.PolicyStatusResult, error) {
	ctx, cancel := context.WithTimeout(ctx, l.cfg.PolicyTimeout)
	defer cancel()
	var last *types.PolicyStatusResult
	for {
		status, err := l.gw.PolicyStatus(ctx, l.cfg.Workspace, sandboxName)
		if err == nil {
			last = status
			switch status.Revision.Status {
			case types.PolicyLoadStatusFailed:
				return last, checkError("policy revision failed to load")
			case types.PolicyLoadStatusLoaded:
				if status.ActiveVersion == 0 || status.ActiveVersion != status.Revision.Version {
					break
				}
				if status.Revision.PolicyHash == "" {
					return last, checkError("active policy has no hash")
				}
				return last, l.verifyEffectivePolicy(ctx, sandboxName, status.ActiveVersion, status.Revision.PolicyHash)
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
		case <-time.After(l.cfg.PollInterval):
		}
	}
}

// A global override can leave the sandbox revision marked Loaded. The
// effective policy must match the loaded sandbox revision everywhere.
func (l *launcher) verifyEffectivePolicy(ctx context.Context, name string, version uint32, hash string) error {
	effective, err := l.gw.SandboxConfig(ctx, l.cfg.Workspace, name)
	if err != nil {
		return err
	}
	if effective.PolicySource != types.PolicySourceSandbox || effective.PolicyVersion != version || effective.PolicyHash != hash {
		return checkError("effective policy does not match the loaded sandbox revision")
	}
	return nil
}

func (l *launcher) stagePolicy(ctx context.Context, st *runState) bool {
	start := time.Now()
	if l.cfg.PolicyFile == "" {
		// --allow-no-policy development runs never qualify: the gateway's
		// default policy is not the approved policy for the benchmark.
		st.evidence.Checks = append(st.evidence.Checks, l.record("policy", start, checkError("no policy file attached; non-qualifying run"), "no policy attached"))
		return false
	}
	status, err := l.waitForActivePolicy(ctx, st.sandboxName)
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
	detail := "policy status unavailable"
	if status != nil {
		detail = fmt.Sprintf("active=%d revision=%d status=%s", status.ActiveVersion, status.Revision.Version, policyStatusString(status.Revision.Status))
	}
	st.evidence.Checks = append(st.evidence.Checks, l.record("policy", start, err, detail))
	return err == nil
}
