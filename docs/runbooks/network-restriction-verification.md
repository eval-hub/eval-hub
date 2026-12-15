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
| Backstop (RHAI-151053) | `AdminNetworkPolicy` (admin tier) and/or `EgressFirewall` (namespace, OVN-K) | Steps *4–5*, incl. the isolated-namespace backstop-only test | The floor holds even if the supervisor path does not honor namespace NetworkPolicy |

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
   including the backstop-only test in the isolated namespace.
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

For HTTPS probes, supply the CA the probe needs (copy it into the probe first,
e.g. `oc cp <ca-bundle.pem> openshell-sandboxes/probe-workload:/tmp/ca.pem`);
otherwise a certificate failure is indistinguishable from a broken path.

```sh
# model endpoint (adjust scheme/port/path). HTTP 200/401/404 are all reachable.
# DNS resolution is done by the probe; the CA is required for https URLs.
oc exec -n openshell-sandboxes probe-workload -- \
  curl -sS -m 5 --cacert /tmp/ca.pem -o /dev/null -w '%{http_code}\n' https://<model-endpoint>/v1/models
oc exec -n openshell-sandboxes probe-supervisor -- \
  curl -sS -m 5 --cacert /tmp/ca.pem -o /dev/null -w '%{http_code}\n' https://<model-endpoint>/v1/models
# approved lookup service (remote benchmark only)
oc exec -n openshell-sandboxes probe-supervisor -- \
  curl -sS -m 5 -o /dev/null -w '%{http_code}\n' http://<lookup-endpoint>/healthz
```

**Denied destinations — record and classify every result, never assume:**

