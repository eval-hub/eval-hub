.PHONY: help autoupdate-precommit pre-commit clean build build-coverage build-service build-init build-sidecar build-mcp build-generation-worker build-all-platforms cross-compile-mcp build-all-platforms-mcp cross-compile-sidecar build-all-platforms-sidecar start-service stop-service start-sidecar stop-sidecar lint golangci-lint validate-configs test test-e2e test-fuzz test-fvt-server test-fvt-server-local test-fvt-server-local-mlflow test-all test-coverage test-fvt-coverage test-fvt-server-coverage test-all-coverage test-race test-fvt-race test-all-race install-deps update-deps get-deps fmt vet generate-public-docs verify-api-docs generate-ignore-file documentation check-unused-components docker-image-local docker-mcp-version test-mcp-build-all test-mcp-binary-info test-mcp-binary-naming test-mcp-version test-mcp-no-runtime-deps test-mcp-container-build test-mcp-container-http test-mcp-checksums test-mcp-formula-syntax test-mcp-native-smoke test-mcp-brew-install test-mcp-brew-test test-mcp-brew-uninstall test-mcp-cross-platform test-mcp-fvt test-mcp-e2e test-mcp test-mcp-vscode test-help clean-mcp-wheels build-mcp-wheel build-all-mcp-wheels show-local-api-docs doc-build clean-container-storage clean-container-storage-help
.PHONY: help autoupdate-precommit pre-commit clean build build-coverage build-service build-init build-sidecar build-mcp build-all-platforms cross-compile-mcp build-all-platforms-mcp cross-compile-sidecar build-all-platforms-sidecar start-service stop-service start-sidecar stop-sidecar lint golangci-lint govulncheck validate-configs test test-fuzz test-fvt-server test-fvt-server-local test-fvt-server-local-mlflow test-all test-coverage test-fvt-coverage test-fvt-server-coverage test-all-coverage test-race test-fvt-race test-all-race install-deps update-deps get-deps fmt vet generate-public-docs verify-api-docs generate-ignore-file documentation check-unused-components docker-image-local docker-mcp-version test-mcp-build-all test-mcp-binary-info test-mcp-binary-naming test-mcp-version test-mcp-no-runtime-deps test-mcp-container-build test-mcp-container-http test-mcp-checksums test-mcp-formula-syntax test-mcp-native-smoke test-mcp-brew-install test-mcp-brew-test test-mcp-brew-uninstall test-mcp-cross-platform test-mcp-fvt test-mcp-e2e test-mcp test-mcp-vscode test-help clean-mcp-wheels build-mcp-wheel build-all-mcp-wheels show-local-api-docs doc-build clean-container-storage clean-container-storage-help

GOPATH := $(shell go env GOPATH)
# Honour a configured GOBIN, falling back to GOPATH/bin when it is unset, so
# installs and lookups below always agree on where `go install` puts binaries.
GOBIN := $(or $(shell go env GOBIN),$(GOPATH)/bin)

# Toolchain used for static analysis: vet, golangci-lint, govulncheck.
# Derived from go.mod so every contributor and CI type-check against the same
# standard library, whatever Go version is installed locally. This matters
# because golangci-lint's bundled export-data importer only understands standard
# library data up to the Go release it shipped with; linting with a newer local
# Go fails with:
#   cannot decode "internal/goarch", export data version N is greater than
#   maximum supported version M
# Do not hardcode a Go version here; go.mod is the source of truth (see
# AGENTS.md -> Go Version and Code Quality).
GO_VERSION := $(shell awk '/^go /{print $$2}' go.mod)
GO_TOOLCHAIN := go$(GO_VERSION)

# Variables
BINARY_NAME = eval-hub
CMD_PATH = ./cmd/eval_hub
INIT_BINARY_NAME = eval-runtime-init
INIT_CMD_PATH = ./cmd/eval_runtime_init
SIDECAR_BINARY_NAME = eval-runtime-sidecar
SIDECAR_CMD_PATH = ./cmd/eval_runtime_sidecar
MCP_BINARY_NAME = evalhub-mcp
MCP_CMD_PATH = ./cmd/evalhub_mcp
GENERATION_WORKER_BINARY_NAME = eval-generation-worker
GENERATION_WORKER_CMD_PATH = ./cmd/eval_generation_worker
BIN_DIR = bin
PORT ?= 8080

# Default target
.DEFAULT_GOAL := help

# Auto-detect platform for cross-compilation and wheel building
# Uses Go's native platform detection - override by setting CROSS_GOOS/CROSS_GOARCH env vars if needed.
CROSS_GOOS ?= $(shell go env GOOS)
CROSS_GOARCH ?= $(shell go env GOARCH)

DATE ?= $(shell date +%FT%T%z)
GIT_HASH ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")

help: ## Display this help message
	@echo "Available targets:"
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2}'

# Print the Assisted-by trailer for the current AI session (see AGENTS.md). The
# model is read from the harness that runs the change, so an agent does not have
# to guess its own deployment name or ask the author.
.PHONY: assisted-by-trailer
assisted-by-trailer: ## Print the Assisted-by trailer for the current AI session
	@bash scripts/assisted-by-trailer.sh

# Development skills (evalhub-bug-review, fix-fvt-test, golang-toolchain-update,
# release-notes) are maintained in https://github.com/eval-hub/eval-hub-skills so
# they can be shared by every eval-hub repository. This clones that repository
# into a cache directory and symlinks the skills into ~/.agents/skills, where
# agent harnesses load them by name. See AGENTS.md -> Development Skills.
#
# Overrides:
#   DEV_SKILLS_REF        branch, tag, or commit to check out (default: main)
#   DEV_SKILLS_CLONE_DIR  shallow clone location (default: ~/.cache/eval-hub-skills);
#                         uninstall-dev-skills only removes links pointing into it
#   DEV_SKILLS_TARGET_DIR harness skills directory to link into (default:
#                         ~/.agents/skills, the cross-harness user skills
#                         directory read by Cursor and Codex CLI). Claude Code
#                         reads ~/.claude/skills instead, so install for it with:
#                           make install-dev-skills DEV_SKILLS_TARGET_DIR=~/.claude/skills
#   DEV_SKILLS_FORCE      set to true to pass --force, replacing pre-existing
#                         skill entries and discarding uncommitted changes in the
#                         cached clone (the script refuses to throw local work
#                         away otherwise)
DEV_SKILLS_REF ?=
DEV_SKILLS_CLONE_DIR ?=
DEV_SKILLS_TARGET_DIR ?= ~/.agents/skills
DEV_SKILLS_FORCE ?=

.PHONY: install-dev-skills uninstall-dev-skills
install-dev-skills: ## Install dev skills from eval-hub/eval-hub-skills (into ~/.agents/skills; Claude Code: DEV_SKILLS_TARGET_DIR=~/.claude/skills)
	@bash scripts/install-dev-skills.sh $(if $(filter true,$(DEV_SKILLS_FORCE)),--force,) $(if $(DEV_SKILLS_REF),--ref "$(DEV_SKILLS_REF)",) $(if $(DEV_SKILLS_CLONE_DIR),--dir "$(DEV_SKILLS_CLONE_DIR)",) $(if $(DEV_SKILLS_TARGET_DIR),--target "$(DEV_SKILLS_TARGET_DIR)",)

uninstall-dev-skills: ## Remove the dev skill symlinks installed by install-dev-skills (honours DEV_SKILLS_TARGET_DIR and DEV_SKILLS_CLONE_DIR)
	@bash scripts/install-dev-skills.sh --uninstall $(if $(DEV_SKILLS_CLONE_DIR),--dir "$(DEV_SKILLS_CLONE_DIR)",) $(if $(DEV_SKILLS_TARGET_DIR),--target "$(DEV_SKILLS_TARGET_DIR)",)


KIND_CLUSTER_NAME ?= evalhub-dev
IMAGE_TAG ?= kind-$(KIND_CLUSTER_NAME)
SKIP_BUILD ?= false
AIRGAP ?= false
# Keep the default lightweight for local deployments. Use ADAPTERS=all when
# you explicitly want the full curated-adapter image set.
ADAPTERS ?= followbench
# Supply a prebuilt image for a selected adapter instead of building it from
# source, for example
#   make dev-deploy ADAPTERS=inspect \
#     ADAPTER_IMAGES='inspect=quay.io/evalhub/community-inspect@sha256:...'
# The image is pulled into the container runtime (unless SKIP_BUILD=true, which
# requires it locally) and re-tagged into the kind-local registry, so provider
# ConfigMaps, the recorded manifest, and the e2e image checks are unchanged. An
# adapter supplied this way needs no source checkout.
#
# ADAPTERS alone decides what dev-deploy builds and publishes. An adapter is
# built natively from source only while it stays in ADAPTERS and is left out of
# ADAPTER_IMAGES, so keep it selected and omit it from ADAPTER_IMAGES rather than
# dropping it from ADAPTERS: an adapter that is not selected is neither built nor
# published, and its provider keeps the operator-packaged image.
ADAPTER_IMAGES ?=
# Platform to pull ADAPTER_IMAGES for, for example linux/amd64. The curated
# community images are published for linux/amd64 only, so an arm64 machine needs
#   make dev-deploy ADAPTERS=all ADAPTER_IMAGES="$(make adapter-images)" \
#     ADAPTER_IMAGES_PLATFORM=linux/amd64
# with qemu-user-static in the podman machine; the adapter Pods then run under
# emulation and are much slower. It applies only to adapters in ADAPTER_IMAGES,
# and without it a prebuilt image must match the node platform (the host's).
ADAPTER_IMAGES_PLATFORM ?=
EVALHUB_HOST_PORT ?= 18443
EVALHUB_NODE_PORT ?= 30443
EVALHUB_HOST_BIND_ADDRESS ?= 127.0.0.1
DEMO_SOURCE_COLLECTION_ID ?= instruction-output-v1
DEMO_JOB_TIMEOUT_SECONDS ?= 900
EVALHUB_API_BASE_URL ?=
EVALHUB_KUBECONFIG_FILE ?=
# The dev targets (dev-deploy, and test-benchmarks-kind which depends on it)
# build images from sibling source checkouts. Each repository is located as a
# sibling of this eval-hub checkout first, then as <parent>/<repo> under each
# colon-separated DEV_REPO_PARENT_PATHS entry (default: ~/code):
#
#   trustyai-service-operator  requires Dockerfile                         always required
#   eval-hub-contrib           requires the Containerfile for each selected adapter:
#                              inspect, followbench, lighteval, ruler, or ifbench
#   lm-evaluation-harness      requires Dockerfile.lmes-job                ADAPTERS includes lm-evaluation-harness
#
# ADAPTERS=all builds all six curated adapter images. The default builds only
# FollowBench. Narrow ADAPTERS (comma-separated) to build the adapters you need.
# ADAPTER_IMAGES supplies a prebuilt image for a selected adapter, which then
# needs no source checkout; an adapter that is selected but not overridden keeps
# the requirement listed above, because keeping it in ADAPTERS and out of
# ADAPTER_IMAGES is the native source build. An adapter absent from ADAPTERS is
# neither built nor published by dev-deploy, and its provider keeps the
# operator-packaged image.
# Nothing is cloned automatically; the
# lm-evaluation-harness checkout is the fork at
# https://github.com/opendatahub-io/lm-evaluation-harness.git, checked out on
# its incubation (or stable) branch — the default main branch does not contain
# the required Dockerfile.lmes-job.
DEV_REPO_PARENT_PATHS ?= $(HOME)/code
CONTAINER_RUNTIME ?=

.PHONY: dev-deploy dev-deploy-help dev-clean dev-clean-help dev-demo dev-demo-help
dev-deploy: ## Build and deploy the local EvalHub stack to podman/Docker-backed kind (optional air-gap mode)
	@KIND_CLUSTER_NAME="$(KIND_CLUSTER_NAME)" IMAGE_TAG="$(IMAGE_TAG)" \
		SKIP_BUILD="$(SKIP_BUILD)" AIRGAP="$(AIRGAP)" ADAPTERS="$(ADAPTERS)" \
		ADAPTER_IMAGES="$(ADAPTER_IMAGES)" \
		ADAPTER_IMAGES_PLATFORM="$(ADAPTER_IMAGES_PLATFORM)" \
		CONTAINER_RUNTIME="$(CONTAINER_RUNTIME)" \
		EVALHUB_HOST_PORT="$(EVALHUB_HOST_PORT)" EVALHUB_NODE_PORT="$(EVALHUB_NODE_PORT)" \
		EVALHUB_HOST_BIND_ADDRESS="$(EVALHUB_HOST_BIND_ADDRESS)" \
		DEV_REPO_PARENT_PATHS="$(DEV_REPO_PARENT_PATHS)" bash scripts/dev-deploy.sh

dev-deploy-help: ## Show dev-deploy inputs and usage
	@bash scripts/dev-deploy.sh --help

