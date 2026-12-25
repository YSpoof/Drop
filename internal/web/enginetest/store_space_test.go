package enginetest_test

import (
	"testing"

	"github.com/chromedp/cdproto/storage"
	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

// setQuota limits what the site may store.
func setQuota(t *testing.T, server *enginetest.Server, p *enginetest.Page, bytes float64) {
	t.Helper()
	_, err := chromedp.Call(p.Context(), storage.OverrideQuotaForOrigin,
		storage.OverrideQuotaForOriginParams{Origin: server.URL, QuotaSize: &bytes})
	if err != nil {
		t.Fatal(err)
	}
}

// startLimited starts a store with a quota of 40 MiB and a clock that the test
// moves with the variable later. Chrome takes space in steps,
// a power of two of MiB for small files, and the sizes in the tests allow for it.
func startLimited(t *testing.T) (storeTab, *enginetest.Server, *enginetest.Browser) {
	t.Helper()
	server := enginetest.NewServer(t)
	b := enginetest.NewProfile(t).Start(t)
	p := b.Open(t, server.URL+blank)
	setQuota(t, server, p, 40*storeMiB)
	return startWithClock(t, p), server, b
}

func startWithClock(t *testing.T, p *enginetest.Page) storeTab {
	t.Helper()
	tab := storeTab{p, t}
	tab.run(`
		globalThis.t = await import("../test/storeTools.js");
		globalThis.later = 0;
		globalThis.removed = [];
		globalThis.s = await (await import("../js/store.js")).openStore({
			now: () => Date.now() + later,
			onRemoved: (ids) => removed.push(...ids),
		});
		globalThis.file = (name, size) => t.contentOf(name, size * t.mib);
		// Only the reservation counts, so nothing is written.
		globalThis.reserve = async (id, content) => {
			await s.open(id, content, () => {});
			return s.write(id, new Uint8Array(1)).then(() => "stored", ({reason}) => reason);
		};`)
	return tab
}

func TestStoreQuota(t *testing.T) {
	tab, server, _ := startLimited(t)
	tab.want("s.inMemory", "false")
	tab.want(`await reserve("large", file("large", 200))`, `"space"`)
	tab.run(`s.suspend("large"); await s.find("large", file("large", 200));`)
	tab.want("await t.listFolder()", "{}")
	tab.run(`await t.receive(s, "small", file("small", 2)); await t.checkCopy(s, "small", file("small", 2));`)

	// A stopped file takes only its bytes, so another large one fits.
	tab.want(`await reserve("a", file("a", 30))`, `"stored"`)
	tab.want(`await reserve("b", file("b", 30))`, `"space"`)
	tab.run(`s.suspend("b"); s.suspend("a");`)
	tab.want(`await reserve("b", file("b", 30))`, `"stored"`)

	// Bytes that are held stay when there is no room for the rest.
	tab.want(`await s.open("a", file("a", 30), () => {}).catch(({reason}) => reason)`, `"space"`)
	tab.want(`await s.find("a", file("a", 30))`, `{"held":1,"done":false}`)

	// The estimate decides nothing: a file that it calls too large is stored.
	setQuota(t, server, tab.Page, 400*storeMiB)
	tab.run(`navigator.storage.estimate = async () => ({quota: 10, usage: 9});`)
	tab.want(`(await s.open("a", file("a", 30), () => {})).offset`, "1")
}

func TestStoreMakingRoom(t *testing.T) {
	tab, _, _ := startLimited(t)
	tab.run(`
		for (const name of ["first", "second", "unsaved"]) await t.receive(s, name, file(name, 8));
		await s.markSaved(["first"]);
		later += 1000;
		await s.markSaved(["second"]);`)
	// Saved less than 10 minutes ago.
	tab.run(`later += 9 * 60_000;`)
	tab.want(`await reserve("a", file("a", 15))`, `"space"`)
	tab.want("removed", "[]")
	tab.run(`s.suspend("a"); later += 6 * 60_000;`)
	// Both copies together are not enough.
	tab.want(`await reserve("b", file("b", 36))`, `"space"`)
	tab.want("removed", "[]")
	// Nor for the 32 MiB that Chrome takes for 20, and Safari already for 16.
	tab.want(`await reserve("c", file("c", 20))`, `"space"`)
	tab.want(`await reserve("d", file("d", 16))`, `"space"`)
	tab.want("removed", "[]")
	tab.run(`for (const id of ["b", "c", "d"]) s.suspend(id); await t.checkCopy(s, "first", file("first", 8));`)
	// Only as many as needed, the oldest first.
	tab.want(`await reserve("a", file("a", 15))`, `"stored"`)
	tab.want("removed", `["first"]`)
	tab.want(`s.file("first") === undefined`, "true")
	tab.run(`await t.checkCopy(s, "second", file("second", 8));
		await t.checkCopy(s, "unsaved", file("unsaved", 8));`)
}

func TestStoreMakingRoomInAnotherTab(t *testing.T) {
	first, server, b := startLimited(t)
	first.run(`await t.receive(s, "a", file("a", 25)); await s.markSaved(["a"]);`)
	second := startWithClock(t, b.Open(t, server.URL+blank))
	second.run(`later = 15 * 60_000;`)
	second.want(`await reserve("b", file("b", 25))`, `"space"`)
	second.run(`s.suspend("b");`)
	first.run(`await t.checkCopy(s, "a", file("a", 25));`)
	first.want("removed", "[]")
	first.Close()
	second.until(`await reserve("b", file("b", 25)) === "stored" || s.suspend("b")`)
}

func TestStoreFullAtStart(t *testing.T) {
	tab, server, _ := startLimited(t)
	tab.run(`
		await t.receive(s, "unsaved", file("unsaved", 8));
		await s.open("part", file("part", 8), () => {});
		await t.send(s, "part", file("part", 8), 0, 2 * t.mib);
		s.suspend("part");
		await s.find("part", file("part", 8));`)
	setQuota(t, server, tab.Page, 1)
	tab.Reload(t)
	tab = startWithClock(t, tab.Page)
	tab.want("s.inMemory", "false")
	tab.run(`globalThis.list = await s.listUnsaved(); await t.checkCopy(s, list[0].id, file("unsaved", 8));`)
	tab.want("list.map(({content}) => content.name)", `["unsaved"]`)
	tab.want(`await s.find("part", file("part", 8))`, `{"held":2097152,"done":false}`)
	tab.want(`await reserve("new", file("new", 1))`, `"space"`)
	tab.run(`s.suspend("new"); s.discard(list[0].id, file("unsaved", 8)); await s.clean();`)
	tab.want("await s.listUnsaved()", "[]")
	tab.want(`(await t.listFolder())[await t.keyOf(file("unsaved", 8)) + ".data"] === undefined`, "true")
}
