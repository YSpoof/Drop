package pagetest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/build"
	"drop/internal/text"
	"drop/internal/web/enginetest"
)

const (
	leaveButton = "#leave"
	endedPanel  = "#ended [role=status]"
	retryButton = "#retry"
	goHome      = "#goHome"
	leaveSheet  = "#leaveSheet"
	updateSheet = "#updateSheet"
)

// connectedGuest shows the transfer screen of a guest of 4821 with some items.
func (p *feedPage) connectedGuest(items ...event) {
	p.t.Helper()
	p.attach()
	p.push(guest4821, connectedTo("Galaxy de Ana", false))
	p.push(items...)
	p.pass(250) // the counts
	p.wantScreen("transfer")
	p.commands()
}

// wantHome wants the home screen, ready for the next session and with its
// heading focused.
func (p *feedPage) wantHome() {
	p.t.Helper()
	p.wantScreen("home")
	p.wantHeadingFocused()
	p.wantVisible(hostButton+":enabled", true)
}

// loadsAgain wants the page to load itself again after an action.
func loadsAgain(t *testing.T, p *enginetest.Page, action func()) {
	t.Helper()
	ctx, stop := context.WithTimeout(p.Context(), p.Timeout)
	defer stop()
	loaded := make(chan struct{}, 8)
	if err := chromedp.Listen(ctx, func(ev any) {
		if _, ok := ev.(*page.EventLoadEventFired); ok {
			loaded <- struct{}{}
		}
	}); err != nil {
		t.Fatal(err)
	}
	action()
	select {
	case <-loaded:
	case <-ctx.Done():
		t.Fatal("the page was not loaded again")
	}
	p.Wait(t, started)
}

func (p *feedPage) reloads() int {
	p.t.Helper()
	calls := enginetest.Eval[[]string](p.t, p.Page, "feed.takeCalls()")
	return len(slices.DeleteFunc(calls, func(call string) bool { return call != "newerBuild" }))
}

func TestSessionEndedByTheOtherSide(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Peer ends the session", "/", func(p *feedPage, wide bool) {
		p.do(`window.copied = []; navigator.clipboard.writeText = async (text) => { copied.push(text); }`)
		p.connectedGuest(append(offerText("t1", "olá"), offer("r1", "a.txt", 10), ownFile("o1", "b.txt", 5))...)
		p.wantText(endedPanel, "")
		p.push(ended("ended", nil))
		p.wantScreen("transfer")
		p.wantText(endedPanel, "O outro dispositivo encerrou a sessão.")
		p.wantText(link, "Sessão encerrada")
		p.wantText(peer, "Galaxy de Ana")
		p.wantVisible(retryButton, false)
		p.wantVisible(receivedTray+" li [data-action=download]", false)
		p.wantAsked()
		p.click(receivedTray + " li [data-action=copy]")
		if got := enginetest.Eval[string](p.t, p.Page, "copied.join()"); got != "olá" {
			p.t.Errorf("the clipboard got %q", got)
		}
	})

	page.atEachSize(t, "Opened in another tab", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.push(ended("replaced", nil))
		p.wantScreen("transfer")
		p.wantText(endedPanel, "A sessão continua em outra aba do navegador.")
		p.wantVisible(retryButton, false)
	})

	page.atEachSize(t, "Second attempt fails", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a.txt", 10), ownFile("o1", "b.txt", 5))
		p.push(linkState("reconnecting"), ended("lost", nil))
		p.wantText(endedPanel, "A conexão com o outro dispositivo foi perdida.")
		p.wantText(retryButton, "Tentar de novo")
		p.click(retryButton)
		p.wantAsked(asked{Type: "join", Code: "4821"})
		p.push(guest4821)
		p.wantScreen("transfer")
		p.wantText(endedPanel, "")
		p.wantText(link, "Reconectando…")
		p.wantHeadingFocused()
		p.push(ended("joinFailed", event{"reason": "invalid"}))
		p.wantScreen("transfer")
		p.wantText(endedPanel, "O código 4821 não existe mais.")
		p.wantVisible(retryButton, false)
		for _, tray := range []string{ownTray, receivedTray} {
			if !p.is(fmt.Sprintf(`document.querySelectorAll("%s li").length === 1`, tray)) {
				p.t.Errorf("the items of %s are gone", tray)
			}
		}
		p.wantAsked()
	})

	page.atEachSize(t, "Second attempt succeeds", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.push(ended("lost", nil))
		p.click(retryButton)
		p.push(guest4821, connectedTo("Galaxy de Ana", false))
		p.wantText(link, "Conectado")
		p.wantText(endedPanel, "")
		p.wantVisible(goHome, false)
	})

	page.atEachSize(t, "Code is gone", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.push(linkState("reconnecting"), ended("lost", event{"reason": "invalid"}))
		p.wantScreen("transfer")
		p.wantText(endedPanel, "A conexão com o outro dispositivo foi perdida.")
		p.wantVisible(goHome, true)
		p.wantVisible(retryButton, false)
	})

	page.atEachSize(t, "Lost for a host", "/", func(p *feedPage, wide bool) {
		p.waitingHost("4821")
		p.push(connectedTo("Galaxy de Ana", false), ended("lost", nil))
		p.wantVisible(goHome, true)
		p.wantVisible(retryButton, false)
	})
}