# Echo the ADAPTER_IMAGES value for the selected adapters, using the image
# reference each provider declares in config/providers (for the curated set:
# quay.io/evalhub/community-<adapter>:latest, and the pinned
# quay.io/opendatahub/ta-lmes-job tag for lm-evaluation-harness). Substitute the
# output directly:
#
#   make dev-deploy ADAPTERS=all ADAPTER_IMAGES="$(make adapter-images)"
#   make test-benchmarks-kind ADAPTER_IMAGES="$(make adapter-images)"
#
# The tags are copied as declared, so `latest` stays a floating tag in the
# output. dev-deploy pulls a supplied image only when the container runtime does
# not already have that reference, so a cached tag — `latest` included — is
# reused as-is instead of being refreshed from the registry. No network access,
# container runtime, or cluster is needed. ADAPTERS behaves as it does for
# dev-deploy, but this target defaults to the whole curated set: naming one
# adapter is the exception here.
ADAPTER_IMAGES_SELECTION ?= $(if $(filter command line environment,$(origin ADAPTERS)),$(ADAPTERS),all)

.PHONY: adapter-images adapter-images-help
adapter-images: ## Echo ADAPTER_IMAGES from the image references the provider configs declare
	@ADAPTERS="$(ADAPTER_IMAGES_SELECTION)" bash scripts/adapter-images.sh

adapter-images-help: ## Show the adapter-images inputs and usage
	@bash scripts/adapter-images.sh --help

# Build the curated adapter images for this machine's own architecture and push
# them to a registry the caller owns. The published community images are
# linux/amd64 only, so on an Apple silicon machine dev-deploy can only run them
# under qemu-user-static: slow, and fatal for the Inspect and LM Evaluation
# Harness images, which abort their Python subprocesses with
# "qemu: uncaught target signal 11 (Segmentation fault)". Pushing arm64 builds
# instead lets the kind nodes run the adapters natively:
#
#   podman login quay.io
#   make adapter-images-push ADAPTER_IMAGE_REGISTRY=quay.io/<your-user>
#
# The target prints the ADAPTER_IMAGES value for the images it pushed; pass that
# (not the printed references of a published registry) to a deployment or a
# benchmark sweep:
#
#   make test-benchmarks-kind ADAPTERS=all \
#     ADAPTER_IMAGES='inspect=quay.io/<your-user>/community-inspect:latest,...'
#
# SKIP_BUILD=true also reuses the EvalHub and operator images, so add it only to
# a run whose core images a previous dev-deploy already built.
#
# ADAPTER_IMAGE_REGISTRY defaults to quay.io/<the account the container runtime
# is logged in to>, and ADAPTER_IMAGE_TAG to latest; pin the tag for a run you
# need to reproduce. The build uses the architecture the runtime reports, so a
# `podman machine --arch amd64` VM still builds amd64. Reusing a tag leaves the
# kind nodes and the runtime with the image they cached, which dev-deploy does
# not refresh — push a new tag rather than re-push latest.
ADAPTER_IMAGE_REGISTRY ?=
ADAPTER_IMAGE_TAG ?= latest

.PHONY: adapter-images-push adapter-images-push-help
adapter-images-push: ## Build the adapter images for this machine's architecture and push them to ADAPTER_IMAGE_REGISTRY
	@ADAPTERS="$(ADAPTER_IMAGES_SELECTION)" \
		ADAPTER_IMAGE_REGISTRY="$(ADAPTER_IMAGE_REGISTRY)" \
		ADAPTER_IMAGE_TAG="$(ADAPTER_IMAGE_TAG)" \
		CONTAINER_RUNTIME="$(CONTAINER_RUNTIME)" \
		DEV_REPO_PARENT_PATHS="$(DEV_REPO_PARENT_PATHS)" \
		bash scripts/build-adapter-images.sh

adapter-images-push-help: ## Show the adapter-images-push inputs and usage
	@bash scripts/build-adapter-images.sh --help


DELETE_CLUSTER ?= false

dev-clean: ## Remove the local EvalHub deployment; optionally delete its kind cluster
	@KIND_CLUSTER_NAME="$(KIND_CLUSTER_NAME)" IMAGE_TAG="$(IMAGE_TAG)" DELETE_CLUSTER="$(DELETE_CLUSTER)" \
		CONTAINER_RUNTIME="$(CONTAINER_RUNTIME)" bash scripts/dev-clean.sh

dev-clean-help: ## Show dev-clean inputs and usage
	@bash scripts/dev-clean.sh --help

# Repeated dev-deploy/test-benchmarks-kind runs accumulate image layers, build
# containers, and volumes until an image build fails with "no space left on
# device". ALL=true also removes unused images (cached base images and previous
# dev tags), VOLUMES=true also removes unused volumes, and DRY_RUN=true only
# prints the commands. Images and volumes used by running containers (kind node,
# local registry) are never removed; use `make dev-clean DELETE_CLUSTER=true` to
# release those.
ALL ?= false
VOLUMES ?= false
DRY_RUN ?= false
MIN_FREE_GB ?= 15

clean-container-storage: ## Reclaim unused podman/Docker images, build containers, and volumes from dev builds
	@CONTAINER_RUNTIME="$(CONTAINER_RUNTIME)" KIND_CLUSTER_NAME="$(KIND_CLUSTER_NAME)" \
		ALL="$(ALL)" VOLUMES="$(VOLUMES)" DRY_RUN="$(DRY_RUN)" \
		MIN_FREE_GB="$(MIN_FREE_GB)" bash scripts/clean-container-storage.sh

clean-container-storage-help: ## Show clean-container-storage inputs and usage
	@bash scripts/clean-container-storage.sh --help

dev-demo: ## List collections, clone one, and run a mock-backed evaluation on kind
	@KIND_CLUSTER_NAME="$(KIND_CLUSTER_NAME)" EVALHUB_HOST_PORT="$(EVALHUB_HOST_PORT)" \
		DEMO_SOURCE_COLLECTION_ID="$(DEMO_SOURCE_COLLECTION_ID)" \
		DEMO_JOB_TIMEOUT_SECONDS="$(DEMO_JOB_TIMEOUT_SECONDS)" \
		CONTAINER_RUNTIME="$(CONTAINER_RUNTIME)" \
		EVALHUB_API_BASE_URL="$(EVALHUB_API_BASE_URL)" \
		EVALHUB_KUBECONFIG_FILE="$(EVALHUB_KUBECONFIG_FILE)" \
		bash scripts/dev-demo.sh

dev-demo-help: ## Show dev-demo inputs and usage
	@bash scripts/dev-demo.sh --help

PRE_COMMIT ?= .git/hooks/pre-commit

${PRE_COMMIT}: .pre-commit-config.yaml
	pre-commit install

autoupdate-precommit:
	pre-commit autoupdate

pre-commit: autoupdate-precommit ${PRE_COMMIT}

CLEAN_OPTS ?= -r -cache -testcache # -x

clean: ## Remove build artifacts
	@echo "Cleaning..."
	@rm -rf $(BIN_DIR)
	@rm -f $(BINARY_NAME)
	@go clean ${CLEAN_OPTS}
	@rm -f ${GOBIN}/go-cover-treemap && true
	@echo "Clean complete"

$(BIN_DIR):
	@mkdir -p $(BIN_DIR)

BUILD_PACKAGE ?= main
FULL_BUILD_NUMBER ?= $(shell cat VERSION)
LDFLAGS_X = -X "${BUILD_PACKAGE}.Build=${FULL_BUILD_NUMBER}" -X "${BUILD_PACKAGE}.BuildDate=$(DATE)" -X "${BUILD_PACKAGE}.GitHash=${GIT_HASH}"
LDFLAGS = -buildmode=exe ${LDFLAGS_X}

build-service: $(BIN_DIR) ## Build the service binary
	@echo "Building $(BINARY_NAME) with ${LDFLAGS}"
	@go build -race -ldflags "${LDFLAGS}" -o $(BIN_DIR)/$(BINARY_NAME) $(CMD_PATH)
	@echo "Build complete: $(BIN_DIR)/$(BINARY_NAME)"

build-init: $(BIN_DIR) ## Build the eval-runtime-init binary only
	@echo "Building $(INIT_BINARY_NAME) with ${LDFLAGS}"
	@go build -race -ldflags "${LDFLAGS}" -o $(BIN_DIR)/$(INIT_BINARY_NAME) $(INIT_CMD_PATH)
	@echo "Build complete: $(BIN_DIR)/$(INIT_BINARY_NAME)"

build-generation-worker: $(BIN_DIR) ## Build the collection-generation worker binary
	@echo "Building $(GENERATION_WORKER_BINARY_NAME) with ${LDFLAGS}"
	@go build -race -ldflags "${LDFLAGS}" -o $(BIN_DIR)/$(GENERATION_WORKER_BINARY_NAME) $(GENERATION_WORKER_CMD_PATH)
	@echo "Build complete: $(BIN_DIR)/$(GENERATION_WORKER_BINARY_NAME)"

build: build-service build-init build-sidecar build-mcp build-generation-worker ## Build the binaries

build-coverage: $(BIN_DIR) ## Build the binaries with coverage
	@echo "Building $(BINARY_NAME)-cov with $(RACE_FLAGS) -cover -covermode=atomic -ldflags ${LDFLAGS} "
	@go build $(RACE_FLAGS) -cover -covermode=atomic -coverpkg=./... -ldflags "${LDFLAGS}" -o $(BIN_DIR)/$(BINARY_NAME)-cov $(CMD_PATH)
	@echo "Build complete: $(BIN_DIR)/$(BINARY_NAME)-cov"
	@echo "Building $(INIT_BINARY_NAME)-cov with -cover -covermode=atomic -ldflags ${LDFLAGS} "
	@go build -cover -covermode=atomic -coverpkg=./... -ldflags "${LDFLAGS}" -o $(BIN_DIR)/$(INIT_BINARY_NAME)-cov $(INIT_CMD_PATH)
	@echo "Build complete: $(BIN_DIR)/$(INIT_BINARY_NAME)-cov"
	@echo "Building $(SIDECAR_BINARY_NAME)-cov with -cover -covermode=atomic -ldflags ${LDFLAGS} "
	@go build -cover -covermode=atomic -coverpkg=./... -ldflags "${LDFLAGS}" -o $(BIN_DIR)/$(SIDECAR_BINARY_NAME)-cov $(SIDECAR_CMD_PATH)
	@echo "Build complete: $(BIN_DIR)/$(SIDECAR_BINARY_NAME)-cov"

SERVER_PID_FILE ?= $(BIN_DIR)/pid

${SERVER_PID_FILE}:
	rm -f "${SERVER_PID_FILE}" && true

SERVICE_LOG ?= $(BIN_DIR)/service.log

start-service: test-setup ${SERVER_PID_FILE} build-service ## Run the application in background
	@echo "Running $(BINARY_NAME) on port $(PORT)..."
	@if [ -f $(VENV_DIR)/bin/activate ]; then . $(VENV_DIR)/bin/activate; else . $(VENV_DIR)/Scripts/activate; fi && ./scripts/start_server.sh "${SERVER_PID_FILE}" "${BIN_DIR}/$(BINARY_NAME)" "${SERVICE_LOG}" ${PORT} ""

start-service-coverage: test-setup ${SERVER_PID_FILE} build-coverage ## Run the application in background
	@echo "Running $(BINARY_NAME)-cov on port $(PORT)..."
	@if [ -f $(VENV_DIR)/bin/activate ]; then . $(VENV_DIR)/bin/activate; else . $(VENV_DIR)/Scripts/activate; fi && ./scripts/start_server.sh "${SERVER_PID_FILE}" "${BIN_DIR}/$(BINARY_NAME)-cov" "${SERVICE_LOG}" ${PORT} "${BIN_DIR}"

stop-service:
	-./scripts/stop_server.sh "${SERVER_PID_FILE}"
	! grep -i -F panic "${SERVICE_LOG}"

.PHONY: start-oci-registry stop-oci-registry
start-oci-registry: ## Start an anonymous OCI registry at http://localhost:5001
	$(DOCKER) run -d -p 5001:5000 --name eval-hub-oci-registry docker.io/library/registry:2

stop-oci-registry: ## Stop and remove the local OCI registry
	$(DOCKER) stop eval-hub-oci-registry
	$(DOCKER) rm eval-hub-oci-registry

# Sidecar (eval-runtime-sidecar) starter/stopper
SIDECAR_PID_FILE ?= $(BIN_DIR)/sidecar.pid
SIDECAR_LOG ?= $(BIN_DIR)/sidecar.log
# Sidecar config JSON (port is derived from base_url in the file)
SIDECAR_CONFIG_FILE ?= config/sidecar_runtime_local.json

build-sidecar: $(BIN_DIR) ## Build only the sidecar binary
	@echo "Building $(SIDECAR_BINARY_NAME) with ${LDFLAGS}"
	@go build -race -ldflags "${LDFLAGS}" -o $(BIN_DIR)/$(SIDECAR_BINARY_NAME) $(SIDECAR_CMD_PATH)
	@echo "Build complete: $(BIN_DIR)/$(SIDECAR_BINARY_NAME)"

