package signaling

import (
	"encoding/json/jsontext"
	"math/rand/v2"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// raceBoard holds the credentials that the workers of TestHubConcurrency learn,
// so that they join and take over each other's codes.
type raceBoard struct {
	mu     sync.Mutex
	hosts  []Host
	guests []Join
}

const boardSize = 16 // small, so that most credentials are still current

func (b *raceBoard) learn(m Message, joined string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch m := m.(type) {
	case Code:
		b.hosts = append(b.hosts, Host(m))
		b.hosts = b.hosts[max(0, len(b.hosts)-boardSize):]
	case Paired:
		if m.Role == RoleGuest {
			b.guests = append(b.guests, Join{Code: joined, Token: m.Token})
			b.guests = b.guests[max(0, len(b.guests)-boardSize):]
		}
	}
}

func (b *raceBoard) pick(rng *rand.Rand) (host Host, guest Join) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.hosts) > 0 {
		host = b.hosts[rng.IntN(len(b.hosts))]
	}
	if len(b.guests) > 0 {
		guest = b.guests[rng.IntN(len(b.guests))]
	}
	return host, guest
}

func TestHubConcurrency(t *testing.T) {
	const workers, steps = 32, 1500
	const disconnect = 10 // the action
	var (
		hub     = NewHub(HubConfig{})
		board   raceBoard
		clock   atomic.Int64 // milliseconds; moves on with every step
		paired  atomic.Int64
		relayed atomic.Int64
		ended   atomic.Int64 // connections that the hub ended by itself
		conns   [workers]*Conn
		wg      sync.WaitGroup
	)
	now := func() time.Time {
		return start.Add(time.Duration(clock.Add(100)) * time.Millisecond)
	}
	for w := range workers {
		wg.Go(func() {
			rng := rand.New(rand.NewPCG(1, uint64(w)))
			addr := netip.AddrFrom4([4]byte{198, 51, 100, byte(w / 4)})
			var c *Conn
			var joined string // code of the last join
			for range steps {
				if c == nil {
					var ok bool
					if c, ok = hub.Connect(addr); !ok {
						t.Error("Connect refused below the limit")
						return
					}
					hub.Handle(c, validHello(), now())
				}
				host, guest := board.pick(rng)
				action := rng.IntN(16)
				switch action {
				case 0, 1, 2:
					hub.Handle(c, Host{}, now())
				case 3:
					hub.Handle(c, host, now()) // reclaim or takeover
				case 4, 5, 6:
					joined = host.Code
					hub.Handle(c, Join{Code: joined}, now())
				case 7:
					joined = guest.Code
					hub.Handle(c, guest, now()) // guest return
				case 8:
					hub.Handle(c, Unhost{}, now())
				case 9:
					hub.Handle(c, Leave{}, now())
				case disconnect:
					hub.Disconnect(c, now())
				case 11:
					hub.Sweep(now())
				default:
					hub.Handle(c, Signal{Data: jsontext.Value(`1`)}, now())
				}
				messages, isEnded := drain(t, c)
				for _, m := range messages {
					board.learn(m, joined)
					switch m.(type) {
					case Paired:
						paired.Add(1)
					case Signal:
						relayed.Add(1)
					}
				}
				if isEnded {
					if action != disconnect {
						ended.Add(1)
					}
					hub.Disconnect(c, now())
					c = nil
				}
			}
			conns[w] = c
		})
	}
	wg.Wait()
	if paired.Load() == 0 || relayed.Load() == 0 || ended.Load() == 0 {
		t.Errorf("%d paired and %d signal messages, %d replaced connections, want some of each",
			paired.Load(), relayed.Load(), ended.Load())
	}
	t.Logf("%d paired, %d signal, %d replaced", paired.Load(), relayed.Load(), ended.Load())

	held := map[string]bool{}
	for _, c := range conns {
		if c == nil {
			continue
		}
		if c.partner != nil && (c.partner.partner != c || c.partner.state != statePaired) {
			t.Error("pairing is not mutual")
		}
		if c.code == "" || c.state == stateEnded {
			continue
		}
		if held[c.code] {
			t.Errorf("code %s is held twice", c.code)
		}
		held[c.code] = true
		if hub.hosts[c.code] != c {
			t.Errorf("code %s is not registered for its holder", c.code)
		}
		if hub.isReserved(c.code, now()) {
			t.Errorf("code %s is held and reserved", c.code)
		}
	}
	if len(hub.hosts) != len(held) {
		t.Errorf("hub knows %d codes, connections hold %d", len(hub.hosts), len(held))
	}

	for _, c := range conns {
		if c != nil {
			hub.Disconnect(c, now())
		}
	}
	if len(hub.conns) != 0 || len(hub.hosts) != 0 {
		t.Errorf("after disconnecting all: %d addresses, %d codes, want none", len(hub.conns), len(hub.hosts))
	}
}
