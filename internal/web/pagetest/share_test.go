package pagetest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/storage"

	"drop/internal/web"
	"drop/internal/web/enginetest"
)

const shareAddress = "/web-share-catcher/?utm_medium=PWA&utm_source=share"

// share posts files to the share address as Android does. files is an
// expression for a list of File objects.
func (p *tab) share(t *testing.T, files string) {
	t.Helper()
	p.shareTo(t, files, "/?shared=1")
}

// failShare is share for files that the worker cannot store.
func (p *tab) failShare(t *testing.T, files string) {
	t.Helper()
	p.shareTo(t, files, "/?shared=failed")
}

func (p *tab) shareTo(t *testing.T, files, address string) {
	t.Helper()
	p.mu.Lock()
	p.documents, p.files = nil, nil
	p.mu.Unlock()
	enginetest.Eval[any](t, p.Page, `window.left = true; `+shareForm(p.site.URL, files))
	p.until(t, `!window.left && location.search.startsWith("?shared=") && `+started)
	if got := p.loaded(); !slices.Equal(got, []string{address}) {
		t.Errorf("the share led to %q", got)
	}
}

func shareForm(origin, files string) string {
	return `{
		const form = document.createElement("form");
		form.action = "` + origin + shareAddress + `";
		form.method = "POST";
		form.enctype = "multipart/form-data";
		const input = document.createElement("input");
		input.type = "file";
		input.name = "files";
		input.multiple = true;
		const chosen = new DataTransfer();
		for (const file of ` + files + `) chosen.items.add(file);
		input.files = chosen.files;
		form.append(input);
		document.body.append(form);
		form.submit();
	}`
}

// added takes the shared files as the page does, and returns name, type and
// content of each.
func (p *tab) added(t *testing.T) []string {
	t.Helper()
	return enginetest.Eval[[]string](t, p.Page, `(async () => {
		let taken = [];
		const count = await `+moduleOf("shared.js")+`.addShared((files) => { taken = files; });
		if (count !== taken.length) throw new Error(count + " files announced, " + taken.length + " given");
		return Promise.all(taken.map(async (file) => [file.name, file.type, await file.text()].join("|")));
	})()`)
}

func (p *tab) storedShares(t *testing.T) int {
	t.Helper()
	return enginetest.Eval[int](t, p.Page, `caches.open("dropShare").then((store) => store.keys()).then((keys) => keys.length)`)
}

func filesOf(count int) string {
	return fmt.Sprintf(`Array.from({length: %d}, (_, i) => new File([String(i)], i + ".txt"))`, count)
}

// Covers "Photos from the gallery", "Manifest not updated yet" and "Reload after
// a share": the files are there once.
func TestShare(t *testing.T) {
	d := deploy(t, app())
	p := d.tab(t)
	p.open(t, "/")
	p.share(t, `[new File(["1"], "férias 100%.jpg", {type: "image/jpeg"}), new File(["2"], "🌊.png", {type: "image/png"}), new File([], "empty")]`)
	want := []string{"férias 100%.jpg|image/jpeg|1", "🌊.png|image/png|2", "empty|application/octet-stream|"}
	if got := p.added(t); !slices.Equal(got, want) {
		t.Errorf("files %q, want %q", got, want)
	}
	if got := p.added(t); len(got) != 0 || p.storedShares(t) != 0 {
		t.Errorf("a second look gives %q", got)
	}
	if d.asked("POST /web-share-catcher/") != 0 {
		t.Error("the share reached the server")
	}
}

