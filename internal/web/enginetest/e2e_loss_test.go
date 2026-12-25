package enginetest_test

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

// lossFile is the size of the files that are on their way when a link is lost.
const lossFile = 32 << 20

// lossPair is an enginePair whose clients meet over a lossNet. Both can change
// during a test.
type lossPair struct {
	enginePair
	net     *lossNet
	profile *enginetest.Profile
	browser *enginetest.Browser
	sources map[string]string // the paths of the files of the Go peer
}

func newLossPair(t *testing.T) *lossPair {
	t.Helper()
	n := newLossNet(t)
	profile := enginetest.NewProfile(t)
	p := &lossPair{net: n, profile: profile, browser: profile.Start(t), sources: map[string]string{}}
	p.enginePair = enginePair{t: t, server: n.server}
	p.startPeer(t.TempDir())
	p.page = feedTab{p.browser.Open(t, n.server.URL+enginetest.AssetPath+"test/engineLoss.html"), t}
	p.page.Timeout = endToEndTimeout
	t.Cleanup(func() { p.page.Close() })
	p.page.Wait(t, `globalThis.tab?.last("resetEnd")`)
	p.logDownloads()
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		t.Logf("last events of the Go peer:\n%s", p.peer.lastEvents(25))
		p.page.Timeout = 10 * time.Second
		t.Logf("last events of the browser:\n%s", enginetest.Eval[string](t, p.page.Page, `[
			...tab.seen.filter(({type}) => type !== "progress").slice(-25), tab.last("progress"), tab.content, {clicks: tab.clicks},
			...tab.links.map(({connection, pulls, received, sent}) => ({state: connection.connectionState, pulls, received, sent})),
		].map((event) => JSON.stringify(event)).join("\n")`))
	})
	return p
}

// logDownloads logs what the browser tells of its downloads when the test fails.
func (p *lossPair) logDownloads() {
	p.t.Helper()
	var mu sync.Mutex
	var lines []string
	err := chromedp.ListenBrowser(p.page.Context(), func(ev any) {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now().Format("05.000")
		switch ev := ev.(type) {
		case *browser.EventDownloadWillBegin:
			lines = append(lines, fmt.Sprintf("%s begins %+v", now, *ev))
		case *browser.EventDownloadProgress:
			if ev.State != browser.DownloadProgressStateInProgress {
				lines = append(lines, fmt.Sprintf("%s ends %+v", now, *ev))
			}
		}
	})
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		if p.t.Failed() {
			p.t.Logf("downloads:\n%s", strings.Join(lines, "\n"))
		}
	})
}

// startPeer starts the Go peer without a session.
func (p *lossPair) startPeer(dir string) {
	p.t.Helper()
	p.peer = newGoPeer(p.t, p.server, dir)
	p.peer.url = strings.TrimSuffix(p.peer.url, "/ws") + "/native"
}

// restartPeer ends the Go peer as if it had been killed, and starts one with the
// same folder that restores the session. add offers its files again before.
func (p *lossPair) restartPeer(add func()) {
	p.t.Helper()
	p.net.native.silence()
	p.net.cut()
	kept, _ := p.net.native.session()
	p.peer.close()
	p.startPeer(p.peer.dir)
	add()
	p.peer.session = rtc.Restore(p.peer.config(), kept)
}

// source makes a file for the Go peer. addSource offers it, also again.
func (p *lossPair) source(name string, size, seed int64) {
	p.t.Helper()
	path := filepath.Join(p.t.TempDir(), name)
	file, err := os.Create(path)
	if err != nil {
		p.t.Fatal(err)
	}
	_, err = io.Copy(file, testContent(size, seed))
	if err := errors.Join(err, file.Close()); err != nil {
		p.t.Fatal(err)
	}
	p.sources[name] = path
}

func (p *lossPair) addSource(name string) transfer.OwnItem {
	p.t.Helper()
	addedID := p.peer.engine.AddFile(p.sources[name])
	item, _ := waitEvent(p.peer, "the own item "+name, func(e transfer.OwnItem) bool { return e.AddedID == addedID })
	return item
}

// pullInPage pulls a file of the Go peer in the page.
func (p *lossPair) pullInPage(name string) {
	p.t.Helper()
	p.page.Wait(p.t, fmt.Sprintf(`tab.offers(%q).every(Boolean)`, name))
	p.page.run(fmt.Sprintf(`tab.send("pull", {ids: tab.offers(%q)})`, name))
}

