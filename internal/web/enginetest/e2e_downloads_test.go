package enginetest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/chromedp"

	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

// zipPart is the size of the files of a zip that fails in the middle.
const zipPart = 4 << 20

// zipOfEight offers eight loose files of the Go peer, each with its number as the
// seed of its content.
func zipOfEight(p *enginePair) (names []string, items []transfer.OwnItem, paths []string) {
	p.t.Helper()
	for i := range 8 {
		name := fmt.Sprintf("part %d.bin", i)
		path := generatedFile(p.t, name, zipPart, int64(i))
		names, paths = append(names, name), append(paths, path)
		items = append(items, p.peer.addFile(path))
	}
	return names, items, paths
}

// wantZipOf checks a zip with generated files that have the size zipPart, by their
// seeds.
func wantZipOf(t *testing.T, path string, seeds map[string]int64) {
	t.Helper()
	want := map[string]string{}
	for name, seed := range seeds {
		want[name] = hashOf(t, testContent(zipPart, seed))
	}
	wantZipHashes(t, path, want)
}

// wantOffered checks that the other files of a failed download are offers on both
// sides, and never failed at the Go peer.
func wantOffered(p *enginePair, items []transfer.OwnItem, except int) {
	p.t.Helper()
	for i, item := range items {
		if i == except {
			continue
		}
		p.waitInPage(item.Name, "available interrupted")
		waitEvent(p.peer, "the offer of "+item.Name+" again", func(e transfer.OwnState) bool {
			return e.ID == item.ID && e.State == transfer.StateOffered
		})
		history := p.peer.ownHistory(item.ID, 0)
		if slices.ContainsFunc(history, func(state string) bool {
			return strings.HasPrefix(state, "failed") || state == "delivered" || state == "removed"
		}) {
			p.t.Errorf("the Go peer had %s as %q", item.Name, history)
		}
	}
}

// zipName returns the name of the first download, a zip of loose files.
func zipName(p *enginePair) string {
	p.t.Helper()
	p.waitDownloads(1)
	name := p.browser.saved(p.t)[p.earlier].Name
	if !regexp.MustCompile(itemsZipName).MatchString(name) {
		p.t.Fatalf("the files are saved as %q", name)
	}
	return name
}

// lastName returns the name of the last download of so many.
func lastName(p *enginePair, count int) string {
	p.t.Helper()
	p.waitDownloads(count)
	return p.browser.saved(p.t)[p.earlier+count-1].Name
}

// Scenario "Unreadable file in a folder" of "Zip that fails".
func TestEndToEndDownloadsZipWithUnreadableFile(t *testing.T) {
	p := itemsPair(t)
	names, items, paths := zipOfEight(p)
	const bad = 4
	p.offered(names...)
	if err := os.Chmod(paths[bad], 0); err != nil {
		t.Fatal(err)
	}
	p.pull(names...)
	p.waitInPage(names[bad], "failed read")
	wantOffered(p, items, bad)
	p.peer.wantOwnHistory(items[bad], 0, "queued", "sending", "failed read")
	p.wantStates(8, "available interrupted", "failed read")
	cut := zipName(p) + " cut"
	p.wantSaved(cut)
	p.page.Wait(t, `tab.last("transfersEnded")`)
	p.page.want(`tab.last("transfersEnded")`, `{"type":"transfersEnded","received":0,"delivered":0,"failed":8}`)

	// The others can be pulled again without it.
	others := slices.Delete(slices.Clone(names), bad, bad+1)
	p.pull(others...)
	for _, name := range others {
		p.waitInPage(name, "done")
	}
	whole := p.wantSaved(cut, lastName(p, 2)+" completed")[1]
	seeds := map[string]int64{}
	for i, name := range names {
		seeds[name] = int64(i)
	}
	delete(seeds, names[bad])
	wantZipOf(t, whole, seeds)
	p.wantStates(8, "done", "failed read")

	// And so can the failed one when it can be read.
	if err := os.Chmod(paths[bad], 0o600); err != nil {
		t.Fatal(err)
	}
	p.pull(names[bad])
	p.waitInPage(names[bad], "done")
	alone := p.wantSaved(cut, lastName(p, 2)+" completed", names[bad]+" completed")[2]
	wantContent(t, alone, zipPart, bad)
	p.wantStates(8, "done")
}

