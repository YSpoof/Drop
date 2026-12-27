//go:build ignore

package enginetest_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

const (
	// reloadFile is the size of the download that a page leaves unfinished.
	reloadFile = 300 << 20
	// reloadRecorded is the least that the page has recorded after half of it:
	// it does so every 64 MiB.
	reloadRecorded = 128 << 20
	// reloadDone is the size of the file that is finished before.
	reloadDone = 1 << 20
)

// reloadPage loads the page again in the same tab, which keeps the entry of its
// session, and returns that entry.
func (p *lossPair) reloadPage() (code string, ownItems int) {
	p.t.Helper()
	p.page.Reload(p.t)
	p.page.Wait(p.t, `globalThis.tab?.last("resetEnd")`)
	type kept struct {
		Role, Code string
		OwnItems   int
	}
	saved := enginetest.Eval[*kept](p.t, p.page.Page, `tab.last("sessionSaved") ?? null`)
	if saved == nil {
		p.t.Fatal("the page reports no saved session")
	}
	want := "guest"
	if native, _ := p.net.native.session(); native.Role == want {
		want = "host"
	}
	if saved.Role != want {
		p.t.Errorf("the saved session has the role %q, want %q", saved.Role, want)
	}
	return saved.Code, saved.OwnItems
}

// crashPage ends the process of the tab. The tab stays, as in a browser that
// offers its user to load the page again.
func (p *lossPair) crashPage() {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.page.Context(), time.Second)
	defer cancel()
	// A crashed tab never answers.
	_, _ = chromedp.Call(ctx, page.Crash, struct{}{})
	if got := p.browser.Problems(); !slices.Equal(got, []string{"page crashed"}) {
		p.t.Errorf("problems of a crash: %q", got)
	}
}

// continueSession sends the command that the interface sends after
// sessionSaved, and waits for the link.
func (p *lossPair) continueSession(browserIsHost bool, code string, at lossMark) {
	p.t.Helper()
	if browserIsHost {
		p.page.run(`tab.send("host")`)
	} else {
		p.page.run(fmt.Sprintf(`tab.send("join", {code: %q})`, code))
	}
	at.page = 0
	p.wantLinks(at, transfer.PeerNew, transfer.PeerRestarted)
	if kept, _ := p.net.native.session(); kept.Code != code {
		p.t.Errorf("the session goes on with the code %q, want %q", kept.Code, code)
	}
}

// A page is reloaded, or its tab crashes, in the middle of a large download.
// Requirements "Continuing after a reload", "Durable bytes in a browser" and
// "Files the browser already holds".
func TestEndToEndReloadOfReceiver(t *testing.T) {
	for name, crashes := range map[string]bool{"reload": false, "crash": true} {
		t.Run(name, func(t *testing.T) {
			roles(t, func(t *testing.T, browserIsHost bool) { testReloadOfReceiver(t, browserIsHost, crashes) })
		})
	}
}

func testReloadOfReceiver(t *testing.T, browserIsHost, crashes bool) {
	p := newLossPair(t)
	code := p.connect(browserIsHost)
	p.source("done.bin", reloadDone, goSeed)
	done := p.addSource("done.bin")
	p.pullInPage("done.bin")
	p.peer.waitOwn(done.ID, transfer.StateDelivered)
	p.wantDownload("done.bin", reloadDone)

	p.net.quota.Store(reloadFile * 3 / 4)
	p.source("go.bin", reloadFile, goSeed)
	own := p.addSource("go.bin")
	p.pullInPage("go.bin")
	p.page.Wait(t, fmt.Sprintf(`tab.content.stored > %d`, reloadFile/2))
	at := lossMark{peer: p.peer.count()}
	if crashes {
		p.crashPage()
	}
	saved, ownItems := p.reloadPage()
	p.net.quota.Store(0)
	if saved != code || ownItems != 0 {
		t.Errorf("the saved session has the code %q and %d own items, want %q and none", saved, ownItems, code)
	}
	recorded := enginetest.Eval[int64](t, p.page.Page, `tab.recordOf("go.bin").then((record) => record?.stored ?? 0)`)
	if recorded < reloadRecorded || recorded >= reloadFile {
		t.Errorf("%d bytes are recorded, want at least %d of %d", recorded, reloadRecorded, reloadFile)
	}
	p.continueSession(browserIsHost, code, at)

	// The finished file is confirmed, and the other one waits for the user.
	p.waitInPage("done.bin", transfer.StateDone)
	p.waitInPage("go.bin", transfer.StateAvailable)
	p.page.want(`tab.last("offerReceived", {name: "go.bin"}).held`, strconv.FormatInt(recorded, 10))
	lossWait(p.peer, at.peer, "done.bin as delivered again", func(e transfer.OwnState) bool {
		return e.ID == done.ID && e.State == transfer.StateDelivered
	})
	p.page.want(`tab.links.at(-1).received`, "0")
	p.pullInPage("go.bin")
	lossWait(p.peer, at.peer, "go.bin as delivered", func(e transfer.OwnState) bool {
		return e.ID == own.ID && e.State == transfer.StateDelivered
	})
	p.wantDownload("go.bin", reloadFile)

	// The new page has sent one pull, and only the rest of that file came. The
	// pull starts at the record as it is when the file is opened: the worker of
	// the page that is gone may still have written its last record after the
	// new page read it, so the offset can be above what was read here.
	offsets := enginetest.Eval[[]int64](t, p.page.Page, `tab.offsets("go.bin")`)
	if len(offsets) != 1 || offsets[0] < recorded || offsets[0] >= reloadFile {
		t.Fatalf("go.bin was pulled at %v, want once at %d or above", offsets, recorded)
	}
	p.page.want(`tab.offsets("done.bin")`, "[]")
	p.page.want(`tab.links.reduce((sum, {received}) => sum + received, 0)`, strconv.FormatInt(reloadFile-offsets[0], 10))
	p.peer.mu.Lock()
	for _, e := range p.peer.events[at.peer:] {
		if state, ok := e.event.(transfer.OwnState); ok && state.ID == done.ID &&
			state.State != transfer.StateOffered && state.State != transfer.StateDelivered {
			t.Errorf("the Go peer reported done.bin as %s after the page was gone", state.State)
		}
	}
	p.peer.mu.Unlock()
	t.Logf("go.bin was pulled again at %d of %d, %d recorded at the start of the page", offsets[0], reloadFile, recorded)
	p.wantOnce(nil, 2)
}

