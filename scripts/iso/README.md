# Isolated three-service rehearsal rig

Runs frontend, Go backend, Harness, PostgreSQL and a fake model/exchange
upstream beside the standing stacks. Each ticket gets its own Compose project,
container names, port block, database, network, volumes and worktree-local
data/certificate directories. Nothing here reads `.nofx-local/` or the standing
stacks' volumes.

## Start

```sh
./scripts/iso/up.sh <ticket> <port-base>
```

`<ticket>` is the ticket tag and `<port-base>` is the port block base. Every
ticket gets its own Compose project `nofx-iso-<ticket>` and database
`nofx_uhta_<ticket>`. `common.sh` exports `NOFX_ISO_PROJECT` and
`NOFX_ISO_PG_DB` from the tag, and `up.sh` is the supported way to claim a
slot. `NOFX_ISO_PG_DB` must stay `nofx_uhta_<ticket>` so the Postgres service,
its healthcheck, the backend `DB_NAME` and the init script agree.

`up.sh` generates test certificates and secrets into
`scratch/iso/<ticket>/` (gitignored), builds the four images, starts the stack
and waits for health. The backend image is a **test build** (`-tags test`), so
the fault-injection stub symbols are compiled into the binary, but ticket 15
has not wired the three protection-replacement call sites yet. Until then
`inject.sh e18-*` only proves the env reaches the test-build backend and the
process exits; the exit behaviour is proven by `go test -tags test
./faultinject`. Never deploy it.

URLs for the 06 block:

| Service | Address |
| --- | --- |
| frontend | `http://127.0.0.1:18888` |
| backend HTTP | `http://127.0.0.1:18880` |
| backend mTLS | `https://127.0.0.1:18883` |
| peer backend HTTP | `http://127.0.0.1:18889` |
| Harness mTLS | `https://127.0.0.1:18884` |
| fake upstream | `http://127.0.0.1:18881` |
| PostgreSQL | `127.0.0.1:18882`, db `nofx_uhta_<ticket>`, test db `nofx_uhta_<ticket>_test` (06: `nofx_uhta_06` / `nofx_uhta_06_test`) |

To seed a browser user, set `NOFX_ISO_EMAIL` and `NOFX_ISO_PASSWORD` before
`up.sh`, or run `scripts/iso/seed.sh` after it. `seed.sh` writes the login
token to `scratch/iso/06/token` (0600) without printing it.

## Replace one service

```sh
./scripts/iso/replace.sh frontend   # or api | harness | all
```

`replace.sh` records every service's container ID, rebuilds and recreates only
the target, waits for health, and fails if any other ID changed. `all` is the
full-stack path. Evidence is written to `scratch/iso/<ticket>/evidence/`.

Known gap for 16: nginx resolves `nofx` at startup. After `replace.sh api` the
frontend may keep the old backend IP until 16's resolver change lands; the
container IDs still prove single-service replacement.

## Inject faults

```sh
./scripts/iso/inject.sh e18-before-cancel
./scripts/iso/inject.sh e18-after-cancel
./scripts/iso/inject.sh e18-after-new
./scripts/iso/inject.sh none
./scripts/iso/inject.sh api-stop | api-start | harness-stop | harness-start | frontend-stop | frontend-start
./scripts/iso/inject.sh upstream-delay 1000
./scripts/iso/inject.sh upstream-status 503 1
./scripts/iso/inject.sh reset-upstream
```

E18 env contract for ticket 15:

| Exit point | Env value | Hook 15 calls |
| --- | --- | --- |
| before the old cancel | `before_cancel` | `faultinject.BeforeCancelOld()` |
| after old cancel, before new order | `after_cancel_before_new` | `faultinject.AfterCancelOldBeforeNew()` |
| after the new order takes effect | `after_new_active` | `faultinject.AfterNewActive()` |

