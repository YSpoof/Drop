package pagetest

import (
	"encoding/json/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/tracing"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"drop/internal/web/enginetest"
)

// watchTray records the long tasks of the page and the most rows that a tray
// ever holds, after each change of the document.
const watchTray = `{
	window.tasks = [];
	window.mostRows = 0;
	new PerformanceObserver((list) => tasks.push(...list.getEntries().map(({duration}) => duration)))
		.observe({type: "longtask"});
	const rows = document.querySelector("#receivedTray [data-part=rows]");
	new MutationObserver(() => { mostRows = Math.max(mostRows, rows.childElementCount); }).observe(rows, {childList: true});
}`

// scrollThrough opens the folder and scrolls it to its end in 3 seconds, while 10
// progress events per second arrive. It resolves at the end of the list.
const scrollThrough = `(async () => {
	const scroller = document.querySelector("#receivedTray [data-part=scroller]");
	let bytes = 0;
	const events = setInterval(() => {
		feed.pass(100);
		feed.push([{type: "progress", id: "fotos0", own: false, bytes: ++bytes, size: 1 << 20}]);
	}, 100);
	document.querySelector("#receivedTray li [data-action=open]").click();
	await feed.drawn();
	const start = performance.now();
	for (let part = 0; part < 1;) {
		part = Math.min(1, (performance.now() - start) / 3000);
		scroller.scrollTop = part * scroller.scrollHeight;
		const {promise, resolve} = Promise.withResolvers();
		requestAnimationFrame(resolve);
		await promise;
	}
	await feed.drawn();
	clearInterval(events);
	const {promise, resolve} = Promise.withResolvers();
	setTimeout(resolve, 200);
	await promise;
	return {
		longest: Math.max(0, ...tasks),
		rows: mostRows,
		last: Array.from(document.querySelectorAll("#receivedTray [data-part=name]")).at(-1).textContent,
		position: document.querySelector("#receivedTray li:last-child").ariaPosInSet + "/" + document.querySelector("#receivedTray li").ariaSetSize,
	};
})()`

type scrollResult struct {
	Longest  float64 `json:"longest"`
	Rows     int     `json:"rows"`
	Last     string  `json:"last"`
	Position string  `json:"position"`
}

// taskClock measures the processor time of the tasks on the main thread with the
// trace of Chrome. The time that the page itself can see includes the time in
// which a busy computer ran something else.
type taskClock struct {
	page *feedPage
	mu   sync.Mutex
	// By thread, in milliseconds.
	longest map[int64]float64
	isMain  map[int64]bool
	ended   chan struct{}
}

func newTaskClock(p *feedPage) *taskClock {
	c := &taskClock{page: p, longest: map[int64]float64{}, isMain: map[int64]bool{}, ended: make(chan struct{}, 1)}
	err := chromedp.Listen(p.Context(), func(ev any) {
		switch ev := ev.(type) {
		case *tracing.EventDataCollected:
			for _, value := range ev.Value {
				c.add([]byte(value))
			}
		case *tracing.EventTracingComplete:
			// The clock of an earlier width hears this too, and nobody reads its
			// channel any more: it must not hold up the events of the page.
			select {
			case c.ended <- struct{}{}:
			default:
			}
		}
	})
	if err != nil {
		p.t.Fatal(err)
	}
	return c
}

func (c *taskClock) add(value []byte) {
	var entry struct {
		Name string `json:"name"`
		Pid  int64  `json:"pid"`
		Tid  int64  `json:"tid"`
		// Processor time in microseconds.
		Tdur float64 `json:"tdur"`
		Args struct {
			Name any `json:"name"`
		} `json:"args"`
	}
	if json.Unmarshal(value, &entry) != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	thread := entry.Pid<<32 | entry.Tid
	switch {
	case entry.Name == "thread_name" && entry.Args.Name == "CrRendererMain":
		c.isMain[thread] = true
	case strings.HasSuffix(entry.Name, "RunTask"):
		c.longest[thread] = max(c.longest[thread], entry.Tdur/1000)
	}
}

func (c *taskClock) start() {
	c.page.t.Helper()
	clear(c.longest)
	_, err := chromedp.Call(c.page.Context(), tracing.Start, tracing.StartParams{
		TraceConfig: &tracing.TraceConfig{IncludedCategories: []string{"toplevel"}},
	})
	if err != nil {
		c.page.t.Fatal(err)
	}
}

