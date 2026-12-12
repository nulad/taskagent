#!/usr/bin/env bash
set -euo pipefail

# Never load the operational Compose file, even when COMPOSE_FILE is set.
project="taskagent-smoke-$$-$RANDOM-$RANDOM"
file="$(dirname "$0")/compose.smoke.yml"
compose() { docker compose -p "$project" -f "$file" "$@"; }
trap 'compose down --volumes --rmi local' EXIT

compose build
key=$(compose run --rm -T taskagent seed --user admin --label bootstrap |
  jq -er 'select(.key) | .key | select(length > 0)')
compose up -d --no-build
address=$(compose port taskagent 8080)
[[ $address =~ ^127\.0\.0\.1:[0-9]+$ ]] || exit 1
url="http://$address"
curl -fsS --retry 30 --retry-connrefused --retry-delay 1 --max-time 5 "$url/health" |
  jq -e '.status == "ok"' >/dev/null

response=$(curl -sS --max-time 10 -w '\n%{http_code}' "$url/projects" \
  -H 'Content-Type: application/json' -H "X-API-Key: $key" \
  -d '{"name":"container-smoke"}')
[[ ${response##*$'\n'} == 201 ]] || { echo 'Project creation failed' >&2; exit 1; }
jq -e '(.id | length > 0) and .name == "container-smoke"' <<<"${response%$'\n'*}" >/dev/null
echo 'Container smoke test passed'
