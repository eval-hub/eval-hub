#!/usr/bin/env bash

# Build local EvalHub/operator/provider images and deploy a development stack
# to a kind cluster backed by podman or Docker. Job/API behavior checks live in tests/e2e.
set -Eeuo pipefail
umask 077

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
EVALHUB_REPO="$(cd "${SCRIPT_DIR}/.." && pwd)"
EVALHUB_REPO_PARENT="$(dirname "$EVALHUB_REPO")"
KIND_CLUSTER_NAME="${KIND_CLUSTER_NAME:-evalhub-dev}"
IMAGE_TAG="${IMAGE_TAG:-kind-${KIND_CLUSTER_NAME}}"
SKIP_BUILD="${SKIP_BUILD:-false}"
AIRGAP="${AIRGAP:-false}"
ADAPTERS="${ADAPTERS:-followbench}"
GENERATION_GUARDRAILS="${GENERATION_GUARDRAILS:-}"
GENERATION_GUARDRAILS_POLICY="${GENERATION_GUARDRAILS_POLICY:-}"
GENERATION_MODEL_NAME="${GENERATION_MODEL_NAME:-qwen3:4b-instruct}"
GENERATION_MODEL_URL="${GENERATION_MODEL_URL:-}"
GENERATION_MODEL_SECRET_REF="${GENERATION_MODEL_SECRET_REF:-}"
GENERATION_OLLAMA_CONTAINER="${GENERATION_OLLAMA_CONTAINER:-evalhub-ollama}"
GENERATION_POLICY_NAME=""
GENERATION_POLICY_IMAGE=""
ADAPTER_IMAGES="${ADAPTER_IMAGES:-}"
ADAPTER_IMAGES_PLATFORM="${ADAPTER_IMAGES_PLATFORM:-}"
CONTAINER_RUNTIME="${CONTAINER_RUNTIME:-}"
EVALHUB_HOST_PORT="${EVALHUB_HOST_PORT:-18443}"
EVALHUB_NODE_PORT="${EVALHUB_NODE_PORT:-30443}"
EVALHUB_HOST_BIND_ADDRESS="${EVALHUB_HOST_BIND_ADDRESS:-127.0.0.1}"
DEV_REPO_PARENT_PATHS="${DEV_REPO_PARENT_PATHS:-${HOME}/code}"
CONTRIB_REPO=""
OPERATOR_REPO=""
LMES_REPO=""
SELECTED_ADAPTERS=()
SELECTED_ADAPTER_IMAGES=()
# "adapter=image" entries from ADAPTER_IMAGES, in the order they were given.
ADAPTER_IMAGE_OVERRIDES=()
CALICO_VERSION="v3.33.0"
KUBECONFIG_DIR="${XDG_CONFIG_HOME:-${HOME}/.config}/evalhub/kubeconfigs"
KUBECONFIG_FILE="${KUBECONFIG_DIR}/${KIND_CLUSTER_NAME}.yaml"
# The engine that backs KIND_CLUSTER_NAME is recorded next to the private
# kubeconfig, so later commands reuse it instead of probing both engines.
RUNTIME_STATE_FILE="${KUBECONFIG_DIR}/${KIND_CLUSTER_NAME}.runtime"
WORK_DIR=""
REGISTRY_NAME=""
REGISTRY_ALIAS=""
REGISTRY_PORT=""
PROXY_SOURCE=""
TEMP_REGISTRY_TAGS=()
# Image references a publish still reads from, resolved before the first tag. A
# registry destination that collides with one of them must not be tagged over
# (which would repoint it) or removed as a temporary tag (which would leave the
# later publish with a missing source).
PROTECTED_IMAGE_REFS=()
PORT_FORWARD_PID=""
KIND_CLUSTER_CREATED=false
API_HOST_ACCESS_PORT="${EVALHUB_HOST_PORT}"

# Runtime selection helpers, shared with the other dev scripts.
. "${SCRIPT_DIR}/lib/dev-runtime.sh"
# Adapter build recipes, shared with build-adapter-images so a pushed image and a
# deployed one come from the same source, Containerfile, and image name.
. "${SCRIPT_DIR}/lib/adapter-build.sh"
. "${SCRIPT_DIR}/lib/dev-generation.sh"

log() {
  printf '[%s] [%s] %s\n' "$(date '+%Y-%m-%d %H:%M:%S%z')" "$1" "$2"
}

fail() {
  log FAIL "$1" >&2
  exit 1
}

usage() {
  cat <<'USAGE'
Usage: make dev-deploy [VARIABLE=value ...]

Builds and deploys EvalHub, the operator, the local adapter images, and mock
target/judge services to a kind cluster backed by podman or Docker.
All system collections packaged by the operator are discovered automatically.
The cluster and deployment are retained. No evaluation jobs are submitted.

Inputs (also accepted as environment variables):
  KIND_CLUSTER_NAME       kind cluster to create or reuse (default: evalhub-dev)
  IMAGE_TAG               tag for all locally built images (default: kind-<cluster>)
  SKIP_BUILD=true         reuse locally built images with IMAGE_TAG for EvalHub,
                          the operator, and selected adapters
  GENERATION_GUARDRAILS     enable generation for Kind with off (dev bypass)
                           or on (required); default: no generation profile
  GENERATION_GUARDRAILS_POLICY
                           immutable guardrail policy ConfigMap manifest for on
  GENERATION_MODEL_NAME    served model ID (default: qwen3:4b-instruct)
  GENERATION_MODEL_URL     optional model API base URL; omit to discover Ollama
  GENERATION_MODEL_SECRET_REF
                           optional existing tenant generator credential Secret
  GENERATION_OLLAMA_CONTAINER
                           Ollama container name (default: evalhub-ollama)
  ADAPTERS=all             build all six curated adapter images
  ADAPTERS=<list>          comma-separated selection (default: followbench):
                          inspect, lm-evaluation-harness, lighteval, ruler, ifbench, followbench
  ADAPTER_IMAGES=<pairs>   comma-separated adapter=image pairs that supply a
                           prebuilt image for a selected adapter instead of
                           building it from source, for example
                           ADAPTER_IMAGES='inspect=quay.io/evalhub/community-inspect@sha256:...'
                           Every adapter named here must also be selected by
                           ADAPTERS. The image is pulled into the container
                           runtime when it is not present locally
                           (SKIP_BUILD=true skips the pull and requires it to be
                           present instead) and is re-tagged into the
                           cluster-local registry, so Pods keep pulling
                           localhost:<port> references. An overridden adapter
                           needs no source checkout. AIRGAP=true still works
                           because the pull happens on the host before the
                           registry push. A reference that names a local tag
                           this run builds from source
                           (localhost/evalhub/<image>:<IMAGE_TAG>) is rejected
                           with the other input checks, before the first build,
                           because that build would replace the prebuilt image.
                           SKIP_BUILD=true limits the offline behaviour to that
                           adapter image resolution: it does not make the
                           deployment offline, because a new AIRGAP=true cluster
                           downloads the pinned Calico manifest, and dev-deploy
                           still pulls the images it needs when they are absent
                           (the kind node image, docker.io/library/registry:2,
                           python:3.12-slim for the mock target, and
                           odh-kube-rbac-proxy, which arm64 clones and builds
                           from source).
  ADAPTER_IMAGES_PLATFORM=<platform>
                           platform to pull prebuilt adapter images for, for
                           example linux/amd64. It applies only to adapters in
                           ADAPTER_IMAGES. The curated community images are
                           published for linux/amd64 only, so an arm64 machine
                           needs linux/amd64 together with the podman machine's
                           qemu-user-static emulation: the adapter Pods then run
                           under emulation and are much slower. Without this
                           input a prebuilt image must match the node platform,
                           which follows the host. A locally cached image of
                           another architecture is pulled again for the
                           requested platform, so a stale cache cannot override
                           this input.
  AIRGAP=true              create/use a Calico kind cluster and deny external
                          egress from system-namespace evaluation jobs (default: false)
  CONTAINER_RUNTIME        container engine for image builds, the local registry,
                           and the kind nodes (podman or docker). Default: the
                           engine recorded for KIND_CLUSTER_NAME in
                           evalhub/kubeconfigs/<cluster>.runtime, otherwise the
                           engine that already owns the cluster, otherwise the
                           first reachable engine (podman before docker, docker
                           before podman under WSL). A record whose engine is not
                           installed is ignored, so an uninstalled engine does not
                           block the next deploy. An explicit value must match the
                           recorded engine, or own the cluster when no record
                           exists yet; otherwise the script fails instead of
                           creating a duplicate cluster and replacing its
                           kubeconfig. A record whose engine no longer runs
                           KIND_CLUSTER_NAME also fails, an explicit value
                           included, when the other engine owns that cluster, so a
                           stale record neither hides it nor gets its kubeconfig
                           replaced; one whose engine is installed but stopped
                           fails too, as unverified rather than stale, and keeps
                           the record, because a stopped engine may still own its
                           cluster. Start that engine and retry to reuse the
                           recorded cluster, or delete that cluster first and only
                           then remove the record (rm -- <cluster>.runtime) to keep
                           the other engine's cluster.
  Repeated builds use the container runtime's layer cache; the EvalHub build date is stable
  for a source commit so a no-change deploy does not rebuild Go binaries.
  Temporary localhost:<port> registry tags are removed after each successful push.
  EVALHUB_HOST_PORT       localhost API port (default: 18443)
  EVALHUB_NODE_PORT       kind NodePort for the API (default: 30443)
  EVALHUB_HOST_BIND_ADDRESS host bind address (default: 127.0.0.1; loopback only)
  DEV_REPO_PARENT_PATHS   colon-separated parent directories to search after
                          the sibling check (default: ~/code)
                          Each repo is searched as a sibling of EvalHub first,
                          then as <parent>/<repo> in the listed order.

New clusters map the API NodePort to the host port using
EVALHUB_HOST_BIND_ADDRESS. The default 127.0.0.1 binds only on loopback; use
0.0.0.0 only when access from other host interfaces is needed. Existing clusters
are reused only when their mapping matches the requested bind address and host
port; mappings cannot be changed without recreating the cluster. For registry
mirror support, a reused cluster must use a kind node image from v0.27.0 or newer.

A narrowly scoped NetworkPolicy allows the kind container network gateway to reach
the EvalHub API on port 8443. This is required because the operator's default
ingress policy otherwise blocks host requests forwarded through the NodePort.

Air-gap mode is an evaluation-pod egress simulation, not a host or whole-cluster
firewall. New clusters disable kindnet and install the pinned Calico v3.33.0 so
network policies are enforced. Existing clusters must already have Calico and
must not have kindnet; the CNI cannot be changed in place by this script.
The policy selects evaluation-job pods in namespace system; use X-Tenant: system
for test requests. It permits DNS and traffic to pods in system, including EvalHub
and the local target/judge mocks. Stage benchmark assets on a PVC before
submitting jobs. Only selected adapter images are built and wired to the local
registry. Unselected providers retain their operator-packaged image references;
in air-gap mode, those images are not guaranteed to be available for jobs.

The private kubeconfig is written under XDG_CONFIG_HOME (default ~/.config),
at evalhub/kubeconfigs/<cluster>.yaml.
Use it explicitly: KUBECONFIG=<printed-path> kubectl get pods -n system
USAGE
}

# image_ref_protected reports whether a reference is still needed as the source
# of an image this run publishes, so a destination tag that collides with it
# cannot be created or cleaned up without breaking that publish.
image_ref_protected() {
  local protected
  for protected in "${PROTECTED_IMAGE_REFS[@]}"; do
    [[ "$protected" == "$1" ]] && return 0
  done
  return 1
}

remove_temporary_registry_tag() {
  local image_ref="$1" pending
  local -a remaining=()
  if ! "$CONTAINER_RUNTIME" image rm "$image_ref" >/dev/null 2>&1; then
    log WARN "Could not remove temporary local registry tag $image_ref."
    return 0
  fi
  for pending in "${TEMP_REGISTRY_TAGS[@]}"; do
    [[ "$pending" == "$image_ref" ]] || remaining+=("$pending")
  done
  TEMP_REGISTRY_TAGS=("${remaining[@]}")
  log INFO "Removed temporary local registry tag $image_ref."
}

remove_pending_registry_tags() {
  local image_ref
  for image_ref in "${TEMP_REGISTRY_TAGS[@]}"; do
    "$CONTAINER_RUNTIME" image rm "$image_ref" >/dev/null 2>&1 || true
  done
  TEMP_REGISTRY_TAGS=()
}

cleanup() {
  local status=$?
  trap - EXIT
  remove_pending_registry_tags
  if [[ -n "$PORT_FORWARD_PID" ]]; then
    kill "$PORT_FORWARD_PID" >/dev/null 2>&1 || true
    wait "$PORT_FORWARD_PID" 2>/dev/null || true
  fi
  if [[ -n "$WORK_DIR" && -d "$WORK_DIR" ]]; then
    rm -rf -- "$WORK_DIR"
  fi
  if [[ -n "$REGISTRY_NAME" ]] && "$CONTAINER_RUNTIME" container inspect "$REGISTRY_NAME" >/dev/null 2>&1; then
    log INFO "Local registry remains running for future job pods: $REGISTRY_NAME"
  fi
  exit "$status"
}

