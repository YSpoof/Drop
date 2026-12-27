package pagetest

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/browser"

	"drop/internal/build"
	"drop/internal/text"
	"drop/internal/web/enginetest"
)

const (
	settingsSheet = "#settingsSheet"
	nameInput     = "#deviceName"
	autoToggle    = "#autoDownload"
	notifyToggle  = "#notifyEnd"
	saveSettings  = "#saveSettings"
	statsSheet    = "#statsSheet"
	aboutSheet    = "#aboutSheet"
	installSheet  = "#installSheet"
	settingsSaved = "success: Configurações salvas"
	notifyRefused = "error: " + text.NotifyBlocked
)

// openMenu opens the sheet of the n-th entry of the menu, from 1.
func (p *feedPage) openMenu(sheet string) {
	p.t.Helper()
	entry := map[string]int{settingsSheet: 1, statsSheet: 2, installSheet: 3, aboutSheet: 4}[sheet]
	p.click("[popovertarget=appMenu]")
	p.click(fmt.Sprintf("#appMenu button:nth-child(%d)", entry))
	p.wantVisible(sheet, true)
}

func (p *feedPage) wantChecked(selector string, want bool) {
	p.t.Helper()
	if got := p.is(fmt.Sprintf("document.querySelector(%q).checked", selector)); got != want {
		p.t.Errorf("%s is on: %v, want %v", selector, got, want)
	}
}

func (p *feedPage) wantValue(selector, want string) {
	p.t.Helper()
	if got := enginetest.Eval[string](p.t, p.Page, fmt.Sprintf("document.querySelector(%q).value", selector)); got != want {
		p.t.Errorf("%s holds %q, want %q", selector, got, want)
	}
}

// toggle clicks the row of a switch, which is larger than the switch.
func (p *feedPage) toggle(selector string) {
	p.t.Helper()
	p.click("label:has(" + selector + ")")
}

func storedSettings(name string, auto bool) event {
	return event{"type": "settings", "autoDownload": auto, "name": name}
}