// startBoth sends a file in each direction, which the network holds in the
// middle, and returns when a good part of both has arrived.
func (p *lossPair) startBoth(fromBrowser, fromGo string) {
	p.t.Helper()
	p.net.quota.Store(lossFile * 5 / 8)
	p.source(fromGo, lossFile, goSeed)
	p.addSource(fromGo)
	p.page.addGenerated(fromBrowser, lossFile, browserSeed)
	offer := p.peer.waitOffer(fromBrowser)
	p.peer.engine.Pull(offer.ID)
	p.pullInPage(fromGo)
	waitEvent(p.peer, "an eighth of "+fromBrowser, func(e transfer.Progress) bool {
		return e.ID == offer.ID && e.Bytes > lossFile/8
	})
	p.page.Wait(p.t, fmt.Sprintf(`tab.last("progress", {id: tab.offers(%q)[0]})?.bytes > %d`, fromGo, lossFile/8))
}

// lossMark is a moment in the events of both sides.
type lossMark struct{ page, peer int }

func (p *lossPair) mark() lossMark {
	p.t.Helper()
	return lossMark{enginetest.Eval[int](p.t, p.page.Page, `tab.seen.length`), p.peer.count()}
}

func (p *goPeer) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.events)
}

// lossWait is waitEvent for the events from a moment on.
func lossWait[E any](p *goPeer, from int, what string, match func(E) bool) E {
	p.t.Helper()
	limit := time.After(endToEndTimeout)
	for {
		p.mu.Lock()
		events, changed := p.events, p.changed
		p.mu.Unlock()
		for ; from < len(events); from++ {
			if e, ok := events[from].event.(E); ok && match(e) {
				return e
			}
		}
		select {
		case <-changed:
		case <-limit:
			p.t.Fatalf("the Go peer did not report %s within %v", what, endToEndTimeout)
		}
	}
}

// wantLinks waits until both sides are connected again after the mark, and checks
// that both reported the loss first and what they take the other one for.
func (p *lossPair) wantLinks(from lossMark, inPage, inPeer string) {
	p.t.Helper()
	const connected = `tab.seen.slice(%d).findLast(({type}) => type === "linkState")?.state === "connected"`
	lossWait(p.peer, from.peer, "a new link", func(e rtc.LinkState) bool { return e.State == rtc.LinkConnected })
	p.page.Wait(p.t, fmt.Sprintf(connected, from.page))

	p.peer.mu.Lock()
	var states []string
	for _, e := range p.peer.events[from.peer:] {
		if link, ok := e.event.(rtc.LinkState); ok {
			states = append(states, strings.TrimSpace(link.State+" "+link.Peer))
		}
	}
	p.peer.mu.Unlock()
	pageStates := enginetest.Eval[[]string](p.t, p.page.Page, fmt.Sprintf(`tab.seen.slice(%d)
		.filter(({type}) => type === "linkState").map(({state, peer = ""}) => (state + " " + peer).trim())`, from.page))
	p.t.Logf("links in the browser %q, of the Go peer %q", pageStates, states)
	for side, c := range map[string]struct {
		states []string
		want   string
	}{"browser": {pageStates, inPage}, "Go peer": {states, inPeer}} {
		if c.states[0] != rtc.LinkReconnecting || c.states[len(c.states)-1] != "connected "+c.want {
			p.t.Errorf("the %s reported %q, want reconnecting first and connected %s last", side, c.states, c.want)
		}
	}
}

// wantResumed checks the offsets of the pulls of a file: 0, and then one more
// between the start and the end.
func (p *lossPair) wantResumed(name string, size int64) {
	p.t.Helper()
	offsets := enginetest.Eval[[]int64](p.t, p.page.Page, fmt.Sprintf(`tab.offsets(%q)`, name))
	p.t.Logf("%s was pulled with the offsets %d of %d", name, offsets, size)
	if len(offsets) != 2 || offsets[0] != 0 || offsets[1] <= 0 || offsets[1] >= size {
		p.t.Errorf("%s was pulled with the offsets %d, want 0 and one inside of %d bytes", name, offsets, size)
	}
}

