// Package pagetest tests the pages of the web app in headless Chrome. The tests
// run with make test-web.
package pagetest

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/yspoof/templstack/ui"

	"drop/internal/web"
	"drop/internal/web/assets"
	"drop/internal/web/enginetest"
	"drop/internal/web/pagetest/testdata/kept"
)

// addRow adds a file to the first tray as the scripts of the app do.
const addRow = `(name) => {
	const row = document.getElementById("fileRow").content.firstElementChild.cloneNode(true);
	row.querySelector("[data-part=name]").textContent = name;
	document.querySelector("#trays [data-tray=own]").append(row);
	return row;
}`

// open serves the pages of tree and opens the first one. Each message in the
// console of the page fails the test.
func open(t *testing.T, tree http.Handler) *enginetest.Page {
	t.Helper()
	server := enginetest.NewServer(t)
	server.Handle(assets.Path, assets.Static)
	server.Handle("/", ui.HostsFunc(tree, func(string) bool { return true }))
	page := enginetest.NewProfile(t).Start(t).Open(t, "about:blank")

	var mu sync.Mutex
	var messages []string
	report := func(message string) {
		mu.Lock()
		defer mu.Unlock()
		messages = append(messages, message)
	}
	err := chromedp.Listen(page.Context(), func(ev any) {
		switch ev := ev.(type) {
		case *runtime.EventConsoleAPICalled:
			for _, arg := range ev.Args {
				report(fmt.Sprintf("%s: %s%s", ev.Type, arg.Value, arg.Description))
			}
		case *log.EventEntryAdded:
			report(fmt.Sprintf("%s: %s", ev.Entry.Level, ev.Entry.Text))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, message := range messages {
			t.Errorf("console: %s", message)
		}
	})
	run(t, page, chromedp.Navigate(server.URL+"/"))
	page.Wait(t, `document.documentElement.dataset.templstack === "ready"`)
	return page
}

func run(t *testing.T, page *enginetest.Page, action chromedp.Action[chromedp.Void]) {
	t.Helper()
	ctx, cancel := context.WithTimeout(page.Context(), page.Timeout)
	defer cancel()
	if err := chromedp.Do(ctx, action); err != nil {
		t.Fatal(err)
	}
}

func emulateScheme(t *testing.T, page *enginetest.Page, scheme string) {
	t.Helper()
	_, err := chromedp.Call(page.Context(), emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
		Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestApp(t *testing.T) {
	page := open(t, web.Handler())
	page.Wait(t, `document.documentElement.dataset.drop === "started"`)

	if got := enginetest.Eval[string](t, page, `(`+addRow+`)("<b>.txt").querySelector("[data-part=name]").innerHTML`); got != "&lt;b&gt;.txt" {
		t.Errorf("name in the row: %s", got)
	}
	if !enginetest.Eval[bool](t, page, `document.getElementById("fileRow").closest("#trays") === null`) {
		t.Error("the row template stands inside the kept element")
	}
	fonts := enginetest.Eval[int](t, page, `Promise.all([400, 700].map((weight) => document.fonts.load(weight + " 16px 'Open Sans'"))).then((faces) => faces.flat().length)`)
	if fonts != 2 {
		t.Errorf("%d of 2 weights of the font loaded", fonts)
	}
	if got := enginetest.Eval[string](t, page, `getComputedStyle(document.body).fontSize`); got != "16px" {
		t.Errorf("base text size %s", got)
	}

	columns := `(document.getElementById("transfer").hidden = false, getComputedStyle(document.getElementById("trays")).gridTemplateColumns.split(" ").length)`
	for width, want := range map[int64]int{899: 1, 900: 2} {
		run(t, page, chromedp.EmulateViewport(width, 800))
		if got := enginetest.Eval[int](t, page, columns); got != want {
			t.Errorf("%d trays side by side at %d pixels, want %d", got, width, want)
		}
	}
	for scheme, want := range map[string]string{"light": "rgb(239, 242, 248)", "dark": "rgb(16, 20, 28)"} {
		emulateScheme(t, page, scheme)
		if got := enginetest.Eval[string](t, page, `getComputedStyle(document.documentElement).backgroundColor`); got != want {
			t.Errorf("%s background %s, want %s", scheme, got, want)
		}
	}
}

func TestKeptTrays(t *testing.T) {
	page := open(t, kept.Handler())
	enginetest.Eval[any](t, page, `{
		window.addRow = `+addRow+`;
		window.before = {trays: document.getElementById("trays"), template: document.getElementById("fileRow"), row: addRow("a.txt")};
		before.row.dataset.state = "sent";
	}`)

	// The first change hides the element around the trays, the second shows it.
	for renders := 1; renders <= 2; renders++ {
		enginetest.Eval[any](t, page, `document.getElementById("change").click()`)
		page.Wait(t, fmt.Sprintf(`document.getElementById("around").dataset.renders === "%d"`, renders))
	}
	got := enginetest.Eval[[]bool](t, page, `[
		document.getElementById("trays") === before.trays,
		document.querySelector("#trays li") === before.row && before.row.dataset.state === "sent",
		document.getElementById("fileRow") !== before.template,
	]`)
	if want := []bool{true, true, true}; !slices.Equal(got, want) {
		t.Errorf("same trays, same row, new template: %v, want %v", got, want)
	}
	if names := enginetest.Eval[string](t, page, `(addRow("b.txt"), Array.from(document.querySelectorAll("#trays [data-part=name]"), (name) => name.textContent).join())`); names != "a.txt,b.txt" {
		t.Errorf("rows %s", names)
	}
}