func TestSettings(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Automatic download during a session", "/", func(p *feedPage, wide bool) {
		p.connectedGuest(offer("r1", "a.txt", 10))
		p.openMenu(settingsSheet)
		p.wantText(settingsSheet+" h2", "Configurações")
		p.wantChecked(autoToggle, false)
		p.toggle(autoToggle)
		p.wantAsked()
		p.click(saveSettings)
		p.wantVisible(settingsSheet, false)
		p.wantAsked(asked{Type: "setAutoDownload", On: true})
		p.wantToasts(settingsSaved)
		if !p.is(`document.activeElement.getAttribute("popovertarget") === "appMenu"`) {
			p.t.Error("the focus did not return to the button of the menu")
		}
		// The sheet shows what the feed says.
		p.openMenu(settingsSheet)
		p.wantChecked(autoToggle, false)
		p.press("\x1b")
		p.push(storedSettings("", true))
		p.openMenu(settingsSheet)
		p.wantChecked(autoToggle, true)
	})

	page.atEachSize(t, "Empty name", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.push(storedSettings("Ana", false))
		p.openMenu(settingsSheet)
		value := `document.querySelector("#deviceName").value`
		if got := enginetest.Eval[string](p.t, p.Page, value); got != "Ana" {
			p.t.Errorf("the field holds %q", got)
		}
		p.do(`document.querySelector("#deviceName").select()`)
		p.press("\b")
		p.insert("  ")
		p.press("\r")
		p.wantAsked(asked{Type: "setName"})
		p.push(storedSettings("", false))
		p.openMenu(settingsSheet)
		if got := enginetest.Eval[string](p.t, p.Page, value+` + "|" + document.querySelector("#deviceName").placeholder`); got != "|Celular Android" {
			p.t.Errorf("the field shows %q", got)
		}
	})

	page.atEachSize(t, "Longest name", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.openMenu(settingsSheet)
		p.click(nameInput)
		p.press(strings.Repeat("a", 45))
		p.click(saveSettings)
		p.wantAsked(asked{Type: "setName", Name: strings.Repeat("a", 40)})
	})

	// The menu works before the feed has told the stored values.
	page.atEachSize(t, "Opened before the values are known", "/", func(p *feedPage, wide bool) {
		p.openMenu(settingsSheet)
		p.attach(storedSettings("Ana", true))
		p.wantValue(nameInput, "Ana")
		p.wantChecked(autoToggle, true)
		p.click(saveSettings)
		p.wantAsked()
	})

	page.atEachSize(t, "Values that change below the fingers", "/", func(p *feedPage, wide bool) {
		p.openMenu(settingsSheet)
		p.click(nameInput)
		p.insert("Bia")
		p.attach(storedSettings("Ana", true))
		p.wantValue(nameInput, "Bia")
		p.wantChecked(autoToggle, true)
		p.toggle(autoToggle)
		p.push(storedSettings("Caio", true))
		p.wantValue(nameInput, "Bia")
		p.wantChecked(autoToggle, false)
		p.click(saveSettings)
		p.wantAsked(asked{Type: "setName", Name: "Bia"}, asked{Type: "setAutoDownload"})
	})

	// The first event brings the value of the user, and the second one the old value.
	page.atEachSize(t, "Touched fields keep their values", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.openMenu(settingsSheet)
		p.click(nameInput)
		p.insert("Bia")
		p.toggle(autoToggle)
		p.push(storedSettings("Bia", true))
		p.push(storedSettings("", false))
		p.wantValue(nameInput, "Bia")
		p.wantChecked(autoToggle, true)
		p.click(saveSettings)
		p.wantAsked(asked{Type: "setName", Name: "Bia"}, asked{Type: "setAutoDownload", On: true})

		// Also a switch that the user turned on and off again.
		p.openMenu(settingsSheet)
		p.toggle(autoToggle)
		p.toggle(autoToggle)
		p.push(storedSettings("", true))
		p.wantChecked(autoToggle, false)
		// The next time the sheet follows the stored values again.
		p.press("\x1b")
		p.openMenu(settingsSheet)
		p.wantChecked(autoToggle, true)
		p.push(storedSettings("Caio", false))
		p.wantValue(nameInput, "Caio")
		p.wantChecked(autoToggle, false)
	})

	page.atEachSize(t, "Closed without saving", "/", func(p *feedPage, wide bool) {
		p.attach()
		for _, closing := range []func(){func() { p.press("\x1b") }, func() { p.click(settingsSheet + " [title=Fechar]") }} {
			p.openMenu(settingsSheet)
			p.click(nameInput)
			p.insert("Ana")
			p.toggle(autoToggle)
			closing()
			p.wantVisible(settingsSheet, false)
		}
		p.wantAsked()
		p.openMenu(settingsSheet)
		p.wantChecked(autoToggle, false)
		if !p.is(`document.querySelector("#deviceName").value === ""`) {
			p.t.Error("the sheet kept the name")
		}
	})
}

// askingBrowser lets the page think that the user has not decided about
// notifications. asked holds whether each question came within a click.
func (p *feedPage) askingBrowser(answer string) {
	p.t.Helper()
	p.do(fmt.Sprintf(`
		window.permission = "default";
		window.asked = [];
		let inClick = false;
		for (const type of ["click", "submit"]) {
			addEventListener(type, () => { inClick = true; }, {capture: true});
			addEventListener(type, () => { inClick = false; });
		}
		Object.defineProperty(Notification, "permission", {get: () => permission, configurable: true});
		Notification.requestPermission = async () => {
			asked.push(inClick && navigator.userActivation.isActive);
			permission = %q;
			return permission;
		};`, answer))
	p.do(`feed.store.save({})`) // It shows the permission.
}

func (p *feedPage) wantQuestions(want ...bool) {
	p.t.Helper()
	if got := enginetest.Eval[[]bool](p.t, p.Page, "asked"); !slices.Equal(got, want) {
		p.t.Errorf("questions within a click: %v, want %v", got, want)
	}
}

