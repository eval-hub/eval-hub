# Reference agent benchmarks

Two reproducible agent benchmarks used to qualify EvalHub **sandboxed agent
evaluations** in the OpenShell Phase 1 pilot ([RHAI-152032](https://redhat.atlassian.net/browse/RHAI-152032)):

| Benchmark | Tool | Task |
| --- | --- | --- |
| `agent-local-lookup` | `lookup` against the **bundled fixture** (`fixtures/lookup.json`) | Answers inventory-code questions; no network access beyond the model endpoint under test. |
| `agent-remote-lookup` | `lookup` against an **administrator-approved remote lookup service** (`GET /lookup/{key}`) | Identical loop and scoring; requires the service's destination to be in the sandbox egress policy. |

Both benchmarks share the agent loop, deterministic scorer and bounded result
contract. The local and remote task sets use different questions and lookup
keys. Score differences can reflect both task difficulty and transport, so
these runs do not provide a controlled comparison of transports.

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
3. The scorer applies NFKC and case folding, collapses whitespace and strips
   selected punctuation at the edges. Exact match retains internal punctuation,
   so `HN 7QU2 1143` fails to match `HN-7QU2-1143` even after a successful lookup.
4. stdout carries exactly one bounded JSON result document; logs go to stderr.

A task earns credit only after a successful lookup of its own fixture key
and a matching final answer. A correct direct answer earns zero.
`tool_use_rate` counts tasks with an attempted lookup, including failed attempts.
The run permits at most 16 calls across all tasks. An over-budget batch fails
before any call in the batch runs. The Linux sandbox CLI enforces a 300-second
wall-clock deadline. A missing assistant message, malformed tool-call
structure, budget violation or deadline exits 4 with empty stdout.
A valid but incorrect answer completes normally.

The agent can recover from invalid lookup arguments. If the argument string
is malformed JSON or decodes to a non-object, the agent uses empty arguments.
The lookup returns `invalid_key` and counts as an attempt. A later successful
lookup and correct answer can still earn full credit within the remaining budget.
Exceeding the JSON decoder limits in a model response or tool arguments exits 4.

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
| `parameters.max_steps` | `max_steps` | optional, integer 1–8 |
| `parameters.max_tokens` | `max_tokens` | optional, integer 1–1024 |

Everything else in the dispatched document (`id`, `provider_id`,
`benchmark_index`, `model.auth`, `callback_url`, `exports`, `primary_score`,
`num_examples`, `test_data_ref`, `experiment_name`, `tags`) is ignored and
never reaches the result document, the logs or the scorer. After translation
the document carries `schema: evalhub.reference-agent.job/v1` and only the
permitted fields above. Both shapes reject lookup destination overrides.

| Field | Required | Notes |
| --- | --- | --- |
| `schema` | yes | must be `evalhub.reference-agent.job/v1` |
| `benchmark_id` | yes | `agent-local-lookup` or `agent-remote-lookup` |
| `model.base_url` | yes | `http(s)://...` OpenAI-compatible root, typically ending in `/v1` |
| `model.name` | yes | model identifier; recorded in the result |
| `max_steps` | no | integer 1–8, default 4 |
| `max_tokens` | no | integer 1–1024, default 256 |

The administrator sets `REFERENCE_AGENT_LOOKUP_URL` for the remote benchmark
and pins `REFERENCE_AGENT_MODEL_URL` to the approved model base URL for
qualification. Keep both in the trusted launch environment. Never derive them
from request parameters. The model URL in the job must match the configured
binding, ignoring trailing slashes. The model binding is mandatory whenever
`MODEL_API_KEY` is set. The optional lookup credential is `LOOKUP_SERVICE_TOKEN`.
Keep credentials out of the job file. Use HTTPS for credentials except for
loopback tests on `127.0.0.1` or `::1`. Neither client follows redirects.
Supply tokens as visible ASCII without spaces or trailing newlines. Invalid
tokens exit 3 before inference. Diagnostics omit the token and exception text.

After provisioning the services, run the remote benchmark from the repository
root with Python 3.11+ and a job like the example above. Set `benchmark_id`
to `agent-remote-lookup`.

```sh
export REFERENCE_AGENT_MODEL_URL=https://model.example.test/v1
export REFERENCE_AGENT_LOOKUP_URL=https://lookup.example.test
PYTHONPATH=reference-agents/src python3 -m reference_agent --job-file /meta/job.json
```

A missing remote binding, a destination override, an invalid URL or a
credential binding mismatch exits 3 before inference with empty stdout.
Use `REFERENCE_AGENT_FIXTURE` to override the bundled fixture for development.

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

The suite uses a scripted mock model endpoint and a mock lookup service on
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

From the repository root, start the service with Python 3.11+. Optionally
supply `--token` to override `LOOKUP_SERVICE_TOKEN`.

```sh
PYTHONPATH=reference-agents/src python3 -m reference_agent.lookup_service --host 127.0.0.1 --port 8091
```

It serves the same fixture over HTTP (`GET /healthz`, `GET /lookup/{key}`,
bare 404 JSON otherwise). A deployment used for a real `agent-remote-lookup`
qualification run is administrator-provisioned infrastructure: its destination
is bound by the sandbox egress policy and the project's approved onboarding
record — never by the caller, and never by this repository. Set
`LOOKUP_SERVICE_TOKEN` on both sides to require a bearer token. Terminate
TLS at the approved service endpoint for non-loopback use.

## Sandbox image

Run the build and push commands from the repository root.

```sh
image='quay.io/evalhub/reference-agent:<tag>'
podman build -t "$image" -f reference-agents/Containerfile reference-agents &&
  podman push --digestfile reference-agent.digest "$image" &&
  cat reference-agent.digest
```

Replace `<tag>` before building. After a successful push, pin the digest printed
from `reference-agent.digest` in the onboarding/binding records as
`quay.io/evalhub/reference-agent@sha256:<hash>`. The image contains only the
package and fixture, with no model credentials or callback wiring.

## Validating the test catalog

The two catalog entries are **metadata only**. They have no local command or
Kubernetes runtime. Keep them out of the deployed provider directory.
The standalone CLI accepts a JobSpec for testing but writes only to stdout.
A trusted launcher must validate the result and publish completion or failure
events before enabling EvalHub dispatch. Never register the CLI itself as an
adapter. Bind the pinned image digest and the `model-only` or
`model-and-lookup` policy in the installation's trusted configuration.

Validate the metadata using a temporary copy from the repository root.

```sh
D=$(mktemp -d)
cp -R config/providers config/collections "$D/"
cp reference-agents/catalog/reference-agent.yaml "$D/providers/"
go run ./cmd/validate_configs --config-dir "$D"
```
