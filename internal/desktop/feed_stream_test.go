package desktop

import (
	"container/list"
	"fmt"
	"math/rand/v2"
	"reflect"
	"sync"
	"testing"
	"time"

	"drop/internal/transfer"
)

// feedStream makes random events that the feed sends to its page.
type feedStream struct {
	*feedTest
	r        *randomStream
	all      *pageFold // what the messages of all steps show
	sequence int       // of the last step
	// shown has what all showed after each step, without progress. It is nil
	// unless a test needs it.
	shown map[int][]any
}

func newFeedStream(t *testing.T) *feedStream {
	t.Helper()
	ft := startFeed(t, nil)
	s := &feedStream{feedTest: ft, all: newPageFold(t)}
	s.r = &randomStream{stateTest: &stateTest{state: ft.state, t: t, clock: time.Now()}, rng: rand.New(rand.NewPCG(1, 2))}
	ft.wait(func() {
		// Random steps let time go by, and the loop needs one that goes on.
		ft.state.now = func() time.Time {
			if now := time.Now(); now.After(s.r.clock) {
				s.r.clock = now
			}
			return s.r.clock
		}
		ft.state.transferred = func(bool, int64) {}
		s.all.apply(ft.state.snapshot())
	})
	t.Cleanup(func() { // The session has no other part that could end it.
		ft.wait(func() {
			if ft.state.inSession() {
				ft.state.apply(ft.state.engine, lost)
			}
		})
	})
	return s
}

// step runs in the loop.
func (s *feedStream) step() {
	out := s.r.step()
	// Nothing repeats this event, so its number shows a gap.
	s.sequence++
	out = append(out, joinFailedEvent{Reason: "away", RetryAfter: s.sequence})
	s.all.apply(out)
	if s.shown != nil {
		s.shown[s.sequence] = withoutProgress(s.all)
	}
	s.send(out...)
}

// run makes steps until stop is called.
func (s *feedStream) run() (stop func()) {
	stopping, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stopping:
				return
			default:
				s.wait(s.step)
				time.Sleep(100 * time.Microsecond) // or the page falls far behind
			}
		}
	}()
	stop = sync.OnceFunc(func() {
		close(stopping)
		<-stopped
	})
	s.Cleanup(stop) // for a test that fails
	return stop
}

// withoutProgress returns what the page shows without what can come later than
// the messages behind it.
func withoutProgress(p *pageFold) []any {
	shown := p.shown()
	items := shown[3].([]foldItem)
	for i := range items {
		items[i].progress = ""
	}
	return shown
}

// streamPage is a page that notices lost and doubled messages.
type streamPage struct {
	*testPage
	*pageFold
	last int // number of the last step whose messages it has, or 0
}

func (p *streamPage) follow(messages ...feedMessage) {
	t := p.testPage.t
	t.Helper()
	for _, m := range messages {
		if e, ok := m.(joinFailedEvent); ok && e.RetryAfter > 0 {
			if p.last != 0 && e.RetryAfter != p.last+1 {
				t.Fatalf("step %d follows %d", e.RetryAfter, p.last)
			}
			p.last = e.RetryAfter
		}
	}
	p.apply(messages)
}

// wantAll compares the page with everything that was sent, once the stream has
// stopped.
func (s *feedStream) wantAll(p *streamPage) {
	s.Helper()
	p.follow(p.sync()...)
	var wanted []any
	var last int
	s.wait(func() { wanted, last = s.all.shown(), s.sequence })
	if got := p.shown(); !reflect.DeepEqual(got, wanted) {
		s.Fatalf("got\n%v\nwant\n%v", got, wanted)
	}
	if p.last != 0 && p.last != last {
		s.Fatalf("the page ends with step %d of %d", p.last, last)
	}
}

// A page that connects 300 times during a stream of events finds none lost or
// doubled. TestStateOfManyConnections compares 1,000 snapshots without a socket.
// This one adds the way through the queue and the socket, which is the same for
// each connection.
func TestFeedOfManyConnections(t *testing.T) {
	s := newFeedStream(t)
	page := newPageFold(t)
	lengths := rand.New(rand.NewPCG(3, 4))
	for range 300 {
		stop := s.run()
		p := &streamPage{testPage: s.open(), pageFold: page}
		p.apply(p.snapshot())
		for range lengths.IntN(30) {
			p.follow(p.next())
		}
		stop()
		s.wantAll(p)
		p.ws.CloseNow()
	}
}

