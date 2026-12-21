package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"

	"github.com/eval-hub/eval-hub/internal/openshellpolicy"
)

type config struct {
	Endpoint      string
	Workspace     string
	CACert        string
	TokenFile     string
	Image         string
	Benchmark     string
	ModelURL      string
	LookupURL     string
	SandboxName   string
	PolicyFile    string
	Timeout       time.Duration
	PolicyTimeout time.Duration
	PollInterval  time.Duration
	ReadyTimeout  time.Duration
	ExecTimeout   time.Duration
	Transport     string // "tls" (default) or "plaintext" (development gateways only)
	NoAuth        bool
	AllowNoPolicy bool // development only; the run is marked non-qualifying
}

func defaultConfig() config {
	return config{
		Timeout:       11 * time.Minute,
		PolicyTimeout: 2 * time.Minute,
		PollInterval:  2 * time.Second,
		ReadyTimeout:  3 * time.Minute,
		ExecTimeout:   330 * time.Second,
	}
}

// Only launcher-authored diagnostics may include text in shared evidence.
type checkError string

func (e checkError) Error() string { return string(e) }

func failureDetail(err error) string {
	if local, ok := errors.AsType[checkError](err); ok {
		return string(local)
	}
	if local, ok := errors.AsType[openshellpolicy.Error](err); ok {
		return string(local)
	}
	if status, ok := errors.AsType[*types.StatusError](err); ok {
		return status.Code.String()
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline exceeded"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	default:
		return "operation failed"
	}
}

// endpointAllowed gates the model and lookup URLs: HTTPS always, HTTP only
// to loopback. The reference agent enforces the same contract.
func endpointAllowed(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())
}

const runIDLabel = "evalhub.io/launcher-run-id"
const agentBinary = "/app/reference-agent"

type launcher struct {
	cfg config
	gw  gatewayClient
}

func newLauncher(cfg config, gw gatewayClient) *launcher {
	return &launcher{cfg: cfg, gw: gw}
}

type runState struct {
	evidence    evidence
	cfg         config
	sandboxName string
	createID    string
	created     bool
	deleted     bool
}

func shortSandboxName() string {
	id := uuid.NewString()
	return "launch-" + strings.ReplaceAll(id[:8], "-", "")
}

// imagePinned reports whether the image reference carries a sha256 digest.
func imagePinned(image string) bool {
	return strings.Contains(image, "@sha256:")
}

func (l *launcher) record(name string, start time.Time, err error, detail string) checkResult {
	result := checkResult{Name: name, DurationMS: time.Since(start).Milliseconds(), Detail: detail}
	if err == nil {
		result.Status = "pass"
		return result
	}
	result.Status = "fail"
	if result.Detail == "" {
		result.Detail = failureDetail(err)
	} else {
		result.Detail += ": " + failureDetail(err)
	}
	return result
}

func (l *launcher) skip(name, reason string) checkResult {
	return checkResult{Name: name, Status: "skipped", Detail: reason}
}

func overallStatus(checks []checkResult) string {
	for _, c := range checks {
		if c.Status == "fail" {
			return "fail"
		}
	}
	return "pass"
}

// Run executes the ordered qualification stages and returns the evidence
// document. Cleanup requires proof of this run's ownership.
func (l *launcher) Run(ctx context.Context) evidence {
	createID := uuid.NewString()
	transport := l.cfg.Transport
	if transport == "" {
		transport = "tls"
	}
	auth := "token-file"
	if l.cfg.NoAuth {
		auth = "none"
	}
	st := &runState{
		cfg:      l.cfg,
		createID: createID,
		evidence: evidence{
			Schema:          evidenceSchema,
			LauncherVersion: launcherVersion,
			Workspace:       l.cfg.Workspace,
			Benchmark:       l.cfg.Benchmark,
			Transport:       transport,
			Auth:            auth,
			StartedAt:       time.Now().UTC(),
			RequestIDs:      requestIDEvidence{Create: createID, Mode: requestIDMode},
			NonQualifying:   l.cfg.PolicyFile == "",
		},
	}
	st.sandboxName = l.cfg.SandboxName
	if st.sandboxName == "" {
		st.sandboxName = shortSandboxName()
	}

	l.stageVersions(ctx, st)
	if checkFailed(st.evidence.Checks, "versions") {
		st.evidence.Checks = append(st.evidence.Checks,
			l.skip("create", "versions check failed"), l.skip("policy", "versions check failed"),
			l.skip("exec", "versions check failed"), l.skip("delete", "no sandbox created"))
	} else {
		l.stageCreate(ctx, st)
		ready := st.created && !checkFailed(st.evidence.Checks, "create")
		policyOK := false
		if ready {
			policyOK = l.stagePolicy(ctx, st)
		} else {
			st.evidence.Checks = append(st.evidence.Checks, l.skip("policy", "sandbox readiness was not confirmed"))
		}
		if policyOK {
			l.stageExec(ctx, st)
		} else {
			st.evidence.Checks = append(st.evidence.Checks, l.skip("exec", "policy verification did not pass; execution not attempted"))
		}
		if st.created {
			st.evidence.Delete = l.stageDelete(st, "delete")
			if !st.deleted {
				st.evidence.Cleanup = l.stageDelete(st, "cleanup")
			}
		} else {
			st.evidence.Checks = append(st.evidence.Checks, l.skip("delete", "no verified sandbox identity"))
		}
	}

	if err := ctx.Err(); err != nil {
		st.evidence.Checks = append(st.evidence.Checks, l.record("run", st.evidence.StartedAt, err, ""))
	}
	st.evidence.CompletedAt = time.Now().UTC()
	st.evidence.Overall = overallStatus(st.evidence.Checks)
	return st.evidence
}

func driverStrings(drivers []types.ComputeDriverInfo) []string {
	names := make([]string, 0, len(drivers))
	for _, d := range drivers {
		name := d.Name
		if name == "" {
			name = d.DriverName
		}
		version := d.DriverVersion
		if version == "" {
			version = "unknown"
		}
		names = append(names, name+":"+version)
	}
	return names
}

func extensionStrings(extensions []types.ExtensionInfo) []string {
	names := make([]string, 0, len(extensions))
	for _, ext := range extensions {
		name := ext.ConfiguredName
		if name == "" {
			name = ext.ImplementationName
		}
		version := ext.ImplementationVersion
		if version == "" {
			version = "unknown"
		}
		names = append(names, fmt.Sprintf("%s/%s:%s", ext.Kind, name, version))
	}
	return names
}

func sandboxPhaseString(phase types.SandboxPhase) string {
	if phase == "" {
		return "Unknown"
	}
	return string(phase)
}

func policyStatusString(status types.PolicyLoadStatus) string {
	return status.String()
}

func checkFailed(checks []checkResult, name string) bool {
	for _, c := range checks {
		if c.Name == name && c.Status == "fail" {
			return true
		}
	}
	return false
}
