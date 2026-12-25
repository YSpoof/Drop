package pagetest

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"drop/internal/build"
	"drop/internal/web"
	"drop/internal/web/enginetest"
)

// measuringScript stands in for gtag.js. It sends all that it can know: the
// address and title of the page and what the page told it.
const measuringScript = `
const told = JSON.stringify([...dataLayer].map((call) => [...call]));
const query = new URLSearchParams({address: location.href, title: document.title, referrer: document.referrer, told});
new Image().src = "https://www.googletagmanager.com/collect?" + query;
`

// analyticsRequests answers each request to the analytics service, or fails it
// when the service is blocked, and returns those so far.
func analyticsRequests(t *testing.T, p *enginetest.Page, isBlocked bool) func() []string {
	t.Helper()
	var mu sync.Mutex
	var requests []string
	if err := chromedp.Listen(p.Context(), func(ev any) {
		paused, ok := ev.(*fetch.EventRequestPaused)
		if !ok {
			return
		}
		mu.Lock()
		requests = append(requests, fmt.Sprintf("%s %v", paused.Request.URL, paused.Request.Headers))
		mu.Unlock()
		// The listener must not wait for the browser.
		if isBlocked {
			go chromedp.Call(p.Context(), fetch.FailRequest, fetch.FailRequestParams{
				RequestID: paused.RequestID, ErrorReason: network.ErrorReasonBlockedByClient,
			})
			return
		}
		answer := fetch.FulfillRequestParams{RequestID: paused.RequestID, ResponseCode: 200}
		if strings.Contains(paused.Request.URL, "/gtag/js") {
			answer.ResponseHeaders = []*fetch.HeaderEntry{{Name: "Content-Type", Value: "text/javascript"}}
			answer.Body = []byte(measuringScript)
		}
		go chromedp.Call(p.Context(), fetch.FulfillRequest, answer)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Call(p.Context(), fetch.Enable, fetch.EnableParams{
		Patterns: []*fetch.RequestPattern{{URLPattern: "https://*.googletagmanager.com/*"}, {URLPattern: "https://*.google-analytics.com/*"}},
	}); err != nil {
		t.Fatal(err)
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(requests)
	}
}

// hostWithAFile hosts a session with the file segredo.txt, and returns its code.
func hostWithAFile(t *testing.T, p *enginetest.Page) string {
	t.Helper()
	const code = `document.querySelector("[data-part=code]")?.textContent ?? ""`
	p.Wait(t, `document.querySelector("#host:enabled")`)
	enginetest.Eval[any](t, p, `document.getElementById("host").click()`)
	p.Wait(t, code)
	enginetest.Eval[any](t, p, `{
		const input = document.querySelector("[data-pick=files]");
		const chosen = new DataTransfer();
		chosen.items.add(new File(["a"], "segredo.txt"));
		input.files = chosen.files;
		input.dispatchEvent(new Event("change"));
	}`)
	p.Wait(t, `document.querySelector("`+ownTray+`").textContent.includes("segredo.txt")`)
	return enginetest.Eval[string](t, p, code)
}

// Covers "Opened by a share link" of "Usage measurement" with the real entry:
// it measures only after the code has left the address, and nothing more in a
// session.
func TestMeasurementWithoutTheCode(t *testing.T) {
	origin := serveSite(t, web.Config{AnalyticsID: "G-TEST"}, build.Version)
	p := enginetest.NewProfile(t).Start(t).Open(t, "about:blank")
	stubAddressService(t, p)
	seen := analyticsRequests(t, p, false)

	run(t, p, chromedp.Navigate(origin+"/?c=4821"))
	p.Wait(t, `performance.getEntriesByType("resource").some(({name}) => name.includes("/collect"))`)
	p.Wait(t, `document.querySelector("#codeError").textContent`) // Nobody hosts 4821.
	code := hostWithAFile(t, p)
	got := seen()
	if len(got) != 2 || !strings.Contains(got[1], "G-TEST") {
		t.Fatalf("want the script and one measurement, got %q", got)
	}
	for _, request := range got {
		for _, secret := range []string{"4821", code, "segredo"} {
			if strings.Contains(request, secret) {
				t.Errorf("a request holds %q: %s", secret, request)
			}
		}
	}
	if got := enginetest.Eval[string](t, p, `document.title + location.pathname + location.search`); got != "Drop/" {
		t.Errorf("title and address are %q", got)
	}
}

func TestMeasurementThatIsBlocked(t *testing.T) {
	origin := serveSite(t, web.Config{AnalyticsID: "G-TEST"}, build.Version)
	browser := enginetest.NewProfile(t).Start(t)
	p := browser.Open(t, "about:blank")
	stubAddressService(t, p)
	seen := analyticsRequests(t, p, true)
	run(t, p, chromedp.Navigate(origin+"/"))
	hostWithAFile(t, p)
	if got := seen(); len(got) != 1 {
		t.Errorf("want the script alone, got %q", got)
	}
	browser.Problems() // the blocked script
}

// Covers "Local build": the server gives such a page no identifier.
func TestNoMeasurementOfALocalBuild(t *testing.T) {
	origin := serveSite(t, web.Config{}, build.Version)
	p := enginetest.NewProfile(t).Start(t).Open(t, "about:blank")
	stubAddressService(t, p)
	seen := analyticsRequests(t, p, false)
	run(t, p, chromedp.Navigate(origin+"/"))
	hostWithAFile(t, p)
	if got := seen(); len(got) != 0 {
		t.Errorf("requests %q", got)
	}
}
