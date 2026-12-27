package enginetest_test

import (
	"archive/zip"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/storage"
	"github.com/chromedp/chromedp"

	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

// itemsOld is the modification time of the files that have to keep it. A zip
// stores the local time in steps of 2 seconds.
var itemsOld = time.Date(2019, 3, 14, 15, 9, 26, 0, time.Local)

const itemsZipName = `^Drop-\d{4}-\d{2}-\d{2}-\d{4}\.zip$`

const storeMiB = 1 << 20

// setQuota limits what the site may store.
func setQuota(t *testing.T, server *enginetest.Server, p *enginetest.Page, bytes float64) {
	t.Helper()
	_, err := chromedp.Call(p.Context(), storage.OverrideQuotaForOrigin,
		storage.OverrideQuotaForOriginParams{Origin: server.URL, QuotaSize: &bytes})
	if err != nil {
		t.Fatal(err)
	}
}

// itemsPair starts both clients on a server of their own and connects them.
func itemsPair(t *testing.T) (enginePair, *enginetest.Browser, *enginetest.Profile) {
	t.Helper()
	server, _, _ := feedServer(t)
	profile := enginetest.NewProfile(t)
	b := profile.Start(t)
	p := newEnginePair(t, b, server)
	p.connect(false)
	return p, b, profile
}

// itemsList returns names as arguments of a JavaScript call.
func itemsList(t *testing.T, names ...string) string {
	t.Helper()
	list, err := json.Marshal(names)
	if err != nil {
		t.Fatal(err)
	}
	return "..." + string(list)
}

// itemsOffered waits until the page lists offers with these names.
func itemsOffered(p enginePair, names ...string) {
	p.t.Helper()
	p.page.Wait(p.t, `tab.offers(`+itemsList(p.t, names...)+`).every(Boolean)`)
}

// itemsPull lets the page pull offers with one command, in this order.
func itemsPull(p enginePair, names ...string) {
	p.t.Helper()
	itemsOffered(p, names...)
	p.page.run(`tab.send("pull", {ids: tab.offers(` + itemsList(p.t, names...) + `)})`)
}

// itemsID returns the id of the last offer with this name in the page.
func itemsID(p enginePair, name string) string {
	p.t.Helper()
	itemsOffered(p, name)
	return enginetest.Eval[string](p.t, p.page.Page, `tab.offers(`+itemsList(p.t, name)+`)[0]`)
}

// itemsWrite writes files with random content below dir and gives them the time
// itemsOld.
func itemsWrite(t *testing.T, dir string, sizes map[string]int) map[string][]byte {
	t.Helper()
	contents := map[string][]byte{}
	for name, size := range sizes {
		contents[name] = randomBytes(size)
		path := writeFile(t, dir, name, contents[name])
		if err := os.Chtimes(path, itemsOld, itemsOld); err != nil {
			t.Fatal(err)
		}
	}
	return contents
}

// itemsAdd offers a file of the Go peer and returns its item.
func itemsAdd(p enginePair, path string) transfer.OwnItem {
	p.t.Helper()
	addedID := p.peer.engine.AddFile(path)
	item, _ := waitEvent(p.peer, "the own item of "+path, func(e transfer.OwnItem) bool { return e.AddedID == addedID })
	return item
}

// itemsHistory returns the states of a received item in the page, with
// "removed" for an offer that has left the list.
func itemsHistory(p enginePair, id string) []string {
	p.t.Helper()
	return enginetest.Eval[[]string](p.t, p.page.Page, fmt.Sprintf(`tab.seen
		.filter((event) => event.id === %q && ["receivedState", "offerRemoved"].includes(event.type))
		.map(({state = "removed", reason}) => reason ? state + " " + reason : state)`, id))
}

// itemsWantFailed waits until an own item of the Go peer failed.
func itemsWantFailed(p enginePair, id, reason string) {
	p.t.Helper()
	got, _ := waitEvent(p.peer, "the failure of the own item "+id, func(e transfer.OwnState) bool {
		return e.ID == id && e.State == transfer.StateFailed
	})
	if got.Reason != reason {
		p.t.Errorf("the own item failed with reason %q, want %q", got.Reason, reason)
	}
}

// itemsWantStates compares the states of all items after the sides agree.
func itemsWantStates(p enginePair, count int, want ...string) map[string]clientItem {
	p.t.Helper()
	items := p.wantAgreement()
	if got := states(items); len(items) != count || !slices.Equal(got, want) {
		p.t.Errorf("%d items in the states %q, want %d in %q: %+v", len(items), got, count, want, items)
	}
	return items
}

// itemsSaves returns how many files the page handed to the browser.
func itemsSaves(p enginePair) int {
	p.t.Helper()
	return enginetest.Eval[int](p.t, p.page.Page,
		`tab.seen.filter(({type, state}) => type === "copyState" && state === "saved").length`)
}

// itemsWantTimes checks the time of every file in a zip.
func itemsWantTimes(t *testing.T, path string) {
	t.Helper()
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	for _, entry := range archive.File {
		if got := entry.Modified.Format(time.DateTime); got != itemsOld.Format(time.DateTime) {
			t.Errorf("%s has the time %s, want %s", entry.Name, got, itemsOld.Format(time.DateTime))
		}
	}
}

// A folder of the Go peer arrives as one zip, and a file that is copied into it
// later is offered too.
func TestEndToEndItemsGoFolderAsZip(t *testing.T) {
	p, b, _ := itemsPair(t)
	dir := t.TempDir()
	want := itemsWrite(t, dir, map[string]int{
		"photos/a.txt":              300_000,
		"photos/A.txt":              1_000,
		"photos/empty":              0,
		"photos/trip/b.jpg":         3<<20 + 7,
		"photos/trip/deep/ação.md":  70_000,
		"photos/trip/deep/no point": 5,
	})
	write(t, dir, "photos/.hidden", "photos/trip/.git/config")
	p.peer.engine.AddFolder(filepath.Join(dir, "photos"))

	// The order decides which of two equal names gets a number.
	itemsPull(p, "photos/a.txt", "photos/A.txt", "photos/empty", "photos/trip/b.jpg",
		"photos/trip/deep/ação.md", "photos/trip/deep/no point")
	want["photos/A (1).txt"] = want["photos/A.txt"]
	delete(want, "photos/A.txt")
	download := b.Download(t)
	if download.Name != "photos.zip" {
		t.Errorf("the folder is saved as %q", download.Name)
	}
	checkFolder(t, download.Path, want)
	itemsWantTimes(t, download.Path)
	itemsWantStates(p, 6, "done")

	late := itemsWrite(t, dir, map[string]int{"photos/new/c.jpg": 90_000})
	itemsPull(p, "photos/new/c.jpg")
	wantDownload(t, b, "c.jpg", late["photos/new/c.jpg"])
	itemsWantStates(p, 7, "done")
	if saves := itemsSaves(p); saves != 2 {
		t.Errorf("%d files were saved, want the zip and the late file", saves)
	}
}

// A folder that is dropped on the page arrives in the download directory with
// its relative paths and its times.
func TestEndToEndItemsBrowserFolderInDownloadDirectory(t *testing.T) {
	p, _, _ := itemsPair(t)
	dir := t.TempDir()
	want := itemsWrite(t, dir, map[string]int{
		"pasta/a.jpg":             500_000,
		"pasta/empty":             0,
		"pasta/trip/b.jpg":        2<<20 + 3,
		"pasta/trip/deep/ação.md": 70_000,
	})
	write(t, dir, "pasta/.hidden", "pasta/trip/.git/config")
	p.page.drop(filepath.Join(dir, "pasta"))

	var ids []string
	for name := range want {
		ids = append(ids, p.peer.waitOffer(name).ID)
	}
	p.peer.engine.Pull(ids...)
	for _, id := range ids {
		p.peer.waitReceived(id, transfer.StateDone)
	}
	itemsWantStates(p, len(want), "delivered")

	for name, data := range want {
		path := filepath.Join(p.peer.dir, filepath.FromSlash(name))
		got, err := os.ReadFile(path)
		if err != nil {
			t.Error(err)
			continue
		}
		if !slices.Equal(got, data) {
			t.Errorf("%s: %d bytes differ from the %d sent", name, len(got), len(data))
		}
		if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(itemsOld) {
			t.Errorf("%s has the time %v, want %v, %v", name, info.ModTime(), itemsOld, err)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(p.peer.dir, "pasta")); err != nil || len(entries) != 3 {
		t.Errorf("the folder has the entries %v, %v", entries, err)
	}
}

// Scenario "Automatic download of many small files" of "Batches".
func TestEndToEndItemsAutomaticDownloadAsOneZip(t *testing.T) {
	p, b, _ := itemsPair(t)
	p.page.run(`tab.send("setAutoDownload", {on: true})`)
	dir := t.TempDir()
	sizes := map[string]int{}
	for i := range 100 {
		sizes[fmt.Sprintf("file %d.bin", i)] = 1_000 + i
	}
	want := itemsWrite(t, dir, sizes)
	for name := range want {
		p.peer.engine.AddFile(filepath.Join(dir, name))
	}

	download := b.Download(t)
	if !regexp.MustCompile(itemsZipName).MatchString(download.Name) {
		t.Errorf("the files are saved as %q", download.Name)
	}
	checkFolder(t, download.Path, want)
	p.page.Wait(t, `tab.last("transfersEnded")`)
	p.page.want(`tab.last("transfersEnded")`, `{"type":"transfersEnded","received":100,"delivered":0,"failed":0}`)
	itemsWantStates(p, 100, "done")
	if saves := itemsSaves(p); saves != 1 {
		t.Errorf("%d files were saved, want one zip", saves)
	}
}

// Scenario "File larger than the quota" of "Space for a received file". With
// more space the user can pull the file again.
func TestEndToEndItemsNoSpaceThenFileThatFits(t *testing.T) {
	p, b, _ := itemsPair(t)
	setQuota(t, p.server, p.page.Page, 40*storeMiB)
	const large = 100 * storeMiB
	big := p.peer.addGenerated("large.bin", large, goSeed)
	small := p.peer.addGenerated("small.bin", 2*storeMiB, goSeed)
	itemsPull(p, "large.bin", "small.bin")

	p.peer.waitOwn(small.ID, transfer.StateDelivered)
	itemsWantFailed(p, big.ID, transfer.ReasonSpace)
	itemsWantStates(p, 2, "done", "failed space")
	download := b.Download(t)
	if download.Name != "small.bin" {
		t.Errorf("the browser saved %q", download.Name)
	}
	wantContent(t, download.Path, 2*storeMiB, goSeed)

	setQuota(t, p.server, p.page.Page, 1024*storeMiB)
	pulled := time.Now()
	itemsPull(p, "large.bin")
	logSpeed(t, "Go to browser", large, p.peer.waitOwn(big.ID, transfer.StateDelivered).Sub(pulled))
	wantContent(t, b.Download(t).Path, large, goSeed)
	itemsWantStates(p, 2, "done")
}

// Scenario "File too large for memory" of "Limit of files in memory". The page
// refuses the file without a pull, so its fail carries no stream.
func TestEndToEndItemsTooLargeForMemory(t *testing.T) {
	server, _, _ := feedServer(t)
	b := enginetest.NewProfile(t).Start(t)
	tab := feedTab{b.Open(t, server.URL+blank), t}
	tab.Timeout = endToEndTimeout
	itemsOnLoad(tab, `StorageManager.prototype.getDirectory =
		() => Promise.reject(new DOMException("private", "SecurityError"));`)
	itemsLoad(tab, server)
	tab.want(`tab.last("browserInfo").storage`, `"memory"`)
	p := enginePair{t: t, server: server, page: tab, peer: newGoPeer(t, server, t.TempDir())}
	p.connect(false)

	path := writeFile(t, t.TempDir(), "large.bin", nil)
	if err := os.Truncate(path, 600*storeMiB); err != nil {
		t.Fatal(err)
	}
	big := itemsAdd(p, path)
	small := p.peer.addGenerated("small.bin", storeMiB, goSeed)
	itemsPull(p, "large.bin", "small.bin")
	p.peer.waitOwn(small.ID, transfer.StateDelivered)
	itemsWantFailed(p, big.ID, transfer.ReasonSpace)
	wantContent(t, b.Download(t).Path, storeMiB, goSeed)
	itemsWantStates(p, 2, "done", "failed space")
	p.peer.mu.Lock()
	defer p.peer.mu.Unlock()
	for _, e := range p.peer.events {
		if state, ok := e.event.(transfer.OwnState); ok && state.ID == big.ID && state.State != transfer.StateFailed {
			t.Errorf("the refused file was %s", state.State)
		}
	}
}

// itemsOnLoad runs a script before those of every later load of the tab.
func itemsOnLoad(tab feedTab, script string) {
	tab.t.Helper()
	_, err := chromedp.Call(tab.Context(), page.AddScriptToEvaluateOnNewDocument,
		page.AddScriptToEvaluateOnNewDocumentParams{Source: script})
	if err != nil {
		tab.t.Fatal(err)
	}
}

// itemsLoad loads the page of a browser client in the tab.
func itemsLoad(tab feedTab, server *enginetest.Server) {
	tab.t.Helper()
	err := chromedp.Do(tab.Context(), chromedp.Navigate(server.URL+enginetest.AssetPath+"test/engine.html"))
	if err != nil {
		tab.t.Fatal(err)
	}
	tab.Wait(tab.t, `globalThis.tab?.last("resetEnd")`)
}

// Requirement "Declining an offer", before the pull and during the transfer, by
// each side.
func TestEndToEndItemsDeclined(t *testing.T) {
	server, _, _ := feedServer(t)
	b := enginetest.NewProfile(t).Start(t)

	t.Run("offer dismissed in the browser", func(t *testing.T) {
		p := newEnginePair(t, b, server)
		p.connect(false)
		own := p.peer.addGenerated("go.bin", 1000, goSeed)
		p.page.run(fmt.Sprintf(`tab.send("dismiss", {ids: [%q]})`, itemsID(p, "go.bin")))
		p.peer.waitOwn(own.ID, transfer.StateDeclined)
		itemsWantStates(p, 1, "dismissed")
	})

	t.Run("offer dismissed in the Go peer", func(t *testing.T) {
		p := newEnginePair(t, b, server)
		p.connect(false)
		p.page.addGenerated("browser.bin", 1000, browserSeed)
		p.peer.engine.Dismiss(p.peer.waitOffer("browser.bin").ID)
		p.page.Wait(t, `tab.last("ownState", {state: "declined"})`)
		itemsWantStates(p, 1, "declined")
	})

	t.Run("dismissed in the browser during the transfer", func(t *testing.T) {
		p := newEnginePair(t, b, server)
		p.connect(false)
		big := p.peer.addGenerated("big.bin", bigFile, goSeed)
		next := p.peer.addGenerated("next.bin", storeMiB, goSeed)
		// The page answers its own event, so the file cannot be complete.
		p.page.run(fmt.Sprintf(`tab.feed.subscribe(({type, id, state}) => {
			if (type === "receivedState" && id === %q && state === "receiving") tab.send("dismiss", {ids: [id]});
		})`, itemsID(p, "big.bin")))
		itemsPull(p, "big.bin", "next.bin")
		p.peer.waitOwn(big.ID, transfer.StateDeclined)
		p.peer.waitOwn(next.ID, transfer.StateDelivered)
		download := b.Download(t)
		if download.Name != "next.bin" {
			t.Errorf("the browser saved %q", download.Name)
		}
		wantContent(t, download.Path, storeMiB, goSeed)
		itemsWantStates(p, 2, "dismissed", "done")
	})

	t.Run("dismissed in the Go peer during the transfer", func(t *testing.T) {
		p := newEnginePair(t, b, server)
		p.connect(false)
		p.page.addGenerated("big.bin", bigFile, browserSeed)
		p.page.addGenerated("next.bin", storeMiB, browserSeed)
		big, next := p.peer.waitOffer("big.bin"), p.peer.waitOffer("next.bin")
		p.peer.engine.Pull(big.ID, next.ID)
		p.peer.waitReceived(big.ID, transfer.StateReceiving)
		p.peer.engine.Dismiss(big.ID)
		done, _ := p.peer.waitReceived(next.ID, transfer.StateDone)
		wantContent(t, filepath.Join(p.peer.dir, done.SavedAs), storeMiB, browserSeed)
		itemsWantStates(p, 2, "declined", "delivered")
		if _, err := os.Stat(filepath.Join(p.peer.dir, "big.bin")); !os.IsNotExist(err) {
			t.Errorf("the declined file is in the download directory: %v", err)
		}
	})
}

// Requirement "File changed since its offer" with a browser as receiver.
func TestEndToEndItemsGoFileChanged(t *testing.T) {
	server, _, _ := feedServer(t)
	b := enginetest.NewProfile(t).Start(t)

	// wantReplaced waits until the changed item has left both lists.
	wantReplaced := func(p enginePair, old transfer.OwnItem) {
		p.t.Helper()
		waitEvent(p.peer, "the removal of the changed item", func(e transfer.OwnItemRemoved) bool { return e.ID == old.ID })
		p.page.Wait(p.t, fmt.Sprintf(`tab.last("offerRemoved", {id: %q})`, old.ID))
		p.page.Wait(p.t, fmt.Sprintf(`tab.offers(%q)[0] !== %q`, old.Name, old.ID))
	}

	t.Run("before the pull", func(t *testing.T) {
		p := newEnginePair(t, b, server)
		p.connect(false)
		dir := t.TempDir()
		path := writeFile(t, dir, "a.bin", randomBytes(1000))
		old := itemsAdd(p, path)
		itemsOffered(p, "a.bin")
		changed := randomBytes(2000)
		writeFile(t, dir, "a.bin", changed)

		// Nobody watches a single file, so the pull finds the change.
		itemsPull(p, "a.bin")
		wantReplaced(p, old)
		if got, want := itemsHistory(p, old.ID), []string{"pulled", "failed changed", "removed"}; !slices.Equal(got, want) {
			t.Errorf("the changed item was %q, want %q", got, want)
		}
		itemsPull(p, "a.bin")
		wantDownload(t, b, "a.bin", changed)
		itemsWantStates(p, 1, "done")
	})

	t.Run("same size during the transfer", func(t *testing.T) {
		p := newEnginePair(t, b, server)
		p.connect(false)
		dir := t.TempDir()
		path := writeFile(t, dir, "a.bin", nil)
		if err := os.Truncate(path, bigFile); err != nil {
			t.Fatal(err)
		}
		old := itemsAdd(p, path)
		itemsPull(p, "a.bin")
		p.peer.waitOwn(old.ID, transfer.StateSending)
		file, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		// The last byte, which is sent after the change.
		_, err = file.WriteAt([]byte{1}, bigFile-1)
		if closeErr := file.Close(); err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}

		wantReplaced(p, old)
		got := itemsHistory(p, old.ID)
		if !slices.Equal(got[max(0, len(got)-2):], []string{"failed changed", "removed"}) || slices.Contains(got, "done") {
			t.Errorf("the changed item was %q", got)
		}
		itemsPull(p, "a.bin")
		download := b.Download(t)
		data, err := os.ReadFile(download.Path)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) != bigFile || data[bigFile-1] != 1 {
			t.Errorf("the browser saved %d bytes of another version", len(data))
		}
		itemsWantStates(p, 1, "done")
	})

	t.Run("in a folder", func(t *testing.T) {
		p := newEnginePair(t, b, server)
		p.connect(false)
		dir := t.TempDir()
		writeFile(t, dir, "docs/a.txt", randomBytes(1000))
		p.peer.engine.AddFolder(filepath.Join(dir, "docs"))
		old, _ := waitEvent(p.peer, "the file of the folder", func(e transfer.OwnItem) bool { return e.Name == "docs/a.txt" })
		itemsOffered(p, "docs/a.txt")
		changed := randomBytes(3000)
		writeFile(t, dir, "docs/a.txt", changed)

		// The watcher finds the change without a pull.
		wantReplaced(p, old)
		itemsPull(p, "docs/a.txt")
		wantDownload(t, b, "a.txt", changed)
		itemsWantStates(p, 1, "done")
	})
}