find_repo_checkout() {
  local repo_name="$1" required_file="$2" candidate parent searched
  local -a search_parents=()
  local sibling="${EVALHUB_REPO_PARENT}/${repo_name}"
  searched="$sibling"
  if [[ -f "$sibling/$required_file" ]]; then
    printf '%s\n' "$sibling"
    return 0
  fi

  IFS=: read -r -a search_parents <<<"$DEV_REPO_PARENT_PATHS"
  for parent in "${search_parents[@]}"; do
    [[ -n "$parent" ]] || continue
    parent="${parent%/}"
    candidate="${parent}/${repo_name}"
    searched+=", $candidate"
    if [[ -f "$candidate/$required_file" ]]; then
      printf '%s\n' "$candidate"
      return 0
    fi
  done

  fail "Could not find repository '$repo_name' (requires $required_file). Searched: $searched. Set DEV_REPO_PARENT_PATHS to a colon-separated list of parent directories."
}

need_command() {
  command -v "$1" >/dev/null 2>&1 || fail "Required command not found: $1"
}

# Container runtime policy for a deploy. resolve_runtime_decision (in
# scripts/lib/dev-runtime.sh) works out which engine runs KIND_CLUSTER_NAME and
# why; this table decides what a deploy does about it. A deploy must never create
# a second cluster of the same name or replace the kubeconfig of one that is
# running, so every decision where the other engine owns the cluster fails with
# the engine to use, and an explicit value that contradicts a trusted record
# fails instead of proceeding. dev-deploy records the outcome, so the owner and
# fallback rows only run on a first deploy.
#
# A record whose engine no longer lists the cluster is stale and says so; a
# record whose engine is stopped is only unverified, because a stopped engine
# (a podman machine with its VM shut down) can still own its kind cluster and
# another cluster of the same name can exist under the other engine. The two
# fail differently on purpose: the stale record's remedy is to remove it, while
# the unverified one is kept until the user has confirmed which cluster to keep.
detect_container_runtime() {
  local runtime
  resolve_runtime_decision fallback
  if [[ "$RESOLVED_RECORD_STATE" == uninstalled ]]; then
    log WARN "Kind cluster '$KIND_CLUSTER_NAME' is recorded as $RESOLVED_RECORDED-backed in $RUNTIME_STATE_FILE, but $RESOLVED_RECORDED is not installed; ignoring the stale record and selecting another engine."
  fi
  case "$RESOLVED_EVIDENCE" in
    explicit-invalid)
      fail "CONTAINER_RUNTIME must be 'podman' or 'docker'."
      ;;
    explicit-missing)
      # use_runtime reports which engine is missing or stopped.
      use_runtime "$RESOLVED_RUNTIME" "for builds, the local registry, and kind"
      ;;
    explicit-mismatch|explicit-mismatch-stale|explicit-mismatch-gone)
      fail "Kind cluster '$KIND_CLUSTER_NAME' was deployed with $RESOLVED_RECORDED (see $RUNTIME_STATE_FILE). Unset CONTAINER_RUNTIME to reuse $RESOLVED_RECORDED, or delete that cluster and its state file before switching to $RESOLVED_RUNTIME."
      ;;
    explicit-recorded-stale|recorded-stale)
      # Both terms are only reported after the other engine listed the cluster,
      # so RESOLVED_OWNER names it: the record is stale, and removing it is the
      # remedy.
      fail "Kind cluster '$KIND_CLUSTER_NAME' is recorded as $RESOLVED_RECORDED-backed in $RUNTIME_STATE_FILE, but $RESOLVED_RECORDED no longer runs it and $RESOLVED_OWNER does. Remove the stale record (rm -- '$RUNTIME_STATE_FILE') to reuse the $RESOLVED_OWNER cluster with this script, or remove it and run 'make dev-clean CONTAINER_RUNTIME=$RESOLVED_OWNER DELETE_CLUSTER=true' to delete that cluster."
      ;;
    recorded-stopped|explicit-recorded-unverified)
      # The recorded engine is installed but not reachable, so the record cannot
      # be verified either way. An engine that lists the name proves only that a
      # cluster of that name exists under it, not that the recorded engine's
      # cluster was deleted: stopping a podman machine stops its VM, while kind
      # keeps cluster state in node containers, so the recorded cluster is
      # usually still there. Removing the record here would let a later deploy
      # record $RESOLVED_OWNER and leave that cluster untracked, so the record is
      # kept and the choice is left to the user.
      if [[ -n "$RESOLVED_OWNER" ]]; then
        fail "Kind cluster '$KIND_CLUSTER_NAME' is recorded as $RESOLVED_RECORDED-backed in $RUNTIME_STATE_FILE, but $RESOLVED_RECORDED is not reachable, so the record cannot be verified; $RESOLVED_OWNER also lists a cluster of that name, which may or may not be the recorded one. Start $RESOLVED_RECORDED and retry to reuse the recorded cluster, or, to keep the $RESOLVED_OWNER cluster instead, delete the $RESOLVED_RECORDED one first (start $RESOLVED_RECORDED and run 'make dev-clean CONTAINER_RUNTIME=$RESOLVED_RECORDED DELETE_CLUSTER=true'), and only then remove the record if it is still there (rm -f -- '$RUNTIME_STATE_FILE'). The record is left in place so a stopped $RESOLVED_RECORDED cluster cannot be left untracked."
      fi
      fail "Kind cluster '$KIND_CLUSTER_NAME' is recorded as $RESOLVED_RECORDED-backed in $RUNTIME_STATE_FILE, but $RESOLVED_RECORDED is not reachable, so the record cannot be verified. Start $RESOLVED_RECORDED and retry; remove the record (rm -- '$RUNTIME_STATE_FILE') only once you have confirmed that cluster is gone."
      ;;
    explicit-other-owns)
      fail "Kind cluster '$KIND_CLUSTER_NAME' exists under $RESOLVED_OWNER, not $RESOLVED_RUNTIME. Unset CONTAINER_RUNTIME to reuse the engine that owns the cluster, or set CONTAINER_RUNTIME=$RESOLVED_OWNER."
      ;;
    recorded-owned|recorded-gone)
      log INFO "Kind cluster '$KIND_CLUSTER_NAME' was deployed with $RESOLVED_RUNTIME (see $RUNTIME_STATE_FILE)."
      use_runtime "$RESOLVED_RUNTIME" "for builds, the local registry, and kind"
      ;;
    owner)
      log INFO "Kind cluster '$KIND_CLUSTER_NAME' already exists under $RESOLVED_RUNTIME; using $RESOLVED_RUNTIME to reuse that cluster."
      use_runtime "$RESOLVED_RUNTIME" "for builds, the local registry, and kind"
      ;;
    no-owner)
      runtime="$(first_reachable_runtime)" ||
        fail "Neither podman nor docker is reachable. Install podman (or docker) and make sure it is running."
      use_runtime "$runtime" "for builds, the local registry, and kind"
      ;;
    explicit-owned|explicit-no-owner)
      use_runtime "$RESOLVED_RUNTIME" "for builds, the local registry, and kind"
      ;;
    *)
      fail "Unhandled runtime decision: $RESOLVED_EVIDENCE"
      ;;
  esac
}

