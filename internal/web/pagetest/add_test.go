package pagetest

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/yspoof/templstack/ui"

	"drop/internal/text"
	"drop/internal/web"
	"drop/internal/web/assets"
	"drop/internal/web/enginetest"
)

const (
	overlay = "#addTools [data-part=overlay]"
	// The first tray is that of the items to send.
	ownTray  = "#trays > section:first-of-type"
	phoneAdd = ownTray + " footer [popovertarget=addMenu]"
)

// openAdd opens the page of the app with testdata/add/entry.js as its entry.
func openAdd(t *testing.T) *feedPage {
	t.Helper()
	scripts := strings.TrimSuffix(assets.Static.URL("ui/web.js"), "web.js")
	mux := http.NewServeMux()
	mux.Handle("/", web.New(web.Config{Entry: "/add/entry.js?ui=" + scripts}))
	mux.Handle("/add/", http.StripPrefix("/add/", http.FileServer(http.Dir("testdata/add"))))
	mux.HandleFunc("/add/clock.js", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "../uitest/testdata/clock.js")
	})
	mux.HandleFunc("/add/tools.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := web.AddTools().Render(ui.NewContext(r.Context()), w); err != nil {
			t.Error(err)
		}
	})
	mux.HandleFunc("/add/texts.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(text.AddTextsJSON()))
	})
	mux.HandleFunc("/add/trayTexts.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(text.TrayTextsJSON()))
	})
	p := &feedPage{open(t, mux), t}
	p.Wait(t, started)
	return p
}

// feedCall is what the feed was given.
type feedCall struct {
	Method string   `json:"method"`
	During string   `json:"during"`
	Files  []string `json:"files"`
}

type sheet struct {
	Text       string `json:"text"`
	PasteThere bool   `json:"pasteThere"`
}

// wantCall waits until the feed has read the files of exactly one call.
func (p *feedPage) wantCall(method, during string, files ...string) {
	p.t.Helper()
	p.Wait(p.t, "document.querySelector('"+ownTray+" li')")
	p.do("")
	got := enginetest.Eval[[]feedCall](p.t, p.Page, "added.takeCalls()")
	if len(got) == 1 {
		slices.Sort(got[0].Files)
	}
	slices.Sort(files)
	if len(got) != 1 || got[0].Method != method || got[0].During != during || !slices.Equal(got[0].Files, files) {
		p.t.Errorf("calls %q, want %s in %q with %q", got, method, during, files)
	}
}

func (p *feedPage) wantNoCall() {
	p.t.Helper()
	if got := enginetest.Eval[[]feedCall](p.t, p.Page, "added.takeCalls()"); len(got) != 0 {
		p.t.Errorf("calls %q, want none", got)
	}
}

func (p *feedPage) wantSheets(want ...sheet) {
	p.t.Helper()
	p.do("")
	if got := enginetest.Eval[[]sheet](p.t, p.Page, "added.takeSheets()"); !slices.Equal(got, want) {
		p.t.Errorf("text sheets %+v, want %+v", got, want)
	}
}

// wantMessages lets the joined messages appear and compares all that are
// visible, as "kind: text".
func (p *feedPage) wantMessages(want ...string) {
	p.t.Helper()
	p.pass(1000)
	got := enginetest.Eval[[]string](p.t, p.Page, "added.messages().map(({kind, text}) => `${kind}: ${text}`)")
	if !slices.Equal(got, want) {
		p.t.Errorf("messages %q, want %q", got, want)
	}
}

// wantRows compares the names of the rows to send, in any order.
func (p *feedPage) wantRows(want ...string) {
	p.t.Helper()
	got := enginetest.Eval[[]string](p.t, p.Page,
		`Array.from(document.querySelectorAll("`+ownTray+` [data-part=name]"), (name) => name.textContent)`)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		p.t.Errorf("rows %q, want %q", got, want)
	}
}

