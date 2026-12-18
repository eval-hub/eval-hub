package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

var errNotFound = errors.New("sandbox not found")

// clearConnectionEnv makes flag parsing hermetic: the flags fall back to the
// LAUNCHER_*, OPENSHELL_* and REFERENCE_AGENT_* environment variables, so a
// developer machine with any of them exported must not leak into the tests.
func clearConnectionEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"LAUNCHER_BENCHMARK", "LAUNCHER_IMAGE", "LAUNCHER_SANDBOX_NAME", "LAUNCHER_POLICY_FILE", "LAUNCHER_EVIDENCE",
		"OPENSHELL_ENDPOINT", "OPENSHELL_WORKSPACE", "OPENSHELL_CA_CERT", "OPENSHELL_TOKEN_FILE",
		"REFERENCE_AGENT_MODEL_URL", "REFERENCE_AGENT_LOOKUP_URL",
	} {
		t.Setenv(key, "")
	}
}

func TestMain(m *testing.M) {
	isNotFound = func(err error) bool { return errors.Is(err, errNotFound) }
	os.Exit(m.Run())
}

type stubGateway struct {
	health    *types.HealthResult
	healthErr error
	info      *types.GatewayInfo
	user      *types.CurrentUser

	createErr    error
	waitErr      error
	waitPhase    types.SandboxPhase
	createLabels map[string]string
	createdName  string

	deleted    bool
	listed     []*types.Sandbox
	listErr    error
	getFn      func(ctx context.Context, workspace, name string) (*types.Sandbox, error)
	policies   []*types.PolicyStatusResult
	effective  types.SandboxConfig
	configErr  error
	afterExec  func()
	execResult *types.ExecResult
	execErr    error

	execEnv   map[string]string
	execCmd   []string
	execStdin []byte
	execCalls int
}

func healthyStub() *stubGateway {
	return &stubGateway{
		effective: types.SandboxConfig{PolicySource: types.PolicySourceSandbox, PolicyVersion: 1, PolicyHash: "sha256:policy"},
		waitPhase: types.SandboxReady,
		health:    &types.HealthResult{Healthy: true, Version: "v0.1.12"},
		info: &types.GatewayInfo{
			Status:  types.ServiceStatusHealthy,
			Version: "v0.1.12",
			ComputeDrivers: []types.ComputeDriverInfo{
				{Name: "kubernetes", DriverVersion: "v0.1.12"},
			},
			Extensions: []types.ExtensionInfo{
				{Kind: types.ExtensionKindComputeDriver, ConfiguredName: "kubernetes", ImplementationVersion: "v0.1.12"},
			},
		},
		user: &types.CurrentUser{Subject: "workspace-user", Roles: []string{"openshell-user"}, IdentityProvider: "oidc"},
	}
}

func activePolicy(version uint32, hash string) *types.PolicyStatusResult {
	return &types.PolicyStatusResult{
		ActiveVersion: version,
		Revision: types.SandboxPolicyRevision{
			Version:    version,
			Status:     types.PolicyLoadStatusLoaded,
			PolicyHash: hash,
			Provenance: map[string]string{"source": "admin-config"},
		},
	}
}

func failedPolicy(version uint32) *types.PolicyStatusResult {
	return &types.PolicyStatusResult{
		ActiveVersion: 0,
		Revision: types.SandboxPolicyRevision{
			Version: version,
			Status:  types.PolicyLoadStatusFailed,
		},
	}
}

func (s *stubGateway) HealthCheck(ctx context.Context) (*types.HealthResult, error) {
	return s.health, s.healthErr
}

func (s *stubGateway) GatewayInfo(ctx context.Context) (*types.GatewayInfo, error) {
	return s.info, nil
}

func (s *stubGateway) CurrentUser(ctx context.Context) (*types.CurrentUser, error) {
	return s.user, nil
}

