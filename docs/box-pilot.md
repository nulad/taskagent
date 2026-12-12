# Amp Box pilot: access and recovery

Use a dedicated, empty deployment for synthetic data only. Keep Linear authoritative. **Do not run the provisioning or backup commands until deployment is separately approved.** The Box itself is not the API endpoint.

## Before deployment

1. Choose a private folder on an encrypted local disk outside any checkout. Use a filesystem that supports hard links. The database contains task content, permissions and key hashes. The files themselves are **not encrypted**.
2. Use your own machine with Bash, curl, jq, `shasum` and an authenticated Amp CLI with `boxes exec --as-app` and `boxes cp`. The Amp account must control the Box. Restore requires Go 1.25.6+ and the matching Taskagent checkout, but no Box access.
3. Decide whether to allow a public HTTPS origin. Amp-private URLs require browser sign-in. Unattended clients need a reachable origin with Taskagent authentication. If public reachability is unacceptable, stop here. Leave browser CORS origins empty. Never send admin or storage credentials to a runner, orb, Space or project-wide environment.
4. Create `~/.config/taskagent-pilot` with mode 0700. Save these non-secret settings in `~/.config/taskagent-pilot/env`. Change the last line only if you want a different local destination.

```bash
export PILOT_BOX=nulad/ppn-task
export PILOT_DEPLOYMENT=taskagent
export PILOT_DIR="$HOME/.config/taskagent-pilot"
export PILOT_BACKUP_DIR="$HOME/Backups/taskagent"
```

## After approval: bootstrap once from the access operator's terminal

Run from the repository root. Check the deployment name, URL, ready status and release SHA with `amp boxes deployments nulad/ppn-task`. Copy the exact deployment origin without a trailing slash. Verify HTTPS, `GET /health` (200) and unauthenticated `GET /projects` (401, no redirect) before using any key. Never disable certificate validation or enable shell tracing.

```bash
set -euo pipefail
umask 077
source "$HOME/.config/taskagent-pilot/env"
export PILOT_URL='https://REPLACE_WITH_VERIFIED_DEPLOYMENT_HOST'
curl -qfsS "$PILOT_URL/health" | jq -e '.status == "ok"'
test "$(curl -qsS -o /dev/null -w '%{http_code}' "$PILOT_URL/projects")" = 401
```

The server command in `.amp/box.yaml` sets the database path only for that process. Set it explicitly in every one-off command. Seed into a private staging file so no key passes through terminal output. Do not seed a restored database.

```bash
test ! -e "$PILOT_DIR/admin.json"
amp boxes exec "$PILOT_BOX" --deployment "$PILOT_DEPLOYMENT" --as-app -- \
  'set -euC; umask 077; export TASKAGENT_DB_PATH="${AMP_DEPLOYMENT_DATA_DIRECTORY:?}/taskagent.db"; test -s "$TASKAGENT_DB_PATH"; ./taskagent seed --user pilot-operator --label bootstrap > "$AMP_DEPLOYMENT_DATA_DIRECTORY/pilot-admin.json"'
amp boxes cp "$PILOT_BOX:pilot-admin.json" "$PILOT_DIR/admin.json" --deployment "$PILOT_DEPLOYMENT"
chmod 600 "$PILOT_DIR/admin.json"
jq -e 'select(.user == "pilot-operator") | .key | strings | startswith("ta_")' "$PILOT_DIR/admin.json" >/dev/null
amp boxes exec "$PILOT_BOX" --deployment "$PILOT_DEPLOYMENT" --as-app -- \
  'rm "${AMP_DEPLOYMENT_DATA_DIRECTORY:?}/pilot-admin.json"'
scripts/box-auth.sh
```

If transfer fails, recover the staged file and verify it before removing it. Do not seed again. The script requires one operator key and no projects. It creates `PPN synthetic pilot` plus a hidden `Restricted control` project, verifies each identity and its project list, and refuses to repeat. If interrupted, preserve the private directory, inspect `GET /auth/keys` and `GET /projects` as the operator, and reconcile missing steps using the [project access API](../README.md#project-access). Revoke any issued key whose private copy was lost.

| Account | Pilot role | Recipient |
| --- | --- | --- |
| `pilot-operator` | Server admin | Access operator only |
| `runner` | Write | Local runner |
| `orb` | Write | Original test orb |
| `coordinator` | Project admin | Dedicated Space executor for transfers and role changes |
| `reader` | Read | Read-only test client |
| `replacement` | Write | Fresh orb only after retiring the original |

Move the `.key` value from each `accounts/<user>.json` into only that recipient's secret store, without pasting it into chat. Vault the operator key separately. Retain numeric key IDs and project IDs privately, then remove plaintext staging files. For CLI use `TASKAGENT_SERVER` set to the verified origin and `TASKAGENT_API_KEY` from that identity's secret. For MCP use the same origin plus `/mcp` with `X-API-Key`. If a shared connection would give every executor the same identity, use separate CLI environments instead. Verify `taskagent whoami` before writing.

Confirm the reader cannot create a task (403), writers cannot list keys (403), and the control project is hidden (404). Revoke the old orb key with `DELETE /auth/keys/{numeric-id}` as operator, verify 401, then transfer its claim as coordinator. Rotate keys by issuing and validating a replacement before revoking the old one. Record revocations separately from the database.

## Download a backup to your machine

Run from the repository root **on your local runner or in your own terminal**. An orb would save the files in the orb. No Taskagent API key, storage subscription or scheduled job is needed.

```bash
source "$HOME/.config/taskagent-pilot/env"
./scripts/box-backup.sh
```

The script takes a consistent online snapshot, verifies the download against the Box checksum and saves two owner-only files: `taskagent-<UTC date>-<time>Z-<suffix>.db` and its `.db.sha256` companion. Keep both together under their original names. Record the deployed Git commit alongside them. Never copy just the live database or store API keys with backups. External evidence files need separate storage.

Back up at the end of each working day and before upgrades, migrations or Box deletion. You can lose everything since the last download. Keep seven daily and four weekly pairs manually. Nothing prunes them automatically. Check for leftover staging files after an interrupted transfer, and retry if the script exits with an error.

## Restore a trusted pair locally

Supply the original pair privately on your local machine, never in chat. The checksum detects accidental changes, not malicious replacement of both files. From the matching checkout, substitute the actual `.db` path printed by the backup script:

```bash
./scripts/box-restore.sh "$HOME/Backups/taskagent/taskagent-20261212-180000Z-Ab123456.db"
```

The script verifies the pair and uses the Go server's restore command to check SQLite integrity, foreign keys and migration compatibility. It creates `<snapshot-stem>.restored/taskagent.db` beside the pair and refuses to reuse an existing recovery directory. It never contacts the Box or starts a server. To repeat a drill, move the previous recovery directory aside first.

Bind only to loopback for validation. Compare project IDs, owners, task versions, history, proof references and role checks against the saved inventory. Verify external evidence access separately. Reapply revocations since capture **before reopening traffic**. Record snapshot age and time to verified service. Keep only one writable service and stop on any discrepancy. Restoring the Box itself requires separate approval.
