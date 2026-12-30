# Three-service deployment and the cross-environment lock domain

The main stack and the dev-offline (送测) stack each run three services:
frontend, Go backend and an independent Harness. One image carries both service
binaries. The two backends share one controlled execution lock volume so a real
account has at most one environment with write authority, and an account moves
between environments only through an explicit handoff.

## Host binary

Build the deployment tool once on the host with `./scripts/deploy/build.sh`; it
writes `./scratch/deploy`. The commands below use that binary because it needs
the Docker CLI. `./scripts/go run ./scripts/deploy` runs inside the Go container
and cannot reach Docker.

## Artifact

`docker/Dockerfile.backend` builds `/app/nofx` and `/app/harness` in one
builder stage and one runtime image. The Harness service runs the same image
with `entrypoint: ["/app/harness"]`. The image labels are the artifact contract:

| Label | Meaning |
| --- | --- |
| `io.nofx.image.binaries` | `nofx,harness` |
| `io.nofx.harness.protocol` | internal protocol version (`harness.ProtocolVersion`) |
| `io.nofx.storage.schema` | storage schema the backend expects |
| `org.opencontainers.image.revision` | commit the image was built from |

`./scratch/deploy image check --image <ref>` refuses a legacy
two-service image: the labels must name both binaries and both binaries must be
executable inside the image.

## Compose and templates

`docker-compose.yml`, `docker-compose.prod.yml`, `docker-compose.stable.yml`
and `docker-compose.isolated.yml` all carry the independent Harness service. It
has no host port and mounts only its own data volume and certificate directory:
never the backend `.env`, the business data volume or the execution lock
volume.

The out-of-repo files (`.nofx-local/compose.yml` and
`.nofx-local/dev-offline/compose.override.yml`) are rendered from
`docker/deploy/*.yml` into a temporary directory and validated before the
coordinator copies them into place:

```sh
./scratch/deploy compose render \
  --out /tmp/nofx-render --sha <candidate-sha> \
  --cert-dir <main-certs> --dev-cert-dir <dev-certs> \
  --env-file <main-env> --dev-env-file <dev-env> \
  --main-data-dir <main-data>
```

The render refuses duplicate deployment IDs and never writes into
`.nofx-local/`. `infra-check` renders the same templates with placeholder paths
and runs `docker compose config` on both files.

## Environment variables

| Variable | Consumer | Example |
| --- | --- | --- |
| `NOFX_DEPLOYMENT_ID` | backend, lock volume records | `nofx-main` / `nofx-dev-offline` |
| `NOFX_EXECUTION_VOLUME` | backend lock directory | `/execution` |
| `NOFX_HARNESS_IMAGE` | Compose Harness service | `nofx-local/backend:<sha>` |
| `NOFX_SERVICE_CERT_DIR` | Compose parent certificate directory (`backend/` and `harness/` subdirs) | `./certs` |
| `NOFX_HARNESS_URL` | backend task submitter | `https://nofx-harness:8787` (`docker-compose*.yml`, `dev-offline`) / `https://harness:8787` (`main-compose.yml`) |
| `NOFX_HARNESS_SERVER_NAME` | backend mTLS peer verification | `nofx-harness` (`docker-compose*.yml`, `dev-offline`) / `harness` (`main-compose.yml`) |

Service discovery uses Compose internal names: the Harness reaches the backend
at `nofx`, and the Harness service itself is `harness` in the main stack and
`nofx-harness` in the dev-offline stack. Private keys and real values stay out
of the repository, the image and the logs.

## Certificates

Each stack has its own CA and service certificates. `NOFX_SERVICE_CERT_DIR` is
the parent directory holding isolated per-service subdirectories:
`backend/{ca.crt,backend.crt,backend.key}` and
`harness/{ca.crt,harness.crt,harness.key}`, with `ca.key` kept outside both
runtime mounts. The Harness listener requires a client certificate, the backend
certificate carries `extendedKeyUsage=serverAuth,clientAuth` for calling the
Harness, and the Harness container healthcheck presents its own
`harness.crt`/`harness.key`. Existing hosts with flat cert directories must
migrate to the `backend/` and `harness/` layout and re-render out-of-repo
`.nofx-local/compose.yml` and `.nofx-local/dev-offline/compose.override.yml`.
`NOFX_HARNESS_TLS_LISTEN_ADDR` is strictly opt-in: unset means no listener,
goroutine or log.

## Lock volume layout

One controlled volume is shared by both stacks:

```text
<volume>/
  .nofx-execution-volume          {"schema":1,"volume_id":"nofx-execution",...}
  deployments/nofx-main.json      deployment registration
  deployments/nofx-dev-offline.json
  owners/<account-digest>.json    environment ownership record (atomic replace)
  <account-digest>.lock           kernel flock file, never replaced
```

