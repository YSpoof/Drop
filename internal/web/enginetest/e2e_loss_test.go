package enginetest_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/transfer"
)

// lossFile is the size of the files that are on their way when a link is lost.
const lossFile = 32 << 20

// lossServerFile is the size of those that are on their way when the signaling
// server stops.
const lossServerFile = 48 << 20

// lossPair is an enginePair whose clients meet over a lossNet. The Go peer can
// change during a test.
type lossPair struct {
	*enginePair
	net     *lossNet
	sources map[string]string // the paths of the files of the Go peer
	begun   []string          // the downloads that the browser must have
}

func newLossPair(t *testing.T, b testBrowser) *lossPair {
	t.Helper()
	n := newLossNet(t)
	p := &lossPair{net: n, sources: map[string]string{}}
	p.enginePair = newEnginePairOn(t, b, n.server, "engineLoss.html")
	p.useProxy()
	return p
}

// useProxy leads the signaling of the Go peer through the lossNet.
func (p *lossPair) useProxy() { p.peer.url = strings.TrimSuffix(p.peer.url, "/ws") + "/native" }

// restartPeer ends the Go peer as if it had been killed, and starts one with the
// same folder that restores the session. add offers its files again before.
func (p *lossPair) restartPeer(add func()) {
	p.t.Helper()
	p.net.native.silence()
	p.net.cut()
	kept, _ := p.net.native.session()
	p.peer.close()
	p.peer = newGoPeer(p.t, p.server, p.peer.dir)
	p.useProxy()
	add()
	p.peer.session = rtc.Restore(p.peer.config(), kept)
}

// source makes a file for the Go peer and offers it. addSource offers it again.
func (p *lossPair) source(name string, size int64) transfer.OwnItem {
	p.t.Helper()
	p.sources[name] = generatedFile(p.t, name, size, goSeed)
	return p.addSource(name)
}

func (p *lossPair) addSource(name string) transfer.OwnItem {
	p.t.Helper()
	return p.peer.addFile(p.sources[name])
}

// startReceiving lets the page pull a file, which the network holds in the middle,
// and each file behind it with a command of its own. It returns when a good part of
// the first one has arrived. The files are offered before, because the network then
// holds later offers too.
func (p *lossPair) startReceiving(name string, behind ...string) {
	p.t.Helper()
	p.offered(append(behind, name)...)
	p.net.quota.Store(lossFile * 5 / 8)
	p.pull(name)
	for _, next := range behind {
		p.pull(next)
	}
	p.page.Wait(p.t, fmt.Sprintf(`tab.stateOf(%q) === "receiving" && tab.last("progress", {id: tab.offers(%[1]q)[0]})?.bytes > %d`, name, lossFile/8))
	p.waitRunning(name)
}

// startBoth sends a file in each direction, which the network holds in the
// middle, and returns when a good part of both has arrived.
func (p *lossPair) startBoth(fromBrowser, fromGo string, behind ...string) (own transfer.OwnItem) {
	p.t.Helper()
	own = p.source(fromGo, lossFile)
	p.addInPage(fromBrowser, lossFile, browserSeed)
	offer := p.peer.waitOffer(fromBrowser)
	p.offered(fromGo)
	p.net.quota.Store(lossFile * 5 / 8)
	p.peer.engine.Pull(offer.ID)
	p.startReceiving(fromGo, behind...)
	waitEvent(p.peer, "an eighth of "+fromBrowser, func(e transfer.Progress) bool {
		return e.ID == offer.ID && e.Bytes > lossFile/8
	})
	return own
}

// lossMark is a moment in the events of both sides.
type lossMark struct{ page, peer int }

func (p *lossPair) mark() lossMark {
	p.t.Helper()
	return lossMark{value[int](p.t, p.page, `tab.seen.length`), p.peer.count()}
}

