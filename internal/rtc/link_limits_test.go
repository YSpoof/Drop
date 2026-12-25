package rtc

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"drop/internal/transfer"
)

var maxMessageSizeLine = regexp.MustCompile(`a=max-message-size:\d+\r\n`)

// withMessageLimit replaces the maximum message size in the SDP of one type.
func withMessageLimit(kind webrtc.SDPType, line string) func(webrtc.SDPType, string) string {
	return func(got webrtc.SDPType, sdp string) string {
		if got != kind {
			return sdp
		}
		return maxMessageSizeLine.ReplaceAllString(sdp, line)
	}
}

func TestPeerWithoutMessageLimit(t *testing.T) {
	guest, host := connectEdited(t, LinkConfig{}, LinkConfig{}, withMessageLimit(webrtc.SDPTypeAnswer, ""))
	// pion takes 65,535 for a peer that states nothing.
	if guest.FrameSize() != 65535 {
		t.Errorf("FrameSize = %d", guest.FrameSize())
	}
	if err := guest.SendFrame(testContext(t), testFrame(1, guest.FrameSize())); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, host.Frames()); len(got) != guest.FrameSize() {
		t.Errorf("frame of %d bytes arrived", len(got))
	}
}

// TestPeerWithTinyMessageLimit changes the offer to a limit that leaves no room
// for content. With it in the answer, the guest could not even send the messages
// that open its channels. The host needs 4 bytes to accept them.
func TestPeerWithTinyMessageLimit(t *testing.T) {
	_, host := connectEdited(t, LinkConfig{}, LinkConfig{},
		withMessageLimit(webrtc.SDPTypeOffer, "a=max-message-size:4\r\n"))
	if want := transfer.FrameHeaderSize + 1; host.FrameSize() != want {
		t.Errorf("FrameSize = %d, want %d", host.FrameSize(), want)
	}
	err := host.SendControl([]byte("hello"))
	if !errors.Is(err, ErrLost) {
		t.Errorf("SendControl = %v, want %v", err, ErrLost)
	}
	waitEnd(t, host, ErrLost, time.Second)
}

func TestOversizedMessageEndsLink(t *testing.T) {
	guest, host := connectEdited(t, LinkConfig{}, LinkConfig{},
		withMessageLimit(webrtc.SDPTypeAnswer, "a=max-message-size:1000000\r\n"))
	if guest.FrameSize() != transfer.MaxFrameSize {
		t.Errorf("FrameSize = %d", guest.FrameSize())
	}
	if err := guest.SendFrame(testContext(t), make([]byte, transfer.MaxFrameSize+1)); err != nil {
		t.Fatal(err)
	}
	waitEnd(t, host, ErrLost, 10*time.Second)
}

func TestPeerCandidateLimit(t *testing.T) {
	checkGoroutines(t)
	id := NewLinkID()
	fromGuest := newOutbox()
	host := newTestLink(t, LinkConfig{ID: id, Send: func(Negotiation) {}})
	newTestLink(t, LinkConfig{ID: id, Send: fromGuest.send, Guest: true})
	remoteCandidates := func() int {
		n := 0
		for _, s := range host.pc.GetStats() {
			if c, ok := s.(webrtc.ICECandidateStats); ok && c.Type == webrtc.StatsTypeRemoteCandidate {
				n++
			}
		}
		return n
	}

	for port := range maxPeerCandidates - 10 {
		deliver(t, testCandidate(id, port+1), host)
	}
	deliver(t, fromGuest.all()[0], host)
	for port := range maxPeerCandidates {
		deliver(t, testCandidate(id, port+1001), host)
	}
	// pion adds candidates in the background.
	for deadline := time.Now().Add(10 * time.Second); remoteCandidates() < maxPeerCandidates; {
		if time.Now().After(deadline) {
			t.Fatalf("%d candidates are used, want %d", remoteCandidates(), maxPeerCandidates)
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if n := remoteCandidates(); n != maxPeerCandidates {
		t.Errorf("%d candidates are used, want %d", n, maxPeerCandidates)
	}
}

func TestTooManyChannelsEndLink(t *testing.T) {
	guest, host := connect(t, LinkConfig{}, LinkConfig{})
	open := func() {
		t.Helper()
		if _, err := guest.pc.CreateDataChannel("extra", nil); err != nil {
			t.Fatal(err)
		}
	}
	for range maxUnexpectedChannels {
		open()
	}
	// Rejected channels leave nothing behind in pion.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		accepted, kept := uint32(0), 0
		for _, s := range host.pc.GetStats() {
			switch s := s.(type) {
			case webrtc.PeerConnectionStats:
				accepted = s.DataChannelsAccepted
			case webrtc.DataChannelStats:
				kept++
			}
		}
		if accepted == 2+maxUnexpectedChannels && kept == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pion accepted %d channels and keeps %d", accepted, kept)
		}
	}
	if err := host.Err(); err != nil {
		t.Fatalf("link ended after %d channels: %v", maxUnexpectedChannels, err)
	}
	open()
	waitEnd(t, host, ErrLost, 10*time.Second)
}

// TestCloseWhileChannelOpens closes a link while pion is opening a channel. pion
// then resets the channel on a connection that is gone, and fails.
func TestCloseWhileChannelOpens(t *testing.T) {
	guest, host := connect(t, LinkConfig{}, LinkConfig{})
	host.pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		host.end(ErrLost)
		for deadline := time.Now().Add(5 * time.Second); dc.ReadyState() != webrtc.DataChannelStateClosed; {
			if time.Now().After(deadline) {
				t.Error("pion does not close the channel")
				return
			}
			time.Sleep(100 * time.Microsecond)
		}
	})
	if _, err := guest.pc.CreateDataChannel("extra", nil); err != nil {
		t.Fatal(err)
	}
	waitEnd(t, host, ErrLost, 10*time.Second)
	closeInTime(t, host)
}

// TestUnreliableChannelsAreRejected uses a bare pion connection as the guest,
// which opens unsuitable channels with the right labels before the right ones.
func TestUnreliableChannelsAreRejected(t *testing.T) {
	checkGoroutines(t)
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := pc.GracefulClose(); err != nil {
			t.Error(err)
		}
	})
	unordered, limit := false, uint16(1000)
	for _, c := range []struct {
		label   string
		options *webrtc.DataChannelInit
	}{
		{controlLabel, &webrtc.DataChannelInit{Ordered: &unordered}},
		{controlLabel, &webrtc.DataChannelInit{MaxRetransmits: &limit}},
		{dataLabel, &webrtc.DataChannelInit{MaxPacketLifeTime: &limit}},
		{controlLabel, nil},
		{dataLabel, nil},
	} {
		if _, err := pc.CreateDataChannel(c.label, c.options); err != nil {
			t.Fatal(err)
		}
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered

	id := NewLinkID()
	fromHost := newOutbox()
	host := newTestLink(t, LinkConfig{ID: id, Send: fromHost.send})
	// This description holds the candidates too.
	deliver(t, Description{Link: id, Description: *pc.LocalDescription()}, host)
	if err := pc.SetRemoteDescription(fromHost.all()[0].(Description).Description); err != nil {
		t.Fatal(err)
	}
	waitOpen(t, host)
	for _, c := range []*channel{&host.ctrl, &host.data} {
		if !c.dc.Ordered() || c.dc.MaxRetransmits() != nil || c.dc.MaxPacketLifeTime() != nil {
			t.Errorf("host uses an unsuitable channel for %s", c.label)
		}
	}
	if err := host.SendFrame(context.Background(), []byte("frame")); err != nil {
		t.Error(err)
	}
}
