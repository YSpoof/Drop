# Proposal

## Why

Drop v2 is a rewrite from scratch in Go. Every other part (transfer engine, CLI, web app, desktop app) needs the repository skeleton and a signaling server to pair two devices, so this comes first. The v1 signaling had no specification and several defects: pairing codes drawn from 625 values with unlimited guesses, client-chosen peer IDs that another socket could take over, no idle timeout (a dead socket kept its code forever), no protocol version, and ICE servers hardcoded in each client.

## What Changes

- **BREAKING**: new signaling protocol, version 2. v1 clients cannot pair through a v2 server.
- New Go module `drop` with the v2 layout, a capped runner script for builds and tests, and the `cmd/server` binary.
- Signaling over WebSocket at `/ws`:
  - Version handshake (`hello` / `welcome`). A client with another protocol version is told so and disconnected.
  - The server assigns the peer ID of each connection. Clients no longer choose it.
  - The server sends the ICE server list, its build version and the native client release number in `welcome`. Native clients use the release number to show an update notice.
  - 4-digit pairing codes over the full range `0000`–`9999`, valid while the host stays connected and is not paired. A host or a guest that reconnects from another network takes its place back with a token.
  - Failed joins are rate limited per client IP address.
  - Signals are relayed only between the two paired peers. The pairing lasts until one of them leaves or disconnects, so an ICE restart can be signaled during a session.
  - Idle connections are closed. Message size, queue length, and connections per IP address are bounded.
  - Browser connections are accepted only from allowed origins.
- `GET /health` reports liveness and the build identifier, as in v1.
- Not in this change: static files, the web app, `/downloads`, the Docker image. They come with the web change.

## Capabilities

### New Capabilities

- `signaling`: the WebSocket protocol and the server rules that pair two devices by code and relay their WebRTC negotiation.
- `server-health`: the liveness endpoint of the server.

### Modified Capabilities

None. v2 starts with no specs.

## Impact

- New code: `go.mod`, `cmd/server`, `internal/signaling`, `internal/build`, `scripts/run.sh`, `Makefile`, `.gitignore`.
- Dependencies: `github.com/coder/websocket`. JSON through `encoding/json/v2`.
- New server configuration: `PORT` (as v1), `DROP_CLIENT_IP_HEADER`, `DROP_ALLOWED_ORIGINS`, `DROP_STUN_URLS`.
- Deployment: none yet. The v1 service on `main` keeps running until the web change replaces the image.
- Later changes depend on this one: the transfer engine and the CLI use the message types and the client from `internal/signaling`; the web app implements the same messages in JavaScript.