// A file of a zip that changed since its offer fails the zip, and is offered with
// its new content.
func TestEndToEndDownloadsZipWithChangedFile(t *testing.T) {
	p := itemsPair(t)
	names, items, paths := zipOfEight(p)
	const changed = 4
	p.offered(names...)
	content := randomBytes(zipPart + 5)
	if err := os.WriteFile(paths[changed], content, 0o600); err != nil {
		t.Fatal(err)
	}
	p.pull(names...)
	p.page.Wait(t, fmt.Sprintf(`tab.last("offerRemoved", {id: %q})`, items[changed].ID))
	if got, want := p.pageHistory(items[changed].ID), []string{"pulled", "failed changed", "removed"}; !slices.Equal(got, want) {
		t.Errorf("the changed file was %q, want %q", got, want)
	}
	p.peer.wantOwnHistory(items[changed], 0, "queued", "sending", "failed changed", "removed")
	wantOffered(p, items, changed)
	p.page.Wait(t, fmt.Sprintf(`tab.offers(%q)[0] !== %q`, names[changed], items[changed].ID))
	p.wantStates(8, "available", "available interrupted")
	cut := zipName(p) + " cut"
	p.wantSaved(cut)

	p.pull(names...)
	for _, name := range names {
		p.waitInPage(name, "done")
	}
	whole := p.wantSaved(cut, lastName(p, 2)+" completed")[1]
	want := map[string]string{}
	for i, name := range names {
		want[name] = hashOf(t, testContent(zipPart, int64(i)))
	}
	want[names[changed]] = hashOf(t, strings.NewReader(string(content)))
	wantZipHashes(t, whole, want)
	p.wantStates(8, "done")
}

// Requirement "Limit without a service worker", with both of its scenarios, and
// "Private window" of "Downloads without a service worker".
func TestEndToEndDownloadsWithoutWorker(t *testing.T) {
	server, _, _ := feedServer(t)
	p := newEnginePairOn(t, startChrome(t), server, "engine.html?withoutWorker")
	p.page.Wait(t, `tab.last("browserInfo").fileLimit`)
	p.page.want(`tab.last("browserInfo")`, `{"type":"browserInfo","fileLimit":536870912,"missing":[]}`)
	p.connect(false)

	path := writeFile(t, t.TempDir(), "large.bin", nil)
	if err := os.Truncate(path, 600<<20); err != nil {
		t.Fatal(err)
	}
	large := p.peer.addFile(path)
	const third = 200 << 20
	names := []string{"a.bin", "b.bin", "c.bin"}
	var items []transfer.OwnItem
	for i, name := range names {
		items = append(items, p.peer.addGenerated(name, third, int64(i)))
	}

	p.pull("large.bin")
	p.page.want(`tab.seen.filter(({type}) => type === "commandFailed")`,
		`[{"type":"commandFailed","command":"pull","reason":"fileLimit"}]`)
	p.pull(names...)
	p.page.want(`tab.last("commandFailed")`, `{"type":"commandFailed","command":"pull","reason":"zipLimit"}`)
	p.page.want(`tab.seen.filter(({type}) => type === "receivedState")`, "[]")
	// Automatic download leaves them to the user.
	p.page.run(`tab.send("setAutoDownload", {on: true})`)
	p.stayQuiet()
	p.page.run(`tab.send("setAutoDownload", {on: false})`)
	p.wantStates(4, "available")
	for _, item := range append(items, large) {
		p.peer.wantOwnHistory(item, 0)
	}

	for _, name := range names {
		p.pull(name)
	}
	for i, item := range items {
		p.peer.waitOwn(item.ID, transfer.StateDelivered)
		p.peer.wantOwnHistory(item, 0, "queued", "sending", "sent", "delivered")
		p.waitInPage(names[i], "done")
	}
	for i, path := range p.wantSaved("a.bin completed", "b.bin completed", "c.bin completed") {
		wantContent(t, path, third, int64(i))
	}
	p.peer.wantOwnHistory(large, 0)
	p.wantStates(4, "available", "done")
}

// Scenario "Cancelled in the browser" of "Interrupted download".
func TestEndToEndDownloadsCancelledInBrowser(t *testing.T) {
	server, _, _ := feedServer(t)
	b := startChrome(t)
	p := newEnginePair(t, b, server)
	p.connect(false)
	big := p.peer.addGenerated("big.bin", bigFile, goSeed)
	next := p.peer.addGenerated("next.bin", smallFile, goSeed)
	p.pull("big.bin")
	p.pull("next.bin")
	p.waitRunning("big.bin")
	p.page.Wait(t, fmt.Sprintf(`tab.content.arrived > %d`, bigFile/8))
	b.cancel(t, "big.bin")

	p.peer.waitOwn(next.ID, transfer.StateDelivered)
	wantContent(t, p.wantSaved("big.bin cut", "next.bin completed")[1], smallFile, goSeed)
	p.waitInPage("big.bin", "available interrupted")
	if got, want := p.pageHistory(big.ID), []string{"pulled", "receiving", "available interrupted"}; !slices.Equal(got, want) {
		t.Errorf("the page had big.bin as %q, want %q", got, want)
	}
	p.peer.wantOwnHistory(big, 0, "queued", "sending", "offered")
	p.wantStates(2, "available interrupted", "done")
	if arrived := value[int64](t, p.page, `tab.content.arrived`); arrived >= bigFile {
		t.Error("big.bin had arrived before it was cancelled")
	}
	p.page.Wait(t, `tab.last("transfersEnded")`)
	p.page.want(`tab.last("transfersEnded")`, `{"type":"transfersEnded","received":1,"delivered":0,"failed":1}`)

	p.pull("big.bin")
	p.peer.waitOwn(big.ID, transfer.StateDelivered)
	wantContent(t, p.wantSaved("big.bin cut", "next.bin completed", "big.bin completed")[2], bigFile, goSeed)
	p.wantStates(2, "done")
}

