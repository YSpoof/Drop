package desktop

import (
	"container/list"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/transfer"
)

const (
	// maxCommandSize is enough for a pull with 100,000 identifiers.
	maxCommandSize = 4 << 20
	// writeLimit is how long a page may take no data.
	writeLimit = 10 * time.Second
	// maxWaiting is how many messages may wait for a page besides those of its
	// first snapshot. A page that is that far behind has to connect again.
	maxWaiting = 1 << 18
	// jobLimit is how long the system may take for a command.
	jobLimit = 10 * time.Second
	// folderLimit is how long the check of the download folder may take before
	// a session.
	folderLimit = 5 * time.Second
	// maxWarnings is how many records may wait for the log.
	maxWarnings = 100
)

var (
	// errInSession refuses a change that is possible only without a session.
	errInSession = errors.New("desktop: a session runs")
	errGone      = errors.New("desktop: the file does not exist any more")
)

// feedConfig is what the feed gets from the other parts of the app.
type feedConfig struct {
	store  *config.Store
	server config.Server
	// addressService tells the public address of this computer. It is
	// publicip.Service except in tests.
	addressService string
	log            *slog.Logger
	// info is the first desktopInfo. See newDesktopInfo.
	info desktopInfoEvent
	// sink stores the received files of all engines, each of which gets a view of
	// it. It is not closed here.
	sink transfer.Sink
	// quit ends the app and does not wait for that.
	quit func()
	// fail ends the app because of an error, with a sentence for the user, and
	// does not wait for that.
	fail func(message string, err error)
	// pageChanged is told by the loop when a page has connected and when the
	// active one is gone. It must not wait, and may be nil.
	pageChanged func(connected bool)

	// The functions below run on goroutines of their own and return when their
	// context ends. One that does not is left behind.

	// prepareDownloads checks that the download folder can be used, and creates
	// it when it is missing.
	prepareDownloads func(ctx context.Context) error
	// pickFiles and pickFolder open a dialog and add what the user chose with
	// addFile and addFolder. They return nil when the user closed the dialog.
	pickFiles, pickFolder func(ctx context.Context) error
	// pickDownloadDir opens a dialog and calls setDownloads for the choice.
	pickDownloadDir func(ctx context.Context) error
	// resetDownloadDir calls setDownloads for the folder of the system.
	resetDownloadDir func(ctx context.Context) error
	// dropped adds the objects of a batch that the page keeps and returns the
	// positions of the refused ones. It limits each call to the browser itself.
	// The page can be loaded again meanwhile; no batch then has this number.
	dropped func(ctx context.Context, batch int64, count int) (refused []int)
	// showInFolder shows the file at path, stored in the download folder dir. An
	// error that wraps fs.ErrNotExist means that it is gone.
	showInFolder  func(ctx context.Context, dir, path string) error
	openDownloads func(ctx context.Context, dir string) error
	openLink      func(ctx context.Context, link string) error
	// setMenuEntry writes or removes the entry in the applications menu. It is
	// nil on a system without one.
	setMenuEntry func(ctx context.Context, on bool) error
	// raise brings the window to the front. It is nil in the default browser.
	raise func(ctx context.Context) error
}

// feed connects the page with the engine and its session. It is the handler of
// the WebSocket at /feed, on which the page gets events and sends commands.
//
// One goroutine, the loop, owns every field below the mark. Events, commands and
// the results of jobs reach it as functions that it runs. It never waits for the
// page, a disk, the system or the network.
type feed struct {
	cfg feedConfig
	// Tests change these before start.
	writeLimit, jobLimit, folderLimit, addressLimit time.Duration
	maxWaiting                                      int

	mu    sync.Mutex    // guards calls and ended
	calls []func()      // for the loop, in order
	ended bool          // the loop takes no more calls
	ready chan struct{} // holds a value after a new call
	done  chan struct{} // the loop has ended
	// warnings are for the log. The loop fills and closes it.
	warnings chan warning
	logged   chan struct{} // the last warning is in the log
	// actions ends dialogs, jobs and the start of a session when the app ends.
	actions       context.Context
	cancelActions context.CancelFunc
	// connections ends the connections of all pages after the loop.
	connections      context.Context
	closeConnections context.CancelFunc
	pages            sync.WaitGroup // the connections that the loop has seen
	engines          sync.WaitGroup // those that are closing
	deviceID         string

	// Owned by the loop.

	stop    bool // ends the loop
	state   *state
	page    *page          // the active one, or nil
	ending  bool           // no page may connect any more
	visits  config.Program // the starts and the reminder, as they are stored
	engine  *transfer.Engine
	session *rtc.Session // the last one of this engine, or nil
	// cancelStart is set while a session starts: the download folder is checked.
	cancelStart context.CancelFunc
	starts      int // raised when a start of a session begins and when it is ended
	dialogOpen  bool
	system      worker // does what the user asks of the system
	saves       worker // writes the configuration
	lost        int    // warnings for which there was no room
}

