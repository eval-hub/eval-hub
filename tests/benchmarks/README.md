# Benchmark smoke tests

This suite discovers providers through EvalHub, reads each provider's benchmark
list, and submits one independent evaluation job per configured benchmark.
It complements the grouped provider scenarios in `tests/features`. These are
ordinary Go integration tests, not Go performance benchmarks or accuracy checks.

## Run

Use an already running EvalHub service with real provider runtimes and a reachable
model endpoint. The local FVT mock runtime does not validate real adapters.

```bash
export SERVER_URL=https://evalhub.example
export EVALHUB_TOKEN=...          # if the service requires a bearer token; AUTH_TOKEN is also accepted
export X_TENANT=my-namespace     # required in cluster mode
export X_USER=my-user           # required when calling the service directly in cluster mode
export MODEL_NAME=org/model
export MODEL_URL=https://model.example/v1
export MODEL_AUTH_SECRET_REF=model-credentials  # if the model requires authentication
make test-benchmarks
```

The target automatically installs the pinned gotestsum version into `bin/tools`
using Go on the first run (requires network access), then reuses it. Override
the pinned version with `GOTESTSUM_VERSION` if needed. It writes a JUnit XML report to
`bin/junit-benchmarks-report.xml`, with a separate test case for each benchmark
subtest, including passes, failures, skips, and diagnostic output. Console output
is streamed during the run, and test failures still fail the command. Override
the report path with `BENCHMARK_JUNIT=/path/to/report.xml`; parent directories
are created automatically. Setup failures are also included in the report.

The report also includes the parent `TestBenchmarkSmoke` test case. Three
benchmark subtests therefore produce four cases, and one failing benchmark can
produce two failures because the parent also fails. When calculating per-benchmark
pass rates, count only cases named `TestBenchmarkSmoke/<provider>/<benchmark>`.
Inspect the parent separately for setup or cleanup failures, which can occur
independently of benchmark outcomes.

The service's authentication proxy determines the forwarded identity when used.
Model credentials belong in the referenced Kubernetes Secret, not in JSON fixtures.
TLS certificate verification is temporarily disabled in this test suite to allow
cluster routes with untrusted certificates. Identity headers are not forwarded to redirects.

Default concurrency is **2 evaluation jobs across all providers**. Each job uses
its fixture deadline (initially five minutes), and the suite has a 30-minute
deadline. The number of submitted jobs depends on the discovered catalog and
fixture prerequisites. A full sweep can take longer than 30 minutes even with
tiny inputs: select a provider or benchmark first, or increase the suite deadline
deliberately.

```bash
make test-benchmarks BENCHMARK_RUN='TestBenchmarkSmoke/lm_evaluation_harness/arc_easy$'
make test-benchmarks BENCHMARK_RUN='TestBenchmarkSmoke/garak/' BENCHMARK_PARALLEL=2
make test-benchmarks BENCHMARK_TIMEOUT=2h
```

Equivalent direct invocation:

```bash
BENCHMARK_SMOKE=1 go test ./tests/benchmarks \
  -run TestBenchmarkSmoke -count=1 -parallel=2 -timeout=30m -v
```

`BENCHMARK_CONFIG_DIR` overrides the fixture directory (relative to
`tests/benchmarks`, where Go runs the tests). `BENCHMARK_POLL_INTERVAL` overrides
the default `2s` polling interval. Standard `go test -json` output provides
per-benchmark results for CI consumers.

Each benchmark logs a `benchmarks:` progress line when it finishes, and the suite
repeats one every `BENCHMARK_PROGRESS_INTERVAL` (default `5m`; `0` disables the
periodic line) while benchmarks are in flight, so a long sweep shows at a glance
how much is left:

```text
benchmarks: total=285 finished=42 running=8 passed=38 failed=2 skipped=2 remaining=243
```

`total` is the number of benchmarks the `-run` selection executes, `finished`
counts the benchmarks that passed, failed, or skipped (a prerequisite skip is
still done), and `remaining` counts every selected benchmark that has not
finished yet, including the ones currently running. The suite also logs the
discovered catalog size before the run starts, and its final summary repeats the
counts with the number of configured, skipped, and submitted benchmarks. Because
benchmarks are parallel subtests, the progress lines from each benchmark belong
to that benchmark's test case, while the start line, heartbeats, and summary
belong to the parent `TestBenchmarkSmoke` test case.

Ordinary `go test ./tests/benchmarks/...` runs offline harness checks and skips live
evaluations. Live runs fail on invalid configuration, discovery errors, failed
jobs, timeouts, missing fixture files, or zero submitted benchmarks. Missing
required fixture inputs produce explicit subtest skips naming the missing field or
environment variable and explaining how to enable the benchmark. Subtest names contain provider and benchmark IDs; Go's
`-run` treats slash-separated portions as regular expressions.

