# Feature Tests

This directory contains Cucumber/Gherkin feature tests for the eval-hub using the [godog](https://github.com/cucumber/godog) framework.

## Test Execution Modes

The tests support two execution modes:

### Remote Server Mode

When the `SERVER_URL` environment variable is set, the tests will run against a remote server instead of starting a local instance.

```bash
export SERVER_URL="https://api.example.com"
```

The `SERVER_URL` should be a fully qualified URL (e.g., `http://localhost:8080` or `https://api.example.com`).

If the remote server requires authentication, set:

```bash
export AUTH_TOKEN="your-token"
export X_TENANT="tenant-namespace"
```

For a remote cluster with a private certificate authority, obtain its CA
certificate bundle from the cluster administrator and set:

```bash
export FVT_CA_CERT_PATH="/absolute/path/to/cluster-ca.pem"
```

The PEM bundle is added to system trust for API requests, metrics scrapes,
MCP backend requests, and the `MODEL_URL` connectivity check. Certificate chain
and hostname validation remain enabled for those clients when the CA is loaded.
An unreadable file or a bundle without PEM certificates fails suite setup for
API/metrics/MCP clients. With this setting unset, those clients use system trust.
The tests do not read the CA from kubeconfig automatically. This setting does
not configure certificate trust inside evaluation job containers or the
separate MLflow and OCI clients.

Temporary exception for the `MODEL_URL` preflight only: if `FVT_CA_CERT_PATH` is
unset, that connectivity check skips TLS verification so provider/benchmark
scenarios are not skipped on runners that do not yet trust the model endpoint
CA (for example Jenkins). If the path is set but the CA file is unreadable,
suite setup (`setUpTestConf`) fails before the preflight runs — fix the file or
unset the path to use the temporary bypass. Prefer configuring a readable
`FVT_CA_CERT_PATH` so the preflight verifies TLS like the other clients; remove
the bypass once the runner CA is in place.

When the test runner cannot reach a model endpoint because of its network path,
set `MODEL_ENDPOINT_PREFLIGHT_WARN_ONLY=true` to continue with the evaluation
scenarios. The in-cluster evaluation jobs remain responsible for validating
model access; HTTP responses such as authentication failures are still treated
as unreachable.

### Model Overrides (Required)

Set the model fields in the test payloads using environment variables:

- `MODEL_URL` (defaults to `http://test.com`)
- `MODEL_NAME` (defaults to `test`)
- `FVT_BENCHMARK_TOKENIZER`: matching Hugging Face tokenizer ID or a path accessible
  inside the adapter container. Set this separately when `MODEL_NAME` is a deployment alias.
  Connected runs retain `google/flan-t5-small` when unset or empty; this default has
  no chat template, so chat-template benchmarks require a compatible tokenizer override.
  Disconnected runs continue to use `/test_data/tokenizer`, ignoring this override;
  stage a tokenizer compatible with the model and benchmark requirements at that path.

Example:

```bash
export MODEL_URL="http://granite-llm-metrics.prabhu.svc.cluster.local:8080/v1"
export MODEL_NAME="granite-llm"
# Set this to the actual tokenizer for the model behind the endpoint:
export FVT_BENCHMARK_TOKENIZER="<matching-tokenizer-id>"
```

Run all feature tests:

```bash
go test ./tests/features/...
```

### Ragas model connections (required for the Ragas provider scenario)

Both Ragas suites call `/v1/embeddings`. Set the embedding model ID and use the
existing model-auth Secret for the connection. A chat-only MaaS endpoint cannot
serve embedding calls. For example:

```bash
export RAGAS_EMBEDDING_MODEL="granite-embedding"
export MODEL_AUTH_SECRET_REF="ragas-model-connections"
```

Use your deployment's actual model ID. In the Secret named by
`MODEL_AUTH_SECRET_REF`, retain the evaluated model's `api-key` and add
`embedding_api-key` and `embedding_url` (for example,
`http://granite-embedding:8080/v1`). For an unauthenticated embedding service
that ignores Authorization, the embedding key can be a nonempty dummy value.
The adapter receives `embedding_api-key:ref` and a projected sidecar URL; the
sidecar selects the embedding upstream and injects its real key. No embedding
URL environment variable or `OPENAI_API_KEY` injection is required.

Both suites receive `RAGAS_EMBEDDING_MODEL`; the payload reports a configuration
error before submission if that setting is missing or blank. Use an adapter
image that reads the role-specific projected Secret entries. Optional
`judge_api-key` and `judge_url` entries select a separate judge connection;
without them Ragas uses the evaluated model's endpoint and credential.

### ATIF scenario requirements

The scenarios use `MODEL_URL`, `MODEL_NAME`, and `MODEL_AUTH_SECRET_REF`. The
FVT requires `MODEL_AUTH_SECRET_REF` to name an existing Secret in the evaluation
job's namespace, even when the model endpoint does not require authentication.
They also require `MLFLOW_TRACKING_URI`. Test data is cloned from
`eval-hub/eval-hub-contrib` at the pinned revision in the fixture; evaluation
pods need GitHub access. Set `ATIF_TEST_DATA_GIT_REF` to override the revision.

### Local Server Mode (Default)

If `SERVER_URL` is not set, the tests will automatically start the server in a separate goroutine before running the test suite. The server will be started on:

- Port `8080` by default, or
- The port specified by the `PORT` environment variable

```bash
# Use default port 8080
go test ./tests/features/...

# Use custom port
export PORT=9090
go test ./tests/features/...
```

When running in local server mode, the tests will:

1. Start the server in a background goroutine during test suite initialization
2. Wait for the server to be ready by checking the health endpoint
3. Automatically shut down the server after all tests complete

## Benchmark provider selection

The `@benchmark_providers` scenarios use a curated subset of the provider
catalogs for runs against a model endpoint:

- Garak uses `quick`, `avid_ethics`, and `avid_performance` to keep the provider
  smoke run bounded.
- GuideLLM uses `throughput` and `quick_perf_test`; the broader scheduling and
  performance profiles are excluded from this baseline run.
- DataBench uses `databench_lite` with a single example for result and artifact
  checks. Its test-block assertion is temporarily disabled because the provider
  has no agreed `pass_criteria.threshold` yet (RHAI-138328).
- Inspect result coverage runs groups 4 and 5. Group 4 includes HumanEval,
  MBPP, GSM8K, MATH, AIME 2024/2025, MMLU-Pro, BBH, and ARC; it omits SWE-Bench
  because the adapter image lacks its optional dependency, and MMLU/GPQA because
  Inspect cannot resolve those tasks. Group 5 includes HellaSwag, Winogrande,
  TruthfulQA, SimpleQA, BFCL, and a custom ARC-Easy task; it omits HLE/GAIA
  because their datasets are gated and AgentDojo/TheAgentCompany because their
  optional dependencies are unavailable. Petri groups 1/2 and Bloom group 3
  remain ignored because they need at least 12,289 tokens, above the current
  12,288-token endpoint limit. DocVQA remains ignored until a vision endpoint
  is configured. The test-block assertions for groups 4/5 are temporarily
  disabled while standard Inspect pass criteria are missing (RHAI-138376).
- RULER uses 13 cases split across three groups: NIAH single-noise/essay/UUID/
  multikey; NIAH needle-background/multikey-UUID/multivalue/multiquery; and
  variable-tracking/common-words/frequency-words/QA-SQuAD/QA-HotpotQA. Each uses
  a 4,096-token context and one sample to keep these runs bounded.
- LightEval uses two groups of generative tasks. The LiteLLM endpoint backend
  does not implement loglikelihood, and the affected TruthfulQA generation
  formatter requires fields absent from its dataset. The baseline also omits
  the AIME and LiveCodeBench cases.
- ATIF covers one trajectory benchmark with separate result-verification and
  MLflow artifact-readback scenarios.
- LM Evaluation Harness omits ACLUE, CMMLU, SCROLLS, and Pile tasks that fail
  dataset loading because remote-code trust is not enabled. It also omits
  `careqa_open_perplexity` and `tinyTruthfulQA`, which require additional
  packages, and the affected HumanEval/MBPP tasks that require code execution
  opt-in or are unavailable in the adapter.
- CLEAR artifact scenarios are ignored until the target environment supplies a
  seeded MLflow trace experiment. MTEB uses `MTEB_MODEL_NAME` when set, otherwise
  it defaults to `sentence-transformers/all-MiniLM-L6-v2`; the sample-limit
  scenario also verifies no-MLflow behavior, while the artifact scenario
  (`@mlflow`) requires an available MLflow experiment. Both MTEB scenarios are
  `@connected`: the adapter downloads the embedding model and task data from
  Hugging Face at runtime, so evaluation pods need Hugging Face access or a
  configured mirror.

These selections do not change the provider catalogs. Individual catalog
benchmarks can still be run through the opt-in [benchmark smoke suite](../benchmarks/README.md).
Keep each scenario's expected `results.benchmarks` length aligned with its
Jsonnet payload. CI checks this automatically; run the same check locally
without a server or cluster:

```bash
go test ./tests/features -run '^TestBenchmarkProviderFixtureCounts$'
```

## Test Structure

- **Feature files** (`.feature`): Gherkin syntax test scenarios
- **Step definitions** (`step_definitions_test.go`): Implementation of test steps
- **Test suite** (`suite_test.go`): Test suite configuration and initialization

## Test tags

| Tag | Use |
| --- | :-- |
| `@collections` | Used to run just the collections tests |
| `@evaluations` | Used to run just the evaluations tests |
| `@post_processing` | Standalone post-processing API scenarios in `standalone_post_processing.feature`; run with `GODOG_TAGS="@post_processing"` against the embedded local FVT server. |
| `@providers` | Used to run just the providers tests |
| `@info` | Authenticated service metadata and tenant queue tests in `info.feature` |
| `@mcp` | MCP tool and resource scenarios in `mcp.feature` |
| `@cluster` | Tests that require the Kubernetes cluster runtime (default `make test-fvt` excludes them via `~@cluster` in `FVT_TAGS`) |
| `@collection_generation_quality` | [Collection generation quality scoring](COLLECTION_GENERATION_QUALITY.md), selected by the dedicated Shepard job |
| `@local_runtime` | Scenarios that require a **fully functional local evaluation runtime**—eval-hub in local mode (embedded FVT server with `LocalMode`, or a binary started with `--local`). Use for flows such as local evaluation jobs that run to completion. Distinct from `@cluster`. **Excluded by default for `make test-fvt`/CI** via `~@local_runtime` in Makefile `FVT_TAGS`; `suite_test.go` only defaults to `~@ignore`, so plain `go test ./tests/features/...` does not exclude `@local_runtime` unless you set `GODOG_TAGS` |
| `@local` | Still used on some evaluation scenarios in `evaluations.feature` for local (non-cluster) job flows; prefer `@local_runtime` for new scenarios that depend on full local job/runtime execution |
| `@gpu` | GPU resource management scenarios in `gpu_resources.feature`; requires a cluster with GPU test setup (see `GPU_TESTING.md`) |
| `@kueue` | Scenarios that require Kueue queue integration (`evaluation_jobs.feature`, `gpu_resources.feature`) |
| `@negative` | Used to mark this as a negative test |
| `@mlflow` | Tests that only work when running with a configured mlflow service (`MLFLOW_TRACKING_URI`); includes API assertions and FVT steps that call the MLflow API. |
| `@slow` | Tests that take more than the normal timeout (currently 1 hour) |
| `@ignore` | Can be used to ignore a test |
| `@connected` | Used by the Jenkins jobs and set when running on a connected cluster |
| `@disconnected` | Used by the Jenkins jobs and set when running on a disconnected cluster |
| `@hardware_profile` | Hardware profile API and Kubernetes Job adapter resource tests in `evaluation_jobs.feature`; require pipeline env vars (see below). |
| `@metrics` | Prometheus `/metrics` scrape tests in `metrics.feature`; in cluster/remote mode require `METRICS_URL` (see below). |
| `@logs` | Evaluation job log collection scenarios in `evaluation_local_jobs.feature` and `evaluation_jobs.feature` |
| `@otel` | Verifies adapter log records are exported to an in-process OTLP collector (`evaluation_local_jobs.feature`). The embedded local-runtime server points `OTEL_EXPORTER_OTLP_ENDPOINT` at a test `GRPCLogsCollector`, and the scenario asserts the adapter's log records (including `EVALUATION COMPLETE`) arrive with `INFO` severity, `evalhub.job_id` / `evalhub.benchmark_id` attributes, and trace/span correlation. Requires `@local_runtime` (excluded by default; opt in via `GODOG_TAGS`). |
| `@pvc` | Evaluation jobs that mount offline test data from a PersistentVolumeClaim (`evaluation_jobs.feature`). Defaults: claim `evalhub-offline-test-data`, `sub_path` `staging`. Override with `TEST_DATA_PVC_CLAIM_NAME` / `TEST_DATA_PVC_SUB_PATH`. Missing-PVC negative case uses `TEST_DATA_PVC_MISSING_CLAIM_NAME` (default `evalhub-offline-test-data-does-not-exist`) and waits up to 5m for operator failure sync. Opt in with `GODOG_TAGS="@pvc"`. |
| `@git` | Evaluation jobs that clone offline test data from a git repository (`evaluation_jobs.feature`). Defaults: `TEST_DATA_GIT_URL`=`https://github.com/eval-hub/eval-hub`, `TEST_DATA_GIT_REF`=`main`, `TEST_DATA_GIT_SUB_PATH`=`tests/git-testdata` (`arc_easy` + tokenizer; see `tests/git-testdata/README.md`). The main happy-path job runs two git benchmarks (`arc_easy` + nested `truthfulqa_mc1` via `TEST_DATA_GIT_NESTED_SUB_PATH`, default `tests/git-testdata/staging_sub_path`) and asserts `resolved_sha` is absent on create then populated after completion. Optional: `TEST_DATA_GIT_TAG_REF`; `TEST_DATA_GIT_SHA_REF` / `TEST_DATA_GIT_SHA_URL` (SHA scenario defaults to `TEST_DATA_GIT_REF`/`main`; set `TEST_DATA_GIT_SHA_REF` to a real hex commit SHA for commit-checkout coverage), blocked-host via `TEST_DATA_GIT_BLOCKED_URL`, bad-ref via `TEST_DATA_GIT_BAD_REF`, http+secret_ref negative via `TEST_DATA_GIT_HTTP_URL`, missing sub_path via `TEST_DATA_GIT_BAD_SUB_PATH`. Job-wait negatives (bad ref, missing sub_path) poll every 10s for up to 5m (same as missing-PVC); API-only negatives return 400 immediately. Requires cluster egress to the git host (or an internal mirror). Until `tests/git-testdata` is on the target ref, set `TEST_DATA_GIT_REF` accordingly. Opt in with `GODOG_TAGS="@git"`. |
| `@hf` | Evaluation jobs that download offline test data from Hugging Face Hub (`evaluation_jobs.feature`). Defaults: `TEST_DATA_HF_REPO_ID`=`eval-hub-test/evalhub-offline-testdata`, `TEST_DATA_HF_REVISION`=`main`, nested `truthfulqa_mc1` via `TEST_DATA_HF_NESTED_SUB_PATH`=`staging_sub_path` (public mirror of `tests/git-testdata` on HF). One happy-path job runs `arc_easy` (full repo, branch revision) + `truthfulqa_mc1` (nested `sub_path`) and asserts `resolved_sha` is absent on create then populated after completion; set `TEST_DATA_HF_SHA_REVISION` to a real hex commit SHA to exercise pinned revision on `arc_easy` without a separate scenario. Runtime failures: one job covers invalid `repo_id` + bad `revision`; missing `sub_path` stays a separate job. Optional env: `TEST_DATA_HF_BAD_REPO_ID` (default `eval-hub-test/invalid-db`), `TEST_DATA_HF_BAD_REVISION`, `TEST_DATA_HF_BAD_SUB_PATH`. Job-wait negatives poll every 10s for up to 5m; API-only negatives return 400 immediately. Requires cluster egress to huggingface.co (or configure the init image with `HF_ENDPOINT` for a mirror). Opt in with `GODOG_TAGS="@hf"`. |
| `@gha-wheel-sanity` | Local-runtime wheel validation scenario run by `scripts/gha_wheel_sanity_test.sh` during GHA wheel checks |

### Non-admin RBAC jobs

Run the user and viewer features as separate jobs. Each job must use the token
and `X-User` for the same identity; do not combine the role tags in one run.
Set `X-Tenant` to the namespace being tested (for ATRIS, `tenant`). Both
features are tagged `@cluster`, so the default `make test-fvt` run excludes
them; set `GODOG_TAGS` explicitly for either non-admin job.

| Job identity | Feature path | `GODOG_TAGS` |
| --- | --- | --- |
| EvalHub user | `tests/features/non_admin_user.feature` | `@non-admin_user` |
| EvalHub viewer | `tests/features/non_admin_viewer.feature` | `@non-admin_viewer` |

Configure a separate Jenkins job and identity credential for each row. In each
job, `AUTH_TOKEN` and `X_USER` must belong to the same role identity. Set
`SERVER_URL`, `X_TENANT`, `GODOG_PATHS`, and `GODOG_TAGS` to the matching
feature and tag above. Supply these additional variables:

| Job | Additional environment variables |
| --- | --- |
| User | `USER_COLLECTION_ID`, `USER_PROVIDER_ID`, `MODEL_URL`, `MODEL_NAME`, `MODEL_AUTH_SECRET_REF`, `MLFLOW_TRACKING_URI`, `MLFLOW_CA_CERT_PATH` (optional for a private MLflow CA), `MLFLOW_CLEANUP_TOKEN`, `WAIT_DEADLINE` |
| Viewer | `VIEWER_JOB_ID`, `VIEWER_COLLECTION_ID`, `VIEWER_PROVIDER_ID`, `VIEWER_MLFLOW_EXPERIMENT_ID`, `MLFLOW_TRACKING_URI`, `MLFLOW_CA_CERT_PATH` (optional for a private MLflow CA), `WAIT_DEADLINE` |

For example, the user job can run:

```bash
mkdir -p bin
GODOG_PATHS=tests/features/non_admin_user.feature \
GODOG_TAGS='@non-admin_user' \
go test -v -timeout=360m ./tests/features
```

Use the viewer row's path and tag in the separate viewer job. Keep credentials
in the Jenkins credential store; do not place tokens in feature files or logs.

The resource IDs must identify existing resources in the selected tenant. The
viewer's `VIEWER_JOB_ID` must identify a job that the viewer can read.

The `@mlflow` scenarios need `MLFLOW_TRACKING_URI` for the same workspace. The
direct RBAC probes verify MLflow TLS; they use system trust by default and add
the PEM bundle in `MLFLOW_CA_CERT_PATH` when set. This is separate from
`FVT_CA_CERT_PATH`, which configures the EvalHub API and other FVT clients. The
user job feature submits model-backed evaluations, so `MODEL_URL` and
`MODEL_NAME` must be usable and `MODEL_AUTH_SECRET_REF` must name a model-auth
Secret in the tenant. `MLFLOW_CLEANUP_TOKEN` must be a separate credential
authorized to search for and delete experiments in that workspace; keep it in
the Jenkins credential store. Configure `WAIT_DEADLINE` if the default
30-minute job wait is unsuitable.

The expected permissions are:

| Resource | Viewer | User |
| --- | --- | --- |
| EvalHub evaluations | `get`, `list` | `get`, `list`, `create`, `update`, `patch`, `delete` |
| Collections and providers | `get`, `list` | `get`, `list` |
| Evaluation status events | Writes denied | `create` denied |
| MLflow experiments | Access denied | `get`, `list`, `create` allowed; `update`, `delete` denied |

The user MLflow scenario creates a uniquely named experiment with `AUTH_TOKEN`
and removes it in scenario teardown. The cleanup credential must not match
`AUTH_TOKEN`. Cleanup runs even if an assertion fails after creation. For a
local run, disable Bash tracing before exporting the token so xtrace does not
write its expanded value to stderr:

```bash
set +x
export MLFLOW_CLEANUP_TOKEN="$(oc whoami -t)"
```

With tracing disabled before the export, this command does not print the token.

### Disconnected benchmark fixture assets

In disconnected mode, the shared Jsonnet `benchmark()` helper assigns each benchmark a separate S3 bundle prefix:

```text
s3://mlpipeline/offline/fvt/benchmarks/<provider_id>/<benchmark_id>/
```

The prefix is a folder boundary (including the trailing slash), not an exact object key. The init container strips this prefix when writing files to `/test_data`, so each bundle must preserve the layout expected by its adapter and include only that benchmark's required dataset/cache and tokenizer. The test-data mirror pipeline must publish the corresponding bundle for each benchmark fixture. Do not point these fixtures at the entire `offline` catalog; `TEST_DATA_S3_KEY` remains for standalone fixtures that explicitly exercise a generic S3 reference and does not override the benchmark-scoped prefixes.

### Metrics tests (`@metrics`)

Prometheus metrics are served on a **dedicated port** (default `8081`) and are scraped directly, not through kube-rbac-proxy. API requests continue to use `SERVER_URL`; scrape requests use `METRICS_URL`.

| Mode | `METRICS_URL` |
| --- | --- |
| Local embedded server (default) | Optional; defaults to the API base URL (`http://localhost:8080` or `PORT`) because local mode serves `/metrics` on the main router |
| Remote / cluster (`SERVER_URL` set) | **Required** — e.g. `http://evalhub-metrics.evalhub.svc.cluster.local:8081` |

```bash
export SERVER_URL="https://evalhub.example.com"
export METRICS_URL="http://evalhub-metrics.evalhub.svc.cluster.local:8081"
export AUTH_TOKEN="..."
export X_TENANT="tenant"
GODOG_TAGS="@metrics" go test -v ./tests/features/...
```

If `SERVER_URL` is set but `METRICS_URL` is not, `@metrics` scenarios are **skipped**.

### Service info tests (`@info`)

`info.feature` checks the authenticated `GET /api/v1/info` response, including build metadata and the hardware_profiles array. Requests use `X_TENANT` and `X_USER` (defaulting to `test-tenant` and `test-user`); remote cluster runs also need `AUTH_TOKEN`.

Run the general response scenario with `GODOG_TAGS="@info && ~@cluster" go test -v ./tests/features/...`. Run the hardware profile scenario with `GODOG_TAGS="@info && @cluster" go test -v ./tests/features/...` after setting the hardware profile environment variables below.

To compare returned build metadata with a known deployment, optionally set any of these variables:

```bash
export TEST_INFO_VERSION="1.2.3"
export TEST_INFO_BUILD="1234"
export TEST_INFO_BUILD_DATE="2026-10-01T12:00:00Z"
export TEST_INFO_GIT_HASH="abc123"
```

The `@cluster` hardware profile scenario is excluded by default. Set `TEST_INFO_HARDWARE_PROFILE_NAME` to an enabled profile available to `X_TENANT` and include `@cluster` in the Godog tag expression. Set `TEST_INFO_OTHER_TENANT_HARDWARE_PROFILE_NAME` to a queue-backed profile whose LocalQueue exists only in another tenant to assert isolation. The scenario is skipped when `TEST_INFO_HARDWARE_PROFILE_NAME` is unset.

### Hardware profile tests (`@hardware_profile`)

These scenarios validate that evaluation job APIs accept and persist `hardware_config.hardware_profile_name`, and that the created Kubernetes Job adapter container receives CPU/memory from the referenced profile. They do **not** create `HardwareProfile` CRs or fetch profile specs in the test binary — the pipeline supplies the profile name and expected adapter resources via environment variables.

**Pipeline / cluster prerequisites** (outside the test binary):

1. Confirm `hardwareprofiles.infrastructure.opendatahub.io` CRD is installed (e.g. `oc get crd hardwareprofiles.infrastructure.opendatahub.io`).
2. Ensure the EvalHub deployment sets `EVALHUB_HARDWARE_PROFILES_NAMESPACE` to the platform namespace that holds HardwareProfiles (typically `opendatahub` or `redhat-ods-applications`), and that a `HardwareProfile` exists there.
3. Export its name and expected adapter resources (must match the profile's `defaultCount` / `maxCount` for CPU and memory):

   ```bash
   export TEST_HARDWARE_PROFILE="your-profile-name"
   export TEST_HARDWARE_PROFILE_CPU_REQUEST="1"
   export TEST_HARDWARE_PROFILE_MEMORY_REQUEST="1Gi"
   export TEST_HARDWARE_PROFILE_CPU_LIMIT="2"
   export TEST_HARDWARE_PROFILE_MEMORY_LIMIT="2Gi"
   ```

4. Grant the FVT test runner **`get`/`list` on `jobs`** in the tenant namespace (to inspect the adapter container). Hardware profile steps use a FVT Kubernetes client that **prefers `KUBECONFIG`** (pipeline `oc login`) over in-cluster credentials, then falls back to in-cluster config for local runs inside the cluster. The test process does not read `HardwareProfile` CRs or cluster-scoped CRDs.

If any required env var above is unset, `@hardware_profile` scenarios are **skipped** (default `make test-fvt` behavior).

Run only hardware profile scenarios against a remote server:

```bash
export SERVER_URL="https://evalhub.example.com"
export AUTH_TOKEN="..."
export X_TENANT="tenant"
export TEST_HARDWARE_PROFILE="fvt-hardware-profile"
export TEST_HARDWARE_PROFILE_CPU_REQUEST="1"
export TEST_HARDWARE_PROFILE_MEMORY_REQUEST="1Gi"
export TEST_HARDWARE_PROFILE_CPU_LIMIT="2"
export TEST_HARDWARE_PROFILE_MEMORY_LIMIT="2Gi"
GODOG_TAGS="@hardware_profile" go test -v ./tests/features/...
```

Note that if you want to run a single test you can add a tag to the test,
such as `@focus` and then set the environment variable `GODOG_TAGS`:

```shell
export GODOG_TAGS=@focus
make clean test-fvt-server
```

To **include** `@local_runtime` scenarios while keeping other default exclusions, override the tag expression (drop `~@local_runtime`). With Make, `FVT_TAGS` is passed through to `go test` and overrides the Makefile default when set in the environment:

```shell
FVT_TAGS='--godog.tags=~@ignore && ~@mlflow && ~@cluster' make test-fvt-server
```

Or set `GODOG_TAGS` for a plain `go test ./tests/features/...` run (see `suite_test.go`; this replaces the built-in default expression entirely).

## Running Tests

### Using Make

The recommended way to run the feature tests is using the Make target:

```bash
make test-fvt
```

or run the FVT tests against a running server,
the make target will run up the server and stop it after the tests,
this target is useful when you want to look at the service logs
which will be stored in the `bin` directory:

```bash
make test-fvt-server
```

Two convenience wrappers set `FVT_TAGS` for local runs against a started server:

```bash
make test-fvt-server-local          # excludes @mlflow (no MLflow server needed)
make test-fvt-server-local-mlflow   # includes @mlflow; start MLflow first (see tests/mlflow)
```

`test-fvt-server-local-mlflow` needs a reachable MLflow tracking server; start one
with `make start-mlflow` from `tests/mlflow/` (and set `MLFLOW_TRACKING_URI` if it
is not the default).

This runs the tests with verbose output enabled.

### Using Go Test Directly

Run all feature tests:

```bash
go test ./tests/features/...
```

Run with verbose output:

```bash
go test -v ./tests/features/...
```

Run a specific feature:

```bash
go test -v ./tests/features/... -run TestFeatures -godog.paths=tests/features/evaluations.feature
```
