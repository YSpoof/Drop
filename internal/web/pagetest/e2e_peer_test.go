package pagetest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/transfer"
)

const (
	// liveTimeout limits each wait. The computer can be busy.
	liveTimeout = 2 * time.Minute
	// livePeerName is what the page shows of the Go peer.
	livePeerName = "Notebook da Bia"
	// livePublicAddress is what the page gets from stubAddressService, so both
	// clients count as devices of one network.
	livePublicAddress = "203.0.113.7"
)

// goPeer is the other device: a native engine with its download folder and one
// session.
type goPeer struct {
	t       *testing.T
	url     string
	id      string
	dir     string // the download folder
	engine  *transfer.Engine
	session *rtc.Session

	mu      sync.Mutex
	events  []peerEvent
	changed chan struct{} // closed at the next event
}

type peerEvent struct {
	at    time.Time
	event transfer.Event
}

// newGoPeer starts an engine without a session. A failed test logs its last
// events.
func newGoPeer(t *testing.T, site *liveSite) *goPeer {
	t.Helper()
	dir := t.TempDir()
	sink, err := transfer.NewFileSink(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	p := &goPeer{
		t: t, dir: dir, changed: make(chan struct{}),
		id:  fmt.Sprintf("%016x%016x", rand.Uint64(), rand.Uint64()),
		url: "ws" + strings.TrimPrefix(site.url, "http") + "/ws",
	}
	p.engine = transfer.NewEngine(transfer.Config{DeviceID: p.id, Sink: sink, OnEvent: p.record})
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("last events of the Go peer:\n%s", p.lastEvents(20))
		}
		if p.session != nil {
			p.session.End()
			p.waitDone()
		}
		p.engine.Close()
		if err := sink.Close(); err != nil {
			t.Error(err)
		}
	})
	return p
}

func (p *goPeer) record(e transfer.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, peerEvent{time.Now(), e})
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *goPeer) config() rtc.Config {
	return rtc.Config{URL: p.url, Engine: p.engine, Hello: func(context.Context) signaling.Hello {
		return signaling.Hello{
			Kind: signaling.KindCLI, Version: "1", DeviceID: p.id, Name: livePeerName, PublicIPv4: livePublicAddress,
		}
	}}
}

// host starts the session of a host and returns its code.
func (p *goPeer) host() (code string) {
	p.t.Helper()
	p.session = rtc.StartHost(p.config())
	return waitEvent(p, 0, "a code", func(rtc.Code) bool { return true }).Code
}

// join starts the session of a guest.
func (p *goPeer) join(code string) { p.session = rtc.StartGuest(p.config(), code) }

// mark returns the place of the next event, from which waitEvent can look.
func (p *goPeer) mark() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.events)
}

// waitEvent waits for the first matching event of type E from a mark on.
func waitEvent[E any](p *goPeer, from int, what string, match func(E) bool) E {
	p.t.Helper()
	limit := time.After(liveTimeout)
	for {
		p.mu.Lock()
		events, changed := p.events, p.changed
		p.mu.Unlock()
		for ; from < len(events); from++ {
			if e, ok := events[from].event.(E); ok && match(e) {
				return e
			}
		}
		select {
		case <-changed:
		case <-limit:
			p.t.Fatalf("the Go peer did not report %s within %v", what, liveTimeout)
		}
	}
}

// seen returns all events of type E so far.
func seen[E any](p *goPeer) (found []E) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, each := range p.events {
		if e, ok := each.event.(E); ok {
			found = append(found, e)
		}
	}
	return found
}

func (p *goPeer) waitLink(from int) rtc.LinkState {
	p.t.Helper()
	return waitEvent(p, from, "an open link", func(e rtc.LinkState) bool { return e.State == rtc.LinkConnected })
}

// waitOffer waits until the page offers a file with this name.
func (p *goPeer) waitOffer(name string) transfer.OfferReceived {
	p.t.Helper()
	return waitEvent(p, 0, "the offer of "+name, func(e transfer.OfferReceived) bool { return e.Name == name })
}

func (p *goPeer) waitReceived(id string, state transfer.State) transfer.ReceivedState {
	p.t.Helper()
	return waitEvent(p, 0, fmt.Sprintf("the received item %s as %s", id, state), func(e transfer.ReceivedState) bool {
		return e.ID == id && e.State == state
	})
}

