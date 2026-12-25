package uitest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

func TestAnalytics(t *testing.T) {
	unit(t, "analytics_test.js")
}

// standInScript sends address, referrer and title to its own host, as gtag.js
// sends them to Google: those of the page where the configuration names none.
const standInScript = `
const [, , options] = [...dataLayer].map((call) => [...call]).find(([name]) => name === "config");
const query = new URLSearchParams({
  dl: options.page_location ?? location.href,
  dr: options.page_referrer ?? document.referrer,
  dt: options.page_title ?? document.title,
});
new Image().src = new URL("/collect?" + query, document.currentScript.src);
`

// standIn is a host for the measurement that records every request.
type standIn struct {
	URL      string
	mu       sync.Mutex
	requests []string
}

func newStandIn(t *testing.T) *standIn {
	t.Helper()
	host := &standIn{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host.mu.Lock()
		defer host.mu.Unlock()
		// Everything that the request tells, the Referer among its headers.
		host.requests = append(host.requests, fmt.Sprintf("%s %v", r.URL, r.Header))
		if r.URL.Path == "/gtag/js" {
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, standInScript)
			return
		}
		w.Header().Set("Content-Type", "image/gif")
		w.Write([]byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"))
	}))
	t.Cleanup(server.Close)
	host.URL = server.URL
	return host
}

func (h *standIn) seen() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.requests)
}

// measure opens a share link and goes on from there to a second page, whose
// referrer so holds the code, as its address does. Then it removes the code from
// the address as the page does, and starts the measurement with the identifier.
// It returns the origin of the pages and the requests to the stand-in.
func measure(t *testing.T, id string) (string, []string) {
	t.Helper()
	server := enginetest.NewServer(t)
	server.Handle(uiPath, http.StripPrefix(uiPath, http.FileServer(http.Dir("../assets/ui"))))
	host := newStandIn(t)
	p := enginetest.NewProfile(t).Start(t).Open(t, server.URL+enginetest.AssetPath+"harness/blank.html?c=4821")
	enginetest.Eval[any](t, p, `document.body.innerHTML = '<a href="blank.html?c=4821&second">next</a>'`)
	ctx, cancel := context.WithTimeout(p.Context(), p.Timeout)
	defer cancel()
	if _, err := chromedp.RunResponse(ctx, chromedp.Click(chromedp.CSS("a"))); err != nil {
		t.Fatal(err)
	}
	if referrer := enginetest.Eval[string](t, p, `document.referrer`); !strings.Contains(referrer, "4821") {
		t.Fatalf("the referrer %q holds no code", referrer)
	}
	enginetest.Eval[any](t, p, fmt.Sprintf(`(async () => {
		history.replaceState(null, "", location.pathname);
		const {startAnalytics} = await import("../ui/analytics.js");
		startAnalytics(%[1]q, {host: %[2]q});
		startAnalytics(%[1]q, {host: %[2]q});
	})()`, id, host.URL))
	if id != "" {
		p.Wait(t, fmt.Sprintf(`performance.getEntriesByType("resource").some(({name}) => name.startsWith(%q))`,
			host.URL+"/collect"))
	}
	// A request that should not be made would have been made by now.
	enginetest.Eval[any](t, p, `(() => {
		const later = Promise.withResolvers();
		setTimeout(later.resolve, 500);
		return later.promise;
	})()`)
	return server.URL, host.seen()
}

func TestAnalyticsWithoutIdentifierRequestsNothing(t *testing.T) {
	if _, got := measure(t, ""); len(got) != 0 {
		t.Errorf("requests: %q", got)
	}
}

func TestAnalyticsOpenedByAShareLinkSendsNoCode(t *testing.T) {
	origin, got := measure(t, "G-TEST")
	if len(got) != 2 || !strings.HasPrefix(got[0], "/gtag/js?id=G-TEST ") || !strings.HasPrefix(got[1], "/collect?") {
		t.Fatalf("want the script and one measurement, got %q", got)
	}
	for _, request := range got {
		if strings.Contains(request, "4821") {
			t.Errorf("a request holds the code: %s", request)
		}
	}
	address, _, _ := strings.Cut(got[1], " ")
	want := "/collect?" + url.Values{"dl": {origin}, "dr": {origin}, "dt": {"Drop"}}.Encode()
	if address != want {
		t.Errorf("the measurement is %s, want %s", address, want)
	}
}
