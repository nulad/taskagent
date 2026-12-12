#!/usr/bin/env bash
# Run on the operator's local machine, not in a disposable orb.
set -euo pipefail
umask 077

: "${PILOT_BOX:?Set the personal Box selector}"
: "${PILOT_DEPLOYMENT:?Set the deployment name}"
dir=${PILOT_BACKUP_DIR:-"$HOME/Backups/taskagent"}
mkdir -p "$dir"

stage=$(mktemp -d "$dir/.download-XXXXXXXX")
name="taskagent-$(date -u +%Y%m%d-%H%M%SZ)-${stage##*-}.db"
created=no
remote() {
  # Expand the data directory on the Box, not on the backup machine.
  local path='"${AMP_DEPLOYMENT_DATA_DIRECTORY:?}/'"$name"'"'
  amp boxes exec "$PILOT_BOX" --deployment "$PILOT_DEPLOYMENT" --as-app --timeout 600 -- \
    "$1 $path"
}
cleanup() {
  rm -f "$stage/$name" "$stage/$name.sha256"
  rmdir "$stage"
  if [[ $created == yes ]]; then
    remote 'rm -f'
  fi
}
trap cleanup EXIT

remote 'TASKAGENT_DB_PATH="${AMP_DEPLOYMENT_DATA_DIRECTORY:?}/taskagent.db" ./taskagent backup'
created=yes
digest=$(remote sha256sum | awk 'NR == 1 {print $1}')
[[ $digest =~ ^[0-9a-f]{64}$ ]] || { echo 'Invalid snapshot checksum' >&2; exit 1; }
amp boxes cp "$PILOT_BOX:$name" "$stage/$name" --deployment "$PILOT_DEPLOYMENT"
chmod 600 "$stage/$name"
printf '%s  %s\n' "$digest" "$name" > "$stage/$name.sha256"
(cd "$stage" && shasum -a 256 -c "$name.sha256")

# Publish the database last so a visible snapshot always has its checksum.
ln "$stage/$name.sha256" "$dir/$name.sha256"
ln "$stage/$name" "$dir/$name"
printf 'Verified local backup: %s\nKeep the matching .sha256 file.\n' "$dir/$name"