// do makes the loop run call and does not wait for it. It reports false after the
// end of the loop.
func (f *feed) do(call func()) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ended {
		return false
	}
	f.calls = append(f.calls, call)
	wake(f.ready)
	return true
}

// wait is do, but it returns when call has run. The loop must not use it.
func (f *feed) wait(call func()) bool {
	ran := make(chan struct{})
	if !f.do(func() { call(); close(ran) }) {
		return false
	}
	<-ran
	return true
}

// takeCalls empties the queue of calls. An empty queue takes no more calls once
// the loop is to end.
func (f *feed) takeCalls() []func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := f.calls
	f.calls = nil
	f.ended = f.stop && len(calls) == 0
	return calls
}

func (f *feed) loop() {
	defer close(f.done)
	defer close(f.warnings)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		calls := f.takeCalls()
		for _, call := range calls {
			call()
		}
		if len(calls) > 0 {
			continue
		}
		if f.stop {
			return
		}
		var due <-chan time.Time
		if deadline := f.state.deadline(); !deadline.IsZero() {
			timer.Reset(deadline.Sub(f.state.now()))
			due = timer.C
		}
		select {
		case <-f.ready:
		case <-due:
			f.send(f.state.tick()...)
		}
	}
}

// warning is a record for the log.
type warning struct {
	message string
	args    []any
}

// warn logs from the loop, which must not wait for the disk of the log. A record
// for which there is no room is counted in the next one.
func (f *feed) warn(message string, args ...any) {
	if f.lost > 0 {
		args = append(args, "lost", f.lost)
	}
	select {
	case f.warnings <- warning{message, args}:
		f.lost = 0
	default:
		f.lost++
	}
}

func (f *feed) logWarnings() {
	defer close(f.logged)
	for w := range f.warnings {
		f.cfg.log.Warn(w.message, w.args...)
	}
}

// wake puts a value into a channel with room for one, unless it holds one.
func wake(ready chan struct{}) {
	select {
	case ready <- struct{}{}:
	default:
	}
}

// page is one connection of a page. The loop fills its queue, and one goroutine
// writes it to the WebSocket.
type page struct {
	ws      *websocket.Conn
	cancel  context.CancelFunc // closes the connection
	written chan struct{}      // nothing more is written
	limit   int                // of the queue; only the loop uses it

	ready    chan struct{} // holds a value after a change of the fields below
	mu       sync.Mutex
	queue    list.List                // of feedMessage
	progress map[string]*list.Element // the waiting progress of each item
	last     bool                     // nothing follows the queue
}

// push appends messages to the queue and returns its length. A progress replaces
// the one of the same item that still waits.
func (p *page) push(messages ...feedMessage) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, m := range messages {
		element := p.queue.PushBack(m)
		if e, ok := m.(progressEvent); ok {
			if earlier := p.progress[e.ID]; earlier != nil {
				p.queue.Remove(earlier)
			}
			p.progress[e.ID] = element
		}
	}
	wake(p.ready)
	return p.queue.Len()
}

// finish makes m the last message, in place of those that wait.
func (p *page) finish(m feedMessage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue.Init()
	p.queue.PushBack(m)
	p.last = true
	wake(p.ready)
}

// next takes the first message from the queue. It is nil when none waits, and
// last then tells whether none will follow.
func (p *page) next() (m feedMessage, last bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	first := p.queue.Front()
	if first == nil {
		return nil, p.last
	}
	m = p.queue.Remove(first).(feedMessage)
	if e, ok := m.(progressEvent); ok {
		delete(p.progress, e.ID)
	}
	return m, false
}

