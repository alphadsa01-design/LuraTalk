# AirTalk on Render

This Blueprint runs the Next.js app, Caddy ingress, and one Go API in a Render Docker web service. The app and WebSocket endpoint share the Render URL. PostgreSQL is reachable through the Render private network. A persistent disk keeps uploaded files across deploys.

This is a new-deployment template. If you already have an AirTalk service or database on Render, review the Blueprint plan before applying it. Keep the existing database and signing key if you need to preserve existing accounts and sessions. The proposed service, disk, and database use paid resources.

## Media host

Run LiveKit and TURN on a host you control with a public HTTPS/WSS endpoint and the raw WebRTC ports. Render's public web ingress handles HTTP and WebSockets. It does not expose LiveKit's public ICE or TURN transport ports. The media host must have a trusted TLS certificate and reachable ICE/TURN listeners. See [Render port binding](https://render.com/docs/web-services#port-binding) and [LiveKit firewall configuration](https://docs.livekit.io/transport/self-hosting/ports-firewall/).

Set these variables on the Render service using the key pair from that media host:

| Variable | Value |
| --- | --- |
| `LIVEKIT_HOST` | Public WSS endpoint, for example `wss://rtc.example.com` |
| `LIVEKIT_API_KEY` | Key configured on the media host |
| `LIVEKIT_API_SECRET` | Matching secret |
| `LIVEKIT_INTERNAL_HOST` | Optional separate HTTP(S) endpoint for LiveKit administration. Defaults to the public endpoint. |
| `APP_ORIGIN` | Optional primary custom HTTPS origin. Defaults to the Render service URL. |
| `CORS_ORIGINS` | Optional comma-separated list of allowed browser origins. Defaults to the primary app origin. |
| `INGRESS_PROXY_CIDRS` | Space-separated verified upstream proxy CIDRs for deriving per-client IPs from forwarded headers. Defaults to trusting only loopback. |

In Render, select the Git repository and `main` branch, set the Blueprint path to `infra/render/render.yaml`, and review the plan with automatic syncing disabled. The Blueprint's auto-deploy setting is also off. New resources receive generated JWT and admin credentials. Keep those values in Render's environment settings.

Verify your ingress proxy ranges before trusting forwarded client IPs. If the proxy address is being used for rate limits, requests behind that proxy share a limit. Keep one Go instance per deployment because the queue and live room membership are held in memory. Before a load test, verify `/health` and run the [browser smoke test](../../tests/media/README.md) against the staging URL. Run the 1,500-client probe from a separate machine, using a staging database and media host. The load probe creates anonymous test sessions and calls in whichever database backs its target.
