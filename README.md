# AirTalk

AirTalk is a self-hosted voice and text matchmaking app. It supports anonymous sessions, one-to-one calls, private chat, staged Mystery profile sharing, friends, call history, moderation, and in-call games.

The browser runs Next.js. Go handles authentication, matchmaking, and WebSocket signaling. PostgreSQL stores production data. SQLite is available for native development. LiveKit is the self-hosted media server, and the included Caddy proxy serves the app, API, and WebSockets through one origin.

Avatars, game prompts, and icebreakers are generated from local assets or templates. Chat translation uses a small built-in phrase dictionary. Unsupported phrases display unchanged. The default deployment needs no hosted avatar, AI, STUN, or TURN provider.

## Native development

Install Node.js 22, Go 1.26.6 or newer, and a C compiler for the SQLite driver. From the repository root:

```sh
npm ci
go -C services/api run ./cmd/server
```

Run `npm run dev` in another terminal and open [localhost:3000](http://localhost:3000). Native development uses SQLite and local WebRTC without an external ICE server. Set a stable `JWT_SECRET` in `.env.local` to keep development sessions after restarting. Native WebRTC without a local media server is intended for same-machine or reachable LAN testing.

## Self-host with Docker Compose

Copy `.env.example` to `.env.self-host` and set **different** random values for `POSTGRES_PASSWORD`, `JWT_SECRET`, `ADMIN_API_KEY`, and `LIVEKIT_API_SECRET`. Run `openssl rand -hex 32` separately for each value. Then run:

```sh
docker compose --env-file .env.self-host -f infra/docker/docker-compose.yml up --build -d
```

Open [localhost:3000](http://localhost:3000). Only Caddy and media transport ports are published. The API, frontend container, and database communicate on private Docker networks. Docker volumes persist PostgreSQL data, uploads, and proxy certificates. `/health` checks database connectivity.

For a public deployment, set these values before building:

| Variable | Example |
| --- | --- |
| `APP_ADDRESS` | `chat.example.com` |
| `APP_ORIGIN` | `https://chat.example.com` |
| `LIVEKIT_HOST` | `wss://chat.example.com/livekit` |
| `RTC_NODE_IP` | The media host IP reachable from clients |
| `WEB_BIND` | `0.0.0.0` |

Allow TCP ports 80 and 443 for HTTPS, plus TCP 7881 and UDP 7882–7889 for LiveKit media and UDP 3478 for its built-in TURN relay. The media configuration advertises the configured IP directly. If users are behind restrictive firewalls, configure TURN over TLS with your own certificate and hostname. Caddy can obtain a public certificate automatically or use certificates you supply. See [LiveKit firewall configuration](https://docs.livekit.io/transport/self-hosting/ports-firewall/) and [self-hosting deployment](https://docs.livekit.io/transport/self-hosting/deployment/).

Before updating an existing install, back up the database and upload volume. Startup adds per-user history visibility fields to the existing schema. Entries removed by the old destructive delete cannot be restored from the migration.

## Deploy the app on Render

The [Render setup](infra/render/README.md) packages the app, API, and WebSocket gateway as one Render service. Use a publicly reachable LiveKit host for media.

## Checks and capacity

```sh
npm ci
npm run typecheck
node --experimental-strip-types --test tests/socket.test.mjs
NEXT_TELEMETRY_DISABLED=1 npm run build
go -C services/api vet ./...
go -C services/api test -race ./...
AIRTAK_LOAD_TEST=1 go -C services/api test -race -run '^TestRealtime1500Connections$' -v ./internal/realtime
```

The last test opens 1,500 authenticated WebSockets, waits for 750 distinct matches, and verifies their database rows. It binds a loopback listener and uses a temporary SQLite database by default. Set `AIRTAK_TEST_DATABASE_URL` to point it at a disposable PostgreSQL database. The test covers connections and matchmaking. Media capacity depends on the host’s bandwidth, CPU, and number of simultaneous screen shares.

The [media integration tests](tests/media/README.md) cover two-browser microphone and display capture, plus a larger WebRTC transport workload.

Run one Go signaling instance per deployment. Its worker pool bounds match persistence concurrency, and the match queue, room membership, and invitations live in that instance. The media server is separate from signaling. Multiple interchangeable signaling replicas would require shared presence and routing state.

## Repository guide

- `apps/web` contains the browser app.
- `services/api` contains the Go API, matchmaking, and signaling.
- `infra/docker` contains the self-hosted deployment.
- `docs` contains protocol and architecture notes.
