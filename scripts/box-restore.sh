#!/usr/bin/env bash
# Offline restore only. Never replace the Box or start a second writable server.
set -euo pipefail
umask 077

if [[ $# != 1 || $1 != *.db || ! -f $1 || ! -f $1.sha256 ]]; then
  echo 'Usage: scripts/box-restore.sh SNAPSHOT.db (requires SNAPSHOT.db.sha256 beside it)' >&2
  exit 1
fi
snapshot=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
# Hash the selected database, never a path supplied by the checksum file.
actual=$(shasum -a 256 < "$snapshot")
if [[ $(< "$snapshot.sha256") != "${actual%% *}  ${snapshot##*/}" ]]; then
  echo 'Snapshot checksum or filename mismatch; restore cancelled' >&2
  exit 1
fi

recovery="${snapshot%.db}.restored"
cd "$(dirname "$0")/.."
mkdir "$recovery"
if ! TASKAGENT_DB_PATH="$recovery/taskagent.db" go run ./cmd/server restore "$snapshot"; then
  rmdir "$recovery"
  exit 1
fi
printf 'Verified local restore: %s/taskagent.db\n' "$recovery"
