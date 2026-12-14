package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
)

func (h *harness) stageExec(ctx context.Context, st *runState, execID string) {
	start := time.Now()
	execEv, err := h.checkExec(ctx, st.sandboxName, execID)
	st.evidence.Exec = execEv
	st.evidence.Checks = append(st.evidence.Checks, h.record("exec", start, err, execDetail(execEv)))
}

// checkExec performs the bounded JSON round trip and records the node kernel.
// The bound is enforced by construction (the command is `cat` of a bounded
// stdin) and asserted post-hoc on both payloads.
func (h *harness) checkExec(ctx context.Context, sandboxName, execID string) (*execEvidence, error) {
	execEv := &execEvidence{BoundBytes: maxExecStdoutBytes, BoundMode: "post-hoc; pod-side command is cat of a bounded stdin"}

	ping := map[string]any{
		"schema": "evalhub.openshell-feasibility.exec/v1",
		"nonce":  execID,
		"echo":   true,
	}
	payload, err := json.Marshal(ping)
	if err != nil {
		return execEv, err
	}
	if len(payload) > maxExecStdinBytes {
		return execEv, fmt.Errorf("exec stdin exceeds %d bytes", maxExecStdinBytes)
	}

	execCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	result, err := h.gw.Exec(execCtx, h.cfg.Workspace, sandboxName, []string{"cat"}, payload)
	if err != nil {
		return execEv, fmt.Errorf("exec round trip: %w", err)
	}
	execEv.ExitCode = result.ExitCode
	execEv.StdoutBytes = len(result.Stdout)
	if result.ExitCode != 0 {
		return execEv, fmt.Errorf("exec exited %d (stderr %d bytes)", result.ExitCode, len(result.Stderr))
	}
	if len(result.Stdout) > maxExecStdoutBytes {
		return execEv, fmt.Errorf("exec stdout exceeds %d bytes", maxExecStdoutBytes)
	}
	var echoed map[string]any
	if err := json.Unmarshal(result.Stdout, &echoed); err != nil {
		return execEv, fmt.Errorf("exec stdout is not valid JSON: %w", err)
	}
	if !reflect.DeepEqual(echoed, ping) {
		return execEv, errors.New("exec stdout does not echo the sent document")
	}
	execEv.JSONEchoOK = true

	kernelCtx, kernelCancel := context.WithTimeout(ctx, 30*time.Second)
	defer kernelCancel()
	kernel, err := h.gw.Exec(kernelCtx, h.cfg.Workspace, sandboxName, []string{"uname", "-srm"}, nil)
	if err == nil && kernel.ExitCode == 0 {
		line := strings.TrimSpace(string(kernel.Stdout))
		if len(line) > maxKernelBytes {
			line = line[:maxKernelBytes]
		}
		execEv.NodeKernel = line
	} else if execEv.NodeKernel == "" {
		execEv.NodeKernel = "unavailable"
	}
	return execEv, nil
}

func execDetail(ev *execEvidence) string {
	if ev == nil {
		return ""
	}
	return fmt.Sprintf("echo=%t stdout=%dB exit=%d kernel=%q", ev.JSONEchoOK, ev.StdoutBytes, ev.ExitCode, ev.NodeKernel)
}