// waitInPage waits until the page has the last item with this name in a state.
func (p *lossPair) waitInPage(name string, state transfer.State) {
	p.t.Helper()
	p.page.Wait(p.t, fmt.Sprintf(`Object.values(tab.items()).findLast(({name}) => name === %q)?.state === %q`, name, state))
}

// wantBoth waits until both files are complete on both sides, and checks their
// content.
func (p *lossPair) wantBoth(fromBrowser, fromGo string, size int64) {
	p.t.Helper()
	p.waitInPage(fromBrowser, transfer.StateDelivered)
	p.waitInPage(fromGo, transfer.StateDone)
	wantContent(p.t, filepath.Join(p.peer.dir, fromBrowser), size, browserSeed)
	p.wantDownload(fromGo, size)
}

func (p *lossPair) wantDownload(name string, size int64) {
	p.t.Helper()
	download := p.browser.Download(p.t)
	if download.Name != name {
		p.t.Errorf("the browser saved %q, want %q", download.Name, name)
	}
	wantContent(p.t, download.Path, size, goSeed)
}

// wantOnce checks that the clients agree, and that these are all files that each
// side has: no copies, and nothing left of the unfinished ones.
func (p *lossPair) wantOnce(inPeer []string, downloads int) {
	p.t.Helper()
	items := p.wantAgreement()
	var want []string
	if len(inPeer) > 0 {
		want = append(want, "delivered")
	}
	if downloads > 0 {
		want = append(want, "done")
	}
	if got := states(items); len(items) != len(inPeer)+downloads || !slices.Equal(got, want) {
		p.t.Errorf("%d items in the states %q, want %q: %+v", len(items), got, want, items)
	}
	p.wantOnceAtPeer(inPeer...)
	saved, err := os.ReadDir(p.profile.Downloads)
	if err != nil {
		p.t.Fatal(err)
	}
	if len(saved) != downloads {
		p.t.Errorf("the browser saved %d files, want %d", len(saved), downloads)
		for _, entry := range saved {
			info, err := entry.Info()
			if err != nil {
				p.t.Error(err)
				continue
			}
			p.t.Logf("%s with %d bytes of %s", entry.Name(), info.Size(), info.ModTime().Format("05.000"))
		}
	}
}

// wantOnceAtPeer checks that these are all files in the folder of the Go peer.
func (p *lossPair) wantOnceAtPeer(want ...string) {
	p.t.Helper()
	var files []string
	err := filepath.WalkDir(p.peer.dir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			name, _ := filepath.Rel(p.peer.dir, path)
			files = append(files, filepath.ToSlash(name))
		}
		return err
	})
	if err != nil {
		p.t.Fatal(err)
	}
	if !slices.Equal(files, want) {
		p.t.Errorf("the Go peer has the files %q, want %q", files, want)
	}
}

// allowServerDown takes the problems of a page whose server was away.
func (p *lossPair) allowServerDown() {
	p.t.Helper()
	expected := regexp.MustCompile(`^request failed: ws://[^/]*/ws: `)
	for _, problem := range p.browser.Problems() {
		if !expected.MatchString(problem) {
			p.t.Error(problem)
		}
	}
}

// The link is lost while a file is on its way in each direction: closed by the
// page without a word, or dead for both sides because no packet arrives.
func TestEndToEndLossOfLink(t *testing.T) {
	for name, cut := range map[string]func(p *lossPair){
		"closed by the page": func(p *lossPair) {
			p.page.run(`tab.cutLink()`)
			p.net.quota.Store(0)
		},
		"silent network": func(p *lossPair) { p.net.cut() },
	} {
		t.Run(name, func(t *testing.T) {
			roles(t, func(t *testing.T, browserIsHost bool) {
				p := newLossPair(t)
				p.connect(browserIsHost)
				p.startBoth("browser.bin", "go.bin")
				at := p.mark()
				cut(p)
				p.wantLinks(at, transfer.PeerReturned, transfer.PeerReturned)
				p.wantBoth("browser.bin", "go.bin", lossFile)
				p.wantResumed("browser.bin", lossFile)
				p.wantResumed("go.bin", lossFile)
				p.wantOnce([]string{"browser.bin"}, 1)
			})
		})
	}
}

