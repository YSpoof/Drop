package desktop

import (
	"path/filepath"
	"testing"

	"drop/internal/text"
	"drop/internal/transfer"
)

// A download ends while the window is minimized: "Window minimized" of "Notice at
// the end of transfers". Nobody was asked, and nobody changed the setting.
func TestEndToEndNotice(t *testing.T) {
	const size, fast = 8 * mib, 2 * mib
	ua := newUserApp(t)
	ua.firstStart()
	ua.call("Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": `
		globalThis.shown = [];
		globalThis.Notification = class extends Notification {
			constructor(title, options) {
				super(title, options);
				this.onshow = () => shown.push(title + "|" + options.body);
			}
		};`})
	ua.reload()
	other := newOtherDevice(ua.wholeApp)
	ua.joins(other)
	source := newPacedSource(t, filepath.Join(newFiles(t, map[string]int64{"filme.mp4": size}), "filme.mp4"), fast)
	film := other.addPaced(source)
	ua.tap(action("received", "filme.mp4", text.ActionDownload))
	other.untilSent(0, film.ID, 0)

	ua.minimize()
	source.hurry()
	other.untilOwn(0, film.ID, transfer.StateDelivered)
	ua.until("shown.length > 0")
	if got, want := ua.eval("shown.join()"), "As transferências terminaram|1 arquivo recebido."; got != want {
		t.Errorf("the notifications are %q, want %q", got, want)
	}
	ua.close()
}

// minimize minimizes the window, as its own button does.
func (p *windowPage) minimize() {
	p.Helper()
	id := p.call("Browser.getWindowForTarget", nil)["windowId"]
	p.call("Browser.setWindowBounds", map[string]any{"windowId": id, "bounds": map[string]any{"windowState": "minimized"}})
	p.until("document.hidden")
}
