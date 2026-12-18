// Evidence schema written by the feasibility harness. All fields are safe to
// share: no tokens, no policy contents (only the gateway-reported hash), no
// command output beyond fixed strings and uname.
package main

import "time"

const evidenceSchema = "evalhub.openshell-feasibility.evidence/v1"
const harnessVersion = "0.1.0"
const sdkVersion = "v0.1.12"
const requestIDMode = "local correlation UUIDs only. High-level sdk-go v0.1.12 calls leave request_id unset. Request-ID qualification remains blocked."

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
	AppearsAdmin     bool     `json:"appears_admin"`
	WorkspaceRole    string   `json:"workspace_role,omitempty"`
	DeniedWorkspace  string   `json:"denied_workspace,omitempty"`
	NonAdminVerified bool     `json:"non_admin_verified"`
}

type sandboxEvidence struct {
	Name                 string    `json:"name"`
	ID                   string    `json:"id"`
	Image                string    `json:"image"`
	Phase                string    `json:"phase"`
	CreatedAt            time.Time `json:"created_at"`
	CurrentPolicyVersion uint32    `json:"current_policy_version"`
}

type policyEvidence struct {
	ActiveVersion    uint32            `json:"active_version"`
	RevisionVersion  uint32            `json:"revision_version"`
	RevisionStatus   string            `json:"revision_status"`
	PolicyHash       string            `json:"policy_hash"`
	PolicyFile       string            `json:"policy_file,omitempty"` // path only, never contents
	PolicyFileSHA256 string            `json:"policy_file_sha256,omitempty"`
	Provenance       map[string]string `json:"provenance,omitempty"`
}

type execEvidence struct {
	JSONEchoOK  bool   `json:"json_echo_ok"`
	StdoutBytes int    `json:"stdout_bytes"`
	ExitCode    int    `json:"exit_code"`
	NodeKernel  string `json:"node_kernel"`
	BoundBytes  int    `json:"bound_bytes"`
	BoundMode   string `json:"bound_mode"` // "post-hoc; pod-side command is cat of a bounded stdin"
}

type deleteEvidence struct {
	Outcome          string `json:"outcome"`
	SandboxID        string `json:"sandbox_id"`
	AbsenceConfirmed bool   `json:"absence_confirmed"`
	AbsenceWaitMS    int64  `json:"absence_wait_ms"`
}

type storageEvidence struct {
	KubeContext string   `json:"kube_context,omitempty"`
	Status      string   `json:"status"` // pass, fail, skipped
	Note        string   `json:"note,omitempty"`
	Namespace   string   `json:"namespace,omitempty"`
	PVCsChecked int      `json:"pvcs_checked"`
	Offending   []string `json:"offending,omitempty"`
}

type requestIDEvidence struct {
	Create   string `json:"create"`
	Exec     string `json:"exec"`
	Distinct bool   `json:"distinct"`
	Mode     string `json:"mode"`
}

type evidence struct {
	Schema         string            `json:"schema"`
	HarnessVersion string            `json:"harness_version"`
	Workspace      string            `json:"workspace"`
	Transport      string            `json:"transport"` // "tls" (default) or "plaintext" (development gateways only)
	Auth           string            `json:"auth"`      // "token-file" or "none" (development gateways only)
	StartedAt      time.Time         `json:"started_at"`
	CompletedAt    time.Time         `json:"completed_at"`
	Checks         []checkResult     `json:"checks"`
	Gateway        *gatewayEvidence  `json:"gateway,omitempty"`
	Caller         *callerEvidence   `json:"caller,omitempty"`
	Sandbox        *sandboxEvidence  `json:"sandbox,omitempty"`
	Policy         *policyEvidence   `json:"policy,omitempty"`
	Exec           *execEvidence     `json:"exec,omitempty"`
	Delete         *deleteEvidence   `json:"delete,omitempty"`
	Cleanup        *deleteEvidence   `json:"cleanup,omitempty"`
	Storage        *storageEvidence  `json:"storage,omitempty"`
	RequestIDs     requestIDEvidence `json:"request_ids"`
	Overall        string            `json:"overall"` // pass, fail
}
