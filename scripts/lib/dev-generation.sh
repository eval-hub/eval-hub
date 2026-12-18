# Kind collection generation configuration for dev-deploy.sh.

validate_generation_inputs() {
  case "$GENERATION_GUARDRAILS" in
    "") return ;;
    off|on) ;;
    *) fail "GENERATION_GUARDRAILS must be off or on." ;;
  esac
  [[ "$AIRGAP" == false ]] ||
    fail "The generation development profile needs AIRGAP=false for the configured model endpoint."
  if [[ "$GENERATION_GUARDRAILS" == on && -n "$GENERATION_GUARDRAILS_POLICY" ]]; then
    [[ -f "$GENERATION_GUARDRAILS_POLICY" && -r "$GENERATION_GUARDRAILS_POLICY" ]] ||
      fail "GENERATION_GUARDRAILS_POLICY must point to a readable NeMo policy ConfigMap manifest."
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
    GENERATION_MODEL_URL="$(generation_ollama_url "$GENERATION_MODEL_NAME")"
  fi
  if [[ "$GENERATION_GUARDRAILS" == on ]]; then
    # The NeMo reconciler looks up a Route even for checks-only operands.
    # Reuse the operator's test API on Kind, where there is no router.
    if [[ -z "$(kubectl --kubeconfig "$KUBECONFIG_FILE" get crd routes.route.openshift.io --ignore-not-found -o name)" ]]; then
      kubectl --kubeconfig "$KUBECONFIG_FILE" create -f "$OPERATOR_REPO/tests/crds/route_crd.yaml"
    fi
    kubectl --kubeconfig "$KUBECONFIG_FILE" wait --timeout=60s --for=condition=Established crd/routes.route.openshift.io
    local policy="$WORK_DIR/generation-policy.json"
    if [[ -z "$GENERATION_GUARDRAILS_POLICY" ]]; then
      render_kind_generation_policy >"$policy"
    else
      kubectl --kubeconfig "$KUBECONFIG_FILE" -n system create --dry-run=client \
        -f "$GENERATION_GUARDRAILS_POLICY" -o json >"$policy"
    fi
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

generation_ollama_url() {
  local model="$1" address
  "$CONTAINER_RUNTIME" exec "$GENERATION_OLLAMA_CONTAINER" ollama show "$model" >/dev/null ||
    fail "Start $GENERATION_OLLAMA_CONTAINER and pull $model using the Kind container engine."
  address="$(generation_ollama_address)"
  if [[ -z "$address" ]]; then
    "$CONTAINER_RUNTIME" network connect kind "$GENERATION_OLLAMA_CONTAINER" >&2
    address="$(generation_ollama_address)"
  fi
  [[ "$address" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]] ||
    fail "Ollama did not get an IPv4 address on the kind network."
  printf 'http://%s:11434/v1\n' "$address"
}

