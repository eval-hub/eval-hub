# Collection-generation API demo

This demo submits a dry-run collection generation, follows the returned
`Location`, and prints the completed proposal. EvalHub launches a worker in
the tenant to call the configured generator and build the proposal. Review
`result.collection` before submitting it separately to the collection-create
endpoint. The [OpenAPI source](../../docs/src/openapi.yaml) defines the API.

## Prerequisites

- A running Kind cluster with EvalHub and an operator that authorizes the
  generation routes.
- A generation runner image configured through `generation.runner_image`, and
  working input and output guardrails. Until the guardrail integration is
  deployed, a valid POST returns `503 collection_generation_not_configured`
  before creating a job.
- An OpenAI-compatible generator endpoint reachable from the worker. Use a
  tenant Secret for credentials through `model.auth.secret_ref` when needed.
- `kubectl`, `kind`, `curl`, and `jq` available locally.

## Run the script

Save a request such as the following as `request.json`. Replace the example
model name and URL with your generator connection.

```json
{
  "evaluation_goal": "Evaluate text model safety and prompt-injection resistance",
  "provider_filter": "inspect",
  "max_benchmarks": 2,
  "model": {
    "name": "my-generator",
    "url": "https://generator.example/v1"
  }
}
```

```bash
./examples/generation/demo.sh request.json
```

The script defaults to the `evalhub-dev` cluster and
`https://127.0.0.1:18443`. Set `KIND_CLUSTER_NAME`, `EVALHUB_HOST_PORT`, or
`EVALHUB_KUBECONFIG_FILE` to match your deployment. The script mints a
short-lived token for `system/evalhub-local-service` unless you supply an
authorized `API_TOKEN`. The token is stored in a private temporary curl
configuration that is removed when the script exits.

After success, the script prints the proposal, deletes the retained generation
job, and verifies that polling it returns 404. Failed and timed-out jobs remain
available at the printed polling path until retention expires or you delete them.

## Send the requests manually

Use [demo.http](demo.http) with a REST Client. Set the base URL, generator
connection, and token placeholders. After POST returns 202, copy
`resource.id` to `@generationId` and repeat GET until the state is terminal.
Call DELETE to remove the generation job when you have finished reviewing it.