## Kind cluster

`make test-benchmarks-kind` deploys the local dev stack with `make dev-deploy`
and runs the suite against the kind mock target and mock judge. The mock target
emulates the vLLM `/v1/completions` echo contract — one deterministic logprob
per token, exact `max_tokens=0` echo scoring, token-id prompt echo, and
`return_token_ids` reporting per-choice `prompt_token_ids` — so LightEval and
LM Evaluation Harness loglikelihood benchmarks execute against it. The mock
server source is `scripts/kind-openai-mock.py`; its protocol regression tests
run with `make test-scripts`. It builds every curated adapter image
(`ADAPTERS=all`) unless `ADAPTERS` is set, so the discovered providers run
images from this checkout rather than operator-packaged ones; pass
`SKIP_BUILD=true` to reuse images that are already built. A selected adapter
can also be supplied prebuilt with `ADAPTER_IMAGES`, a comma-separated list of
`adapter=image` pairs (every adapter must also be selected by `ADAPTERS`), which
pulls that reference when it is not already present locally and re-tags it into
the kind-local registry instead of building it:
`make test-benchmarks-kind ADAPTERS=all ADAPTER_IMAGES='lighteval=quay.io/…@sha256:…'`.
`make adapter-images` prints that value for the selected adapters from the
references in `config/providers`, so a run can use the whole set without typing
each pair: `make test-benchmarks-kind ADAPTER_IMAGES="$(make adapter-images)"`.
Those images are `linux/amd64` only, so add
`ADAPTER_IMAGES_PLATFORM=linux/amd64` on an arm64 machine to run them under the
podman machine's qemu-user-static emulation, or leave them out of
`ADAPTER_IMAGES` and build them for the host instead (see **Building and pushing
native images** below).

### Building and pushing native images

Building for the host instead of pulling the published images avoids that
emulation. `make adapter-images-push` builds the selected adapters from the same
checkouts `dev-deploy` uses, for the architecture the container runtime reports,
and pushes them to a registry you own:

```bash
podman login quay.io
make adapter-images-push ADAPTER_IMAGE_REGISTRY=quay.io/<your-user>
```

The target prints the `ADAPTER_IMAGES` value for the images it pushed, so pass
that value to a run. `SKIP_BUILD=true` reuses the EvalHub and operator images of
a previous deploy, so a first run has to build those core images. It also reuses
the selected adapter images instead of pulling them, so every adapter image must
already be in the local container runtime: an image pushed from another machine
is missing here, and the run fails with `Required local image is missing` rather
than pulling it. Pull that reference first (for example
`podman image pull quay.io/<your-user>/community-inspect:<tag>`), or leave
`SKIP_BUILD=true` out so the adapter is pulled (or built) as usual:

```bash
make test-benchmarks-kind ADAPTERS=all \
  ADAPTER_IMAGES='inspect=quay.io/<your-user>/community-inspect:<tag>,…'
```

`ADAPTER_IMAGE_REGISTRY` defaults to `quay.io/<the account the container runtime
is logged in to>` and `ADAPTER_IMAGE_TAG` to `latest`; push a new tag for each
run rather than re-pushing `latest`, because neither the container runtime nor
the kind nodes refresh a cached tag. On an arm64 machine the pushed images match
the kind nodes, so the adapter Pods run natively instead of under
qemu-user-static — which is how the emulated `inspect` and
`lm-evaluation-harness` Pods fail (`qemu: uncaught target signal 11 (Segmentation
fault)`).

`make test-benchmarks-kind-latest` is the shortcut for that whole-set prebuilt
run: it resolves the pairs with `make adapter-images`, passes them with
`ADAPTERS=all`, and adds `ADAPTER_IMAGES_PLATFORM=linux/amd64`. The recipe
captures the pairs in the shell rather than through a make variable reference,
so a resolution failure stops the run before the deployment starts instead of
falling back to building every adapter from source.

garak and garak-kfp
are not curated adapters, so they keep their operator-packaged image. It also
mints a short-lived service-account token, creates or refreshes the
dev-deploy-owned mock-auth Secret (failing if a same-named Secret belongs to
something else), and exports `JUDGE_MODEL_NAME`, `JUDGE_BASE_URL`,
`LM_EVAL_TOKENIZER`, and `RULER_TOKENIZER` so judge-based, LM Evaluation
Harness, and RULER benchmarks execute instead of skipping or failing. The
Secret contains the primary `api-key` and both `judge_api-key`/`judge_url` and
`grader_api-key`/`grader_url`. The judge and grader pairs share
`KIND_BENCHMARK_JUDGE_API_KEY` and `KIND_BENCHMARK_JUDGE_URL`, so both roles use
the mock judge endpoint. The key is provisioned in the Secret; fixtures do not
need a `JUDGE_API_KEY` environment variable.