// Requirement "Chosen file changed", with both of its scenarios.
func TestEndToEndItemsBrowserFileChanged(t *testing.T) {
	p, _, _ := itemsPair(t)
	dir := t.TempDir()
	path := writeFile(t, dir, "a.bin", randomBytes(200_000))
	p.page.drop(path)
	offer := p.peer.waitOffer("a.bin")
	writeFile(t, dir, "a.bin", randomBytes(300_000))
	kept := randomBytes(1000)
	p.page.drop(writeFile(t, dir, "kept.bin", kept))
	next := p.peer.waitOffer("kept.bin")
	p.peer.engine.Pull(offer.ID, next.ID)

	failed, _ := p.peer.waitReceived(offer.ID, transfer.StateFailed)
	if failed.Reason != transfer.ReasonChanged {
		t.Errorf("the Go peer got the reason %q", failed.Reason)
	}
	waitEvent(p.peer, "the withdraw", func(e transfer.OfferRemoved) bool { return e.ID == offer.ID })
	p.peer.waitReceived(next.ID, transfer.StateDone)
	p.page.Wait(t, fmt.Sprintf(`tab.last("ownState", {id: %q, state: "delivered"})`, next.ID))
	// The browser keeps the item, which its peer does not list any more.
	p.page.want(fmt.Sprintf(`[tab.items()[%q].state, tab.items()[%q].reason]`, offer.ID, offer.ID), `["failed","changed"]`)
	if items := p.peer.items(); len(items) != 1 || items[next.ID].State != string(transfer.StateDone) {
		t.Errorf("the Go peer lists %+v", items)
	}

	p.page.run(`tab.send("end")`)
	p.peer.waitDone()
	p.page.Wait(t, `tab.last("sessionEnded")`)
	other := newGoPeer(t, p.server, t.TempDir())
	p.page.run(fmt.Sprintf(`tab.send("join", {code: %q})`, other.host()))
	// It stands behind the changed file in the list.
	other.waitOffer("kept.bin")
	p.page.drop(writeFile(t, dir, "last.bin", kept))
	other.waitOffer("last.bin")
	if items := other.items(); len(items) != 2 {
		t.Errorf("the next peer lists %+v", items)
	}
	p.page.want(fmt.Sprintf(`tab.items()[%q].state`, offer.ID), `"failed"`)
}

