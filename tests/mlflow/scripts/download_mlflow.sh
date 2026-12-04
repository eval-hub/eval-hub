#!/bin/bash

# Install MLflow into the local uv virtualenv (see make init-python).

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MLFLOW_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${MLFLOW_DIR}"

REQUESTED_VERSION="${MLFLOW_VERSION:-3.8.1}"
REQUESTED_PYTHON_MAJOR_VERSION="${2:-3}"
REQUESTED_PYTHON_MINOR_VERSION="${3:-10}"
VENV_DIR="${VENV_DIR:-.venv}"

if [ ! -x "${VENV_DIR}/bin/python" ]; then
    echo "❌ Error: ${VENV_DIR}/bin/python not found."
    echo "   Run 'make init-python' in ${MLFLOW_DIR} first."
    exit 1
fi

PYTHON="${VENV_DIR}/bin/python"

PYTHON_VERSION=$("${PYTHON}" --version 2>&1 | awk '{print $2}')
echo "📦 Python version: ${PYTHON_VERSION} (${VENV_DIR})"

check_python_version() {
    local version=$1
    local major minor patch

    IFS='.' read -r major minor patch <<< "$version"
    patch=$(echo "$patch" | sed 's/[^0-9].*//')

    if [ "$major" -lt "${REQUESTED_PYTHON_MAJOR_VERSION}" ]; then
        return 1
    fi

    if [ "$major" -eq "${REQUESTED_PYTHON_MAJOR_VERSION}" ] && [ "$minor" -lt "${REQUESTED_PYTHON_MINOR_VERSION}" ]; then
        return 1
    fi

    return 0
}

if ! check_python_version "$PYTHON_VERSION"; then
    echo "❌ Error: Python ${REQUESTED_PYTHON_MAJOR_VERSION}.${REQUESTED_PYTHON_MINOR_VERSION} or higher is required."
    echo "   Current version: ${PYTHON_VERSION}"
    echo "   Recreate the venv: rm -rf ${VENV_DIR} && make init-python PYTHON=3.11"
    exit 1
fi

echo "✅ Python version check passed (>= ${REQUESTED_PYTHON_MAJOR_VERSION}.${REQUESTED_PYTHON_MINOR_VERSION})"

echo "📥 Installing MLflow..."
if ! command -v uv >/dev/null 2>&1; then
    echo "❌ Error: uv is not installed. Install from https://docs.astral.sh/uv/"
    exit 1
fi

# Report the installed distribution version without importing mlflow, which costs
# ~0.7s and would dominate this script when nothing needs installing. uv pip show
# exits non-zero when the package is absent, which is not an error here: an empty
# venv, the normal state on a cold CI runner, only means nothing is installed.
installed_mlflow_version() {
    uv pip show --python "${PYTHON}" mlflow 2>/dev/null | awk '/^Version:/ {print $2; exit}' || true
}

# The version matrix runs one case per release, so the same version is requested
# repeatedly. Skipping a satisfied install saves ~1s per repeat; a version switch
# still installs. MLFLOW_FORCE_INSTALL=true reinstalls regardless.
if [[ -n "${REQUESTED_VERSION}" && "${MLFLOW_FORCE_INSTALL:-false}" != "true" ]]; then
    INSTALLED_VERSION="$(installed_mlflow_version)"
    if [[ "${INSTALLED_VERSION}" == "${REQUESTED_VERSION}" ]]; then
        echo "✅ MLflow ${REQUESTED_VERSION} is already installed in ${VENV_DIR}; skipping install"
        echo "   Set MLFLOW_FORCE_INSTALL=true to reinstall."
        exit 0
    fi
fi

# anyio 4.15+ lazy-imports break starlette WSGI in mlflow server (/health returns 500).
# See https://anyio.readthedocs.io/en/stable/versionhistory.html#id1
ANYIO_PIN="anyio<4.15"
# SQLAlchemy 2.1+ removed FallbackAsyncAdaptedQueuePool; MLflow 3.8.x still imports it
# and dies on startup (backend store init). MLflow only declares sqlalchemy<3.
SQLALCHEMY_PIN="sqlalchemy<2.1"
# opentelemetry-api 1.46 made LoggerProvider.get_logger() keyword-only, but the
# FastAPI telemetry middleware that `mlflow server` serves through still passes
# version/logger-provider positionally, so every request (including /health)
# raises TypeError and returns 500. The server stays up but never turns healthy,
# which fails the 3.8.x/3.10.x integration cases. 0.165.1 (the fastapi MLflow's
# fastapi<1 allows) needs opentelemetry-api>=1.44, so 1.45.x still satisfies it.
# opentelemetry-sdk is pinned too: it requires an exact opentelemetry-api match.
OTEL_API_PIN="opentelemetry-api<1.46"
OTEL_SDK_PIN="opentelemetry-sdk<1.46"

if [[ -n "${REQUESTED_VERSION}" ]]; then
    uv pip install --python "${PYTHON}" "mlflow==${REQUESTED_VERSION}" \
        "${ANYIO_PIN}" "${SQLALCHEMY_PIN}" "${OTEL_API_PIN}" "${OTEL_SDK_PIN}"
else
    uv pip install --python "${PYTHON}" mlflow \
        "${ANYIO_PIN}" "${SQLALCHEMY_PIN}" "${OTEL_API_PIN}" "${OTEL_SDK_PIN}"
fi

if [ -x "${VENV_DIR}/bin/mlflow" ]; then
    # mlflow --version prints "mlflow, version X.Y.Z"; compare the package version exactly.
    MLFLOW_INSTALLED_VERSION="$(installed_mlflow_version)"
    echo "✅ MLflow installed successfully!"
    echo "   Version: ${MLFLOW_INSTALLED_VERSION}"
    if [[ -n "${REQUESTED_VERSION}" ]] && [[ "${MLFLOW_INSTALLED_VERSION}" != "${REQUESTED_VERSION}" ]]; then
        echo "❌ Error: installed MLflow version does not match requested ${REQUESTED_VERSION}"
        echo "   Got: ${MLFLOW_INSTALLED_VERSION}"
        echo "   Another install may have raced on ${VENV_DIR}; retry with the lock held."
        exit 1
    fi
    echo ""
    echo "🎉 MLflow is ready to use!"
    echo "   Run 'make start-mlflow' to start the server"
else
    echo "❌ Error: MLflow installation failed or mlflow not found in ${VENV_DIR}/bin"
    exit 1
fi