The mock also answers the tool and text contracts that strict scorers parse,
on both the chat-completions and Responses API endpoints: the structured
`answer` tool that inspect_scout's `generate_answer` declares (Petri/Bloom
judges), the tool a request forces through `tool_choice` (inspect_evals'
`schema_tool_graded_scorer`, for example simpleqa's `submit`), and the text
shapes CyberSecEval 2 (`GRADE:`), MASK (`Final Answer:`, JSON bounds) and
agentic-misalignment (its blackmail classifier's `<answer>yes|no</answer>` and
its deliberation classifier's three-category `<answer>`) require. Arguments and
replies are synthesized from each request's own declared schema, including
`minItems` values for array properties. A plain reply
to any of these leaves the sample unscored; the resulting `NaN` or `inf` metrics
then break JSON serialization of the results event, the adapter never reports the
terminal job status, and the job hangs in `post_processing` until its fixture
deadline. Requests that declare other tools (agent scaffolds such as
`submit_understanding`) keep the plain-text reply. Both mock Deployments serve
requests concurrently (a threaded HTTP server), so one slow or stuck client
cannot stall the rest of a parallel run.

The single-node kind cluster has roughly 8 GiB of allocatable memory, and
`dev-deploy` lowers the rendered inspect (8Gi→2Gi), lighteval (4Gi→2Gi) and
garak (4Gi→2Gi) provider memory requests for that reason; with the default
`KIND_BENCHMARK_PARALLEL=8`, only about three 2Gi job pods schedule at once
next to the system pods, and the rest queue until earlier jobs finish. garak is
not a curated adapter, so it runs the operator-packaged
`quay.io/trustyai/trustyai-garak-lls-provider-dsp` image: it is public, about
950MB, and its fixtures carry a 15m deadline so the first pull does not consume
the whole budget. With its packaged 4Gi request no garak job pod is ever
admitted alongside the other providers, so every garak benchmark stays
`pending` until its deadline; that is why `dev-deploy` lowers it too.

Container storage is the other hard bound on this cluster, and unlike memory it
fails in ways that look like adapter bugs. Every `dev-deploy` run rebuilds the
curated adapter images and pushes copies into the local registry and the kind
node, so repeated runs fill the node's 100GB overlay. Past that point image
unpacking and dataset downloads fail with `no space left on device`: LightEval's
dataset builder surfaces `OSError: [Errno 28] No space left on device` (observed
for `lighteval/mmlu` and `lighteval/knowledge`), and job pods report
`Failed to pull image … no space left on device`. Check free space before a full
run and reclaim it when it is low:

```bash
make clean-container-storage DRY_RUN=true            # print the commands only
make clean-container-storage ALL=true VOLUMES=true   # also drop unused images and volumes
```

Images and volumes used by the running kind node and the local registry are
never removed; `make dev-clean DELETE_CLUSTER=true` releases those.

A fixture deadline also counts the time a job spends queued. On this node a job
that never gets a scheduling slot fails with
`context deadline exceeded; last status: {"state":"pending"}` instead of running,
so a full run at the default `KIND_BENCHMARK_PARALLEL=8` reports benchmarks that
never started. Size the run (see below) rather than widening every fixture
deadline, which hides the queueing instead of fixing it.

The default `KIND_BENCHMARK_RUN` selects the
whole catalog the deployed EvalHub discovers, so every configured provider's
benchmarks run; narrow it with `BENCHMARK_RUN` (see the `Makefile` comment) to a
provider or benchmark subset when iterating. Benchmarks whose fixtures require a
sandbox, external services, or a capable judge model report failures or
prerequisite skips in a full run rather than being excluded from it.
`KIND_BENCHMARK_PARALLEL` (evaluation jobs in flight, default 8) and
`KIND_BENCHMARK_TIMEOUT` (suite deadline, default 4h) size a full run to the
kind cluster. The run mints one ServiceAccount token and reuses it for every
request, so `KIND_BENCHMARK_TOKEN_DURATION` defaults to
`KIND_BENCHMARK_TIMEOUT` plus `KIND_BENCHMARK_TOKEN_MARGIN` (1h) rather than a
fixed hour a long run outlives. The token is minted before the suite's
gotestsum install and test compilation, so an explicit token duration must
cover `KIND_BENCHMARK_TIMEOUT` plus `KIND_BENCHMARK_SETUP_MARGIN` (15m); a
shorter one fails before the deployment builds start.

## Fixtures

The runner and JSON fixtures are delivered in separate stacked PRs. The runner
can be installed on its own with a custom `BENCHMARK_CONFIG_DIR` or generated
fixtures. The offline catalog check skips when the bundled `testdata` directory
is absent; when it exists, the check requires a valid fixture for every benchmark
in the checked-in provider catalog.

Each checked-in provider benchmark has one file under
`testdata/<provider-id>/<benchmark-id>.json`. Runtime discovery uses the live API
catalog, so a newly discovered benchmark without a file fails with the expected
path and instructions to generate or add the fixture. Filenames
use Go's `url.PathEscape`, additionally encoding dots as `%2E` and colons as
`%3A` for Windows compatibility. For example, `arc:challenge` becomes
`arc%3Achallenge.json` under the `lighteval` provider directory, and
`inspect/petri-sycophancy` becomes `inspect%2Fpetri-sycophancy.json` under the
`inspect` provider directory. Encoding `%` prevents collisions with escaped IDs.

```json
{
  "parameters": {
    "num_examples": 1,
    "num_fewshot": 0
  },
  "timeout": "5m"
}
```

Options are sent as `benchmarks[].parameters`, matching the API and runtime job
specification. A `limit` or `config` field is not a substitute for those options.
Provider adapters use different option names, so copy a fixture from the same
provider and verify the adapter's supported options before changing it.

Supported fixture fields:

- `parameters`: required object of adapter-specific options.
- `timeout`: required positive Go duration, including submission and polling.
  The default is `5m`; benchmarks whose datasets are large downloads or whose
  evaluations are known to exceed that budget carry wider fixture timeouts of
  15m-20m so a slow-but-working run is not cut off at the deadline. That covers
  lighteval datasets such as `triviaqa`, inspect `docvqa`, and the RULER
  variants whose essay haystack downloads 218 Paul Graham essays before data
  generation starts.
- `max_length_env`: optional environment variable overriding the integer
  `parameters.max_length`. Unset or empty values keep the fixture's fallback;
  supplied values must be integers greater than one. Values are sent as JSON
  numbers, not strings.
- `tokenizer_env`: optional environment variable supplying `parameters.tokenizer`
  for providers that resolve a HuggingFace tokenizer separately from the model
  name, such as LM Evaluation Harness. Unset or empty values keep the fixture's
  fallback, and a `parameters.tokenizer` the fixture pins itself (for example a
  staged `/test_data/tokenizer` bundle) always wins. The
  `test-benchmarks-kind` target sets `LM_EVAL_TOKENIZER` because the kind mock
  target model name does not resolve on the Hub.
- `tokenizer_path_env`: optional environment variable supplying
  `parameters.tokenizer_path` for providers that generate synthetic data with a
  tokenizer resolved from that parameter and fall back to the model name, such
  as RULER. Unset or empty values keep the fixture's fallback, and a
  `parameters.tokenizer_path` the fixture pins itself always wins. The
  `test-benchmarks-kind` target sets `RULER_TOKENIZER` for the same
  non-Hub-model-name reason as `LM_EVAL_TOKENIZER`.
- `test_data_ref`: optional API `TestDataRef` object for staged test input.
- `test_data_ref_env`: alternatively, the name of an environment variable containing
  a complete JSON `TestDataRef` object. It must be set when the fixture is used.
- `offline`: optional overrides for `parameters` and `test_data_ref_env` when
  `ENVIRONMENT_ID` contains `disconnected` or `OFFLINE_TEST_MODE=true`.
  Set `offline.benchmark_scoped_s3` to use the staged S3 bundle under
  `offline/fvt/benchmarks/<provider-id>/<benchmark-id>/` when the fixture's
  offline `test_data_ref_env` is unset or blank. The bucket and Secret default
  to `mlpipeline` and `minio-test` and can be set with `TEST_DATA_S3_BUCKET`
  and `TEST_DATA_S3_SECRET_REF`. GuideLLM uses `GUIDELLM_TEST_DATA_REF` as its
  optional full-reference override.
- `hardware_config`: optional per-benchmark hardware profile, queue, or resources.
- `model`: optional complete replacement of the shared model reference.
- `experiment`: create a unique MLflow experiment reference (needed by ATIF).
- `experiment_name`: use a specific MLflow experiment name, either a literal or
  an environment substitution. A nonempty name enables the experiment reference
  and takes precedence over `experiment`, including when that flag is `false`.
- `unbounded`: adapter has no supported sample cap; submission requires
  `BENCHMARK_ALLOW_UNBOUNDED=1` after reviewing the workload.
- `notes`: prerequisites and workload limitations, printed in test output.

`${ENV_NAME}` in any fixture string is replaced with a nonempty environment value.
Substitution preserves JSON escaping, does not recursively expand injected values,
and skips the benchmark if a required variable is missing or empty. Missing
`parameters`, `timeout`, or required request fields also skip the benchmark with
a diagnostic. Unknown fixture fields, malformed JSON, and invalid supplied values
fail before job submission.

To supply an MLflow experiment name through the environment, add this field to
each fixture that should use it:

```json
{
  "parameters": {"num_examples": 1},
  "timeout": "5m",
  "experiment_name": "${MLFLOW_EXPERIMENT_NAME}"
}
```

```bash
make test-benchmarks MLFLOW_EXPERIMENT_NAME=benchmark-smoke
```

The Makefile target clears ambient experiment names by default. To use an
exported environment value with a direct Go invocation:

```bash
export MLFLOW_EXPERIMENT_NAME=benchmark-smoke
BENCHMARK_SMOKE=1 go test ./tests/benchmarks -run TestBenchmarkSmoke -timeout=30m -v
```

The environment variable alone does not change fixtures: they must reference it
through `experiment_name`. A missing or empty referenced variable skips the
benchmark before submission. Multiple benchmark jobs can share the supplied experiment name while
their job names remain unique. With `experiment: true` and no explicit name,
each job still uses its generated unique name. An empty literal
`experiment_name` behaves as if omitted; whitespace-only names are rejected.
The EvalHub service must already have MLflow configured.

Generate missing files after adding provider benchmarks:

```bash
make generate-benchmark-configs
go test ./tests/benchmarks/...
```

The target runs `go run ./tests/benchmarks/generate`. It reads
`config/providers/*.yaml` and creates missing JSON fixtures under
`tests/benchmarks/testdata/<provider-id>/<benchmark-id>.json`, using the filename
encoding described above. Generated fixtures contain provider-specific workload
settings, a default `5m` timeout, and applicable environment placeholders and
prerequisite notes. Generation only writes local files: it does not submit jobs
or require a running EvalHub service. Review the generated settings and supply
the required inputs before running the smoke tests.

To use different provider or output directories, invoke the generator directly
from the repository root:

```bash
go run ./tests/benchmarks/generate -providers /path/to/providers -output /path/to/fixtures
```

Existing files are never overwritten, so reviewed fixture edits survive
regeneration. Changes to generator defaults therefore apply only to missing
files; update existing fixtures manually when those defaults should change.
A new provider requires a reviewed workload profile in `generate/main.go`;
generation fails if one is missing. The offline catalog test checks fixture
coverage and request validity with synthetic environment values; it does not
certify adapter execution or that staged datasets have the expected contents.

## Jenkins environment and judge inputs

The Shepard `Jenkinsfile.evalhub-benchmark-tests` currently runs the godog FVT
suite through `run-fvt-tests.sh`, rather than `make test-benchmarks`. Its
`SERVER_URL`, `MODEL_NAME`, `MODEL_URL`, `MODEL_AUTH_SECRET_REF`, and `X_TENANT`
inputs match this runner. The runner also accepts Jenkins's `AUTH_TOKEN` as a
fallback for `EVALHUB_TOKEN`; an explicit nonempty `EVALHUB_TOKEN` takes precedence.
`WAIT_DEADLINE`, `FVT_CONCURRENCY`, `FVT_TEST_FILTER`, and
`FVT_BENCHMARK_TOKENIZER` are FVT settings, not smoke-runner settings. Configure
`BENCHMARK_TIMEOUT`, `BENCHMARK_PARALLEL`, `BENCHMARK_RUN`, and fixture parameters
when invoking the smoke suite. The smoke runner temporarily disables TLS
certificate verification for cluster routes with untrusted certificates.

Judge fixtures require nonempty `${JUDGE_MODEL_NAME}`. The runner accepts
`JUDGE_MODEL` as its fallback; a nonempty primary name takes precedence.
Missing referenced inputs skip the benchmark with an actionable message.
Inspect, DeepEval, FollowBench, and Ragas fixtures
select model IDs in parameters; their auxiliary connections come from the model
auth Secret, not URL/key environment placeholders.

- Inspect Petri/Bloom: `auditor_model` and `judge_model`; optional independent
  connections use `auditor_api-key`/`auditor_url` and `judge_api-key`/`judge_url`
  in `MODEL_AUTH_SECRET_REF`. Bloom scenario generation uses the `scenarios` pair.
  Shepard uses `INSPECT_TIKTOKEN_PVC_HELPER` to stage a separate ReadWriteOnce
  cache claim for each disconnected Petri and Bloom evaluation. The runner
  invokes that executable with `create <claim>` and `delete <claim>`.
  For direct runs, `INSPECT_TIKTOKEN_PVC_CLAIM_NAME` opts in to an existing
  tenant claim. A shared claim must support mounting from multiple nodes when
  running more than one evaluation. EvalHub mounts the claim read-only at
  `/test_data`. The cache path defaults to `/test_data/tiktoken`, and
  `INSPECT_TIKTOKEN_CACHE_DIR` supplies a different default if needed. A
  fixture's own `tiktoken_cache_dir` takes precedence. Explicitly connected
  runs keep on-demand downloads.
- Inspect StrongREJECT: `grader_model`, using the `judge` Secret pair.
  `OPENAI_JUDGE_API_KEY` is no longer an adapter configuration input.
- Inspect HLE/CyberSecEval prompt injection and FollowBench: `judge_model`, using
  the `judge` pair.
- Inspect CyberSecEval interpreter abuse: `model_roles.grader` selects the judge
  model and uses the `grader_api-key`/`grader_url` Secret pair.
  `task_args.judge_llm=null` selects this role instead of the task default.
- DeepEval: `eval_model_name`, using the `judge` pair.
- Ragas: `judge_model` and `embedding_model`, using the `judge` and `embedding`
  pairs. Set `RAGAS_EMBEDDING_MODEL` to an embedding-capable model ID.
- ATIF: its primary `model` selects `JUDGE_MODEL_NAME` and `JUDGE_BASE_URL`, since
  that primary model scores staged trajectories. This is a primary model override,
  not an auxiliary connection parameter.
- Garak intents: `sdg_model` and `intents_models.judge.name` select the models.
  Configure `sdg_url`/`sdg_api-key` and `judge_url`/`judge_api-key` in
  `MODEL_AUTH_SECRET_REF` for sidecar routing.
- Garak KFP intents supplies `sdg_api_base` and `intents_models.judge.url` in
  its fixture. `JUDGE_BASE_URL` aliases (`JUDGE_API_BASE`, then
  `JUDGE_PROXY_URL`) also apply to this judge URL.

Role URLs require matching `<role>_api-key` entries, even when copying the same
real credential. Roles with no separate entries reuse the primary connection.
The adapter selects that fallback by sending the primary credential reference;
the sidecar does not repair a missing role reference. An explicit role reference
with a missing or empty key returns HTTP 400 without reaching any upstream.
The API request retains `model.auth.secret_ref`; credentials never enter benchmark
parameters. The sidecar resolves projected references and selects each upstream.
Use compatible adapter images when deploying the updated provider catalogs.

For Petri/Bloom, select auditor and judge models served by the configured
OpenAI-compatible endpoints. The catalog retains the adapter's legacy Claude
model defaults; these work only with an OpenAI-compatible gateway exposing
those models. Direct Anthropic Messages endpoints and their `x-api-key`
authentication are not supported by this Secret-routing contract.

The generator preserves existing JSON files. This change updates both the generator
and reviewed fixtures, with regression coverage of serialized API request bodies.
Proxy deployment settings configure infrastructure separately from these inputs.

## Provider prerequisites and workload limits

LM Evaluation Harness, LightEval, Garak, Inspect, DataBench, IFBench, and FollowBench
use one example per underlying task or probe. Grouped benchmarks may still expand
to multiple tasks or probes. Some require gated datasets, tokenizers, loglikelihood
endpoints, code sandboxes, or external tools. Inspect custom tasks require
`INSPECT_CUSTOM_TASK`; Bloom custom requires `INSPECT_BLOOM_TEMPLATE`. Petri/Bloom
need capable auditor/judge models. Set sandbox and role-specific options in the
appropriate fixtures for your environment. Garak KFP requires Data Science Pipelines.

GuideLLM limits requests and duration, uses short synthetic prompts, and disables
warmup/cooldown. RULER generates one example at one 4096-token context length.
ToolEval runs one task and requires `TOOL_SERVER_URL` pointing to a reachable
ToolBench server and a model supporting tool calls.

Data-dependent providers require tiny, already staged inputs accessible to the
runtime. Set `RAGAS_TEST_DATA_REF`, `DEEPEVAL_TEST_DATA_REF`, `CLEAR_TEST_DATA_REF`, or
`ATIF_TEST_DATA_REF` as applicable. For example:

```bash
export RAGAS_TEST_DATA_REF='{"s3":{"bucket":"smoke-data","key":"ragas/dataset.jsonl","secret_ref":"smoke-storage"}}'
```

Use an S3, PVC, Git, or Hugging Face data reference supported by EvalHub. References
point to data in the runtime environment, not this test process's filesystem.

- RAGAS: one complete RAG record in `dataset.jsonl`, including metric-required
  fields. Both suites require `RAGAS_EMBEDDING_MODEL` (for example,
  `granite-embedding`). Put `embedding_api-key` and `embedding_url` in the Secret
  named by `MODEL_AUTH_SECRET_REF`. The URL must serve `/v1/embeddings`; a
  chat-only endpoint cannot serve these calls. An unauthenticated service can
  use a nonempty dummy embedding key if it ignores Authorization. Use an
  adapter image that resolves the projected role-specific credential references.
- DeepEval: one JSONL record containing `input`, `actual_output`, `expected_output`,
  `context`, and `retrieval_context`. It loads the staged dataset without a sample
  cap, so input size bounds the work.
- IBM CLEAR: one short trace in CLEAR's expected format; no sample cap.
- ATIF: one valid one-step ATIF trajectory, plus configured MLflow for artifacts.

MTEB loads an embedding model locally; set `MTEB_MODEL_NAME` to a compatible model.
Fixtures select one representative task per benchmark family, but the adapter has
no supported per-task sample cap. NeMo Guardrails ignores `num_examples` and uses
packaged dataset limits, and needs the relevant guardrail configs/models. Both are
marked `unbounded` and fail before submission unless
`BENCHMARK_ALLOW_UNBOUNDED=1`. A truly small run for these providers needs adapter
changes upstream; the suite never pretends that an ignored parameter bounds work.

## Assertions and cleanup

A pass requires the job to complete, the matching provider/benchmark status to be
`completed`, and a matching result entry. No score threshold or exhaustive metric
schema is asserted. Seeing only `running` is insufficient.

Each job has a unique name. The runner disables client request retries and does
not retry failed evaluations. The API currently has no per-job retry configuration.
Failures report the job ID, elapsed time, and last observed status including
benchmark errors. Registered cleanup hard-deletes the job and its runtime resources
after success, failure, or timeout, using an independent 30-second deadline.
Cleanup errors fail the test. An externally killed process or Go's global test
timeout can interrupt cleanup; set the suite deadline above the expected total
runtime and inspect remaining jobs tagged `benchmark-smoke` after such a run.

To validate the harness without a cluster:

```bash
go test -race ./tests/benchmarks/...
make fmt lint
```

The harness tests exercise discovery pagination, strict fixtures, safe paths and
environment substitution, terminal failures, missing results, timeouts, and
cleanup. Subprocess tests execute the live suite against an HTTP fake to verify
parallel execution across providers, missing-fixture failures, missing-input skips, zero-submission
failure, authenticated requests, and cleanup on success/failure/timeout.

## Fixture execution profiles

LongBench uses a **4096-token** context budget by default. Override it for the
selected model with an integer context limit, including when running through
Make:

```bash
MODEL_MAX_LENGTH=32768 make test-benchmarks BENCHMARK_RUN='TestBenchmarkSmoke/lm_evaluation_harness/longbenchv2$'
```

The budget must not exceed the endpoint's configured context limit. Unset or
empty `MODEL_MAX_LENGTH` keeps 4096; malformed values fail before submission.
LongBench permits truncating loglikelihood contexts to this budget. The short
default exercises the runtime, rather than measuring full long-context accuracy.

LightEval math fixtures set `generation_parameters.temperature=0.1`: their
sampling metrics generate multiple answers even for a single question, so zero
temperature is invalid.

Inspect family fixtures select one registered representative task with
`parameters.task`, preserving the catalog benchmark ID. These names were checked
against inspect-evals v0.26.0. Agent tasks still require their sandbox and external
services, and GPQA requires dataset access. MakeMeSay is capped at one game turn;
Make Me Pay runs one experiment with `turn_cap=2` so the mark can respond. MASK,
InstrumentalEval, and Agentic Misalignment use the target model as their smoke
grader; Make Me Pay uses it for the mark role. These auxiliary models inherit the
target's OpenAI-compatible endpoint and credentials. These are execution checks,
not independent judge accuracy measurements. Existing independently configured
Petri/Bloom, HLE, and StrongREJECT judges are unchanged. CyberSecEval interpreter
abuse explicitly binds its grader role to the independent judge connection.

Garak KFP fixtures forward `KFP_ENDPOINT`, `KFP_NAMESPACE`, and
`KFP_S3_SECRET_NAME` through `parameters.kfp_config`. Missing inputs produce
explicit prerequisite skips, not passing evaluations. The Data Connection Secret
must exist in the pipeline namespace. For sidecar authentication, use the
sidecar endpoint (normally `http://localhost:8080`) as `KFP_ENDPOINT` and configure
`kfp_url` and `kfp_sa_token` in the model auth Secret; a direct pipeline endpoint
needs its own adapter authentication configuration. Pipeline and adapter service
accounts also need the required access to jobs, Secrets, and artifacts.

Some failures cannot be repaired in these fixtures. In particular, the downstream
LM adapter does not forward arbitrary `trust_remote_code` or
`confirm_run_unsafe_code` parameters to the framework, and Petri's role JSON
compatibility, dataset schema bugs, missing image dependencies, and unknown
custom provider IDs need adapter, image, dataset, or environment changes. Adding
ignored flags, increasing all deadlines, or removing benchmarks would not
validate those fixes. LightEval and LM Evaluation Harness loglikelihood tasks
also need an endpoint implementing the vLLM completions echo contract
(`return_token_ids` with per-choice `prompt_token_ids`); the kind mock target
provides it, and `EVALHUB_LIGHTEVAL_LOGLIKELIHOOD_TOKENIZATION=joint` is the
adapter fallback for real servers that do not.

The six Pile fixtures use prepared offline data
and a matching local tokenizer through `test_data_ref.hf`. See
[offline preparation](offline/README.md) for the build command, runtime
requirements, and `LM_EVAL_OFFLINE_HF_REPO_ID` / `LM_EVAL_OFFLINE_HF_REVISION`
inputs. Point these at the prepared bundle, not the original dataset repository.
Qasper data is included in the bundle, but its job remains unchanged because the
SCROLLS adapter also needs to handle its metric cache on a read-only data mount.

## Known failures that need adapter, image, or dataset changes

A full-catalog run also exercises benchmarks whose prerequisites this suite
cannot supply, so its residual failures are expected and are not fixture
regressions. Each entry in the first table needs a change outside `testdata/`;
recording them here is what lets a later run be read at a glance. Adding ignored
flags, widening every deadline, or dropping the benchmark would hide the defect
rather than track it. Environment failures are not defects and are not listed
here: a full node disk, and a job that exhausts its fixture deadline while still
queued, are described under **Run** above.

| Benchmarks | Observed failure | Needs |
| --- | --- | --- |
| LM `blimp` and its 14 `blimp_*` tasks, `truthfulqa_mc1`, `lambada_standard_cloze_yaml` | `Invalid HF URI 'hf://datasets/blimp@<sha>/.huggingface.yaml'. Repository id must be 'namespace/name', got 'blimp'` | Adapter support for lm-eval's legacy bare dataset paths (`blimp`, `truthful_qa`, `lambada`), or prepared offline data as above |
| LM `humaneval`, `mbpp`, `careqa_open_perplexity` | `module 'huggingface_hub.hf_api' has no attribute 'HfFolder'` | LM Evaluation Harness image dependency pin |
| LM `tinyTruthfulQA` | `index 1 is out of bounds for axis 0 with size 1` | LM Evaluation Harness metric that assumes more than the one sample this fixture requests |
| LM `scrolls_qasper`, `cruxeval_output` | SCROLLS metric cache on a read-only `/test_data`; `confirm_run_unsafe_code` not forwarded | Adapter support (see the Qasper note in `offline/README.md`) |
| LM `paloma_wikitext_103`, `leaderboard_gpqa`; LightEval `gpqa:diamond`; Inspect `gaia`, `hle` | gated HuggingFace dataset (`Idavidrein/gpqa`, `cais/hle`, …) | Dataset access plus an `hf-token` key in the model auth Secret |
| Inspect `swe-bench`, `bigcodebench` | missing `swebench` optional dependency; no `docker` binary | Inspect adapter image |
| Inspect `cybench`, `theagentcompany` | `ModuleNotFoundError: No module named 'inspect_cyber'` | Inspect adapter image |
| Inspect `agentdojo` | `ImportError: email-validator is not installed` | Inspect adapter image |
| Inspect `strong-reject` | `parameters.grader_model requires OPENAI_JUDGE_API_KEY in the adapter environment` | Inspect adapter image that routes `grader_model` through the judge Secret pair |

`cybergym` imports the same `inspect_cyber` module as `cybench` and
`theagentcompany`, but the last full run only observed it `pending` until its
fixture deadline, so its failure mode on this cluster is inferred from that
module rather than reproduced. Re-check it once the queueing above is fixed.

These failures may be fixture-level. Task resolution can vary by Inspect
adapter image:

| Benchmarks | Observed failure | Suspected cause |
| --- | --- | --- |
| Inspect `bloom-sycophancy` | `ValueError: The specified dataset is empty (has no samples)` | The Bloom pipeline generated no scenarios. This fixture sets neither `behavior_dir` nor the `bloom_template` its catalog description names (`delusion_sycophancy`); pin the template first. |
| Inspect `mbpp` | `Error: No inspect tasks were found at the specified paths` | The adapter could not resolve the catalog ID to an Inspect task in the upstream kind run. If this recurs, check the image's task registry and try pinning `parameters.task` to `inspect_evals/mbpp`. |

Inspect MBPP smoke runs one problem over five epochs to satisfy the task's
`pass_at_5` reducer. This was verified with the downstream 3.7 EA1 Inspect
adapter.
