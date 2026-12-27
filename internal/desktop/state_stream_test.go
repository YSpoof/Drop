package desktop

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/transfer"
)

// pageFold is what a page shows, made from the messages it gets. It fails the
// test for a message that makes no sense to it.
type pageFold struct {
	t       *testing.T
	last    map[string]string // the last message of each type that stands alone
	linked  bool
	folders map[string]string
	items   map[string]*foldItem
	order   int
	reset   bool // between reset and resetEnd
	// once has the messages that must not come a second time.
	once map[string]int
}

type foldItem struct {
	order                  int
	moving                 bool // in a state with a progress
	first, state, progress string
}

func newPageFold(t *testing.T) *pageFold {
	p := &pageFold{t: t, once: map[string]int{}}
	p.empty()
	return p
}

func (p *pageFold) empty() {
	p.last, p.linked, p.order = map[string]string{}, false, 0
	p.folders, p.items = map[string]string{}, map[string]*foldItem{}
}

// known returns a listed item. A message about any other one is a mistake.
func (p *pageFold) known(id string, m feedMessage) *foldItem {
	it := p.items[id]
	if it == nil {
		p.t.Fatalf("%s for an item that is not listed", encoded(p.t, m))
	}
	return it
}

func (p *pageFold) add(id, replaces string, first feedMessage) {
	if p.items[id] != nil {
		p.t.Fatalf("%s for a listed item", encoded(p.t, first))
	}
	p.order++
	it := &foldItem{order: p.order, first: string(encoded(p.t, first))}
	if replaces != "" {
		it.order = p.known(replaces, first).order
		delete(p.items, replaces)
	}
	p.items[id] = it
}

func (p *pageFold) setState(id string, state transfer.State, m feedMessage) {
	it := p.known(id, m)
	it.state, it.moving = string(encoded(p.t, m)), false
	switch state {
	case "sending", "sent", "pulled", "receiving", "interrupted":
		it.moving = true
	case "dismissed":
		delete(p.items, id)
	default:
		it.progress = ""
	}
}

func (p *pageFold) apply(messages []feedMessage) {
	for _, m := range messages {
		text := string(encoded(p.t, m))
		switch e := m.(type) {
		case resetEvent:
			p.empty()
			p.reset = true
		case resetEndEvent:
			p.reset = false
		case ownItemEvent:
			p.add(e.ID, "", e)
		case offerReceivedEvent:
			replaces := e.Replaces
			e.Replaces = ""
			p.add(e.ID, replaces, e)
		case ownStateEvent:
			p.setState(e.ID, e.State, e)
		case receivedStateEvent:
			p.setState(e.ID, e.State, e)
		case progressEvent:
			it := p.known(e.ID, e)
			if it.moving {
				it.progress = text
			} else if p.reset {
				p.t.Fatalf("%s repeated after %s", text, it.state)
			}
		case ownItemRemovedEvent:
			p.known(e.ID, e)
			delete(p.items, e.ID)
		case offerRemovedEvent:
			p.known(e.ID, e)
			delete(p.items, e.ID)
		case desktopFolderEvent:
			if (p.folders[e.AddedID] != "") != e.Removed {
				p.t.Fatalf("%s twice", text)
			}
			p.folders[e.AddedID] = text
			if e.Removed {
				delete(p.folders, e.AddedID)
			}
		case addedProblemEvent:
			p.once[text]++
		case joinFailedEvent, transfersEndedEvent:
		case sessionStartedEvent:
			p.linked = p.linked || e.Linked
			e.Linked = false
			for _, name := range []string{"server", "code", "linkState", "sessionEnded"} {
				delete(p.last, name)
			}
			p.last["sessionStarted"] = string(encoded(p.t, e))
		case linkStateEvent:
			p.linked = p.linked || e.State == "connected" || e.State == "reconnecting"
			p.last["linkState"] = text
		default:
			p.last[m.messageType()] = text
		}
	}
}

// shown returns everything in a form that can be compared.
func (p *pageFold) shown() []any {
	last := maps.Clone(p.last)
	delete(last, "stats") // comes later than the change, but not in a snapshot
	var items []foldItem
	for _, it := range slices.SortedFunc(maps.Values(p.items), func(a, b *foldItem) int { return cmp.Compare(a.order, b.order) }) {
		items = append(items, foldItem{first: it.first, state: it.state, progress: it.progress})
	}
	return []any{last, p.linked, maps.Clone(p.folders), items}
}

