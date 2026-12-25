# Tasks

## 1. Repository skeleton

- [x] 1.1 Create `go.mod` (module `drop`, Go 1.27) and `internal/build` with `Version` defaulting to `dev` and the constant `ClientVersion`; verify `go build ./...` succeeds
- [x] 1.2 Add `scripts/run.sh` (capped runner: memory, tasks, CPU, timeout, low priority, no core dumps); verify `scripts/run.sh -m 64M sh -c 'head -c 200M /dev/zero | tail'` is stopped by the memory limit
- [x] 1.3 Add `Makefile` with `build`, `test` and `vet` (`go vet` and `gofmt -l`), all through `scripts/run.sh`; verify each target runs and exits 0 on the empty module
- [x] 1.4 Replace `.gitignore` with Go rules (`bin/`, `.env`, `.templstack/`, editor files); verify `git status` shows no build output after `make build`

## 2. Messages

- [x] 2.1 Add `internal/signaling/messages.go`: structs for every message of the signaling spec, `Encode`, `Decode`, protocol constants (version, code length, limits, timeouts); verify with unit tests for each message and for invalid JSON, unknown type and unknown fields
- [x] 2.2 Add `hello` field validation (kind, device identifier, name cleaning, public IPv4 filter) and code validation; verify with table tests that cover the "Hello field rules" scenarios
- [x] 2.3 Add `internal/signaling/testdata/messages.json` with one example of every message; verify a test decodes and re-encodes each entry to the same JSON

## 3. Rate limiter

- [x] 3.1 Add `internal/signaling/limiter.go` with an injected clock: 5 failures in 60 seconds, doubling blocks up to 15 minutes, reset after 15 minutes, IPv6 /64 grouping, removal of idle entries; verify with unit tests for each "Join rate limit" and "Growing blocks for repeated guessing" scenario and for entry removal

## 4. Hub

- [x] 4.1 Add `internal/signaling/hub.go`: connection states, `host` with random unique codes and tokens, `hostFailed` when none is free; verify with tests for the "Hosting a code" and "Host takeover of a live code" scenarios, using a fake clock and in-memory queues
- [x] 4.2 Add `join`, `paired` with roles and the same-network hint, `joinFailed` reasons, and the limiter call; verify with tests for the "Joining by code", "Guest return", "Failed join" and "Same-network hint" scenarios
- [x] 4.3 Add `signal` relay, `leave`, `unhost`, disconnect handling, `peerLeft`, code lifetime the 10-minute reservation with its sweep and its limit of 4 per address, and `replaced`; verify with tests for the "Signal relay", "End of a pairing", "Code lifetime", "Code reservation", "Replaced connections" and "Limit of reservations per address" scenarios
- [x] 4.4 Add the bounded outgoing queue (64 messages, overflow closes the connection); verify with a test of the "Slow reader" scenario and run all hub tests with `-race`

## 5. WebSocket server and client

- [x] 5.1 Add `internal/signaling/server.go`: upgrade at `/ws`, origin check, client address from the configured header or the socket, 32 connections per address, 16 KiB read limit, `hello` within 10 seconds, 45-second idle close, `ping` / `pong`, `unsupported` for a wrong first message; verify with `httptest` tests for the "Version handshake", "Liveness", "Resource limits", "Origin check" and "Client address behind a proxy" scenarios
- [x] 5.2 Add `internal/signaling/client.go`: dial, `hello`, typed send and receive, periodic `ping`, close; verify with an end-to-end test where two clients pair through a test server, exchange signals in both directions, and one leaves

## 6. Server binary

- [x] 6.1 Add `cmd/server`: configuration from `PORT`, `DROP_CLIENT_IP_HEADER`, `DROP_ALLOWED_ORIGINS`, `DROP_STUN_URLS`; `/ws`; `/health`; listen on IPv6 and IPv4; shutdown within 5 seconds on SIGINT or SIGTERM; log the address source at start; verify with tests for both `server-health` requirements and for configuration parsing
- [ ] 6.2 Verify the whole change: `make vet` and `make test` (with `-race`) exit 0, `openspec validate v2-signaling-server --strict` passes, and a manual run of `bin/server` answers `GET /health` and pairs two `client.go` test clients on a real port

## Workflow follow-up

- Archive the change after review.