// wantLinks waits until both sides are connected again after the mark, and checks
// that both reported the loss first and what they take the other one for.
func (p *lossPair) wantLinks(from lossMark, inPage, inPeer string) {
	p.t.Helper()
	const connected = `tab.seen.slice(%d).findLast(({type}) => type === "linkState")?.state === "connected"`
	waitEventFrom(p.peer, from.peer, "a new link", func(e rtc.LinkState) bool { return e.State == rtc.LinkConnected })
	p.page.Wait(p.t, fmt.Sprintf(connected, from.page))

	p.peer.mu.Lock()
	var states []string
	for _, e := range p.peer.events[from.peer:] {
		if link, ok := e.event.(rtc.LinkState); ok {
			states = append(states, strings.TrimSpace(link.State+" "+link.Peer))
		}
	}
	p.peer.mu.Unlock()
	pageStates := value[[]string](p.t, p.page, fmt.Sprintf(`tab.seen.slice(%d)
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

// wantOffsets checks the offsets of all pulls of a file.
func (p *lossPair) wantOffsets(name string, want ...int64) {
	p.t.Helper()
	if got := value[[]int64](p.t, p.page, fmt.Sprintf(`tab.offsets(%q)`, name)); !slices.Equal(got, want) {
		p.t.Errorf("%s was pulled with the offsets %d, want %d", name, got, want)
	}
}

// wantResumed waits until the Go peer has a file of the browser, and checks that
// it was pulled twice: from its start, and then from a place inside of it.
func (p *lossPair) wantResumed(name string) {
	p.t.Helper()
	p.waitInPage(name, "delivered")
	wantContent(p.t, filepath.Join(p.peer.dir, name), lossFile, browserSeed)
	offsets := value[[]int64](p.t, p.page, fmt.Sprintf(`tab.offsets(%q)`, name))
	p.t.Logf("%s was pulled with the offsets %d of %d", name, offsets, int64(lossFile))
	if len(offsets) != 2 || offsets[0] != 0 || offsets[1] <= 0 || offsets[1] >= lossFile {
		p.t.Errorf("%s was pulled with the offsets %d, want 0 and one inside of %d bytes", name, offsets, int64(lossFile))
	}
}

// wantDownloads adds downloads to those that the browser must have, waits for
// them, and returns the path of the last one.
func (p *lossPair) wantDownloads(added ...string) string {
	p.t.Helper()
	p.begun = append(p.begun, added...)
	paths := p.wantSaved(p.begun...)
	return paths[len(paths)-1]
}

// wantInterrupted waits until the page has files as interrupted, and checks that
// it does not pull one of them again by itself.
func (p *lossPair) wantInterrupted(files ...transfer.OwnItem) {
	p.t.Helper()
	pulls := func(name string) []int64 {
		p.t.Helper()
		return value[[]int64](p.t, p.page, fmt.Sprintf(`tab.offsets(%q)`, name))
	}
	before := map[string][]int64{}
	for _, file := range files {
		p.waitInPage(file.Name, "available interrupted")
		before[file.Name] = pulls(file.Name)
	}
	p.stayQuiet()
	for _, file := range files {
		if now := pulls(file.Name); !slices.Equal(now, before[file.Name]) {
			p.t.Errorf("%s was pulled again by itself: %d, before %d", file.Name, now, before[file.Name])
		}
		p.waitInPage(file.Name, "available interrupted")
		history := p.peer.ownHistory(file.ID, 0)
		isFailed := func(state string) bool { return strings.HasPrefix(state, "failed") }
		if len(history) > 0 && history[len(history)-1] != "offered" || slices.ContainsFunc(history, isFailed) {
			p.t.Errorf("the Go peer had %s as %q, want offered at last and never failed", file.Name, history)
		}
	}
}

// receiveAgain lets the user pull an interrupted file, which starts from 0 again.
func (p *lossPair) receiveAgain(name string, size int64) {
	p.t.Helper()
	p.pull(name)
	p.waitInPage(name, "done")
	offsets := value[[]int64](p.t, p.page, fmt.Sprintf(`tab.offsets(%q)`, name))
	if offsets[len(offsets)-1] != 0 {
		p.t.Errorf("%s was pulled with the offsets %d, want 0 at last", name, offsets)
	}
	wantContent(p.t, p.wantDownloads(name+" completed"), size, goSeed)
}

// wantOnce checks that the clients agree that everything is complete, and that
// these are all files that each side has: no copies, and nothing left of the
// unfinished ones.
func (p *lossPair) wantOnce(received int, inPeer ...string) {
	p.t.Helper()
	var want []string
	if len(inPeer) > 0 {
		want = append(want, "delivered")
	}
	if received > 0 {
		want = append(want, "done")
	}
	p.wantStates(received+len(inPeer), want...)
	p.wantOnceAtPeer(inPeer...)
	p.wantDownloads()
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
	expected := regexp.MustCompile(`^request failed: ws://[^/]*/ws: |^download canceled: `)
	for _, problem := range p.browser.(*chromeBrowser).Problems() {
		if !expected.MatchString(problem) {
			p.t.Error(problem)
		}
	}
}

// lossCuts are the ways to lose a link: closed by the page without a word, or
// dead for both sides because no packet arrives.
var lossCuts = map[string]func(p *lossPair){
	"closed by the page": func(p *lossPair) {
		p.page.run(`tab.cutLink()`)
		p.net.quota.Store(0)
	},
	"silent network": func(p *lossPair) { p.net.cut() },
}

// Requirement "Lost link and pulled files": the link is lost while a file is on
// its way in each direction, and two more were pulled that had not begun.
func TestEndToEndLossOfLink(t *testing.T) {
	t.Run("chrome", func(t *testing.T) {
		for name, cut := range lossCuts {
			t.Run(name, func(t *testing.T) {
				roles(t, func(t *testing.T, browserIsHost bool) { testLossOfLink(t, startChrome(t), browserIsHost, cut) })
			})
		}
	})
	t.Run("firefox", func(t *testing.T) { testLossOfLink(t, startFirefox(t), false, lossCuts["silent network"]) })
}

func testLossOfLink(t *testing.T, b testBrowser, browserIsHost bool, cut func(p *lossPair)) {
	p := newLossPair(t, b)
	p.connect(browserIsHost)
	second, third := p.source("second.bin", smallFile), p.source("third.bin", smallFile)
	first := p.startBoth("browser.bin", "go.bin", "second.bin", "third.bin")
	p.peer.waitOwn(third.ID, transfer.StateQueued)
	p.page.run(`tab.send("setAutoDownload", {on: true})`)
	at := p.mark()
	cut(p)
	p.wantLinks(at, transfer.PeerReturned, transfer.PeerReturned)
	p.wantInterrupted(first, second, third)
	p.wantOffsets("go.bin", 0)
	p.wantOffsets("second.bin", 0)
	p.wantOffsets("third.bin", 0)
	p.wantDownloads("go.bin cut")
	p.wantResumed("browser.bin")

	// Automatic download is on: it takes what was never pulled.
	p.source("new.bin", smallFile)
	p.waitInPage("new.bin", "done")
	wantContent(t, p.wantDownloads("new.bin completed"), smallFile, goSeed)
	p.receiveAgain("go.bin", lossFile)
	p.receiveAgain("third.bin", smallFile)
	p.receiveAgain("second.bin", smallFile)
	p.wantOnce(4, "browser.bin")
}

// Scenario "Link lost during a zip" of "Zip that fails": the first of three files
// has arrived completely.
func TestEndToEndLossOfLinkInZip(t *testing.T) {
	inEachBrowser(t, func(t *testing.T, b testBrowser) {
		p := newLossPair(t, b)
		p.connect(false)
		const size = lossFile / 2
		names := []string{"a.bin", "b.bin", "c.bin"}
		var items []transfer.OwnItem
		for _, name := range names {
			items = append(items, p.source(name, size))
		}
		p.net.quota.Store(size * 3 / 2)
		p.pull(names...)
		p.peer.waitOwn(items[0].ID, transfer.StateSent)
		p.page.Wait(t, `tab.last("progress", {id: tab.offers("b.bin")[0]})?.bytes > 0`)
		p.waitDownloads(1)
		p.page.run(`tab.send("setAutoDownload", {on: true})`)
		at := p.mark()
		p.net.cut()
		p.wantLinks(at, transfer.PeerReturned, transfer.PeerReturned)
		p.wantInterrupted(items...)
		for _, name := range names {
			p.wantOffsets(name, 0)
		}
		p.wantDownloads(p.browser.saved(t)[0].Name + " cut")

		p.pull(names...)
		want := map[string]string{}
		for _, name := range names {
			p.waitInPage(name, "done")
			p.wantOffsets(name, 0, 0)
			want[name] = hashOf(t, testContent(size, goSeed))
		}
		wantZipHashes(t, p.wantDownloads(p.browser.saved(t)[1].Name+" completed"), want)
		p.wantOnce(3)
	})
}

// Scenario "Link lost during the second download" of "Second download that ends
// early", and "Link lost during the second pull" of "Delivered item pulled again".
func TestEndToEndLossOfLinkInSecondDownload(t *testing.T) {
	inEachBrowser(t, func(t *testing.T, b testBrowser) {
		p := newLossPair(t, b)
		p.connect(false)
		own := p.source("go.bin", lossFile)
		p.pull("go.bin")
		p.peer.waitOwn(own.ID, transfer.StateDelivered)
		p.waitInPage("go.bin", "done")
		wantContent(t, p.wantDownloads("go.bin completed"), lossFile, goSeed)

		at := p.mark()
		arrived := value[int64](t, p.page, `tab.content.arrived`)
		p.net.quota.Store(lossFile * 5 / 8)
		p.pull("go.bin")
		p.waitDownloads(2)
		p.page.Wait(t, fmt.Sprintf(`tab.content.arrived > %d`, arrived+lossFile/8))
		p.page.run(`tab.send("setAutoDownload", {on: true})`)
		p.net.cut()
		p.wantLinks(at, transfer.PeerReturned, transfer.PeerReturned)
		p.wantDownloads("go.bin cut")
		p.stayQuiet()
		// Not offered any more, so the action is gone and the item is not.
		p.pull("go.bin")
		p.page.want(`Object.values(tab.items()).map(({state, reason, again}) => [state, reason, again])`, `[["done","interrupted",false]]`)
		p.page.want(`tab.last("offerRemoved") ?? null`, "null")
		p.wantOffsets("go.bin", 0, 0)
		p.peer.wantOwnHistory(own, at.peer, "queued", "sending", "delivered")
		p.wantStates(1, "done interrupted")
		p.wantDownloads()
	})
}

// Scenario "Link lost after the last byte" of "Lost link and pulled files". The
// browser gets the last part of the file before or after the peer has returned.
func TestEndToEndLossOfLinkAfterLastByte(t *testing.T) {
	b := startChrome(t)
	for name, isLate := range map[string]bool{"taken without a link": false, "taken after the return": true} {
		t.Run(name, func(t *testing.T) {
			p := newLossPair(t, b)
			hub := newLossHub()
			p.net.stopHub()
			p.net.startHub(hub)
			p.connect(false)
			own := p.source("go.bin", 4*smallFile)
			p.page.run(`tab.holdEnds()`)
			p.pull("go.bin")
			p.page.Wait(t, `tab.held.length === 1`)
			p.peer.waitOwn(own.ID, transfer.StateSent)
			at := p.mark()
			if !isLate {
				p.net.stopHub() // Without it no new link opens.
			}
			p.net.cut()
			if !isLate {
				p.page.Wait(t, `tab.last("linkState").state === "reconnecting"`)
				p.page.run(`tab.releaseEnds()`)
				p.waitInPage("go.bin", "done")
				p.page.want(`Object.values(tab.items())[0].again`, "false")
				p.net.startHub(hub)
			}
			p.wantLinks(at, transfer.PeerReturned, transfer.PeerReturned)
			if isLate {
				p.waitInPage("go.bin", "receiving")
				p.page.run(`tab.releaseEnds()`)
				p.waitInPage("go.bin", "done")
			}
			waitEventFrom(p.peer, at.peer, "go.bin as delivered", func(e transfer.OwnState) bool {
				return e.ID == own.ID && e.State == transfer.StateDelivered
			})
			p.peer.wantOwnHistory(own, at.peer, "offered", "delivered")
			wantContent(t, p.wantDownloads("go.bin completed"), 4*smallFile, goSeed)
			p.wantOffsets("go.bin", 0)
			p.page.want(`tab.links.at(-1).received`, "0")
			p.page.want(`Object.values(tab.items())[0].again`, "true")
			p.wantOnce(1)
			p.allowServerDown()
		})
	}
}

// serverDown stops the signaling server while a file is on its way in each
// direction, starts it with a hub, and waits until both sides are back. The link
// and its transfers go on.
func (p *lossPair) serverDown(hub *signaling.Hub) {
	p.t.Helper()
	p.source("go.bin", lossServerFile)
	p.addInPage("browser.bin", lossServerFile, browserSeed)
	offer := p.peer.waitOffer("browser.bin")
	p.peer.engine.Pull(offer.ID)
	p.pull("go.bin")
	p.peer.waitReceived(offer.ID, transfer.StateReceiving)
	p.waitInPage("go.bin", "receiving")
	at := p.mark()
	p.net.stopHub()
	for _, state := range []string{rtc.ServerDisconnected, rtc.ServerConnected} {
		waitEventFrom(p.peer, at.peer, "the server as "+state, func(e rtc.Server) bool { return e.State == state })
		p.page.Wait(p.t, fmt.Sprintf(`tab.seen.slice(%d).some(({type, state}) => type === "server" && state === %q)`, at.page, state))
		if state == rtc.ServerDisconnected {
			p.page.want(`[tab.stateOf("browser.bin"), tab.stateOf("go.bin")]`, `["sending","receiving"]`)
			p.net.startHub(hub)
		}
	}
	p.waitInPage("browser.bin", "delivered")
	wantContent(p.t, filepath.Join(p.peer.dir, "browser.bin"), lossServerFile, browserSeed)
	p.waitInPage("go.bin", "done")
	wantContent(p.t, p.wantDownloads("go.bin completed"), lossServerFile, goSeed)
	p.wantOffsets("browser.bin", 0)
	p.wantOffsets("go.bin", 0)
	p.page.want(`tab.links.length`, "1")
	p.page.want(fmt.Sprintf(`tab.seen.slice(%d).filter(({type}) => type === "linkState")`, at.page), "[]")
	p.allowServerDown()
}

// loseLinkAfterServerDown loses the link in the middle of two more files.
func (p *lossPair) loseLinkAfterServerDown(rejoin func()) {
	p.t.Helper()
	second := p.startBoth("browser2.bin", "go2.bin")
	at := p.mark()
	p.net.cut()
	rejoin()
	p.wantLinks(at, transfer.PeerReturned, transfer.PeerReturned)
	p.wantInterrupted(second)
	p.wantDownloads("go2.bin cut")
	p.wantResumed("browser2.bin")
	p.receiveAgain("go2.bin", lossFile)
	p.wantOnce(2, "browser.bin", "browser2.bin")
	p.allowServerDown()
}

// The signaling server is away for a while and still knows its codes. Both sides
// are paired again, and a later loss of the link is repaired.
func TestEndToEndLossOfServer(t *testing.T) {
	roles(t, func(t *testing.T, browserIsHost bool) {
		p := newLossPair(t, startChrome(t))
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
		p.loseLinkAfterServerDown(func() {})
	})
}

// The signaling server is restarted and has lost its codes, so the host gets
// another one (v2-signaling-server, design.md, "Risks"). The transfers go on. When
// the link is lost later, the session of the guest ends as lost: "Join after a
// refused code". Its user joins the new code, and the transfer of the browser
// continues. The reason of a session that has ended is not shown for a download
// that the lost link had ended before.
func TestEndToEndLossOfServerWithItsCodes(t *testing.T) {
	roles(t, func(t *testing.T, browserIsHost bool) {
		p := newLossPair(t, startChrome(t))
		old := p.connect(browserIsHost)
		p.serverDown(newLossHub())
		var code string
		if browserIsHost {
			p.page.Wait(t, fmt.Sprintf(`tab.last("code").code !== %q`, old))
			code = value[string](t, p.page, `tab.last("code").code`)
		} else {
			event, _ := waitEvent(p.peer, "another code", func(e rtc.Code) bool { return e.Code != old })
			code = event.Code
		}
		p.loseLinkAfterServerDown(func() {
			if browserIsHost {
				p.peer.waitDone()
				ended, _ := waitEvent(p.peer, "the end of the session", func(rtc.SessionEnded) bool { return true })
				if ended.Outcome != rtc.OutcomeLost {
					t.Errorf("the session of the guest ended with %+v", ended)
				}
				p.peer.join(code)
				return
			}
			p.page.Wait(t, `tab.last("sessionEnded")`)
			p.page.want(`tab.last("sessionEnded").outcome`, `"lost"`)
			p.page.run(fmt.Sprintf(`tab.send("join", {code: %q})`, code))
		})
	})
}

// The Go peer is killed while a file is on its way in each direction, and runs
// again with the same folder and the kept session. As the sender it adds its files
// again: "Sender restarted" of "Interrupted files across a new link" and of
// "Finished file of a restarted sender". As the receiver it has lost its list, so
// its user pulls again: "Receiver without its earlier state".
func TestEndToEndLossOfGoPeer(t *testing.T) {
	roles(t, func(t *testing.T, browserIsHost bool) {
		p := newLossPair(t, startChrome(t))
		p.connect(browserIsHost)
		p.source("done.bin", smallFile)
		p.pull("done.bin")
		p.waitInPage("done.bin", "done")
		p.wantDownloads("done.bin completed")
		p.startBoth("browser.bin", "go.bin")
		p.page.run(`tab.send("setAutoDownload", {on: true})`)
		before := p.offerID("go.bin")
		at := p.mark()
		var done, own transfer.OwnItem
		p.restartPeer(func() { done, own = p.addSource("done.bin"), p.addSource("go.bin") })
		at.peer = 0
		p.wantLinks(at, transfer.PeerRestarted, transfer.PeerNew)
		p.page.Wait(t, fmt.Sprintf(`tab.last("offerReceived", {id: %q, replaces: %q})`, own.ID, before))
		p.wantInterrupted(own)
		p.wantDownloads("go.bin cut")
		p.wantOffsets("go.bin", 0)

		// The finished file is confirmed without its content, and can be had again.
		p.peer.waitOwn(done.ID, transfer.StateDelivered)
		p.peer.wantOwnHistory(done, 0, "delivered")
		p.page.want(`tab.links.at(-1).received`, "0")
		p.waitInPage("done.bin", "done")
		p.page.want(fmt.Sprintf(`tab.items()[%q].again`, done.ID), "true")
		p.wantOffsets("done.bin", 0)

		offer := p.peer.waitOffer("browser.bin")
		if offer.Held <= 0 || offer.Held >= lossFile {
			t.Errorf("the restarted Go peer holds %d bytes of %d", offer.Held, int64(lossFile))
		}
		p.peer.engine.Pull(offer.ID)
		p.wantResumed("browser.bin")
		p.page.want(`tab.offsets("browser.bin")[1]`, strconv.FormatInt(offer.Held, 10))
		p.receiveAgain("go.bin", lossFile)
		p.wantOnce(2, "browser.bin")
	})
}

// Scenario "Phone unlocked" of "Session identifier of a page": the page stands
// still, and in the meantime both of its connections die.
func TestEndToEndLossPhoneUnlocked(t *testing.T) {
	roles(t, func(t *testing.T, browserIsHost bool) {
		p := newLossPair(t, startChrome(t))
		p.connect(browserIsHost)
		own := p.startBoth("browser.bin", "go.bin")
		p.page.run(`tab.send("setAutoDownload", {on: true})`)
		at := p.mark()
		wantStill := p.freeze()
		p.net.cut()
		p.net.page.drop()
		waitEventFrom(p.peer, at.peer, "the loss of the link", func(e rtc.LinkState) bool { return e.State == rtc.LinkReconnecting })
		wantStill()
		p.wantLinks(at, transfer.PeerReturned, transfer.PeerReturned)
		p.wantInterrupted(own)
		p.wantDownloads("go.bin cut")
		p.wantResumed("browser.bin")
		p.receiveAgain("go.bin", lossFile)
		p.wantOnce(1, "browser.bin")
		p.allowServerDown()
	})
}

// Scenario "Short look at another app" of "Return to the page".
func TestEndToEndLossOfNothingWhileFrozen(t *testing.T) {
	p := newLossPair(t, startChrome(t))
	p.connect(false)
	p.startBoth("browser.bin", "go.bin")
	at := p.mark()
	wantStill := p.freeze()
	time.Sleep(3 * time.Second)
	wantStill()
	p.net.quota.Store(0)
	p.waitInPage("browser.bin", "delivered")
	p.waitInPage("go.bin", "done")
	wantContent(t, filepath.Join(p.peer.dir, "browser.bin"), lossFile, browserSeed)
	wantContent(t, p.wantDownloads("go.bin completed"), lossFile, goSeed)
	p.wantOffsets("browser.bin", 0)
	p.wantOffsets("go.bin", 0)
	p.page.want(fmt.Sprintf(`tab.seen.slice(%d).filter(({type}) => type === "linkState")`, at.page), "[]")
	p.wantOnce(1, "browser.bin")
	p.allowServerDown() // Chrome closes the socket of a page that it freezes.
}

// freeze stops the page as a phone does that is locked. The returned function
// lets it go on, and checks that it stood still.
func (p *lossPair) freeze() (wantStill func()) {
	p.t.Helper()
	set := func(state page.SetWebLifecycleStateState) {
		p.t.Helper()
		_, err := chromedp.Call(p.page.(feedTab).Context(), page.SetWebLifecycleState, page.SetWebLifecycleStateParams{State: state})
		if err != nil {
			p.t.Fatalf("set the page %s: %v", state, err)
		}
	}
	p.page.run(`
		globalThis.longest = 0;
		let last = Date.now();
		setInterval(() => {
			longest = Math.max(longest, Date.now() - last);
			last = Date.now();
		}, 100);`)
	set(page.SetWebLifecycleStateStateFrozen)
	frozen := time.Now()
	return func() {
		p.t.Helper()
		took := time.Since(frozen)
		set(page.SetWebLifecycleStateStateActive)
		p.page.Wait(p.t, fmt.Sprintf(`longest > %d`, took.Milliseconds()/2))
	}
}

// Requirement "Service worker that stops". Chrome ends the download with it.
// Firefox shows the cut file as finished, which the design accepts: there the word
// of the page is all there is.
func TestEndToEndLossOfWorker(t *testing.T) {
	inEachBrowser(t, func(t *testing.T, b testBrowser) {
		p := newLossPair(t, b)
		p.connect(false)
		own := p.source("go.bin", lossFile)
		p.source("next.bin", smallFile)
		p.startReceiving("go.bin", "next.bin")
		stopped := time.Now()
		b.stopWorkers(t)
		p.net.quota.Store(0)
		p.waitInPage("go.bin", "available interrupted")
		took := time.Since(stopped)
		t.Logf("the page knew %v after the end of the worker", took.Round(time.Second))
		if took > 40*time.Second {
			t.Errorf("the page noticed the end of the worker after %v", took)
		}
		p.waitInPage("next.bin", "done")
		p.wantInterrupted(own)
		p.peer.wantOwnHistory(own, 0, "queued", "sending", "offered")
		cut := "go.bin cut"
		if _, isFirefox := b.(*firefoxBrowser); isFirefox {
			cut = "go.bin completed"
			info, err := os.Stat(b.saved(t)[0].Path)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("Firefox shows %d of %d bytes as a finished file", info.Size(), int64(lossFile))
		}
		wantContent(t, p.wantDownloads(cut, "next.bin completed"), smallFile, goSeed)
		p.receiveAgain("go.bin", lossFile)
		p.wantOnce(2)
	})
}

// A deployment while a file arrives: the new worker waits for its end.
func TestEndToEndUpdateOfWorker(t *testing.T) {
	inEachBrowser(t, func(t *testing.T, b testBrowser) {
		p := newLossPair(t, b)
		p.connect(false)
		p.source("go.bin", lossFile)
		p.startReceiving("go.bin")
		before := value[int](t, p.page, `tab.takeovers`)
		p.net.deployment.Add(1)
		p.page.run(`await tab.updateWorker()`)
		waitHere(t, "the new worker", func() bool { return value[bool](t, p.page, `tab.hasNextWorker()`) })
		p.stayQuiet()
		p.page.want(`tab.takeovers`, strconv.Itoa(before))
		p.waitInPage("go.bin", "receiving")
		p.net.quota.Store(0)
		p.waitInPage("go.bin", "done")
		wantContent(t, p.wantDownloads("go.bin completed"), lossFile, goSeed)

		p.page.Wait(t, fmt.Sprintf(`tab.takeovers === %d`, before+1))
		p.source("next.bin", smallFile)
		p.receiveAgain("next.bin", smallFile)
		p.wantOffsets("go.bin", 0)
		p.wantOnce(2)
	})
}

func waitHere(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for limit := time.Now().Add(time.Minute); !condition(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatalf("no sign of %s within a minute", what)
		}
	}
}
