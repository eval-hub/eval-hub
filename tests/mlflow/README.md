# MLflow local development and tests

This directory runs a **local MLflow tracking server** for development and for godog BDD tests under `features/`. It uses a **dedicated Python virtual environment** in `tests/mlflow/.venv`, managed with [uv](https://docs.astral.sh/uv/). That venv is separate from the repository-root `.venv` used by `make test-fvt` and the Python server.

A venv holds **one** MLflow distribution at a time, so `TestMLFlowIntegration`
gives every release it exercises its own venv, `tests/mlflow/.venv-<version>`
(for example `.venv-3.8.1`), and never touches the `.venv` you use by hand.

## Prerequisites

- [uv](https://docs.astral.sh/uv/) on your `PATH`
- Go (for `make test-godog-server`)
- `curl` or `wget` (optional; used to wait for server readiness)

## Quick start

```bash
make install-mlflow   # uv pip install mlflow into .venv (via scripts/download_mlflow.sh)
make start-mlflow       # start server in the background
```

Point clients at the server:

```bash
export MLFLOW_TRACKING_URI=http://127.0.0.1:5000
```

Stop the server:

```bash
make stop-mlflow
```

## Make targets

Run `make help` for a short list.

| Target | Description |
|--------|-------------|
| `help` | List targets and descriptions |
| `init-python` | Create `$(VENV_DIR)` with `uv venv` (default `.venv`, Python `3.12`) |
| `install-mlflow` | Depends on `init-python`; installs MLflow with `uv pip` into the venv |
| `start-mlflow` | Install (locked), stop this port, then start MLflow in the background |
| `stop-mlflow` | Stop the server on `MLFLOW_PORT` only, signalling only processes verified as that port's MLflow server: the `mlflow server` process and its uvicorn/gunicorn workers, found through the PID file and port listeners |
| `test-godog-server` | Start server, run godog tests (`-tags=godog`), then stop server |
| `test-unit-server` | Run every case of the Go `TestMLFlowIntegration` version matrix (see below) |
| `test-unit-server-fast` | Run the representative subset the default unit test run uses |
| `clean` | Remove `bin/` (SQLite DB, logs, artifact dirs) and any stray `mlartifacts/` |
| `clean-venvs` | Remove the version-scoped venvs the Go tests create (`$(VENV_DIR)-*`) |
| `cls` | Clear the terminal |

Typical workflow: **`init-python` → `install-mlflow` → `start-mlflow`**.

## Configuration

Override defaults on the `make` command line or in the environment:

| Variable | Default | Purpose |
|----------|---------|---------|
| `VENV_DIR` | `.venv` | uv virtualenv location (under `tests/mlflow`); the Go tests derive `.venv-<version>` per release |
| `PYTHON` | `3.12` | Python version passed to `uv venv` |
| `MLFLOW_VERSION` | latest GitHub release (fallback `3.18.0`) | MLflow package version for `uv pip install` (see **MLflow version note** below) |
| `MLFLOW_HOST` | `127.0.0.1` | Server bind address |
| `MLFLOW_PORT` | `5000` | Server port |
| `MLFLOW_BACKEND_STORE_URI` | `sqlite:///bin/mlflow_<port>.db` | Tracking store URI |
| `MLFLOW_DEFAULT_ARTIFACT_ROOT` | `./bin/mlruns_<port>` | Experiment artifact root (metadata location) |
| `MLFLOW_ARTIFACTS_DESTINATION` | `./bin/mlartifacts_<port>` | Proxied artifact storage (`--serve-artifacts`; uploads via `/api/2.0/mlflow-artifacts`) |
| `MLFLOW_TRACKING_URI` | `http://127.0.0.1:5000` | Used by `test-godog-server` and client apps |
| `MLFLOW_WORKERS` | unset (MLflow's `4`) | `mlflow server --workers`; the Go tests pass `1` for a faster start |
| `MLFLOW_SKIP_INSTALL` | `false` | `true` makes `start-mlflow` start whatever is already in `$(VENV_DIR)` and fail if it holds no `mlflow` |
| `MLFLOW_FORCE_INSTALL` | `false` | `true` reinstalls even when the requested version is already present |
| `MLFLOW_LOCK_FILE` | `bin/.mlflow.lock` | Lock serializing install+start; the Go tests use one per port |

Examples:

```bash
make init-python PYTHON=3.12
make install-mlflow MLFLOW_VERSION=3.8.1
make start-mlflow MLFLOW_PORT=5001
MLFLOW_TRACKING_URI=http://127.0.0.1:5001 make test-godog-server
```

## What gets created

- **`.venv/`** — Python environment with `mlflow` CLI (`tests/mlflow/.venv/bin/mlflow`)
- **`.venv-<version>/`** — one such environment per release the Go integration tests
  run (for example `.venv-3.8.1`, `.venv-3.18.0`); each holds exactly one MLflow release
- **`bin/mlflow_<port>.db`** — SQLite tracking backend (when using default `MLFLOW_BACKEND_STORE_URI`)
- **`bin/mlruns_<port>/`** — Experiment artifact root (metadata)
- **`bin/mlartifacts_<port>/`** — Proxied artifact files (eval cards, etc.)
- **`bin/mlflow_<port>.log`** — Server stdout/stderr from the last `start-mlflow`

`make clean` removes `bin/` and any stray root `mlartifacts/`; it does not delete `.venv`. `make clean-venvs` removes the version-scoped `.venv-*` directories (`make clean` leaves them alone because reinstalling a release is slow). To recreate Python from scratch:

```bash
rm -rf .venv && make init-python install-mlflow
rm -rf .venv-*   # or: make clean-venvs
```

## Godog tests

MLflow-specific scenarios live in `features/` and are built with the `godog` tag. They expect **`MLFLOW_TRACKING_URI`** to point at a running server.

```bash
# Managed server (start → test → stop)
make test-godog-server

# Or use your own server
make start-mlflow
export MLFLOW_TRACKING_URI=http://127.0.0.1:5000
go test -v -tags=godog ./...
make stop-mlflow
```

Repository-wide FVT (`make test-fvt` from the repo root) **excludes** `@mlflow` scenarios by default; use this directory when working on MLflow integration tests.

## Go integration tests (MLflow version matrix)

`TestMLFlowIntegration` in `internal/eval_hub/mlflow` starts a real tracking
server for every MLflow **minor** release line from **3.8.1** to the newest
stable release published at
[`mlflow/mlflow` releases/latest](https://api.github.com/repos/mlflow/mlflow/releases/latest),
using that line's newest patch (for example `3.15.2`, not `3.15.0`). Each
release runs twice — with workspaces disabled and with `--enable-workspaces` —
starting at **3.10.0**, the first `mlflow server` release that accepts the flag;
3.8.x and 3.9.x only run the default case.

Every case boots a real Python server (~6s), so **the default run only covers a
representative subset**: the oldest release, the first workspaces-capable
release, and the newest release (5 cases, ~25s instead of ~145s). The full
matrix — 11 releases, 20 cases — runs in the `mlflow-version-matrix` CI job on
pushes to `main`/`develop` and on release tags, and on demand:

```bash
make test-mlflow          # from the repo root: representative subset (also part of make test)
make test-mlflow-matrix   # from the repo root: every supported release
MLFLOW_VERSION_MATRIX=full go test ./internal/eval_hub/mlflow -run TestMLFlowIntegration -count=1
make test-unit-server      # from tests/mlflow: every case
go test -v ./internal/eval_hub/mlflow -run 'TestMLFlowIntegration/v3.16.1' -count=1   # one release
go test ./tests/mlflow/testutil -v -count=1                                            # version-resolution unit tests
```

The version list is resolved over the network when the test starts. When GitHub
is unreachable, rate-limited, or returns nothing, the test falls back to the
pinned list in `tests/mlflow/testutil/versions.go` instead of failing. Set
`GITHUB_TOKEN` to raise the unauthenticated API rate limit.

The test installs each release once, up front, into **that release's own
virtualenv** (`testutil.EnsureVersion` → `tests/mlflow/.venv-<version>`), then
starts that release's servers concurrently — `MLFLOW_TEST_PARALLEL` bounds how
many run at once (default `4`). Per-release venvs are required, not a
convenience: `uv pip install` replaces the installed distribution, so releases
sharing one venv would each overwrite the previous install and every case would
end up running whichever release was installed last. Installs skip a release that
is already in its venv; set `MLFLOW_FORCE_INSTALL=true` to reinstall anyway.

Each case gets its own port starting at `5010`, but the port is only a
preference: before starting a server the test probes whether it can be bound and,
when another process already holds it (a stale tracking server, a local tool),
tries the next free port instead and logs the switch. A probe releases the port
before MLflow binds it, so a process that claims it in that window cannot be
prevented: the failed start is retried on the next free port (up to five attempts)
and `scripts/stop_mlflow.sh` only signals processes verified as that port's MLflow
server, leaving an unrelated listener running. A worker that outlives its parent is
recognised by its own command line, so an orphaned `mlflow server` worker is still
stopped. Concurrent starts are safe because
each case has its own port, SQLite store, artifact directories, lock file
(`bin/.mlflow_<port>.lock`) and venv (`.venv-<version>`); only the install writes a
venv, and starts never install (`MLFLOW_SKIP_INSTALL=true`). Per-case
make output is written to `bin/mlflow_<version_with_underscores>.log` (for
example `bin/mlflow_3_16_1_workspaces.log`) and structured test logs to
`bin/mlflow_tests.log`.

## Scripts

| Script | Role |
|--------|------|
| `scripts/download_mlflow.sh` | Installs MLflow plus the pinned dependencies (see the pin comments in the script) into `$(VENV_DIR)` via `uv pip install`; skipped only when the venv already holds the requested release **and** the current pin set |
| `scripts/run_mlflow.sh` | Starts `mlflow server`, waits for `/health`, logs to `bin/mlflow.log` |
| `scripts/stop_mlflow.sh` | Stops background MLflow server processes on `MLFLOW_PORT`, killing only processes verified as that port's MLflow server |

`make start-mlflow` installs MLflow first via its `install-mlflow` dependency. The `run_mlflow.sh` script itself does **not** auto-install; it exits with guidance if `mlflow` is missing. Run `make clean` if there are issues with the database.

## MLflow version note

Eval-hub probes `GET /api/3.0/mlflow/server-info` at startup and only sends the `X-MLFLOW-WORKSPACE` header when the server reports `workspaces_enabled: true`.

A default local server from `make start-mlflow` does **not** enable workspaces. If you install **MLflow 3.10+** (for example `MLFLOW_VERSION=3.13.0`) and eval-hub still sent workspace headers (for example from `X-Tenant` on job create), MLflow 3.13+ returned `FEATURE_DISABLED` and job creation failed. Eval-hub now skips the workspace header in that case.

For local dev with eval-hub + this Makefile server, stay on the latest version with `--enable-workspaces` unless testing other versions or features.

When workspaces are enabled, eval-hub **creates the workspace automatically** (via `POST /api/3.0/mlflow/workspaces`) before creating experiments, using the tenant from `X-Tenant` as the workspace name (for example `test-tenant`). You do not need to create workspaces manually in the MLflow UI for FVT-style flows.

## Relation to eval-hub

- Eval-hub service MLflow settings (e.g. `MLFLOW_TRACKING_URI` in config) are documented in the main [AGENTS.md](../../AGENTS.md) and config YAML.
- This tree is only for **local MLflow server + MLflow-focused godog tests**, not for building eval-hub binaries.
