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
PINS=("${ANYIO_PIN}" "${SQLALCHEMY_PIN}" "${OTEL_API_PIN}" "${OTEL_SDK_PIN}")

# MLflow 3.18.1+ is tested with the unpinned dependency set (anyio 4.16, sqlalchemy 2.1,
# opentelemetry 1.46) and the pinned set breaks its resolver on some runners.
# Keep the pins only for the older lines that need them.
if [[ "${REQUESTED_VERSION:-}" != "" ]]; then
    IFS='.' read -r _maj _min _patch <<< "${REQUESTED_VERSION}"
    _patch=${_patch%%[^0-9]*}
    if [[ "${_maj:-0}" -gt 3 ]] || { [[ "${_maj:-0}" -eq 3 ]] && [[ "${_min:-0}" -gt 18 ]]; } || { [[ "${_maj:-0}" -eq 3 ]] && [[ "${_min:-0}" -eq 18 ]] && [[ "${_patch:-0}" -ge 1 ]]; }; then
        PINS=()
    fi
fi

# The pin set is recorded in the venv. A venv built before a pin was added still
# holds the incompatible dependency (for example opentelemetry-api 1.46), so it
# must be reinstalled rather than reused: otherwise the install reports success
# and the server keeps returning 500 from /health.
# macOS /bin/bash is 3.2, where expanding "${PINS[@]}" on an empty array under
# set -u is a fatal unbound-variable error, so expand the pins only when there are some.
if ((${#PINS[@]})); then
    PIN_STAMP="$(printf '%s\n' "${PINS[@]}" | LC_ALL=C sort | tr '\n' ' ')"
else
    PIN_STAMP=""
fi
PIN_STAMP_FILE="${VENV_DIR}/.mlflow-pins"

# Report the installed distribution version without importing mlflow, which costs
# ~0.7s and would dominate this script when nothing needs installing. uv pip show
# exits non-zero when the package is absent, which is not an error here: an empty
# venv, the normal state on a cold CI runner, only means nothing is installed.
installed_mlflow_version() {
    uv pip show --python "${PYTHON}" mlflow 2>/dev/null | awk '/^Version:/ {print $2; exit}' || true
}

# Report whether this venv was last installed with the pins above.
pinned_dependencies_current() {
    [ -f "${PIN_STAMP_FILE}" ] && [ "$(cat "${PIN_STAMP_FILE}")" == "${PIN_STAMP}" ]
}

# The version matrix runs one case per release, so the same version is requested
# repeatedly. Skipping a satisfied install saves ~1s per repeat; a version switch
# or a changed pin set still installs. MLFLOW_FORCE_INSTALL=true reinstalls
# regardless.
if [[ -n "${REQUESTED_VERSION}" && "${MLFLOW_FORCE_INSTALL:-false}" != "true" ]]; then
    INSTALLED_VERSION="$(installed_mlflow_version)"
    if [[ "${INSTALLED_VERSION}" == "${REQUESTED_VERSION}" ]]; then
        if pinned_dependencies_current; then
            echo "✅ MLflow ${REQUESTED_VERSION} is already installed in ${VENV_DIR} with the current dependency pins; skipping install"
            echo "   Set MLFLOW_FORCE_INSTALL=true to reinstall."
            exit 0
        fi
        echo "🔁 MLflow ${REQUESTED_VERSION} in ${VENV_DIR} predates the current dependency pins; reinstalling"
    fi
fi

if [[ -n "${REQUESTED_VERSION}" ]]; then
    REQUESTED_PACKAGE="mlflow==${REQUESTED_VERSION}"
else
    REQUESTED_PACKAGE="mlflow"
fi
if ((${#PINS[@]})); then
    uv pip install --python "${PYTHON}" "${REQUESTED_PACKAGE}" "${PINS[@]}"
else
    uv pip install --python "${PYTHON}" "${REQUESTED_PACKAGE}"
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
    # Stamped last, so a raced or failed install never looks reusable to the next run.
    printf '%s' "${PIN_STAMP}" > "${PIN_STAMP_FILE}"
    echo ""
    echo "🎉 MLflow is ready to use!"
    echo "   Run 'make start-mlflow' to start the server"
else
    echo "❌ Error: MLflow installation failed or mlflow not found in ${VENV_DIR}/bin"
    exit 1
fi