func (s *stubGateway) Create(ctx context.Context, workspace, name string, spec *types.SandboxSpec, labels map[string]string) (*types.Sandbox, error) {
	s.createLabels = labels
	if s.createErr != nil {
		return nil, s.createErr
	}
	s.createdName = name
	return &types.Sandbox{
		Name:      name,
		Labels:    s.createLabels,
		ID:        "sbx-0123456789abcdef",
		CreatedAt: time.Now().UTC(),
		Spec:      *spec,
		Status:    types.SandboxStatus{Phase: types.SandboxReady, CurrentPolicyVersion: 1},
	}, nil
}

func (s *stubGateway) WaitReady(ctx context.Context, workspace, name string, pollInterval time.Duration) (*types.Sandbox, error) {
	if s.waitErr != nil {
		return nil, s.waitErr
	}
	return &types.Sandbox{
		Name:      name,
		Labels:    s.createLabels,
		ID:        "sbx-0123456789abcdef",
		CreatedAt: time.Now().UTC(),
		Status:    types.SandboxStatus{Phase: s.waitPhase, CurrentPolicyVersion: 1},
	}, nil
}

func (s *stubGateway) Get(ctx context.Context, workspace, name string) (*types.Sandbox, error) {
	if s.getFn != nil {
		return s.getFn(ctx, workspace, name)
	}
	if s.createdName == name && !s.deleted {
		return &types.Sandbox{Name: name, ID: "sbx-0123456789abcdef", Labels: s.createLabels}, nil
	}
	return nil, errNotFound
}

func (s *stubGateway) PolicyStatus(ctx context.Context, workspace, name string) (*types.PolicyStatusResult, error) {
	if len(s.policies) == 0 {
		return nil, errors.New("no scripted policy status")
	}
	status := s.policies[0]
	if len(s.policies) > 1 {
		s.policies = s.policies[1:]
	}
	return status, nil
}

func (s *stubGateway) SandboxConfig(context.Context, string, string) (*types.SandboxConfig, error) {
	return &s.effective, s.configErr
}

func (s *stubGateway) Exec(ctx context.Context, workspace, name string, command []string, env map[string]string, stdin []byte) (*types.ExecResult, error) {
	s.execCalls++
	s.execEnv, s.execCmd, s.execStdin = env, command, stdin
	if s.afterExec != nil {
		defer s.afterExec()
	}
	if s.execErr != nil {
		return nil, s.execErr
	}
	return s.execResult, nil
}

func (s *stubGateway) Delete(ctx context.Context, workspace, name string) (*types.DeletionResult, error) {
	s.deleted = true
	return &types.DeletionResult{Outcome: types.DeletionCompleted, SandboxID: "sbx-0123456789abcdef"}, nil
}

func (s *stubGateway) ListSandboxes(workspace string) (*v1.Pager[*types.Sandbox], error) {
	return v1.NewPager("", func(_ context.Context, token string) (*v1.Page[*types.Sandbox], error) {
		if token == "" {
			return &v1.Page[*types.Sandbox]{NextPageToken: "next"}, nil
		}
		return &v1.Page[*types.Sandbox]{Items: s.listed}, s.listErr
	}), nil
}

func runLauncher(t *testing.T, stub *stubGateway) evidence {
	t.Helper()
	l := newLauncher(fastConfig(), stub)
	return l.Run(context.Background())
}

func checkMap(ev evidence) map[string]checkResult {
	m := make(map[string]checkResult, len(ev.Checks))
	for _, c := range ev.Checks {
		m[c.Name] = c
	}
	return m
}

const pinnedImage = "registry.example.test/evalhub/evalhub@sha256:1111111111111111111111111111111111111111111111111111111111111111"

func fastConfig() config {
	cfg := defaultConfig()
	cfg.Endpoint = "gateway.example.test:443"
	cfg.Workspace = "tenant-ws"
	cfg.Benchmark = benchmarkLocal
	cfg.Image = pinnedImage
	cfg.ModelURL = "https://model.example.test/v1"
	cfg.LookupURL = "https://lookup.example.test"
	cfg.Timeout = 10 * time.Second
	cfg.PolicyTimeout = 500 * time.Millisecond
	cfg.ReadyTimeout = 500 * time.Millisecond
	cfg.PollInterval = time.Millisecond
	cfg.ExecTimeout = 5 * time.Second
	return cfg
}

