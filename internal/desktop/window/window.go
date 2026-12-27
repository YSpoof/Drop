package window

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"time"
)

const (
	// attachLimit is the longest time from the first answer of a browser until
	// Drop controls its window.
	attachLimit = 10 * time.Second
	// answerLimit is the longest time that a browser takes for an answer that
	// needs neither a disk, the network nor the page. After that it counts as
	// hanging.
	answerLimit = 8 * time.Second
	// cookieTries is how often cookieLimit may pass before the cookie is set. A
	// new profile on a busy disk takes seconds for its first cookie. After that
	// the browser counts as hanging.
	cookieTries = 3
	// exitLimit is the time that a browser gets to end by itself, or to report
	// that its window was closed, after it stopped working with Drop.
	exitLimit = 2 * time.Second

	// A crashed page is loaded again at most maxReloads times in reloadSpan.
	maxReloads = 3
	reloadSpan = 10 * time.Minute
)

// ErrClosed means that the user closed the window while the browser started.
var ErrClosed = errors.New("the user closed the window")

var (
	errNoWindow   = errors.New("the browser opened no window in time")
	errHangs      = errors.New("the browser does not answer any more")
	errWindowGone = errors.New("the window is gone")
)

// Event is something that happened to the window.
type Event string

// The events of a window. After Closed, PageFailed or BrowserFailed no other one
// follows, and the caller ends the window with Close.
const (
	// PageCrashed means that the page crashed, or that the window left it and
	// did not get back at once. It is loaded again.
	PageCrashed Event = "page crashed"
	// BrowserLost means that the browser crashed, hangs, or gave up its pipe. It
	// is started again.
	BrowserLost Event = "browser lost"
	// Reopened means that the window is open again after BrowserLost.
	Reopened Event = "window reopened"
	// Closed means that the user closed the window.
	Closed Event = "window closed"
	// PageFailed means that this happened to the page too often.
	PageFailed Event = "page failed"
	// BrowserFailed means that the browser was lost a second time, or could not
	// be started again.
	BrowserFailed Event = "browser failed"
)

// Window is a browser window that shows one page. It owns the browser until
// Close.
//
// Up to the return of Load its fields belong to the caller. Then they belong to
// the goroutine in run, and after the end of that goroutine to Close.
type Window struct {
	options Options
	kind    Kind // never changes: a new start uses the same browser
	running *running
	reloads reloads

	stopped context.Context // ends with Close
	stop    context.CancelFunc
	loaded  bool
	// current hands out the browser while the window is open.
	current chan *running
	done    chan struct{} // closed at the end of run
}

// Open starts the first usable browser with an empty window. It fails with
// ErrNoBrowser when there is none, and with ErrClosed when the user closed the
// window meanwhile. The context limits only the start. The caller ends the
// window with Close.
func Open(ctx context.Context, browsers []Browser, options Options) (*Window, error) {
	if options.Now == nil {
		options.Now = time.Now
	}
	r, err := startFirst(ctx, browsers, options)
	if err != nil {
		return nil, err
	}
	w := &Window{options: options, kind: r.browser.Kind, running: r, current: make(chan *running), done: make(chan struct{})}
	w.stopped, w.stop = context.WithCancel(context.Background())
	return w, nil
}

// Kind returns the kind of the browser that shows the window.
func (w *Window) Kind() Kind { return w.kind }

// Load sets the cookie and loads the page. From then on the window reports its
// events. It fails when the server refuses the page. Load is called once, and
// returns before any other method is called. A window that the user closed
// meanwhile, or a browser that is lost, is no error but an event.
func (w *Window) Load(ctx context.Context) error {
	if err := w.show(ctx); err != nil {
		return err
	}
	w.loaded = true
	go w.run()
	return nil
}

