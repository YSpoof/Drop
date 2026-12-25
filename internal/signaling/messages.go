// Package signaling pairs two Drop clients by a short code and relays their
// WebRTC negotiation.
package signaling

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"
)

// Protocol limits and timings, shared by the server and the Go clients.
const (
	// ProtocolVersion is the signaling protocol version sent in hello.
	ProtocolVersion = 2
	// CodeLength is the number of decimal digits of a pairing code.
	CodeLength = 4
	// MaxMessageSize is the largest message a peer may send, in bytes.
	MaxMessageSize = 64 << 10
	// HelloTimeout is how long a new connection may take to send hello.
	HelloTimeout = 10 * time.Second
	// IdleTimeout closes a connection that sends nothing for this long.
	IdleTimeout = 45 * time.Second
	// PingInterval is how often a client sends ping.
	PingInterval = 15 * time.Second
	// SendQueueLength bounds the undelivered messages of one connection.
	SendQueueLength = 64
	// MaxConnsPerAddr bounds the open connections of one client address.
	MaxConnsPerAddr = 32
	// ReservationTime is how long a code stays reserved after its host
	// disconnects.
	ReservationTime = 10 * time.Minute
	// DefaultSTUNURL is the ICE server used when none is configured.
	DefaultSTUNURL = "stun:stun.l.google.com:19302"
)

// Client kinds of Hello.Kind.
const (
	KindWeb     = "web"
	KindCLI     = "cli"
	KindDesktop = "desktop"
)

// Reasons of HostFailed.
const HostUnavailable = "unavailable"

// Reasons of JoinFailed.
const (
	JoinInvalid     = "invalid"
	JoinAway        = "away"
	JoinBusy        = "busy"
	JoinState       = "state"
	JoinRateLimited = "rateLimited"
)

// Roles of Paired.
const (
	RoleHost  = "host"
	RoleGuest = "guest"
)

// Reasons of PeerLeft.
const (
	PeerLeftByLeave      = "left"
	PeerLeftByDisconnect = "disconnected"
)

// Errors of Decode. Receivers ignore a message that fails with either.
var (
	// ErrInvalidMessage means the data is not a JSON object whose fields have
	// the expected JSON types.
	ErrInvalidMessage = errors.New("signaling: invalid message")
	// ErrUnknownType means the type field names no known message.
	ErrUnknownType = errors.New("signaling: unknown message type")
)

// Message is one signaling message. The implementations are the message types
// of this package; receivers tell them apart with a type switch.
type Message interface {
	messageType() string
}

// Hello is the first message of a client.
type Hello struct {
	V          int    `json:"v"`
	Kind       string `json:"kind"`
	Version    string `json:"version"`
	DeviceID   string `json:"deviceId"`
	Name       string `json:"name"`
	PublicIPv4 string `json:"publicIpv4,omitzero"`
}

// Welcome accepts a Hello.
type Welcome struct {
	// Version is the server build identifier.
	Version string `json:"version"`
	// ClientVersion is the number of the newest native client release. A
	// native client with a lower number shows an update notice.
	ClientVersion int         `json:"clientVersion"`
	ICEServers    []ICEServer `json:"iceServers"`
}

// ICEServer is one STUN or TURN server of Welcome.
type ICEServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitzero"`
	Credential string   `json:"credential,omitzero"`
}

// Unsupported rejects a first message; V is the version the server speaks.
type Unsupported struct {
	V int `json:"v"`
}

// Host asks for a pairing code. Code and Token reclaim a reserved code.
type Host struct {
	Code  string `json:"code,omitzero"`
	Token string `json:"token,omitzero"`
}

// Code gives a host its pairing code and the token that proves ownership.
type Code struct {
	Code  string `json:"code"`
	Token string `json:"token"`
}

// HostFailed rejects a Host.
type HostFailed struct {
	Reason string `json:"reason"`
}

// Unhost gives up the code of a host that is not paired.
type Unhost struct{}

// Join asks to pair with the host of a code. Token, from an earlier Paired,
// lets a returning guest replace its own stale connection.
type Join struct {
	Code  string `json:"code"`
	Token string `json:"token,omitzero"`
}

