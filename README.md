# EvalHub

[![GO](https://img.shields.io/badge/Made%20with-Go-1f425f?logo=go&logoColor=white)](https://go.dev)
[![GitHub go.mod Go version](https://img.shields.io/github/go-mod/go-version/eval-hub/eval-hub.svg)](https://github.com/eval-hub/eval-hub)
[![Go Reference](https://pkg.go.dev/badge/github.com/eval-hub/eval-hub.svg)](https://pkg.go.dev/github.com/eval-hub/eval-hub)
[![CI](https://github.com/eval-hub/eval-hub/actions/workflows/ci.yml/badge.svg)](https://github.com/eval-hub/eval-hub/actions/workflows/ci.yml)
[![golangci-lint](https://github.com/eval-hub/eval-hub/actions/workflows/golangci-lint.yml/badge.svg)](https://github.com/eval-hub/eval-hub/actions/workflows/golangci-lint.yml)
[![codecov](https://codecov.io/github/eval-hub/eval-hub/graph/badge.svg?token=LHJACCNC9A)](https://codecov.io/github/eval-hub/eval-hub)
[![TrustyAI Operator ConfigMap Sync](https://github.com/eval-hub/eval-hub/actions/workflows/check-trustyai-service-operator-configmap-sync.yml/badge.svg)](https://github.com/eval-hub/eval-hub/actions/workflows/check-trustyai-service-operator-configmap-sync.yml)[![see sync](https://img.shields.io/badge/syncing_docs-here)](#syncing-providers-and-collections-to-the-trustyai-operator)
[![license](https://img.shields.io/badge/License-Apache2.0-blue.svg?plastic)](https://github.com/eval-hub/eval-hub/blob/main/LICENSE)
[![Signed release](https://github.com/eval-hub/eval-hub/actions/workflows/signed-release.yml/badge.svg)](https://github.com/eval-hub/eval-hub/actions/workflows/signed-release.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/eval-hub/eval-hub/badge)](https://scorecard.dev/viewer/?uri=github.com/eval-hub/eval-hub)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/13751/badge)](https://www.bestpractices.dev/projects/13751)
[![SDK PyPI Version](https://img.shields.io/pypi/v/eval-hub-sdk?label=SDK%20PyPI%20Version)](https://pypi.org/project/eval-hub-sdk/)
[![SDK Version](https://img.shields.io/github/v/release/eval-hub/eval-hub-sdk?label=SDK)](https://github.com/eval-hub/eval-hub-sdk/releases/latest)

A lightweight REST API service for orchestrating LLM evaluations across multiple backends. Written in Go, it routes evaluation requests to frameworks like lm-evaluation-harness, RAGAS, Garak, and GuideLLM orchestrated via a [complementary SDK](https://github.com/eval-hub/eval-hub-sdk), tracks experiments via MLflow, and runs natively on OpenShift.

## Native TLS

API and MCP HTTP listeners share generic `TLS_REQUIRED`, `TLS_MIN_VERSION`,
`TLS_CIPHERS` and `TLS_CURVES` controls. See the [native TLS contract](docs/native-tls.md)
for certificate configuration, supported settings, proxy-terminated deployments,
client verification and capability limits. This does not change plaintext metrics
or private sidecar backends into HTTPS.

## Architecture

### OpenShift architecture

```mermaid
flowchart TB
    subgraph clients[Clients]
        direction LR
        rest[REST clients]
        agents[MCP clients / agents]
    end

    subgraph openshift[OpenShift cluster]
        direction TB
        proxy[kube-rbac-proxy<br/>authentication and authorization]
        api[EvalHub API<br/>REST routes and handlers]
        mcp[EvalHub MCP server<br/>tools, resources, prompts<br/>stdio or HTTP]
        mlflow[MLflow]
        otelCollector[OpenTelemetry Collector<br/>OTLP endpoint]
        database[(SQL storage<br/>PostgreSQL typical)]
        config[YAML config<br/>providers and collections]
        metrics[Metrics listener<br/>:8081 /metrics]
        prometheus[Prometheus]
        runtime[Kubernetes runtime]
        kubeapi[Kubernetes API]
        subgraph job[Evaluation job pod]
            direction TB
            init[Optional data/source init]
            adapter[Provider adapter]
            sidecar[EvalHub sidecar<br/>API, model, MLflow and OCI proxies]
            init -.-> adapter
            adapter <--> sidecar
        end
    end

    subgraph externalEndpoints[External endpoints]
        direction LR
        model[Model endpoints]
        registry[OCI registry]
    end

    rest -->|REST| proxy
    proxy --> api
    agents -->|MCP| mcp
    mcp -->|EvalHub REST client| proxy
    api --> database
    config --> api
    api --> runtime
    runtime -->|create jobs| kubeapi
    kubeapi --> job
    sidecar -->|status events| proxy
    sidecar --> mlflow
    api -->|tracking and results| mlflow
    sidecar -->|Model traffic| model
    sidecar -->|OCI traffic| registry
    prometheus -->|scrape| metrics
    api -. OTLP .-> otelCollector
    adapter -. OTLP .-> otelCollector
    sidecar -. OTLP .-> otelCollector

    classDef external fill:#f5f7fa,stroke:#64748b,color:#1e293b
    classDef service fill:#e8f2ff,stroke:#3973ac,color:#142b45
    classDef runtimeNode fill:#eef8f1,stroke:#4b8b62,color:#193d26
    class rest,agents,model,registry external
    class proxy,api,mcp,mlflow,otelCollector,database,config,metrics service
    class runtime,kubeapi,init,adapter,sidecar runtimeNode
```

OpenShift API requests pass through kube-rbac-proxy, which supplies the authenticated user and tenant identity. The API creates Kubernetes jobs; each job pod runs a provider adapter and sidecar. The sidecar proxies model (HTTP and WebSocket), MLflow, OCI, and API callback traffic. Prometheus scrapes the dedicated metrics listener. The MCP server runs inside the cluster as a process separate from the API.

### Local architecture

```mermaid
flowchart TB
    rest[REST clients]
    agents[MCP clients / agents]
    mcp[EvalHub MCP server<br/>tools, resources, prompts<br/>stdio or HTTP]
    prometheus[Prometheus]
    model[Model endpoints]
    mlflow[MLflow<br/>optional]

    subgraph local[Local machine]
        direction TB
        api[EvalHub API<br/>REST routes and handlers]
        database[(SQLite by default<br/>PostgreSQL optional)]
        config[YAML config<br/>providers and collections]
        metrics[Metrics listener<br/>:8081 /metrics]
        runtime[Local runtime]
        adapter[Provider adapter<br/>local process]
        sidecar[Optional local sidecar<br/>API and per-job model proxy]
    end

    rest -->|REST| api
    agents -->|MCP| mcp
    mcp -->|EvalHub REST client| api
    api --> database
    config --> api
    api --> runtime
    runtime -->|launch| adapter
    adapter -->|API callbacks when sidecar is off| api
    adapter -. when enabled .-> sidecar
    sidecar -->|API callbacks| api
    adapter -. direct model calls when sidecar is off .-> model
    sidecar -->|when enabled| model
    api -->|tracking and results| mlflow
    prometheus -->|scrape| metrics

    classDef external fill:#f5f7fa,stroke:#64748b,color:#1e293b
    classDef service fill:#e8f2ff,stroke:#3973ac,color:#142b45
    classDef runtimeNode fill:#eef8f1,stroke:#4b8b62,color:#193d26
    class rest,agents,mcp,prometheus,model,mlflow external
    class api,database,config,metrics service
    class runtime,adapter,sidecar runtimeNode
```

Local mode connects directly to the API without kube-rbac-proxy and runs each adapter as a local process. The shared sidecar is optional; when enabled, it handles API callbacks and routes model traffic (HTTP and WebSocket) per job. MLflow can be configured for experiment tracking and result export. Prometheus can scrape the separate metrics listener; local mode also exposes `/metrics` on the API port. The MCP server is a separate process and can run near the MCP client or alongside the API.

## Quick start

### Prerequisites

- Go 1.27+
- Make
- Python 3.11+ for `make govulncheck` and `make test-scripts` (the waiver gate imports `tomllib`, and the script regression tests import that gate; set `PYTHON=python3.12` to use a newer interpreter not on `PATH` as `python3`)
- Python 3 for `make test` and `make install-deps` (any Python 3; `scripts/grcat` only needs colored output)
- [uv](https://docs.astral.sh/uv/) (manages the Python venv required by `make start-service` and FVT tests; run `make venv` to create it)
- Podman (for container builds)
- Access to an OpenShift or Kubernetes cluster (for deployment)

### Run locally

```bash
make install-deps
make build
./bin/eval-hub
```

Note that in some cases it may be necessary to exclude certain (newer) dependencies,
this can be done as shown below in the `go.mod` file:

```mod
exclude (
  k8s.io/api v0.36.0
)
```

The API is available at `http://localhost:8080`. Verify it is running:

```bash
curl http://localhost:8080/api/v1/health
```

Interactive documentation is served at `/docs`.

### Run in a container

```bash
podman build -t eval-hub:latest -f Containerfile .
podman run --rm -p 8080:8080 eval-hub:latest
```

### Deploy to OpenShift

EvalHub is managed by the [TrustyAI Service Operator](https://github.com/trustyai-explainability/trustyai-service-operator) via a custom resource:

```yaml
apiVersion: trustyai.opendatahub.io/v1alpha1
kind: EvalHub
metadata:
  name: evalhub
  namespace: my-namespace
spec:
  replicas: 1
  env:
    - name: MLFLOW_TRACKING_URI
      value: "http://mlflow:5000"
    - name: EVALHUB_HARDWARE_PROFILES_NAMESPACE
      value: "opendatahub"  # or redhat-ods-applications on RHOAI
```

Apply the CR to your cluster:

```bash
oc apply -f evalhub-cr.yaml
oc get evalhub -n my-namespace    # check status
```

## Post-processing

Submit post-processing jobs with `POST /api/v1/evaluations/post-processing`.
Retrieve or delete them with `GET` or `DELETE` on
`/api/v1/evaluations/post-processing/{post_processing_job_id}`. To use a completed
evaluation as input, put its ID in
`operations.confidence_interval.results_data_ref.eval_job.id` in the request body.
The submission returns a separate post-processing resource ID.

See the [standalone post-processing example](examples/post-processing/README.md)
for a request payload and create, get, and delete commands.

## Local development

```bash
make start-service          # start in background (logs to bin/service.log)
make stop-service           # stop

make test                   # unit tests
make test-fvt               # BDD functional tests (godog)
make test-all               # both
make test-coverage          # generate coverage.html

make lint                   # go vet
make fmt                    # go fmt
```

### Local kind debugging

The local deployment and demo scripts require a container runtime (**podman**
or **Docker**), kind, kubectl, Make, Git, curl, OpenSSL, and Python 3. Install
`jq` as well to use the API demo and curl examples. The runtime must be running
(for podman on macOS, start the podman machine first). These scripts use the
container runtime to build images, run the kind nodes, and manage the local
image registry. `make dev-deploy` records the engine it used for
`KIND_CLUSTER_NAME` in
`${XDG_CONFIG_HOME:-$HOME/.config}/evalhub/kubeconfigs/<cluster>.runtime`, and
`make dev-clean`, `make dev-demo`, and `make clean-container-storage` reuse that
record, so a later command needs no second input. Set `CONTAINER_RUNTIME` (for
example `make dev-deploy CONTAINER_RUNTIME=docker`) to choose the engine for a
new cluster. When an explicit value differs from the recorded engine,
`make dev-deploy` and `make dev-clean` fail instead of creating a duplicate
cluster or cleaning up and deleting the kubeconfig of the cluster that is still
running, while `make dev-demo` follows the record and
`make clean-container-storage` keeps the explicit engine with a warning,
because neither can destroy the deployment. For a cluster deployed before that
record existed the engine that already owns `KIND_CLUSTER_NAME` is used, and
`make dev-deploy` and `make dev-clean` also fail when an explicit value does not
own that cluster, instead of creating a second one or reporting a cleanup that
skipped it; a first deploy with neither a record nor a cluster falls back to the
first reachable engine, podman before docker (or docker before podman under WSL,
where podman passes `podman info`
but fails kind node startup). A record whose engine no longer runs the cluster
is not trusted: `make dev-deploy` fails when the other engine owns that cluster,
an explicit matching value included, instead of creating a second one,
`make dev-demo` falls back to the engine that owns the cluster, and
`make dev-clean` drops the record (with or without `DELETE_CLUSTER=true`) once
the cluster is gone from the recorded engine. A record whose engine is no longer
installed cannot describe a reachable cluster, so `make dev-deploy` ignores it
and `make dev-clean` drops it; a recorded engine that is installed but stopped
fails with the state file to remove. Deleting the cluster with `make dev-clean
DELETE_CLUSTER=true` removes the record, and removes the kubeconfig with it only
when that kubeconfig targets the deleted cluster and no engine still lists or
answers for a cluster of that name; otherwise the kubeconfig is preserved.

Deploy the local EvalHub service, operator, adapters, and mock target/judge
services:

```bash
make dev-deploy
```

By default this creates or reuses the `evalhub-dev` kind cluster and builds the
images from the EvalHub repository plus sibling `../trustyai-service-operator`,
`../eval-hub-contrib`, and `../lm-evaluation-harness` checkouts. The
lm-evaluation-harness checkout is the fork at
<https://github.com/opendatahub-io/lm-evaluation-harness.git> — clone it
alongside EvalHub on its `incubation` (or `stable`) branch, since only those
branches provide the `Dockerfile.lmes-job` used for the LMES adapter image,
not the default `main` branch. The operator
checkout is always required. By default, `ADAPTERS` selects only FollowBench,
so the contrib checkout is needed. Set `ADAPTERS=all` to build all six curated
adapters, or select a different list. An adapter can instead be supplied
prebuilt, which skips its build and its source checkout:

```bash
make dev-deploy ADAPTERS=inspect \
  ADAPTER_IMAGES='inspect=quay.io/evalhub/community-inspect@sha256:...'
```

`ADAPTER_IMAGES` is a comma-separated list of `adapter=image` pairs, and every
adapter it names must also be selected by `ADAPTERS`. The image is pulled into
the container runtime when it is not present locally, then re-tagged into the
kind-local registry under the same `localhost:<port>/evalhub/...` path a built
adapter image would use, so the rendered provider ConfigMaps, the recorded
`system/evalhub-dev-deploy-manifest` (which gains
`source.<adapter>.prebuilt=true` and `source.<adapter>.image`), and the e2e image
checks are unchanged. A reference that names a local tag this deployment builds
from source (for example `localhost/evalhub/community-followbench:<IMAGE_TAG>`)
is rejected before the first build, because that build would replace the prebuilt
image. The pull happens on the host before the registry push, so
`AIRGAP=true` still deploys. `SKIP_BUILD=true` skips that pull and requires the
adapter images to be present locally instead; it does not make the whole
deployment offline, because dev-deploy still pulls `python:3.12-slim` for the
mock target and, on arm64, clones and builds `kube-rbac-proxy`. `make
adapter-images` prints the value for the selected adapters from the references
the provider configs declare, ready to substitute:

```bash
make dev-deploy ADAPTERS=all ADAPTER_IMAGES="$(make adapter-images)"
make adapter-images ADAPTERS=inspect,ruler
```

The curated community images are published for `linux/amd64` only, so an arm64
machine (Apple silicon) needs the podman machine's qemu-user-static emulation to
run them:

```bash
make dev-deploy ADAPTERS=all ADAPTER_IMAGES="$(make adapter-images)" \
  ADAPTER_IMAGES_PLATFORM=linux/amd64
```

The adapter Pods then run under emulation and are much slower, and dev-deploy
warns which images are foreign to the nodes. To build an adapter natively for the
host instead, keep it in `ADAPTERS` and leave it out of `ADAPTER_IMAGES`: that
selection reaches the source-build branch, which is the faster option when you
only need a few adapters. Dropping an adapter from `ADAPTERS` neither builds nor
publishes it, so its provider keeps the operator-packaged image.

To build every adapter natively once and reuse the images, `make
adapter-images-push` builds the selected adapters for the architecture the
container runtime reports and pushes them to a registry you own, printing the
`ADAPTER_IMAGES` value for the pushed images:

```bash
podman login quay.io
make adapter-images-push ADAPTER_IMAGE_REGISTRY=quay.io/<your-user>
make dev-deploy ADAPTERS=all ADAPTER_IMAGES='<the printed value>'
```

`SKIP_BUILD=true` also reuses the EvalHub and operator images, which a first
deployment still has to build, so leave it off that run and add it to later
deployments that reuse those images.

`ADAPTER_IMAGE_REGISTRY` defaults to `quay.io/<the account the container runtime
is logged in to>` and `ADAPTER_IMAGE_TAG` to `latest`; push a new tag per run
rather than re-pushing `latest`, because a cached tag is reused as-is. The build
uses the same source checkout, Containerfile, and image name as a source build,
so a deployment or a benchmark sweep published from the pushed images is
identical to one built locally.

Each repository is searched as
a sibling of
the EvalHub checkout first and then as `<parent>/<repo>` under each
colon-separated `DEV_REPO_PARENT_PATHS` entry (default `~/code`); set that
variable when the repositories live elsewhere. The command
prints the private kubeconfig path and API URL. It does not change the current
kubectl context; use the private kubeconfig explicitly:

```bash
KIND_CLUSTER_NAME=evalhub-dev
KCFG="${XDG_CONFIG_HOME:-$HOME/.config}/evalhub/kubeconfigs/${KIND_CLUSTER_NAME}.yaml"
KUBECONFIG="$KCFG" kubectl get pods -n system
```

Remove the EvalHub deployment and keep the kind cluster for later use:

```bash
make dev-clean
```

Delete the deployment and the selected cluster as well:

```bash
make dev-clean DELETE_CLUSTER=true
```

Both cleanup modes retain the local build image tags and the container runtime's
build cache.
They remove temporary `localhost:<port>` tags used only to push images into the
kind registry. Repeated deploys of unchanged EvalHub source reuse the Go build
layers. `make dev-deploy-help` and `make dev-clean-help` list the settings.

Repeated deploys accumulate dangling images, build containers, and unused
volumes in the container runtime, and an image build eventually fails with
`no space left on device`. Reclaim that storage for podman or Docker:

```bash
make clean-container-storage                        # stopped containers, build containers, dangling images
make clean-container-storage ALL=true               # also unused images (cached base images, old dev tags)
make clean-container-storage ALL=true VOLUMES=true  # also unused volumes
make clean-container-storage DRY_RUN=true           # print the commands only
```

Images and volumes used by running containers — the kind node and the local
registry — are never removed, so the cluster keeps working. Their space is
released only by `make dev-clean DELETE_CLUSTER=true`. If a container for the
kind cluster is stopped (for example after restarting the podman machine), the
target fails before pruning instead of deleting it, because pruning removes
stopped containers and takes the cluster's data with them. `VOLUMES=true` prunes
unused named volumes as well as anonymous ones on both podman and Docker. The
target reports `system df` and free space before and after cleanup and warns when
less than `MIN_FREE_GB` (default 15) remains. Free space is read where the
runtime keeps its storage: on the host, in the podman machine's disk, or, for
Docker Desktop, in its VM (through a running container, or else the host
filesystem holding its disk image). On macOS, grow podman storage by enlarging
the machine's disk image while the machine is stopped, then growing the guest
filesystem inside the machine:

```bash
podman machine stop
podman machine set --disk-size 200      # only grows the disk image
podman machine start
podman machine ssh 'sudo growpart /dev/vda 4 && sudo xfs_growfs /'
```

`podman machine set --disk-size` can resize the disk image in place only for
providers that support it: the QEMU provider, plus the `applehv` and `libkrun`
providers used on Apple silicon by current Podman releases (the
`podman-machine-set` man page still documents the option as QEMU-only). When the
provider or Podman version cannot resize in place, recreate the machine with a
larger disk instead and redeploy; the machine's images and volumes are discarded:

```bash
podman machine rm
podman machine init --disk-size 200
make dev-deploy
```

Docker Desktop storage is sized in its own settings.
`make clean-container-storage-help` lists the settings.

Run the API demo against the deployed cluster:

```bash
make dev-demo
```

The demo lists system collections and recent jobs, clones
`instruction-output-v1` with a single FollowBench benchmark, submits a one-example
job to the local mock target and judge, and polls until the job completes. It
mints a short-lived token for the local EvalHub service account unless `API_TOKEN`
is supplied. It creates a Secret containing only the mock services' test keys;
no external model credentials are used. The cloned collection and job remain for
inspection. The demo Secret is removed by `make dev-clean`.

To use a different system collection as the clone source or change the polling
timeout:

```bash
make dev-demo DEMO_SOURCE_COLLECTION_ID=instruction-output-v1 DEMO_JOB_TIMEOUT_SECONDS=900
make dev-demo-help
```

Run the benchmark smoke tests from `tests/benchmarks` against the deployed
cluster:

```bash
make test-benchmarks-kind
```

This deploys (or reuses) the kind cluster via `make dev-deploy` — pass
`SKIP_BUILD=true` to reuse previously built images — builds every curated
adapter image unless `ADAPTERS` is set, mints a short-lived token for the local
EvalHub service account, and points the suite at the loopback API URL with the
in-cluster mock target as the model. By default it runs the whole catalog the
deployed stack discovers, so every configured provider is exercised; narrow it
with `BENCHMARK_RUN` (or `KIND_BENCHMARK_RUN`) when iterating, and size a full
run with `BENCHMARK_PARALLEL` and `BENCHMARK_TIMEOUT` (the token it mints is
derived from that deadline, so it cannot expire mid-run):

```bash
make test-benchmarks-kind BENCHMARK_RUN='TestBenchmarkSmoke/inspect/'
make test-benchmarks-kind SKIP_BUILD=true BENCHMARK_TIMEOUT=1h
```

The mock-auth Secret it creates is the same one `make dev-demo` uses, and
`make dev-clean` removes it. The target re-applies the Secret's mock target and
judge keys on every run, but only when an existing `KIND_BENCHMARK_MODEL_SECRET`
is annotated as owned by dev-deploy for this kind cluster; otherwise it fails
instead of running with unrelated credentials. Point
`KIND_BENCHMARK_MODEL_SECRET` at an unused name to use a different Secret.

#### Calling the API with curl

These commands use the local self-signed TLS certificate. Create a short-lived
token and keep it in a private curl config file so the token is not placed in
curl's process arguments:

```bash
KIND_CLUSTER_NAME=evalhub-dev
KCFG="${XDG_CONFIG_HOME:-$HOME/.config}/evalhub/kubeconfigs/${KIND_CLUSTER_NAME}.yaml"
API_BASE=https://127.0.0.1:18443
API_TOKEN="$(kubectl --kubeconfig "$KCFG" -n system create token evalhub-local-service --duration=1h)"
CURL_CONFIG="$(mktemp)"
chmod 600 "$CURL_CONFIG"
printf 'header = "Authorization: Bearer %s"\nheader = "X-Tenant: system"\nheader = "Content-Type: application/json"\n' "$API_TOKEN" >"$CURL_CONFIG"
unset API_TOKEN
trap 'rm -f -- "$CURL_CONFIG"' EXIT
```

Check health and list collections and jobs:

```bash
curl --silent --show-error --insecure "$API_BASE/api/v1/health" | jq .
curl --silent --show-error --insecure --config "$CURL_CONFIG" \
  "$API_BASE/api/v1/evaluations/collections?scope=system&limit=100" | jq .
curl --silent --show-error --insecure --config "$CURL_CONFIG" \
  "$API_BASE/api/v1/evaluations/jobs?limit=20" | jq .
```

The demo Secret can be created directly if you want to run the clone/job calls
without `make dev-demo`. These are fake keys accepted only by the local mocks:

```bash
kubectl --kubeconfig "$KCFG" -n system create secret generic evalhub-kind-demo-auth \
  --from-literal=api-key=target-test-token \
  --from-literal=judge_api-key=judge-test-token \
  --from-literal=judge_url=http://evalhub-kind-mock-judge.system.svc.cluster.local:8000/v1 \
  --dry-run=client -o yaml | kubectl --kubeconfig "$KCFG" apply -f -
kubectl --kubeconfig "$KCFG" -n system annotate secret evalhub-kind-demo-auth \
  "io.evalhub.kind-smoke.cluster=$KIND_CLUSTER_NAME" --overwrite
```

Clone the system collection, narrowed to one FollowBench example:

```bash
CLONE_JSON="$(curl --silent --show-error --insecure --config "$CURL_CONFIG" \
  --data-binary '{"name":"kind-curl-demo","benchmarks":[{"id":"followbench","provider_id":"followbench","parameters":{"judge_model":"kind-judge-model","num_examples":1,"max_tokens":64,"temperature":0,"request_timeout":60}}]}' \
  "$API_BASE/api/v1/evaluations/collections/instruction-output-v1/clones")"
CLONE_ID="$(jq -r '.resource.id' <<<"$CLONE_JSON")"
printf 'Created collection %s\n' "$CLONE_ID"
```

Submit the job using the cloned collection and mock models, then retrieve its
status using the returned job ID:

```bash
JOB_JSON="$(curl --silent --show-error --insecure --config "$CURL_CONFIG" \
  --data-binary @- "$API_BASE/api/v1/evaluations/jobs" <<JSON
{
  "name": "kind-curl-demo-job",
  "model": {
    "url": "http://evalhub-kind-mock-target.system.svc.cluster.local:8000/v1",
    "name": "kind-target-model",
    "auth": {"secret_ref": "evalhub-kind-demo-auth"}
  },
  "collection": {
    "id": "$CLONE_ID",
    "benchmarks": [{
      "id": "followbench",
      "provider_id": "followbench",
      "parameters": {
        "judge_model": "kind-judge-model",
        "num_examples": 1,
        "max_tokens": 64,
        "temperature": 0,
        "request_timeout": 60
      }
    }]
  }
}
JSON
)"
JOB_ID="$(jq -r '.resource.id' <<<"$JOB_JSON")"
printf 'Created job %s\n' "$JOB_ID"
curl --silent --show-error --insecure --config "$CURL_CONFIG" \
  "$API_BASE/api/v1/evaluations/jobs/$JOB_ID" | jq '{id: .resource.id, name, state: .status.state}'
rm -f -- "$CURL_CONFIG"
```

For API request and response details, see the [OpenAPI reference](docs/src/openapi.yaml).

For local post-processing, the runtime launches the real adapter from a sibling
`../eval-hub-contrib/adapters/evalhub-post-processor` checkout. Install that
adapter's `requirements.txt` in its `.venv` before starting EvalHub from this
repository root. For another checkout or Python environment, set
`EVALHUB_POST_PROCESSING_LOCAL_COMMAND` to the command that runs its `main.py`.
The adapter also needs a reachable callback service and access to the referenced
data; see the adapter's README for local setup.

Run a single test:

```bash
go test -v ./internal/handlers -run TestHandleName
```

To create a Python wheel distribution of the server for local development and testing:

```sh
make cross-compile
make build-wheel
```

### Optional OCI exports

See [OCI exports](OCI.md) for evaluation cards, benchmark artifacts, evaluation
bundles, annotation examples, job request and response snippets, and the local
registry verification walkthrough.

### Exposing private functions for tests

Create a file called `export_test.go` in the package under test and re-export symbols needed by `_test.go` files in other packages.

### Database

SQLite in-memory is the default (`database.driver: sqlite` in `config/config.yaml`). To use PostgreSQL locally there are two approaches: a container or a native install. Both use targets in `tests/postgres/Makefile`.

> **Note:** The credentials and auth settings below are for local development and testing only. For production deployments, use strong passwords, TLS, and appropriate authentication mechanisms.

#### Option 1: Container (Podman/Docker)

No system-level install required. The container creates the database, user, and permissions automatically.

```bash
cd tests/postgres
POSTGRES_PASSWORD=<your-password> make start-postgres-container
```

To stop and remove:

```bash
cd tests/postgres
make stop-postgres-container
make delete-postgres-container
```

Configure EvalHub in `config/config.yaml`:

```yaml
database:
  driver: pgx
  url: postgres://eval_hub:<your-password>@localhost:5432/eval_hub
```

Or override via environment variables:

```bash
export DB_DRIVER=pgx
export DB_URL="postgres://eval_hub:<your-password>@localhost:5432/eval_hub"
```

#### Option 2: Native install (Homebrew on macOS, apt on Linux)

```bash
cd tests/postgres
make install-postgres
make start-postgres
make create-user
make create-database
make grant-permissions
```

To stop:

```bash
cd tests/postgres
make stop-postgres
```

Configure EvalHub in `config/config.yaml` (no password needed with trust/peer auth):

```yaml
database:
  driver: pgx
  url: postgres://eval_hub@localhost:5432/eval_hub
```

Or override via environment variables:

```bash
export DB_DRIVER=pgx
export DB_URL="postgres://eval_hub@localhost:5432/eval_hub"
```

## Configuration

Configuration is loaded from `config/config.yaml`, overridden by environment variables and secret files.

| Variable | Purpose | Default |
| --- | --- | --- |
| `PORT` | API listen port | `8080` |
| `DB_DRIVER` | Database driver (`sqlite` or `pgx`) | `sqlite` |
| `DB_URL` | Database connection string | SQLite in-memory |
| `MLFLOW_TRACKING_URI` | MLflow tracking server | `http://localhost:5000` |
| `MLFLOW_CA_CERT_PATH` | PEM CA bundle for MLflow TLS verification | (system roots) |
| `OCI_PUSH_TIMEOUT` | Overall API-service registry push deadline (`sidecar.oci.push_timeout`); omitted or `0` uses the default | `5m` |
| `LOG_LEVEL` | Logging level | `INFO` |
| `EVALHUB_HARDWARE_PROFILES_NAMESPACE` | Platform namespace where OpenDataHub `HardwareProfile` CRs are fetched (Kubernetes runtime). Required for `hardware_config.hardware_profile_name` evaluations; typically `opendatahub` or `redhat-ods-applications`. Set by the TrustyAI Service Operator deployment. When unset, or when the `HardwareProfile` CRD is not installed, `/api/v1/info` reports an empty `hardware_profiles` list. | _(unset — hardware profile discovery reports no profiles and `hardware_profile_name` evaluations fail validation)_ |

Evaluation-result exports run asynchronously after the job reaches an eligible terminal state.
The OCI push deadline starts after credential resolution and excludes MLflow export and status
persistence. The independent `sidecar.oci.http_timeout` bounds each registry HTTP request
and the API service's credential lookup. Export workers
are not drained during shutdown; interruption or persistence failures may leave OCI status
absent or `running`.

Provider configurations live in `config/providers/` as YAML files. The default set includes lm-evaluation-harness (167 benchmarks), RAGAS, Garak, GuideLLM, LightEval, and MTEB.

### Syncing providers and collections to the TrustyAI operator

Provider and collection definitions are maintained here and mirrored as ConfigMaps in the [TrustyAI Service Operator](https://github.com/trustyai-explainability/trustyai-service-operator):

- Providers: `config/providers/` → `config/configmaps/evalhub/provider-*.yaml`
- Collections: `config/collections/` → `config/configmaps/evalhub/collection-*.yaml`

When adding or changing a provider or collection, update the source YAML in this repository and the corresponding embedded ConfigMap in the operator repository. Add new ConfigMaps to the operator's `config/configmaps/evalhub/kustomization.yaml`. Keep the two repositories' changes coordinated so the operator can deploy the same definitions.

The sync check compares the embedded ConfigMap YAML with the source files. Run it locally with:

```bash
python scripts/check_configmap_sync.py
```

The same check runs in CI through the [TrustyAI Operator ConfigMap Sync workflow](.github/workflows/check-trustyai-service-operator-configmap-sync.yml).

### Updating Fullsend configuration

Edit and commit [`repos.yaml`](./repos.yaml) here to change [Fullsend](https://fullsend.sh/docs)
settings. Use the CLI version pinned by `github.fullsend_ref` from a checkout of the reviewed
commit. The CLI reads the local manifest, including any uncommitted edits. Preview one repository
first and check the proposed changes, including any updates to GitHub secrets.

```bash
fullsend repos install eval-hub/eval-hub-skills --dry-run
fullsend repos install eval-hub/eval-hub-skills
fullsend repos status --repo eval-hub/eval-hub-skills
```

By default, [Fullsend opens a PR](https://github.com/fullsend-ai/fullsend/blob/v0.59.0/docs/cli/repos.md#scaffold-pr-delivery)
in each repository with managed file changes. Let the installer generate these PRs from the
manifest. Secret updates can take effect before merge. Check status again after the generated PR
merges to confirm the repository is current. To roll out to all listed repositories, omit the
repository name from both install commands and run `fullsend repos status`.

The [Fullsend configuration workflow](.github/workflows/fullsend-config.yml) validates manifest
changes, lints the review agents and tests automatic and manual reviews with synthetic events.
Monday and manual runs on `main` report unresolved threads, available upgrades and configuration
drift. If the workflow token cannot read installation metadata, the summary marks the result
as a comparison of the public managed configuration only. When upgrading,
compare the [upstream review trigger and protected paths](https://github.com/fullsend-ai/agents/blob/v0.59.0/harness/review.yaml)
with the new release. Preserve the opt-out and manual command, and update the CLI version and
Linux amd64 checksum in the workflow.

#### Emergency stop for Fullsend

Each repository sets `config.kill_switch` explicitly. A shared default cannot override those
values. Setting a repository's switch to `true` stops new agent runs, including manual commands,
once the configuration reaches its default branch. Cancel any active runs separately in Actions.
For a single repository, change only its entry and use the repository selector above.

To pause all managed GitHub repositories, start from the deployed manifest and record the
current switch values. Use [yq v4](https://github.com/mikefarah/yq) and the pinned CLI.

```bash
yq '.github.repos[] | [.name, .config.kill_switch]' repos.yaml
yq -I4 -i '.github.repos[].config.kill_switch = true' repos.yaml
git diff -- repos.yaml
fullsend repos install --dry-run
```

Check for unrelated changes and secret updates before running `fullsend repos install`.
Merge any generated configuration PRs through normal review. Run `fullsend repos status`
and verify that each repository is current and its default branch has `kill_switch: true`
in `.fullsend/config.yaml`. Keep the manifest in sync while paused. To resume, restore the
recorded values and repeat the preview, install and verification. Leave previously disabled
repositories paused. See the [Fullsend configuration reference](https://fullsend.sh/docs/reference/config-reference).

#### Pausing automatic PR reviews

Fullsend reports findings of medium severity or higher. A rejection leaves the PR open for
maintainers to decide. Apply `skip-review` to pause new automatic Fullsend reviews. Maintainers
can still comment `/fs-review` for a manual review. Remove the label to resume reviews on the
next eligible push or ready-for-review event. See the [review process](./CONTRIBUTING.md#review-process)
for CodeRabbit and human approval requirements.

With [custom triggers in Fullsend v0.59.0](https://github.com/fullsend-ai/fullsend/blob/v0.59.0/docs/guides/user/cel-triggers-reference.md#choosing-when-review-runs),
pushes by Fullsend’s fix agent need a manual `/fs-review` even when the PR has no `skip-review` label.

## API overview

All endpoints are versioned under `/api/v1`. Full specification at [eval-hub.github.io/eval-hub](https://eval-hub.github.io/eval-hub/).

| Endpoint | Methods | Description |
| --- | --- | --- |
| `/api/v1/evaluations/jobs` | POST, GET | Create or list evaluation jobs |
| `/api/v1/evaluations/jobs/{id}` | GET, DELETE | Get status or cancel a job |
| `/api/v1/evaluations/collections` | GET, POST | List or create benchmark collections |
| `/api/v1/evaluations/providers` | GET, POST | List or create providers |
| `/api/v1/evaluations/providers/{id}` | GET, PUT, PATCH, DELETE | Manage a provider |
| `/api/v1/evaluations/jobs/{id}/events` | POST | Submit job events |
| `/api/v1/health` | GET | Health check (no identity headers; no build/version fields) |
| `/metrics` | GET | Prometheus metrics |

Detailed API documentation: [eval-hub.github.io/eval-hub](https://eval-hub.github.io/eval-hub/)

## Custom backends

EvalHub supports Bring Your Own Framework (BYOF). Extend the `FrameworkAdapter` class from the [eval-hub-sdk](https://github.com/eval-hub/eval-hub-sdk) and implement a single method -- EvalHub handles scheduling, status reporting, and result aggregation.

```python
from evalhub.adapter import FrameworkAdapter, JobSpec, JobCallbacks, JobResults, EvaluationResult

class MyAdapter(FrameworkAdapter):
    def run_benchmark_job(self, config: JobSpec, callbacks: JobCallbacks) -> JobResults:
        # run your evaluation logic, report progress via callbacks
        callbacks.report_status(JobStatusUpdate(status=JobStatus.RUNNING, progress=0.5))
        score = evaluate(config.model, config.parameters)
        return JobResults(
            id=config.id,
            benchmark_id=config.benchmark_id,
            model_name=config.model.name,
            results=[EvaluationResult(metric_name="accuracy", metric_value=score)],
            num_examples_evaluated=100,
            duration_seconds=elapsed,
        )
```

Register the new provider by adding a YAML entry to the providers ConfigMap. No additional services or TCP listeners are required -- adapters run as jobs, not servers. Once registered, the provider and its benchmarks are available through the standard `/api/v1/evaluations/providers` endpoint.

## Project structure

```text
eval-hub/
├── cmd/eval_hub/          # Entry point (main binary)
├── internal/
│   ├── handlers/          # HTTP request handlers
│   ├── storage/           # Database abstraction (SQLite, PostgreSQL)
│   ├── mlflow/            # MLflow client
│   ├── runtimes/          # Backend execution adapters
│   ├── config/            # Viper-based configuration
│   ├── validation/        # Request validation
│   ├── metrics/           # Prometheus instrumentation
│   └── logging/           # Structured logging (zap)
├── config/                # config.yaml and provider definitions
├── docs/src/              # OpenAPI 3.1.0 specification (source of truth)
├── tests/features/        # BDD tests (godog)
├── Containerfile          # Multi-stage ubi10 container build
└── Makefile               # Build, test, and dev targets
```

## Local mode

EvalHub can run evaluations locally without a Kubernetes cluster. See the [local mode guide](https://eval-hub.github.io/guides/local-mode/) for configuration, architecture details, and troubleshooting, and the [local mode tutorial](https://eval-hub.github.io/guides/local-mode-tutorial/) for a step-by-step walkthrough. A self-contained [LightEval example](examples/local-lighteval/) is included in this repository.

When local mode has `mlflow.tracking_uri` configured, each local evaluation subprocess automatically receives that direct URI as `MLFLOW_TRACKING_URI`. Local subprocess environment variables are applied in this order, with later values replacing matching earlier values:

1. Inherited process environment
2. EvalHub and service configuration values
3. Provider `runtime.local.env` values

## Further reading

- [API documentation](https://eval-hub.github.io/eval-hub/) -- full endpoint reference
- [Local mode guide](https://eval-hub.github.io/guides/local-mode/) -- running evaluations without Kubernetes
- [CONTRIBUTING.md](./CONTRIBUTING.md) -- contribution guidelines
- [OpenAPI spec](./docs/openapi.yaml) -- machine-readable API definition

## Licence

Apache 2.0 -- see [LICENSE](./LICENSE).
