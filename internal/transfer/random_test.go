package transfer

import (
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// randomSeed repeats a failure of TestRandom. The scheduler still decides the
// order of what happens at the same time, so a seed gives the same steps, but
// not always the same run.
var randomSeed = flag.Uint64("seed", 0, "the seed of the second run of TestRandom, 0 for a random one")

const (
	randomSteps  = 1000
	calmEvery    = 100 // steps
	mostOwnItems = 25
)

// TestRandom links engines that send to each other while their users, their
// disks and the link do random things. After a quiet end, both sides must agree
// on every item.
func TestRandom(t *testing.T) {
	seed := *randomSeed
	if seed == 0 {
		seed = rand.Uint64()
	}
	for _, seed := range []uint64{1, seed} {
		for name, delay := range map[string]time.Duration{"fast sink": 0, "slow sink": 3 * time.Millisecond} {
			t.Run(fmt.Sprintf("%s seed %d", name, seed), func(t *testing.T) {
				// The bubble fails when a goroutine is left at its end.
				synctest.Test(t, func(t *testing.T) { runRandom(t, seed, delay) })
			})
		}
	}
}

func runRandom(t *testing.T, seed uint64, delay time.Duration) {
	w := &randomWorld{T: t, Rand: rand.New(rand.NewPCG(seed, 0)), contents: map[string][]byte{}}
	w.block = make([]byte, 4<<20)
	source := rand.NewChaCha8([32]byte{byte(seed)})
	source.Read(w.block)
	for _, name := range []string{"a", "b", "c"} {
		s := &randomSide{world: w, name: name, sink: newMemSink()}
		s.sink.setDelay(delay)
		s.sink.finished = w.checkContent
		s.start()
		w.sides = append(w.sides, s)
	}
	for i := range randomSteps {
		w.step()
		if i%calmEvery == calmEvery-1 {
			w.calm()
		}
	}
	w.quietEnd()
	for _, s := range w.sides {
		s.engine.Close()
	}
	synctest.Wait()
	for _, s := range w.sides {
		if len(s.sink.twice) > 0 {
			t.Errorf("%s stored twice: %q", s.name, s.sink.twice)
		}
		if n := s.sink.openItems(); n != 0 {
			t.Errorf("%s has %d open items", s.name, n)
		}
	}
	// Without them the test would show little.
	if w.resumed.Load() == 0 || w.stored.Load() == 0 {
		t.Errorf("%d files stored, %d pulls resumed", w.stored.Load(), w.resumed.Load())
	}
	t.Logf("%d files stored, %d pulls resumed", w.stored.Load(), w.resumed.Load())
}

type randomWorld struct {
	*testing.T
	*rand.Rand
	sides   []*randomSide
	link    *memLink
	other   *randomSide  // the second end of the link
	serving atomic.Int32 // the ends of the link that an engine uses
	resumed atomic.Int32
	stored  atomic.Int32
	block   []byte // the contents are parts of it

	mu       sync.Mutex
	contents map[string][]byte // by name
}

// chance is true with this probability in percent.
func (w *randomWorld) chance(percent int) bool { return w.IntN(100) < percent }

func (w *randomWorld) pause(limit time.Duration) time.Duration {
	return time.Duration(w.Int64N(int64(limit)))
}

func (w *randomWorld) content(name string) []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.contents[name]
}

// checkContent runs when a sink has stored a file.
func (w *randomWorld) checkContent(c Content, data []byte) {
	if sha256.Sum256(data) != sha256.Sum256(w.content(c.Name)) {
		w.Errorf("the stored file %q differs", c.Name)
	}
	w.stored.Add(1)
}

