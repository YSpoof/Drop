package pagetest

import (
	"fmt"
	"strings"
	"testing"

	"drop/internal/text"
)

func TestHomeScreen(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Create a code", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.wantText(hostButton, "Gerar um código")
		p.wantText("#home h2", "Possuo um código")
		p.wantScreen("home")
		p.click(hostButton)
		p.wantAsked(asked{Type: "host"})
		p.push(hostSession)
		p.wantScreen("waiting")
		p.wantHeadingFocused()
		p.wantText("[data-part=noCode]", text.RequestingCode)
		p.wantVisible("[data-part=code]", false)
		p.push(codeIs("0937"))
		p.wantText("[data-part=code]", "0937")
		p.wantVisible("[data-part=noCode]", false)
	})

	page.atEachSize(t, "Menu", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.click("[popovertarget=appMenu]")
		p.wantText("#appMenu", "Configurações Estatísticas Instalar o Drop Sobre e doações")
		if !p.is(`(() => {
			const {left, right, bottom} = document.getElementById("appMenu").getBoundingClientRect();
			return left >= 0 && right <= innerWidth && bottom <= innerHeight;
		})()`) {
			t.Error("the menu does not fit into the window")
		}
		p.press("\x1b")
		p.wantVisible("#appMenu", false)
		if !p.is(`document.activeElement.getAttribute("popovertarget") === "appMenu"`) {
			t.Error("the focus did not return to the button of the menu")
		}
	})
}

func TestCodeEntry(t *testing.T) {
	page := openShell(t, "/")
	entry := func(scenario string, run func(p *feedPage)) {
		page.atEachSize(t, scenario, "/", func(p *feedPage, wide bool) {
			p.attach()
			p.click(codeField)
			run(p)
		})
	}

	entry("Typing", func(p *feedPage) {
		p.press("482")
		p.wantField("482")
		p.wantAsked()
		p.press("1")
		p.wantField("4821")
		p.wantAsked(asked{Type: "join", Code: "4821"})
	})
	entry("Pasted link", func(p *feedPage) {
		p.insert("https://drop.example/?c=4821")
		p.wantField("4821")
		p.wantAsked(asked{Type: "join", Code: "4821"})
	})
	entry("Pasted code with spaces", func(p *feedPage) {
		p.insert(" 09 37 ")
		p.wantField("0937")
		p.wantAsked(asked{Type: "join", Code: "0937"})
	})
	entry("Other characters", func(p *feedPage) {
		p.press("4a8")
		p.wantField("48")
		p.insert("https://drop.example/2026")
		p.wantField("48")
		p.wantAsked()
		if !p.is(`document.getElementById("code").inputMode === "numeric" && document.getElementById("code").autocomplete === "one-time-code"`) {
			p.t.Error("the field opens no number keyboard or takes no one-time code")
		}
	})
}

func TestNumberPad(t *testing.T) {
	page := openShell(t, "/")
	page.atEachSize(t, "Pad", "/", func(p *feedPage, wide bool) {
		p.attach()
		p.wantVisible("[data-key]", !wide)
		if wide {
			return
		}
		key := func(name string) {
			p.do(fmt.Sprintf(`window.pressed = Array.from(document.querySelectorAll("[data-key]")).find((key) => key.textContent.trim() === %q); pressed.id = "pressed"`, name))
			p.click("#pressed")
			p.do(`pressed.removeAttribute("id")`)
		}
		for _, name := range []string{"0", "9", "8", text.KeyDelete, "3"} {
			key(name)
		}
		p.wantField("093")
		p.wantAsked()
		key("7")
		p.wantField("0937")
		p.wantAsked(asked{Type: "join", Code: "0937"})
		if p.is(`document.activeElement.id === "code"`) {
			p.t.Error("the pad opened the keyboard of the phone")
		}
	})
}

// failed plays a join that ends at once.
func (p *feedPage) failed(code string, end event) {
	p.t.Helper()
	p.attach()
	p.click(codeField)
	p.press(code)
	p.wantAsked(asked{Type: "join", Code: code})
	p.push(event{"type": "sessionStarted", "role": "guest", "code": code})
	p.push(end)
	p.wantScreen("home")
	p.wantHeadingFocused()
}

