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
   and `status == Loaded`) with a nonempty hash. Before execution,
   `Config.GetSandbox` must report a sandbox policy with the same version
   and hash. A global override, mismatch or failed read blocks execution.
   Evidence includes the verified hash and provenance. Policy contents stay private.
4. **bounded JSON exec in/out** — a `cat` round trip of a ≤ 1024-byte JSON
   document with a random nonce (stdout must be valid JSON echoing the exact
   document, exit 0), plus `uname -srm` for the node kernel. Each command
   streams stdout and stderr with separate 4096-byte limits. Exceeding either
   limit cancels the stream and fails the check.
5. **delete + absence/storage check** — deletes the sandbox, polls `Get`
   until the gateway reports not-found and confirms workspace access.
   With `--sandbox-namespace`, it compares PVCs before creation and after
   deletion and fails on any new PVC named after the sandbox or its ID.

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
  --sandbox-namespace openshell-sandboxes \
  --evidence bin/feasibility/evidence.json
```

Before qualification, ask the administrator to confirm that the control
workspace exists and that the caller has no membership there. Set
`--denied-workspace` or `OPENSHELL_DENIED_WORKSPACE` to its name. A successful
read, a missing resource error, or a transport failure blocks creation.
This checks effective permissions even when the gateway uses custom role
names. Development runs with `--no-auth` skip this check by default. Runs
with the check disabled record `non_admin_verified: false` and cannot serve
as qualification evidence.

Flags and corresponding environment variables include `--endpoint`/`OPENSHELL_ENDPOINT`,
`--workspace`/`OPENSHELL_WORKSPACE`, `--ca-cert`/`OPENSHELL_CA_CERT` (TLS
verification is never disabled), `--token-file`/`OPENSHELL_TOKEN_FILE`,
`--image`/`FEASIBILITY_IMAGE`, `--sandbox-name`, `--policy-file` (optional
native policy document JSON/YAML attached at creation; only its SHA-256 is
recorded), `--sandbox-namespace`/`OPENSHELL_SANDBOX_NAMESPACE` (enables the
PVC check), `--kubectl`, `--timeout`, `--policy-timeout`, `--ready-timeout`,
`--poll-interval`, `--require-non-admin`, `--evidence`, `--dry-run`.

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
kubectl port-forward -n openshell statefulset/openshell 8080:8080
go run ./tests/feasibility/openshell \
  --endpoint http://127.0.0.1:8080 --workspace default --no-auth \
  --image <reference-agent-image-or-ubi> --sandbox-namespace openshell --dry-run
```

Kind runs are development evidence only; RHAI-151053 and everything requiring
OVN-Kubernetes/SCC/PSA remain unverifiable there.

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
  "policy": {"active_version": 1, "revision_version": 1, "revision_status": "Loaded", "policy_hash": "sha256:…", "policy_file_sha256": "…"},
  "exec": {"json_echo_ok": true, "stdout_bytes": 109, "exit_code": 0, "node_kernel": "Linux 5.14.0-… x86_64", "bound_bytes": 4096, "bound_mode": "streaming; independent stdout and stderr byte limits"},
  "delete": {"outcome": "completed", "sandbox_id": "…", "absence_confirmed": true, "absence_wait_ms": 1200},
  "storage": {"status": "pass", "namespace": "openshell-sandboxes", "pvcs_checked": 3},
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

SIGINT and SIGTERM cancel the run and allow bounded cleanup to finish.
OpenShell can return `NotFound` after a caller loses workspace access.
If the follow-up workspace read fails, keep the name reserved and have
an administrator verify cleanup independently.

## Known limitations

- **Storage check needs kubectl** and a namespace name; without them it is
  recorded as `skipped` (it fails the run if the PVC listing breaks midway
  or orphaned PVCs are found).
- **Admission gates are not proven here** — Kueue, SCC, PSA, quota: runbook
  territory, see `docs/runbooks/network-restriction-verification.md` and the
  pilot design.

`--dry-run` prints the plan and contacts nothing. `--no-auth` exists only for
development gateways (recorded as `auth: none`); never use it for
qualification. TLS verification cannot be disabled by this tool.

The harness rejects duplicate policy keys and unknown schema fields. It
accepts native scalar globs and `any` lists, nested MCP parameters and
`max_body_bytes` in the appropriate `json_rpc` or `mcp` section. It records
gateway error codes and local check diagnostics. Raw gateway errors and
policy load messages stay out of both stderr and the evidence file.

The evidence file is written mode `0600` and contains no tokens, no policy
contents and no Kubernetes credentials.
