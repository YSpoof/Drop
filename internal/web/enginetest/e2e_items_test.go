package enginetest_test

import (
	"archive/zip"
	"bytes"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

// itemsOld is the modification time of the files that have to keep it. A zip
// stores the local time in steps of 2 seconds.
var itemsOld = time.Date(2019, 3, 14, 15, 9, 26, 0, time.Local)

// smallFile is the size of a file that waits behind a bigFile.
const smallFile = 1 << 20

const itemsZipName = `^Drop-\d{4}-\d{2}-\d{2}-\d{4}\.zip$`

// itemsPair starts both clients on a server of their own and connects them.
func itemsPair(t *testing.T) *enginePair {
	t.Helper()
	server, _, _ := feedServer(t)
	p := newEnginePair(t, startChrome(t), server)
	p.connect(false)
	return p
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

// itemsTab is the page in Chrome, for what only its protocol can do.
func itemsTab(p *enginePair) feedTab { return p.page.(feedTab) }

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

// itemsWantEntries checks the time and the mode of every file in a zip.
func itemsWantEntries(t *testing.T, path string) {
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
		if got := entry.Mode(); got != 0o600 {
			t.Errorf("%s has the mode %v", entry.Name, got)
		}
	}
}

// itemsWantFile compares a saved file.
func itemsWantFile(t *testing.T, path string, want []byte) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, want) {
		t.Errorf("%s has %d other bytes than the %d that were sent", path, len(data), len(want))
	}
}

// A folder of the Go peer arrives as one zip, and a file that is copied into it
// later is offered too.
func TestEndToEndItemsGoFolderAsZip(t *testing.T) {
	p := itemsPair(t)
	dir := t.TempDir()
	want := itemsWrite(t, dir, map[string]int{
		"photos/a.txt":              300_000,
		"photos/A.txt":              1_000,
		"photos/empty":              0,
		"photos/trip/b.jpg":         3<<20 + 7,
		"photos/trip/deep/ação.md":  70_000,
		"photos/férias/praia é.jpg": 40_000,
		"photos/trip/deep/no point": 5,
	})
	write(t, dir, "photos/.hidden", "photos/trip/.git/config")
	p.peer.engine.AddFolder(filepath.Join(dir, "photos"))

	// The order decides which of two equal names gets a number.
	p.pull("photos/a.txt", "photos/A.txt", "photos/empty", "photos/trip/b.jpg",
		"photos/trip/deep/ação.md", "photos/trip/deep/no point", "photos/férias/praia é.jpg")
	want["photos/A (1).txt"] = want["photos/A.txt"]
	delete(want, "photos/A.txt")
	zipped := p.wantSaved("photos.zip completed")[0]
	checkFolder(t, zipped, want)
	itemsWantEntries(t, zipped)
	p.wantStates(7, "done")

	late := itemsWrite(t, dir, map[string]int{"photos/new/c.jpg": 90_000})
	p.pull("photos/new/c.jpg")
	itemsWantFile(t, p.wantSaved("photos.zip completed", "c.jpg completed")[1], late["photos/new/c.jpg"])
	p.wantStates(8, "done")
}

