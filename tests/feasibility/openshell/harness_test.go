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
// OPENSHELL_* environment variables, so a developer machine with any of them
// exported must not leak into the tests.
func clearConnectionEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"OPENSHELL_ENDPOINT",
		"OPENSHELL_WORKSPACE",
		"OPENSHELL_DENIED_WORKSPACE",
		"OPENSHELL_CA_CERT",
		"OPENSHELL_TOKEN_FILE",
		"OPENSHELL_SANDBOX_NAMESPACE",
		"FEASIBILITY_POLICY_FILE",
		"FEASIBILITY_EVIDENCE",
	} {
		t.Setenv(key, "")
	}
}

func TestMain(m *testing.M) {
	isNotFound = func(err error) bool { return errors.Is(err, errNotFound) }
	os.Exit(m.Run())
}

type stubGateway struct {
	health         *types.HealthResult
	healthErr      error
	info           *types.GatewayInfo
	infoErr        error
	user           *types.CurrentUser
	userErr        error
	createErr      error
	waitErr        error
	waitPhase      types.SandboxPhase
	memberRole     types.WorkspaceRole
	listErr        error
	listed         []*types.Sandbox
	deniedErr      error
	getAlwaysFound bool
	execStdout     map[string][]byte
	execExit       map[string]int
	execErr        map[string]error
	deleteFn       func(ctx context.Context, workspace, name string) (*types.DeletionResult, error)
	policies       []*types.PolicyStatusResult
	effective      types.SandboxConfig
	configErr      error

	createLabels map[string]string
	getFn        func(ctx context.Context, workspace, name string) (*types.Sandbox, error)
	afterExec    func()

	createdName string
	deleted     bool
}

