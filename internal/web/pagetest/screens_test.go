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
	events [][]event // what the feed says after the state on attaching
	then   string    // a selector to click, or a statement for what a click cannot do
}

func (s screen) isStatement() bool { return strings.HasSuffix(s.then, ";") }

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
}

// allScreens returns every screen and sheet of the web app but the page without
// scripts.
func allScreens() []screen {
	const (
		openText    = `dispatchEvent(new CustomEvent("drop:sheet", {detail: {Name: "text", Text: %s, PasteThere: %t}}));`
		openSheet   = `dispatchEvent(new CustomEvent("drop:sheet", {detail: {Name: %q, Text: "", PasteThere: false}}));`
		inBrowser   = `dispatchEvent(new CustomEvent("drop:browser", {detail: {Missing: [], DefaultName: "iPhone", InstallWay: %q, Installed: false, Phone: true, CanNotify: true}}));`
		showNotices = `for (const detail of %s) dispatchEvent(new CustomEvent("drop:notice", {detail}));`
	)
	host := []event{hostSession, codeIs("4821")}
	guest := []event{guest4821, connectedTo("Galaxy de Ana", true)}
	transfer := [][]event{guest, sampleEvents()}
	then := func(events ...event) [][]event { return append(slices.Clone(transfer), events) }
	sheet := func(name string) string { return fmt.Sprintf(openSheet, name) }
	unsaved := []event{offer("r1", "a.pdf", 10), received("r1", "done"), copies("ready", "r1")}
	byTap := []event{{"type": "reset"}, {"type": "browserInfo", "storage": "memory", "fileLimit": 512 * mib, "saveByTap": true, "missing": []string{}},
		{"type": "settings", "autoDownload": false, "name": ""}, {"type": "resetEnd"}}
	return []screen{
		{"home", nil, ""},
		{"homeMenu", nil, "[popovertarget=appMenu]"},
		{"homeUnknownCode", [][]event{{{"type": "sessionStarted", "role": "guest", "code": "7305"}}, {ended("joinFailed", event{"reason": "invalid"})}}, ""},
		{"homeUnreachable", [][]event{{guest4821}, {ended("unreachable", nil)}}, codeField},
		{"homeTooManyAttempts", [][]event{{guest4821}, {ended("joinFailed", event{"reason": "rateLimited", "retryAfter": 48})}}, ""},
		{"homeItems", [][]event{{ownFile("o1", "a.jpg", 10), ownFile("o2", "b.jpg", 10), ownFile("o3", "c.jpg", 10)}, unsaved}, ""},
		{"homeDiscard", [][]event{{ownFile("o1", "a.jpg", 10), ownFile("o2", "b.jpg", 10)}}, discardToSend},
		{"homeItemsMessage", [][]event{{ownFile("o1", "a.jpg", 10)}, unsaved}, fmt.Sprintf(showNotices, `["textNotSent"]`)},
		{"connecting", [][]event{{guest4821}}, ""},
		{"connectingHostAway", [][]event{{guest4821, linkWith("connecting", event{"reason": "away"})}}, ""},
		{"waitingNoCode", [][]event{{hostSession}}, ""},
		{"waiting", [][]event{host}, "#copyLink"},
		{"waitingItems", [][]event{host, {ownFile("o1", "Currículo Ana Souza.pdf", 340_000), ownFile("o2", "Aniversário da Bia.mp4", 32*gib/10)}}, ""},
		{"waitingServerLost", [][]event{host, {{"type": "server", "state": "disconnected"}}}, ""},
		{"waitingGuestFailed", [][]event{host, {linkWith("waiting", event{"reason": "unreachable"})}}, ""},
		{"connected", [][]event{guest}, ""},
		{"connectedNothingReceived", [][]event{guest}, `document.querySelector("#receivedTab").click();`},
		{"transfer", transfer, ""},
		{"transferSent", transfer, `document.querySelector("#ownTab").click();`},
		{"transferFolder", transfer, receivedTray + " [data-action=open]"},
		{"transferAddMenu", transfer, `if (innerWidth < 900) document.querySelector("#addMenu").showPopover();`},
		{"transferSaveByTap", [][]event{byTap, guest, unsaved, {offer("r2", "b.pdf", 10)}}, ""},
		{"reconnecting", then(linkState("reconnecting")), ""},
		{"leaveQuestion", transfer, leaveButton},
		{"ended", then(ended("ended", nil)), ""},
		{"endedLost", then(ended("lost", nil)), ""},
		{"updateNeeded", [][]event{{guest4821}, {ended("updateNeeded", nil)}}, ""},
		{"endedUpdate", then(ended("updateNeeded", nil)), `document.querySelector("#updateSheet").close();`},
		{"textSheet", transfer, fmt.Sprintf(openText, `"Álbum da viagem:\nhttps://fotos.example/viagem"`, false)},
		{"textPasteThere", [][]event{guest}, fmt.Sprintf(openText, `""`, true)},
		{"textTooLong", [][]event{guest}, fmt.Sprintf(openText, `"Um texto que não acaba. ".repeat(1000)`, false)},
		{"messages", transfer, fmt.Sprintf(showNotices, `["linkCopied", "codeNotCopied"]`)},
		{"transferNotices", transfer, fmt.Sprintf(showNotices, `["notifyOn", "notifyBlocked"]`)},
		{"settings", nil, sheet("settings")},
		{"settingsBlocked", nil, blockNotifications + ";" + sheet("settings")},
		{"stats", nil, sheet("stats")},
		{"statsConfirm", nil, `feed.store.countFile(true, 1_395_864_371); feed.store.countFile(false, 88_000);` + sheet("stats") +
			`await feed.drawn(); document.querySelector("#resetStats").click();`},
		{"install", nil, sheet("install")},
		{"installPrompt", nil, offerInstall + ";" + sheet("install")},
		{"installIos", nil, fmt.Sprintf(inBrowser, "ios") + sheet("install")},
		{"installMenu", nil, fmt.Sprintf(inBrowser, "menu") + sheet("install")},
		{"about", nil, sheet("about")},
		{"setup", nil, sheet("setup")},
		{"setupMode", nil, sheet("setup") + `await feed.drawn(); document.querySelector("#setupNext").click();`},
		{"donation", nil, sheet("donation")},
		{"donationCopied", nil, sheet("donation") + `await feed.drawn(); document.querySelector("#donationPix").click();`},
		{"developer", nil, `for (let i = 0; i < 5; i++) document.querySelector("#logo").click(); feed.pass(1000); document.querySelector("#logo").blur();`},
		{"cannotRun", [][]event{lacking("secureContext")}, ""},
		{"notStarted", nil, `delete document.documentElement.dataset.drop; document.querySelector("#notStarted").getAnimations()[0].finish();`},
	}
}
