# monitor-demo

An application monitored by the Monitor, for live demos. It writes records
through the [Go SDK](https://github.com/ads-iscte-rg-ja/monitor-go-sdk) at rates
you set on its page, and shows what happened to each one. With central's
dashboard open next to it, and the remote and the demo in their own terminals,
you stop and start them with Ctrl-C and watch the system react.

```
monitor-demo (SDK) ──gRPC, Unix socket──▶ monitor-remote ──gRPC──▶ monitor-central ──▶ dashboard, alerts
        ▲                                                               │
        └──────────────────── GET /health every 30 s ───────────────────┘
```

## The page

- **Rates:** records per minute for each level, from 0 to 600. INFO is the
  app's routine logs; WARN, ERROR, CRITICAL and PANIC are its errors. A
  PANIC record is only a log line: the app keeps running.
- **Latest records:** the last 200 records, refreshed every second.

  | Colour | Status | Meaning |
  | --- | --- | --- |
  | green | Stored by the remote | the remote acknowledged it; delivering it to central is now the remote's job |
  | red | Waiting in the app | the remote is unreachable: the record waits in the SDK's memory queue, and turns green when the remote is back |
  | dark red | Dropped | the queue was full; the least severe records go first |
  | grey | Refused | the record itself was invalid (the generated records never are) |
  | amber | Failed | any other error, such as the app stopping |

- **Counters:** records waiting in the app, records dropped, and the SDK's last
  background message (for example "agent unavailable, 12 records queued").
- **Crash the app:** an unrecovered panic. The process dies, and the remote
  reports a PANIC `app_crash`, with the stack trace, to central.

## Running the demo with Docker

Everything runs in containers: central's own stack, and this repository's
`compose.yaml` for the remote, the demo app and [Mailpit](https://mailpit.axllent.org/)
(an SMTP server for central's alert emails). The remote and the demo share a
volume, as two processes of one host share its disk. Clone `monitor-central`,
`monitor-remote` and `monitor-demo` side by side.

1. **Central**, from `monitor-central`. In `.env` (from `.env.example`, mode
   0600), set the PostgreSQL and administrator settings, and `SMTP_HOST=mailpit`,
   `SMTP_PORT=1025`, with `SMTP_USER` and `SMTP_PASS` empty. Then:

   ```sh
   make key-secret
   docker compose --env-file .env -f deployments/compose.yaml up --build -d
   make docker/seed-admin
   ```

   `make docker/up/build` starts the backend without the load balancer, which
   publishes the dashboard and gRPC ports: use the command above.
2. **The helpers**, from `monitor-demo`: `docker compose up -d --build mailpit central-link`.
3. **The demo host**, at <http://localhost:3333>: register a host with the health
   endpoint `http://demo:8090/health` (the demo's name on central's network),
   set the alert email and rules as in [Register the demo as a host](#2-register-the-demo-as-a-host),
   and put the key central shows in `monitor-demo/.env`
   as `HOST_API_KEY=<key>`.
4. **The remote and the demo**, each in its own terminal, from `monitor-demo`:

   ```sh
   docker compose up --build --no-deps remote
   docker compose up --build --no-deps demo
   ```

   Ctrl-C in a terminal stops that container with SIGTERM: the same clean exit
   as Ctrl-C on the process. Open <http://localhost:8090>; Mailpit is at
   <http://localhost:8025>.

To clean up: `docker compose down -v` here (the remote's buffer goes with the
volume), and `docker compose --env-file .env -f deployments/compose.yaml down`
in `monitor-central` (add `-v` to delete central's database too).

## Running the demo without Docker

You need Go 1.26+, Docker with Compose (for central), and a C compiler (the
remote uses SQLite through CGO). Clone `monitor-central`, `monitor-remote` and
`monitor-demo` side by side.

### 1. Central

Follow [central's setup](https://github.com/ads-iscte-rg-ja/monitor-central#setup-and-run):
configure `.env`, run `make key-secret`, `make docker/up/build` and
`make docker/seed-admin`, then sign in at <http://localhost:3333>. Central does
not start without SMTP settings; any server its container reaches will do, such
as a local [Mailpit](https://mailpit.axllent.org/). Alerts show on central's
pages whether or not their emails go out.

### 2. Register the demo as a host

In **Hosts → Register host**:

- **Name and hostname:** for example `demo` and `demo.local`.
- **Health endpoint:** an address of this app that central's container can
  reach. Central refuses `localhost` and loopback addresses (its SSRF guard), so:

  | Docker | Health endpoint |
  | --- | --- |
  | Docker Desktop (macOS, Windows) | `http://host.docker.internal:8090/health` |
  | Docker Engine on Linux | `http://172.31.250.1:8090/health` (the gateway of central's Compose network; a firewall must let it through) |

  Without a health endpoint, the host's status follows the remote's contact
  instead: it goes offline when the remote stops sending, after the "offline
  after" minutes.
- **Copy the API key** that central shows once.

In **Account**, set an **Email for alert notifications** (any address: Mailpit
catches them all).

In **Alerts**:

- **New rule** for the host: metric `error_level`, greater than `3`, with
  **Email notification**. It matches at or above the threshold (1 INFO, 2 WARN,
  3 ERROR, 4 CRITICAL, 5 PANIC), so it fires on an ERROR or anything more severe
  in the last 5 minutes;
- central has already created the host's `host_offline` rule (more than 5
  minutes offline with a health endpoint, the "offline after" minutes without
  one; dashboard only). **Edit** it: threshold `0.1` (the lowest accepted is
  0.01) and **Email notification**, so it fires within seconds.

Until the demo runs, central's probe fails, so the host shows offline and the
first `host_offline` alert fires. That is expected: it resolves itself once the
demo is up.

### 3. The remote (terminal 2)

```sh
cd monitor-remote
cp .env.example .env     # set HOST_API_KEY to the key; CENTRAL_GRPC_URL=http://localhost:3334 is the default
CGO_ENABLED=1 go run ./cmd/agent
```

### 4. The demo (terminal 3)

```sh
cd monitor-demo
go run .
```

Open <http://localhost:8090>. The defaults expect the remote's socket at
`../monitor-remote/monitor-agent.sock`, which is where the remote creates it
when run from its folder.

## Things to try

| You do | You see | When |
| --- | --- | --- |
| Turn on ERROR and CRITICAL | green rows; the records in central's **Error logs**; an incident in **Alerts** (reload it), on the dashboard and in Mailpit | rules run every 15 s, the remote sends every 10 s |
| Ctrl-C the remote | new rows turn red and "Waiting in the app" grows; central gets nothing new, but the host stays online (its status follows the health endpoint, which still answers) | at once |
| Start the remote again | the red rows turn green, in order | within about 5 s |
| Leave the remote down a few minutes (or set INFO to 600 for about 20 s) | at the default queue limit (200), INFO rows are dropped first and the errors are kept | depends on the rates |
| Ctrl-C the demo | a clean exit: the client closes and nothing is reported; central's probe fails, the host goes offline and the `host_offline` rule fires | 15 to 45 s (probe every 30 s) |
| Start the demo and press **Crash the app** | a PANIC "application crashed" with the stack trace in central's **Error logs**; the `error_level` rule fires, unless its incident is still open from an earlier error | 10 to 20 s |

## Configuration

Environment variables; none is required when the repositories are side by side.

| Variable | Default | Meaning |
| --- | --- | --- |
| `MONITOR_AGENT_SOCKET` | `../monitor-remote/monitor-agent.sock` | the remote's `AGENT_SOCKET` |
| `DEMO_ADDR` | `:8090` | where the page and `/health` listen; every interface, so central's container can probe it |
| `DEMO_APP` / `DEMO_ENVIRONMENT` | `monitor-demo` / `demo` | the names of the records in central |
| `DEMO_QUEUE_LIMIT` | `200` | the SDK's memory queue, small so that drops show within minutes |
| `CENTRAL_DASHBOARD_URL` | `http://localhost:3333` | linked from the page |

The page has no login, and listens on every interface by default: run it on a
machine and network you control. Requests from other sites cannot change the
rates or crash the app (Go's cross-origin protection), and the page sends the
same security headers as central.

## How the statuses are worked out

The SDK tells the app whether a record was refused, but not whether the remote
stored it or the SDK queued it: `Log` returns `nil` in both cases, and `Stats`
gives only counts (ADR-0025). The app mirrors the SDK's queue from those counts,
following the SDK's rules: the queue keeps its order, a record is sent at once
only when the queue is empty, and a full queue evicts the least severe record,
the oldest first. One goroutine writes every record, so the mirror is exact; it
would only drift if the remote refused a record that was already queued, which
the generated records never are.

## Development

```sh
go test -race ./...
```

| Path | Role |
| --- | --- |
| `main.go` | configuration, the SDK client, the page server, a clean Ctrl-C |
| `internal/traffic` | the generator, the record journal and the queue mirror |
| `internal/web` | the page, its JSON API and `/health` |
| `frontend/` | templates, styles, vanilla JS and Tailwind's browser build, as in central (embedded in the binary) |

CI is monitor-platform's shared Go workflow (`.github/workflows/ci.yml`).