// itemsDownloads allows or denies the downloads of the browser.
func itemsDownloads(p enginePair, behavior browser.SetDownloadBehaviorBehavior, dir string) {
	p.t.Helper()
	enabled := true
	_, err := chromedp.CallBrowser(p.page.Context(), browser.SetDownloadBehavior,
		browser.SetDownloadBehaviorParams{Behavior: behavior, DownloadPath: dir, EventsEnabled: &enabled})
	if err != nil {
		p.t.Fatal(err)
	}
}

// Scenario "Download blocked" of "Confirmation before saving".
func TestEndToEndItemsDownloadDenied(t *testing.T) {
	p, b, profile := itemsPair(t)
	itemsDownloads(p, browser.SetDownloadBehaviorBehaviorDeny, "")
	own := p.peer.addGenerated("go.bin", storeMiB, goSeed)
	itemsPull(p, "go.bin")
	p.peer.waitOwn(own.ID, transfer.StateDelivered)
	p.page.Wait(t, `tab.last("copyState", {state: "saved"})`)
	itemsWantStates(p, 1, "done")
	// Chrome tells the test, but not the page, that it stopped the download.
	var problems []string
	for limit := time.Now().Add(endToEndTimeout); len(problems) == 0 && time.Now().Before(limit); time.Sleep(50 * time.Millisecond) {
		problems = b.Problems()
	}
	if !slices.Equal(problems, []string{"download canceled: go.bin"}) {
		t.Errorf("the browser reports %q", problems)
	}
	if files, err := os.ReadDir(profile.Downloads); err != nil || len(files) != 0 {
		t.Errorf("the download folder has %v, %v", files, err)
	}

	itemsDownloads(p, browser.SetDownloadBehaviorBehaviorAllowAndName, profile.Downloads)
	p.page.run(`tab.send("save", {ids: tab.offers("go.bin")})`)
	download := b.Download(t)
	if download.Name != "go.bin" {
		t.Errorf("the browser saved %q", download.Name)
	}
	wantContent(t, download.Path, storeMiB, goSeed)
	itemsWantStates(p, 1, "done")
}

