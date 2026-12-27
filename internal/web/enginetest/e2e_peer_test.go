package enginetest_test

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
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
	"drop/internal/web/enginetest"
)

const (
	// endToEndTimeout limits each wait. A busy computer needs a minute for some
	// of the transfers.
	endToEndTimeout = 4 * time.Minute
	goDevice        = "60606060606060606060606060606060"
	// publicAddress is what serveAddress answers, so both clients count as
	// devices of one network.
	publicAddress = "203.0.113.7"
)

// goPeer is a native client: an engine with its download folder and one session.
type goPeer struct {
	t      *testing.T
	url    string
	dir    string // the download folder
	engine *transfer.Engine
	close  func() // ends the session and the engine, once

	session *rtc.Session

	mu      sync.Mutex
	events  []peerEvent
	changed chan struct{} // closed at the next event
}

type peerEvent struct {
	at    time.Time
	event transfer.Event
}

// newGoPeer starts an engine without a session. A second one with the same
// folder, after close of the first, is the same device after a restart.
func newGoPeer(t *testing.T, server *enginetest.Server, dir string) *goPeer {
	t.Helper()
	sink, err := transfer.NewFileSink(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	p := &goPeer{
		t: t, dir: dir, changed: make(chan struct{}),
		url: "ws" + strings.TrimPrefix(server.URL, "http") + "/ws",
	}
	p.engine = transfer.NewEngine(transfer.Config{DeviceID: goDevice, Sink: sink, OnEvent: p.record})
	p.close = sync.OnceFunc(func() {
		if p.session != nil {
			p.session.End()
			p.waitDone()
		}
		p.engine.Close()
		if err := sink.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(p.close)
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
			Kind: signaling.KindCLI, Version: "1", DeviceID: goDevice, Name: "Go", PublicIPv4: publicAddress,
		}
	}}
}

// host starts the session of a host and returns its code.
func (p *goPeer) host() (code string) {
	p.t.Helper()
	p.session = rtc.StartHost(p.config())
	event, _ := waitEvent(p, "a code", func(rtc.Code) bool { return true })
	return event.Code
}

// join starts the session of a guest.
func (p *goPeer) join(code string) {
	p.session = rtc.StartGuest(p.config(), code)
}

// waitEvent waits for the first event of type E that matches, which may have
// come before, and returns it with its time.
func waitEvent[E any](p *goPeer, what string, match func(E) bool) (E, time.Time) {
	p.t.Helper()
	limit := time.After(endToEndTimeout)
	for checked := 0; ; {
		p.mu.Lock()
		events, changed := p.events, p.changed
		p.mu.Unlock()
		for ; checked < len(events); checked++ {
			if e, ok := events[checked].event.(E); ok && match(e) {
				return e, events[checked].at
			}
		}
		select {
		case <-changed:
		case <-limit:
			p.t.Fatalf("the Go peer did not report %s within %v", what, endToEndTimeout)
		}
	}
}

// count returns how many events there are, as a moment for waitEventFrom and ownHistory.
func (p *goPeer) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.events)
}

// waitEventFrom is waitEvent for the events from a moment on.
func waitEventFrom[E any](p *goPeer, from int, what string, match func(E) bool) E {
	p.t.Helper()
	limit := time.After(endToEndTimeout)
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
			p.t.Fatalf("the Go peer did not report %s within %v", what, endToEndTimeout)
		}
	}
}

// ownHistory returns the states of an own item from a moment on, with "removed"
// when it left the list.
func (p *goPeer) ownHistory(id string, from int) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var states []string
	for _, e := range p.events[from:] {
		switch e := e.event.(type) {
		case transfer.OwnState:
			if e.ID == id {
				states = append(states, strings.TrimSpace(string(e.State)+" "+e.Reason))
			}
		case transfer.OwnItemRemoved:
			if e.ID == id {
				states = append(states, "removed")
			}
		}
	}
	return states
}

// wantOwnHistory compares the states of an own item from a moment on.
func (p *goPeer) wantOwnHistory(item transfer.OwnItem, from int, want ...string) {
	p.t.Helper()
	if got := p.ownHistory(item.ID, from); !slices.Equal(got, want) {
		p.t.Errorf("the Go peer had %s as %q, want %q", item.Name, got, want)
	}
}

