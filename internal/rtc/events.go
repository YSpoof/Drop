package rtc

// The types Server, Code, JoinFailed, LinkState and SessionEnded are the events
// of a session. It hands them to its engine, whose OnEvent gets them in order.

// States of Server.
const (
	ServerConnected    = "connected"
	ServerDisconnected = "disconnected"
)

// Server reports that the signaling server was reached or lost.
type Server struct {
	State string
	// ClientVersion is the number of the newest native client release and
	// Version the build of the server. Both are set with ServerConnected.
	ClientVersion int
	Version       string
}

// Code reports the pairing code of a host, also when it replaces an earlier one.
type Code struct {
	Code string
}

// JoinFailed reports each refused join, also a repeated one. Reason is one of
// the signaling.Join constants. RetryAfter is in seconds and is set with
// signaling.JoinRateLimited.
type JoinFailed struct {
	Reason     string
	RetryAfter int
}

// States of LinkState.
const (
	// LinkConnecting means that the devices are paired and have no link yet.
	// With ReasonAway the guest is not paired and joins again by itself.
	LinkConnecting = "connecting"
	LinkConnected  = "connected"
	// LinkReconnecting means that an open link was lost. LinkConnecting follows
	// when the devices are paired.
	LinkReconnecting = "reconnecting"
	// LinkWaiting occurs only on a host: the attempt has ended, and the host
	// waits for the next join. After a failed attempt with the device whose link
	// was lost, LinkReconnecting comes instead, except with ReasonUpdateNeeded.
	LinkWaiting = "waiting"
)

// Values of LinkState.Reason.
const (
	// ReasonAway comes with LinkConnecting: the host is away for a moment.
	ReasonAway = "away"
	// ReasonUnreachable, ReasonUpdateNeeded and ReasonLeft come with
	// LinkWaiting and tell why the attempt ended.
	ReasonUnreachable  = "unreachable"
	ReasonUpdateNeeded = "updateNeeded"
	ReasonLeft         = "left"
)

// LinkState reports a change of the connection to the peer.
type LinkState struct {
	State string
	// DeviceID and PeerName describe the peer. Both are empty with ReasonAway,
	// and the name is empty at the start of a restored session.
	DeviceID string
	PeerName string
	// LAN is set when both devices have the same public address.
	LAN bool
	// Peer is set with LinkConnected: transfer.PeerReturned,
	// transfer.PeerRestarted or transfer.PeerNew.
	Peer string
	// Reason is set with LinkWaiting and may be set with LinkConnecting.
	Reason string
	// PeerVersion is the protocol version of the peer. It is set with
	// ReasonUpdateNeeded, and 0 when it is not known.
	PeerVersion int
}

// Outcomes of SessionEnded.
const (
	// OutcomeEnded means that the user of one side ended the session.
	OutcomeEnded = "ended"
	// OutcomeLost means that a guest could not restore a lost link, or that its
	// code became invalid after a pairing on which no link had opened yet.
	OutcomeLost = "lost"
	// OutcomeUnreachable means that the first link of a guest did not open.
	OutcomeUnreachable = "unreachable"
	// OutcomeUpdateNeeded means that the peer has another protocol version.
	OutcomeUpdateNeeded = "updateNeeded"
	// OutcomeReplaced means that a copy of this client took its place.
	OutcomeReplaced = "replaced"
	// OutcomeJoinFailed means that the first join of a guest was refused.
	OutcomeJoinFailed = "joinFailed"
	// OutcomeServerUnreachable means that the first contact with the signaling
	// server failed.
	OutcomeServerUnreachable = "serverUnreachable"
	// OutcomeServerUnsupported means that the signaling server has another
	// protocol version.
	OutcomeServerUnsupported = "serverUnsupported"
	// OutcomeNoCode means that the server had no free code for a new host.
	OutcomeNoCode = "noCode"
)

// SessionEnded is the last event of a session.
type SessionEnded struct {
	Outcome string
	// Reason and RetryAfter, in seconds, belong to OutcomeJoinFailed; see
	// JoinFailed. OutcomeLost has the reason invalid when the code no longer
	// leads to the host, and none at the time limit.
	Reason     string
	RetryAfter int
	// PeerVersion is the protocol version of the peer. It is set with
	// OutcomeUpdateNeeded, and 0 when it is not known.
	PeerVersion int
}