func (p *feedPage) wantNotify(want bool) {
	p.t.Helper()
	if got := p.is("feed.store.values().notify"); got != want {
		p.t.Errorf("notifications are on: %v, want %v", got, want)
	}
}

const (
	offerOfNotice = "info: Quer um aviso quando as transferências terminarem?"
	turnOnNotice  = "#toasts [data-kind]:last-child button"
)

func TestNotificationPermission(t *testing.T) {
	page := openShell(t, "/")
	start := []event{offer("r1", "a.txt", 10), received("r1", "receiving")}

	page.atEachSize(t, "First transfer", "/", func(p *feedPage, wide bool) {
		p.do(`feed.store.save({notify: false, notifyOffered: false})`)
		p.askingBrowser("granted")
		p.connectedGuest(offer("r1", "a.txt", 10), received("r1", "pulled"))
		p.wantToasts()
		p.push(received("r1", "receiving"))
		p.wantToasts(offerOfNotice)
		p.wantQuestions()
		p.wantText(turnOnNotice, "Ativar")
		p.click(turnOnNotice)
		p.wantQuestions(true)
		p.wantNotify(true)
		p.wantToasts("success: O Drop avisa quando as transferências terminarem.")
		p.openMenu(settingsSheet)
		p.wantChecked(notifyToggle, true)
	})

	page.atEachSize(t, "Offered once", "/", func(p *feedPage, wide bool) {
		p.do(`feed.store.save({notify: false, notifyOffered: false})`)
		p.askingBrowser("granted")
		p.connectedGuest(start...)
		p.wantToasts(offerOfNotice)
		p.visit("/?stored")
		p.Wait(p.t, started)
		p.askingBrowser("granted")
		p.connectedGuest(start...)
		p.wantToasts()
	})

	page.atEachSize(t, "Hosting needs no permission", "/", func(p *feedPage, wide bool) {
		p.do(`feed.store.save({notifyOffered: false})`)
		p.askingBrowser("granted")
		p.attach()
		p.click(hostButton)
		p.push(hostSession, codeIs("4821"))
		p.wantText("[data-part=code]", "4821")
		p.wantQuestions()
		p.wantToasts()
	})

	for _, setting := range []browser.PermissionSetting{browser.PermissionSettingGranted, browser.PermissionSettingDenied} {
		page.permit("notifications", setting)
		page.atEachSize(t, "Already decided: "+setting.String(), "/", func(p *feedPage, wide bool) {
			p.do(`feed.store.save({notify: false, notifyOffered: false})`)
			p.connectedGuest(start...)
			p.wantToasts()
			p.wantNotify(false)
			p.openMenu(settingsSheet)
			p.wantVisible("#notifyBlocked", setting == browser.PermissionSettingDenied)
			p.toggle(notifyToggle)
			p.click(saveSettings)
			if setting == browser.PermissionSettingDenied {
				p.wantToasts(notifyRefused, settingsSaved)
				p.wantNotify(false)
			} else {
				p.wantToasts(settingsSaved)
				p.wantNotify(true)
			}
		})
	}

	page.atEachSize(t, "Refused", "/", func(p *feedPage, wide bool) {
		p.do(`feed.store.save({notify: false})`)
		p.askingBrowser("denied")
		p.attach()
		p.openMenu(settingsSheet)
		p.wantVisible("#notifyBlocked", false)
		p.toggle(notifyToggle)
		p.wantQuestions()
		p.click(saveSettings)
		p.wantQuestions(true)
		p.wantToasts(settingsSaved, notifyRefused)
		p.wantNotify(false)
		p.openMenu(settingsSheet)
		p.wantChecked(notifyToggle, false)
		p.wantVisible("#notifyBlocked", true)
	})

	// A question that the user closes blocks nothing.
	page.atEachSize(t, "Not answered", "/", func(p *feedPage, wide bool) {
		p.do(`feed.store.save({notify: false})`)
		p.askingBrowser("default")
		p.attach()
		p.openMenu(settingsSheet)
		p.toggle(notifyToggle)
		p.click(saveSettings)
		p.wantQuestions(true)
		p.wantToasts(settingsSaved)
		p.wantNotify(false)
	})
}