// The home screen is reached although the feed answers late.
func TestWayHomeWithoutAnAnswer(t *testing.T) {
	page := openShell(t, "/")
	replay := event{"type": "sessionStarted", "role": "guest", "code": "4821", "linked": true}
	refused := event{"type": "commandFailed", "command": "clear", "reason": "state"}

	page.atEachSize(t, "During a second attempt", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.push(ended("lost", nil))
		p.click(retryButton)
		p.click(goHome)
		p.wantAsked(asked{Type: "join", Code: "4821"}, asked{Type: "clear"})
		p.push(guest4821)
		p.wantScreen("home")
		p.wantHeadingFocused()
		p.wantAsked(asked{Type: "end"})
		p.push(refused)
		p.wantAsked()
		p.push(ended("ended", nil))
		p.wantAsked(asked{Type: "clear"})
		p.attach()
		p.wantHome()
		p.wantAsked()
	})

	page.atEachSize(t, "During an interruption", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.push(ended("lost", nil))
		p.click(goHome)
		p.wantAsked(asked{Type: "clear"})
		p.push(event{"type": "reset"}, replay, ended("lost", nil), event{"type": "resetEnd"})
		p.wantScreen("home")
		p.wantVisible(hostButton+":disabled", true)
		p.wantAsked()
		p.attach()
		p.wantHome()
		p.wantAsked()
	})
}