trim_whitespace() {
  local value="$1"
  value="${value#"${value%%[![:space:]]*}"}"
  value="${value%"${value##*[![:space:]]}"}"
  printf '%s' "$value"
}

# adapter_selected reports whether an adapter is already in the selection, so a
# duplicated ADAPTERS entry fails instead of building the same image twice.
#
# The loop is indexed rather than `for selected in "${SELECTED_ADAPTERS[@]}"`
# because it runs before the first entry is recorded: bash 3.2, which is what a
# stock macOS `/bin/bash` provides, treats an empty `"${array[@]}"` as an unbound
# variable under `set -u`, so the selection would abort on its first adapter.
adapter_selected() {
  local index
  for ((index = 0; index < ${#SELECTED_ADAPTERS[@]}; index++)); do
    [[ "${SELECTED_ADAPTERS[${index}]}" == "$1" ]] && return 0
  done
  return 1
}

# adapter_override_image prints the prebuilt image ADAPTER_IMAGES supplies for an
# adapter, or nothing when dev-deploy has to build it from source.
adapter_override_image() {
  local entry
  ((${#ADAPTER_IMAGE_OVERRIDES[@]})) || return 0
  for entry in "${ADAPTER_IMAGE_OVERRIDES[@]}"; do
    if [[ "${entry%%=*}" == "$1" ]]; then
      printf '%s' "${entry#*=}"
      return 0
    fi
  done
  return 0
}

# adapter_build_required reports whether dev-deploy must build an adapter image:
# the adapter is selected and no ADAPTER_IMAGES override supplies it.
adapter_build_required() {
  adapter_selected "$1" || return 1
  [[ -z "$(adapter_override_image "$1")" ]]
}

# contrib_adapter_build_required reports whether any adapter still to be built
# lives in the eval-hub-contrib checkout, so a deployment that supplies every
# selected contrib adapter prebuilt needs no contrib checkout at all.
contrib_adapter_build_required() {
  local adapter
  for adapter in inspect followbench lighteval ruler ifbench; do
    adapter_build_required "$adapter" && return 0
  done
  return 1
}

# validate_image_reference accepts a reference in the grammar the container
# runtime parses, [registry[:port]/]repository[:tag][@digest], so a structurally
# invalid form (a trailing colon with no tag, an empty path element, an empty
# digest) is rejected during input validation instead of surfacing after the core
# builds have started. It keeps the character restrictions the rest of the script
# relies on: the value must not be empty, must not start with a dash (which the
# runtime would read as an option), and may not carry shell metacharacters. Valid
# registry ports, tags, and digests are preserved.
validate_image_reference() {
  local reference="$1"
  local domain='[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*(:[0-9]+)?'
  local component='[a-z0-9]+(([._]|__|-+)[a-z0-9]+)*'
  local repository="${component}(/${component})*"
  local tag='[A-Za-z0-9_][A-Za-z0-9._-]{0,127}'
  local digest='[A-Za-z][A-Za-z0-9]*(:[A-Za-z0-9=_-]+)+'
  [[ "$reference" =~ ^[A-Za-z0-9][A-Za-z0-9._:/@+-]*$ ]] || return 1
  [[ "$reference" =~ ^(${domain}/)?${repository}(:${tag})?(@${digest})?$ ]]
}

parse_adapters() {
  local requested adapter
  local -a requested_adapters=()

  ADAPTERS="$(trim_whitespace "$ADAPTERS")"
  if [[ "$ADAPTERS" == all ]]; then
    # The curated list and its order live in lib/adapter-build.sh, so a deploy
    # and a push never disagree about which adapters the whole set is.
    while IFS= read -r adapter; do
      requested_adapters+=("$adapter")
    done < <(curated_adapters)
  else
    [[ -n "$ADAPTERS" ]] || fail "ADAPTERS must be 'all' or a comma-separated list of supported adapters."
    IFS=, read -r -a requested_adapters <<<"$ADAPTERS"
  fi

  SELECTED_ADAPTERS=()
  SELECTED_ADAPTER_IMAGES=()
  for requested in "${requested_adapters[@]}"; do
    adapter="$(trim_whitespace "$requested")"
    case "$adapter" in
      "") fail "ADAPTERS contains an empty entry. Use one or more supported adapter names." ;;
      *) curated_adapter_supported "$adapter" ||
        fail "Unsupported adapter '$adapter' in ADAPTERS. Supported values: $(curated_adapter_list)." ;;
    esac
    adapter_selected "$adapter" && fail "ADAPTERS contains duplicate entry '$adapter'."
    SELECTED_ADAPTERS+=("$adapter")
    SELECTED_ADAPTER_IMAGES+=("$(adapter_image_name "$adapter")")
  done
}

# parse_adapter_images validates ADAPTER_IMAGES and records the overrides. An
# override must name a selected adapter: silently ignoring it would deploy the
# image dev-deploy built while the caller expected the prebuilt one.
parse_adapter_images() {
  local entry adapter image
  local -a requested=()

  ADAPTER_IMAGE_OVERRIDES=()
  ADAPTER_IMAGES="$(trim_whitespace "$ADAPTER_IMAGES")"
  [[ -n "$ADAPTER_IMAGES" ]] || return 0
  # `read` consumes a single line, so an embedded newline would silently drop
  # every pair after it and the adapters it names would be built from source
  # instead of using the supplied image. Reject the value before any build.
  [[ "$ADAPTER_IMAGES" != *$'\n'* ]] ||
    fail "ADAPTER_IMAGES must be a single line of adapter=image pairs: embedded newlines are not accepted, because only the first line is read. Join the pairs with commas."

  IFS=, read -r -a requested <<<"$ADAPTER_IMAGES"
  for entry in "${requested[@]}"; do
    entry="$(trim_whitespace "$entry")"
    [[ -n "$entry" ]] || fail "ADAPTER_IMAGES contains an empty entry. Use adapter=image pairs."
    [[ "$entry" == *=* ]] || fail "ADAPTER_IMAGES entry '$entry' is not an adapter=image pair."
    adapter="$(trim_whitespace "${entry%%=*}")"
    image="$(trim_whitespace "${entry#*=}")"
    adapter_selected "$adapter" ||
      fail "ADAPTER_IMAGES names '$adapter', which ADAPTERS does not select (${SELECTED_ADAPTERS[*]}). Add it to ADAPTERS or drop the override."
    [[ -n "$image" ]] || fail "ADAPTER_IMAGES entry '$adapter' has an empty image reference."
    validate_image_reference "$image" ||
      fail "ADAPTER_IMAGES entry '$adapter' has an invalid image reference: $image. Use [registry[:port]/]repository[:tag][@digest], with a tag after a colon."
    [[ -z "$(adapter_override_image "$adapter")" ]] ||
      fail "ADAPTER_IMAGES contains duplicate entry '$adapter'."
    ADAPTER_IMAGE_OVERRIDES+=("$adapter=$image")
  done
}

# validate_adapter_image_tag_collisions rejects an ADAPTER_IMAGES override that
# names a local tag this run's own source build writes. build_images runs before
# publish_images, so such a build would replace the prebuilt image first and the
# override's adapter would be published, and recorded in the manifest, with the
# image built for another adapter. Running this with the other input validation
# means the conflict is reported before the first build starts. An override that
# names its own adapter's tag is not a conflict: that adapter is not built from
# source, and tag_and_push keeps the tag rather than re-tagging or removing it.
validate_adapter_image_tag_collisions() {
  local adapter name entry image owner index
  local -a built_refs=()
  local -a built_owners=()

  ((${#ADAPTER_IMAGE_OVERRIDES[@]})) || return 0
  # SKIP_BUILD=true builds nothing, so no local tag is replaced; the images it
  # reuses are verified instead of built.
  [[ "$SKIP_BUILD" != true ]] || return 0

  built_refs=("$(image_ref eval-hub)" "$(image_ref trustyai-service-operator)")
  built_owners=(eval-hub trustyai-service-operator)
  for adapter in "${SELECTED_ADAPTERS[@]}"; do
    adapter_build_required "$adapter" || continue
    name="$(adapter_image_name "$adapter")"
    built_refs+=("$(image_ref "$name")")
    built_owners+=("$adapter")
  done

  for entry in "${ADAPTER_IMAGE_OVERRIDES[@]}"; do
    image="${entry#*=}"
    for index in "${!built_refs[@]}"; do
      [[ "$image" == "${built_refs[$index]}" ]] || continue
      owner="${built_owners[$index]}"
      fail "ADAPTER_IMAGES entry '${entry%%=*}' uses $image, the local tag this deployment builds ($owner) from source. That build would replace the prebuilt image before it is published, so the adapter would be deployed with the built image. Use a distinct tag for the override, or drop '$owner' from ADAPTERS."
    done
  done
}

validate_inputs() {
  case "$SKIP_BUILD" in true|false) ;; *) fail "SKIP_BUILD must be true or false." ;; esac
  case "$AIRGAP" in true|false) ;; *) fail "AIRGAP must be true or false." ;; esac
  validate_generation_inputs
  parse_adapters
  parse_adapter_images
  validate_adapter_image_tag_collisions
  ADAPTER_IMAGES_PLATFORM="$(trim_whitespace "$ADAPTER_IMAGES_PLATFORM")"
  if [[ -n "$ADAPTER_IMAGES_PLATFORM" ]]; then
    [[ "$ADAPTER_IMAGES_PLATFORM" =~ ^linux/[a-z0-9_]+$ ]] ||
      fail "ADAPTER_IMAGES_PLATFORM must be a platform such as linux/amd64."
    ((${#ADAPTER_IMAGE_OVERRIDES[@]})) ||
      fail "ADAPTER_IMAGES_PLATFORM is set but ADAPTER_IMAGES supplies no prebuilt image; it applies only to adapters in ADAPTER_IMAGES."
  fi
  [[ "$KIND_CLUSTER_NAME" =~ ^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$ ]] ||
    fail "Invalid kind cluster name: $KIND_CLUSTER_NAME"
  ((${#KIND_CLUSTER_NAME} <= 63)) || fail "KIND_CLUSTER_NAME must be at most 63 characters."
  [[ "$IMAGE_TAG" =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$ ]] ||
    fail "IMAGE_TAG must be 1-128 characters and contain only letters, digits, underscores, dots, or hyphens."
  [[ "$EVALHUB_HOST_PORT" =~ ^[0-9]{1,5}$ ]] &&
    ((10#$EVALHUB_HOST_PORT >= 1 && 10#$EVALHUB_HOST_PORT <= 65535)) ||
    fail "EVALHUB_HOST_PORT must be a TCP port from 1 to 65535."
  [[ "$EVALHUB_NODE_PORT" =~ ^[0-9]{1,5}$ ]] &&
    ((10#$EVALHUB_NODE_PORT >= 30000 && 10#$EVALHUB_NODE_PORT <= 32767)) ||
    fail "EVALHUB_NODE_PORT must be a Kubernetes NodePort from 30000 to 32767."
  case "$EVALHUB_HOST_BIND_ADDRESS" in
    0.0.0.0|127.0.0.1) ;;
    *) fail "EVALHUB_HOST_BIND_ADDRESS must be 0.0.0.0 or 127.0.0.1." ;;
  esac
}

check_prerequisites() {
  local tool
  for tool in kind kubectl git curl openssl python3 awk sed grep base64 cp mktemp tr env cksum sort uname; do
    need_command "$tool"
  done
  if [[ -n "$GENERATION_GUARDRAILS" ]]; then
    need_command jq
  fi
  detect_container_runtime
  log PASS "$CONTAINER_RUNTIME is reachable; it will build images and back kind."
  log INFO "$(kind version 2>&1 | head -n 1)"
  log INFO "$(kubectl version --client 2>&1 | head -n 1)"
}

check_repository() {
  local label="$1" path="$2" required="$3" override="${4:-}"
  if [[ ! -d "$path" ]]; then
    if [[ -n "$override" ]]; then
      fail "$label checkout was not found at $path. Set $override to its checkout path."
    fi
    fail "$label checkout was not found at $path."
  fi
  [[ -f "$path/$required" ]] || fail "$label checkout is missing $required: $path"
  log INFO "$label source: $path ($(git -C "$path" branch --show-current 2>/dev/null || printf 'detached HEAD'))"
  if [[ -n "$(git -C "$path" status --porcelain 2>/dev/null || true)" ]]; then
    log INFO "$label has local changes; the image build will use the current working tree."
  fi
}

preflight_existing_airgap_cluster() {
  local preflight_kubeconfig
  [[ "$AIRGAP" == true ]] || return 0
  if ! kind_cmd get clusters 2>/dev/null | grep -Fqx -- "$KIND_CLUSTER_NAME"; then
    return 0
  fi

  preflight_kubeconfig="$WORK_DIR/airgap-preflight.kubeconfig"
  kind_cmd export kubeconfig --name "$KIND_CLUSTER_NAME" --kubeconfig "$preflight_kubeconfig" >/dev/null
  if kubectl --kubeconfig "$preflight_kubeconfig" -n kube-system get daemonset kindnet >/dev/null 2>&1; then
    fail "Existing kind cluster '$KIND_CLUSTER_NAME' uses kindnet, which does not enforce NetworkPolicy. Use a new cluster name or delete and recreate it with AIRGAP=true."
  fi
  kubectl --kubeconfig "$preflight_kubeconfig" -n kube-system get daemonset calico-node >/dev/null 2>&1 ||
    fail "Existing kind cluster '$KIND_CLUSTER_NAME' has no Calico CNI. Use a new cluster name or delete and recreate it with AIRGAP=true."
  log PASS "Existing cluster has Calico and can enforce the air-gap egress policy."
}

ensure_calico_cni() {
  local manifest_url
  if kubectl --kubeconfig "$KUBECONFIG_FILE" -n kube-system get daemonset calico-node >/dev/null 2>&1; then
    if kubectl --kubeconfig "$KUBECONFIG_FILE" -n kube-system get daemonset kindnet >/dev/null 2>&1; then
      fail "Cluster '$KIND_CLUSTER_NAME' has both Calico and kindnet. Recreate it with AIRGAP=true so Calico is the only CNI."
    fi
    log INFO "Using the existing Calico CNI in kind cluster '$KIND_CLUSTER_NAME'."
  else
    [[ "$KIND_CLUSTER_CREATED" == true ]] ||
      fail "Existing cluster '$KIND_CLUSTER_NAME' has no Calico CNI. Use a new cluster name or delete and recreate it with AIRGAP=true."
    manifest_url="https://raw.githubusercontent.com/projectcalico/calico/${CALICO_VERSION}/manifests/calico.yaml"
    log INFO "Installing Calico ${CALICO_VERSION} into the new kind cluster."
    curl --fail --location --silent --show-error "$manifest_url" -o "$WORK_DIR/calico.yaml" ||
      fail "Could not download the pinned Calico manifest from $manifest_url."
    kubectl --kubeconfig "$KUBECONFIG_FILE" create -f "$WORK_DIR/calico.yaml" ||
      fail "Could not install Calico into kind cluster '$KIND_CLUSTER_NAME'."
  fi

  kubectl --kubeconfig "$KUBECONFIG_FILE" -n kube-system rollout status \
    daemonset/calico-node --timeout=300s || fail "Calico node agents did not become Ready."
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n kube-system rollout status \
    deployment/calico-kube-controllers --timeout=300s || fail "Calico controllers did not become Ready."
  log PASS "Calico is Ready and kind NetworkPolicy enforcement is available."
}

# Restart kind node containers that were stopped (for example after a podman
# machine or host reboot) so that kind exec/export operations against the reused
# cluster do not fail with "can only create exec sessions on running containers".
ensure_kind_nodes_running() {
  local node state control_plane host_port deadline
  local started="false"
  while IFS= read -r node; do
    [[ -n "$node" ]] || continue
    state="$("$CONTAINER_RUNTIME" container inspect --format '{{.State.Status}}' "$node" 2>/dev/null || true)"
    [[ -n "$state" ]] || fail "Could not inspect kind node container $node."
    if [[ "$state" != running ]]; then
      log INFO "Starting stopped kind node container: $node"
      "$CONTAINER_RUNTIME" container start "$node" >/dev/null ||
        fail "Could not start kind node container $node."
      started="true"
    fi
  done < <("$CONTAINER_RUNTIME" ps -a \
    --filter "label=io.x-k8s.kind.cluster=$KIND_CLUSTER_NAME" --format '{{.Names}}')
  [[ "$started" == true ]] || return 0
  control_plane="$("$CONTAINER_RUNTIME" ps -a \
    --filter "label=io.x-k8s.kind.cluster=$KIND_CLUSTER_NAME" \
    --filter "label=io.x-k8s.kind.role=control-plane" --format '{{.Names}}' | head -n 1)"
  [[ -n "$control_plane" ]] || fail "No control-plane container found for kind cluster $KIND_CLUSTER_NAME."
  host_port="$("$CONTAINER_RUNTIME" port "$control_plane" 6443/tcp 2>/dev/null |
    sed -n 's/^127\.0\.0\.1:\([0-9][0-9]*\)$/\1/p' | head -n 1)"
  [[ "$host_port" =~ ^[0-9]+$ ]] ||
    fail "Could not find the published 6443 port for control-plane container $control_plane."
  log INFO "Waiting for the restarted control-plane API server on 127.0.0.1:${host_port}."
  deadline=$((SECONDS + 180))
  until curl --fail --silent --show-error --max-time 5 --insecure \
      "https://127.0.0.1:${host_port}/readyz" >/dev/null 2>&1; do
    ((SECONDS < deadline)) ||
      fail "The restarted control-plane API server did not become ready within 180 seconds."
    sleep 5
  done
  log PASS "Restarted kind node containers are running and the API server is ready."
}

ensure_cluster() {
  local node mapping kind_config networking_config
  mkdir -p -- "$KUBECONFIG_DIR"
  [[ ! -L "$KUBECONFIG_FILE" ]] || fail "Refusing to overwrite kubeconfig symlink: $KUBECONFIG_FILE"
  if [[ -e "$KUBECONFIG_FILE" ]]; then
    local existing_context
    existing_context="$(kubectl --kubeconfig "$KUBECONFIG_FILE" config current-context 2>/dev/null || true)"
    [[ "$existing_context" == "kind-$KIND_CLUSTER_NAME" ]] ||
      fail "Kubeconfig path already exists but is not for kind-$KIND_CLUSTER_NAME: $KUBECONFIG_FILE"
  fi
  if kind_cmd get clusters 2>/dev/null | grep -Fqx -- "$KIND_CLUSTER_NAME"; then
    log INFO "Reusing existing kind cluster: $KIND_CLUSTER_NAME"
    ensure_kind_nodes_running
    kind_cmd export kubeconfig --name "$KIND_CLUSTER_NAME" --kubeconfig "$KUBECONFIG_FILE"
  else
    log INFO "Creating ${CONTAINER_RUNTIME}-backed kind cluster: $KIND_CLUSTER_NAME"
    kind_config="$WORK_DIR/kind-cluster.yaml"
    networking_config=""
    if [[ "$AIRGAP" == true ]]; then
      networking_config=$'networking:\n  disableDefaultCNI: true\n  podSubnet: "192.168.0.0/16"\n'
    fi
    cat >"$kind_config" <<YAML
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
${networking_config}
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry]
      config_path = "/etc/containerd/certs.d"
nodes:
  - role: control-plane
    extraPortMappings:
      - containerPort: $EVALHUB_NODE_PORT
        hostPort: $EVALHUB_HOST_PORT
        listenAddress: $EVALHUB_HOST_BIND_ADDRESS
        protocol: TCP
YAML
    kind_cmd create cluster --name "$KIND_CLUSTER_NAME" --config "$kind_config" \
      --kubeconfig "$KUBECONFIG_FILE" --wait 180s --retain
    KIND_CLUSTER_CREATED=true
  fi
  chmod 600 "$KUBECONFIG_FILE"
  record_runtime
  if [[ "$AIRGAP" == true ]]; then
    ensure_calico_cni
  fi
  kubectl --kubeconfig "$KUBECONFIG_FILE" wait --for=condition=Ready nodes --all --timeout=180s
  kubectl --kubeconfig "$KUBECONFIG_FILE" get nodes
  local found_mapping="" existing_mappings=""
  while IFS= read -r node; do
    [[ -n "$node" ]] || continue
    mapping="$("$CONTAINER_RUNTIME" port "$node" "${EVALHUB_NODE_PORT}/tcp" 2>/dev/null || true)"
    [[ -n "$existing_mappings" || -z "$mapping" ]] || existing_mappings="$mapping"
    mapping="$(printf '%s\n' "$mapping" | awk -v bind_address="${EVALHUB_HOST_BIND_ADDRESS}:" 'index($0, bind_address) == 1 {print; exit}')"
    if [[ -n "$mapping" ]]; then
      found_mapping="$mapping"
      API_HOST_ACCESS_PORT="${mapping##*:}"
      break
    fi
  done < <(kind_cmd get nodes --name "$KIND_CLUSTER_NAME")
  if [[ -n "$found_mapping" ]]; then
    log PASS "EvalHub NodePort is mapped at ${found_mapping}."
  else
    if [[ -n "$existing_mappings" ]]; then
      fail "Existing kind cluster maps NodePort $EVALHUB_NODE_PORT at '${existing_mappings}', but this run expects '${EVALHUB_HOST_BIND_ADDRESS}:${EVALHUB_HOST_PORT}'. Port mappings are fixed at cluster creation; recreate the cluster to apply the requested mapping."
    fi
    fail "Kind cluster did not publish NodePort $EVALHUB_NODE_PORT at ${EVALHUB_HOST_BIND_ADDRESS}:${EVALHUB_HOST_PORT}."
  fi
  log PASS "kind cluster API is reachable and its nodes are Ready."
}

image_ref() {
  printf 'localhost/evalhub/%s:%s' "$1" "$IMAGE_TAG"
}

build_image() {
  local name="$1" context="$2" dockerfile="$3" target_arch="$4"
  local image build_date
  image="$(image_ref "$name")"
  [[ -f "$dockerfile" ]] || fail "Containerfile not found: $dockerfile"
  log INFO "Building $image from $context"
  case "$name" in
    eval-hub)
      # A stable source timestamp keeps repeated local deployments from
      # invalidating the Go build layers solely because the wall clock changed.
      build_date="$(git -C "$EVALHUB_REPO" show -s --format=%cI HEAD)"
      "$CONTAINER_RUNTIME" build --platform "linux/${target_arch}" \
        --build-arg "TARGETARCH=${target_arch}" \
        --build-arg BUILD_NUMBER=kind-local \
        --build-arg "BUILD_DATE=${build_date}" \
        --build-arg "GIT_HASH=$(git -C "$EVALHUB_REPO" rev-parse --short HEAD)" \
        --tag "$image" --file "$dockerfile" "$context"
      ;;
    trustyai-service-operator)
      "$CONTAINER_RUNTIME" build --platform "linux/${target_arch}" \
        --build-arg TARGETOS=linux --build-arg "TARGETARCH=${target_arch}" \
        --build-arg CI_CONTAINER_VERSION=kind-local \
        --tag "$image" --file "$dockerfile" "$context"
      ;;
    *)
      "$CONTAINER_RUNTIME" build --platform "linux/${target_arch}" --tag "$image" --file "$dockerfile" "$context"
      ;;
  esac
  log PASS "Built $image"
}

# require_local_image fails unless the host engine already has an image, so
# SKIP_BUILD=true never pulls the image it guards.
require_local_image() {
  local image="$1"
  "$CONTAINER_RUNTIME" image inspect "$image" >/dev/null 2>&1 || fail "Required local image is missing: $image"
  log PASS "Found $image"
}

# adapter_source_image prints the host-engine image dev-deploy publishes for an
# adapter: the ADAPTER_IMAGES override when one is given, otherwise the local tag
# built from source. Publishing uses the same registry path either way, so the
# rendered provider ConfigMaps, the recorded manifest, and the e2e image checks
# are identical for built and prebuilt adapters.
adapter_source_image() {
  local adapter="$1" source
  source="$(adapter_override_image "$adapter")"
  if [[ -n "$source" ]]; then
    printf '%s' "$source"
    return 0
  fi
  image_ref "$(adapter_image_name "$adapter")"
}

# platform_arch prints the architecture a linux/<arch> platform selects, or
# nothing when no platform was requested. validate_inputs restricts the value to
# ^linux/[a-z0-9_]+$, so stripping the prefix is exact.
platform_arch() {
  [[ -n "${1:-}" ]] || return 0
  printf '%s' "${1#linux/}"
}

# cached_image_arch prints the architecture of an image the container runtime
# already holds, or nothing when it cannot report one.
cached_image_arch() {
  local image="$1" arch
  arch="$("$CONTAINER_RUNTIME" image inspect --format '{{.Architecture}}' "$image" 2>/dev/null || true)"
  trim_whitespace "$arch"
}

# load_adapter_image makes a prebuilt adapter image available without building
# it. The pull runs on the host engine, before publish_images pushes into the
# cluster-local registry, so AIRGAP=true (which denies egress from evaluation
# pods only) still deploys. SKIP_BUILD=true skips the pull and fails for a
# missing image instead.
#
# PLATFORM pulls that platform instead of the host's. The curated community
# images are published for linux/amd64 only, so an arm64 machine needs
# ADAPTER_IMAGES_PLATFORM=linux/amd64 and the podman machine's qemu-user-static:
# NODE_ARCH then reports that the Pods run under emulation instead of leaving a
# silent, very slow deployment.
#
# A cached reference holds whichever variant was pulled last, so an explicit
# PLATFORM it does not match pulls the requested variant: without that, an arm64
# machine with a cached arm64 image would quietly deploy the cached one, ignore
# the request, and not warn either, because the cached architecture matches the
# nodes.
load_adapter_image() {
  local adapter="$1" image="$2" platform="${3:-}" node_arch="${4:-}"
  local actual requested
  local pull_required=false
  local -a pull_args=(image pull)
  requested="$(platform_arch "$platform")"
  if "$CONTAINER_RUNTIME" image inspect "$image" >/dev/null 2>&1; then
    actual="$(cached_image_arch "$image")"
    if [[ -n "$requested" && -n "$actual" && "$actual" != "$requested" ]]; then
      log INFO "Cached prebuilt $adapter image $image is linux/$actual, not the requested $platform; pulling $platform to replace it."
      pull_required=true
    else
      log PASS "Found prebuilt $adapter image $image"
    fi
  else
    pull_required=true
  fi
  if [[ "$pull_required" == true ]]; then
    [[ -z "$platform" ]] || pull_args+=(--platform "$platform")
    log INFO "Pulling prebuilt $adapter image $image${platform:+ for $platform} instead of building it."
    "$CONTAINER_RUNTIME" "${pull_args[@]}" "$image" ||
      fail "Could not pull prebuilt $adapter image: $image. If the image is not published for this machine's architecture, set ADAPTER_IMAGES_PLATFORM=linux/amd64 to run it under emulation (the podman machine provides qemu-user-static), or drop '$adapter' from ADAPTER_IMAGES so dev-deploy builds it from source."
    log PASS "Loaded prebuilt $adapter image $image"
  fi
  if [[ -n "$node_arch" ]]; then
    actual="$(cached_image_arch "$image")"
    if [[ -n "$actual" && "$actual" != "$node_arch" ]]; then
      log WARN "Prebuilt $adapter image $image is linux/$actual but the kind nodes are linux/$node_arch: its Pods run under emulation and are much slower."
    fi
  fi
}

build_images() {
  local target_arch name adapter
  local -a core_images=(eval-hub trustyai-service-operator)
  case "$(uname -m)" in
    x86_64) target_arch=amd64 ;;
    aarch64|arm64) target_arch=arm64 ;;
    *) fail "Unsupported build architecture: $(uname -m)" ;;
  esac
  if [[ "$SKIP_BUILD" == true ]]; then
    log INFO "SKIP_BUILD=true; verifying core and selected adapter image tags exist locally."
    for name in "${core_images[@]}"; do
      require_local_image "$(image_ref "$name")"
    done
    for adapter in "${SELECTED_ADAPTERS[@]}"; do
      require_local_image "$(adapter_source_image "$adapter")"
    done
    return
  fi

  build_image eval-hub "$EVALHUB_REPO" "$EVALHUB_REPO/Containerfile" "$target_arch"
  build_image trustyai-service-operator "$OPERATOR_REPO" \
    "$OPERATOR_REPO/Dockerfile" "$target_arch"
  for adapter in "${SELECTED_ADAPTERS[@]}"; do
    if [[ -n "$(adapter_override_image "$adapter")" ]]; then
      load_adapter_image "$adapter" "$(adapter_source_image "$adapter")" \
        "$ADAPTER_IMAGES_PLATFORM" "$target_arch"
      continue
    fi
    # The source path, Containerfile, and image name of each adapter come from
    # lib/adapter-build.sh, which build-adapter-images also uses, so a pushed
    # image is the image this deploy would have built.
    build_adapter_image "$adapter" "$target_arch" "$(image_ref "$(adapter_image_name "$adapter")")"
  done
}

registry_image() {
  printf 'localhost:%s/evalhub/%s:%s' "$REGISTRY_PORT" "$1" "$IMAGE_TAG"
}

tag_and_push() {
  local source="$1" destination="$2"
  "$CONTAINER_RUNTIME" image inspect "$source" >/dev/null 2>&1 || fail "Image missing before registry push: $source"
  if [[ "$source" == "$destination" ]]; then
    # A same-reference publish keeps the caller's tag: tagging it again is
    # redundant, and removing it would delete the local image a later
    # SKIP_BUILD=true deployment verifies.
    log INFO "Publishing $destination from the same local reference; keeping the tag."
  elif image_ref_protected "$destination"; then
    # Tagging here would repoint the reference and the post-push cleanup would
    # remove it, either of which breaks the adapter that still needs it, so
    # refuse instead of publishing a wrong or missing image.
    fail "Cannot publish $destination from $source: $destination is still needed as the source image of another adapter. ADAPTER_IMAGES must not reference a registry destination this deployment publishes to (localhost:<port>/evalhub/<image>:<IMAGE_TAG>); change or drop that override."
  else
    "$CONTAINER_RUNTIME" image tag "$source" "$destination"
    TEMP_REGISTRY_TAGS+=("$destination")
  fi
  # The local registry serves plain HTTP. Docker's daemon implicitly trusts
  # localhost registries; podman requires an explicit TLS opt-out for them.
  if [[ "$CONTAINER_RUNTIME" == "podman" ]]; then
    "$CONTAINER_RUNTIME" image push --tls-verify=false "$destination"
  else
    "$CONTAINER_RUNTIME" image push "$destination"
  fi
  [[ "$source" == "$destination" ]] || remove_temporary_registry_tag "$destination"
}

ensure_registry() {
  local alias network_json port_mapping attempt
  REGISTRY_NAME="evalhub-registry-${KIND_CLUSTER_NAME}"
  alias="evalhub-reg-$(printf '%s' "$KIND_CLUSTER_NAME" | cksum | awk '{print $1}')"
  REGISTRY_ALIAS="$alias"
  "$CONTAINER_RUNTIME" network inspect kind >/dev/null 2>&1 || fail "Container network 'kind' does not exist in $CONTAINER_RUNTIME. Confirm the named cluster was created by $CONTAINER_RUNTIME-backed kind."

  if "$CONTAINER_RUNTIME" container inspect "$REGISTRY_NAME" >/dev/null 2>&1; then
    local owner
    owner="$("$CONTAINER_RUNTIME" container inspect --format '{{ index .Config.Labels "io.evalhub.dev.cluster" }}' "$REGISTRY_NAME" 2>/dev/null || true)"
    if [[ -z "$owner" ]]; then
      owner="$("$CONTAINER_RUNTIME" container inspect --format '{{ index .Config.Labels "io.evalhub.kind-cluster" }}' "$REGISTRY_NAME" 2>/dev/null || true)"
    fi
    [[ "$owner" == "$KIND_CLUSTER_NAME" ]] || fail "Container $REGISTRY_NAME exists but is not marked as this script's registry."
    [[ "$("$CONTAINER_RUNTIME" container inspect --format '{{.State.Status}}' "$REGISTRY_NAME")" == running ]] ||
      "$CONTAINER_RUNTIME" container start "$REGISTRY_NAME" >/dev/null
  else
    "$CONTAINER_RUNTIME" image inspect docker.io/library/registry:2 >/dev/null 2>&1 || "$CONTAINER_RUNTIME" image pull docker.io/library/registry:2
    "$CONTAINER_RUNTIME" run --detach --name "$REGISTRY_NAME" \
      --label "io.evalhub.dev.cluster=${KIND_CLUSTER_NAME}" \
      --restart unless-stopped --publish 127.0.0.1::5000 docker.io/library/registry:2
  fi

  network_json="$("$CONTAINER_RUNTIME" container inspect --format '{{json .NetworkSettings.Networks}}' "$REGISTRY_NAME")"
  if [[ "$network_json" != *'"kind":'* ]]; then
    "$CONTAINER_RUNTIME" network connect --alias "$REGISTRY_ALIAS" kind "$REGISTRY_NAME"
  elif [[ "$network_json" != *"$REGISTRY_ALIAS"* ]]; then
    "$CONTAINER_RUNTIME" network disconnect kind "$REGISTRY_NAME"
    "$CONTAINER_RUNTIME" network connect --alias "$REGISTRY_ALIAS" kind "$REGISTRY_NAME"
  fi
  port_mapping="$("$CONTAINER_RUNTIME" port "$REGISTRY_NAME" 5000/tcp | awk '/^127\.0\.0\.1:/ {print; exit}')"
  [[ "$port_mapping" == 127.0.0.1:* ]] || fail "Could not determine localhost port for registry container $REGISTRY_NAME."
  REGISTRY_PORT="${port_mapping##*:}"
  [[ "$REGISTRY_PORT" =~ ^[0-9]+$ ]] || fail "Invalid registry port: $REGISTRY_PORT"
  for attempt in {1..30}; do
    curl --silent --fail "http://127.0.0.1:${REGISTRY_PORT}/v2/" >/dev/null 2>&1 && break
    sleep 1
  done
  curl --silent --fail "http://127.0.0.1:${REGISTRY_PORT}/v2/" >/dev/null ||
    fail "Local registry did not become reachable at 127.0.0.1:${REGISTRY_PORT}."
  log PASS "Local registry is ready on port $REGISTRY_PORT and joined to the kind network."
}

# quay.io/opendatahub/odh-kube-rbac-proxy publishes linux/amd64 only, and the
# operator passes ODH-fork-only flags (for example --tls-curve-preferences),
# so the upstream brancz image is not a drop-in replacement: build the ODH
# fork from source for arm64 dev machines. Sets PROXY_SOURCE to the local
# image reference; the local registry tag keeps the odh name so rendered
# manifests and cleanup keep matching.
build_kube_rbac_proxy_arm64() {
  local src
  src="${WORK_DIR}/kube-rbac-proxy"
  PROXY_SOURCE="$(image_ref odh-kube-rbac-proxy)"
  log INFO "Building $PROXY_SOURCE from opendatahub-io/kube-rbac-proxy (the published image is linux/amd64 only)."
  git clone --quiet --depth 1 https://github.com/opendatahub-io/kube-rbac-proxy "$src" ||
    fail "Could not clone https://github.com/opendatahub-io/kube-rbac-proxy."
  "$CONTAINER_RUNTIME" build --platform linux/arm64 --build-arg TARGETARCH=arm64 \
    --tag "$PROXY_SOURCE" --file "$src/Dockerfile.redhat" "$src" ||
    fail "Could not build the arm64 kube-rbac-proxy image."
  log PASS "Built $PROXY_SOURCE"
}

publish_images() {
  local name source destination proxy_source adapter index
  local -a core_images=(eval-hub trustyai-service-operator)
  local -a adapter_sources=()

  # Resolve every source before the first tag. A registry destination that
  # collides with a reference another image is still published from is then
  # refused by tag_and_push, instead of being tagged over or removed as a
  # temporary tag after the adapter that needs it was resolved.
  PROTECTED_IMAGE_REFS=()
  for name in "${core_images[@]}"; do
    PROTECTED_IMAGE_REFS+=("$(image_ref "$name")")
  done
  for adapter in "${SELECTED_ADAPTERS[@]}"; do
    source="$(adapter_source_image "$adapter")"
    adapter_sources+=("$source")
    PROTECTED_IMAGE_REFS+=("$source")
  done

  for name in "${core_images[@]}"; do
    source="$(image_ref "$name")"
    destination="$(registry_image "$name")"
    log INFO "Publishing $name to the cluster-local registry."
    tag_and_push "$source" "$destination"
  done
  # A prebuilt adapter is published under the same registry path as a built one,
  # so the provider ConfigMaps and the recorded manifest never learn whether the
  # image came from source or from ADAPTER_IMAGES.
  for index in "${!SELECTED_ADAPTERS[@]}"; do
    adapter="${SELECTED_ADAPTERS[$index]}"
    name="$(adapter_image_name "$adapter")"
    log INFO "Publishing the $adapter image to the cluster-local registry."
    tag_and_push "${adapter_sources[$index]}" "$(registry_image "$name")"
  done
  local mock_source=docker.io/library/python:3.12-slim
  case "$(uname -m)" in
    aarch64 | arm64)
      build_kube_rbac_proxy_arm64
      proxy_source="$PROXY_SOURCE"
      ;;
    *) proxy_source=quay.io/opendatahub/odh-kube-rbac-proxy:odh-stable ;;
  esac
  "$CONTAINER_RUNTIME" image inspect "$mock_source" >/dev/null 2>&1 || "$CONTAINER_RUNTIME" image pull "$mock_source"
  tag_and_push "$mock_source" "$(registry_image kind-openai-mock)"
  "$CONTAINER_RUNTIME" image inspect "$proxy_source" >/dev/null 2>&1 || "$CONTAINER_RUNTIME" image pull "$proxy_source"
  tag_and_push "$proxy_source" "localhost:${REGISTRY_PORT}/opendatahub/odh-kube-rbac-proxy:odh-stable"
}

configure_registry_mirrors() {
  local hosts_file node
  hosts_file="$WORK_DIR/hosts.toml"
  printf '[host."http://%s:5000"]\n  capabilities = ["pull", "resolve"]\n' "$REGISTRY_ALIAS" >"$hosts_file"
  chmod 644 "$hosts_file"
  while IFS= read -r node; do
    [[ -n "$node" ]] || continue
    log INFO "Configuring the local registry mirror on kind node $node."
    "$CONTAINER_RUNTIME" exec "$node" mkdir -p "/etc/containerd/certs.d/localhost:${REGISTRY_PORT}"
    "$CONTAINER_RUNTIME" cp "$hosts_file" "$node:/etc/containerd/certs.d/localhost:${REGISTRY_PORT}/hosts.toml" >/dev/null
  done < <(kind_cmd get nodes --name "$KIND_CLUSTER_NAME")
  log PASS "Configured containerd to resolve localhost:${REGISTRY_PORT} through the local registry."
}

replace_env_value() {
  local file="$1" key="$2" value="$3" output="$WORK_DIR/params.env.tmp"
  awk -v key="$key" -v value="$value" '
    BEGIN { found = 0 }
    index($0, key "=") == 1 { print key "=" value; found = 1; next }
    { print }
    END { if (!found) exit 1 }
  ' "$file" >"$output" || fail "Image parameter $key was not found in $file."
  mv -- "$output" "$file"
}

set_provider_image_pull_policy() {
  local file="$1" placeholder="$2" output="$WORK_DIR/provider-image-policy.yaml.tmp"
  local needle="image: \$(${placeholder})"
  awk -v needle="$needle" '
    index($0, needle) > 0 {
      print
      indent = substr($0, 1, index($0, "image:") - 1)
      if (getline next_line) {
        if (index(next_line, "image_pull_policy:") > 0) {
          print indent "image_pull_policy: always"
        } else {
          print indent "image_pull_policy: always"
          print next_line
        }
      } else {
        print indent "image_pull_policy: always"
      }
      found = 1
      next
    }
    { print }
    END { if (!found) exit 1 }
  ' "$file" >"$output" || fail "Could not set image_pull_policy for $placeholder in $file."
  mv -- "$output" "$file"
}

# A single-node kind cluster inherits the container VM's memory (8 GiB for the
# default podman machine), which cannot satisfy the inspect adapter's packaged
# 8Gi request, so its job pods stay Pending until the fixture deadline expires.
# Lower the request and limit in the rendered provider ConfigMap so inspect
# smoke jobs can schedule; the packaged catalog keeps its production values.
set_inspect_provider_memory_for_kind() {
  local file="$1" output="$WORK_DIR/provider-inspect.yaml.tmp"
  local requests limits
  requests="$(grep -Ec '^[[:space:]]*memory_request: 8Gi[[:space:]]*$' "$file" || true)"
  limits="$(grep -Ec '^[[:space:]]*memory_limit: 32Gi[[:space:]]*$' "$file" || true)"
  [[ "$requests" == 1 && "$limits" == 1 ]] ||
    fail "Expected one inspect memory_request of 8Gi and one memory_limit of 32Gi in $file."
  sed -E \
    -e 's/^([[:space:]]*)memory_request: 8Gi[[:space:]]*$/\1memory_request: 2Gi/' \
    -e 's/^([[:space:]]*)memory_limit: 32Gi[[:space:]]*$/\1memory_limit: 4Gi/' \
    "$file" >"$output"
  mv -- "$output" "$file"
}

# The lighteval adapter's packaged 4Gi request has the same single-node kind
# problem: next to the system pods it allows only one lighteval job pod at a
# time, so queued smoke jobs sit Pending until their fixture deadline expires
# while inspect jobs (already lowered to 2Gi) hold the memory. Lower the
# request and limit in the rendered provider ConfigMap so lighteval smoke jobs
# schedule alongside inspect jobs; the packaged catalog keeps its production
# values.
set_lighteval_provider_memory_for_kind() {
  local file="$1" output="$WORK_DIR/provider-lighteval.yaml.tmp"
  local requests limits
  requests="$(grep -Ec '^[[:space:]]*memory_request: 4Gi[[:space:]]*$' "$file" || true)"
  limits="$(grep -Ec '^[[:space:]]*memory_limit: 8Gi[[:space:]]*$' "$file" || true)"
  [[ "$requests" == 1 && "$limits" == 1 ]] ||
    fail "Expected one lighteval memory_request of 4Gi and one memory_limit of 8Gi in $file."
  sed -E \
    -e 's/^([[:space:]]*)memory_request: 4Gi[[:space:]]*$/\1memory_request: 2Gi/' \
    -e 's/^([[:space:]]*)memory_limit: 8Gi[[:space:]]*$/\1memory_limit: 4Gi/' \
    "$file" >"$output"
  mv -- "$output" "$file"
}

# garak is not a curated adapter, so it keeps the operator-packaged
# quay.io/trustyai/trustyai-garak-lls-provider-dsp image, which is public but
# roughly 950MB. Its packaged 4Gi request has the same single-node kind problem
# as inspect and lighteval: next to the system pods and the already lowered 2Gi
# job pods, no garak job pod can schedule, so all of its smoke benchmarks stay
# Pending until their fixture deadline expires. Lower the request and limit in
# the rendered provider ConfigMap so garak jobs are admitted; the packaged
# catalog keeps its production values.
set_garak_provider_memory_for_kind() {
  local file="$1" output="$WORK_DIR/provider-garak.yaml.tmp"
  local requests limits
  if [[ ! -f "$file" ]]; then
    log INFO "No rendered garak provider ConfigMap at $file; leaving garak resources unchanged."
    return 0
  fi
  requests="$(grep -Ec '^[[:space:]]*memory_request: 4Gi[[:space:]]*$' "$file" || true)"
  limits="$(grep -Ec '^[[:space:]]*memory_limit: 8Gi[[:space:]]*$' "$file" || true)"
  [[ "$requests" == 1 && "$limits" == 1 ]] ||
    fail "Expected one garak memory_request of 4Gi and one memory_limit of 8Gi in $file."
  sed -E \
    -e 's/^([[:space:]]*)memory_request: 4Gi[[:space:]]*$/\1memory_request: 2Gi/' \
    -e 's/^([[:space:]]*)memory_limit: 8Gi[[:space:]]*$/\1memory_limit: 4Gi/' \
    "$file" >"$output"
  mv -- "$output" "$file"
}

make_certificate() {
  local directory="$1" name="$2" common_name="$3" sans="$4" config
  config="$directory/$name.cnf"
  mkdir -p -- "$directory"
  printf '%s\n' \
    '[ req ]' 'prompt = no' 'distinguished_name = dn' 'x509_extensions = v3_req' \
    '[ dn ]' "CN = $common_name" \
    '[ v3_req ]' 'basicConstraints = critical,CA:TRUE' \
    'keyUsage = critical,digitalSignature,keyEncipherment,keyCertSign' \
    'extendedKeyUsage = serverAuth' "subjectAltName = $sans" >"$config"
  openssl req -x509 -newkey rsa:2048 -nodes -days 365 \
    -keyout "$directory/$name.key" -out "$directory/$name.crt" \
    -config "$config" -extensions v3_req >/dev/null 2>&1 ||
    fail "Could not generate temporary TLS material for $common_name."
  chmod 600 "$directory/$name.key"
}

check_resource_ownership() {
  local resource="$1" name="$2" namespace="${3:-}" owner
  local -a namespace_args=()
  [[ -z "$namespace" ]] || namespace_args=(-n "$namespace")
  if kubectl --kubeconfig "$KUBECONFIG_FILE" get "$resource" "$name" "${namespace_args[@]}" >/dev/null 2>&1; then
    owner="$(kubectl --kubeconfig "$KUBECONFIG_FILE" get "$resource" "$name" "${namespace_args[@]}" \
      -o 'go-template={{if .metadata.annotations}}{{index .metadata.annotations "io.evalhub.kind-smoke.cluster"}}{{end}}')"
    [[ "$owner" == "$KIND_CLUSTER_NAME" ]] ||
      fail "$resource/$name already exists and is not marked as this script's deployment; refusing to modify it."
  fi
}

prepare_namespace_and_certificates() {
  local cert_dir="$WORK_DIR/certs"
  local binding role
  local -a bindings=(
    manager-auth-delegator evalhub-collections-access-binding evalhub-job-config-binding
    evalhub-jobs-writer-binding evalhub-manager-rolebinding evalhub-mlflow-access-binding
    evalhub-mlflow-jobs-access-binding evalhub-providers-access-binding proxy-rolebinding
    tls-profile-reader-binding
  )
  local -a roles=(
    evalhub-auth-reviewer-role evalhub-collections-access evalhub-events
    evalhub-hardware-profiles-reader evalhub-job-config evalhub-jobs-writer
    evalhub-manager-role evalhub-mlflow-access evalhub-mlflow-jobs-access
    evalhub-model-secret evalhub-providers-access metrics-reader proxy-role
    tls-profile-reader
  )
  check_resource_ownership namespace system
  check_resource_ownership crd evalhubs.trustyai.opendatahub.io
  check_resource_ownership deployment trustyai-service-operator-controller-manager system
  check_resource_ownership serviceaccount trustyai-service-operator-controller-manager system
  check_resource_ownership role trustyai-service-operator-leader-election-role system
  check_resource_ownership rolebinding trustyai-service-operator-leader-election-rolebinding system
  for binding in "${bindings[@]}"; do
    check_resource_ownership clusterrolebinding "$binding"
    check_resource_ownership clusterrolebinding "trustyai-service-operator-$binding"
  done
  for role in "${roles[@]}"; do
    check_resource_ownership clusterrole "$role"
    check_resource_ownership clusterrole "trustyai-service-operator-$role"
  done
  make_certificate "$cert_dir" webhook \
    trustyai-service-operator-webhook-service.system.svc \
    'DNS:trustyai-service-operator-webhook-service.system.svc,DNS:trustyai-service-operator-webhook-service.system.svc.cluster.local'
  make_certificate "$cert_dir" evalhub \
    evalhub-local.system.svc \
    'DNS:evalhub-local.system.svc,DNS:evalhub-local.system.svc.cluster.local'

  if kubectl --kubeconfig "$KUBECONFIG_FILE" get namespace system >/dev/null 2>&1; then
    kubectl --kubeconfig "$KUBECONFIG_FILE" create namespace system --dry-run=client -o yaml |
      kubectl --kubeconfig "$KUBECONFIG_FILE" apply -f - >/dev/null
  else
    kubectl --kubeconfig "$KUBECONFIG_FILE" create namespace system >/dev/null
    kubectl --kubeconfig "$KUBECONFIG_FILE" annotate namespace system \
      "io.evalhub.kind-smoke.created-by=dev-deploy" --overwrite >/dev/null
  fi
  kubectl --kubeconfig "$KUBECONFIG_FILE" annotate namespace system \
    "io.evalhub.kind-smoke.cluster=$KIND_CLUSTER_NAME" --overwrite >/dev/null
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system create secret tls webhook-server-cert \
    --cert="$cert_dir/webhook.crt" --key="$cert_dir/webhook.key" --dry-run=client -o yaml |
    kubectl --kubeconfig "$KUBECONFIG_FILE" apply -f - >/dev/null
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system annotate secret webhook-server-cert \
    "io.evalhub.kind-smoke.cluster=$KIND_CLUSTER_NAME" --overwrite >/dev/null
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system create secret tls evalhub-local-tls \
    --cert="$cert_dir/evalhub.crt" --key="$cert_dir/evalhub.key" --dry-run=client -o yaml |
    kubectl --kubeconfig "$KUBECONFIG_FILE" apply -f - >/dev/null
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system annotate secret evalhub-local-tls \
    "io.evalhub.kind-smoke.cluster=$KIND_CLUSTER_NAME" --overwrite >/dev/null
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system create configmap evalhub-local-service-ca \
    --from-file=service-ca.crt="$cert_dir/evalhub.crt" --dry-run=client -o yaml |
    kubectl --kubeconfig "$KUBECONFIG_FILE" apply -f - >/dev/null
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system annotate configmap evalhub-local-service-ca \
    "io.evalhub.kind-smoke.cluster=$KIND_CLUSTER_NAME" --overwrite >/dev/null
  log PASS "Prepared temporary webhook and EvalHub HTTPS certificates for kind."
}

render_operator_overlay() {
  local config_root="$WORK_DIR/operator-config" params overlay manifest
  local adapter image_name image_parameter provider_config
  mkdir -p -- "$config_root"
  cp -a "$OPERATOR_REPO/config/." "$config_root/"
  params="$config_root/base/params.env"
  replace_env_value "$params" trustyaiOperatorImage "$(registry_image trustyai-service-operator)"
  replace_env_value "$params" evalHubImage "$(registry_image eval-hub)"
  for adapter in "${SELECTED_ADAPTERS[@]}"; do
    # The image name is the one the build used, from lib/adapter-build.sh, so the
    # rendered overlay always points at the image this deploy published.
    image_name="$(adapter_image_name "$adapter")"
    case "$adapter" in
      inspect)
        image_parameter=evalhub-provider-inspect-image
        provider_config=provider-inspect.yaml
        ;;
      lm-evaluation-harness)
        image_parameter=lmes-pod-image
        provider_config=provider-lm-evaluation-harness.yaml
        ;;
      lighteval)
        image_parameter=evalhub-provider-lighteval-image
        provider_config=provider-lighteval.yaml
        ;;
      ruler)
        image_parameter=evalhub-provider-ruler-image
        provider_config=provider-ruler.yaml
        ;;
      ifbench)
        image_parameter=evalhub-provider-ifbench-image
        provider_config=provider-ifbench.yaml
        ;;
      followbench)
        image_parameter=evalhub-provider-followbench-image
        provider_config=provider-followbench.yaml
        ;;
    esac
    replace_env_value "$params" "$image_parameter" "$(registry_image "$image_name")"
    set_provider_image_pull_policy "$config_root/configmaps/evalhub/$provider_config" "$image_parameter"
    if [[ "$adapter" == inspect ]]; then
      set_inspect_provider_memory_for_kind "$config_root/configmaps/evalhub/$provider_config"
    fi
    if [[ "$adapter" == lighteval ]]; then
      set_lighteval_provider_memory_for_kind "$config_root/configmaps/evalhub/$provider_config"
    fi
  done
  # garak and garak-kfp are not curated adapters, so they never enter the loop
  # above and keep the operator-packaged provider ConfigMaps.
  set_garak_provider_memory_for_kind "$config_root/configmaps/evalhub/provider-garak.yaml"
  replace_env_value "$params" kube-rbac-proxy "localhost:${REGISTRY_PORT}/opendatahub/odh-kube-rbac-proxy:odh-stable"

  overlay="$config_root/overlays/evalhub-kind"
  mkdir -p -- "$overlay"
  cat >"$overlay/kustomization.yaml" <<'YAML'
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: system
resources:
  - ../evalhub-only
