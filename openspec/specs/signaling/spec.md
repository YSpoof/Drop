# signaling Specification

## Purpose

Pairs two devices by a short code and relays their WebRTC negotiation, without ever carrying file data. Defines the WebSocket messages every Drop client speaks and the rules the server enforces.

## Requirements

### Requirement: Message format
The server SHALL exchange signaling messages at `GET /ws` as WebSocket text frames, each holding one JSON object with a string field `type`. Type values and field names SHALL be camelCase. The server SHALL ignore a message whose JSON is invalid or whose `type` is unknown, and SHALL ignore unknown fields.

#### Scenario: Unknown message type
- **WHEN** a connected client sends `{"type":"somethingNew"}`
- **THEN** the server sends no reply and keeps the connection open

#### Scenario: Invalid JSON
- **WHEN** a connected client sends a text frame that is not valid JSON
- **THEN** the server sends no reply and keeps the connection open

### Requirement: Version handshake
The first message of a connection SHALL be `hello {v, kind, version, deviceId, name, publicIpv4?}`, where `v` is the protocol version (2). When `v` is 2 and the fields are valid, the server SHALL reply `welcome {version, clientVersion, iceServers}`. When the first message is not a valid `hello` with `v` equal to 2, the server SHALL reply `unsupported {v: 2}` and close the connection. The server SHALL close a connection that sends no `hello` within 10 seconds.

#### Scenario: Supported client
- **WHEN** a client sends `hello` with `v` 2, `kind` `cli`, a valid `deviceId` and a `name`
- **THEN** the server replies `welcome` with its build version, the native client release number and the ICE server list

#### Scenario: Client of another protocol version
- **WHEN** a client sends `hello` with `v` 3
- **THEN** the server replies `unsupported` with `v` 2 and closes the connection

#### Scenario: v1 client
- **WHEN** a client sends `announce` as its first message
- **THEN** the server replies `unsupported` with `v` 2 and closes the connection

#### Scenario: Silent connection
- **WHEN** a client opens a connection and sends nothing for 10 seconds
- **THEN** the server closes the connection

### Requirement: Hello field rules
The server SHALL accept `kind` values `web`, `cli` and `desktop`. `deviceId` SHALL be 1 to 64 characters from `A-Z a-z 0-9 _ -`. The server SHALL remove control characters and bidirectional formatting characters from `name`, trim it, and cut it to 40 characters; an empty result SHALL become `Drop`. `publicIpv4` SHALL be kept only when it is a public IPv4 address. A second `hello` on the same connection SHALL be ignored.

#### Scenario: Name with control characters
- **WHEN** a client sends `hello` with a `name` containing an escape character and a line break
- **THEN** the name the server later shows to a paired peer contains neither

#### Scenario: Invalid device identifier
- **WHEN** a client sends `hello` with a `deviceId` of 80 characters
- **THEN** the server replies `unsupported` and closes the connection

#### Scenario: Private address reported
- **WHEN** a client sends `hello` with `publicIpv4` `192.168.0.10`
- **THEN** the server treats the client as having reported no public address

### Requirement: ICE servers from the server
`welcome.iceServers` SHALL be a list of objects `{urls, username?, credential?}` taken from the server configuration, so that clients hold no hardcoded ICE server. With no configuration the list SHALL hold one entry for `stun:stun.l.google.com:19302`.

#### Scenario: Default configuration
- **WHEN** the server runs with no ICE configuration and a client completes the handshake
- **THEN** `welcome.iceServers` is `[{"urls":["stun:stun.l.google.com:19302"]}]`

#### Scenario: Configured servers
- **WHEN** the server is configured with two STUN URLs
- **THEN** `welcome.iceServers` holds those two URLs and not the default

### Requirement: Hosting a code
After the handshake a client that is not paired MAY send `host {code?, token?}`. The server SHALL assign it a pairing code of 4 decimal digits, drawn at random from `0000` to `9999` among the codes not in use, and reply `code {code, token}`, where `token` is a secret that proves ownership of the code. A client that already hosts SHALL receive its current code and token again. When no code is free the server SHALL reply `hostFailed {reason: "unavailable"}`.

#### Scenario: New host
- **WHEN** a client with no code sends `host`
- **THEN** the server replies `code` with a 4-digit code that no other host holds, and a token