func (w *randomWorld) step() {
	s := w.sides[w.IntN(2)]
	if w.chance(10) {
		s = w.sides[2]
	}
	view := s.view
	actions := []struct {
		weight int
		run    func()
	}{
		{14, s.add},
		{2, func() { s.engine.AddText(fmt.Sprintf("text %d", w.IntN(1000))) }},
		{22, func() { s.pull(w.some(view.ids(false))) }},
		{7, func() { s.engine.Stop(w.some(view.ids(false))...) }},
		{4, func() { s.engine.Dismiss(w.some(view.ids(false))...) }},
		{4, func() {
			for _, id := range w.some(view.ids(true)) {
				s.engine.Remove(id)
			}
		}},
		{2, func() { s.engine.SetAutoDownload(w.chance(50)) }},
		{4, func() { s.sink.failWrites(w.Int64N(300<<10), []error{ErrSpace, ErrWrite, ErrInUse}[w.IntN(3)]) }},
		{2, func() { s.sink.failFinish(ErrWrite) }},
		{1, func() { s.sink.failOpen(ErrInUse) }},
		{8, s.sink.repair},
		{3, func() {
			if w.link == nil {
				return
			}
			pipe := []*memPipe{w.link.ctrl, w.link.data, w.link.peer.ctrl, w.link.peer.data}[w.IntN(4)]
			pipe.hold()
			time.AfterFunc(w.pause(300*time.Millisecond), pipe.release)
		}},
		{2, func() { s.sink.writes.closeFor(w.pause(300 * time.Millisecond)) }},
		{3, func() {
			// The link is lost during a final move, if there is one.
			s.sink.finishes.closeFor(50*time.Millisecond + w.pause(300*time.Millisecond))
			time.Sleep(w.pause(50 * time.Millisecond))
			if w.chance(70) {
				w.lose()
			}
			if w.chance(40) {
				w.sides[w.IntN(2)].restart()
			}
			if w.chance(70) {
				synctest.Wait()
				w.connectTo(w.sides[1])
			}
		}},
		{5, w.lose},
		{16, w.connect},
		{2, func() { // the user ends the session, or reconnecting is given up
			if w.serving.Load() > 0 {
				s.engine.Bye()
			} else {
				s.engine.EndSession()
			}
		}},
		{1, s.restart},
	}
	total := 0
	for _, action := range actions {
		total += action.weight
	}
	at := w.IntN(total)
	for _, action := range actions {
		if at -= action.weight; at < 0 {
			action.run()
			break
		}
	}
	switch w.IntN(4) {
	case 0:
		synctest.Wait()
	case 1:
		time.Sleep(w.pause(100 * time.Millisecond))
	}
}

// some returns about two of the items, also ones that do not allow the command.
func (w *randomWorld) some(ids []string) []string {
	var chosen []string
	for _, id := range ids {
		if w.IntN(max(len(ids), 2)) < 2 {
			chosen = append(chosen, id)
		}
	}
	w.Shuffle(len(chosen), func(i, j int) { chosen[i], chosen[j] = chosen[j], chosen[i] })
	return chosen
}

// connect links the first engine with the second, or sometimes the third.
func (w *randomWorld) connect() {
	other := w.sides[1]
	if w.chance(15) {
		other = w.sides[2]
	}
	w.connectTo(other)
}

func (w *randomWorld) connectTo(other *randomSide) {
	if w.serving.Load() > 0 {
		return
	}
	a, b := newMemLinks([]time.Duration{0, 0, 5 * time.Millisecond, 50 * time.Millisecond}[w.IntN(4)])
	w.link, w.other = a, other
	w.serving.Store(2)
	toOther, toFirst := &firstOffers{}, &firstOffers{}
	other.view.expectOffers(toOther)
	w.sides[0].view.expectOffers(toFirst)
	for _, end := range []struct {
		link *memLink
		side *randomSide
		sent *firstOffers
	}{{a, w.sides[0], toOther}, {b, other, toFirst}} {
		link, s := end.link, end.side
		link.frameSize = []int{4, 16, 64, 256}[w.IntN(4)] << 10
		link.high = []int{0, 64 << 10, 2 << 20}[w.IntN(3)]
		link.low = link.high / 4
		engine := s.engine
		go func() {
			err := engine.Serve(w.Context(), spyLink{link, w, s.name, end.sent}, nil)
			if err == nil || errors.Is(err, ErrBye) {
				engine.EndSession()
			}
			w.serving.Add(-1)
		}()
	}
}

func (w *randomWorld) lose() {
	if w.link != nil {
		w.link.Close()
	}
}

// firstOffers has what one side offers on a link before its offersEnd.
type firstOffers struct {
	mu    sync.Mutex // guards the fields below
	ids   map[string]bool
	ended bool
}

