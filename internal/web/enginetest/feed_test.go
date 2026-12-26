package enginetest_test

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"

	"drop/internal/signaling"
	"drop/internal/web/enginetest"
)

func TestFeed(t *testing.T) {
	enginetest.Unit(t, "feed_test.js", "feedAttach_test.js", "feedFiles_test.js")
}

// feedTab is a tab with a feed in the module feedTab.js, which is its variable
// tab.
type feedTab struct {
	*enginetest.Page
	t *testing.T
}

// startFeed starts the feed of a loaded page. config is JavaScript.
func startFeed(t *testing.T, p *enginetest.Page, config string) feedTab {
	t.Helper()
	tab := feedTab{p, t}
	tab.run(`globalThis.tab = await import("../test/feedTab.js"); tab.start({` + config + `})`)
	tab.Wait(t, `tab.last("resetEnd")`)
	return tab
}

// run runs statements in the tab, which can use await.
func (p feedTab) run(statements string) {
	p.t.Helper()
	enginetest.Eval[any](p.t, p.Page, "(async () => {"+statements+"})()")
}

// want compares the value of an expression, as JSON.
func (p feedTab) want(expression, want string) {
	p.t.Helper()
	if got := enginetest.Eval[string](p.t, p.Page, "String(JSON.stringify("+expression+"))"); got != want {
		p.t.Errorf("%s is %s, want %s", expression, got, want)
	}
}

// drop drops files and folders on the page.
func (p feedTab) drop(paths ...string) {
	p.t.Helper()
	data := &input.DragData{Items: []*input.DragDataItem{}, Files: paths, DragOperationsMask: 1}
	for _, kind := range []input.DispatchDragEventType{
		input.DispatchDragEventTypeDragEnter,
		input.DispatchDragEventTypeDragOver,
		input.DispatchDragEventTypeDrop,
	} {
		_, err := chromedp.Call(p.Context(), input.DispatchDragEvent,
			input.DispatchDragEventParams{Type: kind, X: 10, Y: 10, Data: data})
		if err != nil {
			p.t.Fatalf("%s: %v", kind, err)
		}
	}
}

// feedServer is a server with signaling and the public address service. Its two
// addresses are two sites, so each has a storage of its own and counts as
// another device.
func feedServer(t *testing.T) (server *enginetest.Server, first, second string) {
	t.Helper()
	server = enginetest.NewServer(t)
	// It answers nobody, so the test needs no internet: only a privileged
	// process can listen on the port, and none does. Firefox refuses many low
	// ports, such as that of discard.
	serveSignaling(t, server, signaling.ICEServer{URLs: []string{"stun:127.0.0.1:2"}})
	serveAddress(server)
	return server, server.URL + blank, strings.Replace(server.URL, "127.0.0.1", "localhost", 1) + blank
}

// feedPair opens a host and a guest with an open link.
func feedPair(t *testing.T) (b *enginetest.Browser, host, guest feedTab, code string) {
	t.Helper()
	_, first, second := feedServer(t)
	b = enginetest.NewProfile(t).Start(t)
	host = startFeed(t, b.Open(t, first), `defaultName: "Host"`)
	guest = startFeed(t, b.Open(t, second), `defaultName: "Guest"`)
	host.run(`tab.send("host")`)
	host.Wait(t, `tab.last("code")`)
	code = enginetest.Eval[string](t, host.Page, `tab.last("code").code`)
	guest.run(fmt.Sprintf(`tab.send("join", {code: %q})`, code))
	const connected = `tab.last("linkState")?.state === "connected"`
	host.Wait(t, connected)
	guest.Wait(t, connected)
	return b, host, guest, code
}

func randomBytes(size int) []byte {
	data := make([]byte, size)
	_, _ = rand.Read(data)
	return data
}

// writeFile writes a file below dir and returns its path.
func writeFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// wantDownload compares the next download.
func wantDownload(t *testing.T, b *enginetest.Browser, name string, want []byte) {
	t.Helper()
	download := b.Download(t)
	data, err := os.ReadFile(download.Path)
	if err != nil {
		t.Fatal(err)
	}
	if download.Name != name || !bytes.Equal(data, want) {
		t.Errorf("downloaded %q with %d bytes, want %q with %d", download.Name, len(data), name, len(want))
	}
}

