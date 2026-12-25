package enginetest_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

// storeTab is a tab with a store in the variable s, the helpers of
// storeTools.js in t, and the content c.
type storeTab struct {
	*enginetest.Page
	t *testing.T
}

func startStore(t *testing.T, p *enginetest.Page, size int) storeTab {
	t.Helper()
	tab := storeTab{p, t}
	tab.run(fmt.Sprintf(`
		globalThis.t = await import("../test/storeTools.js");
		globalThis.s = await (await import("../js/store.js")).openStore();
		globalThis.c = t.contentOf("tabs.bin", %d);`, size))
	return tab
}

// run runs statements in the tab, which can use await.
func (p storeTab) run(statements string) {
	p.t.Helper()
	enginetest.Eval[any](p.t, p.Page, "(async () => {"+statements+"})()")
}

// want compares the value of an expression, as JSON.
func (p storeTab) want(expression, want string) {
	p.t.Helper()
	got := enginetest.Eval[string](p.t, p.Page, "(async () => JSON.stringify("+expression+"))()")
	if got != want {
		p.t.Errorf("%s is %s, want %s", expression, got, want)
	}
}

// until waits until an expression is true, for what another tab or the end of
// one causes.
func (p storeTab) until(expression string) {
	p.t.Helper()
	p.run("while (!(" + expression + ")) await t.wait(50);")
}

// crashTab ends the process of a tab like a crash. Tabs of one site can share it,
// so the test has to open the other tabs afterwards.
func crashTab(t *testing.T, b *enginetest.Browser, p *enginetest.Page) {
	t.Helper()
	ctx, cancel := context.WithTimeout(p.Context(), time.Second)
	defer cancel()
	// A crashed tab never answers.
	_, _ = chromedp.Call(ctx, page.Crash, struct{}{})
	p.Close()
	if got := b.Problems(); !slices.Equal(got, []string{"page crashed"}) {
		t.Errorf("problems of a crash: %q", got)
	}
}

const (
	storeMiB = 1 << 20
	// What a tab writes before it is interrupted: 2 MiB with a checkpoint and
	// 1 MiB that only the size of the file could tell.
	storeInterrupted = `
		await s.open("a", c, () => {});
		await t.send(s, "a", c, 0, 2 * t.mib);
		s.checkpoint();
		await t.send(s, "a", c, 2 * t.mib, 3 * t.mib);`
	storeResume = `
		await t.send(s, "a", c, (await opened).offset);
		await s.finish("a");
		await t.checkCopy(s, "a", c);`
)

func TestStoreReload(t *testing.T) {
	server := enginetest.NewServer(t)
	p := enginetest.NewProfile(t).Start(t).Open(t, server.URL+blank)
	tab := startStore(t, p, 5*storeMiB)
	// The writes go on while the page is reloaded.
	tab.run(storeInterrupted + `void t.send(s, "a", c, 3 * t.mib, 5 * t.mib, 4096).catch(() => {});`)
	p.Reload(t)
	tab = startStore(t, p, 5*storeMiB)
	tab.want(`await s.find("a", c)`, `{"held":2097152,"done":false}`)
	tab.run(`globalThis.opened = s.open("a", c, () => {}); await opened;`)
	tab.want(`(await opened).offset`, "2097152")
	tab.run(storeResume)
	// The finished file and its owner survive a reload too.
	p.Reload(t)
	tab = startStore(t, p, 5*storeMiB)
	tab.run(`globalThis.list = await s.listUnsaved(); await t.checkCopy(s, list[0].id, c);`)
	tab.want("list.length", "1")
	tab.want(`(await s.find("b", c)).done`, "true")
}

func TestStoreTabCrash(t *testing.T) {
	server := enginetest.NewServer(t)
	b := enginetest.NewProfile(t).Start(t)
	first := startStore(t, b.Open(t, server.URL+blank), 5*storeMiB)
	first.run(`await t.receive(s, "done", t.contentOf("done.bin", 100_000));` + storeInterrupted)
	first.want(`(await t.listFolder())[await t.keyOf(c) + ".data"]`, "5242880") // reserved
	crashTab(t, b, first.Page)

	second := startStore(t, b.Open(t, server.URL+blank), 5*storeMiB)
	third := startStore(t, b.Open(t, server.URL+blank), 5*storeMiB)
	second.run(`globalThis.opened = s.open("a", c, () => {});`)
	second.want(`(await opened).offset`, "2097152")
	second.run(storeResume)
	// Exactly one of the two lists the finished file of the crashed tab.
	second.run(`globalThis.list = await s.listUnsaved();`)
	third.run(`globalThis.list = await s.listUnsaved();`)
	names := `list.map(({content}) => content.name).sort()`
	got := enginetest.Eval[[]string](t, second.Page, names)
	got = append(got, enginetest.Eval[[]string](t, third.Page, names)...)
	slices.Sort(got)
	if !slices.Equal(got, []string{"done.bin", "tabs.bin"}) {
		t.Errorf("listed %q", got)
	}
}

