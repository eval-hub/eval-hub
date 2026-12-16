package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

func (h *harness) stageDelete(st *runState, check string) *deleteEvidence {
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
	st.evidence.Checks = append(st.evidence.Checks, h.record(check, start, err, deleteDetail(del)))
	return ev
}

// Get masks denial as NotFound. A named workspace ListSandboxes authorizes
// the sandbox read itself and returns PermissionDenied to non-members.
func (h *harness) confirmAbsent(ctx context.Context, st *runState) error {
	pages, err := h.gw.ListSandboxes(st.cfg.Workspace)
	if err != nil {
		return err
	}
	for {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return checkError("sandbox list unavailable; verify cleanup independently before releasing the name")
		}
		if page == nil {
			return nil
		}
		for _, sb := range page.Items {
			if sb.Name == st.sandboxName || sb.ID == st.evidence.Sandbox.ID {
				return checkError("sandbox still listed after NotFound")
			}
		}
	}
}

func (h *harness) deleteAndWaitAbsent(ctx context.Context, st *runState) (*types.DeletionResult, int64, error) {
	// SDK Delete is name-scoped. Recheck the ID and marker on every
	// attempt, including retries after a lost response.
	sandboxName := st.sandboxName
	sb, err := h.gw.Get(ctx, h.cfg.Workspace, sandboxName)
	if err != nil {
		if isNotFound(err) {
			start := time.Now()
			err := h.confirmAbsent(ctx, st)
			waitMS := time.Since(start).Milliseconds()
			if err != nil {
				return nil, waitMS, err
			}
			return &types.DeletionResult{Outcome: types.DeletionAlreadyAbsent}, waitMS, nil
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
	for {
		current, getErr := h.gw.Get(ctx, h.cfg.Workspace, sandboxName)
		if getErr != nil {
			if isNotFound(getErr) {
				err := h.confirmAbsent(ctx, st)
				return del, time.Since(waitStart).Milliseconds(), err
			}
			return del, time.Since(waitStart).Milliseconds(), fmt.Errorf("get after delete: %w", getErr)
		}
		if !st.owns(current) {
			return del, time.Since(waitStart).Milliseconds(), errOwnership
		}
		select {
		case <-ctx.Done():
			return del, time.Since(waitStart).Milliseconds(), checkError("sandbox still present after delete deadline")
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
	storage := &storageEvidence{Namespace: h.cfg.Namespace, KubeContext: h.cfg.KubeContext}
	st.evidence.Storage = storage
	if h.list == nil {
		storage.Status, storage.Note = "skipped", "no sandbox namespace configured (--sandbox-namespace)"
		st.evidence.Checks = append(st.evidence.Checks, h.skip("storage", storage.Note))
		return
	}
	start := time.Now()
	var after []string
	err := st.storageErr
	if !st.deleted {
		err = checkError("storage unverified: sandbox absence not confirmed")
	} else if err == nil {
		after, err = h.list(ctx, "pvc")
	}
	if err == nil {
		storage.PVCsChecked = len(after)
		before := setOf(st.pvcsBefore)
		for _, name := range after {
			if _, seen := before[name]; seen {
				continue
			}
			if strings.Contains(name, st.sandboxName) || strings.Contains(name, st.evidence.Sandbox.ID) {
				storage.Offending = append(storage.Offending, name)
			}
		}
		if len(storage.Offending) > 0 {
			err = checkError("PVC(s) still present after sandbox deletion")
		}
	}
	check := h.record("storage", start, err, "")
	storage.Status, storage.Note = check.Status, check.Detail
	st.evidence.Checks = append(st.evidence.Checks, check)
}