func TestFailedConnection(t *testing.T) {
	page := openShell(t, "/")

	page.atEachSize(t, "Unknown code", "/", func(p *feedPage, wide bool) {
		p.failed("7305", ended("joinFailed", event{"reason": "invalid"}))
		p.wantText(failure, "Não achamos o código 7305. Confira os números no outro dispositivo.")
		p.wantField("7305")
		p.wantVisible(codeField+"[aria-invalid=true]", true)
		p.click(codeField)
		p.press("4")
		p.wantText(failure, "")
		p.wantField("4")
		p.wantVisible(codeField+"[aria-invalid=false]", true)
		p.press("821")
		p.wantAsked(asked{Type: "join", Code: "4821"})
	})

	page.atEachSize(t, "Code is gone", "/", func(p *feedPage, wide bool) {
		p.failed("4821", ended("lost", event{"reason": "invalid"}))
		p.wantText(failure, text.CodeLapsed)
		p.wantField("")
		p.click(codeField)
		p.press("\r")
		p.wantAsked()
	})

	page.atEachSize(t, "No direct path", "/", func(p *feedPage, wide bool) {
		p.failed("4821", ended("unreachable", nil))
		if got := p.text(failure); !strings.Contains(got, "diretamente") || !strings.Contains(got, "mesma rede") {
			p.t.Errorf("the message is %q", got)
		}
	})

	for name, tt := range map[string]struct {
		end  event
		want string
	}{
		"Busy device":          {ended("joinFailed", event{"reason": "busy"}), "já está conectado a outro dispositivo"},
		"Host does not return": {ended("joinFailed", event{"reason": "away"}), "não voltou"},
		"No server":            {ended("serverUnreachable", nil), "Não foi possível conectar ao servidor. Verifique a internet"},
		"No free code":         {ended("noCode", nil), "Nenhum código está livre"},
		"Unknown reason":       {ended("joinFailed", event{"reason": "somethingNew"}), "Não foi possível entrar"},
	} {
		page.atEachSize(t, name, "/", func(p *feedPage, wide bool) {
			p.failed("4821", tt.end)
			if got := p.text(failure); !strings.Contains(got, tt.want) {
				p.t.Errorf("the message is %q, want %q in it", got, tt.want)
			}
			p.wantAsked()
		})
	}
}

// Without a button to connect, a phone has only the paste.
func TestSameCodeAgain(t *testing.T) {
	page := openShell(t, "/")
	for name, pasted := range map[string]string{
		"code": "4821", "code with spaces": " 48 21", "link": "https://drop.example/?c=4821",
	} {
		page.atEachSize(t, "Pasted "+name, "/", func(p *feedPage, wide bool) {
			p.failed("4821", ended("joinFailed", event{"reason": "busy"}))
			p.click(codeField)
			p.insert(pasted)
			p.wantAsked(asked{Type: "join", Code: "4821"})
		})
	}
	page.atEachSize(t, "Pasted over the selected code", "/", func(p *feedPage, wide bool) {
		p.failed("4821", ended("joinFailed", event{"reason": "busy"}))
		p.do(`document.getElementById("code").select()`)
		p.insert("4821")
		p.wantAsked(asked{Type: "join", Code: "4821"})
	})
	page.atEachSize(t, "Typed letter", "/", func(p *feedPage, wide bool) {
		p.failed("4821", ended("joinFailed", event{"reason": "busy"}))
		p.click(codeField)
		p.press("a")
		p.wantField("4821")
		p.wantAsked()
	})
}

func TestTooManyAttempts(t *testing.T) {
	page := openShell(t, "/")
	page.atEachSize(t, "Countdown", "/", func(p *feedPage, wide bool) {
		p.failed("4821", ended("joinFailed", event{"reason": "rateLimited", "retryAfter": 48}))
		const wait = "#codeWait"
		p.wantText(failure, "Muitas tentativas.")
		p.wantText(wait, "Aguarde 48 segundos.")
		p.wantVisible(codeField+":disabled", true)
		p.wantField("")
		p.pass(1000)
		p.wantText(wait, "Aguarde 47 segundos.")
		// A page that was hidden gets its timers late.
		p.do("feed.jump(45_500)")
		p.pass(1000)
		p.wantText(wait, "Aguarde 1 segundo.")
		p.wantVisible(codeField+":disabled", true)
		p.pass(1000)
		p.wantText(wait, "")
		p.wantText(failure, "")
		p.click(codeField)
		p.press("4821")
		p.wantAsked(asked{Type: "join", Code: "4821"})
	})
}
