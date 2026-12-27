package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	"drop/internal/build"
	"drop/internal/config"
	"drop/internal/publicip"
	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/transfer"
	"drop/internal/tui"
)

// session is the tui.Session of the program: one engine, and the host or guest
// session that runs it. The commands of the engine that it embeds need no
// change.
type session struct {
	*transfer.Engine
	store    *config.Store
	url      string // of the signaling server
	deviceID string
	// ipService is the address that publicip.Lookup asks.
	ipService string
	sink      *transfer.FileSink // nil when the download folder cannot be opened
	link      *rtc.Session       // nil until Host or Join
	// released is closed when End has released everything, which can be after
	// its return.
	released chan struct{}

	totals   totals // used only by the loop of the engine
	counting sync.WaitGroup

	mu   sync.Mutex // held during each call of emit
	over bool       // End has returned, or a failure was reported
	emit func(tui.Event)
}

// newSessions returns what creates the sessions of a run. They ask the service
// at ipService for the public address of this device.
func newSessions(l launch, ipService string) tui.NewSession {
	return func(downloadDir string, emit func(tui.Event)) tui.Session {
		s := &session{
			store:     l.store,
			url:       l.server.URL,
			deviceID:  l.store.Config().DeviceID,
			ipService: ipService,
			totals:    totals{own: map[string]*counted{}, received: map[string]*counted{}},
			released:  make(chan struct{}),
			emit:      emit,
		}
		cfg := transfer.Config{DeviceID: s.deviceID, OnEvent: s.onEvent, OnPanic: s.fail}
		if sink, err := transfer.NewFileSink(downloadDir, time.Now()); err != nil {
			// The folder was there a moment ago. The failure ends the program.
			s.fail(err)
		} else {
			s.sink, cfg.Sink = sink, sink
		}
		s.Engine = transfer.NewEngine(cfg)
		return s
	}
}

// Host implements tui.Session.
func (s *session) Host() {
	if s.sink != nil {
		s.link = rtc.StartHost(s.config())
	}
}

// Join implements tui.Session.
func (s *session) Join(code string) {
	if s.sink != nil {
		s.link = rtc.StartGuest(s.config(), code)
	}
}

func (s *session) config() rtc.Config {
	return rtc.Config{URL: s.url, Engine: s.Engine, Hello: s.hello, OnPanic: s.fail}
}

// hello describes this device to the signaling server.
func (s *session) hello(ctx context.Context) signaling.Hello {
	return signaling.Hello{
		Kind:       signaling.KindCLI,
		Version:    build.Version,
		DeviceID:   s.deviceID,
		Name:       s.store.DeviceName(),
		PublicIPv4: publicip.Lookup(ctx, s.ipService),
	}
}

// Remove implements tui.Session.
func (s *session) Remove(ids ...string) {
	for _, id := range ids {
		s.Engine.Remove(id)
	}
}