func (f *firstOffers) add(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ids == nil {
		f.ids = map[string]bool{}
	}
	if !f.ended {
		f.ids[id] = true
	}
}

func (f *firstOffers) end() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ended = true
}

func (f *firstOffers) has(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ids[id]
}

func (f *firstOffers) areSent() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ended
}

// spyLink looks at the messages that an engine sends.
type spyLink struct {
	*memLink
	world *randomWorld
	name  string
	first *firstOffers
}

func (l spyLink) SendControl(data []byte) error {
	switch m, _ := Decode(data); m := m.(type) {
	case FileOffer:
		l.first.add(m.ID)
	case TextOffer:
		l.first.add(m.ID)
	case OffersEnd:
		l.first.end()
	case Fail:
		if m.Reason == ReasonProtocol {
			l.world.Errorf("%s sent %+v", l.name, m)
		}
	case Pull:
		for _, item := range m.Items {
			if item.Offset > 0 {
				l.world.resumed.Add(1)
			}
		}
	}
	return l.memLink.SendControl(data)
}

// calm waits until nothing moves anymore. When there is still a link, both sides
// must agree without the help of a new one, and nothing may be left of the
// streams.
func (w *randomWorld) calm() {
	time.Sleep(time.Hour) // the clock of the bubble; all gates are open then
	synctest.Wait()
	if w.serving.Load() != 2 {
		return
	}
	w.check(w.sides[0], w.other)
	w.check(w.other, w.sides[0])
	for _, s := range []*randomSide{w.sides[0], w.other} {
		if !s.view.knowsOffers() {
			w.Errorf("%s: no OffersEnded on this link", s.name)
		}
		done := make(chan struct{})
		s.engine.do(func() {
			defer close(done)
			c := s.engine.conn
			if c.sent != c.credited || c.arrived != c.disposed || c.disposed != c.reported {
				w.Errorf("%s: %d bytes sent, %d credited, %d arrived, %d disposed, %d reported",
					s.name, c.sent, c.credited, c.arrived, c.disposed, c.reported)
			}
			if n := len(c.pulled) + len(c.ranges) + len(c.streams) + len(c.begun) + len(s.engine.finishing) + len(s.engine.ending); n != 0 {
				w.Errorf("%s: %d parts of streams are left", s.name, n)
			}
		})
		<-done
	}
}

// quietEnd lets everything that was pulled come to its end, with each peer of
// the first engine.
func (w *randomWorld) quietEnd() {
	for _, s := range w.sides {
		s.sink.repair()
	}
	for _, other := range w.sides[1:] {
		w.lose()
		synctest.Wait()
		w.connectTo(other)
		w.calm()
		if w.serving.Load() != 2 {
			w.Fatal("the last link did not stay open")
		}
	}
	w.lose()
	synctest.Wait()
}

func (w *randomWorld) check(sender, receiver *randomSide) {
	own, received := sender.view.list(true), receiver.view.list(false)
	for id, item := range own {
		if other := received[id]; !agree(item, other) {
			w.Errorf("%s has %+v, %s has %+v", sender.name, item, receiver.name, other)
		}
	}
	for id, item := range received {
		if own[id] == (listedItem{}) && item.sender == sender.name && !agree(listedItem{}, item) {
			w.Errorf("%s has %+v, %s does not offer it", receiver.name, item, sender.name)
		}
	}
}

// agree reports whether both sides can have these states when nothing moves.
// The zero item is one that a side does not list.
func agree(own, received listedItem) bool {
	gone := own.state == ""
	waiting := own.state == StateOffered || own.state == StateFailed
	switch received.state {
	case StateAvailable:
		return waiting
	case StateFailed:
		return waiting && received.reason != ReasonSessionEnded
	case StateDone:
		return gone || own.state == StateDelivered
	case StateDismissed:
		return gone || own.state == StateDelivered || own.state == StateDeclined
	case "":
		// A receiver does not show a finished file again that it has listed.
		return gone || own.state == StateDelivered
	default:
		return false
	}
}

// randomSide is a device with its user. Its disk outlives its engines.
type randomSide struct {
	world  *randomWorld
	name   string
	sink   *memSink
	engine *Engine
	view   *randomView
	files  int
}

