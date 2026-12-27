package pagetest

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"drop/internal/text"
	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

// inFirefox runs a scenario of the service worker with the Firefox of
// $DROP_FIREFOX. The page may open a second tab, which it reaches as
// globalThis.second: the tests drive one tab of Firefox.
func inFirefox(t *testing.T, scenario func(p *foxPage)) {
	t.Helper()
	binary := os.Getenv("DROP_FIREFOX")
	if binary == "" {
		t.Skip("set DROP_FIREFOX to a Firefox binary to use the page with it")
	}
	p := openFirefox(t, binary, newLiveSite(t), int(widths[1]), `user_pref("dom.disable_open_during_load", false);`)
	p.checkCollector()
	defer p.report()
	p.firstVisit()
	p.waitFor("the worker", controlledBy(ownWorker))
	scenario(p)
}

// openSecond loads the site in another tab. The tab of the test is hidden from
// then on and draws no frames. A tab that a page opens gets a copy of its session
// storage and would continue its session, which one that the user opens does not.
func (p *foxPage) openSecond() {
	p.t.Helper()
	enginetest.EvalFirefox[any](p.t, p.Firefox, `void (() => {
		const kept = sessionStorage.getItem("session");
		sessionStorage.removeItem("session");
		globalThis.second = globalThis.open("/");
		sessionStorage.setItem("session", kept);
	})()`)
	p.waitFor("the second tab", `globalThis.second.document.documentElement.dataset.drop === "started"`)
}

func (p *foxPage) closeSecond() {
	p.t.Helper()
	enginetest.EvalFirefox[any](p.t, p.Firefox, `globalThis.second.close()`)
	p.waitFor("the tab in front", `document.visibilityState === "visible"`)
}

// Covers "Update during a download". Firefox reports a download as finished that
// a new worker cuts, so only its content counts.
func TestWorkerUpdateDuringADownloadInFirefox(t *testing.T) {
	inFirefox(t, func(p *foxPage) {
		p.site.slow(mib)
		other := p.join()
		dir := writeLive(p.t, map[string]int64{"grande.bin": 24 * mib, "depois.bin": 5 * mib})
		big, later := filepath.Join(dir, "grande.bin"), filepath.Join(dir, "depois.bin")
		own := other.add(big)
		enginetest.EvalFirefox[any](p.t, p.Firefox, watchTakeovers)
		p.act("received", "grande.bin", "download")
		other.waitMoved(own.ID)

		p.site.deployNext()
		p.openSecond()
		p.waitFor("a worker that waits", nextWorkerWaits)
		time.Sleep(3 * time.Second) // It asks every second.
		if got := other.history(0, own.ID); got[len(got)-1] != "sending" {
			p.t.Errorf("the Go peer had the file as %q before the end of the wait", got)
		}
		if !p.is("globalThis.takeovers === 0") || !p.is(oldStores+".then((count) => count === 1)") {
			p.t.Error("a worker took over during the download")
		}

		p.site.fast()
		wantSame(p.t, p.waitSaved("grande.bin", 24*mib), big)
		other.waitOwn(0, own.ID, transfer.StateDelivered)
		p.waitFor("the next worker", nextWorkerRuns)
		p.waitFor("the end of the old store", oldStores+".then((count) => count === 0)")

		p.closeSecond()
		p.waitRow("received", "grande.bin", text.DownloadState(string(transfer.StateDone)))
		other.add(later)
		p.act("received", "depois.bin", "download")
		wantSame(p.t, p.waitSaved("depois.bin", 5*mib), later)
		p.waitRow("received", "depois.bin", text.DownloadState(string(transfer.StateDone)))
		p.wantStreamed(2)
	})
}

// Covers "Update without a download".
func TestWorkerUpdateWithoutADownloadInFirefox(t *testing.T) {
	inFirefox(t, func(p *foxPage) {
		other := p.join()
		path := filepath.Join(writeLive(p.t, map[string]int64{"depois.bin": 5 * mib}), "depois.bin")
		enginetest.EvalFirefox[any](p.t, p.Firefox, watchTakeovers)
		p.site.deployNext()
		p.openSecond()
		p.waitFor("the next worker", nextWorkerRuns)
		p.closeSecond()
		p.wantText(link, text.LinkState("connected"))
		other.add(path)
		p.act("received", "depois.bin", "download")
		wantSame(p.t, p.waitSaved("depois.bin", 5*mib), path)
		p.waitRow("received", "depois.bin", text.DownloadState(string(transfer.StateDone)))
		p.wantStreamed(1)
	})
}

// After a reload with Shift, Firefox sends the frames of the page past the worker.
// The page notices it at the first download, which ends at once, and holds the
// next ones in memory.
func TestPageLoadedPastTheWorkerInFirefox(t *testing.T) {
	inFirefox(t, func(p *foxPage) {
		// The answer of the server is a page that no frame may show.
		p.allowed = downloadPrefix
		enginetest.EvalFirefox[any](p.t, p.Firefox, `void (() => {
			globalThis.isOld = true;
			location.reload(true);
		})()`)
		for limit := time.Now().Add(liveTimeout); ; time.Sleep(50 * time.Millisecond) {
			var isNew bool
			// An error means that the document is being replaced.
			if err := p.Try("globalThis.isOld !== true && "+started, &isNew); err == nil && isNew {
				break
			}
			if time.Now().After(limit) {
				p.t.Fatal("the page was not loaded again")
			}
		}
		other := p.join()
		path := filepath.Join(writeLive(p.t, map[string]int64{"a.bin": 5 * mib}), "a.bin")
		own := other.add(path)
		p.act("received", "a.bin", "download")
		begun := time.Now()
		p.waitText(p.rowOf("received", "a.bin"), text.OfferedNote("refused"))
		p.t.Logf("refused after %v", time.Since(begun))
		if took := time.Since(begun); took > 10*time.Second {
			p.t.Errorf("refused after %v, want at once", took)
		}
		if got := p.site.asked(downloadPrefix); got != 1 {
			p.t.Errorf("%d requests for downloads reached the server, want 1", got)
		}
		p.waitText(memoryLimit, "Esta janela só recebe até 512 MB por vez.")
		other.waitOwn(0, own.ID, transfer.StateOffered)

		p.act("received", "a.bin", "download")
		wantSame(p.t, p.waitSaved("a.bin", 5*mib), path)
		p.waitRow("received", "a.bin", text.DownloadState(string(transfer.StateDone)))
		other.waitOwn(0, own.ID, transfer.StateDelivered)
	})
}
