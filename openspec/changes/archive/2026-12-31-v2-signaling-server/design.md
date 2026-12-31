# Design

## Context

Branch `v2` holds no code. This change sets the repository layout that the next changes fill in, and builds the first piece: the signaling server.

The earlier Go version of Drop was replaced by Rust because of its structure, not because of Go: interfaces with a single implementation, pass-through wrappers, several components sharing one resource. The layout below is chosen to avoid that.

Planned v2 changes, in order. Each one ships working, tested behavior:

1. `v2-signaling-server` (this one): skeleton, signaling protocol, server.
2. Transfer engine: peer wire protocol, pion link, partial files, folder watching.
3. CLI: quick mode and terminal UI.
4. Web: templstack app, browser engine in JavaScript, service worker, static files, `/downloads`, Docker image.
5. Desktop: native engine with a local UI.

## Goals / Non-Goals

**Goals:**

- A layout where each package has one job and can be tested alone.
- A signaling protocol that is specified, versioned, and closes the v1 defects listed in the proposal.
- Hub logic testable without sockets or real time.

**Non-Goals:**

- TURN relay, more than two peers per session, remembered devices, host approval of joins. Decided against for v2.0.
- Persistence or several server instances. State is in memory, one instance, as in v1.
- Encryption of signaling beyond TLS at the proxy.

## Decisions

### D1. Repository layout

```
cmd/server/            server binary (this change)
cmd/drop/              CLI (change 3)
cmd/desktop/           desktop app (change 5)
internal/build/        build identifier
internal/signaling/    messages, hub, rate limiter, WebSocket server, Go client
internal/transfer/     peer wire protocol and engine (change 2)
internal/rtc/          pion link (change 2)
internal/web/          templstack app (change 4)
internal/tui/          terminal UI (change 3)
internal/desktop/      desktop host (change 5)
scripts/run.sh         capped runner for builds and tests
```

Rules for all v2 code:

- An interface exists only where two implementations exist (a real one and a test double count as two only when the double replaces a network or the clock).
- No file above 800 lines. Tests sit beside the code as `_test.go`.
- One owner per resource: one goroutine or one mutex owns each piece of state.
- Module name `drop`, as in the owner's other Go applications. Go 1.27. Latest dependency versions.

Alternative considered: one package per binary with shared code duplicated. Rejected: the signaling messages and the transfer engine are used by three binaries.

### D2. Package `internal/signaling`

| File | Content |
|---|---|
| `messages.go` | Message structs, `Encode`, `Decode`, field validation, protocol constants. Used by server and Go clients. |
| `limiter.go` | Join rate limiter per address. |
| `hub.go` | Pairing state machine. No network, no `time.Now`: the clock is a parameter. |
| `server.go` | HTTP upgrade, origin check, per-address connection count, read and write loops, timeouts. Calls the hub. |
| `client.go` | Go client: dial, `hello`, send, receive, ping. Used by the server tests now and by the CLI and desktop later. |

The hub is one struct guarded by one mutex. Each connection has a bounded outgoing queue and one writer goroutine. The hub never blocks on a socket: it puts messages in queues, and a full queue closes that connection. This is the v1 design with the bound added.

Connection states: `new` → (`hello`) → `idle` → `hosting` ↔ `paired` (host side), or `idle` ↔ `paired` (guest side). Every message handler is a method that checks the state first.

Alternative considered: one goroutine per hub with a command channel. Rejected: the mutex version is shorter and the critical sections are tiny.

### D3. No peer identifier on the wire

In v1 the client chose its `peerId` and addressed signals by `targetPeerId`. Any socket could announce another peer's identifier. In v2 the server identifies a peer by its connection, and a signal always goes to the paired connection. Clients never see a routing identifier.

`deviceId` is different: a stable identifier the client stores and reports in `hello`. The server passes it to the paired peer and gives it no meaning. The transfer engine uses it to match partial files to their sender. It is not a secret and proves nothing.

### D4. Code ownership token

The owner chose 4-digit codes that stay valid while the host is online. A phone browser in the background drops its WebSocket often, and the link the host shared carries the code, so the code must survive a reconnect. v1 let any client request any free code, which lets a third party take a code right after its host dropped and receive the guest that opens the old link.

The server gives the host a random token (128 bits, hex) with the code. Only `host {code, token}` gets a reserved code back. The reservation lasts 10 minutes and is kept in the hub as `code → {token, expiry}`. Expired reservations are removed when codes are drawn and by a periodic sweep.

The same token takes a code over from a connection that still looks alive. A host that moves from Wi-Fi to mobile data reconnects at once, while the server needs up to 45 seconds to notice that the old socket is dead. Without the takeover the host would get a new code and the guest could not come back. The guest has the same problem, so each pairing gives the guest a token of its own in `paired`, and `join {code, token}` replaces the guest's stale connection instead of failing as `busy`.

A connection that loses its place receives `replaced` first. A duplicated browser tab holds the same token as the original; without this message the two tabs would take the place from each other on every automatic reconnect.