// End implements tui.Session. What is not done when ctx ends goes on behind it.
func (s *session) End(ctx context.Context) {
	go func() {
		defer close(s.released)
		defer s.recovered()
		if s.link != nil {
			s.link.End()
			<-s.link.Done()
		}
		s.Close() // hands out the last events
		if s.sink != nil {
			_ = s.sink.Close() // What was not made durable is received again.
		}
		s.counting.Wait()
	}()
	select {
	case <-s.released:
	case <-ctx.Done():
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.over = true
}

// onEvent takes the events of the engine and of the link, in the loop of the
// engine. So it must not wait, not even for the configuration file.
func (s *session) onEvent(from transfer.Event) {
	e := translate(from)
	if e == nil {
		return
	}
	if add := s.totals.count(e); add != nil {
		s.counting.Go(func() {
			defer s.recovered()
			add(s.store)
		})
	}
	s.send(e)
}

// send emits an event, unless the session is over.
func (s *session) send(e tui.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.over {
		s.emit(e)
	}
}

// fail reports an internal failure, such as a panic of the engine or of the
// link, as the last event of the session. The program then calls End.
func (s *session) fail(cause any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.over {
		s.over = true
		s.emit(tui.FailureEvent{Detail: fmt.Sprint(cause)})
	}
}

// recovered is deferred in the goroutines that this file starts. It reports a
// panic, which would leave the terminal in raw mode.
func (s *session) recovered() {
	if cause := recover(); cause != nil {
		s.fail(cause)
	}
}

// translate returns the event of the interface for one of the engine or of the
// link, or nil when the interface learns the same from another event.
func translate(e transfer.Event) tui.Event {
	switch e := e.(type) {
	case rtc.Server:
		return tui.ServerEvent{
			Connected: e.State == rtc.ServerConnected, ClientVersion: e.ClientVersion, Version: e.Version,
		}
	case rtc.Code:
		return tui.CodeEvent(e)
	case rtc.LinkState:
		return tui.LinkStateEvent(e)
	case rtc.JoinFailed:
		return nil // LinkState or SessionEnded follows when the user has to know.
	case rtc.SessionEnded:
		return tui.SessionEndedEvent(e)
	case transfer.LinkOpened, transfer.LinkEnded:
		return nil // LinkState tells it.
	case transfer.OffersEnded:
		return tui.OffersEndedEvent(e)
	case transfer.OwnItem:
		return tui.OwnItemEvent(e)
	case transfer.OwnItemRemoved:
		return tui.OwnItemRemovedEvent(e)
	case transfer.OwnState:
		return tui.OwnStateEvent{ID: e.ID, AddedID: e.AddedID, State: string(e.State), Reason: e.Reason}
	case transfer.AddedProblem:
		return tui.AddedProblemEvent(e)
	case transfer.OfferReceived:
		return tui.OfferReceivedEvent(e)
	case transfer.OfferRemoved:
		return tui.OfferRemovedEvent(e)
	case transfer.ReceivedState:
		return tui.ReceivedStateEvent{ID: e.ID, State: string(e.State), Reason: e.Reason, SavedAs: e.SavedAs}
	case transfer.Progress:
		return tui.ProgressEvent(e)
	default:
		panic(fmt.Sprintf("no event of the interface for %T", e))
	}
}

// totals finds the files whose content was transferred completely.
type totals struct {
	own, received map[string]*counted // the files, by item ID
}

type counted struct {
	size int64
	// moved is set when content was asked for since the file was last counted. A
	// file that the receiver has already is done without that.
	moved bool
	// delivered is set for an own file from its delivery until it is offered to
	// another peer. The same one can pull it again, which does not count.
	delivered bool
}

// count returns what adds a file to the totals when e completes one, and nil
// otherwise.
func (t totals) count(e tui.Event) (add func(*config.Store)) {
	switch e := e.(type) {
	case tui.OwnItemEvent:
		if e.Kind == tui.KindFile {
			t.own[e.ID] = &counted{size: e.Size}
		}
	case tui.OwnItemRemovedEvent:
		delete(t.own, e.ID)
	case tui.OwnStateEvent:
		file := t.own[e.ID]
		if file == nil {
			return nil
		}
		size, ok := file.moves(e.State == tui.OwnSending && !file.delivered, e.State == tui.OwnDelivered)
		switch e.State {
		case tui.OwnDelivered:
			file.delivered = true
		case tui.OwnOffered:
			file.delivered = false
		}
		if ok {
			return func(store *config.Store) { store.AddUpload(size) }
		}
	case tui.OfferReceivedEvent:
		delete(t.received, e.Replaces)
		if e.Kind == tui.KindFile {
			t.received[e.ID] = &counted{size: e.Size}
		}
	case tui.OfferRemovedEvent:
		delete(t.received, e.ID)
	case tui.ReceivedStateEvent:
		if size, ok := t.received[e.ID].moves(e.State == tui.ReceivedPulled, e.State == tui.ReceivedDone); ok {
			return func(store *config.Store) { store.AddDownload(size) }
		}
	}
	return nil
}

// moves takes a new state of a file, which is nil for a text. It returns the
// size when the content has arrived.
func (c *counted) moves(begins, ends bool) (size int64, arrived bool) {
	switch {
	case c == nil:
		return 0, false
	case begins:
		c.moved = true
	case ends && c.moved:
		c.moved = false
		return c.size, true
	}
	return 0, false
}
