# TaskAgent

TaskAgent is an AI-agent-native task manager for tracking projects and tasks through a small HTTP API and a scriptable CLI.

It is designed for humans and coding agents that need a predictable task backend: create projects, add tasks, list work by status, move tasks through a workflow, and integrate with automation using JSON over HTTP.

## Features

- Project and task management over HTTP
- Python CLI for day-to-day use and automation
- API-key authentication with a one-time bootstrap command
- SQLite persistence with automatic migrations
- Docker and Docker Compose deployment
- JSON responses by default, with human-readable CLI output where supported

## Status

TaskAgent is early software. The current server and CLI are usable for local and self-hosted workflows, but APIs and packaging may still change.

## Requirements

- Go 1.25+
- Docker 24+ and Docker Compose v2, if running with containers
- Python 3.10+, if using or developing the CLI

## Quick Start

Build and start the server with Docker Compose:

```bash
make compose-up
```

In another shell, create the first API key:

```bash
SEED_USER=admin LABEL=bootstrap make compose-run-seed
```

The seed command prints a generated API key once. Use that key for the CLI and HTTP API.

Install the CLI from the local package:

```bash
cd cli
pip install -e .
```

Log in and create your first task:

```bash
taskagent login --server http://localhost:8080 --key <your-api-key>
taskagent projects create --name default
taskagent projects list --format human
taskagent add --project default --title "Write README" --description "Draft public project docs"
taskagent list --format human
```

Check the server health endpoint:

```bash
curl http://localhost:8080/health
```

Expected response:

```json
{"status":"ok"}
```

## Running Locally

Run the Go server directly:

```bash
make run
```

By default this starts the API on `:8080` and stores SQLite data in `taskagent.db`.

Common development commands:

```bash
make build
make test
make lint
```

Container commands:

```bash
make docker-build
make compose-up
make compose-logs
make compose-down
make compose-smoke
```

`make compose-smoke` requires curl and jq. It builds a disposable Compose project with its own volume and loopback port, then removes it. To check an existing service, use `curl -fsS http://localhost:8080/health` instead.

## Configuration

The server reads configuration from environment variables.

| Variable | Description | Default |
| --- | --- | --- |
| `TASKAGENT_LISTEN_ADDR` | HTTP listen address | `:8080` |
| `TASKAGENT_DB_PATH` | SQLite database path | `taskagent.db` locally, `/data/taskagent.db` in Docker Compose |
| `TASKAGENT_LOG_LEVEL` | Log level: `debug`, `info`, `warn`, or `error` | `info` |
| `TASKAGENT_CORS_ORIGINS` | Comma-separated list of allowed browser origins | empty |

Example:

```bash
TASKAGENT_LISTEN_ADDR=:9090 \
TASKAGENT_DB_PATH=/tmp/taskagent.db \
TASKAGENT_LOG_LEVEL=debug \
make run
```

The CLI reads configuration from explicit command options, environment variables, and `~/.taskagent/config.json`.

| Variable | Description | Default |
| --- | --- | --- |
| `TASKAGENT_HOME` | Directory for CLI config | `~/.taskagent` |
| `TASKAGENT_SERVER` | Server URL | `http://localhost:8080` |
| `TASKAGENT_API_KEY` | API key used by the CLI | empty |
| `TASKAGENT_TIMEOUT` | Request timeout in seconds | `10` |

Run `taskagent login --server <url> --key <key>` to write CLI config with owner-only file permissions.

## CLI Usage

Common commands:

```bash
taskagent --help
taskagent --version
taskagent login --server http://localhost:8080 --key <key>
taskagent whoami

taskagent projects list
taskagent projects create --name "Website" --description "Website tasks"
taskagent projects show <project-id>
taskagent projects update <project-id> --name "New name"
taskagent projects delete <project-id>

taskagent add --project <project-id-or-name> --title "Task title"
taskagent list --project <project-id-or-name> --status todo
taskagent show <task-id>
taskagent update <task-id> --title "Updated title" --tags "docs,api" --expect-version 1
taskagent move <task-id> todo --expect-version 2
taskagent history <task-id>
taskagent delete <task-id> --expect-version 3
```

