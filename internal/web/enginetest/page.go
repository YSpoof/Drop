package enginetest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/inspector"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// Page is one tab of a Browser. All tabs of a browser share its profile.
type Page struct {
	// Timeout limits each load, evaluation and wait.
	Timeout time.Duration
	ctx     context.Context
	cancel  context.CancelFunc
}

// Open opens a new tab on url and waits for its load event.
func (b *Browser) Open(t testing.TB, url string) *Page {
	t.Helper()
	ctx, cancel := chromedp.NewContext(b.ctx, chromedp.WithChildTargets(b.watchWorker))
	p := &Page{Timeout: defaultTimeout, ctx: ctx, cancel: cancel}
	// The first Run creates the tab, which lives as long as its context.
	if err := chromedp.Do(ctx); err != nil {
		t.Fatalf("open tab: %v", err)
	}
	if err := b.watch(ctx); err != nil {
		t.Fatalf("watch tab: %v", err)
	}
	p.do(t, "open "+url, chromedp.Navigate(url))
	return p
}

// Context returns the chromedp context of the tab, for protocol commands that
// Page does not wrap.
func (p *Page) Context() context.Context { return p.ctx }

// Reload loads the page again and waits for its load event.
func (p *Page) Reload(t testing.TB) {
	t.Helper()
	p.do(t, "reload", chromedp.Reload())
}

// Wait waits until the JavaScript expression condition is truthy.
func (p *Page) Wait(t testing.TB, condition string) {
	t.Helper()
	_, err := chromedp.Run(p.ctx, chromedp.Poll[bool]("!!("+condition+")",
		chromedp.WithPollingInterval(50*time.Millisecond),
		chromedp.WithPollingTimeout(p.Timeout)))
	if err != nil {
		t.Fatalf("wait for %s: %v", condition, err)
	}
}

// Close closes the tab.
func (p *Page) Close() { p.cancel() }

func (p *Page) do(t testing.TB, what string, action chromedp.Action[chromedp.Void]) {
	t.Helper()
	ctx, cancel := context.WithTimeout(p.ctx, p.Timeout)
	defer cancel()
	if err := chromedp.Do(ctx, action); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

// Eval evaluates expression in the page, waits for it if it is a promise, and
// decodes the value into a T. A thrown error or a rejection fails the test. Use
// Eval[any] when the value may be undefined.
func Eval[T any](t testing.TB, p *Page, expression string) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(p.ctx, p.Timeout)
	defer cancel()
	value, err := chromedp.Run(ctx, chromedp.Evaluate[T](expression, chromedp.EvalAwaitPromise))
	if err != nil {
		t.Fatalf("evaluate %s: %v", expression, err)
	}
	return value
}

// watcher records the problems of one target, a tab or a worker.
type watcher struct {
	browser *Browser
	mu      sync.Mutex
	urls    map[network.RequestID]string
}

// watch records the problems of the tab.
func (b *Browser) watch(ctx context.Context) error {
	w := &watcher{browser: b, urls: map[network.RequestID]string{}}
	return chromedp.Listen(ctx, w.observe)
}

// watchWorker records the problems of a worker, which do not reach its tab.
// Chrome holds the worker until this returns.
func (b *Browser) watchWorker(ctx context.Context, t *chromedp.Target, info *target.Info) error {
	if info.Type != "worker" {
		return nil
	}
	w := &watcher{browser: b, urls: map[network.RequestID]string{}}
	follow(ctx, t, w, runtime.ExceptionThrown)
	follow(ctx, t, w, network.RequestWillBeSent)
	follow(ctx, t, w, network.ResponseReceived)
	follow(ctx, t, w, network.LoadingFailed)
	_, runtimeErr := cdp.Call(ctx, t, runtime.Enable, cdp.Empty{})
	_, networkErr := cdp.Call(ctx, t, network.Enable, network.EnableParams{})
	return errors.Join(runtimeErr, networkErr)
}

// follow hands the events of one kind to the watcher until ctx ends.
func follow[E any](ctx context.Context, t *chromedp.Target, w *watcher, event cdp.Event[E]) {
	events := cdp.Events(ctx, t, event)
	go func() {
		for ev, err := range events {
			if err != nil {
				return
			}
			w.observe(&ev)
		}
	}()
}

func (w *watcher) observe(ev any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	report := w.browser.report
	switch ev := ev.(type) {
	case *runtime.EventExceptionThrown:
		details := ev.ExceptionDetails
		if details.Exception != nil && details.Exception.Description != "" {
			report("page error: %s", details.Exception.Description)
			return
		}
		report("page error: %s (%s:%d)", details.Text, details.URL, details.LineNumber)
	case *network.EventRequestWillBeSent:
		w.urls[ev.RequestID] = ev.Request.URL
	case *network.EventResponseReceived:
		if ev.Response.Status >= 400 {
			report("request failed: %s: status %d", ev.Response.URL, ev.Response.Status)
		}
	case *network.EventLoadingFailed:
		if !ev.Canceled {
			report("request failed: %s: %s", w.urls[ev.RequestID], ev.ErrorText)
		}
	case *network.EventWebSocketCreated:
		w.urls[ev.RequestID] = ev.URL
	case *network.EventWebSocketFrameError:
		report("request failed: %s: %s", w.urls[ev.RequestID], ev.ErrorMessage)
	case *inspector.EventTargetCrashed:
		report("page crashed")
	}
}
