package signaling

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"math/big"
	"net/netip"
	"slices"
	"sync"
	"time"
)

const (
	// codeCount is the number of codes of CodeLength digits.
	codeCount = 10_000
	// codeTries random codes are tried before the hub scans for a free one.
	codeTries = 20
	// tokenBytes is the size of a token before hex encoding.
	tokenBytes = 16
	// maxReservations bounds the reserved codes of one client address.
	maxReservations = 4
)

// HubConfig configures a Hub.
type HubConfig struct {
	// Version is the build identifier sent in welcome.
	Version string
	// ClientVersion is the number of the newest native client release, sent in
	// welcome.
	ClientVersion int
	// ICEServers is sent in welcome. When it is empty, welcome holds one entry
	// with DefaultSTUNURL.
	ICEServers []ICEServer
	// Rand is the source of codes and tokens. Nil means crypto/rand.
	Rand io.Reader
}

// Hub pairs connections by code and relays signals between paired ones. It has
// no network code and no clock: the caller passes the current time. A Hub is
// safe for concurrent use and never blocks on a connection.
type Hub struct {
	welcome Welcome
	rand    io.Reader

	mu         sync.Mutex // guards the fields below and those of every Conn
	conns      map[netip.Prefix]int
	hosts      map[string]*Conn // by code, whether hosting or paired
	reserved   map[string]reservation
	reservedBy map[netip.Prefix][]string // the codes in reserved, oldest first
	limiter    Limiter
}

// reservation keeps a code for a host that disconnected.
type reservation struct {
	token   string
	expires time.Time
	key     netip.Prefix // of the host's address, as in reservedBy
}

type connState int

const (
	stateNew     connState = iota // no hello yet
	stateIdle                     // neither hosting nor paired
	stateHosting                  // holds a code that accepts joins
	statePaired                   // has a partner
	stateEnded                    // the outgoing queue is closed
)

// Conn is one connection of a Hub.
type Conn struct {
	addr netip.Addr
	out  chan []byte

	// The hub's mutex guards the fields below.
	state        connState
	disconnected bool // no longer counts for its address
	hello        Hello
	code         string // set while hosting, and while paired as the host
	token        string // proves ownership of code
	partner      *Conn  // set while paired
	guestToken   string // set while paired as the guest; proves being it
}

// NewHub returns a Hub with no connections.
func NewHub(cfg HubConfig) *Hub {
	if len(cfg.ICEServers) == 0 {
		cfg.ICEServers = []ICEServer{{URLs: []string{DefaultSTUNURL}}}
	}
	if cfg.Rand == nil {
		cfg.Rand = rand.Reader
	}
	return &Hub{
		welcome: Welcome{
			Version:       cfg.Version,
			ClientVersion: cfg.ClientVersion,
			ICEServers:    cfg.ICEServers,
		},
		rand:       cfg.Rand,
		conns:      map[netip.Prefix]int{},
		hosts:      map[string]*Conn{},
		reserved:   map[string]reservation{},
		reservedBy: map[netip.Prefix][]string{},
	}
}

// Outgoing yields encoded messages for the connection's writer. The hub closes
// the channel when it ends the connection; the writer sends what is queued and
// then closes the socket.
func (c *Conn) Outgoing() <-chan []byte {
	return c.out
}

// Connect registers a new connection of a client address. It returns false when
// the address already has MaxConnsPerAddr open connections. The connection
// counts for its address until Disconnect, even if the hub ends it earlier.
func (h *Hub) Connect(addr netip.Addr) (c *Conn, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := limiterKey(addr)
	if h.conns[key] >= MaxConnsPerAddr {
		return nil, false
	}
	h.conns[key]++
	return &Conn{addr: addr, out: make(chan []byte, SendQueueLength)}, true
}

// Disconnect removes a connection. It is idempotent.
func (h *Hub) Disconnect(c *Conn, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.end(c, now)
	if c.disconnected {
		return
	}
	c.disconnected = true
	key := limiterKey(c.addr)
	h.conns[key]--
	if h.conns[key] == 0 {
		delete(h.conns, key)
	}
}

// Sweep removes expired reservations and idle limiter entries.
func (h *Hub) Sweep(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for code := range h.reserved {
		if !h.isReserved(code, now) {
			h.unreserve(code)
		}
	}
	h.limiter.Sweep(now)
}