func TestStoreBrowserRestart(t *testing.T) {
	server := enginetest.NewServer(t)
	profile := enginetest.NewProfile(t)
	b := profile.Start(t)
	tab := startStore(t, b.Open(t, server.URL+blank), 5*storeMiB)
	tab.run(`await t.receive(s, "done", t.contentOf("done.bin", 100_000));` + storeInterrupted)
	b.Close()
	b.Problems() // how a closing browser ends its tabs does not matter

	tab = startStore(t, profile.Start(t).Open(t, server.URL+blank), 5*storeMiB)
	tab.want(`(await t.listFolder())[await t.keyOf(c) + ".data"]`, "2097152")
	tab.want(`(await s.listUnsaved()).map(({content}) => content.name)`, `["done.bin"]`)
	tab.run(`globalThis.opened = s.open("a", c, () => {});`)
	tab.want(`(await opened).offset`, "2097152")
	tab.run(storeResume)
}

func TestStoreTwoTabs(t *testing.T) {
	server := enginetest.NewServer(t)
	b := enginetest.NewProfile(t).Start(t)
	first := startStore(t, b.Open(t, server.URL+blank), 5*storeMiB)
	early := startStore(t, b.Open(t, server.URL+blank), 5*storeMiB)
	early.want(`await s.open("a", c, () => {})`, `{"offset":0,"done":false}`)
	first.run(storeInterrupted)

	t.Run("lock met at the first frame", func(t *testing.T) {
		early.t = t
		early.want(`await s.write("a", new Uint8Array(1)).catch(({reason}) => reason)`, `"inUse"`)
		early.run(`s.suspend("a"); await t.receive(s, "b", t.contentOf("next", 1000));`)
	})
	t.Run("in use before the pull", func(t *testing.T) {
		late := startStore(t, b.Open(t, server.URL+blank), 5*storeMiB)
		late.run(`globalThis.from = performance.now();
			globalThis.reason = await s.open("a", c, () => {}).catch(({reason}) => reason);
			globalThis.took = performance.now() - from;`)
		late.want("reason", `"inUse"`)
		if took := enginetest.Eval[float64](t, late.Page, "took"); took < 9_500 || took > 40_000 {
			t.Errorf("it took %.0f ms, want 10 seconds", took)
		}
		late.Close()
	})
	first.run(`await t.send(s, "a", c, 3 * t.mib); await s.finish("a"); await t.checkCopy(s, "a", c);`)

	t.Run("file stored after the start", func(t *testing.T) {
		early.t = t
		early.run(`await t.receive(s, "c", c); await t.checkCopy(s, "c", c);`)
		early.want(`(await t.readRecord(c, 1)).done`, "true")
		early.run(`s.discard("c", c);`)
	})
	t.Run("same content as an open tab", func(t *testing.T) {
		late := startStore(t, b.Open(t, server.URL+blank), 5*storeMiB)
		late.want(`await s.listUnsaved()`, "[]")
		late.want(`await s.find("d", c)`, `{"held":0,"done":false}`)
		late.run(`await t.receive(s, "d", c); await t.checkCopy(s, "d", c); s.discard("d", c);`)
		late.want(`await s.find("d", c)`, `{"held":0,"done":false}`)
		first.run(`await t.checkCopy(s, "a", c);`)
		first.Close()
		late.until(`(await s.find("e", c)).done`)
		late.run(`await t.checkCopy(s, "e", c);`)
	})
}

// Three tabs that receive, stop, finish and delete the same contents. Every
// finished file has to be right, whatever the others do.
func TestStoreContention(t *testing.T) {
	server := enginetest.NewServer(t)
	b := enginetest.NewProfile(t).Start(t)
	var tabs []storeTab
	for range 3 {
		tabs = append(tabs, startStore(t, b.Open(t, server.URL+blank), 0))
	}
	for i, tab := range tabs {
		tab.run(fmt.Sprintf(`
			const random = t.generator(%d);
			const contents = [t.contentOf("x", 40_000), t.contentOf("y", 1), t.contentOf("z", 90_001)];
			const counts = {finished: 0, resumed: 0, conflicts: 0};
			async function round(n) {
				const id = "item" + n;
				const content = contents[random(3)];
				if (random(10) === 0) await s.clean();
				const {offset, done} = await s.open(id, content, () => counts.conflicts++);
				if (offset > 0 && !done) counts.resumed++;
				if (!done) {
					const stop = random(2) === 0;
					const end = stop ? offset + random(content.size - offset + 1) : content.size;
					await t.send(s, id, content, offset, end, 7_000);
					await t.wait(random(20));
					if (stop) return s.suspend(id);
					await s.finish(id);
				}
				counts.finished++;
				await t.checkCopy(s, id, content);
				if (random(3) > 0) s.discard(id, content);
			}
			globalThis.running = (async () => {
				for (let n = 0; n < 150; n++) {
					await round(n).catch((error) => {
						if (error.reason !== "inUse") throw error;
						counts.conflicts++;
						s.suspend("item" + n);
					});
				}
				return counts;
			})();
			running.catch(() => {});`, i+1))
	}
	type counts struct {
		Finished  int `json:"finished"`
		Resumed   int `json:"resumed"`
		Conflicts int `json:"conflicts"`
	}
	var sum counts
	for _, tab := range tabs {
		c := enginetest.Eval[counts](t, tab.Page, "running")
		sum.Finished += c.Finished
		sum.Resumed += c.Resumed
		sum.Conflicts += c.Conflicts
	}
	t.Logf("%+v", sum)
	if sum.Finished == 0 || sum.Resumed == 0 || sum.Conflicts == 0 {
		t.Errorf("%+v, want all of them to happen", sum)
	}
}