func passingStub(benchmark string) *stubGateway {
	s := healthyStub()
	doc := fmt.Sprintf(`{"schema":"evalhub.reference-agent.result/v1","benchmark_id":%q,"model":"reference-model","num_examples_evaluated":3,"metrics":[{"name":"accuracy","value":1},{"name":"tool_use_rate","value":1}],"overall_score":1,"tool_calls":[{"task":1,"name":"lookup","ok":true},{"task":2,"name":"lookup","ok":true},{"task":3,"name":"lookup","ok":true}]}`, benchmark)
	s.execResult = &types.ExecResult{ExitCode: 0, Stdout: []byte(doc + "\n")}
	s.policies = []*types.PolicyStatusResult{activePolicy(1, "sha256:policy")}
	return s
}
func TestHappyPathLocalPasses(t *testing.T) {
	stub := passingStub(benchmarkLocal)
	ev := runLauncher(t, stub)
	if ev.Overall != "pass" {
		t.Fatalf("overall = %q, checks = %+v", ev.Overall, ev.Checks)
	}
	checks := checkMap(ev)
	for _, name := range []string{"versions", "create", "policy", "exec", "delete"} {
		if checks[name].Name == "" {
			t.Fatalf("missing check %q; checks = %+v", name, ev.Checks)
		}
		if checks[name].Status != "pass" {
			t.Fatalf("check %q = %q, checks = %+v", name, checks[name].Status, ev.Checks)
		}
	}
	if got := strings.Join(stub.execCmd, " "); got != agentBinary {
		t.Fatalf("exec command = %q, want %q", got, agentBinary)
	}
	if _, ok := stub.execEnv["REFERENCE_AGENT_LOOKUP_URL"]; ok {
		t.Fatal("local benchmark must not set REFERENCE_AGENT_LOOKUP_URL")
	}
	if stub.execEnv["REFERENCE_AGENT_MODEL_URL"] != "https://model.example.test/v1" {
		t.Fatalf("model URL env = %q", stub.execEnv["REFERENCE_AGENT_MODEL_URL"])
	}
	var job struct {
		Benchmark string `json:"benchmark_id"`
	}
	if err := json.Unmarshal(stub.execStdin, &job); err != nil || job.Benchmark != benchmarkLocal {
		t.Fatalf("exec stdin = %q, err = %v", stub.execStdin, err)
	}
	if ev.Result == nil || !ev.Result.SchemaValid || ev.Result.OverallScore != 1.0 || ev.Result.ToolUseRate != 1.0 || len(ev.Result.ToolCalls) != 3 {
		t.Fatalf("result evidence wrong: %+v", ev.Result)
	}
	if ev.Policy == nil || !ev.Policy.ReverifiedPostRun {
		t.Fatalf("policy not re-verified after exec: %+v", ev.Policy)
	}
	if ev.Delete == nil || !ev.Delete.AbsenceConfirmed {
		t.Fatalf("absence not confirmed: %+v", ev.Delete)
	}
	if stub.execCalls != 1 {
		t.Fatal("agent was not exec'd exactly once")
	}
}

func TestHappyPathRemotePasses(t *testing.T) {
	stub := passingStub(benchmarkRemote)
	cfg := fastConfig()
	cfg.Benchmark = benchmarkRemote
	ev := newLauncher(cfg, stub).Run(context.Background())
	if ev.Overall != "pass" {
		t.Fatalf("overall = %q, checks = %+v", ev.Overall, ev.Checks)
	}
	if stub.execEnv["REFERENCE_AGENT_LOOKUP_URL"] != "https://lookup.example.test" {
		t.Fatalf("lookup env = %q", stub.execEnv["REFERENCE_AGENT_LOOKUP_URL"])
	}
}

