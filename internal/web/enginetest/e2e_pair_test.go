package enginetest_test

import (
	"archive/zip"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"drop/internal/rtc"
	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

// clientItem is an item as one side lists it.
type clientItem struct {
	Own              bool
	Kind, Name, Text string
	Size             int64
	State, Reason    string
	Again            bool
}

// ownStates maps the state of a received item to that of the sender, when
// nothing is on its way any more (design.md D5 of the transfer engine).
var ownStates = map[transfer.State]transfer.State{
	transfer.StateAvailable:   transfer.StateOffered,
	transfer.StatePulled:      transfer.StateQueued,
	transfer.StateReceiving:   transfer.StateSending,
	transfer.StateInterrupted: transfer.StateOffered,
	transfer.StateDone:        transfer.StateDelivered,
	transfer.StateDismissed:   transfer.StateDeclined,
	transfer.StateFailed:      transfer.StateFailed,
}

// atSender returns the items that a side has received, as their sender has to
// list them. The sender does not learn why a download of the browser ended early.
func atSender(items map[string]clientItem) map[string]clientItem {
	sent := map[string]clientItem{}
	for id, item := range items {
		if item.Own {
			continue
		}
		state := transfer.State(item.State)
		if item.Reason == transfer.ReasonSessionEnded {
			state = transfer.StateAvailable
		}
		item.Own, item.Again, item.State = true, false, string(ownStates[state])
		if state != transfer.StateFailed {
			item.Reason = ""
		}
		sent[id] = item
	}
	return sent
}

func ownItems(items map[string]clientItem) map[string]clientItem {
	own := maps.Clone(items)
	maps.DeleteFunc(own, func(_ string, item clientItem) bool { return !item.Own })
	return own
}

// states returns the states of items with their reasons, sorted, without
// repetitions.
func states(items map[string]clientItem) []string {
	var found []string
	for _, item := range items {
		found = append(found, strings.TrimSpace(item.State+" "+item.Reason))
	}
	slices.Sort(found)
	return slices.Compact(found)
}

// enginePair is a browser client and a native client of one signaling server.
type enginePair struct {
	t       *testing.T
	server  *enginetest.Server
	browser testBrowser
	page    engineTab
	peer    *goPeer
	// earlier is how many downloads the browser had before this pair.
	earlier int
}

// newEnginePair starts both clients without a session. A failed test logs the
// last events of both.
func newEnginePair(t *testing.T, b testBrowser, server *enginetest.Server) *enginePair {
	t.Helper()
	return newEnginePairOn(t, b, server, "engine.html")
}

func newEnginePairOn(t *testing.T, b testBrowser, server *enginetest.Server, page string) *enginePair {
	t.Helper()
	p := &enginePair{t: t, server: server, browser: b, earlier: len(b.saved(t)), peer: newGoPeer(t, server, t.TempDir())}
	p.page = b.open(t, server, page)
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		t.Logf("last events of the Go peer:\n%s", p.peer.lastEvents(25))
		t.Logf("downloads of the browser: %v", b.saved(t)[p.earlier:])
		p.page.limit(10 * time.Second)
		t.Logf("last events of the browser:\n%s", value[string](t, p.page, `[
			...tab.seen.filter(({type}) => type !== "progress").slice(-25), tab.last("progress"), tab.content, ...tab.describeLinks(),
		].map((event) => JSON.stringify(event)).join("\n")`))
	})
	return p
}

// connect pairs the clients and waits for the link.
func (p *enginePair) connect(browserIsHost bool) (code string) {
	p.t.Helper()
	if browserIsHost {
		p.page.run(`tab.send("host")`)
		p.page.Wait(p.t, `tab.last("code")`)
		code = value[string](p.t, p.page, `tab.last("code").code`)
		p.peer.join(code)
	} else {
		code = p.peer.host()
		p.page.run(fmt.Sprintf(`tab.send("join", {code: %q})`, code))
	}
	p.page.Wait(p.t, `tab.last("linkState")?.state === "connected"`)
	waitEvent(p.peer, "an open link", func(e rtc.LinkState) bool { return e.State == rtc.LinkConnected })
	return code
}

// addInPage adds a file with the bytes of testContent to the page.
func (p *enginePair) addInPage(name string, size, seed int64) {
	p.t.Helper()
	p.page.run(fmt.Sprintf(`await tab.addGenerated(%q, %d, %d)`, name, size, seed))
	p.page.Wait(p.t, fmt.Sprintf(`tab.last("ownItem", {name: %q})`, name))
}

// pageItems returns the items that the browser lists.
func (p *enginePair) pageItems() map[string]clientItem {
	p.t.Helper()
	return value[map[string]clientItem](p.t, p.page, `tab.items()`)
}

// wantAgreement waits until both sides list the same items in states that belong
// together, and returns those of the browser. To be called when no transfer runs.
func (p *enginePair) wantAgreement() map[string]clientItem {
	p.t.Helper()
	for limit := time.Now().Add(endToEndTimeout / 4); ; time.Sleep(50 * time.Millisecond) {
		inPage, inPeer := p.pageItems(), p.peer.items()
		if maps.Equal(ownItems(inPage), atSender(inPeer)) && maps.Equal(ownItems(inPeer), atSender(inPage)) {
			return inPage
		}
		if time.Now().After(limit) {
			p.t.Errorf("the sides do not agree:\nbrowser %+v\nGo peer %+v", inPage, inPeer)
			return inPage
		}
	}
}

