# OpenShift cluster validation runbook

Qualification of the Phase 1 sandboxed agent evaluation deliverables
(RHAI-152030/152031/152032) against the **target RHOAI 3.7 OpenShift
installation** — the only environment whose results count as evidence for the
Developer Preview gates (RHAI-151961 epic). This is an administrator
coordinated exercise, not a solo engineering task.

Everything here depends on: merged eval-hub PR #1425, merged k8s-tests PR #36,
an isolated test installation (dedicated RHOAI 3.7 + OpenShell, non-Kueue), one
live Tenant project, and a dedicated sandbox namespace (`openshell-sandboxes`)
shared with nothing else. Kind remains a development inner loop (see the Kind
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

1. Admin pins the reference-agent image digest in the project binding
   (registry: the approved internal registry; never `latest`).
2. Project approved destinations recorded: model endpoint (in-cluster serving
   service or CIDR), lookup endpoint (for `agent-remote-lookup` only).
3. Submit `agent-local-lookup` through the pilot path (sidecar/launcher as
   wired by the pilot) as a live agent with the approved model. Expected: exit
   0, `accuracy: 1.0`, tool use present, and the scorer's deterministic outcome
   — **a valid low score is a completed evaluation; failed execution is not**.
4. Submit `agent-remote-lookup` with the same model; the approved lookup
   service answers. Verify the sandbox can reach it under `model-and-lookup`;
   verify the model-only run cannot.
5. Cancellation: cancel during execution; confirm the remote work stops, the
   sandbox is deleted, and the PVC is reclaimed before the slot is released.
6. Catalog wiring: one local/manual check that the test-only provider
   registers (`--configdir`) — already exercised on development machines,
   re-confirm here only if the target runs the pilot through the API.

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
