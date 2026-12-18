#!/bin/bash

# Script to run MLflow server locally
# Default configuration: runs on http://localhost:5000

set -euo pipefail

# Colors for output
GREEN='\033[0;32m'
BLUE='\033[0;34m'
YELLOW='\033[1;33m'
RED='\033[0;31m'
NC='\033[0m' # No Color

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MLFLOW_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${MLFLOW_DIR}"

VENV_DIR="${VENV_DIR:-.venv}"
if [ -d "${VENV_DIR}/bin" ]; then
    export PATH="${MLFLOW_DIR}/${VENV_DIR}/bin:${PATH}"
fi

mkdir -p bin

# Default values
HOST=${MLFLOW_HOST:-"127.0.0.1"}
PORT=${MLFLOW_PORT:-"5000"}
BACKEND_URI=${MLFLOW_BACKEND_STORE_URI:-"sqlite:///bin/mlflow_${PORT}.db"}
DEFAULT_ARTIFACT_ROOT=${MLFLOW_DEFAULT_ARTIFACT_ROOT:-"./bin/mlruns_${PORT}"}
# Proxied uploads (/api/2.0/mlflow-artifacts) are stored here when --serve-artifacts is on (default).
ARTIFACTS_DESTINATION=${MLFLOW_ARTIFACTS_DESTINATION:-"./bin/mlartifacts_${PORT}"}
MLFLOW_LOG_FILE=${MLFLOW_LOG_FILE:-"bin/mlflow_${PORT}.log"}
PID_FILE="bin/mlflow_${PORT}.pid"
ENABLE_WORKSPACES=""
if [[ "${MLFLOW_ENABLE_WORKSPACES:-false}" == "true" ]]; then
    ENABLE_WORKSPACES="--enable-workspaces"
fi
# `mlflow server` defaults to 4 gunicorn workers. Tests pass 1: the server is
# single-client, and fewer workers means a shorter startup.
WORKERS=""
if [[ -n "${MLFLOW_WORKERS:-}" ]]; then
    WORKERS="--workers ${MLFLOW_WORKERS}"
fi

# True for filesystem paths; false for remote/proxy URIs (s3://, mlflow-artifacts:/, …).
is_local_path() {
    case "$1" in
        *://*|*:/*) return 1 ;;
        *) return 0 ;;
    esac
}

# The caller only probes that this port can be bound; another process can claim it
# afterwards. Fail here with a clear message instead of failing inside uvicorn with
# EADDRINUSE. The Go test helper retries on the next free port when this happens.
# Only the configured address is probed: a listener on another local address (for
# example [::1] when binding 127.0.0.1) does not conflict with this bind. lsof wants
# IPv6 hosts in brackets, as in -iTCP@[::1]:5000.
if command -v lsof >/dev/null 2>&1; then
    LSOF_HOST="${HOST}"
    case "${HOST}" in
        *:*) LSOF_HOST="[${HOST}]" ;;
    esac
    PORT_LISTENERS="$(lsof -tiTCP@"${LSOF_HOST}:${PORT}" -sTCP:LISTEN 2>/dev/null || true)"
    if [ -n "${PORT_LISTENERS}" ]; then
        echo -e "${RED}❌ Port ${PORT} is already in use by PID(s): ${PORT_LISTENERS}${NC}"
        echo -e "${YELLOW}   Stop that process or start MLflow on another MLFLOW_PORT.${NC}"
        exit 1
    fi
fi

