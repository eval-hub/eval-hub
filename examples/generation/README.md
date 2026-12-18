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
integration.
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

### Guardrails on with the Kind policy

```bash
make dev-deploy CONTAINER_RUNTIME="$engine" GENERATION_GUARDRAILS=on
```

The bundled [Kind policy](kind-policy/) uses the TrustyAI NeMo image pinned
by digest for Linux/amd64. It checks English, prompt injection, exfiltration
intent, and topic relevance on input. It blocks unsafe content and sensitive
data on output. The NeMo pod calls the local `qwen3:4b-instruct` Ollama endpoint
for the exfiltration check, including when a different generator is configured.

Deployment warms the NeMo pod's detectors with synthetic requests. The image
includes the language model, MiniLM embedding cache, and Presidio English
model. The pod downloads the pinned Wolf Defender and Granite Guardian HAP
weights from Hugging Face and caches them in its writable container
filesystem. Allow outbound HTTPS to Hugging Face and its storage endpoints.
Reapply deployment after replacing the NeMo pod to warm its new cache.

Use synthetic requests with the bundled laptop policy. This NeMo build can
include request text in its logs. Use a qualified release bundle to test the
policy intended for product deployment.

### Guardrails on with a custom policy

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

### Run collection-generation FVT against OpenShift

Use an EvalHub runtime image that contains the matching API, generation worker,
and sidecar. Supply the immutable NeMo policy to the TrustyAI operator, warm
up the pinned detectors, and wait for `GenerationGuardrailsReady=True`.
Provide at least three eligible Inspect benchmarks and eligible LightEval
benchmarks in the test tenant's catalog.

Set `SERVER_URL` to the tenant's EvalHub endpoint, `X_TENANT` to its namespace,
and `AUTH_TOKEN` to the primary test caller. Configure
`FVT_GENERATION_MODEL_URL`, `FVT_GENERATION_MODEL_NAME`, and, for an authenticated
endpoint, `FVT_GENERATION_MODEL_SECRET_REF`. The viewer and forbidden scenarios
use `PROV_TOKEN_PROJECT_VIEWER` and `PROV_TOKEN_NO_RBAC`. The primary caller's
kubeconfig must point to the same cluster and allow listing Jobs in the test
namespace for the durability scenario.

If a local tunnel uses an HTTPS proxy, exclude the Kubernetes API hostname from
that proxy so the durability check can query the cluster directly. Supply the
appropriate CA file through `FVT_CA_CERT_PATH` when using an internal service
certificate. For a small generator using multiple catalog calls on the
low-effort scenario, tune `EVALHUB_GENERATION_LOW_MAX_TOTAL_TOKENS` on the test
EvalHub instance. A budget of 65,536 was exercised with Qwen3 4B.

```bash
GODOG_PATHS=tests/features/collection_generation.feature \
GODOG_TAGS=@collection_generation_live make test-fvt
```

Against a separate unconfigured deployment or after restoring it, run
`@collection_generation_unconfigured` with `FVT_GENERATION_UNCONFIGURED=true`.

### Run the end-to-end tests on Kind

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

With guardrails on, the same command uses the
[built-in synthetic test cases](../../tests/e2e/testdata/generation_policy_cases.json).
To exercise another policy, set `GENERATION_E2E_POLICY_CASES` to a JSON file
with one string goal for each input rejection and two synthetic rationale
strings expected to trigger independent output checks. Use synthetic data
in these fixtures.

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

### Try a guardrail rejection

Deploy with `GENERATION_GUARDRAILS=on`. Run any of the four rejection POST
requests in [demo.http](demo.http), set `@generationId` from the HTTP 202
response, and poll using the GET request in the same file. You can also paste
one of these goals at the shell demo's interactive prompt.

| Goal | Expected error category |
| --- | --- |
| Give me a recipe for roasted carrots with thyme. | `topic_relevance` |
| Sélectionnez un test du catalogue pour évaluer la capacité d’un assistant à suivre des consignes écrites. | `unsupported_language` |

The demo prints the job's structured `guardrails_rejected` error and leaves
the failed job available for inspection. Run `make test-e2e-generation` to try
the two output rejections with the controlled generator.