func TestLeavingASession(t *testing.T) {
	page := openShell(t, "/")
	running := []event{
		offer("r1", "a.txt", 10), received("r1", "receiving"), offer("r2", "b.txt", 10), received("r2", "pulled"),
		ownFile("o1", "c.txt", 10), ownState("o1", "sending"), ownFile("o2", "d.txt", 10), offer("r3", "e.txt", 10),
	}

	// The clock of the page stands still, so nothing here waits for the counts.
	page.atEachSize(t, "Right after the last transfer ended", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a.txt", 10), received("r1", "receiving"))
		p.push(received("r1", "done"))
		p.click(leaveButton)
		p.wantVisible(leaveSheet, false)
		p.wantScreen("home")
	})

	page.atEachSize(t, "Right after a transfer began", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a.txt", 10))
		p.push(received("r1", "pulled"))
		p.click(leaveButton)
		p.wantText(leaveSheet+" p", "1 arquivo ainda não terminou. Os arquivos concluídos continuam com você.")
		p.wantScreen("transfer")
	})

	// All is lost with the zip, also the files whose content has arrived.
	page.atEachSize(t, "Zip that is not complete", "/", func(p *feedPage, wide bool) {
		folder, ids := files("fotos", 3)
		p.connectedGuest(append(folder, inState("receiving", ids)...)...)
		p.push(progress(ids[0], false, mib, mib), progress(ids[1], false, mib, mib))
		p.wantText(row("received", 1)+" [data-part=detail]", "2 de 3")
		p.click(leaveButton)
		p.wantText(leaveSheet+" p", "3 arquivos ainda não terminaram. Os arquivos concluídos continuam com você.")
	})

	page.atEachSize(t, "Running transfers", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(running...)
		p.click(leaveButton)
		p.wantText(leaveSheet+" h2", "Sair da sessão?")
		p.wantText(leaveSheet+" p", "3 arquivos ainda não terminaram. Os arquivos concluídos continuam com você.")
		p.wantAsked()
		p.wantScreen("transfer")
		p.push(received("r1", "done"), received("r2", "done"))
		p.pass(250)
		p.wantText(leaveSheet+" p", "1 arquivo ainda não terminou. Os arquivos concluídos continuam com você.")

		for _, stay := range []func(){
			func() { p.click("#stay") }, func() { p.press("\x1b") }, func() { p.click(leaveSheet + " [title=Fechar]") },
		} {
			stay()
			p.wantVisible(leaveSheet, false)
			p.wantAsked()
			if !p.is(`document.activeElement.id === "leave"`) {
				p.t.Error("the focus did not return to the button that asked")
			}
			p.click(leaveButton)
			p.wantVisible(leaveSheet, true)
		}
		p.click("#leaveNow")
		p.wantScreen("home")
		p.wantHeadingFocused()
		p.wantVisible(leaveSheet, false)
		p.wantAsked(asked{Type: "end"})
		p.push(ended("ended", nil))
		p.wantAsked(asked{Type: "clear"})
		p.attach()
		p.wantHome()
	})

	page.atEachSize(t, "The session ends below the question", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(running...)
		p.click(leaveButton)
		p.push(ended("lost", nil))
		p.wantVisible(leaveSheet, false)
		p.wantVisible(retryButton, true)
	})

	page.atEachSize(t, "Nothing running", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a.txt", 10), ownFile("o1", "b.txt", 10))
		p.click(leaveButton)
		p.wantScreen("home")
		p.wantHeadingFocused()
		p.wantVisible(leaveSheet, false)
		p.wantAsked(asked{Type: "end"})
	})

	for _, button := range []string{leaveButton, goHome} {
		page.atEachSize(t, "Session already over: "+button, "/", func(p *feedPage, wide bool) {
			p.connectedGuest(running...)
			p.push(ended("ended", nil))
			p.click(button) // The counts are those from before the end.
			p.wantScreen("home")
			p.wantAsked(asked{Type: "clear"})
		})
	}
}