build-mcp: $(BIN_DIR) ## Build the evalhub-mcp MCP server binary
	@echo "Building $(MCP_BINARY_NAME) with ${LDFLAGS}"
	@go build -race -ldflags "${LDFLAGS}" -o $(BIN_DIR)/$(MCP_BINARY_NAME) $(MCP_CMD_PATH)
	@echo "Build complete: $(BIN_DIR)/$(MCP_BINARY_NAME)"

start-sidecar: build-sidecar ## Run the sidecar in background (config from $(SIDECAR_CONFIG_FILE))
	@rm -f "${SIDECAR_PID_FILE}" && true
	@echo "Running $(SIDECAR_BINARY_NAME) (config: $(SIDECAR_CONFIG_FILE))..."
	@./scripts/start_sidecar.sh "${SIDECAR_PID_FILE}" "${BIN_DIR}/$(SIDECAR_BINARY_NAME)" "${SIDECAR_LOG}" "$(SIDECAR_CONFIG_FILE)"

stop-sidecar: ## Stop the sidecar
	-./scripts/stop_server.sh "${SIDECAR_PID_FILE}"

MCP_PID_FILE  ?= $(BIN_DIR)/mcp.pid
MCP_LOG ?= $(BIN_DIR)/mcp.log
MCP_PORT ?= 3001
MCP_CONFIG_FILE ?= config/mcp_local.yaml

start-mcp: build-mcp ## Run the MCP server in background
	@echo "Running $(MCP_BINARY_NAME) on port $(MCP_PORT)..."
	@./scripts/start_mcp.sh "${MCP_PID_FILE}" "${BIN_DIR}/$(MCP_BINARY_NAME)" "${MCP_LOG}" "$(MCP_PORT)" "$(MCP_CONFIG_FILE)"

stop-mcp: ## Stop the MCP server
	-./scripts/stop_server.sh "${MCP_PID_FILE}"

# Use this to ignore any self-signed certificate errors
# NODE_TLS_REJECT_UNAUTHORIZED=0
start-inspector-mcp:
	npx @modelcontextprotocol/inspector

lint: vet golangci-lint ## Lint the code (go vet + golangci-lint)

# Pinned for the Go toolchain declared in go.mod, currently go 1.27.4: v2.15.0
# bundles golang.org/x/tools v0.52.0, which understands Go 1.27 export data
# (version 5). v2.12.2 and v2.13.x predate that support and fail under
# GOTOOLCHAIN=go1.27.4 with "cannot decode ... export data version 5 is greater
# than maximum supported version 4"; v2.14.0 is the oldest release that works, so
# this pin must not be downgraded below v2.14.0 while go.mod targets go 1.27.4.
# Keep in sync with .github/workflows/golangci-lint.yml (see AGENTS.md -> Code
# Quality): bump both when go.mod or this version changes.
GOLANGCI_LINT_VERSION ?= v2.15.0
# Tool binaries live under bin/tools, keyed on the tool version *and* the go.mod
# toolchain (the same pattern as GOTESTSUM below). An install into a shared
# GOPATH/bin would be overwritten by another checkout with a different go.mod
# while its stamp still claimed ownership, which is what produced
# "export data version ... greater than maximum supported version".
GOLANGCI_LINT := $(abspath $(BIN_DIR)/tools/golangci-lint-$(GOLANGCI_LINT_VERSION)-$(GO_TOOLCHAIN))/golangci-lint$(shell go env GOEXE)

golangci-lint: $(GOLANGCI_LINT) ## Run golangci-lint (uses .golangci.yml, go.mod toolchain)
	@echo "Running golangci-lint $(GOLANGCI_LINT_VERSION) with $(GO_TOOLCHAIN)..."
	@GOTOOLCHAIN=$(GO_TOOLCHAIN) '$(GOLANGCI_LINT)' run ./... || { \
		echo ""; \
		echo "golangci-lint failed."; \
		echo "If the error mentions 'export data version ... is greater than maximum supported"; \
		echo "version', the type checker is reading a standard library newer than the linter"; \
		echo "understands. Run lint through this target (it pins GOTOOLCHAIN to go.mod) rather"; \
		echo "than a globally installed golangci-lint, and bump GOLANGCI_LINT_VERSION together"; \
		echo "with .github/workflows/golangci-lint.yml when go.mod is bumped."; \
		exit 1; }
	@echo "golangci-lint complete"

$(GOLANGCI_LINT):
	@mkdir -p '$(dir $(GOLANGCI_LINT))'
	@echo "Installing golangci-lint $(GOLANGCI_LINT_VERSION) with $(GO_TOOLCHAIN) into $(dir $(GOLANGCI_LINT))..."
	GOBIN='$(dir $(GOLANGCI_LINT))' GOTOOLCHAIN=$(GO_TOOLCHAIN) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

# Pinned for the Go toolchain declared in go.mod, currently go 1.27.4: v1.9.0
# bundles golang.org/x/tools v0.52.0. v1.1.4 (x/tools v0.29.0) panics in the SSA
# builder with `panic: unexpected expr: *ast.KeyValueExpr` while analysing the
# linux-tagged standard-library sources under go1.27.4, so it fails on the Linux
# CI runner even though it can pass on macOS with the same binary. Like
# golangci-lint this tool parses the standard library, so the pin must move with
# go.mod (see AGENTS.md -> Code Quality).
GOVULNCHECK_VERSION ?= v1.9.0
# Checkout-local and keyed on version + toolchain for the same reason as the
# linter above: a toolchain bump installs a fresh binary instead of reusing one
# built for another Go version.
GOVULNCHECK := $(abspath $(BIN_DIR)/tools/govulncheck-$(GOVULNCHECK_VERSION)-$(GO_TOOLCHAIN))/govulncheck$(shell go env GOEXE)
# govulncheck cannot silence a finding (https://go.dev/issue/61211) and always
# exits 0 when a machine-readable format is requested, so the report is gated by
# scripts/check_govulncheck_waivers.py against the dated [[IgnoredVulns]] waivers
# in osv-scanner.toml (see AGENTS.md -> Vulnerability waivers).
GOVULNCHECK_REPORT ?= $(abspath $(BIN_DIR)/govulncheck.json)
GOVULNCHECK_WAIVERS ?= osv-scanner.toml

# The waiver gate imports tomllib, which entered the standard library in Python
# 3.11, and make test-scripts imports that gate, so both targets need at least
# $(PYTHON_MIN_VERSION). Targets that only shell out to scripts/grcat (make test,
# make install-deps) keep working with any Python 3.
PYTHON ?= python3
PYTHON_MIN_VERSION ?= 3.11

# $(call require-python,<target>) fails with an actionable message unless
# $(PYTHON) exists and is at least $(PYTHON_MIN_VERSION). Override PYTHON, for
# example `make govulncheck PYTHON=python3.12`, to use a newer interpreter that
# is not on PATH as python3.
define require-python
@command -v $(PYTHON) >/dev/null 2>&1 || { echo "Error: Python $(PYTHON_MIN_VERSION)+ is required for make $(1) (no $(PYTHON) on PATH). Install Python $(PYTHON_MIN_VERSION) or newer and retry."; exit 1; }
@$(PYTHON) -c 'import sys; sys.exit(0 if sys.version_info[:2] >= tuple(int(part) for part in "$(PYTHON_MIN_VERSION)".split(".")) else 1)' || { echo "Error: Python $(PYTHON_MIN_VERSION)+ is required for make $(1), but $(PYTHON) is $$($(PYTHON) --version 2>&1). Install Python $(PYTHON_MIN_VERSION) or newer and retry."; exit 1; }
endef

govulncheck: $(GOVULNCHECK) ## Run govulncheck (waived findings in osv-scanner.toml, dated)
	$(call require-python,govulncheck)
	@mkdir -p $(dir $(GOVULNCHECK_REPORT))
	@echo "Running govulncheck (json) with $(GO_TOOLCHAIN)..."
	@GOTOOLCHAIN=$(GO_TOOLCHAIN) '$(GOVULNCHECK)' -format=json ./... > '$(GOVULNCHECK_REPORT)'
	@$(PYTHON) scripts/check_govulncheck_waivers.py --report '$(GOVULNCHECK_REPORT)' --waivers '$(GOVULNCHECK_WAIVERS)'

$(GOVULNCHECK):
	@mkdir -p '$(dir $(GOVULNCHECK))'
	@echo "Installing govulncheck $(GOVULNCHECK_VERSION) with $(GO_TOOLCHAIN) into $(dir $(GOVULNCHECK))..."
	GOBIN='$(dir $(GOVULNCHECK))' GOTOOLCHAIN=$(GO_TOOLCHAIN) go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

validate-configs: ## Validate bundled provider and collection YAML (standalone CLI, not part of build)
	@go run ./cmd/validate_configs

fmt: ## Format the code with go fmt
	@echo "Formatting code with go fmt..."
	@go fmt ./...
	@echo "Format complete"

vet: ## Run go vet (go.mod toolchain)
	@echo "Running go vet with $(GO_TOOLCHAIN)..."
	@GOTOOLCHAIN=$(GO_TOOLCHAIN) go vet ./...
	@echo "Vet complete"

# Iterations (Nx) or duration for mutational fuzzing during make test / make test-fuzz.
# Prefer Nx so CI finishes deterministically; seed corpora also run under plain go test.
FUZZTIME ?= 10000x
# The MLflow integration tests in ./internal/eval_hub/mlflow install and start one
# tracking server per release in their version matrix (3.8.1 through the latest
# GitHub release, with and without workspaces), which cold-cache can take longer
# than a few minutes, so the unit-test budget is deliberately generous.
GO_TEST_TIMEOUT ?= 30m
# Race detector flag for tests and coverage builds. CI can override to disable
# race+coverage multiplicative overhead (e.g. RACE_FLAGS= for coverage-only jobs).
RACE_FLAGS ?= -race
# The full disconnected curated-collection suite stages four adapter bundles
# and submits benchmark jobs serially; allow enough time for all 23 smoke cases.
E2E_TEST_TIMEOUT ?= 480m
E2E_GENERATION_TIMEOUT ?= 30m
# Packages that define Fuzz* tests. Keep in sync when adding new fuzz targets.
FUZZ_PACKAGES ?= ./internal/eval_hub/runtimes/k8s ./pkg/ociclient ./pkg/mlflowclient ./pkg/api ./internal/eval_hub/handlers ./internal/eval_hub/storage/sql/shared ./internal/eval_hub/config ./internal/eval_runtime_sidecar/handlers ./internal/eval_runtime_sidecar/proxy ./internal/evalhub_mcp/server ./internal/safefile ./cmd/eval_runtime_init

test: ## Run unit tests (including fuzz seed corpora and a short fuzzing pass)
	@echo "Running unit tests..."
	@bash -c 'set -o pipefail; go test -timeout=$(GO_TEST_TIMEOUT) -v ./internal/... ./cmd/... ./pkg/... | ${PWD}/scripts/grcat ${PWD}/.conf.go-test'
	# An explicit test filter runs feature helper unit tests instead of the Godog suite.
	@bash -c 'set -o pipefail; go test -timeout=$(GO_TEST_TIMEOUT) -v ./tests/features/... ./tests/feasibility/... -run "^Test" | ${PWD}/scripts/grcat ${PWD}/.conf.go-test'
	@$(MAKE) test-fuzz
	@echo "Unit tests complete"

test-e2e: ## Auto-discover and run applicable end-to-end tests against the current Kubernetes context
	@go test -v -count=1 -timeout=$(E2E_TEST_TIMEOUT) ./tests/e2e/...

.PHONY: test-e2e-generation
test-e2e-generation: ## Run collection-generation tests against the deployed Kind profile
	@EVALHUB_GENERATION_E2E=true KIND_CLUSTER_NAME="$(KIND_CLUSTER_NAME)" \
		EVALHUB_KUBECONFIG_FILE="$(EVALHUB_KUBECONFIG_FILE)" \
		go test -v -count=1 -timeout=$(E2E_GENERATION_TIMEOUT) ./tests/e2e -run '^TestCollectionGenerationKind$$'
	@go test -v -count=1 ./internal/eval_hub/server ./internal/eval_hub/generation/worker ./internal/guardrails \
		-run '^Test(CollectionGenerationAdmissionAndRoutes|CollectionGenerationFailuresAndCleanupRetry|WorkerRunsGenerationThroughSidecar|NeMoDecisions)$$'

test-fuzz: ## Run mutational fuzzing briefly for each Fuzz* test
	@echo "Running fuzz tests (fuzztime=$(FUZZTIME))..."
	@failed=0; \
	for pkg in $(FUZZ_PACKAGES); do \
		list_output=$$(go test -timeout=$(GO_TEST_TIMEOUT) "$$pkg" -list='^Fuzz' 2>&1); \
		if [ $$? -ne 0 ]; then \
			echo "$$list_output"; \
			echo "failed to list fuzz tests in $$pkg"; \
			failed=1; \
			continue; \
		fi; \
		for fuzz in $$(echo "$$list_output" | grep '^Fuzz'); do \
			echo "Fuzzing $$pkg $$fuzz..."; \
			go test -timeout=$(GO_TEST_TIMEOUT) "$$pkg" -run='^$$' -fuzz="^$${fuzz}$$" -fuzztime=$(FUZZTIME) || failed=1; \
		done; \
	done; \
	if [ $$failed -ne 0 ]; then exit 1; fi
	@echo "Fuzz tests complete"
