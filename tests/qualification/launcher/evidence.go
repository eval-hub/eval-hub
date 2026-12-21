// Evidence schema written by the reference-agent launcher. All fields are
// safe to share: no tokens, no policy contents (only the gateway-reported
// hash), no command output beyond fixed strings, uname and the agent's own
// bounded result document (which carries metrics and digested tool records
// only — never task keys, expected answers or raw model output).
package main

import "time"

const evidenceSchema = "evalhub.reference-agent.launcher-evidence/v1"
const launcherVersion = "0.1.0"
const sdkVersion = "v0.1.12"
const requestIDMode = "local correlation UUID only. High-level sdk-go v0.1.12 calls leave request_id unset. Request-ID qualification remains blocked."

const (
	benchmarkLocal  = "agent-local-lookup"
	benchmarkRemote = "agent-remote-lookup"
)

type checkResult struct {
	Name       string `json:"name"`
	Status     string `json:"status"` // pass, fail, skipped
	DurationMS int64  `json:"duration_ms"`
	Detail     string `json:"detail,omitempty"`
}

type gatewayEvidence struct {
	Endpoint       string   `json:"endpoint"`
	Healthy        bool     `json:"healthy"`
	HealthVersion  string   `json:"health_version"`
	ServiceStatus  string   `json:"service_status"`
	GatewayVersion string   `json:"gateway_version"`
	ComputeDrivers []string `json:"compute_drivers"`
	Extensions     []string `json:"extensions"`
	SDKVersion     string   `json:"sdk_version"`
}

type callerEvidence struct {
	Subject          string   `json:"subject"`
	Roles            []string `json:"roles"`
	IdentityProvider string   `json:"identity_provider"`
}

type sandboxEvidence struct {
	Name                 string    `json:"name"`
	ID                   string    `json:"id"`
	Image                string    `json:"image"`
	ImagePinned          bool      `json:"image_pinned"`
	Phase                string    `json:"phase"`
	CreatedAt            time.Time `json:"created_at"`
	CurrentPolicyVersion uint32    `json:"current_policy_version"`
}

type policyEvidence struct {
	ActiveVersion     uint32            `json:"active_version"`
	RevisionVersion   uint32            `json:"revision_version"`
	RevisionStatus    string            `json:"revision_status"`
	PolicyHash        string            `json:"policy_hash"`
	PolicyFile        string            `json:"policy_file,omitempty"` // path only, never contents
	PolicyFileSHA256  string            `json:"policy_file_sha256,omitempty"`
	Provenance        map[string]string `json:"provenance,omitempty"`
	ReverifiedPostRun bool              `json:"reverified_post_run"`
}

type toolCallEvidence struct {
	Task int    `json:"task"`
	Name string `json:"name"`
	OK   bool   `json:"ok"`
}

// resultEvidence is the validated subset of the agent's bounded result
// document. Raw stdout is never copied into the evidence.
type resultEvidence struct {
	SchemaValid          bool               `json:"schema_valid"`
	Schema               string             `json:"schema"`
	BenchmarkID          string             `json:"benchmark_id"`
	NumExamplesEvaluated int                `json:"num_examples_evaluated"`
	OverallScore         float64            `json:"overall_score"`
	Accuracy             float64            `json:"accuracy"`
	ToolUseRate          float64            `json:"tool_use_rate"`
	ToolCalls            []toolCallEvidence `json:"tool_calls"`
	ExitCode             int                `json:"exit_code"`
	StdoutBytes          int                `json:"stdout_bytes"`
	StderrBytes          int                `json:"stderr_bytes"`
}

type deleteEvidence struct {
	Outcome          string `json:"outcome"`
	SandboxID        string `json:"sandbox_id"`
	AbsenceConfirmed bool   `json:"absence_confirmed"`
	AbsenceWaitMS    int64  `json:"absence_wait_ms"`
}

type requestIDEvidence struct {
	Create string `json:"create"`
	Mode   string `json:"mode"`
}

type evidence struct {
	Schema          string            `json:"schema"`
	LauncherVersion string            `json:"launcher_version"`
	Workspace       string            `json:"workspace"`
	Benchmark       string            `json:"benchmark"`
	Transport       string            `json:"transport"` // "tls" (default) or "plaintext" (development gateways only)
	Auth            string            `json:"auth"`      // "token-file" or "none" (development gateways only)
	StartedAt       time.Time         `json:"started_at"`
	CompletedAt     time.Time         `json:"completed_at"`
	Checks          []checkResult     `json:"checks"`
	Gateway         *gatewayEvidence  `json:"gateway,omitempty"`
	Caller          *callerEvidence   `json:"caller,omitempty"`
	Sandbox         *sandboxEvidence  `json:"sandbox,omitempty"`
	Policy          *policyEvidence   `json:"policy,omitempty"`
	Result          *resultEvidence   `json:"result,omitempty"`
	Delete          *deleteEvidence   `json:"delete,omitempty"`
	Cleanup         *deleteEvidence   `json:"cleanup,omitempty"`
	RequestIDs      requestIDEvidence `json:"request_ids"`
	NonQualifying   bool              `json:"non_qualifying,omitempty"`
	Overall         string            `json:"overall"` // pass, fail
}
