package pagetest

import (
	"fmt"
	"testing"

	"github.com/chromedp/chromedp"

	"drop/internal/downloads"
	"drop/internal/web"
)

// Every sheet can be used on a small phone, and with the text at 200 percent.
func TestSheetsOnASmallPhone(t *testing.T) {
	page := openShellWith(t, web.Config{Downloads: []string{
		downloads.WindowsApp, downloads.LinuxApp, downloads.WindowsCLI, downloads.LinuxCLI,
	}}, "/")
	sheets := map[string][]string{
		"settings": {nameInput, "label:has(" + autoToggle + ")", "label:has(" + notifyToggle + ")", saveSettings},
		"stats":    {"#resetStats"},
		"install":  {installNow, "#installSheet li:last-child a"},
		"about":    {"#aboutPix", "#aboutSheet a"},
		"setup":    {"#setupName", setupNext},
		"donation": {"#donationPix", closeDonation},
	}
	for _, size := range []struct{ width, height, percent int64 }{{320, 568, 100}, {380, 800, 200}} {
		for name, controls := range sheets {
			t.Run(fmt.Sprint(name, "/", size.width, "/", size.percent), func(t *testing.T) {
				p := &feedPage{page.Page, t}
				run(t, p.Page, chromedp.EmulateViewport(size.width, size.height))
				p.visit("/")
				p.Wait(t, started)
				p.do(fmt.Sprintf(`document.documentElement.style.fontSize = "%d%%"`, size.percent))
				p.attach()
				p.do(offerInstall)
				p.do(fmt.Sprintf(`dispatchEvent(new CustomEvent("drop:sheet", {detail: {Name: %q, Text: "", PasteThere: false}}))`, name))
				p.wantFits(name)
				p.wantReachable(name, append(controls, "#"+name+"Sheet [title=Fechar]")...)
			})
		}
		t.Run(fmt.Sprint("home items/", size.width, "/", size.percent), func(t *testing.T) {
			p := &feedPage{page.Page, t}
			run(t, p.Page, chromedp.EmulateViewport(size.width, size.height))
			p.visit("/")
			p.Wait(t, started)
			p.do(fmt.Sprintf(`document.documentElement.style.fontSize = "%d%%"`, size.percent))
			p.attach(ownFile("o1", "a.jpg", 10), offer("r1", "a.pdf", 10), received("r1", "done"), copies("ready", "r1"))
			p.wantNoSidewaysScroll("home")
			p.wantReachable("home", discardToSend, "#saveUnsaved", discardReceived, hostButton, codeField)
		})
	}
}
