# OpenShell feasibility harness

Go harness that proves the pinned OpenShell execution path on the target
installation before any agent evaluation is admitted ([RHAI-152030](https://redhat.atlassian.net/browse/RHAI-152030)):

1. **versions** — gateway health and version, compute drivers, extensions, and
   the caller's identity (subject, roles, identity provider). The run fails
   unless the gateway is healthy. For authenticated runs the default
   `--require-non-admin` check verifies the caller holds the `User` role in
   the target workspace and receives `PermissionDenied` when listing members
   in a second workspace. The harness discards other members' identities.
2. **create** — an *idle* sandbox (`sleep infinity`, never agent code) is
   created with the configured workload image, and the harness waits for
   `Ready`.
3. **policy-active verification** — polls `Policy.GetStatus` until the active
   revision equals the loaded revision (`active_version == revision_version >= 1`
   and `status == Loaded`) with a nonempty hash. Before and after the probes,
   `Config.GetSandbox` must report a sandbox policy with that version and hash.
   A global override, mismatch or failed read fails the run. Evidence includes
   the hash and provenance only when both reads confirm the revision.
4. **bounded JSON exec in/out** — a `cat` round trip of a ≤ 1024-byte JSON
   document with a random nonce (stdout must be valid JSON echoing the exact
   document, exit 0), plus `uname -srm` for the node kernel. Each command
   streams stdout and stderr with separate 4096-byte limits. Exceeding either
   limit cancels the stream and fails the check.
5. **delete + absence/storage check** — deletes the sandbox, polls `Get`
   and confirms absence in the authorized workspace sandbox list.
   With `--sandbox-namespace` and `--kube-context`, it checks live placement and
   compares PVCs before creation and after confirmed deletion. New PVC names
   containing the sandbox name or ID fail the check.

**Qualification blocker for RHAI-152030.** The generated v0.1.12 bindings
expose `request_id` on both `CreateSandboxRequest` and `ExecSandboxRequest`.
The high-level SDK methods used here leave both fields empty. The harness
uses the two local UUIDs for the sandbox ownership label and the JSON echo
nonce. Even with `overall: pass` and `request_ids.distinct: true`, keep
qualification blocked until separate evidence shows distinct IDs on the
outgoing create and execution requests.

**Kind is a development inner loop, not the evidence source** — see
`k8s-tests`' OpenShell notes. SCC/PSA, OVN-Kubernetes `AdminNetworkPolicy` /
`EgressFirewall` (RHAI-151053) and RHCOS kernel behaviour cannot be exercised
there.

## Pins

- OpenShell Go SDK `github.com/ai-openshell/sdk-go` **v0.1.12** (matches the
  gateway chart v0.1.12 pin). No other version.
- `go` 1.27+ (repository toolchain).

## Build and test

```sh
go test ./tests/feasibility/...   # unit tests (stubbed gateway; no cluster)
go build -o bin/openshell-feasibility ./tests/feasibility/openshell
```

The unit tests stub the gateway interface end to end (policy pending→loaded,
policy failure, exec bounds, deletion absence, PVC attribution, admission
failures). They run in `make test`.

## Usage

```sh
bin/openshell-feasibility \
  --endpoint openshell-gateway.openshell.svc:443 \
  --workspace tenant-ws --denied-workspace control-ws \
  --ca-cert /etc/openshell/gateway-ca.pem \
  --token-file /var/run/secrets/openshell/workspace-member-token \
  --image quay.io/evalhub/reference-agent@sha256:… \
  --sandbox-namespace openshell-sandboxes --kube-context pilot \
  --evidence bin/feasibility/evidence.json
```

Before qualification, ask the administrator to confirm that the control
workspace exists and that the caller has no membership there. Set
`--denied-workspace` or `OPENSHELL_DENIED_WORKSPACE` to its name. A successful
read, a missing resource error, or a transport failure blocks creation.
This checks effective permissions even when the gateway uses custom role
names. The `appears_admin` name heuristic is informational.
Development runs with `--no-auth` skip this check by default. Runs
with the check disabled record `non_admin_verified: false` and cannot serve
as qualification evidence.

Flags and corresponding environment variables include `--endpoint`/`OPENSHELL_ENDPOINT`,
`--workspace`/`OPENSHELL_WORKSPACE`, `--ca-cert`/`OPENSHELL_CA_CERT` (TLS
verification is never disabled), `--token-file`/`OPENSHELL_TOKEN_FILE`,
`--image`/`FEASIBILITY_IMAGE`, `--sandbox-name`, `--policy-file` (optional
native JSON or YAML policy attached at creation, with its path and SHA-256
recorded in evidence and its contents excluded),
`--sandbox-namespace`/`OPENSHELL_SANDBOX_NAMESPACE`, `--kube-context`, `--kubectl`,
`--timeout`, `--policy-timeout`, `--ready-timeout`, `--poll-interval`, `--require-non-admin`, `--evidence`, `--dry-run`.

`--endpoint` accepts `host:port` (TLS), `https://host:port` (TLS) or
`http://host:port` (plaintext, **development gateways only**). A plaintext
endpoint requires `--no-auth`, forbids `--ca-cert`, and is recorded as
`transport: plaintext`, `auth: none` in the evidence; qualification on the
target installation must use TLS. `--dry-run` prints the plan and contacts
nothing. `--no-auth` exists only for development gateways; TLS verification
cannot be disabled by this tool. On a Kind cluster (e.g. the one installed by
`k8s-tests openshell`), the gateway serves plaintext on the Service port
(default 8080) and is unauthenticated by default:

```sh
go run ./tests/feasibility/openshell \
  --endpoint http://127.0.0.1:8080 --workspace default --no-auth \
  --sandbox-namespace openshell --kube-context kind-kind --dry-run
```

For a live development run, use your Kind context in place of `kind-kind`.
Run `kubectl --context kind-kind port-forward -n openshell statefulset/openshell 8080:8080`
in another terminal and omit `--dry-run`.

## Storage check

Omit `--sandbox-namespace` and leave `OPENSHELL_SANDBOX_NAMESPACE` unset to
skip storage and run without kubectl. A configured namespace requires
`--kube-context` and enables the check even if kubectl is missing. A missing
binary or failed command fails the check.

Before running, compare the API server from `kubectl --context pilot cluster-info`
and the namespace with the gateway administrator's sandbox placement. Use that
context for the entire run. The harness uses it for both PVC snapshots and
requires a pod labelled `openshell.ai/sandbox-id` with the gateway's sandbox ID
before deletion. Grant list access to pods and PVCs in that namespace. Keep the
reclamation check in [RHAI-152031](https://redhat.atlassian.net/browse/RHAI-152031)
for resources whose names do not identify the sandbox. Confirm that the
workload, supervisor, PVCs and backing volumes are gone before reusing the slot.

## Evidence

`evalhub.openshell-feasibility.evidence/v1`:

```jsonc
{
  "schema": "evalhub.openshell-feasibility.evidence/v1",
  "harness_version": "0.1.0",
  "workspace": "…",
  "transport": "tls", "auth": "token-file",
  "started_at": "…", "completed_at": "…",
  "request_ids": {"create": "…", "exec": "…", "distinct": true, "mode": "…"},
  "checks": [{"name": "versions", "status": "pass", "duration_ms": 12, "detail": "…"}],
  "gateway": {"healthy": true, "gateway_version": "v0.1.12", "compute_drivers": ["kubernetes:v0.1.12"], "extensions": ["…"], "sdk_version": "v0.1.12"},
  "caller": {"subject": "…", "roles": ["openshell-user"], "identity_provider": "oidc", "appears_admin": false, "workspace_role": "User", "denied_workspace": "control-ws", "non_admin_verified": true},
  "sandbox": {"name": "feas-…", "id": "…", "image": "…", "phase": "Ready", "current_policy_version": 1},
  "policy": {"active_version": 1, "revision_version": 1, "revision_status": "Loaded", "policy_hash": "sha256:…", "policy_file": "policy.yaml", "policy_file_sha256": "…"},
  "exec": {"json_echo_ok": true, "stdout_bytes": 109, "exit_code": 0, "node_kernel": "Linux 5.14.0-… x86_64", "bound_bytes": 4096, "bound_mode": "streaming; independent stdout and stderr byte limits"},
  "delete": {"outcome": "completed", "sandbox_id": "…", "absence_confirmed": true, "absence_wait_ms": 1200},
  "storage": {"status": "pass", "namespace": "openshell-sandboxes", "kube_context": "pilot", "pvcs_checked": 3},
  "overall": "pass"
}
```

Exit codes: `0` all checks pass (skipped checks don't fail the run), `1` a
check failed, `2` usage error. After an ambiguous create the harness polls for the run marker
until the readiness deadline. A failed `reconcile` check records the name and
run ID for manual investigation. Keep the reservation until absence is proven.
Before each delete, including a cleanup retry, the harness checks the current
sandbox ID and run marker. The pinned SDK deletes by name without an atomic
ID precondition. Reserve a unique name until cleanup completes and never
reuse it concurrently. A failed deletion or ownership check blocks qualification.

Cancellation or timeout fails the `run` check even if bounded cleanup succeeds.
A retry records its own `cleanup` result and absence wait time. The failed
`delete` check still blocks qualification. Storage stays unverified until
the final attempt confirms absence.

OpenShell can return `NotFound` after a caller loses workspace access. The
[workspace sandbox list](https://github.com/ai-openshell/OpenShell/blob/v0.1.12/crates/openshell-server/src/grpc/sandbox.rs#L1136-L1191)
checks authorization as part of the read. All pages must exclude the name
and ID. If absence remains unconfirmed, reserve the name until an authorized
administrator verifies cleanup.

## Known limitations

Record the supervisor and Agent Sandbox controller versions and confirm
shared mode separately on the target installation. Check Kueue, SCC, PSA,
quota and network isolation before admission. Repeat qualification if the
RHOAI versions tracked by [RHAI-60101](https://redhat.atlassian.net/browse/RHAI-60101)
differ from the pins above.

The harness rejects duplicate policy keys and unknown schema fields. It
accepts native scalar globs and `any` lists, nested MCP parameters and
`max_body_bytes` in the appropriate `json_rpc` or `mcp` section. It records
gateway error codes and local check diagnostics. Raw gateway errors and
policy load messages stay out of both stderr and the evidence file.

Choose an evidence path separate from the token, CA and policy files.
The evidence file is written mode `0600` and contains no tokens, no policy
contents and no Kubernetes credentials.
