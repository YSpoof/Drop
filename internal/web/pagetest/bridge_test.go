package pagetest

import (
	"fmt"
	"net/http"
	"path"
	"strings"
	"testing"

	"drop/internal/web"
	"drop/internal/web/assets"
	"drop/internal/web/enginetest"
)

// openBridge opens the app with a second shell, whose senders are in shell and
// whose reports of a detail that does not fit are in reports.
func openBridge(t *testing.T) *feedPage {
	t.Helper()
	p := openShell(t, "/")
	enginetest.Eval[any](t, p.Page, `(async () => {
		const {createShell} = `+moduleOf("shell.js")+`;
		window.shell = createShell({});
		window.reports = [];
		addEventListener("error", (event) => {
			reports.push(event.message);
			event.preventDefault();
		});
	})()`)
	return p
}

// sent holds a detail for each event from the scripts to the shell.
var sent = []struct{ name, detail string }{
	{
		"session",
		`{ready: true, screen: "transfer", link: "connected", role: "host", code: "0937", shareLink: "https://drop.example/?c=0937",
			peer: "Galaxy de Ana 🌊", lan: true, hostAway: true, serverLost: true, problem: "left", retryAfter: 48, outcome: "lost"}`,
	},
	{"counts", `{toSend: 3, toSendTexts: 1, unfinished: 4, unsaved: 5}`},
	{
		"settings",
		`{name: "Ana", autoDownload: true, notify: true, notifyBlocked: true, setupDone: true, donationDue: true, developer: true}`,
	},
	{"stats", `{sentFiles: 1, sentSize: "1,3 GB", receivedFiles: 2, receivedSize: "5 B"}`},
	{
		"browser",
		`{missing: ["webRtc", "storage"], defaultName: "iPhone", installWay: "ios", installed: true, phone: true, canNotify: true}`,
	},
	{"toasts", `[{id: 1, kind: "info", text: "a", label: "b"}, {id: 2, kind: "error", text: "c", label: ""}]`},
	{"sheet", `{name: "text", text: "olá", pasteThere: true}`},
}

// Covers each event from the scripts to the shell with all fields: templstack
// takes a detail only when it has every field of the struct and no other one,
// and the page reports each that it did not take.
func TestBridgeToTheShell(t *testing.T) {
	p := openBridge(t)
	reported := func(statement string) string {
		p.do("reports.length = 0; " + statement)
		return enginetest.Eval[string](t, p.Page, "reports.join()")
	}
	for _, event := range sent {
		if got := reported(fmt.Sprintf("shell.%s(%s)", event.name, event.detail)); got != "" {
			t.Errorf("%s: %s", event.name, got)
		}
		for name, change := range map[string]string{
			"a field less": `(value) => { delete value[Object.keys(value)[0]]; }`,
			"a field more": `(value) => { value.other = 1; }`,
			"another type": `(value) => { value[Object.keys(value)[0]] = {}; }`,
		} {
			got := reported(fmt.Sprintf(`
				const detail = %s;
				(%s)(Array.isArray(detail) ? detail[0] : detail);
				shell.%s(detail)`, event.detail, change, event.name))
			if !strings.Contains(got, "drop:"+event.name) {
				t.Errorf("%s with %s: reports %q", event.name, name, got)
			}
		}
	}
	if got := reported("shell.counts({toSend: NaN, toSendTexts: 0, unfinished: 0, unsaved: 0})"); !strings.Contains(got, "drop:counts") {
		t.Errorf("a number that is none: reports %q", got)
	}

	// The refused ones changed nothing.
	p.wantText(peer, "Galaxy de Ana 🌊")
	p.wantText(link, "Conectado")
	p.wantToasts("info: a", "error: c")
	if got := enginetest.Eval[string](t, p.Page, `document.querySelector("[data-part=ownName]").textContent`); got != "Ana" {
		t.Errorf("this device is %q", got)
	}
}

// Covers each event from the shell to the scripts, but reload, which would end the
// test. The templates send those of the home and waiting screens in the tests of
// these.
func TestBridgeToTheScripts(t *testing.T) {
	p := openShell(t, "/")
	enginetest.Eval[any](t, p.Page, `(async () => {
		const {createShell} = `+moduleOf("shell.js")+`;
		window.heard = [];
		const names = ["host", "join", "leave", "retry", "typed", "sendText", "saveSettings", "resetStats",
			"donationClosed", "saveAll", "discardAll", "toastAction", "toastHold", "notice", "install", "logo"];
		createShell(Object.fromEntries(names.map((name) => [name, (detail) => heard.push([name, detail ?? null])])));
	})()`)
	p.attach()
	for name, details := range map[string][2]string{
		"host": {"null", "null"}, "join": {`"0937"`, `"0937"`}, "leave": {"null", "null"}, "retry": {"null", "null"},
		"typed": {"null", "null"}, "sendText": {`"ação"`, `"ação"`}, "resetStats": {"null", "null"},
		"saveSettings": {
			`{Name: "Ana", AutoDownload: true, Notify: false, NotifyBlocked: true, SetupDone: true, DonationDue: true, Developer: true}`,
			`{"name":"Ana","autoDownload":true,"notify":false,"notifyBlocked":true,"setupDone":true,"donationDue":true,"developer":true}`,
		},
		"donationClosed": {"null", "null"}, "saveAll": {"null", "null"}, "discardAll": {`"toSend"`, `"toSend"`},
		"toastAction": {"7", "7"}, "toastHold": {`{Id: 7, By: "focus", Held: true}`, `{"id":7,"by":"focus","held":true}`}, "notice": {`"linkCopied"`, `"linkCopied"`}, "install": {"null", "null"}, "logo": {"null", "null"},
	} {
		p.do(fmt.Sprintf(`heard.length = 0; dispatchEvent(new CustomEvent("drop:%s", {detail: %s}))`, name, details[0]))
		if got, want := enginetest.Eval[string](t, p.Page, "JSON.stringify(heard)"), `[["`+name+`",`+details[1]+`]]`; got != want {
			t.Errorf("heard %s, want %s", got, want)
		}
	}
}

// uiFolder is the address of the interface scripts, with a slash at its end.
var uiFolder = path.Dir(assets.Static.URL("ui/web.js")) + "/"

// openShell opens the app with testdata/shell/entry.js as its entry, at an
// address of the site such as "/?c=4821".
func openShell(t *testing.T, address string) *feedPage {
	t.Helper()
	return openShellWith(t, web.Config{}, address)
}

// openShellWith is openShell for a site with more in its configuration.
func openShellWith(t *testing.T, cfg web.Config, address string) *feedPage {
	t.Helper()
	cfg.Entry = "/shell/entry.js?ui=" + uiFolder
	mux := http.NewServeMux()
	mux.Handle("/", web.New(cfg))
	mux.Handle("/shell/", http.StripPrefix("/shell/", http.FileServer(http.Dir("testdata/shell"))))
	mux.HandleFunc("/shell/clock.js", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "../uitest/testdata/clock.js")
	})
	p := &feedPage{open(t, mux), t}
	p.Wait(t, started)
	if address != "/" {
		p.visit(address)
	}
	return p
}