func (s *randomSide) start() {
	var free []string
	if s.view != nil {
		free = s.view.takeFree()
	}
	view := &randomView{T: s.world.T, name: s.name, free: free, refused: map[string]bool{}}
	s.view = view
	s.engine = NewEngine(Config{
		DeviceID: s.name, Sink: s.sink, AutoDownload: s.world.chance(30), OnEvent: view.show,
	})
}

// restart ends the program and starts it again without its earlier state, and
// mostly with the same files.
func (s *randomSide) restart() {
	s.engine.Close()
	s.sink.suspendAll()
	names := s.view.names()
	s.start()
	for _, name := range names {
		if s.world.chance(80) {
			s.offer(name)
		} else {
			s.view.giveFree(name)
		}
	}
}

// pull is Engine.Pull with a userPull. Both run in one call of the loop, so that
// no item changes in between.
func (s *randomSide) pull(ids []string) {
	e := s.engine
	e.do(func() {
		e.onEvent(userPull(ids))
		var items []*receivedItem
		for _, id := range ids {
			if item := e.received[id]; item != nil {
				items = append(items, item)
			}
		}
		e.pull(items)
	})
}

// add offers a new file, or one that is not in the list anymore.
func (s *randomSide) add() {
	w := s.world
	if len(s.view.ids(true)) >= mostOwnItems {
		return
	}
	var name string
	if free := s.view.takeFree(); len(free) > 0 {
		name, free = free[0], free[1:]
		s.view.giveFree(free...)
	}
	if name == "" || w.chance(50) {
		if name != "" {
			s.view.giveFree(name)
		}
		s.files++
		name = fmt.Sprintf("%s/%d", s.name, s.files)
		size := w.IntN([]int{1, 1 << 10, 200 << 10, 200 << 10, 3 << 20}[w.IntN(5)] + 1)
		start := w.IntN(len(w.block) - size)
		w.mu.Lock()
		w.contents[name] = w.block[start : start+size]
		w.mu.Unlock()
	}
	s.offer(name)
}

func (s *randomSide) offer(name string) {
	w := s.world
	source := newTestSource(name, w.content(name))
	if w.chance(10) {
		source.failAt = w.Int64N(source.content.Size + 1)
		source.err = []error{ErrRead, ErrChanged}[w.IntN(2)]
	}
	s.view.adding(name)
	s.engine.AddSource(source)
}

// listedItem is an item as the events of an engine describe it.
type listedItem struct {
	sender string // of a received file or text
	name   string // empty for a text
	state  State
	reason string
	wanted bool // the user pulled it, or it continues an earlier pull
}

// userPull is an event that comes right before a pull by the user, with the
// identifiers.
type userPull []string

// randomView is the user interface of one engine. It checks that the events fit
// together.
type randomView struct {
	*testing.T
	name string

	mu       sync.Mutex // guards the fields below
	linked   bool       // between LinkOpened and LinkEnded
	complete bool       // since OffersEnded of this link
	first    *firstOffers
	own      itemList
	received itemList
	refused  map[string]bool // names of received files that were stopped, declined or failed
	pending  []string        // names that were added and have no item yet
	free     []string        // names that can be added
}

// itemList keeps the items in the order in which they came.
type itemList struct {
	order []string
	items map[string]*listedItem
}

func (l *itemList) add(id string, item listedItem) bool {
	if l.items == nil {
		l.items = map[string]*listedItem{}
	}
	if l.items[id] != nil {
		return false
	}
	l.items[id] = &item
	l.order = append(l.order, id)
	return true
}

func (l *itemList) set(id string, state State, reason string) bool {
	item := l.items[id]
	if item == nil {
		return false
	}
	item.state, item.reason = state, reason
	return true
}

func (l *itemList) remove(id string) bool {
	if l.items[id] == nil {
		return false
	}
	delete(l.items, id)
	l.order = slices.DeleteFunc(l.order, func(other string) bool { return other == id })
	return true
}

