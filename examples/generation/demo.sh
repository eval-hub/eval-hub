#!/usr/bin/env bash

# Exercise the collection-generation API on an already
# deployed EvalHub kind cluster. This script does not build or deploy images.
set -Eeuo pipefail
umask 077

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
. "${REPO_ROOT}/scripts/lib/dev-runtime.sh"

KIND_CLUSTER_NAME="${KIND_CLUSTER_NAME:-evalhub-dev}"
CONTAINER_RUNTIME="${CONTAINER_RUNTIME:-}"
EVALHUB_HOST_PORT="${EVALHUB_HOST_PORT:-18443}"
KUBECONFIG_FILE="${EVALHUB_KUBECONFIG_FILE:-${XDG_CONFIG_HOME:-${HOME}/.config}/evalhub/kubeconfigs/${KIND_CLUSTER_NAME}.yaml}"
RUNTIME_STATE_FILE="${XDG_CONFIG_HOME:-${HOME}/.config}/evalhub/kubeconfigs/${KIND_CLUSTER_NAME}.runtime"
API_BASE_URL="${EVALHUB_API_BASE_URL:-https://127.0.0.1:${EVALHUB_HOST_PORT}}"
API_BASE_URL="${API_BASE_URL%/}"
GENERATION_ROUTE=/api/v1/evaluations/collections/generation
NAMESPACE=system
SERVICE_ACCOUNT=evalhub-local-service
WORK_DIR=""
CURL_CONFIG=""

log() {
  printf '[%s] [%s] %s\n' "$(date '+%Y-%m-%d %H:%M:%S%z')" "$1" "$2"
}

fail() {
  log FAIL "$1" >&2
  exit 1
}

usage() {
  cat <<'USAGE'
Usage: ./examples/generation/demo.sh REQUEST.json

Submits a dry-run collection generation to an already deployed EvalHub
kind cluster with a configured generation worker and guardrails. Polls the
returned Location for up to five minutes, prints the completed proposal,
and deletes the retained generation job. The request file must supply the
evaluation goal and a generator model endpoint reachable by the worker.

Inputs (also accepted as environment variables):
  KIND_CLUSTER_NAME             kind cluster (default: evalhub-dev)
  EVALHUB_HOST_PORT             localhost NodePort (default: 18443)
  EVALHUB_API_BASE_URL          override (HTTPS localhost only)
  EVALHUB_KUBECONFIG_FILE       private dev-deploy kubeconfig override
  CONTAINER_RUNTIME             podman or docker; defaults to the recorded
                                runtime/cluster owner
  API_TOKEN                     optional authorized token; otherwise a
                                short-lived token is minted for
                                system/evalhub-local-service

The API is accessed through the kind localhost NodePort, not port-forwarding.
The token is never printed and is removed from the environment after curl's
private temporary config is written. The service/API branch and compatible
operator endpoint/RBAC mapping must already be deployed.
USAGE
}

cleanup() {
  local status=$?
  if [[ -n "$WORK_DIR" && -d "$WORK_DIR" ]]; then
    rm -rf -- "$WORK_DIR"
  fi
  exit "$status"
}

need_command() {
  command -v "$1" >/dev/null 2>&1 || fail "Required command not found: $1"
}

