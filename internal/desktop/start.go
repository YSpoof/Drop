package desktop

// The start steps of the app, in the order of design D2.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"drop/internal/config"
	"drop/internal/desktop/instance"
	"drop/internal/desktop/window"
	"drop/internal/text"
)

const (
	serverVariable = "DROP_WS_URL"
	// serverEndLimit is how long the end of the app waits for the requests that
	// the local server still answers.
	serverEndLimit = time.Second
)

func configure(_ context.Context, a *app) error {
	server, err := config.ParseServer(a.options.Getenv)
	if err != nil {
		return &fatalError{text.ErrServerURL(a.options.Getenv(serverVariable)), err}
	}
	a.server = server
	return nil
}

func lock(ctx context.Context, a *app) error {
	running, err := instance.Start(ctx, a.dataDir, a.paths)
	switch {
	case errors.Is(err, instance.ErrNoAnswer), errors.Is(err, instance.ErrRefused):
		return &fatalError{text.ErrAlreadyRunning, err}
	case err != nil:
		return err
	}
	a.atEnd(func(e *ends) { e.closeSocket, e.releaseLock = running.Close, running.Release })
	if err := running.SocketError(); err != nil {
		a.log.Warn("a second start cannot reach the app", "err", err)
	}
	go func() {
		for request := range running.Requests() {
			a.secondStart(ctx, request)
		}
	}()
	// Not before: an app that was still closing has now saved its totals.
	a.store = config.Open(a.options.config)
	return nil
}

func listen(_ context.Context, a *app) error {
	a.mux = http.NewServeMux()
	a.mux.Handle("/", newPage(a.server))
	local, err := NewServer(a.mux, a.log)
	if err != nil {
		return err
	}
	a.atEnd(func(e *ends) {
		e.closeServer = func() {
			ctx, cancel := context.WithTimeout(a.limit, serverEndLimit)
			defer cancel()
			local.Shutdown(ctx)
		}
	})
	go func() {
		if err := local.Serve(); err != nil {
			a.fail(text.ErrStopped, err)
		}
	}()
	a.local = local
	return nil
}

// browse leaves a.window nil when no browser is usable: the page then opens in
// the default browser.
func browse(ctx context.Context, a *app) error {
	cookie := a.local.Cookie()
	opened, err := window.Open(ctx, a.options.browsers(), window.Options{
		DataDir: a.dataDir,
		Log:     a.log,
		URL:     a.local.Origin() + "/",
		Cookie:  window.Cookie{Name: cookie.Name, Value: cookie.Value},
		Report:  a.onWindow,
	})
	switch {
	case errors.Is(err, window.ErrClosed):
		a.quit()
		return nil
	case errors.Is(err, window.ErrNoBrowser):
		a.log.Warn("the page opens in the default browser", "err", err)
		return nil
	case err != nil:
		return err
	}
	closeWindow := func() { opened.Close(a.limit) }
	a.atEnd(func(e *ends) { e.closeBrowser, e.killBrowser = closeWindow, closeWindow })
	a.window = opened
	return nil
}

// onWindow takes the events of the window. After the others the window goes on by
// itself: the page connects again and gets the whole state.
func (a *app) onWindow(event window.Event) {
	switch event {
	case window.Closed:
		a.quit()
	case window.PageFailed:
		a.fail(text.ErrPageCrashed, errors.New(string(event)))
	case window.BrowserFailed:
		a.fail(text.ErrWindowLost, errors.New(string(event)))
	}
}

func startEngine(ctx context.Context, a *app) error {
	cfg := feedConfig{
		store: a.store, server: a.server, addressService: a.options.addressService,
		info: newDesktopInfo(a.server),
	}
	open, dialogs := a.connectSystem(&cfg)
	if a.options.dialogs != nil {
		dialogs = *a.options.dialogs
	}
	if a.window != nil {
		cfg.info.Window, cfg.raise = "app", a.window.Raise
		cfg.dropped = func(ctx context.Context, batch int64, count int) []int {
			paths, err := a.window.DroppedPaths(ctx, batch, count)
			return a.files.addDropped(ctx, paths, err)
		}
	} else {
		openPage := open.open
		if a.options.openPage != nil {
			openPage = a.options.openPage
		}
		a.fallback = newFallback(a.local, openPage, a.options.after)
		cfg.info.Window, cfg.pageChanged = "tab", a.fallback.pageChanged
	}
	files := a.startFiles(ctx, a.mux, cfg, open, dialogs)
	var early []string
	// In the loop, which starts everything of the page that uses them.
	files.feed.wait(func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.files, early = files, a.early
		if a.fallback != nil {
			a.fallback.feed = files.feed
		}
	})
	go files.addPaths(files.feed.actions, early)
	return nil
}

// show counts the start too. The fallback does that when its page connects.
func show(ctx context.Context, a *app) error {
	if a.window == nil {
		a.setShown() // the page can connect before start returns
		return a.fallback.start(ctx)
	}
	if err := a.window.Load(ctx); err != nil {
		return err
	}
	a.files.feed.countStart()
	a.setShown()
	return nil
}

func (a *app) setShown() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.shown = true
}

// secondStart adds the paths of a second start and shows the page again. During
// the start of the app, which a browser can delay for longer than a second start
// waits, it keeps the paths and answers at once; the page comes anyway.
func (a *app) secondStart(ctx context.Context, request instance.Request) {
	a.log.Info("second start", "paths", len(request.Paths))
	a.mu.Lock()
	files, shown := a.files, a.shown
	if files == nil {
		a.early = append(a.early, request.Paths...)
	}
	a.mu.Unlock()
	switch {
	case files != nil:
		go files.addRequested(request)
	case ctx.Err() == nil: // else the second start becomes the app
		request.Done()
	}
	if shown {
		go a.showAgain(ctx)
	}
}

// showAgain brings the window to the front, or opens the page in the default
// browser once more.
func (a *app) showAgain(ctx context.Context) {
	bring := func(ctx context.Context) error { return a.fallback.reopen(ctx) }
	if a.window != nil {
		bring = a.window.Raise
	}
	ctx, cancel := context.WithTimeout(ctx, jobLimit)
	defer cancel()
	if err := bring(ctx); err != nil {
		a.log.Warn("the page is not shown again", "err", text.ErrorDetail(err))
	}
}
