# Collection generation guardrails integration

The deployment supplies the settings below in EvalHub's service configuration. Flow names must match the per-message rail identities from the pinned policy service. The values shown are illustrative.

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
- Configure the service's token review to require the exact endpoint string as its audience. EvalHub projects a short-lived token for that audience into the generation sidecar. Authorize the job service accounts for `POST /v1/guardrail/checks` and configure guardrail ingress and generation pod egress for this internal Service. Generation pods already have the reserved `provider_id=evalhub-collection-generation` label for policy selection. Keep the ordinary EvalHub and generator credentials separate from this token.
- Configure the pinned service to select the shipped policy by default. `user` invokes input rails and `assistant` invokes output rails. EvalHub requires the reported rail names and statuses per message. The service must run output policies in blocking mode. Verify the pinned build with pass, block, rewrite, missing-rail and failure fixtures. The legacy checks contract can omit transformed text, so the deployment must verify the policy does not silently rewrite content.
- The guardrail client accepts up to 512 KiB of text and caps the JSON request at 4 MiB and the response at 256 KiB. The sidecar defaults to 15 seconds per check and allows at most 60 seconds, within the remaining worker budget. Verify the 10,000-character goal and supported proposal sizes on the real service. Keep detector and request-body logging disabled in the service. EvalHub records policy revision, direction, outcome, category, latency, tenant and job ID.
- `dev_bypass` requires the operator-controlled `EVALHUB_DEV_DEPLOYMENT=true` environment marker on the EvalHub service. Use it only in explicitly designated development deployments. The worker still validates catalog coverage and the final proposal.