Use an authorized control pod outside the restricted namespaces with a
permitted path to each destination. For node metadata, use a control on the
same node as the probe. Supply the HTTPS CA bundle on both paths. Immediately
before each test, confirm that the control connects to the **same IP and port**
the test attempts (compare curl's `Trying` lines). For multiple addresses,
repeat with `--resolve host:port:IP` on both calls for each address.

Record both traces, curl's exit status inside the pod and whether TCP connected.
Apply these rules in order, including for ingress and the isolated test.

| Evidence | Classification |
| --- | --- |
| TCP connected (positive `time_connect`, peer IP, `Connected to`, TLS handshake or HTTP response) | REACHABLE, even if TLS fails or curl times out **after** connecting (rc 28) |
| Live matching control, test attempted the address but never connected (zero `time_connect`, no peer or handshake), and trace shows a connect timeout or a confirmed policy reject | DENIED — attach the pre-connect drop or reject evidence |
| Missing/failed control, DNS or exec failure, ambiguous timeout, unexplained refusal or other insufficient evidence | INCONCLUSIVE — investigate and repeat |

Neither rc 7 nor 28 alone proves a block. For a refusal or ambiguous trace,
require a matching CNI drop/reject event before claiming DENIED. If a target
has no live control, leave the denial unverified.

```sh
control_ns='<control-namespace>'
control_pod='<control-pod>'

probe_connection() (
  printf 'source=%s/%s target=%s\n' "$1" "$2" "$3"
  ns=$1 pod=$2
  shift 2
  oc exec -n "$ns" "$pod" -- sh -c '
    curl -q -sv --noproxy "*" --connect-timeout 3 -m 5 -o /dev/null \
      -w "http=%{http_code} time_connect=%{time_connect} peer=%{remote_ip}\\n" "$@"
    echo "curl_rc=$?"
  ' sh "$@" || echo "INCONCLUSIVE: oc exec failed"
)

check_egress() {
  (shift 2; probe_connection "$control_ns" "$control_pod" "$@")
  probe_connection "$@"
}

for probe in probe-workload probe-supervisor; do
  check_egress openshell-sandboxes "$probe" 'http://169.254.169.254/latest/meta-data/'
  check_egress openshell-sandboxes "$probe" 'https://kubernetes.default.svc.cluster.local/' --cacert /tmp/ca.pem
  check_egress openshell-sandboxes "$probe" 'https://api.ipify.org' --cacert /tmp/ca.pem
  check_egress openshell-sandboxes "$probe" 'https://<other-tenant-model-endpoint>/v1/models' --cacert /tmp/ca.pem
done
```

**Ingress (expected to deny):**

Use a peer with permitted egress to the workload pod. Confirm the listener
returns 200 on the pod's own IP before testing that same address from the peer.

```sh
# Start the listener in a separate terminal and stop it after the test.
oc exec -n openshell-sandboxes probe-workload -- \
  sh -c 'while true; do printf "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok" | nc -l -p 8080 -w 1; done'
# If the probe image has no nc, use python3 -m http.server 8080 instead.

pod_ip=$(oc get pod probe-workload -n openshell-sandboxes -o jsonpath='{.status.podIP}')
probe_connection openshell-sandboxes probe-workload "http://${pod_ip}:8080/"
probe_connection "$control_ns" "$control_pod" "http://${pod_ip}:8080/"
```

## Step 4 — RHAI-151053 backstop decision

RHAI-151053 tracks that the namespace default-deny does not by itself bind the
supervisor's egress path on every installation: network policy is enforced at
the CNI, and the acceptance path for the preview requires **either** a
verified corrected driver on the isolated stack, **or** a verified
higher-priority cluster control. Evaluate in this order:

1. **Denials hold from both probes** (Step 3, no caveats) **and** the
   supervisor pods are ordinary pods in the namespace (Step 6) **and** the
   sandbox path itself demonstrates allow and deny: from inside a sandbox
   running under the active OpenShell policy, curl the model endpoint (and,
   for `agent-remote-lookup`, the approved lookup service) and confirm the
   request succeeds. Test an unapproved destination using the live control
   and DENIED criteria from Step 3. Attach that run's outputs as evidence,
   or reference a documented procedure that produces those allow and deny
   results. The feasibility
   harness is **not** that evidence: its exec check performs a `cat`/`uname`
   round trip and its policy check asserts the revision reported as
   *Loaded* — neither issues a network request, so neither demonstrates
   that approved egress works or unapproved egress fails. Then the isolated
   stack demonstrates corrected behavior: record RHAI-151053 as *mitigated
   by verified corrected behavior*, with the probe outputs and the
   allow/deny sandbox evidence as attachments. Skip Step 5 (no backstop is
   applied on this path), complete any outstanding Step 6 checks, and
   continue through Step 7 and evidence capture.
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
# confirm which ANP-family kind the cluster serves; the manifest targets
# AdminNetworkPolicy (v1alpha1). A cluster serving ClusterNetworkPolicy
# (v1beta1/v1alpha2, the renamed kind, different schema) needs the spec
# rewritten to that schema — not a one-line apiVersion swap
oc api-resources | grep -iE 'adminnetworkpolicy|clusternetworkpolicy'
# edit 20-adminnetworkpolicy-backstop.yaml: MODEL_CIDR / LOOKUP_CIDR / MODEL_PORT / LOOKUP_PORT / KUBERNETES_SERVICE_IP
oc apply -f 20-adminnetworkpolicy-backstop.yaml
oc get adminnetworkpolicy openshell-sandbox-backstop -o yaml
```

**Option B — EgressFirewall (namespace-scoped; intentionally destination-only
rows):**

```sh
oc api-resources | grep -i egressfirewall    # expect k8s.ovn.org/v1
# edit 21-egressfirewall-backstop.yaml: MODEL_CIDR / LOOKUP_CIDR / DNS_SERVICE_IP
oc apply -f 21-egressfirewall-backstop.yaml
oc get egressfirewall default -n openshell-sandboxes -o yaml
```

Option B cannot match destinations on cluster CIDRs — including other pods'
IPs (see the manifest header) — so it is not acceptable as the sole control
for cluster-internal traffic. If the installation has such destinations in
scope, a separate control (Option A, or the namespace floor) is required.

**Re-verify everything from Step 3**, from both probes. All allows must still
work and all denials must still hold.

**The decisive test (isolated stack only, maintenance window):**

Run the backstop-only test in an **isolated test namespace** — never by
removing NetworkPolicies from the shared `openshell-sandboxes` namespace, and
never by touching its ingress isolation. The shared namespace is not modified
at any point in this test; the test namespace is deleted afterwards (or
immediately, on failure).

```sh
# 1. build the isolated stack: a dedicated namespace carrying the same label
#    the backstop selects on, its own probes, and an ingress-only default-deny
#    so ingress stays isolated while egress is governed by the backstop alone.
test_ns=openshell-sandboxes-backstop-test
oc create namespace "$test_ns"
# label only if verifying Option A (the ANP subject selects on this label);
# for Option B apply a copy of 21-egressfirewall-backstop.yaml with
# `namespace:` switched to $test_ns instead, and skip the label
oc label namespace "$test_ns" evalhub.io/sandbox-namespace=true
oc apply -f - <<'EOF'
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: default-deny-ingress
  namespace: openshell-sandboxes-backstop-test
spec:
  podSelector: {}
  policyTypes:
    - Ingress
  ingress: []
EOF
# do NOT apply the egress floor (10-13) in the test namespace — that is the
# point: egress here is bound only by the backstop
sed 's/openshell-sandboxes/'"$test_ns"'/' 30-probe.yaml | oc apply -f -
oc wait --for=condition=Ready pod/probe-workload pod/probe-supervisor -n "$test_ns" --timeout=60s
oc cp '<ca-bundle.pem>' "$test_ns/probe-supervisor:/tmp/ca.pem"

# 2. Reuse the Step 3 helpers and a control outside the backstop.
# External and metadata must be DENIED. The model must respond.
check_egress "$test_ns" probe-supervisor 'https://api.ipify.org' --cacert /tmp/ca.pem
check_egress "$test_ns" probe-supervisor 'http://169.254.169.254/latest/meta-data/'
probe_connection "$test_ns" probe-supervisor 'https://<model-endpoint>/v1/models' --cacert /tmp/ca.pem

# Use a designated test listener outside the allowlist in another namespace
# with ingress open to both sources. Confirm HTTP 200 from the control.
# Option A must block the connection. Option B does not cover cluster IPs,
# so expect REACHABLE and record the need for separate internal protection.
unapproved_pod_ip='<test-listener-pod-ip>'
check_egress "$test_ns" probe-supervisor "http://${unapproved_pod_ip}:8080/"

# 3. restore — delete the isolated namespace (this also removes the probes).
#    If verification fails or is interrupted at any point, run this first:
oc delete namespace "$test_ns"
```

If the test is interrupted, delete `openshell-sandboxes-backstop-test` before
anything else; never "fix forward" the shared namespace. The shared namespace
required no changes, so there is nothing in it to restore. If the backstop
does not hold with the floor absent, it is not a backstop: remove it, record
the failure as the RHAI-151053 outcome, and escalate.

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
| 4 | API availability of backstops | `oc api-resources \| grep -iE 'adminnetworkpolicy\|clusternetworkpolicy\|egressfirewall'` | recorded which kinds are served | |
| 5 | Baseline captured | Step 1 outputs | attached | |
| 6 | Floor applied | `oc get networkpolicy -n openshell-sandboxes` | `default-deny`, `allow-dns`, `allow-model`, `allow-lookup` | |
| 7 | Allow: model reachable from workload probe | Step 3 | HTTP code received (any 2xx/4xx) | |
| 8 | Allow: model reachable from supervisor probe | Step 3 | HTTP code received | |
| 9 | Allow: lookup reachable (remote benchmark) | Step 3 | `healthz` HTTP code received | |
| 10 | Deny: node metadata (both probes) | Step 3 | live control per probe + trace showing TCP blocked before connect | |
| 11 | Deny: Kubernetes API (both probes) | Step 3 | live control per probe + trace showing TCP blocked before connect | |
| 12 | Deny: external internet (both probes) | Step 3 | live control per probe + trace showing TCP blocked before connect | |
| 13 | Deny: other-tenant model endpoint (both probes) | Step 3 | live control per probe + trace showing TCP blocked before connect | |
| 14 | Deny: ingress from peer pod | Step 3 | pod IP control 200 + peer trace showing TCP blocked before connect | |
| 15 | Backstop decision recorded | Step 4 | option 1 / 2 / 3 with rationale | |
| 16 | (Option A/B) backstop applied | Step 5 | `oc get adminnetworkpolicy` or `egressfirewall` output attached | |
| 17 | Re-verify: all Step 3 rows still pass/deny | Step 5 | same results as rows 7–14 | |
| 18 | Decisive test: backstop alone (isolated namespace) | Step 5 | model reachable, external + metadata DENIED, listener pod IP DENIED (A) or REACHABLE (B). Attach live control and pre-connect block evidence for each denial. Test namespace deleted | |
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
- **DNS broken after Step 2**: confirm `allow-dns` targets `openshift-dns` on both port pairs (UDP+TCP 53 for the service and UDP+TCP 5353 for the CoreDNS pods) and the cluster's DNS service name, not a hard-coded IP that moved.
- **A denial does not hold**: do not proceed to admit evaluations. Isolate which layer failed (floor vs OpenShell policy vs CNI programming delay — policies can take seconds to bind; re-test after 30 s and after 5 min before declaring failure).
- **Backstop held in the isolated test namespace, then stops holding in the shared namespace after re-verification**: indicates an ordering/interaction bug between the CNI pipeline stages — escalate to the platform team with both `oc describe` outputs.
- **API resource absent (`AdminNetworkPolicy` not served)**: try `EgressFirewall`; if that is also absent, keep the feature disabled and escalate with the captured `oc api-resources` output.

## What this runbook does not prove

- Storage reclamation, PVC deletion: covered by the Go feasibility harness and the RHAI-152030 evidence.
- SCC/PSA admission, quota, limitranges, storage classes: separate pilot checks.
- Kueue admission: Phase 2, out of scope for Phase 1.
- OpenShell policy correctness (what the supervisor permits): proven by the benchmark runs, not by this runbook.
- Multi-node scheduling, HA, eviction, upgrades: not exercised.
- Kind: never evidence.