// Requirements "Downloading a finished file again" and "Second download that ends
// early", and "Delivered item pulled again" and "Withdrawing an offer" of
// file-transfer.
func TestEndToEndDownloadsAgain(t *testing.T) {
	p := itemsPair(t)
	own := p.peer.addGenerated("go.bin", bigFile, goSeed)
	p.pull("go.bin")
	p.peer.waitOwn(own.ID, transfer.StateDelivered)
	p.waitInPage("go.bin", "done")
	wantAgain := func(want bool) {
		t.Helper()
		p.page.want(`Object.values(tab.items()).map(({again}) => again)`, fmt.Sprintf("[%t]", want))
	}
	wantAgain(true)
	delivered := p.peer.count()
	wantContent(t, p.wantSaved("go.bin completed")[0], bigFile, goSeed)

	// pullAgain returns when an eighth of the file has arrived once more.
	pullAgain := func(downloads int) {
		t.Helper()
		arrived := value[int64](t, p.page, `tab.content.arrived`)
		p.pull("go.bin")
		p.waitDownloads(downloads)
		p.page.Wait(t, fmt.Sprintf(`tab.content.arrived > %d`, arrived+bigFile/8))
	}
	pullAgain(2)
	p.page.run(`tab.send("stop", {ids: tab.offers("go.bin")})`)
	p.waitInPage("go.bin", "done interrupted")
	wantAgain(true)
	p.wantSaved("go.bin completed", "go.bin cut")
	p.wantStates(1, "done interrupted")
	p.peer.wantOwnHistory(own, delivered, "queued", "sending", "delivered")

	p.pull("go.bin")
	p.waitInPage("go.bin", "done")
	wantAgain(true)
	wantContent(t, p.wantSaved("go.bin completed", "go.bin cut", "go.bin completed")[2], bigFile, goSeed)
	p.wantStates(1, "done")
	// It was never an offer again, so its sender counts it once.
	p.peer.wantOwnHistory(own, delivered, "queued", "sending", "delivered", "queued", "sending", "sent", "delivered")

	pullAgain(4)
	p.peer.engine.Remove(own.ID)
	p.waitInPage("go.bin", "done interrupted")
	wantAgain(false)
	wanted := []string{"go.bin completed", "go.bin cut", "go.bin completed", "go.bin cut"}
	p.wantSaved(wanted...)

	// Without a running download only the action goes.
	other := p.peer.addGenerated("other.bin", smallFile, goSeed)
	p.pull("other.bin")
	p.peer.waitOwn(other.ID, transfer.StateDelivered)
	p.waitInPage("other.bin", "done")
	p.peer.engine.Remove(other.ID)
	p.page.Wait(t, `Object.values(tab.items()).every(({again}) => !again)`)
	p.waitInPage("other.bin", "done")
	p.pull("go.bin", "other.bin")
	p.pull("other.bin")
	p.stayQuiet()
	p.waitInPage("go.bin", "done interrupted")
	p.waitInPage("other.bin", "done")
	if items := p.peer.items(); len(items) != 0 {
		t.Errorf("the Go peer lists %+v", items)
	}
	p.wantSaved(append(wanted, "other.bin completed")...)
}

// chromeDownloads allows or denies the downloads of the browser.
func chromeDownloads(t *testing.T, b *chromeBrowser, behavior browser.SetDownloadBehaviorBehavior) {
	t.Helper()
	params := browser.SetDownloadBehaviorParams{Behavior: behavior, EventsEnabled: new(true)}
	if behavior != browser.SetDownloadBehaviorBehaviorDeny {
		params.DownloadPath = b.folder
	}
	if _, err := chromedp.CallBrowser(enginetest.ContextOf(b.Browser), browser.SetDownloadBehavior, params); err != nil {
		t.Fatal(err)
	}
}

// A browser that allows no downloads ends each at once. This stands for every end
// by the browser itself, as with a full disk.
func TestEndToEndDownloadsDenied(t *testing.T) {
	server, _, _ := feedServer(t)
	b := startChrome(t)
	p := newEnginePair(t, b, server)
	p.connect(false)
	chromeDownloads(t, b, browser.SetDownloadBehaviorBehaviorDeny)
	own := p.peer.addGenerated("go.bin", bigFile, goSeed)
	p.pull("go.bin")
	p.waitInPage("go.bin", "available interrupted")
	p.wantStates(1, "available interrupted")
	p.wantSaved("go.bin cut")
	p.peer.wantOwnHistory(own, 0, "queued", "sending", "offered")
	if files, err := os.ReadDir(b.folder); err != nil || len(files) != 0 {
		t.Errorf("the download folder has %v, %v", files, err)
	}

	chromeDownloads(t, b, browser.SetDownloadBehaviorBehaviorAllowAndName)
	p.pull("go.bin")
	p.peer.waitOwn(own.ID, transfer.StateDelivered)
	path := p.wantSaved("go.bin cut", "go.bin completed")[1]
	wantContent(t, filepath.Join(b.folder, filepath.Base(path)), bigFile, goSeed)
	p.wantStates(1, "done")
}
