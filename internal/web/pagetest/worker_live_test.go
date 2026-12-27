package pagetest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/text"
	"drop/internal/transfer"
	"drop/internal/web"
	"drop/internal/web/enginetest"
)

// The service worker as part of the real page, with the real engine and a Go
// engine as the other device.

const memoryLimit = receivedTray + " [data-part=memoryLimit]"

// Covers "Addresses of running downloads".
func TestWorkerAnswersOnlyRunningDownloads(t *testing.T) {
	onSite(t, newLiveSite(t), widths[1], func(p *livePage) {
		// Chrome writes each answer 404 to the console.
		p.allowed = "status of 404"
		p.site.slow(mib)
		other := p.connect()
		path := filepath.Join(writeLive(p.t, map[string]int64{"filme.mp4": 16 * mib}), "filme.mp4")
		own := other.add(path)
		p.act("received", "filme.mp4", "download")
		other.waitMoved(own.ID)
		address := strings.TrimPrefix(p.waitBegun("filme.mp4", 1).address, p.site.url)
		for _, each := range []string{address, address, downloadPrefix + "other", downloadPrefix} {
			got := enginetest.Eval[string](p.t, p.Page, fmt.Sprintf(
				`fetch(%q).then(async (answer) => answer.status + " " + await answer.text())`, each))
			if got != "404 " {
				p.t.Errorf("%s: %q, want an empty 404", each, got)
			}
		}
		if got := p.site.asked(downloadPrefix); got != 0 {
			p.t.Errorf("%d requests for downloads reached the server", got)
		}
		// A program of the server goes past the worker meanwhile.
		enginetest.Eval[any](p.t, p.Page, `fetch("/downloads/drop").then(() => null)`)
		if got := p.site.asked("/downloads/drop"); got != 1 {
			p.t.Errorf("%d requests for a program reached the server, want 1", got)
		}
		for _, problem := range p.browser.Problems() {
			if !strings.HasSuffix(problem, "status 404") {
				p.t.Error(problem)
			}
		}
		p.waitDownload("filme.mp4", transfer.StateReceiving)
		p.site.fast()
		p.saved("filme.mp4", path)
		p.wantDownloadAgain("filme.mp4")
	})
}

// Covers "Without a service worker" and "Download that is too large for the
// window" with a site that registers none.
func TestPageWithoutWorkerDownloads(t *testing.T) {
	for _, width := range widths {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			onSite(t, newLiveSiteOf(t, web.Config{Manifest: true}), width, func(p *livePage) {
				p.inMemory = true
				other := p.connect()
				dir := writeLive(p.t, map[string]int64{"cem.bin": 100 * mib, "grande.bin": 0})
				if err := os.Truncate(filepath.Join(dir, "grande.bin"), 600*mib); err != nil {
					p.t.Fatal(err)
				}
				own := other.add(filepath.Join(dir, "cem.bin"))
				large := other.add(filepath.Join(dir, "grande.bin"))
				p.rowOf("received", "grande.bin")
				p.look("received")
				p.waitText(memoryLimit, "Esta janela só recebe até 512 MB por vez.")

				p.act("received", "grande.bin", "download")
				p.waitToast(text.CommandFailed("fileLimit"))
				p.waitDownload("grande.bin", transfer.StateAvailable)
				p.tap(downloadAll)
				p.waitToast(text.CommandFailed("zipLimit"))
				p.waitDownload("cem.bin", transfer.StateAvailable)
				p.wantVisible(p.rowOf("received", "grande.bin")+" [data-part=note]", false)

				p.act("received", "cem.bin", "download")
				p.saved("cem.bin", filepath.Join(dir, "cem.bin"))
				p.wantDownloadAgain("cem.bin")
				other.waitOwn(0, own.ID, transfer.StateDelivered)
				other.wantHistory(0, large.ID)
			})
		})
	}
}

// A page that was loaded with Shift has no worker at its start and asks for it.
func TestPageLoadedPastTheWorker(t *testing.T) {
	onSite(t, newLiveSite(t), widths[1], func(p *livePage) {
		p.onEachLoad(`globalThis.controlledAtStart = navigator.serviceWorker?.controller != null;`)
		p.firstVisit()
		p.Wait(p.t, controlledBy(ownWorker))
		run(p.t, p.Page, chromedp.Navigate(p.site.url+"/"))
		p.Wait(p.t, started+" && controlledAtStart") // An ordinary load.
		ignore := true
		if _, err := chromedp.Call(p.Context(), page.Reload, page.ReloadParams{IgnoreCache: &ignore}); err != nil {
			p.t.Fatal(err)
		}
		p.waitUntil(func() (string, bool) {
			// An error means that the document is being replaced.
			isNew, err := chromedp.Run(p.Context(), chromedp.Evaluate[bool](started+" && !controlledAtStart"))
			return "", err == nil && isNew
		}, "a page without a worker at its start")
		other := p.join()
		path := filepath.Join(writeLive(p.t, map[string]int64{"a.bin": 5 * mib}), "a.bin")
		own := other.add(path)
		p.act("received", "a.bin", "download")
		p.saved("a.bin", path)
		p.wantDownloadAgain("a.bin")
		other.waitOwn(0, own.ID, transfer.StateDelivered)
		p.wantVisible(memoryLimit, false)
	})
}