`update`, `move`, `delete`, `claim` and `transfer` require `--expect-version <n>` from `taskagent show`. If someone changed the task, review the new version before retrying. Older scripts that omit the version now fail. Use `update` with `--tags ""` or `--description ""` to clear that field. Omitted fields stay unchanged.

Valid task statuses are:

```text
backlog, todo, in-progress, review, done, closed
```

See [cli/README.md](cli/README.md) for CLI packaging, development installation, and shell completion details.

## MCP access

The same server accepts stateless Streamable HTTP at `/mcp`. Point each client at the same HTTPS endpoint and send its own `X-API-Key` header on every request. Use separate non-admin accounts for the runner, orb and coordinator so history identifies each writer. Store keys in the client's secret settings. No separate MCP database or background process is needed.

Readers can use `list_projects`, `search_tasks`, `get_task` and `task_history`. Filter by `project_id` or `status` and page with `limit` (default 50, maximum 100) and `offset`.

Writers can use `create_task` to add a backlog task. For `claim_task`, `transfer_task`, `update_task` and `record_note`, send the `id` and `version` from `get_task`. After a conflict, review the latest task and history before retrying.

- A claim records the authenticated user as owner without locking edits or moving the task. The owner or a project admin can transfer it to another active writer by username (`owner`). For example, after revoking the runner's access, an admin can run `taskagent transfer "$id" orb --expect-version 4`. History records who transferred the claim and both owners. Moving to another project clears ownership.
- Updates change only the supplied title, description, tags or status.
- Notes append `kind` (`decision` or `evidence`), `text` (up to 5,000 bytes) and `source` (up to 2,048 bytes) to history. Sources are references, not copied files. Repeating a note with a new version adds another entry.

Run `go test ./internal/handler -run TestMCPHandoff -count=1` to exercise the tools against a temporary server and synthetic projects without registering a remote connection.

## Finding existing work

When creating work from feedback, share a stable `create_key` across accounts and clients (`POST /tasks`, MCP `create_task` or CLI `add --create-key meeting:42:01:22`). Use up to 256 bytes with no surrounding whitespace. Replaying the same project, key, title, description, initial status and tags returns the current task without another history entry. A different request, deletion or move out of the project returns a conflict. Use distinct suffixes such as `:preview` and `:editor` for intentional splits. Without a key every call creates a task. Add the source record separately for search and attribution.

`taskagent list --query`, `GET /tasks?query=…` and MCP `search_tasks` use the same search. Results include closed tasks by default and only projects the caller can read.

```bash
taskagent list --query 'PDF edit'
taskagent list --query 'preview' --status closed
taskagent list --query PAJ-276
taskagent list --query 'https://linear.app/demo/issue/PAJ-276/old-title'
```

Text search requires every whitespace-separated term, in any order. Each can match a substring of the title, description, note or handoff record (text, source, key, date or locator). Quotes and operators are literal. Queries accept up to 64 terms and 2,048 bytes. SQLite indexes existing tasks on upgrade and refreshes the index with each relevant write.

A PAJ number or Linear issue URL alone looks up an **explicit link**. A mention in another task does not count. URLs match by workspace and issue number even after a title change. Link an existing task with `update_handoff` or the CLI using its current version, for example:

```bash
taskagent handoff "$id" --file - <<'JSON'
{"version":1,"record":{"kind":"linear","key":"PAJ-276","source":"https://linear.app/demo/issue/PAJ-276","text":"Original issue"}}
JSON
```

Each number is reserved once per project, including after deletion or transfer. Links stay with the original project's history. These commands do not contact Linear or import tickets.

## Handing off a task

Use `get_handoff` or `taskagent handoff <id>` to read the task (including its owner and version), plan, tasks it blocks and chronological records. Use the task description for the goal (up to 65,536 bytes). Check `taskagent history <id>` for the account and timestamp behind each change, including free-form notes.

Example with a new synthetic task at version 1:

```bash
taskagent claim "$id" --expect-version 1
taskagent handoff "$id" --file - <<'JSON'
{"version":2,"plan":{"thread":"thread:demo","acceptance":"Totals match the fixture","blocker":"Waiting for sample data","follow_up_by":"reviewer"}}
JSON
taskagent handoff "$id" --file - <<'JSON'
{"version":3,"record":{"key":"demo:01:22","kind":"source","date":"2026-12-08","locator":"01:22","format":"original","source":"recording:demo","text":"Check export totals"}}
JSON
taskagent handoff "$id"
```