// Handle processes one received message. m is nil when the frame could not be
// decoded.
func (h *Hub) Handle(c *Conn, m Message, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch c.state {
	case stateEnded:
		return
	case stateNew:
		h.handleFirst(c, m, now)
		return
	}
	switch m := m.(type) {
	case Ping:
		h.send(c, Pong{}, now)
	case Host:
		h.handleHost(c, m, now)
	case Unhost:
		h.handleUnhost(c)
	case Join:
		h.handleJoin(c, m, now)
	case Signal:
		if c.state == statePaired {
			h.send(c.partner, m, now)
		}
	case Leave:
		if c.state == statePaired {
			partner := unpair(c)
			h.send(partner, PeerLeft{Reason: PeerLeftByLeave}, now)
		}
	}
}

func (h *Hub) handleFirst(c *Conn, m Message, now time.Time) {
	if hello, ok := m.(Hello); ok {
		if hello, err := hello.Normalize(); err == nil {
			c.hello = hello
			c.state = stateIdle
			h.send(c, h.welcome, now)
			return
		}
	}
	h.send(c, Unsupported{V: ProtocolVersion}, now)
	h.end(c, now)
}

func (h *Hub) handleHost(c *Conn, m Host, now time.Time) {
	if c.state == stateIdle {
		code, token := m.Code, m.Token
		if !h.reclaim(code, token, now) {
			var ok bool
			if code, ok = h.drawCode(now); !ok {
				h.send(c, HostFailed{Reason: HostUnavailable}, now)
				return
			}
			token = h.newToken()
		}
		h.unreserve(code) // reclaimed, or expired and drawn again
		h.hosts[code] = c
		c.code, c.token = code, token
		c.state = stateHosting
	}
	// A guest holds no code and gets no answer.
	if c.code != "" {
		h.send(c, Code{Code: c.code, Token: c.token}, now)
	}
}

func (h *Hub) handleUnhost(c *Conn) {
	if c.state != stateHosting {
		return
	}
	h.release(c)
	c.state = stateIdle
}

func (h *Hub) handleJoin(c *Conn, m Join, now time.Time) {
	if c.state != stateIdle {
		h.send(c, JoinFailed{Reason: JoinState}, now)
		return
	}
	if wait, blocked := h.limiter.Blocked(c.addr, now); blocked {
		seconds := int((wait + time.Second - 1) / time.Second)
		h.send(c, JoinFailed{Reason: JoinRateLimited, RetryAfter: seconds}, now)
		return
	}
	host := h.hosts[m.Code]
	if host != nil && host.state == statePaired && sameToken(m.Token, host.partner.guestToken) {
		// The guest is back before the server noticed that its old connection
		// is dead. Telling the host can end the host too, if its queue is full.
		h.replace(host.partner, now)
		host = h.hosts[m.Code]
	}
	switch {
	case host == nil && h.isReserved(m.Code, now):
		h.send(c, JoinFailed{Reason: JoinAway}, now)
	case host == nil:
		h.limiter.Fail(c.addr, now)
		h.send(c, JoinFailed{Reason: JoinInvalid}, now)
	case host.state == statePaired:
		h.send(c, JoinFailed{Reason: JoinBusy}, now)
	default:
		h.pair(host, c, now)
	}
}

// pair pairs a hosting connection with an idle one and tells both.
func (h *Hub) pair(host, guest *Conn, now time.Time) {
	lan := host.hello.PublicIPv4 != "" && host.hello.PublicIPv4 == guest.hello.PublicIPv4
	token := h.newToken()
	toGuest := Paired{Role: RoleGuest, Peer: host.peer(), LAN: lan, Token: token}
	// The guest is told before the pairing exists, so that the host hears
	// nothing of a guest whose full queue ends it here.
	if !h.send(guest, toGuest, now) {
		return
	}
	host.partner, guest.partner = guest, host
	host.state, guest.state = statePaired, statePaired
	guest.guestToken = token
	h.send(host, Paired{Role: RoleHost, Peer: guest.peer(), LAN: lan}, now)
}

// unpair ends the pairing of c and returns its former partner.
func unpair(c *Conn) *Conn {
	partner := c.partner
	for _, side := range []*Conn{c, partner} {
		side.partner = nil
		side.guestToken = ""
		side.state = stateIdle
		if side.code != "" {
			side.state = stateHosting
		}
	}
	return partner
}