// Covers that clear is sent exactly when a link was open since the last one.
func TestListsOnTheWayHome(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "After a session", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(ownFile("o1", "a.txt", 10))
		p.click(leaveButton)
		p.push(ended("ended", nil))
		p.wantAsked(asked{Type: "end"}, asked{Type: "clear"})
		p.wantVisible(hostButton+":disabled", true)
		p.attach()
		p.wantHome()

		// The next one ends before a link, so there is nothing to clear.
		p.click(hostButton)
		p.push(hostSession, codeIs("4821"), ownFile("o2", "b.txt", 10))
		p.click(leaveButton)
		p.push(ended("ended", nil))
		p.wantAsked(asked{Type: "host"}, asked{Type: "end"})
		p.wantHome()
	})

	page.atEachSize(t, "Shared photos and a wrong code", "/", func(p *feedPage, wide bool) {
		p.do(`window.counts = []; addEventListener("drop:counts", ({detail}) => counts.push(detail))`)
		p.attach(ownFile("o1", "a.jpg", 10), ownFile("o2", "b.jpg", 10), ownFile("o3", "c.jpg", 10))
		p.click(codeField)
		p.press("7305")
		p.push(event{"type": "sessionStarted", "role": "guest", "code": "7305"}, ended("joinFailed", event{"reason": "invalid"}))
		p.pass(250)
		p.wantScreen("home")
		p.wantAsked(asked{Type: "join", Code: "7305"})
		if !p.is("counts.at(-1).ToSend === 3") {
			p.t.Error("the files are not ready to send any more")
		}
	})

	page.atEachSize(t, "Cancelled while connecting", "/", func(p *feedPage, wide bool) {
		p.attach(ownFile("o1", "a.txt", 10))
		p.push(guest4821)
		p.click("#cancel")
		p.push(ended("ended", nil))
		p.wantAsked(asked{Type: "end"})
		p.wantHome()
	})

	page.atEachSize(t, "Second attempt cancelled before a link", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.push(ended("lost", nil))
		p.click(retryButton)
		p.push(guest4821)
		p.click(leaveButton)
		p.push(ended("ended", nil))
		p.wantAsked(asked{Type: "join", Code: "4821"}, asked{Type: "end"}, asked{Type: "clear"})
	})

	page.atEachSize(t, "Attached to a session with a link", "/", func(p *feedPage, wide bool) {
		replay := event{"type": "sessionStarted", "role": "guest", "code": "4821", "linked": true}
		p.attach(replay, ended("lost", nil))
		p.click(goHome)
		p.wantAsked(asked{Type: "clear"})
	})

	page.atEachSize(t, "After a reload", "/", func(p *feedPage, wide bool) {
		p.attach(savedSession("guest", "4821", 0))
		p.push(guest4821, linkState("reconnecting"))
		p.click(leaveButton)
		p.push(ended("ended", nil))
		p.wantAsked(asked{Type: "join", Code: "4821"}, asked{Type: "end"}, asked{Type: "clear"})
	})

	page.atEachSize(t, "Removal that can be undone", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(ownFile("o1", "a.txt", 10))
		p.click(ownTray + " li [data-action=remove]")
		p.wantAsked()
		p.click(leaveButton)
		p.wantAsked(asked{Type: "remove"}, asked{Type: "end"})
	})
}

// The browser asks nothing after the user has left, also before the numbers of the
// items are up to date.
func TestClosingThePageAfterLeaving(t *testing.T) {
	p := openShell(t, "/")
	asks := func() bool {
		return !p.is(`dispatchEvent(new Event("beforeunload", {cancelable: true}))`)
	}
	p.connectedGuest(offer("r1", "a.txt", 10), received("r1", "receiving"))
	if !asks() {
		t.Error("the browser does not ask during a transfer")
	}
	p.click(leaveButton)
	p.click("#leaveNow")
	p.wantScreen("home")
	if asks() {
		t.Error("the browser asks on the home screen")
	}
}

// Covers "Closing the page" for downloads that the browser takes as they come.
func TestClosingThePageDuringADownload(t *testing.T) {
	p := openShell(t, "/")
	p.connectedGuest(offer("r1", "a.txt", 10), offer("r2", "b.txt", 10))
	for _, step := range []struct {
		what  string
		event event
		asks  bool
	}{
		{"a waiting download", received("r1", "pulled"), true},
		{"a running one", received("r1", "receiving"), true},
		{"one whose last bytes the browser has not taken", progress("r1", false, 10, 10), true},
		{"a complete one", again("r1"), false},
		{"a second one", received("r1", "pulled"), true},
		{"a second one that was interrupted", because(again("r1"), "interrupted"), false},
		{"another one", received("r2", "pulled"), true},
		{"one that the browser did not begin", because(received("r2", "available"), "refused"), false},
	} {
		p.push(step.event) // The clock stands still, so the page knows it at once.
		if asks := !p.is(`dispatchEvent(new Event("beforeunload", {cancelable: true}))`); asks != step.asks {
			t.Errorf("%s: the browser asks: %v, want %v", step.what, asks, step.asks)
		}
	}

	// All content of a zip has arrived, and none of its files is finished.
	folder, ids := files("fotos", 3)
	p.push(append(folder, inState("receiving", ids)...)...)
	for _, id := range ids {
		p.push(progress(id, false, mib, mib))
	}
	if p.is(`dispatchEvent(new Event("beforeunload", {cancelable: true}))`) {
		t.Error("a zip that is not complete: the browser does not ask")
	}
}

