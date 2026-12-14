# Sandboxed agent evaluations in EvalHub

**Developer Preview proposal for review, 14 December 2026**

## Release decision

Target the **RHOAI 3.7 GA release** for a **Developer Preview** of agent evaluations on OpenShell. A trusted team submits an agent task through EvalHub, follows its progress and retrieves a score for the agent’s actions and task outcome. Delivery requires live verification and no new platform components.

**Option B uses one administrator-controlled launcher namespace per EvalHub instance.** Users keep their existing Data Science Projects. Each project maps to its own workspace on the existing OpenShell gateway.

See [RHAI-151961](https://redhat.atlassian.net/browse/RHAI-151961), the [preview architecture](../diagrams/openshell-preview-architecture.svg) and the [evaluation sequence](../diagrams/openshell-preview-sequence.svg).

The [RHOAI 3.5 release notes](https://docs.redhat.com/en/documentation/red_hat_openshift_ai_self-managed/3.5/html/release_notes/developer-preview-features_relnotes) describe a separately deployed OpenShell preview. Under [Red Hat’s Developer Preview policy](https://access.redhat.com/support/offerings/devpreview), customers can evaluate unsupported features in development environments. Features may change or disappear, and migration to a supported release is not guaranteed.

## What users can try

| Area | Proposed scope |
|---|---|
| Sandbox namespace | OpenShell runs the agent, tools and scorer in a fresh sandbox in a separate shared namespace. Each job runs one benchmark with its own approved egress policy. |
| Tenant project | The user’s Data Science Project retains ordinary workloads and permissions. Allow one active sandbox evaluation per project. Start with one project. |
| Launcher namespace | EvalHub runs trusted launcher Jobs and sidecars here. Tenant users have no direct access to Jobs, Secrets or recovery records. |
| Exclusions | Production data, mutually untrusted tenants, custom images, child sandboxes, Helm inside evaluations, mixed collections, Kueue, Kata and adversarial cyber evaluations. |

This proposal narrows the first delivery under [RHAISTRAT-2289](https://redhat.atlassian.net/browse/RHAISTRAT-2289). The [production design](openshell-evaluation-plan.md#delivery-plan-and-gates) retains its qualification requirements. Preview results do not authorize production rollout or Phase 2.

## Suggested release note

EvalHub offers sandboxed agent evaluations as a Developer Preview in the RHOAI 3.7 GA release. This unsupported feature is disabled by default. Use trusted projects and disposable data. Administrators may need to remove abandoned sandboxes and storage after failures.

## Administrator setup and tenant isolation

**Once per installation.** Verify the gateway, driver, Agent Sandbox controller and dedicated sandbox namespace in shared mode. Check TLS, RBAC, network policy, quotas and storage reclamation. Refuse preview work where Kueue is enabled.

**Once per instance.** The administrator tool provisions a launcher namespace such as evalhub-sandbox-launchers. Grant EvalHub scoped Job management rights there. Exclude tenant users and unrelated workloads. [Kubernetes workload creation rights](https://kubernetes.io/docs/concepts/security/rbac-good-practices/#workload-creation) can expose mounted Secrets.

**Once per Tenant project.** Bind the project name and namespace UID to a dedicated workspace. In the launcher namespace, create a per-tenant ServiceAccount and workspace Secret. Authorize that ServiceAccount to report events only for its tenant. Authorize specific policy revisions for that project and test them before enabling access. A recreated project requires fresh onboarding.

## How each benchmark gets network access

Administrators store native OpenShell policies in a protected launcher ConfigMap. Users select a benchmark via REST API or SDK. Its approved policy determines access. A local task can reach only the model. A remote task may also reach a lookup service. Users cannot override destinations.

The supervisor enforces the selected policy for that sandbox. Administrators must separately restrict supervisor network access on the cluster. Test both controls before enabling the preview. Defer dynamic policy generation, warm pools and combining policies within a job.

## How EvalHub runs an evaluation

1. **Validate and reserve.** Check the project UID and benchmark policy against tenant approvals. Reject stale bindings and overrides. Reserve the slot in a protected ConfigMap with the run ID, workspace, sandbox name, policy digest and deadline.
2. **Launch.** Create a sandbox with the approved policy and evaluation UUID. Verify the policy is active before execution or abort and clean up. Record the sandbox ID, policy reference, effective hash and active version.
3. **Run and report.** Keep credentials out of the sandbox. The launcher validates task metrics and sends events through the sidecar with the original X-Tenant. Bind each callback to the tenant and run. The Pod namespace cannot identify the tenant.
4. **Observe and clean up.** Authorize logs and cancellation against the Tenant project. Delete the sandbox on completion, failure, cancellation or timeout. Verify deletion before success. Block the slot if cleanup is uncertain.

Ordinary Jobs stay in the Tenant project. Never reroute a sandboxed run there during an outage.

## Recovery and rollback

Cancellation records user intent. A successful cancellation response does not prove that the remote workload stopped. Preserve the recovery record across launcher loss, EvalHub restarts and job deletion. Show unresolved cleanup separately from the evaluation outcome.

| Event | Required response |
|---|---|
| Launcher dies or gateway is unavailable | Keep the project slot occupied. On restart, surface outstanding records. An administrator checks the gateway before retrying cleanup. Never repeat benchmark execution automatically. |
| Sandbox or volume remains | Provide a dry-run inventory by evaluation ID. Verify ownership and exact resource identities before deletion. [OpenShell Stop preserves storage](https://github.com/ai-openshell/openshell/blob/v0.1.11/crates/openshell-driver-kubernetes/README.md). Verify sandbox absence and volume reclamation before clearing a blocked slot. |
| Project removal or rollback | Disable new admissions, drain runs, reconcile outstanding records, revoke credentials and remove bindings. Retire a workspace only when the project leaves the preview. Ordinary evaluations continue. |

## Readiness for the RHOAI 3.7 GA release

| Check | Evidence required |
|---|---|
| Compatibility | Keep v0.1.11 and its matching Go SDK as the test baseline. The OpenShell version for RHOAI 3.7 GA remains unconfirmed. Verify identity, model access, file retrieval and deletion on the deployed stack. |
| Egress | Run both benchmarks in the same workspace. Both must reach the model. Only the remote task may reach the lookup service. Verify denied destinations and failed policy checks. |
| Agent task | Choose a benchmark with the agent evaluation target. Verify a live tool call and the task score. Distinguish a poor score from failed execution. Reject malformed results. |
| Integration | Verify tenant-scoped callbacks, logs, cancellation and failure reporting across namespaces. Test sequential runs, a concurrent request and launcher loss. |
| Operations | Test denied access, stale identity, gateway outage, stuck storage and rollback. Verify ordinary Jobs. Publish the cleanup tool, setup guide, approved tasks, tested versions and limitations. |

**Release only with live evidence.** Reject unregistered projects. Verify that project members cannot access launcher resources. Test both directions before enabling multiple projects. Block cross-tenant credentials, callbacks, logs, results, commands and deletion. Keep a single project enabled if these tests are incomplete.

**Keep the feature internal** if isolation fails, cleanup cannot be verified or the target stack is unavailable. A simulated run can guide development but cannot establish release readiness.
