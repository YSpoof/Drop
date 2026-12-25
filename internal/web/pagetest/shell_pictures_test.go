package pagetest

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/chromedp"

	"drop/internal/downloads"
	"drop/internal/web"
	"drop/internal/web/enginetest"
)

// pictures is where the pictures of the screens go, for a check by eye.
const pictures = "../../../.tmp/shots"

func (p *feedPage) picture(name string) {
	p.t.Helper()
	enginetest.Eval[any](p.t, p.Page, "document.fonts.ready.then(() => null)")
	p.do("")
	p.capture(name)
}

// capture also works on a page without scripts.
func (p *feedPage) capture(name string) {
	p.t.Helper()
	image, err := chromedp.Run(p.Context(), chromedp.CaptureScreenshot())
	if err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pictures, name+".png"), image, 0o644); err != nil {
		p.t.Fatal(err)
	}
}

// TestShellPictures writes a picture of each screen in both sizes and schemes.
func TestShellPictures(t *testing.T) {
	if err := os.MkdirAll(pictures, 0o755); err != nil {
		t.Fatal(err)
	}
	host := []event{hostSession, codeIs("4821")}
	guest := []event{guest4821, connectedTo("Galaxy de Ana", true)}
	screens := []struct {
		name   string
		events [][]event
		then   string // a selector to click
	}{
		{"home", nil, ""},
		{"homeMenu", nil, "[popovertarget=appMenu]"},
		{"homeUnknownCode", [][]event{{{"type": "sessionStarted", "role": "guest", "code": "7305"}}, {ended("joinFailed", event{"reason": "invalid"})}}, ""},
		{"homeUnreachable", [][]event{{guest4821}, {ended("unreachable", nil)}}, codeField},
		{"homeTooManyAttempts", [][]event{{guest4821}, {ended("joinFailed", event{"reason": "rateLimited", "retryAfter": 48})}}, ""},
		{"connecting", [][]event{{guest4821}}, ""},
		{"connectingHostAway", [][]event{{guest4821, linkWith("connecting", event{"reason": "away"})}}, ""},
		{"waitingNoCode", [][]event{{hostSession}}, ""},
		{"waiting", [][]event{host}, "#copyLink"},
		{"waitingItems", [][]event{host, {ownFile("o1", "Currículo Ana Souza.pdf", 340_000), ownFile("o2", "Aniversário da Bia.mp4", 32*gib/10)}}, ""},
		{"waitingServerLost", [][]event{host, {{"type": "server", "state": "disconnected"}}}, ""},
		{"waitingGuestFailed", [][]event{host, {linkWith("waiting", event{"reason": "unreachable"})}}, ""},
		{"connected", [][]event{guest}, ""},
		{"transfer", [][]event{guest, sampleEvents()}, ""},
		{"reconnecting", [][]event{guest, sampleEvents(), {linkState("reconnecting")}}, ""},
		{"leaveQuestion", [][]event{guest, sampleEvents()}, leaveButton},
		{"ended", [][]event{guest, sampleEvents(), {ended("ended", nil)}}, ""},
		{"endedLost", [][]event{guest, sampleEvents(), {ended("lost", nil)}}, ""},
		{"updateNeeded", [][]event{{guest4821}, {ended("updateNeeded", nil)}}, ""},
		{"cannotRun", [][]event{lacking("secureContext")}, ""},
		{"textSheet", [][]event{guest, sampleEvents()}, "Texto"},
		{"textPasteThere", [][]event{guest}, "Colar"},
		{"textTooLong", [][]event{guest}, "Longo"},
		{"messages", [][]event{guest, sampleEvents()}, "Mensagens"},
		{"notStarted", nil, "Parado"},
		{"homeItems", [][]event{{ownFile("o1", "a.jpg", 10), ownFile("o2", "b.jpg", 10), ownFile("o3", "c.jpg", 10),
			offer("r1", "a.pdf", 10), received("r1", "done"), copies("ready", "r1")}}, ""},
		{"homeDiscard", [][]event{{ownFile("o1", "a.jpg", 10), ownFile("o2", "b.jpg", 10)}}, discardToSend},
		{"settings", nil, "Folha settings"},
		{"settingsBlocked", nil, "Bloqueio"},
		{"stats", nil, "Folha stats"},
		{"statsConfirm", nil, "Zerar"},
		{"install", nil, "Folha install"},
		{"installPrompt", nil, "Oferta"},
		{"about", nil, "Folha about"},
		{"setup", nil, "Folha setup"},
		{"setupMode", nil, "Modo"},
		{"donation", nil, "Folha donation"},
		{"donationCopied", nil, "Copiada"},
		{"developer", nil, "Desenvolvedor"},
		{"transferNotices", [][]event{guest, sampleEvents()}, "Avisos"},
	}
	// What a selector cannot do, by a name in its place.
	const openText = `dispatchEvent(new CustomEvent("drop:sheet", {detail: {Name: "text", Text: %s, PasteThere: %t}}))`
	statements := map[string]string{
		"Texto":     fmt.Sprintf(openText, `"Álbum da viagem:\nhttps://fotos.example/viagem"`, false),
		"Colar":     fmt.Sprintf(openText, `""`, true),
		"Longo":     fmt.Sprintf(openText, `"Um texto que não acaba. ".repeat(1000)`, false),
		"Mensagens": `for (const detail of ["linkCopied", "codeNotCopied"]) dispatchEvent(new CustomEvent("drop:notice", {detail}))`,
		"Parado":    `delete document.documentElement.dataset.drop; document.querySelector("#notStarted").getAnimations()[0].finish()`,
	}
	const openSheet = `dispatchEvent(new CustomEvent("drop:sheet", {detail: {Name: %q, Text: "", PasteThere: false}}));`
	for _, name := range []string{"settings", "stats", "install", "about", "setup", "donation"} {
		statements["Folha "+name] = fmt.Sprintf(openSheet, name)
	}
	statements["Bloqueio"] = `Object.defineProperty(Notification, "permission", {value: "denied", configurable: true}); feed.store.save({});` + statements["Folha settings"]
	statements["Zerar"] = `feed.store.countFile(true, 1_395_864_371); feed.store.countFile(false, 88_000);` + statements["Folha stats"] +
		`await feed.drawn(); document.querySelector("#resetStats").click()`
	statements["Oferta"] = offerInstall + ";" + statements["Folha install"]
	statements["Modo"] = statements["Folha setup"] + `await feed.drawn(); document.querySelector("#setupNext").click()`
	statements["Copiada"] = statements["Folha donation"] + `await feed.drawn(); document.querySelector("#donationPix").click()`
	statements["Desenvolvedor"] = `for (let i = 0; i < 5; i++) document.querySelector("#logo").click(); feed.pass(1000); document.querySelector("#logo").blur()`
	statements["Avisos"] = `for (const detail of ["notifyOn", "notifyBlocked"]) dispatchEvent(new CustomEvent("drop:notice", {detail}))`
	page := openShellWith(t, web.Config{Downloads: []string{
		downloads.WindowsApp, downloads.LinuxApp, downloads.WindowsCLI, downloads.LinuxCLI,
	}}, "/")
	for _, scheme := range []string{"light", "dark"} {
		emulateScheme(t, page.Page, scheme)
		for _, screen := range screens {
			page.atEachSize(t, screen.name+"/"+scheme, "/", func(p *feedPage, wide bool) {
				p.do(`feed.store.save({developer: false}); feed.store.resetStats()`)
				p.do(`navigator.clipboard.writeText = async () => {}`)
				p.attach()
				for _, events := range screen.events {
					p.push(events...)
				}
				p.pass(1000) // the counts and the joined messages
				if statement, ok := statements[screen.then]; ok {
					p.do(statement)
				} else if screen.then != "" {
					p.click(screen.then)
				}
				p.picture(fmt.Sprintf("%s-%s-%d", screen.name, scheme, map[bool]int{false: 380, true: 1280}[wide]))
			})
		}
	}
}
