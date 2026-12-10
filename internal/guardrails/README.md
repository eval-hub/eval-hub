# Collection generation guardrails integration

The deployment supplies the settings below in EvalHub's service configuration. Flow names must match the blocking flow identities from the pinned policy service. The values shown are illustrative.

```yaml
generation:
  guardrails:
    mode: required
    endpoint: https://evalhub-guardrails.trustyai.svc:8443
    ca_config_map: evalhub-guardrails-ca
    timeout: 15s
    policy:
      version: evalhub-ea1-v1
      input:
        language: check English language
        prompt_injection: check prompt injection
        exfiltration: check exfiltration intent
        topic_relevance: check evaluation relevance
      output:
        content_safety: check response safety
        sensitive_data: detect sensitive data on output
```

- Use an authenticated internal Kubernetes Service with a TLS certificate for the configured hostname. Provide `ca-bundle.crt` in the named ConfigMap in each generation job namespace. The sidecar trusts that CA bundle for this route.
- Configure the service's token review to require the exact endpoint string as its audience. EvalHub projects a short-lived token for that audience into the generation sidecar. Authorize the job service accounts for `POST /v1/checks` and configure guardrail ingress and generation pod egress for this internal Service. Generation pods already have the reserved `provider_id=evalhub-collection-generation` label for policy selection. Keep the ordinary EvalHub and generator credentials separate from this token.
- Configure the pinned service to select the shipped policy by default. `user` invokes input rails and `assistant` invokes output rails. EvalHub requires the reported rail names and statuses per message. The service must run output policies in blocking mode. Verify the pinned build with pass, block, rewrite, missing-rail and failure fixtures. The legacy checks contract can omit transformed text, so the deployment must verify the policy does not silently rewrite content.
- The guardrail client accepts up to 512 KiB of text and caps the JSON request at 4 MiB and the NeMo response at 4 MiB plus 256 KiB for echoed text and metadata. The sidecar defaults to 15 seconds per check and allows at most 60 seconds, within the remaining worker budget. Verify the 10,000-character goal and supported proposal sizes on the real service. Keep detector and request-body logging disabled in the service. EvalHub records policy revision, direction, outcome, category, latency, tenant and job ID.
- `dev_bypass` requires the operator-controlled `EVALHUB_DEV_DEPLOYMENT=true` environment marker on the EvalHub service. Use it only in explicitly designated development deployments. The worker still validates catalog coverage and the final proposal.

## NeMo `/v1/checks` integration

The checks-only proxy accepts `POST /v1/checks`. The sidecar requests the
operator-managed `evalhub-generation` configuration and sends one message with
an explicit input or output rail type. A named block maps to the corresponding
safe category. EvalHub treats modifications, changed text, and blocks without
a recognized rail as unavailable.

The `/v1/checks` response gives the overall status, the returned content,
and the blocking rail when applicable. EvalHub accepts `passed` when the
content exactly matches the submitted text and there is no blocking rail.
The sidecar returns only the safe decision to the worker.
[NeMo checks handler](https://github.com/trustyai-explainability/NeMo-Guardrails/blob/d18a611cf38887618af2864f226d9c876038c078/nemoguardrails/server/api.py#L919)

Before releasing the deployment, validate that the authenticated service's
`evalhub-generation` configuration uses the approved immutable policy and
the pinned NeMo image. Check the policy's full set of input and output flows
and qualify them against the deployed image. EvalHub relies on that deployment validation and NeMo's overall decision.
Qualify individual flows with independent blocking requests because a passing
response is aggregate.