# Count code exercised across packages, such as handlers called by server tests.
test-coverage: $(BIN_DIR) ## Run unit tests with coverage
	@echo "Running unit tests with coverage..."
	@go test -timeout=$(GO_TEST_TIMEOUT) -v $(RACE_FLAGS) -coverprofile=$(BIN_DIR)/coverage.out -covermode=atomic \
		-coverpkg=./internal/...,./cmd/...,./pkg/... ./internal/... ./cmd/... ./pkg/...
	@go test -timeout=$(GO_TEST_TIMEOUT) -v -coverprofile=$(BIN_DIR)/coverage-init.out -covermode=atomic ./cmd/eval_runtime_init
	@go tool cover -html=$(BIN_DIR)/coverage.out -o $(BIN_DIR)/coverage.html
	@go tool cover -html=$(BIN_DIR)/coverage-init.out -o $(BIN_DIR)/coverage-init.html
	@echo "Coverage report generated: $(BIN_DIR)/coverage.html and $(BIN_DIR)/coverage-init.html"

# Fast race detection without coverage instrumentation (avoids race+cover multiplicative overhead).
test-race: ## Run unit tests with race detector but without coverage
	@echo "Running unit tests with race detector..."
	@bash -c 'set -o pipefail; go test -timeout=$(GO_TEST_TIMEOUT) -v $(RACE_FLAGS) ./internal/... ./cmd/... ./pkg/... | ${PWD}/scripts/grcat ${PWD}/.conf.go-test'
	@bash -c 'set -o pipefail; go test -timeout=$(GO_TEST_TIMEOUT) -v $(RACE_FLAGS) ./tests/features/... ./tests/feasibility/... -run "^Test" | ${PWD}/scripts/grcat ${PWD}/.conf.go-test'
	@echo "Race tests complete"

test-fvt-race: start-service ## Run FVT (API + MCP) with race detector but without coverage
	@echo "Running FVT with race detector (no coverage)..."
	@SERVER_URL="${SERVER_URL}" make test-fvt test-mcp-fvt; status=$$?; make stop-service; exit $$status

test-all-race: test-race test-fvt-race ## Run all race detector tests (unit + FVT, no coverage)

.PHONY: test-reference-agents
test-reference-agents: ## Run the reference agent benchmark tests (uv + pytest)
	@echo "Running reference agent benchmark tests..."
	@cd reference-agents && uv run --with pytest python -m pytest

test-all: test test-scripts test-reference-agents test-fvt test-fvt-server test-mcp-fvt ## Run all tests (unit + script regressions + reference agents + FVT)

test-help: ## Display Go test flags documentation
	@go help testflag

## ------------------------------------------------------------------------------------------------
## Script regression tests
## ------------------------------------------------------------------------------------------------

.PHONY: test-scripts
test-scripts: ## Run the Python regression tests for the development and MLflow scripts
	@echo "Running development script regression tests..."
	$(call require-python,test-scripts)
	@$(PYTHON) -m unittest discover -s scripts -v
	@$(PYTHON) -m unittest discover -s tests/mlflow/scripts -v
	@echo "Development script regression tests complete"

.PHONY: check-fixtures
check-fixtures: ## Run benchmark fixture and disconnected e2e checks in one compilation (faster than two separate go test invocations)
	@echo "Checking benchmark provider fixture counts and disconnected e2e unit tests..."
	@go test ./tests/features -run '^TestBenchmarkProviderFixtureCounts$$'
	@go test -timeout=$(GO_TEST_TIMEOUT) -v ./tests/e2e -run '^(TestCuratedBenchmarkMatrixComplete|TestCuratedBenchmarkMatrixMatchesRepositoryConfigs|TestCasesWithCatalogEntriesSeparatesMissingRows|TestRefreshDeploymentTestAPIClientRenewsToken|TestDiscoverDeploymentManifest|TestDeploymentManifestAdapterSelection|TestDeploymentManifestVerifiesProviderImage|TestSelectedAdapterProviderMappingsCoverSupportedAdapters|TestLightEvalStagerCanWriteItsRegistryAsset|TestIsTerminalEvaluationPod|TestFilterCuratedCasesForHFToken|TestHFStagerEnvUsesOptionalSecretReference|TestEvaluationJobStatusDetailsHandlesMissingStatus|TestDiscoverManagedDeploymentNamespaces|TestAdapterImageDetails|TestAdapterIDsForCasesCoversEverySelectedProvider|TestCuratedEvaluationBenchmarkDoesNotMutateCatalog)$$'
	@echo "Fixture checks complete"

SERVER_URL ?= http://localhost:8080

## ------------------------------------------------------------------------------------------------
## FVT tests (Functional Verification Tests) using godog
## ------------------------------------------------------------------------------------------------

FVT_TESTS ?= ./tests/features/...
FVT_OUTPUT ?= --godog.format=junit:${PWD}/$(BIN_DIR)/junit-fvt-report.xml,pretty
FVT_TAGS ?= --godog.tags=~@ignore && ~@mlflow && ~@cluster && ~@local_runtime && ~@benchmark_providers
FVT_CONCURRENCY ?= 1

.PHONY: test-benchmarks test-benchmarks-kind test-benchmarks-kind-latest test-benchmarks-kind-deploy test-benchmarks-kind-token-check generate-benchmark-configs
BENCHMARK_PARALLEL ?= 2
BENCHMARK_TIMEOUT ?= 30m
BENCHMARK_RUN ?= TestBenchmarkSmoke
BENCHMARK_JUNIT ?= $(BIN_DIR)/junit-benchmarks-report.xml
GOTESTSUM_VERSION ?= v1.13.0
GOTESTSUM := $(abspath $(BIN_DIR)/tools/gotestsum-$(GOTESTSUM_VERSION))/gotestsum

$(GOTESTSUM):
	@mkdir -p '$(dir $(GOTESTSUM))'
	GOBIN='$(dir $(GOTESTSUM))' go install gotest.tools/gotestsum@$(GOTESTSUM_VERSION)

# Ignore ambient experiments; an explicit command-line assignment still wins.
test-benchmarks: export MLFLOW_EXPERIMENT_NAME =
test-benchmarks: $(GOTESTSUM) ## Run live benchmark smoke tests (requires SERVER_URL, MODEL_NAME, MODEL_URL)
	@mkdir -p '$(dir $(BENCHMARK_JUNIT))'
	BENCHMARK_SMOKE=1 '$(GOTESTSUM)' --format standard-verbose --junitfile '$(BENCHMARK_JUNIT)' -- ./tests/benchmarks -run='$(BENCHMARK_RUN)' -count=1 -parallel=$(BENCHMARK_PARALLEL) -timeout=$(BENCHMARK_TIMEOUT) -v

# Benchmark smoke tests against the local dev-deploy kind cluster. The cluster
# API is reached through the loopback NodePort using a short-lived token minted
# for the local EvalHub service account, and evaluation jobs use the in-cluster
# mock target model.
#
# The default selection is the whole catalog the deployed EvalHub discovers, so
# a run exercises every benchmark of every configured provider. Every provider
# here runs against mock OpenAI-compatible endpoints, so benchmarks whose
# fixtures require a sandbox, external services, or a capable judge/auditor
# model report failures or prerequisite skips instead of being silently left out
# of the run. Narrow the selection with BENCHMARK_RUN (or KIND_BENCHMARK_RUN)
# when iterating, for example
#   KIND_BENCHMARK_RUN='TestBenchmarkSmoke/inspect/'
# for a single provider, or
#   KIND_BENCHMARK_RUN='TestBenchmarkSmoke/(followbench|lm_evaluation_harness|inspect)/'
# for the providers whose adapter images dev-deploy builds.
#
# A run builds every curated adapter image (ADAPTERS=all) unless ADAPTERS is
# set, so the catalogs it exercises come from this checkout instead of from
# operator-packaged images; SKIP_BUILD=true reuses images that are already
# built. garak and garak-kfp are not curated adapters, so they keep their
# operator-packaged image either way.
#
# ADAPTERS accepts the full curated list, or any comma-separated subset of it:
#
#   inspect  lm-evaluation-harness  lighteval  ruler  ifbench  followbench
#
# ADAPTER_IMAGES supplies a prebuilt image for a selected adapter instead of
# building it, as comma-separated adapter=image pairs. Every adapter named there
# must also be selected by ADAPTERS; the image is pulled into the container
# runtime (SKIP_BUILD=true requires it to be present instead) and re-tagged into
# the kind-local registry under the same localhost:<port>/evalhub/... path a
# built adapter gets, so provider ConfigMaps, the dev-deploy manifest, and the
# e2e image checks are unchanged. An adapter supplied prebuilt needs neither the
# eval-hub-contrib nor the lm-evaluation-harness checkout:
#
#   make test-benchmarks-kind ADAPTERS=all
#   make test-benchmarks-kind ADAPTER_IMAGES="$(make adapter-images)"
#   make test-benchmarks-kind ADAPTERS=all ADAPTER_IMAGES="$(make adapter-images)" \
#     ADAPTER_IMAGES_PLATFORM=linux/amd64
#   make test-benchmarks-kind ADAPTERS=inspect,lm-evaluation-harness \
#     ADAPTER_IMAGES='inspect=quay.io/evalhub/community-inspect@sha256:...'
#   make test-benchmarks-kind ADAPTERS=all \
#     ADAPTER_IMAGES='lighteval=quay.io/evalhub/community-lighteval@sha256:...,ruler=quay.io/evalhub/community-ruler@sha256:...'
#
# With ADAPTER_IMAGES empty every selected adapter is built from source. An
# adapter builds from source only while it stays in ADAPTERS and is omitted from
# ADAPTER_IMAGES; removing it from ADAPTERS instead builds and publishes nothing
# for it, so its provider keeps the operator-packaged image. The pairs cover the
# whole curated list, so any of inspect, lm-evaluation-harness, lighteval, ruler,
# ifbench, or followbench can be supplied prebuilt.
#
# A full run is large, so KIND_BENCHMARK_PARALLEL bounds how many evaluation
# jobs run at once and KIND_BENCHMARK_TIMEOUT bounds total wall time; lower the
# concurrency and raise the deadline on a small kind cluster. The token that
# authenticates the run is minted once and reused for every request, so
# KIND_BENCHMARK_TOKEN_DURATION follows the deadline (plus
# KIND_BENCHMARK_TOKEN_MARGIN) instead of expiring while the suite is running.
#
# The kind cluster also runs mock judge and target OpenAI-compatible endpoints.
# Judge and grader credentials/URLs are provisioned in the model auth Secret;
# fixtures use JUDGE_MODEL_NAME/JUDGE_BASE_URL for model selection. In addition,
# lm-evaluation-harness resolves its tokenizer from HuggingFace separately from
# the model endpoint, so the target supplies LM_EVAL_TOKENIZER for fixtures that
# do not pin one.
KIND_KUBECONFIG ?= $(if $(XDG_CONFIG_HOME),$(XDG_CONFIG_HOME),$(HOME)/.config)/evalhub/kubeconfigs/$(KIND_CLUSTER_NAME).yaml
KIND_BENCHMARK_RUN ?= $(BENCHMARK_RUN)
KIND_BENCHMARK_SERVER_URL ?= https://127.0.0.1:$(EVALHUB_HOST_PORT)
KIND_BENCHMARK_TENANT ?= system
KIND_BENCHMARK_MODEL_NAME ?= kind-target-model
KIND_BENCHMARK_MODEL_URL ?= http://evalhub-kind-mock-target.system.svc.cluster.local:8000/v1
KIND_BENCHMARK_MODEL_SECRET ?= evalhub-kind-demo-auth
KIND_BENCHMARK_OWNERSHIP_ANNOTATION ?= io.evalhub.kind-smoke.cluster
# One token is minted for the whole run and every request in the sub-make reuses
# it, so the token has to outlive the suite: derive its lifetime from the
# deadline plus a cleanup margin instead of pinning an hour that a longer
# deadline outlasts. An explicit value still wins, but
# test-benchmarks-kind-token-check rejects one that cannot cover the deadline
# plus KIND_BENCHMARK_SETUP_MARGIN rather than letting the run fail with 401s.
KIND_BENCHMARK_TOKEN_MARGIN ?= 1h
KIND_BENCHMARK_TOKEN_DURATION ?= $(shell bash scripts/go-duration.sh add $(KIND_BENCHMARK_TIMEOUT) $(KIND_BENCHMARK_TOKEN_MARGIN))
# An explicit BENCHMARK_PARALLEL/BENCHMARK_TIMEOUT (command line or environment)
# sizes a kind run as well, as documented; the larger kind defaults below apply
# while those shared settings keep their standalone defaults.
KIND_BENCHMARK_PARALLEL ?= $(if $(filter command line environment,$(origin BENCHMARK_PARALLEL)),$(BENCHMARK_PARALLEL),8)
KIND_BENCHMARK_TIMEOUT ?= $(if $(filter command line environment,$(origin BENCHMARK_TIMEOUT)),$(BENCHMARK_TIMEOUT),4h)
# The token is minted before `make test-benchmarks` installs gotestsum and
# compiles the Go tests, so that setup is charged against the token lifetime. The
# guard requires the token to cover the deadline plus this bounded preparation
# allowance instead of only matching the deadline.
KIND_BENCHMARK_SETUP_MARGIN ?= 15m
KIND_BENCHMARK_REQUIRED_TOKEN_DURATION ?= $(shell bash scripts/go-duration.sh add $(KIND_BENCHMARK_TIMEOUT) $(KIND_BENCHMARK_SETUP_MARGIN))
# dev-deploy's own ADAPTERS default is the lightweight FollowBench image; a
# benchmark run needs every curated adapter, so default the deployment to
# ADAPTERS=all and keep an explicit ADAPTERS (command line or environment).
KIND_BENCHMARK_ADAPTERS ?= $(if $(filter command line environment,$(origin ADAPTERS)),$(ADAPTERS),all)
KIND_BENCHMARK_JUDGE_MODEL_NAME ?= kind-judge-model
KIND_BENCHMARK_JUDGE_URL ?= http://evalhub-kind-mock-judge.system.svc.cluster.local:8000/v1
KIND_BENCHMARK_JUDGE_API_KEY ?= judge-test-token
KIND_BENCHMARK_LM_EVAL_TOKENIZER ?= hf-internal-testing/llama-tokenizer
KIND_BENCHMARK_RULER_TOKENIZER ?= hf-internal-testing/llama-tokenizer