// countFold finds the transfersEnded events of a stream by itself.
type countFold struct {
	files  map[string]string // running, or how the last transfer has ended
	quiet  time.Time         // when the event is due, or zero
	linked bool
	device string
	// delivered has the own files that were not offered since their delivery.
	delivered map[string]bool
}

func newCountFold() countFold {
	return countFold{files: map[string]string{}, delivered: map[string]bool{}}
}

func (c *countFold) end(now time.Time, how string, ids ...string) {
	for _, id := range ids {
		if c.files[id] == "running" {
			c.files[id] = how
			c.quiet = now.Add(quietTime)
		}
	}
}

func (c *countFold) all() []string { return slices.Collect(maps.Keys(c.files)) }

func (c *countFold) apply(now time.Time, input any) {
	switch e := input.(type) {
	case resetEvent:
		*c = newCountFold()
	case transfer.LinkOpened:
		if e.DeviceID != c.device {
			c.end(now, "failed", c.all()...)
		}
		c.linked, c.device = true, e.DeviceID
	case transfer.LinkEnded:
		c.linked = false
	case rtc.SessionEnded:
		c.end(now, "failed", c.all()...)
	case transfer.OwnState:
		switch e.State {
		case "queued":
			c.files[e.ID] = "running"
		case "delivered":
			how := "delivered"
			if c.delivered[e.ID] {
				how = "stopped" // The peer had it before this pull.
			}
			c.delivered[e.ID] = true
			c.end(now, how, e.ID)
		case "failed":
			c.end(now, "failed", e.ID)
		case "declined":
			c.end(now, "stopped", e.ID)
		case "offered":
			delete(c.delivered, e.ID)
			if c.linked {
				c.end(now, "stopped", e.ID)
			}
		}
	case transfer.OwnItemRemoved:
		c.end(now, "stopped", e.ID)
	case transfer.OfferReceived:
		if c.files[e.Replaces] == "running" {
			delete(c.files, e.Replaces)
			c.files[e.ID] = "running"
		}
	case transfer.OfferRemoved:
		c.end(now, "failed", e.ID)
	case transfer.ReceivedState:
		switch e.State {
		case "pulled":
			c.files[e.ID] = "running"
		case "done", "failed":
			c.end(now, string(e.State), e.ID)
		case "available", "dismissed":
			c.end(now, "stopped", e.ID)
		}
	}
}

// due returns the event that is due now, if there is one.
func (c *countFold) due(now time.Time) []any {
	how := map[string]int{}
	for _, one := range c.files {
		how[one]++
	}
	if how["running"] > 0 {
		c.quiet = time.Time{}
	}
	if c.quiet.IsZero() || now.Before(c.quiet) {
		return nil
	}
	c.files, c.quiet = map[string]string{}, time.Time{}
	return []any{transfersEndedEvent{Received: how["done"], Delivered: how["delivered"], Failed: how["failed"]}}
}

// maxListed bounds each list of a randomStream, so that a comparison is quick.
const maxListed = 12

// randomStream makes events that an engine and its session could send.
type randomStream struct {
	*stateTest
	rng      *rand.Rand
	next     int
	own      []string
	received []string
	folders  []string
	problems int
	linkOpen bool
	earlier  []string // received items before the last clear
	// inputs are the events and the changes of the last step, those of earlier
	// engines left out.
	inputs []any
}

func (r *randomStream) on(events ...any) []feedMessage {
	r.inputs = append(r.inputs, events...)
	return r.stateTest.on(events...)
}

func (r *randomStream) newID() string {
	r.next++
	return fmt.Sprint(r.next)
}

// take removes a random element.
func (r *randomStream) take(ids *[]string) string {
	i := r.rng.IntN(len(*ids))
	id := (*ids)[i]
	*ids = slices.Delete(*ids, i, i+1)
	return id
}

func (r *randomStream) pick(ids []string) string { return ids[r.rng.IntN(len(ids))] }