// stop returns the processor time of the longest task since start.
func (c *taskClock) stop() float64 {
	c.page.t.Helper()
	if _, err := chromedp.Call(c.page.Context(), tracing.End, cdp.Empty{}); err != nil {
		c.page.t.Fatal(err)
	}
	<-c.ended
	c.mu.Lock()
	defer c.mu.Unlock()
	longest := 0.0
	for thread := range c.isMain {
		longest = max(longest, c.longest[thread])
	}
	if longest == 0 {
		c.page.t.Fatal("the trace holds no task of the page")
	}
	return longest
}

// maxWork is the processor time in milliseconds that a task may take.
const maxWork = 100

// scrollLargeFolder opens a folder of 5,000 files on a processor that is slowed
// down 4 times, scrolls it to its end, and returns the processor time of the
// longest task.
func (p *feedPage) scrollLargeFolder(clock *taskClock) float64 {
	p.t.Helper()
	events, ids := files("fotos", 5000)
	p.push(append(append(events, inState("pulled", ids)...), received(ids[0], "receiving"))...)
	slowDown := func(rate float64) {
		_, err := chromedp.Call(p.Context(), emulation.SetCPUThrottlingRate, emulation.SetCPUThrottlingRateParams{Rate: rate})
		if err != nil {
			p.t.Fatal(err)
		}
	}
	slowDown(4)
	defer slowDown(1)
	p.do(watchTray)
	clock.start()
	got := enginetest.Eval[scrollResult](p.t, p.Page, scrollThrough)
	work := clock.stop()
	p.t.Logf("longest task: %.0f ms of the processor, %.0f ms of wall time; at most %d rows", work, got.Longest, got.Rows)
	if got.Rows == 0 || got.Rows > 101 {
		p.t.Errorf("at most %d rows in the document, want 1 to 101", got.Rows)
	}
	if got.Last != "4999.jpg" || got.Position != "5000/5000" {
		p.t.Errorf("at the end of the list: %s, %s", got.Last, got.Position)
	}
	return work
}

// finishLargeZip lets a zip of 5,000 files finish, all of them in one task as the
// engine does, and returns the processor time of the longest task. Each write to
// the storage of the browser holds up the page, so there is one for all of them.
func (p *feedPage) finishLargeZip(clock *taskClock) float64 {
	p.t.Helper()
	p.do(`feed.store.resetStats()`)
	events, ids := files("fotos", 5000)
	p.connectedGuest(append(events, inState("receiving", ids)...)...)
	p.do(`{
		window.writes = 0;
		window.told = 0;
		const {setItem} = Storage.prototype;
		Storage.prototype.setItem = function (...entry) { writes++; setItem.apply(this, entry); };
		for (const name of ["drop:settings", "drop:stats"]) addEventListener(name, () => told++);
	}`)
	clock.start()
	p.push(inState("done", ids)...)
	work := clock.stop()
	p.t.Logf("longest task: %.0f ms of the processor", work)
	if got := enginetest.Eval[[]int](p.t, p.Page, "[writes, told]"); !slices.Equal(got, []int{1, 2}) {
		p.t.Errorf("%d writes to the storage and %d events of the store, want 1 and 2", got[0], got[1])
	}
	p.openMenu(statsSheet)
	p.wantText("#receivedFiles", "5000 arquivos")
	p.wantText("#receivedSize", "4,9 GB")
	return work
}

func TestManyFilesFinishAtOnce(t *testing.T) {
	page := openShell(t, "/")
	page.Page.Timeout *= 2
	page.atEachSize(t, "Large zip", "/", func(p *feedPage, wide bool) {
		clock := newTaskClock(p)
		work := p.finishLargeZip(clock)
		if work > maxWork {
			p.visit("/")
			p.Wait(p.t, started)
			work = p.finishLargeZip(clock)
		}
		if work > maxWork {
			p.t.Errorf("a task takes %.0f ms of the processor in both tries, want at most %d", work, maxWork)
		}
	})
}

