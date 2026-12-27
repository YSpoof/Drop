package pagetest

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"drop/internal/downloads"
	"drop/internal/web"
)

// screen is a screen or a sheet in one of its states, for the tests that look at
// all of them.
type screen struct {
	name   string
	shows  string    // a selector for what is visible only there
	events [][]event // what the feed says after the state on attaching
	then   string    // a selector to click, or a statement for what a click cannot do
}

func (s screen) isStatement() bool { return strings.HasSuffix(s.then, ";") }

// isMessage tells whether a message makes the screen, which leaves by itself.
func (s screen) isMessage() bool { return strings.Contains(s.shows, "[data-kind") }

// pictureWidths are the widths of its pictures. The longest sentences of a row are
// also looked at on the smallest phone.
func (s screen) pictureWidths() []int64 {
	if s.name == "transferInterrupted" || s.name == "transferInterruptedFolder" {
		return append([]int64{320}, widths...)
	}
	return widths
}

// exists tells whether a window of this width has the screen.
func (s screen) exists(width int64) bool { return s.name != "transferAddMenu" || width < 900 }

// openScreens opens a page that can show each of them, with every program for
// the sheet of the installation.
func openScreens(t *testing.T) *feedPage {
	t.Helper()
	return openShellWith(t, web.Config{Downloads: []string{
		downloads.WindowsApp, downloads.LinuxApp, downloads.WindowsCLI, downloads.LinuxCLI,
	}}, "/")
}

// show loads the page again and brings it to the screen.
func (p *feedPage) show(s screen) {
	p.t.Helper()
	p.visit("/")
	p.Wait(p.t, started)
	p.do(`feed.store.save({developer: false}); feed.store.resetStats(); navigator.clipboard.writeText = async () => {}`)
	p.attach()
	for _, events := range s.events {
		p.push(events...)
	}
	p.pass(1000) // the counts and the joined messages
	p.pass(7000) // which leave again
	switch {
	case s.isStatement():
		p.do(s.then)
	case s.then != "":
		p.click(s.then)
	}
	p.wantShown(s)
}

// wantShown ends the test when the screen is not there: what stands in its place
// would be looked at instead.
func (p *feedPage) wantShown(s screen) {
	p.t.Helper()
	if !p.is(fmt.Sprintf(`!!document.querySelector(%q)?.checkVisibility({visibilityProperty: true})`, s.shows)) {
		p.t.Fatalf("the screen %s is not shown: %s is not visible", s.name, s.shows)
	}
}

// sessionOver is how the engine ends the transfers of sampleEvents before a
// session ends: what was wanted has failed, and what was sent is an offer again.
func sessionOver() []event {
	var events []event
	for i := 97; i < 240; i++ {
		events = append(events, because(received(fmt.Sprintf("p%d", i), "failed"), "sessionEnded"))
	}
	return append(events, ownState("o2", "offered"), ownState("o3", "offered"))
}

