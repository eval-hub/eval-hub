package main

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"time"
)

// stageExec execs the reference agent once with the run's job on stdin and
// validates the bounded result document. The policy is re-verified after
// execution, mirroring the pre-execution check.
func (l *launcher) stageExec(ctx context.Context, st *runState) {
	start := time.Now()
	resultEv, execErr := l.checkExec(ctx, st)
	policy := st.evidence.Policy
	// Fresh bounded context: the run context may be expired when the agent
	// itself consumed the deadline; cleanup-grade verification must not
	// inherit that.
	verifyCtx, verifyCancel := context.WithTimeout(context.Background(), l.cfg.PolicyTimeout)
	policyErr := l.verifyEffectivePolicy(verifyCtx, st.sandboxName, policy.ActiveVersion, policy.PolicyHash)
	verifyCancel()
	if policyErr != nil {
		policy.PolicyHash, policy.Provenance = "", nil
		if execErr == nil {
			execErr = checkError("effective policy could not be confirmed after exec")
		}
	} else {
		policy.ReverifiedPostRun = true
	}
	st.evidence.Result = resultEv
	st.evidence.Checks = append(st.evidence.Checks, l.record("exec", start, execErr, execDetail(resultEv)))
}

func execDetail(ev *resultEvidence) string {
	if ev == nil {
		return ""
	}
	if !ev.SchemaValid {
		return fmt.Sprintf("exit=%d stdout=%dB", ev.ExitCode, ev.StdoutBytes)
	}
	return fmt.Sprintf("exit=%d score=%.4f tool_use=%.4f calls=%d", ev.ExitCode, ev.OverallScore, ev.ToolUseRate, len(ev.ToolCalls))
}

func (l *launcher) checkExec(ctx context.Context, st *runState) (*resultEvidence, error) {
	resultEv := &resultEvidence{}

	job, err := json.Marshal(struct {
		Benchmark string `json:"benchmark_id"`
	}{Benchmark: st.cfg.Benchmark})
	if err != nil || len(job) > 1024 {
		return resultEv, checkError("could not encode the benchmark job")
	}

	env := map[string]string{"REFERENCE_AGENT_MODEL_URL": st.cfg.ModelURL}
	if st.cfg.Benchmark == benchmarkRemote {
		env["REFERENCE_AGENT_LOOKUP_URL"] = st.cfg.LookupURL
	}

	execCtx, cancel := context.WithTimeout(ctx, l.cfg.ExecTimeout)
	defer cancel()

	execResult, err := l.gw.Exec(execCtx, st.cfg.Workspace, st.sandboxName, []string{agentBinary}, env, job)
	if err != nil {
		return resultEv, fmt.Errorf("exec: %w", err)
	}
	resultEv.ExitCode = execResult.ExitCode
	resultEv.StdoutBytes = len(execResult.Stdout)
	resultEv.StderrBytes = len(execResult.Stderr)
	if execResult.ExitCode != 0 {
		// Never include stderr contents in evidence: they are agent
		// diagnostics and may quote model or lookup data.
		return resultEv, checkError(fmt.Sprintf("reference-agent exited %d", execResult.ExitCode))
	}
	parsed, err := parseAgentResult(execResult.Stdout, st.cfg.Benchmark)
	if err != nil {
		return resultEv, err
	}
	parsed.ExitCode = resultEv.ExitCode
	parsed.StdoutBytes = resultEv.StdoutBytes
	parsed.StderrBytes = resultEv.StderrBytes
	return parsed, nil
}