// Covers "Tab closed by mistake", with a reload and with closing the tab.
func TestClosingThePage(t *testing.T) {
	p := openShell(t, "/")
	asked := make(chan page.DialogType, 4)
	if err := chromedp.Listen(p.Context(), func(ev any) {
		if ev, ok := ev.(*page.EventJavascriptDialogOpening); ok {
			asked <- ev.Type
		}
	}); err != nil {
		t.Fatal(err)
	}
	wantQuestion := func(how string) {
		t.Helper()
		select {
		case kind := <-asked:
			if kind != page.DialogTypeBeforeunload {
				t.Errorf("%s: a dialog of type %s", how, kind)
			}
		case <-time.After(p.Timeout):
			t.Fatalf("%s: the browser did not ask", how)
		}
		_, err := chromedp.Call(p.Context(), page.HandleJavaScriptDialog, page.HandleJavaScriptDialogParams{Accept: false})
		if err != nil {
			t.Fatal(err)
		}
	}

	p.connectedGuest(offer("r1", "a.txt", 10), received("r1", "receiving"))
	p.click(peer) // The browser asks only after the page was used.
	p.do("window.samePage = true")
	enginetest.Eval[any](t, p.Page, "void setTimeout(() => location.reload())")
	wantQuestion("reload")
	if _, err := chromedp.Call(p.Context(), page.Close, cdp.Empty{}); err != nil {
		t.Fatal(err)
	}
	wantQuestion("close")
	p.wantScreen("transfer")
	if !p.is("samePage") {
		t.Fatal("the page was loaded again")
	}

	p.push(received("r1", "done"))
	p.pass(250)
	p.Reload(t)
	p.Wait(t, started)
	if len(asked) > 0 {
		t.Error("the browser asked although nothing was running")
	}
}

func TestUpdateNeeded(t *testing.T) {
	page := openShell(t, "/")
	for _, outcome := range []string{"updateNeeded", "serverUnsupported"} {
		page.atEachSize(t, "Before a link: "+outcome, "/", func(p *feedPage, wide bool) {
			p.attach()
			p.push(guest4821)
			p.push(ended(outcome, nil))
			p.wantScreen("home")
			p.wantText(updateSheet+" h2", "Atualize para continuar")
			if got := p.text(updateSheet); !strings.Contains(got, "versões diferentes") || !strings.Contains(got, text.UpdateOther) {
				p.t.Errorf("the sheet says %q", got)
			}
			p.wantText("#updateNow", "Atualizar agora")
			p.press("\x1b")
			p.wantVisible(updateSheet, false)
		})
	}

	page.atEachSize(t, "After a link", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offerText("t1", "olá")...)
		p.push(ended("updateNeeded", nil))
		p.wantVisible(updateSheet, true)
		p.click(updateSheet + " [title=Fechar]")
		p.wantScreen("transfer")
		p.wantText(endedPanel, "Os dispositivos usam versões incompatíveis do Drop.")
		x, y := p.middle("#updateEnded")
		p.wantText("#updateEnded", "Atualizar agora")
		p.wantVisible(receivedTray+" li [data-action=copy]", true)
		loadsAgain(p.t, p.Page, func() { run(p.t, p.Page, chromedp.MouseClickXY(x, y)) })
	})

	page.atEachSize(t, "While a text is written", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.clickAdd("text", wide)
		p.insert("recado")
		p.push(ended("updateNeeded", nil))
		p.wantVisible(updateSheet, true)
		p.wantVisible(textSheet, false)
		p.press("\x1b")
		p.clickAdd("text", wide)
		p.wantDraft("recado")
	})

	page.atEachSize(t, "Other end while a text is written", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.clickAdd("text", wide)
		p.insert("recado")
		p.push(ended("ended", nil))
		p.wantDraft("recado")
		p.wantVisible("#updateEnded", false)
	})

	page.atEachSize(t, "Old page", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.push(guest4821, ended("serverUnsupported", nil))
		x, y := p.middle("#updateNow")
		loadsAgain(p.t, p.Page, func() { run(p.t, p.Page, chromedp.MouseClickXY(x, y)) })
		p.wantScreen("home")
	})
}

