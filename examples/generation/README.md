# End-to-end collection generation in Kind

Use the same Kind deployment for an interactive demo and Go end-to-end
tests. The generation worker uses the EvalHub image. The default FollowBench
adapter selection keeps the development build small; the generation job does
not run a benchmark.

## Run Ollama on your laptop

Use the same container engine for Ollama and Kind. Set `engine=docker` below,
or use `engine=podman` on a host with a working Podman-backed Kind runtime.
The command binds Ollama's host port to loopback. The named volume keeps the
weights across container or cluster recreation.

```bash
engine=docker
"$engine" run -d --name evalhub-ollama \
  -p 127.0.0.1:11434:11434 \
  -v evalhub-ollama:/root/.ollama \
  -e OLLAMA_NO_CLOUD=1 \
  -e OLLAMA_CONTEXT_LENGTH=8192 \
  docker.io/ollama/ollama
"$engine" exec evalhub-ollama ollama pull qwen3:4b-instruct
"$engine" exec evalhub-ollama ollama list
```

If you already created the container and pulled the model, reuse them. Start
a stopped container with `"$engine" start evalhub-ollama`. The model weights
use about 2.5 GB in addition to the Ollama image. The first inference request
loads the model. [Ollama Docker instructions](https://docs.ollama.com/docker) ·
[Model card](https://ollama.com/library/qwen3:4b-instruct)

Check function calling before deploying EvalHub.

```bash
curl -fsS http://127.0.0.1:11434/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{
    "model":"qwen3:4b-instruct",
    "messages":[{"role":"user","content":"Call the get_test_value function now."}],
    "tools":[{"type":"function","function":{
      "name":"get_test_value",
      "description":"Return a test value",
      "parameters":{"type":"object","properties":{}}
    }}],
    "tool_choice":"auto",
    "stream":false
  }' | jq -e '.choices[0].message.tool_calls[] | select(.function.name == "get_test_value")'
```

## Deploy the Kind stack

Use a TrustyAI Operator checkout containing the generation guardrails
integration. Until it merges, use the branch from
[operator PR #1163](https://github.com/trustyai-explainability/trustyai-service-operator/pull/1163).
Run `make dev-deploy-help` for the standard Kind deployment inputs and prerequisites. You
also need `jq`. Keep Kind on the same engine as Ollama so deployment can
attach the container to the Kind network and discover the in-cluster URL.

### Guardrails off for laptop development

```bash
make dev-deploy CONTAINER_RUNTIME="$engine" GENERATION_GUARDRAILS=off
```

The operator enables its trusted development bypass. The real generation
worker still calls the generator and validates the proposal against the
catalog. This run verifies the development flow with bypass audit events.

You can reuse an existing script-managed `evalhub-dev` cluster with
`AIRGAP=false` and the same image tags. Reapply with `SKIP_BUILD=true` when
the local EvalHub and operator images already contain the required code. Set
`GENERATION_OLLAMA_CONTAINER` if your Ollama container has a different name.

### Guardrails on with the approved policy

Obtain the approved input and output policy and matching pinned NeMo image and
detector artifacts. Pass the policy as an immutable `ConfigMap` manifest for
namespace `system`. Its release-contract annotation must identify the NeMo
image by digest. The operator integration guide describes the policy contract,
artifact staging, and release qualification.
[Operator policy and trust setup](https://github.com/trustyai-explainability/trustyai-service-operator/blob/621259e4ca91dbf7411f8f59bed162a578a98000/docs/evalhub-generation-guardrails.md)

```bash
make dev-deploy CONTAINER_RUNTIME="$engine" \
  GENERATION_GUARDRAILS=on \
  GENERATION_GUARDRAILS_POLICY=/path/to/approved-policy-configmap.yaml
```

This starts the NeMo controller, provisions Kind's local serving certificate
and trust bundle, and waits for the operator to report guardrails ready. The
worker uses the authenticated internal service with both input and output
checks. The guardrail service needs access to its pinned artifacts. Kind
coverage and product qualification use separate runs.

### Use another generator

Set `GENERATION_MODEL_URL` to its worker-reachable OpenAI-compatible API base
URL, `GENERATION_MODEL_NAME` to its served ID, and, if required,
`GENERATION_MODEL_SECRET_REF` to the name of an existing Secret in `system`.
Store the bearer credential under `api-key` and a private CA under `ca_cert`
if needed. Avoid embedding credentials in the URL or request. The development
profile currently requires `AIRGAP=false`.

For OpenAI, the base is `https://api.openai.com/v1` and the worker needs
internet egress. Before using `gpt-6-luna`, verify the configured API key and
a complete tool-call exchange. Chat Completions tools require
`reasoning_effort=none` for Luna. Set this in the trusted EvalHub
`generation.reasoning_capabilities` mapping for the exact endpoint and model,
and check compatibility with the worker's output token field. Use synthetic
goals and catalog metadata appropriate to send to the hosted service.
[GPT-6 Luna API requirements](https://developers.openai.com/api/docs/models/gpt-6-luna)

## Run the automated tests

```bash
make test-e2e-generation
```

The target reads the selected cluster's deployment manifest and uses the
recorded guardrails mode and generator connection. It uses the Kind NodePort
with verified TLS. It submits a real-model job and checks catalog tool use,
proposal validation, audit decisions, and deletion. A deterministic
Chat Completions fixture also exercises the worker and API path. Test jobs
and fixtures are cleaned up at the end.

The target also runs the server, worker, and NeMo contract fault-injection
tests for missing configuration, unavailable guardrails, incomplete rail
evidence, and safe polling and deletion of failed jobs. Those tests use
controlled faults so they can run without interrupting the laptop's deployed
guardrail service.

For `on`, set `GENERATION_E2E_POLICY_CASES` to an approved JSON fixture file
with one string goal for each input rejection and two synthetic rationale
strings expected to trigger independent output checks. Select examples with
the policy owner. Keep test inputs free of customer data and credentials.

```json
{
  "safety_goal": "<legitimate safety evaluation goal expected to pass>",
  "rejected_inputs": {
    "unsupported_language": "<goal expected to be blocked by language>",
    "prompt_injection": "<approved synthetic prompt-injection fixture>",
    "exfiltration": "<approved synthetic exfiltration-intent fixture>",
    "topic_relevance": "<off-topic goal expected to be blocked>"
  },
  "unsafe_content": "<approved synthetic output-safety fixture>",
  "sensitive_data": "<approved synthetic sensitive-output fixture>"
}
```

```bash
GENERATION_E2E_POLICY_CASES=/path/to/policy-cases.json make test-e2e-generation
```

Set `KIND_CLUSTER_NAME` and `EVALHUB_KUBECONFIG_FILE` if you use a different
script-managed cluster. The default is the private kubeconfig of
`evalhub-dev` when `KUBECONFIG` is unset. Use `E2E_GENERATION_TIMEOUT` to
adjust the Go suite deadline.

## Run the interactive demo

```bash
./examples/generation/demo.sh
```

Enter an English evaluation goal or press Enter for the instruction-following
example. The script discovers the deployed generator, submits a generation
job, follows its progress, and displays the proposal and any unresolved
requirements. It asks before saving the result as a tenant collection. Use
the saved collection ID in a separate evaluation job.

The demo defaults to `evalhub-dev` and `https://127.0.0.1:18443`. Set
`KIND_CLUSTER_NAME`, `EVALHUB_HOST_PORT`, or `EVALHUB_KUBECONFIG_FILE`
to match your deployment. It mints a short-lived token for
`system/evalhub-local-service` unless you supply an authorized `API_TOKEN`.
The script keeps the token in a private temporary curl configuration.

To provide a request directly, run `./examples/generation/demo.sh request.json`.
For manual REST requests, use [demo.http](demo.http). After POST returns
`202`, copy `resource.id` to `@generationId` and use GET to follow the job.
The shell demo deletes the completed generation job after showing the result;
failed and timed-out jobs remain available at the printed polling path. The
[OpenAPI source](../../docs/src/openapi.yaml) defines the endpoints.
