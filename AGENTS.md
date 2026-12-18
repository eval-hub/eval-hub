# AGENTS.md

This file provides guidance to AI agents when working with code in this repository.

This repository contains the following components:

- The EvalHub API Service
- The EvalHub MCP Service
- The EvalHub Runtime Sidecar Container
- The EvalHub Runtime Init Container

## Build and Development Commands

For a full list of Makefile targets, run `make help`.

### Running the API service

```bash
make start-service                # default port 8080
PORT=3000 make start-service      # custom port
make stop-service
go run cmd/eval_hub/main.go       # direct Go run
```

### Building

```bash
make build              # all binaries (service, init, sidecar, mcp) into bin/
make build-service      # API service only
make build-mcp          # evalhub-mcp only
./bin/eval-hub
./bin/evalhub-mcp
```

### Testing

```bash
make test               # unit tests (internal, cmd, pkg, …)
make test-scripts       # Python regression tests for scripts/ (kind mock protocol and dev runtime resolution)
make test-fvt           # godog FVT (tests/features)
make test-all           # unit + script regressions + FVT + FVT against started server
make test-coverage      # HTML under bin/

go test -v ./internal/eval_hub/handlers -run TestHandleName
go test -v ./tests/features -run TestFeatureName
```

FVT scenarios use godog tags (for example `@local_runtime` for a full local job runtime, `@cluster` for Kubernetes-only). Default `make test-fvt` excludes `@local_runtime`, `@cluster`, and `@mlflow` via `FVT_TAGS`; see **tests/features/README.md**.

### Code Quality

```bash
make fmt                # Format code with go fmt
make lint               # Run go vet
make vet                # Run go vet (same as lint)
```

**Always run `make fmt lint` after file changes and before committing.** This ensures consistent formatting and catches issues early.

`make lint` and `make vet` static-analyse with the Go toolchain declared in `go.mod` (`GOTOOLCHAIN=go<version>`, `GO_TOOLCHAIN` in the Makefile), not the Go installed on the machine, so every contributor and CI type-check against the same standard library. Always lint through `make lint` (pre-commit does the same) rather than a globally installed `golangci-lint` from Homebrew or a distro package: the linter bundles an export-data importer that only understands standard-library data up to the Go release it shipped with, so a newer local Go fails with `cannot decode "internal/goarch", export data version N is greater than maximum supported version M`. When `go.mod` is bumped (see **Go Version**), bump `GOLANGCI_LINT_VERSION` in the Makefile and `version` in `.github/workflows/golangci-lint.yml` together, and move the other two standard-library-parsing pins in the same PR: `GOVULNCHECK_VERSION` in the Makefile and the pinned `securego/gosec` action image in `.github/workflows/ci.yml`. A pin that predates the toolchain either panics in the SSA builder (`govulncheck`) or reports `cannot decode "<pkg>", export data version N is greater than maximum supported version M` (`gosec`).

If a `.pre-commit-config.yaml` file exists, run `pre-commit install && pre-commit install --hook-type commit-msg` before making any commits. This automatically enforces formatting, linting, and commit message conventions on every commit.

Prefer `POSTGRES_USE_IMAGE=true` when running pre-commit hooks (including via
`git commit`) if Podman or Docker is available. For Docker, also set `PODMAN=docker`.

**Do not use `#nosec` or `//gosec:disable` annotations in Go files.** CI rejects any PR that contains either inline suppression form. Fix the underlying code instead (e.g. use `os.OpenInRoot` for path-traversal-safe file access). If a gosec finding cannot be structurally fixed, add a path-scoped `--exclude-rules` entry in the Gosec Security Scanner step of `.github/workflows/ci.yml`.

#### Vulnerability waivers (govulncheck)

