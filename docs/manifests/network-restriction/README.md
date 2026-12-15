# Network-restriction manifests for the OpenShell sandbox namespace

Manifests for the [network-restriction verification runbook](../../runbooks/network-restriction-verification.md)
(RHAI-152031). They implement the two-layer egress model for the pilot's
sandbox namespace (`openshell-sandboxes`):

| File | Layer | Purpose |
| --- | --- | --- |
| `00-sandbox-namespace.yaml` | Namespace | Creates the dedicated sandbox namespace with the `evalhub.io/sandbox-namespace: "true"` label the backstops select on. Must be shared with nothing else. |
| `10-networkpolicy-default-deny.yaml` | CNI / namespace | Ingress+egress default-deny for every pod in the namespace. |
| `11-networkpolicy-allow-dns.yaml` | CNI / namespace | Re-open DNS to `openshift-dns` only (UDP+TCP 53 and 5353). |
| `12-networkpolicy-allow-model.yaml` | CNI / namespace | Re-open the approved model endpoint (namespaceSelector or CIDR; edit before applying). |
| `13-networkpolicy-allow-lookup.yaml` | CNI / namespace | Re-open the approved lookup service for `agent-remote-lookup`. |
| `20-adminnetworkpolicy-backstop.yaml` | Cluster (OVN-K, admin tier) | RHAI-151053 backstop: Pass for DNS/model/lookup, explicit Deny for node metadata, the Kubernetes API and everything else. Holds even if the namespace policies fail to bind the supervisors. |
| `21-egressfirewall-backstop.yaml` | Namespace (OVN-K) | Complement or alternative backstop when AdminNetworkPolicy is not served; intentionally destination-only rows, catch-all Deny last; does not match cluster pod destinations, so a separate control is required for pod-to-pod traffic. |
| `30-probe.yaml` | Verification | Short-lived workload/supervisor probe pods used by the runbook's denial and allow tests. |

## Apply order

1. `00-sandbox-namespace.yaml` — namespace exists with the label
2. `10-13` — namespace floor (default-deny + DNS/model/lookup allows)
3. `20` and/or `21` — RHAI-151053 backstop (see the backstop selection criteria in the runbook)
4. `30-probe.yaml` — probes for verification only; delete afterwards

## Required edits before apply

This is not a plug-and-play set. Every destination is a placeholder:

- model serving namespace/CIDR + port (`12-*.yaml`, and `MODEL_*` in the backstops)
- lookup service namespace/CIDR + port (`13-*.yaml`, and `LOOKUP_*` in the backstops)
- DNS service cluster IP for the EgressFirewall (`DNS_SERVICE_IP`)
- Kubernetes service cluster IP for the AdminNetworkPolicy API deny (`KUBERNETES_SERVICE_IP`)

The approved values are part of the benchmark onboarding binding, not of this
directory. Never apply a placeholder as-is.

## Notes

- Policies are additive; the default-deny subtracts nothing from allows.
- The per-benchmark split (local benchmark may not use the lookup route) is
  enforced by the OpenShell supervisor policy, not by these manifests; the
  `allow-lookup` rule exists so the remote benchmark can pass the namespace
  floor at all.
- `AdminNetworkPolicy` comes in two shapes by generation: the `v1alpha1`
  API this `20-*.yaml` targets (preserved on the `release-0.1` branch of
  `kubernetes-sigs/network-policy-api`, and current on OpenShift Tech Preview),
  and the renamed `ClusterNetworkPolicy` kind (`v1beta1`/`v1alpha2`) with a
  different spec. Check `oc api-resources | grep -iE 'adminnetworkpolicy|clusternetworkpolicy'` and apply the document whose kind and schema the cluster serves; do not migrate between them by editing only the apiVersion.
- `EgressFirewall` rules can match ports, but the rows in `21-egressfirewall-backstop.yaml` are intentionally destination-only; ports are scoped by the NetworkPolicy and the OpenShell policy. EgressFirewall does not match cluster pod destinations, so it cannot be the only backstop for cluster-internal traffic — pair it with the AdminNetworkPolicy backstop or the namespace floor.
- Kind/kindnet does not enforce NetworkPolicy and cannot serve ANP or
  EgressFirewall. These manifests qualify on OpenShift/OVN-Kubernetes only.