// A whole transfer in both directions, through the feed alone.
func TestFeedTransfer(t *testing.T) {
	b, host, guest, _ := feedPair(t)
	dir := t.TempDir()
	fromHost, fromGuest := randomBytes(3<<20+7), randomBytes(1<<20+1)
	folder := map[string][]byte{
		"photos/a.jpg":        randomBytes(500_000),
		"photos/trip/b.jpg":   randomBytes(70_000),
		"photos/trip/ação.md": {},
	}

	host.run(`tab.send("addText", {text: "from the host"})`)
	guest.run(`tab.send("addText", {text: "from the guest"})`)
	host.drop(writeFile(t, dir, "host.bin", fromHost))
	guest.drop(writeFile(t, dir, "guest.bin", fromGuest))
	for name, data := range folder {
		writeFile(t, dir, name, data)
	}
	host.Wait(t, `tab.last("ownItem", {name: "host.bin"})`)
	host.drop(filepath.Join(dir, "photos"))

	guest.Wait(t, `tab.last("offerReceived", {text: "from the host"})`)
	host.Wait(t, `tab.last("offerReceived", {text: "from the guest"})`)
	host.Wait(t, `tab.offers("guest.bin").every(Boolean)`)
	host.run(`tab.send("pull", {ids: tab.offers("guest.bin")})`)
	wantDownload(t, b, "guest.bin", fromGuest)
	guest.Wait(t, `tab.offers("host.bin").every(Boolean)`)
	guest.run(`tab.send("pull", {ids: tab.offers("host.bin")})`)
	wantDownload(t, b, "host.bin", fromHost)

	const names = `"photos/a.jpg", "photos/trip/b.jpg", "photos/trip/ação.md"`
	guest.Wait(t, `tab.offers(`+names+`).every(Boolean)`)
	guest.run(`tab.send("pull", {ids: tab.offers(` + names + `)})`)
	download := b.Download(t)
	if download.Name != "photos.zip" {
		t.Errorf("the folder is saved as %q", download.Name)
	}
	checkFolder(t, download.Path, folder)
	guest.Wait(t, `tab.last("copyState", {name: "photos.zip"})`)
	guest.want(`tab.last("copyState").ids.toSorted()`,
		enginetest.Eval[string](t, guest.Page, `JSON.stringify(tab.offers(`+names+`).toSorted())`))

	// Save again, and as something else than before.
	guest.run(`tab.send("save", {ids: tab.offers("photos/a.jpg")})`)
	wantDownload(t, b, "a.jpg", folder["photos/a.jpg"])
	guest.Wait(t, `tab.last("copyState", {name: "a.jpg"})`)

	host.Wait(t, `tab.seen.filter(({type, state}) => type === "ownState" && state === "delivered").length === 5`)
	for _, p := range []feedTab{host, guest} {
		p.Wait(t, `tab.last("transfersEnded")`)
		p.want(`tab.allPlain()`, "true")
		p.want(`tab.seen.filter(({type, own}) => type === "progress" && own).every(({bytes, size}) => bytes <= size)`, "true")
	}
	host.run(`tab.send("end")`)
	for _, p := range []feedTab{host, guest} {
		p.Wait(t, `tab.last("sessionEnded")`)
		p.want(`tab.last("sessionEnded")`, `{"type":"sessionEnded","outcome":"ended"}`)
	}
}

// manyFiles is a pair whose host offers more files than Chrome saves at once.
type manyFiles struct {
	b     *enginetest.Browser
	guest feedTab
	files map[string][]byte
	// offers is the expression with the ids of the items of the guest.
	offers string
}

func offerManyFiles(t *testing.T) manyFiles {
	t.Helper()
	b, host, guest, _ := feedPair(t)
	dir := t.TempDir()
	files := map[string][]byte{}
	var paths, names []string
	for i := range 13 {
		name := fmt.Sprintf("%d.bin", i)
		files[name] = randomBytes(1000 + i)
		names = append(names, name)
		paths = append(paths, writeFile(t, dir, name, files[name]))
	}
	host.drop(paths...)
	offers := `tab.offers("` + strings.Join(names, `", "`) + `")`
	guest.Wait(t, offers+`.every(Boolean)`)
	return manyFiles{b, guest, files, offers}
}