`make govulncheck` has no way to silence a finding — upstream govulncheck states there is "no support for silencing vulnerability findings" ([go.dev/issue/61211](https://go.dev/issue/61211)) — and it exits 0 whenever `-format=json`, `-format=sarif` or `-format=openvex` is requested. The target therefore runs govulncheck in JSON mode and pipes the report through `scripts/check_govulncheck_waivers.py`, which re-implements the exit status from the report plus the dated `[[IgnoredVulns]]` waivers in `osv-scanner.toml`.

Rules for a waiver:

- It is only for a fix that **already exists upstream** but is not yet in the toolchain or module we consume — for example a standard-library CVE that a Go patch release already fixes while `registry.access.redhat.com/ubi10/go-toolset` publishes only an earlier patch, so `go.mod` cannot move yet (see **Go Version**).
- Every entry needs `ignoreUntil` (a TOML date) and `reason`. The gate **fails** once `ignoreUntil` passes, so a waiver cannot be forgotten, and it warns when an entry no longer matches any finding (stale).
- Never bypass the gate instead: do not add `|| true`, do not drop the step, and do not point `GOTOOLCHAIN` at a toolchain we do not ship just to make the scan green.
- Removal trigger: record in each `reason` how to tell when the entry can go. For a toolchain waiver, run `podman run --rm registry.access.redhat.com/ubi10/go-toolset:1.27 go version`; once it reports the Go patch that carries the fix, bump `go.mod` and `Containerfile`, delete the entry, and confirm `make govulncheck` still passes. `GO-2026-6859` (`net/http` HTTP/1 `MaxBytesReader` header race, fixed in go1.27.4/go1.26.11) followed that path and was removed when go-toolset began publishing go1.27.4, which is now the `go.mod` version.

### Go Version

The version in `go.mod` is the source of truth for local development. If your local Go toolchain is older than the version in `go.mod` but at least Go 1.21, use `GOTOOLCHAIN=auto` to let Go automatically download the required version. Never downgrade `go.mod` to match a locally installed toolchain.

`GOTOOLCHAIN=auto` requires an installed Go 1.21+ binary. Contributors on older Go versions should upgrade to Go 1.21 or newer, or use the project container (`podman build` / `podman run` with the repo `Containerfile`; see README), before relying on automatic toolchain switching.

For intentional Go upgrades, follow `CLAUDE.md` (CVE fixing → Updating the golang version) and the `golang-toolchain-update` dev skill (see [Development Skills](#development-skills)). The target version must exist in the `go-toolset` image referenced by the `Containerfile` (`registry.access.redhat.com/ubi10/go-toolset`) before updating `go.mod`.

### Version Bumps

When updating the project version, edit these four source files:

1. **`VERSION`** — single-line version string
2. **`cmd/eval_hub/main.go`** — `Version` constant
3. **`Containerfile`** — both `BUILD_NUMBER` ARG defaults (builder and runtime stages)
4. **`docs/src/openapi.yaml`** — `info.version`

Then run `make documentation` to regenerate the bundled docs. Do **not** hand-edit the generated files under `docs/` (`openapi.yaml`, `openapi.json`, `openapi-internal.yaml`, `openapi-internal.json`, `index*.html`).

For each GitHub release, publish curated release notes (human-readable summary and
upgrade impact — not raw `git log`). Use the `release-notes` dev skill (see
[Development Skills](#development-skills) and `CLAUDE.md`).

### Dependencies

```bash
make install-deps       # Download and tidy dependencies (requires Python 3 for test color output via scripts/grcat)
make update-deps        # Update all dependencies to latest
# Note: uv (https://docs.astral.sh/uv/) is required for `make test-fvt` and `make start-service` (manages Python venv and test dependencies)
```

### Cleanup

```bash
make clean              # Remove build artifacts and coverage files
```

### Database (PostgreSQL for local/dev)

Targets are defined under `tests/postgres` (run from that directory).

```bash
cd tests/postgres
make install-postgres
make start-postgres
make stop-postgres
make create-database
make create-user
make grant-permissions
```

## Development Skills

Maintainer workflows live in the external skills repository
[`eval-hub/eval-hub-skills`](https://github.com/eval-hub/eval-hub-skills)
(`dev-skills/`), which is shared by every eval-hub repository. Do **not** add
copies under `.claude/skills/`; change the external skill instead.

| Skill | Use it when |
| --- | --- |
| `evalhub-bug-review` | Reviewing an eval-hub PR, branch, commit range, or working-tree change for bugs. Returns a severity-ranked findings table and never edits code. |
| `fix-fvt-test` | Diagnosing a failing FVT (godog) scenario on an OpenShift AI cluster from the JUnit report, test log, and pod logs. |
| `golang-toolchain-update` | Auditing Go CVEs and bumping the Go toolchain, gated on the go-toolset image publishing the target tag. Modes: `cve` (default) and `latest`. |
| `release-notes` | Drafting OpenSSF-compliant, human-readable GitHub release notes for a tag or version. |

The human review workflow — the `ready-for-review` label, the approval ruleset
and the reviewer checklist — is documented in `CONTRIBUTING.md` →
[Review Process](./CONTRIBUTING.md#review-process).

**Claude Code:** the committed `.claude/settings.json` declares the `evalhub`
marketplace (`extraKnownMarketplaces`) and enables the four skills as plugins
(`enabledPlugins`), but declaring and enabling a plugin does not download or
install it: on a fresh machine `/evalhub-bug-review`, `/fix-fvt-test`,
`/golang-toolchain-update` and `/release-notes` are **not** available until each
collaborator installs them. Claude Code can also fetch enabled plugins in the
background once a session starts, which needs network access, but a fresh clone
starts with **none** of the four skills installed, so install the ones you rely
on explicitly before you need them — when you need the skill immediately after
cloning, when you want to review what a plugin adds before it runs, or when you
will need it in a later offline session.
An install only helps that later offline session once its download has finished:
offline work can use only the plugins that are already downloaded, and the
background fetch cannot run without network. Use project scope:

```shell
claude plugin install evalhub-bug-review@evalhub --scope project
# repeat for fix-fvt-test, golang-toolchain-update and release-notes
```

In a session, `/plugin install <skill>@evalhub` opens the panel where you can
choose **Install for all collaborators on this repository (project scope)**. In
another repository, copy the `extraKnownMarketplaces` / `enabledPlugins` block
from `.claude/settings.json`.

**Other harnesses** (Cursor, Codex CLI, …) do not read Claude Code plugins. Keep
a shallow clone current and symlink the skills into your harness's skills
directory (`~/.agents/skills` by default, the cross-harness user skills directory
read by Cursor and Codex CLI; Claude Code reads `~/.claude/skills`, so pass
`DEV_SKILLS_TARGET_DIR=~/.claude/skills` for it):

```bash
make install-dev-skills     # optional: DEV_SKILLS_REF=<ref> DEV_SKILLS_CLONE_DIR=<path> DEV_SKILLS_TARGET_DIR=<path> DEV_SKILLS_FORCE=true
make uninstall-dev-skills   # honours DEV_SKILLS_TARGET_DIR and DEV_SKILLS_CLONE_DIR
```

`DEV_SKILLS_FORCE=true` passes `--force` through to
`scripts/install-dev-skills.sh`, which is what a refused install needs: the script
will not replace a pre-existing skill entry or discard uncommitted changes in the
cached clone (`~/.cache/eval-hub-skills`) without it. Those changes are usually
local edits to a skill file made through the symlink — the link points into the
clone, so editing the skill in the harness directory edits the checkout.

For Claude Code, point the target at its user skills directory, for example
`make install-dev-skills DEV_SKILLS_TARGET_DIR=~/.claude/skills`.

Then attach the skill file from the clone, for example
`@~/.cache/eval-hub-skills/dev-skills/release-notes/SKILL.md`, or from any
checkout of `eval-hub/eval-hub-skills` as
`@dev-skills/release-notes/SKILL.md`.

Invoke a skill by name once installed (for example `/release-notes` in Claude
Code) or ask for it naturally; each `SKILL.md` documents its own steps.

## Git commits

Use [Conventional Commits](https://www.conventionalcommits.org/) with an optional scope (e.g. `feat(http): …`).
Accepted type prefixes: `build`, `bump`, `chore`, `ci`, `docs`, `feat`, `fix`, `perf`, `refactor`, `revert`, `style`, `test`.

When a change is assisted by AI, add an `Assisted-by` trailer at the **end** of the commit message body (after the subject and any description). Name both the model that produced the change and the harness that ran it, using the full model identifier rather than a generic product name:

```text
Assisted-by: <full model name> (<harness>)
```

This file guides every agent harness used on the repository (Cline, Codex CLI, Claude Code, Cursor, …), so the trailer is generated in the harness that is running the change rather than hard-coded per tool. No harness lets an agent read its own deployment name, and an agent must not guess it or ask the author for it:

```bash
make -s assisted-by-trailer        # prints the trailer for the harness running the command
```

For example `Assisted-by: Muse-Spark-Open-816B-A42B-NVFP4 (Cline)` from Cline, or `Assisted-by: gpt-6.1-sol (Codex CLI)` from Codex CLI.

`scripts/assisted-by-trailer.sh` resolves the harness first, then reads that harness's model: `AI_MODEL` (any harness), else the harness environment (`CLINE_MODEL`, `CODEX_MODEL`, `CLAUDE_MODEL`, `ANTHROPIC_MODEL`, `OPENAI_MODEL`, `GEMINI_MODEL`, `CURSOR_MODEL`), else that harness's metadata (Cline `~/.cline/data`, Codex CLI `~/.codex/config.toml`, Claude Code `~/.claude/settings.json`). The harness name comes from `AI_HARNESS` or the harness environment (`CLINE_ACTIVE`, `CODEX_HOME`, `CLAUDECODE`, `CURSOR_*`, `COPILOT_AGENT`); when several harnesses are installed and none is hinted, it refuses to guess and asks for `AI_HARNESS`. It prints the last path segment of the model id by default (pass `--keep-prefix` to the script for the full routing id) and exits non-zero when either value cannot be determined — only then set `AI_MODEL='<full model name>'` (and `AI_HARNESS='<harness>'`) or ask the author. Add the printed line verbatim.

Add exactly one attribution trailer per commit and do not stack several.

For DCO sign-off, use `git commit -s` (or `git commit --signoff`). Do **not** include a `Signed-off-by` line in the commit message body; `-s` appends it from the author's configured `user.name` and `user.email`.

## Production container build

The production image for eval-hub is built by Konflux from the
[`red-hat-data-services/eval-hub`](https://github.com/red-hat-data-services/eval-hub)
repository using `Dockerfile.konflux`
(<https://github.com/red-hat-data-services/eval-hub/blob/main/Dockerfile.konflux>),
not from the `Containerfile` in this repository. The `Containerfile` here is
for upstream and development builds only.

When reviewing or making changes that affect the production image — base
images, build steps, dependencies, the Go toolchain version, build arguments
— flag that the downstream Konflux `Dockerfile.konflux` must be kept in sync
separately; a change merged here does not reach production on its own.

## Architecture Overview

Layout and request flow: **ARCHITECTURE.md** (in this repository). Supplementary docs: <https://github.com/eval-hub/eval-hub.github.io>.

### Automated code reviews

- Prioritize correctness, security, regressions and API compatibility. For each
  defect, cite the affected code, a plausible input or sequence of events, and
  the resulting impact. Label unverified assumptions as questions.
- Recommend the smallest fix within the PR's scope. Avoid speculative edge
  cases and abstractions for hypothetical future requirements.
- On re-review, check previous findings and defects introduced by the latest
  changes. Reopen settled decisions only when new evidence warrants it.
  Check existing threads before reporting the same issue as another reviewer.

### Cross-repository reviews

Use [BOOKMARKS.md](./BOOKMARKS.md) to trace a changed interface to its consumers.
Check REST fields against the Python SDK, job payloads and callbacks against
adapters, and deployment settings against the TrustyAI operator. Consider
whether an older deployed client or adapter can still use the changed service.

Use the [RHOAI Next architecture](https://github.com/opendatahub-io/architecture-context/tree/main/architecture/rhoai.next/eval-hub/.analyzer)
for development and the matching release directory for release-specific work,
for example [RHOAI 3.7](https://github.com/opendatahub-io/architecture-context/tree/main/architecture/rhoai-3.7/eval-hub/.analyzer).

For a compatibility finding, cite the affected consumer, file and revision,
and show which input or behavior breaks. If the consumer is unavailable,
identify the unverified assumption and what would confirm it.

### Project Structure

This project follows the standard Go project layout with a clear separation between public entry points (`cmd/`)
and private application code (`internal/`).
See **ARCHITECTURE.md** for a concise layout and request flow.

- **cmd/eval_hub/** - Main API service entry point
- **cmd/evalhub_mcp/** - MCP server entry point (stdio and HTTP transports)
- **cmd/eval_runtime_init/** - Init container for Kubernetes job pods
- **cmd/eval_runtime_sidecar/** - Sidecar for job pods (proxy, readiness, termination log)
- **pkg/api/** - Shared API types (IDs, errors, request/response shapes)
- **pkg/evalhubclient/** - HTTP client library for the eval-hub REST API (used by MCP server and external consumers)
- **internal/eval_hub/abstractions/** - `Storage`, `Runtime`, and related interfaces
- **internal/eval_hub/config/** - Configuration loading with Viper
- **internal/eval_hub/constants/** - Shared constants (log field names, etc.)
- **internal/eval_hub/executioncontext/** - Per-request execution context (`Ctx`, logger, `User`, `Tenant`, etc.)
- **internal/eval_hub/handlers/** - HTTP handlers (depend on `Handlers` for config, storage, runtime)
- **internal/eval_hub/http_wrappers/** - `RequestWrapper` / `ResponseWrapper` abstractions for handlers
- **internal/eval_hub/runtimes/** - Local and Kubernetes runtime implementations
- **internal/eval_hub/storage/** - Persistence implementations (e.g. SQL)
- **internal/logging/** - Logger creation (zap backend, `slog` API)
- **internal/eval_hub/metrics/** - Prometheus metrics and middleware
- **internal/eval_hub/server/** - Server setup, routing, `newExecutionContext`
- **internal/evalhub_mcp/config/** - MCP server configuration (CLI flags, YAML profiles, env vars)
- **internal/evalhub_mcp/server/** - MCP server setup (transport selection, capabilities, client wiring)
- **docs/src/openapi.yaml** - OpenAPI 3.1.0 specification source; bundled/public copies under **docs/** (see `make generate-public-docs`)
- **tests/features/** - BDD-style FVT tests using godog

### Server Lifecycle

Main function (`cmd/eval_hub/main.go`) implements graceful shutdown:

1. Creates logger and loads service, provider, and collection config
2. Wires storage, validator, runtime, and MLflow client
3. Creates server with `server.NewServer(logger, serviceConfig, storage, validate, runtime, mlflowClient)`
4. If Prometheus is enabled, creates and starts a dedicated **MetricsServer** on port 8081 (configurable via `METRICS_PORT`)
5. Starts main API server in a goroutine
6. Waits for SIGINT/SIGTERM
7. Gracefully shuts down metrics server, then main server, with a bounded timeout

#### Metrics server

A separate `MetricsServer` (`internal/eval_hub/server/metrics_server.go`) serves `/metrics` on port 8081 bound to `0.0.0.0` over plain HTTP. This allows Prometheus to scrape metrics without going through kube-rbac-proxy auth. The main API server (bound to `127.0.0.1`) does not serve `/metrics` in cluster mode. In **local mode** (`--local`), `/metrics` is dual-served on both ports for FVT test compatibility.

### MCP Server

The MCP (Model Context Protocol) server exposes eval-hub functionality to AI agents. Entry point: `cmd/evalhub_mcp/main.go`. **MCP.md** documents deployment, authentication, and the full capabilities reference (tools including `discover_providers`, resources, prompts, and completions).

```bash
# Run directly
go run cmd/evalhub_mcp/main.go                          # stdio transport (default)
go run cmd/evalhub_mcp/main.go --transport http          # Streamable HTTP on localhost:3001
go run cmd/evalhub_mcp/main.go --transport http --port 4000 --host 0.0.0.0

# Build and run
make build-mcp
./bin/evalhub-mcp --version
./bin/evalhub-mcp --transport http

go test -v ./cmd/evalhub_mcp/ ./internal/evalhub_mcp/...
```

**CLI flags:** `--transport stdio|http|http-sse` (`http` = Streamable HTTP, default for remote; `http-sse` = legacy HTTP+SSE only), `--host`, `--port`, `--config`, `--version`

**Configuration precedence:** CLI flags > env vars (`EVALHUB_BASE_URL`, `EVALHUB_TOKEN`, `EVALHUB_TENANT`, `EVALHUB_CA_CERT_PATH`, `EVALHUB_LIST_PAGE_LIMIT`) > YAML config (`~/.evalhub/config.yaml`)

**Architecture:**

- `server.New()` creates the MCP server with advertised capabilities (tools, resources, prompts)
- `server.NewEvalHubClient()` creates an eval-hub API client from config
- `server.RegisterHandlers()` wires tool/resource/prompt handlers; handlers access the API client via closures
- MCP 2026-07-28 uses `server/discover` and per-request metadata; older revisions use the `initialize` handshake
- Streamable HTTP is stateless and does not require an `Mcp-Session-Id`; catalogs are fixed at startup
- Both transports share the same `*mcp.Server` instance, so capability listings are identical
- Uses `github.com/modelcontextprotocol/go-sdk` (Go MCP SDK)

### Important Implementation Notes

#### Configuration Discovery

When running locally:

- Loads `config/config.yaml`
- Also loads provider and collection YAML definitions from the config directory (`LoadProviderConfigs`, `LoadCollectionConfigs` in `cmd/eval_hub/main.go`)
- Environment variables override file config
- Secrets from files (if directory exists) override everything

#### Eval runtime sidecar (Kubernetes job pods)

- Loads **`sidecar_config.json`** only (default `/meta/sidecar_config.json`; local override via `--sidecarconfig`).
- **No `evalhub-config` ConfigMap** on job pods; proxy targets and TLS live in JSON (`eval_hub.base_url`, `mlflow.tracking_uri`, `mlflow.token_path`, CA paths, optional `eval_hub.token`).
- Termination message path is **fixed in the sidecar binary** (`/data/termination-log`).
- Local dev: `config/sidecar_runtime_local.json` or `make start-sidecar`.
- Local mode (since v0.0.2): `make start-sidecar SIDECAR_CONFIG_FILE=config/sidecar_local_mode.json` — starts the sidecar with `local_mode: true` on port 8082, skipping OCI/MLflow proxy initialization and SA token auth.

#### Request identity (kube-rbac-proxy)

Cluster traffic reaches eval-hub through **kube-rbac-proxy**, which handles Bearer token authentication and RBAC authorization. Forwarded requests include:

- **`X-Tenant`** — tenant namespace; required on evaluation API routes in cluster mode only
- **`X-User`** — authenticated caller identity; required in cluster mode; used for resource ownership

**`GET /api/v1/health`** is unauthenticated (no identity headers) and returns `status` and `timestamp` only.

eval-hub does not perform in-process TokenReview/SAR; it trusts these headers from the proxy and applies tenant/user scoping in storage and handlers.

#### Request ID Tracking

All requests are tagged with a request ID for distributed tracing:

- Extracted from `X-Global-Transaction-Id` header if present
- Auto-generated UUID if header missing
- Automatically added to all log entries for that request
- Useful for correlating logs across services