components:
  - ../../components/webhook
namePrefix: trustyai-service-operator-
patches:
  - target:
      group: monitoring.coreos.com
      version: v1
      kind: ServiceMonitor
      name: service-monitor
    patch: |-
      $patch: delete
      apiVersion: monitoring.coreos.com/v1
      kind: ServiceMonitor
      metadata:
        name: service-monitor
  - target:
      group: rbac.authorization.k8s.io
      version: v1
      kind: ClusterRoleBinding
      name: manager-auth-delegator
    patch: |-
      - op: add
        path: /subjects/0/namespace
        value: system
  - target:
      group: apps
      version: v1
      kind: Deployment
      name: controller-manager
    patch: |-
      apiVersion: apps/v1
      kind: Deployment
      metadata:
        name: controller-manager
      spec:
        template:
          spec:
            containers:
              - name: manager
                imagePullPolicy: Always
YAML
  render_generation_overlay "$overlay"
  cat >>"$overlay/kustomization.yaml" <<YAML
commonAnnotations:
  io.evalhub.kind-smoke.cluster: $KIND_CLUSTER_NAME
YAML

  manifest="$WORK_DIR/operator-manifests.yaml"
  log INFO "Rendering an EvalHub-only operator overlay in a temporary copy of the operator config."
  kubectl kustomize "$overlay" >"$manifest"
  grep -Fq "image: $(registry_image trustyai-service-operator)" "$manifest" ||
    fail "Rendered operator deployment does not use the local operator image."
  grep -Fq "evalHubImage: $(registry_image eval-hub)" "$manifest" ||
    fail "Rendered operator config does not use the local EvalHub image."
  local index
  for index in "${!SELECTED_ADAPTER_IMAGES[@]}"; do
    image_name="${SELECTED_ADAPTER_IMAGES[$index]}"
    grep -Fq "image: $(registry_image "$image_name")" "$manifest" ||
      fail "Rendered provider config does not use the selected local image for ${SELECTED_ADAPTERS[$index]}: $image_name."
  done
  grep -Fq "kube-rbac-proxy: localhost:${REGISTRY_PORT}/opendatahub/odh-kube-rbac-proxy:odh-stable" "$manifest" ||
    fail "Rendered operator config does not use the local kube-rbac-proxy image."
  grep -Fq 'name: trustyai-service-operator-controller-manager' "$manifest" ||
    fail "Rendered overlay lacks the expected operator deployment."
  grep -Fq 'imagePullPolicy: Always' "$manifest" ||
    fail "Rendered operator deployment does not pull the current local operator image."
  grep -Fq 'name: trustyai-service-operator-webhook-service' "$manifest" ||
    fail "Rendered overlay lacks the conversion webhook service."
  log PASS "The temporary operator overlay renders all local image references."
}