// serverDown stops the signaling server while a file is on its way in each
// direction, starts it with a hub, and waits until both sides are back. The link
// and its transfers go on.
func (p *lossPair) serverDown(hub *signaling.Hub) {
	p.t.Helper()
	p.source("go.bin", bigFile, goSeed)
	p.addSource("go.bin")
	p.page.addGenerated("browser.bin", bigFile, browserSeed)
	offer := p.peer.waitOffer("browser.bin")
	p.peer.engine.Pull(offer.ID)
	p.pullInPage("go.bin")
	p.peer.waitReceived(offer.ID, transfer.StateReceiving)
	p.page.Wait(p.t, `tab.last("receivedState")?.state === "receiving"`)
	at := p.mark()
	p.net.stopHub()
	for _, state := range []string{rtc.ServerDisconnected, rtc.ServerConnected} {
		lossWait(p.peer, at.peer, "the server as "+state, func(e rtc.Server) bool { return e.State == state })
		p.page.Wait(p.t, fmt.Sprintf(`tab.seen.slice(%d).some(({type, state}) => type === "server" && state === %q)`, at.page, state))
		if state == rtc.ServerDisconnected {
			for name, state := range map[string]transfer.State{"browser.bin": transfer.StateSending, "go.bin": transfer.StateReceiving} {
				p.page.want(fmt.Sprintf(`Object.values(tab.items()).find(({name}) => name === %q).state`, name), strconv.Quote(string(state)))
			}
			p.net.startHub(hub)
		}
	}
	p.wantBoth("browser.bin", "go.bin", bigFile)
	for _, name := range []string{"browser.bin", "go.bin"} {
		p.page.want(fmt.Sprintf(`tab.offsets(%q)`, name), "[0]")
	}
	p.page.want(`tab.links.length`, "1")
	p.page.want(fmt.Sprintf(`tab.seen.slice(%d).filter(({type}) => type === "linkState")`, at.page), "[]")
	p.allowServerDown()
}

// The signaling server is away for a while and still knows its codes. Both sides
// are paired again, and a later loss of the link is repaired.
func TestEndToEndLossOfServer(t *testing.T) {
	roles(t, func(t *testing.T, browserIsHost bool) {
		p := newLossPair(t)
		hub := newLossHub()
		p.net.stopHub()
		p.net.startHub(hub)
		code := p.connect(browserIsHost)
		p.serverDown(hub)
		p.net.page.waitPaired(t, 2)
		p.net.native.waitPaired(t, 2)
		if kept, _ := p.net.native.session(); kept.Code != code {
			t.Errorf("the code is %s after the restart, want %s", kept.Code, code)
		}
		p.page.want(`tab.links.length`, "1") // The pairing alone makes no new link.

		p.startBoth("browser2.bin", "go2.bin")
		at := p.mark()
		p.net.cut()
		p.wantLinks(at, transfer.PeerReturned, transfer.PeerReturned)
		p.wantBoth("browser2.bin", "go2.bin", lossFile)
		p.wantResumed("browser2.bin", lossFile)
		p.wantResumed("go2.bin", lossFile)
		p.wantOnce([]string{"browser.bin", "browser2.bin"}, 2)
		p.allowServerDown()
	})
}

// The signaling server is restarted and has lost its codes, so the host gets
// another one (v2-signaling-server, design.md, "Risks"). The transfers go on. When
// the link is lost later, the session of the guest ends as lost: "Join after a
// refused code". Its user joins the new code, and the transfers continue.
func TestEndToEndLossOfServerWithItsCodes(t *testing.T) {
	roles(t, func(t *testing.T, browserIsHost bool) {
		p := newLossPair(t)
		old := p.connect(browserIsHost)
		p.serverDown(newLossHub())
		var code string
		if browserIsHost {
			p.page.Wait(t, fmt.Sprintf(`tab.last("code").code !== %q`, old))
			code = enginetest.Eval[string](t, p.page.Page, `tab.last("code").code`)
		} else {
			event, _ := waitEvent(p.peer, "another code", func(e rtc.Code) bool { return e.Code != old })
			code = event.Code
		}

		p.startBoth("browser2.bin", "go2.bin")
		at := p.mark()
		p.net.cut()
		if browserIsHost {
			p.peer.waitDone()
			ended, _ := waitEvent(p.peer, "the end of the session", func(rtc.SessionEnded) bool { return true })
			if ended.Outcome != rtc.OutcomeLost {
				t.Errorf("the session of the guest ended with %+v", ended)
			}
			p.peer.join(code)
		} else {
			p.page.Wait(t, `tab.last("sessionEnded")`)
			p.page.want(`tab.last("sessionEnded").outcome`, `"lost"`)
			p.page.run(fmt.Sprintf(`tab.send("join", {code: %q})`, code))
		}
		p.wantLinks(at, transfer.PeerReturned, transfer.PeerReturned)
		p.wantBoth("browser2.bin", "go2.bin", lossFile)
		p.wantResumed("browser2.bin", lossFile)
		p.wantResumed("go2.bin", lossFile)
		p.wantOnce([]string{"browser.bin", "browser2.bin"}, 2)
		p.allowServerDown()
	})
}