func pickState(r *randomStream, states ...transfer.State) transfer.State {
	return states[r.rng.IntN(len(states))]
}

// step returns the messages of one random thing that happens.
func (r *randomStream) step() []feedMessage {
	r.inputs = nil
	switch n := r.rng.IntN(100); {
	case n < 8 && len(r.own) < maxListed:
		id := r.newID()
		r.own = append(r.own, id)
		return r.on(ownFile(id))
	case n < 18 && len(r.received) < maxListed:
		id := r.newID()
		event := offer(id)
		if len(r.received) > 0 && r.rng.IntN(4) == 0 {
			event.Replaces = r.take(&r.received)
		}
		r.received = append(r.received, id)
		return r.on(event)
	case n < 36 && len(r.own) > 0:
		return r.on(ownState(r.pick(r.own), pickState(r, "offered", "queued", "sending", "sent", "delivered", "declined", "failed")))
	case n < 58 && len(r.received) > 0:
		return r.on(received(r.pick(r.received), pickState(r, "available", "pulled", "receiving", "interrupted", "done", "failed")))
	case n < 62 && len(r.own) > 0:
		return r.on(transfer.OwnItemRemoved{ID: r.take(&r.own)})
	case n < 64 && len(r.received) > 0:
		return r.on(transfer.OfferRemoved{ID: r.take(&r.received)})
	case n < 67 && len(r.received) > 0:
		return r.on(received(r.take(&r.received), transfer.StateDismissed))
	case n < 72 && len(r.own) > 0:
		return r.on(transfer.Progress{ID: r.pick(r.own), Own: true, Bytes: r.rng.Int64N(100), Size: 100})
	case n < 80 && len(r.received) > 0:
		return r.on(transfer.Progress{ID: r.pick(r.received), Bytes: r.rng.Int64N(10), Size: 10})
	case n < 83:
		r.problems++
		return r.on(transfer.AddedProblem{AddedID: fmt.Sprint(r.problems), Path: "/x", Reason: transfer.ReasonRead})
	case n < 85 && len(r.folders) < maxListed:
		id := r.newID()
		r.folders = append(r.folders, id)
		r.inputs = []any{desktopFolderEvent{AddedID: id, Name: id}}
		return []feedMessage{r.addFolder(id, "/home/ana/"+id)}
	case n < 86 && len(r.folders) > 0:
		id := r.take(&r.folders)
		r.inputs = []any{desktopFolderEvent{AddedID: id, Name: id, Removed: true}}
		return r.removeFolders([]string{id})
	case n < 88:
		r.settings = newSettings(r.rng.IntN(2) == 0, "Ana")
		r.inputs = []any{r.settings}
		return []feedMessage{r.settings}
	case n < 90:
		return r.pass(time.Duration(r.rng.Int64N(int64(2 * time.Second))))
	case n < 92 && r.engine > 0:
		return r.apply(r.engine-1, r.lateEvent())
	default:
		return r.sessionStep()
	}
}

// lateEvent returns an event of an earlier engine. Only the end of a file that
// it stored may change anything, and that only the statistics.
func (r *randomStream) lateEvent() any {
	id := r.pick(slices.Concat(r.own, r.received, r.earlier, []string{"unknown"}))
	events := []any{
		ownFile(r.newID()), offer(r.newID()), ownState(id, transfer.StateQueued), ownState(id, transfer.StateFailed),
		received(id, transfer.StatePulled), received(id, transfer.StateDone), received(id, transfer.StateDismissed),
		transfer.OwnItemRemoved{ID: id}, transfer.OfferRemoved{ID: id}, transfer.Progress{ID: id, Bytes: 1, Size: 10},
		transfer.AddedProblem{AddedID: "late", Path: "/late", Reason: transfer.ReasonRead},
		transfer.LinkOpened{DeviceID: "late"}, transfer.LinkEnded{},
		rtc.Server{State: "late"}, rtc.Code{Code: "late"}, linkTo("late", "connected"), lost,
	}
	return events[r.rng.IntN(len(events))]
}