discover_system_collections() {
  local configmaps collection_names configmap_name collection_name duplicate_names

  configmaps="$(kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get configmaps \
    --selector='trustyai.opendatahub.io/evalhub-collection-type=system' \
    -o go-template='{{range .items}}{{.metadata.name}}{{"\t"}}{{index .metadata.labels "trustyai.opendatahub.io/evalhub-collection-name"}}{{"\n"}}{{end}}')" ||
    fail "Could not list the operator-packaged system collection ConfigMaps."
  [[ -n "$configmaps" ]] || fail "No operator-packaged system collection ConfigMaps were found in namespace system."

  collection_names=""
  while IFS=$'\t' read -r configmap_name collection_name; do
    [[ -n "$configmap_name" ]] || continue
    [[ -n "$collection_name" ]] ||
      fail "System collection ConfigMap $configmap_name is missing the collection-name label."
    [[ "$collection_name" =~ ^[A-Za-z0-9]([A-Za-z0-9_.-]*[A-Za-z0-9])?$ ]] ||
      fail "System collection ConfigMap $configmap_name has an unsafe collection name: $collection_name"
    collection_names+="${collection_name}"$'\n'
  done <<<"$configmaps"
  [[ -n "$collection_names" ]] || fail "No valid system collection names were discovered."

  duplicate_names="$(printf '%s' "$collection_names" | LC_ALL=C sort | awk 'seen[$0]++ { print }')"
  [[ -z "$duplicate_names" ]] ||
    fail "Multiple operator ConfigMaps advertise the same system collection name(s): ${duplicate_names//$'\n'/, }"

  printf '%s' "$collection_names" | LC_ALL=C sort -u
}

