package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

func (h *harness) stageDelete(st *runState) {
	start := time.Now()
	// Fresh bounded context: the run context may already be cancelled or
	// expired when the run fails; cleanup must not inherit that.
	cleanupCtx, cancel := context.WithTimeout(context.Background(), h.cfg.ReadyTimeout)
	defer cancel()
	del, waitMS, err := h.deleteAndWaitAbsent(cleanupCtx, st)
	st.deleted = err == nil
	ev := &deleteEvidence{AbsenceWaitMS: waitMS, AbsenceConfirmed: err == nil, Outcome: deleteOutcomeStringSafe(del)}
	if del != nil {
		ev.SandboxID = del.SandboxID
	}
	st.evidence.Delete = ev
	st.evidence.Checks = append(st.evidence.Checks, h.record("delete", start, err, deleteDetail(del)))
}

// deleteAndWaitAbsent deletes the sandbox and polls Get until the gateway
// reports not-found. Only Completed and AlreadyAbsent establish completion;
// Accepted means the gateway queued the deletion and absence must be observed
// via Get, which is what this does.
func (h *harness) deleteAndWaitAbsent(ctx context.Context, st *runState) (*types.DeletionResult, int64, error) {
	// SDK Delete is name-scoped. Recheck the ID and marker on every
	// attempt, including retries after a lost response.
	sandboxName := st.sandboxName
	sb, err := h.gw.Get(ctx, h.cfg.Workspace, sandboxName)
	if err != nil {
		if isNotFound(err) {
			return &types.DeletionResult{Outcome: types.DeletionAlreadyAbsent}, 0, nil
		}
		return nil, 0, fmt.Errorf("verify ownership before delete: %w", err)
	}
	if !st.owns(sb) {
		return nil, 0, errOwnership
	}
	del, err := h.gw.Delete(ctx, h.cfg.Workspace, sandboxName)
	if err != nil && !isNotFound(err) {
		return del, 0, fmt.Errorf("delete: %w", err)
	}
	if del != nil && del.SandboxID != "" && del.SandboxID != sb.ID {
		return del, 0, errOwnership
	}
	waitStart := time.Now()
	absentCtx, cancel := context.WithTimeout(ctx, h.cfg.ReadyTimeout)
	defer cancel()
	for {
		current, getErr := h.gw.Get(absentCtx, h.cfg.Workspace, sandboxName)
		if getErr != nil {
			if isNotFound(getErr) {
				return del, time.Since(waitStart).Milliseconds(), nil
			}
			// Transient errors on Get are not absence: only an explicit
			// not-found proves deletion.
			return del, time.Since(waitStart).Milliseconds(), fmt.Errorf("get after delete: %w", getErr)
		}
		if !st.owns(current) {
			return del, time.Since(waitStart).Milliseconds(), errOwnership
		}
		select {
		case <-absentCtx.Done():
			return del, time.Since(waitStart).Milliseconds(), errors.New("sandbox still present after delete deadline")
		case <-time.After(h.cfg.PollInterval):
		}
	}
}

func deleteDetail(del *types.DeletionResult) string {
	if del == nil {
		return "no deletion result"
	}
	return fmt.Sprintf("outcome=%s sandbox_id=%q", deleteOutcomeString(del.Outcome), del.SandboxID)
}

func (h *harness) stageStorage(ctx context.Context, st *runState) {
	if h.pveLister == nil {
		reason := "no sandbox namespace configured (--sandbox-namespace) or PVC lister unavailable"
		st.evidence.Storage = &storageEvidence{Status: "skipped", Note: reason, Namespace: h.cfg.Namespace}
		st.evidence.Checks = append(st.evidence.Checks, h.skip("storage", reason))
		return
	}
	start := time.Now()
	pvcsAfter, err := h.pveLister(ctx)
	storage := &storageEvidence{Namespace: h.cfg.Namespace}
	if err == nil {
		storage.PVCsChecked = len(pvcsAfter)
		before := setOf(st.pvcsBefore)
		for _, name := range pvcsAfter {
			if _, seen := before[name]; seen {
				continue
			}
			if strings.Contains(name, st.sandboxName) ||
				(st.evidence.Sandbox != nil && st.evidence.Sandbox.ID != "" && strings.Contains(name, st.evidence.Sandbox.ID)) {
				storage.Offending = append(storage.Offending, name)
			}
		}
	}
	var storageErr error
	switch {
	case err != nil:
		storage.Status = "fail"
		storage.Note = fmt.Sprintf("cannot list PVCs: %v", err)
	case !st.pvcsKnown:
		storage.Status = "fail"
		storage.Note = "PVC snapshot before create failed; cannot attribute remaining PVCs"
	case len(storage.Offending) > 0:
		storage.Status = "fail"
		storage.Note = "PVC(s) still present after sandbox deletion"
	default:
		storage.Status = "pass"
	}
	if storage.Status == "fail" {
		storageErr = errors.New(storage.Note)
	}
	st.evidence.Storage = storage
	st.evidence.Checks = append(st.evidence.Checks, h.record("storage", start, storageErr, storage.Note))
}
