#!/usr/bin/env bash
# One-time provisioning on a freshly seeded synthetic pilot, from the operator's machine.
set -euo pipefail
umask 077

: "${PILOT_URL:?Set the verified HTTPS deployment origin}"
: "${PILOT_DIR:?Set the private operator directory containing admin.json}"
[[ $PILOT_URL =~ ^https://[a-zA-Z0-9.-]+(:[0-9]+)?$ ]] || { echo 'Expected an HTTPS origin without a path' >&2; exit 1; }
cd "$PILOT_DIR"
[[ -f admin.json && ! -e accounts ]] || { echo 'Missing admin.json or accounts already provisioned' >&2; exit 1; }

api() {
  local identity=$1 path=$2
  shift 2
  jq -er '.key | strings | select(startswith("ta_")) | "X-API-Key: " + .' "$identity" |
    curl -qfsS --max-time 30 -H @- -H 'Content-Type: application/json' "$@" "$PILOT_URL$path"
}

# Do not add pilot accounts to an existing project database or resume a partial run.
api admin.json /auth/keys | jq -e 'length == 1 and .[0].user_name == "pilot-operator"' >/dev/null
api admin.json /projects | jq -e '. == []' >/dev/null
mkdir accounts
api admin.json /projects -d '{"name":"PPN synthetic pilot"}' > accounts/project.json
project=$(jq -er '.id | select(length > 0)' accounts/project.json)
api admin.json /projects -d '{"name":"Restricted control"}' > accounts/control.json

provision() {
  local user=$1 role=$2 file="accounts/$1.json"
  api admin.json /auth/users -d "{\"name\":\"$user\"}" >/dev/null
  api admin.json "/projects/$project/permissions" -X PUT \
    -d "{\"user_name\":\"$user\",\"role\":\"$role\"}" >/dev/null
  api admin.json /auth/keys -d "{\"user_name\":\"$user\",\"label\":\"pilot-$user\"}" > "$file"
  api "$file" /auth/me | jq -e --arg user "$user" '.user_name == $user' >/dev/null
  api "$file" /projects | jq -e --arg id "$project" 'map(.id) == [$id]' >/dev/null
  printf '%s: %s, key ID %s\n' "$user" "$role" "$(jq -er .id "$file")"
}

provision runner write
provision orb write
provision coordinator admin
provision reader read
provision replacement write
printf 'Synthetic project: %s\n' "$project"