// pullEach pulls each file on its own, so each is a batch of its own.
func (m manyFiles) pullEach() {
	m.guest.t.Helper()
	m.guest.run(`for (const id of ` + m.offers + `) tab.send("pull", {ids: [id]})`)
}

// download returns the name of the next download and its content.
func (m manyFiles) download(t *testing.T) (name, path string, data []byte) {
	t.Helper()
	download := m.b.Download(t)
	data, err := os.ReadFile(download.Path)
	if err != nil {
		t.Fatal(err)
	}
	return download.Name, download.Path, data
}

func (m manyFiles) check(t *testing.T, downloaded map[string][]byte) {
	t.Helper()
	for name, want := range m.files {
		t.Run(name, func(t *testing.T) {
			if data, ok := downloaded[name]; !ok || !bytes.Equal(data, want) {
				t.Errorf("downloaded: %t, with %d bytes, want %d", ok, len(data), len(want))
			}
		})
	}
}

// Chrome drops the downloads of a tab after the tenth within a second.
func TestFeedManyFilesFinishTogether(t *testing.T) {
	m := offerManyFiles(t)
	m.pullEach()

	downloaded := map[string][]byte{}
	for range m.files {
		name, _, data := m.download(t)
		downloaded[name] = data
	}
	m.check(t, downloaded)
	m.guest.Wait(t, m.offers+`.every((id) => tab.seen.some(({type, state, ids}) => (
		type === "copyState" && state === "saved" && ids.includes(id))))`)
}

// The files that still wait for their turn are saved as one zip, before the
// interface has cleared the lists.
func TestFeedSessionEndsWhileFilesWait(t *testing.T) {
	m := offerManyFiles(t)
	m.guest.run(`const left = new Set(` + m.offers + `);
		tab.feed.subscribe(({type, id, state}) => {
			if (type === "sessionEnded") tab.send("clear");
			if (type === "receivedState" && state === "done" && left.delete(id) && left.size === 0) tab.send("end");
		});`)
	m.pullEach()

	downloaded := map[string][]byte{}
	for zipped := false; !zipped; {
		name, path, data := m.download(t)
		if zipped = strings.HasSuffix(name, ".zip"); !zipped {
			downloaded[name] = data
			continue
		}
		archive, err := zip.OpenReader(path)
		if err != nil {
			t.Fatal(err)
		}
		defer archive.Close()
		for _, entry := range archive.File {
			reader, err := entry.Open()
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := downloaded[entry.Name]; ok {
				t.Errorf("%s is saved twice", entry.Name)
			}
			if downloaded[entry.Name], err = io.ReadAll(reader); err != nil {
				t.Fatal(err)
			}
		}
	}
	m.check(t, downloaded)
}

func checkFolder(t *testing.T, path string, want map[string][]byte) {
	t.Helper()
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	if len(archive.File) != len(want) {
		t.Errorf("%d entries, want %d", len(archive.File), len(want))
	}
	for _, entry := range archive.File {
		reader, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		if expected, ok := want[entry.Name]; err != nil || !ok || !bytes.Equal(data, expected) {
			t.Errorf("entry %q with %d bytes, %v", entry.Name, len(data), err)
		}
	}
}

// The states of the link since the last sessionStarted.
const linkStates = `tab.seen.slice(tab.seen.indexOf(tab.last("sessionStarted")))
	.filter(({type}) => type === "linkState").map(({state, peer}) => peer ? state + " " + peer : state)`