# Reject a token lifetime that cannot cover the suite before the (long) image
# builds start, so a bad explicit KIND_BENCHMARK_TOKEN_DURATION fails in seconds
# instead of after dev-deploy has built every curated adapter image.
test-benchmarks-kind-token-check:
	@bash scripts/go-duration.sh at-least "$(KIND_BENCHMARK_TOKEN_DURATION)" "$(KIND_BENCHMARK_REQUIRED_TOKEN_DURATION)" || \
		{ echo "FAIL: KIND_BENCHMARK_TOKEN_DURATION=$(KIND_BENCHMARK_TOKEN_DURATION) must be a Go duration at least as long as KIND_BENCHMARK_TIMEOUT=$(KIND_BENCHMARK_TIMEOUT) plus KIND_BENCHMARK_SETUP_MARGIN=$(KIND_BENCHMARK_SETUP_MARGIN) (= $(KIND_BENCHMARK_REQUIRED_TOKEN_DURATION)); the minted token would expire while the suite is still running and requests would start failing with HTTP 401."; exit 1; }

# Deploy (or reuse) the kind cluster with the adapter set the benchmark run
# needs; `make dev-deploy` on its own keeps its smaller ADAPTERS default.
# ADAPTER_IMAGES passes through, so a run can use prebuilt adapter images;
# ADAPTER_IMAGES_PLATFORM passes through with it for amd64-only images.
test-benchmarks-kind-deploy: test-benchmarks-kind-token-check
	@ADAPTERS="$(KIND_BENCHMARK_ADAPTERS)" ADAPTER_IMAGES="$(ADAPTER_IMAGES)" \
		ADAPTER_IMAGES_PLATFORM="$(ADAPTER_IMAGES_PLATFORM)" $(MAKE) dev-deploy

test-benchmarks-kind: test-benchmarks-kind-deploy ## Run benchmark smoke tests on kind (deploys first; ADAPTERS=all|inspect,lm-evaluation-harness,lighteval,ruler,ifbench,followbench; ADAPTER_IMAGES=<adapter=image>[,<adapter=image>...]; SKIP_BUILD=true reuses built images)
	@set -eu; \
	if [ ! -f "$(KIND_KUBECONFIG)" ]; then \
		echo "FAIL: private dev-deploy kubeconfig not found: $(KIND_KUBECONFIG). Run make dev-deploy first."; exit 1; \
	fi; \
	if [ -n "$$(kubectl --kubeconfig "$(KIND_KUBECONFIG)" -n "$(KIND_BENCHMARK_TENANT)" get secret "$(KIND_BENCHMARK_MODEL_SECRET)" --ignore-not-found -o name)" ]; then \
		owner="$$(kubectl --kubeconfig "$(KIND_KUBECONFIG)" -n "$(KIND_BENCHMARK_TENANT)" get secret "$(KIND_BENCHMARK_MODEL_SECRET)" \
			-o 'go-template={{if .metadata.annotations}}{{index .metadata.annotations "$(KIND_BENCHMARK_OWNERSHIP_ANNOTATION)"}}{{end}}')"; \
		if [ "$$owner" != "$(KIND_CLUSTER_NAME)" ]; then \
			echo "FAIL: Secret/$(KIND_BENCHMARK_MODEL_SECRET) in namespace $(KIND_BENCHMARK_TENANT) already exists but is not owned by dev-deploy for kind cluster $(KIND_CLUSTER_NAME) (owner '$$owner'). Delete it or set KIND_BENCHMARK_MODEL_SECRET to an unused name."; \
			exit 1; \
		fi; \
	fi; \
	printf '%s\n' \
		'apiVersion: v1' 'kind: Secret' \
		'metadata:' '  name: $(KIND_BENCHMARK_MODEL_SECRET)' '  namespace: $(KIND_BENCHMARK_TENANT)' \
		'  annotations:' '    $(KIND_BENCHMARK_OWNERSHIP_ANNOTATION): $(KIND_CLUSTER_NAME)' \
		'type: Opaque' 'stringData:' \
		'  api-key: target-test-token' \
		'  sdg_api-key: target-test-token' \
		'  sdg_url: $(KIND_BENCHMARK_MODEL_URL)' \
		'  judge_api-key: $(KIND_BENCHMARK_JUDGE_API_KEY)' \
		'  judge_url: $(KIND_BENCHMARK_JUDGE_URL)' \
		'  grader_api-key: $(KIND_BENCHMARK_JUDGE_API_KEY)' \
		'  grader_url: $(KIND_BENCHMARK_JUDGE_URL)' \
		| kubectl --kubeconfig "$(KIND_KUBECONFIG)" -n "$(KIND_BENCHMARK_TENANT)" apply -f - >/dev/null; \
	echo "Applied the dev-deploy-owned mock-auth Secret $(KIND_BENCHMARK_MODEL_SECRET) with the mock target, SDG, judge, and grader keys."; \
	token_duration="$(KIND_BENCHMARK_TOKEN_DURATION)"; \
	token="$$(kubectl --kubeconfig "$(KIND_KUBECONFIG)" -n "$(KIND_BENCHMARK_TENANT)" create token evalhub-local-service --duration="$$token_duration")"; \
	echo "Running benchmark smoke tests against $(KIND_BENCHMARK_SERVER_URL) with model $(KIND_BENCHMARK_MODEL_NAME) and a $$token_duration token for the $(KIND_BENCHMARK_TIMEOUT) deadline."; \
	SERVER_URL="$(KIND_BENCHMARK_SERVER_URL)" \
	EVALHUB_TOKEN="$$token" \
	X_TENANT="$(KIND_BENCHMARK_TENANT)" \
	MODEL_NAME="$(KIND_BENCHMARK_MODEL_NAME)" \
	MODEL_URL="$(KIND_BENCHMARK_MODEL_URL)" \
	MODEL_AUTH_SECRET_REF="$(KIND_BENCHMARK_MODEL_SECRET)" \
	JUDGE_MODEL_NAME="$(KIND_BENCHMARK_JUDGE_MODEL_NAME)" \
	JUDGE_BASE_URL="$(KIND_BENCHMARK_JUDGE_URL)" \
	LM_EVAL_TOKENIZER="$(KIND_BENCHMARK_LM_EVAL_TOKENIZER)" \
	RULER_TOKENIZER="$(KIND_BENCHMARK_RULER_TOKENIZER)" \
	BENCHMARK_PARALLEL="$(KIND_BENCHMARK_PARALLEL)" \
	BENCHMARK_TIMEOUT="$(KIND_BENCHMARK_TIMEOUT)" \
	BENCHMARK_RUN="$(KIND_BENCHMARK_RUN)" \
	$(MAKE) test-benchmarks

# The pairs have to be produced by the recipe shell: `$(make adapter-images)`
# is a make variable reference (make has no `make` function), so it expands to
# nothing and the run would silently build every adapter from source and require
# their checkouts. The escaped substitution captures the value `make
# adapter-images` prints, and `set -e` aborts the recipe when it fails (for
# example an unreadable provider config), so the benchmark target never starts
# with a missing or truncated ADAPTER_IMAGES. `ADAPTERS=all` is pinned on the
# substitution as well: an inherited ADAPTERS would otherwise resolve a subset of
# the pairs this run passes with ADAPTERS=all.
test-benchmarks-kind-latest: ## Run benchmark smoke tests on kind with all curated adapters supplied as the prebuilt images their provider configs declare
	@set -eu; \
	adapter_images="$$($(MAKE) --no-print-directory adapter-images ADAPTERS=all)"; \
	$(MAKE) test-benchmarks-kind ADAPTERS=all ADAPTER_IMAGES="$$adapter_images" ADAPTER_IMAGES_PLATFORM=linux/amd64

generate-benchmark-configs: ## Create missing per-benchmark smoke fixtures from config/providers
	go run ./tests/benchmarks/generate

.PHONY: test-setup
test-setup: venv ## Set up Python test environment (venv + eval-hub-sdk adapter)
	@uv pip install "eval-hub-sdk[adapter]>=1.0.4"

test-fvt: $(BIN_DIR) test-setup ## Run FVT (Functional Verification Tests) using godog
	@echo "Running FVT tests..."
	@if [ -f $(VENV_DIR)/bin/activate ]; then . $(VENV_DIR)/bin/activate; else . $(VENV_DIR)/Scripts/activate; fi && bash -c 'set -o pipefail; go test ${FVT_TESTS} ${FVT_OUTPUT} "${FVT_TAGS}" -timeout=$(GO_TEST_TIMEOUT) -v $(RACE_FLAGS) | ${PWD}/scripts/grcat ${PWD}/.conf.go-integration-test'

test-fvt-server: start-service ## Run FVT tests using godog against a running server
	@SERVER_URL="${SERVER_URL}" make test-fvt; status=$$?; make stop-service; exit $$status

test-fvt-server-local:
	@FVT_TAGS="--godog.tags=~@ignore && ~@mlflow && ~@cluster && ~@benchmark_providers" make test-fvt-server

test-fvt-server-local-mlflow: ## Run FVT (incl. @mlflow) against a local server; requires a running MLflow (see tests/mlflow)
	@FVT_TAGS="--godog.tags=~@ignore && ~@otel && ~@cluster && ~@benchmark_providers" make test-fvt-server

test-fvt-coverage: $(BIN_DIR)## Run integration (FVT) tests with coverage
	@echo "Running integration (FVT) tests with coverage..."
	@go test ${FVT_TESTS} ${FVT_OUTPUT} "${FVT_TAGS}" -timeout=$(GO_TEST_TIMEOUT) -v $(RACE_FLAGS) -coverprofile=$(BIN_DIR)/coverage-fvt.out -covermode=atomic
	@go tool cover -html=$(BIN_DIR)/coverage-fvt.out -o $(BIN_DIR)/coverage-fvt.html
	@echo "Coverage report generated: $(BIN_DIR)/coverage-fvt.html"

test-fvt-server-coverage: start-service-coverage ## Run FVT tests using godog against a running server with coverage
	@echo "Running FVT tests with coverage against a running server..."
	@GOCOVERDIR="${BIN_DIR}" SERVER_URL="${SERVER_URL}" make test-fvt test-mcp-fvt; status=$$?; make stop-service; exit $$status
	go tool covdata textfmt -i ${BIN_DIR} -o ${BIN_DIR}/coverage-fvt.out
	@go tool cover -html=$(BIN_DIR)/coverage-fvt.out -o $(BIN_DIR)/coverage-fvt.html
	@echo "Coverage report generated: $(BIN_DIR)/coverage-fvt.html"

test-all-coverage: test-coverage test-fvt-server-coverage ## Run all tests (unit + FVT) with coverage

.PHONY: test-mlflow test-mlflow-matrix
MLFLOW_PKG ?= ./internal/eval_hub/mlflow
# The default unit run exercises a representative MLflow subset (oldest release,
# first workspaces-capable release, newest release) because every case starts a
# real tracking server (~6s each). The full release matrix runs in its own CI job
# and can be run on demand with `make test-mlflow-matrix`.
test-mlflow: ## Run the representative MLflow integration subset
	@MLFLOW_VERSION_MATRIX=subset go test -timeout=$(GO_TEST_TIMEOUT) -v $(MLFLOW_PKG) -run TestMLFlowIntegration -count=1

test-mlflow-matrix: ## Run the full MLflow release matrix (every supported version)
	@MLFLOW_VERSION_MATRIX=full go test -timeout=$(GO_TEST_TIMEOUT) -v $(MLFLOW_PKG) -run TestMLFlowIntegration -count=1