// takeProblems takes the problems with added files out of the queue.
func (p *page) takeProblems() (problems []addedProblemEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var next *list.Element
	for element := p.queue.Front(); element != nil; element = next {
		next = element.Next()
		if problem, ok := element.Value.(addedProblemEvent); ok {
			p.queue.Remove(element)
			problems = append(problems, problem)
		}
	}
	return problems
}

// putBack returns a message that could not be written to the queue.
func (p *page) putBack(m feedMessage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue.PushFront(m)
}

// write sends the queue until the connection ends, and then closes it. It ends
// the connection itself after the last message, and when the page takes no data
// for limit.
func (p *page) write(ctx context.Context, limit time.Duration) {
	if p.writeQueue(ctx, limit) {
		close(p.written)
		p.ws.Close(websocket.StatusNormalClosure, "")
		return
	}
	close(p.written)
	p.ws.CloseNow()
}

// writeQueue reports whether it has sent the last message.
func (p *page) writeQueue(ctx context.Context, limit time.Duration) bool {
	for {
		m, last := p.next()
		if last {
			return true
		}
		if m == nil {
			select {
			case <-p.ready:
				continue
			case <-ctx.Done():
				return false
			}
		}
		if p.writeMessage(ctx, m, limit) != nil {
			p.putBack(m)
			return false
		}
	}
}

func (p *page) writeMessage(ctx context.Context, m feedMessage, limit time.Duration) error {
	data, err := encodeMessage(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return p.ws.Write(ctx, websocket.MessageText, data)
}

// ServeHTTP makes the client the active page until its connection ends. The
// local server has checked the request.
func (f *feed) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept has answered.
	}
	defer ws.CloseNow()
	ws.SetReadLimit(maxCommandSize)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(f.connections, cancel)()
	p := &page{
		ws: ws, cancel: cancel, written: make(chan struct{}),
		ready: make(chan struct{}, 1), progress: map[string]*list.Element{},
	}
	if !f.wait(func() { f.connect(p) }) {
		return
	}
	defer f.pages.Done()
	var writing sync.WaitGroup
	writing.Go(func() { p.write(ctx, f.writeLimit) })
	f.read(ctx, p)
	cancel()
	writing.Wait() // The queue now has what was not written.
	f.do(func() { f.disconnect(p) })
}

// read hands the commands of the page to the loop until the connection ends.
// Those of a page that is not active any more have no effect.
func (f *feed) read(ctx context.Context, p *page) {
	for {
		_, data, err := p.ws.Read(ctx)
		if err != nil {
			return
		}
		command, failed := decodeCommand(data)
		f.do(func() {
			switch {
			case f.page != p:
			case failed != nil:
				f.send(*failed)
			default:
				if reason := f.run(p, command); reason != "" {
					f.send(commandFailedEvent{Command: command.messageType(), Reason: reason})
				}
			}
		})
	}
}

// connect makes p the active page and gives it the whole state.
func (f *feed) connect(p *page) {
	f.pages.Add(1)
	if f.ending {
		p.finish(quittingEvent{})
		return
	}
	if earlier := f.page; earlier != nil {
		f.disconnect(earlier)
		earlier.finish(detachedEvent{})
	}
	f.page = p
	f.cfg.pageChanged(true)
	p.limit = p.push(f.state.attach()...) + f.maxWaiting
}

// disconnect notes that p is not the active page any more. The problems that it
// did not get are for the active one, or for the next.
func (f *feed) disconnect(p *page) {
	if f.page == p {
		f.page = nil
		f.state.attached = false
		f.cfg.pageChanged(false)
	}
	for _, problem := range p.takeProblems() {
		f.send(f.state.addProblem(problem)...)
	}
}

// send queues messages for the active page, if there is one.
func (f *feed) send(messages ...feedMessage) {
	if p := f.page; p != nil && len(messages) > 0 && p.push(messages...) > p.limit {
		f.warn("the page is too far behind")
		p.cancel()
		f.disconnect(p)
	}
}