func healthyStub() *stubGateway {
	return &stubGateway{
		effective: types.SandboxConfig{PolicySource: types.PolicySourceSandbox, PolicyVersion: 1, PolicyHash: "sha256:policy"},
		waitPhase: types.SandboxReady, memberRole: types.WorkspaceRoleUser, deniedErr: &types.StatusError{Code: types.ErrorPermissionDenied},
		health: &types.HealthResult{Healthy: true, Version: "v0.1.12"},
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

func fastConfig() config {
	cfg := defaultConfig()
	cfg.Endpoint = "gateway.example.test:443"
	cfg.Workspace = "tenant-ws"
	cfg.DeniedWorkspace = "other-ws"
	cfg.Image = "registry.example.test/ubi9/ubi-minimal:9.6"
	cfg.Timeout = 10 * time.Second
	cfg.PolicyTimeout = 500 * time.Millisecond
	cfg.ReadyTimeout = 500 * time.Millisecond
	cfg.PollInterval = time.Millisecond
	return cfg
}

func (s *stubGateway) HealthCheck(ctx context.Context) (*types.HealthResult, error) {
	return s.health, s.healthErr
}

func (s *stubGateway) GatewayInfo(ctx context.Context) (*types.GatewayInfo, error) {
	return s.info, s.infoErr
}

func (s *stubGateway) CurrentUser(ctx context.Context) (*types.CurrentUser, error) {
	return s.user, s.userErr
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
	if s.getAlwaysFound || (s.createdName == name && !s.deleted) {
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

func (s *stubGateway) Exec(ctx context.Context, workspace, name string, command []string, stdin []byte) (*types.ExecResult, error) {
	key := strings.Join(command, " ")
	if key == "uname -srm" && s.afterExec != nil {
		defer s.afterExec()
	}
	if err, ok := s.execErr[key]; ok {
		return nil, err
	}
	stdout, ok := s.execStdout[key]
	if !ok {
		switch key {
		case "cat":
			stdout = stdin
		case "uname -srm":
			stdout = []byte("Linux 9.6.0 6.11.0-test\n")
		default:
			return nil, fmt.Errorf("no scripted exec result for %q", key)
		}
	}
	exit := 0
	if code, ok := s.execExit[key]; ok {
		exit = code
	}
	return &types.ExecResult{ExitCode: exit, Stdout: stdout}, nil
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
			Version:   version,
			Status:    types.PolicyLoadStatusFailed,
			LoadError: "invalid policy rule",
		},
	}
}

func pendingPolicy(version uint32) *types.PolicyStatusResult {
	return &types.PolicyStatusResult{
		ActiveVersion: 0,
		Revision: types.SandboxPolicyRevision{
			Version: version,
			Status:  types.PolicyLoadStatusPending,
		},
	}
}

func passingStub() *stubGateway {
	s := healthyStub()
	s.policies = []*types.PolicyStatusResult{activePolicy(1, "sha256:policy")}
	return s
}

func runHarness(t *testing.T, stub *stubGateway) evidence {
	t.Helper()
	h := newHarness(fastConfig(), stub)
	return h.Run(context.Background())
}

func checkMap(ev evidence) map[string]checkResult {
	m := make(map[string]checkResult, len(ev.Checks))
	for _, c := range ev.Checks {
		m[c.Name] = c
	}
	return m
}

func TestHappyPath(t *testing.T) {
	stub := passingStub()
	ev := runHarness(t, stub)
	if ev.Overall != "pass" {
		t.Fatalf("overall = %q, checks = %+v", ev.Overall, ev.Checks)
	}
	checks := checkMap(ev)
	for _, name := range []string{"versions", "create", "policy", "exec", "delete", "storage"} {
		if checks[name].Name == "" {
			t.Fatalf("missing check %q; checks = %+v", name, ev.Checks)
		}
	}
	if checks["storage"].Status != "skipped" {
		t.Fatalf("storage should be skipped without a namespace, got %q", checks["storage"].Status)
	}
	if ev.Gateway == nil || ev.Gateway.GatewayVersion != "v0.1.12" {
		t.Fatalf("gateway evidence not recorded: %+v", ev.Gateway)
	}
	if ev.Caller == nil || ev.Caller.Subject != "workspace-user" || ev.Caller.AppearsAdmin {
		t.Fatalf("caller evidence wrong: %+v", ev.Caller)
	}
	if ev.Sandbox == nil || ev.Sandbox.ID != "sbx-0123456789abcdef" {
		t.Fatalf("sandbox evidence wrong: %+v", ev.Sandbox)
	}
	if ev.Policy == nil || ev.Policy.ActiveVersion != 1 || ev.Policy.RevisionStatus != "Loaded" {
		t.Fatalf("policy evidence wrong: %+v", ev.Policy)
	}
	if ev.Exec == nil || !ev.Exec.JSONEchoOK || ev.Exec.ExitCode != 0 {
		t.Fatalf("exec evidence wrong: %+v", ev.Exec)
	}
	if ev.Delete == nil || !ev.Delete.AbsenceConfirmed || ev.Delete.Outcome != "completed" {
		t.Fatalf("delete evidence wrong: %+v", ev.Delete)
	}
	if !ev.RequestIDs.Distinct || ev.RequestIDs.Create == ev.RequestIDs.Exec {
		t.Fatalf("request IDs not distinct: %+v", ev.RequestIDs)
	}
	if !strings.Contains(ev.RequestIDs.Mode, "sdk-go v0.1.12") {
		t.Fatalf("request ID mode should record the SDK limitation: %+v", ev.RequestIDs)
	}
	if !stub.deleted {
		t.Fatal("sandbox was not deleted")
	}
}

func TestVersionsUnhealthyGatewayFails(t *testing.T) {
	stub := passingStub()
	stub.health.Healthy = false
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if ev.Overall != "fail" {
		t.Fatalf("overall = %q", ev.Overall)
	}
	if checks["create"].Status != "skipped" {
		t.Fatalf("create should be skipped, got %q", checks["create"].Status)
	}
	if stub.createdName != "" {
		t.Fatal("no sandbox should have been created")
	}
}

func TestRoleNameIsOnlyEvidence(t *testing.T) {
	stub := passingStub()
	stub.user.Roles = []string{"non-admin"}
	ev := runHarness(t, stub)
	if ev.Overall != "pass" || !ev.Caller.NonAdminVerified {
		t.Fatalf("role name overrode workspace checks: %+v", ev.Checks)
	}
}

func TestVersionsAdminAllowedWithFlag(t *testing.T) {
	stub := passingStub()
	stub.user.Roles = []string{"openshell-admin"}
	cfg := fastConfig()
	cfg.RequireNonAdmin = false
	h := newHarness(cfg, stub)
	ev := h.Run(context.Background())
	if ev.Overall != "pass" {
		t.Fatalf("overall = %q", ev.Overall)
	}
}

func TestCreateFailureSkipsRestAndReportsFail(t *testing.T) {
	stub := passingStub()
	stub.createErr = &types.StatusError{Code: types.ErrorInvalidArgument, Message: "gateway rejected create"}
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if ev.Overall != "fail" {
		t.Fatalf("overall = %q", ev.Overall)
	}
	if checks["create"].Status != "fail" {
		t.Fatalf("create should fail, got %q", checks["create"].Status)
	}
	if checks["policy"].Status != "skipped" || checks["exec"].Status != "skipped" || checks["delete"].Status != "skipped" {
		t.Fatalf("downstream checks should be skipped: %+v", checks)
	}
}

func TestWaitReadyFailureStillDeletes(t *testing.T) {
	stub := passingStub()
	stub.waitErr = errors.New("not ready before deadline")
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if checks["create"].Status != "fail" {
		t.Fatalf("create should fail, got %q", checks["create"].Status)
	}
	if !stub.deleted {
		t.Fatal("a created-but-not-ready sandbox must still be deleted")
	}
}

func (s *stubGateway) Delete(ctx context.Context, workspace, name string) (*types.DeletionResult, error) {
	if s.deleteFn != nil {
		return s.deleteFn(ctx, workspace, name)
	}
	s.deleted = true
	return &types.DeletionResult{Outcome: types.DeletionCompleted, SandboxID: "sbx-0123456789abcdef"}, nil
}

func TestPolicyPendingThenLoadedPasses(t *testing.T) {
	stub := healthyStub()
	stub.policies = []*types.PolicyStatusResult{pendingPolicy(1), activePolicy(1, "sha256:policy")}
	ev := runHarness(t, stub)
	if ev.Overall != "pass" {
		t.Fatalf("overall = %q, checks = %+v", ev.Overall, ev.Checks)
	}
}

func TestEffectivePolicyMustMatchBeforeExec(t *testing.T) {
	for name, change := range map[string]func(*stubGateway){
		"global override": func(s *stubGateway) { s.effective.PolicySource = types.PolicySourceGlobal },
		"version":         func(s *stubGateway) { s.effective.PolicyVersion++ },
		"hash":            func(s *stubGateway) { s.effective.PolicyHash = "different" },
		"unavailable":     func(s *stubGateway) { s.configErr = context.DeadlineExceeded },
	} {
		t.Run(name, func(t *testing.T) {
			s := passingStub()
			change(s)
			ev := runHarness(t, s)
			if ev.Overall != "fail" || checkMap(ev)["policy"].Status != "fail" || ev.Exec != nil || !s.deleted {
				t.Fatalf("unverified policy must block exec and clean up: %+v", ev.Checks)
			}
		})
	}
}

func TestEffectivePolicyChangedDuringExec(t *testing.T) {
	s := passingStub()
	s.afterExec = func() { s.effective.PolicyHash = "changed" }
	ev := runHarness(t, s)
	if ev.Overall != "fail" || checkMap(ev)["exec"].Status != "fail" || ev.Policy.PolicyHash != "" || !s.deleted {
		t.Fatalf("unverified probe policy: %+v", ev)
	}
}

func TestPolicyFailedFailsBeforeExec(t *testing.T) {
	stub := healthyStub()
	stub.policies = []*types.PolicyStatusResult{failedPolicy(1)}
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if ev.Overall != "fail" {
		t.Fatalf("overall = %q", ev.Overall)
	}
	if checks["policy"].Status != "fail" {
		t.Fatalf("policy should fail, got %q", checks["policy"].Status)
	}
	if checks["exec"].Status != "skipped" {
		t.Fatalf("exec must not run when policy fails, got %q", checks["exec"].Status)
	}
	if !stub.deleted {
		t.Fatal("the sandbox must be deleted even when the policy check fails")
	}
}

func TestPolicyNeverActiveDeadlineFails(t *testing.T) {
	stub := healthyStub()
	stub.policies = []*types.PolicyStatusResult{pendingPolicy(1)} // sticky pending
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if checks["policy"].Status != "fail" {
		t.Fatalf("policy should fail at the deadline, got %q", checks["policy"].Status)
	}
	if !strings.Contains(checks["policy"].Detail, "did not become active") {
		t.Fatalf("unexpected policy detail: %q", checks["policy"].Detail)
	}
}

func TestExecInvalidJSONFails(t *testing.T) {
	stub := passingStub()
	stub.execStdout = map[string][]byte{"cat": []byte("not json")}
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if checks["exec"].Status != "fail" {
		t.Fatalf("exec should fail, got %q", checks["exec"].Status)
	}
}

func TestExecOversizeStdoutFails(t *testing.T) {
	stub := passingStub()
	stub.execStdout = map[string][]byte{"cat": make([]byte, maxExecOutputBytes+1)}
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if checks["exec"].Status != "fail" {
		t.Fatalf("exec should fail on oversize stdout, got %q", checks["exec"].Status)
	}
	if !strings.Contains(checks["exec"].Detail, "exceeds") {
		t.Fatalf("unexpected detail: %q", checks["exec"].Detail)
	}
}

func TestExecWrongEchoFails(t *testing.T) {
	stub := passingStub()
	stub.execStdout = map[string][]byte{"cat": []byte(`{"schema":"other","nonce":"x","echo":false}`)}
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if checks["exec"].Status != "fail" {
		t.Fatalf("exec should fail on mismatch, got %q", checks["exec"].Status)
	}
}

func TestExecNonZeroExitFails(t *testing.T) {
	stub := passingStub()
	stub.execExit = map[string]int{"cat": 2}
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if checks["exec"].Status != "fail" {
		t.Fatalf("exec should fail on non-zero exit, got %q", checks["exec"].Status)
	}
}

func TestKernelFailuresBlockQualification(t *testing.T) {
	const kernel = "uname -srm"
	for name, setup := range map[string]func(*stubGateway){
		"stream failure":  func(s *stubGateway) { s.execErr = map[string]error{kernel: errors.New("stream failed")} },
		"command failure": func(s *stubGateway) { s.execExit = map[string]int{kernel: 1} },
		"blank output":    func(s *stubGateway) { s.execStdout = map[string][]byte{kernel: []byte(" \n")} },
	} {
		t.Run(name, func(t *testing.T) {
			s := passingStub()
			setup(s)
			ev := runHarness(t, s)
			if ev.Overall != "fail" || checkMap(ev)["exec"].Status != "fail" || !s.deleted {
				t.Fatalf("kernel check must fail and clean up: %+v", ev.Checks)
			}
		})
	}
}

func TestDeleteAbsentConfirmedPasses(t *testing.T) {
	stub := passingStub()
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if checks["delete"].Status != "pass" {
		t.Fatalf("delete should pass, got %q (%s)", checks["delete"].Status, checks["delete"].Detail)
	}
	if ev.Delete == nil || !ev.Delete.AbsenceConfirmed {
		t.Fatalf("absence not confirmed: %+v", ev.Delete)
	}
}

func (s *stubGateway) ListSandboxes(workspace string) (*v1.Pager[*types.Sandbox], error) {
	return v1.NewPager("", func(_ context.Context, token string) (*v1.Page[*types.Sandbox], error) {
		if token == "" {
			return &v1.Page[*types.Sandbox]{NextPageToken: "next"}, nil
		}
		return &v1.Page[*types.Sandbox]{Items: s.listed}, s.listErr
	}), nil
}

func TestNotFoundRequiresAuthorizedSandboxList(t *testing.T) {
	for _, stage := range []string{"before delete", "after delete", "list denied"} {
		t.Run(stage, func(t *testing.T) {
			s := passingStub()
			if stage == "list denied" {
				s.listErr = &types.StatusError{Code: types.ErrorPermissionDenied}
			} else {
				// Workspace membership is readable but the sandbox is still listed.
				s.listed = []*types.Sandbox{{ID: "sbx-0123456789abcdef"}}
				if stage == "before delete" {
					s.getFn = func(context.Context, string, string) (*types.Sandbox, error) {
						return nil, errNotFound
					}
				}
			}
			ev := runHarness(t, s)
			if ev.Overall != "fail" || ev.Delete == nil || ev.Delete.AbsenceConfirmed ||
				ev.Cleanup == nil || ev.Cleanup.AbsenceConfirmed || checkMap(ev)["cleanup"].Status != "fail" {
				t.Fatalf("unverified absence: %+v", ev.Checks)
			}
		})
	}
}

func TestDeleteSandboxStillPresentFails(t *testing.T) {
	stub := passingStub()
	stub.getAlwaysFound = true
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if checks["delete"].Status != "fail" {
		t.Fatalf("delete should fail when the sandbox never disappears, got %q", checks["delete"].Status)
	}
}

func TestStorage(t *testing.T) {
	for _, tc := range []struct{ scenario, storage, overall string }{
		{"clean", "pass", "pass"},
		{"orphan", "fail", "fail"},
		{"wrong cluster", "fail", "fail"},
		{"retry", "pass", "fail"},
		{"delete failed", "fail", "fail"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			scenario := tc.scenario
			stub := passingStub()
			cfg := fastConfig()
			cfg.Namespace, cfg.KubeContext = "openshell-sandboxes", "pilot"
			if scenario == "retry" || scenario == "delete failed" {
				stub.deleteFn = func(context.Context, string, string) (*types.DeletionResult, error) {
					if scenario == "retry" {
						stub.deleteFn = nil
					}
					return nil, context.DeadlineExceeded
				}
			}
			h := newHarness(cfg, stub)
			h.list = func(_ context.Context, resource string) ([]string, error) {
				if resource == "pods" {
					if stub.deleted || stub.createdName == "" || scenario == "wrong cluster" {
						return nil, nil
					}
					return []string{"sbx-0123456789abcdef"}, nil
				}
				if stub.createdName != "" && !stub.deleted {
					t.Fatal("second PVC snapshot before confirmed deletion")
				}
				if stub.deleted && scenario == "orphan" {
					return []string{"existing-pvc", "pvc-sbx-0123456789abcdef"}, nil
				}
				return []string{"existing-pvc"}, nil
			}
			ev := h.Run(t.Context())
			if ev.Storage.Status != tc.storage || ev.Storage.KubeContext != "pilot" || ev.Overall != tc.overall {
				t.Fatalf("storage=%+v checks=%+v", ev.Storage, ev.Checks)
			}
			if scenario == "orphan" && len(ev.Storage.Offending) != 1 {
				t.Fatal("missing orphan evidence")
			}
			if scenario == "retry" && (ev.Delete.AbsenceConfirmed || checkMap(ev)["delete"].Status != "fail" ||
				ev.Cleanup == nil || !ev.Cleanup.AbsenceConfirmed || ev.Cleanup.Outcome != "completed" || ev.Storage.PVCsChecked != 1) {
				t.Fatalf("delete=%+v cleanup=%+v", ev.Delete, ev.Cleanup)
			}
		})
	}
}

func writeTempFile(t *testing.T, name string, contents []byte) string {
	t.Helper()
	path := t.TempDir() + "/" + name
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMissingKubectlFailsStorage(t *testing.T) {
	cfg := fastConfig()
	cfg.Namespace, cfg.KubeContext, cfg.Kubectl = "ns", "pilot", t.TempDir()+"/missing"
	ev := newHarness(cfg, passingStub()).Run(t.Context())
	if ev.Overall != "fail" || ev.Storage.Status != "fail" || !strings.Contains(ev.Storage.Note, "kubectl") {
		t.Fatalf("missing kubectl: %+v", ev.Checks)
	}
}

func TestStorageRequiresContext(t *testing.T) {
	clearConnectionEnv(t)
	_, err := parseFlags([]string{"--endpoint", "http://gw:8080", "--workspace", "ws", "--no-auth", "--sandbox-namespace", "ns"})
	if err == nil || !strings.Contains(err.Error(), "--kube-context") {
		t.Fatalf("missing context: %v", err)
	}
}

func TestParseFlagsPlaintextHTTPRequiresNoAuth(t *testing.T) {
	clearConnectionEnv(t)
	_, err := parseFlags([]string{"--endpoint", "http://127.0.0.1:8080", "--workspace", "ws"})
	if err == nil || !strings.Contains(err.Error(), "--no-auth is required") {
		t.Fatalf("plaintext endpoint without --no-auth must fail, got %v", err)
	}
}

func TestParseFlagsPlaintextHTTPWithNoAuthOK(t *testing.T) {
	clearConnectionEnv(t)
	cli, err := parseFlags([]string{"--endpoint", "http://127.0.0.1:8080", "--workspace", "ws", "--no-auth"})
	if err != nil {
		t.Fatalf("plaintext development gateway must be accepted with --no-auth: %v", err)
	}
	if cli.Transport != "plaintext" {
		t.Fatalf("transport = %q, want plaintext", cli.Transport)
	}
	if cli.RequireNonAdmin {
		t.Fatal("development runs should default to skipping non-admin verification")
	}
}

func TestParseFlagsNoAuthRejectsExplicitNonAdmin(t *testing.T) {
	clearConnectionEnv(t)
	_, err := parseFlags([]string{"--endpoint", "http://127.0.0.1:8080", "--workspace", "ws", "--denied-workspace", "control", "--no-auth", "--require-non-admin"})
	if err == nil || !strings.Contains(err.Error(), "--require-non-admin cannot be used with --no-auth") {
		t.Fatalf("silently skipped explicit non-admin verification: %v", err)
	}
}

func TestParseFlagsPlaintextHTTPRejectsCACert(t *testing.T) {
	clearConnectionEnv(t)
	ca := writeTempFile(t, "ca.pem", []byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"))
	_, err := parseFlags([]string{"--endpoint", "http://127.0.0.1:8080", "--workspace", "ws", "--no-auth", "--ca-cert", ca})
	if err == nil || !strings.Contains(err.Error(), "meaningless") {
		t.Fatalf("plaintext endpoint with --ca-cert must fail, got %v", err)
	}
}

func TestParseFlagsHTTPSEndpointNeedsCA(t *testing.T) {
	clearConnectionEnv(t)
	_, err := parseFlags([]string{"--endpoint", "https://gw.example.test:443", "--workspace", "ws", "--token-file", writeTempFile(t, "token", []byte("abc"))})
	if err == nil || !strings.Contains(err.Error(), "--ca-cert") {
		t.Fatalf("TLS endpoint must require --ca-cert, got %v", err)
	}
}

func TestParseFlagsHTTPSEndpointOK(t *testing.T) {
	clearConnectionEnv(t)
	ca := writeTempFile(t, "ca.pem", []byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"))
	tok := writeTempFile(t, "token", []byte("workspace-member-token"))
	cli, err := parseFlags([]string{"--endpoint", "https://gw.example.test:443", "--workspace", "ws", "--denied-workspace", "other", "--ca-cert", ca, "--token-file", tok})
	if err != nil {
		t.Fatalf("TLS endpoint with CA and token must be accepted: %v", err)
	}
	if cli.Transport != "tls" {
		t.Fatalf("transport = %q, want tls", cli.Transport)
	}
}

func TestDryRunPlanRecordsPlaintextTransport(t *testing.T) {
	clearConnectionEnv(t)
	cli, err := parseFlags([]string{"--endpoint", "http://127.0.0.1:8080", "--workspace", "ws", "--no-auth", "--dry-run"})
	if err != nil {
		t.Fatal(err)
	}
	plan := dryRunPlan(cli.config)
	transport, ok := plan["transport"].(string)
	if !ok || !strings.Contains(transport, "plaintext") {
		t.Fatalf("plan should record plaintext transport: %v", plan)
	}
}

func TestDryRunPlanNeedsNoGateway(t *testing.T) {
	clearConnectionEnv(t)
	cli, err := parseFlags([]string{"--dry-run"})
	if err != nil {
		t.Fatalf("dry-run must not require endpoint/ca/token: %v", err)
	}
	plan := dryRunPlan(cli.config)
	if plan["schema"] != "evalhub.openshell-feasibility.plan/v1" {
		t.Fatalf("unexpected plan: %v", plan)
	}
	checks, ok := plan["checks"].([]string)
	if !ok || len(checks) != 6 {
		t.Fatalf("plan should describe 6 checks: %v", plan)
	}
}

func TestParseFlagsRequiresEndpointAndCA(t *testing.T) {
	clearConnectionEnv(t)
	_, err := parseFlags([]string{"--workspace", "ws", "--no-auth", "--ca-cert", writeTempFile(t, "ca", []byte("ca"))})
	if err == nil || !strings.Contains(err.Error(), "--endpoint (or OPENSHELL_ENDPOINT) is required") {
		t.Fatalf("missing endpoint: %v", err)
	}
	_, err = parseFlags([]string{"--workspace", "ws", "--no-auth", "--endpoint", "gw:443"})
	if err == nil || !strings.Contains(err.Error(), "--ca-cert (or OPENSHELL_CA_CERT) is required") {
		t.Fatalf("missing CA: %v", err)
	}
}

func TestEmptyPort(t *testing.T) {
	for _, endpoint := range []string{"gw:", "https://gw:", "http://gw:"} {
		_, problems := resolveTransport(endpoint, "", true)
		if !strings.Contains(strings.Join(problems, " "), "--endpoint") {
			t.Errorf("missing port accepted: %s", endpoint)
		}
	}
}

func TestTokenFileLimit(t *testing.T) {
	token := strings.Repeat("x", maxTokenFileBytes)
	for _, raw := range []string{"", "  ", token + " ", token} {
		got, err := readToken(writeTempFile(t, "token", []byte(raw)))
		if (err == nil) != (raw == token) || err == nil && got != token {
			t.Errorf("read %d bytes: %v", len(raw), err)
		}
	}
}

func TestEvidenceRejectsDirectory(t *testing.T) {
	clearConnectionEnv(t)
	_, err := parseFlags([]string{"--endpoint", "http://gw:8080", "--workspace", "ws", "--no-auth", "--evidence", t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "--evidence") {
		t.Fatalf("expected evidence directory error, got %v", err)
	}
}

func TestEvidenceCannotReplaceInput(t *testing.T) {
	clearConnectionEnv(t)
	input := writeTempFile(t, "input", []byte("token"))
	alias := input + ".link"
	if err := os.Symlink(input, alias); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--ca-cert", "--token-file", "--policy-file"} {
		_, err := parseFlags([]string{"--endpoint", "gw:443", "--workspace", "ws", "--denied-workspace", "control",
			"--token-file", writeTempFile(t, "token", []byte("ok")), "--ca-cert", writeTempFile(t, "ca", []byte("ca")),
			flag, alias, "--evidence", input})
		if err == nil || !strings.Contains(err.Error(), "--evidence") {
			t.Errorf("accepted alias for %s: %v", flag, err)
		}
	}
}

func TestPolicyFileOversizeRejected(t *testing.T) {
	dir := t.TempDir()
	big := dir + "/policy.json"
	if err := os.WriteFile(big, make([]byte, maxPolicyFileBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := loadPolicyFile(big)
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversize policy file must be rejected, got %v", err)
	}
}

func TestAlreadyExistsReconcilesPendingCleanup(t *testing.T) {
	cfg, stub := fastConfig(), passingStub()
	cfg.SandboxName = "pending"
	stub.createdName = cfg.SandboxName
	stub.createErr = &types.StatusError{Code: types.ErrorAlreadyExists}
	ev := newHarness(cfg, stub).Run(t.Context())
	if ev.Overall != "fail" || ev.Exec != nil || !stub.deleted || ev.Delete == nil || !ev.Delete.AbsenceConfirmed {
		t.Fatalf("pending sandbox was not cleaned up: %+v", ev.Checks)
	}
}

func TestCreateAmbiguousFailureAdoptsOwnedSandbox(t *testing.T) {
	stub := passingStub()
	stub.createErr = errors.New("transport: connection reset by peer")
	stub.getFn = func(ctx context.Context, workspace, name string) (*types.Sandbox, error) {
		if stub.deleted {
			return nil, errNotFound
		}
		return &types.Sandbox{
			Name:   name,
			ID:     "sbx-ambiguous",
			Labels: stub.createLabels, // this run's ownership marker
			Status: types.SandboxStatus{Phase: types.SandboxReady, CurrentPolicyVersion: 1},
		}, nil
	}
	stub.deleteFn = func(context.Context, string, string) (*types.DeletionResult, error) {
		stub.deleted = true
		return &types.DeletionResult{Outcome: types.DeletionCompleted, SandboxID: "sbx-ambiguous"}, nil
	}
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if checks["create"].Status != "fail" {
		t.Fatalf("create should fail with the ambiguous error, got %q", checks["create"].Status)
	}
	if !stub.deleted {
		t.Fatal("a sandbox owned by this run must be marked for cleanup after an ambiguous create failure")
	}
	if ev.Sandbox == nil || ev.Sandbox.ID != "sbx-ambiguous" {
		t.Fatalf("sandbox identity after ambiguous create must be recorded: %+v", ev.Sandbox)
	}
}

func TestCreateAmbiguousFailureLeavesForeignSandboxAlone(t *testing.T) {
	stub := passingStub()
	stub.createErr = errors.New("transport: connection reset by peer")
	stub.getFn = func(ctx context.Context, workspace, name string) (*types.Sandbox, error) {
		// same name, but not owned by this run: a pre-existing sandbox that
		// collides on the requested name must never be deleted
		labels := map[string]string{}
		for k, v := range stub.createLabels {
			labels[k] = v
		}
		labels[runIDLabel] = "some-other-run"
		return &types.Sandbox{Name: name, ID: "sbx-foreign", Labels: labels}, nil
	}
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if checks["create"].Status != "fail" {
		t.Fatalf("create should fail, got %q", checks["create"].Status)
	}
	if stub.deleted {
		t.Fatal("a sandbox not owned by this run must not be deleted")
	}
}

func TestCreateAmbiguousFailureSandboxNotFound(t *testing.T) {
	stub := passingStub()
	stub.createErr = errors.New("transport: context deadline exceeded")
	// Persistent not-found cannot exclude a late completion.
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if checks["create"].Status != "fail" {
		t.Fatalf("create should fail, got %q", checks["create"].Status)
	}
	if checks["reconcile"].Status != "fail" || !strings.Contains(checks["reconcile"].Detail, ev.RequestIDs.Create) {
		t.Fatalf("missing unresolved create evidence: %+v", checks)
	}
	if stub.deleted {
		t.Fatal("no sandbox must be marked for cleanup when the gateway reports none")
	}
}

func TestWaitReadyFailureRecordsSandboxIdentity(t *testing.T) {
	stub := passingStub()
	stub.waitErr = errors.New("not ready before deadline")
	ev := runHarness(t, stub)
	checks := checkMap(ev)
	if checks["create"].Status != "fail" {
		t.Fatalf("create should fail, got %q", checks["create"].Status)
	}
	if ev.Sandbox == nil {
		t.Fatal("sandbox identity must be recorded before readiness is waited on")
	}
	if ev.Sandbox.Name == "" || ev.Sandbox.ID != "sbx-0123456789abcdef" {
		t.Fatalf("sandbox name/ID must be saved immediately after create: %+v", ev.Sandbox)
	}
	if !stub.deleted {
		t.Fatal("the sandbox must still be deleted")
	}
}

func TestCleanupAfterRunContextCancelled(t *testing.T) {
	stub := passingStub()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stub.afterExec = cancel
	stub.deleteFn = func(cleanup context.Context, _, _ string) (*types.DeletionResult, error) {
		if ctx.Err() != context.Canceled || cleanup.Err() != nil {
			t.Fatalf("run=%v cleanup=%v", ctx.Err(), cleanup.Err())
		}
		stub.deleted = true
		return &types.DeletionResult{Outcome: types.DeletionCompleted}, nil
	}
	ev := newHarness(fastConfig(), stub).Run(ctx)
	checks := checkMap(ev)
	if ev.Overall != "fail" || checks["run"].Detail != "cancelled" || checks["delete"].Status != "pass" || !ev.Delete.AbsenceConfirmed {
		t.Fatalf("cancelled run with successful cleanup: %+v", ev.Checks)
	}
}

func TestMissingPolicyHashBlocksExec(t *testing.T) {
	for _, hash := range []string{"", "  "} {
		stub := passingStub()
		stub.policies = []*types.PolicyStatusResult{activePolicy(1, hash)}
		ev := runHarness(t, stub)
		if ev.Overall != "fail" || ev.Exec != nil || !stub.deleted || checkMap(ev)["policy"].Status != "fail" {
			t.Fatalf("missing hash must block execution and clean up: %+v", ev)
		}
	}
}

func TestLateCreateReconciliation(t *testing.T) {
	stub := passingStub()
	stub.createErr = context.DeadlineExceeded
	calls := 0
	stub.getFn = func(ctx context.Context, workspace, name string) (*types.Sandbox, error) {
		calls++
		switch calls {
		case 1:
			return nil, errors.New("gateway unavailable")
		case 2:
			return nil, errNotFound
		}
		if stub.deleted {
			return nil, errNotFound
		}
		return &types.Sandbox{Name: name, ID: "sbx-0123456789abcdef", Labels: stub.createLabels}, nil
	}
	ev := runHarness(t, stub)
	if ev.Overall != "fail" || !stub.deleted || ev.Exec != nil || ev.Delete == nil || !ev.Delete.AbsenceConfirmed {
		t.Fatalf("late create was not cleaned up: %+v", ev)
	}
}

func TestCleanupRefusesReplacement(t *testing.T) {
	for _, change := range []string{"id", "marker"} {
		t.Run(change, func(t *testing.T) {
			stub := passingStub()
			deletes := 0
			stub.deleteFn = func(context.Context, string, string) (*types.DeletionResult, error) {
				deletes++
				return nil, context.DeadlineExceeded
			}
			stub.getFn = func(ctx context.Context, workspace, name string) (*types.Sandbox, error) {
				current := &types.Sandbox{Name: name, ID: "sbx-0123456789abcdef", Labels: stub.createLabels}
				if deletes > 0 {
					if change == "id" {
						current.ID = "replacement"
					} else {
						current.Labels = nil
					}
				}
				return current, nil
			}
			ev := runHarness(t, stub)
			if deletes != 1 || checkMap(ev)["cleanup"].Status != "fail" {
				t.Fatalf("deletes=%d checks=%+v", deletes, ev.Checks)
			}
		})
	}
}

func TestPrivateGatewayDiagnostics(t *testing.T) {
	for _, stage := range []string{"create", "wait", "policy", "exec", "delete", "file"} {
		t.Run(stage, func(t *testing.T) {
			s := passingStub()
			cfg := fastConfig()
			private := "private-canary"
			err := &types.StatusError{Code: types.ErrorInvalidArgument, Message: private}
			switch stage {
			case "create":
				s.createErr = err
			case "wait":
				s.waitErr = errors.New(private)
			case "policy":
				s.policies = []*types.PolicyStatusResult{failedPolicy(1)}
				s.policies[0].Revision.LoadError = private
			case "exec":
				s.execErr = map[string]error{"cat": err}
			case "delete":
				s.deleteFn = func(context.Context, string, string) (*types.DeletionResult, error) { return nil, err }
			case "file":
				cfg.PolicyFile = writePolicyFile(t, `{"version":1,"network_policies":{"private-canary":{"endpoints":[{"access":"invalid"}]}}}`)
			}
			ev := newHarness(cfg, s).Run(t.Context())
			payload, marshalErr := json.Marshal(ev)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			if ev.Overall != "fail" || strings.Contains(string(payload), private) {
				t.Fatalf("unsafe or missing failure: %+v", ev.Checks)
			}
		})
	}
}

func (s *stubGateway) ListMembers(workspace string) (*v1.Pager[*types.WorkspaceMember], error) {
	return v1.NewPager("", func(ctx context.Context, token string) (*v1.Page[*types.WorkspaceMember], error) {
		switch workspace {
		case "other-ws":
			return &v1.Page[*types.WorkspaceMember]{}, s.deniedErr
		case "tenant-ws":
			if token == "" {
				return &v1.Page[*types.WorkspaceMember]{NextPageToken: "next"}, nil
			}
			return &v1.Page[*types.WorkspaceMember]{Items: []*types.WorkspaceMember{{PrincipalSubject: "workspace-user", Role: s.memberRole}}}, nil
		default:
			return nil, errors.New("unexpected workspace")
		}
	}), nil
}

func TestWorkspaceAdmission(t *testing.T) {
	for name, setup := range map[string]func(*stubGateway){
		"custom platform role":    func(s *stubGateway) { s.user.Roles = []string{"platform-operators"}; s.deniedErr = nil },
		"auth only":               func(s *stubGateway) { s.user.Roles = nil; s.deniedErr = nil },
		"workspace administrator": func(s *stubGateway) { s.memberRole = types.WorkspaceRoleAdmin },
		"not a member":            func(s *stubGateway) { s.user.Subject = "unlisted" },
		"missing control":         func(s *stubGateway) { s.deniedErr = &types.StatusError{Code: types.ErrorNotFound} },
		"transport failure":       func(s *stubGateway) { s.deniedErr = context.DeadlineExceeded },
		"invalid credentials":     func(s *stubGateway) { s.deniedErr = &types.StatusError{Code: types.ErrorUnauthenticated} },
	} {
		t.Run(name, func(t *testing.T) {
			s := passingStub()
			setup(s)
			ev := runHarness(t, s)
			if ev.Overall != "fail" || s.createLabels != nil || ev.Caller.NonAdminVerified {
				t.Fatalf("admission passed: %+v", ev)
			}
		})
	}
	if !runHarness(t, passingStub()).Caller.NonAdminVerified {
		t.Fatal("missing positive evidence")
	}
}

func TestRequireDistinctControlWorkspace(t *testing.T) {
	clearConnectionEnv(t)
	for _, other := range []string{"", "ws"} {
		_, err := parseFlags([]string{"--endpoint", "gw:443", "--workspace", "ws", "--denied-workspace", other, "--token-file", writeTempFile(t, "token", []byte("token")), "--ca-cert", writeTempFile(t, "ca", []byte("ca"))})
		if err == nil || !strings.Contains(err.Error(), "--denied-workspace") {
			t.Fatalf("invalid control accepted: %v", err)
		}
	}
}

func TestCompletedBeforeReady(t *testing.T) {
	s := passingStub()
	s.waitPhase = types.SandboxCompleted
	ev := runHarness(t, s)
	if ev.Overall != "fail" || checkMap(ev)["create"].Status != "fail" || ev.Exec != nil || ev.Policy != nil || !s.deleted || ev.Sandbox.Phase != string(types.SandboxCompleted) {
		t.Fatalf("unexpected result %+v", ev)
	}
}