// end closes the outgoing queue of c, reserves the code it holds and tells its
// partner. It does nothing when c has already ended.
func (h *Hub) end(c *Conn, now time.Time) {
	if c.state == stateEnded {
		return
	}
	var partner *Conn
	if c.state == statePaired {
		partner = unpair(c)
	}
	c.state = stateEnded
	close(c.out)
	if c.code != "" {
		h.reserve(c, now)
		h.release(c)
	}
	if partner != nil {
		h.send(partner, PeerLeft{Reason: PeerLeftByDisconnect}, now)
	}
}

// replace ends c because another connection took its place, and tells it so
// unless its queue is full.
func (h *Hub) replace(c *Conn, now time.Time) {
	// Nothing queued matters any more, and replaced must not wait behind it.
	discard(c)
	h.send(c, Replaced{}, now)
	h.end(c, now)
}

// send queues a message for c. When the queue is full it discards the queue,
// ends c and returns false.
func (h *Hub) send(c *Conn, m Message, now time.Time) bool {
	data, err := Encode(m)
	if err != nil {
		// Only the data of a signal can fail to encode, and Decode has
		// already checked it. Drop the message like any invalid one.
		return true
	}
	select {
	case c.out <- data:
		return true
	default:
	}
	// The peer does not read. Without the queued messages the writer closes
	// the socket sooner, and the memory is free.
	discard(c)
	h.end(c, now)
	return false
}

// discard empties the queue of c. Only the hub sends, under its mutex, so the
// queue cannot grow meanwhile.
func discard(c *Conn) {
	for len(c.out) > 0 {
		select {
		case <-c.out:
		default: // the writer took the last one
		}
	}
}

// reclaim reports whether token proves ownership of code, which is then free
// for the caller to take. A live connection that still holds the code is ended:
// its host is back before the server noticed that the connection is dead.
func (h *Hub) reclaim(code, token string, now time.Time) bool {
	if old := h.hosts[code]; old != nil && sameToken(token, old.token) {
		// Without its code, the old connection leaves no reservation.
		h.release(old)
		h.replace(old, now)
		return true
	}
	return h.isReserved(code, now) && sameToken(token, h.reserved[code].token)
}

// release takes the code away from its holder.
func (h *Hub) release(c *Conn) {
	delete(h.hosts, c.code)
	c.code, c.token = "", ""
}

// reserve keeps the code of c for its return. The oldest reservation of the
// same address makes room when there are too many.
func (h *Hub) reserve(c *Conn, now time.Time) {
	key := limiterKey(c.addr)
	if codes := h.reservedBy[key]; len(codes) >= maxReservations {
		h.unreserve(codes[0])
	}
	h.reserved[c.code] = reservation{token: c.token, expires: now.Add(ReservationTime), key: key}
	h.reservedBy[key] = append(h.reservedBy[key], c.code)
}

// unreserve removes the reservation of a code, if there is one.
func (h *Hub) unreserve(code string) {
	r, ok := h.reserved[code]
	if !ok {
		return
	}
	delete(h.reserved, code)
	codes := h.reservedBy[r.key]
	if len(codes) == 1 {
		delete(h.reservedBy, r.key)
		return
	}
	i := slices.Index(codes, code)
	h.reservedBy[r.key] = slices.Delete(codes, i, i+1)
}

func (h *Hub) isReserved(code string, now time.Time) bool {
	r, ok := h.reserved[code]
	return ok && now.Before(r.expires)
}

// drawCode returns a random code that is neither held nor reserved. It returns
// false when there is none.
func (h *Hub) drawCode(now time.Time) (code string, ok bool) {
	free := func(n int) bool {
		code = fmt.Sprintf("%0*d", CodeLength, n)
		return h.hosts[code] == nil && !h.isReserved(code, now)
	}
	for range codeTries {
		if free(h.randomCode()) {
			return code, true
		}
	}
	first := h.randomCode()
	for i := range codeCount {
		if free((first + i) % codeCount) {
			return code, true
		}
	}
	return "", false
}

func (h *Hub) randomCode() int {
	n, err := rand.Int(h.rand, big.NewInt(codeCount))
	if err != nil {
		panic(fmt.Sprintf("signaling: random source failed: %v", err))
	}
	return int(n.Int64())
}

func (h *Hub) newToken() string {
	token := make([]byte, tokenBytes)
	if _, err := io.ReadFull(h.rand, token); err != nil {
		panic(fmt.Sprintf("signaling: random source failed: %v", err))
	}
	return hex.EncodeToString(token)
}

func sameToken(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// peer describes c to the other side of a pairing.
func (c *Conn) peer() Peer {
	return Peer{DeviceID: c.hello.DeviceID, Name: c.hello.Name}
}