#### Scenario: Repeated host request
- **WHEN** a client that hosts code `4821` sends `host` again
- **THEN** the server replies `code` with `4821` and the same token

#### Scenario: Codes are unique
- **WHEN** 500 clients host at the same time
- **THEN** all 500 codes differ

### Requirement: Code lifetime
A code SHALL stay valid while its host is connected. While the host is paired, the code SHALL remain owned by the host but SHALL NOT accept another join. When the pairing ends and the host is still connected, the code SHALL accept joins again. The code SHALL be released when the host sends `unhost {}` while not paired. An `unhost` from a client that does not host, or that is paired, SHALL be ignored.

#### Scenario: Code reused after a session
- **WHEN** the guest of host code `4821` disconnects and another client joins `4821`
- **THEN** the join succeeds

#### Scenario: Host gives the code up
- **WHEN** a host that is not paired sends `unhost`
- **THEN** a later join with its code fails with reason `invalid`

#### Scenario: Leave does not release a code
- **WHEN** a host that is not paired sends `leave`
- **THEN** the host keeps its code and a join with it succeeds

### Requirement: Code reservation across host reconnects
When a host disconnects, the server SHALL reserve its code for 10 minutes. During that time a join with the code SHALL fail with reason `away`, and no other host SHALL receive the code. A client that sends `host {code, token}` with the reserved code and its token SHALL become the host of that code again. A `host` request with a wrong or missing token, or for a code that is not reserved, SHALL be answered with a new random code.

#### Scenario: Host reconnects
- **WHEN** the host of `4821` loses its connection, reconnects within 10 minutes and sends `host` with `4821` and its token
- **THEN** the server replies `code` with `4821`

#### Scenario: Another client asks for a reserved code
- **WHEN** a client sends `host` with reserved code `4821` and a wrong token
- **THEN** the server replies `code` with a different code

#### Scenario: Reservation expires
- **WHEN** 10 minutes pass after the host of `4821` disconnected
- **THEN** `4821` is free and may be assigned to any host

### Requirement: Host takeover of a live code
When a client that neither hosts nor is paired sends `host {code, token}`, the code is held by another connection, and the token is that code's token, the server SHALL end the other connection as if it had disconnected, without reserving the code, and SHALL make the sender the host of the code with the same token. With a wrong token the sender SHALL receive a new random code and the other connection SHALL NOT be affected.

#### Scenario: Host changes network
- **WHEN** the host of `4821` opens a second connection and sends `host` with `4821` and its token while the first connection is still open
- **THEN** the server closes the first connection and replies `code` with `4821` on the second

#### Scenario: Takeover during a pairing
- **WHEN** a paired host takes over its code from a second connection
- **THEN** the guest receives `peerLeft` with reason `disconnected`, and a join with the code succeeds afterwards

#### Scenario: Wrong token
- **WHEN** a client sends `host` with the code of a connected host and a wrong token
- **THEN** the client receives a different code and the connected host keeps its code

### Requirement: Replaced connections
Before the server ends a connection because another connection took its place, by host takeover or by guest return, it SHALL send `replaced {}` to the connection it ends. A client that receives `replaced` does not reconnect by itself, so that two copies of one client cannot take each other's place in a loop.

#### Scenario: Old connection is told
- **WHEN** a host takes over its code from a second connection
- **THEN** the first connection receives `replaced` and is then closed

#### Scenario: Old guest connection is told
- **WHEN** a guest returns on a second connection with its pairing token
- **THEN** its first connection receives `replaced` and is then closed

### Requirement: Limit of reservations per address
The server SHALL hold at most 4 code reservations per client IP address, grouped as for the join rate limit. A further reservation from the same address SHALL replace that address's oldest reservation, whose code becomes free.

#### Scenario: Many hosts from one address disconnect
- **WHEN** 5 hosts of one address disconnect one after the other
- **THEN** 4 codes are reserved, and the code of the first host to disconnect is free

### Requirement: Joining by code
After the handshake a client MAY send `join {code}`. When the code belongs to a connected host that is not paired, the server SHALL pair the two connections and send `paired {role, peer: {deviceId, name}, lan}` to both, with `role` `host` for the host and `guest` for the joiner, and `peer` describing the other side. The message to the guest SHALL also carry `token`, a secret created for this pairing.