// Scenario "Old photo" of "Differences from native clients".
func TestEndToEndItemsOldPhoto(t *testing.T) {
	p, b, _ := itemsPair(t)
	dir := t.TempDir()
	want := itemsWrite(t, dir, map[string]int{"photo.jpg": 5000, "second.jpg": 6000})
	for name := range want {
		itemsAdd(p, filepath.Join(dir, name))
	}
	started := time.Now()
	itemsPull(p, "photo.jpg")
	download := b.Download(t)
	info, err := os.Stat(download.Path)
	if err != nil {
		t.Fatal(err)
	}
	// File systems store the time a little earlier than the clock says.
	if info.ModTime().Before(started.Add(-time.Second)) {
		t.Errorf("the saved photo has the time %v, want that of its download", info.ModTime())
	}

	itemsPull(p, "second.jpg")
	wantDownload(t, b, "second.jpg", want["second.jpg"])
	p.page.run(`tab.send("save", {ids: tab.offers("photo.jpg", "second.jpg")})`)
	download = b.Download(t)
	checkFolder(t, download.Path, want)
	itemsWantTimes(t, download.Path)
	itemsWantStates(p, 2, "done")
}

// Scenario "File saved last week" of "Differences from native clients". The
// saved file is still in the download folder, the copy of the site is gone.
func TestEndToEndItemsSavedLastWeek(t *testing.T) {
	p, b, _ := itemsPair(t)
	source := writeFile(t, t.TempDir(), "photo.jpg", randomBytes(50_000))
	own := itemsAdd(p, source)
	itemsPull(p, "photo.jpg")
	p.peer.waitOwn(own.ID, transfer.StateDelivered)
	saved := b.Download(t)
	p.page.Wait(t, `tab.last("copyState", {state: "saved"})`)
	p.page.run(`tab.send("end")`)
	p.peer.close()

	itemsOnLoad(p.page, `{const now = Date.now; Date.now = () => now() + 7 * 24 * 60 * 60_000;}`)
	itemsLoad(p.page, p.server)
	p.peer = newGoPeer(t, p.server, p.peer.dir)
	p.connect(false)
	itemsAdd(p, source)
	itemsID(p, "photo.jpg")
	p.page.want(`tab.last("offerReceived").held`, "0")
	itemsWantStates(p, 1, "available")
	if _, err := os.Stat(saved.Path); err != nil {
		t.Error(err)
	}
}