func TestFeedReloadedGuest(t *testing.T) {
	b, host, guest, code := feedPair(t)
	data := randomBytes(100_000)
	host.drop(writeFile(t, t.TempDir(), "a.bin", data))
	guest.Wait(t, `tab.offers("a.bin").every(Boolean)`)
	guest.run(`tab.send("pull", {ids: tab.offers("a.bin")})`)
	wantDownload(t, b, "a.bin", data)
	host.Wait(t, `tab.last("ownState", {state: "delivered"})`)
	peer := enginetest.Eval[string](t, host.Page, `tab.last("linkState").deviceId`)
	hostID := enginetest.Eval[string](t, guest.Page, `tab.last("linkState").deviceId`)

	guest.Reload(t)
	guest = startFeed(t, guest.Page, `defaultName: "Guest"`)
	guest.want(`tab.last("sessionSaved")`, fmt.Sprintf(`{"type":"sessionSaved","role":"guest","code":%q,"ownItems":0}`, code))
	host.Wait(t, `tab.last("linkState").state === "reconnecting"`)
	guest.run(fmt.Sprintf(`tab.send("join", {code: %q})`, code))
	guest.Wait(t, `tab.last("linkState")?.state === "connected"`)
	guest.want(linkStates, `["reconnecting","connecting","connected new"]`)
	guest.want(`tab.seen.find(({type}) => type === "linkState")`,
		fmt.Sprintf(`{"type":"linkState","state":"reconnecting","deviceId":%q}`, hostID))
	host.Wait(t, `tab.last("linkState").state === "connected"`)
	host.want(`[tab.last("linkState").peer, tab.last("linkState").deviceId]`, fmt.Sprintf(`["restarted",%q]`, peer))
	host.want(`tab.last("sessionEnded") ?? null`, "null")
	// The file is there, and it was saved.
	guest.Wait(t, `tab.last("copyState")`)
	guest.want(`tab.last("copyState")`,
		`{"type":"copyState","ids":`+enginetest.Eval[string](t, guest.Page, `JSON.stringify(tab.offers("a.bin"))`)+`,"state":"saved"}`)
	host.Wait(t, `tab.last("ownState").state === "delivered"`)
	guest.run(`tab.send("save", {ids: tab.offers("a.bin")})`)
	wantDownload(t, b, "a.bin", data)
}

func TestFeedReloadedHost(t *testing.T) {
	_, host, guest, code := feedPair(t)
	host.run(`tab.feed.addFiles(["a", "b", "c"].map((name) => new File([name], name)))`)
	guest.Wait(t, `tab.offers("a", "b", "c").every(Boolean)`)
	host.Reload(t)
	host = startFeed(t, host.Page, `defaultName: "Host"`)
	host.want(`tab.last("sessionSaved")`, fmt.Sprintf(`{"type":"sessionSaved","role":"host","code":%q,"ownItems":3}`, code))
	host.run(`tab.send("host")`)
	host.Wait(t, `tab.last("code")`)
	host.want(`tab.last("code").code`, fmt.Sprintf("%q", code))
	guest.Wait(t, `tab.last("linkState", {peer: "restarted"})`)
	guest.want(`tab.last("sessionEnded") ?? null`, "null")
	// The own items of a page are gone with it.
	guest.Wait(t, `tab.offers("a", "b", "c").every((id) => tab.last("offerRemoved", {id}))`)
}

func TestFeedDuplicatedTab(t *testing.T) {
	_, host, guest, code := feedPair(t)
	// The browser copies the storage of the tab into a window that it opens.
	guest.run(`
		globalThis.copy = open(location.href);
		const loaded = Promise.withResolvers();
		copy.onload = loaded.resolve;
		await loaded.promise;
		const script = copy.document.createElement("script");
		script.type = "module";
		script.textContent = 'import * as tab from "../test/feedTab.js"; globalThis.tab = tab; tab.start({});';
		copy.document.body.append(script);`)
	guest.Wait(t, `copy.tab?.last("resetEnd")`)
	guest.want(`copy.tab.last("sessionSaved").code`, fmt.Sprintf("%q", code))
	guest.run(fmt.Sprintf(`copy.tab.send("join", {code: %q})`, code))
	guest.Wait(t, `tab.last("sessionEnded")`)
	guest.want(`tab.last("sessionEnded").outcome`, `"replaced"`)
	// Another sessionId of the same device.
	host.Wait(t, `tab.last("linkState", {peer: "restarted"})`)
	host.want(`new Set(tab.seen.filter(({type}) => type === "linkState").map(({deviceId}) => deviceId)).size`, "1")
	guest.run(`copy.close()`)
}

