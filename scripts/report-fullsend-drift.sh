#!/usr/bin/env bash
# Only print repository names and drift fields. Configuration values stay out of the report.
set -euo pipefail

echo '### Fullsend configuration drift'
status=0
report=$(fullsend repos status --json) || status=$?
# The CLI exits 1 for ordinary drift as well as errors. Reject partial or invalid reports.
count=$(yq -er '.github.repos | length' repos.yaml)
jq -e --argjson count "$count" --argjson status "$status" '
  .summary.total == $count and (.repos | length) == $count and $count > 0 and
  ($status == 0 or ($status == 1 and
    (.summary.drifted + .summary.not_installed + .summary.errored > 0)))
' <<< "$report" > /dev/null || { echo "Incomplete Fullsend status report" >&2; exit 1; }

# The Actions token may lack access to secret metadata on other repositories.
# In that case compare the public managed files without requesting more permissions.
compare_config() {
  local repo=$1 actual expected
  actual=$(gh api "repos/$repo/contents/.fullsend/config.yaml" -H 'Accept: application/vnd.github.raw+json' |
    yq -e -o=json '.' -) || return 1
  expected=$(REPO="$repo" yq -e -o=json '. as $root | .github.repos[] | select(.name == strenv(REPO)) |
    $root.defaults.config * $root.github.config * .config' repos.yaml) || return 1
  # Fullsend's YAML renderer can insert blank lines in a multiline trigger.
  jq -nr --argjson actual "$actual" --argjson expected "$expected" '
    def config: if .agents then .agents |= map(
      if .trigger then .trigger |= gsub("\n+"; "\n") else . end) else . end;
    if ($actual | config) == ($expected | config) then "matches" else "differs" end'
}

jq -c '.repos[]' <<< "$report" | while IFS= read -r entry; do
  repo=$(jq -r '.owner + "/" + .repo' <<< "$entry")
  if jq -e '.error' <<< "$entry" > /dev/null; then
    if ! result=$(compare_config "$repo"); then
      echo "- $repo — status and managed config unavailable"
      echo "::warning::Could not check Fullsend configuration for $repo" >&2
      continue
    fi
    echo "- $repo — managed config $result (full status unavailable)"
    echo "::warning::Could only check the public configuration for $repo" >&2
  else
    jq -r --arg repo "$repo" '"- " + $repo + " — " +
      (if .installed != true then "not installed"
       elif (.drifts | length) > 0 then "drift in " + ([.drifts[].field] | join(", "))
       else "current" end)' <<< "$entry"
  fi
done