// JoinFailed rejects a Join. RetryAfter is in seconds and is set only with
// JoinRateLimited.
type JoinFailed struct {
	Reason     string `json:"reason"`
	RetryAfter int    `json:"retryAfter,omitzero"`
}

// Paired tells both sides that they are paired. Token is set only for the
// guest; see Join.
type Paired struct {
	Role  string `json:"role"`
	Peer  Peer   `json:"peer"`
	LAN   bool   `json:"lan"`
	Token string `json:"token,omitzero"`
}

// Peer describes the other side of a pairing.
type Peer struct {
	DeviceID string `json:"deviceId"`
	Name     string `json:"name"`
}

// Signal carries WebRTC negotiation data between paired peers. Data is raw
// JSON that Decode and Encode preserve byte for byte.
type Signal struct {
	Data jsontext.Value `json:"data"`
}

// Leave ends a pairing.
type Leave struct{}

// PeerLeft tells a peer that the pairing ended.
type PeerLeft struct {
	Reason string `json:"reason"`
}

// Replaced is the last message to a connection whose place another connection
// of the same client took (host takeover or guest return). The client must not
// reconnect automatically.
type Replaced struct{}

// Ping keeps a connection alive.
type Ping struct{}

// Pong answers Ping.
type Pong struct{}

func (Hello) messageType() string       { return "hello" }
func (Welcome) messageType() string     { return "welcome" }
func (Unsupported) messageType() string { return "unsupported" }
func (Host) messageType() string        { return "host" }
func (Unhost) messageType() string      { return "unhost" }
func (Code) messageType() string        { return "code" }
func (HostFailed) messageType() string  { return "hostFailed" }
func (Join) messageType() string        { return "join" }
func (JoinFailed) messageType() string  { return "joinFailed" }
func (Paired) messageType() string      { return "paired" }
func (Signal) messageType() string      { return "signal" }
func (Leave) messageType() string       { return "leave" }
func (PeerLeft) messageType() string    { return "peerLeft" }
func (Replaced) messageType() string    { return "replaced" }
func (Ping) messageType() string        { return "ping" }
func (Pong) messageType() string        { return "pong" }

// Encode returns the wire form of a message, with the type field first.
func Encode(m Message) ([]byte, error) {
	out := []byte(`{"type":"` + m.messageType() + `"`)

	// Marshaling would reformat the raw data of a signal, so it is appended
	// as it is.
	if s, ok := m.(Signal); ok {
		data := s.Data
		if len(data) == 0 {
			data = jsontext.Value("null")
		} else if !data.IsValid() {
			return nil, fmt.Errorf("signaling: encode signal: data is not valid JSON")
		}
		out = append(out, `,"data":`...)
		out = append(out, data...)
		return append(out, '}'), nil
	}

	body, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("signaling: encode %s: %w", m.messageType(), err)
	}
	if len(body) > len("{}") {
		out = append(out, ',')
	}
	return append(out, body[1:]...), nil
}

// Decode parses one message. It ignores unknown fields and leaves absent fields
// at their zero values. It fails with ErrInvalidMessage or ErrUnknownType.
func Decode(data []byte) (Message, error) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	switch head.Type {
	case "hello":
		return decodeAs[Hello](data)
	case "welcome":
		return decodeAs[Welcome](data)
	case "unsupported":
		return decodeAs[Unsupported](data)
	case "host":
		return decodeAs[Host](data)
	case "unhost":
		return decodeAs[Unhost](data)
	case "code":
		return decodeAs[Code](data)
	case "hostFailed":
		return decodeAs[HostFailed](data)
	case "join":
		return decodeAs[Join](data)
	case "joinFailed":
		return decodeAs[JoinFailed](data)
	case "paired":
		return decodeAs[Paired](data)
	case "signal":
		return decodeAs[Signal](data)
	case "leave":
		return decodeAs[Leave](data)
	case "peerLeft":
		return decodeAs[PeerLeft](data)
	case "replaced":
		return decodeAs[Replaced](data)
	case "ping":
		return decodeAs[Ping](data)
	case "pong":
		return decodeAs[Pong](data)
	default:
		return nil, ErrUnknownType
	}
}

func decodeAs[T Message](data []byte) (Message, error) {
	var m T
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	return m, nil
}
