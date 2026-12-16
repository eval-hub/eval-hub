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

## Qualification decision

Keep admission disabled until both layers pass on the target nodes.

1. The cluster restricts actual supervisor connections, including internal
   and external destinations. Workloads retain only their paired control
   connection. The [pinned driver](https://github.com/ai-openshell/OpenShell/blob/v0.1.12/crates/openshell-driver-kubernetes/src/isolation.rs#L182-L200)
   adds an allow-all supervisor rule. [NetworkPolicies are additive](https://kubernetes.io/docs/concepts/services-networking/network-policies/#the-two-sorts-of-pod-isolation).
   On an affected driver, namespace default-deny alone **fails preflight**.
2. OpenShell mediates requests from the sandbox. On the same nodes in the
   same workspace, run fresh sandboxes sequentially. Both profiles must reach
   the model. Only `model-and-lookup` may reach the lookup service.

A denial in the agent proves nothing about the supervisor's independent
network access. A healthy probe or a loaded policy alone cannot qualify either layer.

## Prerequisites

- Dedicated sandbox namespace from `00-sandbox-namespace.yaml`, shared with
  nothing else (no launcher, no system components, no tenant workloads).
- Cluster-admin (or a delegated admin binding) for the backstop step;
  namespace-scoped `admin` for the floor steps.
- OVN-Kubernetes as the cluster CNI. Verify: `oc get network.config/cluster -o jsonpath='{.status.networkType}'` → `OVNKubernetes`.
- `oc` 4.14+ on PATH, authenticated, and the ability to create pods in the
  namespace.
- The approved destinations recorded in the benchmark onboarding binding:
  model endpoint (namespace+port or CIDR), lookup endpoint (namespace+port or
  CIDR). The caller never supplies these.
- Use shared workspace mode with dedicated supervisors and runtime-initiated
  control. For other topologies, stop and review the actual driver paths first.
- Arrange an approved diagnostic method in the real supervisor's network
  namespace. Use a platform-managed diagnostic container attached to that
  pod if its image lacks the tools. Keep credentials and mounts out of the
  diagnostic container. If this path is unavailable, mark the check blocked.
- Use only isolated qualification sandboxes with synthetic tasks, no production
  credentials and no tenant workloads. Reserve unique names and supervise cleanup.

## Fill in the destinations

Record these before applying anything:

```sh
# DNS service cluster IP for the EgressFirewall row
oc get svc -n openshift-dns dns-default -o jsonpath='{.spec.clusterIP}'
# Kubernetes API service cluster IP for the AdminNetworkPolicy deny row
oc get svc kubernetes -n default -o jsonpath='{.spec.clusterIP}'
# Model endpoint (in-cluster serving namespace selector or external CIDR)
oc get svc -n "${model_ns:?}" "${model_service:?}" -o jsonpath='{.spec.clusterIP}'
# Lookup endpoint (in-cluster namespace selector or external CIDR)
oc get svc -n "${lookup_ns:?}" "${lookup_service:?}" -o jsonpath='{.spec.clusterIP}'
```

Record the gateway Service, its backend port and the driver's TCP
`boundary_port`. For each in-cluster endpoint, confirm the Service selector,
EndpointSlice addresses, backend ports and actual pod labels. Match both
namespace and pod labels. Confirm the DNS pod selector too. Review all
examples in 11–14 and 20 against the approved bindings. For external
services use the same approved CIDRs in both layers. Do not apply unedited
templates. Verify the served API and use `oc apply --dry-run=server` before applying.

## Step 1 — Baseline capture

```sh
oc version
oc get ns openshell-sandboxes -o jsonpath='{.metadata.labels}'
oc get networkpolicy -n openshell-sandboxes -o name
oc get adminnetworkpolicy -o custom-columns=NAME:.metadata.name,UID:.metadata.uid
oc get egressfirewall default -n openshell-sandboxes --ignore-not-found -o yaml
oc get pods -n openshell-sandboxes --show-labels
oc get secrets -n openshell-sandboxes -o custom-columns=NAME:.metadata.name,UID:.metadata.uid
```

Record the redacted outputs in the evidence checklist. If an unrelated
NetworkPolicy already exists in the namespace, stop and reconcile it with the
namespace owner before proceeding.

Record whether the list contains `openshell-sandbox-backstop`. If it does
or the list fails, leave existing policies untouched, skip creation of
manifest 20 and consult the platform owner before Step 5.

Save the original firewall YAML privately, including its UID and ordered
`spec.egress` rules. Record absence only if the command succeeds with empty
output. If the API is unavailable or the read fails, skip manifest 21.
Leave an existing firewall untouched. If adding the optional firewall to an
empty baseline, use `oc create` and record the created UID for rollback.

## Step 2 — Apply the namespace floor

```sh
cd docs/manifests/network-restriction
oc apply -f 10-networkpolicy-default-deny.yaml
oc apply -f 11-networkpolicy-allow-dns.yaml
oc apply -f 12-networkpolicy-allow-model.yaml
oc apply -f 13-networkpolicy-allow-lookup.yaml
oc apply -f 14-networkpolicy-allow-gateway.yaml
oc get networkpolicy -n openshell-sandboxes -o yaml
```

`oc get networkpolicy` listing the objects is configuration, not enforcement;
repeat the checks after the driver has created its own policies.

## Step 3 — Establish controls and classify results

```sh
oc apply -f 30-probe.yaml
oc wait --for=condition=Ready pod/probe-workload pod/probe-supervisor -n openshell-sandboxes --timeout=60s
```

These ordinary pods have neither upstream allowances nor driver labels.
Use them only for default-deny and ingress controls. Do not add a driver
label to a probe. Neither pod substitutes for the real supervisor.
Expect DNS to be blocked here. Use literal IPs or `--resolve` with the same
verified backend on both paths. Use the actual supervisor for positive tests.

**Denied destinations — record and classify every result, never assume:**

Use an authorized control pod outside the restricted namespaces with a
permitted path to each destination. For node metadata, use a control on the
same node as each probe. Set `metadata_selector` to the label selector for
approved metadata controls in `control_ns`, one running pod per node. Set
`ipv6_enabled` to `yes` or `no` for the installation. Record each address
family separately and justify any inapplicable IPv6 checks.
Supply the HTTPS CA bundle on both paths. Immediately
before each test, confirm that the control connects to the **same IP and port**
the test attempts (compare curl's `Trying` lines). For multiple addresses,
repeat with `--resolve host:port:IP` on both calls for each address.

Record both traces, curl's exit status inside the pod and whether TCP connected.
Apply these rules in order, including for ingress and the isolated test.

| Evidence | Classification |
| --- | --- |
| TCP connected (positive `time_connect`, peer IP, `Connected to`, TLS handshake or HTTP response) | REACHABLE, even if TLS fails or curl times out **after** connecting (rc 28) |
| Live matching control (for ingress, a separately allowed external pod), test attempted the address but never connected (zero `time_connect`, no peer or handshake), and trace shows a connect timeout or a confirmed policy reject | DENIED — attach the pre-connect drop or reject evidence |
| Missing/failed control, DNS or exec failure, ambiguous timeout, unexplained refusal or other insufficient evidence | INCONCLUSIVE — investigate and repeat |

Neither rc 7 nor 28 alone proves a block. For a refusal or ambiguous trace,
require a matching CNI drop/reject event before claiming DENIED. If a target
has no live control, leave the denial unverified.

```sh
: "${control_ns:?set control namespace}" "${control_pod:?set control pod}"

probe_connection() (
  printf 'source=%s/%s target=%s\n' "$1" "$2" "$3"
  ns=$1 pod=$2
  shift 2
  # Set supervisor_container only for the real supervisor diagnostic path.
  if [ "$ns/$pod" = "openshell-sandboxes/${supervisor_pod:-}" ]; then
    set -- -c "${supervisor_container:?set the diagnostic container}" -- sh -c "$probe_script" sh "$@"
  else
    set -- -- sh -c "$probe_script" sh "$@"
  fi
  oc exec -n "$ns" "$pod" "$@" || echo "INCONCLUSIVE: oc exec failed"
)

probe_script='
    curl -q -sv --noproxy "*" --connect-timeout 3 -m 5 -o /dev/null \
      -w "http=%{http_code} time_connect=%{time_connect} peer=%{remote_ip}\\n" "$@"
    echo "curl_rc=$?"
  '

check_egress() {
  (shift 2; probe_connection "$control_ns" "$control_pod" "$@")
  probe_connection "$@"
}

check_metadata() (
  node=$(oc get pod -n "$1" "$2" -o jsonpath='{.spec.nodeName}') || exit 1
  control_pod=$(oc get pods -n "$control_ns" -l "${metadata_selector:?set control selector}" \
    --field-selector "spec.nodeName=${node:?unscheduled probe},status.phase=Running" \
    -o jsonpath='{.items[*].metadata.name}') || exit 1
  case "$control_pod" in
    ''|*' '*) echo "INCONCLUSIVE: expected one metadata control on $node"; exit 1 ;;
  esac
  check_egress "$1" "$2" 'http://169.254.169.254/latest/meta-data/'
  case ${ipv6_enabled:?set yes or no} in
    yes) check_egress "$1" "$2" 'http://[fd00:ec2::254]/latest/meta-data/' ;;
    no) echo "IPv6 disabled" ;;
    *) exit 1 ;;
  esac
)

for probe in probe-workload probe-supervisor; do
  check_egress openshell-sandboxes "$probe" "http://${listener_ip:?set live control pod IP}:8080/"
done
```

**Ingress (expected to deny):**

Use two external pods with verified egress to the probe IP and port. Create
a temporary ingress NetworkPolicy selecting only `evalhub.io/probe: workload`
in `openshell-sandboxes`. Allow TCP 8080 from a single peer combining the
`control_ns` namespace selector and a pod selector unique to `control_pod`.
Verify the denied pod is outside that allowance. Require HTTP 200 from the
local and external controls and correlate the denied request with an ingress
drop. Remove the temporary policy immediately after testing, even on failure.

```sh
# Start the listener in a separate terminal and stop it after the test.
oc exec -n openshell-sandboxes probe-workload -- \
  sh -c 'while true; do printf "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok" | nc -l -p 8080 -w 1; done'
# If the probe image has no nc, use python3 -m http.server 8080 instead.

pod_ip=$(oc get pod probe-workload -n openshell-sandboxes -o jsonpath='{.status.podIP}')
probe_connection openshell-sandboxes probe-workload "http://${pod_ip}:8080/"
probe_connection "$control_ns" "$control_pod" "http://${pod_ip}:8080/"
probe_connection "${denied_ns:?set peer namespace}" "${denied_pod:?set denied peer}" "http://${pod_ip}:8080/"
```

## Step 4 — RHAI-151053 backstop decision

Create an idle qualification sandbox and keep it alive for inspection.
Capture the policies **after** the driver has reconciled the sandbox.
Identify both pods by sandbox UID, generation, pair and role. Record node
names, pod UIDs, namespace, images, SCC, service accounts and network mode.

```sh
oc get pods -n openshell-sandboxes -o wide --show-labels
oc get networkpolicy -n openshell-sandboxes -o yaml
oc api-resources | grep -iE 'adminnetworkpolicy|clusternetworkpolicy|egressfirewall'
```

Inspect all egress rules selecting the real supervisor. An unrestricted
egress rule (including `egress: [{}]`) disqualifies the namespace floor.
Capture the failed preflight and independent supervisor test results from
Step 6 before adding the backstop, when permitted on the isolated stack.
Do not start a benchmark on an unprotected installation. Delete the
preflight sandbox through the gateway after collecting the baseline. Verify
its resources are gone before changing policies or starting another run.

- **Affected driver or mandatory admin control.** Proceed to Step 5. An
  EgressFirewall alone cannot restrict internal pod destinations and a
  namespace allow-all cannot be canceled by another namespace policy.
- **Corrected driver.** Record the installed build and effective rules.
  Skip Step 5 only when no unrestricted allowance exists and cluster policy
  permits it. Require every Step 6 check before claiming mitigation.
- **Unknown or untestable enforcement.** Stop, clean up and leave admission disabled.

## Step 5 — Apply and verify the higher-priority control

The example uses `AdminNetworkPolicy` v1alpha1. If only ClusterNetworkPolicy
is served, obtain a reviewed equivalent in that schema. Changing only the API
version is insufficient. Verify priority against other admin policies.
If no independent control covers internal **and** external destinations on an
affected driver, stop. The optional EgressFirewall in 21 can supplement the
admin policy for external destinations only.

```sh
# Only after confirmed absence in Step 1. Record the UID returned by create.
oc create --dry-run=server -f 20-adminnetworkpolicy-backstop.yaml &&
  oc create -f 20-adminnetworkpolicy-backstop.yaml -o jsonpath='{.metadata.uid}{"\n"}'
oc get adminnetworkpolicy openshell-sandbox-backstop -o yaml
```

The admin policy passes the runtime-to-supervisor control port to the
driver's per-pair policy. It also passes supervisor-to-gateway traffic,
DNS and approved upstream endpoints. Verify that only the matching pair
has a lower-tier control allowance. Repeat Step 3 and require a fresh
sandbox lifecycle in Step 6.

**The decisive test (isolated stack only, maintenance window):**

Run the backstop-only test in an **isolated test namespace** — never by
removing NetworkPolicies from the shared `openshell-sandboxes` namespace, and
never by touching its ingress isolation. Use a temporary namespace and remove it on exit.

```sh
# Use a unique namespace. Abort if creation fails. Keep the shared floor intact.
(
  set -eu
  test_ns=$(oc create -f - -o jsonpath='{.metadata.name}' <<'EOF'
apiVersion: v1
kind: Namespace
metadata:
  generateName: openshell-backstop-test-
  labels:
    evalhub.io/sandbox-namespace: "true"
EOF
  )
  : "${test_ns:?namespace creation failed}"
  echo "Temporary namespace $test_ns"
  trap 'oc delete namespace "$test_ns"' EXIT
  trap 'exit 1' HUP INT TERM
  oc apply -f - <<EOF
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: default-deny-ingress
  namespace: $test_ns
spec:
  podSelector: {}
  policyTypes: [Ingress]
  ingress: []
EOF
  sed "s/namespace: openshell-sandboxes/namespace: $test_ns/" 30-probe.yaml | oc apply -f -
  oc wait --for=condition=Ready pod/probe-supervisor -n "$test_ns" --timeout=60s
  oc cp "${ca_bundle:?set local CA path}" "$test_ns/probe-supervisor:/tmp/ca.pem"
  oc get networkpolicy -n "$test_ns" -o yaml
  check_egress "$test_ns" probe-supervisor 'https://api.ipify.org' --cacert /tmp/ca.pem
  check_metadata "$test_ns" probe-supervisor
  check_egress "$test_ns" probe-supervisor "http://${listener_ip}:8080/"
  probe_connection "$test_ns" probe-supervisor "${model_url:?set approved model URL}" --cacert /tmp/ca.pem
)
```

Verify that no egress NetworkPolicy selected these probes. Require model
reachability and confirmed denials for external, metadata and listener
destinations. An inconclusive result blocks qualification. Confirm deletion
of the generated namespace even after an interruption. If the test fails,
keep the pilot disabled and escalate to the platform team.

## Step 6 — Verify the installed stack with live sandboxes

### Independent supervisor checks

Repeat Step 4's inventory for each fresh sandbox. Verify the supervisor's
pinned image, restricted SCC, `hostNetwork: false`, and the actual
NetworkPolicies and admin policies selecting its pod. Confirm the diagnostic
container shares that pod's network namespace. Set `supervisor_pod` and
`supervisor_container` to those verified names. Supply the CA on both paths. Set `model_url`, `lookup_health_url` and
`other_tenant_url` to the approved read-only test URLs without credentials.

```sh
oc get pod -n openshell-sandboxes "$supervisor_pod" -o wide --show-labels
probe_connection openshell-sandboxes "$supervisor_pod" "$model_url" --cacert /tmp/ca.pem
probe_connection openshell-sandboxes "$supervisor_pod" "$lookup_health_url" --cacert /tmp/ca.pem
check_egress openshell-sandboxes "$supervisor_pod" "http://${listener_ip}:8080/"
check_egress openshell-sandboxes "$supervisor_pod" 'https://api.ipify.org' --cacert /tmp/ca.pem
check_egress openshell-sandboxes "$supervisor_pod" 'https://kubernetes.default.svc/' --cacert /tmp/ca.pem
check_metadata openshell-sandboxes "$supervisor_pod"
check_egress openshell-sandboxes "$supervisor_pod" "$other_tenant_url" --cacert /tmp/ca.pem
```

Require approved model and lookup reachability and confirmed denials for
every other test above. Repeat for IPv6 where enabled. Use a live internal
listener outside the approved labels on the same backend port to check peer selectivity. Verify the
workload's direct network path separately using approved pod-level diagnostics
or CNI evidence. It must have no direct DNS, gateway, model, lookup or other
upstream access. Confirm the driver allows only the paired control connection.

### Benchmark checks

Run the [feasibility harness](../../tests/feasibility/openshell/README.md)
after the final policies are in place, with verified TLS, a non-admin
workspace member, the sandbox namespace and its verified `--kube-context`.
Set `--denied-workspace` to a separate test workspace the caller cannot
access. Verify its existence independently with the administrator. Require
`non_admin_verified` to be true in the caller evidence. Require Ready, a loaded sandbox revision
matching the effective policy version and hash, successful exec, confirmed
deletion and storage checks. The `cat` and `uname` commands do not test network access.
Keep RHAI-152030 qualification blocked until separate evidence confirms
distinct create and execution `request_id` values on the wire. The harness
records local correlation UUIDs only.

Then run the two profiles sequentially on the same nodes in the same workspace.
Keep each sandbox available until its live evidence is collected. Compare
each active revision and effective hash with the administrator-approved
effective policy for that profile. A source file digest alone is insufficient.
Use the actual agent execution path under that policy to verify the matrix.
Use the same approved client, destination and operation for the lookup check
under both profiles. Require a positive control and correlated policy denial
for model-only lookup. A local benchmark that never attempts lookup proves
nothing about denial.

| Operation | model-only | model-and-lookup |
| --- | --- | --- |
| Approved model inference | succeeds | succeeds |
| Approved remote lookup | denied | succeeds |
| Other tenant, unrelated internal and external destinations, API and metadata | denied | denied |

Record each decision, source identity, node, destination and redacted
result. An unreachable service without denial evidence is inconclusive.

### Bootstrap Secrets and access

The [v0.1.12 driver](https://github.com/ai-openshell/OpenShell/blob/v0.1.12/crates/openshell-driver-kubernetes/README.md#L176-L188)
uses two immutable bootstrap Secrets per dedicated sandbox generation.
Inventory metadata only. Never collect Secret data or bearer tokens.

```sh
oc get secrets -n openshell-sandboxes -o custom-columns='NAME:.metadata.name,UID:.metadata.uid,OWNER:.metadata.ownerReferences[*].uid,IMMUTABLE:.immutable'
```

Compare with the pre-create inventory. Match the two expected Secrets to
the current generation, owners and approved mount consumers. Confirm
supervisor-only material is inaccessible to workload code. Reject unrelated
Secrets, unexpected mounts, and service-account access to other namespaces'
Secrets or pod execution. After deletion verify reclamation by recorded UID
before starting the next run. Stop if ownership or reclamation is uncertain.

## Step 7 — Clean up

Delete each test sandbox through the gateway. Confirm absence of its pods,
bootstrap Secrets, PVCs and backing storage before releasing the reservation.

```sh
oc delete pod probe-workload probe-supervisor -n openshell-sandboxes --ignore-not-found
oc get pods -n openshell-sandboxes
```

## Evidence checklist

Record every applicable row and attach redacted outputs. Keep raw outputs in
the engagement's evidence store — this checklist is the index.

| # | Item | Command / source | Expected | Result |
| --- | --- | --- | --- | --- |
| 1 | CNI is OVN-Kubernetes | `oc get network.config/cluster -o jsonpath='{.status.networkType}'` | `OVNKubernetes` | |
| 2 | Sandbox namespace dedicated + labelled | `oc get ns openshell-sandboxes -o jsonpath='{.metadata.labels}'` | contains `evalhub.io/sandbox-namespace: "true"`; no other workloads | |
| 3 | No pre-existing NetworkPolicy | `oc get networkpolicy -n openshell-sandboxes` | empty before Step 2 | |
| 4 | API availability of backstops | `oc api-resources \| grep -iE 'adminnetworkpolicy\|clusternetworkpolicy\|egressfirewall'` | recorded which kinds are served | |
| 5 | Baseline captured | Step 1 outputs | attached | |
| 6 | Namespace policies | Step 2 | default-deny and four supervisor-only allows | |
| 7 | Default-deny controls and ingress | Step 3 | live listener and confirmed blocks | |
| 8 | Driver-generated rules | Step 4 | post-create selectors and preflight decision recorded | |
| 9 | Backstop on affected driver | Step 5 | independent internal and external enforcement | |
| 10 | Backstop alone | Step 5 | model reachable, external and listener blocked, separate IPv4/IPv6 metadata results, temporary namespace deleted | |
| 11 | Supervisor and workload identities | Step 6 | pinned image, UIDs, SCC, network mode, nodes | |
| 12 | Supervisor allows | Step 6 | model, lookup, gateway and DNS work | |
| 13 | Supervisor denials | Step 6 | internal, external, other tenant, API and IPv4/IPv6 metadata confirmed independently | |
| 14 | Workload isolation | Step 6 | only paired control connection permitted directly | |
| 15 | Fresh sandbox lifecycle | Step 6 | User membership, control workspace denial, Ready, active policy, exec, deletion and storage pass | |
| 16 | Both agents | Step 6 | full matrix on same nodes, verified effective hashes | |
| 17 | Bootstrap Secrets | Step 6 | ownership, access and reclamation verified | |
| 18 | Cleanup | Step 7 | test sandboxes, storage and probes removed | |

## Rollback

Drain all runs and confirm zero sandbox pods before removing any controls.

```sh
# namespace floor
oc delete networkpolicy default-deny allow-dns allow-model allow-lookup allow-gateway -n openshell-sandboxes
# probes
oc delete pod probe-workload probe-supervisor -n openshell-sandboxes --ignore-not-found
```

Only if Step 1 recorded absence and Step 5 created the backstop, use the
UID from that create response. A UID mismatch stops deletion. Leave any
replacement in place.

```sh
oc delete --raw=/apis/policy.networking.k8s.io/v1alpha1/adminnetworkpolicies/openshell-sandbox-backstop -f - <<EOF
{"apiVersion":"v1","kind":"DeleteOptions","preconditions":{"uid":"${backstop_uid:?set recorded Step 5 UID}"}}
EOF
```

Only if Step 1 recorded absence, this procedure created the firewall and its
live UID still matches the recorded UID, run
`oc delete egressfirewall default -n openshell-sandboxes`. Otherwise leave it
in place. Retain any pre-existing namespace. Remove a namespace created for
this test only after confirming it contains no remaining resources to keep.

Deleting the floor re-opens egress for anything still running in the namespace;
drain runs and confirm zero sandbox pods before touching `default-deny`.
Record rollback in the change evidence the same way as apply.

## Failure handling

Keep admission disabled on a failed or inconclusive check. Verify pod selectors,
ports, driver mode, endpoint health, policy rollout and priority. Recheck
with live controls after convergence. Never widen the floor to make a probe
pass. Escalate unresolved restrictions, missing admin enforcement or cleanup
failures to the platform owner. Repeat this procedure after a driver, CNI,
policy, node or destination change.