// Raise restores a minimized window and asks the system to bring it to the
// front. The system may refuse that, which is no error. While the browser is
// started again, Raise waits for the new window.
func (w *Window) Raise(ctx context.Context) error {
	select {
	case r := <-w.current:
		return r.raise(ctx)
	case <-w.done:
		return errWindowGone
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// Close ends the browser without a question to the user, and kills it after 2
// seconds or at the end of the context. It returns after 4 seconds at the
// latest, or a few seconds later when it interrupts a new start of the browser.
// No event is reported after its return.
func (w *Window) Close(ctx context.Context) {
	w.stop()
	if w.loaded {
		<-w.done
	}
	w.running.close(ctx)
}

// run follows the window until its last event or Close.
func (w *Window) run() {
	defer close(w.done)
	if last := w.follow(); last != "" {
		w.report(last)
	}
}

// follow returns the last event, or nothing when Close was called.
func (w *Window) follow() Event {
	for restarted := false; ; restarted = true {
		event := w.watch()
		if event != BrowserLost {
			return event
		}
		if restarted {
			return BrowserFailed
		}
		w.report(BrowserLost)
		if err := w.restart(); err != nil {
			if w.stopped.Err() != nil {
				return ""
			}
			if errors.Is(err, ErrClosed) {
				return Closed
			}
			w.options.Log.Error("the browser does not start again", "error", err)
			return BrowserFailed
		}
		w.report(Reopened)
	}
}

// restart opens the window again in the same browser.
func (w *Window) restart() error {
	r, err := start(w.stopped, w.running.browser, w.options)
	if err != nil {
		return err
	}
	w.running = r
	return w.show(w.stopped)
}

// watch stays until the page or its browser cannot go on, and tells why. It
// returns nothing when Close was called.
func (w *Window) watch() Event {
	r := w.running
	for {
		select {
		case <-w.stopped.Done():
			return ""
		case w.current <- r:
		case <-r.strayed:
			if err := w.show(w.stopped); err != nil && w.stopped.Err() == nil {
				r.log.Warn("the window does not return to the page", "error", err)
				if !w.recoverPage() {
					return PageFailed
				}
			}
		case <-r.crashed:
			if !w.recoverPage() {
				return PageFailed
			}
		case <-r.detached:
			return Closed
		case <-r.pipe.ended:
			return w.lose()
		case <-r.process.exited:
			return w.lose()
		}
	}
}

// recoverPage loads the page again after a crash. It returns false when that
// happened too often.
func (w *Window) recoverPage() bool {
	for w.reloads.take(w.options.Now()) {
		select {
		case <-w.running.crashed: // this try is also for a crash during the last one
		default:
		}
		w.report(PageCrashed)
		err := w.show(w.stopped)
		if err == nil || w.stopped.Err() != nil {
			return true
		}
		w.options.Log.Warn("the page does not load again", "error", err)
	}
	return false
}

// lose ends what is left of a browser whose pipe or process ended, and tells
// whether the window was closed or the browser is lost.
func (w *Window) lose() Event {
	r := w.running
	if r.windowClosed(w.stopped) {
		return Closed
	}
	r.kill()
	if w.stopped.Err() != nil {
		return ""
	}
	r.log.Warn("the browser is lost", "pipe", r.pipe.cause)
	return BrowserLost
}

// windowClosed tells whether the browser stopped working with Drop because the
// user closed the window. It waits at most exitLimit for the signs of that.
func (r *running) windowClosed(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, exitLimit)
	defer cancel()
	// After the end of both, no event is on its way any more.
	for _, ended := range []<-chan struct{}{r.process.exited, r.pipe.ended} {
		select {
		case <-r.detached:
			return true
		case <-ended:
		case <-ctx.Done():
		}
	}
	if isClosed(r.detached) {
		return true
	}
	// A browser also exits without an error when Drop gives up its pipe.
	if isClosed(r.pipe.ended) && !errors.Is(r.pipe.cause, io.EOF) {
		return false
	}
	return isClosed(r.process.exited) && r.process.state.Success()
}

// show sets the cookie and loads the page. When the browser or its window ended
// meanwhile, that is no error, because watch finds out why.
func (w *Window) show(ctx context.Context) error {
	r := w.running
	loading, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-r.detached:
			cancel()
		case <-loading.Done():
		}
	}()
	err := r.load(loading, w.options.URL, w.options.Cookie)
	if err == nil {
		return nil
	}
	// The load fails a moment before the browser reports the end of its window.
	select {
	case <-r.detached:
	case <-r.pipe.ended:
	case <-r.process.exited:
	case <-ctx.Done():
		return err
	case <-time.After(goneLimit):
		return err
	}
	return nil
}

func (w *Window) report(event Event) {
	w.options.Log.Info("window", "event", event)
	w.options.Report(event)
}

// reloads holds the times of the last reloads after a crash.
type reloads []time.Time

// take counts one more reload, or returns false when there were too many.
func (r *reloads) take(now time.Time) bool {
	for len(*r) > 0 && now.Sub((*r)[0]) >= reloadSpan {
		*r = (*r)[1:]
	}
	if len(*r) == maxReloads {
		return false
	}
	*r = append(*r, now)
	return true
}