install_operator_and_evalhub() {
  local cert_bundle config_root configmaps name owner collection_names collections_yaml collection_name collection_count
  config_root="$WORK_DIR/operator-config"
  log INFO "Applying the EvalHub-only operator overlay to namespace system."
  kubectl --kubeconfig "$KUBECONFIG_FILE" apply -k "$config_root/overlays/evalhub-kind"
  local operator_pull_policy
  operator_pull_policy="$(kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get \
    deployment/trustyai-service-operator-controller-manager \
    -o 'jsonpath={.spec.template.spec.containers[?(@.name=="manager")].imagePullPolicy}')"
  [[ "$operator_pull_policy" == Always ]] ||
    fail "The local operator deployment must use imagePullPolicy Always; got ${operator_pull_policy:-unset}."
  kubectl --kubeconfig "$KUBECONFIG_FILE" annotate crd evalhubs.trustyai.opendatahub.io \
    "io.evalhub.kind-smoke.cluster=$KIND_CLUSTER_NAME" --overwrite >/dev/null
  configmaps="$(kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get configmaps \
    -o go-template='{{range .items}}{{.metadata.name}}{{"\t"}}{{if .metadata.annotations}}{{index .metadata.annotations "io.evalhub.kind-smoke.cluster"}}{{end}}{{"\n"}}{{end}}')"
  while IFS=$'\t' read -r name owner; do
    [[ "$owner" == "$KIND_CLUSTER_NAME" ]] || continue
    case "$name" in
      evalhub-collection-*|evalhub-provider-*)
        log INFO "Removing stale script-managed unprefixed catalog ConfigMap $name."
        kubectl --kubeconfig "$KUBECONFIG_FILE" -n system delete configmap "$name" --ignore-not-found >/dev/null
        ;;
    esac
  done <<<"$configmaps"
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout status \
    deployment/trustyai-service-operator-controller-manager --timeout=300s
  log PASS "Operator deployment is available."

  cert_bundle="$(base64 <"$WORK_DIR/certs/webhook.crt" | tr -d '\n')"
  kubectl --kubeconfig "$KUBECONFIG_FILE" patch crd evalhubs.trustyai.opendatahub.io \
    --type=json --patch "[{\"op\":\"add\",\"path\":\"/spec/conversion/webhook/clientConfig/caBundle\",\"value\":\"$cert_bundle\"}]" >/dev/null
  log PASS "Configured the CRD conversion webhook to trust the temporary certificate."

  collection_names="$(discover_system_collections)"
  collections_yaml=""
  collection_count=0
  while IFS= read -r collection_name; do
    [[ -n "$collection_name" ]] || continue
    collections_yaml+="    - \"${collection_name}\""$'\n'
    collection_count=$((collection_count + 1))
  done <<<"$collection_names"
  ((collection_count > 0)) || fail "No packaged system collections are available for the EvalHub instance."
  collections_yaml="${collections_yaml%$'\n'}"
  log PASS "Discovered $collection_count packaged system collections for the EvalHub instance."

  cat >"$WORK_DIR/evalhub.yaml" <<YAML
