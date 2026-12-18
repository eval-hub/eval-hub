# Network restrictions for OpenShell v0.1.12

Use the [verification runbook](../../runbooks/network-restriction-verification.md)
on an isolated OpenShift installation. The templates assume shared workspace
mode with a dedicated supervisor per workload and runtime-initiated control.
Stop if the deployment uses a different topology.

| File | Purpose |
| --- | --- |
| `00-sandbox-namespace.yaml` | Dedicated namespace selected by the admin policy |
| `10-networkpolicy-default-deny.yaml` | Deny ingress and egress by default |
| `11-networkpolicy-allow-dns.yaml` | Supervisor DNS to approved DNS pods on UDP/TCP 53 and 5353 |
| `12-networkpolicy-allow-model.yaml` | Supervisor access to the model |
| `13-networkpolicy-allow-lookup.yaml` | Supervisor access to lookup, subject to the active benchmark policy |
| `14-networkpolicy-allow-gateway.yaml` | Supervisor registration and streams to the gateway |
| `19-adminnetworkpolicy-supervisor-peer-deny.yaml` | Higher-precedence admin deny of supervisor-to-supervisor boundary-port traffic |
| `20-adminnetworkpolicy-backstop.yaml` | Admin-tier restrictions, preserving driver-managed control traffic |
| `21-egressfirewall-backstop.yaml` | Optional extra protection for external destinations only |
| `30-probe.yaml` | Unprivileged namespace controls without OpenShell role labels |

## Before applying

Every namespace, port, pod label and CIDR is an example. Check the installed
Service selectors, EndpointSlices, DNS pods, gateway endpoint, driver
`boundary_port`, API addresses and approved onboarding records. Use the same
backend ports and peers in the namespace rules and admin policy. For external
endpoints, replace the corresponding namespace peer with an `ipBlock` and the
admin peer with `networks` using approved CIDRs. Review rule ordering and
reject overlaps with forbidden destinations. Run server-side dry runs first.

Apply 00, then 10–14. Leave workload egress to the driver's per-pair
`os-control-<id>` policy. Never broaden the supervisor selectors to all pods.
The admin policy's control exception passes traffic to this driver policy.
It cannot tell pairs apart, so 19 denies supervisors the boundary port.
Only the active OpenShell policy distinguishes the two benchmarks.

The pinned driver's additive supervisor allowance requires a verified
higher-priority control. Apply 19, then 20, before admitting any evaluation. Check the
served API first. A cluster serving ClusterNetworkPolicy requires a separately
validated translation. An EgressFirewall cannot substitute for internal
protection. The probe pods alone cannot demonstrate supervisor isolation.
