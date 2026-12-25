package rtc

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/logging"
	"github.com/pion/transport/v5/vnet"
	"github.com/pion/webrtc/v4"

	"drop/internal/transfer"
)

// cable is a virtual network between two links that can be cut.
type cable struct {
	cut         atomic.Bool
	guest, host *vnet.Net
}

func newCable(t *testing.T) *cable {
	t.Helper()
	router, err := vnet.NewRouter(&vnet.RouterConfig{
		CIDR:          "192.0.2.0/24",
		LoggerFactory: logging.NewDefaultLoggerFactory(),
	})
	if err != nil {
		t.Fatal(err)
	}
	c := &cable{}
	router.AddChunkFilter(func(vnet.Chunk) bool { return !c.cut.Load() })
	for i, side := range []**vnet.Net{&c.guest, &c.host} {
		*side, err = vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{fmt.Sprintf("192.0.2.%d", i+1)}})
		if err != nil {
			t.Fatal(err)
		}
		if err := router.AddNet(*side); err != nil {
			t.Fatal(err)
		}
	}
	if err := router.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := router.Stop(); err != nil {
			t.Error(err)
		}
	})
	return c
}

// connectOver opens two links on the virtual network. A side without traffic is
// disconnected after 500 ms, and failed after another failAfter.
func (c *cable) connectOver(t *testing.T, limit, failAfter time.Duration) (guest, host *Link) {
	t.Helper()
	config := func(network *vnet.Net) LinkConfig {
		return LinkConfig{DisconnectLimit: limit, tune: func(s *webrtc.SettingEngine) {
			s.SetNet(network)
			s.SetIncludeLoopbackCandidate(false)
			s.SetICETimeouts(500*time.Millisecond, failAfter, 100*time.Millisecond)
		}}
	}
	return connect(t, config(c.guest), config(c.host))
}

func waitState(t *testing.T, l *Link, want webrtc.PeerConnectionState) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for l.pc.ConnectionState() != want {
		if time.Now().After(deadline) {
			t.Fatalf("connection is %v, want %v", l.pc.ConnectionState(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestShortCutIsSurvived(t *testing.T) {
	const size = 16 << 20
	checkGoroutines(t)
	c := newCable(t)
	guest, host := c.connectOver(t, 5*time.Second, time.Minute)
	ctx := testContext(t)

	frame := testFrame(1, transfer.MaxFrameSize)
	want := sha256.New()
	for range size / len(frame) {
		want.Write(frame)
	}
	var sender sync.WaitGroup
	defer sender.Wait()
	sender.Go(func() {
		for range size / len(frame) {
			if err := guest.SendFrame(ctx, frame); err != nil {
				t.Error(err)
				return
			}
		}
	})
	// The cut comes while the transfer runs: the host has not read anything, so
	// most of the content is still to be sent.
	c.cut.Store(true)
	waitState(t, guest, webrtc.PeerConnectionStateDisconnected)
	waitState(t, host, webrtc.PeerConnectionStateDisconnected)
	time.Sleep(time.Second)
	c.cut.Store(false)

	got, err := receiveBytes(ctx, host, size)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Sum(nil), want.Sum(nil)) {
		t.Error("content differs after the cut")
	}
	waitState(t, guest, webrtc.PeerConnectionStateConnected)
	waitState(t, host, webrtc.PeerConnectionStateConnected)
	// The time spent in the earlier cut does not count anymore.
	time.Sleep(5 * time.Second)
	if guest.Err() != nil || host.Err() != nil {
		t.Errorf("links ended after a short cut: %v, %v", guest.Err(), host.Err())
	}
}

func TestLongCutEndsBothSides(t *testing.T) {
	tests := []struct {
		name             string
		limit, failAfter time.Duration
		state            webrtc.PeerConnectionState
	}{
		{"disconnected", time.Second, time.Minute, webrtc.PeerConnectionStateDisconnected},
		{"failed", time.Minute, time.Second, webrtc.PeerConnectionStateFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkGoroutines(t)
			c := newCable(t)
			guest, host := c.connectOver(t, tt.limit, tt.failAfter)
			c.cut.Store(true)
			start := time.Now()
			waitEnd(t, guest, ErrLost, 10*time.Second)
			waitEnd(t, host, ErrLost, 10*time.Second)
			if d := time.Since(start); d < time.Second {
				t.Errorf("links ended after %v", d)
			}
			for _, l := range []*Link{guest, host} {
				if !strings.Contains(l.Err().Error(), tt.state.String()) {
					t.Errorf("link ended with %q, want the state %v", l.Err(), tt.state)
				}
			}
		})
	}
}
