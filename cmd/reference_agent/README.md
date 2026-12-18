# Reference agents for OpenShell qualification

[RHAI-152032](https://redhat.atlassian.net/browse/RHAI-152032) uses the same
three inventory tasks, model and scorer for two benchmarks. Only the lookup
transport changes.

| Benchmark | Required policy | Source |
| --- | --- | --- |
| `agent-local-lookup` | `model-only` | Fixture compiled into the binary |
| `agent-remote-lookup` | `model-and-lookup` | Approved service running `reference-agent serve` |

The [test provider](testdata/providers/reference-agent.yaml) has no ordinary
runtime. Keep it outside the shipped catalog. EvalHub's current provider
loader ignores `sandbox.policy_ref`. The trusted launcher must verify the
approved policy in a fresh sandbox before executing either benchmark.

## Run from the repository root

```sh
go test -race ./cmd/reference_agent
go build -o bin/reference-agent ./cmd/reference_agent
podman build -t localhost/evalhub:dev -f Containerfile .
```

Tests use a scripted model and the Go lookup handler on loopback. For a live run,
bind the fixed `reference-model` alias to the same approved model revision for
both benchmarks. Supply the OpenAI-compatible base URL through the trusted
environment. Use HTTPS outside loopback. The agent accepts no credentials,
ignores proxy environment variables and refuses redirects.

```sh
export REFERENCE_AGENT_MODEL_URL=https://model.example.test/v1
unset REFERENCE_AGENT_LOOKUP_URL
echo '{"benchmark_id":"agent-local-lookup"}' | bin/reference-agent
```

For the remote benchmark, start the lookup service separately with
`bin/reference-agent serve` or run it from the shared EvalHub image.

```sh
podman run --rm -p 127.0.0.1:8080:8080 localhost/evalhub:dev /app/reference-agent serve
```

The service returns only the synthetic fixture at `GET /lookup/{key}`. Restrict
access to the test network and terminate TLS at the approved service endpoint.
For local testing, use a second terminal with the model binding set.

```sh
export REFERENCE_AGENT_LOOKUP_URL=http://127.0.0.1:8080
echo '{"benchmark_id":"agent-remote-lookup"}' | bin/reference-agent
```

## Scoring and failure cases

Each task permits one `lookup` and two model turns, with 256 tokens per turn
and temperature zero. Credit requires a successful lookup of the requested
key and an exact, case-sensitive answer after trimming surrounding whitespace.
`accuracy` and `overall_score` are the fraction correct. `tool_use_rate` is the
fraction that attempted lookup. Each call records only task number, name and
success. A wrong key never reaches the service.

| Outcome | Exit | Expected stdout |
| --- | --- | --- |
| All three correct after lookup | 0 | Accuracy 1, tool use 1 |
| One correct after three lookups | 0 | Accuracy 1/3, tool use 1 |
| Correct guesses without lookup | 0 | Accuracy 0, tool use 0 |
| Invalid job or binding | 3 | Empty |
| Failed inference, invalid model output, repeated call or lookup outage | 4 | Empty |

Send one JSON object on stdin and close the stream. Input is limited to 1 KiB,
model responses to 1 MiB and lookup responses to 1 KiB. Each HTTP call has
30 seconds and the process has 300 seconds. Accept only exit 0 with one
complete `evalhub.reference-agent.result/v1` document of at most 16 KiB.

## Live evidence

Pin the same published EvalHub image by registry digest for both runs. The
image defaults to `/app/eval-hub`. To start each fresh sandbox idle, the
trusted launcher must set [OpenShell's SandboxSpec.Command](https://github.com/ai-openshell/sdk-go/blob/v0.1.12/openshell/v1/types/sandbox.go#L29-L43)
to `[]string{"sleep", "infinity"}` at creation.

Wait for the sandbox to be ready and verify the active policy before executing
`/app/reference-agent` once with the job on stdin. Record the image digest,
model revision, sandbox ID, benchmark, active policy hash and version, metrics
and redacted tool records.
Confirm cleanup between runs. Local tests cannot establish sandbox isolation.