func (p *goPeer) waitOwn(from int, id string, state transfer.State) {
	p.t.Helper()
	waitEvent(p, from, fmt.Sprintf("the own item %s as %s", id, state), func(e transfer.OwnState) bool {
		return e.ID == id && e.State == state
	})
}

// history returns the states of an own item from a mark on, with their reasons.
func (p *goPeer) history(from int, id string) (states []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, each := range p.events[from:] {
		if e, ok := each.event.(transfer.OwnState); ok && e.ID == id {
			states = append(states, strings.TrimSpace(string(e.State)+" "+e.Reason))
		}
	}
	return states
}

func (p *goPeer) wantHistory(from int, id string, want ...string) {
	p.t.Helper()
	if got := p.history(from, id); !slices.Equal(got, want) {
		p.t.Errorf("the Go peer had its item as %q, want %q", got, want)
	}
}

// addFolder offers a folder and returns its items by their names.
func (p *goPeer) addFolder(path string, names ...string) map[string]transfer.OwnItem {
	p.t.Helper()
	p.engine.AddFolder(path)
	items := map[string]transfer.OwnItem{}
	for _, name := range names {
		items[name] = waitEvent(p, 0, "the own item "+name, func(e transfer.OwnItem) bool { return e.Name == name })
	}
	return items
}

// waitMoved waits until some bytes of an item have been transferred.
func (p *goPeer) waitMoved(id string) {
	p.t.Helper()
	waitEvent(p, 0, "a progress of "+id, func(e transfer.Progress) bool { return e.ID == id && e.Bytes > 0 })
}

// waitEnded waits for the end of the session and checks why it ended.
func (p *goPeer) waitEnded(outcome string) {
	p.t.Helper()
	got := waitEvent(p, 0, "the end of the session", func(rtc.SessionEnded) bool { return true })
	if got.Outcome != outcome {
		p.t.Errorf("the session of the Go peer ended with %+v, want %s", got, outcome)
	}
	p.waitDone()
}

func (p *goPeer) waitDone() {
	p.t.Helper()
	select {
	case <-p.session.Done():
	case <-time.After(liveTimeout):
		p.t.Errorf("the session of the Go peer did not end within %v", liveTimeout)
	}
}

// add offers a file and returns its item.
func (p *goPeer) add(path string) transfer.OwnItem {
	p.t.Helper()
	addedID := p.engine.AddFile(path)
	return waitEvent(p, 0, "the own item of "+path, func(e transfer.OwnItem) bool { return e.AddedID == addedID })
}

// received returns where the finished item with this id lies.
func (p *goPeer) received(id string) string {
	p.t.Helper()
	return filepath.Join(p.dir, filepath.FromSlash(p.waitReceived(id, transfer.StateDone).SavedAs))
}

// lastEvents returns the last events for the message of a failed test, and of
// those of progress only the last one.
func (p *goPeer) lastEvents(count int) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	isProgress := func(e peerEvent) bool {
		_, ok := e.event.(transfer.Progress)
		return ok
	}
	events := slices.DeleteFunc(slices.Clone(p.events), isProgress)
	events = events[max(0, len(events)-count):]
	for _, e := range slices.Backward(p.events) {
		if isProgress(e) {
			events = append(events, e)
			break
		}
	}
	var lines strings.Builder
	for _, e := range events {
		fmt.Fprintf(&lines, "%s %T%+v\n", e.at.Format("05.000"), e.event, e.event)
	}
	return lines.String()
}

// writeLive writes files with random content below a new folder and returns it.
func writeLive(t *testing.T, sizes map[string]int64) (dir string) {
	t.Helper()
	dir = t.TempDir()
	for name, size := range sizes {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		file, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		var seed [32]byte
		copy(seed[:], name)
		_, err = io.Copy(file, io.LimitReader(rand.NewChaCha8(seed), size))
		if closed := file.Close(); err != nil || closed != nil {
			t.Fatal(err, closed)
		}
	}
	return dir
}

func hashOf(t *testing.T, content io.Reader) string {
	t.Helper()
	hash := sha256.New()
	if _, err := io.Copy(hash, content); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func hashOfFile(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	return hashOf(t, file)
}

// wantSame wants two files with the same content.
func wantSame(t *testing.T, got, want string) {
	t.Helper()
	if hashOfFile(t, got) != hashOfFile(t, want) {
		t.Errorf("%s has another content than %s", got, want)
	}
}
