# Reference agent benchmarks

Two reproducible agent benchmarks used to qualify EvalHub **sandboxed agent
evaluations** in the OpenShell Phase 1 pilot ([RHAI-152032](https://redhat.atlassian.net/browse/RHAI-152032)):

| Benchmark | Tool | Task |
| --- | --- | --- |
| `agent-local-lookup` | `lookup` against the **bundled fixture** (`fixtures/lookup.json`) | Answers inventory-code questions; no network access beyond the model endpoint under test. |
| `agent-remote-lookup` | `lookup` against an **administrator-approved remote lookup service** (`GET /lookup/{key}`) | Identical loop and scoring; requires the service's destination to be in the sandbox egress policy. |

Both benchmarks share the same agent loop, the same deterministic scorer and
the same bounded result contract, so a run proves the full path — model
endpoint → agent loop → tool call inside the sandbox → deterministic scoring →
bounded result — with nothing variable but the tool's transport.

**This is pilot qualification code, not a production benchmark catalog.** The
provider registration in `catalog/reference-agent.yaml` is test-only and must
not be copied into `config/providers/`.

## Layout

```text
reference-agents/
├── catalog/reference-agent.yaml   # TEST-ONLY EvalHub provider registration
├── fixtures/lookup.json           # the world: entries + task sets (source of truth; symlink to the packaged copy in src/reference_agent/fixtures/)
├── src/reference_agent/           # the benchmark implementation (stdlib only)
│   ├── agent.py                   # the agent loop (sequential, fixed prompts, step limit)
│   ├── benchmarks.py              # task registry + strict fixture validation
│   ├── client.py                  # minimal OpenAI-compatible chat completions client
│   ├── lookup_service.py          # reference implementation of an approved lookup service
│   ├── result.py                  # bounded JSON result document (schema + byte cap)
│   ├── scorer.py                  # deterministic normalized exact-match scorer
│   └── tools.py                   # the lookup tool (local fixture / remote HTTP)
├── tests/                         # pytest suite with a scripted mock model + mock service
├── Containerfile                  # sandbox image build (unpublished)
└── pyproject.toml                 # package metadata; no runtime dependencies
```

## How the benchmarks behave

1. The launcher builds a **job file** from trusted configuration (never from the
   evaluation request) and delivers it with the job. See below.
2. The agent reads the job file, runs the tasks one at a time against the model,
   calling `lookup` as instructed by the system prompt it is given.
3. Each answer is scored by normalized exact match (NFKC, caseless, whitespace
   and punctuation-insensitive). No model-based judgment anywhere.
4. stdout carries exactly one bounded JSON result document; logs go to stderr.

Scoring requires the tool: the expected answers are synthetic inventory codes
that cannot be known without the lookup tool, and questions are phrased so the
key is not present in the question text.

### Job file contract (`evalhub.reference-agent.job/v1`)

The benchmark reads whichever job file resolves. Resolution precedence (first
set wins): `--job-file` > `EVALHUB_JOB_SPEC_PATH` (exported per run by the
EvalHub local runtime; the file both runtimes write) > `JOB_FILE` >
`/meta/job.json` (the Kubernetes mount default).

Two document shapes are accepted:

**A. The reference-agent job** (what you write by hand):

```json
{
  "schema": "evalhub.reference-agent.job/v1",
  "benchmark_id": "agent-local-lookup",
  "model": {"base_url": "https://model.example.test/v1", "name": "test-model"},
  "max_steps": 4,
  "max_tokens": 256
}
```

**B. A dispatched EvalHub JobSpec** (what both the Kubernetes and the local
runtime write to the job file). The CLI translates it before validation:

| JobSpec field | becomes | Notes |
| --- | --- | --- |
| `benchmark_id` | `benchmark_id` | must be a known benchmark |
| `model.url` | `model.base_url` | sidecar-rewritten localhost URL in cluster mode |
| `model.name` | `model.name` | |
| `parameters.lookup_url` | `lookup_url` | required for `agent-remote-lookup` |
| `parameters.max_steps` | `max_steps` | optional, integer 1–8 |
| `parameters.max_tokens` | `max_tokens` | optional, integer 1–1024 |

Everything else in the dispatched document (`id`, `provider_id`,
`benchmark_index`, `model.auth`, `callback_url`, `exports`, `primary_score`,
`num_examples`, `test_data_ref`, `experiment_name`, `tags`) is ignored and
never reaches the result document, the logs or the scorer. After translation
the document carries `schema: evalhub.reference-agent.job/v1` and only the
permitted fields above. Field validation (including the `lookup_url`
requirement for the remote benchmark and its absence for the local one) is
identical for both shapes.

| Field | Required | Notes |
| --- | --- | --- |
| `schema` | yes | must be `evalhub.reference-agent.job/v1` |
| `benchmark_id` | yes | `agent-local-lookup` or `agent-remote-lookup` |
| `model.base_url` | yes | `http(s)://...` OpenAI-compatible root, typically ending in `/v1` |
| `model.name` | yes | model identifier; recorded in the result |
| `lookup_url` | remote only | `http(s)://...` approved lookup service; rejected for the local benchmark |
| `max_steps` | no | integer 1–8, default 4 |
| `max_tokens` | no | integer 1–1024, default 256 |

The job file carries **no credentials**. The model API key comes from the
`MODEL_API_KEY` environment variable; the optional bearer token for the lookup
service comes from `LOOKUP_SERVICE_TOKEN` (the same variable the reference
lookup service requires when started with a token). A fixture override for
development comes from `REFERENCE_AGENT_FIXTURE`.

Unknown keys, wrong types, a non-HTTP(S) URL or a missing `lookup_url` are
rejected before any model call; the process exits 3 with empty stdout.
`https://` without a host and URLs containing whitespace are rejected as well.

### Result schema (`evalhub.reference-agent.result/v1`)

```json
{
  "schema": "evalhub.reference-agent.result/v1",
  "benchmark_id": "agent-local-lookup",
  "model": "test-model",
  "num_examples_evaluated": 3,
  "metrics": [
    {"name": "accuracy", "value": 1.0},
    {"name": "tool_use_rate", "value": 1.0}
  ],
  "overall_score": 1.0,
  "tool_calls": [
    {"name": "lookup", "ok": true, "args_sha256": "a1b2c3d4e5f6a7b8", "duration_ms": 3}
  ],
  "duration_seconds": 1.25
}
```

Bounds, enforced by `result.dumps_bounded`:

- ≤ 16 KiB serialized; stdout contains nothing but this document and one `\n`;
- at most 16 `tool_calls` records; records carry a truncated SHA-256 of the
  arguments — **never raw keys, raw tool inputs or outputs, questions or
  expected answers**, so the document is safe to surface;
- metrics are limited to `accuracy` and `tool_use_rate`, values in `[0, 1]`;
- a document that exceeds the byte cap even after records are dropped raises
  `ResultTooLarge` and the process exits 5 with empty stdout.

Exit codes: `0` completed (any score — a valid low score is a completed
evaluation), `2` usage error, `3` invalid job file, `4` model/protocol
failure (empty stdout), `5` unexpected internal error.

## Run the unit tests

```sh
make test-reference-agents
# or directly
cd reference-agents && uv run --with pytest python -m pytest
```

The suite (76 tests) uses a scripted mock model endpoint and a mock lookup service on
localhost; nothing touches the network beyond loopback.

## Editor setup (src layout)

The package uses a `src/` layout with no install required to *run the tests*.
If your Python language server reports unresolved `reference_agent` imports,
either install the package editable (`uv pip install -e ".[dev]"`), or add the
source root to your personal (untracked) `.vscode/settings.json`:

```jsonc
"python.analysis.extraPaths": ["reference-agents/src"]
```

Lint/format is `ruff check` + `ruff format` (as used by the CI's Python
regression tests); run both before committing.

## The approved lookup service

`python -m reference_agent.lookup_service --host 127.0.0.1 --port 8091 [--token …]`

serves the same fixture over HTTP (`GET /healthz`, `GET /lookup/{key}`,
bare 404 JSON otherwise). A deployment used for a real `agent-remote-lookup`
qualification run is administrator-provisioned infrastructure: its destination
is bound by the sandbox egress policy and the project's approved onboarding
record — never by the caller, and never by this repository. Set
`LOOKUP_SERVICE_TOKEN` on both sides to require a bearer token.

## Sandbox image

```sh
podman build -t quay.io/evalhub/reference-agent:<tag> -f reference-agents/Containerfile reference-agents
podman push quay.io/evalhub/reference-agent:<tag>
```

Use the same `<tag>` for the build and the push. Then record the pushed image's
digest (`podman inspect --format='{{.Digest}}' quay.io/evalhub/reference-agent:<tag>`)
and pin it in the onboarding/binding records; do not use floating tags for
qualification. The image contains the package, the fixture and nothing else —
no model credentials, no callback wiring.

## Registering the benchmarks for a pilot run

The registration is **test-only**. Load it through an alternate config
directory so the shipped catalog is untouched:

```sh
D=$(mktemp -d)
mkdir -p "$D/providers" "$D/collections"
cp config/config.yaml "$D/config.yaml"   # required: LoadConfig with an explicit --configdir does not fall back to the normal search paths
cp -r config/providers/. "$D/providers/"
cp -r config/collections/. "$D/collections/"
cp reference-agents/catalog/reference-agent.yaml "$D/providers/"
go run ./cmd/eval_hub --local --configdir "$D"
```

Verify the benchmark-metadata validation passes:

```sh
go run ./cmd/validate_configs --config-dir "$D"
```

Per the pilot, the per-benchmark sandbox egress policy
(`policy_ref: model-only` for `agent-local-lookup`, `model-and-lookup` for
`agent-remote-lookup`) is resolved from installation-controlled trusted
configuration at dispatch — the example `sandbox.policy_ref` block in the
pilot design is not carried by the provider YAML (the loader silently drops
unknown keys, and callers must not influence destinations).