${GOBIN}/go-cover-treemap:
	go install github.com/nikolaydubina/go-cover-treemap@latest

BIN_DIR_COVERAGE ?= $(BIN_DIR)/coverage

TREEMAP_OPTIONS ?= -w 1080 -h 360 -percent

coverage-treemap: ${GOBIN}/go-cover-treemap
	@echo "Generating coverage treemap for $(BIN_DIR)/coverage.out and $(BIN_DIR)/coverage-fvt.out"
	@rm -fr ${BIN_DIR_COVERAGE} && true
	@mkdir -p ${BIN_DIR_COVERAGE}
	go tool covdata merge -i=${BIN_DIR} -o=${BIN_DIR_COVERAGE}
	go tool covdata textfmt -i ${BIN_DIR_COVERAGE} -o ${BIN_DIR_COVERAGE}/coverage.out
	${GOBIN}/go-cover-treemap ${TREEMAP_OPTIONS} -coverprofile $(BIN_DIR_COVERAGE)/coverage.out > $(BIN_DIR_COVERAGE)/coverage.svg
	@echo "Coverage treemap generated: $(BIN_DIR_COVERAGE)/coverage.svg"

## ------------------------------------------------------------------------------------------------
## Dependencies
## ------------------------------------------------------------------------------------------------

install-deps: ## Install dependencies
	@command -v python3 >/dev/null 2>&1 || { echo "Error: Python 3 is required for make test (scripts/grcat). Install python3 and retry."; exit 1; }
	@echo "Installing dependencies..."
	@go mod download
	@go mod tidy
	@echo "Dependencies installed"

update-deps: ## Update all dependencies to latest versions
	@echo "Updating dependencies to latest versions..."
	GOTOOLCHAIN=go${GO_VERSION} go get -t -u ./...
	@go mod tidy
	@echo "Dependencies updated"

get-deps: ## Get all dependencies
	@echo "Getting dependencies..."
	@go get ./...
	@go get -t ./...
	@echo "Dependencies updated"

## ------------------------------------------------------------------------------------------------
## Cross-compilation
## ------------------------------------------------------------------------------------------------

# Cross-compilation variables
CROSS_OUTPUT_SUFFIX = $(CROSS_GOOS)-$(CROSS_GOARCH)
CROSS_OUTPUT = bin/eval-hub-$(CROSS_OUTPUT_SUFFIX)$(if $(filter windows,$(CROSS_GOOS)),.exe,)

.PHONY: cross-compile
cross-compile: ## Build for specific platform: make cross-compile CROSS_GOOS=linux CROSS_GOARCH=amd64
	@echo "Cross-compiling for $(CROSS_GOOS)/$(CROSS_GOARCH)..."
	@mkdir -p $(BIN_DIR)
	GOOS=$(CROSS_GOOS) GOARCH=$(CROSS_GOARCH) CGO_ENABLED=0 go build -o $(CROSS_OUTPUT) -ldflags="-s -w ${LDFLAGS_X}" $(CMD_PATH)
	@echo "Built: $(CROSS_OUTPUT)"

# Platform table: single source of truth for all supported platforms
SUPPORTED_PLATFORMS = linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64

WHEEL_PLATFORM_linux-amd64   = manylinux_2_17_x86_64
WHEEL_PLATFORM_linux-arm64   = manylinux_2_17_aarch64
WHEEL_PLATFORM_darwin-amd64  = macosx_10_9_x86_64
WHEEL_PLATFORM_darwin-arm64  = macosx_11_0_arm64
WHEEL_PLATFORM_windows-amd64 = win_amd64

build-platform-%:
	@$(MAKE) cross-compile CROSS_GOOS=$(word 1,$(subst -, ,$*)) CROSS_GOARCH=$(word 2,$(subst -, ,$*))

.PHONY: build-all-platforms
build-all-platforms: ## Build for all supported platforms (parallel: make -j5 build-all-platforms)
	@$(MAKE) -j5 $(addprefix build-platform-,$(SUPPORTED_PLATFORMS))

# MCP cross-compilation
MCP_CROSS_OUTPUT = bin/evalhub-mcp-$(CROSS_GOOS)-$(CROSS_GOARCH)$(if $(filter windows,$(CROSS_GOOS)),.exe,)

.PHONY: cross-compile-mcp
cross-compile-mcp: ## Build MCP for specific platform: make cross-compile-mcp CROSS_GOOS=linux CROSS_GOARCH=amd64
	@echo "Cross-compiling MCP for $(CROSS_GOOS)/$(CROSS_GOARCH)..."
	@mkdir -p $(BIN_DIR)
	GOOS=$(CROSS_GOOS) GOARCH=$(CROSS_GOARCH) CGO_ENABLED=0 go build -o $(MCP_CROSS_OUTPUT) -ldflags="-s -w ${LDFLAGS_X}" $(MCP_CMD_PATH)
	@echo "Built: $(MCP_CROSS_OUTPUT)"

build-mcp-platform-%:
	@$(MAKE) cross-compile-mcp CROSS_GOOS=$(word 1,$(subst -, ,$*)) CROSS_GOARCH=$(word 2,$(subst -, ,$*))

.PHONY: build-all-platforms-mcp
build-all-platforms-mcp: ## Build MCP for all supported platforms (parallel: make -j5 build-all-platforms-mcp)
	@$(MAKE) -j5 $(addprefix build-mcp-platform-,$(SUPPORTED_PLATFORMS))

# Sidecar cross-compilation
SIDECAR_CROSS_OUTPUT = bin/eval-runtime-sidecar-$(CROSS_GOOS)-$(CROSS_GOARCH)$(if $(filter windows,$(CROSS_GOOS)),.exe,)

.PHONY: cross-compile-sidecar
cross-compile-sidecar: ## Build sidecar for specific platform: make cross-compile-sidecar CROSS_GOOS=linux CROSS_GOARCH=amd64
	@echo "Cross-compiling sidecar for $(CROSS_GOOS)/$(CROSS_GOARCH)..."
	@mkdir -p $(BIN_DIR)
	GOOS=$(CROSS_GOOS) GOARCH=$(CROSS_GOARCH) CGO_ENABLED=0 go build -o $(SIDECAR_CROSS_OUTPUT) -ldflags="-s -w ${LDFLAGS_X}" $(SIDECAR_CMD_PATH)
	@echo "Built: $(SIDECAR_CROSS_OUTPUT)"

build-sidecar-platform-%:
	@$(MAKE) cross-compile-sidecar CROSS_GOOS=$(word 1,$(subst -, ,$*)) CROSS_GOARCH=$(word 2,$(subst -, ,$*))

.PHONY: build-all-platforms-sidecar
build-all-platforms-sidecar: ## Build sidecar for all supported platforms (parallel: make -j5 build-all-platforms-sidecar)
	@$(MAKE) -j5 $(addprefix build-sidecar-platform-,$(SUPPORTED_PLATFORMS))

# Python virtual environment - expects uv venv
VENV_DIR = .venv
VENV_PYTHON = $(VENV_DIR)/bin/python

.PHONY: venv
venv: ## Create Python virtual environment using uv
	@if [ ! -d "$(VENV_DIR)" ]; then \
		echo "Creating uv virtual environment..."; \
		uv venv $(VENV_DIR) --python 3.11; \
		echo "Virtual environment created at $(VENV_DIR)"; \
	else \
		echo "Virtual environment already exists at $(VENV_DIR)"; \
	fi

# Python wheel building - platform derived from CROSS_OUTPUT_SUFFIX via SUPPORTED_PLATFORMS table above
WHEEL_PLATFORM ?= $(WHEEL_PLATFORM_$(CROSS_OUTPUT_SUFFIX))

.PHONY: install-wheel-tools
install-wheel-tools: venv ## Install Python wheel build tools using uv
	@echo "Installing wheel build tools via uv..."
	@uv pip install build wheel setuptools

# Per-platform build isolation directory
WHEEL_BUILD_DIR = python-server/build-$(CROSS_GOOS)-$(CROSS_GOARCH)

WHEEL_BINARY_NAME = eval-hub$(if $(filter windows,$(CROSS_GOOS)),.exe,)
SIDECAR_WHEEL_BINARY_NAME = eval-runtime-sidecar$(if $(filter windows,$(CROSS_GOOS)),.exe,)

