package pagetest

import (
	"path/filepath"
	"testing"

	"drop/internal/web/enginetest"
)

// The service worker takes a download by the navigation of a hidden frame. The
// page guards against leaving it during a transfer, and that guard must not take
// the navigation of a frame for one of the page: no question, and no file lost.
func TestNoQuestionForTheFramesOfDownloads(t *testing.T) {
	onSite(t, newLiveSite(t), widths[1], func(p *livePage) {
		p.site.slow(mib)
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{"primeiro.bin": 6 * mib, "segundo.bin": 6 * mib})
		first, second := filepath.Join(dir, "primeiro.bin"), filepath.Join(dir, "segundo.bin")
		other.add(first)
		other.add(second)
		p.act("received", "primeiro.bin", "download")
		p.waitBegun("primeiro.bin", 1)
		p.act("received", "segundo.bin", "download")
		p.waitBegun("segundo.bin", 1)
		if !p.is(`!dispatchEvent(new Event("beforeunload", {cancelable: true}))`) {
			t.Error("the guard is off while the second download runs")
		}
		p.saved("primeiro.bin", first)
		p.saved("segundo.bin", second)
		p.wantDownloadAgain("segundo.bin")
		if got := enginetest.Eval[int](p.t, p.Page, `document.querySelectorAll("iframe[hidden]").length`); got != 2 {
			t.Errorf("%d hidden frames, want one for each download", got)
		}
		if got := p.questions(); got != 0 {
			t.Errorf("the browser asked %d times", got)
		}
	})
}
