# OpenShift cluster validation runbook

Qualification of the Phase 1 sandboxed agent evaluation deliverables
(RHAI-152030/152031/152032) against the **target RHOAI 3.7 OpenShift
installation** — the only environment whose results count as evidence for the
Developer Preview gates (RHAI-151961 epic). This is an administrator
coordinated exercise, not a solo engineering task.

Everything here depends on: eval-hub `main` at or after PR #1438 (the Go
reference benchmarks under `cmd/reference_agent`, merge commit `ecff72d9`;
the earlier Python approach in PR #1425 was closed unmerged and its branch
is not qualification evidence), merged k8s-tests PR #36, an isolated test
installation (dedicated RHOAI 3.7 + OpenShell, non-Kueue), one live Tenant
project, and a dedicated sandbox namespace (`openshell-sandboxes`) shared
with nothing else. Kind remains a development inner loop (see the Kind
runbook in this directory); it proves nothing here.

## Roles and preconditions

| Role | Responsibility |
| --- | --- |
| Platform/cluster admin | Installation checks, namespace + guardrail preparation, ANP/EgressFirewall backstop, storage/SCC/PSA verification, RBAC for the launcher namespace |
| OpenShift AI admin | Workspace binding for one test project, gateway onboarding, policy documents (model-only, model-and-lookup) installed + bound to revisions |
| EvalHub engineer | The feasibility harness run, the benchmark runs, the runbook execution, evidence collection |
| Test project owner (test tenant) | Project members approve the evaluation; callback URL binding onboarded |

Preconditions to record before touching anything: OpenShift release,
OVN-Kubernetes network type, OpenShell gateway + chart version (expect 0.1.12),
Agent Sandbox controller version, node kernel (seccomp user-notify + Landlock),
sandbox namespace SCC/quota/LimitRange/storage class, SCC/PSA findings,
whether `AdminNetworkPolicy` / `EgressFirewall` are served
(`oc api-resources | grep -iE 'adminnetworkpolicy|egressfirewall'`), Kueue on/off
(the preview requires **off**).

## A. Installation qualification (admin-led)

1. Dedicated sandbox namespace exists with the `evalhub.io/sandbox-namespace:
   "true"` label (`docs/manifests/network-restriction/00-sandbox-namespace.yaml`
   shows the shape; the operator/platform team owns it in practice).
2. Gateway healthy: `/healthz` and `/readyz` 200, reported version v0.1.12
   (`oc port-forward` like the Kind harness, or through the Route); drivers and
   extensions recorded; gateway namespace is `openshell`; sandbox namespace is
   NOT the gateway release namespace (or it is — record which).
3. Sandbox namespace guardrails verified: SCC assignment for the supervisor and
   workload pods, ResourceQuota/LimitRange, default StorageClass with working
   dynamic provisioning, PSA level (baseline+; restricted where the release
   supports it), namespace-UID record (not just a label).
4. Kernel: seccomp user-notification filter installs and Landlock is usable on
   the target nodes (check with the platform team; an unrecorded assumption
   here invalidates everything downstream).
5. Storage: an approved disposable StorageClass exists; PVC reclamation
   verified end-to-end by the B phase deleting a sandbox and its PVC.

## B. RHAI-152030 — Go feasibility harness (target)

Prerequisites: TLS endpoint of the gateway (Route or in-cluster service), the
gateway CA bundle, and the projected token of a **non-admin workspace member**
(file-projected, e.g. via the launcher's service-account mount — never a token
copied into chat or commits).

```sh
go build -o bin/openshell-feasibility ./tests/feasibility/openshell
bin/openshell-feasibility --dry-run
bin/openshell-feasibility \
  --endpoint https://<gateway-route-or-service>:443 \
  --workspace <test-workspace> \
  --ca-cert /etc/openshell/gateway-ca.pem \
  --token-file /run/secrets/openshell/workspace-member-token \
  --image <approved-reference-agent-image-digest> \
  --sandbox-namespace openshell-sandboxes \
  --evidence bin/feasibility/target-$(date +%Y%m%d).json
```

Expected evidence (all must pass): `gateway.healthy`, non-admin `caller.roles`,
sandbox create with policy `Loaded` and `active_version == revision_version`,
bounded JSON exec with exact nonce echo, `delete.absence_confirmed: true`,
storage `pass` (sandbox PVC absent), `node_kernel` recorded. Store the JSON in
the engagement evidence store.

Failure triage: see the harness README ("Known limitations"); a failed policy
check means no execution may proceed. Never re-run with `--no-auth` on the
target.

## C. RHAI-152032 — reference benchmarks on the target

The benchmarks are the Go command `cmd/reference_agent`, merged in eval-hub
PR #1438 and packaged as `/app/reference-agent` in the shared EvalHub
image. Both run the same three inventory tasks against the fixed
`reference-model` alias; they differ only in the lookup transport. Follow
`cmd/reference_agent/README.md` ("Live evidence") exactly.

