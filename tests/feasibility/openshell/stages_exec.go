package main

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"reflect"
	"strings"
	"time"
)

func (h *harness) stageExec(ctx context.Context, st *runState, execID string) {
	start := time.Now()
	execEv, err := h.checkExec(ctx, st.sandboxName, execID)
	policy := st.evidence.Policy
	if policyErr := h.verifyEffectivePolicy(ctx, st.sandboxName, policy.ActiveVersion, policy.PolicyHash); policyErr != nil {
		policy.PolicyHash, policy.Provenance = "", nil
		if err == nil {
			err = checkError("effective policy could not be confirmed after exec")
		}
	}
	st.evidence.Exec = execEv
	st.evidence.Checks = append(st.evidence.Checks, h.record("exec", start, err, execDetail(execEv)))
}

// checkExec performs the bounded JSON round trip and records the node kernel.
// The SDK gateway limits both streams while receiving each command.
func (h *harness) checkExec(ctx context.Context, sandboxName, execID string) (*execEvidence, error) {
	execEv := &execEvidence{BoundBytes: maxExecOutputBytes, BoundMode: "streaming; independent stdout and stderr byte limits"}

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
		return execEv, checkError(fmt.Sprintf("exec exited %d (stderr %d bytes)", result.ExitCode, len(result.Stderr)))
	}
	if len(result.Stdout) > maxExecOutputBytes {
		return execEv, checkError("exec stdout exceeds byte limit")
	}
	var echoed map[string]any
	if err := json.Unmarshal(result.Stdout, &echoed); err != nil {
		return execEv, checkError("exec stdout is not valid JSON")
	}
	if !reflect.DeepEqual(echoed, ping) {
		return execEv, checkError("exec stdout does not echo the sent document")
	}
	execEv.JSONEchoOK = true

	kernelCtx, kernelCancel := context.WithTimeout(ctx, 30*time.Second)
	defer kernelCancel()
	kernel, err := h.gw.Exec(kernelCtx, h.cfg.Workspace, sandboxName, []string{"uname", "-srm"}, nil)
	if err != nil {
		return execEv, fmt.Errorf("kernel check: %w", err)
	}
	if kernel.ExitCode != 0 {
		return execEv, checkError("kernel check failed")
	}

	line := strings.TrimSpace(string(kernel.Stdout))
	if len(line) > maxKernelBytes {
		line = line[:maxKernelBytes]
	}
	execEv.NodeKernel = line
	if line == "" {
		return execEv, checkError("kernel check returned no output")
	}
	return execEv, nil
}

func execDetail(ev *execEvidence) string {
	if ev == nil {
		return ""
	}
	return fmt.Sprintf("echo=%t stdout=%dB exit=%d kernel=%q", ev.JSONEchoOK, ev.StdoutBytes, ev.ExitCode, ev.NodeKernel)
}