// waitOffer waits until the peer offers a file with this name.
func (p *goPeer) waitOffer(name string) transfer.OfferReceived {
	p.t.Helper()
	offer, _ := waitEvent(p, "the offer of "+name, func(e transfer.OfferReceived) bool { return e.Name == name })
	return offer
}

// waitReceived waits for the state of a received item.
func (p *goPeer) waitReceived(id string, state transfer.State) (transfer.ReceivedState, time.Time) {
	p.t.Helper()
	return waitEvent(p, fmt.Sprintf("the received item %s as %s", id, state), func(e transfer.ReceivedState) bool {
		return e.ID == id && e.State == state
	})
}

// waitOwn waits for the state of an own item.
func (p *goPeer) waitOwn(id string, state transfer.State) time.Time {
	p.t.Helper()
	_, at := waitEvent(p, fmt.Sprintf("the own item %s as %s", id, state), func(e transfer.OwnState) bool {
		return e.ID == id && e.State == state
	})
	return at
}

// waitDone waits until the session has ended by itself or by End.
func (p *goPeer) waitDone() {
	p.t.Helper()
	select {
	case <-p.session.Done():
	case <-time.After(endToEndTimeout):
		p.t.Fatalf("the session of the Go peer did not end within %v", endToEndTimeout)
	}
}

// addFile offers a file, also again, and returns its item.
func (p *goPeer) addFile(path string) transfer.OwnItem {
	p.t.Helper()
	addedID := p.engine.AddFile(path)
	item, _ := waitEvent(p, "the own item of "+path, func(e transfer.OwnItem) bool { return e.AddedID == addedID })
	return item
}

// addGenerated offers a new file with the bytes of testContent and returns its
// item.
func (p *goPeer) addGenerated(name string, size, seed int64) transfer.OwnItem {
	p.t.Helper()
	return p.addFile(generatedFile(p.t, name, size, seed))
}

// generatedFile makes a file with the bytes of testContent in a new folder.
func generatedFile(t *testing.T, name string, size, seed int64) (path string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), name)
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(file, testContent(size, seed))
	if err := errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	return path
}

// items returns the listed items by their ids, as items of enginePage.js.
func (p *goPeer) items() map[string]clientItem {
	p.mu.Lock()
	defer p.mu.Unlock()
	items := map[string]clientItem{}
	set := func(id string, state transfer.State, reason string) {
		item := items[id]
		item.State, item.Reason = string(state), reason
		items[id] = item
	}
	for _, e := range p.events {
		switch e := e.event.(type) {
		case transfer.OwnItem:
			items[e.ID] = clientItem{Own: true, Kind: e.Kind, Name: e.Name, Text: e.Text, Size: e.Size}
			set(e.ID, transfer.StateOffered, "")
		case transfer.OfferReceived:
			delete(items, e.Replaces)
			items[e.ID] = clientItem{Kind: e.Kind, Name: e.Name, Text: e.Text, Size: e.Size}
			set(e.ID, transfer.StateAvailable, "")
		case transfer.OwnState:
			set(e.ID, e.State, e.Reason)
		case transfer.ReceivedState:
			set(e.ID, e.State, e.Reason)
		case transfer.OwnItemRemoved:
			delete(items, e.ID)
		case transfer.OfferRemoved:
			delete(items, e.ID)
		}
	}
	return items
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

// zeros reads as zeros without an end.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// testContent returns the bytes that addGenerated of enginePage.js makes of the
// same size and seed: a key stream of AES in counter mode.
func testContent(size, seed int64) io.Reader {
	key := make([]byte, aes.BlockSize)
	binary.BigEndian.PutUint32(key, uint32(seed))
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // the key has a valid length
	}
	stream := cipher.NewCTR(block, make([]byte, aes.BlockSize))
	return io.LimitReader(cipher.StreamReader{S: stream, R: zeros{}}, size)
}

func hashOf(t *testing.T, content io.Reader) string {
	t.Helper()
	hash := sha256.New()
	if _, err := io.Copy(hash, content); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// wantContent compares the file at path with testContent, by SHA-256.
func wantContent(t *testing.T, path string, size, seed int64) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if got, want := hashOf(t, file), hashOf(t, testContent(size, seed)); got != want {
		info, _ := file.Stat()
		t.Errorf("%s with %d bytes has the hash %s, want %d bytes with %s", path, info.Size(), got, size, want)
	}
}
