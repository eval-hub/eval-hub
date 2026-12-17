#!/usr/bin/env bash
# Test the effective review policy with synthetic events. Dispatch only computes a route.
set -euo pipefail

dir=${1:?expected a directory containing config.yaml}
config="$dir/config.yaml"
yq -o=json "$config" | jq -e '
  [.agents[] | select(.name == "review")] as $reviews
  | if ($reviews | length) != 1 then error("Expected one review agent") else $reviews[0] end
  | .harness.env as $env
  | if $env.runner.REVIEW_CLOSE_ON_REJECT != "false" then error("Keep PR closure manual")
    elif $env.runner.REVIEW_FINDING_SEVERITY_THRESHOLD != "medium" or
         $env.sandbox.REVIEW_FINDING_SEVERITY_THRESHOLD != "medium" then
      error("Set both review severity thresholds to medium")
    elif ([$env.runner, $env.sandbox] | any(has("REVIEW_PROTECTED_PATHS"))) then
      error("Inherit protected paths from the pinned review agent in both environments")
    else true end' > /dev/null

# Run the same review definition once per workflow, even when several repos share it.
key=$(yq -o=json '.agents[] | select(.name == "review")' "$config" | shasum -a 256 | cut -d ' ' -f 1)
if [[ -f "$dir/$key.passed" ]]; then exit 0; fi

# Test the policy that will run when the switch is lifted, even during a shutdown.
# Work on a copy so the manifest and the configuration being linted stay intact.
test_dir=$(mktemp -d)
trap 'rm -rf "$test_dir"' EXIT
yq '.kill_switch = false' "$config" > "$test_dir/config.yaml"

check_route() {
  local kind=$1 labels=$2 expected=$3 name=${4:-} action=${5:-} result
  result=$(jq -n --arg kind "$kind" --argjson labels "$labels" --arg name "$name" --arg action "$action" '{
    repo: "eval-hub/eval-hub",
    actor: {id:"maintainer", kind:"human", role:"write"},
    entity: {kind:"change_proposal", id:1, url:"https://github.com/eval-hub/eval-hub/pull/1"},
    state: {labels:$labels},
    source: {system:"github", raw_type:"pull_request"},
    transition: {kind:$kind}
  } | if $kind == "label_changed" then
        .transition.label = {name:$name, action:$action}
      elif $kind == "comment_added" then
        .source.raw_type = "issue_comment" |
        .entity.linked_change_proposal = {id:1, url:.entity.url} |
        .entity.kind = "work_item" |
        .transition.comment = {command:$name, body:$name}
      else . end' |
    fullsend dispatch --config-dir "$test_dir" --route review --input-driver json --input-file -)
  # Evaluation errors can also return "skip". Only accept an actual trigger mismatch.
  if ! jq -e --arg want "$expected" '.decision == $want and
      ($want != "skip" or .reason == "trigger did not match")' <<< "$result" > /dev/null; then
    echo "Expected $expected for $kind${name:+ $name}${action:+ $action} with labels $labels, got $result" >&2
    exit 1
  fi
}

for event in opened synchronized marked_ready; do
  check_route "$event" '[]' run
  check_route "$event" '["other","skip-review"]' skip
done
check_route label_changed '["ready-for-review"]' run ready-for-review added
check_route label_changed '["ready-for-review","skip-review"]' skip ready-for-review added
check_route label_changed '[]' skip ready-for-review removed
check_route label_changed '["other"]' skip other added
check_route comment_added '[]' run /fs-review
check_route comment_added '["skip-review"]' run /fs-review
check_route comment_added '[]' skip /fs-fix
touch "$dir/$key.passed"