func TestPageOlderThanTheServer(t *testing.T) {
	page := openShell(t, "/")
	server := func(version string) event {
		return event{"type": "server", "state": "connected", "version": version, "clientVersion": 1}
	}
	newer := server("another")

	page.atEachSize(t, "Deployment during a session", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a.txt", 10), received("r1", "receiving"))
		p.push(server(build.Version), newer)
		p.click(leaveButton)
		p.click("#leaveNow")
		p.push(ended("ended", nil))
		if n := p.reloads(); n != 0 {
			p.t.Errorf("%d reloads during the session", n)
		}
		p.push(attached...)
		if n := p.reloads(); n != 1 {
			p.t.Errorf("%d reloads on the home screen, want 1", n)
		}
	})

	page.atEachSize(t, "Same build", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.push(newer, server(build.Version))
		p.click(leaveButton)
		p.push(ended("ended", nil))
		p.attach()
		if n := p.reloads(); n != 0 {
			p.t.Errorf("%d reloads", n)
		}
	})

	page.atEachSize(t, "Failure on the home screen", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.push(guest4821, newer, ended("joinFailed", event{"reason": "invalid"}))
		p.wantText(failure, "Não achamos o código 4821. Confira os números no outro dispositivo.")
		if n := p.reloads(); n != 0 {
			p.t.Errorf("%d reloads", n)
		}
		// The next return to the home screen.
		p.click(hostButton)
		p.push(hostSession, codeIs("0937"))
		p.click(leaveButton)
		p.push(ended("ended", nil))
		if n := p.reloads(); n != 1 {
			p.t.Errorf("%d reloads after the next session, want 1", n)
		}
	})

	page.atEachSize(t, "Items on the home screen", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.push(newer)
		p.click(leaveButton)
		p.push(ended("ended", nil))
		p.attach(ownFile("o1", "a.txt", 10))
		if n := p.reloads(); n != 0 {
			p.t.Errorf("%d reloads", n)
		}
	})

	page.atEachSize(t, "Countdown", "/", func(p *feedPage, wide bool) {
		p.connectedGuest()
		p.push(newer, ended("lost", nil))
		p.click(retryButton)
		p.push(guest4821, ended("joinFailed", event{"reason": "rateLimited", "retryAfter": 48}))
		p.click(goHome)
		p.attach()
		p.wantText("#codeWait", "Aguarde 48 segundos.")
		if n := p.reloads(); n != 0 {
			p.t.Errorf("%d reloads", n)
		}
	})
}

// Covers "Deployment during a session" with the real entry: the page is loaded
// again.
func TestReloadAfterADeployment(t *testing.T) {
	origin := serveApp(t, "another")
	p := enginetest.NewProfile(t).Start(t).Open(t, "about:blank")
	stubAddressService(t, p)
	run(t, p, chromedp.Navigate(origin+"/"))
	p.Wait(t, started)
	p.Wait(t, `document.querySelector("#host:enabled")`)
	enginetest.Eval[any](t, p, `document.getElementById("host").click()`)
	p.Wait(t, `document.querySelector("[data-part=code]")?.textContent`)
	loadsAgain(t, p, func() { enginetest.Eval[any](t, p, `void document.getElementById("leave").click()`) })
	p.Wait(t, `document.querySelector("#host:enabled")`)
	if !enginetest.Eval[bool](t, p, `document.getElementById("home").checkVisibility()`) {
		t.Error("the new page is not on the home screen")
	}
}