apiVersion: trustyai.opendatahub.io/v1
kind: EvalHub
metadata:
  name: evalhub-local
  namespace: system
  annotations:
    io.evalhub.kind-smoke.cluster: $KIND_CLUSTER_NAME
spec:
  tenancy: single
  database:
    type: sqlite
  providers:
    - garak
    - garak-kfp
    - lm-evaluation-harness
    - inspect
    - lighteval
    - ruler
    - ifbench
    - followbench
  # Set the full discovered list explicitly so the CRD's static default list
  # does not limit collections available in this development deployment.
  collections:
${collections_yaml}
YAML
  log INFO "Creating the local SQLite-backed EvalHub instance."
  kubectl --kubeconfig "$KUBECONFIG_FILE" apply -f "$WORK_DIR/evalhub.yaml"
  prepare_generation_guardrail_tls
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system wait \
    --for=jsonpath='{.status.ready}'=True evalhub/evalhub-local --timeout=300s
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout status deployment/evalhub-local --timeout=300s
  log PASS "EvalHub custom resource and service deployment are Ready."
}

git_source_revision() {
  git -C "$1" rev-parse HEAD 2>/dev/null || printf 'unknown'
}

git_source_dirty() {
  local status
  if ! command -v git >/dev/null 2>&1 || ! git -C "$1" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    printf 'unknown'
    return 0
  fi
  if ! status="$(git -C "$1" status --porcelain 2>/dev/null)"; then
    printf 'unknown'
    return 0
  fi
  if [[ -n "$status" ]]; then
    printf 'true'
  else
    printf 'false'
  fi
}

record_deployment_manifest() {
  local adapter image_name repo prebuilt
  local -a data_args=(
    --from-literal=schema_version=1
    --from-literal=cluster_name="$KIND_CLUSTER_NAME"
    --from-literal=airgap="$AIRGAP"
    --from-literal=image_tag="$IMAGE_TAG"
    --from-literal=container_runtime="$CONTAINER_RUNTIME"
    --from-literal=selected_adapters="$(IFS=,; printf '%s' "${SELECTED_ADAPTERS[*]}")"
    --from-literal=source.eval-hub.revision="$(git_source_revision "$EVALHUB_REPO")"
    --from-literal=source.eval-hub.dirty="$(git_source_dirty "$EVALHUB_REPO")"
    --from-literal=source.trustyai-service-operator.revision="$(git_source_revision "$OPERATOR_REPO")"
    --from-literal=source.trustyai-service-operator.dirty="$(git_source_dirty "$OPERATOR_REPO")"
  )

  if [[ -n "$GENERATION_GUARDRAILS" ]]; then
    data_args+=(
      --from-literal=generation.guardrails="$GENERATION_GUARDRAILS"
      --from-literal=generation.api_port="$API_HOST_ACCESS_PORT"
      --from-literal=generation.model_url="$GENERATION_MODEL_URL"
      --from-literal=generation.model_name="$GENERATION_MODEL_NAME"
      --from-literal=generation.model_secret_ref="$GENERATION_MODEL_SECRET_REF"
      --from-literal=generation.policy_image="$GENERATION_POLICY_IMAGE"
      --from-literal=generation.policy_name="$GENERATION_POLICY_NAME"
    )
  fi
  if contrib_adapter_build_required; then
    data_args+=(
      --from-literal=source.eval-hub-contrib.revision="$(git_source_revision "$CONTRIB_REPO")"
      --from-literal=source.eval-hub-contrib.dirty="$(git_source_dirty "$CONTRIB_REPO")"
    )
  fi
  for adapter in "${SELECTED_ADAPTERS[@]}"; do
    image_name="$(adapter_image_name "$adapter")"
    data_args+=(--from-literal="image.$adapter=$(registry_image "$image_name")")
    prebuilt="$(adapter_override_image "$adapter")"
    if [[ -n "$prebuilt" ]]; then
      # No source checkout was used, so the provenance is the supplied image
      # rather than a revision this deployment built. The extra keys are
      # additive, which keeps schema_version at 1.
      data_args+=(
        --from-literal="source.$adapter.prebuilt=true"
        --from-literal="source.$adapter.image=$prebuilt"
        --from-literal="source.$adapter.revision=prebuilt"
      )
      continue
    fi
    case "$adapter" in
      lm-evaluation-harness) repo="$LMES_REPO" ;;
      *) repo="$CONTRIB_REPO" ;;
    esac
    data_args+=(
      --from-literal="source.$adapter.revision=$(git_source_revision "$repo")"
      --from-literal="source.$adapter.dirty=$(git_source_dirty "$repo")"
    )
  done

  check_resource_ownership configmap evalhub-dev-deploy-manifest system
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system create configmap evalhub-dev-deploy-manifest \
    "${data_args[@]}" --dry-run=client -o yaml |
    kubectl --kubeconfig "$KUBECONFIG_FILE" apply -f - >/dev/null
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system label configmap evalhub-dev-deploy-manifest \
    app.kubernetes.io/managed-by=evalhub-dev-deploy --overwrite >/dev/null
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system annotate configmap evalhub-dev-deploy-manifest \
    "io.evalhub.kind-smoke.cluster=$KIND_CLUSTER_NAME" --overwrite >/dev/null
  log PASS "Recorded adapter selection, source revisions, and image references in system/evalhub-dev-deploy-manifest."
}

# deployment_pod_selector prints a label selector for the pods a Deployment owns.
deployment_pod_selector() {
  local deployment="$1" selector
  selector="$(kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get "deployment/$deployment" \
    -o 'go-template={{range $key, $value := .spec.selector.matchLabels}}{{$key}}={{$value}},{{end}}')" ||
    fail "Could not read the pod selector for deployment/$deployment."
  selector="${selector%,}"
  [[ -n "$selector" ]] || fail "Deployment/$deployment has no matchLabels selector."
  printf '%s' "$selector"
}

