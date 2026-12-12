# VPS Deployment Guide

## Overview

TaskAgent runs as a single Docker container backed by SQLite. This guide documents
a provider-neutral deployment flow for any VPS or cloud host. It covers building,
pushing, provisioning a host, starting the service, bootstrapping access, and
maintaining the running instance.

> **Scope:** This guide covers self-hosting with Docker and Docker Compose only.
> Platform-specific deployments (Fly.io, Railway, Render, Kubernetes, Nomad, etc.)
> are intentionally out of scope for this version.

---

## Prerequisites

Before you begin, ensure your local machine and target VPS have the following:

| Requirement | Minimum Version | Notes |
|---|---|---|
| **Docker Engine** | 24+ | Required on both build host and VPS |
| **Docker Compose plugin** | v2+ | Bundled with Docker Desktop; install via `docker compose` |
| **OCI registry account** | — | Push access needed if deploying a remote image (e.g. Docker Hub, GitHub Container Registry, private registry) |
| **Firewall access** | — | Inbound TCP to the chosen listen port (default `8080`) |
| **SSH access** | — | To the VPS for initial provisioning |

---

## 1. Build the Docker Image

On your local machine (or CI build runner):

```bash
# Using the @Makefile target
make docker-build

# Or directly
docker build -t taskagent:local .
```

This produces a multi-stage build output: a static Go binary in a minimal
Alpine runtime image running as non-root user `appuser` (uid 100 / gid 101).

---

## 2. Push to an OCI Registry

Tag the image with your registry URL and push it. Replace placeholders with your
own registry credentials and image name.

```bash
# Tag for a generic registry
docker tag taskagent:local registry.example.com/your-org/taskagent:latest

# Push
docker push registry.example.com/your-org/taskagent:latest
```

Common registry options:

- **Docker Hub:** `docker.io/<username>/taskagent:latest`
- **GitHub Container Registry:** `ghcr.io/<owner>/taskagent:latest`
- **GitLab Container Registry:** `registry.gitlab.com/<project>/taskagent:latest`
- **Private registry:** your own `harbor` or `registry` instance

> **Tip:** Pin to a specific tag or SHA digest in production rather than `latest`.

---

## 3. Provision the VPS

1. **SSH into your VPS** and ensure Docker is installed:

   ```bash
   curl -fsSL https://get.docker.com | sh
   sudo usermod -aG docker $USER
   ```

2. **Clone or copy the repository** (or just the necessary deployment files):

   ```bash
   # Option A — clone the full repo
   git clone https://github.com/your-org/taskagent.git
   cd taskagent

   # Option B — copy only what's needed (Dockerfile, docker-compose.yml, Makefile)
   # Use rsync, scp, or a CI artifact
   ```

3. **Create the data directory** for SQLite persistence:

   ```bash
   make data-dir
   ```

   This command:
   - Creates `./data` directory with correct ownership
   - Sets permissions so `appuser` (uid 100 / gid 101) can write to SQLite

4. **Verify the image pulls correctly** (if using a remote image):

   ```bash
   docker pull registry.example.com/your-org/taskagent:latest
   ```

---

## 4. Start the Service

Start the container using Docker Compose. The `compose-up` target handles
building the local image and starting the service:

```bash
# Build locally and start in the foreground with Makefile
make compose-up

# Or build locally and start directly in detached mode
docker compose up --build -d

# If deploying an image already pushed to a registry
docker compose pull && docker compose up -d
```

The service will:

- Bind host port `8080` to container port `8080`
- Mount `./data` to `/data` inside the container for SQLite persistence
- Run as non-root user `appuser`

---

## 5. Configure Environment Variables

TaskAgent reads its configuration from environment variables. The defaults are:

| Variable | Description | Default |
|---|---|---|
| `TASKAGENT_LISTEN_ADDR` | TCP address to listen on | `:8080` |
| `TASKAGENT_DB_PATH` | SQLite database path (inside container) | `/data/taskagent.db` |
| `TASKAGENT_LOG_LEVEL` | Logging level (`debug`, `info`, `warn`, `error`) | `info` |
| `TASKAGENT_CORS_ORIGINS` | Comma-separated browser origins allowed to call the API | *(empty — no cross-origin browser access)* |

### Setting overrides

**Via `.env` file:** Create a `.env` file in the repository root and add overrides.
Docker Compose automatically loads `.env`:

```bash
# .env
TASKAGENT_LISTEN_ADDR=:8080
TASKAGENT_DB_PATH=/data/taskagent.db
TASKAGENT_LOG_LEVEL=info
TASKAGENT_CORS_ORIGINS=https://app.example.com
```

**Via docker-compose.yml:** Add environment overrides directly in the service definition:

```yaml
services:
  taskagent:
    environment:
      - TASKAGENT_LOG_LEVEL=debug
      - TASKAGENT_CORS_ORIGINS=https://app.example.com
```

Then restart:

```bash
make compose-up
```

---

## 6. Bootstrap the First API Key

Before the service can accept authenticated requests, you must create the first
API key. Use the `seed` subcommand:

```bash
USER=admin LABEL=bootstrap make compose-run-seed

# Or directly
docker compose run --rm taskagent seed --user admin --label bootstrap
```

This command:

- Runs once inside a short-lived container (`--rm`)
- Creates the first API key for the specified user
- Prints the generated key to stdout — **copy it immediately**, it will not be shown again

After bootstrapping, include the key in the `X-API-Key` header for protected API calls:

```bash
curl -H "X-API-Key: <your-api-key>" http://localhost:8080/projects
```

---

## 7. Verify Health

Confirm the service is running and healthy:

```bash
make compose-smoke

# Or directly
curl -s http://localhost:8080/health
```

Expected response:

```json
{"status":"ok"}
```

If the service is not ready yet, wait a few seconds and retry. The container's
built-in healthcheck probes this endpoint every 30 seconds.

---

## 8. Inspect Logs

Stream service logs in real time:

```bash
make compose-logs

# Or directly
docker compose logs -f taskagent
```

Or view the last N lines:

```bash
docker compose logs --tail=100 taskagent
```

---

## 9. Restart the Service

After configuration changes or image updates:

```bash
# Restart in place (preserves data)
make compose-down && make compose-up

# Pull a new image and restart
make compose-up
```

To stop completely:

```bash
make compose-down

# Or directly
docker compose down
```

---

## 10. Backup and recovery

Never copy the live `.db` alone. SQLite may still hold committed changes in the write-ahead log. The server's `backup` command uses `VACUUM INTO` to capture a single consistent file. It checks SQLite integrity, foreign keys, tables and migration versions before publishing the file with owner-only permissions. Snapshots are **not encrypted**. Use an encrypted, access-controlled backup location separate from test data and from the server.

### Take an online snapshot

With Compose, run from the directory containing `docker-compose.yml`:

```bash
snapshot="taskagent-$(date -u +%Y%m%dT%H%M%SZ).db"
docker compose exec -T taskagent taskagent backup "/data/$snapshot"
```

The snapshot is now in the host's `./data` directory. Copy only that snapshot to protected off-host storage. Verify the remote copy against a trusted checksum before removing the staged file. Keep the matching server release, capture time and inventory with the backup. Never commit snapshots, include them in images or send them to a thread.

For a standalone Linux server, this example crontab runs as the database owner at 02:00 host time. It requires a separately provisioned encrypted remote mount with hard-link and directory sync support. `mountpoint` prevents a missing mount from silently writing to the server disk. Choose frequency and retention with the operator, monitor failures and alert on stale snapshots. No schedule is installed automatically.

```cron
0 2 * * * /usr/bin/mountpoint -q /mnt/private-backups && TASKAGENT_DB_PATH=/data/taskagent.db /usr/local/bin/taskagent backup /mnt/private-backups/taskagent-$(date -u +\%Y\%m\%dT\%H\%M\%SZ).db
```

For an Amp Box, `.amp/box.yaml` builds only the server binary and points the service at `$AMP_DEPLOYMENT_DATA_DIRECTORY/taskagent.db`. One-off commands must set `TASKAGENT_DB_PATH` explicitly to that same path. The deployment directory survives releases but not Box deletion. A snapshot there is only a staging copy.

### Restore into an isolated environment

1. Keep the old database intact. Stop writes before switching servers. Retrieve a trusted standalone snapshot, verify its checksum, and use the matching server release. Create a new private directory owned by the service account. Never restore over a running database or reuse old SQLite sidecars.
2. On the recovery host run `TASKAGENT_DB_PATH=/recovery/taskagent.db /usr/local/bin/taskagent restore /backups/pilot.db`. Use ordinary filesystem paths. The command rejects existing targets, leftover SQLite sidecars, corrupt files and incompatible migration sets.
3. Start the recovered server on an isolated interface with the same recovery path. Do not seed it. Check `/health`, compare project and task IDs, versions, tags, evidence links and history with the inventory, and verify reader and writer privileges. Confirm linked evidence separately with authorized and unauthorized accounts. The snapshot stores references, not external attachments.
4. **Reconcile keys and permissions before allowing traffic.** Restoring an old snapshot can reactivate a key or grant revoked since capture. Reapply revocations, reconcile any later task changes and record snapshot age and elapsed recovery time. Allow writes on only one server.

---

## Troubleshooting

### `unable to open database file` on startup

The host-side `./data` directory must be writable by the container's `appuser`.

```bash
make data-dir
make compose-down
make compose-up
```

If the issue persists, fix ownership manually:

```bash
docker run --rm -v $(pwd)/data:/data alpine:3.20 chown 100:101 /data
make compose-up
```

### Container exits immediately

Check logs for configuration errors:

```bash
make compose-logs
```

Ensure the image tag in `docker-compose.yml` matches the image you pushed or built.

### Port already in use

Change the listen address in environment variables:

```bash
# In .env or docker-compose.yml
TASKAGENT_LISTEN_ADDR=:9090
```

Then update the `ports` mapping in `docker-compose.yml`:

```yaml
ports:
  - "9090:8080"
```

Restart:

```bash
make compose-up
```

### High disk usage from logs

Rotate container logs by configuring the Docker daemon or using a log driver:

```yaml
services:
  taskagent:
    logging:
      driver: "json-file"
      options:
        max-size: "10m"
        max-file: "3"
```

---

## Quick Reference

| Command | Purpose |
|---|---|
| `make docker-build` | Build the Docker image locally |
| `make data-dir` | Prepare data directory with correct ownership |
| `make compose-up` | Build local image and start service |
| `make compose-down` | Stop service (data preserved) |
| `make compose-logs` | Stream logs |
| `make compose-smoke` | Run smoke test (health check + API round-trip) |
| `USER=admin LABEL=bootstrap make compose-run-seed` | Create first API key |
| `curl -s http://localhost:8080/health` | Health check |