// What an update of the worker does to an open page. The pages of both browsers
// have these expressions.
const (
	// watchTakeovers marks the document and counts the workers that take it over.
	watchTakeovers = `void (() => {
		globalThis.isSameDocument = true;
		globalThis.takeovers = 0;
		navigator.serviceWorker.addEventListener("controllerchange", () => { globalThis.takeovers++; });
	})()`
	nextWorkerWaits = `navigator.serviceWorker.getRegistration("/").then(async ({installing}) => (
		installing !== null && (await caches.keys()).includes("dropWeb-` + nextBuildName + `")))`
	nextWorkerRuns = `globalThis.isSameDocument && globalThis.takeovers === 1 &&
		navigator.serviceWorker.controller.state === "activated"`
	oldStores = `caches.keys().then((names) => names.filter((name) => name !== "dropWeb-` + nextBuildName + `").length)`
)

// Covers "Update during a download": another tab brings the worker of the next
// build while this one downloads.
func TestWorkerUpdateDuringADownload(t *testing.T) {
	onSite(t, newLiveSite(t), widths[1], func(p *livePage) {
		p.site.slow(mib)
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{"grande.bin": 24 * mib, "depois.bin": 5 * mib})
		big, later := filepath.Join(dir, "grande.bin"), filepath.Join(dir, "depois.bin")
		own := other.add(big)
		p.Wait(p.t, controlledBy(ownWorker))
		enginetest.Eval[any](p.t, p.Page, watchTakeovers)
		p.act("received", "grande.bin", "download")
		other.waitMoved(own.ID)

		p.site.deployNext()
		second := p.tab(widths[1])
		second.open("/")
		second.waitUntil(func() (string, bool) {
			return "", enginetest.Eval[bool](p.t, second.Page, nextWorkerWaits)
		}, "a worker that waits")
		time.Sleep(3 * time.Second) // It asks every second.
		p.waitDownload("grande.bin", transfer.StateReceiving)
		if got := enginetest.Eval[int](p.t, p.Page, "takeovers"); got != 0 {
			p.t.Errorf("%d workers took over during the download", got)
		}
		if got := enginetest.Eval[int](p.t, p.Page, oldStores); got != 1 {
			p.t.Errorf("%d stores of the old build during the download, want 1", got)
		}

		p.site.fast()
		p.saved("grande.bin", big)
		p.wantDownloadAgain("grande.bin")
		p.Wait(p.t, nextWorkerRuns)
		p.waitUntil(func() (string, bool) { return "", enginetest.Eval[int](p.t, p.Page, oldStores) == 0 }, "the end of the old store")

		other.add(later)
		p.act("received", "depois.bin", "download")
		p.saved("depois.bin", later)
		p.wantDownloadAgain("depois.bin")
		p.wantText(link, text.LinkState("connected"))
	})
}

// Covers "Update without a download": the page only sends a file meanwhile.
func TestWorkerUpdateWithoutADownload(t *testing.T) {
	onSite(t, newLiveSite(t), widths[1], func(p *livePage) {
		p.site.slow(mib)
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{"grande.bin": 24 * mib, "depois.bin": 5 * mib})
		big, later := filepath.Join(dir, "grande.bin"), filepath.Join(dir, "depois.bin")
		p.Wait(p.t, controlledBy(ownWorker))
		enginetest.Eval[any](p.t, p.Page, watchTakeovers)
		p.addFiles(big)
		offered := other.waitOffer("grande.bin")
		other.engine.Pull(offered.ID)
		other.waitMoved(offered.ID)

		p.site.deployNext()
		second := p.tab(widths[1])
		second.open("/")
		p.Wait(p.t, nextWorkerRuns)
		p.waitSent("grande.bin", transfer.StateSending)
		p.site.fast()
		wantSame(p.t, other.received(offered.ID), big)
		p.waitSent("grande.bin", transfer.StateDelivered)

		other.add(later)
		p.act("received", "depois.bin", "download")
		p.saved("depois.bin", later)
		p.wantDownloadAgain("depois.bin")
		if !p.is("globalThis.isSameDocument") {
			p.t.Error("the page was loaded again")
		}
	})
}