func TestLowScoreIsStillACompletedEvaluation(t *testing.T) {
	stub := passingStub(benchmarkLocal)
	doc := strings.Replace(string(stub.execResult.Stdout), `"overall_score":1`, `"overall_score":0.3333333333333333`, 1)
	doc = strings.Replace(doc, `{"name":"accuracy","value":1}`, `{"name":"accuracy","value":0.3333333333333333}`, 1)
	stub.execResult = &types.ExecResult{ExitCode: 0, Stdout: []byte(doc)}
	ev := runLauncher(t, stub)
	if ev.Overall != "pass" {
		t.Fatalf("valid low score must not fail the run: %+v", ev.Checks)
	}
	if ev.Result == nil || ev.Result.OverallScore > 0.34 {
		t.Fatalf("low score not recorded: %+v", ev.Result)
	}
}

func TestVersionsUnhealthyGatewayFails(t *testing.T) {
	stub := passingStub(benchmarkLocal)
	stub.health.Healthy = false
	ev := runLauncher(t, stub)
	if ev.Overall != "fail" {
		t.Fatalf("overall = %q", ev.Overall)
	}
	if stub.createdName != "" {
		t.Fatal("no sandbox should have been created")
	}
	if checkMap(ev)["exec"].Status != "skipped" {
		t.Fatal("exec must be skipped")
	}
}

func TestPolicyFailedFailsBeforeExec(t *testing.T) {
	stub := healthyStub()
	stub.policies = []*types.PolicyStatusResult{failedPolicy(1)}
	stub.execResult = &types.ExecResult{ExitCode: 0}
	ev := runLauncher(t, stub)
	checks := checkMap(ev)
	if ev.Overall != "fail" || checks["policy"].Status != "fail" {
		t.Fatalf("policy should fail the run: %+v", checks)
	}
	if checks["exec"].Status != "skipped" || stub.execCalls != 0 {
		t.Fatal("exec must not run when the policy check fails")
	}
	if !stub.deleted {
		t.Fatal("the sandbox must be deleted even when the policy check fails")
	}
}

func TestAgentFailureIsRecordedAndCleanedUp(t *testing.T) {
	stub := passingStub(benchmarkLocal)
	stub.execResult = &types.ExecResult{ExitCode: 4, Stderr: []byte("private-canary")}
	ev := runLauncher(t, stub)
	checks := checkMap(ev)
	if ev.Overall != "fail" || checks["exec"].Status != "fail" {
		t.Fatalf("agent failure must fail the run: %+v", checks)
	}
	if !stub.deleted || ev.Delete == nil || !ev.Delete.AbsenceConfirmed {
		t.Fatal("sandbox must be deleted after an agent failure")
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), "private-canary") {
		t.Fatal("agent stderr leaked into the evidence")
	}
}

func TestAgentInvalidResultDocumentFails(t *testing.T) {
	stub := passingStub(benchmarkLocal)
	stub.execResult = &types.ExecResult{ExitCode: 0, Stdout: []byte(`{"schema":"evalhub.reference-agent.result/v2"}`)}
	ev := runLauncher(t, stub)
	if ev.Overall != "fail" || checkMap(ev)["exec"].Status != "fail" {
		t.Fatalf("invalid result document must fail the run: %+v", ev.Checks)
	}
	if ev.Result != nil && ev.Result.SchemaValid {
		t.Fatal("result must not be marked valid")
	}
}

func TestEffectivePolicyChangesAfterExecFailsRun(t *testing.T) {
	stub := passingStub(benchmarkLocal)
	stub.afterExec = func() { stub.effective.PolicyHash = "changed" }
	ev := runLauncher(t, stub)
	if ev.Overall != "fail" || checkMap(ev)["exec"].Status != "fail" || ev.Policy.PolicyHash != "" {
		t.Fatalf("post-exec policy drift must fail the run: %+v", ev)
	}
}