1. Admin pins the **published EvalHub image by registry digest** in the
   project binding (never `latest`, never a development build). Confirm the
   pinned image contains `/app/reference-agent` and record the digest.
2. Admin binds the fixed `reference-model` alias to the same approved model
   revision for both benchmarks and records the project's approved
   destinations: the model endpoint (in-cluster serving service or CIDR)
   and, for `agent-remote-lookup` only, the approved lookup endpoint.
3. Deploy the lookup service for `agent-remote-lookup` as the same binary —
   `/app/reference-agent serve` — reachable only from the sandbox namespace
   at the approved endpoint, with TLS terminated at that endpoint and
   access restricted to the test network. It serves only the synthetic
   fixture at `GET /lookup/{key}`. For `agent-local-lookup` the fixture is
   compiled into the binary and no lookup URL may be set.
4. Each run is one fresh sandbox. The trusted launcher must set OpenShell's
   `SandboxSpec.Command` to `[]string{"sleep", "infinity"}` at creation,
   wait for readiness, **verify the active policy before executing**
   (`model-only` for `agent-local-lookup`, `model-and-lookup` for
   `agent-remote-lookup`), then exec `/app/reference-agent` once with one
   JSON object on stdin, e.g. `{"benchmark_id":"agent-local-lookup"}`, and
   close stdin. The agent reads `REFERENCE_AGENT_MODEL_URL` (HTTPS, or HTTP
   on loopback only) and `REFERENCE_AGENT_LOOKUP_URL` from the trusted
   environment; the job carries no endpoint overrides, and the agent
   ignores proxy variables and refuses redirects.
   **Blocker to check before any live run:** EvalHub's production provider
   loader does not retain or enforce `sandbox.policy_ref`, so policy
   verification currently depends entirely on the launcher. Do not run
   either benchmark until the launcher demonstrably checks the active
   policy hash and version in the fresh sandbox.
5. Expected: exit 0 with one `evalhub.reference-agent.result/v1` document
   (at most 16 KiB) — `accuracy` and `overall_score` are the fraction
   correct, `tool_use_rate` the fraction that attempted lookup, and tool
   records carry only task number, name and success (digested arguments,
   never keys or answers). **A valid low score is a completed evaluation;
   failed execution is not.** Exit 3 = invalid job or binding; exit 4 =
   failed inference, invalid model output, repeated call or lookup outage;
   exit 5 = output or lookup-service failure. Record failed inference
   separately from low scores.
6. Submit `agent-local-lookup` through the pilot path (sidecar/launcher as
   wired by the pilot) with the approved model. Then submit
   `agent-remote-lookup` with the same model and the lookup service from
   step 3 running. Verify the sandbox reaches the lookup service under
   `model-and-lookup`, and verify the `model-only` run cannot reach it.
7. Cancellation: cancel during execution; confirm the remote work stops,
   the sandbox is deleted, and the PVC is reclaimed before the slot is
   released.
8. Catalog wiring (only if the target runs the pilot through the API): the
   test-only provider `cmd/reference_agent/testdata/providers/
   reference-agent.yaml` registers the two benchmarks with their distinct
   `sandbox.policy_ref` values. Re-confirm registration here with
   `--configdir`; it is deliberately not in the shipped catalog.

Evidence to record per run: approved model revision, published image
digest, sandbox ID, benchmark, active policy hash and version,
`accuracy`/`overall_score`, `tool_use_rate`, metrics and redacted tool
records. Confirm the sandbox and its PVC are gone between runs.

## D. RHAI-152031 — network restrictions (target)

Execute `docs/runbooks/network-restriction-verification.md` in order. This
file does not duplicate it; the essential sequence is: baseline capture →
namespace floor → probe allow/deny from workload and supervisor probes → the
RHAI-151053 decision (corrected behavior vs `AdminNetworkPolicy`/`EgressFirewall`
backstop vs blocked) → supervisor identification and policy-hash cross-check →
cleanup → 23-row evidence checklist filled and attached.

The RHAI-151053 outcome must be one of: (a) mitigated by verified corrected
behavior; (b) mitigated by a verified backstop (incl. the floor-removed
decisive test); (c) blocked — pilot stays disabled on this installation.

## E. Decision record

Collect artifacts: installation qualification notes, the feasibility evidence
JSON, benchmark run outputs (scores + tool-call digests), the network
verification checklist, cancellation/deletion proof, and the image digest.
Then record the RHOAI 3.7 Developer Preview decision per the gate matrix in the
pilot design: pass (enable for one project) or explicitly blocked (keep the
feature internal). Simulated or Kind results are not acceptable inputs to this
decision.

## F. Rollback and abort criteria

Abort (and keep the feature disabled) on any of: gateway/driver failure, SCC
violation, policy mismatch for a live run, unexpected admin role for the test
identity, missing PVC reclamation, either probe deny failing, or the backstop
failing the floor-removed test. Rollback = the runbook's rollback section +
binding disabled + credentials revoked + PVCs verified reclaimed. Escalate per
the pilot design's recovery chapter; never proceed past a failed gate with a
note to fix later.