// makeFiles makes files below a new folder, each with its name as content.
func makeFiles(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// choose clicks the elements, of which the last opens a file dialog, and
// chooses paths in it.
func (p *feedPage) choose(paths []string, clicks ...string) {
	p.t.Helper()
	p.chooseAfter("", paths, clicks...)
}

// chooseAfter runs a statement while the dialog of choose is open.
func (p *feedPage) chooseAfter(statement string, paths []string, clicks ...string) {
	p.t.Helper()
	intercept := func(on bool) {
		_, err := chromedp.Call(p.Context(), page.SetInterceptFileChooserDialog, page.SetInterceptFileChooserDialogParams{Enabled: on})
		if err != nil {
			p.t.Fatal(err)
		}
	}
	opened := make(chan *page.EventFileChooserOpened, 1)
	if err := chromedp.Listen(p.Context(), func(ev any) {
		if ev, ok := ev.(*page.EventFileChooserOpened); ok {
			select {
			case opened <- ev:
			default:
			}
		}
	}); err != nil {
		p.t.Fatal(err)
	}
	intercept(true)
	defer intercept(false)
	for _, selector := range clicks {
		p.click(selector)
	}
	select {
	case ev := <-opened:
		p.do(statement)
		_, err := chromedp.Call(p.Context(), dom.SetFileInputFiles,
			dom.SetFileInputFilesParams{Files: paths, BackendNodeID: ev.BackendNodeID})
		if err != nil {
			p.t.Fatal(err)
		}
	case <-time.After(p.Timeout):
		p.t.Fatal("no file dialog opened")
	}
}

// addEntry are the clicks that lead to an entry for adding.
func addEntry(kind string, wide bool) []string {
	if wide {
		return []string{ownTray + " footer [data-add=" + kind + "]"}
	}
	return []string{phoneAdd, "#addMenu [data-add=" + kind + "]"}
}

// drag sends one step of a drag from outside the page to a place in it.
func (p *feedPage) drag(kind input.DispatchDragEventType, x, y float64, data *input.DragData) {
	p.t.Helper()
	_, err := chromedp.Call(p.Context(), input.DispatchDragEvent,
		input.DispatchDragEventParams{Type: kind, X: x, Y: y, Data: data})
	if err != nil {
		p.t.Fatalf("%s: %v", kind, err)
	}
	p.do("")
}

func (p *feedPage) dragIn(data *input.DragData) {
	p.t.Helper()
	p.drag(input.DispatchDragEventTypeDragEnter, 100, 300, data)
	p.drag(input.DispatchDragEventTypeDragOver, 100, 300, data)
}

func fileDrag(paths ...string) *input.DragData {
	return &input.DragData{Items: []*input.DragDataItem{}, Files: paths, DragOperationsMask: 1}
}

// drop drops data, which was dragged in, and leaves the browser the time that a
// navigation would take. The page has to be the same, and the only one.
func (p *feedPage) drop(data *input.DragData) {
	p.t.Helper()
	pages := func() (count int) {
		targets, err := chromedp.Targets(p.Context())
		if err != nil {
			p.t.Fatal(err)
		}
		for _, target := range targets {
			if target.Type == "page" {
				count++
			}
		}
		return count
	}
	before := pages()
	p.do("window.marker = location.href")
	p.drag(input.DispatchDragEventTypeDrop, 100, 300, data)
	enginetest.Eval[any](p.t, p.Page, `(() => {
		const {promise, resolve} = Promise.withResolvers();
		setTimeout(resolve, 500);
		return promise;
	})()`)
	if !p.is("window.marker === location.href") {
		p.t.Error("the page is not the same")
	}
	if after := pages(); after != before {
		p.t.Errorf("%d pages are open, want %d", after, before)
	}
}

// failures makes the feed fail and collects what the console would show.
const failures = `added.state.fails = true; window.failures = []; console.error = ({message}) => failures.push(message)`

func (p *feedPage) wantFailures(want ...string) {
	p.t.Helper()
	p.do("")
	if got := enginetest.Eval[[]string](p.t, p.Page, "failures"); !slices.Equal(got, want) {
		p.t.Errorf("failures %q, want %q", got, want)
	}
}

func TestAddFromDialogs(t *testing.T) {
	page := openAdd(t)
	dir := makeFiles(t, "um.txt", "dois.txt", "pasta/a.txt", "pasta/sub/b.txt")
	one, two := filepath.Join(dir, "um.txt"), filepath.Join(dir, "dois.txt")

	page.atEachWidth(t, "Two files", func(p *feedPage, wide bool) {
		p.choose([]string{one, two}, addEntry("files", wide)...)
		p.wantCall("addFiles", "change", "um.txt", "dois.txt")
		p.wantRows("um.txt", "dois.txt")
		p.wantMessages("success: 2 arquivos adicionados")
	})

	page.atEachWidth(t, "The same file twice", func(p *feedPage, wide bool) {
		for range 2 {
			p.choose([]string{one}, addEntry("files", wide)...)
			p.wantCall("addFiles", "change", "um.txt")
		}
		p.wantRows("um.txt", "um.txt")
		p.wantMessages("success: 2 arquivos adicionados")
	})

	page.atEachWidth(t, "A folder", func(p *feedPage, wide bool) {
		p.choose([]string{filepath.Join(dir, "pasta")}, addEntry("folder", wide)...)
		p.wantCall("addFiles", "change", "pasta/a.txt", "pasta/sub/b.txt")
		p.wantRows("pasta")
	})

	page.atEachWidth(t, "The session ends during the dialog", func(p *feedPage, wide bool) {
		p.chooseAfter("added.state.active = false", []string{one}, addEntry("files", wide)...)
		p.do("")
		p.wantNoCall()
		if !p.is(`document.querySelector("[data-pick=files]").value === ""`) {
			p.t.Error("the same file cannot be chosen again")
		}
	})

	page.atEachWidth(t, "The feed fails", func(p *feedPage, wide bool) {
		p.do(failures)
		p.choose([]string{one}, addEntry("files", wide)...)
		p.wantFailures("addFiles")
	})

	page.atEachWidth(t, "A text", func(p *feedPage, wide bool) {
		for _, selector := range addEntry("text", wide) {
			p.click(selector)
		}
		p.wantSheets(sheet{})
	})

	page.atEachWidth(t, "Unreadable file", func(p *feedPage, wide bool) {
		p.push(event{"type": "addedProblem", "addedId": "a", "path": "fotos/a.jpg", "reason": "read"})
		p.wantMessages("error: Não foi possível ler fotos/a.jpg")
	})

	page.atEachWidth(t, "Many problems", func(p *feedPage, wide bool) {
		p.push(ownFile("o1", "a", 1))
		// Loose files, and the files of one folder.
		for i := range 20 {
			p.push(event{"type": "addedProblem", "addedId": fmt.Sprint("a", i), "path": fmt.Sprint(i, ".jpg"), "reason": "read"})
		}
		for i := range 3 {
			p.push(event{"type": "addedProblem", "addedId": "b", "path": fmt.Sprint("fotos/", i), "reason": "name"})
		}
		p.wantMessages("success: 1 arquivo adicionado", "error: Não foi possível ler 20 itens",
			"error: Nomes longos demais, 3 arquivos não serão enviados")
	})

	page.atEachWidth(t, "Messages of the feed", func(p *feedPage, wide bool) {
		replaced := ownFile("o3", "c", 1)
		replaced["replaces"] = "o1"
		p.push(event{"type": "reset"}, ownFile("o1", "a", 1), event{"type": "resetEnd"}, ownText("o2", "oi"), replaced)
		p.wantMessages()
		p.push(ownFile("o4", "d", 1))
		p.wantMessages("success: 1 arquivo adicionado")
		p.push(event{"type": "addedProblem", "addedId": "a", "path": "{path}/$&", "reason": "watch"},
			event{"type": "addedProblem", "addedId": "a", "path": "b", "reason": "constructor"})
		p.wantMessages("success: 1 arquivo adicionado",
			"info: A pasta será verificada a cada 2 segundos: {path}/$&", "error: Problema com b")
	})
}

func TestAddFolderEntry(t *testing.T) {
	p := openAdd(t)
	entries := func(folders bool) func(p *feedPage, wide bool) {
		return func(p *feedPage, wide bool) {
			menu := !wide
			if menu {
				p.click(phoneAdd)
			}
			p.wantVisible("#addMenu [data-add=files]", menu)
			p.wantVisible(ownTray+" footer [data-add=files]", wide)
			p.wantVisible("#addMenu [data-add=folder]", menu && folders)
			p.wantVisible(ownTray+" footer [data-add=folder]", wide && folders)
		}
	}
	// Each device replaces the one before it.
	pretend := func(userAgent, script string) {
		t.Helper()
		_, err := chromedp.Call(p.Context(), emulation.SetUserAgentOverride, emulation.SetUserAgentOverrideParams{UserAgent: userAgent})
		if err != nil {
			t.Fatal(err)
		}
		_, err = chromedp.Call(p.Context(), page.AddScriptToEvaluateOnNewDocument,
			page.AddScriptToEvaluateOnNewDocumentParams{Source: script})
		if err != nil {
			t.Fatal(err)
		}
	}
	touchPoints := func(count int) string {
		return fmt.Sprintf(`Object.defineProperty(Navigator.prototype, "maxTouchPoints", {configurable: true, get: () => %d})`, count)
	}

	const (
		linux = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36"
		mac   = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.3 Safari/605.1.15"
	)
	for _, device := range []struct {
		name, userAgent, script string
		folders                 bool
	}{
		{"Android", "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Mobile Safari/537.36", touchPoints(5), false},
		{"iPhone", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_3 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.3 Mobile/15E148 Safari/604.1", touchPoints(5), false},
		{"iPad", mac, touchPoints(5), false},
		{"Mac", mac, touchPoints(0), true},
		{"Laptop with a touch screen", linux, touchPoints(10), true},
		{"Folders cannot be chosen", linux, "delete HTMLInputElement.prototype.webkitdirectory", false},
	} {
		pretend(device.userAgent, device.script)
		p.atEachWidth(t, device.name, entries(device.folders))
	}
}

func TestAddByDrag(t *testing.T) {
	page := openAdd(t)
	dir := makeFiles(t, "um.txt", "dois.txt", "pasta/a.txt", "pasta/sub/b.txt")
	one := filepath.Join(dir, "um.txt")
	all := fileDrag(one, filepath.Join(dir, "dois.txt"), filepath.Join(dir, "pasta"))

	page.atEachWidth(t, "Drop during a session", func(p *feedPage, wide bool) {
		enginetest.Eval[any](p.t, p.Page, `{
			window.changes = 0;
			document.querySelector("`+overlay+`").addEventListener("beforetoggle", () => { changes++; });
		}`)
		p.dragIn(all)
		p.wantText(overlay, "Solte para enviar Vai para Notebook")
		// Over the header, both trays and the buttons.
		for _, at := range [][2]float64{{20, 20}, {100, 140}, {300, 400}, {200, 770}, {370, 770}, {10, 790}} {
			p.drag(input.DispatchDragEventTypeDragOver, at[0], at[1], all)
		}
		// The first drag over shows it, and the pointer crossing elements does not
		// change it.
		if !p.is("changes === 1") {
			p.t.Error("the overlay flickered")
		}
		p.drag(input.DispatchDragEventTypeDrop, 20, 20, all)
		p.wantCall("addDropped", "drop", "um.txt", "dois.txt", "pasta/a.txt", "pasta/sub/b.txt")
		p.wantVisible(overlay, false)
		p.wantRows("um.txt", "dois.txt", "pasta")
		p.wantMessages("success: 4 arquivos adicionados")
	})

	page.atEachWidth(t, "Before the other device", func(p *feedPage, wide bool) {
		p.do(`added.state.peer = ""`)
		p.dragIn(fileDrag(one))
		p.wantText(overlay, "Solte para enviar Fica pronto para quando o outro dispositivo entrar")
	})

	// A cancelled drag leaves the window too. The dragCancel of the protocol
	// tells the page nothing.
	page.atEachWidth(t, "The drag leaves", func(p *feedPage, wide bool) {
		p.dragIn(fileDrag(one))
		p.wantVisible(overlay, true)
		// Safari before 26.5 never names the element that the drag enters.
		p.do(`document.getElementById("transfer").dispatchEvent(new DragEvent("dragleave", {bubbles: true}))`)
		p.wantVisible(overlay, true)
		// Past the edge of the window.
		p.drag(input.DispatchDragEventTypeDragOver, -10, -10, fileDrag(one))
		p.wantVisible(overlay, false)
		p.wantNoCall()
	})

	page.atEachWidth(t, "The session ends during the drag", func(p *feedPage, wide bool) {
		p.dragIn(fileDrag(one))
		p.wantVisible(overlay, true)
		p.do("added.state.active = false")
		p.drag(input.DispatchDragEventTypeDragOver, 100, 300, fileDrag(one))
		p.wantVisible(overlay, false)
		p.drop(fileDrag(one))
		p.wantNoCall()
	})

	page.atEachWidth(t, "The session ends right before the drop", func(p *feedPage, wide bool) {
		p.dragIn(fileDrag(one))
		p.do("added.state.active = false")
		p.drop(fileDrag(one))
		p.wantVisible(overlay, false)
		p.wantNoCall()
	})

	page.atEachWidth(t, "The menu is open", func(p *feedPage, wide bool) {
		if wide {
			return
		}
		p.click(phoneAdd)
		p.dragIn(fileDrag(one))
		if !p.is(`(() => {
			const {x, y, width, height} = document.getElementById("addMenu").getBoundingClientRect();
			return width > 0 && document.elementFromPoint(x + width / 2, y + height / 2) === document.querySelector("` + overlay + `");
		})()`) {
			p.t.Error("the menu covers the overlay")
		}
		if !p.is(`(() => {
			const {x, y, width, height} = document.querySelector("` + overlay + `").getBoundingClientRect();
			return x === 0 && y === 0 && width === innerWidth && height === innerHeight;
		})()`) {
			p.t.Error("the overlay does not cover the page")
		}
	})

	page.atEachWidth(t, "Drop on the home screen", func(p *feedPage, wide bool) {
		p.do(`added.state.active = false;
			document.getElementById("transfer").hidden = true; document.getElementById("home").hidden = false`)
		p.dragIn(fileDrag(one))
		p.wantVisible(overlay, false)
		// The page takes the drag, so the browser does not, and allows no drop.
		if !p.is(`added.lastOver().defaultPrevented && added.lastOver().dropEffect === "none"`) {
			p.t.Error("the browser may open the file")
		}
		p.drop(fileDrag(one))
		p.wantNoCall()
		p.wantMessages()
	})

	page.atEachWidth(t, "Dragged text and links", func(p *feedPage, wide bool) {
		for _, kind := range []string{"text/plain", "text/uri-list"} {
			data := &input.DragData{Items: []*input.DragDataItem{{MimeType: kind, Data: "http://127.0.0.1:1/"}}, DragOperationsMask: 1}
			p.dragIn(data)
			p.wantVisible(overlay, false)
			if !p.is(`added.lastOver().defaultPrevented && added.lastOver().dropEffect === "none"`) {
				p.t.Errorf("the browser may open the %s", kind)
			}
			p.drop(data)
		}
		p.wantNoCall()
		p.wantSheets()
	})

	page.atEachWidth(t, "Text over a text field", func(p *feedPage, wide bool) {
		p.do(`window.field = document.body.appendChild(document.createElement("textarea"));
			field.style = "position: fixed; inset: 0; width: 100%; height: 100%"`)
		data := &input.DragData{Items: []*input.DragDataItem{{MimeType: "text/plain", Data: "olá"}}, DragOperationsMask: 1}
		p.dragIn(data)
		p.drop(data)
		if !p.is(`field.value === "olá"`) {
			p.t.Error("the field did not get the text")
		}
		p.do("field.readOnly = true")
		p.dragIn(data)
		if !p.is("added.lastOver().defaultPrevented") {
			p.t.Error("a field that cannot be changed leaves the text to the browser")
		}
	})

	page.atEachWidth(t, "The feed fails", func(p *feedPage, wide bool) {
		p.do(failures)
		p.dragIn(fileDrag(one))
		p.drop(fileDrag(one))
		p.wantVisible(overlay, false)
		p.wantFailures("addDropped")
	})

	page.atEachWidth(t, "Created again", func(p *feedPage, wide bool) {
		p.do("added.createAgain()")
		p.dragIn(fileDrag(one))
		p.drop(fileDrag(one))
		p.wantCall("addDropped", "drop", "um.txt")
		p.choose([]string{one}, addEntry("files", wide)...)
		p.wantCall("addFiles", "change", "um.txt")
	})

	page.atEachWidth(t, "A picture of the page", func(p *feedPage, wide bool) {
		p.do(`window.picture = document.body.appendChild(document.createElement("img"));
			picture.dispatchEvent(new DragEvent("dragstart", {bubbles: true}))`)
		p.dragIn(fileDrag(one))
		p.wantVisible(overlay, false)
		p.drop(fileDrag(one))
		p.wantNoCall()
		// Removed from the page, it sends no dragend.
		p.do("picture.remove()")
		p.dragIn(fileDrag(one))
		p.wantVisible(overlay, true)
	})

	page.atEachWidth(t, "A cancelled drag of the page", func(p *feedPage, wide bool) {
		p.do(`document.body.addEventListener("dragstart", (event) => event.preventDefault());
			document.body.dispatchEvent(new DragEvent("dragstart", {bubbles: true, cancelable: true}))`)
		p.dragIn(fileDrag(one))
		p.wantVisible(overlay, true)
	})
}

// permit sets what the page may do with the clipboard.
func (p *feedPage) permit(name string, setting browser.PermissionSetting) {
	p.t.Helper()
	_, err := chromedp.CallBrowser(p.Context(), browser.SetPermission, browser.SetPermissionParams{
		Permission: &browser.PermissionDescriptor{Name: name}, Setting: setting,
	})
	if err != nil {
		p.t.Fatal(err)
	}
}

const (
	// The clipboard of a headless browser is its own, not that of the system.
	copyPicture = `(async () => {
		const blob = await new OffscreenCanvas(2, 2).getContext("2d").canvas.convertToBlob();
		await navigator.clipboard.write([new ClipboardItem({"image/png": blob})]);
	})()`
	copyText = `navigator.clipboard.writeText("olá\nmundo")`
	// Cells of a spreadsheet, and a picture of a page.
	copyCells = `(async () => {
		const blob = await new OffscreenCanvas(2, 2).getContext("2d").canvas.convertToBlob();
		await navigator.clipboard.write([new ClipboardItem({"text/plain": "1\t2", "text/html": "<b>1</b>", "image/png": blob})]);
	})()`
	copyPagePicture = `(async () => {
		const blob = await new OffscreenCanvas(2, 2).getContext("2d").canvas.convertToBlob();
		await navigator.clipboard.write([new ClipboardItem({"text/html": "<img src='a.png'>", "image/png": blob})]);
	})()`
)

// paste presses Ctrl+V.
func (p *feedPage) paste() {
	p.t.Helper()
	for _, kind := range []input.DispatchKeyEventType{input.DispatchKeyEventTypeKeyDown, input.DispatchKeyEventTypeKeyUp} {
		params := input.DispatchKeyEventParams{Type: kind, Modifiers: 2, Key: "v", Code: "KeyV", WindowsVirtualKeyCode: 86}
		if kind == input.DispatchKeyEventTypeKeyDown {
			params.Commands = []string{"Paste"}
		}
		if _, err := chromedp.Call(p.Context(), input.DispatchKeyEvent, params); err != nil {
			p.t.Fatal(err)
		}
	}
	p.do("")
}

func TestAddByPaste(t *testing.T) {
	page := openAdd(t)
	page.permit("clipboard-read", browser.PermissionSettingGranted)
	page.permit("clipboard-write", browser.PermissionSettingGranted)
	copied := func(p *feedPage, statement string) {
		enginetest.Eval[any](p.t, p.Page, statement)
	}

	page.atEachWidth(t, "Screenshot", func(p *feedPage, wide bool) {
		copied(p, copyPicture)
		p.paste()
		p.wantCall("addDropped", "paste", "image.png")
		p.wantRows("image.png")
		p.wantSheets()
		p.wantMessages("success: 1 arquivo adicionado")
	})

	page.atEachWidth(t, "Cells and a picture of a page", func(p *feedPage, wide bool) {
		copied(p, copyCells)
		p.paste()
		p.wantSheets(sheet{Text: "1\t2"})
		p.wantNoCall()
		copied(p, copyPagePicture)
		p.paste()
		p.wantCall("addDropped", "paste", "image.png")
		p.wantSheets()
	})

	page.atEachWidth(t, "Pasted text", func(p *feedPage, wide bool) {
		copied(p, copyText)
		p.paste()
		p.wantSheets(sheet{Text: "olá\nmundo"})
		p.wantNoCall()
	})

	page.atEachWidth(t, "Paste in a text field", func(p *feedPage, wide bool) {
		copied(p, copyText)
		p.do(`window.field = document.body.appendChild(document.createElement("textarea")); field.focus()`)
		p.paste()
		p.wantSheets()
		if !p.is(`field.value === "olá\nmundo"`) {
			p.t.Error("the field did not get the text")
		}
	})

	page.atEachWidth(t, "Paste on the home screen", func(p *feedPage, wide bool) {
		p.do("added.state.active = false")
		for _, statement := range []string{copyText, copyPicture} {
			copied(p, statement)
			p.paste()
		}
		p.wantSheets()
		p.wantNoCall()
	})

	// Only a phone has the entry.
	paste := addEntry("paste", false)
	clickPaste := func(p *feedPage) {
		for _, selector := range paste {
			p.click(selector)
		}
	}

	page.atEachWidth(t, "Clipboard entry", func(p *feedPage, wide bool) {
		if wide {
			return
		}
		copied(p, copyText)
		clickPaste(p)
		p.Wait(p.t, "document.querySelector('#addMenu:not(:popover-open)')")
		p.wantSheets(sheet{Text: "olá\nmundo"})

		copied(p, `navigator.clipboard.writeText("")`)
		clickPaste(p)
		p.wantSheets(sheet{PasteThere: true})
		p.wantNoCall()

		copied(p, copyPicture)
		clickPaste(p)
		p.wantCall("addFiles", "", "image.png")
		p.wantSheets()
	})

	page.atEachWidth(t, "Clipboard entry with cells and a picture of a page", func(p *feedPage, wide bool) {
		if wide {
			return
		}
		copied(p, copyCells)
		clickPaste(p)
		p.wantSheets(sheet{Text: "1\t2"})
		p.wantNoCall()
		copied(p, copyPagePicture)
		clickPaste(p)
		p.wantCall("addFiles", "", "image.png")
		p.wantSheets()
	})

	page.atEachWidth(t, "The session ends while the clipboard is read", func(p *feedPage, wide bool) {
		if wide {
			return
		}
		p.do(`const read = navigator.clipboard.read.bind(navigator.clipboard);
			navigator.clipboard.read = () => { added.state.active = false; return read(); }`)
		for _, statement := range []string{copyText, copyPicture} {
			copied(p, statement)
			p.do("added.state.active = true")
			clickPaste(p)
			p.wantSheets()
			p.wantNoCall()
		}
	})

	page.atEachWidth(t, "Clipboard refused", func(p *feedPage, wide bool) {
		if wide {
			return
		}
		copied(p, copyText)
		p.permit("clipboard-read", browser.PermissionSettingDenied)
		clickPaste(p)
		p.wantSheets(sheet{PasteThere: true})
		p.wantNoCall()
	})
}
