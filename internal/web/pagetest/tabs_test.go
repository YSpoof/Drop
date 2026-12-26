package pagetest

import (
	"fmt"
	"testing"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/chromedp"

	"drop/internal/build"
	"drop/internal/web/enginetest"
)

// Two tabs of the real page share what the browser stores, and only the values
// of the interface tell the other tab about a change.
func TestTwoTabs(t *testing.T) {
	address := serveApp(t, build.Version) + "/"
	chrome := enginetest.NewProfile(t).Start(t)
	// bothOn opens two tabs that find these stored values.
	bothOn := func(t *testing.T, values string) (first, second *enginetest.Page) {
		t.Helper()
		open := func() *enginetest.Page {
			p := chrome.Open(t, "about:blank")
			t.Cleanup(p.Close)
			stubAddressService(t, p)
			run(t, p, chromedp.Navigate(address))
			p.Wait(t, started)
			p.Wait(t, `document.querySelector("#host:enabled")`)
			return p
		}
		blank := open()
		enginetest.Eval[any](t, blank, fmt.Sprintf(`localStorage.clear(); localStorage.setItem("interface", %q)`, values))
		return open(), open()
	}
	do := func(p *enginetest.Page, statement string) {
		t.Helper()
		enginetest.Eval[any](t, p, "{"+statement+"}")
	}
	isOpen := func(sheet string) string { return fmt.Sprintf(`document.querySelector(%q).open`, sheet) }
	const openSettings = `document.querySelector("#appMenu button").click()`

	t.Run("Settings", func(t *testing.T) {
		first, second := bothOn(t, `{"version": 1, "setupDone": true}`)
		_, err := chromedp.Call(first.Context(), browser.SetPermission, browser.SetPermissionParams{
			Permission: &browser.PermissionDescriptor{Name: "notifications"}, Setting: browser.PermissionSettingGranted,
		})
		if err != nil {
			t.Fatal(err)
		}
		do(first, openSettings)
		first.Wait(t, isOpen(settingsSheet))
		do(first, `const field = document.querySelector("#deviceName");
			field.value = "Ana";
			field.dispatchEvent(new Event("input", {bubbles: true}));
			document.querySelector("#autoDownload").click();
			document.querySelector("#saveSettings").click()`)
		first.Wait(t, "!"+isOpen(settingsSheet))

		do(second, openSettings)
		second.Wait(t, isOpen(settingsSheet))
		do(second, `document.querySelector("#notifyEnd").click(); document.querySelector("#saveSettings").click()`)
		second.Wait(t, `JSON.parse(localStorage.getItem("interface")).notify`)

		first.Reload(t)
		first.Wait(t, started)
		first.Wait(t, `document.querySelector("#host:enabled")`)
		do(first, openSettings)
		first.Wait(t, isOpen(settingsSheet))
		got := enginetest.Eval[string](t, first, `[document.querySelector("#deviceName").value,
			document.querySelector("#autoDownload").checked, document.querySelector("#notifyEnd").checked].join()`)
		if got != "Ana,true,true" {
			t.Errorf("name, automatic download and notification are %s", got)
		}
	})

	t.Run("First run", func(t *testing.T) {
		first, second := bothOn(t, `{"version": 1}`)
		first.Wait(t, isOpen(setupSheet))
		second.Wait(t, isOpen(setupSheet))
		for range 2 {
			do(first, `document.querySelector("#setupNext").click()`)
		}
		first.Wait(t, "!"+isOpen(setupSheet))
		second.Wait(t, "!"+isOpen(setupSheet))
	})

	t.Run("Donation reminder", func(t *testing.T) {
		first, second := bothOn(t, `{"version": 1, "setupDone": true, "visits": 24}`)
		first.Wait(t, isOpen(donationSheet))
		second.Wait(t, isOpen(donationSheet))
		do(first, fmt.Sprintf(`document.querySelector(%q).click()`, closeDonation))
		first.Wait(t, "!"+isOpen(donationSheet))
		second.Wait(t, "!"+isOpen(donationSheet))
	})
}
