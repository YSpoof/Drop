package pagetest

import (
	"net/http"
	"strings"
	"testing"

	"drop/internal/text"
	"drop/internal/web"
	"drop/internal/web/assets"
	"drop/internal/web/enginetest"
)

// What the page shares with the public one says nothing wrong while the app does
// not answer.
func TestDesktopAwaySharedNotices(t *testing.T) {
	d := openDesktop(t, "")
	away := func() {
		t.Helper()
		d.waitFor(`document.querySelector("#appUnreachable").checkVisibility()`)
	}
	// The browser reports each refused attempt.
	defer func() {
		for _, problem := range d.browser.Problems() {
			if !strings.Contains(problem, "/feed") {
				t.Error(problem)
			}
		}
	}()

	d.load()
	d.attach(linuxInfo(nil))
	d.openMenu(settingsSheet)
	d.click(saveSettings)
	d.wantToasts(settingsSaved) // While the app answers.
	d.app.away.Store(true)
	d.app.ws.CloseNow()
	away()
	d.waitFor(`document.querySelectorAll("#toasts [data-kind]").length === 0`)
	d.openMenu(settingsSheet)
	d.click(nameInput)
	d.insert("Ana")
	d.click(saveSettings)
	d.wantVisible(settingsSheet, false)
	noSuccess := func() {
		t.Helper()
		if n := enginetest.Eval[int](t, d.Page, `document.querySelectorAll("#toasts [data-kind=success]").length`); n > 0 {
			t.Errorf("%d messages say that it worked", n)
		}
	}
	noSuccess()
	d.openMenu(statsSheet)
	d.confirm("#resetStats")
	noSuccess()
	d.waitToast("error", text.CommandFailed("unknown"))

	d.navigate() // An app that does not answer the first load.
	away()
	if !d.is(`getComputedStyle(document.querySelector("#notStarted")).display === "none"`) {
		t.Error("the page would say after 10 seconds that it did not start")
	}
}

// An entry of the desktop app that never came to its first line leaves the
// document without its mark, although other modules of the app have run.
func TestDesktopEntryThatDoesNotRun(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/", web.New(web.Config{Entry: "/broken.js"}))
	mux.HandleFunc("/broken.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Write([]byte(`import "` + assets.Static.URL("ui/desktopShell.js") + `"; export {};`))
	})
	p := &feedPage{open(t, mux), t}
	if enginetest.Eval[bool](t, p.Page, `"desktop" in document.documentElement.dataset`) {
		t.Fatal("the document is marked")
	}
	p.lateAt("10_100")
	p.wantText(notStarted, text.NotStartedTitle+" "+text.NotStarted)
}