// Requirement "Own items after a reload", with a page that is reloaded while it
// sends.
func TestEndToEndReloadOfSender(t *testing.T) {
	roles(t, func(t *testing.T, browserIsHost bool) {
		p := newLossPair(t)
		code := p.connect(browserIsHost)
		p.page.addGenerated("done.bin", reloadDone, browserSeed)
		p.peer.engine.Pull(p.peer.waitOffer("done.bin").ID)
		p.waitInPage("done.bin", transfer.StateDelivered)

		p.net.quota.Store(lossFile * 5 / 8)
		p.page.addGenerated("browser.bin", lossFile, browserSeed)
		p.page.addGenerated("later.bin", reloadDone, browserSeed)
		first := p.peer.waitOffer("browser.bin")
		p.peer.waitOffer("later.bin")
		p.peer.engine.Pull(first.ID)
		waitEvent(p.peer, "an eighth of browser.bin", func(e transfer.Progress) bool {
			return e.ID == first.ID && e.Bytes > lossFile/8
		})
		at := lossMark{peer: p.peer.count()}
		saved, ownItems := p.reloadPage()
		p.net.quota.Store(0)
		if saved != code || ownItems != 2 {
			t.Errorf("the saved session has the code %q and %d own items, want %q and 2", saved, ownItems, code)
		}
		p.continueSession(browserIsHost, code, at)
		// The page has nothing to offer any more.
		lossWait(p.peer, at.peer, "browser.bin as gone", func(e transfer.OfferRemoved) bool { return e.ID == first.ID })

		for name, size := range map[string]int64{"done.bin": reloadDone, "browser.bin": lossFile, "later.bin": reloadDone} {
			p.page.addGenerated(name, size, browserSeed)
		}
		// The Go peer has the finished one, and says so without a pull.
		p.waitInPage("done.bin", transfer.StateDelivered)
		again := lossWait(p.peer, at.peer, "browser.bin again", func(e transfer.OfferReceived) bool { return e.Name == "browser.bin" })
		if again.ID == first.ID || again.Held <= 0 || again.Held >= lossFile {
			t.Errorf("the file is offered again as %+v, want another id and a part of it as held", again)
		}
		later := lossWait(p.peer, at.peer, "later.bin again", func(e transfer.OfferReceived) bool { return e.Name == "later.bin" })
		if later.Held != 0 {
			t.Errorf("%d bytes of later.bin are held", later.Held)
		}
		p.page.want(`tab.links.at(-1).sent`, "0")
		p.peer.engine.Pull(again.ID, later.ID)
		p.waitInPage("browser.bin", transfer.StateDelivered)
		p.waitInPage("later.bin", transfer.StateDelivered)
		p.page.want(`tab.offsets("browser.bin")`, fmt.Sprintf("[%d]", again.Held))
		p.page.want(`tab.offsets("done.bin")`, "[]")
		p.page.want(`tab.links.reduce((sum, {sent}) => sum + sent, 0)`, strconv.FormatInt(lossFile-again.Held+reloadDone, 10))
		t.Logf("browser.bin was pulled again at %d of %d", again.Held, int64(lossFile))
		for name, size := range map[string]int64{"done.bin": reloadDone, "browser.bin": lossFile, "later.bin": reloadDone} {
			wantContent(t, filepath.Join(p.peer.dir, name), size, browserSeed)
		}
		p.wantOnceAtPeer("browser.bin", "done.bin", "later.bin")
		select {
		case <-p.peer.session.Done():
			t.Error("the session of the Go peer ended")
		default:
		}
	})
}