render_kind_generation_policy() {
  local directory="$EVALHUB_REPO/examples/generation/kind-policy"
  local judge="qwen3:4b-instruct" url config revision
  url="$(generation_ollama_url "$judge")"
  config="$(jq -n --rawfile config "$directory/config.json" \
    --rawfile flows "$directory/rails.co" --rawfile actions "$directory/actions.py" \
    --arg url "$url" --arg model "$judge" '
    {"config.yaml": $config, "rails.co": $flows, "actions.py": $actions, "judge.json": ({url: $url, model: $model} | tojson)}
  ')"
  revision="$(printf '%s' "$config" | openssl dgst -sha256 -r)"
  jq -n --argjson data "$config" --arg revision "${revision:0:16}" \
    --arg image "quay.io/trustyai/nemo-guardrails-server@sha256:bf08994e25d84f03b5182f5505cb8358e99e2d5a8879a64728322fd569b6c327" '
    ($data["config.yaml"] | fromjson | .rails.config.hf_classifier) as $classifiers |
    {
      apiVersion: "v1", kind: "ConfigMap", immutable: true, data: $data,
      metadata: {
        name: ("evalhub-kind-generation-policy-" + $revision), namespace: "system",
        annotations: {
          "trustyai.opendatahub.io/evalhub-generation-guardrails-contract": ({
            image: $image,
            policy: {
              version: ("kind-" + $revision),
              input: {
                language: "evalhub check English",
                prompt_injection: "evalhub check prompt injection",
                exfiltration: "evalhub check exfiltration intent",
                topic_relevance: "evalhub check evaluation topic"
              },
              output: {
                content_safety: "evalhub check content safety",
                sensitive_data: "evalhub check sensitive output"
              }
            },
            detectors: {
              "evalhub check English": "fast-langdetect-1.0.0-lid.176.ftz",
              "evalhub check prompt injection": ($classifiers["prompt-injection"] | .model + "@" + .parameters.revision),
              "evalhub check exfiltration intent": ($data["judge.json"] | fromjson | .model),
              "evalhub check evaluation topic": "qdrant/all-MiniLM-L6-v2-onnx@5f1b8cd78bc4fb444dd171e59b18f3a3af89a079",
              "evalhub check content safety": ($classifiers["guardian-hap"] | .model + "@" + .parameters.revision),
              "evalhub check sensitive output": "presidio-analyzer-2.2.359-en-core-web-lg-3.8.0"
            }
          } | tojson)
        }
      }
    }
  '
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
    awk '{ print } /^components:$/ { print "  - ../../components/nemo-guardrails" }' \
      "$overlay/kustomization.yaml" >"$overlay/kustomization.tmp"
    mv "$overlay/kustomization.tmp" "$overlay/kustomization.yaml"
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
  GENERATION_GUARDRAIL_OPERAND="$operand"
  check_resource_ownership secret "$operand-tls" system
  make_certificate "$cert_dir" generation-guardrails "$name" "DNS:$name,DNS:$name.cluster.local"
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system create secret tls "$operand-tls" \
    --cert="$cert_dir/generation-guardrails.crt" --key="$cert_dir/generation-guardrails.key" --dry-run=client -o yaml |
    kubectl --kubeconfig "$KUBECONFIG_FILE" annotate --local -f - \
      "io.evalhub.kind-smoke.cluster=$KIND_CLUSTER_NAME" -o yaml |
    kubectl --kubeconfig "$KUBECONFIG_FILE" -n system apply -f -
  # The operator owns both ConfigMaps. Fill the data key normally populated
  # by OpenShift for the worker (serving-ca) and the NeMo proxy (ca-bundle).
  local bundle
  jq -n --rawfile cert "$cert_dir/generation-guardrails.crt" '{data:{"service-ca.crt":$cert}}' \
    >"$WORK_DIR/generation-ca-patch.json"
  for bundle in "$operand-serving-ca" "$operand-ca-bundle"; do
    kubectl --kubeconfig "$KUBECONFIG_FILE" -n system wait --timeout=180s --for=create "configmap/$bundle"
    kubectl --kubeconfig "$KUBECONFIG_FILE" -n system patch configmap "$bundle" \
      --type=merge --patch-file "$WORK_DIR/generation-ca-patch.json"
  done
  # Its init container reads the CA bundle once, before the initial patch.
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system wait --timeout=180s --for=create "deployment/$operand"
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout restart "deployment/$operand"
}

verify_generation() {
  [[ -n "$GENERATION_GUARDRAILS" ]] || return 0
  local attempt
  if [[ "$GENERATION_GUARDRAILS" == on ]]; then
    kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout status \
      "deployment/$GENERATION_GUARDRAIL_OPERAND" --timeout=300s
    kubectl --kubeconfig "$KUBECONFIG_FILE" -n system wait --timeout=180s \
      --for=jsonpath='{.status.phase}'=Ready "nemoguardrails/$GENERATION_GUARDRAIL_OPERAND"
    # The NeMo Deployment belongs to the NeMo CR rather than EvalHub.
    # Requeue EvalHub until it observes the ready operand and CA.
    for ((attempt=0; attempt<36; attempt++)); do
      kubectl --kubeconfig "$KUBECONFIG_FILE" -n system annotate evalhub/evalhub-local \
        "io.evalhub.kind-smoke.guardrail-rollout=$(date -u +%Y-%m-%dT%H:%M:%SZ)" --overwrite >/dev/null
      if kubectl --kubeconfig "$KUBECONFIG_FILE" -n system wait --timeout=5s \
        --for=condition=GenerationGuardrailsReady evalhub/evalhub-local 2>/dev/null; then
        break
      fi
    done
    ((attempt < 36)) ||
      fail "EvalHub did not observe the ready NeMo operand. Check the GenerationGuardrailsReady condition."
  else
    kubectl --kubeconfig "$KUBECONFIG_FILE" -n system wait --timeout=300s \
      --for=condition=GenerationGuardrailsReady evalhub/evalhub-local ||
      fail "Generation was not configured. Verify the operator revision and EvalHub conditions."
  fi
  # Reconciliation may update the Deployment after the custom resource was created.
  kubectl --kubeconfig "$KUBECONFIG_FILE" -n system rollout status deployment/evalhub-local --timeout=300s
  if [[ "$GENERATION_GUARDRAILS" == on && -z "$GENERATION_GUARDRAILS_POLICY" ]]; then
    log INFO "Loading the pinned NeMo detector revisions and checking the Kind policy."
    kubectl --kubeconfig "$KUBECONFIG_FILE" -n system exec -i "deployment/$GENERATION_GUARDRAIL_OPERAND" \
      -c nemo-guardrails -- python - <"$EVALHUB_REPO/examples/generation/kind-policy/warm.py"
  fi
}