// A folder that is dropped on the page arrives in the download directory with
// its relative paths and its times.
func TestEndToEndItemsBrowserFolderInDownloadDirectory(t *testing.T) {
	p := itemsPair(t)
	dir := t.TempDir()
	want := itemsWrite(t, dir, map[string]int{
		"pasta/a.jpg":             500_000,
		"pasta/empty":             0,
		"pasta/trip/b.jpg":        2<<20 + 3,
		"pasta/trip/deep/ação.md": 70_000,
	})
	write(t, dir, "pasta/.hidden", "pasta/trip/.git/config")
	itemsTab(p).drop(filepath.Join(dir, "pasta"))

	var ids []string
	for name := range want {
		ids = append(ids, p.peer.waitOffer(name).ID)
	}
	p.peer.engine.Pull(ids...)
	for _, id := range ids {
		p.peer.waitReceived(id, transfer.StateDone)
	}
	p.wantStates(len(want), "delivered")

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

// Scenario "Automatic download of many small files" of "Automatic download as one
// pull", and "Files offered during the download" with files that come after it.
func TestEndToEndItemsAutomaticDownloadAsOneZip(t *testing.T) {
	p := itemsPair(t)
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
	p.page.Wait(t, `tab.last("transfersEnded")`)
	p.page.want(`tab.last("transfersEnded")`, `{"type":"transfersEnded","received":100,"delivered":0,"failed":0}`)
	checkFolder(t, itemsWantZips(p, 1)[0], want)
	p.wantStates(100, "done")

	later := itemsWrite(t, dir, map[string]int{"later 1.bin": 70_000, "later 2.bin": 0})
	for name := range later {
		p.peer.engine.AddFile(filepath.Join(dir, name))
	}
	p.page.Wait(t, `tab.last("transfersEnded", {received: 2})`)
	checkFolder(t, itemsWantZips(p, 2)[1], later)
	p.wantStates(102, "done")
}

// itemsWantZips checks that the browser has so many downloads, all of them whole
// and named as zips of loose files.
func itemsWantZips(p *enginePair, count int) (paths []string) {
	p.t.Helper()
	var want []string
	for _, file := range p.browser.saved(p.t)[p.earlier:] {
		if !regexp.MustCompile(itemsZipName).MatchString(file.Name) {
			p.t.Errorf("the files are saved as %q", file.Name)
		}
		want = append(want, file.Name+" "+savedWhole)
	}
	if len(want) != count {
		p.t.Fatalf("the browser has the downloads %q, want %d", want, count)
	}
	return p.wantSaved(want...)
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
	b := startChrome(t)

	t.Run("offer dismissed in the browser", func(t *testing.T) {
		p := newEnginePair(t, b, server)
		p.connect(false)
		own := p.peer.addGenerated("go.bin", 1000, goSeed)
		p.page.run(fmt.Sprintf(`tab.send("dismiss", {ids: [%q]})`, p.offerID("go.bin")))
		p.peer.waitOwn(own.ID, transfer.StateDeclined)
		p.wantStates(1, "dismissed")
	})

	t.Run("offer dismissed in the Go peer", func(t *testing.T) {
		p := newEnginePair(t, b, server)
		p.connect(false)
		p.addInPage("browser.bin", 1000, browserSeed)
		p.peer.engine.Dismiss(p.peer.waitOffer("browser.bin").ID)
		p.page.Wait(t, `tab.last("ownState", {state: "declined"})`)
		p.wantStates(1, "declined")
	})

	t.Run("dismissed in the browser during the transfer", func(t *testing.T) {
		p := newEnginePair(t, b, server)
		p.connect(false)
		big := p.peer.addGenerated("big.bin", bigFile, goSeed)
		next := p.peer.addGenerated("next.bin", smallFile, goSeed)
		// The page answers its own event, so the file cannot be complete.
		p.page.run(fmt.Sprintf(`tab.feed.subscribe(({type, id, state}) => {
			if (type === "receivedState" && id === %q && state === "receiving") tab.send("dismiss", {ids: [id]});
		})`, p.offerID("big.bin")))
		p.pull("big.bin")
		p.pull("next.bin")
		p.peer.waitOwn(big.ID, transfer.StateDeclined)
		p.peer.waitOwn(next.ID, transfer.StateDelivered)
		// The dismissal can come before the browser has begun the download.
		p.waitDownloads(1)
		want := []string{"next.bin completed"}
		if p.browser.saved(t)[p.earlier].Name == "big.bin" {
			want = []string{"big.bin cut", "next.bin completed"}
		}
		paths := p.wantSaved(want...)
		wantContent(t, paths[len(paths)-1], smallFile, goSeed)
		p.wantStates(2, "dismissed", "done")
	})

	t.Run("dismissed in the Go peer during the transfer", func(t *testing.T) {
		p := newEnginePair(t, b, server)
		p.connect(false)
		p.addInPage("big.bin", bigFile, browserSeed)
		p.addInPage("next.bin", smallFile, browserSeed)
		big, next := p.peer.waitOffer("big.bin"), p.peer.waitOffer("next.bin")
		p.peer.engine.Pull(big.ID, next.ID)
		p.peer.waitReceived(big.ID, transfer.StateReceiving)
		p.peer.engine.Dismiss(big.ID)
		done, _ := p.peer.waitReceived(next.ID, transfer.StateDone)
		wantContent(t, filepath.Join(p.peer.dir, done.SavedAs), smallFile, browserSeed)
		p.wantStates(2, "declined", "delivered")
		if _, err := os.Stat(filepath.Join(p.peer.dir, "big.bin")); !os.IsNotExist(err) {
			t.Errorf("the declined file is in the download directory: %v", err)
		}
	})
}

// Requirement "File changed since its offer" with a browser as receiver.
func TestEndToEndItemsGoFileChanged(t *testing.T) {
	server, _, _ := feedServer(t)
	b := startChrome(t)

	// wantReplaced waits until the changed item has left both lists.
	wantReplaced := func(p *enginePair, old transfer.OwnItem) {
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
		old := p.peer.addFile(path)
		p.offered("a.bin")
		changed := randomBytes(2000)
		writeFile(t, dir, "a.bin", changed)

		// Nobody watches a single file, so the pull finds the change.
		p.pull("a.bin")
		wantReplaced(p, old)
		if got, want := p.pageHistory(old.ID), []string{"pulled", "failed changed", "removed"}; !slices.Equal(got, want) {
			t.Errorf("the changed item was %q, want %q", got, want)
		}
		p.pull("a.bin")
		itemsWantFile(t, p.wantSaved("a.bin completed")[0], changed)
		p.wantStates(1, "done")
	})

	t.Run("same size during the transfer", func(t *testing.T) {
		p := newEnginePair(t, b, server)
		p.connect(false)
		dir := t.TempDir()
		path := writeFile(t, dir, "a.bin", nil)
		if err := os.Truncate(path, bigFile); err != nil {
			t.Fatal(err)
		}
		old := p.peer.addFile(path)
		p.pull("a.bin")
		p.waitRunning("a.bin")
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
		got := p.pageHistory(old.ID)
		if !slices.Equal(got[max(0, len(got)-2):], []string{"failed changed", "removed"}) || slices.Contains(got, "done") {
			t.Errorf("the changed item was %q", got)
		}
		p.pull("a.bin")
		p.peer.waitOwn(p.offerID("a.bin"), transfer.StateDelivered)
		data, err := os.ReadFile(p.wantSaved("a.bin cut", "a.bin completed")[1])
		if err != nil {
			t.Fatal(err)
		}
		if len(data) != bigFile || data[bigFile-1] != 1 {
			t.Errorf("the browser saved %d bytes of another version", len(data))
		}
		p.wantStates(1, "done")
	})

	t.Run("in a folder", func(t *testing.T) {
		p := newEnginePair(t, b, server)
		p.connect(false)
		dir := t.TempDir()
		writeFile(t, dir, "docs/a.txt", randomBytes(1000))
		p.peer.engine.AddFolder(filepath.Join(dir, "docs"))
		old, _ := waitEvent(p.peer, "the file of the folder", func(e transfer.OwnItem) bool { return e.Name == "docs/a.txt" })
		p.offered("docs/a.txt")
		changed := randomBytes(3000)
		writeFile(t, dir, "docs/a.txt", changed)

		// The watcher finds the change without a pull.
		wantReplaced(p, old)
		p.pull("docs/a.txt")
		itemsWantFile(t, p.wantSaved("a.txt completed")[0], changed)
		p.wantStates(1, "done")
	})
}

