package transfer

import (
	"bytes"
	"reflect"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// The engine tests run in a synctest bubble: synctest.Wait returns when every
// goroutine of the bubble waits for something, so a test can also check that
// nothing more happens. Time passes only while all of them wait, and the test
// fails when a goroutine is left at its end.

const peerDevice = "peer-device"

// engineTest is an engine with a sink in memory and a log of its events. The log
// leaves out LinkOpened, OffersEnded and LinkEnded, which have tests of their
// own.
type engineTest struct {
	*testing.T
	engine *Engine
	sink   *memSink

	mu     sync.Mutex
	events []Event
}

func newEngineTest(t *testing.T, change ...func(*Config)) *engineTest {
	et := &engineTest{T: t, sink: newMemSink()}
	cfg := Config{DeviceID: "engine-device", Sink: et.sink, OnEvent: func(event Event) {
		switch event.(type) {
		case LinkOpened, OffersEnded, LinkEnded:
			return
		}
		et.mu.Lock()
		defer et.mu.Unlock()
		et.events = append(et.events, event)
	}}
	for _, f := range change {
		f(&cfg)
	}
	et.engine = NewEngine(cfg)
	t.Cleanup(func() {
		et.sink.writes.open()
		et.sink.finishes.open()
		et.engine.Close()
	})
	return et
}

// takeEvents returns the events since the last call, when nothing moves
// anymore.
func (et *engineTest) takeEvents() []Event {
	synctest.Wait()
	return et.takeLogged()
}

// takeLogged returns the events since the last call without waiting.
func (et *engineTest) takeLogged() []Event {
	et.mu.Lock()
	defer et.mu.Unlock()
	events := et.events
	et.events = nil
	return events
}

func (et *engineTest) expectEvents(want ...Event) {
	et.Helper()
	if got := et.takeEvents(); !slices.Equal(got, want) {
		et.Errorf("events %+v, want %+v", got, want)
	}
}

// addSource adds an item and returns its event, the only one there is.
func (et *engineTest) addSource(source Source) OwnItem {
	et.Helper()
	et.engine.AddSource(source)
	return only[OwnItem](et.T, et.takeEvents())
}

// only returns the single element of list, which must be a T.
func only[T, E any](t *testing.T, list []E) T {
	t.Helper()
	if len(list) == 1 {
		if v, ok := any(list[0]).(T); ok {
			return v
		}
	}
	var want T
	t.Fatalf("got %+v, want one %T", list, want)
	return want
}

// pick returns the elements of list that are a T.
func pick[T, E any](list []E) []T {
	var found []T
	for _, element := range list {
		if v, ok := any(element).(T); ok {
			found = append(found, v)
		}
	}
	return found
}

// testFrame is a data frame that a scripted peer received.
type testFrame struct {
	stream  uint32
	content []byte
}

// scriptPeer is the other end of a link of the engine. The test writes each of
// its messages. It always reads, and answers nothing by itself.
type scriptPeer struct {
	*testing.T
	link   *memLink
	engine *memLink   // the end of the engine
	served chan error // the result of Serve
	opened chan Hello // the call of opened
	onOpen func()     // runs in opened, if it is set

	mu       sync.Mutex
	messages []Message
	frames   []testFrame
}

// connect gives the engine a new link. The peer has sent nothing yet. A test
// can prepare the link before the engine uses it.
func (et *engineTest) connect(prepare ...func(*scriptPeer)) *scriptPeer {
	p := &scriptPeer{T: et.T, served: make(chan error, 1), opened: make(chan Hello, 1)}
	p.engine, p.link = newMemLinks(0)
	for _, f := range prepare {
		f(p)
	}
	go p.read()
	go func() {
		p.served <- et.engine.Serve(et.Context(), p.engine, func(peer Hello) {
			p.opened <- peer
			if p.onOpen != nil {
				p.onOpen()
			}
		})
	}()
	et.Cleanup(func() { p.link.Close() })
	return p
}

// handshake gives the engine a new open link and drops its hello.
func (et *engineTest) handshake() *scriptPeer {
	et.Helper()
	return et.handshakeWith(peerHello("a"))
}

// handshakeWith is handshake for any peer.
func (et *engineTest) handshakeWith(peer Hello) *scriptPeer {
	et.Helper()
	p := et.connect()
	p.tell(peer)
	synctest.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	only[Hello](et.T, p.messages[:min(1, len(p.messages))])
	p.messages = p.messages[1:]
	return p
}

// peerHello returns the hello of the scripted peer with a session identifier
// that consists of one repeated digit.
func peerHello(digit string) Hello {
	return Hello{V: ProtocolVersion, DeviceID: peerDevice, SessionID: repeatID(digit)}
}

// repeatID returns an identifier that consists of one repeated digit.
func repeatID(digit string) string {
	id := ""
	for len(id) < IDLength {
		id += digit
	}
	return id
}

// lose ends the link without a bye.
func (p *scriptPeer) lose() {
	p.Helper()
	p.link.Close()
	p.expectServed(ErrLinkLost)
}

func (p *scriptPeer) read() {
	control, frames := p.link.Control(), p.link.Frames()
	for control != nil || frames != nil {
		select {
		case data, ok := <-control:
			if !ok {
				control = nil
				continue
			}
			m, err := Decode(data)
			if err != nil {
				p.Errorf("the engine sent %q: %v", data, err)
				continue
			}
			p.mu.Lock()
			p.messages = append(p.messages, m)
			p.mu.Unlock()
		case data, ok := <-frames:
			if !ok {
				frames = nil
				continue
			}
			stream, content, ok := ParseFrame(data)
			if !ok {
				p.Errorf("the engine sent the frame %x", data)
			}
			p.mu.Lock()
			p.frames = append(p.frames, testFrame{stream, content})
			p.mu.Unlock()
		}
	}
}

func (p *scriptPeer) tell(messages ...Message) {
	p.Helper()
	for _, m := range messages {
		data, err := Encode(m)
		if err != nil {
			p.Fatal(err)
		}
		p.tellRaw(string(data))
	}
}

func (p *scriptPeer) tellRaw(message string) {
	p.Helper()
	if err := p.link.SendControl([]byte(message)); err != nil {
		p.Fatal(err)
	}
}

// take returns the messages since the last call, when nothing moves anymore.
func (p *scriptPeer) take() []Message {
	synctest.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	messages := p.messages
	p.messages = nil
	return messages
}

// pull asks for one item.
func (p *scriptPeer) pull(id string, offset int64, stream uint32) {
	p.Helper()
	p.tell(Pull{Items: []PullItem{{ID: id, Offset: offset, Stream: stream}}})
}

// send sends content on a stream in frames of at most size content bytes.
func (p *scriptPeer) send(stream uint32, content []byte, size int) {
	p.Helper()
	for part := range slices.Chunk(content, size) {
		if err := p.link.SendFrame(p.Context(), frame(stream, part)); err != nil {
			p.Fatal(err)
		}
	}
}

// end sends the end of a stream.
func (p *scriptPeer) end(stream uint32) {
	p.Helper()
	if err := p.link.SendFrame(p.Context(), EndFrame(stream)); err != nil {
		p.Fatal(err)
	}
}

// takeFrames returns the frames since the last call, when nothing moves
// anymore.
func (p *scriptPeer) takeFrames() []testFrame {
	synctest.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	frames := p.frames
	p.frames = nil
	return frames
}

// expectStream checks that frames hold one whole stream and nothing else.
func (p *scriptPeer) expectStream(frames []testFrame, stream uint32, content []byte) {
	p.Helper()
	got, ended := joinStream(frames, stream)
	if !ended || len(got) != len(content) || !bytes.Equal(got, content) {
		p.Errorf("stream %d has %d bytes (ended %v), want %d", stream, len(got), ended, len(content))
	}
	for _, f := range frames {
		if f.stream != stream {
			p.Errorf("a frame of stream %d among those of stream %d", f.stream, stream)
		}
	}
}

// joinStream returns the content of a stream and whether its last frame is the
// end of the stream.
func joinStream(frames []testFrame, stream uint32) (content []byte, ended bool) {
	for _, f := range frames {
		if f.stream == stream {
			content = append(content, f.content...)
			ended = len(f.content) == 0
		}
	}
	return content, ended
}

// contentBytes counts the content bytes of frames.
func contentBytes(frames []testFrame) int64 {
	n := 0
	for _, f := range frames {
		n += len(f.content)
	}
	return int64(n)
}

func (p *scriptPeer) expect(want ...Message) {
	p.Helper()
	if got := p.take(); len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
		p.Errorf("received %+v, want %+v", got, want)
	}
}

// expectServed checks the result of Serve.
func (p *scriptPeer) expectServed(want error) {
	p.Helper()
	select {
	case got := <-p.served:
		if !reflect.DeepEqual(got, want) {
			p.Errorf("Serve returned %v, want %v", got, want)
		}
	case <-time.After(time.Minute):
		p.Fatalf("Serve still runs, want %v", want)
	}
}

// fileOffer returns the offer of a file by the scripted peer.
func fileOffer(id, name string, data []byte) FileOffer {
	c := contentOf(name, data)
	return FileOffer{ID: repeatID(id), Name: name, Size: c.Size, MTime: c.MTime, Head: c.Head}
}

// contentFrom returns the content that the engine knows an offer by.
func contentFrom(o FileOffer) Content {
	return Content{DeviceID: peerDevice, Name: o.Name, Size: o.Size, MTime: o.MTime, Head: o.Head}
}
