# Contributing to Eval Hub

Thank you for your interest in contributing to Eval Hub! This document provides guidelines for contributing to the project.

## Table of Contents

- [Code of Conduct](#code-of-conduct)
- [Getting Started](#getting-started)
- [Development Setup](#development-setup)
- [How to Contribute](#how-to-contribute)
- [Development Workflow](#development-workflow)
- [Code Standards](#code-standards)
- [Testing](#testing)
- [Pull Request Process](#pull-request-process)
- [Issue Reporting](#issue-reporting)
- [Documentation](#documentation)
- [Community](#community)

## Code of Conduct

This project and everyone participating in it is governed by our Code of Conduct. By participating, you are expected to uphold this code. Please report unacceptable behavior to the project maintainers.

## Getting Started

Eval Hub is an API REST server that serves as a routing and orchestration layer for evaluation backends. It supports flexible deployment options from local development to production Kubernetes/OpenShift clusters. Before contributing, familiarize yourself with:

- **Architecture**: Read the [README.md](README.md) for project overview
- **API Documentation**: See the bundled [OpenAPI spec](./docs/openapi.yaml) (generated from [docs/src/openapi.yaml](./docs/src/openapi.yaml)) or the [live docs](https://eval-hub.github.io/eval-hub/) for endpoint specifications
- **Deployment Options**: Understand local development, Podman, and Kubernetes/OpenShift deployment models

### Prerequisites

**Required for All Development:**

- Go at the version specified in `go.mod` or newer
- [Make](https://www.gnu.org/software/make/) for build automation
- Git
- [uv](https://docs.astral.sh/uv/) for Python virtual environment management (required by `make test-fvt`, `make start-service`, and pre-commit hooks)

**Optional for Container Testing:**

- Podman (for containerization testing)

**Optional for Cluster Integration Testing:**

- Access to a Kubernetes/OpenShift cluster
- kubectl or oc CLI tools

## Development Setup

1. **Fork and Clone**

   ```bash
   git clone https://github.com/your-username/eval-hub.git
   cd eval-hub
   ```

2. **Install Dependencies**

   ```bash
   # Download and tidy Go dependencies
   make install-deps
   ```

3. **Configure Environment**

   Local settings are layered from [config/config.yaml](config/config.yaml): you can set values directly in that file; override them with environment variables listed under the `env_mappings` key (each entry maps an env var name to a config path, for example `PORT` → `service.port`); and load sensitive values from files under `secrets.dir` using `secrets.mappings` (each entry maps a secret file basename in that directory to a config path). The repository does not include a committed `.env` file; use exported environment variables, secret files you place under `secrets.dir`, and/or edits to `config/config.yaml`, depending on what you need for local work or a cluster.

4. **Install Pre-commit Hooks**

   ```bash
   pre-commit install
   ```

5. **Verify Setup**

   ```bash
   # Run tests to verify everything works
   make test

   # Start the development server (default port 8080)
   make start-service

   # Or use a custom port
   PORT=3000 make start-service
   ```

## How to Contribute

We welcome contributions in various forms:

### Types of Contributions

- **Bug Fixes**: Fix issues in existing functionality
- **Features**: Add new evaluation backends, API endpoints, or capabilities
- **Documentation**: Improve README, API docs, or add examples
- **Testing**: Add test coverage or improve test infrastructure
- **Performance**: Optimize existing code or reduce resource usage
- **DevOps**: Improve CI/CD, deployment, or monitoring

### Contribution Areas

1. **Backend Executors**: Add support for new evaluation frameworks
2. **API Endpoints**: Extend the REST API with new functionality
3. **Deployment Integration**: Improve local, Podman, or Kubernetes deployment and orchestration
4. **MLFlow Integration**: Enhance experiment tracking capabilities
5. **Monitoring**: Add metrics, logging, or health checks
6. **Documentation**: User guides, API documentation, examples

## Development Workflow

### 1. Create an Issue

Before starting work, create an issue to discuss:

- **Bug Reports**: Describe the problem with reproduction steps
- **Feature Requests**: Explain the use case and proposed solution
- **Architectural Changes**: See special requirements below
- **Questions**: Ask for clarification or guidance

#### Architectural Changes

**Definition**: Changes that affect system design, component interactions, or technology choices, including:

- New backend executors or evaluation frameworks
- API endpoint additions or modifications
- Database schema changes
- Deployment architecture updates
- New dependencies or technology stack changes
- Performance or security architectural decisions

**Required Process**:

1. **Create Issue**: Use `kind/architecture` label
2. **Discussion**: Allow community input and maintainer feedback in the issue
3. **Approval**: Maintainers add `status/accepted` label after discussion
4. **Implementation**: Only proceed with implementation after approval
5. **Closure**: Issues without approval will be closed with explanation

**Note**: Implementation PRs for architectural changes will only be accepted if the corresponding issue has `status/accepted` label.

### 2. Branch Strategy

```bash
# Create a feature branch from main
git checkout main
git pull origin main
git checkout -b feature/your-feature-name

# Or for bug fixes
git checkout -b fix/issue-description
```

### 3. Development Process

1. **Write Tests First**: For new features, write tests before implementation
2. **Implement Changes**: Write code following our standards
3. **Test Locally**: Run full test suite and verify functionality
4. **Document Changes**: Update relevant documentation

### 4. Commit Guidelines

Use conventional commits:

```bash
# Format: type(scope): description
git commit -m "feat(api): add collection-based evaluation endpoint"
git commit -m "fix(executor): handle timeout errors in NeMo evaluator"
git commit -m "docs(readme): update deployment instructions"
git commit -m "test(integration): add MLFlow integration tests"
```

**Types**: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `ci`, `chore`

PRs targeting `main` are checked by [commitlint](.github/workflows/commitlint.yml) (Commitizen). Messages should follow this format; CI also allows subjects prefixed with `EH` (project convention) or `Merge` / `merge:` for merge commits.

If you have [pre-commit](https://pre-commit.com) installed, commit messages are also checked locally:

```bash
pre-commit install --hook-type commit-msg
```

## Code Standards

### Code Quality Tools

We use automated tools to maintain code quality:

```bash
# Format code
make fmt

# Lint code
make lint

# Vet code
make vet

# Run all quality checks
pre-commit run --all-files
```

### Go Standards

- **Go Version**: Must be equal to or greater than the version in `go.mod`
- **Code Style**: Follow standard Go conventions (enforced by gofmt)
- **Error Handling**: Always check and handle errors explicitly
- **Documentation**: Use godoc-style comments for exported types and functions
- **Import Grouping**: Standard library, then external packages, then internal packages
- **No `#nosec` or `//gosec:disable` annotations**: CI rejects PRs containing either inline suppression form (`#nosec` or `//gosec:disable`). Fix the underlying code instead (e.g. use `os.OpenInRoot` for path-traversal-safe file access). If a gosec finding cannot be structurally fixed, add a path-scoped `--exclude-rules` entry in the Gosec Security Scanner step of `.github/workflows/ci.yml`

### Code Organization

- **Packages**: Keep packages focused and cohesive
- **Dependencies**: Add new dependencies carefully
- **Error Handling**: Return errors explicitly; use error wrapping with `fmt.Errorf` and `%w`
- **Logging**: Use structured logging with zap (wrapped in slog interface)
- **Configuration**: Use Viper for configuration management

### Example Code Structure

```go
// Package handlers provides HTTP request handlers for evaluation operations.
package handlers

import (
  "github.com/eval-hub/eval-hub/internal/eval_hub/executioncontext"
  "github.com/eval-hub/eval-hub/internal/eval_hub/http_wrappers"
)

// HandleCreateEvaluation processes a create-evaluation request.
// Evaluation handlers use ExecutionContext plus request/response wrappers (not raw http.ResponseWriter).
func (h *Handlers) HandleCreateEvaluation(
  ctx *executioncontext.ExecutionContext,
  req http_wrappers.RequestWrapper,
  w http_wrappers.ResponseWrapper,
) {
  ctx.Logger.Info("Processing evaluation")
  // Parse body via req, call storage/runtime, write JSON via w
}
```

## Testing

### Test Categories

- **Unit Tests**: Test individual functions and packages (in `internal/`)
- **FVT (Functional Verification Tests)**: BDD-style tests using godog (in `tests/features/`). Scenarios are tagged (`@local_runtime`, `@local`, `@cluster`, `@mlflow`, `@negative`, `@gha-wheel-sanity`) to control which run in each context. The `@local_runtime` tag marks scenarios that need a fully functional local evaluation runtime (local mode / job execution, not Kubernetes); those scenarios are **skipped in the default FVT run** (`~@local_runtime` in `FVT_TAGS`). Opt in by overriding `FVT_TAGS` / `GODOG_TAGS` as documented in `tests/features/README.md`. The `@gha-wheel-sanity` tag marks scenarios executed during GHA wheel validation via `scripts/gha_wheel_sanity_test.sh` (that job passes its own `FVT_TAGS`, so it is unaffected by the default `~@local_runtime`). See `tests/features/README.md` for all tags and examples.
- **Integration Tests**: Test component interactions

### Running Tests

```bash
# Run unit tests, FVT (godog), and FVT against a running server
make test-all

# Run only unit tests
make test

# Run only FVT tests (no server)
make test-fvt

# Run tests with coverage
make test-coverage

# Run specific unit test
go test -v ./internal/eval_hub/handlers -run TestHandleName

# Run specific FVT test
go test -v ./tests/features -run TestFeatureName
```

### Test Requirements

1. **New Features**: Must include unit and integration tests
2. **Bug Fixes**: Must include regression tests
3. **Coverage**: Aim for strong coverage; CI uploads reports to Codecov (`codecov.yml`). There is no hard minimum percentage enforced in the workflow today
4. **Performance**: Include performance tests for critical paths when relevant

### Test Structure

Use `httptest`, mocks, and test doubles as in `internal/eval_hub/handlers/*_test.go`. Handlers take `RequestWrapper` / `ResponseWrapper`, so tests typically build a `Handlers` instance and drive the wrapper types rather than calling `http.Handler` directly.

## OpenShift Deployment Testing

EvalHub can be deployed on OpenShift via the [TrustyAI operator](https://github.com/trustyai-explainability/trustyai-service-operator), which is included in [OpenDataHub](https://opendatahub.io/).

### Prerequisites for OpenShift

- Access to an OpenShift cluster
- Cluster admin permissions or sufficient RBAC permissions
- A container registry account (e.g., quay.io) for hosting your custom EvalHub image

### Deployment Steps

1. **Install OpenDataHub from OperatorHub**

   Install OpenDataHub 3.3 (recommended) from the OpenShift OperatorHub:
   - Navigate to Operators → OperatorHub in the OpenShift console
   - Search for "Open Data Hub"
   - Install version 3.3 (or latest stable version)

2. **Create a DataScienceCluster**

   Create a DataScienceCluster with the TrustyAI component enabled (enabled by default):

   ```yaml
   apiVersion: datasciencecluster.opendatahub.io/v1
   kind: DataScienceCluster
   metadata:
     name: default-dsc
   spec:
     components:
       trustyai:
         managementState: Managed
   ```

3. **Build and Push Your EvalHub Image**

   Build your custom EvalHub image and push it to a container registry:

   ```bash
   # Build the image
   podman build -t quay.io/<your-username>/eval-hub:latest .

   # Push to registry
   podman push quay.io/<your-username>/eval-hub:latest
   ```

4. **Update Manifests with Custom Image**

   In your fork of the TrustyAI operator, update the `params.env` file in your manifests to reference your custom EvalHub image:

   ```env
   evalHubImage=quay.io/<your-username>/eval-hub:latest
   ```

5. **Configure Custom Image Reference**

   You have two options to use your custom image:

   **Option A: Using devFlags**

   Update your DataScienceCluster to reference your custom manifests:

   ```yaml
   apiVersion: datasciencecluster.opendatahub.io/v1
   kind: DataScienceCluster
   metadata:
     name: default-dsc
   spec:
     components:
       trustyai:
         devFlags:
           manifests:
             - contextDir: config
               sourcePath: ""
               uri: "https://github.com/<your-org>/trustyai-service-operator/tarball/<your-branch>"
         managementState: Managed
   ```

   **Option B: Mount manifests directly**

   Update the manifest files with your custom image reference and mount them to the operator. See the [OpenDataHub Component Development Guide](https://github.com/opendatahub-io/opendatahub-operator/blob/main/hack/component-dev/README.md) for details on mounting manifests.

6. **Deploy an EvalHub Custom Resource**

   Create an EvalHub CR to deploy your instance:

   ```yaml
   apiVersion: trustyai.opendatahub.io/v1
   kind: EvalHub
   metadata:
     name: evalhub-instance
     namespace: <your-namespace>
   spec:
     database:
       type: postgresql
       secret: evalhub-db
     otel:
       exporterType: otlp-grpc
       exporterEndpoint: otel-collector.opentelemetry.svc:4317
       exporterInsecure: false
       samplingRatio: "1.0"
       enableTracing: true
       enableMetrics: true
       enableLogs: true
       tracerTimeout: "30s"
       tracerBatchInterval: "5s"
       metricExportInterval: "60s"
       serviceName: eval-hub
   ```

   When `spec.otel` is set, the [TrustyAI operator](https://github.com/trustyai-explainability/trustyai-service-operator) writes an `otel:` block into the EvalHub ConfigMap `config.yaml`. Field names use camelCase in the CR and map to eval-hub `otel.*` keys (see [OTEL.md](OTEL.md#openshift--trustyai-operator)).

   To export adapter container logs at job completion, `enable_logs` must be true (`enableLogs: true` above). Eval-hub also supports `otel.enable_job_container_logs` (see [`config/config.yaml`](config/config.yaml)); it has no effect unless `enable_logs` is enabled. That flag is not yet exposed on `spec.otel`—set it in the operator-generated `config.yaml` if needed until the CRD adds it.

### Additional Resources

For more detailed information on deployment and development workflows:

- [TrustyAI Service Operator](https://github.com/trustyai-explainability/trustyai-service-operator)
- [OpenDataHub Component Development Guide](https://github.com/opendatahub-io/opendatahub-operator/blob/main/hack/component-dev/README.md)
- [OpenDataHub Documentation](https://opendatahub.io/)

## Pull Request Process

### Before Submitting

1. **Rebase on Main**: Ensure your branch is up-to-date

   ```bash
   git checkout main
   git pull origin main
   git checkout your-branch
   git rebase main
   ```

2. **Run Full Test Suite**

   ```bash
   make clean test-all
   pre-commit run --all-files
   ```

3. **Update Documentation**: Include relevant documentation updates

### PR Template

When creating a pull request, include the `Assisted-by` line generated by `make -s assisted-by-trailer`:

```markdown
**What and why**

- Brief summary of changes
- Link to related issue(s)

Closes #

Assisted-by: <full model name> (<harness>)

**Type**

- [ ] feat
- [ ] fix
- [ ] docs
- [ ] refactor / chore
- [ ] test / ci

**Testing**

- [ ] Tests added or updated
- [ ] Tested manually

**Breaking changes**

If yes, describe migration path. Otherwise delete this section.
```

### Review Process

Reviewers follow the same three steps: opt the PR into review, work through the
checklist, then record a clear verdict.

#### 1. Start the review

1. **Automated Checks**: CI must pass (format check, `go vet`, tests with coverage, API doc generation). For `python-server/`, pre-commit may run mypy when Python files change; Go types are checked by the compiler during build and tests
2. **Apply the `ready-for-review` label** when the PR is ready for human review. This opts the PR into CodeRabbit (#879) and can also start a Fullsend review on a same-repository PR. If Fullsend has already reviewed the current commit, apply `skip-review` first to avoid a duplicate run.
3. **Reviewer assignment**: Path-specific owners are defined in `.github/CODEOWNERS`; anything unowned falls back to `@eval-hub/maintainers`. GitHub requests the owning team automatically — update `CODEOWNERS` when ownership of a code area changes.
4. **Approval requirements**: the `main` ruleset enforces them, so the merge box is the source of truth — there is no separate approval workflow to interpret. A PR needs at least one approving review, and it must come from a code owner: `.github/CODEOWNERS` assigns every path to `@eval-hub/maintainers`, and GitHub counts only approvals from people with write access to the repository. Approvals are dismissed when a code-modifying commit is pushed, the most recent push must be approved, and every review thread must be resolved before merging. An author cannot approve their own pull request, and a maintainer can dismiss a review that no longer applies.
5. **Review requests are advisory**: GitHub does not block a merge because a requested reviewer has not responded, and a comment review is not an approval. Submit a review with "request changes" when you mean to block, and re-request the people you still need rather than waiting on a silent request.

**Fullsend reviews.** Fullsend automatically reviews eligible PRs when opened, updated or
marked ready. The `skip-review` label pauses new automatic Fullsend reviews only. It leaves
CodeRabbit, CI and required approvals in place. A maintainer can comment `/fs-review` even
while paused. Use that command for a fork PR where applying a label does not start a review,
or after Fullsend's fix agent pushes changes. Remove `skip-review` to resume on the next
eligible event. See [Fullsend configuration](./README.md#updating-fullsend-configuration).

Before merging, check unresolved threads against the latest commit. If bots report the
same issue, link the threads and resolve each after verifying the fix or documenting the
decision. A Fullsend rejection leaves the PR open. Maintainers decide whether to close or
merge it, subject to the approval requirements above.

#### 2. What reviewers check

Beyond "does it work", check the invariants CI cannot see:

- **Behaviour and tests**: the change does what the description claims, tests cover the new path and would fail without it, and no unrelated refactors are smuggled in.
- **Request identity and tenant scoping**: in cluster mode handlers trust the `X-Tenant` / `X-User` headers forwarded by kube-rbac-proxy, so new handlers, storage queries and job paths must scope by tenant and user, and `GET /api/v1/health` must stay unauthenticated (`AGENTS.md` → Request identity).
- **Generated files stay generated**: `docs/openapi*.yaml|json` and `docs/index*.html` come from `docs/src/openapi.yaml` — ask for `make documentation` rather than hand edits. A version bump touches exactly `VERSION`, `cmd/eval_hub/main.go`, both `BUILD_NUMBER` ARGs in `Containerfile`, and `docs/src/openapi.yaml` (`AGENTS.md` → Version Bumps).
- **Toolchain-pinned quality gates**: `make fmt lint` is the standard, because it uses the `go.mod` toolchain; a globally installed `golangci-lint` is not equivalent. `#nosec` and `//gosec:disable` annotations must never appear — CI rejects them (`AGENTS.md` → Code Quality). `make govulncheck` applies the dated `[[IgnoredVulns]]` waivers in `osv-scanner.toml` and fails once one expires, so a waiver is not a way to hide a reachable finding (`AGENTS.md` → Vulnerability waivers).
- **Catalogs**: provider and collection YAML changes are validated with `make validate-configs`.
- **Tests actually exercised**: default `make test-fvt` excludes `@local_runtime`, `@cluster`, `@mlflow` and `@benchmark_providers` via `FVT_TAGS`, so a green CI run does not prove those paths. For runtime, job-execution or MLflow changes, ask for the tagged run; for changes on benchmark-provider paths (provider catalog entries, benchmark fixtures, `evaluation_jobs_for_benchmark_providers.feature`), ask for an explicit `@benchmark_providers` run (those scenarios also carry `@cluster`, so it needs a cluster; see `tests/features/README.md`).
- **Commit hygiene**: Conventional Commit subject (commitlint enforces it), exactly one `Assisted-by` trailer naming the model and the harness, DCO sign-off from `git commit -s`, and a rebased branch rather than a merge-heavy history.
- **Documentation**: user-visible behaviour changes update `README.md`, `docs/` or `MCP.md`; maintainer skills stay in the external `eval-hub-skills` repository, never under `.claude/skills/`.

Pull the branch and run the suites yourself when the change is risky:

```bash
gh pr checkout <number>
make clean test-all          # unit tests, FVT, and FVT against a started server
pre-commit run --all-files
```

#### 3. Record a verdict

- **Blocking vs non-blocking**: mark style preferences as "nit, non-blocking" so a PR does not stall on taste. Reserve "request changes" for correctness, security, tenancy, data loss or missing tests.
- **Approve only what you verified**: state what you read or ran; an approval on an unreviewed diff is not a review.
- **Automated and AI review is advisory**: CodeRabbit and the `evalhub-bug-review` dev skill (`AGENTS.md` → Development Skills) produce findings, never approvals. Verify each finding against the current code before acting on it — it can be wrong or already fixed.
- **Keep the PR in scope**: unrelated improvements belong in a follow-up issue; say so instead of expanding the review.
- **Re-requesting**: when you ask for changes, state the condition that clears it, and re-review after the author pushes rather than leaving an approval standing on older commits.

## Issue Reporting

We use a structured labeling system with `kind/*` prefixes to categorize issues.

### Bug Reports

When reporting bugs, include:

```markdown
**Description**: Clear description of the issue

**To Reproduce**: Steps to reproduce the behavior
1. Go to '...'
2. Click on '....'
3. See error

**Expected Behavior**: What you expected to happen

**Environment**:
- OS: [e.g. Ubuntu 22.04]
- Go Version: [e.g. 1.27.0]
- eval-hub Version: [e.g. 0.1.1]
- Kubernetes Version: [e.g. 1.28]

**Additional Context**: Any additional information
```

### Feature Requests

For feature requests, include:

```markdown
**Problem Statement**: What problem does this solve?

**Proposed Solution**: Describe your proposed solution

**Alternatives**: Any alternative solutions considered

**Use Case**: Real-world scenario where this would be useful

**Implementation Notes**: Technical considerations or constraints
```

## Documentation

### Types of Documentation

1. **API Documentation**: OpenAPI specs and endpoint documentation
2. **User Guides**: How-to guides for common tasks
3. **Developer Docs**: Architecture and implementation details
4. **Deployment Guides**: Kubernetes/OpenShift deployment instructions

### Documentation Standards

- **Clarity**: Write for your intended audience
- **Examples**: Include practical examples
- **Accuracy**: Keep documentation in sync with code
- **Structure**: Use consistent formatting and organization

### Building Documentation

```bash
# The OpenAPI spec source of truth is docs/src/openapi.yaml
# After editing files under docs/src, regenerate public docs (same as CI):
npm ci
make documentation

# Or only regenerate bundled OpenAPI/HTML without the full documentation target:
make generate-public-docs

# View the API docs:
# - Running server: http://localhost:8080/docs
# - OpenAPI spec: http://localhost:8080/openapi.yaml
# - Published: https://eval-hub.github.io/eval-hub/
```

## Community

### Communication Channels

- **Issues**: GitHub Issues for bug reports and feature requests
- **Discussions**: GitHub Discussions for general questions
- **Pull Requests**: GitHub PRs for code contributions

### Getting Help

1. **Check Existing Issues**: Search for similar problems
2. **Read Documentation**: Review README and API docs
3. **Ask Questions**: Create a GitHub Discussion
4. **Join Community**: Engage with other contributors

### Recognition

Contributors are recognized in:

- **Release Notes**: Major contributions highlighted
- **Contributors**: GitHub automatically tracks contributors
- **Acknowledgments**: Special recognition for significant contributions

## License

By contributing to Eval Hub, you agree that your contributions will be licensed under the Apache License 2.0.

---

Thank you for contributing to Eval Hub! Your efforts help improve ML evaluation capabilities for the entire community.
