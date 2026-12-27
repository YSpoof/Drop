package uitest

import (
	"net/http"
	"testing"

	"drop/internal/web/enginetest"
)

func TestStore(t *testing.T) {
	unit(t, "store_test.js")
}

// Two tabs that change different values and both count files.
func TestStoreTwoTabsKeepEachOthersChanges(t *testing.T) {
	server := enginetest.NewServer(t)
	server.Handle(uiPath, http.StripPrefix(uiPath, http.FileServer(http.Dir("../assets/ui"))))
	browser := enginetest.NewProfile(t).Start(t)
	open := func() *enginetest.Page {
		p := browser.Open(t, server.URL+enginetest.AssetPath+"harness/blank.html")
		enginetest.Eval[any](t, p, `import("../ui/store.js").then(({createStore}) => {
			globalThis.store = createStore();
		})`)
		return p
	}
	first := open()
	second := open()
	// Chrome brings a change to another tab a moment later, with a storage
	// event. A change within that moment would be lost.
	change := func(in, other *enginetest.Page, statement, seen string) {
		t.Helper()
		enginetest.Eval[any](t, in, statement)
		other.Wait(t, "store.values()."+seen)
	}

	first.Wait(t, "store.values().visits === 2")
	change(first, second, `store.save({developer: true})`, "developer")
	change(second, first, `store.save({notify: true})`, "notify")
	change(first, second, `store.countFiles(true, 100)`, "sentFiles === 1")
	change(second, first, `store.countFiles(true, 20)`, "sentFiles === 2")
	change(second, first, `store.countFiles(false, 3)`, "receivedFiles === 1")

	for _, p := range []*enginetest.Page{first, second} {
		got := enginetest.Eval[string](t, p, `(({developer, notify, visits, sentFiles, sentBytes, receivedBytes}) =>
			JSON.stringify([developer, notify, visits, sentFiles, sentBytes, receivedBytes]))(store.values())`)
		if want := "[true,true,2,2,120,3]"; got != want {
			t.Errorf("values are %s, want %s", got, want)
		}
	}
}
