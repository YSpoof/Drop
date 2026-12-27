package enginetest_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/transfer"
)

// reloadDone is the size of the file that is finished before.
const reloadDone = 1 << 20

// reloadPage loads the page again in the same tab, which keeps the entry of its
// session, and returns that entry.
func (p *lossPair) reloadPage() (code string, ownItems int) {
	p.t.Helper()
	p.page.(feedTab).Reload(p.t)
	p.page.Wait(p.t, `globalThis.tab?.last("resetEnd")`)
	type kept struct {
		Role, Code string
		OwnItems   int
	}
	saved := value[*kept](p.t, p.page, `tab.last("sessionSaved") ?? null`)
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
	ctx, cancel := context.WithTimeout(p.page.(feedTab).Context(), time.Second)
	defer cancel()
	// A crashed tab never answers.
	_, _ = chromedp.Call(ctx, page.Crash, struct{}{})
	got := slices.DeleteFunc(p.browser.(*chromeBrowser).Problems(), func(problem string) bool {
		return strings.HasPrefix(problem, "download canceled: ")
	})
	if !slices.Equal(got, []string{"page crashed"}) {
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

// A page is reloaded, or its tab crashes, in the middle of a download.
// Requirements "Page that goes away during a download", "Continuing after a
// reload" and "Files finished in this session".
func TestEndToEndReloadOfReceiver(t *testing.T) {
	for name, crashes := range map[string]bool{"reload": false, "crash": true} {
		t.Run(name, func(t *testing.T) {
			roles(t, func(t *testing.T, browserIsHost bool) { testReloadOfReceiver(t, browserIsHost, crashes) })
		})
	}
}

func testReloadOfReceiver(t *testing.T, browserIsHost, crashes bool) {
	p := newLossPair(t, startChrome(t))
	code := p.connect(browserIsHost)
	done := p.source("done.bin", reloadDone)
	p.pull("done.bin")
	p.peer.waitOwn(done.ID, transfer.StateDelivered)
	p.waitInPage("done.bin", "done")
	wantContent(t, p.wantDownloads("done.bin completed"), reloadDone, goSeed)

	own := p.source("go.bin", lossFile)
	p.startReceiving("go.bin")
	at := lossMark{peer: p.peer.count()}
	left := time.Now()
	var saved string
	var ownItems int
	if crashes {
		p.crashPage()
	} else {
		saved, ownItems = p.reloadPage()
	}
	p.wantDownloads("go.bin cut")
	took := time.Since(left)
	t.Logf("the browser showed the end of the download within %v", took.Round(100*time.Millisecond))
	if took > 5*time.Second {
		t.Errorf("the download ended %v after the page", took)
	}
	if crashes {
		saved, ownItems = p.reloadPage()
	}
	p.net.quota.Store(0)
	if saved != code || ownItems != 0 {
		t.Errorf("the saved session has the code %q and %d own items, want %q and none", saved, ownItems, code)
	}
	p.continueSession(browserIsHost, code, at)

	// The finished file is confirmed, and the other one waits for the user.
	p.waitInPage("done.bin", "done")
	p.waitInPage("go.bin", "available")
	waitEventFrom(p.peer, at.peer, "done.bin as delivered again", func(e transfer.OwnState) bool {
		return e.ID == done.ID && e.State == transfer.StateDelivered
	})
	p.stayQuiet()
	p.wantOffsets("go.bin")
	p.page.want(`tab.links.reduce((sum, {received}) => sum + received, 0)`, "0")
	p.page.want(fmt.Sprintf(`tab.items()[%q].again`, done.ID), "true")

	// Automatic download takes what the page does not remember, once.
	p.page.run(`tab.send("setAutoDownload", {on: true})`)
	waitEventFrom(p.peer, at.peer, "go.bin as delivered", func(e transfer.OwnState) bool {
		return e.ID == own.ID && e.State == transfer.StateDelivered
	})
	p.waitInPage("go.bin", "done")
	wantContent(t, p.wantDownloads("go.bin completed"), lossFile, goSeed)
	p.stayQuiet()
	p.wantOffsets("go.bin", 0)
	p.wantOffsets("done.bin")
	p.page.want(`tab.links.reduce((sum, {received}) => sum + received, 0)`, strconv.Itoa(lossFile))
	p.peer.wantOwnHistory(done, at.peer, "offered", "delivered")
	if history := p.peer.ownHistory(own.ID, 0); slices.ContainsFunc(history, func(state string) bool { return strings.HasPrefix(state, "failed") }) {
		t.Errorf("the Go peer had go.bin as %q", history)
	}
	p.wantOnce(2)
}

// Requirement "Own items after a reload", with a page that is reloaded while it
// sends.
func TestEndToEndReloadOfSender(t *testing.T) {
	roles(t, func(t *testing.T, browserIsHost bool) {
		p := newLossPair(t, startChrome(t))
		code := p.connect(browserIsHost)
		p.addInPage("done.bin", reloadDone, browserSeed)
		p.peer.engine.Pull(p.peer.waitOffer("done.bin").ID)
		p.waitInPage("done.bin", "delivered")

		p.net.quota.Store(lossFile * 5 / 8)
		p.addInPage("browser.bin", lossFile, browserSeed)
		p.addInPage("later.bin", reloadDone, browserSeed)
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
		waitEventFrom(p.peer, at.peer, "browser.bin as gone", func(e transfer.OfferRemoved) bool { return e.ID == first.ID })

		for name, size := range map[string]int64{"done.bin": reloadDone, "browser.bin": lossFile, "later.bin": reloadDone} {
			p.addInPage(name, size, browserSeed)
		}
		// The Go peer has the finished one, and says so without a pull.
		p.waitInPage("done.bin", "delivered")
		again := waitEventFrom(p.peer, at.peer, "browser.bin again", func(e transfer.OfferReceived) bool { return e.Name == "browser.bin" })
		if again.ID == first.ID || again.Held <= 0 || again.Held >= lossFile {
			t.Errorf("the file is offered again as %+v, want another id and a part of it as held", again)
		}
		later := waitEventFrom(p.peer, at.peer, "later.bin again", func(e transfer.OfferReceived) bool { return e.Name == "later.bin" })
		if later.Held != 0 {
			t.Errorf("%d bytes of later.bin are held", later.Held)
		}
		p.page.want(`tab.links.at(-1).sent`, "0")
		p.peer.engine.Pull(again.ID, later.ID)
		p.waitInPage("browser.bin", "delivered")
		p.waitInPage("later.bin", "delivered")
		p.wantOffsets("browser.bin", again.Held)
		p.wantOffsets("done.bin")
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