// itemsRestartFailed makes a file of the Go peer fail in the browser for lack of
// space and then restarts the Go peer without any item.
func itemsRestartFailed(t *testing.T) (p enginePair, source string) {
	t.Helper()
	p, _, _ = itemsPair(t)
	setQuota(t, p.server, p.page.Page, 40*storeMiB)
	p.page.run(`tab.send("setAutoDownload", {on: true})`)
	source = writeFile(t, t.TempDir(), "large.bin", nil)
	if err := os.Truncate(source, 100*storeMiB); err != nil {
		t.Fatal(err)
	}
	own := itemsAdd(p, source)
	itemsWantFailed(p, own.ID, transfer.ReasonSpace)
	itemsWantStates(p, 1, "failed space")

	p.page.run(`tab.send("end")`)
	p.peer.close()
	p.page.Wait(t, `tab.last("sessionEnded")`)
	p.peer = newGoPeer(t, p.server, p.peer.dir)
	return p, source
}

// itemsReconnect lets the page join the restarted Go peer.
func itemsReconnect(p enginePair) {
	p.t.Helper()
	p.page.run(fmt.Sprintf(`tab.send("join", {code: %q})`, p.peer.host()))
	p.page.Wait(p.t, `tab.last("linkState")?.peer === "restarted"`)
}

// Scenario "Failed file that is gone" of "Interrupted items that are gone" in
// file-transfer, with the browser as receiver.
func TestEndToEndItemsFailedFileGone(t *testing.T) {
	p, _ := itemsRestartFailed(t)
	itemsReconnect(p)
	itemsWantStates(p, 0)
}

// Scenario "Failed item" of "Automatic download" in file-transfer, when the
// sender restarts and offers the failed file with a new identifier: the scenario
// "Failed file offered again" of "Refused content".
func TestEndToEndItemsFailedFileOfferedAgain(t *testing.T) {
	p, source := itemsRestartFailed(t)
	own := itemsAdd(p, source)
	itemsReconnect(p)
	p.page.Wait(t, fmt.Sprintf(`tab.last("offerReceived", {id: %q})`, own.ID))
	// The text comes after the file, so everything about its offer is decided.
	if _, err := p.peer.engine.AddText("after the file"); err != nil {
		t.Fatal(err)
	}
	p.page.Wait(t, `tab.last("offerReceived", {text: "after the file"})`)
	if got := itemsHistory(p, own.ID); len(got) != 0 {
		t.Errorf("automatic download took the failed file again: %s", strings.Join(got, ", "))
	}
	itemsWantStates(p, 2, "available", "done")
}