// Requirement "Chosen file changed", with both of its scenarios.
func TestEndToEndItemsBrowserFileChanged(t *testing.T) {
	p := itemsPair(t)
	dir := t.TempDir()
	path := writeFile(t, dir, "a.bin", randomBytes(200_000))
	itemsTab(p).drop(path)
	offer := p.peer.waitOffer("a.bin")
	writeFile(t, dir, "a.bin", randomBytes(300_000))
	kept := randomBytes(1000)
	itemsTab(p).drop(writeFile(t, dir, "kept.bin", kept))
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
	itemsTab(p).drop(writeFile(t, dir, "last.bin", kept))
	other.waitOffer("last.bin")
	if items := other.items(); len(items) != 2 {
		t.Errorf("the next peer lists %+v", items)
	}
	p.page.want(fmt.Sprintf(`tab.items()[%q].state`, offer.ID), `"failed"`)
}

// Scenario "Old photo" of "Differences from native clients". The user downloads the
// photos again, together, so the zip has their times.
func TestEndToEndItemsOldPhoto(t *testing.T) {
	p := itemsPair(t)
	dir := t.TempDir()
	want := itemsWrite(t, dir, map[string]int{"photo.jpg": 5000, "second.jpg": 6000})
	for name := range want {
		p.peer.addFile(filepath.Join(dir, name))
	}
	started := time.Now()
	p.pull("photo.jpg")
	info, err := os.Stat(p.wantSaved("photo.jpg completed")[0])
	if err != nil {
		t.Fatal(err)
	}
	// File systems store the time a little earlier than the clock says.
	if info.ModTime().Before(started.Add(-time.Second)) {
		t.Errorf("the saved photo has the time %v, want that of its download", info.ModTime())
	}

	p.pull("second.jpg")
	itemsWantFile(t, p.wantSaved("photo.jpg completed", "second.jpg completed")[1], want["second.jpg"])
	p.wantStates(2, "done")
	p.pull("photo.jpg", "second.jpg")
	p.waitDownloads(3)
	all := p.browser.saved(t)
	zipped := p.wantSaved("photo.jpg completed", "second.jpg completed", all[2].Name+" completed")[2]
	checkFolder(t, zipped, want)
	itemsWantEntries(t, zipped)
	p.wantStates(2, "done")
}