`update_handoff` takes the same JSON plus `id`. Send the latest `task.version` and exactly one of `plan` or `record`. A successful write returns the task. On conflict, re-read the handoff before editing.

**A plan replaces the entire previous plan.** Copy fields you want to keep. Pair a `blocker` with `follow_up_by`. Set `depends_on` to an array of prerequisite task IDs in the same project. The reverse `blocks` list is automatic. Cycles are rejected. Remove incoming dependencies before deleting or transferring a task. Transfers also require clearing the plan (`{}`) and leave records in their original project.

**Records are append-only.** Supply a stable `key`, `kind`, `text` and durable `source` reference. Replaying the same item on the same task in the same project leaves the version unchanged. Changing its contents under that key returns a conflict. Use a new key for a correction and cite the earlier decision. Keep restricted files at their authorized location.

| Kind | Additional fields |
| --- | --- |
| `linear` | Uppercase PAJ number as `key` and matching Linear issue URL as `source` |
| `source` | `date` (YYYY-MM-DD), `locator` (timestamp, message ID or page), `format` (`original` or `transcript`) |
| `decision` | `by` names the human who decided. Use the human message as `source`. |
| `approval` | `by`, `target`, `stage` (`implementation` or `release`), `result` (`granted` or `revoked`). Release also requires a specific `candidate`. |
| `proof` | `candidate`, `scenario`, `stage` (`local`, `main`, `dev` or `partner-uat`), `result` (`passed` or `failed`) |

Approvals document human decisions. TaskAgent does not authenticate the cited person or authorize a deployment. Read the latest applicable decision for the exact scope. `done` implies no approval or proof, and a result for one candidate or scenario says nothing about another.

## HTTP API

All routes except `GET /health` require an API key in the `X-API-Key` header.

```bash
curl -H "X-API-Key: <key>" http://localhost:8080/projects
```

Core endpoints:

| Method | Path | Description |
| --- | --- | --- |
| `GET` | `/health` | Health check |
| `GET` | `/projects` | List projects |
| `POST` | `/projects` | Create a project |
| `GET` | `/projects/{id}` | Get a project |
| `PUT` | `/projects/{id}` | Update a project |
| `DELETE` | `/projects/{id}` | Delete a project |
| `GET` | `/tasks` | List tasks; supports `query`, `project_id`, `status`, `limit`, and `offset` |
| `POST` | `/tasks` | Create a task |
| `GET` | `/tasks/{id}` | Get a task |
| `PUT` | `/tasks/{id}` | Update the fields sent; requires `version` |
| `PATCH` | `/tasks/{id}/move` | Move a task to another status; requires `version` |
| `DELETE` | `/tasks/{id}?version={n}` | Delete at the version read. Missing or invalid versions return 400, stale versions return 409. |
| `GET` | `/tasks/{id}/history` | List who changed the task, when, and what changed |
| `POST` | `/tasks/{id}/claim` | Claim as the authenticated user; requires `version` |
| `POST` | `/tasks/{id}/transfer` | Transfer a claim; requires `owner` and `version` |
| `GET` | `/tasks/{id}/handoff` | Read task, plan, reverse dependencies and records |
| `PUT` | `/tasks/{id}/handoff` | Replace plan or append one record; requires `version` |
| `GET` | `/auth/me` | Show the current key's metadata and user (`taskagent whoami` returns one object) |
| `POST` | `/auth/users` | Create a non-admin user (server admin) |
| `GET` | `/auth/keys` | List key metadata (server admin) |
| `POST` | `/auth/keys` | Issue a key for an existing user (server admin) |
| `DELETE` | `/auth/keys/{id}` | Revoke another key (server admin) |
| `PUT` | `/projects/{id}/permissions` | Replace or remove a user's role (project or server admin) |

### Project access

The bootstrap user is a server admin with access to all projects. Only server admins can create projects, create users or manage keys. **Existing keys for the bootstrap user still have full access.** Replace shared admin keys with separate users before giving agents access. Non-admin users start with no access unless they already have grants.

For example, to give a runner and an orb separate identities on one project, send these requests once for `ppn-runner` and again for `ppn-orb`:

1. `POST /auth/users` with `{"name":"ppn-runner"}`.
2. `PUT /projects/{id}/permissions` with `{"user_name":"ppn-runner","role":"write"}`.
3. `POST /auth/keys` with `{"user_name":"ppn-runner","label":"runner"}`. Save the returned key directly in that environment's secret store. Keep the admin key out of both environments.

`read` permits listing and reading the project, its tasks and history. `write` also permits creating, editing, moving and deleting tasks. Transfers require write access to both projects. `admin` also permits managing project roles, editing the project and deleting it when empty. Set `none` to remove access for all of that user's keys on this project. Revoke a single key by its numeric ID to stop it working everywhere.

Lists omit inaccessible projects before pagination. Direct requests for hidden resources return 404; insufficient rights within a visible project return 403. Revoked keys and inactive accounts return 401. History for tasks deleted before the access migration is visible only to server admins because the project cannot be verified.

### Examples

Create a project:

```bash
curl -X POST http://localhost:8080/projects \
  -H "X-API-Key: <key>" \
  -H "Content-Type: application/json" \
  -d '{"name":"Website","description":"Website work"}'
```

Create a task:

```bash
curl -X POST http://localhost:8080/tasks \
  -H "X-API-Key: <key>" \
  -H "Content-Type: application/json" \
  -d '{"project_id":"<project-id>","title":"Ship homepage","tags":["frontend"]}'
```

Move a task:

```bash
curl -X PATCH http://localhost:8080/tasks/<task-id>/move \
  -H "X-API-Key: <key>" \
  -H "Content-Type: application/json" \
  -d '{"status":"todo","version":1}'
```

Update only some fields, and only if nobody changed the task since you read version 3:

```bash
curl -X PUT http://localhost:8080/tasks/<task-id> \
  -H "X-API-Key: <key>" \
  -H "Content-Type: application/json" \
  -d '{"title":"Ship homepage v2","version":3}'
```

A stale `version` returns `409 Conflict` with the task's current state in `current`. Status changes through `PUT` follow the same workflow as `move`.

## Architecture

TaskAgent is a small monolithic service:

- `cmd/server`: server entrypoint and `seed` subcommand
- `internal/config`: environment-based configuration
- `internal/handler`: HTTP handlers for auth, projects, and tasks
- `internal/middleware`: API key auth, CORS, request IDs, and request logging
- `internal/service`: project and task business logic
- `internal/store`: SQLite persistence
- `migrations`: embedded database schema migrations
- `cli`: Python CLI package

The server opens a SQLite database, runs migrations, wires stores into services and handlers, and serves JSON over `net/http`. Docker Compose mounts `./data` into the container so the SQLite database survives container restarts.

## Deployment

The default deployment target is a single Docker container backed by SQLite.

```bash
SEED_USER=admin LABEL=bootstrap make compose-run-seed
make compose-up
```

For production-style VPS deployments:

1. Build and tag the Docker image.
2. Push it to an OCI registry.
3. Run it on a host with persistent storage mounted at `/data`.
4. Set `TASKAGENT_DB_PATH=/data/taskagent.db`.
5. Bootstrap the first key with the `seed` subcommand.
6. Put TLS and any public routing in front of the service with your preferred reverse proxy.

See [docs/0.1.0/deployment.md](docs/0.1.0/deployment.md) for the longer VPS deployment guide.

For a synthetic Amp Box pilot, use the [Box authentication and recovery runbook](docs/box-pilot.md). The operator scripts run outside the deployment. They do not deploy, schedule jobs or import issues.

## Backup and recovery

Run these commands with the **Go server binary**, not the Python CLI. `backup` takes a consistent snapshot while the API is running. `restore` requires a new database path. Neither operation overwrites an existing file.

```bash
go build -o ./taskagent-server ./cmd/server
TASKAGENT_DB_PATH=/data/taskagent.db ./taskagent-server backup /backups/pilot.db
TASKAGENT_DB_PATH=/recovery/taskagent.db ./taskagent-server restore /backups/pilot.db
```