// Pages that take over from each other during a stream of events: the one that is
// replaced has got everything up to some step, and each problem reaches one page.
func TestFeedTakeoversDuringEvents(t *testing.T) {
	s := newFeedStream(t)
	s.wait(func() { s.shown = map[int][]any{} })
	lengths := rand.New(rand.NewPCG(3, 4))
	problems := map[string]int{}
	attach := func() *streamPage {
		p := &streamPage{testPage: s.open(), pageFold: newPageFold(t)}
		p.pageFold.once = problems
		p.apply(p.snapshot())
		return p
	}
	p := attach()
	stop := s.run()
	for range 200 {
		var rest []feedMessage // after the last whole step
		take := func() bool {
			m, err := p.read()
			if err != nil {
				return false
			}
			rest = append(rest, m)
			if _, ok := m.(joinFailedEvent); ok {
				p.follow(rest...)
				rest = nil
			}
			return true
		}
		for range lengths.IntN(30) {
			take()
		}
		next := attach()
		for take() {
		}
		if len(rest) == 0 || rest[len(rest)-1] != (detachedEvent{}) {
			t.Fatalf("the replaced page ends with\n%s", lines(t, rest))
		}
		var wanted []any
		s.wait(func() {
			wanted = s.shown[p.last]
			for step := range s.shown {
				if step <= p.last {
					delete(s.shown, step)
				}
			}
		})
		if got := withoutProgress(p.pageFold); p.last != 0 && !reflect.DeepEqual(got, wanted) {
			t.Fatalf("after step %d: got\n%v\nwant\n%v", p.last, got, wanted)
		}
		p.apply(rest[:len(rest)-1])
		p = next
	}
	stop()
	s.wantAll(p)
	if len(problems) != s.r.problems {
		t.Errorf("%d of %d problems arrived", len(problems), s.r.problems)
	}
	for problem, times := range problems {
		if times != 1 {
			t.Errorf("%s arrived %d times", problem, times)
		}
	}
}

// stuckPage makes a page the active one that takes no message.
func (ft *feedTest) stuckPage() *page {
	ft.Helper()
	p := &page{cancel: func() {}, ready: make(chan struct{}, 1), progress: map[string]*list.Element{}}
	ft.wait(func() {
		ft.connect(p)
		ft.pages.Done()
	})
	return p
}

// Requirement "Problems while no page is connected", for problems that a page was
// about to get.
func TestFeedProblemsThatAPageDidNotGet(t *testing.T) {
	problem := func(i int) addedProblemEvent {
		return addedProblemEvent{AddedID: fmt.Sprint(i), Path: "/x", Reason: transfer.ReasonRead}
	}
	report := func(ft *feedTest, i int) {
		ft.emit(transfer.AddedProblem(problem(i)), transfer.Progress{ID: "unknown"}, ownState("unknown", "sent"))
	}

	t.Run("replaced", func(t *testing.T) {
		ft := startFeed(t, nil)
		report(ft, 1)
		stuck := ft.stuckPage() // with the kept problem
		report(ft, 2)
		p := ft.attached()
		p.want(problem(1), problem(2))
		if m, _ := stuck.next(); m != (detachedEvent{}) {
			t.Errorf("the replaced page gets %v", m)
		}
		want(t, ft.attached().sync())
	})
	t.Run("gone", func(t *testing.T) {
		ft := startFeed(t, nil)
		stuck := ft.stuckPage()
		for i := range maxKeptProblems + 50 {
			report(ft, i)
		}
		ft.wait(func() { ft.disconnect(stuck) })
		var wanted []any
		for i := range maxKeptProblems {
			wanted = append(wanted, problem(i))
		}
		p := ft.attached()
		p.want(wanted...)
		want(t, p.sync())
	})
	t.Run("too far behind", func(t *testing.T) {
		ft := startFeed(t, func(ft *feedTest) { ft.maxWaiting = 1 })
		ft.stuckPage()
		report(ft, 1)
		report(ft, 2)
		if !ft.noPage() {
			t.Error("the page is still connected")
		}
		ft.attached().want(problem(1), problem(2))
	})
	t.Run("write that failed after a takeover", func(t *testing.T) {
		ft := startFeed(t, nil)
		stuck := ft.stuckPage()
		report(ft, 1)
		m := feedMessage(nil)
		for m != problem(1) {
			m, _ = stuck.next()
		}
		p := ft.attached()
		want(t, p.sync())
		stuck.putBack(m)
		ft.wait(func() { ft.disconnect(stuck) })
		p.want(problem(1))
	})
}