func TestStatistics(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Reload during a session", "/", func(p *feedPage, wide bool) {
		p.do(`feed.store.resetStats()`)
		three := []event{offer("r1", "a", 1024), offer("r2", "b", 1024), offer("r3", "c", 1024)}
		p.connectedGuest(three...)
		for _, id := range []string{"r1", "r2", "r3"} {
			p.push(received(id, "pulled"), received(id, "receiving"), received(id, "done"))
		}
		p.push(offerText("t1", "olá")...)
		p.push(ownFile("o1", "d", 5), ownState("o1", "sending"), because(ownState("o1", "failed"), "read"))
		p.visit("/")
		p.Wait(p.t, started)
		p.connectedGuest(three...)
		for _, id := range []string{"r1", "r2", "r3"} {
			p.push(received(id, "done")) // The engine finds the content.
		}
		p.openMenu(statsSheet)
		p.wantText("#receivedFiles", "3 arquivos")
		p.wantText("#receivedSize", "3,0 KB")
		p.wantText("#sentFiles", "Nenhum arquivo")
		p.push(ownFile("o2", "e", 5), ownState("o2", "sending"), ownState("o2", "delivered"))
		p.wantText("#sentFiles", "1 arquivo")
		p.wantText("#sentSize", "5 B")
	})

	page.atEachSize(t, "Reset", "/", func(p *feedPage, wide bool) {
		const reset = "#resetStats"
		p.do(`feed.store.resetStats(); feed.store.countFiles(true, 5)`)
		p.attach()
		p.openMenu(statsSheet)
		p.wantText(reset, "Zerar estatísticas")
		p.click(reset)
		p.wantText(reset, "Zerar mesmo?")
		p.press("\x1b")
		p.wantVisible(statsSheet, false)
		p.openMenu(statsSheet)
		p.wantText(reset, "Zerar estatísticas")
		p.wantText("#sentFiles", "1 arquivo")
		p.do(listenAsReader)
		p.confirm(reset)
		p.wantText("#sentFiles", "Nenhum arquivo")
		p.wantText("#sentSize", "0 B")
		p.wantToasts("success: Estatísticas zeradas")
		p.wantSaid("Zerar mesmo?", "Estatísticas zeradas")
	})
}

func TestAbout(t *testing.T) {
	page := openShell(t, "/")
	page.atEachSize(t, "Version", "/", func(p *feedPage, wide bool) {
		p.do(`window.copied = []; navigator.clipboard.writeText = async (text) => { copied.push(text); }`)
		p.attach()
		p.openMenu(aboutSheet)
		p.wantText(aboutSheet+" h2", "Sobre o Drop")
		p.wantText("#version", build.Version)
		got := p.text(aboutSheet)
		for _, want := range []string{"direto de um dispositivo para o outro", "Nada fica guardado", text.PixKey, text.ContactAddress} {
			if !strings.Contains(got, want) {
				p.t.Errorf("the sheet does not say %q", want)
			}
		}
		p.do(listenAsReader)
		p.click("#aboutPix")
		p.wantSaid("Chave PIX copiada")
		p.middle(aboutSheet + " [data-kind]") // Nothing covers the message.
		if got := enginetest.Eval[string](p.t, p.Page, "copied.join()"); got != text.PixKey {
			p.t.Errorf("the clipboard got %q", got)
		}
		p.do(`navigator.clipboard.writeText = async () => { throw new DOMException("refused", "NotAllowedError"); }`)
		p.click("#aboutPix")
		p.wantSaid("Não foi possível copiar a chave PIX. Selecione a chave e copie.")
	})
}