func (v *randomView) show(event Event) {
	v.mu.Lock()
	defer v.mu.Unlock()
	ok := true
	switch event := event.(type) {
	case LinkOpened:
		ok, v.linked, v.complete = !v.linked, true, false
	case OffersEnded:
		ok, v.complete = v.linked && !v.complete && v.first.areSent(), true
	case LinkEnded:
		ok, v.linked = v.linked, false
	case OwnItem:
		ok = v.own.add(event.ID, listedItem{name: event.Name, state: StateOffered})
		v.pending = slices.DeleteFunc(v.pending, func(name string) bool { return name == event.Name })
	case OwnState:
		ok = v.own.set(event.ID, event.State, event.Reason)
	case OwnItemRemoved:
		if item := v.own.items[event.ID]; item != nil && item.name != "" {
			v.free = append(v.free, item.name)
		}
		ok = v.own.remove(event.ID)
	case OfferReceived:
		if event.Replaces != "" {
			ok = v.received.remove(event.Replaces)
		}
		// The names of a sender are unique, so an item that waits under
		// another identifier has to be replaced.
		for _, old := range v.received.items {
			waits := old.state == StateInterrupted || old.state == StatePulled || old.reason == ReasonSessionEnded
			if event.Replaces == "" && waits && old.name == event.Name && event.Kind == KindFile {
				v.Errorf("%s: %+v does not replace %+v", v.name, event, *old)
			}
		}
		item := listedItem{name: event.Name, state: StateAvailable, wanted: event.Replaces != ""}
		if event.Name != "" {
			item.sender = event.Name[:1]
		}
		ok = v.received.add(event.ID, item) && ok && v.linked
		if v.complete && v.first.has(event.ID) {
			v.Errorf("%s: %+v came after OffersEnded", v.name, event)
		}
	case userPull:
		for _, id := range event {
			if item := v.received.items[id]; item != nil && (item.state == StateAvailable || item.state == StateFailed) {
				item.wanted = true
				delete(v.refused, item.name)
			}
		}
	case ReceivedState:
		v.checkWish(event)
		ok = v.received.set(event.ID, event.State, event.Reason) && !(v.linked && event.State == StateInterrupted)
	case OfferRemoved:
		ok = v.received.remove(event.ID)
	case Progress:
		list := v.received
		if event.Own {
			list = v.own
		}
		ok = list.items[event.ID] != nil && event.Bytes <= event.Size
	}
	if !ok {
		v.Errorf("%s: the event %T %+v does not fit", v.name, event, event)
	}
}

// checkWish remembers what the user refused and what failed. Only the user may
// pull that again, except a file that changed at its sender.
func (v *randomView) checkWish(event ReceivedState) {
	item := v.received.items[event.ID]
	if item == nil {
		return
	}
	switch event.State {
	case StatePulled:
		if v.refused[item.name] && !item.wanted {
			v.Errorf("%s: %+v is pulled against the wish of the user", v.name, *item)
		}
		item.wanted = true
	case StateAvailable, StateDismissed, StateFailed:
		if item.state != StateDone && event.Reason != ReasonSessionEnded {
			item.wanted = false
			if event.Reason != ReasonChanged {
				v.refused[item.name] = true
			}
		}
	}
}

// expectOffers prepares the view for the next link.
func (v *randomView) expectOffers(first *firstOffers) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.first = first
}

func (v *randomView) knowsOffers() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.complete
}

func (v *randomView) ids(own bool) []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if own {
		return slices.Clone(v.own.order)
	}
	return slices.Clone(v.received.order)
}

// list returns a copy of the items.
func (v *randomView) list(own bool) map[string]listedItem {
	v.mu.Lock()
	defer v.mu.Unlock()
	from := v.received
	if own {
		from = v.own
	}
	items := map[string]listedItem{}
	for id, item := range from.items {
		items[id] = *item
	}
	return items
}

// names returns the files that are in the list of own items or on the way
// there.
func (v *randomView) names() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	names := slices.Clone(v.pending)
	for _, id := range v.own.order {
		if name := v.own.items[id].name; name != "" {
			names = append(names, name)
		}
	}
	return names
}

func (v *randomView) adding(name string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.pending = append(v.pending, name)
}

func (v *randomView) takeFree() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	free := v.free
	v.free = nil
	return free
}

func (v *randomView) giveFree(names ...string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.free = append(names, v.free...)
}
