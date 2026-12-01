# Kind collection generation configuration for dev-deploy.sh.

validate_generation_inputs() {
  case "$GENERATION_GUARDRAILS" in
    "") return ;;
    off|on) ;;
    *) fail "GENERATION_GUARDRAILS must be off or on." ;;
  esac
  [[ "$AIRGAP" == false ]] ||
    fail "The generation development profile needs AIRGAP=false for the configured model endpoint."
  if [[ "$GENERATION_GUARDRAILS" == on ]]; then
    [[ -f "$GENERATION_GUARDRAILS_POLICY" && -r "$GENERATION_GUARDRAILS_POLICY" ]] ||
      fail "Set GENERATION_GUARDRAILS_POLICY to the approved NeMo policy ConfigMap manifest."
  fi
  if [[ -n "$GENERATION_MODEL_URL" ]]; then
    [[ "$GENERATION_MODEL_URL" =~ ^https?://[^/@[:space:]]+(/[^@[:space:]]*)?$ &&
       "$GENERATION_MODEL_URL" != *\?* && "$GENERATION_MODEL_URL" != *\#* ]] ||
      fail "GENERATION_MODEL_URL must be an HTTP(S) base URL without credentials, query or fragment."
  fi
  if [[ -n "$GENERATION_MODEL_SECRET_REF" ]]; then
    [[ "$GENERATION_MODEL_SECRET_REF" =~ ^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$ ]] ||
      fail "GENERATION_MODEL_SECRET_REF must be a Kubernetes Secret name."
  fi
}

prepare_generation() {
  [[ -n "$GENERATION_GUARDRAILS" ]] || return 0
  if [[ -z "$GENERATION_MODEL_URL" ]]; then
    local address
    "$CONTAINER_RUNTIME" exec "$GENERATION_OLLAMA_CONTAINER" ollama show "$GENERATION_MODEL_NAME" >/dev/null ||
      fail "Start $GENERATION_OLLAMA_CONTAINER and pull $GENERATION_MODEL_NAME using the Kind container engine."
    address="$(generation_ollama_address)"
    if [[ -z "$address" ]]; then
      "$CONTAINER_RUNTIME" network connect kind "$GENERATION_OLLAMA_CONTAINER"
      address="$(generation_ollama_address)"
    fi
    [[ "$address" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]] ||
      fail "Ollama did not get an IPv4 address on the kind network."
    GENERATION_MODEL_URL="http://$address:11434/v1"
  fi
  if [[ "$GENERATION_GUARDRAILS" == on ]]; then
    local policy="$WORK_DIR/generation-policy.json"
    kubectl --kubeconfig "$KUBECONFIG_FILE" -n system create --dry-run=client \
      -f "$GENERATION_GUARDRAILS_POLICY" -o json >"$policy"
    GENERATION_POLICY_NAME="$(jq -er 'select(.apiVersion == "v1" and .kind == "ConfigMap" and .immutable == true) | .metadata.name' "$policy")" ||
      fail "The guardrail policy must be a named immutable ConfigMap in namespace system."
    GENERATION_POLICY_IMAGE="$(jq -er '
      .metadata.annotations["trustyai.opendatahub.io/evalhub-generation-guardrails-contract"] |
      fromjson | .image | select(test("@sha256:[a-f0-9]{64}$"))
    ' "$policy")" || fail "The policy release contract must identify a digest-pinned NeMo image."
    validate_image_reference "$GENERATION_POLICY_IMAGE" || fail "Invalid NeMo image in the policy release contract."
    check_resource_ownership configmap "$GENERATION_POLICY_NAME" system
    kubectl --kubeconfig "$KUBECONFIG_FILE" annotate --local -f "$policy" \
      "io.evalhub.kind-smoke.cluster=$KIND_CLUSTER_NAME" --overwrite -o yaml |
      kubectl --kubeconfig "$KUBECONFIG_FILE" -n system apply -f -
  fi
  log INFO "Configured generation with model $GENERATION_MODEL_NAME and guardrails $GENERATION_GUARDRAILS."
}

generation_ollama_address() {
  "$CONTAINER_RUNTIME" inspect "$GENERATION_OLLAMA_CONTAINER" |
    jq -r '.[0].NetworkSettings.Networks.kind.IPAddress // ""'
}

render_generation_overlay() {
  local overlay="$1" enable_nemo=false
  # Keep the NeMo controller available when disabling the profile so it can
  # finalize a previously managed operand. Only install the component on demand.
  if [[ "$GENERATION_GUARDRAILS" == on ]] ||
     [[ -n "$(kubectl --kubeconfig "$KUBECONFIG_FILE" get crd \
       nemoguardrails.trustyai.opendatahub.io --ignore-not-found -o name)" ]]; then
    check_resource_ownership crd nemoguardrails.trustyai.opendatahub.io
    enable_nemo=true
    sed -i '/^components:$/a\  - ../../components/nemo-guardrails' "$overlay/kustomization.yaml"
  fi
  if [[ -z "$GENERATION_GUARDRAILS" && "$enable_nemo" == false ]]; then
    return 0
  fi
  local mode=required dev=false
  if [[ "$GENERATION_GUARDRAILS" == off ]]; then
    mode=dev_bypass
    dev=true
  fi
  # JSON is valid YAML. Use a patch file so strings supplied by the policy are
  # escaped without being interpreted as YAML or shell expressions.
  jq -n --argjson nemo "$enable_nemo" --arg mode "$mode" --arg dev "$dev" \
    --arg policy "$GENERATION_POLICY_NAME" '
    [
      {op:"add", path:"/spec/template/spec/containers/0/env/-", value:{name:"EVALHUB_DEV_DEPLOYMENT",value:$dev}},
      {op:"add", path:"/spec/template/spec/containers/0/env/-", value:{name:"EVALHUB_GENERATION_GUARDRAILS_MODE",value:$mode}}
    ] +
    (if $nemo then [{op:"add",path:"/spec/template/spec/containers/0/args/-",value:"--enable-services=NEMO_GUARDRAILS"}] else [] end) +
    (if $policy != "" then [
      {op:"add",path:"/spec/template/spec/containers/0/env/-",value:{name:"EVALHUB_GENERATION_GUARDRAILS_POLICY_CONFIGMAP",value:$policy}}
    ] else [] end)
  ' >"$overlay/generation-patch.json"
  cat >>"$overlay/kustomization.yaml" <<'YAML'
  - target:
      kind: Deployment
      name: controller-manager
    path: generation-patch.json
YAML
  # The existing base env entry comes from this Kustomize parameter.
  if [[ -n "$GENERATION_POLICY_IMAGE" ]]; then
    replace_env_value "$overlay/../../base/params.env" nemo-guardrails-image "$GENERATION_POLICY_IMAGE"
  fi
}

prepare_generation_guardrail_tls() {
  [[ "$GENERATION_GUARDRAILS" == on ]] || return 0
  local operand="" owner_uid name attempt cert_dir="$WORK_DIR/certs"
  owner_uid="$(kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get evalhub evalhub-local -o jsonpath='{.metadata.uid}')"
  for ((attempt=0; attempt<90; attempt++)); do
    operand="$(kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get nemoguardrails -o json |
      jq -r --arg owner "$owner_uid" '
        .items[] | select(any(.metadata.ownerReferences[]?; .uid == $owner and .kind == "EvalHub")) |
        .metadata.name
      ')"
    [[ -n "$operand" ]] && break
    sleep 2
  done
  [[ "$operand" =~ ^evalhub-checks-[a-f0-9]+$ ]] ||
    fail "The operator did not create the generation guardrail operand. Check the policy contract and operator revision."
  name="$operand.system.svc"
  check_resource_ownership secret "$operand-tls" system
  make_certificate "$cert_dir" generation-guardrails "$name" "DNS:$name,DNS:$name.cluster.local"
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system create secret tls "$operand-tls" \
    --cert="$cert_dir/generation-guardrails.crt" --key="$cert_dir/generation-guardrails.key" --dry-run=client -o yaml |
    kubectl --kubeconfig "$KUBECONFIG_FILE" annotate --local -f - \
      "io.evalhub.kind-smoke.cluster=$KIND_CLUSTER_NAME" -o yaml |
    kubectl --kubeconfig "$KUBECONFIG_FILE" -n system apply -f -
  # The operator owns this ConfigMap. Patch only the data key supplied by
  # OpenShift's service CA controller in a product cluster.
  for ((attempt=0; attempt<90; attempt++)); do
    if [[ -n "$(kubectl --kubeconfig "$KUBECONFIG_FILE" -n system get configmap "$operand-serving-ca" --ignore-not-found -o name)" ]]; then
      jq -n --rawfile cert "$cert_dir/generation-guardrails.crt" '{data:{"service-ca.crt":$cert}}' \
        >"$WORK_DIR/generation-ca-patch.json"
      kubectl --kubeconfig "$KUBECONFIG_FILE" -n system patch configmap "$operand-serving-ca" \
        --type=merge --patch-file "$WORK_DIR/generation-ca-patch.json"
      return 0
    fi
    sleep 2
  done
  fail "The operator did not create the generation guardrail service CA ConfigMap."
}

verify_generation() {
  [[ -n "$GENERATION_GUARDRAILS" ]] || return 0
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system wait --timeout=300s \
    --for=condition=GenerationGuardrailsReady evalhub/evalhub-local ||
    fail "Generation guardrails setup did not become ready. Verify the local operator includes the RHAI-17753 integration and check the EvalHub conditions."
  # Reconciliation may update the Deployment after the custom resource was created.
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout status deployment/evalhub-local --timeout=300s
}
