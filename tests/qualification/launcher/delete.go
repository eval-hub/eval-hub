package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

func (l *launcher) stageDelete(st *runState, check string) *deleteEvidence {
	start := time.Now()
	// Fresh bounded context: the run context may already be cancelled or
	// expired when the run fails; cleanup must not inherit that.
	cleanupCtx, cancel := context.WithTimeout(context.Background(), l.cfg.ReadyTimeout)
	defer cancel()
	del, waitMS, err := l.deleteAndWaitAbsent(cleanupCtx, st)
	st.deleted = err == nil
	ev := &deleteEvidence{AbsenceWaitMS: waitMS, AbsenceConfirmed: err == nil, Outcome: deleteOutcomeStringSafe(del)}
	if del != nil {
		ev.SandboxID = del.SandboxID
	}
	st.evidence.Checks = append(st.evidence.Checks, l.record(check, start, err, deleteDetail(del)))
	return ev
}

// Get masks denial as NotFound. A named workspace ListSandboxes authorizes
// the sandbox read itself and returns PermissionDenied to non-members.
func (l *launcher) confirmAbsent(ctx context.Context, st *runState) error {
	pages, err := l.gw.ListSandboxes(st.cfg.Workspace)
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

func (l *launcher) deleteAndWaitAbsent(ctx context.Context, st *runState) (*types.DeletionResult, int64, error) {
	// SDK Delete is name-scoped. Recheck the ID and marker on every
	// attempt, including retries after a lost response.
	sandboxName := st.sandboxName
	sb, err := l.gw.Get(ctx, l.cfg.Workspace, sandboxName)
	if err != nil {
		if isNotFound(err) {
			start := time.Now()
			err := l.confirmAbsent(ctx, st)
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
	del, err := l.gw.Delete(ctx, l.cfg.Workspace, sandboxName)
	if err != nil && !isNotFound(err) {
		return del, 0, fmt.Errorf("delete: %w", err)
	}
	if del != nil && del.SandboxID != "" && del.SandboxID != sb.ID {
		return del, 0, errOwnership
	}
	waitStart := time.Now()
	for {
		current, getErr := l.gw.Get(ctx, l.cfg.Workspace, sandboxName)
		if getErr != nil {
			if isNotFound(getErr) {
				err := l.confirmAbsent(ctx, st)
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
		case <-time.After(l.cfg.PollInterval):
		}
	}
}

func deleteDetail(del *types.DeletionResult) string {
	if del == nil {
		return "no deletion result"
	}
	return fmt.Sprintf("outcome=%s sandbox_id=%q", deleteOutcomeString(del.Outcome), del.SandboxID)
}

func deleteOutcomeString(o types.DeletionOutcome) string {
	switch o {
	case types.DeletionCompleted:
		return "completed"
	case types.DeletionAccepted:
		return "accepted"
	case types.DeletionAlreadyAbsent:
		return "already_absent"
	default:
		return fmt.Sprintf("unspecified(%d)", int32(o))
	}
}

func deleteOutcomeStringSafe(del *types.DeletionResult) string {
	if del == nil {
		return "no_result"
	}
	return deleteOutcomeString(del.Outcome)
}
