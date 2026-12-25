package rtc

import (
	"testing"
	"time"

	"drop/internal/signaling"
	"drop/internal/transfer"
)

func TestSuspended(t *testing.T) {
	for _, tt := range []struct {
		name          string
		wall, running time.Duration
		want          bool
	}{
		{"on time", 5 * time.Second, 5 * time.Second, false},
		{"slow computer", 12 * time.Second, 12 * time.Second, false},
		{"stopped", 13 * time.Second, 13 * time.Second, true},
		{"slept for 8 seconds", 13 * time.Second, 5 * time.Second, false},
		{"slept for 12 seconds", 17 * time.Second, 5 * time.Second, false},
		{"slept for 13 seconds", 18 * time.Second, 5 * time.Second, true},
		{"clock set back", -time.Hour, 5 * time.Second, false},
	} {
		from := moment{time.Unix(1_800_000_000, 0), time.Minute}
		to := moment{from.wall.Add(tt.wall), from.running + tt.running}
		if got := suspended(from, to); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

// Requirement "Link after a suspension", scenario "Laptop wakes up".
func TestSessionLaptopWakesUp(t *testing.T) {
	for _, role := range []string{signaling.RoleHost, signaling.RoleGuest} {
		t.Run(role, func(t *testing.T) {
			srv := startServer(t)
			client, peer := startEnding(t, srv, role)
			startTransfer(t, peer, client)
			client.sleep(20 * time.Second)
			client.expectNothing()
			client.advance(countInterval)
			client.expect(peer.reconnecting(), peer.connecting(), peer.connected(transfer.PeerReturned))
			peer.expect(client.reconnecting(), client.connecting(), client.connected(transfer.PeerReturned))
			client.waitItem(func(e transfer.Event) bool {
				s, ok := e.(transfer.ReceivedState)
				return ok && s.State == transfer.StateDone && s.SavedAs == "big.bin"
			})

			client.advance(time.Minute) // The new link is not blamed.
			client.expectNothing()
			expectSent[signaling.Join](t, srv, "guest", 1)
		})
	}
}

// The process was stopped, for example with SIGSTOP. Its timer is late.
func TestSessionStoppedProcess(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	guest.stop(20 * time.Second)
	guest.advance(0)
	guest.expect(host.reconnecting(), host.connecting(), host.connected(transfer.PeerReturned))
	host.expect(guest.reconnecting(), guest.connecting(), guest.connected(transfer.PeerReturned))
	checkLink(t, host, guest)
}

// The peer still has the link after a short sleep.
func TestSessionShortSleep(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	for _, c := range []*testClient{host, guest} {
		c.sleep(8 * time.Second)
		c.advance(time.Minute)
	}
	checkLink(t, host, guest)
	host.expectNothing()
	guest.expectNothing()
}

// The connection to the server died during the sleep too, and nobody has closed
// it. The check begins at once.
func TestSessionSleepWithADeadServerConnection(t *testing.T) {
	srv := startServer(t)
	host, guest := startSession(t, srv)
	srv.freeze("guest")
	guest.sleep(20 * time.Second)
	guest.advance(countInterval)
	guest.expect(host.reconnecting(), host.connecting())
	guest.expire(aliveLimit)
	guest.expect(serverDown, serverUp, host.connected(transfer.PeerReturned))
	checkLink(t, host, guest)
}

// A link that is still opening fails, and the guest offers the next one.
func TestSessionSleepWhileALinkOpens(t *testing.T) {
	srv := startServer(t)
	host := srv.raw("host")
	host.send(signaling.Host{})
	guest := srv.client("guest")
	guest.join(rawNext[signaling.Code](host).Code)
	guest.expect(serverUp, guest.peer("host", LinkConnecting, ""))
	eventually(t, "link", func() (exists bool) {
		guest.do(func(s *Session) { exists = s.link != nil && s.link.lose != nil })
		return exists
	})
	guest.sleep(8 * time.Second)
	guest.advance(countInterval)
	guest.do(func(s *Session) {
		if s.link == nil || s.link.lose == nil {
			t.Error("the link failed after a short sleep")
		}
	})
	guest.sleep(20 * time.Second)
	guest.advance(countInterval)
	guest.linkFailed()
	guest.advance(linkRetryPause)
	eventually(t, "second offer", func() bool { return len(srv.descriptions("guest")) == 2 })
	guest.expectNothing()
	guest.expectRunning()
}

// Without a link, a host that waits for a guest has nothing to check.
func TestSessionNoTickWithoutALink(t *testing.T) {
	srv := startServer(t)
	host := srv.client("host")
	host.host()
	host.do(func(s *Session) {
		if s.tick.running() {
			t.Error("the timer runs")
		}
	})
}