// The Go peer is killed while a file is on its way in each direction, and runs
// again with the same folder and the kept session. As the sender it adds its file
// again, which the browser continues by itself. As the receiver it has lost its
// list, so its user pulls again: "Receiver without its earlier state".
func TestEndToEndLossOfGoPeer(t *testing.T) {
	roles(t, func(t *testing.T, browserIsHost bool) {
		p := newLossPair(t)
		p.connect(browserIsHost)
		p.startBoth("browser.bin", "go.bin")
		before := enginetest.Eval[string](t, p.page.Page, `tab.offers("go.bin")[0]`)
		at := p.mark()
		p.restartPeer(func() { p.addSource("go.bin") })
		at.peer = 0
		p.wantLinks(at, transfer.PeerRestarted, transfer.PeerNew)
		p.page.Wait(t, fmt.Sprintf(`tab.last("offerReceived", {replaces: %q})`, before))

		offer := p.peer.waitOffer("browser.bin")
		if offer.Held <= 0 || offer.Held >= lossFile {
			t.Errorf("the restarted Go peer holds %d bytes of %d", offer.Held, int64(lossFile))
		}
		p.peer.engine.Pull(offer.ID)
		p.wantBoth("browser.bin", "go.bin", lossFile)
		p.wantResumed("browser.bin", lossFile)
		p.wantResumed("go.bin", lossFile)
		p.page.want(`tab.offsets("browser.bin")[1]`, strconv.FormatInt(offer.Held, 10))
		p.wantOnce([]string{"browser.bin"}, 1)
	})
}

// Scenario "Phone unlocked" of "Session identifier of a page": the page stands
// still, and in the meantime both of its connections die.
func TestEndToEndLossPhoneUnlocked(t *testing.T) {
	roles(t, func(t *testing.T, browserIsHost bool) {
		p := newLossPair(t)
		p.connect(browserIsHost)
		p.startBoth("browser.bin", "go.bin")
		at := p.mark()
		p.page.run(`
			globalThis.longest = 0;
			let last = Date.now();
			setInterval(() => {
				longest = Math.max(longest, Date.now() - last);
				last = Date.now();
			}, 100);`)
		p.setLifecycle(page.SetWebLifecycleStateStateFrozen)
		frozen := time.Now()
		p.net.cut()
		p.net.page.drop()
		lossWait(p.peer, at.peer, "the loss of the link", func(e rtc.LinkState) bool { return e.State == rtc.LinkReconnecting })
		took := time.Since(frozen)
		p.setLifecycle(page.SetWebLifecycleStateStateActive)
		p.wantLinks(at, transfer.PeerReturned, transfer.PeerReturned)
		if longest := enginetest.Eval[int64](t, p.page.Page, `longest`); longest < took.Milliseconds()/2 {
			t.Errorf("the page stood still for %d ms, want about %v", longest, took)
		}
		p.wantBoth("browser.bin", "go.bin", lossFile)
		p.wantResumed("browser.bin", lossFile)
		p.wantResumed("go.bin", lossFile)
		p.wantOnce([]string{"browser.bin"}, 1)
		p.allowServerDown()
	})
}

func (p *lossPair) setLifecycle(state page.SetWebLifecycleStateState) {
	p.t.Helper()
	_, err := chromedp.Call(p.page.Context(), page.SetWebLifecycleState, page.SetWebLifecycleStateParams{State: state})
	if err != nil {
		p.t.Fatalf("set the page %s: %v", state, err)
	}
}
