package desktop

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"drop/internal/text"
)

const (
	// ticketLife is how long a ticket can be used.
	ticketLife = 30 * time.Second
	// openLimit is how long the default browser may take to show the page.
	openLimit = 60 * time.Second
	// The app ends awayLimit after its page lost the connection, or after
	// busyAwayLimit when a file is being transferred or waits for that.
	awayLimit     = 10 * time.Second
	busyAwayLimit = 60 * time.Second
)

var errNoPage = errors.New("desktop: no page connected")

// tickets give the default browser access to the local server. The arguments of
// the program that opens the browser show them for a moment, so each one works
// once and for ticketLife.
type tickets struct {
	after func(time.Duration, func())
	mu    sync.Mutex
	valid map[string]bool
}

func (t *tickets) issue() string {
	ticket := rand.Text()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.valid[ticket] = true
	t.after(ticketLife, func() { t.take(ticket) })
	return ticket
}

// take makes a ticket invalid and reports whether it was valid.
func (t *tickets) take(ticket string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	valid := t.valid[ticket]
	delete(t.valid, ticket)
	return valid
}

// fallback shows the page in the default browser. Only the connection of the
// page tells whether its tab is still open, so the app waits a while for a page
// that is gone to come back.
type fallback struct {
	server   *Server
	tickets  tickets
	openPage func(ctx context.Context, address string) error
	after    func(time.Duration, func())

	// feed is set before the first page can connect. Its loop owns the fields
	// below.
	feed  *feed
	shown bool // a page has connected
	waits int  // raised when a wait begins or a page connects
}

// newFallback returns the fallback and makes server take its tickets.
func newFallback(server *Server, openPage func(context.Context, string) error, after func(time.Duration, func())) *fallback {
	b := &fallback{
		server: server, openPage: openPage, after: after,
		tickets: tickets{after: after, valid: map[string]bool{}},
	}
	server.HandleWithoutCookie("GET /open/{ticket}", http.HandlerFunc(b.serveTicket))
	return b
}

// serveTicket gives the browser the cookie and leads it to the page. The server
// has checked everything but the cookie, so a refused request of another user
// leaves the ticket valid.
func (b *fallback) serveTicket(w http.ResponseWriter, r *http.Request) {
	// The pattern lets HEAD through too, which must not use up the ticket.
	if r.Method != http.MethodGet || !b.tickets.take(r.PathValue("ticket")) {
		b.server.refuse(w, r, http.StatusUnauthorized, slog.LevelDebug, "ticket")
		return
	}
	http.SetCookie(w, b.server.Cookie())
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// start opens the page for the first time.
func (b *fallback) start(ctx context.Context) error {
	b.feed.wait(func() {
		b.wait(openLimit, func() { b.feed.cfg.fail(text.ErrPageNotOpened, errNoPage) })
	})
	if err := b.open(ctx); err != nil {
		return &fatalError{text.ErrNoBrowser, err}
	}
	return nil
}

// reopen opens the page once more, for a user who cannot find it. When its tab
// was closed just before, the app does not end while the browser opens the new
// one.
func (b *fallback) reopen(ctx context.Context) error {
	b.feed.wait(func() {
		if b.shown && b.feed.page == nil {
			b.wait(openLimit, b.feed.cfg.quit)
		}
	})
	return b.open(ctx)
}

func (b *fallback) open(ctx context.Context) error {
	return b.openPage(ctx, b.server.Origin()+"/open/"+b.tickets.issue())
}

// pageChanged is called by the loop of the feed when a page has connected, or
// when the active one is gone.
func (b *fallback) pageChanged(connected bool) {
	if !connected {
		b.wait(awayLimit, func() {
			if len(b.feed.state.running) == 0 {
				b.feed.cfg.quit()
				return
			}
			b.wait(busyAwayLimit-awayLimit, b.feed.cfg.quit)
		})
		return
	}
	b.waits++
	if !b.shown {
		b.shown = true
		b.feed.countStart()
	}
}

// wait makes the loop call then after d, unless a page connects or another wait
// begins before. Only the loop may call it.
func (b *fallback) wait(d time.Duration, then func()) {
	b.waits++
	wait := b.waits
	b.after(d, func() {
		b.feed.do(func() {
			if b.waits == wait {
				then()
			}
		})
	})
}