.PHONY: clean-wheels
clean-wheels: ## Clean Python wheel build artifacts
	@echo "Cleaning wheel build artifacts..."
	@rm -rf python-server/dist/
	@rm -rf python-server/build-*/
	@rm -rf python-server/*.egg-info
	@rm -f python-server/VERSION

.PHONY: build-wheel
build-wheel: ## Build Python wheel: make build-wheel WHEEL_PLATFORM=manylinux_2_17_x86_64 CROSS_GOOS=linux CROSS_GOARCH=amd64
	@rm -rf $(WHEEL_BUILD_DIR)
	@mkdir -p $(WHEEL_BUILD_DIR)/binaries $(WHEEL_BUILD_DIR)/shims python-server/dist
	@cp python-server/pyproject.toml python-server/setup.py python-server/README.md $(WHEEL_BUILD_DIR)/
	@cp python-server/shims/* $(WHEEL_BUILD_DIR)/shims/
	@cp VERSION $(WHEEL_BUILD_DIR)/VERSION
	@if [ -n "$(DEV_SUFFIX)" ]; then \
		BASE=$$(tr -d '\n' < $(WHEEL_BUILD_DIR)/VERSION); \
		echo "$${BASE}.$(DEV_SUFFIX)" > $(WHEEL_BUILD_DIR)/VERSION; \
		echo "Python package version: $${BASE}.$(DEV_SUFFIX)"; \
	fi
	# GHA downloads pre-built binaries into bin/ via actions/download-artifact; skip compile if present
	@test -f $(CROSS_OUTPUT) || $(MAKE) cross-compile
	@echo "Staging binary $(CROSS_OUTPUT) as $(WHEEL_BINARY_NAME)"
	@cp $(CROSS_OUTPUT) $(WHEEL_BUILD_DIR)/binaries/$(WHEEL_BINARY_NAME)
	@chmod +x $(WHEEL_BUILD_DIR)/binaries/$(WHEEL_BINARY_NAME)
	@test -f $(SIDECAR_CROSS_OUTPUT) || $(MAKE) cross-compile-sidecar
	@echo "Staging sidecar binary $(SIDECAR_CROSS_OUTPUT) as $(SIDECAR_WHEEL_BINARY_NAME)"
	@cp $(SIDECAR_CROSS_OUTPUT) $(WHEEL_BUILD_DIR)/binaries/$(SIDECAR_WHEEL_BINARY_NAME)
	@chmod +x $(WHEEL_BUILD_DIR)/binaries/$(SIDECAR_WHEEL_BINARY_NAME)
	@echo "Building wheel for $(WHEEL_PLATFORM)..."
	WHEEL_PLATFORM=$(WHEEL_PLATFORM) uv build --wheel $(WHEEL_BUILD_DIR) --out-dir python-server/dist
	@rm -rf $(WHEEL_BUILD_DIR)

build-wheel-%:
	@$(MAKE) build-wheel WHEEL_PLATFORM=$(WHEEL_PLATFORM_$*) CROSS_GOOS=$(word 1,$(subst -, ,$*)) CROSS_GOARCH=$(word 2,$(subst -, ,$*))

.PHONY: build-all-wheels
build-all-wheels: clean-wheels ## Build all Python wheels (parallel: make -j5 build-all-wheels)
	@$(MAKE) -j5 $(addprefix build-wheel-,$(SUPPORTED_PLATFORMS))

# MCP Python wheel building - platform derived from CROSS_OUTPUT_SUFFIX via SUPPORTED_PLATFORMS table above
MCP_WHEEL_BUILD_DIR = python-mcp/build-$(CROSS_GOOS)-$(CROSS_GOARCH)
MCP_WHEEL_BINARY_NAME = evalhub-mcp$(if $(filter windows,$(CROSS_GOOS)),.exe,)

.PHONY: clean-mcp-wheels
clean-mcp-wheels: ## Clean MCP Python wheel build artifacts
	@echo "Cleaning MCP wheel build artifacts..."
	@rm -rf python-mcp/dist/
	@rm -rf python-mcp/build-*/
	@rm -rf python-mcp/*.egg-info
	@rm -f python-mcp/VERSION

.PHONY: build-mcp-wheel
build-mcp-wheel: ## Build MCP Python wheel: make build-mcp-wheel WHEEL_PLATFORM=manylinux_2_17_x86_64 CROSS_GOOS=linux CROSS_GOARCH=amd64
	@rm -rf $(MCP_WHEEL_BUILD_DIR)
	@mkdir -p $(MCP_WHEEL_BUILD_DIR)/binaries $(MCP_WHEEL_BUILD_DIR)/shims python-mcp/dist
	@cp python-mcp/pyproject.toml python-mcp/setup.py python-mcp/README.md $(MCP_WHEEL_BUILD_DIR)/
	@cp python-mcp/shims/* $(MCP_WHEEL_BUILD_DIR)/shims/
	@cp VERSION $(MCP_WHEEL_BUILD_DIR)/VERSION
	@if [ -n "$(DEV_SUFFIX)" ]; then \
		BASE=$$(tr -d '\n' < $(MCP_WHEEL_BUILD_DIR)/VERSION); \
		echo "$${BASE}.$(DEV_SUFFIX)" > $(MCP_WHEEL_BUILD_DIR)/VERSION; \
		echo "Python package version: $${BASE}.$(DEV_SUFFIX)"; \
	fi
	@test -f $(MCP_CROSS_OUTPUT) || $(MAKE) cross-compile-mcp
	@echo "Staging binary $(MCP_CROSS_OUTPUT) as $(MCP_WHEEL_BINARY_NAME)"
	@cp $(MCP_CROSS_OUTPUT) $(MCP_WHEEL_BUILD_DIR)/binaries/$(MCP_WHEEL_BINARY_NAME)
	@chmod +x $(MCP_WHEEL_BUILD_DIR)/binaries/$(MCP_WHEEL_BINARY_NAME)
	@echo "Building MCP wheel for $(WHEEL_PLATFORM)..."
	WHEEL_PLATFORM=$(WHEEL_PLATFORM) uv build --wheel $(MCP_WHEEL_BUILD_DIR) --out-dir python-mcp/dist
	@rm -rf $(MCP_WHEEL_BUILD_DIR)

build-mcp-wheel-%:
	@$(MAKE) build-mcp-wheel WHEEL_PLATFORM=$(WHEEL_PLATFORM_$*) CROSS_GOOS=$(word 1,$(subst -, ,$*)) CROSS_GOARCH=$(word 2,$(subst -, ,$*))

.PHONY: build-all-mcp-wheels
build-all-mcp-wheels: clean-mcp-wheels ## Build all MCP Python wheels (parallel: make -j5 build-all-mcp-wheels)
	@$(MAKE) -j5 $(addprefix build-mcp-wheel-,$(SUPPORTED_PLATFORMS))

.PHONY: cls
cls:
	printf "\33c\e[3J"

## Targets for the API documentation

.PHONY: generate-public-docs verify-api-docs generate-ignore-file

REDOCLY_CLI ?= ./node_modules/.bin/redocly

${REDOCLY_CLI}:
	npm i @redocly/cli

clean-docs:
	rm -f docs/openapi.yaml docs/openapi.json docs/openapi-internal.yaml docs/openapi-internal.json docs/*.html

generate-public-docs: ${REDOCLY_CLI}
	${REDOCLY_CLI} bundle external@latest --output docs/openapi.yaml --remove-unused-components
	${REDOCLY_CLI} bundle external@latest --ext json --output docs/openapi.json
	${REDOCLY_CLI} bundle internal@latest --output docs/openapi-internal.yaml --remove-unused-components
	${REDOCLY_CLI} bundle internal@latest --ext json --output docs/openapi-internal.json
	${REDOCLY_CLI} build-docs docs/openapi.json --output=docs/index-public.html
	${REDOCLY_CLI} build-docs docs/openapi-internal.json --output=docs/index-private.html
	cp docs/index-public.html docs/index.html

verify-api-docs: ${REDOCLY_CLI}
	${REDOCLY_CLI} lint
	@echo "Tip: open docs/openapi.yaml in Swagger Editor (such as https://editor.swagger.io/) to automatically inspect the rendered spec or open the file docs/index.html."

generate-ignore-file: ${REDOCLY_CLI}
	${REDOCLY_CLI} lint --generate-ignore-file ./docs/src/openapi.yaml

check-unused-components:
	./docs/scripts/check_unused_components.sh

documentation: check-unused-components generate-public-docs verify-api-docs

show-local-api-docs:
	open docs/index.html

doc-build: documentation
	$(MAKE) show-local-api-docs

update-redocly-cli:
	rm -f package-lock.json
	npm install --save-exact @redocly/cli@latest

# Local image build (same Containerfile and BUILD_DATE as .github/workflows/ci.yml docker-build-push; pass GIT_HASH for embedded evalhub-mcp metadata).
DOCKER_IMAGE_LOCAL ?= eval-hub:local
DOCKER_BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
# Container build tool: podman or docker
DOCKER ?= podman

docker-image-local: ## Build the eval-hub Docker image locally from Containerfile
	$(DOCKER) build -f Containerfile $(if $(DOCKER_PLATFORM),--platform $(DOCKER_PLATFORM)) \
		--build-arg "BUILD_DATE=$(DOCKER_BUILD_DATE)" \
		--build-arg "GIT_HASH=$(GIT_HASH)" \
		-t "$(DOCKER_IMAGE_LOCAL)" .

docker-mcp-version: ## Run evalhub-mcp --version in the local Docker image (build with docker-image-local first)
	$(DOCKER) run --rm "$(DOCKER_IMAGE_LOCAL)" /app/evalhub-mcp --version

## ------------------------------------------------------------------------------------------------
## Cross-Platform Build Tests (RHOAIENG-60352)
## See tests/cross-platform-build/TEST_PLAN.md for full test plan.
## ------------------------------------------------------------------------------------------------

MCP_TEST_IMAGE ?= evalhub-mcp-test:latest
MCP_TEST_CONTAINER ?= evalhub-mcp-test
MCP_TEST_PORT ?= 3001


test-mcp-build-all: ## Build all 5 MCP platform binaries and verify they exist
	@echo "=== test-mcp-build-all ==="
	@$(MAKE) build-all-platforms-mcp
	@echo "Verifying all platform binaries exist..."
	@fail=0; \
	for p in $(SUPPORTED_PLATFORMS); do \
		bin="bin/evalhub-mcp-$$p"; \
		if [ "$$p" = "windows-amd64" ]; then bin="$${bin}.exe"; fi; \
		if [ ! -f "$$bin" ]; then echo "FAIL: missing $$bin"; fail=1; else echo "OK: $$bin"; fi; \
	done; \
	if [ $$fail -ne 0 ]; then echo "FAIL: not all binaries present"; exit 1; fi
	@echo "PASS: all 5 platform binaries built successfully"

test-mcp-binary-info: ## Verify each binary has the correct file type and architecture
	@echo "=== test-mcp-binary-info ==="
	@fail=0; \
	check() { \
		if echo "$$2" | grep -qE "$$3"; then echo "OK: $$1 -> $$3"; else echo "FAIL: $$1 expected '$$3', got '$$2'"; fail=1; fi; \
	}; \
	info=$$(file bin/evalhub-mcp-linux-amd64 2>/dev/null); \
	echo "$$info" | grep -qE "ELF 64-bit.*x86-64" || { echo "FAIL: linux-amd64: $$info"; fail=1; }; \
	echo "$$info" | grep -qE "ELF 64-bit.*x86-64" && echo "OK: linux-amd64 is ELF 64-bit x86-64"; \
	info=$$(file bin/evalhub-mcp-linux-arm64 2>/dev/null); \
	echo "$$info" | grep -qiE "ELF 64-bit.*(aarch64|ARM aarch64)" || { echo "FAIL: linux-arm64: $$info"; fail=1; }; \
	echo "$$info" | grep -qiE "ELF 64-bit.*(aarch64|ARM aarch64)" && echo "OK: linux-arm64 is ELF 64-bit aarch64"; \
	info=$$(file bin/evalhub-mcp-darwin-amd64 2>/dev/null); \
	echo "$$info" | grep -qiE "Mach-O.*x86_64" || { echo "FAIL: darwin-amd64: $$info"; fail=1; }; \
	echo "$$info" | grep -qiE "Mach-O.*x86_64" && echo "OK: darwin-amd64 is Mach-O x86_64"; \
	info=$$(file bin/evalhub-mcp-darwin-arm64 2>/dev/null); \
	echo "$$info" | grep -qiE "Mach-O.*arm64" || { echo "FAIL: darwin-arm64: $$info"; fail=1; }; \
	echo "$$info" | grep -qiE "Mach-O.*arm64" && echo "OK: darwin-arm64 is Mach-O arm64"; \
	info=$$(file bin/evalhub-mcp-windows-amd64.exe 2>/dev/null); \
	echo "$$info" | grep -qiE "PE32\+.*x86-64" || { echo "FAIL: windows-amd64: $$info"; fail=1; }; \
	echo "$$info" | grep -qiE "PE32\+.*x86-64" && echo "OK: windows-amd64 is PE32+ x86-64"; \
	if [ $$fail -ne 0 ]; then exit 1; fi
	@echo "PASS: all binaries have correct file type and architecture"

test-mcp-binary-naming: ## Verify binaries follow the evalhub-mcp-{OS}-{ARCH} naming convention
	@echo "=== test-mcp-binary-naming ==="
	@count=$$(ls -1 bin/evalhub-mcp-* 2>/dev/null | wc -l); \
	if [ "$$count" -ne 5 ]; then echo "FAIL: expected 5 platform binaries, found $$count"; exit 1; fi
	@fail=0; \
	for p in $(SUPPORTED_PLATFORMS); do \
		bin="bin/evalhub-mcp-$$p"; \
		if [ "$$p" = "windows-amd64" ]; then bin="$${bin}.exe"; fi; \
		if [ ! -f "$$bin" ]; then echo "FAIL: missing $$bin"; fail=1; else echo "OK: $$bin matches naming convention"; fi; \
	done; \
	if [ $$fail -ne 0 ]; then exit 1; fi
	@echo "PASS: all binaries follow naming convention"

test-mcp-version: ## Verify --version outputs correct build metadata
	@echo "=== test-mcp-version ==="
	@echo "Building native MCP binary for version test..."
	@$(MAKE) build-mcp
	@expected_version=$$(cat VERSION); \
	output=$$(bin/evalhub-mcp --version 2>&1); \
	echo "Version output: $$output"; \
	fail=0; \
	echo "$$output" | grep -q "evalhub-mcp version" || { echo "FAIL: missing 'evalhub-mcp version' prefix"; fail=1; }; \
	echo "$$output" | grep -q "$$expected_version" || { echo "FAIL: version '$$expected_version' not found in output"; fail=1; }; \
	echo "$$output" | grep -q "build:" || { echo "FAIL: missing build info"; fail=1; }; \
	echo "$$output" | grep -q "commit:" || { echo "FAIL: missing commit hash"; fail=1; }; \
	echo "$$output" | grep -q "built:" || { echo "FAIL: missing build date"; fail=1; }; \
	if [ $$fail -ne 0 ]; then exit 1; fi
	@echo "PASS: --version outputs correct build metadata"

test-mcp-no-runtime-deps: ## Verify Linux binaries are statically linked
	@echo "=== test-mcp-no-runtime-deps ==="
	@fail=0; \
	for arch in amd64 arm64; do \
		bin="bin/evalhub-mcp-linux-$$arch"; \
		if [ ! -f "$$bin" ]; then echo "SKIP: $$bin not found (run test-mcp-build-all first)"; continue; fi; \
		info=$$(file "$$bin"); \
		echo "$$info" | grep -q "statically linked" || { echo "FAIL: $$bin is not statically linked: $$info"; fail=1; }; \
		echo "$$info" | grep -q "statically linked" && echo "OK: $$bin is statically linked"; \
	done; \
	if [ $$fail -ne 0 ]; then exit 1; fi
	@echo "PASS: Linux binaries are statically linked (no external runtime deps)"

test-mcp-container-build: ## Build and verify container image
	@echo "=== test-mcp-container-build ==="
	$(DOCKER) build -f Containerfile \
		--build-arg "BUILD_DATE=$(DOCKER_BUILD_DATE)" \
		--build-arg "GIT_HASH=$(GIT_HASH)" \
		-t "$(MCP_TEST_IMAGE)" .
	@echo "Verifying evalhub-mcp binary exists in image..."
	@$(DOCKER) run --rm "$(MCP_TEST_IMAGE)" test -x /app/evalhub-mcp || { echo "FAIL: /app/evalhub-mcp not found or not executable"; exit 1; }
	@echo "PASS: container image builds successfully and contains evalhub-mcp"

test-mcp-container-http: ## Start container in HTTP mode and test MCP initialize
	@echo "=== test-mcp-container-http ==="
	-@$(DOCKER) rm -f $(MCP_TEST_CONTAINER) 2>/dev/null || true
	@echo "Starting container in HTTP mode on port $(MCP_TEST_PORT)..."
	@$(DOCKER) run -d --name $(MCP_TEST_CONTAINER) \
		-p $(MCP_TEST_PORT):3001 \
		"$(MCP_TEST_IMAGE)" /app/evalhub-mcp --transport http --host 0.0.0.0 --port 3001
	@echo "Waiting for server to start..."
	@sleep 3
	@echo "Sending MCP initialize request..."
	@response=$$(curl -sf -X POST http://localhost:$(MCP_TEST_PORT)/mcp \
		-H "Content-Type: application/json" \
		-d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"0.0.1"}}}' 2>&1) || \
		{ echo "FAIL: MCP initialize request failed"; $(DOCKER) logs $(MCP_TEST_CONTAINER); $(DOCKER) rm -f $(MCP_TEST_CONTAINER); exit 1; }; \
	echo "Response: $$response"; \
	echo "$$response" | grep -q "serverInfo" || \
		{ echo "FAIL: response missing serverInfo"; $(DOCKER) rm -f $(MCP_TEST_CONTAINER); exit 1; }
	@$(DOCKER) rm -f $(MCP_TEST_CONTAINER)
	@echo "PASS: container starts in HTTP mode and responds to MCP initialize"

test-mcp-checksums: ## Generate SHA256 checksums and verify they match binaries
	@echo "=== test-mcp-checksums ==="
	@if command -v sha256sum >/dev/null 2>&1; then \
		CMD="sha256sum"; \
	else \
		CMD="shasum -a 256"; \
	fi; \
	cd bin && $$CMD evalhub-mcp-* > checksums-sha256.txt
	@echo "Generated checksums:"
	@cat bin/checksums-sha256.txt
	@entry_count=$$(wc -l < bin/checksums-sha256.txt); \
	if [ "$$entry_count" -lt 5 ]; then echo "FAIL: expected at least 5 checksum entries, found $$entry_count"; exit 1; fi
	@if command -v sha256sum >/dev/null 2>&1; then \
		cd bin && sha256sum --check checksums-sha256.txt; \
	else \
		cd bin && shasum -a 256 -c checksums-sha256.txt; \
	fi || { echo "FAIL: checksum verification failed"; exit 1; }
	@echo "PASS: SHA256 checksums generated and verified for all binaries"

test-mcp-formula-syntax: ## Validate Homebrew formula is syntactically valid Ruby
	@echo "=== test-mcp-formula-syntax ==="
	@if command -v ruby >/dev/null 2>&1; then \
		ruby -c formula/evalhub-mcp.rb || { echo "FAIL: formula syntax error"; exit 1; }; \
	else \
		echo "SKIP: ruby not available, checking formula content directly"; \
	fi
	@echo "Checking formula references all platforms..."
	@fail=0; \
	grep -q "darwin-amd64" formula/evalhub-mcp.rb || { echo "FAIL: missing darwin-amd64"; fail=1; }; \
	grep -q "darwin-arm64" formula/evalhub-mcp.rb || { echo "FAIL: missing darwin-arm64"; fail=1; }; \
	grep -q "linux-amd64" formula/evalhub-mcp.rb || { echo "FAIL: missing linux-amd64"; fail=1; }; \
	grep -q "linux-arm64" formula/evalhub-mcp.rb || { echo "FAIL: missing linux-arm64"; fail=1; }; \
	grep -q "\-\-version" formula/evalhub-mcp.rb || { echo "FAIL: formula test block missing --version check"; fail=1; }; \
	if [ $$fail -ne 0 ]; then exit 1; fi
	@echo "PASS: Homebrew formula is valid and references all platforms"

## ------------------------------------------------------------------------------------------------
## Homebrew Integration Tests (macOS/Linux only)
## Run on a Mac laptop: make test-mcp-brew-install test-mcp-brew-test test-mcp-brew-uninstall
## ------------------------------------------------------------------------------------------------

BREW_TAP ?= eval-hub/evalhub

test-mcp-native-smoke: ## Build and run --version on native-platform MCP binary
	@echo "=== test-mcp-native-smoke ==="
	@native_os=$$(go env GOOS); native_arch=$$(go env GOARCH); \
	echo "Building evalhub-mcp for native platform $$native_os/$$native_arch..."; \
	$(MAKE) cross-compile-mcp CROSS_GOOS=$$native_os CROSS_GOARCH=$$native_arch; \
	bin="bin/evalhub-mcp-$${native_os}-$${native_arch}"; \
	if [ "$$native_os" = "windows" ]; then bin="$${bin}.exe"; fi; \
	chmod +x "$$bin"; \
	echo "Running $$bin --version..."; \
	output=$$("$$bin" --version 2>&1); \
	echo "$$output"; \
	echo "$$output" | grep -q "evalhub-mcp version" || { echo "FAIL: unexpected --version output"; exit 1; }
	@echo "PASS: native binary runs and reports version correctly"

test-mcp-brew-install: ## Install evalhub-mcp via local Homebrew tap (macOS/Linux)
	@echo "=== test-mcp-brew-install ==="
	@command -v brew >/dev/null 2>&1 || { echo "FAIL: brew not found — install Homebrew first"; exit 1; }
	@native_os=$$(go env GOOS); native_arch=$$(go env GOARCH); \
	echo "Building binary for $$native_os/$$native_arch..."; \
	$(MAKE) cross-compile-mcp CROSS_GOOS=$$native_os CROSS_GOARCH=$$native_arch
	@echo "Patching formula with local binary..."
	@native_os=$$(go env GOOS); native_arch=$$(go env GOARCH); \
	bin="bin/evalhub-mcp-$${native_os}-$${native_arch}"; \
	if command -v shasum >/dev/null 2>&1; then \
		sha=$$(shasum -a 256 "$$bin" | awk '{print $$1}'); \
	else \
		sha=$$(sha256sum "$$bin" | awk '{print $$1}'); \
	fi; \
	echo "SHA256: $$sha"; \
	abs_bin=$$(cd "$$(dirname $$bin)" && pwd)/$$(basename $$bin); \
	sed \
		-e 's|version ".*"|version "$(FULL_BUILD_NUMBER)"|' \
		-e 's|sha256 "PLACEHOLDER"|sha256 "'$$sha'"|g' \
		-e 's|url "https://.*"|url "file://'"$$abs_bin"'"|g' \
		formula/evalhub-mcp.rb > formula/evalhub-mcp-local.rb; \
	echo "Patched formula written to formula/evalhub-mcp-local.rb"
	@echo "Installing local tap..."
	@tap_dir=$$(brew --repository)/Library/Taps/eval-hub/homebrew-evalhub; \
	mkdir -p "$$tap_dir"; \
	cp formula/evalhub-mcp-local.rb "$$tap_dir/evalhub-mcp.rb"
	@brew install --formula $(BREW_TAP)/evalhub-mcp || brew reinstall --formula $(BREW_TAP)/evalhub-mcp
	@echo "Verifying installation..."
	@which evalhub-mcp || { echo "FAIL: evalhub-mcp not found in PATH after install"; exit 1; }
	@evalhub-mcp --version
	@echo "PASS: evalhub-mcp installed via Homebrew local tap"

test-mcp-brew-test: ## Run brew test on the installed evalhub-mcp formula
	@echo "=== test-mcp-brew-test ==="
	@command -v brew >/dev/null 2>&1 || { echo "FAIL: brew not found"; exit 1; }
	@brew test $(BREW_TAP)/evalhub-mcp || { echo "FAIL: brew test failed"; exit 1; }
	@echo "PASS: brew test evalhub-mcp passed"

test-mcp-brew-uninstall: ## Uninstall evalhub-mcp and remove local tap
	@echo "=== test-mcp-brew-uninstall ==="
	@command -v brew >/dev/null 2>&1 || { echo "SKIP: brew not found"; exit 0; }
	-@brew uninstall $(BREW_TAP)/evalhub-mcp 2>/dev/null
	-@brew untap $(BREW_TAP) 2>/dev/null
	-@rm -f formula/evalhub-mcp-local.rb
	@echo "PASS: evalhub-mcp uninstalled and local tap removed"

test-mcp-cross-platform: test-mcp-build-all test-mcp-binary-info test-mcp-binary-naming test-mcp-version test-mcp-no-runtime-deps test-mcp-container-build test-mcp-container-http test-mcp-checksums test-mcp-formula-syntax ## Run all cross-platform build tests (CI-safe, no brew)
	@echo ""
	@echo "========================================"
	@echo "  All cross-platform build tests PASSED"
	@echo "========================================"

MCP_FVT_TESTS ?= ./tests/mcp/features/...

test-mcp-fvt: $(BIN_DIR) ## Run MCP godog feature tests (tests/mcp/features)
	@echo "Running MCP godog tests..."
	@go test -timeout=$(GO_TEST_TIMEOUT) -v $(RACE_FLAGS) ${MCP_FVT_TESTS}

test-mcp-e2e: start-service ## Run end-to-end MCP tests
	@echo "Running end-to-end MCP tests..."
	@./tests/mcp/scripts/part1_stdio_transport.sh && \
	./tests/mcp/scripts/part2_http_transport.sh && \
	./tests/mcp/scripts/part3_error_scenarios.sh && \
	./tests/mcp/scripts/part4_e2e_workflow.sh; \
	status=$$?; \
	echo "End-to-end MCP tests complete"; \
	$(MAKE) stop-service; \
	exit $$status

test-mcp: test-mcp-cross-platform test-mcp-e2e

## ------------------------------------------------------------------------------------------------
## VS Code/Cursor MCP Integration Tests
## ------------------------------------------------------------------------------------------------

MCP_VSCODE_TEST_DIR = tests/mcp/vscode/test-scripts

test-mcp-vscode: start-service build-mcp ## Run VS Code/Cursor MCP test scripts (all suites, stdio + HTTP)
	@test -f $(MCP_VSCODE_TEST_DIR)/test.env || { \
		echo "ERROR: $(MCP_VSCODE_TEST_DIR)/test.env not found."; \
		echo "       Copy test.env.example to test.env and configure it."; \
		exit 1; \
	}
	@echo "Running VS Code/Cursor MCP integration tests..."
	@$(MAKE) stop-mcp
	@$(MAKE) start-mcp
	@EVALHUB_MCP_BIN="$(CURDIR)/$(BIN_DIR)/$(MCP_BINARY_NAME)" \
		EVALHUB_BASE_URL="http://localhost:8080" \
		EVALHUB_TOKEN="token" \
		EVALHUB_TENANT="tenant" \
		./$(MCP_VSCODE_TEST_DIR)/run_tests.sh http; \
	status=$$?; \
	$(MAKE) stop-mcp stop-service; \
	exit $$status

## ------------------------------------------------------------------------------------------------
## Atris Upgrade Tests
## ------------------------------------------------------------------------------------------------

UPGRADE_STATE_JSON ?= test-reports/upgrade-state.json
UPGRADE_TEST_TIMEOUT ?= 15m

.PHONY: run-pre-upgrade run-post-upgrade-verify run-post-upgrade run-post-upgrade-cleanup run-atris-upgrade

run-pre-upgrade:
	@echo "Running pre-upgrade tests for ${SOURCE_RELEASE} ..."
	@test -n "$(JUNIT_XML)" || { echo "ERROR: JUNIT_XML is not set or is empty."; exit 1; }
	@mkdir -p $(dir $(JUNIT_XML))
	UPGRADE_STATE_JSON=$(abspath $(UPGRADE_STATE_JSON)) go test -timeout=$(UPGRADE_TEST_TIMEOUT) -count=1 ./tests/upgrade/... --godog.tags=@pre-upgrade --godog.format=junit:$(abspath $(JUNIT_XML)),pretty -v

run-post-upgrade-verify:
	@echo "Running post-upgrade verification tests for ${SOURCE_RELEASE} to ${TARGET_RELEASE} ..."
	@test -n "$(JUNIT_XML)" || { echo "ERROR: JUNIT_XML is not set or is empty."; exit 1; }
	@mkdir -p $(dir $(JUNIT_XML))
	UPGRADE_STATE_JSON=$(abspath $(UPGRADE_STATE_JSON)) go test -timeout=$(UPGRADE_TEST_TIMEOUT) -count=1 ./tests/upgrade/... --godog.tags=@post-upgrade-verify --godog.format=junit:$(abspath $(JUNIT_XML)),pretty -v

run-post-upgrade:
	@echo "Running post-upgrade tests for ${TARGET_RELEASE} ..."
	@test -n "$(JUNIT_XML)" || { echo "ERROR: JUNIT_XML is not set or is empty."; exit 1; }
	@mkdir -p $(dir $(JUNIT_XML))
	UPGRADE_STATE_JSON=$(abspath $(UPGRADE_STATE_JSON)) go test -timeout=$(UPGRADE_TEST_TIMEOUT) -count=1 ./tests/upgrade/... --godog.tags=@post-upgrade --godog.format=junit:$(abspath $(JUNIT_XML)),pretty -v

run-post-upgrade-cleanup:
	@echo "Running post-upgrade cleanup for ${TARGET_RELEASE} ..."
	@test -n "$(JUNIT_XML)" || { echo "ERROR: JUNIT_XML is not set or is empty."; exit 1; }
	@mkdir -p $(dir $(JUNIT_XML))
	UPGRADE_STATE_JSON=$(abspath $(UPGRADE_STATE_JSON)) go test -timeout=$(UPGRADE_TEST_TIMEOUT) -count=1 ./tests/upgrade/... --godog.tags=@post-upgrade-cleanup --godog.format=junit:$(abspath $(JUNIT_XML)),pretty -v || true
	@echo "Post-upgrade cleanup complete"

run-atris-upgrade: run-pre-upgrade run-post-upgrade-verify run-post-upgrade run-post-upgrade-cleanup