// attach takes over the window that the browser opened.
func (r *running) attach(ctx context.Context) error {
	ctx, cancel := context.WithTimeoutCause(ctx, attachLimit, errNoWindow)
	defer cancel()
	var err error
	if r.target, err = r.findWindow(ctx); err != nil {
		return err
	}
	r.noticeClosing()
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	params := map[string]any{"targetId": r.target, "flatten": true}
	if err := r.ask(ctx, "", "Target.attachToTarget", params, &attached); err != nil {
		return err
	}
	r.session = attached.SessionID
	r.pipe.on("", "Target.targetCrashed", func(params jsontext.Value) {
		var event struct {
			TargetID string `json:"targetId"`
		}
		if json.Unmarshal(params, &event, lenient) == nil && event.TargetID == r.target {
			signal(r.crashed)
		}
	})
	return r.guard(ctx)
}

// noticeClosing follows the session of the window, which ends with it. The
// browser names the session in an event before it answers the attach, so also a
// close right after that is noticed.
func (r *running) noticeClosing() {
	sessionOf := func(params jsontext.Value) string {
		var event struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(params, &event, lenient) // no session then
		return event.SessionID
	}
	window := ""
	r.pipe.on("", "Target.attachedToTarget", func(params jsontext.Value) {
		if window == "" {
			window = sessionOf(params)
		}
	})
	r.pipe.on("", "Target.detachedFromTarget", func(params jsontext.Value) {
		if session := sessionOf(params); session != "" && session == window && !isClosed(r.detached) {
			close(r.detached)
		}
	})
}

// findWindow waits for the window and returns its page. The number of pages says
// nothing, because a browser can open a welcome page beside it.
func (r *running) findWindow(ctx context.Context) (target string, err error) {
	for {
		var targets struct {
			Infos []targetInfo `json:"targetInfos"`
		}
		if err := r.ask(ctx, "", "Target.getTargets", nil, &targets); err != nil {
			return "", err
		}
		for _, info := range targets.Infos {
			if info.Type == "page" && info.URL == firstPage {
				return info.ID, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", context.Cause(ctx)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// load sets the cookie and then loads the page.
func (r *running) load(ctx context.Context, url string, cookie Cookie) error {
	if err := r.setCookie(ctx, url, cookie); err != nil {
		return err
	}
	var loaded struct {
		ErrorText string `json:"errorText"`
	}
	if err := r.pipe.call(ctx, r.session, "Page.navigate", map[string]string{"url": url}, &loaded); err != nil {
		return err
	}
	if loaded.ErrorText != "" {
		return fmt.Errorf("load the page: %s", loaded.ErrorText)
	}
	// The browser answers after it got the response.
	if status := r.status.Load(); status >= 400 {
		return fmt.Errorf("load the page: the server answered with status %d", status)
	}
	return nil
}

func (r *running) setCookie(ctx context.Context, url string, cookie Cookie) error {
	// Without a domain the cookie is for exactly the host of the address.
	params := map[string]any{
		"name": cookie.Name, "value": cookie.Value, "url": url, "path": "/", "httpOnly": true, "sameSite": "Strict",
	}
	var set struct {
		Success bool `json:"success"`
	}
	for range cookieTries {
		try, cancel := context.WithTimeout(ctx, r.cookieLimit)
		err := r.pipe.call(try, r.session, "Network.setCookie", params, &set)
		cancel()
		switch {
		case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
			continue
		case err == nil && !set.Success:
			return errors.New("the browser refused the cookie")
		}
		return err
	}
	err := fmt.Errorf("Network.setCookie: %w", errHangs)
	r.pipe.end(err)
	return err
}

// raise restores the window and asks for the front. It never opens or closes a
// window, so the page keeps its state when the system refuses.
func (r *running) raise(ctx context.Context) error {
	var window struct {
		ID     int `json:"windowId"`
		Bounds struct {
			State string `json:"windowState"`
		} `json:"bounds"`
	}
	if err := r.ask(ctx, "", "Browser.getWindowForTarget", map[string]string{"targetId": r.target}, &window); err != nil {
		return err
	}
	if window.Bounds.State == "minimized" {
		params := map[string]any{"windowId": window.ID, "bounds": map[string]string{"windowState": "normal"}}
		if err := r.ask(ctx, "", "Browser.setWindowBounds", params, nil); err != nil {
			return err
		}
	}
	if err := r.ask(ctx, r.session, "Page.bringToFront", nil, nil); err != nil {
		return err
	}
	takeForeground(r.process.pid)
	return nil
}

// ask is a call that the browser answers by itself. One that does not answer in
// time hangs, so its pipe is given up.
func (r *running) ask(ctx context.Context, session, method string, params, result any) error {
	ctx, cancel := context.WithTimeoutCause(ctx, answerLimit, errHangs)
	defer cancel()
	err := r.pipe.call(ctx, session, method, params, result)
	if errors.Is(err, errHangs) {
		r.pipe.end(err) // it names the command
	}
	return err
}

// signal leaves a mark in a channel with room for one.
func signal(c chan<- struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}