#### Scenario: Successful join
- **WHEN** a client sends `join` with the code of a waiting host
- **THEN** the host receives `paired` with role `host` and the guest's name and device identifier, and the guest receives `paired` with role `guest` and the host's name and device identifier

### Requirement: Guest return
When a client that neither hosts nor is paired sends `join {code, token}`, the host of the code is paired, and the token is the one given to the guest of that pairing, the server SHALL end the old guest connection as if it had disconnected and then pair the sender with the host as for any join. With a wrong or missing token the join SHALL fail with reason `busy`.

#### Scenario: Guest changes network
- **WHEN** the guest of a pairing opens a second connection and sends `join` with the code and its pairing token while its first connection is still open
- **THEN** the server closes the first connection, the host receives `peerLeft` with reason `disconnected` and then `paired`, and the second connection receives `paired` with role `guest` and a new token

#### Scenario: Another device tries the code
- **WHEN** a client sends `join` with the code of a paired host and no token
- **THEN** the server replies `joinFailed` with reason `busy` and the pairing is not affected

### Requirement: Failed join
The server SHALL answer a `join` that cannot pair with `joinFailed {reason}`. The reason SHALL be `invalid` for a malformed or unknown code, `away` for a reserved code (its host is disconnected and may return), `busy` when the host is already paired, and `state` when the sender hosts a code or is paired.

#### Scenario: Unknown code
- **WHEN** a client sends `join` with a code no host holds
- **THEN** the server replies `joinFailed` with reason `invalid`

#### Scenario: Host is away
- **WHEN** a client sends `join` with a code whose host disconnected 1 minute ago
- **THEN** the server replies `joinFailed` with reason `away`, and the failure does not count toward the join rate limit

#### Scenario: Host is busy
- **WHEN** a client sends `join` with the code of a host that is paired
- **THEN** the server replies `joinFailed` with reason `busy`, and the existing pairing is not affected

#### Scenario: Sender is hosting
- **WHEN** a client that hosts a code sends `join`
- **THEN** the server replies `joinFailed` with reason `state`

### Requirement: Same-network hint
`paired.lan` SHALL be true only when both peers reported a public IPv4 address in `hello` and the two addresses are equal.

#### Scenario: Same public address
- **WHEN** both peers reported `203.0.113.7`
- **THEN** both `paired` messages carry `lan` true

#### Scenario: One side reported nothing
- **WHEN** only the host reported a public address
- **THEN** both `paired` messages carry `lan` false

### Requirement: Join rate limit
The server SHALL count joins that fail with reason `invalid` per client IP address, grouping IPv6 addresses by their /64 prefix. When an address reaches 5 such failures within 60 seconds, the server SHALL refuse every join from it that comes from a client that neither hosts nor is paired, for 60 seconds, with `joinFailed {reason: "rateLimited", retryAfter}`, `retryAfter` in seconds.

#### Scenario: Guessing codes
- **WHEN** one address sends 5 joins with unknown codes within 60 seconds and then a sixth join
- **THEN** the sixth join fails with reason `rateLimited` and `retryAfter` of at most 60, even if its code is valid

#### Scenario: Other addresses are not affected
- **WHEN** one address is blocked
- **THEN** a join with a valid code from another address succeeds

#### Scenario: IPv6 neighbors
- **WHEN** two IPv6 addresses of the same /64 prefix send 3 failing joins each within 60 seconds
- **THEN** the next join from either of them fails with reason `rateLimited`

### Requirement: Join rate limit for IPv6 networks
For an IPv6 client the server SHALL count each failed join also against the /48 prefix of its address, with a limit of 20 failures within 60 seconds and the same blocking rules. A join SHALL be refused while either the /64 or the /48 of its sender is blocked.

#### Scenario: Guessing from many addresses of one network
- **WHEN** 20 joins with unknown codes arrive within 60 seconds from 20 different /64 prefixes of one /48
- **THEN** a join from any address of that /48 fails with reason `rateLimited`

#### Scenario: Another network
- **WHEN** a /48 is blocked
- **THEN** a join with a valid code from an address of another /48 succeeds

### Requirement: Growing blocks for repeated guessing
Each further block of the same address SHALL last twice as long as its previous block, up to 15 minutes. The block length SHALL return to 60 seconds after 15 minutes without a block.