The variable is `NOFX_FAULT_INJECT`; a matching hook writes
`faultinject: exit <point>` to stderr and exits with code `77`. The real hooks
live behind `//go:build test`; production builds get no-op stubs and
`go tool nm` finds no injection symbols. `config` refuses any non-empty
`NOFX_FAULT_INJECT` in a production build and logs the attempt.

`go test -tags test ./faultinject` runs the stand-in replacement driver and
proves each exit stops exactly there while the other two stay reachable.

## Capture evidence

```sh
export NOFX_ISO_TOKEN="$(cat scratch/iso/06/token)"   # optional: recovery response
./scripts/iso/capture.sh
```

Writes `scratch/iso/06/evidence/capture-<utc>/`:

| File | Contents |
| --- | --- |
| `containers.json` | service, container ID, image, status, health, ports, networks, mounts |
| `connections.json` | Harness `tasks` rows with `connection_id`, `upstream_accepts`, budget usage, deadline and terminal timing |
| `offline-seq.json` | Harness `events` rows with `seq`, `type`, `delivered`, `created_at`, `payload` |
| `upstream-counts.json` | fake `/counts`: total, per-kind, per-key, every accept with timestamp |
| `upstream-requests.json` | last 200 request records with bodies |
| `probe.json` | one live model probe and one live Gate read, with HTTP codes |
| `recovery.json` | `GET /api/workspace/recovery` recovery status JSON |
| `logs.txt`, `secret-scan.txt` | all service logs; capture fails if `PRIVATE KEY` appears |
| `summary.txt` | project, URLs, IDs, health, upstream total, networks, volumes, images |

## Clean

```sh
./scripts/iso/clean.sh          # containers, network, volumes, project images
./scripts/iso/clean.sh --purge   # also data, harness DB, certs, generated env files and token
```

`clean.sh` refuses any project not named `nofx-iso-*`, removes each resource by
the `com.docker.compose.project` label, verifies nothing with that label
remains, and fails if any standing `nofx-*` container ID changed. Evidence is
kept.

## Port range and slots

The rig uses `18880-18999`; never `8888`, `1188` or `8787`. A block is ten
ports:

| Offset | Service |
| --- | --- |
| `+0` | backend HTTP |
| `+1` | fake upstream |
| `+2` | PostgreSQL |
| `+3` | backend mTLS |
| `+4` | Harness mTLS |
| `+8` | frontend |
| `+9` | peer backend HTTP |

`up.sh` checks every port is free and fails if one is occupied. A later ticket
requests a slot by choosing an unused base and running:

```sh
./scripts/iso/up.sh <ticket> <port-base>
```

Re-running `up.sh` for an existing ticket is idempotent: the same project is
brought up and reported healthy. A port held by a different project still
fails.

Suggested allocation: 06 `18880`, 20 `18890`, 31 `18900`, 32 `18910`,
34 `18920`, 35 `18930`. Keep the allocation in the ticket's evidence.

## Resource registry

| Resource | 06 value | Later ticket rule |
| --- | --- | --- |
| Compose project | `nofx-iso-06` | `nofx-iso-<ticket>` |
| Containers | `nofx-iso-06-{nofx,frontend,harness,fake,postgres}` | project-prefixed |
| Network | `nofx-iso-06-net` | project-prefixed |
| Volume | `nofx-iso-06_pgdata` | project-prefixed |
| Images | `nofx-iso-06-{backend,frontend,harness,fake}:dev` | project-prefixed |
| Database | `nofx_uhta_06` / `nofx_uhta_06_test` | `nofx_uhta_<ticket>` / `nofx_uhta_<ticket>_test`; `NOFX_ISO_PG_DB` is exported by `common.sh` |
| Data/certs | `scratch/iso/06/{data,harness,logs,certs}` | `scratch/iso/<ticket>/...` |
| Execution lock volume | `scratch/iso/06/execution` (bind-mounted into both backends) | `scratch/iso/<ticket>/execution` |

## Environment contract