// Scenario "File downloaded last week" of "Differences from native clients". The
// file is still in the download folder, but the session of its download has ended
// and the page was loaded again, so the tab remembers nothing of it. Within one
// session it does: TestEndToEndReloadOfReceiver.
func TestEndToEndItemsDownloadedLastWeek(t *testing.T) {
	p := itemsPair(t)
	source := writeFile(t, t.TempDir(), "photo.jpg", randomBytes(50_000))
	own := p.peer.addFile(source)
	p.pull("photo.jpg")
	p.peer.waitOwn(own.ID, transfer.StateDelivered)
	saved := p.wantSaved("photo.jpg completed")[0]
	p.page.run(`tab.send("end")`)
	p.peer.close()

	tab := itemsTab(p)
	itemsOnLoad(tab, `{const now = Date.now; Date.now = () => now() + 7 * 24 * 60 * 60_000;}`)
	itemsLoad(tab, p.server)
	p.page.want(`tab.last("sessionSaved") ?? null`, "null")
	p.peer = newGoPeer(t, p.server, p.peer.dir)
	p.connect(false)
	again := p.peer.addFile(source)
	p.offered("photo.jpg")
	p.wantStates(1, "available")
	if got := p.pageHistory(again.ID); len(got) != 0 {
		t.Errorf("the new offer was %q", got)
	}
	p.wantSaved("photo.jpg completed")
	if _, err := os.Stat(saved); err != nil {
		t.Error(err)
	}
}

// itemsRestartFailed makes a file of the Go peer fail in a pull of automatic
// download, because the Go peer cannot read it any more, and then restarts the Go
// peer without any item.
func itemsRestartFailed(t *testing.T) (p *enginePair, source string) {
	t.Helper()
	p = itemsPair(t)
	source = generatedFile(t, "file.bin", smallFile, goSeed)
	own := p.peer.addFile(source)
	p.offered("file.bin")
	if err := os.Chmod(source, 0); err != nil {
		t.Fatal(err)
	}
	p.page.run(`tab.send("setAutoDownload", {on: true})`)
	p.waitInPage("file.bin", "failed read")
	p.wantStates(1, "failed read")
	if got, want := p.pageHistory(own.ID), []string{"pulled", "failed read"}; !slices.Equal(got, want) {
		t.Errorf("the file was %q, want %q", got, want)
	}
	if err := os.Chmod(source, 0o600); err != nil {
		t.Fatal(err)
	}

	p.page.run(`tab.send("end")`)
	p.peer.close()
	p.page.Wait(t, `tab.last("sessionEnded")`)
	p.peer = newGoPeer(t, p.server, p.peer.dir)
	return p, source
}

// itemsReconnect lets the page join the restarted Go peer.
func itemsReconnect(p *enginePair) {
	p.t.Helper()
	p.page.run(fmt.Sprintf(`tab.send("join", {code: %q})`, p.peer.host()))
	p.page.Wait(p.t, `tab.last("linkState")?.peer === "restarted"`)
}

// Scenario "Failed file that is gone" of "Interrupted items that are gone" in
// file-transfer, with the browser as receiver.
func TestEndToEndItemsFailedFileGone(t *testing.T) {
	p, _ := itemsRestartFailed(t)
	itemsReconnect(p)
	p.wantStates(0)
}

// Scenario "Failed item" of "Automatic download" in file-transfer, when the
// sender restarts and offers the failed file with a new identifier: the scenario
// "Failed file offered again" of "Refused content".
func TestEndToEndItemsFailedFileOfferedAgain(t *testing.T) {
	p, source := itemsRestartFailed(t)
	own := p.peer.addFile(source)
	itemsReconnect(p)
	p.page.Wait(t, fmt.Sprintf(`tab.last("offerReceived", {id: %q})`, own.ID))
	p.stayQuiet()
	if got := p.pageHistory(own.ID); len(got) != 0 {
		t.Errorf("automatic download took the failed file again: %q", got)
	}
	p.wantStates(1, "available")
	p.wantSaved()
}