Use private directories outside the checkout. The [recovery guide](docs/0.1.0/deployment.md#10-backup-and-recovery) covers scheduling, off-host storage and checking access before reopening a restored server. Run `go test -count=1 -v ./cmd/server -run TestBackupRestore` for an isolated synthetic drill.

## Rehearsing a Linear migration offline

Run `go test -count=1 -v ./cmd/server -run TestLinearRehearsal` for a self-contained rehearsal with three synthetic issues in a temporary database. No Linear credentials, server or network connection are needed.

The Go server binary accepts a **prepared JSON batch**, not a raw Linear export. These local operator commands bypass HTTP authentication and require filesystem access to the database. Never commit operational files. Use a private test directory, a separate database and a backup before upgrading. Opening the database runs pending schema migrations even during a preview.

1. Copy the [synthetic example](cmd/server/testdata/linear-demo.json) into the private directory. Set `project_id` to an existing test project UUID. The example needs a `reviewer` account with write access. Omit `owner` to leave a task unclaimed while preserving the original `assignee`.
2. Include only selected issues from one workspace. Keep the immutable source `id`, uppercase `identifier`, original `url` and `state`, plus the mapped TaskAgent `status`. List prerequisites by PAJ number in `depends_on` and include them in the same batch. Supply decision comments oldest first with source IDs, authors, RFC 3339 timestamps and links. Keep deferred work outside the batch.
3. For each `evidence` entry, supply a unique `id` within the issue, a stable HTTPS `url` without embedded credentials or query parameters, a short `text` description, `date` (`YYYY-MM-DD`), `locator` (page, message or timestamp) and `format` (`original` or `transcript`). Use references only. The importer creates searchable source records without fetching files, granting access or inferring a passing test.
4. Preview and compare the ID mapping before applying. Preview rolls back the task writes. `--apply` commits the whole batch or none. Repeating the same batch returns its mapping without replacing later edits. A changed batch under the same ID is refused.

```bash
export TASKAGENT_DB_PATH=/private/test/pilot.db
./taskagent-server linear-import /private/test/batch.json
./taskagent-server linear-import --apply /private/test/batch.json
```

Imported tasks stay in their original project and cannot be deleted. Dependencies cannot cross the batch boundary. Compare `taskagent list --query PAJ-275` and `taskagent handoff <task-id>` with the input before simulating any edits.

**Rollback freezes the batch and exports changes for manual reconciliation.** It does not overwrite Linear or delete TaskAgent history. The command writes a new private file containing the ID mapping, baseline versions, freeze time and subsequent events in order. Unrelated tasks stay writable and are excluded. If publication fails after freezing, retry with a fresh filename. Neither retrying the import nor repeating rollback reopens the batch.

```bash
./taskagent-server linear-rollback synthetic-pilot /private/test/changes.json
```

**For new work without a Linear issue, choose the fallback tasks before the first rollback.** Instead of the command above, repeat `--artifact-task` for each reviewed TaskAgent UUID. This also freezes those tasks. The selection cannot change afterward. Retries with no flags reuse it. The operator must include both ends of each dependency. The command rejects tasks from other projects, prior project transfers and tasks already linked to Linear. It never selects all project tasks automatically.

```bash
./taskagent-server linear-rollback synthetic-pilot /private/test/changes.json --artifact-task "$task_id"
```

Rehearse reconciliation against a private copy of the input:

1. Match each change's `task_id` through `mapping` to the immutable `source_id`. Check the PAJ number and start at `baseline + 1` for each task. Stop on a missing version, mismatched previous value or unknown change. Apply each event once in order, preserving its author, time and evidence references. Verify the copy against the frozen handoff and history.
2. For each `restricted_tasks` entry, restore only its `task` and ordered `history` to an explicitly restricted artifact. Verify the latest plan, decisions and evidence links with an authorized reader and check that an unauthorized reader is denied. The command writes a private local file (0600). It does not publish an artifact or manage external permissions.
3. For any separately approved cutover, stop edits in Linear before enabling edits here. To switch back, freeze TaskAgent first and verify reconciliation before resuming writes in Linear. TaskAgent does not enforce locks in Linear.

## Contributing

Clone the repository and run the test suite before opening a pull request:

```bash
make test
make lint
make -C cli check
```

For CLI changes, install development dependencies:

```bash
cd cli
pip install -e ".[dev]"
make check
```

Contribution guidelines:

- Keep changes focused and covered by tests.
- Use the existing Go package boundaries for server changes.
- Use the existing Click command style for CLI changes.
- Update documentation when behavior, commands, or configuration changes.

## License

TaskAgent is released under the [MIT License](LICENSE).