Reservations are capped at 4 per address. `host` has no rate limit, and each host that disconnects reserves a code for 10 minutes, so one address could otherwise reserve all 10,000 codes.

`leave` ends a pairing and nothing else. Giving up a code is a separate message, `unhost`: a `leave` that crosses a `peerLeft` on the wire would otherwise release the host's code by accident.

Alternative considered: bind the reservation to `deviceId`. Rejected: the paired peer learns the `deviceId`.

### D5. Rate limiter

Map from address key to `{failures in window, block end, block length, last block}`. The key is the IPv4 address or the IPv6 /64 prefix. An IPv6 failure also counts against the /48 prefix with a limit of 20: a /48 is what one customer or one free tunnel gets, and it holds 65,536 different /64 prefixes, so the /64 limit alone would not limit such a client at all. Entries with no block and no recent failure are removed by the same periodic sweep. Only joins that fail as `invalid` count, so a user behind a shared address is not blocked by other users' successful joins, and a guest that keeps retrying while its host is `away` is not blocked either. A reserved code answers `away` instead of `invalid`: this tells a guesser that the code exists, which is harmless because a reserved code cannot be joined or taken without its token.

With 5 guesses per minute at most, and far fewer after repeated blocks, finding one specific host's code takes on the order of days per address. The chance of hitting any waiting host grows with the number of hosts online; see Risks.

A message is at most 16 KiB. Negotiation messages are a few KiB, and 64 queued messages then hold at most 1 MiB per connection.

### D6. Liveness

Browsers cannot observe WebSocket protocol pings, so clients need an application-level `ping` / `pong` to detect a dead connection. The same messages feed the server's idle timer: any message resets it. Clients send `ping` every 15 seconds; the server closes after 45 seconds of silence.

### D7. JSON and WebSocket libraries

- `encoding/json/v2`: decode `type` first, then the matching struct. Unknown fields are ignored for forward compatibility.
- `github.com/coder/websocket`: maintained, context-based, no dependencies, read limit and ping built in. Already used in the owner's other Go projects.

`internal/signaling/testdata/messages.json` holds one example of every message. The Go tests check that encoding and decoding match it. The browser client in change 4 is checked against the same file, so the two implementations cannot drift apart silently.

### D8. Build identifier

`internal/build.Version` is set with `-ldflags -X` from `BUILD_SHA`, default `dev`. It is the value in `/health` and in `welcome.version`.

`internal/build.ClientVersion` is an integer constant in the source, raised by hand when a release should make installed native clients show an update notice. The server sends it as `welcome.clientVersion`; a native client compares it with its own. The build identifier cannot serve for this: it changes on every deployment, also when only the web app changed.

### D9. Server configuration

| Variable | Default | Meaning |
|---|---|---|
| `PORT` | `4321` | Listening port, as in v1. |
| `DROP_CLIENT_IP_HEADER` | empty | Header that carries the client address. Production sets `CF-Connecting-IP` (Cloudflare Tunnel). Empty means the socket address. |
| `DROP_ALLOWED_ORIGINS` | empty | Comma-separated extra origins allowed to open `/ws`. |
| `DROP_STUN_URLS` | `stun:stun.l.google.com:19302` | Comma-separated STUN URLs sent in `welcome`. |

### D10. Capped runner

`scripts/run.sh` runs a command in a `systemd-run --user --scope` with memory, task and CPU limits, low priority and a timeout, as in the owner's other Go projects. `make test`, `make build` and `make vet` go through it. Checks are `go vet`, `gofmt -l` and `go test`.

## Risks / Trade-offs

- [10,000 codes and no host approval: a guesser can land in a waiting host's session] → Rate limit per address; the host sees the peer's name and can disconnect. A guesser that gets in can still pull files the host has already queued. Accepted by the owner for v2.0; host approval of joins is the fix if this proves a problem.
- [Users behind one shared address share the rate limit] → Only failed joins count, and the block starts at 60 seconds.
- [A wrong `DROP_CLIENT_IP_HEADER` in production puts every user on one address, or lets clients forge their address] → Documented in the deployment notes of change 4; the server logs the address source at start.
- [The limits of 32 connections and 4 reservations count per /64, so the holder of a whole /48 could occupy all 10,000 codes] → Accepted for v2.0: it blocks pairing but exposes no data, and a botnet of IPv4 addresses could do the same. A cap per /48 in the hub is the fix if it happens.
- [After a server-side close a client sees a dropped socket, not a close code] → Clients act on the last message (`unsupported`, `replaced`), never on the close code.
- [Server restart loses codes and reservations] → Clients reconnect and hosts get a new code. Same as v1.
- [The client reports its own `publicIpv4`, so `lan` can be forged] → `lan` is a display hint only. Kept by the owner's choice.

## Migration Plan

Nothing is deployed by this change. The v1 service keeps running from `main`.

## Open Questions

None.