validate_inputs() {
  [[ "$KIND_CLUSTER_NAME" =~ ^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$ ]] ||
    fail "Invalid kind cluster name: $KIND_CLUSTER_NAME"
  ((${#KIND_CLUSTER_NAME} <= 63)) || fail "KIND_CLUSTER_NAME must be at most 63 characters."
  [[ "$EVALHUB_HOST_PORT" =~ ^[0-9]{1,5}$ ]] &&
    ((10#$EVALHUB_HOST_PORT >= 1 && 10#$EVALHUB_HOST_PORT <= 65535)) ||
    fail "EVALHUB_HOST_PORT must be a TCP port from 1 to 65535."
  [[ "$API_BASE_URL" =~ ^https://(127\.0\.0\.1|localhost)(:[0-9]{1,5})?$ ]] ||
    fail "EVALHUB_API_BASE_URL must be an HTTPS localhost URL, for example https://127.0.0.1:18443."
}

# This is the read-only runtime policy used by dev-demo: follow a valid recorded
# owner, otherwise query the engine that actually lists this cluster.
detect_container_runtime() {
  resolve_runtime_decision query
  case "$RESOLVED_EVIDENCE" in
    explicit-invalid) fail "CONTAINER_RUNTIME must be 'podman' or 'docker'." ;;
    explicit-missing)
      need_command "$RESOLVED_RUNTIME"
      CONTAINER_RUNTIME="$RESOLVED_RUNTIME"
      ;;
    explicit-mismatch)
      log WARN "Kind cluster '$KIND_CLUSTER_NAME' was deployed with $RESOLVED_RECORDED; using the recorded runtime."
      CONTAINER_RUNTIME="$RESOLVED_RECORDED"
      ;;
    explicit-mismatch-stale|explicit-mismatch-gone)
      log WARN "The explicit runtime does not own kind cluster '$KIND_CLUSTER_NAME'; using '$RESOLVED_RUNTIME' for the read-only query."
      CONTAINER_RUNTIME="$RESOLVED_RUNTIME"
      ;;
    explicit-recorded-stale|explicit-other-owns)
      log WARN "The explicit runtime does not own kind cluster '$KIND_CLUSTER_NAME'; using its owner '$RESOLVED_OWNER' for the read-only query."
      CONTAINER_RUNTIME="$RESOLVED_OWNER"
      ;;
    recorded-stale)
      log WARN "The recorded runtime no longer lists kind cluster '$KIND_CLUSTER_NAME'; using its current owner '$RESOLVED_OWNER'."
      CONTAINER_RUNTIME="$RESOLVED_OWNER"
      ;;
    recorded-gone) CONTAINER_RUNTIME="$(canonical_runtime docker)" ;;
    owner|explicit-owned|explicit-no-owner|explicit-recorded-unverified|recorded-owned|recorded-stopped)
      CONTAINER_RUNTIME="$RESOLVED_RUNTIME"
      ;;
    no-owner) CONTAINER_RUNTIME="$(canonical_runtime docker)" ;;
    *) fail "Unhandled runtime decision: $RESOLVED_EVIDENCE" ;;
  esac
  log INFO "Using $CONTAINER_RUNTIME for kind queries."
}

check_cluster() {
  local clusters context
  clusters="$(kind_cmd get clusters 2>/dev/null)" || fail "Could not list kind clusters."
  printf '%s\n' "$clusters" | grep -Fqx -- "$KIND_CLUSTER_NAME" ||
    fail "Kind cluster '$KIND_CLUSTER_NAME' was not found. Run make dev-deploy first."
  [[ -f "$KUBECONFIG_FILE" ]] || fail "Private kubeconfig not found: $KUBECONFIG_FILE"
  context="$(kubectl --kubeconfig "$KUBECONFIG_FILE" config current-context 2>/dev/null)" ||
    fail "Could not read the current context from $KUBECONFIG_FILE"
  [[ "$context" == "kind-$KIND_CLUSTER_NAME" ]] ||
    fail "Kubeconfig context '$context' does not target kind-$KIND_CLUSTER_NAME."
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n "$NAMESPACE" rollout status \
    deployment/evalhub-local --timeout=180s >/dev/null ||
    fail "EvalHub is not Ready in namespace '$NAMESPACE'. Run make dev-deploy first."
}

check_api_health() {
  local status
  status="$(curl --silent --show-error --insecure --connect-timeout 3 --max-time 15 \
    --output "$WORK_DIR/health.json" --write-out '%{http_code}' \
    "$API_BASE_URL/api/v1/health")" || fail "Could not connect to EvalHub at $API_BASE_URL."
  [[ "$status" == 200 ]] || fail "EvalHub health endpoint returned HTTP $status."
  log PASS "EvalHub health endpoint returned HTTP 200 through the localhost NodePort."
}