// feedHello returns the hello that the page sends in a session.
func feedHello(t *testing.T, tab feedTab) (hello struct{ DeviceID, Name, PublicIPv4, Kind, Version string }) {
	t.Helper()
	tab.run(`tab.send("host")`)
	tab.Wait(t, `tab.last("server")`)
	sent := enginetest.Eval[string](t, tab.Page, `tab.last("server").version`)
	if err := json.Unmarshal([]byte(sent), &hello, json.MatchCaseInsensitiveNames(true)); err != nil {
		t.Fatal(err)
	}
	tab.run(`tab.send("end")`)
	tab.Wait(t, `tab.last("sessionEnded")`)
	return hello
}

const toEcho = "signalingUrl: `ws://${location.host}/signaling/echo`"

func TestFeedDeviceID(t *testing.T) {
	server, page, _ := feedServer(t)
	serveFalseServers(t, server)
	profile := enginetest.NewProfile(t)
	b := profile.Start(t)
	tab := startFeed(t, b.Open(t, page), toEcho)
	first := feedHello(t, tab)
	if len(first.DeviceID) != 32 || strings.Trim(first.DeviceID, "0123456789abcdef") != "" {
		t.Errorf("deviceId %q", first.DeviceID)
	}
	if first.Name != "Default name" || first.PublicIPv4 != "203.0.113.7" || first.Kind != "web" || first.Version != "build-1" {
		t.Errorf("hello %+v", first)
	}
	tab.run(`tab.send("setName", {name: "Ana"}); tab.send("setAutoDownload", {on: true})`)
	if second := feedHello(t, startFeed(t, b.Open(t, page), toEcho)); second.DeviceID != first.DeviceID {
		t.Errorf("another tab has the deviceId %q", second.DeviceID)
	}

	blocked := func() string {
		p := b.Open(t, page)
		enginetest.Eval[any](t, p, `for (const name of ["localStorage", "sessionStorage"]) {
			Object.defineProperty(window, name, {get() { throw new DOMException("refused", "SecurityError"); }});
		}
		undefined`)
		return feedHello(t, startFeed(t, p, toEcho)).DeviceID
	}
	ids := []string{first.DeviceID, blocked(), blocked()}
	slices.Sort(ids)
	if len(slices.Compact(ids)) != 3 {
		t.Errorf("pages without storage share a deviceId: %q", ids)
	}

	b.Close()
	b.Problems() // how a closing browser ends its tabs does not matter
	tab = startFeed(t, profile.Start(t).Open(t, page), toEcho)
	tab.want(`tab.last("settings")`, `{"type":"settings","autoDownload":true,"name":"Ana"}`)
	tab.want(`tab.last("sessionSaved") ?? null`, "null")
	if later := feedHello(t, tab); later.DeviceID != first.DeviceID || later.Name != "Ana" {
		t.Errorf("after a restart of the browser: %+v", later)
	}
}

func TestFeedDrop(t *testing.T) {
	_, page, _ := feedServer(t)
	tab := startFeed(t, enginetest.NewProfile(t).Start(t).Open(t, page), "")
	dir := t.TempDir()
	const items = `tab.seen.filter(({type}) => type === "ownItem")`

	write(t, dir, "one.txt", "two.txt", "three/a", "three/b", "three/c")
	tab.drop(filepath.Join(dir, "one.txt"), filepath.Join(dir, "two.txt"), filepath.Join(dir, "three"))
	tab.Wait(t, items+`.length === 5`)
	tab.want(items+`.slice(0, 2).map(({name}) => name)`, `["one.txt","two.txt"]`)
	tab.want(items+`.slice(2).map(({name}) => name).sort()`, `["three/a","three/b","three/c"]`)
	tab.want(`new Set(`+items+`.map(({addedId}) => addedId)).size`, "3")

	var names []string
	for i := range 10 {
		names = append(names, fmt.Sprintf("ten/%d", i))
	}
	write(t, dir, names...)
	if err := os.Chmod(filepath.Join(dir, "ten/3"), 0); err != nil {
		t.Fatal(err)
	}
	tab.drop(filepath.Join(dir, "ten"))
	tab.Wait(t, items+`.length === 14 && tab.last("addedProblem")`)
	tab.want(`(({path, reason}) => [path, reason])(tab.last("addedProblem"))`, `["ten/3","read"]`)
	tab.want(`tab.last("addedProblem").addedId === tab.last("ownItem").addedId`, "true")
	time.Sleep(200 * time.Millisecond)
	tab.want(items+`.length`, "14")
	tab.want(`tab.seen.filter(({type}) => type === "addedProblem").length`, "1")
}