# Wipe only this instance's store/artifacts so other port-specific servers stay intact.
# Never rm -rf remote artifact URIs.
if [[ "${BACKEND_URI}" == sqlite://* ]]; then
    DB_PATH="${BACKEND_URI#sqlite:///}"
    rm -f "${DB_PATH}"
fi
if is_local_path "${DEFAULT_ARTIFACT_ROOT}"; then
    rm -rf "${DEFAULT_ARTIFACT_ROOT}"
fi
if is_local_path "${ARTIFACTS_DESTINATION}"; then
    rm -rf "${ARTIFACTS_DESTINATION}"
else
    echo -e "${YELLOW}⚠️  Skipping wipe of non-local artifacts destination: ${ARTIFACTS_DESTINATION}${NC}"
fi
echo -e "${GREEN}✅ Wiped out mlflow db and local artifact directories for port ${PORT}${NC}"

log_to_file() {
    printf '%s %s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" "$*" >> "${MLFLOW_LOG_FILE}"
}

show_log_tail() {
    local lines="${1:-40}"
    if [ ! -f "${MLFLOW_LOG_FILE}" ]; then
        echo -e "${YELLOW}⚠️  Log file not found: ${MLFLOW_LOG_FILE}${NC}"
        return
    fi
    echo -e "${YELLOW}--- Last ${lines} lines of ${MLFLOW_LOG_FILE} ---${NC}"
    tail -n "${lines}" "${MLFLOW_LOG_FILE}" || true
    echo -e "${YELLOW}--- End of log tail ---${NC}"
}

echo -e "${BLUE}🚀 Starting MLflow server...${NC}"
echo ""
echo -e "Configuration:"
echo -e "  ${YELLOW}Host:${NC} $HOST"
echo -e "  ${YELLOW}Port:${NC} $PORT"
echo -e "  ${YELLOW}Backend Store URI:${NC} $BACKEND_URI"
echo -e "  ${YELLOW}Default Artifact Root:${NC} $DEFAULT_ARTIFACT_ROOT"
echo -e "  ${YELLOW}Artifacts Destination:${NC} $ARTIFACTS_DESTINATION"
echo ""

# MLFLOW_SKIP_INSTALL=true means the caller has already installed this exact release
# into VENV_DIR: the Go test harness installs each version into its own venv and
# then starts it without writing the venv. Falling back to an ambient `mlflow` on
# PATH would silently run a different release, so fail instead of starting the wrong
# version.
if [[ "${MLFLOW_SKIP_INSTALL:-false}" == "true" ]] && [ ! -x "${VENV_DIR}/bin/mlflow" ]; then
    echo -e "${RED}❌ MLFLOW_SKIP_INSTALL=true but ${VENV_DIR}/bin/mlflow is missing.${NC}"
    echo -e "${YELLOW}   Install this release into the venv first: make install-mlflow MLFLOW_VERSION=${MLFLOW_VERSION:-} VENV_DIR=${VENV_DIR}${NC}"
    exit 1
fi

# Check if MLflow is installed in the venv (or on PATH)
if ! command -v mlflow &> /dev/null; then
    echo -e "${YELLOW}⚠️  MLflow not found. Run 'make install-mlflow' first.${NC}"
    if [ ! -x "${VENV_DIR}/bin/python" ]; then
        echo -e "${YELLOW}   Hint: make init-python && make install-mlflow${NC}"
    fi
    exit 1
fi

# Create local artifact directories if they don't exist (skip remote URIs).
if is_local_path "$DEFAULT_ARTIFACT_ROOT" && [ ! -d "$DEFAULT_ARTIFACT_ROOT" ]; then
    echo -e "${YELLOW}📁 Creating artifact root directory: $DEFAULT_ARTIFACT_ROOT${NC}"
    mkdir -p "$DEFAULT_ARTIFACT_ROOT"
fi
if is_local_path "$ARTIFACTS_DESTINATION" && [ ! -d "$ARTIFACTS_DESTINATION" ]; then
    echo -e "${YELLOW}📁 Creating artifacts destination directory: $ARTIFACTS_DESTINATION${NC}"
    mkdir -p "$ARTIFACTS_DESTINATION"
fi

# Create backend database directory if using SQLite
if [[ "$BACKEND_URI" == sqlite://* ]]; then
    DB_PATH=$(echo "$BACKEND_URI" | sed 's|sqlite:///||')
    DB_DIR=$(dirname "$DB_PATH")
    if [ "$DB_DIR" != "." ] && [ ! -d "$DB_DIR" ]; then
        echo -e "${YELLOW}📁 Creating database directory: $DB_DIR${NC}"
        mkdir -p "$DB_DIR"
    fi
fi

LOG_DIR=$(dirname "${MLFLOW_LOG_FILE}")
if [ "$LOG_DIR" != "." ] && [ ! -d "$LOG_DIR" ]; then
    echo -e "${YELLOW}📁 Creating log directory: $LOG_DIR${NC}"
    mkdir -p "$LOG_DIR"
fi

echo -e "${GREEN}✅ Starting MLflow server...${NC}"
MLFLOW_VERSION=$(mlflow --version 2>/dev/null | head -n 1)
echo -e "${BLUE}📍 MLflow version: ${MLFLOW_VERSION}${NC}"
echo -e "${BLUE}📍 Server will be available at: http://$HOST:$PORT${NC} with options: ${ENABLE_WORKSPACES}"
echo -e "${BLUE}📍 Server logs: ${MLFLOW_LOG_FILE}${NC}"
echo -e "${YELLOW}💡 Press Ctrl+C to stop the server${NC}"
echo ""

: > "${MLFLOW_LOG_FILE}"
log_to_file "Starting MLflow server"
log_to_file "Version: ${MLFLOW_VERSION}"
log_to_file "Host: ${HOST}"
log_to_file "Port: ${PORT}"
log_to_file "Backend store URI: ${BACKEND_URI}"
log_to_file "Default artifact root: ${DEFAULT_ARTIFACT_ROOT}"
log_to_file "Artifacts destination: ${ARTIFACTS_DESTINATION}"
log_to_file "Enable workspaces: ${MLFLOW_ENABLE_WORKSPACES:-false}"
log_to_file "Command: mlflow server --host ${HOST} --port ${PORT} ${ENABLE_WORKSPACES} ${WORKERS} --backend-store-uri ${BACKEND_URI} --default-artifact-root ${DEFAULT_ARTIFACT_ROOT} --artifacts-destination ${ARTIFACTS_DESTINATION}"

# Log to file only — do not write server output to stdout. Background processes that
# keep stdout open will cause "make start-mlflow" (and go test exec) to hang waiting
# for EOF on the pipe.
mlflow server \
    --host "$HOST" \
    --port "$PORT" \
    ${ENABLE_WORKSPACES} \
    ${WORKERS} \
    --backend-store-uri "$BACKEND_URI" \
    --default-artifact-root "$DEFAULT_ARTIFACT_ROOT" \
    --artifacts-destination "$ARTIFACTS_DESTINATION" \
    >> "${MLFLOW_LOG_FILE}" 2>&1 &

MLFLOW_PID=$!
echo "${MLFLOW_PID}" > "${PID_FILE}"

# Function to check if server is ready
wait_for_server() {
    # Readiness is polled every 0.1s: the server is usually healthy within a few
    # hundred milliseconds of `mlflow server` starting, and a 0.5s poll added
    # ~0.25s to every case of the version matrix. The attempt budget keeps the
    # overall limit at ~60 seconds; cold installs (notably 3.18.x on a loaded CI
    # runner with the whole version matrix starting in parallel) can take well
    # over 20 seconds to come up.
    local max_attempts=600
    local attempt=0
    local server_url="http://$HOST:$PORT"

    echo -e "${YELLOW}⏳ Waiting for server to be ready...${NC}"

    while [ $attempt -lt $max_attempts ]; do
        # Check if process is still running
        if ! kill -0 "$MLFLOW_PID" 2>/dev/null; then
            echo -e "${RED}❌ MLflow server process died unexpectedly${NC}"
            show_log_tail
            return 1
        fi

        # Try to connect to the health endpoint
        if command -v curl &> /dev/null; then
            if curl -s -f -o /dev/null "$server_url/health" 2>/dev/null; then
                echo -e "${GREEN}✅ MLflow server is ready!${NC}"
                echo -e "${BLUE}📍 Server URL: $server_url${NC}"
                return 0
            fi
        elif command -v wget &> /dev/null; then
            if wget -q --spider "$server_url/health" 2>/dev/null; then
                echo -e "${GREEN}✅ MLflow server is ready!${NC}"
                echo -e "${BLUE}📍 Server URL: $server_url${NC}"
                return 0
            fi
        else
            # Fallback: check if port is listening
            if command -v nc &> /dev/null; then
                if nc -z "$HOST" "$PORT" 2>/dev/null; then
                    echo -e "${GREEN}✅ MLflow server is ready!${NC}"
                    echo -e "${BLUE}📍 Server URL: $server_url${NC}"
                    return 0
                fi
            fi
        fi

        attempt=$((attempt + 1))
        sleep 0.1
    done

    echo -e "${RED}❌ Timeout: Server did not become ready within 60 seconds${NC}"
    echo -e "${YELLOW}⚠️  Server process (PID: $MLFLOW_PID) may still be starting...${NC}"
    show_log_tail
    return 1
}

# Wait for server to be ready
if wait_for_server; then
    echo "Server is ready"
    echo "export MLFLOW_TRACKING_URI=http://$HOST:$PORT"
    echo "Server logs: ${MLFLOW_LOG_FILE}"
    exit 0
else
    # Server didn't start properly - try to clean up this port only
    MLFLOW_PORT="${PORT}" ./scripts/stop_mlflow.sh || true
    exit 1
fi
