# Phase 1 pilot for sandboxed agent evaluations

**Target the RHOAI 3.7 GA release** for the [Developer Preview of agent evaluations](openshell-rhoai-3.7-developer-preview.md). Use an isolated test installation for qualification.

**Demonstrate a live agent task.** Submit one approved agent evaluation to `POST /api/v1/evaluations/jobs`. Run the agent, tools and scorer in a fresh OpenShell sandbox. Read the task score from `GET /api/v1/evaluations/jobs/{id}`. Show that cancellation stops the work and that the sandbox and its storage are gone before the next run.

Start with one Tenant project and one model. Allow one approved benchmark per job, one active run per project and no child sandboxes. Different benchmarks can use different egress policies in successive runs. Keep the existing Kubernetes Job as a trusted launcher. Only OpenShell runs the evaluator and agent. This avoids building a general Kubernetes compatibility broker, a callback service and a second job lifecycle.

This pilot tests integration with trusted code and public data. It cannot safely offer arbitrary agents, self-service execution or a multi-tenant isolation guarantee. Keep the pilot provider out of the shipped catalog and leave the [ADR 0002 enablement gate](../adr/0002-evaluation-sandboxes-through-internal-openshell-gateway.md#8-keep-sandbox-execution-off-by-default-and-enable-it-only-against-a-published-gateway-contract) closed. No mandatory-sandbox provider is enabled or routed to a plain Job.

## Selecting the agent evaluation

Select a catalog benchmark whose `evaluation_targets` includes `agent`. Confirm that its agent loop and approved tools can run inside the primary sandbox. Record the selected task, image digest, model endpoint, permitted tools, step limit and scoring rule. The [agent-target classification](openshell-evaluation-plan.md#agent-target-classification) distinguishes live agents from adapters that score prerecorded traces.

For the release test, give the agent a task that requires an approved tool, such as looking up a value in a bundled fixture. Verify that the agent used the tool and that the scorer evaluated the resulting answer. A valid low score is a completed evaluation. Failed execution, missing results or a model response alone cannot establish that the agent evaluation worked.

## Per-benchmark egress

A user selects a benchmark through the existing REST API or SDK. The administrator controls which network destinations that benchmark can reach in each Tenant project. EvalHub selects a complete native OpenShell policy for the run. There is no new request field or policy language.

The following example uses illustrative IDs and a proposed `sandbox.policy_ref` field in the trusted provider configuration. Both benchmarks use the same model. Only the second may contact the test lookup service.

```yaml
benchmarks:
  - id: agent-local-lookup
    sandbox:
      policy_ref: model-only
  - id: agent-remote-lookup
    sandbox:
      policy_ref: model-and-lookup
```

| Owner | Decision |
|---|---|
| Administrator | Use the onboarding utility to install versioned native policy documents in a protected ConfigMap in the launcher namespace. Review the exact model and tool destinations. Bind each allowed reference to a specific revision and digest for the project UID. Keep credentials separate. |
| EvalHub | Resolve the trusted provider and benchmark together. Look up the reference in the project's approved bindings and verify the document digest. Reject unknown, stale, unauthorized or missing policies and caller overrides before reservation. Never merge profiles or fall back to a default. |
| Trusted launcher | Read only the pinned document for this run. Verify its digest before creating the sandbox with [SandboxSpec.Policy](https://github.com/ai-openshell/sdk-go/blob/v0.1.11/openshell/v1/types/sandbox.go). Start with an idle entrypoint so no agent code runs during policy loading. |
| OpenShell supervisor | Mediate each outbound request under the active sandbox policy. The administrator must also restrict supervisor network access on the cluster and verify the effective rules. The shared namespace alone cannot enforce the benchmark selection. |

**Before execution**, query [sandbox policy status](https://github.com/ai-openshell/sdk-go/blob/v0.1.11/openshell/v1/policy.go) as the workspace member. Verify that the approved policy revision is loaded and active for this sandbox. Check the effective policy against the approved content using the gateway's policy representation. A file digest alone cannot establish enforcement. Record the evaluation ID, sandbox ID, benchmark, policy reference, document digest, effective policy hash and active version. Record the runtime generation if exposed. Keep policy contents and secrets out of logs.

Wait for a pending revision only within the run deadline. If verification fails or times out, skip execution, delete the sandbox and retain the reservation until cleanup is verified. Apply configuration changes to future runs. Defer live policy changes, dynamic rule generation, mixed profiles within one job and warm pools. EvalHub creates no per-job Kubernetes NetworkPolicy.

## Feasibility checks

| Test on the actual installation | Decision if it fails |
|---|---|
| An existing EvalHub test instance, internal OpenShell gateway, working driver and Agent Sandbox controller, isolated sandbox namespace, disposable storage and a non-Kueue cluster are available. An administrator can prepare and inspect them. | Stop the live track. The preview assumes the administrator supplies this infrastructure. |
| From a test Job in the launcher namespace, use verified TLS and a non-admin workspace member to create, wait, execute, retrieve one small file and delete. Verify a second workspace is inaccessible. Check the actual workload image, enforced policy, supervisor egress and volume reclamation. | No admin token, insecure TLS or permission expansion. Record the failing operation and versions. |
| The pinned agent image loads its task and tools and reaches an approved test model without a real key inside the sandbox. Unapproved egress is denied. | If only the model is missing, test the wrapper with fixtures internally. Require live agent execution for the release. |

Keep the [v0.1.11 gateway and matching Go SDK](openshell-evaluation-plan.md#pinned-openshell-release-and-go-sdk) as the test baseline. The OpenShell version for RHOAI 3.7 GA is unconfirmed. Record the deployed versions and node kernel. The [v0.1.11 release](https://github.com/ai-openshell/openshell/releases/tag/v0.1.11) fixes the older-kernel egress regression. Verify an allowed connection and a policy denial on the same target nodes. A broken connection alone cannot prove that a denial worked. Confirm the served Sandbox API and actual create/delete behavior. The [driver](https://github.com/ai-openshell/openshell/blob/v0.1.11/crates/openshell-driver-kubernetes/README.md) describes discovery of both `v1beta1` and `v1alpha1`. Discovery alone cannot establish compatibility with the installed controller.

**If only create/delete permission is missing**, an administrator can supply a fresh, empty sandbox per run and perform teardown. Require a verified workspace member with exec and file access, and bind the exact sandbox ID and approved profile to the reservation before execution. Never attach to a user's existing session. This variant demonstrates result integration only. Mark automated creation, cancellation and deletion unproven.

**If the gateway, identity or isolation check fails**, deliver the same launcher interface, API-to-result test with a fake gateway, failure tests and the compatibility report. Use in-memory fixtures for exec and files where the SDK fake lacks support. Keep the fake confined to tests. Report the live demo as blocked. No OpenShell installation means no live OpenShell evaluation.

## Option B placement

The **Tenant project** is the user’s existing Data Science Project. The authenticated project remains the owner of the evaluation throughout its lifetime. Only the execution location changes for the trusted launcher. The [architecture](../diagrams/openshell-preview-architecture.svg) and [sequence](../diagrams/openshell-preview-sequence.svg) show this separation.

| Location | Example | Resources and access |
|---|---|---|
| Tenant project | `my-project` | Users submit evaluations through EvalHub. Ordinary Jobs remain here. The preview places no launcher credentials or recovery records here. |
| Launcher namespace | `evalhub-sandbox-launchers` | One per EvalHub instance. Hosts trusted launcher Jobs and their sidecars, per-tenant ServiceAccounts, workspace Secrets, policies and reservations. Tenant users have no direct access. |
| Gateway namespace | `openshell` | Existing OpenShell gateway and driver. Each onboarded project maps to a separate logical workspace. |
| Sandbox namespace | `openshell-sandboxes` | Dedicated namespace in shared mode for agent workloads, supervisors and temporary storage. |

This follows the separation in [ADR 0002’s adapter placement](../adr/0002-evaluation-sandboxes-through-internal-openshell-gateway.md#the-adapter-namespace). The preview uses a trusted Job with a sidecar and requires no new controller.

## Workspace onboarding

Let a project owner **request** sandbox access when creating a tenant namespace, or opt in an existing project. A gateway administrator creates or verifies the workspace once. A tenant can supply a candidate name if already authorized to create workspaces. Possession of a name or a namespace label never grants access.

1. The administrator records a single binding in installation-controlled configuration. Bind the EvalHub instance, tenant namespace name **and UID**, gateway identity and CA, workspace name and stable identity, approved image digest, allowed policy references and revisions, approved destinations and resource limits. Keep secrets out of the binding. The evaluation request supplies none of these routing decisions.
2. Verify the authenticated `X-Tenant` against the binding and the live namespace UID. Use a named, read-only namespace permission if needed. Reject missing, stale or conflicting bindings. A recreated namespace needs fresh onboarding. Never derive authority by concatenating a tenant name with a sandbox name.
3. The administrator utility provisions the per-instance launcher namespace with scoped RBAC, quota, limits and network policy. Permit only trusted Job construction there. Verify that project users cannot create workloads, read Secrets, exec into Pods or access launcher logs directly. [Workload creation rights](https://kubernetes.io/docs/concepts/security/rbac-good-practices/#workload-creation) can expose Secrets even without direct Secret read access.
4. For each binding, provision a distinct ServiceAccount and workspace-user Secret in the launcher namespace. Grant callback rights for the original tenant only. Keep the Kubernetes token in the sidecar and mount the workspace credential read-only in the launcher alone. Verify the trusted builder can select only the matching pair. Never accept a caller-selected namespace, ServiceAccount, Secret, image or mount.
5. Test the callback through kube-rbac-proxy, the workspace denial check and a complete sandbox lifecycle before activation. Rotate credentials through the administrator tool. On decommission, disable the binding, drain runs, reconcile storage and revoke only that tenant’s credentials and grants. Preserve the shared launcher namespace and other projects.

## Cross-namespace runtime changes

- **Dispatch.** Separate tenant identity from execution namespace in [Job configuration](../../internal/eval_hub/runtimes/k8s/job_config.go). Record the instance UID, tenant UID, execution namespace, evaluation UUID and resulting Job UID. Pin this placement for the run, including through restart or configuration changes. Derive a unique reservation name per tenant UID in the shared launcher namespace.
- **Callbacks.** The [current volume projection](../../internal/eval_hub/runtimes/k8s/job_volumes.go) exposes the Pod namespace to the adapter. The trusted launcher must instead obtain the original `X-Tenant` from the server-controlled job configuration. For example, a launcher in `evalhub-sandbox-launchers` reports for `my-project`. Check the sidecar identity, project binding and evaluation ID together. Reject a mismatched tenant even if the run ID exists.
- **Logs and lifecycle.** Authorize the tenant and owner before resolving [logs](../../internal/eval_hub/runtimes/k8s/k8s_runtime_logs.go), [lifecycle events](../../internal/eval_hub/runtimes/k8s/k8s_runtime_lifecycle.go) or [cancellation](../../internal/eval_hub/runtimes/k8s/k8s_runtime.go). Match the recorded instance, tenant and run and verify the Job UID before acting. Avoid namespace-wide cleanup and never fall back to a tenant Job lookup. Verify that the existing operator failure watcher attributes launcher failures to the original project.

## What replaces the five platform requests

| Requested component | Work within the pilot | What remains unresolved |
|---|---|---|
| 1. Provisioning API | Administrator prepares the binding, membership and credential using existing tools. | Automated identity issuance, revocation and tenant lifecycle. |
| 2. Gateway interceptor | Admit only the trusted test team and a fixed launcher. Pin the sandbox image, command, template and policy. Reject overrides. | A compromised client could exceed this profile. Client validation cannot replace server enforcement. No untrusted callers or workloads. |
| 3. Admission and guardrail controller | Administrator checks existing controls before each run. A persistent reservation per project prevents overlapping runs for that tenant. Refuse Kueue-enabled installations. | Continuous drift detection, aggregate admission, fairness and eviction. Queueing the launcher alone would omit the sandbox. |
| 4. Lifecycle controller and TTL sweeper | Launcher handles normal cleanup. A named human watches the deadline, recovers crashes and releases the reservation after verification. | No unattended expiry, automatic restart recovery or production cleanup guarantee. |
| 5. Sandbox namespace | Use an existing dedicated namespace. Verify exclusive access, SCC/PSA, quota and limits for both Pods and storage, effective network restrictions and a disposable storage class. | No automated qualification or re-attestation. A namespace shared with other consumers is out of scope. |

No new operator, CRD, webhook, CronJob, gateway deployment or long-running service. The additions are EvalHub code, a launcher image, an approved agent task and scorer, administrator tooling, configuration manifests and a recovery runbook.

## Implementation path

```text
User via REST API or SDK ────► EvalHub API and tenant-scoped storage
                                      │ dispatch
                                      ▼
Launcher namespace                         Dedicated sandbox namespace
    Trusted Job                            ┌──────────────────────────┐
    ├─ launcher ───────── OpenShell ─────► │ Agent, tools and scorer  │ ──► supervisor ──► permitted endpoints
    │                   ◄── result file ── └──────────────────────────┘
    └─ sidecar ── events with X-Tenant = my-project ──► EvalHub API
```

1. **Validate the whole request.** Reserve a test-only provider ID such as `openshell-agent-pilot`. In [evaluation validation](../../internal/eval_hub/handlers/evaluations.go), check the resolved request before `createPreparedEvaluationJob` can create an experiment or dispatch anything. Accept one approved live agent benchmark on the standard runtime. Resolve its [egress policy](#per-benchmark-egress) from trusted configuration. Reject collections, repeated entries, local execution, custom images or tasks, model overrides, secret references, external data, exports, hardware requests and child environments. Prevent tenant modification of the launcher profile. Ordinary installations retain their existing paths.
2. **Reserve one run.** In the [Kubernetes runtime](../../internal/eval_hub/runtimes/k8s/k8s_runtime.go), atomically create a ConfigMap keyed by tenant UID in the launcher namespace using the [existing helper](../../internal/eval_hub/runtimes/k8s/k8s_helper.go) before launching. Record the binding IDs, evaluation UUID, deterministic sandbox name, deadline and image/policy digests. A conflict or uncertain write stops dispatch. Keep it outside Job ownership and cleanup selectors. Never expire or overwrite it automatically. Persist the returned sandbox ID before execution and record storage UIDs for recovery.
3. **Run a trusted adapter.** Reuse the [Job builder](../../internal/eval_hub/runtimes/k8s/job_builders.go), existing status sidecar and lifecycle hooks with the placement checks above. Fix the launcher image and entrypoint in trusted configuration, add a launcher-only Secret mount and a Job deadline. Keep retries off. The launcher passes the evaluation UUID as [OpenShell `request_id`](https://github.com/ai-openshell/openshell/blob/v0.1.11/proto/openshell.proto#L1339-L1363). On uncertain create, reconcile the recorded identity. Never retry with a fresh ID or blindly re-execute a command after a lost response. Create deduplication does not deduplicate exec.
4. **Send only the inputs needed.** Build a minimal job file with the approved agent task, tool allowlist and step limit. The [current runtime](../../internal/eval_hub/runtimes/k8s/k8s_runtime.go) rewrites model URLs to the Job's localhost sidecar. That address cannot work in the sandbox. Use the approved test model address directly. Exclude callback URLs, credentials, forwarded environment, service-account tokens and mounts. Start the agent through the SDK only after policy verification. No inbound service or Kubernetes API access is needed in the sandbox.
5. **Pull the score.** The evaluator records the task outcome, a bounded summary of tool use and the benchmark metrics in a small JSON file. Validate the exit status, schema and metric ranges. Reconstruct the event using the launcher’s own job, provider and benchmark IDs. Never forward raw tool inputs or outputs, arbitrary artifact links or sandbox logs.
6. **Finish through the existing API.** After collecting the disposable result, delete the sandbox and confirm gateway absence. Only then post completion through the sidecar and check acknowledgement. A failed export, delete or callback is a failed or unresolved run. A pilot score confirms evaluation completion only. It never asserts `CleanupComplete`. The administrator verifies storage separately before releasing the slot.

## Cancellation and recovery

The [cancel handler](../../internal/eval_hub/handlers/evaluations.go) records cancellation before deleting Job resources. A successful cancel response says nothing about a remote sandbox. On SIGTERM, timeout or failure the launcher stops execution and attempts bounded deletion. A Job deadline, Job TTL or deferred cleanup cannot cover a killed launcher.

For every run the administrator sets an independent timer and keeps the reservation until all checks pass. On crash, cancellation or deadline, prevent new starts, confirm the launcher is gone, locate the exact run from the reservation and gateway evidence, stop any surviving execution and issue Delete. **Stop preserves the PVC** under the [driver's storage model](https://github.com/ai-openshell/openshell/blob/v0.1.11/crates/openshell-driver-kubernetes/README.md). Check Sandbox, workload, supervisor, PVC and backing volume reclamation against recorded identities. Revoke any run-specific grants. Retain the tenant binding across normal runs. Record the outcome and remove only the matching reservation. If ownership, late creation, deletion or reclamation is uncertain, leave the slot blocked and escalate to the test administrator. Never delete by prefix.

Use only disposable test outputs. A crash may lose a result or leave API state pending. Record that failure and rerun as a new evaluation only after verified cleanup. Rollback closes admission first, drains the reservation and removes the test configuration. Never reroute an agent evaluation to an ordinary Job.

## Readiness for the RHOAI 3.7 GA release

| Check | Evidence |
|---|---|
| Installation | Record tested versions, identity and egress checks, SDK file retrieval and deletion evidence. |
| Egress | In the same workspace, run the two example profiles sequentially. Both reach the model. The lookup service works only for the second. Verify denial of unrelated endpoints, cluster API and metadata access from the agent. Check supervisor restrictions separately. |
| Policy failure | Test a missing reference, unauthorized project, caller override, changed document and failed or mismatched active revision. Verify no agent starts. Confirm cleanup after creation and correlate each successful run with its policy evidence. |
| Agent execution | Demonstrate a live agent using an approved tool, a scored task outcome and rejection of malformed results. |
| Integration | Submit and read results via API. Verify the original tenant on callbacks, logs and cancel. Admit at most one run per project. |
| Recovery | Cancel during execution, kill the launcher after create and recover using the reservation. |
| Isolation | Deny direct tenant access to launcher resources, cross-tenant events and stale project UIDs. Reject a disabled preview, mixed request, policy mismatch or stale credential. Block reuse after a failed delete. |
| Release | Complete two runs with distinct sandbox IDs in the same workspace. Verify storage reclamation and run ordinary Job regressions. |

The pilot contributes to the [Developer Preview release checks](openshell-rhoai-3.7-developer-preview.md#readiness-for-the-rhoai-37-ga-release). Record simulated runs as internal test evidence only.

## What this changes in the backlog

Treat the pilot as a **partial contribution** to [RHAISTRAT-2289](https://redhat.atlassian.net/browse/RHAISTRAT-2289). Its [production requirements and phase gates](openshell-evaluation-plan.md#acceptance-and-requirement-coverage) remain open.

| Epics | Evidence from the pilot |
|---|---|
| RHAI-138831, 138841 | One SDK operation path and version matrix. No children, Helm, streaming compatibility or general broker. |
| RHAI-138834, 138836 | One restricted preflight path and an API result. No general schema, mixed dispatch or full provenance. |
| RHAI-138837, 138840 | Selected denial, cancellation, recovery and regression tests. No isolation qualification. |
| RHAI-138830, 138832, 138833, 138835, 138838, 138839 | Defer platform agreement, packaging, durable lifecycle, production provider and credential integration, rollout and platform services. |

The next experiment should test one real task with a child environment before investing in a general broker. The [Inspect adapter](https://github.com/eval-hub/eval-hub-contrib/blob/2067f9d0ebd1d20f977bdc86ff076e30212bc490/adapters/inspect/_execution.py#L327-L333) excludes AgentDojo's sandbox-dependent samples in local mode. A green local run would hide the gap. Keep Harbor, canary delivery, mixed jobs, Kueue, Kata and all [ADR 0003](../adr/0003-adversarial-cyber-evaluation-isolation.md) workloads outside this pilot.
