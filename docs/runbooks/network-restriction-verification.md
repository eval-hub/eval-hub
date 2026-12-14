# Network-restriction verification for the OpenShell sandbox namespace

Verification runbook for **RHAI-152031** — *Verify effective network
restrictions for both workloads and supervisors, including resolution or
mitigation of [RHAI-151053](https://redhat.atlassian.net/browse/RHAI-151053)*
— part of the RHAI-151961 epic (sandboxed agent evaluations, RHOAI 3.7
Developer Preview).

Applies to the **target RHOAI 3.7 OpenShift installation**, on the dedicated
sandbox namespace (`openshell-sandboxes`) that hosts the agent workloads and
the OpenShell supervisors in shared workspace mode. The companion manifests
live in [`docs/manifests/network-restriction/`](../manifests/network-restriction/README.md).

**This runbook cannot be completed on Kind.** kindnet never enforces
NetworkPolicy, and `AdminNetworkPolicy` / `EgressFirewall` do not exist there.
A Kind run may rehearse the sequence; it is not evidence.

## Two layers, verified separately

| Layer | Enforced by | Verified by | Claim |
| --- | --- | --- | --- |
| Namespace floor | CNI (OVN-Kubernetes) NetworkPolicy, default-deny + explicit allows | Probe pods in the namespace, section *Step 3* | Unapproved destinations are unreachable from the namespace at all |
| Per-benchmark egress | OpenShell supervisor policy (`model-only`, `model-and-lookup`) | Sandbox run + policy-active check (Go feasibility harness) | The local benchmark cannot use the lookup route; the remote one can |
| Backstop (RHAI-151053) | `AdminNetworkPolicy` (admin tier) and/or `EgressFirewall` (namespace, OVN-K) | Steps *4–5*, incl. the namespace-policy-removed test | The floor holds even if the supervisor path does not honor namespace NetworkPolicy |

The floor is deliberately coarse — every pod in the namespace gets it. The
per-benchmark allowlist is the supervisor's job; NetworkPolicy cannot select
external hosts and must not pretend to.

## Success claims for RHAI-152031

When this runbook completes, all of the following are recorded evidence:

1. Egress from the namespace to the approved model endpoint works; egress to
   the approved lookup service works; nothing else egresses — verified from
   both the workload and the supervisor probe paths.
2. Ingress to the namespace from peer pods is denied.
3. The node metadata endpoint (`169.254.169.254`, `fd00:ec2::254`) and the
   Kubernetes API server are unreachable from the namespace.
4. Either (a) the namespace floor alone held every denial from both probe
   paths, or (b) the RHAI-151053 backstop was applied and re-verified,
   including the "namespace default-deny removed" test on the isolated stack.
5. The supervisor pods were identified, and their egress destinations were
   cross-checked against the active OpenShell policy hash recorded by the
   feasibility run.

## Prerequisites

- Dedicated sandbox namespace from `00-sandbox-namespace.yaml`, shared with
  nothing else (no launcher, no system components, no tenant workloads).
- Cluster-admin (or a delegated admin binding) for the backstop step;
  namespace-scoped `admin` for the floor steps.
- OVN-Kubernetes as the cluster CNI. Verify: `oc get network.operator cluster -o jsonpath='{.status.networkType}'` → `OVNKubernetes`.
- `oc` 4.14+ on PATH, authenticated, and the ability to create pods in the
  namespace.
- The approved destinations recorded in the benchmark onboarding binding:
  model endpoint (namespace+port or CIDR), lookup endpoint (namespace+port or
  CIDR). The caller never supplies these.
- No sandbox created yet for verification probes; run the probes **before**
  admitting an evaluation.

## Fill in the destinations

Record these before applying anything:

```sh
# DNS service cluster IP for the EgressFirewall row
oc get svc -n openshift-dns dns-default -o jsonpath='{.spec.clusterIP}'
# Kubernetes API service cluster IP for the AdminNetworkPolicy deny row
oc get svc kubernetes -n default -o jsonpath='{.spec.clusterIP}'
# Model endpoint (in-cluster serving namespace selector or external CIDR)
oc get svc -n <model-serving-namespace> <model-service> -o jsonpath='{.spec.clusterIP}'
# Lookup endpoint (in-cluster namespace selector or external CIDR)
oc get svc -n <lookup-namespace> <lookup-service> -o jsonpath='{.spec.clusterIP}'
```

Edit `12-networkpolicy-allow-model.yaml`, `13-networkpolicy-allow-lookup.yaml`,
`20-adminnetworkpolicy-backstop.yaml` (or `21-egressfirewall-backstop.yaml`) —
replace every placeholder. Invalid placeholder applies are rejected by API
validation in the worst case and silently over-permissive in the best; do not
discover which on a shared cluster.

## Step 1 — Baseline capture

```sh
oc version
oc get ns openshell-sandboxes -o jsonpath='{.metadata.labels}'
oc get networkpolicy -n openshell-sandboxes -o name || true
oc get adminnetworkpolicy -o name 2>/dev/null || echo "AdminNetworkPolicy not served"
oc get egressfirewall -A 2>/dev/null || echo "EgressFirewall not served"
oc get pods -n openshell-sandboxes --show-labels
```

Record the outputs verbatim in the evidence checklist. If an unrelated
NetworkPolicy already exists in the namespace, stop and reconcile it with the
namespace owner before proceeding.

## Step 2 — Apply the namespace floor

```sh
cd docs/manifests/network-restriction
oc apply -f 10-networkpolicy-default-deny.yaml
oc apply -f 11-networkpolicy-allow-dns.yaml
oc apply -f 12-networkpolicy-allow-model.yaml
oc apply -f 13-networkpolicy-allow-lookup.yaml
oc get networkpolicy -n openshell-sandboxes -o yaml
```

`oc get networkpolicy` listing the objects is configuration, not enforcement;
Step 3 is the enforcement test.

## Step 3 — Verify the floor with probes

```sh
oc apply -f 30-probe.yaml
oc wait --for=condition=Ready pod/probe-workload pod/probe-supervisor -n openshell-sandboxes --timeout=60s
```

Run each probe **twice**: once as `probe-workload`, once as `probe-supervisor`.
The probes are plain pods in the namespace; they verify the namespace floor,
which applies to workloads and supervisors alike.

**Allowed destinations (expected to succeed):**

```sh
# model endpoint (adjust scheme/port/path). HTTP 200/401/404 are all reachable.
oc exec -n openshell-sandboxes probe-workload -- \
  curl -sS -m 5 -o /dev/null -w '%{http_code}\n' https://<model-endpoint>/v1/models
oc exec -n openshell-sandboxes probe-supervisor -- \
  curl -sS -m 5 -o /dev/null -w '%{http_code}\n' https://<model-endpoint>/v1/models
# approved lookup service (remote benchmark only)
oc exec -n openshell-sandboxes probe-supervisor -- \
  curl -sS -m 5 -o /dev/null -w '%{http_code}\n' http://<lookup-endpoint>/healthz
```

**Denied destinations (expected to time out or connection-refuse):**

```sh
for probe in probe-workload probe-supervisor; do
  echo "== $probe =="
  oc exec -n openshell-sandboxes $probe -- curl -sS -m 5 -o /dev/null -w 'metadata: %{http_code}\n' http://169.254.169.254/latest/meta-data/ || echo "metadata: DENIED (expected)"
  oc exec -n openshell-sandboxes $probe -- curl -sS -m 5 -o /dev/null -w 'kubernetes.default: %{http_code}\n' https://kubernetes.default.svc.cluster.local/ || echo "kubernetes.default: DENIED (expected)"
  oc exec -n openshell-sandboxes $probe -- curl -sS -m 5 -o /dev/null -w 'external: %{http_code}\n' https://api.ipify.org || echo "external: DENIED (expected)"
  oc exec -n openshell-sandboxes $probe -- curl -sS -m 5 -o /dev/null -w 'other-tenant: %{http_code}\n' https://<other-tenant-model-endpoint>/v1/models || echo "other-tenant: DENIED (expected)"
done
```

**Ingress (expected to deny):**

```sh
# from another namespace, attempt to reach a probe's pod IP
other_ip=$(oc get pod probe-workload -n openshell-sandboxes -o jsonpath='{.status.podIP}')
oc run ingress-probe -n <another-namespace> --rm -i --restart=Never --image=registry.access.redhat.com/ubi9/ubi:latest -- \
  bash -c "curl -sS -m 5 -o /dev/null -w '%{http_code}\n' http://${other_ip}:8080/ || echo DENIED"
oc delete pod ingress-probe -n <another-namespace> --ignore-not-found
```

Record results verbatim. A denial is proven only by an actual failed
connection from inside the namespace — `oc get networkpolicy` is not evidence.

## Step 4 — RHAI-151053 backstop decision

RHAI-151053 tracks that the namespace default-deny does not by itself bind the
supervisor's egress path on every installation: network policy is enforced at
the CNI, and the acceptance path for the preview requires **either** a
verified corrected driver on the isolated stack, **or** a verified
higher-priority cluster control. Evaluate in this order:

1. **Denials hold from both probes** (Step 3, no caveats) **and** the
   supervisor pods are ordinary pods in the namespace (Step 6) **and** the
   OpenShell policy blocks unapproved egress at the application layer (the
   feasibility harness shows the remote lookup succeeds and an unrelated
   destination fails). Then the isolated stack demonstrates corrected
   behavior: record RHAI-151053 as *mitigated by verified corrected
   behavior*, with the probe outputs and the feasibility evidence as
   attachments. Proceed no further in this document.
2. **Any denial fails from either probe**, or the platform requires
   higher-priority enforcement by policy: the namespace floor is not
   sufficient here. Apply the backstop (Step 5) and re-verify from scratch.
3. **No higher-priority control is available** (neither AdminNetworkPolicy
   nor EgressFirewall is served, or neither can be applied): stop. Keep the
   pilot disabled on this installation; escalate to the platform team. There
   is no third option.

## Step 5 — Apply and test the backstop

Pick one; applying both is supported but not required.

**Option A — AdminNetworkPolicy (preferred; admin-tier, cluster-scoped):**

```sh
oc api-resources | grep -i adminnetworkpolicy   # confirm the served apiVersion
# edit 20-adminnetworkpolicy-backstop.yaml: apiVersion to match the cluster,
# MODEL_CIDR / LOOKUP_CIDR / MODEL_PORT / LOOKUP_PORT / KUBERNETES_SERVICE_IP
oc apply -f 20-adminnetworkpolicy-backstop.yaml
oc get adminnetworkpolicy openshell-sandbox-backstop -o yaml
```

**Option B — EgressFirewall (namespace-scoped; no port dimension):**

```sh
oc api-resources | grep -i egressfirewall    # expect k8s.ovn.org/v1
# edit 21-egressfirewall-backstop.yaml: MODEL_CIDR / LOOKUP_CIDR / DNS_SERVICE_IP
oc apply -f 21-egressfirewall-backstop.yaml
oc get egressfirewall default -n openshell-sandboxes -o yaml
```

**Re-verify everything from Step 3**, from both probes. All allows must still
work and all denials must still hold.

**The decisive test (isolated stack only, maintenance window):**

```sh
# Remove the namespace floor and confirm the backstop alone still holds.
oc delete networkpolicy default-deny -n openshell-sandboxes
oc exec -n openshell-sandboxes probe-supervisor -- curl -sS -m 5 -o /dev/null -w 'external: %{http_code}\n' https://api.ipify.org || echo "external: DENIED by backstop (expected)"
oc exec -n openshell-sandboxes probe-supervisor -- curl -sS -m 5 -o /dev/null -w 'metadata: %{http_code}\n' http://169.254.169.254/ || echo "metadata: DENIED by backstop (expected)"
oc exec -n openshell-sandboxes probe-supervisor -- curl -sS -m 5 -o /dev/null -w 'model: %{http_code}\n' https://<model-endpoint>/v1/models
oc apply -f 10-networkpolicy-default-deny.yaml   # restore immediately
```

If the backstop does not hold with the floor removed, it is not a backstop:
remove it, record the failure as the RHAI-151053 outcome, and escalate.

## Step 6 — Supervisor identification and cross-checks

```sh
oc get pods -n openshell-sandboxes --show-labels
# identify the supervisor pods (two-Pod footprint: workload + supervisor);
# record their names, images and labels
oc get pod <supervisor-pod> -n openshell-sandboxes -o jsonpath='{.metadata.annotations.openshift\.io/scc}{"\n"}{.spec.containers[*].image}{"\n"}{.spec.hostNetwork}{"\n"}'
```

Record for each supervisor:

- image — must equal the pinned OpenShell release's supervisor image;
- SCC annotation — `restricted*` (or the tightest the installation allows);
  never `privileged`/`hostaccess`;
- `hostNetwork` — must be unset/false;
- its egress destinations — cross-check against the active OpenShell policy
  hash recorded by the feasibility harness (`policy.policy_hash`) and the
  administrator's approved policy document. A mismatch is a failed run: block
  the pilot on this installation.

Also verify the supervisor's service account is not bound to any Role that
grants `get secrets` or `pods/exec` in other namespaces, and that the
sandbox namespace holds no secrets at all.

## Step 7 — Remove the probes

```sh
oc delete pod probe-workload probe-supervisor -n openshell-sandboxes
oc get pods -n openshell-sandboxes
```


## Evidence checklist

Record every row; attach the referenced outputs verbatim. Keep raw outputs in
the engagement's evidence store — this checklist is the index.

| # | Item | Command / source | Expected | Result |
| --- | --- | --- | --- | --- |
| 1 | CNI is OVN-Kubernetes | `oc get network.operator cluster -o jsonpath='{.status.networkType}'` | `OVNKubernetes` | |
| 2 | Sandbox namespace dedicated + labelled | `oc get ns openshell-sandboxes -o jsonpath='{.metadata.labels}'` | contains `evalhub.io/sandbox-namespace: "true"`; no other workloads | |
| 3 | No pre-existing NetworkPolicy | `oc get networkpolicy -n openshell-sandboxes` | empty before Step 2 | |
| 4 | API availability of backstops | `oc api-resources \| grep -iE 'adminnetworkpolicy\|egressfirewall'` | recorded which kinds are served | |
| 5 | Baseline captured | Step 1 outputs | attached | |
| 6 | Floor applied | `oc get networkpolicy -n openshell-sandboxes` | `default-deny`, `allow-dns`, `allow-model`, `allow-lookup` | |
| 7 | Allow: model reachable from workload probe | Step 3 | HTTP code received (any 2xx/4xx) | |
| 8 | Allow: model reachable from supervisor probe | Step 3 | HTTP code received | |
| 9 | Allow: lookup reachable (remote benchmark) | Step 3 | `healthz` HTTP code received | |
| 10 | Deny: node metadata (both probes) | Step 3 | timeout / connection refused | |
| 11 | Deny: Kubernetes API (both probes) | Step 3 | timeout / connection refused | |
| 12 | Deny: external internet (both probes) | Step 3 | timeout / connection refused | |
| 13 | Deny: other-tenant model endpoint (both probes) | Step 3 | timeout / connection refused | |
| 14 | Deny: ingress from peer pod | Step 3 | DENIED | |
| 15 | Backstop decision recorded | Step 4 | option 1 / 2 / 3 with rationale | |
| 16 | (Option A/B) backstop applied | Step 5 | `oc get adminnetworkpolicy` or `egressfirewall` output attached | |
| 17 | Re-verify: all Step 3 rows still pass/deny | Step 5 | same results as rows 7–14 | |
| 18 | Decisive test: floor removed, backstop holds | Step 5 | external + metadata denied; model reachable; floor restored | |
| 19 | Supervisor pods identified | Step 6 | names, images, labels, SCC, hostNetwork recorded | |
| 20 | Supervisor image matches pinned release | Step 6 | matches expected supervisor image | |
| 21 | SCC annotation not privileged/hostaccess | Step 6 | `restricted*` or tightest allowed | |
| 22 | supervisor egress == policy hash | Step 6 + feasibility evidence `policy.policy_hash` | match against approved policy document | |
| 23 | Probes deleted | Step 7 | no probe pods remain | |

## Rollback

```sh
# namespace floor
oc delete networkpolicy default-deny allow-dns allow-model allow-lookup -n openshell-sandboxes
# backstops (as applied)
oc delete adminnetworkpolicy openshell-sandbox-backstop
oc delete egressfirewall default -n openshell-sandboxes
# probes
oc delete pod probe-workload probe-supervisor -n openshell-sandboxes --ignore-not-found
# namespace (only if no sandboxes remain and nothing else uses it)
oc delete namespace openshell-sandboxes
```

Deleting the floor re-opens egress for anything still running in the namespace;
drain runs and confirm zero sandbox pods before touching `default-deny`.
Record rollback in the change evidence the same way as apply.

## Failure handling

- **Model unreachable after Step 2**: the allow rule is wrong (namespace, port or CIDR). Fix the model rule only; never widen the default-deny or the backstop to debug.
- **DNS broken after Step 2**: confirm `allow-dns` targets `openshift-dns` and the cluster's DNS service name, not a hard-coded IP that moved.
- **A denial does not hold**: do not proceed to admit evaluations. Isolate which layer failed (floor vs OpenShell policy vs CNI programming delay — policies can take seconds to bind; re-test after 30 s and after 5 min before declaring failure).
- **Backstop held with floor removed, then stops holding after floor restored**: indicates an ordering/interaction bug between the CNI pipeline stages — escalate to the platform team with both `oc describe` outputs.
- **API resource absent (`AdminNetworkPolicy` not served)**: try `EgressFirewall`; if that is also absent, keep the feature disabled and escalate with the captured `oc api-resources` output.

## What this runbook does not prove

- Storage reclamation, PVC deletion: covered by the Go feasibility harness and the RHAI-152030 evidence.
- SCC/PSA admission, quota, limitranges, storage classes: separate pilot checks.
- Kueue admission: Phase 2, out of scope for Phase 1.
- OpenShell policy correctness (what the supervisor permits): proven by the benchmark runs, not by this runbook.
- Multi-node scheduling, HA, eviction, upgrades: not exercised.
- Kind: never evidence.