func (r *randomStream) sessionStep() []feedMessage {
	switch n := r.rng.IntN(12); {
	case !r.inSession() && n == 0:
		r.earlier = r.received
		r.own, r.received, r.folders = nil, nil, nil
		r.inputs = []any{resetEvent{}, r.info, r.values, r.settings, resetEndEvent{}}
		return r.clear()
	case !r.inSession():
		r.inputs = []any{sessionStartedEvent{Role: "host"}}
		return []feedMessage{r.startSession("host", "")}
	case n >= 10 && r.linkOpen:
		r.linkOpen = false
		return r.on(transfer.LinkEnded{})
	case n >= 10:
		r.linkOpen = true
		return r.on(transfer.LinkOpened{DeviceID: r.pick([]string{"a", "b"})})
	case n < 5:
		return r.on(linkTo(r.pick([]string{"a", "b"}), r.pick([]string{"connecting", "connected", "reconnecting", "waiting"})))
	case n < 7:
		return r.on(rtc.Server{State: r.pick([]string{"connected", "disconnected"})})
	case n < 8:
		return r.on(rtc.Code{Code: fmt.Sprint(1000 + r.rng.IntN(9000))})
	case n < 9:
		return r.on(rtc.JoinFailed{Reason: "away"})
	case r.linkOpen:
		r.linkOpen = false
		return r.on(transfer.LinkEnded{}, lost)
	default:
		return r.on(lost)
	}
}

// A page that connects 200 times during each of five streams of events shows what
// the events themselves say, before and after each new connection.
func TestStateOfManyConnections(t *testing.T) {
	for seed := range uint64(5) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := &randomStream{stateTest: newStateTest(t), rng: rand.New(rand.NewPCG(seed, 1))}
			all, page := newPageFold(t), newPageFold(t)
			counts := newCountFold()
			first := r.attach()
			all.apply(first)
			page.apply(first)
			step := func() []feedMessage {
				t.Helper()
				out := r.step()
				for _, input := range r.inputs {
					counts.apply(r.clock, input)
					m, ok := input.(feedMessage)
					if !ok {
						m = feedEvent(input)
					}
					if m != nil { // not an event of a link
						all.apply([]feedMessage{m})
					}
				}
				want(t, only[transfersEndedEvent](out), counts.due(r.clock)...)
				return out
			}
			same := func(when string, connection int) {
				t.Helper()
				if got, want := page.shown(), all.shown(); !reflect.DeepEqual(got, want) {
					t.Fatalf("connection %d, %s: got\n%v\nwant\n%v", connection, when, got, want)
				}
			}
			for connection := range 200 {
				for range r.rng.IntN(20) {
					page.apply(step())
				}
				same("before its end", connection)
				r.attached = false
				for range r.rng.IntN(10) {
					step()
				}
				page.apply(r.attach())
				same("at the start", connection)
			}
			end := r.pass(time.Minute)
			page.apply(end)
			if got, want := page.last["stats"], string(encoded(t, statsEvent(r.totals))); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
			if len(page.once) != r.problems {
				t.Errorf("%d of %d problems arrived", len(page.once), r.problems)
			}
			for text, times := range page.once {
				if times != 1 {
					t.Errorf("%s arrived %d times", text, times)
				}
			}
		})
	}
}

// testLink is one end of a link in memory, with room for a few messages.
type testLink struct {
	control, frames chan []byte // to this end
	peer            *testLink
	pair            *linkPair
}

type linkPair struct {
	mu   sync.Mutex // guards the sending on and the closing of the channels
	done chan struct{}
}

func newTestLinks() (a, b *testLink) {
	pair := &linkPair{done: make(chan struct{})}
	newEnd := func() *testLink {
		return &testLink{control: make(chan []byte, 100), frames: make(chan []byte, 100), pair: pair}
	}
	a, b = newEnd(), newEnd()
	a.peer, b.peer = b, a
	return a, b
}

func (l *testLink) send(to chan<- []byte, data []byte) error {
	l.pair.mu.Lock()
	defer l.pair.mu.Unlock()
	select {
	case <-l.pair.done:
		return errors.New("the link has ended")
	default:
		to <- bytes.Clone(data)
		return nil
	}
}