`up.sh` writes `backend.env` and `harness.env`; neither is committed.
`common.sh` exports `NOFX_ISO_PG_DB=nofx_uhta_<ticket>`; the compose file uses
it for `POSTGRES_DB` and the healthcheck, and `up.sh` writes the same value to
`backend.env`.

Backend (`nofx` service):

| Variable | Value |
| --- | --- |
| `DB_TYPE`, `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASSWORD`, `DB_NAME` | PostgreSQL service, `nofx_uhta_<ticket>` |
| `JWT_SECRET`, `DATA_ENCRYPTION_KEY`, `RSA_PRIVATE_KEY` | generated once in `secrets.env` |
| `GATE_API_BASE_PATH` | `http://fake:8090/api/v4` (redirects all signed Gate traffic) |
| `GATE_WS_URL` | `ws://fake:8090/v4/ws/usdt` (redirects the protection WS) |
| `NOFX_MARKET_DATA_BASE_PATH` | `http://fake:8090/api/v4` (redirects public contract stats and liquidations; empty keeps the Gate default) |
| `NOFX_HARNESS_TLS_LISTEN_ADDR` | `0.0.0.0:8788` (backend mTLS listener) |
| `NOFX_HARNESS_CERT_FILE`, `NOFX_HARNESS_KEY_FILE`, `NOFX_HARNESS_CA_FILE` | `/certs/backend.crt`, `/certs/backend.key`, `/certs/ca.crt` |
| `NOFX_DEPLOYMENT_ID` | `nofx-iso-<ticket>`; the peer uses `nofx-iso-<ticket>-peer` |
| `NOFX_EXECUTION_VOLUME` | `/execution` (the shared lock volume copy; the Harness never mounts it) |
| `NOFX_FAULT_INJECT` | empty by default; `inject.sh` sets one E18 point |
| `HTTPS_PROXY` / `NO_PROXY` | `http://fake:8090` / `fake,nofx,harness,postgres,localhost,127.0.0.1` |

Harness:

| Variable | Value |
| --- | --- |
| `HARNESS_LISTEN_ADDR` | `0.0.0.0:8787` |
| `HARNESS_DB_PATH` | `/data/harness.db` |
| `HARNESS_CERT_FILE`, `HARNESS_KEY_FILE`, `HARNESS_CA_FILE` | `/certs/harness.crt`, `/certs/harness.key`, `/certs/ca.crt` |
| `HARNESS_SERVER_NAME` | `nofx` (backend cert SAN) |
| `HARNESS_BACKEND_URL` | `https://nofx:8788` |

Fake upstream:

| Variable | Value |
| --- | --- |
| `LISTEN_ADDR` | `:8090` |
| `FAKE_GATE_KEYS` | `iso-gate-key` (comma-separated; each gets `FAKE_GATE_UID`) |
| `FAKE_GATE_UID` | `9001` |
| `FAKE_MODEL_TEXT` | `ok` |

`HTTPS_PROXY` routes unexpected external HTTPS calls into the fake's CONNECT
sink, which records `egress_blocked` and returns 502. Public market data uses
`NOFX_MARKET_DATA_BASE_PATH` instead of the blocked public hosts, and signed
Gate traffic uses `GATE_API_BASE_PATH`; both bypass the proxy via `NO_PROXY`.

## Certificates

`scripts/iso/certs.sh` writes split per-service directories under
`scratch/iso/<ticket>/certs`:

| File | Role |
| --- | --- |
| `ca.crt`, `ca.key` | test CA, `CN=nofx-iso-ca` (kept outside both runtime mounts) |
| `backend/{ca.crt,backend.crt,backend.key}` | `CN=backend`, SAN `DNS:backend,DNS:nofx` |
| `harness/{ca.crt,harness.crt,harness.key}` | `CN=harness`, SAN `DNS:harness,DNS:nofx-harness` |

Private keys are 0600, never printed, committed, baked into an image or
written to logs. Each service mounts only its own subdirectory read-only. To
rotate or migrate older flat iso cert directories, run `clean.sh --purge` (or
`certs.sh <ticket> --force`) and restart.

