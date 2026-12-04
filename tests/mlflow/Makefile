.PHONY: help clean clean-venvs init-python install-mlflow start-mlflow stop-mlflow cls test-godog-server test-unit-server test-unit-server-fast

# Local Python environment (uv). Isolated from the repo-root .venv used for FVT.
VENV_DIR ?= .venv
PYTHON ?= 3.12

MLFLOW_OLD_VERSION ?= 3.8.1

# Fetch the latest stable MLflow version from GitHub Releases.
# Falls back to a pinned version when the API is unreachable (offline, CI, rate-limited).
MLFLOW_LATEST_VERSION_FALLBACK := 3.18.0
ifndef MLFLOW_LATEST_VERSION
MLFLOW_LATEST_VERSION := $(shell \
  curl -sf --max-time 5 \
    https://api.github.com/repos/mlflow/mlflow/releases/latest 2>/dev/null \
  | grep -o '"tag_name": *"v[^"]*"' \
  | grep -o '[0-9][0-9.]*')
ifneq ($(MLFLOW_LATEST_VERSION),)
$(info Fetched latest MLflow version from GitHub: $(MLFLOW_LATEST_VERSION))
endif
endif
ifeq ($(MLFLOW_LATEST_VERSION),)
MLFLOW_LATEST_VERSION := $(MLFLOW_LATEST_VERSION_FALLBACK)
$(info GitHub API unavailable; using fallback MLflow version: $(MLFLOW_LATEST_VERSION))
endif

MLFLOW_VERSION ?= $(MLFLOW_LATEST_VERSION)

MLFLOW_HOST ?= 127.0.0.1
MLFLOW_PORT ?= 5000
MLFLOW_BACKEND_STORE_URI ?= sqlite:///bin/mlflow_$(MLFLOW_PORT).db
MLFLOW_DEFAULT_ARTIFACT_ROOT ?= ./bin/mlruns_$(MLFLOW_PORT)
# Proxied artifact uploads (--serve-artifacts) land here, not under DEFAULT_ARTIFACT_ROOT.
MLFLOW_ARTIFACTS_DESTINATION ?= ./bin/mlartifacts_$(MLFLOW_PORT)
MLFLOW_TRACKING_URI ?= http://$(MLFLOW_HOST):$(MLFLOW_PORT)
MLFLOW_ENABLE_WORKSPACES ?= false
MLFLOW_DISABLE_SECURITY_MIDDLEWARE ?= false
# Empty leaves MLflow's default of 4 gunicorn workers; the Go test harness passes
# 1 to shorten server startup.
MLFLOW_WORKERS ?=
# true keeps start-mlflow from touching the shared venv (the Go test harness
# installs each release once, then starts servers concurrently).
MLFLOW_SKIP_INSTALL ?= false
# true makes install-mlflow reinstall even when the requested version is present.
MLFLOW_FORCE_INSTALL ?= false
MLFLOW_LOG_FILE ?= bin/mlflow_$(MLFLOW_PORT).log
MLFLOW_LOCK_FILE ?= bin/.mlflow.lock

# Exported so _start-mlflow-locked / scripts see the same knobs as make.
export MLFLOW_VERSION VENV_DIR MLFLOW_HOST MLFLOW_PORT
export MLFLOW_BACKEND_STORE_URI MLFLOW_DEFAULT_ARTIFACT_ROOT MLFLOW_ARTIFACTS_DESTINATION
export MLFLOW_ENABLE_WORKSPACES MLFLOW_DISABLE_SECURITY_MIDDLEWARE
export MLFLOW_WORKERS MLFLOW_SKIP_INSTALL MLFLOW_FORCE_INSTALL
export MLFLOW_LOG_FILE MLFLOW_TRACKING_URI MLFLOW_LOCK_FILE

help: ## Show MLflow dev targets
	@grep -E '^[a-zA-Z0-9_.-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-22s\033[0m %s\n", $$1, $$2}'

clean: ## Remove bin/ artifacts (DB, logs, mlruns, mlartifacts)
	@echo "🧹 Cleaning up MLflow server..."
	@rm -fr bin
	@rm -fr mlartifacts

clean-venvs: ## Remove the version-scoped virtualenvs the Go tests create (.venv-<version>)
	@echo "🧹 Removing version-scoped MLflow virtualenvs..."
	@rm -fr $(VENV_DIR)-*

init-python: ## Create a local Python virtualenv with uv (required before install-mlflow)
	@if ! command -v uv >/dev/null 2>&1; then \
		echo "❌ uv is not installed. Install from https://docs.astral.sh/uv/"; \
		exit 1; \
	fi
	@# Test for the interpreter rather than the directory: a restored CI cache or an
	@# interrupted run can leave $(VENV_DIR) without a working venv.
	@if [ ! -x "$(VENV_DIR)/bin/python" ]; then \
		echo "Creating uv virtual environment at $(VENV_DIR) (Python $(PYTHON))..."; \
		uv venv $(VENV_DIR) --python $(PYTHON); \
	else \
		echo "Virtual environment already exists at $(VENV_DIR)"; \
	fi

install-mlflow: init-python ## Install MLflow into the uv virtualenv
	@mkdir -p bin
	@echo "📥 Installing MLflow server (version $(MLFLOW_VERSION))..."
	@MLFLOW_LOCK_FILE=$(MLFLOW_LOCK_FILE) ./scripts/with_mlflow_lock.sh \
		env MLFLOW_VERSION=$(MLFLOW_VERSION) VENV_DIR=$(VENV_DIR) ./scripts/download_mlflow.sh

# install + stop-this-port + start must be atomic against the shared venv.
start-mlflow: init-python ## Run MLflow server locally in the background
	@mkdir -p bin
	@MLFLOW_LOCK_FILE=$(MLFLOW_LOCK_FILE) ./scripts/with_mlflow_lock.sh \
		$(MAKE) _start-mlflow-locked

.PHONY: _start-mlflow-locked
_start-mlflow-locked:
	@./scripts/start_mlflow_locked.sh

start-mlflow-with-logs: start-mlflow ## Run MLflow server locally in the background and tail the log file
	@echo "Tailing the log file:"
	@echo ""
	@tail -f $(MLFLOW_LOG_FILE)

stop-mlflow: ## Stop MLflow server on MLFLOW_PORT (if running)
	@MLFLOW_PORT=$(MLFLOW_PORT) ./scripts/stop_mlflow.sh

test-godog-server: start-mlflow ; $(info The MLflow server was successfully started) ## Run godog tests with automatic server management
	@echo "🧪 Running godog BDD tests with test server..."
	@MLFLOW_TRACKING_URI=$(MLFLOW_TRACKING_URI) go test -v -tags=godog ./...
	@make stop-mlflow

.PHONY: cls
cls:
	printf "\33c\e[3J"

test-unit-server: ## Run the full MLflow version matrix in the Go integration tests
	@echo "🧪 Running the full MLflow version matrix..."
	@MLFLOW_VERSION_MATRIX=full go test -v -timeout=30m ../../internal/eval_hub/mlflow -run TestMLFlowIntegration -count=1

test-unit-server-fast: ## Run the representative MLflow subset the default unit tests use
	@echo "🧪 Running the representative MLflow subset..."
	@go test -v -timeout=30m ../../internal/eval_hub/mlflow -run TestMLFlowIntegration -count=1