get_api_token() {
  if [[ -z "${API_TOKEN:-}" ]]; then
    log INFO "Minting a short-lived API token for $NAMESPACE/$SERVICE_ACCOUNT."
    API_TOKEN="$(kubectl --kubeconfig "$KUBECONFIG_FILE" -n "$NAMESPACE" \
      create token "$SERVICE_ACCOUNT" --duration=1h 2>/dev/null)" ||
      fail "Could not mint the API token. Set API_TOKEN to a token authorized for EvalHub APIs."
  fi
  [[ "$API_TOKEN" =~ ^[-A-Za-z0-9._~+/:=]+$ ]] ||
    fail "API_TOKEN contains characters unsupported by this local demo script."
  CURL_CONFIG="$WORK_DIR/curl.conf"
  {
    printf 'header = "Authorization: Bearer %s"\n' "$API_TOKEN"
    printf 'header = "X-Tenant: system"\n'
    printf 'header = "Content-Type: application/json"\n'
  } >"$CURL_CONFIG"
  chmod 600 "$CURL_CONFIG"
  unset API_TOKEN
}

api_request() {
  local method="$1" path="$2" expected="$3" response_file="$4" body_file="${5:-}" status
  local -a args=(
    --silent --show-error --insecure --connect-timeout 5 --max-time 30
    --config "$CURL_CONFIG" --request "$method"
    --dump-header "$WORK_DIR/headers" --output "$response_file" --write-out '%{http_code}'
  )
  if [[ -n "$body_file" ]]; then
    args+=(--data-binary "@$body_file")
  fi
  status="$(curl "${args[@]}" "$API_BASE_URL$path")" ||
    fail "Request $method $path could not reach EvalHub."
  if [[ "$status" != "$expected" ]]; then
    log FAIL "Request $method $path returned HTTP $status; expected $expected." >&2
    if [[ "$status" == 403 ]]; then
      log INFO "The operator must authorize and route the generation API paths for this service image." >&2
    fi
    if [[ -s "$response_file" ]]; then
      cat "$response_file" >&2
    fi
    exit 1
  fi
}

run_generation() {
  local request_file="$1" id location state
  api_request POST "$GENERATION_ROUTE" 202 "$WORK_DIR/create.json" "$request_file"
  id="$(jq -er '.resource.id' "$WORK_DIR/create.json")" ||
    fail "POST response omitted resource.id."
  location="$(awk 'tolower($1) == "location:" { sub(/\r$/, "", $2); print $2; exit }' "$WORK_DIR/headers")"
  [[ "$id" =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ &&
     "$location" == "$GENERATION_ROUTE/$id" ]] ||
    fail "POST Location does not match the admitted generation ID."
  log PASS "Generation admitted. Polling $location."

  local deadline=$((SECONDS + 300))
  while ((SECONDS < deadline)); do
    api_request GET "$location" 200 "$WORK_DIR/poll.json"
    state="$(jq -er '.status.state' "$WORK_DIR/poll.json")" ||
      fail "GET response omitted status.state."
    case "$state" in
      pending|running) sleep 2 ;;
      completed)
        jq -e '.result' "$WORK_DIR/poll.json" || fail "Completed generation omitted its result."
        api_request DELETE "$location" 204 "$WORK_DIR/delete.json"
        [[ ! -s "$WORK_DIR/delete.json" ]] || fail "DELETE 204 response contained a body."
        api_request GET "$location" 404 "$WORK_DIR/after-delete.json"
        log PASS "Generation result was printed and the retained job was deleted."
        return
        ;;
      failed|cancelled)
        jq '.status.error // .status.state' "$WORK_DIR/poll.json" >&2
        fail "Generation reached $state. The resource remains available at $location."
        ;;
      *) fail "Unexpected generation state: $state" ;;
    esac
  done
  fail "Polling timed out. Use GET $location to check the retained job."
}

main() {
  if [[ "${1:-}" == --help || "${1:-}" == -h ]]; then
    usage
    return 0
  fi
  (($# == 1)) || fail "Provide a generation request JSON file. Run ./examples/generation/demo.sh --help."
  [[ -f "$1" && -r "$1" ]] || fail "Request file must be a readable regular file."
  validate_inputs
  for tool in kind kubectl curl jq grep awk date chmod mktemp rm sleep; do
    need_command "$tool"
  done
  detect_container_runtime
  WORK_DIR="$(mktemp -d /tmp/evalhub-generation-demo.XXXXXX)"
  trap cleanup EXIT
  log INFO "Using kind cluster '$KIND_CLUSTER_NAME' and kubeconfig '$KUBECONFIG_FILE'."
  check_cluster
  check_api_health
  get_api_token
  run_generation "$1"
}

main "$@"