// Covers "Large video", and answers whether a file stays readable after its
// stored copy was deleted.
func TestShareOf200MiB(t *testing.T) {
	d := deploy(t, app())
	p := d.tab(t)
	p.open(t, "/")
	const part = `((i) => new Uint8Array(1 << 20).fill(i + 1))`
	p.share(t, `[new File(Array.from({length: 200}, (_, i) => `+part+`(i)), "video.mp4", {type: "video/mp4"})]`)
	wrong := enginetest.Eval[string](t, p.Page, `(async () => {
		let video;
		await `+moduleOf("shared.js")+`.addShared(([file]) => { video = file; });
		if ((await (await caches.open("dropShare")).keys()).length > 0) return "still stored";
		await caches.delete("dropShare");
		if (video.size !== 200 << 20) return "size " + video.size;
		for (let i = 0; i < 200; i++) {
			const bytes = new Uint8Array(await video.slice(i << 20, (i + 1) << 20).arrayBuffer());
			if (bytes.length !== 1 << 20 || bytes.some((byte) => byte !== i + 1)) return "part " + i;
		}
		return "";
	})()`)
	if wrong != "" {
		t.Error(wrong)
	}
	if d.asked("POST /web-share-catcher/") != 0 {
		t.Error("the share reached the server")
	}
}

// Covers "Page closed before it read them", with an entry from the day before,
// and a page that could not add the files.
func TestSharedFilesWaitForAPage(t *testing.T) {
	d := deploy(t, app())
	p := d.tab(t)
	p.open(t, "/")
	p.share(t, `[new File(["1"], "a.txt")]`)
	p.Close()

	next := d.tab(t)
	next.open(t, "/")
	message := enginetest.Eval[string](t, next.Page, `(async () => {
		const old = {"X-File-Name": "old.txt", "X-File-Size": "3", "X-Shared-At": String(Date.now() - 24 * 60 * 60 * 1000 - 1000)};
		await (await caches.open("dropShare")).put("/web-share-catcher/old", new Response("old", {headers: old}));
		return `+moduleOf("shared.js")+`.addShared(() => { throw new Error("not added"); }).catch((error) => error.message);
	})()`)
	if message != "not added" || next.storedShares(t) != 2 {
		t.Errorf("%q, %d entries after a failure", message, next.storedShares(t))
	}
	if got := next.added(t); !slices.Equal(got, []string{"a.txt|application/octet-stream|1"}) || next.storedShares(t) != 0 {
		t.Errorf("files %q, %d entries left", got, next.storedShares(t))
	}
}

// Covers "Limit of a share", counting unread files, and that a failed share
// leaves the unread ones alone.
func TestShareLimits(t *testing.T) {
	d := deploy(t, app())
	p := d.tab(t)
	p.open(t, "/")
	for _, step := range []struct {
		share          func(*testing.T, string)
		shared, stored int
	}{{p.failShare, 501, 0}, {p.share, 300, 300}, {p.failShare, 201, 300}, {p.share, 200, 500}, {p.failShare, 1, 500}} {
		step.share(t, filesOf(step.shared))
		if got := p.storedShares(t); got != step.stored {
			t.Errorf("%d entries after a share of %d files, want %d", got, step.shared, step.stored)
		}
	}
	if got := p.added(t); len(got) != 500 || got[0] != "0.txt|application/octet-stream|0" || got[499] != "199.txt|application/octet-stream|199" {
		t.Errorf("%d files, from %q to %q", len(got), got[:1], got[len(got)-1:])
	}

	put := `(async () => {
		const headers = {"X-File-Name": "a", "X-File-Size": String(4 * 1024 ** 3), "X-Shared-At": String(Date.now() - %d)};
		await (await caches.open("dropShare")).put("/web-share-catcher/a", new Response("", {headers}));
	})()`
	enginetest.Eval[any](t, p.Page, fmt.Sprintf(put, 0))
	p.failShare(t, `[new File(["1"], "b")]`)
	if got := p.storedShares(t); got != 1 {
		t.Errorf("%d entries after a share above 4 GiB", got)
	}
	enginetest.Eval[any](t, p.Page, fmt.Sprintf(put, 25*60*60*1000))
	p.share(t, `[new File(["1"], "b")]`)
	if got := p.added(t); !slices.Equal(got, []string{"b|application/octet-stream|1"}) {
		t.Errorf("files %q after an old entry of 4 GiB", got)
	}
}

