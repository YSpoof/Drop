package pagetest

import (
	"fmt"
	"slices"
	"testing"

	"drop/internal/web/enginetest"
)

func (p *feedPage) address() string {
	p.t.Helper()
	return enginetest.Eval[string](p.t, p.Page, "location.href.slice(location.origin.length)")
}

func TestOpeningAShareLink(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Link from the other device", "/?c=4821", func(p *feedPage, wide bool) {
		if got := p.address(); got != "/" {
			p.t.Errorf("the address is %q", got)
		}
		p.attach()
		p.wantAsked(asked{Type: "join", Code: "4821"})
		p.push(guest4821, connectedTo("Galaxy de Ana", false))
		p.wantScreen("transfer")
	})

	for _, code := range []string{"48", "48210", "48a1", ""} {
		page.atEachSize(t, "Broken link "+code, "/?c="+code, func(p *feedPage, wide bool) {
			p.attach()
			p.wantAsked()
			p.wantScreen("home")
			p.wantText(failure, "")
			p.wantToasts()
			p.wantVisible(hostButton+":enabled", true)
			if got := p.address(); got != "/" {
				p.t.Errorf("the address is %q", got)
			}
		})
	}

	page.atEachSize(t, "Browser that lacks something", "/?c=4821", func(p *feedPage, wide bool) {
		p.push(event{"type": "reset"},
			event{"type": "browserInfo", "storage": "memory", "fileLimit": 512 * mib, "saveByTap": false, "missing": []string{"webRtc"}},
			event{"type": "settings", "autoDownload": false, "name": ""}, event{"type": "resetEnd"})
		p.wantAsked()
		p.wantVisible(hostButton+":disabled", true)
	})
}

func savedSession(role, code string, ownItems int) event {
	return event{"type": "sessionSaved", "role": role, "code": code, "ownItems": ownItems}
}

func TestSessionAfterAReload(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Host reloads", "/", func(p *feedPage, wide bool) {
		p.attach(savedSession("host", "4821", 0))
		p.wantAsked(asked{Type: "host"})
		p.push(hostSession, codeIs("4821"))
		p.wantToasts()
		p.push(linkState("reconnecting"))
		p.wantScreen("transfer")
		p.wantText(peer, "Outro dispositivo")
		p.wantText(link, "Reconectando…")
		p.push(connectedTo("Galaxy de Ana", false))
		p.wantText(peer, "Galaxy de Ana")
	})

	page.atEachSize(t, "Guest reloads", "/", func(p *feedPage, wide bool) {
		p.attach(savedSession("guest", "0937", 0))
		p.wantAsked(asked{Type: "join", Code: "0937"})
	})

	page.atEachSize(t, "Files lost by the reload", "/", func(p *feedPage, wide bool) {
		p.attach(savedSession("host", "4821", 3))
		p.wantToasts("error: 3 arquivos precisam ser escolhidos de novo.")
		p.pass(6000)
		p.attach(savedSession("host", "4821", 3))
		p.wantToasts()
		p.wantAsked(asked{Type: "host"})
	})

	page.atEachSize(t, "Own link opened by the host", "/?c=4821", func(p *feedPage, wide bool) {
		p.attach(savedSession("host", "4821", 0))
		p.wantAsked(asked{Type: "host"})
	})

	page.atEachSize(t, "Another share link", "/?c=0937", func(p *feedPage, wide bool) {
		p.attach(savedSession("host", "4821", 0))
		p.wantAsked(asked{Type: "join", Code: "0937"})
	})

	page.atEachSize(t, "Another code for the host", "/", func(p *feedPage, wide bool) {
		p.attach(savedSession("host", "4821", 0))
		p.push(hostSession, codeIs("0937"))
		p.wantToasts("info: O código mudou. O novo é 0937.")
	})
}

// shareFile stores a file as the service worker does for the share target.
func (p *feedPage) shareFile(name string) {
	p.t.Helper()
	enginetest.Eval[any](p.t, p.Page, fmt.Sprintf(`(async () => {
		const headers = {"X-File-Name": %[1]q, "X-File-Size": "1", "X-Shared-At": String(Date.now())};
		await (await caches.open("dropShare")).put("/web-share-catcher/" + %[1]q, new Response("a", {headers}));
	})()`, name))
}

// Shared files are added before a session starts, and a failed share says so.
func TestStartWithAShare(t *testing.T) {
	page := openShell(t, "/")
	const failed = "error: Os arquivos compartilhados não chegaram. Compartilhe de novo."
	for _, address := range []string{"/?shared=1", "/?shared=failed"} {
		page.atEachSize(t, "Failed share "+address, address, func(p *feedPage, wide bool) {
			p.attach()
			p.wantToasts(failed)
			if got := p.address(); got != "/" {
				p.t.Errorf("the address is %q", got)
			}
		})
	}
	page.atEachSize(t, "Shared photos and a share link", "/?shared=1&c=4821", func(p *feedPage, wide bool) {
		p.shareFile("a.jpg")
		p.attach()
		p.wantToasts()
		p.wantAsked(asked{Type: "join", Code: "4821"})
		p.wantFeedCalls("addFiles a.jpg")
	})

	page.atEachSize(t, "Photos from the gallery", "/?shared=1", func(p *feedPage, wide bool) {
		for _, name := range []string{"a.jpg", "b.jpg", "c.jpg"} {
			p.shareFile(name)
		}
		p.attach()
		p.wantText(toSendLine+" p", "3 arquivos prontos para enviar.")
		p.wantToasts()
		p.wantFeedCalls("addFiles a.jpg b.jpg c.jpg")
		p.wantNoCommand()

		// Reload after a share
		p.visit("/")
		p.Wait(p.t, started)
		p.attach()
		p.wantToasts()
		p.wantFeedCalls()
	})

	page.atEachSize(t, "Unread files and a failed share", "/?shared=failed", func(p *feedPage, wide bool) {
		p.shareFile("a.jpg")
		p.attach()
		p.wantToasts(failed)
		p.wantFeedCalls("addFiles a.jpg")
	})

	page.atEachSize(t, "Session continues at the same time", "/?shared=1", func(p *feedPage, wide bool) {
		p.shareFile("a.jpg")
		p.attach(savedSession("host", "4821", 0))
		p.wantAsked(asked{Type: "host"})
		p.wantFeedCalls("addFiles a.jpg")
	})

	page.atEachSize(t, "Browser that lacks something", "/?shared=1", func(p *feedPage, wide bool) {
		p.shareFile("a.jpg")
		p.push(lacking("webRtc")...)
		p.wantFeedCalls()
		if !p.is(`caches.open("dropShare").then((store) => store.keys()).then(({length}) => length === 1)`) {
			p.t.Error("the shared file is gone")
		}
		p.is(`caches.delete("dropShare")`)
	})
}

func (p *feedPage) wantFeedCalls(want ...string) {
	p.t.Helper()
	if got := enginetest.Eval[[]string](p.t, p.Page, "feed.takeCalls()"); !slices.Equal(got, want) {
		p.t.Errorf("the feed and the host were asked for %q, want %q", got, want)
	}
}