#### Scenario: Repeated offender
- **WHEN** an address is blocked, waits, and reaches the limit again
- **THEN** the second block lasts 120 seconds

#### Scenario: Reset after a quiet period
- **WHEN** an address that was blocked twice causes no block for 15 minutes and then reaches the limit
- **THEN** the block lasts 60 seconds

### Requirement: Client address behind a proxy
The server SHALL take the client IP address from the request header named in its configuration when one is configured, and from the socket address otherwise.

#### Scenario: Header configured
- **WHEN** the server is configured with header `CF-Connecting-IP` and a request carries `CF-Connecting-IP: 198.51.100.4`
- **THEN** rate limits for that connection are counted against `198.51.100.4`

#### Scenario: No header configured
- **WHEN** no header is configured and a request carries `X-Forwarded-For`
- **THEN** the server uses the socket address

### Requirement: Signal relay between paired peers
While two connections are paired, the server SHALL deliver each `signal {data}` from one of them to the other as `signal {data}`, with `data` unchanged and in the order sent. A `signal` from a client that is not paired SHALL be ignored. The server SHALL NOT let a client address any connection other than its paired peer.

#### Scenario: Relay
- **WHEN** a paired guest sends `signal` with `data` `{"type":"candidate","candidate":{"a":1}}`
- **THEN** the host receives `signal` with the same `data`

#### Scenario: Not paired
- **WHEN** a client that is not paired sends `signal`
- **THEN** no connection receives it

### Requirement: End of a pairing
A pairing SHALL end when either peer sends `leave` or disconnects. A `leave` from a client that is not paired SHALL be ignored. The other peer SHALL receive `peerLeft {reason}` with `left` or `disconnected`. After that the host SHALL be hosting its code again and the guest SHALL be neither hosting nor paired.

#### Scenario: Guest leaves
- **WHEN** a paired guest sends `leave`
- **THEN** the host receives `peerLeft` with reason `left` and its code accepts joins again

#### Scenario: Host connection drops
- **WHEN** the connection of a paired host closes
- **THEN** the guest receives `peerLeft` with reason `disconnected`

### Requirement: Liveness
The server SHALL reply `pong` to each `ping`. The server SHALL close a connection from which it received no message for 45 seconds.

#### Scenario: Ping
- **WHEN** a client sends `ping`
- **THEN** the server replies `pong`

#### Scenario: Dead connection
- **WHEN** a host sends nothing for 45 seconds
- **THEN** the server closes its connection and reserves its code as for any disconnect

### Requirement: Resource limits
The server SHALL close a connection that sends a message larger than 16 KiB. It SHALL close a connection whose queue of undelivered outgoing messages exceeds 64, discarding the queued messages. It SHALL refuse a new connection with HTTP status 429 when its client IP address, grouped as for the join rate limit by /64, already has 32 open connections. Closing a connection SHALL take a bounded time whatever the client does.

#### Scenario: Oversized message
- **WHEN** a client sends a 100 KiB message
- **THEN** the server closes that connection

#### Scenario: Client stalls during the close
- **WHEN** a client that is being closed sends the start of a message and then nothing, keeping its socket open
- **THEN** the server releases the connection and its place in the per-address count within 10 seconds

#### Scenario: Too many connections
- **WHEN** an address with 32 open connections requests another
- **THEN** the request is answered with status 429

#### Scenario: Slow reader
- **WHEN** a paired peer stops reading and its partner sends more than 64 signals
- **THEN** the server closes the connection of the peer that stopped reading

### Requirement: Origin check
The server SHALL accept a WebSocket request that carries no `Origin` header. When the header is present, the server SHALL accept the request only if the origin's host equals the request host or the origin is listed in the server configuration, and SHALL answer with status 403 otherwise.

#### Scenario: Native client
- **WHEN** a request to `/ws` carries no `Origin` header
- **THEN** the connection is accepted

#### Scenario: Same origin
- **WHEN** a request to `drop.example/ws` carries `Origin: https://drop.example`
- **THEN** the connection is accepted

#### Scenario: Foreign origin
- **WHEN** a request carries `Origin: https://other.example` and that origin is not configured
- **THEN** the request is answered with status 403