// allScreens returns every screen and sheet of the web app but the page without
// scripts.
func allScreens() []screen {
	const (
		openText    = `dispatchEvent(new CustomEvent("drop:sheet", {detail: {Name: "text", Text: %s, PasteThere: %t}}));`
		openSheet   = `dispatchEvent(new CustomEvent("drop:sheet", {detail: {Name: %q, Text: "", PasteThere: false}}));`
		inBrowser   = `dispatchEvent(new CustomEvent("drop:browser", {detail: {Missing: [], DefaultName: "iPhone", InstallWay: %q, Installed: false, Phone: true, CanNotify: true}}));`
		refusePull  = `feed.push([{type: "commandFailed", command: "pull", reason: %q}]);`
		showNotices = `for (const detail of %s) dispatchEvent(new CustomEvent("drop:notice", {detail}));`
	)
	host := []event{hostSession, codeIs("4821")}
	guest := []event{guest4821, connectedTo("Galaxy de Ana", true)}
	transfer := [][]event{guest, sampleEvents()}
	then := func(events ...event) [][]event { return append(slices.Clone(transfer), events) }
	over := func(outcome string) [][]event { return then(append(sessionOver(), ended(outcome, nil))...) }
	longText := "Lista de compras:\n" + strings.Repeat("Leite, pão e café\n", 12) + "https://receitas.example/bolo"
	sheet := func(name string) string { return fmt.Sprintf(openSheet, name) }
	return []screen{
		{"home", "#home", nil, ""},
		{"homeMenu", "#appMenu:popover-open", nil, "[popovertarget=appMenu]"},
		{"homeUnknownCode", "#codeError:not(:empty)", [][]event{{{"type": "sessionStarted", "role": "guest", "code": "7305"}}, {ended("joinFailed", event{"reason": "invalid"})}}, ""},
		{"homeUnreachable", "#codeError:not(:empty)", [][]event{{guest4821}, {ended("unreachable", nil)}}, codeField},
		{"homeTooManyAttempts", "#codeWait:not(:empty)", [][]event{{guest4821}, {ended("joinFailed", event{"reason": "rateLimited", "retryAfter": 48})}}, ""},
		{"homeItems", toSendLine, [][]event{{ownFile("o1", "a.jpg", 10), ownFile("o2", "b.jpg", 10), ownFile("o3", "c.jpg", 10)}}, ""},
		{"homeDiscard", discardToSend + ".bg-error-soft", [][]event{{ownFile("o1", "a.jpg", 10), ownFile("o2", "b.jpg", 10)}}, discardToSend},
		{"homeItemsMessage", "#toasts [data-kind]", [][]event{{ownFile("o1", "a.jpg", 10)}}, fmt.Sprintf(showNotices, `["textNotSent"]`)},
		{"connecting", "#joining", [][]event{{guest4821}}, ""},
		{"connectingHostAway", "#joining", [][]event{{guest4821, linkWith("connecting", event{"reason": "away"})}}, ""},
		{"waitingNoCode", "[data-part=noCode]", [][]event{{hostSession}}, ""},
		{"waiting", "#waiting [data-part=code]", [][]event{host}, "#copyLink"},
		{"waitingItems", "#ownTray li", [][]event{host, {ownFile("o1", "Currículo Ana Souza.pdf", 340_000), ownFile("o2", "Aniversário da Bia.mp4", 32*gib/10)}}, ""},
		{"waitingServerLost", "[data-part=serverLost]", [][]event{host, {{"type": "server", "state": "disconnected"}}}, ""},
		{"waitingGuestFailed", "[data-part=guestFailure]", [][]event{host, {linkWith("waiting", event{"reason": "unreachable"})}}, ""},
		{"connected", "#ownTray[data-open] [data-part=empty]", [][]event{guest}, ""},
		{"connectedNothingReceived", "#receivedTray[data-open] [data-part=empty]", [][]event{guest}, `document.querySelector("#receivedTab").click();`},
		{"transfer", "#receivedTray[data-open] li", transfer, ""},
		{"transferSent", "#ownTray[data-open] li", transfer, `document.querySelector("#ownTab").click();`},
		{"transferFolder", "#receivedTray [data-part=crumbs]", transfer, receivedTray + " [data-action=open]"},
		{"transferLongText", "#receivedTray [data-part=expand]", [][]event{guest, offerText("t1", longText)}, ""},
		{"transferAddMenu", "#addMenu:popover-open", transfer, `if (innerWidth < 900) document.querySelector("#addMenu").showPopover();`},
		{"transferMemoryLimit", "[data-part=memoryLimit]", [][]event{guest, {browserInfo(512 * mib), offer("r1", "b.pdf", 10)}}, ""},
		{"transferTooLarge", "#toasts [data-kind=error]", [][]event{guest, {browserInfo(512 * mib), offer("r1", "Aniversário da Bia.mp4", 600*mib)}}, fmt.Sprintf(refusePull, "fileLimit")},
		{"transferTooLargeZip", "#toasts [data-kind=error]", [][]event{guest, {browserInfo(512 * mib), offer("r1", "Fotos Viagem/1.jpg", 300*mib), offer("r2", "Fotos Viagem/2.jpg", 300*mib)}}, fmt.Sprintf(refusePull, "zipLimit")},
		{"transferDone", receivedTray + " [data-action=downloadAgain]", [][]event{guest, {offer("r1", "Planilha de gastos.xlsx", 88_000), again("r1"), offer("p1", "Fotos Viagem/1.jpg", 4*mib), again("p1")}}, ""},
		{"transferInterruptedFolder", receivedTray + " [data-part=note]", [][]event{guest, interruptedFolder()}, ""},
		{"transferInterrupted", receivedTray + " [data-part=note]", [][]event{guest, interruptedEvents()}, ""},
		{"endedInterrupted", receivedTray + " [data-part=note]", [][]event{guest, interruptedEvents(), {ended("ended", nil)}}, ""},
		{"reconnecting", "#reconnecting", then(linkState("reconnecting")), ""},
		{"leaveQuestion", "#leaveSheet:modal", transfer, leaveButton},
		{"ended", "#ended[data-over=true] #goHome", over("ended"), ""},
		{"endedLost", "#ended[data-over=true] #retry", over("lost"), ""},
		{"updateNeeded", "#updateSheet:modal", [][]event{{guest4821}, {ended("updateNeeded", nil)}}, ""},
		{"endedUpdate", "#ended[data-over=true] #updateEnded", over("updateNeeded"), `document.querySelector("#updateSheet").close();`},
		{"textSheet", "#textSheet:modal", transfer, fmt.Sprintf(openText, `"Álbum da viagem:\nhttps://fotos.example/viagem"`, false)},
		{"textPasteThere", "#textSheet:modal #pasteThere:not(:empty)", [][]event{guest}, fmt.Sprintf(openText, `""`, true)},
		{"textTooLong", "#textSheet:modal #tooLong:not(:empty)", [][]event{guest}, fmt.Sprintf(openText, `"Um texto que não acaba. ".repeat(1000)`, false)},
		{"messages", "#toasts [data-kind=error]", transfer, fmt.Sprintf(showNotices, `["linkCopied", "codeNotCopied"]`)},
		{"transferNotices", "#toasts [data-kind]", transfer, fmt.Sprintf(showNotices, `["notifyOn", "notifyBlocked"]`)},
		{"settings", "#settingsSheet:modal", nil, sheet("settings")},
		{"settingsBlocked", "#settingsSheet:modal #notifyBlocked", nil, blockNotifications + ";" + sheet("settings")},
		{"stats", "#statsSheet:modal", nil, sheet("stats")},
		{"statsConfirm", "#statsSheet:modal #resetStats.bg-error-soft", nil, `feed.store.countFiles(true, 1_395_864_371); feed.store.countFiles(false, 88_000);` + sheet("stats") +
			`await feed.drawn(); document.querySelector("#resetStats").click();`},
		{"install", "#installSheet:modal", nil, sheet("install")},
		{"installPrompt", "#installSheet:modal #installNow", nil, offerInstall + ";" + sheet("install")},
		{"installIos", "#installSheet:modal #installIos", nil, fmt.Sprintf(inBrowser, "ios") + sheet("install")},
		{"installMenu", "#installSheet:modal #installMenu", nil, fmt.Sprintf(inBrowser, "menu") + sheet("install")},
		{"about", "#aboutSheet:modal", nil, sheet("about")},
		{"setup", "#setupSheet:modal #setupStep1", nil, sheet("setup")},
		{"setupMode", "#setupSheet:modal #setupStep2", nil, sheet("setup") + `await feed.drawn(); document.querySelector("#setupNext").click();`},
		{"donation", "#donationSheet:modal", nil, sheet("donation")},
		{"donationCopied", "#donationSheet:modal [data-kind]", nil, sheet("donation") + `await feed.drawn(); document.querySelector("#donationPix").click();`},
		{"developer", "[data-part=developer]", nil, `for (let i = 0; i < 5; i++) document.querySelector("#logo").click(); feed.pass(1000); document.querySelector("#logo").blur();`},
		{"cannotRun", "#cannotRun", [][]event{lacking("secureContext")}, ""},
		{"notStarted", "#notStarted", nil, `delete document.documentElement.dataset.drop; document.querySelector("#notStarted").getAnimations()[0].finish();`},
	}
}