func (l *testLink) SendControl(message []byte) error { return l.send(l.peer.control, message) }
func (l *testLink) ControlBuffered() int             { return 0 }
func (l *testLink) FrameSize() int                   { return transfer.DefaultFrameSize }
func (l *testLink) Control() <-chan []byte           { return l.control }
func (l *testLink) Frames() <-chan []byte            { return l.frames }
func (l *testLink) Done() <-chan struct{}            { return l.pair.done }

func (l *testLink) SendFrame(_ context.Context, frame []byte) error {
	return l.send(l.peer.frames, frame)
}

func (l *testLink) Close() error {
	l.pair.mu.Lock()
	defer l.pair.mu.Unlock()
	select {
	case <-l.pair.done:
	default:
		close(l.pair.done)
		for _, end := range []*testLink{l, l.peer} {
			close(end.control)
			close(end.frames)
		}
	}
	return nil
}

// slowSink hangs in the final step of a file until release is closed.
type slowSink struct {
	*transfer.FileSink
	finishing, release chan struct{}
}

func (s slowSink) Finish(id string) (transfer.StoredFile, error) {
	close(s.finishing)
	<-s.release
	return s.FileSink.Finish(id)
}

func newTestSink(t *testing.T) *transfer.FileSink {
	t.Helper()
	sink, err := transfer.NewFileSink(t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sink.Close() })
	return sink
}

// The scenario "Slow disk" with real engines: the final step of a file hangs, and
// the state is cleared and serves the next engine all the same.
func TestStateClearWithASinkThatBlocks(t *testing.T) {
	type engineEvent struct {
		engine int
		event  any
	}
	s := newStateTest(t)
	events := make(chan engineEvent, 1000)
	newEngine := func(sink transfer.Sink) *transfer.Engine {
		number := s.engine
		return transfer.NewEngine(transfer.Config{
			DeviceID: "app", Sink: engineSink{sink, number}, AutoDownload: true,
			OnEvent: func(event transfer.Event) { events <- engineEvent{number, event} },
		})
	}
	// until applies events until one makes the wanted message.
	until := func(isIt func(feedMessage) bool) {
		t.Helper()
		limit := time.After(serverTimeout)
		for {
			select {
			case e := <-events:
				if slices.ContainsFunc(s.apply(e.engine, e.event), isIt) {
					return
				}
			case <-limit:
				t.Fatal("the message did not come")
			}
		}
	}
	isType := func(name string) func(feedMessage) bool {
		return func(m feedMessage) bool { return m.messageType() == name }
	}
	within := func(what string, done <-chan struct{}) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(serverTimeout):
			t.Fatalf("no end: %s", what)
		}
	}

	path := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(path, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	peer := transfer.NewEngine(transfer.Config{DeviceID: "peer", Sink: newTestSink(t), OnEvent: func(transfer.Event) {}})
	defer peer.Close()
	peer.AddFile(path)

	sink := slowSink{newTestSink(t), make(chan struct{}), make(chan struct{})}
	first := newEngine(sink)
	s.startSession("guest", "4821")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a, b := newTestLinks()
	var serving sync.WaitGroup
	serving.Go(func() {
		_ = first.Serve(ctx, a, func(transfer.Hello) { go first.Emit(linkTo("peer", rtc.LinkConnected)) })
	})
	serving.Go(func() { _ = peer.Serve(ctx, b, nil) })
	within("the final step", sink.finishing)

	cancel()
	serving.Wait()
	first.EndSession()
	first.Emit(lost)
	until(isType("sessionEnded"))
	want(t, s.clear(), resetEvent{}, s.info, s.values, s.stats, s.settings, resetEndEvent{})
	second := newEngine(sink)
	defer second.Close()
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		first.Close()
	}()
	s.startSession("host", "")
	if _, err := second.AddText("Hi"); err != nil {
		t.Fatal(err)
	}
	until(isType("ownItem"))
	select {
	case <-closed:
		t.Fatal("the first engine did not wait for its file")
	default:
	}

	close(sink.release)
	until(isType("stats"))
	within("the first engine", closed)
	if s.totals != (config.TransferStats{DownloadFiles: 1, DownloadBytes: 10}) {
		t.Errorf("counted %v", s.totals)
	}
	if got := only[offerReceivedEvent](s.attach()); len(got) != 0 {
		t.Errorf("the file of the first engine is listed: %v", got)
	}
}