## Fake upstream endpoints

| Endpoint | Purpose |
| --- | --- |
| `POST /v1/chat/completions` | OpenAI chat completions, streaming and non-streaming |
| `POST /v1/responses` | OpenAI Responses, streaming and non-streaming |
| `POST /v1/messages` | Anthropic Messages, streaming and non-streaming |
| `GET /api/v4/...` | Gate APIv4 proxy backed by `trader/gate/gatefake` |
| `WS /v4/ws/...` | Gate WebSocket proxy backed by `gatefake` |
| `GET /counts` | export every accept: timestamp, kind, protocol, path, model, task/step, key fingerprint, status |
| `GET /requests?limit=200` | last request bodies |
| `POST /admin/reset` | clear counts |
| `POST /admin/delay` | `{"ms":1000}` delay |
| `POST /admin/status` | `{"code":503,"times":1}` inject an error |
| `POST /admin/model/text` | `{"text":"..."}` set the canned reply |
| `POST /admin/model/script` | `{"protocol":"...","events":[...],"hold_after":1}` arm a scripted response |
| `POST /admin/model/release` | release a held stream tail |
| `POST /admin/model/clear` | drop the armed script |
| `POST /admin/gate/account` | `{"key":"...","uid":123}` map a Gate key |

### Scripted model responses

A script replays an exact SSE sequence with controllable chunk timing, so a
test can observe the first segment before the tail is released. `protocol`
matches the model endpoint (`openai_chat_completions`, `openai_responses` or
`anthropic_messages`). Each entry in `events` is one SSE event: `event` is the
SSE event name the Anthropic protocol uses, `data` is the JSON payload, and
`raw` replaces `data` for markers such as `[DONE]`. `hold_after` is the number
of events written before the tail is held until `/admin/model/release`; a held
stream times out after 60 seconds. `status` plus `body` answer with a plain
HTTP response instead of SSE, which is how a test models an endpoint that does
not support streaming. A script without `once` stays armed for the next
matching request; `once` consumes it on the first one. With no script armed the
fake keeps its default canned reply.

Keying: the model side records `Authorization: Bearer` / `x-api-key` as a
SHA-256 fingerprint, plus `X-NOFX-Task-ID`, `X-NOFX-Step-No` and
`X-NOFX-Attempt` when present. The ticket-18 Harness model caller sends those
headers from the durable task/step boundary, so exact per-task attribution is
available. The Gate side
records the `KEY` fingerprint, method and path; the exchange key is per
trader/account, not per task.

## Handoffs and known limits

- The backend mTLS listener is env-gated in `api/harness_internal_routes.go`
  and now starts in `Server.Start` and stops in `Server.Shutdown`. With
  `NOFX_HARNESS_TLS_LISTEN_ADDR` unset there is no listener, goroutine or log.
- Public market data has a base-URL override: `NOFX_MARKET_DATA_BASE_PATH`
  redirects contract stats and liquidations, and the rig points it at the
  fake. `GATEMCP_ENDPOINT` already covers the MCP side; the fake does not
  implement MCP, so those references still fail closed.
- The execution lock volume copy is `scratch/iso/<ticket>/execution`, shared
  by `nofx` and `nofx-peer` and never mounted by the Harness. The peer backend
  exists for the cross-environment lock proof; see
  `docs/guides/three-service-deployment.md`.
- the Harness store now persists `connection_id` and `upstream_accepts`;
  `connections.json` exports both with the terminal timing.
- the Harness model caller sends task/step/attempt headers; the fake records
  them on every accepted request.
- `GET /api/workspace/recovery` is wired; `capture.sh` records its JSON response.
- 15 inserts the three hook calls at the protection-replacement boundaries.
  Until then, `inject.sh e18-*` proves the env reaches the test-build backend;
  the exit behaviour is proven by `go test -tags test ./faultinject`.
