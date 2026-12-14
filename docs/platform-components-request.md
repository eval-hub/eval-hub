# Platform components needed for sandboxed evaluations

**Purpose:** Ask the OpenShift AI platform team which of these 5 pieces they intend to provide, and when. All 5 are required before EvalHub can run sandbox-required benchmarks. Without them every such benchmark is refused at preflight — there is no fallback to a plain Kubernetes Job.

OpenShell v0.1.11 (gateway, driver and matching Go SDK `github.com/ai-openshell/sdk-go`), together with the separately versioned Agent Sandbox controller, provides the sandbox runtime, workspace RBAC, templates and PVC-backed `/sandbox`. It does **not** provide the OpenShift-specific integration below.

---

## 1. Platform sandbox service (provisioning API)

**What it does:** Creates and owns the long-lived tenant workspace (`1 per EvalHub tenant/X-Tenant`), its membership, templates, and provider/credential bindings. Creates a per-job identity for each evaluation. Validates that the caller is a permitted EvalHub instance for that tenant.

**Why EvalHub needs it:** The workspace is the tenant boundary inside the single shared sandbox namespace. Gateway authorization is by workspace, so workspace creation must be privileged and trusted. EvalHub and the TrustyAI operator must never hold a gateway admin credential.

**Why not in OpenShell today:** OpenShell can create a workspace, but it has no concept of an EvalHub tenant (`X-Tenant` namespace UID), no mapping of tenant UID → bounded DNS-safe `{workspace}--{name}`, and no check of "which EvalHub instances may act for which tenants". That mapping is OpenShift AI platform policy.

**Question:** Will the platform provide this service (or let EvalHub's deployment own it under ADR 0002's EvalHub-owned gateway option)? Who publishes the `qualified` flag in the gateway contract?

---

## 2. Fail-closed interceptor (gateway policy gate)

**What it does:** Checks **every** gateway operation against the approved profile: `admin ceiling > provider minimum > request`. Enforces image digest, template hash, runtime (`standard/kata`), and resource limits. If the interceptor is down, no new sandbox starts.

**Why EvalHub needs it:** The SDK/Broker only sends requests — it does not enforce. Without a server-side gate, a compromised workload could ask for a privileged container or host volume.

**Why not in OpenShell today:** OpenShell enforces workspace RBAC, but not the EvalHub concept of an effective profile or an administrator ceiling. Policy/provider selection alone is not enough (per the PR 174 review).

**Question:** Will the platform ship and operate this interceptor with the gateway and define its readiness/upgrade contract?

---

## 3. Admission and guardrail controller

**What it does:** Prepares and attests the single static sandbox namespace (`shared` mode) before any sandbox runs: `SCC/PSA (restricted where supported), ResourceQuota, LimitRange, storage class (Delete reclaim, no snapshots), NetworkPolicy`. Checks that the namespace is still qualified on every create.

**Why EvalHub needs it:** Moving from `batch/v1.Job` to Sandbox loses the Job scheduling hook. Guardrails must be `qualified once at install/upgrade, enforced on every create`, not per-job.

**Why not in OpenShell today:** The `openshell-workspace` chart only installs the namespace-scoped `ServiceAccount/Role/RoleBinding/NetworkPolicy`. It does not create `Quota/LimitRange/SCC allocation`.

**Question:** Will the platform own namespace preparation and attestation?

---

## 4. Lifecycle controller and TTL sweeper

**What it does:** Watches for deadline/expiry/crash, enforces the normative teardown order: `freeze spawning → revoke capability → stop sandbox (preserve PVC for export) → delete sandbox + PVC/PV → revoke identity → delete broker/relay adapters → verify by UID → release capacity`. Keeps a durable orphan record and quarantines stuck namespaces (de-listed, counted against caps, never reused).

**Why EvalHub needs it:** Cleanup must survive an EvalHub/operator crash. The operator/TryustyAI reconciler must not hold namespace delete, and its finalizer must not block namespace deletion (CR and adapters live in the adapter namespace, outside the sandbox namespace).

**Why not in OpenShell today:** OpenShell can `stop` (preserves PVC) and `delete` a Sandbox, but it has no TTL, no orphan record, no cross-resource verification (sandbox + PVC + PV + adapter absence), and no quarantine cap.

**Question:** Will the platform provide this controller/sweeper and its `CleanupComplete/CleanupBlocked` evidence contract?

---

## 5. Namespace guardrails (the sandbox namespace itself)

**What it does:** Owns the single installation-wide sandbox namespace that `shared` mode renders all sandboxes into (`{workspace}--{name}` naming). At v0.1.11 the driver creates one namespace-wide `NetworkPolicy` (deny all workload egress, allow supervisor → sandbox TLS) and supervisors retain normal egress until restricted. The platform must verify `PSA/SCC, quota, NetworkPolicy, admission that only the driver/controller touch the namespace` on every build of OpenShift/OpenShell/Agent Sandbox.

**Why EvalHub needs it:** Tenant namespaces already host tenant workloads — sandbox compute must never run there. A defect in this one namespace affects every sandbox (shared fate), so it must be platform-provisioned and attested, not created per-job.

**Why not in OpenShell today:** OpenShell provides the two-Pod (workload+supervisor) footprint and the base `NetworkPolicy`, but not OpenShift-specific `SCC UID/MCS allocation`, `PSA`, per-namespace `Quota/LimitRange`, or the exclusive-control admission that restricts a compromised gateway credential to this namespace and its sandbox resources.

**Question:** Will the platform provision, qualify, and maintain this namespace and re-attest it on every OpenShift/OpenShell/Agent Sandbox upgrade?

---

## Summary question

For each of 1–5: do you intend to provide it as a platform module (or approve the EvalHub-owned gateway alternative where the EvalHub deployment provisions items 1, 3 and 5)? If not, EvalHub cannot enable sandbox-required providers and will keep refusing them with `SandboxUnavailable / Unsupported / SandboxTemplateNotApproved / IsolationProfileUnavailable`.