restart_workloads_on_redeploy() {
  local deployment selector pod
  local -a pods
  if [[ "$KIND_CLUSTER_CREATED" == true ]]; then
    log INFO "New kind cluster; workloads already started from the freshly built images."
    return
  fi

  for deployment in trustyai-service-operator-controller-manager evalhub-local; do
    log INFO "Restarting $deployment pods so the reused kind cluster runs the current local image contents."
    selector="$(deployment_pod_selector "$deployment")"
    pods=()
    while IFS= read -r pod; do
      if [[ -n "$pod" ]]; then
        pods+=("$pod")
      fi
    done < <(kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get pods -l "$selector" -o name)
    # Delete the pods instead of running 'kubectl rollout restart'. A restart
    # only adds a restartedAt annotation to the pod template, and the operator
    # re-renders that template on its next reconcile, which rolls the Deployment
    # back and replaces the pod again after this script reports success. Callers
    # that connect immediately then reuse connections to a terminated pod and
    # see 502 responses from the proxy. ReplicaSet-owned pod deletion restarts
    # the workloads without changing the template.
    if ((${#pods[@]} > 0)); then
      kubectl --kubeconfig "$KUBECONFIG_FILE" -n system delete "${pods[@]}" \
        --wait=false --ignore-not-found >/dev/null
    fi
    kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout status \
      "deployment/$deployment" --timeout=300s
  done
  log PASS "Reused-cluster operator and EvalHub workloads now use the current local images."
}

# The operator owns the evalhub-local Deployment template, so the pod set can
# change seconds after a rollout completes. Wait until the Deployment
# generation, the ready replica count, and the pod set stop changing so the
# script never reports readiness while the API pod is being replaced.
wait_for_stable_evalhub() {
  local selector generation observed ready pods sample previous="" stable=0 attempt
  local deadline=$((SECONDS + 180))
  selector="$(deployment_pod_selector evalhub-local)"
  for ((attempt = 1; SECONDS < deadline; attempt++)); do
    generation="$(kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get deployment/evalhub-local \
      -o 'jsonpath={.metadata.generation}' 2>/dev/null || true)"
    observed="$(kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get deployment/evalhub-local \
      -o 'jsonpath={.status.observedGeneration}' 2>/dev/null || true)"
    ready="$(kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get deployment/evalhub-local \
      -o 'jsonpath={.status.readyReplicas}' 2>/dev/null || true)"
    pods="$(kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get pods -l "$selector" \
      --sort-by=.metadata.name \
      -o 'jsonpath={range .items[*]}{.metadata.name}:{.status.conditions[?(@.type=="Ready")].status},{end}' 2>/dev/null || true)"
    sample="${generation}/${observed}/${ready:-0}/${pods}"
    if [[ -n "$generation" && "$generation" == "$observed" && "${ready:-0}" -ge 1 &&
      "$sample" == "$previous" ]]; then
      stable=$((stable + 1))
      if ((stable >= 2)); then
        log PASS "EvalHub deployment, pods, and endpoints are stable."
        return 0
      fi
    else
      stable=0
    fi
    previous="$sample"
    sleep 2
  done
  fail "The EvalHub deployment did not stabilize within 180 seconds (generation=${generation:-unknown}, observed=${observed:-unknown}, ready=${ready:-unknown})."
}

install_host_api_service() {
  check_resource_ownership service evalhub-local-nodeport system
  log INFO "Creating the localhost-development NodePort service for EvalHub."
  kubectl --kubeconfig "$KUBECONFIG_FILE" apply -f - <<YAML
apiVersion: v1
kind: Service
metadata:
  name: evalhub-local-nodeport
  namespace: system
  annotations:
    io.evalhub.kind-smoke.cluster: $KIND_CLUSTER_NAME
spec:
  type: NodePort
  selector:
    app: eval-hub
    instance: evalhub-local
    component: api
  ports:
    - name: https
      protocol: TCP
      port: 8443
      targetPort: https
      nodePort: $EVALHUB_NODE_PORT
YAML
  log PASS "EvalHub NodePort service is configured on port $EVALHUB_NODE_PORT."
}

install_nodeport_ingress_policy() {
  local node gateway
  node="$(kind_cmd get nodes --name "$KIND_CLUSTER_NAME" | sed -n '1p')"
  [[ -n "$node" ]] || fail "Could not identify the kind node for the NodePort ingress policy."
  gateway="$("$CONTAINER_RUNTIME" inspect --format '{{range .NetworkSettings.Networks}}{{if .Gateway}}{{.Gateway}}{{"\n"}}{{end}}{{end}}' "$node" 2>/dev/null | sed -n '1p')"
  [[ "$gateway" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] ||
    fail "Could not determine the IPv4 gateway for kind node $node; cannot safely scope NodePort ingress."

  check_resource_ownership networkpolicy evalhub-local-nodeport-host-ingress system
  log INFO "Allowing NodePort traffic from kind network gateway $gateway to the EvalHub API only."
  kubectl --kubeconfig "$KUBECONFIG_FILE" apply -f - <<YAML
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: evalhub-local-nodeport-host-ingress
  namespace: system
  annotations:
    io.evalhub.kind-smoke.cluster: $KIND_CLUSTER_NAME
spec:
  podSelector:
    matchLabels:
      app: eval-hub
      instance: evalhub-local
      component: api
  policyTypes:
  - Ingress
  ingress:
  - from:
    - ipBlock:
        cidr: ${gateway}/32
    ports:
    - protocol: TCP
      port: 8443
YAML
  log PASS "Installed the kind-only ingress exception for the EvalHub NodePort."
}

install_mock_services() {
  local mock_image
  mock_image="$(registry_image kind-openai-mock)"
  log INFO "Deploying mock OpenAI-compatible target and judge endpoints."
  # The mock source stays a plain, lintable, testable Python file in
  # scripts/kind-openai-mock.py. Loading it through --from-file avoids the
  # YAML block-scalar indentation and unquoted-heredoc expansion constraints
  # on its content. dev-clean selects resources by the ownership annotation,
  # so it must be part of every applied manifest; inject it before apply.
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system create configmap evalhub-kind-openai-mock-code \
    --from-file=mock.py="${EVALHUB_REPO}/scripts/kind-openai-mock.py" \
    --dry-run=client -o yaml \
    | kubectl --kubeconfig "$KUBECONFIG_FILE" annotate --local -f - -n system \
      --overwrite "io.evalhub.kind-smoke.cluster=${KIND_CLUSTER_NAME}" -o yaml \
    | kubectl --kubeconfig "$KUBECONFIG_FILE" apply -f -
  kubectl --kubeconfig "$KUBECONFIG_FILE" apply -f - <<YAML
apiVersion: apps/v1
kind: Deployment
metadata:
  name: evalhub-kind-mock-target
  namespace: system
  annotations:
    io.evalhub.kind-smoke.cluster: $KIND_CLUSTER_NAME
spec:
  replicas: 1
  selector:
    matchLabels:
      app: evalhub-kind-mock-target
  template:
    metadata:
      labels:
        app: evalhub-kind-mock-target
    spec:
      securityContext:
        runAsNonRoot: true
        runAsUser: 10001
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: mock
          image: $mock_image
          imagePullPolicy: IfNotPresent
          command: ["python3", "-B", "/app/mock.py"]
          env:
            - name: MOCK_ROLE
              value: target
            - name: MOCK_MODEL
              value: kind-target-model
            - name: MOCK_API_KEYS
              value: target-test-token,judge-test-token
          ports:
            - name: http
              containerPort: 8000
          readinessProbe:
            httpGet:
              path: /v1/models
              port: http
            periodSeconds: 3
            timeoutSeconds: 2
          resources:
            requests:
              cpu: 10m
              memory: 32Mi
            limits:
              cpu: 100m
              memory: 128Mi
          volumeMounts:
            - name: mock-code
              mountPath: /app
              readOnly: true
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop: ["ALL"]
      volumes:
        - name: mock-code
          configMap:
            name: evalhub-kind-openai-mock-code
---
apiVersion: v1
kind: Service
metadata:
  name: evalhub-kind-mock-target
  namespace: system
  annotations:
    io.evalhub.kind-smoke.cluster: $KIND_CLUSTER_NAME
spec:
  selector:
    app: evalhub-kind-mock-target
  ports:
    - name: http
      port: 8000
      targetPort: http
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: evalhub-kind-mock-judge
  namespace: system
  annotations:
    io.evalhub.kind-smoke.cluster: $KIND_CLUSTER_NAME
spec:
  replicas: 1
  selector:
    matchLabels:
      app: evalhub-kind-mock-judge
  template:
    metadata:
      labels:
        app: evalhub-kind-mock-judge
    spec:
      securityContext:
        runAsNonRoot: true
        runAsUser: 10001
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: mock
          image: $mock_image
          imagePullPolicy: IfNotPresent
          command: ["python3", "-B", "/app/mock.py"]
          env:
            - name: MOCK_ROLE
              value: judge
            - name: MOCK_MODEL
              value: kind-judge-model
            - name: MOCK_API_KEYS
              value: judge-test-token
          ports:
            - name: http
              containerPort: 8000
          readinessProbe:
            httpGet:
              path: /v1/models
              port: http
            periodSeconds: 3
            timeoutSeconds: 2
          resources:
            requests:
              cpu: 10m
              memory: 32Mi
            limits:
              cpu: 100m
              memory: 128Mi
          volumeMounts:
            - name: mock-code
              mountPath: /app
              readOnly: true
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop: ["ALL"]
      volumes:
        - name: mock-code
          configMap:
            name: evalhub-kind-openai-mock-code
---
apiVersion: v1
kind: Service
metadata:
  name: evalhub-kind-mock-judge
  namespace: system
  annotations:
    io.evalhub.kind-smoke.cluster: $KIND_CLUSTER_NAME
spec:
  selector:
    app: evalhub-kind-mock-judge
  ports:
    - name: http
      port: 8000
      targetPort: http
YAML

  # The mock source is mounted from a ConfigMap, but Python has already loaded
  # the old module in a running process. Restart both mocks so source changes
  # are active after every dev-deploy.
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout restart \
    deployment/evalhub-kind-mock-target deployment/evalhub-kind-mock-judge
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout status deployment/evalhub-kind-mock-target --timeout=180s
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout status deployment/evalhub-kind-mock-judge --timeout=180s
  log PASS "Mock target and judge deployments are Ready."
}

check_service_health() {
  local service="$1" remote_port="$2" scheme="$3" path="$4" expected="$5"
  local local_port log_file http_code body attempt
  local_port="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')"
  log_file="$WORK_DIR/port-forward-${service}.log"
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system port-forward \
    --address 127.0.0.1 "service/$service" "${local_port}:${remote_port}" >"$log_file" 2>&1 &
  PORT_FORWARD_PID=$!

  http_code=""
  body=""
  for attempt in {1..10}; do
    if ! kill -0 "$PORT_FORWARD_PID" 2>/dev/null; then
      sed -n '1,80p' "$log_file" >&2 || true
      fail "Port-forward for service $service exited unexpectedly."
    fi
    # curl may not create its output file when the connection is refused while
    # kubectl port-forward is starting. Create it before each probe so reading
    # the body remains safe even when curl receives no response.
    : >"$WORK_DIR/health-body"
    if [[ "$scheme" == https ]]; then
      http_code="$(curl --silent --output "$WORK_DIR/health-body" --write-out '%{http_code}' \
        --insecure --connect-timeout 2 --max-time 4 \
        "https://127.0.0.1:${local_port}${path}" 2>/dev/null || true)"
    else
      http_code="$(curl --silent --output "$WORK_DIR/health-body" --write-out '%{http_code}' \
        --connect-timeout 2 --max-time 4 \
        "http://127.0.0.1:${local_port}${path}" 2>/dev/null || true)"
    fi
    body="$(<"$WORK_DIR/health-body")"
    if [[ "$http_code" == 200 && ( -z "$expected" || "$body" == *"$expected"* ) ]]; then
      break
    fi
    sleep 1
  done

  kill "$PORT_FORWARD_PID" >/dev/null 2>&1 || true
  wait "$PORT_FORWARD_PID" 2>/dev/null || true
  PORT_FORWARD_PID=""
  [[ "$http_code" == 200 ]] || fail "$service health endpoint returned HTTP ${http_code:-no response}."
  [[ -z "$expected" || "$body" == *"$expected"* ]] ||
    fail "$service health response did not contain the expected model identifier."
  log PASS "$service health endpoint returned HTTP 200."
}

check_evalhub_health() {
  local http_code attempt
  local body_file="$WORK_DIR/evalhub-health-body"
  log INFO "Checking EvalHub health through https://127.0.0.1:${API_HOST_ACCESS_PORT}."
  http_code=""
  for attempt in {1..5}; do
    : >"$body_file"
    http_code="$(curl --silent --output "$body_file" --write-out '%{http_code}' \
      --insecure --connect-timeout 2 --max-time 3 \
      "https://127.0.0.1:${API_HOST_ACCESS_PORT}/api/v1/health" 2>/dev/null || true)"
    if [[ "$http_code" == 200 ]]; then
      break
    fi
    sleep 1
  done
  if [[ "$http_code" == 200 ]]; then
    log PASS "EvalHub health endpoint returned HTTP 200 through the localhost NodePort."
    return
  fi

  fail "EvalHub health endpoint through NodePort at https://127.0.0.1:${API_HOST_ACCESS_PORT} returned HTTP ${http_code:-no response}."
}

configure_airgap_job_egress() {
  local policy_name=evalhub-dev-airgap-egress owner
  if [[ "$AIRGAP" != true ]]; then
    if kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get networkpolicy "$policy_name" >/dev/null 2>&1; then
      owner="$(kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get networkpolicy "$policy_name" \
        -o 'go-template={{if .metadata.annotations}}{{index .metadata.annotations "io.evalhub.kind-smoke.cluster"}}{{end}}')"
      [[ "$owner" == "$KIND_CLUSTER_NAME" ]] ||
        fail "NetworkPolicy/$policy_name exists and is not owned by this dev-deploy cluster; refusing to delete it."
      kubectl --kubeconfig "$KUBECONFIG_FILE" -n system delete networkpolicy "$policy_name"
      log INFO "Removed the script-managed air-gap policy because AIRGAP=false."
    fi
    return 0
  fi

  check_resource_ownership networkpolicy "$policy_name" system
  log INFO "Restricting evaluation-job egress in namespace system to cluster DNS and namespace system."
  kubectl --kubeconfig "$KUBECONFIG_FILE" apply -f - <<YAML
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: $policy_name
  namespace: system
  annotations:
    io.evalhub.kind-smoke.cluster: $KIND_CLUSTER_NAME
spec:
  podSelector:
    matchLabels:
      app: evalhub
      component: evaluation-job
  policyTypes:
    - Egress
  egress:
    - to:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: system
    - to:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: kube-system
          podSelector:
            matchLabels:
              k8s-app: kube-dns
      ports:
        - protocol: UDP
          port: 53
        - protocol: TCP
          port: 53
YAML
  log PASS "External egress is denied for evaluation jobs; system services and DNS remain reachable."
}

verify_deployment() {
  log INFO "Checking the operator, EvalHub service, and mock service readiness."
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout status \
    deployment/trustyai-service-operator-controller-manager --timeout=300s
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout status \
    deployment/evalhub-local --timeout=300s
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout status \
    deployment/evalhub-kind-mock-target --timeout=180s
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout status \
    deployment/evalhub-kind-mock-judge --timeout=180s
  # The operator can still re-render the Deployment after a rollout reports
  # complete, so confirm the API pod set has settled before callers connect.
  wait_for_stable_evalhub
  check_evalhub_health
  check_service_health evalhub-kind-mock-target 8000 http /v1/models kind-target-model
  check_service_health evalhub-kind-mock-judge 8000 http /v1/models kind-judge-model
  log PASS "All deployed components passed their readiness and basic health checks."
}

main() {
  local adapter contrib_required_file
  if [[ "${1:-}" == --help || "${1:-}" == -h ]]; then
    usage
    return 0
  fi
  (($# == 0)) || fail "Unexpected argument: $1. Run make dev-deploy-help for supported inputs."
  validate_inputs
  trap cleanup EXIT
  log INFO "Deploying EvalHub development environment to kind cluster '$KIND_CLUSTER_NAME'."
  log INFO "Selected adapter frameworks: ${SELECTED_ADAPTERS[*]}"
  if ((${#ADAPTER_IMAGE_OVERRIDES[@]})); then
    log INFO "Using prebuilt adapter images instead of building them: ${ADAPTER_IMAGE_OVERRIDES[*]}"
  fi
  log INFO "This applies a CRD and cluster-scoped RBAC to this kind cluster, plus resources in namespace system."
  check_prerequisites
  check_repository eval-hub "$EVALHUB_REPO" Containerfile
  OPERATOR_REPO="$(find_repo_checkout trustyai-service-operator Dockerfile)"
  check_repository trustyai-service-operator "$OPERATOR_REPO" Dockerfile
  if [[ -n "$GENERATION_GUARDRAILS" && ! -f "$OPERATOR_REPO/controllers/evalhub/generation_guardrails.go" ]]; then
    fail "The generation profile needs the operator checkout with the RHAI-17753 integration (PR #1163)."
  fi
  if contrib_adapter_build_required; then
    for adapter in "${SELECTED_ADAPTERS[@]}"; do
      case "$adapter" in
        inspect|followbench|lighteval|ruler|ifbench)
          adapter_build_required "$adapter" || continue
          contrib_required_file="adapters/$adapter/Containerfile"
          if [[ -z "$CONTRIB_REPO" ]]; then
            CONTRIB_REPO="$(find_repo_checkout eval-hub-contrib "$contrib_required_file")"
          fi
          check_repository eval-hub-contrib "$CONTRIB_REPO" "$contrib_required_file"
          ;;
      esac
    done
  fi
  if adapter_build_required lm-evaluation-harness; then
    LMES_REPO="$(find_repo_checkout lm-evaluation-harness Dockerfile.lmes-job)"
    check_repository lm-evaluation-harness "$LMES_REPO" Dockerfile.lmes-job
  fi

  WORK_DIR="$(mktemp -d /tmp/evalhub-dev-deploy.XXXXXX)"
  preflight_existing_airgap_cluster
  build_images
  ensure_cluster
  ensure_registry
  publish_images
  configure_registry_mirrors
  prepare_namespace_and_certificates
  prepare_generation
  render_operator_overlay
  install_operator_and_evalhub
  restart_workloads_on_redeploy
  install_host_api_service
  install_nodeport_ingress_policy
  install_mock_services
  configure_airgap_job_egress
  verify_deployment
  verify_generation
  record_deployment_manifest

  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get pods,services,evalhub
  log PASS "EvalHub development environment is deployed."
  log INFO "Dedicated kubeconfig: $KUBECONFIG_FILE"
  log INFO "Use it without changing your default context: KUBECONFIG='$KUBECONFIG_FILE' kubectl get pods -n system"
  log INFO "EvalHub API URL (local self-signed TLS): https://127.0.0.1:${API_HOST_ACCESS_PORT}"
  log INFO "No evaluation job was submitted; API behavior tests are intentionally separate."
}

main "$@"