// chromeWith makes Chrome start with one more argument.
func chromeWith(t *testing.T, argument string) {
	t.Helper()
	chrome := os.Getenv("DROP_CHROME")
	for _, name := range []string{"google-chrome-stable", "google-chrome", "chromium", "chromium-browser"} {
		if chrome == "" {
			chrome, _ = exec.LookPath(name)
		}
	}
	script := filepath.Join(t.TempDir(), "chrome")
	code := fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", chrome, argument)
	if err := os.WriteFile(script, []byte(code), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DROP_CHROME", script)
}

func TestFeedInsecurePage(t *testing.T) {
	_, page, _ := feedServer(t)
	chromeWith(t, "--host-resolver-rules=MAP drop.test 127.0.0.1")
	b := enginetest.NewProfile(t).Start(t)
	p := b.Open(t, strings.Replace(page, "127.0.0.1", "drop.test", 1))
	if enginetest.Eval[bool](t, p, "isSecureContext") {
		t.Fatal("the page is a secure context")
	}
	tab := startFeed(t, p, "")
	tab.want(`tab.last("browserInfo")`,
		`{"type":"browserInfo","storage":"memory","fileLimit":536870912,"saveByTap":false,"missing":["secureContext"]}`)
	tab.run(`tab.send("host")`)
	tab.want(`tab.last("commandFailed")`, `{"type":"commandFailed","command":"host","reason":"unsupported"}`)
}

func TestFeedPageInfo(t *testing.T) {
	_, page, _ := feedServer(t)
	b := enginetest.NewProfile(t).Start(t)

	p := b.Open(t, page)
	enginetest.Eval[any](t, p, `void (StorageManager.prototype.getDirectory =
		() => Promise.reject(new DOMException("private", "SecurityError")))`)
	startFeed(t, p, "").want(`tab.last("browserInfo")`,
		`{"type":"browserInfo","storage":"memory","fileLimit":536870912,"saveByTap":false,"missing":[]}`)

	// A policy of the site or an extension blocks the worker of the storage.
	p = b.Open(t, page)
	enginetest.Eval[any](t, p, `{
		const {Worker} = window;
		window.Worker = class extends Worker {
			constructor(url, options) { super("data:text/javascript,import 'data:,('", options); }
		};
		undefined;
	}`)
	blocked := startFeed(t, p, "")
	b.Problems() // The browser reports the worker too.
	blocked.want(`tab.last("browserInfo").missing`, `["storage"]`)
	blocked.run(`tab.send("host"); tab.send("setName", {name: "Ana"})`)
	blocked.want(`tab.seen.slice(-2).map(({type, reason}) => [type, reason ?? ""])`,
		`[["commandFailed","unsupported"],["settings",""]]`)
	p.Reload(t)
	startFeed(t, p, "").want(`tab.last("browserInfo").missing`, `[]`)

	p = b.Open(t, page)
	enginetest.Eval[any](t, p, `delete Promise.withResolvers`)
	old := startFeed(t, p, "")
	old.want(`tab.last("browserInfo").missing`, `["language"]`)
	old.run(`tab.send("join", {code: "4821"}); tab.send("addText", {text: "a"}); tab.send("setName", {name: "Ana"})`)
	old.want(`tab.seen.slice(-3).map(({type, reason}) => [type, reason ?? ""])`,
		`[["commandFailed","unsupported"],["commandFailed","unsupported"],["settings",""]]`)
}
