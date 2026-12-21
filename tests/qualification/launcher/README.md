# Reference-agent qualification launcher

Go CLI that qualifies the two reference benchmarks
([RHAI-152032](https://redhat.atlassian.net/browse/RHAI-152032)) on the target
installation: one fresh OpenShell sandbox per run, idle start
(`sleep infinity`), the active policy verified **before** any agent code runs,
`/app/reference-agent` exec'd exactly once, a bounded result document
validated, and the sandbox deleted with proof of absence. This is the
qualification path for section C of the OpenShift cluster validation runbook
(PR #1160). It is **not** the trusted launcher from the Phase 1 pilot design —
there is no admission control, reservation ConfigMap, per-tenant
ServiceAccount/Secret wiring, dispatch or recovery. Those remain Phase 2/3
stories.

## What it does, in order

1. **versions** — gateway health, version, drivers/extensions and the caller's
   identity. Any failure stops the run before a sandbox is created.
2. **create** — an *idle* sandbox (`sleep infinity`, never agent code) from the
   digest-pinned image, with the approved native OpenShell policy attached at
   creation. Waits for `Ready` (deadline `--ready-timeout`) and verifies the
   sandbox identity and ownership marker before proceeding.
   `--policy-file` is **required** for qualification;
   `--allow-no-policy` exists for development only, marks the run
   `non_qualifying` in the evidence and can never pass. The path and SHA-256
   are recorded, never the contents.
3. **policy** — polls `Policy.GetStatus` until the active revision equals the
   loaded revision (`active_version == revision_version >= 1`, `status ==
   Loaded`) with a nonempty hash (`--policy-timeout`). `Config.GetSandbox`
   must report a sandbox policy with that version and hash — a global override
   or mismatch fails the run and **execution never happens**. The effective
   policy is re-verified after the exec (post-exec re-verification uses a
   fresh bounded context). Note the launcher verifies **consistency** between
   the gateway state and the attached policy file — that the attached document
   is the approved revision for the benchmark remains the administrator's
   responsibility (pin the expected SHA-256 when publishing it).
4. **exec** — one `/app/reference-agent` exec with `REFERENCE_AGENT_MODEL_URL`
   (and `REFERENCE_AGENT_LOOKUP_URL` for `agent-remote-lookup`) in the
   environment and `{"benchmark_id":"…"}` on stdin. `agent-local-lookup`
   refuses a lookup URL at both flag parsing and in the agent itself. stdout
   is bounded at 16 KiB + 1, stderr at 4 KiB; neither is copied into the
   evidence.
5. **result validation** — the result document must be exactly
   `evalhub.reference-agent.result/v1`, name the requested benchmark and the
   fixed `reference-model` alias, report 3 evaluated examples, carry
   `accuracy` and `tool_use_rate` in `[0,1]`, and set `overall_score` equal to
   `accuracy` (the deterministic scorer). A **valid low score passes** — it is
   a completed evaluation. A non-zero exit, an unparseable document or an
   inconsistent score fails the run. Agent stderr is never recorded.
6. **delete** — deletes the sandbox and confirms absence by polling `Get` and
   listing the workspace's sandboxes (deadline `--ready-timeout`). Storage
   reclamation is covered separately by the network-restriction runbook and
   the harness's `--sandbox-namespace` check.

## Usage

```sh
go build -o bin/reference-agent-launcher ./tests/qualification/launcher

bin/reference-agent-launcher --dry-run \
  --benchmark agent-local-lookup \
  --image registry.example.test/evalhub/evalhub@sha256:… \
  --model-url https://model.example.test/v1 \
  --policy-file /etc/openshell/policies/model-only.yaml

bin/reference-agent-launcher \
  --benchmark agent-local-lookup \
  --endpoint gw.apps.example.test:443 \
  --workspace tenant-ws \
  --ca-cert /etc/openshell/gateway-ca.pem \
  --token-file /run/secrets/openshell/workspace-member-token \
  --image registry.example.test/evalhub/evalhub@sha256:… \
  --model-url https://model.example.test/v1 \
  --policy-file /etc/openshell/policies/model-only.yaml \
  --evidence bin/qualification/agent-local-lookup.json
```

For `agent-remote-lookup`, add `--lookup-url https://lookup.example.test` and
the `model-and-lookup` policy file. Model and lookup endpoints must be HTTPS
(or HTTP on loopback for development). The image must be digest-pinned;
`--allow-mutable-image` exists for development and is recorded in the
evidence. `--policy-file` is required; `--allow-no-policy` exists for
development only and marks the run `non_qualifying`. The default overall
deadline is 11m (`--timeout`); `--exec-timeout` must be shorter than it.

Requires: OpenShell v0.1.12 gateway, a workspace-member token with `User`
role, the target installation, and a published EvalHub image containing
`/app/reference-agent` (see the OpenShift cluster validation runbook, PR #1160).

## Evidence

`evalhub.reference-agent.launcher-evidence/v1`: gateway health/version,
caller subject/roles, sandbox name/ID/image (pinned or not), policy
active/revision/hash (and post-exec re-verification), the validated result —
metrics, score, per-task `lookup` records (task number, name, OK — never
keys, answers or raw model output), exit code and byte counts — deletion
outcome with absence confirmation, and `overall: pass|fail`. All fields are
safe to store in the engagement evidence store. Tokens, policy contents and
dignostics are never included. Runs launched with `--allow-no-policy`
carry `non_qualifying: true` and `overall: fail` by construction.

## Qualification blockers

- High-level sdk-go v0.1.12 calls leave `request_id` unset, so create and exec
  are correlated locally by a UUID, not by the gateway. Request-ID
  qualification remains blocked, as in the feasibility harness.
- EvalHub's production provider loader does not load or enforce
  `sandbox.policy_ref`. This launcher is the policy enforcement for the
  qualification path; it is not wired into eval-hub's admission path, which
  remains Phase 2 work.
- Kind is a development inner loop. Only the target OpenShift installation
  produces qualification evidence.
- The two fixed benchmarks are registered only via the test-only provider
  under `cmd/reference_agent/testdata/providers/` and are not in the shipped
  catalog.