// Covers "No space left" beside the unread file of an earlier share: the first
// file fits, nothing of the share stays, and the address tells that it failed.
func TestShareWithoutSpace(t *testing.T) {
	d := deploy(t, app())
	p := d.tab(t)
	p.open(t, "/")
	p.share(t, `[new File(["0"], "earlier")]`)
	used := enginetest.Eval[float64](t, p.Page, `navigator.storage.estimate().then(({usage}) => usage)`)
	quota := used + 8<<20
	call(t, p, storage.OverrideQuotaForOrigin, storage.OverrideQuotaForOriginParams{Origin: d.URL, QuotaSize: &quota})
	p.failShare(t, `[new File(["1"], "a"), new File([new Uint8Array(20 << 20)], "b")]`)
	if got := p.added(t); !slices.Equal(got, []string{"earlier|application/octet-stream|0"}) {
		t.Errorf("files %q", got)
	}
}

// Covers "Form of another website" and "Files the user did not choose".
func TestShareFromAnotherSite(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<!doctype html><link rel=icon href=data:,><body>"))
	}))
	t.Cleanup(other.Close)
	d := deploy(t, app())
	p := d.tab(t)
	p.open(t, "/")
	for _, step := range []struct {
		shared, stored int
		query          string
	}{{600, 0, "?shared=failed"}, {1, 1, "?shared=1"}} {
		page := d.browser.Open(t, strings.Replace(other.URL, "127.0.0.1", "localhost", 1))
		enginetest.Eval[any](t, page, shareForm(d.URL, filesOf(step.shared)))
		(&tab{Page: page, site: d}).until(t, `location.search === "`+step.query+`" && `+started)
		if got := p.storedShares(t); got != step.stored {
			t.Errorf("%d entries after %d files, want %d", got, step.shared, step.stored)
		}
		page.Close()
	}
}

// Covers "Worker missing" with a share that is larger than what net/http reads by
// itself. Chrome reports a lost connection when the server leaves files unread.
func TestShareWithoutWorker(t *testing.T) {
	d := deploy(t, idle(web.New(web.Config{Manifest: true})))
	p := d.tab(t)
	p.visit(t, "/")
	p.until(t, started)
	p.failShare(t, `[new File([new Uint8Array(20 << 20)], "a")]`)
	if d.asked("POST /web-share-catcher/") != 1 {
		t.Error("the share did not reach the server")
	}
	if got := p.added(t); len(got) != 0 {
		t.Errorf("files %q", got)
	}
}

// Covers "Photos from the gallery" and "Files the user did not choose" with the
// real entry, engine and worker: the shared files wait on the home screen, and
// the user can discard them.
func TestShareOnTheHomeScreen(t *testing.T) {
	cfg := web.Config{ServiceWorker: true, Manifest: true}
	d := deploy(t, web.Headers(cfg, web.New(cfg)))
	p := d.tab(t)
	p.open(t, "/")
	p.until(t, `document.querySelector("#setupSheet").open`) // The first visit asks.
	enginetest.Eval[any](t, p.Page, `window.left = true; `+shareForm(d.URL, filesOf(3)))
	p.until(t, `!window.left && document.querySelector("#toSendText").textContent.startsWith("3 ") && document.querySelector("#host:enabled")`)
	if enginetest.Eval[bool](t, p.Page, `document.querySelector("dialog[open]") !== null`) {
		t.Error("a sheet hides the shared files")
	}
	if got := enginetest.Eval[string](t, p.Page, "location.pathname + location.search"); got != "/" {
		t.Errorf("the address is %q", got)
	}
	if left := p.storedShares(t); left != 0 {
		t.Errorf("%d stored copies are left", left)
	}
	const discard = `document.querySelector("#discardToSend")`
	enginetest.Eval[any](t, p.Page, discard+".click()")
	p.until(t, discard+`.dataset.armed === "true"`)
	enginetest.Eval[any](t, p.Page, discard+".click()")
	p.until(t, `document.querySelector("#waitingItems").hidden && document.querySelector("#setupSheet").open`)
}
