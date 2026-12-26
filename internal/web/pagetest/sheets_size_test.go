package pagetest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"

	"drop/internal/downloads"
	"drop/internal/web"
)

// blockNotifications makes the page think that the user has blocked them.
const blockNotifications = `Object.defineProperty(Notification, "permission", {value: "denied", configurable: true}); feed.store.save({})`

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
	const setupMode = "setup, second step"
	sheets[setupMode] = []string{"label:has(#chooseDownloads)", "label:has(#allDownloads)", "#setupBack", setupNext}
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
				p.do(blockNotifications)
				sheet, _, _ := strings.Cut(name, ",")
				p.do(fmt.Sprintf(`dispatchEvent(new CustomEvent("drop:sheet", {detail: {Name: %q, Text: "", PasteThere: false}}))`, sheet))
				p.wantVisible("#notifyBlocked", name == "settings")
				if name == setupMode {
					p.click(setupNext)
				}
				p.wantFits(name)
				p.wantReachable(name, append(controls, "#"+sheet+"Sheet [title=Fechar]")...)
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