`accountlock.Open` refuses a missing, unreadable or foreign marker before any
grant. The account digest is `sha256(venue, environment, account_id)`, so no
plaintext account ID, UID or credential is stored on the volume. Lock files are
named by that digest and are never replaced; the ownership record is written
atomically (temp file and rename).

`./scratch/deploy volume init|check` provisions and validates
the marker and the registered deployment IDs.

## Cross-environment mutual exclusion

Acquiring an account takes three steps, in order:

1. the kernel flock on `<account-digest>.lock`, which proves every other
   process is gone;
2. the ownership record, which proves the account is assigned to this
   deployment or was explicitly released;
3. the account state check and the grant epoch, both persisted before the
   holder may write.

A second environment is refused with `ACCOUNT_BUSY` while the first holds the
flock. If the first process dies, the kernel releases the flock, but the
ownership record still names the first deployment, so the second environment is
refused with `ACCOUNT_HANDOFF_REQUIRED`. A container exit never preempts an
account. Independent sub-accounts have separate digests and run in parallel.

## Explicit handoff

Moving an account between environments is an operator procedure:

1. Stop the autonomous writer in the original environment and wait for the
   stop to be confirmed.
2. Verify the original environment: no trader with `desired_state=running` for
   that account, no granted `account_execution` row, no pending manual action.
   Record the counts and the verification source in a JSON evidence file.
3. Release the assignment:

   ```sh
   ./scratch/deploy handoff \
     --dir <lock-volume> --account-key <digest> \
     --from nofx-main --to nofx-dev-offline \
     --handoff-id <unique-id> --evidence evidence.json
   ```

4. Start the trader in the receiving environment. Its next grant reassigns the
   ownership record to itself.

The handoff refuses without evidence that `live_writers=0` and
`pending_actions=0`, and it refuses an account that is not assigned to the
`--from` deployment. There is no force flag: a dead environment must be
verified from its database or a backup first.

## New live accounts

A new real account defaults to the main stack. The dev-offline stack uses
simulated endpoints (`GATE_API_BASE_PATH` at the fake upstream) or an
explicitly assigned independent account. Its deployment ID
(`nofx-dev-offline`) is distinct from the main stack's (`nofx-main`), which is
what makes the ownership record distinguish the two environments.

## Single-service update

The Harness service name follows the rendered Compose file, so `SERVICE=`
differs per stack:

```sh
make update-service SERVICE=harness NOFX_UPDATE_STACK=iso \
  NOFX_ISO_TICKET=<ticket> NOFX_ISO_PORT_BASE=<base>
make update-service SERVICE=harness NOFX_UPDATE_STACK=main NOFX_UPDATE_NO_BUILD=1
make update-service SERVICE=nofx-harness NOFX_UPDATE_STACK=dev-offline
```

The target builds, re-tags and recreates only the named service, waits for its
health and compares every container ID before and after. In an iso slot and in
the main stack (`.nofx-local/compose.yml`) the service is `harness`; the
dev-offline stack (`docker-compose.yml` plus its override) names it
`nofx-harness`. The recreated service must keep its published host ports and
its compatibility labels. A port move fails unless
`NOFX_UPDATE_EXPECT_PORT_CHANGE=1` says it is intended; a protocol or storage
label change refuses the update with an explicit coordinated-update
requirement, and `NOFX_UPDATE_COORDINATED=1` alone does not allow a port move.
A rebuilt backend or Harness image whose `org.opencontainers.image.revision`
is missing or `unknown` is refused: the Makefile passes the worktree HEAD into
the iso and dev-offline builds so the label carries the real commit. The
full-stack path (`make up`, `make main-stack`) remains available.

## Deployment check

`GET /api/workspace/recovery` (ticket 31) returns the summary the deployment
check consumes:

```json
{
  "status": "ready",
  "phase": "running",
  "expected": 3,
  "recovered": 3,
  "stopped_by_user": 0,
  "wrongly_restarted": 0,
  "conflicts": [],
  "pending": [],
  "restricted": [],
  "reasons": []
}
```

`./scratch/deploy recovery check --url <url> [--token <t>]` passes only when
`status=ready` (legacy `ok` is still accepted by the CLI), nothing is restarted
that the user stopped, conflicts, pending and restricted are empty, and
`recovered >= expected`. An empty summary
(`expected=0`) fails closed: the endpoint is a per-user recovery view, not an
authoritative statement that nothing was expected. A missing endpoint, a
non-200 code, invalid JSON, a restricted or failed status, or any
conflict/pending object exits non-zero and prints the summary. HTTP 200 alone
never passes.

## Removed downtime gates

The "all traders must be stopped" and "no auto-restore log" deployment gates
are gone. A rebuild no longer requires stopping traders or emptying positions.
What remains is build provenance (clean `git archive`, SHA tags), data
isolation, migrations at startup and health checks. `infra-check` fails if any
of the old gate strings return to the deployment scripts, Makefile or tests.