// wantSaved waits until the browser shows these downloads, and no others, since
// the start of the pair, all of them over, in the order of their start: "go.bin
// completed" or "go.bin cut". It returns where they lie. A cut one must not lie
// there as a finished file.
func (p *enginePair) wantSaved(want ...string) (paths []string) {
	p.t.Helper()
	var all []savedFileState
	isRunning := func(file savedFileState) bool { return file.State == savedRunning }
	for limit := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		all = p.browser.saved(p.t)[p.earlier:]
		if len(all) >= len(want) && !slices.ContainsFunc(all, isRunning) || time.Now().After(limit) {
			break
		}
	}
	var got []string
	for _, file := range all {
		got = append(got, file.String())
		paths = append(paths, file.Path)
	}
	if !slices.Equal(got, want) {
		p.t.Fatalf("the browser has the downloads %q, want %q", got, want)
	}
	for _, file := range all {
		if file.State == savedCut {
			p.wantNoFile(file)
		}
	}
	return paths
}

// wantNoFile checks that a cut download left no file with content under its name.
// Firefox keeps the name with an empty file, and the content in a .part beside it.
func (p *enginePair) wantNoFile(file savedFileState) {
	p.t.Helper()
	for limit := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		info, err := os.Stat(file.Path)
		_, isFirefox := p.browser.(*firefoxBrowser)
		if os.IsNotExist(err) || err == nil && isFirefox && info.Size() == 0 {
			return
		}
		if time.Now().After(limit) {
			p.t.Errorf("the cut download %s left %v, %v", file.Name, info, err)
			return
		}
	}
}

// waitRunning waits until the browser shows a running download with this name.
func (p *enginePair) waitRunning(name string) {
	p.t.Helper()
	for limit := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		all := p.browser.saved(p.t)
		if slices.ContainsFunc(all, func(file savedFileState) bool { return file.Name == name && file.State == savedRunning }) {
			return
		}
		if time.Now().After(limit) {
			p.t.Fatalf("the browser has no running download %q: %v", name, all)
		}
	}
}

// waitDownloads waits until the browser has begun so many downloads.
func (p *enginePair) waitDownloads(count int) {
	p.t.Helper()
	for limit := time.Now().Add(time.Minute); len(p.browser.saved(p.t)) < p.earlier+count; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(limit) {
			p.t.Fatalf("the browser began the downloads %v, want %d", p.browser.saved(p.t)[p.earlier:], count)
		}
	}
}

// stayQuiet waits longer than automatic download does after the last offer: 1
// second. What the page has not pulled then, it does not pull by itself.
func (p *enginePair) stayQuiet() {
	p.t.Helper()
	time.Sleep(3 * time.Second)
}

// offered waits until the page lists offers with these names.
func (p *enginePair) offered(names ...string) {
	p.t.Helper()
	p.page.Wait(p.t, `tab.offers(`+itemsList(p.t, names...)+`).every(Boolean)`)
}

// pull lets the page pull offers with one command, in this order.
func (p *enginePair) pull(names ...string) {
	p.t.Helper()
	p.offered(names...)
	p.page.run(`tab.send("pull", {ids: tab.offers(` + itemsList(p.t, names...) + `)})`)
}

// offerID returns the id of the last offer with this name in the page.
func (p *enginePair) offerID(name string) string {
	p.t.Helper()
	p.offered(name)
	return value[string](p.t, p.page, `tab.offers(`+itemsList(p.t, name)+`)[0]`)
}

// waitInPage waits until the last item with this name has a state, and a reason
// when one is given behind it: "available interrupted".
func (p *enginePair) waitInPage(name, state string) {
	p.t.Helper()
	p.page.Wait(p.t, fmt.Sprintf(`tab.stateOf(%q) === %q`, name, state))
}

// pageHistory returns the states of a received item in the page, with "removed"
// for an offer that has left the list and "again" behind one that can be pulled
// again.
func (p *enginePair) pageHistory(id string) []string {
	p.t.Helper()
	return value[[]string](p.t, p.page, fmt.Sprintf(`tab.history(%q)`, id))
}

// wantStates compares the states of all items after the sides agree.
func (p *enginePair) wantStates(count int, want ...string) map[string]clientItem {
	p.t.Helper()
	items := p.wantAgreement()
	if got := states(items); len(items) != count || !slices.Equal(got, want) {
		p.t.Errorf("%d items in the states %q, want %d in %q: %+v", len(items), got, count, want, items)
	}
	return items
}

// wantZipHashes compares the names in a zip and the SHA-256 of their content.
func wantZipHashes(t *testing.T, path string, want map[string]string) {
	t.Helper()
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	got := map[string]string{}
	for _, entry := range archive.File {
		reader, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		// The reader also compares the CRC-32 of the entry.
		got[entry.Name] = hashOf(t, reader)
		reader.Close()
	}
	if len(archive.File) != len(want) || !maps.Equal(got, want) {
		t.Errorf("%d files in the zip: %v, want %v", len(archive.File), got, want)
	}
}