func TestLongLists(t *testing.T) {
	page := openFeed(t)
	page.Page.Timeout *= 2

	page.atEachWidth(t, "Large folder", func(p *feedPage, wide bool) {
		clock := newTaskClock(p)
		// The first opening after a load is the slowest, so each try loads the page.
		work := p.scrollLargeFolder(clock)
		if work > maxWork {
			p.start()
			work = p.scrollLargeFolder(clock)
		}
		if work > maxWork {
			p.t.Errorf("a task takes %.0f ms of the processor in both tries, want at most %d", work, maxWork)
		}
	})

	page.atEachWidth(t, "List without changes", func(p *feedPage, wide bool) {
		events, _ := files("fotos", 200)
		p.push(append(events, ownFile("o1", "a", 100*mib), ownState("o1", "sending"), progress("o1", true, 0, 100*mib))...)
		p.do(`{
			// The rows are listed with level, and chosen by the height of the list.
			window.levels = 0;
			Object.defineProperty(document.querySelector("#receivedTray [data-part=scroller]"), "clientHeight",
				{get() { levels++; return 500; }});
			const {level} = feed.view.model;
			feed.view.model.level = (...place) => { levels++; return level(...place); };
		}`)
		for i := range int64(3) {
			p.pass(1000)
			p.push(progress("o1", true, (i+1)*10*mib, 100*mib))
		}
		if got := enginetest.Eval[int](p.t, p.Page, "levels"); got != 0 {
			p.t.Errorf("the rows were listed or chosen %d times during the progress of another list", got)
		}
	})

	page.atEachWidth(t, "Focus outside of the view", func(p *feedPage, wide bool) {
		events, ids := files("fotos", 5000)
		p.push(events...)
		p.click("#receivedTray [data-action=open]")
		p.do(watchTray)
		p.do(`{
			window.focused = document.querySelector("#receivedTray li:nth-child(3) [data-action=remove]");
			focused.focus();
		}`)
		for _, top := range []int{3000, 100_000, 360_000} {
			p.do(`document.querySelector("#receivedTray [data-part=scroller]").scrollTop = ` + strconv.Itoa(top))
			if !p.is(`document.activeElement === focused && focused.closest("li").ariaPosInSet === "3"`) {
				p.t.Errorf("the focus is lost at %d pixels", top)
			}
		}
		p.push(inState("pulled", ids[100:150])...)
		if !p.is(`document.activeElement === focused`) {
			p.t.Error("the focus is lost after a change of other rows")
		}
		// The row in focus is one more.
		if got := enginetest.Eval[int](p.t, p.Page, "mostRows"); got > 101 {
			p.t.Errorf("%d rows in the document, want at most 101", got)
		}
		// The tabulator goes on from it to the rows in view.
		p.press(kb.Tab)
		if got := enginetest.Eval[int](p.t, p.Page, `Number(document.activeElement.closest("li")?.ariaPosInSet)`); got < 4900 {
			p.t.Errorf("the tabulator goes to row %d, want one at the end of the list", got)
		}
	})

	page.atEachWidth(t, "Focus while the list changes", func(p *feedPage, wide bool) {
		events, ids := files("fotos", 60)
		p.push(events...)
		p.click("#receivedTray [data-action=open]")
		p.do(`{
			window.focused = document.querySelector("#receivedTray li:nth-child(5) [data-action=download]");
			focused.focus();
			document.querySelector("#receivedTray [data-part=scroller]").scrollTop = 150;
		}`)
		for _, state := range []string{"pulled", "receiving", "done"} {
			p.push(inState(state, ids[10:])...)
			if !p.is(`document.activeElement === focused`) {
				p.t.Errorf("the focus is lost after 50 changes to %s", state)
			}
			if got := enginetest.Eval[int](p.t, p.Page, `document.querySelector("#receivedTray [data-part=scroller]").scrollTop`); got != 150 {
				p.t.Errorf("scrolled to %d after 50 changes to %s, want 150", got, state)
			}
		}
	})

	page.atEachWidth(t, "Rows of every height", func(p *feedPage, wide bool) {
		var events []event
		for i := range 300 {
			events = append(events, offerText("t"+strconv.Itoa(i), strings.Repeat("linha\n", i%14)+"fim")...)
		}
		p.push(events...)
		// Whatever is in view is filled with rows, also right after a jump.
		for _, part := range []string{"0.5", "0.2", "1", "0.9", "0"} {
			p.do(`{
				const scroller = document.querySelector("#receivedTray [data-part=scroller]");
				scroller.scrollTop = ` + part + ` * scroller.scrollHeight;
			}`)
			if !p.is(`(() => {
				const {left, top, bottom} = document.querySelector("#receivedTray [data-part=scroller]").getBoundingClientRect();
				return [top + 2, (top + bottom) / 2, bottom - 2].every((y) => document.elementFromPoint(left + 30, y).closest("li"));
			})()`) {
				p.t.Errorf("a gap in the list at %s of its height", part)
			}
		}
	})
}
